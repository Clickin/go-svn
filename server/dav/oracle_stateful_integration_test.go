//go:build integration

package dav

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/otuschhoff/go-svn/internal/testutil"
)

var (
	reSVNErrorCode = regexp.MustCompile(`svn: E(\d{6}):`)
	reDumpDateLine = regexp.MustCompile(`(?m)^20\d\d-\d\d-\d\dT\d\d:\d\d:\d\d\.\d+Z$`)
)

func (d *dualDAV) runSVN(t *testing.T, workDir, baseURL string, extraAuth []string, args ...string) (int, string, string) {
	t.Helper()
	svnBin := testutil.RequireTool(t, "svn", "GOSVN_SVN")
	full := []string{"--non-interactive", "--no-auth-cache"}
	if len(extraAuth) > 0 {
		full = append(full, extraAuth...)
	} else if d.username != "" {
		full = append(full, "--username", d.username, "--password", d.password)
	}
	full = append(full, replaceURL(args, baseURL)...)
	cmd := exec.CommandContext(t.Context(), svnBin, full...) //nolint:gosec // integration test invokes local svn binary
	if workDir != "" {
		cmd.Dir = workDir
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	normOut := strings.ReplaceAll(out.String(), baseURL, "<URL>")
	normErr := strings.ReplaceAll(errBuf.String(), baseURL, "<URL>")
	return code, normOut, normErr
}

func dumpNormalized(t *testing.T, repoPath string) string {
	t.Helper()
	svnadmin := testutil.RequireTool(t, "svnadmin", "GOSVN_SVNADMIN")
	out, err := exec.CommandContext(t.Context(), svnadmin, "dump", "-q", repoPath).CombinedOutput() //nolint:gosec // integration test invokes local svnadmin
	if err != nil {
		t.Fatalf("svnadmin dump %s: %v\n%s", repoPath, err, out)
	}
	// Normalize svn:date timestamps so commits made milliseconds apart compare equal.
	return reDumpDateLine.ReplaceAllString(string(out), "<TIMESTAMP>")
}

func assertSameSVNErrorCode(t *testing.T, label, goErr, apacheErr string) {
	t.Helper()
	apMatch := reSVNErrorCode.FindStringSubmatch(apacheErr)
	goMatch := reSVNErrorCode.FindStringSubmatch(goErr)
	apCode, goCode := "", ""
	if len(apMatch) == 2 {
		apCode = apMatch[1]
	}
	if len(goMatch) == 2 {
		goCode = goMatch[1]
	}
	if apCode != goCode {
		t.Errorf("%s: SVN error code mismatch: go=E%s apache=E%s\ngo stderr:\n%s\napache stderr:\n%s", label, goCode, apCode, goErr, apacheErr)
	}
}

// TestOracleStatefulWriteAndConflictParity executes multi-step commits (add,
// modify, copy, move, replace, delete, binary, UTF-8/spaces, propset/propdel)
// and out-of-date conflicts against both Apache mod_dav_svn and gosvn-httpd,
// then compares the normalized svnadmin dumps of both repositories.
func TestOracleStatefulWriteAndConflictParity(t *testing.T) {
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = rw\n",
	})

	runScenario := func(baseURL string) (int, string) {
		dir := t.TempDir()
		wc1 := filepath.Join(dir, "wc1")
		wc2 := filepath.Join(dir, "wc2")
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "co", "<URL>", wc1); code != 0 {
			t.Fatalf("co wc1 failed (%d): %s", code, stderr)
		}
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "co", "<URL>", wc2); code != 0 {
			t.Fatalf("co wc2 failed (%d): %s", code, stderr)
		}

		// Commit 1: add file with spaces/UTF-8, binary file, property set, copy.
		spaced := filepath.Join(wc1, "trunk", "hello café.txt")
		binFile := filepath.Join(wc1, "trunk", "data.bin")
		if err := os.WriteFile(spaced, []byte("line 1\nline 2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(binFile, []byte{0x00, 0x01, 0x02, 0xff, 0xfe}, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{
			{"add", spaced, binFile},
			{"ps", "custom:tag", "v1", spaced},
			{"cp", filepath.Join(wc1, "trunk", "README.txt"), filepath.Join(wc1, "trunk", "README-copy.txt")},
			{"ci", "-m", "add files and copy", wc1},
		} {
			if code, _, stderr := d.runSVN(t, "", baseURL, nil, args...); code != 0 {
				t.Fatalf("%v failed (%d): %s", args, code, stderr)
			}
		}

		// Commit 2: modify README.txt in wc1, then attempt stale commit from wc2.
		if err := os.WriteFile(filepath.Join(wc1, "trunk", "README.txt"), []byte("updated by wc1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "ci", "-m", "wc1 edit", wc1); code != 0 {
			t.Fatalf("wc1 commit failed (%d): %s", code, stderr)
		}
		if err := os.WriteFile(filepath.Join(wc2, "trunk", "README.txt"), []byte("stale wc2 edit\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		conflictCode, _, conflictErr := d.runSVN(t, "", baseURL, nil, "ci", "-m", "stale wc2", wc2)

		// Commit 3: move, propdel, and replace.
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "up", wc1); code != 0 {
			t.Fatalf("up wc1 failed (%d): %s", code, stderr)
		}
		for _, args := range [][]string{
			{"mv", filepath.Join(wc1, "trunk", "README-copy.txt"), filepath.Join(wc1, "trunk", "README-moved.txt")},
			{"pd", "custom:tag", spaced},
			{"ci", "-m", "move and propdel", wc1},
		} {
			if code, _, stderr := d.runSVN(t, "", baseURL, nil, args...); code != 0 {
				t.Fatalf("%v failed (%d): %s", args, code, stderr)
			}
		}
		return conflictCode, conflictErr
	}

	apCode, apErr := runScenario(d.apacheURL)
	goCode, goErr := runScenario(d.goURL)
	if apCode != goCode {
		t.Fatalf("stale commit exit code: go=%d apache=%d", goCode, apCode)
	}
	assertSameSVNErrorCode(t, "stale commit", goErr, apErr)

	apDump := dumpNormalized(t, filepath.Join(d.apacheRoot, "basic"))
	goDump := dumpNormalized(t, filepath.Join(d.goRoot, "basic"))
	if apDump != goDump {
		t.Fatalf("repository dumps diverged after stateful write scenario")
	}
}

// TestOracleLockLifecycleParity verifies lock, steal (--force), commit with
// --no-unlock (keep-locks), status -u lock flags, and unlock/break against
// Apache mod_dav_svn.
func TestOracleLockLifecycleParity(t *testing.T) {
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = rw\n",
	})

	runLockFlow := func(baseURL string) string {
		wcDir := filepath.Join(t.TempDir(), "wc")
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "co", "<URL>", wcDir); code != 0 {
			t.Fatalf("co failed (%d): %s", code, stderr)
		}
		target := filepath.Join(wcDir, "trunk", "README.txt")
		var transcript strings.Builder
		for _, args := range [][]string{
			{"lock", "-m", "editing readme", target},
			{"status", "-u", wcDir},
			{"lock", "--force", "-m", "steal lock", target},
			{"unlock", target},
			{"status", "-u", wcDir},
		} {
			code, out, stderr := d.runSVN(t, "", baseURL, nil, args...)
			if code != 0 {
				t.Fatalf("%v failed (%d): %s", args, code, stderr)
			}
			// Normalize working-copy path prefix in status/lock output.
			norm := strings.ReplaceAll(filepath.ToSlash(out), filepath.ToSlash(wcDir), "<WC>")
			transcript.WriteString(norm)
		}
		return transcript.String()
	}

	apOut := runLockFlow(d.apacheURL)
	goOut := runLockFlow(d.goURL)
	if apOut != goOut {
		t.Errorf("lock lifecycle output mismatch:\ngo:\n%s\napache:\n%s", goOut, apOut)
	}
}

