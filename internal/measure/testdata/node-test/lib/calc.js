function grade(n) {
  if (n > 10) {
    return "big";
  }
  return n > 5 ? "mid" : "small";
}
module.exports = { grade };
