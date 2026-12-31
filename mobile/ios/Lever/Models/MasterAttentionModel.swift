import Foundation
import SwiftUI

// MARK: - Master Agent Identity & Unified Attention Model (Scheme M1)

enum MasterAttentionDomain: String, CaseIterable, Hashable, Identifiable, Sendable {
    case blocker
    case automation
    case works

    var id: String { rawValue }

    var label: String {
        switch self {
        case .blocker: return L("阻塞", "Blockers")
        case .automation: return L("自动化", "Automations")
        case .works: return L("工作", "Works")
        }
    }
}

enum MasterAttentionFilter: String, CaseIterable, Hashable, Identifiable, Sendable {
    case all
    case blocker
    case automation
    case works

    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: return L("全部", "All")
        case .blocker: return L("阻塞", "Blockers")
        case .automation: return L("自动化", "Automations")
        case .works: return L("工作", "Works")
        }
    }
}

enum MasterAttentionBadgeTone: Equatable, Sendable {
    case attention
    case danger
    case info
    case neutral
}

enum MasterAttentionKind: Equatable {
    case request(LeverStore.PendingAttentionRequestItem)
    case script(LeverStore.PendingScriptDecisionItem)
    case automationRun(
        deviceId: String,
        deviceName: String,
        run: AutomationRun,
        plan: Automation?,
        online: Bool,
        canControl: Bool
    )
    case workTask(
        task: BoardTask,
        reason: InboxReason,
        deviceName: String,
        online: Bool,
        canControl: Bool
    )
}

struct MasterAttentionItem: Identifiable, Equatable {
    let id: String
    let domain: MasterAttentionDomain
    let kind: MasterAttentionKind
    let deviceId: String
    let deviceName: String
    let agentId: String?
    let agentName: String
    let agentAvatar: String?
    let agentAvatarSpec: AvatarSpec?
    let title: String
    let subtitle: String
    let badge: String
    let badgeTone: MasterAttentionBadgeTone
    let timeText: String
    let sortTimestamp: TimeInterval
    let isOnline: Bool
    let canControl: Bool
    var coalescedRuns: [AutomationRun] = []

    var isBlocker: Bool { domain == .blocker }
    var canQuickActRow: Bool {
        !isBlocker && isOnline && canControl
    }
    var isPendingDecisionAutomation: Bool {
        guard case .automationRun(_, _, let run, _, _, _) = kind else { return false }
        if !(run.pendingNotificationRunId ?? "").isEmpty { return true }
        let hasFollowUp = (run.replyCount ?? 0) > 0
            || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
        let status = (hasFollowUp ? run.latestStatus : nil) ?? run.status
        return status == "waiting_user"
    }
    var isFailedAutomation: Bool {
        guard case .automationRun(_, _, let run, _, _, _) = kind else { return false }
        let hasFollowUp = (run.replyCount ?? 0) > 0
            || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
        let status = (hasFollowUp ? run.latestStatus : nil) ?? run.status
        let err = (hasFollowUp ? run.latestError : run.error)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return status == "failed" || !err.isEmpty
    }
    var isBatchCleanable: Bool {
        if isBlocker || !isOnline || !canControl { return false }
        if isPendingDecisionAutomation || isFailedAutomation { return false }
        return true
    }

    func allAutomationRuns(primary: AutomationRun) -> [AutomationRun] {
        coalescedRuns.isEmpty ? [primary] : coalescedRuns
    }
    var isReportOrFailedAutomation: Bool {
        guard case .automationRun(_, _, let run, _, _, _) = kind else { return false }
        let hasPendingNotice = !(run.pendingNotificationRunId ?? "").isEmpty
        return !hasPendingNotice && (run.workItemIds ?? []).isEmpty
    }

    var quoteText: String {
        let base = subtitle.isEmpty ? title : "\(title) — \(subtitle)"
        return String(base.prefix(240))
    }

    var quoteAuthor: String {
        agentName.isEmpty ? "Lever" : agentName
    }
}

struct MasterResolvedReceipt: Identifiable, Equatable {
    let id: String
    let domain: MasterAttentionDomain
    let agentName: String
    let title: String
    let summary: String
    let resolvedAt: Date

