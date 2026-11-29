import Ajv2020 from "ajv/dist/2020.js";
import addFormats from "ajv-formats";
import schema from "../../schemas/v1/acknowledgment.schema.json" with { type: "json" };
import { parseAckBytes } from "./wire-envelope.mjs";

const ajv = new Ajv2020({ ownProperties: true });
addFormats(ajv);
ajv.addSchema(schema);
const validHeader = ajv.getSchema(schema.$id + "#/$defs/header");
const validRow = ajv.getSchema(schema.$id + "#/$defs/result");
const validId = ajv.getSchema(schema.$id + "#/$defs/id");
export const deliveryDefaults = Object.freeze({
  timeoutMs: 15_000, flushMs: 30_000, retentionMs: 7 * 24 * 3600_000
});

function retryAfterMs(header, now) {
  if (typeof header !== "string") return 0;
  const value = header.trim();
  if (/^\d+$/.test(value)) return Number(value) * 1000;
  const date = new Date(value);
  if (!Number.isFinite(date.getTime()) || date.toUTCString() !== value) return 0;
  return Math.max(0, date.getTime() - now);
}

function indexedResults(bytes, envelopeId) {
  const byId = new Map();
  const ack = parseAckBytes(bytes);
  if (!validHeader(ack) || ack.envelope_id !== envelopeId) return byId;
  for (const row of ack.results) {
    if (!validId(row?.event_id)) continue;
    const id = row.event_id;
    // Repeated IDs (even identical rows) cannot authorize a deletion.
    byId.set(id, !byId.has(id) && validRow(row) ? row : null);
  }
  return byId;
}

function decision(status, row, singleton) {
  if (status === 200) {
    if (row?.status === "accepted" || row?.status === "duplicate") return { action: "ack", code: row.status };
    if (row?.status === "rejected_permanent") return { action: "loss", code: row.code };
    return { action: "retry" };
  }
  if (status === 400 || status === 422) return { action: "isolate" };
  if (status === 401 || status === 403) return { action: "suspend_key" };
  if (status === 413) return singleton ? { action: "loss", code: "oversize" } : { action: "split" };
  if (status === 415) return { action: "check_encoding" };
  if (status == null || status === 429 || (status >= 500 && status <= 599)) return { action: "retry" };
  return { action: "hold" };
}

// Pure queue decisions for this trusted request snapshot. A missing HTTP
// status represents transport failure, timeout, or lost response.
export function planDelivery({ envelopeId, entries }, { status, body, retryAfter } = {}, {
  attempt = 0, now = Date.now(), random = Math.random
} = {}) {
  if (!validId(envelopeId) || !Array.isArray(entries) || !entries.length || entries.length > 100 ||
      !Number.isSafeInteger(now) || !Number.isSafeInteger(attempt) || attempt < 0) throw new TypeError("invalid_snapshot");
  const seen = new Set();
  const repeated = new Set();
  for (const entry of entries) {
    if (!validId(entry?.event_id) || !Number.isSafeInteger(entry.queuedAt)) throw new TypeError("invalid_snapshot");
    if (seen.has(entry.event_id)) repeated.add(entry.event_id);
    seen.add(entry.event_id);
  }
  const rows = status === 200 ? indexedResults(body, envelopeId) : new Map();
  const nominal = Math.min(300_000, 2000 * 2 ** Math.min(attempt, 8));
  const sample = random();
  if (!Number.isFinite(sample) || sample < 0 || sample > 1) throw new TypeError("invalid_jitter");
  const delay = Math.max(Math.ceil(nominal * (0.5 + sample / 2)),
    status === 429 || status === 503 ? retryAfterMs(retryAfter, now) : 0);
  const decisions = entries.map(({ event_id, queuedAt }) => {
    const next = repeated.has(event_id) ? { action: "isolate" } : decision(status, rows.get(event_id), entries.length === 1);
    if (next.action === "ack" || next.action === "loss") return { event_id, ...next };
    const expiresAt = queuedAt + deliveryDefaults.retentionMs;
    if (expiresAt <= now) return { event_id, action: "loss", code: "retention_expired" };
    if (next.action === "retry") {
      if (now + delay >= expiresAt) return { event_id, action: "await_expiry", expiresAt };
      return { event_id, action: "retry", retryAt: now + delay, expiresAt };
    }
    return { event_id, ...next, expiresAt };
  });
  const ids = decisions.filter(x => x.action === "split").map(x => x.event_id);
  const middle = Math.ceil(ids.length / 2);
  return { decisions, batches: ids.length ? [ids.slice(0, middle), ids.slice(middle)].filter(part => part.length) : [] };
}

// The adapter supplies one atomic transaction on the original project queue.
// Count a loss only when this transaction actually removed the pending row.
export async function settleTerminalDecisions(plan, withQueueTransaction) {
  await withQueueTransaction(async tx => {
    for (const decision of plan.decisions) {
      if (decision.action !== "ack" && decision.action !== "loss") continue;
      const removed = await tx.removePending(decision.event_id);
      if (removed && decision.action === "loss") await tx.countLoss(decision.code);
    }
  });
}
