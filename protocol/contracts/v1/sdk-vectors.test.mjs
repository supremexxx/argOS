import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import test from "node:test";
import { createPrivacyPolicy, filterForPersistence } from "./privacy.mjs";
import { canary, serialize, vectorFiles, vectorsDirectory } from "./sdk-vectors.mjs";

for (const [name, build] of Object.entries(vectorFiles)) {
  test(name + " matches the reference contracts", async () => {
    const stored = await readFile(new URL(name, vectorsDirectory), "utf8");
    assert.equal(stored, serialize(build()), "run npm run vectors:sdk and review the difference");
  });

  test(name + " names each case once", () => {
    const names = build().cases.map(vector => vector.name);
    assert.equal(new Set(names).size, names.length);
  });
}

test("no route expectation carries a private marker", () => {
  for (const vector of vectorFiles["routes.json"]().cases) assert.ok(!vector.route.includes(canary), vector.name);
});

test("no filtered expectation carries a private marker", () => {
  const { cases } = vectorFiles["privacy.json"]();
  assert.ok(cases.some(vector => JSON.stringify(vector.event).includes(canary) && vector.expected));
  for (const vector of cases) {
    assert.ok(!JSON.stringify(vector.catalog).includes(canary), vector.name);
    assert.ok(!JSON.stringify(vector.expected).includes(canary), vector.name);
  }
});

// The tests of each SDK require its client to produce this exact event.
for (const [sdk, file] of [["Swift", "swift-log.json"], ["Kotlin", "kotlin-log.json"]]) {
  test("the reference accepts the event captured by the " + sdk + " SDK", async () => {
    const event = JSON.parse(await readFile(new URL(file, vectorsDirectory), "utf8"));
    const policy = createPrivacyPolicy({
      ...Object.fromEntries(Object.entries(event.application).map(([key, value]) => ["application." + key, [value]])),
      "sdk.name": [event.sdk.name], "sdk.version": [event.sdk.version], "payload.category": ["app"]
    });
    assert.deepEqual(filterForPersistence(event, policy), event);
  });
}
