//go:build integration

package ralocal

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/auth"
	"github.com/otuschhoff/go-svn/config"
	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	"github.com/otuschhoff/go-svn/ra"
	_ "github.com/otuschhoff/go-svn/radav"
	"github.com/otuschhoff/go-svn/server/authz"
)

// Reuse the svnserve oracle's fixtures, pristine bytes and exact editor transcripts.
func TestReplayDAV(t *testing.T) {
	servers.RunReplayDAV(t, compareReplayDAV)
}

func compareReplayDAV(t *testing.T, root string, server *servers.HTTPD, rules string) {
	endpoint, user, password := server.URL, server.Username, server.Password
	admin, reason := testutil.FindTool("svnadmin", "GOSVN_SVNADMIN")
	if reason != "" {
		t.Fatal(reason)
	}
	cb := &ra.Callbacks{Config: config.New()}
	cb.Auth.Prompt.Simple = func(context.Context, string, string, bool) (*auth.Credentials, error) {
		return &auth.Credentials{Username: user, Password: password}, nil
	}
	cb.Auth.Prompt.SSLServerTrust = func(_ context.Context, _ string, failures uint32, _ string, _ bool) (*auth.Credentials, error) {
		return &auth.Credentials{Failures: failures}, nil
	}
	dumps, err := filepath.Glob("../../testdata/repos/*.dump")
	if err != nil || len(dumps) == 0 {
		t.Fatalf("fixture dumps: %v", err)
	}
	for _, fixture := range append(dumps, "history", "tree", "large") {
		name := filepath.Base(fixture)
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(root, name)
			runCommand(t, base, admin, "create", dir)
			load := historyLoader(t, admin, dir)
			switch fixture {
			case "history":
				buildHistory(t, base, dir, load)
			case "tree":
				buildReportTree(t, base, dir)
			case "large":
				if err := os.WriteFile(filepath.Join(base, "data"), bytes.Repeat([]byte("abc\x00"), 1<<19), 0600); err != nil {
					t.Fatal(err)
				}
				runCommand(t, base, "svnmucc", "-U", fileURL(dir), "-m", "large", "put", "data", "file")
			default:
				data, err := os.ReadFile(fixture)
				if err != nil {
					t.Fatal(err)
				}
				load(data)
			}
			ctx := t.Context()
			local, _, err := ra.Open(ctx, fileURL(dir), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer local.Close()
			remote, _, err := ra.Open(ctx, endpoint+name, cb)
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Close()
			head, err := local.LatestRevision(ctx)
			if err != nil {
				t.Fatal(err)
			}
			// Warm the FSFS property cache as in compareReports.
			for rev := head; rev > 0; rev-- {
				if err := remote.Replay(ctx, rev, 0, true, delta.Noop()); err != nil {
					t.Fatal(err)
				}
			}
			bases := reportBases(t, local, head)
			if rules != "" {
				acl, err := authz.Parse(strings.NewReader(rules), nil)
				if err != nil {
					t.Fatal(err)
				}
				local.(*Session).SetAuthz(func(_ context.Context, path string, _, _ bool) (bool, error) {
					return acl.Check(name, path, user, authz.Read), nil
				})
			}
			compareReplay(t, head, reportChecker(name, local, remote, bases))
		})
	}
}
