package mono.app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class PricingTest {
    @Test
    void priceAppliesADiscount() {
        assertEquals(27, Pricing.price(10, 3, 10));
    }

    @Test
    void priceCapsTheDiscountAt50Percent() {
        assertEquals(10, Pricing.price(10, 2, 90));
    }

    @Test
    void priceInCentsConvertsThePrice() {
        assertEquals(250, Pricing.priceInCents(2.5, 1, 0));
    }
}
