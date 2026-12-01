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

public struct ArgosConfiguration: Sendable {
    public var application: ArgosApplication
    /// Labels allowed through the privacy filter, by field path. At most 100
    /// values of 128 UTF-8 bytes per path. Never fill it from user data.
    public var catalog: [String: [String]]
    /// Collection stays off until this is true or `setConsent(true)` is called.
    public var consent: Bool

    public init(application: ArgosApplication, catalog: [String: [String]] = [:], consent: Bool = false) {
        self.application = application
        self.catalog = catalog
        self.consent = consent
    }
}

public enum ArgosConfigurationError: Error, Equatable {
    /// An application field is empty or longer than 128 UTF-8 bytes.
    case invalidApplicationField(String)
    /// A catalog path lists more than 100 values or a value over 128 UTF-8 bytes.
    case invalidCatalog(path: String)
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
}
