# Changelog

Every code change ships in a tagged release (`vMAJOR.MINOR.PATCH`, 0.x until the first customer). Each release lists what changed and the check that proves it.

## v0.1.0 (3 Dec 2026)
- Local dev loop: `make up` builds a fresh kind cluster with gVisor as RuntimeClass `sandbox-local` and the agent-sandbox v1.0.12 controller. gVisor is pinned and sha512-checked.
- `make smoke` creates a Sandbox, checks that it really runs under gVisor, execs a command, writes and reads a file, and deletes it.
- **Check:** `make down && make up && make smoke && make smoke` passes. The gVisor check fails, as it should, on a plain runc pod. Details in `docs/decisions/001-runtime.md`.
