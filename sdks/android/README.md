# argOS Android SDK (draft)

Pre-release Kotlin code for Android 6 (API 23) and later. It runs from this repository only; no package is published, and the package name `test.argos.sdk` is provisional. It follows the [public SDK contract](../../protocol/contracts/v1/SDK.md) in part.

```kotlin
val argos = ArgosClient(
    context,
    ArgosConfiguration(
        application = ArgosApplication(id = "example.test", release = "1.0", build = "1", environment = "production"),
        catalog = mapOf(
            "payload.type" to listOf("com.shop.CheckoutError"),
            "payload.frames[].module" to listOf("com.shop.Checkout"),
            "payload.frames[].function" to listOf("pay"),
        ),
        consent = true,
        destination = ArgosDestination("https://argos.example.test", collectionKey),
        captureUncaughtExceptions = true,
    ),
)
argos.start()

argos.captureScreen("Cart")
try { pay() } catch (error: Exception) { argos.captureError(error) }
argos.captureLog(ArgosSeverity.WARNING, "never stored as written")
argos.flush()
```

Create one client for the process, for example in `Application.onCreate`.

## Behavior

- **Consent** is off unless `consent = true` is given. Without it, errors are not read. `setConsent(false)` stops capture and deletes what is waiting, including what an earlier run left on disk.
- **Privacy**: events are filtered before they are queued. Messages are never kept. Labels survive only when listed in `catalog`, here and in the server's [catalog](../../protocol/contracts/v1/PRIVACY.md#native-ingestion-configuration); the application and SDK identity and the category `app` are listed automatically. Never fill the catalog from user data.
- **Context**: `addBreadcrumb`, `captureScreen` and `setAttribute` keep listed values only. With `deviceContext`, events also carry the system, its version and the model; the server keeps them only if its catalog lists them under `device`.
- **Sessions**: see the [contract](../../protocol/contracts/v1/SDK.md#lifecycle-and-sessions). The foreground begins with the first started activity and ends with the last stopped one. Create the client in `Application.onCreate` or an activity's `onCreate`: one created later learns of the foreground at the next activity start. `trackLifecycle`, `automaticSessions` and `sessionTimeoutMilliseconds` change the defaults.
- **Errors**: `captureError` records the class name and the stack: for each frame the declaring class (`module`), method, file and line, up to 256 frames. Up to eight causes are kept, with 32 frames each. A path holds at most 100 listed values. Names obfuscated by R8 cannot be listed or symbolicated yet.
- **Uncaught exceptions**: with `captureUncaughtExceptions`, the report of an exception that no thread catches is saved, then the previous handler runs and a later run sends it.
- **System diagnostics**: with `captureSystemDiagnostics`, from Android 11, the next start reports what Android recorded about earlier processes: native crashes, ANRs, and terminations of a visible application for lack of memory, resources, a signal or a failed start. A confirmed crash or ANR ends the dead session as `crashed`. Only the main process reads these records, including those of other processes. The stack of an ANR comes from the system's trace; that of a native crash from Android 12. List module names under `payload.threads[].frames[].module` and `payload.modules[].name`, and functions and files under `payload.threads[].frames[].function` and `file`. Before Android 11, native crashes and ANRs are not captured.
- **Hangs**: with `detectHangs`, a main thread that does not answer for `hangThresholdMilliseconds` is reported, with its stack, as an estimate (always once the silence lasts six fifths of it, sometimes when shorter). Nothing is reported in the background or under a debugger.
- **Network**: with `captureNetwork`, time a request with `startRequest` and end it with `succeed` or `fail`, or give `captureRequest` a duration; any HTTP client works, as nothing is intercepted. They are recorded under the [route templates](../../protocol/contracts/v1/SDK.md#network) listed under `payload.route`. The calls write to disk on the calling thread.
- **Performance**: with `capturePerformance`, the [measures](../../protocol/contracts/v1/SDK.md#performance) come from `FrameMetrics` (`frame_metrics`: slow beyond the frame deadline from Android 12, beyond one refresh before), the resident memory of the process (`resident_set`), `onTrimMemory` warnings before Android 14 and processor time. Starts and frames need Android 7. Create the client in `Application.onCreate` or the first activity's `onCreate`. List the values it writes under `payload.metric`, `payload.unit` and `payload.method` in the server's catalog.
- **Traces**: with `captureTraces`, `startTrace` and `startSpan` give an `ArgosSpan`; pass it where the trace continues, add its `traceparent` to your requests, and call `end`. `startRequest(…, span)` and `captureRequest(…, span)` put a request in a trace. Whether a trace is kept is decided at its root from `traceSampleRate`. List span names under `payload.name`.
- **Flows**: with `captureFlows`, `startFlow` gives an `ArgosFlow` with `step`, `complete` and `abandon`. A flow left open is reported as inferred abandonment when its session ends or the application next starts. `captureEvent` records a named event. List definitions, versions and steps under `payload.definition`, `payload.version` and `payload.step`.
- **Remote configuration**: with `remoteConfiguration`, a destination and consent, the SDK reads the server's [document](../../protocol/contracts/v1/SDK.md#remote-configuration) at its first delivery and every six hours, keeps it, and lets it switch modules off and lower limits. `refreshConfiguration()` reads it now (do not wait for it on the main thread), and `status().configurationVersion` tells which is in force.
- **The SDK's own counters**: with `sendDiagnostics`, `sdk.diagnostic` events carry [counters](../../protocol/contracts/v1/SDK.md#the-sdks-own-counters) about the SDK itself when the application goes to the background, at most once an hour; `ArgosDiagnostic.NAMES` lists their names. `status()` also gives `captured`, `deliveryFailures` and `initializationMilliseconds`.
- **Queue**: with a destination, a SQLite database in the no-backup directory, one for each server, application and environment, at most 10 MiB and seven days. A full queue drops network, performance and trace events first and crashes and errors last, and losses are counted in `status()`. If it cannot be opened, events are held in memory until a new client is created. Without a destination, the queue lives in memory. Processes of one application share the queue, so an event can then be sent twice and reported as a duplicate.
- **Delivery**: HTTPS only, without following redirects, every 30 seconds or on `flush()`, GZIP above 1 KiB, on a thread of the SDK. `flush()` returns a `Future`; do not wait for it on the main thread.
- **Private certificate authority**: pass its DER certificate in `trustedCertificates`. Only the supplied authorities are then trusted for the endpoint.
- **Calls** are safe from any thread and do not throw once the client is created. Creating it throws `ArgosConfigurationException` on an invalid configuration or when another client already uses the same queue. `start`, captures and `setConsent` use the disk on the calling thread.
- The library declares the `INTERNET` permission. Its only runtime dependency is the Kotlin standard library.

## Not implemented

Public metrics, warm starts, an OkHttp or Ktor module, sampling of requests and of anything but traces, automatic trace context, native crash capture before Android 11, sampling, remote configuration, delivery that outlives the process in the background, an installation identifier, a Java-friendly builder, R8 rules and mapping upload, measurements and packaging. The filter handles the `error`, `crash`, `log`, `session`, `lifecycle`, `navigation`, `network`, `performance`, `trace`, `flow` and `custom` families and refuses the others.

## Build and tests

Needed: a JDK 17 or later (the one bundled with Android Studio works) in `JAVA_HOME`, the Android SDK in `ANDROID_HOME` with the platform 37 and build-tools 36.0.0. The build never installs SDK packages. Dependencies have exact versions and recorded checksums in `gradle/verification-metadata.xml`, written on macOS: another system needs its own entry for the resource compiler (`aapt2`).

From the repository root:

- `npm run test:android` runs the tests on this machine, including the [shared vectors](../../protocol/fixtures/v1/sdk), and the Android lint.
- `./gradlew :argos:connectedDebugAndroidTest` in this directory runs the device tests on a booted emulator. On Android 6 that task never ends while collecting outputs; use `./gradlew :argos:assembleDebugAndroidTest`, install `argos/build/outputs/apk/androidTest/debug/argos-debug-androidTest.apk` with `adb install -r -t`, then `adb shell am instrument -w test.argos.sdk.test/androidx.test.runner.AndroidJUnitRunner`.
- `node benchmarks/run.mjs --platform android` measures what the SDK costs, with and without it, on a running emulator, with the `benchmark` build of the Test Lab ([method and reports](../../benchmarks)).
- `npm run test:android-e2e` drives the Test Lab application on an emulator against the real server on SQLite and PostgreSQL: server down, lost answer, rate limit, revoked key, untrusted certificate, uncaught exception, withdrawn consent, redirect, context, sessions across the background and a crash, a blocked main thread and, from Android 11, a native crash and an ANR, requests and their aggregates, performance measures, a trace, flows and a configuration from the server, and reading the incidents. It **crashes and freezes the application on purpose**, and hides the system's error dialogs while it does. Test images (`aosp_atd`) draw nothing, so it turns drawing on while it measures frames. It needs Go, OpenSSL and the PostgreSQL server tools; `ARGOS_ANDROID_SERIAL` names one of several emulators.

Verified on emulators running Android 6 (API 23) and Android 16 (API 36), both arm64. The library compiles against Android 17, which no emulator test ran on. Physical devices and other versions are not verified (the [compatibility table](../COMPATIBILITY.md) says what is and is not). The `sdk-android` CI job runs the unit tests and the lint, not the device tests or the end-to-end scenarios.

## Test Lab

[`testlab`](testlab) is an application that provokes failures on purpose; it must never ship to users. Its buttons work without settings; the end-to-end test configures it through intent extras.
