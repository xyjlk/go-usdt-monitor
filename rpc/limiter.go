package rpc

import (
	"context"
	"fmt"
	"math"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// ProviderConfig configures request and credit rate limits for one RPC
// provider. Multiple chains that reference the same provider share one
// limiter, which prevents them from exceeding a single API key's quota.
//
// Credit limiting is a strict rolling-window budget rather than a large token
// bucket. A configurable safety factor reserves headroom for provider
// accounting differences and short-term bursts. The limiter also smooths
// requests at the effective credit rate so a full window cannot be spent in
// one instant.
//
// MinRequestInterval optionally paces requests for the provider so chains that
// share one API key issue them at staggered times instead of simultaneously.
//
// A zero RequestsPerSecond or CreditsPerSecond disables that dimension. If
// both are zero and MinRequestInterval is zero as well, no limiter is
// installed.
type ProviderConfig struct {
	// RequestsPerSecond limits the number of RPC requests per second. Zero
	// disables request-count limiting.
	RequestsPerSecond float64
	// RequestBurst is the maximum request burst. Zero defaults to 1.
	RequestBurst int
	// MinRequestInterval enforces a minimum delay between two consecutive
	// requests admitted for this provider, across every chain that shares it.
	// It spreads the requests of chains that use one API key so they do not
	// bunch into the same instant/second and trigger provider-side 429s.
	//
	// Pacing is independent of RequestsPerSecond: setting both 10 and 250ms
	// yields evenly spaced requests instead of bursts of up to ten. Zero
	// disables pacing. It is applied after the credit window admits a request,
	// immediately before the HTTP request is sent.
	MinRequestInterval time.Duration

	// CreditsPerSecond is the provider's documented credit allowance per
	// second. Zero disables credit limiting.
	CreditsPerSecond int
	// CreditWindow is the rolling accounting window. Zero defaults to one
	// second. Providers that document a different window can override it.
	CreditWindow time.Duration
	// CreditSafetyFactor is the fraction of CreditsPerSecond the SDK allows
	// itself to use. It must be in (0, 1]. Zero defaults to 0.8, leaving 20%
	// headroom. This is the primary protection against provider-side 429s.
	CreditSafetyFactor float64
	// CreditBurst is retained for backward compatibility and is validated,
	// but the rolling window and smoothing determine actual scheduling. It
	// must be zero or at least the largest configured method cost.
	//
	// Deprecated: use CreditWindow and CreditSafetyFactor. CreditBurst no
	// longer creates a credit burst.
	CreditBurst int
	// DefaultCreditCost is used for methods absent from CreditCosts. Zero
	// defaults to 1 when credit limiting is enabled.
	DefaultCreditCost int
	// CreditCosts contains provider-specific costs keyed by JSON-RPC method.
	CreditCosts map[string]int
}

// Limiter coordinates requests from all chains that share one provider.
type Limiter interface {
	// Wait blocks until the request is allowed or ctx is canceled.
	Wait(ctx context.Context, chainID uint64, method string) error
}

// Stats is a point-in-time snapshot of provider limiter usage. All credit
// counts are provider credits, not requests.
type Stats struct {
	RequestsPerSecond          float64
	RequestBurst               int
	MinRequestInterval         time.Duration
	CreditsPerSecond           int
	EffectiveCreditsPerSecond  float64
	CreditWindow               time.Duration
	CreditSafetyFactor         float64
	WindowLimit                int
	WindowCredits              int
	AvailableCredits           int
	WindowByChain              map[uint64]int
	WindowByMethod             map[string]int
	WindowCallsByChain         map[uint64]int
	WindowCallsByMethod        map[string]int
	TotalCredits               int64
	TotalRequests              int64
	TotalByChain               map[uint64]int64
	TotalByMethod              map[string]int64
	TotalCallsByChain          map[uint64]int64
	TotalCallsByMethod         map[string]int64
	Waits                      int64
	TotalWait                  time.Duration
	LastWait                   time.Duration
	PacedWaits                 int64
	TotalPaceWait              time.Duration
	LastPaceWait               time.Duration
	RateLimitEvents            int64
	LastRateLimitAt            time.Time
	LastRateLimitChainID       uint64
	LastRateLimitMethod        string
	LastRateLimitWindowCredits int
	LastRateLimitWindowLimit   int
}

// StatsProvider is implemented by limiters that expose diagnostics.
type StatsProvider interface {
	Stats() Stats
	Cost(method string) int
}

// RateLimitRecorder is implemented by limiters that can record provider 429s
// for diagnostics.
type RateLimitRecorder interface {
	RecordRateLimit(chainID uint64, method string)
}

type creditCharge struct {
	at      time.Time
	chainID uint64
	method  string
	cost    int
}

type creditWindow struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	now    func() time.Time
	sleep  func(context.Context, time.Duration) error

	charges            []creditCharge
	totalCredits       int64
	totalRequests      int64
	totalByChain       map[uint64]int64
	totalByMethod      map[string]int64
	totalCallsByChain  map[uint64]int64
	totalCallsByMethod map[string]int64

	waits     int64
	totalWait time.Duration
	lastWait  time.Duration
}

