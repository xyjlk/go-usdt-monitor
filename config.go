package monitor

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/xyjlk/go-usdt-monitor/chain"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

// RetryConfig is an alias for rpc.RetryConfig.
type RetryConfig = rpc.RetryConfig

// ProviderConfig is an alias for rpc.ProviderConfig.
type ProviderConfig = rpc.ProviderConfig

// ChainConfig configures one EVM-compatible chain and its USDT contract.
// Tron Mainnet is supported through its Ethereum-compatible /jsonrpc endpoint.
type ChainConfig struct {
	// ChainID is the chain ID returned by eth_chainId. Examples: 1 for
	// Ethereum Mainnet, 728126428 for Tron Mainnet.
	ChainID uint64
	// Name is a human-readable chain name used in events and logs. If empty,
	// the built-in name is used when known, otherwise "chain-<id>".
	Name string
	// RPCURL is an HTTP(S) EVM-compatible JSON-RPC endpoint. Tron's
	// Ethereum-compatible /jsonrpc endpoint is supported. It may contain an
	// API key; the SDK redacts it from logs and errors.
	RPCURL string
	// TokenAddress is the token contract address. It accepts a 0x-prefixed
	// 20-byte hex address on all supported chains, or a Base58Check Tron
	// address (T...) when ChainID is TronChainID. Required.
	TokenAddress string
	// Provider optionally names a key in Config.Providers. Chains using the
	// same provider share one rate limiter.
	Provider string
	// TokenSymbol optionally overrides on-chain symbol() detection.
	TokenSymbol string
	// TokenDecimals optionally overrides on-chain decimals() detection.
	TokenDecimals *uint8
	// BlockRange optionally overrides Config.BlockRange for this chain's
	// eth_getLogs chunk size. Zero inherits the global value. It must satisfy
	// MinBlockRange <= BlockRange <= MaxBlockRange.
	BlockRange uint64
	// MaxBlockRange optionally overrides Config.MaxBlockRange for this chain.
	// Zero inherits the global value. Chains on providers with a hard range cap
	// (for example Chainstack Developer's 100-block eth_getLogs limit) should
	// set this to that cap.
	MaxBlockRange uint64
	// TimestampMode optionally overrides Config.TimestampMode for this chain.
	// Empty inherits the global setting.
	TimestampMode TimestampMode
}

// TimestampMode controls how block timestamps are resolved for events.
type TimestampMode string

const (
	// TimestampAuto uses the non-standard blockTimestamp field returned by
	// Infura and Tron eth_getLogs responses, and falls back to
	// eth_getBlockByNumber only when it is absent. This is the default and
	// avoids one header request per block containing logs on those providers.
	TimestampAuto TimestampMode = "auto"
	// TimestampBlock always fetches eth_getBlockByNumber for each block with
	// logs, matching the original behavior. It is the most portable but most
	// credit-expensive option.
	TimestampBlock TimestampMode = "block"
	// TimestampNone never fetches block headers for timestamps. It uses the log
	// timestamp when present; otherwise Timestamp is the zero time. This is
	// useful when timestamp precision is not needed and credits are scarce.
	TimestampNone TimestampMode = "none"
)

