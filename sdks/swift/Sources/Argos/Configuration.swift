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

    public init(application: ArgosApplication, catalog: [String: [String]] = [:], consent: Bool = false,
                destination: ArgosDestination? = nil, captureUncaughtExceptions: Bool = false) {
        self.application = application
        self.catalog = catalog
        self.consent = consent
        self.destination = destination
        self.captureUncaughtExceptions = captureUncaughtExceptions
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
}

public enum ArgosState: String, Sendable {
    case uninitialized, initializing, running, degraded, disabled, stopped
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
}
