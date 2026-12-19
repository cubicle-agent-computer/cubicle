package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

const policy = `{"version": 1, "workdir": "/workspace", "checks": [{"name": "visible", "run": "python3 -B -m unittest -q test_pages"}]}`

// fixture is a reviewer's real inputs: a Git store, pinned keys, the policy, a signed proof for
// the head, and the review instance's audit log.
type fixture struct {
	dir, store, head, pub, policy, proof, log string
	keys                                      receipt.Keys
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.invalid", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newFixture(t *testing.T, exitCode int) fixture {
	t.Helper()
	d := t.TempDir()
	f := fixture{dir: d, store: filepath.Join(d, "repo", ".git"), pub: filepath.Join(d, "pinned.pem"),
		policy: filepath.Join(d, "policy.json"), proof: filepath.Join(d, "proof.json")}
	repo := filepath.Join(d, "repo")
	os.MkdirAll(repo, 0o755)
	git(t, repo, "init", "-q")
	os.WriteFile(filepath.Join(repo, "pages.py"), []byte("def next_token(page):\n    return page[-1] if page else None\n"), 0o644)
	git(t, repo, "add", "-A")
	git(t, repo, "commit", "-q", "-m", "B")
	f.head = git(t, repo, "rev-parse", "HEAD")

	var err error
	if f.keys.EC, err = receipt.LoadOrCreateKey(filepath.Join(d, "k.pem")); err != nil {
		t.Fatal(err)
	}
	if f.keys.PQ, err = receipt.LoadOrCreatePQKey(filepath.Join(d, "k-mldsa.pem")); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(f.pub, receipt.PublicPEM(f.keys.Public()), 0o644)
	os.WriteFile(f.policy, []byte(policy), 0o644)
	subj, _, err := reviewcheck.Expect(context.Background(), f.store, f.head, "123456", 7, strings.Repeat("d", 32))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(policy))
	rec, err := audit.NewRecorder(filepath.Join(d, "audit"))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Now().UTC()
	evs, err := rec.Record("rev-1",
		audit.Event{Type: "session_start", Time: t0, Mode: "none"},
		audit.Event{Type: "acceptance", Time: t0.Add(time.Second), Manifest: hex.EncodeToString(sum[:]), Version: 1,
			Tree: subj.FilesSHA256, TreeAfter: subj.FilesSHA256, Subject: &subj,
			Results: []audit.CheckResult{{Name: "visible", Command: "python3 -B -m unittest -q test_pages", ExitCode: exitCode}}})
	if err != nil {
		t.Fatal(err)
	}
	f.log = rec.Path("rev-1")
	env, err := receipt.Sign(receipt.Build(evs, ""), f.keys)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(env)
	os.WriteFile(f.proof, b, 0o644)
	return f
}

func (f fixture) args(out string, extra ...string) []string {
	a := []string{"-git", f.store, "-head", f.head, "-repo-id", "123456", "-pr", "7", "-review-id", strings.Repeat("d", 32),
		"-manifest", f.policy, "-pub", f.pub, "-out", out}
	return append(append(a, extra...), f.proof)
}

func call(args ...string) (int, string) {
	var o, e bytes.Buffer
	code := run(args, &o, &e)
	return code, o.String() + e.String()
}

func TestReportPrivateOutput(t *testing.T) {
	f := newFixture(t, 0)
	out := filepath.Join(f.dir, "review.html")
	code, msg := call(f.args(out, "-replay", f.log)...)
	if code != 0 || !strings.Contains(msg, "PASS MATCHED") {
		t.Fatalf("exit %d: %s", code, msg)
	}
	st, _ := os.Stat(out)
	page, _ := os.ReadFile(out)
	if st.Mode().Perm() != 0o600 || !strings.Contains(string(page), `id="decision">PASS<`) || !strings.Contains(string(page), `href="review.replay.html"`) {
		t.Fatalf("mode %v or content", st.Mode())
	}
	if st, err := os.Stat(filepath.Join(f.dir, "review.replay.html")); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("replay: %v", err)
	}

	// an existing report is kept unless -replace
	os.WriteFile(out, []byte("keep me"), 0o600)
	if code, msg := call(f.args(out)...); code != 2 || !strings.Contains(msg, "exists") {
		t.Fatalf("overwrote without -replace: %d %s", code, msg)
	}
	if b, _ := os.ReadFile(out); string(b) != "keep me" {
		t.Fatal("existing file changed")
	}
	link := filepath.Join(f.dir, "link.html")
	os.Symlink(filepath.Join(f.dir, "elsewhere"), link)
	if code, _ := call(f.args(link)...); code != 2 {
		t.Fatal("followed a link")
	}
	if _, err := os.Lstat(filepath.Join(f.dir, "elsewhere")); err == nil {
		t.Fatal("wrote through a link")
	}
	if code, _ := call(f.args(out, "-replace", "-format", "json")...); code != 0 {
		t.Fatal("-replace failed")
	}
	var r struct{ Decision, Schema string }
	b, _ := os.ReadFile(out)
	if json.Unmarshal(b, &r) != nil || r.Decision != "PASS" || r.Schema != "cubicle.review-report/v1" {
		t.Fatalf("json: %s", b)
	}
}

