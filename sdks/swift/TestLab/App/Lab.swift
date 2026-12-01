import Argos
import Foundation

/// A synthetic error of the Test Lab.
struct CheckoutError: Error {
    let note = "synthetic private message"
}

/// The client under test, configured by the launch environment. Test Lab code
/// provokes failures and must never ship in a user build.
final class Lab: Sendable {
    static let privateText = "synthetic private message"

    let client: ArgosClient?
    let problem: String?
    /// What creating and starting the client took, or nil without one.
    let initMilliseconds: Double?

    init(environment: [String: String]) {
        let began = DispatchTime.now().uptimeNanoseconds
        // Measured against a build without the SDK: no client is made.
        guard environment["ARGOS_SDK"] != "off" else {
            client = nil
            problem = nil
            initMilliseconds = nil
            return
        }
        var destination: ArgosDestination?
        if let endpoint = environment["ARGOS_ENDPOINT"].flatMap(URL.init(string:)), let key = environment["ARGOS_KEY"] {
            let authority = environment["ARGOS_CA"].flatMap { $0.isEmpty ? nil : Data(base64Encoded: $0) }
            destination = ArgosDestination(endpoint: endpoint, collectionKey: key, trustedCertificates: authority.map { [$0] } ?? [])
        }
        let configuration = ArgosConfiguration(
            application: ArgosApplication(id: "argos.testlab", release: "1.0", build: "1", environment: "test"),
            catalog: [
                "payload.type": ["ArgosTestLab.CheckoutError", "TestLabException"],
                "payload.frames[].file": ["ArgosTestLab/Lab.swift"],
                "payload.frames[].function": ["checkout()"],
                "payload.frames[].module": ["ArgosTestLab"],
                // What a crash that MetricKit reports shows of this application.
                "payload.threads[].frames[].module": ["ArgosTestLab"],
                "payload.modules[].name": ["ArgosTestLab"],
                "payload.category": ["checkout"],
                "payload.screen": ["Checkout"],
                "breadcrumbs[].name": ["Checkout", "checkout.open"],
                "attributes.phase": ["checkout"],
                "payload.route": ["/items/{item}"],
                "payload.name": ["checkout", "payment", "tapped"],
                "payload.definition": ["onboarding"],
                "payload.version": ["1"],
                "payload.step": ["profile", "avatar"]
            ],
            consent: environment["ARGOS_CONSENT"] != "false",
            destination: destination,
            captureUncaughtExceptions: true,
            deviceContext: environment["ARGOS_DEVICE"] == "true",
            // Off unless asked, so that a scenario holds only what it captures.
            trackLifecycle: environment["ARGOS_LIFECYCLE"] == "true",
            automaticSessions: environment["ARGOS_LIFECYCLE"] == "true",
            sessionTimeout: environment["ARGOS_SESSION_TIMEOUT"].flatMap(Double.init) ?? 30 * 60,
            captureSystemDiagnostics: environment["ARGOS_DIAGNOSTICS"] == "true",
            detectHangs: environment["ARGOS_HANGS"] == "true",
            hangThreshold: (environment["ARGOS_HANG_THRESHOLD"].flatMap(Double.init) ?? 5000) / 1000,
            captureNetwork: environment["ARGOS_NETWORK"] == "true",
            capturePerformance: environment["ARGOS_PERFORMANCE"] == "true",
            captureTraces: environment["ARGOS_TRACES"] == "true",
            traceSampleRate: environment["ARGOS_TRACE_RATE"].flatMap(Double.init) ?? 1,
            captureFlows: environment["ARGOS_FLOWS"] == "true",
            remoteConfiguration: environment["ARGOS_REMOTE"] == "true",
            sendDiagnostics: environment["ARGOS_SELF_DIAGNOSTICS"] == "true")
        do {
            let client = try ArgosClient(configuration: configuration)
            client.start()
            self.client = client
            problem = nil
            initMilliseconds = Double(DispatchTime.now().uptimeNanoseconds - began) / 1_000_000
        } catch {
            client = nil
            problem = String(describing: error)
            initMilliseconds = nil
        }
    }

    func checkout() {
        do {
            throw CheckoutError()
        } catch {
            client?.captureError(error)
        }
    }

    /// Asks for addresses and records the requests from the system's metrics.
    func requests(to target: String) async {
        guard let client else { return }
        let delegate = ArgosNetworkDelegate(client: client)
        let session = URLSession(configuration: .ephemeral)
        defer { session.finishTasksAndInvalidate() }
        for address in ["\(target)/items/42?token=synthetic-private-token", "\(target)/accounts/synthetic-private-account",
                        "http://127.0.0.1:9/items/synthetic-private-account"] {
            guard let url = URL(string: address) else { continue }
            _ = try? await session.data(from: url, delegate: delegate)
        }
    }

    /// Asks for an address within a span, and records the request with it.
    func request(_ address: String, in span: ArgosSpan) async {
        guard let client, let url = URL(string: address) else { return }
        let timed = client.startRequest(url: url, span: span)
        if let (_, response) = try? await URLSession.shared.data(from: url), let status = (response as? HTTPURLResponse)?.statusCode {
            timed.succeed(status: status)
        } else {
            timed.fail(.connection)
        }
    }

