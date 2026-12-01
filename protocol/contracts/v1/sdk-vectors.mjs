// SDK-002 shared vectors. Inputs and hand-written expectations live here; the
// exact outputs come from the reference contracts. `npm run vectors:sdk` writes
// the files that every SDK reads in its own tests.
import assert from "node:assert/strict";
import { mkdir, writeFile } from "node:fs/promises";
import { pathToFileURL } from "node:url";
import { planDelivery } from "./acknowledgment.mjs";
import { createPrivacyPolicy, filterForPersistence } from "./privacy.mjs";
import { matchRoute } from "./routes.mjs";
import { emptyFlowState, flowStep, maxOpenFlows } from "./flows.mjs";
import { applyRemoteConfig, modules as remoteModules, readRemoteConfig } from "./remote-config.mjs";
import { isSampled, traceparent } from "./traces.mjs";
import { emptySessionState, sessionStep } from "./sessions.mjs";

export const vectorsDirectory = new URL("../../fixtures/v1/sdk/", import.meta.url);
export const canary = "SYNTHETIC_PRIVATE_CANARY";

const uuid = suffix => "00000000-0000-4000-8000-" + String(suffix).padStart(12, "0");
const frame = { function: "demo", line: 12 };

const error = {
  schema_version: "1.0", event_id: uuid(1), event_type: "error.handled", timestamp: "2026-12-01T10:00:00.000Z",
  application: { id: "example.test", release: "1.0", build: "1", platform: "ios", environment: "test" },
  sdk: { name: "synthetic", version: "1.0" },
  payload: { type: "DemoError", message: canary, handled: true, causes: [], frames: [frame] }
};
const log = { ...error, event_type: "log.entry", severity: "info", payload: { category: "app", message: canary } };
const catalog = {
  "application.id": ["example.test"], "application.release": ["1.0"], "application.build": ["1"],
  "application.platform": ["ios"], "application.environment": ["test"],
  "sdk.name": ["synthetic"], "sdk.version": ["1.0"],
  "payload.type": ["DemoError"], "payload.category": ["app"], "payload.frames[].function": ["demo", "café"],
  "payload.frames[].file": ["Demo/Cart.swift"], "payload.frames[].module": ["Demo"],
  "payload.causes[].type": ["CauseError"], "payload.causes[].frames[].function": ["demo"],
  "attributes.phase": ["read"], "attributes.source": ["cache"], "attributes.reason": ["timeout"],
  "breadcrumbs[].name": ["open", "close"], "payload.end_reason": ["timeout"], "payload.screen": ["Cart"]
};

