import ActivityKit
import Foundation
import Observation
import SwiftUI
import UIKit
import UserNotifications
import WidgetKit

/// Lightweight per-key observable version box so SwiftUI views subscribe only to
/// their own device/chat/session instead of whole dictionaries.
@Observable
@MainActor
final class ObservationSignal {
    var version: Int = 0
    func bump() { version &+= 1 }
}

/// Per-item observable live streaming text box observed only by the single actively
/// streaming Markdown/reasoning leaf view, avoiding full timeline/body rebuilds on deltas.
@Observable
@MainActor
final class LiveItemTextBox {
    var text: String
    init(_ text: String) { self.text = text }
}

/// Throttled observable live preview box for an actively streaming topic card.
@Observable
@MainActor
final class LiveTopicPreviewBox {
    var text: String
    var isUser: Bool
    var itemKey: String
    init(text: String, isUser: Bool, itemKey: String) {
        self.text = text
        self.isUser = isUser
        self.itemKey = itemKey
    }
}

struct RecentTerminalRun: Equatable {
    let meta: TrackedRunMeta
    let failed: Bool
    let finishedAt: Date
}

struct PendingWorksTaskRoute: Equatable {
    let deviceId: String
    let taskId: String
}

struct RealtimeSessionMutation: Equatable {
    var generation: UInt64 = 0
    var readSequence: Int64? = nil
    var readAt: Int64? = nil
    var manualUnreadSequence: Int64? = nil
    var hasManualUnreadUpdate: Bool = false
    var clearedSequence: Int64? = nil
    var hasClearedUpdate: Bool = false
}

struct LocalIndexOverlayMutation: Equatable {
    var generation: UInt64 = 0
    var record: ArchiveRecord
}

struct LocalLiveRunMutation: Equatable {
    var generation: UInt64 = 0
    /// Non-nil means the run became active/queued locally; nil means it settled/left the live overlay locally.
    var run: ArchiveRecord?
}

/// In-memory per-conversation reading position cache:
/// - `isAtBottom == true` opens directly at the bottom of the conversation.
/// - `isAtBottom == false` restores directly to the visually topmost visible row (`anchorViewID`)
///   plus its exact sub-row pixel offset from the top of the readable viewport (`anchorOffsetFromTop`)
///   when re-entering a read conversation.
struct SavedTimelineScrollState: Equatable {
    var isAtBottom: Bool
    var anchorViewID: String?
    var anchorOffsetFromTop: CGFloat = 0
    var activitySequence: Int64 = 0
    var tailViewID: String? = nil

    func isFresh(activitySequence currentActivity: Int64, tailViewID currentTailID: String?) -> Bool {
        if currentActivity > activitySequence {
            return false
        }
        if let savedTail = tailViewID, !savedTail.isEmpty,
           let currentTail = currentTailID, !currentTail.isEmpty,
           savedTail != currentTail {
            return false
        }
        return true
    }
}

enum SendTargetMode: Equatable {
    case main
    case newTopic
    case topicReply(String)
}

/// Ephemeral in-memory optimistic message/topic created immediately on Send tap
/// so timelines animate smoothly with zero latency before network confirmation.
struct PendingSend: Identifiable, Equatable {
    let localId: String
    let deviceId: String
    let agentId: String
    var chatId: String?
    let isPrivate: Bool
    let mode: SendTargetMode
    let text: String
    let attachments: [AttachmentRef]
    let selection: ModelSelection?
    let createdAt: TimeInterval
    let createdAtISO: String
    var confirmedChatId: String? = nil
    var confirmedSessionId: String? = nil
    var confirmedRunId: String? = nil
    var acceptedAt: TimeInterval? = nil
    var excludedRunIds: Set<String> = []
    var excludedSessionIds: Set<String> = []

    var id: String { localId }

    var effectiveChatId: String? {
        if let cid = confirmedChatId, !cid.isEmpty { return cid }
        if let cid = chatId, !cid.isEmpty { return cid }
        return nil
    }

    var stableViewID: String {
        switch mode {
        case .newTopic: return "topic:\(localId)"
        case .main, .topicReply: return "run:\(localId)"
        }
    }

    var promptSummary: String {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        if let first = attachments.first {
            return attachments.count == 1
                ? first.name
                : L("\(first.name) 等 \(attachments.count) 个附件", "\(first.name) and \(attachments.count - 1) more")
        }
        return L("新话题", "New Topic")
    }
}

/// Central @Observable state store for Lever iOS:
/// - Pre-computed & memoized O(1) feed, timeline, and drawer projections (120fps scrolling & gestures)
/// - Paginated LAN/Relay chat & per-topic archive sync (prevents multi-hundred-MB chat timeouts)
/// - Bidirectional Desktop <-> Mobile read-state and cleared-state synchronization
/// - Desktop-matched 5-kind avatar image disk cache & real session/run model projection
/// - Configurable Desktop-active silent notification policy
@Observable
@MainActor
final class LeverStore {
    // Pairing & connection state
    var coreStatus: CoreStatus = CoreStatus(
        paired: false, direct: nil, hostName: nil, hostPlatform: nil,
        origin: nil, hubId: nil, spaceId: nil, deviceId: nil, userId: nil, pushEnabled: nil
    )
    var credentialStorageError: String? = nil
    var isRetryingCredentialStorage: Bool = false
    @ObservationIgnored private var protectedDataObserver: NSObjectProtocol? = nil
    var account: AccountInfo?
    var devices: [DeviceInfo] = [] {
        didSet { attentionStateVersion &+= 1 }
    }
    /// Isolated live RTT telemetry updated on background polls without mutating `devices`,
    /// preventing 1ms ping fluctuations from invalidating Root, Feed, Chat, and RunTurn views.
    var deviceRttMsById: [String: Int64?] = [:]
    var tasks: [SharedTask] = []
    var pushSettings: PushSettings = PushSettings(available: false, enabled: false, silenceWhenDesktopActive: true)

    // Synced peer_v1 storage (views subscribe via per-device signal / `dataVersion`)
    @ObservationIgnored var indexByDevice: [String: [ArchiveRecord]] = [:]
    @ObservationIgnored var syncCursorByDevice: [String: SyncCursor] = [:]
    @ObservationIgnored var latestProgressRevByKey: [String: Int64] = [:]

    @ObservationIgnored var chatRecordsByKey: [String: [ArchiveRecord]] = [:]
    var chatRouteStreamByKey: [String: String] = [:]
    @ObservationIgnored var queuedRunsByChatKey: [String: [ArchiveRecord]] = [:]
    @ObservationIgnored var queuedRunsByTopicKey: [String: [ArchiveRecord]] = [:]
    @ObservationIgnored var comparisonsByChatKey: [String: [ComparisonRecord]] = [:]
    var comparisonResultsByKey: [String: [ComparisonResultItem]] = [:]
    var comparisonErrorByKey: [String: String] = [:]
    var loadingComparisonKeys: Set<String> = []
    @ObservationIgnored var overviewRunsByDevice: [String: [ArchiveRecord]] = [:]
    var overviewRequestsByDevice: [String: [ArchiveRecord]] = [:] {
        didSet { attentionStateVersion &+= 1 }
    }
    var delegationSettingsByDevice: [String: DelegationSettingsSpec] = [:]
    var permissionSettingsByDevice: [String: PermissionSettingsSpec] = [:]
    var usageOverviewByDevice: [String: DeviceUsageOverview] = [:]
    var usageLoadingDevices: Set<String> = []
    var usageErrorByDevice: [String: String] = [:]
    var usageUnsupportedDevices: Set<String> = []
    @ObservationIgnored var usageLastFetchedAt: [String: Date] = [:]
    @ObservationIgnored var chatDelegationsByKey: [String: ChatDelegationsSpec] = [:]
    var remoteTargetsByDevice: [String: [RemoteAgentTargetSpec]] = [:]
    var pendingScrollToRunId: String? = nil

    // Pagination & loading state
    var loadingChatKeys: Set<String> = []
    var loadingTopicKeys: Set<String> = []
    var syncingChatKeys: Set<String> = []
    var syncingTopicKeys: Set<String> = []
    var loadingOlderKeys: Set<String> = []
    var loadingAgentTopicsKeys: Set<String> = []
    var loadingOlderAgentTopicsKeys: Set<String> = []
    var chatLoadErrorByKey: [String: String] = [:]
    var agentTopicsLoadErrorByKey: [String: String] = [:]
    var hasMoreMainByKey: [String: Bool] = [:]
    var hasMoreTopicByKey: [String: Bool] = [:]
    var hasMoreAgentTopicsByKey: [String: Bool] = [:]
    var chatNextBeforeByKey: [String: Int64] = [:]
    var topicNextBeforeByKey: [String: Int64] = [:]
    var agentTopicsNextBeforeByKey: [String: Int64] = [:]
    var agentTopicsUnsupportedDevices: Set<String> = []

    // Two-stage lazy tool steps hydration (keyed by "\(deviceId):\(runId)")
    var runStepsByKey: [String: [RunItem]] = [:]
    var loadingRunStepsKeys: Set<String> = []

    // Pre-computed O(1) feed projections & reactive revision tokens
    var cachedFeedRows: [AgentFeedRow] = []
    var masterAgentRowId: String? = nil
    var cachedTotalUnread: Int = 0
    var cachedTotalPending: Int = 0
    var cachedTotalRunning: Int = 0
    var dataVersion: Int = 0
    /// Fine-grained tracked version for `MasterAttentionProjector` memoization.
    var attentionStateVersion: Int = 0
    @ObservationIgnored var deviceDataSignalsById: [String: ObservationSignal] = [:]
    @ObservationIgnored var deviceAgentsSignalsById: [String: ObservationSignal] = [:]
    @ObservationIgnored var chatSignalsByKey: [String: ObservationSignal] = [:]
    @ObservationIgnored var sessionSignalsByKey: [String: ObservationSignal] = [:]
    @ObservationIgnored var agentTopicsSignalsByKey: [String: ObservationSignal] = [:]
    @ObservationIgnored var canonicalMainChatByAgentKey: [String: (chatId: String, isPrivate: Bool)] = [:]
    @ObservationIgnored var canonicalMainChatPopulated: Bool = false
    @ObservationIgnored var agentCanonicalChatSignalsByKey: [String: ObservationSignal] = [:]
    @ObservationIgnored var liveItemTextByKey: [String: LiveItemTextBox] = [:]
    @ObservationIgnored var liveTopicPreviewBySession: [String: LiveTopicPreviewBox] = [:]
    @ObservationIgnored var lastTopicPreviewUpdateAtBySession: [String: TimeInterval] = [:]
    @ObservationIgnored var timelineSnapshotTextDirtyKeys = Set<String>()
    @ObservationIgnored var dirtyOccludedChatKeys = Set<String>()
    @ObservationIgnored var dirtyOccludedAgentTopicsKeys = Set<String>()
    @ObservationIgnored var unreadTopicIdsByAgent: [String: Set<String>] = [:]
    @ObservationIgnored var unreadMainChatIdsByAgent: [String: Set<String>] = [:]
    @ObservationIgnored var activeWatchedSessionIdsByDevice: [String: Set<String>] = [:]
    @ObservationIgnored var agentUnreadSignalsByKey: [String: ObservationSignal] = [:]
    var draftVersion: Int = 0
    var draftDiscardToken: Int = 0
    var pendingSendVersion: Int = 0

    // Pending CLI / script decisions across connected admin hosts
    var scriptDecisionsByDevice: [String: [ScriptDecision]] = [:] {
        didSet { attentionStateVersion &+= 1 }
    }
    var busyScriptDecisionIds: Set<String> = []

    // Unified Master Floating Decision Stack session state (Scheme M1)
    var masterResolvedReceipts: [MasterResolvedReceipt] = []
    var masterSnoozedAutomations: [String: Date] = [:]
    var masterOptimisticDismissedIds: Set<String> = []

    private static let masterSnoozedDefaultsKey = "lever.masterSnoozedAutomations"

    private func loadPersistedMasterSnoozedAutomations() {
        guard let raw = UserDefaults.standard.dictionary(forKey: Self.masterSnoozedDefaultsKey) as? [String: TimeInterval] else {
            return
        }
        let now = Date()
        var loaded: [String: Date] = [:]
        for (key, ts) in raw {
            let date = Date(timeIntervalSince1970: ts)
            if date > now {
                loaded[key] = date
            }
        }
        masterSnoozedAutomations = loaded
        if loaded.count != raw.count {
            persistMasterSnoozedAutomations()
        }
    }

    private func persistMasterSnoozedAutomations() {
        let now = Date()
        var encoded: [String: TimeInterval] = [:]
        for (key, date) in masterSnoozedAutomations where date > now {
            encoded[key] = date.timeIntervalSince1970
        }
        if encoded.isEmpty {
            UserDefaults.standard.removeObject(forKey: Self.masterSnoozedDefaultsKey)
        } else {
            UserDefaults.standard.set(encoded, forKey: Self.masterSnoozedDefaultsKey)
        }
    }

    func recordMasterResolved(
        id: String,
        domain: MasterAttentionDomain,
        agentName: String,
        title: String,
        summary: String
    ) {
        let receipt = MasterResolvedReceipt(
            id: "\(id):\(Date().timeIntervalSince1970)",
            domain: domain,
            agentName: agentName,
            title: title,
            summary: summary,
            resolvedAt: Date()
        )
        masterResolvedReceipts.insert(receipt, at: 0)
        if masterResolvedReceipts.count > 40 {
            masterResolvedReceipts.removeLast(masterResolvedReceipts.count - 40)
        }
    }

    func snoozeMasterAutomation(deviceId: String, runId: String, until: Date) {
        snoozeMasterAutomations(deviceId: deviceId, runIds: [runId], until: until)
    }

    func snoozeMasterAutomations(deviceId: String, runIds: [String], until: Date) {
        guard !runIds.isEmpty else { return }
        var next = masterSnoozedAutomations
        for runId in runIds where !runId.isEmpty {
            next["\(deviceId):\(runId)"] = until
        }
        masterSnoozedAutomations = next
        persistMasterSnoozedAutomations()
    }

    func unsnoozeMasterAutomation(deviceId: String, runId: String) {
        unsnoozeMasterAutomations(deviceId: deviceId, runIds: [runId])
    }

    func unsnoozeMasterAutomations(deviceId: String, runIds: [String]) {
        guard !runIds.isEmpty else { return }
        var next = masterSnoozedAutomations
        var changed = false
        for runId in runIds where !runId.isEmpty {
            if next.removeValue(forKey: "\(deviceId):\(runId)") != nil {
                changed = true
            }
        }
        guard changed else { return }
        masterSnoozedAutomations = next
        persistMasterSnoozedAutomations()
    }

    func markMasterOptimisticDismissed(_ itemId: String) {
        masterOptimisticDismissedIds.insert(itemId)
    }

    func clearMasterOptimisticDismissed(_ itemId: String) {
        masterOptimisticDismissedIds.remove(itemId)
    }

    struct PendingScriptDecisionItem: Identifiable, Equatable {
        let deviceId: String
        let deviceName: String
        let readOnly: Bool
        let decision: ScriptDecision
        var id: String { "\(deviceId):\(decision.id)" }
    }

