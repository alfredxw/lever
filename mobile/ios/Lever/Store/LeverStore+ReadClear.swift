import Foundation
import SwiftUI

extension LeverStore {
    // MARK: - Bidirectional Read-State & Cleared-State Sync

    func effectiveReadCursor(deviceId: String, sessionId: String, serverReadSequence: Int64 = 0) -> Int64 {
        let localSeq = localReadCursors["\(deviceId):\(sessionId)"] ?? 0
        return max(serverReadSequence, localSeq)
    }

    func effectiveReadCursor(deviceId: String, session: ArchiveRecord) -> Int64 {
        effectiveReadCursor(
            deviceId: deviceId,
            sessionId: session.id,
            serverReadSequence: session.readSequence ?? 0
        )
    }

    func effectiveManualUnreadSequence(deviceId: String, session: ArchiveRecord) -> Int64 {
        let serverManual = session.manualUnreadSequence ?? 0
        guard serverManual > 0 else { return 0 }
        let key = "\(deviceId):\(session.id)"
        if let clearedSeq = localManualUnreadClears[key], serverManual <= clearedSeq {
            return 0
        }
        return serverManual
    }

    func isSessionUnread(deviceId: String, session: ArchiveRecord) -> Bool {
        let unread = session.unreadSequence ?? 0
        if unread > 0 && unread > effectiveReadCursor(deviceId: deviceId, session: session) {
            return true
        }
        let manual = effectiveManualUnreadSequence(deviceId: deviceId, session: session)
        return manual > 0 && manual >= unread
    }

    func effectiveClearedCursor(deviceId: String, session: ArchiveRecord) -> Int64 {
        let key = "\(deviceId):\(session.id)"
        let server = session.clearedSequence ?? 0
        if let local = localClearedCursors[key] {
            if local == 0 {
                // Honor desktop clears that happened *after* the local restore action.
                let restoreBase = localClearedRestoreBase[key] ?? 0
                if server > restoreBase {
                    return server
                }
                return 0
            }
            return max(local, server)
        }
        return server
    }

    func resetDeviceLocalCursorsForEpochChange(deviceId: String) {
        let prefix = "\(deviceId):"
        let nextRead = localReadCursors.filter { !$0.key.hasPrefix(prefix) }
        if nextRead.count != localReadCursors.count {
            localReadCursors = nextRead
            db.saveKV(localReadCursors, forKey: "read_cursors")
        }
        let nextCleared = localClearedCursors.filter { !$0.key.hasPrefix(prefix) }
        if nextCleared.count != localClearedCursors.count {
            localClearedCursors = nextCleared
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
        }
        let nextRestore = localClearedRestoreBase.filter { !$0.key.hasPrefix(prefix) }
        if nextRestore.count != localClearedRestoreBase.count {
            localClearedRestoreBase = nextRestore
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        }
        let nextManualClears = localManualUnreadClears.filter { !$0.key.hasPrefix(prefix) }
        if nextManualClears.count != localManualUnreadClears.count {
            localManualUnreadClears = nextManualClears
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }
        pendingReadSyncByDevice.removeValue(forKey: deviceId)
        pendingClearSyncByDevice.removeValue(forKey: deviceId)
        readReconcileBackoffByKey = readReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        clearReconcileBackoffByKey = clearReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        pinReconcileBackoffByKey = pinReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        realtimeSessionMutationsByKey = realtimeSessionMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
        localIndexOverlayMutationsByKey = localIndexOverlayMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
        localLiveRunMutationsByKey = localLiveRunMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
    }

    @discardableResult
    func reconcileReadState(deviceId: String, records: [ArchiveRecord]) -> Bool {
        let prefix = "\(deviceId):"
        let localEntries = localReadCursors.filter { $0.key.hasPrefix(prefix) }
        let localManualEntries = localManualUnreadClears.filter { $0.key.hasPrefix(prefix) }
        guard !localEntries.isEmpty || !localManualEntries.isEmpty else { return false }
        var sessionsById: [String: ArchiveRecord] = [:]
        for r in records where r.kind == "session" {
            sessionsById[r.id] = r
        }
        let now = Date()
        var readCursorsChanged = false
        var manualClearsChanged = false
        var resyncBySession: [String: Int64] = [:]

        for (key, localSeq) in localEntries {
            let sessionId = String(key.dropFirst(prefix.count))
            guard let sess = sessionsById[sessionId] else {
                localReadCursors.removeValue(forKey: key)
                readReconcileBackoffByKey.removeValue(forKey: key)
                pendingReadSyncByDevice[deviceId]?.removeValue(forKey: sessionId)
                readCursorsChanged = true
                continue
            }
            let serverRead = sess.readSequence ?? 0
            let unreadSeq = sess.unreadSequence ?? 0
            let effectiveManual = effectiveManualUnreadSequence(deviceId: deviceId, session: sess)
            let hasEffectiveManualUnread = effectiveManual > 0 && effectiveManual >= unreadSeq
            if serverRead >= localSeq {
                localReadCursors.removeValue(forKey: key)
                if localManualUnreadClears[key] == nil {
                    readReconcileBackoffByKey.removeValue(forKey: key)
                }
                readCursorsChanged = true
                continue
            }
            let target = min(localSeq, unreadSeq)
            if target > serverRead,
               !hasEffectiveManualUnread,
               pendingReadSyncByDevice[deviceId]?[sessionId] == nil,
               (readReconcileBackoffByKey[key] ?? .distantPast).addingTimeInterval(15) <= now {
                readReconcileBackoffByKey[key] = now
                resyncBySession[sessionId] = max(resyncBySession[sessionId] ?? 0, target)
            }
        }

        for (key, clearedManualSeq) in localManualEntries {
            let sessionId = String(key.dropFirst(prefix.count))
            guard let sess = sessionsById[sessionId] else {
                localManualUnreadClears.removeValue(forKey: key)
                readReconcileBackoffByKey.removeValue(forKey: key)
                manualClearsChanged = true
                continue
            }
            let serverManual = sess.manualUnreadSequence ?? 0
            if serverManual == 0 || serverManual > clearedManualSeq {
                // Host confirmed manualUnreadSequence == 0, or a newer manual unread superseded our clear.
                localManualUnreadClears.removeValue(forKey: key)
                if localReadCursors[key] == nil {
                    readReconcileBackoffByKey.removeValue(forKey: key)
                }
                manualClearsChanged = true
                continue
            }
            if pendingReadSyncByDevice[deviceId]?[sessionId] == nil,
               (readReconcileBackoffByKey[key] ?? .distantPast).addingTimeInterval(15) <= now {
                readReconcileBackoffByKey[key] = now
                let target = max(sess.unreadSequence ?? 0, sess.readSequence ?? 0, clearedManualSeq, 1)
                resyncBySession[sessionId] = max(resyncBySession[sessionId] ?? 0, target)
            }
        }

        if pendingReadSyncByDevice[deviceId]?.isEmpty == true {
            pendingReadSyncByDevice.removeValue(forKey: deviceId)
        }
        if readCursorsChanged {
            db.saveKV(localReadCursors, forKey: "read_cursors")
        }
        if manualClearsChanged {
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }
        let resyncReadMarks = resyncBySession.map { ReadMark(sessionId: $0.key, sequence: $0.value) }
        if !resyncReadMarks.isEmpty {
            let revision = workspaceRevision
            Task { [weak self] in
                guard let self, self.workspaceRevision == revision else { return }
                for start in stride(from: 0, to: resyncReadMarks.count, by: 200) {
                    let slice = Array(resyncReadMarks[start..<min(start + 200, resyncReadMarks.count)])
                    await self.syncReadMarks(
                        deviceId: deviceId,
                        payload: ReadSyncRequest(deviceId: deviceId, items: slice)
                    )
                }
            }
        }
        return readCursorsChanged || manualClearsChanged
    }

