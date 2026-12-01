package logging

import (
	"bytes"
	"strings"
	"sync"
)

// RingBuffer captures recent log lines in memory (both general lines and
// WARN/ERROR lines) so telemetry heartbeats can report agent diagnostics
// even if no log file is configured or accessible.
type RingBuffer struct {
	mu        sync.Mutex
	partial   string
	lines     []string
	errLines  []string
	maxLines  int
	maxErrors int
}

// NewRingBuffer creates a bounded in-memory log ring buffer.
func NewRingBuffer(maxLines, maxErrors int) *RingBuffer {
	if maxLines <= 0 {
		maxLines = 120
	}
	if maxErrors <= 0 {
		maxErrors = 40
	}
	return &RingBuffer{
		lines:     make([]string, 0, maxLines),
		errLines:  make([]string, 0, maxErrors),
		maxLines:  maxLines,
		maxErrors: maxErrors,
	}
}

// Write implements io.Writer. Safe for concurrent callers.
func (r *RingBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	combined := r.partial + string(bytes.ReplaceAll(p, []byte("\r\n"), []byte("\n")))
	parts := strings.Split(combined, "\n")
	r.partial = parts[len(parts)-1]

	for _, line := range parts[:len(parts)-1] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 1000 {
			trimmed = trimmed[:1000] + "…"
		}
		r.lines = appendBounded(r.lines, trimmed, r.maxLines)
		if isWarnOrErrorLine(trimmed) {
			r.errLines = appendBounded(r.errLines, trimmed, r.maxErrors)
		}
	}
	return len(p), nil
}

// Tail returns up to n most recent log lines joined by newline.
func (r *RingBuffer) Tail(n int) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 || n > len(r.lines) {
		n = len(r.lines)
	}
	if n == 0 {
		return ""
	}
	return strings.Join(r.lines[len(r.lines)-n:], "\n")
}

// ErrorLines returns up to n most recent WARN/ERROR log lines.
func (r *RingBuffer) ErrorLines(n int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n <= 0 || n > len(r.errLines) {
		n = len(r.errLines)
	}
	if n == 0 {
		return nil
	}
	out := make([]string, n)
	copy(out, r.errLines[len(r.errLines)-n:])
	return out
}

func appendBounded(slice []string, item string, limit int) []string {
	if len(slice) >= limit {
		copy(slice, slice[1:])
		slice[len(slice)-1] = item
		return slice
	}
	return append(slice, item)
}

func isWarnOrErrorLine(line string) bool {
	return strings.Contains(line, `"level":"ERROR"`) ||
		strings.Contains(line, `"level":"WARN"`) ||
		strings.Contains(line, "level=ERROR") ||
		strings.Contains(line, "level=WARN")
}
