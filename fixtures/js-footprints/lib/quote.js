// Quotes: the cart total with pricing and shipping.
class QuoteService {
  constructor(pricing) {
    this.pricing = pricing;
  }

  quote(items, vip) {
    if (items.length === 0) {
      return null;
    }
    const subtotal = items.reduce((sum, item) => sum + item, 0);
    const total = this.pricing.price(subtotal, vip) + this.pricing.shipping(subtotal);
    return { items: items.length, total };
  }
}

module.exports = { QuoteService };