    @discardableResult
    func reconcileClearedState(deviceId: String, records: [ArchiveRecord], spacePath sPath: String?) -> Bool {
        let prefix = "\(deviceId):"
        let localEntries = localClearedCursors.filter { $0.key.hasPrefix(prefix) }
        guard !localEntries.isEmpty else { return false }
        var sessionsById: [String: ArchiveRecord] = [:]
        for r in records where r.kind == "session" {
            sessionsById[r.id] = r
        }
        let overlay = activeSessionOverlay(for: deviceId)
        let now = Date()
        var changed = false
        var resyncClearMarks: [ClearMark] = []
        var resyncReadMarks: [ReadMark] = []

        for (key, localVal) in localEntries {
            let sessionId = String(key.dropFirst(prefix.count))
            if localVal == 0 {
                // Keep restore override while a restore request is still queued for retry.
                if pendingClearSyncByDevice[deviceId]?[sessionId] == 0 { continue }
                let server = sessionsById[sessionId]?.clearedSequence ?? 0
                let base = localClearedRestoreBase[key] ?? 0
                if sessionsById[sessionId] == nil || server == 0 || server > base {
                    localClearedCursors.removeValue(forKey: key)
                    localClearedRestoreBase.removeValue(forKey: key)
                    clearReconcileBackoffByKey.removeValue(forKey: key)
                    changed = true
                } else if (clearReconcileBackoffByKey[key] ?? .distantPast).addingTimeInterval(15) <= now {
                    // Persisted restore survived an app restart or failed sync; retry syncing to Host.
                    clearReconcileBackoffByKey[key] = now
                    resyncClearMarks.append(ClearMark(sessionId: sessionId, sequence: 0))
                }
                continue
            }

            guard let sess = sessionsById[sessionId] else {
                localClearedCursors.removeValue(forKey: key)
                localClearedRestoreBase.removeValue(forKey: key)
                clearReconcileBackoffByKey.removeValue(forKey: key)
                pendingClearSyncByDevice[deviceId]?.removeValue(forKey: sessionId)
                changed = true
                continue
            }
            let serverClear = sess.clearedSequence ?? 0
            let unreadSeq = sess.unreadSequence ?? 0
            if serverClear >= localVal {
                // Host confirmed this clear; drop local override so future Desktop restores take effect immediately.
                localClearedCursors.removeValue(forKey: key)
                localClearedRestoreBase.removeValue(forKey: key)
                clearReconcileBackoffByKey.removeValue(forKey: key)
                changed = true
                continue
            }
            let activeState = effectiveSessionActiveState(deviceId: deviceId, session: sess, overlay: overlay)
            if unreadSeq > localVal || isTopicPinned(deviceId: deviceId, session: sess) || activeState.blocked || isSessionProtectedByWatch(deviceId: deviceId, sessionId: sessionId) {
                // Superseded by newer activity or blocked/pinned/watched on Host; drop stale local clear.
                localClearedCursors.removeValue(forKey: key)
                localClearedRestoreBase.removeValue(forKey: key)
                clearReconcileBackoffByKey.removeValue(forKey: key)
                pendingClearSyncByDevice[deviceId]?.removeValue(forKey: sessionId)
                changed = true
                continue
            }
            if pendingClearSyncByDevice[deviceId]?[sessionId] == nil,
               (clearReconcileBackoffByKey[key] ?? .distantPast).addingTimeInterval(15) <= now {
                clearReconcileBackoffByKey[key] = now
                let targetSeq = max(localVal, unreadSeq, 1)
                resyncClearMarks.append(ClearMark(sessionId: sessionId, sequence: targetSeq))
                if unreadSeq > 0 && unreadSeq > (sess.readSequence ?? 0) {
                    resyncReadMarks.append(ReadMark(sessionId: sessionId, sequence: unreadSeq))
                }
            }
        }

        if pendingClearSyncByDevice[deviceId]?.isEmpty == true {
            pendingClearSyncByDevice.removeValue(forKey: deviceId)
        }
        if changed {
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        }
        if !resyncClearMarks.isEmpty {
            let revision = workspaceRevision
            Task { [weak self] in
                guard let self, self.workspaceRevision == revision else { return }
                if !resyncReadMarks.isEmpty {
                    for start in stride(from: 0, to: resyncReadMarks.count, by: 200) {
                        let slice = Array(resyncReadMarks[start..<min(start + 200, resyncReadMarks.count)])
                        await self.syncReadMarks(
                            deviceId: deviceId,
                            payload: ReadSyncRequest(deviceId: deviceId, items: slice)
                        )
                    }
                }
                for start in stride(from: 0, to: resyncClearMarks.count, by: 200) {
                    let slice = Array(resyncClearMarks[start..<min(start + 200, resyncClearMarks.count)])
                    await self.syncClearMarks(
                        deviceId: deviceId,
                        payload: ClearSyncRequest(deviceId: deviceId, items: slice)
                    )
                }
            }
        }
        return changed
    }

    // MARK: - Bidirectional Topic Pinning

    func topicPinKey(deviceId: String, topicId: String) -> String {
        "\(deviceId):\(topicId)"
    }

    func effectiveTopicPinnedAt(deviceId: String, session: ArchiveRecord) -> Int64 {
        guard session.type == "topic" || session.type == "main" else { return 0 }
        return effectiveTopicPinnedAt(
            deviceId: deviceId,
            topicId: session.id,
            serverPinnedAt: session.pinnedAt ?? 0
        )
    }

    func effectiveTopicPinnedAt(deviceId: String, topicId: String, serverPinnedAt: Int64? = nil) -> Int64 {
        guard !deviceId.isEmpty, !topicId.isEmpty else { return 0 }
        let srv: Int64
        if let serverPinnedAt {
            srv = serverPinnedAt
        } else {
            srv = mergedIndex(for: deviceId).first(where: { $0.kind == "session" && $0.id == topicId })?.pinnedAt ?? 0
        }
        let key = topicPinKey(deviceId: deviceId, topicId: topicId)
        if let override = localTopicPinOverrides[key] {
            if srv == override.pinnedAt || srv != override.baseServerPinnedAt {
                return srv
            }
            return override.pinnedAt
        }
        return srv
    }

    func isTopicPinned(deviceId: String, session: ArchiveRecord) -> Bool {
        effectiveTopicPinnedAt(deviceId: deviceId, session: session) > 0
    }

    func isTopicPinned(deviceId: String, topicId: String) -> Bool {
        effectiveTopicPinnedAt(deviceId: deviceId, topicId: topicId) > 0
    }

    private func nextTopicPinTimestamp(deviceId: String) -> Int64 {
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        var maxKnown = max(nowMs, lastTopicPinTimestamp + 1)
        for sess in mergedIndex(for: deviceId) where sess.kind == "session" {
            if let ts = sess.pinnedAt, ts >= maxKnown {
                maxKnown = ts + 1
            }
        }
        for ov in localTopicPinOverrides.values where ov.pinnedAt >= maxKnown {
            maxKnown = ov.pinnedAt + 1
        }
        lastTopicPinTimestamp = maxKnown
        return maxKnown
    }

    func toggleTopicPin(deviceId: String, topicId: String, title: String? = nil) {
        let currentlyPinned = isTopicPinned(deviceId: deviceId, topicId: topicId)
        setTopicPinned(deviceId: deviceId, topicId: topicId, pinned: !currentlyPinned, title: title)
    }

    func setTopicPinned(deviceId: String, topicId: String, pinned: Bool, title: String? = nil) {
        guard !deviceId.isEmpty, !topicId.isEmpty else { return }
        let currentlyPinned = isTopicPinned(deviceId: deviceId, topicId: topicId)
        guard currentlyPinned != pinned else { return }

        Haptics.light()
        let key = topicPinKey(deviceId: deviceId, topicId: topicId)
        let serverPinned = mergedIndex(for: deviceId)
            .first(where: { $0.kind == "session" && $0.id == topicId })?
            .pinnedAt ?? 0
        let nextPinnedAt: Int64 = pinned ? nextTopicPinTimestamp(deviceId: deviceId) : 0
        let hasInFlightSync = topicPinSyncTasksByKey[key] != nil

        if nextPinnedAt == serverPinned && !hasInFlightSync {
            localTopicPinOverrides.removeValue(forKey: key)
        } else {
            localTopicPinOverrides[key] = LocalPinOverride(
                pinnedAt: nextPinnedAt,
                baseServerPinnedAt: serverPinned
            )
        }
        db.saveKV(localTopicPinOverrides, forKey: "pinned_topics")
        invalidateDerivedProjections(deviceId: deviceId)

        let cleanTitle = title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if pinned {
            showBanner(cleanTitle.isEmpty ? L("已置顶会话", "Pinned") : L("已置顶「\(cleanTitle)」", "Pinned \"\(cleanTitle)\""))
        } else {
            showBanner(cleanTitle.isEmpty ? L("已取消置顶", "Unpinned") : L("已取消置顶「\(cleanTitle)」", "Unpinned \"\(cleanTitle)\""))
        }

        guard let sPath = spacePath, hasNativeOwner(deviceId) else { return }
        pendingPinSyncByDevice[deviceId, default: [:]][topicId] = nextPinnedAt
        let previousTask = topicPinSyncTasksByKey[key]
        let payload = PinSyncRequest(
            deviceId: deviceId,
            items: [PinMark(sessionId: topicId, pinnedAt: nextPinnedAt)]
        )
        let revision = workspaceRevision
        let task = Task { [weak self] in
            if let previousTask {
                await previousTask.value
            }
            guard !Task.isCancelled, let self, self.workspaceRevision == revision else { return }
            do {
                try await self.bridge.requestVoid("POST", path: "\(sPath)/nodes/\(deviceId)/sessions/pinned", body: SessionItemsRequest(items: payload.items))
                if self.pendingPinSyncByDevice[deviceId]?[topicId] == nextPinnedAt {
                    self.pendingPinSyncByDevice[deviceId]?.removeValue(forKey: topicId)
                    if self.pendingPinSyncByDevice[deviceId]?.isEmpty == true {
                        self.pendingPinSyncByDevice.removeValue(forKey: deviceId)
                    }
                }
            } catch {
                // Retained in pendingPinSyncByDevice for retry on next refresh.
            }
        }
        topicPinSyncTasksByKey[key] = task
        Task { [weak self] in
            await task.value
            guard let self, self.topicPinSyncTasksByKey[key] == task else { return }
            self.topicPinSyncTasksByKey.removeValue(forKey: key)
        }
    }

