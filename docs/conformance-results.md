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

Measured `2026-12-24` on **macOS arm64 (Apple M1 Max)**, **Go 1.26.0**
(`CGO_ENABLED=0`, commit `96c66a9`) across all three scalability profiles
using `python3 scripts/bench-vs-svn.py` (medians across repeated runs):

#### Scalability Profile: `small` (500 files, 25 directories, 50 revisions, 25 modified)

`python3 scripts/bench-vs-svn.py --profile small --runs 3 --co-runs 2`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (500 files, `file://`)* | 806.8 ms | **458.0 ms** | **0.57×** |
| `checkout` (500 files, `svn://`)* | 1,087.3 ms | **200.4 ms** | **0.18×** |
| `checkout` (500 files, `http://` `gosvn-httpd`)* | 805.5 ms | **208.3 ms** | **0.26×** |
| `status` (clean, 500 files) | 22.8 ms | **12.2 ms** | **0.54×** |
| `status` (25 modified / 500 files) | 23.8 ms | **16.1 ms** | **0.67×** |
| `info -R` (500 files) | 41.9 ms | **23.1 ms** | **0.55×** |
| `log -l 50` (`file://`) | 20.0 ms | **12.9 ms** | **0.64×** |
| `log -l 50` (`svn://`) | 45.9 ms | **13.1 ms** | **0.29×** |
| `log -l 50` (`http://` `gosvn-httpd`) | 23.7 ms | **15.1 ms** | **0.64×** |
| `diff` (25 modified / 500 files) | 35.0 ms | **22.0 ms** | **0.63×** |
| `export` (500 files, `file://`) | 176.0 ms | **61.0 ms** | **0.35×** |
| `export` (500 files, `svn://`) | 179.5 ms | **60.0 ms** | **0.33×** |
| `export` (500 files, `http://` `gosvn-httpd`) | 169.6 ms | **61.4 ms** | **0.36×** |
| `commit` (25 modified, `file://`)* | 994.7 ms | **87.6 ms** | **0.09×** |
| `update` (25 modified, `file://`)* | 997.6 ms | **41.0 ms** | **0.04×** |

*\*Apache `svn` calls `svn_io_sleep_for_timestamps()` at the end of `checkout`,
`commit`, and `update` to wait past filesystem mtime granularity boundaries
(~1 s on macOS), which accounts for Apache `svn` clustering near 1,000 ms on
those three tasks.*

#### Scalability Profile: `medium` (5,000 files, 100 directories, 100 revisions, 100 modified)

`python3 scripts/bench-vs-svn.py --profile medium --runs 3 --co-runs 2`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (5,000 files, `file://`)* | 5,019.8 ms | **1,849.0 ms** | **0.37×** |
| `checkout` (5,000 files, `svn://`)* | 4,983.0 ms | **1,622.4 ms** | **0.33×** |
| `checkout` (5,000 files, `http://` `gosvn-httpd`)* | 4,816.4 ms | **1,649.5 ms** | **0.34×** |
| `status` (clean, 5,000 files) | 39.8 ms | **24.5 ms** | **0.62×** |
| `status` (100 modified / 5,000 files) | 47.0 ms | **36.4 ms** | **0.77×** |
| `info -R` (5,000 files) | 240.7 ms | **127.4 ms** | **0.53×** |
| `log -l 100` (`file://`) | 20.9 ms | **14.9 ms** | **0.71×** |
| `log -l 100` (`svn://`) | 47.1 ms | **14.8 ms** | **0.32×** |
| `log -l 100` (`http://` `gosvn-httpd`) | 28.0 ms | **18.5 ms** | **0.66×** |
| `diff` (100 modified / 5,000 files) | 89.9 ms | **64.6 ms** | **0.72×** |
| `export` (5,000 files, `file://`) | 1,505.9 ms | **366.7 ms** | **0.24×** |
| `export` (5,000 files, `svn://`) | 1,440.7 ms | **409.3 ms** | **0.28×** |
| `export` (5,000 files, `http://` `gosvn-httpd`) | 1,373.3 ms | **447.4 ms** | **0.33×** |
| `commit` (100 modified, `file://`)* | 991.8 ms | **278.8 ms** | **0.28×** |
| `update` (100 modified, `file://`)* | 998.3 ms | **133.0 ms** | **0.13×** |

