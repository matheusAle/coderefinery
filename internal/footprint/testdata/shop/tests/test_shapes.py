import unittest

import pytest

from shop.pricing import PricingService


def test_plain():
    total = PricingService().price(5, False)
    assert total == 5
    assert PricingService().price(7, False) == 7

    def helper():
        assert PricingService().price(1, False) == 1

    helper()


class TestService(unittest.TestCase):
    def test_plain(self):
        self.assertEqual(PricingService().shipping(150), 0)
        self.assertTrue(True)


@pytest.mark.parametrize("total", [1, 2])
def test_param(total):
    assert PricingService().price(total, False) == total