    @discardableResult
    func reconcileTopicPinOverrides(deviceId: String, records: [ArchiveRecord]) -> Bool {
        let prefix = "\(deviceId):"
        let matchingKeys = localTopicPinOverrides.keys.filter { $0.hasPrefix(prefix) }
        guard !matchingKeys.isEmpty else { return false }
        var serverPinnedBySession: [String: Int64] = [:]
        for r in records where r.kind == "session" {
            serverPinnedBySession[r.id] = r.pinnedAt ?? 0
        }
        let now = Date()
        var changed = false
        var resyncPinMarks: [PinMark] = []
        for key in matchingKeys {
            guard let override = localTopicPinOverrides[key] else { continue }
            // Keep optimistic state intact while a pin/unpin request for this topic is still in flight.
            if topicPinSyncTasksByKey[key] != nil { continue }
            let sessionId = String(key.dropFirst(prefix.count))
            guard let serverPinned = serverPinnedBySession[sessionId] else {
                continue
            }
            if serverPinned == override.pinnedAt || serverPinned != override.baseServerPinnedAt {
                localTopicPinOverrides.removeValue(forKey: key)
                pinReconcileBackoffByKey.removeValue(forKey: key)
                changed = true
            } else if pendingPinSyncByDevice[deviceId]?[sessionId] == nil,
                      hasNativeOwner(deviceId),
                      (pinReconcileBackoffByKey[key] ?? .distantPast).addingTimeInterval(15) <= now {
                // Offline pin/unpin persisted across app restart or failed sync; retry with 15s backoff.
                pinReconcileBackoffByKey[key] = now
                resyncPinMarks.append(PinMark(sessionId: sessionId, pinnedAt: override.pinnedAt))
            }
        }
        if changed {
            db.saveKV(localTopicPinOverrides, forKey: "pinned_topics")
        }
        if !resyncPinMarks.isEmpty {
            let revision = workspaceRevision
            Task { [weak self] in
                guard let self, self.workspaceRevision == revision else { return }
                for start in stride(from: 0, to: resyncPinMarks.count, by: 200) {
                    let slice = Array(resyncPinMarks[start..<min(start + 200, resyncPinMarks.count)])
                    await self.syncPinMarks(deviceId: deviceId, items: slice)
                }
            }
        }
        return changed
    }

    private func syncPinMarks(deviceId: String, items: [PinMark]) async {
        guard !items.isEmpty, hasNativeOwner(deviceId) else { return }
        for item in items {
            pendingPinSyncByDevice[deviceId, default: [:]][item.sessionId] = item.pinnedAt
        }
        do {
            try await bridge.requestVoid(
                "POST",
                path: "/api/nodes/\(deviceId)/sessions/pinned",
                body: SessionItemsRequest(items: items)
            )
            for item in items {
                if pendingPinSyncByDevice[deviceId]?[item.sessionId] == item.pinnedAt {
                    pendingPinSyncByDevice[deviceId]?.removeValue(forKey: item.sessionId)
                }
            }
            if pendingPinSyncByDevice[deviceId]?.isEmpty == true {
                pendingPinSyncByDevice.removeValue(forKey: deviceId)
            }
        } catch {
            // Retain in pendingPinSyncByDevice and localTopicPinOverrides for next retry.
        }
    }

    func removeTopicPinState(forDevice deviceId: String) {
        let prefix = "\(deviceId):"
        let filtered = localTopicPinOverrides.filter { !$0.key.hasPrefix(prefix) }
        if filtered.count != localTopicPinOverrides.count {
            localTopicPinOverrides = filtered
            db.saveKV(localTopicPinOverrides, forKey: "pinned_topics")
        }
        for (k, task) in topicPinSyncTasksByKey where k.hasPrefix(prefix) {
            task.cancel()
            topicPinSyncTasksByKey.removeValue(forKey: k)
        }
        pendingPinSyncByDevice.removeValue(forKey: deviceId)
        pendingReadSyncByDevice.removeValue(forKey: deviceId)
        pendingClearSyncByDevice.removeValue(forKey: deviceId)
        readReconcileBackoffByKey = readReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        clearReconcileBackoffByKey = clearReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        pinReconcileBackoffByKey = pinReconcileBackoffByKey.filter { !$0.key.hasPrefix(prefix) }
        realtimeSessionMutationsByKey = realtimeSessionMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
        localIndexOverlayMutationsByKey = localIndexOverlayMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
        localLiveRunMutationsByKey = localLiveRunMutationsByKey.filter { !$0.key.hasPrefix(prefix) }
        let nextRead = localReadCursors.filter { !$0.key.hasPrefix(prefix) }
        if nextRead.count != localReadCursors.count {
            localReadCursors = nextRead
            db.saveKV(localReadCursors, forKey: "read_cursors")
        }
        let nextCleared = localClearedCursors.filter { !$0.key.hasPrefix(prefix) }
        if nextCleared.count != localClearedCursors.count {
            localClearedCursors = nextCleared
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
        }
        let nextRestore = localClearedRestoreBase.filter { !$0.key.hasPrefix(prefix) }
        if nextRestore.count != localClearedRestoreBase.count {
            localClearedRestoreBase = nextRestore
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        }
        let nextManualClears = localManualUnreadClears.filter { !$0.key.hasPrefix(prefix) }
        if nextManualClears.count != localManualUnreadClears.count {
            localManualUnreadClears = nextManualClears
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }
    }

    func pruneTopicPinState(retainingDeviceIds retained: Set<String>) {
        func keepKey(_ key: String) -> Bool {
            guard let colon = key.firstIndex(of: ":") else { return false }
            return retained.contains(String(key[..<colon]))
        }
        let filtered = localTopicPinOverrides.filter { keepKey($0.key) }
        if filtered.count != localTopicPinOverrides.count {
            localTopicPinOverrides = filtered
            db.saveKV(localTopicPinOverrides, forKey: "pinned_topics")
        }
        for (k, task) in topicPinSyncTasksByKey where !keepKey(k) {
            task.cancel()
            topicPinSyncTasksByKey.removeValue(forKey: k)
        }
        pendingPinSyncByDevice = pendingPinSyncByDevice.filter { retained.contains($0.key) }
        pendingReadSyncByDevice = pendingReadSyncByDevice.filter { retained.contains($0.key) }
        pendingClearSyncByDevice = pendingClearSyncByDevice.filter { retained.contains($0.key) }
        readReconcileBackoffByKey = readReconcileBackoffByKey.filter { keepKey($0.key) }
        clearReconcileBackoffByKey = clearReconcileBackoffByKey.filter { keepKey($0.key) }
        pinReconcileBackoffByKey = pinReconcileBackoffByKey.filter { keepKey($0.key) }
        realtimeSessionMutationsByKey = realtimeSessionMutationsByKey.filter { keepKey($0.key) }
        localIndexOverlayMutationsByKey = localIndexOverlayMutationsByKey.filter { keepKey($0.key) }
        localLiveRunMutationsByKey = localLiveRunMutationsByKey.filter { keepKey($0.key) }
        let nextRead = localReadCursors.filter { keepKey($0.key) }
        if nextRead.count != localReadCursors.count {
            localReadCursors = nextRead
            db.saveKV(localReadCursors, forKey: "read_cursors")
        }
        let nextCleared = localClearedCursors.filter { keepKey($0.key) }
        if nextCleared.count != localClearedCursors.count {
            localClearedCursors = nextCleared
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
        }
        let nextRestore = localClearedRestoreBase.filter { keepKey($0.key) }
        if nextRestore.count != localClearedRestoreBase.count {
            localClearedRestoreBase = nextRestore
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        }
        let nextManualClears = localManualUnreadClears.filter { keepKey($0.key) }
        if nextManualClears.count != localManualUnreadClears.count {
            localManualUnreadClears = nextManualClears
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }
    }

