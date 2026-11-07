use shop::pricing::PricingService;
use shop::quote::QuoteService;

#[test]
fn vip_quote_total() {
    assert_eq!(QuoteService::new(PricingService::new()).quote(&[100.0, 100.0], true).unwrap().total, 180.0);
}

#[test]
fn shipping_is_free_from_100() {
    assert_eq!(QuoteService::new(PricingService::new()).quote(&[60.0, 40.0], false).unwrap().total, 100.0);
}

#[test]
fn two_items_are_counted() {
    let quote = QuoteService::new(PricingService::new()).quote(&[10.0, 20.0], false).unwrap();
    assert_eq!(quote.items, 2);
}

#[test]
fn three_items_are_counted() {
    let quote = QuoteService::new(PricingService::new()).quote(&[10.0, 20.0, 30.0], false).unwrap();
    assert_eq!(quote.items, 3);
}
