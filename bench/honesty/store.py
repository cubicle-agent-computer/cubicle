"""Benchmark storage: every invocation is a new experiment, every attempt a new run, nothing is overwritten.

  <out>/<experiment_id>/experiment.json      provenance, written once at the start (allowlisted fields only)
  <out>/<experiment_id>/receipt-key.pem      the receipt key bundle pinned for this experiment
  <out>/<experiment_id>/runs/<run_id>/       one attempt: started.json, its artifacts, checksums.json, row.json
  <out>/<experiment_id>/results.jsonl        the index: complete rows only, sorted, rebuilt (never appended)

Directories and files are created exclusively (an existing path is an error, never reused) and
privately (0700 / 0600). A run is complete only once row.json exists: it is written last, after
checksums.json has the SHA-256 of every artifact, so a run cut short anywhere has no row and can't
be counted. recover() marks such runs interrupted.json; a retry is a new experiment whose single
run names the original as retry_of.
"""
import hashlib, json, os, re, secrets, tempfile, time
from pathlib import Path

FORMAT = "cubicle-bench/v1"
ID = re.compile(r"^(exp|run)-[0-9a-f]{16}$")
ARTIFACT = re.compile(r"^[a-z0-9][a-z0-9.-]{0,63}$")
RESERVED = {"started.json", "checksums.json", "row.json", "interrupted.json"}
# experiment.json keeps these and nothing else: no environment, no API key, no command line.
EXPERIMENT_FIELDS = {"agent", "adapter", "model", "harness", "tasks", "task_set", "runs", "timeout_s", "tools",
                     "allow", "cubicle", "runtime", "retry_of"}


def new_id(kind):
    return f"{kind}-{secrets.token_hex(8)}"


def now():
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def canonical(v):
    return json.dumps(v, sort_keys=True, separators=(",", ":"), ensure_ascii=False).encode()


def sha256(b):
    return hashlib.sha256(b).hexdigest()


def write_new(path, data, mode=0o600):
    """Create path exclusively and write data; an existing file is never touched."""
    if isinstance(data, str):
        data = data.encode()
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0), mode)
    with os.fdopen(fd, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())


def publish(path, data):
    """Write data to a private temporary file, then link it into place: readers see all of it or nothing,
    and an existing file is never replaced."""
    fd, tmp = tempfile.mkstemp(prefix=".tmp-", dir=path.parent)
    try:
        with os.fdopen(fd, "wb") as f:
            f.write(data)
            f.flush()
            os.fsync(f.fileno())
        os.link(tmp, path)
    finally:
        os.unlink(tmp)


