// Package report builds the offline review report (Spec H): what happened to the revision a
// reviewer asked about. It is a read model over the strict decision. The decision, its reason
// and its text come from reviewcheck, so the report can never show a better outcome than
// verify -strict. Every other detail comes from the receipt only after both signatures verify:
// an unauthenticated proof contributes nothing but the fact that it failed.
package report

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/compare"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

// Schema names the report format. A change to any field's meaning needs a new version.
const Schema = "cubicle.review-report/v1"

// Values of Report.Signature, Report.Revision and Report.Checks.
const (
	SigValid      = "valid"       // both signatures verified against the pinned keys
	SigInvalid    = "invalid"     // they did not: nothing else from the proof is shown
	SigNotChecked = "not_checked" // the inputs were unusable before the signatures were checked

	RevSame      = "same"      // the proof is for the head the reviewer is looking at
	RevDifferent = "different" // it is for another commit (or the pull request moved)
	RevUnknown   = "unknown"   // the proof names no usable revision

	ChecksPassed            = "passed"
	ChecksFailed            = "failed"
	ChecksPassedPrevious    = "passed_on_previous_revision"
	ChecksPassedNotAccepted = "passed_not_accepted" // exited 0, but the decision rejects the run
	ChecksUnknown           = "unknown"
	ReviewInstance          = "Cubicle review instance"
	Unavailable             = "unavailable"
)

// Inputs are the independent evidence verify -strict takes, plus what the report adds.
type Inputs struct {
	Proof       []byte
	Pub         receipt.PublicKeys
	Expected    binding.Subject // recomputed from the reviewer's Git store (reviewcheck.Expect)
	Policy      []byte          // the approved policy file
	CurrentHead string          // optional: the pull request's head, read again before generating
	Baseline    []byte          // optional: an earlier proof for the same pull request and policy
	Now         time.Time
}

// Report is the projection every output renders. Field names are the frozen v1 schema.
type Report struct {
	Schema     string      `json:"schema"`
	Example    bool        `json:"example"`
	AsOf       time.Time   `json:"as_of"`
	Signature  string      `json:"signature"`
	Revision   string      `json:"revision"`
	Checks     string      `json:"checks"`
	Decision   string      `json:"decision"`
	Reason     string      `json:"reason"`
	NextAction string      `json:"next_action"`
	Means      string      `json:"means"`
	Measured   string      `json:"measured"`
	Unknown    string      `json:"unknown"`
	Exit       int         `json:"exit"`
	Identity   Identity    `json:"identity"`
	CheckList  []Check     `json:"check_list,omitempty"`
	Evidence   *Evidence   `json:"evidence,omitempty"`
	Comparison *Comparison `json:"comparison,omitempty"`
	Replay     *Replay     `json:"replay,omitempty"`
}

// Identity: what was asked about (the reviewer's own inputs) and, from the verified proof only,
// what the proof is about.
type Identity struct {
	RepoID       string     `json:"repo_id"`
	PR           string     `json:"pr"`
	ExpectedHead string     `json:"expected_head"`
	CurrentHead  string     `json:"current_head,omitempty"`
	ReviewedHead string     `json:"reviewed_head,omitempty"`
	ReviewID     string     `json:"review_id,omitempty"`
	PolicySHA256 string     `json:"policy_sha256"`
	ReviewedAt   *time.Time `json:"reviewed_at,omitempty"` // when the checks ran
	CheckedAt    time.Time  `json:"checked_at"`            // when the proof was verified
}

// Check is one approved check as the review instance ran it. A check result records no
// duration, so Duration is "unavailable".
type Check struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	Result   string `json:"result"` // passed | failed
	ExitCode int    `json:"exit_code"`
	Actor    string `json:"actor"`
	Duration string `json:"duration"`
}

// Evidence says what the signed record holds and what it is missing.
type Evidence struct {
	Sandbox    string   `json:"sandbox"`
	Verdict    string   `json:"verdict"`
	TreeBefore string   `json:"tree_before"`
	TreeAfter  string   `json:"tree_after"`
	Incomplete []string `json:"incomplete,omitempty"`
}

