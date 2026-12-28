import Foundation

extension LeverStore {
    // MARK: - Projection Cache Management

    private func bumpChatAndSessionSignals(deviceId: String, affectedChatIds: Set<String>? = nil) {
        let prefix = "\(deviceId)|"
        for (key, sig) in chatSignalsByKey where key.hasPrefix(prefix) {
            if let affected = affectedChatIds {
                guard let parsed = parseChatKey(key), affected.contains(parsed.chatId) else { continue }
            }
            if activeTopicId != nil && activeChatKey == key {
                dirtyOccludedChatKeys.insert(key)
            } else {
                sig.bump()
            }
        }
        for (sKey, sig) in sessionSignalsByKey where sKey.hasPrefix(prefix) {
            if let affected = affectedChatIds {
                let parts = sKey.split(separator: "|", maxSplits: 3)
                guard parts.count >= 2, affected.contains(String(parts[1])) else { continue }
            }
            sig.bump()
        }
    }

    func invalidateAllProjections() {
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        agentRecordCache.removeAll(keepingCapacity: true)
        sessionRecordCache.removeAll(keepingCapacity: true)
        timelineSnapshotCache.removeAll(keepingCapacity: true)
        timelineSnapshotTextDirtyKeys.removeAll(keepingCapacity: true)
        agentTopicsSnapshotCache.removeAll(keepingCapacity: true)
        drawerDataCache.removeAll(keepingCapacity: true)
        recentConversationsCache = nil
        rebuildFeedProjection()
        for sig in deviceDataSignalsById.values { sig.bump() }
        for sig in deviceAgentsSignalsById.values { sig.bump() }
        for (key, sig) in chatSignalsByKey {
            if activeTopicId != nil && activeChatKey == key {
                dirtyOccludedChatKeys.insert(key)
            } else {
                sig.bump()
            }
        }
        for sig in sessionSignalsByKey.values { sig.bump() }
        for sig in agentTopicsSignalsByKey.values { sig.bump() }
        attentionStateVersion &+= 1
        dataVersion &+= 1
    }

    /// Device-scoped invalidation for index syncs so updates on one device (or a single
    /// background delegated chat on that device) never discard caches or invalidate
    /// unrelated active chat/topic views.
    func invalidateDeviceProjections(
        deviceId: String,
        invalidateTimelines: Bool = true,
        bumpDeviceSignal: Bool = true,
        affectedChatIds: Set<String>? = nil,
        agentsChanged: Bool = true,
        rebuildFeed: Bool = true
    ) {
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        let colonPrefix = "\(deviceId):"
        if agentsChanged {
            for key in Array(agentRecordCache.keys) where key.hasPrefix(colonPrefix) {
                agentRecordCache.removeValue(forKey: key)
            }
        }
        for key in Array(sessionRecordCache.keys) where key.hasPrefix(colonPrefix) {
            sessionRecordCache.removeValue(forKey: key)
        }
        for key in Array(drawerDataCache.keys) where key.hasPrefix(colonPrefix) {
            drawerDataCache.removeValue(forKey: key)
        }
        for key in Array(agentTopicsSnapshotCache.keys) where key.hasPrefix(colonPrefix) {
            agentTopicsSnapshotCache.removeValue(forKey: key)
        }
        if invalidateTimelines {
            let chatPrefix = "\(deviceId)|"
            if let affected = affectedChatIds {
                if !affected.isEmpty {
                    for key in Array(timelineSnapshotCache.keys) where key.hasPrefix(chatPrefix) {
                        if let parsed = parseChatKey(key), affected.contains(parsed.chatId) {
                            timelineSnapshotCache.removeValue(forKey: key)
                            timelineSnapshotTextDirtyKeys.remove(key)
                        }
                    }
                    bumpChatAndSessionSignals(deviceId: deviceId, affectedChatIds: affected)
                }
            } else {
                for key in Array(timelineSnapshotCache.keys) where key.hasPrefix(chatPrefix) {
                    timelineSnapshotCache.removeValue(forKey: key)
                    timelineSnapshotTextDirtyKeys.remove(key)
                }
                bumpChatAndSessionSignals(deviceId: deviceId, affectedChatIds: nil)
            }
        }
        recentConversationsCache = nil
        if rebuildFeed {
            rebuildFeedProjection()
        }
        if agentsChanged {
            deviceAgentsSignalsById[deviceId]?.bump()
        }
        if bumpDeviceSignal {
            deviceDataSignalsById[deviceId]?.bump()
        }
        attentionStateVersion &+= 1
        dataVersion &+= 1
    }

    /// Invalidates projections derived from read/cleared/pin/order state without discarding
    /// agent-record caches (or unrelated devices' timeline & drawer snapshots).
    func invalidateDerivedProjections(deviceId: String? = nil, affectedChatIds: Set<String>? = nil) {
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        if let deviceId, !deviceId.isEmpty {
            let chatPrefix = "\(deviceId)|"
            if let affectedChatIds, !affectedChatIds.isEmpty {
                for key in Array(timelineSnapshotCache.keys) where key.hasPrefix(chatPrefix) {
                    if let parsed = parseChatKey(key), affectedChatIds.contains(parsed.chatId) {
                        timelineSnapshotCache.removeValue(forKey: key)
                        timelineSnapshotTextDirtyKeys.remove(key)
                    }
                }
            } else {
                for key in Array(timelineSnapshotCache.keys) where key.hasPrefix(chatPrefix) {
                    timelineSnapshotCache.removeValue(forKey: key)
                    timelineSnapshotTextDirtyKeys.remove(key)
                }
            }
            let drawerPrefix = "\(deviceId):"
            for key in Array(sessionRecordCache.keys) where key.hasPrefix(drawerPrefix) {
                sessionRecordCache.removeValue(forKey: key)
            }
            for key in Array(drawerDataCache.keys) where key.hasPrefix(drawerPrefix) {
                drawerDataCache.removeValue(forKey: key)
            }
            for key in Array(agentTopicsSnapshotCache.keys) where key.hasPrefix(drawerPrefix) {
                agentTopicsSnapshotCache.removeValue(forKey: key)
            }
            recentConversationsCache = nil
            rebuildFeedProjection()
            bumpChatAndSessionSignals(
                deviceId: deviceId,
                affectedChatIds: (affectedChatIds?.isEmpty == false) ? affectedChatIds : nil
            )
            deviceDataSignalsById[deviceId]?.bump()
            attentionStateVersion &+= 1
            dataVersion &+= 1
        } else {
            sessionRecordCache.removeAll(keepingCapacity: true)
            timelineSnapshotCache.removeAll(keepingCapacity: true)
            timelineSnapshotTextDirtyKeys.removeAll(keepingCapacity: true)
            agentTopicsSnapshotCache.removeAll(keepingCapacity: true)
            drawerDataCache.removeAll(keepingCapacity: true)
            recentConversationsCache = nil
            rebuildFeedProjection()
            for (key, sig) in chatSignalsByKey {
                if activeTopicId != nil && activeChatKey == key {
                    dirtyOccludedChatKeys.insert(key)
                } else {
                    sig.bump()
                }
            }
            for sig in sessionSignalsByKey.values { sig.bump() }
            for sig in deviceDataSignalsById.values { sig.bump() }
            attentionStateVersion &+= 1
            dataVersion &+= 1
        }
    }

    private func scheduleFeedProjectionRebuild() {
        feedProjectionRebuildTask?.cancel()
        let revision = workspaceRevision
        feedProjectionRebuildTask = Task { @MainActor [weak self] in
            try? await Task.sleep(for: .milliseconds(340))
            guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
            self.feedProjectionRebuildTask = nil
            self.rebuildFeedProjection()
        }
    }

    func invalidateDraftProjections(topicChatKeys: Set<String> = []) {
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        drawerDataCache.removeAll(keepingCapacity: true)
        agentTopicsSnapshotCache.removeAll(keepingCapacity: true)
        recentConversationsCache = nil
        rebuildFeedProjection()
        draftVersion &+= 1
        for key in topicChatKeys {
            invalidateChatCache(forKey: key)
        }
    }

    func invalidatePendingSendFeedProjections(deviceId: String) {
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        let prefix = "\(deviceId):"
        for key in Array(drawerDataCache.keys) where key.hasPrefix(prefix) {
            drawerDataCache.removeValue(forKey: key)
        }
        recentConversationsCache = nil
        rebuildFeedProjection()
        deviceDataSignalsById[deviceId]?.bump()
        attentionStateVersion &+= 1
        dataVersion &+= 1
    }

    func activePendingSends(forDevice deviceId: String, agentId: String? = nil) -> [PendingSend] {
        guard !pendingSends.isEmpty else { return [] }
        let now = Date().timeIntervalSince1970
        return pendingSends.filter { pending in
            guard pending.deviceId == deviceId else { return false }
            if let agentId, pending.agentId != agentId { return false }
            if let acceptedAt = pending.acceptedAt, now - acceptedAt > 60 { return false }
            if pending.acceptedAt == nil, now - pending.createdAt > 120 { return false }
            return true
        }
    }

    func invalidateChatCache(forKey key: String, sessionId: String? = nil, bumpAgentTopics: Bool = true) {
        timelineSnapshotCache.removeValue(forKey: key)
        timelineSnapshotTextDirtyKeys.remove(key)
        let isViewingTopicInSameChat = (activeTopicId != nil && activeChatKey == key)
        if bumpAgentTopics {
            if let parsed = parseChatKey(key) {
                let agentId = agentIdForChat(deviceId: parsed.deviceId, chatId: parsed.chatId)
                if let agentId {
                    let agentKey = "\(parsed.deviceId):\(agentId)"
                    agentTopicsSnapshotCache.removeValue(forKey: agentKey)
                    if activeTopicId == nil {
                        if activeAgentTopicsKey == agentKey {
                            agentTopicsSignalsByKey[agentKey]?.bump()
                        }
                    } else {
                        dirtyOccludedAgentTopicsKeys.insert(agentKey)
                    }
                } else {
                    let prefix = "\(parsed.deviceId):"
                    for agentKey in Array(agentTopicsSnapshotCache.keys) where agentKey.hasPrefix(prefix) {
                        agentTopicsSnapshotCache.removeValue(forKey: agentKey)
                    }
                    if activeTopicId == nil, let activeAgentKey = activeAgentTopicsKey, activeAgentKey.hasPrefix(prefix) {
                        agentTopicsSignalsByKey[activeAgentKey]?.bump()
                    } else if activeTopicId != nil {
                        for agentKey in agentTopicsSignalsByKey.keys where agentKey.hasPrefix(prefix) {
                            dirtyOccludedAgentTopicsKeys.insert(agentKey)
                        }
                    }
                }
            } else {
                agentTopicsSnapshotCache.removeAll(keepingCapacity: true)
            }
        }
        recentConversationsCache = nil

        // Keep MasterAttentionProjector cache fresh when this chat is the active session overlay
        // or its device has pending overview requests that this chat's records may have resolved.
        let affectsActiveOverlay = (key == currentActiveChatKey)
        let affectsPendingRequests: Bool = {
            guard let parsed = parseChatKey(key) else { return false }
            return !(overviewRequestsByDevice[parsed.deviceId]?.isEmpty ?? true)
        }()
        if affectsActiveOverlay || affectsPendingRequests {
            attentionStateVersion &+= 1
        }

        if let sessionId, !sessionId.isEmpty {
            sessionSignalsByKey["\(key)|\(sessionId)"]?.bump()
        } else {
            let sessPrefix = "\(key)|"
            for (sKey, sig) in sessionSignalsByKey where sKey.hasPrefix(sessPrefix) {
                sig.bump()
            }
        }

        if isViewingTopicInSameChat {
            // Parent ChatDetailView is occluded beneath TopicDetailView on the NavigationStack;
            // defer waking it until it becomes visible again (including interactive swipe-back).
            dirtyOccludedChatKeys.insert(key)
        } else {
            chatSignalsByKey[key]?.bump()
        }
    }

    func invalidateAgentTopicsCache(deviceId: String, agentId: String) {
        let key = "\(deviceId):\(agentId)"
        agentTopicsSnapshotCache.removeValue(forKey: key)
        if activeTopicId != nil {
            dirtyOccludedAgentTopicsKeys.insert(key)
        } else {
            agentTopicsSignalsByKey[key]?.bump()
        }
    }

    func agentIdForChat(deviceId: String, chatId: String) -> String? {
        if let rec = indexByDevice[deviceId]?.first(where: { $0.kind == "chat" && $0.id == chatId }) {
            return (rec.agentId?.isEmpty == false) ? rec.agentId! : "__chat:\(rec.id)"
        }
        return nil
    }

    // MARK: - Last Exited Chat Per Agent ("Return Where You Came From")

    func lastExitedChatKey(deviceId: String, agentId: String) -> String {
        "\(deviceId):\(agentId)"
    }

    func recordLastExitedChat(deviceId: String, agentId: String, chatId: String?) {
        guard !deviceId.isEmpty, !agentId.isEmpty, let chatId, !chatId.isEmpty else { return }
        let key = lastExitedChatKey(deviceId: deviceId, agentId: agentId)
        guard lastExitedChatByAgent[key] != chatId else { return }
        lastExitedChatByAgent[key] = chatId
        db.saveKV(lastExitedChatByAgent, forKey: "last_exited_chat_by_agent")
        scheduleFeedProjectionRebuild()
    }

    func recordLastExitedNewChatDraft(deviceId: String, agentId: String) {
        guard !deviceId.isEmpty, !agentId.isEmpty else { return }
        let key = lastExitedChatKey(deviceId: deviceId, agentId: agentId)
        guard lastExitedChatByAgent[key] != Self.newChatDraftSentinel else { return }
        lastExitedChatByAgent[key] = Self.newChatDraftSentinel
        db.saveKV(lastExitedChatByAgent, forKey: "last_exited_chat_by_agent")
        scheduleFeedProjectionRebuild()
    }

    func removeLastExitedChats(forDevice deviceId: String) {
        let prefix = "\(deviceId):"
        let hadAny = lastExitedChatByAgent.keys.contains { $0.hasPrefix(prefix) }
        guard hadAny else { return }
        lastExitedChatByAgent = lastExitedChatByAgent.filter { !$0.key.hasPrefix(prefix) }
        db.saveKV(lastExitedChatByAgent, forKey: "last_exited_chat_by_agent")
    }

    func pruneLastExitedChats(retainingDeviceIds retained: Set<String>) {
        let filtered = lastExitedChatByAgent.filter { key, _ in
            guard let colon = key.firstIndex(of: ":") else { return false }
            return retained.contains(String(key[..<colon]))
        }
        guard filtered.count != lastExitedChatByAgent.count else { return }
        lastExitedChatByAgent = filtered
        db.saveKV(lastExitedChatByAgent, forKey: "last_exited_chat_by_agent")
    }

    // MARK: - Memoized Feed, Search, Drawer & Timeline Projections

    func mergedIndex(for deviceId: String) -> [ArchiveRecord] {
        let _ = deviceDataSignal(for: deviceId).version
        return indexByDevice[deviceId] ?? []
    }

    private func resolvedSubRowStatus(
        activeStatus status: String,
        pending: Int,
        hasCompletionHint: Bool,
        isUnread: Bool
    ) -> String {
        if pending > 0 || status == "waiting_user" {
            return "approval"
        }
        if status == "unknown" {
            return "unknown"
        }
        if hasCompletionHint {
            return "syncing"
        }
        if isExecutingRunStatus(status) {
            return "running"
        }
        if status == "queued" {
            return "queued"
        }
        if isUnread {
            return "unread"
        }
        return "idle"
    }

