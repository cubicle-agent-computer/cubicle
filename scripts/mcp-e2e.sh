#!/usr/bin/env bash
# MCP server end to end: start the control API, drive the MCP server over stdio, check all tools.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8788}
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_URL=http://127.0.0.1:$PORT
(cd api && go build -o ../.cache/cubicle-api .) && (cd mcp && go build -o ../.cache/cubicle-mcp .)
egress_env
.cache/cubicle-api >.cache/mcp-e2e-api.log 2>&1 & API_PID=$!
trap 'kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$CUBICLE_URL/healthz" >/dev/null && break; sleep 0.1; done
[ -n "${CUBICLE_EGRESS_URL:-}" ] && export CUBICLE_EGRESS_ALLOW=echo.cubicle-test.svc.cluster.local
echo "mcp-e2e"
python3 scripts/mcp_e2e.py .cache/cubicle-mcp
