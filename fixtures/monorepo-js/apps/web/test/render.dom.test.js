import { expect, test } from 'vitest';
import { renderPrice } from '../src/render.js';

test('renderPrice writes the price into the element', () => {
  const el = document.createElement('span');
  renderPrice(el, 4, 2, 0);
  expect(el.textContent).toBe('$8.00');
});
