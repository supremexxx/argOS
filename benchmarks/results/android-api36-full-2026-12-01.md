# Cost of the SDK, android

Measured on argos_api36, Android 16 (API 36), arm64-v8a, emulator, build benchmark (not debuggable, not shrunk); host Mac16,12 (Apple M4), macOS 27.2.1.
SDK at commit 7d9c08f+changes, profile `full` (ARGOS_PERFORMANCE, ARGOS_NETWORK, ARGOS_TRACES, ARGOS_FLOWS, ARGOS_HANGS, ARGOS_DIAGNOSTICS, ARGOS_LIFECYCLE, ARGOS_SELF_DIAGNOSTICS), 100 cold launches each, 3 runs of 60 s at rest, 1000 events loaded, on 2026-12-01.

An emulator or a simulator measures time and memory of the machine it runs on; it says nothing of energy, and its figures are not those of a phone.

| Figure | Without | With | With, minus without |
|---|---|---|---|
| start to first frame, median (ms) | 32.00 | 34.00 | 2.00 |
| start to first frame, P95 (ms) | 39.00 | 45.00 | 6.00 |
| client creation and start, median (ms) |  | 6.81 |  |
| client creation and start, P95 (ms) |  | 15.18 |  |
| memory after the start, median (MiB) | 19.05 | 21.05 | 2.00 |
| memory after the start, P95 (MiB) | 19.12 | 21.10 | 1.99 |
| memory after the events, before collection, median (MiB) | 19.05 | 24.21 | 5.17 |
| memory after the events, before collection, P95 (MiB) | 19.12 | 24.40 | 5.29 |
| memory after the events, median (MiB) | 19.02 | 22.83 | 3.80 |
| memory after the events, P95 (MiB) | 19.09 | 22.93 | 3.84 |
| one capture, median, median (µs) |  | 1440.25 |  |
| one capture, 95th percentile, median (µs) |  | 1943.13 |  |
| processor at rest, median (% of a core) | 0.003 | 0.038 | 0.035 |
