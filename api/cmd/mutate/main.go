// Command mutate makes and checks signed mutation proofs: how many plausible bugs, planted in
// exactly the Python lines a change touched, the approved checks would catch (api/mutate).
//
//	mutate run -git STORE -base SHA -head SHA -repo-id ID -pr N -manifest POLICY -image IMG@sha256:...
//	    [-key K -pq-key PQ] [-max 64] [-check-timeout 60s] [-min-score 0] [-format text|json] -o PROOF
//	mutate verify -git STORE -base SHA -head SHA -repo-id ID -pr N -review-id ID -manifest POLICY
//	    -pub PINNED [-format text|json] PROOF
//
// run is an operator command: it holds the signing keys (-key and -pq-key, or
// CUBICLE_RECEIPT_KEY and CUBICLE_RECEIPT_PQ_KEY; both must exist) and needs Docker. verify
// needs only the pinned bundle, the policy and a Git store.
// Exit codes. run: 0 done, 1 score below -min-score, 2 error. verify: 0 valid, 2 unusable
// inputs, 3 invalid signature, 4 for another head, base, review or policy.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/mutate"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

func main() {
	if len(os.Args) < 2 || (os.Args[1] != "run" && os.Args[1] != "verify") {
		fmt.Fprintln(os.Stderr, "usage: mutate run|verify ... (mutate run -h)")
		os.Exit(2)
	}
	os.Exit(cli(os.Args[1], os.Args[2:], os.Stdout, os.Stderr))
}

func cli(mode string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(stderr)
	store := fs.String("git", "", "the reviewer's Git object store")
	base := fs.String("base", "", "the commit the change is measured against (full ID)")
	head := fs.String("head", "", "the commit under review (full ID)")
	repoID := fs.String("repo-id", "", "repository ID")
	pr := fs.Int64("pr", 0, "pull request number")
	manifest := fs.String("manifest", "", "the approved policy file")
	format := fs.String("format", "text", "text | json")
	reviewID := fs.String("review-id", "", "verify: the review ID in the proof")
	pub := fs.String("pub", "", "verify: the pinned public-key bundle")
	image := fs.String("image", "", "run: the sandbox image, pinned by digest")
	key := fs.String("key", os.Getenv("CUBICLE_RECEIPT_KEY"), "run: P-384 signing key (must exist)")
	pqKey := fs.String("pq-key", os.Getenv("CUBICLE_RECEIPT_PQ_KEY"), "run: ML-DSA-65 signing key (must exist)")
	maxMutants := fs.Int("max", 64, "run: at most this many mutants")
	checkTimeout := fs.Duration("check-timeout", 60*time.Second, "run: per check and mutant")
	minScore := fs.Float64("min-score", 0, "run: exit 1 if the share of caught mutants is lower (0 to 1)")
	out := fs.String("o", "", "run: where to write the proof (must not exist)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(code int, msg ...any) int {
		fmt.Fprintln(stderr, append([]any{"mutate " + mode + ":"}, msg...)...)
		return code
	}
	if *store == "" || *base == "" || *head == "" || *repoID == "" || *pr <= 0 || *manifest == "" || (*format != "text" && *format != "json") {
		return fail(2, "need -git, -base, -head, -repo-id, -pr and -manifest (see -h)")
	}
	policy, err := os.ReadFile(*manifest)
	if err != nil {
		return fail(2, err)
	}
	pol, err := reviewcheck.ParsePolicy(policy)
	if err != nil {
		return fail(2, "policy:", err)
	}
	if err := binding.ValidObjectID(*base); err != nil {
		return fail(2, "base:", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	show := func(st mutate.Statement) {
		if *format == "json" {
			e := json.NewEncoder(stdout)
			e.SetIndent("", "  ")
			e.Encode(st)
		} else {
			fmt.Fprint(stdout, st.Text())
		}
	}

	if mode == "verify" {
		if fs.NArg() != 1 || *pub == "" || *reviewID == "" {
			return fail(2, "need -pub, -review-id and one proof file")
		}
		b, err := os.ReadFile(*pub)
		if err != nil {
			return fail(2, err)
		}
		pk, err := receipt.ParsePublicPEM(b)
		if err != nil {
			return fail(2, err)
		}
		f, err := os.Open(fs.Arg(0))
		if err != nil {
			return fail(2, err)
		}
		proof, err := io.ReadAll(io.LimitReader(f, mutate.MaxProof+1))
		f.Close()
		if err != nil {
			return fail(2, err)
		}
		expected, _, err := reviewcheck.Expect(ctx, *store, *head, *repoID, *pr, *reviewID)
		if err != nil {
			return fail(2, "expected head:", err)
		}
		st, err := mutate.Verify(proof, pk, expected, *base, policy)
		switch {
		case errors.Is(err, mutate.ErrSignature):
			return fail(3, "INVALID:", err)
		case errors.Is(err, mutate.ErrMismatch):
			return fail(4, "MISMATCH:", err)
		case err != nil:
			return fail(2, err)
		}
		show(st)
		return 0
	}

	if *image == "" || *out == "" || *key == "" || *pqKey == "" || *minScore < 0 || *minScore > 1 || fs.NArg() != 0 {
		return fail(2, "need -image, -o, both signing keys, and -min-score between 0 and 1")
	}
	for _, k := range []string{*key, *pqKey} {
		if _, err := os.Stat(k); err != nil {
			return fail(2, "signing key:", err)
		}
	}
	ec, err := receipt.LoadOrCreateKey(*key)
	if err != nil {
		return fail(2, err)
	}
	pq, err := receipt.LoadOrCreatePQKey(*pqKey)
	if err != nil {
		return fail(2, err)
	}
	if _, err := os.Lstat(*out); err == nil {
		return fail(2, *out, "exists: a proof is never overwritten")
	}
	rid, err := binding.NewReviewID()
	if err != nil {
		return fail(2, err)
	}
	subject, snap, err := reviewcheck.Expect(ctx, *store, *head, *repoID, *pr, rid)
	if err != nil {
		return fail(2, "head:", err)
	}
	diff, err := mutate.ChangedLines(ctx, *store, *base, *head)
	if err != nil {
		return fail(2, "changed lines:", err)
	}
	rep, err := mutate.Run(ctx, snap, diff.Targets, pol, mutate.Options{Image: *image, Runtime: os.Getenv("CUBICLE_DOCKER_RUNTIME"),
		MaxMutants: *maxMutants, CheckTimeout: *checkTimeout})
	if err != nil {
		return fail(2, err)
	}
	st := mutate.Build(subject, *base, policy, *image, diff, rep, time.Now())
	env, err := mutate.Sign(st, receipt.Keys{EC: ec, PQ: pq})
	if err != nil {
		return fail(2, err)
	}
	b, err := json.Marshal(env)
	if err != nil {
		return fail(2, err)
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(2, err)
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		os.Remove(*out)
		return fail(2, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(*out)
		return fail(2, err)
	}
	show(st)
	if st.Score() < *minScore {
		fmt.Fprintf(stderr, "mutate run: score %.2f is below -min-score %.2f\n", st.Score(), *minScore)
		return 1
	}
	return 0
}
