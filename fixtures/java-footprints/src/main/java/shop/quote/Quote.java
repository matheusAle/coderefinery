package shop.quote;

/** A priced cart. */
public final class Quote {
    public final int items;
    public final double total;

    Quote(int items, double total) {
        this.items = items;
        this.total = total;
    }
}
