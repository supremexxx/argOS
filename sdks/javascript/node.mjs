// Node adapter: a private queue file, HTTPS delivery and fatal error capture.
import { closeSync, fsyncSync, mkdirSync, openSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { request } from "node:https";
import { dirname } from "node:path";
import { deliveryDefaults } from "../../protocol/contracts/v1/acknowledgment.mjs";
import { createClient } from "./src/client.mjs";

const RESPONSE_BYTES = 64 * 1024;

// Use one file per running process.
export function fileStorage(path) {
  return {
    load() {
      let text;
      try { text = readFileSync(path, "utf8"); }
      catch (error) { if (error.code === "ENOENT") return null; throw error; }
      return JSON.parse(text);
    },
    save(state) {
      mkdirSync(dirname(path), { recursive: true, mode: 0o700 });
      const staging = path + ".tmp";
      const file = openSync(staging, "w", 0o600);
      try {
        writeFileSync(file, JSON.stringify(state));
        fsyncSync(file);
      } finally { closeSync(file); }
      renameSync(staging, path);
    }
  };
}

// Redirects are never followed, so the collection key stays with its endpoint.
export function httpsTransport({ endpoint, key, ca, timeoutMs = deliveryDefaults.timeoutMs }) {
  const url = new URL("/api/ingest/v1/envelopes", endpoint);
  if (url.protocol !== "https:") throw new TypeError("an https endpoint is required");
  if (typeof key !== "string" || !key.startsWith("argos_ingest_")) throw new TypeError("a collection key is required");
  return body => new Promise((resolve, reject) => {
    const req = request(url, {
      method: "POST", ca, signal: AbortSignal.timeout(timeoutMs),
      headers: { authorization: "Bearer " + key, "content-type": "application/json", "content-length": body.byteLength }
    }, response => {
      const chunks = [];
      let size = 0;
      response.on("error", reject);
      response.on("data", chunk => {
        size += chunk.byteLength;
        if (size > RESPONSE_BYTES) req.destroy(new Error("response too large"));
        else chunks.push(chunk);
      });
      response.on("end", () => resolve({ status: response.statusCode, body: Buffer.concat(chunks), retryAfter: response.headers["retry-after"] }));
    });
    req.on("error", reject);
    req.end(body);
  });
}

export function createNodeClient({ endpoint, key, ca, queuePath, captureUncaught = false, root = process.cwd(), ...options }) {
  if (typeof queuePath !== "string" || !queuePath) throw new TypeError("queuePath is required");
  const client = createClient({ ...options, root, storage: fileStorage(queuePath), send: httpsTransport({ endpoint, key, ca }) });
  // The monitor observes a fatal error without changing how the process ends.
  // The report is saved now and delivered by a later run.
  const monitor = error => { client.captureException(error, { handled: false }); };
  if (captureUncaught) process.on("uncaughtExceptionMonitor", monitor);
  return Object.freeze({
    ...client,
    shutdown() {
      process.off("uncaughtExceptionMonitor", monitor);
      return client.shutdown();
    }
  });
}
