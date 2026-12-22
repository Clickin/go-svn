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

Our goal is clean, idiomatic Go errors with minimal heap overhead and accurate Subversion diagnostics:

- **Propagate internal and sentinel errors directly (zero allocations):** Return errors from other `go-svn` packages (`svn`, `fs`, `wc`, `ra`, `repos`, `delta`, etc.), `ctx.Err()`, `io.EOF`, and caller-supplied `io.Reader`/`io.Writer`/`delta.Editor` callbacks directly when you have no new context to add. Avoid redundant re-wrapping across internal layers.
- **Wrap at real external boundaries:** Use standard `fmt.Errorf("<operation>: %w", err)` when crossing OS, filesystem, network, SQL, or third-party boundaries where the added context helps operators or callers diagnose the failure.
- **Use `svn.Error` and `svn.Wrap` for Subversion protocol/CLI diagnostics:** When a failure maps to an Apache Subversion error code, use `svn.Code`, `svn.NewError`, or `svn.Wrap(code, msg, err)` so callers can inspect codes via `errors.Is`/`errors.As` and `svn.ErrorCode` without altering wire or CLI messages.
- **Avoid custom `fmt.Formatter` (`%+v`) error wrappers:** Production paths (`slog`, CLI output, and DAV/`svn://` encoders) use `.Error()` / `%v`, not `%+v`. Do not introduce wrapper types that only hide context behind `%+v` or exist solely to satisfy `wrapcheck`.
- **Linter alignment:** `.golangci.yml` configures `wrapcheck` to ignore internal `github.com/otuschhoff/go-svn/*` packages, `.Err()`, streaming `io`/`bufio` helpers, and pass-through editor/I/O interfaces so you never need boilerplate wrappers or `//nolint:wrapcheck` comments on clean pass-through code.

## Pull Requests

- Keep pull requests scoped to a single feature, bug fix, or refactor.
- Prefer fewer than 100 touched files and fewer than 500 changed lines per pull request. Large feature or cleanup work should be split into reviewable stages that can pass CI independently.
- GitHub limits the patch API used by diff-only lint and review automation to about 300 changed files. Keeping PRs below 100 files avoids this limit with substantial margin. A larger patch can prevent the pull-request diff from being fetched for lint or security review and is therefore slower and harder to validate. This is a platform constraint for automation, not a merge-size rule.
- Include tests that would fail without your change, and verify `make check` passes.
- Document user-facing or embedder-facing changes in `README.md`, `docs/`, and `CHANGELOG.md`.

## License

By contributing to `go-svn`, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
