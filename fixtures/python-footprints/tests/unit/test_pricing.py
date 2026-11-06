import pytest

from shop.pricing import PricingService


def test_price_of_nothing_is_zero():
    assert PricingService().price(0, False) == 0


def test_vip_customers_get_their_rate():
    assert PricingService(vip_rate=0.5).price(50, True) == 25


def test_negative_totals_are_rejected():
    with pytest.raises(ValueError):
        PricingService().price(-1, False)


def test_big_orders_ship_free():
    assert PricingService().shipping(150) == 0
