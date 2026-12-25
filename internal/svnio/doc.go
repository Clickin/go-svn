// Package svnio replaces and reads files that other processes may hold open on Windows.
package svnio

import (
	"errors"
	"io"
	"math"
	"os"
)

// ErrFileTooLarge indicates ReadFileLimit observed more than maxBytes.
var ErrFileTooLarge = errors.New("file exceeds maximum size")

func readFileBounded(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path) //nolint:gosec // callers pass validated repository paths
	if err != nil {
		return nil, err //nolint:wrapcheck // platform wrapper formats path context after optional retry
	}
	defer func() { _ = file.Close() }()
	// Avoid maxBytes+1 signed overflow when maxBytes == math.MaxInt64.
	if maxBytes <= 0 || maxBytes == math.MaxInt64 {
		return io.ReadAll(file)
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrFileTooLarge
	}
	return data, nil
}
