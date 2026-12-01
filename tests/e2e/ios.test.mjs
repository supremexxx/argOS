// Runs the Swift Test Lab app on an iOS simulator against the shipped server,
// on SQLite and PostgreSQL, and provokes the failures a delivery has to survive.
// It needs macOS with Xcode, Go, OpenSSL and the PostgreSQL server tools.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { createHmac } from "node:crypto";
import { once } from "node:events";
import { mkdtemp, readdir, readFile, rm, writeFile } from "node:fs/promises";
import { createServer as createHttpsServer, request } from "node:https";
import { createServer } from "node:net";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { createInterface } from "node:readline";
import test, { after, before } from "node:test";
import { fileURLToPath } from "node:url";
import { gunzipSync } from "node:zlib";
import { Client } from "pg";

const core = fileURLToPath(new URL("../../core/", import.meta.url));
const project = fileURLToPath(new URL("../../sdks/swift/TestLab/ArgosTestLab.xcodeproj", import.meta.url));
const bundle = "test.argos.testlab";
const privateText = "synthetic private message";
const run = (command, args, options = {}) => execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout: 600000, maxBuffer: 64 * 1024 * 1024, ...options });
const simctl = (...args) => run("xcrun", ["simctl", ...args]);

// ARGOS_IOS_SIMULATOR names a device; the default is an iPhone 17 on the newest runtime.
function simulator() {
  if (process.env.ARGOS_IOS_SIMULATOR) return process.env.ARGOS_IOS_SIMULATOR;
  const version = runtime => runtime.match(/iOS-(\d+)-(\d+)/)?.slice(1).map(Number) ?? [0, 0];
  const found = Object.entries(JSON.parse(simctl("list", "devices", "available", "--json")).devices)
    .filter(([runtime]) => runtime.includes("SimRuntime.iOS"))
    .sort(([a], [b]) => version(b)[0] - version(a)[0] || version(b)[1] - version(a)[1])
    .flatMap(([, devices]) => devices).find(device => device.name === "iPhone 17");
  assert.ok(found, "no iPhone 17 simulator; set ARGOS_IOS_SIMULATOR");
  return found.udid;
}

let work, bin, app, device;
before(async () => {
  work = await mkdtemp("/tmp/argos-ios-build-");
  bin = join(work, "bin");
  run("go", ["build", "-o", bin + "/", "./cmd/argos-token", "./cmd/argos-server"], { cwd: core });
  device = simulator();
  const derived = process.env.ARGOS_IOS_DERIVED_DATA ?? join(work, "derived");
  run("xcodebuild", ["build", "-quiet", "-project", project, "-scheme", "ArgosTestLab", "-destination", "platform=iOS Simulator,id=" + device, "-derivedDataPath", derived]);
  app = join(derived, "Build/Products/Debug-iphonesimulator/ArgosTestLab.app");
  simctl("bootstatus", device, "-b");
});
after(async () => { if (work) await rm(work, { recursive: true, force: true }); });

// Starts one scenario of the app. `result` resolves with the status it prints.
function launch(env) {
  const child = spawn("xcrun", ["simctl", "launch", "--console-pty", "--terminate-running-process", device, bundle], {
    env: { ...process.env, ...Object.fromEntries(Object.entries(env).map(([key, value]) => ["SIMCTL_CHILD_" + key, String(value)])) },
    stdio: ["ignore", "pipe", "pipe"]
  });
  let output = "";
  const exited = once(child, "exit");
  const result = new Promise((resolve, reject) => {
    const timer = setTimeout(() => { child.kill(); reject(new Error("no result from the app: " + output)); }, 60000);
    const read = chunk => {
      output += chunk;
      const line = output.match(/ARGOS_RESULT (\{.*\})/);
      if (line) { clearTimeout(timer); resolve(JSON.parse(line[1])); }
    };
    child.stdout.on("data", read);
    child.stderr.on("data", read);
    child.on("exit", () => { clearTimeout(timer); reject(new Error("the app ended without a result: " + output)); });
  });
  result.catch(() => {});
  return { child, exited, result, output: () => output };
}

async function freePort() {
  const probe = createServer();
  await new Promise(resolve => probe.listen(0, "127.0.0.1", resolve));
  const { port } = probe.address();
  await new Promise(resolve => probe.close(resolve));
  return port;
}

