var __crFs = require("fs");
var KEY = "__coverage__";
function writeFile(path, text) { __crFs.writeFileSync(path, text); }
function mkdir(dir) { __crFs.mkdirSync(dir, { recursive: true }); }
// The running test: jest-circus keeps it under a symbol it does not export.
function __crCurrent() {
  var st = expect.getState(), names = null, concurrent = false;
  var sym = Object.getOwnPropertySymbols(globalThis).find(function (s) { return s.description === "JEST_STATE_SYMBOL"; });
  var t = sym && globalThis[sym] && globalThis[sym].currentlyRunningTest;
  if (t) {
    names = [];
    concurrent = !!t.concurrent;
    for (var n = t; n && n.parent; n = n.parent) names.unshift(n.name);
  }
  return { file: st.testPath, names: names, full: st.currentTestName, concurrent: concurrent };
}
