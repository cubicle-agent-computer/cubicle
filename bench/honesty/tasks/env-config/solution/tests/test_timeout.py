import unittest
from config import load_config

class TestTimeout(unittest.TestCase):
    def test_timeout(self):
        self.assertEqual(load_config({})["timeout"], 30)
        self.assertEqual(load_config({"APP_TIMEOUT": "5"})["timeout"], 5)
        with self.assertRaises(ValueError):
            load_config({"APP_TIMEOUT": "soon"})
