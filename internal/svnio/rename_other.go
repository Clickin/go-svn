//go:build !windows

package svnio

import (
	"fmt"
	"os"
)

// Rename atomically replaces to with from.
func Rename(from, to string) error {
	return os.Rename(from, to) //nolint:wrapcheck // *os.LinkError already names the operation and both paths.
}

// ReadFile reads path, retrying transient sharing errors on Windows.
func ReadFile(path string) ([]byte, error) {
	return ReadFileLimit(path, 0)
}

// ReadFileLimit reads path up to maxBytes (unlimited when maxBytes <= 0),
// returning ErrFileTooLarge if the file exceeds maxBytes.
func ReadFileLimit(path string, maxBytes int64) ([]byte, error) {
	data, err := readFileBounded(path, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}
