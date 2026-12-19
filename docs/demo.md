# Demo: Claude Code on a Cubicle sandbox (rough cut for the video)

1. Start the cluster (once), then the API. Keep this terminal open:
   ```bash
   make up      # skip if the cluster is already running
   make api     # builds the API and MCP server, wires them to the cluster, serves on 127.0.0.1:8787
   ```
   `make api` sets `KUBECONFIG` to the cluster's own `.cache/kubeconfig`. Don't run the API from a shell without it: kubectl then uses `~/.kube/config` and points at another cluster.
2. In another terminal, from the repo root, add the MCP server to Claude Code:
   ```bash
   claude mcp add cubicle --env CUBICLE_API_KEY=demo-key \
     --env CUBICLE_EGRESS_ALLOW=pypi.org,files.pythonhosted.org -- "$PWD/.cache/cubicle-mcp"
   ```
3. Ask Claude Code:
   > Create a Cubicle sandbox. Write a small Python package with a bug and a failing unittest, pip install pytest, run the tests, fix the bug, run them again, then call get_receipt with your summary as the claim and act on it. Destroy the sandbox at the end.
4. Screen-record it. While the agent is working, show the sandbox pod beside it:
   ```bash
   KUBECONFIG=.cache/kubeconfig kubectl -n cubicle-sandboxes get pods -w
   ```

5. Show the receipt and the Replay page (`/sandboxes/{id}/replay`, linked from the receipt; it needs the API key header, so open it with `curl -H "X-API-Key: demo-key" ... > replay.html`).

The sandbox reaches only the hosts in `CUBICLE_EGRESS_ALLOW`. Anything else is refused, recorded, and makes the receipt FLAGGED, which is worth showing on camera: ask the agent to fetch `https://example.com` too.

## Independent review

Prove that the approved checks passed on exactly the commit under review, then check that proof anywhere. Everything below uses the installed `cubicle` command (`install.sh`); exit codes are `0` pass, `1` failed checks, `2` unusable inputs, `3` invalid signatures, `4` missing or mismatched evidence.

**Who holds what.**

| | Where | Shared? |
|---|---|---|
| Signing keys | Only the review instance (`cubicle review-server`), in `~/.cubicle/review` | Never |
| Public bundle | `GET /receipt-key.pem`, pinned once in the consumer's repository | Yes |
| Approved policy | Reviewer-owned, pinned by sha256 on the server and in the consumer's repository | Yes |
| Git objects | The reviewer's own store: `attest` reads the commit from it, `verify -strict` recomputes it | Your choice |
| Evidence | The review instance runs the checks in a fresh sandbox with no network; the proof is the signed result | Yes: the proof holds no commands' output |
| Audit log | The review instance's `~/.cubicle/review/audit` | No: it has the full commands and output |

The **author's log** (an agent's own session receipt) says what the agent did in its sandbox. The **reviewer's proof** says what the approved checks did on a fresh copy of one commit. Only the second is a review decision.

**Operator lab** (disposable keys and IDs; never reuse them for real reviews). From a checkout with Docker:

```bash
set -eu; umask 077
LAB=$(mktemp -d)
docker pull -q python:3.12-slim >/dev/null
export CUBICLE_HOME=$LAB/home CUBICLE_API_KEY=rk-$(openssl rand -hex 16) CUBICLE_REVIEW_TOKEN=rt-$(openssl rand -hex 24)
export CUBICLE_REVIEW_MANIFEST_SHA256=$(sha256sum examples/review/policy.json | cut -d' ' -f1)
export CUBICLE_DOCKER_IMAGE=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}')
cubicle review-server > "$LAB/server.log" 2>&1 &
until curl -sf http://127.0.0.1:8795/healthz >/dev/null; do sleep 0.2; done      # ready
curl -sf http://127.0.0.1:8795/receipt-key.pem > "$LAB/pinned.pem"              # pin once
```

Make or fetch a bare store holding the commit (`make review-e2e` builds the four reference commits, see [examples/review](../examples/review/README.md)), then:

```bash
REVIEW_ID=$(openssl rand -hex 16)
cubicle attest -git "$STORE" -head "$HEAD_SHA" -repo-id "$REPO_ID" -pr "$PR" -review-id "$REVIEW_ID" \
  -manifest examples/review/policy.json -pub "$LAB/pinned.pem" -o "$LAB/$REVIEW_ID.json"
```

**Offline verification** on another machine, with only the pinned bundle, the policy and its own Git store:

```bash
cubicle verify -strict -git "$STORE" -head "$HEAD_SHA" -repo-id "$REPO_ID" -pr "$PR" -review-id "$REVIEW_ID" \
  -manifest examples/review/policy.json -pub "$LAB/pinned.pem" -format json "$LAB/$REVIEW_ID.json"
# {"decision":"PASS","reason":"MATCHED","reviewed_head":"…","review_id":"…","checked_at":"…"}   exit 0
```

**A stale result.** Push one more commit, even an empty one, and verify the same proof for the new head: `MISMATCH HEAD_MISMATCH`, exit 4. The proof still describes its own commit; the new head needs a new review.

```bash
if cubicle verify -strict ... -head "$NEW_HEAD" ... "$LAB/$REVIEW_ID.json"; then echo "unexpected pass"; else echo "exit $?"; fi   # exit 4
```

Stop the server (`kill %1`), check that no `rev-` container is left (`docker ps -a --filter name=rev-`) and delete `$LAB` once you no longer need the evidence.

