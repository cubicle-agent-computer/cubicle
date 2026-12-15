package binding

import (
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
