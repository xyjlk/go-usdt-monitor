// Command basic demonstrates listening for every USDT Transfer on Ethereum
// Mainnet using an Infura endpoint.
package main

import (
	"context"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/chain"
)

func main() {
	apiKey := os.Getenv("INFURA_API_KEY")
	if apiKey == "" {
		log.Fatal("set INFURA_API_KEY to run this example")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := monitor.NewSlogLogger(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	cfg := monitor.Config{
		Chains: []monitor.ChainConfig{
			{
				ChainID:      chain.Ethereum().ChainID,
				Name:         chain.Ethereum().Name,
				RPCURL:       "https://mainnet.infura.io/v3/" + apiKey,
				TokenAddress: chain.Ethereum().USDT.Hex(),
				Provider:     "infura",
			},
		},
		Providers: map[string]monitor.ProviderConfig{
			"infura": {
				RequestsPerSecond: 10,
				RequestBurst:      5,
				// Infura Free is limited to 500 credits/second. These values
				// are configuration, not SDK hard-coded policy. The SDK uses
				// a strict rolling window and 20% headroom.
				CreditsPerSecond:   500,
				CreditWindow:       time.Second,
				CreditSafetyFactor: 0.8,
				DefaultCreditCost:  80,
				CreditCosts: map[string]int{
					"eth_chainId":          5,
					"eth_blockNumber":      80,
					"eth_getBlockByNumber": 80,
					"eth_call":             80,
					"eth_getLogs":          255,
				},
			},
		},
		PollInterval:   30 * time.Second,
		Confirmations:  12,
		BlockRange:     50,
		MinBlockRange:  1,
		MaxBlockRange:  1000,
		ReorgDepth:     128,
		RequestTimeout: 30 * time.Second,
		Logger:         logger,
	}

	m, err := monitor.New(cfg)
	if err != nil {
		log.Fatal(err)
	}

	m.OnTransfer(func(ctx context.Context, event monitor.TransferEvent) error {
		logger.Info("USDT transfer",
			"chain", event.ChainName,
			"symbol", event.Symbol,
			"from", event.From,
			"to", event.To,
			"amount", event.Amount,
			"tx_hash", event.TxHash,
			"block", event.BlockNumber,
			"confirmations", event.Confirmations,
			"status", event.Status,
		)
		return nil
	})

	m.OnReorg(func(ctx context.Context, event monitor.ReorgEvent) error {
		logger.Warn("chain reorganization",
			"chain", event.ChainName,
			"fork_block", event.ForkBlock,
			"detected_block", event.DetectedBlock,
			"old_hash", event.OldBlockHash,
			"new_hash", event.NewBlockHash,
		)
		return nil
	})

	if err := m.Start(ctx); err != nil {
		log.Fatal(err)
	}

	go func() {
		for err := range m.Errors() {
			logger.Error("monitor error", "error", err)
		}
	}()

	if err := m.Wait(); err != nil {
		log.Fatal(err)
	}
}
