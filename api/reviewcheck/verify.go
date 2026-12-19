// Package reviewcheck makes the strict review decision (Spec K): does a signed receipt prove
// that the approved checks passed on exactly the revision under review? Every consumer (the
// operator's attest command, verify -strict, the review workflow) calls EvaluateStrict, so
// they cannot disagree. It depends on binding and receipt; binding never depends on it.
package reviewcheck

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

// Decisions, one per exit code.
const (
	Pass     = "PASS"     // 0: the approved checks passed on this revision
	Fail     = "FAIL"     // 1: complete evidence of a failure (failed check, changed tree, flagged run)
	Error    = "ERROR"    // 2: unusable inputs or interrupted execution
	Invalid  = "INVALID"  // 3: the proof is not authentic
	Mismatch = "MISMATCH" // 4: authentic, but for something else, or incomplete
)

// Reasons. The first applicable one is returned.
const (
	InputInvalid       = "INPUT_INVALID"
	SignatureInvalid   = "SIGNATURE_INVALID"
	RepoMismatch       = "REPO_MISMATCH"
	PRMismatch         = "PR_MISMATCH"
	HeadMismatch       = "HEAD_MISMATCH"
	GitTreeMismatch    = "GIT_TREE_MISMATCH"
	FilesMismatch      = "FILES_MISMATCH"
	ReviewIDMismatch   = "REVIEW_ID_MISMATCH"
	PolicyMismatch     = "POLICY_MISMATCH"
	EvidenceIncomplete = "EVIDENCE_INCOMPLETE"
	TreeChanged        = "TREE_CHANGED"
	CheckFailed        = "CHECK_FAILED"
	Flagged            = "FLAGGED"
	Matched            = "MATCHED"
)

var exitOf = map[string]int{Pass: 0, Fail: 1, Error: 2, Invalid: 3, Mismatch: 4}

// MaxProof bounds the envelope read before verification.
const MaxProof = 16 << 20

// Result is the one structured decision every output format renders. ReviewedHead and
// ReviewID come from the verified payload only: an unauthenticated proof exposes neither.
type Result struct {
	Decision     string    `json:"decision"`
	Reason       string    `json:"reason"`
	ReviewedHead string    `json:"reviewed_head,omitempty"`
	ReviewID     string    `json:"review_id,omitempty"`
	CheckedAt    time.Time `json:"checked_at"`
	Detail       string    `json:"detail,omitempty"`
	FailedChecks []string  `json:"failed_checks,omitempty"`
}

// Exit is the command's exit code for the decision.
func (r Result) Exit() int { return exitOf[r.Decision] }

// Policy is the approved manifest, as the review instance runs it.
type Policy struct {
	Version int           `json:"version"`
	Workdir string        `json:"workdir"`
	Checks  []PolicyCheck `json:"checks"`
}

type PolicyCheck struct {
	Name string `json:"name"`
	Run  string `json:"run"`
}

// ParsePolicy reads the approved manifest strictly: no unknown or duplicate fields, no
// trailing data, at least one check, unique names and non-empty commands.
func ParsePolicy(b []byte) (Policy, error) {
	var p Policy
	if err := StrictDecode(b, &p); err != nil {
		return p, err
	}
	if p.Version < 1 || p.Workdir == "" || len(p.Checks) == 0 {
		return p, errors.New(`must be {"version": N, "workdir": "/path", "checks": [...]}`)
	}
	seen := map[string]bool{}
	for _, c := range p.Checks {
		if c.Name == "" || strings.TrimSpace(c.Run) == "" || seen[c.Name] {
			return p, errors.New("every check needs a unique name and a command")
		}
		seen[c.Name] = true
	}
	return p, nil
}

// Expect derives the expected subject from the reviewer's own Git object store: the head's
// tree and the content digest of its files, recomputed here, never read from the proof.
func Expect(ctx context.Context, store, head, repoID string, pr int64, reviewID string) (binding.Subject, binding.Snapshot, error) {
	snap, err := binding.ExportGit(ctx, store, head, binding.PilotLimits)
	if err != nil {
		return binding.Subject{}, snap, err
	}
	s := binding.Subject{Format: binding.Format, RepoID: repoID, PR: pr, Head: snap.Head, GitTree: snap.GitTree,
		FilesSHA256: snap.Digest, ReviewID: reviewID}
	return s, snap, s.Validate()
}