// Config configures a Monitor.
type Config struct {
	// Chains contains one entry per chain to monitor. At least one is
	// required and chain IDs must be unique.
	Chains []ChainConfig

	// Providers configures shared request/credit limiters and optional request
	// pacing by provider name. Chains with the same Provider value share one
	// limiter. If exactly one provider is configured, chains without a
	// Provider value use it.
	Providers map[string]rpc.ProviderConfig

	// PollInterval is the target delay between scan cycles. Default: 30s.
	PollInterval time.Duration

	// Confirmations is the required confirmation depth. The scanner only
	// queries blocks with at least this many confirmations. Default: 12.
	Confirmations uint64

	// BlockRange is the initial eth_getLogs block range. Default: 1000.
	BlockRange uint64
	// MinBlockRange is the minimum adaptive range. Default: 1.
	MinBlockRange uint64
	// MaxBlockRange is the maximum adaptive range. Default: 1000.
	MaxBlockRange uint64
	// GrowThreshold grows the range when a chunk returns fewer logs than
	// this. Default: 100.
	GrowThreshold int
	// ShrinkThreshold halves the range when a chunk returns more logs than
	// this. Default: 5000.
	ShrinkThreshold int

	// ReorgDepth bounds how far back in-memory block hashes are retained for
	// reorg detection. Default: 128.
	ReorgDepth uint64

	// TimestampMode chooses how TransferEvent.Timestamp is resolved. Default:
	// TimestampAuto. Auto uses eth_getLogs blockTimestamp when the provider
	// supplies it (Infura and Tron do) and avoids per-block header calls.
	TimestampMode TimestampMode

	// StaggerDelay offsets the start of each chain's scan loop to avoid a
	// synchronized burst of RPC requests. Default: 250ms.
	StaggerDelay time.Duration
	// PollJitter adds a random fraction of PollInterval to each cycle to
	// de-synchronize chains. Must be in [0,1]. Default: 0.1.
	PollJitter float64

	// RequestTimeout is the timeout for one RPC HTTP attempt. Default: 30s.
	RequestTimeout time.Duration

	// Retry controls transient RPC retries. Zero value uses rpc defaults.
	Retry rpc.RetryConfig
	// CallbackRetry controls retries when a TransferHandler or ReorgHandler
	// returns an error. Zero value uses rpc defaults.
	CallbackRetry rpc.RetryConfig

	// HTTPClient optionally overrides the HTTP client used by all chains.
	HTTPClient *http.Client
	// Logger receives SDK diagnostics. The default discards logs; the SDK
	// never writes business logs itself.
	Logger Logger
}

type chainSpec struct {
	chainID  uint64
	name     string
	rpcURL   string
	token    common.Address
	provider string
	symbol   string
	decimals *uint8
	mode     TimestampMode
	block    uint64
	maxBlock uint64
}

type runtimeConfig struct {
	chains          []chainSpec
	providers       map[string]rpc.ProviderConfig
	pollInterval    time.Duration
	confirmations   uint64
	blockRange      uint64
	minBlockRange   uint64
	maxBlockRange   uint64
	growThreshold   int
	shrinkThreshold int
	reorgDepth      uint64
	timestampMode   TimestampMode
	staggerDelay    time.Duration
	pollJitter      float64
	requestTimeout  time.Duration
	retry           rpc.RetryConfig
	callbackRetry   rpc.RetryConfig
	httpClient      *http.Client
	logger          Logger
}

