package diff3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/otuschhoff/go-svn/svn"
)

const (
	// maxExternalDiff3Bytes caps merged output from an external --diff3-cmd
	// subprocess, matching the 256 MiB working-copy 3-way merge file bound.
	maxExternalDiff3Bytes = 256 << 20
)

var errExternalDiff3TooLarge = errors.New("external diff3 output exceeds maximum size")

type boundedOutput struct {
	limit int
	buf   bytes.Buffer
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.buf.Len() {
		return 0, errExternalDiff3TooLarge
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

// External follows svn_io_run_diff3_3: exit 1 is a merge with conflicts.
func External(ctx context.Context, tool string, mine, base, theirs []byte, mineLabel, baseLabel, theirsLabel string) (Result, error) {
	dir, err := os.MkdirTemp("", "diff3-")
	if err != nil {
		return Result{}, fmt.Errorf("create diff3 input directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	args := []string{"-E", "-m", "-L", mineLabel, "-L", baseLabel, "-L", theirsLabel}
	for i, data := range [][]byte{mine, base, theirs} {
		path := filepath.Join(dir, []string{"mine", "base", "theirs"}[i])
		if writeErr := os.WriteFile(path, data, 0o600); writeErr != nil {
			return Result{}, fmt.Errorf("write diff3 input: %w", writeErr)
		}
		args = append(args, path)
	}
	stdout := boundedOutput{limit: maxExternalDiff3Bytes}
	cmd := exec.CommandContext(ctx, tool, args...) //nolint:gosec // the caller selects the diff3 executable; labels and filenames are separate arguments
	cmd.Stdout = &stdout
	err = cmd.Run()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if errors.Is(err, errExternalDiff3TooLarge) {
		return Result{}, svn.Wrap(svn.ErrExternalProgram, fmt.Sprintf("%s: output exceeds %d bytes", tool, maxExternalDiff3Bytes), err)
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return Result{}, svn.Wrap(svn.ErrExternalProgram, tool+": "+err.Error(), err)
		}
	}
	return Result{Contents: stdout.buf.Bytes(), Conflicted: err != nil}, nil
}
