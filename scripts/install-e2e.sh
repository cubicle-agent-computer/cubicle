#!/usr/bin/env bash
# The release as a user gets it (plan Day 14): package every target, check each tarball and the
# checksum list, install the native one with install.sh from a local URL into a home whose path
# has a space, then run the installed commands from outside the checkout with no Go on PATH:
# help, an unknown command, argument forwarding with spaces, the review path (review-e2e) and
# local mode (local-e2e) against the install. darwin targets are build-only here.
# Needs Docker, Go (to package), curl, jq, and the cubicle-egress:local image (make local-e2e).
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/lib.sh
ROOT=$PWD T=$PWD/.cache/install-e2e V=v0.0.0-install-e2e
rm -rf "$T" && mkdir -p "$T"
fail() { echo "FAIL: $*" >&2; exit 1; }
ok() { printf '  %-40s %s\n' "$1" "${2:-}"; }
echo "install-e2e"
docker image inspect cubicle-egress:local >/dev/null 2>&1 || fail "no cubicle-egress:local image: run make local-e2e first"

DIST=$T/dist scripts/package-release.sh "$V" >/dev/null
want="LICENSE cubicle cubicle-api cubicle-attest cubicle-compare cubicle-local cubicle-mcp cubicle-mutate cubicle-receipt cubicle-replay cubicle-report"
(cd "$T/dist" && sha256sum --quiet -c checksums.txt) || fail "checksums"
[ "$(awk '{print $2}' "$T/dist/checksums.txt" | sort | paste -sd' ')" = "$(cd "$T/dist" && ls -- *.tar.gz | sort | paste -sd' ')" ] || fail "checksum list and tarballs differ"
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${t%/*} arch=${t#*/} x=$T/x/${os}_$arch
  mkdir -p "$x" && tar -xzf "$T/dist/cubicle_${os}_${arch}.tar.gz" -C "$x"
  d=$x/cubicle_${os}_$arch
  [ "$(LC_ALL=C ls "$d" | paste -sd' ')" = "$want" ] || fail "$t holds: $(LC_ALL=C ls "$d" | paste -sd' ')"
  grep -q "^VERSION=$V " "$d/cubicle-local" || fail "$t: version not stamped"
  for b in api attest compare mcp mutate receipt replay report; do
    m=$(go version -m "$d/cubicle-$b")
    has -qx $'\tbuild\tGOOS='"$os" <<<"$m" && has -qx $'\tbuild\tGOARCH='"$arch" <<<"$m" || fail "$t: cubicle-$b is not $os/$arch"
  done
  [ "$t" = "$(go env GOOS)/$(go env GOARCH)" ] && native=$d && label="built and run" || label="build-only"
  ok "$t" "$(grep -c . "$T/dist/checksums.txt") checksums ok, 11 files, $label"
done
[ -n "${native:-}" ] || fail "no native target"

# Install into a home with a space, from a file:// URL, with no Go on PATH.
H="$T/home dir"; mkdir -p "$H" "$T/elsewhere"
NOGO=/usr/local/bin:/usr/bin:/bin
! PATH=$NOGO command -v go >/dev/null || fail "go is on $NOGO: cannot test without Go"
run() { (cd "$T/elsewhere" && env -i HOME="$H" PATH="$H/.cubicle/bin:$NOGO" DOCKER_HOST="${DOCKER_HOST:-}" "$@"); }
run env CUBICLE_DOWNLOAD_URL="file://$T/dist" sh "$ROOT/install.sh" > "$T/install.log" 2>&1 || { cat "$T/install.log"; fail "install.sh"; }
has -q "installed cubicle $V into $H/.cubicle/bin" < "$T/install.log" || fail "install log: $(cat "$T/install.log")"
cmp -s "$native/cubicle-receipt" "$H/.cubicle/bin/cubicle-receipt" || fail "installed files differ from the tarball"
ok "install.sh" "file:// URL, checksum checked, home with a space"

c() { run cubicle "$@"; }
rc() { set +e; "$@" > "$T/out" 2> "$T/err"; local r=$?; set -e; echo $r; }
[ "$(rc c)" = 0 ] && has -q "cubicle review-server" < "$T/out" || fail "no arguments: $(cat "$T/out" "$T/err")"
for h in help -h --help; do [ "$(rc c $h)" = 0 ] && has -q "cubicle attest" < "$T/out" || fail "$h"; done
[ "$(rc c bogus)" = 2 ] && has -q 'unknown command "bogus"' < "$T/err" || fail "unknown command: $(cat "$T/err")"
[ "$(c version)" = "$V" ] || fail "version"
ok "help, unknown command, version" "exit 0, 2, $V"

