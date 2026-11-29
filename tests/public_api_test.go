// Package tests contains black-box tests that use only the public SDK API.
package tests

import (
	"context"
	"math/big"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/internal/testrpc"
)

func TestPublicAPIFullFlow(t *testing.T) {
	token := common.HexToAddress("0xdAC17F958D2ee523a2206206994597C13D831ec7")
	chain := testrpc.New(1, 100, token, "USDT", 6)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	chain.AddTransfer(89, common.HexToHash("0x01"), 4, from, to, big.NewInt(12_345_678))
	srv := httptest.NewServer(chain.Handler())
	t.Cleanup(srv.Close)

	cfg := monitor.Config{
		Chains: []monitor.ChainConfig{
			{
				ChainID:      1,
				Name:         "Ethereum",
				RPCURL:       srv.URL,
				TokenAddress: token.Hex(),
				Provider:     "test",
			},
		},
		Providers: map[string]monitor.ProviderConfig{
			"test": {
				CreditsPerSecond:  500,
				CreditBurst:       500,
				DefaultCreditCost: 80,
				CreditCosts: map[string]int{
					"eth_chainId":          5,
					"eth_blockNumber":      80,
					"eth_getBlockByNumber": 80,
					"eth_call":             80,
					"eth_getLogs":          255,
				},
			},
		},
		PollInterval:   5 * time.Millisecond,
		Confirmations:  12,
		StaggerDelay:   time.Millisecond,
		PollJitter:     0.01,
		RequestTimeout: time.Second,
		CallbackRetry:  monitor.RetryConfig{MaxAttempts: 2, InitialDelay: time.Millisecond, MaxDelay: time.Millisecond, Multiplier: 2},
	}

	m, err := monitor.New(cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	events := make(chan monitor.TransferEvent, 1)
	m.OnTransfer(func(_ context.Context, event monitor.TransferEvent) error {
		events <- event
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
	case event := <-events:
		if event.ChainID != 1 || event.Amount != "12.345678" || event.RawAmount.Cmp(big.NewInt(12_345_678)) != 0 {
			t.Fatalf("event = %+v", event)
		}
		if event.From != from || event.To != to {
			t.Fatalf("addresses = %s/%s", event.From, event.To)
		}
		if event.TxHash != common.HexToHash("0x01") || event.LogIndex != 4 {
			t.Fatalf("tx/log = %s/%d", event.TxHash, event.LogIndex)
		}
		if event.Confirmations != 12 || event.Status != monitor.StatusConfirmed {
			t.Fatalf("confirmations/status = %d/%s", event.Confirmations, event.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
	}
}