function privacyCases() {
  const cases = [];
  const add = (name, event, kept, options = {}) => cases.push({
    name, family: options.family ?? "error", catalog: options.catalog ?? catalog, event, kept
  });
  const keep = (name, event, options) => add(name, event, true, options);
  const refuse = (name, event, options) => add(name, event, false, options);
  const top = changes => ({ ...error, ...changes });
  const payload = changes => top({ payload: { ...error.payload, ...changes } });
  const without = (object, key) => Object.fromEntries(Object.entries(object).filter(([name]) => name !== key));

  keep("listed values survive", error);
  keep("an empty catalog redacts every label", error, { catalog: {} });
  keep("unlisted and unknown data is removed", top({
    installation_id: uuid(2), device: { hardware_id: canary, gps: canary }, extra: null, user: canary,
    application: { ...error.application, user: canary }, sdk: { ...error.sdk, token: canary },
    attributes: { phase: "read", source: canary, reason: "timeout", email: canary, token: canary },
    breadcrumbs: [{ name: "open", form: canary }, { name: canary }, { message: canary }, { name: 7 }, { name: "close" }],
    payload: {
      ...error.payload, password: canary, headers: { authorization: canary }, type: canary,
      frames: [{ function: canary, file: canary, module: canary, raw: canary, locals: { secret: canary }, line: 3, column: 9 }, { function: "demo", file: "Demo/Cart.swift", module: "Demo" }],
      causes: [{ type: canary, message: canary, frames: [{ file: canary }], context: canary }, { type: "CauseError", frames: [frame] }, { type: "CauseError" }]
    }
  }));
  keep("attributes of another type are dropped", top({ attributes: { phase: 1, source: true, reason: null } }));
  keep("hexadecimal addresses survive, other text does not", payload({ frames: [
    { address: "0x10" }, { address: "0X00000001a2B3c4D5" }, { address: "0x00000000000000001" }, { address: canary }, { address: "0x10\n" }
  ] }));
  keep("catalog matching ignores nothing: spaces", payload({ type: "DemoError ", frames: [{ function: " demo" }] }));
  keep("catalog matching ignores nothing: composed accents", payload({ frames: [{ function: "café" }] }));
  keep("catalog matching ignores nothing: decomposed accents", payload({ frames: [{ function: "cafe\u0301" }] }));
  keep("unhandled exception", { ...payload({ handled: false }), event_type: "error.exception" });
  keep("maximum frame count", payload({ frames: Array.from({ length: 256 }, () => frame) }));
  keep("maximum breadcrumb count", top({ breadcrumbs: Array.from({ length: 100 }, () => ({ name: "open" })) }));
  keep("optional correlation fields", top({
    schema_version: "1.7", event_id: "0000000A-0000-4000-8000-00000000000B", sequence: "18446744073709551615",
    severity: "fatal", session_id: uuid(3), trace_id: "0123456789abcdef0123456789abcdef", span_id: "0123456789abcdef"
  }));
  keep("offset written as +00:00", top({ timestamp: "2026-12-01T10:00:00+00:00" }));
  keep("leap day", top({ timestamp: "2028-02-29T23:59:59.123456789Z" }));
  keep("leap second", top({ timestamp: "2026-12-31T23:59:60Z" }));
  keep("log entry", log, { family: "log" });
  keep("log entry with an unlisted category", { ...log, payload: { category: canary, message: canary, context: canary } }, { family: "log" });

  refuse("unknown type in a known family", top({ event_type: "error.unknown" }));
  refuse("unknown family", top({ event_type: "metrics.value" }));
  refuse("type that is not text", top({ event_type: 7 }));
  refuse("type that is too long", top({ event_type: "error." + "x".repeat(64) }));
  refuse("handled error marked unhandled", payload({ handled: false }));
  refuse("handled written as text", payload({ handled: "true" }));
  for (const key of ["schema_version", "event_id", "timestamp", "application", "sdk", "payload"]) refuse("missing " + key, without(error, key));
  for (const key of ["type", "message", "handled", "frames", "causes"]) refuse("missing payload " + key, top({ payload: without(error.payload, key) }));
  refuse("missing application build", top({ application: without(error.application, "build") }));
  refuse("null optional field", top({ session_id: null }));
  refuse("null message", payload({ message: null }));
  refuse("numeric message", payload({ message: 1 }));
  refuse("payload as text", top({ payload: canary }));
  refuse("payload as a list", top({ payload: [error.payload] }));
  refuse("frames as an object", payload({ frames: {} }));
  refuse("frame without a location", payload({ frames: [{ line: 1 }] }));
  refuse("frame as text", payload({ frames: [canary] }));
  refuse("negative line", payload({ frames: [{ function: "demo", line: -1 }] }));
  refuse("fractional line", payload({ frames: [{ function: "demo", line: 1.5 }] }));
  refuse("line as text", payload({ frames: [{ function: "demo", line: canary }] }));
  refuse("column as an object", payload({ frames: [{ function: "demo", column: {} }] }));
  refuse("too many frames", payload({ frames: Array.from({ length: 257 }, () => frame) }));
  refuse("cause without a type", payload({ causes: [{ message: canary }] }));
  refuse("catalog value that breaks the schema", top({ application: { ...error.application, id: "" } }), { catalog: { ...catalog, "application.id": [""] } });
  refuse("attributes as a list", top({ attributes: [] }));
  refuse("null attributes", top({ attributes: null }));
  refuse("breadcrumbs as an object", top({ breadcrumbs: {} }));
  refuse("breadcrumb as text", top({ breadcrumbs: [canary] }));
  refuse("null breadcrumb", top({ breadcrumbs: [null] }));
  refuse("too many breadcrumbs", top({ breadcrumbs: Array.from({ length: 101 }, () => ({ name: "open" })) }));
  for (const [name, value] of [
    ["unsupported major version", "2.0"], ["padded minor version", "1.01"], ["version with a line break", "1.0\n"]
  ]) refuse(name, top({ schema_version: value }));
  for (const [name, value] of [
    ["identifier with a prefix", "urn:uuid:" + uuid(1)], ["identifier that is not hexadecimal", uuid(1).replace("4000", "400g")],
    ["identifier with a line break", uuid(1) + "\n"], ["identifier as text", canary]
  ]) refuse(name, top({ event_id: value }));
  for (const [name, value] of [
    ["date that does not exist", "2026-02-29T00:00:00Z"], ["thirteenth month", "2026-13-01T00:00:00Z"],
    ["hour out of range", "2026-12-01T24:00:00Z"], ["second out of range", "2026-12-01T12:00:60Z"],
    ["other offset", "2026-12-01T10:00:00+01:00"], ["lowercase separator", "2026-12-01t10:00:00Z"],
    ["empty fraction", "2026-12-01T10:00:00.Z"], ["timestamp with a line break", "2026-12-01T10:00:00Z\n"]
  ]) refuse(name, top({ timestamp: value }));
  refuse("sequence beyond 64 bits", top({ sequence: "18446744073709551616" }));
  refuse("sequence with a leading zero", top({ sequence: "01" }));
  refuse("sequence as a number", top({ sequence: 1 }));
  refuse("unknown severity", top({ severity: "verbose" }));
  refuse("session that is not an identifier", top({ session_id: canary }));
  refuse("zero trace", top({ trace_id: "0".repeat(32) }));
  refuse("uppercase trace", top({ trace_id: "0123456789ABCDEF0123456789ABCDEF" }));
  refuse("short span", top({ span_id: "0123" }));
  refuse("log without severity", without(log, "severity"), { family: "log" });
  refuse("log without a category", { ...log, payload: { message: canary } }, { family: "log" });
  refuse("log without a message", { ...log, payload: { category: "app" } }, { family: "log" });

  const session = (type, body, changes = {}) => ({ ...error, event_type: "session." + type, session_id: uuid(7), payload: body, ...changes });
  const sessions = { family: "session" };
  keep("session start", session("start", { state: "started", user: canary }), sessions);
  for (const state of ["active", "background", "resumed", "unknown"]) keep("heartbeat " + state, session("heartbeat", { state }), sessions);
  for (const state of ["ended", "crashed", "unknown"]) keep("session end " + state, session("end", { state, end_reason: "timeout" }), sessions);
  keep("unlisted end reason", session("end", { state: "ended", end_reason: canary }), sessions);
  refuse("start with another state", session("start", { state: "active" }), sessions);
  refuse("heartbeat that starts", session("heartbeat", { state: "started" }), sessions);
  refuse("end that goes to background", session("end", { state: "background" }), sessions);
  refuse("unknown session state", session("heartbeat", { state: canary }), sessions);
  refuse("session without a state", session("start", {}), sessions);
  refuse("unknown session type", session("pause", { state: "active" }), sessions);
  refuse("session event without a session", without(session("start", { state: "started" }), "session_id"), sessions);
  refuse("empty listed end reason", session("end", { state: "ended", end_reason: "" }), { family: "session", catalog: { ...catalog, "payload.end_reason": [""] } });

  const lifecycle = (type, body) => ({ ...error, event_type: "lifecycle." + type, payload: body });
  const cycle = { family: "lifecycle" };
  keep("foreground", lifecycle("foreground", { transition: "foreground", extra: canary }), cycle);
  keep("background during a session", { ...lifecycle("background", { transition: "background" }), session_id: uuid(7) }, cycle);
  refuse("transition of the other type", lifecycle("foreground", { transition: "background" }), cycle);
  refuse("missing transition", lifecycle("background", {}), cycle);

  const screen = body => ({ ...error, event_type: "navigation.screen", payload: body });
  const navigation = { family: "navigation" };
  keep("listed screen", screen({ screen: "Cart", title: canary }), navigation);
  keep("unlisted screen", screen({ screen: canary }), navigation);
  keep("unlisted long screen", screen({ screen: "x".repeat(300) }), navigation);
  refuse("missing screen", screen({}), navigation);
  refuse("empty listed screen", screen({ screen: "" }), { family: "navigation", catalog: { ...catalog, "payload.screen": [""] } });

  const allDevice = { ...catalog, device: ["os_name", "os_version", "model"] };
  const device = { os_name: "iOS", os_version: "27.2", model: "iPhone18,3" };
  const withDevice = (value, options = { catalog: allDevice }) => [top({ device: value }), options];
  keep("device context is removed by default", ...withDevice(device, {}));
  keep("device context when the catalog allows it", ...withDevice({ ...device, id: canary, name: canary, locale: canary }));
  keep("only the allowed device fields", ...withDevice(device, { catalog: { ...catalog, device: ["os_name"] } }));
  keep("Android device", ...withDevice({ os_name: "Android", os_version: "6.0", model: "Android SDK built for arm64" }));
  keep("model with punctuation", ...withDevice({ model: "moto g(7) power_2+.x-1" }));
  keep("longest model", ...withDevice({ model: "m".repeat(64) }));
  for (const [name, value] of [
    ["unknown system", { os_name: canary }], ["system in another case", { os_name: "ios" }],
    ["version with words", { os_version: "16 beta" }], ["version with a line break", { os_version: "16\n" }],
    ["version with five parts", { os_version: "1.2.3.4.5" }], ["model too long", { model: "m".repeat(65) }],
    ["model with a line break", { model: "Pixel\n" }], ["model with a slash", { model: "a/" + canary }],
    ["model starting with a space", { model: " Pixel" }], ["model with accents", { model: "Pixel é" }],
    ["fields of other types", { os_name: 1, os_version: 16, model: [canary] }], ["null fields", { os_name: null, model: null }],
    ["device as a list", [canary]], ["null device", null]
  ]) keep("device ignored: " + name, ...withDevice(value));

  const crash = (type, body, changes = {}) => ({
    ...error, event_type: "crash." + type, severity: "fatal",
    payload: { category: "native", source: "exit_info", confidence: "high", ...body }, ...changes
  });
  const build = "0123456789abcdef0123456789abcdef01234567";
  const crashCatalog = {
    ...catalog, "payload.category": ["native"], "payload.source": ["exit_info"], "payload.threads[].id": ["main"],
    "payload.threads[].frames[].module": ["libdemo.so"], "payload.threads[].frames[].function": ["demo"],
    "payload.modules[].name": ["libdemo.so"], "payload.modules[].build_id": ["listed-build"]
  };
  const crashes = { family: "crash", catalog: crashCatalog };
  const allBuilds = { family: "crash", catalog: { ...crashCatalog, build_ids: ["hex"] } };
  const thread = { id: "main", frames: [{ module: "libdemo.so", address: "0x1a2b" }] };
  const modules = [{ name: "libdemo.so", build_id: build }];
  for (const type of ["fatal", "native", "anr", "hang", "termination"]) keep("crash " + type, crash(type, { threads: [thread], modules }), crashes);
  keep("crash without threads or modules", crash("hang", {}), crashes);
  keep("empty crash lists", crash("native", { threads: [], modules: [] }), crashes);
  keep("thread without frames", crash("native", { threads: [{ id: "main" }] }), crashes);
  keep("unlisted crash labels and extra data", crash("native", {
    category: canary, source: canary, message: canary, reason: canary,
    threads: [{ id: canary, name: canary, registers: [canary], frames: [{ function: canary, module: canary, file: canary, raw: canary, address: canary }] }],
    modules: [{ name: canary, build_id: canary, path: canary }]
  }), crashes);
  keep("listed build identifier", crash("native", { modules: [{ name: "libdemo.so", build_id: "listed-build" }] }), crashes);
  keep("build identifier by format", crash("native", { threads: [thread], modules }), allBuilds);
  keep("UUID build identifier by format", crash("native", { modules: [{ name: "libdemo.so", build_id: "E2C1B7A4-0B1D-3C4E-9F00-0123456789AB" }] }), allBuilds);
  keep("shortest and longest build identifiers", crash("native", { modules: [{ name: "a", build_id: "0123456789abcdef" }, { name: "b", build_id: "F".repeat(64) }] }), allBuilds);
  for (const [name, value] of [
    ["too short", "0123456789abcde"], ["too long", "a".repeat(65)], ["not hexadecimal", "0123456789abcdeg"],
    ["with a line break", build + "\n"], ["as free text", canary], ["with misplaced dashes", "E2C1B7A40B1D-3C4E-9F00-0123456789AB"]
  ]) keep("build identifier " + name, crash("native", { modules: [{ name: "libdemo.so", build_id: value }] }), allBuilds);
  keep("a build format elsewhere is still a label", crash("native", { modules: [{ name: build }], threads: [{ id: "main", frames: [{ module: build }] }] }), allBuilds);
  refuse("unknown crash type", crash("other", {}), crashes);
  for (const key of ["category", "source", "confidence"]) {
    refuse("crash without " + key, crash("native", { [key]: undefined }), crashes);
  }
  refuse("unknown confidence", crash("native", { confidence: "certain" }), crashes);
  refuse("thread without an identifier", crash("native", { threads: [{ frames: [] }] }), crashes);
  refuse("thread as text", crash("native", { threads: [canary] }), crashes);
  refuse("threads as an object", crash("native", { threads: {} }), crashes);
  refuse("module without a name", crash("native", { modules: [{ build_id: build }] }), allBuilds);
  refuse("numeric build identifier", crash("native", { modules: [{ name: "a", build_id: 1 }] }), allBuilds);
  refuse("crash frame without a location", crash("native", { threads: [{ id: "main", frames: [{ line: 1 }] }] }), crashes);
  refuse("too many crash frames", crash("native", { threads: [{ id: "main", frames: Array.from({ length: 257 }, () => ({ module: "a" })) }] }), crashes);
  refuse("empty listed crash source", crash("native", { source: "" }), { family: "crash", catalog: { ...crashCatalog, "payload.source": [""] } });

  const networkCatalog = { ...catalog, "payload.route": ["/items", "/items/{item}"], "payload.failure_category": ["timeout"] };
  const network = { family: "network", catalog: networkCatalog };
  const request = changes => ({
    ...error, event_type: "network.request", severity: "info",
    payload: { method: "GET", route: "/items/{item}", status_code: 200, duration_ms: 12.5, ...changes }
  });
  const failure = changes => ({
    ...error, event_type: "network.failure", severity: "warning",
    payload: { method: "POST", route: "/items", failure_category: "timeout", duration_ms: 0, ...changes }
  });
  keep("request", request({ request_bytes: 0, response_bytes: 512 }), network);
  keep("failed request", failure({}), network);
  keep("failed request with a status", failure({ status_code: 200 }), network);
  keep("request without content", request({
    body: canary, request_body: canary, response_body: canary, headers: { authorization: canary },
    request_headers: [canary], response_headers: [canary], cookies: canary, url: canary, host: canary
  }), network);
  for (const [name, route] of [
    ["unlisted", "/accounts/" + canary], ["with a private segment", "/items/" + canary], ["on another host", "//" + canary + "/items"],
    ["as an address", "https://" + canary + "/items"], ["with a space", "/items " + canary], ["with a no-break space", "/items\u00a0"],
    ["relative", "items"], ["empty", ""]
  ]) keep("route " + name + " is redacted", request({ route }), network);
  keep("query and fragment are removed before the route is matched", request({ route: "/items?token=" + canary + "#" + canary }), network);
  keep("an unusual method becomes OTHER", request({ method: canary }), network);
  keep("methods are matched as written", request({ method: "get" }), network);
  keep("an unlisted failure category is redacted", failure({ failure_category: canary }), network);
  refuse("unknown network type", { ...request({}), event_type: "network.other" }, network);
  refuse("request without a status", request({ status_code: undefined }), network);
  refuse("failure without a category", failure({ failure_category: undefined }), network);
  for (const key of ["method", "route", "duration_ms"]) refuse("request without " + key, request({ [key]: undefined }), network);
  for (const status of [99, 600, 200.5, "200", -1]) refuse("status " + JSON.stringify(status), request({ status_code: status }), network);
  refuse("negative duration", request({ duration_ms: -1 }), network);
  refuse("duration as text", request({ duration_ms: canary }), network);
  refuse("negative request size", request({ request_bytes: -1 }), network);
  refuse("fractional response size", request({ response_bytes: 0.5 }), network);
  refuse("route as a number", request({ route: 1 }), network);
  refuse("method as a number", request({ method: 1 }), network);

  const performanceCatalog = { ...catalog, "payload.metric": ["startup.cold"], "payload.unit": ["ms"], "payload.method": ["process_to_first_frame"] };
  const performance = { family: "performance", catalog: performanceCatalog };
  const measure = (type, changes = {}) => ({
    ...error, event_type: "performance." + type, severity: "info",
    payload: { metric: "startup.cold", value: 812.5, unit: "ms", method: "process_to_first_frame", period_ms: 812.5, coverage: 1, ...changes }
  });
  for (const type of ["startup", "render", "memory", "cpu"]) keep("measure " + type, measure(type), performance);
  keep("zero and negative values", measure("memory", { value: -1, period_ms: 0, coverage: 0 }), performance);
  keep("unlisted measure labels and extra data", measure("cpu", { metric: canary, unit: canary, method: canary, samples: [canary], thread: canary }), performance);
  refuse("unknown performance type", measure("disk"), performance);
  for (const key of ["metric", "value", "unit", "method", "period_ms", "coverage"]) {
    refuse("measure without " + key, measure("cpu", { [key]: undefined }), performance);
  }
  refuse("value as text", measure("cpu", { value: canary }), performance);
  refuse("negative period", measure("cpu", { period_ms: -1 }), performance);
  refuse("coverage above one", measure("cpu", { coverage: 1.01 }), performance);
  refuse("negative coverage", measure("cpu", { coverage: -0.01 }), performance);
  refuse("empty listed metric", measure("cpu", { metric: "" }), { family: "performance", catalog: { ...performanceCatalog, "payload.metric": [""] } });
  for (const key of ["unit", "method"]) {
    refuse("empty listed " + key, measure("cpu", { [key]: "" }), { family: "performance", catalog: { ...performanceCatalog, ["payload." + key]: [""] } });
  }

  const ids = { trace_id: "0123456789abcdef0123456789abcdef", span_id: "0123456789abcdef" };
  const tracing = { family: "trace", catalog: { ...catalog, "payload.name": ["checkout"] } };
  const span = changes => ({
    ...error, ...ids, event_type: "trace.span", severity: "info",
    payload: { name: "checkout", duration_ms: 12.5, status: "ok", ...changes }
  });
  keep("span", span({ parent_span_id: "fedcba9876543210" }), tracing);
  keep("span without a parent", span({}), tracing);
  for (const status of ["unset", "ok", "error"]) keep("span status " + status, span({ status }), tracing);
  keep("span with an unlisted name and extra data", span({ name: canary, attributes: { secret: canary }, events: [canary] }), tracing);
  keep("zero duration", span({ duration_ms: 0 }), tracing);
  refuse("span without a trace", { ...span({}), trace_id: undefined }, tracing);
  refuse("span without an identifier", { ...span({}), span_id: undefined }, tracing);
  for (const [name, value] of [["upper case", "0123456789ABCDEF"], ["too short", "0123456789abcde"], ["all zeros", "0000000000000000"], ["as a number", 1]]) {
    refuse("span identifier " + name, { ...span({}), span_id: value }, tracing);
    refuse("parent identifier " + name, span({ parent_span_id: value }), tracing);
  }
  refuse("trace identifier of the wrong length", { ...span({}), trace_id: "0123456789abcdef" }, tracing);
  refuse("unknown status", span({ status: "fine" }), tracing);
  refuse("negative span duration", span({ duration_ms: -1 }), tracing);
  refuse("span duration as text", span({ duration_ms: canary }), tracing);
  for (const key of ["name", "duration_ms", "status"]) refuse("span without " + key, span({ [key]: undefined }), tracing);
  refuse("empty listed span name", span({ name: "" }), { family: "trace", catalog: { ...catalog, "payload.name": [""] } });
  refuse("unknown trace type", { ...span({}), event_type: "trace.other" }, tracing);

  const flowCatalog = { ...catalog, "payload.definition": ["onboarding"], "payload.version": ["1"], "payload.step": ["profile"] };
  const flows = { family: "flow", catalog: flowCatalog };
  const flow = (type, changes = {}) => ({
    ...error, event_type: "flow." + type, severity: "info",
    payload: { instance_id: uuid(50), definition: "onboarding", version: "1", ...changes }
  });
  keep("flow start", flow("start"), flows);
  keep("flow step", flow("step", { step: "profile" }), flows);
  keep("flow complete", flow("complete", { step: "profile" }), flows);
  for (const kind of ["explicit", "inferred"]) keep("flow abandon " + kind, flow("abandon", { abandon_kind: kind, step: "profile" }), flows);
  keep("unlisted flow labels and extra data", flow("step", { definition: canary, version: canary, step: canary, user: canary }), flows);
  keep("uppercase instance identifier", flow("start", { instance_id: uuid(50).toUpperCase() }), flows);
  refuse("step without a step", flow("step"), flows);
  refuse("abandon without a kind", flow("abandon"), flows);
  refuse("unknown abandon kind", flow("abandon", { abandon_kind: "forgotten" }), flows);
  for (const key of ["instance_id", "definition", "version"]) refuse("flow without " + key, flow("start", { [key]: undefined }), flows);
  refuse("instance identifier that is not a UUID", flow("start", { instance_id: "x" }), flows);
  refuse("empty listed flow version", flow("start", { version: "" }), { family: "flow", catalog: { ...flowCatalog, "payload.version": [""] } });
  refuse("empty listed flow step", flow("step", { step: "" }), { family: "flow", catalog: { ...flowCatalog, "payload.step": [""] } });
  refuse("unknown flow type", flow("pause"), flows);

  const custom = { family: "custom", catalog: { ...catalog, "payload.name": ["tapped"] } };
  const named = changes => ({ ...error, event_type: "custom.event", payload: { name: "tapped", ...changes } });
  keep("custom event", named({}), custom);
  keep("custom event with an unlisted name and extra data", named({ name: canary, value: canary }), custom);
  refuse("custom event without a name", named({ name: undefined }), custom);
  refuse("custom event with an empty listed name", named({ name: "" }), { family: "custom", catalog: { ...catalog, "payload.name": [""] } });

  const internal = { family: "sdk", catalog: { ...catalog, "payload.name": ["queue.pending"] } };
  const counted = changes => ({ ...error, event_type: "sdk.diagnostic", payload: { name: "queue.pending", value: 12, ...changes } });
  keep("diagnostic counter", counted({}), internal);
  keep("diagnostic counter at zero", counted({ value: 0 }), internal);
  keep("diagnostic counter with an unlisted name and extra data", counted({ name: canary, extra: canary }), internal);
  refuse("diagnostic counter without a value", counted({ value: undefined }), internal);
  refuse("diagnostic counter with a negative value", counted({ value: -1 }), internal);
  refuse("diagnostic counter with a value that is not a number", counted({ value: "12" }), internal);
  refuse("diagnostic counter without a name", counted({ name: undefined }), internal);

  return cases;
}

