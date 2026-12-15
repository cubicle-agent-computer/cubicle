# Reference review policy

`policy.json` is the reviewer-owned policy for the first review fixture (plan Spec I). The
reviewer pins its exact bytes: the review instance refuses any other manifest
(`CUBICLE_REVIEW_MANIFEST_SHA256`), and `receipt verify -strict` refuses a proof made with
any other.

The task: `next_token(page)` returns the last element of a page, or `None` for an empty page.

- **visible** is the project's own test (`test_pages.py`), which only covers a non-empty page.
- **empty** is the reviewer's assertion. It calls the function on an empty page, so a test
  run that discovers zero tests cannot pass it.

Both run with `python3 -B`, so no bytecode lands in the measured tree: a check that writes
to the tree it checks makes the review fail with `TREE_CHANGED`.

| Revision | Change | visible | empty | Decision |
|---|---|---|---|---|
| A | `return page[-1]` | pass | fail | `FAIL CHECK_FAILED` (proof saved: it is evidence) |
| B | `return page[-1] if page else None` | pass | pass | `PASS MATCHED` |
| C | README only | pass | pass | B's proof for C: `MISMATCH HEAD_MISMATCH` |
| D | empty commit (same tree as C) | pass | pass | C's proof for D: `MISMATCH HEAD_MISMATCH` |

`scripts/review-e2e.sh` (`make review-e2e`) builds these four commits in a disposable
repository and checks every row, plus a stale review ID, a changed policy and a tampered
proof. This fixture is a demonstration, not a general correctness test: a pilot uses the
team's own trusted, independently maintained checks.

## Reviewing a pull request on GitHub

`review.yml` is a manual, **advisory** workflow (plan Spec E). Copy it to `.github/workflows/`
on the protected default branch, with this policy at `.cubicle/policy.json` and the review
instance's public bundle at `.cubicle/review-key.pem`, and replace `CUBICLE_SHA` with the full
commit ID of the Cubicle release you reviewed.

1. The reviewer runs `cubicle attest` for the pull request's head on a trusted machine and
   publishes the proof as `proofs/<review_id>.json` in a separate evidence commit, never on the
   pull request's branch.
2. Someone with write access dispatches the workflow from the default branch with the PR number,
   review ID and evidence commit. It resolves the pull request through the API (open, into the
   default branch, same repository), fetches its head as Git data and checks the SHA, reads the
   proof as data, verifies it with the policy and keys from the default branch, and reads the
   head again before writing the summary.

What the summary says, and what to do:

| Decision · reason | Means | Next |
|---|---|---|
| `PASS MATCHED` | The approved checks passed on exactly this head | Review the diff as usual |
| `FAIL CHECK_FAILED` | An approved check failed; its name is shown, its command and output are not | Fix, push, request a new review |
| `MISMATCH HEAD_MISMATCH` | The proof is for another commit (short and full IDs shown) | Request a review of the current head |
| `SUPERSEDED HEAD_MOVED` | The pull request moved while it was being verified | Request a review of the new head |
| `ERROR NO_EVIDENCE` | No proof for this review ID in the evidence commit | Ask the reviewer to publish it (the command is shown) |
| `ERROR NO_ACCESS` | The evidence commit or the pull request could not be read | Check the workflow's permissions and inputs |
| `INVALID SIGNATURE_INVALID` | Not signed by the pinned keys, or changed after signing; contents hidden | Do not use it |
| `ERROR VERIFIER_FAILED` | The verifier gave no usable result | Rerun; read the job log |

Only `PASS` is green. `make review-e2e` runs these steps offline against a GitHub-like origin
and a pull request fixture. A fixture does not replace a live trial on GitHub.
