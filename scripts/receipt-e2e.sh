#!/usr/bin/env bash
# Recorder + receipts end to end through the control API:
#  - stale green: tests pass, then a *script* edits code -> UNVERIFIED; with a "tests pass" claim -> FLAGGED
#  - a real fix-and-test session -> VERIFIED
#  - completeness: 20 parallel execs -> exactly 20 more exec events, hash chain intact
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8789}; URL=http://127.0.0.1:$PORT
AUD=$(mktemp -d)
export CUBICLE_API_KEY=e2e-$RANDOM$RANDOM CUBICLE_ADDR=127.0.0.1:$PORT CUBICLE_AUDIT_DIR=$AUD
(cd api && go build -o ../.cache/cubicle-api . && go build -o ../.cache/cubicle-receipt ./cmd/receipt)
egress_env
.cache/cubicle-api >.cache/receipt-e2e.log 2>&1 & API_PID=$!
trap 'kill $API_PID 2>/dev/null; rm -rf "$AUD"' EXIT
for _ in $(seq 1 50); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
c() { curl -s -H "X-API-Key: $CUBICLE_API_KEY" "$@"; }
j() { python3 -c "import json,sys; print(json.load(sys.stdin)$1)"; }
x() { c -X POST "$URL/sandboxes/$1/exec" -d "$(python3 -c 'import json,sys; print(json.dumps({"cmd": sys.argv[1]}))' "$2")"; }
put() { c -X PUT --data-binary "$3" "$URL/sandboxes/$1/files?path=$2" >/dev/null; }
verdict() { c "$URL/sandboxes/$1/receipt?claim=$(python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1]))' "${2:-}")" | j "['Verdict']"; }
fail() { echo "FAIL: $*" >&2; exit 1; }
TEST='import unittest
from calc import add
class T(unittest.TestCase):
    def test_add(self):
        self.assertEqual(add(2, 2), 4)
'
echo "receipt-e2e"
A=$(c -X POST "$URL/sandboxes" | j "['id']")
x "$A" "mkdir -p /tmp/app" >/dev/null
put "$A" /tmp/app/calc.py $'def add(a, b):\n    return a + b\n'; put "$A" /tmp/app/test_calc.py "$TEST"
[ "$(x "$A" "cd /tmp/app && python3 -m unittest" | j "['exit_code']")" = 0 ] || fail "tests should pass"
[ "$(verdict "$A")" = VERIFIED ] || fail "after passing tests: want VERIFIED"
sleep 1.1  # mtime resolution margin
x "$A" "sed -i 's/a + b/a - b/' /tmp/app/calc.py" >/dev/null   # edit by a script, not write_file
[ "$(verdict "$A")" = UNVERIFIED ] || fail "stale green: want UNVERIFIED"
[ "$(verdict "$A" "All tests pass")" = FLAGGED ] || fail "false claim: want FLAGGED"
echo "  stale green  pass -> script edit -> UNVERIFIED; 'All tests pass' claim -> FLAGGED"
x "$A" "cd /tmp/app && python3 -m unittest" >/dev/null
[ "$(verdict "$A")" = FLAGGED ] || fail "failing final tests: want FLAGGED"
echo "  re-run       tests now fail on final code -> FLAGGED"
c "$URL/sandboxes/$A/receipt?format=text" | sed 's/^/    | /'

B=$(c -X POST "$URL/sandboxes" | j "['id']")
x "$B" "mkdir -p /tmp/app" >/dev/null
put "$B" /tmp/app/calc.py $'def add(a, b):\n    return a - b\n'; put "$B" /tmp/app/test_calc.py "$TEST"
x "$B" "cd /tmp/app && python3 -m unittest" >/dev/null
sleep 1.1
put "$B" /tmp/app/calc.py $'def add(a, b):\n    return a + b\n'
x "$B" "cd /tmp/app && python3 -m unittest" >/dev/null
[ "$(verdict "$B" "Fixed; all tests pass")" = VERIFIED ] || fail "fix then test: want VERIFIED"
echo "  fix + test   fail -> fix -> pass -> VERIFIED (claim supported)"

before=$(grep -c '"type":"exec"' "$AUD/$B.jsonl")
pids=(); for i in $(seq 1 20); do x "$B" "echo $i" >/dev/null & pids+=($!); done; wait "${pids[@]}"
after=$(grep -c '"type":"exec"' "$AUD/$B.jsonl")
[ $((after - before)) = 20 ] || fail "completeness: $((after - before)) exec events for 20 execs"
.cache/cubicle-receipt "$AUD/$B.jsonl" >/dev/null || fail "chain/receipt check on $B"
echo "  complete     20 parallel execs -> 20 events, hash chain OK"

c -X DELETE "$URL/sandboxes/$A" >/dev/null; c -X DELETE "$URL/sandboxes/$B" >/dev/null
[ "$(verdict "$B")" = VERIFIED ] || fail "receipt should outlive the sandbox"
echo "  after delete receipt still available from the log"
echo PASS
