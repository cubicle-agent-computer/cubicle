from app import users

def is_admin(uid):
    return users.get_user(uid) == "ada"