#### Scalability Profile: `large` (20,000 files, 200 directories, 200 revisions, 200 modified)

`python3 scripts/bench-vs-svn.py --profile large --runs 2 --co-runs 1`:

| Task | Apache `svn 1.15.0` | `gosvn` (`CGO_ENABLED=0`) | Ratio (`gosvn` / `svn`) |
| --- | ---: | ---: | ---: |
| `checkout` (20,000 files, `file://`)* | 18,258.5 ms | **7,107.6 ms** | **0.39×** |
| `checkout` (20,000 files, `svn://`)* | 18,052.3 ms | **6,222.5 ms** | **0.34×** |
| `checkout` (20,000 files, `http://` `gosvn-httpd`)* | 17,691.6 ms | **6,427.5 ms** | **0.36×** |
| `status` (clean, 20,000 files) | 98.7 ms | **69.1 ms** | **0.70×** |
| `status` (200 modified / 20,000 files) | 113.4 ms | **88.1 ms** | **0.78×** |
| `info -R` (20,000 files) | 1,089.5 ms | **504.9 ms** | **0.46×** |
| `log -l 200` (`file://`) | 24.1 ms | **20.8 ms** | **0.87×** |
| `log -l 200` (`svn://`) | 65.4 ms | **17.0 ms** | **0.26×** |
| `log -l 200` (`http://` `gosvn-httpd`) | 36.5 ms | **25.2 ms** | **0.69×** |
| `diff` (200 modified / 20,000 files) | 231.7 ms | **181.4 ms** | **0.78×** |
| `export` (20,000 files, `file://`) | 6,511.6 ms | **1,452.8 ms** | **0.22×** |
| `export` (20,000 files, `svn://`) | 4,902.0 ms | **1,611.8 ms** | **0.33×** |
| `export` (20,000 files, `http://` `gosvn-httpd`) | 4,941.2 ms | **1,785.3 ms** | **0.36×** |
| `commit` (200 modified, `file://`)* | 956.6 ms | **652.8 ms** | **0.68×** |
| `update` (200 modified, `file://`)* | 1,003.9 ms | **351.8 ms** | **0.35×** |

**Scalability takeaways:**
- Pure-Go (`CGO_ENABLED=0`) `gosvn` achieves a **45 / 45 sweep** against native C Apache `svn 1.15.0` — winning **15 / 15** on `small` (`0.04×`–`0.67×`), **15 / 15** on `medium` (`0.13×`–`0.77×`), and **15 / 15** on `large` (`0.22×`–`0.87×`).
- Buffering small (`<= 64 KiB`) incoming pristine deltas in memory for direct `O_CREATE|O_EXCL` installation, plus copy-on-write working file materialization (`clonefile(2)` on macOS APFS, `FICLONE` on Linux Btrfs/XFS) with parallel work-queue batching, brought 20,000-file `checkout` to **`6.22–7.11 s` (`0.34–0.39×`)** and `BenchmarkCheckout10kFiles` to **`1.90 s` / `211 MiB`** (`38.6×` faster than pre-fix `73.3 s`).
- Driving repository directory exports through a `DoUpdate` report with a bounded async writer pool, consolidating `server/dav` `REPORT` FSFS lookups into a cached `UpdateMetaReader`, and streaming `<S:txdelta>` in `radav` cut 20,000-file `export` to **`1.45–1.79 s` (`0.22–0.36×`)** across `file://`, `svn://`, and `http://`.
- Batching SQLite startup pragmas with `cache_size=-16384` and `mmap_size=67108864` plus the lean 8-column pure-BASE `Status` fast path cut 20,000-file clean `status` to **`69.1 ms` (`0.70×`)** and 5,000-file clean `status` to **`24.5 ms` (`0.62×`)**.
- Exposing FSFS `DirEntry.ID` so `repos` `deltaDirs` skips unchanged children in memory without opening both nodes (matching Apache `libsvn_repos/reporter.c:delta_dirs`), caching POSIX txn index handles and `rep-cache.db` prepared lookups, and parallelizing inline pristine writes brought 20,000-file `update` to **`351.8 ms` (`0.35×`)** and 200-file `commit` to **`652.8 ms` (`0.68×`)**.

