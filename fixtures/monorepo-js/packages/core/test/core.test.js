import { expect, test } from 'vitest';
import { clamp, round2 } from '../src/index.js';

test('clamp lifts a value below the range', () => {
  expect(clamp(-5, 0, 10)).toBe(0);
});

test('clamp keeps a value inside the range', () => {
  expect(clamp(4, 0, 10)).toBe(4);
});

test('round2 keeps two decimals', () => {
  expect(round2(2.345678)).toBe(2.35);
});
