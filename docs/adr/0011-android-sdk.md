# 0011. Android SDK structure and error reports

Status: accepted (owner), 2026-12-01. Taken while building the third block of lot 04. The owner chose the points marked so beforehand and confirmed the others afterwards.

## Decision

- Android error reports carry the whole stack of the exception and of its causes (owner). The declaring class is the module of a frame, next to its method, file and line. A report keeps at most 256 frames, and 32 for each of eight causes, so that it fits in one event.
- The package name `test.argos.sdk` is provisional until the name and domain are decided (owner).
- Device tests run on Android 6 and Android 16 emulators (owner). The library compiles against Android 17, whose emulator image needs a newer emulator than the one installed.
- The SDK is one Android library module. Its plain Kotlin code is tested on the build machine, and Android lint checks every call against API 23; a separate JVM module would escape that check.
- It follows ADR 0010: the platform's SQLite, one queue for each destination, the same delivery pauses.
- Delivery runs on one thread of the SDK, and `flush` returns a `java.util.concurrent.Future`, which Java and Kotlin callers both use without a further dependency.

## Consequences

- Class and method names are what the catalog lists. R8 renames them, so an obfuscated release shows redacted frames until symbolication (INT-003) exists.
- An application with several processes shares one queue between them, relying on server deduplication.
- The instrumented tests cannot run through the Android Gradle task on Android 6.
- The iOS end-to-end test still holds its own copy of the scenarios; moving it to the shared module needs an iOS run.
