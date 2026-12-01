# 0009. SDK order, minimum versions and shared conformance

Status: accepted (owner), 2026-12-01.

The design orders the Android SDK first. The owner set iOS as equally important and approved the plan below for lot 04.

## Decision

- The Apple SDK opens each slice that Android has not started: contract and core first, then delivery to the server. Android then catches up on the same scope, and later blocks cover both.
- Minimum versions are iOS 15 and Android 6 (API 23). A minimum that no test has run on is a build target, not a support claim.
- The Swift and Kotlin SDKs have no third-party runtime dependency: Foundation and zlib, and the Kotlin standard library.
- Conformance is shared as language-neutral vectors generated from the JavaScript reference, each with a hand-written expected outcome. Every SDK reads the same files.
- An SDK adds privacy families one at a time and refuses those it does not implement.

## Consequences

- A change to the privacy or delivery reference changes the vectors, which `npm test` reports, and then every SDK must follow.
- The Swift filter repeats the part of the event schema it needs, because the reference validates with a JavaScript library. The vectors are the guard against drift; they cannot cover every input.
- The Swift SDK reads JSON itself: Foundation's decoder accepts repeated keys, which the acknowledgment contract forbids.
- Testing iOS 15 to 26 needs simulator runtimes that are not installed.
