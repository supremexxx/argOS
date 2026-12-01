import Foundation

/// A crash or hang report, before the privacy filter.
struct CrashReport: Sendable {
    struct Thread: Sendable {
        let id: String
        let frames: [JSONValue]
    }

    struct Module: Sendable, Equatable {
        let name: String
        let buildID: String?
    }

    /// The event type, such as `crash.native`.
    let type: String
    let severity: ArgosSeverity
    let category: String
    let source: String
    let confidence: String
    /// The faulting or blocked thread first.
    var threads: [Thread] = []
    var modules: [Module] = []

    var payload: JSONObject {
        [
            "category": .string(category), "source": .string(source), "confidence": .string(confidence),
            "threads": .array(threads.map { .object(["id": .string($0.id), "frames": .array($0.frames)]) }),
            "modules": .array(modules.map { module in
                var object: JSONObject = ["name": .string(module.name)]
                if let build = module.buildID { object.append("build_id", .string(build)) }
                return .object(object)
            })
        ]
    }
}

/// What the system reported about an earlier moment, possibly hours later.
struct SystemDiagnostic: Sendable {
    /// The period the system gathered it over.
    let begin: Date
    let end: Date
    /// The same for the same report, so that a second delivery is recognized.
    let fingerprint: String
    let report: CrashReport
}

protocol DiagnosticSource: AnyObject, Sendable {
    /// Calls `receive` with what the system reports, on a thread of its own and
    /// never before returning. May be started again after `stop`.
    func start(_ receive: @escaping @Sendable ([SystemDiagnostic]) -> Void)
    /// Returns without waiting for a call of `receive`.
    func stop()
}
