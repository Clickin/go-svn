// Package svnproto serves the ra_svn protocol over streams and TCP listeners.
package svnproto

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"

	"github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/server"
	"github.com/otuschhoff/go-svn/svn"
)

var ErrServerClosed = errors.New("svnproto: server closed")

// Server must not be copied or reconfigured after first use.
type Server struct {
	Locator                         server.Locator
	ConfigFile                      string
	Logger                          *slog.Logger
	ReadOnly                        bool  // Cap anonymous and authenticated access at read.
	Compression                     *int  // nil uses the default, 0 disables svndiff compression.
	MaxRequestSize, MaxResponseSize int64 // Bytes per command; zero disables the limit.
	MaxConnections                  int   // Concurrent connections per listener; zero is unlimited.

	mu        sync.Mutex
	listeners map[net.Listener]struct{}
	active    map[*connection]context.CancelFunc
	done      chan struct{}
	wg        sync.WaitGroup
}

// Serve owns l and runs svnserve.c's serve_interruptable loop per connection.
func (s *Server) Serve(l net.Listener) error {
	defer l.Close()
	s.mu.Lock()
	if s.done != nil {
		s.mu.Unlock()
		return ErrServerClosed
	}
	if s.listeners == nil {
		s.listeners = make(map[net.Listener]struct{})
	}
	s.listeners[l] = struct{}{}
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.listeners, l)
		s.mu.Unlock()
		s.wg.Done()
	}()
	var slots chan struct{}
	if s.MaxConnections > 0 {
		slots = make(chan struct{}, s.MaxConnections)
	}
	for {
		if slots != nil {
			slots <- struct{}{}
		}
		rw, err := l.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.done != nil
			s.mu.Unlock()
			if closed {
				return ErrServerClosed
			}
			return err
		}
		// Account for accepted sockets even before ServeConn registers them.
		s.wg.Go(func() {
			_ = s.ServeConn(context.Background(), rw, "")
			if slots != nil {
				<-slots
			}
		})
	}
}

// ServeConn serves a single stream, closing it on return or cancellation if
// it implements io.Closer. Other streams must arrange to unblock I/O themselves.
// tunnelUser is the transport identity (svnserve -t), not an authenticated user.
func (s *Server) ServeConn(ctx context.Context, rw io.ReadWriter, tunnelUser string) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c := &connection{reader: rasvn.NewLimitedReader(rw, s.MaxRequestSize), tunnelUser: tunnelUser,
		logger: s.Logger, compression: 5, output: rw, maxResponse: s.MaxResponseSize}
	if s.Compression != nil {
		c.compression = *s.Compression
	}
	c.writer = rasvn.NewWriter(c)
	if conn, ok := rw.(net.Conn); ok && c.logger != nil && conn.RemoteAddr() != nil {
		c.host, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
	}
	s.mu.Lock()
	if s.done != nil {
		s.mu.Unlock()
		if cl, ok := rw.(io.Closer); ok {
			s.closeStream(cl)
		}
		return ErrServerClosed
	}
	if s.active == nil {
		s.active = make(map[*connection]context.CancelFunc)
	}
	s.active[c] = cancel
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, c)
		s.mu.Unlock()
		s.wg.Done()
	}()
	defer func() {
		if recover() != nil {
			err = errors.New("svnproto: connection panic")
			if s.Logger != nil {
				s.Logger.Error("svnproto: connection panic")
			}
		} else if err != nil && s.Logger != nil {
			// Neither error text nor panic values are safe to log during authentication.
			code, _ := svn.ErrorCode(err)
			c.logEvent(slog.LevelDebug, "svnproto: connection failed", int(code))
		}
	}()
	if cl, ok := rw.(io.Closer); ok {
		// Join a concurrent cancellation close before reporting completion.
		closeStream := sync.OnceFunc(func() { s.closeStream(cl) })
		stop := context.AfterFunc(ctx, closeStream)
		defer closeStream()
		defer stop()
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	err = c.handshake(ctx, s)
	if c.session != nil {
		defer c.session.Close()
	}
	if err == nil {
		err = c.commands(ctx)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Cancellation can call Close outside ServeConn's recovery frame.
func (s *Server) closeStream(cl io.Closer) {
	defer func() {
		if recover() != nil && s.Logger != nil {
			s.Logger.Error("svnproto: panic closing stream")
		}
	}()
	_ = cl.Close()
}

// Shutdown stops accepting, cancels active connections and waits for them.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	if s.done == nil {
		s.done = make(chan struct{})
		for l := range s.listeners {
			l.Close()
		}
		for _, cancel := range s.active {
			cancel()
		}
		go func() { s.wg.Wait(); close(s.done) }()
	}
	done := s.done
	s.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
