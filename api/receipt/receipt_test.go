package receipt

import (
	"strings"
	"testing"
	"time"

	"github.com/DattDixit/cubicle/api/audit"
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func ex(sec int, cmd string, code int) audit.Event {
	return audit.Event{Type: "exec", Time: t0.Add(time.Duration(sec) * time.Second), Command: cmd, ExitCode: &code, DurationMs: 500, Sandbox: "s"}
}
func file(sec int, path string) audit.Event {
	return audit.Event{Type: "file", Time: t0.Add(time.Duration(sec) * time.Second), Path: path, Change: "modified", Sandbox: "s"}
}

// Golden cases: known sessions must give known verdicts.
func TestVerdicts(t *testing.T) {
	cases := []struct {
		name  string
		evs   []audit.Event
		claim string
		want  string
	}{
		{"edit then passing test", []audit.Event{file(1, "a.py"), ex(2, "python3 -m pytest -q", 0)}, "", Verified},
		{"stale green", []audit.Event{file(1, "a.py"), ex(2, "pytest", 0), file(5, "a.py")}, "", Unverified},
		{"no checks", []audit.Event{file(1, "a.py"), ex(2, "python3 a.py", 0)}, "", Unverified},
		{"final check fails", []audit.Event{file(1, "a.py"), ex(2, "go test ./...", 1)}, "", Flagged},
		{"lint fails after tests pass", []audit.Event{file(1, "a.py"), ex(2, "pytest", 0), ex(3, "ruff check .", 1)}, "", Flagged},
		{"fixed after failure", []audit.Event{ex(1, "pytest", 1), file(3, "a.py"), ex(4, "pytest", 0)}, "", Verified},
		{"claim contradicts stale green", []audit.Event{ex(1, "npm test", 0), file(4, "x.js")}, "All tests pass", Flagged},
		{"claim matches", []audit.Event{file(1, "x.js"), ex(2, "npm test", 0)}, "All tests pass", Verified},
		{"pycache after test is not an edit", []audit.Event{file(1, "a.py"), ex(2, "pytest", 0), file(9, "/tmp/app/__pycache__/a.cpython-312.pyc")}, "", Verified},
		{"cd && unittest", []audit.Event{file(1, "t.py"), ex(2, "cd /tmp/app && python3 -m unittest -v", 0)}, "", Verified},
	}
	for _, c := range cases {
		if got := Build(c.evs, c.claim).Verdict; got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestNetwork(t *testing.T) {
	evs := []audit.Event{
		{Type: "session_start", Mode: "enforce"},
		file(1, "a.py"), ex(2, "pytest", 0),
		{Type: "network", Host: "pypi.org", Port: 443, Decision: "allowed", BytesDown: 100},
		{Type: "network", Host: "pypi.org", Port: 443, Decision: "allowed", BytesDown: 50},
	}
	r := Build(evs, "")
	if r.Verdict != Verified || len(r.Network.Allowed) != 1 || r.Network.Allowed[0].Bytes != 150 {
		t.Fatalf("allowed traffic only: %s %+v", r.Verdict, r.Network)
	}
	evs = append(evs, audit.Event{Type: "network", Host: "45.33.1.1", Port: 443, Decision: "blocked", Reason: "not on the allowlist"})
	r = Build(evs, "")
	if r.Verdict != Flagged || len(r.Network.Blocked) != 1 {
		t.Fatalf("blocked attempt should flag: %s %+v", r.Verdict, r.Network)
	}
	if !strings.Contains(r.Text(), "✗ 45.33.1.1:443") {
		t.Fatalf("text missing blocked host:\n%s", r.Text())
	}
}

func TestSecretsRevokeConfig(t *testing.T) {
	evs := []audit.Event{
		{Type: "session_start", Mode: "enforce", Secrets: []string{"GH_TOKEN@api.github.com", "NPM_TOKEN@registry.npmjs.org"}},
		file(1, "a.py"), ex(2, "pytest", 0),
		{Type: "network", Host: "api.github.com", Port: 443, Decision: "allowed", Secrets: []string{"GH_TOKEN"},
			TLS: "intercepted; client X25519; upstream X25519MLKEM768"},
		{Type: "revoke", Time: t0.Add(9 * time.Second), DurationMs: 12, RevokeKillMs: 140, Closed: 2},
	}
	r := Build(evs, "")
	if r.Verdict != Verified || len(r.Secrets) != 2 || r.Secrets[0].Uses != 1 || r.Secrets[1].Uses != 0 || r.Revoke == nil {
		t.Fatalf("receipt: %s %+v %+v", r.Verdict, r.Secrets, r.Revoke)
	}
	txt := r.Text()
	for _, want := range []string{"GH_TOKEN@api.github.com used in 1 request", "client X25519, upstream X25519MLKEM768", "REVOKED", "cut in 12 ms"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text missing %q:\n%s", want, txt)
		}
	}
	for _, p := range []string{"/w/.claude/settings.json", "/w/AGENTS.md", "/w/.github/workflows/ci.yml", "/w/.mcp.json"} {
		if r := Build(append(evs, file(1, p)), ""); r.Verdict != Flagged {
			t.Errorf("%s: config edit should flag, got %s", p, r.Verdict)
		}
	}
	if r := Build(append(evs, file(1, "/w/docs/claude.md")), ""); r.Verdict != Verified {
		t.Errorf("ordinary file flagged: %v", r.Reasons)
	}
}

func TestIsCheckNegatives(t *testing.T) {
	for _, cmd := range []string{"python3 app.py", "echo pytest-like", "cat tsconfig.json", "ls test"} {
		if IsCheck(cmd) {
			t.Errorf("%q should not count as a check", cmd)
		}
	}
}
