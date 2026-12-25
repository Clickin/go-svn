package flightlru_test

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/otuschhoff/go-svn/internal/flightlru"
)

func TestShardEvictionAndPromotion(t *testing.T) {
	var s flightlru.Shard[string, int]
	s.Put("a", 1, 10, 20)
	s.Put("b", 2, 10, 20)
	if v, ok := s.Get("a"); !ok || v != 1 {
		t.Fatalf("Get(a) = (%d, %v)", v, ok)
	}
	s.Put("c", 3, 10, 20)
	if _, ok := s.Get("b"); ok {
		t.Fatal("expected b to be evicted")
	}
	if s.Used() != 20 || s.Len() != 2 {
		t.Fatalf("Used=%d Len=%d, want 20 and 2", s.Used(), s.Len())
	}
}

func TestShardDoCoalescesConcurrentLoads(t *testing.T) {
	var s flightlru.Shard[string, int]
	var loads atomic.Int32
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, err := s.Do("k", 10, func() (int, int, error) {
				loads.Add(1)
				<-gate
				return 99, 1, nil
			})
			if err != nil || got != 99 {
				t.Errorf("Do = (%d, %v), want (99, nil)", got, err)
			}
		})
	}
	close(gate)
	wg.Wait()
	if n := loads.Load(); n != 1 {
		t.Fatalf("loads = %d, want 1", n)
	}
}

func TestShardDoContextAllowsWaiterCancel(t *testing.T) {
	var s flightlru.Shard[string, int]
	started := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _ = s.Do("k", 10, func() (int, int, error) {
			close(started)
			<-release
			return 7, 1, nil
		})
	})
	<-started
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.DoContext(ctx, "k", 10, func() (int, int, error) {
		return 0, 0, nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
	}
	close(release)
	wg.Wait()
}

func TestShardMaxIntBudgetDoesNotOverflow(t *testing.T) {
	var s flightlru.Shard[string, int]
	const half = math.MaxInt/2 + 1
	s.Put("a", 1, half, math.MaxInt)
	s.Put("b", 2, half, math.MaxInt)
	if _, ok := s.Get("a"); ok {
		t.Fatal("expected a to be evicted without integer overflow")
	}
	if s.Used() != half || s.Len() != 1 {
		t.Fatalf("Used=%d Len=%d, want %d and 1", s.Used(), s.Len(), half)
	}
}

func TestShardNilReceiverNilContextAndInPlaceUpdate(t *testing.T) {
	t.Parallel()

	// Nil *Shard receiver never panics.
	var nilShard *flightlru.Shard[string, int]
	if v, ok := nilShard.Get("a"); ok || v != 0 {
		t.Fatalf("nil Get = (%d, %v)", v, ok)
	}
	nilShard.Put("a", 1, 1, 10)
	nilShard.Remove("a")
	if nilShard.Used() != 0 || nilShard.Len() != 0 {
		t.Fatalf("nil Used/Len = (%d, %d)", nilShard.Used(), nilShard.Len())
	}
	if _, err := nilShard.Do("a", 10, nil); !errors.Is(err, flightlru.ErrAborted) {
		t.Fatalf("nil Do(nil) = %v, want ErrAborted", err)
	}
	if v, err := nilShard.Do("a", 10, func() (int, int, error) { return 42, 1, nil }); err != nil || v != 42 {
		t.Fatalf("nil Do(load) = (%d, %v), want (42, nil)", v, err)
	}

	// Nil ctx in DoContext is tolerated without panicking.
	var s flightlru.Shard[string, int]
	var nilCtx context.Context
	if v, err := s.DoContext(nilCtx, "k", 10, func() (int, int, error) { return 7, 2, nil }); err != nil || v != 7 {
		t.Fatalf("DoContext(nil) = (%d, %v), want (7, nil)", v, err)
	}

	// Updating an existing key reuses its entry and adjusts Used/order accurately.
	s.Put("k", 9, 4, 10)
	s.Put("other", 2, 6, 10)
	if v, ok := s.Get("k"); !ok || v != 9 {
		t.Fatalf("updated Get(k) = (%d, %v), want (9, true)", v, ok)
	}
	if s.Used() != 10 || s.Len() != 2 {
		t.Fatalf("Used=%d Len=%d, want 10 and 2", s.Used(), s.Len())
	}
}
