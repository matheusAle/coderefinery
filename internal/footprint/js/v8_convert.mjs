// Converts the V8 per-test hook's raw files into the Istanbul hook's shape
// (docs/design-footprints.md §8), with the ast-v8-to-istanbul that ships in
// the project's @vitest/coverage-v8 and Vitest's own parser, resolved from
// the project's node_modules (nothing is installed). Every conversion parses
// the script again: ast-v8-to-istanbul marks AST nodes in a module-level
// WeakSet, and a reused AST silently loses the &&/||/?? arms.
//   node v8_convert.mjs <module dir> <raw dir> <out dir>
import fs from "node:fs";
import path from "node:path";
import { createRequire } from "node:module";
import { fileURLToPath, pathToFileURL } from "node:url";

const [moduleDir, rawDir, outDir] = process.argv.slice(2);
const req = createRequire(path.join(moduleDir, "package.json"));
const covV8 = createRequire(req.resolve("@vitest/coverage-v8/package.json"));
const astV8 = (await import(pathToFileURL(covV8.resolve("ast-v8-to-istanbul")).href)).default;
const { parseAstAsync } = await import(pathToFileURL(req.resolve("vitest/node")).href);

// Vitest's own filter (coverage-v8 provider): the SSR import/export plumbing is not code.
function ignoreNode(node, type) {
  if (type === "statement" && node.type === "VariableDeclarator" && node.id.type === "Identifier" &&
      (node.id.name.startsWith("__vite_ssr_import_") || node.id.name === "__vite_ssr_export_default__")) return true;
  if (type === "statement" && node.type === "ExpressionStatement" && node.expression.type === "AssignmentExpression" &&
      node.expression.left.type === "MemberExpression" && node.expression.left.object.type === "Identifier" &&
      node.expression.left.object.name === "__vite_ssr_exports__") return true;
  if ((type === "branch" || type === "statement") && node.type === "IfStatement" && node.test.type === "MemberExpression" &&
      node.test.property.type === "Identifier" && node.test.property.name === "vitest") return "ignore-this-and-nested-nodes";
}

const MAP = /sourceMappingURL=data:application\/json;(?:charset=[^;]+;)?base64,([A-Za-z0-9+/=]+)/;
const statics = {};

async function convert(url, source, functions) {
  const marker = source.indexOf("=>{{");
  if (marker < 0) throw new Error(`${url}: no Vitest module wrapper ("=>{{") in the script`);
  const wrapperLength = marker + 4;
  const code = source.slice(wrapperLength, -2);
  const m = MAP.exec(source);
  let sourceMap;
  if (m) {
    sourceMap = JSON.parse(Buffer.from(m[1], "base64").toString("utf8"));
    sourceMap.sources = (sourceMap.sources || []).map((s) => (s == null ? s : new URL(s, url).href));
  }
  const data = await astV8({ code, wrapperLength, sourceMap, ast: await parseAstAsync(code),
    coverage: { url, functions }, ignoreNode });
  const out = {};
  for (const key of Object.keys(data)) {
    const d = data[key], file = key.startsWith("file://") ? fileURLToPath(key) : key;
    const maps = { path: file, statementMap: d.statementMap, fnMap: d.fnMap, branchMap: d.branchMap, inputSourceMap: null };
    const text = JSON.stringify(maps);
    if (!(file in statics)) statics[file] = { maps, text };
    else if (statics[file].text !== text) throw new Error(`${file}: two conversions gave different maps`);
    out[file] = { s: d.s, f: d.f, b: d.b };
  }
  return out;
}

function add(into, cov) {
  for (const file in cov) {
    const d = cov[file], r = into[file] || (into[file] = { s: {}, f: {}, b: {} });
    for (const k in d.s) r.s[k] = (r.s[k] || 0) + d.s[k];
    for (const k in d.f) r.f[k] = (r.f[k] || 0) + d.f[k];
    for (const k in d.b) r.b[k] = d.b[k].map((v, i) => v + (r.b[k] ? r.b[k][i] || 0 : 0));
  }
  return into;
}

function sparse(cov) {
  const out = {};
  for (const file in cov) {
    const d = cov[file], r = { s: {}, f: {}, b: {} };
    let any = false;
    for (const k in d.s) if (d.s[k]) { r.s[k] = d.s[k]; any = true; }
    for (const k in d.f) if (d.f[k]) { r.f[k] = d.f[k]; any = true; }
    for (const k in d.b) if (d.b[k].some(Boolean)) { r.b[k] = d.b[k]; any = true; }
    if (any) out[file] = r;
  }
  return out;
}

async function convertTake(take, sources) {
  const out = {};
  for (const url in take) add(out, await convert(url, sources[url], take[url]));
  return out;
}

fs.mkdirSync(outDir, { recursive: true });
for (const name of fs.readdirSync(rawDir).filter((n) => n.startsWith("pertest-") && n.endsWith(".json")).sort()) {
  const raw = JSON.parse(fs.readFileSync(path.join(rawDir, name), "utf8"));
  const tests = [];
  for (const t of raw.tests) tests.push({ ...t, cov: sparse(await convertTake(t.cov, raw.sources)) });
  const outside = {};
  for (const take of raw.outside) add(outside, await convertTake(take, raw.sources));
  const own = {};
  for (const file in statics) own[file] = statics[file].maps;
  fs.writeFileSync(path.join(outDir, name), JSON.stringify({ hook: "v8", tests, outside: sparse(outside), statics: own }));
}
