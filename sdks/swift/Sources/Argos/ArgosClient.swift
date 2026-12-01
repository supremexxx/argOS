import Foundation

/// Runtime of the SDK: lifecycle, consent and capture. Every operation is safe
/// from any thread and none throws into the application.
///
/// This draft holds filtered events in memory. It sends nothing yet.
public final class ArgosClient: @unchecked Sendable {
    static let sdkName = "argos.swift"
    static let sdkVersion = "0.0.0-development"
    static let defaultCategory = "app"

    private let application: ArgosApplication
    private let catalog: PrivacyCatalog
    private let now: @Sendable () -> Date
    private let makeID: @Sendable () -> UUID

    // `lock` guards every property below it.
    private let lock = NSLock()
    private var queue: any EventQueue
    private var phase = Phase.uninitialized
    private var consent: Bool
    /// Changes at each withdrawal, so that a capture in progress is discarded.
    private var consentEpoch = 0
    private var storageFailures = 0
    private var lastWriteFailed = false

    private enum Phase { case uninitialized, started, stopped }

    public convenience init(configuration: ArgosConfiguration) throws {
        try self.init(configuration: configuration, queue: MemoryEventQueue())
    }

    init(configuration: ArgosConfiguration, queue: any EventQueue,
         now: @escaping @Sendable () -> Date = { Date() }, makeID: @escaping @Sendable () -> UUID = { UUID() }) throws {
        var vocabulary = configuration.catalog
        func allow(_ path: String, _ value: String) {
            var values = vocabulary[path] ?? []
            if !values.contains(where: value.isExactly) { values.append(value) }
            vocabulary[path] = values
        }
        // The application and SDK identity are constants of this build.
        for (name, value) in configuration.application.fields {
            guard !value.isEmpty, value.utf8.count <= PrivacyCatalog.bytesPerValue else {
                throw ArgosConfigurationError.invalidApplicationField(name)
            }
            allow("application." + name, value)
        }
        allow("sdk.name", Self.sdkName)
        allow("sdk.version", Self.sdkVersion)
        allow("payload.category", Self.defaultCategory)
        catalog = try PrivacyCatalog(vocabulary)
        application = configuration.application
        consent = configuration.consent
        self.queue = queue
        self.now = now
        self.makeID = makeID
    }

    /// Starts collection when consent allows it. Further calls change nothing,
    /// and a stopped client stays stopped.
    public func start() {
        lock.withLock {
            if phase == .uninitialized { phase = .started }
        }
    }

    public var state: ArgosState { lock.withLock { currentState } }

    /// True while captured events are accepted.
    public var isEnabled: Bool { lock.withLock { collecting } }

    /// Withdrawing consent stops collection and discards what is still local.
    public func setConsent(_ granted: Bool) {
        lock.withLock {
            consent = granted
            guard !granted else { return }
            consentEpoch += 1
            do {
                try queue.purge()
                lastWriteFailed = false
            } catch {
                storageFailures += 1
                lastWriteFailed = true
            }
        }
    }

    /// Records a log entry and returns its event ID, or `nil` when nothing was
    /// queued. The message is always redacted: only the severity and a category
    /// listed under `payload.category` carry meaning.
    @discardableResult
    public func captureLog(_ severity: ArgosSeverity, _ message: @autoclosure () -> String, category: String = "app") -> UUID? {
        capture { event in
            event.append("severity", .string(severity.rawValue))
            event.append("payload", .object(["category": .string(category), "message": .string(message())]))
            return "log.entry"
        }
    }

    public func status() -> ArgosStatus {
        lock.withLock {
            ArgosStatus(state: currentState, consent: consent, pending: queue.pending, losses: queue.losses, storageFailures: storageFailures)
        }
    }

    /// Stops collection for good. Events in memory are not delivered.
    public func shutdown() {
        lock.withLock { phase = .stopped }
    }

    /// Builds, filters and queues one event. `fill` runs only when collection
    /// is on, outside the lock, and returns the event type.
    private func capture(_ fill: (inout JSONObject) -> String) -> UUID? {
        guard let epoch = lock.withLock({ collecting ? consentEpoch : nil }) else { return nil }
        let id = makeID()
        var event: JSONObject = [
            "schema_version": .string("1.0"),
            "event_id": .string(id.uuidString.lowercased()),
            "timestamp": .string(Self.timestamp(now())),
            "application": .object(JSONObject(application.fields.map { (key: $0.0, value: .string($0.1)) })),
            "sdk": .object(["name": .string(Self.sdkName), "version": .string(Self.sdkVersion)])
        ]
        let type = fill(&event)
        event.append("event_type", .string(type))
        guard let clean = PrivacyFilter.filter(.object(event), catalog: catalog) else { return nil }
        let bytes = JSONValue.object(clean).encoded()
        return lock.withLock {
            guard collecting, consentEpoch == epoch else { return nil }
            do {
                let queued = try queue.append(bytes)
                lastWriteFailed = false
                return queued ? id : nil
            } catch {
                storageFailures += 1
                lastWriteFailed = true
                return nil
            }
        }
    }

    private var collecting: Bool { phase == .started && consent }

    private var currentState: ArgosState {
        switch phase {
        case .uninitialized: .uninitialized
        case .stopped: .stopped
        case .started: !consent ? .disabled : lastWriteFailed ? .degraded : .running
        }
    }

    static func timestamp(_ date: Date) -> String {
        let milliseconds = Int64((date.timeIntervalSince1970 * 1000).rounded(.down))
        var seconds = time_t(milliseconds >= 0 ? milliseconds / 1000 : (milliseconds - 999) / 1000)
        let fraction = Int(milliseconds - Int64(seconds) * 1000)
        var parts = tm()
        gmtime_r(&seconds, &parts)
        return String(format: "%04d-%02d-%02dT%02d:%02d:%02d.%03dZ",
                      parts.tm_year + 1900, parts.tm_mon + 1, parts.tm_mday, parts.tm_hour, parts.tm_min, parts.tm_sec, fraction)
    }
}
