//go:build integration

package svnproto

import (
	"net"
	"os"
	"testing"

	"github.com/otuschhoff/go-svn/server"
)

// TestAcceptanceServer runs until scripts/acceptance stops the test binary.
func TestAcceptanceServer(t *testing.T) {
	root, addr := os.Getenv("GOSVN_ACCEPT_ROOT"), os.Getenv("GOSVN_ACCEPT_ADDR")
	if root == "" || addr == "" {
		t.Skip("acceptance server not requested")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	s := Server{Locator: server.Locator{Root: root}}
	t.Fatal(s.Serve(l))
}
