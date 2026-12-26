# Verifying `gosvn-httpd` Parity with Apache `httpd` + `mod_dav_svn`

`go-svn` verifies `gosvn-httpd` (`server/dav`) compatibility with Apache
`httpd` + `mod_dav_svn` using five complementary layers:

## 1. Native Go Fuzzing (`server/dav/fuzz_test.go`)

Runs seed corpora on every `make check` and fuzzes continuously on demand
without requiring Apache:

```sh
go test -fuzz=FuzzDAVHandler -fuzztime=30s ./server/dav
go test -fuzz=FuzzDAVControlXML -fuzztime=30s ./server/dav
```

- **`FuzzDAVHandler`**: mutates HTTP methods, paths, `Depth`/`If`/`Destination`/`SVN-Delta-Base`
  headers, and request bodies; asserts zero panics and zero `500 Internal Server Error`s.
- **`FuzzDAVControlXML`**: targets XML/skel control endpoints (`PROPPATCH`,
  `REPORT`, `MERGE`, `LOCK`, `POST`, `PROPFIND`).

## 2. Wire-Level Differential Oracle (`server/dav/oracle_integration_test.go`)

Built with `-tags integration`, `startDualDAV` launches two identical seeded
FSFS repositories — one served by Apache `httpd` + `mod_dav_svn`
(`servers.StartHTTPD`) and one served by `gosvn-httpd` (`dav.Handler`) — and
compares status codes, key DAV/SVN headers, `<D:error>` `errcode` values, and
prefix-agnostic canonicalized XML across:

- **`TestOracleVariantMatrix`**: `OPTIONS`, `GET`, `PROPFIND`, and
  `SVN-Delta-Base` delta `GET` across `HTTPv2` and `HTTPv1`.
- **`TestOracleAllReportsParity`**: `dated-rev-report`, `get-locations`,
  `get-location-segments`, `get-deleted-rev-report`, `mergeinfo-report`,
  `inherited-props-report`, `list-report`, `get-locks-report`, `log-report`,
  and `file-revs-report`.
- **`TestOracleErrorAndAuthzParity`**: Basic auth (`401`), `authz` (`403`),
  missing paths (`404`), and malformed `MERGE`/`REPORT`/`PROPPATCH` (`400`).

## 3. Stateful Write, Lock, Revprop & Authz Oracle (`server/dav/oracle_stateful_integration_test.go`)

- **`TestOracleStatefulWriteAndConflictParity`**: multi-step commits (add,
  modify, UTF-8/spaces, binary, copy, move, propset/propdel) + two-WC stale
  conflict (`E160024`/`E160028`) + normalized `svnadmin dump` comparison.
- **`TestOracleLockLifecycleParity`**: `lock`, `lock --force` (steal),
  `status -u`, and `unlock`.
- **`TestOracleRevpropAndHookParity`**: missing `pre-revprop-change` hook
  rejection and atomic `<V:old-value>` `412 Precondition Failed` parity.
- **`TestOracleAuthzPartialAccessParity`**: partial-access `log -v --xml`
  redaction parity.

## 4. Randomized Command-Sequence Differential Testing

- **`TestOracleRandomizedCommandSequences`**: replays deterministic
  `math/rand/v2`-generated sequences of `add`, `ps`, `pd`, `lock`, `unlock`,
  `ci`, and `up` against both Apache and `gosvn-httpd`, asserting identical
  exit codes at every step and identical final `svnadmin dump`s.

```sh
# Run all differential oracle tests (requires httpd + mod_dav_svn.so or GOSVN_DOCKER=1)
go test -tags integration -v -run 'TestOracle' ./server/dav
```

## 5. Apache Subversion's Official `cmdline` Suite (`.github/workflows/apache-cmdline.yml`)

Manual (`workflow_dispatch`) and weekly scheduled GitHub Actions workflow that
runs Apache Subversion's own `subversion/tests/cmdline/*_tests.py` directly
against a live `gosvn-httpd` instance.
