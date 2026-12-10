package compare

import (
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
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
