# 006: Verify a pull request, not a sample

14 Dec 2026 · Proposed · subject added 15 Dec 2026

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

## Review subject (P2)
`api/binding` holds the subject. It imports neither `audit` nor `receipt`, and both carry it as an optional `Subject` pointer on the acceptance event and on `Acceptance`, omitted when nil.

```json
{"format":"cubicle.pr/v1","repo_id":"12345678","pr":42,
 "head":"1111111111111111111111111111111111111111","git_tree":"2222222222222222222222222222222222222222",
 "files_sha256":"f20beaa7a501e2db9742472ba9b3bbb4c95913a6046239bc6730120df15488d1",
 "review_id":"1234567890abcdef1234567890abcdef"}
```

- **Fields.** `repo_id` is the immutable base repository ID as a decimal string. `pr` is positive. `head` and `git_tree` are full lowercase SHA-1 Git IDs; abbreviated, uppercase, all-zero and SHA-256 IDs are refused for this pilot. `files_sha256` is the `cubicle-files-v1` digest. `review_id` is 128 random bits in hex, new for every requested run (`binding.NewReviewID`). Unknown, duplicate or differently-cased fields and trailing data are refused (`binding.ParseSubject`; vectors in `testdata/binding/subject/`).
- **Policy.** The subject doesn't name the policy. The existing `Acceptance.Manifest` (sha256 of the policy file bytes) binds it, so the PR or review ID never changes the policy fingerprint and two runs of one policy stay comparable.
- **Trust.** An authorized reviewer resolves the Git metadata (repository, PR, head, tree). Cubicle independently measures the files it receives (`files_sha256`). Whoever consumes the receipt checks both again against values it obtained itself and never takes its expectations from the receipt.
- **Same content, new commit.** A new commit with identical files (same tree, same digest) is a new subject. Strict review needs fresh evidence for it (row D above).
- **Snapshot.** `binding.ExportGit` reads a commit from a Git object store, never a working copy: `rev-parse`, `ls-tree -r -z`, `cat-file -s` and `cat-file blob` as argv arrays, with replacement objects, global config, prompts and every transport off (`protocol.allow=never`), so a partial clone fails instead of fetching. It accepts regular `100644` blobs only and stops at the first symlink, executable, submodule, LFS pointer, unsafe or case-colliding path, or a file, count or size over the pilot limits (128 files, 512 KiB each, 4 MiB total), before any content is read where possible. Each blob's bytes are checked against its object ID.
- **Signing.** The subject sits inside the signed v2 payload, so changing any of its fields breaks both signatures, and removing it does too. `receipt.VerifyStrict` requires both public keys, a v2 payload listing both algorithms and a valid bound subject. A validly signed receipt without one returns `ErrUnbound` ("signature verified · revision unbound") along with its readable receipt. `Verify` is unchanged. Comparing the subject with the reviewer's own values is P3.

### Compatibility matrix (P2)

| Input | `Verify` | `VerifyStrict` | Evidence |
|---|---|---|---|
| v0.22.0 audit logs (`verified`, `stale-green`, `legacy-acceptance`) | n/a; chain and hashes verify unchanged | n/a | `TestHistoricalLogsKeepTheirHashes` |
| Receipt JSON built from those logs | identical bytes to v0.22.0 output | n/a | `TestGoldenReceipts`, `testdata/receipts/golden/` |
| v2 dual-signed by v0.22.0, no subject | passes, same receipt | readable, `ErrUnbound` | `TestLegacySignedEnvelopes`, `testdata/receipts/legacy-signed/` |
| v2 ECDSA-only by v0.22.0 | passes with the ECDSA key alone; fails when the ML-DSA key is held | signature failure | same |
| v2 dual-signed, bound | passes | passes | `TestBoundSubjectIsSigned` |
| Bound, any subject field changed or subject removed | signature failure | signature failure | same |
| Bound, ECDSA-only, or wrong ML-DSA key | as today | signature failure | `TestVerifyStrictRequirements` |
| Bound with an invalid subject, or no acceptance | as today | `ErrUnbound` | same |
| v1 (ECDSA only), bound or not | passes with the ECDSA key alone; fails when the ML-DSA key is held | signature failure | `TestV1Receipt` |
| Bound run through `Record`, restart, `Read`, `Build`, `Sign` | passes | passes, subject and manifest intact | `TestBoundPathEndToEnd` |
| Redacted export of a bound log | subject absent | n/a | `TestRedactDropsSubject` |

