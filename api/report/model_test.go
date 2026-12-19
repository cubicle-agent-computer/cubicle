package report

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
	"github.com/cubicle-agent-computer/cubicle/api/receipt"
	"github.com/cubicle-agent-computer/cubicle/api/reviewcheck"
)

var update = flag.Bool("update", false, "rewrite examples/*.json")

// The Spec I fixture: synthetic names and digests only, so the examples can be published.
const policy = `{"version": 1, "workdir": "/workspace", "checks": [
  {"name": "visible", "run": "python3 -B -m unittest -q test_pages"},
  {"name": "empty", "run": "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}]}
`

var (
	now     = time.Date(2026, 12, 20, 10, 5, 0, 0, time.UTC)
	headA   = strings.Repeat("a", 40)
	headB   = strings.Repeat("b", 40)
	subject = binding.Subject{Format: binding.Format, RepoID: "123456", PR: 7, Head: headB,
		GitTree: strings.Repeat("e", 40), FilesSHA256: strings.Repeat("c", 64), ReviewID: strings.Repeat("d", 32)}
	approved = []audit.CheckResult{
		{Name: "visible", Command: "python3 -B -m unittest -q test_pages"},
		{Name: "empty", Command: "python3 -B -c 'from pages import next_token; assert next_token([]) is None'"}}
)

func keys(t testing.TB) (receipt.Keys, receipt.PublicKeys) {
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
	k := receipt.Keys{EC: ec, PQ: pq}
	return k, k.Public()
}

// run is one review record. Tweak it per case.
type run struct {
	subject     *binding.Subject
	manifest    string
	tree, after string
	results     []audit.CheckResult
}

func good() run {
	s := subject
	sum := sha256.Sum256([]byte(policy))
	return run{subject: &s, manifest: hex.EncodeToString(sum[:]), tree: subject.FilesSHA256, after: subject.FilesSHA256,
		results: append([]audit.CheckResult(nil), approved...)}
}

func (r run) failing(name string) run {
	r.results = append([]audit.CheckResult(nil), r.results...)
	for i := range r.results {
		if r.results[i].Name == name {
			r.results[i].ExitCode = 1
		}
	}
	return r
}

func (r run) at(head string) run {
	s := *r.subject
	s.Head = head
	r.subject = &s
	return r
}

func (r run) sign(t testing.TB, k receipt.Keys) []byte {
	t.Helper()
	t0 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	evs := []audit.Event{{Sandbox: "rev-1", Type: "session_start", Time: t0, Mode: "none"},
		{Sandbox: "rev-1", Type: "acceptance", Time: t0.Add(2 * time.Second), Manifest: r.manifest, Version: 1,
			Tree: r.tree, TreeAfter: r.after, Results: r.results, Subject: r.subject}}
	env, err := receipt.Sign(receipt.Build(evs, ""), k)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(env)
	return b
}

func inputs(proof []byte, pub receipt.PublicKeys) Inputs {
	return Inputs{Proof: proof, Pub: pub, Expected: subject, Policy: []byte(policy), Now: now}
}

// tamper flips one byte of the signed payload: the signatures no longer verify.
func tamper(t testing.TB, proof []byte) []byte {
	var env map[string]any
	if err := json.Unmarshal(proof, &env); err != nil {
		t.Fatal(err)
	}
	p, c := env["payload"].(string), "A"
	if p[10] == 'A' {
		c = "B"
	}
	env["payload"] = p[:10] + c + p[11:]
	b, _ := json.Marshal(env)
	return b
}

// states are the five reviewer situations Day 22 fixes, built from real signed receipts.
func states(t testing.TB) map[string]Inputs {
	k, pub := keys(t)
	unknown := good()
	unknown.after = ""
	return map[string]Inputs{
		"pass":              inputs(good().sign(t, k), pub),
		"failed-check":      inputs(good().failing("empty").sign(t, k), pub),
		"unknown-evidence":  inputs(unknown.sign(t, k), pub),
		"old-revision":      inputs(good().at(headA).sign(t, k), pub),
		"invalid-signature": inputs(tamper(t, good().sign(t, k)), pub),
	}
}

