// The part of `protocol/schemas/v1/telemetry-envelope.schema.json` that applies
// to a filtered event of an implemented family. The filter has already fixed which fields
// exist; this checks their presence, types and formats.

enum EventSchema {
    private static let sessionStates: [String: Set<String>] = [
        "session.start": ["started"], "session.heartbeat": ["active", "background", "resumed", "unknown"],
        "session.end": ["ended", "crashed", "unknown"]
    ]
    private static let types = crashes.union([
        "error.exception", "error.handled", "log.entry", "session.start", "session.heartbeat", "session.end",
        "lifecycle.foreground", "lifecycle.background", "navigation.screen", "network.request", "network.failure",
        "trace.span", "flow.start", "flow.step", "flow.complete", "flow.abandon", "custom.event", "sdk.diagnostic"
    ] + measures)
    private static let measures = ["startup", "render", "memory", "cpu"].map { "performance." + $0 }
    private static let crashes: Set<String> = [
        "crash.fatal", "crash.native", "crash.anr", "crash.hang", "crash.termination"
    ]
    private static let confidences = ["low", "medium", "high"]
    private static let severities: Set<String> = ["debug", "info", "warning", "error", "fatal"]

    static func accepts(_ event: JSONObject) -> Bool {
        guard let type = event["event_type"]?.string, types.contains(where: type.isExactly),
              text(event["schema_version"], Formats.isVersion),
              text(event["event_id"], Formats.isUUID),
              text(event["timestamp"], Formats.isUTCTimestamp),
              optional(event["sequence"], { text($0, Formats.isUInt64) }),
              optional(event["severity"], { text($0) { value in severities.contains(where: value.isExactly) } }),
              optional(event["session_id"], { text($0, Formats.isUUID) }),
              optional(event["trace_id"], { text($0) { Formats.isTraceID($0, length: 32) } }),
              optional(event["span_id"], { text($0) { Formats.isTraceID($0, length: 16) } }),
              named(event["application"], ["id", "release", "build", "platform", "environment"]),
              named(event["sdk"], ["name", "version"]),
              let payload = event["payload"]?.object else { return false }
        if type == "log.entry" {
            return event["severity"] != nil && text(payload["message"]) && text(payload["category"], isName)
        }
        if let states = sessionStates[type] {
            return event["session_id"] != nil && text(payload["state"]) { state in states.contains(where: state.isExactly) }
                && optional(payload["end_reason"], nonEmpty)
        }
        if type.hasPrefix("lifecycle.") {
            return text(payload["transition"]) { $0.isExactly(String(type.dropFirst("lifecycle.".count))) }
        }
        if type == "navigation.screen" { return text(payload["screen"], isName) }
        if crashes.contains(where: type.isExactly) { return crash(payload) }
        if type == "trace.span" { return span(event, payload) }
        if type.hasPrefix("flow.") { return flow(payload, type: String(type.dropFirst("flow.".count))) }
        if type == "custom.event" { return text(payload["name"], isName) }
        if type == "sdk.diagnostic" { return text(payload["name"], isName) && number(payload["value"]) { $0 >= 0 } }
        if type.hasPrefix("network.") { return network(payload, answered: type == "network.request") }
        if type.hasPrefix("performance.") { return measure(payload) }
        return error(payload, handled: type == "error.handled")
    }

    private static func network(_ payload: JSONObject, answered: Bool) -> Bool {
        let required = answered ? "status_code" : "failure_category"
        return payload[required] != nil
            && text(payload["method"]) { !$0.isEmpty && $0.utf8.allSatisfy { (0x41...0x5A).contains($0) } }
            && text(payload["route"], Routes.isRoute)
            && number(payload["duration_ms"]) { $0 >= 0 }
            && optional(payload["status_code"], { number($0) { $0 >= 100 && $0 <= 599 && $0 == $0.rounded() } })
            && optional(payload["failure_category"], { nonEmpty($0) })
            && optional(payload["request_bytes"], isIndex)
            && optional(payload["response_bytes"], isIndex)
    }

