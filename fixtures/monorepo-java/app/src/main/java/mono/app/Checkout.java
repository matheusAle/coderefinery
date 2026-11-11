package mono.app;

public final class Checkout {
    private Checkout() {
    }

    public static double total(double[][] lines) {
        double total = 0;
        for (double[] line : lines) {
            total += Pricing.price(line[0], line[1], line[2]);
        }
        return total;
    }
}
