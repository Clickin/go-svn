//go:build integration

package svnproto

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/internal/testutil/servers"
	"github.com/otuschhoff/go-svn/server"
)

// TestOracleSvnserveParity runs identical SVN write/lock/status/log workflows
// against Apache svnserve and gosvnserve (server/svnproto), asserting
// canonicalized svn status -u --xml and canonicalized svnadmin dump parity.
func TestOracleSvnserveParity(t *testing.T) {
	svnExe := testutil.RequireTool(t, "svn", "GOSVN_SVN")
	svnadmin := testutil.RequireTool(t, "svnadmin", "GOSVN_SVNADMIN")

	loadRepo := func() (string, string) {
		root := t.TempDir()
		repo := filepath.Join(root, "basic")
		if out, err := exec.CommandContext(t.Context(), svnadmin, "create", repo).CombinedOutput(); err != nil { //nolint:gosec // integration test invokes local svnadmin
			t.Fatalf("svnadmin create: %v\n%s", err, out)
		}
		data, err := os.ReadFile("../../testdata/repos/basic.dump")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), svnadmin, "load", "-q", repo) //nolint:gosec // integration test invokes local svnadmin
		cmd.Stdin = bytes.NewReader(data)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("svnadmin load: %v\n%s", err, out)
		}
		conf := "[general]\nanon-access = write\n"
		if err := os.WriteFile(filepath.Join(repo, "conf", "svnserve.conf"), []byte(conf), 0o600); err != nil {
			t.Fatal(err)
		}
		return root, repo
	}

	apRoot, apRepo := loadRepo()
	goRoot, goRepo := loadRepo()

	apSrv := servers.StartSvnserve(t, apRoot, servers.SvnserveOptions{AnonymousAccess: servers.AccessWrite})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	goSrv := &Server{Locator: server.Locator{Root: goRoot}}
	go func() { _ = goSrv.Serve(ln) }()
	t.Cleanup(func() { _ = ln.Close() })

	runWorkflow := func(url string) string {
		wcDir := filepath.Join(t.TempDir(), "wc")
		run := func(args ...string) string {
			t.Helper()
			full := append([]string{"--non-interactive", "--no-auth-cache"}, args...)
			out, runErr := exec.CommandContext(t.Context(), svnExe, full...).CombinedOutput() //nolint:gosec // integration test invokes local svn
			if runErr != nil {
				t.Fatalf("svn %v: %v\n%s", full, runErr, out)
			}
			return string(out)
		}
		run("co", url, wcDir)
		p := filepath.Join(wcDir, "trunk", "svnproto-oracle.txt")
		if err := os.WriteFile(p, []byte("svn:// parity\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		run("add", p)
		run("ps", "oracle:key", "val", p)
		run("ci", "-m", "svnserve oracle commit", wcDir)
		stOut := run("status", "-u", "--xml", wcDir)
		stNorm, stErr := testutil.CanonicalizeStatusXML([]byte(strings.ReplaceAll(filepath.ToSlash(stOut), filepath.ToSlash(wcDir), "WC_ROOT")))
		if stErr != nil {
			t.Fatal(stErr)
		}
		return stNorm
	}

	apStatus := runWorkflow(strings.TrimSuffix(apSrv.URL, "/") + "/basic")
	goStatus := runWorkflow("svn://" + ln.Addr().String() + "/basic")
	if apStatus != goStatus {
		t.Errorf("svn:// status XML mismatch:\n%s", testutil.DiffLines("apache svnserve", apStatus, "gosvnserve", goStatus))
	}

	dump := func(repo string) string {
		out, dumpErr := exec.CommandContext(t.Context(), svnadmin, "dump", "-q", repo).CombinedOutput() //nolint:gosec // integration test invokes local svnadmin
		if dumpErr != nil {
			t.Fatalf("svnadmin dump: %v\n%s", dumpErr, out)
		}
		c, cErr := testutil.CanonicalizeDumpStream(out)
		if cErr != nil {
			t.Fatal(cErr)
		}
		return c
	}
	apDump, goDump := dump(apRepo), dump(goRepo)
	if apDump != goDump {
		t.Fatalf("svn:// canonical repository dumps diverged:\n%s", testutil.DiffLines("apache svnserve", apDump, "gosvnserve", goDump))
	}
}