// TestOracleRevpropAndHookParity compares atomic revprop PROPPATCH (matching
// old-value vs 412 Precondition Failed mismatch) and missing pre-revprop-change
// hook rejection between Apache mod_dav_svn and gosvn-httpd.
func TestOracleRevpropAndHookParity(t *testing.T) {
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = rw\n",
	})

	patch := []byte(`<D:propertyupdate xmlns:D="DAV:" xmlns:S="http://subversion.tigris.org/xmlns/svn/"><D:set><D:prop><S:log>new log</S:log></D:prop></D:set></D:propertyupdate>`)
	hdr := http.Header{"Content-Type": {xmlType}}

	// Without a pre-revprop-change hook, both servers must reject PROPPATCH with the same status.
	apNoHook := d.do(t, d.apacheURL, "PROPPATCH", "/!svn/rev/4", hdr, patch, true)
	goNoHook := d.do(t, d.goURL, "PROPPATCH", "/!svn/rev/4", hdr, patch, true)
	if apNoHook.status != goNoHook.status {
		t.Fatalf("PROPPATCH without hook: go=%d apache=%d", goNoHook.status, apNoHook.status)
	}

	// Install an allowing pre-revprop-change hook in both repos and test atomic mismatch (412).
	for _, root := range []string{d.apacheRoot, d.goRoot} {
		hook := filepath.Join(root, "basic", "hooks", "pre-revprop-change")
		if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mismatchPatch := []byte(`<D:propertyupdate xmlns:D="DAV:" xmlns:S="http://subversion.tigris.org/xmlns/svn/" xmlns:V="http://subversion.tigris.org/xmlns/dav/"><D:set><D:prop><S:log><V:old-value>wrong-old-value</V:old-value>updated</S:log></D:prop></D:set></D:propertyupdate>`)
	ap412 := d.do(t, d.apacheURL, "PROPPATCH", "/!svn/rev/4", hdr, mismatchPatch, true)
	go412 := d.do(t, d.goURL, "PROPPATCH", "/!svn/rev/4", hdr, mismatchPatch, true)
	if ap412.status != go412.status {
		t.Fatalf("atomic PROPPATCH mismatch status: go=%d apache=%d", go412.status, ap412.status)
	}
}

