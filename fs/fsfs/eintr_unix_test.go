//go:build !windows

package fsfs

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestInterruptedLock(t *testing.T) {
	f, e := os.CreateTemp(t.TempDir(), "lock")
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	n := 0
	err := waitLock(f, func(fd uintptr, op int, l *unix.Flock_t) error {
		n++
		if n == 1 {
			return unix.EINTR
		}
		return unix.EBADF
	})
	if err != unix.EBADF || n != 2 {
		t.Fatalf("%d calls: %v", n, err)
	}
}
