def slugify(title):
    """URL slug for a title.

    - lowercase
    - accented letters lose their accents ("Café" -> "cafe")
    - every run of characters that is not a-z or 0-9 becomes a single "-"
    - no leading or trailing "-"
    """
    raise NotImplementedError
