package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	monitor "github.com/xyjlk/go-usdt-monitor"
	"github.com/xyjlk/go-usdt-monitor/rpc"
)

type uiModel struct {
	ctx       context.Context
	monitor   *monitor.Monitor
	logCh     <-chan logEntry
	errCh     <-chan error
	transfers *atomic.Int64

	refresh    time.Duration
	window     time.Duration
	poll       time.Duration
	chainNames []string
	logLevel   slog.Level
	timestamp  monitor.TimestampMode

	width  int
	height int
	stats  map[string]rpc.Stats
	logs   []logEntry
}

func newUIModel(
	ctx context.Context,
	m *monitor.Monitor,
	logCh <-chan logEntry,
	transfers *atomic.Int64,
	opts cliOptions,
	chainNames []string,
) uiModel {
	return uiModel{
		ctx:        ctx,
		monitor:    m,
		logCh:      logCh,
		errCh:      m.Errors(),
		transfers:  transfers,
		refresh:    opts.window,
		window:     opts.window,
		poll:       opts.poll,
		chainNames: chainNames,
		logLevel:   opts.logLevel,
		timestamp:  opts.timestamp,
	}
}

func (m uiModel) Init() tea.Cmd {
	return tea.Batch(
		m.snapshotCmd(),
		waitLogCmd(m.logCh),
		waitErrCmd(m.errCh),
		waitCtxCmd(m.ctx),
		tickStatsCmd(m.refresh),
	)
}

func (m uiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case statsMsg:
		m.stats = msg.stats
		return m, nil

	case statsTickMsg:
		return m, tea.Batch(m.snapshotCmd(), tickStatsCmd(m.refresh))

	case logMsg:
		m.logs = append(m.logs, logEntry(msg))
		if len(m.logs) > 120 {
			m.logs = append([]logEntry(nil), m.logs[len(m.logs)-120:]...)
		}
		return m, waitLogCmd(m.logCh)

	case monitorErrMsg:
		m.logs = append(m.logs, errorLogEntry(msg.err))
		if len(m.logs) > 120 {
			m.logs = append([]logEntry(nil), m.logs[len(m.logs)-120:]...)
		}
		return m, waitErrCmd(m.errCh)

	case ctxDoneMsg:
		return m, tea.Quit

	case tea.KeyMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "r":
			return m, m.snapshotCmd()
		}
	}
	return m, nil
}

type statsMsg struct {
	stats map[string]rpc.Stats
}

type statsTickMsg struct{}

type logMsg logEntry

type monitorErrMsg struct {
	err error
}

type ctxDoneMsg struct{}

func (m uiModel) snapshotCmd() tea.Cmd {
	return func() tea.Msg {
		return statsMsg{stats: m.monitor.LimiterStats()}
	}
}

func tickStatsCmd(d time.Duration) tea.Cmd {
	if d <= 0 {
		d = time.Second
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return statsTickMsg{} })
}

func waitLogCmd(ch <-chan logEntry) tea.Cmd {
	return func() tea.Msg {
		entry, ok := <-ch
		if !ok {
			return nil
		}
		return logMsg(entry)
	}
}

func waitErrCmd(ch <-chan error) tea.Cmd {
	return func() tea.Msg {
		err, ok := <-ch
		if !ok || err == nil {
			return nil
		}
		return monitorErrMsg{err: err}
	}
}

func waitCtxCmd(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		<-ctx.Done()
		return ctxDoneMsg{}
	}
}

func errorLogEntry(err error) logEntry {
	entry := logEntry{At: time.Now(), Level: slog.LevelError, Message: err.Error()}
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) && rpcErr.Method != "" {
		entry.Fields = "method=" + rpcErr.Method
	}
	var chainErr *monitor.ChainError
	if errors.As(err, &chainErr) {
		prefix := fmt.Sprintf("chain=%d", chainErr.ChainID)
		if chainErr.ChainName != "" {
			prefix = fmt.Sprintf("chain=%s(%d)", chainErr.ChainName, chainErr.ChainID)
		}
		if entry.Fields != "" {
			entry.Fields = prefix + " " + entry.Fields
		} else {
			entry.Fields = prefix
		}
	}
	return entry
}
