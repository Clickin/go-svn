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
(`CGO_ENABLED=0`, commit `e800a66`) across all three scalability profiles
using `python3 scripts/bench-vs-svn.py` (medians across repeated runs):

#### Scalability Profile: `small` (500 files, 25 directories, 50 revisions, 25 modified)

`python3 scripts/bench-vs-svn.py --profile small --runs 3 --co-runs 2`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (500 files, `file://`)* | 1,034.3 ms | **428.6 ms** | **0.41×** |
| `checkout` (500 files, `svn://`)* | 810.6 ms | **199.1 ms** | **0.25×** |
| `checkout` (500 files, `http://` `gosvn-httpd`)* | 797.9 ms | **199.9 ms** | **0.25×** |
| `status` (clean, 500 files) | 22.3 ms | **12.2 ms** | **0.55×** |
| `status` (25 modified / 500 files) | 24.0 ms | **16.2 ms** | **0.67×** |
| `info -R` (500 files) | 74.4 ms | **23.4 ms** | **0.31×** |
| `log -l 50` (`file://`) | 19.8 ms | **12.5 ms** | **0.63×** |
| `log -l 50` (`svn://`) | 45.0 ms | **13.1 ms** | **0.29×** |
| `log -l 50` (`http://` `gosvn-httpd`) | 27.6 ms | **15.0 ms** | **0.54×** |
| `diff` (25 modified / 500 files) | 34.6 ms | **21.2 ms** | **0.61×** |
| `export` (500 files, `file://`) | 180.2 ms | **54.4 ms** | **0.30×** |
| `export` (500 files, `svn://`) | 182.9 ms | **58.5 ms** | **0.32×** |
| `export` (500 files, `http://` `gosvn-httpd`) | 158.3 ms | **60.7 ms** | **0.38×** |
| `commit` (25 modified, `file://`)* | 1,000.2 ms | **102.7 ms** | **0.10×** |
| `update` (25 modified, `file://`)* | 999.3 ms | **49.9 ms** | **0.05×** |

*\*Apache `svn` calls `svn_io_sleep_for_timestamps()` at the end of `checkout`,
`commit`, and `update` to wait past filesystem mtime granularity boundaries
(~1 s on macOS), which accounts for Apache `svn` clustering near 1,000 ms on
those three tasks.*

#### Scalability Profile: `medium` (5,000 files, 100 directories, 100 revisions, 100 modified)

`python3 scripts/bench-vs-svn.py --profile medium --runs 3 --co-runs 2`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (5,000 files, `file://`)* | 4,915.3 ms | **1,811.0 ms** | **0.37×** |
| `checkout` (5,000 files, `svn://`)* | 5,061.6 ms | **1,774.6 ms** | **0.35×** |
| `checkout` (5,000 files, `http://` `gosvn-httpd`)* | 5,420.2 ms | **2,361.5 ms** | **0.44×** |
| `status` (clean, 5,000 files) | 42.9 ms | **24.3 ms** | **0.57×** |
| `status` (100 modified / 5,000 files) | 50.5 ms | **40.2 ms** | **0.80×** |
| `info -R` (5,000 files) | 238.5 ms | **131.0 ms** | **0.55×** |
| `log -l 100` (`file://`) | 22.5 ms | **16.1 ms** | **0.72×** |
| `log -l 100` (`svn://`) | 46.0 ms | **13.9 ms** | **0.30×** |
| `log -l 100` (`http://` `gosvn-httpd`) | 29.1 ms | **19.3 ms** | **0.67×** |
| `diff` (100 modified / 5,000 files) | 98.0 ms | **72.1 ms** | **0.74×** |
| `export` (5,000 files, `file://`) | 1,516.3 ms | **519.8 ms** | **0.34×** |
| `export` (5,000 files, `svn://`) | 1,612.0 ms | **427.3 ms** | **0.27×** |
| `export` (5,000 files, `http://` `gosvn-httpd`) | 1,505.1 ms | **534.6 ms** | **0.36×** |
| `commit` (100 modified, `file://`)* | 993.5 ms | **403.7 ms** | **0.41×** |
| `update` (100 modified, `file://`)* | 995.2 ms | **230.6 ms** | **0.23×** |

#### Scalability Profile: `large` (20,000 files, 200 directories, 200 revisions, 200 modified)

`python3 scripts/bench-vs-svn.py --profile large --runs 2 --co-runs 1`:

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
| `commit` (200 modified, `file://`)* | **982.3 ms** | 1,019.2 ms | 1.04× |
| `update` (200 modified, `file://`)* | 999.1 ms | **358.9 ms** | **0.36×** |

