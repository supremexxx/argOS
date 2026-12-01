import Foundation

/// Notices that the main thread has stopped answering. It reports once for each
/// such period, as an estimate. It cannot read the blocked thread's stack. A
/// silence is always seen when it lasts six fifths of the threshold, and may be
/// missed when shorter.
final class Watchdog: @unchecked Sendable {
    /// The wait is cut into slices, and each counts for a bounded time, so that a
    /// process the system suspended is not taken for a blocked one.
    private static let slices = 10
    /// The thread is asked again this fraction of the threshold after answering.
    private static let pauses: TimeInterval = 5
    /// What a slice may count for, whatever it lasted: the system delays timers.
    private static let longestSlice: TimeInterval = 0.25

    private let threshold: TimeInterval
    private let post: @Sendable (@escaping @Sendable () -> Void) -> Void
    private let blocked: @Sendable () -> Void
    private let stopped = DispatchSemaphore(value: 0)
    private let lock = NSLock()
    private var running = true

    /// `post` asks the watched thread to run a task. `blocked` is called on the
    /// watchdog's thread while that thread is still blocked.
    init(threshold: TimeInterval, post: @escaping @Sendable (@escaping @Sendable () -> Void) -> Void,
         blocked: @escaping @Sendable () -> Void) {
        self.threshold = threshold
        self.post = post
        self.blocked = blocked
    }

    func start() {
        let thread = Thread { [self] in watch() }
        thread.name = "argos.watchdog"
        // The timers of a lower quality of service are delayed too much.
        thread.qualityOfService = .userInitiated
        thread.start()
    }

    func stop() {
        lock.withLock {
            guard running else { return }
            running = false
            stopped.signal()
        }
    }

    private var isRunning: Bool { lock.withLock { running } }

    private func watch() {
        let slice = threshold / Double(Self.slices)
        while isRunning {
            let answered = DispatchSemaphore(value: 0)
            post { answered.signal() }
            var waited: TimeInterval = 0
            var reported = false
            var before = DispatchTime.now()
            while isRunning, answered.wait(timeout: before + slice) == .timedOut {
                let after = DispatchTime.now()
                waited += min(Double(after.uptimeNanoseconds - before.uptimeNanoseconds) / 1e9,
                              max(2 * slice, Self.longestSlice))
                before = after
                if waited >= threshold, !reported, isRunning {
                    reported = true
                    blocked()
                }
            }
            _ = stopped.wait(timeout: .now() + threshold / Self.pauses)
        }
    }

    /// Whether a debugger, which stops threads, is attached to this process.
    static var isDebugged: Bool {
        var info = kinfo_proc()
        var size = MemoryLayout<kinfo_proc>.stride
        var name = [CTL_KERN, KERN_PROC, KERN_PROC_PID, getpid()]
        return sysctl(&name, UInt32(name.count), &info, &size, nil, 0) == 0 && info.kp_proc.p_flag & P_TRACED != 0
    }
}
