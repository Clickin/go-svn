package svnio

import (
	"bytes"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestReadFileAndRename(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	dst := filepath.Join(dir, "dst")
	want := []byte("hello svnio")
	if err := os.WriteFile(src, want, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(src)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFile = (%q, %v), want %q", got, err, want)
	}
	// Exact limit succeeds.
	got, err = ReadFileLimit(src, int64(len(want)))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFileLimit(exact) = (%q, %v)", got, err)
	}
	// Limit smaller than file fails with ErrFileTooLarge.
	if _, err = ReadFileLimit(src, int64(len(want)-1)); !errors.Is(err, ErrFileTooLarge) {
		t.Fatalf("ReadFileLimit(small) = %v, want ErrFileTooLarge", err)
	}
	// math.MaxInt64 must not overflow maxBytes+1.
	got, err = ReadFileLimit(src, math.MaxInt64)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFileLimit(MaxInt64) = (%q, %v), want %q", got, err, want)
	}
	if err = Rename(src, dst); err != nil {
		t.Fatalf("Rename = %v", err)
	}
	got, err = ReadFile(dst)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("ReadFile(dst) = (%q, %v)", got, err)
	}
}