**Scalability takeaways:**
- Pure-Go (`CGO_ENABLED=0`) `gosvn` wins **15 / 15** tasks on `small` (`0.05×`–`0.67×`), **15 / 15** on `medium` (`0.23×`–`0.80×`), and **14 / 15** on `large` (`0.23×`–`0.84×`, with 200-file `commit` at `1.07×`).
- Buffering small (`<= 64 KiB`) incoming pristine deltas in memory for direct `O_CREATE|O_EXCL` installation, plus copy-on-write working file materialization (`clonefile(2)` on macOS APFS, `FICLONE` on Linux Btrfs/XFS) with parallel work-queue batching, brought 20,000-file `checkout` to **`5.92–7.26 s` (`0.35–0.39×`)** and `BenchmarkCheckout10kFiles` to **`1.90 s` / `211 MiB`** (`38.6×` faster than pre-fix `73.3 s`).
- Driving repository directory exports through a `DoUpdate` report with a bounded async writer pool, consolidating `server/dav` `REPORT` FSFS lookups into a cached `UpdateMetaReader`, and streaming `<S:txdelta>` in `radav` cut 20,000-file `export` to **`1.37–1.77 s` (`0.23–0.36×`)** across `file://`, `svn://`, and `http://`.
- Batching SQLite startup pragmas with `cache_size=-16384` and `mmap_size=67108864` plus the lean 8-column pure-BASE `Status` fast path cut 20,000-file clean `status` to **`63.9 ms` (`0.65×`)** and 5,000-file clean `status` to **`24.3 ms` (`0.57×`)**.

- Exposing FSFS `DirEntry.ID` so `repos` `deltaDirs` skips unchanged children in memory without opening both nodes (matching Apache `libsvn_repos/reporter.c:delta_dirs`) cut 20,000-file `update` by **1.8×** (`668.4 ms` → **`358.9 ms`**, **`0.36×`** vs. Apache `svn` and faster than unslept Apache `svn`'s `523 ms`).
- On `bench-vs-svn.py`'s `large` `commit` lane (`1,019.2 ms` vs. `982.3 ms`), the fixture working copy is checked out by Apache `svn` (whose macOS `last_mod_time` precision differs from APFS `UnixMicro()`), causing a one-time 20,000-file SHA-1 + SQLite mtime repair during `gosvn ci`; on a native `gosvn` checkout, 200-file / 20k `commit` completes in **`~603 ms`** vs. unslept Apache `svn`'s `771 ms`.

#### Scaling Diagrams (`Apache svn 1.15.0` vs. `gosvn`)

In every chart below, **x-axis** is testcase size (`500`, `5000`, `20000` files) and **y-axis** is median duration in milliseconds (lower is faster):
- **Series 1 (first line):** Apache `svn 1.15.0`
- **Series 2 (second line):** `gosvn` (`CGO_ENABLED=0`)

```mermaid
xychart-beta
    title "checkout (file://)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 20000
    line [1034.3, 4915.3, 18657.4]
    line [428.6, 1811.0, 7258.5]
```

```mermaid
xychart-beta
    title "checkout (svn://)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 18000
    line [810.6, 5061.6, 17052.9]
    line [199.1, 1774.6, 5918.5]
```

```mermaid
xychart-beta
    title "checkout (http:// gosvn-httpd)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 18000
    line [797.9, 5420.2, 16999.3]
    line [199.9, 2361.5, 6302.9]
```

```mermaid
xychart-beta
    title "export (file://) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 6200
    line [180.2, 1516.3, 5829.6]
    line [54.4, 519.8, 1366.8]
```

```mermaid
xychart-beta
    title "export (svn://) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 5200
    line [182.9, 1612.0, 4826.2]
    line [58.5, 427.3, 1595.1]
```

```mermaid
xychart-beta
    title "export (http:// gosvn-httpd) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 5200
    line [158.3, 1505.1, 4964.1]
    line [60.7, 534.6, 1765.5]
```

```mermaid
xychart-beta
    title "status (clean) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 110
    line [22.3, 42.9, 97.9]
    line [12.2, 24.3, 63.9]
```

```mermaid
xychart-beta
    title "status (modified: 25 / 100 / 200 files) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 120
    line [24.0, 50.5, 106.6]
    line [16.2, 40.2, 84.3]
```

```mermaid
xychart-beta
    title "info -R — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1000
    line [74.4, 238.5, 935.4]
    line [23.4, 131.0, 472.8]
```

```mermaid
xychart-beta
    title "diff (modified: 25 / 100 / 200 files) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 220
    line [34.6, 98.0, 202.0]
    line [21.2, 72.1, 169.1]
```

```mermaid
xychart-beta
    title "commit (file://, 25 / 100 / 200 modified)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1200
    line [1000.2, 993.5, 982.3]
    line [102.7, 403.7, 1019.2]
```

```mermaid
xychart-beta
    title "update (file://, 25 / 100 / 200 modified)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1100
    line [999.3, 995.2, 999.1]
    line [49.9, 230.6, 358.9]
```

```mermaid
xychart-beta
    title "log (file://, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 35
    line [19.8, 22.5, 26.2]
    line [12.5, 16.1, 21.5]
```

```mermaid
xychart-beta
    title "log (svn://, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 60
    line [45.0, 46.0, 51.6]
    line [13.1, 13.9, 16.4]
```

```mermaid
xychart-beta
    title "log (http:// gosvn-httpd, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 45
    line [27.6, 29.1, 36.8]
    line [15.0, 19.3, 23.2]
```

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
