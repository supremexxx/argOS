# argOS JavaScript SDK (draft)

Pre-release code for Node 24. It runs from this repository only: it imports the reference privacy and acknowledgment contracts from `protocol/`, and no package is published. **Browsers are not supported yet.**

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

## Behavior

- **Consent** is off unless `consent: true` is given. `setConsent(false)` stops capture and deletes queued reports.
- **Privacy**: reports are filtered before they reach the queue. Messages are always redacted. Error types and frame names survive only when listed in `catalog`; the application and SDK identity are listed automatically. The server filters again with its own [catalog](../../protocol/contracts/v1/PRIVACY.md#native-ingestion-configuration), so a value must be listed on both sides.
- **Stacks**: files under `root` (default: the working directory) are sent as relative paths.
- **Queue**: at most 10 MiB and seven days, in a file readable by its owner. The oldest reports are dropped first and losses are counted in `status()`. Use one file per process.
- **Delivery**: batches over HTTPS without following redirects, every 30 seconds or on `flush()`. Events leave the queue only on a per-event acknowledgment or a permanent rejection. Temporary failures back off and honor `Retry-After`. A refused key suspends delivery until a new client is created.
- **Fatal errors**: with `captureUncaught`, the report is saved while Node keeps its normal behavior, and a later run delivers it.
- Capture never throws into the application.

## Not implemented

Breadcrumbs, logs, sessions, traces, metrics, flows, network capture, sampling, remote configuration, compression, overhead measurements and browser or React Native adapters. Each capture writes the queue file synchronously.

## Tests

From the repository root: `npm run test:sdk`. `npm run test:e2e` also sends a report through the ingestion server and the worker.
