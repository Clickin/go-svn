package wc

import (
	"testing"

	"github.com/otuschhoff/go-svn/svn/skel"
)

func TestResolveConflictHunks(t *testing.T) {
	t.Parallel()
	contents := []byte("unchanged\n<<<<<<< .mine\nmine\n||||||| .r1\nbase\n=======\ntheirs\n>>>>>>> .r2\nmerged\n")
	if got := string(ResolveConflictHunks(contents, true)); got != "unchanged\nmine\nmerged\n" {
		t.Fatalf("mine-conflict = %q", got)
	}
	if got := string(ResolveConflictHunks(contents, false)); got != "unchanged\ntheirs\nmerged\n" {
		t.Fatalf("theirs-conflict = %q", got)
	}
}

func TestDecodeConflictNilNodes(t *testing.T) {
	t.Parallel()
	if got := conflictVersion(nil); got != (ConflictVersion{}) {
		t.Fatalf("conflictVersion(nil) = %+v", got)
	}
	if got := conflictVersion(&skel.Node{Children: make([]*skel.Node, 6)}); got != (ConflictVersion{}) {
		t.Fatalf("conflictVersion(nil children) = %+v", got)
	}
	var c Conflict
	decodeConflictRecords(skel.NewList(nil, skel.NewList(skel.NewString(conflictKindText), skel.NewList(nil, nil, nil))), &c)
	decodeConflictRecords(skel.NewList(skel.NewString(conflictKindProp), skel.NewList(nil), skel.NewList(nil)), &c)
	decodeConflictRecords(skel.NewList(skel.NewString(conflictKindTree), nil, nil, nil), &c)
	if !c.Text || !c.Property || !c.Tree {
		t.Fatalf("expected all conflict kinds decoded without panic: %+v", c)
	}
}
