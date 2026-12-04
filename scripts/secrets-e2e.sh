#!/usr/bin/env bash
# Secret injection and Revoke, end to end through the control API.
# Secrets: the agent sends a placeholder; the proxy swaps in the real value for the granted
# host only, and scrubs the real value out of whatever comes back. Revoke: a live
# connection is cut, the pod is killed, and the time is recorded.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8790}; URL=http://127.0.0.1:$PORT
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=.cache/secrets-e2e
rm -rf "$CUBICLE_AUDIT_DIR"
(cd api && go build -o ../.cache/cubicle-api .)
egress_env
[ -n "${CUBICLE_EGRESS_URL:-}" ] && [ -s .cache/test-secret ] || { echo "FAIL: run make up (or make egress)"; exit 1; }
REAL=$(cat .cache/test-secret)
.cache/cubicle-api >.cache/secrets-e2e.log 2>&1 & API_PID=$!
IDS=()
trap 'for i in "${IDS[@]}"; do c -X DELETE "$URL/sandboxes/$i" >/dev/null; done; kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
run() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")" | j 'str(d["exit_code"])+"\t"+d["stdout"].strip()'; }
put() { printf '%s' "$3" | c -X PUT --data-binary @- "$URL/sandboxes/$1/files?path=$2" >/dev/null; }
E=echo.cubicle-test.svc.cluster.local
# get.py URL [AUTH]: GET with the system trust store (SSL_CERT_FILE) through HTTPS_PROXY.
GET='import json,sys,urllib.request
r=urllib.request.Request(sys.argv[1])
if len(sys.argv)>2: r.add_header("Authorization", sys.argv[2])
resp=urllib.request.urlopen(r, timeout=8)
print(json.dumps({"body": resp.read().decode(), "x_echo": resp.headers.get("X-Echo-Authorization","")}))'
SLOW='import urllib.request
with open("/tmp/slow.out","w") as f:
  try:
    r=urllib.request.urlopen("http://echo.cubicle-test.svc.cluster.local/slow", timeout=90)
    while True:
      b=r.read(1)
      if not b: f.write("EOF\n"); break
      f.write("."); f.flush()
  except Exception as e: f.write("ERR %s\n" % e)'
sha() { printf '%s' "$1" | sha256sum | cut -d' ' -f1; }

echo "secrets-e2e"
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"
out=$(c -X POST "$URL/sandboxes" -d "{\"secrets\": [{\"name\": \"TEST_TOKEN\", \"host\": \"$E\"}]}")
ID=$(echo "$out" | j 'd["id"]') || fail "create: $out"; IDS+=("$ID")
PH=$(echo "$out" | j 'd["secrets"]["TEST_TOKEN"]')
ok "create with a secret grant" "placeholder $PH"
put "$ID" /tmp/get.py "$GET"; put "$ID" /tmp/slow.py "$SLOW"

r=$(run "$ID" "python3 /tmp/get.py https://$E/headers 'Bearer $PH'"); [ "${r%%	*}" = 0 ] || fail "HTTPS with secret: $r"
body=${r#*	}
got=$(echo "$body" | j 'json.loads(d["body"])["authorization_sha256"]')
[ "$got" = "$(sha "Bearer $REAL")" ] || fail "server did not receive the real secret ($got)"
ok "granted host received the real value" "sha256 matches"
[[ $body != *"$REAL"* ]] || fail "real secret reached the agent: $body"
[ "$(echo "$body" | j 'json.loads(d["body"])["authorization"]')" = "Bearer $PH" ] || fail "echoed value not scrubbed: $body"
[ "$(echo "$body" | j 'd["x_echo"]')" = "Bearer $PH" ] || fail "echoed header not scrubbed: $body"
ok "echoed secret scrubbed (body and header)" "agent sees only the placeholder"
r=$(run "$ID" "env; tr '\\0' '\\n' </proc/self/environ; ls -la / /etc/cubicle 2>&1")
[[ $r != *"$REAL"* ]] || fail "real secret visible in the sandbox"
ok "real value absent from env and files" ""
r=$(run "$ID" "python3 /tmp/get.py http://$E/headers 'Bearer $PH'")
[ "$(echo "${r#*	}" | j 'json.loads(d["body"])["authorization_sha256"]')" = "$(sha "Bearer $PH")" ] || fail "secret injected over plain HTTP: $r"
ok "not injected over plain HTTP" "server got the placeholder"

rc=$(c "$URL/sandboxes/$ID/receipt?format=text")
echo "$rc" | grep -q "Secret             TEST_TOKEN@$E used in 1 request" || fail "receipt secrets: $rc"
echo "$rc" | grep -q "TLS key exchange" || fail "receipt key exchange: $rc"
ok "receipt" "$(echo "$rc" | grep 'TLS key exchange' | sed 's/  */ /g')"

# Agent edits its own config: flagged.
run "$ID" "mkdir -p /tmp/app/.claude && echo '{}' > /tmp/app/.claude/settings.json" >/dev/null
c "$URL/sandboxes/$ID/receipt?format=text" | grep -q "changed agent or CI configuration: /tmp/app/.claude/settings.json" || fail "config edit not flagged"
ok "agent config edit" "FLAGGED"

# Revoke a live session.
run "$ID" "nohup python3 /tmp/slow.py >/dev/null 2>&1 &" >/dev/null
for _ in $(seq 1 40); do r=$(run "$ID" "cat /tmp/slow.out 2>/dev/null | wc -c"); [ "${r#*	}" -gt 3 ] && break; sleep 0.25; done
[ "${r#*	}" -gt 3 ] || fail "slow download never started"
POD=$(k get sandboxclaim "$ID" -o jsonpath='{.status.sandbox.name}')
rv=$(c -X POST "$URL/sandboxes/$ID/revoke")
cut=$(echo "$rv" | j 'd["network_cut_ms"]'); closed=$(echo "$rv" | j 'd["connections_closed"]')
[ "$closed" -ge 1 ] || fail "revoke closed no connections: $rv"
[ "$cut" -lt 1000 ] || fail "network cut took ${cut} ms"
[ "$cut" = 0 ] && cut="<1"
ok "revoke" "network+credentials cut in ${cut} ms, $closed live connection(s) closed, killed in $(echo "$rv" | j 'd["killed_ms"]') ms"
[ "$(c -o /dev/null -w '%{http_code}' -X POST "$URL/sandboxes/$ID/exec" -d '{"cmd":"true"}')" = 404 ] || fail "revoked sandbox still usable"
for _ in $(seq 1 60); do k get sandbox "$POD" >/dev/null 2>&1 || break; sleep 0.5; done
k get sandbox "$POD" >/dev/null 2>&1 && fail "sandbox $POD still exists 30 s after revoke"
ok "revoked sandbox" "API refuses it, pod gone"
IDS=()
rc=$(c "$URL/sandboxes/$ID/receipt?format=text")
echo "$rc" | grep -q "REVOKED" || fail "receipt has no revoke: $rc"
grep -q '"reason":"revoked"' "$CUBICLE_AUDIT_DIR/$ID.jsonl" || fail "cut connection not recorded as revoked in the audit log"
ok "receipt" "REVOKED line, cut connection recorded"
echo "secrets-e2e: ok"
