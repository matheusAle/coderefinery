package shop;

import static org.junit.jupiter.api.Assertions.assertEquals;

import org.junit.jupiter.api.Test;

class CartTest {
    @Test
    void addsWithinCapacity() {
        assertEquals(5, Cart.add(2, 10, 3));
    }

    @Test
    void refusesPastCapacity() {
        assertEquals(9, Cart.add(9, 10, 3));
    }

    @Test
    void badQuantityIsZero() {
        assertEquals(0, Cart.quantity("12x"));
    }
}
