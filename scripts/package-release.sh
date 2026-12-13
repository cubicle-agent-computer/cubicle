#!/usr/bin/env bash
# Build the release tarballs into dist/: cubicle_<os>_<arch>.tar.gz plus checksums.txt.
# Each holds cubicle, cubicle-local, cubicle-api, cubicle-mcp and LICENSE.
#   scripts/package-release.sh v0.20.0 [os/arch ...]
set -euo pipefail
cd "$(dirname "$0")/.."
V=${1:?version, e.g. v0.20.0}; shift
TARGETS=${*:-linux/amd64 linux/arm64 darwin/amd64 darwin/arm64}
rm -rf dist && mkdir -p dist
for t in $TARGETS; do
  os=${t%/*} arch=${t#*/} d=dist/cubicle_${os}_${arch}
  mkdir -p "$d"
  for m in api mcp; do
    (cd $m && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags=-s -o "../$d/cubicle-$m" .)
  done
  sed "s/^VERSION=dev /VERSION=$V /" scripts/run-local.sh > "$d/cubicle-local"
  grep -q "^VERSION=$V " "$d/cubicle-local" || { echo "version not stamped" >&2; exit 1; }
  cp scripts/cubicle LICENSE "$d/"
  chmod 755 "$d"/cubicle*
  tar -C dist -czf "$d.tar.gz" "$(basename "$d")"
  rm -rf "$d"
done
(cd dist && sha256sum -- *.tar.gz > checksums.txt)
ls -l dist
