python3 - <<'PY'
from text import slugify
cases = {"Hello World": "hello-world", "Café au lait": "cafe-au-lait", "  --Rock & Roll!!  ": "rock-roll",
         "Ünïcödé 2026": "unicode-2026", "a___b": "a-b", "": ""}
for t, want in cases.items():
    assert slugify(t) == want, (t, slugify(t), want)
PY
