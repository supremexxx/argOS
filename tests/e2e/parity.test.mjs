// The Go gateway must answer and store exactly like the JavaScript reference
// implementation it replaces. Both receive the same requests, each on its own
// copy of one database.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { request, Agent } from "node:https";
import { createInterface } from "node:readline";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { gzipSync } from "node:zlib";
import { startIngestion } from "../../ingestion/server.mjs";
import { catalogPaths } from "../../protocol/contracts/v1/privacy.mjs";
import examples from "../../protocol/fixtures/v1/family-examples.json" with { type: "json" };
import base from "../../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };

const core = fileURLToPath(new URL("../../core/", import.meta.url));

let sequence = 0;
const uuid = () => "01234567-89ab-4def-8abc-" + String(++sequence).padStart(12, "0");

// One event per type, carrying every optional field the schema knows.
const events = examples.map(example => ({
  ...base.events[0], ...structuredClone(example),
  sequence: "18446744073709551615", severity: "info", session_id: uuid(), installation_id: uuid(),
  trace_id: "0123456789abcdef0123456789abcdef", span_id: "0123456789abcdef",
  attributes: { phase: "x", source: "kept", reason: "dropped", other: 1, flag: true },
  breadcrumbs: [{ name: "x" }, { name: "unlisted" }, { other: 1 }],
  device: { os_name: "iOS", os_version: "27.2", model: "synthetic", id: "x" }
}));

const unusual = "é\u2028\u2029😀 \"quoted\" \\ \b\f\n\r\t\u0001\u001f\u007f <>&";
const replacements = [
  "0123456789abcdef0123456789abcdef01234567", "E2C1B7A4-0B1D-3C4E-9F00-0123456789AB",
  null, "", "x", "unlisted", unusual, "[redacted]", "/items/1?q=1#f", "//host", "/a b", "/a\u00a0b", "0x1F", "0xzz", "GET", "PATCH", "get", "high", "ok", "ended",
  "y".repeat(129), "2026-12-31T23:59:60Z", "2024-02-29T00:00:00.1234567+00:00", "2026-02-29T00:00:00Z", "1969-12-31T23:59:59.999999Z", "2026-01-01t00:00:00z", "1.7", "00000000000000000000000000000000",
  0, -0.0, 1, -1, 0.1, 1.5, 100, 599, 600, 1e-7, 1e21, 1.2345678901234567e300, 9007199254740992, 5e-324,
  true, false, [], {}, [null], [{}], [{ name: "x" }], [{ raw: "x" }], { name: "x" }
];

function paths(value, prefix = []) {
  if (!value || typeof value !== "object") return [];
  return Object.keys(value).flatMap(key => {
    const path = [...prefix, key];
    return [path, ...paths(value[key], path)];
  });
}

function mutate(event, path, replacement) {
  const copy = structuredClone(event);
  let target = copy;
  for (const key of path.slice(0, -1)) target = target[key];
  const last = path.at(-1);
  if (replacement === undefined) { if (Array.isArray(target)) target.splice(Number(last), 1); else delete target[last]; }
  else target[last] = structuredClone(replacement);
  return copy;
}

// Every path of every type takes each replacement in turn, one per event.
function mutations() {
  const out = [];
  for (const [index, event] of events.entries()) {
    out.push(event);
    const all = paths(event).filter(path => path[0] !== "event_id");
    for (const [position, path] of all.entries()) {
      out.push(mutate(event, path, undefined));
      // Rotating through the list covers each replacement on many paths.
      for (let step = 0; step < 12; step++) out.push(mutate(event, path, replacements[(index * 7 + position * 12 + step) % replacements.length]));
    }
  }
  return out.map(event => ({ ...event, event_id: event.event_id === undefined ? undefined : uuid() }));
}

function catalog() {
  const values = ["x", "kept", unusual, "[redacted]", "/items/1", "/a b", "/a\u00a0b", "GET"];
  const strings = value => typeof value === "string" ? [value] : value && typeof value === "object" ? Object.values(value).flatMap(strings) : [];
  const allowed = [...new Set([...values, ...events.flatMap(strings)])].filter(value => Buffer.byteLength(value) <= 128).slice(0, 100);
  // "device" lists the fields a project keeps rather than values.
  const fields = { device: ["os_name", "os_version", "model"], build_ids: ["hex"] };
  return Object.fromEntries(catalogPaths.map(path => [path, fields[path] ?? allowed]));
}

