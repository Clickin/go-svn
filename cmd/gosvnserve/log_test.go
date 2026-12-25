package main

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type overlapWriter struct {
	busy atomic.Bool
	t    *testing.T
}

func (w *overlapWriter) Write(p []byte) (int, error) {
	if w.busy.Swap(true) {
		w.t.Error("overlapping log writes")
	}
	time.Sleep(time.Millisecond)
	w.busy.Store(false)
	return len(p), nil
}

func TestConcurrentLog(t *testing.T) {
	logger := slog.New(&logHandler{out: &overlapWriter{t: t}})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { logger.Info("commit") })
	}
	wg.Wait()
}

func TestLogSanitizesLineBreaksAndRejectsNonRegularConfig(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(&logHandler{out: &buf})
	logger.Info("line1\nforged\rline2", "host", "127.0.0.1\r\nFAKE")
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 1 || strings.Contains(lines[0], "\r") {
		t.Fatalf("expected single sanitized log line, got %q", buf.String())
	}

	var o options
	o.root = t.TempDir()
	o.server.ConfigFile = t.TempDir()
	if err := o.resolvePaths(); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("resolvePaths(dir as config-file) = %v, want non-regular error", err)
	}
}