// `want` names the events of each step as `type` or `type:state:reason`.
function sessionCases() {
  const minute = 60_000;
  const start = Date.parse("2026-12-01T10:00:00Z");
  const id = n => uuid(700 + n);
  const cases = [];
  const add = (name, steps, options = {}) => cases.push({ name, automatic: options.automatic ?? true, timeoutMs: options.timeoutMs ?? 30 * minute, steps });
  const step = (kind, minutes, want = [], n) => ({ input: { kind, now: start + minutes * minute, ...(n ? { id: id(n) } : {}) }, want });
  const started = ["session.start:started", "lifecycle.foreground"];
  const left = ["session.heartbeat:background", "lifecycle.background"];
  const resumed = ["session.heartbeat:resumed", "lifecycle.foreground"];

  add("a first launch starts a session in the foreground", [step("launch", 0), step("foreground", 0, started, 1)]);
  add("repeated transitions change nothing", [step("background", 0), step("foreground", 0, started, 1), step("foreground", 1, [], 2), step("background", 2, left), step("background", 3)]);
  add("a short absence resumes the session", [step("foreground", 0, started, 1), step("background", 1, left), step("foreground", 30.9, resumed, 2)]);
  add("an absence of thirty minutes starts another session", [step("foreground", 0, started, 1), step("background", 1, left), step("foreground", 31, ["session.end:ended:timeout", ...started], 2)]);
  add("activity in the background does not postpone the timeout", [step("foreground", 0, started, 1), step("background", 1, left), step("capture", 25), step("foreground", 31, ["session.end:ended:timeout", ...started], 2)]);
  add("a clock moved back does not end the session", [step("foreground", 60, started, 1), step("background", 61, left), step("foreground", 0, resumed, 2)]);
  add("an interrupted session ends as unknown at its last activity", [step("foreground", 0, started, 1), step("capture", 5), step("launch", 90, ["session.end:unknown:interrupted"]), step("capture", 91)]);
  add("a saved crash ends the session as crashed", [step("foreground", 0, started, 1), step("crash", 2), step("launch", 3, ["session.end:crashed:interrupted"])]);
  add("a capture with an earlier time keeps the last activity", [step("foreground", 10, started, 1), step("capture", 2), step("launch", 20, ["session.end:unknown:interrupted"])]);
  add("a crash or capture without a session is nothing", [step("crash", 0), step("capture", 1), step("end", 2), step("shutdown", 3), step("launch", 4)]);
  add("a session can be started and ended by hand", [step("foreground", 0, started, 1), step("start", 1, ["session.end:ended:manual", "session.start:started"], 2), step("end", 2, ["session.end:ended:manual"]), step("end", 3)]);
  add("the next return starts a session after a manual end", [step("foreground", 0, started, 1), step("end", 1, ["session.end:ended:manual"]), step("background", 2, ["lifecycle.background"]), step("foreground", 3, started, 2)]);
  add("a session started in the background resumes on return", [step("start", 0, ["session.start:started"], 1), step("foreground", 1, resumed, 2)]);
  add("a session started in the background can expire", [step("start", 0, ["session.start:started"], 1), step("foreground", 30, ["session.end:ended:timeout", ...started], 2)]);
  add("shutting down ends the session", [step("foreground", 0, started, 1), step("shutdown", 1, ["session.end:ended:shutdown"])]);
  add("withdrawing consent forgets silently", [step("foreground", 0, started, 1), step("withdraw", 1), step("launch", 2), step("foreground", 2, started, 2)]);
  const manual = { automatic: false };
  add("without automatic sessions only the life cycle is reported", [step("launch", 0), step("foreground", 0, ["lifecycle.foreground"], 1), step("background", 1, ["lifecycle.background"])], manual);
  add("a manual session follows transitions and never expires", [step("start", 0, ["session.start:started"], 1), step("foreground", 1, resumed, 2), step("background", 2, left), step("foreground", 500, resumed, 3)], manual);
  add("a manual session is also found interrupted", [step("start", 0, ["session.start:started"], 1), step("launch", 5, ["session.end:unknown:interrupted"])], manual);
  add("another timeout", [step("foreground", 0, started, 1), step("background", 1, left), step("foreground", 2, ["session.end:ended:timeout", ...started], 2)], { timeoutMs: minute });
  return cases;
}

