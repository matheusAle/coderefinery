from shop.pricing import PricingService
from shop.quote import QuoteService


def test_vip_quote_total():
    assert QuoteService(PricingService()).quote([100, 100], True)["total"] == 180


def test_shipping_is_free_from_100():
    assert QuoteService(PricingService()).quote([60, 40], False)["total"] == 100


def test_two_items_are_counted():
    quote = QuoteService(PricingService()).quote([10, 20], False)
    assert quote["items"] == 2


def test_three_items_are_counted():
    quote = QuoteService(PricingService()).quote([10, 20, 30], False)
    assert quote["items"] == 3
