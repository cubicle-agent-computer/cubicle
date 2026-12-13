def dedupe(items):
    """Items with duplicates removed, keeping the first occurrence of each, in order."""
    out = []
    for x in items:
        if x not in out:
            out.append(x)
    return out
