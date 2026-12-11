package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/chain"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

// defaultListen keeps the gateway on loopback by default. The websocket API
// has no authentication in this version, so exposing it publicly is an
// explicit opt-in through the config or -listen flag.
const defaultListen = "127.0.0.1:8787"

// Gateway defaults are tuned for low-credit operation: a 3-minute scan cycle,
// a block range that covers a fast 3-minute window, and a one-second startup
// offset between chains so their first requests do not bunch.
const (
	defaultPollInterval    = 3 * time.Minute
	defaultBlockRange      = 2000
	defaultMaxBlockRange   = 10000
	defaultGrowThreshold   = 5000
	defaultShrinkThreshold = 10000
	defaultStaggerDelay    = time.Second
)

// Duration accepts either a Go duration string ("3m", "250ms") or a number of
// seconds in JSON.
type Duration time.Duration

// UnmarshalJSON implements json.Unmarshaler.
func (d *Duration) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return fmt.Errorf("duration must not be empty")
	}
	if data[0] == '"' {
		var text string
		if err := json.Unmarshal(data, &text); err != nil {
			return err
		}
		parsed, err := time.ParseDuration(strings.TrimSpace(text))
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", text, err)
		}
		*d = Duration(parsed)
		return nil
	}
	var seconds float64
	if err := json.Unmarshal(data, &seconds); err != nil {
		return fmt.Errorf("duration must be a string like \"3m\" or a number of seconds")
	}
	*d = Duration(time.Duration(seconds * float64(time.Second)))
	return nil
}

func (d Duration) value() time.Duration { return time.Duration(d) }

// fileProvider is the JSON form of rpc.ProviderConfig.
type fileProvider struct {
	RequestsPerSecond  float64        `json:"requestsPerSecond"`
	RequestBurst       int            `json:"requestBurst"`
	MinRequestInterval Duration       `json:"minRequestInterval"`
	CreditsPerSecond   int            `json:"creditsPerSecond"`
	CreditWindow       Duration       `json:"creditWindow"`
	CreditSafetyFactor float64        `json:"creditSafetyFactor"`
	DefaultCreditCost  int            `json:"defaultCreditCost"`
	CreditCosts        map[string]int `json:"creditCosts"`
}

func (p fileProvider) toRPC() rpc.ProviderConfig {
	return rpc.ProviderConfig{
		RequestsPerSecond:  p.RequestsPerSecond,
		RequestBurst:       p.RequestBurst,
		MinRequestInterval: p.MinRequestInterval.value(),
		CreditsPerSecond:   p.CreditsPerSecond,
		CreditWindow:       p.CreditWindow.value(),
		CreditSafetyFactor: p.CreditSafetyFactor,
		DefaultCreditCost:  p.DefaultCreditCost,
		CreditCosts:        p.CreditCosts,
	}
}

// fileChain is the JSON form of monitor.ChainConfig. Chain IDs and token
// addresses are validated by the monitor when it is created.
type fileChain struct {
	ChainID       uint64 `json:"chainId"`
	Name          string `json:"name"`
	RPCURL        string `json:"rpcUrl"`
	TokenAddress  string `json:"tokenAddress"`
	Provider      string `json:"provider"`
	TokenSymbol   string `json:"tokenSymbol"`
	TokenDecimals *uint8 `json:"tokenDecimals"`
	TimestampMode string `json:"timestampMode"`
	// BlockRange and MaxBlockRange override the gateway-wide eth_getLogs range
	// for this chain. Set both to 100 on Chainstack Developer endpoints, whose
	// free plan rejects ranges above 100 blocks.
	BlockRange    uint64 `json:"blockRange"`
	MaxBlockRange uint64 `json:"maxBlockRange"`
}

