package client_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/props"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
	"github.com/otuschhoff/go-svn/svn/notify"
	"github.com/otuschhoff/go-svn/wc"
)

func TestMergeRangeAppliesChangesAndRecordsMergeinfo(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "target"},
		{Kind: client.ActionPut, Path: "source/edited", Content: []byte("one\n")}, {Kind: client.ActionPut, Path: "target/edited", Content: []byte("one\n")},
		{Kind: client.ActionPut, Path: "source/deleted", Content: []byte("gone\n")}, {Kind: client.ActionPut, Path: "target/deleted", Content: []byte("gone\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionPut, Path: "source/edited", Content: []byte("two\n")},
		{Kind: client.ActionDelete, Path: "source/deleted", Revision: 1, NodeKind: svn.NodeFile},
		{Kind: client.ActionPut, Path: "source/added", Content: []byte("new\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	ranges := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}
	if err := instance.Merge(ctx, rootURL+"/source", working, client.MergeOptions{Ranges: ranges, Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"edited": "two\n", "added": "new\n"} {
		contents, err := os.ReadFile(filepath.Join(working, name))
		if err != nil || string(contents) != want {
			t.Fatalf("%s = %q, error = %v", name, contents, err)
		}
	}
	if _, err := os.Stat(filepath.Join(working, "deleted")); !os.IsNotExist(err) {
		t.Fatalf("deleted path remains: %v", err)
	}
	database, err := wc.Open(ctx, working, wc.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	info, err := database.Info(ctx, working)
	if err != nil || !strings.Contains(string(info.WorkingProperties[props.Mergeinfo]), "/source:2") {
		t.Fatalf("mergeinfo = %q, error = %v", info.WorkingProperties[props.Mergeinfo], err)
	}
}

func TestMergeRecordsAndResolvesTextConflict(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "target"},
		{Kind: client.ActionPut, Path: "source/file", Content: []byte("base\n")},
		{Kind: client.ActionPut, Path: "target/file", Content: []byte("base\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionPut, Path: "source/file", Content: []byte("theirs\n")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(working, "file")
	if err := os.WriteFile(file, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ranges := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}
	if err := instance.Merge(ctx, rootURL+"/source", working, client.MergeOptions{Ranges: ranges, Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	description, err := instance.DescribeConflict(ctx, file)
	if err != nil || description == nil || !description.Text {
		t.Fatalf("conflict = %#v, error = %v", description, err)
	}
	resolved := 0
	if err := instance.ResolveConflicts(ctx, working, svn.DepthInfinity, func(_ context.Context, conflict client.ConflictDescription) (wc.ConflictChoice, error) {
		resolved++
		return wc.ConflictTheirsConflict, nil
	}); err != nil {
		t.Fatal(err)
	}
	if resolved != 1 {
		t.Fatalf("resolved conflicts = %d", resolved)
	}
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != "theirs\n" {
		t.Fatalf("resolved contents = %q, error = %v", contents, err)
	}
}

func TestMergeRecordOnlyDryRunAndReverse(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "record"}, {Kind: client.ActionMkdir, Path: "dry"}, {Kind: client.ActionMkdir, Path: "reverse"},
		{Kind: client.ActionPut, Path: "source/file", Content: []byte("one\n")},
		{Kind: client.ActionPut, Path: "record/file", Content: []byte("one\n")},
		{Kind: client.ActionPut, Path: "dry/file", Content: []byte("one\n")},
		{Kind: client.ActionPut, Path: "reverse/file", Content: []byte("one\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionPut, Path: "source/file", Content: []byte("two\n")}, {Kind: client.ActionPut, Path: "reverse/file", Content: []byte("two\n")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	forward := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}
	reverse := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 2}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 1}}}
	for name, options := range map[string]client.MergeOptions{
		"record":  {Ranges: forward, Depth: svn.DepthInfinity, RecordOnly: true},
		"dry":     {Ranges: forward, Depth: svn.DepthInfinity, DryRun: true},
		"reverse": {Ranges: reverse, Depth: svn.DepthInfinity},
	} {
		working := filepath.Join(t.TempDir(), name)
		if _, err := instance.Checkout(ctx, rootURL+"/"+name, working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
			t.Fatal(err)
		}
		if err := instance.Merge(ctx, rootURL+"/source", working, options); err != nil {
			t.Fatalf("%s merge: %v", name, err)
		}
		contents, err := os.ReadFile(filepath.Join(working, "file"))
		if err != nil || string(contents) != "one\n" {
			t.Fatalf("%s contents = %q, error = %v", name, contents, err)
		}
		database, err := wc.Open(ctx, working, wc.Options{})
		if err != nil {
			t.Fatal(err)
		}
		info, infoErr := database.Info(ctx, working)
		database.Close()
		if infoErr != nil {
			t.Fatal(infoErr)
		}
		hasMergeinfo := len(info.WorkingProperties[props.Mergeinfo]) != 0
		if name == "record" && !hasMergeinfo || name == "dry" && hasMergeinfo {
			t.Fatalf("%s mergeinfo = %q", name, info.WorkingProperties[props.Mergeinfo])
		}
	}
}

func TestMergeTwoSources(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "left"}, {Kind: client.ActionMkdir, Path: "right"}, {Kind: client.ActionMkdir, Path: "target"},
		{Kind: client.ActionPut, Path: "left/file", Content: []byte("left\n")},
		{Kind: client.ActionPut, Path: "right/file", Content: []byte("right\n")},
		{Kind: client.ActionPut, Path: "right/added", Content: []byte("added\n")},
		{Kind: client.ActionPut, Path: "target/file", Content: []byte("left\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 1, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	revision := svn.Revision{Kind: svn.RevisionNumber, Number: 1}
	if err := instance.MergeTwoSources(ctx,
		client.DiffTarget{Target: rootURL + "/left", Revision: revision},
		client.DiffTarget{Target: rootURL + "/right", Revision: revision}, working,
		client.MergeOptions{Depth: svn.DepthInfinity}); err == nil {
		t.Fatal("unrelated two-source merge succeeded without IgnoreAncestry")
	}
	if err := instance.MergeTwoSources(ctx,
		client.DiffTarget{Target: rootURL + "/left", Revision: revision},
		client.DiffTarget{Target: rootURL + "/right", Revision: revision}, working,
		client.MergeOptions{Depth: svn.DepthInfinity, IgnoreAncestry: true}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"file": "right\n", "added": "added\n"} {
		contents, err := os.ReadFile(filepath.Join(working, name))
		if err != nil || string(contents) != want {
			t.Fatalf("%s = %q, error = %v", name, contents, err)
		}
	}
}

func TestMergeEditor(t *testing.T) {
	ctx := context.Background()
	repo, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	url := repo.URL()
	commit := func(base svn.Revnum, actions ...client.Action) {
		t.Helper()
		if _, err := c.Mucc(ctx, url, actions, client.MuccOptions{BaseRevision: base, RevisionProperties: svn.Props{"svn:log": []byte("test")}}); err != nil {
			t.Fatal(err)
		}
	}
	commit(0, client.Action{Kind: client.ActionMkdir, Path: "src"}, client.Action{Kind: client.ActionMkdir, Path: "dst"}, client.Action{Kind: client.ActionPut, Path: "src/missing", Content: []byte("old")})
	commit(1, client.Action{Kind: client.ActionMkdir, Path: "src/sub"}, client.Action{Kind: client.ActionSetProperty, Path: "src/sub", PropertyName: "p", PropertyValue: []byte("v")}, client.Action{Kind: client.ActionPut, Path: "src/sub/file", Content: []byte("new")})
	commit(2, client.Action{Kind: client.ActionPut, Path: "src/missing", Content: []byte("changed")})
	commit(3, client.Action{Kind: client.ActionPut, Path: "src/sub/file", Content: []byte("first")})
	commit(4, client.Action{Kind: client.ActionPut, Path: "src/sub/file", Content: []byte("second")})
	for _, mode := range []string{"origin", "absent-dir", "versioned", "delete-edited"} {
		t.Run(mode, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "wc")
			target, start, end := "dst", svn.Revnum(0), svn.Revnum(2)
			if mode == "absent-dir" {
				start, end = 3, 5
			}
			if mode == "delete-edited" {
				target, start, end = "src", 2, 1
			}
			if mode == "versioned" {
				target, start = "src", 1
			}
			if _, err := c.Checkout(ctx, url+"/"+target, root, 5, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
				t.Fatal(err)
			}
			opts := client.MergeOptions{Depth: svn.DepthInfinity, IgnoreAncestry: mode == "versioned", Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: start}, End: svn.Revision{Kind: svn.RevisionNumber, Number: end}}}}
			if err := c.Merge(ctx, url+"/src", root, opts); err != nil {
				t.Fatal(err)
			}
			if mode == "origin" {
				if got, err := os.ReadFile(filepath.Join(root, "sub", "file")); err != nil || string(got) != "new" {
					t.Fatalf("trim: %q %v", got, err)
				}
				return
			}
			victim := filepath.Join(root, "sub")
			var found bool
			_, err := c.Status(ctx, root, svn.Revision{}, wc.StatusOptions{Depth: svn.DepthInfinity}, func(s *wc.Status) error {
				if s.TreeConflicted {
					found = true
					if s.Path != victim || s.NodeStatus == wc.StatusConflicted {
						t.Errorf("status: %+v", s)
					}
				}
				return nil
			})
			if err != nil || !found {
				t.Errorf("conflict status: %v %v", found, err)
			}
			i, err := c.WorkingInfo(ctx, victim)
			if err != nil || i.WorkingCopy.Conflict == nil || i.WorkingCopy.Conflict.Operation != "merge" || i.WorkingCopy.Conflict.Left.Path != "src/sub" || i.WorkingCopy.Conflict.Right.Revision != end {
				t.Fatalf("merge conflict: %v %v", i, err)
			}
			if _, err := c.Commit(ctx, root, wc.CommitOptions{Depth: svn.DepthInfinity, RevisionProperties: svn.Props{"svn:log": []byte("blocked")}}); !errors.Is(err, svn.ErrWCFoundConflict) || !strings.Contains(err.Error(), "remains in conflict") {
				t.Fatalf("commit with tree conflict: %v", err)
			}
			if descriptions, err := c.DescribeConflicts(ctx, root, svn.DepthInfinity); err != nil || len(descriptions) != 1 || descriptions[0].Path != victim {
				t.Fatalf("conflicts: %v %v", descriptions, err)
			}
			if err := c.Resolve(ctx, victim); err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Run("replace-history", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "wc")
		if _, err := c.Checkout(ctx, url+"/src", root, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
			t.Fatal(err)
		}
		sub := filepath.Join(root, "sub")
		if err := c.Delete(ctx, sub, wc.DeleteOptions{}); err != nil {
			t.Fatal(err)
		}
		opts := client.MergeOptions{Depth: svn.DepthInfinity, IgnoreAncestry: true, Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}}
		if err := c.Merge(ctx, url+"/src", root, opts); err != nil {
			t.Fatal(err)
		}
		i, err := c.WorkingInfo(ctx, filepath.Join(sub, "file"))
		if err != nil || !i.WorkingCopy.Copied || i.WorkingCopy.OperationDepth != 1 || i.WorkingCopy.Schedule == wc.ScheduleReplace {
			t.Fatalf("replacement child: %+v %v", i, err)
		}
	})
	t.Run("add-history", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "wc")
		if _, err := c.Checkout(ctx, url+"/dst", root, 5, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
			t.Fatal(err)
		}
		opts := client.MergeOptions{Depth: svn.DepthInfinity, Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}}
		if err := c.Merge(ctx, url+"/src", root, opts); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"sub", "sub/file"} {
			i, err := c.WorkingInfo(ctx, filepath.Join(root, name))
			if err != nil {
				t.Fatal(err)
			}
			w := i.WorkingCopy
			if !w.Copied || w.CopyFromPath != "src/"+name || w.CopyFromRevision != 2 || w.OperationDepth != 1 {
				t.Fatalf("copy metadata: %+v", w)
			}
			if name == "sub" && string(w.BaseProperties["p"]) != "v" || name != "sub" && w.Checksum == nil {
				t.Fatalf("copy base: %+v", w)
			}
		}
		if _, err := c.Commit(ctx, root, wc.CommitOptions{Depth: svn.DepthInfinity, RevisionProperties: svn.Props{"svn:log": []byte("merge copy")}}); err != nil {
			t.Fatal(err)
		}
		i, err := c.Info(ctx, url+"/dst/sub/file", client.InfoOptions{Revision: svn.Revision{Kind: svn.RevisionNumber, Number: 2}})
		if err != nil || i.URL != url+"/src/sub/file" {
			t.Fatalf("committed history: %v %v", i, err)
		}
	})
	t.Run("deepen", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "wc")
		if _, err := c.Checkout(ctx, url+"/dst", root, 5, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
			t.Fatal(err)
		}
		opts := client.MergeOptions{Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}}
		for _, depth := range []svn.Depth{svn.DepthEmpty, svn.DepthInfinity} {
			opts.Depth = depth
			if err := c.Merge(ctx, url+"/src", root, opts); err != nil {
				t.Fatal(err)
			}
			want := "/src:2"
			if depth == svn.DepthEmpty {
				want += "*"
			}
			info, err := c.WorkingInfo(ctx, root)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(info.WorkingCopy.WorkingProperties[props.Mergeinfo]); got != want {
				t.Fatalf("mergeinfo %q, want %q", got, want)
			}
		}
		if _, err := os.Stat(filepath.Join(root, "sub", "file")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("subtree", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "wc")
		if _, err := c.Checkout(ctx, url+"/dst", root, 5, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
			t.Fatal(err)
		}
		merge := func(lo, hi svn.Revnum) {
			t.Helper()
			if err := c.Merge(ctx, url+"/src", root, client.MergeOptions{Depth: svn.DepthInfinity, Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: lo}, End: svn.Revision{Kind: svn.RevisionNumber, Number: hi}}}}); err != nil {
				t.Fatal(err)
			}
		}
		merge(1, 2)
		sub := filepath.Join(root, "sub")
		file := filepath.Join(sub, "file")
		if err := c.SetProperty(ctx, sub, props.Mergeinfo, []byte("/src/sub:2-4"), false); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("first"), 0644); err != nil {
			t.Fatal(err)
		}
		merge(2, 5)
		if got, err := os.ReadFile(file); err != nil || string(got) != "second" {
			t.Fatalf("subtree content %q: %v", got, err)
		}
		info, err := c.WorkingInfo(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		if value, ok := info.WorkingCopy.WorkingProperties[props.Mergeinfo]; ok {
			t.Fatalf("not elided: %q", value)
		}
	})
	for _, mode := range []string{"dry", "apply", "ignore", "obstruction", "natural", "missing", "file", "existing"} {
		t.Run(mode, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "wc")
			target := "dst"
			if mode == "natural" || mode == "file" {
				target = "src"
			}
			if _, err := c.Checkout(ctx, url+"/"+target, root, 3, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
				t.Fatal(err)
			}
			sub := filepath.Join(root, "sub")
			file := filepath.Join(sub, "file")
			if mode == "obstruction" || mode == "existing" {
				if err := os.Mkdir(sub, 0755); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "obstruction" {
				if err := os.WriteFile(file, []byte("mine"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			var events []notify.Notify
			rev := func(n svn.Revnum) svn.Revision { return svn.Revision{Kind: svn.RevisionNumber, Number: n} }
			opts := client.MergeOptions{Depth: svn.DepthInfinity, Ranges: []svn.RevisionRange{{Start: rev(1), End: rev(2)}}, DryRun: mode == "dry", IgnoreAncestry: mode == "ignore", Notify: func(n notify.Notify) { events = append(events, n) }}
			source := url + "/src"
			if mode == "apply" {
				source = "^/src"
			}
			if mode == "missing" {
				opts.Ranges[0] = svn.RevisionRange{Start: rev(2), End: rev(3)}
			}
			if mode == "file" {
				root = filepath.Join(root, "missing")
				opts.Ranges[0] = svn.RevisionRange{Start: rev(3), End: rev(2)}
				if err := c.Merge(ctx, source+"/missing", root, opts); err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(root); err != nil || string(got) != "old" {
					t.Fatalf("file reverse: %q, %v", got, err)
				}
				return
			}
			if err := c.Merge(ctx, source, root, opts); err != nil {
				t.Fatal(err)
			}
			mi, err := c.WorkingCopyMergeinfo(ctx, root, 0)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "dry" || mode == "ignore" || mode == "natural" {
				if len(mi.Mergeinfo) != 0 {
					t.Fatalf("unexpected tracking %v", mi)
				}
			}
			switch mode {
			case "obstruction":
				if got, err := os.ReadFile(file); err != nil || string(got) != "mine" {
					t.Fatalf("obstruction overwritten: %q, %v", got, err)
				}
			case "dry":
				if _, err := os.Stat(file); !os.IsNotExist(err) {
					t.Fatal("unexpected write")
				}
				if len(events) != 3 {
					t.Fatalf("dry events %v", events)
				}
			case "natural":
				if len(events) != 0 {
					t.Fatalf("natural history reapplied: %v", events)
				}
			case "missing":
				if len(events) < 2 {
					t.Fatalf("missing conflict notification: %v", events)
				}
			default:
				db, err := wc.Open(ctx, root, wc.Options{})
				if err != nil {
					t.Fatal(err)
				}
				info, err := db.Info(ctx, sub)
				db.Close()
				if err != nil || string(info.WorkingProperties["p"]) != "v" {
					t.Fatalf("directory props: %v %v", info, err)
				}
				if mode == "apply" {
					events = nil
					if err := c.Merge(ctx, source, root, opts); err != nil || len(events) != 0 {
						t.Fatalf("repeat: %v %v", events, err)
					}
				}
			}
		})
	}
}

func TestMergeEmitsNotifications(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "target"}, {Kind: client.ActionPut, Path: "source/file", Content: []byte("one\n")}, {Kind: client.ActionPut, Path: "target/file", Content: []byte("one\n")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionPut, Path: "source/file", Content: []byte("two\n")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	var actions []notify.Action
	options := client.MergeOptions{Depth: svn.DepthInfinity, Ranges: []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}, Notify: func(event notify.Notify) { actions = append(actions, event.Action) }}
	if err := instance.Merge(ctx, rootURL+"/source", working, options); err != nil {
		t.Fatal(err)
	}
	if len(actions) < 2 || actions[0] != notify.ActionMergeBegin || actions[1] != notify.ActionUpdateUpdate {
		t.Fatalf("merge actions = %v", actions)
	}
}

