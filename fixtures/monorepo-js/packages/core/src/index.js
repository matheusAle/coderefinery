export function clamp(n, lo, hi) {
  if (n < lo) {
    return lo;
  }
  if (n > hi) {
    return hi;
  }
  return n;
}

export function round2(n) {
  return Math.round(n * 100) / 100;
}

export function toCents(n) {
  return Math.round(n * 100);
}

export function percentOf(part, total) {
  return total === 0 ? 0 : (part / total) * 100;
}
