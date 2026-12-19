#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
out=$(mktemp -d "${TMPDIR:-/tmp}/gosvn-jsvn.XXXXXXXX")
echo "Results: $out"
image=gosvn-jsvn:1.10.13
if ! docker image inspect "$image" >/dev/null 2>&1; then
    mkdir "$out/build"
    curl -fsSL https://svnkit.com/com.tmatesoft.svn_1.10.13.standalone.zip -o "$out/build/svnkit.zip"
    docker build --load -t "$image" -f scripts/svnkit/Dockerfile "$out/build"
fi
GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' "$image") CGO_ENABLED=0 \
    go build -o "$out/" ./cmd/gosvnserve ./cmd/gosvn-httpd
run() {
    docker run --rm --network none --user "$(id -u):$(id -g)" -e HOME=/tmp \
        -v "$out:/out" -v "$PWD/scripts/svnkit:/lane:ro" "$image" "$@"
}
if [ "${1:-}" = --probe ]; then
    for server in /bin-svn/svnserve /out/gosvnserve; do
        log=$out/${server##*/}.log
        run sh /lane/probe.sh "$server" >"$log" 2>&1 || test "$?" = 1
        grep -E '^(PASS|FAIL):' "$log" > "$log.results"
        test "$(wc -l < "$log.results")" -eq 10
    done
    diff -u "$out/svnserve.log.results" "$out/gosvnserve.log.results"
else
    run python3 /lane/run.py "$@"
fi
