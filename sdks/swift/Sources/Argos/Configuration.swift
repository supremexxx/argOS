import Foundation

/// Static metadata of the application build. The values pass the privacy filter
/// as written, so use build constants only.
public struct ArgosApplication: Sendable, Equatable {
    public var id: String
    public var release: String
    public var build: String
    public var environment: String
    public var platform: String

    public init(id: String, release: String, build: String, environment: String, platform: String = "ios") {
        self.id = id
        self.release = release
        self.build = build
        self.environment = environment
        self.platform = platform
    }

    var fields: [(String, String)] {
        [("id", id), ("release", release), ("build", build), ("platform", platform), ("environment", environment)]
    }
}

/// Where events are delivered.
public struct ArgosDestination: Sendable {
    /// An HTTPS URL of the ingestion server. Its path is ignored.
    public var endpoint: URL
    /// A collection key of the project, which can only send events.
    public var collectionKey: String
    /// DER certificates of a private authority. When any is given, only these
    /// authorities are trusted for the endpoint.
    public var trustedCertificates: [Data]

    public init(endpoint: URL, collectionKey: String, trustedCertificates: [Data] = []) {
        self.endpoint = endpoint
        self.collectionKey = collectionKey
        self.trustedCertificates = trustedCertificates
    }
}

public struct ArgosConfiguration: Sendable {
    public var application: ArgosApplication
    /// Labels allowed through the privacy filter, by field path. At most 100
    /// values of 128 UTF-8 bytes per path. Never fill it from user data.
    public var catalog: [String: [String]]
    /// Collection stays off until this is true or `setConsent(true)` is called.
    public var consent: Bool
    /// Without a destination, events stay in memory and nothing is sent.
    public var destination: ArgosDestination?
    /// Reports Objective-C exceptions that nothing catches.
    public var captureUncaughtExceptions: Bool
    /// Adds the name and version of the system and the model of the device to
    /// every event. The server keeps them only if its catalog allows it.
    public var deviceContext: Bool
    /// Reports when the application enters the foreground or the background, and
    /// leaves a breadcrumb for it.
    public var trackLifecycle: Bool
    /// Starts a session with the foreground, and another after `sessionTimeout`
    /// in the background. Without it, only `startSession` starts one.
    public var automaticSessions: Bool
    public var sessionTimeout: TimeInterval
    /// Reports the crashes and hangs that MetricKit delivers, when it does.
    public var captureSystemDiagnostics: Bool
    /// Reports, as an estimate and without a stack, a main thread that does not
    /// answer for `hangThreshold`.
    public var detectHangs: Bool
    public var hangThreshold: TimeInterval
    /// Records the requests given to `startRequest`, `captureRequest` or
    /// `ArgosNetworkDelegate`, under the route templates listed in the catalog
    /// under `payload.route`.
    public var captureNetwork: Bool
    /// How many requests are recorded in a minute; the others are counted as
    /// lost.
    public var networkEventsPerMinute: Int
    /// Reports the cold start, and for each period in the foreground the slow and
    /// frozen frames, the memory and the processor use.
    public var capturePerformance: Bool
    /// Records the spans started with `startTrace` and `startSpan`. A new trace is
    /// kept with this probability, from 0 to 1.
    public var captureTraces: Bool
    public var traceSampleRate: Double
    /// Records the flows started with `startFlow`.
    public var captureFlows: Bool
    /// Reads the configuration the server gives this project's SDKs, which can
    /// only switch modules off and lower limits.
    public var remoteConfiguration: Bool
    /// Reports counters about the SDK itself, as `sdk.diagnostic` events, when the
    /// application goes to the background and at most once an hour. List their
    /// names under `payload.name`; `ArgosDiagnostic.names` has them all.
    public var sendDiagnostics: Bool

