# Cubicle

Every agent gets its own computer. You see everything it does.

Early work in progress. Private until it's released as open source.

## Local dev loop
Requires Docker, kind, kubectl and make. `make up` downloads pinned gVisor and agent-sandbox releases, both checksum- or version-pinned.

```bash
make api     # run the control API on the host (demo / manual use), wired to the cluster
make up      # fresh kind cluster + gVisor RuntimeClass "sandbox-local" + agent-sandbox controller
make smoke   # create a hardened sandbox, prove it's sandboxed and isolated, exec, write/read a file, delete
make escape  # escape suite: 19 checks (host, cluster, public internet, egress proxy) from inside a sandbox, each with a control that must succeed
make api-e2e # control API end to end: auth, warm create < 2 s, isolation at hand-out, exec, files, destroy
make mcp-e2e # MCP server over stdio: protocol, all 5 tools, an agent-style write/test task
make receipt-e2e # recorder + receipts: stale green, false claims, completeness, hash chain
make egress-e2e  # egress proxy: allowlist, CONNECT, private-address refusal, Learning mode, receipt network section
make secrets-e2e # secret injection (placeholder in, real value out, scrubbed on the way back) and Revoke
make accept-e2e  # acceptance manifest run by Cubicle, signed receipts, backdated-edit detection, Replay, compare, export
make incluster-e2e # the in-cluster install: RBAC, API in a pod, audit volume survives a restart
make sdk-e2e     # Python and TypeScript SDKs against the live API
make tf-check    # terraform fmt (and validate once the AWS provider is installed) for infra/aws
make deploy  # rebuild the proxy and API images and helm upgrade the chart on a live cluster
make chart-check # helm lint with default and local values
make aws-e2e     # S3 audit shipping (Object Lock), KMS receipt signing, Secrets Manager injection and rotation, against the local AWS stand-in
make tf-local    # terraform apply + checks + destroy of infra/aws against the local AWS stand-in
make video   # a recorded run of the demo story (real outputs, scripted agent steps) as .cache/demo/cubicle-demo.mp4
make demo    # interview prototypes from a real recorded session: .cache/demo/{replay.html,receipt.txt,evidence.html}
make check   # unit + tf-check + smoke + escape + api-e2e + mcp-e2e + receipt-e2e + egress-e2e + secrets-e2e + accept-e2e (required before every release)
```

## Recorder and receipts
The API writes a hash-chained JSONL audit log per sandbox to `CUBICLE_AUDIT_DIR` (default `.cache/audit`, S3 later). Each log records every command, plus every file change, found by diffing the guest filesystem after each command, so edits made by scripts are caught too.
- `GET /sandboxes/{id}/receipt?claim=...&format=text` returns the receipt. It still works after the sandbox is destroyed.
- `go run ./api/cmd/receipt [-claim TEXT] log.jsonl` exits 0 for Verified, 1 otherwise, and 3 if the log was tampered with.
- **Signed receipts:** `?format=signed` returns a DSSE envelope with two signatures: ECDSA P-384 and ML-DSA-65 (post-quantum). Keys are `CUBICLE_RECEIPT_KEY` and `CUBICLE_RECEIPT_PQ_KEY`, created if missing, and `GET /receipt-key.pem` returns the public bundle. `receipt verify -pub bundle.pem receipt.json` checks it offline and requires both. `receipt sign -key k.pem -pq-key pq.pem log.jsonl` signs a log, and `receipt pubkey` prints the bundle.
- **Acceptance manifest:** the customer, not the agent, says what "done" means. `POST /sandboxes/{id}/accept` with `{"version": 1, "workdir": "/repo", "checks": [{"name": "tests", "run": "pytest -q"}]}` runs each check as Cubicle on the final tree, records the tree digest before and after, and the manifest decides the verdict: FLAGGED if a check fails or changes the tree, UNVERIFIED if files change afterwards. `go run ./api/cmd/accept -sandbox ID -manifest .cubicle.json -pub pinned.pem` does this from CI and verifies the signature. The manifest is JSON, which is also valid YAML.
- **Replay:** `GET /sandboxes/{id}/replay` is the session timeline (commands, checks, files, network, secrets, revoke, acceptance). Receipts link to it when `CUBICLE_PUBLIC_URL` is set.
- **On pull requests:** `.github/actions/receipt` verifies a signed receipt against your pinned key, posts it as a PR comment (updated in place), and fails the check unless it's VERIFIED. `.github/workflows/receipt-action.yml` shows how and tests it.
- File changes are timed by the file's mtime, but never earlier than the previous snapshot, so an agent can't hide an edit by backdating it (`touch -d`).

