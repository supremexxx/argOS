import Foundation

/// Builds unfiltered error payloads. Messages are never read: the privacy filter
/// would replace them anyway.
enum ErrorReport {
    static let causeLimit = 8
    static let frameLimit = 256

    /// The error's Swift type, or the domain of an `NSError`, which includes
    /// bridged Foundation errors such as `URLError`.
    static func typeName(of error: any Error) -> String {
        let dynamic: Any.Type = type(of: error)
        if dynamic is NSError.Type {
            let domain = (error as NSError).domain
            return domain.isEmpty ? "NSError" : domain
        }
        // A type declared inside a function carries an address that changes with
        // each build.
        return String(reflecting: dynamic)
            .split(separator: ".")
            .filter { !$0.hasPrefix("(unknown context at ") }
            .joined(separator: ".")
    }

    /// A handled or unhandled Swift error. Swift errors carry no stack, so the
    /// only frame is the place that reported it.
    static func payload(of error: any Error, handled: Bool, file: String, function: String, line: UInt) -> JSONObject {
        var causes: [JSONValue] = []
        var next = (error as NSError).userInfo[NSUnderlyingErrorKey] as? any Error
        while let cause = next, causes.count < causeLimit {
            causes.append(.object(["type": .string(typeName(of: cause))]))
            next = (cause as NSError).userInfo[NSUnderlyingErrorKey] as? any Error
        }
        let frame = JSONValue.object(["function": .string(function), "file": .string(file), "line": .number(Double(line))])
        return payload(type: typeName(of: error), handled: handled, frames: [frame], causes: causes)
    }

    static func payload(of exception: NSException, handled: Bool) -> JSONObject {
        let frames = exception.callStackReturnAddresses.prefix(frameLimit).compactMap { frame(at: $0.uintValue) }
        return payload(type: exception.name.rawValue, handled: handled, frames: frames, causes: [])
    }

    /// The module that holds a return address, and the offset in that module.
    /// The offset does not change with address space randomization.
    static func frame(at address: UInt) -> JSONValue? {
        var info = Dl_info()
        guard let pointer = UnsafeRawPointer(bitPattern: address), dladdr(pointer, &info) != 0,
              let path = info.dli_fname, let base = info.dli_fbase else { return nil }
        let module = String(cString: path).split(separator: "/").last.map(String.init) ?? ""
        let start = UInt(bitPattern: base)
        guard !module.isEmpty, address >= start else { return nil }
        return .object(["module": .string(module), "address": .string("0x" + String(address - start, radix: 16))])
    }

    private static func payload(type: String, handled: Bool, frames: [JSONValue], causes: [JSONValue]) -> JSONObject {
        ["type": .string(type), "message": .string(""), "handled": .bool(handled), "frames": .array(frames), "causes": .array(causes)]
    }
}
