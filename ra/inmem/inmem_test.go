package inmem_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/ra"
	"github.com/otuschhoff/go-svn/ra/conformance"
	"github.com/otuschhoff/go-svn/ra/inmem"
	"github.com/otuschhoff/go-svn/svn"
)

func TestLogCancellationBetweenRevisions(t *testing.T) {
	const root = "memory://log"
	repo := inmem.NewRepository(root, "uuid")
	repo.AddRevision(inmem.Revision{Root: inmem.Directory()})
	session, err := repo.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = session.Log(ctx, ra.LogOptions{Start: 1, End: 0}, func(entry *svn.LogEntry) error {
		if entry.Revision != 1 {
			t.Fatalf("unexpected revision after cancellation: %d", entry.Revision)
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Log returned %v, want cancellation", err)
	}
}

func TestCommitEditorRejectsInvalidPaths(t *testing.T) {
	const rootURL = "memory://paths"
	repo := inmem.NewRepository(rootURL, "uuid")
	session, err := repo.Open(rootURL)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)
	ctx := t.Context()
	editor, err := session.GetCommitEditor(ctx, svn.Props{"svn:log": []byte("test")}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = editor.AbortEdit(ctx) }()
	root, err := editor.OpenRoot(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", ".", "..", "a/../b", "/"} {
		if _, addErr := root.AddFile(ctx, bad, nil); !errors.Is(addErr, svn.ErrIncorrectParams) {
			t.Fatalf("AddFile(%q) = %v, want ErrIncorrectParams", bad, addErr)
		}
	}
}

func TestGetLocksFiltersByPrefixAndDepth(t *testing.T) {
	const rootURL = "memory://locks"
	repo := inmem.NewRepository(rootURL, "uuid")
	repo.AddRevision(inmem.Revision{Root: inmem.Directory(map[string]*inmem.Node{
		"trunk": inmem.Directory(map[string]*inmem.Node{
			"a.txt": inmem.File([]byte("a")),
			"sub":   inmem.Directory(map[string]*inmem.Node{"b.txt": inmem.File([]byte("b"))}),
		}),
		"trunk2":   inmem.Directory(map[string]*inmem.Node{"c.txt": inmem.File([]byte("c"))}),
		"branches": inmem.Directory(map[string]*inmem.Node{"d.txt": inmem.File([]byte("d"))}),
	})})
	session, err := repo.Open(rootURL)
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)
	ctx := t.Context()
	if err = session.Lock(ctx, map[string]svn.Revnum{
		"trunk/a.txt":     1,
		"trunk/sub/b.txt": 1,
		"trunk2/c.txt":    1,
		"branches/d.txt":  1,
	}, "test", false, nil); err != nil {
		t.Fatal(err)
	}
	gotInf, err := session.GetLocks(ctx, "trunk", svn.DepthInfinity)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotInf) != 2 || gotInf["/trunk/a.txt"] == nil || gotInf["/trunk/sub/b.txt"] == nil {
		t.Fatalf("DepthInfinity locks = %v, want only /trunk/* locks", gotInf)
	}
	gotFiles, err := session.GetLocks(ctx, "trunk", svn.DepthFiles)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotFiles) != 1 || gotFiles["/trunk/a.txt"] == nil {
		t.Fatalf("DepthFiles locks = %v, want only /trunk/a.txt", gotFiles)
	}
}

