import { clamp, round2, toCents } from '@m/core';

export function price(unit, qty, discountPct) {
  const off = clamp(discountPct, 0, 50);
  return round2(unit * qty * (1 - off / 100));
}

export function priceInCents(unit, qty, discountPct) {
  return toCents(price(unit, qty, discountPct));
}
