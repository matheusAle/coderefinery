import { describe, expect, it } from "vitest";
import { PricingService } from "../../src/pricing";

describe("PricingService", () => {
  it("price of nothing is zero", () => {
    expect(new PricingService(0.9).price(0, false)).toBe(0);
  });

  it("vip customers get their rate", () => {
    expect(new PricingService(0.5).price(50, true)).toBeCloseTo(25);
  });

  it("negative totals are rejected", () => {
    expect(() => new PricingService(0.9).price(-1, false)).toThrow();
  });

  it("big orders ship free", () => {
    expect(new PricingService(0.9).shipping(150)).toBe(0);
  });
});
