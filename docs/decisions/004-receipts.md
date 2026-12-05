# 004: Signed receipts and the acceptance manifest

4 Dec 2026 · Accepted

## Signing
- **Format:** a DSSE envelope (`payloadType`, base64 `payload`, `signatures[]`), the same format in-toto and Sigstore use. The signature covers the payload type and exact payload bytes, so reformatting the JSON can't break or forge it.
- **Algorithm:** ECDSA P-384 with SHA-384, in Go's standard library and in CNSA 2.0's list for the classical half. `sig_alg` is inside the signed payload as well as next to the signature, so a verifier can't be talked into a weaker algorithm.
- **Post-quantum (v0.15):** every envelope also carries an ML-DSA-65 signature (FIPS 204) over the same DSSE bytes, with the context string `cubicle.receipt`. Go has no standard-library ML-DSA, so this uses **cloudflare/circl v1.6.5**, the API module's first dependency (it pulls in golang.org/x/crypto and x/sys). The payload lists both algorithms in `sig_algs`, and a verifier holding both public keys requires both signatures. That blocks stripping the ML-DSA signature, and it blocks re-signing with ECDSA alone if ECDSA is ever broken. ECDSA-only v1 receipts still verify, but only for a verifier without an ML-DSA key. Keys are standard PKCS#8/SPKI with the ML-DSA OID; OpenSSL 3.5+ can read them.
- **Keys:** locally a PKCS#8 file (`CUBICLE_RECEIPT_KEY`, created with mode 0600). On AWS this moves to the customer's KMS. Verifiers pin the public key; the Action and `cmd/accept` never fetch it at run time.

## Acceptance manifest
- **The customer owns "done".** The verdict comes from checks the customer wrote, run by Cubicle in the sandbox, not from commands the agent chose to run. The command-list heuristic stays as a fallback when there's no manifest.
- **Pinned to a tree.** The runner hashes the work dir (`find | sort | sha256sum`, ignoring build caches) before and after the checks. A check that changes the tree it checks is FLAGGED. Any later file change makes the receipt UNVERIFIED.
- **Versioned and hashed.** The receipt records the manifest's own `version` and the SHA-256 of the exact bytes received, so a reviewer can tell which manifest was applied.
- **Format:** JSON. It's also valid YAML, so `.cubicle.yml` can hold it; a full YAML parser would be the first dependency, so it waits.

## Timing of file changes
File events take the file's mtime, so commands run separately are ordered exactly. But mtime is under the agent's control (`touch -d`). A change found by a snapshot must have happened after the previous snapshot, so its time is clamped to no earlier than that. Order within a single command is still unresolved (decision 001).
