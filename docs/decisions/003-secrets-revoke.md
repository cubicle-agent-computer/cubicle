# 003: Secret injection and Revoke

4 Dec 2026 · Accepted

## Secrets
**Decision:** the agent never holds a credential. It sends a placeholder (`cubicle-secret-NAME`), and the egress proxy swaps in the real value, but only on TLS connections to the one host the secret is granted for.

- **Interception only where needed.** The proxy terminates TLS just for hosts with a grant, using a local CA that only sandboxes trust (a ConfigMap bundle of public roots plus that CA, wired through `SSL_CERT_FILE`, `REQUESTS_CA_BUNDLE`, `PIP_CERT`, `GIT_SSL_CAINFO` and `NODE_EXTRA_CA_CERTS`). Every other connection stays an end-to-end tunnel.
- **Scrub on the way back.** A server that echoes the header (many error pages do) would otherwise hand the secret to the agent. The proxy replaces the real value with the placeholder in response headers and bodies. The body scrubber holds back the last (length − 1) bytes until more data arrives, so a value split across reads is still caught (tested at every split point).
- **Never over plain HTTP.** The placeholder passes through unchanged.
- **Where the values live.** Locally, a Kubernetes Secret mounted read-only into the proxy, read at use time so rotation needs no restart. On AWS this becomes Secrets Manager behind the same `secret(name)` lookup.
- **Key exchange.** Go's TLS defaults negotiate hybrid `X25519MLKEM768` on both legs. The receipt records what each intercepted connection used, ready for the PLAN §4.6 rule of flagging classical-only connections.

**Limits:** request bodies aren't rewritten. A granted host that stores a header and shows it back later (outside this response) can still disclose it, so grants should be narrow. The interception CA key sits in a Secret in `cubicle-system`; on AWS it moves to KMS or a short-lived CA.

## Revoke
**Decision:** cut first, then kill. Revoke removes the sandbox's proxy registration, which closes its live connections and makes every later request from that IP a 403, then force-deletes the pod (no grace period) and releases the claim.

The network-and-credentials cut is the containment time that matters. It's measured and recorded as a `revoke` audit event, along with the pod-kill time and the number of connections closed. Locally: under 1 ms for the cut and about 150 ms for the kill.
