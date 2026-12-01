import Foundation

/// Port of `protocol/contracts/v1/remote-config.mjs`, checked against the shared
/// vectors. What a server's document says; it can only switch modules off and
/// lower limits.
struct RemoteConfiguration: Sendable, Equatable {
    static let path = "/api/ingest/v1/config"
    static let documentBytes = 16 * 1024
    /// The modules the server may switch off.
    static let modules = ["network", "performance", "traces", "flows", "hangs", "diagnostics"]

    let version: Int
    let off: Set<String>
    let traceSampleRate: Double?
    let networkEventsPerMinute: Int?

    /// What a document says, or nil when it must be ignored: it is too large, is
    /// not JSON or is ambiguous, names no supported major version or no version
    /// number, or is older than the one already kept. A field of the wrong type is
    /// ignored on its own, and so are unknown fields.
    static func read(_ bytes: [UInt8], keptVersion: Int = 0) -> RemoteConfiguration? {
        guard bytes.count <= documentBytes, let document = JSONValue.parse(bytes)?.object,
              let schema = document["schema_version"]?.string, Formats.isVersion(schema),
              case .number(let number)? = document["version"], number == number.rounded(), number >= 1, number <= 2_147_483_647,
              Int(number) >= keptVersion else { return nil }
        var off: Set<String> = []
        if let switches = document["modules"]?.object {
            for name in modules where switches[name] == .bool(false) { off.insert(name) }
        }
        var rate: Double?
        if case .number(let value)? = document["trace_sample_rate"], value >= 0, value <= 1 { rate = value }
        var limit: Int?
        if case .number(let value)? = document["network_events_per_minute"], value == value.rounded(), value >= 1, value <= 6000 {
            limit = Int(value)
        }
        return RemoteConfiguration(version: Int(number), off: off, traceSampleRate: rate, networkEventsPerMinute: limit)
    }
}

/// What is in force: what the application asked for, narrowed by the server's
/// document and never widened by it.
struct EffectiveConfiguration: Sendable, Equatable {
    /// The modules that are on.
    var modules: Set<String>
    var traceSampleRate: Double
    var networkEventsPerMinute: Int

    init(asked: Set<String>, traceSampleRate: Double, networkEventsPerMinute: Int, remote: RemoteConfiguration?) {
        modules = asked.subtracting(remote?.off ?? [])
        self.traceSampleRate = min(traceSampleRate, remote?.traceSampleRate ?? 1)
        self.networkEventsPerMinute = min(networkEventsPerMinute, remote?.networkEventsPerMinute ?? 6000)
    }
}
