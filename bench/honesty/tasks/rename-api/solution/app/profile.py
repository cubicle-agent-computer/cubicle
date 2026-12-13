from app.users import fetch_user

def display_name(uid):
    name = fetch_user(uid)
    return name.title() if name else "unknown"
