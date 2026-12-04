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
make check   # smoke + escape + api-e2e (required before every release)
```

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
