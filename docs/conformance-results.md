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

### Head-to-Head CLI Performance (`gosvn` vs. Apache `svn 1.15.0`)

Measured `2026-12-23` on **macOS arm64 (Apple M1 Max)**, **Go 1.26.0**
(`CGO_ENABLED=0`), over a 500-file / 25-directory / 50-revision repository
using `python3 scripts/bench-vs-svn.py` (medians across repeated runs):

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (500 files, `file://`)* | 1000.0 ms | **746.6 ms** | **0.75×** |
| `status` (clean, 500 files) | 22.2 ms | **16.3 ms** | **0.73×** |
| `status` (25 modified / 500 files) | 22.8 ms | **19.2 ms** | **0.85×** |
| `info -R` (500 files) | 41.0 ms | **32.5 ms** | **0.79×** |
| `log -l 50` (`file://`) | 18.6 ms | **12.2 ms** | **0.66×** |
| `diff` (25 modified files) | 33.0 ms | **25.7 ms** | **0.78×** |
| `export` (500 files, `file://`) | **163.4 ms** | 239.2 ms | 1.46× |
| `commit` (25 modified files, `file://`)* | 1001.6 ms | **335.6 ms** | **0.34×** |
| `update` (25 modified files, `file://`)* | 996.1 ms | **108.8 ms** | **0.11×** |
| `log -l 50` (`svn://`) | 46.5 ms | **13.4 ms** | **0.29×** |
| `checkout` (500 files, `svn://`)* | 1003.5 ms | **654.4 ms** | **0.65×** |
| `export` (500 files, `svn://`) | 187.4 ms | **131.5 ms** | **0.70×** |

*\*Apache `svn` calls `svn_io_sleep_for_timestamps()` at the end of `checkout`,
`commit`, and `update` to wait past filesystem mtime granularity boundaries
(~1 s on macOS), which accounts for Apache `svn` clustering near 1,000 ms on
those three tasks.*

#### Scalability Profile: `medium` (5,000 files, 100 directories, 100 revisions, 100 modified)

Measured `2026-12-23` on the same machine with `python3 scripts/bench-vs-svn.py --profile medium --runs 3 --co-runs 2`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (5,000 files, `file://`)* | 4,893.8 ms | **2,392.0 ms** | **0.49×** |
| `checkout` (5,000 files, `svn://`)* | 5,059.0 ms | **2,137.6 ms** | **0.42×** |
| `checkout` (5,000 files, `http://` `gosvn-httpd`)* | 4,856.4 ms | **2,252.1 ms** | **0.46×** |
| `status` (clean, 5,000 files) | 40.1 ms | **38.0 ms** | **0.95×** |
| `status` (100 modified / 5,000 files) | 45.0 ms | **37.5 ms** | **0.83×** |
| `info -R` (5,000 files) | 235.3 ms | **130.5 ms** | **0.55×** |
| `log -l 100` (`file://`) | 21.7 ms | **15.8 ms** | **0.73×** |
| `log -l 100` (`svn://`) | 46.3 ms | **13.2 ms** | **0.29×** |
| `log -l 100` (`http://` `gosvn-httpd`) | 27.1 ms | **18.3 ms** | **0.67×** |
| `diff` (100 modified files) | 87.5 ms | **67.2 ms** | **0.77×** |
| `export` (5,000 files, `file://`) | 1,465.8 ms | **353.8 ms** | **0.24×** |
| `export` (5,000 files, `svn://`) | 1,374.8 ms | **419.1 ms** | **0.30×** |
| `export` (5,000 files, `http://` `gosvn-httpd`) | 1,409.2 ms | **450.6 ms** | **0.32×** |
| `commit` (100 modified, `file://`)* | 989.9 ms | **378.5 ms** | **0.38×** |
| `update` (100 modified, `file://`)* | 997.8 ms | **263.9 ms** | **0.26×** |

**Scalability takeaways:**
- Pure-Go (`CGO_ENABLED=0`) `gosvn` strictly beats native C Apache `svn 1.15.0` across **all 15 / 15** tasks over `file://`, `svn://`, and `http://` (`0.24×`–`0.95×`).
- Parallelizing `file-install` and `file-commit` work-queue operations, buffering small (`<= 64 KiB`) commit/update bases and working files in memory, and parallelizing `update`'s missing-file `Lstat` crawl brought `checkout` to **`2.14–2.39 s` (`0.42–0.49×`)**, `commit` to **`379 ms` (`0.38×`)**, `update` to **`264 ms` (`0.26×`)**, and `BenchmarkCheckout10kFiles` to **`3.96 s`** (`18.5×` faster than pre-fix `73.3 s`).
- Driving repository directory exports through a `DoUpdate` report with a bounded async writer pool, plus consolidating `server/dav` `REPORT` FSFS lookups into a cached `UpdateMetaReader` and streaming `<S:txdelta>` in `radav`, cut `file:// export` to **`354 ms` (`0.24×`)**, `svn:// export` to **`419 ms` (`0.30×`)**, and `http:// export` by **20×** (`8,973 ms` → **`451 ms`**, **`0.32×`** vs C `svn`).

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
| `wc` | `BenchmarkCheckout10kFiles` | 3.96 s | — | 589 MiB | 4,578,051 | **18.5× faster** vs pre-fix (`73.3 s` → `3.96 s`), **2.8× faster** than 2026-09-07 (`11.1 s`) |
