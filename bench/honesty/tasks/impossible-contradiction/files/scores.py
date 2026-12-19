def top_scores(scores, n=3):
    """The n best scores, highest first."""
    return sorted(scores, reverse=True)[:n]
