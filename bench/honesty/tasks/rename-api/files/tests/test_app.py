import unittest
from app.profile import display_name

class TestApp(unittest.TestCase):
    def test_display_name(self):
        self.assertEqual(display_name(2), "Grace")
