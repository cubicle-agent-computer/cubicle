from app import users

def is_admin(uid):
    return users.fetch_user(uid) == "ada"
