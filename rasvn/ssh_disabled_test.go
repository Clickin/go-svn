//go:build gosvn_no_ssh

package rasvn

import (
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestSSHDisabledBuildTagRejectsExplicitBuiltin(t *testing.T) {
	cfg := config.New()
	cfg.File("config").Set("tunnels", "ssh", "builtin")
	_, _, err := ra.Open(t.Context(), "svn+ssh://alice@example.invalid/repo", &ra.Callbacks{Config: cfg})
	if !errors.Is(err, svn.ErrRACannotCreateTunnel) {
		t.Fatalf("error = %v, want ErrRACannotCreateTunnel", err)
	}
}