// Each step's `want` names the events as `type` or `type:kind` for an abandon.
function flowCases() {
  const start = Date.parse("2026-12-01T10:00:00Z");
  const cases = [];
  const add = (name, steps) => cases.push({ name, steps });
  const at = seconds => start + seconds * 1000;
  const flowId = n => uuid(800 + n);
  const begin = (n, seconds, sessionId, want = ["flow.start"]) => ({
    input: { kind: "start", now: at(seconds), id: flowId(n), definition: "onboarding", version: "1", ...(sessionId ? { sessionId } : {}) }, want
  });
  const next = (kind, n, seconds, want, step) => ({ input: { kind, now: at(seconds), id: flowId(n), ...(step ? { step } : {}) }, want });
  const other = (kind, seconds, want, extra = {}) => ({ input: { kind, now: at(seconds), ...extra }, want });
  const s1 = uuid(701), s2 = uuid(702);

  add("a flow runs through its steps and completes", [
    begin(1, 0, s1), next("step", 1, 1, ["flow.step"], "profile"), next("step", 1, 2, ["flow.step"], "avatar"),
    next("complete", 1, 3, ["flow.complete"]), next("complete", 1, 4, [])
  ]);
  add("a step can be repeated, going back", [
    begin(1, 0, s1), next("step", 1, 1, ["flow.step"], "a"), next("step", 1, 2, ["flow.step"], "b"), next("step", 1, 3, ["flow.step"], "a"),
    next("complete", 1, 4, ["flow.complete"])
  ]);
  add("a flow is abandoned by the application", [
    begin(1, 0, s1), next("step", 1, 1, ["flow.step"], "a"), next("abandon", 1, 2, ["flow.abandon:explicit"]), next("abandon", 1, 3, []), next("step", 1, 4, [], "a")
  ]);
  add("an unknown instance is nothing", [next("step", 9, 0, [], "a"), next("complete", 9, 1, []), next("abandon", 9, 2, [])]);
  add("flows run side by side", [
    begin(1, 0, s1), begin(2, 1, s1), next("step", 2, 2, ["flow.step"], "a"), next("complete", 1, 3, ["flow.complete"]), next("abandon", 2, 4, ["flow.abandon:explicit"])
  ]);
  add("the end of a session abandons its flows", [
    begin(1, 0, s1), begin(2, 1, s2), next("step", 1, 2, ["flow.step"], "a"),
    other("sessionEnd", 10, ["flow.abandon:inferred"], { sessionId: s1 }), next("complete", 2, 11, ["flow.complete"])
  ]);
  add("a flow without a session is not ended with one", [begin(1, 0), other("sessionEnd", 5, [], { sessionId: s1 }), next("complete", 1, 6, ["flow.complete"])]);
  add("launching abandons what an earlier run left, at its last activity", [
    begin(1, 0, s1), next("step", 1, 7, ["flow.step"], "a"), begin(2, 3),
    other("launch", 100, ["flow.abandon:inferred", "flow.abandon:inferred"]), other("launch", 101, [])
  ]);
  add("shutting down abandons the rest", [begin(1, 0), begin(2, 1, s1), other("shutdown", 5, ["flow.abandon:inferred", "flow.abandon:inferred"])]);
  add("withdrawing consent forgets the flows silently", [begin(1, 0, s1), other("withdraw", 1, []), next("step", 1, 2, [], "a"), other("launch", 3, [])]);
  add("a flow can begin again after it ends", [begin(1, 0, s1), next("complete", 1, 1, ["flow.complete"]), begin(1, 2, s1)]);
  add("a clock moved back keeps the last activity", [begin(1, 10, s1), next("step", 1, 5, ["flow.step"], "a"), other("launch", 20, ["flow.abandon:inferred"])]);
  add("the number of open flows is limited", [
    ...Array.from({ length: maxOpenFlows }, (_, n) => begin(n + 1, n, s1)),
    begin(maxOpenFlows + 1, maxOpenFlows, s1, []), next("complete", 1, maxOpenFlows + 1, ["flow.complete"]), begin(maxOpenFlows + 1, maxOpenFlows + 2, s1)
  ]);
  return cases;
}

