// SDK-014: the remote configuration an SDK reads from its server. It can only
// switch modules off and lower limits; it never switches anything on, widens
// what the application configured, or touches the destination, the consent or
// the privacy catalog. Nothing here reads a clock or a store.
import { parseCheckedJson } from "./json.mjs";
import { utf8Length } from "./formats.mjs";

export const configurablePath = "/api/ingest/v1/config";
export const documentBytes = 16 * 1024;
// The modules the server may switch off.
export const modules = Object.freeze(["network", "performance", "traces", "flows", "hangs", "diagnostics"]);

const isInteger = (value, least, most) => Number.isInteger(value) && value >= least && value <= most;

// What a document says, or null when it must be ignored: it is too large, is not
// JSON or is ambiguous, names no supported major version or no version number,
// or is older than the one already kept. A field of the wrong type is ignored on
// its own, and unknown fields are ignored too.
export function readRemoteConfig(text, keptVersion = 0) {
  if (typeof text !== "string" || utf8Length(text) > documentBytes) return null;
  let data;
  try {
    data = parseCheckedJson(text, false).data;
  } catch {
    return null;
  }
  if (!data || typeof data !== "object" || Array.isArray(data)) return null;
  if (typeof data.schema_version !== "string" || !/^1\.(?:0|[1-9][0-9]*)$/.test(data.schema_version)) return null;
  if (!isInteger(data.version, 1, 2 ** 31 - 1) || data.version < keptVersion) return null;
  const config = { version: data.version, off: [] };
  if (data.modules && typeof data.modules === "object" && !Array.isArray(data.modules)) {
    config.off = modules.filter(name => data.modules[name] === false);
  }
  const rate = data.trace_sample_rate;
  if (typeof rate === "number" && Number.isFinite(rate) && rate >= 0 && rate <= 1) config.traceSampleRate = rate;
  if (isInteger(data.network_events_per_minute, 1, 6000)) config.networkEventsPerMinute = data.network_events_per_minute;
  return config;
}

// `local` is what the application configured: which modules are on, and its own
// limits. The result is never wider than it.
export function applyRemoteConfig(local, remote) {
  const off = new Set(remote?.off ?? []);
  return {
    modules: Object.fromEntries(modules.map(name => [name, local.modules[name] === true && !off.has(name)])),
    traceSampleRate: Math.min(local.traceSampleRate, remote?.traceSampleRate ?? 1),
    networkEventsPerMinute: Math.min(local.networkEventsPerMinute, remote?.networkEventsPerMinute ?? 6000)
  };
}