// requestPacer serializes request start times across all chains that share one
// provider. Each admitted request reserves the next slot at least Interval
// after the previous one, so concurrent chains produce an evenly spaced
// request stream instead of a burst.
type requestPacer struct {
	mu       sync.Mutex
	interval time.Duration
	next     time.Time
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error

	waits     int64
	totalWait time.Duration
	lastWait  time.Duration
}

func newRequestPacer(interval time.Duration) *requestPacer {
	return &requestPacer{
		interval: interval,
		now:      time.Now,
		sleep:    sleepContext,
	}
}

func (p *requestPacer) wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := p.now()

		p.mu.Lock()
		if !now.Before(p.next) {
			p.next = now.Add(p.interval)
			p.mu.Unlock()
			return nil
		}
		wait := p.next.Sub(now)
		p.waits++
		p.totalWait += wait
		p.lastWait = wait
		p.mu.Unlock()

		if err := p.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func (p *requestPacer) stats() (int64, time.Duration, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waits, p.totalWait, p.lastWait
}

func newCreditWindow(limit int, window time.Duration) *creditWindow {
	return &creditWindow{
		limit:              limit,
		window:             window,
		now:                time.Now,
		sleep:              sleepContext,
		totalByChain:       make(map[uint64]int64),
		totalByMethod:      make(map[string]int64),
		totalCallsByChain:  make(map[uint64]int64),
		totalCallsByMethod: make(map[string]int64),
	}
}

