//go:build integration

package svnproto

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/otuschhoff/go-svn/rasvn"
)

// info falls back from unsupported stat to check-path after the HEAD lookup.
// Neither is implemented yet, so the CLI cannot complete this command.
func TestApacheInfo(t *testing.T) {
	s := newServer(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go s.Serve(l)
	defer s.Shutdown(ctx)
	cmd := exec.CommandContext(ctx, "svn", "info", "--non-interactive", "--config-dir", t.TempDir(), "svn://"+l.Addr().String()+"/repo")
	out, err := cmd.CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("E210001: Unknown editor command 'check-path'")) {
		t.Fatalf("expected unsupported check-path: %v: %s", err, out)
	}
}

// -i runs Apache's normal untunnelled server over stdin/stdout. Give both
// implementations identical scripts and the same FSFS repo: no normalization.
func TestApacheWire(t *testing.T) {
	exe, err := exec.LookPath("svnserve")
	if err != nil {
		t.Skip("svnserve not installed")
	}
	const hello = "( 2 ( edit-pipeline ) 12:svn://h/repo ) "
	const auth = "( ANONYMOUS ( 0: ) ) "
	const latest = "( get-latest-rev ( ) ) "
	reparent := func(url string) string { return fmt.Sprintf("( reparent ( %d:%s ) ) ", len(url), url) }
	for _, tc := range []struct {
		name, config, input string
		count               int
	}{
		{"commands", "", hello + auth + latest + reparent("svn://h/repo/trunk") + reparent("svn://h/repo") + reparent("svn://h/other%20repo") + "( bogus ( ) ) " + latest, 15},
		{"optional", "", "( 2 ( edit-pipeline svndiff1 mergeinfo ) 12:svn://h/repo 3:lib ( 3:app ) ) " + auth + latest, 6},
		{"invalid-url", "", hello + auth + reparent("not-a-url"), 4},
		{"malformed", "", hello + auth + "( reparent ( 1 ) ) ", 4},
		{"bad-command", "", hello + auth + "( 3 ( ) ) ", 4},
		{"version", "", "( 1 ( edit-pipeline ) 12:svn://h/repo ) ", 1},
		{"pipeline", "", "( 2 ( svndiff1 ) 12:svn://h/repo ) ", 1},
		{"none", "anon-access = none\n", hello, 2},
		{"no-anonymous", "anon-access = none\npassword-db = passwd\n", hello + auth, 3},
		{"missing", "", "( 2 ( edit-pipeline ) 12:svn://h/gone ) ", 2},
		{"bad-authz", "authz-db = missing\n", hello, 2},
		{"denied-root", "authz-db = authz\n", hello + auth + latest + reparent("svn://h/repo/private"), 8},
		{"retry", "password-db = passwd\nrealm = test\n", hello + "( OTHER ( ) ) " + auth, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newServer(t)
			for name, data := range map[string]string{"svnserve.conf": "[general]\n" + tc.config, "authz": "[repo:/]\n* =\n", "passwd": "[users]\na = b\n"} {
				if err := os.WriteFile(filepath.Join(s.Locator.Root, "repo", "conf", name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), exe, "-i", "-r", s.Locator.Root)
			cmd.Stdin = strings.NewReader(tc.input)
			want, apacheErr := cmd.Output()
			var got bytes.Buffer
			goErr := s.ServeConn(t.Context(), struct {
				io.Reader
				io.Writer
			}{strings.NewReader(tc.input), &got}, "")
			a, b := rasvn.NewReader(bytes.NewReader(want)), rasvn.NewReader(bytes.NewReader(got.Bytes()))
			for i := 0; ; i++ {
				x, ex := a.Decode()
				y, ey := b.Decode()
				if ex == io.EOF && ey == io.EOF && i == tc.count {
					break
				}
				if ex != nil || ey != nil || !reflect.DeepEqual(x, y) {
					t.Fatalf("item %d (%v / %v)\nApache (%v): %s\nGo (%v): %s", i, ex, ey, apacheErr, want, goErr, got.String())
				}
			}
		})
	}
}
