package api

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// LogEntry is one line in the in-memory log buffer.
type LogEntry struct {
	Time    time.Time `json:"time"`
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

// Add appends a log line.
func (l *LogBuffer) Add(level, msg string) {
	msg = strings.TrimRight(msg, "\r\n")
	if msg == "" {
		return
	}
	e := LogEntry{Time: time.Now(), Level: level, Message: msg}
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
		fmt.Fprintf(&b, "%s [%s] %s\n", e.Time.Format("2006-01-02 15:04:05.000"), e.Level, e.Message)
	}
	return b.String()
}
