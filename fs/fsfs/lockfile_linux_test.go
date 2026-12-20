package fsfs

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWriteLockExcludesAPR(t *testing.T) {
	name := filepath.Join(t.TempDir(), "write-lock")
	err := withWriteLock(t.Context(), name, func() error {
		other, err := os.OpenFile(name, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		defer other.Close()
		if err := unix.Flock(int(other.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != unix.EWOULDBLOCK {
			t.Fatalf("APR flock while Go holds write-lock: %v", err)
		}
		if err := unix.FcntlFlock(other.Fd(), unix.F_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != unix.EAGAIN && err != unix.EACCES {
			t.Fatalf("APR fcntl while Go holds write-lock: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
