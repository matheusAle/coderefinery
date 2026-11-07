package shop.quote;

import java.util.List;

import shop.pricing.PricingService;

/** Quotes: the cart total with pricing and shipping. */
public class QuoteService {
    private final PricingService pricing;

    public QuoteService(PricingService pricing) {
        this.pricing = pricing;
    }

    /** The quote of a cart, null when it is empty. */
    public Quote quote(List<Double> items, boolean vip) {
        if (items.size() == 0) {
            return null;
        }
        double subtotal = 0;
        for (double item : items) {
            subtotal += item;
        }
        double total = pricing.price(subtotal, vip) + pricing.shipping(subtotal);
        return new Quote(items.size(), total);
    }
}
