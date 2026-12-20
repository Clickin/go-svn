package fsfs

import (
	"context"
	"os"
	"path/filepath"
	"sync"
)

// POSIX record locks are process-wide. Count holders and waiters alike.
type lockGate struct {
	busy chan struct{}
	refs int
}

var gatesMu sync.Mutex
var lockGates = make(map[string]*lockGate)

func (filesystem *FS) withDBLock(ctx context.Context, base string, action func() error) error {
	// UUID changes must not split the gate for an open repository.
	key := filesystem.instanceID
	if key == "" {
		var err error
		key, err = filepath.EvalSymlinks(filesystem.path)
		if err != nil {
			return err
		}
	}
	key += ":" + base
	return withKeyedLock(ctx, key, filepath.Join(filesystem.path, "db", base), action)
}

func withWriteLock(ctx context.Context, name string, action func() error) error {
	key, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	return withKeyedLock(ctx, key, name, action)
}

func withKeyedLock(ctx context.Context, key, name string, action func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gatesMu.Lock()
	gate := lockGates[key]
	if gate == nil {
		gate = &lockGate{busy: make(chan struct{}, 1)}
		lockGates[key] = gate
	}
	gate.refs++
	gatesMu.Unlock()
	defer func() {
		gatesMu.Lock()
		gate.refs--
		if gate.refs == 0 {
			delete(lockGates, key)
		}
		gatesMu.Unlock()
	}()
	select {
	case gate.busy <- struct{}{}:
		defer func() { <-gate.busy }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	file, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return err
	}
	defer file.Close()
	if err := lockFile(file); err != nil {
		return err
	}
	defer unlockFile(file)
	if err := ctx.Err(); err != nil {
		return err
	}
	return action()
}
