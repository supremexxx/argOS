import { utf8Length } from "../../../protocol/contracts/v1/formats.mjs";

// Bounded queue of filtered events. Storage is synchronous so that a report can
// be saved while the process is failing, and every change is one whole write.
export const queueDefaults = Object.freeze({ maxBytes: 10 * 1024 * 1024 });

export function memoryStorage() {
  let saved = null;
  return { load: () => saved && structuredClone(saved), save: state => { saved = structuredClone(state); } };
}

export function openQueue(storage, { maxBytes = queueDefaults.maxBytes } = {}) {
  let entries = [];
  let losses = {};
  let storageFailures = 0;
  const lose = (code, count = 1) => { losses[code] = (losses[code] ?? 0) + count; };
  const save = () => {
    try { storage.save({ entries, losses }); }
    catch { storageFailures++; }
  };
  try {
    const saved = storage.load();
    if (saved && Array.isArray(saved.entries) && saved.losses && typeof saved.losses === "object") ({ entries, losses } = saved);
    else if (saved) lose("queue_corrupt");
  } catch { lose("queue_corrupt"); }

  return {
    push(event, now) {
      const bytes = utf8Length(JSON.stringify(event));
      if (bytes > maxBytes) { lose("oversize"); save(); return false; }
      let total = entries.reduce((sum, entry) => sum + entry.bytes, bytes);
      // The oldest reports make room for new ones.
      while (total > maxBytes) { total -= entries.shift().bytes; lose("queue_full"); }
      entries.push({ event, bytes, queuedAt: now, attempt: 0, nextAt: now });
      save();
      return true;
    },
    // Applies several changes and writes once.
    update(change) {
      change({
        remove(id, code) {
          const index = entries.findIndex(entry => entry.event.event_id === id);
          if (index < 0) return;
          entries.splice(index, 1);
          if (code) lose(code);
        },
        defer(id, nextAt, attempt) {
          const entry = entries.find(candidate => candidate.event.event_id === id);
          if (!entry) return;
          entry.nextAt = nextAt;
          if (attempt !== undefined) entry.attempt = attempt;
        }
      });
      save();
    },
    expire(before) {
      const kept = entries.filter(entry => entry.queuedAt > before);
      if (kept.length === entries.length) return;
      lose("retention_expired", entries.length - kept.length);
      entries = kept;
      save();
    },
    purge() {
      entries = [];
      // Storage shared with other instances is emptied as a whole.
      try { storage.clear?.(); } catch { storageFailures++; }
      save();
    },
    due: now => entries.filter(entry => entry.nextAt <= now),
    find: ids => entries.filter(entry => ids.includes(entry.event.event_id)),
    stats: () => ({ pending: entries.length, losses: { ...losses }, storageFailures })
  };
}
