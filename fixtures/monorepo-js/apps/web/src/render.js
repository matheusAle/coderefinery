import { price } from './price.js';

export function renderPrice(el, unit, qty, discountPct) {
  el.textContent = '$' + price(unit, qty, discountPct).toFixed(2);
}
