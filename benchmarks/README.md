# Measuring the SDKs

What the mobile SDKs cost an application, measured the same way on each platform. The method is the part that lasts; the figures are dated reports under [`results/`](results), each naming the device, the system, the build and the commit it was measured on.

A figure is **measured on** a device. A simulator or an emulator gives a time and a memory of the machine it runs on; it says nothing of the energy of a phone, and nothing here claims a budget as met for phones. No Android device is attached to this project; an iPhone is used only when its owner agrees each time.

## What is compared

The same Test Lab application, started cold, with and without the SDK (`ARGOS_SDK=off` makes the app create no client). The "with" side uses a profile:

| Profile | Modules on |
|---|---|
| `minimal` | logs and errors only |
| `full` | performance, network, traces, flows, hang detection, system diagnostics, lifecycle, and the SDK's own counters |

The client points at an address nothing answers, so that no delivery work is measured; delivery and its bytes are measured by the end-to-end suite.

## Figures

| Figure | How |
|---|---|
| Start to first frame | from the creation of the process to the first frame drawn, in the app itself (`Process.getStartElapsedRealtime` on Android 7 and later, the process start time on iOS); the same code with and without the SDK, so the difference is the SDK's |
| Creation and start of the client | a monotonic clock around the Test Lab's setup, which creates the client, starts it and reads the launch settings: an upper bound of what the SDK adds before the app goes on. Median and 95th percentile over the cold launches |
| Memory | Android: proportional set size, after the runtime collected garbage; iOS: the footprint the system charges the process. After the start, then after 1 000 captured events (on Android also before the collection, which shows what a burst allocates) |
| One capture | a monotonic clock around `captureLog`, 1 000 times in a row: median, 95th percentile, maximum. A capture writes to the queue and returns when the write is committed, on the caller's thread |
| Processor at rest | the process's CPU time over 60 s after the start, with the SDK active and no event, as a part of one core |
| Size | `size.mjs`: object code of the Swift library for a device, dex code of the Android library, both before the app's own build removes what it does not use |
| Bytes on the wire | the end-to-end suite delivers 1 000 events through a recording proxy and reports the bytes sent and what they weigh uncompressed |

Each launch ends by withdrawing consent, which empties the queue, so that every launch starts from the same state and not from the events of the ones before. Cold launches alternate between "with" and "without" so that the drift of the machine touches both alike; the first two launches of each are discarded.

## Running

```sh
node benchmarks/run.mjs --platform android --runs 100      # an emulator that is running
node benchmarks/run.mjs --platform ios --runs 100          # opens and closes the app about 210 times on a simulator
node benchmarks/size.mjs
ARGOS_BENCH_OUT=traffic.json npm run test:android-e2e      # also writes the bytes on the wire
```

`--runs`, `--idle-runs`, `--idle` (seconds), `--events` and `--profile` change the sizes of the series. Results are written to `benchmarks/results/` unless `--output` names another folder.

## Budgets

The design file proposes budgets for Android (synchronous initialization at the 95th percentile of 10 ms, 5 MB of memory added, 0.5 % of a core at rest, 1 MiB of size). The reports put each figure next to its budget; one measured on an emulator does not validate it.
