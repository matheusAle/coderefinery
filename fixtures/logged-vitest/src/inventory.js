// Logged errors fixture: every test passes, yet the code logs.

export function reserve(stock, wanted) {
  if (wanted > stock) {
    console.error(`cannot reserve ${wanted} items: only ${stock} left`);
    return 0;
  }
  return wanted;
}

export function legacyTotal(prices) {
  console.warn("legacyTotal is deprecated: use total()");
  return prices.reduce((sum, p) => sum + p, 0);
}

export function refresh(cache) {
  Promise.reject(new Error(`refresh failed for cache ${cache.id}`));
  return cache.items;
}
