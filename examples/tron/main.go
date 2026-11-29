// Command tron demonstrates scanning the Tether TRC-20 USDT contract on Tron
// Mainnet through Tron's Ethereum-compatible JSON-RPC endpoint.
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
	rpcURL := os.Getenv("TRON_RPC_URL")
	if rpcURL == "" {
		log.Fatal("set TRON_RPC_URL to a Tron Ethereum-compatible /jsonrpc endpoint")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := monitor.NewSlogLogger(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	tron := chain.Tron()
	cfg := monitor.Config{
		Chains: []monitor.ChainConfig{
			{
				ChainID:      tron.ChainID,
				Name:         tron.Name,
				RPCURL:       rpcURL,
				TokenAddress: tron.USDTBase58,
				Provider:     "chainstack",
			},
		},
		Providers: map[string]monitor.ProviderConfig{
			"chainstack": {
				RequestsPerSecond: 5,
				RequestBurst:      2,
			},
		},
		PollInterval:   15 * time.Second,
		Confirmations:  20, // Tron solidified blocks are commonly ~19 blocks deep.
		BlockRange:     50,
		MinBlockRange:  1,
		MaxBlockRange:  200,
		StaggerDelay:   0,
		RequestTimeout: 30 * time.Second,
		Logger:         logger,
	}

	m, err := monitor.New(cfg)
	if err != nil {
		log.Fatal(err)
	}

	m.OnTransfer(func(ctx context.Context, event monitor.TransferEvent) error {
		logger.Info("TRC-20 USDT transfer",
			"chain", event.ChainName,
			"from", chain.TronAddressFromHex(event.From),
			"to", chain.TronAddressFromHex(event.To),
			"amount", event.Amount,
			"tx_hash", event.TxHash,
			"block", event.BlockNumber,
			"confirmations", event.Confirmations,
			"status", event.Status,
		)
		return nil
	})

	m.OnReorg(func(ctx context.Context, event monitor.ReorgEvent) error {
		logger.Warn("Tron chain reorganization",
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
