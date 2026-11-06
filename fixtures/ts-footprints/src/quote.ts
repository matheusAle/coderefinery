// Quotes: the cart total with pricing and shipping.
import { PricingService } from "./pricing";

export interface Quote {
  items: number;
  total: number;
}

export class QuoteService {
  constructor(readonly pricing: PricingService) {}

  quote(items: number[], vip: boolean): Quote | null {
    if (items.length === 0) {
      return null;
    }
    const subtotal = items.reduce((sum, item) => sum + item, 0);
    const total = this.pricing.price(subtotal, vip) + this.pricing.shipping(subtotal);
    return { items: items.length, total };
  }
}