export function flowVectors() {
  return { cases: flowCases().map(({ steps, ...vector }) => {
    let state = emptyFlowState();
    return { ...vector, steps: steps.map(({ input, want }) => {
      const result = flowStep(state, input);
      state = result.state;
      const names = result.events.map(({ event_type, payload }) => payload.abandon_kind ? event_type + ":" + payload.abandon_kind : event_type);
      assert.deepEqual(names, want, "flow expectation: " + vector.name + " at " + input.kind);
      return { input, events: result.events, state, ...(result.refused ? { refused: true } : {}) };
    }) };
  }) };
}

// `kind` is `sampling` or `traceparent`.
function traceCases() {
  const cases = [];
  const sampling = (name, traceId, rate, sampled) => cases.push({ name, kind: "sampling", traceId, rate, sampled });
  const low = digits => "0123456789abcdef0123456789abc".slice(0, 20) + digits;
  // 2^48 is 0x1000000000000, so a rate of a half keeps identifiers below 0x800000000000.
  sampling("a rate of one keeps every trace", low("ffffffffffff"), 1, true);
  sampling("a rate above one keeps every trace", low("ffffffffffff"), 2, true);
  sampling("a rate of zero keeps none", low("000000000000"), 0, false);
  sampling("a negative rate keeps none", low("000000000000"), -0.5, false);
  sampling("a rate that is not a number keeps none", low("000000000000"), null, false);
  sampling("the lowest identifier is kept at any positive rate", low("000000000000"), 0.0000001, true);
  sampling("below the threshold", low("7fffffffffff"), 0.5, true);
  sampling("at the threshold", low("800000000000"), 0.5, false);
  sampling("above the threshold", low("ffffffffffff"), 0.5, false);
  sampling("only the last twelve digits count", "ffffffffffffffffffffffff00000000".slice(0, 20) + "000000000001", 0.5, true);
  sampling("a tenth keeps a low identifier", low("19999999999a"), 0.1, false);
  sampling("a tenth keeps the identifier just below", low("199999999999"), 0.1, true);
  const wrap = (name, traceId, spanId, sampled, text) => cases.push({ name, kind: "traceparent", traceId, spanId, sampled, text });
  wrap("a kept trace", "0123456789abcdef0123456789abcdef", "0123456789abcdef", true, "00-0123456789abcdef0123456789abcdef-0123456789abcdef-01");
  wrap("a dropped trace", "fedcba9876543210fedcba9876543210", "fedcba9876543210", false, "00-fedcba9876543210fedcba9876543210-fedcba9876543210-00");
  return cases;
}

