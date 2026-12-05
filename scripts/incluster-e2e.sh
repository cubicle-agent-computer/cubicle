#!/usr/bin/env bash
# The in-cluster install (Helm chart charts/cubicle, local values): the control API runs as a pod with a
# narrowly scoped service account, reaches the proxy by service name, keeps audit logs on
# a volume that survives a restart, and signs receipts with its own key.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
LP=${LP:-18787}; URL=http://127.0.0.1:$LP; KEY=$(cat .cache/incluster-api-key)
SA=system:serviceaccount:cubicle-system:cubicle-api
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
c() { curl -s -H "X-API-Key: $KEY" "$@"; }
j() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
pf() {
  kubectl -n cubicle-system port-forward svc/cubicle-api $LP:8787 >/dev/null 2>&1 & PF=$!
  for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && return; sleep 0.2; done
  fail "API not reachable through port-forward"
}
ID=""
trap '[ -n "${PF:-}" ] && kill $PF 2>/dev/null; [ -n "$ID" ] && k delete sandboxclaim "$ID" --ignore-not-found --wait=false >/dev/null 2>&1' EXIT

echo "incluster-e2e"
kubectl -n cubicle-system rollout status deploy/cubicle-api --timeout=120s >/dev/null || fail "API not running"
# Least privilege: what the API's service account may and may not do.
can() { kubectl auth can-i --as=$SA "$@" 2>/dev/null; }
[ "$(can create sandboxclaims.extensions.agents.x-k8s.io -n cubicle-sandboxes)" = yes ] || fail "API can't claim sandboxes"
[ "$(can create pods --subresource=exec -n cubicle-sandboxes)" = yes ] || fail "API can't exec"
for deny in "create pods -n cubicle-sandboxes" "get secrets -n cubicle-system" "get secrets -n cubicle-sandboxes" \
            "create pods --subresource=exec -n cubicle-system" "get pods -n kube-system" "delete sandboxwarmpools.extensions.agents.x-k8s.io -n cubicle-sandboxes" \
            "get services -n default"; do
  [ "$(can $deny)" = no ] || fail "API service account should not: $deny"
done
ok "RBAC" "claims + exec allowed; secrets, pod create, other namespaces denied"

k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"
pf
out=$(c -X POST "$URL/sandboxes" -d '{"allow": ["echo.cubicle-test.svc.cluster.local"]}')
ID=$(echo "$out" | j 'd["id"]') || fail "create: $out"
ok "create via in-cluster API" "$(echo "$out" | j 'd["ready_ms"]') ms"
run() { c -X POST "$URL/sandboxes/$ID/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$1")"; }
printf 'import urllib.request\nprint(urllib.request.urlopen("http://echo.cubicle-test.svc.cluster.local/").read().decode())\n' \
  | c -X PUT --data-binary @- "$URL/sandboxes/$ID/files?path=/tmp/get.py" >/dev/null
[ "$(run 'python3 /tmp/get.py' | j 'd["stdout"].strip()')" = ok ] || fail "egress through proxy (by service name)"
run 'mkdir -p /tmp/t && printf "import unittest\nclass T(unittest.TestCase):\n  def test(self): pass\n" > /tmp/t/test_x.py && cd /tmp/t && python3 -m unittest -q' >/dev/null
rc=$(c "$URL/sandboxes/$ID/receipt?format=text")
echo "$rc" | grep -q VERIFIED && echo "$rc" | grep -q "✓ echo.cubicle-test.svc.cluster.local:80" || fail "receipt: $rc"
ok "exec, egress, receipt" "VERIFIED, network recorded"
c "$URL/receipt-key.pem" | openssl pkey -pubin -noout 2>/dev/null || fail "public key"
# The ECDSA key is in KMS (the local stand-in), the ML-DSA key in the Secret.
c "$URL/receipt-key.pem" > .cache/incluster-bundle.pem
aws_local_env
[ "$(openssl pkey -pubin -in .cache/incluster-bundle.pem -outform DER 2>/dev/null | base64 -w0)" = "$(awsl kms get-public-key --key-id alias/cubicle-receipts --query PublicKey --output text)" ] \
  || fail "API's ECDSA key is not the KMS key"
tail -n +2 .cache/incluster-receipt-pub.pem | sed -n '/BEGIN PUBLIC KEY/,$p' > .cache/incluster-pq.pem
grep -qFf <(grep -v -- ----- .cache/incluster-pq.pem | head -1) .cache/incluster-bundle.pem || fail "API's ML-DSA key is not the one in its Secret"
c "$URL/sandboxes/$ID/receipt?format=signed" > .cache/incluster-signed.json
(cd api && go run ./cmd/receipt verify -pub ../.cache/incluster-bundle.pem ../.cache/incluster-signed.json >/dev/null) || fail "signed receipt doesn't verify against the bundle"
ok "receipt signing keys" "P-384 in KMS + ML-DSA-65 from the Secret; both signatures verify"

# Restart the API: the audit log lives on the volume.
kill $PF; PF=""
kubectl -n cubicle-system rollout restart deploy/cubicle-api >/dev/null
kubectl -n cubicle-system rollout status deploy/cubicle-api --timeout=120s >/dev/null
pf
rc=$(c "$URL/sandboxes/$ID/receipt?format=text")
echo "$rc" | grep -q "VERIFIED" && echo "$rc" | grep -q "hash chain OK" || fail "receipt after restart: $rc"
ok "API restart" "audit log kept on the volume, chain verifies"
echo "incluster-e2e: ok"
