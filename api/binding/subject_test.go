package binding

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const vectors = "../../testdata/binding/subject"

func TestSubjectVectors(t *testing.T) {
	names, _ := filepath.Glob(filepath.Join(vectors, "*.json"))
	if len(names) < 20 {
		t.Fatalf("expected the committed vectors, found %d", len(names))
	}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParseSubject(b)
		valid := strings.HasPrefix(filepath.Base(n), "valid")
		if valid && err != nil {
			t.Errorf("%s: %v", filepath.Base(n), err)
		}
		if !valid && err == nil {
			t.Errorf("%s: accepted", filepath.Base(n))
		}
	}
}

func TestSubjectRoundTrip(t *testing.T) {
	b, _ := os.ReadFile(filepath.Join(vectors, "valid.json"))
	s, err := ParseSubject(b)
	if err != nil {
		t.Fatal(err)
	}
	if s.RepoID != "12345678" || s.PR != 42 || s.ReviewID != "1234567890abcdef1234567890abcdef" {
		t.Fatalf("%+v", s)
	}
	out, _ := json.Marshal(s)
	s2, err := ParseSubject(out)
	if err != nil || s2 != s {
		t.Fatalf("round trip: %v %+v", err, s2)
	}
	// The JSON keys are the contract in appendix A, in that order.
	want := `{"format":"cubicle.pr/v1","repo_id":"12345678","pr":42,"head":"1111111111111111111111111111111111111111",` +
		`"git_tree":"2222222222222222222222222222222222222222","files_sha256":"f20beaa7a501e2db9742472ba9b3bbb4c95913a6046239bc6730120df15488d1",` +
		`"review_id":"1234567890abcdef1234567890abcdef"}`
	if string(out) != want {
		t.Fatalf("serialized as\n%s\nwant\n%s", out, want)
	}
}

func TestNewReviewID(t *testing.T) {
	a, err := NewReviewID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewReviewID()
	if a == b || validHex(a, 32) != nil {
		t.Fatalf("review IDs %q %q", a, b)
	}
}