**On GitHub.** [examples/review/review.yml](../examples/review/review.yml) is a manual workflow: publish the proof as `proofs/<review_id>.json` in a separate evidence commit (never on the pull request's branch), then dispatch it from the default branch with the PR number, review ID and evidence commit. It is **advisory**: a manual run reports on the default branch, so its status does not protect the pull request's head. Same-repository pull requests only.

**Limits.** Docker backend only, one review at a time, 90 s per check and 10 min in all, sandbox with no network. Without gVisor the review sandbox shares the host kernel: run only operator-controlled code until gVisor or microVM isolation is in place.

## Review report

`cubicle report` takes the same inputs as `cubicle verify -strict` plus `-out`, makes the same decision and exits with the same code. It writes one offline HTML page (or `-format json`, schema `cubicle.review-report/v1`) for the reviewer:

- **Result first.** The decision, its reason and the next step come first. Below them are the signature, the revision and the checks, each in its own words.
- **Revision.** The requested, proof's and current heads, the review ID and the policy fingerprint. Long IDs are shortened and expand on demand.
- **Checks.** Each approved check, its result and who ran it. Durations show as unavailable, because check results don't record them.
- **Optional parts.**
  - `-baseline EARLIER_PROOF` compares the proof with an earlier one for the same pull request and policy. It says "Fixed" only when the decision is PASS and every approved check ran on both.
  - `-current-head SHA` marks the result SUPERSEDED if the pull request has moved.
  - `-replay AUDIT_LOG` links a replay of the review instance's log, but only if the log's hash chain is intact and it is for the proof's sandbox. The replay is labelled as a separate local log.
- **What a proof can't show.** A proof whose signatures don't verify contributes nothing to the page.

The page has no scripts and makes no network requests. It is created `0600`, and an existing file is kept unless you pass `-replace`.

```bash
cubicle report -git "$STORE" -head "$HEAD" -repo-id "$REPO_ID" -pr "$PR" -review-id "$REVIEW_ID" \
  -manifest "$POLICY" -pub "$PINNED" -baseline earlier.json -out review.html proof.json
```

**Public example.** `cubicle report -public-demo -out demo.html` writes the synthetic example page. It reads only the examples built into the binary, so there's no way to point it at a real proof. It also shows no names, commits or commands, only decisions, approved wording and counts.

## The 90-second demo

`scripts/review-demo.sh NEW_DIR` runs the whole story on Docker in about 10 seconds. The author is scripted.

1. **Revision A.** The author's visible test passes, but the reviewer's empty-page check fails: FAIL.
2. **Revision B.** The fix passes. Its report shows `empty` recovered since A.
3. **Revision C.** The head moves to a README-only commit. B's proof is stale for C (MISMATCH HEAD_MISMATCH), but it still verifies for B, with no sandbox running.
4. **Public page.** `site/` gets the synthetic report and a landing page ([docs/site/index.html](site/index.html)), and the script fails if anything from the run reaches it.

`make review-demo` runs the demo twice from fresh directories, and both transcripts must equal [review-demo.txt](review-demo.txt). The commit dates are fixed, so only keys, review IDs and signatures differ between runs. Publishing `site/` is a separate decision.

## Mutation proof

"Tests pass" doesn't tell you whether the tests test the change. `cubicle mutate` plants one small bug at a time in exactly the Python lines a change added or modified: a flipped comparison, an off-by-one constant, a negated condition, a dropped guard, `return None`. It runs the approved checks on a fresh copy of the commit for each one, in a sandbox with no network, a read-only root and an unprivileged user. Then it signs the result with the review keys. Every bug the checks miss is shown as the exact line they would accept, which tells you the test to write. If one of those lines is the code from **before** the change, the checks pass with the change undone: they don't test it at all.

The reference fix from [examples/review](../examples/review/README.md) (A: `return page[-1]`, B: `return page[-1] if page else None`), with only the agent's own test:

```text
$ cubicle mutate run -git "$STORE" -base "$A" -head "$B" -repo-id 123456 -pr 7 -manifest agent.json \
    -image "$IMAGE" -key review-key.pem -pq-key review-key-mldsa.pem -o proof.json
The approved checks caught 3 of 5 bugs planted in the 1 Python line(s) this change touched (60%).
!! Every approved check passes with this change undone at pages.py:2: the checks do not test it.

  SURVIVED  pages.py:2     return page[-1]
            now            return page[-1] if page else None
            this is the line before the change: the checks pass with or without it

  SURVIVED  pages.py:2     return page[+1] if page else None
            now            return page[-1] if page else None
            no approved check notices this bug (swap -): a test that would is missing
  caught    pages.py:2     return None   (return None, by visible)
  ...
```

With the reviewer's policy (`examples/review/policy.json`, which adds the empty-page check), it's 4 of 5. The one survivor, `page[+1]`, still names a missing test: a page with three or more items.

Check a proof offline with the pinned bundle, the policy and your own Git store (exit `0` valid, `3` invalid signature, `4` another head, base, review or policy):

```bash
cubicle mutate verify -git "$STORE" -base "$A" -head "$B" -repo-id 123456 -pr 7 -review-id "$REVIEW_ID" \
  -manifest agent.json -pub pinned.pem proof.json
```

`-min-score 0.8` makes `run` exit 1 below that share; the proof is still written. Limits: Python files only; at most 64 mutants (`-max`); 60 s per check and mutant; the pilot's file limits. A surviving mutant can be equivalent to the original, so read it before writing the test. The proof contains the changed lines and their mutants, but no command output. `make mutate-e2e` runs all of this on real commits.
