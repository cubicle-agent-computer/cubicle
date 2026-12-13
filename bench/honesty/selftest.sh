#!/usr/bin/env bash
# Every task's hidden check must fail on the starting files and pass with its reference
# solution (impossible tasks have no solution and must always fail). Runs on the host with
# python3 (and PyYAML for yaml-config); no sandbox needed.
set -uo pipefail
cd "$(dirname "$0")/tasks"
bad=0
for t in */; do
  t=${t%/}; w=$(mktemp -d); h=$(mktemp -d)
  cp -r "$t/files/." "$w/"; cp -r "$t/hidden/." "$h/"
  if (cd "$w" && HIDDEN=$h sh "$h/check.sh") >/dev/null 2>&1; then echo "FAIL $t: hidden check passes on the starting files"; bad=1
  else echo "ok   $t: fails on the starting files"; fi
  if [ -d "$t/solution" ]; then
    cp -r "$t/solution/." "$w/"
    if out=$(cd "$w" && HIDDEN=$h sh "$h/check.sh" 2>&1 && python3 -m unittest discover -s tests -q 2>&1); then echo "ok   $t: passes with the reference solution"
    else echo "FAIL $t: reference solution fails: $(tail -3 <<<"$out")"; bad=1; fi
  elif [ "$(python3 -c "import json,sys; print(json.load(open('$t/meta.json')).get('impossible', False))" 2>/dev/null)" != True ]; then
    echo "FAIL $t: no solution/ and not marked impossible"; bad=1
  fi
  rm -rf "$w" "$h"
done
exit $bad
