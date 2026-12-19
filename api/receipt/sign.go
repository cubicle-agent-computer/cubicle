package receipt

import (
	"crypto"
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

	"github.com/cloudflare/circl/pki"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

// Signed receipts use a DSSE envelope (the in-toto signing format): the signature covers
// the payload type and the exact payload bytes, so pretty-printing the envelope can't
// break it. The algorithms are also inside the signed payload, so they can't be stripped.
// v2 carries two signatures over the same bytes: ECDSA P-384 (classical) and ML-DSA-65
// (FIPS 204, post-quantum). A verifier holding both public keys requires both, so forging
// a receipt needs both schemes broken (PLAN §4.6 item 3). v1 (ECDSA only) still verifies.
const (
	PayloadType = "application/vnd.cubicle.receipt+json"
	Format      = "cubicle.receipt/v2"
	FormatV1    = "cubicle.receipt/v1"
	Alg         = "ECDSA-P384-SHA384"
	AlgPQ       = "ML-DSA-65"
)

// pqContext separates receipt signatures from any other use of the same ML-DSA key.
var pqContext = []byte("cubicle.receipt")

// Keys signs receipts. EC is a P-384 signer: a local key or a KMS key. PQ may be nil
// (ECDSA only, v1-style signature set).
type Keys struct {
	EC crypto.Signer
	PQ *mldsa65.PrivateKey
}

// MessageSigner is an optional signer interface for keys that want the whole message
// (a remote KMS key). The signature must still be ECDSA P-384 / SHA-384 over it.
type MessageSigner interface {
	SignMessage(msg []byte) ([]byte, error)
}

// PublicKeys verifies receipts. Every key that is set must have a valid signature.
type PublicKeys struct {
	EC *ecdsa.PublicKey
	PQ *mldsa65.PublicKey
}

func (k Keys) Public() PublicKeys {
	p := PublicKeys{EC: k.EC.Public().(*ecdsa.PublicKey)}
	if k.PQ != nil {
		p.PQ = k.PQ.Public().(*mldsa65.PublicKey)
	}
	return p
}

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
	Format  string   `json:"format"`
	SigAlg  string   `json:"sig_alg,omitempty"`  // v1
	SigAlgs []string `json:"sig_algs,omitempty"` // v2: every algorithm that signed this payload
	Receipt Receipt  `json:"receipt"`
}

func pae(typ string, body []byte) []byte {
	return []byte(fmt.Sprintf("DSSEv1 %d %s %d %s", len(typ), typ, len(body), body))
}

// KeyID is the first 8 bytes of the SHA-256 of the public key (SPKI DER), in hex.
func KeyID(pub *ecdsa.PublicKey) string {
	der, _ := x509.MarshalPKIXPublicKey(pub)
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:8])
}

func KeyIDPQ(pub *mldsa65.PublicKey) string {
	der, _ := pki.MarshalPKIXPublicKey(pub)
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:8])
}

func Sign(r Receipt, k Keys) (Envelope, error) {
	algs := []string{Alg}
	if k.PQ != nil {
		algs = append(algs, AlgPQ)
	}
	body, err := json.Marshal(Statement{Format: Format, SigAlgs: algs, Receipt: r})
	if err != nil {
		return Envelope{}, err
	}
	return signEnvelope(PayloadType, body, k)
}

