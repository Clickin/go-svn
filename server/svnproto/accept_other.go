//go:build !windows

package svnproto

import "syscall"

const (
	acceptInterrupted = syscall.EINTR
	acceptAborted     = syscall.ECONNABORTED
	acceptReset       = syscall.ECONNRESET
)

func winsockExhausted(error) bool { return false }
