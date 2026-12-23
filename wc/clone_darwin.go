//go:build darwin

package wc

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// tryCloneWorkingFile attempts a copy-on-write APFS clonefile(2) from srcPath
// (a read-only .svn/pristine file) to dstPath. Unlike hardlinks, APFS clones
// allocate a distinct inode and copy blocks on first write, so in-place edits
// to the working file can never corrupt .svn/pristine.
//
// Returns (true, nil) if dstPath was created via clonefile and chmodded to mode.
// Returns (false, os.ErrExist) if dstPath already exists, or (false, nil) if
// the filesystem does not support clonefile and callers should fall back to copy.
func tryCloneWorkingFile(srcPath, dstPath string, mode os.FileMode) (bool, error) {
	err := unix.Clonefile(srcPath, dstPath, unix.CLONE_NOFOLLOW)
	if err != nil {
		if errors.Is(err, syscall.EEXIST) {
			return false, os.ErrExist
		}
		if errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL) {
			return false, nil
		}
		return false, fmt.Errorf("clonefile %q to %q: %w", srcPath, dstPath, err)
	}
	if chmodErr := os.Chmod(dstPath, mode); chmodErr != nil {
		_ = os.Remove(dstPath)
		return false, fmt.Errorf("chmod cloned working file %q: %w", dstPath, chmodErr)
	}
	return true, nil
}

func tryCloneOpenFiles(_, _ *os.File) bool { return false }
