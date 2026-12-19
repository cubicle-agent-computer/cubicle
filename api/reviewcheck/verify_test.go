package reviewcheck

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
)

const policy = `{"version": 1, "workdir": "/workspace", "checks": [
  {"name": "visible", "run": "python3 -B -m unittest -q test_pages"},
  {"name": "empty", "run": "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}]}
`

func keys(t *testing.T) receipt.Keys {
	t.Helper()
	dir := t.TempDir()
	ec, err := receipt.LoadOrCreateKey(filepath.Join(dir, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pq, err := receipt.LoadOrCreatePQKey(filepath.Join(dir, "k-mldsa.pem"))
	if err != nil {
		t.Fatal(err)
	}
	return receipt.Keys{EC: ec, PQ: pq}
}

var subject = binding.Subject{Format: binding.Format, RepoID: "123456", PR: 7, Head: strings.Repeat("a", 40),
	GitTree: strings.Repeat("b", 40), FilesSHA256: strings.Repeat("c", 64), ReviewID: strings.Repeat("d", 32)}

// run is one review record: what the review instance writes. Tweak it per case.
type run struct {
	subject      *binding.Subject
	manifest     string
	tree, after  string
	results      []audit.CheckResult
	extra        []audit.Event // e.g. a gap, a file change, a blocked connection
	noAcceptance bool
	acceptanceAt time.Time
}

func good() run {
	s := subject
	sum := sha256.Sum256([]byte(policy))
	return run{subject: &s, manifest: hex.EncodeToString(sum[:]), tree: subject.FilesSHA256, after: subject.FilesSHA256,
		results: []audit.CheckResult{
			{Name: "visible", Command: "python3 -B -m unittest -q test_pages"},
			{Name: "empty", Command: "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}}}
}

func (r run) sign(t *testing.T, k receipt.Keys) []byte {
	t.Helper()
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	at := t0.Add(time.Second)
	if !r.acceptanceAt.IsZero() {
		at = r.acceptanceAt
	}
	evs := []audit.Event{{Sandbox: "rev-1", Type: "session_start", Time: t0, Mode: "none"}}
	evs = append(evs, r.extra...)
	if !r.noAcceptance {
		evs = append(evs, audit.Event{Sandbox: "rev-1", Type: "acceptance", Time: at, Manifest: r.manifest, Version: 1,
			Tree: r.tree, TreeAfter: r.after, Results: r.results, Subject: r.subject})
	}
	env, err := receipt.Sign(receipt.Build(evs, ""), k)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(env)
	return b
}

func TestEvaluateStrict(t *testing.T) {
	k := keys(t)
	pub := k.Public()
	other := keys(t).Public()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	with := func(fn func(r *run)) run { r := good(); fn(&r); return r }
	sj := func(fn func(s *binding.Subject)) run {
		r := good()
		s := *r.subject
		fn(&s)
		r.subject = &s
		return r
	}
	tamper := func(b []byte) []byte {
		var env receipt.Envelope
		json.Unmarshal(b, &env)
		body, _ := base64.StdEncoding.DecodeString(env.Payload)
		changed := strings.Replace(string(body), `"exit_code":1`, `"exit_code":0`, 1)
		if changed == string(body) {
			t.Fatal("tamper: nothing to change")
		}
		env.Payload = base64.StdEncoding.EncodeToString([]byte(changed))
		out, _ := json.Marshal(env)
		return out
	}
	failing := with(func(r *run) { r.results[1].ExitCode = 1 })
	cases := []struct {
		name     string
		proof    any // a run to sign, or raw bytes
		pub      receipt.PublicKeys
		expected binding.Subject
		policy   string
		decision string
		reason   string
	}{
		{"pass", good().sign(t, k), pub, subject, policy, Pass, Matched},
		{"failed check", failing.sign(t, k), pub, subject, policy, Fail, CheckFailed},
		{"tree changed", with(func(r *run) { r.after = strings.Repeat("e", 64) }), pub, subject, policy, Fail, TreeChanged},
		{"file changed and restored", with(func(r *run) {
			r.extra = []audit.Event{{Type: "file", Path: "/workspace/x", Change: "created", Time: time.Date(2026, 12, 20, 10, 0, 5, 0, time.UTC)}}
		}), pub, subject, policy, Fail, TreeChanged},
		{"flagged run", with(func(r *run) {
			r.extra = []audit.Event{{Type: "network", Host: "203.0.113.9", Port: 443, Decision: "blocked", Reason: "not allowlisted"}}
		}), pub, subject, policy, Fail, Flagged},
		{"unbound", with(func(r *run) { r.subject = nil }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"no acceptance", with(func(r *run) { r.noAcceptance = true }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"other repo", sj(func(s *binding.Subject) { s.RepoID = "999" }), pub, subject, policy, Mismatch, RepoMismatch},
		{"other PR", sj(func(s *binding.Subject) { s.PR = 8 }), pub, subject, policy, Mismatch, PRMismatch},
		{"other head", sj(func(s *binding.Subject) { s.Head = strings.Repeat("f", 40) }), pub, subject, policy, Mismatch, HeadMismatch},
		{"other tree", sj(func(s *binding.Subject) { s.GitTree = strings.Repeat("f", 40) }), pub, subject, policy, Mismatch, GitTreeMismatch},
		{"other files", sj(func(s *binding.Subject) { s.FilesSHA256 = strings.Repeat("f", 64) }), pub, subject, policy, Mismatch, FilesMismatch},
		{"old review ID", sj(func(s *binding.Subject) { s.ReviewID = strings.Repeat("e", 32) }), pub, subject, policy, Mismatch, ReviewIDMismatch},
		{"other policy", good(), pub, subject, strings.Replace(policy, "-q", "-v", 1), Mismatch, PolicyMismatch},
		{"guest measured other content", with(func(r *run) { r.tree, r.after = strings.Repeat("e", 64), strings.Repeat("e", 64) }), pub, subject, policy, Mismatch, FilesMismatch},
		{"not measured before", with(func(r *run) { r.tree = "" }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"not measured after", with(func(r *run) { r.after = "" }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"unavailable both", with(func(r *run) { r.tree, r.after = "unavailable", "unavailable" }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"missing result", with(func(r *run) { r.results = r.results[:1] }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"reordered results", with(func(r *run) { r.results[0], r.results[1] = r.results[1], r.results[0] }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"other command", with(func(r *run) { r.results[1].Command = "true" }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"audit gap", with(func(r *run) { r.extra = []audit.Event{{Type: audit.GapType, Size: 2}} }), pub, subject, policy, Mismatch, EvidenceIncomplete},
		{"tampered payload", tamper(failing.sign(t, k)), pub, subject, policy, Invalid, SignatureInvalid},
		{"other signer", good().sign(t, k), other, subject, policy, Invalid, SignatureInvalid},
		{"ECDSA-only bundle", good().sign(t, k), receipt.PublicKeys{EC: pub.EC}, subject, policy, Error, InputInvalid},
		{"malformed proof", []byte(`{"payloadType":`), pub, subject, policy, Error, InputInvalid},
		{"proof with extra field", []byte(`{"payloadType":"x","payload":"","signatures":[],"x":1}`), pub, subject, policy, Error, InputInvalid},
		{"bad expected subject", good().sign(t, k), pub, binding.Subject{}, policy, Error, InputInvalid},
		{"bad policy", good().sign(t, k), pub, subject, `{"version": 1}`, Error, InputInvalid},
	}
	for _, c := range cases {
		var proof []byte
		switch p := c.proof.(type) {
		case run:
			proof = p.sign(t, k)
		case []byte:
			proof = p
		default:
			t.Fatalf("%s: no proof", c.name)
		}
		got := EvaluateStrict(proof, c.pub, c.expected, []byte(c.policy), now)
		if got.Decision != c.decision || got.Reason != c.reason || !got.CheckedAt.Equal(now) {
			t.Errorf("%s: %s %s (%s), want %s %s", c.name, got.Decision, got.Reason, got.Detail, c.decision, c.reason)
		}
		if (c.decision == Invalid || c.decision == Error) && (got.ReviewedHead != "" || got.ReviewID != "") {
			t.Errorf("%s: unauthenticated proof exposed payload fields", c.name)
		}
		if got.Exit() != map[string]int{Pass: 0, Fail: 1, Error: 2, Invalid: 3, Mismatch: 4}[c.decision] {
			t.Errorf("%s: exit %d", c.name, got.Exit())
		}
	}
	if r := EvaluateStrict(failing.sign(t, k), pub, subject, []byte(policy), now); len(r.FailedChecks) != 1 || r.FailedChecks[0] != "empty" {
		t.Errorf("failed checks %v", r.FailedChecks)
	}
	if r := EvaluateStrict(good().sign(t, k), pub, subject, []byte(policy), now); r.ReviewedHead != subject.Head || r.ReviewID != subject.ReviewID {
		t.Errorf("pass fields %+v", r)
	}
}

// The other Spec K inputs: a proof bound by another key in the bundle's place, and limits.
func TestEvaluateStrictLimits(t *testing.T) {
	k := keys(t)
	big := make([]byte, MaxProof+1)
	if r := EvaluateStrict(big, k.Public(), subject, []byte(policy), time.Now()); r.Reason != InputInvalid {
		t.Fatal(r)
	}
	if _, err := ParsePolicy([]byte(policy + "{}")); err == nil {
		t.Fatal("trailing data accepted")
	}
	if _, err := ParsePolicy([]byte(`{"version": 1, "Version": 2, "workdir": "/w", "checks": [{"name": "a", "run": "x"}]}`)); err == nil {
		t.Fatal("duplicate key accepted")
	}
}
