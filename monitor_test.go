package monitor

import (
	"context"
	"errors"
	"math/big"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/xyjlk/go-usdt-monitor/internal/testrpc"
	"github.com/xyjlk/go-usdt-monitor/parser"
)

func newTestServer(t *testing.T, chain *testrpc.Chain) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(chain.Handler())
	t.Cleanup(srv.Close)
	return srv
}

func testMonitorConfig(chains ...ChainConfig) Config {
	return Config{
		Chains:         chains,
		PollInterval:   10 * time.Millisecond,
		Confirmations:  12,
		StaggerDelay:   time.Millisecond,
		PollJitter:     0.01,
		RequestTimeout: 2 * time.Second,
		Retry: RetryConfig{
			MaxAttempts:  2,
			InitialDelay: time.Millisecond,
			MaxDelay:     2 * time.Millisecond,
			Multiplier:   2,
		},
		CallbackRetry: RetryConfig{
			MaxAttempts:  2,
			InitialDelay: time.Millisecond,
			MaxDelay:     2 * time.Millisecond,
			Multiplier:   2,
		},
	}
}

func TestMonitorStartRequiresTransferHandler(t *testing.T) {
	chain := testrpc.New(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	srv := newTestServer(t, chain)
	m, err := New(testMonitorConfig(ChainConfig{
		ChainID:      1,
		Name:         "Ethereum",
		RPCURL:       srv.URL,
		TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := m.Start(context.Background()); !errors.Is(err, ErrNoTransferHandler) {
		t.Fatalf("Start() error = %v, want ErrNoTransferHandler", err)
	}
}

func TestMonitorWaitBeforeStart(t *testing.T) {
	chain := testrpc.New(1, 100, common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7"), "USDT", 6)
	srv := newTestServer(t, chain)
	m, err := New(testMonitorConfig(ChainConfig{
		ChainID:      1,
		RPCURL:       srv.URL,
		TokenAddress: "0xdAC17F958D2ee523a2206206994597C13D831ec7",
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := m.Wait(); !errors.Is(err, ErrNotStarted) {
		t.Fatalf("Wait() error = %v, want ErrNotStarted", err)
	}
}

func TestMonitorStartChainIDMismatch(t *testing.T) {
	chain := testrpc.New(137, 100, common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F"), "USDT", 6)
	srv := newTestServer(t, chain)
	m, err := New(testMonitorConfig(ChainConfig{
		ChainID:      1,
		RPCURL:       srv.URL,
		TokenAddress: "0xc2132D05D31c914a87C6611C10748AEb04B58e8F",
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	m.OnTransfer(func(context.Context, TransferEvent) error { return nil })
	err = m.Start(context.Background())
	if !errors.Is(err, ErrChainIDMismatch) {
		t.Fatalf("Start() error = %v, want ErrChainIDMismatch", err)
	}
}

func TestMonitorEndToEndMultiChain(t *testing.T) {
	ethToken := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	polygonToken := common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F")
	eth := testrpc.New(1, 100, ethToken, "USDT", 6)
	polygon := testrpc.New(137, 200, polygonToken, "USDT", 6)
	eth.AddTransfer(89, common.HexToHash("0xeth"), 0, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1_500_000))
	polygon.AddTransfer(189, common.HexToHash("0xpolygon"), 1, common.HexToAddress("0x3333333333333333333333333333333333333333"), common.HexToAddress("0x4444444444444444444444444444444444444444"), big.NewInt(2_250_000))

	ethSrv := newTestServer(t, eth)
	polygonSrv := newTestServer(t, polygon)

	cfg := testMonitorConfig(
		ChainConfig{ChainID: 1, Name: "Ethereum", RPCURL: ethSrv.URL, TokenAddress: ethToken.Hex()},
		ChainConfig{ChainID: 137, Name: "Polygon", RPCURL: polygonSrv.URL, TokenAddress: polygonToken.Hex()},
	)
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	var mu sync.Mutex
	events := make(map[uint64]TransferEvent)
	done := make(chan struct{}, 2)
	m.OnTransfer(func(_ context.Context, event TransferEvent) error {
		mu.Lock()
		events[event.ChainID] = event
		mu.Unlock()
		done <- struct{}{}
		return nil
	})
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		m.Stop()
		_ = m.Wait()
	}()

	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for events")
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got := events[1]; got.Amount != "1.5" || got.Symbol != "USDT" || got.Confirmations != 12 || got.Status != StatusConfirmed {
		t.Errorf("Ethereum event = %+v", got)
	}
	if got := events[137]; got.Amount != "2.25" || got.ChainName != "Polygon" || got.Confirmations != 12 {
		t.Errorf("Polygon event = %+v", got)
	}
}

func TestMonitorCallbacksDoNotBlockAcrossChains(t *testing.T) {
	ethToken := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	polygonToken := common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F")
	eth := testrpc.New(1, 100, ethToken, "USDT", 6)
	polygon := testrpc.New(137, 200, polygonToken, "USDT", 6)
	eth.AddTransfer(89, common.HexToHash("0xeth"), 0, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1))
	polygon.AddTransfer(189, common.HexToHash("0xpolygon"), 0, common.HexToAddress("0x3333333333333333333333333333333333333333"), common.HexToAddress("0x4444444444444444444444444444444444444444"), big.NewInt(1))

	ethSrv := newTestServer(t, eth)
	polygonSrv := newTestServer(t, polygon)
	m, err := New(testMonitorConfig(
		ChainConfig{ChainID: 1, RPCURL: ethSrv.URL, TokenAddress: ethToken.Hex()},
		ChainConfig{ChainID: 137, RPCURL: polygonSrv.URL, TokenAddress: polygonToken.Hex()},
	))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	entered := make(chan struct{}, 1)
	unblock := make(chan struct{})
	polygonDone := make(chan struct{}, 1)
	m.OnTransfer(func(_ context.Context, event TransferEvent) error {
		if event.ChainID == 1 {
			entered <- struct{}{}
			<-unblock
			return nil
		}
		polygonDone <- struct{}{}
		return nil
	})
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		m.Stop()
		_ = m.Wait()
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Ethereum callback did not start")
	}
	select {
	case <-polygonDone:
		// Good: Polygon advanced while Ethereum was blocked.
	case <-time.After(2 * time.Second):
		t.Fatal("Polygon scan was blocked by the Ethereum callback")
	}
	close(unblock)
}

func TestMonitorSharesProviderLimiter(t *testing.T) {
	ethToken := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	polygonToken := common.HexToAddress("0xc2132D05D31c914a87C6611C10748AEb04B58e8F")
	eth := testrpc.New(1, 100, ethToken, "USDT", 6)
	polygon := testrpc.New(137, 200, polygonToken, "USDT", 6)
	ethSrv := newTestServer(t, eth)
	polygonSrv := newTestServer(t, polygon)

	cfg := testMonitorConfig(
		ChainConfig{ChainID: 1, Provider: "infura", RPCURL: ethSrv.URL, TokenAddress: ethToken.Hex()},
		ChainConfig{ChainID: 137, Provider: "infura", RPCURL: polygonSrv.URL, TokenAddress: polygonToken.Hex()},
	)
	cfg.Providers = map[string]ProviderConfig{
		"infura": {
			RequestsPerSecond: 100,
			RequestBurst:      100,
			CreditsPerSecond:  500,
			CreditBurst:       500,
			DefaultCreditCost: 80,
			CreditCosts: map[string]int{
				"eth_getLogs":          255,
				"eth_getBlockByNumber": 80,
				"eth_blockNumber":      80,
				"eth_call":             80,
				"eth_chainId":          5,
			},
		},
	}
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	m.OnTransfer(func(context.Context, TransferEvent) error { return nil })
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer func() {
		m.Stop()
		_ = m.Wait()
	}()

	limiter := m.limiters["infura"]
	if limiter == nil {
		t.Fatal("shared limiter was not created")
	}
	if len(m.clients) != 2 {
		t.Fatalf("clients = %d, want 2", len(m.clients))
	}
	if m.clients[0].Limiter() != limiter || m.clients[1].Limiter() != limiter {
		t.Fatal("chains with the same provider do not share one limiter")
	}

	stats := m.LimiterStats()
	if _, ok := stats["infura"]; !ok {
		t.Fatal("LimiterStats() did not expose the infura provider")
	}
	if stats["infura"].EffectiveCreditsPerSecond <= 0 {
		t.Fatalf("EffectiveCreditsPerSecond = %v, want > 0", stats["infura"].EffectiveCreditsPerSecond)
	}
}

func TestMonitorStartStopLifecycle(t *testing.T) {
	ethToken := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	chain := testrpc.New(1, 100, ethToken, "USDT", 6)
	srv := newTestServer(t, chain)
	m, err := New(testMonitorConfig(ChainConfig{
		ChainID: 1, RPCURL: srv.URL, TokenAddress: ethToken.Hex(),
	}))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	m.OnTransfer(func(context.Context, TransferEvent) error { return nil })
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := m.Start(context.Background()); !errors.Is(err, ErrAlreadyStarted) {
		t.Fatalf("second Start() error = %v, want ErrAlreadyStarted", err)
	}
	m.Stop()
	waited := make(chan error, 1)
	go func() { waited <- m.Wait() }()
	select {
	case err := <-waited:
		if err != nil {
			t.Fatalf("Wait() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Wait() did not return after Stop")
	}
	if err := m.Start(context.Background()); !errors.Is(err, ErrStopped) {
		t.Fatalf("Start() after Stop error = %v, want ErrStopped", err)
	}
}

func TestMonitorReorgCallbackPublicFlow(t *testing.T) {
	ethToken := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	chain := testrpc.New(1, 100, ethToken, "USDT", 6)
	oldTx := common.HexToHash("0xold")
	chain.AddTransfer(89, oldTx, 0, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1))
	srv := newTestServer(t, chain)

	cfg := testMonitorConfig(ChainConfig{
		ChainID: 1, Name: "Ethereum", RPCURL: srv.URL, TokenAddress: ethToken.Hex(),
	})
	cfg.ReorgDepth = 2
	m, err := New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	transfers := make(chan TransferEvent, 4)
	reorgs := make(chan ReorgEvent, 2)
	m.OnTransfer(func(_ context.Context, event TransferEvent) error {
		transfers <- event
		return nil
	})
	m.OnReorg(func(_ context.Context, event ReorgEvent) error {
		reorgs <- event
		return nil
	})
	if err := m.Start(context.Background()); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	go func() {
		for err := range m.Errors() {
			t.Logf("monitor error: %v", err)
		}
	}()
	defer func() {
		m.Stop()
		_ = m.Wait()
	}()

	select {
	case event := <-transfers:
		if event.TxHash != oldTx {
			t.Fatalf("first tx = %s, want %s", event.TxHash, oldTx)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial transfer")
	}

	newHash := common.HexToHash("0xabababababababababababababababababababababababababababababababab")
	newLog := types.Log{
		Topics: []common.Hash{
			parser.TransferTopic,
			common.BytesToHash(common.HexToAddress("0x3333333333333333333333333333333333333333").Bytes()),
			common.BytesToHash(common.HexToAddress("0x4444444444444444444444444444444444444444").Bytes()),
		},
		Data:    common.LeftPadBytes(big.NewInt(7).Bytes(), 32),
		TxHash:  common.HexToHash("0xcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"),
		TxIndex: 0,
		Index:   0,
	}
	chain.ReplaceBlock(89, newHash, []types.Log{newLog})

	select {
	case event := <-reorgs:
		if event.DetectedBlock != 89 {
			t.Fatalf("reorg detected block = %d, want 89", event.DetectedBlock)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reorg callback")
	}

	select {
	case event := <-transfers:
		if event.TxHash != newLog.TxHash || event.BlockHash != newHash {
			t.Fatalf("canonical event = tx %s block %s, want %s/%s", event.TxHash, event.BlockHash, newLog.TxHash, newHash)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for canonical transfer after reorg")
	}
}