func TestAutomaticMergeUsesCommonHistoryAndEligibleRevisions(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "trunk"},
		{Kind: client.ActionPut, Path: "trunk/file", Content: []byte("base\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionCopy, Path: "branch", Source: rootURL + "/trunk", Revision: 1, NodeKind: svn.NodeDir}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("branch")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionPut, Path: "branch/file", Content: []byte("changed\n")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 2})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/trunk", working, 3, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	if err := instance.Merge(ctx, rootURL+"/branch", working, client.MergeOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(filepath.Join(working, "file"))
	if err != nil || string(contents) != "changed\n" {
		t.Fatalf("automatic merge contents = %q, error = %v", contents, err)
	}
}

func TestMergeRecordsPropertyConflict(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "target"},
		{Kind: client.ActionPut, Path: "source/file", Content: []byte("text\n")}, {Kind: client.ActionPut, Path: "target/file", Content: []byte("text\n")},
		{Kind: client.ActionSetProperty, Path: "source/file", PropertyName: "custom", PropertyValue: []byte("base")},
		{Kind: client.ActionSetProperty, Path: "target/file", PropertyName: "custom", PropertyValue: []byte("base")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionSetProperty, Path: "source/file", PropertyName: "custom", PropertyValue: []byte("theirs")}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("change")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(working, "file")
	if err := instance.SetProperty(ctx, file, "custom", []byte("mine"), false); err != nil {
		t.Fatal(err)
	}
	ranges := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}
	if err := instance.Merge(ctx, rootURL+"/source", working, client.MergeOptions{Ranges: ranges, Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	description, err := instance.DescribeConflict(ctx, file)
	if err != nil || description == nil || !description.Property {
		t.Fatalf("property conflict = %#v, error = %v", description, err)
	}
}

func TestMergeRecordsTreeConflictForIncomingDelete(t *testing.T) {
	ctx := context.Background()
	repository, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repository"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rootURL := repository.URL()
	instance := client.New(nil)
	_, err = instance.Mucc(ctx, rootURL, []client.Action{
		{Kind: client.ActionMkdir, Path: "source"}, {Kind: client.ActionMkdir, Path: "target"},
		{Kind: client.ActionPut, Path: "source/file", Content: []byte("base\n")}, {Kind: client.ActionPut, Path: "target/file", Content: []byte("base\n")},
	}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("seed")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = instance.Mucc(ctx, rootURL, []client.Action{{Kind: client.ActionDelete, Path: "source/file", Revision: 1, NodeKind: svn.NodeFile}}, client.MuccOptions{RevisionProperties: svn.Props{"svn:log": []byte("delete")}, BaseRevision: 1})
	if err != nil {
		t.Fatal(err)
	}
	working := filepath.Join(t.TempDir(), "working")
	if _, err := instance.Checkout(ctx, rootURL+"/target", working, 2, wc.UpdateOptions{Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(working, "file")
	if err := os.WriteFile(file, []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ranges := []svn.RevisionRange{{Start: svn.Revision{Kind: svn.RevisionNumber, Number: 1}, End: svn.Revision{Kind: svn.RevisionNumber, Number: 2}}}
	if err := instance.Merge(ctx, rootURL+"/source", working, client.MergeOptions{Ranges: ranges, Depth: svn.DepthInfinity}); err != nil {
		t.Fatal(err)
	}
	description, err := instance.DescribeConflict(ctx, file)
	if err != nil || description == nil || !description.Tree || description.LocalChange != "edited" || description.IncomingChange != "deleted" {
		t.Fatalf("tree conflict = %#v, error = %v", description, err)
	}
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != "local\n" {
		t.Fatalf("local contents = %q, error = %v", contents, err)
	}
}
