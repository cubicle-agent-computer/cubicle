package compare

import "testing"

func TestPRBlankManifest(t *testing.T) {
	r := named([]string{"check"}, 0)
	r.Acceptance.Manifest = ""
	if len(CompareWith(r, r, Options{RequireAcceptance: true}).Regressions) == 0 {
		t.Error("strict comparison accepted absent digests")
	}
}
