//go:build integration

package ralocal

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	"github.com/otuschhoff/go-svn/mergeinfo"
	"github.com/otuschhoff/go-svn/ra"
	_ "github.com/otuschhoff/go-svn/rasvn"
	"github.com/otuschhoff/go-svn/repos"
	"github.com/otuschhoff/go-svn/server/authz"
	"github.com/otuschhoff/go-svn/svn"
)

func TestAuthzSvnserve(t *testing.T) {
	admin := testutil.RequireTool(t, "svnadmin", "GOSVN_SVNADMIN")
	serve := testutil.RequireTool(t, "svnserve", "GOSVN_SVNSERVE")
	ctx := t.Context()
	base := t.TempDir()
	dir := filepath.Join(base, "repo")
	wc := filepath.Join(base, "wc")
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(t, base, admin, "create", dir)
	runCommand(t, base, "svn", "checkout", fileURL(dir), wc)
	svnCmd := func(args ...string) { runCommand(t, wc, "svn", args...) }
	svnCmd("mkdir", "trunk", "trunk/hidden")
	for _, name := range []string{"visible", "staff", "hidden/secret", "hidden/open", "hidden/gone"} {
		write(filepath.Join(wc, "trunk", name), name+"\n")
	}
	svnCmd("add", "--force", "trunk")
	svnCmd("propset", "test:root", "root", ".")
	svnCmd("propset", "test:file", "value", "trunk/visible")
	svnCmd("propset", "svn:mergeinfo", "/trunk/hidden:1", "trunk")
	svnCmd("propset", "svn:mergeinfo", "/other:1", "trunk/hidden")
	svnCmd("commit", "-m", "tree")
	svnCmd("delete", "trunk/hidden/gone")
	svnCmd("commit", "-m", "delete")
	svnCmd("lock", "-m", "locked", "trunk/visible", "trunk/hidden/secret", "trunk/hidden/open", "trunk/staff")
	repo, err := repos.Open(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	const rules = `[repo:/]
* = r
[repo:/trunk/hidden]
* =
[repo:/trunk/hidden/open]
* = r
[repo:/trunk/staff]
* =
alice = rw
`
	acl, err := authz.Parse(strings.NewReader(rules), nil)
	if err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(dir, "conf")
	write(filepath.Join(conf, "authz"), rules)
	write(filepath.Join(conf, "passwd"), "[users]\nalice = password\n")
	// rasvn prefers ANONYMOUS. Offer only one identity per connection, so
	// denied anonymous reads cannot start a mid-command password challenge.
	for _, user := range []struct{ name, anon, auth string }{{"", "read", "none"}, {"alice", "none", "write"}} {
		label := user.name
		if label == "" {
			label = "anonymous"
		}
		t.Run(label, func(t *testing.T) {
			write(filepath.Join(conf, "svnserve.conf"), "[general]\nanon-access = "+user.anon+"\nauth-access = "+user.auth+"\nauthz-db = authz\npassword-db = passwd\n")
			server := servers.StartSvnserve(t, base, servers.SvnserveOptions{Path: serve})
			defer server.Close()
			root := server.URL + "repo"
			local, err := NewSession(repo, root, root+"/trunk")
			if err != nil {
				t.Fatal(err)
			}
			local.SetAuthz(func(_ context.Context, path string, write, recursive bool) (bool, error) {
				access := authz.Read
				if write {
					access = authz.Write
				}
				if recursive {
					access |= authz.Recursive
				}
				return acl.Check("repo", path, user.name, access), nil
			})
			u, err := url.Parse(local.URL())
			if err != nil {
				t.Fatal(err)
			}
			if user.name != "" {
				u.User = url.UserPassword(user.name, "password")
			}
			remote, _, err := ra.Open(ctx, u.String(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Close()
			compareAuthzReads(t, local, remote)
		})
	}
}

func compareAuthzReads(t *testing.T, local, remote ra.Session) {
	ctx := t.Context()
	const rev = 2
	// get_props in serve.c adds transport-only svn:entry metadata.
	nodeProps := func(props svn.Props) svn.Props {
		for key := range props {
			if strings.HasPrefix(key, "svn:entry:") {
				delete(props, key)
			}
		}
		return props
	}
	files := []string{"visible", "hidden/secret", "staff", "hidden/open"}
	dirs := []string{"", "hidden"}
	for _, test := range []struct {
		method string
		paths  []string
		read   func(ra.Session, string) (any, error)
	}{
		{"CheckPath", files, func(s ra.Session, p string) (any, error) { return s.CheckPath(ctx, p, rev) }},
		{"Stat", slices.Concat(files, dirs), func(s ra.Session, p string) (any, error) { return s.Stat(ctx, p, rev) }},
		{"GetFile", files, func(s ra.Session, p string) (any, error) {
			var b bytes.Buffer
			r, props, err := s.GetFile(ctx, p, rev, &b, true)
			return []any{r, nodeProps(props), b.String()}, err
		}},
		{"GetDir", dirs, func(s ra.Session, p string) (any, error) {
			d, r, props, err := s.GetDir(ctx, p, rev, svn.DirentAll)
			slices.SortFunc(d, func(a, b svn.Dirent) int { return strings.Compare(a.Path, b.Path) })
			return []any{d, r, nodeProps(props)}, err
		}},
		{"List", dirs, func(s ra.Session, p string) (any, error) {
			var entries []svn.Dirent
			err := s.List(ctx, p, rev, nil, svn.DepthInfinity, svn.DirentAll, func(name string, d *svn.Dirent) error {
				if name != d.Path {
					t.Errorf("list path %q != %q", name, d.Path)
				}
				entries = append(entries, *d)
				return nil
			})
			return entries, err
		}},
		{"GetInheritedProps", files, func(s ra.Session, p string) (any, error) { return s.GetInheritedProps(ctx, p, rev) }},
		{"GetMergeinfo", []string{"", "hidden", ",hidden"}, func(s ra.Session, p string) (any, error) {
			return s.GetMergeinfo(ctx, strings.Split(p, ","), rev, mergeinfo.InheritanceExplicit, false)
		}},
		{"GetMergeinfoDescendants", dirs, func(s ra.Session, p string) (any, error) {
			return s.GetMergeinfo(ctx, []string{p}, rev, mergeinfo.InheritanceExplicit, true)
		}},
		{"GetLock", files, func(s ra.Session, p string) (any, error) { return s.GetLock(ctx, p) }},
		{"GetLocks", dirs, func(s ra.Session, p string) (any, error) { return s.GetLocks(ctx, p, svn.DepthInfinity) }},
		{"GetDeletedRev", []string{"visible", "hidden/gone"}, func(s ra.Session, p string) (any, error) {
			r, err := s.GetDeletedRev(ctx, p, 1, rev)
			// libsvn_ra_svn/client.c (1.15.0):3128-3138 decodes the wire sentinel.
			if code, ok := svn.ErrorCode(err); s == remote && ok && code == svn.ErrEntryMissingRevision {
				return svn.InvalidRevnum, nil
			}
			return r, err
		}},
	} {
		t.Run(test.method, func(t *testing.T) {
			for _, p := range test.paths {
				want, oracleErr := test.read(remote, p)
				got, localErr := test.read(local, p)
				if oracleErr != nil || localErr != nil {
					wc, wok := svn.ErrorCode(oracleErr)
					gc, gok := svn.ErrorCode(localErr)
					if !wok || !gok || wc != gc {
						t.Errorf("%q: local %v, svnserve %v", p, localErr, oracleErr)
					}
				} else if !reflect.DeepEqual(got, want) {
					t.Errorf("%q: local %#v, svnserve %#v", p, got, want)
				}
			}
		})
	}
}
