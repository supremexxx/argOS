#if os(iOS)
import Foundation
import QuartzCore
import UIKit

/// Frames from the display link, the footprint of the process and the memory
/// warnings of UIKit.
final class SystemPerformanceSource: NSObject, PerformanceSource, @unchecked Sendable {
    /// Seconds between two readings of the memory.
    private static let memoryInterval: TimeInterval = 10
    /// A launch the system prepared in advance, or one that took longer than
    /// this, does not say how long the user waited.
    private static let longestLaunch: TimeInterval = 60

    let frameMethod = "display_link"
    let memoryMethod = "phys_footprint"
    let warningMethod = "memory_warnings"

    private let lock = NSLock()
    /// The observation in progress, guarded by `lock`.
    private var generation = 0
    private var observing = false
    private var activation: (any NSObjectProtocol)?
    // Used on the main thread only.
    private var link: CADisplayLink?
    private var warnings: (any NSObjectProtocol)?
    private var observe: (@Sendable (PerformanceSample) -> Void)?
    private var previous: CFTimeInterval = 0
    /// How long the refresh that follows `previous` was meant to last.
    private var interval: CFTimeInterval = 0
    private var lastMemory: CFTimeInterval = 0

    /// Whether the first frame of this process may still be measured. Used on the
    /// main thread only.
    nonisolated(unsafe) private static var launchPending = ProcessInfo.processInfo.environment["ActivePrewarm"] != "1"

    override init() {
        super.init()
        // The launch can be timed only if observation covers it. It cannot when
        // the system started the process in the background, when the client is
        // created once the application is already active, or when the
        // application becomes active while nothing observes.
        activation = NotificationCenter.default.addObserver(forName: UIApplication.didBecomeActiveNotification,
                                                            object: nil, queue: nil) { [weak self] _ in
            // After the client had its turn to start observing.
            DispatchQueue.main.async { self?.endUnobservedLaunch() }
        }
        DispatchQueue.main.async {
            MainActor.assumeIsolated {
                if Self.applicationState != .inactive { Self.launchPending = false }
            }
        }
    }

    deinit {
        if let activation { NotificationCenter.default.removeObserver(activation) }
    }

    private func endUnobservedLaunch() {
        if !lock.withLock({ observing }) { Self.launchPending = false }
    }

    var processorTime: TimeInterval { Double(clock_gettime_nsec_np(CLOCK_PROCESS_CPUTIME_ID)) / 1e9 }
    var uptime: TimeInterval { Double(DispatchTime.now().uptimeNanoseconds) / 1e9 }

    var memory: UInt64? {
        var info = task_vm_info_data_t()
        var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<natural_t>.size)
        let result = withUnsafeMutablePointer(to: &info) { pointer in
            pointer.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), $0, &count)
            }
        }
        return result == KERN_SUCCESS ? info.phys_footprint : nil
    }

    func start(_ observe: @escaping @Sendable (PerformanceSample) -> Void) {
        let current = lock.withLock {
            generation += 1
            observing = true
            return generation
        }
        DispatchQueue.main.async { [self] in
            guard lock.withLock({ generation == current }) else { return }
            release()
            self.observe = observe
            previous = 0
            lastMemory = CACurrentMediaTime()
            let link = CADisplayLink(target: self, selector: #selector(tick))
            link.add(to: .main, forMode: .common)
            self.link = link
            warnings = NotificationCenter.default.addObserver(forName: UIApplication.didReceiveMemoryWarningNotification,
                                                              object: nil, queue: nil) { _ in observe(.memoryWarning) }
        }
    }

    func stop() {
        let current = lock.withLock {
            generation += 1
            observing = false
            return generation
        }
        DispatchQueue.main.async { [self] in
            if lock.withLock({ generation == current }) { release() }
        }
    }

    /// On the main thread. The display link keeps its target until then.
    private func release() {
        link?.invalidate()
        link = nil
        if let warnings { NotificationCenter.default.removeObserver(warnings) }
        warnings = nil
        observe = nil
    }

    @objc private func tick(_ link: CADisplayLink) {
        guard let observe else { return }
        if Self.launchPending {
            Self.launchPending = false
            if let elapsed = Self.sinceProcessStart, elapsed > 0, elapsed <= Self.longestLaunch {
                DispatchQueue.global(qos: .utility).async { observe(.firstFrame(sinceProcessStart: elapsed)) }
            }
        }
        // A frame is late once it misses its refresh by half of one. The rate
        // can change, so each is held to the refresh that was planned for it.
        if previous > 0, interval > 0 { observe(.frame(duration: link.timestamp - previous, budget: interval * 1.5)) }
        previous = link.timestamp
        interval = link.targetTimestamp - link.timestamp
        if link.timestamp - lastMemory >= Self.memoryInterval {
            lastMemory = link.timestamp
            if let memory { observe(.memory(memory)) }
        }
    }

    /// Seconds since the system created this process.
    private static var sinceProcessStart: TimeInterval? {
        var info = kinfo_proc()
        var size = MemoryLayout<kinfo_proc>.stride
        var name = [CTL_KERN, KERN_PROC, KERN_PROC_PID, getpid()]
        guard sysctl(&name, UInt32(name.count), &info, &size, nil, 0) == 0 else { return nil }
        let start = info.kp_proc.p_un.__p_starttime
        return Date().timeIntervalSince1970 - (Double(start.tv_sec) + Double(start.tv_usec) / 1e6)
    }

    @MainActor
    private static var applicationState: UIApplication.State? {
        // `UIApplication.shared` does not compile into an application extension.
        let selector = NSSelectorFromString("sharedApplication")
        guard UIApplication.responds(to: selector),
              let application = UIApplication.perform(selector)?.takeUnretainedValue() as? UIApplication else { return nil }
        return application.applicationState
    }
}
#endif
