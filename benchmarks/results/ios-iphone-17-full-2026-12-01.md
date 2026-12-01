# Cost of the SDK, ios

Measured on iPhone 17, iOS 27.2, arm64, simulator, build Release; host Mac16,12 (Apple M4), macOS 27.2.1.
SDK at commit 7d9c08f+changes, profile `full` (ARGOS_PERFORMANCE, ARGOS_NETWORK, ARGOS_TRACES, ARGOS_FLOWS, ARGOS_HANGS, ARGOS_DIAGNOSTICS, ARGOS_LIFECYCLE, ARGOS_SELF_DIAGNOSTICS), 100 cold launches each, 3 runs of 60 s at rest, 1000 events loaded, on 2026-12-01.

An emulator or a simulator measures time and memory of the machine it runs on; it says nothing of energy, and its figures are not those of a phone.

| Figure | Without | With | With, minus without |
|---|---|---|---|
| start to first frame, median (ms) | 318.28 | 331.06 | 12.78 |
| start to first frame, P95 (ms) | 328.02 | 337.36 | 9.34 |
| client creation and start, median (ms) |  | 14.30 |  |
| client creation and start, P95 (ms) |  | 17.44 |  |
| memory after the start, median (MiB) | 15.39 | 15.91 | 0.52 |
| memory after the start, P95 (MiB) | 15.47 | 15.99 | 0.52 |
| memory after the events, median (MiB) | 15.39 | 20.02 | 4.63 |
| memory after the events, P95 (MiB) | 15.47 | 20.11 | 4.64 |
| one capture, median, median (µs) |  | 109.04 |  |
| one capture, 95th percentile, median (µs) |  | 158.25 |  |
| processor at rest, median (% of a core) | 0.192 | 0.656 | 0.463 |