X="$T/with space"; mkdir -p "$X/out dir"
cp testdata/receipts/verified.jsonl "$X/a log.jsonl"
c receipt pubkey -key "$X/k e y.pem" -pq-key "$X/p q.pem" > "$X/pub key.pem"
[ "$(grep -c 'BEGIN PUBLIC KEY' "$X/pub key.pem")" = 2 ] || fail "pubkey"
c receipt sign -key "$X/k e y.pem" -pq-key "$X/p q.pem" "$X/a log.jsonl" > "$X/out dir/r.json"
[ "$(rc c verify -pub "$X/pub key.pem" "$X/out dir/r.json")" = 0 ] && has -q VERIFIED < "$T/out" || fail "verify: $(cat "$T/out" "$T/err")"
sed 's/"payload":"ey/"payload":"ez/' "$X/out dir/r.json" > "$X/out dir/t.json"
[ "$(rc c verify -pub "$X/pub key.pem" "$X/out dir/t.json")" = 3 ] || fail "tampered receipt should exit 3"
c replay "$X/a log.jsonl" > "$X/out dir/re play.html"; has -qi "<html" < "$X/out dir/re play.html" || fail "replay"
[ "$(rc c compare "$X/a log.jsonl" "$X/a log.jsonl")" = 0 ] || fail "compare: $(cat "$T/out" "$T/err")"
[ "$(rc c attest)" = 2 ] || fail "attest without arguments should exit 2"
[ "$(rc c mutate)" = 2 ] && [ "$(rc c mutate verify -git "$X/no store")" = 2 ] || fail "mutate without arguments should exit 2"
[ "$(rc c report)" = 2 ] && [ "$(rc c report -public-demo -out "$X/out dir/d.html" "$X/out dir/r.json")" = 2 ] || fail "report: no -out, or a proof with -public-demo, should exit 2"
[ "$(rc c report -public-demo -out "$X/out dir/de mo.html")" = 0 ] && has -q "Synthetic example" < "$X/out dir/de mo.html" || fail "report -public-demo"
ok "argument forwarding" "receipt, verify, replay, compare, attest, report; paths with spaces"

[ "$(rc c review-server)" = 2 ] && has -q "set CUBICLE_REVIEW_TOKEN" < "$T/err" || fail "review-server without a token"
[ "$(rc c review-server --port 1)" = 2 ] || fail "review-server with arguments"
[ "$(rc run env CUBICLE_REVIEW_TOKEN=short CUBICLE_API_KEY=a-real-key-123456 cubicle review-server)" = 1 ] &&
  has -q "review profile: CUBICLE_REVIEW_TOKEN must be at least 32" < "$T/err" || fail "review-server settings: $(cat "$T/err")"
[ "$(stat -c %a "$H/.cubicle/review")" = 700 ] || fail "review state should be private"
ok "review-server" "refuses without a token, args or valid settings"

REVIEW_E2E_BIN=$H/.cubicle/bin PATH=$NOGO scripts/review-e2e.sh > "$T/review-e2e.log" 2>&1 || { tail -20 "$T/review-e2e.log"; fail "review-e2e against the install"; }
ok "review path (review-e2e)" "installed review-server, attest and verify: PASS"

printf '#!/bin/sh\nexec env HOME="%s" PATH="%s" CUBICLE_EGRESS_IMAGE=cubicle-egress:local "%s" local "$@"\n' "$H" "$H/.cubicle/bin:$NOGO" "$H/.cubicle/bin/cubicle" > "$T/installed-local"
chmod 755 "$T/installed-local"
LOCAL_E2E_CMD=$T/installed-local scripts/local-e2e.sh > "$T/local-e2e.log" 2>&1 || { tail -20 "$T/local-e2e.log"; fail "local-e2e against the install"; }
ok "local mode (local-e2e)" "installed cubicle local: PASS"

MUTATE_E2E_BIN=$H/.cubicle/bin PATH=$NOGO scripts/mutate-e2e.sh > "$T/mutate-e2e.log" 2>&1 || { tail -20 "$T/mutate-e2e.log"; fail "mutate-e2e against the install"; }
ok "mutation proof (mutate-e2e)" "installed cubicle mutate: PASS"
echo PASS
