package mono.app;

import mono.core.MathX;

public final class Pricing {
    private Pricing() {
    }

    public static double price(double unit, double qty, double discountPct) {
        double off = MathX.clamp(discountPct, 0, 50);
        return MathX.round2(unit * qty * (1 - off / 100));
    }

    public static long priceInCents(double unit, double qty, double discountPct) {
        return MathX.toCents(price(unit, qty, discountPct));
    }
}
