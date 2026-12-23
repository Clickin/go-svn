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
| `checkout` (5,000 files, `file://`)* | 4,670.0 ms | **1,882.5 ms** | **0.40×** |
| `checkout` (5,000 files, `svn://`)* | 5,051.0 ms | **1,509.4 ms** | **0.30×** |
| `checkout` (5,000 files, `http://` `gosvn-httpd`)* | 4,945.2 ms | **1,605.7 ms** | **0.32×** |
| `status` (clean, 5,000 files) | 40.4 ms | **40.7 ms** | **1.01×** |
| `status` (100 modified / 5,000 files) | 48.0 ms | **40.0 ms** | **0.83×** |
| `info -R` (5,000 files) | 237.6 ms | **131.3 ms** | **0.55×** |
| `log -l 100` (`file://`) | 20.4 ms | **15.0 ms** | **0.74×** |
| `log -l 100` (`svn://`) | 48.7 ms | **14.4 ms** | **0.30×** |
| `log -l 100` (`http://` `gosvn-httpd`) | 28.5 ms | **17.9 ms** | **0.63×** |
| `diff` (100 modified files) | 89.1 ms | **69.1 ms** | **0.78×** |
| `export` (5,000 files, `file://`) | 1,449.0 ms | **359.9 ms** | **0.25×** |
| `export` (5,000 files, `svn://`) | 1,369.6 ms | **409.8 ms** | **0.30×** |
| `export` (5,000 files, `http://` `gosvn-httpd`) | 1,425.6 ms | **451.2 ms** | **0.32×** |
| `commit` (100 modified, `file://`)* | 992.2 ms | **390.6 ms** | **0.39×** |
| `update` (100 modified, `file://`)* | 999.4 ms | **259.8 ms** | **0.26×** |

**Scalability takeaways:**
- Pure-Go (`CGO_ENABLED=0`) `gosvn` outperforms native C Apache `svn 1.15.0` by **1.3×–4.0×** on 14 / 15 tasks (and ties clean `status` at `~40 ms` / `1.01×`) across `file://`, `svn://`, and `http://`.
- Buffering small (`<= 64 KiB`) incoming pristine deltas in memory for direct `O_CREATE|O_EXCL` installation, plus copy-on-write working file materialization (`clonefile(2)` on macOS APFS, `FICLONE` on Linux Btrfs/XFS) with parallel work-queue batching, brought 5,000-file `checkout` to **`1.51–1.88 s` (`0.30–0.40×`)**, `commit` to **`391 ms` (`0.39×`)**, `update` to **`260 ms` (`0.26×`)**, and `BenchmarkCheckout10kFiles` to **`1.90 s` / `211 MiB`** (`38.6×` faster than pre-fix `73.3 s`).
- Driving repository directory exports through a `DoUpdate` report with a bounded async writer pool, plus consolidating `server/dav` `REPORT` FSFS lookups into a cached `UpdateMetaReader` and streaming `<S:txdelta>` in `radav`, cut `file:// export` to **`360 ms` (`0.25×`)**, `svn:// export` to **`410 ms` (`0.30×`)**, and `http:// export` by **20×** (`8,973 ms` → **`451 ms`**, **`0.32×`** vs C `svn`).

#### Scalability Profile: `large` (20,000 files, 200 directories, 200 revisions, 200 modified)

Measured `2026-12-23` on the same machine with `python3 scripts/bench-vs-svn.py --profile large --runs 2 --co-runs 1`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (20,000 files, `file://`)* | 18,657.4 ms | **7,258.5 ms** | **0.39×** |
| `checkout` (20,000 files, `svn://`)* | 17,052.9 ms | **5,918.5 ms** | **0.35×** |
| `checkout` (20,000 files, `http://` `gosvn-httpd`)* | 16,999.3 ms | **6,302.9 ms** | **0.37×** |
| `status` (clean, 20,000 files) | 97.9 ms | **63.9 ms** | **0.65×** |
| `status` (200 modified / 20,000 files) | 106.6 ms | **84.3 ms** | **0.79×** |
| `info -R` (20,000 files) | 935.4 ms | **472.8 ms** | **0.51×** |
| `log -l 200` (`file://`) | 26.2 ms | **21.5 ms** | **0.82×** |
| `log -l 200` (`svn://`) | 51.6 ms | **16.4 ms** | **0.32×** |
| `log -l 200` (`http://` `gosvn-httpd`) | 36.8 ms | **23.2 ms** | **0.63×** |
| `diff` (200 modified / 20,000 files) | 202.0 ms | **169.1 ms** | **0.84×** |
| `export` (20,000 files, `file://`) | 5,829.6 ms | **1,366.8 ms** | **0.23×** |
| `export` (20,000 files, `svn://`) | 4,826.2 ms | **1,595.1 ms** | **0.33×** |
| `export` (20,000 files, `http://` `gosvn-httpd`) | 4,964.1 ms | **1,765.5 ms** | **0.36×** |
| `commit` (200 modified, `file://`)* | **980.0 ms** | 1,051.2 ms | 1.07× |
| `update` (200 modified, `file://`)* | 998.5 ms | **668.4 ms** | **0.67×** |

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
| `wc` | `BenchmarkCheckout10kFiles` | 1.90 s | — | 211 MiB | 4,416,106 | **38.6× faster** vs pre-fix (`73.3 s` → `1.90 s`), **5.8× faster** than 2026-09-07 (`11.1 s`) |
