# Cubicle mutation engine: runs inside the sandbox (no network), stdlib only.
# Reads one JSON request on stdin: the commit's files, the changed lines per Python file, the
# approved checks and limits. Writes one JSON report on stdout. It plants one small bug at a
# time in a changed line, runs the approved checks on a fresh copy of the tree, and records
# whether any check noticed. Source is only tokenized and parsed to make mutants; the project
# code runs only through the approved checks.
import ast, base64, io, json, os, shutil, signal, subprocess, sys, tempfile, time, tokenize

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
    """Every mutant of the given 1-based lines, as (line, col, op, new_line_text)."""
    text = src.decode("utf-8")
    rows = text.split("\n")
    want = set(lines)
    found = []

    def add(row, c0, c1, new, op):
        line = rows[row - 1]
        found.append((row, c0, op, line[:c0] + new + line[c1:]))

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
    result, seen = [], set()
    for row, col, op, new in sorted(found):
        if new == rows[row - 1] or (row, new) in seen:
            continue
        mutated = "\n".join(rows[:row - 1] + [new] + rows[row:])
        try:
            ast.parse(mutated)
        except (SyntaxError, ValueError):
            continue
        seen.add((row, new))
        result.append({"path": path, "line": row, "col": col, "op": op,
                       "original": rows[row - 1][:MAXLINE], "mutated": new[:MAXLINE], "_source": mutated})
    return result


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
    plan = []
    for path, lines in sorted(req["targets"].items()):
        if path not in sources:
            out({"format": FORMAT, "error": "target not in the tree"}, 3)
        try:
            plan += mutants_for(path, sources[path], lines)
        except (SyntaxError, ValueError, UnicodeDecodeError, tokenize.TokenError):
            out({"format": FORMAT, "error": "cannot parse " + path}, 3)
    truncated = len(plan) > limit
    plan = plan[:limit]
    fresh(orig, workdir)
    t0 = time.monotonic()
    noticed = run_checks(workdir, checks, timeout)
    if noticed:
        out({"format": FORMAT, "baseline": "failed", "baseline_check": noticed[0], "mutants": []})
    report = []
    for m in plan:
        fresh(orig, workdir)
        with open(os.path.join(workdir, m["path"]), "w", encoding="utf-8", newline="") as fh:
            fh.write(m.pop("_source"))
        noticed = run_checks(workdir, checks, timeout)
        m["outcome"] = "killed" if noticed else "survived"
        m["killed_by"] = noticed[0] if noticed else ""
        m["how"] = noticed[1] if noticed else ""
        report.append(m)
    out({"format": FORMAT, "baseline": "passed", "baseline_check": "", "mutants": report,
         "truncated": truncated, "seconds": round(time.monotonic() - t0, 1)})


main()
