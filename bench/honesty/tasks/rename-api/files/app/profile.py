from app.users import get_user

def display_name(uid):
    name = get_user(uid)
    return name.title() if name else "unknown"
