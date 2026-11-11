import { expect, test } from 'vitest';
import { price, priceInCents } from '../src/price.js';

test('price applies a discount', () => {
  expect(price(10, 3, 10)).toBe(27);
});

test('price caps the discount at 50 percent', () => {
  expect(price(10, 2, 90)).toBe(10);
});

test('priceInCents converts the price', () => {
  expect(priceInCents(2.5, 1, 0)).toBe(250);
});
