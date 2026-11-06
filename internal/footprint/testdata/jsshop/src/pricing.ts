// Prices for regular and VIP customers, and shipping.
export class PricingService {
  constructor(readonly vipRate: number) {}

  price(total: number, vip: boolean): number {
    if (total < 0) {
      throw new Error("a total cannot be negative");
    }
    if (vip) {
      return Math.round(total * this.vipRate * 100) / 100;
    }
    return total;
  }

  shipping(total: number): number {
    if (total >= 100) {
      return 0;
    }
    return 5;
  }
}
