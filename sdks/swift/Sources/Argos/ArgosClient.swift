import Foundation

/// Runtime of the SDK: lifecycle, consent, capture and delivery. Every operation
/// is safe from any thread and none throws into the application.
public final class ArgosClient: @unchecked Sendable {
    static let sdkName = "argos.swift"
    static let sdkVersion = "0.0.0-development"
    static let defaultCategory = "app"
    static let batchBytes = 4 * 1024 * 1024 + 512 * 1024
    static let requestsPerFlush = 20
    private static let compressionThreshold = 1024

    private let application: ArgosApplication
    private let catalog: PrivacyCatalog
    private let transport: (any Transport)?
    private let directory: QueueDirectory?
    private let flushInterval: TimeInterval
    private let capturesUncaught: Bool
    private let now: @Sendable () -> Date
    private let makeID: @Sendable () -> UUID
    private let random: @Sendable () -> Double

    // `lock` guards every property below it.
    private let lock = NSLock()
    private var queue: any EventQueue
    private var phase = Phase.uninitialized
    private var consent: Bool
    /// Changes at each withdrawal, so that work in progress is discarded.
    private var consentEpoch = 0
    private var storageFailures = 0
    private var lastWriteFailed = false
    private var usesFallback = false
    /// A withdrawal that has not yet removed everything. Nothing is written or
    /// sent until it has.
    private var purgeRequired = false
    private var suspended = false
    /// Nothing is sent before this time, in Unix milliseconds.
    private var pausedUntil: Int64 = 0
    private var compresses = true
    private var delivery: Task<Void, Never>?
    private var ticker: Task<Void, Never>?

    private enum Phase { case uninitialized, started, stopped }

    private struct Batch {
        let events: [PendingEvent]
        let epoch: Int
        let attempt: Int
    }

    /// Reports an invalid configuration. Nothing is read or written until `start`.
    public convenience init(configuration: ArgosConfiguration) throws {
        guard let settings = configuration.destination else {
            try self.init(configuration: configuration, queue: MemoryEventQueue())
            return
        }
        let destination = try Destination(settings)
        let directory = try QueueDirectory(claiming: QueueDirectory.standard(origin: destination.origin, application: configuration.application))
        try self.init(configuration: configuration, queue: SQLiteEventQueue(directory: directory.url),
                      transport: HTTPSTransport(destination: destination), directory: directory,
                      flushInterval: Double(Delivery.flushMilliseconds) / 1000)
    }

    /// A zero `flushInterval` leaves delivery to explicit calls of `flush`.
    init(configuration: ArgosConfiguration, queue: any EventQueue, transport: (any Transport)? = nil,
         directory: QueueDirectory? = nil, flushInterval: TimeInterval = 0,
         now: @escaping @Sendable () -> Date = { Date() }, makeID: @escaping @Sendable () -> UUID = { UUID() },
         random: @escaping @Sendable () -> Double = { Double.random(in: 0...1) }) throws {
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
        capturesUncaught = configuration.captureUncaughtExceptions
        self.queue = queue
        self.transport = transport
        self.directory = directory
        self.flushInterval = flushInterval
        self.now = now
        self.makeID = makeID
        self.random = random
    }

    deinit {
        ticker?.cancel()
        transport?.invalidate()
    }

    // MARK: - Lifecycle

    /// Opens the queue and starts collection when consent allows it. Further
    /// calls change nothing, and a stopped client stays stopped.
    public func start() {
        let started = lock.withLock {
            guard phase == .uninitialized else { return false }
            phase = .started
            openQueue()
            if transport != nil, flushInterval > 0 { ticker = makeTicker() }
            return true
        }
        if started, capturesUncaught { UncaughtExceptions.observe(self) }
    }

    /// Stops for good without waiting for the network. A persistent queue keeps
    /// its events for a later client.
    public func shutdown() {
        UncaughtExceptions.forget(self)
        lock.withLock {
            guard phase != .stopped else { return }
            phase = .stopped
            delivery?.cancel()
            ticker?.cancel()
            queue.close()
            directory?.release()
        }
        transport?.invalidate()
    }

    public var state: ArgosState { lock.withLock { currentState } }

    /// True while captured events are accepted.
    public var isEnabled: Bool { lock.withLock { collecting } }

    /// Withdrawing consent stops collection and discards what is still local,
    /// including what an earlier run left on disk.
    public func setConsent(_ granted: Bool) {
        lock.withLock {
            consent = granted
            guard !granted else { return }
            consentEpoch += 1
            delivery?.cancel()
            purgeRequired = true
            purge()
        }
    }

    public func status() -> ArgosStatus {
        lock.withLock {
            ArgosStatus(state: currentState, consent: consent, pending: queue.pending, losses: queue.losses,
                        storageFailures: storageFailures, suspended: suspended)
        }
    }

    // MARK: - Capture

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

