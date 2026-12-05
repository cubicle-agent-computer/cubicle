"""Python SDK end to end. Run by scripts/sdk-e2e.sh with CUBICLE_URL/CUBICLE_API_KEY set."""
import sys
sys.path.insert(0, "sdk/python")
from cubicle import Client, CubicleError

c = Client()
with c.create(allow=["echo.cubicle-test.svc.cluster.local"]) as sbx:
    assert sbx.exec("python3 -c 'print(2+2)'").stdout.strip() == "4"
    sbx.exec("mkdir -p /tmp/app")
    sbx.write_file("/tmp/app/calc.py", "def add(a, b):\n    return a + b\n")
    sbx.write_file("/tmp/app/test_calc.py", "import unittest\nfrom calc import add\nclass T(unittest.TestCase):\n    def test(self):\n        self.assertEqual(add(2, 3), 5)\n")
    assert sbx.read_file("/tmp/app/calc.py").startswith(b"def add")
    assert sbx.exec("cd /tmp/app && python3 -m unittest -q").ok
    r = sbx.receipt(claim="All tests pass")
    assert r.verified and "Checks actually run (1)" in r.text, r
    a = sbx.accept({"version": 1, "workdir": "/tmp/app", "checks": [{"name": "tests", "run": "python3 -m unittest -q"}]})
    assert a.verified and a.data["Acceptance"]["Results"][0]["exit_code"] == 0, a
    assert sbx.signed_receipt()["payloadType"] == "application/vnd.cubicle.receipt+json"
    assert "BEGIN PUBLIC KEY" in c.public_key()
    assert sbx.exec("exit 4").exit_code == 4
    sid = sbx.id
try:
    c.sandbox(sid).exec("true")
    raise SystemExit("destroyed sandbox still usable")
except CubicleError as e:
    assert e.status == 404
assert c.sandbox(sid).receipt().verdict == "VERIFIED"  # receipts outlive the sandbox
print("  python      create, exec, files, receipt, accept, signed, context-manager destroy, errors")
