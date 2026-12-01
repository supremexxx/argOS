import Foundation

/// Runtime of the SDK: lifecycle, consent, context, sessions, capture and delivery. Every operation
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
    private let sendsDeviceContext: Bool
    private let tracksLifecycle: Bool
    private let observesLifecycle: Bool
    private let sessionRules: SessionMachine.Rules
    private let diagnostics: (any DiagnosticSource)?
    /// Nil when the main thread is not watched.
    private let hangThreshold: TimeInterval?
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
    private var observer: LifecycleObserver?
    private var watchdog: Watchdog?
    private var followsDiagnostics = false
    /// Where the application is, followed even without consent as it is not
    /// collected then.
    private var inForeground = false
    /// The session, once collection has begun and read what an earlier run left.
    private var sessions: SessionState?
    private var breadcrumbs: [String] = []
    private var attributes: [ArgosAttribute: String] = [:]
    private var device: [String: String]?

    private enum Phase { case uninitialized, started, stopped }

    private static let breadcrumbLimit = 100
    private static let lifecycleBreadcrumbs = ["app.foreground", "app.background"]
    private static let consentNote = "consent_since"
    private static let reportedNote = "diagnostics_seen"
    private static let hangPatience: TimeInterval = 1
    /// How many delivered diagnostics are remembered.
    static let reportedLimit = 128

    /// What an event takes from the client when its capture begins.
    private struct Context {
        let epoch: Int
        var sessionID: String?
        let breadcrumbs: [String]
        let attributes: [ArgosAttribute: String]
        let device: [String: String]?
    }

    private struct Batch {
        let events: [PendingEvent]
        let epoch: Int
        let attempt: Int
    }

    /// Reports an invalid configuration. Nothing is read or written until `start`.
    public convenience init(configuration: ArgosConfiguration) throws {
        guard let settings = configuration.destination else {
            try self.init(configuration: configuration, queue: MemoryEventQueue(), observesLifecycle: true,
                          diagnostics: Self.systemDiagnostics(configuration), watchesMainThread: true)
            return
        }
        let destination = try Destination(settings)
        let directory = try QueueDirectory(claiming: QueueDirectory.standard(origin: destination.origin, application: configuration.application))
        try self.init(configuration: configuration, queue: SQLiteEventQueue(directory: directory.url),
                      transport: HTTPSTransport(destination: destination), directory: directory,
                      flushInterval: Double(Delivery.flushMilliseconds) / 1000, observesLifecycle: true,
                      diagnostics: Self.systemDiagnostics(configuration), watchesMainThread: true)
    }

    private static func systemDiagnostics(_ configuration: ArgosConfiguration) -> (any DiagnosticSource)? {
        #if os(iOS)
        configuration.captureSystemDiagnostics ? MetricKitSource.system() : nil
        #else
        nil
        #endif
    }

    /// A zero `flushInterval` leaves delivery to explicit calls of `flush`.
    init(configuration: ArgosConfiguration, queue: any EventQueue, transport: (any Transport)? = nil,
         directory: QueueDirectory? = nil, flushInterval: TimeInterval = 0, observesLifecycle: Bool = false,
         now: @escaping @Sendable () -> Date = { Date() }, makeID: @escaping @Sendable () -> UUID = { UUID() },
         random: @escaping @Sendable () -> Double = { Double.random(in: 0...1) },
         diagnostics: (any DiagnosticSource)? = nil, watchesMainThread: Bool = false) throws {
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
        SessionMachine.endReasons.forEach { allow("payload.end_reason", $0) }
        if configuration.trackLifecycle { Self.lifecycleBreadcrumbs.forEach { allow("breadcrumbs[].name", $0) } }
        if configuration.deviceContext { DeviceContext.fields.forEach { allow("device", $0) } }
        // What the SDK itself writes in a crash report.
        if configuration.captureSystemDiagnostics || configuration.detectHangs {
            ["native", "hang"].forEach { allow("payload.category", $0) }
            ["metrickit", "watchdog"].forEach { allow("payload.source", $0) }
            ["main", "faulting"].forEach { allow("payload.threads[].id", $0) }
            // Identifiers read from the binaries by the system.
            allow("build_ids", "hex")
        }
        catalog = try PrivacyCatalog(vocabulary)
        guard configuration.sessionTimeout >= 1, configuration.sessionTimeout <= 366 * 24 * 3600 else {
            throw ArgosConfigurationError.invalidSessionTimeout
        }
        guard configuration.hangThreshold >= 0.25, configuration.hangThreshold <= 600 else {
            throw ArgosConfigurationError.invalidHangThreshold
        }
        self.diagnostics = configuration.captureSystemDiagnostics ? diagnostics : nil
        hangThreshold = configuration.detectHangs && watchesMainThread ? configuration.hangThreshold : nil
        sessionRules = SessionMachine.Rules(automatic: configuration.automaticSessions,
                                            timeout: Int64(configuration.sessionTimeout * 1000))
        sendsDeviceContext = configuration.deviceContext
        tracksLifecycle = configuration.trackLifecycle
        self.observesLifecycle = observesLifecycle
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
        observer?.stop()
        watchdog?.stop()
        diagnostics?.stop()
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
            beginSessions()
            if transport != nil, flushInterval > 0 { ticker = makeTicker() }
            return true
        }
        guard started else { return }
        if capturesUncaught { UncaughtExceptions.observe(self) }
        if let hangThreshold {
            let created = watchMainThread(hangThreshold)
            lock.withLock {
                if phase == .started { watchdog = created } else { created.stop() }
            }
        }
        // Sessions follow the application, and so does the detection of hangs.
        if observesLifecycle, tracksLifecycle || hangThreshold != nil {
            // Outside the lock, as the observer reports the current state at once.
            let created = LifecycleObserver(client: self)
            lock.withLock {
                if phase == .started { observer = created } else { created.stop() }
            }
        }
    }

    /// Stops for good without waiting for the network. A persistent queue keeps
    /// its events for a later client.
    public func shutdown() {
        UncaughtExceptions.forget(self)
        lock.withLock {
            guard phase != .stopped else { return }
            drive(.shutdown)
            phase = .stopped
            observer?.stop()
            observer = nil
            watchdog?.stop()
            watchdog = nil
            unfollowDiagnostics()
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
            if granted {
                beginSessions()
                return
            }
            consentEpoch += 1
            unfollowDiagnostics()
            delivery?.cancel()
            sessions = nil
            breadcrumbs.removeAll()
            attributes.removeAll()
            purgeRequired = true
            purge()
        }
    }

    // MARK: - Context and sessions

    /// Remembers a listed name, to join the events captured from now on. The
    /// last hundred are kept, in memory. False when it was not kept.
    @discardableResult
    public func addBreadcrumb(_ name: String) -> Bool {
        lock.withLock { collecting && leaveBreadcrumb(name) }
    }

    /// Sets or, with nil, removes an attribute of the events captured from now
    /// on. The value must be listed under `attributes.<name>`.
    @discardableResult
    public func setAttribute(_ attribute: ArgosAttribute, _ value: String?) -> Bool {
        lock.withLock {
            guard collecting else { return false }
            if let value, !catalog.allows("attributes." + attribute.rawValue, value) { return false }
            attributes[attribute] = value
            return true
        }
    }

    /// Records that a screen is shown, and leaves a breadcrumb when its name is
    /// also listed under `breadcrumbs[].name`.
    @discardableResult
    public func captureScreen(_ name: String) -> UUID? {
        addBreadcrumb(name)
        return capture { event in
            event.append("payload", .object(["screen": .string(name)]))
            return "navigation.screen"
        }
    }

    /// Ends the current session, if any, and starts another.
    public func startSession() {
        lock.withLock { drive(.start) }
    }

    public func endSession() {
        lock.withLock { drive(.end) }
    }

    /// Called by the SDK from the notifications of UIKit. Call it yourself only
    /// where there are none, as in an application extension.
    public func applicationEnteredForeground() {
        lock.withLock {
            inForeground = true
            enterForeground()
        }
    }

    public func applicationEnteredBackground() {
        lock.withLock {
            inForeground = false
            guard tracksLifecycle, sessions?.foreground == true else { return }
            leaveBreadcrumb(Self.lifecycleBreadcrumbs[1])
            drive(.background)
        }
    }

    /// The lock is held.
    private func enterForeground() {
        guard tracksLifecycle, inForeground, collecting, sessions?.foreground == false else { return }
        leaveBreadcrumb(Self.lifecycleBreadcrumbs[0])
        drive(.foreground)
    }

    @discardableResult
    private func leaveBreadcrumb(_ name: String) -> Bool {
        guard catalog.allows("breadcrumbs[].name", name) else { return false }
        breadcrumbs.append(name)
        if breadcrumbs.count > Self.breadcrumbLimit { breadcrumbs.removeFirst() }
        return true
    }

    /// Collection begins: reports the session an earlier run left, then follows
    /// this one. The lock is held.
    private func beginSessions() {
        guard collecting, sessions == nil, ready(), let stored = write({ try queue.session() }) else { return }
        sessions = SessionState(session: stored)
        followDiagnostics()
        drive(.launch)
        enterForeground()
    }

    // MARK: - System diagnostics and hangs

    /// Notes when collection began, so that nothing older is ever reported, then
    /// asks for the system's reports: without consent, one would be lost. The
    /// lock is held.
    private func followDiagnostics() {
        guard let diagnostics, !followsDiagnostics else { return }
        if write({ try queue.note(Self.consentNote) == nil }) == true {
            _ = write {
                try queue.commit([], session: .keep, notes: [Self.consentNote: String(Self.milliseconds(now()))])
            }
        }
        followsDiagnostics = true
        diagnostics.start { [weak self] found in self?.receive(found) }
    }

    /// The lock is held.
    private func unfollowDiagnostics() {
        guard followsDiagnostics else { return }
        followsDiagnostics = false
        diagnostics?.stop()
    }

    /// Queues what the system reports, once each, and nothing gathered from
    /// before consent was given. A report describes an earlier moment: nothing of
    /// the present session joins it.
    private func receive(_ found: [SystemDiagnostic]) {
        lock.withLock {
            guard collecting, ready(),
                  let since = write({ try queue.note(Self.consentNote) }).flatMap({ $0 }).flatMap({ Int64($0) }),
                  let noted = write({ try queue.note(Self.reportedNote) ?? "" }) else { return }
            var seen = noted.split(separator: " ").map(String.init)
            for diagnostic in found
            where Self.milliseconds(diagnostic.begin) >= since && !seen.contains(diagnostic.fingerprint) {
                let current = context()
                let around = Context(epoch: current.epoch, sessionID: nil, breadcrumbs: [], attributes: [:],
                                     device: current.device)
                let event = build(around, at: diagnostic.end, queuedAt: Self.milliseconds(now())) { event in
                    Self.fill(&event, with: diagnostic.report)
                }?.event
                seen.append(diagnostic.fingerprint)
                seen.removeFirst(max(0, seen.count - Self.reportedLimit))
                guard write({
                    try queue.commit(event.map { [$0] } ?? [], session: .keep,
                                     notes: [Self.reportedNote: seen.joined(separator: " ")])
                }) != nil else { return }
            }
        }
    }

    private static func fill(_ event: inout JSONObject, with report: CrashReport) -> String {
        event.append("severity", .string(report.severity.rawValue))
        event.append("payload", .object(report.payload))
        return report.type
    }

    private func watchMainThread(_ threshold: TimeInterval) -> Watchdog {
        let created = Watchdog(threshold: threshold, post: { DispatchQueue.main.async(execute: $0) }) { [weak self] in
            // A debugger stops threads, and a background application is idle.
            guard let self, !Watchdog.isDebugged, !self.isAway else { return }
            self.captureHang()
        }
        created.start()
        return created
    }

    /// True when the application is known to be in the background, or when the
    /// client is too busy to tell.
    private var isAway: Bool { locked(Self.hangPatience, { observesLifecycle && !inForeground }) ?? true }

    /// Records that the main thread is not answering.
    func captureHang() {
        capture(patience: Self.hangPatience) { event in
            Self.fill(&event, with: CrashReport(type: "crash.hang", severity: .warning, category: "hang",
                                                source: "watchdog", confidence: "medium"))
        }
    }

    /// Applies one input to the session and records what it reports, together.
    /// The lock is held.
    private func drive(_ input: SessionInput) {
        guard collecting else { return }
        if sessions == nil { beginSessions() }
        guard let current = sessions, ready() else { return }
        let time = now()
        let result = SessionMachine.step(current, input, now: Self.milliseconds(time),
                                         newID: { makeID().uuidString.lowercased() }, rules: sessionRules)
        sessions = result.state
        let events = result.events.compactMap { reported -> PendingEvent? in
            let date = Date(timeIntervalSince1970: Double(reported.at) / 1000)
            var context = context()
            // A session event belongs to the session it reports, even one that ended.
            context.sessionID = reported.sessionID
            return build(context, at: date, queuedAt: Self.milliseconds(time)) { event in
                event.append("payload", .object(JSONObject(reported.payload.map { (key: $0.key, value: .string($0.value)) })))
                return reported.type
            }?.event
        }
        guard !events.isEmpty || result.state.session != current.session else { return }
        _ = write { try queue.commit(events, session: .save(result.state.session)) }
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
        capture(patience: 1, activity: .crash) { event in
            event.append("severity", .string(ArgosSeverity.fatal.rawValue))
            event.append("payload", .object(ErrorReport.payload(of: exception, handled: false)))
            return "error.exception"
        }
    }

    /// Builds, filters and queues one event. `fill` runs only when collection is
    /// on, outside the lock, and returns the event type. With `patience`, the
    /// capture is abandoned rather than waiting longer for the lock.
    @discardableResult
    private func capture(patience: TimeInterval? = nil, activity: SessionInput = .capture,
                         _ fill: (inout JSONObject) -> String) -> UUID? {
        guard let context = locked(patience, { collecting ? self.context() : nil }) ?? nil else { return nil }
        let time = now()
        guard let built = build(context, at: time, queuedAt: Self.milliseconds(time), fill) else { return nil }
        return locked(patience) { () -> UUID? in
            guard collecting, consentEpoch == context.epoch, ready() else { return nil }
            var update = SessionUpdate.keep
            if let current = sessions, current.session != nil {
                let next = SessionMachine.step(current, activity, now: Self.milliseconds(time), newID: { "" }, rules: sessionRules).state
                sessions = next
                update = .save(next.session)
            }
            return write { try queue.commit([built.event], session: update) } == true ? built.id : nil
        } ?? nil
    }

    /// The lock is held.
    private func context() -> Context {
        if sendsDeviceContext, device == nil { device = DeviceContext.current() }
        return Context(epoch: consentEpoch, sessionID: sessions?.session?.id, breadcrumbs: breadcrumbs,
                       attributes: attributes, device: device)
    }

    /// The filtered event, ready to be queued, or nil when the filter refuses it.
    private func build(_ context: Context, at time: Date, queuedAt: Int64,
                       _ fill: (inout JSONObject) -> String) -> (id: UUID, event: PendingEvent)? {
        let id = makeID()
        var event: JSONObject = [
            "schema_version": .string("1.0"),
            "event_id": .string(id.uuidString.lowercased()),
            "timestamp": .string(Self.timestamp(time)),
            "application": .object(JSONObject(application.fields.map { (key: $0.0, value: .string($0.1)) })),
            "sdk": .object(["name": .string(Self.sdkName), "version": .string(Self.sdkVersion)])
        ]
        let type = fill(&event)
        event.append("event_type", .string(type))
        if let session = context.sessionID { event.append("session_id", .string(session)) }
        if !context.breadcrumbs.isEmpty {
            event.append("breadcrumbs", .array(context.breadcrumbs.map { .object(["name": .string($0)]) }))
        }
        if !context.attributes.isEmpty {
            event.append("attributes", .object(JSONObject(context.attributes.map { (key: $0.key.rawValue, value: .string($0.value)) })))
        }
        if let device = context.device {
            event.append("device", .object(JSONObject(device.map { (key: $0.key, value: .string($0.value)) })))
        }
        guard let clean = PrivacyFilter.filter(.object(event), catalog: catalog) else { return nil }
        // Retention counts from the time of queuing, not of the event.
        return (id, PendingEvent(id: id.uuidString.lowercased(), body: JSONValue.object(clean).encoded(), queuedAt: queuedAt))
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
