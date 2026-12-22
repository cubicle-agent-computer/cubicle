#!/usr/bin/env bash
# The review path end to end (plan Day 13), on Docker only: a loopback review instance, four
# real commits (Spec I), attest, and receipt verify -strict on another "machine" (a fresh
# process with only the pinned bundle, the policy and the Git store), all through the installed
# command (scripts/cubicle); then the manual pull request workflow's steps, offline, against a
# GitHub-like origin and a pull request fixture (plan Day 16).
# REVIEW_E2E_BIN=~/.cubicle/bin tests an install instead of a fresh build.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
PORT=${PORT:-8795}; URL=http://127.0.0.1:$PORT; T=$PWD/.cache/review-e2e
rm -rf "$T" && mkdir -p "$T/bin" "$T/proofs"
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-46s %s\n' "$1" "${2:-}"; }
ms() { echo $(( ($(date +%s%N) - $1) / 1000000 )); }

if [ -n "${REVIEW_E2E_BIN:-}" ]; then BIN=$REVIEW_E2E_BIN
else BIN=$T/bin
  (cd api && go build -o "$BIN/cubicle-api" . && go build -o "$BIN/cubicle-attest" ./cmd/attest && go build -o "$BIN/cubicle-receipt" ./cmd/receipt)
  cp scripts/cubicle "$BIN/"
fi
IMG=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}' 2>/dev/null) || fail "python:3.12-slim is not pulled"
before=$(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort)
cp examples/review/policy.json "$T/policy.json"
KEY=rk-$(openssl rand -hex 16) TOKEN=rt-$(openssl rand -hex 24)

# The launcher's defaults: Docker backend, keys and audit logs under $CUBICLE_HOME/review.
env -u CUBICLE_EGRESS_URL -u CUBICLE_DOCKER_NETWORK -u CUBICLE_EGRESS_TOKEN -u CUBICLE_BACKEND \
  -u CUBICLE_AUDIT_DIR -u CUBICLE_RECEIPT_KEY -u CUBICLE_RECEIPT_PQ_KEY -u CUBICLE_RECEIPT_KMS_KEY -u CUBICLE_AUDIT_BUCKET \
  CUBICLE_HOME="$T/home" CUBICLE_API_KEY="$KEY" CUBICLE_REVIEW_TOKEN="$TOKEN" CUBICLE_ADDR=127.0.0.1:$PORT \
  CUBICLE_REVIEW_MANIFEST_SHA256=$(sha256sum "$T/policy.json" | cut -d' ' -f1) CUBICLE_DOCKER_IMAGE="$IMG" \
  "$BIN/cubicle" review-server >"$T/api.log" 2>&1 & API_PID=$!
cleanup() {
  kill $API_PID 2>/dev/null || true
  wait $API_PID 2>/dev/null || true
  for c in $(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort); do
    has -qx "$c" <<<"$before" || docker rm -f "$c" >/dev/null
  done
}
trap cleanup EXIT
for _ in $(seq 1 100); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
echo "review-e2e"
grep -q "review profile: POST /reviews only" "$T/api.log" || fail "not in the review profile: $(cat "$T/api.log")"
! grep -q -e "$KEY" -e "$TOKEN" "$T/api.log" || fail "a credential is in the start-up log"
# Pin the bundle before the first candidate; from here the verifier trusts only this file.
curl -sf "$URL/receipt-key.pem" > "$T/pinned.pem"
[ "$(grep -c 'BEGIN PUBLIC KEY' "$T/pinned.pem")" = 2 ] || fail "bundle should hold P-384 + ML-DSA-65"
[ "$(stat -c %a "$T/home/review")" = 700 ] && [ -s "$T/home/review/receipt-key.pem" ] && [ -s "$T/home/review/receipt-key-mldsa.pem" ] && [ -d "$T/home/review/audit" ] ||
  fail "review keys and audit logs should be in a private \$CUBICLE_HOME/review"
