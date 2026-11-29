import assert from "node:assert/strict";
import test from "node:test";
import schema from "../../schemas/v1/telemetry-envelope.schema.json" with { type: "json" };
import examples from "../../fixtures/v1/family-examples.json" with { type: "json" };
import base from "../../fixtures/v1/valid-error-envelope.json" with { type: "json" };
import { inspectBatch, validateTelemetryEnvelope } from "./telemetry-envelope.mjs";

const events = examples.map((example, index) => ({
  ...base.events[0],
  ...example,
  event_id: "01234567-89ab-4def-8abc-" + String(index + 1).padStart(12, "0")
}));
const batch = (...events) => ({ ...base, events });
const byType = Object.fromEntries(events.map(event => [event.event_type, event]));

test("the fixture corpus covers the protocol registry exactly once", () => {
  const types = schema.$defs.event.properties.event_type.enum;
  assert.deepEqual(events.map(event => event.event_type).sort(), [...types].sort());
  assert.deepEqual(validateTelemetryEnvelope(batch(...events)), []);
});

for (const event of events) {
  test(event.event_type + " validates its own payload in both entry points", () => {
    const valid = batch(event);
    assert.deepEqual(validateTelemetryEnvelope(valid), []);
    assert.deepEqual(inspectBatch(valid).eventErrors, [[]]);

    const mixed = batch(event, { ...event, payload: {} });
    assert.notDeepEqual(validateTelemetryEnvelope(mixed), []);
    const result = inspectBatch(mixed);
    assert.deepEqual(result.envelopeErrors, []);
    assert.deepEqual(result.eventErrors[0], []);
    assert.notDeepEqual(result.eventErrors[1], []);
  });
}

// These have the correct outer shape. Only a family-specific check can reject them.
const invalid = [
  ["handled flag", "error.handled", { handled: false }],
  ["frame count", "error.exception", { frames: Array(257).fill({ raw: "demo" }) }],
  ["cause frame", "error.exception", { causes: [{ type: "E", frames: [{ line: -1 }] }] }],
  ["confidence", "crash.termination", { confidence: "certain" }],
  ["thread frames", "crash.native", { threads: [{ id: "main", frames: [42] }] }],
  ["session state", "session.end", { state: "missing" }],
  ["ended start", "session.start", { state: "ended" }],
  ["ended heartbeat", "session.heartbeat", { state: "ended" }],
  ["opposite transition", "lifecycle.foreground", { transition: "background" }],
  ["screen name", "navigation.screen", { screen: null }],
  ["non-finite measurement", "performance.cpu", { value: Infinity }],
  ["coverage", "performance.memory", { coverage: 1.01 }],
  ["measurement period", "performance.startup", { period_ms: -1 }],
  ["full URL", "network.request", { route: "https://example.invalid/path" }],
  ["query", "network.request", { route: "/items?page=1" }],
  ["HTTP status", "network.request", { status_code: 600 }],
  ["raw body", "network.failure", { response_body: "synthetic" }],
  ["byte count", "network.request", { request_bytes: -1 }],
  ["duration", "trace.span", { duration_ms: -1 }],
  ["zero parent", "trace.span", { parent_span_id: "0".repeat(16) }],
  ["self parent", "trace.span", { parent_span_id: byType["trace.span"].span_id }],
  ["message type", "log.entry", { message: {} }],
  ["step name", "flow.step", { step: "" }],
  ["abandonment origin", "flow.abandon", { abandon_kind: "maybe" }],
  ["UTF-8 budget", "custom.event", { name: "é".repeat(65) }],
  ["diagnostic value", "sdk.diagnostic", { value: -1 }]
];

for (const [label, type, fields] of invalid) {
  test(type + " rejects invalid " + label, () => {
    const event = byType[type];
    const payload = { ...event.payload, ...fields };
    const envelope = batch({ ...event, payload });
    assert.notDeepEqual(validateTelemetryEnvelope(envelope), []);
    assert.ok(inspectBatch(envelope).eventErrors[0].length > 0);
  });
}

for (const [type, field] of [
  ["session.start", "session_id"], ["trace.span", "trace_id"],
  ["trace.span", "span_id"], ["log.entry", "severity"]
]) {
  test(type + " requires the common field " + field, () => {
    const event = { ...byType[type] };
    delete event[field];
    assert.notDeepEqual(validateTelemetryEnvelope(batch(event)), []);
  });
}

test("accepts boundary sizes and a compatible optional payload extension", () => {
  const event = byType["custom.event"];
  const fault = byType["error.exception"];
  assert.deepEqual(validateTelemetryEnvelope(batch(
    { ...event, payload: { name: "é".repeat(64), future_field: true } },
    { ...fault, payload: { ...fault.payload, frames: Array(256).fill({ raw: "demo" }) } }
  )), []);
});

test("accepts a root span and a network failure without an HTTP response", () => {
  const root = structuredClone(byType["trace.span"]);
  delete root.payload.parent_span_id;
  assert.deepEqual(validateTelemetryEnvelope(batch(root, byType["network.failure"])), []);
});
