//go:build linux

package wc

import (
	"os"

	"golang.org/x/sys/unix"
)

func tryCloneWorkingFile(_, _ string, _ os.FileMode) (bool, error) { return false, nil }

// tryCloneOpenFiles attempts a copy-on-write ioctl(FICLONE) on filesystems
// such as Btrfs, XFS, and bcachefs. Unlike hardlinks, FICLONE creates a
// distinct inode with copy-on-write extents so in-place working edits cannot
// mutate .svn/pristine.
func tryCloneOpenFiles(src, dst *os.File) bool {
	return unix.IoctlFileClone(int(dst.Fd()), int(src.Fd())) == nil
}
