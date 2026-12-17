//go:build integration

package client_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/client"
	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	_ "github.com/otuschhoff/go-svn/ra/ralocal"
	_ "github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/svn"
)

func TestURLDiff(t *testing.T) {
	ctx := context.Background()
	repo, err := repos.Create(ctx, filepath.Join(t.TempDir(), "repo"), repos.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	c := client.New(nil)
	special := repo.URL() + "/dir/é@%23%25"
	for i, actions := range [][]client.Action{
		{
			{Kind: client.ActionMkdir, Path: "dir"},
			{Kind: client.ActionPut, Path: special, Content: []byte("before\n")},
			{Kind: client.ActionPut, Path: "empty"},
			{Kind: client.ActionPut, Path: "binary", Content: []byte{0, 1}},
			{Kind: client.ActionSetProperty, Path: "binary", PropertyName: "svn:mime-type", PropertyValue: []byte("application/octet-stream")},
		},
		{
			{Kind: client.ActionPut, Path: special, Content: []byte("after\n")},
			{Kind: client.ActionSetProperty, Path: special, PropertyName: "custom:p", PropertyValue: []byte("value")},
		},
		{{Kind: client.ActionDelete, Path: "dir", Revision: 2}},
	} {
		if _, err := c.Mucc(ctx, repo.URL(), actions, client.MuccOptions{BaseRevision: svn.Revnum(i), RevisionProperties: svn.Props{"svn:log": []byte("change")}}); err != nil {
			t.Fatal(err)
		}
	}
	tool := testutil.RequireTool(t, "svn", "GOSVN_SVN")
	opts := client.DiffOptions{Depth: svn.DepthInfinity}
	for _, transport := range []string{"file", "svn", "authenticated"} {
		t.Run(transport, func(t *testing.T) {
			root := repo.URL()
			instance := c
			if transport != "file" {
				access := servers.AccessRead
				if transport == "authenticated" {
					access = servers.AccessNone
				}
				server := servers.StartSvnserve(t, repo.Path(), servers.SvnserveOptions{AnonymousAccess: access, AuthenticatedAccess: servers.AccessRead})
				defer server.Close()
				root = strings.TrimSuffix(server.URL, "/")
				if access == servers.AccessNone {
					instance = client.New(protocolClientCallbacks(server.Username, server.Password))
				}
			}
			target := func(path string, r svn.Revnum) client.DiffTarget {
				return client.DiffTarget{Target: fmt.Sprintf("%s%s@%d", root, path, r), Revision: numericClientRevision(r)}
			}
			left, right := target("", 0), target("", 1)
			t.Run("summary", func(t *testing.T) {
				var paths []string
				err := instance.DiffSummarize(ctx, left, right, opts, func(s client.DiffSummary) error { paths = append(paths, s.Path); return nil })
				if err != nil || !equalStrings(paths, []string{"binary", "dir", "dir/é@#%", "empty"}) {
					t.Fatalf("paths=%q err=%v", paths, err)
				}
			})
			t.Run("patch", func(t *testing.T) {
				for _, pair := range [][2]client.DiffTarget{{left, right}, {right, left}, {target("/dir", 1), target("/dir", 2)}} {
					var got bytes.Buffer
					if err := instance.Diff(ctx, pair[0], pair[1], &got, opts); err != nil {
						t.Fatal(err)
					}
					old, newURL := pair[0].Target[len(root):], pair[1].Target[len(root):]
					cmd := exec.Command(tool, "diff", "--old", repo.URL()+old, "--new", repo.URL()+newURL)
					cmd.Env = append(cmd.Environ(), "LC_ALL=en_US.UTF-8")
					want, err := cmd.CombinedOutput()
					if err != nil || !bytes.Equal(got.Bytes(), want) {
						t.Errorf("%s to %s: got:\n%s\nsvn diff (%v):\n%s", old, newURL, got.Bytes(), err, want)
					}
				}
			})
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			var out bytes.Buffer
			if err := instance.Diff(canceled, left, right, &out, opts); !errors.Is(err, context.Canceled) {
				t.Errorf("cancel: %v", err)
			}
			unexpected := func(client.DiffSummary) error { t.Error("unexpected summary"); return nil }
			if err := instance.DiffSummarize(canceled, left, right, opts, unexpected); !errors.Is(err, context.Canceled) {
				t.Errorf("summary cancel: %v", err)
			}
			if transport == "authenticated" {
				if err := c.DiffSummarize(ctx, left, right, opts, unexpected); !errors.Is(err, svn.ErrAuthnNoProvider) {
					t.Errorf("anonymous summary: %v", err)
				}
				if err := c.Diff(ctx, left, right, &out, opts); !errors.Is(err, svn.ErrAuthnNoProvider) || out.Len() != 0 {
					t.Errorf("anonymous diff: %v, %d bytes", err, out.Len())
				}
			}
		})
	}
}
