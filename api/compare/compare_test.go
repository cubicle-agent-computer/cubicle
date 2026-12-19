package compare

import (
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

func acc(codes ...int) receipt.Receipt {
	r := receipt.Receipt{Verdict: receipt.Verified, Acceptance: &receipt.Acceptance{Manifest: "aaaaaaaaaaaaaaaa"}}
	for i, c := range codes {
		r.Acceptance.Results = append(r.Acceptance.Results, audit.CheckResult{Name: []string{"tests", "lint"}[i], ExitCode: c})
		if c != 0 {
			r.Verdict = receipt.Flagged
		}
	}
	return r
}

func TestCompare(t *testing.T) {
	if res := Compare(acc(0, 0), acc(0, 0)); len(res.Regressions) != 0 {
		t.Fatalf("same: %v", res.Regressions)
	}
	res := Compare(acc(0, 0), acc(0, 1))
	if len(res.Regressions) != 2 || !strings.Contains(res.Text(), "lint") || !strings.Contains(res.Text(), "REGRESSION") {
		t.Fatalf("regression:\n%s", res.Text())
	}
	if res := Compare(acc(1, 0), acc(0, 0)); len(res.Regressions) != 0 || !strings.Contains(res.Text(), "fixed") {
		t.Fatalf("improvement:\n%s", res.Text())
	}
	other := acc(0, 0)
	other.Acceptance.Manifest = "bbbbbbbbbbbbbbbb"
	if res := Compare(acc(0, 0), other); len(res.Regressions) != 1 {
		t.Fatalf("different manifests should not compare: %v", res.Regressions)
	}
}

func named(names []string, codes ...int) receipt.Receipt {
	r := receipt.Receipt{Verdict: receipt.Verified, Acceptance: &receipt.Acceptance{Manifest: "aaaaaaaaaaaaaaaa"}}
	for i, c := range codes {
		r.Acceptance.Results = append(r.Acceptance.Results, audit.CheckResult{Name: names[i], ExitCode: c})
		if c != 0 {
			r.Verdict = receipt.Flagged
		}
	}
	return r
}

func TestCompareEvidence(t *testing.T) {
	two := []string{"tests", "lint"}
	none := receipt.Receipt{Verdict: receipt.Verified}
	short := acc(0, 0)
	short.Acceptance.Manifest = "abc" // must not panic on a short digest
	for _, tc := range []struct {
		name       string
		base, cand receipt.Receipt
		opts       Options
		regress    int    // number of regressions; 0 means comparable and no regression
		want       string // must appear in Text
		obs        bool
	}{
		{"same manifest", acc(0, 0), acc(0, 0), Options{}, 0, "No regressions", false},
		{"changed manifest", acc(0, 0), short, Options{}, 1, "different manifests", false},
		{"only baseline has acceptance", acc(0, 0), none, Options{}, 1, "only one run has an acceptance manifest", false},
		{"only candidate has acceptance", none, acc(0, 0), Options{}, 1, "only one run has an acceptance manifest", false},
		{"no acceptance, default", none, none, Options{}, 0, "observational", true},
		{"no acceptance, required", none, none, Options{RequireAcceptance: true}, 1, "neither run has an acceptance manifest", true},
		{"one side missing, required", acc(0, 0), none, Options{RequireAcceptance: true}, 1, "only one run", false},
		{"missing named result", acc(0, 0), acc(0), Options{}, 1, "MISSING", false},
		{"added result", acc(0), acc(0, 0), Options{}, 1, "ADDED", false},
		{"duplicate name in candidate", acc(0, 0), named([]string{"tests", "tests", "lint"}, 0, 0, 0), Options{}, 1, `more than one result for check "tests"`, false},
		{"duplicate name in baseline", named([]string{"lint", "tests", "lint"}, 0, 0, 0), acc(0, 0), Options{}, 1, "baseline has more than one", false},
		{"failed to passing", acc(1, 1), acc(0, 0), Options{}, 0, "fixed", false},
		{"both fail, no regression is not a pass", acc(1, 1), acc(1, 1), Options{}, 0, "no regression is not a pass", false},
		{"renamed check", named(two, 0, 0), named([]string{"tests", "typecheck"}, 0, 0), Options{}, 2, "typecheck", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := CompareWith(tc.base, tc.cand, tc.opts)
			text := res.Text()
			if len(res.Regressions) != tc.regress || !strings.Contains(text, tc.want) || res.Observational != tc.obs {
				t.Fatalf("regressions=%d (want %d) observational=%v (want %v), want %q in:\n%s",
					len(res.Regressions), tc.regress, res.Observational, tc.obs, tc.want, text)
			}
		})
	}
}

// P1 exit criterion: a baseline with two passing checks can't become a passing release
// comparison against a candidate with one result missing, even if that result passed.
func TestLostCheckBlocksRelease(t *testing.T) {
	res := CompareWith(acc(0, 0), acc(0), Options{RequireAcceptance: true})
	if len(res.Regressions) == 0 {
		t.Fatalf("lost check compared clean:\n%s", res.Text())
	}
}

// Rows are stable: baseline order first, then checks only the candidate has.
func TestCompareStableOrder(t *testing.T) {
	res := Compare(named([]string{"b", "a"}, 0, 0), named([]string{"c", "a", "b"}, 0, 0, 0))
	var got []string
	for _, r := range res.Rows {
		if strings.HasPrefix(r.What, "  ") {
			got = append(got, strings.TrimSpace(r.What))
		}
	}
	if strings.Join(got, ",") != "b,a,c" {
		t.Fatalf("order %v", got)
	}
}

// Two runs of the same policy on different revisions or review requests stay comparable:
// the subject is not part of the policy fingerprint.
func TestSubjectDoesNotSplitPolicy(t *testing.T) {
	a, b := acc(0, 0), acc(0, 0)
	a.Acceptance.Subject = &binding.Subject{Format: binding.Format, RepoID: "1", PR: 1, ReviewID: strings.Repeat("a", 32)}
	b.Acceptance.Subject = &binding.Subject{Format: binding.Format, RepoID: "1", PR: 2, ReviewID: strings.Repeat("b", 32)}
	if res := CompareWith(a, b, Options{RequireAcceptance: true}); len(res.Regressions) != 0 {
		t.Fatalf("different subjects, same policy: %v", res.Regressions)
	}
}

// Review finding 6: two acceptance runs with no manifest digest are not comparable, even
// with matching passing results.
func TestEmptyManifestDigestsAreNotComparable(t *testing.T) {
	for _, m := range [][2]string{{"", ""}, {"", "aaaaaaaaaaaaaaaa"}, {"aaaaaaaaaaaaaaaa", " "}} {
		a, b := acc(0, 0), acc(0, 0)
		a.Acceptance.Manifest, b.Acceptance.Manifest = m[0], m[1]
		for _, o := range []Options{{}, {RequireAcceptance: true}} {
			if res := CompareWith(a, b, o); len(res.Regressions) == 0 {
				t.Errorf("manifests %q/%q, %+v: no regression", m[0], m[1], o)
			}
		}
	}
}
