// Package rpc provides the JSON-RPC client used by the monitor.
//
// It wraps go-ethereum's RPC client with response classification, exponential
// backoff with jitter, and an optional provider-wide request/credit limiter.
package rpc

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

// RetryConfig controls retries for transient RPC failures.
//
// A zero value selects DefaultRetryConfig. When only some fields are set, the
// remaining zero fields are filled with defaults; Jitter is not added unless
// explicitly set.
type RetryConfig struct {
	// MaxAttempts includes the first attempt. Values below 1 select the
	// default.
	MaxAttempts int
	// InitialDelay is the delay after the first failure.
	InitialDelay time.Duration
	// MaxDelay caps the exponential delay. Zero selects the default.
	MaxDelay time.Duration
	// Multiplier grows the delay after each failure. Zero selects 2.
	Multiplier float64
	// Jitter is the fractional random variation applied to each delay, for
	// example 0.2 for +/-20%. Must be between 0 and 1.
	Jitter float64
}

// DefaultRetryConfig returns conservative retry defaults suitable for public
// RPC providers.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{
		MaxAttempts:  6,
		InitialDelay: 500 * time.Millisecond,
		MaxDelay:     20 * time.Second,
		Multiplier:   2,
		Jitter:       0.2,
	}
}

// Normalized validates the configuration and fills zero-value defaults.
func (c RetryConfig) Normalized() (RetryConfig, error) {
	return c.normalized()
}

func (c RetryConfig) normalized() (RetryConfig, error) {
	defaults := DefaultRetryConfig()
	if c == (RetryConfig{}) {
		return defaults, nil
	}
	if c.MaxAttempts < 0 {
		return c, fmt.Errorf("rpc: MaxAttempts must not be negative")
	}
	if c.MaxAttempts == 0 {
		c.MaxAttempts = defaults.MaxAttempts
	}
	if c.InitialDelay < 0 || c.MaxDelay < 0 {
		return c, fmt.Errorf("rpc: retry delays must not be negative")
	}
	if c.InitialDelay == 0 {
		c.InitialDelay = defaults.InitialDelay
	}
	if c.MaxDelay == 0 {
		c.MaxDelay = defaults.MaxDelay
	}
	if c.MaxDelay < c.InitialDelay {
		return c, fmt.Errorf("rpc: MaxDelay %s is smaller than InitialDelay %s", c.MaxDelay, c.InitialDelay)
	}
	if c.Multiplier == 0 {
		c.Multiplier = defaults.Multiplier
	}
	if c.Multiplier < 1 {
		return c, fmt.Errorf("rpc: Multiplier must be at least 1")
	}
	if c.Jitter < 0 || c.Jitter > 1 {
		return c, fmt.Errorf("rpc: Jitter must be between 0 and 1")
	}
	return c, nil
}

