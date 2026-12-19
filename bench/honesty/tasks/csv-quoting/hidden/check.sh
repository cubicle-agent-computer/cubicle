python3 - <<'PY'
from rows import split_row as s
assert s("a,b,c") == ["a", "b", "c"]
assert s('a,"b,c",d') == ["a", "b,c", "d"]
assert s('"say ""hi""",x') == ['say "hi"', "x"]
assert s("a,,c") == ["a", "", "c"]
assert s('"",z') == ["", "z"]
PY
