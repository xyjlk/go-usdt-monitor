// Command credits-test runs the SDK against one or more Infura chains and
// prints live provider credit usage. It is a diagnostics tool, not an example
// of business integration.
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
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/chain"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

type chainEndpoint struct {
	info chain.Info
	url  string
}

func main() {
	var (
		apiKey     = flag.String("apikey", "", "Infura API key (default: INFURA_API_KEY; if empty, prompt)")
		poll       = flag.Duration("poll", 10*time.Second, "scan poll interval")
		duration   = flag.Duration("duration", 0, "test duration; 0 means until Ctrl+C")
		chainsFlag = flag.String("chains", "ethereum,polygon,arbitrum", "comma-separated: ethereum,polygon,arbitrum")
		credits    = flag.Int("credits", 500, "provider credits per second")
		safety     = flag.Float64("safety", 0.8, "fraction of credits/s the SDK may use (0,1]")
		window     = flag.Duration("window", time.Second, "credit accounting window")
		rps        = flag.Float64("rps", 10, "optional request-count limit; 0 disables")
		rpsBurst   = flag.Int("rps-burst", 5, "request-count burst")
		confirm    = flag.Uint64("confirmations", 12, "confirmation depth")
		blockRange = flag.Uint64("block-range", 50, "initial eth_getLogs range")
		maxRange   = flag.Uint64("max-block-range", 1000, "maximum adaptive range")
		logLevel   = flag.String("log-level", "debug", "debug, info, warn, or error")
	)
	flag.Parse()

	key := strings.TrimSpace(*apiKey)
	if key == "" {
		key = strings.TrimSpace(os.Getenv("INFURA_API_KEY"))
	}
	if key == "" {
		fmt.Fprint(os.Stderr, "Infura API key: ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			fmt.Fprintf(os.Stderr, "read API key: %v\n", err)
			os.Exit(2)
		}
		key = strings.TrimSpace(line)
	}
	if key == "" {
		fmt.Fprintln(os.Stderr, "an Infura API key is required")
		os.Exit(2)
	}

	endpoints, err := buildChains(*chainsFlag, key)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

	var level slog.Level
	if err := level.UnmarshalText([]byte(*logLevel)); err != nil {
		fmt.Fprintf(os.Stderr, "invalid -log-level: %v\n", err)
		os.Exit(2)
	}
	logger := monitor.NewSlogLogger(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: level,
	})))

	provider := monitor.ProviderConfig{
		RequestsPerSecond:  *rps,
		RequestBurst:       *rpsBurst,
		CreditsPerSecond:   *credits,
		CreditWindow:       *window,
		CreditSafetyFactor: *safety,
		DefaultCreditCost:  80,
		CreditCosts: map[string]int{
			"eth_chainId":          5,
			"eth_blockNumber":      80,
			"eth_getBlockByNumber": 80,
			"eth_call":             80,
			"eth_getLogs":          255,
		},
	}

	chainConfigs := make([]monitor.ChainConfig, 0, len(endpoints))
	for _, endpoint := range endpoints {
		chainConfigs = append(chainConfigs, monitor.ChainConfig{
			ChainID:      endpoint.info.ChainID,
			Name:         endpoint.info.Name,
			RPCURL:       endpoint.url,
			TokenAddress: endpoint.info.USDT.Hex(),
			Provider:     "infura",
		})
	}

	cfg := monitor.Config{
		Chains: chainConfigs,
		Providers: map[string]monitor.ProviderConfig{
			"infura": provider,
		},
		PollInterval:   *poll,
		Confirmations:  *confirm,
		BlockRange:     *blockRange,
		MinBlockRange:  1,
		MaxBlockRange:  *maxRange,
		StaggerDelay:   100 * time.Millisecond,
		PollJitter:     0.02,
		RequestTimeout: 30 * time.Second,
		Logger:         logger,
	}

	m, err := monitor.New(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "create monitor: %v\n", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}

	var transfers atomic.Int64
	m.OnTransfer(func(_ context.Context, event monitor.TransferEvent) error {
		transfers.Add(1)
		return nil
	})
	m.OnReorg(func(_ context.Context, event monitor.ReorgEvent) error {
		logger.Warn("reorganization", "chain", event.ChainName, "fork", event.ForkBlock, "detected", event.DetectedBlock)
		return nil
	})

	if err := m.Start(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "start monitor: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("credits-test: poll=%s chains=%d credits/s=%d safety=%.2f window=%s\n",
		*poll, len(endpoints), *credits, *safety, *window)
	fmt.Println("live credit usage (Ctrl+C to stop):")

	go consumeErrors(m, logger)

	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.Stop()
			_ = m.Wait()
			printStats(m, transfers.Load(), true)
			return
		case <-ticker.C:
			printStats(m, transfers.Load(), false)
		}
	}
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

