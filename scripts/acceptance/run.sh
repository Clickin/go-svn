#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
out=$(mktemp -d "${TMPDIR:-/tmp}/gosvn-accept.XXXXXXXX")
echo "Results: $out"
image=gosvn-accept:1.15.0
docker build --load -t "$image" -f scripts/acceptance/Dockerfile "${SVN_SRC:?set SVN_SRC to an Apache Subversion 1.15.0 source tree}"
GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' "$image") CGO_ENABLED=0 \
    go test -c -tags integration -o "$out/server" ./server/svnproto
docker run --rm --network none --user "$(id -u):$(id -g)" \
    -v "$out:/out" -v "$PWD/scripts/acceptance:/scripts:ro" "$image" python3 /scripts/run.py "$@"
