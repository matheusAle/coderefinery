import { describe, expect, it } from "vitest";
import * as kitchen from "../src/kitchen";
import { PricingService as Pricing } from "../src/pricing";
import { QuoteService } from "../src/quote.js";
import { twice } from "../src/kitchen";

function service() {
  return new QuoteService(new Pricing(0.9));
}

describe("quotes", () => {
  describe("vip", () => {
    it("pays less", () => {
      expect(service().quote([100], true)!.total).toBe(90);
      expect(service().quote([100], true)!.total).toBe(90);
      expect(1 + 1).toBe(2);
      const quote = service().quote([1], false);
      expect(quote!.items).toBe(1);
    });
  });

  it.each([[1], [2]])("doubles %i", async (n) => {
    await expect(Promise.resolve(twice(n))).resolves.toBe(n * 2);
    assert.equal(kitchen.size(n, "x", true, true), "small");
    t.assert.ok(twice(n) > 0);
  });
});

it("top level", () => {
  expect(kitchen.twice(1)).toBe(2);
});
