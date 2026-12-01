// Port of `protocol/contracts/v1/acknowledgment.mjs`: pure decisions about one
// request. Nothing here sends or stores. Times are Unix milliseconds.

enum Delivery {
    static let timeoutMilliseconds: Int64 = 15_000
    static let flushMilliseconds: Int64 = 30_000
    static let retentionMilliseconds: Int64 = 7 * 24 * 3600 * 1000
    static let acknowledgmentBytes = 64 * 1024
    static let batchEvents = 100
    private static let safeInteger: Int64 = 9_007_199_254_740_991

    struct Entry: Sendable {
        let eventID: String
        let queuedAt: Int64
    }

    /// The events of one request, taken from the queue of one project and key.
    struct Snapshot: Sendable {
        let envelopeID: String
        let entries: [Entry]
    }

    /// An HTTP answer. A transport failure or timeout has no response.
    struct Response: Sendable {
        let status: Int
        var body: [UInt8] = []
        var retryAfter: String? = nil
    }

    enum Action: String, Sendable {
        case ack, loss, retry, isolate, split, hold
        case awaitExpiry = "await_expiry"
        case suspendKey = "suspend_key"
        case checkEncoding = "check_encoding"
    }

    struct Decision: Sendable, Equatable {
        let eventID: String
        let action: Action
        var code: String? = nil
        var retryAt: Int64? = nil
        var expiresAt: Int64? = nil
    }

    struct Plan: Sendable, Equatable {
        let decisions: [Decision]
        /// The groups of event IDs to send after a request that was too large.
        let batches: [[String]]
    }

    enum Failure: String, Error {
        case invalidSnapshot = "invalid_snapshot"
        case invalidJitter = "invalid_jitter"
    }

    private enum Row {
        case accepted, duplicate, rejected(String), retryable
    }

    static func plan(_ snapshot: Snapshot, response: Response?, attempt: Int = 0, now: Int64, random: Double) throws -> Plan {
        guard Formats.isUUID(snapshot.envelopeID), (1...batchEvents).contains(snapshot.entries.count),
              (-safeInteger...safeInteger).contains(now), attempt >= 0,
              snapshot.entries.allSatisfy({ Formats.isUUID($0.eventID) && (-safeInteger...safeInteger).contains($0.queuedAt) })
        else { throw Failure.invalidSnapshot }
        guard random >= 0, random <= 1 else { throw Failure.invalidJitter }

        var seen: Set<String> = []
        var repeated: Set<String> = []
        for entry in snapshot.entries where !seen.insert(entry.eventID).inserted { repeated.insert(entry.eventID) }

        let rows = response?.status == 200 ? rows(in: response?.body ?? [], envelopeID: snapshot.envelopeID) : [:]
        let nominal = Double(min(300_000, 2000 << min(attempt, 8)))
        var delay = (nominal * (0.5 + random / 2)).rounded(.up)
        if let response, response.status == 429 || response.status == 503 {
            delay = max(delay, retryAfterMilliseconds(response.retryAfter, now: now))
        }

        let decisions = snapshot.entries.map { entry -> Decision in
            let id = entry.eventID
            let (action, code): (Action, String?) = repeated.contains(id)
                ? (.isolate, nil)
                : decide(status: response?.status, row: rows[id] ?? nil, singleton: snapshot.entries.count == 1)
            if action == .ack || action == .loss { return Decision(eventID: id, action: action, code: code) }
            let expiresAt = entry.queuedAt + retentionMilliseconds
            if expiresAt <= now { return Decision(eventID: id, action: .loss, code: "retention_expired") }
            if action == .retry {
                if Double(now) + delay >= Double(expiresAt) {
                    return Decision(eventID: id, action: .awaitExpiry, expiresAt: expiresAt)
                }
                return Decision(eventID: id, action: .retry, retryAt: now + Int64(delay), expiresAt: expiresAt)
            }
            return Decision(eventID: id, action: action, expiresAt: expiresAt)
        }
        let ids = decisions.filter { $0.action == .split }.map(\.eventID)
        let middle = (ids.count + 1) / 2
        let batches = [Array(ids[..<middle]), Array(ids[middle...])].filter { !$0.isEmpty }
        return Plan(decisions: decisions, batches: batches)
    }

