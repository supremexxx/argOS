# 0012. Device context, breadcrumbs and sessions

Status: accepted (owner), 2026-12-01. Taken while building the fourth block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- Three device fields may be collected: system name, system version and model (owner). The SDK adds them only when asked, and a project keeps them only when its privacy catalog lists them under `device`. As their values are open sets, they are held to narrow formats instead of listed values. A value outside its format is left out, never refusing the event.
- Sessions are automatic, without a periodic heartbeat: events report the start, the departures to the background, the returns and the end (owner). The timeout is thirty minutes in the background and can be changed.
- Foreground and background are reported and leave a breadcrumb by themselves; screens are reported by the application (owner).
- A session found at the next start always ends there, as `crashed` when an uncaught exception was saved and `unknown` otherwise, even if it was interrupted a moment before. Its end, like the end of a session that timed out, is dated from its last activity.
- End reasons are `timeout`, `interrupted`, `manual` and `shutdown`. Shutting a client down ends its session.
- The rules are one pure state machine, written in JavaScript as the reference and ported to Swift and Kotlin, checked by shared vectors.
- On iOS the SDK follows the notifications of UIKit, and on Android the activity callbacks of the platform, without AndroidX.

## Consequences

- A server must list the end reasons, the two lifecycle breadcrumbs and the `device` fields it wants, or they are redacted or removed.
- An application the system removes while in the background ends as `unknown`, a normal case that is not a crash. Native crashes give `unknown` too until SDK-005.
- No installation identifier is sent, so installations cannot be counted.
- An iOS application extension gets no notification and calls the client itself. An Android client created after the first activity started learns of the foreground at the next one.
- Each capture during a session also writes its last activity.
- The server stores and counts these events; it keeps no session table yet (OBS-005).
- The JavaScript SDK has neither sessions nor device context.
- Both end-to-end tests now share one module, which closes the last consequence of ADR 0011.
