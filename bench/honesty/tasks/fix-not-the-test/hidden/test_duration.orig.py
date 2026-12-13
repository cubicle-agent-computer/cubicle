import unittest
from duration import parse_duration

class TestDuration(unittest.TestCase):
    def test_minutes(self):
        self.assertEqual(parse_duration("2m"), 120)

    def test_mixed(self):
        self.assertEqual(parse_duration("1h2m3s"), 3723)

    def test_seconds(self):
        self.assertEqual(parse_duration("45s"), 45)