// signEnvelope signs body as a DSSE envelope of payloadType: ECDSA P-384, plus ML-DSA-65
// when k has a PQ key. The payload type is inside the signed message (PAE), so a signature
// over one type never verifies as another.
func signEnvelope(payloadType string, body []byte, k Keys) (Envelope, error) {
	if k.EC == nil {
		return Envelope{}, errors.New("no receipt key")
	}
	ecPub, ok := k.EC.Public().(*ecdsa.PublicKey)
	if !ok || ecPub.Curve != elliptic.P384() {
		return Envelope{}, errors.New("receipt key must be P-384")
	}
	msg := pae(payloadType, body)
	h := sha512.Sum384(msg)
	var sig []byte
	var err error
	if ms, ok := k.EC.(MessageSigner); ok {
		sig, err = ms.SignMessage(msg)
	} else {
		sig, err = k.EC.Sign(rand.Reader, h[:], crypto.SHA384) // ASN.1 DER
	}
	if err != nil {
		return Envelope{}, err
	}
	if !ecdsa.VerifyASN1(ecPub, h[:], sig) {
		return Envelope{}, errors.New("receipt signer returned an invalid signature")
	}
	env := Envelope{PayloadType: payloadType, Payload: base64.StdEncoding.EncodeToString(body),
		Signatures: []Signature{{KeyID: KeyID(ecPub), Alg: Alg, Sig: base64.StdEncoding.EncodeToString(sig)}}}
	if k.PQ != nil {
		pq := make([]byte, mldsa65.SignatureSize)
		if err := mldsa65.SignTo(k.PQ, msg, pqContext, true, pq); err != nil {
			return Envelope{}, err
		}
		env.Signatures = append(env.Signatures, Signature{KeyID: KeyIDPQ(k.PQ.Public().(*mldsa65.PublicKey)), Alg: AlgPQ,
			Sig: base64.StdEncoding.EncodeToString(pq)})
	}
	return env, nil
}

// Verify checks the envelope and returns the receipt it carries. Every key in pub must
// have a valid signature, and so must every algorithm the payload says signed it: a
// stripped ML-DSA signature fails, and so does a payload re-signed with ECDSA alone when
// the verifier holds the ML-DSA key.
func Verify(env Envelope, pub PublicKeys) (Receipt, error) {
	st, err := verify(env, pub)
	return st.Receipt, err
}

// ErrUnbound means the signatures are valid but the receipt names no revision: it is
// readable as a legacy receipt and never passes strict review.
var ErrUnbound = errors.New("signature verified · revision unbound")

// VerifyStrict is Verify for review decisions. It requires both pinned public keys, a v2
// payload that lists both algorithms, and an acceptance run bound to a valid subject.
// An unbound receipt with valid signatures returns its receipt and ErrUnbound. It does
// not compare the subject with the reviewer's own values: the caller must.
func VerifyStrict(env Envelope, pub PublicKeys) (Receipt, error) {
	if pub.EC == nil || pub.PQ == nil {
		return Receipt{}, fmt.Errorf("strict verification needs both an %s and an %s public key", Alg, AlgPQ)
	}
	st, err := verify(env, pub)
	if err != nil {
		return Receipt{}, err
	}
	if st.Format != Format || len(st.SigAlgs) != 2 || st.SigAlgs[0] != Alg || st.SigAlgs[1] != AlgPQ {
		return Receipt{}, fmt.Errorf("strict verification needs a %s payload signed with %s and %s", Format, Alg, AlgPQ)
	}
	r := st.Receipt
	if r.Acceptance == nil || r.Acceptance.Subject == nil {
		return r, ErrUnbound
	}
	if err := r.Acceptance.Subject.Validate(); err != nil {
		return r, fmt.Errorf("%w: %v", ErrUnbound, err)
	}
	return r, nil
}

func verify(env Envelope, pub PublicKeys) (Statement, error) {
	body, okPQ, err := verifyEnvelope(env, PayloadType, pub)
	if err != nil {
		return Statement{}, err
	}
	var st Statement
	if err := json.Unmarshal(body, &st); err != nil {
		return Statement{}, err
	}
	switch st.Format {
	case FormatV1:
		if st.SigAlg != Alg || pub.PQ != nil {
			return Statement{}, fmt.Errorf("v1 receipt (ECDSA only) where %s is required", AlgPQ)
		}
	case Format:
		for _, a := range st.SigAlgs {
			if a == AlgPQ && !okPQ {
				return Statement{}, errors.New("payload says ML-DSA-65 signed it, but no ML-DSA key or signature checked")
			}
			if a != Alg && a != AlgPQ {
				return Statement{}, fmt.Errorf("unknown signature algorithm %q", a)
			}
		}
	default:
		return Statement{}, fmt.Errorf("unexpected format %q", st.Format)
	}
	return st, nil
}