func TestReportDecisionsAndReplayChecks(t *testing.T) {
	f := newFixture(t, 1)
	out := filepath.Join(f.dir, "r.html")
	if code, msg := call(f.args(out)...); code != 1 || !strings.Contains(msg, "FAIL CHECK_FAILED") {
		t.Fatalf("failed check: %d %s", code, msg)
	}

	// a log for another sandbox, or with a broken chain, is not linked; the report still is
	other := filepath.Join(f.dir, "other.jsonl")
	b, _ := os.ReadFile(f.log)
	os.WriteFile(other, bytes.ReplaceAll(b, []byte(`"rev-1"`), []byte(`"rev-2"`)), 0o600)
	for _, log := range []string{other, filepath.Join(f.dir, "missing.jsonl")} {
		out := filepath.Join(f.dir, filepath.Base(log)+".html")
		code, _ := call(f.args(out, "-replay", log)...)
		page, _ := os.ReadFile(out)
		if code != 1 || !strings.Contains(string(page), "The local replay is not linked") || strings.Contains(string(page), "<a href") {
			t.Fatalf("%s: exit %d", log, code)
		}
	}

	// a tampered proof: exit 3, and nothing from it on the page
	p, _ := os.ReadFile(f.proof)
	var env map[string]any
	json.Unmarshal(p, &env)
	s := env["payload"].(string)
	env["payload"] = s[:20] + map[bool]string{true: "B", false: "A"}[s[20] == 'A'] + s[21:]
	p, _ = json.Marshal(env)
	os.WriteFile(f.proof, p, 0o644)
	out = filepath.Join(f.dir, "forged.html")
	code, _ := call(f.args(out, "-replay", f.log)...)
	page, _ := os.ReadFile(out)
	if code != 3 || strings.Contains(string(page), "visible") || strings.Contains(string(page), "rev-1") {
		t.Fatalf("forged proof: exit %d", code)
	}

	// a head the store doesn't have: ERROR, still a report
	g := newFixture(t, 0)
	missing := strings.Repeat("0", 40)
	a := g.args(filepath.Join(g.dir, "e.html"))
	for i := range a {
		if a[i] == g.head {
			a[i] = missing
		}
	}
	if code, _ := call(a...); code != 2 {
		t.Fatalf("unknown head: exit %d", code)
	}
}

func TestPublicDemoBoundary(t *testing.T) {
	d := t.TempDir()
	out := filepath.Join(d, "demo.html")
	if code, msg := call("-public-demo", "-out", out); code != 0 || !strings.Contains(msg, "synthetic") {
		t.Fatalf("demo: %d %s", code, msg)
	}
	a, _ := os.ReadFile(out)
	if code, _ := call("-public-demo", "-out", out, "-replace"); code != 0 {
		t.Fatal("demo -replace")
	}
	b, _ := os.ReadFile(out)
	if !bytes.Equal(a, b) || !strings.Contains(string(a), "Synthetic example") {
		t.Fatal("demo not reproducible")
	}
	f := newFixture(t, 0)
	for _, args := range [][]string{
		{"-public-demo", "-out", filepath.Join(d, "x.html"), f.proof},
		{"-public-demo", "-out", filepath.Join(d, "y.html"), "-pub", f.pub},
		{"-public-demo", "-out", filepath.Join(d, "z.html"), "-git", f.store},
		{"-public-demo"},
		{"-out", filepath.Join(d, "w.html")},
	} {
		if code, _ := call(args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(d, "[wxyz].html")); len(m) != 0 {
		t.Fatalf("wrote %v", m)
	}
}
