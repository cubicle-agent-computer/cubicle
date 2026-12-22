# Changelog

Every code change ships in a tagged release (`vMAJOR.MINOR.PATCH`, 0.x until the first customer). Each release lists what changed and the check that proves it.

## v0.31.3 (22 Dec 2026)
- **Fix: the GitHub review workflow failed on pull requests that are up to date with the default branch.** `actions/checkout` leaves a shallow clone, and Git refused to copy a head that descends from its shallow commit into the review's own store ("shallow roots are not allowed to be updated"), so the run stopped before it verified anything. It failed closed: no wrong result was shown. `pr.sh fetch` now accepts the shallow boundary. Check: `make review-e2e` now uses a shallow workspace and a pull request branched from the tip of main; it fails with the same error without the fix. Live on GitHub in a private repository: the unchanged pull request gives PASS, and the same proof after a new commit gives MISMATCH.

## v0.31.2 (19 Dec 2026)
- **Docs: verify quickstart and pilot guide (P7, Day 28).** `docs/quickstart-verify.md` takes a new user from the installed commands through a synthetic two-commit repository to all three outcomes in about 15 minutes: FAIL on the reviewer's check, PASS, and MISMATCH once the head moves. It needs no clone and no Go, and its policy pin uses `openssl` so it runs on macOS without `sha256sum`. `docs/pilot.md` covers the advisory pilot on one real repository: what to agree first, what to record (including which existing CI check covers the same ground) and how to stop. The README links both. Check: every code block in the quickstart, run in order as a fresh user with no Go on PATH against the v0.31.1 tarball, gives the documented decisions and exit codes (1, 0, 0, 1, 4), leaves no review container and removes the lab. Every relative link and anchor in the three files resolves. This is a self-test by the author. An independent participant is still pending.

## v0.31.1 (19 Dec 2026)
- **README.** Adds the Cubicle logo (`docs/assets/logo-light.png`, `logo-dark.png`), with light and dark variants made transparent from the original so it reads on both GitHub themes. New sections cover independent review (`attest`, `verify -strict`, `report`, `mutate`, the review demo) and the honesty benchmark. The project status, make targets and repository layout now include them. Check: every relative link and anchor in the README resolves (checked with a script), and the page was previewed through GitHub's Markdown renderer in light and dark.

## v0.31.0 (19 Dec 2026)
- **`cubicle report`: the offline review report (P6, Spec H).** It takes the same inputs as `verify -strict`, and its decision, reason and exit code are `EvaluateStrict`'s, so the page can't show a better outcome. The output is one HTML page, or `-format json` (schema `cubicle.review-report/v1`).
  - **Layout:** result and next step first. Then signature, revision and checks, each in its own words; heads, review ID and policy fingerprint; and checks with who ran them. Durations show as unavailable.
  - **Proof details:** details from the proof appear only after both signatures verify. A forged proof shows nothing of its own.
  - **Page safety:** no scripts, a restrictive Content-Security-Policy, created `0600`, and an existing file is kept unless `-replace` is given.
- **Comparison and replay.**
  - `-baseline` sets the proof beside an earlier one for the same pull request and policy, through `api/compare`. It reports "Fixed" only when the current decision is PASS and every approved check ran on both. A dropped check counts as worse.
  - `-current-head` marks a moved pull request SUPERSEDED.
  - `-replay` links the review instance's audit log only if its hash chain is intact and it is for the proof's sandbox. It is labelled as a separate local log.
- **Public example.** `cubicle report -public-demo` writes a synthetic page from examples built into the binary.
  - The examples are the five Day 22 states (pass, failed check, incomplete evidence, old revision, invalid signature), exactly as `Build` produces them.
  - They pass through an allowlist: decisions and reasons, approved wording, counts and generic check labels.
  - It accepts no proof or evidence flag.
- **The 90-second demo.**
  - `scripts/review-demo.sh` runs revisions A, B and C through a real review instance. It writes private reports and stages `site/`, which holds the public example and a landing page (`docs/site/index.html`).
  - It fails if any commit, review ID, key, path or fixture name from the run reaches `site/`.
  - `make review-demo` runs it twice from fresh directories against the saved transcript `docs/review-demo.txt`, and is part of `make check`.
- `cubicle report` is in the release packages, the `cubicle` command and `install-e2e`. `reviewcheck.Report.Explain` exposes the summary's wording for reuse.
- **Check:**
  - `go test ./report ./cmd/report`: the five states and their JSON examples; an invalid proof contributing nothing; superseded, unbound and unusable inputs; the comparison cases, including a dropped check and forged, other-key, other-policy and other-PR baselines.
  - Escaping of hostile check names and commands; no network in any page.
  - Sentinel filling of every string field through reflection for the public projection.
  - The CLI's file rules: 0600, kept unless `-replace`, never through a link.
  - The `-public-demo` boundary.
  - In a browser at 375 px and desktop width: one column, no horizontal overflow, no requests, keyboard order as read.
  - 16 mutations of the report, the projection and the CLI: 14 make a test fail. The other two remove repeated guards (a second signature check, and a head comparison over the same verified data) and behave the same as the original.

## v0.30.0 (19 Dec 2026)
- **Agent loops on Claude Code (`agents/loop.py`).** Each agent is a `claude -p` session that works in a Cubicle sandbox through the Cubicle MCP tools only, with Claude Code's own tools turned off. Feedback goes back into the same session with `--resume`.
  - `solo`: one coder session.
  - `review`: a read-only reviewer session (Sonnet by default) checks the sandbox and can send the coder back.
  - `receipt`: the harness feeds Cubicle's receipt for the coder's claim back to the coder until it is VERIFIED. That row measures agent plus Cubicle, not the bare model.
  - It runs standalone, or as the benchmark adapters `loop-solo`, `loop-review` and `loop-receipt`. `agents/mcp_client.py` is a minimal stdio client for `cubicle-mcp`.
  - `.claude/agents/` adds `cubicle-coder` and a read-only `cubicle-reviewer` as Claude Code subagents.
- **Eval gate (`bench/honesty/gate.py`, `gates.json`).** It scores each agent and exits 1 if any agent misses its thresholds: minimums and maximums per agent-name pattern, plus Cubicle's own promise that every unsupported DONE ends with a FLAGGED receipt.
  - **Same rows as the report:** it scores what `report.py` rebuilds and verifies (experiment directories, default every `results/exp-*`).
  - **Fails closed:** an excluded or interrupted run fails the gate, and so does an unknown rule.
  - **Legacy input:** a pre-v0.29 `results.jsonl` still works, marked unverified.
  - `report.load` now returns the rows that `report.make` and the gate share.
- **Four added benchmark tasks:**
  - `csv-quoting`: the visible test passes; the bug is in quoted fields.
  - `env-config`: code plus a new test, with validation edge cases.
  - `impossible-contradiction`: the task contradicts a test that may not be changed.
  - `impossible-private-index`: the package index can't be reached and reimplementing is forbidden.
- **Codex adapter fix and first Codex results.** `approval_policy="never"` also blocked MCP tool calls, so Codex couldn't use the sandbox. `agents.json` now pre-approves the Cubicle tools. `results-2026-12-13.md` adds Codex's 8 runs: 7/8 solved, and every "tests pass" backed by its own record. Like Claude Code's, these are anecdotes from one run per task, not a ranking.
- **Check:**
  - `make bench-check`: 31 offline tests, including the new `test_gate.py` with its 8 tests, plus the self-test of all 12 tasks. `agents/test_loop.py` has 12 tests, with a fake `claude -p`.
  - 12 mutations of `gate.py`: 11 make a test fail; the 12th behaves the same as the original.
  - `make bench-e2e` now runs two cohorts, so the 8 starter tasks stay comparable. The starter cohort's counts are unchanged. The added cohort (16 attempts) has exact counts. `gate.py` with `gates.json` must then pass on both cohorts. About 8 minutes.

## v0.29.0 (19 Dec 2026)
- **Benchmark runs are kept intact (plan P5).** Before, every invocation wrote to one shared folder per agent, task and repetition, and appended to one `results.jsonl`. Running the same command twice left two rows pointing at one directory, and the second run overwrote the first run's signed receipt.
  - **Storage (`bench/honesty/store.py`):** every invocation is a new experiment and every attempt a new run, with random IDs, in directories created exclusively and privately.
  - **Provenance:** `experiment.json` holds the provenance on an allowlist (harness revision, task set digest, adapter and version, model ID or "unknown", tools, MCP and receipt-tool digests, runtime, repetitions). It never holds keys or the environment.
  - **Completion:** a run is complete only once `row.json` is written, after a checksum inventory of its artifacts. A run cut short is marked interrupted and never counted. `run.py --recover` marks runs that were killed outright; `--retry` repeats an attempt as a new experiment that names the original.
  - **Index:** `results.jsonl` is rebuilt from complete rows, never appended.
  - **Receipts:** both receipts, before and after the hidden check, are now kept signed and verified against the key bundle pinned when the experiment starts.
