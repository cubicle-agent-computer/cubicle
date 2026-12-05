#!/usr/bin/env bash
# Python and TypeScript SDKs against the live control API.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8792}
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_URL=http://127.0.0.1:$PORT CUBICLE_AUDIT_DIR=.cache/sdk-e2e
rm -rf "$CUBICLE_AUDIT_DIR"
(cd api && go build -o ../.cache/cubicle-api .)
egress_env
.cache/cubicle-api >.cache/sdk-e2e.log 2>&1 & API_PID=$!
trap 'kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$CUBICLE_URL/healthz" >/dev/null && break; sleep 0.1; done
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null
echo "sdk-e2e"
python3 scripts/sdk_e2e.py
node scripts/sdk_e2e.ts
echo "sdk-e2e: ok"
