package main

import (
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

func sampleModel() uiModel {
	transfers := &atomic.Int64{}
	transfers.Store(431)
	return uiModel{
		transfers:  transfers,
		refresh:    time.Second,
		window:     time.Second,
		poll:       10 * time.Second,
		chainNames: []string{"Ethereum", "Polygon", "Arbitrum"},
		timestamp:  monitor.TimestampAuto,
		width:      120,
		height:     40,
		stats: map[string]rpc.Stats{
			"infura": {
				RequestsPerSecond:          10,
				CreditsPerSecond:           500,
				EffectiveCreditsPerSecond:  400,
				CreditWindow:               time.Second,
				CreditSafetyFactor:         0.8,
				WindowLimit:                400,
				WindowCredits:              335,
				AvailableCredits:           65,
				WindowByChain:              map[uint64]int{1: 80, 137: 255},
				WindowByMethod:             map[string]int{"eth_getLogs": 255, "eth_getBlockByNumber": 80},
				WindowCallsByMethod:        map[string]int{"eth_getLogs": 1, "eth_getBlockByNumber": 1},
				TotalCredits:               17_520,
				TotalRequests:              189,
				Waits:                      194,
				LastWait:                   605 * time.Millisecond,
				RateLimitEvents:            1,
				LastRateLimitAt:            time.Date(2026, 11, 30, 0, 1, 2, 0, time.UTC),
				LastRateLimitChainID:       137,
				LastRateLimitMethod:        "eth_getBlockByNumber",
				LastRateLimitWindowCredits: 400,
				LastRateLimitWindowLimit:   400,
			},
		},
		logs: []logEntry{
			{At: time.Date(2026, 11, 30, 0, 1, 1, 0, time.UTC), Level: slog.LevelInfo, Message: "rpc request admitted by limiter", Fields: "chain_id=1 method=eth_getLogs cost=255"},
			{At: time.Date(2026, 11, 30, 0, 1, 2, 0, time.UTC), Level: slog.LevelWarn, Message: "provider rate limit", Fields: "chain_id=137 method=eth_getBlockByNumber"},
		},
	}
}

func TestDashboardRendersTokenBucketAndMetrics(t *testing.T) {
	view := sampleModel().View()
	for _, want := range []string{
		"CREDITS LAB",
		"TOKEN BUCKET",
		"AVAILABLE",
		"65 / 400",
		"CREDIT METER",
		"335 / 400",
		"17,520",
		"BY CHAIN",
		"BY CALLS",
		"eth_getLogs=255",
		"LIVE LOG",
		"429",
		"q quit",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("View() does not contain %q\n%s", want, view)
		}
	}
}

func TestBucketUsesWindowRefreshLabel(t *testing.T) {
	model := sampleModel()
	model.window = 3 * time.Second
	model.refresh = 3 * time.Second
	view := model.View()
	if !strings.Contains(view, "refill window 3s") {
		t.Fatalf("bucket does not show window-aware refill label:\n%s", view)
	}
	if !strings.Contains(view, "refresh 3s") {
		t.Fatalf("header does not show refresh interval:\n%s", view)
	}
}

func TestRateLimitDiagnosisDistinguishesLocalSaturation(t *testing.T) {
	saturated := rpc.Stats{LastRateLimitWindowCredits: 400, LastRateLimitWindowLimit: 400}
	if got := rateLimitDiagnosis(saturated); !strings.Contains(got, "saturated") {
		t.Fatalf("saturated diagnosis = %q", got)
	}
	external := rpc.Stats{LastRateLimitWindowCredits: 80, LastRateLimitWindowLimit: 400}
	if got := rateLimitDiagnosis(external); !strings.Contains(got, "another process") {
		t.Fatalf("external diagnosis = %q", got)
	}
}

func TestFormatLogFieldsPrefersUsefulFields(t *testing.T) {
	got := formatLogFields([]any{
		"chain_id", 1,
		"method", "eth_getLogs",
		"window_by_chain", map[uint64]int{1: 80},
		"cost", 255,
	})
	if !strings.Contains(got, "chain_id=1") || !strings.Contains(got, "method=eth_getLogs") || !strings.Contains(got, "cost=255") {
		t.Fatalf("formatLogFields() = %q", got)
	}
	if strings.Contains(got, "window_by_chain") {
		t.Fatalf("formatLogFields() included a noisy map: %q", got)
	}
}

func TestFormatInt(t *testing.T) {
	if got := formatInt(17_520); got != "17,520" {
		t.Fatalf("formatInt() = %q", got)
	}
	if got := formatInt(-1_234_567); got != "-1,234,567" {
		t.Fatalf("formatInt() = %q", got)
	}
}

func TestTruncatePlainDoesNotSplitUnicode(t *testing.T) {
	got := truncatePlain("Ethereum · Polygon · Arbitrum", 12)
	if len([]rune(got)) != 12 {
		t.Fatalf("truncatePlain() rune length = %d, want 12 (%q)", len([]rune(got)), got)
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("truncatePlain() = %q, want ellipsis", got)
	}
}

func TestModelHandlesQuitAndRefreshKeys(t *testing.T) {
	model := sampleModel()
	updated, cmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	if cmd == nil {
		t.Fatal("q key returned nil command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("q key command = %T, want tea.QuitMsg", cmd())
	}
	if updated.(uiModel).width != model.width {
		t.Fatal("q key unexpectedly changed the model")
	}

	_, refreshCmd := model.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'r'}})
	if refreshCmd == nil {
		t.Fatal("r key returned nil refresh command")
	}
}
