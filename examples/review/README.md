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