const batch = (...items) => ({ ...base, envelope_id: uuid(), events: items });
const json = value => Buffer.from(JSON.stringify(value));
const fresh = (changes = {}) => ({ ...events[0], event_id: uuid(), ...changes });

function wireCases() {
  const cases = [];
  const add = (name, body, headers = {}) => cases.push({ name, body: Buffer.isBuffer(body) ? body : Buffer.from(body), headers });
  const one = () => JSON.stringify(batch(fresh()));
  const raw = (text, replace) => text.replace('"schema_version":"1.0","event_id"', replace + '"schema_version":"1.0","event_id"');
  for (const text of ["", " ", "{", "}", "[]", "{}", "null", "true", "1", '"x"', "[1,]", "{\"a\":01}", "{\"a\":tru}", "{\"a\":\"\\x\"}", "{\"\\ud800\":1,\"\\ud801\":2}"]) add("text " + text, text);
  add("byte order mark", "\ufeff" + one());
  add("invalid utf-8", Buffer.concat([Buffer.from(one().slice(0, -1)), Buffer.from([0xff]), Buffer.from("}")]));
  add("trailing text", one() + "x");
  add("surrounding space", " \r\n\t" + one() + " \n");
  add("duplicate root key", one().replace("{", '{"schema_version":"1.0",'));
  add("duplicate events key", one().replace("{", '{"events":[],'));
  add("duplicate event key", raw(one(), '"severity":"info","severity":"info",'));
  add("duplicate escaped key", raw(one(), '"a":1,"\\u0061":2,'));
  add("duplicate beside valid", raw(JSON.stringify(batch(fresh(), fresh())), '"d":1,"d":2,'));
  for (const depth of [7, 8, 9, 10, 11]) {
    const nested = "[".repeat(depth) + "]".repeat(depth);
    add("event depth " + depth, raw(one(), `"deep":${nested},`));
    add("root depth " + depth, one().replace("{", `{"deep":${nested},`));
  }
  add("huge number in event", raw(JSON.stringify(batch(fresh(), fresh())), '"n":1e400,'));
  add("huge number alone", raw(one(), '"n":-1e400,'));
  add("imprecise number", one().replace('"line":12', '"line":9007199254740993'));
  const backslash = String.fromCharCode(92);
  const escaped = units => '"' + units.map(unit => backslash + "u" + unit).join("") + '"';
  for (const [name, key] of [["pair", ["d83d", "de00"]], ["lone high", ["d800"]], ["lone low", ["dc00"]], ["reversed", ["de00", "d83d"]]]) {
    add("surrogate key " + name, raw(JSON.stringify(batch(fresh(), fresh())), `"extra":{${escaped(key)}:"a"},`));
    add("surrogate root key " + name, one().replace("{", `{${escaped(key)}:1,`));
  }
  add("colliding surrogate keys", raw(one(), `"attributes2":{${escaped(["d800"])}:{},${escaped(["d801"])}:"a"},`));
  add("huge number at root", one().replace("{", '{"n":1e400,'));
  add("tiny number", raw(one(), '"n":1e-400,'));
  add("hundred events", json(batch(...Array.from({ length: 100 }, () => fresh()))));
  add("too many events", json(batch(...Array.from({ length: 101 }, () => fresh()))));
  const large = () => fresh({ filler: "y".repeat(256 * 1024) });
  add("oversize alone", json(batch(large())));
  add("oversize beside valid", json(batch(large(), fresh())));
  add("oversize envelope", json({ ...batch(fresh()), filler: "y".repeat(5 * 1024 * 1024) }));
  for (const id of [undefined, null, 5, "", "short", "g".repeat(36), uuid().toUpperCase()]) add("event id " + id, json(batch(fresh({ event_id: id }), fresh())));
  const repeated = fresh();
  add("repeated id", json(batch(repeated, repeated, fresh())));
  add("repeated id with invalid", json(batch(repeated, { ...repeated, payload: {} })));
  add("event not object", json(batch(5, null, "x", [], fresh())));
  for (const change of [{ events: [] }, { events: {} }, { events: "x" }, { events: undefined }, { envelope_id: undefined }, { envelope_id: "x" }, { schema_version: "2.0" }, { schema_version: "1.9" }, { sent_at: "x" }, { sent_at: "2026-12-01T00:00:00Z" }, { extra: 1 }]) {
    add("envelope " + JSON.stringify(change), json({ ...batch(fresh()), ...change }));
  }
  const stored = fresh();
  const first = json(batch(stored));
  add("first delivery", first);
  add("same delivery", first);
  add("same id other content", json(batch({ ...stored, timestamp: "2026-11-30T00:00:00Z" })));
  add("same id other case", json(batch({ ...stored, event_id: stored.event_id.toUpperCase() })));
  add("self parent span", json(batch({ ...events.find(e => e.event_type === "trace.span"), event_id: uuid(), payload: { name: "x", duration_ms: 1, status: "ok", parent_span_id: "0123456789abcdef" } })));
  const gzip = { "content-encoding": "gzip" };
  add("gzip", gzipSync(one()), gzip);
  add("gzip truncated", gzipSync(one()).subarray(0, 20), gzip);
  add("gzip trailing byte", Buffer.concat([gzipSync(one()), Buffer.from([1])]), gzip);
  add("gzip trailing zeros", Buffer.concat([gzipSync(one()), Buffer.alloc(20)]), gzip);
  const text = one();
  add("gzip two members", Buffer.concat([gzipSync(text.slice(0, 50)), gzipSync(text.slice(50))]), gzip);
  add("gzip not compressed", one(), gzip);
  add("gzip empty", "", gzip);
  add("gzip expanding", gzipSync(Buffer.alloc(6 * 1024 * 1024, 32)), gzip);
  add("identity encoding", one(), { "content-encoding": "identity" });
  add("unknown encoding", one(), { "content-encoding": "br" });
  add("upper encoding", gzipSync(one()), { "content-encoding": "GZIP" });
  add("content type", one(), { "content-type": "text/plain" });
  add("content type parameter", one(), { "content-type": "application/json; charset=utf-8" });
  add("bad key", one(), { authorization: "Bearer argos_ingest_wrong" });
  add("basic scheme", one(), { authorization: "Basic eDp5" });
  return cases;
}