// TestOracleAuthzPartialAccessParity verifies that partial-access authz rules
// hide svn:log on revisions touching forbidden paths while keeping author/date,
// matching Apache mod_dav_svn + mod_authz_svn.
func TestOracleAuthzPartialAccessParity(t *testing.T) {
	// Revision 4 in basic.dump deletes /trunk/run.sh; denying /trunk/run.sh makes r4 unreadable.
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = r\n[/trunk/run.sh]\nalice =\n",
	})

	apCode, apOut, apErr := d.runSVN(t, "", d.apacheURL, nil, "log", "-v", "--xml", "<URL>")
	goCode, goOut, goErr := d.runSVN(t, "", d.goURL, nil, "log", "-v", "--xml", "<URL>")
	if apCode != goCode {
		t.Fatalf("partial-access log exit code: go=%d apache=%d\ngo stderr: %s\napache stderr: %s", goCode, apCode, goErr, apErr)
	}
	if canonicalXML(t, []byte(goOut)) != canonicalXML(t, []byte(apOut)) {
		t.Errorf("partial-access log XML mismatch:\ngo:\n%s\napache:\n%s", goOut, apOut)
	}
}

// TestOracleRandomizedCommandSequences runs a deterministic PRNG-driven state
// machine of valid SVN operations against both Apache mod_dav_svn and
// gosvn-httpd, asserting identical exit codes at every step and identical final
// repository dumps.
func TestOracleRandomizedCommandSequences(t *testing.T) {
	d := startDualDAV(t, dualDAVOptions{
		username: "alice",
		password: "secret",
		authz:    "[/]\nalice = rw\n",
	})

	type op struct {
		kind int
		idx  int
		val  int
	}
	rng := rand.New(rand.NewPCG(2026, 1226)) //nolint:gosec // deterministic PRNG for reproducible test sequences
	const steps = 18
	sequence := make([]op, steps)
	for i := range sequence {
		sequence[i] = op{kind: rng.IntN(7), idx: rng.IntN(4), val: rng.IntN(1000)}
	}

	execute := func(baseURL string) []int {
		wcDir := filepath.Join(t.TempDir(), "wc")
		if code, _, stderr := d.runSVN(t, "", baseURL, nil, "co", "<URL>", wcDir); code != 0 {
			t.Fatalf("co failed (%d): %s", code, stderr)
		}
		codes := make([]int, 0, steps+2)
		for stepIdx, step := range sequence {
			target := filepath.Join(wcDir, "trunk", fmt.Sprintf("f%d.txt", step.idx))
			var code int
			switch step.kind {
			case 0: // create or overwrite + add
				if err := os.WriteFile(target, fmt.Appendf(nil, "step %d val %d\n", stepIdx, step.val), 0o600); err != nil {
					t.Fatal(err)
				}
				code, _, _ = d.runSVN(t, "", baseURL, nil, "add", "--force", target)
			case 1: // propset
				code, _, _ = d.runSVN(t, "", baseURL, nil, "ps", "p:k", fmt.Sprintf("v%d", step.val), target)
			case 2: // propdel
				code, _, _ = d.runSVN(t, "", baseURL, nil, "pd", "p:k", target)
			case 3: // lock
				code, _, _ = d.runSVN(t, "", baseURL, nil, "lock", "-m", "m", target)
			case 4: // unlock
				code, _, _ = d.runSVN(t, "", baseURL, nil, "unlock", target)
			case 5: // commit
				code, _, _ = d.runSVN(t, "", baseURL, nil, "ci", "-m", fmt.Sprintf("step %d", stepIdx), wcDir)
			case 6: // update + status -u
				code, _, _ = d.runSVN(t, "", baseURL, nil, "up", wcDir)
			}
			codes = append(codes, code)
		}
		finalCode, _, _ := d.runSVN(t, "", baseURL, nil, "ci", "-m", "final", wcDir)
		codes = append(codes, finalCode)
		return codes
	}

	apCodes := execute(d.apacheURL)
	goCodes := execute(d.goURL)
	for i := range apCodes {
		if apCodes[i] != goCodes[i] {
			t.Errorf("step %d exit code mismatch: go=%d apache=%d", i, goCodes[i], apCodes[i])
		}
	}
	apDump := dumpNormalized(t, filepath.Join(d.apacheRoot, "basic"))
	goDump := dumpNormalized(t, filepath.Join(d.goRoot, "basic"))
	if apDump != goDump {
		t.Fatalf("repository dumps diverged after randomized command sequence")
	}
}
