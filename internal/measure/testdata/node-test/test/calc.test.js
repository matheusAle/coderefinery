const { describe, it, test } = require("node:test");
const assert = require("node:assert");
const { grade } = require("../lib/calc");
describe("grade", () => {
  it("big", () => assert.equal(grade(11), "big"));
  describe("nested", () => { it("mid $' x", () => assert.equal(grade(6), "mid")); });
});
test("top", () => assert.equal(grade(1), "small"));
