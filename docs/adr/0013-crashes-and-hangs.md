# 0013. Crash and hang reports

Status: accepted (owner), 2026-12-01. Taken while building the fifth block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- Crashes are captured only through what each system records: MetricKit on iOS and the exit reasons of Android 11. The SDKs contain no signal handler and no native code (owner).
- On iOS the interface of iOS 27 is used where it exists, and `MXMetricManager` before it, although no available device can test the latter (owner).
- A watchdog of the main thread reports hangs as estimates, after five seconds by default. On iOS it gives no stack, as reading another thread's stack needs unsafe low-level code.
- Both are off unless the integration asks.
- Nothing the system gathered before collection began is reported. Android remembers how far it has read; iOS remembers the last 128 reports it was given.
- On Android only the main process reads the exit reasons, so that processes sharing a queue do not report them twice.
- On Android the session is attached to the process, so that a report names it and a confirmed crash or ANR ends it as `crashed`. MetricKit names no session and delivers after the next start, so on iOS the dead session ends as `unknown`.
- Terminations are reported only for a visible application, as the system ends background ones routinely.
- Native crashes without names are grouped by module, build identifier and offset, and build identifiers are kept in a strict format when the project allows it (owner).

## Consequences

- A project must list its module names, and allow `build_ids`, for native crashes to group. Such an incident lasts one build until symbolication (lot 05). Stacks the system unwinds differently make different incidents.
- Android 6 to 10 report no native crash and no confirmed ANR.
- Each hang detected on iOS is its own incident.
- A MetricKit report whose period began before consent is dropped. On an iPhone with iOS 27.3 (beta) the period of a crash was the instant of the crash and the report came at the next start; periods before iOS 27 are not verified.
- An uncaught exception that the SDK captures also arrives from MetricKit, as a second event (observed on that iPhone).
- MetricKit gives the innermost frame first: observed for crashes on that iPhone, matching the symbols of the binary. No hang report of MetricKit was observed.
- A watchdog asks again a fifth of the threshold after an answer, so a silence shorter than six fifths of it may be missed. The first choice of one half let a block of seven seconds pass on the iPhone.
- Server signatures of reports with named frames are unchanged.