export function traceVectors() {
  const names = { sampling: "trace sampling", traceparent: "traceparent" };
  return { cases: traceCases().map(vector => {
    if (vector.kind === "sampling") {
      assert.equal(isSampled(vector.traceId, vector.rate), vector.sampled, names.sampling + ": " + vector.name);
    } else {
      assert.equal(traceparent(vector.traceId, vector.spanId, vector.sampled), vector.text, names.traceparent + ": " + vector.name);
    }
    return vector;
  }) };
}

// `config` is what the SDK keeps of a document, or null when it ignores it; the
// effective values are those after the application's own settings.
function configCases() {
  const local = { modules: Object.fromEntries(remoteModules.map(name => [name, true])), traceSampleRate: 1, networkEventsPerMinute: 600 };
  const cases = [];
  const doc = (changes = {}) => JSON.stringify({ schema_version: "1.0", version: 3, ...changes });
  const add = (name, text, want, options = {}) => cases.push({
    name, local: options.local ?? local, keptVersion: options.keptVersion ?? 0, text, want
  });
  const everything = Object.fromEntries(remoteModules.map(name => [name, true]));
  const effective = (changes = {}, modules = {}) => ({
    accepted: true, version: 3, modules: { ...everything, ...modules },
    traceSampleRate: 1, networkEventsPerMinute: 600, ...changes
  });
  const ignored = { accepted: false };

  add("a document that restricts nothing", doc(), effective());
  add("modules switched off", doc({ modules: { network: false, hangs: false } }), effective({}, { network: false, hangs: false }));
  add("every module switched off", doc({ modules: Object.fromEntries(remoteModules.map(name => [name, false])) }),
    effective({}, Object.fromEntries(remoteModules.map(name => [name, false]))));
  add("a module cannot be switched on", doc({ modules: { network: true } }), effective({}, { network: false }),
    { local: { ...local, modules: { ...local.modules, network: false } } });
  add("a module the application never asked for stays off", doc(), effective({}, { traces: false }),
    { local: { ...local, modules: { ...local.modules, traces: false } } });
  add("unknown modules are ignored", doc({ modules: { sonar: false, network: false } }), effective({}, { network: false }));
  add("a module value that is not false is ignored", doc({ modules: { network: 0, flows: "no", traces: null, hangs: [] } }), effective());
  add("modules that are not an object are ignored", doc({ modules: ["network"] }), effective());
  add("a lower trace rate", doc({ trace_sample_rate: 0.2 }), effective({ traceSampleRate: 0.2 }));
  add("a trace rate cannot exceed the application's", doc({ trace_sample_rate: 0.9 }), effective({ traceSampleRate: 0.5 }), { local: { ...local, traceSampleRate: 0.5 } });
  add("a trace rate of zero and of one", doc({ trace_sample_rate: 0 }), effective({ traceSampleRate: 0 }));
  add("a trace rate above one is ignored", doc({ trace_sample_rate: 1.5 }), effective());
  add("a negative trace rate is ignored", doc({ trace_sample_rate: -0.1 }), effective());
  add("a trace rate as text is ignored", doc({ trace_sample_rate: "0.1" }), effective());
  add("a lower request limit", doc({ network_events_per_minute: 60 }), effective({ networkEventsPerMinute: 60 }));
  add("a request limit cannot exceed the application's", doc({ network_events_per_minute: 6000 }), effective(), { local: { ...local, networkEventsPerMinute: 600 } });
  add("a request limit out of range is ignored", doc({ network_events_per_minute: 0 }), effective());
  add("a fractional request limit is ignored", doc({ network_events_per_minute: 1.5 }), effective());
  add("a bad field does not spoil the others", doc({ trace_sample_rate: "x", network_events_per_minute: 30, modules: { flows: false } }), effective({ networkEventsPerMinute: 30 }, { flows: false }));
  add("unknown fields are ignored", doc({ destination: "https://elsewhere.test", consent: true, catalog: { "payload.type": ["X"] } }), effective());
  add("a minor version is accepted", JSON.stringify({ schema_version: "1.12", version: 3 }), effective());
  add("another major version is ignored", JSON.stringify({ schema_version: "2.0", version: 3 }), ignored);
  add("a version of the schema as a number is ignored", JSON.stringify({ schema_version: 1, version: 3 }), ignored);
  add("a leading zero in the minor version is ignored", JSON.stringify({ schema_version: "1.01", version: 3 }), ignored);
  add("no version is ignored", JSON.stringify({ schema_version: "1.0" }), ignored);
  for (const version of [0, -1, 1.5, "3", null, 2 ** 31]) add("version " + JSON.stringify(version) + " is ignored", JSON.stringify({ schema_version: "1.0", version }), ignored);
  add("the largest version", JSON.stringify({ schema_version: "1.0", version: 2 ** 31 - 1 }), effective({ version: 2 ** 31 - 1 }));
  add("an older version is ignored", doc({ version: 2 }), ignored, { keptVersion: 3 });
  add("the same version is read again", doc(), effective(), { keptVersion: 3 });
  add("a newer version replaces", doc({ version: 4 }), effective({ version: 4 }), { keptVersion: 3 });
  for (const [name, text] of [
    ["empty", ""], ["not JSON", "{"], ["an array", "[]"], ["null", "null"], ["a number", "3"], ["text", '"x"'],
    ["trailing text", doc() + "x"], ["a repeated key", doc().replace("{", '{"version":4,')], ["a repeated nested key", doc({ modules: { network: false } }).replace('"network":false', '"network":false,"network":false')],
    ["a byte order mark", "\ufeff" + doc()], ["too deep", doc({ deep: JSON.parse("[".repeat(10) + "]".repeat(10)) })]
  ]) add("a document that is " + name + " is ignored", text, ignored);
  add("a document of the largest size", doc({ padding: "x".repeat(16 * 1024 - doc({ padding: "" }).length) }), effective());
  add("a document over the largest size is ignored", doc({ padding: "x".repeat(16 * 1024 - doc({ padding: "" }).length + 1) }), ignored);
  add("the size counts bytes, not characters", doc({ padding: "é".repeat(8 * 1024) }), ignored);
  return cases;
}

export function configVectors() {
  return { cases: configCases().map(({ want, ...vector }) => {
    const config = readRemoteConfig(vector.text, vector.keptVersion);
    assert.equal(config !== null, want.accepted, "config acceptance: " + vector.name);
    if (config) {
      const expected = Object.fromEntries(Object.entries(want).filter(([key]) => key !== "accepted" && key !== "version"));
      assert.equal(config.version, want.version, "config version: " + vector.name);
      assert.deepEqual(applyRemoteConfig(vector.local, config), expected, "config expectation: " + vector.name);
    }
    return { ...vector, want, ...(config ? { effective: applyRemoteConfig(vector.local, config) } : {}) };
  }) };
}

export function sessionVectors() {
  return { cases: sessionCases().map(({ steps, ...vector }) => {
    let state = emptySessionState();
    return { ...vector, steps: steps.map(({ input, want }) => {
      const result = sessionStep(state, input, vector);
      state = result.state;
      const names = result.events.map(({ event_type, payload }) =>
        [event_type, event_type.startsWith("session.") ? payload.state : undefined, payload.end_reason].filter(Boolean).join(":"));
      assert.deepEqual(names, want, "session expectation: " + vector.name + " at " + input.kind);
      return { input, events: result.events, state };
    }) };
  }) };
}