    private func rebuildFeedProjection() {
        var rows: [AgentFeedRow] = []
        var nextUnreadTopics: [String: Set<String>] = [:]
        var nextUnreadMainChats: [String: Set<String>] = [:]
        var nextCanonicalMainChatByAgent: [String: (chatId: String, isPrivate: Bool)] = [:]

        for device in hostDevices where !device.revoked {
            let records = indexByDevice[device.id] ?? []
            let activeOverlay = activeSessionOverlay(for: device.id)
            var agentsMap: [String: ArchiveRecord] = [:]
            var chatsByAgent: [String: [ArchiveRecord]] = [:]
            var sessionsByChat: [String: [ArchiveRecord]] = [:]

            for r in records {
                switch r.kind {
                case "agent":
                    agentsMap[r.id] = r
                    agentRecordCache["\(device.id):\(r.id)"] = r
                case "chat":
                    let aid = (r.agentId?.isEmpty == false) ? r.agentId! : "__chat:\(r.id)"
                    chatsByAgent[aid, default: []].append(r)
                case "session":
                    if let cid = r.chatId {
                        sessionsByChat[cid, default: []].append(r)
                    }
                default:
                    break
                }
            }

            let allAgentIds = Set(agentsMap.keys).union(chatsByAgent.keys).sorted()
            for aid in allAgentIds {
                let agent = agentsMap[aid]
                let rawChats = chatsByAgent[aid] ?? []
                var precomputedChatSortTime: [String: TimeInterval] = Dictionary(minimumCapacity: rawChats.count)
                for c in rawChats {
                    let sessTime = (sessionsByChat[c.id] ?? []).reduce(0.0) { acc, s in
                        let topicDraftTime = s.type == "topic"
                            ? (composerDraftUpdatedAt(forKey: topicDraftKey(deviceId: device.id, topicId: s.id)) ?? 0)
                            : 0
                        return max(acc, max(s.latestSessionActivity.timestamp, topicDraftTime))
                    }
                    let chatDraft = composerDraftUpdatedAt(forKey: chatDraftKey(deviceId: device.id, chatId: c.id)) ?? 0
                    precomputedChatSortTime[c.id] = max(max(sessTime, chatDraft), max(LeverDate.timestamp(c.updatedAt), LeverDate.timestamp(c.createdAt)))
                }
                let chats = rawChats.sorted { lhs, rhs in
                    let lTime = precomputedChatSortTime[lhs.id] ?? 0
                    let rTime = precomputedChatSortTime[rhs.id] ?? 0
                    if lTime != rTime { return lTime > rTime }
                    return lhs.id < rhs.id
                }
                let canonicalTarget = defaultSendChat(
                    deviceId: device.id,
                    agentId: aid,
                    chats: rawChats,
                    sessionsByChat: sessionsByChat
                )
                let canonicalMainChatId: String? = canonicalTarget?.chatId
                if let canonicalTarget {
                    nextCanonicalMainChatByAgent["\(device.id):\(aid)"] = canonicalTarget
                }

                var unreadSessions = 0
                var pendingApprovals = 0
                var isRunning = false
                var isMainRunning = false
                var isSyncingResult = false
                var unreadMarks: [ReadMark] = []
                var clearableMarks: [ClearMark] = []
                var clearableReadMarks: [ReadMark] = []
                var pinnedTopicCount = 0
                var activeWatchCount = 0
                var bestSessionTime: TimeInterval = 0
                var bestSessionPreview: String = ""
                var bestTimeRaw: String?
                var bestDraftTime: TimeInterval = 0
                var mainSessionCandidates: [ActiveMainSessionCue] = []
                var topicCandidates: [(createdTime: TimeInterval, activityTime: TimeInterval, cue: ActiveTopicCue)] = []
                var draftCount = 0
                var bestTopicDraftPreview: String?
                var bestTopicDraftUpdatedAt: TimeInterval = -1

                let newDraftKey = newChatDraftKey(deviceId: device.id, agentId: aid)
                let newDraftPreview = composerDraftPreview(forKey: newDraftKey)
                if newDraftPreview != nil {
                    draftCount += 1
                    bestDraftTime = max(bestDraftTime, composerDraftUpdatedAt(forKey: newDraftKey) ?? 0)
                }

                let agentPending = activePendingSends(forDevice: device.id, agentId: aid)
                var pendingReplyBySessionId: [String: PendingSend] = [:]
                for pending in agentPending {
                    if case .topicReply(let tid) = pending.mode, !tid.isEmpty {
                        if let existing = pendingReplyBySessionId[tid] {
                            if pending.createdAt >= existing.createdAt {
                                pendingReplyBySessionId[tid] = pending
                            }
                        } else {
                            pendingReplyBySessionId[tid] = pending
                        }
                    }
                }
                var allIndexedTopicSessions: [ArchiveRecord] = []
                var seenTopicSessionIds = Set<String>()

                var visibleChats: [ArchiveRecord] = []
                for chat in chats {
                    let cDraftKey = chatDraftKey(deviceId: device.id, chatId: chat.id)
                    let hasChatDraft = hasComposerDraftInput(forKey: cDraftKey)
                    if hasChatDraft {
                        draftCount += 1
                        bestDraftTime = max(bestDraftTime, composerDraftUpdatedAt(forKey: cDraftKey) ?? 0)
                    }
                    let chatSessions = sessionsByChat[chat.id] ?? []
                    var hasForegroundSession = false
                    var hasBackgroundSession = false
                    for sess in chatSessions {
                        if sess.backgroundOnly == true {
                            hasBackgroundSession = true
                        }
                        let state = effectiveSessionActiveState(deviceId: device.id, session: sess, overlay: activeOverlay)
                        let pending = state.pending
                        let status = state.status
                        let hasDraft = hasSessionDraft(deviceId: device.id, session: sess)
                        guard isSessionVisibleInForeground(
                            deviceId: device.id,
                            session: sess,
                            hasDraft: hasDraft,
                            pending: pending,
                            status: status
                        ) else {
                            continue
                        }
                        hasForegroundSession = true
                        let unread = isSessionUnread(deviceId: device.id, session: sess)
                        let uSeq = sess.unreadSequence ?? 0
                        if unread {
                            unreadSessions += 1
                            let agentRowId = "\(device.id):\(aid)"
                            if sess.type == "topic" {
                                nextUnreadTopics[agentRowId, default: []].insert(sess.id)
                            } else {
                                nextUnreadMainChats[agentRowId, default: []].insert(chat.id)
                            }
                            unreadMarks.append(ReadMark(sessionId: sess.id, sequence: max(uSeq, 1)))
                        }
                        pendingApprovals += pending
                        if status == "waiting_user" && pending == 0 {
                            pendingApprovals += 1
                        }
                        let completionHint = pushCompletionHint(forSession: sess, deviceId: device.id)
                        let hasCompletionHint = completionHint.map { !$0.indexSynced || state.blocked } ?? false
                        if hasCompletionHint {
                            isSyncingResult = true
                        } else if isExecutingRunStatus(status) {
                            isRunning = true
                        }

                        let pinnedAt = effectiveTopicPinnedAt(deviceId: device.id, session: sess)
                        let isPinned = pinnedAt > 0
                        let hasActiveWatch = isSessionProtectedByWatch(deviceId: device.id, sessionId: sess.id)
                        if hasActiveWatch {
                            activeWatchCount += 1
                        }
                        let isCanonicalMain = sess.type == "main" && chat.id == canonicalMainChatId
                        if isCanonicalMain && isExecutingRunStatus(status) {
                            isMainRunning = true
                        }
                        let cleared = isCanonicalMain ? false : isSessionCleared(deviceId: device.id, session: sess, isActiveRun: state.blocked || hasCompletionHint, overlay: activeOverlay)
                        if !isCanonicalMain && !cleared && !state.blocked && !hasCompletionHint && !hasDraft && !isPinned && !hasActiveWatch {
                            clearableMarks.append(ClearMark(sessionId: sess.id, sequence: max(uSeq, 1)))
                            if unread {
                                clearableReadMarks.append(ReadMark(sessionId: sess.id, sequence: max(uSeq, 1)))
                            }
                        }

                        let sessActivity = sess.latestSessionActivity
                        let sessTimeRaw = sessActivity.raw
                        let sessTime = sessActivity.timestamp
                        if sessTime > bestSessionTime {
                            bestSessionTime = sessTime
                            bestTimeRaw = sessTimeRaw
                            if let p = sess.preview, !p.isEmpty {
                                bestSessionPreview = p
                            }
                        } else if sessTime == bestSessionTime && bestSessionPreview.isEmpty,
                                  let p = sess.preview, !p.isEmpty {
                            bestSessionPreview = p
                            if bestTimeRaw == nil { bestTimeRaw = sessTimeRaw }
                        }

                        if sess.type == "topic" {
                            allIndexedTopicSessions.append(sess)
                            seenTopicSessionIds.insert(sess.id)
                            if isPinned {
                                pinnedTopicCount += 1
                            }
                            let tDraftKey = topicDraftKey(deviceId: device.id, topicId: sess.id)
                            let tDraftPreview = composerDraftPreview(forKey: tDraftKey)
                            let hasTopicDraft = tDraftPreview != nil
                            let tDraftUpdatedAt = hasTopicDraft ? (composerDraftUpdatedAt(forKey: tDraftKey) ?? 0) : 0
                            if let tDraftPreview {
                                draftCount += 1
                                bestDraftTime = max(bestDraftTime, tDraftUpdatedAt)
                                if tDraftUpdatedAt > bestTopicDraftUpdatedAt {
                                    bestTopicDraftUpdatedAt = tDraftUpdatedAt
                                    bestTopicDraftPreview = tDraftPreview
                                }
                            }
                            if !cleared {
                                let cueStatus = resolvedSubRowStatus(
                                    activeStatus: status,
                                    pending: pending,
                                    hasCompletionHint: hasCompletionHint,
                                    isUnread: unread
                                )
                                let cueCanClear = !state.blocked && !hasCompletionHint && !hasTopicDraft && !isPinned && !hasActiveWatch
                                let pendingReply = pendingReplyBySessionId[sess.id]
                                let pendingReplyTime = pendingReply?.createdAt ?? 0
                                let topicActivityTime = max(max(sessTime, tDraftUpdatedAt), pendingReplyTime)
                                let topicTimeRaw: String? = {
                                    if pendingReplyTime >= max(sessTime, tDraftUpdatedAt), let pendingReply {
                                        return pendingReply.createdAtISO
                                    }
                                    if tDraftUpdatedAt > sessTime {
                                        return LeverDate.isoString(from: Date(timeIntervalSince1970: tDraftUpdatedAt))
                                    }
                                    return sessTimeRaw
                                }()
                                let cuePreview: String = {
                                    if let pendingReply, pendingReplyTime >= sessTime, !pendingReply.promptSummary.isEmpty {
                                        return pendingReply.promptSummary
                                    }
                                    return sess.preview ?? ""
                                }()
                                let cue = ActiveTopicCue(
                                    id: sess.id,
                                    chatId: chat.id,
                                    isPrivate: chat.isPrivate,
                                    title: (sess.title?.isEmpty == false) ? sess.title! : L("独立话题", "Topic"),
                                    status: cueStatus,
                                    pendingCount: pending,
                                    isUnread: unread,
                                    unreadSequence: uSeq,
                                    canClear: cueCanClear,
                                    replyCount: max(sess.replyCount ?? 0, pendingReply != nil ? (sess.replyCount ?? 0) + 1 : 0),
                                    preview: cuePreview,
                                    updatedText: LeverDate.compact(topicTimeRaw),
                                    isPinned: isPinned,
                                    pinnedAt: pinnedAt,
                                    draftPreview: tDraftPreview,
                                    draftKey: hasTopicDraft ? tDraftKey : nil,
                                    hasActiveWatch: hasActiveWatch
                                )
                                topicCandidates.append((sess.sessionCreatedTimestamp, topicActivityTime, cue))
                            }
                        } else if !isCanonicalMain {
                            let hasForegroundActivity = uSeq > 0 || !(sess.messageAt?.isEmpty ?? true)
                            let showMainRow = isPinned
                                || hasDraft
                                || unread
                                || hasActiveWatch
                                || pending > 0
                                || status == "waiting_user"
                                || isActiveRunStatus(status)
                                || status == "queued"
                                || hasCompletionHint
                                || (!cleared && hasForegroundActivity)
                            if showMainRow {
                                // Surface non-canonical main sessions matching Desktop AgentSidebar visibility
                                // (pinned, drafted, unread, watched, active, or uncleared foreground activity).
                                let cueStatus = resolvedSubRowStatus(
                                    activeStatus: status,
                                    pending: pending,
                                    hasCompletionHint: hasCompletionHint,
                                    isUnread: unread
                                )
                                let mainTitle = (chat.title?.isEmpty == false)
                                    ? chat.title!
                                    : ((sess.title?.isEmpty == false) ? sess.title! : L("主对话", "Main Chat"))
                                let mainTimeRaw = sessTimeRaw ?? chat.updatedAt ?? chat.createdAt
                                let mainSortTs = max(sessTime, max(LeverDate.timestamp(chat.updatedAt), LeverDate.timestamp(chat.createdAt)))
                                mainSessionCandidates.append(ActiveMainSessionCue(
                                    id: sess.id,
                                    chatId: chat.id,
                                    isPrivate: chat.isPrivate,
                                    title: mainTitle,
                                    status: cueStatus,
                                    pendingCount: pending,
                                    isUnread: unread,
                                    unreadSequence: uSeq,
                                    canClear: !state.blocked && !hasCompletionHint && !hasDraft && !isPinned && !hasActiveWatch,
                                    preview: sess.preview ?? "",
                                    updatedText: LeverDate.compact(mainTimeRaw),
                                    sortTimestamp: mainSortTs,
                                    hasActiveWatch: hasActiveWatch,
                                    isPinned: isPinned,
                                    pinnedAt: pinnedAt
                                ))
                            }
                        }
                    }
                    let isNonUserChat = (chat.source?.isEmpty == false) && chat.source != "user"
                    let isQuietBackgroundChat = isNonUserChat && hasBackgroundSession && !hasForegroundSession && !hasChatDraft
                    if !isQuietBackgroundChat {
                        visibleChats.append(chat)
                    }
                }

                // Project in-flight local pending sends into the Agent row & sub-list so returning
                // from a chat/topic reflects local changes immediately without waiting for `/overview`.
                if !agentPending.isEmpty {
                    var claimedPendingTopicSessionIds = Set<String>()
                    for pending in agentPending {
                        isRunning = true
                        if pending.createdAt >= bestSessionTime {
                            bestSessionTime = pending.createdAt
                            bestTimeRaw = pending.createdAtISO
                            if !pending.promptSummary.isEmpty {
                                bestSessionPreview = pending.promptSummary
                            }
                        }
                        switch pending.mode {
                        case .main:
                            if pending.effectiveChatId == nil
                                || canonicalMainChatId == nil
                                || pending.effectiveChatId == canonicalMainChatId {
                                isMainRunning = true
                            }
                        case .topicReply:
                            break
                        case .newTopic:
                            if let confirmedId = pending.confirmedSessionId,
                               !confirmedId.isEmpty,
                               seenTopicSessionIds.contains(confirmedId) {
                                claimedPendingTopicSessionIds.insert(confirmedId)
                                continue
                            }
                            if pending.confirmedSessionId == nil,
                               let matched = allIndexedTopicSessions.first(where: {
                                   Self.matchesUnloadedPendingTopicSession(
                                       $0,
                                       pending: pending,
                                       claimedSessionIds: claimedPendingTopicSessionIds
                                   )
                               }) {
                                claimedPendingTopicSessionIds.insert(matched.id)
                                continue
                            }
                            let cueId = (pending.confirmedSessionId?.isEmpty == false) ? pending.confirmedSessionId! : pending.localId
                            let cueChatId = pending.effectiveChatId ?? canonicalMainChatId ?? ""
                            let isOptimistic = (pending.confirmedSessionId?.isEmpty ?? true) || cueChatId.isEmpty
                            let cue = ActiveTopicCue(
                                id: cueId,
                                chatId: cueChatId,
                                isPrivate: pending.isPrivate,
                                title: String(pending.promptSummary.prefix(48)),
                                status: "running",
                                pendingCount: 0,
                                isUnread: false,
                                unreadSequence: 0,
                                canClear: false,
                                replyCount: 1,
                                preview: pending.promptSummary,
                                updatedText: LeverDate.compact(pending.createdAtISO),
                                isPinned: false,
                                pinnedAt: 0,
                                draftPreview: nil,
                                draftKey: nil,
                                hasActiveWatch: false,
                                isMainSession: false,
                                isOptimistic: isOptimistic
                            )
                            topicCandidates.append((pending.createdAt, pending.createdAt, cue))
                        }
                    }
                }

                // Prefer the Agent's canonical user main Chat over auxiliary/legacy chats.
                let latestChat = canonicalMainChatId.flatMap { cid in visibleChats.first(where: { $0.id == cid }) }
                    ?? visibleChats.first { !(sessionsByChat[$0.id] ?? []).isEmpty }
                    ?? visibleChats.first
                let latestChatTimeRaw: String? = latestChat.flatMap { chat in
                    let uTs = LeverDate.timestamp(chat.updatedAt)
                    let cTs = LeverDate.timestamp(chat.createdAt)
                    if uTs >= cTs && uTs > 0 { return chat.updatedAt }
                    if cTs > 0 { return chat.createdAt }
                    return chat.updatedAt ?? chat.createdAt
                }
                let chatSortTime = LeverDate.timestamp(latestChatTimeRaw)
                let agentCreatedTime = LeverDate.timestamp(agent?.createdAt)
                var sortTime: TimeInterval
                var displayTimeRaw: String?
                if bestSessionTime >= chatSortTime && bestSessionTime > 0 {
                    sortTime = bestSessionTime
                    displayTimeRaw = bestTimeRaw
                } else if chatSortTime > 0 {
                    sortTime = chatSortTime
                    displayTimeRaw = latestChatTimeRaw
                } else {
                    sortTime = agentCreatedTime
                    displayTimeRaw = nil
                }
                if bestDraftTime > sortTime {
                    sortTime = bestDraftTime
                    displayTimeRaw = LeverDate.isoString(from: Date(timeIntervalSince1970: bestDraftTime))
                }

                // Always anchor the Agent row to its canonical single main Chat.
                let preferredChat: ArchiveRecord? = latestChat

                let activeChatDraftKey: String?
                let activeChatDraftPreview: String?
                if let preferredChat {
                    let key = chatDraftKey(deviceId: device.id, chatId: preferredChat.id)
                    let prev = composerDraftPreview(forKey: key)
                    activeChatDraftPreview = prev
                    activeChatDraftKey = prev != nil ? key : nil
                } else {
                    activeChatDraftPreview = newDraftPreview
                    activeChatDraftKey = newDraftPreview != nil ? newDraftKey : nil
                }

                let name = (agent?.title?.isEmpty == false) ? agent!.title! : (preferredChat?.title ?? latestChat?.title ?? L("本地对话", "Local Chat"))
                let preview: String
                if !bestSessionPreview.isEmpty {
                    preview = bestSessionPreview
                } else if let title = preferredChat?.title ?? latestChat?.title, !title.isEmpty {
                    preview = title
                } else {
                    preview = [agent?.model ?? agent?.provider, L("点击开始新对话", "Tap to start a new chat")]
                        .compactMap { $0 }
                        .filter { !$0.isEmpty }
                        .joined(separator: " · ")
                }

                let topicSort = topicSortPreference
                let sortedTopics = topicCandidates.sorted { lhs, rhs in
                    AgentFeedSorting.isTopicOrderedBefore(
                        lhsPinned: lhs.cue.isPinned,
                        lhsPinnedAt: lhs.cue.pinnedAt,
                        lhsCreated: lhs.createdTime,
                        lhsActivity: lhs.activityTime,
                        lhsId: lhs.cue.id,
                        rhsPinned: rhs.cue.isPinned,
                        rhsPinnedAt: rhs.cue.pinnedAt,
                        rhsCreated: rhs.createdTime,
                        rhsActivity: rhs.activityTime,
                        rhsId: rhs.cue.id,
                        preference: topicSort
                    )
                }.map(\.cue)

                let sortedMainSessions = mainSessionCandidates.sorted { lhs, rhs in
                    if lhs.isPinned != rhs.isPinned { return lhs.isPinned }
                    if lhs.isPinned && rhs.isPinned && lhs.pinnedAt != rhs.pinnedAt {
                        return lhs.pinnedAt > rhs.pinnedAt
                    }
                    func rank(_ c: ActiveMainSessionCue) -> Int {
                        if c.status == "approval" { return 5 }
                        if c.status == "unknown" { return 4 }
                        if c.isUnread { return 3 }
                        if c.status == "running" || c.status == "syncing" || c.status == "queued" { return 2 }
                        if c.hasActiveWatch { return 1 }
                        return 0
                    }
                    let lr = rank(lhs)
                    let rr = rank(rhs)
                    if lr != rr { return lr > rr }
                    if lhs.sortTimestamp != rhs.sortTimestamp { return lhs.sortTimestamp > rhs.sortTimestamp }
                    return lhs.id < rhs.id
                }

                let strippedPreview = stripMarkdownPreview(preview)
                let cleanPreview = strippedPreview.isEmpty ? preview : strippedPreview

                rows.append(AgentFeedRow(
                    id: "\(device.id):\(aid)",
                    device: device,
                    agentId: aid,
                    name: name,
                    avatar: agent?.avatar,
                    avatarSpec: agent?.avatarSpec,
                    model: agent?.model,
                    provider: agent?.provider,
                    models: agent?.models ?? [],
                    latestChat: preferredChat,
                    chatCount: visibleChats.count,
                    unreadSessionCount: unreadSessions,
                    pendingApprovalCount: pendingApprovals,
                    isRunning: isRunning,
                    isMainRunning: isMainRunning,
                    isSyncingResult: isSyncingResult,
                    sortTimestamp: sortTime,
                    createdTimestamp: agentCreatedTime,
                    timeText: LeverDate.compact(displayTimeRaw),
                    preview: preview,
                    cleanPreview: cleanPreview,
                    isPrivate: preferredChat?.isPrivate ?? false,
                    activeMainSessions: sortedMainSessions,
                    activeTopics: sortedTopics,
                    activeWatchCount: activeWatchCount,
                    unreadSessionMarks: unreadMarks,
                    clearableMarks: clearableMarks,
                    clearableReadMarks: clearableReadMarks,
                    clearableCount: clearableMarks.count,
                    pinnedTopicCount: pinnedTopicCount,
                    chatDraftPreview: activeChatDraftPreview,
                    chatDraftKey: activeChatDraftKey,
                    topicDraftPreview: bestTopicDraftPreview,
                    draftCount: draftCount
                ))
            }
        }

        let sorted = AgentFeedSorting.sortFeedRows(
            rows,
            preference: agentSortPreference,
            prioritizePendingApprovals: prioritizePendingApprovals,
            pinnedIds: Set(pinnedAgentKeys),
            manualOrder: manualAgentOrder
        )

        let allUnreadKeys = Set(unreadTopicIdsByAgent.keys)
            .union(nextUnreadTopics.keys)
            .union(unreadMainChatIdsByAgent.keys)
            .union(nextUnreadMainChats.keys)
        for key in allUnreadKeys {
            if unreadTopicIdsByAgent[key] != nextUnreadTopics[key]
                || unreadMainChatIdsByAgent[key] != nextUnreadMainChats[key] {
                agentUnreadSignalsByKey[key]?.bump()
            }
        }
        unreadTopicIdsByAgent = nextUnreadTopics
        unreadMainChatIdsByAgent = nextUnreadMainChats

        let allCanonicalKeys = Set(canonicalMainChatByAgentKey.keys).union(nextCanonicalMainChatByAgent.keys)
        for key in allCanonicalKeys {
            let prev = canonicalMainChatByAgentKey[key]
            let next = nextCanonicalMainChatByAgent[key]
            if prev?.chatId != next?.chatId || prev?.isPrivate != next?.isPrivate {
                agentCanonicalChatSignalsByKey[key]?.bump()
            }
        }
        canonicalMainChatByAgentKey = nextCanonicalMainChatByAgent
        canonicalMainChatPopulated = true

        let nextMasterRowId = MasterAgentIdentity.findMasterRow(in: sorted)?.id
        if masterAgentRowId != nextMasterRowId {
            masterAgentRowId = nextMasterRowId
        }

        if cachedFeedRows != sorted {
            cachedFeedRows = sorted
        }
        let hiddenSet = Set(hiddenAgentKeys)
        let unreadSum = sorted.reduce(0) { acc, row in
            hiddenSet.contains(row.id) ? acc : (acc + row.unreadSessionCount)
        }
        let pendingSum = sorted.reduce(0) { $0 + $1.pendingApprovalCount }
        let runningSum = sorted.filter(\.isRunning).count
        if cachedTotalUnread != unreadSum { cachedTotalUnread = unreadSum }
        if cachedTotalPending != pendingSum { cachedTotalPending = pendingSum }
        if cachedTotalRunning != runningSum { cachedTotalRunning = runningSum }
        syncAppIconBadge()
    }