function send(port, key, { body, headers }, method = "POST", path = "/api/ingest/v1/envelopes") {
  return new Promise((resolve, reject) => {
    let answered = false;
    const req = request({ host: "127.0.0.1", port, method, path, rejectUnauthorized: false, agent: new Agent({ keepAlive: false }),
      headers: { "content-type": "application/json", authorization: "Bearer " + key, "content-length": body.length, ...headers } }, res => {
      answered = true;
      const chunks = [];
      res.on("data", chunk => chunks.push(chunk));
      res.on("end", () => {
        const text = Buffer.concat(chunks).toString();
        resolve({ status: res.statusCode, body: text ? JSON.parse(text) : null, headers: res.headers });
      });
    });
    // A refused oversize body may break the upload after the answer arrived.
    req.on("error", error => { if (!answered) reject(error); });
    req.end(body);
  });
}

test("Go gateway matches the JavaScript reference", { timeout: 600000 }, async t => {
  const dir = await mkdtemp("/tmp/argos-parity-");
  let node, server, databases = [];
  t.after(async () => {
    if (node) await new Promise(resolve => node.close(resolve));
    if (server && server.exitCode === null) { server.kill("SIGTERM"); await once(server, "exit"); }
    for (const db of databases) db.close();
    await rm(dir, { recursive: true, force: true });
  });
  execFileSync("go", ["build", "-o", dir + "/", "./cmd/argos-server", "./cmd/argos-token"], { cwd: core, stdio: "inherit", timeout: 300000 });
  const reference = join(dir, "node.db"), candidate = join(dir, "go.db");
  const admin = (operation, ...flags) => JSON.parse(execFileSync(join(dir, "argos-token"), [operation, "-engine", "sqlite3", "-sqlite-path", reference, ...flags], { encoding: "utf8", timeout: 60000 }));
  const instance = admin("init", "-organization-name", "Example", "-project-slug", "mobile", "-environment-name", "production", "-login", "owner@example.test");
  const expires = new Date(Date.now() + 3600e3).toISOString().replace(/\.\d+Z$/, "Z");
  const key = admin("collection-create", "-project", instance.project_id, "-environment", instance.environment_id, "-expires", expires).secret;
  const copy = new DatabaseSync(reference);
  copy.exec(`VACUUM INTO '${candidate}'`);
  copy.close();
  const cert = join(dir, "cert.pem"), tlsKey = join(dir, "key.pem"), privacy = join(dir, "privacy.json");
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", tlsKey, "-out", cert, "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-days", "1"], { stdio: "ignore" });
  await writeFile(privacy, JSON.stringify({ [instance.project_id]: catalog() }));
  const origin = "https://app.example.test";
  node = await startIngestion({ engine: "sqlite3", sqlitePath: reference, certPath: cert, keyPath: tlsKey, privacyCatalogPath: privacy, allowedOrigins: origin, limits: {}, port: 0 });
  server = spawn(join(dir, "argos-server"), ["-engine", "sqlite3", "-sqlite-path", candidate, "-tls-cert", cert, "-tls-key", tlsKey, "-management-listen", "", "-ingest-listen", "127.0.0.1:0", "-ingest-rate", "0", "-ingest-origins", origin, "-privacy-catalog", privacy, "-workers", "0", "-retention-interval", "0"], { stdio: ["ignore", "pipe", "inherit"] });
  const [line] = await once(createInterface({ input: server.stdout }), "line");
  const ports = [node.address().port, Number(JSON.parse(line).ingestion.split(":").at(-1))];

  const differences = [];
  const statuses = new Map();
  async function compare(name, input, method, path) {
    const [expected, actual] = await Promise.all(ports.map(port => send(port, key, input, method, path)));
    const shape = reply => ({
      status: reply.status, body: reply.body,
      headers: Object.fromEntries(["allow", "cache-control", "vary", "access-control-allow-origin", "access-control-allow-methods", "access-control-allow-headers", "access-control-expose-headers", "access-control-max-age", "retry-after"].map(header => [header, reply.headers[header]]))
    });
    try { assert.deepStrictEqual(shape(actual), shape(expected)); }
    catch { differences.push({ name, input: input.body.subarray(0, 600).toString(), expected: JSON.stringify(shape(expected)).slice(0, 600), actual: JSON.stringify(shape(actual)).slice(0, 600) }); }
    for (const row of expected.body?.results ?? []) statuses.set(row.status, (statuses.get(row.status) ?? 0) + 1);
    return expected;
  }

  for (const input of wireCases()) await compare(input.name, input);
  const empty = { body: Buffer.alloc(0), headers: {} };
  await compare("method", empty, "GET");
  await compare("query", empty, "POST", "/api/ingest/v1/envelopes?x=1");
  await compare("unknown path", empty, "POST", "/api/other");
  await compare("preflight", { body: Buffer.alloc(0), headers: { origin, "access-control-request-method": "POST" } }, "OPTIONS");
  await compare("foreign preflight", { body: Buffer.alloc(0), headers: { origin: "https://other.example.test", "access-control-request-method": "POST" } }, "OPTIONS");
  await compare("allowed origin", { body: json(batch(fresh())), headers: { origin } });
  const all = mutations();
  for (let start = 0; start < all.length && differences.length < 20; start += 50) {
    const items = all.slice(start, start + 50);
    await compare("mutations " + start, { body: json(batch(...items)), headers: {} });
  }
  assert.deepEqual(differences.slice(0, 5), [], `${differences.length} differences`);

  databases = [reference, candidate].map(path => new DatabaseSync(path));
  const rows = sql => databases.map(db => db.prepare(sql).all().map(row => ({ ...row, ...(row.digest ? { digest: Buffer.from(row.digest).toString("hex") } : {}) })));
  for (const sql of [
    "SELECT event_id, body FROM event_payloads ORDER BY event_id",
    "SELECT event_id, wire_id, event_type, schema_version, sdk_name, occurred_at, environment_id FROM events ORDER BY event_id",
    "SELECT event_id, digest, environment_id FROM event_dedup ORDER BY event_id",
    "SELECT job_id, job_type, state FROM jobs ORDER BY job_id"
  ]) {
    const [expected, actual] = rows(sql);
    assert.equal(actual.length, expected.length, sql);
    for (const [index, row] of expected.entries()) assert.deepStrictEqual({ ...actual[index] }, { ...row }, sql);
  }
  // The corpus must exercise both acceptance and refusal substantially.
  t.diagnostic(`${all.length} mutated events, outcomes ${JSON.stringify(Object.fromEntries(statuses))}, ${rows("SELECT event_id FROM events")[0].length} stored`);
  assert(statuses.get("accepted") > 1000 && statuses.get("rejected_permanent") > 1000);
});
