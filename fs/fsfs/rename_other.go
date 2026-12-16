//go:build !windows

package fsfs

import "os"

func renameFile(from, to string) error { return os.Rename(from, to) }
