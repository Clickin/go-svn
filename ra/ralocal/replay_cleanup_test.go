package ralocal

import (
	"context"
	"errors"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/svn"
)

type cleanupEditor struct {
	delta.Editor
	aborted int
}

func (e *cleanupEditor) AbortEdit(ctx context.Context) error {
	if ctx.Err() == nil {
		e.aborted++
	}
	return ctx.Err()
}

func TestReplayRangeCleanup(t *testing.T) {
	s := historyFixture(t)
	for _, atFinish := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		e := &cleanupEditor{Editor: delta.Noop()}
		err := s.ReplayRange(ctx, 1, 1, 0, true, func(svn.Revnum, svn.Props) (delta.Editor, error) {
			if !atFinish {
				cancel()
			}
			return e, nil
		}, func(svn.Revnum, svn.Props, delta.Editor) error { cancel(); return ctx.Err() })
		cancel()
		if !errors.Is(err, context.Canceled) || e.aborted != 1 {
			t.Errorf("finish=%t: %v, cleanups=%d", atFinish, err, e.aborted)
		}
	}
}
