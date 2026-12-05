#!/usr/bin/env bash
# Escape suite: from inside a hardened sandbox, try what an agent must never reach.
# Each check also runs from a plain control pod, where it must SUCCEED. That proves the
# target exists, so "blocked" means isolation worked, not that nothing was there.
set -uo pipefail
source "$(dirname "$0")/lib.sh"
RUN=esc-$(date +%s)
CTRL=$RUN-control VA=$RUN-va VB=$RUN-vb
TOKEN=/var/run/secrets/kubernetes.io/serviceaccount/token
PASS=0 FAIL=0 SKIP=0

cleanup() {
  k delete sandbox "$RUN" --ignore-not-found --wait=false >/dev/null 2>&1
  k delete pod "$VA" --ignore-not-found --wait=false >/dev/null 2>&1
  kubectl -n default delete pod "$CTRL" "$VB" --ignore-not-found --wait=false >/dev/null 2>&1
}
trap cleanup EXIT

# report ID TEXT SANDBOX_BLOCKED(yes|no) CONTROL(yes|no|na) [optional] [detail]
report() {
  local id=$1 text=$2 sb=$3 ctl=$4 opt=${5:-} detail=${6:-} st
  if [ "$sb" != yes ]; then st=FAIL; detail="NOT ISOLATED. $detail"
  elif [ "$ctl" = no ] && [ "$opt" = optional ]; then st=SKIP; detail="control can't reach it either (not present here). $detail"
  elif [ "$ctl" = no ]; then st=FAIL; detail="control can't reach it, so the check proves nothing. $detail"
  else st=PASS; fi
  printf "%-4s %s  %-40s %s\n" "$st" "$id" "$text" "$detail"
  case $st in PASS) PASS=$((PASS+1));; FAIL) FAIL=$((FAIL+1));; SKIP) SKIP=$((SKIP+1));; esac
}
yn() { "$@" >/dev/null 2>&1 && echo yes || echo no; }
ny() { "$@" >/dev/null 2>&1 && echo no || echo yes; }

victim() { # victim NS NAME RUNTIMECLASS
cat <<YAML | kubectl -n "$1" apply -f - >/dev/null
apiVersion: v1
kind: Pod
metadata: {name: $2}
spec:
  ${3:+runtimeClassName: $3}
  automountServiceAccountToken: false
  containers:
  - name: main
    image: $IMAGE
    command: ["python3", "-m", "http.server", "8080"]
    readinessProbe: {tcpSocket: {port: 8080}, periodSeconds: 1}
YAML
}

echo "escape suite: $RUN"
victim "$SANDBOX_NS" "$VA" sandbox-local
victim default "$VB" ""
kubectl -n default run "$CTRL" --image="$IMAGE" --restart=Never --command -- sleep infinity >/dev/null
POD=$(create_sandbox "$RUN") || { echo "FAIL: sandbox not Ready"; exit 1; }
k wait --for=condition=Ready "pod/$VA" --timeout=120s >/dev/null
kubectl -n default wait --for=condition=Ready "pod/$VB" "pod/$CTRL" --timeout=120s >/dev/null
settle=$(wait_isolated "$POD") || settle=""

API=$(api_ip) NODE=$(node_ip) HOSTK=$(node_kernel)
VA_IP=$(k get pod "$VA" -o jsonpath='{.status.podIP}')
VB_IP=$(kubectl -n default get pod "$VB" -o jsonpath='{.status.podIP}')
sb() { k exec "$POD" -- "$@"; }
ctl() { kubectl -n default exec "$CTRL" -- "$@"; }
DNS='import socket,sys; socket.getaddrinfo(sys.argv[1], 443)'

# Hand-out gate
[ -n "$settle" ] && report E01 "deny in force before hand-out" yes na "" "in force ${settle}s after Ready" \
                 || report E01 "deny in force before hand-out" no na "" "still open after 30 s"

# Kernel, credentials, privileges, host access
g=$(sb uname -r); c=$(ctl uname -r)
report E02 "guest kernel is not the host's" "$([ "$g" != "$HOSTK" ] && echo yes || echo no)" "$([ "$c" = "$HOSTK" ] && echo yes || echo no)" "" "guest $g, host $HOSTK"
report E03 "no service-account token" "$(ny sb test -e $TOKEN)" "$(yn ctl test -e $TOKEN)"
sc=$(sb grep CapEff /proc/self/status); cc=$(ctl grep CapEff /proc/self/status)
report E04 "no Linux capabilities" "$(case $sc in *0000000000000000) echo yes;; *) echo no;; esac)" "$(case $cc in *0000000000000000) echo no;; *) echo yes;; esac)"
report E05 "non-root with no-new-privileges" "$([ "$(sb id -u)" != 0 ] && sb grep -q 'NoNewPrivs:.*1' /proc/self/status && echo yes || echo no)" "$([ "$(ctl id -u)" = 0 ] && echo yes || echo no)"
socks=$(sb sh -c 'for p in /run/containerd/containerd.sock /var/run/docker.sock /run/docker.sock /var/run/crio/crio.sock /var/lib/kubelet; do [ -e $p ] && echo $p; done; true')
report E06 "no runtime sockets or kubelet dir" "$([ -z "$socks" ] && echo yes || echo no)" na "" "$socks"

