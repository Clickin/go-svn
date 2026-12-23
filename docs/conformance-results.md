# Conformance & Performance Results

Tracked verification runs and performance baselines produced using the
methodology in [docs/conformance.md](conformance.md).

---

## `v0.2.2` (`4a2e34b`) — 2026-12-23

### Conformance Summary

| Suite | Environment | Reference Apache SVN | Result | Notes |
| --- | --- | --- | --- | --- |
| **Pure Go unit tests** (`go test ./...`) | macOS arm64, Go 1.26.0, `CGO_ENABLED=0` | — | **50 / 50 packages passed** | All unit & fuzz seed tests green |
| **Static analysis** (3-OS uncapped `golangci-lint`) | `linux`, `darwin`, `windows` | — | **0 issues** | Includes `modernize`, `fatcontext`, `bidichk`, `mirror` |
| **CLI differential parity** (`TestCLIParityWithSVN`) | macOS arm64 & Ubuntu Linux CI | **Apache SVN 1.15.0** | **PASS** (`12.0s` local) | Byte-for-byte parity on status/props, `cat` peg revs, `^/` targets, replaced-copy diffs, `mergeinfo`, `svnadmin verify` |
| **Full `-tags integration` suite (local)** | macOS arm64, Go 1.26.0, `CGO_ENABLED=0` | **Apache SVN 1.15.0** | **50 / 50 packages passed** | Includes `server/svnproto` (140+ Apache wire subtests), `svnsync` differential, `client` oracle/matrix, `fs/fsfs`, `ra/ralocal`, `radav`, `rasvn`, `repos`, `server/dav`, `wc` |
| **GitHub Actions `conformance.yml`** ([run `51357710362`](https://github.com/otuschhoff/go-svn/actions/runs/51357710362)) | `ubuntu-latest`, Apache `httpd` + `mod_dav_svn` | **Apache SVN 1.15.0** (tarball build + `SVN_SRC`) | **48 / 50 packages passed** | `server/svnproto`, `svnsync` (all upstream `svnsync_tests_data` dumps), `cmd/gosvn` passed. Two CI-specific findings noted below. |

#### Noted Findings from CI Run `51357710362` (Linux `httpd` / Docker)
1. **`server/dav` (`TestApacheDAV`):** `gosvn-httpd` intentionally emits `Content-Security-Policy: sandbox` and `X-Content-Type-Options: nosniff` on raw `GET`/`HEAD` file responses, whereas Apache `mod_dav_svn` does not (intentional security hardening deviation documented in [docs/conformance.md](conformance.md#2-intentional-security--resource-hardening-deviations)).
2. **`client` (`TestProtocolClientOperations/dav`):** Docker bind-mount UID mismatch (`www-data` received `Permission denied` on `/var/svn/repository/db/txn-current-lock` on the GitHub Actions runner temp directory; environment/fixture permissions issue, not a protocol divergence).

### Performance Baseline

Measured `2026-12-23` on **macOS arm64 (Apple M1 Max)**, **Go 1.26.0**,
`CGO_ENABLED=0`, `-benchtime=500ms -benchmem`:

```sh
CGO_ENABLED=0 go test -run='^$' -bench='.' -benchmem -benchtime=500ms \
  ./delta ./fs/fsfs ./props ./rasvn ./wc ./server/dav ./repos ./mergeinfo
```

| Package | Benchmark | Time / op | Throughput | Allocated / op | Allocs / op | vs. 2026-09-07 Baseline ([perf.md](perf.md)) |
| --- | --- | ---: | ---: | ---: | ---: | --- |
| `delta` | `BenchmarkApplyWindow` (100 KiB) | 37.8 µs | 2,706 MB/s | 104 KiB | 1 | **1.8× faster** (`69.5 µs` → `37.8 µs`) |
| `delta` | `BenchmarkGenerateWindows` (100 KiB) | 1.99 ms | 51.5 MB/s | 120 KiB | 11 | **2.0× faster, 96% fewer allocs** (`3.91 ms` / `293` → `1.99 ms` / `11`) |
| `fs/fsfs` | `BenchmarkRevisionRoot` | 35.2 µs | — | 2.20 KiB | 26 | **7.1× faster, 99% less mem** (`251 µs` / `200 KiB` → `35.2 µs` / `2.2 KiB`) |
| `fs/fsfs` | `BenchmarkParseNodeRevision` | 1.02 µs | — | 488 B | 21 | — |
| `fs/fsfs` | `BenchmarkReadCacheParallel` | 81.4 ns | — | 0 B | 0 | Zero-alloc concurrent LRU hit |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/Window` | 2.86 µs | — | 1 B | 1 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/Expand` | 1.00 ms | — | 690 KiB | 113 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/Delta` | 1.54 ms | — | 693 KiB | 128 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/TxnHash` | 277 µs | — | 1.93 KiB | 23 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/LookupMiss` | 49.0 µs | — | 2.31 KiB | 44 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/Children` | 29.2 µs | — | 57.3 KiB | 900 | — |
| `fs/fsfs` | `BenchmarkFSFSHotPaths/Merge` | 167 µs | — | 58.4 KiB | 214 | — |
| `fs/fsfs` | `BenchmarkCheckout` | 26.7 ms | 314.7 MB/s | 21.5 MiB | 6,326 | — |
| `props` | `BenchmarkParseKeywordsAndTranslate/ParseEmpty` | 4.39 ns | — | 0 B | 0 | Zero-alloc fast path |
| `props` | `BenchmarkParseKeywordsAndTranslate/TranslateEOL64KiB` | 72.6 µs | 916.7 MB/s | 16 B | 1 | Pooled 32 KiB I/O buffers |
| `rasvn` | `BenchmarkMarshalTuple` | 833 ns | — | 5.05 KiB | 3 | **135× faster** (`113 µs` → `0.83 µs`) |
| `rasvn` | `BenchmarkUnmarshalTuple` | 1.25 µs | 741.3 MB/s | 5.81 KiB | 11 | **30× faster** (`37.2 µs` → `1.25 µs`) |
| `server/dav` | `BenchmarkXMLBufPool` | 3.54 ns | — | 0 B | 0 | Zero-alloc pooled XML buffer |
| `repos` | `BenchmarkCheckAddedAncestor` | 34.8 ns | — | 0 B | 0 | — |
| `repos` | `BenchmarkPhysicalReportOrder` | 31.3 µs | — | 2.25 KiB | 1 | — |
| `mergeinfo` | `BenchmarkParseAndString` | 2.94 µs | — | 3.30 KiB | 56 | — |
| `wc` | `BenchmarkCheckout10kFiles` | 73.3 s | — | 1.17 GiB | 9,784,073 | Syscall/SQLite-dominated; clear optimization target |
