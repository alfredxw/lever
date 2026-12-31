// From mobile/ios, compile with swiftc Shared/AppLocalization.swift Lever/Models/LeverModels.swift
// Lever/Store/OverviewSync.swift Tests/OverviewSyncTests.swift -o /tmp/lever-overview-tests
import Foundation

@main
struct OverviewSyncTests {
    static func main() throws {
        let saved = SyncCursor(epoch: "E", sequence: 1000)
        func response(_ sequence: Int64, epoch: String = "E", reset: Bool = false,
                      incremental: Bool = false, cursor: Int64? = nil) throws -> PeerIndex {
            let json = """
            {"syncCursor":{"epoch":"\(epoch)","sequence":\(sequence)},"cursor":\(cursor ?? sequence),
             "reset":\(reset),"incremental":\(incremental),
             "requests":[{"id":"old","sessionId":"s","chatId":"c","runId":"r","kind":"approval","title":"approve","status":"pending"}]}
            """
            return try JSONDecoder().decode(PeerIndex.self, from: Data(json.utf8))
        }
        let restored = try response(400, reset: true)
        let full = try response(400)
        let invalid = try response(400, reset: true, incremental: true)
        let conflicting = try response(400, reset: true, cursor: 999)
        let next = try response(1001, incremental: true)
        let forced = try response(1001)
        let newHost = try response(1, epoch: "F", reset: true)
        precondition(restored.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .replace)
        precondition(full.syncDecision(start: saved, current: saved, sentCursor: false, fromCache: false) == .verify)
        precondition(full.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .discard)
        precondition(restored.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: true) == .discard)
        precondition(invalid.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .discard)
        precondition(conflicting.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .discard)
        precondition(next.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .apply)
        precondition(forced.syncDecision(start: saved, current: saved, sentCursor: false, fromCache: false) == .apply)
        precondition(restored.syncDecision(start: saved, current: nil, sentCursor: true, fromCache: false) == .discard)
        precondition(newHost.syncDecision(start: saved, current: saved, sentCursor: true, fromCache: false) == .replace)
        precondition(next.syncDecision(start: saved, current: newHost.syncCursor, sentCursor: true, fromCache: false) == .discard)
        precondition(next.syncDecision(start: saved, current: restored.syncCursor, sentCursor: true, fromCache: false) == .discard)

        let start = SyncCursor(epoch: "E", sequence: 40)
        let current = SyncCursor(epoch: "E", sequence: 42)
        let delayed = try response(41, reset: true)
        precondition(delayed.syncDecision(start: start, current: current, sentCursor: true, fromCache: false) == .discard)
        precondition(delayed.syncDecision(start: start, current: start, sentCursor: true, fromCache: false) == .apply)
        let old = delayed.requests!.first!.record
        var revisions = HistoryRevisions()
        let before = revisions
        revisions.invalidate("primary")
        precondition(before["primary"] != revisions["primary"])
        precondition(before["other"] == revisions["other"])
        let fresh = ArchiveRecord(kind: "request", id: "fresh", status: "pending")
        let pending = delayed.pendingRequests(start: [old], current: [fresh])
        precondition(pending == [fresh])
        precondition(restored.pendingRequests(start: [], current: []) == [old])
        let recovered = try response(401, incremental: true)
        precondition(recovered.syncDecision(start: restored.syncCursor, current: restored.syncCursor,
                                             sentCursor: true, fromCache: false) == .apply)
    }
}
