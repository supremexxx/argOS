import CryptoKit
import Foundation

/// Exclusive use of one queue directory in this process, so that two clients do
/// not send the same events.
final class QueueDirectory: @unchecked Sendable {
    private static let lock = NSLock()
    nonisolated(unsafe) private static var held: Set<String> = []

    let url: URL
    private var released = false

    /// One queue for each server origin, application and environment, so that
    /// events never reach another destination and survive a key rotation.
    static func standard(origin: String, application: ArgosApplication) throws -> URL {
        guard let support = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask).first else {
            throw ArgosConfigurationError.queueUnavailable
        }
        let identity = [origin, application.id, application.environment].joined(separator: "\n")
        let name = SHA256.hash(data: Data(identity.utf8)).prefix(16).map { String(format: "%02x", $0) }.joined()
        return support.appendingPathComponent("argos", isDirectory: true).appendingPathComponent(name, isDirectory: true)
    }

    init(claiming url: URL) throws {
        self.url = url
        let claimed = Self.lock.withLock { Self.held.insert(url.standardizedFileURL.path).inserted }
        guard claimed else {
            released = true
            throw ArgosConfigurationError.queueInUse
        }
    }

    func release() {
        Self.lock.withLock {
            guard !released else { return }
            released = true
            Self.held.remove(url.standardizedFileURL.path)
        }
    }

    deinit { release() }
}
