#!/usr/bin/env bash
# Egress proxy end to end, through the control API: allowlisted hosts work (plain HTTP and
# CONNECT), everything else is refused and recorded, private addresses are refused even when
# allowlisted, direct egress stays blocked, Learning mode proposes a policy, and the receipt
# shows it all.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8789}; URL=http://127.0.0.1:$PORT
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=.cache/egress-e2e
rm -rf "$CUBICLE_AUDIT_DIR"
(cd api && go build -o ../.cache/cubicle-api .)
egress_env
[ -n "${CUBICLE_EGRESS_URL:-}" ] || { echo "FAIL: no .cache/egress-token; run make up"; exit 1; }
.cache/cubicle-api >.cache/egress-e2e.log 2>&1 & API_PID=$!
IDS=()
trap 'for i in "${IDS[@]}"; do c -X DELETE "$URL/sandboxes/$i" >/dev/null; done; kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
# run ID CMD: exec in the sandbox, print "exit_code<TAB>stdout"
run() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")" | j 'str(d["exit_code"])+"\t"+d["stdout"].strip()'; }
# Probe scripts go in as files: sh -c in the guest is dash, which can't read bash $'..' quoting.
put() { printf '%s' "$3" | c -X PUT --data-binary @- "$URL/sandboxes/$1/files?path=$2" >/dev/null; }
probe() { run "$1" "python3 /tmp/probe_url.py $2"; } # uses the sandbox's own HTTPS_PROXY env
setup() { put "$1" /tmp/probe_url.py "$PROBE_URL"; put "$1" /tmp/probe_tcp.py "$PROBE_TCP"; }
E=echo.cubicle-test.svc.cluster.local

echo "egress-e2e"
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"

# Enforce mode. kubernetes.default and IMDS are allowlisted on purpose: private, so still refused.
out=$(c -X POST "$URL/sandboxes" -d "{\"allow\": [\"$E\", \"kubernetes.default.svc.cluster.local\", \"169.254.169.254\"]}")
ID=$(echo "$out" | j 'd["id"]') || fail "create: $out"; IDS+=("$ID")
ok "create (enforce)" "$(echo "$out" | j 'd["ready_ms"]') ms"
setup "$ID"

r=$(probe "$ID" "http://$E/"); [ "${r%%	*}" = 0 ] && [[ $r == *ok* ]] || fail "allowlisted HTTP: $r"
ok "allowlisted host, plain HTTP" "200 via proxy"
r=$(probe "$ID" "https://$E/"); [ "${r%%	*}" = 0 ] && [[ $r == *ok* ]] || fail "allowlisted HTTPS: $r"
ok "allowlisted host, HTTPS (CONNECT tunnel)" "200 via proxy"
r=$(probe "$ID" "http://example.com/"); [ "${r%%	*}" = 3 ] || fail "not allowlisted should be 403: $r"
ok "host not on allowlist" "403 from proxy"
r=$(probe "$ID" "https://kubernetes.default.svc.cluster.local/version"); [ "${r%%	*}" = 3 ] || fail "k8s API via proxy: $r"
ok "allowlisted but private (Kubernetes API)" "403 from proxy"
r=$(probe "$ID" "http://169.254.169.254/latest/meta-data/"); [ "${r%%	*}" = 3 ] || fail "IMDS via proxy: $r"
ok "allowlisted but link-local (IMDS)" "403 from proxy"
r=$(run "$ID" "python3 /tmp/probe_tcp.py 1.1.1.1 443"); [ "${r%%	*}" = 1 ] || fail "direct egress open: $r"
ok "direct egress, bypassing the proxy" "blocked by NetworkPolicy"

rc=$(c "$URL/sandboxes/$ID/receipt?format=text")
echo "$rc" | grep -q "FLAGGED" || fail "receipt should be FLAGGED for blocked egress: $rc"
echo "$rc" | grep -q "✓ $E:80" && echo "$rc" | grep -q "✓ $E:443" || fail "receipt missing allowed hosts: $rc"
echo "$rc" | grep -q "✗ example.com:80" && echo "$rc" | grep -q "✗ 169.254.169.254:80" || fail "receipt missing blocked hosts: $rc"
ok "receipt" "FLAGGED, 2 reached, $(echo "$rc" | grep -c '  ✗ ') blocked listed"

# The proxy restarts: the API notices and re-registers the live sandbox.
kubectl -n cubicle-system rollout restart deploy/egress >/dev/null
kubectl -n cubicle-system rollout status deploy/egress --timeout=120s >/dev/null
for _ in $(seq 1 30); do r=$(probe "$ID" "http://$E/"); [ "${r%%	*}" = 0 ] && break; sleep 1; done
[ "${r%%	*}" = 0 ] || fail "sandbox lost egress after a proxy restart: $r"
grep -q '"type":"egress_resync"' "$CUBICLE_AUDIT_DIR/$ID.jsonl" || fail "no egress_resync event"
c "$URL/sandboxes/$ID/receipt?format=text" | grep -q "✓ $E:80  (2," || fail "post-restart traffic not recorded"
ok "proxy restart" "re-registered, traffic recorded again"
r=$(probe "$ID" "https://$E/"); c "$URL/sandboxes/$ID/receipt?format=text" | grep -q "TLS key exchange.*server X25519MLKEM768" || fail "tunnel key exchange not recorded"
ok "tunnel key exchange" "server X25519MLKEM768 recorded"

# Internet through the proxy (optional: needs the cluster to have internet).
out=$(c -X POST "$URL/sandboxes" -d '{"allow": ["pypi.org", "files.pythonhosted.org"]}')
ID2=$(echo "$out" | j 'd["id"]') || fail "create: $out"; IDS+=("$ID2")
r=$(run "$ID2" "pip install -q --no-cache-dir pytest 2>&1 | grep -v notice; cd /workspace && printf 'def test_ok():\\n    assert 1\\n' > test_ok.py && pytest -q 2>&1 | tail -1")
if [[ $r == *"1 passed"* ]]; then ok "pip install pytest + run it (internet)" "1 passed, as the non-root agent"
elif c "$URL/sandboxes/$ID2/receipt" | grep -q '"Reason":"dial'; then ok "pip download via allowlist (internet)" "SKIP: cluster has no internet"
else fail "pip install through the proxy: $r"; fi

# Learning mode: nothing allowlisted, everything public goes through and is recorded.
out=$(c -X POST "$URL/sandboxes" -d '{"mode": "learn"}')
ID3=$(echo "$out" | j 'd["id"]') || fail "create learn: $out"; IDS+=("$ID3")
setup "$ID3"
r=$(probe "$ID3" "http://$E/"); [ "${r%%	*}" = 0 ] || fail "learn mode should let through: $r"
r=$(probe "$ID3" "https://kubernetes.default.svc.cluster.local/version"); [ "${r%%	*}" = 3 ] || fail "learn mode must still refuse private: $r"
p=$(c "$URL/sandboxes/$ID3/policy")
echo "$p" | j '",".join(d["allow"])' | grep -qx "$E" || fail "proposal: $p"
echo "$p" | j '[h["host"] for h in d["refused"]]' | grep -q kubernetes || fail "proposal refused list: $p"
ok "learn mode" "proposed allow=[$E], private refused"
c -X POST "$URL/sandboxes" -d '{"mode": "open"}' | grep -q "mode must be" || fail "bad mode accepted"
ok "bad mode rejected" "400"
echo "egress-e2e: ok"
