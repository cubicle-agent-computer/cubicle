package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// summary refuses identifiers it would print, before reading anything or writing outputs.
func TestSummaryRefusesBadInputs(t *testing.T) {
	head := strings.Repeat("a", 40)
	dir := t.TempDir()
	res := filepath.Join(dir, "result.json")
	os.WriteFile(res, []byte(`{"decision":"PASS","reason":"MATCHED","reviewed_head":"`+head+`","review_id":"`+strings.Repeat("c", 32)+`","checked_at":"2026-12-28T09:00:00Z"}`), 0o600)
	good := []string{"-repo-id", "123456", "-pr", "7", "-head", head}
	for name, args := range map[string][]string{
		"head":         {"-repo-id", "123456", "-pr", "7", "-head", "main", "-unavailable", "missing"},
		"pr":           {"-repo-id", "123456", "-pr", "7; rm -rf /", "-head", head, "-unavailable", "missing"},
		"repo ID":      {"-repo-id", "acme", "-pr", "7", "-head", head, "-unavailable", "missing"},
		"current head": append(append([]string{}, good...), "-current-head", "HEAD", "-unavailable", "missing"),
		"both sources": append(append([]string{}, good...), "-unavailable", "missing", "-exit", "0", res),
		"no source":    good,
		"bad reason":   append(append([]string{}, good...), "-unavailable", "gone"),
	} {
		out := filepath.Join(dir, name+".env")
		if got := summary(append(append([]string{}, args...), "-outputs", out)); got != 2 {
			t.Errorf("%s: exit %d, want 2", name, got)
		}
		if _, err := os.Stat(out); err == nil {
			t.Errorf("%s: wrote outputs", name)
		}
	}
	out := filepath.Join(dir, "pass.env")
	if got := summary(append(append([]string{}, good...), "-outputs", out, "-exit", "0", res)); got != 0 {
		t.Fatalf("pass: exit %d", got)
	}
	if b, _ := os.ReadFile(out); string(b) != "decision=PASS\nreason=MATCHED\nreviewed-head="+head+"\n" {
		t.Fatalf("outputs: %q", b)
	}
}
