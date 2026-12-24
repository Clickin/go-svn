package client_test

import (
	"path/filepath"
	"testing"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/wc"
)

func TestWorkingCopyMergeinfoInheritanceAndElision(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "other"},
		{Kind: client.ActionMkdir, Path: "trunk"},
		{Kind: client.ActionMkdir, Path: "trunk/child"},
		{Kind: client.ActionSetProperty, Path: "trunk", PropertyName: props.Mergeinfo, PropertyValue: []byte("/source:1-3,5*")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err = instance.Checkout(ctx, rootURL+"/trunk", working, 1, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(working, "child")
	inherited, err := instance.WorkingCopyMergeinfo(ctx, child, mergeinfo.InheritanceInherited)
	if err != nil {
		t.Fatal(err)
	}
	if got := mergeinfo.String(inherited.Mergeinfo); got != "/source/child:1-3" || !inherited.Inherited {
		t.Fatalf("inherited mergeinfo = %q, inherited=%v", got, inherited.Inherited)
	}
	nearest, err := instance.WorkingCopyMergeinfo(ctx, child, mergeinfo.InheritanceNearestAncestor)
	if err != nil {
		t.Fatal(err)
	}
	if got := mergeinfo.String(nearest.Mergeinfo); got != "/source/child:1-3,5*" {
		t.Fatalf("nearest mergeinfo = %q", got)
	}
	if err = instance.SetWorkingCopyMergeinfo(ctx, child, inherited.Mergeinfo, true); err != nil {
		t.Fatal(err)
	}
	database, err := wc.Open(ctx, working, wc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	info, err := database.Info(ctx, child)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.WorkingProperties[props.Mergeinfo]) != 0 {
		t.Fatalf("redundant explicit mergeinfo was not elided: %q", info.WorkingProperties[props.Mergeinfo])
	}
	if _, err = instance.Switch(ctx, child, rootURL+"/other", 1, wc.UpdateOptions{Depth: svn.DepthInfinity, IgnoreAncestry: true}); err != nil {
		t.Fatal(err)
	}
	switched, err := instance.WorkingCopyMergeinfo(ctx, child, mergeinfo.InheritanceInherited)
	if err != nil || switched.Inherited {
		t.Fatalf("switched inheritance = %+v, %v", switched, err)
	}
	if err = instance.SetWorkingCopyMergeinfo(ctx, child, inherited.Mergeinfo, true); err != nil {
		t.Fatal(err)
	}
	explicit, err := instance.WorkingCopyMergeinfo(ctx, child, mergeinfo.InheritanceExplicit)
	if err != nil || mergeinfo.String(explicit.Mergeinfo) != "/source/child:1-3" {
		t.Fatalf("incorrect switched elision %+v %v", explicit, err)
	}
}

func TestMergeinfoLogStreamsEntriesAndNonInheritableFlag(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	if _, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "src"},
		{Kind: client.ActionPut, Path: "src/f", Content: []byte("1\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{props.Log: []byte("r1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionCopy, Path: "dst", Source: rootURL + "/src", Revision: 1, NodeKind: svn.NodeDir},
	}, client.MuccOptions{BaseRevision: 1, RevisionProperties: svn.Props{props.Log: []byte("r2")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionPut, Path: "src/f", Content: []byte("3\n")},
	}, client.MuccOptions{BaseRevision: 2, RevisionProperties: svn.Props{props.Log: []byte("r3")}}); err != nil {
		t.Fatal(err)
	}
	if _, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionPut, Path: "src/f", Content: []byte("4\n")},
		{Kind: client.ActionSetProperty, Path: "dst", PropertyName: props.Mergeinfo, PropertyValue: []byte("/src:3*")},
	}, client.MuccOptions{BaseRevision: 3, RevisionProperties: svn.Props{props.Log: []byte("r4")}}); err != nil {
		t.Fatal(err)
	}

	var mergedRevs []svn.Revnum
	var nonInh []bool
	if err = instance.MergeinfoLogDepth(ctx, rootURL+"/src", rootURL+"/dst", svn.Revision{}, true, 0, svn.InvalidRevnum, svn.DepthInfinity, func(entry *svn.LogEntry) error {
		mergedRevs = append(mergedRevs, entry.Revision)
		nonInh = append(nonInh, entry.NonInheritable)
		return nil
	}); err != nil {
		t.Fatalf("MergeinfoLogDepth: %v", err)
	}
	if len(mergedRevs) != 1 || mergedRevs[0] != 3 || !nonInh[0] {
		t.Fatalf("mergedRevs=%v nonInh=%v, want [3] and [true]", mergedRevs, nonInh)
	}
}
