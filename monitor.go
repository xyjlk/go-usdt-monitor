package monitor

import (
	"context"
	"fmt"
	"sync"

	"github.com/xyjlk/go-usdt-monitor/rpc"
)

// Monitor scans one USDT contract on each configured chain and delivers
// decoded Transfer events.
type Monitor struct {
	cfg *runtimeConfig

	mu       sync.Mutex
	started  bool
	starting bool
	stopped  bool
	cancel   context.CancelFunc
	wg       sync.WaitGroup

	clients  []*rpc.Client
	scanners []*chainScanner
	limiters map[string]rpc.Limiter

	handlersMu      sync.RWMutex
	transferHandler TransferHandler
	reorgHandler    ReorgHandler

	errors   chan error
	shutdown sync.Once
}

// New validates cfg and creates a Monitor. It does not connect to any RPC
// endpoint until Start is called.
func New(cfg Config) (*Monitor, error) {
	normalized, err := normalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Monitor{
		cfg:      normalized,
		limiters: make(map[string]rpc.Limiter),
		errors:   make(chan error, 64),
	}, nil
}

// OnTransfer registers the handler for decoded Transfer events. It should
// normally be called before Start, but may be replaced while running.
func (m *Monitor) OnTransfer(handler TransferHandler) {
	m.handlersMu.Lock()
	defer m.handlersMu.Unlock()
	m.transferHandler = handler
}

// OnReorg registers an optional handler for chain reorganization
// notifications. It should normally be called before Start.
func (m *Monitor) OnReorg(handler ReorgHandler) {
	m.handlersMu.Lock()
	defer m.handlersMu.Unlock()
	m.reorgHandler = handler
}

// Errors returns a channel of non-fatal scan errors. The channel is closed
// after Wait returns. Sends are non-blocking; if the buffer is full, an error
// is logged and dropped.
func (m *Monitor) Errors() <-chan error {
	return m.errors
}

// LimiterStats returns a snapshot of provider credit/request limiter usage,
// keyed by provider name. It is intended for diagnostics and monitoring. The
// returned maps are copies.
func (m *Monitor) LimiterStats() map[string]rpc.Stats {
	m.mu.Lock()
	limiters := make(map[string]rpc.Limiter, len(m.limiters))
	for name, limiter := range m.limiters {
		limiters[name] = limiter
	}
	m.mu.Unlock()

	stats := make(map[string]rpc.Stats, len(limiters))
	for name, limiter := range limiters {
		if provider, ok := limiter.(rpc.StatsProvider); ok {
			stats[name] = provider.Stats()
		}
	}
	return stats
}

// Start validates connectivity and chain metadata, then starts one scan loop
// per chain. It returns after the loops are started and does not block.
//
// Canceling ctx stops the monitor as if Stop were called. Start may only be
// called once.
func (m *Monitor) Start(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("monitor: nil context")
	}
	m.handlersMu.RLock()
	handler := m.transferHandler
	m.handlersMu.RUnlock()
	if handler == nil {
		return ErrNoTransferHandler
	}

	m.mu.Lock()
	if m.stopped {
		m.mu.Unlock()
		return ErrStopped
	}
	if m.started || m.starting {
		m.mu.Unlock()
		return ErrAlreadyStarted
	}
	m.starting = true
	runCtx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	m.mu.Unlock()

	cleanup := func() {
		cancel()
		for _, client := range m.clients {
			client.Close()
		}
		m.mu.Lock()
		m.clients = nil
		m.scanners = nil
		m.starting = false
		m.mu.Unlock()
	}

	limiters := make(map[string]rpc.Limiter)
	for name, provider := range m.cfg.providers {
		limiter, err := rpc.NewProviderLimiter(provider)
		if err != nil {
			cleanup()
			return &ConfigError{Field: "Providers." + name, Err: err}
		}
		if limiter != nil {
			limiters[name] = limiter
		}
	}

	for i, spec := range m.cfg.chains {
		client, err := rpc.New(runCtx, rpc.Config{
			URL:            spec.rpcURL,
			ChainID:        spec.chainID,
			Retry:          m.cfg.retry,
			RequestTimeout: m.cfg.requestTimeout,
			HTTPClient:     m.cfg.httpClient,
			Limiter:        limiters[spec.provider],
			Logger:         m.cfg.logger,
		})
		if err != nil {
			cleanup()
			return &ChainError{ChainID: spec.chainID, ChainName: spec.name, Op: "create RPC client", Err: err}
		}
		m.clients = append(m.clients, client)

		scanner := newChainScanner(spec, client, m.cfg, i, m.handleTransfer, m.handleReorg)
		scanner.onError = m.report
		if err := scanner.init(runCtx); err != nil {
			cleanup()
			return err
		}
		m.scanners = append(m.scanners, scanner)
	}

	if err := runCtx.Err(); err != nil {
		cleanup()
		if m.isStopped() {
			return ErrStopped
		}
		return err
	}

	m.mu.Lock()
	m.limiters = limiters
	m.started = true
	m.starting = false
	m.wg.Add(len(m.scanners))
	m.mu.Unlock()

	for _, scanner := range m.scanners {
		go func(s *chainScanner) {
			defer m.wg.Done()
			s.run(runCtx)
		}(scanner)
	}
	return nil
}

// Stop requests a graceful stop. It is safe to call multiple times and from a
// callback. Stop does not wait for goroutines; call Wait for that.
func (m *Monitor) Stop() {
	m.mu.Lock()
	m.stopped = true
	cancel := m.cancel
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Wait blocks until all scan loops have exited, then closes clients and the
// Errors channel. It returns ErrNotStarted if Start was never called.
//
// Wait must not be called from inside a transfer or reorg callback because the
// callback runs on a scan loop.
func (m *Monitor) Wait() error {
	m.mu.Lock()
	started := m.started
	starting := m.starting
	m.mu.Unlock()
	if !started {
		if starting {
			return fmt.Errorf("monitor: Start is still in progress")
		}
		return ErrNotStarted
	}

	m.wg.Wait()
	m.shutdown.Do(func() {
		for _, client := range m.clients {
			client.Close()
		}
		close(m.errors)
	})
	return nil
}

func (m *Monitor) handleTransfer(ctx context.Context, event TransferEvent) error {
	m.handlersMu.RLock()
	handler := m.transferHandler
	m.handlersMu.RUnlock()
	if handler == nil {
		return ErrNoTransferHandler
	}
	return handler(ctx, event)
}

func (m *Monitor) handleReorg(ctx context.Context, event ReorgEvent) error {
	m.handlersMu.RLock()
	handler := m.reorgHandler
	m.handlersMu.RUnlock()
	if handler == nil {
		return nil
	}
	return handler(ctx, event)
}

func (m *Monitor) report(err error) {
	if err == nil {
		return
	}
	select {
	case m.errors <- err:
	default:
		m.cfg.logger.Warn("dropping diagnostic error because the error channel is full",
			"error", err,
		)
	}
}

func (m *Monitor) isStopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopped
}
