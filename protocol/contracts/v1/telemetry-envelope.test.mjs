import assert from "node:assert/strict";
import test from "node:test";
import good from "../../fixtures/v1/valid-error-envelope.json" with { type: "json" };
import missingID from "../../fixtures/v1/invalid-missing-event-id.json" with { type: "json" };
import { inspectBatch, validateTelemetryEnvelope as validate } from "./telemetry-envelope.mjs";

test("accepts the synthetic error fixture and a compatible minor extension", () => {
  assert.deepEqual(validate({...good, schema_version: "1.1", future_hint: true}), []);
});

test("isolates a missing event_id in a mixed batch", () => {
  const mixed = {...good, events: [...good.events, ...missingID.events]};
  const {envelopeErrors, eventErrors} = inspectBatch(mixed);
  assert.deepEqual(envelopeErrors, []);
  assert.deepEqual(eventErrors[0], []);
  assert.match(eventErrors[1].join(" "), /event_id/);
  assert.notDeepEqual(validate(mixed), []);
});

test("enforces batch boundaries and major version", () => {
  for (const events of [[], Array(101).fill(good.events[0])]) {
    assert.notDeepEqual(inspectBatch({...good, events}).envelopeErrors, []);
  }
  assert.deepEqual(validate({...good, events: Array(100).fill(good.events[0])}), []);
  assert.notDeepEqual(validate({...good, schema_version: "2.0"}), []);
});

for (const [field, value] of [
  ["event_type", "unexpected"], ["event_id", "evt_1"], ["timestamp", "2026-02-30T00:00:00Z"],
  ["timestamp", "2026-01-01"], ["severity", "critical"], ["sequence", "18446744073709551616"],
  ["sequence", 42], ["trace_id", "0".repeat(32)], ["span_id", "0".repeat(16)],
  ["attributes", {nested: {}}], ["breadcrumbs", Array(101).fill({})]
]) {
  test("rejects invalid " + field + " " + JSON.stringify(value).slice(0, 24), () => {
    assert.notDeepEqual(validate({...good, events: [{...good.events[0], [field]: value}]}), []);
  });
}

test("preserves the uint64 maximum as decimal text", () => {
  assert.deepEqual(validate({...good, events: [{...good.events[0], sequence: "18446744073709551615"}]}), []);
});
