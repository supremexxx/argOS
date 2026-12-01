# 0010. Swift queue, delivery pauses and error reports

Status: accepted (owner), 2026-12-01. Taken while building the second block of lot 04, then confirmed by the owner.

## Decision

- The queue is a SQLite database, using the library of the system. Removals and loss counts commit together, deleted content is overwritten, and the files are excluded from backups.
- One queue exists for each server origin, application ID and environment. A rotated key resumes the same queue. An application moved to another project of the same server must withdraw consent first, or its waiting events reach the new project.
- A withdrawal of consent is recorded on disk before the deletion, and nothing is written or sent until the deletion succeeds.
- After a network failure, a 429 or a 5xx answer, a flush ends. After 429 or 503, nothing is sent before the scheduled retry, including events that never failed.
- A Swift error reports its type, the types of its underlying errors and the place that captured it. Swift errors carry no stack, and no stack is taken at the capture.
- A frame of an uncaught Objective-C exception holds the module name and the return address minus the load address of the module. Addresses do not change error grouping.

## Consequences

- Two clients of one destination in one process are refused. Application extensions have their own queue in their own container.
- The offsets cannot be symbolicated yet: error payloads have no field for the identity of a module. INT-004 needs one, or errors need the module list of crash reports.
- Frames whose module is not listed in the catalog are redacted but still count in the grouping signature, so reports whose system frames differ between OS versions can form separate incidents.
- Swift traps, signals and hangs are not captured; SDK-005 and SDK-006 cover them.
