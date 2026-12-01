import { utf8Length } from "./formats.mjs";
import { validateTelemetryEvent } from "./telemetry-envelope.mjs";

// Only these paths may reach a sink. "checked" fields have a constrained type
// in the event schema, which is checked again on the fresh output object.
const checked = "checked";
const label = "label";
const hidden = "hidden";
const frame = { function: label, file: label, module: label, address: "address", raw: hidden, line: checked, column: checked };
const frames = [frame];
const error = { type: label, message: hidden, handled: checked, frames, causes: [{ type: label, message: hidden, frames }] };
const families = {
  error,
  crash: { category: label, source: label, confidence: checked, threads: [{ id: label, frames }], modules: [{ name: label, build_id: label }] },
  session: { state: checked, end_reason: label },
  lifecycle: { transition: checked },
  navigation: { screen: label },
  performance: { metric: label, value: checked, unit: label, method: label, period_ms: checked, coverage: checked },
  network: { method: "method", route: "route", duration_ms: checked, status_code: checked, failure_category: label, request_bytes: checked, response_bytes: checked },
  trace: { name: label, duration_ms: checked, status: checked, parent_span_id: checked },
  log: { category: label, message: hidden },
  flow: { instance_id: checked, definition: label, version: label, step: label, abandon_kind: checked },
  custom: { name: label },
  sdk: { name: label, value: checked }
};
const common = {
  schema_version: checked, event_id: checked, event_type: checked, timestamp: checked,
  sequence: checked, severity: checked, trace_id: checked, span_id: checked, session_id: checked,
  application: { id: label, release: label, build: label, platform: label, environment: label },
  sdk: { name: label, version: label }
};
const methods = new Set(["GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE", "CONNECT"]);
const attributeKeys = ["phase", "source", "reason"];
// A project that lists "hex" under "build_ids" keeps any well formed build
// identifier: a UUID, or 16 to 64 hexadecimal digits.
const buildIdPath = "payload.modules[].build_id";
const buildId = /^(?:[0-9A-Fa-f]{8}(?:-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}|[0-9A-Fa-f]{16,64})$/;
// Device context is off unless the catalog lists a field under "device". Its
// values are open sets, so each one is held to a narrow format instead.
const deviceFields = {
  os_name: value => ["Android", "iOS", "iPadOS", "macOS", "tvOS", "visionOS", "watchOS"].includes(value),
  os_version: value => /^[0-9]{1,4}(\.[0-9]{1,6}){0,3}$/.test(value),
  model: value => /^[A-Za-z0-9][A-Za-z0-9 ,._()+-]{0,63}$/.test(value)
};
const marker = "[redacted]";
const limit = 256 * 1024;

function pathsOf(rule, path) {
  if (rule === label || rule === "route") return [path];
  if (Array.isArray(rule)) return pathsOf(rule[0], path + "[]");
  if (typeof rule !== "object") return [];
  return Object.entries(rule).flatMap(([key, child]) => pathsOf(child, path ? path + "." + key : key));
}

// Every path a catalog can open. Configuration loaders use it to reject typos.
export const catalogPaths = Object.freeze([...new Set([
  ...pathsOf(common, ""),
  ...Object.values(families).flatMap(payload => pathsOf(payload, "payload")),
  ...attributeKeys.map(key => "attributes." + key),
  "breadcrumbs[].name",
  "device",
  "build_ids"
])]);

// Catalogs come from trusted local build metadata or server configuration.
// Match the whole value at its specific path; never learn values from events.
export function createPrivacyPolicy(catalog = {}) {
  const allowed = new Map();
  for (const [path, values] of Object.entries(catalog)) {
    if (!Array.isArray(values) || values.length > 100 ||
        !values.every(v => typeof v === "string" && utf8Length(v) <= 128) ||
        (path === "device" && !values.every(v => Object.hasOwn(deviceFields, v))) ||
        (path === "build_ids" && !values.every(v => v === "hex"))) {
      throw new TypeError("invalid_privacy_catalog");
    }
    allowed.set(path, new Set(values));
  }
  return Object.freeze({ allows: (path, value) => allowed.get(path)?.has(value) === true });
}

const defaults = createPrivacyPolicy();
class InvalidEvent extends Error {}
function invalid() { throw new InvalidEvent(); }

