package receipt

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// Signed receipts use a DSSE envelope (the in-toto signing format): the signature covers
// the payload type and the exact payload bytes, so pretty-printing the envelope can't
// break it. The algorithm is also inside the signed payload, so it can't be downgraded.
// v1 is ECDSA P-384 with SHA-384. ML-DSA-65 is planned as a second signature (PLAN §4.6).
const (
	PayloadType = "application/vnd.cubicle.receipt+json"
	Format      = "cubicle.receipt/v1"
	Alg         = "ECDSA-P384-SHA384"
)

type Envelope struct {
	PayloadType string      `json:"payloadType"`
	Payload     string      `json:"payload"` // base64 of the signed JSON
	Signatures  []Signature `json:"signatures"`
}

type Signature struct {
	KeyID string `json:"keyid"`
	Alg   string `json:"alg"`
	Sig   string `json:"sig"` // base64 ASN.1 ECDSA signature
}

// Statement is the signed payload.
type Statement struct {
	Format  string  `json:"format"`
	SigAlg  string  `json:"sig_alg"`
	Receipt Receipt `json:"receipt"`
}

func pae(typ string, body []byte) []byte {
	return []byte(fmt.Sprintf("DSSEv1 %d %s %d %s", len(typ), typ, len(body), body))
}

// KeyID is the first 8 bytes of the SHA-256 of the public key (DER), in hex.
func KeyID(pub *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:8])
}

func Sign(r Receipt, key *ecdsa.PrivateKey) (Envelope, error) {
	if key.Curve != elliptic.P384() {
		return Envelope{}, errors.New("receipt key must be P-384")
	}
	body, err := json.Marshal(Statement{Format: Format, SigAlg: Alg, Receipt: r})
	if err != nil {
		return Envelope{}, err
	}
	h := sha512.Sum384(pae(PayloadType, body))
	sig, err := ecdsa.SignASN1(rand.Reader, key, h[:])
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{PayloadType: PayloadType, Payload: base64.StdEncoding.EncodeToString(body),
		Signatures: []Signature{{KeyID: KeyID(&key.PublicKey), Alg: Alg, Sig: base64.StdEncoding.EncodeToString(sig)}}}, nil
}

// Verify checks the envelope against pub and returns the receipt it carries.
func Verify(env Envelope, pub *ecdsa.PublicKey) (Receipt, error) {
	if env.PayloadType != PayloadType {
		return Receipt{}, fmt.Errorf("payload type %q", env.PayloadType)
	}
	body, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return Receipt{}, err
	}
	h := sha512.Sum384(pae(env.PayloadType, body))
	id, ok := KeyID(pub), false
	for _, s := range env.Signatures {
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if s.KeyID == id && s.Alg == Alg && err == nil && ecdsa.VerifyASN1(pub, h[:], sig) {
			ok = true
			break
		}
	}
	if !ok {
		return Receipt{}, errors.New("no valid signature from this key")
	}
	var st Statement
	if err := json.Unmarshal(body, &st); err != nil {
		return Receipt{}, err
	}
	if st.Format != Format || st.SigAlg != Alg {
		return Receipt{}, fmt.Errorf("unexpected format %q / alg %q", st.Format, st.SigAlg)
	}
	return st.Receipt, nil
}

// LoadOrCreateKey reads a PKCS#8 P-384 key, creating it (mode 0600) if it doesn't exist.
func LoadOrCreateKey(path string) (*ecdsa.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		blk, _ := pem.Decode(b)
		if blk == nil {
			return nil, errors.New("no PEM in " + path)
		}
		k, err := x509.ParsePKCS8PrivateKey(blk.Bytes)
		if err != nil {
			return nil, err
		}
		ek, ok := k.(*ecdsa.PrivateKey)
		if !ok || ek.Curve != elliptic.P384() {
			return nil, errors.New(path + ": not a P-384 key")
		}
		return ek, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return k, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
}

func PublicPEM(pub *ecdsa.PublicKey) []byte {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
}

func ParsePublicPEM(b []byte) (*ecdsa.PublicKey, error) {
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, errors.New("no PEM public key")
	}
	k, err := x509.ParsePKIXPublicKey(blk.Bytes)
	if err != nil {
		return nil, err
	}
	ek, ok := k.(*ecdsa.PublicKey)
	if !ok || ek.Curve != elliptic.P384() {
		return nil, errors.New("not a P-384 public key")
	}
	return ek, nil
}