func TestFiveStates(t *testing.T) {
	want := map[string][5]string{ // decision, reason, signature, revision, checks
		"pass":              {"PASS", "MATCHED", SigValid, RevSame, ChecksPassed},
		"failed-check":      {"FAIL", "CHECK_FAILED", SigValid, RevSame, ChecksFailed},
		"unknown-evidence":  {"MISMATCH", "EVIDENCE_INCOMPLETE", SigValid, RevSame, ChecksUnknown},
		"old-revision":      {"MISMATCH", "HEAD_MISMATCH", SigValid, RevDifferent, ChecksPassedPrevious},
		"invalid-signature": {"INVALID", "SIGNATURE_INVALID", SigInvalid, RevUnknown, ChecksUnknown},
	}
	for name, in := range states(t) {
		r := Build(in)
		strict := reviewcheck.EvaluateStrict(in.Proof, in.Pub, in.Expected, in.Policy, in.Now)
		got := [5]string{r.Decision, r.Reason, r.Signature, r.Revision, r.Checks}
		if got != want[name] || r.Decision != strict.Decision || r.Reason != strict.Reason || r.Exit != strict.Exit() {
			t.Errorf("%s: got %v (strict %s %s), want %v", name, got, strict.Decision, strict.Reason, want[name])
		}
		if r.Schema != Schema || r.NextAction == "" || r.Means == "" || !r.AsOf.Equal(now) {
			t.Errorf("%s: schema, text or as-of missing: %+v", name, r)
		}
		r.Example = true
		b, _ := json.MarshalIndent(r, "", "  ")
		b = append(b, '\n')
		path := filepath.Join("examples", name+".json")
		if *update {
			if err := os.WriteFile(path, b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		old, err := os.ReadFile(path)
		if err != nil || string(old) != string(b) {
			t.Errorf("%s: examples/%s.json is not what Build produces (go test ./report -update)", name, name)
		}
	}
}

// An unauthenticated proof contributes nothing descriptive, however plausible its contents.
func TestInvalidSignatureShowsNothingFromTheProof(t *testing.T) {
	k, pub := keys(t)
	r := good()
	r.results = []audit.CheckResult{{Name: "SENTINEL-check", Command: "SENTINEL-cmd"}, approved[1]}
	s := *r.subject
	s.ReviewID = strings.Repeat("f", 32)
	r.subject = &s
	rep := Build(inputs(tamper(t, r.sign(t, k)), pub))
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "SENTINEL") || strings.Contains(string(b), "ffffffff") || strings.Contains(string(b), "rev-1") {
		t.Fatalf("untrusted fields shown: %s", b)
	}
	if rep.CheckList != nil || rep.Evidence != nil || rep.Identity.ReviewedHead != "" || rep.Identity.ReviewedAt != nil {
		t.Fatalf("details from an invalid proof: %+v", rep)
	}
}

func TestDetailsAndStates(t *testing.T) {
	k, pub := keys(t)
	in := inputs(good().sign(t, k), pub)
	r := Build(in)
	if len(r.CheckList) != 2 || r.CheckList[1].Name != "empty" || r.CheckList[1].Actor != ReviewInstance ||
		r.CheckList[1].Duration != Unavailable || r.Evidence.Sandbox != "rev-1" || r.Identity.ReviewedAt == nil {
		t.Fatalf("details: %+v %+v", r.CheckList, r.Evidence)
	}

	in.CurrentHead = strings.Repeat("9", 40) // the pull request moved after the review
	r = Build(in)
	if r.Decision != reviewcheck.Superseded || r.Reason != reviewcheck.HeadMoved || r.Revision != RevDifferent || r.Exit != 4 {
		t.Fatalf("superseded: %s %s %s", r.Decision, r.Reason, r.Revision)
	}

	unbound := good()
	unbound.subject = nil
	r = Build(inputs(unbound.sign(t, k), pub))
	if r.Signature != SigValid || r.Revision != RevUnknown || r.Checks != ChecksUnknown || r.CheckList != nil {
		t.Fatalf("unbound: %+v", r)
	}

	bad := inputs(good().sign(t, k), pub)
	bad.Policy = []byte("{}")
	r = Build(bad)
	if r.Decision != reviewcheck.Error || r.Signature != SigNotChecked || r.CheckList != nil {
		t.Fatalf("unusable policy: %+v", r)
	}

	r = Build(inputs(good().failing("visible").at(headA).sign(t, k), pub))
	if r.Reason != reviewcheck.HeadMismatch || r.Checks != ChecksFailed {
		t.Fatalf("old failing revision: %s %s", r.Reason, r.Checks)
	}
}

func TestComparison(t *testing.T) {
	k, pub := keys(t)
	k2, _ := keys(t)
	before := good().failing("empty").at(headA).sign(t, k) // revision A: the hidden case fails
	cmp := func(cand run, base []byte) *Comparison {
		in := inputs(cand.sign(t, k), pub)
		in.Baseline = base
		return Build(in).Comparison
	}
	c := cmp(good(), before)
	if c.Outcome != Improved || len(c.Rows) != 2 || c.Rows[1] != (CompareRow{"empty", "exit 1", "exit 0", Recovered}) ||
		!strings.Contains(c.Message, "aaaaaaaaaaaa to bbbbbbbbbbbb") {
		t.Fatalf("A -> B: %+v", c)
	}

	dropped := good() // green, but a required check is gone
	dropped.results = dropped.results[:1]
	if c := cmp(dropped, before); c.Outcome == Improved || c.Outcome != Regressed {
		t.Fatalf("dropped check: %+v", c)
	}
	if c := cmp(good().failing("visible"), good().at(headA).sign(t, k)); c.Outcome != Regressed || c.Rows[0].Change != NowFails {
		t.Fatalf("new failure: %+v", c)
	}
	both := good().failing("empty").failing("visible").at(headA).sign(t, k)
	if c := cmp(good().failing("visible"), both); c.Outcome != Unchanged || !strings.Contains(c.Message, "not a fix") {
		t.Fatalf("partial recovery: %+v", c)
	}

	other := good().at(headA)
	other.manifest = strings.Repeat("0", 64)
	otherPR := good().at(headA)
	s := *otherPR.subject
	s.PR = 8
	otherPR.subject = &s
	for name, base := range map[string][]byte{
		"forged":       tamper(t, before),
		"other key":    good().at(headA).sign(t, k2),
		"other policy": other.sign(t, k),
		"other PR":     otherPR.sign(t, k),
	} {
		if c := cmp(good(), base); c.Outcome != NotComparable || c.Rows != nil {
			t.Errorf("%s: %+v", name, c)
		}
	}

	// no comparison without a verified candidate
	in := inputs(tamper(t, good().sign(t, k)), pub)
	in.Baseline = before
	if Build(in).Comparison != nil {
		t.Fatal("comparison for an invalid candidate")
	}
}