    private func scheduleRecentConversationsWarmup() {
        guard recentConversationsCache == nil else { return }
        recentWarmupTask?.cancel()
        let revision = workspaceRevision
        recentWarmupTask = Task { @MainActor [weak self] in
            await Task.yield()
            guard !Task.isCancelled,
                  let self,
                  revision == self.workspaceRevision,
                  self.recentConversationsCache == nil else { return }
            self.recentConversationsCache = self.computeRecentConversations()
        }
    }

    func recentConversations(
        deviceId: String? = nil,
        kind: RecentConversationItem.Kind? = nil,
        limit: Int? = nil
    ) -> [RecentConversationItem] {
        let _ = dataVersion
        let _ = draftVersion
        let all: [RecentConversationItem]
        if let cached = recentConversationsCache {
            all = cached
        } else {
            all = computeRecentConversations()
            recentConversationsCache = all
        }
        if deviceId == nil && kind == nil {
            if let limit, all.count > limit {
                return Array(all.prefix(limit))
            }
            return all
        }
        var filtered: [RecentConversationItem] = []
        if let limit {
            filtered.reserveCapacity(min(limit, all.count))
        }
        for item in all {
            if let deviceId, item.deviceId != deviceId { continue }
            if let kind, item.kind != kind { continue }
            filtered.append(item)
            if let limit, filtered.count >= limit { break }
        }
        return filtered
    }

    func recentConversationCount(
        deviceId: String? = nil,
        kind: RecentConversationItem.Kind? = nil
    ) -> Int {
        let all = recentConversations(deviceId: nil)
        if deviceId == nil && kind == nil {
            return all.count
        }
        var count = 0
        for item in all {
            if let deviceId, item.deviceId != deviceId { continue }
            if let kind, item.kind != kind { continue }
            count += 1
        }
        return count
    }

    private static func buildRecentSecondarySummary(
        kind: RecentConversationItem.Kind,
        agentName: String,
        title: String,
        chatTitle: String,
        preview: String,
        hasDraft: Bool,
        draftPreview: String?,
        topicCount: Int
    ) -> String {
        if hasDraft, let draft = draftPreview, !draft.isEmpty {
            return "\(agentName) · \(draft)"
        }
        if !preview.isEmpty {
            let cleaned = stripMarkdownPreview(preview)
            if !cleaned.isEmpty && cleaned != title {
                return "\(agentName) · \(cleaned)"
            }
        }
        switch kind {
        case .topic:
            if !chatTitle.isEmpty && chatTitle != title {
                return "\(agentName) · \(chatTitle)"
            }
            return agentName
        case .chat:
            if topicCount > 0 {
                return L("\(agentName) · \(topicCount) 个话题", topicCount == 1 ? "\(agentName) · 1 topic" : "\(agentName) · \(topicCount) topics")
            }
            return agentName
        }
    }

    private func computeRecentConversations() -> [RecentConversationItem] {
        var items: [RecentConversationItem] = []

        for device in hostDevices where !device.revoked {
            let records = mergedIndex(for: device.id)
            let activeOverlay = activeSessionOverlay(for: device.id)
            var agentsMap: [String: ArchiveRecord] = [:]
            var chats: [ArchiveRecord] = []
            var sessionsByChat: [String: [ArchiveRecord]] = [:]

            for r in records {
                switch r.kind {
                case "agent":
                    agentsMap[r.id] = r
                case "chat":
                    chats.append(r)
                case "session":
                    if let cid = r.chatId {
                        sessionsByChat[cid, default: []].append(r)
                    }
                default:
                    break
                }
            }

            var canonicalMainChatIdByAgent: [String: String] = [:]
            let chatsByAgent = Dictionary(grouping: chats) { chat in
                (chat.agentId?.isEmpty == false) ? chat.agentId! : "__chat:\(chat.id)"
            }
            for (aid, agentChats) in chatsByAgent {
                if let canonical = defaultSendChat(
                    deviceId: device.id,
                    agentId: aid,
                    chats: agentChats,
                    sessionsByChat: sessionsByChat
                ) {
                    canonicalMainChatIdByAgent[aid] = canonical.chatId
                }
            }

            for chat in chats {
                let sessions = sessionsByChat[chat.id] ?? []
                let mainSess = sessions.first { $0.type == "main" }
                let topicSessions = sessions.filter { $0.type == "topic" }
                let cDraftKey = chatDraftKey(deviceId: device.id, chatId: chat.id)
                let cDraftPreview = composerDraftPreview(forKey: cDraftKey)
                let hasChatDraft = cDraftPreview != nil

                if mainSess == nil && topicSessions.isEmpty && !hasChatDraft {
                    continue
                }

                let aid = (chat.agentId?.isEmpty == false) ? chat.agentId! : "__chat:\(chat.id)"
                let agent = agentsMap[aid]
                let isCanonicalChat = canonicalMainChatIdByAgent[aid] == chat.id
                let rawChatTitle = (chat.title?.isEmpty == false) ? chat.title! : L("未命名对话", "Untitled Chat")
                let agentName = (agent?.title?.isEmpty == false) ? agent!.title! : rawChatTitle
                let chatTitle = isCanonicalChat ? agentName : rawChatTitle

                var chatActiveTopicCount = 0
                var chatUnreadCount = 0
                var chatPendingCount = 0
                var chatRunning = false
                var mainPreview = ""
                var bestTime = max(LeverDate.timestamp(chat.updatedAt), LeverDate.timestamp(chat.createdAt))
                var bestTimeRaw = (chat.updatedAt?.isEmpty == false) ? chat.updatedAt : chat.createdAt
                if hasChatDraft, let cDraftUpdatedAt = composerDraftUpdatedAt(forKey: cDraftKey), cDraftUpdatedAt > bestTime {
                    bestTime = cDraftUpdatedAt
                    bestTimeRaw = LeverDate.isoString(from: Date(timeIntervalSince1970: cDraftUpdatedAt))
                }
                var mainIsActive = false

                var hasForegroundSession = false
                let hasBackgroundSession = sessions.contains { $0.backgroundOnly == true }

                if let mainSess {
                    let mainState = effectiveSessionActiveState(deviceId: device.id, session: mainSess, overlay: activeOverlay)
                    let mainPending = mainState.pending + (mainState.status == "waiting_user" && mainState.pending == 0 ? 1 : 0)
                    if isSessionVisibleInForeground(
                        deviceId: device.id,
                        session: mainSess,
                        hasDraft: hasChatDraft,
                        pending: mainPending,
                        status: mainState.status
                    ) {
                        hasForegroundSession = true
                        let mainUnread = isSessionUnread(deviceId: device.id, session: mainSess)
                        let mainBlocked = mainState.blocked
                        let mainCleared = isSessionCleared(deviceId: device.id, session: mainSess, isActiveRun: mainBlocked, overlay: activeOverlay)
                        mainIsActive = !mainCleared
                        if mainUnread { chatUnreadCount += 1 }
                        chatPendingCount += mainPending
                        if mainBlocked { chatRunning = true }
                        if let p = mainSess.preview, !p.isEmpty { mainPreview = p }
                        let mainActivity = mainSess.latestSessionActivity
                        if mainActivity.timestamp > bestTime {
                            bestTime = mainActivity.timestamp
                            bestTimeRaw = mainActivity.raw
                        }
                    }
                }

                var visibleTopicCount = 0
                for sess in topicSessions {
                    let state = effectiveSessionActiveState(deviceId: device.id, session: sess, overlay: activeOverlay)
                    let pending = state.pending + (state.status == "waiting_user" && state.pending == 0 ? 1 : 0)
                    let tDraftKey = topicDraftKey(deviceId: device.id, topicId: sess.id)
                    let tDraftPreview = composerDraftPreview(forKey: tDraftKey)
                    let hasTopicDraft = tDraftPreview != nil
                    guard isSessionVisibleInForeground(
                        deviceId: device.id,
                        session: sess,
                        hasDraft: hasTopicDraft,
                        pending: pending,
                        status: state.status
                    ) else {
                        continue
                    }
                    hasForegroundSession = true
                    visibleTopicCount += 1
                    let unread = isSessionUnread(deviceId: device.id, session: sess)
                    let blocked = state.blocked
                    let pinnedAt = effectiveTopicPinnedAt(deviceId: device.id, session: sess)
                    let isPinned = pinnedAt > 0
                    let cleared = isSessionCleared(deviceId: device.id, session: sess, isActiveRun: blocked, overlay: activeOverlay)

                    if unread { chatUnreadCount += 1 }
                    chatPendingCount += pending
                    if blocked { chatRunning = true }
                    if !cleared { chatActiveTopicCount += 1 }

                    let tActivity = sess.latestSessionActivity
                    let tDraftUpdatedAt = hasTopicDraft ? (composerDraftUpdatedAt(forKey: tDraftKey) ?? 0) : 0
                    let tSort = max(tActivity.timestamp, tDraftUpdatedAt)
                    let tRaw = tDraftUpdatedAt > tActivity.timestamp
                        ? LeverDate.isoString(from: Date(timeIntervalSince1970: tDraftUpdatedAt))
                        : tActivity.raw
                    if tSort > bestTime {
                        bestTime = tSort
                        bestTimeRaw = tRaw
                    }

                    let topicStatus = resolvedSubRowStatus(
                        activeStatus: state.status,
                        pending: pending,
                        hasCompletionHint: false,
                        isUnread: unread
                    )

                    let topicTitle = (sess.title?.isEmpty == false) ? sess.title! : L("独立话题", "Topic")
                    let topicPreview = sess.preview ?? ""
                    items.append(RecentConversationItem(
                        id: "\(device.id):topic:\(sess.id)",
                        kind: .topic,
                        deviceId: device.id,
                        deviceName: device.name,
                        agentId: aid,
                        agentName: agentName,
                        avatar: agent?.avatar,
                        avatarSpec: agent?.avatarSpec,
                        chatId: chat.id,
                        chatTitle: chatTitle,
                        topicId: sess.id,
                        isPrivate: chat.isPrivate,
                        title: topicTitle,
                        preview: topicPreview,
                        secondarySummary: Self.buildRecentSecondarySummary(
                            kind: .topic,
                            agentName: agentName,
                            title: topicTitle,
                            chatTitle: chatTitle,
                            preview: topicPreview,
                            hasDraft: hasTopicDraft,
                            draftPreview: tDraftPreview,
                            topicCount: 0
                        ),
                        status: topicStatus,
                        isUnread: unread,
                        isCleared: cleared,
                        isPinned: isPinned,
                        pinnedAt: pinnedAt,
                        hasDraft: hasTopicDraft,
                        draftPreview: tDraftPreview,
                        topicCount: 0,
                        sortTimestamp: tSort,
                        timeText: LeverDate.compact(tRaw)
                    ))
                }

                let isNonUserChat = (chat.source?.isEmpty == false) && chat.source != "user"
                if isNonUserChat && hasBackgroundSession && !hasForegroundSession && !hasChatDraft {
                    continue
                }
                if !hasForegroundSession && !hasChatDraft {
                    continue
                }

                let chatIsCleared = !mainIsActive && !hasChatDraft && chatActiveTopicCount == 0 && !chatRunning && chatPendingCount == 0
                let chatStatus: String
                if chatPendingCount > 0 {
                    chatStatus = "approval"
                } else if chatRunning {
                    chatStatus = "running"
                } else if chatUnreadCount > 0 {
                    chatStatus = "unread"
                } else {
                    chatStatus = "idle"
                }

                items.append(RecentConversationItem(
                    id: "\(device.id):chat:\(chat.id)",
                    kind: .chat,
                    deviceId: device.id,
                    deviceName: device.name,
                    agentId: aid,
                    agentName: agentName,
                    avatar: agent?.avatar,
                    avatarSpec: agent?.avatarSpec,
                    chatId: chat.id,
                    chatTitle: chatTitle,
                    topicId: nil,
                    isPrivate: chat.isPrivate,
                    title: chatTitle,
                    preview: mainPreview,
                    secondarySummary: Self.buildRecentSecondarySummary(
                        kind: .chat,
                        agentName: agentName,
                        title: chatTitle,
                        chatTitle: chatTitle,
                        preview: mainPreview,
                        hasDraft: hasChatDraft,
                        draftPreview: cDraftPreview,
                        topicCount: visibleTopicCount
                    ),
                    status: chatStatus,
                    isUnread: chatUnreadCount > 0,
                    isCleared: chatIsCleared,
                    hasDraft: hasChatDraft,
                    draftPreview: cDraftPreview,
                    topicCount: visibleTopicCount,
                    sortTimestamp: bestTime,
                    timeText: LeverDate.compact(bestTimeRaw)
                ))
            }
        }

        items.sort { lhs, rhs in
            if lhs.isPinned != rhs.isPinned { return lhs.isPinned }
            if lhs.isPinned && rhs.isPinned {
                if lhs.pinnedAt != rhs.pinnedAt { return lhs.pinnedAt > rhs.pinnedAt }
                return lhs.id < rhs.id
            }
            if lhs.sortTimestamp != rhs.sortTimestamp { return lhs.sortTimestamp > rhs.sortTimestamp }
            if lhs.kind != rhs.kind { return lhs.kind == .topic }
            return lhs.id < rhs.id
        }
        return items
    }

