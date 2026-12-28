import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Scheme A Chat Detail:
/// - Native left-edge swipe back (`InteractivePopEnabler`) + native Liquid Glass tab bar auto-hide
/// - Zero-stutter isolated right-edge swipe drawer (`RightEdgeDrawerOverlay`) with un-cleared & cleared Topics/Chats
/// - True backend + local progressive history loading (handles 300MB+ chats in <20ms)
/// - Desktop-aligned Composer defaulting to Topic mode (`话题`) with Multi-Provider Picker, Photos/Files, `@` Mentions & `/` Skills
struct ChatDetailView: View {
    @Bindable var store: LeverStore
    let route: ChatRoute
    let onOpenTopic: (TopicRoute) -> Void
    var works: WorksStore? = nil
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    var onOpenAutomationRun: ((RunRoute) -> Void)? = nil
    var onOpenChat: ((ChatRoute) -> Void)? = nil
    var onLiveChatRouteChange: ((ChatRoute) -> Void)? = nil
    var onBottomBarHeightChange: ((CGFloat) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var currentScope: ChatViewScope
    @State private var currentChatId: String?
    @State private var currentIsPrivate: Bool = false
    @State private var topicFilter: TopicStatusFilter = .all
    @State private var isVisible = false

    init(
        store: LeverStore,
        route: ChatRoute,
        onOpenTopic: @escaping (TopicRoute) -> Void,
        works: WorksStore? = nil,
        onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil,
        onOpenAutomationRun: ((RunRoute) -> Void)? = nil,
        onOpenChat: ((ChatRoute) -> Void)? = nil,
        onLiveChatRouteChange: ((ChatRoute) -> Void)? = nil,
        onBottomBarHeightChange: ((CGFloat) -> Void)? = nil
    ) {
        self.store = store
        self.route = route
        self.onOpenTopic = onOpenTopic
        self.works = works
        self.onOpenAutomationPlan = onOpenAutomationPlan
        self.onOpenAutomationRun = onOpenAutomationRun
        self.onOpenChat = onOpenChat
        self.onLiveChatRouteChange = onLiveChatRouteChange
        self.onBottomBarHeightChange = onBottomBarHeightChange
        let canonical = store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId)
        let resolvedChatId: String? = (route.chatId?.isEmpty == false) ? route.chatId : canonical?.chatId
        let resolvedIsPrivate: Bool = (route.chatId?.isEmpty == false) ? route.isPrivate : (canonical?.isPrivate ?? false)
        _currentScope = State(initialValue: resolvedChatId != nil ? .chat : .newChat)
        _currentChatId = State(initialValue: resolvedChatId)
        _currentIsPrivate = State(initialValue: resolvedIsPrivate)
        let initialKey = resolvedChatId.map { store.chatDraftKey(deviceId: route.deviceId, chatId: $0) }
            ?? store.newChatDraftKey(deviceId: route.deviceId, agentId: route.agentId)
        if let draft = store.composerDraft(forKey: initialKey) {
            _composerText = State(initialValue: draft.text)
            _composeNewTopic = State(initialValue: route.startWithNewTopic ? true : draft.composeNewTopic)
            _sideModeEnabled = State(initialValue: draft.side == true)
            _selectedWorkingCopyId = State(initialValue: draft.workingCopyId)
            _draftReferences = State(initialValue: draft.references)
            _draftAttachments = State(initialValue: draft.attachments.map(DraftAttachmentItem.fromPersisted))
            _afterRunIds = State(initialValue: draft.afterRunIds)
            _comparisonSlots = State(initialValue: draft.effectiveComparisonSlots)
            _comparisonMode = State(initialValue: draft.comparisonMode ?? ComparisonModePreference.saved() ?? "worktree")
            _comparisonSharedScope = State(initialValue: draft.comparisonSharedScope ?? false)
        } else {
            _composeNewTopic = State(initialValue: route.startWithNewTopic)
        }

        if let cid = resolvedChatId {
            _awaitingFreshUnreadFetch = State(initialValue: true)
            let snap = store.timelineSnapshot(deviceId: route.deviceId, chatId: cid, isPrivate: resolvedIsPrivate)
            let initialMain = snap.mainSession ?? store.mergedIndex(for: route.deviceId).first {
                $0.kind == "session" && $0.chatId == cid && $0.type == "main"
            }
            var armedInitialUnread = false
            if let main = initialMain {
                let preRead = store.effectiveReadCursor(deviceId: route.deviceId, session: main)
                let unreadSeq = main.unreadSequence ?? 0
                _openUnreadBaseline = State(initialValue: OpenUnreadBaseline(
                    sessionId: main.id,
                    readCursor: preRead
                ))
                if unreadSeq > preRead {
                    armedInitialUnread = true
                    var pending = PendingUnreadStart(
                        sessionId: main.id,
                        readCursor: preRead,
                        unreadSequence: unreadSeq
                    )
                    let cachedMainRuns = snap.entries.compactMap { entry -> ArchiveRecord? in
                        if case .mainRun(let run, _) = entry { return run }
                        return nil
                    }
                    let match = pickFirstUnreadRun(runs: cachedMainRuns, readCursor: preRead)
                    if match.matched, let target = match.run {
                        let entryID = "run:\(target.id)"
                        let targetViewID = store.stableViewID(for: entryID)
                        pending.alignedRunId = target.id
                        _unreadAnchorID = State(initialValue: targetViewID)
                        _unreadAnchorOffsetFromTop = State(initialValue: unreadStartAnchorOffsetFromTop)
                        _unreadAnchorRequest = State(initialValue: 1)
                        if let idx = snap.entries.firstIndex(where: { $0.id == entryID }) {
                            let needed = min(snap.entries.count, snap.entries.count - idx + 2)
                            if needed > Self.initialVisibleEntryLimit {
                                _visibleEntryLimit = State(initialValue: needed)
                            }
                        }
                    }
                    _pendingUnread = State(initialValue: pending)
                    _positionedByUnreadStart = State(initialValue: true)
                }
            } else {
                _openUnreadBaseline = State(initialValue: OpenUnreadBaseline(sessionId: nil, readCursor: 0))
            }
            if !armedInitialUnread {
                let initialScrollKey = store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: route.isPrivate)
                let initialUnreadSeq = initialMain?.unreadSequence ?? 0
                let initialTailID = snap.entries.last.map { store.stableViewID(for: $0.id) }
                if let saved = store.savedScrollState(forKey: initialScrollKey) {
                    if !saved.isFresh(activitySequence: initialUnreadSeq, tailViewID: initialTailID) {
                        store.clearSavedScrollState(forKey: initialScrollKey)
                    } else if !saved.isAtBottom,
                              let savedID = saved.anchorViewID,
                              let idx = snap.entries.firstIndex(where: { store.stableViewID(for: $0.id) == savedID }) {
                        _unreadAnchorID = State(initialValue: savedID)
                        _unreadAnchorOffsetFromTop = State(initialValue: saved.anchorOffsetFromTop)
                        _unreadAnchorRequest = State(initialValue: 1)
                        let needed = min(snap.entries.count, snap.entries.count - idx + 4)
                        if needed > Self.initialVisibleEntryLimit {
                            _visibleEntryLimit = State(initialValue: needed)
                        }
                    }
                }
            }
        } else {
            _awaitingFreshUnreadFetch = State(initialValue: false)
        }
    }

    private static let initialVisibleEntryLimit = 30

    // Progressive history loading
    @State private var visibleEntryLimit: Int = ChatDetailView.initialVisibleEntryLimit

    // Isolated drawer controller (progress lives strictly on backdrop/slide modifiers for 120fps)
    @State private var drawerController = RightEdgeDrawerController()
    @State private var pendingSwitchTask: Task<Void, Never>? = nil
    @State private var deferredMarkReadTask: Task<Void, Never>? = nil

    // Desktop-aligned Composer state (Default: Topic mode!)
    @State private var composerText = ""
    @State private var composeNewTopic = false
    @State private var sideModeEnabled = false
    @State private var selectedProviderId: String?
    @State private var selectedModelId: String?
    @State private var selectedEffort: String?
    @State private var selectedSpeed: String?
    @State private var selectedPermission: String?
    @State private var isUpdatingPermission = false
    @State private var selectedWorkingCopyId: String?
    @State private var draftAttachments: [DraftAttachmentItem] = []
    @State private var attachmentUploadTasks: [UUID: Task<Void, Never>] = [:]
    @State private var draftReferences: [MessageReference] = []
    @State private var afterRunIds: [String]? = nil
    @State private var showWaitRunPicker = false
    @State private var comparisonSlots: [ComparisonDraftSlot]? = nil
    @State private var comparisonMode: String = ComparisonModePreference.saved() ?? "worktree"
    @State private var comparisonScopeInfo: ComparisonScopeInfo? = nil
    @State private var comparisonSharedScope = false
    @State private var showComparisonAgentPicker = false
    @State private var comparisonModelPickerSlotId: String? = nil
    @State private var editingQueuedRun: ArchiveRecord? = nil
    @State private var editingSentRun: ArchiveRecord? = nil
    @State private var quotedMessage: MessageQuote? = nil
    @State private var forwardRequest: ForwardMessageRequest? = nil
    @State private var renameTarget: RenameConversationTarget? = nil
    @State private var preEditDraft: ComposerDraft? = nil
    @State private var showModelPicker = false
    @State private var restoreFocusAfterModelPicker = false
    @State private var isModelPickerTransitioning = false
    @State private var showExpandedComposer = false
    @State private var activePeekItem: DelegationPeekItem? = nil
    @State private var activeSubagentSheet: SubagentInspectSheetItem? = nil
    @State private var inspectingAgentRef: CreatedAgentRef? = nil
    @State private var showPhotoPicker = false
    @State private var pickedPhotos: [PhotosPickerItem] = []
    @State private var showFileImporter = false
    @State private var showMentionSheet = false
    @State private var showDraftsSheet = false
    @State private var sourceNoteDraft: (noteId: String, rawSection: String)? = nil
    @State private var suggestionDismissed = false
    @State private var isSending = false
    @State private var inlineError: String?
    @State private var followRequest = 0
    @State private var animatedFollowRequest = 0
    @State private var initialLoadFinished = false
    @State private var arrivalState = TimelineArrivalState()
    @State private var openUnreadBaseline: OpenUnreadBaseline?
    @State private var pendingUnread: PendingUnreadStart?
    @State private var unreadAnchorID: String?
    @State private var unreadAnchorOffsetFromTop: CGFloat = 0
    @State private var unreadAnchorRequest = 0
    @State private var positionedByUnreadStart = false
    @State private var lastAllEntriesCount = 0
    @State private var lastAllEntriesTailID: String? = nil
    @State private var awaitingFreshUnreadFetch = false
    @State private var wasCoveredOrHidden = false
    @State private var inputFocused = false
    @State private var composerController = MarkdownEditorController()
    @State private var showMasterPendingSheet = false
    @State private var masterPendingInitialFilter: MasterAttentionFilter = .all
    @State private var showMasterHistorySheet = false
    @State private var showMasterPadSheet = false
    @State private var showMasterProfileSheet = false
    @State private var isResettingContext = false
    @State private var undoingContextResetId: String? = nil

    private var isMasterChat: Bool {
        MasterAgentIdentity.isMasterAgent(store: store, deviceId: route.deviceId, agentId: route.agentId)
    }

    private var masterAttentionSnapshot: MasterAttentionSnapshot {
        guard isMasterChat else { return .empty }
        return MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
    }

    private var isAllTopicsMode: Bool {
        false
    }

    private var canonicalMainChatTarget: (chatId: String, isPrivate: Bool)? {
        store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var isViewingLegacyChat: Bool {
        guard let cid = currentChatId, !cid.isEmpty,
              let canonical = canonicalMainChatTarget else {
            return false
        }
        return cid != canonical.chatId
    }

    private var agentTopicsSnap: AgentTopicsSnapshot {
        guard isAllTopicsMode else { return .empty }
        return store.agentTopicsSnapshot(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var effectiveSendChatId: String? {
        isAllTopicsMode ? agentTopicsSnap.defaultSendChatId : currentChatId
    }

    private var effectiveSendChatIsPrivate: Bool {
        isAllTopicsMode ? agentTopicsSnap.defaultSendChatIsPrivate : currentIsPrivate
    }

    private var effectiveComposeNewTopic: Bool {
        isAllTopicsMode ? true : composeNewTopic
    }

    private func draftKey(forChatId chatId: String?) -> String {
        if let chatId, !chatId.isEmpty {
            return store.chatDraftKey(deviceId: route.deviceId, chatId: chatId)
        }
        return store.newChatDraftKey(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var activeDraftKey: String {
        draftKey(forChatId: effectiveSendChatId)
    }

    private var activeChatTaskKey: String {
        switch currentScope {
        case .allTopics:
            return "\(route.deviceId)|all|\(route.agentId)"
        case .chat:
            if let cid = currentChatId {
                return store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
            }
            return "\(route.deviceId)|new|\(route.agentId)"
        case .newChat:
            return "\(route.deviceId)|new|\(route.agentId)"
        }
    }

    private var navigationBarTitle: String {
        isViewingLegacyChat ? currentChatTitle : agentName
    }

    private var hasDrawerUnreadDot: Bool {
        if isAllTopicsMode {
            return agentTopicsSnap.hasAnyUnread
        }
        return snapshot.topics.contains(where: \.isUnread)
            || store.hasOtherUnreadForAgentDrawer(
                deviceId: route.deviceId,
                agentId: route.agentId,
                excludingChatId: currentChatId
            )
    }

    private var agentRecord: ArchiveRecord? {
        store.agentRecord(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var agentName: String {
        if let title = agentRecord?.title, !title.isEmpty { return title }
        if let title = snapshot.chatTitleFromDetail, !title.isEmpty { return title }
        return L("Agent 对话", "Agent Chat")
    }

    private var currentChatTitle: String {
        guard currentChatId != nil else { return L("新对话", "New Chat") }
        if let title = snapshot.chatTitleFromDetail, !title.isEmpty {
            return title
        }
        return agentName
    }

    private var agentSeed: String {
        "\(route.deviceId):\(route.agentId)"
    }

    private var snapshot: TimelineSnapshot {
        guard let cid = currentChatId else { return .empty }
        return store.timelineSnapshot(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var localChildRequestsByRun: [String: [ArchiveRecord]] {
        guard currentChatId != nil else { return [:] }
        return snapshot.allRequestsByRun
    }

    private var mainSessionDelegations: [DelegatedRunSpec] {
        guard let outgoing = snapshot.delegations?.outgoing, !outgoing.isEmpty else { return [] }
        let mainSessId = snapshot.mainSession?.id
        var visitedParentIds = Set<String>()
        var out: [DelegatedRunSpec] = []
        for run in mainRuns {
            guard visitedParentIds.insert(run.id).inserted,
                  let list = outgoing[run.id], !list.isEmpty else { continue }
            out.append(contentsOf: list)
        }
        if let mainSessId {
            for parentRunId in outgoing.keys.sorted() where !visitedParentIds.contains(parentRunId) {
                if let list = outgoing[parentRunId] {
                    out.append(contentsOf: list.filter { $0.parentSessionId == mainSessId })
                }
            }
        }
        return out
    }

    private func relevantChildRequests(for delegations: [DelegatedRunSpec]) -> [String: [ArchiveRecord]] {
        guard !delegations.isEmpty else { return [:] }
        let all = localChildRequestsByRun
        guard !all.isEmpty else { return [:] }
        var filtered: [String: [ArchiveRecord]] = [:]
        for d in delegations where !d.runId.isEmpty {
            if let reqs = all[d.runId], !reqs.isEmpty {
                filtered[d.runId] = reqs
            }
        }
        return filtered
    }

    private var isLoadingCurrentChat: Bool {
        if isAllTopicsMode {
            return store.isLoadingAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
        }
        guard let cid = currentChatId else { return false }
        return store.isLoadingChat(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var isSyncingCurrentChat: Bool {
        if isAllTopicsMode {
            return store.isLoadingAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
        }
        guard let cid = currentChatId else { return false }
        return store.isSyncingChat(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var hasMainTailInMemory: Bool {
        if isAllTopicsMode { return true }
        guard let cid = currentChatId else { return true }
        return store.hasChatTailInMemory(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var shouldShowPartialSkeleton: Bool {
        if isAllTopicsMode { return false }
        guard currentChatId != nil, !hasMainTailInMemory, !initialLoadFinished else { return false }
        if mainRuns.isEmpty {
            let expectedMainReplies = snapshot.mainSession?.replyCount ?? 0
            if expectedMainReplies > 0 { return true }
            if allTimelineEntries.isEmpty { return true }
        }
        return false
    }

    private var currentChatLoadError: String? {
        if isAllTopicsMode {
            return store.agentTopicsLoadError(deviceId: route.deviceId, agentId: route.agentId)
        }
        guard let cid = currentChatId else { return nil }
        return store.chatLoadError(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var hasMoreRemoteMain: Bool {
        if isAllTopicsMode {
            return store.hasMoreRemoteAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
        }
        guard let cid = currentChatId else { return false }
        return store.hasMoreMainRuns(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private var isLoadingOlder: Bool {
        if isAllTopicsMode {
            return store.isLoadingOlderAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
        }
        guard let cid = currentChatId else { return false }
        return store.isLoadingOlderChat(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
    }

    private struct DisplayEntry: Identifiable, Equatable, TimelineHeightVaryingItem {
        let id: String
        let entry: TimelineEntry
        let agentName: String
        let agentAvatar: String?
        let agentAvatarSpec: AvatarSpec?
        let agentRoots: [WorkspaceRoot]
        let primaryRootId: String?
        let isBusy: Bool
        let isSessionCleared: Bool
        let foldedCleared: Bool
        let watchSummary: SessionWatchSummary?
        let canRetry: Bool
        let syncTransition: RunSyncTransition?
        let lazySteps: [RunItem]?
        let isLoadingSteps: Bool
        let delegatedRuns: [DelegatedRunSpec]
        let localChildRequests: [String: [ArchiveRecord]]
        let comparisonResults: [ComparisonResultItem]
        let isLoadingComparison: Bool
        let comparisonError: String?
        let shouldAnimate: Bool
        let shouldHighlight: Bool

        var timelineHeightKey: String {
            foldedCleared ? "\(id)\u{1F}folded" : id
        }

        var timelineEstimatedHeight: CGFloat? {
            if case .contextReset = entry { return 44 }
            return foldedCleared ? 36 : nil
        }
    }

    private var allTimelineEntries: [TimelineEntry] {
        if isAllTopicsMode {
            let entries = agentTopicsSnap.entries
            guard topicFilter != .all else { return entries }
            return entries.filter { entry in
                if case .topicCard(let topic) = entry {
                    return topic.matches(filter: topicFilter)
                }
                return true
            }
        }
        if let cid = currentChatId {
            let entries = snapshot.entries
            if let floor = store.chatContiguousMinSequence(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate) {
                let filtered = entries.filter { entry in
                    guard let seq = entry.sortSequence, seq > 0 else { return true }
                    return seq >= floor
                }
                if !filtered.isEmpty { return filtered }
            }
            return entries
        }
        return store.newChatPendingEntries(
            deviceId: route.deviceId,
            agentId: route.agentId,
            isPrivate: currentIsPrivate
        )
    }

    private var visibleEntries: [TimelineEntry] { visibleTimeline.entries }

    private var visibleTimeline: (entries: [TimelineEntry], embedded: [String: TopicSummary]) {
        let all = allTimelineEntries
        let window = all.count <= visibleEntryLimit ? all : Array(all.suffix(visibleEntryLimit))
        guard !isAllTopicsMode, let outgoing = snapshot.delegations?.outgoing, !outgoing.isEmpty else {
            return (window, [:])
        }
        // Keep the standalone card until the parent is in the loaded window.
        let parents = Set(window.compactMap { entry -> String? in
            if case .mainRun(let run, _) = entry { return run.id }
            return nil
        })
        var embedded: [String: TopicSummary] = [:]
        let entries = window.filter { entry in
            guard case .topicCard(let topic) = entry,
                  let parent = topic.opening?.originRunId, parents.contains(parent),
                  outgoing[parent]?.contains(where: {
                      $0.isBackgroundTopic && $0.chatId == topic.chatId && $0.sessionId == topic.id
                  }) == true else { return true }
            embedded[topic.id] = topic
            return false
        }
        return (entries, embedded)
    }

    private var displayEntries: [DisplayEntry] {
        if shouldShowPartialSkeleton { return [] }
        let (entries, embedded) = visibleTimeline
        guard !entries.isEmpty else { return [] }
        let viewIDs = entries.map { store.stableViewID(for: $0.id) }
        let childRequestsByRun = localChildRequestsByRun
        let lastMainRunId = mainRuns.last?.id
        let mainCleared = snapshot.mainSession.map {
            store.isSessionCleared(deviceId: route.deviceId, session: $0)
        } ?? false
        let shouldFoldCleared = isAllTopicsMode && topicFilter == .all && store.foldClearedTopics
        let outgoingDelegations = snapshot.delegations?.outgoing
        let curAgentName = agentName
        let curAvatar = agentRecord?.avatar
        let curAvatarSpec = agentRecord?.avatarSpec
        let curRoots = agentRecord?.workspaceRoots ?? []
        let curPrimaryRootId = agentRecord?.primaryRootId

        return entries.enumerated().map { idx, entry in
            let viewID = viewIDs[idx]
            let shouldAnimate = arrivalState.shouldAnimateEntrance(
                for: viewID,
                at: idx,
                in: viewIDs,
                isVisible: isVisible,
                isLoadingOlder: isLoadingOlder
            )
            let shouldHighlight = arrivalState.shouldHighlightArrival(for: viewID)
            switch entry {
            case .mainRun(let run, _):
                let delegations = (outgoingDelegations?[run.id] ?? []).compactMap { item -> DelegatedRunSpec? in
                    guard item.isBackgroundTopic, let topic = embedded[item.sessionId] else { return item }
                    guard topic.opening?.originRunId == run.id, (item.turn ?? 1) == 1 else { return nil }
                    var card = item
                    if !topic.latestReplyIsUser, !topic.latestReplyText.isEmpty, !topic.runs.isEmpty {
                        card.summary = String(topic.latestReplyText.prefix(480))
                    }
                    if let latest = topic.activeRun ?? topic.runs.last, latest.localDelegation == true {
                        card.runId = latest.id
                        card.status = latest.status ?? item.status
                    }
                    return card
                }
                var relevantChildReqs: [String: [ArchiveRecord]] = [:]
                for d in delegations {
                    if !d.runId.isEmpty, let reqs = childRequestsByRun[d.runId], !reqs.isEmpty {
                        relevantChildReqs[d.runId] = reqs
                    }
                }
                let syncTransition: RunSyncTransition? = currentChatId.flatMap { cid in
                    store.runSyncTransition(
                        deviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: currentIsPrivate,
                        topicId: nil,
                        run: run
                    )
                }
                return DisplayEntry(
                    id: viewID,
                    entry: entry,
                    agentName: curAgentName,
                    agentAvatar: curAvatar,
                    agentAvatarSpec: curAvatarSpec,
                    agentRoots: curRoots,
                    primaryRootId: curPrimaryRootId,
                    isBusy: isSending,
                    isSessionCleared: mainCleared,
                    foldedCleared: false,
                    watchSummary: nil,
                    canRetry: run.id == lastMainRunId,
                    syncTransition: syncTransition,
                    lazySteps: store.runSteps(deviceId: route.deviceId, runId: run.id),
                    isLoadingSteps: store.isLoadingRunSteps(deviceId: route.deviceId, runId: run.id),
                    delegatedRuns: delegations,
                    localChildRequests: relevantChildReqs,
                    comparisonResults: [],
                    isLoadingComparison: false,
                    comparisonError: nil,
                    shouldAnimate: shouldAnimate,
                    shouldHighlight: shouldHighlight
                )
            case .topicCard(let topic):
                return DisplayEntry(
                    id: viewID,
                    entry: entry,
                    agentName: curAgentName,
                    agentAvatar: curAvatar,
                    agentAvatarSpec: curAvatarSpec,
                    agentRoots: [],
                    primaryRootId: nil,
                    isBusy: false,
                    isSessionCleared: false,
                    foldedCleared: shouldFoldCleared && topic.isCleared && topic.status != "sending",
                    watchSummary: works?.sessionWatchSummary(device: route.deviceId, sessionId: topic.id),
                    canRetry: false,
                    syncTransition: nil,
                    lazySteps: nil,
                    isLoadingSteps: false,
                    delegatedRuns: [],
                    localChildRequests: [:],
                    comparisonResults: [],
                    isLoadingComparison: false,
                    comparisonError: nil,
                    shouldAnimate: shouldAnimate,
                    shouldHighlight: shouldHighlight
                )
            case .comparisonCard(let comparison):
                return DisplayEntry(
                    id: viewID,
                    entry: entry,
                    agentName: curAgentName,
                    agentAvatar: curAvatar,
                    agentAvatarSpec: curAvatarSpec,
                    agentRoots: [],
                    primaryRootId: nil,
                    isBusy: isSending,
                    isSessionCleared: false,
                    foldedCleared: false,
                    watchSummary: nil,
                    canRetry: false,
                    syncTransition: nil,
                    lazySteps: nil,
                    isLoadingSteps: false,
                    delegatedRuns: [],
                    localChildRequests: [:],
                    comparisonResults: store.comparisonResults(deviceId: route.deviceId, comparisonId: comparison.id),
                    isLoadingComparison: store.isLoadingComparison(deviceId: route.deviceId, comparisonId: comparison.id),
                    comparisonError: store.comparisonError(deviceId: route.deviceId, comparisonId: comparison.id),
                    shouldAnimate: shouldAnimate,
                    shouldHighlight: shouldHighlight
                )
            case .contextReset:
                return DisplayEntry(
                    id: viewID,
                    entry: entry,
                    agentName: curAgentName,
                    agentAvatar: curAvatar,
                    agentAvatarSpec: curAvatarSpec,
                    agentRoots: [],
                    primaryRootId: nil,
                    isBusy: false,
                    isSessionCleared: false,
                    foldedCleared: false,
                    watchSummary: nil,
                    canRetry: false,
                    syncTransition: nil,
                    lazySteps: nil,
                    isLoadingSteps: false,
                    delegatedRuns: [],
                    localChildRequests: [:],
                    comparisonResults: [],
                    isLoadingComparison: false,
                    comparisonError: nil,
                    shouldAnimate: shouldAnimate,
                    shouldHighlight: false
                )
            }
        }
    }

    private var displayedEntryViewIDs: [String] {
        if shouldShowPartialSkeleton { return [] }
        return visibleEntries.map { store.stableViewID(for: $0.id) }
    }

    private var remainingOlderCount: Int {
        max(0, allTimelineEntries.count - visibleEntryLimit)
    }

    private var mainRuns: [ArchiveRecord] {
        snapshot.entries.compactMap { entry in
            if case .mainRun(let run, _) = entry { return run }
            return nil
        }
    }

    private var oldestPagedMainRunId: String? {
        let runs = mainRuns
        if let cid = currentChatId,
           let floor = store.chatContiguousMinSequence(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate),
           let firstInTail = runs.first(where: { ($0.sequence ?? Int64.max) >= floor }) {
            return firstInTail.id
        }
        return runs.first?.id
    }

    private var unreadEvalToken: String {
        let runs = mainRuns
        let maxUnread = runs.compactMap(\.unreadSequence).max() ?? 0
        return "\(currentChatId ?? "")|\(runs.count)|\(runs.first?.id ?? "")|\(runs.last?.id ?? "")|\(maxUnread)|\(awaitingFreshUnreadFetch)|\(hasMoreRemoteMain)|\(isLoadingOlder)|\(currentChatLoadError ?? "")"
    }

    private var latestEntryToken: String? {
        guard let last = visibleEntries.last else { return nil }
        switch last {
        case .mainRun(let run, let requests):
            let itemsLen = (run.items ?? []).reduce(0) { acc, item in
                acc + (item.text?.utf8.count ?? item.message?.input.utf8.count ?? 0)
            }
            return "run:\(run.id)|\(run.status ?? "")|\(itemsLen)|\(run.stepCount ?? 0)|\(run.error?.utf8.count ?? 0)|\(requests.count)"
        case .topicCard(let topic):
            return "topic:\(topic.id)|\(topic.status)|\(topic.replyCount)|\(topic.latestReplyText.utf8.count)|\(topic.pendingRequest?.id ?? "")"
        case .comparisonCard(let comp):
            let results = store.comparisonResults(deviceId: route.deviceId, comparisonId: comp.id)
            let doneCount = results.filter { $0.run.status == "completed" }.count
            return "comparison:\(comp.id)|\(results.count)|\(doneCount)"
        case .contextReset(let reset, _):
            return "context-reset:\(reset.id)"
        }
    }

    private var mainReadToken: String? {
        guard !isAllTopicsMode,
              let main = snapshot.mainSession,
              store.isSessionUnread(deviceId: route.deviceId, session: main) else { return nil }
        return "\(main.id):\(main.unreadSequence ?? 0):\(main.manualUnreadSequence ?? 0)"
    }

    private struct ComposerDefaults {
        let providerId: String?
        let modelId: String?
        let effort: String?
        let speed: String
        var permission: String? = nil
        let badgeText: String
        let isRemembered: Bool
    }

    private var latestMainRunSequence: Int64 {
        snapshot.entries.compactMap { entry -> Int64? in
            if case .mainRun(let run, _) = entry { return run.sequence }
            return nil
        }.max() ?? 0
    }

    private var composerDefaults: ComposerDefaults {
        let rememberedAgent = store.rememberedAgentSelection(
            deviceId: route.deviceId,
            agentId: route.agentId,
            agentRecord: agentRecord
        )
        if effectiveComposeNewTopic && !isSideMode {
            if let rem = rememberedAgent {
                return ComposerDefaults(
                    providerId: rem.provider.isEmpty ? nil : rem.provider,
                    modelId: rem.model.isEmpty ? nil : rem.model,
                    effort: rem.effort,
                    speed: rem.speed,
                    badgeText: L("上次选择", "Last used"),
                    isRemembered: true
                )
            }
            if agentRecord?.provider?.isEmpty == false || agentRecord?.model?.isEmpty == false {
                return ComposerDefaults(
                    providerId: agentRecord?.provider,
                    modelId: agentRecord?.model,
                    effort: agentRecord?.effort,
                    speed: agentRecord?.resolvedSpeed ?? "",
                    badgeText: L("默认", "Default"),
                    isRemembered: false
                )
            }
            return ComposerDefaults(
                providerId: snapshot.mainProvider,
                modelId: snapshot.mainModel,
                effort: snapshot.mainEffort,
                speed: snapshot.mainSpeed,
                badgeText: snapshot.mainModel != nil ? L("当前会话", "Current Chat") : L("默认", "Default"),
                isRemembered: false
            )
        } else {
            if let remSess = store.rememberedSessionSelection(
                deviceId: route.deviceId,
                sessionId: snapshot.mainSession?.id,
                latestRunSequence: latestMainRunSequence
            ) {
                return ComposerDefaults(
                    providerId: remSess.provider.isEmpty ? nil : remSess.provider,
                    modelId: remSess.model.isEmpty ? nil : remSess.model,
                    effort: remSess.effort,
                    speed: remSess.speed,
                    permission: remSess.resolvedPermission(sessionProvider: snapshot.mainProvider, sessionPermission: snapshot.mainPermission),
                    badgeText: L("上次选择", "Last used"),
                    isRemembered: true
                )
            }
            if snapshot.mainModel?.isEmpty == false {
                return ComposerDefaults(
                    providerId: snapshot.mainProvider ?? agentRecord?.provider,
                    modelId: snapshot.mainModel,
                    effort: snapshot.mainEffort,
                    speed: snapshot.mainSpeed,
                    permission: snapshot.mainPermission,
                    badgeText: L("当前会话", "Current Chat"),
                    isRemembered: false
                )
            }
            if let rem = rememberedAgent {
                return ComposerDefaults(
                    providerId: rem.provider.isEmpty ? nil : rem.provider,
                    modelId: rem.model.isEmpty ? nil : rem.model,
                    effort: rem.effort,
                    speed: rem.speed,
                    badgeText: L("上次选择", "Last used"),
                    isRemembered: true
                )
            }
            return ComposerDefaults(
                providerId: agentRecord?.provider,
                modelId: agentRecord?.model,
                effort: agentRecord?.effort,
                speed: agentRecord?.resolvedSpeed ?? "",
                badgeText: L("默认", "Default"),
                isRemembered: false
            )
        }
    }

    private var resolvedComposerModel: ResolvedComposerModel {
        let defs = composerDefaults
        return ResolvedComposerModel.resolve(
            providers: store.providerCatalogs(deviceId: route.deviceId, fallbackAgent: agentRecord),
            fallbackAgent: agentRecord,
            selectedProviderId: selectedProviderId,
            selectedModelId: selectedModelId,
            selectedEffort: selectedEffort,
            selectedSpeed: selectedSpeed,
            defaultProviderId: defs.providerId,
            defaultModelId: defs.modelId,
            defaultEffort: defs.effort,
            defaultSpeed: defs.speed
        )
    }

    private var effectiveProviderId: String? {
        resolvedComposerModel.providerId
    }

    private var effectiveProviderCatalog: ProviderCatalog? {
        resolvedComposerModel.providerCatalog
    }

    private var effectiveComposerPermission: String? {
        let globalMode = store.effectiveGlobalPermissionMode(for: route.deviceId)
        let cat = PermissionHelper.effectiveCatalog(
            for: effectiveProviderCatalog,
            fallbackProviderType: effectiveProviderId,
            globalMode: globalMode
        )
        if let explicit = selectedPermission, !explicit.isEmpty, cat.find(explicit) != nil {
            return explicit
        }
        let defs = composerDefaults
        let sameProvider = selectedProviderId == nil || selectedProviderId == defs.providerId
        if sameProvider, let dp = defs.permission, !dp.isEmpty, cat.find(dp) != nil {
            return dp
        }
        let resolved = cat.resolveAgentPolicy(agentRecord?.permission)
        return resolved.isEmpty ? nil : resolved
    }

    private var activeTrigger: ComposerTrigger? {
        guard inputFocused, !suggestionDismissed else { return nil }
        return ComposerTrigger.detect(in: composerText)
    }

    private var isComparing: Bool {
        comparisonSlots != nil && editingQueuedRun == nil
    }

    private var effectiveComparisonMode: String {
        guard comparisonScopeInfo?.hasGitRepo == true else { return "chat" }
        return comparisonMode
    }

    private var comparisonMaxSlots: Int {
        effectiveComparisonMode == "worktree" ? 4 : 16
    }

    private var canStartSide: Bool {
        guard !isAllTopicsMode,
              currentScope != .newChat,
              let cid = currentChatId, !cid.isEmpty,
              let main = snapshot.mainSession, !main.id.isEmpty,
              editingQueuedRun == nil,
              editingSentRun == nil,
              !isComparing,
              agentRecord?.archived != true else {
            return false
        }
        let hasSettled = mainRuns.contains { SideCommandParser.isSettledHistoryStatus($0.status) }
        let hasHandoff = main.handoffFrom != nil
        let hasOpening = main.opening?.trimmedBrief.isEmpty == false
        return hasSettled || hasHandoff || hasOpening || hasMoreRemoteMain
    }

    private var sidePrefix: SideCommandParser.Match {
        SideCommandParser.extract(from: composerText)
    }

    private var inlineSideMode: Bool {
        canStartSide
            && !sideModeEnabled
            && sidePrefix.matched
            && (sidePrefix.hasDelimiter || !draftAttachments.isEmpty || quotedMessage != nil)
    }

    private var isSideMode: Bool {
        canStartSide && !isComparing && (sideModeEnabled || inlineSideMode)
    }

    private var effectiveComposerText: String {
        (isSideMode && sidePrefix.matched) ? sidePrefix.text : composerText
    }

    private var bareSideCommand: Bool {
        canStartSide
            && !isComparing
            && sidePrefix.matched
            && effectiveComposerText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && draftAttachments.isEmpty
            && quotedMessage == nil
    }

    private var canResetContext: Bool {
        guard !effectiveComposeNewTopic,
              !isSideMode,
              !isComparing,
              editingQueuedRun == nil,
              editingSentRun == nil,
              agentRecord?.archived != true,
              store.hasNativeOwner(route.deviceId),
              let cid = currentChatId, !cid.isEmpty,
              let main = snapshot.mainSession, !main.id.isEmpty else {
            return false
        }
        let hasHistory = mainRuns.contains { SideCommandParser.isSettledHistoryStatus($0.status) }
            || main.handoffFrom != nil
            || main.opening?.trimmedBrief.isEmpty == false
            || hasMoreRemoteMain
        return hasHistory
    }

    private var bareContextResetMode: String? {
        guard canResetContext,
              draftAttachments.isEmpty,
              draftReferences.isEmpty,
              quotedMessage == nil else {
            return nil
        }
        let trimmed = composerText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if trimmed == "/new" { return "summary" }
        if trimmed == "/clear" { return "clear" }
        return nil
    }

    private var isWaitingAfter: Bool {
        afterRunIds != nil
    }

    private var availableComparisonAgents: [ArchiveRecord] {
        let all = store.mergedIndex(for: route.deviceId).filter { $0.kind == "agent" }
        let order = Dictionary(
            store.cachedFeedRows
                .filter { $0.device.id == route.deviceId }
                .enumerated()
                .map { ($1.agentId, $0) },
            uniquingKeysWith: { first, _ in first }
        )
        return all.sorted { a, b in
            let la = order[a.id] ?? Int.max
            let lb = order[b.id] ?? Int.max
            if la != lb { return la < lb }
            return (a.title ?? a.id).localizedStandardCompare(b.title ?? b.id) == .orderedAscending
        }
    }

    private var waitableRunCandidates: [WaitableRunCandidate] {
        store.listWaitableRuns(
            deviceId: route.deviceId,
            currentRoots: agentRecord?.workspaceRoots ?? [],
            excludeSessionId: (composeNewTopic || isSideMode) ? nil : snapshot.mainSession?.id,
            excludeRunId: editingQueuedRun?.id
        )
    }

    private var resolvedWaitingDependencies: [String: RunDependency] {
        var map: [String: RunDependency] = [:]
        for dep in editingQueuedRun?.waitingOn ?? [] {
            map[dep.runId] = dep
        }
        return map
    }

    private var activeMainRun: ArchiveRecord? {
        guard !effectiveComposeNewTopic, !isComparing, !isSideMode else { return nil }
        return snapshot.mainActiveRun
    }

    private var resumableMainRun: ArchiveRecord? {
        guard !effectiveComposeNewTopic, !isComparing, !isSideMode else { return nil }
        return snapshot.mainResumableRun
    }

    private var canSendWithPausedQueue: Bool {
        resumableMainRun?.status == "paused" && snapshot.mainSession?.queuePaused == true
    }

    private var isMainFollowUp: Bool {
        !effectiveComposeNewTopic && !isComparing && !isSideMode && editingQueuedRun == nil
            && (activeMainRun != nil || (!snapshot.mainQueuedRuns.isEmpty && !canSendWithPausedQueue))
    }

    private var canSteerMain: Bool {
        guard isMainFollowUp,
              !isWaitingAfter,
              !draftReferences.contains(where: isLeverMCPReference),
              let active = activeMainRun,
              (active.canSteer == true || active.steerPending == true),
              (active.status == "starting" || active.status == "running") else {
            return false
        }
        if let ap = active.provider, !ap.isEmpty, let ep = effectiveProviderId, !ep.isEmpty, ap != ep {
            return false
        }
        if let aPerm = active.permission, !aPerm.isEmpty,
           let ePerm = effectiveComposerPermission, !ePerm.isEmpty,
           aPerm != ePerm {
            return false
        }
        return true
    }

    var body: some View {
        let items = displayEntries
        let canLoadOlder = (isAllTopicsMode || currentChatId != nil) && (remainingOlderCount > 0 || hasMoreRemoteMain)
        ZStack(alignment: .trailing) {
            TimelineScaffold(
                conversationKey: activeChatTaskKey,
                items: items,
                latestToken: latestEntryToken,
                followRequest: followRequest,
                animatedFollowRequest: animatedFollowRequest,
                animateNewArrivals: arrivalState.baselineEstablished,
                isInitialLoadComplete: initialLoadFinished,
                hasMoreOlder: canLoadOlder,
                isLoadingOlder: isLoadingOlder,
                olderLoadError: canLoadOlder ? currentChatLoadError : nil,
                olderIdleLabel: loadOlderLabel,
                onLoadOlder: {
                    loadOlderChatHistory()
                },
                holdBottomFollow: pendingUnread != nil,
                anchorTargetID: unreadAnchorID,
                anchorOffsetFromTop: unreadAnchorOffsetFromTop,
                anchorRequest: unreadAnchorRequest,
                tapDismissKeyboardEnabled: inputFocused,
                onTapDismissKeyboard: {
                    guard inputFocused || composerController.isFocused else { return }
                    dismissComposerKeyboard()
                },
                onUserScrollInteraction: {
                    pendingUnread = nil
                    openUnreadBaseline = nil
                    positionedByUnreadStart = false
                },
                onAnchorFinished: { finishedID in
                    if pendingUnread == nil && unreadAnchorID == finishedID {
                        unreadAnchorID = nil
                        unreadAnchorOffsetFromTop = 0
                    }
                },
                onSaveScrollState: { key, state in
                    if positionedByUnreadStart && !state.isAtBottom {
                        store.clearSavedScrollState(forKey: key)
                        return
                    }
                    var stamped = state
                    stamped.activitySequence = isAllTopicsMode ? 0 : (snapshot.mainSession?.unreadSequence ?? 0)
                    stamped.tailViewID = items.last?.id
                    store.saveScrollState(stamped, forKey: key)
                }
            ) { _, item in
                chatTimelineRow(for: item)
            } emptyContent: {
                if isAllTopicsMode {
                    if topicFilter != .all && agentTopicsSnap.counts.all > 0 {
                        filteredTopicsEmptyPlaceholder
                    } else if isLoadingCurrentChat && agentTopicsSnap.topics.isEmpty {
                        ConversationLoadingSkeleton(message: L("正在从电脑同步话题…", "Syncing Topics from Desktop…"))
                    } else if let loadErr = currentChatLoadError, agentTopicsSnap.topics.isEmpty {
                        errorAllTopicsPlaceholder(loadErr)
                    } else {
                        emptyChatPlaceholder
                    }
                } else if let cid = currentChatId {
                    if isLoadingCurrentChat || !initialLoadFinished {
                        ConversationLoadingSkeleton(message: L("正在从电脑同步消息…", "Syncing messages from Desktop…"))
                    } else if let loadErr = currentChatLoadError {
                        errorChatPlaceholder(loadErr, chatId: cid)
                    } else {
                        emptyChatPlaceholder
                    }
                } else {
                    emptyChatPlaceholder
                }
            } topBar: {
                chatNavigationBar
            } bottomBar: {
                VStack(spacing: 6) {
                    if !isAllTopicsMode,
                       let cid = currentChatId,
                       !visibleEntries.isEmpty,
                       let unseenHint = store.unseenPushCompletionHint(
                           deviceId: route.deviceId,
                           chatId: cid,
                           isPrivate: currentIsPrivate,
                           topicId: nil,
                           visibleRunIds: Set(mainRuns.map(\.id))
                       ) {
                        UnseenPushSyncPillView(isFailure: unseenHint.isFailure)
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                    }

                    if let loadErr = currentChatLoadError, !visibleEntries.isEmpty {
                        if isAllTopicsMode {
                            allTopicsSyncRetryBanner(loadErr)
                                .transition(.move(edge: .bottom).combined(with: .opacity))
                        } else if let cid = currentChatId {
                            syncRetryBanner(loadErr, chatId: cid)
                                .transition(.move(edge: .bottom).combined(with: .opacity))
                        }
                    }

                    if let err = inlineError, !err.isEmpty {
                        inlineErrorBanner(err)
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                    }

                    if !isAllTopicsMode,
                       let mainSid = snapshot.mainSession?.id,
                       !mainSid.isEmpty,
                       activeMainRun == nil,
                       let latestMainId = mainRuns.last?.id,
                       let recap = store.sessionRecap(deviceId: route.deviceId, sessionId: mainSid),
                       recap.afterRunId == latestMainId {
                        SessionRecapBanner(recap: recap) {
                            Task { await store.dismissSessionRecap(deviceId: route.deviceId, sessionId: mainSid) }
                        }
                        .transition(.opacity)
                    }

                    if !isAllTopicsMode,
                       let cid = currentChatId,
                       let active = activeMainRun,
                       active.isBackgroundWaiting {
                        let targetDevice = store.devices.first(where: { $0.id == route.deviceId })
                        let canStopBackground = active.canFinishWaiting == true
                            && targetDevice?.online == true
                            && targetDevice?.revoked != true
                            && targetDevice?.draining != true
                            && targetDevice?.node?.draining != true
                            && targetDevice?.node?.readOnlyFs != true
                            && store.hasNativeOwner(route.deviceId)
                        BackgroundTasksBarView(
                            run: active,
                            canStop: canStopBackground,
                            isStopping: isSending,
                            onStop: {
                                handleRunAction(chatId: cid, runId: active.id, kind: "finish_waiting")
                            }
                        )
                        .equatable()
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                    }

                    if !isAllTopicsMode, let cid = currentChatId {
                        let sessionDelegations = mainSessionDelegations
                        if !sessionDelegations.isEmpty {
                            ActiveDelegationsBarView(
                                store: store,
                                parentDeviceId: route.deviceId,
                                sessionDelegations: sessionDelegations,
                                localChildRequestsByRun: relevantChildRequests(for: sessionDelegations),
                                parentRunActive: snapshot.mainActiveRun != nil,
                                onPeek: { dRun in
                                    activePeekItem = .fromRun(dRun)
                                },
                                onStopOne: { dRun in
                                    Task {
                                        await store.stopDelegationRun(
                                            deviceId: route.deviceId,
                                            chatId: cid,
                                            isPrivate: currentIsPrivate,
                                            run: dRun
                                        )
                                    }
                                },
                                onStopAll: {
                                    guard let mainId = snapshot.mainSession?.id else { return }
                                    Task {
                                        await store.stopAllSessionDelegations(
                                            deviceId: route.deviceId,
                                            chatId: cid,
                                            isPrivate: currentIsPrivate,
                                            sessionId: mainId
                                        )
                                    }
                                }
                            )
                            .equatable()
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                        }
                    }

                    if !isAllTopicsMode,
                       !snapshot.mainQueuedRuns.isEmpty,
                       let mainSess = snapshot.mainSession,
                       let cid = currentChatId {
                        QueuedMessagesBarView(
                            runs: snapshot.mainQueuedRuns,
                            activeRun: snapshot.mainActiveRun,
                            queuePaused: mainSess.queuePaused == true && !store.isSessionCleared(deviceId: route.deviceId, session: mainSess),
                            deviceId: route.deviceId,
                            store: store,
                            allowTopicBranch: true,
                            disabled: isSending,
                            editingRunId: editingQueuedRun?.id,
                            onResumeQueue: {
                                Task {
                                    do {
                                        try await store.resumeQueue(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate, sessionId: mainSess.id)
                                    } catch {
                                        inlineError = error.localizedDescription
                                    }
                                }
                            },
                            onSteer: { run in
                                handleQueueAction(chatId: cid, run: run, action: "send", steerRunId: snapshot.mainActiveRun?.id)
                            },
                            onRunNow: { run in
                                handleQueueAction(chatId: cid, run: run, action: "run_now")
                            },
                            onEdit: { run in
                                beginEditingQueuedRun(run)
                            },
                            onRemove: { run in
                                handleQueueAction(chatId: cid, run: run, action: "remove")
                            },
                            onSwitchOperation: { run, nextOp in
                                handleTransformQueuedRun(chatId: cid, run: run, operation: nextOp, referenceSource: false)
                            },
                            onBranchTopicWithReference: { run in
                                handleTransformQueuedRun(chatId: cid, run: run, operation: "topic", referenceSource: true)
                            },
                            onOpenDependency: { dep in
                                openRunDependency(dep)
                            }
                        )
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                    }

                    if isMasterChat {
                        MasterPendingBottomBarBridge(
                            store: store,
                            works: works,
                            onOpenSheet: { filter in
                                dismissComposerKeyboard()
                                masterPendingInitialFilter = filter
                                showMasterPendingSheet = true
                            }
                        )
                    }

                    desktopAlignedComposer
                }
                .onChange(of: store.pendingMasterQuote, initial: true) { _, nextQuote in
                    guard isMasterChat, let nextQuote else { return }
                    quotedMessage = nextQuote
                    inputFocused = true
                    store.pendingMasterQuote = nil
                }
                .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                    onBottomBarHeightChange?(height)
                }
                .animation(.easeOut(duration: 0.2), value: inlineError != nil)
                .animation(.easeOut(duration: 0.2), value: currentChatLoadError != nil)
            }

            // Isolated Right-Edge Interactive Drawer (regular Agents only; Master uses the unified Live Tasks half-sheet)
            if !isMasterChat {
                RightEdgeDrawerOverlay(
                    controller: drawerController,
                    store: store,
                    works: works,
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    agentName: agentName,
                    agentAvatar: agentRecord?.avatar,
                    agentAvatarSpec: agentRecord?.avatarSpec,
                    currentChatId: currentChatId,
                    onDismissKeyboard: {
                        dismissKeyboardOnNavigation()
                    },
                    onOpenAutomationPlan: onOpenAutomationPlan,
                    onSelectMainChat: {
                        if let canonical = canonicalMainChatTarget,
                           (currentChatId != canonical.chatId || currentIsPrivate != canonical.isPrivate) {
                            persistCurrentDraft(immediate: false)
                            store.prepareChatForOpen(
                                deviceId: route.deviceId,
                                chatId: canonical.chatId,
                                isPrivate: canonical.isPrivate
                            )
                            let targetChatId = canonical.chatId
                            let targetIsPrivate = canonical.isPrivate
                            pendingSwitchTask?.cancel()
                            drawerController.close(fast: true) {
                                guard currentChatId == targetChatId && currentIsPrivate == targetIsPrivate else { return }
                                markMainSessionRead()
                            }
                            pendingSwitchTask = Task { @MainActor in
                                await Task.yield()
                                await store.awaitChatReadyForSwitch(
                                    deviceId: route.deviceId,
                                    chatId: targetChatId,
                                    isPrivate: targetIsPrivate,
                                    timeout: .milliseconds(55)
                                )
                                guard !Task.isCancelled else { return }
                                applyInPlaceChatSwitch(chatId: targetChatId, isPrivate: targetIsPrivate)
                            }
                        } else {
                            drawerController.close(fast: true)
                        }
                    },
                    onSelectTopic: { item in
                        persistCurrentDraft(immediate: false)
                        store.prepareTopicForOpen(
                            deviceId: route.deviceId,
                            chatId: item.chatId,
                            isPrivate: item.isPrivate,
                            topicId: item.id
                        )
                        let targetTopic = TopicRoute(
                            deviceId: route.deviceId,
                            agentId: route.agentId,
                            chatId: item.chatId,
                            isPrivate: item.isPrivate,
                            topicId: item.id
                        )
                        pendingSwitchTask?.cancel()
                        drawerController.close(fast: true)
                        DispatchQueue.main.async {
                            onOpenTopic(targetTopic)
                        }
                    },
                    onSelectLegacyChat: { item in
                        guard currentScope != .chat || currentChatId != item.id || currentIsPrivate != item.isPrivate else {
                            drawerController.close(fast: true)
                            return
                        }
                        persistCurrentDraft(immediate: false)
                        store.prepareChatForOpen(
                            deviceId: route.deviceId,
                            chatId: item.id,
                            isPrivate: item.isPrivate
                        )
                        let targetChatId = item.id
                        let targetIsPrivate = item.isPrivate
                        pendingSwitchTask?.cancel()
                        drawerController.close(fast: true) {
                            guard currentChatId == targetChatId && currentIsPrivate == targetIsPrivate else { return }
                            markMainSessionRead()
                        }
                        pendingSwitchTask = Task { @MainActor in
                            await Task.yield()
                            await store.awaitChatReadyForSwitch(
                                deviceId: route.deviceId,
                                chatId: targetChatId,
                                isPrivate: targetIsPrivate,
                                timeout: .milliseconds(55)
                            )
                            guard !Task.isCancelled else { return }
                            applyInPlaceChatSwitch(chatId: targetChatId, isPrivate: targetIsPrivate)
                        }
                    },
                    onStartNewTopic: {
                        let canonical = canonicalMainChatTarget
                        let needsSwitch = canonical != nil && (currentChatId != canonical?.chatId || currentIsPrivate != canonical?.isPrivate)
                        pendingSwitchTask?.cancel()
                        drawerController.close(fast: true) {
                            sideModeEnabled = false
                            composeNewTopic = true
                            inputFocused = true
                        }
                        if needsSwitch, let canonical {
                            persistCurrentDraft(immediate: false)
                            store.prepareChatForOpen(
                                deviceId: route.deviceId,
                                chatId: canonical.chatId,
                                isPrivate: canonical.isPrivate
                            )
                            pendingSwitchTask = Task { @MainActor in
                                await Task.yield()
                                await store.awaitChatReadyForSwitch(
                                    deviceId: route.deviceId,
                                    chatId: canonical.chatId,
                                    isPrivate: canonical.isPrivate,
                                    timeout: .milliseconds(55)
                                )
                                guard !Task.isCancelled else { return }
                                applyInPlaceChatSwitch(chatId: canonical.chatId, isPrivate: canonical.isPrivate)
                                sideModeEnabled = false
                                composeNewTopic = true
                                inputFocused = true
                            }
                        }
                    }
                )
            }
        }
        .background(DrawerInteractivePopGuard(controller: drawerController))
        .chatLinkHandling(ChatLinkContext(
            device: store.devices.first { $0.id == route.deviceId },
            agentId: route.agentId,
            agentName: agentName,
            agentRoots: agentRecord?.workspaceRoots ?? [],
            primaryRootId: agentRecord?.primaryRootId
        ))
        .toolbar(.hidden, for: .navigationBar)
        .onAppear {
            isVisible = true
            let myAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
            let myChatKey = currentChatId.map { store.chatKey(deviceId: route.deviceId, chatId: $0, isPrivate: currentIsPrivate) }
            store.flushOccludedChatSignalsIfNeeded(chatKey: myChatKey, agentTopicsKey: myAgentTopicsKey)
            notifyLiveChatRoute()
            reconcileArrivalState()
            if store.activeTopicId == nil {
                if isAllTopicsMode {
                    store.activeAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
                    if let targetId = effectiveSendChatId {
                        store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: targetId, isPrivate: effectiveSendChatIsPrivate)
                    } else {
                        store.activeChatKey = nil
                    }
                } else if let cid = currentChatId {
                    store.activeAgentTopicsKey = nil
                    let key = store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
                    store.activeChatKey = key
                    store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: cid)
                    store.scheduleChatTopicPrefetch(forChatKey: key)
                } else {
                    store.activeAgentTopicsKey = nil
                }
            }
            handleReturningToChatIfNeeded()
            if !isAllTopicsMode {
                scheduleDeferredMarkMainSessionRead()
            }
            if route.startWithNewTopic {
                composeNewTopic = true
                DispatchQueue.main.async {
                    inputFocused = true
                }
            }
            consumePendingSharedIntakeIfNeeded()
        }
        .task(id: "\(route.deviceId):\(snapshot.mainSession?.id ?? ""):\(mainRuns.last?.id ?? ""):\(activeMainRun == nil)") {
            guard !isAllTopicsMode,
                  let mainSid = snapshot.mainSession?.id, !mainSid.isEmpty,
                  activeMainRun == nil,
                  mainRuns.last != nil else { return }
            await store.ensureSessionRecap(deviceId: route.deviceId, sessionId: mainSid)
        }
        .task(id: activeChatTaskKey) {
            let scope = currentScope
            let cid = currentChatId
            let isPrivate = currentIsPrivate
            let metaChatId = (scope == .allTopics) ? effectiveSendChatId : cid
            async let metaTask: Void = store.loadComposerMeta(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: metaChatId
            )
            if scope == .allTopics {
                let hasCachedTopics = !store.agentTopicsSnapshot(deviceId: route.deviceId, agentId: route.agentId).topics.isEmpty
                await store.loadAgentTopics(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    showLoading: !hasCachedTopics
                )
                if !Task.isCancelled, currentScope == .allTopics {
                    initialLoadFinished = true
                    awaitingFreshUnreadFetch = false
                }
            } else if let cid {
                await store.loadChat(deviceId: route.deviceId, chatId: cid, isPrivate: isPrivate)
                if !Task.isCancelled, currentScope == .chat, currentChatId == cid, currentIsPrivate == isPrivate {
                    initialLoadFinished = true
                    finishFreshUnreadFetch(forChatId: cid)
                    if !drawerController.isPresented && deferredMarkReadTask == nil {
                        markMainSessionRead()
                    }
                }
            } else {
                initialLoadFinished = true
                awaitingFreshUnreadFetch = false
            }
            _ = await metaTask
        }
        .onDisappear {
            if let pendingRead = deferredMarkReadTask {
                pendingRead.cancel()
                deferredMarkReadTask = nil
                markMainSessionRead()
            }
            isVisible = false
            pendingSwitchTask?.cancel()
            pendingSwitchTask = nil
            wasCoveredOrHidden = true
            restoreFocusAfterModelPicker = false
            isModelPickerTransitioning = false
            dismissKeyboardOnNavigation()
            persistCurrentDraft(immediate: true)
            let myAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
            if isAllTopicsMode {
                if store.activeTopicId == nil, store.activeAgentTopicsKey == myAgentTopicsKey {
                    store.activeAgentTopicsKey = nil
                    if let targetId = effectiveSendChatId,
                       store.activeChatKey == store.chatKey(deviceId: route.deviceId, chatId: targetId, isPrivate: effectiveSendChatIsPrivate) {
                        store.activeChatKey = nil
                    }
                }
            } else {
                let matchesActiveChat = currentChatId.map {
                    store.activeChatKey == store.chatKey(deviceId: route.deviceId, chatId: $0, isPrivate: currentIsPrivate)
                } ?? false
                if store.activeTopicId == nil && (store.activeChatKey == nil || matchesActiveChat) {
                    if let cid = currentChatId {
                        store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: cid)
                    } else if currentDraftPayload().hasInput {
                        store.recordLastExitedNewChatDraft(deviceId: route.deviceId, agentId: route.agentId)
                    }
                }
                if store.activeTopicId == nil,
                   let cid = currentChatId,
                   store.activeChatKey == store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate) {
                    store.activeChatKey = nil
                }
            }
        }
        .onChange(of: displayedEntryViewIDs) { _, _ in
            reconcileArrivalState()
            preserveVisibleWindowOnTailAppend()
        }
        .onChange(of: initialLoadFinished) { _, _ in
            reconcileArrivalState()
        }
        .onChange(of: unreadEvalToken) { _, _ in
            advanceUnreadStart()
        }
        .onChange(of: mainReadToken) { _, _ in
            markMainSessionRead()
        }
        .onChange(of: scenePhase) { _, newPhase in
            if newPhase != .active {
                persistCurrentDraft(immediate: true)
                if !isAllTopicsMode {
                    if let cid = currentChatId {
                        store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: cid)
                    } else if currentDraftPayload().hasInput {
                        store.recordLastExitedNewChatDraft(deviceId: route.deviceId, agentId: route.agentId)
                    }
                }
            }
            markMainSessionRead()
        }
        .sheet(isPresented: $showMasterPendingSheet) {
            UnifiedPendingSheetView(
                store: store,
                works: works,
                initialFilter: masterPendingInitialFilter,
                onOpenChat: { originChat in
                    if let onOpenChat {
                        onOpenChat(originChat)
                    } else {
                        store.pendingNavigationRoute = originChat
                    }
                },
                onOpenTopic: { originTopic in
                    onOpenTopic(originTopic)
                },
                onOpenAutomationPlan: { planRoute in
                    onOpenAutomationPlan?(planRoute)
                },
                onOpenAutomationRun: { runRoute in
                    onOpenAutomationRun?(runRoute)
                },
                onOpenWorkTask: { deviceId, taskId in
                    store.pendingWorksTaskRoute = PendingWorksTaskRoute(deviceId: deviceId, taskId: taskId)
                    store.pendingTabSelection = "works"
                },
                onAskMaster: { quote in
                    quotedMessage = quote
                    inputFocused = true
                }
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showMasterHistorySheet) {
            MasterAttentionHistorySheet(
                store: store,
                works: works,
                snapshot: masterAttentionSnapshot
            )
        }
        .onChange(of: store.activeTopicId) { _, activeTopic in
            if activeTopic != nil {
                wasCoveredOrHidden = true
            } else if isVisible {
                let myAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
                let myChatKey = currentChatId.map { store.chatKey(deviceId: route.deviceId, chatId: $0, isPrivate: currentIsPrivate) }
                store.flushOccludedChatSignalsIfNeeded(chatKey: myChatKey, agentTopicsKey: myAgentTopicsKey)
                if isAllTopicsMode {
                    store.activeAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
                    if let targetId = effectiveSendChatId {
                        store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: targetId, isPrivate: effectiveSendChatIsPrivate)
                    } else {
                        store.activeChatKey = nil
                    }
                    wasCoveredOrHidden = false
                } else if let cid = currentChatId {
                    store.activeAgentTopicsKey = nil
                    let key = store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
                    store.activeChatKey = key
                    store.scheduleChatTopicPrefetch(forChatKey: key)
                    handleReturningToChatIfNeeded()
                    markMainSessionRead()
                }
            }
        }
        .onChange(of: composerText) { _, _ in
            suggestionDismissed = false
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: composeNewTopic) { _, newValue in
            if !newValue && comparisonSlots != nil {
                comparisonSlots = nil
            }
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: selectedWorkingCopyId) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: draftReferences) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: afterRunIds) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: sideModeEnabled) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: comparisonSlots) { _, newValue in
            persistCurrentDraft(immediate: false)
            if newValue != nil {
                Task {
                    let info = await store.fetchComparisonScopeInfo(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: currentChatId
                    )
                    comparisonScopeInfo = info
                    if ComparisonModePreference.saved() == nil {
                        comparisonMode = (info.hasGitRepo && !info.hasSetup) ? "worktree" : "chat"
                    }
                }
            }
        }
        .onChange(of: comparisonMode) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: comparisonSharedScope) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: store.draftDiscardToken) { _, _ in
            if store.composerDraft(forKey: activeDraftKey) == nil,
               currentDraftPayload().shouldPersist(isChatComposer: true) {
                restoreDraft(forChatId: currentChatId)
            }
        }
        .onChange(of: pickedPhotos) { _, items in
            guard !items.isEmpty else { return }
            let batch = items
            pickedPhotos = []
            handlePickedPhotos(batch)
        }
        .onChange(of: store.pendingSharedIntake?.id, initial: true) { _, _ in
            consumePendingSharedIntakeIfNeeded()
        }
        .photosPicker(
            isPresented: $showPhotoPicker,
            selection: $pickedPhotos,
            maxSelectionCount: max(1, AttachmentLimits.maxCount - draftAttachments.count),
            matching: .any(of: [.images, .videos]),
            preferredItemEncoding: .current
        )
        .fileImporter(
            isPresented: $showFileImporter,
            allowedContentTypes: [.item],
            allowsMultipleSelection: true
        ) { result in
            if case .success(let urls) = result {
                handlePickedFiles(urls)
            }
        }
        .sheet(isPresented: $showMentionSheet) {
            MentionPickerSheetView(
                store: store,
                deviceId: route.deviceId,
                currentAgentId: route.agentId,
                currentSessionId: snapshot.mainSession?.id,
                onSelect: { ref in
                    appendReference(ref, replacingRange: nil)
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationContentInteraction(.scrolls)
        }
        .sheet(isPresented: $showDraftsSheet) {
            if let works {
                ComposerDraftsSheet(
                    works: works,
                    deviceId: route.deviceId,
                    sessionId: snapshot.mainSession?.id,
                    agentId: route.agentId,
                    onRecall: { item, noteId in
                        recallInputDraft(item, noteId: noteId)
                    }
                )
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationContentInteraction(.scrolls)
            }
        }
        .sheet(isPresented: $showWaitRunPicker) {
            WaitRunPickerSheet(
                deviceId: route.deviceId,
                store: store,
                candidates: waitableRunCandidates,
                selectedIds: Binding(
                    get: { afterRunIds ?? [] },
                    set: { afterRunIds = $0 }
                )
            )
        }
        .sheet(isPresented: $showComparisonAgentPicker) {
            ComparisonAgentPickerSheet(
                deviceId: route.deviceId,
                ownerAgentId: route.agentId,
                store: store,
                agents: availableComparisonAgents,
                maxSlots: comparisonMaxSlots,
                slots: Binding(
                    get: { comparisonSlots ?? [] },
                    set: { comparisonSlots = $0 }
                )
            )
        }
        .sheet(isPresented: Binding(
            get: { comparisonModelPickerSlotId != nil },
            set: { if !$0 { comparisonModelPickerSlotId = nil } }
        ), onDismiss: restoreComposerFocusAfterModelPicker) {
            if let slotId = comparisonModelPickerSlotId,
               let slotIndex = comparisonSlots?.firstIndex(where: { $0.id == slotId }),
               let slot = comparisonSlots?[slotIndex] {
                let targetAgent = store.agentRecord(deviceId: route.deviceId, agentId: slot.agentId)
                ModelPickerSheetView(
                    store: store,
                    deviceId: route.deviceId,
                    agentId: slot.agentId,
                    defaultProviderId: targetAgent?.provider,
                    defaultModelId: targetAgent?.model,
                    defaultEffort: targetAgent?.effort,
                    defaultSpeed: targetAgent?.resolvedSpeed ?? "",
                    defaultBadgeText: L("默认", "Default"),
                    fallbackAgent: targetAgent,
                    selectedProviderId: Binding(
                        get: { comparisonSlots?.first(where: { $0.id == slotId })?.providerId },
                        set: { val in
                            guard let idx = comparisonSlots?.firstIndex(where: { $0.id == slotId }) else { return }
                            comparisonSlots?[idx].providerId = val
                        }
                    ),
                    selectedModelId: Binding(
                        get: { comparisonSlots?.first(where: { $0.id == slotId })?.modelId },
                        set: { val in
                            guard let idx = comparisonSlots?.firstIndex(where: { $0.id == slotId }) else { return }
                            comparisonSlots?[idx].modelId = val
                        }
                    ),
                    selectedEffort: Binding(
                        get: { comparisonSlots?.first(where: { $0.id == slotId })?.effort },
                        set: { val in
                            guard let idx = comparisonSlots?.firstIndex(where: { $0.id == slotId }) else { return }
                            comparisonSlots?[idx].effort = val
                        }
                    ),
                    selectedSpeed: Binding(
                        get: { comparisonSlots?.first(where: { $0.id == slotId })?.speed },
                        set: { val in
                            guard let idx = comparisonSlots?.firstIndex(where: { $0.id == slotId }) else { return }
                            comparisonSlots?[idx].speed = val
                        }
                    ),
                    showPermissionControl: true,
                    agentPermissionPolicy: targetAgent?.permission,
                    selectedPermission: Binding(
                        get: { comparisonSlots?.first(where: { $0.id == slotId })?.permission },
                        set: { val in
                            guard let idx = comparisonSlots?.firstIndex(where: { $0.id == slotId }) else { return }
                            comparisonSlots?[idx].permission = val
                        }
                    )
                )
                .presentationDetents([.fraction(0.72), .large])
                .presentationDragIndicator(.visible)
                .presentationContentInteraction(.scrolls)
            }
        }
        .sheet(isPresented: $showModelPicker, onDismiss: restoreComposerFocusAfterModelPicker) {
            let defs = composerDefaults
            ModelPickerSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: route.agentId,
                defaultProviderId: defs.providerId ?? agentRecord?.provider,
                defaultModelId: defs.modelId ?? agentRecord?.model,
                defaultEffort: defs.effort,
                defaultSpeed: defs.speed,
                defaultBadgeText: defs.badgeText,
                fallbackAgent: agentRecord,
                selectedProviderId: $selectedProviderId,
                selectedModelId: $selectedModelId,
                selectedEffort: $selectedEffort,
                selectedSpeed: $selectedSpeed,
                showPermissionControl: true,
                defaultPermission: effectiveComposeNewTopic ? nil : defs.permission,
                agentPermissionPolicy: agentRecord?.permission,
                selectedPermission: $selectedPermission,
                activeRun: (!effectiveComposeNewTopic && editingQueuedRun == nil) ? activeMainRun : nil,
                isUpdatingPermission: isUpdatingPermission,
                onSelectionChanged: { provider, model, effort, speed in
                    let permToKeep = selectedPermission
                        ?? ((!effectiveComposeNewTopic && provider == defs.providerId) ? defs.permission : nil)
                    store.saveComposerSelection(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        sessionId: effectiveComposeNewTopic ? nil : snapshot.mainSession?.id,
                        baseRunSequence: latestMainRunSequence,
                        provider: provider,
                        model: model,
                        effort: effort,
                        speed: speed,
                        permission: permToKeep,
                        agentRecord: agentRecord
                    )
                    if effectiveComposeNewTopic || snapshot.mainSession == nil {
                        persistCurrentDraft(immediate: false)
                    }
                },
                onSelectPermission: { permission, liveRun in
                    handlePermissionSelection(permission, liveRun: liveRun)
                },
                onToggleAllowApprovals: { run, allow in
                    handleToggleAllowApprovals(run: run, allow: allow)
                }
            )
            .presentationDetents([.fraction(0.72), .large])
            .presentationDragIndicator(.visible)
            .presentationContentInteraction(.scrolls)
        }
        .sheet(isPresented: $showExpandedComposer) {
            let defs = composerDefaults
            let hasUploading = draftAttachments.contains(where: \.isUploading)
            let hasUploadedFiles = draftAttachments.contains { $0.uploaded != nil }
            let hasEffectiveText = !effectiveComposerText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            let canSendNow = !isSending && !hasUploading && (bareSideCommand || hasEffectiveText || hasUploadedFiles || quotedMessage != nil)
            ExpandedComposerSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: route.agentId,
                currentSessionId: isAllTopicsMode ? nil : snapshot.mainSession?.id,
                placeholder: isSideMode
                    ? L("基于当前上下文另起话题提问，支持 Markdown 语法、/ 命令或 @ 引用…", "Ask a side question with this context — supports Markdown, / commands, or @ references…")
                    : (effectiveComposeNewTopic ? L("发起新话题，支持 Markdown 语法、/ 命令或 @ 引用…", "Start a new Topic — supports Markdown, / commands, or @ references…") : L("在主对话发消息，支持 Markdown 语法、/ 或 @…", "Message Main Chat — supports Markdown, / or @…")),
                allowModeCommands: !isAllTopicsMode,
                allowSideCommand: canStartSide,
                isSideMode: isSideMode,
                isSideFromTopic: false,
                onToggleSide: (canStartSide || isSideMode) ? {
                    toggleSideMode(focusInline: false)
                } : nil,
                allowContextReset: canResetContext,
                onResetContext: canResetContext ? {
                    showExpandedComposer = false
                    performContextReset(mode: "summary")
                } : nil,
                text: $composerText,
                composeNewTopic: isAllTopicsMode ? .constant(true) : $composeNewTopic,
                workingCopies: isSideMode ? [] : (agentRecord?.groups ?? []),
                selectedWorkingCopyId: $selectedWorkingCopyId,
                attachments: draftAttachments,
                references: draftReferences,
                onRetryAttachment: { id in
                    retryDraftAttachment(id)
                },
                onRemoveAttachment: { id in
                    removeDraftAttachment(id)
                },
                onRemoveReference: { id in
                    draftReferences.removeAll { $0.id == id }
                    persistCurrentDraft(immediate: true)
                },
                onPickedPhotos: { items in
                    handlePickedPhotos(items)
                },
                onPickedFiles: { urls in
                    handlePickedFiles(urls)
                },
                onSelectMention: { ref, range in
                    appendReference(ref, replacingRange: range, refocusInline: false)
                },
                onSelectSkill: { skill, range in
                    appendReference(skill, replacingRange: range, refocusInline: false)
                },
                onSelectSlashCommand: { cmd, range in
                    applySlashCommand(cmd, replacingRange: range, refocusInline: false)
                },
                modelState: resolvedComposerModel,
                defaultProviderId: defs.providerId ?? agentRecord?.provider,
                defaultModelId: defs.modelId ?? agentRecord?.model,
                defaultEffort: defs.effort,
                defaultSpeed: defs.speed,
                defaultPermission: effectiveComposeNewTopic ? nil : defs.permission,
                defaultBadgeText: defs.badgeText,
                fallbackAgent: agentRecord,
                selectedProviderId: $selectedProviderId,
                selectedModelId: $selectedModelId,
                selectedEffort: $selectedEffort,
                selectedSpeed: $selectedSpeed,
                selectedPermission: $selectedPermission,
                activeRun: (!effectiveComposeNewTopic && editingQueuedRun == nil) ? activeMainRun : nil,
                isUpdatingPermission: isUpdatingPermission,
                onModelSelectionChanged: { provider, model, effort, speed in
                    let permToKeep = selectedPermission
                        ?? ((!effectiveComposeNewTopic && provider == defs.providerId) ? defs.permission : nil)
                    store.saveComposerSelection(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        sessionId: effectiveComposeNewTopic ? nil : snapshot.mainSession?.id,
                        baseRunSequence: latestMainRunSequence,
                        provider: provider,
                        model: model,
                        effort: effort,
                        speed: speed,
                        permission: permToKeep,
                        agentRecord: agentRecord
                    )
                    if effectiveComposeNewTopic || snapshot.mainSession == nil {
                        persistCurrentDraft(immediate: false)
                    }
                },
                onSelectPermission: { permission, liveRun in
                    handlePermissionSelection(permission, liveRun: liveRun)
                },
                onToggleAllowApprovals: { run, allow in
                    handleToggleAllowApprovals(run: run, allow: allow)
                },
                isSending: isSending,
                canSend: canSendNow,
                onSend: {
                    submitMessage()
                }
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .sheet(item: $activePeekItem) { peek in
            DelegationPeekSheetView(
                store: store,
                parentDeviceId: route.deviceId,
                parentChatId: currentChatId ?? "",
                parentIsPrivate: currentIsPrivate,
                item: peek,
                onEnterFullConversation: { targetDev, target, isTopic in
                    store.pendingNavigationRoute = ChatRoute(
                        deviceId: targetDev,
                        agentId: target.agentId,
                        chatId: target.chatId,
                        isPrivate: false,
                        initialTopicId: isTopic ? target.sessionId : nil
                    )
                }
            )
        }
        .sheet(item: $activeSubagentSheet) { sheet in
            subagentDetailSheetContent(sheet)
        }
        .sheet(item: $inspectingAgentRef) { ref in
            AgentProfileSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: ref.agentId
            )
        }
        .sheet(item: $forwardRequest) { req in
            ForwardMessageSheetView(
                store: store,
                request: req,
                onOpenChat: { nextChat in onOpenChat?(nextChat) },
                onOpenTopic: { nextTopic in onOpenTopic(nextTopic) }
            )
        }
        .sheet(item: $renameTarget) { target in
            RenameConversationSheetView(store: store, target: target)
        }
        .sheet(isPresented: $showMasterPadSheet) {
            MasterPadSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: route.agentId,
                masterChatId: effectiveSendChatId ?? currentChatId,
                masterIsPrivate: currentIsPrivate,
                showOpenMasterChatAction: false,
                onOpenTopic: { topicRoute in
                    onOpenTopic(topicRoute)
                },
                onOpenProfile: {
                    showMasterProfileSheet = true
                },
                onOpenFullConversation: { nextChat in
                    if let tid = nextChat.initialTopicId, let cid = nextChat.chatId, !tid.isEmpty {
                        onOpenTopic(TopicRoute(
                            deviceId: nextChat.deviceId,
                            agentId: nextChat.agentId,
                            chatId: cid,
                            isPrivate: nextChat.isPrivate,
                            topicId: tid
                        ))
                    } else if let onOpenChat {
                        onOpenChat(nextChat)
                    } else {
                        store.pendingNavigationRoute = nextChat
                    }
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showMasterProfileSheet) {
            AgentProfileSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: route.agentId
            )
        }
    }

    // MARK: - Navigation Header

    @ViewBuilder
    private func subagentDetailSheetContent(_ sheet: SubagentInspectSheetItem) -> some View {
        let liveEntry: (ArchiveRecord, [ArchiveRecord])? = snapshot.entries.compactMap { entry in
            if case .mainRun(let run, let reqs) = entry, run.id == sheet.runId {
                return (run, reqs)
            }
            return nil
        }.first
        let liveItems: [UnifiedSubagentItem]? = liveEntry.map { run, runReqs in
            let rawSubs = (run.items ?? []).filter { $0.kind == "subagent" }
            let managed = (snapshot.delegations?.outgoing?[run.id] ?? []).filter { $0.subagent == true }
            return UnifiedSubagentItem.buildAll(
                run: run,
                nativeItems: rawSubs,
                managedRuns: managed,
                runRequests: runReqs,
                localChildRequestsByRun: localChildRequestsByRun
            )
        }
        SubagentDetailSheetView(
            store: store,
            sheet: sheet,
            liveItems: liveItems,
            onAnswerLocal: { req, ans, allowRun in
                let cid = req.chatId ?? currentChatId ?? sheet.parentChatId
                guard !cid.isEmpty else { return }
                handleAnswer(chatId: cid, request: req, answer: ans, allowRun: allowRun)
            },
            onAnswerRemote: { dRun, req, ans, allowRun in
                guard let cid = currentChatId, let rowId = dRun.remoteRowId else { return }
                let finalAns = ans ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
                Task {
                    await store.answerRemoteDelegationRequest(
                        parentDeviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: currentIsPrivate,
                        remoteRowId: rowId,
                        requestId: req.id,
                        answer: finalAns,
                        allowRun: allowRun
                    )
                }
            },
            onStopManaged: { dRun in
                guard let cid = currentChatId else { return }
                Task {
                    await store.stopDelegationRun(
                        deviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: currentIsPrivate,
                        run: dRun
                    )
                }
            },
            onEnterFullConversation: { targetDev, target, isTopic in
                store.pendingNavigationRoute = ChatRoute(
                    deviceId: targetDev,
                    agentId: target.agentId,
                    chatId: target.chatId,
                    isPrivate: false,
                    initialTopicId: isTopic ? target.sessionId : nil
                )
            }
        )
    }

    private var chatNavigationBar: some View {
        VStack(spacing: 4) {
            ChatConversationTopBarBridge(
                store: store,
                works: works,
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: effectiveSendChatId,
                isPrivate: currentIsPrivate,
                title: isMasterChat ? agentName : navigationBarTitle,
                isSyncing: currentChatId != nil && (isSyncingCurrentChat || store.showForegroundSyncIndicator || (!initialLoadFinished && !hasMainTailInMemory)),
                device: store.devices.first { $0.id == route.deviceId },
                agentName: agentName,
                agentRoots: agentRecord?.workspaceRoots ?? [],
                primaryRootId: agentRecord?.primaryRootId,
                sessionId: snapshot.mainSession?.id,
                showDrawerUnreadDot: hasDrawerUnreadDot,
                isMasterMode: isMasterChat,
                onOpenMasterPad: isMasterChat ? {
                    dismissComposerKeyboard()
                    showMasterPadSheet = true
                } : nil,
                onOpenProfile: {
                    dismissComposerKeyboard()
                    showMasterProfileSheet = true
                },
                onOpenMasterHistory: isMasterChat ? {
                    dismissComposerKeyboard()
                    showMasterHistorySheet = true
                } : nil,
                onBack: {
                    dismissKeyboardOnNavigation()
                    dismiss()
                },
                onOpenDrawer: {
                    openDrawer()
                },
                onDesktopScreenshot: { url in handlePickedFiles([url], removeSource: true) },
                onSendTerminalReference: { ref in
                    appendReference(ref, replacingRange: nil, refocusInline: true)
                }
            )

            if isViewingLegacyChat, let canonical = canonicalMainChatTarget {
                legacyChatReturnBanner(canonicalChatId: canonical.chatId, canonicalIsPrivate: canonical.isPrivate)
            }

            LiveBrowserSessionBannerView(
                device: store.devices.first { $0.id == route.deviceId },
                sessionId: snapshot.mainSession?.id,
                isAgentActive: snapshot.mainActiveRun != nil,
                onScreenshot: { url in handlePickedFiles([url], removeSource: true) }
            )

            if let works,
               let mainSessionId = snapshot.mainSession?.id {
                let watches = works.sessionWatches(device: route.deviceId, sessionId: mainSessionId)
                if !watches.isEmpty {
                    let dev = store.devices.first { $0.id == route.deviceId }
                    SessionWatchBarView(
                        deviceId: route.deviceId,
                        watches: watches,
                        readOnly: dev?.node?.readOnlyFs == true || dev?.node?.accessLevel != "admin",
                        works: works,
                        onOpenAutomation: onOpenAutomationPlan
                    )
                }
            }

            if let source = snapshot.delegations?.source {
                let targetDev = (source.deviceId?.isEmpty == false) ? source.deviceId! : route.deviceId
                let canJump = store.hostDevices.contains { $0.id == targetDev && !$0.revoked } && !source.chatId.isEmpty
                DelegationSourceBannerView(
                    source: source,
                    canNavigateBack: canJump,
                    onReturnToParent: {
                        store.pendingNavigationRoute = ChatRoute(
                            deviceId: targetDev,
                            agentId: source.agentId,
                            chatId: source.chatId,
                            isPrivate: false,
                            initialTopicId: source.topic == true ? source.sessionId : nil
                        )
                    }
                )
            }
        }
    }

    private func legacyChatReturnBanner(canonicalChatId: String, canonicalIsPrivate: Bool) -> some View {
        Button {
            Haptics.light()
            switchToSingleChat(chatId: canonicalChatId, isPrivate: canonicalIsPrivate)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "clock.arrow.circlepath")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(L("正在查看历史旧对话", "Viewing past chat"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Text(L("返回主对话", "Back to Main Chat"))
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Image(systemName: "chevron.right")
                    .font(.system(size: 9.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
            .background(LeverTheme.surfaceElevated, in: Capsule())
            .overlay(
                Capsule()
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
            .padding(.horizontal, 14)
            .padding(.bottom, 4)
        }
        .buttonStyle(.plain)
    }

    private func switchToSingleChat(chatId: String, isPrivate: Bool) {
        persistCurrentDraft(immediate: false)
        store.prepareChatForOpen(
            deviceId: route.deviceId,
            chatId: chatId,
            isPrivate: isPrivate
        )
        pendingSwitchTask?.cancel()
        pendingSwitchTask = Task { @MainActor in
            await store.awaitChatReadyForSwitch(
                deviceId: route.deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                timeout: .milliseconds(55)
            )
            guard !Task.isCancelled else { return }
            applyInPlaceChatSwitch(chatId: chatId, isPrivate: isPrivate)
        }
    }

    // MARK: - Timeline Row Builder & Seamless Progressive Pagination

    @ViewBuilder
    private func chatTimelineRow(for item: DisplayEntry) -> some View {
        switch item.entry {
        case .mainRun(let run, let requests):
            RunTurnView(
                run: run,
                requests: requests,
                agentName: item.agentName,
                agentAvatar: item.agentAvatar,
                agentAvatarSpec: item.agentAvatarSpec,
                deviceId: route.deviceId,
                store: store,
                agentId: route.agentId,
                agentRoots: item.agentRoots,
                primaryRootId: item.primaryRootId,
                agentSeed: agentSeed,
                isBusy: item.isBusy,
                isSessionCleared: item.isSessionCleared,
                canRetry: item.canRetry,
                canEditSent: agentRecord?.archived != true && activeMainRun == nil && store.hasNativeOwner(route.deviceId),
                automationName: works?.planName(device: route.deviceId, automationId: run.automationId),
                onOpenAutomation: onOpenAutomationPlan.map { handler in
                    { aid in handler(PlanRoute(deviceId: route.deviceId, planId: aid)) }
                },
                syncTransition: item.syncTransition,
                lazySteps: item.lazySteps,
                isLoadingSteps: item.isLoadingSteps,
                onLoadSteps: { runId in
                    let expected = run.stepCount ?? 0
                    let wantFull = run.status == "completed" && run.continued != true && RunResponseBreakdown.hasMultipleTextItems(in: run)
                    let textIds = RunResponseBreakdown.visibleTextItemIDs(in: run)
                    Task {
                        await store.loadRunSteps(
                            deviceId: route.deviceId,
                            runId: runId,
                            expectedCount: expected,
                            requireFullTimeline: wantFull,
                            requiredTextIds: textIds
                        )
                    }
                },
                onAnswer: { req, ans, allowRun in
                    guard let cid = currentChatId else { return }
                    handleAnswer(chatId: cid, request: req, answer: ans, allowRun: allowRun)
                },
                onCancelTimeout: { reqId in
                    guard let cid = currentChatId else { return }
                    handleCancelTimeout(chatId: cid, requestId: reqId)
                },
                onClarifyRequest: (store.hasNativeOwner(route.deviceId) && store.devices.first(where: { $0.id == route.deviceId })?.node?.readOnlyFs != true) ? { req, question in
                    guard let cid = currentChatId else { return }
                    _ = try await store.clarifyRequest(
                        deviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: currentIsPrivate,
                        requestId: req.id,
                        question: question
                    )
                } : nil,
                onStop: { runId in
                    guard let cid = currentChatId else { return }
                    handleStop(chatId: cid, runId: runId)
                },
                onPause: { runId in
                    guard let cid = currentChatId else { return }
                    handleRunAction(chatId: cid, runId: runId, kind: "pause")
                },
                onResume: { runId in
                    guard let cid = currentChatId else { return }
                    handleRunAction(chatId: cid, runId: runId, kind: "resume")
                },
                onRetry: { runId in
                    guard let cid = currentChatId else { return }
                    handleRunAction(chatId: cid, runId: runId, kind: "retry")
                },
                onCancelAutoRetry: (store.hasNativeOwner(route.deviceId) && store.devices.first(where: { $0.id == route.deviceId })?.node?.readOnlyFs != true) ? { runId in
                    guard let cid = currentChatId else { return }
                    Task {
                        do {
                            try await store.cancelAutoRetry(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate, runId: runId)
                        } catch {
                            inlineError = error.localizedDescription
                        }
                    }
                } : nil,
                onResolveUnknown: { runId in
                    guard let cid = currentChatId else { return }
                    handleRunAction(chatId: cid, runId: runId, kind: "resolve_unknown")
                },
                onFork: store.hasNativeOwner(route.deviceId) && agentRecord?.archived != true ? { runId in
                    guard let cid = currentChatId, let sid = run.sessionId, !sid.isEmpty else { return }
                    Task {
                        do {
                            let forked = try await store.forkSession(
                                deviceId: route.deviceId,
                                chatId: cid,
                                isPrivate: currentIsPrivate,
                                sessionId: sid,
                                upToRunId: runId
                            )
                            onOpenTopic(TopicRoute(
                                deviceId: route.deviceId,
                                agentId: route.agentId,
                                chatId: cid,
                                isPrivate: currentIsPrivate,
                                topicId: forked.id
                            ))
                        } catch {
                            store.errorMessage = error.localizedDescription
                        }
                    }
                } : nil,
                onQuote: agentRecord?.archived != true ? { quote in
                    editingSentRun = nil
                    quotedMessage = quote
                    inputFocused = true
                } : nil,
                onForward: { quote in
                    dismissComposerKeyboard()
                    forwardRequest = ForwardMessageRequest(
                        sourceDeviceId: route.deviceId,
                        sourceAgentId: route.agentId,
                        sourceChatId: currentChatId ?? "",
                        quote: quote
                    )
                },
                onEditSent: { targetRun in
                    editingQueuedRun = nil
                    quotedMessage = targetRun.quote
                    editingSentRun = targetRun
                    composerText = targetRun.text ?? ""
                    composeNewTopic = false
                    inputFocused = true
                },
                onOpenRunDependency: { dep in
                    openRunDependency(dep)
                },
                delegatedRuns: item.delegatedRuns,
                localChildRequestsByRun: item.localChildRequests,
                onPeekDelegation: { peek in
                    activePeekItem = peek
                },
                onInspectSubagent: { sheet in
                    activeSubagentSheet = sheet
                },
                onStopDelegation: { dRun in
                    guard let cid = currentChatId else { return }
                    Task {
                        await store.stopDelegationRun(
                            deviceId: route.deviceId,
                            chatId: cid,
                            isPrivate: currentIsPrivate,
                            run: dRun
                        )
                    }
                },
                onAnswerRemoteDelegation: { dRun, req, ans, allowRun in
                    guard let cid = currentChatId, let rowId = dRun.remoteRowId else { return }
                    let finalAns = ans ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
                    Task {
                        await store.answerRemoteDelegationRequest(
                            parentDeviceId: route.deviceId,
                            chatId: cid,
                            isPrivate: currentIsPrivate,
                            remoteRowId: rowId,
                            requestId: req.id,
                            answer: finalAns,
                            allowRun: allowRun
                        )
                    }
                },
                onOpenCreatedAgent: { ref in
                    store.pendingNavigationRoute = ChatRoute(
                        deviceId: route.deviceId,
                        agentId: ref.agentId,
                        chatId: nil,
                        isPrivate: false,
                        initialTopicId: nil
                    )
                },
                onInspectCreatedAgent: { ref in
                    inspectingAgentRef = ref
                },
                onOpenCreatedTopic: { ref in
                    let targetChatId = !ref.chatId.isEmpty ? ref.chatId : (currentChatId ?? "")
                    guard !targetChatId.isEmpty else { return }
                    dismissKeyboardOnNavigation()
                    persistCurrentDraft(immediate: false)
                    store.prepareTopicForOpen(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: currentIsPrivate,
                        topicId: ref.sessionId
                    )
                    onOpenTopic(TopicRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId,
                        isPrivate: currentIsPrivate,
                        topicId: ref.sessionId
                    ))
                }
            )
            .equatable()
            .timelineItemEntrance(
                animate: item.shouldAnimate,
                anchor: .bottomTrailing,
                highlightCornerRadius: nil
            )

        case .topicCard(let topic):
            let topicChatId = !topic.chatId.isEmpty ? topic.chatId : (currentChatId ?? "")
            let topicIsPrivate = isAllTopicsMode ? topic.isPrivateChat : currentIsPrivate
            let isPendingTopic = topic.status == "sending" || topicChatId.isEmpty
            let isFoldedCleared = item.foldedCleared
            let topicWatchSummary = item.watchSummary
            InlineTopicCardView(
                topic: topic,
                agentName: item.agentName,
                agentAvatar: item.agentAvatar,
                agentAvatarSpec: item.agentAvatarSpec,
                deviceId: route.deviceId,
                store: store,
                agentSeed: agentSeed,
                foldedCleared: isFoldedCleared,
                watchSummary: topicWatchSummary,
                onOpen: {
                    guard !isPendingTopic else { return }
                    Haptics.light()
                    dismissKeyboardOnNavigation()
                    persistCurrentDraft(immediate: false)
                    onOpenTopic(TopicRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: topicChatId,
                        isPrivate: topicIsPrivate,
                        topicId: topic.id
                    ))
                }
            )
            .equatable()
            .timelineItemEntrance(
                animate: item.shouldAnimate,
                anchor: .bottom,
                highlightCornerRadius: item.shouldHighlight ? (isFoldedCleared ? 11 : 15) : nil
            )
            .contentShape(.contextMenuPreview, RoundedRectangle(cornerRadius: isFoldedCleared ? 11 : 15, style: .continuous))
            .contextMenu {
                if !isPendingTopic {
                    Button {
                        dismissKeyboardOnNavigation()
                        persistCurrentDraft(immediate: false)
                        onOpenTopic(TopicRoute(
                            deviceId: route.deviceId,
                            agentId: route.agentId,
                            chatId: topicChatId,
                            isPrivate: topicIsPrivate,
                            topicId: topic.id
                        ))
                    } label: {
                        Label(L("打开话题", "Open Topic"), systemImage: "arrow.up.right.square")
                    }
                    if let watch = topicWatchSummary?.primaryWatch, let onOpenAutomationPlan {
                        Button {
                            onOpenAutomationPlan(PlanRoute(deviceId: route.deviceId, planId: watch.id))
                        } label: {
                            Label(L("查看盯盘自动化", "View Watch Automation"), systemImage: "dot.radiowaves.left.and.right")
                        }
                    }
                    if isAllTopicsMode, !topicChatId.isEmpty {
                        Button {
                            Haptics.light()
                            switchToSingleChat(chatId: topicChatId, isPrivate: topicIsPrivate)
                        } label: {
                            Label(L("查看所属对话", "View Parent Chat"), systemImage: "bubble.left")
                        }
                    }
                    Button {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            store.toggleTopicPin(
                                deviceId: route.deviceId,
                                topicId: topic.id,
                                title: topic.title
                            )
                        }
                    } label: {
                        Label(
                            topic.isPinned ? L("取消置顶", "Unpin") : L("置顶话题", "Pin Topic"),
                            systemImage: topic.isPinned ? "pin.slash" : "pin"
                        )
                    }
                    if let dk = topic.draftKey {
                        Button(role: .destructive) {
                            let cKey = store.chatKey(deviceId: route.deviceId, chatId: topicChatId, isPrivate: topicIsPrivate)
                            store.discardComposerDraft(forKey: dk, topicChatKey: cKey)
                        } label: {
                            Label(L("放弃草稿", "Discard Draft"), systemImage: "trash")
                        }
                    }
                    if topic.isCleared {
                        Button {
                            store.restoreSessions(
                                deviceId: route.deviceId,
                                sessionIds: [topic.id],
                                banner: L("已恢复话题「\(topic.title)」", "Restored Topic “\(topic.title)”")
                            )
                        } label: {
                            Label(L("恢复话题", "Restore Topic"), systemImage: "arrow.uturn.backward")
                        }
                    } else if topic.canClear {
                        Button {
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                store.clearSingleTopic(
                                    deviceId: route.deviceId,
                                    topicId: topic.id,
                                    unreadSequence: topic.unreadSequence
                                )
                            }
                        } label: {
                            Label(L("清理话题", "Clear Topic"), systemImage: "archivebox")
                        }
                    }
                }
            }

        case .comparisonCard(let comparison):
            ComparisonCardView(
                comparison: comparison,
                deviceId: route.deviceId,
                isPrivate: currentIsPrivate,
                store: store,
                isBusy: item.isBusy,
                onOpenTopic: { topicRoute in
                    dismissKeyboardOnNavigation()
                    persistCurrentDraft(immediate: false)
                    onOpenTopic(topicRoute)
                },
                onAnswer: { targetChatId, req, ans, allowRun in
                    handleAnswer(chatId: targetChatId, request: req, answer: ans, allowRun: allowRun)
                },
                onCancelTimeout: { targetChatId, reqId in
                    handleCancelTimeout(chatId: targetChatId, requestId: reqId)
                },
                onRunAction: { targetChatId, rid, kind in
                    handleRunAction(chatId: targetChatId, runId: rid, kind: kind)
                }
            )
            .timelineItemEntrance(
                animate: item.shouldAnimate,
                anchor: .bottom,
                highlightCornerRadius: item.shouldHighlight ? 15 : nil
            )

        case .contextReset(let reset, let isTrailing):
            let latestResetId = snapshot.mainSession?.contextResets?.last?.id
            let canUndo = isTrailing
                && reset.id == latestResetId
                && reset.trigger != "idle"
                && activeMainRun == nil
                && snapshot.mainQueuedRuns.isEmpty
                && agentRecord?.archived != true
                && store.hasNativeOwner(route.deviceId)
            ContextResetDividerView(
                reset: reset,
                canUndo: canUndo,
                undoing: undoingContextResetId == reset.id,
                onUndo: {
                    performUndoContextReset(resetId: reset.id)
                }
            )
        }
    }

    private func preserveVisibleWindowOnTailAppend() {
        let all = allTimelineEntries
        let curCount = all.count
        let curTailID = all.last?.id
        if lastAllEntriesCount > 0,
           curCount > lastAllEntriesCount,
           curTailID != lastAllEntriesTailID,
           curCount > visibleEntryLimit {
            visibleEntryLimit += (curCount - lastAllEntriesCount)
        }
        lastAllEntriesCount = curCount
        lastAllEntriesTailID = curTailID
    }

    private func loadOlderChatHistory() {
        let remaining = remainingOlderCount
        if isAllTopicsMode {
            if remaining > 0 {
                let step = min(remaining, 24)
                visibleEntryLimit += step
                if (remaining - step) <= 12 && hasMoreRemoteMain && !isLoadingOlder {
                    Task {
                        await store.loadOlderAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
                    }
                }
            } else if hasMoreRemoteMain && !isLoadingOlder {
                visibleEntryLimit = max(visibleEntryLimit, allTimelineEntries.count + 24)
                Task {
                    await store.loadOlderAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
                }
            }
            return
        }
        guard let cid = currentChatId else { return }
        if remaining > 0 {
            let step = min(remaining, 24)
            visibleEntryLimit += step
            // Quietly pre-buffer the next remote page once local buffer runs low without
            // growing visibleEntryLimit past the just-revealed batch (avoids a surprise second prepend).
            if (remaining - step) <= 12 && hasMoreRemoteMain && !isLoadingOlder {
                let targetIsPrivate = currentIsPrivate
                Task {
                    await store.loadOlderChatRuns(deviceId: route.deviceId, chatId: cid, isPrivate: targetIsPrivate)
                }
            }
        } else if hasMoreRemoteMain && !isLoadingOlder {
            // Reserve room so the newly fetched page prepends cleanly in one atomic batch.
            visibleEntryLimit = max(visibleEntryLimit, allTimelineEntries.count + 24)
            let targetIsPrivate = currentIsPrivate
            Task {
                await store.loadOlderChatRuns(deviceId: route.deviceId, chatId: cid, isPrivate: targetIsPrivate)
            }
        }
    }

    private var loadOlderLabel: String {
        if isAllTopicsMode {
            if isLoadingOlder { return L("正在加载更早的话题…", "Loading earlier Topics…") }
            if remainingOlderCount > 0 {
                return L("加载更早的话题（本地还有 \(remainingOlderCount) 个）", "Load earlier Topics (\(remainingOlderCount) local)")
            }
            return L("加载更早的云端话题", "Load earlier Topics from cloud")
        }
        if isLoadingOlder { return L("正在加载更早的消息…", "Loading earlier messages…") }
        if remainingOlderCount > 0 {
            return L("加载更早的历史消息（本地还有 \(remainingOlderCount) 条）", "Load earlier messages (\(remainingOlderCount) local)")
        }
        return L("加载更早的云端历史消息", "Load earlier messages from cloud")
    }

    // MARK: - Desktop-Aligned Composer (Default: 话题 Mode + Multi-Provider + Photos/Files + @ + /)

    private var desktopAlignedComposer: some View {
        VStack(spacing: 0) {
            if let trigger = activeTrigger {
                let mentionGroups: [(label: String, items: [MentionCandidate])] = {
                    if case .mention(_, let q) = trigger {
                        return store.mentionCandidates(
                            deviceId: route.deviceId,
                            currentAgentId: route.agentId,
                            currentSessionId: snapshot.mainSession?.id,
                            query: q
                        )
                    }
                    return []
                }()
                ComposerSuggestionTray(
                    trigger: trigger,
                    skills: store.skills(deviceId: route.deviceId, agentId: route.agentId, providerId: effectiveProviderId),
                    slashCommands: effectiveProviderCatalog?.commands ?? [],
                    mentionGroups: mentionGroups,
                    allowModeCommands: !isAllTopicsMode,
                    allowSideCommand: canStartSide,
                    sideActive: isSideMode,
                    allowContextReset: canResetContext,
                    onSelectSkill: { skill in
                        if case .slash(let range, _) = trigger {
                            appendReference(skill, replacingRange: range)
                        }
                    },
                    onSelectSlashCommand: { cmd in
                        if case .slash(let range, _) = trigger {
                            applySlashCommand(cmd, replacingRange: range)
                        }
                    },
                    onSelectMention: { ref in
                        if case .mention(let range, _) = trigger {
                            appendReference(ref, replacingRange: range)
                        }
                    },
                    onDismiss: {
                        suggestionDismissed = true
                    }
                )
            }

            VStack(spacing: 8) {
                if editingQueuedRun != nil {
                    ComposerEditingQueuedBanner(onCancel: cancelEditingQueuedRun)
                } else if let sentRun = editingSentRun {
                    EditingSentBannerView(run: sentRun) {
                        editingSentRun = nil
                        quotedMessage = nil
                        composerText = ""
                    }
                } else if isSideMode {
                    ComposerSideModeBanner(
                        isFromTopic: false,
                        onCancel: {
                            cancelSideMode()
                        }
                    )
                    .transition(.opacity)
                } else if let slots = comparisonSlots {
                    ComparisonComposerBar(
                        deviceId: route.deviceId,
                        ownerAgentId: route.agentId,
                        store: store,
                        slots: slots,
                        availableAgents: availableComparisonAgents,
                        canUseWorktrees: comparisonScopeInfo?.hasGitRepo == true,
                        scopeInfo: comparisonScopeInfo,
                        maxSlots: comparisonMaxSlots,
                        mode: $comparisonMode,
                        sharedScope: $comparisonSharedScope,
                        onOpenSlotPicker: {
                            dismissComposerKeyboard()
                            showComparisonAgentPicker = true
                        },
                        onPickModelForSlot: { sid in
                            openComparisonModelPicker(for: sid)
                        },
                        onRemoveSlot: { sid in
                            comparisonSlots?.removeAll { $0.id == sid }
                        },
                        onClearMode: {
                            comparisonSlots = nil
                            comparisonSharedScope = false
                        }
                    )
                }

                if let afterIds = afterRunIds {
                    AfterComposerBar(
                        selectedIds: afterIds,
                        candidates: waitableRunCandidates,
                        resolvedDependencies: resolvedWaitingDependencies,
                        onOpenPicker: {
                            dismissComposerKeyboard()
                            showWaitRunPicker = true
                        },
                        onRemoveRunId: { rid in
                            afterRunIds?.removeAll { $0 == rid }
                        },
                        onClearMode: {
                            afterRunIds = nil
                        }
                    )
                }

                if let q = quotedMessage {
                    QuotedMessageBannerView(quote: q) {
                        quotedMessage = nil
                    }
                }

                ComposerAttachmentsAndRefsBar(
                    attachments: draftAttachments,
                    references: draftReferences,
                    deviceId: route.deviceId,
                    store: store,
                    mcpSupported: resolvedComposerModel.providerCatalog?.capabilities?.mcp != false,
                    onRetryAttachment: { id in
                        retryDraftAttachment(id)
                    },
                    onWillPreviewAttachment: {
                        dismissComposerKeyboard()
                    },
                    onRemoveAttachment: { id in
                        removeDraftAttachment(id)
                    },
                    onRemoveReference: { id in
                        draftReferences.removeAll { $0.id == id }
                        persistCurrentDraft(immediate: true)
                    }
                )

                HStack(alignment: .top, spacing: 4) {
                    MarkdownComposerTextView(
                        text: $composerText,
                        isFocused: $inputFocused,
                        placeholder: isComparing
                            ? L("输入要对比的提示词，将同时发给所选 Agent…", "Enter a prompt to compare across selected Agents…")
                            : (isSideMode
                                ? L("基于当前上下文另起话题提问", "Ask a side question with this context")
                                : (effectiveComposeNewTopic ? L("发起新话题，输入 / 或 @…", "Start a new Topic, type / or @…") : L("在主对话发消息，输入 / 或 @…", "Message Main Chat, type / or @…"))),
                        isExpanded: false,
                        minHeight: 34,
                        maxHeight: 120,
                        suspendFocusSync: isModelPickerTransitioning,
                        controller: composerController
                    )

                    Button {
                        Haptics.light()
                        dismissComposerKeyboard()
                        showExpandedComposer = true
                    } label: {
                        Image(systemName: "arrow.up.left.and.arrow.down.right")
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 28, height: 28)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.top, 3)
                    .accessibilityLabel(L("扩大编辑", "Expand editor"))
                }

                HStack(spacing: 7) {
                    ComposerPlusMenu(
                        workingCopies: (isComparing || isSideMode) ? [] : (agentRecord?.groups ?? []),
                        selectedWorkingCopyId: $selectedWorkingCopyId,
                        onPickPhotos: {
                            dismissComposerKeyboard()
                            showPhotoPicker = true
                        },
                        onPickFiles: {
                            dismissComposerKeyboard()
                            showFileImporter = true
                        },
                        onInsertMention: {
                            dismissComposerKeyboard()
                            showMentionSheet = true
                        },
                        onInsertSlash: {
                            suggestionDismissed = false
                            if composerText.isEmpty {
                                composerText = "/"
                            } else if composerText.last?.isWhitespace == true || composerText.last?.isNewline == true {
                                composerText.append("/")
                            } else {
                                composerText.append(" /")
                            }
                            inputFocused = true
                        },
                        isSideMode: isSideMode,
                        onToggleSide: (canStartSide || isSideMode) ? { toggleSideMode(focusInline: true) } : nil,
                        onResetContext: canResetContext ? { performContextReset(mode: "summary") } : nil,
                        onStartAfter: editingQueuedRun == nil ? { startAfterMode() } : nil,
                        onStartCompare: (editingQueuedRun == nil && !isSideMode) ? { startCompareMode() } : nil,
                        canSaveDraft: canSaveInputDraft,
                        draftCount: works?.parsedInputDrafts(for: route.deviceId, sessionId: snapshot.mainSession?.id, agentId: route.agentId).count ?? 0,
                        onSaveDraft: canSaveInputDraft ? { saveComposerInputDraft() } : nil,
                        onOpenDrafts: works != nil ? {
                            dismissComposerKeyboard()
                            showDraftsSheet = true
                        } : nil
                    )

                    if !isComparing && !isAllTopicsMode && !isSideMode {
                        ComposerModeToggleButton(composeNewTopic: $composeNewTopic)
                    }

                    Spacer(minLength: 4)

                    if !isComparing {
                        let modelState = resolvedComposerModel
                        ComposerModelTriggerPill(
                            provider: modelState.providerCatalog,
                            providerId: modelState.providerId,
                            modelName: modelState.modelName,
                            effort: modelState.effort,
                            speed: modelState.speed,
                            action: {
                                Haptics.light()
                                openModelPicker()
                            }
                        )
                    }

                    let hasUploading = draftAttachments.contains(where: \.isUploading)
                    let hasUploadedFiles = draftAttachments.contains { $0.uploaded != nil }
                    let hasEffectiveText = !effectiveComposerText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    let hasPayload = bareContextResetMode != nil || bareSideCommand || hasEffectiveText || hasUploadedFiles || quotedMessage != nil
                    let comparisonReady = !isComparing || ((comparisonSlots?.count ?? 0) >= 2 && (comparisonSlots?.count ?? 0) <= comparisonMaxSlots)
                    let canSend = !isSending && !isResettingContext && !hasUploading && hasPayload && comparisonReady
                    ComposerTrailingActionControls(
                        isSending: isSending,
                        canSend: canSend,
                        isEditingQueued: editingQueuedRun != nil || editingSentRun != nil,
                        isWaitingAfter: isWaitingAfter && !(afterRunIds ?? []).isEmpty,
                        isFollowUp: isMainFollowUp,
                        canSteer: canSteerMain,
                        activeRun: activeMainRun,
                        resumableRun: resumableMainRun,
                        onSendDefault: {
                            submitMessage(deliveryOverride: nil)
                        },
                        onSendSteer: {
                            submitMessage(deliveryOverride: "steer")
                        },
                        onSendQueue: {
                            submitMessage(deliveryOverride: "queue")
                        },
                        onInterruptActive: { active in
                            guard let cid = currentChatId else { return }
                            handleRunAction(chatId: cid, runId: active.id, kind: active.canPause == true ? "pause" : "stop")
                        },
                        onRecoverResumable: { resumable in
                            guard let cid = currentChatId else { return }
                            handleRunAction(chatId: cid, runId: resumable.id, kind: resumable.status == "paused" ? "resume" : "retry")
                        },
                        onSaveDraft: canSaveInputDraft ? { saveComposerInputDraft() } : nil
                    )
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .composerGlassSurface(cornerRadius: 22)
            .padding(.horizontal, 12)
            .padding(.top, 4)
            .padding(.bottom, 8)
        }
    }

    // MARK: - Auxiliary Views

    private var loadingChatPlaceholder: some View {
        VStack(spacing: 12) {
            ProgressView()
                .tint(LeverTheme.inkSecondary)
            Text(L("正在同步对话内容…", "Syncing chat…"))
                .font(.system(size: 13.5))
                .foregroundStyle(LeverTheme.inkTertiary)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 72)
    }

    private func errorChatPlaceholder(_ error: String, chatId: String) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "wifi.exclamationmark")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(L("同步对话失败", "Failed to Sync Chat"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(error)
                .font(.system(size: 12.5))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
            Button {
                Haptics.light()
                let isPrivate = currentIsPrivate
                Task {
                    await store.retryManualSync(
                        deviceId: route.deviceId,
                        load: {
                            await store.loadChat(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
                        },
                        hasError: {
                            store.chatLoadError(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate) != nil
                        }
                    )
                }
            } label: {
                Text(L("重新加载", "Reload"))
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 18)
                    .frame(height: 36)
                    .background(LeverTheme.inkPrimary)
                    .clipShape(Capsule())
            }
            .buttonStyle(.plain)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
    }

    private func syncRetryBanner(_ error: String, chatId: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "arrow.triangle.2.circlepath.circle")
                .font(.system(size: 13))
            Text(L("同步未完成：\(error)", "Sync incomplete: \(error)"))
                .font(.system(size: 12))
                .lineLimit(1)
            Spacer()
            Button(L("重试", "Retry")) {
                Haptics.light()
                let isPrivate = currentIsPrivate
                Task {
                    await store.retryManualSync(
                        deviceId: route.deviceId,
                        load: {
                            await store.loadChat(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
                        },
                        hasError: {
                            store.chatLoadError(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate) != nil
                        }
                    )
                }
            }
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
        }
        .foregroundStyle(LeverTheme.inkSecondary)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .composerGlassSurface(cornerRadius: 14)
        .padding(.horizontal, 12)
    }

    private var emptyChatPlaceholder: some View {
        VStack(spacing: 12) {
            AgentAvatarView(
                name: agentName,
                avatar: agentRecord?.avatar,
                avatarSpec: agentRecord?.avatarSpec,
                deviceId: route.deviceId,
                store: store,
                seed: agentSeed,
                size: 56
            )
            Text(agentName)
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(L("直接输入即可开始持续对话，可随时切为「话题」发起并行任务，右滑查看所有话题。", "Type below to chat continuously, switch to Topic for parallel work, or swipe from the right edge to view all Topics."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
    }

    private var filteredTopicsEmptyPlaceholder: some View {
        VStack(spacing: 12) {
            Image(systemName: "line.3.horizontal.decrease.circle")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(L("当前状态下没有话题", "No Topics match this filter"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Button {
                Haptics.light()
                withAnimation(.spring(response: 0.26, dampingFraction: 0.88)) {
                    topicFilter = .all
                }
            } label: {
                Text(L("查看全部", "Show All"))
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 16)
                    .frame(height: 34)
                    .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
    }

    private func errorAllTopicsPlaceholder(_ error: String) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "wifi.exclamationmark")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(L("同步话题失败", "Failed to Sync Topics"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(error)
                .font(.system(size: 12.5))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
            Button {
                Haptics.light()
                Task {
                    await store.retryManualSync(
                        deviceId: route.deviceId,
                        load: {
                            await store.loadAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
                        },
                        hasError: {
                            store.agentTopicsLoadError(deviceId: route.deviceId, agentId: route.agentId) != nil
                        }
                    )
                }
            } label: {
                Text(L("重新加载", "Reload"))
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 18)
                    .frame(height: 36)
                    .background(LeverTheme.inkPrimary)
                    .clipShape(Capsule())
            }
            .buttonStyle(.plain)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
    }

    private func allTopicsSyncRetryBanner(_ error: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "arrow.triangle.2.circlepath.circle")
                .font(.system(size: 13))
            Text(L("同步未完成：\(error)", "Sync incomplete: \(error)"))
                .font(.system(size: 12))
                .lineLimit(1)
            Spacer()
            Button(L("重试", "Retry")) {
                Haptics.light()
                Task {
                    await store.retryManualSync(
                        deviceId: route.deviceId,
                        load: {
                            await store.loadAgentTopics(deviceId: route.deviceId, agentId: route.agentId)
                        },
                        hasError: {
                            store.agentTopicsLoadError(deviceId: route.deviceId, agentId: route.agentId) != nil
                        }
                    )
                }
            }
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
        }
        .foregroundStyle(LeverTheme.inkSecondary)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .composerGlassSurface(cornerRadius: 14)
        .padding(.horizontal, 12)
    }

    private func inlineErrorBanner(_ message: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 12))
            Text(message)
                .font(.system(size: 12.5))
                .lineLimit(2)
            Spacer()
            Button {
                inlineError = nil
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .bold))
            }
            .buttonStyle(.plain)
        }
        .foregroundStyle(LeverTheme.unreadRed)
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .composerGlassSurface(cornerRadius: 14, tint: LeverTheme.unreadRed.opacity(0.14))
        .padding(.horizontal, 12)
    }

    // MARK: - Actions

    private func dismissComposerKeyboard() {
        inputFocused = false
        composerController.resignFocus()
    }

    private func openModelPicker() {
        let shouldRestore = inputFocused || composerController.isFocused
        restoreFocusAfterModelPicker = shouldRestore
        if shouldRestore {
            isModelPickerTransitioning = true
        }
        showModelPicker = true
    }

    private func openComparisonModelPicker(for slotId: String) {
        let shouldRestore = inputFocused || composerController.isFocused
        restoreFocusAfterModelPicker = shouldRestore
        if shouldRestore {
            isModelPickerTransitioning = true
        }
        comparisonModelPickerSlotId = slotId
    }

    private func restoreComposerFocusAfterModelPicker() {
        let shouldRestore = restoreFocusAfterModelPicker
        restoreFocusAfterModelPicker = false
        guard shouldRestore else {
            if isModelPickerTransitioning {
                isModelPickerTransitioning = false
            }
            return
        }
        guard isVisible, !drawerController.isOpen, !showExpandedComposer, !showModelPicker, comparisonModelPickerSlotId == nil else {
            isModelPickerTransitioning = false
            inputFocused = composerController.isFocused
            return
        }
        if !composerController.isFocused {
            _ = composerController.requestFocus()
        }
        if !inputFocused {
            inputFocused = true
        }
        isModelPickerTransitioning = false
    }

    private func dismissKeyboardOnNavigation() {
        inputFocused = false
        composerController.resignFocus()
        dismissKeyboard()
    }

    private func openDrawer() {
        dismissKeyboardOnNavigation()
        persistCurrentDraft(immediate: false)
        drawerController.open(haptic: true)
    }

    private func notifyLiveChatRoute() {
        onLiveChatRouteChange?(ChatRoute(
            deviceId: route.deviceId,
            agentId: route.agentId,
            chatId: currentScope == .chat ? currentChatId : nil,
            isPrivate: currentScope == .chat ? currentIsPrivate : false,
            initialTopicId: nil,
            scope: currentScope
        ))
    }

    private func applyInPlaceAllTopicsSwitch() {
        if let pendingRead = deferredMarkReadTask {
            pendingRead.cancel()
            deferredMarkReadTask = nil
            markMainSessionRead()
        }
        let targetSend = store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId)
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            editingQueuedRun = nil
            preEditDraft = nil
            inlineError = nil
            selectedProviderId = nil
            selectedModelId = nil
            selectedEffort = nil
            selectedSpeed = nil
            selectedPermission = nil
            visibleEntryLimit = Self.initialVisibleEntryLimit
            lastAllEntriesCount = 0
            lastAllEntriesTailID = nil
            initialLoadFinished = false
            arrivalState.reset()
            currentScope = .allTopics
            currentChatId = nil
            currentIsPrivate = false
            topicFilter = .all
            cancelUnreadStartForExplicitFollow()
            awaitingFreshUnreadFetch = false
            followRequest &+= 1
            restoreDraft(forChatId: targetSend?.chatId)
            composeNewTopic = true
        }
        store.activeAgentTopicsKey = store.agentTopicsKey(deviceId: route.deviceId, agentId: route.agentId)
        if let targetSend {
            store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: targetSend.chatId, isPrivate: targetSend.isPrivate)
        } else {
            store.activeChatKey = nil
        }
        notifyLiveChatRoute()
    }

    private func applyInPlaceChatSwitch(chatId: String, isPrivate: Bool) {
        if let pendingRead = deferredMarkReadTask {
            pendingRead.cancel()
            deferredMarkReadTask = nil
            markMainSessionRead()
        }
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            editingQueuedRun = nil
            preEditDraft = nil
            inlineError = nil
            selectedProviderId = nil
            selectedModelId = nil
            selectedEffort = nil
            selectedSpeed = nil
            selectedPermission = nil
            visibleEntryLimit = Self.initialVisibleEntryLimit
            lastAllEntriesCount = 0
            lastAllEntriesTailID = nil
            initialLoadFinished = false
            arrivalState.reset()
            currentScope = .chat
            currentChatId = chatId
            currentIsPrivate = isPrivate
            restoreDraft(forChatId: chatId)
            let armedUnread = prepareUnreadStart(forChatId: chatId, isPrivate: isPrivate)
            if !armedUnread {
                followRequest &+= 1
            }
        }
        store.activeAgentTopicsKey = nil
        store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
        store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: chatId)
        notifyLiveChatRoute()
        if !drawerController.isPresented {
            markMainSessionRead()
        }
    }

    private func applyInPlaceNewChatSwitch() {
        if let pendingRead = deferredMarkReadTask {
            pendingRead.cancel()
            deferredMarkReadTask = nil
            markMainSessionRead()
        }
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            editingQueuedRun = nil
            preEditDraft = nil
            inlineError = nil
            selectedProviderId = nil
            selectedModelId = nil
            selectedEffort = nil
            selectedSpeed = nil
            selectedPermission = nil
            visibleEntryLimit = Self.initialVisibleEntryLimit
            lastAllEntriesCount = 0
            lastAllEntriesTailID = nil
            initialLoadFinished = true
            arrivalState.reset()
            arrivalState.baselineEstablished = true
            currentScope = .newChat
            currentChatId = nil
            currentIsPrivate = false
            cancelUnreadStartForExplicitFollow()
            awaitingFreshUnreadFetch = false
            followRequest &+= 1
            restoreDraft(forChatId: nil)
        }
        store.activeAgentTopicsKey = nil
        store.activeChatKey = nil
        notifyLiveChatRoute()
    }

    private func currentDraftPayload() -> ComposerDraft {
        let savedComposeNewTopic: Bool = {
            if isAllTopicsMode,
               let existing = store.composerDraft(forKey: activeDraftKey),
               !existing.composeNewTopic {
                // Preserve a single chat's saved main-mode preference when browsing allTopics without sending.
                return false
            }
            return composeNewTopic
        }()
        let draftPerm = (effectiveComposeNewTopic || snapshot.mainSession == nil)
            ? selectedPermission?.trimmingCharacters(in: .whitespacesAndNewlines)
            : nil
        let cleanDraftPerm = (draftPerm?.isEmpty == false) ? draftPerm : nil
        let cleanDraftPermProvider = cleanDraftPerm != nil
            ? (selectedProviderId ?? resolvedComposerModel.providerId)
            : nil
        return ComposerDraft(
            text: composerText,
            composeNewTopic: savedComposeNewTopic,
            side: sideModeEnabled ? true : nil,
            workingCopyId: selectedWorkingCopyId,
            references: draftReferences,
            attachments: draftAttachments.compactMap(\.persisted),
            afterRunIds: afterRunIds,
            comparisonSlots: comparisonSlots,
            comparisonMode: comparisonSlots != nil ? comparisonMode : nil,
            comparisonAgents: nil,
            comparisonSharedScope: comparisonSharedScope ? true : nil,
            updatedAt: Date().timeIntervalSince1970,
            permission: cleanDraftPerm,
            permissionProvider: cleanDraftPermProvider
        )
    }

    private func persistCurrentDraft(immediate: Bool = false) {
        guard editingQueuedRun == nil else { return }
        store.saveComposerDraft(
            currentDraftPayload(),
            forKey: activeDraftKey,
            isChatComposer: true,
            immediate: immediate
        )
    }

    private func restoreDraft(forChatId chatId: String?) {
        editingQueuedRun = nil
        preEditDraft = nil
        let key = draftKey(forChatId: chatId)
        if let draft = store.composerDraft(forKey: key) {
            composerText = draft.text
            composeNewTopic = draft.composeNewTopic
            sideModeEnabled = draft.side == true
            selectedWorkingCopyId = draft.workingCopyId
            draftReferences = draft.references
            draftAttachments = draft.attachments.map(DraftAttachmentItem.fromPersisted)
            afterRunIds = draft.afterRunIds
            comparisonSlots = draft.effectiveComparisonSlots
            comparisonMode = draft.comparisonMode ?? ComparisonModePreference.saved() ?? "worktree"
            comparisonSharedScope = draft.comparisonSharedScope ?? false
            if let dp = draft.permission?.trimmingCharacters(in: .whitespacesAndNewlines),
               !dp.isEmpty,
               (draft.composeNewTopic || isAllTopicsMode || chatId == nil) {
                let currentProv = selectedProviderId ?? composerDefaults.providerId
                if draft.permissionProvider == nil || draft.permissionProvider == currentProv {
                    selectedPermission = dp
                }
            }
        } else {
            composerText = ""
            composeNewTopic = isAllTopicsMode
            sideModeEnabled = false
            selectedWorkingCopyId = nil
            draftReferences = []
            draftAttachments = []
            afterRunIds = nil
            comparisonSlots = nil
            comparisonSharedScope = false
        }
        suggestionDismissed = false
    }

    // MARK: - Unread Start Alignment

    private func ensureMainRunVisible(runId: String) {
        let entryID = "run:\(runId)"
        if let idx = snapshot.entries.firstIndex(where: { $0.id == entryID }) {
            let needed = min(snapshot.entries.count, snapshot.entries.count - idx + 2)
            if visibleEntryLimit < needed {
                visibleEntryLimit = needed
            }
        }
    }

    private func requestUnreadAnchor(runId: String) {
        let targetViewID = store.stableViewID(for: "run:\(runId)")
        unreadAnchorID = targetViewID
        unreadAnchorOffsetFromTop = unreadStartAnchorOffsetFromTop
        unreadAnchorRequest &+= 1
        positionedByUnreadStart = true
    }

    private func cancelUnreadStartForExplicitFollow() {
        pendingUnread = nil
        openUnreadBaseline = nil
        unreadAnchorID = nil
        unreadAnchorOffsetFromTop = 0
        positionedByUnreadStart = false
    }

    @discardableResult
    private func prepareUnreadStart(forChatId chatId: String, isPrivate: Bool) -> Bool {
        unreadAnchorID = nil
        unreadAnchorOffsetFromTop = 0
        pendingUnread = nil
        positionedByUnreadStart = false
        awaitingFreshUnreadFetch = true
        let snap = store.timelineSnapshot(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
        let mainSess = snap.mainSession ?? store.mergedIndex(for: route.deviceId).first {
            $0.kind == "session" && $0.chatId == chatId && $0.type == "main"
        }
        func restoreSavedPositionIfAvailable() -> Bool {
            let scrollKey = store.chatKey(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
            let unreadSeq = mainSess?.unreadSequence ?? 0
            let tailID = snap.entries.last.map { store.stableViewID(for: $0.id) }
            if let saved = store.savedScrollState(forKey: scrollKey) {
                if !saved.isFresh(activitySequence: unreadSeq, tailViewID: tailID) {
                    store.clearSavedScrollState(forKey: scrollKey)
                    return false
                }
                if !saved.isAtBottom,
                   let savedID = saved.anchorViewID,
                   let idx = snap.entries.firstIndex(where: { store.stableViewID(for: $0.id) == savedID }) {
                    let needed = min(snap.entries.count, snap.entries.count - idx + 4)
                    if visibleEntryLimit < needed {
                        visibleEntryLimit = needed
                    }
                    unreadAnchorID = savedID
                    unreadAnchorOffsetFromTop = saved.anchorOffsetFromTop
                    unreadAnchorRequest &+= 1
                    return true
                }
            }
            return false
        }
        guard let main = mainSess else {
            openUnreadBaseline = OpenUnreadBaseline(sessionId: nil, readCursor: 0)
            return restoreSavedPositionIfAvailable()
        }
        let preRead = store.effectiveReadCursor(deviceId: route.deviceId, session: main)
        let unreadSeq = main.unreadSequence ?? 0
        openUnreadBaseline = OpenUnreadBaseline(sessionId: main.id, readCursor: preRead)
        guard unreadSeq > preRead else {
            return restoreSavedPositionIfAvailable()
        }
        var pending = PendingUnreadStart(
            sessionId: main.id,
            readCursor: preRead,
            unreadSequence: unreadSeq
        )
        let cachedRuns = snap.entries.compactMap { entry -> ArchiveRecord? in
            if case .mainRun(let run, _) = entry { return run }
            return nil
        }
        let match = pickFirstUnreadRun(runs: cachedRuns, readCursor: preRead)
        if match.matched, let target = match.run {
            ensureMainRunVisible(runId: target.id)
            pending.alignedRunId = target.id
            requestUnreadAnchor(runId: target.id)
        }
        pendingUnread = pending
        positionedByUnreadStart = true
        return true
    }

    private func capturePendingBaselineIfNeeded() {
        guard awaitingFreshUnreadFetch,
              let main = snapshot.mainSession else { return }
        if let existing = openUnreadBaseline, existing.sessionId != nil {
            return
        }
        let preRead = store.effectiveReadCursor(deviceId: route.deviceId, session: main)
        openUnreadBaseline = OpenUnreadBaseline(sessionId: main.id, readCursor: preRead)
        let unreadSeq = main.unreadSequence ?? 0
        if pendingUnread == nil && unreadSeq > preRead {
            pendingUnread = PendingUnreadStart(
                sessionId: main.id,
                readCursor: preRead,
                unreadSequence: unreadSeq
            )
        }
    }

    private func handleReturningToChatIfNeeded() {
        guard isVisible, !isAllTopicsMode, store.activeTopicId == nil, wasCoveredOrHidden else { return }
        wasCoveredOrHidden = false
        guard let cid = currentChatId else { return }
        let key = store.chatKey(deviceId: route.deviceId, chatId: cid, isPrivate: currentIsPrivate)
        let needsMainRefresh = store.consumeMainChatNeedsRefresh(forKey: key)

        guard let main = snapshot.mainSession else {
            if needsMainRefresh {
                Task {
                    await store.refreshChatByKey(key, showLoading: false, forceFresh: true)
                }
            }
            return
        }
        let preRead = store.effectiveReadCursor(deviceId: route.deviceId, session: main)
        let unreadSeq = main.unreadSequence ?? 0
        guard unreadSeq > preRead else {
            if needsMainRefresh {
                Task {
                    await store.refreshChatByKey(key, showLoading: false, forceFresh: true)
                }
            }
            return
        }

        pendingUnread = PendingUnreadStart(
            sessionId: main.id,
            readCursor: preRead,
            unreadSequence: unreadSeq
        )
        openUnreadBaseline = nil
        let maxRunUnread = mainRuns.compactMap(\.unreadSequence).max() ?? 0
        if maxRunUnread >= unreadSeq {
            awaitingFreshUnreadFetch = false
            advanceUnreadStart()
            if needsMainRefresh {
                Task {
                    await store.refreshChatByKey(key, showLoading: false, forceFresh: true)
                }
            }
        } else {
            awaitingFreshUnreadFetch = true
            advanceUnreadStart()
            let targetChatId = cid
            let targetIsPrivate = currentIsPrivate
            Task {
                await store.refreshChatByKey(key, showLoading: false, forceFresh: needsMainRefresh)
                guard currentChatId == targetChatId && currentIsPrivate == targetIsPrivate else { return }
                finishFreshUnreadFetch(forChatId: targetChatId)
                markMainSessionRead()
            }
        }
    }

    private func finishFreshUnreadFetch(forChatId chatId: String) {
        guard currentChatId == chatId else { return }
        capturePendingBaselineIfNeeded()
        awaitingFreshUnreadFetch = false
        if pendingUnread == nil, let baseline = openUnreadBaseline, let main = snapshot.mainSession {
            let freshUnread = main.unreadSequence ?? 0
            if freshUnread > baseline.readCursor {
                pendingUnread = PendingUnreadStart(
                    sessionId: main.id,
                    readCursor: baseline.readCursor,
                    unreadSequence: freshUnread
                )
            }
        }
        openUnreadBaseline = nil
        advanceUnreadStart()
    }

    private func advanceUnreadStart() {
        guard var pending = pendingUnread, let cid = currentChatId else { return }
        let runs = mainRuns
        if let mainUnread = snapshot.mainSession?.unreadSequence, mainUnread > pending.unreadSequence {
            pending.unreadSequence = mainUnread
        }
        let action = evaluateUnreadStart(
            pending: pending,
            runs: runs,
            oldestPagedRunId: oldestPagedMainRunId,
            awaitingFreshFetch: awaitingFreshUnreadFetch,
            hasMoreRemote: hasMoreRemoteMain,
            loadError: currentChatLoadError
        )
        switch action {
        case .wait:
            pendingUnread = pending

        case .preAlign(let runId):
            ensureMainRunVisible(runId: runId)
            if pending.alignedRunId != runId {
                pending.alignedRunId = runId
                requestUnreadAnchor(runId: runId)
            }
            pendingUnread = pending

        case .fetchEarlierPage(let preAlignRunId):
            if let runId = preAlignRunId {
                ensureMainRunVisible(runId: runId)
                if pending.alignedRunId != runId {
                    pending.alignedRunId = runId
                    requestUnreadAnchor(runId: runId)
                }
            }
            if !isLoadingOlder {
                pending.pagesFetched += 1
                pendingUnread = pending
                let targetIsPrivate = currentIsPrivate
                Task {
                    await store.loadOlderChatRuns(deviceId: route.deviceId, chatId: cid, isPrivate: targetIsPrivate)
                }
            } else {
                pendingUnread = pending
            }

        case .alignAndFinish(let runId):
            ensureMainRunVisible(runId: runId)
            let targetViewID = store.stableViewID(for: "run:\(runId)")
            if pending.alignedRunId != runId || unreadAnchorID != targetViewID {
                requestUnreadAnchor(runId: runId)
            }
            pendingUnread = nil

        case .cancel:
            let neverAligned = pending.alignedRunId == nil && unreadAnchorID == nil
            pendingUnread = nil
            if neverAligned {
                followRequest &+= 1
            }
        }
    }

    private func scheduleDeferredMarkMainSessionRead() {
        deferredMarkReadTask?.cancel()
        let targetChatId = currentChatId
        deferredMarkReadTask = Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(320))
            guard !Task.isCancelled, currentChatId == targetChatId else { return }
            deferredMarkReadTask = nil
            markMainSessionRead()
        }
    }

    private func markMainSessionRead() {
        guard isVisible, !isAllTopicsMode, scenePhase == .active, store.activeTopicId == nil else { return }
        capturePendingBaselineIfNeeded()
        guard let main = snapshot.mainSession,
              store.isSessionUnread(deviceId: route.deviceId, session: main) else { return }
        store.markSessionsRead(
            deviceId: route.deviceId,
            marks: [ReadMark(sessionId: main.id, sequence: max(main.unreadSequence ?? 0, 1))]
        )
    }

    private func buildSelection() -> ModelSelection? {
        let defs = composerDefaults
        let explicitPerm = selectedPermission?.trimmingCharacters(in: .whitespacesAndNewlines)
        let sameProviderAsDefault = selectedProviderId == nil || selectedProviderId == defs.providerId
        let sessionPerm = (!effectiveComposeNewTopic && sameProviderAsDefault) ? defs.permission : nil
        let perm = (explicitPerm?.isEmpty == false)
            ? explicitPerm
            : ((sessionPerm?.isEmpty == false && defs.isRemembered) ? sessionPerm : nil)
        let hasOverride = selectedProviderId != nil || selectedModelId != nil || selectedEffort != nil || selectedSpeed != nil || perm != nil
        guard hasOverride || defs.isRemembered else { return nil }
        let modelState = resolvedComposerModel
        let speed = selectedSpeed ?? modelState.speed
        return ModelSelection(
            provider: selectedProviderId ?? modelState.providerId ?? agentRecord?.provider,
            model: selectedModelId ?? modelState.modelId ?? agentRecord?.model,
            effort: selectedEffort ?? modelState.effort,
            fast: speed == "fast",
            speed: speed.isEmpty ? nil : speed,
            permission: perm
        )
    }

    private func handlePermissionSelection(_ permission: String, liveRun: ArchiveRecord?) {
        let modelState = resolvedComposerModel
        let prov = selectedProviderId ?? modelState.providerId ?? agentRecord?.provider ?? ""
        let mod = selectedModelId ?? modelState.modelId ?? agentRecord?.model ?? ""
        let eff = selectedEffort ?? modelState.effort
        let spd = selectedSpeed ?? modelState.speed
        let targetSessionId = effectiveComposeNewTopic ? nil : snapshot.mainSession?.id

        if let liveRun, let cid = currentChatId ?? liveRun.chatId {
            isUpdatingPermission = true
            Task {
                defer { isUpdatingPermission = false }
                do {
                    try await store.setRunPermission(
                        deviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: currentIsPrivate,
                        sessionId: liveRun.sessionId ?? targetSessionId,
                        runId: liveRun.id,
                        permission: permission
                    )
                    selectedPermission = permission
                    store.saveSessionPermission(
                        deviceId: route.deviceId,
                        sessionId: targetSessionId,
                        baseRunSequence: latestMainRunSequence,
                        provider: prov,
                        model: mod,
                        effort: eff,
                        speed: spd,
                        permission: permission
                    )
                    let cat = PermissionHelper.effectiveCatalog(
                        for: effectiveProviderCatalog,
                        fallbackProviderType: effectiveProviderId,
                        globalMode: store.effectiveGlobalPermissionMode(for: route.deviceId)
                    )
                    let label = PermissionHelper.label(providerType: cat.providerType, optionId: permission, fallbackName: cat.find(permission)?.name)
                    store.showBanner(L("已切换权限为「\(label)」", "Permission set to “\(label)”"))
                } catch {
                    Haptics.error()
                    inlineError = error.localizedDescription
                }
            }
        } else {
            selectedPermission = permission
            if let targetSessionId {
                store.saveSessionPermission(
                    deviceId: route.deviceId,
                    sessionId: targetSessionId,
                    baseRunSequence: latestMainRunSequence,
                    provider: prov,
                    model: mod,
                    effort: eff,
                    speed: spd,
                    permission: permission
                )
            } else {
                persistCurrentDraft(immediate: true)
            }
            let activeNonLiveRun: ArchiveRecord? = (!effectiveComposeNewTopic && editingQueuedRun == nil) ? activeMainRun : nil
            let matchesRunningTurn = activeNonLiveRun != nil
                && (activeNonLiveRun?.status == "running" || activeNonLiveRun?.status == "waiting_user")
                && activeNonLiveRun?.provider == prov
            let cat = PermissionHelper.effectiveCatalog(
                for: effectiveProviderCatalog,
                fallbackProviderType: effectiveProviderId,
                globalMode: store.effectiveGlobalPermissionMode(for: route.deviceId)
            )
            let label = PermissionHelper.label(providerType: cat.providerType, optionId: permission, fallbackName: cat.find(permission)?.name)
            if matchesRunningTurn {
                store.showBanner(L("已设为「\(label)」，下条消息生效", "Permission set to “\(label)” (applies next message)"))
            } else {
                store.showBanner(L("已设为「\(label)」", "Permission set to “\(label)”"))
            }
        }
    }

    private func handleToggleAllowApprovals(run: ArchiveRecord, allow: Bool) {
        guard let cid = currentChatId ?? run.chatId else { return }
        isUpdatingPermission = true
        Task {
            defer { isUpdatingPermission = false }
            do {
                try await store.setRunApprovals(
                    deviceId: route.deviceId,
                    chatId: cid,
                    isPrivate: currentIsPrivate,
                    sessionId: run.sessionId,
                    runId: run.id,
                    allow: allow
                )
                store.showBanner(allow ? L("本轮已开启自动批准", "Auto-approve enabled for this turn") : L("已恢复本轮询问确认", "Approval prompts resumed for this turn"))
            } catch {
                Haptics.error()
                inlineError = error.localizedDescription
            }
        }
    }

    private func appendReference(_ ref: MessageReference, replacingRange: Range<String.Index>?, refocusInline: Bool = true) {
        let token = "\(ref.kind == "skill" ? "$" : "@")\(ref.name) "
        if let range = replacingRange {
            composerText.replaceSubrange(range, with: token)
        } else if composerText.isEmpty || composerText.last?.isWhitespace == true || composerText.last?.isNewline == true {
            composerText.append(token)
        } else {
            composerText.append(" \(token)")
        }
        if !draftReferences.contains(where: { $0.id == ref.id }) {
            draftReferences.append(ref)
        }
        suggestionDismissed = true
        if refocusInline {
            inputFocused = true
        }
    }

    private func startAfterMode() {
        comparisonSlots = nil
        comparisonSharedScope = false
        if afterRunIds == nil {
            let defaults = store.defaultWaitRunIds(from: waitableRunCandidates)
            afterRunIds = defaults
        }
        dismissComposerKeyboard()
        showWaitRunPicker = true
    }

    private func startCompareMode() {
        afterRunIds = nil
        sideModeEnabled = false
        composeNewTopic = true
        if comparisonSlots == nil {
            let providers = store.providerCatalogs(deviceId: route.deviceId, fallbackAgent: agentRecord)
            let firstProvider = selectedProviderId ?? composerDefaults.providerId ?? agentRecord?.provider
            var initial: [ComparisonDraftSlot] = [
                ComparisonDraftSlot(
                    id: UUID().uuidString.lowercased(),
                    agentId: route.agentId,
                    providerId: firstProvider,
                    modelId: selectedModelId,
                    effort: selectedEffort,
                    speed: selectedSpeed,
                    permission: selectedPermission
                )
            ]
            if let second = providers.first(where: { $0.id != firstProvider }) {
                initial.append(ComparisonDraftSlot(
                    id: UUID().uuidString.lowercased(),
                    agentId: route.agentId,
                    providerId: second.id
                ))
            } else if let fallbackProv = providers.first?.id ?? firstProvider {
                initial.append(ComparisonDraftSlot(
                    id: UUID().uuidString.lowercased(),
                    agentId: route.agentId,
                    providerId: fallbackProv
                ))
            }
            comparisonSlots = initial
            Task {
                let info = await store.fetchComparisonScopeInfo(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: currentChatId
                )
                comparisonScopeInfo = info
                if ComparisonModePreference.saved() == nil {
                    comparisonMode = (info.hasGitRepo && !info.hasSetup) ? "worktree" : "chat"
                }
            }
        }
    }

    private func cancelSideMode(focusInline: Bool = true) {
        guard !isSending else { return }
        Haptics.light()
        let stripped = sidePrefix.matched ? sidePrefix.text : composerText
        sideModeEnabled = false
        if sidePrefix.matched {
            composerText = stripped
        }
        persistCurrentDraft(immediate: true)
        if focusInline {
            inputFocused = true
        }
    }

    private func toggleSideMode(focusInline: Bool = true) {
        guard !isSending else { return }
        if isSideMode {
            cancelSideMode(focusInline: focusInline)
        } else if canStartSide {
            Haptics.light()
            sideModeEnabled = true
            comparisonSlots = nil
            comparisonSharedScope = false
            persistCurrentDraft(immediate: true)
            if focusInline {
                inputFocused = true
            }
        }
    }

    private func performContextReset(mode: String) {
        guard !isResettingContext, !isSending else { return }
        if activeMainRun != nil || !snapshot.mainQueuedRuns.isEmpty {
            store.showBanner(L("当前有任务在运行，待完成后可整理上下文", "Wait for the active turn to finish before resetting context"))
            return
        }
        guard let cid = currentChatId, let main = snapshot.mainSession else { return }
        Haptics.light()
        isResettingContext = true
        inlineError = nil
        let expectEpoch = main.contextResets?.count ?? 0
        Task {
            defer { isResettingContext = false }
            do {
                _ = try await store.resetSessionContext(
                    deviceId: route.deviceId,
                    chatId: cid,
                    isPrivate: currentIsPrivate,
                    sessionId: main.id,
                    mode: mode,
                    expectEpoch: expectEpoch
                )
                animatedFollowRequest &+= 1
                store.showBanner(
                    mode == "clear"
                        ? L("已清空当前上下文，发下一句前可撤销", "Context cleared — undo before sending your next message")
                        : L("已整理上一段对话，发下一句前可撤销", "Context summarized — undo before sending your next message")
                )
            } catch {
                Haptics.error()
                inlineError = error.localizedDescription
            }
        }
    }

    private func performUndoContextReset(resetId: String) {
        guard undoingContextResetId == nil, let cid = currentChatId, let main = snapshot.mainSession else { return }
        undoingContextResetId = resetId
        inlineError = nil
        Task {
            defer { undoingContextResetId = nil }
            do {
                _ = try await store.undoSessionContextReset(
                    deviceId: route.deviceId,
                    chatId: cid,
                    isPrivate: currentIsPrivate,
                    sessionId: main.id,
                    resetId: resetId
                )
                store.showBanner(L("已撤销整理，恢复原上下文", "Restored previous context"))
            } catch {
                Haptics.error()
                inlineError = error.localizedDescription
            }
        }
    }

    private func applySlashCommand(_ cmd: String, replacingRange: Range<String.Index>, refocusInline: Bool = true) {
        if cmd == "new" || cmd == "clear" {
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            persistCurrentDraft(immediate: true)
            performContextReset(mode: cmd == "clear" ? "clear" : "summary")
            return
        }
        if cmd == "side" {
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            toggleSideMode(focusInline: refocusInline)
            return
        }
        if cmd == "topic" {
            composeNewTopic = true
            sideModeEnabled = false
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            return
        }
        if cmd == "chat" {
            sideModeEnabled = false
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            if isAllTopicsMode {
                store.showBanner(L("点顶部标题切入单个对话后可发主消息", "Tap the title above to switch into a Chat before sending to Main Chat"))
            } else {
                composeNewTopic = false
            }
            return
        }
        if cmd == "after" {
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            startAfterMode()
            return
        }
        if cmd == "compare" {
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            startCompareMode()
            return
        }
        if cmd == "model" {
            composerText.replaceSubrange(replacingRange, with: "")
            suggestionDismissed = true
            openModelPicker()
            return
        }
        composerText.replaceSubrange(replacingRange, with: "/\(cmd) ")
        suggestionDismissed = true
        if refocusInline {
            inputFocused = true
        }
    }

    private func validateAttachmentBudget(adding size: Int64, isImage: Bool, excluding draftId: UUID) -> String? {
        let active = draftAttachments.filter { $0.id != draftId && $0.error == nil }
        let total = active.reduce(Int64(0)) { $0 + ($1.uploaded?.size ?? $1.fileSize ?? 0) }
        if total + size > AttachmentLimits.maxTotalBytes {
            return L("附件总大小不能超过 400 MB", "Total attachments cannot exceed 400 MB")
        }
        if isImage {
            let imageTotal = active.filter(\.isImage).reduce(Int64(0)) { $0 + ($1.uploaded?.size ?? $1.fileSize ?? 0) }
            if imageTotal + size > AttachmentLimits.maxImageTotalBytes {
                return L("图片总大小不能超过 20 MB", "Total images cannot exceed 20 MB")
            }
        }
        return nil
    }

    private func removeDraftAttachment(_ id: UUID) {
        attachmentUploadTasks.removeValue(forKey: id)?.cancel()
        if let existing = draftAttachments.first(where: { $0.id == id }) {
            ComposerMediaHelper.cleanupTempFile(existing.retryFileURL)
            if existing.localPreviewURL != existing.retryFileURL {
                ComposerMediaHelper.cleanupTempFile(existing.localPreviewURL)
            }
            if let uploadedId = existing.uploaded?.id {
                let devId = route.deviceId
                Task { await store.deleteAttachment(deviceId: devId, attachmentId: uploadedId) }
            }
        }
        draftAttachments.removeAll { $0.id == id }
        persistCurrentDraft(immediate: true)
    }

    private func startFileAttachmentUpload(
        draftId: UUID,
        fileName: String,
        fileURL: URL,
        fileSize: Int64,
        isImage: Bool,
        isVideo: Bool,
        targetChatId: String?,
        targetAgentId: String,
        originDraftKey: String
    ) {
        let devId = route.deviceId
        let task = Task {
            defer { attachmentUploadTasks.removeValue(forKey: draftId) }
            do {
                let ref = try await store.uploadAttachmentFile(
                    deviceId: devId,
                    chatId: targetChatId,
                    agentId: targetAgentId,
                    fileName: fileName,
                    fileURL: fileURL,
                    fileSize: fileSize,
                    onProgress: { fraction in
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) { $0.progress = fraction }
                        }
                    }
                )
                let uploadedImageData: Data? = isImage
                    ? (try? await Task.detached(priority: .utility, operation: { try Data(contentsOf: fileURL) }).value)
                    : nil
                ComposerMediaHelper.cleanupTempFile(fileURL)
                let persisted = PersistedDraftAttachment(
                    id: draftId,
                    fileName: fileName,
                    isImage: isImage,
                    uploaded: ref
                )
                if isVisible && activeDraftKey == originDraftKey {
                    if draftAttachments.contains(where: { $0.id == draftId }) {
                        if let uploadedImageData {
                            store.media.storeAttachment(
                                data: uploadedImageData,
                                space: store.activeSpace?.id,
                                device: devId,
                                id: ref.id
                            )
                        }
                        updateDraftAttachment(draftId) {
                            $0.uploaded = ref
                            $0.isUploading = false
                            $0.isVideo = isVideo || ref.isVideo
                            $0.progress = nil
                            $0.retryFileURL = nil
                            $0.localPreviewURL = nil
                            $0.fileSize = ref.size ?? fileSize
                            $0.error = nil
                        }
                        persistCurrentDraft(immediate: true)
                    } else {
                        await store.deleteAttachment(deviceId: devId, attachmentId: ref.id)
                    }
                } else {
                    if let uploadedImageData {
                        store.media.storeAttachment(
                            data: uploadedImageData,
                            space: store.activeSpace?.id,
                            device: devId,
                            id: ref.id
                        )
                    }
                    store.appendUploadedAttachmentToDraft(persisted, forKey: originDraftKey, isChatComposer: true)
                }
            } catch is CancellationError {
                ComposerMediaHelper.cleanupTempFile(fileURL)
            } catch {
                if activeDraftKey == originDraftKey && draftAttachments.contains(where: { $0.id == draftId }) {
                    updateDraftAttachment(draftId) {
                        $0.isUploading = false
                        $0.progress = nil
                        $0.retryFileURL = fileURL
                        $0.fileSize = fileSize
                        $0.error = error.localizedDescription
                    }
                } else {
                    ComposerMediaHelper.cleanupTempFile(fileURL)
                }
            }
        }
        attachmentUploadTasks[draftId] = task
    }

    private func retryDraftAttachment(_ id: UUID) {
        guard let item = draftAttachments.first(where: { $0.id == id }) else { return }
        if let fileURL = item.retryFileURL {
            let fileSize = item.fileSize
                ?? ((try? FileManager.default.attributesOfItem(atPath: fileURL.path)[.size] as? NSNumber)?.int64Value ?? 0)
            if let budgetError = validateAttachmentBudget(adding: fileSize, isImage: item.isImage, excluding: id) {
                updateDraftAttachment(id) { $0.error = budgetError }
                return
            }
            updateDraftAttachment(id) {
                $0.isUploading = true
                $0.error = nil
                $0.progress = 0
            }
            startFileAttachmentUpload(
                draftId: id,
                fileName: item.fileName,
                fileURL: fileURL,
                fileSize: fileSize,
                isImage: item.isImage,
                isVideo: item.isVideo,
                targetChatId: effectiveSendChatId,
                targetAgentId: route.agentId,
                originDraftKey: activeDraftKey
            )
            return
        }
        guard item.isImage, let previewData = item.localPreviewData, !previewData.isEmpty else { return }
        let byteSize = Int64(previewData.count)
        if byteSize > AttachmentLimits.maxImageBytes {
            updateDraftAttachment(id) { $0.error = L("图片超过 5 MB 限制", "Image exceeds 5 MB limit") }
            return
        }
        if let budgetError = validateAttachmentBudget(adding: byteSize, isImage: true, excluding: id) {
            updateDraftAttachment(id) { $0.error = budgetError }
            return
        }
        let fileName = item.fileName
        let devId = route.deviceId
        let targetChatId = effectiveSendChatId
        let targetAgentId = route.agentId
        let originDraftKey = activeDraftKey
        updateDraftAttachment(id) {
            $0.isUploading = true
            $0.error = nil
            $0.progress = nil
        }
        let task = Task {
            defer { attachmentUploadTasks.removeValue(forKey: id) }
            do {
                let ref = try await store.uploadAttachment(
                    deviceId: devId,
                    chatId: targetChatId,
                    agentId: targetAgentId,
                    fileName: fileName,
                    data: previewData
                )
                let persisted = PersistedDraftAttachment(
                    id: id,
                    fileName: fileName,
                    isImage: true,
                    uploaded: ref
                )
                if isVisible && activeDraftKey == originDraftKey {
                    if draftAttachments.contains(where: { $0.id == id }) {
                        let cached = store.media.storeAttachment(
                            data: previewData,
                            space: store.activeSpace?.id,
                            device: devId,
                            id: ref.id
                        )
                        updateDraftAttachment(id) {
                            $0.uploaded = ref
                            $0.isUploading = false
                            $0.fileSize = ref.size ?? byteSize
                            if cached {
                                $0.localPreviewData = nil
                            }
                        }
                        persistCurrentDraft(immediate: true)
                    } else {
                        await store.deleteAttachment(deviceId: devId, attachmentId: ref.id)
                    }
                } else {
                    store.media.storeAttachment(
                        data: previewData,
                        space: store.activeSpace?.id,
                        device: devId,
                        id: ref.id
                    )
                    store.appendUploadedAttachmentToDraft(persisted, forKey: originDraftKey, isChatComposer: true)
                }
            } catch is CancellationError {
                return
            } catch {
                if activeDraftKey == originDraftKey {
                    updateDraftAttachment(id) {
                        $0.isUploading = false
                        $0.error = error.localizedDescription
                    }
                }
            }
        }
        attachmentUploadTasks[id] = task
    }

    private func handlePickedPhotos(_ items: [PhotosPickerItem]) {
        let targetChatId = effectiveSendChatId
        let targetAgentId = route.agentId
        let originDraftKey = activeDraftKey
        let devId = route.deviceId
        for (idx, item) in items.enumerated() {
            guard draftAttachments.count < AttachmentLimits.maxCount else { break }
            let isVideo = ComposerMediaHelper.isVideoItem(item)
            let draftId = UUID()
            draftAttachments.append(DraftAttachmentItem(
                id: draftId,
                fileName: isVideo ? L("视频 \(idx + 1)", "Video \(idx + 1)") : L("图片 \(idx + 1)", "Image \(idx + 1)"),
                isImage: !isVideo,
                thumbnail: nil,
                uploaded: nil,
                isUploading: true,
                error: nil,
                isVideo: isVideo
            ))
            let task = Task {
                if isVideo {
                    do {
                        let prepared = try await ComposerMediaHelper.prepareVideo(item: item, index: idx + 1)
                        try Task.checkCancellation()
                        if activeDraftKey == originDraftKey {
                            if !draftAttachments.contains(where: { $0.id == draftId }) {
                                ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                                attachmentUploadTasks.removeValue(forKey: draftId)
                                return
                            }
                            if let budgetError = validateAttachmentBudget(adding: prepared.fileSize, isImage: false, excluding: draftId) {
                                ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                                updateDraftAttachment(draftId) {
                                    $0.fileName = prepared.fileName
                                    $0.thumbnail = prepared.thumbnail
                                    $0.isUploading = false
                                    $0.error = budgetError
                                }
                                attachmentUploadTasks.removeValue(forKey: draftId)
                                return
                            }
                            updateDraftAttachment(draftId) {
                                $0.thumbnail = prepared.thumbnail
                                $0.fileName = prepared.fileName
                                $0.fileSize = prepared.fileSize
                                $0.progress = 0
                            }
                        }
                        startFileAttachmentUpload(
                            draftId: draftId,
                            fileName: prepared.fileName,
                            fileURL: prepared.fileURL,
                            fileSize: prepared.fileSize,
                            isImage: false,
                            isVideo: true,
                            targetChatId: targetChatId,
                            targetAgentId: targetAgentId,
                            originDraftKey: originDraftKey
                        )
                    } catch is CancellationError {
                        attachmentUploadTasks.removeValue(forKey: draftId)
                    } catch {
                        attachmentUploadTasks.removeValue(forKey: draftId)
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) {
                                $0.isUploading = false
                                $0.error = error.localizedDescription
                            }
                        }
                    }
                    return
                }

                defer { attachmentUploadTasks.removeValue(forKey: draftId) }
                guard let prepared = await ComposerMediaHelper.preparePhoto(item: item, index: idx + 1) else {
                    if activeDraftKey == originDraftKey {
                        updateDraftAttachment(draftId) { $0.isUploading = false; $0.error = L("读取图片失败", "Failed to read image") }
                    }
                    return
                }
                guard !Task.isCancelled else { return }
                let byteSize = Int64(prepared.data.count)
                if byteSize > AttachmentLimits.maxImageBytes {
                    if activeDraftKey == originDraftKey {
                        updateDraftAttachment(draftId) {
                            $0.thumbnail = prepared.thumbnail
                            $0.fileName = prepared.fileName
                            $0.localPreviewData = prepared.data
                            $0.isUploading = false
                            $0.error = L("图片超过 5 MB 限制", "Image exceeds 5 MB limit")
                        }
                    }
                    return
                }
                if activeDraftKey == originDraftKey {
                    if let budgetError = validateAttachmentBudget(adding: byteSize, isImage: true, excluding: draftId) {
                        updateDraftAttachment(draftId) {
                            $0.thumbnail = prepared.thumbnail
                            $0.fileName = prepared.fileName
                            $0.localPreviewData = prepared.data
                            $0.isUploading = false
                            $0.error = budgetError
                        }
                        return
                    }
                    updateDraftAttachment(draftId) {
                        $0.thumbnail = prepared.thumbnail
                        $0.fileName = prepared.fileName
                        $0.fileSize = byteSize
                        $0.localPreviewData = prepared.data
                    }
                }
                do {
                    let ref = try await store.uploadAttachment(
                        deviceId: devId,
                        chatId: targetChatId,
                        agentId: targetAgentId,
                        fileName: prepared.fileName,
                        data: prepared.data
                    )
                    let persisted = PersistedDraftAttachment(
                        id: draftId,
                        fileName: prepared.fileName,
                        isImage: true,
                        uploaded: ref
                    )
                    if isVisible && activeDraftKey == originDraftKey {
                        if draftAttachments.contains(where: { $0.id == draftId }) {
                            let cached = store.media.storeAttachment(
                                data: prepared.data,
                                space: store.activeSpace?.id,
                                device: devId,
                                id: ref.id
                            )
                            updateDraftAttachment(draftId) {
                                $0.uploaded = ref
                                $0.isUploading = false
                                $0.fileSize = ref.size ?? byteSize
                                if cached {
                                    $0.localPreviewData = nil
                                }
                            }
                            persistCurrentDraft(immediate: true)
                        } else {
                            await store.deleteAttachment(deviceId: devId, attachmentId: ref.id)
                        }
                    } else {
                        store.media.storeAttachment(
                            data: prepared.data,
                            space: store.activeSpace?.id,
                            device: devId,
                            id: ref.id
                        )
                        store.appendUploadedAttachmentToDraft(persisted, forKey: originDraftKey, isChatComposer: true)
                    }
                } catch is CancellationError {
                    return
                } catch {
                    if activeDraftKey == originDraftKey {
                        updateDraftAttachment(draftId) {
                            $0.isUploading = false
                            $0.error = error.localizedDescription
                        }
                    }
                }
            }
            attachmentUploadTasks[draftId] = task
        }
    }

    private func handlePickedFiles(_ urls: [URL], removeSource: Bool = false) {
        let targetChatId = effectiveSendChatId
        let targetAgentId = route.agentId
        let originDraftKey = activeDraftKey
        for url in urls {
            guard draftAttachments.count < AttachmentLimits.maxCount else {
                if removeSource {
                    try? FileManager.default.removeItem(at: url)
                    store.showBanner(L("已达到附件数量上限", "Attachment limit reached"))
                }
                continue
            }
            let draftId = UUID()
            let fallbackName = url.lastPathComponent.isEmpty ? L("文件", "File") : url.lastPathComponent
            let ext = url.pathExtension.lowercased()
            let isImg = AttachmentLimits.imageExtensions.contains(ext)
            let isVid = AttachmentLimits.videoExtensions.contains(ext)
            draftAttachments.append(DraftAttachmentItem(
                id: draftId,
                fileName: fallbackName,
                isImage: isImg,
                thumbnail: nil,
                uploaded: nil,
                isUploading: true,
                error: nil,
                isVideo: isVid
            ))
            let task = Task {
                defer { if removeSource { try? FileManager.default.removeItem(at: url) } }
                do {
                    let prepared = try await ComposerMediaHelper.prepareFileURL(url: url)
                    try Task.checkCancellation()
                    if activeDraftKey == originDraftKey {
                        if !draftAttachments.contains(where: { $0.id == draftId }) {
                            ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                            attachmentUploadTasks.removeValue(forKey: draftId)
                            return
                        }
                        if let budgetError = validateAttachmentBudget(adding: prepared.fileSize, isImage: prepared.isImage, excluding: draftId) {
                            ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                            updateDraftAttachment(draftId) {
                                $0.fileName = prepared.fileName
                                $0.thumbnail = prepared.thumbnail
                                $0.isUploading = false
                                $0.error = budgetError
                            }
                            attachmentUploadTasks.removeValue(forKey: draftId)
                            return
                        }
                        updateDraftAttachment(draftId) {
                            $0.fileName = prepared.fileName
                            $0.thumbnail = prepared.thumbnail
                            $0.isVideo = prepared.isVideo
                            $0.fileSize = prepared.fileSize
                            $0.progress = 0
                            if prepared.isImage {
                                $0.localPreviewURL = prepared.fileURL
                            }
                        }
                    }
                    startFileAttachmentUpload(
                        draftId: draftId,
                        fileName: prepared.fileName,
                        fileURL: prepared.fileURL,
                        fileSize: prepared.fileSize,
                        isImage: prepared.isImage,
                        isVideo: prepared.isVideo,
                        targetChatId: targetChatId,
                        targetAgentId: targetAgentId,
                        originDraftKey: originDraftKey
                    )
                } catch is CancellationError {
                    attachmentUploadTasks.removeValue(forKey: draftId)
                } catch {
                    attachmentUploadTasks.removeValue(forKey: draftId)
                    if activeDraftKey == originDraftKey {
                        updateDraftAttachment(draftId) {
                            $0.isUploading = false
                            $0.error = error.localizedDescription
                        }
                    }
                }
            }
            attachmentUploadTasks[draftId] = task
        }
    }

    private func updateDraftAttachment(_ id: UUID, _ mutate: (inout DraftAttachmentItem) -> Void) {
        if let idx = draftAttachments.firstIndex(where: { $0.id == id }) {
            mutate(&draftAttachments[idx])
        }
    }

    private func consumePendingSharedIntakeIfNeeded() {
        guard let intake = store.pendingSharedIntake,
              intake.deviceId == route.deviceId,
              intake.agentId == route.agentId else {
            return
        }
        store.pendingSharedIntake = nil
        ingestSharedIntake(intake)
    }

    private func ingestSharedIntake(_ intake: PendingSharedIntake) {
        if editingQueuedRun != nil {
            cancelEditingQueuedRun()
        }

        let cleanText = (intake.sharedText ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        var addedText = false
        if !cleanText.isEmpty {
            if composerText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                composerText = cleanText
            } else {
                composerText += "\n\n" + cleanText
            }
            addedText = true
            persistCurrentDraft(immediate: true)
        }

        let targetChatId = effectiveSendChatId
        let targetAgentId = route.agentId
        let originDraftKey = activeDraftKey
        let devId = route.deviceId

        let availableSlots = max(0, AttachmentLimits.maxCount - draftAttachments.count)
        let accepted = Array(intake.items.prefix(availableSlots))
        let skippedByCapacity = intake.items.count - accepted.count

        if accepted.isEmpty {
            LeverSharedInboxStore.deleteBatch(id: intake.batchId)
            if skippedByCapacity > 0 {
                store.showBanner(
                    L(
                        "当前输入框已有 \(AttachmentLimits.maxCount) 个附件，无法继续添加",
                        "Composer already has \(AttachmentLimits.maxCount) attachments"
                    ),
                    actionLabel: nil,
                    tone: .info,
                    action: nil
                )
            } else if addedText {
                store.showBanner(L("已带入分享内容到输入框", "Added shared content to composer"))
            }
            return
        }

        let batchId = intake.batchId
        var remainingReads = accepted.count
        let markOneReadFinished: @MainActor () -> Void = {
            remainingReads -= 1
            if remainingReads <= 0 {
                LeverSharedInboxStore.deleteBatch(id: batchId)
            }
        }

        for (idx, item) in accepted.enumerated() {
            guard let sourceURL = LeverSharedInboxStore.fileURL(batchId: batchId, storedFileName: item.storedFileName) else {
                markOneReadFinished()
                continue
            }
            let draftId = UUID()
            draftAttachments.append(DraftAttachmentItem(
                id: draftId,
                fileName: item.fileName,
                isImage: item.isImage,
                thumbnail: nil,
                uploaded: nil,
                isUploading: true,
                error: nil,
                isVideo: item.isVideo,
                fileSize: item.fileSize
            ))

            if item.isImage {
                let task = Task {
                    defer { attachmentUploadTasks.removeValue(forKey: draftId) }
                    let prepared = await ComposerMediaHelper.prepareImageFile(
                        url: sourceURL,
                        preferredName: item.fileName,
                        index: idx + 1
                    )
                    markOneReadFinished()
                    guard !Task.isCancelled else { return }
                    guard let prepared else {
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) {
                                $0.isUploading = false
                                $0.error = L("读取图片失败", "Failed to read image")
                            }
                        }
                        return
                    }
                    let byteSize = Int64(prepared.data.count)
                    if byteSize > AttachmentLimits.maxImageBytes {
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) {
                                $0.thumbnail = prepared.thumbnail
                                $0.fileName = prepared.fileName
                                $0.localPreviewData = prepared.data
                                $0.isUploading = false
                                $0.error = L("图片超过 5 MB 限制", "Image exceeds 5 MB limit")
                            }
                        }
                        return
                    }
                    if activeDraftKey == originDraftKey {
                        if let budgetError = validateAttachmentBudget(adding: byteSize, isImage: true, excluding: draftId) {
                            updateDraftAttachment(draftId) {
                                $0.thumbnail = prepared.thumbnail
                                $0.fileName = prepared.fileName
                                $0.localPreviewData = prepared.data
                                $0.isUploading = false
                                $0.error = budgetError
                            }
                            return
                        }
                        updateDraftAttachment(draftId) {
                            $0.thumbnail = prepared.thumbnail
                            $0.fileName = prepared.fileName
                            $0.fileSize = byteSize
                            $0.localPreviewData = prepared.data
                        }
                    }
                    do {
                        let ref = try await store.uploadAttachment(
                            deviceId: devId,
                            chatId: targetChatId,
                            agentId: targetAgentId,
                            fileName: prepared.fileName,
                            data: prepared.data
                        )
                        let persisted = PersistedDraftAttachment(
                            id: draftId,
                            fileName: prepared.fileName,
                            isImage: true,
                            uploaded: ref
                        )
                        if isVisible && activeDraftKey == originDraftKey {
                            if draftAttachments.contains(where: { $0.id == draftId }) {
                                let cached = store.media.storeAttachment(
                                    data: prepared.data,
                                    space: store.activeSpace?.id,
                                    device: devId,
                                    id: ref.id
                                )
                                updateDraftAttachment(draftId) {
                                    $0.uploaded = ref
                                    $0.isUploading = false
                                    $0.fileSize = ref.size ?? byteSize
                                    if cached {
                                        $0.localPreviewData = nil
                                    }
                                }
                                persistCurrentDraft(immediate: true)
                            } else {
                                await store.deleteAttachment(deviceId: devId, attachmentId: ref.id)
                            }
                        } else {
                            store.media.storeAttachment(
                                data: prepared.data,
                                space: store.activeSpace?.id,
                                device: devId,
                                id: ref.id
                            )
                            store.appendUploadedAttachmentToDraft(persisted, forKey: originDraftKey, isChatComposer: true)
                        }
                    } catch is CancellationError {
                        return
                    } catch {
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) {
                                $0.isUploading = false
                                $0.error = error.localizedDescription
                            }
                        }
                    }
                }
                attachmentUploadTasks[draftId] = task
            } else {
                let task = Task {
                    var readAccounted = false
                    let finishReadOnce = {
                        if !readAccounted {
                            readAccounted = true
                            markOneReadFinished()
                        }
                    }
                    do {
                        let prepared = try await ComposerMediaHelper.prepareFileURL(url: sourceURL)
                        finishReadOnce()
                        try Task.checkCancellation()
                        if activeDraftKey == originDraftKey {
                            if !draftAttachments.contains(where: { $0.id == draftId }) {
                                ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                                attachmentUploadTasks.removeValue(forKey: draftId)
                                return
                            }
                            if let budgetError = validateAttachmentBudget(adding: prepared.fileSize, isImage: prepared.isImage, excluding: draftId) {
                                ComposerMediaHelper.cleanupTempFile(prepared.fileURL)
                                updateDraftAttachment(draftId) {
                                    $0.fileName = item.fileName
                                    $0.thumbnail = prepared.thumbnail
                                    $0.isUploading = false
                                    $0.error = budgetError
                                }
                                attachmentUploadTasks.removeValue(forKey: draftId)
                                return
                            }
                            updateDraftAttachment(draftId) {
                                $0.fileName = item.fileName
                                $0.thumbnail = prepared.thumbnail
                                $0.isVideo = prepared.isVideo || item.isVideo
                                $0.fileSize = prepared.fileSize
                                $0.progress = 0
                            }
                        }
                        startFileAttachmentUpload(
                            draftId: draftId,
                            fileName: item.fileName,
                            fileURL: prepared.fileURL,
                            fileSize: prepared.fileSize,
                            isImage: prepared.isImage,
                            isVideo: prepared.isVideo || item.isVideo,
                            targetChatId: targetChatId,
                            targetAgentId: targetAgentId,
                            originDraftKey: originDraftKey
                        )
                    } catch is CancellationError {
                        finishReadOnce()
                        attachmentUploadTasks.removeValue(forKey: draftId)
                    } catch {
                        finishReadOnce()
                        attachmentUploadTasks.removeValue(forKey: draftId)
                        if activeDraftKey == originDraftKey {
                            updateDraftAttachment(draftId) {
                                $0.isUploading = false
                                $0.error = error.localizedDescription
                            }
                        }
                    }
                }
                attachmentUploadTasks[draftId] = task
            }
        }

        let allImages = accepted.allSatisfy(\.isImage)
        let count = accepted.count
        let baseMessage: String = allImages
            ? L("已带入 \(count) 张图片到输入框", count == 1 ? "Added 1 image to composer" : "Added \(count) images to composer")
            : L("已带入 \(count) 个附件到输入框", count == 1 ? "Added 1 attachment to composer" : "Added \(count) attachments to composer")
        let isOffline = store.hostDevices.first(where: { $0.id == route.deviceId })?.online == false
        let suffix: String
        if skippedByCapacity > 0 || intake.truncatedCount > 0 {
            suffix = L("（单次最多 \(AttachmentLimits.maxCount) 个附件）", " (max \(AttachmentLimits.maxCount) attachments)")
        } else if isOffline {
            suffix = L("（设备当前离线）", " (device offline)")
        } else {
            suffix = ""
        }
        store.showBanner(baseMessage + suffix)
    }

    private func reconcileArrivalState() {
        arrivalState.reconcile(
            viewIDs: displayedEntryViewIDs,
            initialLoadFinished: initialLoadFinished,
            isVisible: isVisible,
            isLoadingOlder: isLoadingOlder
        )
    }

    private func beginEditingQueuedRun(_ run: ArchiveRecord) {
        guard !isSending else { return }
        if editingQueuedRun == nil {
            preEditDraft = currentDraftPayload()
        }
        editingQueuedRun = run
        sideModeEnabled = false
        comparisonSlots = nil
        comparisonSharedScope = false
        composerText = run.text ?? ""
        composeNewTopic = run.operation == "topic"
        draftReferences = run.references ?? []
        draftAttachments = (run.attachments ?? []).map { att in
            DraftAttachmentItem(
                id: UUID(),
                fileName: att.name,
                isImage: att.isImage,
                thumbnail: nil,
                uploaded: att,
                isUploading: false,
                error: nil
            )
        }
        afterRunIds = (run.afterRunIds?.isEmpty == false) ? run.afterRunIds : nil
        if let p = run.provider, !p.isEmpty { selectedProviderId = p }
        if let m = run.model, !m.isEmpty { selectedModelId = m }
        if let e = run.effort, !e.isEmpty { selectedEffort = e }
        let sp = run.resolvedSpeed
        selectedSpeed = sp.isEmpty ? nil : sp
        selectedPermission = (run.permission?.isEmpty == false) ? run.permission : nil
        inputFocused = true
    }

    private func cancelEditingQueuedRun() {
        editingQueuedRun = nil
        selectedPermission = nil
        if let prev = preEditDraft {
            preEditDraft = nil
            composerText = prev.text
            composeNewTopic = prev.composeNewTopic
            sideModeEnabled = prev.side == true
            selectedWorkingCopyId = prev.workingCopyId
            draftReferences = prev.references
            draftAttachments = prev.attachments.map(DraftAttachmentItem.fromPersisted)
            afterRunIds = prev.afterRunIds
            comparisonSlots = prev.effectiveComparisonSlots
            comparisonMode = prev.comparisonMode ?? ComparisonModePreference.saved() ?? "worktree"
            comparisonSharedScope = prev.comparisonSharedScope ?? false
        } else {
            restoreDraft(forChatId: currentChatId)
        }
    }

    private func openRunDependency(_ dep: RunDependency) {
        if dep.topic == true {
            dismissKeyboardOnNavigation()
            persistCurrentDraft(immediate: true)
            onOpenTopic(TopicRoute(
                deviceId: route.deviceId,
                agentId: dep.agentId,
                chatId: dep.chatId,
                isPrivate: currentIsPrivate,
                topicId: dep.sessionId
            ))
        }
    }

    private func buildComparisonContenders(for slots: [ComparisonDraftSlot]) -> [ComparisonContenderPayload] {
        var result: [ComparisonContenderPayload] = []
        for slot in slots {
            let agent = store.agentRecord(deviceId: route.deviceId, agentId: slot.agentId)
            let providers = store.providerCatalogs(deviceId: route.deviceId, fallbackAgent: agent)
            let resolved = ResolvedComposerModel.resolve(
                providers: providers,
                fallbackAgent: agent,
                selectedProviderId: slot.providerId,
                selectedModelId: slot.modelId,
                selectedEffort: slot.effort,
                selectedSpeed: slot.speed,
                defaultProviderId: agent?.provider,
                defaultModelId: agent?.model,
                defaultEffort: agent?.effort,
                defaultSpeed: agent?.resolvedSpeed ?? ""
            )
            guard let providerId = resolved.providerId, !providerId.isEmpty else { continue }
            result.append(ComparisonContenderPayload(
                agentId: slot.agentId,
                selection: ComparisonSelectionPayload(
                    provider: providerId,
                    model: resolved.modelId ?? "",
                    effort: resolved.effort ?? "",
                    fast: resolved.speed == "fast",
                    speed: resolved.speed.isEmpty ? nil : resolved.speed,
                    permission: (slot.permission?.isEmpty == false) ? slot.permission : nil,
                    modelName: resolved.modelName.isEmpty ? nil : resolved.modelName
                )
            ))
        }
        return result
    }

    private var canSaveInputDraft: Bool {
        guard let works, works.canEditNotes(route.deviceId), editingQueuedRun == nil, editingSentRun == nil else {
            return false
        }
        return !effectiveComposerText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private func saveComposerInputDraft() {
        guard let works, canSaveInputDraft else { return }
        let textToSave = effectiveComposerText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !textToSave.isEmpty else { return }
        let sid = snapshot.mainSession?.id
        let chatLabel = currentChatId.flatMap { cid in
            store.mergedIndex(for: route.deviceId).first(where: { $0.kind == "chat" && $0.id == cid })?.title
        } ?? agentName
        let currentAgentName = agentName
        let keptAttachments = draftAttachments.count
        composerText = ""
        sourceNoteDraft = nil
        persistCurrentDraft(immediate: true)
        Task {
            if let saved = await works.saveInputDraft(
                route.deviceId,
                text: textToSave,
                sessionId: sid,
                sessionLabel: chatLabel,
                agentId: route.agentId,
                agentName: currentAgentName
            ) {
                store.showBanner(
                    keptAttachments > 0
                        ? L("已存为草稿到「\(saved.title)」，\(keptAttachments) 个附件保留在输入框", "Saved draft to “\(saved.title)” (\(keptAttachments) attachment(s) kept)")
                        : L("已存为草稿到「\(saved.title)」", "Saved draft to “\(saved.title)”")
                )
            }
        }
    }

    private func recallInputDraft(_ item: WorksStore.NoteInputDraftItem, noteId: String) {
        let existing = composerText.trimmingCharacters(in: .whitespacesAndNewlines)
        if existing.isEmpty {
            composerText = item.bodyMarkdown
        } else {
            composerText = composerText.hasSuffix("\n")
                ? composerText + item.bodyMarkdown
                : composerText + "\n" + item.bodyMarkdown
        }
        if !noteId.isEmpty {
            sourceNoteDraft = (noteId, item.rawSection)
        }
        persistCurrentDraft(immediate: true)
        inputFocused = true
    }

    private func submitMessage(deliveryOverride: String? = nil) {
        if composerText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "/draft",
           draftAttachments.isEmpty, quotedMessage == nil, works != nil {
            Haptics.light()
            composerText = ""
            persistCurrentDraft(immediate: true)
            dismissComposerKeyboard()
            showDraftsSheet = true
            return
        }
        if let resetMode = bareContextResetMode, !isSending, !isResettingContext {
            if activeMainRun != nil || !snapshot.mainQueuedRuns.isEmpty {
                store.showBanner(L("当前有任务在运行，待完成后可整理上下文", "Wait for the active turn to finish before resetting context"))
                return
            }
            composerText = ""
            persistCurrentDraft(immediate: true)
            performContextReset(mode: resetMode)
            return
        }
        if bareSideCommand && !isSending {
            Haptics.light()
            sideModeEnabled = true
            composerText = ""
            persistCurrentDraft(immediate: true)
            inputFocused = true
            return
        }
        let rawText = composerText
        let effectiveSourceText = isSideMode ? effectiveComposerText : rawText
        let text = effectiveSourceText.trimmingCharacters(in: .whitespacesAndNewlines)
        let uploadedRefs = draftAttachments.compactMap(\.uploaded)
        let uploadedIds = uploadedRefs.map(\.id)
        let savedQuote = quotedMessage
        guard (!text.isEmpty || !uploadedIds.isEmpty || savedQuote != nil), !isSending else { return }

        // 0. Editing & resending a historical sent message
        if let sentRun = editingSentRun {
            Haptics.light()
            let targetChatId = currentChatId ?? sentRun.chatId
            let selection = buildSelection()
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: draftReferences)
            isSending = true
            inlineError = nil
            Task {
                defer { isSending = false }
                do {
                    _ = try await store.sendMessage(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId,
                        isPrivate: currentIsPrivate,
                        text: text,
                        mode: .main,
                        selection: selection,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                        quote: savedQuote,
                        replaceRunId: sentRun.id
                    )
                    editingSentRun = nil
                    quotedMessage = nil
                    composerText = ""
                    draftAttachments = []
                    draftReferences = []
                } catch {
                    Haptics.error()
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 1. `/compare` multi-model / multi-agent comparison submission
        if let compSlots = comparisonSlots, editingQueuedRun == nil {
            guard compSlots.count >= 2 else {
                inlineError = L("请至少选择 2 个方案进行对比", "Select at least 2 contenders to compare")
                return
            }
            guard compSlots.count <= comparisonMaxSlots else {
                inlineError = L("隔离实作最多同时对比 \(comparisonMaxSlots) 个方案", "Isolated mode supports up to \(comparisonMaxSlots) contenders")
                return
            }
            let contenders = buildComparisonContenders(for: compSlots)
            guard contenders.count == compSlots.count else {
                inlineError = L("部分方案的模型暂不可用", "One or more selected models are unavailable")
                return
            }
            Haptics.light()
            let sourceDraftKey = activeDraftKey
            let targetChatId = effectiveSendChatId
            let targetIsPrivate = effectiveSendChatIsPrivate
            let originatedInAllTopics = isAllTopicsMode
            let savedAttachments = draftAttachments
            let savedReferences = draftReferences
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)
            let savedSharedScope = comparisonSharedScope
            let savedMode = effectiveComparisonMode

            composerText = ""
            draftAttachments = []
            draftReferences = []
            comparisonSlots = nil
            comparisonSharedScope = false
            store.clearComposerDraft(
                forKey: sourceDraftKey,
                isChatComposer: true,
                preserveMode: targetChatId != nil
            )
            cancelUnreadStartForExplicitFollow()
            animatedFollowRequest &+= 1
            isSending = true
            inlineError = nil

            Task {
                defer { isSending = false }
                do {
                    let created = try await store.createComparison(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        contenders: contenders,
                        mode: savedMode,
                        sharedScope: savedSharedScope,
                        text: text,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs
                    )
                    if originatedInAllTopics {
                        applyInPlaceChatSwitch(chatId: created.chatId, isPrivate: targetIsPrivate)
                    } else if targetChatId == nil && currentChatId == nil {
                        currentScope = .chat
                        currentChatId = created.chatId
                        currentIsPrivate = targetIsPrivate
                        initialLoadFinished = true
                        store.activeAgentTopicsKey = nil
                        store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: created.chatId, isPrivate: targetIsPrivate)
                        store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: created.chatId)
                        notifyLiveChatRoute()
                    }
                } catch {
                    Haptics.error()
                    composerText = rawText
                    draftAttachments = savedAttachments
                    draftReferences = savedReferences
                    comparisonSlots = compSlots
                    comparisonSharedScope = savedSharedScope
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 2. Editing an existing queued message
        if let editing = editingQueuedRun {
            Haptics.light()
            let sendAsNewTopic = composeNewTopic
            let targetChatId = currentChatId ?? editing.chatId
            let selection = buildSelection()
            let savedAfterIds = afterRunIds
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: draftReferences)
            let savedPreEdit = preEditDraft

            isSending = true
            inlineError = nil
            Task {
                defer { isSending = false }
                do {
                    _ = try await store.sendMessage(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId,
                        isPrivate: currentIsPrivate,
                        text: text,
                        mode: sendAsNewTopic ? .newTopic : .main,
                        selection: selection,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                        delivery: "queue",
                        afterRunIds: savedAfterIds,
                        editRunId: editing.id
                    )
                    editingQueuedRun = nil
                    preEditDraft = nil
                    if let prev = savedPreEdit {
                        composerText = prev.text
                        composeNewTopic = prev.composeNewTopic
                        sideModeEnabled = prev.side == true
                        selectedWorkingCopyId = prev.workingCopyId
                        draftReferences = prev.references
                        draftAttachments = prev.attachments.map(DraftAttachmentItem.fromPersisted)
                        afterRunIds = prev.afterRunIds
                        comparisonSlots = prev.effectiveComparisonSlots
                        comparisonMode = prev.comparisonMode ?? ComparisonModePreference.saved() ?? "worktree"
                        comparisonSharedScope = prev.comparisonSharedScope ?? false
                    } else {
                        restoreDraft(forChatId: currentChatId)
                    }
                } catch {
                    Haptics.error()
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 2b. `/side` branched Topic from Main Chat
        if isSideMode, let targetChatId = currentChatId, let mainSessionId = snapshot.mainSession?.id {
            Haptics.light()
            let sourceDraftKey = activeDraftKey
            let targetIsPrivate = currentIsPrivate
            let selection = buildSelection()
            let savedAttachments = draftAttachments
            let savedReferences = draftReferences
            let savedAfterIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
            let savedSideMode = sideModeEnabled
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)

            composerText = ""
            sideModeEnabled = false
            draftAttachments = []
            draftReferences = []
            quotedMessage = nil
            afterRunIds = nil
            store.clearComposerDraft(
                forKey: sourceDraftKey,
                isChatComposer: true,
                preserveMode: true
            )
            isSending = true
            inlineError = nil

            Task {
                defer { isSending = false }
                do {
                    _ = try await store.sendMessage(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        text: text,
                        mode: .newTopic,
                        selection: selection,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                        quote: savedQuote,
                        delivery: savedAfterIds != nil ? "queue" : nil,
                        afterRunIds: savedAfterIds,
                        handoffFromSessionId: mainSessionId,
                        onAccepted: { acceptedReceipt in
                            if isVisible && currentChatId == targetChatId {
                                if let newTopicId = acceptedReceipt.sessionId, !newTopicId.isEmpty {
                                    dismissKeyboardOnNavigation()
                                    onOpenTopic(TopicRoute(
                                        deviceId: route.deviceId,
                                        agentId: route.agentId,
                                        chatId: acceptedReceipt.chatId ?? targetChatId,
                                        isPrivate: targetIsPrivate,
                                        topicId: newTopicId
                                    ))
                                } else {
                                    store.showBanner(L("已创建分支话题", "Side topic created"))
                                }
                            }
                        }
                    )
                } catch {
                    Haptics.error()
                    let restoredDraft = ComposerDraft(
                        text: rawText,
                        composeNewTopic: composeNewTopic,
                        side: savedSideMode ? true : nil,
                        workingCopyId: selectedWorkingCopyId,
                        references: savedReferences,
                        attachments: savedAttachments.compactMap(\.persisted),
                        afterRunIds: savedAfterIds,
                        updatedAt: Date().timeIntervalSince1970
                    )
                    store.saveComposerDraft(restoredDraft, forKey: sourceDraftKey, isChatComposer: true, immediate: true)
                    if activeDraftKey == sourceDraftKey {
                        composerText = rawText
                        sideModeEnabled = savedSideMode
                        draftAttachments = savedAttachments
                        draftReferences = savedReferences
                        quotedMessage = savedQuote
                        afterRunIds = savedAfterIds
                    }
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 3. Standard send / follow-up steer / follow-up queue / `/after` wait send
        Haptics.light()
        let sourceDraftKey = activeDraftKey
        let originatedInAllTopics = isAllTopicsMode
        let sendAsNewTopic = effectiveComposeNewTopic
        let canonicalForNewTopic = (sendAsNewTopic && isViewingLegacyChat) ? canonicalMainChatTarget : nil
        let targetChatId = canonicalForNewTopic?.chatId ?? effectiveSendChatId
        let targetIsPrivate = canonicalForNewTopic?.isPrivate ?? effectiveSendChatIsPrivate
        let targetWorkingCopyId = selectedWorkingCopyId
        if originatedInAllTopics && topicFilter == .cleared {
            topicFilter = .all
        }
        let selection = buildSelection()
        let savedPermission = selectedPermission
        let savedPermissionProvider = selectedProviderId ?? resolvedComposerModel.providerId
        let savedAttachments = draftAttachments
        let savedReferences = draftReferences
        let savedAfterIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
        let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)

        let effectiveDelivery: String? = {
            if let explicit = deliveryOverride { return explicit }
            if savedAfterIds != nil { return "queue" }
            if isMainFollowUp { return canSteerMain ? "steer" : "queue" }
            return nil
        }()
        let targetSteerRunId = (effectiveDelivery == "steer") ? activeMainRun?.id : nil

        let shouldShowOptimisticTimeline = !isMainFollowUp && savedAfterIds == nil && effectiveDelivery != "steer"
        var pendingId: String? = nil
        if shouldShowOptimisticTimeline {
            let existingEntryCount = allTimelineEntries.count
            if existingEntryCount >= visibleEntryLimit {
                visibleEntryLimit += 1
            }
            let pending = store.beginPendingSend(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: targetChatId,
                isPrivate: targetIsPrivate,
                text: text,
                mode: sendAsNewTopic ? .newTopic : .main,
                attachments: uploadedRefs,
                selection: selection
            )
            arrivalState.markSent(viewID: pending.stableViewID, highlight: sendAsNewTopic)
            pendingId = pending.localId
        }

        let consumedNoteDraft = sourceNoteDraft
        composerText = ""
        sourceNoteDraft = nil
        draftAttachments = []
        draftReferences = []
        quotedMessage = nil
        afterRunIds = nil
        if sendAsNewTopic {
            selectedPermission = nil
        }
        store.clearComposerDraft(
            forKey: sourceDraftKey,
            isChatComposer: true,
            preserveMode: true
        )
        if !effectiveComposeNewTopic {
            markMainSessionRead()
        }
        cancelUnreadStartForExplicitFollow()
        animatedFollowRequest &+= 1
        isSending = true
        inlineError = nil

        Task {
            defer { isSending = false }
            do {
                let receipt = try await store.sendMessage(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    text: text,
                    mode: sendAsNewTopic ? .newTopic : .main,
                    workingCopyId: targetWorkingCopyId,
                    selection: selection,
                    attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                    references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                    quote: savedQuote,
                    delivery: effectiveDelivery,
                    steerRunId: targetSteerRunId,
                    afterRunIds: savedAfterIds,
                    commandId: pendingId,
                    onAccepted: { acceptedReceipt in
                        if let consumed = consumedNoteDraft, let works {
                            Task {
                                _ = await works.removeInputDraft(route.deviceId, noteId: consumed.noteId, rawSection: consumed.rawSection)
                            }
                        }
                        if targetChatId == nil, let createdChatId = acceptedReceipt.chatId {
                            if !sendAsNewTopic || targetWorkingCopyId != nil {
                                let createdKey = store.chatDraftKey(deviceId: route.deviceId, chatId: createdChatId)
                                store.saveComposerDraft(
                                    ComposerDraft(
                                        text: "",
                                        composeNewTopic: sendAsNewTopic,
                                        workingCopyId: targetWorkingCopyId,
                                        references: [],
                                        attachments: [],
                                        updatedAt: Date().timeIntervalSince1970
                                    ),
                                    forKey: createdKey,
                                    isChatComposer: true,
                                    immediate: true
                                )
                            }
                            if originatedInAllTopics && isAllTopicsMode {
                                store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: createdChatId, isPrivate: targetIsPrivate)
                                store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: createdChatId)
                            } else if currentScope == .newChat && currentChatId == nil {
                                currentScope = .chat
                                currentChatId = createdChatId
                                currentIsPrivate = targetIsPrivate
                                initialLoadFinished = true
                                store.activeAgentTopicsKey = nil
                                store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: createdChatId, isPrivate: targetIsPrivate)
                                store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: createdChatId)
                                notifyLiveChatRoute()
                            } else if store.lastExitedChatByAgent[store.lastExitedChatKey(deviceId: route.deviceId, agentId: route.agentId)] == LeverStore.newChatDraftSentinel {
                                store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: createdChatId)
                            }
                        }
                    }
                )
                if targetChatId == nil, let createdChatId = receipt.chatId {
                    Task {
                        await store.loadComposerMeta(deviceId: route.deviceId, agentId: route.agentId, chatId: createdChatId)
                    }
                }
            } catch {
                Haptics.error()
                let restoredDraft = ComposerDraft(
                    text: rawText,
                    composeNewTopic: sendAsNewTopic,
                    workingCopyId: targetWorkingCopyId,
                    references: savedReferences,
                    attachments: savedAttachments.compactMap(\.persisted),
                    afterRunIds: savedAfterIds,
                    updatedAt: Date().timeIntervalSince1970,
                    permission: sendAsNewTopic ? savedPermission : nil,
                    permissionProvider: (sendAsNewTopic && savedPermission != nil) ? savedPermissionProvider : nil
                )
                store.saveComposerDraft(restoredDraft, forKey: sourceDraftKey, isChatComposer: true, immediate: true)
                if activeDraftKey == sourceDraftKey {
                    composerText = rawText
                    draftAttachments = savedAttachments
                    draftReferences = savedReferences
                    afterRunIds = savedAfterIds
                    if sendAsNewTopic {
                        selectedPermission = savedPermission
                    }
                }
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleQueueAction(chatId: String, run: ArchiveRecord, action: String, steerRunId: String? = nil) {
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                try await store.queueAction(
                    deviceId: route.deviceId,
                    chatId: chatId,
                    isPrivate: currentIsPrivate,
                    sessionId: run.sessionId,
                    runId: run.id,
                    action: action,
                    steerRunId: steerRunId
                )
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleTransformQueuedRun(chatId: String, run: ArchiveRecord, operation: String, referenceSource: Bool) {
        isSending = true
        inlineError = nil
        let sel: ModelSelection? = (run.provider?.isEmpty == false) ? ModelSelection(
            provider: run.provider,
            model: run.model,
            effort: run.effort,
            fast: run.fast,
            speed: run.speed,
            permission: run.permission
        ) : nil
        Task {
            defer { isSending = false }
            do {
                let receipt = try await store.sendMessage(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: chatId,
                    isPrivate: currentIsPrivate,
                    text: run.text ?? "",
                    mode: operation == "topic" ? .newTopic : .main,
                    selection: sel,
                    attachmentIds: run.attachments?.map(\.id),
                    references: run.references,
                    delivery: "queue",
                    afterRunIds: run.afterRunIds,
                    editRunId: run.id,
                    referenceSource: referenceSource
                )
                if referenceSource, let newTopicId = receipt.sessionId, !newTopicId.isEmpty {
                    onOpenTopic(TopicRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: receipt.chatId ?? chatId,
                        isPrivate: currentIsPrivate,
                        topicId: newTopicId
                    ))
                }
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleCancelTimeout(chatId: String, requestId: String) {
        inlineError = nil
        Task {
            do {
                try await store.cancelRequestTimeout(
                    deviceId: route.deviceId,
                    chatId: chatId,
                    isPrivate: currentIsPrivate,
                    requestId: requestId
                )
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleAnswer(chatId: String, request: ArchiveRecord, answer: RequestAnswer?, allowRun: Bool) {
        cancelUnreadStartForExplicitFollow()
        followRequest &+= 1
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                try await store.answerRequest(
                    deviceId: route.deviceId,
                    chatId: chatId,
                    isPrivate: currentIsPrivate,
                    request: request,
                    answer: answer,
                    allowRun: allowRun
                )
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleStop(chatId: String, runId: String) {
        handleRunAction(chatId: chatId, runId: runId, kind: "stop")
    }

    private func handleRunAction(chatId: String, runId: String, kind: String) {
        cancelUnreadStartForExplicitFollow()
        followRequest &+= 1
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                switch kind {
                case "pause":
                    try await store.pauseRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                case "resume":
                    try await store.resumeRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                case "retry":
                    try await store.retryRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                case "resolve_unknown":
                    try await store.resolveUnknownRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                case "finish_waiting":
                    try await store.finishWaitingRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                default:
                    try await store.stopRun(deviceId: route.deviceId, chatId: chatId, isPrivate: currentIsPrivate, runId: runId)
                }
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }
}

/// Isolates Master-only top-bar telemetry (`MasterPadProjector` & `MasterAttentionProjector`,
/// which observe `store.dataVersion` and `attentionStateVersion`) from `ChatDetailView.body`
/// so background delegated run churn never invalidates the scrolling timeline.
private struct ChatConversationTopBarBridge: View {
    let store: LeverStore
    let works: WorksStore?
    let deviceId: String
    let agentId: String
    let chatId: String?
    let isPrivate: Bool
    let title: String
    let isSyncing: Bool
    let device: DeviceInfo?
    let agentName: String
    let agentRoots: [WorkspaceRoot]
    let primaryRootId: String?
    let sessionId: String?
    let showDrawerUnreadDot: Bool
    let isMasterMode: Bool
    let onOpenMasterPad: (() -> Void)?
    let onOpenProfile: () -> Void
    let onOpenMasterHistory: (() -> Void)?
    let onBack: () -> Void
    let onOpenDrawer: () -> Void
    let onDesktopScreenshot: (URL) -> Void
    let onSendTerminalReference: (MessageReference) -> Void

    var body: some View {
        let padSummary: MasterPadSummary? = isMasterMode
            ? MasterPadProjector.project(
                store: store,
                deviceId: deviceId,
                agentId: agentId,
                masterChatId: chatId,
                masterIsPrivate: isPrivate
            )
            : nil
        let historyCount: Int? = isMasterMode
            ? (MasterAttentionProjector.project(
                store: store,
                works: works,
                includedDeviceIds: nil,
                dismissedIds: store.masterOptimisticDismissedIds,
                snoozedAutomationUntil: store.masterSnoozedAutomations
            ).snoozed.count + store.masterResolvedReceipts.count)
            : nil

        ConversationTopBar(
            title: title,
            isSyncing: isSyncing,
            device: device,
            agentId: agentId,
            agentName: agentName,
            agentRoots: agentRoots,
            primaryRootId: primaryRootId,
            chatId: chatId,
            sessionId: sessionId,
            showDrawerUnreadDot: showDrawerUnreadDot,
            isMasterMode: isMasterMode,
            masterPadCount: padSummary?.visibleCount ?? 0,
            masterPadHasWaiting: padSummary?.hasWaiting ?? false,
            masterPadHasUnread: padSummary?.hasUnreadDone ?? false,
            onOpenMasterPad: onOpenMasterPad,
            onOpenProfile: onOpenProfile,
            masterHistoryCount: historyCount,
            onOpenMasterHistory: onOpenMasterHistory,
            onBack: onBack,
            onOpenDrawer: onOpenDrawer,
            onDesktopScreenshot: onDesktopScreenshot,
            onSendTerminalReference: onSendTerminalReference
        )
    }
}

/// Isolates Master's bottom pending accessory bar from `ChatDetailView.body` so global
/// attention-version updates only refresh this bar instead of rebuilding the timeline.
private struct MasterPendingBottomBarBridge: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    let onOpenSheet: (MasterAttentionFilter) -> Void

    var body: some View {
        let snap = MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
        if !snap.pending.isEmpty {
            UnifiedPendingAccessoryBar(
                store: store,
                works: works,
                snapshot: snap,
                isNativeAccessory: false,
                horizontalPadding: 12,
                onOpenSheet: onOpenSheet
            )
            .padding(.bottom, 4)
            .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }
}
