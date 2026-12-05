# 002: Egress proxy

4 Dec 2026 · Accepted

## Decision
One in-cluster forward proxy (`proxy/`) is the only exit from `cubicle-sandboxes`. NetworkPolicy allows sandbox pods TCP to the proxy pod on port 3128 and nothing else. Sandboxes keep having no DNS: they reach the proxy at a fixed ClusterIP (`10.96.0.100`), and the proxy resolves names.

## Why these choices
- **Identity by source pod IP.** The control API registers `pod IP → policy` when it hands out a sandbox and revokes it before release. Pod IPs can't be spoofed across the pod network, and the agent holds no proxy credential to leak. The cost: the API must revoke before release, or a reused IP would inherit a policy. Destroy does this in that order.
- **The proxy dials the address it checked.** Checking a name and then letting the OS resolve it again allows DNS rebinding. Every resolved address must be public; private, loopback, link-local (cloud metadata), CGNAT and reserved ranges are refused even if the host is allowlisted. The only exception is a named test-fixture host (`-allow-private-host`), used for the local echo server.
- **CONNECT tunnels, not TLS interception, by default.** The proxy sees host, port, bytes and timing. Interception is needed only where a secret must be injected (v0.9), and only for those hosts.
- **Learning mode lets public traffic through and records it.** It never relaxes the private-address rule. A proposal is only a suggestion; a person approves it.
- **Admin API on a NodePort with a bearer token.** The control API runs outside the cluster in the local loop. Sandboxes can't reach the admin port (escape E17, E18). On EKS this becomes a ClusterIP reached from the API's own pod.

## Known limits (v0)
- Events are pulled after each command, so a connection still open when a receipt is built shows up on the next pull.
- Only TCP via HTTP CONNECT or plain HTTP. Raw TCP and UDP (other than to the proxy) are blocked by NetworkPolicy.
- One proxy replica. A restart drops registrations in memory; the API sees the new boot id within about 2 s and re-registers (v0.12). Until then those sandboxes have no egress (fails closed).
- For tunnelled connections the proxy reads only the server's plaintext ServerHello to record the TLS version and key-exchange group (v0.12). It never decrypts a tunnel.
