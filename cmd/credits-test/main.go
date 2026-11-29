// Command credits-test runs the SDK against one or more Infura chains and
// visualizes provider credit usage in a live terminal UI.
//
// Usage:
//
//	export INFURA_API_KEY=...
//	go run ./cmd/credits-test -poll 10s -duration 2m
//
// If -apikey is omitted and INFURA_API_KEY is unset, the program prompts for
// the key on stdin. The key is never printed.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/chain"
)

type chainEndpoint struct {
	info chain.Info
	url  string
}

type cliOptions struct {
	apiKey     string
	poll       time.Duration
	duration   time.Duration
	chains     string
	credits    int
	safety     float64
	window     time.Duration
	rps        float64
	rpsBurst   int
	confirm    uint64
	blockRange uint64
	maxRange   uint64
	logLevel   slog.Level
	plain      bool
	timestamp  monitor.TimestampMode
}

func main() {
	opts, err := parseOptions()
	if err != nil {
		fmt.Fprintf(os.Stderr, "credits-test: %v\n", err)
		os.Exit(2)
	}
	endpoints, err := buildChains(opts.chains, opts.apiKey)
	if err != nil {
		fmt.Fprintf(os.Stderr, "credits-test: %v\n", err)
		os.Exit(2)
	}

	useTUI := !opts.plain && term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stdin.Fd())
	var (
		logCh  chan logEntry
		logger monitor.Logger
	)
	if useTUI {
		logCh = make(chan logEntry, 512)
		logger = newChannelLogger(opts.logLevel, logCh)
	} else {
		logger = newPlainLogger(opts.logLevel)
	}

	if opts.timestamp == monitor.TimestampAuto {
		for _, endpoint := range endpoints {
			if endpoint.info.ChainID == 137 || endpoint.info.ChainID == 42161 {
				msg := "Infura does not include blockTimestamp on Polygon/Arbitrum; auto will fetch eth_getBlockByNumber for exact timestamps. Use -timestamp-mode none to avoid those calls."
				fmt.Fprintln(os.Stderr, "note: "+msg)
				logger.Warn(msg, "chains", "polygon/arbitrum", "timestamp_mode", "auto")
				break
			}
		}
	}

	m, err := monitor.New(buildConfig(opts, endpoints, logger))
	if err != nil {
		fmt.Fprintf(os.Stderr, "credits-test: %v\n", err)
		os.Exit(2)
	}

	var transfers atomic.Int64
	m.OnTransfer(func(_ context.Context, _ monitor.TransferEvent) error {
		transfers.Add(1)
		return nil
	})
	m.OnReorg(func(_ context.Context, event monitor.ReorgEvent) error {
		logger.Warn("chain reorganization",
			"chain", event.ChainName,
			"chain_id", event.ChainID,
			"fork_block", event.ForkBlock,
			"detected_block", event.DetectedBlock,
		)
		return nil
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if opts.duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.duration)
		defer cancel()
	}

	if useTUI {
		fmt.Fprintln(os.Stderr, "starting monitor and validating chain metadata...")
	}
	if err := m.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "credits-test: start monitor: %v\n", err)
		os.Exit(1)
	}

	if useTUI {
		chainNames := make([]string, 0, len(endpoints))
		for _, endpoint := range endpoints {
			chainNames = append(chainNames, endpoint.info.Name)
		}
		model := newUIModel(ctx, m, logCh, &transfers, opts, chainNames)
		program := tea.NewProgram(model, tea.WithAltScreen())
		if _, err := program.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "credits-test: UI error: %v\n", err)
		}
		m.Stop()
		_ = m.Wait()
		printFinalSummary(os.Stdout, m, transfers.Load())
		return
	}

	runPlain(ctx, m, opts, &transfers)
}

