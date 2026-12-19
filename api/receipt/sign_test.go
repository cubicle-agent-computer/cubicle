package receipt

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/api/binding"
)

func testKeys(t *testing.T) Keys {
	dir := t.TempDir()
	ec, err := LoadOrCreateKey(filepath.Join(dir, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pq, err := LoadOrCreatePQKey(filepath.Join(dir, "pq.pem"))
	if err != nil {
		t.Fatal(err)
	}
	// Reloading from disk gives the same keys.
	ec2, _ := LoadOrCreateKey(filepath.Join(dir, "k.pem"))
	pq2, _ := LoadOrCreatePQKey(filepath.Join(dir, "pq.pem"))
	if !ec.Equal(ec2) || !pq.Equal(pq2) {
		t.Fatal("key files don't round-trip")
	}
	return Keys{EC: ec, PQ: pq}
}

func TestSignVerify(t *testing.T) {
	keys := testKeys(t)
	r := Build([]audit.Event{file(1, "a.py"), ex(2, "pytest", 0)}, "")
	env, err := Sign(r, keys)
	if err != nil {
		t.Fatal(err)
	}
	if len(env.Signatures) != 2 || env.Signatures[1].Alg != AlgPQ {
		t.Fatalf("want ECDSA + ML-DSA-65 signatures: %+v", env.Signatures)
	}
	pub, err := ParsePublicPEM(PublicPEM(keys.Public()))
	if err != nil || pub.PQ == nil {
		t.Fatalf("bundle round trip: %v", err)
	}
	// Pretty-printing the envelope must not break it.
	b, _ := json.MarshalIndent(env, "", "    ")
	var env2 Envelope
	json.Unmarshal(b, &env2)
	if got, err := Verify(env2, pub); err != nil || got.Verdict != Verified {
		t.Fatalf("verify: %v %s", err, got.Verdict)
	}
	// The payload lists ML-DSA-65, so a verifier without the ML-DSA key must refuse rather
	// than pass on ECDSA alone.
	if _, err := Verify(env, PublicKeys{EC: pub.EC}); err == nil {
		t.Fatal("payload lists ML-DSA-65; an ECDSA-only check must not pass silently")
	}
	// Tamper: flip the verdict inside the payload.
	body, _ := base64.StdEncoding.DecodeString(env.Payload)
	bad := env
	bad.Payload = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(body), Verified, Flagged, 1)))
	if _, err := Verify(bad, pub); err == nil {
		t.Fatal("tampered payload verified")
	}
	// Strip the ML-DSA signature.
	stripped := env
	stripped.Signatures = env.Signatures[:1]
	if _, err := Verify(stripped, pub); err == nil {
		t.Fatal("verified with the ML-DSA signature stripped")
	}
	// Downgrade: re-sign with ECDSA only (as if ECDSA were broken). The verifier holds the
	// ML-DSA key, so it refuses.
	ecOnly, _ := Sign(r, Keys{EC: keys.EC})
	if _, err := Verify(ecOnly, pub); err == nil {
		t.Fatal("ECDSA-only receipt accepted by a verifier that requires ML-DSA-65")
	}
	if _, err := Verify(ecOnly, PublicKeys{EC: pub.EC}); err != nil {
		t.Fatalf("ECDSA-only receipt, ECDSA-only verifier: %v", err)
	}
	// Corrupt only the ML-DSA signature.
	badPQ := env
	badPQ.Signatures = append([]Signature(nil), env.Signatures...)
	sig, _ := base64.StdEncoding.DecodeString(badPQ.Signatures[1].Sig)
	sig[10] ^= 1
	badPQ.Signatures[1].Sig = base64.StdEncoding.EncodeToString(sig)
	if _, err := Verify(badPQ, pub); err == nil {
		t.Fatal("corrupted ML-DSA signature verified")
	}
	// Wrong keys.
	other, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if _, err := Verify(env, PublicKeys{EC: &other.PublicKey, PQ: pub.PQ}); err == nil {
		t.Fatal("verified with the wrong ECDSA key")
	}
	otherPQ := testKeys(t).Public().PQ
	if _, err := Verify(env, PublicKeys{EC: pub.EC, PQ: otherPQ}); err == nil {
		t.Fatal("verified with the wrong ML-DSA key")
	}
}

