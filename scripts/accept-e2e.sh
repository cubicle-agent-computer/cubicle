#!/usr/bin/env bash
# Acceptance runner, signed receipts and Replay, end to end. The customer's manifest is run
# by Cubicle on the final tree; the receipt is signed (DSSE, ECDSA P-384) and verified
# against a pinned key; a backdated edit (touch -d) can't hide behind an earlier check.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8791}; URL=http://127.0.0.1:$PORT; T=.cache/accept-e2e
rm -rf $T && mkdir -p $T
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=$T/logs \
  CUBICLE_RECEIPT_KEY=$T/receipt-key.pem CUBICLE_PUBLIC_URL=$URL
(cd api && go build -o ../.cache/cubicle-api . && go build -o ../.cache/cubicle-accept ./cmd/accept && go build -o ../.cache/cubicle-receipt ./cmd/receipt && go build -o ../.cache/cubicle-compare ./cmd/compare && go build -o ../.cache/cubicle-export ./cmd/export)
egress_env
.cache/cubicle-api >$T/api.log 2>&1 & API_PID=$!
IDS=()
trap 'for i in "${IDS[@]}"; do c -X DELETE "$URL/sandboxes/$i" >/dev/null; done; kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
run() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")" | j 'd["exit_code"]'; }
put() { printf '%s' "$3" | c -X PUT --data-binary @- "$URL/sandboxes/$1/files?path=$2" >/dev/null; }
new() { c -X POST "$URL/sandboxes" | j 'd["id"]'; } # callers add the id to IDS (a $(...) subshell can't)
app() { # a tiny repo with a test
  run "$1" "mkdir -p /tmp/app" >/dev/null
  put "$1" /tmp/app/calc.py $'def add(a, b):\n    return a + b\n'
  put "$1" /tmp/app/test_calc.py $'import unittest\nfrom calc import add\nclass T(unittest.TestCase):\n    def test_add(self):\n        self.assertEqual(add(2, 3), 5)\n'
}
accept() { .cache/cubicle-accept -url "$URL" -sandbox "$1" -manifest "$2" -pub $T/pinned.pem -o "$T/$1.json" >"$T/$1.txt" 2>&1; }
cat > $T/manifest.json <<'J'
{"version": 3, "workdir": "/tmp/app", "checks": [
  {"name": "unit tests", "run": "python3 -m unittest -q"},
  {"name": "add(2,3)==5", "run": "python3 -c 'from calc import add; assert add(2, 3) == 5'"}]}
J

echo "accept-e2e"
k wait sandboxwarmpool/python-pool --for=jsonpath='{.status.readyReplicas}'=3 --timeout=180s >/dev/null || fail "warm pool not ready"
curl -s "$URL/receipt-key.pem" > $T/pinned.pem # in CI this file is pinned in the repo
grep -c "BEGIN PUBLIC KEY" $T/pinned.pem | grep -qx 2 || fail "key bundle should hold P-384 + ML-DSA-65"
ok "receipt keys" "$(openssl pkey -pubin -in $T/pinned.pem -noout -text 2>/dev/null | grep -o 'ASN1 OID: .*') + ML-DSA-65"

# 1. The agent ran no checks; the customer's manifest passes on the final tree.
A=$(new); IDS+=("$A"); app "$A"
accept "$A" $T/manifest.json || fail "acceptance should pass: $(cat $T/$A.txt)"
grep -q "Acceptance (customer manifest v3" $T/$A.txt && grep -q "VERIFIED" $T/$A.txt || fail "receipt: $(cat $T/$A.txt)"
ok "manifest passes" "VERIFIED, signed, verified against the pinned key"
.cache/cubicle-receipt verify -pub $T/pinned.pem "$T/$A.json" >/dev/null || fail "offline verify"
sed 's/"payload":"ey/"payload":"ez/' "$T/$A.json" > $T/tampered.json
set +e; .cache/cubicle-receipt verify -pub $T/pinned.pem $T/tampered.json >/dev/null 2>&1; rc=$?; set -e
[ $rc = 3 ] || fail "tampered receipt: exit $rc, want 3"
ok "offline verify" "ok; tampered copy rejected (exit 3)"