    /// Records a Swift error or `NSError` and returns its event ID, or `nil`
    /// when nothing was queued. The report holds the error's type, those of its
    /// underlying errors and the place of this call, never a message. List the
    /// types under `payload.type` and `payload.causes[].type`, and the place
    /// under `payload.frames[].file` and `payload.frames[].function`.
    @discardableResult
    public func captureError(_ error: any Error, handled: Bool = true,
                             file: String = #fileID, function: String = #function, line: UInt = #line) -> UUID? {
        capture { event in
            event.append("payload", .object(ErrorReport.payload(of: error, handled: handled, file: file, function: function, line: line)))
            return handled ? "error.handled" : "error.exception"
        }
    }

    /// Saves an exception that is about to end the process. A later run sends it.
    func captureUncaught(_ exception: NSException) {
        capture(patience: 1) { event in
            event.append("severity", .string(ArgosSeverity.fatal.rawValue))
            event.append("payload", .object(ErrorReport.payload(of: exception, handled: false)))
            return "error.exception"
        }
    }

    /// Builds, filters and queues one event. `fill` runs only when collection is
    /// on, outside the lock, and returns the event type. With `patience`, the
    /// capture is abandoned rather than waiting longer for the lock.
    @discardableResult
    private func capture(patience: TimeInterval? = nil, _ fill: (inout JSONObject) -> String) -> UUID? {
        guard let epoch = locked(patience, { collecting ? consentEpoch : nil }) ?? nil else { return nil }
        let id = makeID()
        let time = now()
        var event: JSONObject = [
            "schema_version": .string("1.0"),
            "event_id": .string(id.uuidString.lowercased()),
            "timestamp": .string(Self.timestamp(time)),
            "application": .object(JSONObject(application.fields.map { (key: $0.0, value: .string($0.1)) })),
            "sdk": .object(["name": .string(Self.sdkName), "version": .string(Self.sdkVersion)])
        ]
        let type = fill(&event)
        event.append("event_type", .string(type))
        guard let clean = PrivacyFilter.filter(.object(event), catalog: catalog) else { return nil }
        let pending = PendingEvent(id: id.uuidString.lowercased(), body: JSONValue.object(clean).encoded(),
                                   queuedAt: Self.milliseconds(time))
        return locked(patience) { () -> UUID? in
            guard collecting, consentEpoch == epoch, ready() else { return nil }
            return write { try queue.append(pending) } == true ? id : nil
        } ?? nil
    }

    private func locked<T>(_ patience: TimeInterval?, _ body: () -> T) -> T? {
        if let patience {
            guard lock.lock(before: Date(timeIntervalSinceNow: patience)) else { return nil }
        } else {
            lock.lock()
        }
        defer { lock.unlock() }
        return body()
    }

    // MARK: - Queue (the lock is held)

    private func openQueue() {
        if purgeRequired { purge() }
        do {
            try queue.open()
            // Retention also applies to what is never sent.
            try queue.expire(queuedAtOrBefore: Self.milliseconds(now()) - Delivery.retentionMilliseconds)
        } catch {
            storageFailures += 1
            queue.close()
            queue = FallbackEventQueue(for: queue)
            usesFallback = true
        }
    }

    private func purge() {
        if write({ try queue.purge() }) != nil { purgeRequired = false }
    }

    private func ready() -> Bool {
        if purgeRequired { purge() }
        return !purgeRequired && write({ try queue.open() }) != nil
    }

    /// Runs one storage operation and remembers whether it failed.
    private func write<T>(_ operation: () throws -> T) -> T? {
        do {
            let result = try operation()
            lastWriteFailed = false
            return result
        } catch {
            storageFailures += 1
            lastWriteFailed = true
            return nil
        }
    }

    // MARK: - Delivery

    /// Sends what is due and returns the status afterwards. Concurrent calls
    /// share one delivery. Nothing is sent without a destination or consent, and
    /// events waiting for a retry stay queued.
    @discardableResult
    public func flush() async -> ArgosStatus {
        // A delivery already running may have read the queue before the latest
        // capture, so another one follows it.
        if let earlier = lock.withLock({ delivery }) { await earlier.value }
        await lock.withLock { joinDelivery() }?.value
        return status()
    }

    /// The delivery in progress, or a new one. The lock is held.
    private func joinDelivery() -> Task<Void, Never>? {
        if let delivery { return delivery }
        guard collecting, let transport else { return nil }
        let task = Task(priority: .utility) {
            await self.deliver(through: transport)
            self.lock.withLock { self.delivery = nil }
        }
        delivery = task
        return task
    }

    private func makeTicker() -> Task<Void, Never> {
        let nanoseconds = UInt64(flushInterval * 1_000_000_000)
        return Task.detached(priority: .utility) { [weak self] in
            while !Task.isCancelled {
                guard await self?.flush() != nil else { return }
                try? await Task.sleep(nanoseconds: nanoseconds)
            }
        }
    }

    private func deliver(through transport: any Transport) async {
        // Groups left to send after a request that was too large or refused.
        var groups: [[String]] = []
        for _ in 0..<Self.requestsPerFlush {
            guard !Task.isCancelled, let batch = lock.withLock({ nextBatch(&groups) }) else { return }
            let envelopeID = makeID().uuidString.lowercased()
            var body = envelope(envelopeID, batch.events)
            var compressed = false
            if lock.withLock({ compresses }), body.count > Self.compressionThreshold, let smaller = Gzip.compress(body) {
                body = smaller
                compressed = true
            }
            let response = await transport.send(body, compressed: compressed)
            let wasCompressed = compressed
            guard let more = lock.withLock({ settle(batch, envelopeID, response, compressed: wasCompressed) }) else { return }
            groups.append(contentsOf: more)
        }
    }

