import Foundation
#if canImport(UIKit) && !os(watchOS)
import UIKit
#endif

/// Tells a client when the application enters the foreground or the background,
/// from the notifications of UIKit. An application extension gets none and calls
/// the client itself.
final class LifecycleObserver: @unchecked Sendable {
    private weak var client: ArgosClient?
    private var tokens: [any NSObjectProtocol] = []

    init(client: ArgosClient) {
        self.client = client
        #if canImport(UIKit) && !os(watchOS)
        let center = NotificationCenter.default
        func observe(_ name: Notification.Name, _ action: @escaping @Sendable (ArgosClient) -> Void) {
            tokens.append(center.addObserver(forName: name, object: nil, queue: nil) { [weak client] _ in
                if let client { action(client) }
            })
        }
        observe(UIApplication.didBecomeActiveNotification) { $0.applicationEnteredForeground() }
        observe(UIApplication.willEnterForegroundNotification) { $0.applicationEnteredForeground() }
        observe(UIApplication.didEnterBackgroundNotification) {
            $0.applicationEnteredBackground()
            Self.sendBeforeSuspension($0)
        }
        // A client started after the launch learns where the application is.
        if Thread.isMainThread {
            MainActor.assumeIsolated { Self.reportCurrentState(to: client) }
        } else {
            DispatchQueue.main.async { [weak client] in
                if let client { MainActor.assumeIsolated { Self.reportCurrentState(to: client) } }
            }
        }
        #endif
    }

    func stop() {
        tokens.forEach(NotificationCenter.default.removeObserver)
        tokens.removeAll()
    }

    deinit { stop() }

    #if canImport(UIKit) && !os(watchOS)
    @MainActor
    private static func reportCurrentState(to client: ArgosClient) {
        // `UIApplication.shared` does not compile into an application extension.
        let selector = NSSelectorFromString("sharedApplication")
        guard UIApplication.responds(to: selector),
              let application = UIApplication.perform(selector)?.takeUnretainedValue() as? UIApplication,
              application.applicationState != .background else { return }
        client.applicationEnteredForeground()
    }

    /// Asks the system for a moment to send what is waiting. Nothing guarantees
    /// it is enough.
    private static func sendBeforeSuspension(_ client: ArgosClient) {
        let done = DispatchSemaphore(value: 0)
        ProcessInfo.processInfo.performExpiringActivity(withReason: "argos.flush") { expired in
            if expired {
                done.signal()
                return
            }
            Task {
                await client.flush()
                done.signal()
            }
            _ = done.wait(timeout: .now() + 10)
        }
    }
    #endif
}
