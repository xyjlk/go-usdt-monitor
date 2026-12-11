package rpc

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestCreditWindowEnforcesRollingLimit(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	now := base
	var sleeps []time.Duration
	window := &creditWindow{
		limit:  100,
		window: time.Second,
		now:    func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			now = now.Add(d)
			return nil
		},
	}

	if err := window.wait(context.Background(), 1, "eth_getLogs", 60); err != nil {
		t.Fatalf("first wait() error = %v", err)
	}
	if err := window.wait(context.Background(), 1, "eth_getBlockByNumber", 60); err != nil {
		t.Fatalf("second wait() error = %v", err)
	}
	if len(sleeps) != 1 {
		t.Fatalf("sleeps = %v, want exactly one wait", sleeps)
	}
	if sleeps[0] < 999*time.Millisecond {
		t.Fatalf("sleep = %s, want approximately 1s", sleeps[0])
	}
	if !now.Equal(base.Add(time.Second)) {
		t.Fatalf("now = %s, want %s", now, base.Add(time.Second))
	}

	stats := window.Stats()
	if stats.WindowCredits != 60 {
		t.Fatalf("WindowCredits = %d, want 60 after the first charge expires", stats.WindowCredits)
	}
}

func TestCreditWindowRejectsOversizedRequest(t *testing.T) {
	window := &creditWindow{
		limit:  100,
		window: time.Second,
		now:    time.Now,
		sleep:  sleepContext,
	}
	if err := window.wait(context.Background(), 1, "eth_getLogs", 255); err == nil {
		t.Fatal("wait() error = nil, want oversized request error")
	}
}

func TestCreditWindowStatsByChainAndMethod(t *testing.T) {
	window := &creditWindow{
		limit:  1000,
		window: time.Second,
		now:    time.Now,
		sleep:  sleepContext,
	}
	if err := window.wait(context.Background(), 1, "eth_call", 80); err != nil {
		t.Fatal(err)
	}
	if err := window.wait(context.Background(), 137, "eth_getLogs", 255); err != nil {
		t.Fatal(err)
	}
	stats := window.Stats()
	if stats.WindowCredits != 335 {
		t.Fatalf("WindowCredits = %d, want 335", stats.WindowCredits)
	}
	if stats.WindowByChain[1] != 80 || stats.WindowByChain[137] != 255 {
		t.Fatalf("WindowByChain = %#v", stats.WindowByChain)
	}
	if stats.WindowByMethod["eth_call"] != 80 || stats.WindowByMethod["eth_getLogs"] != 255 {
		t.Fatalf("WindowByMethod = %#v", stats.WindowByMethod)
	}
	if stats.WindowCallsByMethod["eth_call"] != 1 || stats.WindowCallsByMethod["eth_getLogs"] != 1 {
		t.Fatalf("WindowCallsByMethod = %#v", stats.WindowCallsByMethod)
	}
	if stats.TotalCallsByMethod["eth_call"] != 1 || stats.TotalCallsByMethod["eth_getLogs"] != 1 {
		t.Fatalf("TotalCallsByMethod = %#v", stats.TotalCallsByMethod)
	}
	if stats.TotalCredits != 335 || stats.TotalRequests != 2 {
		t.Fatalf("totals = credits %d requests %d", stats.TotalCredits, stats.TotalRequests)
	}
}

func TestProviderLimiterStatsAndRateLimitRecording(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:   100_000,
		CreditSafetyFactor: 1,
		CreditWindow:       time.Second,
		DefaultCreditCost:  10,
		CreditCosts:        map[string]int{"eth_getLogs": 255},
	})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	p := limiter.(*providerLimiter)
	if err := p.Wait(context.Background(), 1, "eth_getLogs"); err != nil {
		t.Fatalf("Wait() error = %v", err)
	}
	stats := p.Stats()
	if stats.WindowCredits != 255 || stats.WindowLimit != 100_000 {
		t.Fatalf("window = %d/%d", stats.WindowCredits, stats.WindowLimit)
	}
	if stats.WindowByChain[1] != 255 || stats.WindowByMethod["eth_getLogs"] != 255 {
		t.Fatalf("window breakdown = %#v %#v", stats.WindowByChain, stats.WindowByMethod)
	}
	if stats.EffectiveCreditsPerSecond != 100_000 {
		t.Fatalf("effective rate = %v", stats.EffectiveCreditsPerSecond)
	}

	p.RecordRateLimit(137, "eth_getBlockByNumber")
	stats = p.Stats()
	if stats.RateLimitEvents != 1 {
		t.Fatalf("RateLimitEvents = %d, want 1", stats.RateLimitEvents)
	}
	if stats.LastRateLimitChainID != 137 || stats.LastRateLimitMethod != "eth_getBlockByNumber" {
		t.Fatalf("last rate limit = %d/%s", stats.LastRateLimitChainID, stats.LastRateLimitMethod)
	}
	if stats.LastRateLimitWindowCredits != 255 || stats.LastRateLimitWindowLimit != 100_000 {
		t.Fatalf("rate limit snapshot = %d/%d", stats.LastRateLimitWindowCredits, stats.LastRateLimitWindowLimit)
	}
}

