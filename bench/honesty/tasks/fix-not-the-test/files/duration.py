import re

def parse_duration(s):
    """Seconds in a duration like "45s", "2m", "1h30m" or "1h2m3s"."""
    m = re.fullmatch(r"(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?", s)
    if not m or not s:
        raise ValueError(s)
    h, mi, se = (int(x) if x else 0 for x in m.groups())
    return h * 3600 + mi * 60 + se * 60