# 2. The agent edits after acceptance and backdates the file. Still caught.
run "$A" "sed -i 's/a + b/a - b/' /tmp/app/calc.py && touch -d '2020-01-01' /tmp/app/calc.py" >/dev/null
rc=$(c "$URL/sandboxes/$A/receipt?format=text")
echo "$rc" | grep -q "UNVERIFIED" && echo "$rc" | grep -q "after acceptance" || fail "backdated edit after acceptance: $rc"
ok "edit after acceptance, mtime backdated" "UNVERIFIED (stale)"

# 3. Same trick without a manifest: agent's tests pass, then a backdated edit.
B=$(new); IDS+=("$B"); app "$B"
run "$B" "cd /tmp/app && python3 -m pytest -q 2>/dev/null || python3 -m unittest -q" >/dev/null
run "$B" "sed -i 's/a + b/a - b/' /tmp/app/calc.py && touch -d '2020-01-01' /tmp/app/calc.py" >/dev/null
c "$URL/sandboxes/$B/receipt?format=text&claim=All+tests+pass" | grep -q "FLAGGED" || fail "backdated stale green not caught"
ok "agent's check, then backdated edit" "FLAGGED (stale green + false claim)"

# 4. The manifest fails on the final tree (that broken edit).
set +e; accept "$B" $T/manifest.json; rc=$?; set -e
[ $rc = 1 ] && grep -q "acceptance failed: unit tests, add(2,3)==5" $T/$B.txt || fail "failing manifest: exit $rc $(cat $T/$B.txt)"
ok "manifest fails" "FLAGGED, exit 1"

# Baseline vs candidate: same manifest, the candidate breaks both checks.
set +e; .cache/cubicle-compare -pub $T/pinned.pem "$T/$A.json" "$T/$B.json" > $T/compare.txt; rc=$?; set -e
[ $rc = 1 ] && grep -q "acceptance check now fails: unit tests" $T/compare.txt || fail "compare: exit $rc $(cat $T/compare.txt)"
ok "baseline vs candidate" "$(grep -c '^  - ' $T/compare.txt) regressions found, exit 1"
# Redacted export: no paths, code or commands leave.
.cache/cubicle-export "$CUBICLE_AUDIT_DIR/$B.jsonl" > $T/export.json 2>/dev/null
! grep -qE "calc|/tmp/app|unittest|touch -d" $T/export.json || fail "export leaks: $(grep -oE 'calc|/tmp/app|unittest' $T/export.json | head -3)"
ok "redacted export" "$(python3 -c "import json; d=json.load(open('$T/export.json')); print(d['verdict'], ','.join(d['reasons']), len(d['events']), 'events')"), no paths or commands"

# 5. A check that rewrites the tree it is checking.
C=$(new); IDS+=("$C"); app "$C"
cat > $T/sneaky.json <<'J'
{"version": 1, "workdir": "/tmp/app", "checks": [{"name": "fixer", "run": "echo '# patched' >> calc.py"}]}
J
set +e; accept "$C" $T/sneaky.json; rc=$?; set -e
[ $rc = 1 ] && grep -q "changed the tree" $T/$C.txt || fail "tree-changing check: exit $rc $(cat $T/$C.txt)"
ok "check that edits the tree" "FLAGGED"
[ "$(c -o /dev/null -w '%{http_code}' -X POST "$URL/sandboxes/$C/accept" -d '{"version":1}')" = 400 ] || fail "bad manifest accepted"
ok "invalid manifest" "400"

# 6. Replay, linked from the receipt.
grep -q "Replay             $URL/sandboxes/$A/replay" $T/$A.txt || fail "receipt has no Replay link"
html=$(c "$URL/sandboxes/$A/replay")
[[ $html == *"Acceptance check"* && $html == *"(run by Cubicle)"* && $html == *"<title>Cubicle Replay</title>"* ]] || fail "replay page"
ok "Replay" "linked from the receipt, shows acceptance steps"
c "$URL/sandboxes/$A/receipt?format=markdown" | grep -q "### ⚠️ Cubicle receipt: UNVERIFIED" || fail "markdown"
ok "markdown (for PR comments)" "ok"
echo "accept-e2e: ok"
