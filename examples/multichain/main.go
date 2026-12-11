// Command multichain demonstrates scanning Ethereum, Polygon and Arbitrum
// concurrently while sharing one Infura credit budget.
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

	chains := []monitor.ChainConfig{
		{
			ChainID:      chain.Ethereum().ChainID,
			Name:         chain.Ethereum().Name,
			RPCURL:       "https://mainnet.infura.io/v3/" + apiKey,
			TokenAddress: chain.Ethereum().USDT.Hex(),
			Provider:     "infura",
		},
		{
			ChainID:      chain.Polygon().ChainID,
			Name:         chain.Polygon().Name,
			RPCURL:       "https://polygon-mainnet.infura.io/v3/" + apiKey,
			TokenAddress: chain.Polygon().USDT.Hex(),
			Provider:     "infura",
		},
		{
			ChainID:      chain.Arbitrum().ChainID,
			Name:         chain.Arbitrum().Name,
			RPCURL:       "https://arbitrum-mainnet.infura.io/v3/" + apiKey,
			TokenAddress: chain.Arbitrum().USDT.Hex(),
			Provider:     "infura",
		},
	}

	cfg := monitor.Config{
		Chains: chains,
		Providers: map[string]monitor.ProviderConfig{
			"infura": {
				RequestsPerSecond: 10,
				RequestBurst:      5,
				// Space requests from all chains that share this key. Infura
				// charges 255 credits per eth_getLogs on a 500 credit/s budget,
				// so two chains polling at once would otherwise collide.
				MinRequestInterval: 250 * time.Millisecond,
				// Infura Free allows 500 credits/second. The SDK keeps 20%
				// headroom and enforces a strict rolling one-second window.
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
		BlockRange:     1000,
		MinBlockRange:  1,
		MaxBlockRange:  1000,
		ReorgDepth:     128,
		StaggerDelay:   250 * time.Millisecond,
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
			"chain_id", event.ChainID,
			"from", event.From,
			"to", event.To,
			"amount", event.Amount,
			"tx_hash", event.TxHash,
			"block", event.BlockNumber,
		)
		return nil
	})

	m.OnReorg(func(ctx context.Context, event monitor.ReorgEvent) error {
		logger.Warn("chain reorganization",
			"chain", event.ChainName,
			"fork_block", event.ForkBlock,
			"detected_block", event.DetectedBlock,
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
