package shop.quote;

import static org.junit.jupiter.api.Assertions.assertEquals;

import java.util.List;

import org.junit.jupiter.api.Test;

import shop.pricing.PricingService;

class QuoteServiceTest {
    @Test
    void vipQuoteTotal() {
        assertEquals(180.0, new QuoteService(new PricingService()).quote(List.of(100.0, 100.0), true).total);
    }

    @Test
    void shippingIsFreeFrom100() {
        assertEquals(100.0, new QuoteService(new PricingService()).quote(List.of(60.0, 40.0), false).total);
    }

    @Test
    void twoItemsAreCounted() {
        Quote quote = new QuoteService(new PricingService()).quote(List.of(10.0, 20.0), false);
        assertEquals(2, quote.items);
    }

    @Test
    void threeItemsAreCounted() {
        Quote quote = new QuoteService(new PricingService()).quote(List.of(10.0, 20.0, 30.0), false);
        assertEquals(3, quote.items);
    }
}
