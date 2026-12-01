# argOS JavaScript SDK (draft)

Pre-release code for Node 24 and browsers. It runs from this repository only: it uses the reference privacy and acknowledgment contracts from `protocol/`, and no package is published.

## Node

```js
import { createNodeClient } from "./sdks/javascript/node.mjs";

const argos = createNodeClient({
  endpoint: "https://127.0.0.1:8444",
  key: process.env.ARGOS_COLLECTION_KEY,
  queuePath: "/var/lib/example/argos-queue.json",
  application: { id: "example.test", release: "1.0", build: "1", platform: "node", environment: "production" },
  catalog: { "payload.type": ["CheckoutError"], "payload.frames[].function": ["submitOrder"] },
  consent: true,
  captureUncaught: true
});

try { submitOrder(); }
catch (error) { argos.captureException(error); }

await argos.shutdown();
```

A self-signed certificate is accepted only when passed as `ca`.

## Browser

Run `npm run build:sdk`, then serve `sdks/javascript/dist/argos.browser.mjs` with your application:

```js
import { createBrowserClient } from "./argos.browser.mjs";

const argos = createBrowserClient({
  key: collectionKey,
  application: { id: "example.test", release: "1.0", build: "1", platform: "web", environment: "production" },
  catalog: { "payload.type": ["CheckoutError"], "payload.frames[].function": ["submitOrder"] },
  consent: true,
  captureUncaught: true
});
```

- **Origin.** `endpoint` defaults to the page's own origin. For a server on another origin, pass `endpoint` and list the page's origin in the server's `ARGOS_INGEST_ORIGINS`; other cross-origin pages are refused.
- The queue uses `localStorage`, one key per report, limited to 2 MiB. Tabs do not overwrite each other, and a later page adopts what is still queued; the same report can then be sent twice and the server reports a duplicate. Loss counts are approximate across tabs. Without usable storage the queue lives in memory.
- `captureUncaught` listens for `error` and `unhandledrejection`. Reports are sent by a later flush; nothing is sent while the page closes.
- The collection key is visible to anyone using the page. It can only send events.
- The bundle contains the schema validators as source and evaluates no code, so it works under `script-src 'self'`. It is about 190 KB minified, 30 KB gzipped.
- Checked in Chromium and in an isolated JavaScript realm. Firefox, Safari and React Native are not verified.

## Behavior

- **Consent** is off unless `consent: true` is given. `setConsent(false)` stops capture and deletes queued reports.
- **Privacy**: reports are filtered before they reach the queue. Messages are always redacted. Error types and frame names survive only when listed in `catalog`; the application and SDK identity are listed automatically. The server filters again with its own [catalog](../../protocol/contracts/v1/PRIVACY.md#native-ingestion-configuration), so a value must be listed on both sides.
- **Logs**: `captureLog(severity, message, { category })` with `debug`, `info`, `warning`, `error` or `fatal`. The message is always redacted, so only the severity, a listed category (the default `app` is listed) and breadcrumbs carry meaning.
- **Breadcrumbs**: `addBreadcrumb(name)` keeps the last 100 names listed under `breadcrumbs[].name`, in memory, and attaches them to later reports. Unlisted names are not kept.
- **Stacks**: files under `root` (default: the working directory) are sent as relative paths.
- **Queue**: at most seven days and, in Node, 10 MiB in a file readable by its owner. The oldest reports are dropped first and losses are counted in `status()`. Use one file per process.
- **Delivery**: batches over HTTPS without following redirects, every 30 seconds or on `flush()`. Events leave the queue only on a per-event acknowledgment or a permanent rejection. Temporary failures back off and honor `Retry-After`. A refused key suspends delivery until a new client is created.
- **Fatal errors**: with `captureUncaught`, the report is saved while Node keeps its normal behavior, and a later run delivers it.
- Capture never throws into the application.

## Not implemented

Sessions, traces, metrics, flows, network capture, sampling, remote configuration, compression, overhead measurements, packaging and a React Native adapter. Each capture writes the queue synchronously.

Against the [public SDK contract](../../protocol/contracts/v1/SDK.md): a client starts when created and has no explicit start, state or `isEnabled`, and a flush continues with other queued events after a temporary failure. It has no sessions, lifecycle events, screens, attributes or device context.

## Tests

From the repository root: `npm run test:sdk` (Node and browser bundle). `npm run test:e2e` also sends a report through the ingestion server and the worker.
