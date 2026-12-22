package main

import (
	"log/slog"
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