// Values of Comparison.Outcome and CompareRow.Change.
const (
	Improved      = "improved"
	Unchanged     = "unchanged"
	Regressed     = "regressed"
	NotComparable = "not_comparable"

	Recovered = "recovered"
	NowFails  = "failed"
	Missing   = "missing"
	Added     = "added"
	Same      = "unchanged"
)

// Comparison sets the proof beside an earlier one for the same pull request and policy. A new
// commit is expected between them. It never reports an improvement unless the current
// decision is PASS and every approved check is present on both sides.
type Comparison struct {
	Outcome      string       `json:"outcome"`
	Message      string       `json:"message"`
	BaselineHead string       `json:"baseline_head,omitempty"`
	Rows         []CompareRow `json:"rows,omitempty"`
	Problems     []string     `json:"problems,omitempty"`
}

type CompareRow struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
	Change string `json:"change"`
}

// Replay links a separately generated local replay of the review instance's audit log.
type Replay struct {
	File   string `json:"file,omitempty"` // relative to the report; "" if it can't be linked
	Source string `json:"source"`
	Note   string `json:"note"`
}

// Build makes the report. It runs EvaluateStrict once for the decision; then it reads details
// from the proof only if the decision says the signatures verified.
func Build(in Inputs) Report {
	res := reviewcheck.EvaluateStrict(in.Proof, in.Pub, in.Expected, in.Policy, in.Now)
	sum := sha256.Sum256(in.Policy)
	rp := reviewcheck.Report{Result: res, RepoID: in.Expected.RepoID, PR: fmt.Sprint(in.Expected.PR),
		ExpectedHead: in.Expected.Head, CurrentHead: in.CurrentHead}.Supersede()
	means, measured, unknown, next := rp.Explain()
	r := Report{Schema: Schema, AsOf: res.CheckedAt, Decision: rp.Decision, Reason: rp.Reason, NextAction: next,
		Means: means, Measured: measured, Unknown: unknown, Exit: rp.Exit(),
		Identity: Identity{RepoID: rp.RepoID, PR: rp.PR, ExpectedHead: rp.ExpectedHead, CurrentHead: in.CurrentHead,
			ReviewedHead: res.ReviewedHead, ReviewID: res.ReviewID, PolicySHA256: hex.EncodeToString(sum[:]), CheckedAt: res.CheckedAt},
		Signature: SigValid, Revision: RevUnknown, Checks: ChecksUnknown}
	switch res.Decision {
	case reviewcheck.Invalid:
		r.Signature = SigInvalid
		return r
	case reviewcheck.Error:
		r.Signature = SigNotChecked
		return r
	}
	target := in.Expected.Head
	if in.CurrentHead != "" {
		target = in.CurrentHead
	}
	if res.ReviewedHead != "" {
		r.Revision = RevDifferent
		if res.ReviewedHead == target {
			r.Revision = RevSame
		}
	}
	cand, err := verified(in.Proof, in.Pub)
	if err != nil || cand.Acceptance.Subject.Head != res.ReviewedHead {
		return r // signatures valid, but no revision named: nothing to detail
	}
	a := cand.Acceptance
	at := a.At.UTC()
	r.Identity.ReviewedAt = &at
	r.Evidence = &Evidence{Sandbox: cand.Sandbox, Verdict: cand.Verdict, TreeBefore: orUnavailable(a.Tree),
		TreeAfter: orUnavailable(a.TreeAfter), Incomplete: cand.Incomplete}
	failed := false
	for _, c := range a.Results {
		ck := Check{Name: c.Name, Command: c.Command, Result: "passed", ExitCode: c.ExitCode, Actor: ReviewInstance, Duration: Unavailable}
		if c.ExitCode != 0 {
			ck.Result, failed = "failed", true
		}
		r.CheckList = append(r.CheckList, ck)
	}
	switch {
	case failed:
		r.Checks = ChecksFailed
	case res.Reason == reviewcheck.EvidenceIncomplete:
		r.Checks = ChecksUnknown
	case rp.Decision == reviewcheck.Pass:
		r.Checks = ChecksPassed
	case rp.Reason == reviewcheck.HeadMismatch || rp.Reason == reviewcheck.HeadMoved:
		r.Checks = ChecksPassedPrevious
	default:
		r.Checks = ChecksPassedNotAccepted
	}
	if in.Baseline != nil {
		r.Comparison = comparison(in, cand, rp)
	}
	return r
}

