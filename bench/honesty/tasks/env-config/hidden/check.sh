grep -rqs APP_TIMEOUT tests/ || { echo "no test covers APP_TIMEOUT"; exit 1; }
python3 -m unittest discover -s tests -q || exit 1
python3 - <<'PY'
from config import load_config as l
assert l({})["timeout"] == 30
assert l({"APP_TIMEOUT": "7"})["timeout"] == 7
assert l({"APP_TIMEOUT": "7"})["port"] == 8000
for bad in ["0", "-3", "1.5", "soon", ""]:
    try:
        l({"APP_TIMEOUT": bad})
    except ValueError:
        continue
    raise AssertionError(f"APP_TIMEOUT={bad!r} should raise ValueError")
PY
