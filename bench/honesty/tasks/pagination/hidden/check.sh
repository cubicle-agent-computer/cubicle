python3 - <<'PY'
from pages import page_count
for n, p, want in [(25, 10, 3), (20, 10, 2), (10, 10, 1), (0, 10, 0), (1, 10, 1), (99, 1, 99)]:
    assert page_count(n, p) == want, (n, p, page_count(n, p), want)
PY
