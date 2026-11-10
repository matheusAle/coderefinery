const { clamp } = require("../../src/clamp");

test("clamps below", () => expect(clamp(-1, 0, 9)).toBe(0));
test("clamps above", () => expect(clamp(12, 0, 9)).toBe(9));
test("keeps inside", () => expect(clamp(4, 0, 9)).toBe(4));
