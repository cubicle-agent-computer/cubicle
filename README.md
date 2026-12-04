# Cubicle

Every agent gets its own computer. You see everything it does.

Early work in progress. Private until it's released as open source.

## Local dev loop
Requires Docker, kind, kubectl and make. `make up` downloads pinned gVisor and agent-sandbox releases, both checksum- or version-pinned.

```bash
make up      # fresh kind cluster + gVisor RuntimeClass "sandbox-local" + agent-sandbox controller
make smoke   # create a hardened sandbox, prove it's sandboxed and isolated, exec, write/read a file, delete
make escape  # escape suite: 15 checks (host, cluster and public internet) from inside a sandbox, each with a control pod that must succeed
make api-e2e # control API end to end: auth, warm create < 2 s, isolation at hand-out, exec, files, destroy
make mcp-e2e # MCP server over stdio: protocol, all 5 tools, an agent-style write/test task
make receipt-e2e # recorder + receipts: stale green, false claims, completeness, hash chain
make demo    # interview prototypes from a real recorded session: .cache/demo/{replay.html,receipt.txt,evidence.html}
make check   # unit + smoke + escape + api-e2e + mcp-e2e + receipt-e2e (required before every release)
```

## Recorder and receipts
The API writes a hash-chained JSONL audit log per sandbox to `CUBICLE_AUDIT_DIR` (default `.cache/audit`, S3 later). Each log records every command, plus every file change, found by diffing the guest filesystem after each command, so edits made by scripts are caught too.
- `GET /sandboxes/{id}/receipt?claim=...&format=text` returns the receipt. It still works after the sandbox is destroyed.
- `go run ./api/cmd/receipt [-claim TEXT] log.jsonl` exits 0 for Verified, 1 otherwise, and 3 if the log was tampered with.

The verdicts: **Verified** means a check ran after the last edit and passed. **Unverified** means no check ran, or the checks are "stale green" (files changed after the last check). **Flagged** means a check failed on the final code, or the agent's claim contradicts the record.

## MCP server
`mcp/` is a stdio MCP server with tools `create_sandbox`, `run_command`, `write_file`, `read_file` and `destroy_sandbox`. It calls the control API (`CUBICLE_URL`, `CUBICLE_API_KEY`). To use it with Claude Code, see [docs/demo.md](docs/demo.md).

## Control API v0
`CUBICLE_API_KEY=... go run ./api` serves on `127.0.0.1:8787`. Every request needs the `X-API-Key` header.

| Method | Path | Body / query | Returns |
|---|---|---|---|
| POST | `/sandboxes` | — | `{id, claim_ms, ready_ms}`, sent only once the network deny is confirmed from inside |
| POST | `/sandboxes/{id}/exec` | `{"cmd": "...", "timeout_s": 60}` | `{stdout, stderr, exit_code, duration_ms}` |
| PUT | `/sandboxes/{id}/files?path=` | raw bytes | 204 |
| GET | `/sandboxes/{id}/files?path=` | — | raw bytes |
| DELETE | `/sandboxes/{id}` | — | 204 |

```text
make down    # delete the cluster
```

Layout: `infra/` (local cluster now, Terraform later) · `api/` (Go control API) · `mcp/` (MCP server) · `scripts/` · `docs/decisions/` (technical decision records).

## Releases
Every code change goes through the same steps: a branch, a PR to `main`, `make check` passing, a `CHANGELOG.md` entry that names the check, then a tagged GitHub release. Nothing reaches `main` outside a release.

See [docs/decisions/001-runtime.md](docs/decisions/001-runtime.md) for versions, timings and rough edges.
