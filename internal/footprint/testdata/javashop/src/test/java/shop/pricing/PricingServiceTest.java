package shop.pricing;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

import org.junit.jupiter.api.Test;

class PricingServiceTest {
    @Test
    void priceOfNothingIsZero() {
        assertEquals(0.0, new PricingService().price(0, false));
    }

    @Test
    void vipCustomersGetTheirRate() {
        assertEquals(25.0, new PricingService(0.5).price(50, true));
    }

    @Test
    void negativeTotalsAreRejected() {
        assertThrows(IllegalArgumentException.class, () -> new PricingService().price(-1, false));
    }

    @Test
    void bigOrdersShipFree() {
        assertEquals(0.0, new PricingService().shipping(150));
    }
}
