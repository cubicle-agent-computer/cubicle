# Cubicle mutation engine: runs inside the sandbox (no network), stdlib only.
# Reads one JSON request on stdin: the commit's files, the changed lines per Python file, the
# approved checks and limits. Writes one JSON report on stdout. It plants one small bug at a
# time in a changed line, runs the approved checks on a fresh copy of the tree, and records
# whether any check noticed. Source is only tokenized and parsed to make mutants; the project
# code runs only through the approved checks.
import ast, base64, hashlib, io, itertools, json, os, shutil, signal, subprocess, sys, tempfile, time, tokenize

FORMAT = "cubicle-mutate-engine/v1"
SWAP = {"==": "!=", "!=": "==", "<": "<=", "<=": "<", ">": ">=", ">=": ">",
        "+": "-", "-": "+", "*": "/", "/": "*", "//": "/", "+=": "-=", "-=": "+="}
NAMES = {"True": "False", "False": "True", "and": "or", "or": "and"}
MAXLINE = 200


def out(obj, code=0):
    sys.stdout.write(json.dumps(obj, sort_keys=True))
    sys.stdout.flush()
    sys.exit(code)


def safe(path):
    parts = path.split("/")
    return path and not path.startswith("/") and all(p not in ("", ".", "..") for p in parts)


def mutants_for(path, src, lines):
    """Yields every valid mutant of the given 1-based lines, in order. Candidates are kept as
    edits, not text, and each mutated source is dropped once parsed, so memory stays near one
    copy of the file however many candidates there are."""
    text = src.decode("utf-8")
    rows = text.split("\n")
    want = set(lines)
    found = []

    def add(row, c0, c1, new, op):
        found.append((row, c0, op, c1, new))

    toks = list(tokenize.tokenize(io.BytesIO(src).readline))
    for i, t in enumerate(toks):
        (r0, c0), (r1, c1) = t.start, t.end
        if r0 not in want or r0 != r1:
            continue
        if t.type == tokenize.OP and t.string in SWAP:
            add(r0, c0, c1, SWAP[t.string], "swap " + t.string)
        elif t.type == tokenize.NAME and t.string in NAMES:
            add(r0, c0, c1, NAMES[t.string], "swap " + t.string)
        elif t.type == tokenize.NAME and t.string in ("if", "elif"):
            add(r0, c0, c1, t.string + " not", "negate " + t.string)
        elif t.type == tokenize.NAME and t.string == "not":
            nxt = toks[i + 1] if i + 1 < len(toks) else None
            if nxt and nxt.start[0] == r0:
                add(r0, c0, nxt.start[1], "", "drop not")
        elif t.type == tokenize.NUMBER and t.string.isdigit():
            n = int(t.string)
            add(r0, c0, c1, str(1 if n == 0 else 0 if n == 1 else n + 1), "change " + t.string)
        elif t.type == tokenize.NAME and t.string == "return":
            # return EXPR -> return None, for a return that fits on this line
            j = i + 1
            while j < len(toks) and toks[j].type not in (tokenize.NEWLINE, tokenize.COMMENT):
                j += 1
            if j < len(toks) and toks[j].start[0] == r0 and i + 1 < j and toks[i + 1].string != "None":
                add(r0, c1, toks[j].start[1], " None", "return None")
    tree = ast.parse(src)
    for node in ast.walk(tree):
        # A if C else B -> A, and -> B: drop the guard
        if isinstance(node, ast.IfExp) and node.lineno in want and node.end_lineno == node.lineno:
            for part, op in ((node.body, "keep the if-branch"), (node.orelse, "keep the else-branch")):
                if part.lineno == node.lineno and part.end_lineno == node.lineno:
                    seg = ast.get_source_segment(text, part)
                    line = rows[node.lineno - 1]
                    b = len(line.encode("utf-8")[:node.col_offset].decode("utf-8"))
                    e = len(line.encode("utf-8")[:node.end_col_offset].decode("utf-8"))
                    add(node.lineno, b, e, seg, op)
    del tree, toks
    seen = set()
    for row, col, op, c1, rep in sorted(found):
        line = rows[row - 1]
        if line[col:c1] == rep:
            continue
        new = line[:col] + rep + line[c1:]
        key = (row, hashlib.sha256(new.encode("utf-8", "surrogatepass")).digest())
        if key in seen:
            continue
        try:
            ast.parse("\n".join(rows[:row - 1] + [new] + rows[row:]))
        except (SyntaxError, ValueError):
            continue
        seen.add(key)
        yield {"path": path, "line": row, "col": col, "op": op,
               "original": line[:MAXLINE], "mutated": new[:MAXLINE], "_new": new}