func (w *creditWindow) wait(ctx context.Context, chainID uint64, method string, cost int) error {
	if cost < 0 {
		return fmt.Errorf("rpc: negative credit cost %d", cost)
	}
	if cost > w.limit {
		return fmt.Errorf("rpc: request cost %d exceeds effective credit window limit %d", cost, w.limit)
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := w.now()

		w.mu.Lock()
		w.pruneLocked(now)
		used := w.usedLocked()
		if used+cost <= w.limit {
			if cost > 0 {
				if w.totalByChain == nil {
					w.totalByChain = make(map[uint64]int64)
				}
				if w.totalByMethod == nil {
					w.totalByMethod = make(map[string]int64)
				}
				if w.totalCallsByChain == nil {
					w.totalCallsByChain = make(map[uint64]int64)
				}
				if w.totalCallsByMethod == nil {
					w.totalCallsByMethod = make(map[string]int64)
				}
				w.charges = append(w.charges, creditCharge{
					at:      now,
					chainID: chainID,
					method:  method,
					cost:    cost,
				})
				w.totalCredits += int64(cost)
				w.totalByChain[chainID] += int64(cost)
				w.totalByMethod[method] += int64(cost)
				w.totalCallsByChain[chainID]++
				w.totalCallsByMethod[method]++
			}
			w.totalRequests++
			w.mu.Unlock()
			return nil
		}

		need := used + cost - w.limit
		wait := w.window
		accumulated := 0
		for _, charge := range w.charges {
			accumulated += charge.cost
			if accumulated >= need {
				wait = charge.at.Add(w.window).Sub(now)
				break
			}
		}
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		w.waits++
		w.totalWait += wait
		w.lastWait = wait
		w.mu.Unlock()

		if err := w.sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func (w *creditWindow) pruneLocked(now time.Time) {
	cutoff := now.Add(-w.window)
	expired := 0
	for expired < len(w.charges) && !w.charges[expired].at.After(cutoff) {
		expired++
	}
	if expired > 0 {
		w.charges = append(w.charges[:0], w.charges[expired:]...)
	}
}

func (w *creditWindow) usedLocked() int {
	used := 0
	for _, charge := range w.charges {
		used += charge.cost
	}
	return used
}

func (w *creditWindow) Stats() Stats {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := w.now()
	w.pruneLocked(now)
	used := w.usedLocked()

	stats := Stats{
		WindowLimit:         w.limit,
		WindowCredits:       used,
		AvailableCredits:    w.limit - used,
		WindowByChain:       make(map[uint64]int),
		WindowByMethod:      make(map[string]int),
		WindowCallsByChain:  make(map[uint64]int),
		WindowCallsByMethod: make(map[string]int),
		TotalCredits:        w.totalCredits,
		TotalRequests:       w.totalRequests,
		TotalByChain:        make(map[uint64]int64, len(w.totalByChain)),
		TotalByMethod:       make(map[string]int64, len(w.totalByMethod)),
		TotalCallsByChain:   make(map[uint64]int64, len(w.totalCallsByChain)),
		TotalCallsByMethod:  make(map[string]int64, len(w.totalCallsByMethod)),
		Waits:               w.waits,
		TotalWait:           w.totalWait,
		LastWait:            w.lastWait,
	}
	for _, charge := range w.charges {
		stats.WindowByChain[charge.chainID] += charge.cost
		stats.WindowByMethod[charge.method] += charge.cost
		stats.WindowCallsByChain[charge.chainID]++
		stats.WindowCallsByMethod[charge.method]++
	}
	for chainID, credits := range w.totalByChain {
		stats.TotalByChain[chainID] = credits
	}
	for method, credits := range w.totalByMethod {
		stats.TotalByMethod[method] = credits
	}
	for chainID, calls := range w.totalCallsByChain {
		stats.TotalCallsByChain[chainID] = calls
	}
	for method, calls := range w.totalCallsByMethod {
		stats.TotalCallsByMethod[method] = calls
	}
	return stats
}

type providerLimiter struct {
	requests *rate.Limiter
	smooth   *rate.Limiter
	window   *creditWindow
	pacer    *requestPacer

	requestsPerSecond float64
	requestBurst      int
	minInterval       time.Duration
	creditsPerSecond  int
	effectiveRate     float64
	creditWindow      time.Duration
	safetyFactor      float64
	defaultCost       int
	costs             map[string]int

	rateMu                     sync.Mutex
	rateLimitEvents            int64
	lastRateLimitAt            time.Time
	lastRateLimitChainID       uint64
	lastRateLimitMethod        string
	lastRateLimitWindowCredits int
	lastRateLimitWindowLimit   int
}

// NewProviderLimiter builds a limiter from cfg. It returns (nil, nil) when
// every dimension (request rate, credits, and request pacing) is disabled.
func NewProviderLimiter(cfg ProviderConfig) (Limiter, error) {
	if cfg.RequestsPerSecond < 0 || math.IsNaN(cfg.RequestsPerSecond) || math.IsInf(cfg.RequestsPerSecond, 0) {
		return nil, fmt.Errorf("rpc: invalid RequestsPerSecond %v", cfg.RequestsPerSecond)
	}
	if cfg.CreditsPerSecond < 0 {
		return nil, fmt.Errorf("rpc: invalid CreditsPerSecond %d", cfg.CreditsPerSecond)
	}
	if cfg.RequestBurst < 0 || cfg.CreditBurst < 0 || cfg.DefaultCreditCost < 0 {
		return nil, fmt.Errorf("rpc: burst and credit costs must not be negative")
	}
	if cfg.CreditWindow < 0 {
		return nil, fmt.Errorf("rpc: CreditWindow must not be negative")
	}
	if cfg.MinRequestInterval < 0 {
		return nil, fmt.Errorf("rpc: MinRequestInterval must not be negative")
	}
	if math.IsNaN(cfg.CreditSafetyFactor) || math.IsInf(cfg.CreditSafetyFactor, 0) ||
		cfg.CreditSafetyFactor < 0 || cfg.CreditSafetyFactor > 1 {
		return nil, fmt.Errorf("rpc: CreditSafetyFactor must be between 0 and 1")
	}
	for method, cost := range cfg.CreditCosts {
		if cost < 0 {
			return nil, fmt.Errorf("rpc: credit cost for %s must not be negative", method)
		}
	}

	if cfg.RequestsPerSecond == 0 && cfg.CreditsPerSecond == 0 && cfg.MinRequestInterval == 0 {
		return nil, nil
	}

	l := &providerLimiter{
		requestsPerSecond: cfg.RequestsPerSecond,
		requestBurst:      cfg.RequestBurst,
		minInterval:       cfg.MinRequestInterval,
		creditsPerSecond:  cfg.CreditsPerSecond,
		creditWindow:      cfg.CreditWindow,
		safetyFactor:      cfg.CreditSafetyFactor,
		defaultCost:       cfg.DefaultCreditCost,
		costs:             make(map[string]int, len(cfg.CreditCosts)),
	}
	if l.requestBurst == 0 {
		l.requestBurst = 1
	}
	if l.minInterval > 0 {
		l.pacer = newRequestPacer(l.minInterval)
	}
	for method, cost := range cfg.CreditCosts {
		l.costs[method] = cost
	}

	if cfg.RequestsPerSecond > 0 {
		l.requests = rate.NewLimiter(rate.Limit(cfg.RequestsPerSecond), l.requestBurst)
	}

	if cfg.CreditsPerSecond > 0 {
		if l.defaultCost == 0 {
			l.defaultCost = 1
		}
		if l.safetyFactor == 0 {
			l.safetyFactor = 0.8
		}
		if l.creditWindow == 0 {
			l.creditWindow = time.Second
		}

		maxCost := l.defaultCost
		for _, cost := range l.costs {
			if cost > maxCost {
				maxCost = cost
			}
		}
		if cfg.CreditBurst > 0 && cfg.CreditBurst < maxCost {
			return nil, fmt.Errorf("rpc: CreditBurst %d is smaller than the largest request cost %d", cfg.CreditBurst, maxCost)
		}

		effective := float64(cfg.CreditsPerSecond) * l.safetyFactor
		limit := int(math.Floor(effective))
		if limit < maxCost {
			return nil, fmt.Errorf(
				"rpc: effective credit limit %d (%d * %.2f) is smaller than the largest request cost %d",
				limit, cfg.CreditsPerSecond, l.safetyFactor, maxCost,
			)
		}
		l.effectiveRate = float64(limit)
		l.smooth = rate.NewLimiter(rate.Limit(l.effectiveRate), maxCost)
		l.window = newCreditWindow(limit, l.creditWindow)
	}

	return l, nil
}

func (l *providerLimiter) Wait(ctx context.Context, chainID uint64, method string) error {
	if l == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.requests != nil {
		if err := l.requests.Wait(ctx); err != nil {
			return err
		}
	}
	if l.window != nil {
		cost := l.cost(method)
		if err := l.smooth.WaitN(ctx, cost); err != nil {
			return err
		}
		if err := l.window.wait(ctx, chainID, method, cost); err != nil {
			return err
		}
	}
	if l.pacer != nil {
		if err := l.pacer.wait(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (l *providerLimiter) cost(method string) int {
	if cost, ok := l.costs[method]; ok {
		return cost
	}
	return l.defaultCost
}

// Cost returns the configured credit cost for method.
func (l *providerLimiter) Cost(method string) int {
	if l == nil {
		return 0
	}
	return l.cost(method)
}

func (l *providerLimiter) RecordRateLimit(chainID uint64, method string) {
	if l == nil {
		return
	}
	windowCredits, windowLimit := 0, 0
	if l.window != nil {
		windowStats := l.window.Stats()
		windowCredits = windowStats.WindowCredits
		windowLimit = windowStats.WindowLimit
	}

	l.rateMu.Lock()
	l.rateLimitEvents++
	l.lastRateLimitAt = time.Now().UTC()
	l.lastRateLimitChainID = chainID
	l.lastRateLimitMethod = method
	l.lastRateLimitWindowCredits = windowCredits
	l.lastRateLimitWindowLimit = windowLimit
	l.rateMu.Unlock()
}

func (l *providerLimiter) Stats() Stats {
	if l == nil {
		return Stats{}
	}
	stats := Stats{
		RequestsPerSecond:         l.requestsPerSecond,
		RequestBurst:              l.requestBurst,
		MinRequestInterval:        l.minInterval,
		CreditsPerSecond:          l.creditsPerSecond,
		CreditWindow:              l.creditWindow,
		CreditSafetyFactor:        l.safetyFactor,
		EffectiveCreditsPerSecond: l.effectiveRate,
	}
	if l.pacer != nil {
		stats.PacedWaits, stats.TotalPaceWait, stats.LastPaceWait = l.pacer.stats()
	}
	if l.window != nil {
		windowStats := l.window.Stats()
		stats.WindowLimit = windowStats.WindowLimit
		stats.WindowCredits = windowStats.WindowCredits
		stats.AvailableCredits = windowStats.AvailableCredits
		stats.WindowByChain = windowStats.WindowByChain
		stats.WindowByMethod = windowStats.WindowByMethod
		stats.WindowCallsByChain = windowStats.WindowCallsByChain
		stats.WindowCallsByMethod = windowStats.WindowCallsByMethod
		stats.TotalCredits = windowStats.TotalCredits
		stats.TotalRequests = windowStats.TotalRequests
		stats.TotalByChain = windowStats.TotalByChain
		stats.TotalByMethod = windowStats.TotalByMethod
		stats.TotalCallsByChain = windowStats.TotalCallsByChain
		stats.TotalCallsByMethod = windowStats.TotalCallsByMethod
		stats.Waits = windowStats.Waits
		stats.TotalWait = windowStats.TotalWait
		stats.LastWait = windowStats.LastWait
	} else {
		stats.WindowByChain = make(map[uint64]int)
		stats.WindowByMethod = make(map[string]int)
		stats.WindowCallsByChain = make(map[uint64]int)
		stats.WindowCallsByMethod = make(map[string]int)
		stats.TotalByChain = make(map[uint64]int64)
		stats.TotalByMethod = make(map[string]int64)
		stats.TotalCallsByChain = make(map[uint64]int64)
		stats.TotalCallsByMethod = make(map[string]int64)
	}

	l.rateMu.Lock()
	stats.RateLimitEvents = l.rateLimitEvents
	stats.LastRateLimitAt = l.lastRateLimitAt
	stats.LastRateLimitChainID = l.lastRateLimitChainID
	stats.LastRateLimitMethod = l.lastRateLimitMethod
	stats.LastRateLimitWindowCredits = l.lastRateLimitWindowCredits
	stats.LastRateLimitWindowLimit = l.lastRateLimitWindowLimit
	l.rateMu.Unlock()

	return stats
}
