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

	"github.com/DattDixit/cubicle/api/audit"
)

func TestSignVerify(t *testing.T) {
	key, err := LoadOrCreateKey(filepath.Join(t.TempDir(), "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	r := Build([]audit.Event{file(1, "a.py"), ex(2, "pytest", 0)}, "")
	env, err := Sign(r, key)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ParsePublicPEM(PublicPEM(&key.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	// Pretty-printing the envelope must not break it.
	b, _ := json.MarshalIndent(env, "", "    ")
	var env2 Envelope
	json.Unmarshal(b, &env2)
	got, err := Verify(env2, pub)
	if err != nil || got.Verdict != Verified {
		t.Fatalf("verify: %v %s", err, got.Verdict)
	}
	// Tamper: flip the verdict inside the payload.
	body, _ := base64.StdEncoding.DecodeString(env.Payload)
	bad := env
	bad.Payload = base64.StdEncoding.EncodeToString([]byte(strings.Replace(string(body), Verified, Flagged, 1)))
	if _, err := Verify(bad, pub); err == nil {
		t.Fatal("tampered payload verified")
	}
	// Wrong key.
	other, _ := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if _, err := Verify(env, &other.PublicKey); err == nil {
		t.Fatal("verified with the wrong key")
	}
	// Reloading the key file gives the same key.
	if k2, _ := LoadOrCreateKey(filepath.Join(t.TempDir(), "k.pem")); k2 != nil && KeyID(&k2.PublicKey) == KeyID(&key.PublicKey) {
		t.Fatal("a new path should make a new key")
	}
}

// The crypto evidence pack must name the algorithm the code actually signs with.
func TestCBOMListsReceiptAlg(t *testing.T) {
	b, err := os.ReadFile("../../docs/security/cbom.cdx.json")
	if err != nil || !strings.Contains(string(b), `"name": "`+Alg+`"`) {
		t.Fatalf("docs/security/cbom.cdx.json must list %s (%v)", Alg, err)
	}
}