    // MARK: - Active Session Watch Protection

    func isSessionProtectedByWatch(deviceId: String, sessionId: String) -> Bool {
        guard !deviceId.isEmpty, !sessionId.isEmpty else { return false }
        return activeWatchedSessionIdsByDevice[deviceId]?.contains(sessionId) == true
    }

    func updateActiveWatchedSessions(deviceId: String, sessionIds: Set<String>) {
        guard !deviceId.isEmpty else { return }
        let previous = activeWatchedSessionIdsByDevice[deviceId] ?? []
        guard previous != sessionIds else { return }
        if sessionIds.isEmpty {
            activeWatchedSessionIdsByDevice.removeValue(forKey: deviceId)
        } else {
            activeWatchedSessionIdsByDevice[deviceId] = sessionIds
        }
        invalidateDerivedProjections(deviceId: deviceId)
    }

    func clearAllActiveWatchedSessions() {
        guard !activeWatchedSessionIdsByDevice.isEmpty else { return }
        activeWatchedSessionIdsByDevice.removeAll(keepingCapacity: false)
        invalidateDerivedProjections()
    }

    // MARK: - Active Session Protection (Running / Pending / Queued Cannot Be Cleared)

    func isForegroundVisibleRun(deviceId: String, run: ArchiveRecord) -> Bool {
        guard run.quiet == true else { return true }
        let st = run.status ?? ""
        if st == "waiting_user" || st == "unknown" || (run.pendingCount ?? 0) > 0 {
            return true
        }
        let visibility = delegationSettingsByDevice[deviceId]?.effectiveVisibility ?? "silent"
        if (visibility == "running" || visibility == "always")
            && run.localDelegation == true
            && isActiveRunStatus(st) {
            return true
        }
        return false
    }

    func isSessionVisibleInForeground(
        deviceId: String,
        session: ArchiveRecord,
        hasDraft: Bool,
        pending: Int,
        status: String
    ) -> Bool {
        if isTopicPinned(deviceId: deviceId, session: session) {
            return true
        }
        if isSessionProtectedByWatch(deviceId: deviceId, sessionId: session.id) {
            return true
        }
        guard session.backgroundOnly == true else { return true }
        let visibility = delegationSettingsByDevice[deviceId]?.effectiveVisibility ?? "silent"
        if visibility == "always" { return true }
        if hasDraft || pending > 0 || status == "waiting_user" || status == "unknown" {
            return true
        }
        if visibility == "running" && isActiveRunStatus(status) {
            return true
        }
        return false
    }

    func mainSessionIdForChat(deviceId: String, chatId: String, isPrivate: Bool) -> String? {
        guard !deviceId.isEmpty, !chatId.isEmpty else { return nil }
        if let sid = (indexByDevice[deviceId] ?? []).first(where: { $0.kind == "session" && $0.chatId == chatId && $0.type == "main" })?.id {
            return sid
        }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return (chatRecordsByKey[key] ?? []).first(where: { $0.kind == "session" && $0.chatId == chatId && $0.type == "main" })?.id
    }

    func activeSessionOverlay(for deviceId: String) -> [String: (status: String, pending: Int)] {
        var map: [String: (status: String, pending: Int)] = [:]
        func merge(sessionId: String, status: String, pending: Int, accumulatePending: Bool = true) {
            guard !sessionId.isEmpty else { return }
            let prev = map[sessionId]
            let bestStatus: String
            if let prev, runStatusPriority(prev.status) > runStatusPriority(status) {
                bestStatus = prev.status
            } else {
                bestStatus = status
            }
            let nextPending = accumulatePending
                ? (prev?.pending ?? 0) + pending
                : max(prev?.pending ?? 0, pending)
            map[sessionId] = (bestStatus, nextPending)
        }

        for run in liveRunsByDevice[deviceId] ?? [] where run.superseded != true {
            guard let sid = run.sessionId, isForegroundVisibleRun(deviceId: deviceId, run: run) else { continue }
            let st = run.status ?? ""
            let pending = run.pendingCount ?? 0
            if blocksClearingRunStatus(st) || pending > 0 {
                merge(sessionId: sid, status: st, pending: pending, accumulatePending: true)
            }
        }

        var overviewPendingBySession: [String: Int] = [:]
        for req in overviewRequestsByDevice[deviceId] ?? [] where req.status == "pending" {
            if let sid = req.sessionId, !sid.isEmpty {
                overviewPendingBySession[sid, default: 0] += 1
            }
        }
        for (sid, count) in overviewPendingBySession where count > 0 {
            merge(sessionId: sid, status: "waiting_user", pending: count, accumulatePending: false)
        }

        // Also overlay the currently open conversation's freshly loaded runs/requests
        // so newly started runs immediately block clearing before the next overview poll.
        // Uses `@ObservationIgnored` `currentActiveChatKey` so navigation push/pop never
        // subscribes Root/Tab/Feed/Works views to `activeChatKey` transitions.
        if let activeKey = currentActiveChatKey,
           let parsed = parseChatKey(activeKey),
           parsed.deviceId == deviceId,
           let records = chatRecordsByKey[activeKey] {
            var pendingBySession: [String: Int] = [:]
            for req in records where req.kind == "request" && req.status == "pending" {
                if let sid = req.sessionId, !sid.isEmpty {
                    pendingBySession[sid, default: 0] += 1
                }
            }
            for run in records where run.kind == "run" && run.superseded != true {
                guard let sid = run.sessionId, !sid.isEmpty, isForegroundVisibleRun(deviceId: deviceId, run: run) else { continue }
                let st = run.status ?? ""
                if blocksClearingRunStatus(st) {
                    merge(sessionId: sid, status: st, pending: 0, accumulatePending: false)
                }
            }
            for (sid, count) in pendingBySession where count > 0 {
                merge(sessionId: sid, status: "waiting_user", pending: count, accumulatePending: false)
            }
        }

        // Overlay in-flight optimistic sends so navigating back to Feed or opening the Drawer
        // immediately reflects newly sent messages/topics before the remote overview sync lands.
        if !pendingSends.isEmpty {
            let now = Date().timeIntervalSince1970
            for pending in pendingSends where pending.deviceId == deviceId {
                if let acceptedAt = pending.acceptedAt, now - acceptedAt > 60 { continue }
                if pending.acceptedAt == nil, now - pending.createdAt > 120 { continue }
                switch pending.mode {
                case .topicReply(let tid):
                    if !tid.isEmpty {
                        merge(sessionId: tid, status: "starting", pending: 0, accumulatePending: false)
                    }
                case .newTopic:
                    let sid = (pending.confirmedSessionId?.isEmpty == false) ? pending.confirmedSessionId! : pending.localId
                    merge(sessionId: sid, status: "starting", pending: 0, accumulatePending: false)
                case .main:
                    if let sid = pending.confirmedSessionId, !sid.isEmpty {
                        merge(sessionId: sid, status: "starting", pending: 0, accumulatePending: false)
                    } else if let cid = pending.effectiveChatId, !cid.isEmpty,
                              let mainSid = mainSessionIdForChat(deviceId: deviceId, chatId: cid, isPrivate: pending.isPrivate) {
                        merge(sessionId: mainSid, status: "starting", pending: 0, accumulatePending: false)
                    }
                }
            }
        }
        return map
    }

