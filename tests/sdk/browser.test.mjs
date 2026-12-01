// Runs the built bundle in an isolated realm that has web globals only and
// refuses code generation from strings.
import assert from "node:assert/strict";
import test from "node:test";
import vm from "node:vm";
import { build } from "esbuild";
import { inspectWireBatch } from "../../protocol/contracts/v1/wire-envelope.mjs";
import { buildBrowserSdk } from "../../sdks/javascript/build.mjs";

const application = { id: "example.test", release: "1.0", build: "1", platform: "web", environment: "test" };
const key = "argos_ingest_synthetic";
const secret = "SYNTHETIC_PRIVATE_CANARY";

function storageArea() {
  const items = new Map();
  return {
    items,
    get length() { return items.size; },
    key: index => [...items.keys()][index] ?? null,
    getItem: name => items.get(name) ?? null,
    setItem: (name, value) => { items.set(name, String(value)); },
    removeItem: name => { items.delete(name); }
  };
}

async function loadBundle() {
  const { outputFiles } = await buildBrowserSdk({ write: false, outfile: "argos.js" });
  const source = outputFiles[0].text;
  // A classic script for the realm: same bundle, exposed on one global.
  const script = await build({ stdin: { contents: source, loader: "js" }, bundle: true, format: "iife", globalName: "argos", write: false });
  return { source, script: script.outputFiles[0].text };
}

function realm(script, { area = storageArea(), reply } = {}) {
  const requests = [];
  const listeners = new Map();
  const fetch = async (url, init) => {
    requests.push({ url, init });
    return reply(init);
  };
  const context = vm.createContext({
    TextEncoder, TextDecoder, URL, AbortSignal, crypto, structuredClone, setInterval, clearInterval, fetch,
    localStorage: area, location: { origin: "https://app.example.test" },
    addEventListener: (type, listener) => listeners.set(type, listener),
    removeEventListener: type => listeners.delete(type)
  }, { codeGeneration: { strings: false, wasm: false } });
  vm.runInContext(script, context);
  return { argos: context.argos, context, area, requests, listeners };
}

const accept = async init => {
  const envelope = JSON.parse(new TextDecoder().decode(init.body));
  return new Response(JSON.stringify({ envelope_id: envelope.envelope_id, results: envelope.events.map(event => ({ event_id: event.event_id, status: "accepted", durable: true })) }), { status: 200 });
};
const offline = async () => { throw new TypeError("offline"); };

test("the browser bundle needs no Node API and no code evaluation", async () => {
  const { source, script } = await loadBundle();
  assert.doesNotMatch(source, /from "node:|\bBuffer\b|new Function\(/);
  const page = realm(script, { reply: accept });
  assert.equal(vm.runInContext("typeof Buffer + typeof process + typeof require", page.context), "undefinedundefinedundefined");
  assert.throws(() => vm.runInContext("eval('1')", page.context));
  const client = page.argos.createBrowserClient({ key, application, consent: true, flushIntervalMs: 0, captureUncaught: true,
    catalog: { "payload.type": ["CheckoutError"], "payload.frames[].function": ["submitOrder"] } });
  const error = { name: "CheckoutError", message: secret, stack: `submitOrder@https://app.example.test/app.js:3:7\n${secret}@https://app.example.test/x.js:1:1` };
  page.listeners.get("error")({ error });
  page.listeners.get("unhandledrejection")({ reason: secret });
  assert.equal(client.status().pending, 2);
  const stored = [...page.area.items.values()].join();
  assert.ok(!stored.includes(secret));
  assert.equal((await client.shutdown()).pending, 0);
  assert.equal(page.listeners.size, 0);
  const [{ url, init }] = page.requests;
  assert.equal(url, "https://app.example.test/api/ingest/v1/envelopes");
  assert.deepEqual([init.redirect, init.credentials, init.headers.authorization], ["error", "omit", "Bearer " + key]);
  assert.deepEqual(await inspectWireBatch(new Uint8Array(init.body)), { envelopeErrors: [], eventErrors: [[], []] });
  const [first] = JSON.parse(new TextDecoder().decode(init.body)).events;
  assert.deepEqual([first.payload.frames[0].function, first.payload.frames[0].file, first.payload.handled], ["submitOrder", "[redacted]", false]);
});

test("tabs sharing storage keep each other's reports and consent withdrawal clears them", async () => {
  const { script } = await loadBundle();
  const area = storageArea();
  const options = { key, application, consent: true, flushIntervalMs: 0 };
  const open = () => realm(script, { area, reply: offline }).argos.createBrowserClient(options);
  const first = open(), second = open();
  const a = first.captureException(new Error("a"));
  const b = second.captureException(new Error("b"));
  first.captureException(new Error("c"));
  const stored = () => [...area.items.keys()].filter(name => name.includes(":event:"));
  assert.equal(stored().length, 3);
  assert.ok([a, b].every(id => stored().some(name => name.endsWith(id))));
  // A later page adopts what is still queued.
  const next = realm(script, { area, reply: accept });
  const adopted = next.argos.createBrowserClient(options);
  assert.equal(adopted.status().pending, 3);
  assert.equal((await adopted.flush()).pending, 0);
  assert.equal(stored().length, 0);
  second.captureException(new Error("d"));
  first.setConsent(false);
  assert.equal(stored().length, 0);
});

test("endpoints, keys and replies are checked", async () => {
  const { script } = await loadBundle();
  const page = realm(script, { reply: async () => new Response("x".repeat(70_000), { status: 200 }) });
  assert.throws(() => page.argos.fetchTransport({ endpoint: "http://example.test", key }), /https/);
  assert.throws(() => page.argos.fetchTransport({ endpoint: "https://example.test", key: "argos_x" }), /collection key/);
  const client = page.argos.createBrowserClient({ key, application, consent: true, flushIntervalMs: 0 });
  client.captureException(new Error("x"));
  assert.equal((await client.flush()).pending, 1, "an oversize reply acknowledged an event");
});
