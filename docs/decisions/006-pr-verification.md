# 006: Verify a pull request, not a sample

14 Dec 2026 · Proposed

## Problem
The receipt workflow signs `testdata/receipts/verified.jsonl` with a throwaway key, verifies it and posts it on every pull request as a green "VERIFIED" comment. On PR 36 that comment shows sandbox `sbx-9cb83cea`, which is the fixture, not a run of the PR's code. A reviewer can read it as evidence about the PR. It is not: it proves only that the Action can verify a sample.

## What the verifier checks today
`receipt verify -pub P` checks the envelope signatures against the given public key bundle and prints the verdict recomputed from the signed record. It has no independent input for:
- **which revision** was tested: a receipt carries a work-dir digest (`Acceptance.Tree`) but no repository, pull request or commit;
- **which policy** was approved: `Acceptance.Manifest` is reported, never compared with an expected digest;
- **which request** it answers: there is no review ID, so an old receipt for the same code can be replayed;
- **whose key** signed it: the key comes from whoever runs the command (in CI, a key generated in the same job).

So a valid signature means "this record was not altered", not "the approved checks passed on the commit under review".

## Decision
1. Label sample runs as self-tests and stop posting them as green comments (P1, this change).
2. Make release comparison refuse incomplete evidence: a missing, added or duplicate check, a changed manifest, or (with `-require-acceptance`) a missing manifest (P1).
3. Add a review subject (repository ID, PR, head commit, Git tree, content digest, review ID) to the acceptance record, and a strict decision that compares it with values the reviewer obtains independently (P2, P3; contract in the 30-day plan, appendix A and K).

## Expectations for strict review
These fail by construction today, because no strict decision exists yet. They become tests with the decision function in P3.
- A validly signed receipt for **another revision** must fail strict review.
- A validly signed receipt **with no approved acceptance manifest** must fail strict review.

## Demo outcomes to reach
From the local Python and Git example (`Cubicle-Demo-Fixture.py`, run on 14 Dec 2026; matches all expected outcomes):

| Revision | Visible test | Empty case | Expected review |
|---|---|---|---|
| A · original | pass | fail | hold |
| B · corrected | pass | pass | pass, with a fresh proof for B |
| C · README only | pass | pass | reject B's proof for C |
| D · empty commit | pass | pass | reject C's proof for D (same tree, new commit) |

## Out of scope
Signature verification alone stays as it is for existing callers of the Action. Automatic status enforcement, merge queues and hosted storage are separate proposals (see 007).
