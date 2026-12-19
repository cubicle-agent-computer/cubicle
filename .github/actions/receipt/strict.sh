#!/usr/bin/env bash
# The receipt Action's strict mode (plan Days 15 to 17): verify -strict, read the pull
# request's head again, then write the restricted summary. Exits 0 only for PASS. Inputs come
# from the environment, never from shell code:
#   VERIFIER RECEIPT PUB POLICY STORE HEAD REPO_ID PR REVIEW_ID   what to verify
#   UNAVAILABLE   "", missing or access: no proof to verify, and why
#   RECHECK       true: read the head again through pr.sh (GH_REPO, GH_TOKEN)
#   ADVISORY LABEL OUT GITHUB_OUTPUT GITHUB_STEP_SUMMARY
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
res=$OUT/cubicle-strict.json md=$OUT/cubicle-strict.md err=$OUT/cubicle-strict.err
rm -f "$res" "$md" "$err"
fallback() { # the summary itself failed: say so, and never pass
  echo "::error::Cubicle review: $1"
  printf 'decision=ERROR\nreason=VERIFIER_FAILED\nreviewed-head=\n' >> "$GITHUB_OUTPUT"
  printf '### ⚠️ Cubicle review: ERROR\n\nThe review summary could not be produced: %s. Nothing was verified for this run.\n' "$1" >> "$GITHUB_STEP_SUMMARY"
  exit 2
}
args=(-repo-id "$REPO_ID" -pr "$PR" -head "$HEAD" -outputs "$GITHUB_OUTPUT")
[ "${ADVISORY:-}" = true ] && args+=(-advisory)
[ -z "${LABEL:-}" ] || args+=(-label "$LABEL")
case ${UNAVAILABLE:-} in
  missing|access) src=(-unavailable "$UNAVAILABLE") ;;
  "")
    if [ ! -e "$RECEIPT" ]; then src=(-unavailable missing)
    else
      "$VERIFIER" verify -strict -git "$STORE" -head "$HEAD" -repo-id "$REPO_ID" -pr "$PR" -review-id "$REVIEW_ID" \
        -manifest "$POLICY" -pub "$PUB" -format json "$RECEIPT" > "$res" 2> "$err"
      rc=$?
      [ ! -s "$err" ] || { echo "verifier diagnostics:"; head -c 4096 "$err"; echo; }
      src=(-exit "$rc" "$res")
    fi ;;
  *) fallback "evidence-unavailable must be empty, missing or access" ;;
esac
if [ "${RECHECK:-}" = true ]; then
  # Read the head again just before the summary: a proof for a head that moved is SUPERSEDED.
  if cur=$("$here/pr.sh" head "$PR"); then args+=(-current-head "$cur"); else src=(-unavailable access); fi
fi
"$VERIFIER" summary "${args[@]}" "${src[@]}" > "$md"
rc=$?
[ -s "$md" ] || fallback "the summary command exited $rc without output"
cat "$md" >> "$GITHUB_STEP_SUMMARY"
echo "Cubicle review: $(sed -n 's/^### [^ ]* Cubicle review: //p' "$md" | head -1) (exit $rc)"
exit $rc