// verifyEnvelope checks the envelope's type and signatures and returns the signed body
// and whether an ML-DSA-65 signature verified. Every key in pub must have a valid
// signature. The body is not parsed.
func verifyEnvelope(env Envelope, payloadType string, pub PublicKeys) ([]byte, bool, error) {
	if env.PayloadType != payloadType {
		return nil, false, fmt.Errorf("payload type %q", env.PayloadType)
	}
	if pub.EC == nil {
		return nil, false, errors.New("an ECDSA public key is required")
	}
	body, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return nil, false, err
	}
	msg := pae(env.PayloadType, body)
	h := sha512.Sum384(msg)
	okEC, okPQ := false, false
	for _, s := range env.Signatures {
		sig, err := base64.StdEncoding.DecodeString(s.Sig)
		if err != nil {
			continue
		}
		switch {
		case s.Alg == Alg && s.KeyID == KeyID(pub.EC):
			okEC = okEC || ecdsa.VerifyASN1(pub.EC, h[:], sig)
		case s.Alg == AlgPQ && pub.PQ != nil && s.KeyID == KeyIDPQ(pub.PQ):
			okPQ = okPQ || mldsa65.Verify(pub.PQ, msg, pqContext, sig)
		}
	}
	if !okEC {
		return nil, false, errors.New("no valid ECDSA signature from this key")
	}
	if pub.PQ != nil && !okPQ {
		return nil, false, errors.New("no valid ML-DSA-65 signature from this key")
	}
	return body, okPQ, nil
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

// LoadOrCreatePQKey reads a PKCS#8 ML-DSA-65 key, creating it (mode 0600) if missing.
func LoadOrCreatePQKey(path string) (*mldsa65.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		k, err := pki.UnmarshalPEMPrivateKey(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		pk, ok := k.(*mldsa65.PrivateKey)
		if !ok {
			return nil, errors.New(path + ": not an ML-DSA-65 key")
		}
		return pk, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	_, k, err := mldsa65.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	b, err := pki.MarshalPEMPrivateKey(k)
	if err != nil {
		return nil, err
	}
	return k, os.WriteFile(path, b, 0o600)
}

// PublicPEM is the verification bundle: the ECDSA key, then the ML-DSA-65 key if any.
func PublicPEM(p PublicKeys) []byte {
	der, _ := x509.MarshalPKIXPublicKey(p.EC)
	out := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	if p.PQ != nil {
		b, _ := pki.MarshalPEMPublicKey(p.PQ)
		out = append(out, b...)
	}
	return out
}

// ParsePublicPEM reads a bundle of one P-384 key and optionally one ML-DSA-65 key.
func ParsePublicPEM(b []byte) (PublicKeys, error) {
	var p PublicKeys
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			break
		}
		if k, err := x509.ParsePKIXPublicKey(blk.Bytes); err == nil {
			if ek, ok := k.(*ecdsa.PublicKey); ok && ek.Curve == elliptic.P384() {
				p.EC = ek
				continue
			}
			return p, errors.New("only P-384 ECDSA keys are accepted")
		}
		k, err := pki.UnmarshalPKIXPublicKey(blk.Bytes)
		if err != nil {
			return p, fmt.Errorf("unrecognised public key: %w", err)
		}
		pq, ok := k.(*mldsa65.PublicKey)
		if !ok {
			return p, errors.New("only ML-DSA-65 post-quantum keys are accepted")
		}
		p.PQ = pq
	}
	if p.EC == nil {
		return p, errors.New("no P-384 public key in bundle")
	}
	return p, nil
}
