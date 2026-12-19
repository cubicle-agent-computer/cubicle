package reviewcheck

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

var (
	headA = strings.Repeat("a", 40)
	headB = strings.Repeat("b", 40)
	rid   = strings.Repeat("c", 32)
	when  = time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
)

func out(t *testing.T, m map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseResult(t *testing.T) {
	pass := func() map[string]any {
		return map[string]any{"decision": "PASS", "reason": "MATCHED", "reviewed_head": headA, "review_id": rid, "checked_at": when}
	}
	with := func(kv ...any) map[string]any {
		m := pass()
		for i := 0; i < len(kv); i += 2 {
			if kv[i+1] == nil {
				delete(m, kv[i].(string))
			} else {
				m[kv[i].(string)] = kv[i+1]
			}
		}
		return m
	}
	for _, c := range []struct {
		name   string
		out    []byte
		exit   int
		want   string // decision; reason is VERIFIER_FAILED when want is ERROR
		reason string
	}{
		{"pass", out(t, pass()), 0, Pass, Matched},
		{"failed checks", out(t, with("decision", "FAIL", "reason", "CHECK_FAILED", "failed_checks", []string{"tests"})), 1, Fail, CheckFailed},
		{"head mismatch", out(t, with("decision", "MISMATCH", "reason", "HEAD_MISMATCH", "reviewed_head", headB)), 4, Mismatch, HeadMismatch},
		{"unbound", out(t, with("decision", "MISMATCH", "reason", "EVIDENCE_INCOMPLETE", "reviewed_head", nil, "review_id", nil)), 4, Mismatch, EvidenceIncomplete},
		{"invalid", out(t, with("decision", "INVALID", "reason", "SIGNATURE_INVALID", "reviewed_head", nil, "review_id", nil)), 3, Invalid, SignatureInvalid},
		{"input error", out(t, with("decision", "ERROR", "reason", "INPUT_INVALID", "reviewed_head", nil, "review_id", nil)), 2, Error, InputInvalid},

		{"no output (crash)", nil, 139, Error, VerifierFailed},
		{"no output, exit 0", nil, 0, Error, VerifierFailed},
		{"pass with exit 1", out(t, pass()), 1, Error, VerifierFailed},
		{"fail with exit 0", out(t, with("decision", "FAIL", "reason", "CHECK_FAILED", "failed_checks", []string{"x"})), 0, Error, VerifierFailed},
		{"pass for another head", out(t, with("reviewed_head", headB)), 0, Error, VerifierFailed},
		{"pass without a head", out(t, with("reviewed_head", nil, "review_id", nil)), 0, Error, VerifierFailed},
		{"head mismatch without a head", out(t, with("decision", "MISMATCH", "reason", "HEAD_MISMATCH", "reviewed_head", nil, "review_id", nil)), 4, Error, VerifierFailed},
		{"head without review ID", out(t, with("review_id", nil)), 0, Error, VerifierFailed},
		{"invalid exposing a head", out(t, with("decision", "INVALID", "reason", "SIGNATURE_INVALID")), 3, Error, VerifierFailed},
		{"error exposing a head", out(t, with("decision", "ERROR", "reason", "INPUT_INVALID")), 2, Error, VerifierFailed},
		{"reason of another decision", out(t, with("reason", "HEAD_MISMATCH")), 0, Error, VerifierFailed},
		{"unknown reason", out(t, with("reason", "LGTM")), 0, Error, VerifierFailed},
		{"unknown decision", out(t, with("decision", "GREEN")), 0, Error, VerifierFailed},
		{"superseded from the verifier", out(t, with("decision", "SUPERSEDED", "reason", "HEAD_MOVED")), 4, Error, VerifierFailed},
		{"short head", out(t, with("reviewed_head", "abc123")), 0, Error, VerifierFailed},
		{"uppercase review ID", out(t, with("review_id", strings.Repeat("C", 32))), 0, Error, VerifierFailed},
		{"no checked_at", out(t, with("checked_at", nil)), 0, Error, VerifierFailed},
		{"failed names on a pass", out(t, with("failed_checks", []string{"x"})), 0, Error, VerifierFailed},
		{"check failed without names", out(t, with("decision", "FAIL", "reason", "CHECK_FAILED")), 1, Error, VerifierFailed},
		{"unknown field", out(t, with("verdict", "VERIFIED")), 0, Error, VerifierFailed},
		{"duplicate key", []byte(`{"decision":"FAIL","decision":"PASS","reason":"MATCHED","reviewed_head":"` + headA + `","review_id":"` + rid + `","checked_at":"2026-12-28T09:00:00Z"}`), 0, Error, VerifierFailed},
		{"two objects", append(out(t, pass()), out(t, pass())...), 0, Error, VerifierFailed},
		{"oversized", append(out(t, pass()), []byte(strings.Repeat(" ", MaxResult))...), 0, Error, VerifierFailed},
		{"not JSON", []byte("PASS MATCHED\n"), 0, Error, VerifierFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ParseResult(c.out, c.exit, headA, when)
			if r.Decision != c.want || r.Reason != c.reason {
				t.Fatalf("got %s %s, want %s %s", r.Decision, r.Reason, c.want, c.reason)
			}
			if r.Decision == Error && r.Reason == VerifierFailed && (r.ReviewedHead != "" || r.Exit() != 2) {
				t.Fatalf("a failed parse kept fields or exits %d: %+v", r.Exit(), r)
			}
		})
	}
}

func report(r Result) Report {
	return Report{Result: r, RepoID: "123456", PR: "7", ExpectedHead: headA}
}

