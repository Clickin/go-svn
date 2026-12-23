# Changelog

All notable changes to `go-svn` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
(currently pre-1.0).

## [Unreleased]

## [0.2.2] - 2026-12-23

### Added
- Exported `props.Author` (`"svn:author"`) alongside `props.Date` and `props.Log`, standardizing `svn:*` property constant usage across the repository.
- Shared `internal/editcleanup` helpers (`Abort` and `AbortReport`) bounding editor and reporter teardown to a 5 s detached timeout.
- Streaming file-external installation (`InstallFileExternalReader` / `installPristineReader`) in `wc` so file externals stream through temporary files instead of buffering in RAM.
- Unified `svn 1.15.0`-compatible XML layout writer (`cmd/gosvn/xml.go`) for `--xml` and `--incremental` output across `status`, `log`, `info`, `list`, `proplist`, `propget`, and `diff --summarize`.
- Full-repo uncapped `golangci-lint` across Linux, macOS, and Windows in CI, with `modernize`, `fatcontext`, `bidichk`, and `mirror` enabled plus `js/wasm` (`-tags gosvn_no_modernc`) cross-compilation.

### Changed
- Eliminated N+1 SQLite queries in `wc.Database.Status` via per-walk caching of subtree `Info`, `WC_LOCK` rows, and parsed `svn:ignore`/`svn:global-ignores` patterns, and lazily parsed default `global-ignores` via `sync.OnceValue`.
- Coalesced `client.MergeinfoLogDepth` into a single descending `Log` range RPC instead of `O(R)` separate RA sessions, cached nested external `*wc.Database` handles in `client.Status`, replaced `addSubtreeMergeinfo`'s disk status walk with SQLite-only `WalkInfo`, and streamed/spilled `client.Cat` via `spillbuf.Buffer`.
- Streamed non-delta `repos.Dump` fulltexts directly from `fs.Root`, staged delta dumps via `spillbuf.Buffer`, streamed `repos.Load` checksum verification, and replaced upfront `Content-length` allocations in `readDumpRecord` with incremental growth above 64 KiB.
- Added positive-only bcrypt verification coalescing/LRU caching in `server/userdb.HTPasswdFile`, coalesced concurrent `server/dav` `activities.d` sweeps, preloaded disk `AuthzFile` in `parentIndex`, pooled/capped repository-backed `^/` config and authz reads at 16 MiB, and pooled 64 KiB FNV-1a-32x4 buffers in `fs/fsfs`.
- Streamed `radav` `GetMergeinfo` and `GetInheritedProps` reports, bounded `repos.Log` ascending traversal memory to `O(Limit)` via a ring buffer, and modernized Go 1.26 idioms across the codebase.

### Fixed
- **Subversion 1.15.0 CLI & client parity:** fixed swapped `%d`/`%D` keyword date formats and added `%H`/`%I`; expanded `^/` repository-relative targets across all CLI commands; defaulted `Client.Cat` operative revision to the peg revision; excluded branch-creation revisions from `mergeinfo --show-revs=eligible` and reported subtree mergeinfo with `-R`; refused `merge --reintegrate` when operative target revisions are missing and listed all missing ranges per subtree; compared local-copy replacements (files and directories) against `BASE` in `diff`; cleared `ACTUAL_NODE.properties` to `NULL` when `SetProperty` restores base properties; and wrote patch rejects for missing directories to the closest existing parent.
- **Security & bounds hardening:** bounded WebDAV control/REPORT XML decoding and propagated `413 MaxBytesError`, bounded `radav` `MERGE`/`LOCK` XML responses, validated DAV lock tokens and rejected query/fragment components in `radav.Session.Reparent`, bounded `rasvn` wire responses (128 MiB), `repos` report spill disk usage (256 MiB), `svn/skel` node count, `svn/hashfile` record/byte limits, `fs/fsfs` pack manifest/lock reads, and `client/patch` stream/compressed binary payloads.
- **Correctness & panic safety:** fixed `ra/inmem` `GetLocks` cross-directory prefix filtering and `Session.revision`/`Reparent` data races, fixed `mergeinfo.ToRevs` `math.MaxInt64` overflow, guarded `nil` callbacks/entries/documents across `client`, `wc`, `delta`, and `internal/svnutf`, propagated `WC_LOCK`/SQLite/vacuum errors, and expanded `ctx.Err()` cancellation checks across walks and protocol loops.

