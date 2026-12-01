// Scenarios an application on a device or simulator runs against the shipped
// server, on SQLite and PostgreSQL, through the failures a delivery has to
// survive. A driver tells how to start the application and what it reports.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { createHmac } from "node:crypto";
import { once } from "node:events";
import { writeFileSync } from "node:fs";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer as createHttpServer } from "node:http";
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
const privateText = "synthetic private message";
export const run = (command, args, options = {}) => execFileSync(command, args, { encoding: "utf8", stdio: ["ignore", "pipe", "pipe"], timeout: 600000, maxBuffer: 64 * 1024 * 1024, ...options });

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
      const text = exchangeText(body, incoming.headers["content-encoding"]);
      const exchange = { encoding: incoming.headers["content-encoding"], events: JSON.parse(text).events.length, bytes: body.length, rawBytes: Buffer.byteLength(text) };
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

// What a server lists to keep the context and sessions of either platform.
const contextCatalog = {
  "payload.screen": ["Checkout"], "breadcrumbs[].name": ["Checkout", "checkout.open", "app.foreground", "app.background"],
  "attributes.phase": ["checkout"], "payload.end_reason": ["timeout", "interrupted", "manual", "shutdown"],
  "device": ["os_name", "os_version", "model"]
};

// What a server lists to keep the requests and measures of either platform.
const measureCatalog = {
  "payload.route": ["/items/{item}"], "payload.failure_category": ["timeout", "dns", "connection", "tls", "cancelled", "other"],
  "payload.metric": ["startup.cold", "frames.slow", "frames.frozen", "memory.peak", "memory.warnings", "cpu.usage"],
  "payload.unit": ["ms", "%", "bytes", "1"],
  // Spans, flows and named events.
  "payload.name": ["checkout", "payment", "tapped", "events.captured", "events.lost", "queue.pending", "storage.failures", "delivery.failures", "init.ms", "config.version", "config.sync_age_s"],
  "payload.definition": ["onboarding"], "payload.version": ["1"], "payload.step": ["profile", "avatar"]
};