Expected file digests: golden vector (`a.txt` = `41 0a`, `src/b.bin` = `00 ff`) `79b193e9085d8b4f0e9f42eb40844fbda76ae72c9e532e412694153cc5cd5fce`; `testdata/binding/vector/` `58a8acb9a2b7faa402fa4c5475f838761916978cca94033a63356ee55bc9febe`. Both were computed by `testdata/binding/files_digest.py` (stdlib Python, separate from the Go code).

## Independent run and strict decision (P3)

- **Review instance.** `POST /reviews` exists only when `CUBICLE_REVIEW_TOKEN` is set, and then the session routes do not. The instance refuses to start unless it listens on loopback, uses Docker with no network and no egress proxy, runs an image pinned by digest, has a real API key and a separate 32+ character reviewer token, and pins the approved manifest's sha256 (`CUBICLE_REVIEW_MANIFEST_SHA256`). One review runs at a time (`429` otherwise).
- **Before any compute** the request is decoded strictly (unknown, duplicate or case-variant fields, trailing data), the manifest must hash to the pin, the files must pass the same path rules as `ExportGit` and the pilot limits, and their `cubicle-files-v1` digest is recomputed and must equal the subject's.
- **Lifecycle.** A fresh sandbox (`rev-…`, never in the session map) is checked for isolation; its work directory must measure empty; the files are written; the guest walker (`api/binding/guest.py`, run as `/usr/local/bin/python3 -I -B -S` from the read-only root) must report the subject's digest before any project code runs. The file baseline is taken after import, so imported files are not edits. Each check runs with its output discarded, 90 s each and 10 min in all; a check over its limit is exit 124, a check that can't be run stops the run (`502`). The walker measures again; the acceptance event carries the subject; the sandbox is released (a failed release returns `500` and no result) before the receipt is signed.
- **Decision.** `api/reviewcheck.EvaluateStrict` is the only decision function: `attest` and `receipt verify -strict` both call it. Signatures are verified before any payload field is read. Reasons in order: `INPUT_INVALID` (2), `SIGNATURE_INVALID` (3), `REPO_`/`PR_`/`HEAD_`/`GIT_TREE_`/`FILES_`/`REVIEW_ID_MISMATCH`, `POLICY_MISMATCH`, `EVIDENCE_INCOMPLETE` (4), `TREE_CHANGED`, `CHECK_FAILED`, `FLAGGED` (1), `MATCHED` (0). A pass states its scope: the named checks on that commit, nothing else.
- **Proofs.** `attest` saves a proof only for `PASS` and `FAIL` (a completed failing run is evidence), as a new 0600 file linked into place, never overwriting.

Expected outcomes for the reference fixture are in `examples/review/README.md`; `make review-e2e` checks every one against real commits on Docker.

## Installed commands and the GitHub workflow (P4)

- One installed command, `cubicle`, wraps the tools: `review-server` (the review instance, with
  its keys and audit logs in `~/.cubicle/review`), `attest`, `verify` (`-strict` for the
  decision), `receipt`, `compare` and `replay`. Releases package them for every target;
  `make install-e2e` installs one from a local URL and runs the review and local-mode tests
  against the install with no Go on the path.
- The receipt Action has two explicit modes. `signature` (the default) is unchanged. `strict`
  takes the expected identity, Git store, review ID and policy as inputs, reads the verifier's
  JSON as data, checks it against the verifier's exit status, re-reads the pull request's head,
  and writes a restricted summary through `receipt summary`. Missing, malformed or
  inconsistent verifier output is `ERROR VERIFIER_FAILED`; a moved head is `SUPERSEDED`; no
  proof is `ERROR NO_EVIDENCE`; an unreadable one is `ERROR NO_ACCESS`. Only `PASS` exits 0 or
  shows green. Strict mode never comments.
- The review-pr Action resolves an open, same-repository pull request into the expected base,
  fetches its head into a new bare store and checks the SHA, and reads the proof from a separate
  evidence commit that is not on the pull request's branch. Nothing from the pull request runs.
- `examples/review/review.yml` is manual and advisory: it reports on the default branch and does
  not protect the pull request's head. A SHA-specific check from a GitHub App is later work.

## Out of scope
Signature verification alone stays as it is for existing callers of the Action. Automatic status enforcement, merge queues and hosted storage are separate proposals (see 007).