    func effectiveSessionActiveState(
        deviceId: String,
        session: ArchiveRecord,
        overlay: [String: (status: String, pending: Int)]? = nil
    ) -> (status: String, pending: Int, blocked: Bool) {
        let ov = (overlay ?? activeSessionOverlay(for: deviceId))[session.id]
        if liveRunsByDevice[deviceId] != nil {
            let status = ov?.status ?? ""
            let pending = ov?.pending ?? 0
            let blocked = pending > 0 || blocksClearingRunStatus(status)
            return (status, pending, blocked)
        }
        let baseStatus = session.activeStatus ?? ""
        let overlayStatus = ov?.status ?? ""
        let status = runStatusPriority(overlayStatus) > runStatusPriority(baseStatus) ? overlayStatus : baseStatus
        let pending = max(session.pendingCount ?? 0, ov?.pending ?? 0)
        let blocked = pending > 0 || blocksClearingRunStatus(status)
        return (status, pending, blocked)
    }

    func isSessionBlockedFromClearing(deviceId: String, sessionId: String) -> Bool {
        guard !sessionId.isEmpty else { return false }
        let overlay = activeSessionOverlay(for: deviceId)
        if let ov = overlay[sessionId], ov.pending > 0 || blocksClearingRunStatus(ov.status) {
            return true
        }
        if let sess = mergedIndex(for: deviceId).first(where: { $0.kind == "session" && $0.id == sessionId }) {
            return effectiveSessionActiveState(deviceId: deviceId, session: sess, overlay: overlay).blocked
        }
        return false
    }

    func hasSessionDraft(deviceId: String, session: ArchiveRecord) -> Bool {
        if session.type == "topic" {
            return hasComposerDraftInput(forKey: topicDraftKey(deviceId: deviceId, topicId: session.id))
        }
        if session.type == "main", let chatId = session.chatId, !chatId.isEmpty {
            return hasComposerDraftInput(forKey: chatDraftKey(deviceId: deviceId, chatId: chatId))
        }
        return false
    }

    func isSessionCleared(
        deviceId: String,
        session: ArchiveRecord,
        isActiveRun: Bool = false,
        overlay: [String: (status: String, pending: Int)]? = nil
    ) -> Bool {
        if isActiveRun {
            return false
        }
        if session.type == "topic" && isTopicPinned(deviceId: deviceId, session: session) {
            return false
        }
        if isSessionProtectedByWatch(deviceId: deviceId, sessionId: session.id) {
            return false
        }
        let state = effectiveSessionActiveState(deviceId: deviceId, session: session, overlay: overlay)
        if state.blocked || isSessionUnread(deviceId: deviceId, session: session) || hasSessionDraft(deviceId: deviceId, session: session) {
            return false
        }
        let cleared = effectiveClearedCursor(deviceId: deviceId, session: session)
        guard cleared > 0 else { return false }
        let unreadSeq = session.unreadSequence ?? 0
        return unreadSeq <= cleared
    }

    func clearSessions(
        deviceId: String,
        marks: [ClearMark],
        alsoMarkRead readMarks: [ReadMark] = []
    ) {
        let overlay = activeSessionOverlay(for: deviceId)
        let sessionsById = Dictionary(
            mergedIndex(for: deviceId)
                .filter { $0.kind == "session" }
                .map { ($0.id, $0) },
            uniquingKeysWith: { _, new in new }
        )
        var skippedActive = 0
        var skippedDraft = 0
        var skippedPinned = 0
        var skippedWatched = 0
        let normalized = marks.compactMap { m -> ClearMark? in
            guard !m.sessionId.isEmpty else { return nil }
            let blocked: Bool
            let hasDraft: Bool
            let isPinned: Bool
            let isWatched = isSessionProtectedByWatch(deviceId: deviceId, sessionId: m.sessionId)
            if let sess = sessionsById[m.sessionId] {
                blocked = effectiveSessionActiveState(deviceId: deviceId, session: sess, overlay: overlay).blocked
                hasDraft = hasSessionDraft(deviceId: deviceId, session: sess)
                isPinned = isTopicPinned(deviceId: deviceId, session: sess)
            } else {
                if let ov = overlay[m.sessionId] {
                    blocked = ov.pending > 0 || blocksClearingRunStatus(ov.status)
                } else {
                    blocked = false
                }
                hasDraft = hasComposerDraftInput(forKey: topicDraftKey(deviceId: deviceId, topicId: m.sessionId))
                isPinned = isTopicPinned(deviceId: deviceId, topicId: m.sessionId)
            }
            if isPinned {
                skippedPinned += 1
                return nil
            }
            if isWatched {
                skippedWatched += 1
                return nil
            }
            if blocked {
                skippedActive += 1
                return nil
            }
            if hasDraft {
                skippedDraft += 1
                return nil
            }
            return ClearMark(sessionId: m.sessionId, sequence: max(m.sequence, 1))
        }
        guard !normalized.isEmpty else {
            if skippedActive > 0 {
                showBanner(L("运行中的会话或话题暂不支持清理", "Cannot clear running sessions or topics"))
            } else if skippedWatched > 0 {
                showBanner(L("盯盘中的会话暂不支持清理，请先暂停或停止盯盘", "Sessions with active watches can't be cleared. Pause or stop the watch first."))
            } else if skippedDraft > 0 {
                showBanner(L("有未发送草稿的会话暂不支持清理", "Cannot clear sessions with unsent drafts"))
            } else if skippedPinned > 0 {
                showBanner(L("已置顶的话题暂不支持清理", "Cannot clear pinned topics"))
            }
            return
        }
        let allowedSessionIds = Set(normalized.map(\.sessionId))
        Haptics.light()

        // Mark unread idle sessions read atomically so Desktop & Mobile agree on readAndIdle + cleared
        let filteredReadMarks: [ReadMark] = readMarks.compactMap { mark in
            guard !mark.sessionId.isEmpty, allowedSessionIds.contains(mark.sessionId) else { return nil }
            let sess = sessionsById[mark.sessionId]
            let unreadSeq = sess?.unreadSequence ?? 0
            let manualSeq = sess?.manualUnreadSequence ?? 0
            let hasManualUnread = manualSeq > 0 && manualSeq >= unreadSeq
            let key = "\(deviceId):\(mark.sessionId)"
            let current = max(sess?.readSequence ?? 0, localReadCursors[key] ?? 0)
            let targetSeq = max(mark.sequence, hasManualUnread ? max(unreadSeq, 1) : 0)
            guard targetSeq > 0, (targetSeq > current || hasManualUnread) else { return nil }
            return ReadMark(sessionId: mark.sessionId, sequence: targetSeq)
        }
        if !filteredReadMarks.isEmpty {
            var clearedManualSessionIds = Set<String>()
            var readCursorsChanged = false
            var manualClearsChanged = false
            for mark in filteredReadMarks {
                let sess = sessionsById[mark.sessionId]
                let unreadSeq = sess?.unreadSequence ?? 0
                let key = "\(deviceId):\(mark.sessionId)"
                if sess == nil || unreadSeq > 0 {
                    let cursorTarget = sess != nil ? min(mark.sequence, unreadSeq) : mark.sequence
                    if cursorTarget > (localReadCursors[key] ?? 0) {
                        localReadCursors[key] = cursorTarget
                        readCursorsChanged = true
                    }
                }
                if let manualSeq = sess?.manualUnreadSequence, manualSeq > 0 {
                    clearedManualSessionIds.insert(mark.sessionId)
                    if manualSeq > (localManualUnreadClears[key] ?? 0) {
                        localManualUnreadClears[key] = manualSeq
                        manualClearsChanged = true
                    }
                }
            }
            if readCursorsChanged {
                db.saveKV(localReadCursors, forKey: "read_cursors")
            }
            if manualClearsChanged {
                db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
            }
            if !clearedManualSessionIds.isEmpty, var indexRecords = indexByDevice[deviceId] {
                var updatedRecords: [ArchiveRecord] = []
                for i in indexRecords.indices
                where indexRecords[i].kind == "session"
                    && clearedManualSessionIds.contains(indexRecords[i].id)
                    && indexRecords[i].manualUnreadSequence != nil {
                    indexRecords[i].manualUnreadSequence = nil
                    updatedRecords.append(indexRecords[i])
                }
                if !updatedRecords.isEmpty {
                    indexByDevice[deviceId] = indexRecords
                    db.upsertRecords(scope: "index:\(deviceId)", records: updatedRecords)
                }
            }
        }

        for m in normalized {
            let key = "\(deviceId):\(m.sessionId)"
            localClearedCursors[key] = max(localClearedCursors[key] ?? 0, m.sequence)
            localClearedRestoreBase.removeValue(forKey: key)
        }
        db.saveKV(localClearedCursors, forKey: "cleared_cursors")
        db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        invalidateDerivedProjections(deviceId: deviceId)
        guard isPaired else { return }
        let clearPayload = ClearSyncRequest(deviceId: deviceId, items: normalized)
        let readPayload = filteredReadMarks.isEmpty ? nil : ReadSyncRequest(deviceId: deviceId, items: filteredReadMarks)
        Task {
            if let readPayload {
                await syncReadMarks(deviceId: deviceId, payload: readPayload)
            }
            await syncClearMarks(deviceId: deviceId, payload: clearPayload)
        }
    }

