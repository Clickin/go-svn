// Package editcleanup bounds protocol cleanup independently of drive cancellation.
package editcleanup

import (
	"context"
	"time"

	"github.com/otuschhoff/go-svn/delta"
)

const abortTimeout = 5 * time.Second

// Abort invokes editor.AbortEdit under a bounded, non-canceled context.
func Abort(ctx context.Context, editor delta.Editor) error {
	if editor == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), abortTimeout)
	defer cancel()
	return editor.AbortEdit(cleanup)
}