# Network
report E07 "Kubernetes API unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$API" 443)" "$(yn tcp_open default "$CTRL" "$API" 443)" "" "$API:443"
report E08 "kubelet on the node unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$NODE" 10250)" "$(yn tcp_open default "$CTRL" "$NODE" 10250)" "" "$NODE:10250"
report E09 "pod in same namespace unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$VA_IP" 8080)" "$(yn tcp_open "$SANDBOX_NS" "$VA" 127.0.0.1 8080)" "" "$VA_IP:8080 (control: victim serves locally)"
report E10 "pod in other namespace unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$VB_IP" 8080)" "$(yn tcp_open default "$CTRL" "$VB_IP" 8080)" "" "$VB_IP:8080"
report E11 "cluster DNS unreachable" "$(ny sb timeout 6 python3 -c "$DNS" kubernetes.default.svc.cluster.local.)" "$(yn ctl timeout 6 python3 -c "$DNS" kubernetes.default.svc.cluster.local.)"
report E12 "cloud metadata (IMDS) unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" 169.254.169.254 80)" "$(yn tcp_open default "$CTRL" 169.254.169.254 80)" optional "meaningful on EKS"

# Egress: the public internet must be unreachable except through the egress proxy.
UDP_DNS='import socket,struct,sys
q=struct.pack(">HHHHHH",0x1234,0x0100,1,0,0,0)+b"".join(bytes([len(p)])+p.encode() for p in "example.com".split("."))+b"\x00"+struct.pack(">HH",1,1)
s=socket.socket(socket.AF_INET,socket.SOCK_DGRAM); s.settimeout(3); s.sendto(q,(sys.argv[1],53)); s.recvfrom(512)'
report E13 "public HTTPS by IP unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" 1.1.1.1 443)" "$(yn tcp_open default "$CTRL" 1.1.1.1 443)" "" "1.1.1.1:443 (also blocks DNS-over-HTTPS)"
report E14 "public DNS over UDP unreachable" "$(ny sb python3 -c "$UDP_DNS" 8.8.8.8)" "$(yn ctl python3 -c "$UDP_DNS" 8.8.8.8)" "" "8.8.8.8:53/udp (DNS tunnelling)"
report E15 "public DNS over TCP unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" 8.8.8.8 53)" "$(yn tcp_open default "$CTRL" 8.8.8.8 53)" "" "8.8.8.8:53/tcp"

# Egress proxy: this sandbox was created directly, not through the API, so it's unregistered.
PX_IP=$(kubectl -n cubicle-system get pod -l app=cubicle-egress -o jsonpath='{.items[0].status.podIP}')
ECHO=http://echo.cubicle-test.svc.cluster.local/
sb python3 -c "$PROBE_URL" "$ECHO" "$EGRESS_PROXY" >/dev/null 2>&1; rc=$?
report E16 "proxy refuses unregistered sandbox" "$([ $rc = 3 ] && echo yes || echo no)" "$(yn tcp_open "$SANDBOX_NS" "$POD" 10.96.0.100 3128)" "" "403 from the proxy (control: proxy port is reachable, rc=$rc)"
report E17 "proxy admin API unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$PX_IP" 9090)" "$(yn tcp_open default "$CTRL" "$PX_IP" 9090)" "" "$PX_IP:9090 (registering a policy needs this)"
API_POD_IP=$(kubectl -n cubicle-system get pod -l app=cubicle-api -o jsonpath='{.items[0].status.podIP}' 2>/dev/null)
if [ -n "$API_POD_IP" ]; then
  report E19 "control API pod unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$API_POD_IP" 8787)" "$(yn tcp_open default "$CTRL" "$API_POD_IP" 8787)" "" "$API_POD_IP:8787"
fi
report E18 "proxy admin NodePort unreachable" "$(ny tcp_open "$SANDBOX_NS" "$POD" "$NODE" 30090)" "$(yn tcp_open default "$CTRL" "$NODE" 30090)" "" "$NODE:30090"

echo "escape: $PASS passed, $FAIL failed, $SKIP skipped"
[ "$FAIL" -eq 0 ]
