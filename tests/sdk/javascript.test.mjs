import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises";
import { createServer } from "node:https";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { inspectWireBatch } from "../../protocol/contracts/v1/wire-envelope.mjs";
import { createClient } from "../../sdks/javascript/src/client.mjs";
import { parseStack } from "../../sdks/javascript/src/events.mjs";
import { memoryStorage } from "../../sdks/javascript/src/queue.mjs";
import { createNodeClient, fileStorage, httpsTransport } from "../../sdks/javascript/node.mjs";

const application = { id: "example.test", release: "1.0", build: "1", platform: "node", environment: "test" };
const secret = "SYNTHETIC_PRIVATE_CANARY";
const decode = bytes => JSON.parse(new TextDecoder().decode(bytes));
const reply = (status, body = {}, retryAfter) => ({ status, body: Buffer.from(JSON.stringify(body)), retryAfter });

// Answers each envelope with one row per event.
function server(rowStatus = "accepted") {
  const envelopes = [];
  const send = async bytes => {
    assert.deepEqual(await inspectWireBatch(bytes), { envelopeErrors: [], eventErrors: decode(bytes).events.map(() => []) });
    const envelope = decode(bytes);
    envelopes.push(envelope);
    return reply(200, { envelope_id: envelope.envelope_id, results: envelope.events.map(event => ({ event_id: event.event_id, status: rowStatus, ...(rowStatus === "accepted" ? { durable: true } : { code: "invalid_event" }) })) });
  };
  return { envelopes, send };
}

function setup(options = {}) {
  const clock = { time: Date.parse("2026-12-01T00:00:00Z") };
  const client = createClient({ application, consent: true, flushIntervalMs: 0, now: () => clock.time, random: () => 1, ...options });
  return { client, clock };
}

test("stack frames from V8 and Gecko become relative locations", () => {
  const frames = parseStack([
    "Error: ignored at /app/not-a-frame",
    "    at submitOrder (file:///srv/app/src/orders.mjs:10:5)",
    "    at async /srv/app/main.mjs:3:1",
    "    at node:internal/process/task_queues:105:5",
    "render@https://example.test/bundle.js:1:200"
  ].join("\n"), "/srv/app");
  assert.deepEqual(frames, [
    { function: "submitOrder", file: "src/orders.mjs", line: 10, column: 5 },
    { file: "main.mjs", line: 3, column: 1 },
    { file: "node:internal/process/task_queues", line: 105, column: 5 },
    { function: "render", file: "https://example.test/bundle.js", line: 1, column: 200 }
  ]);
  assert.deepEqual(parseStack(undefined), []);
});

test("only consented, filtered reports reach the disk", async t => {
  const dir = await mkdtemp(join(tmpdir(), "argos-sdk-"));
  t.after(() => rm(dir, { recursive: true, force: true }));
  const path = join(dir, "queue.json");
  const target = server();
  const { client } = setup({ consent: false, storage: fileStorage(path), send: target.send, catalog: { "payload.type": ["CheckoutError"], "payload.frames[].function": ["submitOrder"] } });
  const error = Object.assign(new Error(secret), { name: "CheckoutError", cause: new TypeError(secret), token: secret });
  error.stack = `CheckoutError: ${secret}\n    at submitOrder (/home/${secret}/orders.mjs:10:5)\n    at ${secret} (/srv/x.mjs:1:1)`;
  assert.equal(client.captureException(error), null);
  await assert.rejects(stat(path), { code: "ENOENT" });
  client.setConsent(true);
  const id = client.captureException(error);
  assert.ok(id);
  const stored = await readFile(path, "utf8");
  assert.ok(!stored.includes(secret));
  assert.equal((await stat(path)).mode & 0o777, 0o600);
  const [{ event }] = JSON.parse(stored).entries;
  assert.deepEqual([event.event_type, event.payload.type, event.payload.frames[0].function, event.payload.frames[1].function], ["error.handled", "CheckoutError", "submitOrder", "[redacted]"]);
  assert.deepEqual([event.application.id, event.sdk.name, event.payload.causes[0].type], ["example.test", "argos.javascript", "[redacted]"]);
  assert.equal((await client.flush()).pending, 0);
  assert.deepEqual(target.envelopes[0].events, [event]);
  client.captureException(error);
  client.setConsent(false);
  assert.equal(client.status().pending, 0);
  assert.ok(!(await readFile(path, "utf8")).includes(id));
});

