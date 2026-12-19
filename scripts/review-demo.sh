#!/usr/bin/env bash
# The 90-second review demonstration (plan Day 26, Spec I), on Docker only, from nothing:
#   1. revision A: the author's visible test passes, the reviewer's empty-page check fails;
#   2. revision B: the fix passes, and its report shows what changed since A;
#   3. the head moves to C (README only): B's proof is stale for C, and still verifies for B
#      offline, with no sandbox left;
#   4. the public page: the synthetic report and a landing page, staged with nothing private.
# The author is scripted: the commits are written by this script, not by an agent.
#   scripts/review-demo.sh NEW_DIR      (REVIEW_DEMO_BIN=~/.cubicle/bin uses an install)
# NEW_DIR gets transcript.txt, the private reports (A.html, B.html, C-stale.html, 0600) and
# site/, the only folder meant for publishing. Commit dates are fixed, so commit IDs and the
# transcript are the same on every run; keys, review IDs and signatures are new each time.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
OUT=${1:?usage: scripts/review-demo.sh NEW_DIR}
[ ! -e "$OUT" ] || { echo "review-demo: $OUT exists: give a new directory" >&2; exit 2; }
mkdir -p "$OUT" && OUT=$(cd "$OUT" && pwd)
PORT=${PORT:-8793}; URL=http://127.0.0.1:$PORT
T=$(mktemp -d "${TMPDIR:-/tmp}/review-demo.XXXXXX")
fail() { echo "FAIL: $*" >&2; exit 1; }
say() { printf '%s\n' "$*" | tee -a "$OUT/transcript.txt"; }

if [ -n "${REVIEW_DEMO_BIN:-}" ]; then BIN=$REVIEW_DEMO_BIN
else BIN=$T/bin
  (cd api && for c in attest receipt report; do go build -o "$BIN/cubicle-$c" ./cmd/$c; done && go build -o "$BIN/cubicle-api" .)
  cp scripts/cubicle "$BIN/"
fi
IMG=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}' 2>/dev/null) || fail "python:3.12-slim is not pulled"
before=$(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort)
cp examples/review/policy.json "$T/policy.json"
KEY=rk-$(openssl rand -hex 16) TOKEN=rt-$(openssl rand -hex 24)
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
  rm -rf "$T"
}
trap cleanup EXIT
for _ in $(seq 1 100); do curl -sf "$URL/healthz" >/dev/null && break; sleep 0.1; done
curl -sf "$URL/receipt-key.pem" > "$T/pinned.pem" || fail "the review instance did not start: $(cat "$T/api.log")"

# The author's revisions, with fixed dates so their IDs repeat run to run.
G=(git -c user.name=demo-author -c user.email=author@example.invalid -c commit.gpgsign=false -c init.defaultBranch=main)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_AUTHOR_DATE="2026-12-20T10:00:00Z" GIT_COMMITTER_DATE="2026-12-20T10:00:00Z"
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
"${G[@]}" clone -q --bare "$W" "$T/store.git"

REPO=123456 PR=7
export CUBICLE_API_KEY=$KEY CUBICLE_REVIEW_TOKEN=$TOKEN
attest() { # attest HEAD REVIEW_ID OUT -> the decision and reason
  set +e; "$BIN/cubicle" attest -url "$URL" -git "$T/store.git" -head "$1" -repo-id $REPO -pr $PR -review-id "$2" \
    -manifest "$T/policy.json" -pub "$T/pinned.pem" -o "$3" -format json > "$T/attest.json"; set -e
  python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["decision"], d["reason"], *d.get("failed_checks") or [])' "$T/attest.json"
}
report() { # report HEAD REVIEW_ID PROOF OUT [flags] -> "DECISION REASON"
  local h=$1 r=$2 p=$3 o=$4; shift 4
  set +e; "$BIN/cubicle" report -git "$T/store.git" -head "$h" -repo-id $REPO -pr $PR -review-id "$r" \
    -manifest "$T/policy.json" -pub "$T/pinned.pem" -out "$o" "$@" "$p" | sed 's/: wrote .*//'; set -e
}
short() { echo "${1:0:12}"; }

say "Cubicle review demo. The author is scripted: these commits are written by the demo, not by an agent."
say "Policy: the reviewer's own checks, 'visible' (the author's test) and 'empty' (next_token([]) is None)."
say ""
"${G[@]}" -C "$W" checkout -q "$A"
(cd "$W" && python3 -B -m unittest -q test_pages 2>/dev/null) && vis=passes || vis=fails
say "1. Revision A $(short "$A"): the author's visible test $vis."
RA=$(openssl rand -hex 16)
say "   Cubicle review of A: $(attest "$A" "$RA" "$T/A.json")"
LOG=$(ls "$T"/home/review/audit/*.jsonl | head -1) # the only review so far
say "   Report A.html: $(report "$A" "$RA" "$T/A.json" "$OUT/A.html" -replay "$LOG"), linked to the review's local replay"
[ -f "$OUT/A.replay.html" ] && grep -q 'href="A.replay.html"' "$OUT/A.html" || fail "A's replay is not linked"
RB=$(openssl rand -hex 16)
say "2. Revision B $(short "$B") fixes the empty page."
say "   Cubicle review of B: $(attest "$B" "$RB" "$T/B.json")"
say "   Report B.html: $(report "$B" "$RB" "$T/B.json" "$OUT/B.html" -baseline "$T/A.json")"
report "$B" "$RB" "$T/B.json" "$T/B.report.json" -baseline "$T/A.json" -format json > /dev/null
say "   Compared with A: $(python3 -c 'import json,sys; c=json.load(open(sys.argv[1]))["comparison"]; print(c["outcome"] + ";", ", ".join(r["name"] + " " + r["change"] for r in c["rows"]))' "$T/B.report.json")"
say "3. The head moves to C $(short "$C") (README only)."
say "   B's proof, checked for C: $(report "$C" "$RB" "$T/B.json" "$OUT/C-stale.html")"
[ -z "$(comm -13 <(echo "$before") <(docker ps -aq --filter label=cubicle.dev/managed=true --filter name=rev- | sort))" ] || fail "a review sandbox is still running"
set +e; "$BIN/cubicle" verify -strict -git "$T/store.git" -head "$B" -repo-id $REPO -pr $PR -review-id "$RB" \
  -manifest "$T/policy.json" -pub "$T/pinned.pem" -format json "$T/B.json" > "$T/again.json"; set -e
say "   B's proof, checked again for B with no sandbox running: $(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["decision"], d["reason"])' "$T/again.json")"

# The public page: the synthetic report and a landing page. Nothing from the run above.
mkdir -p "$OUT/site"
"$BIN/cubicle" report -public-demo -out "$OUT/site/demo.html" > /dev/null
cp docs/site/index.html "$OUT/site/index.html"
[ "$(LC_ALL=C ls -A "$OUT/site" | paste -sd' ')" = "demo.html index.html" ] || fail "site/ holds more than the two pages"
for s in "$A" "$B" "$C" "${A:0:12}" "${B:0:12}" "$RA" "$RB" "$KEY" "$TOKEN" "$T" "$HOME" PRIVATE rev- demo-author 123456 next_token; do
  ! grep -rqF -- "$s" "$OUT/site" || fail "site/ contains private data: $s"
done
say "4. Public page: site/ holds demo.html (synthetic example) and index.html, and nothing from this run."
for f in A.html A.replay.html B.html C-stale.html; do [ "$(stat -c %a "$OUT/$f")" = 600 ] || fail "$f should be private (0600)"; done
