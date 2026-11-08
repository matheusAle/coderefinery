// Per-test V8 precise coverage (docs/design-footprints.md §8): the header
// defines ROOT (only scripts under it are kept), OUT, writeFile, mkdir and an
// inspector Session `__crSession`, and wires __crBegin/__crEnd/__crFlush to
// the runner's hooks. takePreciseCoverage resets the counters, so every take
// is a delta: what ran before a test's begin is "outside".
function __crPost(method, params) {
  return new Promise(function (resolve, reject) {
    __crSession.post(method, params || {}, function (err, res) { if (err) reject(err); else resolve(res); });
  });
}
var __crTests = [], __crOutside = [], __crSources = {};
var __crReady = __crPost("Profiler.enable").then(function () { return __crPost("Debugger.enable"); })
  .then(function () { return __crPost("Profiler.startPreciseCoverage", { callCount: true, detailed: true }); });
function __crKeep(url) {
  if (!url.startsWith("file://")) return false;
  var p = decodeURIComponent(url.slice(7));
  return p.startsWith(ROOT + "/") && p.indexOf("/node_modules/") < 0 && p.indexOf("/.metrics/") < 0 && p.indexOf("/.coderefinery/") < 0;
}
async function __crTake() {
  await __crReady;
  var res = await __crPost("Profiler.takePreciseCoverage"), out = {};
  for (var r of res.result) {
    if (!__crKeep(r.url) || !r.functions.some(function (f) { return f.ranges.some(function (x) { return x.count > 0; }); })) continue;
    if (!(r.url in __crSources)) {
      __crSources[r.url] = (await __crPost("Debugger.getScriptSource", { scriptId: r.scriptId })).scriptSource;
    }
    out[r.url] = r.functions;
  }
  return out;
}
async function __crBegin() {
  var cov = await __crTake();
  if (Object.keys(cov).length) __crOutside.push(cov);
}
async function __crEnd(test) {
  test.cov = await __crTake();
  __crTests.push(test);
}
async function __crFlush() {
  var cov = await __crTake();
  if (Object.keys(cov).length) __crOutside.push(cov);
  mkdir(OUT);
  writeFile(OUT + "/pertest-" + process.pid + "-" + Date.now() + "-" + Math.random().toString(36).slice(2, 8) + ".json",
    JSON.stringify({ hook: "v8", tests: __crTests, outside: __crOutside, sources: __crSources }));
  __crTests = [];
  __crOutside = [];
}
