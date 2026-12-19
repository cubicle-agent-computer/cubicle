# Pilot guide: independent review on one real repository

A pilot checks one thing: **does a signed proof for the exact commit change a review decision that ordinary CI would have let through?** It runs in **advisory** mode, next to your normal CI. It never blocks a merge and never merges anything.

Start with the [verify quickstart](quickstart-verify.md). If the quickstart doesn't take you from prerequisites to a verified example in about 15 minutes, report that first: it's the most useful finding.

## Agree before you start

| Decision | Who | Example |
|---|---|---|
| Repository | Maintainer | One repository you control, with a same-repository pull request |
| Reviewer | Maintainer | One person who owns the policy and runs the review instance |
| Policy | Reviewer | Checks your team already trusts, pinned by sha256. Each check runs within 90 s, with no network |
| Task | Maintainer | One small, eligible change, ideally written by an agent |
| Allowed commands | Reviewer | Only the commands in the policy run, in a fresh sandbox with no network |
| Who keeps the proof | Reviewer | The proof goes in a separate evidence commit, never on the pull request's branch |
| When test material is removed | Both | The lab keys, proofs and audit log are deleted on a set date |
| Second run | Both | A date for a second, similar change, to see whether the team reuses it |

**Limits that apply today:** Docker backend only, one review at a time, 90 s per check and 10 min in all. Without gVisor, the review sandbox shares the host kernel, so review only code from your own team.

## Run it

1. The reviewer starts `cubicle review-server` on a trusted machine, pins its public bundle and the policy in the repository ([examples/review/README.md](../examples/review/README.md#reviewing-a-pull-request-on-github)), and runs `cubicle attest` for the pull request's head.
2. Someone with write access checks the proof: locally with `cubicle verify -strict` or `cubicle report`, or with the manual workflow [examples/review/review.yml](../examples/review/review.yml) from the default branch.
3. Push one more commit to the pull request. Confirm that the old proof now reads `MISMATCH HEAD_MISMATCH`, and request a new review.

## What to record

Keep names, source code and private records out of anything that leaves the team.

- Minutes from prerequisites ready to the first verified example. The target is 15.
- Seconds for the reviewer to name the tested SHA and the failing check from the report. The target is under 60.
- How many times the participant needed help, and with what.
- In the participant's own words: what "verified" means.
- **Which existing CI check already covers the same ground,** and what the proof showed that CI didn't: the exact head, the reviewer-owned checks, the stale result. Write "no change" if the proof didn't change the decision.
- Whether the team could run it again without the author.

Spec J's bar for a release: zero false passes across the fixture cases, and at least one case where the evidence changed a decision. If teams never need that information, revisit the product before building more.

## Stop or roll back

Stop the review server and disable the manual workflow. Keep the proofs, the pinned keys and the records as they are. Mark any pending reviews as needing a new run. A green proof for an older commit is never approval for the current head.