## [0.2.1] - 2026-12-22

### Added
- Listener-scoped `Server.BaseContext` hook on `server/svnproto.Server` for propagating parent contexts and cancellation into accepted `svn://` connections.
- Exported `svn.EntryUUID`, `svn.EntryCommittedRev`, `svn.EntryCommittedDate`, and `svn.EntryLastAuthor` property constants.
- Shared `internal/spillbuf` package staging payloads up to 256 KiB in pooled memory before spilling to temporary files with concurrent `io.NewSectionReader` readers.

### Changed
- Eliminated `4 × N` SQLite N+1 round-trips in `wc.Database.Status` and `WalkInfo` via a single `LEFT JOIN` subtree query across `NODES_CURRENT`, `NODES_BASE`, `ACTUAL_NODE`, and `LOCK`, backed by cached prepared statements and pre-parsed repository root URLs.
- Added an LRU delta-base link cache (`repBases`), `singleflight` coalescing on `cache.repos` and `filesystem.deltas`, and `io.NewSectionReader` (`pread`) + pooled 4 KiB `bufio.Reader`s for seek-free representation headers in `fs/fsfs`.
- Unified memory-first (`<= 256 KiB`) staging across `server/dav` (`PUT` payloads and `dav-source-*` base files), `radav` commit deltas and skelta prefetches, and `client.Export` (skipping redundant `Stat` round-trips when `svn:keywords` is unset or `svn:entry:*` properties are present).
- Added a direct `io.Copy` passthrough when EOL/keyword translation is inactive and pooled 32 KiB `bufio.Reader`/`bufio.Writer` instances in `props.Translate`.
- Streamed unified/git patch inputs in `client.Patch`, rotated 3 `bytes.Buffer`s without `mainText` aliasing in `client.Blame`, reused a single `[]snake` buffer across recursive Myers `midpoint` calls, switched `rasvn` wire encoding to `AvailableBuffer()` + `strconv.Append*`, coalesced `timedConn` read/write deadline updates in `server/svnproto`, and pooled config/group read buffers for zero-allocation SHA-256 cache hits.

### Fixed
- Enforced `os.Root` symlink containment during `client.Export` so symlinks in exported trees or externals cannot write outside the destination directory.
- Bounded `radav` per-origin authentication state (`maxAuthStates = 256`) with a fixed 64-stripe mutex array, added throttled 24h TTL sweeps of abandoned `dav/activities.d` files and orphaned FSFS transactions, and propagated `context.Context` cancellation into 3-way merges (`wc` updates and `client.Merge`).
- Resolved all GitHub CodeQL XSS, open-redirect, integer-bounds, and path-taint alerts across `server/dav`, `cmd/gosvn-httpd`, `fs/fsfs`, and `wc`, guarded `server/svnproto.Server.Shutdown` waiter goroutines with `recover()`, and refactored `gosvn-httpd` location loading to return structured errors instead of calling `log.Fatal`.

## [0.2.0] - 2026-12-22

### Added
- Built-in pure-Go `svn+ssh://` transport (`rasvn.NewSSHTunnel`, `rasvn.SSHTunnelOptions`, `-tags gosvn_no_ssh`) powered by `golang.org/x/crypto/ssh` by default when `$SVN_SSH` and `[tunnels] ssh` are unset, supporting `known_hosts` verification, `SSH_AUTH_SOCK` agents, `~/.ssh/id_*` private keys, password / `keyboard-interactive` authentication, and `[tunnels] ssh = builtin`.
- SSH host-key trust caching and interactive prompts via `auth.SSHServerTrust` (`svn.ssh.server`) and `auth.Prompt.SSHServerTrust` (failing closed on unknown keys when non-interactive and always failing closed on `known_hosts` key mismatches or revocations).
- Exported `auth.SSLTrust*` server certificate verification failure bitmasks.
- Optional in-process repository hook dispatch via `repos.Repository.WithHookRunner` (`repos.HookFunc`).
- Streaming `Action.OpenContent` reader callback for `client.Mucc` and streaming file imports in `client.Import`.
- Shared generic cost-bounded LRU + `singleflight` cache shard (`internal/flightlru`), quote-aware command tokenizer (`internal/cmdsplit`), and link-time version metadata (`internal/buildinfo`, `--version` across `gosvn`, `gosvnsync`, `gosvnserve`, and `gosvn-httpd`).
- Automated multi-platform GoReleaser release pipeline (`.goreleaser.yml` and `.github/workflows/release.yml`) publishing `CGO_ENABLED=0` archives and SHA-256 checksums for `linux`, `darwin`, and `windows` (`amd64` and `arm64`).

