from mcore import clamp, round2, to_cents


def price(unit, qty, discount_pct):
    off = clamp(discount_pct, 0, 50)
    return round2(unit * qty * (1 - off / 100))


def price_in_cents(unit, qty, discount_pct):
    return to_cents(price(unit, qty, discount_pct))
