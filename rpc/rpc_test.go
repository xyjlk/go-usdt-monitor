package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcRequest struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      json.RawMessage   `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type scriptedServer struct {
	t       *testing.T
	handler func(method string, params []json.RawMessage) (any, *jsonRPCError)
	calls   atomic.Int32
	seen    []string
}

func newScriptedServer(t *testing.T, handler func(string, []json.RawMessage) (any, *jsonRPCError)) (*scriptedServer, *httptest.Server) {
	t.Helper()
	s := &scriptedServer{t: t, handler: handler}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.calls.Add(1)
		var req rpcRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		s.seen = append(s.seen, req.Method)
		result, rpcErr := s.handler(req.Method, req.Params)
		w.Header().Set("Content-Type", "application/json")
		if rpcErr != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   rpcErr,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  result,
		})
	}))
	t.Cleanup(srv.Close)
	return s, srv
}

func testRetry() RetryConfig {
	return RetryConfig{
		MaxAttempts:  3,
		InitialDelay: time.Millisecond,
		MaxDelay:     5 * time.Millisecond,
		Multiplier:   2,
		Jitter:       0,
	}
}

func newTestClient(t *testing.T, url string, opts ...func(*Config)) *Client {
	t.Helper()
	cfg := Config{
		URL:            url,
		ChainID:        1,
		Retry:          testRetry(),
		RequestTimeout: time.Second,
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	c, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestClientChainIDAndBlockNumber(t *testing.T) {
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		switch method {
		case "eth_chainId":
			return "0x1", nil
		case "eth_blockNumber":
			return "0x2a", nil
		default:
			return nil, &jsonRPCError{Code: -32601, Message: "method not found"}
		}
	})
	c := newTestClient(t, srv.URL)

	chainID, err := c.ChainID(context.Background())
	if err != nil {
		t.Fatalf("ChainID() error = %v", err)
	}
	if chainID != 1 {
		t.Fatalf("ChainID() = %d, want 1", chainID)
	}

	block, err := c.BlockNumber(context.Background())
	if err != nil {
		t.Fatalf("BlockNumber() error = %v", err)
	}
	if block != 42 {
		t.Fatalf("BlockNumber() = %d, want 42", block)
	}
}

func TestFilterLogsRequestShape(t *testing.T) {
	topic := common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef")
	token := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	var gotFilter map[string]any

	_, srv := newScriptedServer(t, func(method string, params []json.RawMessage) (any, *jsonRPCError) {
		if method != "eth_getLogs" {
			t.Fatalf("unexpected method %q", method)
		}
		if err := json.Unmarshal(params[0], &gotFilter); err != nil {
			t.Fatalf("decode filter: %v", err)
		}
		return []types.Log{}, nil
	})
	c := newTestClient(t, srv.URL)

	if _, err := c.FilterLogs(context.Background(), token, 100, 110, topic); err != nil {
		t.Fatalf("FilterLogs() error = %v", err)
	}
	if gotFilter["fromBlock"] != "0x64" {
		t.Errorf("fromBlock = %v, want 0x64", gotFilter["fromBlock"])
	}
	if gotFilter["toBlock"] != "0x6e" {
		t.Errorf("toBlock = %v, want 0x6e", gotFilter["toBlock"])
	}
	if gotFilter["address"] != strings.ToLower(token.Hex()) && gotFilter["address"] != token.Hex() {
		t.Errorf("address = %v, want %s", gotFilter["address"], token)
	}
	topics, ok := gotFilter["topics"].([]any)
	if !ok || len(topics) != 1 {
		t.Fatalf("topics = %#v, want exactly one Transfer topic and no address filters", gotFilter["topics"])
	}
	if topics[0] != strings.ToLower(topic.Hex()) && topics[0] != topic.Hex() {
		t.Errorf("topic = %v, want %s", topics[0], topic)
	}
}

func TestHTTP429IsRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req rpcRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"error":   map[string]any{"code": -32005, "message": "Too Many Requests"},
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  "0x2a",
		})
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)
	block, err := c.BlockNumber(context.Background())
	if err != nil {
		t.Fatalf("BlockNumber() error = %v", err)
	}
	if block != 42 {
		t.Fatalf("BlockNumber() = %d, want 42", block)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestJSONRPCRateLimitIsRetried(t *testing.T) {
	var calls atomic.Int32
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		if calls.Add(1) == 1 {
			return nil, &jsonRPCError{Code: -32005, Message: "Too Many Requests"}
		}
		return "0x2a", nil
	})
	c := newTestClient(t, srv.URL)
	if _, err := c.BlockNumber(context.Background()); err != nil {
		t.Fatalf("BlockNumber() error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestTooManyResultsIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		calls.Add(1)
		return nil, &jsonRPCError{
			Code:    -32005,
			Message: "query returned more than 10000 results. Try with this block range [0x1, 0x2]",
		}
	})
	c := newTestClient(t, srv.URL)
	_, err := c.FilterLogs(context.Background(), common.Address{}, 1, 2, common.Hash{})
	if err == nil {
		t.Fatal("FilterLogs() error = nil, want error")
	}
	if KindOf(err) != KindRangeTooLarge {
		t.Fatalf("KindOf() = %q, want %q (err: %v)", KindOf(err), KindRangeTooLarge, err)
	}
	if !IsRangeTooLarge(err) {
		t.Fatal("IsRangeTooLarge() = false, want true")
	}
	if IsRetryable(err) {
		t.Fatal("IsRetryable() = true, want false")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry for range errors)", calls.Load())
	}
}

func TestQueryTimeoutIsRangeErrorAndNotRetried(t *testing.T) {
	var calls atomic.Int32
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		calls.Add(1)
		return nil, &jsonRPCError{Code: -32005, Message: "query timeout exceeded"}
	})
	c := newTestClient(t, srv.URL)
	_, err := c.FilterLogs(context.Background(), common.Address{}, 1, 2, common.Hash{})
	if err == nil {
		t.Fatal("FilterLogs() error = nil, want error")
	}
	if KindOf(err) != KindRangeTooLarge {
		t.Fatalf("KindOf() = %q, want %q (err: %v)", KindOf(err), KindRangeTooLarge, err)
	}
	if IsRetryable(err) {
		t.Fatal("IsRetryable() = true, want false (the scanner must shrink the range instead)")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1 (no retry for query timeout)", calls.Load())
	}
}

func TestHTTP500IsRetriedThenFails(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("upstream unavailable"))
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)
	_, err := c.BlockNumber(context.Background())
	if err == nil {
		t.Fatal("BlockNumber() error = nil, want error")
	}
	if KindOf(err) != KindUnavailable {
		t.Fatalf("KindOf() = %q, want %q (err: %v)", KindOf(err), KindUnavailable, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestInvalidParamsIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		calls.Add(1)
		return nil, &jsonRPCError{Code: -32602, Message: "invalid argument 0"}
	})
	c := newTestClient(t, srv.URL)
	_, err := c.BlockNumber(context.Background())
	if err == nil {
		t.Fatal("BlockNumber() error = nil, want error")
	}
	if KindOf(err) != KindInvalidArgument {
		t.Fatalf("KindOf() = %q, want %q", KindOf(err), KindInvalidArgument)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestRequestTimeoutIsRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":"0x2a"}`))
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, func(cfg *Config) {
		cfg.RequestTimeout = 5 * time.Millisecond
	})
	_, err := c.BlockNumber(context.Background())
	if err == nil {
		t.Fatal("BlockNumber() error = nil, want timeout")
	}
	if KindOf(err) != KindTimeout {
		t.Fatalf("KindOf() = %q, want %q (err: %v)", KindOf(err), KindTimeout, err)
	}
	if calls.Load() != 3 {
		t.Fatalf("calls = %d, want 3", calls.Load())
	}
}

func TestCanceledContextIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(50 * time.Millisecond)
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL, func(cfg *Config) {
		cfg.RequestTimeout = time.Second
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.BlockNumber(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("BlockNumber() error = %v, want context.Canceled", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("calls = %d, want 0", calls.Load())
	}
}

func TestErrorDoesNotLeakRPCURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("failed"))
	}))
	t.Cleanup(srv.Close)

	url := srv.URL + "/v3/super-secret-api-key"
	c := newTestClient(t, url)
	_, err := c.BlockNumber(context.Background())
	if err == nil {
		t.Fatal("BlockNumber() error = nil, want error")
	}
	if strings.Contains(err.Error(), "super-secret-api-key") {
		t.Fatalf("error leaked the RPC URL: %v", err)
	}
}

func TestProviderLimiterCosts(t *testing.T) {
	cfg := ProviderConfig{
		CreditsPerSecond:  5000,
		CreditBurst:       1000,
		DefaultCreditCost: 80,
		CreditCosts: map[string]int{
			"eth_getLogs":              255,
			"eth_blockNumber":          80,
			"eth_getBlockByNumber":     80,
			"eth_call":                 80,
			"eth_chainId":              5,
			"eth_getBlockByHash":       80,
			"eth_getBlockReceipts":     1000,
			"eth_getFilterChanges":     140,
			"eth_getFilterLogs":        255,
			"eth_getTransactionByHash": 80,
		},
	}
	limiter, err := NewProviderLimiter(cfg)
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	pl, ok := limiter.(*providerLimiter)
	if !ok {
		t.Fatalf("limiter type = %T", limiter)
	}
	if got := pl.cost("eth_getLogs"); got != 255 {
		t.Errorf("eth_getLogs cost = %d, want 255", got)
	}
	if got := pl.cost("eth_chainId"); got != 5 {
		t.Errorf("eth_chainId cost = %d, want 5", got)
	}
	if got := pl.cost("eth_unknown"); got != 80 {
		t.Errorf("default cost = %d, want 80", got)
	}
}