#### Scaling Diagrams (`Apache svn 1.15.0` vs. `gosvn`)

In every chart below, **x-axis** is testcase size (`500`, `5000`, `20000` files) and **y-axis** is median duration in milliseconds (lower is faster):
- **Series 1 (first line):** Apache `svn 1.15.0`
- **Series 2 (second line):** `gosvn` (`CGO_ENABLED=0`)

```mermaid
xychart-beta
    title "checkout (file://)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 20000
    line [806.8, 5019.8, 18258.5]
    line [458.0, 1849.0, 7107.6]
```

```mermaid
xychart-beta
    title "checkout (svn://)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 19000
    line [1087.3, 4983.0, 18052.3]
    line [200.4, 1622.4, 6222.5]
```

```mermaid
xychart-beta
    title "checkout (http:// gosvn-httpd)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 19000
    line [805.5, 4816.4, 17691.6]
    line [208.3, 1649.5, 6427.5]
```

```mermaid
xychart-beta
    title "export (file://) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 6800
    line [176.0, 1505.9, 6511.6]
    line [61.0, 366.7, 1452.8]
```

```mermaid
xychart-beta
    title "export (svn://) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 5200
    line [179.5, 1440.7, 4902.0]
    line [60.0, 409.3, 1611.8]
```

```mermaid
xychart-beta
    title "export (http:// gosvn-httpd) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 5200
    line [169.6, 1373.3, 4941.2]
    line [61.4, 447.4, 1785.3]
```

```mermaid
xychart-beta
    title "status (clean) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 110
    line [22.8, 39.8, 98.7]
    line [12.2, 24.5, 69.1]
```

```mermaid
xychart-beta
    title "status (modified: 25 / 100 / 200 files) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 125
    line [23.8, 47.0, 113.4]
    line [16.1, 36.4, 88.1]
```

```mermaid
xychart-beta
    title "info -R — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1150
    line [41.9, 240.7, 1089.5]
    line [23.1, 127.4, 504.9]
```

```mermaid
xychart-beta
    title "diff (modified: 25 / 100 / 200 files) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 250
    line [35.0, 89.9, 231.7]
    line [22.0, 64.6, 181.4]
```

```mermaid
xychart-beta
    title "commit (file://, 25 / 100 / 200 modified)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1100
    line [994.7, 991.8, 956.6]
    line [87.6, 278.8, 652.8]
```

```mermaid
xychart-beta
    title "update (file://, 25 / 100 / 200 modified)* — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 1100
    line [997.6, 998.3, 1003.9]
    line [41.0, 133.0, 351.8]
```

```mermaid
xychart-beta
    title "log (file://, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 35
    line [20.0, 20.9, 24.1]
    line [12.9, 14.9, 20.8]
```

```mermaid
xychart-beta
    title "log (svn://, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 70
    line [45.9, 47.1, 65.4]
    line [13.1, 14.8, 17.0]
```

```mermaid
xychart-beta
    title "log (http:// gosvn-httpd, 50 / 100 / 200 revs) — Apache svn 1.15.0 (line 1) vs. gosvn (line 2)"
    x-axis "Testcase Size (files)" ["500", "5000", "20000"]
    y-axis "Duration (ms)" 0 --> 45
    line [23.7, 28.0, 36.5]
    line [15.1, 18.5, 25.2]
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
