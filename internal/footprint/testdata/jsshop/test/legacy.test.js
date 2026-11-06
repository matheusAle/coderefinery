const legacy = require("../lib/legacy");
const { total: count } = require("../lib/legacy");

test("counts", () => {
  expect(count([1, 2])).toBe(2);
  expect(legacy.total([])).toBe(0);
});
