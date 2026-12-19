package reviewcheck

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Decisions and reasons set after EvaluateStrict, by whoever displays its result: the
// verifier's output could not be used, there was no proof to verify, or the pull request
// moved while it was being verified (plan Days 16 and 17).
const (
	Superseded     = "SUPERSEDED"      // 4: the pull request moved after the proof was checked
	HeadMoved      = "HEAD_MOVED"      // with Superseded
	NoEvidence     = "NO_EVIDENCE"     // with Error: no proof was published for this review
	NoAccess       = "NO_ACCESS"       // with Error: the proof or the pull request could not be read
	VerifierFailed = "VERIFIER_FAILED" // with Error: the verifier gave no usable result
)

func init() { exitOf[Superseded] = 4 }

// reasonsOf lists the reasons EvaluateStrict returns with each decision.
var reasonsOf = map[string][]string{
	Pass:     {Matched},
	Fail:     {TreeChanged, CheckFailed, Flagged},
	Error:    {InputInvalid},
	Invalid:  {SignatureInvalid},
	Mismatch: {RepoMismatch, PRMismatch, HeadMismatch, GitTreeMismatch, FilesMismatch, ReviewIDMismatch, PolicyMismatch, EvidenceIncomplete},
}

var (
	shaRE    = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	reviewRE = regexp.MustCompile(`^[0-9a-f]{32}$`)
	numRE    = regexp.MustCompile(`^[1-9][0-9]{0,18}$`)
)

// MaxResult bounds the verifier output ParseResult reads.
const MaxResult = 64 << 10