// fileConfig is the JSON configuration accepted by the gateway.
type fileConfig struct {
	Listen          string                  `json:"listen"`
	PollInterval    Duration                `json:"pollInterval"`
	Confirmations   uint64                  `json:"confirmations"`
	BlockRange      uint64                  `json:"blockRange"`
	MinBlockRange   uint64                  `json:"minBlockRange"`
	MaxBlockRange   uint64                  `json:"maxBlockRange"`
	GrowThreshold   int                     `json:"growThreshold"`
	ShrinkThreshold int                     `json:"shrinkThreshold"`
	ReorgDepth      uint64                  `json:"reorgDepth"`
	TimestampMode   string                  `json:"timestampMode"`
	StaggerDelay    Duration                `json:"staggerDelay"`
	PollJitter      *float64                `json:"pollJitter"`
	RequestTimeout  Duration                `json:"requestTimeout"`
	Providers       map[string]fileProvider `json:"providers"`
	Chains          []fileChain             `json:"chains"`
}

// chainSummary is exposed by /healthz so callers can confirm what is being
// monitored without reading the config file.
type chainSummary struct {
	ChainID      uint64 `json:"chainId"`
	Name         string `json:"name"`
	TokenAddress string `json:"tokenAddress"`
	Provider     string `json:"provider,omitempty"`
}

// gatewayConfig is the validated gateway configuration.
type gatewayConfig struct {
	Listen  string
	Chains  []chainSummary
	Monitor monitor.Config
}