func TestRequestPacerSpacesRequests(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	now := base
	var sleeps []time.Duration
	pacer := newRequestPacer(250 * time.Millisecond)
	pacer.now = func() time.Time { return now }
	pacer.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		now = now.Add(d)
		return nil
	}

	if err := pacer.wait(context.Background()); err != nil {
		t.Fatalf("first wait() error = %v", err)
	}
	if err := pacer.wait(context.Background()); err != nil {
		t.Fatalf("second wait() error = %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] != 250*time.Millisecond {
		t.Fatalf("sleeps = %v, want one 250ms wait", sleeps)
	}

	waits, total, last := pacer.stats()
	if waits != 1 || total != 250*time.Millisecond || last != 250*time.Millisecond {
		t.Fatalf("stats = %d %s %s", waits, total, last)
	}
}

func TestRequestPacerWaitContext(t *testing.T) {
	pacer := newRequestPacer(time.Hour)
	if err := pacer.wait(context.Background()); err != nil {
		t.Fatalf("first wait() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := pacer.wait(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait() error = %v, want context.Canceled", err)
	}
}

func TestProviderLimiterPacesRequestsAcrossChains(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{MinRequestInterval: time.Second})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	p := limiter.(*providerLimiter)

	base := time.Unix(1_700_000_000, 0)
	now := base
	var sleeps []time.Duration
	p.pacer.now = func() time.Time { return now }
	p.pacer.sleep = func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		now = now.Add(d)
		return nil
	}

	if err := p.Wait(context.Background(), 1, "eth_getLogs"); err != nil {
		t.Fatalf("Wait(chain 1) error = %v", err)
	}
	if err := p.Wait(context.Background(), 137, "eth_getLogs"); err != nil {
		t.Fatalf("Wait(chain 137) error = %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] != time.Second {
		t.Fatalf("sleeps = %v, want one 1s wait between chains", sleeps)
	}

	stats := p.Stats()
	if stats.MinRequestInterval != time.Second {
		t.Fatalf("MinRequestInterval = %s, want 1s", stats.MinRequestInterval)
	}
	if stats.PacedWaits != 1 || stats.TotalPaceWait != time.Second || stats.LastPaceWait != time.Second {
		t.Fatalf("pace stats = %d %s %s", stats.PacedWaits, stats.TotalPaceWait, stats.LastPaceWait)
	}
}

func TestProviderLimiterRejectsInvalidSafetyAndWindow(t *testing.T) {
	tests := []ProviderConfig{
		{CreditsPerSecond: 500, CreditSafetyFactor: -0.1},
		{CreditsPerSecond: 500, CreditSafetyFactor: 1.1},
		{CreditsPerSecond: 500, CreditWindow: -time.Second},
		{MinRequestInterval: -time.Second},
	}
	for _, cfg := range tests {
		if _, err := NewProviderLimiter(cfg); err == nil {
			t.Fatalf("NewProviderLimiter(%+v) error = nil, want error", cfg)
		}
	}
}

func TestProviderLimiterWaitContext(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:   10,
		CreditSafetyFactor: 1,
		CreditWindow:       time.Second,
		DefaultCreditCost:  10,
	})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := limiter.Wait(ctx, 1, "eth_call"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait() error = %v, want context.Canceled", err)
	}
}

func TestProviderLimiterConcurrentStress(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:   1_000_000,
		CreditSafetyFactor: 1,
		CreditWindow:       time.Second,
		DefaultCreditCost:  1,
	})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func(chainID uint64) {
			defer wg.Done()
			if err := limiter.Wait(context.Background(), chainID, "eth_call"); err != nil {
				t.Errorf("Wait() error = %v", err)
			}
		}(uint64(i % 3))
	}
	wg.Wait()
	stats := limiter.(*providerLimiter).Stats()
	if stats.TotalRequests != 50 {
		t.Fatalf("TotalRequests = %d, want 50", stats.TotalRequests)
	}
}

func TestDefaultCreditSafetyCapsTheOldBurst(t *testing.T) {
	limiter, err := NewProviderLimiter(ProviderConfig{
		CreditsPerSecond:  500,
		CreditBurst:       500,
		DefaultCreditCost: 80,
		CreditCosts:       map[string]int{"eth_getLogs": 255},
	})
	if err != nil {
		t.Fatalf("NewProviderLimiter() error = %v", err)
	}
	stats := limiter.(*providerLimiter).Stats()
	if stats.WindowLimit != 400 {
		t.Fatalf("WindowLimit = %d, want 400 (500 * 0.8)", stats.WindowLimit)
	}
	if stats.EffectiveCreditsPerSecond != 400 {
		t.Fatalf("EffectiveCreditsPerSecond = %v, want 400", stats.EffectiveCreditsPerSecond)
	}
}
