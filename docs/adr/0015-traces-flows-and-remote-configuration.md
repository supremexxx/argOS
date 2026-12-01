# 0015. Traces, flows and remote configuration

Status: accepted (owner), 2026-12-01. Taken while building the seventh block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- A span is passed by the application and its `traceparent` added by the application to its requests; the SDK keeps no current span (owner).
- A trace is kept or dropped once, at its root, from its identifier, so that every span and request of a trace share one fate. Only traces are sampled; network requests stay capped and performance measures stay complete, so that the server's statistics stay exact and the protocol keeps no rate field (owner).
- A flow still open when its session ends, or when the application next starts, is reported as abandoned, labelled inferred, and open flows are kept with the queue for it (owner).
- The server gives each project's SDKs a document from a JSON file read at startup, like the privacy catalog; there is no management API for it yet (owner).
- Remote configuration is off unless the integration asks. It is read only with consent, from the destination, with the collection key, at the first delivery and at most every six hours, and kept in the queue so that it applies before collection begins.
- It can only switch modules off and lower the trace rate and the request limit. A document that is ambiguous, oversized, malformed or older is ignored; a 404 changes nothing, so a restriction is lifted by a newer document without it.
- Flow and span identifiers and ids are drawn from random UUIDs of the SDK, as event identifiers are.
- Trace events are dropped from a full queue with the other measures.
- `captureEvent` records a named event of the application. A route of capabilities and the internal `sdk.diagnostic` events are left for later.

## Consequences

- A server must list span names, flow definitions, versions and steps and event names under `payload.name`, `payload.definition`, `payload.version` and `payload.step`, or they are redacted.
- A dropped trace is only visible in the SDK's status as `sampled_out`; the server's span counts are those of the kept traces.
- A trace id of 122 random bits is enough for sampling and for uniqueness, and does not use the system's random number generator directly.
- An inferred abandonment is dated by the end of its session, which can be later than the flow's last step; without a session, by its last step.
- Changing a project's document needs a server restart and a higher version. A document of the largest version can never be replaced, and a server that stops serving a document leaves SDKs with the last one until a newer is served or consent is withdrawn.
- The state of an open flow holds only labels the catalog lists, or the redaction marker, so that nothing unfiltered is written before an event is.
- A flow switched off by the server is forgotten without events, and what the system recorded while its reports were switched off is not reported when they come back.
- Applying a document stops what it switches off at once, and starts it again when it is lifted, but the start time of an application's launch measure or of the system diagnostics read at launch is not recovered.
- Verified on a simulator and emulators only, against the real server on SQLite and PostgreSQL.
