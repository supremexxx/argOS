import Foundation

/// The process-wide handler of uncaught Objective-C exceptions. It is installed
/// once, saves the report to the observing clients, then calls the handler that
/// was there before, so that the process ends as it would have. Swift traps and
/// signals do not pass through here.
enum UncaughtExceptions {
    private struct Observer {
        weak var client: ArgosClient?
    }

    private static let lock = NSLock()
    // `lock` guards the three variables below.
    nonisolated(unsafe) private static var observers: [Observer] = []
    nonisolated(unsafe) private static var previous: (@convention(c) (NSException) -> Void)?
    nonisolated(unsafe) private static var installed = false

    static func observe(_ client: ArgosClient) {
        lock.withLock {
            observers.removeAll { $0.client == nil }
            observers.append(Observer(client: client))
            guard !installed else { return }
            installed = true
            previous = NSGetUncaughtExceptionHandler()
            NSSetUncaughtExceptionHandler { UncaughtExceptions.handle($0) }
        }
    }

    static func forget(_ client: ArgosClient) {
        lock.withLock {
            observers.removeAll { $0.client == nil || $0.client === client }
        }
    }

    static func handle(_ exception: NSException) {
        // The process is failing: never wait for a lock without a limit.
        guard lock.lock(before: Date(timeIntervalSinceNow: 1)) else { return }
        let clients = observers.compactMap(\.client)
        let next = previous
        lock.unlock()
        for client in clients { client.captureUncaught(exception) }
        next?(exception)
    }
}
