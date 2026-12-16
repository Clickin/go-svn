//go:build !windows

package fsfs

import "golang.org/x/sys/unix"

func waitLock(lock func() error) error {
	for {
		if err := lock(); err != unix.EINTR {
			return err
		}
	}
}
