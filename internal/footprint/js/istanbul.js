// Per-test Istanbul counters (docs/design-footprints.md §8): the header
// defines KEY (the global coverage object), OUT (a directory), writeFile and
// mkdir, and wires __crBegin/__crEnd/__crFlush to the runner's hooks. The
// counters are never reset: each test's footprint is the difference between
// two snapshots, the rest (module load time, between tests) is "outside".
var __crTests = [], __crOutside = {}, __crLast = __crSnap(), __crBefore = null;
function __crSnap() {
  var g = globalThis[KEY] || {}, m = {};
  for (var f in g) {
    var d = g[f], b = {};
    for (var k in d.b) b[k] = d.b[k].slice();
    m[f] = { s: Object.assign({}, d.s), f: Object.assign({}, d.f), b: b };
  }
  return m;
}
function __crDiff(prev, now) {
  var out = {};
  for (var f in now) {
    var d = now[f], p = prev[f], r = { s: {}, f: {}, b: {} }, any = false, k, n;
    for (k in d.s) { n = d.s[k] - (p && p.s[k] || 0); if (n) { r.s[k] = n; any = true; } }
    for (k in d.f) { n = d.f[k] - (p && p.f[k] || 0); if (n) { r.f[k] = n; any = true; } }
    for (k in d.b) {
      var a = d.b[k].map(function (v, i) { return v - (p && p.b[k] ? p.b[k][i] || 0 : 0); });
      if (a.some(Boolean)) { r.b[k] = a; any = true; }
    }
    if (any) out[f] = r;
  }
  return out;
}
function __crAdd(into, delta) {
  for (var f in delta) {
    var d = delta[f], r = into[f] || (into[f] = { s: {}, f: {}, b: {} }), k;
    for (k in d.s) r.s[k] = (r.s[k] || 0) + d.s[k];
    for (k in d.f) r.f[k] = (r.f[k] || 0) + d.f[k];
    for (k in d.b) r.b[k] = d.b[k].map(function (v, i) { return v + (r.b[k] ? r.b[k][i] || 0 : 0); });
  }
}
function __crBegin() {
  var now = __crSnap();
  __crAdd(__crOutside, __crDiff(__crLast, now));
  __crBefore = now;
}
function __crEnd(test) {
  var now = __crSnap();
  test.cov = __crDiff(__crBefore || __crLast, now);
  __crTests.push(test);
  __crLast = now;
  __crBefore = null;
}
function __crFlush() {
  var now = __crSnap(), g = globalThis[KEY] || {}, statics = {};
  __crAdd(__crOutside, __crDiff(__crLast, now));
  __crLast = now;
  for (var f in g) {
    var d = g[f];
    statics[f] = { path: d.path || f, statementMap: d.statementMap, fnMap: d.fnMap, branchMap: d.branchMap,
      inputSourceMap: d.inputSourceMap || null };
  }
  mkdir(OUT);
  writeFile(OUT + "/pertest-" + process.pid + "-" + Date.now() + "-" + Math.random().toString(36).slice(2, 8) + ".json",
    JSON.stringify({ hook: "istanbul", tests: __crTests, outside: __crOutside, statics: statics }));
  __crTests = [];
  __crOutside = {};
}
