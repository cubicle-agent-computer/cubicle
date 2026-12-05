#!/usr/bin/env bash
# Run the control API on the host for the demo (or any manual use), wired to the local
# cluster and its egress proxy. Builds the MCP server too. Ctrl-C stops it.
#   CUBICLE_API_KEY=... scripts/run-api.sh      (default key: demo-key)
set -euo pipefail
cd "$(dirname "$0")/.."
export KUBECONFIG=$PWD/.cache/kubeconfig DOCKER_HOST=${DOCKER_HOST:-unix:///var/run/docker.sock}
[ -f "$KUBECONFIG" ] || { echo "no cluster: run 'make up' first" >&2; exit 1; }
kubectl get nodes >/dev/null 2>&1 || { echo "cluster 'cubicle' isn't reachable: run 'make up'" >&2; exit 1; }
source scripts/lib.sh
egress_env
export CUBICLE_API_KEY=${CUBICLE_API_KEY:-demo-key} CUBICLE_ADDR=${CUBICLE_ADDR:-127.0.0.1:8787}
export CUBICLE_PUBLIC_URL=${CUBICLE_PUBLIC_URL:-http://$CUBICLE_ADDR}
(cd api && go build -o ../.cache/cubicle-api .) && (cd mcp && go build -o ../.cache/cubicle-mcp .)
echo "MCP server: $PWD/.cache/cubicle-mcp"
echo "API key:    $CUBICLE_API_KEY"
exec .cache/cubicle-api
