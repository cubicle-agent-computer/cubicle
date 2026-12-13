#!/bin/sh
# Install Cubicle's local mode (Docker only, no Kubernetes):
#   curl -fsSL https://raw.githubusercontent.com/cubicle-agent-computer/cubicle/main/install.sh | sh
# Installs into ~/.cubicle/bin (CUBICLE_HOME to change). CUBICLE_VERSION=v0.20.0 pins a release.
# Every download is checked against the release's checksums.txt.
set -eu
REPO=cubicle-agent-computer/cubicle
HOME_DIR=${CUBICLE_HOME:-$HOME/.cubicle}
if [ -n "${CUBICLE_DOWNLOAD_URL:-}" ]; then BASE=$CUBICLE_DOWNLOAD_URL
elif [ -n "${CUBICLE_VERSION:-}" ]; then BASE=https://github.com/$REPO/releases/download/$CUBICLE_VERSION
else BASE=https://github.com/$REPO/releases/latest/download; fi
case $(uname -s) in Linux) os=linux ;; Darwin) os=darwin ;; *) echo "unsupported OS: $(uname -s)" >&2; exit 1 ;; esac
case $(uname -m) in x86_64|amd64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) echo "unsupported CPU: $(uname -m)" >&2; exit 1 ;; esac
f=cubicle_${os}_${arch}.tar.gz
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
echo "downloading $f"
curl -fsSL "$BASE/$f" -o "$tmp/$f"
curl -fsSL "$BASE/checksums.txt" -o "$tmp/checksums.txt"
want=$(awk -v f="$f" '$2 == f {print $1}' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null; then got=$(sha256sum "$tmp/$f" | awk '{print $1}'); else got=$(shasum -a 256 "$tmp/$f" | awk '{print $1}'); fi
[ -n "$want" ] && [ "$want" = "$got" ] || { echo "checksum mismatch for $f" >&2; exit 1; }
tar -xzf "$tmp/$f" -C "$tmp"
mkdir -p "$HOME_DIR/bin"
cp "$tmp/cubicle_${os}_${arch}"/cubicle* "$HOME_DIR/bin/"
echo "installed cubicle $("$HOME_DIR/bin/cubicle" version) into $HOME_DIR/bin"
case ":$PATH:" in *":$HOME_DIR/bin:"*) ;; *) echo "add it to your PATH:  export PATH=\"$HOME_DIR/bin:\$PATH\"" ;; esac
echo "next: cubicle local   (needs Docker running)"
