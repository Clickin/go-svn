//go:build integration

package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
	"github.com/otuschhoff/go-svn/repos"
)

type parityPair struct {
	t      *testing.T
	svnBin string
	gosvn  parityEnv
	svn    parityEnv
}

type parityEnv struct {
	repoURL  string
	repoPath string
	wcDir    string
}

func newParityPair(t *testing.T) *parityPair {
	t.Helper()
	svnBin := testutil.RequireTool(t, "svn", "GOSVN_SVN_BIN")
	p := &parityPair{t: t, svnBin: svnBin}
	p.gosvn = createParityEnv(t, "gosvn")
	p.svn = createParityEnv(t, "svn")
	return p
}

func createParityEnv(t *testing.T, label string) parityEnv {
	t.Helper()
	base := filepath.Join(t.TempDir(), label)
	repoPath := filepath.Join(base, "repo")
	wcDir := filepath.Join(base, "wc")
	if err := os.MkdirAll(wcDir, 0o700); err != nil {
		t.Fatalf("mkdir %s wc: %v", label, err)
	}
	repo, err := repos.Create(t.Context(), repoPath, repos.CreateOptions{})
	if err != nil {
		t.Fatalf("create %s repo: %v", label, err)
	}
	repoURL := repo.URL()
	if err := repo.Close(); err != nil {
		t.Fatalf("close %s repo: %v", label, err)
	}
	return parityEnv{repoURL: repoURL, repoPath: repoPath, wcDir: wcDir}
}

func (p *parityPair) runBoth(args ...string) (string, string, int, int) {
	p.t.Helper()
	goOut, goErr, goCode := p.runGoSVN(args...)
	svnOut, svnErr, svnCode := p.runSVN(args...)
	if goCode != svnCode {
		p.t.Fatalf("args %v: gosvn exit=%d (stderr=%q) != svn exit=%d (stderr=%q)", args, goCode, goErr, svnCode, svnErr)
	}
	return normalizeParityOutput(goOut, p.gosvn), normalizeParityOutput(svnOut, p.svn), goCode, svnCode
}

func (p *parityPair) mustEqual(args ...string) {
	p.t.Helper()
	goOut, svnOut, _, _ := p.runBoth(args...)
	if goOut != svnOut {
		p.t.Errorf("output mismatch for %v:\n--- gosvn ---\n%s\n--- svn ---\n%s", args, goOut, svnOut)
	}
}

func (p *parityPair) runGoSVN(args ...string) (string, string, int) {
	p.t.Helper()
	p.t.Chdir(p.gosvn.wcDir)
	expanded := expandParityArgs(args, p.gosvn.repoURL)
	var stdout, stderr bytes.Buffer
	code := run(p.t.Context(), expanded, strings.NewReader(""), &stdout, &stderr)
	return stdout.String(), stderr.String(), code
}

func (p *parityPair) runSVN(args ...string) (string, string, int) {
	p.t.Helper()
	expanded := expandParityArgs(args, p.svn.repoURL)
	cmd := exec.CommandContext(p.t.Context(), p.svnBin, expanded...) //nolint:gosec // runs the configured reference svn binary
	cmd.Dir = p.svn.wcDir
	cmd.Env = append(os.Environ(), "LC_ALL=C", "TZ=UTC")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			code = exitErr.ExitCode()
		} else {
			p.t.Fatalf("run svn %v: %v", expanded, err)
		}
	}
	return stdout.String(), stderr.String(), code
}

func expandParityArgs(args []string, repoURL string) []string {
	out := make([]string, len(args))
	for i, arg := range args {
		out[i] = strings.ReplaceAll(arg, "{URL}", repoURL)
	}
	return out
}

func normalizeParityOutput(output string, env parityEnv) string {
	output = strings.ReplaceAll(output, "\r\n", "\n")
	output = strings.ReplaceAll(output, env.repoURL, "REPO_URL")
	output = strings.ReplaceAll(output, filepath.ToSlash(env.wcDir), "WC_DIR")
	output = strings.ReplaceAll(output, env.wcDir, "WC_DIR")
	return output
}

