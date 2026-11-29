// Isolated contract-test storage. One connection per transaction, shared SQL
// and invariants for SQLite and PostgreSQL. This is not a Core migration.
import { createHash } from "node:crypto";
import { DatabaseSync } from "node:sqlite";
import { Client } from "pg";
import { parentPort, workerData } from "node:worker_threads";

export async function connect(target) {
  if (target.engine === "sqlite") {
    const db = new DatabaseSync(target.file);
    db.exec("PRAGMA busy_timeout=5000; PRAGMA synchronous=FULL; PRAGMA foreign_keys=ON");
    return {
      query: (sql, args = []) => {
        const stmt = db.prepare(sql.replace(/\$\d+/g, "?"));
        return stmt.all(...args);
      },
      close: () => db.close()
    };
  }
  const client = new Client(target.connection);
  await client.connect();
  return { query: async (sql, args = []) => (await client.query(sql, args)).rows, close: () => client.end() };
}

export async function initialize(target) {
  const db = await connect(target);
  try {
    if (target.engine === "sqlite") await db.query("PRAGMA journal_mode=WAL");
    await db.query("CREATE TABLE receipts(project TEXT, id TEXT, digest TEXT NOT NULL, PRIMARY KEY(project,id))");
    await db.query("CREATE TABLE events(project TEXT, id TEXT, body TEXT NOT NULL, PRIMARY KEY(project,id), FOREIGN KEY(project,id) REFERENCES receipts(project,id))");
    await db.query("CREATE TABLE jobs(project TEXT, id TEXT, PRIMARY KEY(project,id), FOREIGN KEY(project,id) REFERENCES events(project,id))");
  } finally { await db.close(); }
}

function canonical(value) {
  if (Array.isArray(value)) return "[" + value.map(canonical).join(",") + "]";
  if (value === null || typeof value !== "object") return JSON.stringify(value);
  return "{" + Object.keys(value).sort().map(k => JSON.stringify(k) + ":" + canonical(value[k])).join(",") + "}";
}

export async function transaction(target, project, event, fault) {
  const db = await connect(target);
  const key = [project, event.event_id.toLowerCase()];
  const body = canonical(event);
  const digest = createHash("sha256").update(body).digest("hex");
  try {
    if (fault === "full" && target.engine === "sqlite") {
      const [{ page_count }] = await db.query("PRAGMA page_count");
      await db.query("PRAGMA max_page_count=" + page_count);
    }
    await db.query(target.engine === "sqlite" ? "BEGIN IMMEDIATE" : "BEGIN");
    const inserted = await db.query("INSERT INTO receipts(project,id,digest) VALUES($1,$2,$3) ON CONFLICT(project,id) DO NOTHING RETURNING id", [...key, digest]);
    let outcome;
    if (inserted.length) {
      await db.query("INSERT INTO events(project,id,body) VALUES($1,$2,$3)", [...key, body]);
      if (fault === "before_job") throw new Error("injected_write_failure");
      if (fault === "full") {
        if (target.engine === "sqlite") {
          await db.query("UPDATE events SET body=zeroblob(1048576) WHERE project=$1 AND id=$2", key);
        } else {
          await db.query("DO $$ BEGIN RAISE EXCEPTION 'test storage quota' USING ERRCODE='53100'; END $$");
        }
      }
      await db.query("INSERT INTO jobs(project,id) VALUES($1,$2)", key);
      outcome = "committed";
    } else {
      const [receipt] = await db.query("SELECT digest FROM receipts WHERE project=$1 AND id=$2", key);
      outcome = receipt.digest === digest ? "already_committed" : "content_conflict";
    }
    await db.query("COMMIT");
    if (fault === "after_commit") throw new Error("injected_connection_loss");
    return outcome;
  } catch (error) {
    try { await db.query("ROLLBACK"); } catch { /* connection or transaction already closed */ }
    throw error;
  } finally { await db.close(); }
}

if (parentPort && workerData?.sqliteCommit) {
  const { target, project, event, fault } = workerData;
  parentPort.postMessage(await transaction(target, project, event, fault));
}
