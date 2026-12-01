# 0006 Native ingestion in Go

Status: accepted (delegated), 2026-12-01.

## Decisions

- The gateway is part of the Go server, as ADR-002 asks. It validates with the protocol's JSON Schema through `github.com/santhosh-tekuri/jsonschema/v6`, from a copy that a test keeps identical to the source. The three expressions with look-aheads are matched by hand, and the formats follow the JavaScript validator.
- The filter writes the canonical JSON that the Node server wrote, byte for byte, so that a retry keeps its digest across the change.
- The JavaScript contracts remain the SDK's filter. The Node server remains in the repository as a reference only. A test sends the same requests to both on copies of one database and compares responses and stored rows: protocol edge cases and about fourteen thousand mutated events.
- Removing the Node server is left to the owner.

## Not covered

The comparison is a finite corpus, not a proof of equivalence; the Go gateway has had no fuzzing campaign or load measurement. A change to the privacy rules has to be made in both languages, and the comparison fails when they differ on its corpus.