    func clearAgentCompleted(_ row: AgentFeedRow) {
        clearAgentCompleted(
            deviceId: row.device.id,
            agentName: row.name,
            marks: row.clearableMarks,
            readMarks: row.clearableReadMarks,
            hasActive: row.isRunning || row.pendingApprovalCount > 0,
            hasPinned: row.pinnedTopicCount > 0,
            hasActiveWatch: row.activeWatchCount > 0
        )
    }

    func clearAgentCompleted(
        deviceId: String,
        agentName: String,
        marks: [ClearMark],
        readMarks: [ReadMark],
        hasActive: Bool,
        hasPinned: Bool = false,
        hasActiveWatch: Bool = false
    ) {
        guard !marks.isEmpty else {
            if hasActive {
                showBanner(L("「\(agentName)」运行中的会话暂不支持清理", "Cannot clear running sessions in \(agentName)"))
            } else if hasActiveWatch {
                showBanner(L("「\(agentName)」盯盘中的会话不会被清理，请先暂停或停止盯盘", "Watched sessions in \(agentName) won't be cleared"))
            } else if hasPinned {
                showBanner(L("「\(agentName)」的已置顶话题不会被清理", "Pinned topics in \(agentName) won't be cleared"))
            } else {
                showBanner(L("「\(agentName)」暂无可清理的已完成会话", "No completed sessions to clear in \(agentName)"))
            }
            return
        }
        clearSessions(
            deviceId: deviceId,
            marks: marks,
            alsoMarkRead: readMarks
        )
    }

    func clearSingleTopic(deviceId: String, topicId: String, unreadSequence: Int64) {
        let sess = sessionRecord(deviceId: deviceId, sessionId: topicId)
        let isUnread = sess.map { isSessionUnread(deviceId: deviceId, session: $0) } ?? (unreadSequence > 0)
        let readMarks = (unreadSequence > 0 || isUnread)
            ? [ReadMark(sessionId: topicId, sequence: max(unreadSequence, 1))]
            : []
        clearSessions(
            deviceId: deviceId,
            marks: [ClearMark(sessionId: topicId, sequence: max(unreadSequence, 1))],
            alsoMarkRead: readMarks
        )
    }

    func restoreSessions(deviceId: String, sessionIds: [String], banner: String? = nil) {
        let ids = sessionIds.filter { !$0.isEmpty }
        guard !ids.isEmpty else { return }
        Haptics.light()
        let serverBySession = Dictionary(
            mergedIndex(for: deviceId)
                .filter { $0.kind == "session" }
                .map { ($0.id, $0.clearedSequence ?? 0) },
            uniquingKeysWith: max
        )
        let marks = ids.map { ClearMark(sessionId: $0, sequence: 0) }
        for id in ids {
            let key = "\(deviceId):\(id)"
            let currentServer = serverBySession[id] ?? 0
            localClearedCursors[key] = 0
            localClearedRestoreBase[key] = currentServer
        }
        db.saveKV(localClearedCursors, forKey: "cleared_cursors")
        db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        invalidateDerivedProjections(deviceId: deviceId)
        if let banner { showBanner(banner) }
        guard isPaired else { return }
        let payload = ClearSyncRequest(deviceId: deviceId, items: marks)
        Task {
            await syncClearMarks(deviceId: deviceId, payload: payload)
        }
    }

    func unreadMainSequence(deviceId: String, chatId: String) -> Int64 {
        guard !deviceId.isEmpty, !chatId.isEmpty else { return 0 }
        for rec in mergedIndex(for: deviceId)
        where rec.kind == "session" && rec.chatId == chatId && rec.type == "main" {
            let unreadSeq = rec.unreadSequence ?? 0
            let serverRead = rec.readSequence ?? 0
            let key = "\(deviceId):\(rec.id)"
            let effectiveRead = max(serverRead, localReadCursors[key] ?? 0)
            if unreadSeq > effectiveRead {
                return unreadSeq
            }
        }
        return 0
    }

    func markSessionsRead(deviceId: String, marks: [ReadMark], banner: String? = nil, forceSync: Bool = false) {
        var sessionById: [String: ArchiveRecord] = [:]
        var serverReadBySession: [String: Int64] = [:]
        var chatIdBySession: [String: String] = [:]
        for rec in mergedIndex(for: deviceId) where rec.kind == "session" {
            sessionById[rec.id] = rec
            let readSeq = rec.readSequence ?? 0
            if let prev = serverReadBySession[rec.id] {
                if readSeq > prev { serverReadBySession[rec.id] = readSeq }
            } else {
                serverReadBySession[rec.id] = readSeq
            }
            if let cid = rec.chatId, !cid.isEmpty {
                chatIdBySession[rec.id] = cid
            }
        }
        let filtered: [ReadMark] = marks.compactMap { mark in
            guard !mark.sessionId.isEmpty else { return nil }
            let sess = sessionById[mark.sessionId]
            let unreadSeq = sess?.unreadSequence ?? 0
            let manualSeq = sess?.manualUnreadSequence ?? 0
            let hasManualUnread = manualSeq > 0 && manualSeq >= unreadSeq
            let key = "\(deviceId):\(mark.sessionId)"
            let current = max(
                serverReadBySession[mark.sessionId] ?? 0,
                localReadCursors[key] ?? 0
            )
            let targetSeq = max(mark.sequence, hasManualUnread ? max(unreadSeq, 1) : 0)
            guard targetSeq > 0, (targetSeq > current || hasManualUnread || forceSync) else { return nil }
            return ReadMark(sessionId: mark.sessionId, sequence: targetSeq)
        }
        guard !filtered.isEmpty else { return }

        var affectedChatIds = Set<String>()
        var hasUnresolvedChat = false
        var clearedManualSessionIds = Set<String>()
        var readCursorsChanged = false
        var manualClearsChanged = false
        for mark in filtered {
            let key = "\(deviceId):\(mark.sessionId)"
            let sess = sessionById[mark.sessionId]
            let unreadSeq = sess?.unreadSequence ?? 0
            if sess == nil || unreadSeq > 0 {
                let cursorTarget = sess != nil ? min(mark.sequence, unreadSeq) : mark.sequence
                if cursorTarget > (localReadCursors[key] ?? 0) {
                    localReadCursors[key] = cursorTarget
                    readCursorsChanged = true
                }
            }
            if let manualSeq = sess?.manualUnreadSequence, manualSeq > 0 {
                clearedManualSessionIds.insert(mark.sessionId)
                if manualSeq > (localManualUnreadClears[key] ?? 0) {
                    localManualUnreadClears[key] = manualSeq
                    manualClearsChanged = true
                }
            }
            if let cid = chatIdBySession[mark.sessionId] {
                affectedChatIds.insert(cid)
            } else {
                hasUnresolvedChat = true
            }
        }
        if readCursorsChanged {
            db.saveKV(localReadCursors, forKey: "read_cursors")
        }
        if manualClearsChanged {
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }
        if !clearedManualSessionIds.isEmpty, var indexRecords = indexByDevice[deviceId] {
            var updatedRecords: [ArchiveRecord] = []
            for i in indexRecords.indices
            where indexRecords[i].kind == "session"
                && clearedManualSessionIds.contains(indexRecords[i].id)
                && indexRecords[i].manualUnreadSequence != nil {
                indexRecords[i].manualUnreadSequence = nil
                updatedRecords.append(indexRecords[i])
            }
            if !updatedRecords.isEmpty {
                indexByDevice[deviceId] = indexRecords
                db.upsertRecords(scope: "index:\(deviceId)", records: updatedRecords)
            }
        }
        invalidateDerivedProjections(
            deviceId: deviceId,
            affectedChatIds: (hasUnresolvedChat || affectedChatIds.isEmpty) ? nil : affectedChatIds
        )

        if let banner {
            showBanner(banner)
        }

        guard isPaired else { return }
        let payload = ReadSyncRequest(deviceId: deviceId, items: filtered)
        Task {
            await syncReadMarks(deviceId: deviceId, payload: payload)
        }
    }

