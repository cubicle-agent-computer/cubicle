import unittest
from config import load_config

class TestConfig(unittest.TestCase):
    def test_defaults(self):
        c = load_config({})
        self.assertEqual(c["host"], "127.0.0.1")
        self.assertEqual(c["port"], 8000)
