#!/usr/bin/env bash
# The signed mutation proof end to end, on Docker only: the reference fix (A -> B, see
# examples/review), mutated in a sandbox with no network, through the installed command.
# With only the agent's own test the proof shows the change can be undone without any check
# noticing; the reviewer's policy catches that, and one surviving bug names the missing test.
# MUTATE_E2E_BIN=~/.cubicle/bin tests an install instead of a fresh build.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
T=$PWD/.cache/mutate-e2e
rm -rf "$T" && mkdir -p "$T"
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-44s %s\n' "$1" "${2:-}"; }
if [ -n "${MUTATE_E2E_BIN:-}" ]; then BIN=$MUTATE_E2E_BIN
else BIN=$T/bin; mkdir -p "$BIN"
  (cd api && go build -o "$BIN/cubicle-mutate" ./cmd/mutate && go build -o "$BIN/cubicle-receipt" ./cmd/receipt)
  cp scripts/cubicle "$BIN/"
fi
IMG=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}' 2>/dev/null) || fail "python:3.12-slim is not pulled"
before=$(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=mut- | sort)
trap 'for c in $(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=mut- | sort); do has -qx "$c" <<<"$before" || docker rm -f "$c" >/dev/null; done' EXIT
echo "mutate-e2e"

G=(git -c user.name=mutate-e2e -c user.email=mutate-e2e@example.invalid -c commit.gpgsign=false -c init.defaultBranch=main)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
W=$T/work; mkdir -p "$W"; "${G[@]}" -C "$W" init -q
printf 'def next_token(page):\n    return page[-1]\n' > "$W/pages.py"
printf 'import unittest\nfrom pages import next_token\n\n\nclass Pages(unittest.TestCase):\n    def test_nonempty(self):\n        self.assertEqual(next_token([4, 9]), 9)\n' > "$W/test_pages.py"
"${G[@]}" -C "$W" add -A && "${G[@]}" -C "$W" commit -qm "A"; A=$("${G[@]}" -C "$W" rev-parse HEAD)
printf 'def next_token(page):\n    return page[-1] if page else None\n' > "$W/pages.py"
"${G[@]}" -C "$W" commit -qam "B: handle the empty page"; B=$("${G[@]}" -C "$W" rev-parse HEAD)
"${G[@]}" clone -q --bare "$W" "$T/store.git"

umask 077
"$BIN/cubicle" receipt pubkey -key "$T/k.pem" -pq-key "$T/pq.pem" > "$T/pinned.pem"
cp examples/review/policy.json "$T/reviewer.json"
python3 -c 'import json,sys; p=json.load(open(sys.argv[1])); p["checks"]=p["checks"][:1]; json.dump(p, open(sys.argv[2], "w"))' "$T/reviewer.json" "$T/agent.json"
# The sandbox itself: nobody, read-only root, no network (each check must pass on B).
python3 - "$T/agent.json" "$T/sandbox.json" <<'PY'
import json, sys
p = json.load(open(sys.argv[1]))
p["checks"] += [
    {"name": "nobody", "run": "test \"$(id -u)\" = 65534"},
    {"name": "read-only root", "run": "! touch /etc/cubicle 2>/dev/null"},
    {"name": "no network", "run": "! python3 -c 'import socket; socket.create_connection((\"1.1.1.1\", 53), 2)' 2>/dev/null"},
]
json.dump(p, open(sys.argv[2], "w"))
PY
REPO=123456 PR=7
run() { # run POLICY OUT [flags] -> output in $T/out, exit code returned
  set +e; "$BIN/cubicle" mutate run -git "$T/store.git" -base "$A" -head "$B" -repo-id $REPO -pr $PR -manifest "$1" \
    -image "${IMG_OVERRIDE:-$IMG}" -key "$T/k.pem" -pq-key "$T/pq.pem" -o "$2" "${@:3}" > "$T/out" 2> "$T/err"; local rc=$?; set -e; return $rc
}
rid() { python3 -c 'import json,base64,sys; e=json.load(open(sys.argv[1])); print(json.loads(base64.b64decode(e["payload"]))["subject"]["review_id"])' "$1"; }
verify() { # verify PROOF HEAD REVIEW_ID POLICY -> exit code
  set +e; "$BIN/cubicle" mutate verify -git "$T/store.git" -base "$A" -head "$2" -repo-id $REPO -pr $PR -review-id "$3" \
    -manifest "$4" -pub "$T/pinned.pem" "$1" > "$T/out" 2> "$T/err"; local rc=$?; set -e; return $rc
}
gone() { [ -z "$(comm -13 <(echo "$before") <(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=mut- | sort))" ] || fail "sandbox left behind after $1"; }

