package report

import (
	"embed"
	"fmt"
	"html/template"
	"io"

	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

// The public demonstration reads only the synthetic examples packaged here. Their JSON is
// what Build produces for the Spec I fixture (model_test.go keeps them in step), and it goes
// through Public, so no text from a proof or from the reviewer reaches the page.
//
//go:embed examples/*.json
var examples embed.FS

// DemoStates is the order of the public page.
var DemoStates = []string{"pass", "failed-check", "old-revision", "unknown-evidence", "invalid-signature"}

// PublicView is the allowlisted projection: enums checked against known values, counts, and
// fixed text chosen by the reason. Nothing in it is copied from a proof, a policy or a log.
type PublicView struct {
	Title                       string
	Decision, Reason            string
	Signature, Revision, Checks string
	Means, Next                 string
	Passed, Failed              int
	Rows                        []PublicCheck
}

type PublicCheck struct{ Label, Result string }

var publicText = map[string][3]string{ // title, what it means, next action
	reviewcheck.Matched:            {"Checks passed on the reviewed commit", "The approved checks passed on exactly the commit under review.", "Review the diff as usual. A new push needs a new review."},
	reviewcheck.CheckFailed:        {"An approved check failed", "An approved check failed on the commit under review.", "Fix the failure, push, and request a new review."},
	reviewcheck.HeadMismatch:       {"Proof for an earlier commit", "The proof is authentic, but it is for an earlier commit than the one under review.", "Request a review of the current head."},
	reviewcheck.EvidenceIncomplete: {"Incomplete evidence", "The proof is authentic but incomplete, so it proves nothing about this commit.", "Request a new review."},
	reviewcheck.SignatureInvalid:   {"Signature does not verify", "The proof's signatures do not verify against the pinned keys. Its contents are not shown.", "Do not use it. Ask for a new review."},
}

var enums = map[string]map[string]bool{
	"signature": {SigValid: true, SigInvalid: true, SigNotChecked: true},
	"revision":  {RevSame: true, RevDifferent: true, RevUnknown: true},
	"checks":    {ChecksPassed: true, ChecksFailed: true, ChecksPassedPrevious: true, ChecksPassedNotAccepted: true, ChecksUnknown: true},
	"decision":  {reviewcheck.Pass: true, reviewcheck.Fail: true, reviewcheck.Mismatch: true, reviewcheck.Invalid: true},
}

// Public projects a report for publication. It refuses anything outside the allowlist rather
// than passing it through.
func Public(r Report) (PublicView, error) {
	text, ok := publicText[r.Reason]
	for k, v := range map[string]string{"signature": r.Signature, "revision": r.Revision, "checks": r.Checks, "decision": r.Decision} {
		if !enums[k][v] {
			return PublicView{}, fmt.Errorf("public report: %s is not an approved value", k)
		}
	}
	if !ok || !r.Example {
		return PublicView{}, fmt.Errorf("public report: only packaged synthetic examples with an approved reason can be published")
	}
	v := PublicView{Title: text[0], Decision: r.Decision, Reason: r.Reason, Signature: r.Signature, Revision: r.Revision,
		Checks: r.Checks, Means: text[1], Next: text[2]}
	if r.Checks == ChecksUnknown || r.Checks == ChecksPassedNotAccepted {
		return v, nil // results the decision doesn't vouch for are not counted in public
	}
	for i, c := range r.CheckList {
		res := "passed"
		if c.ExitCode != 0 {
			res, v.Failed = "failed", v.Failed+1
		} else {
			v.Passed++
		}
		v.Rows = append(v.Rows, PublicCheck{Label: fmt.Sprintf("Check %d", i+1), Result: res})
	}
	return v, nil
}

// Demo loads the packaged examples in DemoStates order and projects them.
func Demo() ([]PublicView, error) {
	var out []PublicView
	for _, name := range DemoStates {
		b, err := examples.ReadFile("examples/" + name + ".json")
		if err != nil {
			return nil, err
		}
		var r Report
		if err := reviewcheck.StrictDecode(b, &r); err != nil {
			return nil, fmt.Errorf("examples/%s.json: %w", name, err)
		}
		v, err := Public(r)
		if err != nil {
			return nil, fmt.Errorf("examples/%s.json: %w", name, err)
		}
		out = append(out, v)
	}
	return out, nil
}

//go:embed public.html
var publicPage string

var publicTmpl = template.Must(template.New("public").Funcs(template.FuncMap{
	"sig": label(sigText), "rev": label(revText), "checks": label(checksText),
}).Parse(publicPage))

// PublicHTML writes the public demonstration page.
func PublicHTML(w io.Writer, views []PublicView) error { return publicTmpl.Execute(w, views) }