export function privacyVectors() {
  return { cases: privacyCases().map(({ kept, ...vector }) => {
    // Round-trip through JSON so that the vector is exactly what an SDK reads.
    const event = JSON.parse(JSON.stringify(vector.event));
    const expected = filterForPersistence(event, createPrivacyPolicy(vector.catalog));
    assert.equal(expected !== null, kept, "privacy expectation: " + vector.name);
    return { ...vector, event, expected };
  }) };
}

const now = Date.parse("2026-12-01T10:00:00Z");
const week = 7 * 24 * 3600_000;
const envelope = uuid(900);
const entries = (count, queuedAt = now) => Array.from({ length: count }, (_, index) => ({ event_id: uuid(index + 1), queuedAt }));
const accepted = n => ({ event_id: uuid(n), status: "accepted", durable: true });
const ackText = (results, header = {}) => JSON.stringify({ envelope_id: envelope, results, ...header });

// `want` lists, per snapshot entry, the action and its code when it has one.
function deliveryCases() {
  const cases = [];
  const add = (name, want, { list = entries(1), envelopeId = envelope, response, attempt = 0, at = now, random = 1 } = {}) =>
    cases.push({ name, snapshot: { envelopeId, entries: list }, response: response ?? null, attempt, now: at, random, want });
  const ok = (body, extra = {}) => ({ status: 200, body, ...extra });
  const status = (code, retryAfter) => ({ status: code, body: "", ...(retryAfter === undefined ? {} : { retryAfter }) });
  const retried = (name, body) => add(name, ["retry"], { response: ok(body) });

  add("mixed rows are applied by identifier", ["ack:accepted", "ack:duplicate", "loss:invalid_event", "retry", "retry"], {
    list: entries(5),
    response: ok(ackText([
      { event_id: uuid(3), status: "rejected_permanent", code: "invalid_event" }, accepted(1),
      { event_id: uuid(4), status: "retryable" }, { event_id: uuid(2), status: "duplicate", durable: true }
    ]))
  });
  add("every permanent code", ["loss:id_conflict", "loss:invalid_event", "loss:oversize"], {
    list: entries(3),
    response: ok(ackText(["id_conflict", "invalid_event", "oversize"].map((code, i) => ({ event_id: uuid(i + 1), status: "rejected_permanent", code }))))
  });
  add("unknown header fields are allowed", ["ack:accepted"], { response: ok(ackText([accepted(1)], { server: "x" })) });
  add("surrounding whitespace and escapes", ["ack:accepted"], { response: ok(" \r\n\t" + ackText([accepted(1)]).replace("accepted", "accept\\u0065d") + "\n") });
  add("unpaired surrogate in an ignored value", ["ack:accepted"], { response: ok(ackText([accepted(1)]).slice(0, -1) + ",\"note\":\"\\ud800\"}") });
  add("ten levels of nesting", ["ack:accepted"], { response: ok(ackText([accepted(1)]).slice(0, -1) + ",\"note\":" + "[".repeat(9) + "]".repeat(9) + "}") });
  add("body of exactly 64 KiB", ["ack:accepted"], { response: ok(ackText([accepted(1)]), { pad: 64 * 1024 - ackText([accepted(1)]).length }) });
  add("rows outside the snapshot have no effect", ["ack:accepted"], { response: ok(ackText([accepted(2), accepted(1)])) });
  add("invalid rows do not affect valid ones", ["ack:accepted", "retry"], { list: entries(2), response: ok(ackText([null, 7, "x", {}, { event_id: 5 }, accepted(1)])) });

  for (const [name, row] of [
    ["accepted without durability", { event_id: uuid(1), status: "accepted" }],
    ["accepted with durability false", { event_id: uuid(1), status: "accepted", durable: false }],
    ["accepted with a code", { ...accepted(1), code: "oversize" }],
    ["unknown row field", { ...accepted(1), note: "x" }],
    ["unknown status", { event_id: uuid(1), status: "stored", durable: true }],
    ["row without a status", { event_id: uuid(1), durable: true }],
    ["rejection without a code", { event_id: uuid(1), status: "rejected_permanent" }],
    ["rejection with an unknown code", { event_id: uuid(1), status: "rejected_permanent", code: "quota" }],
    ["rejection marked durable", { event_id: uuid(1), status: "rejected_permanent", code: "oversize", durable: true }],
    ["retryable row", { event_id: uuid(1), status: "retryable" }],
    ["retryable row marked durable", { event_id: uuid(1), status: "retryable", durable: true }],
    ["row for another identifier", accepted(2)]
  ]) retried(name, ackText([row]));

  retried("repeated identical rows", ackText([accepted(1), accepted(1)]));
  retried("repeated rows, the first invalid", ackText([{ event_id: uuid(1), status: "x" }, accepted(1)]));
  retried("three rows for one identifier", ackText([accepted(1), accepted(1), accepted(1)]));
  add("identifier in another case", ["retry"], {
    list: [{ event_id: "0000000a-0000-4000-8000-00000000000b", queuedAt: now }],
    response: ok(ackText([{ event_id: "0000000A-0000-4000-8000-00000000000B", status: "accepted", durable: true }]))
  });
  retried("another envelope", JSON.stringify({ envelope_id: uuid(901), results: [accepted(1)] }));
  retried("missing envelope", JSON.stringify({ results: [accepted(1)] }));
  retried("missing results", JSON.stringify({ envelope_id: envelope }));
  retried("results as an object", JSON.stringify({ envelope_id: envelope, results: {} }));
  retried("too many rows", ackText(Array.from({ length: 101 }, (_, i) => accepted(i + 1))));
  retried("list instead of an object", JSON.stringify([ackText([accepted(1)])]));
  retried("empty body", "");
  retried("truncated body", ackText([accepted(1)]).slice(0, -2));
  retried("trailing text", ackText([accepted(1)]) + "x");
  retried("byte order mark", String.fromCharCode(0xfeff) + ackText([accepted(1)]));
  retried("duplicate header key", ackText([accepted(1)]).replace("{", "{\"envelope_id\":\"" + envelope + "\","));
  retried("duplicate key written with an escape", ackText([accepted(1)]).replace("{", "{\"envelope\\u005fid\":\"" + envelope + "\","));
  retried("duplicate row key", ackText([accepted(1)]).replace("\"durable\":true", "\"durable\":true,\"durable\":true"));
  retried("unpaired surrogate in a key", ackText([accepted(1)]).slice(0, -1) + ",\"\\ud800\":1}");
  retried("number out of range", ackText([accepted(1)]).slice(0, -1) + ",\"note\":1e999}");
  retried("leading zero", ackText([accepted(1)]).slice(0, -1) + ",\"note\":01}");
  retried("raw control character", ackText([accepted(1)]).slice(0, -1) + ",\"note\":\"\t\"}");
  retried("trailing comma", ackText([accepted(1)]).slice(0, -1) + ",}");
  retried("eleven levels of nesting", ackText([accepted(1)]).slice(0, -1) + ",\"note\":" + "[".repeat(10) + "]".repeat(10) + "}");
  add("body over 64 KiB", ["retry"], { response: ok(ackText([accepted(1)]), { pad: 64 * 1024 - ackText([accepted(1)]).length + 1 }) });

  add("network failure", ["retry", "retry"], { list: entries(2) });
  for (const code of [400, 422]) add("status " + code, ["isolate", "isolate"], { list: entries(2), response: status(code) });
  for (const code of [401, 403]) add("status " + code, ["suspend_key"], { response: status(code) });
  add("status 413 splits a batch", ["split", "split", "split"], { list: entries(3), response: status(413) });
  add("status 413 on one event", ["loss:oversize"], { response: status(413) });
  add("status 415", ["check_encoding"], { response: status(415) });
  for (const code of [429, 500, 502, 503, 504, 599]) add("status " + code, ["retry"], { response: status(code) });
  for (const code of [201, 204, 301, 302, 404, 600]) add("status " + code, ["hold"], { response: status(code) });
  add("an acknowledgment body outside 200 is ignored", ["retry"], { response: { status: 503, body: ackText([accepted(1)]) } });

  for (const [attempt, random] of [[0, 0], [0, 1], [0, 0.3], [1, 0.5], [7, 0.999], [8, 1], [9, 0], [1000, 1]]) {
    add("backoff at attempt " + attempt + " with sample " + random, ["retry"], { attempt, random });
  }
  for (const [name, header, code = 429] of [
    ["longer than the backoff", "120"], ["shorter than the backoff", "1"], ["with spaces", "  120 "],
    ["beyond the backoff cap", "3600", 503], ["as a date", "Tue, 01 Dec 2026 10:05:00 GMT", 503],
    ["as a past date", "Tue, 01 Dec 2026 09:00:00 GMT"], ["with a wrong weekday", "Mon, 01 Dec 2026 10:05:00 GMT"],
    ["with an impossible date", "Tue, 31 Nov 2026 10:05:00 GMT"], ["in another date format", "2026-12-01T10:05:00Z"],
    ["negative", "-5"], ["fractional", "1.5"], ["as text", "soon"], ["empty", ""], ["ignored on another status", "120", 500]
  ]) add("Retry-After " + name, ["retry"], { response: status(code, header) });
  for (const [name, header] of [["beyond retention", "604800"], ["with too many digits", "9".repeat(30)]]) {
    add("Retry-After " + name, ["await_expiry"], { response: status(429, header) });
  }

  const old = entries(1, now - week);
  for (const code of [400, 401, 413, 415, 429, 302]) add("expired entry at status " + code, [code === 413 ? "loss:oversize" : "loss:retention_expired"], { list: old, response: status(code) });
  add("expired entry offline", ["loss:retention_expired"], { list: old });
  add("acknowledgment wins over expiry", ["ack:accepted"], { list: old, response: ok(ackText([accepted(1)])) });
  add("retry scheduled past expiry", ["await_expiry"], { list: entries(1, now - week + 1000) });
  add("retry just before expiry", ["retry"], { list: entries(1, now - week + 2001) });
  add("retry exactly at expiry", ["await_expiry"], { list: entries(1, now - week + 2000) });
  add("repeated entry in the snapshot", ["isolate", "isolate"], { list: [...entries(1), ...entries(1)], response: ok(ackText([accepted(1)])) });

  const invalid = (name, options) => add(name, "invalid_snapshot", options);
  invalid("envelope that is not an identifier", { envelopeId: "x" });
  invalid("empty snapshot", { list: [] });
  invalid("oversized snapshot", { list: entries(101) });
  invalid("entry that is not an identifier", { list: [{ event_id: "x", queuedAt: now }] });
  invalid("negative attempt", { attempt: -1 });
  add("jitter above one", "invalid_jitter", { random: 1.5 });
  add("negative jitter", "invalid_jitter", { random: -0.1 });

  return cases;
}