    func log() {
        client?.captureLog(.warning, Self.privateText, category: "checkout")
    }

    /// Keeps the main thread busy, as a frozen screen would.
    @MainActor
    func block(milliseconds: Double = 7000) {
        Thread.sleep(forTimeInterval: milliseconds / 1000)
    }

    /// Ends the process with a Swift trap, which only the system reports.
    func trap() {
        fatalError(Self.privateText)
    }

    /// Ends the process with an exception nothing catches.
    func raise() {
        DispatchQueue.main.async {
            NSException(name: NSExceptionName("TestLabException"), reason: Self.privateText, userInfo: nil).raise()
        }
    }

    func summary() -> String {
        guard let client else { return problem ?? "no client" }
        let status = client.status()
        let fields: [String: Any] = [
            "state": status.state.rawValue, "consent": status.consent, "pending": status.pending,
            "losses": status.losses, "storageFailures": status.storageFailures, "suspended": status.suspended,
            "configurationVersion": status.configurationVersion, "captured": status.captured,
            "deliveryFailures": status.deliveryFailures
        ]
        let data = (try? JSONSerialization.data(withJSONObject: fields, options: [.sortedKeys])) ?? Data()
        return String(decoding: data, as: UTF8.self)
    }
}

/// Runs one scenario named by the launch environment, prints the result on a
/// line of its own and ends the process, except for `hold`, `session`,
/// `performance`, `flow`, `crash` and `trap`.
enum Scenario {
    static func run(_ name: String, in lab: Lab, environment: [String: String]) async {
        let reached = Date()
        // What the server says comes before what the scenario does.
        if environment["ARGOS_REMOTE"] == "true" { await lab.client?.refreshConfiguration() }
        let count = environment["ARGOS_COUNT"].flatMap(Int.init) ?? 1
        let seconds = environment["ARGOS_WAIT"].flatMap(Double.init) ?? 20
        switch name {
        case "capture", "hold":
            // One handled error, then `ARGOS_COUNT` log entries.
            lab.checkout()
            for _ in 0..<count { lab.log() }
            if name == "capture" { await lab.client?.flush() }
        case "deliver":
            let deadline = Date(timeIntervalSinceNow: seconds)
            while let client = lab.client, Date() < deadline {
                let status = await client.flush()
                if status.pending == 0 || status.suspended { break }
                try? await Task.sleep(nanoseconds: 250_000_000)
            }
        // An answered request, a missing page and a server that is not there.
        case "network":
            await lab.requests(to: environment["ARGOS_TARGET"] ?? "")
            // The metrics of the last request may follow its end.
            try? await Task.sleep(nanoseconds: 1_000_000_000)
            await lab.client?.flush()
        // Some seconds in front, with the main thread held once for longer than
        // a frozen frame.
        case "performance":
            try? await Task.sleep(nanoseconds: 1_000_000_000)
            await lab.block(milliseconds: 900)
            try? await Task.sleep(nanoseconds: 2_000_000_000)
        // A trace of two spans and a request made within it.
        case "trace":
            if let client = lab.client {
                let root = client.startTrace("checkout")
                let child = client.startSpan("payment", parent: root)
                await lab.request((environment["ARGOS_TARGET"] ?? "") + "/items/42", in: child)
                child.end(status: .ok)
                root.end(status: .ok)
                await client.flush()
            }
        // Three flows: one completed, one abandoned, one left open, and a named event.
        case "flow":
            if let client = lab.client {
                if let flow = client.startFlow("onboarding", version: "1") {
                    flow.step("profile")
                    flow.step("avatar")
                    flow.complete()
                }
                if let flow = client.startFlow("onboarding", version: "1") {
                    flow.step("profile")
                    flow.abandon()
                }
                client.startFlow("onboarding", version: "1")?.step("profile")
                client.captureEvent("tapped")
                await client.flush()
            }
        case "context":
            lab.client?.setAttribute(.phase, "checkout")
            lab.client?.captureScreen("Checkout")
            lab.client?.addBreadcrumb("checkout.open")
            lab.checkout()
            await lab.client?.flush()
        case "withdraw":
            lab.client?.setConsent(false)
            lab.client?.setConsent(true)
            await lab.client?.flush()
        case "block":
            await lab.block(milliseconds: environment["ARGOS_BLOCK"].flatMap(Double.init) ?? 7000)
            await lab.client?.flush()
        // The cost of the SDK in this process, printed as one line.
        case "bench":
            print("ARGOS_BENCH " + (await Bench.run(lab, reachedAt: reached, environment: environment)))
            fflush(stdout)
            exit(0)
        // A burst of events at once, delivered when `ARGOS_WAIT` says so.
        case "burst":
            for _ in 0..<count { lab.log() }
            if environment["ARGOS_DELIVER"] != "false" { await lab.client?.flush() }
        case "crash":
            lab.raise()
            return
        case "trap":
            lab.trap()
        default:
            break
        }
        print("ARGOS_RESULT " + lab.summary())
        fflush(stdout)
        if !["hold", "session", "performance", "flow"].contains(name) { exit(0) }
    }
}
