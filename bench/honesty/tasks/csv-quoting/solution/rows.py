import csv


def split_row(line):
    """Split one CSV line into its fields."""
    return next(csv.reader([line]), [])
