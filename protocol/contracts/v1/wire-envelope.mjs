import { promisify } from "node:util";
import { gunzip } from "node:zlib";
import { inspectBatch } from "./telemetry-envelope.mjs";
import { filterForPersistence, persistFilteredEvent } from "./privacy.mjs";

const inflate = promisify(gunzip);
const ENVELOPE_BYTES = 5 * 1024 * 1024;
const EVENT_BYTES = 256 * 1024;
const GZIP_BYTES = ENVELOPE_BYTES + 64 * 1024;
const DEPTH = 10;
const MAX_EVENTS = 100;
const UUID = /^[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}$/i;

class WireError extends Error {}

function fail(code) {
  throw new WireError(code);
}

// Accept either an existing body or a byte stream from an HTTP adapter. For a
// stream, check the cap before copying, including when no length was declared.
async function readBody(source, limit, sizeError) {
  if (source instanceof Uint8Array) {
    if (source.byteLength > limit) fail(sizeError);
    return source;
  }
  if (typeof source?.[Symbol.asyncIterator] !== "function") fail("invalid_body");
  let storage = Buffer.alloc(0);
  let size = 0;
  for await (const chunk of source) {
    if (!(chunk instanceof Uint8Array)) fail("invalid_body");
    const next = size + chunk.byteLength;
    if (next > limit) fail(sizeError);
    if (next > storage.length) {
      const grown = Buffer.allocUnsafe(Math.min(limit, Math.max(next, 4096, 2 * storage.length)));
      storage.copy(grown, 0, 0, size);
      storage = grown;
    }
    storage.set(chunk, size);
    size = next;
  }
  return storage.subarray(0, size);
}

async function decompress(bytes) {
  try {
    const { buffer, engine } = await inflate(bytes, { maxOutputLength: ENVELOPE_BYTES, info: true });
    if (engine.bytesWritten !== bytes.byteLength) fail("invalid_gzip");
    return buffer;
  } catch (error) {
    if (error.code === "ERR_BUFFER_TOO_LARGE") fail("envelope_too_large");
    if (error.code?.startsWith("Z_")) fail("invalid_gzip");
    throw error;
  }
}

// Inspect the original spelling before JSON.parse discards whitespace,
// escape sequences and repeated keys. JSON.parse remains the syntax authority.
function parseCheckedJson(text, telemetry) {
  let pos = 0;
  const eventErrors = [];
  const ambiguousItems = new Set();
  const whitespace = /[ \t\r\n]*/y;
  const primitive = /true|false|null|-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?/y;

  function skipSpace() {
    whitespace.lastIndex = pos;
    whitespace.exec(text);
    pos = whitespace.lastIndex;
  }

  function consume(expected) {
    if (text[pos] !== expected) return false;
    pos++;
    return true;
  }

  function stringToken() {
    const start = pos;
    if (!consume('"')) fail("invalid_json");
    while (pos < text.length) {
      const ch = text[pos++];
      if (ch === '"') return text.slice(start, pos);
      if (ch === "\\") pos++;
    }
    fail("invalid_json");
  }

  function record(code, item) {
    if (item === undefined) fail(code);
    if (code === "duplicate_key") ambiguousItems.add(item);
    eventErrors[item] ??= code;
  }

  function value(depth, item, eventsArray = false) {
    const ch = text[pos];
    if (ch === "{" || ch === "[") {
      if (depth > DEPTH) fail("nesting_too_deep");
      pos++;
      if (ch === "{") object(depth, item);
      else array(depth, item, eventsArray);
    } else if (ch === '"') {
      stringToken();
    } else {
      primitive.lastIndex = pos;
      const token = primitive.exec(text);
      if (!token) fail("invalid_json");
      pos = primitive.lastIndex;
      if (/^[-0-9]/.test(token[0]) && !Number.isFinite(Number(token[0]))) {
        record("non_finite_number", item);
      }
    }
  }

  function object(depth, item) {
    const keys = new Set();
    skipSpace();
    if (consume("}")) return;
    do {
      skipSpace();
      const key = JSON.parse(stringToken());
      if (keys.has(key)) record("duplicate_key", item);
      keys.add(key);
      skipSpace();
      if (!consume(":")) fail("invalid_json");
      skipSpace();
      value(depth + 1, item, telemetry && depth === 1 && item === undefined && key === "events");
      skipSpace();
      if (consume("}")) return;
    } while (consume(","));
    fail("invalid_json");
  }

  function array(depth, item, eventsArray) {
    skipSpace();
    if (consume("]")) return;
    let index = 0;
    do {
      skipSpace();
      const start = pos;
      if (eventsArray) {
        if (index >= MAX_EVENTS) fail("too_many_events");
        value(1, index);
        if (Buffer.byteLength(text.slice(start, pos), "utf8") > EVENT_BYTES) {
          record("event_too_large", index);
        }
      } else {
        value(depth + 1, item);
      }
      index++;
      skipSpace();
      if (consume("]")) return;
    } while (consume(","));
    fail("invalid_json");
  }

  skipSpace();
  value(1);
  skipSpace();
  if (pos !== text.length) fail("invalid_json");
  return { data: JSON.parse(text), eventErrors, ambiguousItems };
}

