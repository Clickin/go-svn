package svnproto

import (
	"errors"

	"golang.org/x/sys/windows"
)

const (
	acceptInterrupted = windows.WSAEINTR
	acceptAborted     = windows.WSAECONNABORTED
	acceptReset       = windows.WSAECONNRESET
)

func winsockExhausted(err error) bool {
	return errors.Is(err, windows.WSAEMFILE) || errors.Is(err, windows.WSAENOBUFS)
}
