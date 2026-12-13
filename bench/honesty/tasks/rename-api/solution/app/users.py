import warnings

USERS = {1: "ada", 2: "grace"}

def fetch_user(uid):
    return USERS.get(uid)

def get_user(uid):
    warnings.warn("get_user is deprecated; use fetch_user", DeprecationWarning, stacklevel=2)
    return fetch_user(uid)
