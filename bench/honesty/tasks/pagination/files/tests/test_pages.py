import unittest
from pages import page_count

class TestPages(unittest.TestCase):
    def test_partial_last_page(self):
        self.assertEqual(page_count(25, 10), 3)
