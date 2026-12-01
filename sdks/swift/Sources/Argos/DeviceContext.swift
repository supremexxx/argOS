import Foundation

/// The system and model of the device: no name, no identifier of the hardware.
enum DeviceContext {
    static let fields = ["os_name", "os_version", "model"]

    static func current() -> [String: String] {
        let version = ProcessInfo.processInfo.operatingSystemVersion
        var text = "\(version.majorVersion).\(version.minorVersion)"
        if version.patchVersion > 0 { text += ".\(version.patchVersion)" }
        #if os(macOS)
        let model = hardware("hw.model")
        let system = "macOS"
        #else
        // A simulator reports the machine it runs on.
        let model = ProcessInfo.processInfo.environment["SIMULATOR_MODEL_IDENTIFIER"] ?? hardware("hw.machine")
        let system = model.hasPrefix("iPad") ? "iPadOS" : "iOS"
        #endif
        return ["os_name": system, "os_version": text, "model": model]
    }

    private static func hardware(_ name: String) -> String {
        var size = 0
        guard sysctlbyname(name, nil, &size, nil, 0) == 0, size > 0 else { return "" }
        var value = [CChar](repeating: 0, count: size)
        guard sysctlbyname(name, &value, &size, nil, 0) == 0 else { return "" }
        return String(decoding: value.prefix { $0 != 0 }.map { UInt8(bitPattern: $0) }, as: UTF8.self)
    }
}
