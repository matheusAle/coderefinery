"""Prices for regular and VIP customers, and shipping."""


class PricingService:
    def __init__(self, vip_rate=0.9):
        self.vip_rate = vip_rate

    def price(self, total, vip):
        if total < 0:
            raise ValueError("a total cannot be negative")
        if vip:
            return round(total * self.vip_rate, 2)
        return total

    def shipping(self, total):
        if total >= 100:
            return 0
        return 5
