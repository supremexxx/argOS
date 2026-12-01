# 0006 Native ingestion in Go

Status: accepted (delegated), 2026-12-01.

## Decisions

- The gateway is part of the Go server, as ADR-002 asks. It evaluates the protocol's JSON Schema, from a copy that a test keeps identical to the source, with a small evaluator of the keywords that schema uses. The evaluator stops at the first violation and refuses any other keyword at start. A general library was tried first and dropped: it collected every error, so a few kilobytes of compressed input could allocate gigabytes. The three expressions with look-aheads are matched by hand, and the formats follow the JavaScript validator.
- Events are decoded one at a time, and envelope members the schema does not constrain are not expanded.
- Both implementations reject an event, or an envelope, whose keys contain unpaired surrogates, which decoders merge differently.
- The server speaks HTTP/1.1 with read and write deadlines: over HTTP/2 a client that refused its responses could hold every connection slot.
- The filter writes the canonical JSON that the Node server wrote, byte for byte, so that a retry keeps its digest across the change.
- The JavaScript contracts remain the SDK's filter. The Node server remains in the repository as a reference only. A test sends the same requests to both on copies of one database and compares responses and stored rows: protocol edge cases and about fourteen thousand mutated events.
- Removing the Node server is left to the owner.

## Not covered

The comparison is a finite corpus, not a proof of equivalence; the Go gateway has had no fuzzing campaign or load measurement. A change to the privacy rules has to be made in both languages, and the comparison fails when they differ on its corpus.