def mutated_source(src, row, new):
    rows = src.decode("utf-8").split("\n")
    return "\n".join(rows[:row - 1] + [new] + rows[row:])


def plan_for(targets, sources, limit):
    """The first limit mutants, and whether there were more. Generation stops at one past
    the limit: that one only says the plan was cut."""
    def every():
        for path, lines in sorted(targets.items()):
            if path not in sources:
                out({"format": FORMAT, "error": "target not in the tree"}, 3)
            try:
                yield from mutants_for(path, sources[path], lines)
            except (SyntaxError, ValueError, UnicodeDecodeError, tokenize.TokenError):
                out({"format": FORMAT, "error": "cannot parse " + path}, 3)
    plan = list(itertools.islice(every(), limit + 1))
    return plan[:limit], len(plan) > limit


ENV = {"PATH": "/usr/local/bin:/usr/bin:/bin", "HOME": "/tmp", "LANG": "C.UTF-8", "PYTHONDONTWRITEBYTECODE": "1"}


def run_checks(workdir, checks, timeout):
    """None if every check passed, else (name, how): the first check that noticed."""
    for c in checks:
        p = subprocess.Popen(["/bin/sh", "-c", c["run"]], cwd=workdir, env=ENV, stdin=subprocess.DEVNULL,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
        try:
            rc = p.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            os.killpg(p.pid, signal.SIGKILL)
            p.wait()
            return c["name"], "timeout"
        finally:
            try:
                os.killpg(p.pid, signal.SIGKILL)  # nothing a check started outlives it
            except ProcessLookupError:
                pass
        if rc != 0:
            return c["name"], "exit %d" % rc
    return None


def fresh(orig, workdir):
    for name in os.listdir(workdir):
        p = os.path.join(workdir, name)
        if os.path.isdir(p) and not os.path.islink(p):
            shutil.rmtree(p)
        else:
            os.unlink(p)
    for name in os.listdir(orig):
        s, d = os.path.join(orig, name), os.path.join(workdir, name)
        if os.path.isdir(s):
            shutil.copytree(s, d, symlinks=True)
        else:
            shutil.copy2(s, d)


def main():
    req = json.load(sys.stdin)
    workdir, checks = req["workdir"], req["checks"]
    timeout, limit = req["check_timeout_s"], req["max_mutants"]
    orig = tempfile.mkdtemp(prefix="cubicle-orig-")
    sources = {}
    for f in req["files"]:
        if not safe(f["path"]):
            out({"format": FORMAT, "error": "unsafe path"}, 3)
        data = base64.b64decode(f["b64"], validate=True)
        dst = os.path.join(orig, f["path"])
        os.makedirs(os.path.dirname(dst), exist_ok=True)
        with open(dst, "xb") as fh:
            fh.write(data)
        sources[f["path"]] = data
    plan, truncated = plan_for(req["targets"], sources, limit)
    fresh(orig, workdir)
    t0 = time.monotonic()
    noticed = run_checks(workdir, checks, timeout)
    if noticed:
        out({"format": FORMAT, "baseline": "failed", "baseline_check": noticed[0], "mutants": []})
    report = []
    for m in plan:
        fresh(orig, workdir)
        with open(os.path.join(workdir, m["path"]), "w", encoding="utf-8", newline="") as fh:
            fh.write(mutated_source(sources[m["path"]], m["line"], m.pop("_new")))
        noticed = run_checks(workdir, checks, timeout)
        m["outcome"] = "killed" if noticed else "survived"
        m["killed_by"] = noticed[0] if noticed else ""
        m["how"] = noticed[1] if noticed else ""
        report.append(m)
    out({"format": FORMAT, "baseline": "passed", "baseline_check": "", "mutants": report,
         "truncated": truncated, "seconds": round(time.monotonic() - t0, 1)})


if __name__ == "__main__":
    main()
