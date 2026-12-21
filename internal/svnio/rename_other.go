//go:build !windows

package svnio

import "os"

func Rename(from, to string) error { return os.Rename(from, to) }
