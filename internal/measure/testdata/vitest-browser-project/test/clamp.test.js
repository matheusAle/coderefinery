import { expect, test } from "vitest";
import { clamp } from "../src/clamp.js";

test("clamps below", () => expect(clamp(-1, 0, 9)).toBe(0));
