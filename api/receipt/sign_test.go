package receipt

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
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
