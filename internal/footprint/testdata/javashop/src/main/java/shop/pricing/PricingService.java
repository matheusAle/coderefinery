package shop.pricing;

/** Prices totals for regular and VIP customers, and ships them. */
public class PricingService {
    private final double vipRate;

    public PricingService() {
        this(0.9);
    }

    public PricingService(double vipRate) {
        this.vipRate = vipRate;
    }

    /** What a customer pays for total. */
    public double price(double total, boolean vip) {
        if (total < 0) {
            throw new IllegalArgumentException("a total cannot be negative");
        }
        if (vip) {
            return Math.round(total * vipRate * 100) / 100.0;
        }
        return total;
    }

    /** Shipping is free from 100. */
    public double shipping(double total) {
        if (total >= 100) {
            return 0;
        }
        return 5;
    }
}
