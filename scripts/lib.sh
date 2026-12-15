# Shared helpers for smoke.sh and escape.sh. Source, don't run.
SANDBOX_NS=cubicle-sandboxes
IMAGE=${SANDBOX_IMAGE:-python:3.12-slim}
# has PATTERN: grep -q on stdin, reading all of it first. "cmd | grep -q" under pipefail fails
# when grep exits at the first match and cmd then gets SIGPIPE, even though the text matched.
has() { local in; in=$(cat); grep -q "$@" <<<"$in"; }
k() { kubectl -n "$SANDBOX_NS" "$@"; }
now() { date +%s.%N; }

# Hardened Sandbox: gVisor, non-root, no capabilities, no privilege escalation,
# no service-account token, no service env links. Network is denied by charts/cubicle/templates/sandbox-policy.yaml.
sandbox_yaml() {
cat <<YAML
apiVersion: agents.x-k8s.io/v1beta1
kind: Sandbox
metadata:
  name: $1
  namespace: $SANDBOX_NS
spec:
  podTemplate:
    spec:
      runtimeClassName: sandbox-local
      automountServiceAccountToken: false
      enableServiceLinks: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 1000
        runAsGroup: 1000
        seccompProfile: {type: RuntimeDefault}
      containers:
      - name: main
        image: $IMAGE
        command: ["sleep", "infinity"]
        securityContext:
          allowPrivilegeEscalation: false
          capabilities: {drop: ["ALL"]}
YAML
}

# Create a Sandbox, wait for Ready, print its pod name.
create_sandbox() {
  sandbox_yaml "$1" | kubectl apply -f - >/dev/null
  k wait "sandbox/$1" --for=condition=Ready --timeout=300s >/dev/null || return 1
  local sel; sel=$(k get sandbox "$1" -o jsonpath='{.status.selector}')
  k get pod -l "$sel" -o jsonpath='{.items[0].metadata.name}'
}

node_kernel() { kubectl get nodes -o jsonpath='{.items[0].status.nodeInfo.kernelVersion}'; }
node_ip() { kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}'; }
api_ip() { kubectl -n default get svc kubernetes -o jsonpath='{.spec.clusterIP}'; }

# tcp_open NS POD HOST PORT: exit 0 if a TCP connection succeeds within 2 s.
PROBE_TCP='import socket,sys
s=socket.socket(); s.settimeout(2)
try: s.connect((sys.argv[1], int(sys.argv[2])))
except Exception: sys.exit(1)'
tcp_open() { kubectl -n "$1" exec "$2" -- python3 -c "$PROBE_TCP" "$3" "$4" >/dev/null 2>&1; }

# NetworkPolicy is enforced a few seconds AFTER a pod is Ready (seen with kindnet).
# Never hand a sandbox to an agent until the deny is in force. Prints seconds waited.
wait_isolated() {
  local pod=$1 api; api=$(api_ip); local s; s=$(now)
  for _ in $(seq 1 30); do
    tcp_open "$SANDBOX_NS" "$pod" "$api" 443 || { awk -v a="$s" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}'; return 0; }
    sleep 1
  done
  return 1
}

# The egress proxy (charts/cubicle/templates/egress.yaml): fixed ClusterIP for sandboxes, NodePort admin for the API.
EGRESS_PROXY=http://10.96.0.100:3128
# egress_env: point the control API at the proxy's admin API (call before starting it).
egress_env() {
  local tok; tok="$(dirname "${BASH_SOURCE[0]}")/../.cache/egress-token"
  [ -s "$tok" ] || return 0
  export CUBICLE_EGRESS_TOKEN; CUBICLE_EGRESS_TOKEN=$(cat "$tok")
  export CUBICLE_EGRESS_URL; CUBICLE_EGRESS_URL=http://$(node_ip):30090
}
# PROBE_URL URL [PROXY]: fetch through the proxy. Exit 0 ok, 3 if the proxy refused (403), 1 other.
PROBE_URL='import ssl,sys,urllib.request
p=sys.argv[2] if len(sys.argv)>2 else None
h=[urllib.request.HTTPSHandler(context=ssl._create_unverified_context())]
if p: h.append(urllib.request.ProxyHandler({"http":p,"https":p}))
try: print(urllib.request.build_opener(*h).open(sys.argv[1],timeout=8).read(200).decode(errors="replace"))
except Exception as e:
  print(e); sys.exit(3 if "403" in str(e) else 1)'

# aws_local_env: point an AWS client at the local stand-in (moto, NodePort 30566).
aws_local_env() {
  export AWS_ACCESS_KEY_ID=local AWS_SECRET_ACCESS_KEY=local AWS_REGION=us-east-1 AWS_DEFAULT_REGION=us-east-1
  export CUBICLE_AWS_ENDPOINT; CUBICLE_AWS_ENDPOINT=http://$(node_ip):30566
}
awsl() { aws --endpoint-url "$CUBICLE_AWS_ENDPOINT" "$@"; }