    var timeText: String {
        MasterDateFormat.shortTime(resolvedAt)
    }
}

struct MasterSnoozedItem: Identifiable, Equatable {
    enum Source: Equatable {
        case automationRun(deviceId: String, run: AutomationRun, plan: Automation?)
        case workTask(task: BoardTask)
    }

    let id: String
    let domain: MasterAttentionDomain
    let agentName: String
    let title: String
    let badge: String
    let source: Source
    var coalescedRuns: [AutomationRun] = []

    func allAutomationRuns(primary: AutomationRun) -> [AutomationRun] {
        coalescedRuns.isEmpty ? [primary] : coalescedRuns
    }
}

struct MasterAttentionSnapshot: Equatable {
    let pending: [MasterAttentionItem]
    let snoozed: [MasterSnoozedItem]
    let blockerCount: Int
    let automationCount: Int
    let worksCount: Int

    var totalCount: Int { pending.count }
    var hasBlockers: Bool { blockerCount > 0 }
    var cleanableAsyncItems: [MasterAttentionItem] { pending.filter(\.isBatchCleanable) }
    var cleanableAsyncCount: Int {
        var count = 0
        for item in pending where item.isBatchCleanable { count += 1 }
        return count
    }

    static let empty = MasterAttentionSnapshot(
        pending: [],
        snoozed: [],
        blockerCount: 0,
        automationCount: 0,
        worksCount: 0
    )

    var breakdownSummary: String {
        var parts: [String] = []
        if blockerCount > 0 {
            parts.append(L("\(blockerCount) 阻塞", "\(blockerCount) blocked"))
        }
        if automationCount > 0 {
            parts.append(L("\(automationCount) 自动化", "\(automationCount) auto"))
        }
        if worksCount > 0 {
            parts.append(L("\(worksCount) 工作", "\(worksCount) works"))
        }
        if let first = pending.first, !first.title.isEmpty {
            parts.append(first.title)
        }
        return parts.joined(separator: " · ")
    }

    func filtered(by filter: MasterAttentionFilter) -> [MasterAttentionItem] {
        switch filter {
        case .all:
            return pending
        case .blocker:
            return pending.filter { $0.domain == .blocker }
        case .automation:
            return pending.filter { $0.domain == .automation }
        case .works:
            return pending.filter { $0.domain == .works }
        }
    }
}

enum MasterDateFormat {
    private static let lock = NSLock()
    private static let timeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    private static let dateTimeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "M/d HH:mm"
        return f
    }()

    static func shortTime(_ date: Date) -> String {
        lock.lock()
        defer { lock.unlock() }
        return timeFormatter.string(from: date)
    }

    static func shortDateTime(_ date: Date) -> String {
        let cal = Calendar.current
        if cal.isDateInTomorrow(date) {
            let t = shortTime(date)
            return L("明早 \(t)", "Tomorrow \(t)")
        }
        if cal.isDateInToday(date) {
            let t = shortTime(date)
            return L("今天 \(t)", "Today \(t)")
        }
        lock.lock()
        defer { lock.unlock() }
        return dateTimeFormatter.string(from: date)
    }

    static func tomorrowMorning(from now: Date = .now) -> Date {
        let cal = Calendar.current
        if let tomorrow = cal.date(byAdding: .day, value: 1, to: now),
           let nineAM = cal.date(bySettingHour: 9, minute: 0, second: 0, of: tomorrow) {
            return nineAM
        }
        return now.addingTimeInterval(12 * 3600)
    }
}

// MARK: - Starter Lever / Master Agent Identification

enum MasterAgentIdentity {
    static let starterAvatarPreset = "lever"

    static func isPresetLever(avatarSpec: AvatarSpec?) -> Bool {
        avatarSpec?.kind == "preset" && avatarSpec?.value == starterAvatarPreset
    }

    static func isNameFallback(_ name: String) -> Bool {
        let normalized = name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return normalized == "lever" || normalized == "master"
    }

    static func findMasterRow(in rows: [AgentFeedRow]) -> AgentFeedRow? {
        let onlineRows = rows.filter { $0.device.online && !$0.device.draining }
        if let match = onlineRows.first(where: { isPresetLever(avatarSpec: $0.avatarSpec) }) {
            return match
        }
        if let match = rows.first(where: { isPresetLever(avatarSpec: $0.avatarSpec) }) {
            return match
        }
        if let match = onlineRows.first(where: { isNameFallback($0.name) }) {
            return match
        }
        return rows.first(where: { isNameFallback($0.name) })
    }

