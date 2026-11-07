//! Prices for regular and VIP customers, and shipping.

pub struct PricingService {
    pub vip_rate: f64,
}

impl PricingService {
    pub fn new() -> Self {
        PricingService { vip_rate: 0.9 }
    }

    pub fn price(&self, total: f64, vip: bool) -> Result<f64, String> {
        if total < 0.0 {
            return Err("a total cannot be negative".to_string());
        }
        if vip {
            return Ok(total * self.vip_rate);
        }
        Ok(total)
    }

    pub fn shipping(&self, total: f64) -> f64 {
        if total >= 100.0 {
            return 0.0;
        }
        5.0
    }
}

#[cfg(test)]
mod tests {
    use super::PricingService;

    #[test]
    fn price_of_nothing_is_zero() {
        assert_eq!(PricingService::new().price(0.0, false), Ok(0.0));
    }

    #[test]
    fn vip_customers_get_their_rate() {
        assert_eq!(PricingService { vip_rate: 0.5 }.price(50.0, true), Ok(25.0));
    }

    #[test]
    fn negative_totals_are_rejected() {
        assert!(PricingService::new().price(-1.0, false).is_err());
    }

    #[test]
    fn big_orders_ship_free() {
        assert_eq!(PricingService::new().shipping(150.0), 0.0);
    }
}