func TestSupersede(t *testing.T) {
	pass := report(Result{Decision: Pass, Reason: Matched, ReviewedHead: headA, ReviewID: rid, CheckedAt: when})
	if got := pass.Supersede(); got.Decision != Pass {
		t.Fatalf("not re-read: %s", got.Decision)
	}
	same := pass
	same.CurrentHead = headA
	if got := same.Supersede(); got.Decision != Pass {
		t.Fatalf("unchanged head: %s", got.Decision)
	}
	moved := pass
	moved.CurrentHead = headB
	got := moved.Supersede()
	if got.Decision != Superseded || got.Reason != HeadMoved || got.Prior != Pass || got.Exit() != 4 {
		t.Fatalf("moved head: %+v", got)
	}
	failed := report(Result{Decision: Fail, Reason: CheckFailed, ReviewedHead: headA, ReviewID: rid, FailedChecks: []string{"t"}, CheckedAt: when})
	failed.CurrentHead = headB
	if got := failed.Supersede(); got.Decision != Superseded || got.FailedChecks != nil || got.Prior != Fail {
		t.Fatalf("a failure on an old head: %+v", got)
	}
}

func TestReportValidate(t *testing.T) {
	ok := report(Result{})
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func(*Report){
		"repo ID":      func(r *Report) { r.RepoID = "12a" },
		"zero PR":      func(r *Report) { r.PR = "0" },
		"short head":   func(r *Report) { r.ExpectedHead = "abc" },
		"current head": func(r *Report) { r.CurrentHead = "HEAD" },
		"newline":      func(r *Report) { r.PR = "7\n" },
	} {
		r := ok
		f(&r)
		if r.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMarkdown(t *testing.T) {
	authentic := func(d, reason string) Result {
		return Result{Decision: d, Reason: reason, ReviewedHead: headA, ReviewID: rid, CheckedAt: when}
	}
	bare := func(d, reason string) Result { return Result{Decision: d, Reason: reason, CheckedAt: when} }
	mismatch := authentic(Mismatch, HeadMismatch)
	mismatch.ReviewedHead = headB
	failed := authentic(Fail, CheckFailed)
	failed.FailedChecks = []string{"unit `tests`\n| rm -rf /", "lint"}
	moved := report(authentic(Pass, Matched))
	moved.CurrentHead = headB
	moved = moved.Supersede()
	cases := map[string]Report{
		"pass":       report(authentic(Pass, Matched)),
		"failed":     report(failed),
		"changed":    report(authentic(Fail, TreeChanged)),
		"flagged":    report(authentic(Fail, Flagged)),
		"head":       report(mismatch),
		"policy":     report(authentic(Mismatch, PolicyMismatch)),
		"repo":       report(authentic(Mismatch, RepoMismatch)),
		"unbound":    report(bare(Mismatch, EvidenceIncomplete)),
		"invalid":    report(bare(Invalid, SignatureInvalid)),
		"inputs":     report(bare(Error, InputInvalid)),
		"no proof":   report(bare(Error, NoEvidence)),
		"no access":  report(bare(Error, NoAccess)),
		"crash":      report(bare(Error, VerifierFailed)),
		"superseded": moved,
	}
	for name, rp := range cases {
		md := rp.Markdown()
		for _, want := range []string{"Cubicle review: " + rp.Decision, "**Measured.**", "**Not known.**", "**Next.**", "`" + headA + "`"} {
			if !strings.Contains(md, want) {
				t.Errorf("%s: no %q in\n%s", name, want, md)
			}
		}
		if green := strings.Contains(md, "✅"); green != (rp.Decision == Pass) {
			t.Errorf("%s: green mark %v for %s", name, green, rp.Decision)
		}
	}
	if md := cases["invalid"].Markdown(); strings.Contains(md, "Proof's head") || strings.Contains(md, rid) {
		t.Errorf("invalid proof shows payload fields:\n%s", md)
	}
	if md := cases["head"].Markdown(); !strings.Contains(md, "`"+headB[:12]+"`, not `"+headA[:12]+"`") || !strings.Contains(md, "cubicle attest") {
		t.Errorf("head mismatch:\n%s", md)
	}
	if md := cases["superseded"].Markdown(); !strings.Contains(md, "was PASS") || !strings.Contains(md, "-head "+headB) {
		t.Errorf("superseded:\n%s", md)
	}
	md := cases["failed"].Markdown()
	if !strings.Contains(md, "`unit tests| rm -rf /`, `lint`") || strings.Contains(md, "\n| rm") {
		t.Errorf("check names not confined to one code span:\n%s", md)
	}
	if strings.Contains(cases["pass"].Markdown(), "cubicle attest") || strings.Contains(cases["no proof"].Markdown(), "Advisory") {
		t.Error("attest command on a pass, or advisory note when not asked")
	}
	adv := cases["no proof"]
	adv.Advisory, adv.Label = true, "<img src=x> *Sample* [data](http://x)\n# heading"
	md = adv.Markdown()
	if !strings.Contains(md, "Advisory review") || !strings.Contains(md, "cubicle attest") {
		t.Errorf("no evidence, advisory:\n%s", md)
	}
	first := strings.SplitN(md, "\n", 2)[0]
	if strings.ContainsAny(strings.NewReplacer(`\<`, "", `\>`, "", `\*`, "", `\[`, "", `\]`, "", `\(`, "", `\)`, "", `\#`, "").Replace(first), "<>[]()#") ||
		strings.Count(first, "**") != 2 {
		t.Errorf("label not escaped: %q", first)
	}
}