func TestProviderLimiterRejectsImpossibleBurst(t *testing.T) {
	_, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:  500,
		CreditBurst:       100,
		DefaultCreditCost: 255,
	})
	if err == nil {
		t.Fatal("NewProviderLimiter() error = nil, want burst validation error")
	}
}

func TestProviderLimiterCanceledWait(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:   100,
		CreditSafetyFactor: 1,
		DefaultCreditCost:  100,
	})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	if err := limiter.Wait(context.Background(), 1, "eth_call"); err != nil {
		t.Fatalf("first Wait() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Wait(ctx, 1, "eth_call"); !errors.Is(err, context.Canceled) {
		t.Fatalf("second Wait() error = %v, want context.Canceled", err)
	}
}

func TestClientRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{name: "empty URL", cfg: Config{ChainID: 1}},
		{name: "non-http URL", cfg: Config{URL: "ftp://example.com", ChainID: 1}},
		{name: "zero chain ID", cfg: Config{URL: "http://example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(context.Background(), tt.cfg); err == nil {
				t.Fatal("New() error = nil, want error")
			}
		})
	}
}

func TestHTTP400TooManyResultsIsRangeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32005,"message":"query returned more than 10000 results"}}`))
	}))
	t.Cleanup(srv.Close)

	c := newTestClient(t, srv.URL)
	_, err := c.FilterLogs(context.Background(), common.Address{}, 1, 2, common.Hash{})
	if !IsRangeTooLarge(err) {
		t.Fatalf("error = %v, want range too large", err)
	}
}

func TestJSONRPCTimeoutMessageIsTimeout(t *testing.T) {
	_, srv := newScriptedServer(t, func(string, []json.RawMessage) (any, *jsonRPCError) {
		return nil, &jsonRPCError{Code: -32000, Message: "execution timeout"}
	})
	c := newTestClient(t, srv.URL)
	_, err := c.BlockNumber(context.Background())
	if KindOf(err) != KindTimeout {
		t.Fatalf("KindOf() = %q, want timeout (err: %v)", KindOf(err), err)
	}
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("errors.Is(ErrTimeout) = false")
	}
}

func TestRateLimitIsRecordedWithLocalWindowSnapshot(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:   100_000,
		CreditSafetyFactor: 1,
		CreditWindow:       time.Second,
		DefaultCreditCost:  10,
	})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	_, srv := newScriptedServer(t, func(string, []json.RawMessage) (any, *jsonRPCError) {
		return nil, &jsonRPCError{Code: -32005, Message: "Too Many Requests"}
	})
	c := newTestClient(t, srv.URL, func(cfg *Config) {
		cfg.Limiter = limiter
		cfg.Retry.MaxAttempts = 1
	})
	if _, err := c.BlockNumber(context.Background()); err == nil {
		t.Fatal("BlockNumber() error = nil, want rate limit error")
	}
	stats := limiter.(*providerLimiter).Stats()
	if stats.RateLimitEvents != 1 {
		t.Fatalf("RateLimitEvents = %d, want 1", stats.RateLimitEvents)
	}
	if stats.LastRateLimitChainID != 1 || stats.LastRateLimitMethod != "eth_blockNumber" {
		t.Fatalf("last rate limit = %d/%s", stats.LastRateLimitChainID, stats.LastRateLimitMethod)
	}
	if stats.LastRateLimitWindowCredits == 0 {
		t.Fatal("local window snapshot was not recorded")
	}
}

func TestFilterLogsParsesProviderBlockTimestamp(t *testing.T) {
	log := map[string]any{
		"address":          "0xdac17f958d2ee523a2206206994597c13d831ec7",
		"topics":           []string{"0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"},
		"data":             "0x0000000000000000000000000000000000000000000000000000000000000001",
		"blockNumber":      "0x64",
		"blockHash":        "0x0000000000000000000000000000000000000000000000000000000000000001",
		"transactionHash":  "0x0000000000000000000000000000000000000000000000000000000000000002",
		"transactionIndex": "0x1",
		"logIndex":         "0x2",
		"removed":          false,
		"blockTimestamp":   "0x6b0cabb7",
	}
	_, srv := newScriptedServer(t, func(method string, _ []json.RawMessage) (any, *jsonRPCError) {
		return []any{log}, nil
	})
	c := newTestClient(t, srv.URL)
	logs, err := c.FilterLogs(context.Background(), common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), 100, 100, common.Hash{})
	if err != nil {
		t.Fatalf("FilterLogs() error = %v", err)
	}
	if len(logs) != 1 {
		t.Fatalf("logs = %d, want 1", len(logs))
	}
	if logs[0].BlockTimestamp != 0x6b0cabb7 {
		t.Fatalf("BlockTimestamp = %x, want 6b0cabb7", logs[0].BlockTimestamp)
	}
	if logs[0].BlockNumber != 100 || logs[0].TxIndex != 1 || logs[0].Index != 2 {
		t.Fatalf("decoded log = %+v", logs[0].Log)
	}
}