// The crypto evidence pack must name the algorithm the code actually signs with.
func TestCBOMListsReceiptAlg(t *testing.T) {
	b, err := os.ReadFile("../../docs/security/cbom.cdx.json")
	if err != nil || !strings.Contains(string(b), `"name": "`+Alg+`"`) || !strings.Contains(string(b), `"name": "`+AlgPQ+`"`) {
		t.Fatalf("docs/security/cbom.cdx.json must list %s and %s (%v)", Alg, AlgPQ, err)
	}
}

func testSubject() *binding.Subject {
	return &binding.Subject{Format: binding.Format, RepoID: "12345678", PR: 42, Head: strings.Repeat("1", 40),
		GitTree: strings.Repeat("2", 40), FilesSHA256: "f20beaa7a501e2db9742472ba9b3bbb4c95913a6046239bc6730120df15488d1",
		ReviewID: "1234567890abcdef1234567890abcdef"}
}

const receipts = "../../testdata/receipts/"

func legacyEvents(t *testing.T) []audit.Event {
	evs, err := audit.Read(receipts + "legacy-acceptance.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// bind returns a copy of evs with the acceptance event bound to s.
func bind(evs []audit.Event, s *binding.Subject) []audit.Event {
	out := append([]audit.Event(nil), evs...)
	for i := range out {
		if out[i].Type == "acceptance" {
			out[i].Subject = s
		}
	}
	return out
}

// asCLI renders a receipt the way `receipt -format json` does.
func asCLI(r Receipt) string {
	var b strings.Builder
	e := json.NewEncoder(&b)
	e.SetIndent("", "  ")
	e.Encode(r)
	return b.String()
}

// The golden files were written by the v0.22.0 code, before the subject existed.
func TestGoldenReceipts(t *testing.T) {
	for _, n := range []string{"verified", "stale-green", "legacy-acceptance"} {
		evs, err := audit.Read(receipts + n + ".jsonl")
		if err != nil {
			t.Fatal(err)
		}
		want, _ := os.ReadFile(receipts + "golden/" + n + ".receipt.json")
		if got := asCLI(Build(evs, "")); got != string(want) {
			t.Errorf("%s: receipt JSON changed:\n%s", n, got)
		}
	}
	// A bound receipt is the same JSON with the subject added to the acceptance object.
	bound := Build(bind(legacyEvents(t), testSubject()), "")
	want, _ := os.ReadFile(receipts + "golden/bound.receipt.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		os.WriteFile(receipts+"golden/bound.receipt.json", []byte(asCLI(bound)), 0o644)
	} else if asCLI(bound) != string(want) {
		t.Errorf("bound receipt JSON changed:\n%s", asCLI(bound))
	}
	unbound, _ := os.ReadFile(receipts + "golden/legacy-acceptance.receipt.json")
	bound.Acceptance.Subject = nil
	if asCLI(bound) != string(unbound) || !strings.Contains(string(want), "    \"Stale\": false,\n    \"Subject\": {\n      \"format\": \"cubicle.pr/v1\",") {
		t.Errorf("bound golden is not the unbound golden plus a subject")
	}
}

// v0.22.0 signed these envelopes. They still verify, give the same receipt, and are
// readable but unbound under the strict call.
func TestLegacySignedEnvelopes(t *testing.T) {
	b, _ := os.ReadFile(receipts + "legacy-signed/bundle.pem")
	pub, err := ParsePublicPEM(b)
	if err != nil {
		t.Fatal(err)
	}
	load := func(n string) Envelope {
		var env Envelope
		b, _ := os.ReadFile(receipts + "legacy-signed/" + n)
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatal(err)
		}
		return env
	}
	dual, ecOnly := load("dual.json"), load("ecdsa-only.json")
	want, _ := os.ReadFile(receipts + "golden/legacy-acceptance.receipt.json")
	r, err := Verify(dual, pub)
	if err != nil || asCLI(r) != string(want) {
		t.Fatalf("legacy dual-signed: %v\n%s", err, asCLI(r))
	}
	r, err = VerifyStrict(dual, pub)
	if !errors.Is(err, ErrUnbound) || r.Verdict != Verified || r.Acceptance == nil {
		t.Fatalf("strict on legacy dual-signed: want readable and unbound, got %v %s", err, r.Verdict)
	}
	if err.Error() != "signature verified · revision unbound" {
		t.Fatalf("label: %q", err)
	}
	if _, err := Verify(ecOnly, PublicKeys{EC: pub.EC}); err != nil {
		t.Fatalf("legacy ECDSA-only with ECDSA key: %v", err)
	}
	if _, err := Verify(ecOnly, pub); err == nil {
		t.Fatal("legacy ECDSA-only accepted by a verifier holding the ML-DSA key")
	}
	if _, err := VerifyStrict(ecOnly, pub); err == nil || errors.Is(err, ErrUnbound) {
		t.Fatalf("strict on ECDSA-only: want a signature failure, got %v", err)
	}
}

func TestBoundSubjectIsSigned(t *testing.T) {
	keys := testKeys(t)
	pub := keys.Public()
	r := Build(bind(legacyEvents(t), testSubject()), "")
	env, err := Sign(r, keys)
	if err != nil {
		t.Fatal(err)
	}
	got, err := VerifyStrict(env, pub)
	if err != nil || got.Acceptance.Subject == nil || *got.Acceptance.Subject != *testSubject() {
		t.Fatalf("strict on a bound receipt: %v", err)
	}
	if got, err := Verify(env, pub); err != nil || got.Verdict != Verified {
		t.Fatalf("bound receipt, plain verify: %v", err)
	}
	// Change any subject field inside the signed payload: both signatures fail.
	body, _ := base64.StdEncoding.DecodeString(env.Payload)
	for field, val := range map[string]any{"format": "cubicle.pr/v2", "repo_id": "12345679", "pr": 43,
		"head": strings.Repeat("3", 40), "git_tree": strings.Repeat("4", 40),
		"files_sha256": strings.Repeat("5", 64), "review_id": strings.Repeat("6", 32)} {
		var st map[string]any
		json.Unmarshal(body, &st)
		sj := st["receipt"].(map[string]any)["Acceptance"].(map[string]any)["Subject"].(map[string]any)
		if _, ok := sj[field]; !ok {
			t.Fatalf("signed payload has no %s", field)
		}
		sj[field] = val
		b, _ := json.Marshal(st)
		bad := env
		bad.Payload = base64.StdEncoding.EncodeToString(b)
		if _, err := Verify(bad, pub); err == nil {
			t.Errorf("changed %s still verified", field)
		}
		if _, err := Verify(bad, PublicKeys{EC: pub.EC, PQ: nil}); err == nil {
			t.Errorf("changed %s still verified with ECDSA alone", field)
		}
	}
	// Strip the subject: also a signature failure, never a silent downgrade to unbound.
	var st map[string]any
	json.Unmarshal(body, &st)
	delete(st["receipt"].(map[string]any)["Acceptance"].(map[string]any), "Subject")
	b, _ := json.Marshal(st)
	stripped := env
	stripped.Payload = base64.StdEncoding.EncodeToString(b)
	if _, err := VerifyStrict(stripped, pub); err == nil || errors.Is(err, ErrUnbound) {
		t.Fatalf("stripped subject: %v", err)
	}
}

func TestVerifyStrictRequirements(t *testing.T) {
	keys := testKeys(t)
	pub := keys.Public()
	bound := Build(bind(legacyEvents(t), testSubject()), "")
	env, _ := Sign(bound, keys)
	if _, err := VerifyStrict(env, PublicKeys{EC: pub.EC}); err == nil {
		t.Fatal("strict with the ECDSA key alone")
	}
	ecOnly, _ := Sign(bound, Keys{EC: keys.EC})
	if _, err := VerifyStrict(ecOnly, pub); err == nil || errors.Is(err, ErrUnbound) {
		t.Fatalf("strict on an ECDSA-only bound receipt: %v", err)
	}
	other := testKeys(t).Public()
	if _, err := VerifyStrict(env, PublicKeys{EC: pub.EC, PQ: other.PQ}); err == nil || errors.Is(err, ErrUnbound) {
		t.Fatalf("strict with the wrong ML-DSA key: %v", err)
	}
	// A subject that fails validation is unbound, never bound.
	s := testSubject()
	s.PR = 0
	weak, _ := Sign(Build(bind(legacyEvents(t), s), ""), keys)
	if _, err := VerifyStrict(weak, pub); !errors.Is(err, ErrUnbound) {
		t.Fatalf("invalid subject: %v", err)
	}
	// No acceptance at all: unbound.
	plain, _ := Sign(Build([]audit.Event{file(1, "a.py"), ex(2, "pytest", 0)}, ""), keys)
	if _, err := VerifyStrict(plain, pub); !errors.Is(err, ErrUnbound) {
		t.Fatalf("receipt without acceptance: %v", err)
	}
}

// A v1 receipt (ECDSA only) keeps its legacy behaviour: it verifies with the ECDSA key
// alone, fails when the ML-DSA key is held, and is never accepted by the strict call.
func TestV1Receipt(t *testing.T) {
	keys := testKeys(t)
	pub := keys.Public()
	for _, evs := range [][]audit.Event{legacyEvents(t), bind(legacyEvents(t), testSubject())} {
		body, _ := json.Marshal(Statement{Format: FormatV1, SigAlg: Alg, Receipt: Build(evs, "")})
		h := sha512.Sum384(pae(PayloadType, body))
		sig, err := keys.EC.Sign(rand.Reader, h[:], crypto.SHA384)
		if err != nil {
			t.Fatal(err)
		}
		env := Envelope{PayloadType: PayloadType, Payload: base64.StdEncoding.EncodeToString(body),
			Signatures: []Signature{{KeyID: KeyID(pub.EC), Alg: Alg, Sig: base64.StdEncoding.EncodeToString(sig)}}}
		if r, err := Verify(env, PublicKeys{EC: pub.EC}); err != nil || r.Verdict != Verified {
			t.Fatalf("v1 with the ECDSA key: %v", err)
		}
		if _, err := Verify(env, pub); err == nil {
			t.Fatal("v1 accepted by a verifier holding the ML-DSA key")
		}
		if _, err := VerifyStrict(env, pub); err == nil || errors.Is(err, ErrUnbound) {
			t.Fatalf("strict on v1: want a signature failure, got %v", err)
		}
	}
}

// The whole path for a bound run: Recorder.Record, a process restart, audit.Read,
// Build, Sign, VerifyStrict. The subject arrives intact and the policy digest is the
// manifest's alone.
func TestBoundPathEndToEnd(t *testing.T) {
	dir := t.TempDir()
	rec, _ := audit.NewRecorder(dir)
	code := 0
	rec.Record("sbx", audit.Event{Type: "session_start"}, audit.Event{Type: "exec", Command: "python3 -m unittest", ExitCode: &code})
	rec, _ = audit.NewRecorder(dir) // restart
	rec.Record("sbx", audit.Event{Type: "acceptance", Actor: "cubicle", Manifest: "policy-digest", Version: 1, Tree: "t", TreeAfter: "t",
		Results: []audit.CheckResult{{Name: "visible", Command: "python3 -m unittest"}}, Subject: testSubject()})
	evs, err := audit.Read(rec.Path("sbx"))
	if err != nil {
		t.Fatal(err)
	}
	keys := testKeys(t)
	env, err := Sign(Build(evs, ""), keys)
	if err != nil {
		t.Fatal(err)
	}
	r, err := VerifyStrict(env, keys.Public())
	if err != nil || r.Verdict != Verified || *r.Acceptance.Subject != *testSubject() || r.Acceptance.Manifest != "policy-digest" {
		t.Fatalf("end to end: %v %+v", err, r.Acceptance)
	}
}
