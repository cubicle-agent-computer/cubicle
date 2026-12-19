#!/usr/bin/env bash
# Local mode end to end, on Docker alone: starts scripts/run-local.sh on its own ports and
# checks isolation, the egress allowlist, the network log and a stale-green verdict.
# Needs Docker, Go, curl and jq. Leaves nothing running. LOCAL_E2E_CMD="cubicle local" tests an install.
set -euo pipefail
# has PATTERN (as in lib.sh): grep -q on stdin, reading all of it first. "cmd | grep -q" under pipefail fails
# when grep exits at the first match and cmd then gets SIGPIPE, even though the text matched.
has() { local in; in=$(cat); grep -q "$@" <<<"$in"; }
cd "$(dirname "$0")/.."
export CUBICLE_ADDR=127.0.0.1:${LOCAL_E2E_PORT:-8798} CUBICLE_LOCAL_ADMIN_PORT=${LOCAL_E2E_ADMIN_PORT:-9098}
export CUBICLE_API_KEY=local-e2e-key CUBICLE_AUDIT_DIR=.cache/local-e2e/audit
mkdir -p .cache/local-e2e
B=http://$CUBICLE_ADDR H="X-API-Key: $CUBICLE_API_KEY"
LOG=.cache/local-e2e.log
${LOCAL_E2E_CMD:-scripts/run-local.sh} >"$LOG" 2>&1 &
RUN=$!
trap 'kill $RUN 2>/dev/null; wait $RUN 2>/dev/null || true' EXIT
for _ in $(seq 1 600); do curl -sf -H "$H" "$B/healthz" >/dev/null && break
  kill -0 $RUN 2>/dev/null || { cat "$LOG"; echo "FAIL: run-local.sh exited" >&2; exit 1; }; sleep 0.2; done

pass=0
ok()   { pass=$((pass+1)); echo "ok   $*"; }
fail() { echo "FAIL $*" >&2; echo "--- $LOG" >&2; tail -20 "$LOG" >&2; exit 1; }
x() { curl -s -H "$H" -X POST "$B/sandboxes/$ID/exec" -d "$(jq -n --arg c "$1" '{cmd: $c, timeout_s: 120}')"; }

ID=$(curl -s -H "$H" -X POST "$B/sandboxes" -d '{"allow": ["pypi.org", "files.pythonhosted.org"]}' | jq -r .id)
[[ $ID == sbx-* ]] || fail "create: no sandbox id"
ok "create with an allowlist ($ID)"

r=$(x 'id -u; grep CapEff /proc/self/status')
[[ $(jq -r .stdout <<<"$r") == $'1000\nCapEff:\t0000000000000000' ]] && ok "runs as uid 1000 with no capabilities" || fail "identity: $r"

r=$(x 'unset HTTPS_PROXY https_proxy; python3 -c "import socket; socket.create_connection((\"1.1.1.1\", 443), 2)"')
[[ $(jq .exit_code <<<"$r") != 0 ]] && ok "no direct route out" || fail "direct connection to 1.1.1.1 succeeded"

r=$(x 'python3 -c "import socket; socket.getaddrinfo(\"pypi.org\", 443)"')
[[ $(jq .exit_code <<<"$r") != 0 ]] && ok "no DNS" || fail "sandbox resolved pypi.org"

r=$(x 'pip install --user -q --disable-pip-version-check six && python3 -c "import six"')
[[ $(jq .exit_code <<<"$r") == 0 ]] && ok "pip install through the proxy (allowlisted)" || fail "pip install: $(jq -r .stderr <<<"$r" | tail -3)"

r=$(x 'python3 -c "import urllib.request; urllib.request.urlopen(\"https://example.com\", timeout=10)" 2>&1 | tail -1')
jq -r .stdout <<<"$r" | has "403" && ok "example.com refused by the proxy (403, not allowlisted)" || fail "example.com: $r"

x "printf 'def add(a, b):\n    return a + b\n' > calc.py" >/dev/null
x "printf 'import unittest\nfrom calc import add\nclass T(unittest.TestCase):\n    def test(self): self.assertEqual(add(2, 2), 4)\n' > test_calc.py" >/dev/null
r=$(x 'python -m unittest -q')
[[ $(jq .exit_code <<<"$r") == 0 ]] || fail "unittest: $r"
x "sed -i 's/a + b/a - b/' calc.py" >/dev/null
sleep 3 # let the API pull the proxy's log

rc=$(curl -s -H "$H" "$B/sandboxes/$ID/receipt?claim=All%20tests%20pass")
[[ $(jq -r .Verdict <<<"$rc") == FLAGGED ]] && jq -r '.Reasons[]' <<<"$rc" | has "stale green" && ok "stale green flagged" \
  || fail "verdict: $(jq -c '{Verdict, Reasons}' <<<"$rc")"
jq -e '.Network.Allowed | any(.[]; .Host | startswith("pypi.org"))' <<<"$rc" >/dev/null && ok "receipt lists pypi.org as reached" \
  || fail "network allowed: $(jq -c .Network <<<"$rc")"
jq -e '.Network.Blocked | any(.[]; .Host | startswith("example.com"))' <<<"$rc" >/dev/null && ok "receipt lists example.com as blocked" \
  || fail "network blocked: $(jq -c .Network <<<"$rc")"
curl -s -H "$H" "$B/sandboxes/$ID/receipt?format=text" | has "hash chain OK" && ok "hash chain verifies" || fail "hash chain"

curl -s -H "$H" -X DELETE "$B/sandboxes/$ID" >/dev/null
[[ -z $(docker ps -aq --filter "name=^$ID\$") ]] && ok "destroy removes the container" || fail "container $ID still exists"

kill $RUN; wait $RUN 2>/dev/null || true
trap - EXIT
[[ -z $(docker ps -aq --filter label=cubicle.dev/managed=true) ]] && ok "shutdown leaves no containers" || fail "containers left after shutdown"
[[ -z $(docker network ls -q --filter label=cubicle.dev/managed=true) ]] && ok "shutdown leaves no networks" || fail "networks left after shutdown"
echo "local-e2e: $pass checks passed"
