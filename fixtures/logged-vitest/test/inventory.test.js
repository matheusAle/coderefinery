import { describe, expect, test } from "vitest";
import { legacyTotal, refresh, reserve } from "../src/inventory.js";

describe("reserve", () => {
  test("gives what is in stock", () => {
    expect(reserve(5, 2)).toBe(2);
  });

  test("gives nothing past the stock", () => {
    expect(reserve(3, 7)).toBe(0);
  });
});

test("legacy total sums", () => {
  expect(legacyTotal([1, 2, 3])).toBe(6);
});

test("refresh keeps the items", () => {
  expect(refresh({ id: 42, items: 3 })).toBe(3);
});
