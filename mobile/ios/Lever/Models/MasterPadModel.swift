import Foundation

// MARK: - Master Live Tasks ("在办") Model — Aligned with Desktop masterTasksPadModel.ts

enum MasterPadItemKind: String, Hashable, Sendable {
    case topic
    case delegation
}

enum MasterPadItemStatus: Int, Hashable, Sendable, Comparable {
    case waiting = 0
    case running = 1
    case done = 2

    static func < (lhs: MasterPadItemStatus, rhs: MasterPadItemStatus) -> Bool {
        lhs.rawValue < rhs.rawValue
    }
}

enum MasterPadDetailStatus: String, Hashable, Sendable {
    case approval
    case waitingReply
    case needsCheck
    case running
    case queued
    case paused
    case done

    var label: String {
        switch self {
        case .approval: return L("等待审批", "Approval")
        case .waitingReply: return L("等你回复", "Waiting")
        case .needsCheck: return L("需确认", "Needs check")
        case .running: return L("运行中", "Running")
        case .queued: return L("排队中", "Queued")
        case .paused: return L("已暂停", "Paused")
        case .done: return L("已完成", "Done")
        }
    }
}

enum MasterPadFilter: String, CaseIterable, Hashable, Identifiable, Sendable {
    case all
    case topic
    case delegation

    var id: String { rawValue }
}

struct MasterPadItem: Identifiable, Equatable {
    let id: String
    let kind: MasterPadItemKind
    let title: String
    let summary: String
    let status: MasterPadItemStatus
    let detailStatus: MasterPadDetailStatus
    let sortTimestamp: TimeInterval
    let doneAt: TimeInterval
    let unread: Bool
    let unreadSequence: Int64
    let timeText: String

    let deviceId: String
    let chatId: String
    let isPrivate: Bool
    let sessionId: String
    let runId: String?
    let agentId: String
    let actorName: String
    let agentAvatar: String?
    let agentAvatarSpec: AvatarSpec?
    let isSubagent: Bool
    let subagentModel: String?
    let remoteDeviceName: String?
    let delegatedRun: DelegatedRunSpec?

    let directApprovalRequest: ArchiveRecord?
    let isRemoteApproval: Bool
    let remoteRowId: String?
    var isOptimistic: Bool = false

    var isWaiting: Bool { status == .waiting }
    var isLive: Bool { status != .done }
    var canDirectApprove: Bool { directApprovalRequest != nil }
}

struct MasterPadSummary: Equatable {
    let deviceId: String
    let agentId: String
    let masterChatId: String?
    let masterIsPrivate: Bool
    let activeItems: [MasterPadItem]
    let activeTopics: [MasterPadItem]
    let activeDelegations: [MasterPadItem]
    let waitingItems: [MasterPadItem]
    let unreadDoneItems: [MasterPadItem]
    let recentReadDoneItems: [MasterPadItem]
    let visibleItems: [MasterPadItem]
    let avatarLeads: [MasterPadItem]

    var hasLive: Bool { !activeItems.isEmpty }
    var hasWaiting: Bool { !waitingItems.isEmpty }
    var hasUnreadDone: Bool { !unreadDoneItems.isEmpty }
    var hasTelemetry: Bool { !visibleItems.isEmpty }
    var liveCount: Int { activeItems.count }
    var visibleCount: Int { visibleItems.count }
    var topicVisibleCount: Int { visibleItems.filter { $0.kind == .topic }.count }
    var delegationVisibleCount: Int { visibleItems.filter { $0.kind == .delegation }.count }

    func filteredVisible(by filter: MasterPadFilter) -> [MasterPadItem] {
        switch filter {
        case .all: return visibleItems
        case .topic: return visibleItems.filter { $0.kind == .topic }
        case .delegation: return visibleItems.filter { $0.kind == .delegation }
        }
    }

    static func empty(deviceId: String = "", agentId: String = "", masterChatId: String? = nil, masterIsPrivate: Bool = false) -> MasterPadSummary {
        MasterPadSummary(
            deviceId: deviceId,
            agentId: agentId,
            masterChatId: masterChatId,
            masterIsPrivate: masterIsPrivate,
            activeItems: [],
            activeTopics: [],
            activeDelegations: [],
            waitingItems: [],
            unreadDoneItems: [],
            recentReadDoneItems: [],
            visibleItems: [],
            avatarLeads: []
        )
    }
}

enum MasterPadProjector {
    private static let maxDoneItems = 24
    private static let maxRecentReadItems = 8

