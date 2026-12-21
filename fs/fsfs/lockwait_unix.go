//go:build !windows && !js && !wasip1

package fsfs

import (
	"errors"

	"golang.org/x/sys/unix"
)

func waitLock(lock func() error) error {
	for {
		if err := lock(); !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
