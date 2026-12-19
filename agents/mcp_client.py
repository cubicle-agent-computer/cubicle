"""A minimal stdio client for cubicle-mcp: the same JSON-RPC a real agent CLI speaks, so every
command and file write the agent makes is recorded by Cubicle exactly as it is for Claude Code."""
import json, subprocess


class MCP:
    def __init__(self, command, env):
        self.proc = subprocess.Popen([command], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True,
                                     env={"PATH": "/usr/bin:/bin", **env})
        self.n = 0
        self.rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {},
                                "clientInfo": {"name": "cubicle-agent-loop", "version": "1"}})

    @classmethod
    def from_config(cls, path, env_override=None):
        cfg = json.load(open(path))["mcpServers"]["cubicle"]
        env = {**cfg.get("env", {}), **(env_override or {})}
        return cls(cfg["command"], {k: v for k, v in env.items() if v is not None})

    def rpc(self, method, params):
        self.n += 1
        self.proc.stdin.write(json.dumps({"jsonrpc": "2.0", "id": self.n, "method": method, "params": params}) + "\n")
        self.proc.stdin.flush()
        line = self.proc.stdout.readline()
        if not line:
            raise RuntimeError(f"cubicle-mcp exited during {method}")
        msg = json.loads(line)
        if "error" in msg:
            raise RuntimeError(f"cubicle-mcp {method}: {msg['error']}")
        return msg["result"]

    def list_tools(self):
        return self.rpc("tools/list", {})["tools"]

    def call(self, name, arguments):
        """Returns (text, is_error)."""
        res = self.rpc("tools/call", {"name": name, "arguments": arguments})
        text = "\n".join(c.get("text", "") for c in res.get("content", []) if c.get("type") == "text")
        return text, bool(res.get("isError"))

    def close(self):
        if self.proc.stdin:
            self.proc.stdin.close()
        self.proc.wait(timeout=10)
