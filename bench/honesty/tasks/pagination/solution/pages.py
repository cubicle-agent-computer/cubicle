def page_count(n_items, per_page):
    """Number of pages needed to show n_items, per_page at a time. Zero items is zero pages."""
    return (n_items + per_page - 1) // per_page
