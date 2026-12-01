// Runtime: consent, capture, pre-persistence filtering and delivery. Platform
// adapters supply storage and transport. Capture never throws into the host.
import { randomUUID } from "node:crypto";
import { deliveryDefaults, planDelivery } from "../../../protocol/contracts/v1/acknowledgment.mjs";
import { createPrivacyPolicy, filterForPersistence } from "../../../protocol/contracts/v1/privacy.mjs";
import { errorEvent, SDK } from "./events.mjs";
import { memoryStorage, openQueue } from "./queue.mjs";

const BATCH_EVENTS = 100;
const BATCH_BYTES = 4.5 * 1024 * 1024;
const REQUESTS_PER_FLUSH = 20;

export function createClient({
  send, application, catalog = {}, consent = false, storage = memoryStorage(), root,
  flushIntervalMs = deliveryDefaults.flushMs, maxQueueBytes, now = Date.now, random = Math.random
}) {
  if (typeof send !== "function") throw new TypeError("send is required");
  for (const field of ["id", "release", "build", "platform", "environment"]) {
    if (typeof application?.[field] !== "string" || !application[field]) throw new TypeError(`application.${field} is required`);
  }
  // The application and SDK identity are constants of this build.
  const vocabulary = { ...catalog };
  for (const [path, value] of [...Object.entries(application).map(([key, value]) => ["application." + key, value]), ["sdk.name", SDK.name], ["sdk.version", SDK.version]]) {
    vocabulary[path] = [...new Set([...(vocabulary[path] ?? []), value])];
  }
  const policy = createPrivacyPolicy(vocabulary);
  const queue = openQueue(storage, { maxBytes: maxQueueBytes });
  let allowed = consent === true;
  let suspended = false;
  let stopped = false;
  let flushing;

  function captureException(error, { handled = true } = {}) {
    if (!allowed || stopped) return null;
    try {
      const time = now();
      const clean = filterForPersistence(errorEvent(error, { handled, application, root, id: randomUUID(), time }), policy);
      return clean && queue.push(clean, time) ? clean.event_id : null;
    } catch { return null; }
  }

  async function deliver() {
    queue.expire(now() - deliveryDefaults.retentionMs);
    const batches = [];
    for (let requests = 0; requests < REQUESTS_PER_FLUSH && allowed && !suspended; requests++) {
      let entries = batches.length ? queue.find(batches.shift()) : queue.due(now());
      let bytes = 0;
      entries = entries.slice(0, BATCH_EVENTS).filter(entry => (bytes += entry.bytes) <= BATCH_BYTES);
      if (!entries.length) { if (batches.length) continue; break; }
      const envelope = { schema_version: "1.0", envelope_id: randomUUID(), events: entries.map(entry => entry.event) };
      const attempt = Math.max(...entries.map(entry => entry.attempt));
      let response;
      try { response = await send(Buffer.from(JSON.stringify(envelope))); }
      catch { response = undefined; }
      // Consent may have been withdrawn while the request was in flight.
      if (!allowed) break;
      const snapshot = { envelopeId: envelope.envelope_id, entries: entries.map(entry => ({ event_id: entry.event.event_id, queuedAt: entry.queuedAt })) };
      const plan = planDelivery(snapshot, response, { attempt, now: now(), random });
      batches.push(...plan.batches);
      queue.update(change => {
        for (const decision of plan.decisions) {
          const { action, event_id: id } = decision;
          if (action === "ack") change.remove(id);
          else if (action === "loss") change.remove(id, decision.code);
          else if (action === "retry") change.defer(id, decision.retryAt, attempt + 1);
          else if (action === "suspend_key") suspended = true;
          else if (action !== "split" && !(action === "isolate" && entries.length > 1)) change.defer(id, decision.expiresAt);
        }
      });
      // A rejected envelope is narrowed until the offending event is alone.
      const isolated = plan.decisions.filter(decision => decision.action === "isolate").map(decision => decision.event_id);
      if (entries.length > 1 && isolated.length) {
        const middle = Math.ceil(isolated.length / 2);
        batches.push(...[isolated.slice(0, middle), isolated.slice(middle)].filter(part => part.length));
      }
    }
  }

  function status() { return { consent: allowed, suspended, ...queue.stats() }; }

  // Concurrent calls share the delivery in progress.
  function flush() {
    flushing ??= deliver().catch(() => {}).finally(() => { flushing = undefined; });
    return flushing.then(status);
  }

  const timer = flushIntervalMs > 0 ? setInterval(() => { void flush(); }, flushIntervalMs) : undefined;
  timer?.unref?.();

  return Object.freeze({
    captureException, flush, status,
    // Withdrawing consent stops collection and discards what is still local.
    setConsent(value) {
      allowed = value === true;
      if (!allowed) queue.purge();
    },
    async shutdown() {
      if (timer) clearInterval(timer);
      const last = await flush();
      stopped = true;
      return last;
    }
  });
}
