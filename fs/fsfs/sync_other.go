//go:build !darwin

package fsfs

import "os"

func syncFile(f *os.File) error { return f.Sync() }
