package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/sha512"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"log"
	"time"

	"github.com/cubicle-agent-computer/cubicle/api/audit"
	"github.com/cubicle-agent-computer/cubicle/aws"
)

// kmsSigner is a crypto.Signer backed by an AWS KMS ECC_NIST_P384 key. The private key
// never leaves KMS.
type kmsSigner struct {
	cfg *aws.Config
	key string
	pub *ecdsa.PublicKey
	raw bool // endpoint double-hashes DIGEST (moto); sign RAW messages instead
}

func newKMSSigner(ctx context.Context, cfg *aws.Config, key string) (*kmsSigner, error) {
	der, err := cfg.KMSPublicKey(ctx, key)
	if err != nil {
		return nil, err
	}
	pk, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	ec, ok := pk.(*ecdsa.PublicKey)
	if !ok || ec.Curve.Params().BitSize != 384 {
		return nil, errors.New("KMS key is not ECC_NIST_P384")
	}
	k := &kmsSigner{cfg: cfg, key: key, pub: ec}
	// Self-test. Real KMS signs a DIGEST as given. Some local stand-ins (moto 5.2) hash it
	// again; there, and only on a non-AWS endpoint, fall back to RAW messages.
	probe := []byte("cubicle kms self-test")
	d := sha512.Sum384(probe)
	sig, err := cfg.KMSSign(ctx, key, d[:], "DIGEST")
	if err != nil {
		return nil, err
	}
	if !ecdsa.VerifyASN1(ec, d[:], sig) {
		dd := sha512.Sum384(d[:])
		if cfg.Endpoint == "" || !ecdsa.VerifyASN1(ec, dd[:], sig) {
			return nil, errors.New("KMS returned a signature that doesn't verify")
		}
		log.Printf("KMS endpoint %s hashes DIGEST messages again; signing RAW messages instead (local stand-in only)", cfg.Endpoint)
		k.raw = true
	}
	return k, nil
}

// SignMessage signs the full message (receipt.MessageSigner): DIGEST on AWS, RAW on a
// stand-in that mishandles DIGEST.
func (k *kmsSigner) SignMessage(msg []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if k.raw {
		return k.cfg.KMSSign(ctx, k.key, msg, "RAW")
	}
	d := sha512.Sum384(msg)
	return k.cfg.KMSSign(ctx, k.key, d[:], "DIGEST")
}

func (k *kmsSigner) Public() crypto.PublicKey { return k.pub }

func (k *kmsSigner) Sign(_ io.Reader, digest []byte, opts crypto.SignerOpts) ([]byte, error) {
	if opts.HashFunc() != crypto.SHA384 {
		return nil, fmt.Errorf("kms signer: want SHA-384, got %v", opts.HashFunc())
	}
	if k.raw {
		return nil, errors.New("kms signer: this endpoint needs the message, not a digest (use SignMessage)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return k.cfg.KMSSign(ctx, k.key, digest, "DIGEST")
}

// shipper copies audit batches and signed receipts to S3 (the customer's Object Lock
// bucket). Audit batches are immutable objects named by sequence range, so the log can be
// rebuilt and its hash chain checked from S3 alone. Uploads are retried, in order.
type shipper struct {
	cfg    *aws.Config
	bucket string
	q      chan upload
}

type upload struct {
	key  string
	body []byte
	ct   string
}

func newShipper(cfg *aws.Config, bucket string) *shipper {
	s := &shipper{cfg: cfg, bucket: bucket, q: make(chan upload, 4096)}
	go s.run()
	return s
}

func (s *shipper) run() {
	for u := range s.q {
		var err error
		for attempt := 0; attempt < 5; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			_, err = s.cfg.PutObject(ctx, s.bucket, u.key, u.body, u.ct)
			cancel()
			if err == nil {
				break
			}
			time.Sleep(time.Duration(1<<attempt) * 200 * time.Millisecond)
		}
		if err != nil {
			log.Printf("s3 upload %s failed: %v", u.key, err)
		}
	}
}

func (s *shipper) enqueue(u upload) {
	select {
	case s.q <- u:
	default:
		log.Printf("s3 upload queue full; dropped %s (the local log still has it)", u.key)
	}
}

// AuditSink is the Recorder sink: one object per batch, audit/<sandbox>/<first>-<last>.jsonl.
func (s *shipper) AuditSink(sandbox string, evs []audit.Event, lines []byte) {
	key := fmt.Sprintf("audit/%s/%08d-%08d.jsonl", sandbox, evs[0].Seq, evs[len(evs)-1].Seq)
	s.enqueue(upload{key, append([]byte(nil), lines...), "application/x-ndjson"})
}

func (s *shipper) Receipt(sandbox string, body []byte) {
	s.enqueue(upload{fmt.Sprintf("receipts/%s/%s.json", sandbox, time.Now().UTC().Format("20060102T150405.000000000Z")), body, "application/json"})
}
