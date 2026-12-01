import SwiftUI

@main
struct ArgosTestLabApp: App {
    private let lab = Lab(environment: ProcessInfo.processInfo.environment)

    var body: some Scene {
        WindowGroup {
            LabView(lab: lab)
        }
    }
}

struct LabView: View {
    let lab: Lab
    @State private var summary = ""
    @State private var consent = ProcessInfo.processInfo.environment["ARGOS_CONSENT"] != "false"

    var body: some View {
        List {
            Section("argOS Test Lab") {
                Toggle("Consent", isOn: $consent)
                Button("Capture a handled error") { act(lab.checkout) }
                Button("Capture a log entry") { act(lab.log) }
                Button("Send now") {
                    Task {
                        await lab.client?.flush()
                        summary = lab.summary()
                    }
                }
                Button("Raise an uncaught exception", role: .destructive) { lab.raise() }
            }
            Section("Status") {
                Text(summary).font(.system(.footnote, design: .monospaced))
            }
        }
        .onChange(of: consent) { granted in act { lab.client?.setConsent(granted) } }
        .task {
            summary = lab.summary()
            let environment = ProcessInfo.processInfo.environment
            if let name = environment["ARGOS_SCENARIO"] {
                await Scenario.run(name, in: lab, environment: environment)
                summary = lab.summary()
            }
        }
    }

    private func act(_ action: () -> Void) {
        action()
        summary = lab.summary()
    }
}
