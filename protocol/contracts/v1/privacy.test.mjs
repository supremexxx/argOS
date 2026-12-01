import assert from "node:assert/strict";
import { appendFile, mkdtemp, readFile, unlink, rmdir } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { gzipSync } from "node:zlib";
import fixture from "../../fixtures/v1/valid-error-envelope.json" with { type: "json" };
import examples from "../../fixtures/v1/family-examples.json" with { type: "json" };
import { createPrivacyPolicy, enqueueSdkEvent, filterForPersistence } from "./privacy.mjs";
import { validateTelemetryEvent } from "./telemetry-envelope.mjs";
import { inspectWireBatch, persistServerBatch } from "./wire-envelope.mjs";

const base = fixture.events[0];
const marker = "SYNTHETIC_PRIVATE_CANARY";
const wire = (...events) => Buffer.from(JSON.stringify({ ...fixture, events }));
const policy = createPrivacyPolicy({
  "application.id": ["example.test"],
  "payload.type": ["DemoError"],
  "payload.frames[].function": ["demo"],
  "payload.route": ["/items/{item}"],
  "attributes.phase": ["read"],
  "breadcrumbs[].name": ["open", "close"]
});

function sensitive() {
  return {
    ...base, installation_id: base.event_id,
    device: { hardware_id: marker, gps: marker }, remotePolicy: { allow: marker },
    attributes: { phase: "read", email: "user@example.invalid", token: marker, phone: marker },
    breadcrumbs: [{ name: "open", form: marker }, { name: marker }, { name: "close", message: marker }],
    application: { ...base.application, user: marker }, sdk: { ...base.sdk, version: marker },
    payload: {
      ...base.payload, type: "DemoError", message: "Bearer " + marker,
      password: marker, payment_card: marker, form: { value: marker },
      causes: [{ type: marker, message: marker, frames: [{ file: "/Users/" + marker + "/demo.js" }] }],
      frames: [{ function: "demo", raw: marker, file: marker, line: 12, locals: { cookie: marker } }]
    }
  };
}

test("only detached, schema-valid filtered records reach disk on both paths", async t => {
  const dir = await mkdtemp(join(tmpdir(), "argos-privacy-"));
  const file = join(dir, "records.jsonl");
  t.after(async () => { await unlink(file).catch(e => { if (e.code !== "ENOENT") throw e; }); await rmdir(dir); });
  const write = event => appendFile(file, JSON.stringify(event) + "\n");
  const input = sensitive();
  const original = structuredClone(input);
  assert.equal(await enqueueSdkEvent(input, { localConsent: true, policy, enqueue: write }), "queued");
  // Bypass the SDK deliberately: the server must protect its own storage.
  const result = await persistServerBatch(gzipSync(wire(input)), { encoding: "gzip", policy, persist: write });
  assert.deepEqual(result, { envelopeErrors: [], eventErrors: [[]] });
  assert.deepEqual(input, original);
  const raw = await readFile(file, "utf8");
  assert.ok(!raw.includes(marker));
  assert.ok(!raw.includes("user@example.invalid"));
  const [local, server] = raw.trimEnd().split("\n").map(line => JSON.parse(line));
  assert.deepEqual(server, local);
  assert.deepEqual(validateTelemetryEvent(local), []);
  assert.equal(local.event_id, base.event_id);
  assert.equal(local.application.id, "example.test");
  assert.deepEqual(local.attributes, { phase: "read" });
  assert.deepEqual(local.breadcrumbs, [{ name: "open" }, { name: "close" }]);
  assert.deepEqual(local.payload.frames[0], { function: "demo", file: "[redacted]", raw: "[redacted]", line: 12 });
  for (const key of ["installation_id", "device", "remotePolicy"]) assert.ok(!Object.hasOwn(local, key));
});

for (const example of examples) {
  test(example.event_type + " preserves validity, correlation and idempotence under default privacy", () => {
    const event = { ...base, ...example, payload: { ...example.payload, nested: { phone: marker } } };
    const clean = filterForPersistence(event);
    assert.ok(clean);
    assert.deepEqual(validateTelemetryEvent(clean), []);
    assert.deepEqual(filterForPersistence(clean), clean);
    assert.equal(clean.event_id, event.event_id);
    assert.equal(clean.session_id, event.session_id);
    assert.equal(clean.trace_id, event.trace_id);
    assert.ok(!JSON.stringify(clean).includes(marker));
  });
}