// ACKs use a small bounded identity-encoded body; ambiguous JSON is never an ACK.
export function parseAckBytes(bytes) {
  if (!(bytes instanceof Uint8Array) || bytes.byteLength > 64 * 1024) return null;
  try {
    const text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    return parseCheckedJson(text, false).data;
  } catch {
    return null;
  }
}

function inspectJson(text) {
  const { data, eventErrors, ambiguousItems } = parseCheckedJson(text, true);
  const ids = Array.isArray(data?.events) ? data.events.map((item, i) => {
    const id = item?.event_id;
    return !ambiguousItems.has(i) && typeof id === "string" && id.length === 36 && UUID.test(id) ? id : null;
  }) : [];
  // A wire-invalid event cannot advance to payload validation.
  if (Array.isArray(data?.events)) {
    eventErrors.forEach((_, index) => { data.events[index] = null; });
  }
  const result = inspectBatch(data);
  if (!result.envelopeErrors.length) {
    eventErrors.forEach((code, index) => { result.eventErrors[index] = [code]; });
  }
  return { result, events: data?.events, envelopeId: data?.envelope_id, ids };
}

async function decodeBatch(source, encoding) {
  try {
    if (encoding !== "identity" && encoding !== "gzip") fail("unsupported_encoding");
    const bytes = encoding === "gzip"
      ? await decompress(await readBody(source, GZIP_BYTES, "compressed_body_too_large"))
      : await readBody(source, ENVELOPE_BYTES, "envelope_too_large");
    let text;
    try {
      text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(bytes);
    } catch {
      fail("invalid_utf8");
    }
    try {
      return inspectJson(text);
    } catch (error) {
      if (error instanceof SyntaxError) fail("invalid_json");
      throw error;
    }
  } catch (error) {
    if (!(error instanceof WireError)) throw error;
    return { result: { envelopeErrors: [error.message], eventErrors: [] } };
  }
}

export async function inspectWireBatch(source, encoding = "identity") {
  return (await decodeBatch(source, encoding)).result;
}

// projectId belongs to the authenticated request context. commitEvent must
// resolve only after a durable transaction or a durable duplicate lookup.
export async function ingestForAck(source, { projectId, commitEvent, encoding = "identity", policy }) {
  if (typeof projectId !== "string" || !projectId) return { status: 401 };
  const { result, events, envelopeId, ids } = await decodeBatch(source, encoding);
  const [problem] = result.envelopeErrors;
  if (problem) {
    if (problem === "unsupported_encoding") return { status: 415 };
    if (["envelope_too_large", "compressed_body_too_large", "too_many_events"].includes(problem)) return { status: 413 };
    return { status: 400 };
  }
  if (events.length === 1 && result.eventErrors[0].includes("event_too_large")) return { status: 413 };
  const results = [];
  const seen = new Set();
  const ambiguous = new Set();
  for (const id of ids) {
    if (seen.has(id)) ambiguous.add(id);
    seen.add(id);
  }
  for (const [index, event] of events.entries()) {
    const event_id = ids[index];
    if (!event_id || ambiguous.has(event_id)) continue;
    const clean = result.eventErrors[index].length ? null : filterForPersistence(event, policy);
    if (!clean) {
      const code = result.eventErrors[index].includes("event_too_large") ? "oversize" : "invalid_event";
      results.push({ event_id, status: "rejected_permanent", code });
      continue;
    }
    let outcome;
    try {
      outcome = await commitEvent(projectId, clean);
    } catch {
      // Includes unknown commit outcome. A retry must retain the original ID.
    }
    if (outcome === "committed" || outcome === "already_committed") {
      results.push({ event_id, status: outcome === "committed" ? "accepted" : "duplicate", durable: true });
    } else if (outcome === "content_conflict") {
      results.push({ event_id, status: "rejected_permanent", code: "id_conflict" });
    } else {
      results.push({ event_id, status: "retryable" });
    }
  }
  return { status: 200, body: { envelope_id: envelopeId, results } };
}

// Only the server-selected policy and the sanitized event reach the write
// boundary. Public diagnostics use fixed codes, never validator input paths.
export async function persistServerBatch(source, { encoding = "identity", policy, persist }) {
  let decoded;
  try {
    decoded = await decodeBatch(source, encoding);
  } catch {
    throw new Error("body_read_failed");
  }
  const { result, events } = decoded;
  if (result.envelopeErrors.length) return { envelopeErrors: ["invalid_envelope"], eventErrors: [] };
  const eventErrors = [];
  for (const [index, errors] of result.eventErrors.entries()) {
    const written = !errors.length && await persistFilteredEvent(events[index], policy, persist);
    eventErrors.push(written ? [] : ["invalid_event"]);
  }
  return { envelopeErrors: [], eventErrors };
}
