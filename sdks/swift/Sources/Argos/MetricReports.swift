import CryptoKit
import Foundation

/// Turns the call stacks of MetricKit into reports. Only positions in binaries
/// and their identities are kept: reasons, messages and memory descriptions are
/// never read.
///
/// The first frame of a tree is the innermost one and each sub-frame its caller,
/// as crashes of iOS 27 show on a device. Where a stack was sampled several times, the most frequent branch
/// is followed.
enum MetricReports {
    struct Frame: Equatable {
        var binaryName: String?
        var binaryID: String?
        var offset: UInt64?
    }

    /// The most frequent path from one of the roots, innermost first.
    static func path<Node>(_ roots: [Node], samples: (Node) -> Int, children: (Node) -> [Node]) -> [Node] {
        var output: [Node] = []
        var level = roots
        while output.count < ErrorReport.frameLimit {
            // The first of equal branches, whatever the order of comparison.
            guard var best = level.first else { break }
            for node in level.dropFirst() where samples(node) > samples(best) { best = node }
            output.append(best)
            level = children(best)
        }
        return output
    }

    static func crash(_ frames: [Frame]) -> CrashReport {
        report(type: "crash.native", severity: .fatal, category: "native", thread: "faulting", frames)
    }

    static func hang(_ frames: [Frame]) -> CrashReport {
        report(type: "crash.hang", severity: .warning, category: "hang", thread: "main", frames)
    }

    private static func report(type: String, severity: ArgosSeverity, category: String, thread: String,
                               _ frames: [Frame]) -> CrashReport {
        var modules: [CrashReport.Module] = []
        var entries: [JSONValue] = []
        for frame in frames {
            var entry = JSONObject()
            if let name = frame.binaryName, !name.isEmpty {
                entry.append("module", .string(name))
                if !modules.contains(where: { $0.name.isExactly(name) }) {
                    modules.append(CrashReport.Module(name: name, buildID: frame.binaryID))
                }
            }
            if let offset = frame.offset { entry.append("address", .string("0x" + String(offset, radix: 16))) }
            if !entry.isEmpty { entries.append(.object(entry)) }
        }
        return CrashReport(type: type, severity: severity, category: category, source: "metrickit", confidence: "high",
                           threads: entries.isEmpty ? [] : [CrashReport.Thread(id: thread, frames: entries)], modules: modules)
    }

    /// A diagnostic whose fingerprint covers its period, its content and
    /// whatever else tells it apart.
    static func diagnostic(_ report: CrashReport, begin: Date, end: Date, distinction: [String]) -> SystemDiagnostic {
        var content = [report.type, String(ArgosClient.milliseconds(begin)), String(ArgosClient.milliseconds(end))]
        content += distinction
        var bytes = Array(content.joined(separator: "\u{1F}").utf8)
        bytes += JSONValue.object(report.payload).encoded()
        let fingerprint = SHA256.hash(data: bytes).map { String(format: "%02x", $0) }.joined()
        return SystemDiagnostic(begin: begin, end: end, fingerprint: fingerprint, report: report)
    }

    // MARK: - The JSON form of MetricKit before iOS 27

    /// Frames deeper than this give no stack.
    private static let depth = 2_100

    /// The frames of the attributed thread, or of the first one, from
    /// `MXCallStackTree.jsonRepresentation()`. Empty when it cannot be read.
    static func frames(ofTree data: Data) -> [Frame] {
        // A tree nests twice for each frame, which needs a deep stack to read.
        onDeepStack {
            guard let tree = JSONValue.parse(Array(data), maximumDepth: depth)?.object,
                  let stacks = tree["callStacks"]?.array?.compactMap(\.object),
                  let stack = stacks.first(where: { $0["threadAttributed"] == .bool(true) }) ?? stacks.first,
                  let roots = stack["callStackRootFrames"]?.array?.compactMap(\.object) else { return [] }
            return path(roots, samples: { Int(whole($0["sampleCount"]) ?? 0) },
                        children: { $0["subFrames"]?.array?.compactMap(\.object) ?? [] })
                .map { node in
                    Frame(binaryName: node["binaryName"]?.string, binaryID: node["binaryUUID"]?.string,
                          offset: whole(node["offsetIntoBinaryTextSegment"]))
                }
        }
    }

    private static func whole(_ value: JSONValue?) -> UInt64? {
        guard case .number(let number)? = value, number >= 0, number <= 9_007_199_254_740_992 else { return nil }
        return UInt64(number)
    }

    private final class Result<Value>: @unchecked Sendable {
        var value: Value?
    }

    private static func onDeepStack<Value: Sendable>(_ work: @escaping @Sendable () -> Value) -> Value {
        let result = Result<Value>()
        let done = DispatchSemaphore(value: 0)
        let thread = Foundation.Thread {
            result.value = work()
            done.signal()
        }
        thread.stackSize = 8 * 1024 * 1024
        thread.start()
        done.wait()
        // The thread always sets it before signaling.
        return result.value!
    }
}

extension MetricReports.Frame: Sendable {}
