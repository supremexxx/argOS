#if os(iOS)
import Foundation
import MetricKit

/// The diagnostics of MetricKit: the interface of iOS 27, and before it the
/// subscription of `MXMetricManager`. The system delivers them when it chooses.
enum MetricKitSource {
    static func system() -> any DiagnosticSource {
        if #available(iOS 27.0, *) { return ReportedDiagnosticSource() }
        return SubscribedDiagnosticSource()
    }
}

@available(iOS 27.0, *)
final class ReportedDiagnosticSource: DiagnosticSource, @unchecked Sendable {
    private let lock = NSLock()
    private var task: Task<Void, Never>?

    func start(_ receive: @escaping @Sendable ([SystemDiagnostic]) -> Void) {
        let created = Task.detached(priority: .utility) {
            let manager = MetricManager()
            for await report in manager.diagnosticReports {
                if let diagnostic = Self.diagnostic(report) { receive([diagnostic]) }
            }
        }
        lock.withLock { task = created }
    }

    func stop() {
        lock.withLock {
            task?.cancel()
            task = nil
        }
    }

    static func diagnostic(_ report: DiagnosticReport) -> SystemDiagnostic? {
        let content: CrashReport
        var distinction = [report.environment.pid.map { String($0) } ?? ""]
        switch report.result {
        case .crash(let crash):
            content = MetricReports.crash(frames(crash.callStackTree))
            distinction += [crash.exceptionType.map { String($0) } ?? "", crash.signal.map { String($0) } ?? ""]
        case .hang(let hang):
            content = MetricReports.hang(frames(hang.callStackTree))
            distinction.append(String(hang.hangDuration.converted(to: .milliseconds).value))
        // Resource and launch diagnostics are not crash reports.
        default:
            return nil
        }
        return MetricReports.diagnostic(content, begin: report.timeRange.start, end: report.timeRange.end,
                                        distinction: distinction)
    }

    private static func frames(_ tree: CallStackTree) -> [MetricReports.Frame] {
        let threads = tree.callStackThreads
        guard let thread = threads.first(where: { $0.threadAttributed == true }) ?? threads.first else { return [] }
        return MetricReports.path(Array(thread.rootFrames), samples: { $0.sampleCount ?? 0 },
                                  children: { Array($0.subFrames) })
            .map { frame in
                MetricReports.Frame(binaryName: frame.binaryName(from: tree), binaryID: frame.binaryUUID?.uuidString,
                                    offset: frame.offsetIntoBinaryTextSegment)
            }
    }
}

private final class SubscribedDiagnosticSource: NSObject, DiagnosticSource, MXMetricManagerSubscriber, @unchecked Sendable {
    private let lock = NSLock()
    private var receive: (@Sendable ([SystemDiagnostic]) -> Void)?
    /// Orders the calls to MetricKit away from the caller, which holds a lock.
    private let calls = DispatchQueue(label: "argos.metrickit", qos: .utility)

    func start(_ receive: @escaping @Sendable ([SystemDiagnostic]) -> Void) {
        lock.withLock { self.receive = receive }
        calls.async { [self] in
            MXMetricManager.shared.add(self)
            // What arrived before this subscription; the client recognizes repeats.
            didReceive(MXMetricManager.shared.pastDiagnosticPayloads)
        }
    }

    func stop() {
        lock.withLock { receive = nil }
        calls.async { [self] in MXMetricManager.shared.remove(self) }
    }

    func didReceive(_ payloads: [MXDiagnosticPayload]) {
        guard let receive = lock.withLock({ receive }) else { return }
        var found: [SystemDiagnostic] = []
        for payload in payloads {
            func add(_ report: CrashReport, _ distinction: [String]) {
                found.append(MetricReports.diagnostic(report, begin: payload.timeStampBegin, end: payload.timeStampEnd,
                                                      distinction: distinction))
            }
            // Equal reports of one period differ by their rank.
            for (rank, crash) in (payload.crashDiagnostics ?? []).enumerated() {
                let frames = MetricReports.frames(ofTree: crash.callStackTree.jsonRepresentation())
                add(MetricReports.crash(frames),
                    [String(rank), crash.exceptionType?.stringValue ?? "", crash.signal?.stringValue ?? ""])
            }
            for (rank, hang) in (payload.hangDiagnostics ?? []).enumerated() {
                let frames = MetricReports.frames(ofTree: hang.callStackTree.jsonRepresentation())
                add(MetricReports.hang(frames),
                    [String(rank), String(hang.hangDuration.converted(to: .milliseconds).value)])
            }
        }
        if !found.isEmpty { receive(found) }
    }
}
#endif