    private func nextBatch(_ groups: inout [[String]]) -> Batch? {
        guard collecting, !suspended, ready() else { return nil }
        let time = Self.milliseconds(now())
        guard write({ try queue.expire(queuedAtOrBefore: time - Delivery.retentionMilliseconds) }) != nil,
              time >= pausedUntil else { return nil }
        while true {
            let group = groups.isEmpty ? nil : groups.removeFirst()
            let found: [PendingEvent]? = write {
                if let group { return try queue.find(group) }
                return try queue.due(at: time, limit: Delivery.batchEvents)
            }
            guard let found else { return nil }
            var bytes = 0
            let events = Array(found.prefix(Delivery.batchEvents).prefix {
                bytes += $0.body.count
                return bytes <= Self.batchBytes
            })
            if !events.isEmpty {
                return Batch(events: events, epoch: consentEpoch, attempt: events.map(\.attempt).max() ?? 0)
            }
            if groups.isEmpty { return nil }
        }
    }

    private func envelope(_ id: String, _ events: [PendingEvent]) -> [UInt8] {
        var body = Array(#"{"schema_version":"1.0","envelope_id":"\#(id)","sent_at":"\#(Self.timestamp(now()))","events":["#.utf8)
        for (index, event) in events.enumerated() {
            if index > 0 { body.append(UInt8(ascii: ",")) }
            body.append(contentsOf: event.body)
        }
        body.append(contentsOf: "]}".utf8)
        return body
    }

    /// Applies the decisions for one answer and returns the groups to send next,
    /// or `nil` when this delivery must stop.
    private func settle(_ batch: Batch, _ envelopeID: String, _ response: Delivery.Response?, compressed: Bool) -> [[String]]? {
        // Consent may have been withdrawn while the request was in flight.
        guard collecting, consentEpoch == batch.epoch, !Task.isCancelled else { return nil }
        let time = Self.milliseconds(now())
        let snapshot = Delivery.Snapshot(envelopeID: envelopeID, entries: batch.events.map { Delivery.Entry(eventID: $0.id, queuedAt: $0.queuedAt) })
        guard let plan = write({ try Delivery.plan(snapshot, response: response, attempt: batch.attempt, now: time, random: random()) })
        else { return nil }
        var changes: [QueueChange] = []
        var isolated: [String] = []
        for decision in plan.decisions {
            let id = decision.eventID
            switch decision.action {
            case .ack: changes.append(.remove(id: id))
            case .loss: changes.append(.remove(id: id, lossCode: decision.code))
            case .retry: changes.append(.postpone(id: id, until: decision.retryAt ?? time, attempt: batch.attempt + 1))
            case .suspendKey: suspended = true
            case .split: break
            case .checkEncoding where compressed:
                // Sent again as plain JSON from now on.
                compresses = false
            case .isolate where batch.events.count > 1: isolated.append(id)
            case .isolate, .hold, .awaitExpiry, .checkEncoding:
                changes.append(.postpone(id: id, until: decision.expiresAt ?? time))
            }
        }
        guard write({ try queue.apply(changes) }) != nil else { return nil }
        // An unreachable or overloaded server gets no further request now, and
        // after 429 or 503 none before the retry it asked for.
        if let status = response?.status {
            if status == 429 || status == 503 { pausedUntil = plan.decisions.compactMap(\.retryAt).max() ?? pausedUntil }
            if status == 429 || (500...599).contains(status) { return nil }
        } else {
            return nil
        }
        // A refused envelope is narrowed until the offending event is alone.
        let middle = (isolated.count + 1) / 2
        return plan.batches + [Array(isolated[..<middle]), Array(isolated[middle...])].filter { !$0.isEmpty }
    }

    // MARK: - State

    private var collecting: Bool { phase == .started && consent }

    private var currentState: ArgosState {
        switch phase {
        case .uninitialized: .uninitialized
        case .stopped: .stopped
        case .started: !consent ? .disabled : lastWriteFailed || usesFallback || purgeRequired || suspended ? .degraded : .running
        }
    }

    static func milliseconds(_ date: Date) -> Int64 {
        Int64((date.timeIntervalSince1970 * 1000).rounded(.down))
    }

    static func timestamp(_ date: Date) -> String {
        let milliseconds = milliseconds(date)
        var seconds = time_t(milliseconds >= 0 ? milliseconds / 1000 : (milliseconds - 999) / 1000)
        let fraction = Int(milliseconds - Int64(seconds) * 1000)
        var parts = tm()
        gmtime_r(&seconds, &parts)
        return String(format: "%04d-%02d-%02dT%02d:%02d:%02d.%03dZ",
                      parts.tm_year + 1900, parts.tm_mon + 1, parts.tm_mday, parts.tm_hour, parts.tm_min, parts.tm_sec, fraction)
    }
}
