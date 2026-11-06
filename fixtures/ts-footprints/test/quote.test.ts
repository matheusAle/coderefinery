import { expect, it } from "vitest";
import { PricingService } from "../src/pricing";
import { QuoteService } from "../src/quote";

it("vip quote total", () => {
  expect(new QuoteService(new PricingService(0.9)).quote([100, 100], true)!.total).toBe(180);
});

it("shipping is free from 100", () => {
  expect(new QuoteService(new PricingService(0.9)).quote([60, 40], false)!.total).toBe(100);
});

it("two items are counted", () => {
  const quote = new QuoteService(new PricingService(0.9)).quote([10, 20], false);
  expect(quote!.items).toBe(2);
});

it("three items are counted", () => {
  const quote = new QuoteService(new PricingService(0.9)).quote([10, 20, 30], false);
  expect(quote!.items).toBe(3);
});
