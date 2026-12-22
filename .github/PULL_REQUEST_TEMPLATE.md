## Objective

<!-- Required: State the objective this PR tries to achieve (as short or long as needed) so the code changes can be verified against it — e.g. bug fix, feature, Apache SVN compatibility/interop, maintainability, code quality, testability, performance (CPU/RSS/heap/GC), scalability (concurrency/coalescing/caching), modernization, security, cleaner lifecycle (context/cleanup), portability, observability, or documentation/tooling. -->

## Summary

<!-- Briefly describe what this PR changes, how it meets the objective, and any exported API changes. -->

## Related Issues

<!-- Closes #123 -->

## Verification

- [ ] `make check` (`gofmt`, `CGO_ENABLED=0` build, `go vet`, unit tests)
- [ ] `make race` (where applicable)
- [ ] `make lint` / `golangci-lint`
- [ ] Added or updated tests covering the change
- [ ] Updated `README.md`, `docs/`, or `CHANGELOG.md` (if user- or embedder-facing)