// EvaluateStrict decides. Order: inputs, signatures, identity, policy, completeness, then
// the outcome. Payload fields are read only after both signatures verify.
func EvaluateStrict(proof []byte, pub receipt.PublicKeys, expected binding.Subject, policy []byte, now time.Time) Result {
	res := Result{CheckedAt: now.UTC().Truncate(time.Second)}
	set := func(decision, reason, detail string) Result {
		res.Decision, res.Reason, res.Detail = decision, reason, detail
		return res
	}
	if pub.EC == nil || pub.PQ == nil {
		return set(Error, InputInvalid, fmt.Sprintf("the pinned bundle must hold both a %s and an %s key", receipt.Alg, receipt.AlgPQ))
	}
	if err := expected.Validate(); err != nil {
		return set(Error, InputInvalid, "expected revision: "+err.Error())
	}
	pol, err := ParsePolicy(policy)
	if err != nil {
		return set(Error, InputInvalid, "approved policy: "+err.Error())
	}
	if len(proof) > MaxProof {
		return set(Error, InputInvalid, fmt.Sprintf("proof over %d bytes", MaxProof))
	}
	var env receipt.Envelope
	d := json.NewDecoder(bytes.NewReader(proof))
	d.DisallowUnknownFields()
	if err := d.Decode(&env); err != nil {
		return set(Error, InputInvalid, "the proof is not a receipt envelope")
	}
	if _, err := d.Token(); err != io.EOF {
		return set(Error, InputInvalid, "the proof has trailing data")
	}
	r, err := receipt.VerifyStrict(env, pub)
	switch {
	case errors.Is(err, receipt.ErrUnbound):
		return set(Mismatch, EvidenceIncomplete, "the receipt's signatures are valid but it names no reviewed revision")
	case err != nil:
		return set(Invalid, SignatureInvalid, "the proof's signatures do not verify against the pinned keys")
	}
	a := r.Acceptance
	got := *a.Subject
	res.ReviewedHead, res.ReviewID = got.Head, got.ReviewID
	for _, c := range []struct{ reason, what, got, want string }{
		{RepoMismatch, "repository", got.RepoID, expected.RepoID},
		{PRMismatch, "pull request", fmt.Sprint(got.PR), fmt.Sprint(expected.PR)},
		{HeadMismatch, "head commit", got.Head, expected.Head},
		{GitTreeMismatch, "Git tree", got.GitTree, expected.GitTree},
		{FilesMismatch, "content digest", got.FilesSHA256, expected.FilesSHA256},
		{ReviewIDMismatch, "review ID", got.ReviewID, expected.ReviewID},
	} {
		if c.got != c.want {
			return set(Mismatch, c.reason, fmt.Sprintf("the proof is for %s %s, not %s", c.what, c.got, c.want))
		}
	}
	sum := sha256.Sum256(policy)
	if a.Manifest != hex.EncodeToString(sum[:]) || a.Version != pol.Version {
		return set(Mismatch, PolicyMismatch, "the checks that ran are not the approved policy")
	}
	if !measured(a.Tree) {
		return set(Mismatch, EvidenceIncomplete, "the sandbox's copy was not measured before the checks")
	}
	if a.Tree != expected.FilesSHA256 {
		return set(Mismatch, FilesMismatch, "the sandbox's measured copy is not the reviewed content")
	}
	if len(a.Results) != len(pol.Checks) {
		return set(Mismatch, EvidenceIncomplete, fmt.Sprintf("%d check result(s) for %d approved check(s)", len(a.Results), len(pol.Checks)))
	}
	for i, c := range pol.Checks {
		if a.Results[i].Name != c.Name || a.Results[i].Command != c.Run {
			return set(Mismatch, EvidenceIncomplete, fmt.Sprintf("result %d is not approved check %q", i+1, c.Name))
		}
	}
	if len(r.Incomplete) > 0 {
		return set(Mismatch, EvidenceIncomplete, "the record is incomplete: "+strings.Join(r.Incomplete, "; "))
	}
	if !measured(a.TreeAfter) {
		return set(Mismatch, EvidenceIncomplete, "the work tree was not measured after the checks")
	}
	if a.TreeAfter != a.Tree || a.Stale || len(r.Files) > 0 {
		return set(Fail, TreeChanged, "the checks changed the files they were checking")
	}
	for _, c := range a.Results {
		if c.ExitCode != 0 {
			res.FailedChecks = append(res.FailedChecks, c.Name)
		}
	}
	if len(res.FailedChecks) > 0 {
		return set(Fail, CheckFailed, "failed: "+strings.Join(res.FailedChecks, ", "))
	}
	if r.Verdict != receipt.Verified {
		return set(Fail, Flagged, "the run was flagged: "+strings.Join(r.Reasons, "; "))
	}
	return set(Pass, Matched, fmt.Sprintf("the %d approved check(s) passed on commit %s (tree %s) for review %s; nothing else is claimed",
		len(pol.Checks), got.Head, got.GitTree, got.ReviewID))
}

func measured(d string) bool { return d != "" && d != "unavailable" }

// StrictDecode decodes one JSON value into v, refusing unknown fields, duplicate keys (also
// in another case) at any depth, and trailing data. encoding/json alone would keep the last
// of two values, or match "HEAD" to "head", without saying so.
func StrictDecode(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	if err := noDupKeys(d, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func noDupKeys(d *json.Decoder, depth int) error {
	if depth > 16 {
		return errors.New("nested too deeply")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	switch t {
	case json.Delim('{'):
		seen := map[string]bool{}
		for d.More() {
			k, err := d.Token()
			if err != nil {
				return err
			}
			key := strings.ToLower(k.(string))
			if seen[key] {
				return fmt.Errorf("field %q given twice", k)
			}
			seen[key] = true
			if err := noDupKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	case json.Delim('['):
		for d.More() {
			if err := noDupKeys(d, depth+1); err != nil {
				return err
			}
		}
		_, err = d.Token()
	}
	return err
}

// Text renders the decision for a terminal, from the same Result as the JSON form.
func (r Result) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", r.Decision, r.Reason)
	if r.Detail != "" {
		fmt.Fprintf(&b, "  %s\n", r.Detail)
	}
	if r.ReviewedHead != "" {
		fmt.Fprintf(&b, "  reviewed head %s · review %s\n", r.ReviewedHead, r.ReviewID)
	}
	fmt.Fprintf(&b, "  checked %s\n", r.CheckedAt.Format(time.RFC3339))
	return b.String()
}