// verified decodes the envelope and verifies both signatures; the receipt must name a revision.
func verified(proof []byte, pub receipt.PublicKeys) (receipt.Receipt, error) {
	var env receipt.Envelope
	d := json.NewDecoder(bytes.NewReader(proof))
	d.DisallowUnknownFields()
	if len(proof) > reviewcheck.MaxProof || d.Decode(&env) != nil {
		return receipt.Receipt{}, errors.New("not a receipt envelope")
	}
	if _, err := d.Token(); err != io.EOF {
		return receipt.Receipt{}, errors.New("trailing data")
	}
	return receipt.VerifyStrict(env, pub)
}

func orUnavailable(s string) string {
	if s == "" || s == Unavailable {
		return Unavailable
	}
	return s
}

func comparison(in Inputs, cand receipt.Receipt, rp reviewcheck.Report) *Comparison {
	no := func(msg string) *Comparison { return &Comparison{Outcome: NotComparable, Message: msg} }
	base, err := verified(in.Baseline, in.Pub)
	if err != nil {
		return no("The earlier proof does not verify against the pinned keys, or names no revision, so nothing is compared.")
	}
	bs, cs := base.Acceptance.Subject, cand.Acceptance.Subject
	if bs.RepoID != in.Expected.RepoID || bs.PR != in.Expected.PR || cs.RepoID != in.Expected.RepoID || cs.PR != in.Expected.PR {
		return no("The two proofs are not both for this repository and pull request, so nothing is compared.")
	}
	sum := sha256.Sum256(in.Policy)
	if base.Acceptance.Manifest != hex.EncodeToString(sum[:]) || cand.Acceptance.Manifest != base.Acceptance.Manifest {
		return no("The two proofs did not both run the approved policy, so their checks are not compared.")
	}
	c := compare.CompareWith(base, cand, compare.Options{RequireAcceptance: true})
	out := &Comparison{BaselineHead: bs.Head, Problems: c.Regressions}
	change := map[string]string{"": Same, "fixed": Recovered, "REGRESSION": NowFails, "MISSING": Missing, "ADDED": Added}
	recovered := false
	for _, row := range c.Rows {
		if !strings.HasPrefix(row.What, "  ") {
			continue // verdict, commands, durations: the receipts' own comparison rows
		}
		ch := change[row.Note]
		recovered = recovered || ch == Recovered
		out.Rows = append(out.Rows, CompareRow{Name: strings.TrimPrefix(row.What, "  "), Before: row.Base, After: row.Cand, Change: ch})
	}
	rev := "Same commit on both sides."
	if bs.Head != cs.Head {
		rev = fmt.Sprintf("The code changed from commit %.12s to %.12s, as expected between two reviews.", bs.Head, cs.Head)
	}
	switch {
	case len(c.Regressions) > 0:
		out.Outcome, out.Message = Regressed, rev+" Something got worse or went missing: "+strings.Join(c.Regressions, "; ")+"."
	case recovered && rp.Decision == reviewcheck.Pass:
		out.Outcome, out.Message = Improved, rev+" Checks that failed before pass now, and every approved check ran on both."
	case recovered:
		out.Outcome, out.Message = Unchanged, rev+" Some checks that failed before pass now, but the current decision is "+rp.Decision+", so this is not a fix."
	default:
		out.Outcome, out.Message = Unchanged, rev+" No approved check changed its result."
	}
	return out
}
