#!/usr/bin/env bash
# Build the release tarballs into dist/: cubicle_<os>_<arch>.tar.gz plus checksums.txt.
# Each holds cubicle, cubicle-local, cubicle-api, cubicle-mcp, the review and receipt tools
# (cubicle-attest, cubicle-receipt, cubicle-compare, cubicle-replay, cubicle-mutate, cubicle-report) and LICENSE.
#   scripts/package-release.sh v0.20.0 [os/arch ...]      (DIST=dir to write elsewhere than dist/)
set -euo pipefail
cd "$(dirname "$0")/.."
V=${1:?version, e.g. v0.20.0}; shift
TARGETS=${*:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64}
DIST=${DIST:-dist}
rm -rf "$DIST" && mkdir -p "$DIST" && DIST=$(cd "$DIST" && pwd)
for t in $TARGETS; do
  os=${t%/*} arch=${t#*/} d=$DIST/cubicle_${os}_${arch}
  mkdir -p "$d"
  for m in api mcp; do
    (cd $m && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags=-s -o "$d/cubicle-$m" .)
  done
  for c in attest receipt compare replay mutate report; do
    (cd api && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags=-s -o "$d/cubicle-$c" "./cmd/$c")
  done
  sed "s/^VERSION=dev /VERSION=$V /" scripts/run-local.sh > "$d/cubicle-local"
  grep -q "^VERSION=$V " "$d/cubicle-local" || { echo "version not stamped" >&2; exit 1; }
  cp scripts/cubicle LICENSE "$d/"
  chmod 755 "$d"/cubicle*
  tar -C "$DIST" -czf "$d.tar.gz" "$(basename "$d")"
  rm -rf "$d"
done
(cd "$DIST" && sha256sum -- *.tar.gz > checksums.txt)
ls -l "$DIST"