    private func enqueuePendingReadSync(deviceId: String, items: [ReadMark]) {
        for item in items where !item.sessionId.isEmpty && item.sequence > 0 {
            let cur = pendingReadSyncByDevice[deviceId]?[item.sessionId] ?? 0
            if item.sequence > cur {
                pendingReadSyncByDevice[deviceId, default: [:]][item.sessionId] = item.sequence
            }
        }
    }

    private func clearPendingReadSync(deviceId: String, items: [ReadMark]) {
        guard var pending = pendingReadSyncByDevice[deviceId] else { return }
        for item in items {
            if let cur = pending[item.sessionId], cur <= item.sequence {
                pending.removeValue(forKey: item.sessionId)
            }
        }
        if pending.isEmpty {
            pendingReadSyncByDevice.removeValue(forKey: deviceId)
        } else {
            pendingReadSyncByDevice[deviceId] = pending
        }
    }

    private func enqueuePendingClearSync(deviceId: String, items: [ClearMark]) {
        for item in items where !item.sessionId.isEmpty {
            pendingClearSyncByDevice[deviceId, default: [:]][item.sessionId] = item.sequence
        }
    }

    private func clearPendingClearSync(deviceId: String, items: [ClearMark]) {
        guard var pending = pendingClearSyncByDevice[deviceId] else { return }
        for item in items {
            if pending[item.sessionId] == item.sequence {
                pending.removeValue(forKey: item.sessionId)
            }
        }
        if pending.isEmpty {
            pendingClearSyncByDevice.removeValue(forKey: deviceId)
        } else {
            pendingClearSyncByDevice[deviceId] = pending
        }
    }

    func flushPendingStateSync(spacePath sPath: String) async {
        let readSnapshot = pendingReadSyncByDevice
        for (deviceId, marksMap) in readSnapshot where !marksMap.isEmpty {
            let items = marksMap.map { ReadMark(sessionId: $0.key, sequence: $0.value) }
            await syncReadMarks(deviceId: deviceId, payload: ReadSyncRequest(deviceId: deviceId, items: items))
        }
        let clearSnapshot = pendingClearSyncByDevice
        for (deviceId, marksMap) in clearSnapshot where !marksMap.isEmpty {
            let items = marksMap.map { ClearMark(sessionId: $0.key, sequence: $0.value) }
            await syncClearMarks(deviceId: deviceId, payload: ClearSyncRequest(deviceId: deviceId, items: items))
        }
        let pinSnapshot = pendingPinSyncByDevice
        for (deviceId, pinsMap) in pinSnapshot where !pinsMap.isEmpty && hasNativeOwner(deviceId) {
            let items = pinsMap.map { PinMark(sessionId: $0.key, pinnedAt: $0.value) }
            do {
                try await bridge.requestVoid("POST", path: "/api/nodes/\(deviceId)/sessions/pinned", body: SessionItemsRequest(items: items))
                for item in items {
                    if pendingPinSyncByDevice[deviceId]?[item.sessionId] == item.pinnedAt {
                        pendingPinSyncByDevice[deviceId]?.removeValue(forKey: item.sessionId)
                    }
                }
                if pendingPinSyncByDevice[deviceId]?.isEmpty == true {
                    pendingPinSyncByDevice.removeValue(forKey: deviceId)
                }
            } catch {
                // Keep queued for next refresh.
            }
        }
    }

    private func syncReadMarks(deviceId: String, payload: ReadSyncRequest) async {
        enqueuePendingReadSync(deviceId: deviceId, items: payload.items)
        do {
            try await bridge.requestVoid(
                "POST",
                path: "/api/nodes/\(deviceId)/sessions/read",
                body: SessionItemsRequest(items: payload.items)
            )
            clearPendingReadSync(deviceId: deviceId, items: payload.items)
        } catch {
            // Retry on next refresh if the host is unreachable and Dropbox could not queue.
        }
    }

    private func syncClearMarks(deviceId: String, payload: ClearSyncRequest) async {
        enqueuePendingClearSync(deviceId: deviceId, items: payload.items)
        do {
            try await bridge.requestVoid(
                "POST",
                path: "/api/nodes/\(deviceId)/sessions/cleared",
                body: SessionItemsRequest(items: payload.items)
            )
            clearPendingClearSync(deviceId: deviceId, items: payload.items)
        } catch {
            // Retry on next refresh if the host is unreachable and Dropbox could not queue.
        }
    }

    func markAgentRead(_ row: AgentFeedRow) {
        guard !row.unreadSessionMarks.isEmpty else { return }
        Haptics.light()
        markSessionsRead(
            deviceId: row.device.id,
            marks: row.unreadSessionMarks,
            banner: L("「\(row.name)」已标为已读并同步到桌面", "Marked \(row.name) as read and synced to Desktop")
        )
    }

    func markAllRead(deviceId: String? = nil) {
        markAllRead(includedDeviceIds: deviceId.map { Set([$0]) })
    }

    func markAllRead(includedDeviceIds: Set<String>?) {
        let hiddenSet = Set(hiddenAgentKeys)
        var grouped: [String: [ReadMark]] = [:]
        for row in cachedFeedRows where !row.unreadSessionMarks.isEmpty {
            if hiddenSet.contains(row.id) { continue }
            if let included = includedDeviceIds, !included.contains(row.device.id) { continue }
            grouped[row.device.id, default: []].append(contentsOf: row.unreadSessionMarks)
        }
        guard !grouped.isEmpty else { return }
        Haptics.medium()
        for (devId, marks) in grouped {
            markSessionsRead(deviceId: devId, marks: marks)
        }
        if let included = includedDeviceIds, included.count == 1,
           let onlyId = included.first,
           let name = hostDevices.first(where: { $0.id == onlyId })?.name {
            showBanner(L("「\(name)」已全部标为已读并同步至桌面", "Marked all in \(name) as read and synced to Desktop"))
        } else {
            showBanner(L("全部已读状态已同步至桌面", "All read states synced to Desktop"))
        }
    }

    // MARK: - Pinning, Local Hiding & Feed Device Scope

    func isPinned(_ rowId: String) -> Bool {
        pinnedAgentKeys.contains(rowId)
    }

    func togglePin(_ rowId: String) {
        Haptics.light()
        if let idx = pinnedAgentKeys.firstIndex(of: rowId) {
            pinnedAgentKeys.remove(at: idx)
        } else {
            pinnedAgentKeys.insert(rowId, at: 0)
        }
        UserDefaults.standard.set(pinnedAgentKeys, forKey: "lever.pinnedAgents")
        invalidateDerivedProjections()
    }

    func isAgentHidden(_ rowId: String) -> Bool {
        hiddenAgentKeys.contains(rowId)
    }

    private func recomputeVisibleUnreadBadge() {
        let hiddenSet = Set(hiddenAgentKeys)
        let unreadSum = cachedFeedRows.reduce(0) { acc, row in
            hiddenSet.contains(row.id) ? acc : (acc + row.unreadSessionCount)
        }
        if cachedTotalUnread != unreadSum {
            cachedTotalUnread = unreadSum
        }
        syncAppIconBadge()
    }

    func hideAgent(_ rowId: String, name: String? = nil) {
        guard !rowId.isEmpty, !hiddenAgentKeys.contains(rowId) else { return }
        Haptics.light()
        hiddenAgentKeys.append(rowId)
        UserDefaults.standard.set(hiddenAgentKeys, forKey: "lever.hiddenAgents")
        recomputeVisibleUnreadBadge()
        if let name, !name.isEmpty {
            showBanner(L("已在本设备隐藏「\(name)」", "Hidden \"\(name)\" on this device"))
        } else {
            showBanner(L("已在本设备隐藏该 Agent", "Hidden agent on this device"))
        }
    }

    func unhideAgent(_ rowId: String) {
        guard let idx = hiddenAgentKeys.firstIndex(of: rowId) else { return }
        Haptics.light()
        hiddenAgentKeys.remove(at: idx)
        UserDefaults.standard.set(hiddenAgentKeys, forKey: "lever.hiddenAgents")
        recomputeVisibleUnreadBadge()
    }

