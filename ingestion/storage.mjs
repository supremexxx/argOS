import { createHash } from "node:crypto";
import { DatabaseSync } from "node:sqlite";
import { statSync, readFileSync } from "node:fs";
import { Pool } from "pg";

// The credentials are deliberately different from management tokens.
function keyDigest(secret) {
  if (typeof secret !== "string" || !/^argos_ingest_[A-Za-z0-9_-]{43}$/.test(secret)) return null;
  const encoded = secret.slice(13), bytes = Buffer.from(encoded, "base64url");
  if (bytes.length !== 32 || bytes.toString("base64url") !== encoded) return null;
  return createHash("sha256").update(bytes).digest();
}
function micros() { return Date.now() * 1000; }

export async function openStorage({ engine, sqlitePath, connectionString }) {
  let db, pool;
  if (engine === "sqlite3") {
    if (!sqlitePath || !statSync(sqlitePath).isFile()) throw new Error("database unavailable");
    db = new DatabaseSync(sqlitePath);
    db.exec("PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA synchronous=FULL");
  } else if (engine === "postgres" && connectionString) {
    pool = new Pool({ connectionString, max: 10, connectionTimeoutMillis: 5000 });
    // A dropped idle connection must not end the process; the next query reconnects.
    pool.on("error", () => {});
  } else throw new Error("database configuration invalid");
  const sqliteQuery = (sql, args = []) => db.prepare(sql.replace(/\$(\d+)/g, "?$1")).all(...args);
  const query = async (client, sql, args = []) => db ? sqliteQuery(sql, args) : (await client.query(sql, args)).rows;
  const names = ["001_foundation", "002_job_attempts", "003_log_retention", "004_log_trace", "005_span_sources", "006_log_span", "007_error_similarity", "008_token_permissions", "009_job_priority", "010_job_diagnostic", "011_mfa", "012_job_permissions", "013_management_sessions", "014_passwords", "015_collection_scope", "016_management_permissions"];
  try {
    const rows = await query(pool, "SELECT version,checksum FROM schema_migrations ORDER BY version");
    if (rows.length !== names.length) throw new Error("database migration mismatch");
    for (const [index, row] of rows.entries()) {
      const path = new URL(`../core/migrations/${db ? "sqlite" : "postgres"}/${names[index]}.sql`, import.meta.url);
      if (Number(row.version) !== index + 1 || row.checksum !== createHash("sha256").update(readFileSync(path)).digest("hex")) throw new Error("database migration mismatch");
    }
  } catch (error) { if (db) db.close(); else await pool.end(); throw error; }

  async function resolve(secret) {
    const digest = keyDigest(secret); if (!digest) return null;
    const rows = await query(pool, `SELECT c.org_id,c.credential_id,c.project_id,s.environment_id FROM credentials c JOIN collection_key_scopes s ON s.org_id=c.org_id AND s.credential_id=c.credential_id AND s.project_id=c.project_id WHERE c.fingerprint=$1 AND c.kind='ingestion' AND c.user_id IS NULL AND c.revoked_at IS NULL AND c.expires_at>$2`, [digest,micros()]);
    return rows.length === 1 ? rows[0] : null;
  }
  function serialize(value) {
    if (Array.isArray(value)) return "[" + value.map(serialize).join(",") + "]";
    if (value === null || typeof value !== "object") return JSON.stringify(value);
    return "{" + Object.keys(value).sort().map(k => JSON.stringify(k) + ":" + serialize(value[k])).join(",") + "}";
  }
  // Synchronous SQLite transaction avoids interleaving transactions on a connection.
  function sqliteCommit(scope, event) {
    db.exec("BEGIN IMMEDIATE");
    try {
      const result = commitSql((sql,args) => sqliteQuery(sql,args), scope, event);
      db.exec("COMMIT"); return result;
    } catch (error) { try { db.exec("ROLLBACK"); } catch {} throw error; }
  }
  function values(scope,event) {
    const body = serialize(event), id = event.event_id.toLowerCase(), now = micros(), milliseconds = Date.parse(event.timestamp);
    if (!Number.isSafeInteger(milliseconds)) throw new Error("invalid timestamp");
    const fractional = /\.(\d+)/.exec(event.timestamp)?.[1] ?? "";
    const occurred = BigInt(milliseconds) * 1000n + BigInt((fractional.slice(3,6) + "000").slice(0,3));
    return {body,id,now,occurred,digest:createHash("sha256").update(body).digest()};
  }
  function commitSql(run, scope, event) {
    const v=values(scope,event);
    const locked=run(`UPDATE credentials SET revoked_at=revoked_at WHERE org_id=$1 AND credential_id=$2 AND project_id=$3 AND kind='ingestion' AND revoked_at IS NULL AND expires_at>$4 AND EXISTS (SELECT 1 FROM collection_key_scopes sc WHERE sc.org_id=credentials.org_id AND sc.credential_id=credentials.credential_id AND sc.project_id=credentials.project_id AND sc.environment_id=$5) RETURNING credential_id`,[scope.org_id,scope.credential_id,scope.project_id,v.now,scope.environment_id]);
    if (locked.length!==1) throw new Error("credential inactive");
    const inserted=run(`INSERT INTO event_dedup(project_id,event_id,digest,received_at,expires_at,environment_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(project_id,event_id) DO NOTHING RETURNING event_id`,[scope.project_id,v.id,v.digest,v.now,v.now+8*86400*1e6,scope.environment_id]);
    if (!inserted.length) {
      const old=run(`SELECT digest,environment_id FROM event_dedup WHERE project_id=$1 AND event_id=$2`,[scope.project_id,v.id])[0];
      return old && Buffer.from(old.digest).equals(v.digest) && old.environment_id===scope.environment_id ? "already_committed" : "content_conflict";
    }
    run(`INSERT INTO events(project_id,event_id,wire_id,event_type,schema_version,sdk_name,occurred_at,received_at,environment_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,[scope.project_id,v.id,event.event_id,event.event_type,event.schema_version,event.sdk.name,v.occurred,v.now,scope.environment_id]);
    run(`INSERT INTO event_payloads(project_id,event_id,body) VALUES($1,$2,$3)`,[scope.project_id,v.id,v.body]);
    run(`INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'process_event',$3,'pending',0,$4)`,[scope.project_id,v.id,v.id,v.now]);
    return "committed";
  }
  async function pgCommit(scope,event) {
    const v=values(scope,event), client=await pool.connect();
    try {
      await client.query("BEGIN");
      const lock=await query(client,`UPDATE credentials SET revoked_at=revoked_at WHERE org_id=$1 AND credential_id=$2 AND project_id=$3 AND kind='ingestion' AND revoked_at IS NULL AND expires_at>$4 AND EXISTS (SELECT 1 FROM collection_key_scopes sc WHERE sc.org_id=credentials.org_id AND sc.credential_id=credentials.credential_id AND sc.project_id=credentials.project_id AND sc.environment_id=$5) RETURNING credential_id`,[scope.org_id,scope.credential_id,scope.project_id,v.now,scope.environment_id]);
      if (!lock.length) throw new Error("credential inactive");
      const fresh=await query(client,`SELECT 1 FROM credentials WHERE org_id=$1 AND credential_id=$2 AND revoked_at IS NULL AND expires_at>$3`,[scope.org_id,scope.credential_id,micros()]);
      if (!fresh.length) throw new Error("credential expired");
      const inserted=await query(client,`INSERT INTO event_dedup(project_id,event_id,digest,received_at,expires_at,environment_id) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(project_id,event_id) DO NOTHING RETURNING event_id`,[scope.project_id,v.id,v.digest,v.now,v.now+8*86400*1e6,scope.environment_id]);
      let outcome="committed";
      if (!inserted.length) {
        const [old]=await query(client,`SELECT digest,environment_id FROM event_dedup WHERE project_id=$1 AND event_id=$2`,[scope.project_id,v.id]);
        outcome=old && Buffer.from(old.digest).equals(v.digest) && old.environment_id===scope.environment_id ? "already_committed" : "content_conflict";
      } else {
        await query(client,`INSERT INTO events(project_id,event_id,wire_id,event_type,schema_version,sdk_name,occurred_at,received_at,environment_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,[scope.project_id,v.id,event.event_id,event.event_type,event.schema_version,event.sdk.name,v.occurred,v.now,scope.environment_id]);
        await query(client,`INSERT INTO event_payloads(project_id,event_id,body) VALUES($1,$2,$3)`,[scope.project_id,v.id,v.body]);
        await query(client,`INSERT INTO jobs(project_id,job_id,job_type,idempotency_key,state,fencing_token,next_attempt_at) VALUES($1,$2,'process_event',$3,'pending',0,$4)`,[scope.project_id,v.id,v.id,v.now]);
      }
      await client.query("COMMIT"); return outcome;
    } catch (error) { try { await client.query("ROLLBACK"); } catch {} throw error; } finally { client.release(); }
  }
  // The database answers and holds the expected schema version.
  async function ready() {
    const [row] = await query(pool, "SELECT MAX(version) AS version FROM schema_migrations");
    return Number(row?.version) === names.length;
  }
  return { resolve, ready, commit: (scope,event) => db ? sqliteCommit(scope,event) : pgCommit(scope,event), close: () => db ? db.close() : pool.end() };
}