    public init(application: ArgosApplication, catalog: [String: [String]] = [:], consent: Bool = false,
                destination: ArgosDestination? = nil, captureUncaughtExceptions: Bool = false,
                deviceContext: Bool = false, trackLifecycle: Bool = true, automaticSessions: Bool = true,
                sessionTimeout: TimeInterval = 30 * 60, captureSystemDiagnostics: Bool = false,
                detectHangs: Bool = false, hangThreshold: TimeInterval = 5, captureNetwork: Bool = false,
                networkEventsPerMinute: Int = 600, capturePerformance: Bool = false, captureTraces: Bool = false,
                traceSampleRate: Double = 1, captureFlows: Bool = false, remoteConfiguration: Bool = false,
                sendDiagnostics: Bool = false) {
        self.application = application
        self.catalog = catalog
        self.consent = consent
        self.destination = destination
        self.captureUncaughtExceptions = captureUncaughtExceptions
        self.deviceContext = deviceContext
        self.trackLifecycle = trackLifecycle
        self.automaticSessions = automaticSessions
        self.sessionTimeout = sessionTimeout
        self.captureSystemDiagnostics = captureSystemDiagnostics
        self.detectHangs = detectHangs
        self.hangThreshold = hangThreshold
        self.captureNetwork = captureNetwork
        self.networkEventsPerMinute = networkEventsPerMinute
        self.capturePerformance = capturePerformance
        self.captureTraces = captureTraces
        self.traceSampleRate = traceSampleRate
        self.captureFlows = captureFlows
        self.remoteConfiguration = remoteConfiguration
        self.sendDiagnostics = sendDiagnostics
    }
}

public enum ArgosConfigurationError: Error, Equatable {
    /// An application field is empty or longer than 128 UTF-8 bytes.
    case invalidApplicationField(String)
    /// A catalog path lists more than 100 values or a value over 128 UTF-8 bytes.
    case invalidCatalog(path: String)
    /// The endpoint is not an HTTPS URL with a host and without credentials.
    case invalidEndpoint
    case invalidCollectionKey
    /// A trusted certificate is not valid DER.
    case invalidCertificate
    /// Another client of this process already uses the queue of this destination.
    case queueInUse
    /// The system gives no directory for the queue.
    case queueUnavailable
    /// The session timeout is not a number of seconds from one second to a year.
    case invalidSessionTimeout
    /// The hang threshold is not from a quarter of a second to ten minutes.
    case invalidHangThreshold
    /// The network limit is not from one to six thousand a minute.
    case invalidNetworkLimit
    /// The trace sample rate is not a number from 0 to 1.
    case invalidSampleRate
}

public enum ArgosState: String, Sendable {
    case uninitialized, initializing, running, degraded, disabled, stopped
}

/// The attribute names the protocol allows.
public enum ArgosAttribute: String, Sendable, CaseIterable {
    case phase, source, reason
}

public enum ArgosSeverity: String, Sendable, CaseIterable {
    case debug, info, warning, error, fatal
}

/// Counters about the SDK itself. It never holds event content.
public struct ArgosStatus: Sendable, Equatable {
    public let state: ArgosState
    public let consent: Bool
    public let pending: Int
    /// Lost events by reason.
    public let losses: [String: Int]
    public let storageFailures: Int
    /// The server refused the collection key; sending resumes with a new client.
    public let suspended: Bool
    /// The version of the server's configuration in force, or 0 for none.
    public let configurationVersion: Int
    /// Events handed to the queue since the client started, whether or not it
    /// could keep them.
    public let captured: Int
    /// Requests to the server that got no answer or an error.
    public let deliveryFailures: Int
    /// What creating and starting the client took, in milliseconds.
    public let initializationMilliseconds: Double
}

/// The counters sent when `sendDiagnostics` is on, as the `payload.name` of an
/// `sdk.diagnostic` event.
public enum ArgosDiagnostic {
    public static let names = [
        "events.captured", "events.lost", "queue.pending", "storage.failures", "delivery.failures", "init.ms",
        "config.version", "config.sync_age_s"
    ]
}