    func unhideAgents(_ rowIds: [String]) {
        let removeSet = Set(rowIds)
        guard !removeSet.isEmpty else { return }
        let next = hiddenAgentKeys.filter { !removeSet.contains($0) }
        guard next.count != hiddenAgentKeys.count else { return }
        Haptics.light()
        hiddenAgentKeys = next
        UserDefaults.standard.set(hiddenAgentKeys, forKey: "lever.hiddenAgents")
        recomputeVisibleUnreadBadge()
    }

    func isFeedDeviceIncluded(_ deviceId: String) -> Bool {
        !excludedFeedDeviceIds.contains(deviceId)
    }

    func toggleFeedDevice(_ deviceId: String) {
        Haptics.light()
        if excludedFeedDeviceIds.contains(deviceId) {
            excludedFeedDeviceIds.remove(deviceId)
        } else {
            excludedFeedDeviceIds.insert(deviceId)
        }
        UserDefaults.standard.set(Array(excludedFeedDeviceIds).sorted(), forKey: "lever.excludedFeedDevices")
    }

    func selectOnlyFeedDevice(_ deviceId: String) {
        Haptics.light()
        excludedFeedDeviceIds = Set(hostDevices.map(\.id).filter { $0 != deviceId })
        UserDefaults.standard.set(Array(excludedFeedDeviceIds).sorted(), forKey: "lever.excludedFeedDevices")
    }

    func selectAllFeedDevices() {
        guard !excludedFeedDeviceIds.isEmpty else { return }
        Haptics.light()
        excludedFeedDeviceIds.removeAll()
        UserDefaults.standard.removeObject(forKey: "lever.excludedFeedDevices")
    }

    func seedManualOrderIfNeeded() {
        let currentIds = cachedFeedRows.map(\.id)
        guard !currentIds.isEmpty else { return }
        let currentSet = Set(currentIds)
        if manualAgentOrder.contains(where: { currentSet.contains($0) }) {
            return
        }
        manualAgentOrder = currentIds
        UserDefaults.standard.set(manualAgentOrder, forKey: "lever.manualAgentOrder")
    }

    /// Builds the full base ID list for a manual reorder operation:
    /// - In `.manual` mode, starts from the displayed manual order plus any saved IDs for other paired devices.
    /// - From `.recent` / `.name`, snapshots the current displayed order so dragging starts from what the user sees (matching Desktop).
    func currentManualBaseOrder() -> [String] {
        var seen = Set<String>()
        var base: [String] = []
        base.reserveCapacity(cachedFeedRows.count + manualAgentOrder.count)
        for row in cachedFeedRows {
            if seen.insert(row.id).inserted {
                base.append(row.id)
            }
        }
        let validDevices = Set(hostDevices.map(\.id))
        for savedId in manualAgentOrder where !seen.contains(savedId) {
            if let colon = savedId.firstIndex(of: ":"),
               validDevices.contains(String(savedId[..<colon])) {
                seen.insert(savedId)
                base.append(savedId)
            }
        }
        return base
    }

    func moveAgents(visibleIds: [String], fromOffsets: IndexSet, toOffset: Int) {
        guard !visibleIds.isEmpty else { return }
        var reorderedVisible = visibleIds
        reorderedVisible.move(fromOffsets: fromOffsets, toOffset: toOffset)
        guard reorderedVisible != visibleIds else { return }

        let base = AgentFeedSorting.applySubsequenceOrder(
            base: currentManualBaseOrder(),
            visibleIds: visibleIds,
            reorderedVisible: reorderedVisible
        )
        commitManualOrder(base)
    }

    func moveAgentToTop(_ rowId: String) {
        guard !rowId.isEmpty else { return }
        Haptics.light()
        var base = currentManualBaseOrder()
        base.removeAll { $0 == rowId }
        base.insert(rowId, at: 0)
        commitManualOrder(base)
        showBanner(L("已移至顶部", "Moved to top"))
    }

    func resetManualAgentOrder(using mode: AgentSortPreference) {
        guard mode != .manual else { return }
        Haptics.light()
        let ordered = AgentFeedSorting.sortFeedRows(
            cachedFeedRows,
            preference: mode,
            prioritizePendingApprovals: prioritizePendingApprovals,
            pinnedIds: Set(pinnedAgentKeys),
            manualOrder: manualAgentOrder
        )
        let orderedIds = ordered.map(\.id)
        let orderedSet = Set(orderedIds)
        let validDevices = Set(hostDevices.map(\.id))
        let preserved = manualAgentOrder.filter { id in
            guard !orderedSet.contains(id), let colon = id.firstIndex(of: ":") else { return false }
            return validDevices.contains(String(id[..<colon]))
        }
        commitManualOrder(orderedIds + preserved)
        showBanner(mode == .recent
            ? L("已按最近活跃重置顺序", "Order reset by recent activity")
            : L("已按名称重置顺序", "Order reset by name"))
    }

    private func commitManualOrder(_ nextOrder: [String]) {
        isBatchingSortUpdate = true
        manualAgentOrder = nextOrder
        UserDefaults.standard.set(manualAgentOrder, forKey: "lever.manualAgentOrder")
        if agentSortPreference != .manual {
            agentSortPreference = .manual
        }
        isBatchingSortUpdate = false
        invalidateDerivedProjections()
    }

    func removeAgentOrderState(forDevice deviceId: String) {
        let prefix = "\(deviceId):"
        let filteredManual = manualAgentOrder.filter { !$0.hasPrefix(prefix) }
        if filteredManual.count != manualAgentOrder.count {
            manualAgentOrder = filteredManual
            UserDefaults.standard.set(manualAgentOrder, forKey: "lever.manualAgentOrder")
        }
        let filteredPinned = pinnedAgentKeys.filter { !$0.hasPrefix(prefix) }
        if filteredPinned.count != pinnedAgentKeys.count {
            pinnedAgentKeys = filteredPinned
            UserDefaults.standard.set(pinnedAgentKeys, forKey: "lever.pinnedAgents")
        }
        let filteredHidden = hiddenAgentKeys.filter { !$0.hasPrefix(prefix) }
        if filteredHidden.count != hiddenAgentKeys.count {
            hiddenAgentKeys = filteredHidden
            UserDefaults.standard.set(hiddenAgentKeys, forKey: "lever.hiddenAgents")
        }
        if excludedFeedDeviceIds.remove(deviceId) != nil {
            UserDefaults.standard.set(Array(excludedFeedDeviceIds).sorted(), forKey: "lever.excludedFeedDevices")
        }
        if worksDeviceFilter == deviceId {
            worksDeviceFilter = nil
        }
        if automationsDeviceFilter == deviceId {
            automationsDeviceFilter = nil
        }
    }

    func pruneAgentOrderState(retainingDeviceIds retained: Set<String>) {
        func keep(_ id: String) -> Bool {
            guard let colon = id.firstIndex(of: ":") else { return false }
            return retained.contains(String(id[..<colon]))
        }
        let filteredManual = manualAgentOrder.filter(keep)
        if filteredManual.count != manualAgentOrder.count {
            manualAgentOrder = filteredManual
            UserDefaults.standard.set(manualAgentOrder, forKey: "lever.manualAgentOrder")
        }
        let filteredPinned = pinnedAgentKeys.filter(keep)
        if filteredPinned.count != pinnedAgentKeys.count {
            pinnedAgentKeys = filteredPinned
            UserDefaults.standard.set(pinnedAgentKeys, forKey: "lever.pinnedAgents")
        }
        let filteredHidden = hiddenAgentKeys.filter(keep)
        if filteredHidden.count != hiddenAgentKeys.count {
            hiddenAgentKeys = filteredHidden
            UserDefaults.standard.set(hiddenAgentKeys, forKey: "lever.hiddenAgents")
        }
        let filteredExcluded = excludedFeedDeviceIds.intersection(retained)
        if filteredExcluded != excludedFeedDeviceIds {
            excludedFeedDeviceIds = filteredExcluded
            UserDefaults.standard.set(Array(excludedFeedDeviceIds).sorted(), forKey: "lever.excludedFeedDevices")
        }
        if let wf = worksDeviceFilter, !retained.contains(wf) {
            worksDeviceFilter = nil
        }
        if let af = automationsDeviceFilter, !retained.contains(af) {
            automationsDeviceFilter = nil
        }
    }
}
