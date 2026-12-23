//go:build !darwin && !linux

package wc

import "os"

func tryCloneWorkingFile(_, _ string, _ os.FileMode) (bool, error) { return false, nil }
func tryCloneOpenFiles(_, _ *os.File) bool                         { return false }
