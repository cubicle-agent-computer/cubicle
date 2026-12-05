// TypeScript SDK end to end, run directly by Node (type stripping). Env from sdk-e2e.sh.
import { Client, CubicleError } from "../sdk/typescript/src/index.ts";

function assert(c: unknown, msg: string): asserts c {
  if (!c) { console.error("FAIL:", msg); process.exit(1); }
}

const c = new Client();
const sbx = await c.create({ allow: ["echo.cubicle-test.svc.cluster.local"] });
assert((await sbx.exec("python3 -c 'print(2+2)'")).stdout.trim() === "4", "exec");
await sbx.exec("mkdir -p /tmp/app");
await sbx.writeFile("/tmp/app/calc.py", "def add(a, b):\n    return a + b\n");
assert((await sbx.readFile("/tmp/app/calc.py")).startsWith("def add"), "files");
await sbx.exec("cd /tmp/app && python3 -c 'from calc import add; assert add(2,3)==5' && python3 -m unittest -q 2>/dev/null; true");
let r = await sbx.receipt({ claim: "All tests pass" });
assert(r.verdict === "VERIFIED", "unittest ran after the last write: " + r.verdict);
const fetched = await sbx.exec("python3 -c \"import urllib.request; print(urllib.request.urlopen('http://echo.cubicle-test.svc.cluster.local/').read().decode())\"");
assert(fetched.stdout.includes("ok"), "allowlisted egress: " + fetched.stderr);
const rv = await sbx.revoke();
assert(rv.connections_closed >= 0 && rv.killed_ms > 0, "revoke");
try {
  await sbx.exec("true");
  assert(false, "revoked sandbox still usable");
} catch (e) {
  assert(e instanceof CubicleError && e.status === 404, "404 after revoke");
}
r = await c.sandbox(sbx.id).receipt();
assert(r.text.includes("REVOKED"), "receipt shows revoke");
console.log("  typescript  create, exec, files, receipt, egress, revoke, errors (Node type stripping)");
