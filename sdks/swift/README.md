# argOS Swift SDK (draft)

Pre-release code for iOS 15 and later. It runs from this repository only; no package is published. It follows the [public SDK contract](../../protocol/contracts/v1/SDK.md) in part, and **it does not send anything yet**.

```swift
import Argos

let argos = try ArgosClient(configuration: ArgosConfiguration(
    application: ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "production"),
    catalog: ["payload.category": ["checkout"]],
    consent: true))
argos.start()
argos.captureLog(.warning, "never stored as written", category: "checkout")
```

## Behavior

- **Consent** is off unless `consent: true` is given. Without it, the log message is not even evaluated. `setConsent(false)` stops capture and discards what is still local, including a capture in progress.
- **Privacy**: events are filtered before they are queued. Messages are always redacted. Labels survive only when listed in `catalog`; the application and SDK identity and the category `app` are listed automatically. Never fill the catalog from user data.
- **Queue**: in memory only, 10 MiB, oldest events dropped first and counted in `status()`. It is lost with the process.
- **Calls** are safe from any thread and do not throw. Only creating the client throws, on an invalid configuration. `start()` completes before it returns.

## Not implemented

Delivery (endpoint, key, transport, retries, flush), persistent queue and seven-day expiry, error and crash capture, breadcrumbs, sessions, traces, flows, performance and network capture, remote configuration, privacy manifest, test application, measurements and packaging. The filter handles the `error` and `log` families and refuses the others. The delivery decisions are ported and tested but not yet used.

Swift Package Manager expects a manifest at the root of a repository to resolve a package by URL. How this package is distributed is still open.

## Tests

From the repository root, `npm run test:swift` runs the tests on an iPhone 17 simulator with the latest installed runtime; set `ARGOS_IOS_DESTINATION` to another `xcodebuild` destination. `swift test` in this directory runs them on macOS, which is not a supported platform.

The tests read the [shared vectors](../../protocol/fixtures/v1/sdk) from the checkout, so they need a simulator or macOS rather than a device. Verified on the iOS 27.2 simulator and macOS; earlier iOS versions and physical devices are not verified.
