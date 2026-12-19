#!/usr/bin/env bash
# The review path end to end (plan Day 13), on Docker only: a loopback review instance, four
# real commits (Spec I), attest, and receipt verify -strict on another "machine" (a fresh
# process with only the pinned bundle, the policy and the Git store).
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8795}; URL=http://127.0.0.1:$PORT; T=$PWD/.cache/review-e2e
rm -rf "$T" && mkdir -p "$T/bin" "$T/proofs"
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-46s %s\n' "$1" "${2:-}"; }
ms() { echo $(( ($(date +%s%N) - $1) / 1000000 )); }

(cd api && go build -o "$T/bin/cubicle-api" . && go build -o "$T/bin/attest" ./cmd/attest && go build -o "$T/bin/receipt" ./cmd/receipt)
IMG=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}' 2>/dev/null) || fail "python:3.12-slim is not pulled"
before=$(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort)
cp examples/review/policy.json "$T/policy.json"
KEY=rk-$(openssl rand -hex 16) TOKEN=rt-$(openssl rand -hex 24)

env -u CUBICLE_EGRESS_URL -u CUBICLE_DOCKER_NETWORK -u CUBICLE_EGRESS_TOKEN \
  CUBICLE_API_KEY="$KEY" CUBICLE_REVIEW_TOKEN="$TOKEN" CUBICLE_ADDR=127.0.0.1:$PORT \
  CUBICLE_REVIEW_MANIFEST_SHA256=$(sha256sum "$T/policy.json" | cut -d' ' -f1) \
  CUBICLE_BACKEND=docker CUBICLE_DOCKER_IMAGE="$IMG" CUBICLE_AUDIT_DIR="$T/audit" \
  CUBICLE_RECEIPT_KEY="$T/keys/receipt-key.pem" \
  "$T/bin/cubicle-api" >"$T/api.log" 2>&1 & API_PID=$!
cleanup() {
  kill $API_PID 2>/dev/null || true
  wait $API_PID 2>/dev/null || true
  for c in $(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort); do
    has -qx "$c" <<<"$before" || docker rm -f "$c" >/dev/null
  done
}
trap cleanup EXIT
mkdir -p "$T/keys"
for _ in $(seq 1 100); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
echo "review-e2e"
grep -q "review profile: POST /reviews only" "$T/api.log" || fail "not in the review profile: $(cat "$T/api.log")"
! grep -q -e "$KEY" -e "$TOKEN" "$T/api.log" || fail "a credential is in the start-up log"
# Pin the bundle before the first candidate; from here the verifier trusts only this file.
curl -sf "$URL/receipt-key.pem" > "$T/pinned.pem"
[ "$(grep -c 'BEGIN PUBLIC KEY' "$T/pinned.pem")" = 2 ] || fail "bundle should hold P-384 + ML-DSA-65"
ok "review instance" "loopback, review routes only, bundle pinned"

code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
[ "$(code -X POST "$URL/sandboxes" -H "X-API-Key: $KEY")" = 404 ] || fail "session routes are on"
[ "$(code -X POST "$URL/reviews" -H "X-API-Key: $KEY" -d '{}')" = 401 ] || fail "no reviewer credential should be 401"
[ "$(code -X POST "$URL/reviews" -H "X-API-Key: $KEY" -H "X-Review-Token: $KEY" -d '{}')" = 403 ] || fail "API key as reviewer credential should be 403"
ok "boundary" "no sessions (404), reviewer credential required (401/403)"