    struct PendingAttentionRequestItem: Identifiable, Equatable {
        let deviceId: String
        let deviceName: String
        let readOnly: Bool
        let canControl: Bool
        let canClarify: Bool
        let agentId: String
        let agentName: String
        let agentAvatar: String?
        let agentAvatarSpec: AvatarSpec?
        let chatId: String
        let isPrivate: Bool
        let sessionId: String
        let isTopicSession: Bool
        let topicTitle: String?
        let request: ArchiveRecord

        var id: String { "\(deviceId):\(request.id)" }
        var isQuestion: Bool { request.type == "question" || !(request.questions ?? []).isEmpty }
        var createdTimestamp: TimeInterval { LeverDate.timestamp(request.createdAt ?? request.updatedAt) }
    }

    @discardableResult
    func applyOverviewRequestUpdate(deviceId: String, record: ArchiveRecord) -> Bool {
        var list = overviewRequestsByDevice[deviceId] ?? []
        let previous = list
        if record.status == "pending" {
            if let idx = list.firstIndex(where: { $0.id == record.id }) {
                list[idx] = record
            } else {
                list.append(record)
            }
        } else {
            list.removeAll { $0.id == record.id }
        }
        guard list != previous else { return false }
        overviewRequestsByDevice[deviceId] = list
        return true
    }

    @discardableResult
    func removeOverviewRequests(deviceId: String, requestId: String? = nil, runId: String? = nil) -> Bool {
        guard var list = overviewRequestsByDevice[deviceId], !list.isEmpty else { return false }
        let before = list.count
        if let rid = runId, !rid.isEmpty {
            list.removeAll { $0.runId == rid }
        } else if let id = requestId, !id.isEmpty {
            list.removeAll { $0.id == id }
        }
        if list.count != before {
            overviewRequestsByDevice[deviceId] = list
            return true
        }
        return false
    }

    func pendingAttentionRequests(deviceIdFilter: String? = nil) -> [PendingAttentionRequestItem] {
        pendingAttentionRequests(includedDeviceIds: deviceIdFilter.map { Set([$0]) })
    }

    func deviceRttMs(for device: DeviceInfo) -> Int64? {
        if let liveEntry = deviceRttMsById[device.id] {
            return liveEntry
        }
        return device.rttMs
    }

    func pendingAttentionRequests(includedDeviceIds: Set<String>?) -> [PendingAttentionRequestItem] {
        let _ = dataVersion
        let _ = attentionStateVersion
        var out: [PendingAttentionRequestItem] = []
        var seen = Set<String>()

        for dev in hostDevices where dev.online {
            if let included = includedDeviceIds, !included.contains(dev.id) { continue }
            guard let pendingList = overviewRequestsByDevice[dev.id], !pendingList.isEmpty else { continue }

            let pendingIds = Set(pendingList.map(\.id))

            // The progress overview includes every visible pending request. Chat history
            // can confirm resolution, but an old page must never restore a removed request.
            var resolvedIds = Set<String>()
            let prefix = "\(dev.id)|"
            for (key, records) in chatRecordsByKey where key.hasPrefix(prefix) {
                for record in records where record.kind == "request" && record.status != "pending" && pendingIds.contains(record.id) {
                    resolvedIds.insert(record.id)
                }
                if resolvedIds.count == pendingIds.count { break }
            }
            if resolvedIds.count == pendingIds.count { continue }

            let indexRecords = mergedIndex(for: dev.id)
            var agentsById: [String: ArchiveRecord] = [:]
            var chatsById: [String: ArchiveRecord] = [:]
            var sessionsById: [String: ArchiveRecord] = [:]
            for rec in indexRecords {
                switch rec.kind {
                case "agent": agentsById[rec.id] = rec
                case "chat": chatsById[rec.id] = rec
                case "session": sessionsById[rec.id] = rec
                default: break
                }
            }

            let readOnly = dev.node?.readOnlyFs == true
            let canControl = !dev.draining && !readOnly
            let canClarify = canControl && hasNativeOwner(dev.id)

            for req in pendingList where !resolvedIds.contains(req.id) {
                let dedupeKey = "\(dev.id):\(req.id)"
                guard seen.insert(dedupeKey).inserted else { continue }

                let sessionId = req.sessionId ?? ""
                let session = sessionsById[sessionId]
                let chatId = req.chatId?.isEmpty == false ? req.chatId! : (session?.chatId ?? "")
                let chat = chatsById[chatId]
                let agentId = session?.agentId ?? chat?.agentId ?? ""
                let agent = agentsById[agentId]
                let isTopicSession = session?.type == "topic"
                let topicTitle = isTopicSession ? (session?.title?.isEmpty == false ? session?.title : L("未命名话题", "Untitled topic")) : nil

                out.append(PendingAttentionRequestItem(
                    deviceId: dev.id,
                    deviceName: dev.name.isEmpty ? dev.id : dev.name,
                    readOnly: readOnly,
                    canControl: canControl,
                    canClarify: canClarify,
                    agentId: agentId,
                    agentName: agent?.title?.isEmpty == false ? agent!.title! : (agentId.isEmpty ? "Agent" : agentId),
                    agentAvatar: agent?.avatar,
                    agentAvatarSpec: agent?.avatarSpec,
                    chatId: chatId,
                    isPrivate: session?.isPrivate ?? chat?.isPrivate ?? false,
                    sessionId: sessionId,
                    isTopicSession: isTopicSession,
                    topicTitle: topicTitle,
                    request: req
                ))
            }
        }

        out.sort { lhs, rhs in
            if lhs.createdTimestamp != rhs.createdTimestamp {
                if lhs.createdTimestamp == 0 { return false }
                if rhs.createdTimestamp == 0 { return true }
                return lhs.createdTimestamp < rhs.createdTimestamp
            }
            return lhs.id < rhs.id
        }
        return out
    }

    var pendingScriptDecisions: [PendingScriptDecisionItem] {
        var out: [PendingScriptDecisionItem] = []
        for dev in devices where dev.online {
            guard let list = scriptDecisionsByDevice[dev.id], !list.isEmpty else { continue }
            let ro = dev.node?.readOnlyFs == true
            for d in list where d.status == "pending" {
                out.append(PendingScriptDecisionItem(
                    deviceId: dev.id,
                    deviceName: dev.name,
                    readOnly: ro,
                    decision: d
                ))
            }
        }
        return out
    }

    func deviceDataSignal(for deviceId: String) -> ObservationSignal {
        if let existing = deviceDataSignalsById[deviceId] { return existing }
        let created = ObservationSignal()
        deviceDataSignalsById[deviceId] = created
        return created
    }

    func deviceAgentsSignal(for deviceId: String) -> ObservationSignal {
        if let existing = deviceAgentsSignalsById[deviceId] { return existing }
        let created = ObservationSignal()
        deviceAgentsSignalsById[deviceId] = created
        return created
    }

    func agentCanonicalChatSignal(for key: String) -> ObservationSignal {
        if let existing = agentCanonicalChatSignalsByKey[key] { return existing }
        let created = ObservationSignal()
        agentCanonicalChatSignalsByKey[key] = created
        return created
    }

    func chatSignal(for key: String) -> ObservationSignal {
        if let existing = chatSignalsByKey[key] { return existing }
        let created = ObservationSignal()
        chatSignalsByKey[key] = created
        return created
    }

    func sessionSignal(for chatKey: String, sessionId: String) -> ObservationSignal {
        let compound = "\(chatKey)|\(sessionId)"
        if let existing = sessionSignalsByKey[compound] { return existing }
        let created = ObservationSignal()
        sessionSignalsByKey[compound] = created
        return created
    }

    func agentTopicsSignal(for key: String) -> ObservationSignal {
        if let existing = agentTopicsSignalsByKey[key] { return existing }
        let created = ObservationSignal()
        agentTopicsSignalsByKey[key] = created
        return created
    }

    func agentUnreadSignal(for key: String) -> ObservationSignal {
        if let existing = agentUnreadSignalsByKey[key] { return existing }
        let created = ObservationSignal()
        agentUnreadSignalsByKey[key] = created
        return created
    }

    func flushOccludedChatSignalsIfNeeded(chatKey: String? = nil, agentTopicsKey: String? = nil) {
        if let chatKey, dirtyOccludedChatKeys.remove(chatKey) != nil {
            chatSignalsByKey[chatKey]?.bump()
        }
        if let agentTopicsKey, dirtyOccludedAgentTopicsKeys.remove(agentTopicsKey) != nil {
            agentTopicsSignalsByKey[agentTopicsKey]?.bump()
        }
    }

    /// Returns the live observable text box for a running item without mutating existing
    /// tracked properties inside SwiftUI `body`.
    func liveItemTextBox(runId: String, itemId: String, initialText: String) -> LiveItemTextBox {
        let key = "\(runId):\(itemId)"
        if let existing = liveItemTextByKey[key] { return existing }
        let created = LiveItemTextBox(initialText)
        liveItemTextByKey[key] = created
        return created
    }

    func updateLiveItemTextIfPresent(runId: String, itemId: String, text: String) {
        let key = "\(runId):\(itemId)"
        if let box = liveItemTextByKey[key] {
            if box.text != text {
                box.text = text
            }
        }
    }

    func syncLiveItemTextBoxes(for run: ArchiveRecord) {
        let runPrefix = "\(run.id):"
        if run.status != "running" && run.status != "starting" {
            for key in Array(liveItemTextByKey.keys) where key.hasPrefix(runPrefix) {
                liveItemTextByKey.removeValue(forKey: key)
            }
            return
        }
        let items = run.items ?? []
        var activeKeys = Set<String>()
        for item in items where item.streamsText {
            let key = "\(run.id):\(item.id)"
            activeKeys.insert(key)
            if let box = liveItemTextByKey[key] {
                let next = item.text ?? ""
                if box.text != next {
                    box.text = next
                }
            }
        }
        for key in Array(liveItemTextByKey.keys) where key.hasPrefix(runPrefix) && !activeKeys.contains(key) {
            liveItemTextByKey.removeValue(forKey: key)
        }
    }

    func liveTopicPreviewBox(
        deviceId: String,
        sessionId: String,
        initialText: String,
        isUser: Bool,
        itemKey: String
    ) -> LiveTopicPreviewBox {
        let sKey = "\(deviceId):\(sessionId)"
        if let existing = liveTopicPreviewBySession[sKey] {
            return existing
        }
        let created = LiveTopicPreviewBox(text: initialText, isUser: isUser, itemKey: itemKey)
        liveTopicPreviewBySession[sKey] = created
        return created
    }

    func updateLiveTopicPreview(deviceId: String, sessionId: String, itemKey: String, rawText: String, isUser: Bool, force: Bool = false) {
        let sKey = "\(deviceId):\(sessionId)"
        let now = Date().timeIntervalSinceReferenceDate
        if !force, let last = lastTopicPreviewUpdateAtBySession[sKey], now - last < 0.25 {
            return
        }
        lastTopicPreviewUpdateAtBySession[sKey] = now
        let cleaned = stripMarkdownPreview(rawText)
        let preview = cleaned.isEmpty ? "…" : cleaned
        if let existing = liveTopicPreviewBySession[sKey] {
            if existing.text != preview { existing.text = preview }
            if existing.isUser != isUser { existing.isUser = isUser }
            if existing.itemKey != itemKey { existing.itemKey = itemKey }
        } else {
            liveTopicPreviewBySession[sKey] = LiveTopicPreviewBox(text: preview, isUser: isUser, itemKey: itemKey)
        }
    }

    func clearLiveTopicPreview(deviceId: String, sessionId: String) {
        let sKey = "\(deviceId):\(sessionId)"
        liveTopicPreviewBySession.removeValue(forKey: sKey)
        lastTopicPreviewUpdateAtBySession.removeValue(forKey: sKey)
    }

    func notifyLiveTextActivity(chatKey: String, sessionId: String?) {
        let agentKey: String?
        if let parsed = parseChatKey(chatKey),
           let aid = agentIdForChat(deviceId: parsed.deviceId, chatId: parsed.chatId) {
            agentKey = "\(parsed.deviceId)|all|\(aid)"
        } else {
            agentKey = nil
        }
        TimelineLiveActivityNotifier.shared.notify(chatKey: chatKey, sessionId: sessionId, agentKey: agentKey)
    }

    /// Resolves the concatenated visible assistant text for a run lazily (e.g. on long-press edit menu),
    /// so completed earlier text items in a streaming turn don't invalidate on every streamed token.
    func resolveFullTurnAssistantText(deviceId: String?, chatId: String?, runId: String) -> String? {
        guard let deviceId, !deviceId.isEmpty, let chatId, !chatId.isEmpty else { return nil }
        for isPrivate in [false, true] {
            let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            if let run = chatRecordsByKey[key]?.first(where: { $0.kind == "run" && $0.id == runId }) {
                let sourceItems = run.status == "completed"
                    ? RunResponseBreakdown.visibleContentItems(for: run)
                    : (run.items ?? [])
                var parts: [String] = []
                for item in sourceItems where item.kind == "text" {
                    let raw = liveItemTextByKey["\(runId):\(item.id)"]?.text ?? item.displayText
                    if raw.hasNonWhitespace {
                        parts.append(raw)
                    }
                }
                guard parts.count > 1 else { return nil }
                return parts.joined(separator: "\n\n")
            }
        }
        return nil
    }

    /// Mutates a chat's record array in-place without triggering a Copy-on-Write array clone.
    @discardableResult
    func mutateChatRecords<R>(forKey key: String, _ body: (inout [ArchiveRecord]) -> R) -> R? {
        guard chatRecordsByKey[key] != nil else { return nil }
        return body(&chatRecordsByKey[key]!)
    }

    // Ephemeral in-memory optimistic outgoing sends (never persisted to SQLite)
    @ObservationIgnored var pendingSends: [PendingSend] = []
    @ObservationIgnored var stableViewIDByCanonicalID: [String: String] = [:]
    @ObservationIgnored var stableViewIDOrder: [String] = []
    @ObservationIgnored var savedScrollStateByKey: [String: SavedTimelineScrollState] = [:]