    func globalSearch(query: String) async -> [GlobalSearchHit] {
        guard !query.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return [] }
        let matches = await db.search(query)
        guard !Task.isCancelled else { return [] }
        var ranked: [(timestamp: TimeInterval, kindRank: Int, hit: GlobalSearchHit)] = []
        var seen = Set<String>()
        var indexes: [String: [String: ArchiveRecord]] = [:]
        var chatLatestActivity: [String: (raw: String?, timestamp: TimeInterval)] = [:]
        let feedRowByKey = Dictionary(
            cachedFeedRows.map { ("\($0.device.id):\($0.agentId)", $0) },
            uniquingKeysWith: { first, _ in first }
        )
        let terms = query.split(whereSeparator: \.isWhitespace).map(String.init)
        func firstNonEmpty(_ values: String?...) -> String? {
            for value in values {
                if let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines), !trimmed.isEmpty {
                    return trimmed
                }
            }
            return nil
        }
        func kindPriority(_ kind: GlobalSearchHit.Kind) -> Int {
            switch kind {
            case .message: return 0
            case .topic: return 1
            case .chat: return 2
            case .agent: return 3
            }
        }
        for match in matches {
            let record = match.record
            guard let colon = match.scope.firstIndex(of: ":") else { continue }
            let owner = String(match.scope[match.scope.index(after: colon)...].prefix { $0 != "|" })
            guard hostDevices.contains(where: { $0.id == owner && !$0.revoked }) else { continue }
            if indexes[owner] == nil {
                let ownerRecords = mergedIndex(for: owner)
                indexes[owner] = Dictionary(ownerRecords.map { ("\($0.kind):\($0.id)", $0) }, uniquingKeysWith: { _, new in new })
                for rec in ownerRecords {
                    if rec.kind == "chat" {
                        let key = "\(owner):\(rec.id)"
                        let uTs = LeverDate.timestamp(rec.updatedAt)
                        let cTs = LeverDate.timestamp(rec.createdAt)
                        let best = uTs >= cTs ? (rec.updatedAt, uTs) : (rec.createdAt, cTs)
                        if best.1 > (chatLatestActivity[key]?.timestamp ?? 0) {
                            chatLatestActivity[key] = best
                        }
                    } else if rec.kind == "session", let cid = rec.chatId {
                        let key = "\(owner):\(cid)"
                        let act = rec.latestSessionActivity
                        if act.timestamp > (chatLatestActivity[key]?.timestamp ?? 0) {
                            chatLatestActivity[key] = act
                        }
                    }
                }
            }
            let chatID = record.kind == "chat" ? record.id : record.chatId
            let chat = chatID.flatMap { indexes[owner]?["chat:\($0)"] }
            guard record.kind == "agent" || chat != nil else { continue }
            let session = record.sessionId.flatMap { indexes[owner]?["session:\($0)"] }
            let rawAgentID = record.kind == "agent" ? record.id : (record.agentId ?? chat?.agentId ?? session?.agentId)
            let agentID: String?
            if let rawAgentID, !rawAgentID.isEmpty {
                agentID = rawAgentID
            } else if let chatID {
                agentID = "__chat:\(chatID)"
            } else {
                agentID = nil
            }
            guard let agentID, let row = feedRowByKey["\(owner):\(agentID)"] else { continue }
            let kind: GlobalSearchHit.Kind
            let id: String
            switch record.kind {
            case "agent":
                kind = .agent
                id = "\(owner):agent:\(record.id)"
            case "chat":
                kind = .chat
                id = "\(owner):chat:\(record.id)"
            case "session" where record.type == "topic":
                kind = .topic
                id = "\(owner):topic:\(record.id)"
            case "session" where record.type == "main":
                guard let chatID else { continue }
                kind = .chat
                id = "\(owner):chat:\(chatID)"
            case "run":
                kind = .message
                id = "\(owner):run:\(record.id)"
            default: continue
            }
            guard seen.insert(id).inserted else { continue }
            let candidates = ([record.text, record.preview] + (record.items ?? []).filter { $0.kind == "text" || $0.kind == "user" }.map(\.text)).compactMap { $0 }
            let excerpt = candidates.lazy.compactMap { value -> String? in
                guard let match = terms.compactMap({ value.range(of: $0, options: [.caseInsensitive, .diacriticInsensitive]) }).min(by: { $0.lowerBound < $1.lowerBound }) else { return nil }
                let start = value.index(match.lowerBound, offsetBy: -18, limitedBy: value.startIndex) ?? value.startIndex
                return (start == value.startIndex ? "" : "…") + value[start...].prefix(160)
            }.first
            let topic = kind == .topic ? record.id : (session?.type == "topic" ? session?.id : nil)
            let title: String
            switch kind {
            case .agent:
                title = firstNonEmpty(record.title, row.name) ?? "Agent"
            case .chat:
                title = firstNonEmpty(chat?.title, record.title, row.name) ?? L("未命名对话", "Untitled Chat")
            case .topic:
                title = firstNonEmpty(record.title, session?.title, chat?.title, row.name) ?? L("独立话题", "Topic")
            case .message:
                title = firstNonEmpty(session?.title, chat?.title, row.name) ?? L("对话消息", "Message")
            }
            let rawSubtitle = excerpt ?? String((record.preview ?? record.text ?? row.preview).prefix(160))
            let subtitle = rawSubtitle
                .replacingOccurrences(of: "\\s+", with: " ", options: .regularExpression)
                .trimmingCharacters(in: .whitespacesAndNewlines)
            let hitTimestamp: TimeInterval
            let hitTimeText: String
            switch kind {
            case .agent:
                hitTimestamp = row.sortTimestamp
                hitTimeText = row.timeText
            case .chat:
                if let cid = chatID, let act = chatLatestActivity["\(owner):\(cid)"], act.timestamp > 0 {
                    hitTimestamp = act.timestamp
                    hitTimeText = LeverDate.compact(act.raw)
                } else {
                    let raw = record.kind == "session" ? record.latestSessionActivity.raw : (record.messageAt ?? record.updatedAt ?? record.createdAt)
                    hitTimestamp = LeverDate.timestamp(raw)
                    hitTimeText = LeverDate.compact(raw)
                }
            case .topic:
                let act = record.latestSessionActivity
                hitTimestamp = act.timestamp
                hitTimeText = LeverDate.compact(act.raw)
            case .message:
                let raw = firstNonEmpty(record.createdAt, record.updatedAt, record.messageAt)
                hitTimestamp = LeverDate.timestamp(raw)
                hitTimeText = LeverDate.compact(raw)
            }
            ranked.append((
                timestamp: hitTimestamp,
                kindRank: kindPriority(kind),
                hit: GlobalSearchHit(
                    id: id,
                    kind: kind,
                    deviceId: owner,
                    deviceName: row.device.name,
                    agentId: agentID,
                    agentName: row.name,
                    avatar: row.avatar,
                    avatarSpec: row.avatarSpec,
                    chatId: chatID ?? row.latestChat?.id,
                    topicId: topic,
                    isPrivate: chat?.isPrivate ?? row.isPrivate,
                    title: title,
                    subtitle: subtitle,
                    timeText: hitTimeText
                )
            ))
        }
        ranked.sort { lhs, rhs in
            if lhs.timestamp != rhs.timestamp { return lhs.timestamp > rhs.timestamp }
            if lhs.kindRank != rhs.kindRank { return lhs.kindRank < rhs.kindRank }
            return lhs.hit.id < rhs.hit.id
        }
        return ranked.prefix(100).map(\.hit)
    }

    /// Queries online paired Host nodes via `/peer/v1/search/messages` so global
    /// search also reaches older turns and unopened topics not yet cached locally.
    func searchRemoteMessages(query: String, deviceId: String? = nil) async -> [GlobalSearchHit] {
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let sPath = spacePath else { return [] }
        let targets = hostDevices.filter { dev in
            !dev.revoked && dev.online && (deviceId == nil || dev.id == deviceId)
        }
        guard !targets.isEmpty else { return [] }
        let encoded = trimmed.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? trimmed
        let bridgeRef = bridge

        let rawByDevice: [(DeviceInfo, [RemoteMessageMatch])] = await withTaskGroup(
            of: (DeviceInfo, [RemoteMessageMatch]).self
        ) { group in
            for dev in targets {
                group.addTask {
                    let items: [RemoteMessageMatch] = (try? await bridgeRef.request(
                        "GET",
                        path: "\(sPath)/nodes/\(dev.id)/search/messages?query=\(encoded)&limit=40"
                    )) ?? []
                    return (dev, items)
                }
            }
            var collected: [(DeviceInfo, [RemoteMessageMatch])] = []
            for await pair in group {
                collected.append(pair)
            }
            return collected
        }
        guard !Task.isCancelled else { return [] }

        let feedRowByKey = Dictionary(
            cachedFeedRows.map { ("\($0.device.id):\($0.agentId)", $0) },
            uniquingKeysWith: { first, _ in first }
        )
        var ranked: [(timestamp: TimeInterval, hit: GlobalSearchHit)] = []
        for (dev, items) in rawByDevice {
            guard !items.isEmpty else { continue }
            let ownerRecords = mergedIndex(for: dev.id)
            let byKindId = Dictionary(ownerRecords.map { ("\($0.kind):\($0.id)", $0) }, uniquingKeysWith: { _, new in new })
            for m in items {
                guard !m.runId.isEmpty, !m.chatId.isEmpty else { continue }
                let chat = byKindId["chat:\(m.chatId)"]
                let session = m.topicId.flatMap { $0.isEmpty ? nil : byKindId["session:\($0)"] }
                let rawAgentID = (m.agentId?.isEmpty == false ? m.agentId : nil) ?? chat?.agentId ?? session?.agentId
                guard let agentID = rawAgentID, !agentID.isEmpty else { continue }
                let row = feedRowByKey["\(dev.id):\(agentID)"]
                let agentRec = byKindId["agent:\(agentID)"]
                let agentName = row?.name ?? agentRec?.title ?? agentID
                let title = [session?.title, chat?.title, agentName]
                    .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }
                    .first { !$0.isEmpty } ?? L("对话消息", "Message")
                let cleanSub = m.text
                    .replacingOccurrences(of: "\\s+", with: " ", options: .regularExpression)
                    .trimmingCharacters(in: .whitespacesAndNewlines)
                let ts = LeverDate.timestamp(m.createdAt)
                ranked.append((
                    timestamp: ts,
                    hit: GlobalSearchHit(
                        id: "\(dev.id):run:\(m.runId)",
                        kind: .message,
                        deviceId: dev.id,
                        deviceName: dev.name.isEmpty ? (m.nodeName ?? dev.id) : dev.name,
                        agentId: agentID,
                        agentName: agentName,
                        avatar: row?.avatar ?? agentRec?.avatar,
                        avatarSpec: row?.avatarSpec ?? agentRec?.avatarSpec,
                        chatId: m.chatId,
                        topicId: m.topicId?.isEmpty == false ? m.topicId : nil,
                        isPrivate: chat?.isPrivate ?? row?.isPrivate ?? false,
                        title: title,
                        subtitle: String(cleanSub.prefix(160)),
                        timeText: LeverDate.compact(m.createdAt)
                    )
                ))
            }
        }
        ranked.sort { $0.timestamp > $1.timestamp }
        return ranked.map(\.hit)
    }

    func mergeGlobalSearchHits(local: [GlobalSearchHit], remote: [GlobalSearchHit]) -> [GlobalSearchHit] {
        guard !remote.isEmpty else { return local }
        guard !local.isEmpty else { return Array(remote.prefix(100)) }
        var seen = Set(local.map(\.id))
        var merged = local
        for hit in remote where seen.insert(hit.id).inserted {
            merged.append(hit)
        }
        return Array(merged.prefix(100))
    }

    /// Memoized O(1) drawer projection for right-edge swipe drawer (zero stutter while dragging!).
    func agentDrawerData(deviceId: String, agentId: String) -> AgentDrawerData {
        let _ = deviceDataSignal(for: deviceId).version
        let _ = draftVersion
        let _ = pendingSendVersion
        let cacheKey = "\(deviceId):\(agentId)"
        if let hit = drawerDataCache[cacheKey] {
            return hit
        }

        let records = mergedIndex(for: deviceId)
        let activeOverlay = activeSessionOverlay(for: deviceId)
        let chats = chatsForAgent(deviceId: deviceId, agentId: agentId)
        var sessionsByChat: [String: [ArchiveRecord]] = [:]
        for r in records where r.kind == "session" {
            if let cid = r.chatId {
                sessionsByChat[cid, default: []].append(r)
            }
        }
        let canonicalMainChatId: String? = defaultSendChat(
            deviceId: deviceId,
            agentId: agentId,
            chats: chats,
            sessionsByChat: sessionsByChat
        )?.chatId

        let newDraftKey = newChatDraftKey(deviceId: deviceId, agentId: agentId)
        let newDraftPreview = composerDraftPreview(forKey: newDraftKey)
        let agentPending = activePendingSends(forDevice: deviceId, agentId: agentId)
        var pendingReplyBySessionId: [String: PendingSend] = [:]
        for pending in agentPending {
            if case .topicReply(let tid) = pending.mode, !tid.isEmpty {
                if let existing = pendingReplyBySessionId[tid] {
                    if pending.createdAt >= existing.createdAt {
                        pendingReplyBySessionId[tid] = pending
                    }
                } else {
                    pendingReplyBySessionId[tid] = pending
                }
            }
        }
        var allIndexedTopicSessions: [ArchiveRecord] = []
        var seenTopicSessionIds = Set<String>()

        var activeTopics: [AgentDrawerTopicItem] = []
        var clearedTopics: [AgentDrawerTopicItem] = []
        var activeChats: [AgentDrawerChatItem] = []
        var historyChats: [AgentDrawerChatItem] = []
        var quietTopics: [AgentDrawerTopicItem] = []
        var quietChats: [AgentDrawerChatItem] = []
        var allClearableMarks: [ClearMark] = []
        var allClearableReadMarks: [ReadMark] = []
        var agentHasActiveSessions = false
        var agentHasPinnedTopics = false
        var agentHasActiveWatches = false

        for chat in chats {
            let chatTitle = (chat.title?.isEmpty == false) ? chat.title! : L("未命名对话", "Untitled Chat")
            let specialBadge = chat.specialChatSourceBadge
            let chatSourceBadge = specialBadge?.label
            let chatSourceIcon = specialBadge?.systemImage
            let sessions = sessionsByChat[chat.id] ?? []
            let mainSess = sessions.first { $0.type == "main" }
            let topicSessions = sessions.filter { $0.type == "topic" }
            let cDraftKey = chatDraftKey(deviceId: deviceId, chatId: chat.id)
            let cDraftPreview = composerDraftPreview(forKey: cDraftKey)
            let hasChatDraft = cDraftPreview != nil

            // Match Desktop AgentSidebar: skip completely empty 0-session "New chat" stubs unless drafted
            if mainSess == nil && topicSessions.isEmpty && !hasChatDraft {
                continue
            }

            var chatActiveTopicCount = 0
            var chatHasAnyRunning = false
            var chatHasAnyPending = false
            var chatHasPinnedTopics = false
            var chatHasAnyDraft = hasChatDraft
            var chatHasAnyActiveWatch = false
            var chatHasForegroundSession = false
            var chatHasBackgroundSession = false
            var bestPreview = ""
            var bestTime = max(LeverDate.timestamp(chat.updatedAt), LeverDate.timestamp(chat.createdAt))
            var bestTimeRaw = chat.updatedAt ?? chat.createdAt
            if hasChatDraft, let cDraftUpdatedAt = composerDraftUpdatedAt(forKey: cDraftKey), cDraftUpdatedAt > bestTime {
                bestTime = cDraftUpdatedAt
                bestTimeRaw = LeverDate.isoString(from: Date(timeIntervalSince1970: cDraftUpdatedAt))
            }

            var activeTopicClearMarks: [ClearMark] = []
            var activeTopicReadMarks: [ReadMark] = []

            var mainUnread = false
            var mainPending = 0
            var mainBlocked = false
            var mainCleared = false
            var mainVisibleInForeground = false
            var mainHasActiveWatch = false

            if let mainSess {
                if mainSess.backgroundOnly == true {
                    chatHasBackgroundSession = true
                }
                mainHasActiveWatch = isSessionProtectedByWatch(deviceId: deviceId, sessionId: mainSess.id)
                if mainHasActiveWatch {
                    chatHasAnyActiveWatch = true
                    agentHasActiveWatches = true
                }
                let mainState = effectiveSessionActiveState(deviceId: deviceId, session: mainSess, overlay: activeOverlay)
                mainPending = mainState.pending + (mainState.status == "waiting_user" && mainState.pending == 0 ? 1 : 0)
                mainVisibleInForeground = isSessionVisibleInForeground(
                    deviceId: deviceId,
                    session: mainSess,
                    hasDraft: hasChatDraft,
                    pending: mainPending,
                    status: mainState.status
                )
                if mainVisibleInForeground {
                    chatHasForegroundSession = true
                    mainUnread = isSessionUnread(deviceId: deviceId, session: mainSess)
                    mainBlocked = mainState.blocked
                    let isCanonicalMain = chat.id == canonicalMainChatId
                    mainCleared = isCanonicalMain ? false : isSessionCleared(deviceId: deviceId, session: mainSess, isActiveRun: mainBlocked, overlay: activeOverlay)
                    if mainPending > 0 { chatHasAnyPending = true }
                    if mainBlocked {
                        chatHasAnyRunning = true
                        agentHasActiveSessions = true
                    } else if !isCanonicalMain && !mainCleared && !hasChatDraft && !mainHasActiveWatch {
                        let uSeq = mainSess.unreadSequence ?? 0
                        allClearableMarks.append(ClearMark(sessionId: mainSess.id, sequence: max(uSeq, 1)))
                        if mainUnread {
                            allClearableReadMarks.append(ReadMark(sessionId: mainSess.id, sequence: max(uSeq, 1)))
                        }
                    }
                }
                if let p = mainSess.preview, !p.isEmpty { bestPreview = p }
                let mainActivity = mainSess.latestSessionActivity
                if mainActivity.timestamp > bestTime {
                    bestTime = mainActivity.timestamp
                    bestTimeRaw = mainActivity.raw
                }
            }

            for sess in topicSessions {
                allIndexedTopicSessions.append(sess)
                seenTopicSessionIds.insert(sess.id)
                if sess.backgroundOnly == true {
                    chatHasBackgroundSession = true
                }
                let topicHasActiveWatch = isSessionProtectedByWatch(deviceId: deviceId, sessionId: sess.id)
                if topicHasActiveWatch {
                    chatHasAnyActiveWatch = true
                    agentHasActiveWatches = true
                }
                let state = effectiveSessionActiveState(deviceId: deviceId, session: sess, overlay: activeOverlay)
                let pending = state.pending + (state.status == "waiting_user" && state.pending == 0 ? 1 : 0)
                let blocked = state.blocked
                let tDraftKey = topicDraftKey(deviceId: deviceId, topicId: sess.id)
                let tDraftPreview = composerDraftPreview(forKey: tDraftKey)
                let hasTopicDraft = tDraftPreview != nil
                let isForegroundTopic = isSessionVisibleInForeground(
                    deviceId: deviceId,
                    session: sess,
                    hasDraft: hasTopicDraft,
                    pending: pending,
                    status: state.status
                )
                let unread = isForegroundTopic ? isSessionUnread(deviceId: deviceId, session: sess) : false
                if isForegroundTopic {
                    chatHasForegroundSession = true
                    if pending > 0 { chatHasAnyPending = true }
                    if blocked {
                        chatHasAnyRunning = true
                        agentHasActiveSessions = true
                    }
                }

                let pinnedAt = effectiveTopicPinnedAt(deviceId: deviceId, session: sess)
                let isPinned = pinnedAt > 0
                if isPinned {
                    agentHasPinnedTopics = true
                }
                let cleared = isSessionCleared(deviceId: deviceId, session: sess, isActiveRun: blocked, overlay: activeOverlay)
                let tActivity = sess.latestSessionActivity
                let tDraftUpdatedAt = hasTopicDraft ? (composerDraftUpdatedAt(forKey: tDraftKey) ?? 0) : 0
                let pendingReply = pendingReplyBySessionId[sess.id]
                let pendingReplyTime = pendingReply?.createdAt ?? 0
                let tSort = max(max(tActivity.timestamp, tDraftUpdatedAt), pendingReplyTime)
                let tRaw: String? = {
                    if pendingReplyTime >= max(tActivity.timestamp, tDraftUpdatedAt), let pendingReply {
                        return pendingReply.createdAtISO
                    }
                    if tDraftUpdatedAt > tActivity.timestamp {
                        return LeverDate.isoString(from: Date(timeIntervalSince1970: tDraftUpdatedAt))
                    }
                    return tActivity.raw
                }()
                if tSort > bestTime {
                    bestTime = tSort
                    bestTimeRaw = tRaw
                }

                if isForegroundTopic && !cleared {
                    chatActiveTopicCount += 1
                    if isPinned { chatHasPinnedTopics = true }
                    if hasTopicDraft { chatHasAnyDraft = true }
                    if !blocked && !hasTopicDraft && !isPinned && !topicHasActiveWatch {
                        let uSeq = sess.unreadSequence ?? 0
                        let cMark = ClearMark(sessionId: sess.id, sequence: max(uSeq, 1))
                        activeTopicClearMarks.append(cMark)
                        allClearableMarks.append(cMark)
                        if unread {
                            let rMark = ReadMark(sessionId: sess.id, sequence: max(uSeq, 1))
                            activeTopicReadMarks.append(rMark)
                            allClearableReadMarks.append(rMark)
                        }
                    }
                }

                let hasCompletionHint = pushCompletionHint(forSession: sess, deviceId: deviceId).map { !$0.indexSynced || blocked } ?? false
                let status = resolvedSubRowStatus(
                    activeStatus: isForegroundTopic ? state.status : "",
                    pending: pending,
                    hasCompletionHint: hasCompletionHint,
                    isUnread: unread
                )

                // Allow clearing any idle (non-running, non-pending, non-queued, non-draft, non-pinned, non-watched) topic even if unread (auto-marks read)
                let canClear = isForegroundTopic && !blocked && !hasCompletionHint && !cleared && !hasTopicDraft && !isPinned && !topicHasActiveWatch
                let topicBadge: String? = sess.specialSessionSourceBadge(parentChat: chat)?.label ?? chatSourceBadge

                let item = AgentDrawerTopicItem(
                    id: sess.id,
                    chatId: chat.id,
                    chatTitle: chatTitle,
                    isPrivate: chat.isPrivate,
                    title: (sess.title?.isEmpty == false) ? sess.title! : L("独立话题", "Topic"),
                    preview: sess.preview ?? "",
                    status: status,
                    isUnread: unread,
                    isCleared: cleared,
                    canClear: canClear,
                    unreadSequence: sess.unreadSequence ?? 0,
                    replyCount: sess.replyCount ?? 0,
                    createdTimestamp: sess.sessionCreatedTimestamp,
                    sortTimestamp: tSort,
                    timeText: LeverDate.compact(tRaw),
                    isPinned: isPinned,
                    pinnedAt: pinnedAt,
                    draftPreview: tDraftPreview,
                    draftKey: hasTopicDraft ? tDraftKey : nil,
                    sourceBadge: topicBadge,
                    hasActiveWatch: topicHasActiveWatch
                )
                if !isForegroundTopic {
                    quietTopics.append(item)
                } else if cleared {
                    clearedTopics.append(item)
                } else {
                    activeTopics.append(item)
                }
            }

            // Chats are read-only timeline containers rather than clearable sessions.
            // A Chat appears in "活跃对话" whenever it holds any un-cleared Topic, active main
            // session, active watch, or unsent draft, and moves to "历史对话" once all child sessions are cleared
            // — without ever mutating `main.clearedSequence` or duplicating child Topic states.
            let isCanonicalChat = chat.id == canonicalMainChatId
            let mainIsActive = mainSess != nil && mainVisibleInForeground && !mainCleared
            let mainClearMark: ClearMark?
            let mainReadMark: ReadMark?
            if !isCanonicalChat, let mainSess, mainVisibleInForeground, !mainCleared, !mainBlocked, !hasChatDraft, !mainHasActiveWatch {
                let uSeq = mainSess.unreadSequence ?? 0
                mainClearMark = ClearMark(sessionId: mainSess.id, sequence: max(uSeq, 1))
                mainReadMark = mainUnread ? ReadMark(sessionId: mainSess.id, sequence: max(uSeq, 1)) : nil
            } else {
                mainClearMark = nil
                mainReadMark = nil
            }

            let chatIsHistory = !mainIsActive && !hasChatDraft && chatActiveTopicCount == 0 && !chatHasAnyRunning && !chatHasAnyPending && !chatHasAnyActiveWatch
            let clearMarksForChat = (mainClearMark.map { [$0] } ?? []) + activeTopicClearMarks
            let clearReadMarksForChat = (mainReadMark.map { [$0] } ?? []) + activeTopicReadMarks

            let chatItem = AgentDrawerChatItem(
                id: chat.id,
                mainSessionId: mainSess?.id,
                isPrivate: chat.isPrivate,
                title: chatTitle,
                preview: bestPreview.isEmpty
                    ? (topicSessions.isEmpty
                        ? L("暂无消息", "No messages yet")
                        : L("\(topicSessions.count) 个话题", topicSessions.count == 1 ? "1 topic" : "\(topicSessions.count) topics"))
                    : bestPreview,
                topicCount: topicSessions.count,
                activeTopicCount: chatActiveTopicCount,
                hasMainUnread: mainUnread,
                mainIsRunning: mainBlocked,
                mainPendingCount: mainPending,
                mainHasActiveWatch: mainHasActiveWatch,
                isHistory: chatIsHistory,
                clearMarks: clearMarksForChat,
                clearReadMarks: clearReadMarksForChat,
                sortTimestamp: bestTime,
                timeText: LeverDate.compact(bestTimeRaw),
                draftPreview: cDraftPreview,
                draftKey: hasChatDraft ? cDraftKey : nil,
                sourceBadge: chatSourceBadge,
                sourceIconName: chatSourceIcon,
                isNormalUserChat: chat.isNormalUserChat,
                hasAnyRunning: chatHasAnyRunning,
                hasAnyPending: chatHasAnyPending,
                hasPinnedTopics: chatHasPinnedTopics,
                hasAnyDraft: chatHasAnyDraft,
                hasAnyActiveWatch: chatHasAnyActiveWatch
            )
            let isNonUserChat = (chat.source?.isEmpty == false) && chat.source != "user"
            if isNonUserChat && chatHasBackgroundSession && !chatHasForegroundSession && !hasChatDraft {
                quietChats.append(chatItem)
            } else if chatIsHistory {
                historyChats.append(chatItem)
            } else {
                activeChats.append(chatItem)
            }
        }

        if !agentPending.isEmpty {
            var claimedPendingTopicSessionIds = Set<String>()
            let chatTitleById = Dictionary(
                chats.map { ($0.id, ($0.title?.isEmpty == false) ? $0.title! : L("主对话", "Main Chat")) },
                uniquingKeysWith: { first, _ in first }
            )
            for pending in agentPending {
                agentHasActiveSessions = true
                guard case .newTopic = pending.mode else { continue }
                if let confirmedId = pending.confirmedSessionId,
                   !confirmedId.isEmpty,
                   seenTopicSessionIds.contains(confirmedId) {
                    claimedPendingTopicSessionIds.insert(confirmedId)
                    continue
                }
                if pending.confirmedSessionId == nil,
                   let matched = allIndexedTopicSessions.first(where: {
                       Self.matchesUnloadedPendingTopicSession(
                           $0,
                           pending: pending,
                           claimedSessionIds: claimedPendingTopicSessionIds
                       )
                   }) {
                    claimedPendingTopicSessionIds.insert(matched.id)
                    continue
                }
                let topicId = (pending.confirmedSessionId?.isEmpty == false) ? pending.confirmedSessionId! : pending.localId
                let targetChatId = pending.effectiveChatId ?? canonicalMainChatId ?? ""
                let isOptimistic = (pending.confirmedSessionId?.isEmpty ?? true) || targetChatId.isEmpty
                activeTopics.append(AgentDrawerTopicItem(
                    id: topicId,
                    chatId: targetChatId,
                    chatTitle: chatTitleById[targetChatId] ?? L("主对话", "Main Chat"),
                    isPrivate: pending.isPrivate,
                    title: String(pending.promptSummary.prefix(48)),
                    preview: pending.promptSummary,
                    status: "running",
                    isUnread: false,
                    isCleared: false,
                    canClear: false,
                    unreadSequence: 0,
                    replyCount: 1,
                    createdTimestamp: pending.createdAt,
                    sortTimestamp: pending.createdAt,
                    timeText: LeverDate.compact(pending.createdAtISO),
                    isPinned: false,
                    pinnedAt: 0,
                    draftPreview: nil,
                    draftKey: nil,
                    sourceBadge: nil,
                    hasActiveWatch: false,
                    isOptimistic: isOptimistic
                ))
            }
        }

        let drawerTopicSort = topicSortPreference
        let topicSort: (AgentDrawerTopicItem, AgentDrawerTopicItem) -> Bool = { lhs, rhs in
            AgentFeedSorting.isTopicOrderedBefore(
                lhsPinned: lhs.isPinned,
                lhsPinnedAt: lhs.pinnedAt,
                lhsCreated: lhs.createdTimestamp,
                lhsActivity: lhs.sortTimestamp,
                lhsId: lhs.id,
                rhsPinned: rhs.isPinned,
                rhsPinnedAt: rhs.pinnedAt,
                rhsCreated: rhs.createdTimestamp,
                rhsActivity: rhs.sortTimestamp,
                rhsId: rhs.id,
                preference: drawerTopicSort
            )
        }

        let sortedActiveChats = activeChats.sorted {
            if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
            return $0.id < $1.id
        }
        let sortedHistoryChats = historyChats.sorted {
            if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
            return $0.id < $1.id
        }
        let canonicalMainItem: AgentDrawerChatItem? = canonicalMainChatId.flatMap { cid in
            sortedActiveChats.first(where: { $0.id == cid })
                ?? sortedHistoryChats.first(where: { $0.id == cid })
                ?? chats.first(where: { $0.id == cid }).map { chat in
                    let cDraftKey = chatDraftKey(deviceId: deviceId, chatId: chat.id)
                    let cDraftPreview = composerDraftPreview(forKey: cDraftKey)
                    return AgentDrawerChatItem(
                        id: chat.id,
                        mainSessionId: nil,
                        isPrivate: chat.isPrivate,
                        title: L("主对话", "Main Chat"),
                        preview: cDraftPreview ?? L("暂无消息", "No messages yet"),
                        topicCount: 0,
                        activeTopicCount: 0,
                        hasMainUnread: false,
                        mainIsRunning: false,
                        mainPendingCount: 0,
                        mainHasActiveWatch: false,
                        isHistory: false,
                        clearMarks: [],
                        clearReadMarks: [],
                        sortTimestamp: max(LeverDate.timestamp(chat.updatedAt), LeverDate.timestamp(chat.createdAt)),
                        timeText: LeverDate.compact(chat.updatedAt ?? chat.createdAt),
                        draftPreview: cDraftPreview,
                        draftKey: cDraftPreview != nil ? cDraftKey : nil,
                        isNormalUserChat: true
                    )
                }
        }
        let legacyChats = (sortedActiveChats + sortedHistoryChats)
            .filter { $0.id != canonicalMainChatId }
            .sorted {
                if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
                return $0.id < $1.id
            }

        let result = AgentDrawerData(
            activeTopics: activeTopics.sorted(by: topicSort),
            activeChats: sortedActiveChats,
            clearedTopics: clearedTopics.sorted {
                if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
                return $0.id < $1.id
            },
            historyChats: sortedHistoryChats,
            clearableMarks: allClearableMarks,
            clearableReadMarks: allClearableReadMarks,
            hasActiveSessions: agentHasActiveSessions,
            hasPinnedTopics: agentHasPinnedTopics,
            hasActiveWatches: agentHasActiveWatches,
            newChatDraftPreview: newDraftPreview,
            newChatDraftKey: newDraftPreview != nil ? newDraftKey : nil,
            quietTopics: quietTopics.sorted {
                if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
                return $0.id < $1.id
            },
            quietChats: quietChats.sorted {
                if $0.sortTimestamp != $1.sortTimestamp { return $0.sortTimestamp > $1.sortTimestamp }
                return $0.id < $1.id
            },
            canonicalMainChat: canonicalMainItem,
            legacyChats: legacyChats
        )
        drawerDataCache[cacheKey] = result
        return result
    }

    func agentRecord(deviceId: String, agentId: String) -> ArchiveRecord? {
        let _ = deviceAgentsSignal(for: deviceId).version
        let key = "\(deviceId):\(agentId)"
        if let hit = agentRecordCache[key] {
            return hit
        }
        if let found = (indexByDevice[deviceId] ?? []).first(where: { $0.kind == "agent" && $0.id == agentId }) {
            agentRecordCache[key] = found
            return found
        }
        return nil
    }

    func sessionRecord(deviceId: String, sessionId: String) -> ArchiveRecord? {
        guard !sessionId.isEmpty else { return nil }
        let _ = deviceDataSignal(for: deviceId).version
        let key = "\(deviceId):\(sessionId)"
        if let hit = sessionRecordCache[key] {
            return hit
        }
        if let found = (indexByDevice[deviceId] ?? []).first(where: { $0.kind == "session" && $0.id == sessionId }) {
            sessionRecordCache[key] = found
            return found
        }
        return nil
    }

    func hasOtherUnreadTopics(deviceId: String, agentId: String, excludingTopicId: String) -> Bool {
        let rowId = "\(deviceId):\(agentId)"
        let _ = agentUnreadSignal(for: rowId).version
        if let ids = unreadTopicIdsByAgent[rowId], !ids.isEmpty {
            if ids.count > 1 || !ids.contains(excludingTopicId) {
                return true
            }
        }
        if let mainChatIds = unreadMainChatIdsByAgent[rowId], !mainChatIds.isEmpty {
            return true
        }
        return false
    }

    /// Lightweight O(1) drawer unread indicator check that avoids building full 6-section `agentDrawerData`
    /// when the right-edge drawer is closed.
    func hasOtherUnreadForAgentDrawer(deviceId: String, agentId: String, excludingChatId: String?) -> Bool {
        let rowId = "\(deviceId):\(agentId)"
        let _ = agentUnreadSignal(for: rowId).version
        if let topicIds = unreadTopicIdsByAgent[rowId], !topicIds.isEmpty {
            return true
        }
        if let mainChatIds = unreadMainChatIdsByAgent[rowId], !mainChatIds.isEmpty {
            if let excludingChatId {
                return mainChatIds.count > 1 || !mainChatIds.contains(excludingChatId)
            }
            return true
        }
        return false
    }

    func chatsForAgent(deviceId: String, agentId: String) -> [ArchiveRecord] {
        mergedIndex(for: deviceId)
            .filter { $0.kind == "chat" && (($0.agentId == agentId) || ("__chat:\($0.id)" == agentId)) }
            .sorted {
                let lt = max(LeverDate.timestamp($0.updatedAt), LeverDate.timestamp($0.createdAt))
                let rt = max(LeverDate.timestamp($1.updatedAt), LeverDate.timestamp($1.createdAt))
                if lt != rt { return lt > rt }
                return $0.id < $1.id
            }
    }

    /// Memoized O(1) Desktop-aligned timeline snapshot:
    /// - Unions index sessions with detailed chat sessions so Topics always render immediately
    /// - Tracks real `mainHasQueuedRuns` (prevents false "主会话排队已暂停" banner when 0 runs queued)
    /// - Projects authentic session/run `model` & `effort` for both main Chat and every Topic
    func timelineSnapshot(deviceId: String, chatId: String, isPrivate: Bool) -> TimelineSnapshot {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let _ = chatSignal(for: key).version
        let _ = pendingSendVersion
        return cachedOrComputeTimelineSnapshot(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, key: key)
    }

    /// Topic-scoped timeline snapshot subscription: updates ONLY when `pendingSendVersion`
    /// or THIS specific topic's session signal changes (ignoring sibling topics, main-session
    /// churn, and unrelated chats on the same device).
    func topicTimelineSnapshot(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> TimelineSnapshot {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let _ = sessionSignal(for: key, sessionId: topicId).version
        let _ = pendingSendVersion
        return cachedOrComputeTimelineSnapshot(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, key: key)
    }

    private struct DeviceTimelineBatchContext {
        let sessionsByChatId: [String: [ArchiveRecord]]
        let chatTitleById: [String: String]
        let overviewQueuedByChatId: [String: [ArchiveRecord]]
        let activeOverlay: [String: (status: String, pending: Int)]
    }

    private func makeDeviceTimelineBatchContext(deviceId: String) -> DeviceTimelineBatchContext {
        let indexRecords = indexByDevice[deviceId] ?? []
        var sessionsByChatId: [String: [ArchiveRecord]] = [:]
        var chatTitleById: [String: String] = [:]
        for r in indexRecords {
            if r.kind == "session", let cid = r.chatId, !cid.isEmpty {
                sessionsByChatId[cid, default: []].append(r)
            } else if r.kind == "chat", let t = r.title?.trimmedFast, !t.isEmpty {
                chatTitleById[r.id] = t
            }
        }
        var overviewQueuedByChatId: [String: [ArchiveRecord]] = [:]
        for run in overviewRunsByDevice[deviceId] ?? []
        where run.status == "queued" && run.superseded != true {
            if let cid = run.chatId, !cid.isEmpty {
                overviewQueuedByChatId[cid, default: []].append(run)
            }
        }
        return DeviceTimelineBatchContext(
            sessionsByChatId: sessionsByChatId,
            chatTitleById: chatTitleById,
            overviewQueuedByChatId: overviewQueuedByChatId,
            activeOverlay: activeSessionOverlay(for: deviceId)
        )
    }

    private func cachedOrComputeTimelineSnapshot(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        key: String,
        batchContext: DeviceTimelineBatchContext? = nil
    ) -> TimelineSnapshot {
        if timelineSnapshotTextDirtyKeys.remove(key) != nil {
            timelineSnapshotCache.removeValue(forKey: key)
        }
        if let hit = timelineSnapshotCache[key] {
            return hit
        }
        let snapshot = computeTimelineSnapshot(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            key: key,
            batchContext: batchContext
        )
        timelineSnapshotCache[key] = snapshot
        return snapshot
    }

    /// Resolves the implicit destination chat when launching a new topic from the unified
    /// `allTopics` view. Only picks normal user chats (never delegation/channel/task chats)
    /// so new topics never leak into external/system chat containers.
    func defaultSendChat(deviceId: String, agentId: String) -> (chatId: String, isPrivate: Bool)? {
        if canonicalMainChatPopulated {
            let key = "\(deviceId):\(agentId)"
            let _ = agentCanonicalChatSignal(for: key).version
            return canonicalMainChatByAgentKey[key]
        }
        let records = mergedIndex(for: deviceId)
        var sessionsByChat: [String: [ArchiveRecord]] = [:]
        for r in records where r.kind == "session" {
            if let cid = r.chatId {
                sessionsByChat[cid, default: []].append(r)
            }
        }
        return defaultSendChat(
            deviceId: deviceId,
            agentId: agentId,
            chats: chatsForAgent(deviceId: deviceId, agentId: agentId),
            sessionsByChat: sessionsByChat
        )
    }

    private func defaultSendChat(
        deviceId: String,
        agentId: String,
        chats: [ArchiveRecord],
        sessionsByChat: [String: [ArchiveRecord]]
    ) -> (chatId: String, isPrivate: Bool)? {
        let userChats = chats
            .filter(\.isNormalUserChat)
            .sorted { lhs, rhs in
                let lSess = (sessionsByChat[lhs.id] ?? []).reduce(0.0) { max($0, $1.latestSessionActivity.timestamp) }
                let rSess = (sessionsByChat[rhs.id] ?? []).reduce(0.0) { max($0, $1.latestSessionActivity.timestamp) }
                let lDraft = composerDraftUpdatedAt(forKey: chatDraftKey(deviceId: deviceId, chatId: lhs.id)) ?? 0
                let rDraft = composerDraftUpdatedAt(forKey: chatDraftKey(deviceId: deviceId, chatId: rhs.id)) ?? 0
                let lTime = max(max(lSess, lDraft), max(LeverDate.timestamp(lhs.updatedAt), LeverDate.timestamp(lhs.createdAt)))
                let rTime = max(max(rSess, rDraft), max(LeverDate.timestamp(rhs.updatedAt), LeverDate.timestamp(rhs.createdAt)))
                if lTime != rTime { return lTime > rTime }
                return lhs.id < rhs.id
            }
        guard !userChats.isEmpty else { return nil }
        let preferred = userChats.first(where: { chat in
            (sessionsByChat[chat.id] ?? []).contains(where: { $0.type == "main" && $0.backgroundOnly != true })
        }) ?? userChats.first { !(sessionsByChat[$0.id] ?? []).isEmpty } ?? userChats[0]
        return (preferred.id, preferred.isPrivate)
    }

    /// Every Agent now defaults to its single canonical main Chat stream
    /// (mixing main turns with inline Topics, rather than an allTopics list).
    func shouldDefaultToAllTopics(deviceId: String, agentId: String) -> Bool {
        false
    }

    /// Memoized cross-chat unified topic snapshot for an Agent (`scope == .allTopics`).
    /// Reuses per-chat `timelineSnapshot` caches for instant offline-first rendering and merges
    /// zero-run opening topics, drafts, and optimistic pending sends without exposing normal chat boundaries.
    func agentTopicsSnapshot(deviceId: String, agentId: String) -> AgentTopicsSnapshot {
        let cacheKey = "\(deviceId):\(agentId)"
        let _ = deviceDataSignal(for: deviceId).version
        let _ = draftVersion
        let _ = pendingSendVersion
        let _ = agentTopicsSignal(for: cacheKey).version
        if let hit = agentTopicsSnapshotCache[cacheKey] {
            return hit
        }

        let chats = chatsForAgent(deviceId: deviceId, agentId: agentId)
        let batchContext = makeDeviceTimelineBatchContext(deviceId: deviceId)
        let sessionsById: [String: ArchiveRecord] = Dictionary(
            mergedIndex(for: deviceId)
                .filter { $0.kind == "session" }
                .map { ($0.id, $0) },
            uniquingKeysWith: { _, latest in latest }
        )

        var collectedTopics: [TopicSummary] = []
        var seenTopicIds = Set<String>()
        var chronologicalEntries: [TimelineEntry] = []

        for chat in chats {
            let cKey = chatKey(deviceId: deviceId, chatId: chat.id, isPrivate: chat.isPrivate)
            let snap = cachedOrComputeTimelineSnapshot(
                deviceId: deviceId,
                chatId: chat.id,
                isPrivate: chat.isPrivate,
                key: cKey,
                batchContext: batchContext
            )
            let specialBadge = chat.specialChatSourceBadge
            let sessionCards = (snap.mainSessionSummary.map { [$0] } ?? []) + snap.topics
            for rawTopic in sessionCards {
                guard seenTopicIds.insert(rawTopic.id).inserted else { continue }
                var topic = rawTopic
                topic.isPrivateChat = chat.isPrivate
                let sessRecord = sessionsById[rawTopic.id]
                let resolvedBadge = sessRecord?.specialSessionSourceBadge(parentChat: chat) ?? specialBadge
                if let badge = resolvedBadge {
                    let isDelegation = sessRecord?.source == "delegation" || chat.source == "delegation"
                    if !(isDelegation && topic.delegationSource != nil) {
                        topic.chatSourceBadge = badge
                    }
                } else {
                    topic.chatSourceBadge = nil
                }
                collectedTopics.append(topic)
                chronologicalEntries.append(.topicCard(topic))
            }
        }

        // Include optimistic `.newTopic` sends that don't yet have a confirmed chat in `indexByDevice`
        // so creating the very first normal chat never briefly flickers between accept and index sync.
        let visitedChatIds = Set(chats.map(\.id))
        let now = Date().timeIntervalSince1970
        let unattachedPending = pendingSends.filter {
            $0.deviceId == deviceId
                && $0.agentId == agentId
                && ($0.effectiveChatId.map { !visitedChatIds.contains($0) } ?? true)
                && ($0.acceptedAt.map { now - $0 <= 20 } ?? true)
        }
        var claimedUnattachedTopicIds = Set<String>()
        for pending in unattachedPending {
            guard case .newTopic = pending.mode else { continue }
            if let confirmedId = pending.confirmedSessionId, seenTopicIds.contains(confirmedId) {
                claimedUnattachedTopicIds.insert(confirmedId)
                continue
            }
            if pending.confirmedSessionId == nil,
               let matchedTopic = collectedTopics.first(where: { topic in
                   guard !pending.excludedSessionIds.contains(topic.id),
                         !claimedUnattachedTopicIds.contains(topic.id) else {
                       return false
                   }
                   if (topic.runs + topic.queuedRuns).contains(where: {
                       Self.matchesPendingRunPayload($0, pending: pending)
                   }) {
                       return true
                   }
                   if topic.runs.isEmpty && topic.queuedRuns.isEmpty {
                       let ts = topic.anchorTimestamp
                       if ts == 0 || ts >= pending.createdAt - 120 {
                           let expectedTitle = String(pending.promptSummary.prefix(48))
                           if topic.title == expectedTitle
                               || (!pending.text.isEmpty && topic.rootPrompt.trimmingCharacters(in: .whitespacesAndNewlines) == pending.text) {
                               return true
                           }
                       }
                   }
                   return false
               }) {
                claimedUnattachedTopicIds.insert(matchedTopic.id)
                continue
            }
            let maxAnchor = chronologicalEntries.map(\.sortDate).max() ?? 0
            let anchor = max(pending.createdAt, maxAnchor + 0.001)
            let summary = optimisticTopicSummary(from: pending, chatId: pending.effectiveChatId ?? "", anchorTimestamp: anchor)
            collectedTopics.append(summary)
            chronologicalEntries.append(.topicCard(summary))
        }

        // Chronological ascending by creation timestamp (oldest top, newest bottom near Composer).
        chronologicalEntries.sort { a, b in
            if a.sortDate != b.sortDate { return a.sortDate < b.sortDate }
            return a.id < b.id
        }
        collectedTopics.sort {
            if $0.updatedTimestamp != $1.updatedTimestamp { return $0.updatedTimestamp > $1.updatedTimestamp }
            return $0.id < $1.id
        }

        var activeCount = 0
        var watchingCount = 0
        var runningCount = 0
        var clearedCount = 0
        for topic in collectedTopics {
            if topic.isCleared {
                clearedCount += 1
            } else if !topic.isQuiet {
                activeCount += 1
            }
            if topic.hasActiveWatch {
                watchingCount += 1
            }
            if topic.isRunningLike {
                runningCount += 1
            }
        }
        let counts = TopicFilterCounts(
            all: collectedTopics.count,
            watching: watchingCount,
            active: activeCount,
            running: runningCount,
            cleared: clearedCount
        )

        let sendTarget = defaultSendChat(
            deviceId: deviceId,
            agentId: agentId,
            chats: chats,
            sessionsByChat: batchContext.sessionsByChatId
        )

        let result = AgentTopicsSnapshot(
            entries: chronologicalEntries,
            topics: collectedTopics,
            defaultSendChatId: sendTarget?.chatId,
            defaultSendChatIsPrivate: sendTarget?.isPrivate ?? false,
            unreadMainChats: [],
            runningMainChats: [],
            watchedMainChats: [],
            counts: counts
        )
        agentTopicsSnapshotCache[cacheKey] = result
        return result
    }

    func newChatPendingEntries(deviceId: String, agentId: String, isPrivate: Bool) -> [TimelineEntry] {
        let _ = pendingSendVersion
        let now = Date().timeIntervalSince1970
        let matching = pendingSends.filter {
            $0.deviceId == deviceId
                && $0.agentId == agentId
                && $0.isPrivate == isPrivate
                && $0.effectiveChatId == nil
                && ($0.acceptedAt.map { now - $0 <= 20 } ?? true)
        }
        guard !matching.isEmpty else { return [] }
        var entries: [TimelineEntry] = []
        entries.reserveCapacity(matching.count)
        for pending in matching {
            switch pending.mode {
            case .newTopic:
                let anchor = max(pending.createdAt, (entries.last?.sortDate ?? 0) + 0.001)
                entries.append(.topicCard(optimisticTopicSummary(from: pending, chatId: "", anchorTimestamp: anchor)))
            case .main:
                entries.append(.mainRun(optimisticRunRecord(from: pending, chatId: nil, sessionId: nil), requests: []))
            case .topicReply:
                break
            }
        }
        return entries
    }

    private func optimisticRunRecord(from pending: PendingSend, chatId: String?, sessionId: String?) -> ArchiveRecord {
        let resolvedStatus = pending.confirmedRunId != nil ? "starting" : "sending"
        return ArchiveRecord(
            kind: "run",
            id: pending.confirmedRunId ?? pending.localId,
            commandId: pending.localId,
            privateFlag: pending.isPrivate ? true : nil,
            agentId: pending.agentId,
            chatId: chatId ?? pending.effectiveChatId,
            sessionId: sessionId ?? pending.confirmedSessionId,
            status: resolvedStatus,
            model: pending.selection?.model,
            effort: pending.selection?.effort,
            fast: pending.selection?.fast,
            speed: pending.selection?.speed,
            provider: pending.selection?.provider,
            attachments: pending.attachments.isEmpty ? nil : pending.attachments,
            text: pending.text,
            createdAt: pending.createdAtISO,
            updatedAt: pending.createdAtISO
        )
    }

    private func optimisticTopicSummary(
        from pending: PendingSend,
        chatId: String,
        anchorTimestamp: TimeInterval
    ) -> TopicSummary {
        let prompt = pending.promptSummary
        let title = String(prompt.prefix(48))
        let isConfirmed = pending.confirmedSessionId != nil
        let runRecord = optimisticRunRecord(
            from: pending,
            chatId: chatId.isEmpty ? pending.effectiveChatId : chatId,
            sessionId: pending.confirmedSessionId ?? pending.localId
        )
        return TopicSummary(
            id: pending.confirmedSessionId ?? pending.localId,
            chatId: chatId,
            title: title,
            rootPrompt: prompt,
            latestReplyText: "",
            latestReplyIsUser: false,
            previewLines: [],
            pendingRequest: nil,
            status: isConfirmed ? "running" : "sending",
            model: pending.selection?.model,
            effort: pending.selection?.effort,
            fast: pending.selection?.fast ?? false,
            speed: ProfileSelectionSnapshot.normalizeSpeed(pending.selection?.speed),
            provider: pending.selection?.provider,
            replyCount: isConfirmed ? 1 : 0,
            unreadSequence: 0,
            isUnread: false,
            isCleared: false,
            canClear: false,
            anchorTimestamp: anchorTimestamp,
            updatedTimestamp: anchorTimestamp,
            runs: [runRecord],
            requestsByRun: [:],
            oldestRunSequence: nil,
            draftPreview: nil,
            draftKey: nil
        )
    }

    private func computeTimelineSnapshot(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        key: String,
        batchContext: DeviceTimelineBatchContext? = nil
    ) -> TimelineSnapshot {
        let detailRecords = chatRecordsByKey[key] ?? []
        let activeOverlay = batchContext?.activeOverlay ?? activeSessionOverlay(for: deviceId)
        let chatPending = pendingSends.filter {
            $0.deviceId == deviceId
                && $0.isPrivate == isPrivate
                && $0.effectiveChatId == chatId
        }
        let chatTitleFromDetail = detailRecords.first(where: { $0.kind == "chat" && $0.id == chatId })
            .flatMap { rec -> String? in
                guard let t = rec.title?.trimmedFast, !t.isEmpty else { return nil }
                return t
            }

        // Merge sessions from index (overview activity: unread/read/cleared/preview/messageAt)
        // and detail (session metadata: sourceRunId/queuePaused/selection/createdAt) without letting
        // sparse PeerHistory.Session records clobber overview activity fields with nil.
        var sessionMap: [String: ArchiveRecord] = [:]
        if let batchContext {
            for r in batchContext.sessionsByChatId[chatId] ?? [] {
                sessionMap[r.id] = r
            }
        } else {
            for r in indexByDevice[deviceId] ?? [] where r.kind == "session" && r.chatId == chatId {
                sessionMap[r.id] = r
            }
        }
        for r in detailRecords where r.kind == "session" && r.chatId == chatId {
            if let existing = sessionMap[r.id] {
                sessionMap[r.id] = mergeSessionRecord(index: existing, detail: r)
            } else {
                sessionMap[r.id] = r
            }
        }
        let sessions = sessionMap.values.sorted { $0.id < $1.id }
        let mainSess = sessions.first { $0.type == "main" }
        let topicSessions = sessions.filter { $0.type == "topic" }

        // Authoritative set of run IDs that `detailRecords` already knows have left the queue
        // (starting/running/completed/steering/steered/cancelled/superseded) or been folded into
        // an active run as an inline steer user message. Prevents stale queued caches from showing
        // the same sent message simultaneously in the timeline and in `QueuedMessagesBarView`.
        var nonQueuedRunIds = Set<String>()
        for rec in detailRecords where rec.kind == "run" && rec.chatId == chatId {
            if rec.superseded == true || rec.status != "queued" {
                nonQueuedRunIds.insert(rec.id)
            }
            if rec.superseded != true, let items = rec.items {
                for item in items where item.kind == "user" && !item.id.isEmpty {
                    nonQueuedRunIds.insert(item.id)
                }
            }
        }

        let allRuns = detailRecords
            .filter { $0.kind == "run" && $0.chatId == chatId && $0.superseded != true }
            .sorted {
                let ls = $0.sequence ?? 0
                let rs = $1.sequence ?? 0
                if ls != rs { return ls < rs }
                return $0.id < $1.id
            }

        var queuedBySession: [String: [String: ArchiveRecord]] = [:]
        func absorbQueued(_ run: ArchiveRecord) {
            guard run.chatId == chatId,
                  run.status == "queued",
                  run.superseded != true,
                  !nonQueuedRunIds.contains(run.id),
                  let sid = run.sessionId, !sid.isEmpty else { return }
            queuedBySession[sid, default: [:]][run.id] = run
        }
        for run in batchContext?.overviewQueuedByChatId[chatId] ?? (overviewRunsByDevice[deviceId] ?? []) { absorbQueued(run) }
        for run in allRuns where run.status == "queued" { absorbQueued(run) }
        for run in queuedRunsByChatKey[key] ?? [] { absorbQueued(run) }
        for sess in topicSessions {
            let tKey = topicPageKey(chatKey: key, topicId: sess.id)
            if let topicQueued = queuedRunsByTopicKey[tKey] {
                var map: [String: ArchiveRecord] = [:]
                for r in topicQueued where r.status == "queued" && r.superseded != true && !nonQueuedRunIds.contains(r.id) {
                    map[r.id] = r
                }
                queuedBySession[sess.id] = map
            }
        }
        if let mainId = mainSess?.id, let chatQueued = queuedRunsByChatKey[key] {
            var map: [String: ArchiveRecord] = [:]
            for r in chatQueued where r.sessionId == mainId && r.status == "queued" && r.superseded != true && !nonQueuedRunIds.contains(r.id) {
                map[r.id] = r
            }
            queuedBySession[mainId] = map
        }

        func sortedQueued(for sessionId: String?) -> [ArchiveRecord] {
            guard let sessionId, let map = queuedBySession[sessionId], !map.isEmpty else { return [] }
            return map.values.sorted {
                let ls = $0.sequence ?? 0
                let rs = $1.sequence ?? 0
                if ls != rs { return ls < rs }
                return $0.id < $1.id
            }
        }

        var requestsByRun: [String: [ArchiveRecord]] = [:]
        for req in detailRecords where req.kind == "request" && req.chatId == chatId {
            if let rid = req.runId {
                requestsByRun[rid, default: []].append(req)
            }
        }

        var runsBySession: [String: [ArchiveRecord]] = [:]
        var runCreatedById: [String: TimeInterval] = [:]
        for run in allRuns where run.status != "queued" && run.status != "cancelled" && run.status != "steering" && run.status != "steered" {
            if let sid = run.sessionId {
                runsBySession[sid, default: []].append(run)
            }
            runCreatedById[run.id] = LeverDate.timestamp(run.createdAt)
        }

        var entries: [TimelineEntry] = []
        let mainRuns = mainSess.flatMap { runsBySession[$0.id] } ?? []
        let mainQueuedRuns = sortedQueued(for: mainSess?.id)
        let mainActiveRun = mainRuns.last { isActiveRunStatus($0.status) }
        let mainResumableRun: ArchiveRecord? = {
            guard mainActiveRun == nil, let last = mainRuns.last else { return nil }
            let st = last.status
            if st == "paused" || st == "failed" || st == "interrupted" {
                return last
            }
            return nil
        }()
        let effectiveMainSess: ArchiveRecord? = mainSess.map { main in
            var updated = main
            let maxRunUnread = mainRuns.compactMap(\.unreadSequence).max() ?? 0
            if maxRunUnread > (updated.unreadSequence ?? 0) {
                updated.unreadSequence = maxRunUnread
            }
            return updated
        }
        for run in mainRuns {
            entries.append(.mainRun(run, requests: requestsByRun[run.id] ?? []))
        }

        let comparisons = comparisonsByChatKey[key] ?? []
        for comp in comparisons {
            entries.append(.comparisonCard(comp))
        }

        let mainHasQueuedRuns = !mainQueuedRuns.isEmpty
        let latestMainModelRun = mainRuns.last { $0.model?.isEmpty == false }
        let mainProvider = ((latestMainModelRun?.provider?.isEmpty == false) ? latestMainModelRun?.provider : nil)
            ?? ((effectiveMainSess?.provider?.isEmpty == false) ? effectiveMainSess?.provider : nil)
        let mainModel = ((latestMainModelRun?.model?.isEmpty == false) ? latestMainModelRun?.model : nil)
            ?? ((effectiveMainSess?.model?.isEmpty == false) ? effectiveMainSess?.model : nil)
        let mainEffort = ((latestMainModelRun?.effort?.isEmpty == false) ? latestMainModelRun?.effort : nil)
            ?? ((effectiveMainSess?.effort?.isEmpty == false) ? effectiveMainSess?.effort : nil)
        let mainSpeed = latestMainModelRun?.resolvedSpeed ?? (effectiveMainSess?.resolvedSpeed ?? "")
        let mainFast = mainSpeed == "fast"
        let mainPermission = ((latestMainModelRun?.permission?.isEmpty == false) ? latestMainModelRun?.permission : nil)
            ?? ((effectiveMainSess?.permission?.isEmpty == false) ? effectiveMainSess?.permission : nil)
        let oldestMainSeq = mainRuns.compactMap(\.sequence).min()

        var topics: [TopicSummary] = []
        topics.reserveCapacity(topicSessions.count)
        var claimedTopicPendingIds = Set<String>()
        var claimedTopicSessionIds = Set<String>()
        var claimedPendingRunIds = Set<String>()
        let chatIndexTitle = batchContext?.chatTitleById[chatId]
            ?? (indexByDevice[deviceId] ?? []).first(where: { $0.kind == "chat" && $0.id == chatId })?.title?.trimmedFast
        let fallbackChatTitle = (chatTitleFromDetail?.isEmpty == false ? chatTitleFromDetail : nil)
            ?? (chatIndexTitle?.isEmpty == false ? chatIndexTitle : nil)

        func buildSessionSummary(for sess: ArchiveRecord, isMain: Bool) -> TopicSummary {
            var tRuns = runsBySession[sess.id] ?? []
            let tQueuedRuns = sortedQueued(for: sess.id)
            if !isMain, tRuns.isEmpty,
               let pendingNewTopic = chatPending.first(where: { pending in
                   guard case .newTopic = pending.mode,
                         !claimedTopicPendingIds.contains(pending.localId) else {
                       return false
                   }
                   if let confirmedId = pending.confirmedSessionId {
                       return confirmedId == sess.id
                   }
                   return Self.matchesUnloadedPendingTopicSession(
                       sess,
                       pending: pending,
                       claimedSessionIds: claimedTopicSessionIds
                   )
               }) {
                claimedTopicPendingIds.insert(pendingNewTopic.localId)
                claimedTopicSessionIds.insert(sess.id)
                tRuns.append(optimisticRunRecord(from: pendingNewTopic, chatId: chatId, sessionId: sess.id))
            }
            for pending in chatPending {
                let matchesPending: Bool
                switch pending.mode {
                case .topicReply(let tid): matchesPending = tid == sess.id
                case .main: matchesPending = isMain
                case .newTopic: matchesPending = false
                }
                guard matchesPending else { continue }
                if let confirmedId = pending.confirmedRunId {
                    if tRuns.contains(where: { $0.id == confirmedId })
                        || tQueuedRuns.contains(where: { $0.id == confirmedId })
                        || tRuns.contains(where: { ($0.items ?? []).contains { $0.kind == "user" && $0.id == confirmedId } }) {
                        claimedPendingRunIds.insert(confirmedId)
                        continue
                    }
                } else {
                    if let matched = (tRuns + tQueuedRuns).first(where: {
                        Self.matchesPendingRunPayload($0, pending: pending, claimedRunIds: claimedPendingRunIds)
                    }) {
                        claimedPendingRunIds.insert(matched.id)
                        continue
                    }
                    if let steeredId = tRuns.compactMap({
                        Self.matchedSteerItemID(in: $0, pending: pending, claimedRunIds: claimedPendingRunIds)
                    }).first {
                        claimedPendingRunIds.insert(steeredId)
                        continue
                    }
                }
                tRuns.append(optimisticRunRecord(from: pending, chatId: chatId, sessionId: sess.id))
            }
            var tReqsByRun: [String: [ArchiveRecord]] = [:]
            var pendingReq: ArchiveRecord?
            var previewLines: [TopicPreviewLine] = []

            for run in tRuns {
                let reqs = requestsByRun[run.id] ?? []
                tReqsByRun[run.id] = reqs
                if pendingReq == nil, let p = reqs.first(where: { $0.status == "pending" }) {
                    pendingReq = p
                }
            }
            for idx in tRuns.indices.reversed() {
                let run = tRuns[idx]
                var runLines: [TopicPreviewLine] = []
                if idx > 0, let inp = run.text?.trimmedFast, !inp.isEmpty {
                    runLines.append(TopicPreviewLine(id: "u:\(run.id)", isUser: true, text: inp))
                }
                let reqs = tReqsByRun[run.id] ?? []
                let reqsById = reqs.isEmpty ? [:] : Dictionary(reqs.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest })
                for item in RunResponseBreakdown.visibleContentItems(for: run, requestsById: reqsById) {
                    if item.kind == "user" {
                        let txt = item.displayText.trimmedFast
                        if !txt.isEmpty {
                            runLines.append(TopicPreviewLine(id: "su:\(run.id):\(item.id)", isUser: true, text: txt))
                        }
                    } else if item.kind == "text" {
                        let txt = item.displayText.trimmedFast
                        if !txt.isEmpty {
                            runLines.append(TopicPreviewLine(id: "a:\(run.id):\(item.id)", isUser: false, text: txt))
                        }
                    }
                }
                if let err = run.error, !err.isEmpty {
                    runLines.append(TopicPreviewLine(id: "e:\(run.id)", isUser: false, text: err))
                }
                if !runLines.isEmpty {
                    previewLines.insert(contentsOf: runLines, at: 0)
                    if previewLines.count >= 3 {
                        break
                    }
                }
            }

            let rootRun = tRuns.first ?? tQueuedRuns.first
            let rootPrompt = rootRun?.text?.trimmedFast ?? ""
            let title: String
            if let t = sess.title, !t.isEmpty {
                title = t
            } else if isMain, let fallbackChatTitle, !fallbackChatTitle.isEmpty {
                title = fallbackChatTitle
            } else if !rootPrompt.isEmpty {
                title = String(rootPrompt.prefix(48))
            } else {
                title = isMain ? L("对话", "Chat") : L("独立话题", "Topic")
            }

            let lastRun = tRuns.last ?? tQueuedRuns.last
            var latestReplyText = ""
            var latestIsUser = false
            if let lastRun {
                if let lastItem = (lastRun.items ?? []).last(where: {
                    ($0.kind == "text" || $0.kind == "user")
                        && $0.displayText.hasNonWhitespace
                }) {
                    latestReplyText = lastItem.displayText
                    latestIsUser = lastItem.kind == "user"
                } else if let err = lastRun.error, !err.isEmpty {
                    latestReplyText = err
                } else if let inp = lastRun.text, !inp.isEmpty {
                    latestReplyText = inp
                    latestIsUser = true
                }
            } else if let p = sess.preview, !p.isEmpty {
                latestReplyText = p
            }

            let tActiveRun = tRuns.last { isActiveRunStatus($0.status) }
            let tResumableRun: ArchiveRecord? = {
                guard tActiveRun == nil, let last = tRuns.last else { return nil }
                let st = last.status
                if st == "paused" || st == "failed" || st == "interrupted" {
                    return last
                }
                return nil
            }()

            let sessActiveState = effectiveSessionActiveState(deviceId: deviceId, session: sess, overlay: activeOverlay)
            let hasBlockedDetailRun = tRuns.contains { blocksClearingRunStatus($0.status) || $0.status == "sending" }
                || !tQueuedRuns.isEmpty
            let hasCompletionHint = pushCompletionHint(forSession: sess, deviceId: deviceId).map {
                !$0.indexSynced || hasBlockedDetailRun || sessActiveState.blocked
            } ?? false
            let status: String
            if pendingReq != nil || lastRun?.status == "waiting_user" || sessActiveState.pending > 0 || sessActiveState.status == "waiting_user" {
                status = "approval"
            } else if tRuns.contains(where: { $0.status == "unknown" }) || sessActiveState.status == "unknown" {
                status = "unknown"
            } else if hasCompletionHint {
                status = "syncing"
            } else if tRuns.contains(where: { isExecutingRunStatus($0.status) || $0.status == "sending" }) || isExecutingRunStatus(sessActiveState.status) {
                status = "running"
            } else if !tQueuedRuns.isEmpty || sessActiveState.status == "queued" {
                status = "queued"
            } else if lastRun?.status == "failed" {
                status = "failed"
            } else {
                status = "done"
            }

            let latestModelRun = tQueuedRuns.last { $0.model?.isEmpty == false }
                ?? tRuns.last { $0.model?.isEmpty == false }
            let topicModel = ((latestModelRun?.model?.isEmpty == false) ? latestModelRun?.model : nil)
                ?? ((sess.model?.isEmpty == false) ? sess.model : nil)
            let topicEffort = ((latestModelRun?.effort?.isEmpty == false) ? latestModelRun?.effort : nil)
                ?? ((sess.effort?.isEmpty == false) ? sess.effort : nil)
            let topicSpeed = latestModelRun?.resolvedSpeed ?? sess.resolvedSpeed
            let topicFast = topicSpeed == "fast"
            let topicProvider = ((latestModelRun?.provider?.isEmpty == false) ? latestModelRun?.provider : nil)
                ?? ((sess.provider?.isEmpty == false) ? sess.provider : nil)
            let topicPermission = ((latestModelRun?.permission?.isEmpty == false) ? latestModelRun?.permission : nil)
                ?? ((sess.permission?.isEmpty == false) ? sess.permission : nil)
            let oldestTopicSeq = tRuns.compactMap(\.sequence).min()

            let anchorTime: TimeInterval
            if let srcId = sess.sourceRunId, let srcTime = runCreatedById[srcId] {
                anchorTime = srcTime + 0.001
            } else if let firstRunTime = rootRun.map({ LeverDate.timestamp($0.createdAt) }), firstRunTime > 0 {
                anchorTime = firstRunTime
            } else {
                anchorTime = LeverDate.timestamp(sess.createdAt)
            }

            let updatedTime = max(
                sess.latestSessionActivity.timestamp,
                max(LeverDate.timestamp(lastRun?.updatedAt ?? lastRun?.createdAt), anchorTime)
            )
            let maxTopicRunUnread = tRuns.compactMap(\.unreadSequence).max() ?? 0
            var effectiveSess = sess
            if maxTopicRunUnread > (effectiveSess.unreadSequence ?? 0) {
                effectiveSess.unreadSequence = maxTopicRunUnread
            }
            let isActive = status == "approval" || status == "unknown" || status == "running" || status == "queued" || status == "syncing"
            let unread = isSessionUnread(deviceId: deviceId, session: effectiveSess)
            let pinnedAt = effectiveTopicPinnedAt(deviceId: deviceId, session: effectiveSess)
            let isPinned = pinnedAt > 0
            let hasActiveWatch = isSessionProtectedByWatch(deviceId: deviceId, sessionId: effectiveSess.id)
            let tDraftKey = topicDraftKey(deviceId: deviceId, topicId: effectiveSess.id)
            let cDraftKey = isMain ? chatDraftKey(deviceId: deviceId, chatId: chatId) : nil
            let tDraftPreview = composerDraftPreview(forKey: tDraftKey)
                ?? cDraftKey.flatMap { composerDraftPreview(forKey: $0) }
            let activeDraftKey = composerDraftPreview(forKey: tDraftKey) != nil ? tDraftKey : cDraftKey
            let hasTopicDraft = tDraftPreview != nil
            let effectivePending = max(sessActiveState.pending, pendingReq != nil ? 1 : 0)
            let isForeground = isPinned || isSessionVisibleInForeground(
                deviceId: deviceId,
                session: effectiveSess,
                hasDraft: hasTopicDraft,
                pending: effectivePending,
                status: sessActiveState.status
            )
            let isQuiet = !isForeground
            let cleared = isForeground && isSessionCleared(deviceId: deviceId, session: effectiveSess, isActiveRun: isActive, overlay: activeOverlay)
            let delegationSource = chatDelegationsByKey[key]?.sources?[effectiveSess.id]
                ?? (isMain ? chatDelegationsByKey[key]?.source : nil)

            return TopicSummary(
                id: effectiveSess.id,
                chatId: chatId,
                title: title,
                rootPrompt: rootPrompt.isEmpty ? title : rootPrompt,
                latestReplyText: latestReplyText,
                latestReplyIsUser: latestIsUser,
                previewLines: Array(previewLines.suffix(3)),
                pendingRequest: pendingReq,
                status: status,
                model: topicModel,
                effort: topicEffort,
                fast: topicFast,
                speed: topicSpeed,
                provider: topicProvider,
                permission: topicPermission,
                replyCount: max(tRuns.count, effectiveSess.replyCount ?? 0),
                unreadSequence: effectiveSess.unreadSequence ?? 0,
                isUnread: isForeground ? unread : false,
                isCleared: cleared,
                canClear: isForeground && !cleared && !isActive && !hasTopicDraft && !isPinned && !hasActiveWatch,
                isPinned: isPinned,
                pinnedAt: pinnedAt,
                anchorTimestamp: anchorTime,
                updatedTimestamp: updatedTime,
                runs: tRuns,
                requestsByRun: tReqsByRun,
                oldestRunSequence: oldestTopicSeq,
                queuedRuns: tQueuedRuns,
                queuePaused: effectiveSess.queuePaused == true,
                activeRun: tActiveRun,
                resumableRun: tResumableRun,
                comparison: effectiveSess.comparison,
                opening: effectiveSess.opening,
                handoffFrom: effectiveSess.handoffFrom,
                evidences: SessionEvidence.sorted(effectiveSess.evidences),
                delegationSource: delegationSource,
                draftPreview: tDraftPreview,
                draftKey: hasTopicDraft ? activeDraftKey : nil,
                hasActiveWatch: hasActiveWatch,
                isMainSession: isMain,
                isQuiet: isQuiet
            )
        }

        for sess in topicSessions {
            let summary = buildSessionSummary(for: sess, isMain: false)
            topics.append(summary)
            let isCoveredByComparison = sess.comparison?.chatId == chatId
                && comparisons.contains(where: { $0.id == sess.comparison?.id })
            if !isCoveredByComparison {
                entries.append(.topicCard(summary))
            }
        }
        let mainSessionSummary: TopicSummary? = effectiveMainSess.flatMap { main in
            let summary = buildSessionSummary(for: main, isMain: true)
            let hasContent = !summary.runs.isEmpty
                || !summary.queuedRuns.isEmpty
                || summary.replyCount > 0
                || !(main.preview?.isEmpty ?? true)
                || summary.hasDraft
                || summary.isPinned
                || summary.hasActiveWatch
                || (main.unreadSequence ?? 0) > 0
            return hasContent ? summary : nil
        }

        entries.sort { a, b in
            if let ls = a.sortSequence, let rs = b.sortSequence, ls > 0, rs > 0, ls != rs {
                return ls < rs
            }
            if a.sortDate != b.sortDate { return a.sortDate < b.sortDate }
            return a.id < b.id
        }
        topics.sort {
            if $0.updatedTimestamp != $1.updatedTimestamp { return $0.updatedTimestamp > $1.updatedTimestamp }
            return $0.id < $1.id
        }

        // Append still-in-flight optimistic sends at the tail so newly sent topics & replies appear
        // immediately on frame 0 without waiting for the network round-trip.
        for pending in chatPending {
            switch pending.mode {
            case .main:
                if let confirmedRunId = pending.confirmedRunId {
                    if mainRuns.contains(where: { $0.id == confirmedRunId })
                        || mainQueuedRuns.contains(where: { $0.id == confirmedRunId })
                        || mainRuns.contains(where: { ($0.items ?? []).contains { $0.kind == "user" && $0.id == confirmedRunId } }) {
                        claimedPendingRunIds.insert(confirmedRunId)
                        continue
                    }
                } else {
                    if let matched = (mainRuns + mainQueuedRuns).first(where: {
                        Self.matchesPendingRunPayload($0, pending: pending, claimedRunIds: claimedPendingRunIds)
                    }) {
                        claimedPendingRunIds.insert(matched.id)
                        continue
                    }
                    if let steeredId = mainRuns.compactMap({
                        Self.matchedSteerItemID(in: $0, pending: pending, claimedRunIds: claimedPendingRunIds)
                    }).first {
                        claimedPendingRunIds.insert(steeredId)
                        continue
                    }
                }
                entries.append(.mainRun(
                    optimisticRunRecord(from: pending, chatId: chatId, sessionId: mainSess?.id),
                    requests: []
                ))
            case .newTopic:
                if claimedTopicPendingIds.contains(pending.localId) {
                    continue
                }
                if let confirmedSessionId = pending.confirmedSessionId {
                    if topicSessions.contains(where: { $0.id == confirmedSessionId }) {
                        claimedTopicSessionIds.insert(confirmedSessionId)
                        continue
                    }
                } else if let matchedSession = topicSessions.first(where: { sess in
                    guard !pending.excludedSessionIds.contains(sess.id),
                          !claimedTopicSessionIds.contains(sess.id) else {
                        return false
                    }
                    let sessRuns = (runsBySession[sess.id] ?? []) + sortedQueued(for: sess.id)
                    if sessRuns.contains(where: {
                        Self.matchesPendingRunPayload($0, pending: pending, claimedRunIds: claimedPendingRunIds)
                    }) {
                        return true
                    }
                    return sessRuns.isEmpty && Self.matchesUnloadedPendingTopicSession(
                        sess,
                        pending: pending,
                        claimedSessionIds: claimedTopicSessionIds
                    )
                }) {
                    claimedTopicSessionIds.insert(matchedSession.id)
                    continue
                }
                let anchor = max(pending.createdAt, (entries.last?.sortDate ?? 0) + 0.001)
                let summary = optimisticTopicSummary(from: pending, chatId: chatId, anchorTimestamp: anchor)
                entries.append(.topicCard(summary))
                topics.insert(summary, at: 0)
            case .topicReply:
                break
            }
        }

        let finalEntries: [TimelineEntry] = {
            guard let resets = effectiveMainSess?.contextResets, !resets.isEmpty else {
                return entries
            }
            let maxMainSeq = mainRuns.compactMap(\.sequence).max() ?? 0
            let visibleMainRunIds = Set(entries.compactMap { entry -> String? in
                if case .mainRun(let run, _) = entry { return run.id }
                return nil
            })
            let latestResetId = resets.last?.id
            var byRunId: [String: [ContextReset]] = [:]
            var bySeq: [Int64: [ContextReset]] = [:]
            var trailing: [ContextReset] = []
            for reset in resets {
                if reset.id == latestResetId && reset.afterSequence >= maxMainSeq {
                    trailing.append(reset)
                } else if let rid = reset.afterRunId, !rid.isEmpty, visibleMainRunIds.contains(rid) {
                    byRunId[rid, default: []].append(reset)
                } else {
                    bySeq[reset.afterSequence, default: []].append(reset)
                }
            }
            var out: [TimelineEntry] = []
            out.reserveCapacity(entries.count + resets.count)
            for entry in entries {
                out.append(entry)
                if case .mainRun(let run, _) = entry {
                    if let list = byRunId[run.id] {
                        for r in list { out.append(.contextReset(r, isTrailing: false)) }
                    }
                    if let seq = run.sequence, let list = bySeq[seq] {
                        for r in list { out.append(.contextReset(r, isTrailing: false)) }
                    }
                }
            }
            for r in trailing {
                out.append(.contextReset(r, isTrailing: true))
            }
            return out
        }()

        return TimelineSnapshot(
            entries: finalEntries,
            topics: topics,
            mainSession: effectiveMainSess,
            mainHasQueuedRuns: mainHasQueuedRuns,
            mainQueuedRuns: mainQueuedRuns,
            mainActiveRun: mainActiveRun,
            mainResumableRun: mainResumableRun,
            comparisons: comparisons,
            delegations: chatDelegationsByKey[key],
            mainProvider: mainProvider,
            mainModel: mainModel,
            mainEffort: mainEffort,
            mainFast: mainFast,
            mainSpeed: mainSpeed,
            mainPermission: mainPermission,
            oldestMainSequence: oldestMainSeq,
            allRequestsByRun: requestsByRun,
            chatTitleFromDetail: fallbackChatTitle,
            mainSessionSummary: mainSessionSummary
        )
    }

    private func mergeSessionRecord(index base: ArchiveRecord, detail incoming: ArchiveRecord) -> ArchiveRecord {
        var merged = base
        let baseMsgTs = LeverDate.timestamp(base.messageAt)
        let inMsgTs = LeverDate.timestamp(incoming.messageAt)
        let baseUpdTs = LeverDate.timestamp(base.updatedAt)
        let inUpdTs = LeverDate.timestamp(incoming.updatedAt)

        // `GET /chats/{id}` and `GET /sessions/{id}/runs` return `model.Session`, which omits
        // overview activity fields (`unreadSequence`, `messageAt`, `updatedAt`), while carrying
        // authoritative session-row fields (`queuePaused`, `evidences`, `contextResets`,
        // `workingCopyId`, `selection`, `title`). Keep activity fields from `index` and take
        // session-row fields authoritatively from `detail`.
        if let v = incoming.title, !v.isEmpty { merged.title = v }
        if let v = incoming.type, !v.isEmpty { merged.type = v }
        if let v = incoming.provider, !v.isEmpty { merged.provider = v }
        if let v = incoming.model, !v.isEmpty { merged.model = v }
        if let v = incoming.effort, !v.isEmpty { merged.effort = v }
        if let v = incoming.fast { merged.fast = v }
        if let v = incoming.speed, !v.isEmpty { merged.speed = v }
        if let v = incoming.permission, !v.isEmpty { merged.permission = v }
        if let v = incoming.comparison { merged.comparison = v }
        if let v = incoming.opening { merged.opening = v }
        if let v = incoming.handoffFrom { merged.handoffFrom = v }
        merged.evidences = incoming.evidences
        merged.contextResets = incoming.contextResets
        // `model.Session.QueuePaused` uses `omitempty` in JSON, so clearing from `true` -> `false`
        // arrives as `false` or `nil`; accept `detail`'s value authoritatively so clearing works.
        merged.queuePaused = incoming.queuePaused
        if let v = incoming.backgroundOnly { merged.backgroundOnly = v }
        if let v = incoming.parentRunId, !v.isEmpty, (merged.parentRunId?.isEmpty ?? true) { merged.parentRunId = v }
        if let v = incoming.workingCopyId, !v.isEmpty { merged.workingCopyId = v }
        if let v = incoming.workingCopyName, !v.isEmpty { merged.workingCopyName = v }
        if let v = incoming.sourceRunId, !v.isEmpty, (merged.sourceRunId?.isEmpty ?? true) { merged.sourceRunId = v }
        if let v = incoming.createdAt, !v.isEmpty, (merged.createdAt?.isEmpty ?? true) { merged.createdAt = v }
        if let v = incoming.updatedAt, !v.isEmpty, inUpdTs > baseUpdTs || (merged.updatedAt?.isEmpty ?? true) { merged.updatedAt = v }
        if let v = incoming.preview, !v.isEmpty, (merged.preview?.isEmpty ?? true) { merged.preview = v }
        if let v = incoming.messageAt, !v.isEmpty, inMsgTs > baseMsgTs {
            merged.messageAt = v
        }
        if let v = incoming.finishedAt, !v.isEmpty,
           LeverDate.timestamp(v) > LeverDate.timestamp(merged.finishedAt) {
            merged.finishedAt = v
        }
        if let v = incoming.replyCount { merged.replyCount = max(merged.replyCount ?? 0, v) }
        if let v = incoming.unreadSequence { merged.unreadSequence = max(merged.unreadSequence ?? 0, v) }
        if let v = incoming.readSequence { merged.readSequence = max(merged.readSequence ?? 0, v) }
        if let v = incoming.readAt { merged.readAt = max(merged.readAt ?? 0, v) }
        if merged.manualUnreadSequence == nil, let v = incoming.manualUnreadSequence, v > 0 {
            merged.manualUnreadSequence = v
        }
        if let v = incoming.clearedSequence { merged.clearedSequence = max(merged.clearedSequence ?? 0, v) }
        if merged.pinnedAt == nil, let v = incoming.pinnedAt { merged.pinnedAt = v }
        return merged
    }
}
