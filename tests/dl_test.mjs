// The /dl Pages Function (site/functions/dl/[[path]].ts) against a mocked R2
// binding: CI's private store bundles under stores/ are a 404 that never
// reaches the bucket; release files are still served (the control).
// Run: node --test tests/dl_test.mjs (Node >= 22.18 strips the types).
import { test } from "node:test";
import assert from "node:assert/strict";
import { onRequest } from "../site/functions/dl/[[path]].ts";

// A bucket holding a release and CI bundles; it records every read.
function bucket() {
  const objects = new Map(
    ["latest.json", "v1.2.3/SHA256SUMS", "stores/main/latest", "stores/main/index", "stores/main/weekly", "stores/0123abcd.bundle", "stores/_dryrun/0123abcd.bundle"].map(
      (key) => [key, { key, size: 4, httpEtag: '"e"', uploaded: new Date(0), writeHttpMetadata() {}, body: new Blob(["data"]).stream() }],
    ),
  );
  const calls = [];
  return {
    calls,
    async get(key) {
      calls.push(["get", key]);
      return objects.get(key) ?? null;
    },
    async head(key) {
      calls.push(["head", key]);
      const o = objects.get(key);
      return o ? { ...o, body: undefined } : null;
    },
  };
}

async function fetchDl(method, path) {
  const RELEASES = bucket();
  const request = new Request("https://coderefinery.dev/dl/" + (Array.isArray(path) ? path.join("/") : path), { method });
  const res = await onRequest({ request, env: { RELEASES }, params: { path } });
  return { status: res.status, body: method === "GET" ? await res.text() : "", calls: RELEASES.calls };
}

const privateKeys = [
  "stores/0123abcd.bundle",
  "stores/main/latest",
  "stores/main/index",
  "stores/main/weekly",
  "stores/_dryrun/0123abcd.bundle",
  "stores",
  "stores/",
  "Stores/0123abcd.bundle",
  "/stores/main/latest",
];

for (const method of ["GET", "HEAD"]) {
  for (const key of privateKeys) {
    for (const path of [key, key.split("/")]) {
      test(`${method} /dl/${key} (${Array.isArray(path) ? "segments" : "string"}) is a 404 without a bucket read`, async () => {
        const res = await fetchDl(method, path);
        assert.deepEqual(
          { status: res.status, body: res.body, calls: res.calls },
          { status: 404, body: method === "GET" ? "not found\n" : "", calls: [] },
        );
      });
    }
  }
}

// Controls: the guard does not block releases.
test("GET /dl/latest.json reads the bucket and serves it", async () => {
  const res = await fetchDl("GET", "latest.json");
  assert.deepEqual(
    { status: res.status, body: res.body, calls: res.calls.map(([op, key]) => op + " " + key) },
    { status: 200, body: "data", calls: ["get latest.json"] },
  );
});

test("HEAD /dl/v1.2.3/SHA256SUMS reads the bucket and answers 200", async () => {
  const res = await fetchDl("HEAD", ["v1.2.3", "SHA256SUMS"]);
  assert.deepEqual({ status: res.status, calls: res.calls }, { status: 200, calls: [["head", "v1.2.3/SHA256SUMS"]] });
});

test("an unknown release file is a 404 after the bucket says so", async () => {
  const res = await fetchDl("GET", "v1.2.3/nope.tar.gz");
  assert.deepEqual({ status: res.status, calls: res.calls }, { status: 404, calls: [["get", "v1.2.3/nope.tar.gz"]] });
});
