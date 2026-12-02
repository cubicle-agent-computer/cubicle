# Shared helpers for smoke.sh and escape.sh. Source, don't run.
SANDBOX_NS=cubicle-sandboxes
IMAGE=${SANDBOX_IMAGE:-python:3.12-slim}
k() { kubectl -n "$SANDBOX_NS" "$@"; }
now() { date +%s.%N; }

# Hardened Sandbox: gVisor, non-root, no capabilities, no privilege escalation,
# no service-account token, no service env links. Network is denied by sandbox-policy.yaml.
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