The verdicts: **Verified** means a check ran after the last edit and passed. **Unverified** means no check ran, or the checks are "stale green" (files changed after the last check). **Flagged** means a check failed on the final code, or the agent's claim contradicts the record.

## Egress proxy and Learning mode
Sandboxes have no network except the egress proxy (`proxy/`, Go, no dependencies), which they reach at a fixed ClusterIP (they have no DNS). Default is deny.
- `POST /sandboxes` takes an optional policy: `{"allow": ["pypi.org", "*.github.com", "host:8443"], "mode": "enforce"}`. A bare host allows ports 80 and 443 only.
- Private, loopback, link-local (cloud metadata) and reserved addresses are refused **even if allowlisted**. The proxy resolves DNS itself and dials the address it checked.
- Every attempt, allowed or blocked, becomes a `network` event in the sandbox's audit log. A blocked attempt makes the receipt FLAGGED.
- **Learning mode** (`"mode": "learn"`) lets public traffic through, records it, and `GET /sandboxes/{id}/policy` (or `go run ./api/cmd/policy logs/*.jsonl` across runs) proposes an allowlist for a person to approve.
- HTTPS is tunnelled end to end (CONNECT): the proxy sees host, port and byte counts, not content. The exception is a host with a secret grant (below).

## Secrets and Revoke
- **Secrets:** `POST /sandboxes` with `"secrets": [{"name": "GH_TOKEN", "host": "api.github.com"}]` returns a placeholder (`cubicle-secret-GH_TOKEN`). The agent puts the placeholder where the secret goes (a header or query string). For that host only, the proxy terminates TLS with the Cubicle egress CA, swaps in the real value, and scrubs the real value out of the response, so an echoing server can't hand it back. The real value never enters the sandbox. Plain HTTP never gets a secret. Locally, values come from a Kubernetes Secret (`egress-secrets`), standing in for AWS Secrets Manager.
- **Revoke:** `POST /sandboxes/{id}/revoke` cuts the sandbox's network and credentials at the proxy (live connections closed), then force-deletes the pod. The times are returned and recorded; the receipt shows a REVOKED line.
- The receipt lists each granted secret and how often it was used, the TLS key exchange on intercepted connections (hybrid post-quantum `X25519MLKEM768` by default), and **flags edits to agent or CI configuration** (`.claude/`, `AGENTS.md`, `CLAUDE.md`, `.mcp.json`, `.github/workflows/` and similar).
- **MCP:** the operator sets the policy in the MCP server's environment (`CUBICLE_EGRESS_ALLOW`, `CUBICLE_EGRESS_MODE`, `CUBICLE_SECRETS="GH_TOKEN@api.github.com"`). The agent can't change it.

## Evidence, crypto pack and support tools
- **Evidence report v0** (`api/cmd/evidence`, `make demo`): architecture and data flow, isolation controls from the live escape run, a receipt roll-up (stale-green rate, false claims caught, acceptance pass rate, blocked egress, secret injections, revokes), the deployed configuration, and a **draft** SOC 2 / ISO 27001 / HIPAA control mapping (not reviewed by an auditor).
- **Crypto posture:** [docs/security/crypto.md](docs/security/crypto.md) lists every cryptographic use with its file, and [cbom.cdx.json](docs/security/cbom.cdx.json) is the CycloneDX CBOM. A unit test keeps the CBOM in step with the receipt algorithm.
- **Baseline vs candidate:** `go run ./api/cmd/compare [-pub key.pem] base cand` compares two runs of the same manifest (logs or signed receipts) and exits 1 on any regression.
- **Redacted diagnostic export:** `go run ./api/cmd/export log.jsonl` prints allowlisted metadata only (no commands, paths, hosts or output; identifiers are keyed hashes the customer can match back), so it can be read before it's sent.
- **AWS install:** [infra/aws](infra/aws/README.md) is the Terraform module for the customer's account. Passes `terraform validate`; not yet applied.

## In-cluster install (Helm)
`charts/cubicle` is the Helm chart: sandbox policies, the egress proxy, the control API (a pod with a service account limited to sandbox claims and exec in `cubicle-sandboxes`, audit logs on a volume, receipt key from a Secret), and the sandbox template with its warm pool. `values-local.yaml` adds the gVisor RuntimeClass, the echo test fixture and the admin NodePort; `infra/local/deploy.sh` builds the images, creates the namespaces and secrets (listed at the top of `values.yaml`) and runs `helm upgrade --install`. EKS values come with the AWS work. The test suites also start a host-run API, which talks to the same cluster.