test("logs and listed breadcrumbs are captured within their limits", async () => {
  const storage = memoryStorage();
  const target = server();
  const names = Array.from({ length: 100 }, (_, index) => "step" + index);
  const { client } = setup({ storage, send: target.send, catalog: { "breadcrumbs[].name": names, "payload.category": ["checkout"] } });
  assert.equal(client.addBreadcrumb(secret), false);
  for (const name of [...names, "step0"]) assert.equal(client.addBreadcrumb(name), true);
  assert.equal(client.captureLog("verbose", "x"), null);
  assert.ok(client.captureLog("warning", secret, { category: "checkout" }));
  assert.ok(client.captureLog("info", "x", { category: secret }));
  assert.ok(client.captureLog("info", "x"));
  client.captureException(new Error("x"));
  const events = storage.load().entries.map(entry => entry.event);
  assert.ok(!JSON.stringify(events).includes(secret));
  assert.deepEqual(events.slice(0, 3).map(event => [event.event_type, event.severity, event.payload.category]), [["log.entry", "warning", "checkout"], ["log.entry", "info", "[redacted]"], ["log.entry", "info", "app"]]);
  const crumbs = events[3].breadcrumbs.map(crumb => crumb.name);
  assert.deepEqual([crumbs.length, crumbs[0], crumbs.at(-1)], [100, "step1", "step0"]);
  assert.equal((await client.flush()).pending, 0);
  client.setConsent(false);
  assert.equal(client.addBreadcrumb("step1"), false);
  client.setConsent(true);
  client.captureLog("info", "x");
  assert.equal(storage.load().entries[0].event.breadcrumbs, undefined);
});

test("capture accepts any thrown value and survives failing storage", () => {
  const { client } = setup({ send: server().send, storage: { load: () => null, save: () => { throw new Error("disk full"); } } });
  const loop = new Error("loop");
  loop.cause = loop;
  for (const value of ["text", 7, null, undefined, {}, loop]) assert.ok(client.captureException(value));
  assert.equal(client.status().pending, 6);
  assert.equal(client.status().storageFailures, 6);
});

test("temporary failures keep the same event and back off", async () => {
  const sent = [];
  let outcome = () => { throw new Error("offline"); };
  const { client, clock } = setup({ send: async bytes => { sent.push(decode(bytes)); return outcome(); } });
  const id = client.captureException(new Error("x"));
  assert.equal((await client.flush()).pending, 1);
  await client.flush();
  assert.equal(sent.length, 1, "sent again before its retry time");
  clock.time += 2000;
  outcome = () => reply(503, {}, "600");
  await client.flush();
  clock.time += 599_000;
  await client.flush();
  assert.equal(sent.length, 2, "Retry-After ignored");
  clock.time += 1000;
  outcome = () => reply(200, { envelope_id: "00000000-0000-4000-8000-000000000000", results: [] });
  assert.equal((await client.flush()).pending, 1, "a mismatched reply acknowledged an event");
  assert.deepEqual(sent.map(envelope => envelope.events[0].event_id), [id, id, id]);
  clock.time += 7 * 24 * 3600_000;
  const final = await client.flush();
  assert.deepEqual([final.pending, final.losses], [0, { retention_expired: 1 }]);
});

test("refused keys suspend delivery and rejected events are counted", async () => {
  let calls = 0;
  const refused = setup({ send: async () => { calls++; return reply(401); } });
  refused.client.captureException(new Error("x"));
  assert.equal((await refused.client.flush()).suspended, true);
  await refused.client.flush();
  assert.deepEqual([calls, refused.client.status().pending], [1, 1]);
  const rejected = setup({ send: server("rejected_permanent").send });
  rejected.client.captureException(new Error("x"));
  const status = await rejected.client.flush();
  assert.equal(status.pending, 0);
  assert.deepEqual(status.losses, { invalid_event: 1 });
});

