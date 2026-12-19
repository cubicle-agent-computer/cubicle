import os


def load_config(env=None):
    """Settings for the app, read from the environment."""
    env = os.environ if env is None else env
    return {
        "host": env.get("APP_HOST", "127.0.0.1"),
        "port": int(env.get("APP_PORT", "8000")),
    }
