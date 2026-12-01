import Testing
@testable import Argos

@Suite struct DeliveryVectorTests {
    @Test func vectorsAreAllRead() {
        #expect(Vectors.cases("delivery.json").count >= 100)
    }

    @Test(arguments: Vectors.cases("delivery.json"))
    func decisionsMatchTheReference(vector: Vector) throws {
        let snapshot = try #require(vector["snapshot"]?.object)
        let entries = try #require(snapshot["entries"]?.array).map { value in
            let entry = try #require(value.object)
            return Delivery.Entry(eventID: try #require(entry["event_id"]?.string), queuedAt: try integer(entry["queuedAt"]))
        }
        let request = Delivery.Snapshot(envelopeID: try #require(snapshot["envelopeId"]?.string), entries: entries)
        var response: Delivery.Response?
        if let answer = vector["response"]?.object {
            let body = (answer["body"]?.string ?? "") + String(repeating: " ", count: Int(answer["pad"]?.number ?? 0))
            response = Delivery.Response(status: Int(try integer(answer["status"])), body: Array(body.utf8), retryAfter: answer["retryAfter"]?.string)
        }
        let run = {
            try Delivery.plan(request, response: response, attempt: Int(try integer(vector["attempt"])),
                              now: try integer(vector["now"]), random: try #require(vector["random"]?.number))
        }
        if let name = vector["error"]?.string {
            let failure = try #require(Delivery.Failure(rawValue: name))
            #expect(throws: failure) { try run() }
            return
        }
        let expected = try #require(vector["expected"]?.object)
        let decisions = try #require(expected["decisions"]?.array).map { value in
            let decision = try #require(value.object)
            let action = try #require(decision["action"]?.string)
            return Delivery.Decision(
                eventID: try #require(decision["event_id"]?.string),
                action: try #require(Delivery.Action(rawValue: action)),
                code: decision["code"]?.string,
                retryAt: try decision["retryAt"].map(integer),
                expiresAt: try decision["expiresAt"].map(integer))
        }
        let batches = try #require(expected["batches"]?.array).map { $0.array?.compactMap(\.string) ?? [] }
        #expect(try run() == Delivery.Plan(decisions: decisions, batches: batches))
    }

    private func integer(_ value: JSONValue?) throws -> Int64 {
        Int64(try #require(value?.number))
    }

    @Test func httpDates() {
        let now: Int64 = 784_111_000_000
        #expect(Delivery.retryAfterMilliseconds("Sun, 06 Nov 1994 08:49:37 GMT", now: now) == 777_000)
        #expect(Delivery.retryAfterMilliseconds("Tue, 29 Feb 2028 00:00:00 GMT", now: 1_835_395_199_000) == 1_000)
        #expect(Delivery.retryAfterMilliseconds("Sun, 06 Nov 1994 08:49:60 GMT", now: now) == 0)
        #expect(Delivery.retryAfterMilliseconds(nil, now: now) == 0)
    }
}
