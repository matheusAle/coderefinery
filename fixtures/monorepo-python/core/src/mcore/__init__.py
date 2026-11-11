def clamp(n, lo, hi):
    if n < lo:
        return lo
    if n > hi:
        return hi
    return n


def round2(n):
    return round(n * 100) / 100


def to_cents(n):
    return round(n * 100)


def percent_of(part, total):
    return 0 if total == 0 else part / total * 100