test("local consent wins before reading capture data, including after revocation", async () => {
  let writes = 0;
  const options = { localConsent: true, enqueue: () => writes++ };
  assert.equal(await enqueueSdkEvent(base, options), "queued");
  // eslint-disable-next-line getter-return -- the accessor must never run
  const unreadable = { get event_type() { assert.fail("capture read while disabled"); } };
  for (const localConsent of [false, undefined, "true"]) {
    assert.equal(await enqueueSdkEvent(unreadable, { ...options, localConsent, remoteEnabled: true }), "collection_disabled");
  }
  assert.equal(await enqueueSdkEvent(unreadable, { ...options, remoteEnabled: false }), "collection_disabled");
  assert.equal(writes, 1);
});

test("SDK persists only registered route templates and omits HTTP capture data", async () => {
  const event = { ...base, ...examples.find(e => e.event_type === "network.request") };
  for (const [route, expected] of [
    ["/items/{item}?access_token=" + marker + "#secret", "/items/{item}"],
    ["/items/" + marker, "/[redacted]"],
    ["https://example.invalid/" + marker, "/[redacted]"]
  ]) {
    const input = { ...event, payload: { ...event.payload, route, headers: { Authorization: marker },
      request_body: marker, response_body: marker, cookies: marker } };
    const writes = [];
    assert.equal(await enqueueSdkEvent(input, { localConsent: true, policy, enqueue: e => writes.push(e) }), "queued");
    assert.equal(writes[0].payload.route, expected);
    assert.ok(!JSON.stringify(writes).includes(marker));
    assert.equal(writes[0].payload.status_code, 200);
    const rejected = await persistServerBatch(wire(input), { policy, persist: e => writes.push(e) });
    assert.deepEqual(rejected.eventErrors, [["invalid_event"]]);
    assert.equal(writes.length, 1);
  }
});

test("independent server policy can narrow SDK output and ignores client policy claims", async () => {
  const local = filterForPersistence(sensitive(), policy);
  const input = { ...local, policy: { "attributes.phase": ["read"] } };
  const writes = [];
  await persistServerBatch(wire(input), { persist: e => writes.push(e) });
  assert.equal(writes.length, 1);
  assert.ok(!writes[0].attributes);
  assert.ok(!writes[0].breadcrumbs);
  assert.equal(writes[0].application.id, "[redacted]");
});

test("unapproved values and prohibited attribute keys stay out even if requested in a catalog", () => {
  const input = sensitive();
  input.attributes.phase = marker;
  const extra = createPrivacyPolicy({ "attributes.phase": ["read"], "attributes.token": [marker],
    "payload.message": ["Bearer " + marker] });
  const clean = filterForPersistence(input, extra);
  assert.ok(clean);
  assert.ok(!clean.attributes);
  assert.ok(!JSON.stringify(clean).includes(marker));
});

test("invalid events, ambiguous wire data and malformed batches never reach storage", async () => {
  const writes = [];
  const save = e => writes.push(e);
  const invalid = { ...sensitive(), event_id: marker };
  assert.equal(await enqueueSdkEvent(invalid, { localConsent: true, enqueue: save }), "invalid_event");
  const badKey = { ...base, attributes: { [marker]: {} } };
  const diagnostics = await inspectWireBatch(wire(badKey));
  assert.ok(diagnostics.eventErrors[0].length);
  assert.ok(!JSON.stringify(diagnostics).includes(marker));
  const result = await persistServerBatch(wire(invalid, badKey, sensitive()), { persist: save });
  assert.deepEqual(result, { envelopeErrors: [], eventErrors: [["invalid_event"], ["invalid_event"], []] });
  const duplicate = wire(base).toString().replace('"handled":true', '"handled":true,"handled":true');
  assert.deepEqual((await persistServerBatch(Buffer.from(duplicate), { persist: save })).eventErrors, [["invalid_event"]]);
  assert.deepEqual((await persistServerBatch(Buffer.from(marker), { persist: save })).envelopeErrors, ["invalid_envelope"]);
  assert.equal(writes.length, 1);
  assert.ok(!JSON.stringify(writes).includes(marker));
});

test("capture accessors and serialization hooks cannot inject data at the write boundary", () => {
  const input = sensitive();
  input.payload.toJSON = () => ({ password: marker });
  assert.ok(!JSON.stringify(filterForPersistence(input)).includes(marker));
  Object.defineProperty(input.payload, "message", { get() { throw Error(marker); } });
  assert.equal(filterForPersistence(input), null);
});

test("storage errors expose a fixed diagnostic on both paths", async () => {
  const fail = () => { throw Error(marker); };
  for (const op of [
    () => enqueueSdkEvent(base, { localConsent: true, enqueue: fail }),
    () => persistServerBatch(wire(base), { persist: fail })
  ]) await assert.rejects(op, { message: "persistence_failed" });
});
