const { PricingService } = require("../lib/pricing");
const { QuoteService } = require("../lib/quote");

test("vip quote total", () => {
  expect(new QuoteService(new PricingService(0.9)).quote([100, 100], true).total).toBe(180);
});

test("shipping is free from 100", () => {
  expect(new QuoteService(new PricingService(0.9)).quote([60, 40], false).total).toBe(100);
});

test("two items are counted", () => {
  const quote = new QuoteService(new PricingService(0.9)).quote([10, 20], false);
  expect(quote.items).toBe(2);
});

test("three items are counted", () => {
  const quote = new QuoteService(new PricingService(0.9)).quote([10, 20, 30], false);
  expect(quote.items).toBe(3);
});
