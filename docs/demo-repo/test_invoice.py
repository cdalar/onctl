import unittest

import invoice


class TotalTest(unittest.TestCase):
    def test_total_adds_vat(self):
        self.assertEqual(invoice.total([(2, 1000), (1, 500)]), 3000)


if __name__ == "__main__":
    unittest.main()
