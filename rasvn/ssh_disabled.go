//go:build gosvn_no_ssh

package rasvn

import (
	"context"
	"fmt"
	"io"
	"net/url"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func openDefaultSSHTunnel(ctx context.Context, explicitBuiltin bool, parsed *url.URL, _ string, _ int, _ *ra.Callbacks) (io.ReadWriteCloser, error) {
	if explicitBuiltin {
		return nil, fmt.Errorf("%w: built-in SSH tunnel is disabled in this build (compiled with gosvn_no_ssh)", svn.ErrRACannotCreateTunnel)
	}
	return openTunnelProcessWithCommand(ctx, "ssh", "ssh -q --", parsed)
}
