# Results of 2026-12-01

The first measurements of the SDKs, taken on the working tree of the eighth block of lot 04, on top of commit `7d9c08f`. Each file names the machine, the system and the build it was measured on. Everything here was measured on an **emulator or a simulator** on an Apple M4 Mac; none of it says anything of a phone's energy or of a phone's speed, and no budget is declared met by it.

| Report | Machine |
|---|---|
| [android-api36-full-2026-12-01.md](android-api36-full-2026-12-01.md) | Android 16 emulator, arm64 |
| [android-api23-full-2026-12-01.md](android-api23-full-2026-12-01.md) | Android 6 emulator, arm64 (no start-to-first-frame figure before Android 7) |
| [ios-iphone-17-full-2026-12-01.md](ios-iphone-17-full-2026-12-01.md) | iPhone 17 simulator, iOS 27.2, Release build |
| [size-2026-12-01.json](size-2026-12-01.json) | the libraries |
| `traffic-*-2026-12-01.json` | 1 000 events through the end-to-end suite |

All with the `full` profile: every module on, the SDK pointing at an address that answers nothing. Each launch leaves the queue empty. A first series, in which the queue kept the events of the earlier launches and filled up, was discarded: it made the SDK look about twice as costly.

## Against the budgets of the design file (Android)

Budgets are those proposed for Android; the iOS figures are given for comparison.

| Budget | Android 16 | Android 6 | iOS (simulator) | Reading |
|---|---|---|---|---|
| Synchronous initialization, 95th percentile at most 10 ms | 15.2 ms (median 6.8) | 7.6 ms (median 6.0) | 17.4 ms (median 14.3) | Over the proposed limit on Android 16 and on iOS, under it on Android 6. The figure includes the Test Lab's own setup, so it is an upper bound; where the time goes is not measured |
| Memory added, at most 5 MB | 2.0 MiB | 5.2 MiB (5.4 MB) | 0.5 MiB | Under on Android 16, a little over on Android 6. After 1 000 events and a collection: 3.8, 7.4 and 4.6 MiB |
| Processor at rest, at most 0.5 % of a core | +0.035 points | +0.037 | +0.463 | Under everywhere; **close to the limit on iOS**, where the display link and the watchdog run all the time |
| Size, at most 1 MiB without optional modules | 343 KiB of dex code, unshrunk | | 523 KiB of object code | Under, before the apps' own shrinking; optional modules are not separated |

## What else the figures say

- **A capture is a synchronous disk write on the caller's thread**: 1.4 ms at the median on both Android emulators, 0.11 ms on the iOS simulator (the Swift queue uses a write-ahead log). An application that captures on its main thread pays this for each event. Nothing was changed for it; a write-behind queue would trade it against the loss of what a dying process had not yet written, and the figure on a phone is not known.
- **Start to first frame**: 2 ms later with the SDK on Android 16 (95th percentile: 6 ms), 13 ms on the iOS simulator.
- **Wire**: 1 000 log events weigh about 380 KB as JSON and 31 KB compressed, in ten requests of 100 events: about 31 bytes each on the wire.
- **Not measured**: shrinking by R8; energy; any phone.