async function until(condition, what, seconds = 60) {
  for (const deadline = Date.now() + seconds * 1000; Date.now() < deadline; await delay(200)) {
    if (await condition()) return;
  }
  assert.fail("timed out waiting for " + what);
}

function totp(secret, step) {
  const bits = [...secret].map(c => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0")).join("");
  const key = Buffer.from(bits.match(/.{8}/g).map(byte => parseInt(byte, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const sum = createHmac("sha1", key).update(counter).digest();
  return String((sum.readUInt32BE(sum.at(-1) & 15) & 0x7fffffff) % 1e6).padStart(6, "0");
}

// A test authority and a server certificate for localhost.
async function certificates(dir) {
  const path = name => join(dir, name);
  run("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", path("ca.key"), "-out", path("ca.pem"), "-days", "2", "-subj", "/CN=argOS Test Lab CA",
    "-addext", "basicConstraints=critical,CA:TRUE", "-addext", "keyUsage=critical,keyCertSign"]);
  run("openssl", ["req", "-newkey", "rsa:2048", "-nodes", "-keyout", path("key.pem"), "-out", path("leaf.csr"), "-subj", "/CN=localhost"]);
  await writeFile(path("leaf.ext"), "basicConstraints=CA:FALSE\nsubjectAltName=DNS:localhost,IP:127.0.0.1\nextendedKeyUsage=serverAuth\n");
  run("openssl", ["x509", "-req", "-in", path("leaf.csr"), "-CA", path("ca.pem"), "-CAkey", path("ca.key"), "-CAcreateserial", "-out", path("cert.pem"), "-days", "2", "-extfile", path("leaf.ext")]);
  run("openssl", ["x509", "-in", path("ca.pem"), "-outform", "DER", "-out", path("ca.der")]);
  return { cert: path("cert.pem"), key: path("key.pem"), ca: await readFile(path("ca.pem")), anchor: (await readFile(path("ca.der"))).toString("base64") };
}

// Stands between the app and the server, records every exchange and can lose an
// answer or redirect.
async function startProxy(port, tls, upstream) {
  const exchanges = [];
  const faults = [];
  const server = createHttpsServer({ cert: await readFile(tls.cert), key: await readFile(tls.key) }, (incoming, outgoing) => {
    const chunks = [];
    incoming.on("data", chunk => chunks.push(chunk));
    incoming.on("end", () => {
      const body = Buffer.concat(chunks);
      const fault = faults.shift();
      const exchange = { encoding: incoming.headers["content-encoding"], events: JSON.parse(exchangeText(body, incoming.headers["content-encoding"])).events.length };
      exchanges.push(exchange);
      if (fault?.redirect) {
        outgoing.writeHead(307, { location: fault.redirect }).end();
        return;
      }
      const forward = request({ host: "127.0.0.1", port: upstream, path: incoming.url, method: incoming.method, headers: incoming.headers, ca: tls.ca }, answer => {
        const parts = [];
        answer.on("data", part => parts.push(part));
        answer.on("end", () => {
          const reply = Buffer.concat(parts);
          exchange.status = answer.statusCode;
          if (answer.statusCode === 200) exchange.results = JSON.parse(reply).results.map(row => row.status);
          // The server has committed; the app never learns it.
          if (fault?.lose) incoming.socket.destroy();
          else outgoing.writeHead(answer.statusCode, answer.headers).end(reply);
        });
      });
      forward.on("error", () => incoming.socket.destroy());
      forward.end(body);
    });
  });
  await new Promise(resolve => server.listen(port, "127.0.0.1", resolve));
  return {
    exchanges, faults,
    async stop() { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); }
  };
}

const exchangeText = (body, encoding) => (encoding === "gzip" ? gunzipSync(body) : body).toString("utf8");

for (const engine of ["sqlite3", "postgres"]) test(`${engine}: the iOS app delivers through failures to an authorized incident`, { timeout: 900000 }, async t => {
  const dir = await mkdtemp("/tmp/argos-ios-");
  let server, proxy, pgCtl, client, db;
  const stopGateway = async () => {
    await proxy?.stop();
    proxy = undefined;
    await server?.stop();
    server = undefined;
  };
  t.after(async () => {
    try { simctl("terminate", device, bundle); } catch { /* not running */ }
    await stopGateway();
    if (client) await client.end();
    if (db) db.close();
    if (pgCtl) pgCtl("stop", "-m", "fast");
    await rm(dir, { recursive: true, force: true });
  });

  const env = { ...process.env, ARGOS_MFA_KEY: Buffer.alloc(32, 7).toString("base64").replace(/=+$/, "") };
  const sqlitePath = join(dir, "argos.db");
  const database = ["-engine", engine];
  let connectionString;
  if (engine === "postgres") {
    const postgres = run("pg_config", ["--bindir"]).trim();
    const tool = (name, args) => execFileSync(join(postgres, name), args, { timeout: 60000, stdio: "pipe" });
    const data = join(dir, "cluster");
    tool("initdb", ["-D", data, "-U", "argos_test", "-A", "trust", "--no-locale", "-E", "UTF8"]);
    pgCtl = (...args) => tool("pg_ctl", ["-D", data, "-w", "-l", join(dir, "pg.log"), ...args]);
    pgCtl("start", "-o", `-h '' -k ${dir} -p 15434 -c fsync=on -c synchronous_commit=on`);
    env.ARGOS_DATABASE_URL = `host=${dir} port=15434 user=argos_test dbname=postgres sslmode=disable`;
    connectionString = `postgresql://argos_test@localhost:15434/postgres?host=${encodeURIComponent(dir)}`;
  } else database.push("-sqlite-path", sqlitePath);

  const admin = (operation, ...flags) => JSON.parse(run(join(bin, "argos-token"), [operation, ...database, ...flags], { env }));
  const instance = admin("init", "-organization-name", "Example", "-project-slug", "mobile", "-environment-name", "test", "-login", "owner@example.test");
  const projectID = instance.project_id;
  const expires = new Date(Date.now() + 3600e3).toISOString().replace(/\.\d+Z$/, "Z");
  const createKey = () => admin("collection-create", "-project", projectID, "-environment", instance.environment_id, "-expires", expires);
  const firstKey = createKey();
  const factor = admin("mfa-enroll", "-organization", instance.organization_id, "-user", instance.user_id).totp_secret;
  const token = admin("create", "-project", projectID, "-user", instance.user_id, "-expires", expires, "-permissions", "events.read,issues.read").secret;

  if (engine === "postgres") { client = new Client({ connectionString }); await client.connect(); }
  else { db = new DatabaseSync(sqlitePath); db.exec("PRAGMA busy_timeout=5000"); }
  const query = async (sql, args = []) => db ? db.prepare(sql.replace(/\$(\d+)/g, "?$1")).all(...args) : (await client.query(sql, args)).rows;
  const count = async sql => Number((await query(sql))[0].n);
  const stored = async () => (await query("SELECT event_id, body FROM event_payloads")).map(row => ({ id: row.event_id, text: row.body, event: JSON.parse(row.body) }));
  const received = () => count("SELECT COUNT(*) AS n FROM event_payloads");

  const tls = await certificates(dir);
  const catalog = join(dir, "privacy.json");
  await writeFile(catalog, JSON.stringify({ [projectID]: {
    "application.id": ["argos.testlab"], "application.platform": ["ios"], "sdk.name": ["argos.swift"],
    "payload.type": ["ArgosTestLab.CheckoutError", "TestLabException"],
    "payload.frames[].file": ["ArgosTestLab/Lab.swift"], "payload.frames[].function": ["checkout()"], "payload.frames[].module": ["ArgosTestLab"],
    "payload.category": ["checkout"]
  } }));

  // The app keeps one address, as its queue belongs to it.
  const port = await freePort();
  const managementPort = await freePort();
  async function startServer(listen, ...flags) {
    const child = spawn(join(bin, "argos-server"), [...database, "-tls-cert", tls.cert, "-tls-key", tls.key, "-management-listen", `127.0.0.1:${managementPort}`,
      "-ingest-listen", `127.0.0.1:${listen}`, "-privacy-catalog", catalog, "-retention-interval", "0", ...flags], { env, stdio: ["ignore", "pipe", "inherit"] });
    await once(createInterface({ input: child.stdout }), "line");
    server = { async stop() { if (child.exitCode === null) { child.kill("SIGTERM"); await once(child, "exit"); } } };
  }
  const direct = async (...flags) => { await stopGateway(); await startServer(port, ...flags); };
  const proxied = async () => {
    await stopGateway();
    const upstream = await freePort();
    await startServer(upstream);
    proxy = await startProxy(port, tls, upstream);
  };

  const settings = (scenario, extra = {}) => ({
    ARGOS_ENDPOINT: `https://localhost:${port}`, ARGOS_KEY: firstKey.secret, ARGOS_CA: tls.anchor, ARGOS_SCENARIO: scenario, ...extra
  });
  async function scenario(name, extra) {
    const running = launch(settings(name, extra));
    const result = await running.result;
    await running.exited;
    return result;
  }

  try { simctl("uninstall", device, bundle); } catch { /* not installed */ }
  simctl("install", device, app);

  await t.test("offline events are filtered on disk and outlive the process", async () => {
    const running = launch(settings("hold", { ARGOS_COUNT: 2 }));
    const result = await running.result;
    assert.deepEqual([result.state, result.pending, result.losses, result.storageFailures], ["running", 3, {}, 0]);
    simctl("terminate", device, bundle);
    await running.exited;
    const root = join(simctl("get_app_container", device, bundle, "data").trim(), "Library/Application Support/argos");
    const files = (await readdir(root, { recursive: true, withFileTypes: true })).filter(entry => entry.isFile());
    assert.ok(files.some(file => file.name === "queue.sqlite3"), "a persistent queue");
    for (const file of files) {
      const content = await readFile(join(file.parentPath, file.name));
      assert.ok(!content.includes(privateText), file.name);
      assert.ok(!content.includes(firstKey.secret), file.name);
    }
  });

  await t.test("a later run delivers them once the server is up", async () => {
    await direct();
    const result = await scenario("deliver");
    assert.deepEqual([result.state, result.pending, result.losses], ["running", 0, {}]);
    const events = await stored();
    assert.deepEqual(events.map(row => row.event.event_type).sort(), ["error.handled", "log.entry", "log.entry"]);
    const [error] = events.filter(row => row.event.event_type === "error.handled");
    assert.equal(error.event.payload.type, "ArgosTestLab.CheckoutError");
    assert.deepEqual([error.event.payload.frames[0].file, error.event.payload.frames[0].function], ["ArgosTestLab/Lab.swift", "checkout()"]);
    assert.deepEqual([error.event.sdk.name, error.event.application.platform], ["argos.swift", "ios"]);
  });

  await t.test("a lost answer is retried and counted once", async () => {
    const before = await received();
    await proxied();
    proxy.faults.push({ lose: true });
    const first = await scenario("capture", { ARGOS_COUNT: 0 });
    assert.equal(first.pending, 1);
    assert.equal((await scenario("deliver")).pending, 0);
    assert.deepEqual(proxy.exchanges.map(exchange => exchange.results), [["accepted"], ["duplicate"]]);
    assert.equal(await received(), before + 1);
  });

  await t.test("a limited server is waited for and large batches are compressed", async () => {
    const before = await received();
    await stopGateway();
    const upstream = await freePort();
    await startServer(upstream, "-ingest-rate", "1");
    proxy = await startProxy(port, tls, upstream);
    const first = await scenario("capture", { ARGOS_COUNT: 350 });
    assert.ok(first.pending > 0, "the first flush is limited");
    assert.equal((await scenario("deliver", { ARGOS_WAIT: 40 })).pending, 0);
    assert.ok(proxy.exchanges.some(exchange => exchange.status === 429));
    assert.ok(proxy.exchanges.some(exchange => exchange.encoding === "gzip" && exchange.events === 100));
    assert.equal(await received(), before + 351);
  });

  let currentKey = firstKey.secret;
  await t.test("a revoked key suspends delivery and a new key resumes the same queue", async () => {
    const before = await received();
    await direct();
    admin("collection-revoke", "-project", projectID, "-token-id", firstKey.id);
    const refused = await scenario("capture");
    assert.deepEqual([refused.suspended, refused.state, refused.pending], [true, "degraded", 2]);
    assert.equal(await received(), before);
    currentKey = createKey().secret;
    const resumed = await scenario("deliver", { ARGOS_KEY: currentKey });
    assert.deepEqual([resumed.suspended, resumed.pending], [false, 0]);
    assert.equal(await received(), before + 2);
  });

  await t.test("nothing goes to a server whose certificate is not trusted", async () => {
    await proxied();
    const untrusted = await scenario("capture", { ARGOS_KEY: currentKey, ARGOS_CA: "" });
    assert.equal(untrusted.pending, 2);
    assert.equal(proxy.exchanges.length, 0);
    assert.equal((await scenario("deliver", { ARGOS_KEY: currentKey })).pending, 0);
    assert.equal(proxy.exchanges.length, 1);
  });

  await t.test("an uncaught exception is saved while the app dies and sent by the next run", async () => {
    await direct();
    const before = await received();
    const crashing = launch(settings("crash", { ARGOS_KEY: currentKey }));
    await crashing.exited;
    assert.ok(!crashing.output().includes("ARGOS_RESULT"));
    assert.match(crashing.output(), /TestLabException/, "the system still reports the exception");
    assert.equal((await scenario("deliver", { ARGOS_KEY: currentKey })).pending, 0);
    assert.equal(await received(), before + 1);
    const [report] = (await stored()).filter(row => row.event.event_type === "error.exception");
    assert.deepEqual([report.event.payload.type, report.event.payload.handled, report.event.severity], ["TestLabException", false, "fatal"]);
    assert.ok(report.event.payload.frames.some(frame => frame.module === "ArgosTestLab" && /^0x[0-9a-f]+$/.test(frame.address)));
  });

  await t.test("withdrawn consent discards what was waiting", async () => {
    await stopGateway();
    assert.equal((await scenario("capture", { ARGOS_KEY: currentKey })).pending, 2);
    const withdrawn = await scenario("withdraw", { ARGOS_KEY: currentKey });
    assert.deepEqual([withdrawn.pending, withdrawn.losses.retention_expired], [0, undefined]);
    const before = await received();
    await direct();
    assert.equal((await scenario("deliver", { ARGOS_KEY: currentKey })).pending, 0);
    assert.equal(await received(), before);
  });

  await t.test("a redirect is not followed", async () => {
    await proxied();
    const elsewherePort = await freePort();
    const elsewhere = await startProxy(elsewherePort, tls, 9);
    t.after(() => elsewhere.stop());
    proxy.faults.push({ redirect: `https://localhost:${elsewherePort}/api/ingest/v1/envelopes` });
    const redirected = await scenario("capture", { ARGOS_KEY: currentKey });
    assert.equal(redirected.pending, 2);
    assert.equal(proxy.exchanges.length, 1);
    assert.equal(elsewhere.exchanges.length, 0);
    await scenario("withdraw", { ARGOS_KEY: currentKey });
  });

  await t.test("the processed errors are read as incidents", async () => {
    await direct();
    const total = await received();
    await until(async () => await count("SELECT COUNT(*) AS n FROM jobs WHERE state='succeeded'") === total, "every job");
    assert.ok((await stored()).every(row => !row.text.includes(privateText)));
    const issueOf = async id => (await query("SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", [projectID, id]))[0].issue_id;
    const events = await stored();
    const handled = await Promise.all(events.filter(row => row.event.event_type === "error.handled").map(row => issueOf(row.id)));
    assert.ok(handled.length > 1);
    assert.equal(new Set(handled).size, 1, "one incident for the same handled error");
    const uncaught = await issueOf(events.find(row => row.event.event_type === "error.exception").id);
    assert.notEqual(uncaught, handled[0]);

    const call = (method, path, body) => new Promise((resolve, reject) => {
      const req = request({ host: "127.0.0.1", port: managementPort, method, path, ca: tls.ca, headers: { "content-type": "application/json", authorization: "Bearer " + token } }, response => {
        const parts = [];
        response.on("data", part => parts.push(part));
        response.on("end", () => resolve({ status: response.statusCode, body: parts.length ? JSON.parse(Buffer.concat(parts)) : null }));
      });
      req.on("error", reject);
      req.end(body === undefined ? undefined : JSON.stringify(body));
    });
    assert.equal((await call("POST", "/api/v1/mfa/verify", { code: totp(factor, Math.floor(Date.now() / 30000)) })).status, 204);
    for (const issue of [handled[0], uncaught]) {
      const read = await call("GET", `/api/v1/projects/${projectID}/issues/${issue}`);
      assert.deepEqual([read.status, read.body.issue_id], [200, issue]);
    }
  });
});