func loadConfig(path string) (gatewayConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return gatewayConfig{}, fmt.Errorf("read config: %w", err)
	}
	var fc fileConfig
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fc); err != nil {
		return gatewayConfig{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	return fc.build()
}

func (fc fileConfig) build() (gatewayConfig, error) {
	listen := strings.TrimSpace(fc.Listen)
	if listen == "" {
		listen = defaultListen
	}
	if _, err := net.ResolveTCPAddr("tcp", listen); err != nil {
		return gatewayConfig{}, fmt.Errorf("invalid listen address %q: %w", listen, err)
	}
	if len(fc.Chains) == 0 {
		return gatewayConfig{}, fmt.Errorf("chains must contain at least one entry")
	}

	timestampMode := strings.TrimSpace(fc.TimestampMode)
	switch monitor.TimestampMode(timestampMode) {
	case "":
	case monitor.TimestampAuto, monitor.TimestampBlock, monitor.TimestampNone:
	default:
		return gatewayConfig{}, fmt.Errorf("timestampMode must be auto, block, or none")
	}

	providers := make(map[string]rpc.ProviderConfig, len(fc.Providers))
	for name, provider := range fc.Providers {
		if strings.TrimSpace(name) == "" {
			return gatewayConfig{}, fmt.Errorf("provider names must not be empty")
		}
		providers[name] = provider.toRPC()
	}

	pollInterval := fc.PollInterval.value()
	if pollInterval == 0 {
		pollInterval = defaultPollInterval
	}
	blockRange := fc.BlockRange
	if blockRange == 0 {
		blockRange = defaultBlockRange
	}
	maxBlockRange := fc.MaxBlockRange
	if maxBlockRange == 0 {
		maxBlockRange = defaultMaxBlockRange
		if blockRange > maxBlockRange {
			maxBlockRange = blockRange
		}
	}
	growThreshold := fc.GrowThreshold
	if growThreshold == 0 {
		growThreshold = defaultGrowThreshold
	}
	shrinkThreshold := fc.ShrinkThreshold
	if shrinkThreshold == 0 {
		shrinkThreshold = defaultShrinkThreshold
	}
	staggerDelay := fc.StaggerDelay.value()
	if staggerDelay == 0 {
		staggerDelay = defaultStaggerDelay
	}

	chains := make([]monitor.ChainConfig, 0, len(fc.Chains))
	summaries := make([]chainSummary, 0, len(fc.Chains))
	for i, c := range fc.Chains {
		rpcURL, err := expandEnv(strings.TrimSpace(c.RPCURL))
		if err != nil {
			return gatewayConfig{}, fmt.Errorf("chains[%d].rpcUrl: %w", i, err)
		}
		if rpcURL == "" {
			return gatewayConfig{}, fmt.Errorf("chains[%d].rpcUrl is required", i)
		}
		tokenAddress := strings.TrimSpace(c.TokenAddress)
		if tokenAddress == "" {
			return gatewayConfig{}, fmt.Errorf("chains[%d].tokenAddress is required", i)
		}

		name := strings.TrimSpace(c.Name)
		if name == "" {
			if info, ok := chain.Lookup(c.ChainID); ok {
				name = info.Name
			} else {
				name = fmt.Sprintf("chain-%d", c.ChainID)
			}
		}

		mode := strings.TrimSpace(c.TimestampMode)
		switch monitor.TimestampMode(mode) {
		case "":
		case monitor.TimestampAuto, monitor.TimestampBlock, monitor.TimestampNone:
		default:
			return gatewayConfig{}, fmt.Errorf("chains[%d].timestampMode must be auto, block, or none", i)
		}
		if mode == "" {
			mode = timestampMode
		}
		if mode == "" {
			mode = string(defaultTimestampMode(c.ChainID))
		}

		chainBlockRange := c.BlockRange
		if chainBlockRange == 0 {
			chainBlockRange = blockRange
		}
		chainMaxBlockRange := c.MaxBlockRange
		if chainMaxBlockRange == 0 {
			chainMaxBlockRange = maxBlockRange
		}
		if chainBlockRange > chainMaxBlockRange {
			chainBlockRange = chainMaxBlockRange
		}

		chains = append(chains, monitor.ChainConfig{
			ChainID:       c.ChainID,
			Name:          name,
			RPCURL:        rpcURL,
			TokenAddress:  tokenAddress,
			Provider:      strings.TrimSpace(c.Provider),
			TokenSymbol:   c.TokenSymbol,
			TokenDecimals: c.TokenDecimals,
			BlockRange:    chainBlockRange,
			MaxBlockRange: chainMaxBlockRange,
			TimestampMode: monitor.TimestampMode(mode),
		})
		summaries = append(summaries, chainSummary{
			ChainID:      c.ChainID,
			Name:         name,
			TokenAddress: tokenAddress,
			Provider:     strings.TrimSpace(c.Provider),
		})
	}

	cfg := monitor.Config{
		Chains:          chains,
		Providers:       providers,
		PollInterval:    pollInterval,
		Confirmations:   fc.Confirmations,
		BlockRange:      blockRange,
		MinBlockRange:   fc.MinBlockRange,
		MaxBlockRange:   maxBlockRange,
		GrowThreshold:   growThreshold,
		ShrinkThreshold: shrinkThreshold,
		ReorgDepth:      fc.ReorgDepth,
		TimestampMode:   monitor.TimestampMode(timestampMode),
		StaggerDelay:    staggerDelay,
		RequestTimeout:  fc.RequestTimeout.value(),
	}
	if fc.PollJitter != nil {
		cfg.PollJitter = *fc.PollJitter
	}

	return gatewayConfig{
		Listen:  listen,
		Chains:  summaries,
		Monitor: cfg,
	}, nil
}

// defaultTimestampMode keeps the log-timestamp fast path only where the
// provider actually returns blockTimestamp: Infura on Ethereum and Tron.
// Other chains default to none, which avoids one eth_getBlockByNumber request
// per block containing logs.
func defaultTimestampMode(chainID uint64) monitor.TimestampMode {
	if chainID == chain.Ethereum().ChainID || chainID == chain.Tron().ChainID {
		return monitor.TimestampAuto
	}
	return monitor.TimestampNone
}

// expandEnv expands ${VAR} and $VAR references and reports missing variables
// instead of silently replacing them with an empty string, which would turn a
// mistyped API key into a confusing endpoint error.
func expandEnv(value string) (string, error) {
	var missing []string
	expanded := os.Expand(value, func(key string) string {
		env, ok := os.LookupEnv(key)
		if !ok {
			missing = append(missing, key)
			return ""
		}
		return env
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("environment variable %s is not set", strings.Join(missing, ", "))
	}
	return expanded, nil
}