    private static func span(_ event: JSONObject, _ payload: JSONObject) -> Bool {
        event["trace_id"] != nil && event["span_id"] != nil && text(payload["name"], isName)
            && number(payload["duration_ms"]) { $0 >= 0 }
            && text(payload["status"]) { value in ["unset", "ok", "error"].contains(where: value.isExactly) }
            && optional(payload["parent_span_id"], { text($0) { Formats.isTraceID($0, length: 16) } })
    }

    private static func flow(_ payload: JSONObject, type: String) -> Bool {
        text(payload["instance_id"], Formats.isUUID) && text(payload["definition"], isName) && nonEmpty(payload["version"])
            && optional(payload["step"], { text($0, isName) })
            && optional(payload["abandon_kind"], { text($0) { value in ["explicit", "inferred"].contains(where: value.isExactly) } })
            && (type != "step" || payload["step"] != nil) && (type != "abandon" || payload["abandon_kind"] != nil)
    }

    private static func measure(_ payload: JSONObject) -> Bool {
        text(payload["metric"], isName) && number(payload["value"]) && nonEmpty(payload["unit"]) && nonEmpty(payload["method"])
            && number(payload["period_ms"]) { $0 >= 0 }
            && number(payload["coverage"]) { $0 >= 0 && $0 <= 1 }
    }

    private static func number(_ value: JSONValue?, _ check: (Double) -> Bool = { _ in true }) -> Bool {
        guard case .number(let number)? = value else { return false }
        return check(number)
    }

    private static func crash(_ payload: JSONObject) -> Bool {
        nonEmpty(payload["category"]) && nonEmpty(payload["source"])
            && text(payload["confidence"]) { value in confidences.contains(where: value.isExactly) }
            && optional(payload["threads"]) { threads in
                threads.array?.allSatisfy { thread in
                    guard let thread = thread.object else { return false }
                    return nonEmpty(thread["id"]) && optional(thread["frames"], frames)
                } == true
            }
            && optional(payload["modules"]) { modules in
                modules.array?.allSatisfy { module in
                    guard let module = module.object else { return false }
                    return nonEmpty(module["name"]) && optional(module["build_id"], { nonEmpty($0) })
                } == true
            }
    }

    private static func error(_ payload: JSONObject, handled: Bool) -> Bool {
        guard nonEmpty(payload["type"]), text(payload["message"]), case .bool(let marked)? = payload["handled"],
              !handled || marked, frames(payload["frames"]), let causes = payload["causes"]?.array else { return false }
        return causes.allSatisfy { cause in
            guard let cause = cause.object else { return false }
            return nonEmpty(cause["type"]) && optional(cause["message"], { text($0) }) && optional(cause["frames"], frames)
        }
    }

    private static func frames(_ value: JSONValue?) -> Bool {
        guard let frames = value?.array, frames.count <= 256 else { return false }
        return frames.allSatisfy { frame in
            guard let frame = frame.object else { return false }
            let locations = ["function", "file", "module", "address", "raw"]
            return locations.contains { frame[$0] != nil }
                && locations.allSatisfy { optional(frame[$0], nonEmpty) }
                && ["line", "column"].allSatisfy { optional(frame[$0], isIndex) }
        }
    }

    /// A logical name of at most 128 bytes.
    private static func isName(_ value: String) -> Bool { !value.isEmpty && value.utf8.count <= 128 }

    private static func isIndex(_ value: JSONValue) -> Bool {
        guard case .number(let number) = value else { return false }
        return number >= 0 && number == number.rounded()
    }

    private static func named(_ value: JSONValue?, _ keys: [String]) -> Bool {
        guard let object = value?.object else { return false }
        return keys.allSatisfy { nonEmpty(object[$0]) }
    }

    private static func text(_ value: JSONValue?, _ check: (String) -> Bool = { _ in true }) -> Bool {
        value?.string.map(check) ?? false
    }

    private static func nonEmpty(_ value: JSONValue?) -> Bool { text(value) { !$0.isEmpty } }

    private static func optional(_ value: JSONValue?, _ check: (JSONValue) -> Bool) -> Bool {
        value.map(check) ?? true
    }
}