    private static func decide(status: Int?, row: Row?, singleton: Bool) -> (Action, String?) {
        switch status {
        case 200:
            switch row {
            case .accepted: (.ack, "accepted")
            case .duplicate: (.ack, "duplicate")
            case .rejected(let code): (.loss, code)
            case .retryable, nil: (.retry, nil)
            }
        case 400, 422: (.isolate, nil)
        case 401, 403: (.suspendKey, nil)
        case 413: singleton ? (.loss, "oversize") : (.split, nil)
        case 415: (.checkEncoding, nil)
        case nil, 429?, .some(500...599): (.retry, nil)
        default: (.hold, nil)
        }
    }

    /// Valid rows by event ID. An ID that appears twice maps to `nil`, so it
    /// cannot authorize a removal.
    private static func rows(in body: [UInt8], envelopeID: String) -> [String: Row?] {
        guard body.count <= acknowledgmentBytes, let header = JSONValue.parse(body)?.object,
              let answered = header["envelope_id"]?.string, answered.isExactly(envelopeID),
              let results = header["results"]?.array, results.count <= batchEvents else { return [:] }
        var byID: [String: Row?] = [:]
        for result in results {
            guard let object = result.object, let id = object["event_id"]?.string, Formats.isUUID(id) else { continue }
            if byID.keys.contains(id) {
                byID.updateValue(nil, forKey: id)
            } else {
                byID.updateValue(row(object), forKey: id)
            }
        }
        return byID
    }

    private static func row(_ object: JSONObject) -> Row? {
        let fields: Set<String> = ["event_id", "status", "durable", "code"]
        guard object.members.allSatisfy({ fields.contains($0.key) }), let status = object["status"]?.string else { return nil }
        let durable = object["durable"]
        let code = object["code"]
        switch status {
        case "accepted", "duplicate":
            guard durable == .bool(true), code == nil else { return nil }
            return status == "accepted" ? .accepted : .duplicate
        case "rejected_permanent":
            guard durable == nil, let code = code?.string, ["id_conflict", "invalid_event", "oversize"].contains(code) else { return nil }
            return .rejected(code)
        case "retryable":
            return durable == nil && code == nil ? .retryable : nil
        default:
            return nil
        }
    }

    /// Delta seconds or an IMF-fixdate; anything else counts as no wait.
    static func retryAfterMilliseconds(_ header: String?, now: Int64) -> Double {
        guard let header else { return 0 }
        let scalars = header.unicodeScalars
        let isSpace = { (scalar: Unicode.Scalar) in scalar.properties.isWhitespace || scalar == "\u{FEFF}" }
        guard let first = scalars.firstIndex(where: { !isSpace($0) }), let last = scalars.lastIndex(where: { !isSpace($0) })
        else { return 0 }
        let value = String(scalars[first...last])
        if value.utf8.allSatisfy({ (0x30...0x39).contains($0) }) { return (Double(value) ?? 0) * 1000 }
        guard let date = httpDateMilliseconds(value) else { return 0 }
        return max(0, Double(date - now))
    }

    /// `Sun, 06 Nov 1994 08:49:37 GMT`, with the weekday that matches the date.
    private static func httpDateMilliseconds(_ value: String) -> Int64? {
        let parts = value.split(separator: " ", omittingEmptySubsequences: false).map(String.init)
        let weekdays = ["Thu,", "Fri,", "Sat,", "Sun,", "Mon,", "Tue,", "Wed,"]
        let months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"]
        func number(_ text: some StringProtocol, _ length: Int) -> Int? {
            text.utf8.count == length && text.utf8.allSatisfy({ (0x30...0x39).contains($0) }) ? Int(text) : nil
        }
        guard parts.count == 6, parts[5] == "GMT", let day = number(parts[1], 2), let month = months.firstIndex(of: parts[2]),
              let year = number(parts[3], 4) else { return nil }
        let clock = parts[4].split(separator: ":", omittingEmptySubsequences: false)
        guard clock.count == 3, let hour = number(clock[0], 2), let minute = number(clock[1], 2), let second = number(clock[2], 2),
              hour <= 23, minute <= 59, second <= 59, (1...Formats.daysIn(month: month + 1, year: year)).contains(day) else { return nil }
        // Days since 1970-01-01 in the proleptic Gregorian calendar.
        let shifted = month < 2 ? year - 1 : year
        let era = (shifted >= 0 ? shifted : shifted - 399) / 400
        let yearOfEra = shifted - era * 400
        let dayOfYear = (153 * ((month + 10) % 12) + 2) / 5 + day - 1
        let days = era * 146_097 + yearOfEra * 365 + yearOfEra / 4 - yearOfEra / 100 + dayOfYear - 719_468
        guard parts[0] == weekdays[((days % 7) + 7) % 7] else { return nil }
        return Int64(days * 86_400 + hour * 3600 + minute * 60 + second) * 1000
    }
}