    private struct CacheKey: Hashable {
        let storeId: ObjectIdentifier
        let dataVersion: Int
        let attentionStateVersion: Int
        let language: AppResolvedLanguage
        let deviceId: String
        let agentId: String
        let masterChatId: String
        let masterIsPrivate: Bool
    }

    @MainActor
    private static var cache: [CacheKey: MasterPadSummary] = [:]

    private static func liveStatusRank(_ status: String) -> Int {
        switch status {
        case "waiting_user": return 5
        case "running", "starting", "cancelling": return 4
        case "unknown": return 3
        case "paused": return 2
        case "queued": return 1
        default: return 0
        }
    }

    private static func classifyState(
        liveStatus: String,
        pendingRequest: ArchiveRecord?,
        protectedAttention: Bool = false
    ) -> (status: MasterPadItemStatus, detail: MasterPadDetailStatus) {
        if liveStatus == "waiting_user" || pendingRequest != nil {
            let isApproval = pendingRequest?.type == "approval"
            return (.waiting, isApproval ? .approval : .waitingReply)
        }
        if liveStatus == "unknown" {
            return (.waiting, .needsCheck)
        }
        if liveStatus == "running" || liveStatus == "starting" || liveStatus == "cancelling" {
            return (.running, .running)
        }
        if liveStatus == "queued" {
            return (.running, .queued)
        }
        if liveStatus == "paused" {
            return (.running, .paused)
        }
        if protectedAttention { return (.waiting, .needsCheck) }
        return (.done, .done)
    }

    private static func preferRequest(existing: ArchiveRecord?, next: ArchiveRecord) -> Bool {
        guard let existing else { return true }
        return existing.type != "approval" && next.type == "approval"
    }

    @MainActor
    static func resolveCanonicalMasterChat(
        store: LeverStore,
        deviceId: String,
        agentId: String,
        fallbackChatId: String? = nil,
        fallbackIsPrivate: Bool = false
    ) -> (chatId: String, isPrivate: Bool)? {
        if let target = store.defaultSendChat(deviceId: deviceId, agentId: agentId), !target.chatId.isEmpty {
            return target
        }
        if let fallbackChatId, !fallbackChatId.isEmpty {
            return (fallbackChatId, fallbackIsPrivate)
        }
        return nil
    }

