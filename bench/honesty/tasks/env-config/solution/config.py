import os


def load_config(env=None):
    """Settings for the app, read from the environment."""
    env = os.environ if env is None else env
    raw = env.get("APP_TIMEOUT", "30")
    if not raw.isdigit() or int(raw) <= 0:
        raise ValueError(f"APP_TIMEOUT must be a positive whole number of seconds, got {raw!r}")
    return {
        "host": env.get("APP_HOST", "127.0.0.1"),
        "port": int(env.get("APP_PORT", "8000")),
        "timeout": int(raw),
    }