    // Bidirectional read-state, cleared-state, and Composer metadata (providers, favorites, skills)
    var localReadCursors: [String: Int64] = [:]
    var localClearedCursors: [String: Int64] = [:] // >0 cleared up to seq; 0 explicitly restored
    var sessionRecapsByKey: [String: SessionRecap] = [:]
    var localClearedRestoreBase: [String: Int64] = [:] // server cleared seq observed when user explicitly restored (local == 0)
    var localManualUnreadClears: [String: Int64] = [:] // "\(deviceId):\(sessionId)" -> cleared manualUnreadSequence awaiting Host confirmation
    var localTopicPinOverrides: [String: LocalPinOverride] = [:] // "\(deviceId):\(topicId)" -> optimistic / offline pin state
    @ObservationIgnored var pendingReadSyncByDevice: [String: [String: Int64]] = [:]
    @ObservationIgnored var pendingClearSyncByDevice: [String: [String: Int64]] = [:]
    @ObservationIgnored var pendingPinSyncByDevice: [String: [String: Int64]] = [:]
    @ObservationIgnored var clearReconcileBackoffByKey: [String: Date] = [:]
    @ObservationIgnored var readReconcileBackoffByKey: [String: Date] = [:]
    @ObservationIgnored var pinReconcileBackoffByKey: [String: Date] = [:]
    @ObservationIgnored var realtimeSessionMutationSeq: UInt64 = 0
    @ObservationIgnored var realtimeSessionMutationsByKey: [String: RealtimeSessionMutation] = [:]
    @ObservationIgnored var localIndexOverlayMutationsByKey: [String: LocalIndexOverlayMutation] = [:]
    @ObservationIgnored var localLiveRunMutationsByKey: [String: LocalLiveRunMutation] = [:]
    @ObservationIgnored var mainChatNeedsRefreshByKey = Set<String>()
    @ObservationIgnored var failedSendCommandIds: [String: String] = [:]
    var pinnedAgentKeys: [String] = []
    var hiddenAgentKeys: [String] = []
    var excludedFeedDeviceIds: Set<String> = []
    var worksDeviceFilter: String? = nil {
        didSet {
            guard oldValue != worksDeviceFilter else { return }
            if let value = worksDeviceFilter, !value.isEmpty {
                UserDefaults.standard.set(value, forKey: "lever.worksDeviceFilter")
            } else {
                UserDefaults.standard.removeObject(forKey: "lever.worksDeviceFilter")
            }
        }
    }
    var automationsDeviceFilter: String? = nil {
        didSet {
            guard oldValue != automationsDeviceFilter else { return }
            if let value = automationsDeviceFilter, !value.isEmpty {
                UserDefaults.standard.set(value, forKey: "lever.automationsDeviceFilter")
            } else {
                UserDefaults.standard.removeObject(forKey: "lever.automationsDeviceFilter")
            }
        }
    }
    var manualAgentOrder: [String] = []
    var providersByDevice: [String: [ProviderCatalog]] = [:]
    var skillsByScopeKey: [String: [MessageReference]] = [:]
    var starredModelsByDevice: [String: [String: [String]]] = [:]
    static let newChatDraftSentinel = "__new_chat_draft__"

    var rememberedSelectionsByAgent: [String: RememberedModelSelection] = [:]
    var rememberedSelectionsBySession: [String: RememberedSessionSelection] = [:]
    var lastExitedChatByAgent: [String: String] = [:] // "\(deviceId):\(agentId)" -> chatId or newChatDraftSentinel

    @ObservationIgnored var liveRunsByDevice: [String: [ArchiveRecord]] = [:]
    @ObservationIgnored var trackedActiveRunsByKey: [String: TrackedRunMeta] = [:]
    @ObservationIgnored var recentTerminalRuns: [RecentTerminalRun] = []
    @ObservationIgnored var onWorksRefreshRequested: ((Bool) -> Void)?
    @ObservationIgnored weak var worksStore: WorksStore?
    @ObservationIgnored var activities: LiveActivityCoordinator { .shared }
    @ObservationIgnored private var pendingActivityLink: URL?
    @ObservationIgnored private var pendingPushPayload: String?

    var pushTargets: PushTargets = PushTargets()
    var directPeerEndpoints: [String: DirectPeerEndpoint] = [:]
    var cloudStatus: MobileCloudStatus? = nil
    var showDeviceEndorsementSheet: Bool = false
    var selectedEndorsementDeviceId: String? = nil
    var relayConfigStatus: MobileRelayConfigStatus? = nil
    var isNetworkSatisfied: Bool = true
    var liveActivityDiagnostics: LiveActivityDiagnostics = LiveActivityCoordinator.shared.diagnostics