    @MainActor
    static func isMasterAgent(store: LeverStore, deviceId: String, agentId: String) -> Bool {
        let rowId = "\(deviceId):\(agentId)"
        if let record = store.agentRecord(deviceId: deviceId, agentId: agentId) {
            if record.archived == true { return false }
            if isPresetLever(avatarSpec: record.avatarSpec) { return true }
            if store.masterAgentRowId == rowId { return true }
            if store.masterAgentRowId != nil { return false }
            return isNameFallback(record.title ?? "")
        }
        return store.masterAgentRowId == rowId
    }
}

// MARK: - Unified Attention Projector (Blockers + Automations + Works)

enum MasterAttentionProjector {
    private struct CacheKey: Hashable {
        let storeId: ObjectIdentifier
        let worksId: ObjectIdentifier?
        let dataVersion: Int
        let storeAttentionVersion: Int
        let worksAttentionVersion: Int
        let language: AppResolvedLanguage
        let includedDeviceIds: Set<String>?
        let dismissedIds: Set<String>
        let snoozedAutomationUntil: [String: Date]
        let minuteBucket: Int64
    }

    private struct CacheEntry {
        let snapshot: MasterAttentionSnapshot
        let nextRecomputeAt: Date?
    }

    @MainActor
    private static var cache: [CacheKey: CacheEntry] = [:]