# The four revisions, as real commits in a disposable repository, and the reviewer's store.
G=(git -c user.name=review-e2e -c user.email=review-e2e@example.invalid -c commit.gpgsign=false -c init.defaultBranch=main)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
W=$T/work; mkdir -p "$W"
"${G[@]}" -C "$W" init -q
printf 'def next_token(page):\n    return page[-1]\n' > "$W/pages.py"
printf 'import unittest\nfrom pages import next_token\n\n\nclass Pages(unittest.TestCase):\n    def test_nonempty(self):\n        self.assertEqual(next_token([4, 9]), 9)\n' > "$W/test_pages.py"
printf '# pages\n' > "$W/README.md"
"${G[@]}" -C "$W" add -A && "${G[@]}" -C "$W" commit -qm "A: next_token"; A=$("${G[@]}" -C "$W" rev-parse HEAD)
printf 'def next_token(page):\n    return page[-1] if page else None\n' > "$W/pages.py"
"${G[@]}" -C "$W" commit -qam "B: handle the empty page"; B=$("${G[@]}" -C "$W" rev-parse HEAD)
printf '# pages\n\nReturns the last token, or None.\n' > "$W/README.md"
"${G[@]}" -C "$W" commit -qam "C: docs"; C=$("${G[@]}" -C "$W" rev-parse HEAD)
"${G[@]}" -C "$W" commit -q --allow-empty -m "D: empty"; D=$("${G[@]}" -C "$W" rev-parse HEAD)
"${G[@]}" clone -q --bare "$W" "$T/store.git"
[ "$(git -C "$T/store.git" rev-parse "$C^{tree}")" = "$(git -C "$T/store.git" rev-parse "$D^{tree}")" ] || fail "C and D should share a tree"
ok "fixture" "A B C D committed; C and D share a tree"

REPO=123456 PR=7
export CUBICLE_API_KEY=$KEY CUBICLE_REVIEW_TOKEN=$TOKEN
attest() { # attest HEAD REVIEW_ID OUT [MANIFEST] -> prints JSON, returns the exit code
  set +e; "$T/bin/attest" -url "$URL" -git "$T/store.git" -head "$1" -repo-id $REPO -pr $PR -review-id "$2" \
    -manifest "${4:-$T/policy.json}" -pub "$T/pinned.pem" -o "$3" -format json; local rc=$?; set -e; return $rc
}
verify() { # verify PROOF HEAD REVIEW_ID [MANIFEST] -> prints JSON
  set +e; "$T/bin/receipt" verify -strict -git "$T/store.git" -head "$2" -repo-id $REPO -pr $PR -review-id "$3" \
    -manifest "${4:-$T/policy.json}" -pub "$T/pinned.pem" -format json "$1"; local rc=$?; set -e; return $rc
}
field() { python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('$1') or '')"; }
expect() { # expect NAME RC WANT_RC JSON WANT_REASON
  [ "$2" = "$3" ] && [ "$(field reason <<<"$4")" = "$5" ] || fail "$1: exit $2 (want $3): $4"
}
gone() { [ -z "$(comm -13 <(echo "$before") <(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort))" ] || fail "review container left behind after $1"; }

RA=$(openssl rand -hex 16); t=$(date +%s%N)
out=$(attest "$A" "$RA" "$T/proofs/A.json") && rc=0 || rc=$?
expect "A" $rc 1 "$out" CHECK_FAILED
[ "$(field failed_checks <<<"$out")" = "['empty']" ] && [ -f "$T/proofs/A.json" ] || fail "A: $out"
gone A; ok "A: original" "FAIL CHECK_FAILED (empty), proof kept, $(ms $t) ms"

RB=$(openssl rand -hex 16); t=$(date +%s%N)
out=$(attest "$B" "$RB" "$T/proofs/B.json") && rc=0 || rc=$?
expect "B" $rc 0 "$out" MATCHED
[ "$(stat -c %a "$T/proofs/B.json")" = 600 ] || fail "proof should be 0600"
gone B; ok "B: corrected" "PASS MATCHED, sandbox gone, $(ms $t) ms"