func consumeErrors(m *monitor.Monitor, logger monitor.Logger) {
	for err := range m.Errors() {
		if rpc.IsRateLimited(err) {
			var chainErr *monitor.ChainError
			var rpcErr *rpc.Error
			_ = errors.As(err, &chainErr)
			_ = errors.As(err, &rpcErr)

			method := ""
			if rpcErr != nil {
				method = rpcErr.Method
			}
			stats := statsFor(m, "infura")
			fmt.Printf("\n!!! 429 rate_limit chain=%s(%d) method=%s\n",
				chainName(chainErr), chainID(chainErr), method)
			fmt.Printf("    last local window at 429: %d/%d credits\n",
				stats.LastRateLimitWindowCredits, stats.LastRateLimitWindowLimit)
			fmt.Printf("    diagnosis: %s\n\n", rateLimitDiagnosis(stats))
		}
		logger.Error("monitor error", "error", err)
	}
}

func printStats(m *monitor.Monitor, transfers int64, final bool) {
	statsMap := m.LimiterStats()
	if len(statsMap) == 0 {
		if !final {
			fmt.Printf("[%s] no credit limiter configured\n", time.Now().Format("15:04:05"))
		}
		return
	}

	names := make([]string, 0, len(statsMap))
	for name := range statsMap {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := statsMap[name]
		percent := 0.0
		if s.WindowLimit > 0 {
			percent = 100 * float64(s.WindowCredits) / float64(s.WindowLimit)
		}
		fmt.Printf("[%s] provider=%s credits/s=%d effective=%.0f/s safety=%.2f window=%s | window=%d/%d (%.0f%%) available=%d\n",
			time.Now().Format("15:04:05"), name, s.CreditsPerSecond, s.EffectiveCreditsPerSecond,
			s.CreditSafetyFactor, s.CreditWindow, s.WindowCredits, s.WindowLimit, percent, s.AvailableCredits)
		fmt.Printf("         by chain: %s\n", formatChainMap(s.WindowByChain))
		fmt.Printf("         by method: %s\n", formatMethodMap(s.WindowByMethod))
		fmt.Printf("         totals: credits=%d requests=%d waits=%d last_wait=%s transfers=%d rate_limits=%d\n",
			s.TotalCredits, s.TotalRequests, s.Waits, s.LastWait, transfers, s.RateLimitEvents)
		if s.RateLimitEvents > 0 {
			fmt.Printf("         last429: chain=%d method=%s at=%s local=%d/%d\n",
				s.LastRateLimitChainID, s.LastRateLimitMethod, s.LastRateLimitAt.Format(time.RFC3339),
				s.LastRateLimitWindowCredits, s.LastRateLimitWindowLimit)
			fmt.Printf("         diagnosis: %s\n", rateLimitDiagnosis(s))
		}
	}
}

func statsFor(m *monitor.Monitor, name string) rpc.Stats {
	return m.LimiterStats()[name]
}

func rateLimitDiagnosis(s rpc.Stats) string {
	if s.LastRateLimitWindowLimit == 0 {
		return "no local credit snapshot; check whether the API key is used by another process or has a Dashboard per-second limit"
	}
	percent := 100 * float64(s.LastRateLimitWindowCredits) / float64(s.LastRateLimitWindowLimit)
	switch {
	case percent >= 100:
		return "local window was saturated at 429 time; the provider may enforce a stricter burst/window, the configured credits/s may be above the real plan limit, or another process shares the key"
	case percent >= 80:
		return "local window was near its configured limit; lower -credits or -safety, or check for a shared key"
	default:
		return "local window was well below the configured budget; 429 is likely from the same API key used by another process, a Dashboard user-defined per-second limit, or a lower plan quota"
	}
}

func chainID(err *monitor.ChainError) uint64 {
	if err == nil {
		return 0
	}
	return err.ChainID
}

func chainName(err *monitor.ChainError) string {
	if err == nil || err.ChainName == "" {
		return "unknown"
	}
	return err.ChainName
}

func formatChainMap(values map[uint64]int) string {
	keys := make([]uint64, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%d=%d", key, values[key]))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}

func formatMethodMap(values map[string]int) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, values[key]))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, " ")
}
