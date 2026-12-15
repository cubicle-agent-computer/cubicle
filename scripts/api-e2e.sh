#!/usr/bin/env bash
# End-to-end test of the control API against the local cluster.
# Starts the API, then: auth, create from the warm pool (<2 s), isolation at hand-out,
# exec, write+read file, destroy, and pool refill.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8787}; URL=http://127.0.0.1:$PORT
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT
(cd api && go build -o ../.cache/cubicle-api .)
egress_env
.cache/cubicle-api >.cache/api-e2e.log 2>&1 & API_PID=$!
ID=
# On any exit, give back the sandbox (a failed check used to leave its claim in the cluster).
trap '[ -n "$ID" ] && c -X DELETE "$URL/sandboxes/$ID" >/dev/null; kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; print(json.load(sys.stdin)$1)"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

echo "api-e2e"
[ "$(curl -s -o /dev/null -w '%{http_code}' -X POST "$URL/sandboxes")" = 401 ] || fail "no key should be 401"
echo "  auth        missing key -> 401"

k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"
out=$(c -X POST "$URL/sandboxes"); ID=$(echo "$out" | j "['id']") || fail "create: $out"
ready=$(echo "$out" | j "['ready_ms']"); claim=$(echo "$out" | j "['claim_ms']")
echo "  create      ${ready} ms to isolated hand-out (claim ${claim} ms)"
[ "$ready" -lt 2000 ] || fail "warm start ${ready} ms, want < 2000"

# The probe goes in as a file (guest sh is dash; bash $'..' quoting would make it a no-op).
printf '%s' "$PROBE_TCP" | c -X PUT --data-binary @- "$URL/sandboxes/$ID/files?path=/tmp/probe_tcp.py" >/dev/null
tcp() { c -X POST "$URL/sandboxes/$ID/exec" -d "{\"cmd\": \"python3 /tmp/probe_tcp.py $1 $2\"}" | j "['exit_code']"; }
[ "$(tcp "$(api_ip)" 443)" = 1 ] || fail "sandbox reached the Kubernetes API right after hand-out"
[ "$(tcp 10.96.0.100 3128)" = 0 ] || fail "probe control: the egress proxy port should be reachable"
echo "  isolation   Kubernetes API unreachable at hand-out (control: proxy port reachable)"

out=$(c -X POST "$URL/sandboxes/$ID/exec" -d '{"cmd": "python3 -c \"print(2+2)\""}')
[ "$(echo "$out" | j "['stdout'].strip()")" = 4 ] || fail "exec: $out"
[ "$(c -X POST "$URL/sandboxes/$ID/exec" -d '{"cmd": "exit 7"}' | j "['exit_code']")" = 7 ] || fail "exit code not propagated"
echo "  exec        print(2+2) -> 4, exit 7 -> 7 ($(echo "$out" | j "['duration_ms']") ms)"

want="cubicle $ID"
c -X PUT --data-binary "$want" "$URL/sandboxes/$ID/files?path=/tmp/e2e.txt" -o /dev/null -w '%{http_code}' | has 204 || fail "write"
[ "$(c "$URL/sandboxes/$ID/files?path=/tmp/e2e.txt")" = "$want" ] || fail "read back mismatch"
echo "  files       write + read back match"

[ "$(c -o /dev/null -w '%{http_code}' -X DELETE "$URL/sandboxes/$ID")" = 204 ] || fail "destroy"
[ "$(c -o /dev/null -w '%{http_code}' -X POST "$URL/sandboxes/$ID/exec" -d '{"cmd":"true"}')" = 404 ] || fail "destroyed sandbox still usable"
k wait "sandboxclaim/$ID" --for=delete --timeout=60s >/dev/null 2>&1 || true
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "pool did not refill"
echo "  destroy     gone, pool refilled to 3"
echo PASS