func TestConformance(t *testing.T) {
	const rootURL = "memory://fixture"
	const uuid = "9a160628-1f61-42df-a452-d2ecbd30690f"
	repository := inmem.NewRepository(rootURL, uuid)
	first := inmem.Directory(map[string]*inmem.Node{"trunk": withProps(inmem.Directory(map[string]*inmem.Node{
		"README.txt": withProps(inmem.File([]byte("first\n")), svn.Props{"svn:eol-style": []byte("LF")}),
		"old.txt":    inmem.File([]byte("old\n")),
	}), svn.Props{"svn:mergeinfo": []byte("/branches:1-2"), "custom:inherited": []byte("yes")})})
	repository.AddRevision(inmem.Revision{Root: first, Time: time.Unix(100, 0), Props: svn.Props{"svn:author": []byte("alice"), "svn:log": []byte("initial")}, Changes: []svn.ChangedPath{{Path: "/trunk", Action: svn.LogAdded, NodeKind: svn.NodeDir}}})
	second := inmem.Directory(map[string]*inmem.Node{"trunk": withProps(inmem.Directory(map[string]*inmem.Node{
		"README.txt": withProps(inmem.File([]byte("first\nsecond\n")), svn.Props{"svn:eol-style": []byte("LF")}),
	}), svn.Props{"svn:mergeinfo": []byte("/branches:1-2"), "custom:inherited": []byte("yes")})})
	repository.AddRevision(inmem.Revision{Root: second, Time: time.Unix(200, 0), Props: svn.Props{"svn:author": []byte("bob"), "svn:log": []byte("update")}, Changes: []svn.ChangedPath{{Path: "/trunk/README.txt", Action: svn.LogModified, NodeKind: svn.NodeFile}, {Path: "/trunk/old.txt", Action: svn.LogDeleted, NodeKind: svn.NodeFile}}})

	conformance.Run(t, conformance.Fixture{
		Open: func(t *testing.T) interfaceSession {
			session, err := repository.Open(rootURL)
			if err != nil {
				t.Fatal(err)
			}
			return session
		}, RootURL: rootURL, UUID: uuid, Latest: 2, FilePath: "trunk/README.txt", OldContent: "first\n", Content: "first\nsecond\n", Deleted: "trunk/old.txt",
		LatestTime: time.Unix(200, 0), RevProp: "svn:author", RevValue: "bob",
		MergePath: "trunk", InheritKey: "custom:inherited", InheritVal: "yes",
	})
}

func TestWriteConformance(t *testing.T) {
	const rootURL = "memory://write-conformance"
	repository := inmem.NewRepository(rootURL, "write-uuid")
	conformance.RunWrites(t, conformance.WriteFixture{
		Open: func(t *testing.T) interfaceSession {
			session, err := repository.Open(rootURL)
			if err != nil {
				t.Fatal(err)
			}
			return session
		},
		RootURL: rootURL,
	})
}

type interfaceSession = interface {
	URL() string
}

func withProps(node *inmem.Node, props svn.Props) *inmem.Node { node.Props = props; return node }

