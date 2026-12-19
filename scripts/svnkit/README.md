# SVNKit client vs Apache and Go servers (D31)

Run from the repository root on a Unix host with Docker, curl and Go. Use a non-root user (httpd runs as your UID). First build the same local Apache 1.15.0 image used by [acceptance](../acceptance/README.md), unless already present:

```sh
export SVN_SRC=/path/to/subversion-1.15.0
docker build --load -t gosvn-accept:1.15.0 -f scripts/acceptance/Dockerfile "$SVN_SRC"
scripts/svnkit/run.sh --probe       # optional: Apache basic_tests.py 1:10
scripts/svnkit/run.sh               # svn dav-v1 dav-v2, serially
scripts/svnkit/run.sh dav-v1 dav-v2 # or a subset
```

The Docker builder must see the local base image. On first use the runner fetches the [official standalone ZIP](https://svnkit.com/com.tmatesoft.svn_1.10.13.standalone.zip). The Dockerfile checks SHA-256 `f95e8494f7e5220b829bad21456a3e2eee11593e8071291b9f47d15ce61cf588` **before** extraction. It runs the vendor launcher (`jsvn 1.10.13 r10892`) on OpenJDK 21. The distribution includes the matching libraries; no Gradle/plugin resolution or source port is needed. Initial image builds use the network, including Debian packages. Reuse `gosvn-jsvn:1.10.13` offline, or remove that image to rebuild after Dockerfile or base changes. Keep it local; do not vendor or publish SVNKit in Go artifacts. Each invocation rebuilds the Linux Go servers. Containers run with `--network none`, loopback only, no host ports, and no checkout mounted except this script directory.

## Reading the results

`--probe` substitutes only `svn` via `--bin=/bin-jsvn`; admin tools and helpers remain Apache's. It compares test statuses, not overall Python exit codes. On both svnserve implementations 7/10 passed. Test 2's `status ..` tree differs; 4 and 5 fail in client editor handling. These aren't evidence of a server regression. Even a PASS can be local-only, so use the paired scenario for protocol coverage.

The main lane copies one Apache-created r1 repository (including UUID, hooks and authz) into a fresh directory for every server. It runs 30 jsvn commands per side per transport: bad credentials and denied read, two checkouts, branch, property and binary edits, diff, commit, remote status, stale commit and conflicting update, resolve, externals, blame, lock/steal/break/unlock, revprops, switch, merge, copy/move, commits and verbose log. It checks the 2 MiB binary and external after update. Credentials are disposable test data only.

* `svn`: CRAM-MD5, anonymous access disabled.
* `dav-v1`: HTTP Basic, `SVNAdvertiseV2Protocol off`, default SVNKit settings.
* `dav-v2`: HTTP Basic, advertisement on **and** `-Dsvnkit.http.httpV2Enabled=true`. Apache's request log must show `POST /repo/!svn/me` instead of the v1 `MKACTIVITY`. This is Subversion protocol selection, not HTTP/2. TLS is not exercised.

The printed `$TMPDIR/gosvn-jsvn.*` contains `<transport>-<server>/{steps.jsonl,server.log,repo.dump}`. Compare exit codes, stdout, stderr and full `svnadmin dump` bytes; only log timestamps and `svn:date` values are normalized in memory. Unexpected exit codes fail even on both sides. Bad password, denied path and stale commit must fail. In opt-in v2, 1.10.13 sends the revprop **write** to `/` rather than a revision resource and reports E175008 even on Apache. That step must fail on both servers; its output and subsequent read and dumps still have to match. v1 and svn require success.

## GitHub Actions

Once [svnkit.yml](../../.github/workflows/svnkit.yml) is on the default branch, choose **Actions → SVNKit → Run workflow** or run `gh workflow run svnkit.yml`. It also runs Mondays at 04:17 UTC. Before merge, push to a branch matching `server-CI-svnkit-*` to test it. No other pushes or pull requests trigger this lane.

The Ubuntu x86_64 job caches the Apache image but rebuilds the SVNKit image and verifies the ZIP on every run. All three transports must match. Download **svnkit-results** from the run summary even on failure; it contains the printed results directory minus the vendor ZIP. This optional comparison does not replace the native Apache release gates.
