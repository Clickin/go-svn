package svnproto

import (
	"net"
	"syscall"
	"testing"
)

type retryListener struct {
	net.Listener
	calls int
}

func (l *retryListener) Accept() (net.Conn, error) {
	l.calls++
	if l.calls == 1 {
		return nil, &net.OpError{Op: "accept", Err: syscall.EMFILE}
	}
	return nil, net.ErrClosed
}
func (*retryListener) Close() error { return nil }

func TestAcceptRetry(t *testing.T) {
	l := new(retryListener)
	if err := (&Server{MaxConnections: 1}).Serve(l); err != net.ErrClosed || l.calls != 2 {
		t.Fatalf("%d: %v", l.calls, err)
	}
}