func parseOptions() (cliOptions, error) {
	var opts cliOptions
	var logLevel string
	var timestampMode string
	fs := flag.NewFlagSet("credits-test", flag.ContinueOnError)
	fs.StringVar(&opts.apiKey, "apikey", "", "Infura API key (default: INFURA_API_KEY; if empty, prompt)")
	fs.DurationVar(&opts.poll, "poll", 10*time.Second, "scan poll interval")
	fs.DurationVar(&opts.duration, "duration", 0, "test duration; 0 means until Ctrl+C")
	fs.StringVar(&opts.chains, "chains", "ethereum,polygon,arbitrum", "comma-separated: ethereum,polygon,arbitrum")
	fs.IntVar(&opts.credits, "credits", 500, "provider credits per second")
	fs.Float64Var(&opts.safety, "safety", 0.8, "fraction of credits/s the SDK may use, in (0,1]")
	fs.DurationVar(&opts.window, "window", time.Second, "credit accounting and UI refresh window")
	fs.Float64Var(&opts.rps, "rps", 10, "optional request-count limit; 0 disables")
	fs.IntVar(&opts.rpsBurst, "rps-burst", 5, "request-count burst")
	fs.Uint64Var(&opts.confirm, "confirmations", 12, "confirmation depth")
	fs.Uint64Var(&opts.blockRange, "block-range", 50, "initial eth_getLogs range")
	fs.Uint64Var(&opts.maxRange, "max-block-range", 1000, "maximum adaptive range")
	fs.StringVar(&logLevel, "log-level", "info", "debug, info, warn, or error")
	fs.StringVar(&timestampMode, "timestamp-mode", "auto", "auto, block, or none: how event timestamps are resolved")
	fs.BoolVar(&opts.plain, "plain", false, "disable the TUI and print a plain dashboard")
	if err := fs.Parse(os.Args[1:]); err != nil {
		return opts, err
	}

	opts.apiKey = strings.TrimSpace(opts.apiKey)
	if opts.apiKey == "" {
		opts.apiKey = strings.TrimSpace(os.Getenv("INFURA_API_KEY"))
	}
	if opts.apiKey == "" {
		fmt.Fprint(os.Stderr, "Infura API key: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			return opts, fmt.Errorf("read API key: %w", err)
		}
		opts.apiKey = strings.TrimSpace(line)
	}
	if opts.apiKey == "" {
		return opts, errors.New("an Infura API key is required")
	}
	if opts.poll <= 0 {
		return opts, errors.New("-poll must be greater than zero")
	}
	if opts.duration < 0 {
		return opts, errors.New("-duration must not be negative")
	}
	if opts.window <= 0 {
		opts.window = time.Second
	}
	if opts.window < 100*time.Millisecond {
		opts.window = 100 * time.Millisecond
	}
	if err := opts.logLevel.UnmarshalText([]byte(logLevel)); err != nil {
		return opts, fmt.Errorf("invalid -log-level %q", logLevel)
	}
	opts.timestamp = monitor.TimestampMode(timestampMode)
	switch opts.timestamp {
	case monitor.TimestampAuto, monitor.TimestampBlock, monitor.TimestampNone:
	default:
		return opts, fmt.Errorf("invalid -timestamp-mode %q (use auto, block, or none)", timestampMode)
	}
	return opts, nil
}

func buildChains(names, apiKey string) ([]chainEndpoint, error) {
	known := map[string]struct {
		info chain.Info
		host string
	}{
		"ethereum": {chain.Ethereum(), "https://mainnet.infura.io/v3/"},
		"polygon":  {chain.Polygon(), "https://polygon-mainnet.infura.io/v3/"},
		"arbitrum": {chain.Arbitrum(), "https://arbitrum-mainnet.infura.io/v3/"},
	}

	var out []chainEndpoint
	seen := make(map[string]bool)
	for _, raw := range strings.Split(names, ",") {
		name := strings.ToLower(strings.TrimSpace(raw))
		if name == "" {
			continue
		}
		entry, ok := known[name]
		if !ok {
			return nil, fmt.Errorf("unknown chain %q (choose ethereum, polygon, arbitrum)", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, chainEndpoint{info: entry.info, url: entry.host + apiKey})
	}
	if len(out) == 0 {
		return nil, errors.New("at least one chain is required")
	}
	return out, nil
}

func buildConfig(opts cliOptions, endpoints []chainEndpoint, logger monitor.Logger) monitor.Config {
	chains := make([]monitor.ChainConfig, 0, len(endpoints))
	for _, endpoint := range endpoints {
		chains = append(chains, monitor.ChainConfig{
			ChainID:      endpoint.info.ChainID,
			Name:         endpoint.info.Name,
			RPCURL:       endpoint.url,
			TokenAddress: endpoint.info.USDT.Hex(),
			Provider:     "infura",
		})
	}

	return monitor.Config{
		Chains: chains,
		Providers: map[string]monitor.ProviderConfig{
			"infura": {
				RequestsPerSecond:  opts.rps,
				RequestBurst:       opts.rpsBurst,
				CreditsPerSecond:   opts.credits,
				CreditWindow:       opts.window,
				CreditSafetyFactor: opts.safety,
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
		PollInterval:   opts.poll,
		Confirmations:  opts.confirm,
		TimestampMode:  opts.timestamp,
		BlockRange:     opts.blockRange,
		MinBlockRange:  1,
		MaxBlockRange:  opts.maxRange,
		StaggerDelay:   100 * time.Millisecond,
		PollJitter:     0.02,
		RequestTimeout: 30 * time.Second,
		Logger:         logger,
	}
}
