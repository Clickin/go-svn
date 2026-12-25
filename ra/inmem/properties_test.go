package inmem

import (
	"context"
	"sync"
	"testing"

	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/svn"
)

func TestChangePropsEmptyAndDeleted(t *testing.T) {
	old := svn.Props{"removed": nil, "same": {}}
	current := svn.Props{"added": nil, "same": nil}
	got := make(svn.Props)
	err := changeProps(t.Context(), func(_ context.Context, name string, value []byte) error {
		got[name] = value
		return nil
	}, old, current)
	if err != nil {
		t.Fatal(err)
	}
	if removed, ok := got["removed"]; !ok || removed != nil || got["added"] == nil || len(got["added"]) != 0 || len(got) != 2 {
		t.Fatalf("property changes = %#v", got)
	}
}

func TestConcurrentChangeRevPropAndNearestAncestorMergeinfo(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repo := NewRepository("https://example.com/svn", "uuid-1")
	parent := Directory(map[string]*Node{"child": Directory()})
	parent.Props[props.Mergeinfo] = []byte("/src:1-2")
	parent.Children["child"].Props[props.Mergeinfo] = []byte("/src/child:1-5")
	repo.AddRevision(Revision{Root: Directory(map[string]*Node{"trunk": parent}), Props: svn.Props{props.Author: []byte("alice"), props.Log: []byte("r1")}})

	sess, err := repo.Open("https://example.com/svn")
	if err != nil {
		t.Fatal(err)
	}

	// Nearest-ancestor lookup on trunk/child must skip trunk/child's own explicit
	// mergeinfo and return trunk's mergeinfo.
	mi, err := sess.GetMergeinfo(ctx, []string{"trunk/child"}, 1, mergeinfo.InheritanceNearestAncestor, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := mergeinfo.String(mi["trunk/child"]); got != "/src:1-2" {
		t.Fatalf("nearest-ancestor mergeinfo = %q, want /src:1-2", got)
	}

	// Concurrent ChangeRevProp and Log/RevProps reads must be race-free.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				_ = sess.ChangeRevProp(ctx, 1, "custom:counter", []byte("v"), nil, true)
			}
		})
		wg.Go(func() {
			for range 50 {
				_, _ = sess.RevProps(ctx, 1)
				_ = sess.Log(ctx, ra.LogOptions{Start: 1, End: 1}, func(*svn.LogEntry) error { return nil })
			}
		})
	}
	wg.Wait()
}
