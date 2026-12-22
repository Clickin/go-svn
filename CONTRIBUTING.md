# Contributing to go-svn

Thank you for your interest in contributing to `go-svn`.

## Prerequisites

- **Go toolchain**: Use the newest patch release of one minor Go version below the latest stable Go release. For example, when Go 1.27 is the latest stable release, use Go 1.26 with the newest available 1.26 patch. This policy keeps CI, development, and releases on the most recently patched supported toolchain while retaining compatibility with the preceding minor release.
- **Minimum project Go version**: Keep `go` in `go.mod` and the CI build matrix compatible with the policy above. Contributors do not need to install every supported patch; `make check` must pass with the newest patch of the selected minor release.
- **Optional for integration tests**: Apache Subversion (`svn`, `svnadmin`, `svnserve`) and Apache HTTP Server with `mod_dav_svn`.
- **Optional for full linting**: `staticcheck`, `govulncheck`, and `golangci-lint` (v2).

When a newer Go release becomes stable, update the toolchain policy and CI references in the same change. Prefer the newest patch for the selected minor release; do not upgrade only the patch of an older unsupported minor.

## Development Workflow

1. Fork the repository and create a topic branch from `main`.
2. Make focused, well-tested changes that preserve wire and on-disk compatibility with Apache Subversion.
3. Run the local verification checks before opening a pull request:

```sh
# Format check, pure-Go build, go vet, and unit tests
make check

# Race detector (requires cgo)
make race

# Static analysis and vulnerability scan
make lint

# Build without modernc.org/sqlite default driver
CGO_ENABLED=0 go build -tags gosvn_no_modernc ./...
```

### Integration Tests & Fuzzing

If you modify wire protocols, FSFS storage, working-copy behavior, or servers, run the relevant extended suites:

```sh
# Integration tests (requires Apache svn/svnserve/mod_dav_svn)
make integration

# Quick local fuzz pass across all targets
FUZZTIME=10s make fuzz

# Benchmarks
make benchmark
```

## Coding Guidelines

- Keep runtime dependencies minimal and pure Go (`CGO_ENABLED=0`).
- Accept `context.Context` on I/O and repository operations; stream large payloads via `io.Reader`/`io.Writer` and `delta.Editor` rather than buffering whole files in memory.
- Follow the formatting and linter rules in [`.golangci.yml`](.golangci.yml) (`gofumpt`, `gci`, `errorlint`, `wrapcheck`, etc.).
- When citing Apache Subversion behavior, include the version and source reference (e.g. `Apache Subversion 1.15.0 subversion/libsvn_repos/fs-wrap.c`).

### Error Handling

Our goal is clean, idiomatic Go errors with minimal heap overhead and accurate Subversion diagnostics. Follow this three-tier hierarchy:

1. **Zero allocations (hot paths, expected errors, and internal propagation):**
   - **Pass through directly:** Return errors from other `go-svn` packages (`svn`, `fs`, `wc`, `ra`, `repos`, `delta`, etc.), `ctx.Err()`, `io.EOF`, and caller-supplied `io.Reader`/`io.Writer`/`delta.Editor` callbacks directly when you have no new context to add. Avoid redundant re-wrapping across internal layers.
   - **Prefer sentinels and bare `svn.Code` over static `fmt.Errorf`:** Never use `fmt.Errorf("static message")` with no format verbs. Use package-level `var errX = errors.New("...")` sentinels (especially in parsers, decoders, and hot loops) or return a bare `svn.Code` (e.g. `svn.ErrFSNotFound`) for zero-allocation error paths.
2. **One allocation, lazy formatting (SVN domain errors with detail):**
   - When a failure maps to an Apache Subversion error code and needs a custom message or wrapped cause, prefer `svn.NewError(code, msg)` or `svn.Wrap(code, msg, err)` over `fmt.Errorf("%w: ...", svn.ErrCode)`. `svn.Error` preserves wire/CLI messages, avoids eager string formatting when callers only check `errors.Is`/`svn.ErrorCode`, and exposes causes via `Unwrap()`.
3. **Standard `fmt.Errorf("<operation>: %w", err)` (real external boundaries):**
   - Use standard `fmt.Errorf` with `%w` when crossing OS, filesystem, network, SQL, compression, or third-party boundaries where dynamic context (paths, offsets, keys) genuinely helps diagnose failures.

Additional rules:

- **Avoid custom `fmt.Formatter` (`%+v`) error wrappers:** Production paths (`slog`, CLI output, and DAV/`svn://` encoders) use `.Error()` / `%v`, not `%+v`. Do not introduce wrapper types that only hide context behind `%+v` or exist solely to satisfy `wrapcheck`.
- **Linter alignment:** [`.golangci.yml`](.golangci.yml) configures `wrapcheck` to ignore internal `github.com/otuschhoff/go-svn/*` packages, `.Err()`, streaming `io`/`bufio` helpers, and pass-through editor/I/O interfaces so you never need boilerplate wrappers or `//nolint:wrapcheck` comments on clean pass-through code.

## Pull Requests

- **Start with the objective:** Every pull request must open with a clear statement of the objective it is trying to achieve. It can be as short or as detailed as appropriate, as long as reviewers can verify the code changes against that stated objective. Examples include:
  - **Maintainability:** structural improvements and clearer separation of responsibilities.
  - **Code quality:** eliminating duplication, improving naming, formatting/syntax, replacing magic numbers or strings, and avoiding small functions with little or no value-add.
  - **Testability:** making behavior easier to isolate, test, and verify deterministically.
  - **Performance:** reducing CPU usage, RSS, heap allocations, GC pressure, or adding targeted caching/pooling.
  - **Scalability:** improving concurrency, request coalescing, caching, or bounded queueing.
  - **Modernization:** adopting current Go language and standard-library idioms.
  - **Security:** hardening input validation, boundaries, auth, or dependency posture.
  - **Cleaner lifecycle:** better `context.Context` propagation, cancellation, timeouts, and resource cleanup.
- Keep pull requests scoped to a single feature, bug fix, or refactor.
- Prefer fewer than 100 touched files and fewer than 500 changed lines per pull request. Large feature or cleanup work should be split into reviewable stages that can pass CI independently.
- GitHub limits the patch API used by diff-only lint and review automation to about 300 changed files. Keeping PRs below 100 files avoids this limit with substantial margin. A larger patch can prevent the pull-request diff from being fetched for lint or security review and is therefore slower and harder to validate. This is a platform constraint for automation, not a merge-size rule.
- Include tests that would fail without your change, and verify `make check` passes.
- Document user-facing or embedder-facing changes in `README.md`, `docs/`, and `CHANGELOG.md`.

## License

By contributing to `go-svn`, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
