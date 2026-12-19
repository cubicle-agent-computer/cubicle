# Quickstart: verify a review in 15 minutes

You'll install Cubicle, review two commits of a tiny synthetic repository and check the signed proofs offline. You'll see three outcomes:

1. **FAIL.** The author's own test passes, but the reviewer's check fails.
2. **PASS.** The fix passes every approved check, and the proof verifies on its own.
3. **MISMATCH.** One more commit lands, and the passing proof no longer counts for the new head.

Everything here is synthetic and disposable: keys, IDs, repository and policy. Never reuse them for a real review.

**Prerequisites:** Linux or macOS, with Docker running, plus `git`, `curl` and `openssl`. You don't need Go or a clone of Cubicle.

## 1 · Install and start a review instance (3 min)

```bash
curl -fsSL https://raw.githubusercontent.com/cubicle-agent-computer/cubicle/main/install.sh | sh
export PATH="$HOME/.cubicle/bin:$PATH"
cubicle version
```

The installer checks each download against the release's `checksums.txt`. To install one exact release, put `CUBICLE_VERSION=v0.31.1` before `sh`.

Make a lab folder, then write the **reviewer's policy**: the checks that must pass. `visible` is the project's own test. `empty` is the reviewer's extra check, which the author's test doesn't cover.

```bash
umask 077   # the lab's keys and proofs stay private to you
LAB=$(mktemp -d); cd "$LAB"
cat > policy.json <<'EOF'
{
  "version": 1,
  "workdir": "/workspace",
  "checks": [
    {"name": "visible", "run": "python3 -B -m unittest -q test_pages"},
    {"name": "empty", "run": "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}
  ]
}
EOF
```

Start the review instance. It signs the results and keeps its keys in `$LAB/home/review`. It accepts only the policy whose sha256 you pin here.

```bash
docker pull -q python:3.12-slim >/dev/null
export CUBICLE_HOME=$LAB/home CUBICLE_API_KEY=rk-$(openssl rand -hex 16) CUBICLE_REVIEW_TOKEN=rt-$(openssl rand -hex 24)
export CUBICLE_REVIEW_MANIFEST_SHA256=$(openssl dgst -sha256 -r policy.json | cut -d' ' -f1)
export CUBICLE_DOCKER_IMAGE=$(docker image inspect python:3.12-slim --format '{{index .RepoDigests 0}}')
cubicle review-server > server.log 2>&1 &
until curl -sf http://127.0.0.1:8795/healthz >/dev/null; do sleep 0.2; done
curl -sf http://127.0.0.1:8795/receipt-key.pem > pinned.pem   # the public bundle: pin it once
```

## 2 · Make the synthetic repository (2 min)

Commit A has a bug: `next_token([])` crashes. Commit B fixes it.

```bash
g() { git -c user.name=lab -c user.email=lab@example.invalid -c commit.gpgsign=false -c init.defaultBranch=main "$@"; }
mkdir work && cd work && g init -q
printf 'def next_token(page):\n    return page[-1]\n' > pages.py
printf 'import unittest\nfrom pages import next_token\n\n\nclass Pages(unittest.TestCase):\n    def test_nonempty(self):\n        self.assertEqual(next_token([4, 9]), 9)\n' > test_pages.py
g add -A && g commit -qm "A: next_token" && A=$(g rev-parse HEAD)
printf 'def next_token(page):\n    return page[-1] if page else None\n' > pages.py
g commit -qam "B: handle the empty page" && B=$(g rev-parse HEAD)
cd .. && g clone -q --bare work store.git
REPO_ID=123456 PR=7
```

`store.git` is the reviewer's own copy of the commits. Cubicle reads the code from it, not from the author.

## 3 · Review A, then B (5 min)

```bash
review() { cubicle attest -git store.git -head "$1" -repo-id $REPO_ID -pr $PR -review-id "$2" \
  -manifest policy.json -pub pinned.pem -o "$2.json"; echo "exit $?"; }
RA=$(openssl rand -hex 16); review "$A" "$RA"
RB=$(openssl rand -hex 16); review "$B" "$RB"
```

Each review runs the approved checks on a fresh copy of the commit, in a sandbox with no network, then saves the signed proof as `<review id>.json`.

- **A:** `FAIL CHECK_FAILED`, exit 1. `visible` passes and `empty` fails. The author's test passing wasn't enough.
- **B:** `PASS MATCHED`, exit 0.

## 4 · Verify offline (5 min)

Stop the review instance first (`kill %1` works in the terminal that started it). Verifying needs nothing from it: only the pinned public bundle, the policy and your own copy of the commits.

```bash
kill %1; docker ps -a --filter name=rev- --format '{{.Names}}'   # nothing should be listed
check() { cubicle verify -strict -git store.git -head "$1" -repo-id $REPO_ID -pr $PR -review-id "$2" \
  -manifest policy.json -pub pinned.pem "$2.json"; echo "exit $?"; }
check "$B" "$RB"      # PASS MATCHED, exit 0: tested commit and checks are shown
```

**Read the result.** Within a minute you should be able to say which commit was tested (the head SHA) and which check failed on A:

```bash
cubicle report -git store.git -head "$A" -repo-id $REPO_ID -pr $PR -review-id "$RA" \
  -manifest policy.json -pub pinned.pem -out a.html "$RA.json"; echo "exit $?"   # exit 1, open a.html
```

**Move the head.** Add one commit, even one that changes only a README, and check B's proof against it:

```bash
cd work && printf '# pages\n' > README.md && g add README.md && g commit -qm "C: docs" && C=$(g rev-parse HEAD) && cd ..
g --git-dir=store.git fetch -q "$LAB/work" "+main:main"
check "$C" "$RB"      # MISMATCH HEAD_MISMATCH, exit 4
```

The proof is still valid for B: `check "$B" "$RB"` still passes. It just says nothing about C. Code that nobody reviewed now sits on the pull request, so C needs its own review. This is the case ordinary CI badges miss: a green status that is left over from an earlier commit.

## What "verified" means here

`PASS` means that **these approved checks** passed on **exactly this commit**, run by a review instance whose keys you pinned. It doesn't mean the code is correct, that the checks are good enough, or that anything later is covered. Exit codes: `0` pass, `1` failed checks, `2` unusable inputs, `3` invalid signatures, `4` missing or mismatched evidence.

## Clean up

```bash
cd / && rm -rf "$LAB"
```

Next: [docs/demo.md](demo.md#independent-review) for who holds which key, the GitHub workflow and limits. [docs/pilot.md](pilot.md) covers running this on a real repository.
