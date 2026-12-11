// Command gateway listens for ERC-20/TRC-20 Transfer events on the configured
// contracts and exposes them to other services over a websocket subscription
// API.
//
// Usage:
//
//	export INFURA_API_KEY=...
//	go run ./cmd/gateway -config cmd/gateway/gateway.example.json
//
// The websocket endpoint is /ws, health is /healthz, and limiter diagnostics
// are at /stats. The websocket API has no authentication in this version, so
// the default listen address is loopback.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
)

const defaultConfigPath = "gateway.json"

type options struct {
	configPath string
	listen     string
	logLevel   slog.Level
}

func main() {
	opts, err := parseOptions()
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			os.Exit(0)
		}
		fmt.Fprintf(os.Stderr, "gateway: %v\n", err)
		os.Exit(2)
	}

	cfg, err := loadConfig(opts.configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gateway: %v\n", err)
		os.Exit(2)
	}
	if opts.listen != "" {
		cfg.Listen = opts.listen
	}

	logger := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: opts.logLevel}))
	cfg.Monitor.Logger = monitor.NewSlogLogger(logger)

	mon, err := monitor.New(cfg.Monitor)
	if err != nil {
		logger.Error("invalid monitor configuration", "error", err)
		os.Exit(1)
	}

	server := newGatewayServer(mon, logger, cfg.Chains)
	mon.OnTransfer(func(_ context.Context, event monitor.TransferEvent) error {
		server.hub.broadcastTransfer(event)
		return nil
	})
	mon.OnReorg(func(_ context.Context, event monitor.ReorgEvent) error {
		server.hub.broadcastReorg(event)
		return nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Start validates every RPC endpoint and reads token metadata before the
	// websocket endpoint accepts subscriptions, so clients never receive
	// events for a chain that failed to initialize.
	if err := mon.Start(ctx); err != nil {
		logger.Error("start monitor", "error", err)
		os.Exit(1)
	}
	logger.Info("monitor started", "chains", len(cfg.Chains))

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		logger.Error("listen", "addr", cfg.Listen, "error", err)
		mon.Stop()
		_ = mon.Wait()
		os.Exit(1)
	}

	httpServer := &http.Server{
		Handler:           server.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("http server stopped", "error", err)
			stop()
		}
	}()
	logger.Info("gateway listening",
		"addr", listener.Addr().String(),
		"websocket", "ws://"+listener.Addr().String()+"/ws",
	)

	go func() {
		for err := range mon.Errors() {
			logger.Error("monitor error", "error", err)
		}
	}()

	<-ctx.Done()
	logger.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http shutdown", "error", err)
	}
	server.hub.closeAll()
	mon.Stop()
	if err := mon.Wait(); err != nil && !errors.Is(err, monitor.ErrNotStarted) {
		logger.Warn("monitor shutdown", "error", err)
	}
	logger.Info("gateway stopped")
}

func parseOptions() (options, error) {
	var opts options
	fs := flag.NewFlagSet("gateway", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	configDefault := os.Getenv("GATEWAY_CONFIG")
	if configDefault == "" {
		configDefault = defaultConfigPath
	}
	fs.StringVar(&opts.configPath, "config", configDefault, "path to the JSON config file")
	fs.StringVar(&opts.listen, "listen", os.Getenv("GATEWAY_LISTEN"), "override the listen address (host:port)")
	logLevel := fs.String("log-level", envOrDefault("GATEWAY_LOG_LEVEL", "info"), "debug, info, warn, or error")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return options{}, err
	}
	if err := opts.logLevel.UnmarshalText([]byte(*logLevel)); err != nil {
		return options{}, fmt.Errorf("invalid -log-level %q (use debug, info, warn, or error)", *logLevel)
	}
	return opts, nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