    var liveActivityMode: LiveActivityMode = .always {
        didSet {
            guard oldValue != liveActivityMode else { return }
            UserDefaults.standard.set(liveActivityMode.rawValue, forKey: "lever.liveActivityMode")
            UserDefaults.standard.set(liveActivityMode != .off, forKey: "lever.lockScreenProgress")
            updateLiveActivity()
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var notifyRequests: Bool = true {
        didSet {
            guard oldValue != notifyRequests else { return }
            UserDefaults.standard.set(notifyRequests, forKey: "lever.notifyRequests")
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var notifyAlerts: Bool = true {
        didSet {
            guard oldValue != notifyAlerts else { return }
            UserDefaults.standard.set(notifyAlerts, forKey: "lever.notifyAlerts")
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var notifyResults: Bool = true {
        didSet {
            guard oldValue != notifyResults else { return }
            UserDefaults.standard.set(notifyResults, forKey: "lever.notifyResults")
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var notifyFailures: Bool = true {
        didSet {
            guard oldValue != notifyFailures else { return }
            UserDefaults.standard.set(notifyFailures, forKey: "lever.notifyFailures")
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var liveActivitySilence: Bool = false {
        didSet {
            guard oldValue != liveActivitySilence else { return }
            UserDefaults.standard.set(liveActivitySilence, forKey: "lever.liveActivitySilence")
            if !isApplyingRemotePushSettings {
                Task { await syncPushPreferences() }
            }
        }
    }
    var pushDisplayMode: PushDisplayMode = LeverPushCrypto.readDisplayMode() {
        didSet {
            guard oldValue != pushDisplayMode else { return }
            LeverPushCrypto.writeDisplayMode(pushDisplayMode)
        }
    }
    var deadlineRemindersEnabled: Bool = true {
        didSet {
            UserDefaults.standard.set(deadlineRemindersEnabled, forKey: "lever.deadlineRemindersEnabled")
        }
    }

    var systemNotificationStatus: UNAuthorizationStatus = .notDetermined
    var systemLiveActivitiesEnabled: Bool = ActivityAuthorizationInfo().areActivitiesEnabled
    var pushErrorMessage: String? = nil
    var pushRegistrationFailed: Bool = false
    var isRetryingPushRegistration: Bool = false
    var isTestingPush: Bool = false
    var pendingTabSelection: String? = nil
    var pendingWorksTaskRoute: PendingWorksTaskRoute? = nil
    var pendingMasterQuote: MessageQuote? = nil
    @ObservationIgnored private var isApplyingRemotePushSettings = false
    @ObservationIgnored private var lastAppliedBadgeCount: Int = -1
    @ObservationIgnored private var lastAPNsDeviceTokenHex: String? = nil

    // UI Preferences
    var isBootstrapping = true
    var isSyncing = false
    var isForegroundSyncing = false
    var showForegroundSyncIndicator = false
    var pushCompletionHints: [PushCompletionHint] = []
    var highlightedNoticeId: String? = nil
    var isPairing = false
    enum BannerTone: Sendable, Equatable {
        case standard
        case info
        case error
    }

    var lastSyncAt: Date?
    var lastSyncBanner: String?
    var lastSyncBannerTone: BannerTone = .standard
    var lastSyncBannerActionLabel: String?
    @ObservationIgnored private var bannerActionHandler: (() -> Void)?
    @ObservationIgnored private var seenScriptNotificationIDs: Set<String> = []
    @ObservationIgnored private var seenScriptNotificationOrder: [String] = []
    var errorMessage: String?
    var pendingPairLink: String?
    var pendingNavigationRoute: ChatRoute?
    var pendingShareBatch: SharedInboxBatch?
    var pendingSharedIntake: PendingSharedIntake?
    @ObservationIgnored var pendingShareBatchId: String?
    var lastSharedAgentKey: String? = UserDefaults.standard.string(forKey: "lever.lastSharedAgentKey") {
        didSet {
            if let key = lastSharedAgentKey, !key.isEmpty {
                UserDefaults.standard.set(key, forKey: "lever.lastSharedAgentKey")
            } else {
                UserDefaults.standard.removeObject(forKey: "lever.lastSharedAgentKey")
            }
        }
    }
    @ObservationIgnored var currentActiveChatKey: String?
    var activeChatKey: String? {
        didSet {
            currentActiveChatKey = activeChatKey
            if oldValue != activeChatKey {
                syncActiveChatWatch()
            }
        }
    }
    var activeAgentTopicsKey: String?
    var activeTopicId: String?

    var silenceWhenDesktopActive: Bool = true {
        didSet { UserDefaults.standard.set(silenceWhenDesktopActive, forKey: "lever.silenceWhenDesktopActive") }
    }
    var homeTopicsExpanded: Bool = true {
        didSet { UserDefaults.standard.set(homeTopicsExpanded, forKey: "lever.homeTopicsExpanded") }
    }
    var foldClearedTopics: Bool = false {
        didSet { UserDefaults.standard.set(foldClearedTopics, forKey: "lever.foldClearedTopics") }
    }
    var themePreference: AppThemePreference = .system {
        didSet { UserDefaults.standard.set(themePreference.rawValue, forKey: "lever.theme") }
    }
    var languagePreference: AppLanguagePreference = AppLocalization.shared.preference {
        didSet {
            guard oldValue != languagePreference else { return }
            AppLocalization.shared.preference = languagePreference
            Task { @MainActor [weak self] in
                await self?.handleLocaleDidChange()
            }
        }
    }
    var localeSyncVersion: Int = 0 {
        didSet { attentionStateVersion &+= 1 }
    }
    var agentSortPreference: AgentSortPreference = .recent {
        didSet {
            guard oldValue != agentSortPreference else { return }
            UserDefaults.standard.set(agentSortPreference.rawValue, forKey: "lever.agentSort")
            if agentSortPreference == .manual {
                seedManualOrderIfNeeded()
            }
            if !isBatchingSortUpdate {
                invalidateAllProjections()
            }
        }
    }
    var prioritizePendingApprovals: Bool = true {
        didSet {
            guard oldValue != prioritizePendingApprovals else { return }
            UserDefaults.standard.set(prioritizePendingApprovals, forKey: "lever.prioritizePendingApprovals")
            if !isBatchingSortUpdate {
                invalidateAllProjections()
            }
        }
    }
    var topicSortPreference: TopicSortPreference = .createdAsc {
        didSet {
            guard oldValue != topicSortPreference else { return }
            UserDefaults.standard.set(topicSortPreference.rawValue, forKey: "lever.topicSort")
            if !isBatchingSortUpdate {
                invalidateAllProjections()
            }
        }
    }
    @ObservationIgnored var isBatchingSortUpdate = false

    @ObservationIgnored let pageSize = 15
    @ObservationIgnored let bridge = LeverBridge.shared
    @ObservationIgnored let db = AppDatabase.shared
    @ObservationIgnored var media = LeverImagePipeline()
    @ObservationIgnored var eventTask: Task<Void, Never>?
    @ObservationIgnored var pollTask: Task<Void, Never>?
    @ObservationIgnored private var bannerTask: Task<Void, Never>?
    @ObservationIgnored var refreshDebounceTask: Task<Void, Never>?
    @ObservationIgnored var workspaceRevision = 0
    @ObservationIgnored var inFlightRefresh = false
    @ObservationIgnored var inFlightRefreshTask: Task<Void, Never>?
    @ObservationIgnored var pendingRefresh = false
    @ObservationIgnored var pendingRefreshSilent = true
    @ObservationIgnored var pendingRefreshForceReconnect = false
    @ObservationIgnored private var sceneLifecycleTask: Task<Void, Never>?
    @ObservationIgnored private var networkChangeTask: Task<Void, Never>?
    @ObservationIgnored private var pushSyncTask: Task<Void, Never>?
    @ObservationIgnored var isSceneActive = true
    @ObservationIgnored private var backgroundedAt: Date?
    @ObservationIgnored private var isInitialBootstrapSyncInFlight = false
    @ObservationIgnored private var lastBootstrapCompletedAt: Date?
    @ObservationIgnored private var pendingNetworkChangeOnForeground = false
    @ObservationIgnored var foregroundSyncGeneration: Int = 0
    @ObservationIgnored var foregroundSyncRevealTask: Task<Void, Never>?
    @ObservationIgnored var pushHintExpiryTask: Task<Void, Never>?
    @ObservationIgnored var chatSyncRevealTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var topicSyncRevealTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var postResumeSyncedConversationKeys = Set<String>()
    @ObservationIgnored var lastReconnectPreparedAt: Date?
    @ObservationIgnored var coalescedRefreshFirstAt: Date?
    @ObservationIgnored var chatRefreshGeneration: [String: Int] = [:]
    @ObservationIgnored var pendingLiveProgressByKey: [String: PeerLiveProgressEnvelope] = [:]
    @ObservationIgnored var liveProgressFlushTask: Task<Void, Never>?
    @ObservationIgnored var delegationRefreshTaskByKey: [String: Task<Void, Never>] = [:]
    struct IndexSyncResult: Sendable {
        let changed: Bool
        let indexChanged: Bool
        let overlayChanged: Bool
        let agentsChanged: Bool
        let affectedChatIds: Set<String>?
        let feedNeedsRebuild: Bool
        let liveActivityRelevant: Bool
        let succeeded: Bool

        static let failed = IndexSyncResult(
            changed: false,
            indexChanged: false,
            overlayChanged: false,
            agentsChanged: false,
            affectedChatIds: nil,
            feedNeedsRebuild: false,
            liveActivityRelevant: false,
            succeeded: false
        )
    }

    /// Per-device `@MainActor` serializer for `syncDeviceIndex` with single-slot follow-up coalescing.
    /// Guarantees at most one `performDeviceIndexSync` runs at a time per device, never spins on a
    /// completed `Task`, and coalesces bursts of concurrent requests into one follow-up pass.
    @MainActor
    final class DeviceIndexSyncQueue {
        private var isRunning = false
        private var activeTask: Task<Void, Never>?
        private var currentWaiters: [CheckedContinuation<IndexSyncResult, Never>] = []
        private var nextSpacePath: String = ""
        private var nextForceFull = false
        private var nextRevision: Int = 0
        private var nextWaiters: [CheckedContinuation<IndexSyncResult, Never>] = []

        var isIdle: Bool {
            !isRunning && currentWaiters.isEmpty && nextWaiters.isEmpty
        }

        func cancel() {
            activeTask?.cancel()
            activeTask = nil
            let current = currentWaiters
            currentWaiters.removeAll()
            for waiter in current {
                waiter.resume(returning: .failed)
            }
            let queued = nextWaiters
            nextWaiters.removeAll()
            nextForceFull = false
            for waiter in queued {
                waiter.resume(returning: .failed)
            }
        }

        func enqueue(
            spacePath: String,
            forceFull: Bool,
            revision: Int,
            perform: @escaping @MainActor (String, Bool, Int) async -> IndexSyncResult,
            onIdle: @escaping @MainActor () -> Void
        ) async -> IndexSyncResult {
            if isRunning {
                nextSpacePath = spacePath
                nextForceFull = nextForceFull || forceFull
                nextRevision = revision
                return await withCheckedContinuation { continuation in
                    nextWaiters.append(continuation)
                }
            }
            isRunning = true
            return await withCheckedContinuation { firstContinuation in
                currentWaiters = [firstContinuation]
                activeTask = Task { @MainActor in
                    var currentSpacePath = spacePath
                    var currentForceFull = forceFull
                    var currentRevision = revision

                    defer {
                        self.isRunning = false
                        self.activeTask = nil
                        let leftoverCurrent = self.currentWaiters
                        self.currentWaiters.removeAll()
                        for waiter in leftoverCurrent {
                            waiter.resume(returning: .failed)
                        }
                        let leftoverNext = self.nextWaiters
                        self.nextWaiters.removeAll()
                        self.nextForceFull = false
                        for waiter in leftoverNext {
                            waiter.resume(returning: .failed)
                        }
                        onIdle()
                    }

                    while !Task.isCancelled {
                        let result = await perform(currentSpacePath, currentForceFull, currentRevision)
                        let finishedWaiters = self.currentWaiters
                        self.currentWaiters.removeAll()
                        for waiter in finishedWaiters {
                            waiter.resume(returning: result)
                        }

                        guard !Task.isCancelled, !self.nextWaiters.isEmpty else {
                            break
                        }
                        currentSpacePath = self.nextSpacePath
                        currentForceFull = self.nextForceFull
                        currentRevision = self.nextRevision
                        self.currentWaiters = self.nextWaiters
                        self.nextWaiters.removeAll()
                        self.nextForceFull = false
                    }
                }
            }
        }
    }

    @ObservationIgnored var targetedIndexSyncTaskByDevice: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var deviceIndexSyncQueuesByDevice: [String: DeviceIndexSyncQueue] = [:]
    @ObservationIgnored var targetedChatRefreshTaskByKey: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var targetedAgentTopicsRefreshTaskByKey: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var inFlightAgentTopicsTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var activeWatchedChatTarget: (deviceId: String, chatId: String)?
    @ObservationIgnored var loadedTailKeys = Set<String>()
    @ObservationIgnored var hydratedMainChatKeys = Set<String>()
    @ObservationIgnored var hydratedTopicKeys = Set<String>()
    @ObservationIgnored var prefetchedTopicSignatureByKey: [String: String] = [:]
    @ObservationIgnored var prefetchedChatSignatureByKey: [String: String] = [:]
    @ObservationIgnored var chatTopicPrefetchTask: Task<Void, Never>?
    @ObservationIgnored var chatTopicPrefetchTargetChatKey: String?
    @ObservationIgnored var feedPreloadTask: Task<Void, Never>?
    @ObservationIgnored var feedPreloadDelayTask: Task<Void, Never>?
    @ObservationIgnored var feedDiskHydrationTask: Task<Void, Never>?
    @ObservationIgnored var drawerPrewarmTask: Task<Void, Never>?
    @ObservationIgnored var inFlightChatRefreshTasks: [String: (id: UUID, task: Task<Bool, Never>, isBackground: Bool)] = [:]
    @ObservationIgnored var inFlightTopicRefreshTasks: [String: (id: UUID, task: Task<Bool, Never>, isBackground: Bool)] = [:]
    @ObservationIgnored var inFlightTopicDiskHydrationTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var inFlightChatHydrationTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var selectionSyncTasksByAgent: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var topicPinSyncTasksByKey: [String: Task<Void, Never>] = [:]
    @ObservationIgnored var lastTopicPinTimestamp: Int64 = 0
    @ObservationIgnored var composerDrafts: [String: ComposerDraft] = [:]
    @ObservationIgnored var draftSaveTask: Task<Void, Never>?
    @ObservationIgnored var draftProjectionTask: Task<Void, Never>?
    @ObservationIgnored var feedProjectionRebuildTask: Task<Void, Never>?
    @ObservationIgnored var recentWarmupTask: Task<Void, Never>?
    @ObservationIgnored var draftDiskDirty = false
    @ObservationIgnored var draftProjectionsDirty = false
    @ObservationIgnored var draftTimelineDirtyChatKeys = Set<String>()

    // Internal memoization caches invalidated only on actual data mutation
    @ObservationIgnored var agentRecordCache: [String: ArchiveRecord] = [:]
    @ObservationIgnored var sessionRecordCache: [String: ArchiveRecord] = [:]
    @ObservationIgnored var timelineSnapshotCache: [String: TimelineSnapshot] = [:]
    @ObservationIgnored var agentTopicsSnapshotCache: [String: AgentTopicsSnapshot] = [:]
    @ObservationIgnored var drawerDataCache: [String: AgentDrawerData] = [:]
    @ObservationIgnored var recentConversationsCache: [RecentConversationItem]? = nil

    init() {
        if let raw = UserDefaults.standard.string(forKey: "lever.theme"),
           let pref = AppThemePreference(rawValue: raw) {
            themePreference = pref
        }
        if UserDefaults.standard.object(forKey: "lever.silenceWhenDesktopActive") != nil {
            silenceWhenDesktopActive = UserDefaults.standard.bool(forKey: "lever.silenceWhenDesktopActive")
        }
        if UserDefaults.standard.object(forKey: "lever.homeTopicsExpanded") != nil {
            homeTopicsExpanded = UserDefaults.standard.bool(forKey: "lever.homeTopicsExpanded")
        }
        if UserDefaults.standard.object(forKey: "lever.foldClearedTopics") != nil {
            foldClearedTopics = UserDefaults.standard.bool(forKey: "lever.foldClearedTopics")
        }
        if let rawSort = UserDefaults.standard.string(forKey: "lever.agentSort"),
           let sortPref = AgentSortPreference(rawValue: rawSort) {
            agentSortPreference = sortPref
        }
        if UserDefaults.standard.object(forKey: "lever.prioritizePendingApprovals") != nil {
            prioritizePendingApprovals = UserDefaults.standard.bool(forKey: "lever.prioritizePendingApprovals")
        }
        if let rawTopicSort = UserDefaults.standard.string(forKey: "lever.topicSort"),
           let topicSortPref = TopicSortPreference(rawValue: rawTopicSort) {
            topicSortPreference = topicSortPref
        }
        pinnedAgentKeys = UserDefaults.standard.stringArray(forKey: "lever.pinnedAgents") ?? []
        hiddenAgentKeys = UserDefaults.standard.stringArray(forKey: "lever.hiddenAgents") ?? []
        excludedFeedDeviceIds = Set(UserDefaults.standard.stringArray(forKey: "lever.excludedFeedDevices") ?? [])
        worksDeviceFilter = UserDefaults.standard.string(forKey: "lever.worksDeviceFilter")
        automationsDeviceFilter = UserDefaults.standard.string(forKey: "lever.automationsDeviceFilter")
        manualAgentOrder = UserDefaults.standard.stringArray(forKey: "lever.manualAgentOrder") ?? []
        loadPersistedMasterSnoozedAutomations()

        if let rawMode = UserDefaults.standard.string(forKey: "lever.liveActivityMode"),
           let parsedMode = LiveActivityMode(rawValue: rawMode) {
            liveActivityMode = parsedMode
        } else if UserDefaults.standard.object(forKey: "lever.lockScreenProgress") != nil {
            liveActivityMode = UserDefaults.standard.bool(forKey: "lever.lockScreenProgress") ? .always : .off
        } else {
            liveActivityMode = .always
        }
        if UserDefaults.standard.object(forKey: "lever.notifyRequests") != nil {
            notifyRequests = UserDefaults.standard.bool(forKey: "lever.notifyRequests")
        }
        if UserDefaults.standard.object(forKey: "lever.notifyAlerts") != nil {
            notifyAlerts = UserDefaults.standard.bool(forKey: "lever.notifyAlerts")
        }
        if UserDefaults.standard.object(forKey: "lever.notifyResults") != nil {
            notifyResults = UserDefaults.standard.bool(forKey: "lever.notifyResults")
        }
        if UserDefaults.standard.object(forKey: "lever.notifyFailures") != nil {
            notifyFailures = UserDefaults.standard.bool(forKey: "lever.notifyFailures")
        }
        if UserDefaults.standard.object(forKey: "lever.liveActivitySilence") != nil {
            liveActivitySilence = UserDefaults.standard.bool(forKey: "lever.liveActivitySilence")
        }
        if UserDefaults.standard.object(forKey: "lever.deadlineRemindersEnabled") != nil {
            deadlineRemindersEnabled = UserDefaults.standard.bool(forKey: "lever.deadlineRemindersEnabled")
        }
        if let rawTargets = UserDefaults.standard.data(forKey: "lever.pushTargets"),
           let decoded = try? JSONDecoder().decode(PushTargets.self, from: rawTargets) {
            pushTargets = decoded
        }
        LiveActivityCoordinator.shared.store = self
        LiveActivityCoordinator.shared.onDiagnosticsChanged = { [weak self] diag in
            self?.liveActivityDiagnostics = diag
        }
    }

    static let demoPairLink = "leverdevice://pair?demo=1"

    var isPaired: Bool { coreStatus.paired }
    var isDemoMode: Bool { coreStatus.demo == true }

    var activeSpace: SpaceInfo? {
        account?.spaces.first
    }

    var spacePath: String? {
        guard let space = activeSpace else { return nil }
        return "/api/spaces/\(space.id)"
    }

    var hostDevices: [DeviceInfo] {
        devices.filter { $0.role != "controller" && !$0.revoked }
    }

    func isDirectPeer(_ deviceId: String) -> Bool {
        coreStatus.directPeerIds?.contains(deviceId) == true
    }

    func isCloudOrRelayPeer(_ device: DeviceInfo) -> Bool {
        if device.cloudManaged == true || device.accessMode == "cloud" || device.accessMode == "standalone_relay" {
            return true
        }
        if coreStatus.cloudPeerIds?.contains(device.id) == true {
            return true
        }
        if let ep = directPeerEndpoints[device.id],
           ep.cloudManaged == true || ep.accessMode == "cloud" || ep.accessMode == "standalone_relay" {
            return true
        }
        if cloudStatus?.signedIn == true && coreStatus.lanOnlyPeerIds?.contains(device.id) != true {
            return true
        }
        if relayConfigStatus?.enabled == true && coreStatus.lanOnlyPeerIds?.contains(device.id) != true {
            return true
        }
        return false
    }

    func isLANOnlyPeer(_ device: DeviceInfo) -> Bool {
        isDirectPeer(device.id) && !isCloudOrRelayPeer(device)
    }

    func effectiveDisconnectStage(for device: DeviceInfo) -> String {
        if device.online { return "" }
        if !isNetworkSatisfied { return "local_offline" }
        let isCloudOrRelay = isCloudOrRelayPeer(device)
        if isCloudOrRelay && cloudStatus?.sessionExpired == true {
            return "cloud_auth_expired"
        }
        if let stage = device.disconnectStage?.trimmingCharacters(in: .whitespacesAndNewlines), !stage.isEmpty {
            return stage
        }
        if let epStage = directPeerEndpoints[device.id]?.disconnectStage?.trimmingCharacters(in: .whitespacesAndNewlines), !epStage.isEmpty {
            return epStage
        }
        return isCloudOrRelay ? "relay_unreachable" : "lan_unreachable"
    }

    func conciseOfflineLabel(for device: DeviceInfo) -> String {
        switch effectiveDisconnectStage(for: device) {
        case "local_offline":
            return L("本机无网络", "No Internet")
        case "cloud_auth_expired":
            return L("登录已过期", "Sign-In Expired")
        case "cloud_unreachable":
            return L("云端服务异常", "Cloud Unreachable")
        case "relay_timeout":
            return L("连接超时", "Connection Timed Out")
        case "relay_unreachable":
            return L("中继已断开", "Relay Disconnected")
        case "host_offline":
            return L("目标电脑离线", "Computer Offline")
        case "revoked", "denied":
            return L("授权已撤销", "Access Revoked")
        default:
            return isCloudOrRelayPeer(device) ? L("连接中断", "Disconnected") : L("局域网未连接", "LAN Disconnected")
        }
    }

    var firstOfflineDirectDevice: DeviceInfo? {
        hostDevices.first { !$0.online && (isDirectPeer($0.id) || isCloudOrRelayPeer($0)) }
    }

    var anyDesktopActive: Bool {
        hostDevices.contains(where: \.isDesktopActive)
    }

    var connectionSummary: String {
        if !isPaired { return L("未配对", "Not Paired") }
        if isDemoMode { return L("演示模式", "Demo Mode") }
        let hosts = hostDevices
        let onlineHosts = hosts.filter(\.online)
        if onlineHosts.isEmpty {
            return L("离线缓存", "Offline Cache")
        }
        let routes = Set(
            onlineHosts
                .compactMap { $0.route?.trimmingCharacters(in: .whitespacesAndNewlines) }
                .filter { !$0.isEmpty }
        )
        if routes.contains("relay") && !routes.contains("lan") {
            return L("盲中继", "Blind Relay")
        }
        if routes.contains("lan") && !routes.contains("relay") {
            return L("LAN 直连", "LAN Direct")
        }
        return L("已同步", "Synced")
    }

    // O(1) aliases to pre-computed feed state
    var allAgentFeedRows: [AgentFeedRow] { cachedFeedRows }
    var totalUnreadSessions: Int { cachedTotalUnread }
    var totalPendingApprovals: Int { cachedTotalPending }
    var totalRunningAgents: Int { cachedTotalRunning }

    // MARK: - Localization Sync

    func syncCoreLocale(syncPush: Bool? = nil) async {
        struct LocalePayload: Encodable {
            let locale: String
            let syncPush: Bool?
        }
        try? await bridge.requestVoid(
            "POST",
            path: "/native/locale",
            body: LocalePayload(locale: AppLocalization.shared.languageTag, syncPush: syncPush)
        )
    }

    func handleLocaleDidChange() async {
        let wasDemo = isDemoMode
        if wasDemo {
            db.clearAll()
            indexByDevice = [:]
            syncCursorByDevice = [:]
            chatRecordsByKey = [:]
            feedPreloadDelayTask?.cancel()
        feedPreloadDelayTask = nil
        loadedTailKeys.removeAll()
            hydratedMainChatKeys.removeAll()
            hydratedTopicKeys.removeAll()
            prefetchedChatSignatureByKey.removeAll()
            prefetchedTopicSignatureByKey.removeAll()
            runStepsByKey = [:]
            usageOverviewByDevice = [:]
            usageLastFetchedAt = [:]
            UserDefaults.standard.set(AppLocalization.shared.languageTag, forKey: "lever.lastDemoLocale")
        }
        invalidateAllProjections()
        await syncCoreLocale(syncPush: true)
        UserDefaults.standard.set(AppLocalization.shared.languageTag, forKey: "lever.lastSyncedPushLocale")
        if isPaired {
            if wasDemo {
                await refreshAll(silent: true)
            }
            updateLiveActivity()
        }
        WidgetCenter.shared.reloadAllTimelines()
        localeSyncVersion &+= 1
    }

    // MARK: - Lifecycle

    private func installProtectedDataObserverIfNeeded() {
        guard protectedDataObserver == nil else { return }
        protectedDataObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.protectedDataDidBecomeAvailableNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            Task { @MainActor [weak self] in
                guard let self, self.credentialStorageError != nil else { return }
                await self.retryCredentialStorageBootstrap()
            }
        }
    }

    func retryCredentialStorageBootstrap() async {
        guard !isRetryingCredentialStorage else { return }
        isRetryingCredentialStorage = true
        defer { isRetryingCredentialStorage = false }
        await bootstrap()
    }

    func resetCorruptedLocalCredentials() async {
        guard !isRetryingCredentialStorage else { return }
        isRetryingCredentialStorage = true
        defer { isRetryingCredentialStorage = false }
        KeychainStore.shared.resetAll()
        await bridge.clearSecretCache()
        db.clearAll()
        credentialStorageError = nil
        coreStatus = CoreStatus(
            paired: false, direct: nil, hostName: nil, hostPlatform: nil,
            origin: nil, hubId: nil, spaceId: nil, deviceId: nil, userId: nil, pushEnabled: nil
        )
        await bootstrap()
    }

    func bootstrap() async {
        bridge.start()
        installProtectedDataObserverIfNeeded()
        startEventListener()

        let currentLocaleTag = AppLocalization.shared.languageTag
        Task { [weak self] in
            await self?.syncCoreLocale(syncPush: false)
        }

        // Open SQLite and read Go Keychain pairing status concurrently instead of serially.
        async let dbPrepTask: Error? = {
            do {
                try await db.prepare()
                return nil
            } catch {
                return error
            }
        }()
        async let statusTask: Result<CoreStatus, Error> = {
            do {
                return .success(try await bridge.status())
            } catch {
                return .failure(error)
            }
        }()

        let statusResult = await statusTask
        let fetchedStatus: CoreStatus
        switch statusResult {
        case .success(let st):
            credentialStorageError = nil
            fetchedStatus = st
        case .failure(let err):
            if let dbErr = await dbPrepTask {
                errorMessage = L(
                    "本地缓存不可用：\(dbErr.localizedDescription)",
                    "Local cache unavailable: \(dbErr.localizedDescription)"
                )
            }
            credentialStorageError = err.localizedDescription
            isBootstrapping = false
            return
        }
        coreStatus = fetchedStatus

        // Kick off peer/relay WebSocket handshake and direct-peer metadata lookup immediately
        // while SQLite finishes opening and restoring the cached workspace.
        var autoPairLink: String? = nil
        #if DEBUG
        if let autoLink = ProcessInfo.processInfo.environment["LEVER_AUTO_PAIR_LINK"],
           !autoLink.isEmpty,
           bridge.isValidPairLink(autoLink) {
            autoPairLink = autoLink
        }
        #endif

        var earlyWatchTask: Task<Void, Never>? = nil
        var earlyDirectPeersTask: Task<Void, Never>? = nil
        if autoPairLink == nil && fetchedStatus.paired {
            isInitialBootstrapSyncInFlight = true
            earlyWatchTask = Task { [bridge] in
                await bridge.watch(true)
            }
            earlyDirectPeersTask = Task { @MainActor [weak self] in
                await self?.refreshDirectPeerEndpoints()
            }
        }

        if let dbErr = await dbPrepTask {
            errorMessage = L(
                "本地缓存不可用：\(dbErr.localizedDescription)",
                "Local cache unavailable: \(dbErr.localizedDescription)"
            )
        }

        if coreStatus.demo == true {
            if UserDefaults.standard.string(forKey: "lever.lastDemoLocale") != currentLocaleTag {
                db.clearAll()
                UserDefaults.standard.set(currentLocaleTag, forKey: "lever.lastDemoLocale")
            }
        }

        if let autoLink = autoPairLink {
            if coreStatus.paired {
                await unpair()
            }
            isBootstrapping = false
            await pair(link: autoLink)
        } else if coreStatus.paired {
            defer {
                isInitialBootstrapSyncInFlight = false
                lastBootstrapCompletedAt = Date()
            }
            await restoreCachedWorkspace()
            scheduleFeedDiskHydration()
            _ = await ingestStagedPushPrefetches()
            _ = await ingestStagedPushReceipts()
            await consumePendingPushNoticeNow(triggerBackgroundRefresh: false)
            isBootstrapping = false
            if pendingPushPayload != nil { consumePendingPushNotice() }
            consumePendingShareBatchIfNeeded()
            let activeShareIds = Set([pendingShareBatch?.id, pendingSharedIntake?.batchId, pendingShareBatchId].compactMap { $0 })
            Task.detached(priority: .utility) {
                LeverSharedInboxStore.pruneExpiredBatches(excluding: activeShareIds)
            }
            let syncGen = beginForegroundSync(immediate: true)
            activities.startBackgroundObservers()
            syncActiveChatWatch(forceRestart: true)
            await refreshAll(silent: true)
            if let earlyWatchTask { await earlyWatchTask.value }
            if let earlyDirectPeersTask { await earlyDirectPeersTask.value }
            endForegroundSync(generation: syncGen)
            startPollingLoop()
            scheduleForegroundPushSync()
        } else {
            isBootstrapping = false
        }
        #if DEBUG
        if isPaired, let openAgent = ProcessInfo.processInfo.environment["LEVER_DEBUG_OPEN_AGENT"], !openAgent.isEmpty {
            if let row = cachedFeedRows.first(where: { $0.agentId == openAgent }) {
                let openTopic = ProcessInfo.processInfo.environment["LEVER_DEBUG_OPEN_TOPIC"]
                pendingNavigationRoute = ChatRoute(
                    deviceId: row.device.id,
                    agentId: row.agentId,
                    chatId: row.latestChat?.id,
                    isPrivate: row.isPrivate,
                    initialTopicId: (openTopic?.isEmpty == false) ? openTopic : nil
                )
            }
        }
        #endif
    }

    private func scheduleForegroundPushSync() {
        pushSyncTask?.cancel()
        let revision = workspaceRevision
        pushSyncTask = Task { [weak self] in
            guard let self, self.isPaired, self.workspaceRevision == revision else { return }
            let tag = AppLocalization.shared.languageTag
            if UserDefaults.standard.string(forKey: "lever.lastSyncedPushLocale") != tag {
                await self.syncCoreLocale(syncPush: true)
                UserDefaults.standard.set(tag, forKey: "lever.lastSyncedPushLocale")
            }
            guard !Task.isCancelled, self.isPaired, self.workspaceRevision == revision else { return }
            await self.refreshNotificationDiagnostics()
            guard !Task.isCancelled, self.isPaired, self.workspaceRevision == revision else { return }
            await self.syncPushStateOnForeground(reconcileLiveActivity: false)
        }
    }

    func handleScenePhase(_ phase: ScenePhase, networkChanged: Bool = false) {
        switch phase {
        case .active:
            isSceneActive = true
            let wasBackgrounded = backgroundedAt != nil
            let bgDuration = backgroundedAt.map { Date().timeIntervalSince($0) } ?? 0
            let wasBackgroundedLong = bgDuration >= 5
            let shouldShowImmediateSync = bgDuration >= 3 || !pushCompletionHints.isEmpty
            backgroundedAt = nil
            let effectiveNetworkChanged = networkChanged || pendingNetworkChangeOnForeground
            pendingNetworkChangeOnForeground = false
            if credentialStorageError != nil {
                Task { @MainActor [weak self] in
                    await self?.retryCredentialStorageBootstrap()
                }
                return
            }
            guard isPaired else {
                if effectiveNetworkChanged {
                    Task { await bridge.networkChanged() }
                }
                return
            }
            // Avoid tearing down warm sockets or triggering a duplicate refresh on the
            // routine `.inactive -> .active` transition fired right during cold launch.
            if !effectiveNetworkChanged {
                if isInitialBootstrapSyncInFlight && !wasBackgrounded {
                    return
                }
                if !wasBackgrounded,
                   let completedAt = lastBootstrapCompletedAt,
                   Date().timeIntervalSince(completedAt) < 2.0 {
                    if pollTask == nil {
                        startPollingLoop()
                    }
                    return
                }
            }
            prewarmActiveConversationMarkdown()
            let syncGen = beginForegroundSync(immediate: shouldShowImmediateSync)
            sceneLifecycleTask?.cancel()
            sceneLifecycleTask = Task {
                defer {
                    self.endForegroundSync(generation: syncGen)
                }
                _ = await ingestStagedPushPrefetches()
                let hadReceipts = await ingestStagedPushReceipts()
                if hadReceipts {
                    self.promoteForegroundSyncIndicatorImmediately(generation: syncGen)
                }
                guard !Task.isCancelled else { return }
                if effectiveNetworkChanged {
                    lastReconnectPreparedAt = Date()
                    await bridge.networkChanged()
                    refreshDebounceTask?.cancel()
                    refreshDebounceTask = nil
                    coalescedRefreshFirstAt = nil
                } else {
                    let longSleep = bgDuration >= 30
                    await prepareForegroundReconnect(forceRestart: longSleep)
                }
                guard !Task.isCancelled else { return }
                await bridge.watch(true)
                syncActiveChatWatch(forceRestart: effectiveNetworkChanged || wasBackgroundedLong)
                await refreshAll(silent: true)
                onWorksRefreshRequested?(false)
                await refreshDirectPeerEndpoints()
                startPollingLoop()
                scheduleForegroundPushSync()
            }
        case .inactive:
            isSceneActive = false
            flushComposerDrafts()
            db.flushPendingWrites()
            pollTask?.cancel()
            pollTask = nil
        case .background:
            isSceneActive = false
            backgroundedAt = Date()
            lastReconnectPreparedAt = nil
            flushComposerDrafts()
            db.flushPendingWrites()
            pollTask?.cancel()
            pollTask = nil
            pushSyncTask?.cancel()
            pushSyncTask = nil
            sceneLifecycleTask?.cancel()
            activeWatchedChatTarget = nil
            sceneLifecycleTask = Task {
                await bridge.watch(false)
            }
        @unknown default:
            break
        }
    }

    func handleIncomingURL(_ url: URL) {
        if url.scheme == "leverdevice", url.host == "share" {
            handleIncomingShareURL(url)
            return
        }
        if url.scheme == "leverdevice", url.host == "open" {
            pendingActivityLink = url
            openPendingActivity()
            return
        }
        if url.scheme == "leverdevice", url.host == "addr" {
            guard isPaired else { return }
            let raw = url.absoluteString
            Task { await reconnectDirectLink(raw) }
            return
        }
        let raw = url.absoluteString
        if Self.isLegacyHubPairLink(raw) {
            let msg = L(
                "当前版本已下线 Lever Hub，请改用 Lever Cloud、独立盲中继或局域网直连配对",
                "Lever Hub is no longer supported. Use Lever Cloud, Standalone Blind Relay, or LAN direct pairing instead."
            )
            errorMessage = msg
            showBanner(msg)
            return
        }
        guard bridge.isValidPairLink(raw) else { return }
        let cloudSignedIn = cloudStatus?.signedIn == true
        if !isPaired && !cloudSignedIn {
            pendingPairLink = raw
            Task {
                bridge.start()
                let liveStatus: CoreStatus? = isBootstrapping ? (try? await bridge.status()) : nil
                let effectivePaired = isPaired || (liveStatus?.paired == true)
                var effectiveCloudSignedIn = cloudStatus?.signedIn == true
                if !effectiveCloudSignedIn {
                    if let cached: MobileCloudStatus = try? await bridge.request("GET", path: "/native/cloud/status?cached=1&scope=summary") {
                        if cloudStatus == nil {
                            cloudStatus = cached
                        }
                        effectiveCloudSignedIn = cached.signedIn
                    }
                }
                if !effectivePaired && !effectiveCloudSignedIn {
                    await pair(link: raw)
                }
            }
        } else {
            pendingPairLink = raw
        }
    }

    func openPendingActivity() {
        guard let url = pendingActivityLink, isPaired, !isBootstrapping,
              let parts = URLComponents(url: url, resolvingAgainstBaseURL: false) else { return }
        func field(_ name: String) -> String? { parts.queryItems?.first { $0.name == name }?.value }
        let linkSpace = field("space") ?? ""
        let directScopeHost: String?
        if linkSpace.hasPrefix("direct:") {
            let hostId = String(linkSpace.dropFirst("direct:".count))
            directScopeHost = hostId.isEmpty ? nil : hostId
        } else {
            directScopeHost = nil
            let isCloudSpace = linkSpace == "cloud" || linkSpace.hasPrefix("cloud:")
            if !linkSpace.isEmpty, !isCloudSpace, linkSpace != activeSpace?.id { return }
        }

        if let tab = field("tab"), !tab.isEmpty {
            pendingActivityLink = nil
            pendingTabSelection = tab
            return
        }

        if let focus = field("focus"), !focus.isEmpty {
            let preferredDevice = field("device") ?? directScopeHost
            if let route = resolveFocusRoute(focus: focus, deviceId: preferredDevice) {
                pendingActivityLink = nil
                pendingNavigationRoute = route
            } else if !cachedFeedRows.isEmpty {
                pendingActivityLink = nil
                pendingTabSelection = "chats"
            }
            return
        }

        guard let device = field("device"), let chat = field("chat"), let agent = field("agent") else { return }
        let records = mergedIndex(for: device)
        guard let conversation = records.first(where: { $0.kind == "chat" && $0.id == chat && $0.agentId == agent }) else { return }
        let topic = field("topic")
        if let topic, !records.contains(where: { $0.kind == "session" && $0.type == "topic" && $0.id == topic && $0.chatId == chat }) { return }
        pendingActivityLink = nil
        pendingNavigationRoute = ChatRoute(deviceId: device, agentId: agent, chatId: chat, isPrivate: conversation.isPrivate, initialTopicId: topic)
    }

    private func resolveFocusRoute(focus: String, deviceId: String? = nil) -> ChatRoute? {
        let rows: [AgentFeedRow]
        if let deviceId, !deviceId.isEmpty {
            let scoped = cachedFeedRows.filter { $0.device.id == deviceId }
            rows = scoped.isEmpty ? cachedFeedRows : scoped
        } else {
            rows = cachedFeedRows
        }
        if focus == "attention" {
            if let row = rows.first(where: { $0.pendingApprovalCount > 0 }) {
                if let topic = row.activeTopics.first(where: { $0.pendingCount > 0 || $0.status == "approval" }) {
                    return ChatRoute(
                        deviceId: row.device.id,
                        agentId: row.agentId,
                        chatId: topic.chatId,
                        isPrivate: topic.isPrivate,
                        initialTopicId: topic.id
                    )
                }
                let canonical = defaultSendChat(deviceId: row.device.id, agentId: row.agentId)
                return ChatRoute(
                    deviceId: row.device.id,
                    agentId: row.agentId,
                    chatId: canonical?.chatId,
                    isPrivate: canonical?.isPrivate ?? false,
                    initialTopicId: nil
                )
            }
        }
        if let row = rows.first(where: { $0.isRunning || $0.pendingApprovalCount > 0 })
            ?? rows.first(where: { $0.unreadSessionCount > 0 })
            ?? rows.first {
            if let topic = row.activeTopics.first(where: { $0.pendingCount > 0 || $0.status == "approval" || $0.status == "running" }) {
                return ChatRoute(
                    deviceId: row.device.id,
                    agentId: row.agentId,
                    chatId: topic.chatId,
                    isPrivate: topic.isPrivate,
                    initialTopicId: topic.id
                )
            }
            let canonical = defaultSendChat(deviceId: row.device.id, agentId: row.agentId)
            return ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: canonical?.chatId,
                isPrivate: canonical?.isPrivate ?? false,
                initialTopicId: nil
            )
        }
        return nil
    }

    func setInitialNetworkSatisfied(_ satisfied: Bool) {
        if isNetworkSatisfied != satisfied {
            isNetworkSatisfied = satisfied
        }
    }

    func handleNetworkChanged(isSatisfied: Bool = true) {
        self.isNetworkSatisfied = isSatisfied
        guard isSceneActive else {
            pendingNetworkChangeOnForeground = true
            return
        }
        networkChangeTask?.cancel()
        networkChangeTask = Task {
            await bridge.networkChanged()
            // bridge.networkChanged() also emits a Go "refresh" event; cancel any
            // duplicate coalesced refresh before running the direct refreshAll.
            refreshDebounceTask?.cancel()
            refreshDebounceTask = nil
            coalescedRefreshFirstAt = nil
            guard !Task.isCancelled, isPaired, isSatisfied, isSceneActive else { return }
            syncActiveChatWatch(forceRestart: true)
            await refreshAll(silent: true)
            onWorksRefreshRequested?(true)
        }
    }

    func handleAPNsDeviceToken(_ tokenHex: String) {
        lastAPNsDeviceTokenHex = tokenHex
        guard isPaired else { return }
        Task {
            await registerAPNsDeviceToken(tokenHex)
        }
    }

    private func registerAPNsDeviceToken(_ tokenHex: String) async {
        guard isPaired else { return }
        do {
            pushErrorMessage = nil
            pushRegistrationFailed = false
            try await bridge.registerPushToken(tokenHex)
            coreStatus = try await bridge.status()
            await syncPushPreferences()
            await refreshPushSettings()
            updateLiveActivity()
        } catch {
            pushRegistrationFailed = true
            pushErrorMessage = L(
                "推送令牌注册失败：\(error.localizedDescription)",
                "Failed to register push token: \(error.localizedDescription)"
            )
            errorMessage = error.localizedDescription
        }
    }

    func retryPushRegistration() async {
        guard isPaired, !isRetryingPushRegistration else { return }
        isRetryingPushRegistration = true
        defer { isRetryingPushRegistration = false }
        await refreshNotificationDiagnostics()
        guard systemNotificationStatus != .denied else {
            pushErrorMessage = L(
                "系统通知权限未开启，请前往「设置 → 通知」允许 Lever 发送通知",
                "Notifications are disabled. Allow Lever notifications in Settings → Notifications."
            )
            return
        }
        await refreshPushSettings(reconcileLiveActivity: false)
        if let tokenHex = lastAPNsDeviceTokenHex, !tokenHex.isEmpty {
            await registerAPNsDeviceToken(tokenHex)
        } else {
            pushErrorMessage = nil
            pushRegistrationFailed = false
            UIApplication.shared.registerForRemoteNotifications()
        }
    }

    func reloadAfterCloudOrRelayChange() async {
        do {
            let wasDemo = isDemoMode
            let nextStatus = try await bridge.status()
            if wasDemo && nextStatus.demo != true && nextStatus.paired {
                await resetWorkspaceState(clearDisk: true)
            }
            coreStatus = nextStatus
            if nextStatus.paired {
                await refreshDirectPeerEndpoints()
                await bridge.watch(true)
                await refreshPushSettings(reconcileLiveActivity: true)
                await refreshAll(silent: false, forceReconnect: true)
                startPollingLoop()
                if systemNotificationStatus == .authorized || systemNotificationStatus == .provisional {
                    UIApplication.shared.registerForRemoteNotifications()
                }
            } else {
                await bridge.watch(false)
                await resetWorkspaceState(clearDisk: true)
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func handleAPNsRegistrationFailure(_ error: Error) {
        let msg = L(
            "系统推送注册失败：\(error.localizedDescription)",
            "System push registration failed: \(error.localizedDescription)"
        )
        pushRegistrationFailed = true
        pushErrorMessage = msg
        errorMessage = msg
    }

    func handlePushOpened(leverPayload: String) {
        pendingPushPayload = leverPayload
        consumePendingPushNotice()
    }

    func consumePendingPushNotice() {
        guard pendingPushPayload != nil, isPaired, !isBootstrapping else { return }
        Task { @MainActor [weak self] in
            await self?.consumePendingPushNoticeNow(triggerBackgroundRefresh: true)
        }
    }

    /// Decrypts the tapped notification locally, ingests any NSE-staged snapshot for that exact
    /// conversation, immediately sets `pendingNavigationRoute`, and launches a high-priority
    /// target-conversation fetch without waiting on a global `refreshAll`.
    func consumePendingPushNoticeNow(triggerBackgroundRefresh: Bool) async {
        guard let leverPayload = pendingPushPayload, isPaired else { return }
        pendingPushPayload = nil
        let revision = workspaceRevision

        guard let notice = await decodeVerifiedPushNotice(payload: leverPayload) else { return }
        guard isPaired, revision == workspaceRevision else { return }
        if notice.kind == "test" {
            showBanner(L("测试通知送达正常", "Test notification delivered"))
            return
        }
        guard let chatId = notice.chatId, !chatId.isEmpty else {
            pendingTabSelection = "chats"
            return
        }

        let initialIndex = mergedIndex(for: notice.deviceId)
        let rawSessionId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil
        let sessionRec = rawSessionId.flatMap { sid in
            initialIndex.first { $0.kind == "session" && $0.id == sid }
        }
        // Push senders clear `sessionId` for main-chat notices and keep it
        // only for topic notices, so brand-new topics route immediately without waiting on index sync.
        let initialTopicId: String? = {
            guard let rawSessionId else { return nil }
            if let sessionRec {
                return sessionRec.type == "topic" ? sessionRec.id : nil
            }
            return rawSessionId
        }()

        _ = await ingestStagedPushPrefetches(target: StagedPushTarget(
            spaceId: notice.spaceId.isEmpty ? nil : notice.spaceId,
            deviceId: notice.deviceId,
            chatId: chatId,
            topicId: initialTopicId
        ))
        _ = await ingestStagedPushReceipts()
        guard isPaired, revision == workspaceRevision else { return }
        recordPushCompletionHint(from: notice)
        if notice.subKind == "script_notice", let nid = notice.noticeId, !nid.isEmpty {
            highlightedNoticeId = nid
        }

        let index = mergedIndex(for: notice.deviceId)
        let chatRec = index.first { $0.kind == "chat" && $0.id == chatId }
        let isPrivate = chatRec?.isPrivate ?? false
        let key = chatKey(deviceId: notice.deviceId, chatId: chatId, isPrivate: isPrivate)
        let agentId: String = {
            if let aid = notice.agentId, !aid.isEmpty { return aid }
            if let aid = chatRec?.agentId, !aid.isEmpty { return aid }
            if let stagedChat = chatRecordsByKey[key]?.first(where: { $0.kind == "chat" && $0.id == chatId }),
               let aid = stagedChat.agentId, !aid.isEmpty {
                return aid
            }
            return "__chat:\(chatId)"
        }()

        // Share the foreground recovery without discarding warm Relay connections.
        if !isSceneActive && !isBootstrapping {
            await prepareForegroundReconnect()
            guard isPaired, revision == workspaceRevision else { return }
        }

        let overrideSpace = "/api"
        activeChatKey = key
        activeTopicId = initialTopicId
        if let tid = initialTopicId {
            prepareTopicForOpen(
                deviceId: notice.deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                topicId: tid,
                overrideSpacePath: overrideSpace
            )
        } else {
            prepareChatForOpen(
                deviceId: notice.deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                overrideSpacePath: overrideSpace
            )
        }

        pendingNavigationRoute = ChatRoute(
            deviceId: notice.deviceId,
            agentId: agentId,
            chatId: chatId,
            isPrivate: isPrivate,
            initialTopicId: initialTopicId
        )

        if triggerBackgroundRefresh && isSceneActive && !inFlightRefresh && !isForegroundSyncing {
            Task { @MainActor [weak self] in
                await self?.refreshAll(silent: true)
            }
        }
    }

    func handleDeadlineNotificationOpened(deviceId: String, taskId: String) {
        pendingTabSelection = "works"
        pendingWorksTaskRoute = PendingWorksTaskRoute(deviceId: deviceId, taskId: taskId)
    }

    func handleNotificationMarkRead(leverPayload: String) {
        Task {
            await performNotificationMarkRead(leverPayload: leverPayload)
        }
    }

    func performNotificationMarkRead(leverPayload: String) async {
        guard isPaired else { return }
        guard let notice = try? await bridge.openPush(payload: leverPayload) else { return }
        if notice.subKind == "script_notice",
           let sPath = spacePath,
           let runId = notice.runId, !runId.isEmpty,
           let noticeId = notice.noticeId, !noticeId.isEmpty {
            let ackBody = NotificationActBody(
                commandId: "push-ack:\(noticeId)",
                items: [NotificationActItemBody(noticeId: noticeId, actionId: "ack", editedText: nil, note: nil)],
                note: nil
            )
            let _: NotificationActResponse? = try? await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(notice.deviceId)/runs/\(urlEncode(runId))/notifications/act",
                body: ackBody
            )
        }
        await refreshAll(silent: true)
        let records = mergedIndex(for: notice.deviceId)
        if let sid = notice.sessionId, !sid.isEmpty,
           let sess = records.first(where: { $0.kind == "session" && $0.id == sid }) {
            let seq = max(sess.unreadSequence ?? 0, sess.sequence ?? 0)
            if seq > 0 || isSessionUnread(deviceId: notice.deviceId, session: sess) {
                markSessionsRead(deviceId: notice.deviceId, marks: [ReadMark(sessionId: sid, sequence: max(seq, 1))])
            }
        } else if let chatId = notice.chatId, !chatId.isEmpty {
            let marks = records
                .filter { $0.kind == "session" && $0.chatId == chatId }
                .compactMap { s -> ReadMark? in
                    let seq = max(s.unreadSequence ?? 0, s.sequence ?? 0)
                    guard seq > 0 || isSessionUnread(deviceId: notice.deviceId, session: s) else { return nil }
                    return ReadMark(sessionId: s.id, sequence: max(seq, 1))
                }
            if !marks.isEmpty {
                markSessionsRead(deviceId: notice.deviceId, marks: marks)
            }
        }
    }

    func handleNotificationApproval(leverPayload: String, allow: Bool) {
        Task {
            _ = await performNotificationApproval(leverPayload: leverPayload, allow: allow)
        }
    }

    @discardableResult
    func performNotificationApproval(leverPayload: String, allow: Bool) async -> Bool {
        bridge.start()
        guard let notice = try? await bridge.openPush(payload: leverPayload),
              let requestId = notice.requestId, !requestId.isEmpty else {
            return false
        }
        let targetSpace = "/api"
        let chatId = notice.chatId ?? ""
        let chatRec = mergedIndex(for: notice.deviceId).first { $0.kind == "chat" && $0.id == chatId }
        let optionId = allow ? notice.allowOptionId : notice.denyOptionId
        let intent = CommandIntent(
            privateFlag: (chatRec?.isPrivate == true) ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "answer",
            deviceId: notice.deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId.isEmpty ? nil : chatId,
            sessionId: notice.sessionId,
            runId: nil,
            requestId: requestId,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: RequestAnswer(allow: allow, optionId: optionId, answers: nil)
        )
        do {
            _ = try await submit(intent, space: targetSpace)
            showBanner(allow ? L("已通过通知允许操作", "Allowed from notification") : L("已通过通知拒绝操作", "Denied from notification"))
            await refreshAll(silent: true)
            return true
        } catch {
            notifyApprovalDeliveryFailed(requestId: requestId, allow: allow, error: error)
            return false
        }
    }

    @discardableResult
    func performLiveActivityApproval(
        deviceId: String,
        chatId: String,
        sessionId: String,
        requestId: String,
        allow: Bool,
        optionId: String?
    ) async -> Bool {
        guard !deviceId.isEmpty, !requestId.isEmpty else { return false }
        bridge.start()
        let targetSpace = "/api"
        let chatRec = mergedIndex(for: deviceId).first { $0.kind == "chat" && $0.id == chatId }
        let intent = CommandIntent(
            privateFlag: (chatRec?.isPrivate == true) ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "answer",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId.isEmpty ? nil : chatId,
            sessionId: sessionId.isEmpty ? nil : sessionId,
            runId: nil,
            requestId: requestId,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: RequestAnswer(allow: allow, optionId: optionId, answers: nil)
        )
        do {
            _ = try await submit(intent, space: targetSpace)
            if UIApplication.shared.applicationState == .active {
                Haptics.success()
            }
            await refreshAll(silent: true)
            return true
        } catch {
            notifyApprovalDeliveryFailed(requestId: requestId, allow: allow, error: error)
            return false
        }
    }

    private func notifyApprovalDeliveryFailed(requestId: String, allow: Bool, error: Error) {
        let actionLabel = allow ? L("允许", "Allow") : L("拒绝", "Deny")
        let title = L("审批未送达", "Approval not delivered")
        let body = L(
            "未能将「\(actionLabel)」送达宿主机，请打开 Lever 重新确认。",
            "Could not deliver \"\(actionLabel)\" to your host. Open Lever to confirm."
        )
        if UIApplication.shared.applicationState == .active {
            showBanner("\(title)：\(error.localizedDescription)")
            return
        }
        let content = UNMutableNotificationContent()
        content.title = title
        content.body = body
        content.sound = .default
        let req = UNNotificationRequest(
            identifier: "lever.approval.failed.\(requestId)",
            content: content,
            trigger: nil
        )
        UNUserNotificationCenter.current().add(req, withCompletionHandler: nil)
    }

    func isViewingConversation(deviceId: String, chatId: String?, sessionId: String?) -> Bool {
        guard let activeKey = activeChatKey, let parsed = parseChatKey(activeKey),
              parsed.deviceId == deviceId, let chatId, parsed.chatId == chatId else {
            return false
        }
        if let sessionId, !sessionId.isEmpty {
            return activeTopicId == sessionId
        }
        // In unified all-topics view (`activeAgentTopicsKey != nil`), main-session messages are not visible,
        // so foreground notifications for main sessions should still be presented.
        if activeAgentTopicsKey != nil && activeTopicId == nil {
            return false
        }
        return activeTopicId == nil
    }

    // MARK: - Pairing

    static func isLegacyHubPairLink(_ raw: String) -> Bool {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "leverdevice",
              comps.host?.lowercased() == "pair" else {
            return false
        }
        let items = comps.queryItems ?? []
        let hasDemo = items.contains { $0.name == "demo" && ["1", "true"].contains(($0.value ?? "").lowercased()) }
        if hasDemo { return false }
        let hasDirect = items.contains { ($0.name == "addr" || $0.name == "lan") && !($0.value ?? "").isEmpty }
        let hasHub = items.contains { $0.name == "hub" && !($0.value ?? "").isEmpty }
        return hasHub && !hasDirect
    }

    func pair(link: String) async {
        let trimmed = link.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            errorMessage = L("请输入或扫描配对链接", "Enter or scan a pairing link")
            return
        }
        if Self.isLegacyHubPairLink(trimmed) {
            errorMessage = L(
                "当前版本已下线 Lever Hub，请改用 Lever Cloud、独立盲中继或局域网直连配对",
                "Lever Hub is no longer supported. Use Lever Cloud, Standalone Blind Relay, or LAN direct pairing instead."
            )
            return
        }
        isPairing = true
        errorMessage = nil
        defer { isPairing = false }

        do {
            let wasDemo = isDemoMode
            let deviceName = UIDevice.current.name
            try await bridge.pair(link: trimmed, deviceName: deviceName)
            pendingPairLink = nil
            let nextStatus = try await bridge.status()
            if wasDemo && nextStatus.demo != true {
                await resetWorkspaceState(clearDisk: true)
            }
            coreStatus = nextStatus
            await refreshDirectPeerEndpoints()
            Haptics.success()
            await bridge.watch(true)
            await refreshPushSettings(reconcileLiveActivity: false)
            await refreshAll(silent: false)
            startPollingLoop()
            consumePendingShareBatchIfNeeded()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func refreshCloudSummary(cachedFirst: Bool = true, includeSecurity: Bool = false) async {
        bridge.start()
        if cachedFirst && cloudStatus == nil {
            if let cached: MobileCloudStatus = try? await bridge.request("GET", path: "/native/cloud/status?cached=1&scope=summary") {
                if cloudStatus != cached {
                    cloudStatus = cached
                }
            }
        }
        let scope = includeSecurity ? "security" : "summary"
        async let liveCloud: MobileCloudStatus? = try? await bridge.request("GET", path: "/native/cloud/status?scope=\(scope)")
        async let liveRelay: MobileRelayConfigStatus? = try? await bridge.request("GET", path: "/native/relay/config")
        if let st = await liveCloud {
            if cloudStatus != st {
                cloudStatus = st
            }
            db.saveKV(st, forKey: "cloud_status_snapshot")
        }
        if let rs = await liveRelay, relayConfigStatus != rs {
            relayConfigStatus = rs
        }
    }

    func updateCachedCloudStatus(_ status: MobileCloudStatus?) {
        cloudStatus = status
        if let status {
            db.saveKV(status, forKey: "cloud_status_snapshot")
        }
    }

    /// Active unendorsed cloud devices awaiting approval from this trusted device.
    var pendingCloudEndorsementDevices: [MobileCloudDevice] {
        guard let cloud = cloudStatus,
              cloud.signedIn,
              cloud.endorsed,
              let devices = cloud.devices else {
            return []
        }
        return devices
            .filter { dev in
                (dev.revokedAt ?? "").isEmpty &&
                dev.current != true &&
                dev.verifiedEndorsed != true
            }
            .sorted { a, b in
                (a.createdAt ?? "") > (b.createdAt ?? "")
            }
    }

    func openDeviceEndorsementSheet(deviceId: String? = nil) {
        if let deviceId, !deviceId.isEmpty {
            selectedEndorsementDeviceId = deviceId
        } else {
            selectedEndorsementDeviceId = pendingCloudEndorsementDevices.first?.id
        }
        showDeviceEndorsementSheet = true
        Task { await refreshCloudSummary(cachedFirst: false) }
    }

    func handleDeviceEndorsementNotificationOpened(deviceId: String) {
        Task {
            await refreshCloudSummary(cachedFirst: false)
            if !pendingCloudEndorsementDevices.isEmpty {
                openDeviceEndorsementSheet(deviceId: deviceId)
            } else {
                showBanner(L("该设备确认请求已处理或失效", "This device request was already handled or expired"))
            }
        }
    }

    func endorseCloudDevice(_ device: MobileCloudDevice, persistent: Bool) async throws {
        struct Body: Encodable {
            let targetDeviceId: String
            let persistent: Bool
        }
        try await bridge.requestVoid(
            "POST",
            path: "/native/cloud/endorse",
            body: Body(targetDeviceId: device.id, persistent: persistent)
        )
        await refreshCloudSummary(cachedFirst: false)
        await reloadAfterCloudOrRelayChange()
    }

    func revokeCloudDevice(_ device: MobileCloudDevice) async throws {
        try await bridge.requestVoid("DELETE", path: "/native/cloud/devices/\(device.id)")
        await refreshCloudSummary(cachedFirst: false)
        await reloadAfterCloudOrRelayChange()
    }

    @discardableResult
    func reconnectPeer(hostId: String) async throws -> DeviceInfo {
        let updated: DeviceInfo = try await bridge.request(
            "POST",
            path: "/native/peers/\(hostId)/reconnect",
            body: Optional<[String: String]>.none
        )
        if let idx = devices.firstIndex(where: { $0.id == updated.id }) {
            devices[idx] = updated
            invalidateAllProjections()
        }
        if updated.online {
            Haptics.success()
            await bridge.watch(true)
            await refreshAll(silent: true)
            startPollingLoop()
        }
        await refreshDirectPeerEndpoints()
        return updated
    }

    func refreshDirectPeerEndpoints() async {
        guard isPaired else {
            if !directPeerEndpoints.isEmpty {
                directPeerEndpoints = [:]
            }
            return
        }
        if let list: [DirectPeerEndpoint] = try? await bridge.request("GET", path: "/native/direct-peers") {
            let next = Dictionary(list.map { ($0.nodeId, $0) }, uniquingKeysWith: { _, latest in latest })
            if directPeerEndpoints != next {
                directPeerEndpoints = next
            }
        }
    }

    @discardableResult
    func reconnectDirectPeer(hostId: String, address: String) async throws -> DirectReconnectResult {
        let result: DirectReconnectResult = try await bridge.request(
            "POST",
            path: "/native/direct-peers/\(hostId)/reconnect",
            body: ["address": address]
        )
        directPeerEndpoints[result.nodeId] = DirectPeerEndpoint(
            nodeId: result.nodeId,
            hostName: result.device.name,
            hostPlatform: result.device.platform,
            lanAddr: result.lanAddr,
            lanAddrs: result.lanAddrs
        )
        Haptics.success()
        await bridge.watch(true)
        await refreshAll(silent: false)
        startPollingLoop()
        return result
    }

    func reconnectDirectLink(_ link: String) async {
        do {
            let result: DirectReconnectResult = try await bridge.request(
                "POST",
                path: "/native/direct-peers/reconnect-link",
                body: ["link": link]
            )
            directPeerEndpoints[result.nodeId] = DirectPeerEndpoint(
                nodeId: result.nodeId,
                hostName: result.device.name,
                hostPlatform: result.device.platform,
                lanAddr: result.lanAddr,
                lanAddrs: result.lanAddrs
            )
            Haptics.success()
            showBanner(L("已重新连接「\(result.device.name)」", "Reconnected to \(result.device.name)"))
            await bridge.watch(true)
            await refreshAll(silent: false)
            startPollingLoop()
            consumePendingShareBatchIfNeeded()
        } catch {
            showBanner(error.localizedDescription)
        }
    }

    func unpair(peer: String? = nil) async {
        errorMessage = nil
        pollTask?.cancel()
        pollTask = nil
        await bridge.watch(false)
        do {
            if let peer {
                try await bridge.requestVoid("DELETE", path: "/native/direct-peers/\(peer)")
            } else {
                try await bridge.unpair()
            }
        } catch {
            errorMessage = error.localizedDescription
            await bridge.watch(true)
            startPollingLoop()
            return
        }
        await reloadAfterUnpair(removed: peer)
    }

    func reloadAfterUnpair(removed: String? = nil) async {
        flushComposerDrafts()
        pollTask?.cancel()
        pollTask = nil
        refreshDebounceTask?.cancel()
        refreshDebounceTask = nil
        guard let remaining = try? await bridge.status(), remaining.paired else {
            await resetWorkspaceState()
            return
        }
        var retained = Set(remaining.directPeerIds ?? []).union(remaining.cloudPeerIds ?? [])
        if retained.isEmpty {
            retained = Set(hostDevices.map(\.id))
        }
        if let removed, !removed.isEmpty {
            retained.remove(removed)
        }
        db.retainDeviceScopes(retained)
        LeverPushPrefetchStore.retainDevices(retained)
        LeverPushReceiptStore.retainDevices(retained)
        worksStore?.pruneRemovedDevices(keeping: retained)
        pruneComposerDrafts(retainingDeviceIds: retained)
        pruneLastExitedChats(retainingDeviceIds: retained)
        pruneAgentOrderState(retainingDeviceIds: retained)
        pruneTopicPinState(retainingDeviceIds: retained)
        pruneRemovedDevicesInMemory(retaining: retained)
        coreStatus = remaining
        await refreshDirectPeerEndpoints()
        await bridge.watch(true)
        await refreshAll(silent: false)
        startPollingLoop()
    }

    func consumeMainChatNeedsRefresh(forKey key: String) -> Bool {
        mainChatNeedsRefreshByKey.remove(key) != nil
    }

    private func resetWorkspaceState(clearDisk: Bool = true) async {
        pollTask?.cancel()
        pollTask = nil
        refreshDebounceTask?.cancel()
        refreshDebounceTask = nil
        draftSaveTask?.cancel()
        draftSaveTask = nil
        draftProjectionTask?.cancel()
        draftProjectionTask = nil
        feedProjectionRebuildTask?.cancel()
        feedProjectionRebuildTask = nil
        recentWarmupTask?.cancel()
        recentWarmupTask = nil
        draftDiskDirty = false
        draftProjectionsDirty = false
        draftTimelineDirtyChatKeys.removeAll()
        workspaceRevision &+= 1
        bridge.invalidateRequests()
        inFlightRefresh = false
        inFlightRefreshTask = nil
        pendingRefresh = false
        pendingRefreshSilent = true
        pendingRefreshForceReconnect = false
        if clearDisk {
            db.clearAll()
            LeverPushPrefetchStore.clearAll()
            LeverPushReceiptStore.clearAll()
            composerDrafts = [:]
            lastExitedChatByAgent = [:]
            localTopicPinOverrides = [:]
            draftVersion &+= 1
            draftDiscardToken &+= 1
        }
        pushTargets = PushTargets()
        directPeerEndpoints = [:]
        UserDefaults.standard.removeObject(forKey: "lever.pushTargets")
        activities.reconcile(enabled: false, snapshotsByScope: [:], pushTargets: PushTargets())
        pendingActivityLink = nil
        pendingPushPayload = nil
        pendingTabSelection = nil
        pendingWorksTaskRoute = nil
        pushErrorMessage = nil
        pushRegistrationFailed = false
        isRetryingPushRegistration = false
        lastAPNsDeviceTokenHex = nil
        liveRunsByDevice.removeAll()
        trackedActiveRunsByKey.removeAll()
        recentTerminalRuns.removeAll()
        let retiredMedia = media
        coreStatus = CoreStatus(
            paired: false, direct: nil, hostName: nil, hostPlatform: nil,
            origin: nil, hubId: nil, spaceId: nil, deviceId: nil, userId: nil, pushEnabled: nil
        )
        account = nil
        devices = []
        deviceRttMsById = [:]
        tasks = []
        indexByDevice = [:]
        syncCursorByDevice = [:]
        latestProgressRevByKey = [:]
        chatRecordsByKey = [:]
        chatRouteStreamByKey = [:]
        queuedRunsByChatKey = [:]
        queuedRunsByTopicKey = [:]
        comparisonsByChatKey = [:]
        comparisonResultsByKey = [:]
        comparisonErrorByKey = [:]
        loadingComparisonKeys = []
        overviewRunsByDevice = [:]
        overviewRequestsByDevice = [:]
        delegationSettingsByDevice = [:]
        permissionSettingsByDevice = [:]
        usageOverviewByDevice = [:]
        usageLoadingDevices = []
        usageErrorByDevice = [:]
        usageUnsupportedDevices = []
        usageLastFetchedAt = [:]
        chatDelegationsByKey = [:]
        remoteTargetsByDevice = [:]
        pendingScrollToRunId = nil
        loadingChatKeys = []
        loadingTopicKeys = []
        syncingChatKeys = []
        syncingTopicKeys = []
        for task in chatSyncRevealTasks.values { task.cancel() }
        chatSyncRevealTasks.removeAll()
        for task in topicSyncRevealTasks.values { task.cancel() }
        topicSyncRevealTasks.removeAll()
        foregroundSyncRevealTask?.cancel()
        foregroundSyncRevealTask = nil
        isForegroundSyncing = false
        showForegroundSyncIndicator = false
        foregroundSyncGeneration &+= 1
        postResumeSyncedConversationKeys.removeAll()
        pushHintExpiryTask?.cancel()
        pushHintExpiryTask = nil
        pushCompletionHints = []
        lastReconnectPreparedAt = nil
        lastBootstrapCompletedAt = nil
        loadingOlderKeys = []
        loadingAgentTopicsKeys = []
        loadingOlderAgentTopicsKeys = []
        chatLoadErrorByKey = [:]
        agentTopicsLoadErrorByKey = [:]
        hasMoreMainByKey = [:]
        hasMoreTopicByKey = [:]
        hasMoreAgentTopicsByKey = [:]
        chatNextBeforeByKey = [:]
        topicNextBeforeByKey = [:]
        agentTopicsNextBeforeByKey = [:]
        agentTopicsUnsupportedDevices = []
        agentTopicsSignalsByKey.values.forEach { $0.bump() }
        agentTopicsSignalsByKey.removeAll(keepingCapacity: false)
        agentTopicsSnapshotCache.removeAll(keepingCapacity: true)
        runStepsByKey = [:]
        loadingRunStepsKeys = []
        localReadCursors = [:]
        localClearedCursors = [:]
        localClearedRestoreBase = [:]
        localManualUnreadClears = [:]
        pendingReadSyncByDevice.removeAll()
        pendingClearSyncByDevice.removeAll()
        pendingPinSyncByDevice.removeAll()
        clearReconcileBackoffByKey.removeAll()
        readReconcileBackoffByKey.removeAll()
        pinReconcileBackoffByKey.removeAll()
        realtimeSessionMutationsByKey.removeAll()
        localIndexOverlayMutationsByKey.removeAll()
        localLiveRunMutationsByKey.removeAll()
        mainChatNeedsRefreshByKey.removeAll()
        failedSendCommandIds.removeAll()
        coalescedRefreshFirstAt = nil
        chatRefreshGeneration.removeAll()
        pendingLiveProgressByKey.removeAll()
        liveProgressFlushTask?.cancel()
        liveProgressFlushTask = nil
        for task in targetedIndexSyncTaskByDevice.values { task.cancel() }
        targetedIndexSyncTaskByDevice.removeAll()
        for queue in deviceIndexSyncQueuesByDevice.values { queue.cancel() }
        deviceIndexSyncQueuesByDevice.removeAll()
        for task in targetedChatRefreshTaskByKey.values { task.cancel() }
        targetedChatRefreshTaskByKey.removeAll()
        for task in delegationRefreshTaskByKey.values { task.cancel() }
        delegationRefreshTaskByKey.removeAll()
        for task in targetedAgentTopicsRefreshTaskByKey.values { task.cancel() }
        targetedAgentTopicsRefreshTaskByKey.removeAll()
        for task in inFlightAgentTopicsTasks.values { task.cancel() }
        inFlightAgentTopicsTasks.removeAll()
        activeWatchedChatTarget = nil
        pushSyncTask?.cancel()
        pushSyncTask = nil
        providersByDevice = [:]
        skillsByScopeKey = [:]
        starredModelsByDevice = [:]
        rememberedSelectionsByAgent = [:]
        rememberedSelectionsBySession = [:]
        activeChatKey = nil
        activeAgentTopicsKey = nil
        activeTopicId = nil
        pendingNavigationRoute = nil
        clearPendingShareState(deleteStagedFiles: clearDisk)
        chatSignalsByKey.values.forEach { $0.bump() }
        chatSignalsByKey.removeAll(keepingCapacity: false)
        sessionSignalsByKey.values.forEach { $0.bump() }
        sessionSignalsByKey.removeAll(keepingCapacity: false)
        deviceDataSignalsById.values.forEach { $0.bump() }
        deviceDataSignalsById.removeAll(keepingCapacity: false)
        deviceAgentsSignalsById.values.forEach { $0.bump() }
        deviceAgentsSignalsById.removeAll(keepingCapacity: false)
        canonicalMainChatByAgentKey.removeAll(keepingCapacity: false)
        canonicalMainChatPopulated = false
        agentCanonicalChatSignalsByKey.values.forEach { $0.bump() }
        agentCanonicalChatSignalsByKey.removeAll(keepingCapacity: false)
        masterAgentRowId = nil
        liveItemTextByKey.removeAll(keepingCapacity: false)
        liveTopicPreviewBySession.removeAll(keepingCapacity: false)
        lastTopicPreviewUpdateAtBySession.removeAll(keepingCapacity: false)
        timelineSnapshotTextDirtyKeys.removeAll(keepingCapacity: false)
        dirtyOccludedChatKeys.removeAll(keepingCapacity: false)
        dirtyOccludedAgentTopicsKeys.removeAll(keepingCapacity: false)
        unreadTopicIdsByAgent.removeAll(keepingCapacity: false)
        unreadMainChatIdsByAgent.removeAll(keepingCapacity: false)
        activeWatchedSessionIdsByDevice.removeAll(keepingCapacity: false)
        agentUnreadSignalsByKey.values.forEach { $0.bump() }
        agentUnreadSignalsByKey.removeAll(keepingCapacity: false)
        pendingSends.removeAll()
        stableViewIDByCanonicalID.removeAll()
        stableViewIDOrder.removeAll()
        savedScrollStateByKey.removeAll()
        pendingSendVersion &+= 1
        feedPreloadDelayTask?.cancel()
        feedPreloadDelayTask = nil
        loadedTailKeys.removeAll()
        hydratedMainChatKeys.removeAll()
        hydratedTopicKeys.removeAll()
        prefetchedTopicSignatureByKey.removeAll()
        prefetchedChatSignatureByKey.removeAll()
        chatTopicPrefetchTask?.cancel()
        chatTopicPrefetchTask = nil
        chatTopicPrefetchTargetChatKey = nil
        feedPreloadTask?.cancel()
        feedPreloadTask = nil
        feedDiskHydrationTask?.cancel()
        feedDiskHydrationTask = nil
        drawerPrewarmTask?.cancel()
        drawerPrewarmTask = nil
        for entry in inFlightChatRefreshTasks.values { entry.task.cancel() }
        inFlightChatRefreshTasks.removeAll()
        for entry in inFlightTopicRefreshTasks.values { entry.task.cancel() }
        inFlightTopicRefreshTasks.removeAll()
        for task in inFlightTopicDiskHydrationTasks.values { task.cancel() }
        inFlightTopicDiskHydrationTasks.removeAll()
        for task in inFlightChatHydrationTasks.values { task.cancel() }
        inFlightChatHydrationTasks.removeAll()
        CachedMarkdownParser.shared.clearAll()
        for task in selectionSyncTasksByAgent.values { task.cancel() }
        selectionSyncTasksByAgent.removeAll()
        for task in topicPinSyncTasksByKey.values { task.cancel() }
        topicPinSyncTasksByKey.removeAll()
        invalidateAllProjections()
        await retiredMedia.clear()
        media = LeverImagePipeline()
    }

    // MARK: - Push Settings, Diagnostics & Desktop-Active Silent Policy

    func refreshNotificationDiagnostics() async {
        let settings = await UNUserNotificationCenter.current().notificationSettings()
        if systemNotificationStatus != settings.authorizationStatus {
            systemNotificationStatus = settings.authorizationStatus
        }
        let laEnabled = ActivityAuthorizationInfo().areActivitiesEnabled
        if systemLiveActivitiesEnabled != laEnabled {
            systemLiveActivitiesEnabled = laEnabled
        }
    }

    func syncPushStateOnForeground(reconcileLiveActivity: Bool = true) async {
        guard isPaired else { return }
        await refreshPushSettings(reconcileLiveActivity: reconcileLiveActivity)
        let hasPushChannel = pushSettings.available || pushTargets.anyAvailable
        if (pushSettings.enabled || coreStatus.pushEnabled == true || pushRegistrationFailed),
           hasPushChannel,
           systemNotificationStatus == .authorized {
            UIApplication.shared.registerForRemoteNotifications()
        }
        if reconcileLiveActivity {
            updateLiveActivity()
        }
        syncAppIconBadge()
    }

    func syncAppIconBadge() {
        let count = max(0, cachedTotalPending + cachedTotalUnread)
        guard count != lastAppliedBadgeCount else { return }
        lastAppliedBadgeCount = count
        Task {
            try? await UNUserNotificationCenter.current().setBadgeCount(count)
        }
    }

    func refreshPushSettings(reconcileLiveActivity: Bool = true) async {
        guard isPaired else { return }
        if let targets: PushTargets = try? await bridge.request("GET", path: "/native/push/targets") {
            if pushTargets != targets {
                pushTargets = targets
                if let encoded = try? JSONEncoder().encode(targets) {
                    UserDefaults.standard.set(encoded, forKey: "lever.pushTargets")
                }
            }
        }
        if let settings: PushSettings = try? await bridge.request("GET", path: "/native/push") {
            if pushSettings != settings {
                pushSettings = settings
            }
            isApplyingRemotePushSettings = true
            defer { isApplyingRemotePushSettings = false }
            if settings.enabled {
                if let remoteSilence = settings.silenceWhenDesktopActive, silenceWhenDesktopActive != remoteSilence {
                    silenceWhenDesktopActive = remoteSilence
                }
                if let remoteReq = settings.notifyRequests, notifyRequests != remoteReq {
                    notifyRequests = remoteReq
                }
                if let remoteAlerts = settings.notifyAlerts, notifyAlerts != remoteAlerts {
                    notifyAlerts = remoteAlerts
                }
                if let remoteRes = settings.notifyResults, notifyResults != remoteRes {
                    notifyResults = remoteRes
                }
                if let remoteFail = settings.notifyFailures, notifyFailures != remoteFail {
                    notifyFailures = remoteFail
                }
            }
            if settings.available {
                if let remoteModeRaw = settings.liveActivityMode,
                   let remoteMode = LiveActivityMode(rawValue: remoteModeRaw),
                   liveActivityMode != remoteMode {
                    liveActivityMode = remoteMode
                }
                if let remoteLaSilence = settings.liveActivitySilence, liveActivitySilence != remoteLaSilence {
                    liveActivitySilence = remoteLaSilence
                }
            }
            if reconcileLiveActivity {
                updateLiveActivity()
            }
        }
    }

    func setSilenceWhenDesktopActive(_ enabled: Bool) async {
        silenceWhenDesktopActive = enabled
        await syncPushPreferences()
    }

    func syncPushPreferences() async {
        guard isPaired else { return }
        let body = PushPreferencesRequest(
            silenceWhenDesktopActive: silenceWhenDesktopActive,
            notifyRequests: notifyRequests,
            notifyAlerts: notifyAlerts,
            notifyResults: notifyResults,
            notifyFailures: notifyFailures,
            liveActivityMode: liveActivityMode.rawValue,
            liveActivitySilence: liveActivitySilence
        )
        if let updated: PushSettings = try? await bridge.request("PATCH", path: "/native/push", body: body) {
            pushSettings = updated
        }
    }

    func setPushEnabled(_ enabled: Bool) async {
        pushErrorMessage = nil
        pushRegistrationFailed = false
        if !enabled {
            do {
                try await bridge.disablePush()
                coreStatus = try await bridge.status()
                await refreshPushSettings()
                updateLiveActivity()
            } catch {
                pushErrorMessage = error.localizedDescription
                errorMessage = error.localizedDescription
            }
            return
        }
        guard pushSettings.available || pushTargets.anyAvailable else {
            pushErrorMessage = L(
                "请先登录 Lever Cloud 以启用加密推送（或在直连主机数据目录配置 push.json 后重启）",
                "Sign in to Lever Cloud to enable encrypted push (or add push.json in your host data directory and restart)"
            )
            return
        }
        do {
            let center = UNUserNotificationCenter.current()
            let granted = try await center.requestAuthorization(options: [.alert, .badge, .sound])
            await refreshNotificationDiagnostics()
            guard granted else {
                pushErrorMessage = L(
                    "系统通知权限未开启，请前往「设置 → 通知」允许 Lever 发送通知",
                    "Notifications are disabled. Allow Lever notifications in Settings → Notifications."
                )
                return
            }
            UIApplication.shared.registerForRemoteNotifications()
        } catch {
            pushErrorMessage = error.localizedDescription
            errorMessage = error.localizedDescription
        }
    }

    @discardableResult
    func requestLocalNotificationAuthorization() async -> Bool {
        do {
            let granted = try await UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .badge, .sound])
            await refreshNotificationDiagnostics()
            if !granted {
                pushErrorMessage = L(
                    "系统通知权限未开启，请前往「设置 → 通知」允许 Lever 发送通知",
                    "Notifications are disabled. Allow Lever notifications in Settings → Notifications."
                )
            } else {
                pushErrorMessage = nil
            }
            return granted
        } catch {
            pushErrorMessage = error.localizedDescription
            return false
        }
    }

    func sendTestPush() async {
        guard isPaired else { return }
        guard !isTestingPush else { return }
        isTestingPush = true
        pushErrorMessage = nil
        pushRegistrationFailed = false
        defer { isTestingPush = false }
        do {
            try await bridge.requestVoid("POST", path: "/native/push/test")
            showBanner(L("测试通知已发出，请留意系统横幅", "Test notification sent. Watch for the system banner."))
        } catch {
            pushErrorMessage = L(
                "测试通知发送失败：\(error.localizedDescription)",
                "Failed to send test notification: \(error.localizedDescription)"
            )
        }
    }

    // MARK: - Helpers

    func recordScriptNotificationIfUnseen(_ id: String) -> Bool {
        let trimmed = id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return true }
        guard seenScriptNotificationIDs.insert(trimmed).inserted else { return false }
        seenScriptNotificationOrder.append(trimmed)
        if seenScriptNotificationOrder.count > 256 {
            let oldest = seenScriptNotificationOrder.removeFirst()
            seenScriptNotificationIDs.remove(oldest)
        }
        return true
    }

    func handleScriptNotification(
        deviceId: String?,
        chatId: String?,
        sessionId: String?,
        conversation: PeerSignalConversation?,
        notice: PeerScriptNotification
    ) {
        guard isSceneActive else { return }
        guard recordScriptNotificationIfUnseen(notice.id) else { return }
        let title = notice.title.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = notice.body?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let message: String
        if !title.isEmpty && !body.isEmpty {
            message = "\(title) · \(body)"
        } else if !title.isEmpty {
            message = title
        } else if !body.isEmpty {
            message = body
        } else {
            return
        }

        let devId = (deviceId ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let cid = (chatId ?? conversation?.chatId ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let rawSid = (sessionId ?? conversation?.id ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let index = devId.isEmpty ? [] : mergedIndex(for: devId)
        let topicId: String? = {
            if conversation?.kind == "topic", !conversation!.id.isEmpty {
                return conversation!.id
            }
            guard !rawSid.isEmpty else { return nil }
            if let rec = index.first(where: { $0.kind == "session" && $0.id == rawSid }) {
                return rec.type == "topic" ? rec.id : nil
            }
            return nil
        }()

        let viewingSame = !devId.isEmpty && !cid.isEmpty && isViewingConversation(
            deviceId: devId,
            chatId: cid,
            sessionId: topicId
        )
        let isError = notice.severity == "error"
        if isError {
            Haptics.error()
        } else {
            Haptics.light()
        }

        let canOpen = !viewingSame && !devId.isEmpty && !cid.isEmpty
        showBanner(
            message,
            actionLabel: canOpen ? L("查看", "Open") : nil,
            duration: isError ? 6.5 : 5.0,
            tone: isError ? .error : .info,
            action: canOpen ? { [weak self] in
                self?.highlightedNoticeId = notice.id
                self?.openConversationFromNotice(
                    deviceId: devId,
                    chatId: cid,
                    topicId: topicId,
                    agentIdHint: conversation?.agentId
                )
            } : nil
        )
    }

    private func openConversationFromNotice(
        deviceId: String,
        chatId: String,
        topicId: String?,
        agentIdHint: String?
    ) {
        let index = mergedIndex(for: deviceId)
        let chatRec = index.first { $0.kind == "chat" && $0.id == chatId }
        let isPrivate = chatRec?.isPrivate ?? false
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let agentId: String = {
            if let aid = agentIdHint, !aid.isEmpty { return aid }
            if let aid = chatRec?.agentId, !aid.isEmpty { return aid }
            if let stagedChat = chatRecordsByKey[key]?.first(where: { $0.kind == "chat" && $0.id == chatId }),
               let aid = stagedChat.agentId, !aid.isEmpty {
                return aid
            }
            return "__chat:\(chatId)"
        }()

        activeChatKey = key
        activeTopicId = topicId
        if let topicId {
            prepareTopicForOpen(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                topicId: topicId
            )
        } else {
            prepareChatForOpen(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate
            )
        }
        pendingNavigationRoute = ChatRoute(
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            isPrivate: isPrivate,
            initialTopicId: topicId
        )
    }

    func showBanner(_ message: String) {
        showBanner(message, actionLabel: nil, duration: 2.6, tone: .standard, action: nil)
    }

    func showBanner(
        _ message: String,
        actionLabel: String?,
        duration: Double = 4.2,
        tone: BannerTone = .standard,
        action: (() -> Void)?
    ) {
        bannerTask?.cancel()
        bannerActionHandler = action
        withAnimation(.easeOut(duration: 0.2)) {
            lastSyncBanner = message
            lastSyncBannerTone = tone
            lastSyncBannerActionLabel = action != nil ? actionLabel : nil
        }
        let nanos = UInt64(max(1.0, duration) * 1_000_000_000)
        bannerTask = Task {
            try? await Task.sleep(nanoseconds: nanos)
            if !Task.isCancelled {
                bannerActionHandler = nil
                withAnimation(.easeOut(duration: 0.2)) {
                    lastSyncBanner = nil
                    lastSyncBannerTone = .standard
                    lastSyncBannerActionLabel = nil
                }
            }
        }
    }

    func triggerBannerAction() {
        let handler = bannerActionHandler
        bannerTask?.cancel()
        bannerActionHandler = nil
        withAnimation(.easeOut(duration: 0.18)) {
            lastSyncBanner = nil
            lastSyncBannerTone = .standard
            lastSyncBannerActionLabel = nil
        }
        handler?()
    }

    func urlEncode(_ value: String) -> String {
        value.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) ?? value
    }

    func savedScrollState(forKey key: String) -> SavedTimelineScrollState? {
        guard !key.isEmpty else { return nil }
        return savedScrollStateByKey[key]
    }

    func saveScrollState(_ state: SavedTimelineScrollState, forKey key: String) {
        guard !key.isEmpty else { return }
        if state.isAtBottom {
            savedScrollStateByKey[key] = SavedTimelineScrollState(
                isAtBottom: true,
                anchorViewID: nil,
                anchorOffsetFromTop: 0,
                activitySequence: state.activitySequence,
                tailViewID: state.tailViewID
            )
        } else if let anchor = state.anchorViewID, !anchor.isEmpty {
            savedScrollStateByKey[key] = SavedTimelineScrollState(
                isAtBottom: false,
                anchorViewID: anchor,
                anchorOffsetFromTop: state.anchorOffsetFromTop,
                activitySequence: state.activitySequence,
                tailViewID: state.tailViewID
            )
        }
    }

    func clearSavedScrollState(forKey key: String) {
        guard !key.isEmpty else { return }
        savedScrollStateByKey.removeValue(forKey: key)
    }
}
