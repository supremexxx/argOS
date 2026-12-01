// Runs the shipped processes against one database: local administration, the Go
// server's ingestion gateway, the error worker and the management API.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { createHmac, randomUUID } from "node:crypto";
import { once } from "node:events";
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { request } from "node:https";
import { createServer } from "node:net";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { setTimeout as delay } from "node:timers/promises";
import { createInterface } from "node:readline";
import test, { after, before } from "node:test";
import { fileURLToPath } from "node:url";
import { Client } from "pg";
import { createNodeClient } from "../../sdks/javascript/node.mjs";
import envelope from "../../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };

const core = fileURLToPath(new URL("../../core/", import.meta.url));
let bin;
before(async () => {
  bin = await mkdtemp("/tmp/argos-e2e-bin-");
  execFileSync("go", ["build", "-o", bin + "/", "./cmd/argos-token", "./cmd/argos-worker", "./cmd/argos-management", "./cmd/argos-server"], { cwd: core, stdio: "inherit", timeout: 300000 });
});
after(async () => { if (bin) await rm(bin, { recursive: true, force: true }); });

function totp(secret, step) {
  const bits = [...secret].map(c => "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c).toString(2).padStart(5, "0")).join("");
  const key = Buffer.from(bits.match(/.{8}/g).map(byte => parseInt(byte, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(step));
  const sum = createHmac("sha1", key).update(counter).digest();
  return String((sum.readUInt32BE(sum.at(-1) & 15) & 0x7fffffff) % 1e6).padStart(6, "0");
}

async function freePort() {
  const probe = createServer();
  await new Promise(resolve => probe.listen(0, "127.0.0.1", resolve));
  const { port } = probe.address();
  await new Promise(resolve => probe.close(resolve));
  return port;
}

// The certificate is generated for this run, so its issuer is not verified.
function https(port, method, path, secret, body) {
  return new Promise((resolve, reject) => {
    const req = request({ host: "127.0.0.1", port, method, path, rejectUnauthorized: false, headers: { "content-type": "application/json", authorization: "Bearer " + secret } }, res => {
      const chunks = [];
      res.on("data", chunk => chunks.push(chunk));
      res.on("end", () => {
        const text = Buffer.concat(chunks).toString();
        resolve({ status: res.statusCode, body: text ? JSON.parse(text) : null });
      });
    });
    req.on("error", reject);
    req.end(body === undefined ? undefined : JSON.stringify(body));
  });
}

function start(name, args, env) {
  const child = spawn(join(bin, name), args, { env, stdio: ["ignore", "ignore", "pipe"] });
  let errors = "";
  child.stderr.on("data", chunk => { errors += chunk; });
  const exited = once(child, "exit");
  return {
    async until(condition) {
      for (const deadline = Date.now() + 30000; Date.now() < deadline; await delay(100)) {
        assert.equal(child.exitCode, null, `${name} exited: ${errors}`);
        if (await condition()) return;
      }
      assert.fail(`${name} timed out: ${errors}`);
    },
    async stop() {
      child.kill("SIGTERM");
      const [code] = await exited;
      return { code, errors };
    }
  };
}

for (const engine of ["sqlite3", "postgres"]) test(`${engine} pipeline from ingestion to authorized incident`, async t => {
  const dir = await mkdtemp("/tmp/argos-e2e-");
  const running = [];
  let ingestion, pgCtl, client, db;
  t.after(async () => {
    for (const child of running) await child.stop();
    if (ingestion) await ingestion.stop();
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
    const postgres = execFileSync("pg_config", ["--bindir"], { encoding: "utf8" }).trim();
    const run = (tool, args) => execFileSync(join(postgres, tool), args, { timeout: 60000, stdio: "pipe" });
    const data = join(dir, "cluster");
    run("initdb", ["-D", data, "-U", "argos_test", "-A", "trust", "--no-locale", "-E", "UTF8"]);
    pgCtl = (...args) => run("pg_ctl", ["-D", data, "-w", "-l", join(dir, "pg.log"), ...args]);
    pgCtl("start", "-o", `-h '' -k ${dir} -p 15433 -c fsync=on -c synchronous_commit=on`);
    env.ARGOS_DATABASE_URL = `host=${dir} port=15433 user=argos_test dbname=postgres sslmode=disable`;
    connectionString = `postgresql://argos_test@localhost:15433/postgres?host=${encodeURIComponent(dir)}`;
  } else database.push("-sqlite-path", sqlitePath);

  const admin = (operation, ...flags) => JSON.parse(execFileSync(join(bin, "argos-token"), [operation, ...database, ...flags], { env, encoding: "utf8", timeout: 60000 }));
  const instance = admin("init", "-organization-name", "Example", "-project-slug", "mobile", "-environment-name", "production", "-login", "owner@example.test");
  const project = instance.project_id;
  const expires = new Date(Date.now() + 3600e3).toISOString().replace(/\.\d+Z$/, "Z");
  const collectionKey = admin("collection-create", "-project", project, "-environment", instance.environment_id, "-expires", expires).secret;
  const factor = admin("mfa-enroll", "-organization", instance.organization_id, "-user", instance.user_id).totp_secret;
  const token = admin("create", "-project", project, "-user", instance.user_id, "-expires", expires, "-permissions", "events.read,issues.read").secret;

  if (engine === "postgres") { client = new Client({ connectionString }); await client.connect(); }
  else { db = new DatabaseSync(sqlitePath); db.exec("PRAGMA busy_timeout=5000"); }
  const query = async (sql, args = []) => db ? db.prepare(sql.replace(/\$(\d+)/g, "?$1")).all(...args) : (await client.query(sql, args)).rows;
  const count = async sql => Number((await query(sql))[0].n);

  const cert = join(dir, "cert.pem"), tlsKey = join(dir, "key.pem");
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", tlsKey, "-out", cert, "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-days", "1"], { stdio: "ignore" });

  const errorEvent = ([type, name]) => ({ event_type: "error.exception", payload: { type, message: "synthetic private message", handled: false, causes: [], frames: [{ function: name, file: "app.js", line: 1 }] } });
  const crashEvent = ([, name], address) => ({ event_type: "crash.fatal", payload: { category: "fatal", source: "test_lab", confidence: "high", threads: [{ id: "main", frames: [{ function: name, address }] }] } });

  async function restartIngestion(privacyCatalogPath) {
    if (ingestion) await ingestion.stop();
    // Only the gateway runs here; processing stays with the separate worker.
    const child = spawn(join(bin, "argos-server"), [...database, "-tls-cert", cert, "-tls-key", tlsKey, "-management-listen", "", "-ingest-listen", "127.0.0.1:0", "-workers", "0", "-retention-interval", "0",
      ...(privacyCatalogPath ? ["-privacy-catalog", privacyCatalogPath] : [])], { env, stdio: ["ignore", "pipe", "inherit"] });
    const [line] = await once(createInterface({ input: child.stdout }), "line");
    const port = Number(JSON.parse(line).ingestion.split(":").at(-1));
    ingestion = { port, async stop() { ingestion = undefined; if (child.exitCode === null) { child.kill("SIGTERM"); await once(child, "exit"); } } };
  }

  async function ingest(privacyCatalogPath, bodies) {
    await restartIngestion(privacyCatalogPath);
    const events = bodies.map(body => ({ ...envelope.events[0], ...body, event_id: randomUUID() }));
    const reply = await https(ingestion.port, "POST", "/api/ingest/v1/envelopes", collectionKey, { ...envelope, events });
    assert.equal(reply.status, 200);
    assert.deepEqual(reply.body.results.map(result => result.status), events.map(() => "accepted"));
    return events.map(event => event.event_id);
  }

  async function processJobs(expected, eventType = "error.exception") {
    const worker = start("argos-worker", [...database, "-project", project, "-owner", "e2e-worker", "-event-type", eventType], env);
    running.push(worker);
    await worker.until(async () => await count("SELECT COUNT(*) AS n FROM jobs WHERE state='succeeded'") === expected);
    running.pop();
    const { code, errors } = await worker.stop();
    assert.equal(code, 0, errors);
  }

  const issueOf = async id => (await query("SELECT issue_id FROM issue_occurrences WHERE project_id=$1 AND event_id=$2", [project, id]))[0].issue_id;
  const checkout = ["CheckoutError", "submitOrder"], signIn = ["LoginError", "signIn"];

  // Without a catalog every label is redacted, so distinct errors collapse.
  const [first, second] = await ingest(undefined, [checkout, signIn].map(errorEvent));
  await processJobs(2);
  assert.equal(await issueOf(first), await issueOf(second));

  const catalog = join(dir, "privacy.json");
  await writeFile(catalog, JSON.stringify({ [project]: {
    "payload.type": [checkout[0], signIn[0]], "payload.frames[].function": [checkout[1], signIn[1]],
    "payload.category": ["fatal"], "payload.threads[].frames[].function": [checkout[1]]
  } }));
  const [third, fourth, fifth] = await ingest(catalog, [checkout, signIn, checkout].map(errorEvent));
  await processJobs(5);
  const incident = await issueOf(third);
  assert.equal(await issueOf(fifth), incident);
  assert.notEqual(await issueOf(fourth), incident);
  assert.notEqual(await issueOf(first), incident);
  assert.equal(await count("SELECT COUNT(*) AS n FROM issues"), 3);
  assert((await query("SELECT body FROM event_payloads")).every(row => !row.body.includes("synthetic private message")));

  // Crashes group on the listed function; an unlisted one stays on its own.
  const crashes = await ingest(catalog, [crashEvent(checkout, "0x10"), crashEvent(checkout, "0x20"), crashEvent(signIn, "0x10"), crashEvent(signIn, "0x10")]);
  await processJobs(9, "all");
  const [crashed, again, unlisted, otherUnlisted] = [await issueOf(crashes[0]), await issueOf(crashes[1]), await issueOf(crashes[2]), await issueOf(crashes[3])];
  assert.equal(again, crashed);
  assert.equal(new Set([crashed, unlisted, otherUnlisted, incident]).size, 4);
  assert.equal(await count("SELECT COUNT(*) AS n FROM issues"), 6);

  // The SDK reports a real exception through the same pipeline.
  await writeFile(catalog, JSON.stringify({ [project]: { "payload.type": ["SdkError"], "payload.frames[].function": ["reportFromSdk"] } }));
  await restartIngestion(catalog);
  const sdk = createNodeClient({
    endpoint: `https://127.0.0.1:${ingestion.port}`, key: collectionKey, ca: await readFile(cert), queuePath: join(dir, "sdk-queue.json"), consent: true, flushIntervalMs: 0,
    application: { id: "example.test", release: "1.0", build: "1", platform: "node", environment: "test" },
    catalog: { "payload.type": ["SdkError"], "payload.frames[].function": ["reportFromSdk"] }
  });
  function reportFromSdk() { return Object.assign(new Error("synthetic private message"), { name: "SdkError" }); }
  const reported = sdk.captureException(reportFromSdk());
  assert.ok(sdk.captureLog("warning", "synthetic private message"));
  assert.deepEqual((await sdk.shutdown()).pending, 0);
  await processJobs(11, "all");
  assert.equal(await count("SELECT COUNT(*) AS n FROM logs WHERE severity='warning'"), 1);
  const [stored] = await query("SELECT body FROM event_payloads WHERE project_id=$1 AND event_id=$2", [project, reported]);
  assert.equal(JSON.parse(stored.body).payload.frames[0].function, "reportFromSdk");
  assert.equal(await count("SELECT COUNT(*) AS n FROM issues"), 7);
  assert.ok(await issueOf(reported));

  const port = await freePort();
  const management = start("argos-management", [...database, "-listen", `127.0.0.1:${port}`, "-tls-cert", cert, "-tls-key", tlsKey], env);
  running.push(management);
  const path = `/api/v1/projects/${project}/issues/${incident}`;
  await management.until(() => https(port, "GET", path, token).then(() => true, () => false));
  for (const target of [port, ingestion.port]) assert.equal((await https(target, "GET", "/health/ready", "none")).status, 200);
  assert.equal((await https(port, "GET", path, collectionKey)).status, 401);
  assert.equal((await https(port, "GET", path, token)).status, 404);
  assert.equal((await https(port, "POST", "/api/v1/mfa/verify", token, { code: totp(factor, Math.floor(Date.now() / 30000)) })).status, 204);
  const read = await https(port, "GET", path, token);
  assert.equal(read.status, 200);
  assert.deepEqual([read.body.issue_id, read.body.status], [incident, "new"]);
});
