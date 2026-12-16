package repos_test

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/otuschhoff/go-svn/fs"
	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestNestedLogOverlappingSources(t *testing.T) {
	ctx := t.Context()
	repo := historyRepo(t)
	store, err := fs.Open(ctx, repo.Path())
	mustHistory(t, err)
	// r7 merges r6, then r8 merges both r6 and r7. r6 belongs under r7.
	for i, change := range []struct{ path, prop string }{{"/other", "/old:6"}, {"/copy", "/old:6\n/other:6-7"}} {
		txn, err := store.BeginTxn(ctx, svn.Revnum(6+i))
		mustHistory(t, err)
		root, err := txn.Root(ctx)
		mustHistory(t, err)
		mustHistory(t, root.ChangeNodeProp(ctx, change.path, "svn:mergeinfo", []byte(change.prop)))
		_, err = txn.Commit(ctx, nil, false)
		mustHistory(t, err)
	}
	var got []svn.Revnum
	err = repo.Log(ctx, ra.LogOptions{Paths: []string{"/copy"}, Start: 8, End: 8, IncludeMerged: true}, func(e *svn.LogEntry) error { got = append(got, e.Revision); return nil })
	mustHistory(t, err)
	if !slices.Equal(got, []svn.Revnum{8, 7, 6, svn.InvalidRevnum, svn.InvalidRevnum}) {
		t.Fatal(got)
	}
}

func TestGetMergeinfo(t *testing.T) {
	ctx := t.Context()
	repo := historyRepo(t)
	store, err := fs.Open(ctx, repo.Path())
	mustHistory(t, err)
	txn, err := store.BeginTxn(ctx, 6)
	mustHistory(t, err)
	root, err := txn.Root(ctx)
	mustHistory(t, err)
	for name, raw := range map[string]string{"/": "/src:1,2*", "/copy": "/other:3-4,5*", "/copy/f": "/file:6"} {
		mustHistory(t, root.ChangeNodeProp(ctx, name, "svn:mergeinfo", []byte(raw)))
	}
	_, err = txn.Commit(ctx, nil, false)
	mustHistory(t, err)
	for _, tc := range []struct {
		path        string
		mode        mergeinfo.Inheritance
		descendants bool
		want        map[string]string
	}{
		{"old/f", mergeinfo.InheritanceExplicit, false, nil},
		{"copy", mergeinfo.InheritanceExplicit, true, map[string]string{"copy": "/other:3-4,5*", "copy/f": "/file:6"}},
		{"old/f", mergeinfo.InheritanceInherited, false, map[string]string{"old/f": "/src/old/f:1"}},
		{"copy", mergeinfo.InheritanceInherited, false, map[string]string{"copy": "/other:3-4,5*"}},
		{"copy/f", mergeinfo.InheritanceNearestAncestor, false, map[string]string{"copy/f": "/other/f:3-4"}},
		{"copy", mergeinfo.InheritanceNearestAncestor, true, map[string]string{"copy": "/src/copy:1", "copy/f": "/file:6"}},
		{"", mergeinfo.InheritanceNearestAncestor, true, map[string]string{"copy": "/other:3-4,5*", "copy/f": "/file:6"}},
	} {
		catalog, err := repo.GetMergeinfo(ctx, []string{tc.path}, 7, tc.mode, tc.descendants)
		mustHistory(t, err)
		got := make(map[string]string)
		for name, info := range catalog {
			got[name] = mergeinfo.String(info)
		}
		if !maps.Equal(got, tc.want) {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
	if _, err := repo.GetMergeinfo(ctx, []string{"missing"}, 7, mergeinfo.InheritanceNearestAncestor, false); !errors.Is(err, svn.ErrFSNotFound) {
		t.Fatalf("missing target: %v", err)
	}
}
