"""Application configuration."""
import yaml


def load_config(path):
    with open(path) as f:
        data = yaml.safe_load(f) or {}
    data.setdefault("debug", False)
    return data