// ParseResult reads the output of verify -strict -format json as data and checks it against
// the verifier's exit status and the head that was asked about. Output that is missing,
// malformed or inconsistent is an ERROR VERIFIER_FAILED, never a pass.
func ParseResult(out []byte, exit int, expectedHead string, now time.Time) Result {
	failed := Result{Decision: Error, Reason: VerifierFailed, CheckedAt: now.UTC().Truncate(time.Second)}
	var r Result
	if len(out) == 0 || len(out) > MaxResult || StrictDecode(out, &r) != nil {
		return failed
	}
	if !contains(reasonsOf[r.Decision], r.Reason) || exitOf[r.Decision] != exit || r.CheckedAt.IsZero() {
		return failed
	}
	if (r.ReviewedHead != "" && !shaRE.MatchString(r.ReviewedHead)) || (r.ReviewID != "" && !reviewRE.MatchString(r.ReviewID)) {
		return failed
	}
	if (r.ReviewedHead == "") != (r.ReviewID == "") || (r.Decision == Invalid || r.Decision == Error) && r.ReviewedHead != "" {
		return failed
	}
	authentic := r.Decision == Pass || r.Decision == Fail || r.Decision == Mismatch && r.Reason != EvidenceIncomplete
	if authentic && r.ReviewedHead == "" {
		return failed
	}
	if r.Decision == Pass && r.ReviewedHead != expectedHead || (len(r.FailedChecks) > 0) != (r.Reason == CheckFailed) || len(r.FailedChecks) > 64 {
		return failed
	}
	return r
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Report is what a review summary shows: a Result plus what the caller knows independently.
type Report struct {
	Result
	RepoID, PR   string // the expected repository ID and pull request number
	ExpectedHead string // the head the review was requested for
	CurrentHead  string // the pull request's head, read again after verifying ("" if not read)
	Prior        string // the decision before Supersede replaced it
	Advisory     bool   // a manual run: its check does not protect the pull request's head
	Label        string // an optional line above the summary
}

// Supersede marks the report SUPERSEDED when the pull request's head is no longer the one
// that was verified. Whatever the proof said is then about an older commit.
func (rp Report) Supersede() Report {
	if rp.CurrentHead == "" || rp.CurrentHead == rp.ExpectedHead {
		return rp
	}
	rp.Prior = rp.Decision
	rp.Decision, rp.Reason, rp.FailedChecks, rp.Detail = Superseded, HeadMoved, nil, ""
	return rp
}

// Validate checks the identifiers the caller supplied, which the summary prints.
func (rp Report) Validate() error {
	if !numRE.MatchString(rp.RepoID) || !numRE.MatchString(rp.PR) || !shaRE.MatchString(rp.ExpectedHead) {
		return fmt.Errorf("repository ID, pull request number and head must be a number, a number and a full commit ID")
	}
	if rp.CurrentHead != "" && !shaRE.MatchString(rp.CurrentHead) {
		return fmt.Errorf("the current head must be a full commit ID")
	}
	return nil
}

var icon = map[string]string{Pass: "✅", Fail: "🔴", Mismatch: "🟠", Invalid: "⛔", Error: "⚠️", Superseded: "⚪"}

// what each state means, what was measured, and what stays unknown
type state struct{ means, measured, unknown, next string }

func (rp Report) state() state {
	short := func(s string) string { return "`" + s[:12] + "`" }
	exp := short(rp.ExpectedHead)
	authentic := "Both signatures verified against the pinned keys."
	fresh := "Request a new review of " + exp + "."
	switch rp.Reason {
	case Matched:
		return state{"The approved checks passed on exactly this commit.",
			authentic + " The commit's files were recomputed from Git and matched what the sandbox measured before the checks. Every approved check ran, exited 0 and left the files unchanged.",
			"Whether the approved checks are enough to trust the change. Nothing is known about later commits.",
			"Review the diff as usual. A new push needs a new review."}
	case CheckFailed:
		names := make([]string, len(rp.FailedChecks))
		for i, n := range rp.FailedChecks {
			names[i] = code(n)
		}
		return state{"An approved check failed on this commit: " + strings.Join(names, ", ") + ".",
			authentic + " The evidence is complete and for this commit.",
			"The check's command and output are not shown here. They are in the reviewer's local record for review " + code(rp.ReviewID) + ".",
			"Fix the failure, push, and request a new review."}
	case TreeChanged:
		return state{"The checks changed the files they were checking, so their result does not describe this commit.",
			authentic, "Whether the checks pass on the commit as written.",
			"Make the checks write only to temporary paths, then request a new review."}
	case Flagged:
		return state{"The checks ran, but the run did something the policy flags, such as a blocked network request.",
			authentic, "Whether the flagged action matters for this change.",
			"Read the reviewer's local record for review " + code(rp.ReviewID) + "."}
	case HeadMismatch:
		return state{"This proof is for commit " + short(rp.ReviewedHead) + ", not " + exp + ".",
			authentic, "Nothing is known about " + exp + " yet. The earlier proof still describes its own commit.", fresh}
	case RepoMismatch, PRMismatch, GitTreeMismatch, FilesMismatch, ReviewIDMismatch, PolicyMismatch:
		what := map[string]string{RepoMismatch: "another repository", PRMismatch: "another pull request",
			GitTreeMismatch: "different content", FilesMismatch: "different content",
			ReviewIDMismatch: "another review request", PolicyMismatch: "checks other than the approved policy"}[rp.Reason]
		return state{"This proof is authentic but describes " + what + ".", authentic, "Nothing is known about this request yet.", fresh}
	case EvidenceIncomplete:
		return state{"This proof is authentic but incomplete: it names no reviewed commit, or results are missing or unmeasured.",
			authentic, "Whether the approved checks pass on " + exp + ".", fresh}
	case SignatureInvalid:
		return state{"The proof's signatures do not verify against the pinned keys, or it was changed after signing. Its contents are not shown.",
			"Only the signatures.", "Everything the proof claims.", "Do not use it. Ask the reviewer for a new review."}
	case InputInvalid:
		return state{"The verifier could not use its inputs: the pinned keys, the policy, the Git data or the proof's format.",
			"Nothing about the proof.", "Whether the proof is valid.", "Check the workflow's inputs, then run it again."}
	case NoEvidence:
		return state{"No proof was published for this review.", "Nothing.", "Whether the approved checks pass on " + exp + ".",
			"Ask the reviewer to run the review and publish its proof:"}
	case NoAccess:
		return state{"The proof or the pull request could not be read: a missing permission, or a wrong evidence commit.",
			"Nothing.", "Whether a proof exists and what it says.", "Check the workflow's permissions and the evidence commit, then run it again."}
	case HeadMoved:
		return state{"The pull request moved from " + exp + " to " + short(rp.CurrentHead) + " while it was being verified. The result for " + exp + " was " + rp.Prior + ".",
			"The proof was checked for " + exp + " only.", "Nothing is known about " + short(rp.CurrentHead) + ".",
			"Request a new review of " + short(rp.CurrentHead) + "."}
	}
	return state{"The verifier stopped without a usable result.", "Nothing.", "Whether the proof is valid.",
		"Run it again. If it repeats, read the job log."}
}

// Explain returns what the state means, what was measured, what stays unknown and what to do
// next, exactly as the summary prints them (inline code in backticks). Validate first: the
// text quotes the expected head.
func (rp Report) Explain() (means, measured, unknown, next string) {
	st := rp.state()
	return st.means, st.measured, st.unknown, st.next
}

// code renders text as inline code: one line, no backticks, at most 64 characters.
func code(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '`' || r < ' ' || r == 0x7f || r == ' ' || r == ' ' {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 64 {
		s = string(r[:63]) + "…"
	}
	if s == "" {
		return "(unnamed)"
	}
	return "`" + s + "`"
}

// plain renders text as escaped Markdown on one line, at most 80 characters.
func plain(s string) string {
	var b strings.Builder
	for i, r := range []rune(s) {
		switch {
		case i == 80:
			return b.String() + "…"
		case r < ' ' || r == 0x7f || r == '\u2028' || r == '\u2029':
		case r < 0x80 && strings.ContainsRune("\\`*_{}[]()<>#+-.!|~&\"'", r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Markdown renders the restricted summary: the decision, what it means, what was measured,
// what is unknown and what to do next. It never prints the proof's commands, output or
// free-text details. Only PASS gets a green mark.
func (rp Report) Markdown() string {
	var b strings.Builder
	if rp.Label != "" {
		fmt.Fprintf(&b, "**%s**\n\n", plain(rp.Label))
	}
	st := rp.state()
	fmt.Fprintf(&b, "### %s Cubicle review: %s\n\n%s\n\n", icon[rp.Decision], rp.Decision, st.means)
	fmt.Fprintf(&b, "| | |\n|---|---|\n| Decision | `%s` · `%s` |\n| Requested head | `%s` |\n", rp.Decision, rp.Reason, rp.ExpectedHead)
	if rp.ReviewedHead != "" {
		fmt.Fprintf(&b, "| Proof's head | `%s` |\n| Review ID | `%s` |\n", rp.ReviewedHead, rp.ReviewID)
	}
	if rp.CurrentHead != "" {
		fmt.Fprintf(&b, "| Current head | `%s` |\n", rp.CurrentHead)
	}
	fmt.Fprintf(&b, "| Checked | %s |\n\n", rp.CheckedAt.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "**Measured.** %s\n\n**Not known.** %s\n\n**Next.** %s\n", st.measured, st.unknown, st.next)
	switch rp.Reason {
	case NoEvidence, HeadMismatch, HeadMoved, RepoMismatch, PRMismatch, GitTreeMismatch, FilesMismatch, ReviewIDMismatch, PolicyMismatch, EvidenceIncomplete:
		head := rp.ExpectedHead
		if rp.Reason == HeadMoved {
			head = rp.CurrentHead
		}
		fmt.Fprintf(&b, "\n```sh\ncubicle attest -git \"$STORE\" -head %s -repo-id %s -pr %s \\\n  -review-id \"$(openssl rand -hex 16)\" -manifest \"$POLICY\" -pub \"$PINNED\" -o \"$PROOF\"\n```\n",
			head, rp.RepoID, rp.PR)
	}
	if rp.Advisory {
		b.WriteString("\n_Advisory review: a manual run reports on its own branch. Its status does not protect the pull request's head, so keep ordinary CI required._\n")
	}
	return b.String()
}
