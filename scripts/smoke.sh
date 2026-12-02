#!/usr/bin/env bash
# Smoke test: create a hardened Sandbox, prove it is sandboxed and isolated, exec, write+read a file, delete.
set -euo pipefail
source "$(dirname "$0")/lib.sh"
NAME=smoke-$(date +%s)-$RANDOM
T0=$(now)
lap() { awk -v a="$1" -v b="$(now)" -v l="$2" 'BEGIN{printf "  %-10s %6.2fs\n", l, b-a}'; }
fail() { echo "FAIL: $*" >&2; k delete sandbox "$NAME" --ignore-not-found --wait=false >/dev/null 2>&1; exit 1; }

echo "smoke: $NAME"
s=$(now)
POD=$(create_sandbox "$NAME") || fail "sandbox not Ready"
[ -n "$POD" ] || fail "no pod for sandbox $NAME"
lap "$s" create

s=$(now)
guest=$(k exec "$POD" -- uname -r); host=$(node_kernel)
[ "$guest" != "$host" ] || fail "guest kernel $guest is the host kernel: not sandboxed"
settle=$(wait_isolated "$POD") || fail "network deny not in force after 30 s"
lap "$s" isolation
echo "             (guest kernel $guest, host $host; deny in force after ${settle}s)"

s=$(now)
out=$(k exec "$POD" -- python3 -c 'print(2+2)')
[ "$out" = "4" ] || fail "exec returned '$out', want 4"
lap "$s" exec

s=$(now)
want="cubicle $NAME"
printf '%s' "$want" | k exec -i "$POD" -- sh -c 'cat > /tmp/smoke.txt'
got=$(k exec "$POD" -- cat /tmp/smoke.txt)
[ "$got" = "$want" ] || fail "read back '$got', want '$want'"
lap "$s" write+read

s=$(now)
k delete sandbox "$NAME" --wait=true >/dev/null
k wait --for=delete "pod/$POD" --timeout=120s >/dev/null 2>&1 || true
k get pod "$POD" >/dev/null 2>&1 && fail "pod $POD still exists after delete"
lap "$s" delete

lap "$T0" total
echo "PASS"
