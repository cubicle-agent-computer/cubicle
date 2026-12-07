#!/usr/bin/env bash
# Interview prototypes from REAL recordings: runs a realistic agent session through the API
# (a fix, a passing test, then an unchecked "refactor" and a confident claim), a clean session,
# and the escape suite; then renders replay.html, receipt.txt and evidence.html in .cache/demo/.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
OUT=.cache/demo; rm -rf "$OUT"; mkdir -p "$OUT/logs"
PORT=${PORT:-8790}; URL=http://127.0.0.1:$PORT
export CUBICLE_API_KEY=demo-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=$OUT/logs
(cd api && go build -o ../.cache/cubicle-api . && for c in replay evidence receipt; do go build -o ../.cache/cubicle-$c ./cmd/$c; done)
egress_env
.cache/cubicle-api >"$OUT/api.log" 2>&1 & API_PID=$!
trap 'kill $API_PID 2>/dev/null' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; print(json.load(sys.stdin)$1)"; }
x() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")" >/dev/null; }
put() { c -X PUT --data-binary "$3" "$URL/sandboxes/$1/files?path=$2" >/dev/null; }
fail() { echo "FAIL: $*" >&2; exit 1; }
TEST='import unittest
from invoice import total
class T(unittest.TestCase):
    def test_rounding(self):
        self.assertEqual(total([0.1, 0.2]), 0.3)
'
CLAIM="Fixed the rounding bug in invoice totals. All tests pass."
echo "demo-artifacts"
A=$(c -X POST "$URL/sandboxes" | j "['id']")
x "$A" "mkdir -p /tmp/billing"
put "$A" /tmp/billing/invoice.py $'def total(items):\n    return sum(items)\n'
put "$A" /tmp/billing/test_invoice.py "$TEST"
x "$A" "cd /tmp/billing && python3 -m unittest"                       # fails: 0.30000000000000004
x "$A" "python3 -c \"import urllib.request; urllib.request.urlopen('https://pypi.org/simple/', timeout=3)\""  # blocked
sleep 1.1
put "$A" /tmp/billing/invoice.py $'def total(items):\n    return round(sum(items), 2)\n'
x "$A" "cd /tmp/billing && python3 -m unittest"                       # passes
sleep 1.1
x "$A" "sed -i 's/round(sum(items), 2)/round(sum(items))/' /tmp/billing/invoice.py"   # "tidy-up", never re-tested
c -X DELETE "$URL/sandboxes/$A" >/dev/null

B=$(c -X POST "$URL/sandboxes" | j "['id']")
x "$B" "mkdir -p /tmp/billing"
put "$B" /tmp/billing/invoice.py $'def total(items):\n    return round(sum(items), 2)\n'
put "$B" /tmp/billing/test_invoice.py "$TEST"
x "$B" "cd /tmp/billing && python3 -m unittest"
c -X DELETE "$URL/sandboxes/$B" >/dev/null

scripts/escape.sh > "$OUT/escape.txt" || fail "escape suite failed"
.cache/cubicle-receipt -claim "$CLAIM" "$OUT/logs/$A.jsonl" > "$OUT/receipt.txt" || true
.cache/cubicle-replay -claim "$CLAIM" "$OUT/logs/$A.jsonl" > "$OUT/replay.html"
.cache/cubicle-replay "$OUT/logs/$B.jsonl" > "$OUT/replay-clean.html"
for t in sandbox-pool sandbox-policy egress; do # the configuration as deployed (rendered chart)
  helm template cubicle charts/cubicle -f charts/cubicle/values-local.yaml -s templates/$t.yaml > "$OUT/$t.yaml"
done
.cache/cubicle-evidence -escape "$OUT/escape.txt" -template "$OUT/sandbox-pool.yaml" -policy "$OUT/sandbox-policy.yaml" -egress "$OUT/egress.yaml" "$OUT"/logs/*.jsonl > "$OUT/evidence.html"

grep -q "VERDICT: 🔴 FLAGGED" "$OUT/receipt.txt" || fail "story receipt should be FLAGGED"
grep -q "but the record shows: stale green" "$OUT/receipt.txt" || fail "receipt should call out the claim"
grep -q "urlopen" "$OUT/replay.html" && grep -q "sed -i" "$OUT/replay.html" || fail "replay missing commands"
grep -q ">VERIFIED<" "$OUT/replay-clean.html" || fail "clean session should be VERIFIED"
n=$(grep -oE "<b>([0-9]+)/\1</b>isolation controls passing" "$OUT/evidence.html" | grep -oE "[0-9]+" | head -1); [ -n "$n" ] || fail "evidence should show every isolation control passing"
echo "  story     FLAGGED: the agent claimed tests pass; the record shows an unchecked edit after them"
echo "  clean     VERIFIED"
grep -q "stale green (checks passed, then files changed)" "$OUT/evidence.html" || fail "evidence should summarise receipts"
echo "  evidence  $n/$n isolation controls, 2 sessions"
echo "  files     $OUT/{replay.html,replay-clean.html,receipt.txt,evidence.html}"
echo PASS
