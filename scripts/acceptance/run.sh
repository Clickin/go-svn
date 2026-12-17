#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
out=$(mktemp -d "${TMPDIR:-/tmp}/gosvn-accept.XXXXXXXX")
echo "Results: $out"
image=gosvn-accept:1.15.0
docker build --load -t "$image" -f scripts/acceptance/Dockerfile "${SVN_SRC:?set SVN_SRC to an Apache Subversion 1.15.0 source tree}"
# --gosvnsync substitutes only svnsync; both server lanes still run.
sync_mount=""
if [ "${1:-}" = --gosvnsync ]; then
    shift
    GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' "$image") CGO_ENABLED=0 \
        go build -o "$out/svnsync" ./cmd/gosvnsync
    sync_mount="$out/svnsync:/bin-svn/svnsync:ro"
fi
case ${1:-} in
    --go-client)
        test -z "$sync_mount" || exit 2
        GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' "$image") CGO_ENABLED=0 \
            go build -o "$out/svn" ./cmd/gosvn ;;
    --go-dav) cp "${GO_DAV_CMD:?set GO_DAV_CMD to a Linux executable}" "$out/go-dav" ;;
    --dav-v1|--dav-v2) ;;
    *) GOOS=linux GOARCH=$(docker image inspect -f '{{.Architecture}}' "$image") CGO_ENABLED=0 \
           go build -o "$out/gosvnserve" ./cmd/gosvnserve ;;
esac
docker run --rm ${sync_mount:+-v "$sync_mount"} --network none --user "$(id -u):$(id -g)" \
    -v "$out:/out" -v "$PWD/scripts/acceptance:/scripts:ro" "$image" python3 /scripts/run.py "$@"
