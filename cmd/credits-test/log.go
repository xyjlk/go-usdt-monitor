package main

import (
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"
)

type logEntry struct {
	At      time.Time
	Level   slog.Level
	Message string
	Fields  string
}

type channelLogger struct {
	level slog.Level
	ch    chan<- logEntry
}

func newChannelLogger(level slog.Level, ch chan<- logEntry) *channelLogger {
	return &channelLogger{level: level, ch: ch}
}

func (l *channelLogger) Debug(msg string, args ...any) {
	l.write(slog.LevelDebug, msg, args)
}

func (l *channelLogger) Info(msg string, args ...any) {
	l.write(slog.LevelInfo, msg, args)
}

func (l *channelLogger) Warn(msg string, args ...any) {
	l.write(slog.LevelWarn, msg, args)
}

func (l *channelLogger) Error(msg string, args ...any) {
	l.write(slog.LevelError, msg, args)
}

func (l *channelLogger) write(level slog.Level, msg string, args []any) {
	if level < l.level {
		return
	}
	entry := logEntry{
		At:      time.Now(),
		Level:   level,
		Message: msg,
		Fields:  formatLogFields(args),
	}
	select {
	case l.ch <- entry:
	default:
		// Diagnostics must never block the SDK or the UI.
	}
}

type plainLogger struct {
	level slog.Level
}

func newPlainLogger(level slog.Level) *plainLogger {
	return &plainLogger{level: level}
}

func (l *plainLogger) Debug(msg string, args ...any) { l.write(slog.LevelDebug, msg, args) }
func (l *plainLogger) Info(msg string, args ...any)  { l.write(slog.LevelInfo, msg, args) }
func (l *plainLogger) Warn(msg string, args ...any)  { l.write(slog.LevelWarn, msg, args) }
func (l *plainLogger) Error(msg string, args ...any) { l.write(slog.LevelError, msg, args) }

func (l *plainLogger) write(level slog.Level, msg string, args []any) {
	if level < l.level {
		return
	}
	fields := formatLogFields(args)
	if fields == "" {
		fmt.Fprintf(os.Stderr, "%s %-5s %s\n", time.Now().Format("15:04:05"), levelLabel(level), msg)
		return
	}
	fmt.Fprintf(os.Stderr, "%s %-5s %s  %s\n", time.Now().Format("15:04:05"), levelLabel(level), msg, fields)
}

func levelLabel(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "ERROR"
	case level >= slog.LevelWarn:
		return "WARN"
	case level >= slog.LevelInfo:
		return "INFO"
	default:
		return "DEBUG"
	}
}

var logFieldPriority = map[string]int{
	"chain":                0,
	"chain_id":             1,
	"method":               2,
	"cost":                 3,
	"attempt":              4,
	"max_attempts":         5,
	"delay":                6,
	"kind":                 7,
	"window_credits":       8,
	"window_limit":         9,
	"available_credits":    10,
	"local_window_credits": 11,
	"local_window_limit":   12,
	"rate_limit_events":    13,
	"tx_hash":              14,
	"log_index":            15,
	"fork_block":           16,
	"detected_block":       17,
	"diagnosis":            18,
	"error":                19,
}

var logFieldSkip = map[string]bool{
	"window_by_chain":              true,
	"window_by_method":             true,
	"local_window_by_chain":        true,
	"local_window_by_method":       true,
	"effective_credits_per_second": true,
}

type logField struct {
	key   string
	value string
	rank  int
}

func formatLogFields(args []any) string {
	fields := make([]logField, 0, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		key, ok := args[i].(string)
		if !ok {
			continue
		}
		if logFieldSkip[key] {
			continue
		}
		value := compactValue(args[i+1])
		if value == "" {
			continue
		}
		rank, ok := logFieldPriority[key]
		if !ok {
			rank = 100
		}
		fields = append(fields, logField{key: key, value: value, rank: rank})
	}
	sort.SliceStable(fields, func(i, j int) bool {
		if fields[i].rank != fields[j].rank {
			return fields[i].rank < fields[j].rank
		}
		return fields[i].key < fields[j].key
	})

	parts := make([]string, 0, len(fields))
	for _, field := range fields {
		parts = append(parts, field.key+"="+field.value)
	}
	out := strings.Join(parts, " ")
	if len(out) > 220 {
		out = out[:217] + "..."
	}
	return out
}

func compactValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return strings.ReplaceAll(strings.ReplaceAll(typed, "\n", " "), "\r", " ")
	case error:
		return strings.ReplaceAll(strings.ReplaceAll(typed.Error(), "\n", " "), "\r", " ")
	case time.Duration:
		return typed.String()
	default:
		return fmt.Sprint(value)
	}
}
