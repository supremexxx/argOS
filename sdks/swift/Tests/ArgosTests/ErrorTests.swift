import Foundation
import Testing
@testable import Argos

private struct CheckoutError: Error { let card: String }
private enum SignInError: Error { case refused(String) }

private let application = ArgosApplication(id: "example.test", release: "1.0", build: "1", environment: "test")

private func capture(_ catalog: [String: [String]] = [:], _ body: (ArgosClient) -> UUID?) throws -> [JSONObject] {
    let queue = MemoryEventQueue()
    let client = try ArgosClient(configuration: ArgosConfiguration(application: application, catalog: catalog, consent: true), queue: queue)
    client.start()
    #expect(body(client) != nil)
    #expect(!queue.events.contains { String(decoding: $0.body, as: UTF8.self).contains(canary) })
    return try queue.events.map { try #require(JSONValue.parse($0.body)?.object) }
}

private func list(_ value: JSONValue?, _ key: String) -> [String?] {
    (value?.array ?? []).map { $0.object?[key]?.string }
}

@Suite struct ErrorTests {
    @Test func typeNamesCarryNoValueAndNoLocalAddress() {
        struct Local: Error {}
        #expect(ErrorReport.typeName(of: CheckoutError(card: canary)) == "ArgosTests.CheckoutError")
        #expect(ErrorReport.typeName(of: SignInError.refused(canary)) == "ArgosTests.SignInError")
        #expect(ErrorReport.typeName(of: Local()).hasPrefix("ArgosTests.ErrorTests."))
        #expect(ErrorReport.typeName(of: Local()).hasSuffix(".Local"))
        #expect(!ErrorReport.typeName(of: Local()).contains("unknown context"))
        #expect(ErrorReport.typeName(of: NSError(domain: "ExampleDomain", code: 7)) == "ExampleDomain")
        // Foundation's bridged errors travel as NSError.
        #expect(ErrorReport.typeName(of: URLError(.timedOut)) == "NSURLErrorDomain")
    }

    @Test func aHandledErrorNamesItsTypeAndPlace() throws {
        let catalog = ["payload.type": ["ArgosTests.CheckoutError"], "payload.frames[].file": ["ArgosTests/ErrorTests.swift"],
                       "payload.frames[].function": ["aHandledErrorNamesItsTypeAndPlace()"]]
        let line: UInt = #line + 1
        let event = try #require(try capture(catalog) { $0.captureError(CheckoutError(card: canary)) }.first)
        #expect(event["event_type"]?.string == "error.handled")
        let payload = try #require(event["payload"]?.object)
        #expect(payload["type"]?.string == "ArgosTests.CheckoutError")
        #expect(payload["message"]?.string == "[redacted]")
        #expect(payload["handled"] == .bool(true))
        #expect(payload["causes"] == .array([]))
        #expect(payload["frames"] == .array([.object([
            "function": .string("aHandledErrorNamesItsTypeAndPlace()"), "file": .string("ArgosTests/ErrorTests.swift"), "line": .number(Double(line))
        ])]))
    }

    @Test func anUnhandledNSErrorKeepsItsUnderlyingTypes() throws {
        let inner = NSError(domain: "InnerDomain", code: 1, userInfo: [NSLocalizedDescriptionKey: canary])
        let outer = NSError(domain: "OuterDomain", code: 2, userInfo: [NSUnderlyingErrorKey: inner, NSLocalizedDescriptionKey: canary, "token": canary])
        let event = try #require(try capture(["payload.causes[].type": ["InnerDomain"]]) { $0.captureError(outer, handled: false) }.first)
        #expect(event["event_type"]?.string == "error.exception")
        #expect(event["payload"]?.object?["type"]?.string == "[redacted]")
        #expect(list(event["payload"]?.object?["causes"], "type") == ["InnerDomain"])
    }

    @Test func causesAreBounded() throws {
        var error = NSError(domain: "D", code: 0)
        for code in 1...20 { error = NSError(domain: "D", code: code, userInfo: [NSUnderlyingErrorKey: error]) }
        let event = try #require(try capture { $0.captureError(error) }.first)
        #expect(event["payload"]?.object?["causes"]?.array?.count == 8)
    }

    @Test func noErrorIsReadWithoutConsent() throws {
        let client = try ArgosClient(configuration: ArgosConfiguration(application: application))
        client.start()
        #expect(client.captureError(CheckoutError(card: canary)) == nil)
        #expect(client.status().pending == 0)
    }

    @Test func anExceptionKeepsModulesAndOffsets() throws {
        let exception = Thrown(name: NSExceptionName("ExampleException"), reason: canary, userInfo: ["token": canary])
        exception.addresses = Thread.callStackReturnAddresses
        let event = try #require(try capture(["payload.type": ["ExampleException"]]) { client in
            client.captureUncaught(exception)
            return UUID()
        }.first)
        #expect(event["event_type"]?.string == "error.exception")
        #expect(event["severity"]?.string == "fatal")
        let payload = try #require(event["payload"]?.object)
        #expect(payload["handled"] == .bool(false))
        #expect(payload["type"]?.string == "ExampleException")
        let frames = try #require(payload["frames"]?.array)
        #expect(!frames.isEmpty)
        for frame in frames {
            let frame = try #require(frame.object)
            // Unlisted modules are redacted; offsets stay.
            #expect(frame["module"]?.string == "[redacted]")
            #expect(frame["address"]?.string.map(Formats.isAddress) == true)
            #expect(frame["function"] == nil)
        }
    }

    @Test func offsetsAreRelativeToTheModule() throws {
        let address = try #require(Thread.callStackReturnAddresses.first).uintValue
        let frame = try #require(ErrorReport.frame(at: address)?.object)
        let text = try #require(frame["address"]?.string)
        let offset = try #require(UInt(text.dropFirst(2), radix: 16))
        #expect(offset > 0)
        #expect(offset < address)
        #expect(frame["module"]?.string?.contains("/") == false)
        #expect(ErrorReport.frame(at: 0) == nil)
    }
}

private final class Thrown: NSException, @unchecked Sendable {
    var addresses: [NSNumber] = []
    override var callStackReturnAddresses: [NSNumber] { addresses }
}
