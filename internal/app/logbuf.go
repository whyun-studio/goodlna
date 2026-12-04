package app

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// LogBuffer keeps the most recent log lines in memory for the settings page.
// Each line gets an increasing sequence number so the page can poll for new
// lines only.
type LogBuffer struct {
	mu    sync.Mutex
	lines []string
	first int // sequence number of lines[0]
	max   int
}

func NewLogBuffer(max int) *LogBuffer { return &LogBuffer{max: max} }

// Write implements io.Writer for a slog text handler (one record per call).
func (b *LogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		b.lines = append(b.lines, line)
	}
	if over := len(b.lines) - b.max; over > 0 {
		b.lines = append(b.lines[:0:0], b.lines[over:]...)
		b.first += over
	}
	return len(p), nil
}

// Since returns lines with sequence number >= seq, and the next sequence number.
func (b *LogBuffer) Since(seq int) ([]string, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	next := b.first + len(b.lines)
	start := max(seq-b.first, 0)
	if start >= len(b.lines) {
		return nil, next
	}
	return append([]string(nil), b.lines[start:]...), next
}

// NewFileLogger returns a logger writing to path (rotated to path+".1" when it
// exceeds 5 MB at startup) and to buf. Debug lines go to the file only when
// debug is set.
func NewFileLogger(path string, buf *LogBuffer, debug bool) (*slog.Logger, io.Closer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, err
	}
	if st, err := os.Stat(path); err == nil && st.Size() > 5<<20 {
		os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, nil, err
	}
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	h := slog.NewTextHandler(io.MultiWriter(f, buf), &slog.HandlerOptions{Level: level})
	return slog.New(h), f, nil
}
