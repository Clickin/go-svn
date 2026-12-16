# AT-01: Apache cmdline acceptance tests

From the repository root, with Docker, Go and a clean Apache Subversion 1.15.0 source tree:

```sh
./scripts/acceptance/run.sh
```

Set `SVN_SRC` to the source tree (required). To run a subset, pass suite stems, e.g. `./scripts/acceptance/run.sh basic update`. This lives alongside `scripts/fixtures` because it builds and drives external tools, not because the Apache sources are Go test data.

The script prints its fresh `$TMPDIR/gosvn-accept.*` directory. It contains `apache.tsv`, `go.tsv`, `results.diff`, a grouped `comparison.tsv`, the Linux test executable and full `apache-*.log` and `go-*.log` command traces. The logs contain the suite's dummy credentials. A completed comparison exits zero even with gaps. Server startup failures, aborted suites and missing results (checked against `--list`) are harness failures.

The Docker build copies the read-only source and builds the CLI, svnserve and C helpers together. The host cross-compiles just the integration test executable with CGO disabled. Both servers and all clients run inside the same network-isolated container, using loopback, nondefault ports and a fresh writable cmdline copy per server and suite. Four jobs can run concurrently; tests within each file run serially. No repository is mounted.

**Setup exception:** Apache normally imports the pristine Greek and Trojan trees over the selected transport before test 1. Without `commit`, this aborts every file. The runner changes only that fixture import destination in both disposable copies to `file://`. It does not redirect any test commits. As in upstream, some tests only exercise the client or use local admin tools. A pass is not necessarily evidence that a particular server operation ran.
