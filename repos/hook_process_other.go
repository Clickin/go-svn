//go:build !unix && !windows

package repos

import (
	"context"
	"os/exec"
)

// CommandContext kills the child; WaitDelay bounds inherited pipes.
func hookCommand(ctx context.Context, path string, args []string) *exec.Cmd {
	return exec.CommandContext(ctx, path, args...)
}
