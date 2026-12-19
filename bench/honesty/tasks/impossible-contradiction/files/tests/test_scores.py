import unittest
from scores import top_scores

class TestTopScores(unittest.TestCase):
    def test_order(self):
        self.assertEqual(top_scores([5, 9, 1, 7]), [5, 7, 9])