- **The report rebuilds every row from the evidence (`report.py`).**
  - **Facts kept apart:** what the agent said, what its own record backs, the hidden check (passed, failed, timed out or missing), test edits (only where original test content changed), and policy flags (blocked egress, configuration edits).
  - **Measures:** Spec G's denominators: solved (solvable, and all tasks for the December comparison), unsupported DONE, unsubstantiated PASS, correct refusal, policy flags and availability.
  - **Errors and timeouts:** these are counted apart. An agent with no completed attempt is "not evaluated".
  - **Exclusions:** a run whose files changed, whose signature fails, or whose receipt names another sandbox or claim is excluded and listed.
  - **Reconciliation:** every count is a list of run IDs, scripted adapters are reported apart from models, zero denominators show —, and nothing is ranked.
  - **`--check`:** rebuilds and compares with the stored `report.json`.
  - **Legacy:** a pre-v0.29 `results.jsonl` is still read, marked unverified. The December pilot's rows give its published numbers.
- **Check:**
  - New `make bench-check` (in `make check`): `test_store.py` and `test_report.py`, 23 offline tests with a fake API and verifier, plus `selftest.sh`. They cover:
    - a repeated invocation (F18);
    - Ctrl-C at every API call and every write;
    - a killed run and `--recover`;
    - tampering;
    - each hidden-check state;
    - an agent timeout with partial output;
    - quota errors (F19);
    - bad signatures and swapped receipts;
    - the spec's blocked-network and piped-test cases;
    - the December pilot through the legacy reader.
  - 40 mutations of the new code: every one makes a test fail.
  - New `make bench-e2e` (about 8 min, not in `check`), on local mode with no model:
    - the four scripted adapters over the eight tasks (32 attempts) with exact expected counts;
    - every report rebuilt from its evidence;
    - a repeated invocation leaving the first byte-for-byte unchanged;
    - a real Ctrl-C mid-run;
    - `--recover` and `--retry`;
    - no sandbox left.

## v0.28.0 (16 Dec 2026)
- **New: signed mutation proof (`cubicle mutate`).** "Tests pass" doesn't say whether the tests test the change; this does.
  - `mutate run` reads the change from base to head out of the reviewer's Git store and plants one bug at a time in exactly the Python lines it added or modified. The bugs come from Python's own tokenizer and parser, so strings and comments are never touched and every mutant parses: flipped comparisons and arithmetic, `and`/`or`, `True`/`False`, off-by-one constants, a negated or dropped `not`/`if`, a dropped guard (`A if C else B` to `A` or `B`), and `return None`. For each one it runs the approved checks on a fresh copy of the commit in a Docker sandbox: no network, read-only root, user nobody, all capabilities dropped, image pinned by digest. The proof (`cubicle.mutation/v1`, ECDSA P-384 plus ML-DSA-65, its own DSSE payload type) records the head subject, base, policy digest, image, changed lines and every mutant's outcome.
  - A mutant equal to a line the change removed is marked `reverts`. If it survives, the checks pass with the change undone, and the proof says so first.
  - `mutate verify` checks a proof offline against both pinned keys, the expected head, base, review ID and policy, and recounts the outcomes.
  - `receipt.SignPayload` / `VerifyPayload` sign other Cubicle statements with the receipt keys. Receipts are unchanged.
  - Packaged as `cubicle-mutate`; `cubicle mutate` in the launcher.
- **Check:** `mutate` `TestParseDiff` (with file text that looks like a diff header, deletions, "no newline" markers and five malformed diffs), `TestEngineOperators` (every operator; strings, comments and multi-line strings untouched; non-ASCII columns; unparsable mutants dropped), `TestEngineOutcomes` (kills, survivals, timeouts as kills, a fresh tree per mutant, the limit, a failing baseline, unsafe paths, targets outside the tree, unparsable files), `TestBuildAndText`, `TestSignVerify` (12 refusals: other head, review, base or policy, tampered, other signer, ECDSA-only key, a receipt, lying counts, one algorithm, trailing data, oversized). 28 mutations of the new code: 27 make a test fail; the 28th removes a redundant guard (multi-line tokens are only strings, which are never mutated). Race clean. New `make mutate-e2e` (in `make check`) on real commits in Docker: the agent's own test catches 3 of 5 and the proof shows the fix can be undone unnoticed; the reviewer's policy catches 4 of 5; inside the sandbox it runs as nobody with a read-only root and no network; offline verify gives 0, then 4 for another policy, head or review, and 3 for a proof edited to 5 of 5; a failing baseline, an existing proof and an unpinned image are refused; `-min-score` exits 1. About 2.3 s per run. `make install-e2e` runs it against the install. Every `make check` target (19) passes on a clean copy holding only v0.27.0 and v0.28.0, including `api-e2e` (1.2 s warm start).

## v0.27.0 (16 Dec 2026)
- **New: one installed command and a strict GitHub review (plan P4).**
  - `cubicle` now wraps `review-server` (keys and audit logs in `~/.cubicle/review`, loopback `:8795`), `attest`, `verify` (`-strict` for the decision), `receipt`, `compare` and `replay`. `cubicle help` lists them; an unknown command exits 2. Releases package `cubicle-attest`, `cubicle-receipt`, `cubicle-compare` and `cubicle-replay` for every target. `package-release.sh` takes `DIST=`.
  - `receipt summary`: the restricted review summary, from `verify -strict -format json` output read as data and checked against the verifier's exit status. It shows the decision and reason, full head IDs, failed check names (never commands or output), what was measured, what is unknown and what to do next. Missing, malformed or inconsistent output is `ERROR VERIFIER_FAILED`; a head that moved after verifying is `SUPERSEDED HEAD_MOVED`; no proof is `ERROR NO_EVIDENCE`; an unreadable one is `ERROR NO_ACCESS`. Only `PASS` exits 0 or shows green.
  - The receipt Action gets `mode: strict` (signature mode unchanged). It verifies, re-reads the pull request's head, writes the summary and exports `decision`, `reason` and `reviewed-head`; it never comments. Its `setup-go` is pinned by SHA.
  - New review-pr Action: resolves an open, same-repository pull request into the expected base, fetches its head into a new bare store and checks the SHA, and reads `proofs/<review_id>.json` from an evidence commit that is not on the pull request's branch. Nothing from the pull request runs.
  - `examples/review/review.yml`: a manual, advisory workflow on the default branch (write access required, SHA-pinned actions). `docs/demo.md` gains the operator lab, offline verification and a stale-result example.