### Changed
- Working-copy commits (`wc.Commit` / `wc.CommitTargets`) now stream base checksums and stage detranslated working files to `.svn/tmp` instead of buffering all modified files in memory simultaneously.
- Pooled `zlib` readers, writers, and buffers across `delta` (`svndiff1`) and `fs/fsfs` packed revprops, with exact-size preallocated window buffers and stack-allocated window headers.
- Added `singleflight` cache-miss coalescing to `fs/fsfs` L2P index headers/pages, block reads, pack manifests, node properties, directories, and fulltexts, and cached parsed Apache group files in `gosvn-httpd`.
- Raised default `radav` HTTP `MaxIdleConnsPerHost` to match concurrent skelta prefetch workers and unlocked `wc.Database` statement-cache mutexes across `PrepareContext`.
- Detached post-commit, post-revprop-change, post-lock, and post-unlock hook execution from caller request cancellation via bounded `context.WithoutCancel` timeouts.
- Standardized repository-wide formatting with `gofumpt` and `gci` (`make format-check`).

### Fixed
- Added `recover()` containment and guaranteed pipe/channel completion across background streaming goroutines in `server/dav`, `radav`, `rasvn`, `fs/fsfs`, `wc`, `client`, and `cmd/gosvnserve`.
- Prevented caller slice mutation and length-mismatch panics in `wc` merge conflict marker recording, empty-name prefix bugs in `server/authz`, and untrusted wire error-code `int32` overflows in `rasvn` and `radav`.
- Replaced `config.New()` template parse panics with `sync.OnceValues` pre-parsed document cloning and hardened external tunnel process cleanup (`WaitDelay`, capped stderr).

## [0.1.0]

### Added
- Pure-Go Subversion client library (`client`), protocol-neutral repository access (`ra`), working-copy engine (`wc`), FSFS storage (`fs/fsfs`), repository coordination (`repos`), and mirroring (`svnsync`).
- Three repository-access backends: `ra/ralocal` (`file://`), `rasvn` (`svn://`, `svn+ssh://`), and `radav` (`http://`, `https://` WebDAV/DeltaV HTTPv2).
- Four CLI and server binaries: `cmd/gosvn`, `cmd/gosvnsync`, `cmd/gosvnserve`, and `cmd/gosvn-httpd`.
- WC-NG format 31 read/write support and format 32 read-only / upgrade support.
- Custom `database/sql` driver support for `rep-cache.db` and `gosvn_no_modernc` build tag.
- Shared intrusive LRU FSFS read caches and pooled DAV XML response buffers.
- Component architecture diagram (`docs/architecture.svg`).

### Changed
- **Breaking for library embedders**: `ra.Open` sessions no longer load user configuration or register a disk auth provider automatically. Call `cfg, err := config.Load("")` and pass `&ra.Callbacks{Config: cfg, Auth: auth.NewCommandLineBaton(cfg, false)}` to opt into CLI defaults. `DisableDiskCache` is deprecated and ignored.
- For `svn://`, auth providers now receive Apache's scoped `<svn://host:port> server realm` (including port 3690 when omitted).

[Unreleased]: https://github.com/otuschhoff/go-svn/compare/v0.2.2...HEAD
[0.2.2]: https://github.com/otuschhoff/go-svn/compare/v0.2.1...v0.2.2
[0.2.1]: https://github.com/otuschhoff/go-svn/compare/v0.2.0...v0.2.1
[0.2.0]: https://github.com/otuschhoff/go-svn/releases/tag/v0.2.0
