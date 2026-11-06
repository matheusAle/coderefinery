import { afterAll, afterEach, beforeEach } from "vitest";
import { mkdirSync as __crMkdir, writeFileSync as __crWrite } from "node:fs";
function writeFile(path, text) { __crWrite(path, text); }
function mkdir(dir) { __crMkdir(dir, { recursive: true }); }
// The test's file and its suite chain (the JUnit name split on " > ").
function __crCurrent(ctx) {
  var names = [];
  for (var s = ctx.task; s && s !== ctx.task.file; s = s.suite) if (s.name) names.unshift(s.name);
  return { file: ctx.task.file.filepath, names: names, concurrent: !!ctx.task.concurrent };
}