export function deviceScenarios(driver) {
  let work, bin;
  before(async () => {
    work = await mkdtemp("/tmp/argos-device-build-");
    bin = join(work, "bin");
    run("go", ["build", "-o", bin + "/", "./cmd/argos-token", "./cmd/argos-server"], { cwd: core });
    await driver.prepare(work);
  });
  after(async () => { if (work) await rm(work, { recursive: true, force: true }); });

  for (const engine of ["sqlite3", "postgres"]) test(`${engine}: the ${driver.name} app delivers through failures to an authorized incident`, { timeout: 900000 }, async t => {
    const dir = await mkdtemp("/tmp/argos-device-");
    let server, proxy, pgCtl, client, db;
    const stopGateway = async () => {
      await proxy?.stop();
      proxy = undefined;
      await server?.stop();
      server = undefined;
    };
    t.after(async () => {
      driver.terminate();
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
      pgCtl("start", "-o", `-h '' -k ${dir} -p 15435 -c fsync=on -c synchronous_commit=on`);
      env.ARGOS_DATABASE_URL = `host=${dir} port=15435 user=argos_test dbname=postgres sslmode=disable`;
      connectionString = `postgresql://argos_test@localhost:15435/postgres?host=${encodeURIComponent(dir)}`;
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
    await writeFile(catalog, JSON.stringify({ [projectID]: { ...driver.catalog, ...contextCatalog, ...measureCatalog } }));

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
      const running = driver.launch(settings(name, extra));
      const result = await running.result;
      await running.finish();
      return result;
    }

    driver.install();
    driver.reach(port);

    // The incident of each event, once every event received has been processed.
    const issuesOf = async events => {
      const total = await received();
      await until(async () => await count("SELECT COUNT(*) AS n FROM jobs WHERE state='succeeded'") === total, "every job");
      return Promise.all(events.map(async event =>
        (await query("SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", [projectID, event.event_id]))[0].issue_id));
    };

    await t.test("offline events are filtered on disk and outlive the process", async () => {
      const running = driver.launch(settings("hold", { ARGOS_COUNT: 2 }));
      const result = await running.result;
      assert.deepEqual([result.state, result.pending, result.losses, result.storageFailures], ["running", 3, {}, 0]);
      await running.kill();
      const files = driver.queueFiles();
      assert.ok(files.some(file => file.name === "queue.sqlite3"), "a persistent queue");
      for (const file of files) {
        assert.ok(!file.content.includes(privateText), file.name);
        assert.ok(!file.content.includes(firstKey.secret), file.name);
      }
    });

    await t.test("a later run delivers them once the server is up", async () => {
      await direct();
      const result = await scenario("deliver");
      assert.deepEqual([result.state, result.pending, result.losses], ["running", 0, {}]);
      const events = await stored();
      assert.deepEqual(events.map(row => row.event.event_type).sort(), ["error.handled", "log.entry", "log.entry"]);
      const [error] = events.filter(row => row.event.event_type === "error.handled");
      driver.checkHandled(error.event.payload);
      assert.deepEqual([error.event.sdk.name, error.event.application.platform], [driver.sdk, driver.platform]);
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
      const report = await driver.crash(settings("crash", { ARGOS_KEY: currentKey }));
      assert.match(report, /TestLabException/, "the system still reports the exception");
      assert.equal((await scenario("deliver", { ARGOS_KEY: currentKey })).pending, 0);
      assert.equal(await received(), before + 1);
      const [saved] = (await stored()).filter(row => row.event.event_type === "error.exception");
      assert.deepEqual([saved.event.payload.handled, saved.event.severity], [false, "fatal"]);
      driver.checkUncaught(saved.event.payload);
    });

    await t.test("withdrawn consent discards what was waiting", async () => {
      await stopGateway();
      assert.equal((await scenario("capture", { ARGOS_KEY: currentKey })).pending, 2);
      const withdrawn = await scenario("withdraw", { ARGOS_KEY: currentKey });
      assert.deepEqual([withdrawn.pending, withdrawn.losses], [0, {}]);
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

    await t.test("context joins the events and the allowed device fields are stored", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const result = await scenario("context", { ARGOS_KEY: currentKey, ARGOS_DEVICE: "true" });
      assert.deepEqual([result.pending, result.losses], [0, {}]);
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event);
      assert.deepEqual(added.map(event => event.event_type).sort(), ["error.handled", "navigation.screen"]);
      const error = added.find(event => event.event_type === "error.handled");
      assert.deepEqual(error.attributes, { phase: "checkout" });
      assert.deepEqual(error.breadcrumbs, [{ name: "Checkout" }, { name: "checkout.open" }]);
      assert.equal(added.find(event => event.event_type === "navigation.screen").payload.screen, "Checkout");
      for (const event of added) {
        assert.deepEqual(Object.keys(event.device).sort(), ["model", "os_name", "os_version"]);
        assert.equal(event.device.os_name, driver.system);
      }
      assert.ok((await stored()).filter(row => before.has(row.id)).every(row => row.event.device === undefined), "only when asked");
    });

    await t.test("sessions follow the application, its absences and its deaths", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const lifecycle = { ARGOS_KEY: currentKey, ARGOS_LIFECYCLE: "true", ARGOS_SESSION_TIMEOUT: 8 };
      const added = async () => (await stored()).filter(row => !before.has(row.id)).map(row => row.event);
      const pause = seconds => delay(seconds * 1000);

      const first = driver.launch(settings("session", lifecycle));
      await first.result;
      await pause(2);
      // A short absence resumes the session; one past the timeout replaces it.
      driver.background();
      await pause(2);
      driver.foreground();
      await pause(2);
      driver.background();
      await pause(11);
      driver.foreground();
      await pause(2);
      await first.kill();
      assert.equal((await scenario("deliver", lifecycle)).pending, 0);
      await driver.crash(settings("crash", lifecycle));
      assert.equal((await scenario("deliver", lifecycle)).pending, 0);

      // A session that ended at once starts and ends at the same instant.
      const rank = event => ["session.start", "", "session.end"].indexOf(event.event_type.startsWith("session.") && event.event_type !== "session.heartbeat" ? event.event_type : "");
      const events = (await added()).sort((a, b) => a.timestamp.localeCompare(b.timestamp) || rank(a) - rank(b));
      assert.ok(events.every(event => event.session_id), "every event belongs to a session");
      const name = event => [event.event_type, event.event_type.startsWith("session.") ? event.payload.state : undefined, event.payload.end_reason].filter(Boolean).join(":");
      const starts = events.filter(event => event.event_type === "session.start").map(event => event.session_id);
      const reports = starts.map(id => events.filter(event => event.session_id === id && event.event_type.startsWith("session.")).map(name));
      assert.deepEqual(reports, [
        ["session.start:started", "session.heartbeat:background", "session.heartbeat:resumed", "session.heartbeat:background", "session.end:ended:timeout"],
        ["session.start:started", "session.end:unknown:interrupted"],
        ["session.start:started", "session.end:unknown:interrupted"],
        ["session.start:started", "session.end:crashed:interrupted"],
        ["session.start:started"]
      ]);
      const crash = events.find(event => event.event_type === "error.exception");
      assert.equal(crash.session_id, starts[3]);
      assert.deepEqual(crash.breadcrumbs, [{ name: "app.foreground" }]);
      assert.equal(events.filter(event => event.event_type === "lifecycle.background").length, 2);
    });

    await t.test("a blocked main thread is reported as an estimate", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const blocked = { ARGOS_KEY: currentKey, ARGOS_HANGS: "true", ARGOS_HANG_THRESHOLD: 1000, ARGOS_BLOCK: 3000 };
      for (let run = 0; run < 2; run++) assert.equal((await scenario("block", blocked)).storageFailures, 0);
      assert.equal((await scenario("deliver", blocked)).pending, 0);
      // The queue may also hold events of the sessions scenario.
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event).filter(event => event.event_type === "crash.hang");
      assert.ok(added.length >= 2, "a report for each block");
      for (const event of added) {
        assert.deepEqual([event.severity, event.payload.category, event.payload.source, event.payload.confidence], ["warning", "hang", "watchdog", "medium"]);
      }
      await driver.checkHangs(added, issuesOf);
    });

    await t.test("what the system recorded about dead processes is reported once", { skip: !driver.diagnoses?.() && "this system keeps no such record" }, async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const added = async type => (await stored()).filter(row => !before.has(row.id) && row.event.event_type === type).map(row => row.event);
      const settingsOf = { ARGOS_KEY: currentKey, ARGOS_DIAGNOSTICS: "true", ARGOS_LIFECYCLE: "true" };
      // The report is read in the background after a start, so a run may end before it is queued.
      const reported = async (type, number) => until(async () => {
        await scenario("deliver", settingsOf);
        return (await added(type)).length >= number;
      }, number + " " + type);
      await scenario("deliver", settingsOf);
      for (const number of [1, 2]) {
        await driver.crashNatively(settings("native", settingsOf));
        await reported("crash.native", number);
      }
      await driver.freeze(settings("anr", settingsOf));
      await reported("crash.anr", 1);
      await scenario("deliver", settingsOf);

      const native = await added("crash.native");
      const frozen = await added("crash.anr");
      assert.deepEqual([native.length, frozen.length], [2, 1], "each death once");
      await driver.checkSystemReports(native, frozen, issuesOf);
      const ends = (await added("session.end")).filter(event => event.payload.state === "crashed").map(event => event.session_id);
      assert.deepEqual(ends.sort(), [...native, ...frozen].map(event => event.session_id).sort(), "the sessions that died");
    });

    // The dimensions of each series of a metric, once every event is processed.
    const series = async metric => {
      await issuesOf([]);
      return (await query("SELECT dimensions FROM metric_series WHERE project_id=$1 AND metric=$2", [projectID, metric]))
        .map(row => (typeof row.dimensions === "string" ? JSON.parse(row.dimensions) : row.dimensions));
    };

    // A web server of the application's own, which answers what is under /items/.
    const startTarget = async () => {
      const asked = [];
      const target = createHttpServer((incoming, outgoing) => {
        asked.push(incoming.url);
        const found = incoming.url.startsWith("/items/");
        outgoing.writeHead(found ? 200 : 404, { "content-length": 5, connection: "close" }).end("hello");
      });
      const targetPort = await freePort();
      await new Promise(resolve => target.listen(targetPort, "127.0.0.1", resolve));
      t.after(() => target.close());
      driver.reach(targetPort);
      return { asked, targetPort, address: `http://127.0.0.1:${targetPort}` };
    };

    await t.test("requests are recorded by route and measured by the server", async () => {
      await direct();
      const { asked, targetPort } = await startTarget();
      const before = new Set((await stored()).map(row => row.id));
      const result = await scenario("network", { ARGOS_KEY: currentKey, ARGOS_NETWORK: "true", ARGOS_TARGET: `http://127.0.0.1:${targetPort}` });
      assert.deepEqual([result.pending, result.losses], [0, {}]);
      assert.ok(asked.some(url => url.includes("synthetic-private-token")), "the request carried its secret");
      const added = (await stored()).filter(row => !before.has(row.id));
      assert.ok(added.every(row => !/private-(token|account)/.test(row.text) && !row.text.includes("127.0.0.1")), "no address");
      const requests = added.map(row => row.event).filter(event => event.event_type.startsWith("network."))
        .sort((a, b) => a.timestamp.localeCompare(b.timestamp));
      assert.deepEqual(requests.map(event => [event.event_type, event.payload.method, event.payload.route, event.payload.status_code, event.payload.failure_category]), [
        ["network.request", "GET", "/items/{item}", 200, undefined],
        ["network.request", "GET", "/[redacted]", 404, undefined],
        ["network.failure", "GET", "/items/{item}", undefined, "connection"]
      ]);
      assert.equal(requests[0].payload.response_bytes, 5);
      assert.ok(requests.every(event => event.payload.duration_ms >= 0));
      const outcomes = (await series("network.duration")).map(row => row.route + " " + row.outcome).sort();
      assert.deepEqual(outcomes, ["/[redacted] 4xx", "/items/{item} 2xx", "/items/{item} failure"]);
    });

    await t.test("the start and a period in front are measured", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const measured = { ARGOS_KEY: currentKey, ARGOS_PERFORMANCE: "true" };
      const restore = driver.draw();
      try {
        const running = driver.launch(settings("performance", measured));
        await running.result;
        driver.background();
        await delay(3000);
        await running.kill();
      } finally {
        restore();
      }
      assert.equal((await scenario("deliver", measured)).pending, 0);
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event).filter(event => event.event_type.startsWith("performance."));
      // Later runs of the application measure their own short periods.
      const first = metric => added.filter(event => event.payload.metric === metric).sort((a, b) => a.timestamp.localeCompare(b.timestamp))[0]?.payload;
      for (const [metric, expected] of Object.entries(driver.measures())) {
        const payload = first(metric);
        assert.ok(payload, metric + " in " + added.map(event => event.payload.metric));
        assert.deepEqual([payload.unit, payload.method, payload.coverage], [expected.unit, expected.method, 1], metric);
        assert.ok(payload.value >= expected.least && payload.value <= expected.most, `${metric} is ${payload.value}`);
        assert.ok(payload.period_ms > 0);
      }
      for (const type of new Set(added.map(event => event.event_type))) {
        const names = (await series(type)).map(row => row.metric);
        assert.ok(added.filter(event => event.event_type === type).every(event => names.includes(event.payload.metric)), "the aggregates of " + type);
      }
    });

    await t.test("a trace is recorded span by span, with the request made within it", async () => {
      await direct();
      const { address } = await startTarget();
      const before = new Set((await stored()).map(row => row.id));
      const result = await scenario("trace", { ARGOS_KEY: currentKey, ARGOS_NETWORK: "true", ARGOS_TRACES: "true", ARGOS_TARGET: address });
      assert.deepEqual([result.pending, result.losses], [0, {}]);
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event);
      const spans = added.filter(event => event.event_type === "trace.span").sort((a, b) => a.timestamp.localeCompare(b.timestamp));
      assert.deepEqual(spans.map(event => event.payload.name).sort(), ["checkout", "payment"]);
      const root = spans.find(event => event.payload.name === "checkout");
      const child = spans.find(event => event.payload.name === "payment");
      assert.deepEqual([root.payload.parent_span_id, child.payload.parent_span_id], [undefined, root.span_id]);
      assert.equal(child.trace_id, root.trace_id);
      assert.deepEqual([root.payload.status, child.payload.status], ["ok", "ok"]);
      assert.ok(spans.every(event => event.payload.duration_ms >= 0 && /^[0-9a-f]{32}$/.test(event.trace_id) && /^[0-9a-f]{16}$/.test(event.span_id)));
      const request = added.find(event => event.event_type === "network.request");
      assert.deepEqual([request.trace_id, request.span_id], [root.trace_id, child.span_id]);
      // The server links the spans of the trace.
      await issuesOf([]);
      const rows = await query("SELECT span_id, parent_span_id FROM spans WHERE project_id=$1 AND trace_id=$2", [projectID, root.trace_id]);
      assert.deepEqual(rows.map(row => [row.span_id, row.parent_span_id ?? null]).sort(), [[child.span_id, root.span_id], [root.span_id, null]].sort());
      assert.ok((await series("span.duration")).some(row => row.name === "payment"));
    });

    await t.test("flows are recorded, and one left open is abandoned by the next run", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const journey = { ARGOS_KEY: currentKey, ARGOS_FLOWS: "true", ARGOS_LIFECYCLE: "true" };
      const running = driver.launch(settings("flow", journey));
      await running.result;
      await running.kill();
      assert.equal((await scenario("deliver", journey)).pending, 0);
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event)
        .sort((a, b) => a.timestamp.localeCompare(b.timestamp));
      const flows = new Map();
      for (const event of added.filter(event => event.event_type.startsWith("flow."))) {
        const id = event.payload.instance_id;
        flows.set(id, [...(flows.get(id) ?? []), event]);
      }
      const named = events => events.map(event => event.event_type + (event.payload.abandon_kind ? ":" + event.payload.abandon_kind : ""));
      assert.deepEqual([...flows.values()].map(named).sort(), [
        ["flow.start", "flow.step", "flow.abandon:explicit"], ["flow.start", "flow.step", "flow.step", "flow.complete"], ["flow.start", "flow.step", "flow.abandon:inferred"]
      ].sort());
      assert.ok([...flows.values()].flat().every(event => event.payload.definition === "onboarding" && event.payload.version === "1" && event.session_id));
      // The abandoned flow belongs to the session that died, and goes just before its end, at its time.
      const open = [...flows.values()].find(events => events.at(-1).payload.abandon_kind === "inferred");
      const end = added.find(event => event.event_type === "session.end" && event.session_id === open[0].session_id);
      assert.ok(end, "the session ended");
      assert.deepEqual([open.at(-1).session_id, open.at(-1).payload.step, open.at(-1).timestamp], [open[0].session_id, "profile", end.timestamp]);
      assert.ok(added.indexOf(open.at(-1)) < added.indexOf(end), "the flow is abandoned just before its session ends");
      assert.ok(open.at(-1).timestamp >= open[1].timestamp);
      assert.equal(added.find(event => event.event_type === "custom.event").payload.name, "tapped");
    });

    await t.test("a configuration from the server restricts the SDK, and a newer one lifts it", async () => {
      const file = join(dir, "sdk-config.json");
      const publish = async document => {
        await writeFile(file, JSON.stringify({ [projectID]: document }));
        await direct("-sdk-config", file);
      };
      const { address } = await startTarget();
      const remote = { ARGOS_KEY: currentKey, ARGOS_REMOTE: "true", ARGOS_NETWORK: "true", ARGOS_TRACES: "true", ARGOS_TARGET: address };
      const measured = async () => (await stored()).map(row => row.event).filter(event => /^(network|trace)\./.test(event.event_type)).length;
      await publish({ version: 1, modules: { network: false }, trace_sample_rate: 0 });
      const before = await measured();
      const restricted = await scenario("trace", remote);
      assert.deepEqual([restricted.configurationVersion, restricted.pending], [1, 0]);
      assert.equal(await measured(), before, "nothing it switched off is recorded");
      await publish({ version: 2 });
      const lifted = await scenario("trace", remote);
      assert.deepEqual([lifted.configurationVersion, lifted.pending], [2, 0]);
      // Two spans and the request.
      assert.equal(await measured(), before + 3);
    });

    // What the app gave up, apart from what it chose not to keep.
    const lostOf = result => Object.keys(result.losses).filter(code => code !== "sampled_out");

    await t.test("the counters of the SDK are sent once when the app goes to the background, if asked", async () => {
      await direct();
      const before = new Set((await stored()).map(row => row.id));
      const counted = { ARGOS_KEY: currentKey, ARGOS_LIFECYCLE: "true", ARGOS_SELF_DIAGNOSTICS: "true" };
      const running = driver.launch(settings("session", counted));
      await running.result;
      driver.background();
      await delay(3000);
      await running.kill();
      assert.equal((await scenario("deliver", counted)).pending, 0);
      const added = (await stored()).filter(row => !before.has(row.id)).map(row => row.event).filter(event => event.event_type === "sdk.diagnostic");
      assert.deepEqual(added.map(event => event.payload.name).sort(),
        ["delivery.failures", "events.captured", "events.lost", "init.ms", "queue.pending", "storage.failures"], "one event for each counter");
      for (const event of added) {
        assert.ok(typeof event.payload.value === "number" && event.payload.value >= 0, event.payload.name);
        assert.equal(event.session_id, undefined, "a counter belongs to no session");
      }
      const value = name => added.find(event => event.payload.name === name).payload.value;
      assert.ok(value("init.ms") > 0 && value("init.ms") < 5000, "init.ms is " + value("init.ms"));
      assert.deepEqual([value("storage.failures"), value("events.lost")], [0, 0], "sampling is not a loss");
      assert.ok(value("events.captured") >= 1, "the session of the run was counted");
    });

    await t.test("an app killed in the middle of its writes loses nothing it had committed and starts again", async () => {
      // Nothing is delivered until the survivors are counted.
      await stopGateway();
      const burst = { ARGOS_KEY: currentKey, ARGOS_COUNT: 20000, ARGOS_DELIVER: "false" };
      const before = await received();
      // The database and its journal or write-ahead log: where a write lands depends on the system.
      const size = () => driver.queueFiles().filter(file => file.name.startsWith("queue.sqlite3")).reduce((sum, file) => sum + file.content.length, 0);
      const known = new Set((await stored()).map(row => row.id));
      for (let round = 1; round <= 3; round++) {
        const base = size();
        const running = driver.launch(settings("burst", burst));
        running.result.catch(() => {});
        // Once the queue has grown, so that the kill finds it being written.
        await until(() => size() >= base + 120000, "writes", 120);
        await running.abort();
      }
      const held = driver.launch(settings("hold", { ARGOS_KEY: currentKey, ARGOS_COUNT: 0 }));
      const opened = await held.result;
      await held.kill();
      assert.deepEqual([opened.state, opened.storageFailures, opened.losses.queue_corrupt], ["running", 0, undefined], "the queue opens");
      // What was committed is there, and not every event the app meant to write.
      assert.ok(opened.pending > 1 && opened.pending < 3 * 20000 + 1, "pending " + opened.pending);
      await direct();
      const delivered = await scenario("deliver", { ARGOS_KEY: currentKey });
      assert.deepEqual([delivered.pending, lostOf(delivered), delivered.storageFailures], [0, [], 0]);
      assert.equal(await received(), before + opened.pending, "each surviving event arrives once");
      const added = (await stored()).filter(row => !known.has(row.id)).map(row => row.event);
      assert.equal(added.length, opened.pending, "nothing else arrived");
      // A session that an earlier test left open may end in the first run.
      const kinds = [...new Set(added.map(event => event.event_type + ":" + (event.payload.category ?? "")))].filter(kind => kind !== "session.end:").sort();
      assert.deepEqual(kinds, ["error.handled:", "log.entry:checkout"]);
      assert.ok((await stored()).every(row => !row.text.includes(privateText)), "nothing private reached the server");
    });

    await t.test("a thousand events cost this many bytes on the wire", async () => {
      await proxied();
      const before = await received();
      const result = await scenario("burst", { ARGOS_KEY: currentKey, ARGOS_COUNT: 1000 });
      assert.deepEqual([result.pending, lostOf(result), result.storageFailures], [0, [], 0]);
      assert.equal(await received(), before + 1000);
      const sent = proxy.exchanges.filter(exchange => exchange.status === 200);
      const total = key => sent.reduce((sum, exchange) => sum + exchange[key], 0);
      assert.equal(total("events"), 1000);
      assert.ok(total("bytes") < total("rawBytes") / 2, "compression pays");
      const traffic = { platform: driver.platform, engine, events: 1000, requests: sent.length, wireBytes: total("bytes"), rawBytes: total("rawBytes") };
      t.diagnostic(JSON.stringify(traffic));
      if (process.env.ARGOS_BENCH_OUT && engine === "sqlite3") writeFileSync(process.env.ARGOS_BENCH_OUT, JSON.stringify(traffic, null, 2) + "\n");
    });

    await t.test("the processed errors are read as incidents", async () => {
      await direct();
      const total = await received();
      await until(async () => await count("SELECT COUNT(*) AS n FROM jobs WHERE state='succeeded'") === total, "every job (" + total + " events)", 300);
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
}