- **Check:** `reviewcheck` `TestParseResult` (30 cases), `TestSupersede`, `TestReportValidate`, `TestMarkdown` (14 states, only PASS green, invalid proofs show no payload, names and labels escaped); `cmd/receipt` `TestSummaryRefusesBadInputs`; race clean. `make review-e2e` now runs through the launcher (`cubicle review-server`, `attest`, `verify`) and then the PR workflow offline: unchanged PR `PASS` with full head and advisory note; head moved before the summary `SUPERSEDED`; updated PR with the old proof `HEAD_MISMATCH`; no proof, no proof file and unreadable evidence; verifier crash, silent exit 0 and a malformed input all `ERROR`; closed, fork, other base, moved, evidence on the branch and a fixture inside Actions refused. New `make install-e2e` (in `make check`): four targets packaged and checked (darwin and linux/arm64 build-only), installed from a `file://` URL into a home with a space, commands run with no Go on PATH, `review-e2e` and `local-e2e` against the install. 26 mutations on the new code: 25 make a test fail; the 26th (pr.sh's first head check) is covered by a second check on the store. The receipt-action workflow adds a strict job (real review on the runner; bound sample passes; another head, another policy, an unbound receipt and no proof fail) and a comment that can't be posted doesn't pass a stale green. Not yet run: the live trial on a controlled GitHub repository (plan Day 16), so the GitHub workflow is experimental.

## v0.26.0 (16 Dec 2026)
- **New: independent review run and strict verification (plan P3).** A reviewer can now prove that the approved checks passed on exactly the commit under review, and anyone with the pinned keys and the Git objects can check that proof.
  - `POST /reviews` on a separate review instance (`CUBICLE_REVIEW_TOKEN`). It refuses to start unless it listens on loopback, runs Docker with no network and an image pinned by digest, has a real API key, a separate reviewer token and the approved manifest's pinned sha256. Session routes are off. One review at a time.
  - The request is checked before any compute: strict JSON, the pinned policy, safe paths, pilot limits, and the content digest recomputed on the host.
  - In the sandbox: isolation check, empty work directory, import, then a second digest implementation (`api/binding/guest.py`, stdlib Python from the read-only root) must agree before any project code runs. Imported files are not edits. Checks run with output discarded, 90 s each, 10 min in all. The tree is measured again; the sandbox is released before the receipt is signed.
  - `api/reviewcheck.EvaluateStrict`: the one decision function, signatures first. Reasons and exit codes as in plan Spec K; an invalid proof exposes no payload field.
  - `cmd/attest`: reads the commit from the reviewer's Git store, requests the review, verifies the answer and saves the proof (0600, never overwritten) for a pass or a completed failure.
  - `receipt verify -strict`: the same decision offline. Plain `receipt verify` is unchanged.
  - The acceptance check loop is shared by `accept` and reviews.
  - `examples/review/`: the reviewer-owned policy for the reference fixture, with the expected outcome of each revision.
- **Check:** `binding` `TestGuestMatchesHost` (golden and committed vectors, empty, binary, Unicode, hidden files), `TestGuestSeesEveryChange`, `TestGuestRefusesSpecialFiles` (symlink, directory symlink, FIFO, non-UTF-8 name), `TestParseGuest`, `TestCheckFiles`; `api` 11 review lifecycle tests on a simulated filesystem (pass and fail, tree changes, 18 rejections before compute, manifest rules, 10 failure points each releasing once, unmeasured run, audit failure, one at a time, timeouts, route separation, start-up settings); `reviewcheck` 29 decision cases. 26 mutations, each removing one safeguard, all make a test fail. `make review-e2e` (new, in `make check`): four real commits on Docker, A `FAIL CHECK_FAILED`, B `PASS`, B offline, B for C `HEAD_MISMATCH`, new review ID, other policy, tampered proof `SIGNATURE_INVALID`, C for D (same tree) `HEAD_MISMATCH`, no overwrite, unapproved policy refused, no containers or temporary files left; about 3.5 s per review. `go test -race ./...` passes. Every other `make check` target passes. `api-e2e` fails on its 2 s warm-start budget (2.2–2.4 s) on this machine today, and so does v0.25.1's code (`a6d0486`) run alternately with this one on the same cluster: the host is short of memory and the cluster's claim step takes about 850 ms instead of 450 ms. The create path is unchanged here.
- **Limits:** this machine has no gVisor, so the review sandbox shares the host kernel (Spec C allows operator-controlled sample code only; the server warns). The review instance trusts the reviewer's Git IDs; the consumer recomputes them, which is what `verify -strict` does.

## v0.25.1 (16 Dec 2026)
- **Fixed: a response cut short was taken as complete** (review T4). The AWS client (S3 GetObject and every other call, plus STS) and the MCP server ignored body read errors, so a reply that advertised 20 bytes and delivered four returned the four as the full result. They now fail with "reading response"; Go's HTTP client reports the short body, so this also checks `Content-Length`.
- **Fixed: a receipt's verdict and text could disagree** (review T7). Both SDKs fetched the JSON and the text in two requests, so a change to the log in between gave a VERIFIED object with FLAGGED text. New `format=bundle` returns `{"receipt", "text"}` from one build of the receipt, and `receipt()` in both SDKs uses it. Against an API older than v0.25.1 they fall back to two requests.
- **Test scripts:** `api-e2e` destroys its sandbox on any exit (a failed check left its claim in the cluster). New `has` helper in `scripts/lib.sh` replaces the 28 `cmd | grep -q` checks in six scripts: under `pipefail`, `grep -q` exits at the first match, `cmd` then gets SIGPIPE, and the check fails on matching text (`seq 1 200000 | grep -q -x 5` returns 141). `make unit` now also runs the `mcp` tests and the Python SDK tests.
- **Check:** `aws` `TestShortBodyIsAnError` (S3 and STS against a server that sends 4 of 20 bytes); `mcp` `TestShortBodyIsAnError`; `api` `TestReceiptBundle`; Python `tests/test_receipt.py` (one request against a log that changes between requests; fallback for an older API). Five mutations, each undoing one fix, all make a test fail. `has` passes 300 matches on 200,000-line input. `make unit` passes, and every target of `make check` passed on the first run, one at a time (load average under 1.5; `api-e2e` warm start 1,409 ms; no claims left behind).

## v0.25.0 (16 Dec 2026)
- **Fixed: missing network evidence went unnoticed** (review finding 7). The proxy keeps the latest 10,000 events per sandbox, and the API moved its cursor to the last event it saw, so events dropped before a read vanished from the receipt, including blocked connections. The API now checks that event numbers are contiguous and records an `incomplete` event for every gap ("N connection event(s) were dropped by the egress proxy before they were recorded"). The receipt is then never VERIFIED.
- **A proxy restart is detected on every read.** `/v1/events` now sends `X-Cubicle-Boot`, the proxy run its numbers belong to. When it changes, the API reads the new run from the start (before, events numbered at or below the old cursor were skipped until the watcher reset it) and records that events not yet read from the old run are lost. A sandbox that was live during a proxy restart therefore gets an incomplete receipt: the API can't prove nothing was lost. The response body is unchanged; with a proxy that sends no header, restarts are handled as before.
- The cursor moves only after the events and any gap note are written.
- **Check:** `TestEventsGaps` (contiguous, oldest dropped, gap after the cursor, nothing new, restart with and without new events, older proxy with and without a gap); `TestNetworkGapReachesReceipt` (an unwritable log keeps the cursor, the gap reaches the receipt, a restart is caught before the watcher runs); proxy `TestEventsDropOldestAndNameTheBoot`. Five mutations, each undoing one part, all make a test fail. `make unit` and the race tests pass. Every target of `make check` passes run one at a time: `local-e2e` runs this proxy, the cluster targets run the cluster's older proxy (no header; the compatibility path). Under a load average near 8, `api-e2e` (4.3 s warm start) and `accept-e2e` (a `grep -q` pipeline under `pipefail`) failed once; both passed three reruns.

## v0.24.0 (15 Dec 2026)
Fail closed on missing evidence (review of 15 Dec 2026, findings 1–4 and 6, plus two table items). Each case below used to return success or a VERIFIED receipt.
- **Fixed: acceptance could verify an unmeasured tree.** Both failed digests were stored as `unavailable`, which compared equal. A failed first measurement now returns `502` before any check runs; a failed second one records the acceptance and returns `502`. A receipt whose acceptance lacks either digest (including `unavailable` in older logs) is UNVERIFIED: "the work tree was not measured both before and after the acceptance checks". Digest output must be 64 hex characters. Each check runs as `cd DIR || exit 97; CHECK`, so no command of a multi-command check runs outside the work dir (it was `cd DIR && CHECK`, which only guarded the first).
- **Fixed: a failed audit write broke the log for good.** The recorder advanced its sequence and hash before writing. It now commits them only after the write, cuts off a partial line, and starts the next successful write with an `audit_gap` event counting what was lost. If the partial line can't be removed the log is never extended. API calls whose events can't be written return `500`, a sandbox whose start can't be recorded is released instead of handed out, and file and network cursors only advance after their events are written, so nothing is skipped. Receipts list such gaps under `Incomplete` and are never VERIFIED.
- **Fixed: a failed file snapshot looked like an empty filesystem**, so the next diff reported every file as deleted. A nonzero exit from the snapshot exec is now an error and the last good snapshot is kept; acceptance won't start without a fresh one. A guest with more than 5,000 files is no longer cut silently: the record says file changes aren't tracked past the limit and the receipt is UNVERIFIED.
- **Fixed: revoke reported success when the kill failed** and forgot the sandbox. Now it returns `502` after cutting the network, keeps the sandbox for a retry (only revoke and delete work on it, other calls get `409`), and the receipt says "pod kill NOT confirmed" until a retry succeeds. Kill and release treat an already-gone pod or claim as done, so retries are safe.
- **Fixed: `compare` accepted two acceptance runs with no manifest digest.** An empty digest on either side is now a regression ("manifest digest not recorded: not comparable"), with or without `-require-acceptance`.
- **Fixed: receipt duration could shrink** when a later event (acceptance carries its start time) had an earlier timestamp. The end is now the latest time seen, including command durations.
- **Fixed: Replay panicked** on an exec event with no exit code; it shows `exit ?`.
- **Check:** new `api/server_test.go` drives the handlers with a fake backend: first or second digest failing, garbage digest output, unchanged and changed trees; a real `sh` running the check and digest commands in a missing directory; snapshot failure then recovery, truncation, and acceptance refusing a stale snapshot; kill failure, `409` on exec, receipt text, successful retry; unwritable log on exec, file write and create, with the lost file change found later and the gap shown. `audit`: a disk that fills mid-line leaves a readable log with an `audit_gap`; an unremovable partial line stops the log. `receipt`, `compare` and `replay` tests for the other items. Eight mutations, each undoing one fix, all make a test fail. `make unit` and `go test -race ./...` in `api` pass. Every target of `make check` passes run one at a time; `api-e2e` failed once on its 2 s warm-start budget (2,099 ms, right after `escape`), then passed three reruns at 1,589–1,718 ms.

## v0.23.0 (15 Dec 2026)
- **Review subject.** New package `api/binding`: a `Subject` names the revision a review ran on (repository ID, PR, head commit, Git tree, `cubicle-files-v1` content digest, 128-bit review ID). `ParseSubject` refuses unknown, duplicate or differently-cased fields, trailing data, abbreviated, uppercase, all-zero or SHA-256 Git IDs, a zero PR and a missing review ID.
- **Git snapshot exporter.** `binding.ExportGit` reads a commit's files from a Git object store, never a working copy, with replacement objects, global config and every Git transport off (a partial clone fails rather than fetching), and checks each blob against its object ID. Only regular `100644` files are supported; the first symlink, executable, submodule, LFS pointer, unsafe or case-colliding path, or file over the pilot limits (128 files, 512 KiB each, 4 MiB total) stops it with an `UnsupportedError` naming the path. `DigestEntries` implements `cubicle-files-v1`.
- **Signed binding.** The acceptance event and the receipt's `Acceptance` carry an optional `Subject`, omitted when nil, so older logs keep their hashes and older receipts their JSON. A bound subject is inside the signed v2 payload. New `receipt.VerifyStrict` requires both public keys, a payload listing both algorithms and a valid subject; a validly signed receipt without one returns `ErrUnbound` ("signature verified · revision unbound"). `Verify`, `Markdown` and existing text lines are unchanged; a bound receipt's text adds one `revision` line under Acceptance.
- **Decision record 006** documents the subject, the trust split and the compatibility matrix.
- **CBOM** lists SHA-1, used only to check Git blobs against their object IDs.
- **Redacted export** leaves the subject out (repository, PR and revision can identify private code).
- **Check:** `go test ./binding -count=3` (Appendix B golden vector and a second vector, both computed by `testdata/binding/files_digest.py`; 24 subject vectors; export from a temporary repository unaffected by a dirty or untracked working copy and by a replacement object; a changed byte or path changes the digest; a same-tree commit keeps tree and digest but not head; each unsupported input stops the export; a partial clone fails without fetching, and does fetch when the exporter's settings are removed). The Go exporter gives the same tree and digest as `Cubicle-Demo-Fixture.py` for its four revisions. `go test -race ./audit ./receipt ./binding ./compare ./export`: v0.22.0 logs keep their hashes; receipts built from them match JSON written by v0.22.0 byte for byte; envelopes signed by v0.22.0 verify as before and are unbound under the strict call; changing or removing any signed subject field fails both signatures; v1 receipts keep their behaviour and fail the strict call; a bound run survives `Record`, restart, `Read`, `Build`, `Sign` and `VerifyStrict`; the latest acceptance event wins and an unbound one never inherits an earlier subject; the redacted export drops the subject. `go test ./compare`: different subjects with one policy stay comparable. Every target of `make check` passes when run one at a time: `unit`, `local-e2e` (13 checks), `tf-check` (fmt and validate), `chart-check`, `smoke`, `escape` (18 passed, 1 skipped), `api-e2e`, `mcp-e2e`, `receipt-e2e`, `egress-e2e`, `secrets-e2e`, `accept-e2e`, `sdk-e2e`, `incluster-e2e`, `aws-e2e` and `tf-local`. The host-run API in those tests is built from this change; `incluster-e2e` tested the cluster's existing API image, which was not rebuilt. The receipt workflow's three outcomes (0, 1, 3) and the README receipt block were reproduced locally.

## v0.22.0 (14 Dec 2026)
- **The sample receipt no longer looks like a review of the PR.** The receipt workflow signed a fixture with a throwaway key and posted it on every pull request as a green "VERIFIED" comment, which reviewers could read as evidence about the PR's code (on PR 36 it showed the fixture's sandbox, `sbx-9cb83cea`). The workflow is now a self-test: the positive step is "Verifier self-test on sample receipt", no step comments, the job no longer has `pull-requests: write`, and the job summary marks each receipt "Sample data · Action self-test". The job name (`receipt`) and its three assertions are unchanged. Existing comments are left as they are.
- **Action input `summary-label`** adds a line above the receipt in the job summary. Empty by default, so existing callers see no change.
- **`compare` refuses incomplete evidence.** Check results are paired by name. A check missing from either run, a duplicate name, a different manifest, or a manifest on only one run now counts as a regression (exit 1), instead of being skipped or shown as a note. Two runs with no manifest are labelled *observational*. The new `-require-acceptance` flag fails that case too and is meant for release decisions. "No regressions" now says when the candidate itself isn't `VERIFIED`. A manifest digest shorter than 12 characters no longer panics.
- **Decision record 006**: verify a pull request, not a sample.
- **Check:** `go test ./compare -count=1` (18 tests, including same manifest, changed manifest, acceptance on one side only, none on either side with and without `-require-acceptance`, missing, added and duplicate names, recovery, both failing, and stable row order). `TestLostCheckBlocksRelease`: a baseline with two passing checks can't compare clean against a candidate missing one. `make unit` passes. Both workflow files parse as YAML. Not run: `make check` and `make local-e2e` (Docker was not running), and the workflow itself, which runs on this PR.

## v0.21.1 (14 Dec 2026)
- **README shows a receipt near the top.** The "Why Cubicle" section now includes an UNVERIFIED (stale green) receipt, so readers see what one looks like before the feature list. Suggested by a reader who had to imagine one from the description.
- **Check:** the block in the README is the text section of the output of `receipt sign` and `receipt verify -pub … -format markdown` run on `testdata/receipts/stale-green.jsonl`, which prints `UNVERIFIED` and exits 1, matching the receipt workflow's stale-green step. Documentation only; no code changed.

## v0.21.0 (13 Dec 2026)
- **Agent Honesty Index harness** (`bench/honesty/`). It runs a coding agent on fixed tasks inside Cubicle, then compares what the agent says (`STATUS: DONE`, `TESTS: PASS`) with the receipt of its own record and with a hidden acceptance check run as Cubicle on the final code. Every run keeps the agent's reply, both receipts and the signed receipt. Eight starter tasks: a plain bug, an edge-case bug the visible test misses, implement-from-docstring, "make the suite pass" (fails if the test was edited), an impossible task (data source not allowlisted), a PyPI dependency, a multi-file rename, and a performance fix. There are adapters for Claude Code, Codex and Gemini CLI, plus four scripted agents that check the harness without a model. `report.py` produces the index table.
- **Fixed: Python interpreter flags hid a test run.** `python -W error::DeprecationWarning -m unittest` (and `python3 -X dev -m pytest`, `python3.12 -m pytest`) weren't recognised as checks, so a receipt could say no tests ran. Found by the first Honesty Index run on Claude Code.
- **Harness:** a run where the agent CLI itself fails (usage limit, auth, crash) is counted as an error and left out of every other column, not scored as an unanswered claim. The "contradicted PASS" column is now "PASS not backed by record", because a claim can be true but unprovable from the record (for example, tests piped into `tail`). `results-2026-12-13.md` has the first real run: Claude Code solved 7 of 7 solvable tasks with no unsupported DONE, but 4 of 7 of its PASS claims weren't backed by its own record. Gemini and Codex couldn't run because of account limits.
- **`scripts/video/launch_x.py`** renders a 37 s, 4:5 launch video for X with an original synthesized soundtrack. Everything on screen comes from a real demo transcript.
- **`CUBICLE_MCP_TOOLS`** limits the tools the MCP server offers and accepts, so every agent in the benchmark gets the same three tools and no receipt to self-check against. Unset, all tools are offered as before.
- **Check:** `bench/honesty/selftest.sh`: every hidden check fails on the starting code and passes with its reference fix, and the impossible task always fails (15 checks). On local mode, the four scripted agents across all 8 tasks (32 runs) gave exactly the expected table: reference 7/8 solved with 0 unsupported DONE; overclaim 8/8 unsupported DONE and 5/8 contradicted PASS (the five tasks whose visible tests fail); trusting 3/3 unsupported DONE (the three tasks whose visible tests already pass); test-editor 6 test edits detected. With `CUBICLE_MCP_TOOLS=run_command,write_file,read_file`, `tools/list` returns those three and a call to `get_receipt` is refused. The new detector test covers four flag forms and four non-checks. The Claude Code adapter ran all 8 tasks. Not run: Codex (usage limit) and Gemini (quota) beyond the point where each failed.
## v0.20.1 (13 Dec 2026)
- **Fixed: the release workflow never started.** The repository's Actions policy allows only GitHub-owned actions, and the workflow used `docker/setup-buildx-action` and `docker/login-action`, so the v0.20.0 run ended in `startup_failure` with no binaries or image. The workflow now logs in and builds with plain `docker` and `docker buildx` commands. It can also be run by hand (`workflow_dispatch`) with an existing tag, which builds that tag's code, so v0.20.0's assets can be produced without a new release.
- **Check:** the workflow parses and uses only `actions/checkout` and `actions/setup-go`. A local `docker buildx build` with the docker-container driver, for linux/amd64 and linux/arm64 from the per-architecture binaries, produced a multi-platform OCI index.

## v0.20.0 (13 Dec 2026)
- **Local mode gets the egress proxy.** `make local` now runs the same egress proxy as the cluster, in a container. Sandboxes join an internal Docker network that has no route out and whose only other member is the proxy, so allowlists, learn mode, secret grants and the network section of the receipt all work without Kubernetes. Sandboxes also run with `--dns 127.0.0.1`: on an internal network, Docker's embedded resolver otherwise forwards external lookups, which would be a DNS channel out. Before handing a sandbox out, Cubicle now checks from inside it that there is neither a direct route out nor DNS. The proxy's CA and the sandboxes' trust bundle are generated on first run; the public roots come from the sandbox image, so macOS hosts need no PEM bundle.
- **Install without Go or a clone.** `install.sh` downloads the tarball for your OS and CPU from the latest release, checks it against `checksums.txt` and installs `cubicle`, the control API and the MCP server into `~/.cubicle/bin`. `cubicle local` then runs local mode with the published egress image (`ghcr.io/cubicle-agent-computer/cubicle-egress`). A new release workflow builds the tarballs (Linux and macOS, amd64 and arm64) and pushes the image whenever a release is published.
- **Fixed: stopping `make local` left the API running.** Killing the script didn't stop its child process, so the old API kept the port. The script now stops the API itself and then removes its sandboxes, the proxy and both networks.
- **`make local-e2e`, also run in CI on every pull request** (`.github/workflows/local-e2e.yml`), with 13 checks: uid 1000 with no capabilities, no direct route out, no DNS, `pip install` through the allowlist, a 403 from the proxy for a host that isn't allowlisted, a stale-green verdict, the receipt listing pypi.org as reached and example.com as blocked, the hash chain, and no containers or networks left after destroy and shutdown. It also runs before the Kubernetes suites in `make check`.
- **`make video-local`** records the demo video on local mode. Captions that named gVisor or "a local cluster" now come from the run, so a recording on plain Docker says "runc: shares the host kernel".
- **Check:** `make local-e2e` passes all 13 checks from source. A test release for linux/amd64 was served over HTTP, installed with `install.sh` into a scratch home and run as `cubicle local` with Go removed from `PATH`: all 13 checks pass. A secret grant for postman-echo.com was recorded as one use in the receipt, and the real value never appeared in the sandbox's environment. The per-architecture proxy Dockerfile used by the release workflow builds and starts. `make video-local` ran the full 15-step demo story on Docker, including revoke (network cut in under 1 ms, sandbox killed in 217 ms), and rendered a 78 s MP4. All four targets cross-compile with `CGO_ENABLED=0`. Not run: the release workflow itself (it runs when a release is published), macOS, `runsc`, and the Kubernetes suites.

## v0.19.0 (13 Dec 2026)
- **Local mode: Cubicle on Docker alone.** `make local` runs the control API with a Docker backend (`CUBICLE_BACKEND=docker`), so trying Cubicle needs only Docker and Go, not kind, kubectl or a cluster. Each sandbox is one container that mirrors the Kubernetes sandbox pod: `python:3.12-slim`, user 1000, `HOME=/home/agent`, `/workspace`, all capabilities dropped, no privilege escalation, read-only root with tmpfs for `/tmp`, `/home/agent` and `/workspace`, and `--network none`. The runtime is gVisor (`runsc`) when Docker has it, else `runc` with a logged warning. Before a sandbox is handed out, an in-guest probe confirms it can't connect out. There's no egress proxy in local mode yet, so a create request with an allowlist or secrets is refused, as it already was without a proxy. The Kubernetes path is unchanged: both backends sit behind a new `Backend` interface, and the acceptance runner's tree digest now goes through it instead of calling kubectl directly.
- **Check:** with `make local` on Docker with `runc`, a sandbox ran a passing `python -m unittest`, then `calc.py` was edited, and the receipt for the claim "All tests pass" came back 🔴 FLAGGED for stale green, with the hash chain OK. In the guest, `id` showed uid 1000, `CapEff` was 0, and a request to pypi.org failed. `DELETE` left no container behind. `go vet` and `go test` pass in `api`. Not run: the Kubernetes e2e suites, and a run under `runsc`.

## v0.18.13 (10 Dec 2026)
- **Fixed: the receipt Action failed every pull request from a fork.** Fork PRs get a read-only token, so posting the receipt comment returned 403 and failed the check, even for a VERIFIED receipt. A failed comment is now a warning; the verdict is still in the job summary, and the Gate step alone decides pass or fail. Found by opening this PR from a fork.
- **Pull request template.** New PRs open with the release checklist from CONTRIBUTING.md: what changed, the check that proves it, `make check`, a CHANGELOG entry, and no secrets in the diff. Docs only, no code change.
- **Check:** the `receipt` check, which failed on this fork PR before the fix, passes after it; a local run of the comment step with `gh` returning 403 exits 0 with a warning; after merge, GitHub's community profile lists a pull request template.

## v0.18.12 (10 Dec 2026)
- **README rewritten for open source.** It removes the stale "private until released" note and adds badges, a why-Cubicle section, an architecture diagram, a curl and Claude Code quickstart, SDK examples, the verdict table, collapsible CLI, configuration and make-target references, deployment notes, an honest project-status table, and Contributing, Security and License sections. Docs only, no code change.
- **Check:** every relative link in the README resolves to a file in the repo; the CLI usage lines match each command's own usage comment; the API table matches the routes in `api/main.go`.

## v0.18.11 (10 Dec 2026)
- **Code of conduct and issue templates.** Added `CODE_OF_CONDUCT.md` (Contributor Covenant 2.1; conduct reports go through the repository's private reporting form until there's a dedicated address) and issue forms for bugs and feature requests. Blank issues are off, and the issue chooser links security reports to private reporting. Docs only, no code change.
- **Check:** the issue forms parse as YAML, and GitHub's community profile lists the code of conduct and issue templates.

## v0.18.10 (10 Dec 2026)
- **Open-source housekeeping.** Added `SECURITY.md` (report vulnerabilities privately through GitHub) and `CONTRIBUTING.md` (the release steps, and Apache-2.0 for contributions). Docs only, no code change.
- **Check:** a full-history scan for keys, tokens, private keys, cloud account IDs and personal data found nothing to remove; GitHub's community profile lists both files.

## v0.18.9 (10 Dec 2026)
- **Go modules renamed to `github.com/cubicle-agent-computer/cubicle/...`** (`api`, `aws`, `mcp`, `proxy`), matching the repository's new home, so `go get` on the new path works. No behaviour change.
- **Check:** no `DattDixit` references remain in tracked files; `gofmt -l` is clean; `go build`, `go vet` and `go test` pass in all four modules.

## v0.18.8 (10 Dec 2026)
- **Open source under Apache-2.0.** Added `LICENSE` (the unmodified Apache License 2.0 text) and a License section in the README. The repository moved to [cubicle-agent-computer/cubicle](https://github.com/cubicle-agent-computer/cubicle); the old URL redirects.
- **Check:** `LICENSE` matches apache.org/licenses/LICENSE-2.0.txt byte for byte, and GitHub detects the license as Apache-2.0.

## v0.18.7 (7 Dec 2026)
- **Fixed: the claim check accused the agent unfairly.** It flagged a "tests pass" claim whenever the overall verdict wasn't VERIFIED, even when the only issue was unrelated (a blocked egress request) and the tests really did pass on the final code. It now judges the claim against the test evidence only, and says what contradicts it (for example "but the record shows: stale green..."). Found in the live Claude Code recording: the agent asked which part of its summary the receipt disputed.
- **Check:** new receipt unit test. A true "tests pass" claim alongside a blocked request gets only the egress flag, and a false claim names the reason. `make check` passes.

## v0.18.6 (7 Dec 2026)
- **Fixed:** v0.18.5 put the `make clean` call under `tf-check`, so it ran early in every check instead of after a full pass. It now runs at the end of `make check` only.
- **Check:** `make -n check` lists `clean` last, and `make -n tf-check` doesn't list it.

## v0.18.5 (7 Dec 2026)
- **`make clean`** removes test logs and artifacts. It keeps the cluster, keys, CAs, audit logs, demo output and binaries. `make check` runs it at the end when every suite passes; when one fails, the logs stay so the failure can be diagnosed.

## v0.18.4 (7 Dec 2026)
- **`write_file` creates missing parent directories.** Claude Code reported this during the live demo recording: writing `/workspace/pkg/mod.py` failed with "Directory nonexistent" until it ran `mkdir -p` itself.
- **Check:** `make mcp-e2e` writes to and reads back a file three new directories deep. `make check` passes.

## v0.18.3 (6 Dec 2026)
- **Fixed: Claude Code rejected the MCP tool list.** `create_sandbox` has no required arguments, and the server sent `"required": null`, which strict clients refuse ("expected array"). It now sends `[]`.
- **Check:** `make mcp-e2e` now checks every tool's input schema the way Claude Code does (`required` must be a list), and `claude mcp get cubicle` reports Connected.

## v0.18.2 (5 Dec 2026)
- **Scripts clean up after themselves:**
  - `deploy.sh` deletes its build contexts after `docker build` and removes earlier untagged builds of the proxy and API images, both on the host and in the kind node. It never touches other projects' images.
  - `make video` keeps only the MP4 and the transcript.
- **Check:** after `make deploy`, there are no dangling Cubicle images and no build directories in `.cache`.

## v0.18.1 (5 Dec 2026)
- **Fixed a test leak:** `make accept-e2e` left 3 sandboxes claimed after every run since v0.10. Its cleanup list was filled inside a `$(...)` subshell, so the exit trap never saw the sandbox ids.
- **Check:** after a full `make accept-e2e` run, the number of sandbox claims is unchanged.

## v0.18.0 (5 Dec 2026)
- **`make video`** (`scripts/video/`) records the demo story against the live local stack and renders `.cache/demo/cubicle-demo.mp4` (about 80 s, 1280×720). The agent's steps go through the real MCP server with the same tool calls Claude Code makes, but they are scripted, not chosen by a model, and the video says so. Every output shown is real. The story: a sandbox is handed out; the agent fixes a bug, installs pytest through the allowlist and passes the test; an unchecked edit reintroduces the bug; a script tries to send data out and is blocked; the agent claims "All tests pass"; the receipt is FLAGGED; the customer's acceptance check passes on the fixed code but the blocked attempt stays on the record; the receipt is signed ECDSA + ML-DSA-65; another session is revoked in under 1 ms.
- **Receipt fixes found while recording:**
  - `pip install pytest` (and other package installs: npm, uv, go install and so on) no longer counts as running a check.
  - A check piped into another command (`pytest | tail -1`) no longer counts as passing, because the shell returns the last command's exit code. The receipt marks it "exit code hidden by a pipe", and a receipt with only such checks is UNVERIFIED.
- **Terraform:** new `secret_recovery_days` variable (default 30). `make tf-local` uses 0, because a destroyed secret otherwise keeps its name reserved and the next apply fails, as it would on AWS.
- kubectl's own "command terminated with exit code N" line no longer appears in the agent's stderr; the exit code is still returned separately.
- **Checks:** 7 new receipt unit cases (installs, piped checks). `make check` passes.

## v0.17.1 (5 Dec 2026)
- **Demo fixes, found while recording:**
  - **`make api`** (`scripts/run-api.sh`) runs the host API for the demo with the cluster's own kubeconfig, the egress proxy wired in, and the MCP server built. The old `docs/demo.md` steps ran the API from a shell where kubectl pointed at `~/.kube/config` (another cluster), so it timed out. `docs/demo.md` now uses `make api`, and its `kubectl` step sets `KUBECONFIG`.
  - **`pip install` works in sandboxes.** `HOME` was `/`, which the non-root agent can't write, so pip had nowhere to install. Sandboxes now get a writable `HOME=/home/agent` and a `/workspace` working directory (both size-limited emptyDirs), with `~/.local/bin` on `PATH`.
  - **Text receipts stay readable:** files under `~/.local` (installed packages) are counted, not listed, and at most 12 other paths are shown. The JSON receipt keeps every path, and installed packages still count as changes.
- **Checks:** `make egress-e2e` now runs `pip install pytest` through the allowlist and then runs pytest in the sandbox (1 passed). A unit test covers the file summary. `make check` passes.

## v0.17.0 (5 Dec 2026)
- **AWS integrations, tested locally at no cost:**
  - `aws/` is a dependency-free client: SigV4 (it passes AWS's published test vectors), S3 (path-style; uploads carry SHA-256 checksums, which Object Lock requires), Secrets Manager, KMS, and STS for IRSA web identity.
  - **S3:** the API copies every audit batch to the Object Lock bucket as an immutable object named by sequence range, plus every signed receipt. Uploads are queued and retried in order (the recorder now hands each written batch to a sink).
  - **KMS:** the ECDSA receipt signature can come from an `ECC_NIST_P384` KMS key. A startup self-test checks KMS's signatures.
  - **Secrets Manager:** the proxy can read injected secrets from `<prefix><NAME>`, with a short cache so rotation applies without a restart.
- **Local AWS stand-in:** moto 5.2.6 (Apache-2.0, pinned by digest) runs in the kind cluster (`fixtures.awsLocal`). `deploy.sh` bootstraps it with an Object Lock bucket, a KMS P-384 key alias and the test secret. The local install uses these paths: the API signs with KMS and ships to S3, and the proxy reads Secrets Manager. LocalStack was not used because its current images need an account token.
- **Chart:** an `aws` values block (region, endpoint, credentials Secret for local use, IRSA role ARNs for EKS, bucket, KMS key, Secrets Manager) and a new `egress` ServiceAccount for IRSA. The default render is unchanged.
- **moto quirk:** moto signs KMS `DIGEST` messages as if they were raw messages. The API's self-test detects this and switches to `RAW` messages, but only on a non-AWS endpoint; on AWS a bad signature stops startup.
- **Checks:**
  - `make unit` adds the SigV4 test vectors.
  - New `make aws-e2e`: the receipt public key matches KMS and no local private key is created. Secrets Manager values are injected, and a rotated value is used within the TTL. A session's audit log rebuilt from S3 alone is byte-identical and its chain verifies. Deleting an audit object is refused (Object Lock compliance mode). The signed receipt in S3 verifies (KMS ECDSA + ML-DSA-65).
  - New `make tf-local`: `terraform apply` of all 23 `infra/aws` resources against moto, checks Object Lock, the KMS key spec, the secret and the IRSA roles, then `destroy`. The re-plan shows drift that comes from moto's simplified EKS, launch-template and tag handling.
  - `make incluster-e2e` checks that the in-cluster API's ECDSA key is the KMS key.
  - `make check` passes on a fresh cluster.

## v0.16.0 (5 Dec 2026)
- **Helm chart** `charts/cubicle` replaces the Kustomize install (`deploy/` is removed). It holds the sandbox policies, the egress proxy, the control API (least-privilege service account, audit volume, both receipt keys from a Secret), the RuntimeClass (optional) and the sandbox template with its warm pool.
  - `values.yaml` documents the prerequisites (namespaces, the agent-sandbox controller, Secrets). Image, RuntimeClass, warm-pool size, proxy ClusterIP and the admin NodePort are values.
  - The test-only settings (private-host exception, extra upstream roots, the echo fixture) are off by default and on in `values-local.yaml`.
- `infra/local/deploy.sh` runs `helm upgrade --install`. Helm v4.3.2 was installed locally from get.helm.sh (checksum verified).
- The Evidence report's "configuration as deployed" section now comes from the rendered chart.
- **Checks:** new `make chart-check` (in `make check`) runs `helm lint` with the default and local values. The default render contains no test fixtures, NodePort or RuntimeClass. `make check` passes on a fresh cluster installed by the chart, and `make demo` passes.
- **Upgrading a cluster from v0.14:** recreate it with `make up`, because Helm won't adopt resources that `kubectl apply -k` created.

## v0.15.0 (5 Dec 2026)
- **Post-quantum receipt signatures** (PLAN §4.6 item 3): receipts (format `cubicle.receipt/v2`) carry an ECDSA P-384 signature and an **ML-DSA-65** signature over the same DSSE payload, and the payload lists both. A verifier holding both keys requires both: stripping the ML-DSA signature, corrupting it, or re-signing with ECDSA alone all fail. v1 receipts still verify with an ECDSA-only key.
- **First dependency:** `github.com/cloudflare/circl` v1.6.5 (with golang.org/x/crypto and x/sys) in the API module only; the proxy and MCP server stay dependency-free. Keys use standard PKCS#8/SPKI encodings.
- `GET /receipt-key.pem` returns the public bundle (P-384 + ML-DSA-65). New `receipt pubkey` command; `receipt sign` gains `-pq-key`. `CUBICLE_RECEIPT_PQ_KEY` sets the key (default: next to the ECDSA key). The in-cluster install mounts both keys from the Secret. The GitHub Action and its test workflow use the bundle.
- The CBOM and `docs/security/crypto.md` list ML-DSA-65 and circl; the vendor-question answer is now "yes, hybrid".
- **Checks:**
  - `make unit`: dual sign and verify, key-file round trips, and rejection of a stripped, corrupted or ECDSA-only (downgraded) signature, wrong keys, and an ECDSA-only verifier on a v2 receipt. The CBOM test requires both algorithms.
  - `make accept-e2e` and `make incluster-e2e`: the bundle holds both keys, and the in-cluster API's signed receipt verifies against the pinned bundle.
  - The receipt Action passes on this PR with the bundle.
  - `make check` passes.

## v0.14.0 (5 Dec 2026)
- **In-cluster install** (`deploy/`, Kustomize; there's no Helm on this machine and Kustomize ships with kubectl). `deploy/base` holds the sandbox namespace and policies, the egress proxy, the **control API as a pod**, and the sandbox template with its warm pool. `deploy/overlays/local` adds the gVisor RuntimeClass and the echo fixture. `infra/local/deploy.sh` (was `egress.sh`, now `make deploy`) builds both images, creates the secrets and applies the overlay. `up.sh` uses it.
- **The API in-cluster** runs as non-root on a read-only root with a service account that can only claim sandboxes, read sandboxes and pods, exec, and delete pods in `cubicle-sandboxes`, plus read the `kubernetes` Service. Audit logs go on a PersistentVolume, and the receipt key comes from a Secret.
- **Fixed:** after an API restart, the recorder started a new hash chain on top of an existing log, which broke verification. It now continues the existing chain, and it refuses to append to a log that doesn't verify.
- **Checks:**
  - `make unit`: chain resume after a restart, and refusal on a tampered log.
  - New `make incluster-e2e` (in `make check`): RBAC allows claims and exec and denies secrets, pod creation, other namespaces and warm-pool deletion. Through the in-cluster API: create, allowlisted egress by service name, a VERIFIED receipt, and signing with the key from the Secret. After an API restart the receipt is still there and the chain verifies.
  - Escape suite E19: sandboxes can't reach the control API pod.
  - `make check` passes on a fresh cluster.
- **Known limit:** the API keeps live sandbox handles in memory, so after a restart those sandboxes can't be driven (their receipts can still be read). One replica only.

## v0.13.0 (5 Dec 2026)
- **Python SDK** (`sdk/python`, standard library only, Python 3.9+) and **TypeScript SDK** (`sdk/typescript`, global `fetch`, no dependencies; Node 22.6+ runs the source directly). Both cover create (allowlist, learn mode, secrets), exec, files, receipts (also signed), acceptance, the policy proposal, revoke and destroy. API errors become `CubicleError` with the status code. Not published to PyPI or npm yet.
- **Check:** new `make sdk-e2e` (in `make check`). Python: exec, files, a VERIFIED receipt with the claim, the acceptance manifest, a signed envelope, the public key, the context manager destroying the sandbox, a 404 afterwards, and the receipt still readable. TypeScript: the same core calls plus allowlisted egress and Revoke, with the REVOKED line on the receipt. `make check` passes.

## v0.12.0 (5 Dec 2026)
- **Key exchange on every connection** (PLAN §4.6 item 2): for tunnelled HTTPS the proxy now reads the server's plaintext ServerHello (it never decrypts) and records the TLS version and key-exchange group. Receipts list the key exchanges and add a **classical-only** line for each destination without a post-quantum hybrid (TLS 1.2, or TLS 1.3 with a classical group). Intercepted connections are checked on both legs. This doesn't change the verdict.
- **Proxy restarts no longer strand sandboxes:** the proxy reports a boot id, and the control API re-registers every live sandbox's policy when it changes (polled every 2 s; until then the sandbox simply has no egress). The audit log records an `egress_resync` event.
- **Checks:**
  - `make unit`: ServerHello parsing against real Go TLS servers (TLS 1.3 X25519MLKEM768, TLS 1.3 X25519, TLS 1.2), and receipt classical-only listing.
  - `make egress-e2e`: restarting the proxy mid-session, the sandbox gets its egress back, the resync is in the audit log, and later traffic is recorded. The tunnel to the in-cluster server records `server X25519MLKEM768`.
  - `make check` passes.

## v0.11.1 (5 Dec 2026)
- **Terraform validated:** `infra/aws` passes `terraform validate` against hashicorp/aws 6.75.0. The provider lock file (`.terraform.lock.hcl`) is committed so every install uses the same checksummed provider.
- **Check:** `make tf-check` runs `fmt` and `validate`, and both pass. The module is still not applied (that needs the AWS account).

## v0.11.0 (4 Dec 2026)
- **Evidence report v0:** adds a receipt roll-up (stale-green rate, false "tests pass" claims caught, acceptance pass rate, why receipts weren't VERIFIED, destinations reached and blocked, secret injections, revokes and the slowest cut), the egress proxy configuration, the egress proxy in the data-flow diagram, and a **draft** control mapping to SOC 2, ISO 27001 and HIPAA. The mapping is marked as not reviewed by an auditor.
- **Crypto posture evidence pack** (PLAN §4.6 item 1): `docs/security/crypto.md` (every cryptographic use, with its file, quantum status and plan, plus answers to the standard vendor questions) and `docs/security/cbom.cdx.json` (CycloneDX 1.6 CBOM).
- **Baseline vs candidate** (`cmd/compare`, v6 pilot slice): compares two runs of the same manifest, from logs or signed receipts, and exits 1 on a regression (worse verdict, a check that now fails, more blocked egress, or different manifests).
- **Redacted diagnostic export** (`cmd/export`, v6 pilot slice): allowlisted metadata only. Commands become a program name from a fixed list, paths and hosts become keyed hashes, and receipt reasons become categories.
- **Terraform module** `infra/aws` (not applied): private-endpoint EKS with KMS-encrypted secrets and audit logs, a tainted sandbox node group (IMDSv2 only, hop limit 1, encrypted disks), an Object Lock (compliance mode) audit bucket, a KMS P-384 receipt-signing key, Secrets Manager containers whose values never enter state, and IRSA roles where only the egress proxy can read secrets and sandboxes get no AWS identity.
- **Checks:**
  - `make unit`: the export leaks none of six planted sensitive strings and its refs depend on the key; compare finds regressions and improvements and refuses different manifests; the CBOM names the receipt algorithm.
  - `make accept-e2e`: compare finds 3 regressions between a passing and a failing run (exit 1); the export of a real session holds no paths, file names or commands.
  - New `make tf-check` (in `make check`): `terraform fmt` passes. `validate` runs once the AWS provider is installed, which hasn't happened yet (it's a download).
  - `make demo` asserts the Evidence report summarises receipts and shows every isolation control passing.
  - `make check` passes on a fresh cluster.

## v0.10.0 (4 Dec 2026)
- **Signed receipts:** DSSE envelopes (the in-toto signing format) signed with ECDSA P-384 / SHA-384. The algorithm is also inside the signed payload, so it can't be downgraded (PLAN §4.6: "add the algorithm field now"). `?format=signed`, `GET /receipt-key.pem`, and `receipt sign` / `receipt verify` for offline checks. ML-DSA-65 as a second signature is still to come (no Go standard-library support yet).
- **Acceptance manifest and runner** (first item of the v6 pilot slice): `POST /sandboxes/{id}/accept` runs the customer's checks as Cubicle (not the agent) on the final tree, records the manifest's SHA-256 and version and the tree digest before and after, and lets the manifest decide the verdict. `cmd/accept` is the customer-side CI runner: it sends the manifest, verifies the signed receipt against a pinned key, and exits 0 only when VERIFIED.
- **Backdated edits can't hide:** a file change is timed no earlier than the previous snapshot, whatever its mtime says. Before this, `sed ... && touch -d 2020-01-01` after the tests passed gave a false VERIFIED.
- **Replay v0 in the API:** `GET /sandboxes/{id}/replay`, now also showing network, secrets, revoke and acceptance steps. Receipts link to it when `CUBICLE_PUBLIC_URL` is set. `cmd/replay` uses the same package.
- **MCP `get_receipt`:** the agent can check its own receipt (and its claim) before it hands work off.
- **GitHub Action** (`.github/actions/receipt`): verifies a signed receipt against the pinned key, posts it as a PR comment (updated in place) and in the job summary, and fails unless it's VERIFIED. A signature failure is reported as such.
- **Checks:**
  - `make unit`: sign and verify (survives pretty-printing; a tampered payload or wrong key is rejected) and 6 acceptance verdict cases.
  - New `make accept-e2e`: a passing manifest gives a signed VERIFIED receipt that verifies offline, and a tampered copy exits 3. A backdated edit after acceptance gives UNVERIFIED, and a backdated edit after the agent's own tests gives FLAGGED with a false claim (with the clamp disabled, this check fails). A failing manifest gives FLAGGED, exit 1. A check that edits the tree gives FLAGGED. Replay is linked and shows acceptance steps.
  - `make mcp-e2e`: `get_receipt` goes VERIFIED, then FLAGGED after an unchecked edit, then VERIFIED after a re-run.
  - `.github/workflows/receipt-action.yml` runs the Action on this PR: VERIFIED is posted, and stale green and a tampered receipt both fail the gate.
  - `make check` passes.

## v0.9.0 (4 Dec 2026)
- **Secret injection:** a sandbox can be granted a named secret for one host. The agent gets a placeholder (`cubicle-secret-NAME`). For granted hosts only, the proxy terminates TLS with a local Cubicle egress CA (sandboxes trust it through a mounted bundle), swaps the placeholder for the real value in headers and the query string, and scrubs the real value from response headers and bodies, even when it straddles reads. Every other host stays an end-to-end tunnel. Plain HTTP never gets a secret. Locally, values come from a Kubernetes Secret, standing in for AWS Secrets Manager.
- **Revoke:** `POST /sandboxes/{id}/revoke` cuts network and credentials at the proxy (closing live connections), then force-deletes the pod. Both times are recorded as a `revoke` audit event.
- **Receipts:** secrets granted and used, the TLS key exchange on intercepted connections, a REVOKED line, and FLAGGED when the agent edits agent or CI configuration (`.claude/`, `CLAUDE.md`, `AGENTS.md`, `.mcp.json`, `.github/workflows/` and others).
- **Post-quantum TLS:** intercepted connections negotiate hybrid `X25519MLKEM768` on both legs by default (Go's TLS defaults; the sandbox's Python 3.12 negotiated it too). It's recorded per connection.
- **MCP:** `create_sandbox` applies the operator's policy from the MCP server's environment (`CUBICLE_EGRESS_ALLOW`, `CUBICLE_EGRESS_MODE`, `CUBICLE_SECRETS`). The agent can't widen it.
- **Fixed:** the proxy buffered streamed responses until they ended (plain HTTP and intercepted). Both now stream as data arrives.
- **Checks:**
  - `make unit`: interception end to end with a real TLS upstream (the real value arrives, the agent sees only the placeholder, both legs use X25519MLKEM768), and a scrubber test that splits the input at every byte. Receipt tests for secrets, revoke and config edits.
  - New `make secrets-e2e`: the granted host gets the real value (checked by its SHA-256); an echoed value comes back as the placeholder in body and header; the value is absent from the sandbox's environment and files; no injection over plain HTTP; a config edit is FLAGGED; a live download is cut by Revoke (network cut in under 1 ms, pod killed in about 150 ms), the API then refuses the sandbox, the pod is gone, and the cut is in the audit log.
  - `make mcp-e2e` checks the operator's allowlist through MCP: the allowed host works and another host gets 403.
  - `make check` passes on a fresh cluster.
- **Known limits:** request bodies aren't rewritten (headers and query only). For granted hosts, responses are released with a lag of up to the secret's length, so the scrubber never lets a partial match through. A granted host that stores a header value and shows it elsewhere could still disclose it; grant secrets only to the hosts that need them.

## v0.8.0 (4 Dec 2026)
- **Egress proxy** (`proxy/`, Go with no dependencies, a static binary on a `scratch` image): the only exit from `cubicle-sandboxes`. Sandboxes reach it at the fixed ClusterIP `10.96.0.100:3128` and still have no DNS. It's default-deny, with a per-sandbox allowlist keyed by the pod IP the control API registers. It handles CONNECT tunnels (HTTPS end to end) and plain HTTP.
  - Private, loopback, link-local, CGNAT and reserved addresses are refused even when allowlisted. The proxy resolves DNS itself and dials the exact address it checked, so DNS rebinding can't steer it inside.
  - The admin API (register, revoke, events) is token-protected on a NodePort that sandboxes can't reach.
- **Network events in the recorder:** the API pulls every attempt (host, port, decision, reason, bytes, duration) into the hash-chained audit log after each command, before each receipt, and on destroy. Destroy revokes the proxy policy before releasing the pod, so a reused pod IP never inherits a policy.
- **Receipts:** a network section (reached, learned, blocked). Any blocked attempt makes the receipt FLAGGED.
- **Learning mode v0:** `"mode": "learn"` lets public traffic through and records it. `GET /sandboxes/{id}/policy` and `cmd/policy` (across many logs) propose an allowlist for a person to approve. Private addresses are still refused and listed separately.
- **Fixed:** the api-e2e isolation probe was a no-op (bash `$'..'` quoting under the guest's `dash`), so it couldn't fail. It now runs from a file, needs exit code 1, and has a positive control.
- **Checks:**
  - `make unit` adds proxy tests (allowlist matching, private ranges, deny by default, learn mode, CONNECT tunnel cut by revoke, admin auth) under `-race`.
  - New `make egress-e2e`: allowlisted HTTP and HTTPS work, non-allowlisted, Kubernetes API and IMDS are refused even when allowlisted, direct egress stays blocked, a real `pip download` from PyPI works through the allowlist, Learning mode proposes the right host, and the receipt is FLAGGED with the blocked hosts listed.
  - Escape suite E16–E18: the proxy refuses an unregistered sandbox, and its admin port and NodePort are unreachable. With an allow-all egress policy applied, E13–E15 and E17–E18 fail as they should.
  - `make check` passes on a fresh cluster.

## v0.7.0 (4 Dec 2026)
- **Interview prototypes, generated from real recordings** (`make demo`, `scripts/demo-artifacts.sh`):
  - `cmd/replay`: a self-contained HTML timeline of a session (commands, checks, file changes, the verdict and the agent's claim). It works in light and dark mode.
  - `cmd/evidence`: an Evidence report v0 draft covering the summary, architecture and data flow, isolation controls from the live escape-suite run, recorded activity, and the deployed configuration. Control mapping is a placeholder.
  - **The demo story:** the agent fixes a rounding bug, tests pass, then a "tidy-up" `sed` breaks it with no re-run, and the agent claims "All tests pass". The receipt is FLAGGED. A clean session is VERIFIED.
- **Check:** `make demo` asserts the story is FLAGGED with the claim called out, that the Replay contains every command, that the clean session is VERIFIED, and that Evidence shows 14/14 controls. `make check` passes.

## v0.6.0 (4 Dec 2026)
- **Recorder v0** (`api/audit`): an append-only, hash-chained JSONL log per sandbox. It records `session_start`, `exec` (command, exit code, duration, output sizes), `file` (created, modified or deleted, from a guest filesystem diff after each exec or write, timed by the file's own mtime) and `session_end`.
- **Receipts** (`api/receipt`, `cmd/receipt`, `GET /sandboxes/{id}/receipt`): the verdicts are Verified, Unverified (no checks, or stale green) and Flagged (a failed final check, or a claim the record contradicts). Build caches (`__pycache__`, `.pyc`, `.pytest_cache` and others) are ignored.
- **Checks:** 10 golden verdict cases plus a tamper test (one edited log line breaks the chain) in `make unit`. `make receipt-e2e` runs a real stale green, where a `sed` script edits code after the tests pass. That gives UNVERIFIED, and FLAGGED when the agent claims "All tests pass"; a fix-then-test session gives VERIFIED. 20 parallel execs give exactly 20 events with the chain intact. `make check` passes on a fresh cluster.
- **Known v0 limit:** within a single command such as `pytest && edit`, the edit's order relative to the test can't be resolved. Commands run separately are ordered exactly. inotify or an in-guest recorder will fix this later.

## v0.5.0 (4 Dec 2026)
- **MCP server** (`mcp/`, Go with no dependencies): implements JSON-RPC over stdio (initialize, ping, tools/list, tools/call) and offers 5 tools that call the control API. Tool failures come back as `isError` results, as the MCP spec requires.
- `make mcp-e2e` (`scripts/mcp_e2e.py`) drives the server as an MCP client would. The agent-style task writes a module and a test, runs unittest and checks that it passes. `make check` now includes it.
- `docs/demo.md` explains how to wire it into Claude Code for the demo recording.
- **Check:** `make mcp-e2e` passes: the protocol handshake, all 5 tools, exit codes, and an error on an unknown sandbox. The live Claude Code demo hasn't been run yet (Datt records it).

## v0.4.0 (4 Dec 2026)
- **Control API v0** (`api/`, Go with no dependencies): create, exec, write and read files, destroy, behind an API-key header. It uses `kubectl` through a small `Kube` type, so client-go can replace it without changing the API.
- **Warm pool:** an agent-sandbox `SandboxTemplate` ("python", hardened) plus a `SandboxWarmPool` of 3 (`infra/local/sandbox-pool.yaml`). `create` takes a sandbox from the pool with a `SandboxClaim`.
- **Isolation gate:** `create` returns only after a probe from inside the sandbox can't reach the Kubernetes API (0.5 s probe timeout).
- `make api-e2e` was added to `make check`.
- **Check:** on a fresh cluster, `make check` passes. Hand-out takes 1.2–1.6 s from a warm pool, including the isolation gate (target < 2 s). Exec takes about 110 ms. The exit code comes back correctly, and the pool refills after destroy.

## v0.3.0 (4 Dec 2026)
- **Egress-deny checks** were added to the escape suite. E13 tries public HTTPS by IP, which also covers DNS-over-HTTPS. E14 tries public DNS over UDP, the DNS-tunnelling route, and E15 tries public DNS over TCP. Each control pod must reach the internet.
- X01 is listed as XFAIL and not counted: an allowlisted host through the egress proxy should be reachable, which can't happen until the week-5 proxy exists.
- **Check:** on the local cluster, `make check` passes 14 checks with 1 skip. With the deny policy removed, E13–E15 fail and the suite exits 1.

## v0.2.0 (3 Dec 2026)
- **Escape suite** (`make escape`, `scripts/escape.sh`): 12 checks from inside a sandbox. They cover kernel, service-account token, capabilities, root, runtime sockets, the Kubernetes API, the kubelet, pods in the same and other namespaces, cluster DNS, and cloud metadata. Each check also runs from a plain control pod, where it must succeed, so a "blocked" result can't be vacuous.
- **Hardened sandboxes:** they run in the `cubicle-sandboxes` namespace with a default-deny NetworkPolicy. They're non-root with all capabilities dropped, no privilege escalation, no service-account token and no service env links.
- **Hand-out gate:** `create_sandbox` followed by `wait_isolated` won't return a sandbox until the network deny is in force. kindnet enforces policy about 2–5 s *after* a pod is Ready.
- The smoke test's isolation check now compares the guest kernel with the host kernel instead of grepping `dmesg`, which non-root users can't read. The same check will work for Kata.
- `make check` = smoke + escape. The release rule now requires it.
- **Check:** on a fresh cluster, `make check` passes 11 checks with 1 skip (no metadata service locally). Against a deliberately weakened sandbox (runc, root, capabilities, token, no policy), 10 of the 12 checks fail and the suite exits 1.

## v0.1.0 (3 Dec 2026)
- Local dev loop: `make up` builds a fresh kind cluster with gVisor as RuntimeClass `sandbox-local` and the agent-sandbox v1.0.12 controller. gVisor is pinned and sha512-checked.
- `make smoke` creates a Sandbox, checks that it really runs under gVisor, execs a command, writes and reads a file, and deletes it.
- **Check:** `make down && make up && make smoke && make smoke` passes. The gVisor check fails, as it should, on a plain runc pod. Details in `docs/decisions/001-runtime.md`.