func normalizeConfig(cfg Config) (*runtimeConfig, error) {
	if len(cfg.Chains) == 0 {
		return nil, &ConfigError{Field: "Chains", Err: fmt.Errorf("at least one chain is required")}
	}

	providers := make(map[string]rpc.ProviderConfig, len(cfg.Providers))
	for name, provider := range cfg.Providers {
		if name == "" {
			return nil, &ConfigError{Field: "Providers", Err: fmt.Errorf("provider name must not be empty")}
		}
		if _, err := rpc.NewProviderLimiter(provider); err != nil {
			return nil, &ConfigError{Field: "Providers." + name, Err: err}
		}
		providers[name] = provider
	}

	pollInterval := cfg.PollInterval
	if pollInterval == 0 {
		pollInterval = 30 * time.Second
	}
	if pollInterval < 0 {
		return nil, &ConfigError{Field: "PollInterval", Err: fmt.Errorf("must be greater than zero")}
	}

	confirmations := cfg.Confirmations
	if confirmations == 0 {
		confirmations = 12
	}

	blockRange := cfg.BlockRange
	if blockRange == 0 {
		blockRange = 1000
	}
	minRange := cfg.MinBlockRange
	if minRange == 0 {
		minRange = 1
	}
	maxRange := cfg.MaxBlockRange
	if maxRange == 0 {
		maxRange = 1000
	}
	if minRange > maxRange {
		return nil, &ConfigError{Field: "BlockRange", Err: fmt.Errorf("MinBlockRange %d is greater than MaxBlockRange %d", minRange, maxRange)}
	}
	if blockRange < minRange || blockRange > maxRange {
		return nil, &ConfigError{Field: "BlockRange", Err: fmt.Errorf("%d is outside [%d, %d]", blockRange, minRange, maxRange)}
	}

	growThreshold := cfg.GrowThreshold
	if growThreshold == 0 {
		growThreshold = 100
	}
	shrinkThreshold := cfg.ShrinkThreshold
	if shrinkThreshold == 0 {
		shrinkThreshold = 5000
	}
	if growThreshold < 0 || shrinkThreshold < 0 {
		return nil, &ConfigError{Field: "GrowThreshold/ShrinkThreshold", Err: fmt.Errorf("thresholds must not be negative")}
	}
	if growThreshold >= shrinkThreshold {
		return nil, &ConfigError{Field: "GrowThreshold", Err: fmt.Errorf("threshold must be smaller than ShrinkThreshold")}
	}

	reorgDepth := cfg.ReorgDepth
	if reorgDepth == 0 {
		reorgDepth = 128
	}

	timestampMode := cfg.TimestampMode
	if timestampMode == "" {
		timestampMode = TimestampAuto
	}
	switch timestampMode {
	case TimestampAuto, TimestampBlock, TimestampNone:
	default:
		return nil, &ConfigError{Field: "TimestampMode", Err: fmt.Errorf("must be auto, block, or none")}
	}

	staggerDelay := cfg.StaggerDelay
	if staggerDelay == 0 {
		staggerDelay = 250 * time.Millisecond
	}
	if staggerDelay < 0 {
		return nil, &ConfigError{Field: "StaggerDelay", Err: fmt.Errorf("must not be negative")}
	}

	pollJitter := cfg.PollJitter
	if pollJitter == 0 {
		pollJitter = 0.1
	}
	if pollJitter < 0 || pollJitter > 1 {
		return nil, &ConfigError{Field: "PollJitter", Err: fmt.Errorf("must be between 0 and 1")}
	}

	requestTimeout := cfg.RequestTimeout
	if requestTimeout == 0 {
		requestTimeout = 30 * time.Second
	}
	if requestTimeout < 0 {
		return nil, &ConfigError{Field: "RequestTimeout", Err: fmt.Errorf("must not be negative")}
	}

	retry, err := cfg.Retry.Normalized()
	if err != nil {
		return nil, &ConfigError{Field: "Retry", Err: err}
	}
	callbackRetry, err := cfg.CallbackRetry.Normalized()
	if err != nil {
		return nil, &ConfigError{Field: "CallbackRetry", Err: err}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = nopLogger{}
	}

	chains := make([]chainSpec, 0, len(cfg.Chains))
	seen := make(map[uint64]bool, len(cfg.Chains))
	for i, chainCfg := range cfg.Chains {
		if chainCfg.ChainID == 0 {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].ChainID", i), Err: fmt.Errorf("must be greater than zero")}
		}
		if seen[chainCfg.ChainID] {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].ChainID", i), Err: fmt.Errorf("duplicate chain ID %d", chainCfg.ChainID)}
		}
		seen[chainCfg.ChainID] = true

		if chainCfg.RPCURL == "" {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].RPCURL", i), Err: fmt.Errorf("is required")}
		}
		u, err := url.Parse(chainCfg.RPCURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].RPCURL", i), Err: fmt.Errorf("must be an absolute http or https URL")}
		}

		if chainCfg.TokenAddress == "" {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].TokenAddress", i), Err: fmt.Errorf("is required")}
		}
		token, err := chain.ParseTokenAddress(chainCfg.ChainID, chainCfg.TokenAddress)
		if err != nil {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].TokenAddress", i), Err: fmt.Errorf("is not a valid hex address or Tron Base58 address: %w", err)}
		}
		if token == (common.Address{}) {
			return nil, &ConfigError{Field: fmt.Sprintf("Chains[%d].TokenAddress", i), Err: fmt.Errorf("must not be the zero address")}
		}

		name := chainCfg.Name
		if name == "" {
			if info, ok := chain.Lookup(chainCfg.ChainID); ok {
				name = info.Name
			} else {
				name = fmt.Sprintf("chain-%d", chainCfg.ChainID)
			}
		}

		provider := chainCfg.Provider
		if provider == "" {
			switch len(providers) {
			case 0:
				// No limiter configured.
			case 1:
				for name := range providers {
					provider = name
				}
			default:
				return nil, &ConfigError{
					Field: fmt.Sprintf("Chains[%d].Provider", i),
					Err:   fmt.Errorf("Provider is required when multiple providers are configured"),
				}
			}
		} else if _, ok := providers[provider]; !ok {
			return nil, &ConfigError{
				Field: fmt.Sprintf("Chains[%d].Provider", i),
				Err:   fmt.Errorf("provider %q is not configured in Providers", provider),
			}
		}

		var decimals *uint8
		if chainCfg.TokenDecimals != nil {
			value := *chainCfg.TokenDecimals
			decimals = &value
		}

		mode := chainCfg.TimestampMode
		if mode == "" {
			mode = timestampMode
		}
		switch mode {
		case TimestampAuto, TimestampBlock, TimestampNone:
		default:
			return nil, &ConfigError{
				Field: fmt.Sprintf("Chains[%d].TimestampMode", i),
				Err:   fmt.Errorf("must be auto, block, or none"),
			}
		}

		chainBlockRange := blockRange
		if chainCfg.BlockRange > 0 {
			chainBlockRange = chainCfg.BlockRange
		}
		chainMaxBlockRange := maxRange
		if chainCfg.MaxBlockRange > 0 {
			chainMaxBlockRange = chainCfg.MaxBlockRange
		}
		if chainMaxBlockRange < minRange {
			return nil, &ConfigError{
				Field: fmt.Sprintf("Chains[%d].MaxBlockRange", i),
				Err:   fmt.Errorf("%d is smaller than MinBlockRange %d", chainMaxBlockRange, minRange),
			}
		}
		if chainBlockRange < minRange || chainBlockRange > chainMaxBlockRange {
			return nil, &ConfigError{
				Field: fmt.Sprintf("Chains[%d].BlockRange", i),
				Err:   fmt.Errorf("%d is outside [%d, %d]", chainBlockRange, minRange, chainMaxBlockRange),
			}
		}

		chains = append(chains, chainSpec{
			chainID:  chainCfg.ChainID,
			name:     name,
			rpcURL:   chainCfg.RPCURL,
			token:    token,
			provider: provider,
			symbol:   chainCfg.TokenSymbol,
			decimals: decimals,
			mode:     mode,
			block:    chainBlockRange,
			maxBlock: chainMaxBlockRange,
		})
	}

	return &runtimeConfig{
		chains:          chains,
		providers:       providers,
		pollInterval:    pollInterval,
		confirmations:   confirmations,
		blockRange:      blockRange,
		minBlockRange:   minRange,
		maxBlockRange:   maxRange,
		growThreshold:   growThreshold,
		shrinkThreshold: shrinkThreshold,
		reorgDepth:      reorgDepth,
		timestampMode:   timestampMode,
		staggerDelay:    staggerDelay,
		pollJitter:      pollJitter,
		requestTimeout:  requestTimeout,
		retry:           retry,
		callbackRetry:   callbackRetry,
		httpClient:      cfg.HTTPClient,
		logger:          logger,
	}, nil
}
