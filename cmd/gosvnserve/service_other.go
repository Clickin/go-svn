//go:build !windows

package main

import (
	"context"
	"net"

	"github.com/otuschhoff/go-svn/server/svnproto"
)

func runService(context.Context, *svnproto.Server, func() (net.Listener, error)) error {
	panic("--service is registered only on Windows")
}