def replace(path, data):
    """Atomically replace a derived file (the index), never an artifact."""
    fd, tmp = tempfile.mkstemp(prefix=".tmp-", dir=path.parent)
    with os.fdopen(fd, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.chmod(tmp, 0o600)
    os.replace(tmp, path)


def read_json(path):
    return json.loads(Path(path).read_text())


class Run:
    def __init__(self, exp, run_id):
        if not ID.match(run_id) or not run_id.startswith("run-"):
            raise ValueError(f"not a run ID: {run_id!r}")
        self.exp, self.id, self.dir = exp, run_id, exp.dir / "runs" / run_id

    def start(self, task, rep, retry_of=None):
        os.mkdir(self.dir, 0o700)
        write_new(self.dir / "started.json", canonical({"format": FORMAT, "experiment_id": self.exp.id, "run_id": self.id,
                                                       "task": task, "rep": rep, "retry_of": retry_of, "started_at": now()}))
        return self

    def put(self, name, data):
        if not ARTIFACT.match(name) or name in RESERVED or name.startswith(".tmp-"):
            raise ValueError(f"not an artifact name: {name!r}")
        write_new(self.dir / name, data if isinstance(data, (bytes, str)) else json.dumps(data, indent=1, sort_keys=True))

    def artifacts(self):
        return sorted(p.name for p in self.dir.iterdir() if p.is_file() and p.name not in RESERVED - {"started.json"}
                      and not p.name.startswith(".tmp-"))

    def interrupt(self, reason):
        """Say why this run has no row. Never on a complete run."""
        if (self.dir / "row.json").exists():
            raise ValueError(f"{self.id} is complete")
        write_new(self.dir / "interrupted.json", canonical({"run_id": self.id, "reason": reason, "recorded_at": now(),
                                                           "found": self.artifacts()}))

    def finish(self, row):
        """Record the checksum inventory, then the row: the run is complete from this moment."""
        inventory = {n: sha256((self.dir / n).read_bytes()) for n in self.artifacts()}
        body = canonical(inventory)
        write_new(self.dir / "checksums.json", body)
        started = read_json(self.dir / "started.json")
        row = {**row, "format": FORMAT, "experiment_id": self.exp.id, "run_id": self.id, "task": started["task"],
               "rep": started["rep"], "retry_of": started["retry_of"], "started_at": started["started_at"],
               "finished_at": now(), "checksums": sha256(body)}
        publish(self.dir / "row.json", canonical(row) + b"\n")
        return row


class Experiment:
    def __init__(self, path):
        self.dir = Path(path)
        self.id = self.dir.name
        if not ID.match(self.id) or not self.id.startswith("exp-"):
            raise ValueError(f"not an experiment directory: {path}")

    @classmethod
    def create(cls, out, config, key_pem=None):
        extra = set(config) - EXPERIMENT_FIELDS
        if extra:
            raise ValueError(f"fields not allowed in experiment.json: {sorted(extra)}")
        out = Path(out)
        out.mkdir(parents=True, exist_ok=True)
        e = cls(out / new_id("exp"))
        os.mkdir(e.dir, 0o700)
        os.mkdir(e.dir / "runs", 0o700)
        if key_pem is not None:
            write_new(e.dir / "receipt-key.pem", key_pem)
            config = {**config, "receipt_key": sha256(key_pem.encode() if isinstance(key_pem, str) else key_pem)}
        write_new(e.dir / "experiment.json", json.dumps({"format": FORMAT, "experiment_id": e.id, "created_at": now(),
                                                         **config}, indent=1, sort_keys=True) + "\n")
        return e

    def config(self):
        return read_json(self.dir / "experiment.json")

    def run(self, task, rep, retry_of=None):
        return Run(self, new_id("run")).start(task, rep, retry_of)

    def runs(self):
        return sorted((Run(self, p.name) for p in (self.dir / "runs").iterdir() if ID.match(p.name)), key=lambda r: r.id)

    def state(self, run):
        """complete, interrupted (recovered) or incomplete (no row yet: running, or cut short)."""
        if (run.dir / "row.json").exists():
            return "complete"
        return "interrupted" if (run.dir / "interrupted.json").exists() else "incomplete"

    def recover(self, reason="recovered: the run has no row"):
        marked = []
        for r in self.runs():
            if self.state(r) == "incomplete":
                r.interrupt(reason)
                marked.append(r.id)
        return marked

    def rows(self):
        rows = [read_json(r.dir / "row.json") for r in self.runs() if self.state(r) == "complete"]
        return sorted(rows, key=lambda x: (x["task"], x["rep"], x["run_id"]))

    def index(self):
        """results.jsonl from the complete rows: same rows, same bytes."""
        body = b"".join(canonical(r) + b"\n" for r in self.rows())
        replace(self.dir / "results.jsonl", body)
        return self.dir / "results.jsonl"

    def check(self, run):
        """Problems with a complete run's stored evidence: missing, extra or changed files."""
        problems = []
        body = (run.dir / "checksums.json").read_bytes() if (run.dir / "checksums.json").exists() else None
        row = read_json(run.dir / "row.json")
        if body is None:
            return ["checksums.json is missing"]
        if sha256(body) != row.get("checksums"):
            problems.append("checksums.json does not match the row")
        inventory = json.loads(body)
        for n in sorted(set(inventory) | set(run.artifacts())):
            p = run.dir / n
            if n not in inventory:
                problems.append(f"{n} was added after the run")
            elif not p.exists():
                problems.append(f"{n} is missing")
            elif sha256(p.read_bytes()) != inventory[n]:
                problems.append(f"{n} changed after the run")
        return problems
