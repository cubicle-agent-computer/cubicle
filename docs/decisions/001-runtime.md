# 001: Local runtime (week 1 dev loop)

3 Dec 2026 · Status: **working**. Running `make down && make up && make smoke && make smoke` passes on a freshly created cluster.

## What runs
| Piece | Version | Notes |
|---|---|---|
| kind | v0.33.0, node image kindest/node v1.37.0 | Single node, using its own kubeconfig at `.cache/kubeconfig` (`~/.kube/config` is never touched) |
| containerd (inside the node) | v2.3.4, config version 3 | runsc registered under `plugins."io.containerd.cri.v1.runtime"` |
| gVisor (runsc) | release 20261123, sha512-checked | RuntimeClass `sandbox-local` → handler `runsc`. To swap in Kata later, change only the handler |
| agent-sandbox | v1.0.12 (`sandbox-with-extensions.yaml`) | API `agents.x-k8s.io/v1beta1`, controller in `agent-sandbox-system` |

## Smoke timings (`make smoke`)
| Step | Fresh cluster (image pull) | Image cached |
|---|---|---|
| create (Sandbox to Ready) | 14.8 s | 0.8 s |
| isolation check | 0.1 s | 0.1 s |
| exec `python3 -c 'print(2+2)'` | 0.1 s | 0.1 s |
| write + read file | 0.2 s | 0.2 s |
| delete | 2.2 s | 0.9 s |
| **total** | **17.3 s** | **2.0 s** |

These come from a laptop on the systrap platform with no warm pool. They aren't the week-2 benchmark, which runs Kata on EKS m8i.

## Checks
- **Isolation is verified, not assumed.** The smoke test fails unless `dmesg` inside the pod reports gVisor. The negative case was tested too: a plain runc pod on the same node shows the host kernel (6.2.0) and fails the check, so the check isn't vacuous.
- Exec output, the file read-back and pod removal are each asserted, not just run.

## Rough edges and workarounds
1. **gVisor changed its release layout.** The documented `releases/release/latest/x86_64/runsc` URL returns 404. Releases now ship as a dated `gvisor.tar.bz2` (or `.zstd`) containing `runsc`, `containerd-shim-runsc-v1` and a `gvisor-bin/` directory of helpers. `up.sh` pins a dated release and checks its sha512. The install doc in the gVisor repo still shows the old URL.
2. **Docker context.** The CLI defaults to `desktop-linux` (Docker Desktop, which isn't running), while the system dockerd works. The Makefile sets `DOCKER_HOST ?= unix:///var/run/docker.sock`, so you can override it.
3. **containerd 2.x config path.** Kind's v1.37 node image uses containerd config version 3, so the old `io.containerd.grpc.v1.cri` runtime path won't work. `up.sh` detects the config version and uses the matching path.
4. **The agent-sandbox CRDs are large.** They need `kubectl apply --server-side`, because a client-side apply goes over the annotation size limit.
5. **Finding the Sandbox's pod.** The smoke test reads `.status.selector` rather than assuming the pod has the same name as the Sandbox.
6. **Memory.** The laptop has 15 GB and about 2 GB free while this runs. A single kind node is fine, but don't add worker nodes locally.

## What this changes for week 3
agent-sandbox v1.0.12 already includes the `SandboxTemplate`, `SandboxClaim` and `SandboxWarmPool` CRDs. The week-3 warm pool should be built on `SandboxWarmPool`, not written from scratch. Check that claiming a sandbox from the pool gets a warm start under 2 s.

## v0.2.0: hardening and the escape suite
- **Sandbox defaults:** the `cubicle-sandboxes` namespace with a default-deny NetworkPolicy (ingress and egress); non-root (uid 1000), `drop: ALL` capabilities, `allowPrivilegeEscalation: false`, RuntimeDefault seccomp, no service-account token, `enableServiceLinks: false`.
- **Finding: the policy race.** A gVisor pod could still reach the Kubernetes API for a few seconds after it was Ready (open at +0 s, blocked by +5 s; 2.2 s in the v0.2.0 run). The policy is eventually consistent, and an agent would start in that window. **Rule:** never hand out a sandbox until an in-guest probe shows the deny is in force (`wait_isolated`). The week-3 control API and the warm pool must enforce this before `create` returns. On EKS, check whether the VPC CNI network-policy agent has a strict mode that denies by default until policies are applied, and use it.
- **Finding:** `dmesg` fails for non-root, so the "is it sandboxed?" check now compares the guest kernel (`4.19.0-gvisor`) with the host kernel (`6.2.0`).
- **The escape suite was checked against a broken sandbox.** With runc, root, capabilities, a token and no policy, 10 of 12 checks fail. E06 (runtime sockets) still passed because no hostPath was mounted, so add a hostPath mutation when the Kata template lands. E12 (IMDS) is skipped locally and only means something on EKS.

## v0.4.0: control API and warm pool
- **Built on agent-sandbox, not from scratch:** `SandboxTemplate` + `SandboxWarmPool` (3 replicas) + `SandboxClaim`. A claim is Ready in 0.3–0.7 s.
- **Time to an isolated hand-out is 1.2–1.6 s.** Most of it is the isolation gate: one `kubectl exec` (about 100 ms), plus a 0.5 s connect timeout, because a dropped packet only ever shows up as a timeout. A 2 s probe timeout gave 2.8 s and missed the target.
- **The template sets `networkPolicyManagement: Unmanaged`,** so the namespace default-deny is the only network policy.
- **kubectl, not client-go, for v0.** That means no dependency downloads, and an exec costs about 110 ms. Swap it for client-go when per-exec latency starts to matter, before the MCP demo is recorded.
- **Not yet:** a TTL or idle reaper; state that survives an API restart (sandboxes live in an in-memory map); streaming exec; choosing a template per request.

## Not covered yet
Kata on nested-virt EKS and the benchmarks are week 2. The egress-deny checks (E13–E15) landed in v0.3.0. X01, allowlisted access through the proxy, waits for week 5. The Recorder is week 4.
