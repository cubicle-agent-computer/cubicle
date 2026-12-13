#!/usr/bin/env bash
# Run the control API with the Docker backend: no Kubernetes, kind or kubectl needed.
# From a clone (make local) it builds everything from source into .cache/. Installed from a
# release (install.sh, as `cubicle local`) it uses the binaries next to it, the published
# egress proxy image, and ~/.cubicle for state.
# Each sandbox is a local container (gVisor if Docker has runsc, else runc). Sandboxes sit on
# an internal Docker network with no route out and no DNS; their only way out is the egress
# proxy, which enforces each sandbox's allowlist, injects granted secrets and logs every
# request. Builds the MCP server too. Ctrl-C stops everything it started.
#   CUBICLE_API_KEY=... scripts/run-local.sh      (default key: demo-key)
# Secrets for grants: one file per NAME in .cache/local-secrets/ (e.g. .cache/local-secrets/GITHUB_TOKEN).
set -euo pipefail
VERSION=dev  # set by the release workflow
HERE=$(cd "$(dirname "$0")" && pwd)
if [ -f "$HERE/../proxy/main.go" ]; then SRC=$(cd "$HERE/.." && pwd); C=$SRC/.cache; BIN=$C
else SRC=; C=${CUBICLE_HOME:-$HOME/.cubicle}; BIN=$HERE; fi
docker info >/dev/null 2>&1 || { echo "docker isn't reachable: start the Docker daemon first" >&2; exit 1; }
for t in openssl curl; do command -v $t >/dev/null || { echo "$t is required" >&2; exit 1; }; done
mkdir -p "$C"
export CUBICLE_AUDIT_DIR=${CUBICLE_AUDIT_DIR:-$C/audit} CUBICLE_RECEIPT_KEY=${CUBICLE_RECEIPT_KEY:-$C/receipt-key.pem}
export CUBICLE_BACKEND=docker CUBICLE_DOCKER_IMAGE=${CUBICLE_DOCKER_IMAGE:-python:3.12-slim}
export CUBICLE_API_KEY=${CUBICLE_API_KEY:-demo-key} CUBICLE_ADDR=${CUBICLE_ADDR:-127.0.0.1:8787}
export CUBICLE_PUBLIC_URL=${CUBICLE_PUBLIC_URL:-http://$CUBICLE_ADDR}
ADMIN_PORT=${CUBICLE_LOCAL_ADMIN_PORT:-9091}
NET=cubicle-local-sandboxes OUT=cubicle-local-egress PROXY=cubicle-local-egress

docker image inspect "$CUBICLE_DOCKER_IMAGE" >/dev/null 2>&1 || docker pull -q "$CUBICLE_DOCKER_IMAGE" >/dev/null

# Public roots, from the sandbox image (the host may not have a PEM bundle, e.g. macOS).
ROOTS=$(docker run --rm --network none "$CUBICLE_DOCKER_IMAGE" cat /etc/ssl/certs/ca-certificates.crt)
[ -n "$ROOTS" ] || { echo "no CA roots in $CUBICLE_DOCKER_IMAGE" >&2; exit 1; }

# Egress proxy image: the same static binary on scratch that the cluster runs.
if [ -n "${CUBICLE_EGRESS_IMAGE:-}" ]; then EGRESS=$CUBICLE_EGRESS_IMAGE
elif [ -n "$SRC" ]; then
  EGRESS=cubicle-egress:local B=$C/local-egress-build
  mkdir -p "$B"
  (cd "$SRC/proxy" && CGO_ENABLED=0 go build -trimpath -ldflags=-s -o "$B/egress" .)
  cp "$SRC/proxy/Dockerfile" "$B/"
  printf '%s\n' "$ROOTS" > "$B/ca-certificates.crt"
  docker build -q -t "$EGRESS" "$B" >/dev/null
else EGRESS=ghcr.io/cubicle-agent-computer/cubicle-egress:$VERSION; fi
docker image inspect "$EGRESS" >/dev/null 2>&1 || docker pull -q "$EGRESS" >/dev/null

# Interception CA (only used for hosts with a secret grant) and the sandboxes' trust bundle.
CA=$C/local-egress-ca
if [ ! -s "$CA/ca.crt" ]; then
  mkdir -p "$CA" && chmod 700 "$CA"
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 365 -subj "/CN=Cubicle egress CA (local mode)" \
    -addext basicConstraints=critical,CA:TRUE -addext keyUsage=critical,keyCertSign \
    -keyout "$CA/ca.key" -out "$CA/ca.crt" 2>/dev/null
fi
T=$C/local-egress-trust            # world-readable: only public certs go here
mkdir -p "$T"
{ printf '%s\n' "$ROOTS"; cat "$CA/ca.crt"; } > "$T/ca-bundle.pem"
cp "$CA/ca.crt" "$T/cubicle-ca.pem"
chmod 644 "$T"/*.pem
S=$C/local-secrets
mkdir -p "$S" && chmod 700 "$S"
[ -s "$C/local-egress-token" ] || (umask 077; head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$C/local-egress-token")

cleanup() {
  docker ps -aq --filter label=cubicle.dev/managed=true | xargs -r docker rm -f >/dev/null 2>&1 || true
  docker rm -f "$PROXY" >/dev/null 2>&1 || true
  docker network rm "$NET" "$OUT" >/dev/null 2>&1 || true
}
cleanup  # leftovers from a run that didn't exit cleanly
API=
trap 'set +e; [ -n "$API" ] && kill "$API" 2>/dev/null && wait "$API" 2>/dev/null; cleanup' EXIT
trap 'exit 130' INT TERM

# Two networks: the sandboxes' (internal: no route out, host unreachable) and the proxy's way out.
docker network create --internal --label cubicle.dev/managed=true "$NET" >/dev/null
docker network create --label cubicle.dev/managed=true "$OUT" >/dev/null
# The proxy runs as the invoking user so it can read the CA key and secrets (both 0700).
docker run -d --name "$PROXY" --label cubicle.dev/managed=true --network "$OUT" \
  --user "$(id -u):$(id -g)" --cap-drop ALL --security-opt no-new-privileges --read-only \
  -p "127.0.0.1:$ADMIN_PORT:9090" -e CUBICLE_PROXY_TOKEN="$(cat "$C/local-egress-token")" \
  -v "$CA:/ca:ro" -v "$S:/secrets:ro" \
  "$EGRESS" -ca-cert=/ca/ca.crt -ca-key=/ca/ca.key -secrets-dir=/secrets >/dev/null
docker network connect "$NET" "$PROXY"
PIP=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$NET\").IPAddress}}" "$PROXY")
for _ in $(seq 50); do curl -s -o /dev/null "http://127.0.0.1:$ADMIN_PORT/" && break; sleep 0.1; done

export CUBICLE_DOCKER_NETWORK=$NET CUBICLE_DOCKER_PROXY=http://$PIP:3128 CUBICLE_DOCKER_CA_DIR=$T
export CUBICLE_EGRESS_URL=http://127.0.0.1:$ADMIN_PORT CUBICLE_EGRESS_TOKEN
CUBICLE_EGRESS_TOKEN=$(cat "$C/local-egress-token")
if [ -n "$SRC" ]; then
  (cd "$SRC/api" && go build -o "$BIN/cubicle-api" .) && (cd "$SRC/mcp" && go build -o "$BIN/cubicle-mcp" .)
fi
echo "MCP server: $BIN/cubicle-mcp"
echo "API key:    $CUBICLE_API_KEY"
echo "Secrets:    $S (one file per NAME)"
"$BIN/cubicle-api" &
API=$!
wait "$API"
