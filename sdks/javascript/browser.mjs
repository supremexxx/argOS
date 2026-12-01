// Browser adapter: a Web Storage queue, fetch delivery and global error capture.
import { deliveryDefaults } from "../../protocol/contracts/v1/acknowledgment.mjs";
import { createClient } from "./src/client.mjs";
import { memoryStorage } from "./src/queue.mjs";

const RESPONSE_BYTES = 64 * 1024;
// Web Storage is usually limited to a few megabytes per origin.
const QUEUE_BYTES = 2 * 1024 * 1024;

// Each report has its own key, and an instance only removes the reports it has
// held, so that tabs sharing an origin do not overwrite each other's queue.
export function webStorage(area, prefix) {
  const reports = prefix + "event:";
  const held = new Set();
  const keys = () => Array.from({ length: area.length }, (_, index) => area.key(index)).filter(key => key.startsWith(reports));
  return {
    load() {
      const entries = [];
      for (const key of keys()) {
        try {
          const entry = JSON.parse(area.getItem(key));
          held.add(entry.event.event_id);
          entries.push(entry);
        } catch { area.removeItem(key); }
      }
      entries.sort((a, b) => a.queuedAt - b.queuedAt);
      return { entries, losses: JSON.parse(area.getItem(prefix + "losses") ?? "{}") };
    },
    save({ entries, losses }) {
      const kept = new Set(entries.map(entry => entry.event.event_id));
      for (const id of held) {
        if (!kept.has(id)) { area.removeItem(reports + id); held.delete(id); }
      }
      for (const entry of entries) {
        area.setItem(reports + entry.event.event_id, JSON.stringify(entry));
        held.add(entry.event.event_id);
      }
      area.setItem(prefix + "losses", JSON.stringify(losses));
    },
    clear() {
      for (const key of keys()) area.removeItem(key);
      held.clear();
    }
  };
}

// Redirects fail and no cookie is sent, so the key stays with its endpoint. The
// ingestion server allows no cross-origin request: use the page's own origin.
export function fetchTransport({ endpoint, key, fetch = globalThis.fetch, timeoutMs = deliveryDefaults.timeoutMs }) {
  const url = new URL("/api/ingest/v1/envelopes", endpoint);
  const local = url.hostname === "localhost" || url.hostname === "127.0.0.1";
  if (url.protocol !== "https:" && !(local && url.protocol === "http:")) throw new TypeError("an https endpoint is required");
  if (typeof key !== "string" || !key.startsWith("argos_ingest_")) throw new TypeError("a collection key is required");
  return async body => {
    const response = await fetch(url.href, {
      method: "POST", body, redirect: "error", credentials: "omit", signal: AbortSignal.timeout(timeoutMs),
      headers: { authorization: "Bearer " + key, "content-type": "application/json" }
    });
    const chunks = [];
    let size = 0;
    // A reader works in engines whose streams are not async iterable.
    const reader = response.body?.getReader();
    for (let part = await reader?.read(); part && !part.done; part = await reader.read()) {
      size += part.value.byteLength;
      if (size > RESPONSE_BYTES) {
        await reader.cancel();
        throw new Error("response too large");
      }
      chunks.push(part.value);
    }
    const bytes = new Uint8Array(size);
    chunks.reduce((offset, chunk) => { bytes.set(chunk, offset); return offset + chunk.byteLength; }, 0);
    return { status: response.status, body: bytes, retryAfter: response.headers.get("retry-after") ?? undefined };
  };
}

// Storage can be absent or refused, for example in private browsing.
function defaultStorage(applicationId) {
  try {
    const area = globalThis.localStorage;
    area.getItem("argos");
    return webStorage(area, `argos:${applicationId}:`);
  } catch { return memoryStorage(); }
}

export function createBrowserClient({ endpoint = globalThis.location?.origin, key, storage, fetch, captureUncaught = false, root = globalThis.location?.origin, maxQueueBytes = QUEUE_BYTES, ...options }) {
  const client = createClient({
    ...options, root, maxQueueBytes,
    storage: storage ?? defaultStorage(options.application?.id),
    send: fetchTransport({ endpoint, key, fetch })
  });
  const onError = event => { if (event.error) client.captureException(event.error, { handled: false }); };
  const onRejection = event => { client.captureException(event.reason, { handled: false }); };
  if (captureUncaught) {
    globalThis.addEventListener("error", onError);
    globalThis.addEventListener("unhandledrejection", onRejection);
  }
  return Object.freeze({
    ...client,
    shutdown() {
      globalThis.removeEventListener?.("error", onError);
      globalThis.removeEventListener?.("unhandledrejection", onRejection);
      return client.shutdown();
    }
  });
}