func TestWrites(t *testing.T) {
	ctx := t.Context()
	repository := inmem.NewRepository("memory://writes", "uuid")
	repository.AddRevision(inmem.Revision{Root: inmem.Directory(map[string]*inmem.Node{
		"trunk": inmem.Directory(map[string]*inmem.Node{"base.txt": inmem.File([]byte("base"))}),
	}), Props: svn.Props{"svn:author": []byte("alice")}})
	session, err := repository.Open("memory://writes")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)

	var info *ra.CommitInfo
	editor, err := session.GetCommitEditor(ctx, svn.Props{"svn:author": []byte("bob"), "svn:log": []byte("write")}, nil, false, func(value *ra.CommitInfo) error {
		info = value
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	root, err := editor.OpenRoot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	trunk, err := root.OpenDirectory(ctx, "trunk", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = trunk.ChangeProp(ctx, "custom:dir", []byte("yes")); err != nil {
		t.Fatal(err)
	}
	file, err := trunk.AddFile(ctx, "trunk/new.txt", nil)
	if err != nil {
		t.Fatal(err)
	}
	windows, err := file.ApplyTextDelta(ctx, &svn.EmptyMD5)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"hello ", "world"} {
		if err = windows.Window(&delta.Window{TargetLength: len(value), Ops: []delta.Op{{Kind: delta.OpNew, Length: len(value)}}, NewData: []byte(value)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = windows.Close(); err != nil {
		t.Fatal(err)
	}
	wantChecksum := svn.Sum(svn.ChecksumMD5, []byte("hello world"))
	if err = file.Close(ctx, &wantChecksum); err != nil {
		t.Fatal(err)
	}
	copiedFile, err := trunk.AddFile(ctx, "trunk/copy.txt", &delta.CopySource{Path: "trunk/base.txt", Rev: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = copiedFile.Close(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err = trunk.DeleteEntry(ctx, "trunk/base.txt", 1); err != nil {
		t.Fatal(err)
	}
	if err = trunk.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = root.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = editor.CloseEdit(ctx); err != nil {
		t.Fatal(err)
	}
	if info == nil || info.Revision != 2 || info.Author != "bob" || info.ReposRoot != "memory://writes" {
		t.Fatalf("commit info=%#v", info)
	}
	var content bytes.Buffer
	if _, _, err = session.GetFile(ctx, "trunk/new.txt", 2, &content, false); err != nil || content.String() != "hello world" {
		t.Fatalf("new content=%q error=%v", content.String(), err)
	}
	content.Reset()
	if _, _, err = session.GetFile(ctx, "trunk/copy.txt", 2, &content, false); err != nil || content.String() != "base" {
		t.Fatalf("copy content=%q error=%v", content.String(), err)
	}
	if _, _, err = session.GetFile(ctx, "trunk/base.txt", 2, io.Discard, false); !errors.Is(err, svn.ErrFSNotFound) {
		t.Fatalf("deleted file error=%v", err)
	}

	if err = session.ChangeRevProp(ctx, 2, "custom:p", []byte("one"), nil, false); err != nil {
		t.Fatal(err)
	}
	if err = session.ChangeRevProp(ctx, 2, "custom:p", []byte("two"), []byte("wrong"), false); !errors.Is(err, svn.ErrFSPropBasevalueMismatch) {
		t.Fatalf("CAS mismatch error=%v", err)
	}
	if err = session.ChangeRevProp(ctx, 2, "custom:p", nil, []byte("one"), false); err != nil {
		t.Fatal(err)
	}

	aborted, err := session.GetCommitEditor(ctx, svn.Props{"svn:log": []byte("abort")}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := aborted.OpenRoot(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := aborted.AbortEdit(ctx); err != nil {
		t.Fatal(err)
	}
	if latest, err := session.LatestRevision(ctx); err != nil || latest != 2 {
		t.Fatalf("latest after abort=%d error=%v", latest, err)
	}
}

func TestCommitConsumesLock(t *testing.T) {
	ctx := t.Context()
	repository := inmem.NewRepository("memory://locks", "uuid")
	repository.AddRevision(inmem.Revision{Root: inmem.Directory(map[string]*inmem.Node{"file": inmem.File([]byte("old"))})})
	session, err := repository.Open("memory://locks")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)
	var lock *svn.Lock
	if err = session.Lock(ctx, map[string]svn.Revnum{"file": 1}, "", false, func(_ string, value *svn.Lock, callbackErr error) error {
		lock = value
		return callbackErr
	}); err != nil {
		t.Fatal(err)
	}
	editor, err := session.GetCommitEditor(ctx, svn.Props{"svn:log": []byte("locked")}, map[string]string{"file": lock.Token}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := editor.OpenRoot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	file, err := root.OpenFile(ctx, "file", 1)
	if err != nil {
		t.Fatal(err)
	}
	windows, err := file.ApplyTextDelta(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.Window(&delta.Window{TargetLength: 3, Ops: []delta.Op{{Kind: delta.OpNew, Length: 3}}, NewData: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if err = windows.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err = root.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = editor.CloseEdit(ctx); err != nil {
		t.Fatal(err)
	}
	locks, err := session.GetLocks(ctx, "", svn.DepthInfinity)
	if err != nil || len(locks) != 0 {
		t.Fatalf("locks=%v error=%v", locks, err)
	}
}

func TestInmemHardeningAndDescendantLockEnforcement(t *testing.T) {
	ctx := t.Context()

	// Nil repository Open must not panic.
	var nilRepo *inmem.Repository
	if _, err := nilRepo.Open("memory://nil"); !errors.Is(err, svn.ErrIncorrectParams) {
		t.Fatalf("nil Repository.Open = %v, want ErrIncorrectParams", err)
	}

	// Node with nil Props map must accept ChangeProp without panicking.
	repository := inmem.NewRepository("memory://hardening", "uuid")
	repository.AddRevision(inmem.Revision{Root: inmem.Directory(map[string]*inmem.Node{
		"dir": inmem.Directory(map[string]*inmem.Node{
			"child": {Kind: svn.NodeFile, Content: []byte("orig")},
		}),
	})})
	session, err := repository.Open("memory://hardening")
	if err != nil {
		t.Fatal(err)
	}
	defer testutil.Close(t, session)

	// Canceled ctx checks.
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err = session.Reparent(canceled, "memory://hardening/dir"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Reparent(canceled) = %v, want context.Canceled", err)
	}
	if _, err = session.DatedRevision(canceled, time.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("DatedRevision(canceled) = %v, want context.Canceled", err)
	}
	if err = session.ChangeRevProp(canceled, 1, "k", []byte("v"), nil, true); !errors.Is(err, context.Canceled) {
		t.Fatalf("ChangeRevProp(canceled) = %v, want context.Canceled", err)
	}

	// Lock dir/child, then verify deleting dir without the child lock token fails.
	var lock *svn.Lock
	if err = session.Lock(ctx, map[string]svn.Revnum{"dir/child": 1}, "", false, func(_ string, l *svn.Lock, cbErr error) error {
		lock = l
		return cbErr
	}); err != nil {
		t.Fatal(err)
	}
	edNoToken, err := session.GetCommitEditor(ctx, svn.Props{}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	rNoToken, err := edNoToken.OpenRoot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = rNoToken.DeleteEntry(ctx, "dir", 1); err != nil {
		t.Fatal(err)
	}
	if err = edNoToken.CloseEdit(ctx); !errors.Is(err, svn.ErrFSBadLockToken) {
		t.Fatalf("deleting dir with locked descendant without token = %v, want ErrFSBadLockToken", err)
	}

	// Setting a prop on a nil-Props node and deleting dir with the lock token succeeds and unlocks dir/child.
	ed, err := session.GetCommitEditor(ctx, svn.Props{}, map[string]string{"dir/child": lock.Token}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	root, err := ed.OpenRoot(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	dirEd, err := root.OpenDirectory(ctx, "dir", 1)
	if err != nil {
		t.Fatal(err)
	}
	fileEd, err := dirEd.OpenFile(ctx, "dir/child", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = fileEd.ChangeProp(ctx, "k", []byte("v")); err != nil {
		t.Fatalf("ChangeProp on nil-Props node: %v", err)
	}
	// Wrong result checksum must fail without mutating file content.
	badSum := svn.Sum(svn.ChecksumMD5, []byte("wrong"))
	if err = fileEd.Close(ctx, &badSum); !errors.Is(err, svn.ErrChecksumMismatch) {
		t.Fatalf("fileEd.Close(bad checksum) = %v, want ErrChecksumMismatch", err)
	}
	if err = dirEd.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = root.DeleteEntry(ctx, "dir", 1); err != nil {
		t.Fatal(err)
	}
	if err = root.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err = ed.CloseEdit(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("CloseEdit(canceled) = %v, want context.Canceled", err)
	}
	if err = ed.CloseEdit(ctx); err != nil {
		t.Fatalf("CloseEdit with descendant lock token: %v", err)
	}
	locks, err := session.GetLocks(ctx, "", svn.DepthInfinity)
	if err != nil || len(locks) != 0 {
		t.Fatalf("expected descendant lock released on dir delete, got %v (err=%v)", locks, err)
	}
}
