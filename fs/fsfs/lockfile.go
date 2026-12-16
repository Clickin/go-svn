package fsfs

import (
	"context"
	"os"
	"path/filepath"
	"sync"
)

// POSIX record locks are process-wide. Keep non-reentrant gates for the
// process lifetime; acquire txn-current before pack before write.
var lockGates sync.Map // string -> chan struct{}

func (filesystem *FS) withDBLock(ctx context.Context, base string, action func() error) error {
	// Match libsvn_fs_fs/fs.c:fs_serialized_init; old formats without instance IDs may over-serialize.
	key := filesystem.uuid + ":" + filesystem.instanceID + ":" + base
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
	value, _ := lockGates.LoadOrStore(key, make(chan struct{}, 1))
	gate := value.(chan struct{})
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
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
