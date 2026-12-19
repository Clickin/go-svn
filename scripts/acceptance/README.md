# Apache cmdline acceptance tests

For the separate Java client comparison over svn:// and DAV v1/v2, see the [SVNKit lane](../svnkit/README.md) and its [optional weekly or manual workflow](../svnkit/README.md#github-actions).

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

## Linux client comparison

```sh
scripts/acceptance/run.sh --go-client          # Apache svnserve
scripts/acceptance/run.sh --go-client --dav    # Apache DAV HTTPv2
scripts/acceptance/run.sh --go-client --local  # file://, no server
```

Append suite stems as above. These compare `apache-client.tsv` with `go-client.tsv` on the **same transport**, not two servers. The host builds `./cmd/gosvn` as Linux `svn` for the image architecture with CGO disabled. The Go lane's `--bin` links only `svn` to that build; all other binaries and test helpers stay Apache's. Do not combine with `--gosvnsync`. Both lanes use Apache for the two pristine fixture imports (see setup exception below), never for test checkouts or test imports. Status differences still exit 1. Inspect the first failed assertion in each log: a setup checkout mismatch can mask the operation named in the title. The server-oriented `classification` and `wire` guesses are not client diagnoses.

## AT-02 release gate

Release only when the **same candidate commit** completes all 62 suites with **0 status differences** on each of Linux svnserve, Linux DAV, Windows svnserve and Windows DAV, each against its matching Apache server. No allowlist, including historical differences below. Missing results, failed jobs and subset runs do not qualify. The Apache-only `--dav-v1` and `--dav-v2` comparisons do not count.

On the candidate checkout, from the repository root with Docker:

```sh
export SVN_SRC=/path/to/subversion-1.15.0
scripts/acceptance/run.sh
dav_bin=$(mktemp -d)/gosvn-httpd
GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' gosvn-accept:1.15.0) CGO_ENABLED=0 \
  go build -o "$dav_bin" ./cmd/gosvn-httpd
GO_DAV_CMD="$dav_bin" scripts/acceptance/run.sh --go-dav
```

Keep both printed results directories: compare `apache.tsv` with `go.tsv` for svnserve and `dav-v2.tsv` with `go-dav.tsv` for DAV. Check each summary and `comparison.tsv`.

For Windows, dispatch [acceptance-windows.yml](../../.github/workflows/acceptance-windows.yml) on the candidate branch or tag (`workflow_dispatch`):

```sh
gh workflow run acceptance-windows.yml --ref "$RELEASE_REF"
gh run list --workflow acceptance-windows.yml --event workflow_dispatch
gh run view "$RUN_ID" --json headSha,conclusion,url
gh run download "$RUN_ID" --pattern 'gosvn*' --dir "$RESULTS_DIR"
```

Set `RELEASE_REF` to the published ref, select its `RUN_ID` from the list and set `RESULTS_DIR` to a fresh download directory. Verify the SHA and all 16 comparison jobs. The Actions run's artifacts `gosvnserve-1` through `gosvnserve-8` and `gosvn-httpd-1` through `gosvn-httpd-8` each contain that shard's logs, `apache.tsv`, `go.tsv`, `results.diff` and `comparison.tsv`.

## Native Windows

Use a disposable Windows VM: the suites and their hooks run directly on the host. Install Visual Studio 2026 with x64 C++ tools, PowerShell 7.4+, Python 3.12, Git for Windows and Go 1.26.x. From the repository root:

```powershell
$env:CGO_ENABLED = '0'
$env:PYTHONUTF8 = '1'
$work = [System.IO.Directory]::CreateTempSubdirectory().FullName
$build = Resolve-Path scripts/acceptance/build_windows.ps1
Push-Location $work
pwsh -File $build
Pop-Location
go build -o "$work\gosvnserve.exe" ./cmd/gosvnserve
go build -o "$work\gosvn-httpd.exe" ./cmd/gosvn-httpd
python -B scripts/acceptance/run_windows.py --src "$work\dist" --bin "$work\dist\bin" `
  --go "$work\gosvnserve.exe" --out "$work\svnserve"
python -B scripts/acceptance/run_windows.py --src "$work\dist" --bin "$work\dist\bin" `
  --dav --go "$work\gosvn-httpd.exe" --out "$work\dav"
```

[build_windows.ps1](build_windows.ps1) checks archive hashes before extraction. It compiles serf 1.3.10 and uses gen-make.py and MSBuild to build Subversion 1.15.0 with SQLite 3.50.4. Apache Lounge httpd 2.4.72 supplies the SDK and runtime for the clients, all seven test helpers and three DAV modules. No VisualSVN binaries are used. Reuse `dist` for subsequent runs. The [workflow](../../.github/workflows/acceptance-windows.yml) caches it by build script hash (including all archive digests) and distributes it to both lanes.

Append suite stems to select a subset, or `--shard 1 --shards 8` to reproduce a CI shard. Omit `--go` for Apache alone. Manual dispatch or pushes to `server-CI-win-**` run all 62 suites and upload logs and comparison tables per shard. Each server gets a fresh cmdline copy and loopback port. DAV uses native single-process httpd, the upstream davautocheck location fragment via Git Bash and the same Go locations JSON as Linux. The same pristine imports, listing fix and status checks apply; Windows-specific Apache skips are respected. Matching failures are not filtered out.

## Historical 1.15.0 baseline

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

`dav.py:dav_command` also writes a per-suite [JSON locations file](../../cmd/gosvn-httpd/README.md) for `--locations`. Its `Locations` array specifies `Prefix`, `Mode`, and (for DAV) `Parent`, with optional `AuthzFile`, `Lowercase`, `GroupFile`/`Group`, `Header`/`Value`, `ListParentPath` and `DenyRecursiveRoot`. `Redirects` entries specify `From`, `To` and `Status`. These implement the non-DAV OPTIONS endpoint, recursive root protection, authz variants (including `^/authz`), and 301/302 redirects from `davautocheck.sh:573-581,611-619,636-747`. The NoAuthWhenAnonymousAllowed test remains an upstream XFAIL on httpd 2.4.

**Setup exception:** Apache normally imports the pristine Greek and Trojan trees over the selected transport before test 1. Without `commit`, this aborts every file. The runner sends those fixture imports to `file://` in both disposable copies. It does not redirect any test commits. Some tests only exercise the client or use local admin tools. A pass is not necessarily evidence that a particular server operation ran.
