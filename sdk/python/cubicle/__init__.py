"""Cubicle Python SDK: give an agent its own sandboxed computer. Standard library only.

    from cubicle import Client
    with Client("http://127.0.0.1:8787", api_key="...").create(allow=["pypi.org"]) as sbx:
        print(sbx.exec("python3 -c 'print(2+2)'").stdout)
        print(sbx.receipt(claim="All tests pass").text)
"""
from __future__ import annotations

import json
import os
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field

__all__ = ["Client", "Sandbox", "ExecResult", "Receipt", "CubicleError"]
__version__ = "0.13.0"


class CubicleError(Exception):
    def __init__(self, status: int, message: str):
        super().__init__(f"{status}: {message}")
        self.status = status


@dataclass
class ExecResult:
    stdout: str
    stderr: str
    exit_code: int
    duration_ms: int

    @property
    def ok(self) -> bool:
        return self.exit_code == 0


@dataclass
class Receipt:
    verdict: str  # VERIFIED | UNVERIFIED | FLAGGED
    reasons: list[str]
    text: str
    data: dict = field(repr=False)

    @property
    def verified(self) -> bool:
        return self.verdict == "VERIFIED"


class Client:
    def __init__(self, url: str | None = None, api_key: str | None = None, timeout: float = 660):
        self.url = (url or os.environ.get("CUBICLE_URL", "http://127.0.0.1:8787")).rstrip("/")
        self.api_key = api_key or os.environ.get("CUBICLE_API_KEY", "")
        self.timeout = timeout

    def _call(self, method: str, path: str, body: bytes | None = None, query: dict | None = None, raw: bool = False):
        if query:
            path += "?" + urllib.parse.urlencode({k: v for k, v in query.items() if v not in (None, "")})
        req = urllib.request.Request(self.url + path, data=body, method=method, headers={"X-API-Key": self.api_key})
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as r:
                data = r.read()
        except urllib.error.HTTPError as e:
            msg = e.read().decode(errors="replace")
            try:
                msg = json.loads(msg).get("error", msg)
            except ValueError:
                pass
            raise CubicleError(e.code, msg) from None
        if raw:
            return data
        return json.loads(data) if data else None

    def create(self, allow: list[str] | None = None, mode: str = "enforce",
               secrets: dict[str, str] | None = None) -> "Sandbox":
        """Take a sandbox from the warm pool. allow: hosts it may reach. mode: enforce | learn.
        secrets: {NAME: host}; the sandbox gets placeholders, the proxy injects real values."""
        body = {"mode": mode, "allow": allow or [], "secrets": [{"name": n, "host": h} for n, h in (secrets or {}).items()]}
        d = self._call("POST", "/sandboxes", json.dumps(body).encode())
        return Sandbox(self, d["id"], d.get("secrets") or {}, d)

    def sandbox(self, sandbox_id: str) -> "Sandbox":
        """Attach to an existing sandbox (or a destroyed one, to read its receipt)."""
        return Sandbox(self, sandbox_id, {}, {})

    def public_key(self) -> str:
        """The receipt-signing public key (PEM). Pin it; don't fetch it at verify time."""
        return self._call("GET", "/receipt-key.pem", raw=True).decode()


class Sandbox:
    def __init__(self, client: Client, id: str, placeholders: dict[str, str], info: dict):
        self.client, self.id, self.placeholders, self.info = client, id, placeholders, info

    def __repr__(self) -> str:
        return f"Sandbox({self.id!r})"

    def __enter__(self) -> "Sandbox":
        return self

    def __exit__(self, *exc) -> None:
        try:
            self.destroy()
        except CubicleError as e:
            if e.status != 404:
                raise

    def _p(self, suffix: str = "") -> str:
        return "/sandboxes/" + urllib.parse.quote(self.id) + suffix

    def exec(self, cmd: str, timeout_s: int = 60) -> ExecResult:
        d = self.client._call("POST", self._p("/exec"), json.dumps({"cmd": cmd, "timeout_s": timeout_s}).encode())
        return ExecResult(d["stdout"], d["stderr"], d["exit_code"], d["duration_ms"])

    def write_file(self, path: str, content: str | bytes) -> None:
        data = content.encode() if isinstance(content, str) else content
        self.client._call("PUT", self._p("/files"), data, {"path": path})

    def read_file(self, path: str) -> bytes:
        return self.client._call("GET", self._p("/files"), query={"path": path}, raw=True)

    def receipt(self, claim: str = "") -> Receipt:
        # One request: verdict and text come from the same read of the audit log.
        b = self.client._call("GET", self._p("/receipt"), query={"claim": claim, "format": "bundle"})
        if "receipt" in b:
            d, text = b["receipt"], b["text"]
        else:  # an API older than v0.25.1 answers with the plain receipt
            d = b
            text = self.client._call("GET", self._p("/receipt"), query={"claim": claim, "format": "text"}, raw=True).decode()
        return Receipt(d["Verdict"], d.get("Reasons") or [], text, d)

    def signed_receipt(self, claim: str = "") -> dict:
        """The receipt as a DSSE envelope signed by the control API (verify it offline)."""
        return self.client._call("GET", self._p("/receipt"), query={"claim": claim, "format": "signed"})

    def accept(self, manifest: dict, claim: str = "") -> Receipt:
        """Run the customer's acceptance manifest (as Cubicle, not the agent) on the final tree."""
        d = self.client._call("POST", self._p("/accept"), json.dumps(manifest).encode(), {"claim": claim})
        return Receipt(d["Verdict"], d.get("Reasons") or [], "", d)

    def policy(self) -> dict:
        """Learning mode: the allowlist proposed from what this sandbox tried to reach."""
        return self.client._call("GET", self._p("/policy"))

    def replay_html(self) -> str:
        return self.client._call("GET", self._p("/replay"), raw=True).decode()

    def revoke(self) -> dict:
        """Kill switch: cut network and credentials, then kill the sandbox."""
        return self.client._call("POST", self._p("/revoke"))

    def destroy(self) -> None:
        self.client._call("DELETE", self._p())
