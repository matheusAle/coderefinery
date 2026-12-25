package shop;

import java.util.logging.Logger;

/** Logged errors fixture: every test passes, yet the code logs. */
public class Cart {
    private static final Logger LOG = Logger.getLogger(Cart.class.getName());

    /** Adds items up to the capacity; past it, logs and adds none. */
    public static int add(int size, int capacity, int items) {
        if (size + items > capacity) {
            LOG.severe("cart of " + size + " is full: " + items + " items refused");
            return size;
        }
        return size + items;
    }

    /** Parses a quantity, 0 when it is not a number. */
    public static int quantity(String text) {
        try {
            return Integer.parseInt(text);
        } catch (NumberFormatException e) {
            e.printStackTrace();
            return 0;
        }
    }
}
