const { clamp } = require("./clamp");

function price(base, discount) {
  return clamp(base - discount, 0, base);
}
module.exports = { price };
