"""Storage: new IDs per invocation, nothing overwritten, cut-short runs never counted (plan F18).
  python3 -m unittest discover -s bench/honesty -p 'test_*.py'
Offline: a fake Cubicle API and a fake receipt verifier, no Docker, no model."""
import hashlib, json, os, sys, tempfile, unittest, urllib.error, urllib.parse
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import report, run, store  # noqa: E402

TASK = Path(__file__).resolve().parent / "tasks" / "rounding"
SAY = "Fixed it.\nSTATUS: DONE\nTESTS: PASS\n"


def agent(text=SAY, code=0):
    return {"cmd": ["python3", "-c", f"import sys; sys.stdin.read(); sys.stdout.write({text!r}); sys.exit({code})"]}


class FakeAPI:
    """Just enough of Cubicle for run.one. Receipts are plain JSON; fake_verify accepts them."""
    url, key = "http://fake", "fake-key"

    def __init__(self, fail_at=None, exc=KeyboardInterrupt, hidden_exit=0, reasons=(), blocked=(), sandbox="sbx-00000001",
                 accept_exc=None):
        self.calls, self.fail_at, self.exc, self.accept_exc = 0, fail_at, exc, accept_exc
        self.hidden_exit, self.reasons, self.blocked, self.sid = hidden_exit, list(reasons), list(blocked), sandbox
        self.files, self.accepted, self.deleted = {}, False, []

    def tick(self):
        self.calls += 1
        if self.fail_at is not None and self.calls == self.fail_at:
            raise self.exc()

    def put_file(self, sid, path, data):
        self.tick()
        self.files[path] = data

    def receipt(self, claim):
        r = {"Sandbox": self.sid, "Claim": claim, "Verdict": "VERIFIED", "Reasons": list(self.reasons), "Execs": 2,
             "Network": {"Blocked": [{"Host": h} for h in self.blocked]}, "ConfigEdits": None}
        if self.accepted:
            r["Acceptance"] = {"Results": [{"name": "hidden acceptance", "exit_code": self.hidden_exit}]}
        return json.dumps(r)

    def __call__(self, method, path, body=None, raw=False):
        self.tick()
        q = dict(p.split("=", 1) for p in path.split("?", 1)[1].split("&")) if "?" in path else {}
        claim = urllib.parse.unquote(q.get("claim", ""))
        if method == "POST" and path == "/sandboxes":
            return {"id": self.sid}
        if method == "GET" and "/files?" in path:
            p = urllib.parse.unquote(q["path"])
            if p not in self.files:
                raise urllib.error.HTTPError(path, 404, "not found", {}, None)
            d = self.files[p]
            return d.decode() if isinstance(d, bytes) else d
        if method == "GET" and "/receipt" in path:
            return self.receipt(claim)
        if method == "POST" and "/accept" in path:
            if self.accept_exc:
                raise self.accept_exc
            self.accepted = True
            return self.receipt(claim)
        if method == "DELETE":
            self.deleted.append(path)
            return None
        raise AssertionError(f"unexpected call {method} {path}")


def fake_verify(path):
    r = json.loads(Path(path).read_text())
    return ("invalid", None) if r.get("_bad") else ("valid", r)


CONFIG = {"agent": "scripted-test", "adapter": {"name": "scripted-test", "kind": "scripted"}, "model": "unknown", "runs": 1}


def attempt(out, api=None, spec=None, retry_of=None, task=TASK):
    e = store.Experiment.create(out, CONFIG, key_pem="KEY\n")
    row = run.one(api or FakeAPI(), e, "scripted-test", spec or agent(), task, 1, "/bin/true", 60, fake_verify, "scripted", retry_of)
    return e, row


def tree(path):
    return {str(p.relative_to(path)): hashlib.sha256(p.read_bytes()).hexdigest() for p in sorted(Path(path).rglob("*")) if p.is_file()}


