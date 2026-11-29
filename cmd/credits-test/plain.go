package main

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

func runPlain(ctx context.Context, m *monitor.Monitor, opts cliOptions, transfers *atomic.Int64) {
	go func() {
		for err := range m.Errors() {
			if rpc.IsRateLimited(err) {
				printPlainRateLimit(m, err)
			}
			fmt.Fprintf(os.Stderr, "[monitor] %v\n", err)
		}
	}()

	ticker := time.NewTicker(opts.window)
	defer ticker.Stop()
	printPlainStats(m, transfers.Load())
	for {
		select {
		case <-ctx.Done():
			m.Stop()
			_ = m.Wait()
			printFinalSummary(os.Stdout, m, transfers.Load())
			return
		case <-ticker.C:
			printPlainStats(m, transfers.Load())
		}
	}
}

func printPlainStats(m *monitor.Monitor, transfers int64) {
	stats := primaryStats(m)
	if stats.WindowLimit == 0 {
		fmt.Printf("%s  no credit limiter · transfers=%d\n", time.Now().Format("15:04:05"), transfers)
		return
	}
	percent := 100 * float64(stats.WindowCredits) / float64(stats.WindowLimit)
	fmt.Printf("%s  window %d/%d (%.0f%%)  available=%d  effective=%d/s  requests=%d  waits=%d  transfers=%d  429s=%d\n",
		time.Now().Format("15:04:05"),
		stats.WindowCredits, stats.WindowLimit, percent, stats.AvailableCredits,
		int64(stats.EffectiveCreditsPerSecond), stats.TotalRequests, stats.Waits, transfers, stats.RateLimitEvents,
	)
	if len(stats.WindowByChain) > 0 {
		fmt.Printf("          chains  %s\n", formatChainMap(stats.WindowByChain))
	}
	if len(stats.WindowByMethod) > 0 {
		fmt.Printf("          methods %s\n", formatMethodMap(stats.WindowByMethod))
		fmt.Printf("          calls   %s\n", formatMethodCallMap(stats.WindowCallsByMethod))
	}
	if stats.RateLimitEvents > 0 {
		fmt.Printf("          last429 chain=%d method=%s local=%d/%d\n",
			stats.LastRateLimitChainID, stats.LastRateLimitMethod,
			stats.LastRateLimitWindowCredits, stats.LastRateLimitWindowLimit)
		fmt.Printf("          diagnosis %s\n", rateLimitDiagnosis(stats))
	}
}

func printPlainRateLimit(m *monitor.Monitor, err error) {
	stats := primaryStats(m)
	fmt.Printf("!!! 429 rate_limit: %v\n", err)
	if stats.LastRateLimitWindowLimit > 0 {
		fmt.Printf("    local window at 429: %d/%d\n", stats.LastRateLimitWindowCredits, stats.LastRateLimitWindowLimit)
	}
}

func printFinalSummary(out *os.File, m *monitor.Monitor, transfers int64) {
	stats := primaryStats(m)
	if stats.WindowLimit == 0 {
		fmt.Fprintf(out, "\nTest finished · transfers=%d · no credit limiter\n", transfers)
		return
	}
	fmt.Fprintf(out, "\nTest finished · %s\n", formatFinalStats(stats))
	fmt.Fprintf(out, "Transfers delivered: %d\n", transfers)
	if stats.RateLimitEvents > 0 {
		fmt.Fprintf(out, "Last 429: chain=%d method=%s local=%d/%d\n",
			stats.LastRateLimitChainID, stats.LastRateLimitMethod,
			stats.LastRateLimitWindowCredits, stats.LastRateLimitWindowLimit)
		fmt.Fprintf(out, "Diagnosis: %s\n", rateLimitDiagnosis(stats))
	} else {
		fmt.Fprintln(out, "No 429 responses observed.")
	}
}

func primaryStats(m *monitor.Monitor) rpc.Stats {
	statsMap := m.LimiterStats()
	if stats, ok := statsMap["infura"]; ok {
		return stats
	}
	keys := make([]string, 0, len(statsMap))
	for key := range statsMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) > 0 {
		return statsMap[keys[0]]
	}
	return rpc.Stats{}
}

func formatFinalStats(stats rpc.Stats) string {
	parts := []string{
		fmt.Sprintf("window %d/%d", stats.WindowCredits, stats.WindowLimit),
		fmt.Sprintf("total %s credits", formatInt(stats.TotalCredits)),
		fmt.Sprintf("requests %s", formatInt(stats.TotalRequests)),
		fmt.Sprintf("waits %s", formatInt(stats.Waits)),
		fmt.Sprintf("429s %s", formatInt(stats.RateLimitEvents)),
	}
	return strings.Join(parts, " · ")
}
