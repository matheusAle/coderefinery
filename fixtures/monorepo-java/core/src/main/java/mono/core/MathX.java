package mono.core;

public final class MathX {
    private MathX() {
    }

    public static double clamp(double n, double lo, double hi) {
        if (n < lo) {
            return lo;
        }
        if (n > hi) {
            return hi;
        }
        return n;
    }

    public static double round2(double n) {
        return Math.round(n * 100) / 100.0;
    }

    public static long toCents(double n) {
        return Math.round(n * 100);
    }

    public static double percentOf(double part, double total) {
        return total == 0 ? 0 : part / total * 100;
    }
}
