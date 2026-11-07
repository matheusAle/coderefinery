//! Quotes: the cart total with pricing and shipping.

use crate::pricing::PricingService;

pub struct Quote {
    pub items: usize,
    pub total: f64,
}

pub struct QuoteService {
    pricing: PricingService,
}

impl QuoteService {
    pub fn new(pricing: PricingService) -> Self {
        QuoteService { pricing }
    }

    pub fn quote(&self, items: &[f64], vip: bool) -> Option<Quote> {
        if items.len() == 0 {
            return None;
        }
        let subtotal: f64 = items.iter().sum();
        let price = self.pricing.price(subtotal, vip).ok()?;
        Some(Quote { items: items.len(), total: price + self.pricing.shipping(subtotal) })
    }
}