// SDK capture data may contain accessors. Only read own data properties.
function field(object, key) {
  if (!object || typeof object !== "object") invalid();
  const desc = Object.getOwnPropertyDescriptor(object, key);
  if (desc && !Object.hasOwn(desc, "value")) invalid();
  return desc?.value;
}

export function filterForPersistence(event, policy = defaults) {
  let nodes = 0;
  function project(input, rule, path) {
    if (++nodes > limit || input === null) invalid();
    if (Array.isArray(rule)) {
      if (!Array.isArray(input) || input.length > limit / 2) invalid();
      const output = [];
      for (let i = 0; i < input.length; i++) {
        output.push(project(field(input, i), rule[0], path + "[]"));
      }
      return output;
    }
    if (typeof rule === "object") {
      if (typeof input !== "object" || Array.isArray(input)) invalid();
      const output = {};
      for (const [key, child] of Object.entries(rule)) {
        const value = field(input, key);
        if (value !== undefined) output[key] = project(value, child, path ? path + "." + key : key);
      }
      return output;
    }
    if (rule === checked) {
      if (typeof input === "boolean" || Number.isFinite(input)) return input;
      if (typeof input !== "string" || input.length > limit) invalid();
      return input;
    }
    if (typeof input !== "string") invalid();
    if (rule === hidden) return marker;
    if (rule === "method") return methods.has(input) ? input : "OTHER";
    if (rule === "address") return /^0x[0-9a-f]{1,16}$/i.test(input) ? input : marker;
    if (rule === "route") {
      const route = input.split(/[?#]/, 1)[0];
      return /^\/(?!\/)[^?#\\\s]*$/.test(route) && policy.allows(path, route) ? route : "/[redacted]";
    }
    if (policy.allows(path, input)) return input;
    return path === buildIdPath && policy.allows("build_ids", "hex") && buildId.test(input) ? input : marker;
  }

  try {
    const type = field(event, "event_type");
    if (typeof type !== "string" || type.length > 64) return null;
    const family = type.split(".")[0];
    if (!Object.hasOwn(families, family)) return null;
    const clean = project(event, { ...common, payload: families[family] }, "");
    const attrs = field(event, "attributes");
    if (attrs !== undefined) {
      if (!attrs || typeof attrs !== "object" || Array.isArray(attrs)) return null;
      for (const key of attributeKeys) {
        const value = field(attrs, key);
        if (typeof value === "string" && policy.allows("attributes." + key, value)) {
          (clean.attributes ??= {})[key] = value;
        }
      }
    }
    const crumbs = field(event, "breadcrumbs");
    if (crumbs !== undefined) {
      if (!Array.isArray(crumbs) || crumbs.length > 100) return null;
      for (let i = 0; i < crumbs.length; i++) {
        const crumb = field(crumbs, i);
        const name = field(crumb, "name");
        if (typeof name === "string" && policy.allows("breadcrumbs[].name", name)) {
          (clean.breadcrumbs ??= []).push({ name });
        }
      }
    }
    const enabled = Object.keys(deviceFields).filter(key => policy.allows("device", key));
    const device = enabled.length ? field(event, "device") : undefined;
    if (device && typeof device === "object" && !Array.isArray(device)) {
      for (const key of enabled) {
        const value = field(device, key);
        // A value outside its format is left out; it never rejects the event.
        if (typeof value === "string" && deviceFields[key](value)) (clean.device ??= {})[key] = value;
      }
    }
    if (validateTelemetryEvent(clean).length || utf8Length(JSON.stringify(clean)) > limit) return null;
    return clean;
  } catch (error) {
    if (error instanceof InvalidEvent) return null;
    // The cause may quote event content, so it is deliberately dropped.
    // eslint-disable-next-line preserve-caught-error
    throw new Error("privacy_filter_failed");
  }
}

export async function persistFilteredEvent(event, policy, write) {
  const clean = filterForPersistence(event, policy);
  if (!clean) return false;
  try {
    await write(clean);
  } catch {
    throw new Error("persistence_failed");
  }
  return true;
}

// Executable SDK queue boundary. Remote config may disable collection.
export async function enqueueSdkEvent(event, { localConsent, remoteEnabled, policy, enqueue }) {
  if (localConsent !== true || remoteEnabled === false) return "collection_disabled";
  return await persistFilteredEvent(event, policy, enqueue) ? "queued" : "invalid_event";
}
