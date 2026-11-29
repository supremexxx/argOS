import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm } from "node:fs/promises";
import { join } from "node:path";
import { Worker } from "node:worker_threads";
import test from "node:test";
import { connect, initialize, transaction } from "./store.mjs";
import { ingestForAck } from "../../protocol/contracts/v1/wire-envelope.mjs";
import { planDelivery } from "../../protocol/contracts/v1/acknowledgment.mjs";
import base from "../../protocol/fixtures/v1/valid-error-envelope.json" with { type: "json" };

const event = base.events[0];
const bytes = Buffer.from(JSON.stringify(base));
const snapshot = { envelopeId: base.envelope_id, entries: [{ event_id: event.event_id, queuedAt: 0 }] };

function commit(target, project, item, fault) {
  if (target.engine === "postgres") return transaction(target, project, item, fault);
  return new Promise((resolve, reject) => {
    const worker = new Worker(new URL("./store.mjs", import.meta.url), {
      workerData: { sqliteCommit: true, target, project, event: item, fault }
    });
    worker.once("error", reject);
    worker.once("message", resolve);
  });
}

for (const engine of ["sqlite", "postgres"]) {
  test(engine + " durable native ACK contract", async t => {
    const dir = await mkdtemp("/tmp/argos-ack-");
    const target = { engine, file: join(dir, "events.db") };
    let running = false;
    let pgCtl;
    t.after(async () => {
      if (running) pgCtl("stop", "-m", "fast");
      await rm(dir, { recursive: true, force: true });
    });
    if (engine === "postgres") {
      const bin = execFileSync("pg_config", ["--bindir"], { encoding: "utf8" }).trim();
      const data = join(dir, "cluster");
      const run = (tool, args) => execFileSync(join(bin, tool), args, { timeout: 60000, stdio: "pipe" });
      run("initdb", ["-D", data, "-U", "argos_test", "-A", "trust", "--no-locale", "-E", "UTF8"]);
      pgCtl = (...args) => run("pg_ctl", ["-D", data, "-w", "-l", join(dir, "postgres.log"), ...args]);
      pgCtl("start", "-o", "-h '' -k " + dir + " -p 15432 -c fsync=on -c synchronous_commit=on");
      running = true;
      target.connection = { host: dir, port: 15432, user: "argos_test", database: "postgres", ssl: false };
    }
    await initialize(target);
    const send = (projectId, source = bytes, fault) => ingestForAck(source, {
      projectId, commitEvent: (project, item) => commit(target, project, item, fault)
    });
    async function counts(project) {
      const db = await connect(target);
      try {
        const counts = [];
        for (const table of ["receipts", "events", "jobs"]) {
          const [row] = await db.query("SELECT COUNT(*) AS n FROM " + table + " WHERE project=$1", [project]);
          counts.push(Number(row.n));
        }
        return counts;
      } finally { await db.close(); }
    }

    const failed = await send("rollback", bytes, "before_job");
    assert.equal(failed.body.results[0].status, "retryable");
    assert.deepEqual(await counts("rollback"), [0, 0, 0]);
    assert.equal((await send("rollback")).body.results[0].status, "accepted");

    const saturated = await send("saturation", bytes, "full");
    assert.equal(saturated.body.results[0].status, "retryable");
    assert.deepEqual(await counts("saturation"), [0, 0, 0]);
    assert.equal((await send("saturation")).body.results[0].status, "accepted");

    const lost = await send("offline", bytes, "after_commit");
    assert.equal(lost.body.results[0].status, "retryable");
    const [retry] = planDelivery(snapshot, {}, { now: 100 }).decisions;
    assert.equal(retry.action, "retry");
    assert.equal(retry.event_id, event.event_id);
    if (running) pgCtl("restart", "-m", "fast");
    const replay = await send("offline");
    assert.equal(replay.body.results[0].status, "duplicate");
    assert.equal(planDelivery(snapshot, { status: 200, body: Buffer.from(JSON.stringify(replay.body)) }, { now: retry.retryAt }).decisions[0].action, "ack");
    assert.deepEqual(await counts("offline"), [1, 1, 1]);

    const racing = await Promise.all([send("race"), send("race")]);
    assert.deepEqual(racing.map(x => x.body.results[0].status).sort(), ["accepted", "duplicate"]);
    const changed = Buffer.from(JSON.stringify({ ...base, events: [{ ...event, severity: "fatal" }] }));
    assert.equal((await send("race", changed)).body.results[0].code, "id_conflict");
    assert.equal((await send("race")).body.results[0].status, "duplicate");
    assert.deepEqual(await counts("race"), [1, 1, 1]);
    const db = await connect(target);
    try {
      const [original] = await db.query("SELECT body FROM events WHERE project=$1 AND id=$2", ["race", event.event_id]);
      assert.equal(JSON.parse(original.body).severity, event.severity);
    } finally { await db.close(); }
    assert.equal((await send("separate-project", changed)).body.results[0].status, "accepted");
  });
}
