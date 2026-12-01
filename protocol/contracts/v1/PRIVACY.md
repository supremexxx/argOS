# Pre-persistence privacy contract

FND-004 provides a Node reference for the two write boundaries in TPS-001 and the design's PrivacyPolicy contract. The application supplies a queue or storage adapter to each entry point.

- SDK: `enqueueSdkEvent(event, { localConsent, remoteEnabled, policy, enqueue })` checks current local consent before accessing capture data. Pass the current setting at each capture. A remote setting can disable collection. Only a new, filtered, schema-valid event reaches `enqueue`.
- Server: `persistServerBatch(bytes, { encoding, policy, persist })` decodes once, validates the whole batch and individual events, then applies a policy selected by the server for the resolved project. An event with malformed or forbidden wire fields is rejected. Valid neighboring events can still reach `persist`. Client configuration and client claims of prior filtering have no effect.

The proposed default keeps protocol-required correlation IDs, timestamps, enum values and typed measurements. SDKs must generate opaque correlation IDs. UUID syntax alone cannot establish an identifier's origin. Optional installation and device data are omitted. Free-form messages and raw stack text are replaced with a fixed marker. Frame order and numeric locations survive. Unknown fields, form data, HTTP content, headers and cookies are discarded. Only logical routes registered by the integration survive; on capture, query strings and fragments are removed before matching.

Use `createPrivacyPolicy` with a trusted vocabulary of static build metadata, route templates and labels. Each list holds at most 100 strings of up to 128 UTF-8 bytes. Match whole values at the declared path. For example:

```js
const policy = createPrivacyPolicy({
  "application.id": ["example.test"],
  "payload.route": ["/items/{item}"],
  "payload.frames[].function": ["loadItems"],
  "attributes.phase": ["read", "write"],
  "breadcrumbs[].name": ["open", "close"]
});
```

The vocabulary forms part of the trusted configuration. Populate it from reviewed constants; learning labels from telemetry would defeat the filter. Optional attributes are limited to approved values of `phase`, `source` and `reason`. Approved breadcrumb names retain order. Free-form breadcrumb context is discarded. Both sinks receive detached data. Validation diagnostics omit input values and dynamic field names. A sink failure stops processing with a fixed error; earlier successful writes may exist. Durable acknowledgment and retry deduplication belong to the storage implementation.

## Device context

Device data is removed unless the catalog lists fields under `device`: any of `os_name`, `os_version` and `model`. This entry names fields rather than values, because versions and models form open sets. A listed field is kept only in its format, and is otherwise left out without refusing the event:

| Field | Format |
|---|---|
| `os_name` | `Android`, `iOS`, `iPadOS`, `macOS`, `tvOS`, `visionOS` or `watchOS` |
| `os_version` | One to four numbers separated by dots, the first of at most four digits and the others of at most six |
| `model` | 1 to 64 ASCII letters, digits, spaces and `,._()+-`, starting with a letter or digit |

Every other device field is removed. The model is text chosen by the manufacturer; a client that lies can put 64 such characters there, so enable it only for projects that want it.

## Build identifiers

A crash report names the build of each module, which symbolication needs and which changes with every version. They are redacted like any label unless the catalog holds `"build_ids": ["hex"]`, its only accepted value. A `payload.modules[].build_id` is then also kept when it is a UUID or 16 to 64 hexadecimal digits. Module names, functions and files stay listed by value. A client that lies can put 32 bytes of its choice there, so enable it only for projects that want it.

## Native ingestion configuration

The ingestion server applies the redact-everything default unless `ARGOS_PRIVACY_CATALOG` names a UTF-8 JSON file. The file maps a lowercase project UUID to the same catalog object that `createPrivacyPolicy` accepts:

```json
{
  "00000000-0000-4000-8000-000000000002": {
    "application.id": ["example.test"],
    "sdk.name": ["synthetic"],
    "payload.type": ["ExampleError"],
    "payload.frames[].function": ["loadItems"]
  }
}
```

`catalogPaths` in `privacy.mjs` lists the accepted field paths. Free-form messages and raw stack text cannot be listed. The server reads the file once at startup and refuses to start on an unreadable file, a malformed entry or an unknown path. Restart it after a change. Replicas serving one project need the same file.

Error grouping compares filtered values. Errors that differ only in unlisted type, frame or cause values share an incident, so list the values that must separate incidents, within the limit of 100 per path. Without a catalog, errors whose frames and causes have the same shape share one incident. A crash report with no listed function or file in its first thread is grouped by the offsets in the modules whose name is listed under `payload.modules[].name` and `payload.threads[].frames[].module` and whose build identifier is kept; without any, it gets an incident of its own.

A catalog change applies to events received afterwards. Stored events and their grouping are unchanged. The deduplication digest covers filtered content, so a retry that crosses a change to one of its values returns `id_conflict` and the stored original is kept.

## Verification

The conformance tests inspect the serialized bytes written to a temporary file, including when a sender bypasses SDK filtering. Native queue purge after consent withdrawal, trusted ID generation, artifact filtering and database integration are separate runtime work.
