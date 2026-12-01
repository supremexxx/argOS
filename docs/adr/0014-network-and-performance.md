# 0014. Network capture, performance measures and queue priority

Status: accepted (owner), 2026-12-01. Taken while building the sixth block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- Requests are recorded through a delegate of `URLSession` on iOS and a manual call on both platforms, without swizzling, a global interceptor or an OkHttp module (owner).
- Routes are templates the integration declares, matched by one reference shared as vectors. The SDK never rewrites an undeclared path into a guessed one: it records `/[redacted]`.
- Every request is recorded up to 600 a minute, configurable, and the excess is counted as lost. Sampling waits for remote configuration (owner).
- The protocol does not change: no domain and no DNS or TLS timings (owner).
- The four performance families are measured (owner): the cold start, and for each period in the foreground the slow and frozen frames, the peak and warnings of memory and the processor use.
- A full queue gives up network and performance events first, then ordinary events, and crashes and errors last. A network failure is a measure like any request.
- Both collections are off unless the integration asks.

## Consequences

- Requests of two hosts with the same route cannot be told apart.
- A server must list the route templates, and the metric names, units and methods, or they are redacted and not aggregated by name.
- Above the limit of a minute the counts of the server are too low; the loss is only visible in the SDK's status.
- Network failures can be evicted before logs when a device stays offline long enough to fill its queue.
- Values differ in method between platforms and are not comparable. Android 6 reports no start and no frames, and Android 14 no memory warnings.
- A period cut short by a crash or a kill is lost.
- The cold start is absent when consent or the client comes after the launch.
- The cost of observing frames, in time and energy, is not measured before the eighth block.
- Verified on a simulator and emulators only, where durations are indicative. The Android test image draws nothing unless asked.
