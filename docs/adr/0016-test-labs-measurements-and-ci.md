# 0016. Test Labs, measurements and continuous integration

Status: accepted (owner), 2026-12-01. Taken while building the eighth block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- The cost of the SDKs is measured with the same Test Lab application, started cold many times with and without the SDK, interleaved, on a simulator, emulators and, only with the owner's agreement each time, an iPhone (owner). The method lives in `benchmarks/`; each report names the device, system, build and commit, and a figure is "measured on" a device, never a budget "validated".
- The SDKs may report counters about themselves as `sdk.diagnostic` events, only when the integration asks, one event for each counter when the application goes to the background and at most once an hour (owner). The counters are `events.captured`, `events.lost`, `queue.pending`, `storage.failures`, `delivery.failures`, `init.ms` and, with remote configuration, `config.version` and `config.sync_age_s`. They belong to no session, are not themselves counted, and give way first in a full queue.
- Sampling is not a loss: `events.lost` leaves out `sampled_out`.
- A remote configuration does not switch the counters off; only the application's setting does. This keeps the list of modules of the configuration unchanged.
- One failure scenario was added to the end-to-end suite: an app killed in the middle of its writes, three times, must start again with a queue that opens, no corruption counted, and deliver each surviving event exactly once (owner). Unreadable queue files, memory pressure and a wrong clock were not taken.
- The continuous integration runs the Swift unit tests on an iOS simulator, on the Xcode 27 image, and the Android unit tests and lint on Linux, each checking that the shared vectors are the ones the reference writes (owner). The end-to-end scenarios, the device tests and the benchmarks stay manual: they crash applications on purpose, need an emulator, or are noisy.
- The Linux checksum of `aapt2` was added to the Gradle verification metadata, after being checked against the one Google publishes beside the file (downloaded with the owner's agreement).
- `sdks/COMPATIBILITY.md` says what is declared, what was verified and where, and what was not.

## Consequences

- The first figures (see `benchmarks/results`) show that the synchronous initialization is 15 ms at the 95th percentile on Android 16 and 17 ms on iOS, over the 10 ms proposed for Android, and 7.6 ms on Android 6; that memory added is 2.0 MiB on Android 16, 5.2 MiB on Android 6 and 0.5 MiB on iOS, against 5; that the processor at rest is 0.04 points of a core on Android and 0.46 on iOS, against 0.5; and that the libraries weigh 343 KiB and 523 KiB before the applications' own shrinking. None of this was measured on a phone, and the budgets are neither met nor changed by it.
- A first series of measurements was discarded: the benchmark's queue kept the events of the launches before it and filled up, which made the SDK look about twice as costly. Each launch now leaves the queue empty.
- `events.lost` counts what this process gave up (the queue keeps its losses across runs, so the counter starts from what it held), and the hour between two reports holds for the installation, kept with the queue, not for each process.
- The eight names count among the 100 values a catalog path may hold.
- A capture is a synchronous disk write on the caller's thread (0.1 ms on iOS, 1.4 ms on the Android emulators). Making it asynchronous would lose what a dying process had not yet written; it was left as it is and is the first thing to decide if the figures matter on phones.
- A project must list the names of the counters under `payload.name` on the server to keep them, as with other labels.
- The CI jobs had not run on GitHub when this was written; the Xcode 27 label and the Android SDK packages are those documented or installed by the job, not tried.
- The benchmarks open and close the iOS application about 210 times, and the end-to-end suite crashes it on purpose; neither runs in CI.
- Shrinking by R8 is not measured, as it needs a tool the build does not otherwise download.
