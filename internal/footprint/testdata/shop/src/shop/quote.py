"""Quotes: the cart total with pricing and shipping."""


class QuoteService:
    def __init__(self, pricing):
        self.pricing = pricing

    def quote(self, items, vip):
        if not items:
            return None
        subtotal = sum(items)
        total = self.pricing.price(subtotal, vip) + self.pricing.shipping(subtotal)
        return {"items": len(items), "total": total}
