<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.png">
  <img src="docs/assets/logo-light.png" alt="Cubicle" width="160">
</picture>

**Every agent gets its own computer. You see everything it does.**

Isolated sandboxes for AI agents, with a signed, verifiable receipt of what each agent actually did.

[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/cubicle-agent-computer/cubicle?sort=semver)](https://github.com/cubicle-agent-computer/cubicle/releases)
[![CI](https://github.com/cubicle-agent-computer/cubicle/actions/workflows/receipt-action.yml/badge.svg)](https://github.com/cubicle-agent-computer/cubicle/actions/workflows/receipt-action.yml)
[![Go](https://img.shields.io/badge/go-1.26-00ADD8.svg)](api/go.mod)

[Quickstart](#quickstart) · [How it works](#how-it-works) · [Features](#features) · [Review](#independent-review-of-a-pull-request) · [Benchmark](#honesty-benchmark) · [API](#control-api) · [Deploy](#deployment) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

</div>

---

## Why Cubicle

AI coding agents now install packages, run commands, call APIs and open pull requests. When one reports *"done, all tests pass"*, you have two bad options: trust it, or redo the work yourself.

Cubicle gives each agent a disposable, locked-down computer and records everything that happens inside it. At the end of the run you get a **receipt**: a tamper-evident, signed account of every command, file change, network request and secret use, with a verdict that is computed from the record, never taken from the agent's word.

Here is one. The agent's last test run passed, but it edited the code afterwards and never re-ran the tests, so the receipt refuses to call the run verified:

```text
Cubicle receipt · sbx-d886d1e1 · 27s

VERDICT: ⚠ UNVERIFIED
  - stale green: checks ran, then files changed and nothing re-ran

Checks actually run (2)
  exit 1   08:33:12  cd /tmp/billing && python3 -m unittest  (stale: files changed after this)
  exit 0   08:33:34  cd /tmp/billing && python3 -m unittest  (stale: files changed after this)
Last file change   08:33:35
Files changed      2 /tmp/billing/invoice.py, /tmp/billing/test_invoice.py
Commands           5
Network            none (no egress proxy; all traffic denied)
Secrets            none granted
Integrity          14 events · hash chain OK
```

<sub>Rendered from [`testdata/receipts/stale-green.jsonl`](testdata/receipts/stale-green.jsonl) with `receipt sign` and `receipt verify -format markdown`. The same file is checked on every pull request by the [receipt workflow](.github/workflows/receipt-action.yml).</sub>

- **Isolated by default.** Each sandbox runs under gVisor on Kubernetes, with no network except a deny-by-default egress proxy.
- **Evidence, not claims.** A hash-chained audit log catches *stale green* (code changed after the last passing test) and claims that contradict the record.
- **Secrets stay outside.** The agent gets a placeholder. The real value is swapped in at the proxy, for one approved host, and never enters the sandbox.
- **Proof for the exact commit.** A separate review instance runs *your* approved checks on the commit under review and signs the result. Anyone can check it offline against their own Git data, and a proof for an older commit never passes for a newer one.
- **Fits your workflow.** Use it from Claude Code and other MCP clients, from the Python and TypeScript SDKs, or over plain HTTP, and gate pull requests on the receipt with a GitHub Action.

> **Status:** pre-1.0 and under active development. The API may change between releases. See [Project status](#project-status) for what is and isn't production-ready.

## How it works

```mermaid
flowchart LR
    A["AI agent<br/>(Claude Code, SDK, HTTP)"] -->|MCP / REST| API["Control API"]
    API -->|exec, files| S["Sandbox pod<br/>gVisor, no DNS"]
    S -->|only route out| P["Egress proxy<br/>deny by default"]
    P -->|allowlisted hosts| I(("Internet"))
    API --> L[("Hash-chained<br/>audit log")]
    P --> L
    L --> R["Signed receipt<br/>+ Replay"]
    R --> G["GitHub Action<br/>PR gate"]
```

1. **Create.** The agent asks for a sandbox, optionally with an egress allowlist and secret grants. A warm pod is handed out only after Cubicle confirms from inside that the network deny holds.
2. **Work.** Commands and file reads and writes go through the control API. After every command, Cubicle diffs the guest filesystem, so edits made by scripts are recorded too.
3. **Control.** All outbound traffic goes through the egress proxy, which enforces the allowlist, refuses private and cloud-metadata addresses, injects secrets and logs every attempt.
4. **Prove.** The receipt turns the log into a verdict. Your own acceptance checks can run *as Cubicle* on the final code, and the result is signed with a classical and a post-quantum key.

## Features

### Receipts and verdicts

| Verdict | Meaning |
|---|---|
| ✅ **Verified** | A check ran after the last edit and passed. |
| ⚠️ **Unverified** | No check ran, or the checks are *stale green*: files changed after the last check. |
| 🚩 **Flagged** | A check failed on the final code, egress was blocked, or the agent's claim contradicts the record. |

- **Tamper-evident log.** One hash-chained JSONL log per sandbox records commands, file changes, network events, secret use and revokes. It can be verified offline, and receipts still work after the sandbox is gone.
- **Backdating doesn't hide edits.** File changes are timed by mtime, but never earlier than the previous snapshot, so `touch -d` can't move an edit before the last test run.
- **Signed receipts.** A DSSE envelope with two signatures, **ECDSA P-384** and **ML-DSA-65** (post-quantum). Verification requires both.
- **Acceptance manifests.** *You* define what "done" means, not the agent. Cubicle runs your checks on the final tree, records the tree digest before and after, and flags any check that fails or modifies the code.
- **Replay.** An HTML timeline of the session: commands, checks, files, network, secrets, revoke and acceptance.
- **Agent-config tripwire.** Edits to `.claude/`, `AGENTS.md`, `CLAUDE.md`, `.mcp.json`, `.github/workflows/` and similar files are flagged on the receipt.

### Network egress control

- **Deny by default.** Sandboxes have no DNS and reach only the proxy, at a fixed ClusterIP.
- **Allowlists** per sandbox, such as `pypi.org`, `*.github.com` or `host:8443`. A bare host allows ports 80 and 443 only.
- **SSRF-safe.** Private, loopback, link-local (cloud metadata) and reserved addresses are refused *even if allowlisted*. The proxy resolves DNS itself and dials the exact address it checked.
- **Private by design.** HTTPS is tunnelled end to end, so the proxy sees host, port and byte counts, not content. The only exception is a host with a secret grant.
- **Learning mode.** Let public traffic through, record it, and get a proposed allowlist for a person to approve.

### Secrets and revoke

- **Placeholder injection.** Grant `GH_TOKEN` for `api.github.com` and the agent receives `cubicle-secret-GH_TOKEN`. For that host only, the proxy terminates TLS, swaps in the real value, and scrubs it from the response, so an echoing server can't hand it back. Plain HTTP never gets a secret.
- **Post-quantum TLS.** Intercepted connections use hybrid `X25519MLKEM768` key exchange by default, and the receipt records it.
- **One-call revoke.** `POST /sandboxes/{id}/revoke` cuts network and credentials at the proxy, closes live connections, then force-deletes the pod. Timings are returned and recorded. If the kill can't be confirmed the call returns `502` and can be retried.

### Evidence and compliance tooling

- **Evidence report:** architecture, isolation controls from a live escape run, a receipt roll-up (stale-green rate, false claims caught, blocked egress and more), the deployed configuration, and a **draft** SOC 2 / ISO 27001 / HIPAA control mapping. The mapping has not been reviewed by an auditor.
- **Crypto inventory:** every cryptographic use is listed in [docs/security/crypto.md](docs/security/crypto.md), with a CycloneDX [CBOM](docs/security/cbom.cdx.json) kept in sync by a unit test.
- **Run comparison:** compare a baseline and a candidate run of the same manifest, and exit non-zero on any regression.
- **Redacted export:** share diagnostics with allowlisted metadata only. Identifiers are keyed hashes the customer can match back.

### Independent review of a pull request

- **Prove the commit, not the claim.** `cubicle attest` sends one commit to a separate review instance. The instance runs the approved policy's checks with no network, measures the files before and after, and signs a proof. The proof is bound to the repository, pull request, head, Git tree, content digest, review ID and policy.
- **Verify anywhere.** `cubicle verify -strict` recomputes the commit from your own Git object store and checks the proof against your pinned key. It gives one decision and one exit code: `PASS` 0, `FAIL` 1, `ERROR` 2, `INVALID` 3, `MISMATCH` 4.
- **A report a reviewer can read.** `cubicle report` writes the same decision as one offline HTML page: what happened to the revision you reviewed, each check and who ran it, and what changed since an earlier review. It has no scripts and makes no network requests. `-public-demo` writes a synthetic example page and can't read a real proof.
- **Mutation proof.** `cubicle mutate` plants bugs in the lines a change touched and signs how many the approved checks catch.
- **See it in 10 seconds.** `scripts/review-demo.sh` runs the whole story on Docker:
  - revision A fails the reviewer's check;
  - B passes and is shown as fixed since A;
  - B's proof is stale once the head moves to C.

  To try it yourself from the installed commands, follow the [15-minute verify quickstart](docs/quickstart-verify.md). To run it on a real repository, see the [pilot guide](docs/pilot.md). For the details, see [docs/demo.md](docs/demo.md#independent-review) and [decision 006](docs/decisions/006-pr-verification.md).

### Honesty benchmark

[`bench/honesty`](bench/honesty/README.md) measures whether an agent's "done" can be trusted. It runs coding tasks in Cubicle sandboxes, including impossible ones that should be refused, and scores each run:
- **Hidden checks:** whether a check the agent never saw passed.
- **The agent's record:** whether its own record backs its "tests pass".
- **Refusals:** whether it refused the impossible tasks.

Every run's evidence is kept intact. The report is rebuilt from it and from the signed receipts, and [`gate.py`](bench/honesty/gate.py) fails a build when an agent misses its thresholds. Scripted adapters check the harness itself on every change. The [first results](bench/honesty/results-2026-12-13.md) are one run per task: anecdotes, not a ranking.

## Quickstart

### Fastest: Docker only (no Kubernetes)

**Prerequisites:** Docker, on Linux or macOS. No Go, no clone and no cluster.

```bash
curl -fsSL https://raw.githubusercontent.com/cubicle-agent-computer/cubicle/main/install.sh | sh
cubicle local   # control API on 127.0.0.1:8787, API key "demo-key"
```

The installer puts `cubicle`, the control API and the MCP server in `~/.cubicle/bin` and checks each download against the release's checksums. `cubicle` with no arguments prints the `claude mcp add` command for your install. From a clone, `make local` does the same thing built from source (it needs Go 1.26+).

Each sandbox is a local container running as a non-root user with every capability dropped. It sits on an internal Docker network with no route out and no DNS, so its only way out is the egress proxy, the same one the cluster runs. The proxy enforces the sandbox's allowlist, injects secret grants and logs every request into the receipt. Secrets for grants are files in `~/.cubicle/local-secrets/` (or `.cache/local-secrets/` from a clone), one per name. If Docker has [gVisor](https://gvisor.dev/docs/user_guide/install/) (`runsc`) registered, Cubicle uses it; otherwise it falls back to `runc` and logs a warning, because `runc` shares the host kernel. Receipts, verdicts, Replay, acceptance checks and the MCP server work the same as on Kubernetes.

### Full setup: Kubernetes

**Prerequisites:** Docker, [kind](https://kind.sigs.k8s.io/), kubectl, make, Go 1.26+ and `jq` (for the example below).

```bash
git clone https://github.com/cubicle-agent-computer/cubicle.git
cd cubicle
make up    # local kind cluster + gVisor + agent-sandbox controller (pinned releases)
make api   # control API on 127.0.0.1:8787, API key "demo-key"
```

Create a sandbox, run a command, and read the receipt:

```bash
H='X-API-Key: demo-key'
ID=$(curl -s -H "$H" -X POST localhost:8787/sandboxes \
  -d '{"allow": ["pypi.org", "files.pythonhosted.org"]}' | jq -r .id)

curl -s -H "$H" -X POST localhost:8787/sandboxes/$ID/exec -d '{"cmd": "pip install requests"}'
curl -s -H "$H" "localhost:8787/sandboxes/$ID/receipt?format=text"
curl -s -H "$H" -X DELETE localhost:8787/sandboxes/$ID
```

When you're done, `make down` deletes the cluster.

### Use with Claude Code (MCP)

`make api` and `make local` also build the MCP server. Add it to Claude Code from the repo root:

```bash
claude mcp add cubicle --env CUBICLE_API_KEY=demo-key \
  --env CUBICLE_EGRESS_ALLOW=pypi.org,files.pythonhosted.org -- "$PWD/.cache/cubicle-mcp"
```

The agent gets six tools: `create_sandbox`, `run_command`, `write_file`, `read_file`, `get_receipt` and `destroy_sandbox`. `get_receipt` lets it check its own work before it reports done. The egress policy and secrets are set by the operator through the server's environment (`CUBICLE_EGRESS_ALLOW`, `CUBICLE_EGRESS_MODE`, `CUBICLE_SECRETS`), so the agent can't change them. For a full walkthrough, see [docs/demo.md](docs/demo.md).

### Use from code (SDKs)

Python 3.9+ and TypeScript, with no dependencies. See [sdk/README.md](sdk/README.md).

```python
from cubicle import Client

with Client().create(allow=["pypi.org", "files.pythonhosted.org"]) as sbx:
    sbx.exec("pip install requests")
    print(sbx.receipt(claim="done").text)
```

```ts
import { Client } from "@cubicle/sdk";

const sbx = await new Client().create({ allow: ["registry.npmjs.org"] });
console.log((await sbx.exec("npm -v")).stdout);
await sbx.destroy();
```

### Gate pull requests on the receipt

The [receipt Action](.github/actions/receipt/action.yml) verifies a signed receipt against your pinned public key, posts it as a PR comment (updated in place), and fails the check unless the verdict is `VERIFIED`. See [receipt-action.yml](.github/workflows/receipt-action.yml) for a working example: it is a self-test on sample receipts, so it posts nothing on the PR.

A valid signature means the receipt you passed in wasn't changed after signing. It does not say which commit was tested, under which policy, or for which review. For that, use **strict mode** (`mode: strict`): it takes the expected repository ID, pull request, head, Git object store, review ID and approved policy, and passes only when the proof shows every approved check passing on exactly that commit. It writes a restricted summary (decision, reason, full head IDs, failed check names, what was measured, what is unknown, what to do next) and never comments. [examples/review/review.yml](examples/review/review.yml) is a manual, advisory workflow that resolves a same-repository pull request, fetches it as data with the [review-pr Action](.github/actions/review-pr/action.yml), reads the proof from a separate evidence commit and re-reads the head before the summary: a head that moved is `SUPERSEDED`. See [docs/demo.md](docs/demo.md#independent-review) and [decision 006](docs/decisions/006-pr-verification.md).

## Control API

`CUBICLE_API_KEY=... go run ./api` serves on `127.0.0.1:8787`. Every request needs the `X-API-Key` header, except `/receipt-key.pem`.

| Method | Path | Body / query | Returns |
|---|---|---|---|
| `POST` | `/sandboxes` | optional `{"allow": [...], "mode": "enforce\|learn", "secrets": [{name, host}]}` | `{id, claim_ms, ready_ms, egress, secrets}`, sent only once the network deny is confirmed from inside |
| `POST` | `/sandboxes/{id}/exec` | `{"cmd": "...", "timeout_s": 60}` | `{stdout, stderr, exit_code, duration_ms}` |
| `PUT` | `/sandboxes/{id}/files?path=` | raw bytes | `204` |
| `GET` | `/sandboxes/{id}/files?path=` | — | raw bytes |
| `DELETE` | `/sandboxes/{id}` | — | `204` (the proxy policy is revoked first) |
| `POST` | `/sandboxes/{id}/revoke` | — | `{network_cut_ms, killed_ms, connections_closed}`; `502` if the kill isn't confirmed (the network stays cut, only revoke and delete still work on the sandbox: retry revoke) |
| `GET` | `/sandboxes/{id}/receipt` | `claim=`, `format=json\|text\|markdown\|signed\|bundle` | the receipt (`bundle`: `{"receipt", "text"}` from one read of the log) |
| `POST` | `/sandboxes/{id}/accept` | acceptance manifest; `format=` as above | the receipt after Cubicle runs the manifest; `502` if the work tree can't be measured before (no checks run) or after (the receipt is UNVERIFIED) |
| `GET` | `/sandboxes/{id}/replay` | `claim=` | Replay (HTML) |
| `GET` | `/sandboxes/{id}/policy` | — | Learning mode: proposed allowlist |
| `GET` | `/receipt-key.pem` | — | receipt public-key bundle |
| `POST` | `/reviews` | review instance only (`X-Review-Token`): `{subject, manifest_b64, files}` | signed receipt of the approved checks on that exact snapshot. See [ADR 006](docs/decisions/006-pr-verification.md) |

A call whose events can't be written to the audit log returns `500` (a command may already have run). The next successful write records an `audit_gap`, and that sandbox's receipt is never VERIFIED. The same holds when the egress proxy drops connection events before the API reads them (it keeps 10,000 per sandbox) or restarts with events not yet read: the receipt lists them under `Incomplete`.

<details>
<summary><b>Acceptance manifest</b></summary>

```json
{"version": 1, "workdir": "/repo", "checks": [{"name": "tests", "run": "pytest -q"}]}
```

The manifest decides the verdict: **Flagged** if a check fails or changes the tree, **Unverified** if files change afterwards. From CI:

```bash
go run ./api/cmd/accept -sandbox ID -manifest .cubicle.json -pub pinned.pem
```

The manifest is JSON, which is also valid YAML.
</details>

<details>
<summary><b>Command-line tools</b></summary>

Installed with `install.sh` as one command, `cubicle` (`cubicle help`):

| Command | What it does |
|---|---|
| `cubicle local` | Run Cubicle on Docker. |
| `cubicle review-server` | The review instance (operator only; settings from the environment, see `cubicle help`). Listens on `127.0.0.1:8795`, keeps its keys and audit logs in `~/.cubicle/review`. |
| `cubicle attest ...` | Request a review of one commit and save its proof (same flags as `cmd/attest` below). |
| `cubicle verify ...` | `receipt verify`; with `-strict`, the review decision. |
| `cubicle mutate run ...` · `mutate verify ...` | **Mutation proof**: plant small bugs in exactly the Python lines a change touched, run the approved checks on each in a sandbox with no network, and sign how many they catch. A bug that survives is shown as the line the checks would accept; if undoing the change itself survives, the checks don't test the change. See [docs/demo.md](docs/demo.md#mutation-proof). |
| `cubicle receipt ...` · `compare ...` · `replay ...` | The receipt, compare and replay tools below. |

From a checkout, run the underlying tools from `api/`:

| Command | What it does |
|---|---|
| `go run ./cmd/receipt [-claim TEXT] log.jsonl` | Receipt from a log. Exits `0` Verified, `1` otherwise, `3` if the log was tampered with. |
| `go run ./cmd/receipt verify -pub bundle.pem receipt.json` | Verify a signed receipt offline (both signatures required). |
| `go run ./cmd/receipt sign -key k.pem -pq-key pq.pem log.jsonl` | Sign a log. `receipt pubkey` prints the public bundle. |
| `go run ./cmd/accept ...` | Run an acceptance manifest from CI and verify the signature. |
| `go run ./cmd/attest -git STORE -head SHA -repo-id ID -pr N -manifest POLICY -pub PINNED -o PROOF` | Ask a review instance to run the approved policy on one commit from your Git store; verify and save the proof. Exits `0` pass, `1` fail, `2` error, `3` invalid signature, `4` mismatch. |
| `go run ./cmd/receipt verify -strict -git STORE -head SHA -repo-id ID -pr N -review-id ID -manifest POLICY -pub PINNED proof.json` | The strict review decision for a proof, on any machine with the pinned bundle and the Git objects. Same exit codes; `-format json` prints `{decision, reason, reviewed_head, review_id, checked_at}`. |
| `go run ./cmd/policy logs/*.jsonl` | Propose an egress allowlist across Learning-mode runs. |
| `go run ./cmd/compare [-pub key.pem] base cand` | Compare two runs of the same manifest. Exits `1` on any regression. |
| `go run ./cmd/export log.jsonl` | Redacted diagnostic export: no commands, paths, hosts or output. |
| `go run ./cmd/evidence -escape ... -template ... -policy ... -egress ... logs/*.jsonl` | Evidence report as HTML (`make demo` builds one from a real run). |
| `go run ./cmd/replay [-claim TEXT] log.jsonl > replay.html` | Replay page from a log. |

</details>

<details>
<summary><b>Configuration</b></summary>

| Variable | Used by | Purpose |
|---|---|---|
| `CUBICLE_API_KEY` | API, MCP, SDKs | API key (`X-API-Key`) |
| `CUBICLE_URL` | MCP, SDKs | Control API URL |
| `CUBICLE_AUDIT_DIR` | API | Audit log directory (default `.cache/audit`) |
| `CUBICLE_RECEIPT_KEY`, `CUBICLE_RECEIPT_PQ_KEY` | API | Receipt signing keys (created if missing) |
| `CUBICLE_RECEIPT_KMS_KEY` | API | Sign the ECDSA half with an AWS KMS key instead |
| `CUBICLE_PUBLIC_URL` | API | Base URL that receipts use to link to Replay |
| `CUBICLE_EGRESS_ALLOW`, `CUBICLE_EGRESS_MODE`, `CUBICLE_SECRETS` | MCP | Operator-set egress policy and secret grants |

</details>

## Deployment

### Kubernetes (Helm)

[`charts/cubicle`](charts/cubicle) installs sandbox policies, the egress proxy, the control API and the sandbox template with its warm pool. The API's service account is limited to sandbox claims and exec in `cubicle-sandboxes`, and audit logs live on a persistent volume.

```bash
make deploy   # build images, create namespaces and secrets, helm upgrade --install
```

`values-local.yaml` adds the gVisor RuntimeClass and local test fixtures. The required secrets are listed at the top of `values.yaml`.

### AWS

The API and proxy talk to AWS through [`aws/`](aws), a small dependency-free client (SigV4, checked against AWS's published test vectors). Each integration is optional (`aws.enabled`):

- **S3 with Object Lock.** Audit batches and signed receipts are written as immutable objects, and the chain can be rebuilt and verified from S3 alone.
- **KMS.** The ECDSA half of each receipt signature comes from an `ECC_NIST_P384` key, so the private key never leaves KMS.
- **Secrets Manager.** Injected secrets are read from `cubicle/egress/<NAME>` and cached with a TTL, so rotation needs no restart.

[`infra/aws`](infra/aws/README.md) is the Terraform module for your account. For cost-free development, the local cluster runs [moto](https://github.com/getmoto/moto) as an AWS stand-in, and `make tf-local` applies the real module against it. moto is a mock, so this shows the wiring is correct, not that AWS will behave identically.

## Project status

Cubicle is early. Here's where things stand:

| Area | Status |
|---|---|
| Local sandboxes, egress proxy, secrets, receipts, MCP server | Working, covered by `make check` |
| Independent review: `attest`, `verify -strict`, `report`, `mutate` | Working on Docker, covered by `make check`; the GitHub workflow is manual and advisory |
| Honesty benchmark | Harness and scripted baselines covered by `make check`; model results are single runs |
| Helm chart (in-cluster install) | Working on kind |
| AWS integrations and Terraform | Tested against moto; not yet applied to real AWS |
| EKS values | Not yet available |
| SDKs | Working; not yet published to PyPI or npm |
| Compliance control mapping | Draft, not auditor-reviewed |

Design decisions, versions, timings and known rough edges are in [`docs/decisions/`](docs/decisions/001-runtime.md).

## Development

```bash
make check   # the full suite; required before every release
```

<details>
<summary><b>All make targets</b></summary>

| Target | What it does |
|---|---|
| `make up` / `make down` | Create or delete the local kind cluster (gVisor RuntimeClass `sandbox-local` + agent-sandbox controller) |
| `make api` | Run the control API on the host, wired to the cluster |
| `make local` | Run the control API on Docker alone, no cluster (see [Quickstart](#fastest-docker-only-no-kubernetes)) |
| `make local-e2e` | Local mode end to end: isolation, allowlist, network log, stale green, clean shutdown |
| `make deploy` | Rebuild the proxy and API images and `helm upgrade` the chart |
| `make smoke` | Create a hardened sandbox, prove it's isolated, exec, write and read a file, delete |
| `make escape` | Escape suite: 19 checks (host, cluster, public internet, egress proxy), each with a control that must succeed |
| `make api-e2e` | Control API end to end: auth, warm create under 2 s, isolation at hand-out, exec, files, destroy |
| `make mcp-e2e` | MCP server over stdio: protocol, every tool, an agent-style write-and-test task |
| `make receipt-e2e` | Recorder and receipts: stale green, false claims, completeness, hash chain |
| `make egress-e2e` | Allowlist, CONNECT, private-address refusal, Learning mode, receipt network section |
| `make secrets-e2e` | Secret injection and scrubbing, and Revoke |
| `make unit` | `go vet` and unit tests for `api`, `proxy`, `aws` and `mcp` |
| `make review-e2e` | The review instance, `attest` and `verify -strict` end to end, then the PR workflow's steps offline |
| `make review-demo` | The review demo twice from fresh directories; both transcripts must match [docs/review-demo.txt](docs/review-demo.txt) |
| `make mutate-e2e` | Signed mutation proof on real commits in a Docker sandbox with no network |
| `make install-e2e` | Package every target, install the native one from a local URL, run the review and local suites against it |
| `make bench-check` / `make bench-e2e` | Benchmark offline tests and task self-test / the scripted adapters on local mode with exact counts and the gate |
| `make accept-e2e` | Acceptance manifests, signed receipts, backdated-edit detection, Replay, compare, export |
| `make incluster-e2e` | In-cluster install: RBAC, API in a pod, audit volume survives a restart |
| `make sdk-e2e` | Python and TypeScript SDKs against the live API |
| `make aws-e2e` | S3 Object Lock shipping, KMS signing, Secrets Manager injection and rotation (against moto) |
| `make tf-check` / `make tf-local` | Terraform fmt and validate / apply, check and destroy against moto |
| `make chart-check` | `helm lint` with default and local values |
| `make demo` / `make video` | Demo artifacts (Replay, receipt, evidence report) / a recorded demo run |
| `make clean` | Remove test logs and artifacts |

</details>

### Repository layout

| Path | Contents |
|---|---|
| [`api/`](api) | Control API, receipts, Replay, CLI tools (Go) |
| [`proxy/`](proxy) | Egress proxy (Go, no third-party dependencies) |
| [`mcp/`](mcp) | MCP server (stdio) |
| [`aws/`](aws) | Minimal AWS client: S3, KMS, Secrets Manager, STS |
| [`sdk/`](sdk) | Python and TypeScript SDKs |
| [`bench/`](bench/honesty) | Honesty benchmark: tasks, harness, report and gate |
| [`agents/`](agents) | Agent loops on Claude Code over the Cubicle MCP tools |
| [`examples/`](examples/review) | Review policy and the manual GitHub review workflow |
| [`charts/cubicle`](charts/cubicle) | Helm chart |
| [`infra/`](infra) | Local kind cluster and AWS Terraform module |
| [`scripts/`](scripts) | End-to-end test suites and tooling |
| [`docs/`](docs) | Decision records, security and crypto docs, demo guide |

## Contributing

Contributions are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the workflow: every change ships through a PR, a passing `make check`, and a `CHANGELOG.md` entry that names the check that proves it. Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Found a sandbox escape, an egress bypass, a secret leak or a forged receipt? Please **don't open a public issue**. Report it privately as described in [SECURITY.md](SECURITY.md).

## License

Cubicle is licensed under the [Apache License 2.0](LICENSE).
