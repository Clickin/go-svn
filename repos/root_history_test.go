package repos_test

import (
	"testing"

	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
)

func TestRootInheritedProps(t *testing.T) {
	ctx := t.Context()
	repo := historyRepo(t)
	ed, err := repo.GetCommitEditor(ctx, repos.CommitOptions{})
	mustHistory(t, err)
	root, err := ed.OpenRoot(ctx, 6)
	mustHistory(t, err)
	mustHistory(t, root.ChangeProp(ctx, "p", []byte("v")))
	mustHistory(t, root.Close(ctx))
	mustHistory(t, ed.CloseEdit(ctx))
	for name, want := range map[string]int{"/": 0, "": 0, "/copy": 1} {
		p, err := repo.GetInheritedProps(ctx, name, 7)
		mustHistory(t, err)
		if len(p) != want {
			t.Errorf("%q: %v", name, p)
		}
	}
}

// libsvn_repos/log.c:2385,1999: no root shortcut for merged logs.
func TestEmptyMergedLog(t *testing.T) {
	mustHistory(t, historyRepo(t).Log(t.Context(), ra.LogOptions{Start: 6, End: 0, IncludeMerged: true}, func(e *svn.LogEntry) error { t.Errorf("unexpected r%d", e.Revision); return nil }))
}