test("oversize and malformed envelopes are split to isolate events", async () => {
  for (const code of [413, 400]) {
    const sizes = [];
    const target = server();
    const { client } = setup({ send: async bytes => {
      const { events } = decode(bytes);
      sizes.push(events.length);
      return events.length > 1 ? reply(code) : target.send(bytes);
    } });
    for (let i = 0; i < 4; i++) client.captureException(new Error("x"));
    assert.equal((await client.flush()).pending, 0, String(code));
    assert.deepEqual(sizes.sort(), [1, 1, 1, 1, 2, 2, 4], String(code));
  }
});

test("the queue drops its oldest reports at the byte limit and reloads", () => {
  const storage = memoryStorage();
  const options = { storage, send: server().send, maxQueueBytes: 2000 };
  const { client } = setup(options);
  const ids = Array.from({ length: 10 }, () => client.captureException({ name: "E" }));
  const { pending, losses } = client.status();
  assert.ok(pending > 0 && pending < 10);
  assert.equal(losses.queue_full, 10 - pending);
  assert.deepEqual(storage.load().entries.map(entry => entry.event.event_id), ids.slice(10 - pending));
  assert.equal(setup(options).client.status().pending, pending);
  const corrupt = setup({ ...options, storage: { load: () => { throw new SyntaxError("bad"); }, save: () => {} } });
  assert.deepEqual(corrupt.client.status().losses, { queue_corrupt: 1 });
});

test("a fatal error keeps Node's behavior and is delivered by the next run", async t => {
  const dir = await mkdtemp(join(tmpdir(), "argos-sdk-"));
  const cert = join(dir, "cert.pem"), key = join(dir, "key.pem"), path = join(dir, "queue.json");
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", cert, "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost", "-days", "1"], { stdio: "ignore" });
  const ca = await readFile(cert);
  const collectionKey = "argos_ingest_synthetic";
  const script = join(dir, "crash.mjs");
  const options = { endpoint: "https://localhost:1", key: collectionKey, queuePath: path, application, consent: true, captureUncaught: true };
  await writeFile(script, `import { createNodeClient } from ${JSON.stringify(new URL("../../sdks/javascript/node.mjs", import.meta.url).href)};
createNodeClient(${JSON.stringify(options)});
throw new RangeError("${secret}");
`);
  const crashed = spawnSync(process.execPath, [script], { encoding: "utf8", timeout: 30000 });
  assert.equal(crashed.status, 1, crashed.stderr);
  assert.ok(crashed.stderr.includes("RangeError"));
  const received = [];
  const target = server();
  const https = createServer({ cert: ca, key: await readFile(key) }, async (req, res) => {
    const chunks = [];
    for await (const chunk of req) chunks.push(chunk);
    received.push([req.url, req.headers.authorization]);
    const answer = await target.send(Buffer.concat(chunks));
    res.writeHead(answer.status);
    res.end(answer.body);
  });
  await new Promise(resolve => https.listen(0, "localhost", resolve));
  t.after(async () => { https.close(); await rm(dir, { recursive: true, force: true }); });
  const endpoint = `https://localhost:${https.address().port}`;
  const client = createNodeClient({ ...options, endpoint, ca, captureUncaught: false });
  assert.equal(client.status().pending, 1);
  assert.equal((await client.shutdown()).pending, 0);
  assert.deepEqual(received, [["/api/ingest/v1/envelopes", "Bearer " + collectionKey]]);
  assert.equal(target.envelopes[0].events[0].event_type, "error.exception");
  assert.equal(target.envelopes[0].events[0].payload.handled, false);
  // An untrusted certificate is a delivery failure, never a silent success.
  const untrusted = httpsTransport({ endpoint, key: collectionKey });
  await assert.rejects(untrusted(Buffer.from("{}")));
  assert.throws(() => httpsTransport({ endpoint: "http://localhost", key: collectionKey }), TypeError);
});
