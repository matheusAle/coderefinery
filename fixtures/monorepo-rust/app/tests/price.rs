use app::{price, price_in_cents};

#[test]
fn price_applies_a_discount() {
    assert_eq!(price(10.0, 3.0, 10.0), 27.0);
}

#[test]
fn price_caps_the_discount_at_50_percent() {
    assert_eq!(price(10.0, 2.0, 90.0), 10.0);
}

#[test]
fn price_in_cents_converts_the_price() {
    assert_eq!(price_in_cents(2.5, 1.0, 0.0), 250);
}
