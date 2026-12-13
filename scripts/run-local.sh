#!/usr/bin/env bash
# Run the control API with the Docker backend: no Kubernetes, kind or kubectl needed.
# Each sandbox is a local container (gVisor if Docker has runsc, else runc) with no network.
# Builds the MCP server too. Ctrl-C stops it; sandboxes left running are removed on exit.
#   CUBICLE_API_KEY=... scripts/run-local.sh      (default key: demo-key)
set -euo pipefail
cd "$(dirname "$0")/.."
docker info >/dev/null 2>&1 || { echo "docker isn't reachable: start the Docker daemon first" >&2; exit 1; }
export CUBICLE_BACKEND=docker CUBICLE_DOCKER_IMAGE=${CUBICLE_DOCKER_IMAGE:-python:3.12-slim}
export CUBICLE_API_KEY=${CUBICLE_API_KEY:-demo-key} CUBICLE_ADDR=${CUBICLE_ADDR:-127.0.0.1:8787}
export CUBICLE_PUBLIC_URL=${CUBICLE_PUBLIC_URL:-http://$CUBICLE_ADDR}
unset CUBICLE_EGRESS_URL CUBICLE_EGRESS_TOKEN
docker image inspect "$CUBICLE_DOCKER_IMAGE" >/dev/null 2>&1 || docker pull -q "$CUBICLE_DOCKER_IMAGE"
mkdir -p .cache
(cd api && go build -o ../.cache/cubicle-api .) && (cd mcp && go build -o ../.cache/cubicle-mcp .)
echo "MCP server: $PWD/.cache/cubicle-mcp"
echo "API key:    $CUBICLE_API_KEY"
cleanup() { docker ps -aq --filter label=cubicle.dev/managed=true | xargs -r docker rm -f >/dev/null; }
trap cleanup EXIT
.cache/cubicle-api
