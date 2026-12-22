#!/usr/bin/env bash
# Pull request plumbing for the strict review (plan Spec E). Reads the pull request from
# GitHub's API and fetches its Git objects and a published proof as data: nothing from the
# pull request runs. Prints only validated values.
#   pr.sh resolve PR BASE   "REPO_ID HEAD" of an open, same-repository pull request into BASE
#   pr.sh head PR           the pull request's current head
#   pr.sh fetch PR HEAD EVIDENCE REVIEW_ID STORE PROOF
#                           the head into a new bare STORE, proofs/REVIEW_ID.json from the
#                           EVIDENCE commit into PROOF; prints available, missing or access
# Env: GH_REPO (owner/name) and GH_TOKEN for the API; SRC_REPO, a repository whose origin is
# the GitHub repository (default $GITHUB_WORKSPACE). CUBICLE_PR_FIXTURE names a pull request
# JSON file for offline tests; it is refused inside GitHub Actions.
set -euo pipefail
die() { echo "pr.sh: $*" >&2; exit 2; }
num() { [[ $1 =~ ^[1-9][0-9]{0,18}$ ]] || die "$2 must be a number"; }
sha() { [[ $1 =~ ^[0-9a-f]{40}$ ]] || die "$2 must be a full commit ID"; }
[[ ${GH_REPO:-} =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || die "GH_REPO must be owner/name"
pr_json() {
  if [ -n "${CUBICLE_PR_FIXTURE:-}" ]; then
    [ "${GITHUB_ACTIONS:-}" != true ] || die "CUBICLE_PR_FIXTURE is for offline tests only"
    cat -- "$CUBICLE_PR_FIXTURE"
  else
    gh api "repos/$GH_REPO/pulls/$1"
  fi
}
cmd=${1:-}; [ $# -eq 0 ] || shift
case $cmd in
  resolve)
    [ $# = 2 ] || die "usage: pr.sh resolve PR BASE"
    num "$1" PR; [[ $2 =~ ^[A-Za-z0-9._/-]{1,200}$ ]] || die "BASE must be a branch name"
    json=$(pr_json "$1") || die "could not read pull request $1"
    out=$(jq -er --arg repo "$GH_REPO" --argjson pr "$1" --arg base "$2" '
      if .number != $pr then error("the API returned another pull request")
      elif .state != "open" then error("the pull request is not open")
      elif .base.repo.full_name != $repo then error("the pull request is not into " + $repo)
      elif .base.ref != $base then error("the pull request is not into " + $base)
      elif (.head.repo.id // null) != .base.repo.id then error("the head is in another repository: forks are out of scope")
      else "\(.base.repo.id) \(.head.sha)" end' <<<"$json") || die "pull request $1 cannot be reviewed"
    read -r id head <<<"$out"
    num "$id" "the repository ID"; sha "$head" "the head"
    echo "$id $head" ;;
  head)
    [ $# = 1 ] || die "usage: pr.sh head PR"
    num "$1" PR
    json=$(pr_json "$1") || die "could not read pull request $1"
    head=$(jq -er --argjson pr "$1" 'if .number == $pr then .head.sha else error("another pull request") end' <<<"$json") || die "no head for pull request $1"
    sha "$head" "the head"; echo "$head" ;;
  fetch)
    [ $# = 6 ] || die "usage: pr.sh fetch PR HEAD EVIDENCE REVIEW_ID STORE PROOF"
    pr=$1 head=$2 ev=$3 rid=$4 store=$5 proof=$6
    num "$pr" PR; sha "$head" HEAD; sha "$ev" EVIDENCE; [[ $rid =~ ^[0-9a-f]{32}$ ]] || die "REVIEW_ID must be 32 lowercase hex"
    src=${SRC_REPO:-${GITHUB_WORKSPACE:?set SRC_REPO or GITHUB_WORKSPACE}}
    [ ! -e "$store" ] && [ ! -e "$proof" ] || die "STORE and PROOF must be new paths"
    git -C "$src" fetch -q --no-tags origin "+refs/pull/$pr/head:refs/cubicle/pr-$pr" || die "could not fetch pull request $pr"
    got=$(git -C "$src" rev-parse --verify -q "refs/cubicle/pr-$pr^{commit}") || die "no commit for pull request $pr"
    [ "$got" = "$head" ] || die "pull request $pr is at $got, not $head: it moved, run again"
    git init -q --bare "$store"
    git -C "$store" fetch -q --no-tags --update-shallow "$src" "refs/cubicle/pr-$pr:refs/cubicle/head"   # actions/checkout leaves src shallow
    [ "$(git -C "$store" rev-parse --verify -q "refs/cubicle/head^{commit}")" = "$head" ] || die "the store does not hold $head"
    # The proof is data from a separate evidence commit, never from the pull request's branch.
    if ! git -C "$src" cat-file -e "$ev^{commit}" 2>/dev/null; then
      git -C "$src" fetch -q --no-tags origin "$ev" 2>/dev/null && git -C "$src" cat-file -e "$ev^{commit}" 2>/dev/null || { echo access; exit 0; }
    fi
    if git -C "$src" merge-base --is-ancestor "$ev" "$head"; then die "the evidence commit is part of the pull request's branch"; fi
    p="$ev:proofs/$rid.json"
    [ "$(git -C "$src" cat-file -t "$p" 2>/dev/null)" = blob ] || { echo missing; exit 0; }
    [ "$(git -C "$src" cat-file -s "$p")" -le 16777216 ] || die "the proof is over 16 MiB"
    (umask 077 && git -C "$src" cat-file blob "$p" > "$proof")
    echo available ;;
  *) die "usage: pr.sh resolve|head|fetch ..." ;;
esac