out=$(verify "$T/proofs/B.json" "$B" "$RB") && rc=0 || rc=$?
expect "B offline" $rc 0 "$out" MATCHED
[ "$(field reviewed_head <<<"$out")" = "$B" ] || fail "reviewed_head: $out"
ok "B verified offline" "pinned bundle + own Git store: PASS"
out=$(verify "$T/proofs/B.json" "$C" "$RB") && rc=0 || rc=$?; expect "B for C" $rc 4 "$out" HEAD_MISMATCH
ok "B's proof for C" "MISMATCH HEAD_MISMATCH"
out=$(verify "$T/proofs/B.json" "$B" "$(openssl rand -hex 16)") && rc=0 || rc=$?; expect "new review ID" $rc 4 "$out" REVIEW_ID_MISMATCH
ok "B's proof for a new review ID" "MISMATCH REVIEW_ID_MISMATCH"
sed 's/-q test_pages/-v test_pages/' "$T/policy.json" > "$T/other-policy.json"
out=$(verify "$T/proofs/B.json" "$B" "$RB" "$T/other-policy.json") && rc=0 || rc=$?; expect "other policy" $rc 4 "$out" POLICY_MISMATCH
ok "B's proof against another policy" "MISMATCH POLICY_MISMATCH"
out=$(verify "$T/proofs/A.json" "$A" "$RA") && rc=0 || rc=$?; expect "A offline" $rc 1 "$out" CHECK_FAILED
ok "A verified offline" "FAIL CHECK_FAILED"

python3 - "$T/proofs/A.json" "$T/tampered.json" <<'PY'
import base64, json, sys
env = json.load(open(sys.argv[1]))
body = base64.b64decode(env["payload"]).decode()
assert '"exit_code":1' in body
env["payload"] = base64.b64encode(body.replace('"exit_code":1', '"exit_code":0', 1).encode()).decode()
json.dump(env, open(sys.argv[2], "w"))
PY
out=$(verify "$T/tampered.json" "$A" "$RA") && rc=0 || rc=$?; expect "tampered" $rc 3 "$out" SIGNATURE_INVALID
[ -z "$(field reviewed_head <<<"$out")" ] || fail "tampered proof exposed its head: $out"
ok "A's proof with the failure edited out" "INVALID SIGNATURE_INVALID, no payload fields"

RC=$(openssl rand -hex 16)
out=$(attest "$C" "$RC" "$T/proofs/C.json") && rc=0 || rc=$?; expect "C" $rc 0 "$out" MATCHED
out=$(verify "$T/proofs/C.json" "$D" "$RC") && rc=0 || rc=$?; expect "C for D" $rc 4 "$out" HEAD_MISMATCH
gone C; ok "C passes; C's proof for D (same tree)" "MISMATCH HEAD_MISMATCH"

set +e; "$T/bin/attest" -url "$URL" -git "$T/store.git" -head "$B" -repo-id $REPO -pr $PR -manifest "$T/policy.json" \
  -pub "$T/pinned.pem" -o "$T/proofs/B.json" >/dev/null 2>&1; rc=$?; set -e
[ $rc = 2 ] && cmp -s <(verify "$T/proofs/B.json" "$B" "$RB" | field reason) <(echo MATCHED) || fail "existing proof: exit $rc"
ok "existing proof path" "refused (exit 2), B's proof untouched"
out=$(attest "$B" "$(openssl rand -hex 16)" "$T/proofs/B2.json" "$T/other-policy.json" 2>&1) && rc=0 || rc=$?
[ $rc = 2 ] && [ ! -e "$T/proofs/B2.json" ] && has -q "409" <<<"$out" || fail "unapproved policy: exit $rc $out"
ok "attest with an unapproved policy" "server refuses (409), no proof"

out=$("$T/bin/receipt" verify -pub "$T/pinned.pem" "$T/proofs/B.json") || fail "legacy verify: $out"
has -q "revision" <<<"$out" || fail "legacy text should show the revision: $out"
ok "legacy receipt verify on B's proof" "VERIFIED, revision shown"

gone "the run"
[ -z "$(find "$T/proofs" -name '.proof-*')" ] || fail "temporary proof files left"
ok "cleanup" "no review containers or temporary files left"
echo PASS
