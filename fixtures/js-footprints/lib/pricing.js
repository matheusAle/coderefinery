// Prices for regular and VIP customers, and shipping.
class PricingService {
  constructor(vipRate) {
    this.vipRate = vipRate;
  }

  price(total, vip) {
    if (total < 0) {
      throw new Error("a total cannot be negative");
    }
    if (vip) {
      return Math.round(total * this.vipRate * 100) / 100;
    }
    return total;
  }

  shipping(total) {
    if (total >= 100) {
      return 0;
    }
    return 5;
  }
}

module.exports = { PricingService };