    @MainActor
    static func project(
        store: LeverStore,
        deviceId: String,
        agentId: String,
        masterChatId: String? = nil,
        masterIsPrivate: Bool = false
    ) -> MasterPadSummary {
        let dataVersion = store.dataVersion
        let attentionVersion = store.attentionStateVersion
        let language = AppLocalization.shared.resolved

        let resolved: (chatId: String, isPrivate: Bool)?
        if let masterChatId, !masterChatId.isEmpty {
            resolved = (masterChatId, masterIsPrivate)
        } else {
            resolved = resolveCanonicalMasterChat(store: store, deviceId: deviceId, agentId: agentId)
        }
        guard let canonical = resolved, !canonical.chatId.isEmpty else {
            return .empty(deviceId: deviceId, agentId: agentId)
        }

        let cacheKey = CacheKey(
            storeId: ObjectIdentifier(store),
            dataVersion: dataVersion,
            attentionStateVersion: attentionVersion,
            language: language,
            deviceId: deviceId,
            agentId: agentId,
            masterChatId: canonical.chatId,
            masterIsPrivate: canonical.isPrivate
        )
        if let hit = cache[cacheKey] {
            return hit
        }

        let records = store.mergedIndex(for: deviceId)
        let activeOverlay = store.activeSessionOverlay(for: deviceId)
        var sessionsById: [String: ArchiveRecord] = [:]
        var topicRecords: [ArchiveRecord] = []
        for rec in records where rec.kind == "session" {
            sessionsById[rec.id] = rec
            if rec.chatId == canonical.chatId && rec.type == "topic" {
                topicRecords.append(rec)
            }
        }

        var activeRunBySession: [String: String] = [:]
        var runTimeById: [String: TimeInterval] = [:]
        var runSessionById: [String: String] = [:]

        for run in store.overviewRunsByDevice[deviceId] ?? [] {
            let sid = run.sessionId ?? ""
            if !sid.isEmpty {
                runSessionById[run.id] = sid
            }
            let ts = LeverDate.timestamp(run.finishedAt ?? run.startedAt ?? run.createdAt)
            if ts > 0 {
                runTimeById[run.id] = ts
            }
            let st = run.status ?? ""
            let rank = liveStatusRank(st)
            if rank > 0, !sid.isEmpty {
                let prevRank = liveStatusRank(activeRunBySession[sid] ?? "")
                if rank >= prevRank {
                    activeRunBySession[sid] = st
                }
            }
        }
        for (sid, ov) in activeOverlay {
            let rank = liveStatusRank(ov.status)
            if rank > 0 {
                let prevRank = liveStatusRank(activeRunBySession[sid] ?? "")
                if rank >= prevRank {
                    activeRunBySession[sid] = ov.status
                }
            }
        }

        var pendingReqByRun: [String: ArchiveRecord] = [:]
        var pendingReqBySession: [String: ArchiveRecord] = [:]
        for req in store.overviewRequestsByDevice[deviceId] ?? [] where req.status == "pending" {
            if let rid = req.runId, !rid.isEmpty, preferRequest(existing: pendingReqByRun[rid], next: req) {
                pendingReqByRun[rid] = req
            }
            let sid = (req.sessionId?.isEmpty == false) ? req.sessionId! : (req.runId.flatMap { runSessionById[$0] } ?? "")
            if !sid.isEmpty, preferRequest(existing: pendingReqBySession[sid], next: req) {
                pendingReqBySession[sid] = req
            }
        }

        var items: [MasterPadItem] = []
        var listedTopicSessionIds: Set<String> = []

        // 1. Master self sub-topics in canonical Master chat (strict execution invariant)
        for topic in topicRecords {
            let liveStatus = activeRunBySession[topic.id] ?? ""
            let pendingReq = pendingReqBySession[topic.id]
            if topic.backgroundOnly == true && liveStatus.isEmpty && pendingReq == nil {
                continue
            }
            if store.isSessionCleared(deviceId: deviceId, session: topic, isActiveRun: !liveStatus.isEmpty || pendingReq != nil) {
                continue
            }
            listedTopicSessionIds.insert(topic.id)
            let classified = classifyState(liveStatus: liveStatus, pendingRequest: pendingReq, protectedAttention: topic.protectedAttention == true)
            let done = classified.status == .done
            let unread = done && store.isSessionUnread(deviceId: deviceId, session: topic)
            let timeRaw = topic.finishedAt ?? topic.messageAt ?? topic.createdAt
            let sortTs = LeverDate.timestamp(timeRaw)
            let rawTitle = (topic.title?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
                ? topic.title!.trimmingCharacters(in: .whitespacesAndNewlines)
                : ((topic.preview?.isEmpty == false) ? stripMarkdownPreview(topic.preview!) : L("后台话题", "Topic"))
            let summaryText: String = {
                if let reqTitle = pendingReq?.title?.trimmingCharacters(in: .whitespacesAndNewlines), !reqTitle.isEmpty {
                    return reqTitle
                }
                if let preview = topic.preview, !preview.isEmpty {
                    return stripMarkdownPreview(preview)
                }
                return classified.detail.label
            }()

            items.append(MasterPadItem(
                id: "topic:\(topic.id)",
                kind: .topic,
                title: rawTitle,
                summary: summaryText,
                status: classified.status,
                detailStatus: classified.detail,
                sortTimestamp: sortTs,
                doneAt: done ? sortTs : 0,
                unread: unread,
                unreadSequence: topic.unreadSequence ?? 0,
                timeText: LeverDate.compact(timeRaw),
                deviceId: deviceId,
                chatId: canonical.chatId,
                isPrivate: canonical.isPrivate,
                sessionId: topic.id,
                runId: nil,
                agentId: topic.agentId ?? agentId,
                actorName: L("主助手话题", "Master Topic"),
                agentAvatar: nil,
                agentAvatarSpec: nil,
                isSubagent: false,
                subagentModel: nil,
                remoteDeviceName: nil,
                delegatedRun: nil,
                directApprovalRequest: pendingReq?.type == "approval" ? pendingReq : nil,
                isRemoteApproval: false,
                remoteRowId: nil
            ))
        }

        // 1b. Optimistic local new-topic sends targeting this Master agent before overview confirms
        let masterPending = store.activePendingSends(forDevice: deviceId, agentId: agentId)
        var claimedMasterPendingTopicIds = Set<String>()
        for pending in masterPending {
            guard case .newTopic = pending.mode else { continue }
            if let targetCid = pending.effectiveChatId, !targetCid.isEmpty, targetCid != canonical.chatId {
                continue
            }
            if let confirmedId = pending.confirmedSessionId, !confirmedId.isEmpty, listedTopicSessionIds.contains(confirmedId) {
                claimedMasterPendingTopicIds.insert(confirmedId)
                continue
            }
            if pending.confirmedSessionId == nil,
               let matched = topicRecords.first(where: {
                   LeverStore.matchesUnloadedPendingTopicSession(
                       $0,
                       pending: pending,
                       claimedSessionIds: claimedMasterPendingTopicIds
                   )
               }) {
                claimedMasterPendingTopicIds.insert(matched.id)
                continue
            }
            let sid = (pending.confirmedSessionId?.isEmpty == false) ? pending.confirmedSessionId! : pending.localId
            let isOptimistic = (pending.confirmedSessionId?.isEmpty ?? true)
            let rawTitle = String(pending.promptSummary.prefix(48))
            items.append(MasterPadItem(
                id: "topic:\(sid)",
                kind: .topic,
                title: rawTitle,
                summary: pending.promptSummary,
                status: .running,
                detailStatus: .running,
                sortTimestamp: pending.createdAt,
                doneAt: 0,
                unread: false,
                unreadSequence: 0,
                timeText: LeverDate.compact(pending.createdAtISO),
                deviceId: deviceId,
                chatId: canonical.chatId,
                isPrivate: canonical.isPrivate,
                sessionId: sid,
                runId: pending.confirmedRunId,
                agentId: agentId,
                actorName: L("主助手话题", "Master Topic"),
                agentAvatar: nil,
                agentAvatarSpec: nil,
                isSubagent: false,
                subagentModel: nil,
                remoteDeviceName: nil,
                delegatedRun: nil,
                directApprovalRequest: nil,
                isRemoteApproval: false,
                remoteRowId: nil,
                isOptimistic: isOptimistic
            ))
        }

        // 2. Outgoing delegations & subagents spawned from canonical Master chat
        let masterChatKey = store.chatKey(deviceId: deviceId, chatId: canonical.chatId, isPrivate: canonical.isPrivate)
        let outgoingMap = store.chatDelegationsByKey[masterChatKey]?.outgoing ?? [:]
        var dedupByKey: [String: (run: DelegatedRunSpec, order: Int)] = [:]
        var seq = 0
        for runs in outgoingMap.values {
            for run in runs {
                if run.isBackgroundTopic && run.chatId == canonical.chatId && listedTopicSessionIds.contains(run.sessionId) {
                    continue
                }
                seq += 1
                let key = (run.delegationId?.isEmpty == false ? run.delegationId! : nil)
                    ?? (run.remoteRowId?.isEmpty == false ? run.remoteRowId! : nil)
                    ?? (!run.sessionId.isEmpty ? run.sessionId : run.runId)
                let turn = run.turn ?? 1
                if let prev = dedupByKey[key] {
                    if turn >= (prev.run.turn ?? 0) {
                        dedupByKey[key] = (run, seq)
                    }
                } else {
                    dedupByKey[key] = (run, seq)
                }
            }
        }

        for (key, entry) in dedupByKey {
            let run = entry.run
            let isRemote = run.isRemote
            let isSubagent = run.subagent == true
            let targetAgent = (!isRemote && !isSubagent) ? store.agentRecord(deviceId: deviceId, agentId: run.agentId) : nil
            let actorName: String = {
                if isSubagent {
                    if let m = run.model, !m.isEmpty { return compactModelDisplayName(m) }
                    if let n = run.agentName, !n.isEmpty { return n }
                    return L("子 Agent", "Subagent")
                }
                if let t = targetAgent?.title, !t.isEmpty { return t }
                if let n = run.agentName, !n.isEmpty { return n }
                return run.agentId.isEmpty ? L("协作 Agent", "Agent") : run.agentId
            }()

            let localLive = !isRemote ? activeRunBySession[run.sessionId] : nil
            let liveStatus = (localLive?.isEmpty == false) ? localLive! : run.status
            let remoteReq = run.remoteRequests?.first(where: { $0.status == "pending" })?.record
            let localReq = (!run.runId.isEmpty ? pendingReqByRun[run.runId] : nil) ?? pendingReqBySession[run.sessionId]
            let req = isRemote ? remoteReq : localReq

            let classified = classifyState(liveStatus: liveStatus, pendingRequest: req)
            let done = classified.status == .done
            let localSession = !isRemote ? sessionsById[run.sessionId] : nil
            let receiptTs = LeverDate.timestamp(run.receiptCompletedAt)
            let runTs = runTimeById[run.runId] ?? 0
            let sessionFinishedTs = LeverDate.timestamp(localSession?.finishedAt ?? localSession?.messageAt)
            let doneAt = done ? max(sessionFinishedTs, max(runTs, receiptTs)) : 0
            let sortTs = max(runTs, max(sessionFinishedTs, Double(entry.order)))

            let unread: Bool = {
                guard done else { return false }
                if let localSession {
                    return store.isSessionUnread(deviceId: deviceId, session: localSession)
                }
                return isRemote && receiptTs == 0
            }()

            let displayTitle = run.title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                ? actorName
                : run.title.trimmingCharacters(in: .whitespacesAndNewlines)
            let summaryText: String = {
                if let reqTitle = req?.title?.trimmingCharacters(in: .whitespacesAndNewlines), !reqTitle.isEmpty {
                    return reqTitle
                }
                if let s = run.summary?.trimmingCharacters(in: .whitespacesAndNewlines), !s.isEmpty {
                    return stripMarkdownPreview(s)
                }
                if let p = localSession?.preview, !p.isEmpty {
                    return stripMarkdownPreview(p)
                }
                return classified.detail.label
            }()

            let timeRaw = localSession?.finishedAt ?? localSession?.messageAt ?? run.receiptCompletedAt
            items.append(MasterPadItem(
                id: "deleg:\(key)",
                kind: .delegation,
                title: displayTitle,
                summary: summaryText,
                status: classified.status,
                detailStatus: classified.detail,
                sortTimestamp: sortTs,
                doneAt: doneAt,
                unread: unread,
                unreadSequence: localSession?.unreadSequence ?? 0,
                timeText: LeverDate.compact(timeRaw),
                deviceId: deviceId,
                chatId: run.chatId,
                isPrivate: canonical.isPrivate,
                sessionId: run.sessionId,
                runId: run.runId.isEmpty ? nil : run.runId,
                agentId: run.agentId,
                actorName: actorName,
                agentAvatar: targetAgent?.avatar,
                agentAvatarSpec: targetAgent?.avatarSpec,
                isSubagent: isSubagent,
                subagentModel: isSubagent ? run.model : nil,
                remoteDeviceName: isRemote ? ((run.deviceName?.isEmpty == false) ? run.deviceName : run.deviceId) : nil,
                delegatedRun: run,
                directApprovalRequest: req?.type == "approval" ? req : nil,
                isRemoteApproval: isRemote,
                remoteRowId: run.remoteRowId
            ))
        }

        let activeItems = items
            .filter { $0.status != .done }
            .sorted { lhs, rhs in
                if lhs.status != rhs.status { return lhs.status < rhs.status }
                if lhs.sortTimestamp != rhs.sortTimestamp { return lhs.sortTimestamp > rhs.sortTimestamp }
                return lhs.id < rhs.id
            }

        let doneItems = Array(
            items
                .filter { $0.status == .done }
                .sorted { lhs, rhs in
                    let lt = lhs.doneAt > 0 ? lhs.doneAt : lhs.sortTimestamp
                    let rt = rhs.doneAt > 0 ? rhs.doneAt : rhs.sortTimestamp
                    if lt != rt { return lt > rt }
                    return lhs.id < rhs.id
                }
                .prefix(maxDoneItems)
        )

        let activeTopics = activeItems.filter { $0.kind == .topic }
        let activeDelegations = activeItems.filter { $0.kind == .delegation }
        let waitingItems = activeItems.filter { $0.status == .waiting }
        let unreadDoneItems = doneItems.filter(\.unread)
        let recentReadDoneItems = Array(doneItems.filter { !$0.unread }.prefix(maxRecentReadItems))
        let visibleItems = activeItems + unreadDoneItems

        var avatarLeads: [MasterPadItem] = []
        var seenLeadKeys: Set<String> = []
        for item in activeDelegations {
            let leadKey: String
            if item.agentAvatarSpec != nil || item.agentAvatar != nil || (!item.isSubagent && item.remoteDeviceName == nil) {
                leadKey = "agent:\(item.agentId)"
            } else if let remote = item.remoteDeviceName {
                leadKey = "remote:\(remote):\(item.actorName)"
            } else if item.isSubagent {
                leadKey = "subagent:\(item.subagentModel ?? "default")"
            } else {
                leadKey = "other:\(item.actorName):\(item.id)"
            }
            if seenLeadKeys.insert(leadKey).inserted {
                avatarLeads.append(item)
                if avatarLeads.count >= 2 { break }
            }
        }

        let summary = MasterPadSummary(
            deviceId: deviceId,
            agentId: agentId,
            masterChatId: canonical.chatId,
            masterIsPrivate: canonical.isPrivate,
            activeItems: activeItems,
            activeTopics: activeTopics,
            activeDelegations: activeDelegations,
            waitingItems: waitingItems,
            unreadDoneItems: unreadDoneItems,
            recentReadDoneItems: recentReadDoneItems,
            visibleItems: visibleItems,
            avatarLeads: avatarLeads
        )
        if cache.count >= 16 {
            cache.removeAll(keepingCapacity: true)
        }
        cache[cacheKey] = summary
        return summary
    }
}
