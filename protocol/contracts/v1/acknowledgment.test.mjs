import assert from "node:assert/strict";
import test from "node:test";
import { deliveryDefaults, planDelivery, settleTerminalDecisions } from "./acknowledgment.mjs";
import { ingestForAck } from "./wire-envelope.mjs";
import ack from "../../fixtures/v1/partial-ack.json" with { type: "json" };
import envelope from "../../fixtures/v1/valid-error-envelope.json" with { type: "json" };

const bytes = value => Buffer.from(JSON.stringify(value));
const now = Date.UTC(2026, 10, 29, 10);
const ids = Array.from({ length: 5 }, (_, i) => "00000000-0000-4000-8000-00000000000" + (i + 1));
const snapshot = { envelopeId: ack.envelope_id, entries: ids.map(event_id => ({ event_id, queuedAt: now })) };
const fixed = { now, attempt: 0, random: () => 1 };
const plan = (response, request = snapshot, clock = fixed) => planDelivery(request, response, clock);
const actions = result => result.decisions.map(d => d.action);
const response = results => ({ status: 200, body: bytes({ ...ack, results }) });

test("mixed partial response matches exact IDs independently of order", async () => {
  const result = plan({ status: 200, body: bytes(ack) });
  assert.deepEqual(actions(result), ["ack", "ack", "loss", "retry", "retry"]);
  assert.deepEqual(result.decisions.map(d => d.event_id), ids);
  assert.deepEqual(result.decisions.slice(0, 3).map(d => d.code), ["accepted", "duplicate", "invalid_event"]);
  const pending = new Set(ids);
  const losses = [];
  const transact = f => f({ removePending: id => pending.delete(id), countLoss: code => losses.push(code) });
  await settleTerminalDecisions(result, transact);
  await settleTerminalDecisions(result, transact);
  assert.deepEqual([...pending], ids.slice(3));
  assert.deepEqual(losses, ["invalid_event"]);
});

test("ambiguous, malformed and unsolicited rows cannot remove entries", () => {
  const rows = [
    { event_id: ids[0], status: "accepted", durable: true },
    { event_id: ids[0], status: "retryable" },
    { event_id: ids[1], status: "duplicate" },
    { event_id: ids[2], status: "rejected_permanent", code: "untrusted-text" },
    { event_id: ids[3], status: "future" },
    { event_id: ids[4], status: "duplicate", durable: true },
    { event_id: envelope.events[0].event_id, status: "accepted", durable: true }
  ];
  assert.deepEqual(actions(plan(response(rows))), ["retry", "retry", "retry", "retry", "ack"]);
  assert.deepEqual(actions(plan(response([rows[0], rows[0]]))), Array(5).fill("retry"));
  const duplicateRequest = { ...snapshot, entries: [snapshot.entries[0], snapshot.entries[0]] };
  assert.deepEqual(actions(plan(response([rows[0]]), duplicateRequest)), ["isolate", "isolate"]);
});

test("truncated, ambiguous, oversized or mismatched response retains the whole batch", () => {
  const good = JSON.stringify(ack);
  for (const body of [
    Buffer.from(good.slice(0, -1)), Buffer.from(good.replace('"accepted"', '"retryable","status":"accepted"')),
    Buffer.alloc(65537), Buffer.from([0xff]), bytes({ ...ack, envelope_id: ids[0] }),
    bytes({ ...ack, results: Array(101).fill(ack.results[0]) }), null
  ]) assert.deepEqual(actions(plan({ status: 200, body })), Array(5).fill("retry"));
});

for (const [status, expected] of [
  [400, "isolate"], [422, "isolate"], [401, "suspend_key"], [403, "suspend_key"], [415, "check_encoding"],
  [301, "hold"], [307, "hold"], [308, "hold"], [204, "hold"], [404, "hold"],
  [429, "retry"], [500, "retry"], [502, "retry"], [503, "retry"], [504, "retry"], [undefined, "retry"]
]) {
  test("transport status " + status + " yields " + expected + " even with an ACK-looking body", () => {
    assert.deepEqual(actions(plan({ status, body: bytes(ack) })), Array(5).fill(expected));
  });
}

test("413 splits contiguous groups with existing IDs and drops a single oversized event", () => {
  const result = plan({ status: 413 });
  assert.deepEqual(result.batches, [ids.slice(0, 3), ids.slice(3)]);
  assert.deepEqual(actions(result), Array(5).fill("split"));
  const one = plan({ status: 413 }, { ...snapshot, entries: snapshot.entries.slice(0, 1) });
  assert.deepEqual(one.decisions, [{ event_id: ids[0], action: "loss", code: "oversize" }]);
});