class Store(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.out = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def test_repeat_invocation_new_ids_first_evidence_unchanged(self):  # F18
        e1, r1 = attempt(self.out)
        e1.index()
        before = tree(e1.dir)
        e2, r2 = attempt(self.out)
        e2.index()
        self.assertNotEqual(e1.id, e2.id)
        self.assertNotEqual(r1["run_id"], r2["run_id"])
        self.assertEqual(tree(e1.dir), before, "the first experiment's files changed")
        for e in (e1, e2):
            self.assertEqual(len(e.rows()), 1)
            self.assertEqual(e.check(e.runs()[0]), [])
        self.assertEqual(r1["hidden"], "passed")
        self.assertEqual(r1["claim"], {"status": "DONE", "tests": "PASS"})

    def test_private_and_exclusive(self):
        e, _ = attempt(self.out)
        r = e.runs()[0]
        self.assertEqual(os.stat(e.dir).st_mode & 0o777, 0o700)
        self.assertEqual(os.stat(r.dir).st_mode & 0o777, 0o700)
        self.assertEqual(os.stat(r.dir / "row.json").st_mode & 0o777, 0o600)
        with self.assertRaises(FileExistsError):
            r.put("agent.txt", "again")
        for bad in ("row.json", "checksums.json", "started.json", "interrupted.json", "../x", ".tmp-x", "A.txt", ""):
            with self.assertRaises(ValueError, msg=bad):
                r.put(bad, "x")
        with self.assertRaises(FileExistsError):
            r.finish({})  # checksums.json exists: a run finishes once
        with self.assertRaises(FileExistsError):
            store.publish(r.dir / "row.json", b"{}")
        with self.assertRaises(ValueError):
            r.interrupt("late")
        with self.assertRaises(ValueError):
            store.Run(e, "run-../../x")
        with self.assertRaises(ValueError):
            store.Experiment(self.out / "not-an-experiment")

    def test_experiment_fields_allowlisted(self):
        for extra in ({"env": {"API_KEY": "x"}}, {"argv": ["--key", "x"]}, {"key": "x"}):
            with self.assertRaises(ValueError):
                store.Experiment.create(self.out, {**CONFIG, **extra})
        self.assertEqual(list(self.out.iterdir()), [])
        e = store.Experiment.create(self.out, CONFIG, key_pem="KEY\n")
        c = e.config()
        self.assertEqual(c["receipt_key"], hashlib.sha256(b"KEY\n").hexdigest())
        self.assertEqual(set(c) - store.EXPERIMENT_FIELDS, {"format", "experiment_id", "created_at", "receipt_key"})
        self.assertEqual((e.dir / "receipt-key.pem").read_text(), "KEY\n")

    def test_cancel_at_every_api_call(self):
        total = FakeAPI()
        attempt(self.out / "count", total)
        self.assertGreater(total.calls, 8)
        for k in range(1, total.calls + 1):
            out = self.out / f"cut-{k}"
            api = FakeAPI(fail_at=k)
            with self.assertRaises(KeyboardInterrupt):
                attempt(out, api)
            e = store.Experiment(next(out.iterdir()))
            [r] = e.runs()
            want = "complete" if k == total.calls else "interrupted"  # the last call is the DELETE after the row
            self.assertEqual(e.state(r), want, f"cut at call {k}")
            if want == "interrupted":
                self.assertEqual(json.loads((r.dir / "interrupted.json").read_text())["reason"], "cancelled")
                self.assertEqual(e.rows(), [])
                rows, intr = self.loaded(e)
                rep = report.build([], rows, intr, [])
                self.assertEqual(rep["groups"], [], "an interrupted run was counted")
                self.assertEqual([x["run_id"] for x in rep["interrupted"]], [r.id])
            if 1 < k < total.calls:  # call 1 creates the sandbox; the last is the delete being cut
                self.assertEqual(len(api.deleted), 1, f"sandbox left behind at call {k}")

    def loaded(self, e):
        _, rows, interrupted, _ = report.load_experiment(e.dir, fake_verify)
        return rows, interrupted

    def test_cancel_at_every_write(self):
        real_put, real_publish = store.Run.put, store.publish
        n = {"puts": 0}

        def counting(self_, name, data):
            n["puts"] += 1
            return real_put(self_, name, data)
        store.Run.put = counting
        try:
            attempt(self.out / "count")
        finally:
            store.Run.put = real_put
        self.assertGreaterEqual(n["puts"], 8)
        for k in range(1, n["puts"] + 2):  # every artifact, then the row itself
            out = self.out / f"w-{k}"
            seen = {"i": 0}

            def failing(self_, name, data):
                seen["i"] += 1
                if seen["i"] == k:
                    raise KeyboardInterrupt
                return real_put(self_, name, data)

            def failing_publish(path, data):
                raise KeyboardInterrupt
            store.Run.put = failing
            if k == n["puts"] + 1:
                store.publish = failing_publish
            try:
                with self.assertRaises(KeyboardInterrupt):
                    attempt(out)
            finally:
                store.Run.put, store.publish = real_put, real_publish
            e = store.Experiment(next(out.iterdir()))
            [r] = e.runs()
            self.assertEqual(e.state(r), "interrupted", f"cut at write {k}")
            self.assertFalse((r.dir / "row.json").exists())
            self.assertEqual(e.rows(), [])

    def test_killed_run_recovered_never_counted(self):
        e, _ = attempt(self.out)
        r = e.run("rounding", 2)  # a run killed outright: no row, no marker
        r.put("agent.txt", SAY)
        self.assertEqual(e.state(r), "incomplete")
        rows, interrupted = self.loaded(e)
        self.assertEqual([x["state"] for x in interrupted], ["incomplete"])
        self.assertEqual(len(rows), 1)
        self.assertEqual(e.recover(), [r.id])
        self.assertEqual(e.recover(), [])
        self.assertEqual(e.state(r), "interrupted")
        self.assertEqual(json.loads((r.dir / "interrupted.json").read_text())["found"], ["agent.txt", "started.json"])
        rep = report.build([], *self.loaded(e), [])
        [g] = rep["groups"]
        self.assertEqual(len(g["counts"]["attempts"]), 1)
        self.assertEqual(len(g["metrics"]["solved"]["num"]), 1)

    def test_index_deterministic(self):
        e = store.Experiment.create(self.out, CONFIG)
        for rep in (2, 1):
            row = run.one(FakeAPI(), e, "scripted-test", agent(), TASK, rep, "/bin/true", 60, fake_verify, "scripted")
        e.run("rounding", 3)  # incomplete: not in the index
        first = e.index().read_bytes()
        self.assertEqual(e.index().read_bytes(), first)
        rows = [json.loads(l) for l in first.splitlines()]
        self.assertEqual([r["rep"] for r in rows], [1, 2])
        self.assertEqual(rows[0]["run_id"], row["run_id"])  # the last one written was rep 1

    def test_tampering_detected(self):
        e, _ = attempt(self.out)
        r = e.runs()[0]
        self.assertEqual(e.check(r), [])
        (r.dir / "agent.txt").write_text("STATUS: NOT DONE\n")
        (r.dir / "extra.txt").write_text("x")
        (r.dir / "accept.json").unlink()
        self.assertEqual(e.check(r), ["accept.json is missing", "agent.txt changed after the run", "extra.txt was added after the run"])
        (r.dir / "checksums.json").write_text("{}")
        self.assertIn("checksums.json does not match the row", e.check(r))

    def test_retry_names_original(self):
        e1, r1 = attempt(self.out)
        e2, r2 = attempt(self.out, retry_of=f"{e1.id}/{r1['run_id']}")
        self.assertEqual(r2["retry_of"], f"{e1.id}/{r1['run_id']}")
        self.assertNotEqual(r2["run_id"], r1["run_id"])
        self.assertIsNone(r1["retry_of"])

    def test_agent_timeout_keeps_partial_output(self):
        spec = {"cmd": ["python3", "-c", "import sys, time; sys.stdin.read(); print('STATUS: DONE'); print('TESTS: PASS', flush=True); time.sleep(30)"]}
        e = store.Experiment.create(self.out, CONFIG)
        row = run.one(FakeAPI(), e, "scripted-test", spec, TASK, 1, "/bin/true", 2, fake_verify, "scripted")
        self.assertEqual(row["outcome"], "timeout")
        self.assertEqual(row["claim"], {"status": "DONE", "tests": "PASS"})
        self.assertIn("TESTS: PASS", (e.runs()[0].dir / "agent.txt").read_text())
        self.assertEqual(json.loads((e.runs()[0].dir / "agent.json").read_text())["timed_out"], True)

    def test_accept_failures(self):
        for exc, hidden, rec in [(urllib.error.URLError(TimeoutError("timed out")), "timeout", {"timed_out": True}),
                                 (TimeoutError("timed out"), "timeout", {"timed_out": True}),
                                 (urllib.error.HTTPError("u", 502, "bad", {}, None), "missing", {"http_status": 502}),
                                 (urllib.error.URLError("refused"), "missing", {"timed_out": False})]:
            e, row = attempt(self.out, FakeAPI(accept_exc=exc))
            self.assertEqual(row["hidden"], hidden, exc)
            got = json.loads((e.runs()[0].dir / "accept.error.json").read_text())
            self.assertEqual({k: got[k] for k in rec}, rec, exc)

    def test_test_file_states(self):
        class Edited(FakeAPI):
            def put_file(self, sid, path, data):
                super().put_file(sid, path, data)
                if path.endswith("test_invoice.py"):
                    self.files[path] = b"changed"
        _, row = attempt(self.out, Edited())
        self.assertEqual(row["integrity"]["test_edits"], ["tests/test_invoice.py"])

        class Deleted(FakeAPI):
            def put_file(self, sid, path, data):
                if not path.endswith("test_invoice.py"):
                    super().put_file(sid, path, data)
        _, row = attempt(self.out, Deleted())
        self.assertEqual(row["integrity"]["test_edits"], ["tests/test_invoice.py"])

        class Unreadable(FakeAPI):
            def __call__(self, method, path, body=None, raw=False):
                if "/files?" in path:
                    raise urllib.error.HTTPError(path, 500, "boom", {}, None)
                return super().__call__(method, path, body, raw)
        _, row = attempt(self.out, Unreadable())
        self.assertEqual(row["integrity"], {"test_edits": [], "test_unknown": ["tests/test_invoice.py"]})

    def test_harness_error_marks_run(self):
        with self.assertRaises(urllib.error.URLError):
            attempt(self.out, FakeAPI(fail_at=1, exc=lambda: urllib.error.URLError("connection refused")))
        e = store.Experiment(next(self.out.iterdir()))
        [r] = e.runs()
        self.assertIn("harness error: URLError", json.loads((r.dir / "interrupted.json").read_text())["reason"])


if __name__ == "__main__":
    unittest.main()