ok "review instance" "cubicle review-server: loopback, review routes only, bundle pinned"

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
  set +e; "$BIN/cubicle" attest -url "$URL" -git "$T/store.git" -head "$1" -repo-id $REPO -pr $PR -review-id "$2" \
    -manifest "${4:-$T/policy.json}" -pub "$T/pinned.pem" -o "$3" -format json; local rc=$?; set -e; return $rc
}
verify() { # verify PROOF HEAD REVIEW_ID [MANIFEST] -> prints JSON
  set +e; "$BIN/cubicle" verify -strict -git "$T/store.git" -head "$2" -repo-id $REPO -pr $PR -review-id "$3" \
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

set +e; "$BIN/cubicle" attest -url "$URL" -git "$T/store.git" -head "$B" -repo-id $REPO -pr $PR -manifest "$T/policy.json" \
  -pub "$T/pinned.pem" -o "$T/proofs/B.json" >/dev/null 2>&1; rc=$?; set -e
[ $rc = 2 ] && cmp -s <(verify "$T/proofs/B.json" "$B" "$RB" | field reason) <(echo MATCHED) || fail "existing proof: exit $rc"
ok "existing proof path" "refused (exit 2), B's proof untouched"
out=$(attest "$B" "$(openssl rand -hex 16)" "$T/proofs/B2.json" "$T/other-policy.json" 2>&1) && rc=0 || rc=$?
[ $rc = 2 ] && [ ! -e "$T/proofs/B2.json" ] && has -q "409" <<<"$out" || fail "unapproved policy: exit $rc $out"
ok "attest with an unapproved policy" "server refuses (409), no proof"

out=$("$BIN/cubicle" verify -pub "$T/pinned.pem" "$T/proofs/B.json") || fail "legacy verify: $out"
has -q "revision" <<<"$out" || fail "legacy text should show the revision: $out"
ok "legacy receipt verify on B's proof" "VERIFIED, revision shown"

# The manual pull request workflow (examples/review/review.yml), offline: the review-pr
# Action's steps (pr.sh), then the receipt Action's strict step (strict.sh). The origin is a
# bare repository with the pull request at refs/pull/$PR/head; the proof sits in a separate
# evidence commit. A fixture cannot replace the live trial on GitHub.
GH=$T/gh; mkdir -p "$GH"
"${G[@]}" clone -q --bare "$W" "$GH/origin.git"
git -C "$GH/origin.git" update-ref "refs/pull/$PR/head" "$B"
git -C "$GH/origin.git" update-ref refs/heads/main "$A"   # the pull request branches from the tip of main
E=$GH/evidence; mkdir -p "$E/proofs"; "${G[@]}" -C "$E" init -q
cp "$T/proofs/B.json" "$E/proofs/$RB.json"
"${G[@]}" -C "$E" add -A && "${G[@]}" -C "$E" commit -qm "proof for review $RB"; EV=$("${G[@]}" -C "$E" rev-parse HEAD)
"${G[@]}" -C "$E" push -q "$GH/origin.git" HEAD:refs/heads/evidence
"${G[@]}" clone -q --depth 1 "file://$GH/origin.git" "$GH/workspace"   # shallow, as actions/checkout leaves it
pr_json() { # pr_json HEAD [STATE] [HEAD_REPO_ID]
  printf '{"number":%s,"state":"%s","base":{"ref":"main","repo":{"id":%s,"full_name":"acme/pages"}},"head":{"sha":"%s","repo":{"id":%s}}}' \
    "$PR" "${2:-open}" "$REPO" "$1" "${3:-$REPO}" > "$GH/pr.json"
}
# pr.sh refuses its fixture inside Actions; this stage plays a run outside them, so CI can run it too.
GA=${GITHUB_ACTIONS-unset}; unset GITHUB_ACTIONS
export GH_REPO=acme/pages CUBICLE_PR_FIXTURE=$GH/pr.json SRC_REPO=$GH/workspace
P=.github/actions/receipt/pr.sh
run=0
fetch() { # fetch HEAD REVIEW_ID EVIDENCE: a fresh run directory D; the evidence state in STATE
  run=$((run+1)); D=$GH/run$run; mkdir -p "$D"
  STATE=$("$P" fetch "$PR" "$1" "$3" "$2" "$D/store.git" "$D/proof.json")
}
strict() { # strict HEAD REVIEW_ID UNAVAILABLE [VERIFIER] -> the step's exit code
  mkdir -p "$D/out"; : > "$D/out.env"; : > "$D/summary.md"
  set +e
  VERIFIER=${4:-$BIN/cubicle-receipt} RECEIPT=$D/proof.json PUB=$T/pinned.pem POLICY=$T/policy.json STORE=$D/store.git \
    HEAD=$1 REPO_ID=$REPO PR=$PR REVIEW_ID=$2 UNAVAILABLE=$3 RECHECK=true ADVISORY=true LABEL= OUT=$D/out \
    GITHUB_OUTPUT=$D/out.env GITHUB_STEP_SUMMARY=$D/summary.md .github/actions/receipt/strict.sh > "$D/strict.log" 2>&1
  local rc=$?; set -e; return $rc
}
shows() { # shows NAME RC WANT_RC DECISION REASON [TEXT...]: outputs and summary agree
  local n=$1 rc=$2 want=$3 d=$4 r=$5; shift 5
  [ "$rc" = "$want" ] || fail "$n: exit $rc, want $want: $(cat "$D/strict.log" "$D/summary.md")"
  has -qx "decision=$d" < "$D/out.env" && has -qx "reason=$r" < "$D/out.env" || fail "$n: outputs $(cat "$D/out.env")"
  has -q "Cubicle review: $d" < "$D/summary.md" || fail "$n: summary $(cat "$D/summary.md")"
  if [ "$d" = PASS ]; then has -q "✅" < "$D/summary.md" || fail "$n: no green mark"
  elif has -q "✅" < "$D/summary.md"; then fail "$n: green mark on $d"; fi
  for t in "$@"; do has -qF -- "$t" < "$D/summary.md" || fail "$n: no \"$t\" in $(cat "$D/summary.md")"; done
}

pr_json "$B"
[ "$("$P" resolve "$PR" main)" = "$REPO $B" ] || fail "resolve"
fetch "$B" "$RB" "$EV" && [ "$STATE" = available ] && cmp -s "$D/proof.json" "$T/proofs/B.json" &&
  [ "$(git -C "$D/store.git" rev-parse refs/cubicle/head)" = "$B" ] || fail "fetch B"
strict "$B" "$RB" "" && rc=0 || rc=$?
shows "PR at B" $rc 0 PASS MATCHED "$B" "Advisory review"
has -qx "reviewed-head=$B" < "$D/out.env" || fail "reviewed-head output: $(cat "$D/out.env")"
ok "PR workflow: unchanged PR" "PASS, full head and advisory note in the summary"

fetch "$B" "$RB" "$EV"; pr_json "$C"   # pushed while the proof was being checked
strict "$B" "$RB" "" && rc=0 || rc=$?
shows "moved during the run" $rc 4 SUPERSEDED HEAD_MOVED "${C:0:12}" "was PASS"
ok "PR workflow: head moved before the summary" "SUPERSEDED, not green"

git -C "$GH/origin.git" update-ref "refs/pull/$PR/head" "$C"
[ "$("$P" resolve "$PR" main)" = "$REPO $C" ] && fetch "$C" "$RB" "$EV" && [ "$STATE" = available ] || fail "fetch C"
strict "$C" "$RB" "" && rc=0 || rc=$?
shows "updated PR, old proof" $rc 4 MISMATCH HEAD_MISMATCH "${B:0:12}" "${C:0:12}" "cubicle attest"
ok "PR workflow: updated PR with the previous proof" "MISMATCH HEAD_MISMATCH, both short IDs"

fetch "$C" "$(openssl rand -hex 16)" "$EV"; [ "$STATE" = missing ] || fail "no proof: $STATE"
strict "$C" "$RB" missing && rc=0 || rc=$?
shows "no proof" $rc 2 ERROR NO_EVIDENCE "No proof was published" "-head $C"
strict "$C" "$RB" "" && rc=0 || rc=$?
shows "no proof file" $rc 2 ERROR NO_EVIDENCE "No proof was published"
fetch "$C" "$RB" "$(openssl rand -hex 20)"; [ "$STATE" = access ] || fail "unreadable evidence: $STATE"
strict "$C" "$RB" access && rc=0 || rc=$?
shows "no access" $rc 2 ERROR NO_ACCESS "could not be read"
ok "PR workflow: no proof / unreadable evidence" "ERROR NO_EVIDENCE / NO_ACCESS, with the next step"

printf '#!/bin/sh\n[ "$1" = summary ] && exec "%s" "$@"\nkill -SEGV $$\n' "$BIN/cubicle-receipt" > "$GH/crash"
printf '#!/bin/sh\n[ "$1" = summary ] && exec "%s" "$@"\nexit 0\n' "$BIN/cubicle-receipt" > "$GH/silent"
chmod 755 "$GH/crash" "$GH/silent"
fetch "$C" "$RB" "$EV"
for v in crash silent; do
  strict "$C" "$RB" "" "$GH/$v" && rc=0 || rc=$?
  shows "verifier $v" $rc 2 ERROR VERIFIER_FAILED "without a usable result"
done
strict main "$RB" "" && rc=0 || rc=$?
shows "malformed head input" $rc 2 ERROR VERIFIER_FAILED "could not be produced"
rm "$CUBICLE_PR_FIXTURE"
strict "$C" "$RB" "" && rc=0 || rc=$?
shows "head unreadable" $rc 2 ERROR NO_ACCESS
ok "PR workflow: verifier crash, silent exit 0, bad input, head unreadable" "ERROR, never green"

refuse() { local name=$1; shift; set +e; "$@" >/dev/null 2>&1; local rc=$?; set -e; [ $rc = 2 ] || fail "$name: exit $rc, want 2"; }
pr_json "$C" closed;           refuse "closed PR" "$P" resolve "$PR" main
pr_json "$C" open 999;         refuse "fork PR" "$P" resolve "$PR" main
pr_json "$C";                  refuse "other base" "$P" resolve "$PR" release
refuse "evidence on the PR branch" fetch "$C" "$RB" "$A"
refuse "fixture inside Actions" env GITHUB_ACTIONS=true "$P" head "$PR"
refuse "malformed review ID" fetch "$C" "../$RB" "$EV"
refuse "PR moved before the fetch" fetch "$B" "$RB" "$EV"
ok "PR workflow: refusals" "closed, fork, other base, moved, evidence on the branch, fixture in Actions"
unset GH_REPO CUBICLE_PR_FIXTURE SRC_REPO
[ "$GA" = unset ] || export GITHUB_ACTIONS=$GA
printf 'A=%s\nB=%s\nC=%s\nD=%s\nRA=%s\nRB=%s\nRC=%s\nREPO=%s\nPR=%s\n' "$A" "$B" "$C" "$D" "$RA" "$RB" "$RC" "$REPO" "$PR" > "$T/ids.env"

gone "the run"
[ -z "$(find "$T/proofs" -name '.proof-*')" ] || fail "temporary proof files left"
ok "cleanup" "no review containers or temporary files left"
echo PASS
