# Compatibility of the mobile SDKs

What the Swift and Android SDKs are **declared** to run on, and what has actually been **verified**, on which machine. Anything not listed as verified is not verified. Updated with each change to the SDKs; the CI column says what the continuous integration runs, which is less than what was done by hand.

Last updated 2026-12-01, with the SDKs at the commit named in the dated reports of [`benchmarks/results`](../benchmarks/results).

## Declared

| | Swift SDK | Android SDK |
|---|---|---|
| Minimum | iOS 15 | Android 6 (API 23) |
| Built with | Swift 6.4, Xcode 27 | JDK 17 target, Android Gradle Plugin 9.5.3, Gradle 9.6, compile SDK 37 |
| Third-party code at run time | none | none |
| Test Lab | `sdks/swift/TestLab` | `sdks/android/testlab` |

Some features need more than the minimum:

| Feature | Swift | Android |
|---|---|---|
| Crash and hang reports from the system | MetricKit: the interface of iOS 27, and the subscription of earlier systems | `ApplicationExitInfo`, Android 11 (API 30) and later |
| Hang detection by the SDK | any | any |
| Cold start and slow or frozen frames | any | Android 7 (API 24) and later |
| Memory warnings | any | `onTrimMemory`, until Android 14 (API 34) |
| Everything else (queue, delivery, sessions, flows, traces, network, remote configuration, the SDK's own counters) | any | any |

## Verified

| Platform | What | How | Result |
|---|---|---|---|
| iOS simulator, iPhone 17, iOS 27.2, arm64 | unit tests, end-to-end scenarios against the server on SQLite and PostgreSQL, benchmarks | `npm run test:swift`, `npm run test:ios-e2e`, `benchmarks/run.mjs` | passes (see the dated reports) |
| iPhone 15 Pro, iOS 27.3 (beta), arm64 | the Test Lab, for the reports of crashes and hangs | by hand, once, with the owner's agreement | worked; not repeated since |
| Android emulator, API 36, arm64 | unit tests on the JVM, device tests, end-to-end scenarios on SQLite and PostgreSQL, benchmarks | `npm run test:android`, `npm run test:android-e2e`, `benchmarks/run.mjs` | passes |
| Android emulator, API 23, arm64 | device tests, end-to-end scenarios, benchmarks | the same, with `adb shell am instrument` for the device tests | passes |
| Debug and not-debuggable builds | the Android benchmarks run a not-debuggable build that is not shrunk | `benchmarks/run.mjs` | measured |

## Not verified

- **iOS**: every system from iOS 15 to iOS 26; the MetricKit subscription used before iOS 27 has never run; Xcode before 27; iPadOS, Mac Catalyst, visionOS, watchOS, tvOS; Intel simulators; any device other than the iPhone above.
- **Android**: the versions from API 24 to API 35 and API 37; x86 and x86_64 images; every physical device and every manufacturer's system; builds shrunk by R8; the crash and hang reports from the system on any version below API 36.
- **Both**: the energy used by the SDK (an emulator or a simulator cannot say); behavior on a poor or captive network beyond the scenarios of the end-to-end suite; behavior with a very large queue on a device short of storage.

## Continuous integration

| Job | Runs | Not run |
|---|---|---|
| `sdk-swift` (Xcode 27 image) | the unit tests on an iOS simulator; the shared vectors are checked against the reference | the end-to-end scenarios (they crash the app on purpose), the benchmarks |
| `sdk-android` (Linux) | the unit tests on the JVM, the Android lint of both modules; the shared vectors are checked against the reference | the device tests and end-to-end scenarios (they need an emulator), the benchmarks |
| `sdk-interop` | the wire fixtures across SDKs | |

These jobs had not yet run on GitHub when this file was written.
