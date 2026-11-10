const { price } = require("../../src/price");

test("a discount lowers the price", () => expect(price(10, 3)).toBe(7));
test("a discount never goes below zero", () => expect(price(10, 30)).toBe(0));
