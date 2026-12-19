package fsfs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/otuschhoff/go-svn/svn"
)

// POSIX record locks are process-wide. Count holders and waiters alike.
type lockGate struct {
	busy chan struct{}
	refs int
}

var gatesMu sync.Mutex
var lockGates = make(map[string]*lockGate)

func (filesystem *FS) withDBLock(ctx context.Context, base string, action func() error) error {
	return filesystem.withRepoLock(ctx, base, false, func() error {
		if base == "write-lock" && filesystem.format.Number >= 4 && filesystem.format.Layout == LayoutSharded {
			minimum, err := readNumber(filepath.Join(filesystem.path, "db", "min-unpacked-rev"))
			if err != nil || minimum < 0 || minimum%filesystem.format.ShardSize != 0 {
				return svn.ErrFSCorrupt
			}
			filesystem.minUnpackedRev.Store(minimum)
		}
		return action()
	})
}

func (filesystem *FS) withRepoLock(ctx context.Context, base string, try bool, action func() error) error {
	// UUID changes must not split the gate for an open repository.
	key := filesystem.instanceID
	if key == "" {
		var err error
		key, err = filepath.Abs(filesystem.path)
		if err == nil {
			key, err = filepath.EvalSymlinks(key)
		}
		if err != nil {
			return err
		}
	}
	key += ":" + base
	return withKeyedLock(ctx, key, filepath.Join(filesystem.path, "db", base), try, action)
}

func withWriteLock(ctx context.Context, name string, action func() error) error {
	key, err := filepath.Abs(name)
	if err != nil {
		return err
	}
	return withKeyedLock(ctx, key, name, false, action)
}

func withKeyedLock(ctx context.Context, key, name string, try bool, action func() error) error {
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
	if try {
		select {
		case gate.busy <- struct{}{}:
			defer func() { <-gate.busy }()
		default:
			return svn.ErrFSRepBeingWritten
		}
	} else {
		select {
		case gate.busy <- struct{}{}:
			defer func() { <-gate.busy }()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	flags := os.O_RDWR
	if !try {
		flags |= os.O_CREATE
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			return err
		}
	}
	file, err := os.OpenFile(name, flags, 0o666)
	if try && errors.Is(err, os.ErrNotExist) {
		return svn.ErrFSNoSuchTransaction
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if try {
		if err := tryLockFile(file); err != nil {
			if lockBusy(err) {
				return svn.ErrFSRepBeingWritten
			}
			return err
		}
	} else if ctx.Done() != nil {
		for delay := time.Millisecond; ; delay = min(delay*2, 50*time.Millisecond) {
			err := tryLockFile(file)
			if err == nil {
				break
			}
			if !lockBusy(err) && !errors.Is(err, syscall.EINTR) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
	} else if err := lockFile(file); err != nil {
		return err
	}
	defer unlockFile(file)
	if err := ctx.Err(); err != nil {
		return err
	}
	return action()
}
