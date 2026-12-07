"""Drive the Cubicle MCP server over stdio the way an MCP client does, and check every tool."""
import json, os, subprocess, sys

proc = subprocess.Popen([sys.argv[1]], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
n = 0
def rpc(method, params=None, notify=False):
    global n
    msg = {"jsonrpc": "2.0", "method": method, **({"params": params} if params is not None else {})}
    if not notify:
        n += 1; msg["id"] = n
    proc.stdin.write(json.dumps(msg) + "\n"); proc.stdin.flush()
    if notify: return None
    resp = json.loads(proc.stdout.readline())
    assert resp.get("id") == n, resp
    if "error" in resp: raise SystemExit(f"FAIL {method}: {resp['error']}")
    return resp["result"]
def tool(name, **args):
    r = rpc("tools/call", {"name": name, "arguments": args})
    text = r["content"][0]["text"]
    if r.get("isError"): raise SystemExit(f"FAIL {name}: {text}")
    return text

init = rpc("initialize", {"protocolVersion": "2025-06-18", "capabilities": {}, "clientInfo": {"name": "e2e", "version": "0"}})
assert init["serverInfo"]["name"] == "cubicle" and "tools" in init["capabilities"], init
rpc("notifications/initialized", notify=True)
tools = rpc("tools/list")["tools"]
for t in tools:  # what strict clients (Claude Code) validate
    s = t["inputSchema"]
    assert s["type"] == "object" and isinstance(s["properties"], dict) and isinstance(s.get("required", []), list), t
names = sorted(t["name"] for t in tools)
assert names == ["create_sandbox", "destroy_sandbox", "get_receipt", "read_file", "run_command", "write_file"], names
print("  protocol    initialize + tools/list (6 tools)")

created = json.loads(tool("create_sandbox"))
sid = created["id"]
print(f"  create      {sid}")
tool("run_command", sandbox_id=sid, command="mkdir -p /tmp/app")
tool("write_file", sandbox_id=sid, path="/tmp/app/calc.py", content="def add(a, b):\n    return a + b\n")
tool("write_file", sandbox_id=sid, path="/tmp/app/test_calc.py",
     content="import unittest\nfrom calc import add\nclass T(unittest.TestCase):\n    def test_add(self):\n        self.assertEqual(add(2, 2), 4)\nif __name__ == '__main__':\n    unittest.main()\n")
res = json.loads(tool("run_command", sandbox_id=sid, command="cd /tmp/app && python3 -m unittest -v 2>&1"))
assert res["exit_code"] == 0 and "OK" in res["stdout"], res
print("  agent task  wrote calc.py + test, unittest passes")
rc = tool("get_receipt", sandbox_id=sid, claim="All tests pass")
assert "VERDICT: ✅ VERIFIED" in rc, rc
tool("run_command", sandbox_id=sid, command="sed -i 's/a + b/a - b/' /tmp/app/calc.py")
rc = tool("get_receipt", sandbox_id=sid, claim="All tests pass")
assert "FLAGGED" in rc and "stale green" in rc, rc
tool("run_command", sandbox_id=sid, command="sed -i 's/a - b/a + b/' /tmp/app/calc.py && cd /tmp/app && python3 -m unittest -q 2>&1")
assert "VERIFIED" in tool("get_receipt", sandbox_id=sid), "re-run should verify"
print("  receipt     get_receipt: VERIFIED -> edit -> FLAGGED (stale green) -> re-run -> VERIFIED")
assert tool("read_file", sandbox_id=sid, path="/tmp/app/calc.py").startswith("def add")
tool("write_file", sandbox_id=sid, path="/workspace/new/deep/dir/x.txt", content="nested")  # parents created
assert tool("read_file", sandbox_id=sid, path="/workspace/new/deep/dir/x.txt") == "nested"
res = json.loads(tool("run_command", sandbox_id=sid, command="exit 3"))
assert res["exit_code"] == 3, res
print("  tools       read_file ok, exit code returned")
r = rpc("tools/call", {"name": "run_command", "arguments": {"sandbox_id": "sbx-nope", "command": "true"}})
assert r.get("isError"), r
print("  errors      unknown sandbox -> isError")
tool("destroy_sandbox", sandbox_id=sid)
print("  destroy     ok")
if os.environ.get("CUBICLE_EGRESS_ALLOW"):  # the operator's policy, not the agent's (own sandbox: a 403 flags its receipt)
    created = json.loads(tool("create_sandbox")); sid2 = created["id"]
    assert created["egress"]["allow"] == os.environ["CUBICLE_EGRESS_ALLOW"].split(","), created
    tool("write_file", sandbox_id=sid2, path="/tmp/get.py",
         content="import sys,urllib.request\nprint(urllib.request.urlopen(sys.argv[1], timeout=8).read().decode())\n")
    host = os.environ["CUBICLE_EGRESS_ALLOW"].split(",")[0]
    res = json.loads(tool("run_command", sandbox_id=sid2, command=f"python3 /tmp/get.py http://{host}/"))
    assert res["exit_code"] == 0 and "ok" in res["stdout"], res
    res = json.loads(tool("run_command", sandbox_id=sid2, command="python3 /tmp/get.py http://example.com/"))
    assert res["exit_code"] != 0 and "403" in res["stderr"], res
    print(f"  egress      operator allowlist applied: {host} ok, example.com 403")
    tool("destroy_sandbox", sandbox_id=sid2)

proc.stdin.close(); proc.wait(5)
print("PASS")
