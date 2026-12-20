package fsfs

import (
	"os"

	"golang.org/x/sys/unix"
)

// APR builds use either flock or fcntl (libsvn_subr/io.c: apr_file_lock).
// Linux keeps them independent. Cover both, using an open-file-description
// record lock so closing another descriptor cannot drop it.
func lockFile(file *os.File) error {
	if err := waitLock(func() error { return unix.Flock(int(file.Fd()), unix.LOCK_EX) }); err != nil {
		return err
	}
	return waitLock(func() error {
		return unix.FcntlFlock(file.Fd(), unix.F_OFD_SETLKW, &unix.Flock_t{Type: unix.F_WRLCK})
	})
}

func tryLockFile(file *os.File) error {
	if err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	return unix.FcntlFlock(file.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK})
}

func lockBusy(err error) bool {
	return err == unix.EACCES || err == unix.EAGAIN || err == unix.EWOULDBLOCK
}

func unlockFile(file *os.File) error {
	// Both locks are also released by the deferred Close on any error.
	if err := unix.FcntlFlock(file.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_UNLCK}); err != nil {
		return err
	}
	return unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
