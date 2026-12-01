# Cost of the SDK, android

Measured on Android SDK built for arm64, Android 6.0 (API 23), arm64-v8a, emulator, build benchmark (not debuggable, not shrunk); host Mac16,12 (Apple M4), macOS 27.2.1.
SDK at commit 7d9c08f+changes, profile `full` (ARGOS_PERFORMANCE, ARGOS_NETWORK, ARGOS_TRACES, ARGOS_FLOWS, ARGOS_HANGS, ARGOS_DIAGNOSTICS, ARGOS_LIFECYCLE, ARGOS_SELF_DIAGNOSTICS), 100 cold launches each, 3 runs of 60 s at rest, 1000 events loaded, on 2026-12-01.

An emulator or a simulator measures time and memory of the machine it runs on; it says nothing of energy, and its figures are not those of a phone.

| Figure | Without | With | With, minus without |
|---|---|---|---|
| client creation and start, median (ms) |  | 6.00 |  |
| client creation and start, P95 (ms) |  | 7.56 |  |
| memory after the start, median (MiB) | 11.35 | 16.53 | 5.17 |
| memory after the start, P95 (MiB) | 11.52 | 16.66 | 5.14 |
| memory after the events, before collection, median (MiB) | 11.35 | 18.83 | 7.48 |
| memory after the events, before collection, P95 (MiB) | 11.52 | 19.04 | 7.52 |
| memory after the events, median (MiB) | 11.36 | 18.72 | 7.37 |
| memory after the events, P95 (MiB) | 11.52 | 18.89 | 7.36 |
| one capture, median, median (µs) |  | 1351.63 |  |
| one capture, 95th percentile, median (µs) |  | 1919.75 |  |
| processor at rest, median (% of a core) | 0.002 | 0.038 | 0.037 |
