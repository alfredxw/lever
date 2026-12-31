// A page started before a restore may carry a higher cursor from the previous database.
struct HistoryRevisions {
    private var byDevice: [String: UInt64] = [:]

    subscript(_ device: String) -> UInt64 { byDevice[device] ?? 0 }

    mutating func invalidate(_ device: String) {
        byDevice[device, default: 0] &+= 1
    }
}

enum OverviewSyncDecision {
    case apply, discard, verify, replace
}

extension PeerIndex {
    func syncDecision(start: SyncCursor?, current: SyncCursor?, sentCursor: Bool,
                      fromCache: Bool) -> OverviewSyncDecision {
        // A different sync has already superseded this response.
        guard current == start else { return .discard }
        guard let start else { return .apply }
        guard !fromCache else { return .discard }
        guard let next = syncCursor else { return .apply }
        guard !next.epoch.isEmpty, next.sequence >= 0,
              cursor == nil || cursor == next.sequence else { return .discard }
        if next.epoch != start.epoch {
            return incremental == true ? .discard : .replace
        }
        guard next.sequence < start.sequence else { return .apply }
        // A full response also occurs when incremental history expired.
        // Only a live reset below the requested cursor proves a rewind.
        guard incremental != true else { return .discard }
        if !sentCursor { return .verify }
        return reset == true ? .replace : .discard
    }

    func pendingRequests(start: [ArchiveRecord], current: [ArchiveRecord]) -> [ArchiveRecord] {
        var pending = (requests ?? []).map(\.record).filter { $0.status == "pending" }
        guard start != current else { return pending }
        let changedIDs = Set(start.map(\.id)).symmetricDifference(current.map(\.id))
        pending.removeAll { changedIDs.contains($0.id) }
        pending += current.filter { changedIDs.contains($0.id) }
        return pending
    }
}
