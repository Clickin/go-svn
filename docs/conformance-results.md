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
| `checkout` (5,000 files, `file://`)* | 4,857.0 ms | **5,047.6 ms** | **1.04×** |
| `checkout` (5,000 files, `svn://`)* | 4,642.9 ms | **3,880.9 ms** | **0.84×** |
| `status` (clean, 5,000 files) | **41.6 ms** | 61.2 ms | 1.47× |
| `status` (100 modified / 5,000 files) | **44.5 ms** | 71.0 ms | 1.59× |
| `info -R` (5,000 files) | 231.7 ms | **223.8 ms** | **0.97×** |
| `log -l 100` (`file://`) | 20.3 ms | **15.6 ms** | **0.77×** |
| `log -l 100` (`svn://`) | 47.1 ms | **14.2 ms** | **0.30×** |
| `diff` (100 modified files) | **84.8 ms** | 99.0 ms | 1.17× |
| `export` (5,000 files, `file://`) | **1,420.1 ms** | 2,253.2 ms | 1.59× |
| `export` (5,000 files, `svn://`) | 1,329.9 ms | **1,202.2 ms** | **0.90×** |
| `commit` (100 modified, `file://`)* | 986.7 ms | **826.9 ms** | **0.84×** |
| `update` (100 modified, `file://`)* | 1,000.1 ms | **658.8 ms** | **0.66×** |

**Scalability takeaways:**
- Fixing the flipped recursive CTE join (`CROSS JOIN` + `t.kind='dir'`) in `wc/update_editor.go`, batching `RunWorkQueue`, enabling `fsfs.DefaultCacheConfig()` (16 MiB) on `ra/ralocal` `file://` sessions, moving `installCommittedPristines` inside `finalizeCommittedMetadata`'s SQLite transaction, and batching `saveFileInfo` updates during writable `Status` walks cut 5,000-file `checkout` by **4.7×–5.7×** (`22.3 s` → `3.88 s` on `svn://`) and 100-file `commit` by **3.4×** (`2.84 s` → `0.83 s`).
- **7 of 12** 5,000-file tasks now beat native C Apache `svn 1.15.0` (`svn:// checkout`, `commit`, `update`, `info -R`, `file://`/`svn:// log`, `svn:// export`), `file:// checkout` (`1.04×`) and `diff` (`1.17×`) are at parity, and only `file:// export` (`1.59×`) and `status` (`1.47×`–`1.59×`) remain modestly slower.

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
| `wc` | `BenchmarkCheckout10kFiles` | 6.75 s | — | 928 MiB | 5,325,446 | **10.9× faster** vs pre-fix (`73.3 s` → `6.75 s`), **1.6× faster** than 2026-09-07 (`11.1 s`) |
