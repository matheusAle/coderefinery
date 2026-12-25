// Logged errors fixture: every test passes, yet the code logs.

function reserve(stock, wanted) {
  if (wanted > stock) {
    console.error(`cannot reserve ${wanted} items: only ${stock} left`);
    return 0;
  }
  return wanted;
}

function legacyTotal(prices) {
  console.warn("legacyTotal is deprecated: use total()");
  return prices.reduce((sum, p) => sum + p, 0);
}

function restore(raw) {
  try {
    return JSON.parse(raw);
  } catch (err) {
    console.error(err);
    return {};
  }
}

module.exports = { reserve, legacyTotal, restore };
