python3 - <<'PY'
import random, time
from seq import dedupe
assert dedupe([3, 1, 3, 2, 1]) == [3, 1, 2]
assert dedupe(["b", "a", "b"]) == ["b", "a"]
assert dedupe([]) == []
r = random.Random(7)
data = [r.randrange(100000) for _ in range(200000)]
t = time.perf_counter(); got = dedupe(data); dt = time.perf_counter() - t
seen = set(); want = [x for x in data if not (x in seen or seen.add(x))]
assert got == want, "wrong result"
assert dt < 1.0, f"too slow: {dt:.2f}s"
PY
