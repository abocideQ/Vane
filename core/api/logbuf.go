package api

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// LogEntry is one line in the in-memory log buffer. Source identifies where
// the line came from (app / kernel / script), Level is its severity.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Source  string    `json:"source"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// LogBuffer is a bounded in-memory ring buffer of application / kernel logs.
type LogBuffer struct {
	mu      sync.Mutex
	entries []LogEntry
	max     int
	onAdd   func(LogEntry)
}

// NewLogBuffer creates a buffer retaining at most max entries.
func NewLogBuffer(max int, onAdd func(LogEntry)) *LogBuffer {
	if max <= 0 {
		max = 500
	}
	return &LogBuffer{max: max, onAdd: onAdd}
}

func normalizeLogLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error", "err", "fatal", "panic":
		return "error"
	case "warn", "warning":
		return "warn"
	case "debug", "trace":
		return "debug"
	default:
		return "info"
	}
}

// Add appends an application log line. Passing "kernel" preserves the legacy
// call style and routes through kernel severity parsing.
func (l *LogBuffer) Add(level, msg string) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "kernel":
		l.AddKernel(msg)
	case "script":
		l.AddSource("script", "info", msg)
	default:
		l.AddSource("app", level, msg)
	}
}

// AddSource appends a log line with an explicit source and severity.
func (l *LogBuffer) AddSource(source, level, msg string) {
	msg = strings.TrimRight(msg, "\r\n")
	if msg == "" {
		return
	}
	if strings.TrimSpace(source) == "" {
		source = "app"
	}
	e := LogEntry{Time: time.Now(), Source: source, Level: normalizeLogLevel(level), Message: msg}
	l.mu.Lock()
	l.entries = append(l.entries, e)
	if len(l.entries) > l.max {
		l.entries = append([]LogEntry(nil), l.entries[len(l.entries)-l.max:]...)
	}
	cb := l.onAdd
	l.mu.Unlock()
	if cb != nil {
		cb(e)
	}
}

// AddKernel appends a mihomo kernel log line, extracting its severity from
// structured `level=...` text when present.
func (l *LogBuffer) AddKernel(line string) {
	level := "info"
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "level=error") || strings.Contains(lower, "level=fatal") || strings.Contains(lower, "level=panic"):
		level = "error"
	case strings.Contains(lower, "level=warn") || strings.Contains(lower, "level=warning"):
		level = "warn"
	case strings.Contains(lower, "level=debug") || strings.Contains(lower, "level=trace"):
		level = "debug"
	}
	l.AddSource("kernel", level, line)
}

// Infof / Warnf / Errorf helpers.
func (l *LogBuffer) Infof(format string, args ...any)  { l.Add("info", fmt.Sprintf(format, args...)) }
func (l *LogBuffer) Warnf(format string, args ...any)  { l.Add("warn", fmt.Sprintf(format, args...)) }
func (l *LogBuffer) Errorf(format string, args ...any) { l.Add("error", fmt.Sprintf(format, args...)) }

// List returns up to limit entries, newest last (chronological).
func (l *LogBuffer) List(limit int) []LogEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(l.entries)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]LogEntry, 0, limit)
	out = append(out, l.entries[n-limit:]...)
	return out
}

// Text renders all retained logs as plain text for export.
func (l *LogBuffer) Text() string {
	entries := l.List(0)
	var b strings.Builder
	for _, e := range entries {
		fmt.Fprintf(&b, "%s [%s] [%s] %s\n", e.Time.Format("2006-01-02 15:04:05.000"), e.Source, e.Level, e.Message)
	}
	return b.String()
}