func (p *parityPair) writeFile(rel, content string) {
	p.t.Helper()
	for _, dir := range []string{p.gosvn.wcDir, p.svn.wcDir} {
		target := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			p.t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}
}

func verifyParityRepo(t *testing.T, repoPath string) {
	t.Helper()
	svnadmin := testutil.RequireTool(t, "svnadmin", "GOSVN_SVNADMIN_BIN")
	cmd := exec.CommandContext(t.Context(), svnadmin, "verify", repoPath) //nolint:gosec // runs the configured reference svnadmin binary
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("svnadmin verify %s failed: %v\n%s", repoPath, err, out)
	}
}

// TestCLIParityWithSVN runs identical command sequences against separate copies
// of a repository with gosvn and the installed reference svn binary, checking
// exit codes, output parity, and svnadmin verify integrity.
func TestCLIParityWithSVN(t *testing.T) {
	t.Setenv("TZ", "UTC")
	pair := newParityPair(t)

	// 1. Seed repository, checkout, add files, set properties, and commit.
	pair.runBoth("mkdir", "{URL}/trunk", "{URL}/trunk/d", "-m", "seed")
	pair.runBoth("checkout", "{URL}/trunk", ".")
	pair.writeFile("a.txt", "alpha\n")
	pair.writeFile("b.txt", "beta\n")
	pair.writeFile("d/x.txt", "dx\n")
	pair.writeFile("d/y.txt", "dy\n")
	pair.runBoth("add", "a.txt", "b.txt", "d/x.txt", "d/y.txt")
	pair.runBoth("propset", "custom", "val1", "a.txt")
	pair.runBoth("commit", "-m", "initial")
	pair.runBoth("update")

	// 2. Restored base property must leave status clean in both gosvn and svn.
	pair.runBoth("propset", "custom", "val2", "a.txt")
	pair.mustEqual("status")
	pair.runBoth("propset", "custom", "val1", "a.txt")
	pair.mustEqual("status")

	// 3. Cat peg revision and ^/ repository-relative targets.
	pair.writeFile("a.txt", "alpha-v2\n")
	pair.runBoth("commit", "-m", "update a")
	pair.runBoth("update")
	pair.mustEqual("cat", "a.txt@2")
	pair.mustEqual("cat", "a.txt")
	pair.mustEqual("cat", "^/trunk/a.txt@2")
	pair.mustEqual("list", "^/trunk")
	pair.mustEqual("propget", "custom", "^/trunk/a.txt")
	pair.mustEqual("proplist", "^/trunk/a.txt")

	// 4. Diff of files and directories replaced by local copies.
	pair.runBoth("mkdir", "e")
	pair.writeFile("e/x.txt", "ex\n")
	pair.writeFile("e/z.txt", "ez\n")
	pair.runBoth("add", "e/x.txt", "e/z.txt")
	pair.runBoth("commit", "-m", "add e")
	pair.runBoth("update")
	pair.runBoth("rm", "a.txt", "d")
	pair.runBoth("cp", "b.txt", "a.txt")
	pair.runBoth("cp", "e", "d")
	pair.mustEqual("diff")
	pair.mustEqual("diff", "--notice-ancestry")
	pair.mustEqual("diff", "--summarize")
	pair.mustEqual("diff", "--summarize", "--notice-ancestry")
	pair.runBoth("revert", "-R", ".")

	// 5. Branching, mergeinfo eligible/merged, and reintegrate readiness check.
	pair.runBoth("copy", "{URL}/trunk", "{URL}/branch", "-m", "branch")
	pair.writeFile("a.txt", "alpha-trunk-change\n")
	pair.runBoth("commit", "-m", "trunk change")
	pair.runBoth("update")
	pair.mustEqual("mergeinfo", "--show-revs=eligible", "{URL}/trunk", "{URL}/branch")

	// 6. Verify gosvn's repository passes official svnadmin verify.
	verifyParityRepo(t, pair.gosvn.repoPath)
}
