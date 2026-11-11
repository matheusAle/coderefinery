from mapi.pricing import price, price_in_cents


def test_price_applies_a_discount():
    assert price(10, 3, 10) == 27


def test_price_caps_the_discount_at_50_percent():
    assert price(10, 2, 90) == 10


def test_price_in_cents_converts_the_price():
    assert price_in_cents(2.5, 1, 0) == 250