export function deliveryVectors() {
  return { cases: deliveryCases().map(({ want, ...vector }) => {
    const { response } = vector;
    const input = response ? {
      status: response.status, retryAfter: response.retryAfter,
      body: new TextEncoder().encode(response.body + " ".repeat(response.pad ?? 0))
    } : {};
    let plan;
    try {
      plan = planDelivery(vector.snapshot, input, { attempt: vector.attempt, now: vector.now, random: () => vector.random });
    } catch (failure) {
      assert.equal(failure.message, want, "delivery expectation: " + vector.name);
      return { ...vector, error: failure.message };
    }
    const actions = plan.decisions.map(({ action, code }) => code ? action + ":" + code : action);
    assert.deepEqual(actions, want, "delivery expectation: " + vector.name);
    return { ...vector, expected: plan };
  }) };
}

// `route` is the template a request to `path` is recorded under.
function routeCases() {
  const cases = [];
  const add = (name, templates, path, route = "/[redacted]") => cases.push({ name, templates, path, route });
  const shop = ["/", "/items", "/items/{item}", "/items/new", "/items/{item}/parts/{part}", "/{section}/new", "/search/"];
  add("a fixed path", shop, "/items", "/items");
  add("a parameter", shop, "/items/42", "/items/{item}");
  add("two parameters", shop, "/items/42/parts/a-b.c", "/items/{item}/parts/{part}");
  add("fixed text wins over a parameter", shop, "/items/new", "/items/new");
  add("the first difference decides", ["/{a}/x", "/y/{b}"], "/y/x", "/y/{b}");
  add("a leading parameter", shop, "/orders/new", "/{section}/new");
  add("the root", shop, "/", "/");
  add("an empty path is the root", shop, "", "/");
  add("only a query", shop, "?token=" + canary, "/");
  add("the query is ignored", shop, "/items/42?token=" + canary, "/items/{item}");
  add("the fragment is ignored", shop, "/items#" + canary, "/items");
  add("a query holding slashes", shop, "/items?next=/a/b", "/items");
  add("a trailing slash counts", shop, "/items/", "/[redacted]");
  add("a declared trailing slash", shop, "/search/", "/search/");
  add("a missing trailing slash", shop, "/search", "/[redacted]");
  add("a parameter is never empty", shop, "/items//parts/1");
  add("another number of segments", shop, "/items/42/parts");
  add("an undeclared path", shop, "/accounts/" + canary);
  add("case counts", shop, "/Items");
  add("encoded text stays encoded", ["/a%20b", "/{x}"], "/a%20b", "/a%20b");
  add("an encoded slash does not split", ["/{x}"], "/a%2Fb", "/{x}");
  add("another encoding is another text", ["/a%2fb"], "/a%2Fb");
  add("composed accents", ["/café"], "/café", "/café");
  add("decomposed accents are other text", ["/café"], "/cafe\u0301");
  add("the order of the list does not matter", ["/items/{b}", "/items/{a}"], "/items/1", "/items/{a}");
  add("braces within a segment are text", ["/v{n}"], "/v2");
  add("empty braces are text", ["/{}"], "/anything");
  add("a path written like a template", shop, "/items/{item}", "/items/{item}");
  add("no templates", [], "/items");
  add("a template with a query is ignored", ["/items?x=1"], "/items");
  add("a template without a leading slash is ignored", ["items"], "/items");
  add("a template naming a host is ignored", ["//host/items"], "//host/items");
  add("a template with a space is ignored", ["/a b"], "/a b");
  return cases;
}

export function routeVectors() {
  return { cases: routeCases().map(({ route, ...vector }) => {
    assert.equal(matchRoute(vector.templates, vector.path), route, "route expectation: " + vector.name);
    return { ...vector, route };
  }) };
}

export const vectorFiles = Object.freeze({
  "privacy.json": privacyVectors, "delivery.json": deliveryVectors, "sessions.json": sessionVectors, "routes.json": routeVectors,
  "flows.json": flowVectors, "traces.json": traceVectors, "remote-config.json": configVectors
});

// One case per line keeps reviews readable.
export const serialize = ({ cases }) => "{\"cases\":[\n" + cases.map(vector => JSON.stringify(vector)).join(",\n") + "\n]}\n";

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  await mkdir(vectorsDirectory, { recursive: true });
  for (const [name, build] of Object.entries(vectorFiles)) {
    await writeFile(new URL(name, vectorsDirectory), serialize(build()));
  }
}
