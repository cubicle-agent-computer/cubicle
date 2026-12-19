package report

import (
	_ "embed"
	"html/template"
	"io"
	"strings"
	"time"
)

//go:embed review.html
var reviewPage string

var reviewTmpl = template.Must(template.New("review").Funcs(template.FuncMap{
	"md":     inlineCode,
	"id":     ident,
	"when":   when,
	"sig":    label(sigText),
	"rev":    label(revText),
	"checks": label(checksText),
	"outcome": label(map[string]string{
		Improved: "Fixed", Unchanged: "No improvement", Regressed: "Worse", NotComparable: "Not compared",
	}),
}).Parse(reviewPage))

// Distinct wording for a correct signature, a matching revision and passing checks.
var (
	sigText = map[string]string{
		SigValid:      "Correct: both signatures verified against the pinned keys.",
		SigInvalid:    "Not valid: not signed by the pinned keys, or changed after signing.",
		SigNotChecked: "Not checked: the inputs could not be used.",
	}
	revText = map[string]string{
		RevSame:      "Matches the head you asked about.",
		RevDifferent: "Is for a different commit.",
		RevUnknown:   "Unknown: the proof names no usable commit.",
	}
	checksText = map[string]string{
		ChecksPassed:            "All approved checks passed on this commit.",
		ChecksFailed:            "At least one approved check failed.",
		ChecksPassedPrevious:    "They passed, but on an earlier commit.",
		ChecksPassedNotAccepted: "They exited 0, but the run is not accepted (see above).",
		ChecksUnknown:           "Unknown.",
	}
)

// HTML writes the local review page: one self-contained file with inline CSS, no scripts and
// no network requests (its Content-Security-Policy forbids them).
func HTML(w io.Writer, r Report) error { return reviewTmpl.Execute(w, r) }

func label(m map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return k
	}
}

// inlineCode escapes text and renders `quoted` parts as <code>, the way the PR summary does.
func inlineCode(s string) template.HTML {
	parts := strings.Split(s, "`")
	var b strings.Builder
	for i, p := range parts {
		if i%2 == 1 && i < len(parts)-1 {
			b.WriteString("<code>" + template.HTMLEscapeString(p) + "</code>")
		} else {
			if i%2 == 1 {
				b.WriteString("`")
			}
			b.WriteString(template.HTMLEscapeString(p))
		}
	}
	return template.HTML(b.String())
}

// ident shows a long identifier shortened, with the full value one keypress away.
func ident(s string) template.HTML {
	e := template.HTMLEscapeString(s)
	if len(s) <= 16 {
		return template.HTML("<code>" + e + "</code>")
	}
	return template.HTML(`<details class="id"><summary><code>` + template.HTMLEscapeString(s[:12]) + `…</code></summary><code>` + e + `</code></details>`)
}

func when(v any) string {
	switch t := v.(type) {
	case time.Time:
		return t.UTC().Format("2006-01-02 15:04:05")
	case *time.Time:
		if t != nil {
			return t.UTC().Format("2006-01-02 15:04:05")
		}
	}
	return Unavailable
}
