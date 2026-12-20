//go:build integration

package svnproto

import (
	"crypto/md5"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/delta"
	"github.com/otuschhoff/go-svn/svn"
	svnpath "github.com/otuschhoff/go-svn/svn/path"
)

func replayFixture(t *testing.T) *Server {
	s := historyFixture(t)
	root := s.Locator.Root
	u, err := svnpath.DirentToFileURL(filepath.Join(root, "repo"))
	if err != nil {
		t.Fatal(err)
	}
	commitRun(t, root, "", "svnmucc", "-U", u, "-m", "replace", "rm", "d/f", "cp", "1", "d/f", "d/f")
	return s
}

func TestApacheReplay(t *testing.T) {
	for _, partial := range []bool{false, true} {
		s := replayFixture(t)
		if partial {
			configure(t, s, "anon-access = read\nauthz-db = authz\n", "")
			commitWrite(t, filepath.Join(s.Locator.Root, "repo/conf/authz"), "[repo:/]\n* = r\n[repo:/d/f]\n* =\n[repo:/nested]\n* =\n")
		}
		a, b := readServers(t, s)
		for _, tc := range []struct {
			low    svn.Revnum
			send   bool
			single bool
		}{{0, true, false}, {3, true, false}, {0, false, false}, {0, true, true}} {
			t.Run(fmt.Sprintf("partial=%t/%v", partial, tc), func(t *testing.T) {
				run := func(root string) []string {
					session := commitSession(t, root)
					e := &reportTrace{bases: map[string][]byte{}}
					for _, v := range []string{"", "hello\n", "hello\nworld\n"} {
						e.bases[fmt.Sprintf("%x", md5.Sum([]byte(v)))] = []byte(v)
					}
					if tc.single {
						for rev := svn.Revnum(1); rev <= 7; rev++ {
							if err := session.Replay(t.Context(), rev, tc.low, tc.send, e); err != nil {
								t.Fatal(err)
							}
						}
						err := session.Replay(t.Context(), 8, 0, true, e)
						if !errors.Is(err, svn.ErrFSNoSuchRevision) {
							t.Fatalf("replay r8: %v", err)
						}
					} else if err := session.ReplayRange(t.Context(), 1, 7, tc.low, tc.send, func(r svn.Revnum, p svn.Props) (delta.Editor, error) {
						e.log("rev %d %v", r, p)
						return e, nil
					}, func(r svn.Revnum, _ svn.Props, _ delta.Editor) error {
						e.log("finish %d", r)
						return nil
					}); err != nil {
						t.Fatal(err)
					}
					return e.calls
				}
				want, got := run(a), run(b)
				for i := range min(len(want), len(got)) {
					if want[i] != got[i] {
						t.Fatalf("call %d: Apache %.250s Go %.250s", i, want[i], got[i])
					}
				}
				if len(want) != len(got) {
					t.Fatalf("calls Apache %d Go %d", len(want), len(got))
				}
			})
		}
	}
}

func compareDump(t *testing.T, want, got string) {
	t.Helper()
	if got != want {
		i := 0
		for i < min(len(want), len(got)) && want[i] == got[i] {
			i++
		}
		t.Fatalf("dump byte %d: Apache/source %.300q vs Go/mirror %.300q", i, want[max(0, i-60):], got[max(0, i-60):])
	}
}

func TestApacheSync(t *testing.T) {
	s := replayFixture(t)
	a, b := readServers(t, s)
	dir := s.Locator.Root
	t.Run("svnrdump", func(t *testing.T) {
		// Equivalent svndiff streams can choose different source-copy instructions.
		dump := func(root string) string {
			data := commitRun(t, dir, "", "svnrdump", "dump", "-q", "--non-interactive", root)
			d := newServer(t).Locator.Root
			commitRun(t, d, data, "svnadmin", "load", "-q", "--force-uuid", "repo")
			return commitRun(t, d, "", "svnadmin", "dump", "-q", "repo")
		}
		compareDump(t, dump(a), dump(b))
	})
	admin := func(t *testing.T, dir string) string {
		data := commitRun(t, dir, "", "svnadmin", "dump", "-q", "repo")
		// Only r0 has sync bookkeeping, which also changes its content lengths.
		data = regexp.MustCompile(`(?m)^UUID: .*\n`).ReplaceAllString(data, "")
		header, body, _ := strings.Cut(data, "Revision-number: 1\n")
		header = regexp.MustCompile(`(?m)^K \d+\nsvn:sync-.*\nV \d+\n.*\n`).ReplaceAllString(header, "")
		return regexp.MustCompile(`(?m)^.*length: \d+\n`).ReplaceAllString(header, "") + body
	}
	want := admin(t, dir)
	for _, source := range []string{b, a} {
		t.Run(source, func(t *testing.T) {
			mirror := newServer(t)
			d := mirror.Locator.Root
			configure(t, mirror, private, "[users]\nalice = secret\n")
			commitWrite(t, filepath.Join(d, "repo/hooks/pre-revprop-change"), "#!/bin/sh\nexit 0\n")
			apache, goURL := readServers(t, mirror)
			dest := apache
			if source == a {
				dest = goURL
			}
			for _, op := range []string{"init", "sync"} {
				args := []string{op, "--non-interactive", "--config-dir", d, "--username", "alice", "--password", "secret", dest}
				if op == "init" {
					args = append(args, source)
				}
				commitRun(t, d, "", "svnsync", args...)
			}
			compareDump(t, want, admin(t, d))
		})
	}
}
