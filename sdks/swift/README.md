# argOS Swift SDK (draft)

Pre-release code for iOS 15 and later. It runs from this repository only; no package is published. It follows the [public SDK contract](../../protocol/contracts/v1/SDK.md) in part.

```swift
import Argos

let argos = try ArgosClient(configuration: ArgosConfiguration(
    application: ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "production"),
    catalog: [
        "payload.type": ["Shop.CheckoutError"],
        "payload.frames[].file": ["Shop/Checkout.swift"],
        "payload.frames[].function": ["pay()"]
    ],
    consent: true,
    destination: ArgosDestination(endpoint: URL(string: "https://argos.example.test")!, collectionKey: collectionKey),
    captureUncaughtExceptions: true))
argos.start()

argos.captureScreen("Cart")
do { try pay() } catch { argos.captureError(error) }
argos.captureLog(.warning, "never stored as written")
await argos.flush()
```

Keep a reference to the client for as long as it should collect and deliver.

## Behavior

- **Consent** is off unless `consent: true` is given. Without it, errors and log messages are not even read. `setConsent(false)` stops capture and deletes what is waiting, including what an earlier run left on disk.
- **Privacy**: events are filtered before they are queued. Messages are never kept. Labels survive only when listed in `catalog`, here and in the server's [catalog](../../protocol/contracts/v1/PRIVACY.md#native-ingestion-configuration); the application and SDK identity and the category `app` are listed automatically. Never fill the catalog from user data.
- **Context**: `addBreadcrumb`, `captureScreen` and `setAttribute` keep listed values only. With `deviceContext`, events also carry the system, its version and the model; the server keeps them only if its catalog lists them under `device`.
- **Sessions**: see the [contract](../../protocol/contracts/v1/SDK.md#lifecycle-and-sessions). The SDK follows the notifications of UIKit, so an application extension calls `applicationEnteredForeground` and `applicationEnteredBackground` itself. `trackLifecycle`, `automaticSessions` and `sessionTimeout` change the defaults.
- **Errors**: `captureError` records the type (`Module.Type`, or the domain of an `NSError`, which includes `URLError`), the types of underlying errors, and the file, function and line of the call. Swift errors carry no stack.
- **Uncaught exceptions**: with `captureUncaughtExceptions`, an Objective-C exception that nothing catches is saved while the app dies, then the previous handler runs and a later run sends the report. Its frames hold module names and offsets, which cannot be symbolicated yet. The SDK itself does not capture `fatalError`, forced unwraps or signals.
- **System diagnostics**: with `captureSystemDiagnostics`, the crashes and hangs that MetricKit delivers are reported, when the system delivers them, possibly well after the fact: `MetricManager` on iOS 27, `MXMetricManager` before. A report gathered over a period that began before consent is dropped, so the first one after consent can be lost. It names no session, and the session of a crashed process still ends as `unknown`. An uncaught exception captured by the SDK may also arrive this way, as a second event. Frames hold module names and offsets; list the module names under `payload.threads[].frames[].module` and `payload.modules[].name`.
- **Hangs**: with `detectHangs`, a main thread that does not answer for `hangThreshold` is reported as an estimate (always once the silence lasts six fifths of it, sometimes when shorter), without a stack, so each report is its own incident. Nothing is reported in the background or under a debugger.
- **Network**: with `captureNetwork`, requests are recorded under the [route templates](../../protocol/contracts/v1/SDK.md#network) listed under `payload.route`. Give `ArgosNetworkDelegate(client:)` to a session or a task, forward `didFinishCollecting` of your own delegate to `capture(_:of:)`, or time a request with `startRequest` or `captureRequest`. A redirected task is recorded under its first address, with its final status. Do not do two of these for one request.
- **Performance**: with `capturePerformance`, the [measures](../../protocol/contracts/v1/SDK.md#performance) come from a display link (`display_link`: a frame is slow when it misses its refresh by half of one), the footprint of the process (`phys_footprint`), memory warnings and processor time. The display link runs while the application is in front; its cost in energy is not measured. The cold start ends at the first tick of the display link, an approximation of the first frame. List the values it writes under `payload.metric`, `payload.unit` and `payload.method` in the server's catalog.
- **Traces**: with `captureTraces`, `startTrace(_:)` and `startSpan(_:parent:)` give an `ArgosSpan`; pass it where the trace continues, add its `traceparent` to your requests, and call `end(status:)`. `startRequest(url:span:)` and `captureRequest(…span:)` put a request in a trace. Whether a trace is kept is decided at its root from `traceSampleRate`. List span names under `payload.name`.
- **Flows**: with `captureFlows`, `startFlow(_:version:)` gives an `ArgosFlow` with `step(_:)`, `complete()` and `abandon()`. A flow left open is reported as inferred abandonment when its session ends or the application next starts. `captureEvent(_:)` records a named event. List definitions, versions and steps under `payload.definition`, `payload.version` and `payload.step`.
- **Remote configuration**: with `remoteConfiguration`, a destination and consent, the SDK reads the server's [document](../../protocol/contracts/v1/SDK.md#remote-configuration) at its first delivery and every six hours, keeps it, and lets it switch modules off and lower limits. `refreshConfiguration()` reads it now, and `status().configurationVersion` tells which is in force.
- **The SDK's own counters**: with `sendDiagnostics`, `sdk.diagnostic` events carry [counters](../../protocol/contracts/v1/SDK.md#the-sdks-own-counters) about the SDK itself when the application goes to the background, at most once an hour; `ArgosDiagnostic.names` lists their names. `status()` also gives `captured`, `deliveryFailures` and `initializationMilliseconds`.
- **Queue**: with a destination, a SQLite file in Application Support, one for each server, application and environment, excluded from backups, at most 10 MiB and seven days. A full queue drops network, performance and trace events first and crashes and errors last, and losses are counted in `status()`. If it cannot be opened, for example before the first unlock of the device, events are held in memory until a new client is created. Without a destination, the queue lives in memory.
- **Delivery**: HTTPS only, without following redirects, every 30 seconds or on `flush()`, GZIP above 1 KiB. Events leave the queue on a per-event acknowledgment or a permanent rejection. Failures back off and honor `Retry-After`. A refused key suspends delivery until a new client is created.
- **Private certificate authority**: pass its DER certificate in `trustedCertificates`. Only the supplied authorities are then trusted for the endpoint.
- **Calls** are safe from any thread and do not throw. Only creating the client throws, on an invalid configuration or when another client already uses the same queue. Captures write to disk on the calling thread. `shutdown()` does not wait for the network.

## Not implemented

Public metrics, warm starts, sampling of requests and of anything but traces, automatic trace context, capture of signals by the SDK itself, the stack of a detected hang, sampling, remote configuration, background transfers (on entering the background the SDK only asks the system for a moment), an installation identifier, privacy manifest, measurements and packaging. The filter handles the `error`, `crash`, `log`, `session`, `lifecycle`, `navigation`, `network`, `performance`, `trace`, `flow`, `custom` and `sdk` families and refuses the others.

Swift Package Manager expects a manifest at the root of a repository to resolve a package by URL. How this package is distributed is still open. The choices behind the queue, delivery pauses and error reports are in [ADR 0010](../../docs/adr/0010-swift-queue-and-error-reports.md).

## Test Lab

[`TestLab`](TestLab) is an iOS application that provokes failures on purpose; it must never ship to users. Open `TestLab/ArgosTestLab.xcodeproj` and set `ARGOS_ENDPOINT`, `ARGOS_KEY` and, for a private authority, `ARGOS_CA` (base64 DER) in the scheme's environment.

## Tests

From the repository root:

- `npm run test:swift` runs the unit tests on an iPhone 17 simulator with the latest installed runtime; set `ARGOS_IOS_DESTINATION` to another `xcodebuild` destination. `swift test` in this directory runs them on macOS, which is not a supported platform.
- `npm run test:ios-e2e` drives the Test Lab app against the real server on SQLite and PostgreSQL: server down, lost answer, rate limit, revoked key, untrusted certificate, uncaught exception, withdrawn consent, redirect, context, sessions across the background and a crash, a blocked main thread, requests and their aggregates, performance measures, a trace, flows and a configuration from the server, and reading the incidents. It launches the app about fifty times and **crashes it on purpose**, twice for each database, so macOS may show crash reports. It needs Xcode, Go, OpenSSL and the PostgreSQL server tools; `ARGOS_IOS_SIMULATOR` names a device.

- `node benchmarks/run.mjs --platform ios` measures what the SDK costs, with and without it, on a simulator ([method and reports](../../benchmarks)). It opens and closes the app about 210 times.

The unit tests read the [shared vectors](../../protocol/fixtures/v1/sdk) from the checkout, so they need a simulator or macOS rather than a device. Verified on the iOS 27.2 simulator and macOS; earlier iOS versions are not verified (the [compatibility table](../COMPATIBILITY.md) says what is and is not). No MetricKit report comes from the tests on a simulator: those of iOS 27 are tested by decoding them, and the interface of earlier versions is not tested beyond reading its call stacks.

Checked by hand on an iPhone 15 Pro with iOS 27.3 (beta), on 2026-12-01: the watchdog reported a blocked main thread; a Swift trap and an uncaught exception each arrived from MetricKit once, within seconds of the next start, dated at the crash, with the innermost frame first, offsets and build identifiers that match the installed binary. The exception also came from the SDK's own handler, so it made two events. No hang report of MetricKit was observed in the few minutes of the check.