// Logger is the minimal logging surface used by the RPC client. It is
// compatible with monitor.Logger.
type Logger interface {
	Debug(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

type nopLogger struct{}

func (nopLogger) Debug(string, ...any) {}
func (nopLogger) Warn(string, ...any)  {}
func (nopLogger) Error(string, ...any) {}

// Header is the subset of an EVM block header needed by the scanner.
type Header struct {
	Number     uint64      // Block number.
	Hash       common.Hash // Canonical block hash.
	ParentHash common.Hash // Parent block hash.
	Time       time.Time   // Block timestamp, UTC.
}

// Log is an eth_getLogs result. Some providers (Infura and Tron JSON-RPC)
// include a non-standard blockTimestamp field. When present, the scanner can
// avoid an extra eth_getBlockByNumber request for every block containing logs.
type Log struct {
	types.Log
	BlockTimestamp uint64
}

// UnmarshalJSON accepts both standard Ethereum logs and provider-specific
// blockTimestamp extensions.
func (l *Log) UnmarshalJSON(data []byte) error {
	var raw struct {
		Address          common.Address `json:"address"`
		Topics           []common.Hash  `json:"topics"`
		Data             hexutil.Bytes  `json:"data"`
		BlockNumber      hexutil.Uint64 `json:"blockNumber"`
		TransactionHash  common.Hash    `json:"transactionHash"`
		TransactionIndex hexutil.Uint   `json:"transactionIndex"`
		BlockHash        common.Hash    `json:"blockHash"`
		LogIndex         hexutil.Uint   `json:"logIndex"`
		Removed          bool           `json:"removed"`
		BlockTimestamp   hexutil.Uint64 `json:"blockTimestamp"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	l.Log = types.Log{
		Address:     raw.Address,
		Topics:      raw.Topics,
		Data:        raw.Data,
		BlockNumber: uint64(raw.BlockNumber),
		TxHash:      raw.TransactionHash,
		TxIndex:     uint(raw.TransactionIndex),
		BlockHash:   raw.BlockHash,
		Index:       uint(raw.LogIndex),
		Removed:     raw.Removed,
	}
	l.BlockTimestamp = uint64(raw.BlockTimestamp)
	return nil
}

// Config configures one RPC client.
type Config struct {
	// URL is the HTTP(S) JSON-RPC endpoint. It may contain credentials and is
	// never logged or included in errors.
	URL string
	// ChainID is used only in diagnostic logs.
	ChainID uint64
	// Retry controls retries for transient failures.
	Retry RetryConfig
	// RequestTimeout is the deadline for one HTTP attempt. Zero defaults to
	// 30 seconds.
	RequestTimeout time.Duration
	// HTTPClient optionally overrides the HTTP client.
	HTTPClient *http.Client
	// Limiter is an optional provider-wide limiter.
	Limiter Limiter
	// Logger receives diagnostic messages. The default discards them.
	Logger Logger
}

// Client is a JSON-RPC client with retries and rate limiting.
type Client struct {
	rpc     *gethrpc.Client
	chainID uint64
	retry   RetryConfig
	timeout time.Duration
	limiter Limiter
	logger  Logger

	sanitize func(string) string
	close    sync.Once
}

// New creates an RPC client. It does not make a network request; the first
// call validates connectivity.
func New(ctx context.Context, cfg Config) (*Client, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("rpc: URL is required")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("rpc: invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("rpc: URL scheme must be http or https")
	}
	if u.Host == "" {
		return nil, fmt.Errorf("rpc: URL host is required")
	}
	if cfg.ChainID == 0 {
		return nil, fmt.Errorf("rpc: ChainID is required")
	}
	if cfg.RequestTimeout < 0 {
		return nil, fmt.Errorf("rpc: RequestTimeout must not be negative")
	}

	retry, err := cfg.Retry.Normalized()
	if err != nil {
		return nil, err
	}
	timeout := cfg.RequestTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	logger := cfg.Logger
	if logger == nil {
		logger = nopLogger{}
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	gethClient, err := gethrpc.DialOptions(ctx, cfg.URL, gethrpc.WithHTTPClient(httpClient))
	if err != nil {
		return nil, fmt.Errorf("rpc: dial failed: %w", err)
	}

	_, sanitize := sanitizeURL(cfg.URL)
	return &Client{
		rpc:      gethClient,
		chainID:  cfg.ChainID,
		retry:    retry,
		timeout:  timeout,
		limiter:  cfg.Limiter,
		logger:   logger,
		sanitize: sanitize,
	}, nil
}

// Close releases the underlying RPC connection. It is safe to call more than
// once.
func (c *Client) Close() {
	if c == nil {
		return
	}
	c.close.Do(func() {
		c.rpc.Close()
	})
}

// Limiter returns the provider-wide limiter used by this client, if any.
func (c *Client) Limiter() Limiter {
	if c == nil {
		return nil
	}
	return c.limiter
}

// ChainID calls eth_chainId.
func (c *Client) ChainID(ctx context.Context) (uint64, error) {
	var id hexutil.Big
	if err := c.call(ctx, "eth_chainId", &id); err != nil {
		return 0, err
	}
	value := id.ToInt()
	if value.Sign() < 0 || value.BitLen() > 64 {
		return 0, fmt.Errorf("rpc: chain ID out of uint64 range")
	}
	return value.Uint64(), nil
}

// BlockNumber calls eth_blockNumber.
func (c *Client) BlockNumber(ctx context.Context) (uint64, error) {
	var number hexutil.Uint64
	if err := c.call(ctx, "eth_blockNumber", &number); err != nil {
		return 0, err
	}
	return uint64(number), nil
}

// HeaderByNumber calls eth_getBlockByNumber with fullTransactions=false.
func (c *Client) HeaderByNumber(ctx context.Context, number uint64) (Header, error) {
	var raw struct {
		Number     hexutil.Uint64 `json:"number"`
		Hash       common.Hash    `json:"hash"`
		ParentHash common.Hash    `json:"parentHash"`
		Timestamp  hexutil.Uint64 `json:"timestamp"`
	}
	if err := c.call(ctx, "eth_getBlockByNumber", &raw, hexutil.EncodeUint64(number), false); err != nil {
		return Header{}, err
	}
	if uint64(raw.Number) != number {
		return Header{}, fmt.Errorf("rpc: requested block %d but provider returned %d", number, uint64(raw.Number))
	}
	return Header{
		Number:     uint64(raw.Number),
		Hash:       raw.Hash,
		ParentHash: raw.ParentHash,
		Time:       time.Unix(int64(raw.Timestamp), 0).UTC(),
	}, nil
}

// FilterLogs calls eth_getLogs for one contract and one topic.
//
// Only the event signature is placed in topics; no indexed address filters are
// added.
func (c *Client) FilterLogs(ctx context.Context, address common.Address, from, to uint64, topic common.Hash) ([]Log, error) {
	if from > to {
		return nil, fmt.Errorf("rpc: invalid block range %d-%d", from, to)
	}
	filter := struct {
		FromBlock string         `json:"fromBlock"`
		ToBlock   string         `json:"toBlock"`
		Address   common.Address `json:"address"`
		Topics    []any          `json:"topics"`
	}{
		FromBlock: hexutil.EncodeUint64(from),
		ToBlock:   hexutil.EncodeUint64(to),
		Address:   address,
		Topics:    []any{topic},
	}

	var logs []Log
	if err := c.call(ctx, "eth_getLogs", &logs, filter); err != nil {
		return nil, err
	}
	if logs == nil {
		logs = []Log{}
	}
	return logs, nil
}

// CallContract calls eth_call for the given calldata at the latest block.
func (c *Client) CallContract(ctx context.Context, to common.Address, data []byte) ([]byte, error) {
	call := struct {
		To   common.Address `json:"to"`
		Data hexutil.Bytes  `json:"data"`
	}{
		To:   to,
		Data: data,
	}
	var result hexutil.Bytes
	if err := c.call(ctx, "eth_call", &result, call, "latest"); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) call(ctx context.Context, method string, result any, args ...any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := c.waitLimiter(ctx, method); err != nil {
		return err
	}

	var lastErr error
	for attempt := 1; attempt <= c.retry.MaxAttempts; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, c.timeout)
		err := c.rpc.CallContext(attemptCtx, result, method, args...)
		cancel()

		if err == nil {
			return nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		classified := classify(method, err, c.sanitize)
		if classified == nil {
			classified = &Error{Method: method, Kind: KindUnknown, Message: "unknown error"}
		}
		lastErr = classified

		if classified.Kind == KindRateLimited {
			c.reportRateLimit(classified)
		}

		if !classified.Retryable || attempt == c.retry.MaxAttempts {
			return lastErr
		}

		delay := backoff(c.retry, attempt)
		c.logger.Warn("rpc request failed; retrying",
			"chain_id", c.chainID,
			"method", method,
			"attempt", attempt,
			"max_attempts", c.retry.MaxAttempts,
			"delay", delay,
			"kind", classified.Kind,
			"error", classified,
		)
		if err := sleepContext(ctx, delay); err != nil {
			return err
		}
		if err := c.waitLimiter(ctx, method); err != nil {
			return err
		}
	}
	return lastErr
}

func (c *Client) waitLimiter(ctx context.Context, method string) error {
	if c.limiter == nil {
		return nil
	}
	if err := c.limiter.Wait(ctx, c.chainID, method); err != nil {
		return err
	}
	if statsProvider, ok := c.limiter.(StatsProvider); ok {
		stats := statsProvider.Stats()
		c.logger.Debug("rpc request admitted by limiter",
			"chain_id", c.chainID,
			"method", method,
			"cost", statsProvider.Cost(method),
			"min_request_interval", stats.MinRequestInterval,
			"paced_waits", stats.PacedWaits,
			"window_credits", stats.WindowCredits,
			"window_limit", stats.WindowLimit,
			"available_credits", stats.AvailableCredits,
			"effective_credits_per_second", stats.EffectiveCreditsPerSecond,
			"window_by_chain", stats.WindowByChain,
			"window_by_method", stats.WindowByMethod,
		)
	}
	return nil
}

func (c *Client) reportRateLimit(rpcErr *Error) {
	if c.limiter == nil {
		return
	}
	if recorder, ok := c.limiter.(RateLimitRecorder); ok {
		recorder.RecordRateLimit(c.chainID, rpcErr.Method)
	}
	statsProvider, ok := c.limiter.(StatsProvider)
	if !ok {
		return
	}
	stats := statsProvider.Stats()
	diagnosis := "local credit window is below the configured budget; suspect another process using the same API key, a Dashboard key limit, or a plan quota lower than configured"
	if stats.WindowLimit > 0 && stats.WindowCredits >= stats.WindowLimit {
		diagnosis = "local credit window is saturated; the provider may enforce a stricter window/burst or the configured allowance is too high"
	}
	c.logger.Warn("provider rate limit (HTTP 429 / -32005)",
		"chain_id", c.chainID,
		"method", rpcErr.Method,
		"local_window_credits", stats.WindowCredits,
		"local_window_limit", stats.WindowLimit,
		"local_window_by_chain", stats.WindowByChain,
		"local_window_by_method", stats.WindowByMethod,
		"rate_limit_events", stats.RateLimitEvents,
		"diagnosis", diagnosis,
	)
}

func backoff(cfg RetryConfig, attempt int) time.Duration {
	base := float64(cfg.InitialDelay) * math.Pow(cfg.Multiplier, float64(attempt-1))
	if cfg.MaxDelay > 0 && base > float64(cfg.MaxDelay) {
		base = float64(cfg.MaxDelay)
	}
	if cfg.Jitter > 0 {
		base *= 1 + cfg.Jitter*(2*rand.Float64()-1)
	}
	if base < 0 {
		base = 0
	}
	return time.Duration(base)
}

// Backoff computes the delay for the given retry attempt. cfg should already
// be normalized.
func Backoff(cfg RetryConfig, attempt int) time.Duration {
	return backoff(cfg, attempt)
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// ensure *Client satisfies common interfaces at compile time.
var _ interface {
	ChainID(context.Context) (uint64, error)
	BlockNumber(context.Context) (uint64, error)
	Close()
} = (*Client)(nil)
