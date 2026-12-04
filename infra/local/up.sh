#!/usr/bin/env bash
# Create a FRESH local cluster: kind + gVisor (RuntimeClass "sandbox-local") + agent-sandbox controller
# + the egress proxy.
# Uses its own kubeconfig (.cache/kubeconfig), so ~/.kube/config is never touched.
set -euo pipefail
cd "$(dirname "$0")/../.."

CLUSTER=cubicle
NODE=$CLUSTER-control-plane
GVISOR_VERSION=20261123
AGENT_SANDBOX_VERSION=v1.0.12
CACHE=.cache
export KUBECONFIG=${KUBECONFIG:-$PWD/$CACHE/kubeconfig}
mkdir -p "$CACHE"

# 1. gVisor binaries (pinned, sha512-checked), cached.
GV=$CACHE/gvisor-$GVISOR_VERSION
if [ ! -x "$GV/runsc" ]; then
  url=https://storage.googleapis.com/gvisor/releases/release/$GVISOR_VERSION/x86_64/gvisor.tar.bz2
  curl -fsSL -o "$CACHE/gvisor.tar.bz2" "$url"
  curl -fsSL -o "$CACHE/gvisor.tar.bz2.sha512" "$url.sha512"
  (cd "$CACHE" && sha512sum -c gvisor.tar.bz2.sha512)
  mkdir -p "$GV" && tar -xjf "$CACHE/gvisor.tar.bz2" -C "$GV"
fi

# 2. agent-sandbox manifest (pinned), cached.
AS=$CACHE/agent-sandbox-$AGENT_SANDBOX_VERSION.yaml
[ -f "$AS" ] || curl -fsSL -o "$AS" \
  "https://github.com/kubernetes-sigs/agent-sandbox/releases/download/$AGENT_SANDBOX_VERSION/sandbox-with-extensions.yaml"

# 3. Fresh cluster.
kind delete cluster --name "$CLUSTER" >/dev/null 2>&1 || true
kind create cluster --name "$CLUSTER" --config infra/local/kind.yaml --wait 180s

# 4. Install runsc into the node and register it with containerd (config v3 = containerd 2.x).
docker cp "$GV/." "$NODE:/usr/local/bin/"
if docker exec "$NODE" grep -q '^version = 3' /etc/containerd/config.toml; then
  plugin=io.containerd.cri.v1.runtime
else
  plugin=io.containerd.grpc.v1.cri
fi
docker exec -i "$NODE" sh -c 'cat >> /etc/containerd/config.toml' <<TOML

[plugins."$plugin".containerd.runtimes.runsc]
  runtime_type = "io.containerd.runsc.v1"
TOML
docker exec "$NODE" systemctl restart containerd
kubectl wait --for=condition=Ready node --all --timeout=180s
kubectl apply -f infra/local/runtimeclass.yaml
kubectl apply -f infra/local/sandbox-policy.yaml

# 5. agent-sandbox controller.
kubectl apply --server-side -f "$AS" >/dev/null
kubectl -n agent-sandbox-system rollout status deploy/agent-sandbox-controller --timeout=300s
# 6. Egress proxy (the only exit), then the warm pool.
infra/local/egress.sh
kubectl apply -f infra/local/sandbox-pool.yaml
echo "up: cluster '$CLUSTER' ready (KUBECONFIG=$KUBECONFIG)"
