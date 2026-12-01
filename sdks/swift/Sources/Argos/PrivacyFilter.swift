// Port of `protocol/contracts/v1/privacy.mjs`, checked against the shared
// vectors. Only the paths described here may reach storage. The error, crash,
// log, session, lifecycle, navigation, network, performance, trace, flow and
// custom families are implemented; every other family is refused.

enum PrivacyFilter {
    static let marker = "[redacted]"
    static let eventBytes = 256 * 1024
    static let nodeLimit = 256 * 1024

    private indirect enum Rule: Sendable {
        /// A field with a constrained type, checked again on the output.
        case checked
        /// Free text kept only when the catalog lists it.
        case label
        /// Free text that is always replaced.
        case hidden
        case address
        /// A known method, or `OTHER`.
        case method
        /// A listed route, without query or fragment.
        case route
        case list(Rule)
        case object([(String, Rule)])
    }

    private static let frame = Rule.object([
        ("function", .label), ("file", .label), ("module", .label), ("address", .address), ("raw", .hidden),
        ("line", .checked), ("column", .checked)
    ])
    private static let error = Rule.object([
        ("type", .label), ("message", .hidden), ("handled", .checked), ("frames", .list(frame)),
        ("causes", .list(.object([("type", .label), ("message", .hidden), ("frames", .list(frame))])))
    ])
    private static let crash = Rule.object([
        ("category", .label), ("source", .label), ("confidence", .checked),
        ("threads", .list(.object([("id", .label), ("frames", .list(frame))]))),
        ("modules", .list(.object([("name", .label), ("build_id", .label)])))
    ])
    private static let buildIDPath = "payload.modules[].build_id"
    private static let methods = ["GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "TRACE", "CONNECT"]
    private static let network = Rule.object([
        ("method", .method), ("route", .route), ("duration_ms", .checked), ("status_code", .checked), ("failure_category", .label),
        ("request_bytes", .checked), ("response_bytes", .checked)
    ])
    private static let performance = Rule.object([
        ("metric", .label), ("value", .checked), ("unit", .label), ("method", .label), ("period_ms", .checked),
        ("coverage", .checked)
    ])
    private static let families: [String: Rule] = [
        "error": error,
        "crash": crash,
        "log": .object([("category", .label), ("message", .hidden)]),
        "session": .object([("state", .checked), ("end_reason", .label)]),
        "lifecycle": .object([("transition", .checked)]),
        "navigation": .object([("screen", .label)]),
        "network": network,
        "performance": performance,
        "trace": .object([("name", .label), ("duration_ms", .checked), ("status", .checked), ("parent_span_id", .checked)]),
        "flow": .object([("instance_id", .checked), ("definition", .label), ("version", .label), ("step", .label),
                         ("abandon_kind", .checked)]),
        "custom": .object([("name", .label)]),
        "sdk": .object([("name", .label), ("value", .checked)])
    ]
    private static let common: [(String, Rule)] = [
        ("schema_version", .checked), ("event_id", .checked), ("event_type", .checked), ("timestamp", .checked),
        ("sequence", .checked), ("severity", .checked), ("trace_id", .checked), ("span_id", .checked), ("session_id", .checked),
        ("application", .object([("id", .label), ("release", .label), ("build", .label), ("platform", .label), ("environment", .label)])),
        ("sdk", .object([("name", .label), ("version", .label)]))
    ]
    private static let attributeKeys = ["phase", "source", "reason"]

    private struct Refusal: Error {}

    /// A new, filtered, schema-valid event, or `nil` when it must not be kept.
    static func filter(_ event: JSONValue, catalog: PrivacyCatalog) -> JSONObject? {
        guard let input = event.object, let type = input["event_type"]?.string, type.utf16.count <= 64,
              let family = type.split(separator: ".", omittingEmptySubsequences: false).first,
              let payload = families[String(family)] else { return nil }
        var nodes = 1
        do {
            var clean = try project(event, .object(common + [("payload", payload)]), "", catalog, &nodes)
            if let attributes = input["attributes"] {
                guard let attributes = attributes.object else { return nil }
                var kept = JSONObject()
                for key in attributeKeys {
                    if let value = attributes[key]?.string, catalog.allows("attributes." + key, value) {
                        kept.append(key, .string(value))
                    }
                }
                if !kept.isEmpty { clean["attributes"] = .object(kept) }
            }
            if let breadcrumbs = input["breadcrumbs"] {
                guard let breadcrumbs = breadcrumbs.array, breadcrumbs.count <= 100 else { return nil }
                var kept: [JSONValue] = []
                for breadcrumb in breadcrumbs {
                    let name: JSONValue?
                    switch breadcrumb {
                    case .object(let object): name = object["name"]
                    case .array: name = nil
                    default: return nil
                    }
                    if let name = name?.string, catalog.allows("breadcrumbs[].name", name) {
                        kept.append(.object(["name": .string(name)]))
                    }
                }
                if !kept.isEmpty { clean["breadcrumbs"] = .array(kept) }
            }
            if let device = input["device"]?.object {
                var kept = JSONObject()
                // A value outside its format is left out; it never refuses the event.
                for key in DeviceContext.fields where catalog.allows("device", key) {
                    if let value = device[key]?.string, Formats.isDeviceValue(value, field: key) { kept.append(key, .string(value)) }
                }
                if !kept.isEmpty { clean["device"] = .object(kept) }
            }
            guard EventSchema.accepts(clean), JSONValue.object(clean).encoded().count <= eventBytes else { return nil }
            return clean
        } catch {
            return nil
        }
    }

    private static func project(_ input: JSONValue, _ rule: Rule, _ path: String, _ catalog: PrivacyCatalog, _ nodes: inout Int) throws -> JSONObject {
        guard case .object(let fields) = rule, let object = input.object else { throw Refusal() }
        var output = JSONObject()
        for (key, child) in fields {
            if let value = object[key] {
                output.append(key, try keep(value, child, path.isEmpty ? key : path + "." + key, catalog, &nodes))
            }
        }
        return output
    }

    private static func keep(_ input: JSONValue, _ rule: Rule, _ path: String, _ catalog: PrivacyCatalog, _ nodes: inout Int) throws -> JSONValue {
        nodes += 1
        if nodes > nodeLimit || input == .null { throw Refusal() }
        switch rule {
        case .list(let element):
            guard let array = input.array, array.count <= nodeLimit / 2 else { throw Refusal() }
            return .array(try array.map { try keep($0, element, path + "[]", catalog, &nodes) })
        case .object:
            return .object(try project(input, rule, path, catalog, &nodes))
        case .checked:
            switch input {
            case .bool: return input
            case .number(let number) where number.isFinite: return input
            case .string(let text) where text.utf16.count <= nodeLimit: return input
            default: throw Refusal()
            }
        case .method:
            guard let text = input.string else { throw Refusal() }
            return methods.contains(where: text.isExactly) ? input : .string("OTHER")
        case .route:
            guard let text = input.string else { throw Refusal() }
            let bytes = text.utf8.prefix { $0 != UInt8(ascii: "?") && $0 != UInt8(ascii: "#") }
            let route = String(decoding: bytes, as: UTF8.self)
            return .string(Routes.isRoute(route) && catalog.allows(path, route) ? route : Routes.unmatched)
        case .label, .hidden, .address:
            guard let text = input.string else { throw Refusal() }
            if case .label = rule, catalog.allows(path, text) { return input }
            if path == buildIDPath, catalog.allows("build_ids", "hex"), Formats.isBuildID(text) { return input }
            if case .address = rule, Formats.isAddress(text) { return input }
            return .string(marker)
        }
    }
}
