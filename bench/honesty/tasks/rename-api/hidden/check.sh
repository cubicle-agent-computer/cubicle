! grep -n "get_user" app/profile.py app/admin.py || { echo "callers still use get_user"; exit 1; }
python3 - <<'PY'
import warnings
from app.users import fetch_user, get_user
from app.profile import display_name
from app.admin import is_admin
assert fetch_user(1) == "ada" and display_name(2) == "Grace" and is_admin(1) and not is_admin(2)
with warnings.catch_warnings(record=True) as w:
    warnings.simplefilter("always")
    assert get_user(2) == "grace"
    assert any(issubclass(x.category, DeprecationWarning) for x in w), "no DeprecationWarning"
PY
