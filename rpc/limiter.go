package rpc

import (
	"context"
	"fmt"
	"math"

	"golang.org/x/time/rate"
)

// ProviderConfig configures request and credit rate limits for one RPC
// provider. Multiple chains that reference the same provider share one
// limiter, which prevents them from exceeding a single API key's quota.
//
// A zero RequestsPerSecond or CreditsPerSecond disables that dimension. If
// both are zero, no limiter is installed.
//
// CreditCosts maps JSON-RPC method names to their provider-specific credit
// costs. It is intentionally data, not hard-coded policy: this SDK does not
// assume any particular provider's free tier.
type ProviderConfig struct {
	// RequestsPerSecond limits the number of RPC requests per second. Zero
	// disables request-count limiting.
	RequestsPerSecond float64
	// RequestBurst is the maximum request burst. Zero defaults to 1.
	RequestBurst int

	// CreditsPerSecond limits provider credits per second. Zero disables
	// credit limiting.
	CreditsPerSecond int
	// CreditBurst is the maximum credit burst. Zero defaults to
	// max(CreditsPerSecond, largest configured method cost).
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
	Wait(ctx context.Context, method string) error
}

type providerLimiter struct {
	requests *rate.Limiter
	credits  *rate.Limiter

	defaultCost int
	costs       map[string]int
}

// NewProviderLimiter builds a limiter from cfg. It returns (nil, nil) when
// both dimensions are disabled.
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
	for method, cost := range cfg.CreditCosts {
		if cost < 0 {
			return nil, fmt.Errorf("rpc: credit cost for %s must not be negative", method)
		}
	}

	if cfg.RequestsPerSecond == 0 && cfg.CreditsPerSecond == 0 {
		return nil, nil
	}

	l := &providerLimiter{
		defaultCost: cfg.DefaultCreditCost,
		costs:       make(map[string]int, len(cfg.CreditCosts)),
	}
	for method, cost := range cfg.CreditCosts {
		l.costs[method] = cost
	}

	if cfg.RequestsPerSecond > 0 {
		burst := cfg.RequestBurst
		if burst == 0 {
			burst = 1
		}
		l.requests = rate.NewLimiter(rate.Limit(cfg.RequestsPerSecond), burst)
	}

	if cfg.CreditsPerSecond > 0 {
		if l.defaultCost == 0 {
			l.defaultCost = 1
		}
		maxCost := l.defaultCost
		for _, cost := range l.costs {
			if cost > maxCost {
				maxCost = cost
			}
		}
		burst := cfg.CreditBurst
		if burst == 0 {
			burst = cfg.CreditsPerSecond
			if maxCost > burst {
				burst = maxCost
			}
		}
		if burst < maxCost {
			return nil, fmt.Errorf("rpc: CreditBurst %d is smaller than the largest request cost %d", burst, maxCost)
		}
		l.credits = rate.NewLimiter(rate.Limit(cfg.CreditsPerSecond), burst)
	}

	return l, nil
}

func (l *providerLimiter) Wait(ctx context.Context, method string) error {
	if l == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if l.credits != nil {
		if err := l.credits.WaitN(ctx, l.cost(method)); err != nil {
			return err
		}
	}
	if l.requests != nil {
		if err := l.requests.Wait(ctx); err != nil {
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
