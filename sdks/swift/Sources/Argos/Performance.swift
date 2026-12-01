import Foundation

/// What a platform observes while the application is in the foreground.
enum PerformanceSample: Sendable {
    /// A frame that took `duration`, in seconds; it is slow beyond `budget`.
    case frame(duration: TimeInterval, budget: TimeInterval)
    /// The memory the process holds, in bytes.
    case memory(UInt64)
    case memoryWarning
    /// The first frame of this process, so long after its creation.
    case firstFrame(sinceProcessStart: TimeInterval)
}

protocol PerformanceSource: AnyObject, Sendable {
    /// How frames, memory and warnings are measured, as written in the events.
    var frameMethod: String { get }
    var memoryMethod: String { get }
    var warningMethod: String { get }
    /// Seconds of processor time the process has used.
    var processorTime: TimeInterval { get }
    /// Seconds on a monotonic clock.
    var uptime: TimeInterval { get }
    var memory: UInt64? { get }
    /// Observes until `stop`, and never calls `observe` before returning. The
    /// first frame is given away from the main thread.
    func start(_ observe: @escaping @Sendable (PerformanceSample) -> Void)
    func stop()
}

/// One value to report.
struct Measure: Sendable, Equatable {
    let type: String
    let metric: String
    let value: Double
    let unit: String
    let method: String
    let milliseconds: Double

    var payload: JSONObject {
        [
            "metric": .string(metric), "value": .number(value), "unit": .string(unit), "method": .string(method),
            "period_ms": .number(milliseconds), "coverage": .number(1)
        ]
    }

    static let metrics = ["startup.cold", "frames.slow", "frames.frozen", "memory.peak", "memory.warnings", "cpu.usage"]
    static let units = ["ms", "%", "bytes", "1"]
    static let startupMethod = "process_to_first_frame"
    static let processorMethod = "process_time"

    static func startup(_ seconds: TimeInterval) -> Measure {
        let milliseconds = (seconds * 1000).rounded()
        return Measure(type: "performance.startup", metric: "startup.cold", value: milliseconds, unit: "ms",
                       method: startupMethod, milliseconds: milliseconds)
    }
}

/// Gathers one period in the foreground. Safe from any thread.
final class PerformancePeriod: @unchecked Sendable {
    /// A shorter period says too little.
    static let shortest: TimeInterval = 1
    /// A frame is frozen beyond this.
    static let frozen: TimeInterval = 0.7

    private let started: TimeInterval
    private let processorAtStart: TimeInterval
    private let lock = NSLock()
    // `lock` guards the properties below.
    private var frames = 0
    private var slow = 0
    private var frozen = 0
    private var peak: UInt64?
    private var warnings = 0

    init(uptime: TimeInterval, processorTime: TimeInterval) {
        started = uptime
        processorAtStart = processorTime
    }

    func add(_ sample: PerformanceSample) {
        lock.withLock {
            switch sample {
            case let .frame(duration, budget):
                frames += 1
                if duration > budget { slow += 1 }
                if duration > Self.frozen { frozen += 1 }
            case .memory(let bytes):
                peak = max(peak ?? 0, bytes)
            case .memoryWarning:
                warnings += 1
            // Reported at once, not with the period.
            case .firstFrame:
                break
            }
        }
    }

    /// What the period says when it ends now.
    func measures(uptime: TimeInterval, processorTime: TimeInterval, source: any PerformanceSource) -> [Measure] {
        let seconds = uptime - started
        guard seconds >= Self.shortest else { return [] }
        let milliseconds = (seconds * 1000).rounded()
        return lock.withLock {
            var output: [Measure] = []
            func add(_ type: String, _ metric: String, _ value: Double, _ unit: String, _ method: String) {
                output.append(Measure(type: "performance." + type, metric: metric, value: (value * 100).rounded() / 100,
                                      unit: unit, method: method, milliseconds: milliseconds))
            }
            if frames > 0 {
                add("render", "frames.slow", Double(slow) * 100 / Double(frames), "%", source.frameMethod)
                add("render", "frames.frozen", Double(frozen) * 100 / Double(frames), "%", source.frameMethod)
            }
            if let peak { add("memory", "memory.peak", Double(peak), "bytes", source.memoryMethod) }
            add("memory", "memory.warnings", Double(warnings), "1", source.warningMethod)
            add("cpu", "cpu.usage", max(0, processorTime - processorAtStart) * 100 / seconds, "%", Measure.processorMethod)
            return output
        }
    }
}
