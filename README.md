# Cubicle

Every agent gets its own computer. You see everything it does.

Early work in progress. Private until it's released as open source.

## Local dev loop
Requires Docker, kind, kubectl and make. `make up` downloads pinned gVisor and agent-sandbox releases, both checksum- or version-pinned.

```bash
make up      # fresh kind cluster + gVisor RuntimeClass "sandbox-local" + agent-sandbox controller
make smoke   # create a hardened sandbox, prove it's sandboxed and isolated, exec, write/read a file, delete
make escape  # escape suite: 18 checks (host, cluster, public internet, egress proxy) from inside a sandbox, each with a control that must succeed
make api-e2e # control API end to end: auth, warm create < 2 s, isolation at hand-out, exec, files, destroy
make mcp-e2e # MCP server over stdio: protocol, all 5 tools, an agent-style write/test task
make receipt-e2e # recorder + receipts: stale green, false claims, completeness, hash chain
make egress-e2e  # egress proxy: allowlist, CONNECT, private-address refusal, Learning mode, receipt network section
make secrets-e2e # secret injection (placeholder in, real value out, scrubbed on the way back) and Revoke
make egress  # rebuild and redeploy the egress proxy on a live cluster
make demo    # interview prototypes from a real recorded session: .cache/demo/{replay.html,receipt.txt,evidence.html}
make check   # unit + smoke + escape + api-e2e + mcp-e2e + receipt-e2e + egress-e2e + secrets-e2e (required before every release)
```

## Recorder and receipts
The API writes a hash-chained JSONL audit log per sandbox to `CUBICLE_AUDIT_DIR` (default `.cache/audit`, S3 later). Each log records every command, plus every file change, found by diffing the guest filesystem after each command, so edits made by scripts are caught too.
- `GET /sandboxes/{id}/receipt?claim=...&format=text` returns the receipt. It still works after the sandbox is destroyed.
- `go run ./api/cmd/receipt [-claim TEXT] log.jsonl` exits 0 for Verified, 1 otherwise, and 3 if the log was tampered with.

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

## MCP server
`mcp/` is a stdio MCP server with tools `create_sandbox`, `run_command`, `write_file`, `read_file` and `destroy_sandbox`. It calls the control API (`CUBICLE_URL`, `CUBICLE_API_KEY`). To use it with Claude Code, see [docs/demo.md](docs/demo.md).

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
| GET | `/sandboxes/{id}/receipt` | `claim=`, `format=text` | the receipt |
| GET | `/sandboxes/{id}/policy` | — | Learning mode: proposed allowlist |

```text
make down    # delete the cluster
```

Layout: `infra/` (local cluster now, Terraform later) · `api/` (Go control API) · `proxy/` (egress proxy) · `mcp/` (MCP server) · `scripts/` · `docs/decisions/` (technical decision records).

## Releases
Every code change goes through the same steps: a branch, a PR to `main`, `make check` passing, a `CHANGELOG.md` entry that names the check, then a tagged GitHub release. Nothing reaches `main` outside a release.

See [docs/decisions/001-runtime.md](docs/decisions/001-runtime.md) for versions, timings and rough edges.
