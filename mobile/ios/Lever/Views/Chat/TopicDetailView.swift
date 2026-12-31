import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Scheme A Full-Screen Topic View:
/// - Pushed onto NavigationStack with native left-edge swipe-back (`InteractivePopEnabler`) & Liquid Glass tab bar auto-hide
/// - Zero-stutter isolated right-edge interactive drawer (`RightEdgeDrawerOverlay`) for switching Topics & Chats
/// - Dedicated per-topic paginated loading (`loadTopic` / `loadOlderTopicRuns`) for instant open even on 300MB+ chats
/// - Full Desktop-aligned Composer: Multi-provider Model Picker + Starred Models + Provider & Effort Icons + Photos/Files + `@` Mention + `/` Skills & Commands
struct TopicDetailView: View {
    @Bindable var store: LeverStore
    let route: TopicRoute
    var onSelectTopic: (TopicRoute) -> Void = { _ in }
    var onSelectChat: (ChatRoute) -> Void = { _ in }
    var works: WorksStore? = nil
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    var onBottomBarHeightChange: ((CGFloat) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scenePhase
    @State private var currentChatId: String
    @State private var currentIsPrivate: Bool
    @State private var currentTopicId: String
    private static let initialVisibleRunLimit = 30

    @State private var drawerController = RightEdgeDrawerController()
    @State private var pendingSwitchTask: Task<Void, Never>? = nil
    @State private var deferredMarkReadTask: Task<Void, Never>? = nil
    @State private var lastBidirectionalMainReadKey: String = ""
    @State private var isVisible = false
    @State private var isLaunchingNewTopic = false
    @State private var replyTextState = ComposerTextState()
    private var replyText: String {
        get { replyTextState.text }
        nonmutating set { replyTextState.text = newValue }
    }
    private var replyTextBinding: Binding<String> {
        Binding(
            get: { replyTextState.text },
            set: { replyTextState.text = $0 }
        )
    }
    @State private var selectedWorkingCopyId: String? = nil
    @State private var selectedProviderId: String?
    @State private var selectedModelId: String?
    @State private var selectedEffort: String?
    @State private var selectedSpeed: String?
    @State private var selectedPermission: String?
    @State private var isUpdatingPermission = false
    @State private var showModelPicker = false
    @State private var restoreFocusAfterModelPicker = false
    @State private var isModelPickerTransitioning = false
    @State private var showExpandedComposer = false
    @State private var activePeekItem: DelegationPeekItem? = nil
    @State private var activeSubagentSheet: SubagentInspectSheetItem? = nil
    @State private var inspectingAgentRef: CreatedAgentRef? = nil
    @State private var inspectingEvidence: SessionEvidence? = nil
    @State private var showPinEvidenceSheet = false
    @State private var inspectingWorkTask: BoardTask? = nil
    @State private var isStartingPlanExecution = false
    @State private var visibleRunLimit = TopicDetailView.initialVisibleRunLimit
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
    @State private var lastContiguousRunCount = 0
    @State private var lastContiguousTailID: String? = nil
    @State private var awaitingFreshUnreadFetch = true
    @State private var inheritedRunsSessionId: String? = nil
    @State private var inheritedRuns: [ArchiveRecord] = []
    @State private var inheritedTotal = 0
    @State private var inheritedTruncated = false
    @State private var isLoadingInherited = false
    @State private var inheritedLoadError: String? = nil
    @State private var inheritedReloadNonce = 0

    // Attachments, `@` Mentions, `/` Skills, `/side`, `/after` & Queue Editing
    @State private var draftAttachments: [DraftAttachmentItem] = []
    @State private var attachmentUploadTasks: [UUID: Task<Void, Never>] = [:]
    @State private var draftReferences: [MessageReference] = []
    @State private var sideModeEnabled = false
    @State private var afterRunIds: [String]? = nil
    @State private var showWaitRunPicker = false
    @State private var editingQueuedRun: ArchiveRecord? = nil
    @State private var editingSentRun: ArchiveRecord? = nil
    @State private var quotedMessage: MessageQuote? = nil
    @State private var forwardRequest: ForwardMessageRequest? = nil
    @State private var renameTarget: RenameConversationTarget? = nil
    @State private var preEditDraft: ComposerDraft? = nil
    @State private var showPhotoPicker = false
    @State private var pickedPhotos: [PhotosPickerItem] = []
    @State private var showFileImporter = false
    @State private var showMentionSheet = false
    @State private var showAddSecretSheet = false
    @State private var showDraftsSheet = false
    @State private var sourceNoteDraft: (noteId: String, rawSection: String)? = nil
    @State private var suggestionDismissed = false

    @State private var inputFocused = false
    @State private var composerController = MarkdownEditorController()

    init(
        store: LeverStore,
        route: TopicRoute,
        onSelectTopic: @escaping (TopicRoute) -> Void = { _ in },
        onSelectChat: @escaping (ChatRoute) -> Void = { _ in },
        works: WorksStore? = nil,
        onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil,
        onBottomBarHeightChange: ((CGFloat) -> Void)? = nil
    ) {
        self.store = store
        self.route = route
        self.onSelectTopic = onSelectTopic
        self.onSelectChat = onSelectChat
        self.works = works
        self.onOpenAutomationPlan = onOpenAutomationPlan
        self.onBottomBarHeightChange = onBottomBarHeightChange
        _currentChatId = State(initialValue: route.chatId)
        _currentIsPrivate = State(initialValue: route.isPrivate)
        _currentTopicId = State(initialValue: route.topicId)
        let key = store.topicDraftKey(deviceId: route.deviceId, topicId: route.topicId)
        if let draft = store.composerDraft(forKey: key) {
            _replyTextState = State(initialValue: ComposerTextState(text: draft.text))
            _draftReferences = State(initialValue: draft.references)
            _draftAttachments = State(initialValue: draft.attachments.map(DraftAttachmentItem.fromPersisted))
            _sideModeEnabled = State(initialValue: draft.side == true)
            _afterRunIds = State(initialValue: draft.afterRunIds)
        }

        let snap = store.timelineSnapshot(deviceId: route.deviceId, chatId: route.chatId, isPrivate: route.isPrivate)
        let initialTopic = snap.topics.first(where: { $0.id == route.topicId })
        let initialIndexSess = store.sessionRecord(deviceId: route.deviceId, sessionId: route.topicId)
        let serverRead = initialIndexSess?.readSequence ?? 0
        let preReadCursor = store.effectiveReadCursor(
            deviceId: route.deviceId,
            sessionId: route.topicId,
            serverReadSequence: serverRead
        )
        let unreadSeq = max(initialTopic?.unreadSequence ?? 0, initialIndexSess?.unreadSequence ?? 0)
        _openUnreadBaseline = State(initialValue: OpenUnreadBaseline(
            sessionId: route.topicId,
            readCursor: preReadCursor
        ))
        let cachedRuns = Self.resolvedContiguousRuns(
            store: store,
            deviceId: route.deviceId,
            chatId: route.chatId,
            isPrivate: route.isPrivate,
            topicId: route.topicId,
            topic: initialTopic
        )
        if unreadSeq > preReadCursor {
            var pending = PendingUnreadStart(
                sessionId: route.topicId,
                readCursor: preReadCursor,
                unreadSequence: unreadSeq
            )
            let hasFullTail = store.hasTopicTailInMemory(
                deviceId: route.deviceId,
                chatId: route.chatId,
                isPrivate: route.isPrivate,
                topicId: route.topicId
            )
            let match = pickFirstUnreadRun(runs: cachedRuns, readCursor: preReadCursor)
            let boundaryUncertain = !hasFullTail && preReadCursor > 0 && match.run?.id == cachedRuns.first?.id
            if match.matched, let target = match.run, !boundaryUncertain {
                pending.alignedRunId = target.id
                let targetViewID = store.stableViewID(for: "run:\(target.id)")
                _unreadAnchorID = State(initialValue: targetViewID)
                _unreadAnchorOffsetFromTop = State(initialValue: unreadStartAnchorOffsetFromTop)
                _unreadAnchorRequest = State(initialValue: 1)
                if let idx = cachedRuns.firstIndex(where: { $0.id == target.id }) {
                    let needed = min(cachedRuns.count, cachedRuns.count - idx + 2)
                    if needed > Self.initialVisibleRunLimit {
                        _visibleRunLimit = State(initialValue: needed)
                    }
                }
            }
            _pendingUnread = State(initialValue: pending)
            _positionedByUnreadStart = State(initialValue: true)
        } else {
            let initialScrollKey = store.topicKey(
                deviceId: route.deviceId,
                chatId: route.chatId,
                isPrivate: route.isPrivate,
                topicId: route.topicId
            )
            let initialTailID = cachedRuns.last.map { store.stableViewID(for: "run:\($0.id)") }
            if let saved = store.savedScrollState(forKey: initialScrollKey) {
                if !saved.isFresh(activitySequence: unreadSeq, tailViewID: initialTailID) {
                    store.clearSavedScrollState(forKey: initialScrollKey)
                } else if !saved.isAtBottom,
                          let savedID = saved.anchorViewID,
                          let idx = cachedRuns.firstIndex(where: { store.stableViewID(for: "run:\($0.id)") == savedID }) {
                    _unreadAnchorID = State(initialValue: savedID)
                    _unreadAnchorOffsetFromTop = State(initialValue: saved.anchorOffsetFromTop)
                    _unreadAnchorRequest = State(initialValue: 1)
                    let needed = min(cachedRuns.count, cachedRuns.count - idx + 4)
                    if needed > Self.initialVisibleRunLimit {
                        _visibleRunLimit = State(initialValue: needed)
                    }
                }
            }
        }
    }

    private var activeTopicTaskKey: String {
        store.topicKey(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var currentChatRecord: ArchiveRecord? {
        store.mergedIndex(for: route.deviceId).first { $0.kind == "chat" && $0.id == currentChatId }
    }

    private var newTopicDestination: (chatId: String?, isPrivate: Bool) {
        if let canonical = store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId) {
            return (canonical.chatId, canonical.isPrivate)
        }
        return (nil, false)
    }

    private var canLaunchNewTopic: Bool {
        editingQueuedRun == nil && editingSentRun == nil && agentRecord?.archived != true
    }

    private var replyDraftKey: String {
        store.topicDraftKey(deviceId: route.deviceId, topicId: currentTopicId)
    }

    private var newTopicDraftKey: String {
        if let cid = newTopicDestination.chatId, !cid.isEmpty {
            return store.chatDraftKey(deviceId: route.deviceId, chatId: cid)
        }
        return store.newChatDraftKey(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var activeDraftKey: String {
        isLaunchingNewTopic ? newTopicDraftKey : replyDraftKey
    }

    private var otherModeHasDraft: Bool {
        let otherKey = isLaunchingNewTopic ? replyDraftKey : newTopicDraftKey
        return store.hasComposerDraftInput(forKey: otherKey)
    }

    private var parentChatKey: String {
        store.chatKey(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate)
    }

    private var agentRecord: ArchiveRecord? {
        store.agentRecord(deviceId: route.deviceId, agentId: route.agentId)
    }

    private var agentName: String {
        if let title = agentRecord?.title, !title.isEmpty { return title }
        return "Agent"
    }

    private var agentSeed: String {
        "\(route.deviceId):\(route.agentId)"
    }

    private var topicSnapshot: TimelineSnapshot {
        store.topicTimelineSnapshot(
            deviceId: route.deviceId,
            chatId: currentChatId,
            isPrivate: currentIsPrivate,
            topicId: currentTopicId
        )
    }

    private var topic: TopicSummary? {
        topicSnapshot.topics.first(where: { $0.id == currentTopicId })
            ?? (topicSnapshot.mainSessionSummary?.id == currentTopicId
                ? topicSnapshot.mainSessionSummary
                : nil)
    }

    private var isMainSession: Bool {
        topic?.isMainSession == true || topicSnapshot.mainSession?.id == currentTopicId
    }

    private var replySendMode: SendTargetMode {
        isMainSession ? .main : .topicReply(currentTopicId)
    }

    private var chatDelegations: ChatDelegationsSpec? {
        topicSnapshot.delegations
    }

    private var localChildRequestsByRun: [String: [ArchiveRecord]] {
        topicSnapshot.allRequestsByRun
    }

    private var topicSessionDelegations: [DelegatedRunSpec] {
        guard let outgoing = chatDelegations?.outgoing, !outgoing.isEmpty else { return [] }
        var visitedParentIds = Set<String>()
        var out: [DelegatedRunSpec] = []
        for run in contiguousRuns {
            guard visitedParentIds.insert(run.id).inserted,
                  let list = outgoing[run.id], !list.isEmpty else { continue }
            out.append(contentsOf: list)
        }
        for parentRunId in outgoing.keys.sorted() where !visitedParentIds.contains(parentRunId) {
            if let list = outgoing[parentRunId] {
                out.append(contentsOf: list.filter { $0.parentSessionId == currentTopicId })
            }
        }
        return out
    }

    private func relevantTopicChildRequests(for delegations: [DelegatedRunSpec]) -> [String: [ArchiveRecord]] {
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

    private var topicTitle: String {
        if let title = topic?.title.trimmingCharacters(in: .whitespacesAndNewlines),
           !title.isEmpty,
           title != L("独立话题", "Topic") {
            return title
        }
        if let idxTitle = store.mergedIndex(for: route.deviceId)
            .first(where: { $0.kind == "session" && $0.id == currentTopicId })?
            .title?.trimmingCharacters(in: .whitespacesAndNewlines),
           !idxTitle.isEmpty {
            return idxTitle
        }
        if isMainSession,
           let chatTitle = topicSnapshot.chatTitleFromDetail?.trimmingCharacters(in: .whitespacesAndNewlines),
           !chatTitle.isEmpty {
            return chatTitle
        }
        return L("会话", "Session")
    }

    private var isLoadingTopic: Bool {
        store.isLoadingTopic(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var isSyncingTopic: Bool {
        store.isSyncingTopic(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var hasFullTopicTail: Bool {
        store.hasTopicTailInMemory(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var shouldShowPartialSkeleton: Bool {
        guard !hasFullTopicTail && !initialLoadFinished else { return false }
        guard let topic else { return false }
        let count = contiguousRuns.count
        let hasOpening = topic.opening?.trimmedBrief.isEmpty == false || topic.handoffFrom != nil
        return (count == 0 && !hasOpening) || (count <= 3 && count < topic.replyCount)
    }

    private var topicLoadError: String? {
        store.topicLoadError(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var hasMoreRemote: Bool {
        store.hasMoreTopicRuns(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private var isLoadingOlder: Bool {
        store.isLoadingOlderTopic(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate, topicId: currentTopicId)
    }

    private static func resolvedContiguousRuns(
        store: LeverStore,
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String,
        topic: TopicSummary?
    ) -> [ArchiveRecord] {
        guard let runs = topic?.runs else { return [] }
        if let floor = store.topicContiguousMinSequence(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            topicId: topicId
        ) {
            guard runs.contains(where: { ($0.sequence ?? Int64.max) < floor }) else { return runs }
            let filtered = runs.filter { ($0.sequence ?? Int64.max) >= floor }
            if !filtered.isEmpty { return filtered }
        }
        return runs
    }

    private var contiguousRuns: [ArchiveRecord] {
        Self.resolvedContiguousRuns(
            store: store,
            deviceId: route.deviceId,
            chatId: currentChatId,
            isPrivate: currentIsPrivate,
            topicId: currentTopicId,
            topic: topic
        )
    }

    private var unreadEvalToken: String {
        guard pendingUnread != nil else { return "" }
        let runs = contiguousRuns
        let maxUnread = runs.compactMap(\.unreadSequence).max() ?? 0
        return "\(currentChatId)|\(currentTopicId)|\(runs.count)|\(runs.first?.id ?? "")|\(runs.last?.id ?? "")|\(maxUnread)|\(hasFullTopicTail)|\(awaitingFreshUnreadFetch)|\(hasMoreRemote)|\(isLoadingOlder)|\(topicLoadError ?? "")"
    }

    private enum TopicTimelineItem: Identifiable, Equatable {
        case inheritedTruncated(shown: Int, total: Int, handoff: SessionHandoff)
        case inheritedRun(DisplayRun)
        case forkBoundary(handoff: SessionHandoff, shownCount: Int?, loading: Bool, error: String?)
        case opening(TopicOpening)
        case run(DisplayRun)

        var id: String {
            switch self {
            case .inheritedTruncated:
                return "topic-inherited-truncated"
            case .inheritedRun(let item):
                return "inherited:\(item.id)"
            case .forkBoundary:
                return "topic-fork-boundary"
            case .opening:
                return "topic-opening"
            case .run(let item):
                return item.id
            }
        }
    }

    private struct DisplayRun: Identifiable, Equatable {
        let id: String
        let run: ArchiveRecord
        let requests: [ArchiveRecord]
        let agentName: String
        let agentAvatar: String?
        let agentAvatarSpec: AvatarSpec?
        let agentRoots: [WorkspaceRoot]
        let primaryRootId: String?
        let isBusy: Bool
        let isSessionCleared: Bool
        let canRetry: Bool
        let syncTransition: RunSyncTransition?
        let lazySteps: [RunItem]?
        let isLoadingSteps: Bool
        let delegatedRuns: [DelegatedRunSpec]
        let localChildRequests: [String: [ArchiveRecord]]
        let shouldAnimate: Bool
    }

    private func displayRuns(for runs: ArraySlice<ArchiveRecord>) -> [DisplayRun] {
        guard let topic, !shouldShowPartialSkeleton, !runs.isEmpty else { return [] }
        let viewIDs = runs.map { store.stableViewID(for: "run:\($0.id)") }
        let lastRunId = runs.last?.id
        let childRequestsByRun = localChildRequestsByRun
        let outgoingDelegations = chatDelegations?.outgoing
        let curAgentName = agentName
        let curAvatar = agentRecord?.avatar
        let curAvatarSpec = agentRecord?.avatarSpec
        let curRoots = agentRecord?.workspaceRoots ?? []
        let curPrimaryRootId = agentRecord?.primaryRootId

        return runs.enumerated().map { idx, run in
            let viewID = viewIDs[idx]
            let shouldAnimate = arrivalState.shouldAnimateEntrance(
                for: viewID,
                at: idx,
                in: viewIDs,
                isVisible: isVisible,
                isLoadingOlder: isLoadingOlder
            )
            let delegations = outgoingDelegations?[run.id] ?? []
            var relevantChildReqs: [String: [ArchiveRecord]] = [:]
            for d in delegations {
                if !d.runId.isEmpty, let reqs = childRequestsByRun[d.runId], !reqs.isEmpty {
                    relevantChildReqs[d.runId] = reqs
                }
            }
            let syncTransition = store.runSyncTransition(
                deviceId: route.deviceId,
                chatId: currentChatId,
                isPrivate: currentIsPrivate,
                topicId: currentTopicId,
                run: run
            )
            let runRequests = topic.requestsByRun[run.id] ?? []
            let isTerminalRun = run.status == "completed"
                || run.status == "failed"
                || run.status == "interrupted"
                || run.status == "cancelled"
            let needsBusyState = (run.id == lastRunId)
                || !isTerminalRun
                || !runRequests.isEmpty
                || !delegations.isEmpty
            return DisplayRun(
                id: viewID,
                run: run,
                requests: runRequests,
                agentName: curAgentName,
                agentAvatar: curAvatar,
                agentAvatarSpec: curAvatarSpec,
                agentRoots: curRoots,
                primaryRootId: curPrimaryRootId,
                isBusy: isSending && needsBusyState,
                isSessionCleared: topic.isCleared,
                canRetry: run.id == lastRunId,
                syncTransition: syncTransition,
                lazySteps: store.runSteps(deviceId: route.deviceId, runId: run.id),
                isLoadingSteps: store.isLoadingRunSteps(deviceId: route.deviceId, runId: run.id),
                delegatedRuns: delegations,
                localChildRequests: relevantChildReqs,
                shouldAnimate: shouldAnimate
            )
        }
    }

    private var inheritedLoadKey: String {
        guard let handoff = topic?.handoffFrom, !handoff.sessionId.isEmpty else { return "" }
        let canLoadOlder = remainingOlderCount > 0 || hasMoreRemote
        guard !canLoadOlder else { return "" }
        return "\(route.deviceId):\(currentTopicId):\(handoff.sessionId):\(handoff.upToRunId ?? ""):\(inheritedReloadNonce)"
    }

    private func inheritedDisplayRuns() -> [DisplayRun] {
        guard inheritedRunsSessionId == currentTopicId, !inheritedRuns.isEmpty else { return [] }
        let outgoingDelegations = chatDelegations?.outgoing
        let curAgentName = agentName
        let curAvatar = agentRecord?.avatar
        let curAvatarSpec = agentRecord?.avatarSpec
        let curRoots = agentRecord?.workspaceRoots ?? []
        let curPrimaryRootId = agentRecord?.primaryRootId
        let cleared = topic?.isCleared == true

        return inheritedRuns.map { run in
            DisplayRun(
                id: store.stableViewID(for: "run:\(run.id)"),
                run: run,
                requests: [],
                agentName: curAgentName,
                agentAvatar: curAvatar,
                agentAvatarSpec: curAvatarSpec,
                agentRoots: curRoots,
                primaryRootId: curPrimaryRootId,
                isBusy: false,
                isSessionCleared: cleared,
                canRetry: false,
                syncTransition: nil,
                lazySteps: store.runSteps(deviceId: route.deviceId, runId: run.id),
                isLoadingSteps: store.isLoadingRunSteps(deviceId: route.deviceId, runId: run.id),
                delegatedRuns: outgoingDelegations?[run.id] ?? [],
                localChildRequests: [:],
                shouldAnimate: false
            )
        }
    }

    private var displayedRunViewIDs: [String] {
        if topic == nil || shouldShowPartialSkeleton { return [] }
        return contiguousRuns.suffix(visibleRunLimit).map { store.stableViewID(for: "run:\($0.id)") }
    }

    private var remainingOlderCount: Int {
        max(0, contiguousRuns.count - visibleRunLimit)
    }

    private var topicReadToken: String? {
        guard let topic, topic.isUnread else { return nil }
        let manualSeq = store.sessionRecord(deviceId: route.deviceId, sessionId: currentTopicId)?.manualUnreadSequence ?? 0
        return "\(currentTopicId):\(topic.unreadSequence):\(manualSeq)"
    }

    private func latestRunToken(for last: ArchiveRecord?) -> String? {
        guard let last else { return nil }
        let itemsLen = (last.items ?? []).reduce(0) { acc, item in
            acc + (item.text?.utf8.count ?? item.message?.input.utf8.count ?? 0)
        }
        return "\(last.id)|\(last.status ?? "")|\(itemsLen)|\(last.stepCount ?? 0)|\(last.error?.utf8.count ?? 0)"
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

    private var latestTopicRunSequence: Int64 {
        topic?.runs.compactMap(\.sequence).max() ?? 0
    }

    private var composerDefaults: ComposerDefaults {
        if isLaunchingNewTopic {
            if let remAgent = store.rememberedAgentSelection(
                deviceId: route.deviceId,
                agentId: route.agentId,
                agentRecord: agentRecord
            ) {
                return ComposerDefaults(
                    providerId: remAgent.provider.isEmpty ? nil : remAgent.provider,
                    modelId: remAgent.model.isEmpty ? nil : remAgent.model,
                    effort: remAgent.effort,
                    speed: remAgent.speed,
                    badgeText: L("上次选择", "Last used"),
                    isRemembered: true
                )
            }
            return ComposerDefaults(
                providerId: agentRecord?.provider,
                modelId: agentRecord?.model,
                effort: agentRecord?.effort,
                speed: agentRecord?.resolvedSpeed ?? "",
                badgeText: L("Agent 默认模型", "Agent default"),
                isRemembered: false
            )
        }
        if let remSess = store.rememberedSessionSelection(
            deviceId: route.deviceId,
            sessionId: currentTopicId,
            latestRunSequence: latestTopicRunSequence
        ) {
            return ComposerDefaults(
                providerId: remSess.provider.isEmpty ? nil : remSess.provider,
                modelId: remSess.model.isEmpty ? nil : remSess.model,
                effort: remSess.effort,
                speed: remSess.speed,
                permission: remSess.resolvedPermission(sessionProvider: topic?.provider, sessionPermission: topic?.permission),
                badgeText: L("上次选择", "Last used"),
                isRemembered: true
            )
        }
        if topic?.model?.isEmpty == false {
            return ComposerDefaults(
                providerId: topic?.provider ?? agentRecord?.provider,
                modelId: topic?.model,
                effort: topic?.effort,
                speed: topic?.speed ?? "",
                permission: topic?.permission,
                badgeText: L("当前话题模型", "Current Topic"),
                isRemembered: false
            )
        }
        if let remAgent = store.rememberedAgentSelection(
            deviceId: route.deviceId,
            agentId: route.agentId,
            agentRecord: agentRecord
        ) {
            return ComposerDefaults(
                providerId: remAgent.provider.isEmpty ? nil : remAgent.provider,
                modelId: remAgent.model.isEmpty ? nil : remAgent.model,
                effort: remAgent.effort,
                speed: remAgent.speed,
                badgeText: L("上次选择", "Last used"),
                isRemembered: true
            )
        }
        return ComposerDefaults(
            providerId: agentRecord?.provider,
            modelId: agentRecord?.model,
            effort: agentRecord?.effort,
            speed: agentRecord?.resolvedSpeed ?? "",
            badgeText: L("Agent 默认模型", "Agent default"),
            isRemembered: false
        )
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
        return ComposerTrigger.detect(in: replyText)
    }

    private var canStartSide: Bool {
        guard !isLaunchingNewTopic,
              editingQueuedRun == nil,
              editingSentRun == nil,
              agentRecord?.archived != true,
              !currentChatId.isEmpty,
              !currentTopicId.isEmpty else {
            return false
        }
        let sessionRec = store.sessionRecord(deviceId: route.deviceId, sessionId: currentTopicId)
        let hasOpening = topic?.opening?.trimmedBrief.isEmpty == false
            || sessionRec?.opening?.trimmedBrief.isEmpty == false
        let hasHandoff = topic?.handoffFrom != nil || sessionRec?.handoffFrom != nil
        let hasSource = sessionRec?.sourceRunId?.isEmpty == false
        let hasSettled = contiguousRuns.contains { SideCommandParser.isSettledHistoryStatus($0.status) }
        return hasOpening || hasHandoff || hasSource || hasSettled || hasMoreRemote
    }

    private var sidePrefix: SideCommandParser.Match {
        SideCommandParser.extract(from: replyText)
    }

    private var isSideMode: Bool {
        if sideModeEnabled { return canStartSide }
        let prefix = sidePrefix
        return prefix.matched
            && (prefix.hasDelimiter || !draftAttachments.isEmpty || quotedMessage != nil)
            && canStartSide
    }

    private var effectiveReplyText: String {
        (isSideMode && sidePrefix.matched) ? sidePrefix.text : replyText
    }

    private var bareSideCommand: Bool {
        sidePrefix.matched
            && canStartSide
            && !effectiveReplyText.hasNonWhitespace
            && draftAttachments.isEmpty
            && quotedMessage == nil
    }

    private var isWaitingAfter: Bool {
        afterRunIds != nil
    }

    private var waitableRunCandidates: [WaitableRunCandidate] {
        store.listWaitableRuns(
            deviceId: route.deviceId,
            currentRoots: agentRecord?.workspaceRoots ?? [],
            excludeSessionId: (isLaunchingNewTopic || isSideMode) ? nil : currentTopicId,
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

    private var activeTopicRun: ArchiveRecord? {
        topic?.activeRun
    }

    private var resumableTopicRun: ArchiveRecord? {
        topic?.resumableRun
    }

    private var canSendWithPausedQueue: Bool {
        resumableTopicRun?.status == "paused" && topic?.queuePaused == true
    }

    private var isTopicFollowUp: Bool {
        editingQueuedRun == nil && (activeTopicRun != nil || (!(topic?.queuedRuns ?? []).isEmpty && !canSendWithPausedQueue))
    }

    private var canSteerTopic: Bool {
        guard isTopicFollowUp,
              !isWaitingAfter,
              !draftReferences.contains(where: isLeverMCPReference),
              let active = activeTopicRun,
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

    @ViewBuilder
    private var topicEmptyContent: some View {
        if let topic {
            emptyTimeline(for: topic)
        } else {
            ConversationLoadingSkeleton(message: L("正在从电脑同步话题消息…", "Syncing Topic messages from Desktop…"))
        }
    }

    private func earlierHistoryIdleLabel(remaining: Int) -> String {
        if isLoadingOlder { return L("正在加载更早的消息…", "Loading earlier messages…") }
        if remaining > 0 {
            return L("加载更早的 \(remaining) 轮消息", remaining == 1 ? "Load 1 earlier turn" : "Load \(remaining) earlier turns")
        }
        return L("加载更早的云端历史消息", "Load earlier messages from cloud")
    }

    @ViewBuilder
    private func emptyTimeline(for topic: TopicSummary) -> some View {
        let openingBrief = topic.opening?.trimmedBrief ?? ""
        let previewFallback = topic.latestReplyText.trimmingCharacters(in: .whitespacesAndNewlines)
        if topic.handoffFrom != nil && inheritedRunsSessionId != currentTopicId && inheritedLoadError == nil {
            ConversationLoadingSkeleton(message: L("正在加载继承的上下文…", "Loading inherited context…"))
        } else if topic.opening != nil && !openingBrief.isEmpty {
            VStack(alignment: .leading, spacing: 14) {
                if let loadErr = topicLoadError {
                    topicSyncRetryBanner(loadErr)
                }
                if let opening = topic.opening, !openingBrief.isEmpty {
                    topicOpeningRow(opening: opening)
                }
                if topic.queuedRuns.isEmpty {
                    Text(L("在下方输入内容即可继续讨论此话题", "Type below to continue this Topic"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(maxWidth: .infinity, alignment: .center)
                        .padding(.top, 2)
                }
            }
            .padding(.top, 12)
            .padding(.bottom, 28)
        } else if isLoadingTopic || !initialLoadFinished {
            ConversationLoadingSkeleton(message: L("正在从电脑同步话题消息…", "Syncing Topic messages from Desktop…"))
        } else if let loadErr = topicLoadError {
            VStack(spacing: 14) {
                if !previewFallback.isEmpty {
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(spacing: 6) {
                            ConversationIconView(kind: .topic, size: 13.5)
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text(L("摘要预览", "Summary Preview"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            Text(L("电脑在线后查看完整内容", "Full content available when Desktop is online"))
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        Text(previewFallback)
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
                    .background(LeverTheme.surfaceElevated)
                    .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
                }
                VStack(spacing: 10) {
                    Text(previewFallback.isEmpty ? L("加载话题失败", "Failed to Load Topic") : L("未能同步完整话题内容", "Couldn't Sync Full Topic"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text(loadErr)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .multilineTextAlignment(.center)
                    Button(action: retryTopicLoad) {
                        Text(L("重试", "Retry"))
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.surface)
                            .padding(.horizontal, 18)
                            .frame(height: 34)
                            .background(LeverTheme.inkPrimary)
                            .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
                .padding(.top, previewFallback.isEmpty ? 42 : 4)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, previewFallback.isEmpty ? 14 : 12)
            .padding(.bottom, 40)
        } else if !(topic.queuedRuns.isEmpty) {
            VStack(spacing: 8) {
                Image(systemName: "clock")
                    .font(.system(size: 26, weight: .light))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("话题消息排队等待中", "Topic message queued"))
                    .font(.system(size: 14.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(L("可在下方队列卡片中查看前置任务、编辑或立即运行", "View upstream runs, edit, or run now in the queue card below"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 56)
        } else {
            VStack(spacing: 8) {
                ConversationIconView(kind: .topic, size: 28)
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("暂无话题消息", "No messages in this Topic"))
                    .font(.system(size: 14.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(L("在下方输入内容即可继续此话题", "Type below to continue this Topic"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 64)
        }
    }

    private func topicBottomBar(visibleRuns: ArraySlice<ArchiveRecord>) -> some View {
        VStack(spacing: 6) {
            if !visibleRuns.isEmpty,
               let unseenHint = store.unseenPushCompletionHint(
                   deviceId: route.deviceId,
                   chatId: currentChatId,
                   isPrivate: currentIsPrivate,
                   topicId: currentTopicId,
                   visibleRunIds: Set(visibleRuns.map(\.id))
               ) {
                UnseenPushSyncPillView(isFailure: unseenHint.isFailure)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
            }

            if let loadErr = topicLoadError, !visibleRuns.isEmpty {
                topicSyncRetryBanner(loadErr)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
            }

            if let err = inlineError, !err.isEmpty {
                HStack(spacing: 8) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12))
                    Text(err)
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
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }

            IsolatedComposerRegion {
                if !isLaunchingNewTopic,
                   !isSideMode,
                   let active = activeTopicRun,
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
                            handleRunAction(runId: active.id, kind: "finish_waiting")
                        }
                    )
                    .equatable()
                    .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }

            let sessionDelegations = topicSessionDelegations
            if !sessionDelegations.isEmpty {
                ActiveDelegationsBarView(
                    store: store,
                    parentDeviceId: route.deviceId,
                    sessionDelegations: sessionDelegations,
                    localChildRequestsByRun: relevantTopicChildRequests(for: sessionDelegations),
                    parentRunActive: topic?.activeRun != nil,
                    onPeek: { dRun in
                        activePeekItem = .fromRun(dRun)
                    },
                    onStopOne: { dRun in
                        let targetChatId = currentChatId
                        let targetIsPrivate = currentIsPrivate
                        Task {
                            await store.stopDelegationRun(
                                deviceId: route.deviceId,
                                chatId: targetChatId,
                                isPrivate: targetIsPrivate,
                                run: dRun
                            )
                        }
                    },
                    onStopAll: {
                        let targetChatId = currentChatId
                        let targetIsPrivate = currentIsPrivate
                        let targetTopicId = currentTopicId
                        Task {
                            await store.stopAllSessionDelegations(
                                deviceId: route.deviceId,
                                chatId: targetChatId,
                                isPrivate: targetIsPrivate,
                                sessionId: targetTopicId
                            )
                        }
                    }
                )
                .equatable()
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }

            if !isLaunchingNewTopic {
                topicQueuedBar
            }

            IsolatedComposerRegion {
                topicComposer
                    .onChange(of: replyTextState.text) { _, _ in
                        suggestionDismissed = false
                        persistCurrentDraft(immediate: false)
                    }
            }
        }
        .animation(.easeOut(duration: 0.2), value: inlineError != nil)
        .animation(.easeInOut(duration: 0.16), value: isLaunchingNewTopic)
    }

    private func topicScrollView(visibleRuns: ArraySlice<ArchiveRecord>, runs: [DisplayRun], remaining: Int) -> some View {
        let canLoadOlder = remaining > 0 || hasMoreRemote
        let items: [TopicTimelineItem] = {
            let handoff = !canLoadOlder ? topic?.handoffFrom : nil
            let inheritedLoaded = inheritedRunsSessionId == currentTopicId
            let showInheritedTimeline = handoff != nil && (!runs.isEmpty || inheritedLoaded || inheritedLoadError != nil)
            guard !runs.isEmpty || showInheritedTimeline else { return [] }
            var out: [TopicTimelineItem] = []
            if let handoff {
                let inheritedDisplay = inheritedLoaded ? inheritedDisplayRuns() : []
                if inheritedLoaded && inheritedTruncated {
                    out.append(.inheritedTruncated(shown: inheritedDisplay.count, total: inheritedTotal, handoff: handoff))
                }
                out.append(contentsOf: inheritedDisplay.map(TopicTimelineItem.inheritedRun))
                out.append(.forkBoundary(
                    handoff: handoff,
                    shownCount: inheritedLoaded ? inheritedDisplay.count : nil,
                    loading: isLoadingInherited && !inheritedLoaded,
                    error: inheritedLoaded ? inheritedLoadError : nil
                ))
            }
            if !canLoadOlder, let opening = topic?.opening, !opening.trimmedBrief.isEmpty {
                out.append(.opening(opening))
            }
            out.append(contentsOf: runs.map(TopicTimelineItem.run))
            return out
        }()
        return TimelineScaffold(
            conversationKey: activeTopicTaskKey,
            items: items,
            latestToken: latestRunToken(for: visibleRuns.last),
            followRequest: followRequest,
            animatedFollowRequest: animatedFollowRequest,
            animateNewArrivals: arrivalState.baselineEstablished,
            isInitialLoadComplete: initialLoadFinished,
            hasMoreOlder: canLoadOlder,
            isLoadingOlder: isLoadingOlder,
            olderLoadError: canLoadOlder ? topicLoadError : nil,
            olderIdleLabel: earlierHistoryIdleLabel(remaining: remaining),
            onLoadOlder: {
                loadEarlierTopicHistory()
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
                let indexUnread = store.sessionRecord(deviceId: route.deviceId, sessionId: currentTopicId)?.unreadSequence ?? 0
                stamped.activitySequence = max(topic?.unreadSequence ?? 0, indexUnread)
                stamped.tailViewID = items.last?.id
                store.saveScrollState(stamped, forKey: key)
            }
        ) { _, item in
            switch item {
            case .inheritedTruncated(let shown, let total, let handoff):
                InheritedTruncatedBannerView(
                    shown: shown,
                    total: total,
                    onOpenOrigin: handoff.sessionId.isEmpty ? nil : {
                        openTopicHandoffOrigin(handoff)
                    }
                )
            case .inheritedRun(let displayRun):
                topicInheritedRunRow(item: displayRun)
            case .forkBoundary(let handoff, let shownCount, let loading, let error):
                ForkBoundaryDividerView(
                    handoff: handoff,
                    shownCount: shownCount,
                    isLoading: loading,
                    errorMessage: error,
                    onRetry: {
                        inheritedReloadNonce &+= 1
                    },
                    onOpenOrigin: handoff.sessionId.isEmpty ? nil : {
                        openTopicHandoffOrigin(handoff)
                    }
                )
            case .opening(let opening):
                topicOpeningRow(opening: opening)
            case .run(let displayRun):
                topicRunRow(item: displayRun)
            }
        } emptyContent: {
            topicEmptyContent
        } topBar: {
            topicHeader
        } bottomBar: {
            topicBottomBar(visibleRuns: visibleRuns)
                .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                    onBottomBarHeightChange?(height)
                }
        }
    }

    var body: some View {
        let all = contiguousRuns
        let visible = all.suffix(visibleRunLimit)
        let runs = displayRuns(for: visible)
        let layout = ZStack(alignment: .trailing) {
            topicScrollView(visibleRuns: visible, runs: runs, remaining: all.count - visible.count)

            RightEdgeDrawerOverlay(
                controller: drawerController,
                store: store,
                works: works,
                deviceId: route.deviceId,
                agentId: route.agentId,
                agentName: agentName,
                agentAvatar: agentRecord?.avatar,
                agentAvatarSpec: agentRecord?.avatarSpec,
                currentChatId: nil,
                currentTopicId: currentTopicId,
                isCurrentTopicPinned: isCurrentTopicPinned,
                currentTopicEvidenceCount: topic?.evidences.count ?? 0,
                onDismissKeyboard: {
                    dismissKeyboardOnNavigation()
                },
                onToggleCurrentTopicPin: {
                    store.toggleTopicPin(
                        deviceId: route.deviceId,
                        topicId: currentTopicId,
                        title: topicTitle
                    )
                },
                onPinCurrentTopicEvidence: agentRecord?.archived != true ? {
                    drawerController.close(fast: true)
                    DispatchQueue.main.async {
                        showPinEvidenceSheet = true
                    }
                } : nil,
                onOpenAutomationPlan: onOpenAutomationPlan,
                onSelectMainChat: {
                    persistCurrentDraft(immediate: false)
                    let canonical = store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId)
                    let targetChatId = canonical?.chatId ?? currentChatId
                    let targetIsPrivate = canonical?.isPrivate ?? currentIsPrivate
                    if !targetChatId.isEmpty {
                        store.prepareChatForOpen(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate
                        )
                    }
                    let targetRoute = ChatRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId.isEmpty ? nil : targetChatId,
                        isPrivate: targetIsPrivate,
                        initialTopicId: nil
                    )
                    pendingSwitchTask?.cancel()
                    drawerController.close(fast: true)
                    DispatchQueue.main.async {
                        onSelectChat(targetRoute)
                    }
                },
                onSelectTopic: { item in
                    guard item.id != currentTopicId || item.chatId != currentChatId || item.isPrivate != currentIsPrivate else {
                        drawerController.close(fast: true)
                        return
                    }
                    persistCurrentDraft(immediate: false)
                    store.prepareTopicForOpen(
                        deviceId: route.deviceId,
                        chatId: item.chatId,
                        isPrivate: item.isPrivate,
                        topicId: item.id
                    )
                    let targetChatId = item.chatId
                    let targetIsPrivate = item.isPrivate
                    let targetTopicId = item.id
                    pendingSwitchTask?.cancel()
                    drawerController.close(fast: true) {
                        guard currentTopicId == targetTopicId && currentChatId == targetChatId && currentIsPrivate == targetIsPrivate else { return }
                        markTopicRead()
                    }
                    pendingSwitchTask = Task { @MainActor in
                        // Yield one runloop turn so the GPU drawer-close spring commits immediately on Frame 0.
                        await Task.yield()
                        await store.awaitTopicReadyForSwitch(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: targetTopicId,
                            timeout: .milliseconds(55)
                        )
                        guard !Task.isCancelled else { return }
                        applyInPlaceTopicSwitch(
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: targetTopicId
                        )
                    }
                },
                onSelectLegacyChat: { item in
                    persistCurrentDraft(immediate: false)
                    store.prepareChatForOpen(
                        deviceId: route.deviceId,
                        chatId: item.id,
                        isPrivate: item.isPrivate
                    )
                    let targetRoute = ChatRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: item.id,
                        isPrivate: item.isPrivate,
                        initialTopicId: nil
                    )
                    pendingSwitchTask?.cancel()
                    drawerController.close(fast: true)
                    DispatchQueue.main.async {
                        onSelectChat(targetRoute)
                    }
                },
                onStartNewTopic: {
                    persistCurrentDraft(immediate: false)
                    let canonical = store.defaultSendChat(deviceId: route.deviceId, agentId: route.agentId)
                    let targetChatId = canonical?.chatId ?? currentChatId
                    let targetIsPrivate = canonical?.isPrivate ?? currentIsPrivate
                    if !targetChatId.isEmpty {
                        store.prepareChatForOpen(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate
                        )
                    }
                    let targetRoute = ChatRoute(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        chatId: targetChatId.isEmpty ? nil : targetChatId,
                        isPrivate: targetIsPrivate,
                        initialTopicId: nil,
                        startWithNewTopic: true
                    )
                    pendingSwitchTask?.cancel()
                    drawerController.close(fast: true)
                    DispatchQueue.main.async {
                        onSelectChat(targetRoute)
                    }
                }
            )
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

        let loading = layout
        .onAppear {
            isVisible = true
            reconcileArrivalState()
            store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: currentChatId, isPrivate: currentIsPrivate)
            store.activeTopicId = currentTopicId
            store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: currentChatId)
            scheduleDeferredMarkTopicRead()
        }
        .task(id: activeTopicTaskKey) {
            let targetChatId = currentChatId
            let targetIsPrivate = currentIsPrivate
            let targetTopicId = currentTopicId
            await store.loadTopic(
                deviceId: route.deviceId,
                chatId: targetChatId,
                isPrivate: targetIsPrivate,
                topicId: targetTopicId
            )
            guard !Task.isCancelled,
                  currentChatId == targetChatId,
                  currentIsPrivate == targetIsPrivate,
                  currentTopicId == targetTopicId else { return }
            initialLoadFinished = true
            finishFreshUnreadFetch()
            if !drawerController.isPresented && deferredMarkReadTask == nil {
                markTopicRead()
            }
            await store.loadComposerMeta(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: targetChatId,
                sessionId: targetTopicId,
                providerId: effectiveProviderId
            )
        }
        .task(id: inheritedLoadKey) {
            guard !inheritedLoadKey.isEmpty else { return }
            let targetTopicId = currentTopicId
            let targetDeviceId = route.deviceId
            isLoadingInherited = true
            inheritedLoadError = nil
            do {
                let resp = try await store.fetchInheritedRuns(
                    deviceId: targetDeviceId,
                    sessionId: targetTopicId
                )
                guard !Task.isCancelled, currentTopicId == targetTopicId else { return }
                inheritedRunsSessionId = targetTopicId
                inheritedRuns = resp.runs.map(\.record)
                inheritedTotal = resp.total
                inheritedTruncated = resp.truncated == true
                inheritedLoadError = nil
                if contiguousRuns.isEmpty {
                    followRequest &+= 1
                }
            } catch {
                guard !Task.isCancelled, currentTopicId == targetTopicId else { return }
                inheritedRunsSessionId = targetTopicId
                inheritedRuns = []
                inheritedTotal = 0
                inheritedTruncated = false
                inheritedLoadError = error.localizedDescription
            }
            isLoadingInherited = false
        }
        .onChange(of: runs.map(\.id)) { _, _ in
            reconcileArrivalState()
            preserveVisibleRunWindowOnTailAppend()
        }
        .onChange(of: initialLoadFinished) { _, _ in
            reconcileArrivalState()
        }
        .onChange(of: unreadEvalToken) { _, _ in
            advanceUnreadStart()
        }
        .onChange(of: selectedProviderId) { _, newProvider in
            let targetChatId = isLaunchingNewTopic ? newTopicDestination.chatId : currentChatId
            let targetSessionId = isLaunchingNewTopic ? nil : currentTopicId
            Task {
                await store.loadComposerMeta(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: targetChatId,
                    sessionId: targetSessionId,
                    providerId: newProvider
                )
            }
        }

        let trackingDraft = loading
        .onChange(of: draftReferences) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: afterRunIds) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: sideModeEnabled) { _, _ in
            persistCurrentDraft(immediate: false)
        }
        .onChange(of: selectedWorkingCopyId) { _, _ in
            if isLaunchingNewTopic {
                persistCurrentDraft(immediate: false)
            }
        }
        .onChange(of: store.draftDiscardToken) { _, _ in
            if store.composerDraft(forKey: activeDraftKey) == nil,
               currentDraftPayload().shouldPersist(isChatComposer: isLaunchingNewTopic) {
                editingQueuedRun = nil
                preEditDraft = nil
                replyText = ""
                sideModeEnabled = false
                selectedWorkingCopyId = nil
                draftReferences = []
                draftAttachments = []
                afterRunIds = nil
                suggestionDismissed = false
            }
        }
        .onDisappear {
            if let pendingRead = deferredMarkReadTask {
                pendingRead.cancel()
                deferredMarkReadTask = nil
                markTopicRead()
            }
            isVisible = false
            pendingSwitchTask?.cancel()
            pendingSwitchTask = nil
            restoreFocusAfterModelPicker = false
            isModelPickerTransitioning = false
            dismissKeyboardOnNavigation()
            persistCurrentDraft(immediate: true)
            if store.activeTopicId == currentTopicId {
                store.activeTopicId = nil
            }
        }
        .onChange(of: topicReadToken) { _, _ in
            markTopicRead()
        }
        .onChange(of: scenePhase) { _, newPhase in
            if newPhase != .active {
                persistCurrentDraft(immediate: true)
                store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: currentChatId)
            }
            markTopicRead()
        }

        let pickingAttachments = trackingDraft
        .photosPicker(
            isPresented: $showPhotoPicker,
            selection: $pickedPhotos,
            maxSelectionCount: max(1, AttachmentLimits.maxCount - draftAttachments.count),
            matching: .any(of: [.images, .videos]),
            preferredItemEncoding: .current
        )
        .onChange(of: pickedPhotos) { _, items in
            guard !items.isEmpty else { return }
            let captured = items
            pickedPhotos = []
            handlePickedPhotos(captured)
        }
        .fileImporter(
            isPresented: $showFileImporter,
            allowedContentTypes: [.item],
            allowsMultipleSelection: true
        ) { result in
            if case .success(let urls) = result {
                handlePickedFiles(urls)
            }
        }

        return pickingAttachments
        .sheet(isPresented: $showMentionSheet) {
            MentionPickerSheetView(
                store: store,
                deviceId: route.deviceId,
                currentAgentId: route.agentId,
                currentSessionId: isLaunchingNewTopic ? nil : currentTopicId
            ) { ref in
                appendReference(ref, replacingRange: nil)
            }
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationContentInteraction(.scrolls)
        }
        .sheet(isPresented: $showAddSecretSheet) {
            AddSecretSheet(
                store: store,
                deviceId: route.deviceId,
                chatId: route.chatId,
                sessionId: isLaunchingNewTopic ? nil : currentTopicId,
                onAttached: { ref in
                    appendReference(ref, replacingRange: nil)
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showDraftsSheet) {
            if let works {
                ComposerDraftsSheet(
                    works: works,
                    deviceId: route.deviceId,
                    sessionId: isLaunchingNewTopic ? nil : currentTopicId,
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
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
            .presentationContentInteraction(.scrolls)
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
                defaultPermission: isLaunchingNewTopic ? nil : defs.permission,
                agentPermissionPolicy: agentRecord?.permission,
                selectedPermission: $selectedPermission,
                activeRun: (!isLaunchingNewTopic && editingQueuedRun == nil) ? activeTopicRun : nil,
                isUpdatingPermission: isUpdatingPermission,
                onSelectionChanged: { provider, model, effort, speed in
                    let permToKeep = selectedPermission
                        ?? ((!isLaunchingNewTopic && provider == defs.providerId) ? defs.permission : nil)
                    store.saveComposerSelection(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        sessionId: isLaunchingNewTopic ? nil : currentTopicId,
                        baseRunSequence: latestTopicRunSequence,
                        provider: provider,
                        model: model,
                        effort: effort,
                        speed: speed,
                        permission: permToKeep,
                        agentRecord: agentRecord
                    )
                    if isLaunchingNewTopic {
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
        .sheet(item: $inspectingEvidence) { item in
            SessionEvidenceDetailSheet(
                item: item,
                canEdit: agentRecord?.archived != true,
                onFillPrompt: { prompt in
                    if isLaunchingNewTopic {
                        persistCurrentDraft(immediate: true)
                        isLaunchingNewTopic = false
                        selectedWorkingCopyId = nil
                        restoreDraft(forTopicId: currentTopicId)
                    }
                    replyText = prompt
                    inputFocused = true
                    _ = composerController.requestFocus()
                },
                onUpdateStatus: { nextStatus in
                    try await store.upsertSessionEvidence(
                        deviceId: route.deviceId,
                        chatId: currentChatId,
                        isPrivate: currentIsPrivate,
                        sessionId: currentTopicId,
                        input: SessionEvidenceInput(
                            key: item.key,
                            kind: item.kind,
                            label: item.label,
                            status: nextStatus,
                            summary: item.summary,
                            url: item.url,
                            source: item.source
                        )
                    )
                    if var current = inspectingEvidence, current.key == item.key {
                        current.status = nextStatus
                        inspectingEvidence = current
                    }
                },
                onRemove: {
                    try await store.removeSessionEvidence(
                        deviceId: route.deviceId,
                        chatId: currentChatId,
                        isPrivate: currentIsPrivate,
                        sessionId: currentTopicId,
                        key: item.key
                    )
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showPinEvidenceSheet) {
            PinSessionEvidenceSheet { input in
                try await store.upsertSessionEvidence(
                    deviceId: route.deviceId,
                    chatId: currentChatId,
                    isPrivate: currentIsPrivate,
                    sessionId: currentTopicId,
                    input: input
                )
            }
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showExpandedComposer) {
            let defs = composerDefaults
            let hasUploading = draftAttachments.contains(where: \.isUploading)
            let hasUploadedAttachments = draftAttachments.contains(where: { $0.uploaded != nil })
            let hasEffectiveText = effectiveReplyText.hasNonWhitespace
            let canSendNow = !isSending
                && !hasUploading
                && (hasEffectiveText || bareSideCommand || hasUploadedAttachments || quotedMessage != nil)
            ExpandedComposerSheetView(
                store: store,
                deviceId: route.deviceId,
                agentId: route.agentId,
                currentSessionId: isLaunchingNewTopic ? nil : currentTopicId,
                placeholder: isSideMode
                    ? L("基于当前上下文另起话题提问，支持 Markdown 语法、/ 命令或 @ 引用…", "Ask a side question with this context — supports Markdown, / commands, or @ references…")
                    : (isLaunchingNewTopic
                        ? L("发起新话题，支持 Markdown 语法、/ 命令或 @ 引用…", "Start a new Topic — supports Markdown, / commands, or @ references…")
                        : L("继续回复此话题，支持 Markdown 语法、/ 命令或 @ 引用…", "Reply to this Topic — supports Markdown, / commands, or @ references…")),
                allowModeCommands: false,
                allowSideCommand: canStartSide,
                isSideMode: isSideMode,
                isSideFromTopic: !isMainSession,
                onToggleSide: (canStartSide || isSideMode) ? {
                    toggleSideMode(focusInline: false)
                } : nil,
                text: replyTextBinding,
                composeNewTopic: nil,
                isLaunchingNewTopic: isLaunchingNewTopic,
                hasOtherNewTopicDraft: otherModeHasDraft,
                newTopicAgentName: agentName,
                onToggleNewTopic: canLaunchNewTopic ? {
                    toggleNewTopicMode(focusInline: false)
                } : nil,
                workingCopies: isLaunchingNewTopic ? (agentRecord?.groups ?? []) : [],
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
                defaultPermission: isLaunchingNewTopic ? nil : defs.permission,
                defaultBadgeText: defs.badgeText,
                fallbackAgent: agentRecord,
                selectedProviderId: $selectedProviderId,
                selectedModelId: $selectedModelId,
                selectedEffort: $selectedEffort,
                selectedSpeed: $selectedSpeed,
                selectedPermission: $selectedPermission,
                activeRun: (!isLaunchingNewTopic && !isSideMode && editingQueuedRun == nil) ? activeTopicRun : nil,
                isUpdatingPermission: isUpdatingPermission,
                onModelSelectionChanged: { provider, model, effort, speed in
                    let permToKeep = selectedPermission
                        ?? ((!isLaunchingNewTopic && provider == defs.providerId) ? defs.permission : nil)
                    store.saveComposerSelection(
                        deviceId: route.deviceId,
                        agentId: route.agentId,
                        sessionId: isLaunchingNewTopic ? nil : currentTopicId,
                        baseRunSequence: latestTopicRunSequence,
                        provider: provider,
                        model: model,
                        effort: effort,
                        speed: speed,
                        permission: permToKeep,
                        agentRecord: agentRecord
                    )
                    if isLaunchingNewTopic {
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
                    sendReply()
                }
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .sheet(item: $activePeekItem) { peek in
            DelegationPeekSheetView(
                store: store,
                parentDeviceId: route.deviceId,
                parentChatId: currentChatId,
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
            let liveRun = contiguousRuns.first(where: { $0.id == sheet.runId })
            let liveItems: [UnifiedSubagentItem]? = liveRun.map { run in
                let rawSubs = (run.items ?? []).filter { $0.kind == "subagent" }
                let managed = (chatDelegations?.outgoing?[run.id] ?? []).filter { $0.subagent == true }
                let runReqs = topic?.requestsByRun[run.id] ?? []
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
                    handleAnswer(request: req, answer: ans, allowRun: allowRun)
                },
                onAnswerRemote: { dRun, req, ans, allowRun in
                    guard let rowId = dRun.remoteRowId else { return }
                    let finalAns = ans ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
                    Task {
                        await store.answerRemoteDelegationRequest(
                            parentDeviceId: route.deviceId,
                            chatId: currentChatId,
                            isPrivate: currentIsPrivate,
                            remoteRowId: rowId,
                            requestId: req.id,
                            answer: finalAns,
                            allowRun: allowRun
                        )
                    }
                },
                onStopManaged: { dRun in
                    Task {
                        await store.stopDelegationRun(
                            deviceId: route.deviceId,
                            chatId: currentChatId,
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
                onOpenChat: { nextChat in onSelectChat(nextChat) },
                onOpenTopic: { nextTopic in onSelectTopic(nextTopic) }
            )
        }
        .sheet(item: $renameTarget) { target in
            RenameConversationSheetView(store: store, target: target)
        }
        .sheet(item: $inspectingWorkTask) { task in
            if let works {
                TaskDetailView(works: works, task: task) { _ in
                    inspectingWorkTask = nil
                }
            }
        }
    }

    // MARK: - Subviews

    @ViewBuilder
    private func topicInheritedRunRow(item: DisplayRun) -> some View {
        let run = item.run
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        RunTurnView(
            run: run,
            requests: [],
            agentName: item.agentName,
            agentAvatar: item.agentAvatar,
            agentAvatarSpec: item.agentAvatarSpec,
            deviceId: route.deviceId,
            store: store,
            agentId: route.agentId,
            agentRoots: item.agentRoots,
            primaryRootId: item.primaryRootId,
            agentSeed: agentSeed,
            isBusy: false,
            isSessionCleared: item.isSessionCleared,
            canRetry: false,
            canEditSent: false,
            automationName: works?.planName(device: route.deviceId, automationId: run.automationId),
            onOpenAutomation: onOpenAutomationPlan.map { handler in
                { aid in handler(PlanRoute(deviceId: route.deviceId, planId: aid)) }
            },
            syncTransition: nil,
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
            onAnswer: { _, _, _ in },
            onStop: { _ in },
            onFork: store.hasNativeOwner(route.deviceId) && agentRecord?.archived != true ? { runId in
                let sourceSessionId = run.sessionId ?? currentTopicId
                Task {
                    do {
                        let forked = try await store.forkSession(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            sessionId: sourceSessionId,
                            upToRunId: runId
                        )
                        store.prepareTopicForOpen(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: forked.id
                        )
                        applyInPlaceTopicSwitch(
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: forked.id
                        )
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
                    sourceChatId: targetChatId,
                    quote: quote
                )
            },
            delegatedRuns: item.delegatedRuns,
            localChildRequestsByRun: [:],
            onPeekDelegation: { peek in
                activePeekItem = peek
            },
            onInspectSubagent: { sheet in
                activeSubagentSheet = sheet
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
                let targetTopicChatId = !ref.chatId.isEmpty ? ref.chatId : currentChatId
                guard ref.sessionId != currentTopicId || targetTopicChatId != currentChatId else { return }
                dismissKeyboardOnNavigation()
                persistCurrentDraft(immediate: true)
                store.prepareTopicForOpen(
                    deviceId: route.deviceId,
                    chatId: targetTopicChatId,
                    isPrivate: currentIsPrivate,
                    topicId: ref.sessionId
                )
                applyInPlaceTopicSwitch(
                    chatId: targetTopicChatId,
                    isPrivate: currentIsPrivate,
                    topicId: ref.sessionId
                )
            }
        )
        .equatable()
    }

    private func topicOpeningRow(opening: TopicOpening) -> some View {
        TopicOpeningCardView(
            opening: opening,
            sessionId: currentTopicId,
            deviceId: route.deviceId,
            store: store,
            agentId: route.agentId,
            agentRoots: agentRecord?.workspaceRoots ?? [],
            primaryRootId: agentRecord?.primaryRootId,
            onOpenOrigin: { item in
                openTopicOrigin(item)
            }
        )
        .equatable()
    }

    @ViewBuilder
    private func topicRunRow(item: DisplayRun) -> some View {
        let run = item.run
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        RunTurnView(
            run: run,
            requests: item.requests,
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
            canEditSent: agentRecord?.archived != true && activeTopicRun == nil && store.hasNativeOwner(route.deviceId),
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
                handleAnswer(request: req, answer: ans, allowRun: allowRun)
            },
            onCancelTimeout: { reqId in
                handleCancelTimeout(requestId: reqId)
            },
            onClarifyRequest: (store.hasNativeOwner(route.deviceId) && store.devices.first(where: { $0.id == route.deviceId })?.node?.readOnlyFs != true) ? { req, question in
                _ = try await store.clarifyRequest(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    requestId: req.id,
                    question: question
                )
            } : nil,
            onStop: { runId in
                handleStop(runId: runId)
            },
            onPause: { runId in
                handleRunAction(runId: runId, kind: "pause")
            },
            onResume: { runId in
                handleRunAction(runId: runId, kind: "resume")
            },
            onRetry: { runId in
                handleRunAction(runId: runId, kind: "retry")
            },
            onCancelAutoRetry: (store.hasNativeOwner(route.deviceId) && store.devices.first(where: { $0.id == route.deviceId })?.node?.readOnlyFs != true) ? { runId in
                Task {
                    do {
                        try await store.cancelAutoRetry(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                    } catch {
                        inlineError = error.localizedDescription
                    }
                }
            } : nil,
            onResolveUnknown: { runId in
                handleRunAction(runId: runId, kind: "resolve_unknown")
            },
            onFork: store.hasNativeOwner(route.deviceId) && agentRecord?.archived != true ? { runId in
                Task {
                    do {
                        let forked = try await store.forkSession(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            sessionId: currentTopicId,
                            upToRunId: runId
                        )
                        store.prepareTopicForOpen(
                            deviceId: route.deviceId,
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: forked.id
                        )
                        applyInPlaceTopicSwitch(
                            chatId: targetChatId,
                            isPrivate: targetIsPrivate,
                            topicId: forked.id
                        )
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
                    sourceChatId: targetChatId,
                    quote: quote
                )
            },
            onEditSent: { targetRun in
                editingQueuedRun = nil
                isLaunchingNewTopic = false
                quotedMessage = targetRun.quote
                editingSentRun = targetRun
                replyText = targetRun.text ?? ""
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
                Task {
                    await store.stopDelegationRun(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        run: dRun
                    )
                }
            },
            onAnswerRemoteDelegation: { dRun, req, ans, allowRun in
                guard let rowId = dRun.remoteRowId else { return }
                let finalAns = ans ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
                Task {
                    await store.answerRemoteDelegationRequest(
                        parentDeviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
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
                let targetChatId = !ref.chatId.isEmpty ? ref.chatId : currentChatId
                guard ref.sessionId != currentTopicId || targetChatId != currentChatId else { return }
                dismissKeyboardOnNavigation()
                persistCurrentDraft(immediate: true)
                store.prepareTopicForOpen(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: currentIsPrivate,
                    topicId: ref.sessionId
                )
                applyInPlaceTopicSwitch(
                    chatId: targetChatId,
                    isPrivate: currentIsPrivate,
                    topicId: ref.sessionId
                )
            }
        )
        .equatable()
        .timelineItemEntrance(
            animate: item.shouldAnimate,
            anchor: .bottomTrailing,
            highlightCornerRadius: nil
        )
    }

    @ViewBuilder
    private var topicQueuedBar: some View {
        if let topic, !topic.queuedRuns.isEmpty || (topic.queuePaused && !topic.isCleared) {
            QueuedMessagesBarView(
                runs: topic.queuedRuns,
                activeRun: topic.activeRun,
                queuePaused: topic.queuePaused && !topic.isCleared,
                deviceId: route.deviceId,
                store: store,
                allowTopicBranch: true,
                disabled: isSending,
                editingRunId: editingQueuedRun?.id,
                onResumeQueue: {
                    let targetChatId = currentChatId
                    let targetIsPrivate = currentIsPrivate
                    let targetTopicId = currentTopicId
                    Task {
                        do {
                            try await store.resumeQueue(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, sessionId: targetTopicId)
                        } catch {
                            inlineError = error.localizedDescription
                        }
                    }
                },
                onSteer: { run in
                    handleQueueAction(run: run, action: "send", steerRunId: topic.activeRun?.id)
                },
                onRunNow: { run in
                    handleQueueAction(run: run, action: "run_now")
                },
                onEdit: { run in
                    beginEditingQueuedRun(run)
                },
                onRemove: { run in
                    handleQueueAction(run: run, action: "remove")
                },
                onBranchTopicWithReference: { run in
                    handleBranchQueuedRunToTopic(run: run)
                },
                onOpenDependency: { dep in
                    openRunDependency(dep)
                }
            )
            .transition(.move(edge: .bottom).combined(with: .opacity))
        }
    }

    // MARK: - Header

    private var isCurrentTopicPinned: Bool {
        topic?.isPinned ?? store.isTopicPinned(deviceId: route.deviceId, topicId: currentTopicId)
    }

    private var topicHeader: some View {
        let hasOtherUnreadTopics = store.hasOtherUnreadTopics(
            deviceId: route.deviceId,
            agentId: route.agentId,
            excludingTopicId: currentTopicId
        )
        let delSource = topic?.delegationSource ?? chatDelegations?.sources?[currentTopicId] ?? chatDelegations?.source

        return VStack(spacing: 2) {
            ConversationTopBar(
                title: topicTitle,
                isSyncing: isSyncingTopic || store.showForegroundSyncIndicator || (!initialLoadFinished && !hasFullTopicTail),
                device: store.devices.first { $0.id == route.deviceId },
                agentId: route.agentId,
                agentName: agentName,
                agentRoots: agentRecord?.workspaceRoots ?? [],
                primaryRootId: agentRecord?.primaryRootId,
                chatId: currentChatId,
                sessionId: currentTopicId,
                showDrawerUnreadDot: hasOtherUnreadTopics,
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
            ) {
                if store.hasNativeOwner(route.deviceId),
                   store.devices.first(where: { $0.id == route.deviceId })?.node?.readOnlyFs != true {
                    Button {
                        Haptics.light()
                        renameTarget = RenameConversationTarget(
                            deviceId: route.deviceId,
                            chatId: currentChatId,
                            isPrivate: currentIsPrivate,
                            topicId: currentTopicId,
                            currentTitle: topicTitle
                        )
                    } label: {
                        Label(L("重命名话题", "Rename Topic"), systemImage: "pencil")
                    }
                }
                if let task = boundWorkTask {
                    Button {
                        Haptics.light()
                        inspectingWorkTask = task
                    } label: {
                        Label(L("查看关联工作项", "View Work Item"), systemImage: "checklist")
                    }
                } else if let works,
                          works.canEditWorks(route.deviceId),
                          agentRecord?.archived != true,
                          !isMainSession {
                    Button {
                        Haptics.light()
                        promoteCurrentTopicToWorkItem(works: works)
                    } label: {
                        Label(L("转为工作项", "Promote to Work Item"), systemImage: "checklist")
                    }
                }
            }

            if let works, let task = boundWorkTask, let stage = actionableWorkStage(for: task) {
                topicWorkItemRibbon(works: works, task: task, stage: stage)
            }

            LiveBrowserSessionBannerView(
                device: store.devices.first { $0.id == route.deviceId },
                sessionId: currentTopicId,
                isAgentActive: topic?.activeRun != nil,
                onScreenshot: { url in handlePickedFiles([url], removeSource: true) }
            )

            if let evidences = topic?.evidences, !evidences.isEmpty {
                SessionEvidenceBarView(
                    evidences: evidences,
                    canEdit: agentRecord?.archived != true,
                    onSelect: { inspectingEvidence = $0 },
                    onAdd: { showPinEvidenceSheet = true }
                )
            }

            if let works {
                let watches = works.sessionWatches(device: route.deviceId, sessionId: currentTopicId)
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

            if let source = delSource {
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

    private func restoreComposerFocusAfterModelPicker() {
        let shouldRestore = restoreFocusAfterModelPicker
        restoreFocusAfterModelPicker = false
        guard shouldRestore else {
            if isModelPickerTransitioning {
                isModelPickerTransitioning = false
            }
            return
        }
        guard isVisible, !drawerController.isOpen, !showExpandedComposer, !showModelPicker else {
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

    private func restoreDraft(forTopicId topicId: String) {
        editingQueuedRun = nil
        preEditDraft = nil
        selectedWorkingCopyId = nil
        let key = store.topicDraftKey(deviceId: route.deviceId, topicId: topicId)
        if let draft = store.composerDraft(forKey: key) {
            replyText = draft.text
            draftReferences = draft.references
            draftAttachments = draft.attachments.map(DraftAttachmentItem.fromPersisted)
            sideModeEnabled = draft.side == true
            afterRunIds = draft.afterRunIds
        } else {
            replyText = ""
            draftReferences = []
            draftAttachments = []
            sideModeEnabled = false
            afterRunIds = nil
        }
        suggestionDismissed = false
    }

    private func restoreNewTopicDraft() {
        editingQueuedRun = nil
        preEditDraft = nil
        sideModeEnabled = false
        let key = newTopicDraftKey
        if let draft = store.composerDraft(forKey: key) {
            replyText = draft.text
            selectedWorkingCopyId = draft.workingCopyId
            draftReferences = draft.references
            draftAttachments = draft.attachments.map(DraftAttachmentItem.fromPersisted)
            afterRunIds = draft.afterRunIds
            if let dp = draft.permission?.trimmingCharacters(in: .whitespacesAndNewlines), !dp.isEmpty {
                let currentProv = selectedProviderId ?? composerDefaults.providerId
                if draft.permissionProvider == nil || draft.permissionProvider == currentProv {
                    selectedPermission = dp
                }
            }
        } else {
            replyText = ""
            selectedWorkingCopyId = nil
            draftReferences = []
            draftAttachments = []
            afterRunIds = nil
        }
        suggestionDismissed = false
    }

    private func toggleNewTopicMode(focusInline: Bool = true) {
        guard canLaunchNewTopic && !isSending else { return }
        Haptics.light()
        persistCurrentDraft(immediate: true)
        let nextLaunching = !isLaunchingNewTopic
        withAnimation(.easeInOut(duration: 0.16)) {
            isLaunchingNewTopic = nextLaunching
        }
        inlineError = nil
        selectedProviderId = nil
        selectedModelId = nil
        selectedEffort = nil
        selectedSpeed = nil
        selectedPermission = nil
        if nextLaunching {
            restoreNewTopicDraft()
            if focusInline {
                inputFocused = true
                _ = composerController.requestFocus()
            }
        } else {
            restoreDraft(forTopicId: currentTopicId)
        }
    }

    @discardableResult
    private func prepareUnreadStart(chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        unreadAnchorID = nil
        unreadAnchorOffsetFromTop = 0
        pendingUnread = nil
        positionedByUnreadStart = false
        awaitingFreshUnreadFetch = true
        let snap = store.timelineSnapshot(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
        let targetTopic = snap.topics.first(where: { $0.id == topicId })
        let indexSess = store.mergedIndex(for: route.deviceId).first {
            $0.kind == "session" && $0.id == topicId
        }
        let serverRead = indexSess?.readSequence ?? 0
        let preReadCursor = store.effectiveReadCursor(
            deviceId: route.deviceId,
            sessionId: topicId,
            serverReadSequence: serverRead
        )
        let unreadSeq = max(targetTopic?.unreadSequence ?? 0, indexSess?.unreadSequence ?? 0)
        openUnreadBaseline = OpenUnreadBaseline(
            sessionId: topicId,
            readCursor: preReadCursor
        )
        let cachedRuns = Self.resolvedContiguousRuns(
            store: store,
            deviceId: route.deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            topicId: topicId,
            topic: targetTopic
        )
        guard unreadSeq > preReadCursor else {
            let scrollKey = store.topicKey(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate, topicId: topicId)
            let tailID = cachedRuns.last.map { store.stableViewID(for: "run:\($0.id)") }
            if let saved = store.savedScrollState(forKey: scrollKey) {
                if !saved.isFresh(activitySequence: unreadSeq, tailViewID: tailID) {
                    store.clearSavedScrollState(forKey: scrollKey)
                } else if !saved.isAtBottom,
                          let savedID = saved.anchorViewID,
                          let idx = cachedRuns.firstIndex(where: { store.stableViewID(for: "run:\($0.id)") == savedID }) {
                    let needed = min(cachedRuns.count, cachedRuns.count - idx + 4)
                    if visibleRunLimit < needed {
                        visibleRunLimit = needed
                    }
                    unreadAnchorID = savedID
                    unreadAnchorOffsetFromTop = saved.anchorOffsetFromTop
                    unreadAnchorRequest &+= 1
                    return true
                }
            }
            return false
        }
        var pending = PendingUnreadStart(
            sessionId: topicId,
            readCursor: preReadCursor,
            unreadSequence: unreadSeq
        )
        let hasFullTail = store.hasTopicTailInMemory(
            deviceId: route.deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            topicId: topicId
        )
        let match = pickFirstUnreadRun(runs: cachedRuns, readCursor: preReadCursor)
        let boundaryUncertain = !hasFullTail && preReadCursor > 0 && match.run?.id == cachedRuns.first?.id
        if match.matched, let target = match.run, !boundaryUncertain {
            ensureRunVisible(runId: target.id, in: cachedRuns)
            pending.alignedRunId = target.id
            requestUnreadAnchor(runId: target.id)
        }
        pendingUnread = pending
        positionedByUnreadStart = true
        return true
    }

    private func applyInPlaceTopicSwitch(chatId: String, isPrivate: Bool, topicId: String) {
        if let pendingRead = deferredMarkReadTask {
            pendingRead.cancel()
            deferredMarkReadTask = nil
            markTopicRead()
        }
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            editingQueuedRun = nil
            preEditDraft = nil
            isLaunchingNewTopic = false
            selectedWorkingCopyId = nil
            inlineError = nil
            selectedProviderId = nil
            selectedModelId = nil
            selectedEffort = nil
            selectedSpeed = nil
            selectedPermission = nil
            visibleRunLimit = Self.initialVisibleRunLimit
            lastContiguousRunCount = 0
            lastContiguousTailID = nil
            initialLoadFinished = false
            inheritedRunsSessionId = nil
            inheritedRuns = []
            inheritedTotal = 0
            inheritedTruncated = false
            isLoadingInherited = false
            inheritedLoadError = nil
            arrivalState.reset()
            currentChatId = chatId
            currentIsPrivate = isPrivate
            currentTopicId = topicId
            restoreDraft(forTopicId: topicId)
            let armedUnread = prepareUnreadStart(chatId: chatId, isPrivate: isPrivate, topicId: topicId)
            if !armedUnread {
                followRequest &+= 1
            }
        }
        store.activeChatKey = store.chatKey(deviceId: route.deviceId, chatId: chatId, isPrivate: isPrivate)
        store.activeTopicId = topicId
        store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: chatId)
        if !drawerController.isPresented {
            markTopicRead()
        }
    }

    private func currentDraftPayload() -> ComposerDraft {
        if isLaunchingNewTopic {
            let existing = store.composerDraft(forKey: activeDraftKey)
            let savedComposeNewTopic: Bool = {
                if let existing, !existing.composeNewTopic {
                    return false
                }
                return true
            }()
            let draftPerm = selectedPermission?.trimmingCharacters(in: .whitespacesAndNewlines)
            let cleanDraftPerm = (draftPerm?.isEmpty == false) ? draftPerm : nil
            let cleanDraftPermProvider = cleanDraftPerm != nil
                ? (selectedProviderId ?? resolvedComposerModel.providerId)
                : nil
            return ComposerDraft(
                text: replyText,
                composeNewTopic: savedComposeNewTopic,
                workingCopyId: selectedWorkingCopyId,
                references: draftReferences,
                attachments: draftAttachments.compactMap(\.persisted),
                afterRunIds: afterRunIds,
                comparisonAgents: existing?.comparisonAgents,
                comparisonSharedScope: existing?.comparisonSharedScope,
                updatedAt: Date().timeIntervalSince1970,
                permission: cleanDraftPerm,
                permissionProvider: cleanDraftPermProvider
            )
        }
        return ComposerDraft(
            text: replyText,
            composeNewTopic: true,
            side: sideModeEnabled ? true : nil,
            workingCopyId: nil,
            references: draftReferences,
            attachments: draftAttachments.compactMap(\.persisted),
            afterRunIds: afterRunIds,
            updatedAt: Date().timeIntervalSince1970
        )
    }

    private func persistCurrentDraft(immediate: Bool = false) {
        guard editingQueuedRun == nil else { return }
        store.saveComposerDraft(
            currentDraftPayload(),
            forKey: activeDraftKey,
            isChatComposer: isLaunchingNewTopic,
            topicChatKey: isLaunchingNewTopic ? nil : parentChatKey,
            immediate: immediate
        )
    }

    // MARK: - Composer

    private var topicComposer: some View {
        VStack(spacing: 0) {
            if let trigger = activeTrigger {
                let mentionGroups: [(label: String, items: [MentionCandidate])] = {
                    if case .mention(_, let q) = trigger {
                        return store.mentionCandidates(
                            deviceId: route.deviceId,
                            currentAgentId: route.agentId,
                            currentSessionId: isLaunchingNewTopic ? nil : currentTopicId,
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
                    allowModeCommands: false,
                    allowSideCommand: canStartSide,
                    sideActive: isSideMode,
                    onSelectSkill: { skill in
                        if case .slash(let range, _) = trigger {
                            appendReference(skill, replacingRange: range)
                        }
                    },
                    onSelectSlashCommand: { cmd in
                        if case .slash(let range, _) = trigger {
                            applySlashCommand(cmd, replacingRange: range, refocusInline: true)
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
                    ComposerEditingQueuedBanner(onCancel: {
                        cancelEditingQueuedRun()
                    })
                } else if let sentRun = editingSentRun {
                    EditingSentBannerView(run: sentRun) {
                        editingSentRun = nil
                        quotedMessage = nil
                        replyText = ""
                    }
                } else if isSideMode {
                    ComposerSideModeBanner(
                        isFromTopic: !isMainSession,
                        onCancel: {
                            cancelSideMode()
                        }
                    )
                    .transition(.opacity)
                } else if isLaunchingNewTopic {
                    ComposerNewTopicModeBanner(
                        agentName: agentName,
                        onCancel: {
                            toggleNewTopicMode(focusInline: false)
                        }
                    )
                    .transition(.opacity)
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
                        text: replyTextBinding,
                        isFocused: $inputFocused,
                        placeholder: editingQueuedRun != nil
                            ? L("编辑排队消息…", "Edit queued message…")
                            : (isSideMode
                                ? L("基于当前上下文另起话题提问", "Ask a side question with this context")
                                : (isWaitingAfter
                                    ? L("输入等待目标完成后发送的消息…", "Message to send after upstream runs finish…")
                                    : (isLaunchingNewTopic
                                        ? L("发起新话题，输入 / 或 @…", "Start a new Topic, type / or @…")
                                        : L("继续回复此话题，输入 / 或 @…", "Reply to this Topic, type / or @…")))),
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
                        workingCopies: isLaunchingNewTopic ? (agentRecord?.groups ?? []) : [],
                        selectedWorkingCopyId: $selectedWorkingCopyId,
                        onPickPhotos: {
                            dismissComposerKeyboard()
                            showPhotoPicker = true
                        },
                        onPickFiles: {
                            dismissComposerKeyboard()
                            showFileImporter = true
                        },
                        onAddSecret: {
                            dismissComposerKeyboard()
                            showAddSecretSheet = true
                        },
                        onInsertMention: {
                            dismissComposerKeyboard()
                            showMentionSheet = true
                        },
                        onInsertSlash: {
                            if replyText.isEmpty || replyText.last?.isWhitespace == true || replyText.last?.isNewline == true {
                                replyText.append("/")
                            } else {
                                replyText.append(" /")
                            }
                            suggestionDismissed = false
                            inputFocused = true
                        },
                        isLaunchingNewTopic: isLaunchingNewTopic,
                        hasOtherNewTopicDraft: otherModeHasDraft,
                        isNewTopicToggleDisabled: isSending,
                        onToggleNewTopic: (canLaunchNewTopic && !isSideMode) ? {
                            toggleNewTopicMode(focusInline: true)
                        } : nil,
                        isSideMode: isSideMode,
                        onToggleSide: (canStartSide || isSideMode) ? {
                            toggleSideMode(focusInline: true)
                        } : nil,
                        onStartAfter: editingQueuedRun == nil ? {
                            startAfterMode()
                        } : nil,
                        canSaveDraft: canSaveInputDraft,
                        draftCount: works?.inputDraftCount(for: route.deviceId) ?? 0,
                        onSaveDraft: canSaveInputDraft ? { saveComposerInputDraft() } : nil,
                        onOpenDrafts: works != nil ? {
                            dismissComposerKeyboard()
                            showDraftsSheet = true
                        } : nil
                    )

                    Spacer(minLength: 4)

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

                    let hasUploading = draftAttachments.contains(where: \.isUploading)
                    let hasUploadedAttachments = draftAttachments.contains(where: { $0.uploaded != nil })
                    let hasEffectiveText = effectiveReplyText.hasNonWhitespace
                    let canSend = !isSending
                        && !hasUploading
                        && (hasEffectiveText || bareSideCommand || hasUploadedAttachments || quotedMessage != nil)

                    ComposerTrailingActionControls(
                        isSending: isSending,
                        canSend: canSend,
                        isEditingQueued: editingQueuedRun != nil || editingSentRun != nil,
                        isWaitingAfter: isWaitingAfter && !(afterRunIds ?? []).isEmpty,
                        isFollowUp: (isLaunchingNewTopic || isSideMode) ? false : isTopicFollowUp,
                        canSteer: (isLaunchingNewTopic || isSideMode) ? false : canSteerTopic,
                        activeRun: (isLaunchingNewTopic || isSideMode) ? nil : activeTopicRun,
                        resumableRun: (isLaunchingNewTopic || isSideMode) ? nil : resumableTopicRun,
                        onSendDefault: {
                            sendReply(deliveryOverride: nil)
                        },
                        onSendSteer: {
                            sendReply(deliveryOverride: "steer")
                        },
                        onSendQueue: {
                            sendReply(deliveryOverride: "queue")
                        },
                        onInterruptActive: { active in
                            handleRunAction(runId: active.id, kind: active.canPause == true ? "pause" : "stop")
                        },
                        onRecoverResumable: { resumable in
                            handleRunAction(runId: resumable.id, kind: resumable.status == "paused" ? "resume" : "retry")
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

    // MARK: - Unread Start Alignment

    private func topicSyncRetryBanner(_ error: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "arrow.triangle.2.circlepath.circle")
                .font(.system(size: 13))
            Text(L("同步未完成：\(error)", "Sync incomplete: \(error)"))
                .font(.system(size: 12))
                .lineLimit(1)
            Spacer()
            Button(L("重试", "Retry")) {
                retryTopicLoad()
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

    private func retryTopicLoad() {
        Haptics.light()
        initialLoadFinished = false
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        let targetTopicId = currentTopicId
        Task {
            await store.retryManualSync(
                deviceId: route.deviceId,
                load: {
                    await store.loadTopic(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        topicId: targetTopicId
                    )
                },
                hasError: {
                    store.topicLoadError(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        topicId: targetTopicId
                    ) != nil
                }
            )
            guard currentChatId == targetChatId && currentIsPrivate == targetIsPrivate && currentTopicId == targetTopicId else { return }
            initialLoadFinished = true
        }
    }

    private func preserveVisibleRunWindowOnTailAppend() {
        let runs = contiguousRuns
        let curCount = runs.count
        let curTailID = runs.last?.id
        if lastContiguousRunCount > 0,
           curCount > lastContiguousRunCount,
           curTailID != lastContiguousTailID,
           curCount > visibleRunLimit {
            visibleRunLimit += (curCount - lastContiguousRunCount)
        }
        lastContiguousRunCount = curCount
        lastContiguousTailID = curTailID
    }

    private func loadEarlierTopicHistory() {
        let remaining = remainingOlderCount
        if remaining > 0 {
            let step = min(remaining, 24)
            visibleRunLimit += step
            // Quietly pre-buffer the next remote page once local buffer runs low without
            // growing visibleRunLimit past the just-revealed batch.
            if (remaining - step) <= 12 && hasMoreRemote && !isLoadingOlder {
                let targetChatId = currentChatId
                let targetIsPrivate = currentIsPrivate
                let targetTopicId = currentTopicId
                Task {
                    await store.loadOlderTopicRuns(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        topicId: targetTopicId
                    )
                }
            }
        } else if hasMoreRemote && !isLoadingOlder {
            // Reserve room so the newly fetched page prepends cleanly in one atomic batch.
            visibleRunLimit = max(visibleRunLimit, contiguousRuns.count + 24)
            let targetChatId = currentChatId
            let targetIsPrivate = currentIsPrivate
            let targetTopicId = currentTopicId
            Task {
                await store.loadOlderTopicRuns(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    topicId: targetTopicId
                )
            }
        }
    }

    private func ensureRunVisible(runId: String, in runs: [ArchiveRecord]) {
        if let idx = runs.firstIndex(where: { $0.id == runId }) {
            let needed = min(runs.count, runs.count - idx + 2)
            if visibleRunLimit < needed {
                visibleRunLimit = needed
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

    private func finishFreshUnreadFetch() {
        awaitingFreshUnreadFetch = false
        if pendingUnread == nil, let baseline = openUnreadBaseline {
            let freshUnread = topic?.unreadSequence ?? 0
            if freshUnread > baseline.readCursor {
                pendingUnread = PendingUnreadStart(
                    sessionId: currentTopicId,
                    readCursor: baseline.readCursor,
                    unreadSequence: freshUnread
                )
            }
        }
        openUnreadBaseline = nil
        advanceUnreadStart()
    }

    private func advanceUnreadStart() {
        guard var pending = pendingUnread else { return }
        let runs = contiguousRuns
        if let topicUnread = topic?.unreadSequence, topicUnread > pending.unreadSequence {
            pending.unreadSequence = topicUnread
        }
        let action = evaluateUnreadStart(
            pending: pending,
            runs: runs,
            awaitingFreshFetch: awaitingFreshUnreadFetch,
            hasMoreRemote: hasMoreRemote,
            loadError: topicLoadError
        )
        switch action {
        case .wait:
            pendingUnread = pending

        case .preAlign(let runId):
            let boundaryUncertain = !hasFullTopicTail && pending.readCursor > 0 && runId == runs.first?.id
            if !boundaryUncertain {
                ensureRunVisible(runId: runId, in: runs)
                if pending.alignedRunId != runId {
                    pending.alignedRunId = runId
                    requestUnreadAnchor(runId: runId)
                }
            }
            pendingUnread = pending

        case .fetchEarlierPage(let preAlignRunId):
            if let runId = preAlignRunId {
                ensureRunVisible(runId: runId, in: runs)
                if pending.alignedRunId != runId {
                    pending.alignedRunId = runId
                    requestUnreadAnchor(runId: runId)
                }
            }
            if !isLoadingOlder {
                pending.pagesFetched += 1
                pendingUnread = pending
                let targetChatId = currentChatId
                let targetIsPrivate = currentIsPrivate
                let targetTopicId = currentTopicId
                Task {
                    await store.loadOlderTopicRuns(
                        deviceId: route.deviceId,
                        chatId: targetChatId,
                        isPrivate: targetIsPrivate,
                        topicId: targetTopicId
                    )
                }
            } else {
                pendingUnread = pending
            }

        case .alignAndFinish(let runId):
            ensureRunVisible(runId: runId, in: runs)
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

    // MARK: - Actions

    private func scheduleDeferredMarkTopicRead() {
        deferredMarkReadTask?.cancel()
        let targetTopicId = currentTopicId
        deferredMarkReadTask = Task { @MainActor in
            try? await Task.sleep(for: .milliseconds(320))
            guard !Task.isCancelled, currentTopicId == targetTopicId else { return }
            deferredMarkReadTask = nil
            markTopicRead()
        }
    }

    private func markTopicRead() {
        guard isVisible, scenePhase == .active else { return }
        guard let topic else { return }
        if topic.isUnread {
            store.markSessionsRead(
                deviceId: route.deviceId,
                marks: [ReadMark(sessionId: currentTopicId, sequence: max(topic.unreadSequence, 1))]
            )
            return
        }
        guard topic.unreadSequence > 0 else { return }
        let mainUnreadSeq = store.unreadMainSequence(deviceId: route.deviceId, chatId: currentChatId)
        guard mainUnreadSeq > 0 else { return }
        let syncKey = "\(currentTopicId):\(mainUnreadSeq)"
        guard lastBidirectionalMainReadKey != syncKey else { return }
        lastBidirectionalMainReadKey = syncKey
        store.markSessionsRead(
            deviceId: route.deviceId,
            marks: [ReadMark(sessionId: currentTopicId, sequence: topic.unreadSequence)],
            forceSync: true
        )
    }

    private func buildSelection() -> ModelSelection? {
        let defs = composerDefaults
        let explicitPerm = selectedPermission?.trimmingCharacters(in: .whitespacesAndNewlines)
        let sameProviderAsDefault = selectedProviderId == nil || selectedProviderId == defs.providerId
        let sessionPerm = (!isLaunchingNewTopic && sameProviderAsDefault) ? defs.permission : nil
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

        if let liveRun {
            isUpdatingPermission = true
            Task {
                defer { isUpdatingPermission = false }
                do {
                    try await store.setRunPermission(
                        deviceId: route.deviceId,
                        chatId: currentChatId,
                        isPrivate: currentIsPrivate,
                        sessionId: currentTopicId,
                        runId: liveRun.id,
                        permission: permission
                    )
                    selectedPermission = permission
                    store.saveSessionPermission(
                        deviceId: route.deviceId,
                        sessionId: currentTopicId,
                        baseRunSequence: latestTopicRunSequence,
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
            if !isLaunchingNewTopic {
                store.saveSessionPermission(
                    deviceId: route.deviceId,
                    sessionId: currentTopicId,
                    baseRunSequence: latestTopicRunSequence,
                    provider: prov,
                    model: mod,
                    effort: eff,
                    speed: spd,
                    permission: permission
                )
            } else {
                persistCurrentDraft(immediate: true)
            }
            let activeNonLiveRun: ArchiveRecord? = (!isLaunchingNewTopic && editingQueuedRun == nil) ? activeTopicRun : nil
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
        isUpdatingPermission = true
        Task {
            defer { isUpdatingPermission = false }
            do {
                try await store.setRunApprovals(
                    deviceId: route.deviceId,
                    chatId: currentChatId,
                    isPrivate: currentIsPrivate,
                    sessionId: currentTopicId,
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
            replyText.replaceSubrange(range, with: token)
        } else if replyText.isEmpty || replyText.last?.isWhitespace == true || replyText.last?.isNewline == true {
            replyText.append(token)
        } else {
            replyText.append(" \(token)")
        }
        if !draftReferences.contains(where: { $0.id == ref.id }) {
            draftReferences.append(ref)
        }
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
        originDraftKey: String,
        originIsChatComposer: Bool,
        chatKey: String?
    ) {
        let pendingUploadId = draftAttachments.first { $0.id == draftId }?.pendingUploadId
        let devId = route.deviceId
        let agentId = route.agentId
        let task = Task {
            defer { attachmentUploadTasks.removeValue(forKey: draftId) }
            do {
                let ref = try await store.uploadAttachmentFile(
                    deviceId: devId,
                    chatId: targetChatId,
                    agentId: agentId,
                    fileName: fileName,
                    fileURL: fileURL,
                    fileSize: fileSize,
                    pendingUploadId: pendingUploadId,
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
                            $0.pendingUploadId = nil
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
                    store.appendUploadedAttachmentToDraft(
                        persisted,
                        forKey: originDraftKey,
                        isChatComposer: originIsChatComposer,
                        topicChatKey: chatKey
                    )
                }
            } catch is CancellationError {
                ComposerMediaHelper.cleanupTempFile(fileURL)
            } catch {
                if activeDraftKey == originDraftKey && draftAttachments.contains(where: { $0.id == draftId }) {
                    updateDraftAttachment(draftId) {
                        $0.isUploading = false
                        $0.progress = nil
                        $0.pendingUploadId = (error as? PendingUploadError)?.uploadId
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
                $0.progress = item.pendingUploadId == nil ? 0 : 1
            }
            let originIsNewTopic = isLaunchingNewTopic
            startFileAttachmentUpload(
                draftId: id,
                fileName: item.fileName,
                fileURL: fileURL,
                fileSize: fileSize,
                isImage: item.isImage,
                isVideo: item.isVideo,
                targetChatId: originIsNewTopic ? newTopicDestination.chatId : currentChatId,
                originDraftKey: activeDraftKey,
                originIsChatComposer: originIsNewTopic,
                chatKey: originIsNewTopic ? nil : parentChatKey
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
        let originIsNewTopic = isLaunchingNewTopic
        let targetChatId = originIsNewTopic ? newTopicDestination.chatId : currentChatId
        let originDraftKey = activeDraftKey
        let originTopicChatKey = originIsNewTopic ? nil : parentChatKey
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
                    agentId: route.agentId,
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
                    store.appendUploadedAttachmentToDraft(
                        persisted,
                        forKey: originDraftKey,
                        isChatComposer: originIsNewTopic,
                        topicChatKey: originTopicChatKey
                    )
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
        let originIsNewTopic = isLaunchingNewTopic
        let originDraftKey = activeDraftKey
        let chatKey: String? = originIsNewTopic ? nil : parentChatKey
        let targetChatId = originIsNewTopic ? newTopicDestination.chatId : currentChatId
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
                            originDraftKey: originDraftKey,
                            originIsChatComposer: originIsNewTopic,
                            chatKey: chatKey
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
                        agentId: route.agentId,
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
                        store.appendUploadedAttachmentToDraft(
                            persisted,
                            forKey: originDraftKey,
                            isChatComposer: originIsNewTopic,
                            topicChatKey: chatKey
                        )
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
        let originIsNewTopic = isLaunchingNewTopic
        let originDraftKey = activeDraftKey
        let chatKey: String? = originIsNewTopic ? nil : parentChatKey
        let targetChatId = originIsNewTopic ? newTopicDestination.chatId : currentChatId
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
                        originDraftKey: originDraftKey,
                        originIsChatComposer: originIsNewTopic,
                        chatKey: chatKey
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

    private func reconcileArrivalState() {
        arrivalState.reconcile(
            viewIDs: displayedRunViewIDs,
            initialLoadFinished: initialLoadFinished,
            isVisible: isVisible,
            isLoadingOlder: isLoadingOlder
        )
    }

    private func startAfterMode() {
        Haptics.light()
        if afterRunIds == nil {
            let defaults = store.defaultWaitRunIds(from: waitableRunCandidates)
            afterRunIds = defaults
        }
        dismissComposerKeyboard()
        showWaitRunPicker = true
    }

    private func cancelSideMode(focusInline: Bool = true) {
        guard !isSending else { return }
        Haptics.light()
        let stripped = sidePrefix.matched ? sidePrefix.text : replyText
        sideModeEnabled = false
        if sidePrefix.matched {
            replyText = stripped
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
            persistCurrentDraft(immediate: true)
            if focusInline {
                inputFocused = true
            }
        }
    }

    private func applySlashCommand(_ cmd: String, replacingRange range: Range<String.Index>, refocusInline: Bool) {
        switch cmd {
        case "side":
            replyText.replaceSubrange(range, with: "")
            suggestionDismissed = true
            toggleSideMode(focusInline: refocusInline)
        case "after":
            replyText.replaceSubrange(range, with: "")
            suggestionDismissed = true
            startAfterMode()
        case "model":
            replyText.replaceSubrange(range, with: "")
            suggestionDismissed = true
            openModelPicker()
            let targetChatId = isLaunchingNewTopic ? newTopicDestination.chatId : currentChatId
            let targetSessionId = isLaunchingNewTopic ? nil : currentTopicId
            Task {
                await store.loadComposerMeta(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: targetChatId,
                    sessionId: targetSessionId,
                    providerId: effectiveProviderId
                )
            }
        default:
            replyText.replaceSubrange(range, with: "/\(cmd) ")
            suggestionDismissed = true
            if refocusInline {
                inputFocused = true
            }
        }
    }

    private func beginEditingQueuedRun(_ run: ArchiveRecord) {
        guard !isSending else { return }
        if isLaunchingNewTopic {
            persistCurrentDraft(immediate: true)
            isLaunchingNewTopic = false
            selectedWorkingCopyId = nil
            restoreDraft(forTopicId: currentTopicId)
        }
        if editingQueuedRun == nil {
            preEditDraft = currentDraftPayload()
        }
        editingQueuedRun = run
        sideModeEnabled = false
        replyText = run.text ?? ""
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
            replyText = prev.text
            draftReferences = prev.references
            draftAttachments = prev.attachments.map(DraftAttachmentItem.fromPersisted)
            sideModeEnabled = prev.side == true
            afterRunIds = prev.afterRunIds
        } else {
            replyText = ""
            draftReferences = []
            draftAttachments = []
            sideModeEnabled = false
            afterRunIds = nil
        }
    }

    private func openTopicHandoffOrigin(_ handoff: SessionHandoff) {
        guard !handoff.sessionId.isEmpty else { return }
        openTopicOrigin(TopicOpening(
            brief: "",
            originRunId: handoff.upToRunId,
            originSessionId: handoff.sessionId,
            originTopic: handoff.kind == "topic"
        ))
    }

    private func openTopicOrigin(_ opening: TopicOpening) {
        guard let originSessionId = opening.originSessionId, !originSessionId.isEmpty else { return }
        dismissKeyboardOnNavigation()
        persistCurrentDraft(immediate: true)
        if opening.originTopic == true {
            guard originSessionId != currentTopicId else { return }
            store.prepareTopicForOpen(
                deviceId: route.deviceId,
                chatId: currentChatId,
                isPrivate: currentIsPrivate,
                topicId: originSessionId
            )
            applyInPlaceTopicSwitch(
                chatId: currentChatId,
                isPrivate: currentIsPrivate,
                topicId: originSessionId
            )
        } else {
            store.prepareChatForOpen(
                deviceId: route.deviceId,
                chatId: currentChatId,
                isPrivate: currentIsPrivate
            )
            onSelectChat(ChatRoute(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: currentChatId,
                isPrivate: currentIsPrivate,
                initialTopicId: nil
            ))
        }
    }

    private func openRunDependency(_ dep: RunDependency) {
        dismissKeyboardOnNavigation()
        persistCurrentDraft(immediate: true)
        if dep.topic == true {
            guard dep.sessionId != currentTopicId || dep.chatId != currentChatId else { return }
            if dep.agentId == route.agentId {
                store.prepareTopicForOpen(
                    deviceId: route.deviceId,
                    chatId: dep.chatId,
                    isPrivate: currentIsPrivate,
                    topicId: dep.sessionId
                )
                applyInPlaceTopicSwitch(
                    chatId: dep.chatId,
                    isPrivate: currentIsPrivate,
                    topicId: dep.sessionId
                )
            } else {
                onSelectTopic(TopicRoute(
                    deviceId: route.deviceId,
                    agentId: dep.agentId,
                    chatId: dep.chatId,
                    isPrivate: currentIsPrivate,
                    topicId: dep.sessionId
                ))
            }
        } else if !dep.chatId.isEmpty {
            onSelectChat(ChatRoute(
                deviceId: route.deviceId,
                agentId: dep.agentId,
                chatId: dep.chatId,
                isPrivate: currentIsPrivate,
                initialTopicId: nil
            ))
        }
    }

    private func sendNewTopic() {
        let rawText = replyText
        let text = rawText.trimmingCharacters(in: .whitespacesAndNewlines)
        let uploadedRefs = draftAttachments.compactMap(\.uploaded)
        let uploadedIds = uploadedRefs.map(\.id)
        let savedQuote = quotedMessage
        guard (!text.isEmpty || !uploadedIds.isEmpty || savedQuote != nil), !isSending else { return }

        Haptics.light()
        let originTopicId = currentTopicId
        let originChatId = currentChatId
        let originIsPrivate = currentIsPrivate
        let dest = newTopicDestination
        let targetChatId = dest.chatId
        let targetIsPrivate = dest.isPrivate
        let targetWorkingCopyId = selectedWorkingCopyId
        let sourceDraftKey = activeDraftKey
        let existingDraft = store.composerDraft(forKey: sourceDraftKey)
        let selection = buildSelection()
        let savedPermission = selectedPermission
        let savedPermissionProvider = selectedProviderId ?? resolvedComposerModel.providerId
        let savedAttachments = draftAttachments
        let savedReferences = draftReferences
        let savedAfterIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
        let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)
        let effectiveDelivery: String? = (savedAfterIds != nil) ? "queue" : nil

        var pendingId: String? = nil
        if savedAfterIds == nil {
            let pending = store.beginPendingSend(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: targetChatId,
                isPrivate: targetIsPrivate,
                text: text,
                mode: .newTopic,
                attachments: uploadedRefs,
                selection: selection
            )
            pendingId = pending.localId
        }

        replyText = ""
        draftAttachments = []
        draftReferences = []
        quotedMessage = nil
        afterRunIds = nil
        selectedPermission = nil
        store.clearComposerDraft(
            forKey: sourceDraftKey,
            isChatComposer: true,
            preserveMode: targetChatId != nil
        )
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
                    mode: .newTopic,
                    workingCopyId: targetWorkingCopyId,
                    selection: selection,
                    attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                    references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                    quote: savedQuote,
                    delivery: effectiveDelivery,
                    afterRunIds: savedAfterIds,
                    commandId: pendingId,
                    onAccepted: { acceptedReceipt in
                        if targetChatId == nil, let createdChatId = acceptedReceipt.chatId {
                            if targetWorkingCopyId != nil {
                                let createdKey = store.chatDraftKey(deviceId: route.deviceId, chatId: createdChatId)
                                store.saveComposerDraft(
                                    ComposerDraft(
                                        text: "",
                                        composeNewTopic: true,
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
                            store.recordLastExitedChat(deviceId: route.deviceId, agentId: route.agentId, chatId: createdChatId)
                        }
                        let nextChatId = acceptedReceipt.chatId ?? targetChatId
                        if let newTopicId = acceptedReceipt.sessionId,
                           !newTopicId.isEmpty,
                           let nextChatId,
                           !nextChatId.isEmpty {
                            let stillInOrigin = isVisible
                                && currentTopicId == originTopicId
                                && currentChatId == originChatId
                                && currentIsPrivate == originIsPrivate
                            if stillInOrigin {
                                store.prepareTopicForOpen(
                                    deviceId: route.deviceId,
                                    chatId: nextChatId,
                                    isPrivate: targetIsPrivate,
                                    topicId: newTopicId
                                )
                                applyInPlaceTopicSwitch(
                                    chatId: nextChatId,
                                    isPrivate: targetIsPrivate,
                                    topicId: newTopicId
                                )
                            } else {
                                store.showBanner(L("已创建新话题", "New topic created"))
                            }
                        } else if isVisible && currentTopicId == originTopicId && isLaunchingNewTopic {
                            isLaunchingNewTopic = false
                            selectedWorkingCopyId = nil
                            restoreDraft(forTopicId: currentTopicId)
                            store.showBanner(L("已创建新话题", "New topic created"))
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
                    composeNewTopic: existingDraft?.composeNewTopic ?? true,
                    workingCopyId: targetWorkingCopyId,
                    references: savedReferences,
                    attachments: savedAttachments.compactMap(\.persisted),
                    afterRunIds: savedAfterIds,
                    comparisonAgents: existingDraft?.comparisonAgents,
                    comparisonSharedScope: existingDraft?.comparisonSharedScope,
                    updatedAt: Date().timeIntervalSince1970,
                    permission: savedPermission,
                    permissionProvider: savedPermission != nil ? savedPermissionProvider : nil
                )
                store.saveComposerDraft(
                    restoredDraft,
                    forKey: sourceDraftKey,
                    isChatComposer: true,
                    immediate: true
                )
                if activeDraftKey == sourceDraftKey {
                    replyText = rawText
                    selectedWorkingCopyId = targetWorkingCopyId
                    draftAttachments = savedAttachments
                    draftReferences = savedReferences
                    afterRunIds = savedAfterIds
                    selectedPermission = savedPermission
                }
                inlineError = error.localizedDescription
            }
        }
    }

    private var canSaveInputDraft: Bool {
        guard let works, works.canEditNotes(route.deviceId), editingQueuedRun == nil, editingSentRun == nil else {
            return false
        }
        return effectiveReplyText.hasNonWhitespace
    }

    private func saveComposerInputDraft() {
        guard let works, canSaveInputDraft else { return }
        let textToSave = effectiveReplyText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !textToSave.isEmpty else { return }
        let sid = isLaunchingNewTopic ? nil : currentTopicId
        let topicTitle = isLaunchingNewTopic ? nil : store.sessionRecord(deviceId: route.deviceId, sessionId: currentTopicId)?.title
        let currentAgentName = agentName
        let keptAttachments = draftAttachments.count
        replyText = ""
        sourceNoteDraft = nil
        persistCurrentDraft(immediate: true)
        Task {
            if let saved = await works.saveInputDraft(
                route.deviceId,
                text: textToSave,
                sessionId: sid,
                sessionLabel: topicTitle,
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
        let existing = replyText.trimmingCharacters(in: .whitespacesAndNewlines)
        if existing.isEmpty {
            replyText = item.bodyMarkdown
        } else {
            replyText = replyText.hasSuffix("\n")
                ? replyText + item.bodyMarkdown
                : replyText + "\n" + item.bodyMarkdown
        }
        if !noteId.isEmpty {
            sourceNoteDraft = (noteId, item.rawSection)
        }
        persistCurrentDraft(immediate: true)
        inputFocused = true
    }

    private func sendReply(deliveryOverride: String? = nil) {
        if replyText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "/secret",
           draftAttachments.isEmpty, quotedMessage == nil {
            Haptics.light()
            replyText = ""
            persistCurrentDraft(immediate: true)
            dismissComposerKeyboard()
            showAddSecretSheet = true
            return
        }
        if replyText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == "/draft",
           draftAttachments.isEmpty, quotedMessage == nil, works != nil {
            Haptics.light()
            replyText = ""
            persistCurrentDraft(immediate: true)
            dismissComposerKeyboard()
            showDraftsSheet = true
            return
        }
        if isLaunchingNewTopic && editingQueuedRun == nil {
            sendNewTopic()
            return
        }
        if bareSideCommand && !isSending {
            Haptics.light()
            sideModeEnabled = true
            replyText = ""
            persistCurrentDraft(immediate: true)
            inputFocused = true
            return
        }
        let rawText = replyText
        let effectiveSourceText = isSideMode ? effectiveReplyText : rawText
        let text = effectiveSourceText.trimmingCharacters(in: .whitespacesAndNewlines)
        let uploadedRefs = draftAttachments.compactMap(\.uploaded)
        let uploadedIds = uploadedRefs.map(\.id)
        let savedQuote = quotedMessage
        guard (!text.isEmpty || !uploadedIds.isEmpty || savedQuote != nil), !isSending else { return }

        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        let sendMode = replySendMode

        // 0. Editing & resending a historical sent message
        if let sentRun = editingSentRun {
            Haptics.light()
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
                        isPrivate: targetIsPrivate,
                        text: text,
                        mode: sendMode,
                        selection: selection,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                        quote: savedQuote,
                        replaceRunId: sentRun.id
                    )
                    editingSentRun = nil
                    quotedMessage = nil
                    replyText = ""
                    draftAttachments = []
                    draftReferences = []
                } catch {
                    Haptics.error()
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 1. Editing an existing queued message in this topic
        if let editing = editingQueuedRun {
            Haptics.light()
            let selection = buildSelection()
            let savedAfterIds = afterRunIds
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: draftReferences)
            let savedPreEdit = preEditDraft
            let originDraftKey = activeDraftKey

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
                        mode: sendMode,
                        selection: selection,
                        attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                        references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                        delivery: "queue",
                        afterRunIds: savedAfterIds,
                        editRunId: editing.id
                    )
                    guard activeDraftKey == originDraftKey else { return }
                    editingQueuedRun = nil
                    preEditDraft = nil
                    if let prev = savedPreEdit {
                        replyText = prev.text
                        draftReferences = prev.references
                        draftAttachments = prev.attachments.map(DraftAttachmentItem.fromPersisted)
                        sideModeEnabled = prev.side == true
                        afterRunIds = prev.afterRunIds
                    } else {
                        replyText = ""
                        draftReferences = []
                        draftAttachments = []
                        sideModeEnabled = false
                        afterRunIds = nil
                    }
                } catch {
                    Haptics.error()
                    inlineError = error.localizedDescription
                }
            }
            return
        }

        // 1b. `/side` branched Topic from current Topic
        if isSideMode {
            Haptics.light()
            let originTopicId = currentTopicId
            let sourceDraftKey = activeDraftKey
            let chatKey = parentChatKey
            let selection = buildSelection()
            let savedAttachments = draftAttachments
            let savedReferences = draftReferences
            let savedAfterIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
            let savedSideMode = sideModeEnabled
            let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)

            replyText = ""
            sideModeEnabled = false
            draftAttachments = []
            draftReferences = []
            quotedMessage = nil
            afterRunIds = nil
            store.clearComposerDraft(
                forKey: sourceDraftKey,
                isChatComposer: false,
                preserveMode: false,
                topicChatKey: chatKey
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
                        handoffFromSessionId: originTopicId,
                        onAccepted: { acceptedReceipt in
                            if isVisible && currentTopicId == originTopicId {
                                if let newTopicId = acceptedReceipt.sessionId, !newTopicId.isEmpty {
                                    applyInPlaceTopicSwitch(
                                        chatId: acceptedReceipt.chatId ?? targetChatId,
                                        isPrivate: targetIsPrivate,
                                        topicId: newTopicId
                                    )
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
                        composeNewTopic: true,
                        side: savedSideMode ? true : nil,
                        workingCopyId: nil,
                        references: savedReferences,
                        attachments: savedAttachments.compactMap(\.persisted),
                        afterRunIds: savedAfterIds,
                        updatedAt: Date().timeIntervalSince1970
                    )
                    store.saveComposerDraft(
                        restoredDraft,
                        forKey: sourceDraftKey,
                        isChatComposer: false,
                        topicChatKey: chatKey,
                        immediate: true
                    )
                    if activeDraftKey == sourceDraftKey {
                        replyText = rawText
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

        // 2. Standard reply / follow-up steer / follow-up queue / `/after` wait send
        Haptics.light()
        let sourceDraftKey = activeDraftKey
        let chatKey = parentChatKey
        let selection = buildSelection()
        let savedAttachments = draftAttachments
        let savedReferences = draftReferences
        let savedAfterIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
        let resolvedRefs = ComposerMediaHelper.resolveReferences(in: text, references: savedReferences)

        let effectiveDelivery: String? = {
            if let explicit = deliveryOverride { return explicit }
            if savedAfterIds != nil { return "queue" }
            if isTopicFollowUp { return canSteerTopic ? "steer" : "queue" }
            return nil
        }()
        let targetSteerRunId = (effectiveDelivery == "steer") ? activeTopicRun?.id : nil

        let shouldShowOptimisticTimeline = !isTopicFollowUp && savedAfterIds == nil && effectiveDelivery != "steer"
        var pendingId: String? = nil
        if shouldShowOptimisticTimeline {
            let existingRunCount = contiguousRuns.count
            if existingRunCount >= visibleRunLimit {
                visibleRunLimit += 1
            }
            let pending = store.beginPendingSend(
                deviceId: route.deviceId,
                agentId: route.agentId,
                chatId: targetChatId,
                isPrivate: targetIsPrivate,
                text: text,
                mode: sendMode,
                attachments: uploadedRefs,
                selection: selection
            )
            arrivalState.markSent(viewID: pending.stableViewID, highlight: false)
            pendingId = pending.localId
        }

        replyText = ""
        let consumedNoteDraft = sourceNoteDraft
        sourceNoteDraft = nil
        draftAttachments = []
        draftReferences = []
        quotedMessage = nil
        afterRunIds = nil
        store.clearComposerDraft(
            forKey: sourceDraftKey,
            isChatComposer: false,
            preserveMode: false,
            topicChatKey: chatKey
        )
        markTopicRead()
        cancelUnreadStartForExplicitFollow()
        animatedFollowRequest &+= 1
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
                    mode: sendMode,
                    selection: selection,
                    attachmentIds: uploadedIds.isEmpty ? nil : uploadedIds,
                    references: resolvedRefs.isEmpty ? nil : resolvedRefs,
                    quote: savedQuote,
                    delivery: effectiveDelivery,
                    steerRunId: targetSteerRunId,
                    afterRunIds: savedAfterIds,
                    commandId: pendingId
                )
                if let consumed = consumedNoteDraft, let works {
                    _ = await works.removeInputDraft(route.deviceId, noteId: consumed.noteId, rawSection: consumed.rawSection)
                }
            } catch {
                Haptics.error()
                let restoredDraft = ComposerDraft(
                    text: rawText,
                    composeNewTopic: true,
                    workingCopyId: nil,
                    references: savedReferences,
                    attachments: savedAttachments.compactMap(\.persisted),
                    afterRunIds: savedAfterIds,
                    updatedAt: Date().timeIntervalSince1970
                )
                store.saveComposerDraft(
                    restoredDraft,
                    forKey: sourceDraftKey,
                    isChatComposer: false,
                    topicChatKey: chatKey,
                    immediate: true
                )
                if activeDraftKey == sourceDraftKey {
                    replyText = rawText
                    draftAttachments = savedAttachments
                    draftReferences = savedReferences
                    afterRunIds = savedAfterIds
                }
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleQueueAction(run: ArchiveRecord, action: String, steerRunId: String? = nil) {
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                try await store.queueAction(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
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

    private func handleBranchQueuedRunToTopic(run: ArchiveRecord) {
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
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
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    text: run.text ?? "",
                    mode: .newTopic,
                    selection: sel,
                    attachmentIds: run.attachments?.map(\.id),
                    references: run.references,
                    delivery: "queue",
                    afterRunIds: run.afterRunIds,
                    editRunId: run.id,
                    referenceSource: true
                )
                if let newTopicId = receipt.sessionId, !newTopicId.isEmpty {
                    let nextChatId = receipt.chatId ?? targetChatId
                    store.prepareTopicForOpen(
                        deviceId: route.deviceId,
                        chatId: nextChatId,
                        isPrivate: targetIsPrivate,
                        topicId: newTopicId
                    )
                    applyInPlaceTopicSwitch(
                        chatId: nextChatId,
                        isPrivate: targetIsPrivate,
                        topicId: newTopicId
                    )
                }
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleCancelTimeout(requestId: String) {
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        inlineError = nil
        Task {
            do {
                try await store.cancelRequestTimeout(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    requestId: requestId
                )
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func handleAnswer(request: ArchiveRecord, answer: RequestAnswer?, allowRun: Bool) {
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        cancelUnreadStartForExplicitFollow()
        followRequest &+= 1
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                try await store.answerRequest(
                    deviceId: route.deviceId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    request: request,
                    answer: answer,
                    allowRun: allowRun
                )
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    // MARK: - Bound Work Item Lifecycle Ribbon & Casual Promote

    private enum BoundWorkActionStage {
        case planReady
        case review
    }

    private var boundWorkTask: BoardTask? {
        guard let works, !currentTopicId.isEmpty else { return nil }
        let tasks = works.boardTasks(route.deviceId)
        if let taskId = store.sessionRecord(deviceId: route.deviceId, sessionId: currentTopicId)?.taskId,
           !taskId.isEmpty,
           let byTaskId = tasks.first(where: { $0.taskId == taskId }) {
            return byTaskId
        }
        return tasks.first(where: { $0.execution?.sessionId == currentTopicId })
    }

    private func actionableWorkStage(for task: BoardTask) -> BoundWorkActionStage? {
        guard activeTopicRun == nil else { return nil }
        guard task.status != .done, !task.isDecisionClosed, task.status != .closed else { return nil }
        let latestRun = contiguousRuns.last
        if latestRun?.disableWriteTools == true && latestRun?.status == "completed" {
            return .planReady
        }
        if task.status == .review {
            return .review
        }
        return nil
    }

    @ViewBuilder
    private func topicWorkItemRibbon(
        works: WorksStore,
        task: BoardTask,
        stage: BoundWorkActionStage
    ) -> some View {
        let editable = works.canEditWorks(route.deviceId) && works.isOnline(route.deviceId) && agentRecord?.archived != true
        let stageLabel = stage == .planReady
            ? L("方案待确认", "Plan Ready")
            : L("待验收", "Ready for Review")
        let workItemTitle: String = {
            let trimmedTitle = task.title.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmedTitle.isEmpty { return trimmedTitle }
            return task.project.trimmingCharacters(in: .whitespacesAndNewlines)
        }()

        let pill = HStack(spacing: 8) {
            Button {
                Haptics.light()
                inspectingWorkTask = task
            } label: {
                HStack(spacing: 6) {
                    Circle()
                        .fill(LeverTheme.approvalAmber)
                        .frame(width: 7, height: 7)
                    Text(stageLabel)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                    if !workItemTitle.isEmpty {
                        Text("·")
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(workItemTitle)
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            Spacer(minLength: 4)

            if stage == .planReady && editable {
                LiquidGlassProminentButton(
                    title: L("按方案开始执行", "Start Execution"),
                    systemImage: "play.fill",
                    size: .xs,
                    isLoading: isStartingPlanExecution
                ) {
                    startPlanExecution()
                }
                .disabled(isStartingPlanExecution)
            } else if stage == .review && editable {
                LiquidGlassProminentButton(
                    title: L("确认完成", "Approve & Done"),
                    systemImage: "checkmark",
                    size: .xs
                ) {
                    works.setDone(task, true)
                    store.showBanner(L("已确认完成", "Marked done"))
                }
            } else {
                Button {
                    Haptics.light()
                    inspectingWorkTask = task
                } label: {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.leading, 12)
        .padding(.trailing, 7)
        .frame(height: 38)

        Group {
            if #available(iOS 26.0, *) {
                pill.glassEffect(.regular.interactive(), in: Capsule())
            } else {
                pill
                    .background(LeverTheme.surfaceElevated, in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
            }
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 6)
    }

    private func startPlanExecution() {
        guard !isStartingPlanExecution else { return }
        isStartingPlanExecution = true
        inlineError = nil
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        let targetTopicId = currentTopicId
        Task {
            defer { isStartingPlanExecution = false }
            do {
                _ = try await store.sendMessage(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    text: L("方案清晰，按确认的方案开始执行。", "Plan approved. Proceed with executing the plan."),
                    mode: isMainSession ? .main : .topicReply(targetTopicId),
                    delivery: "queue"
                )
                store.showBanner(L("已开始按方案执行", "Execution started"))
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }

    private func promoteCurrentTopicToWorkItem(works: WorksStore) {
        let projectName: String = {
            if let pid = agentRecord?.projectId, !pid.isEmpty,
               let proj = works.projects(on: route.deviceId).first(where: { $0.id == pid }) {
                return proj.name
            }
            return ""
        }()
        let safeTitle = String(topicTitle.prefix(80))
        let originRunId = contiguousRuns.last?.id
        _ = works.createWorkItem(
            route.deviceId,
            title: safeTitle,
            body: "",
            project: projectName,
            priority: "",
            assignee: route.agentId,
            originRunId: originRunId
        )
        let suffix = projectName.isEmpty ? "" : L("（归入「\(projectName)」）", " (in \"\(projectName)\")")
        store.showBanner(L("已转为工作项\(suffix)", "Promoted to work item\(suffix)"))
    }

    private func handleStop(runId: String) {
        handleRunAction(runId: runId, kind: "stop")
    }

    private func handleRunAction(runId: String, kind: String) {
        let targetChatId = currentChatId
        let targetIsPrivate = currentIsPrivate
        cancelUnreadStartForExplicitFollow()
        followRequest &+= 1
        isSending = true
        inlineError = nil
        Task {
            defer { isSending = false }
            do {
                switch kind {
                case "pause":
                    try await store.pauseRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                case "resume":
                    try await store.resumeRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                case "retry":
                    try await store.retryRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                case "resolve_unknown":
                    try await store.resolveUnknownRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                case "finish_waiting":
                    try await store.finishWaitingRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                default:
                    try await store.stopRun(deviceId: route.deviceId, chatId: targetChatId, isPrivate: targetIsPrivate, runId: runId)
                }
            } catch {
                inlineError = error.localizedDescription
            }
        }
    }
}
