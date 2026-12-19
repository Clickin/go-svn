package fsfs

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestWithWriteLockSerializes(t *testing.T) {
	name := filepath.Join(t.TempDir(), "write-lock")
	entered := make(chan struct{})
	release := make(chan struct{})
	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		if err := withWriteLock(context.Background(), name, func() error {
			close(entered)
			<-release
			return nil
		}); err != nil {
			t.Errorf("first lock: %v", err)
		}
	}()
	<-entered

	secondEntered := make(chan struct{})
	wait.Add(1)
	go func() {
		defer wait.Done()
		if err := withWriteLock(context.Background(), name, func() error {
			close(secondEntered)
			return nil
		}); err != nil {
			t.Errorf("second lock: %v", err)
		}
	}()
	select {
	case <-secondEntered:
		t.Fatal("second writer entered before the first released the lock")
	default:
	}
	close(release)
	wait.Wait()
	select {
	case <-secondEntered:
	default:
		t.Fatal("second writer never acquired the lock")
	}
}

func TestWithWriteLockRejectsCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	err := withWriteLock(ctx, filepath.Join(t.TempDir(), "write-lock"), func() error {
		called = true
		return nil
	})
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("error = %v, action called = %t", err, called)
	}
}

func TestExternalLockCancellation(t *testing.T) {
	if name := os.Getenv("SVN_TEST_LOCK"); name != "" {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if err := withWriteLock(ctx, name, func() error { return nil }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		return
	}
	name := filepath.Join(t.TempDir(), "write-lock")
	err := withWriteLock(t.Context(), name, func() error {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExternalLockCancellation$")
		cmd.Env = append(os.Environ(), "SVN_TEST_LOCK="+name)
		return cmd.Run()
	})
	if err != nil {
		t.Fatal(err)
	}
}
