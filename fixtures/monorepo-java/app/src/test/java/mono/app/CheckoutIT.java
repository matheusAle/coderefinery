package mono.app;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class CheckoutIT {
    @Test
    void checkoutAddsTheLines() {
        assertEquals(14, Checkout.total(new double[][] {{10, 1, 0}, {4, 2, 50}}));
    }
}
