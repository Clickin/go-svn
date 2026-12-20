//go:build !unix

package repos

import "os/exec"

// CommandContext kills the child; WaitDelay bounds inherited pipes.
func configureHookProcess(*exec.Cmd) {}
