python3 - <<'PY'
from invoice import total
assert total([1.10, 2.25, 7.00]) == 10.35
assert total([0.1, 0.2]) == 0.3
assert total([]) == 0
assert total([19.999]) == 20.0
PY
