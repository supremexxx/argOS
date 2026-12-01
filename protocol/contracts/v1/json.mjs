// Strict, bounded JSON reading without any platform dependency.
import { utf8Length } from "./formats.mjs";

const EVENT_BYTES = 256 * 1024;
const DEPTH = 10;
const MAX_EVENTS = 100;

export class WireError extends Error {}

export function fail(code) {
  throw new WireError(code);
}

// Inspect the original spelling before JSON.parse discards whitespace,
// escape sequences and repeated keys. JSON.parse remains the syntax authority.
export function parseCheckedJson(text, telemetry) {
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
      // Decoders disagree on unpaired surrogates, which could merge two keys.
      if (/\p{Surrogate}/u.test(key)) record("invalid_key", item);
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
        if (utf8Length(text.slice(start, pos)) > EVENT_BYTES) {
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