## AWS, and the local stand-in
The API and proxy speak to AWS through `aws/`, a small dependency-free client (SigV4, checked against AWS's published test vectors) for S3, Secrets Manager, KMS and STS (IRSA web identity). Each integration is optional (chart value `aws.enabled`):
- **S3:** each batch of audit events is also written to the Object Lock bucket as an immutable object (`audit/<sandbox>/<first>-<last>.jsonl`), and each signed receipt goes to `receipts/<sandbox>/`. The log can be rebuilt and its chain checked from S3 alone.
- **KMS:** the ECDSA half of each receipt signature comes from an `ECC_NIST_P384` KMS key (`CUBICLE_RECEIPT_KMS_KEY`), so the private key never leaves KMS. The ML-DSA-65 key stays in a Secret until KMS ML-DSA keys are wired in.
- **Secrets Manager:** the proxy reads injected secrets from `cubicle/egress/<NAME>`, cached for `secretsTTL`, so rotation needs no restart.

To avoid AWS cost while building, the local cluster runs **moto** (Apache-2.0, an in-memory AWS API) as a stand-in, and `deploy.sh` creates what `infra/aws` would: an Object Lock bucket, a KMS P-384 key and the test secret. The in-cluster install uses these code paths by default. `make tf-local` applies the real Terraform module to the stand-in, checks the outputs and destroys it. moto is a mock, not AWS: it shows the code and module are wired correctly, not that AWS will behave the same (moto signs KMS `DIGEST` messages wrongly, for example; the API detects this and uses `RAW`, and only on a non-AWS endpoint).

## SDKs
Python and TypeScript, no dependencies: see [sdk/README.md](sdk/README.md).

## MCP server
`mcp/` is a stdio MCP server with tools `create_sandbox`, `run_command`, `write_file`, `read_file`, `get_receipt` and `destroy_sandbox`. `get_receipt` lets the agent check its own work before it reports done. It calls the control API (`CUBICLE_URL`, `CUBICLE_API_KEY`). To use it with Claude Code, see [docs/demo.md](docs/demo.md).

## Control API v0
`CUBICLE_API_KEY=... go run ./api` serves on `127.0.0.1:8787`. Every request needs the `X-API-Key` header.

| Method | Path | Body / query | Returns |
|---|---|---|---|
| POST | `/sandboxes` | optional `{"allow": [...], "mode": "enforce\|learn", "secrets": [{name, host}]}` | `{id, claim_ms, ready_ms, egress, secrets}`, sent only once the network deny is confirmed from inside |
| POST | `/sandboxes/{id}/exec` | `{"cmd": "...", "timeout_s": 60}` | `{stdout, stderr, exit_code, duration_ms}` |
| PUT | `/sandboxes/{id}/files?path=` | raw bytes | 204 |
| GET | `/sandboxes/{id}/files?path=` | — | raw bytes |
| DELETE | `/sandboxes/{id}` | — | 204 (the proxy policy is revoked first) |
| POST | `/sandboxes/{id}/revoke` | — | `{network_cut_ms, killed_ms, connections_closed}` |
| GET | `/sandboxes/{id}/receipt` | `claim=`, `format=json\|text\|markdown\|signed` | the receipt |
| POST | `/sandboxes/{id}/accept` | acceptance manifest; `format=` as above | the receipt after Cubicle runs the manifest |
| GET | `/sandboxes/{id}/replay` | `claim=` | Replay (HTML) |
| GET | `/receipt-key.pem` | — (no key needed) | receipt public key |
| GET | `/sandboxes/{id}/policy` | — | Learning mode: proposed allowlist |

```text
make down    # delete the cluster
```

Layout: `charts/cubicle` (Helm chart) · `infra/local` (kind cluster) · `infra/aws` (Terraform) · `api/` (Go control API) · `proxy/` (egress proxy) · `mcp/` (MCP server) · `scripts/` · `docs/decisions/` (technical decision records).

## Releases
Every code change goes through the same steps: a branch, a PR to `main`, `make check` passing, a `CHANGELOG.md` entry that names the check, then a tagged GitHub release. Nothing reaches `main` outside a release.

See [docs/decisions/001-runtime.md](docs/decisions/001-runtime.md) for versions, timings and rough edges.

## License
Apache License 2.0. See [LICENSE](LICENSE).
