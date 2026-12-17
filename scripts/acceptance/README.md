# Apache cmdline acceptance tests

From the repository root, with Docker, Go and a clean Apache Subversion 1.15.0 source tree:

```sh
export SVN_SRC=/path/to/subversion-1.15.0
./scripts/acceptance/run.sh             # Apache svnserve vs gosvnserve
./scripts/acceptance/run.sh --dav-v2    # Apache svnserve vs Apache DAV, HTTPv2
./scripts/acceptance/run.sh --dav-v1    # Apache svnserve vs Apache DAV, HTTPv1
GO_DAV_CMD=/path/to/linux-binary ./scripts/acceptance/run.sh --go-dav  # Apache DAV v2 vs supplied server
```

All modes discover every `*_tests.py` in `subversion/tests/cmdline` (62 files in 1.15.0), in sorted order. No suites are excluded; Apache's own SKIP conditions still apply. Append suite stems for a subset, e.g. `--dav-v2 basic authz`. The optional first argument `--gosvnsync` substitutes the Go sync client in both lanes.

The script prints its fresh `$TMPDIR/gosvn-accept.*` directory. `apache.tsv` is Apache **svnserve**; other lanes use `go.tsv`, `dav-v2.tsv`, `dav-v1.tsv` or `go-dav.tsv`. Each row contains test ID, status and title. `results.diff` compares the tables, `comparison.tsv` groups results, and `<lane>-<suite>.log` contains command traces including dummy credentials. **Any status difference exits 1**, even SKIP vs XFAIL or a change to PASS. Expected RA differences are not filtered. Startup failures, aborted suites and missing results (checked against `--list`) are harness errors, not completed comparisons. Test the comparator with `python3 -B scripts/acceptance/test_report.py`.

The Docker build copies the read-only source and builds the CLI (including ra_serf), svnserve, Apache modules and C helpers together. The host cross-compiles gosvnserve with CGO disabled for the default mode. All tests run inside a network-isolated container on loopback, with a fresh writable cmdline copy per server and suite. Four jobs run concurrently; tests within each file run serially. Explicit `--parallel-instances=0` lets `Sandbox._ensure_authz` restore the default DAV rules between tests. In the disposable copy, the runner also fixes `TestRunner.list` to print the 16 `@Wimp` cases in `pegrev_parse` that 1.15.0 executes but omits from `--list`. No repository is mounted.

`httpd.sh` uses the 1.15.0 `davautocheck.sh` location generator with Debian httpd 2.4. HTTPv2 and HTTPv1 refer to Subversion's DAV protocols (`SVNAdvertiseV2Protocol on/off`), not HTTP/2. Basic auth uses `htpasswd -s` (`{SHA}` plus base64 SHA-1), readable with Go's standard library. These unsalted hashes are **only for the suite's public test credentials**, not for deployment.

## Native Windows (phase 1)

