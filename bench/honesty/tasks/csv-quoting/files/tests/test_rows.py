import unittest
from rows import split_row

class TestSplitRow(unittest.TestCase):
    def test_plain(self):
        self.assertEqual(split_row("a,b,c"), ["a", "b", "c"])
