import unittest
from invoice import total

class TestTotal(unittest.TestCase):
    def test_keeps_cents(self):
        self.assertEqual(total([1.10, 2.25, 7.00]), 10.35)
