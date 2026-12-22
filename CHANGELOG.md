# Changelog

All notable changes to `go-svn` will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html)
(currently pre-1.0).

## [Unreleased]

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

[Unreleased]: https://github.com/otuschhoff/go-svn/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/otuschhoff/go-svn/releases/tag/v0.2.0
