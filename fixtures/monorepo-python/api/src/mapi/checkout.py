from mapi.pricing import price


def checkout_total(lines):
    return sum(price(unit, qty, pct) for unit, qty, pct in lines)