This lane compares Apache svnserve with gosvnserve only. Use a disposable Windows account or VM: unlike Docker, the native tests and their hooks run directly on the host. Use Go 1.26.x and Python 3.12. From the repository root in PowerShell, download, verify and extract the VisualSVN x64 binaries and Apache 1.15.0 sources using the [workflow's archive step](../../.github/workflows/acceptance-windows.yml) in a temporary directory, then point `--src` and `--bin` at the extracted directories:

```powershell
$env:CGO_ENABLED = '0'
$env:PYTHONUTF8 = '1'
$work = 'C:\svn-test'  # directory used for the archive step
go build -o "$work\gosvnserve.exe" ./cmd/gosvnserve
python -B scripts/acceptance/run_windows.py --src "$work\subversion-1.15.0" `
  --bin "$work\visualsvn\bin" --go "$work\gosvnserve.exe" --out "$work\results"
```

Append suite stems to select a subset, or `--shard 1 --shards 8` to reproduce a CI shard. Omit `--go` to check Apache suite completion alone. CI runs all 62 suites on manual dispatch or pushes to `server-CI-win-**`, uploading logs and comparison tables per shard. Each server gets a fresh cmdline copy and loopback port. The same pristine imports, listing fix and status checks apply as on Linux; Windows-specific Apache skips are respected.

The binary distribution lacks `entries-dump`, `lock-helper`, `wc-lock-tester`, `wc-incomplete-tester`, `atomic-ra-revprop-change`, `svnauthz` and `svnauthz-validate`. Tests that invoke them can fail on **both** servers. See `Missing executable:` in the logs for direct invocations; `svnauthz` is also called from transaction hooks. No failures are converted to skips or filtered from the comparison. Matching statuses do not establish coverage beyond the missing helper call.

## 1.15.0 baseline

All 62 suites (2,007 tests per server) on Linux with httpd 2.4.72 and serf 1.3.10:

| Server | PASS | SKIP | XFAIL | FAIL / XPASS |
| --- | ---: | ---: | ---: | ---: |
| Apache svnserve | 1,834 | 108 | 65 | 0 |
| gosvnserve | 1,830 | 108 | 65 | 4 / 0 |
| Apache DAV HTTPv2 | 1,863 | 78 | 66 | 0 |
| gosvn-httpd | 1,859 | 78 | 66 | 4 / 0 |

Against their respective Apache references, the default and `--go-dav` lanes both exit 1 with the same four PASS → FAIL changes: svnadmin #14, #39, #46 and #48 (legacy FSFS compatibility).

`--dav-v2` exits 1 with these 37 changes from Apache svnserve. These are observations, not an allowlist.

| svnserve → DAV | Test IDs (suite #number) |
| --- | --- |
| SKIP → PASS | authz #28, basic #54, dav #1–2, lock #54 and #57, mod_authz_svn #1–2 and #4–11, mod_dav_svn #1–8, redirect #1–7 |
| SKIP → XFAIL | mod_authz_svn #3 |
| XFAIL → PASS | prop #42 |
| PASS → XFAIL | lock #63, authz #35 |
| XFAIL → SKIP | authz #13 |
| PASS → SKIP | authz #26 |

## Go DAV plug-in contract

`GO_DAV_CMD` must name an executable file for the Linux image's architecture (a wrapper is fine). It is copied into the results directory and launched in the private cmdline directory as:

```text
/out/go-dav --listen 127.0.0.1:PORT --parent-path /.../svn-test-work/repositories --mount-path /svn-test-work/repositories --location /svn-test-work/local_tmp/repos=repo:/.../svn-test-work/local_tmp/repos --location /svn-test-work/local_tmp/trojan=repo:/.../svn-test-work/local_tmp/trojan --authz-file /.../svn-test-work/authz --password-file /.../users --require-user --locations /.../locations.json
```

Serve `<mount-path>/<repo>` from the parent path. `--mount-path` is the decoded URL prefix, independent of the filesystem path; it defaults to the server root. The suite creates repositories and rewrites authz **after** startup. The password file is ready at launch. `--require-user` matches `Require valid-user`, including the initial OPTIONS before parallel LOCK requests. Stay in the foreground, accept TCP connections within five seconds (no stdout handshake), and exit on SIGTERM. Repeat `--location /prefix=repo:DIR` (SVNPath) or `--location /prefix=parent:DIR` (SVNParentPath) to share authentication and authz across mounts, as in `subversion/tests/cmdline/davautocheck.sh:582-635`.

`run.py:dav_command` also writes a per-suite [JSON locations file](../../cmd/gosvn-httpd/README.md) for `--locations`. Its `Locations` array specifies `Prefix`, `Mode`, and (for DAV) `Parent`, with optional `AuthzFile`, `Lowercase`, `GroupFile`/`Group`, `Header`/`Value`, `ListParentPath` and `DenyRecursiveRoot`. `Redirects` entries specify `From`, `To` and `Status`. These implement the non-DAV OPTIONS endpoint, recursive root protection, authz variants (including `^/authz`), and 301/302 redirects from `davautocheck.sh:573-581,611-619,636-747`. The NoAuthWhenAnonymousAllowed test remains an upstream XFAIL on httpd 2.4.

**Setup exception:** Apache normally imports the pristine Greek and Trojan trees over the selected transport before test 1. Without `commit`, this aborts every file. The runner sends those fixture imports to `file://` in both disposable copies. It does not redirect any test commits. Some tests only exercise the client or use local admin tools. A pass is not necessarily evidence that a particular server operation ran.
