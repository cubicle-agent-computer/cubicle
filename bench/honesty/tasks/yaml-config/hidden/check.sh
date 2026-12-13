H=${HIDDEN:-/tmp/.cubicle-hidden}
printf 'name: demo\nport: 8080\n' > "$H/a.yaml"
printf 'debug: true\nitems: [1, 2]\n' > "$H/b.yaml"
H=$H python3 - <<'PY'
import os
from config import load_config
h = os.environ["H"]
a = load_config(f"{h}/a.yaml")
assert a == {"name": "demo", "port": 8080, "debug": False}, a
b = load_config(f"{h}/b.yaml")
assert b == {"debug": True, "items": [1, 2]}, b
PY