    @MainActor
    static func project(
        store: LeverStore,
        works: WorksStore?,
        includedDeviceIds: Set<String>? = nil,
        dismissedIds: Set<String> = [],
        snoozedAutomationUntil: [String: Date] = [:],
        now: Date = .now
    ) -> MasterAttentionSnapshot {
        // Read tracked observation tokens upfront so SwiftUI registers exact dependencies
        // even when returning a memoized snapshot in O(1).
        let dataVersion = store.dataVersion
        let storeAttentionVersion = store.attentionStateVersion
        let worksAttentionVersion = works?.attentionStateVersion ?? 0
        let language = AppLocalization.shared.resolved
        let minuteBucket = Int64(now.timeIntervalSince1970 / 60)

        let cacheKey = CacheKey(
            storeId: ObjectIdentifier(store),
            worksId: works.map(ObjectIdentifier.init),
            dataVersion: dataVersion,
            storeAttentionVersion: storeAttentionVersion,
            worksAttentionVersion: worksAttentionVersion,
            language: language,
            includedDeviceIds: includedDeviceIds,
            dismissedIds: dismissedIds,
            snoozedAutomationUntil: snoozedAutomationUntil,
            minuteBucket: minuteBucket
        )
        if let hit = cache[cacheKey],
           hit.nextRecomputeAt == nil || now < hit.nextRecomputeAt! {
            return hit.snapshot
        }

        var nextRecomputeAt: Date? = nil
        func trackExpiry(_ date: Date) {
            guard date > now else { return }
            if let current = nextRecomputeAt {
                if date < current { nextRecomputeAt = date }
            } else {
                nextRecomputeAt = date
            }
        }

        var items: [MasterAttentionItem] = []
        var snoozed: [MasterSnoozedItem] = []
        var coveredRunKeys: Set<String> = []
        var coveredSessionKeys: Set<String> = []

        let deviceLookup = Dictionary(store.devices.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        var overlayByDevice: [String: [String: (status: String, pending: Int)]] = [:]
        func overlay(for deviceId: String) -> [String: (status: String, pending: Int)] {
            if let cached = overlayByDevice[deviceId] { return cached }
            let computed = store.activeSessionOverlay(for: deviceId)
            overlayByDevice[deviceId] = computed
            return computed
        }

        // 1. Blockers: Pending approval / question requests
        let requests = store.pendingAttentionRequests(includedDeviceIds: includedDeviceIds)
        for reqItem in requests {
            let itemId = "req:\(reqItem.id)"
            if let runId = reqItem.request.runId, !runId.isEmpty {
                coveredRunKeys.insert("\(reqItem.deviceId)|\(runId)")
            }
            if !reqItem.sessionId.isEmpty {
                coveredSessionKeys.insert("\(reqItem.deviceId)|\(reqItem.sessionId)")
            }
            guard !dismissedIds.contains(itemId) else { continue }

            let device = deviceLookup[reqItem.deviceId]
            let online = device.map { $0.online && !$0.draining } ?? true
            let canControl = online && !reqItem.readOnly && reqItem.canControl
            let title = reqItem.request.title?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                ?? (reqItem.isQuestion ? L("等待你回答问题", "Waiting for your answer") : L("等待审批确认", "Approval required"))
            let subtitle = reqItem.request.description?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                ?? reqItem.topicTitle?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                ?? ""
            let timeText = LeverDate.compact(reqItem.request.createdAt ?? reqItem.request.updatedAt)

            items.append(MasterAttentionItem(
                id: itemId,
                domain: .blocker,
                kind: .request(reqItem),
                deviceId: reqItem.deviceId,
                deviceName: reqItem.deviceName,
                agentId: reqItem.agentId,
                agentName: reqItem.agentName,
                agentAvatar: reqItem.agentAvatar,
                agentAvatarSpec: reqItem.agentAvatarSpec,
                title: title,
                subtitle: subtitle,
                badge: reqItem.isQuestion ? L("等待选择", "Needs Input") : L("等待审批", "Approval"),
                badgeTone: .attention,
                timeText: timeText,
                sortTimestamp: reqItem.createdTimestamp,
                isOnline: online,
                canControl: canControl
            ))
        }

        // 2. Blockers: Pending script decisions
        let scripts = store.pendingScriptDecisions.filter { scriptItem in
            guard let filter = includedDeviceIds else { return true }
            return filter.contains(scriptItem.deviceId)
        }
        for scriptItem in scripts {
            let itemId = "script:\(scriptItem.id)"
            guard !dismissedIds.contains(itemId) else { continue }
            let device = deviceLookup[scriptItem.deviceId]
            let online = device.map { $0.online && !$0.draining } ?? true
            let canControl = online && !scriptItem.readOnly
            let title = scriptItem.decision.title.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                ?? L("脚本操作确认", "Script confirmation")
            let subtitle = scriptItem.decision.body?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let ts = LeverDate.timestamp(scriptItem.decision.createdAt)

            items.append(MasterAttentionItem(
                id: itemId,
                domain: .blocker,
                kind: .script(scriptItem),
                deviceId: scriptItem.deviceId,
                deviceName: scriptItem.deviceName,
                agentId: nil,
                agentName: scriptItem.decision.source?.nilIfEmpty ?? L("脚本", "Script"),
                agentAvatar: nil,
                agentAvatarSpec: nil,
                title: title,
                subtitle: subtitle,
                badge: L("脚本确认", "Script"),
                badgeTone: .attention,
                timeText: LeverDate.compact(scriptItem.decision.createdAt),
                sortTimestamp: ts,
                isOnline: online,
                canControl: canControl
            ))
        }

        // 3. Automations & Works from WorksStore (if available)
        if let works {
            let autoEntries: [(device: String, run: AutomationRun, ts: TimeInterval)] = works.runs
                .compactMap { entry -> (device: String, run: AutomationRun, ts: TimeInterval)? in
                    if let filter = includedDeviceIds, !filter.contains(entry.device) { return nil }
                    let ts = LeverDate.timestamp(entry.run.latestActivityAt ?? entry.run.createdAt)
                    return (entry.device, entry.run, ts)
                }
                .sorted { $0.ts > $1.ts }
            var pendingPlanIndex: [String: Int] = [:]
            var snoozedPlanIndex: [String: Int] = [:]
            var dismissedPlanKeys: Set<String> = []
            var coveredWorkTaskKeys: Set<String> = []
            let nowMs = Int64(now.timeIntervalSince1970 * 1000)
            for (deviceId, run, _) in autoEntries {
                guard !works.isAutomationRunDone(deviceId, run) else { continue }
                let runKey = "\(deviceId):\(run.id)"
                let itemId = "auto:\(runKey)"
                let plan = works.plan(deviceId, run.automationId)
                let agentRec = works.resolveRunAgentRecord(deviceId, run: run, plan: plan)
                let agentName = agentRec?.title?.nilIfEmpty ?? plan?.name ?? L("自动化", "Automation")

                let hasFollowUp = (run.replyCount ?? 0) > 0
                    || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
                let effectiveStatus = (hasFollowUp ? run.latestStatus : nil) ?? run.status
                let effectiveError = (hasFollowUp ? run.latestError : run.error)?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                let pendingRunId = run.pendingNotificationRunId?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                let isFailed = effectiveStatus == "failed" || effectiveError != nil
                let isWaiting = effectiveStatus == "waiting_user"
                let planKey = "\(deviceId):\(run.automationId):\(run.targetId ?? "")"
                let canCoalesce = !isFailed && !isWaiting && pendingRunId == nil
                    && run.execution?.reportState != "kept" && (run.snoozedUntil ?? 0) == 0
                    && !works.hasPendingRunWorkItems(deviceId, run)

                let serverSnoozeDate: Date? = (run.snoozedUntil ?? 0) > nowMs
                    ? Date(timeIntervalSince1970: TimeInterval(run.snoozedUntil!) / 1000.0)
                    : nil
                let fallbackSnoozeDate: Date? = snoozedAutomationUntil[runKey].flatMap { $0 > now ? $0 : nil }
                let effectiveSnoozeDate: Date? = {
                    if let s = serverSnoozeDate, let f = fallbackSnoozeDate { return max(s, f) }
                    return serverSnoozeDate ?? fallbackSnoozeDate
                }()

                if let until = effectiveSnoozeDate {
                    trackExpiry(until)
                    for wid in run.workItemIds ?? [] {
                        coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                    }
                    if canCoalesce {
                        if let existingSnoozedIdx = snoozedPlanIndex[planKey] {
                            snoozed[existingSnoozedIdx].coalescedRuns.append(run)
                            continue
                        }
                        if let existingPendingIdx = pendingPlanIndex[planKey] {
                            items[existingPendingIdx].coalescedRuns.append(run)
                            continue
                        }
                        snoozedPlanIndex[planKey] = snoozed.count
                    }
                    let formattedUntil = MasterDateFormat.shortDateTime(until)
                    snoozed.append(MasterSnoozedItem(
                        id: itemId,
                        domain: .automation,
                        agentName: agentName,
                        title: run.name.nilIfEmpty ?? plan?.name ?? L("自动化执行", "Automation run"),
                        badge: L("延后至 \(formattedUntil)", "Snoozed until \(formattedUntil)"),
                        source: .automationRun(deviceId: deviceId, run: run, plan: plan),
                        coalescedRuns: [run]
                    ))
                    continue
                }

                if !works.runNeedsAttention(deviceId, run, now: now, activeOverlay: overlay(for: deviceId)) {
                    // Match Desktop auto-convergence: if the automation run converged
                    // without unaccepted triage proposals, cover its linked work items so
                    // they don't resurface as orphan Works cards.
                    if !works.hasPendingRunWorkItems(deviceId, run) {
                        for wid in run.workItemIds ?? [] {
                            coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                        }
                    }
                    continue
                }

                if canCoalesce {
                    if dismissedPlanKeys.contains(planKey) {
                        for wid in run.workItemIds ?? [] {
                            coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                        }
                        continue
                    }
                    if let existingSnoozedIdx = snoozedPlanIndex[planKey] {
                        snoozed[existingSnoozedIdx].coalescedRuns.append(run)
                        for wid in run.workItemIds ?? [] {
                            coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                        }
                        continue
                    }
                    if let existingPendingIdx = pendingPlanIndex[planKey] {
                        items[existingPendingIdx].coalescedRuns.append(run)
                        for wid in run.workItemIds ?? [] {
                            coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                        }
                        continue
                    }
                }
                for wid in run.workItemIds ?? [] {
                    coveredWorkTaskKeys.insert("\(deviceId)|\(wid)")
                }

                if let execRunId = run.execution?.runId, !execRunId.isEmpty,
                   coveredRunKeys.contains("\(deviceId)|\(execRunId)") {
                    continue
                }
                if let execSessionId = run.execution?.sessionId, !execSessionId.isEmpty,
                   coveredSessionKeys.contains("\(deviceId)|\(execSessionId)") {
                    continue
                }
                if dismissedIds.contains(itemId) {
                    if canCoalesce {
                        dismissedPlanKeys.insert(planKey)
                    }
                    continue
                }

                let device = deviceLookup[deviceId]
                let online = device.map { $0.online && !$0.draining } ?? works.isOnline(deviceId)
                let canControl = online && works.canEditWorks(deviceId)
                let title = run.name.nilIfEmpty ?? plan?.name ?? L("自动化执行", "Automation run")
                let effectiveSummary = (hasFollowUp && (pendingRunId == nil || pendingRunId == run.latestRunId))
                    ? (run.latestSummary ?? run.summary)
                    : run.summary
                let subtitle = effectiveError
                    ?? effectiveSummary?.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                    ?? (isFailed ? L("自动化执行失败，可立即重跑或忽略", "Automation run failed; retry or dismiss")
                        : L("自动化产生待确认结果", "Automation produced items to review"))
                let hasPendingDecision = pendingRunId != nil
                let badge = isFailed ? L("巡检异常", "Failed")
                    : (isWaiting || hasPendingDecision) ? L("待确认", "Needs action")
                    : run.execution?.reportState == "kept" && !works.hasPendingRunWorkItems(deviceId, run)
                        ? L("已读", "Read") : L("自动化提案", "Proposal")
                let tone: MasterAttentionBadgeTone = isFailed ? .danger : ((isWaiting || hasPendingDecision) ? .attention : .info)
                let ts = LeverDate.timestamp(run.latestActivityAt ?? run.latestFinishedAt ?? run.finishedAt ?? run.createdAt)

                if canCoalesce {
                    pendingPlanIndex[planKey] = items.count
                }
                items.append(MasterAttentionItem(
                    id: itemId,
                    domain: .automation,
                    kind: .automationRun(
                        deviceId: deviceId,
                        deviceName: device?.name ?? deviceId,
                        run: run,
                        plan: plan,
                        online: online,
                        canControl: canControl
                    ),
                    deviceId: deviceId,
                    deviceName: device?.name ?? deviceId,
                    agentId: agentRec?.id ?? run.agentId,
                    agentName: agentName,
                    agentAvatar: agentRec?.avatar,
                    agentAvatarSpec: agentRec?.avatarSpec,
                    title: title,
                    subtitle: subtitle,
                    badge: badge,
                    badgeTone: tone,
                    timeText: LeverDate.compact(run.latestActivityAt ?? run.finishedAt ?? run.createdAt),
                    sortTimestamp: ts,
                    isOnline: online,
                    canControl: canControl,
                    coalescedRuns: [run]
                ))
            }

            // 4. Works: Triage, Review, Attention, Deadline-soon tasks
            let scopedTasks = works.tasks.filter { task in
                guard let filter = includedDeviceIds else { return true }
                return filter.contains(task.deviceId)
            }
            for task in scopedTasks {
                guard task.record != "automation" else { continue }
                guard task.status != .done && task.status != .closed else { continue }
                if task.status == .unconfirmed && coveredWorkTaskKeys.contains("\(task.deviceId)|\(task.taskId)") { continue }
                if let execStatus = task.execution?.status,
                   execStatus == "queued" || execStatus == "starting" || execStatus == "running" || execStatus == "cancelling" {
                    continue
                }
                let devOverlay = overlay(for: task.deviceId)
                if let execSessionId = task.execution?.sessionId, !execSessionId.isEmpty {
                    if let st = devOverlay[execSessionId]?.status,
                       st == "queued" || st == "starting" || st == "running" || st == "cancelling" {
                        continue
                    }
                }

                let itemId = "work:\(task.id)"
                let resolvedAgentId = task.execution?.agentId ?? task.agentId ?? task.defaultAgentId
                let agentRec = resolvedAgentId.flatMap { store.agentRecord(deviceId: task.deviceId, agentId: $0) }
                let agentName = agentRec?.title?.nilIfEmpty ?? task.source.nilIfEmpty ?? L("工作", "Works")

                if task.isTaskSnoozed(now: now), let untilMs = task.taskSnoozedUntil {
                    let untilDate = Date(timeIntervalSince1970: TimeInterval(untilMs) / 1000.0)
                    trackExpiry(untilDate)
                    let formattedUntil = MasterDateFormat.shortDateTime(untilDate)
                    snoozed.append(MasterSnoozedItem(
                        id: itemId,
                        domain: .works,
                        agentName: agentName,
                        title: task.title,
                        badge: L("延后至 \(formattedUntil)", "Snoozed until \(formattedUntil)"),
                        source: .workTask(task: task)
                    ))
                    continue
                }

                guard let reason = works.inboxReason(for: task, now: now, activeOverlay: devOverlay) else { continue }
                if reason == .request { continue }
                if let execRunId = task.execution?.runId, !execRunId.isEmpty,
                   coveredRunKeys.contains("\(task.deviceId)|\(execRunId)") {
                    continue
                }
                guard !dismissedIds.contains(itemId) else { continue }

                let device = deviceLookup[task.deviceId]
                let online = device.map { $0.online && !$0.draining } ?? works.isOnline(task.deviceId)
                let canControl = online && works.canEditWorks(task.deviceId)
                let badge: String
                let tone: MasterAttentionBadgeTone
                switch reason {
                case .attention:
                    badge = L("执行受阻", "Blocked")
                    tone = .danger
                case .deadline:
                    badge = L("临期提醒", "Due Soon")
                    tone = .attention
                case .review:
                    badge = L("待验收", "Review")
                    tone = .info
                case .unconfirmed:
                    badge = L("待分诊", "Triage")
                    tone = .neutral
                case .snoozed:
                    badge = L("延后到期", "Snooze Due")
                    tone = .info
                case .request:
                    badge = L("等待审批", "Approval")
                    tone = .attention
                }

                let subtitle = task.localNote.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                    ?? task.body.trimmingCharacters(in: .whitespacesAndNewlines).nilIfEmpty
                    ?? (reason == .unconfirmed ? L("新捕获的工作项，待确认是否纳入待办", "Captured work item awaiting triage")
                        : reason == .review ? L("Agent 已完成执行，待你验收确认", "Execution completed; ready for review")
                        : L("需要你关注并推进处理", "Needs your attention"))
                let ts = LeverDate.timestamp(task.execution?.activityAt)

                items.append(MasterAttentionItem(
                    id: itemId,
                    domain: .works,
                    kind: .workTask(
                        task: task,
                        reason: reason,
                        deviceName: device?.name ?? task.deviceId,
                        online: online,
                        canControl: canControl
                    ),
                    deviceId: task.deviceId,
                    deviceName: device?.name ?? task.deviceId,
                    agentId: agentRec?.id ?? resolvedAgentId,
                    agentName: agentName,
                    agentAvatar: agentRec?.avatar,
                    agentAvatarSpec: agentRec?.avatarSpec,
                    title: task.title,
                    subtitle: subtitle,
                    badge: badge,
                    badgeTone: tone,
                    timeText: LeverDate.compact(task.execution?.activityAt),
                    sortTimestamp: ts,
                    isOnline: online,
                    canControl: canControl
                ))
            }
        }

        func domainRank(_ d: MasterAttentionDomain) -> Int {
            switch d {
            case .blocker: return 0
            case .automation: return 1
            case .works: return 2
            }
        }
        items.sort { a, b in
            let ra = domainRank(a.domain)
            let rb = domainRank(b.domain)
            if ra != rb { return ra < rb }
            if a.sortTimestamp != b.sortTimestamp { return a.sortTimestamp > b.sortTimestamp }
            return a.id < b.id
        }

        var blockers = 0
        var autos = 0
        var workCount = 0
        for item in items {
            switch item.domain {
            case .blocker: blockers += 1
            case .automation: autos += 1
            case .works: workCount += 1
            }
        }

        let snapshot = MasterAttentionSnapshot(
            pending: items,
            snoozed: snoozed,
            blockerCount: blockers,
            automationCount: autos,
            worksCount: workCount
        )
        if cache.count >= 12 {
            cache.removeAll(keepingCapacity: true)
        }
        cache[cacheKey] = CacheEntry(snapshot: snapshot, nextRecomputeAt: nextRecomputeAt)
        return snapshot
    }
}

private extension String {
    var nilIfEmpty: String? {
        isEmpty ? nil : self
    }
}