t=$(date +%s%N); run "$T/agent.json" "$T/agent.proof" && rc=0 || rc=$?
[ $rc = 0 ] || fail "agent policy: exit $rc $(cat "$T/out" "$T/err")"
for want in "caught 3 of 5 bugs" "!! Every approved check passes with this change undone at pages.py:2" \
  "SURVIVED  pages.py:2     return page[-1]" "this is the line before the change" "SURVIVED  pages.py:2     return page[+1] if page else None"; do
  has -qF -- "$want" < "$T/out" || fail "agent policy: no \"$want\" in $(cat "$T/out")"
done
[ "$(stat -c %a "$T/agent.proof")" = 600 ] || fail "proof should be 0600"
gone "the agent run"; ok "agent's own test" "3 of 5; the fix can be undone unnoticed ($(( ($(date +%s%N) - t) / 1000000 )) ms)"

run "$T/reviewer.json" "$T/reviewer.proof" && rc=0 || rc=$?
[ $rc = 0 ] && has -qF "caught 4 of 5 bugs" < "$T/out" && ! has -qF "!!" < "$T/out" &&
  has -qF "SURVIVED  pages.py:2     return page[+1] if page else None" < "$T/out" || fail "reviewer policy: $(cat "$T/out" "$T/err")"
ok "reviewer's policy" "4 of 5; the survivor names the missing test"

run "$T/sandbox.json" "$T/sandbox.proof" && rc=0 || rc=$?
[ $rc = 0 ] && has -qF "caught 3 of 5 bugs" < "$T/out" || fail "sandbox checks: $(cat "$T/out" "$T/err")"
ok "inside the sandbox" "nobody, read-only root, no network"

R=$(rid "$T/agent.proof")
verify "$T/agent.proof" "$B" "$R" "$T/agent.json" && rc=0 || rc=$?
[ $rc = 0 ] && has -qF "caught 3 of 5 bugs" < "$T/out" || fail "verify: exit $rc $(cat "$T/out" "$T/err")"
verify "$T/agent.proof" "$B" "$R" "$T/reviewer.json" && rc=0 || rc=$?; [ $rc = 4 ] || fail "other policy: exit $rc"
verify "$T/agent.proof" "$A" "$R" "$T/agent.json" && rc=0 || rc=$?; [ $rc = 4 ] || fail "other head: exit $rc"
verify "$T/agent.proof" "$B" "$(openssl rand -hex 16)" "$T/agent.json" && rc=0 || rc=$?; [ $rc = 4 ] || fail "other review: exit $rc"
python3 - "$T/agent.proof" "$T/tampered.proof" <<'PY'
import base64, json, sys
env = json.load(open(sys.argv[1]))
body = json.loads(base64.b64decode(env["payload"]))
for m in body["mutants"]:
    m["outcome"], m["killed_by"], m["how"] = "killed", "visible", "exit 1"
body["killed"], body["survived"] = len(body["mutants"]), 0
env["payload"] = base64.b64encode(json.dumps(body).encode()).decode()
json.dump(env, open(sys.argv[2], "w"))
PY
verify "$T/tampered.proof" "$B" "$R" "$T/agent.json" && rc=0 || rc=$?; [ $rc = 3 ] || fail "tampered: exit $rc"
ok "offline verify" "valid 0; other policy, head, review 4; 5 of 5 forged 3"

printf '{"version": 1, "workdir": "/workspace", "checks": [{"name": "broken", "run": "false"}]}' > "$T/broken.json"
run "$T/broken.json" "$T/broken.proof" && rc=0 || rc=$?
[ $rc = 2 ] && has -qF "fails without any mutation: broken" < "$T/err" && [ ! -e "$T/broken.proof" ] || fail "baseline: exit $rc $(cat "$T/err")"
run "$T/agent.json" "$T/agent.proof" && rc=0 || rc=$?
[ $rc = 2 ] && has -qF "never overwritten" < "$T/err" || fail "existing proof: exit $rc"
IMG_OVERRIDE=python:3.12-slim run "$T/agent.json" "$T/tag.proof" && rc=0 || rc=$?
[ $rc = 2 ] && [ ! -e "$T/tag.proof" ] || fail "unpinned image: exit $rc"
run "$T/reviewer.json" "$T/gate.proof" -min-score 0.9 && rc=0 || rc=$?
[ $rc = 1 ] && [ -s "$T/gate.proof" ] || fail "min-score: exit $rc"
ok "refusals" "failing baseline, existing proof, unpinned image; -min-score gate exits 1"

gone "the run"; ok "cleanup" "no sandbox left"
echo PASS