test("backoff starts at two seconds nominal and stops growing at five minutes", () => {
  const seconds = [2, 4, 8, 16, 32, 64, 128, 256, 300, 300];
  for (const [attempt, nominal] of seconds.entries()) {
    for (const sample of [0, 0.5, 1]) {
      const [d] = plan({}, snapshot, { now, attempt, random: () => sample }).decisions;
      assert.equal(d.retryAt - now, nominal * 1000 * (0.5 + sample / 2));
    }
  }
});

test("Retry-After can exceed the nominal cap and never shortens the backoff", () => {
  for (const status of [429, 503]) {
    for (const value of ["600", new Date(now + 600000).toUTCString()]) {
      assert.equal(plan({ status, retryAfter: value }).decisions[0].retryAt, now + 600000);
    }
    for (const value of ["n/a", "-1", "0", "1", "1.5", new Date(now - 10000).toUTCString()]) {
      assert.equal(plan({ status, retryAfter: value }).decisions[0].retryAt, now + 2000);
    }
  }
});

test("offline, suspended and throttled events respect local retention", () => {
  const expiresAt = now + deliveryDefaults.retentionMs;
  for (const status of [401, 429, undefined]) {
    const [d] = plan({ status }, snapshot, { ...fixed, now: expiresAt }).decisions;
    assert.deepEqual(d, { event_id: ids[0], action: "loss", code: "retention_expired" });
  }
  assert.deepEqual(plan({ status: 429, retryAfter: "9999999999999999999999" }).decisions[0],
    { event_id: ids[0], action: "await_expiry", expiresAt });
});

test("server waits for commit, uses the key's project and emits only safe correlated outcomes", async () => {
  let release;
  const gate = new Promise(resolve => { release = resolve; });
  let entered;
  const firstCommit = new Promise(resolve => { entered = resolve; });
  const events = ids.map(event_id => ({ ...envelope.events[0], event_id, project_id: "client-scope" }));
  events[3].payload = {};
  events[4].event_id = "bad-id";
  let settled = false;
  const work = ingestForAck(bytes({ ...envelope, events }), {
    projectId: "server-scope",
    commitEvent: async (project, event) => {
      assert.equal(project, "server-scope");
      assert.ok(!Object.hasOwn(event, "project_id"));
      entered();
      await gate;
      if (event.event_id === ids[2]) throw Error("synthetic-private-detail");
      return event.event_id === ids[0] ? "committed" : "already_committed";
    }
  }).then(result => { settled = true; return result; });
  await firstCommit;
  assert.equal(settled, false);
  release();
  const reply = await work;
  assert.equal(reply.status, 200);
  assert.deepEqual(reply.body.results.map(r => r.status), ["accepted", "duplicate", "retryable", "rejected_permanent"]);
  assert.ok(!JSON.stringify(reply).includes("synthetic-private-detail"));
  assert.deepEqual(actions(plan({ status: 200, body: bytes(reply.body) })), ["ack", "ack", "retry", "loss", "retry"]);
});

test("invalid key, invalid envelope and repeated request IDs never invoke storage", async () => {
  let calls = 0;
  const commitEvent = () => { calls++; return "committed"; };
  assert.equal((await ingestForAck(bytes(envelope), { commitEvent })).status, 401);
  const options = { projectId: "project", commitEvent };
  assert.equal((await ingestForAck(Buffer.from("{"), options)).status, 400);
  assert.equal((await ingestForAck(bytes(envelope), { ...options, encoding: "br" })).status, 415);
  const event = envelope.events[0];
  const duplicated = await ingestForAck(bytes({ ...envelope, events: [event, event] }), options);
  assert.deepEqual(duplicated.body.results, []);
  assert.equal(calls, 0);
});

test("a correlatable oversized member is isolated without retrying its valid neighbors", async () => {
  const good = envelope.events[0];
  const oversized = { ...good, event_id: ids[0], padding: "x".repeat(256 * 1024) };
  const options = { projectId: "p", commitEvent: () => "committed" };
  const result = await ingestForAck(bytes({ ...envelope, events: [good, oversized] }), options);
  assert.deepEqual(result.body.results, [
    { event_id: good.event_id, status: "accepted", durable: true },
    { event_id: ids[0], status: "rejected_permanent", code: "oversize" }
  ]);
  const one = await ingestForAck(bytes({ ...envelope, events: [oversized] }), options);
  assert.equal(one.status, 413);
});
