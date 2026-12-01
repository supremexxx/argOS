import Argos
import Darwin
import Foundation

/// What the SDK costs in this process. Runs once in a process of its own, so
/// that each figure is of a cold start; `ARGOS_SDK=off` measures the same
/// application without a client. Test Lab code, never part of a user build.
enum Bench {
    static func run(_ lab: Lab, reachedAt: Date, environment: [String: String]) async -> String {
        var report: [String: Any] = ["sdk": lab.client == nil ? "off" : "on"]
        if let initMilliseconds = lab.initMilliseconds { report["initMs"] = initMilliseconds }
        if let started = processStart() { report["startupMs"] = reachedAt.timeIntervalSince(started) * 1000 }
        report["footprintStartBytes"] = footprint()
        // The processor time of a quiet process, as a part of one core.
        let idle = environment["ARGOS_IDLE"].flatMap(Double.init) ?? 0
        if idle > 0 {
            let before = (cpu: processorMilliseconds(), at: DispatchTime.now().uptimeNanoseconds)
            try? await Task.sleep(nanoseconds: UInt64(idle * 1_000_000_000))
            let used = processorMilliseconds() - before.cpu
            let elapsed = Double(DispatchTime.now().uptimeNanoseconds - before.at) / 1_000_000
            report["idleSeconds"] = elapsed / 1000
            report["idleCpuPercent"] = used / elapsed * 100
        }
        let events = environment["ARGOS_BENCH_EVENTS"].flatMap(Int.init) ?? 1000
        if let client = lab.client, events > 0 {
            var micros: [Double] = []
            micros.reserveCapacity(events)
            for _ in 0..<events {
                let began = DispatchTime.now().uptimeNanoseconds
                client.captureLog(.warning, Lab.privateText, category: "checkout")
                micros.append(Double(DispatchTime.now().uptimeNanoseconds - began) / 1000)
            }
            micros.sort()
            report["captureMicrosP50"] = micros[micros.count / 2]
            report["captureMicrosP95"] = micros[Int(Double(micros.count - 1) * 0.95)]
            report["captureMicrosMax"] = micros[micros.count - 1]
            report["events"] = events
        }
        report["footprintLoadedBytes"] = footprint()
        if let client = lab.client {
            let status = client.status()
            report["pending"] = status.pending
            report["losses"] = status.losses
            report["captured"] = status.captured
            // The next launch starts from the same empty queue, not from the events of this one.
            client.setConsent(false)
        }
        let data = (try? JSONSerialization.data(withJSONObject: report, options: [.sortedKeys])) ?? Data()
        return String(decoding: data, as: UTF8.self)
    }

    /// The memory the system charges this process for, in bytes.
    static func footprint() -> Int64 {
        var info = task_vm_info_data_t()
        var count = mach_msg_type_number_t(MemoryLayout<task_vm_info_data_t>.size / MemoryLayout<integer_t>.size)
        let result = withUnsafeMutablePointer(to: &info) {
            $0.withMemoryRebound(to: integer_t.self, capacity: Int(count)) {
                task_info(mach_task_self_, task_flavor_t(TASK_VM_INFO), $0, &count)
            }
        }
        return result == KERN_SUCCESS ? Int64(info.phys_footprint) : -1
    }

    /// User and system time of every thread of the process so far.
    static func processorMilliseconds() -> Double {
        var usage = rusage()
        getrusage(RUSAGE_SELF, &usage)
        func milliseconds(_ time: timeval) -> Double { Double(time.tv_sec) * 1000 + Double(time.tv_usec) / 1000 }
        return milliseconds(usage.ru_utime) + milliseconds(usage.ru_stime)
    }

    /// When the system created this process.
    static func processStart() -> Date? {
        var info = kinfo_proc()
        var size = MemoryLayout<kinfo_proc>.stride
        var name: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, getpid()]
        guard sysctl(&name, UInt32(name.count), &info, &size, nil, 0) == 0 else { return nil }
        let time = info.kp_proc.p_un.__p_starttime
        return Date(timeIntervalSince1970: Double(time.tv_sec) + Double(time.tv_usec) / 1_000_000)
    }
}
