# Crypto posture (evidence pack v0)

Last reviewed: 4 Dec 2026. Machine-readable version: [cbom.cdx.json](cbom.cdx.json) (CycloneDX 1.6 CBOM). PLAN §4.6 item 1.

**RSA-2048 has not been broken.** Cubicle uses no RSA anywhere. The table below is every cryptographic use in the code as of v0.11.0, with where it lives so it can be checked.

| Use | Algorithm | Where | Quantum-safe? | Plan |
|---|---|---|---|---|
| Audit log integrity (hash chain) | SHA-256 | `api/audit/audit.go` | Yes (hash; Grover halves to 128-bit) | Keep |
| Receipt signatures | ECDSA P-384 / SHA-384, in a DSSE envelope; `sig_alg` signed in the payload | `api/receipt/sign.go` | No | Add ML-DSA-65 as a second signature (§4.6 item 3) |
| Receipt key id, manifest and tree digests | SHA-256 | `api/receipt/sign.go`, `api/main.go` | Yes | Keep |
| TLS on intercepted connections (secret injection), both legs | TLS 1.2+ (1.3 preferred), key exchange **X25519MLKEM768** (hybrid post-quantum) by default, recorded per connection in receipts | `proxy/mitm.go` | Yes, when both sides support it | Done: receipts list classical-only connections (v0.12) |
| Leaf certificates for intercepted hosts | ECDSA P-256, 24 h validity, signed by the local egress CA | `proxy/mitm.go` | No (short-lived, local trust only) | ML-DSA certificates once clients support them |
| Egress CA | ECDSA P-256 (OpenSSL), trusted only inside sandboxes | `infra/local/egress.sh` | No | Move to KMS or a short-lived CA on AWS |
| Tunnelled HTTPS (no secret) | End to end between the agent and the server; the proxy doesn't terminate it, but records the negotiated group from the plaintext ServerHello | `proxy/kx.go` | Depends on the two ends; receipts list classical-only destinations | Done (v0.12) |
| Admin and API tokens | Constant-time comparison of random tokens | `proxy/main.go`, `api/main.go` | n/a | Replace with workload identity on AWS |
| Release download checks | SHA-512 (gVisor tarball) | `infra/local/up.sh` | Yes | Keep |
| On AWS (not yet applied) | KMS ECC_NIST_P384 sign key for receipts; KMS AES-256 for S3, EKS secrets and Secrets Manager | `infra/aws/` | Signing: no; storage: yes | Track AWS KMS ML-DSA keys |

## Standard vendor questions

- **Do you use RSA?** No.
- **Do you support hybrid post-quantum key exchange?** Yes, X25519MLKEM768 by default on every connection the proxy terminates, recorded per connection in each receipt.
- **Are your signatures post-quantum?** Not yet. Receipts are ECDSA P-384 today, with the algorithm inside the signed payload so a second ML-DSA-65 signature can be added without a format change.
- **What's your migration date?** ML-DSA receipt signatures after the first pilot, well ahead of NIST IR 8547's 2030 deprecation.
