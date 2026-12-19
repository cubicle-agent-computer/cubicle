package binding

import (
	"errors"
	"strings"
	"testing"
)

func TestPRCaseCollision(t *testing.T) {
	for _, pair := range [][2]string{{"Docs", "docs/index.txt"}, {"Σ.txt", "ς.txt"}} {
		if !strings.EqualFold(pair[0], strings.Split(pair[1], "/")[0]) {
			t.Fatal("bad fixture")
		}
		d, _ := newRepo(t)
		for _, name := range pair {
			write(t, d, name, []byte("abc"), 0644)
		}
		git(t, d, "add", "-A")
		git(t, d, "commit", "-q", "-m", "ambiguous")
		if _, err := export(t, d, git(t, d, "rev-parse", "HEAD")); err == nil {
			t.Errorf("accepted case collision %v", pair)
		}
	}
}

// The review input validator applies the same folding as the Git exporter, to whole paths
// and to directory prefixes, and the digest still hashes the paths' own bytes.
func TestPRCaseCollisionFiles(t *testing.T) {
	for _, fs := range [][]File{
		{{"Docs", nil}, {"docs/index.txt", nil}},
		{{"docs/index.txt", nil}, {"Docs", nil}}, // not in byte order either way: check the fold, not the order
		{{"Σ.txt", nil}, {"ς.txt", nil}},
		{{"Σ/a", nil}, {"ς", nil}},
	} {
		if fs[0].Path > fs[1].Path {
			fs[0], fs[1] = fs[1], fs[0]
		}
		err := CheckFiles(fs, PilotLimits)
		var u *UnsupportedError
		if !errors.As(err, &u) || !strings.Contains(u.Reason, "only in case") {
			t.Errorf("%s, %s: got %v, want a case collision", fs[0].Path, fs[1].Path, err)
		}
	}
	if err := CheckFiles([]File{{"a", nil}, {"a/b", nil}}, PilotLimits); err == nil || !strings.Contains(err.Error(), "both a file and a directory") {
		t.Errorf("exact file/directory collision: %v", err)
	}
	for _, ok := range [][]File{{{"docs", nil}, {"docsx/a", nil}}, {{"σ.txt", nil}, {"τ.txt", nil}}} {
		if err := CheckFiles(ok, PilotLimits); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	a, _ := FilesDigest([]File{{"Σ.txt", []byte("abc")}})
	b, _ := FilesDigest([]File{{"σ.txt", []byte("abc")}})
	if a == b {
		t.Error("the digest folded the path: it must hash the original bytes")
	}
}
