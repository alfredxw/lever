import Observation
import SwiftUI

enum NavDestination: Hashable {
    case chat(ChatRoute)
    case topic(TopicRoute)
    case note(NoteRoute)
    case project(ProjectRoute)
    case automationPlan(PlanRoute)
    case automationRun(RunRoute)
    case settings(SettingsDestination)
}

/// Scheme A Home: WeChat-calm monochrome Agent feed with:
/// - Smooth in-place Expand/Collapse Topics animation (ScrollView + LazyVStack, zero UITableView jump)
/// - Global top-right toggle (expanded by default) + per-Agent manual collapse/expand chevron
/// - Dedicated in-place morphing Search entry & authentic 5-kind Desktop avatars
/// - Seamless integration with native iOS Liquid Glass TabView
struct FeedView: View {
    @Bindable var store: LeverStore
    var works: WorksStore? = nil
    var searchPresentation: SearchPresentationState
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    var onOpenPending: ((MasterAttentionFilter) -> Void)? = nil

    @State private var manuallyCollapsedAgentIds: Set<String> = []
    @State private var manuallyExpandedAgentIds: Set<String> = []
    @State private var showHiddenAgents = false
    @State private var isReordering = false
    @State private var swipeCoordinator = SwipeRowCoordinator()
    @State private var headerScrollState = FeedHeaderScrollState()
    @State private var showCreateAgentSheet = false
    @State private var showAdminAccessGuide = false
    @State private var duplicateAgentContext: (deviceId: String, template: ArchiveRecord)? = nil
    @State private var editingProfileTarget: ProfileSheetTarget? = nil
    @State private var reconnectTargetDevice: DeviceInfo? = nil
    @State private var showAttentionSheet = false
    @State private var masterPadTarget: MasterPadTarget? = nil

    private struct ProfileSheetTarget: Identifiable {
        let deviceId: String
        let agentId: String
        var id: String { "\(deviceId):\(agentId)" }
    }

    private struct MasterPadTarget: Identifiable {
        let row: AgentFeedRow
        let masterChatId: String?
        let masterIsPrivate: Bool
        var id: String { row.id }
    }

    private var hasMultipleDevices: Bool {
        store.hostDevices.count > 1
    }

    private var activeDeviceIds: Set<String> {
        let allIds = store.hostDevices.map(\.id)
        if !hasMultipleDevices {
            return Set(allIds)
        }
        return Set(allIds.filter { !store.excludedFeedDeviceIds.contains($0) })
    }

    private var isDeviceFiltered: Bool {
        hasMultipleDevices && activeDeviceIds.count < store.hostDevices.count
    }

    private var activeSelectedDeviceId: String? {
        activeDeviceIds.count == 1 ? activeDeviceIds.first : nil
    }

    private var deviceScopedRows: [AgentFeedRow] {
        guard hasMultipleDevices else { return store.cachedFeedRows }
        let active = activeDeviceIds
        return store.cachedFeedRows.filter { active.contains($0.device.id) }
    }

    private var allRows: [AgentFeedRow] {
        let hidden = Set(store.hiddenAgentKeys)
        return deviceScopedRows.filter { !hidden.contains($0.id) }
    }

    private var hiddenRows: [AgentFeedRow] {
        let hidden = Set(store.hiddenAgentKeys)
        return deviceScopedRows.filter { hidden.contains($0.id) }
    }

    private var displayedUnreadCount: Int {
        allRows.reduce(0) { $0 + $1.unreadSessionCount }
    }

    /// Option A: Hidden agents still surface pending approvals/questions in Attention Inbox
    /// so background agents never stall waiting for user confirmation.
    private var attentionDeviceFilter: Set<String>? {
        if !isDeviceFiltered || activeDeviceIds.isEmpty {
            return nil
        }
        return activeDeviceIds
    }

    private var pendingAttentionRequests: [LeverStore.PendingAttentionRequestItem] {
        store.pendingAttentionRequests(includedDeviceIds: attentionDeviceFilter)
    }

    private var pendingAttentionScripts: [LeverStore.PendingScriptDecisionItem] {
        let all = store.pendingScriptDecisions
        guard let filter = attentionDeviceFilter else { return all }
        return all.filter { filter.contains($0.deviceId) }
    }

    private var totalAttentionCount: Int {
        pendingAttentionRequests.count + pendingAttentionScripts.count
    }

    private var masterAttentionSnapshot: MasterAttentionSnapshot {
        MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: attentionDeviceFilter,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
    }

    private var masterFeedRow: AgentFeedRow? {
        MasterAgentIdentity.findMasterRow(in: allRows)
    }

    private func openMasterAttentionEntry() {
        Haptics.light()
        swipeCoordinator.closeOpenRow()
        if let onOpenPending {
            onOpenPending(.all)
        } else if let master = masterFeedRow {
            openMasterChat(master)
        } else {
            showAttentionSheet = true
        }
    }

    private func unreadCount(forDevice deviceId: String) -> Int {
        let hidden = Set(store.hiddenAgentKeys)
        return store.cachedFeedRows
            .filter { $0.device.id == deviceId && !hidden.contains($0.id) }
            .reduce(0) { $0 + $1.unreadSessionCount }
    }

    private func isAgentTopicsExpanded(_ row: AgentFeedRow) -> Bool {
        guard row.totalVisibleSubRowCount > 0 else { return false }
        if store.homeTopicsExpanded {
            return !manuallyCollapsedAgentIds.contains(row.id)
        } else {
            return manuallyExpandedAgentIds.contains(row.id)
        }
    }

    private func toggleAgentTopics(_ row: AgentFeedRow) {
        Haptics.light()
        withAnimation(.spring(response: 0.32, dampingFraction: 0.86)) {
            if store.homeTopicsExpanded {
                if manuallyCollapsedAgentIds.contains(row.id) {
                    manuallyCollapsedAgentIds.remove(row.id)
                } else {
                    manuallyCollapsedAgentIds.insert(row.id)
                }
            } else {
                if manuallyExpandedAgentIds.contains(row.id) {
                    manuallyExpandedAgentIds.remove(row.id)
                } else {
                    manuallyExpandedAgentIds.insert(row.id)
                }
            }
        }
    }

    var body: some View {
        let (rows, hiddenList): ([AgentFeedRow], [AgentFeedRow]) = {
            let scoped = deviceScopedRows
            let hiddenSet = Set(store.hiddenAgentKeys)
            var visible: [AgentFeedRow] = []
            var hidden: [AgentFeedRow] = []
            visible.reserveCapacity(scoped.count)
            for row in scoped {
                if hiddenSet.contains(row.id) {
                    hidden.append(row)
                } else {
                    visible.append(row)
                }
            }
            return (visible, hidden)
        }()
        let unreadTotal = rows.reduce(0) { $0 + $1.unreadSessionCount }
        let pinnedSet = Set(store.pinnedAgentKeys)
        let canReorderRows = rows.count >= 2
        let lastRowId = rows.last?.id
        let showDeviceBadge = hasMultipleDevices && activeDeviceIds.count != 1
        let isManualSort = store.agentSortPreference == .manual
        let activeMasterRowId = MasterAgentIdentity.findMasterRow(in: rows)?.id
        Group {
            if isReordering {
                AgentReorderListView(
                    store: store,
                    rows: rows,
                    showDeviceBadge: showDeviceBadge,
                    onMove: { from, to in
                        Haptics.light()
                        store.moveAgents(
                            visibleIds: rows.map(\.id),
                            fromOffsets: from,
                            toOffset: to
                        )
                    }
                )
                .floatingTopBar {
                    reorderHeader
                }
                .modifier(SoftBottomScrollEdgeModifier())
            } else {
                ScrollView {
                    LazyVStack(spacing: 0) {
                        FeedInlineSearchBar(
                            searchPresentation: searchPresentation,
                            scrollState: headerScrollState,
                            onOpenSearch: openInlineSearch
                        )

                        if !store.pendingCloudEndorsementDevices.isEmpty {
                            DeviceEndorsementBannerView(
                                devices: store.pendingCloudEndorsementDevices,
                                onTap: {
                                    Haptics.light()
                                    store.openDeviceEndorsementSheet()
                                }
                            )
                        }

                        if rows.isEmpty {
                            emptyFeedView(hasHiddenRows: !hiddenList.isEmpty)
                                .padding(.top, 72)
                                .padding(.horizontal, 24)
                        } else {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)

                            ForEach(rows) { row in
                                let isMasterRow = row.id == activeMasterRowId
                                let expanded = isMasterRow ? false : isAgentTopicsExpanded(row)
                                let masterCanonicalChat: (chatId: String, isPrivate: Bool)? = isMasterRow
                                    ? MasterPadProjector.resolveCanonicalMasterChat(
                                        store: store,
                                        deviceId: row.device.id,
                                        agentId: row.agentId,
                                        fallbackChatId: row.latestChat?.id,
                                        fallbackIsPrivate: row.isPrivate
                                    )
                                    : nil
                                let masterPad: MasterPadSummary? = isMasterRow
                                    ? MasterPadProjector.project(
                                        store: store,
                                        deviceId: row.device.id,
                                        agentId: row.agentId,
                                        masterChatId: masterCanonicalChat?.chatId,
                                        masterIsPrivate: masterCanonicalChat?.isPrivate ?? row.isPrivate
                                    )
                                    : nil
                                AgentWeChatGroupView(
                                    store: store,
                                    works: works,
                                    row: row,
                                    isMasterRow: isMasterRow,
                                    masterPadSummary: masterPad,
                                    isPinned: pinnedSet.contains(row.id),
                                    isManualSort: isManualSort,
                                    canReorder: canReorderRows,
                                    isTopicsExpanded: expanded,
                                    showDeviceBadge: showDeviceBadge,
                                    swipeCoordinator: swipeCoordinator,
                                    onOpenChat: {
                                        swipeCoordinator.closeOpenRow()
                                        if isMasterRow {
                                            openMasterChat(row)
                                        } else {
                                            openAgent(row, topicId: nil)
                                        }
                                    },
                                    onOpenMasterPad: {
                                        swipeCoordinator.closeOpenRow()
                                        masterPadTarget = MasterPadTarget(
                                            row: row,
                                            masterChatId: masterCanonicalChat?.chatId,
                                            masterIsPrivate: masterCanonicalChat?.isPrivate ?? row.isPrivate
                                        )
                                    },
                                    onOpenMainChat: { mainCue in
                                        swipeCoordinator.closeOpenRow()
                                        openAgent(
                                            row,
                                            topicId: mainCue.id,
                                            chatIdOverride: mainCue.chatId,
                                            isPrivateOverride: mainCue.isPrivate
                                        )
                                    },
                                    onOpenTopic: { cue in
                                        swipeCoordinator.closeOpenRow()
                                        openAgent(
                                            row,
                                            topicId: cue.id,
                                            chatIdOverride: cue.chatId,
                                            isPrivateOverride: cue.isPrivate
                                        )
                                    },
                                    onOpenAutomationPlan: onOpenAutomationPlan,
                                    onToggleTopics: {
                                        swipeCoordinator.closeOpenRow()
                                        toggleAgentTopics(row)
                                    },
                                    onClearCompleted: {
                                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                                            store.clearAgentCompleted(row)
                                        }
                                    },
                                    onStartReorder: {
                                        enterReorderMode()
                                    },
                                    onOpenProfile: {
                                        swipeCoordinator.closeOpenRow()
                                        editingProfileTarget = ProfileSheetTarget(deviceId: row.device.id, agentId: row.agentId)
                                    },
                                    onDuplicateAgent: {
                                        swipeCoordinator.closeOpenRow()
                                        if let tpl = store.agentRecord(deviceId: row.device.id, agentId: row.agentId) {
                                            duplicateAgentContext = (row.device.id, tpl)
                                            showCreateAgentSheet = true
                                        }
                                    }
                                )

                                if row.id != lastRowId {
                                    Rectangle()
                                        .fill(LeverTheme.hairline)
                                        .frame(height: 0.5)
                                        .padding(.leading, 76)
                                        .background(LeverTheme.surface)
                                }
                            }

                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                        }

                        if !hiddenList.isEmpty {
                            hiddenAgentsSection(rows: hiddenList, showDeviceBadge: showDeviceBadge)
                                .padding(.top, rows.isEmpty ? 20 : 14)
                                .padding(.horizontal, 16)
                        }
                    }
                    .padding(.bottom, 20)
                }
                .background(LeverTheme.canvas)
                .onScrollGeometryChange(for: CGFloat.self) { geo in
                    guard geo.contentSize.height > geo.containerSize.height + 16 else { return 0 }
                    let scrollY = geo.contentOffset.y + geo.contentInsets.top
                    return min(44, max(0, scrollY))
                } action: { _, clampedScrollY in
                    headerScrollState.update(scrollY: clampedScrollY)
                }
                .onScrollPhaseChange { _, newPhase in
                    if newPhase == .interacting {
                        swipeCoordinator.closeOpenRow()
                    }
                }
                .refreshable {
                    swipeCoordinator.closeOpenRow()
                    await store.refreshAll(silent: false, forceReconnect: true)
                }
                .floatingTopBar {
                    feedHeader(displayedUnreadCount: unreadTotal)
                }
                .modifier(SoftBottomScrollEdgeModifier())
            }
        }
        .onChange(of: rows.count) { _, count in
            if isReordering && count < 2 {
                isReordering = false
            }
        }
        .task(id: activeMasterRowId) {
            if activeMasterRowId != nil {
                store.refreshMasterChatDelegationsIfNeeded()
            }
        }
        .sheet(item: $masterPadTarget) { target in
            MasterPadSheetView(
                store: store,
                deviceId: target.row.device.id,
                agentId: target.row.agentId,
                masterChatId: target.masterChatId,
                masterIsPrivate: target.masterIsPrivate,
                showOpenMasterChatAction: true,
                onOpenMasterChat: {
                    openMasterChat(target.row)
                },
                onOpenTopic: { topicRoute in
                    onOpenTopic(topicRoute)
                },
                onOpenProfile: {
                    editingProfileTarget = ProfileSheetTarget(
                        deviceId: target.row.device.id,
                        agentId: target.row.agentId
                    )
                },
                onOpenFullConversation: { chatRoute in
                    if let tid = chatRoute.initialTopicId, let cid = chatRoute.chatId, !tid.isEmpty {
                        onOpenTopic(TopicRoute(
                            deviceId: chatRoute.deviceId,
                            agentId: chatRoute.agentId,
                            chatId: cid,
                            isPrivate: chatRoute.isPrivate,
                            topicId: tid
                        ))
                    } else {
                        onOpenChat(chatRoute)
                    }
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: $showCreateAgentSheet, onDismiss: {
            duplicateAgentContext = nil
        }) {
            CreateAgentSheetView(
                store: store,
                initialDeviceId: duplicateAgentContext?.deviceId ?? activeSelectedDeviceId,
                initialTemplate: duplicateAgentContext?.template
            )
        }
        .sheet(isPresented: $showAdminAccessGuide) {
            AdminAccessGuideSheet(store: store)
        }
        .sheet(item: $editingProfileTarget) { target in
            AgentProfileSheetView(
                store: store,
                deviceId: target.deviceId,
                agentId: target.agentId,
                onDuplicateRequested: { tpl in
                    duplicateAgentContext = (target.deviceId, tpl)
                    showCreateAgentSheet = true
                }
            )
        }
        .sheet(item: $reconnectTargetDevice) { device in
            DirectReconnectSheet(store: store, device: device)
        }
        .sheet(isPresented: $showAttentionSheet) {
            FeedAttentionSheet(
                store: store,
                includedDeviceIds: attentionDeviceFilter,
                onOpenChat: { route in
                    showAttentionSheet = false
                    onOpenChat(route)
                },
                onOpenTopic: { route in
                    showAttentionSheet = false
                    onOpenTopic(route)
                }
            )
        }
    }

    private func triggerCreateAgent() {
        Haptics.light()
        swipeCoordinator.closeOpenRow()
        duplicateAgentContext = nil
        if store.adminManageableDevices.isEmpty {
            showAdminAccessGuide = true
        } else {
            showCreateAgentSheet = true
        }
    }

    private func enterReorderMode() {
        guard allRows.count >= 2 else { return }
        Haptics.light()
        swipeCoordinator.closeOpenRow()
        headerScrollState.reset()
        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
            isReordering = true
        }
    }

    private func openInlineSearch() {
        Haptics.light()
        swipeCoordinator.closeOpenRow()
        searchPresentation.open(
            initialDeviceId: activeSelectedDeviceId,
            origin: .inlineBar,
            travel: headerScrollState.currentInlineTravel
        )
    }

    private func openCollapsedHeaderSearch() {
        Haptics.light()
        swipeCoordinator.closeOpenRow()
        searchPresentation.open(
            initialDeviceId: activeSelectedDeviceId,
            origin: .headerButton,
            travel: 0
        )
    }

    // MARK: - Top Header (Title + Expand/Collapse Topics Toggle + Collapsible Search Entry)

    private func feedHeader(displayedUnreadCount: Int) -> some View {
        FeedSearchHeaderContainer(
            searchPresentation: searchPresentation,
            scrollState: headerScrollState
        ) {
            HStack(alignment: .center, spacing: 6) {
                Text(L("聊天", "Chats"))
                    .font(.system(size: 27, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .fixedSize()

                FeedConnectionDotPillView(
                    store: store,
                    hasMultipleDevices: hasMultipleDevices,
                    isDeviceFiltered: isDeviceFiltered,
                    activeDeviceIds: activeDeviceIds,
                    activeSelectedDeviceId: activeSelectedDeviceId,
                    onReconnect: { dev in
                        reconnectTargetDevice = dev
                    }
                )
                .layoutPriority(-1)

                Spacer(minLength: 4)

                FeedHeaderActionsView(
                    scrollState: headerScrollState,
                    displayedUnreadCount: displayedUnreadCount,
                    topicsExpanded: store.homeTopicsExpanded,
                    onOpenSearch: openCollapsedHeaderSearch,
                    onMarkAllRead: {
                        swipeCoordinator.closeOpenRow()
                        store.markAllRead(includedDeviceIds: isDeviceFiltered ? activeDeviceIds : nil)
                    },
                    onToggleTopics: {
                        Haptics.light()
                        swipeCoordinator.closeOpenRow()
                        withAnimation(.spring(response: 0.34, dampingFraction: 0.86)) {
                            store.homeTopicsExpanded.toggle()
                            manuallyCollapsedAgentIds.removeAll()
                            manuallyExpandedAgentIds.removeAll()
                        }
                    },
                    onCreateAgent: triggerCreateAgent,
                    deviceFilterMenu: {
                        deviceMenu
                    }
                )
            }
        }
    }

    @ViewBuilder
    private func feedHeaderAttentionPill(snapshot: MasterAttentionSnapshot) -> some View {
        let fg = snapshot.hasBlockers ? LeverTheme.approvalAmber : LeverTheme.inkPrimary
        let content = HStack(spacing: 5) {
            if snapshot.hasBlockers {
                Circle()
                    .fill(LeverTheme.approvalAmberDot)
                    .frame(width: 6, height: 6)
            }
            Text(L("\(snapshot.totalCount) 待处理", "\(snapshot.totalCount) pending"))
                .font(.system(size: 12, weight: .semibold).monospacedDigit())
                .foregroundStyle(fg)
        }
        .padding(.horizontal, 10)
        .frame(height: 27)
        .contentShape(Capsule())

        Button(action: openMasterAttentionEntry) {
            if #available(iOS 26.0, *) {
                content
                    .glassEffect(.regular.interactive(), in: Capsule())
                    .overlay(
                        Capsule()
                            .strokeBorder(
                                snapshot.hasBlockers ? LeverTheme.approvalAmber.opacity(0.35) : Color.clear,
                                lineWidth: 0.75
                            )
                    )
            } else {
                content
                    .background(
                        snapshot.hasBlockers ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset,
                        in: Capsule()
                    )
                    .overlay(
                        Capsule()
                            .strokeBorder(
                                snapshot.hasBlockers ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairline,
                                lineWidth: 0.75
                            )
                    )
            }
        }
        .buttonStyle(.plain)
        .accessibilityLabel(L("\(snapshot.totalCount) 项待处理，点此进入 Master 处理", "\(snapshot.totalCount) pending items, open Master"))
    }

    @ViewBuilder
    private var deviceMenu: some View {
        if hasMultipleDevices {
            FeedMultiDeviceMenu(
                store: store,
                hosts: store.hostDevices,
                legacySize: 32,
                unreadCount: { unreadCount(forDevice: $0) },
                onSelect: { swipeCoordinator.closeOpenRow() }
            )
        }
    }

    private var reorderHeader: some View {
        VStack(spacing: 10) {
            HStack(alignment: .center, spacing: 8) {
                Text(L("调整顺序", "Reorder"))
                    .font(.system(size: 24, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .fixedSize()

                Text(L("拖动右侧手柄", "Drag handles"))
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3.5)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(Capsule())

                Spacer(minLength: 4)

                reorderHeaderActions
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 10)
    }

    @ViewBuilder
    private var reorderHeaderActions: some View {
        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    deviceMenu

                    resetOrderMenu {
                        Image(systemName: "arrow.counterclockwise")
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 36, height: 36)
                            .contentShape(Circle())
                            .glassEffect(.regular.interactive(), in: Circle())
                    }

                    Button {
                        Haptics.light()
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            isReordering = false
                        }
                    } label: {
                        Text(L("完成", "Done"))
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.surface)
                            .padding(.horizontal, 14)
                            .frame(height: 36)
                            .contentShape(Capsule())
                            .glassEffect(.regular.tint(LeverTheme.inkPrimary).interactive(), in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
        } else {
            HStack(spacing: 8) {
                deviceMenu

                resetOrderMenu {
                    Image(systemName: "arrow.counterclockwise")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 32, height: 32)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Circle())
                }

                Button {
                    Haptics.light()
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                        isReordering = false
                    }
                } label: {
                    Text(L("完成", "Done"))
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(LeverTheme.surface)
                        .padding(.horizontal, 13)
                        .frame(height: 32)
                        .background(LeverTheme.inkPrimary)
                        .clipShape(Capsule())
                }
                .buttonStyle(.plain)
            }
        }
    }

    private func resetOrderMenu<LabelView: View>(@ViewBuilder label: () -> LabelView) -> some View {
        Menu {
            Button {
                store.resetManualAgentOrder(using: .recent)
            } label: {
                Label(L("按最近活跃重排", "Sort by Recent Activity"), systemImage: "clock")
            }
            Button {
                store.resetManualAgentOrder(using: .name)
            } label: {
                Label(L("按名称重排", "Sort by Name"), systemImage: "textformat.abc")
            }
        } label: {
            label()
        }
        .accessibilityLabel(L("重置顺序", "Reset order"))
    }

    private func emptyFeedView(hasHiddenRows: Bool) -> some View {
        let selectedHost = activeSelectedDeviceId.flatMap { id in store.hostDevices.first { $0.id == id } }
        let noDevicesSelected = hasMultipleDevices && activeDeviceIds.isEmpty
        let allHidden = !noDevicesSelected && hasHiddenRows
        return VStack(spacing: 10) {
            Image(systemName: noDevicesSelected ? "laptopcomputer.slash" : (allHidden ? "eye.slash" : "message"))
                .font(.system(size: 32, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(
                noDevicesSelected
                    ? L("未选择任何设备", "No devices selected")
                    : allHidden
                        ? L("当前范围的 Agent 均已隐藏", "All agents in this view are hidden")
                        : (selectedHost.map { L("「\($0.name)」暂无已开放的 Agent 对话", "No shared Agent chats on \"\($0.name)\"") } ?? L("暂无已开放的 Agent 对话", "No shared Agent chats yet"))
            )
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(
                noDevicesSelected
                    ? L("在右上角设备筛选中勾选需要显示的设备", "Select one or more devices in the top-right device filter")
                    : allHidden
                        ? L("隐藏仅影响当前设备列表；审批提醒仍会正常送达", "Hiding only affects this device; pending approvals still notify you")
                        : L("在电脑端开放 Agent，或直接在移动端新建第一个 Agent", "Share an Agent on Desktop, or create your first Agent here")
            )
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)

            if noDevicesSelected {
                Button(L("查看全部设备", "Show All Devices")) {
                    Haptics.light()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        store.selectAllFeedDevices()
                    }
                }
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.surface)
                .padding(.horizontal, 18)
                .frame(height: 36)
                .background(Capsule().fill(LeverTheme.inkPrimary))
                .buttonStyle(.plain)
                .padding(.top, 4)
            } else if allHidden {
                Button(L("全部恢复显示", "Show All Hidden")) {
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        store.unhideAgents(hiddenRows.map(\.id))
                    }
                }
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.surface)
                .padding(.horizontal, 18)
                .frame(height: 36)
                .background(Capsule().fill(LeverTheme.inkPrimary))
                .buttonStyle(.plain)
                .padding(.top, 4)
            } else {
                Button(action: triggerCreateAgent) {
                    HStack(spacing: 6) {
                        Image(systemName: "plus")
                            .font(.system(size: 13, weight: .semibold))
                        Text(L("新建 Agent", "Create Agent"))
                            .font(.system(size: 14, weight: .semibold))
                    }
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 18)
                    .frame(height: 38)
                    .background(Capsule().fill(LeverTheme.inkPrimary))
                }
                .buttonStyle(.plain)
                .padding(.top, 4)
                if isDeviceFiltered {
                    Button(L("查看全部设备", "Show All Devices")) {
                        Haptics.light()
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            store.selectAllFeedDevices()
                        }
                    }
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 7)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .buttonStyle(.plain)
                    .padding(.top, 4)
                }
            }
        }
        .frame(maxWidth: .infinity)
    }

    private func hiddenAgentsSection(rows: [AgentFeedRow], showDeviceBadge: Bool) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 8) {
                Button {
                    Haptics.light()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                        showHiddenAgents.toggle()
                    }
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: showHiddenAgents ? "chevron.down" : "chevron.right")
                            .font(.system(size: 11, weight: .semibold))
                        Image(systemName: "eye.slash")
                            .font(.system(size: 11.5, weight: .medium))
                        Text(L("已隐藏 (\(rows.count))", "Hidden (\(rows.count))"))
                            .font(.system(size: 12.5, weight: .medium))
                    }
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(.vertical, 4)
                }
                .buttonStyle(.plain)

                Spacer()

                if showHiddenAgents {
                    Button(L("全部恢复", "Restore All")) {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                            store.unhideAgents(rows.map(\.id))
                            showHiddenAgents = false
                        }
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .buttonStyle(.plain)
                }
            }

            if showHiddenAgents {
                VStack(spacing: 0) {
                    ForEach(Array(rows.enumerated()), id: \.element.id) { idx, row in
                        HStack(spacing: 10) {
                            AgentAvatarView(
                                name: row.name,
                                avatar: row.avatar,
                                avatarSpec: row.avatarSpec,
                                deviceId: row.device.id,
                                store: store,
                                seed: row.id,
                                size: 30
                            )
                            VStack(alignment: .leading, spacing: 2) {
                                Text(row.name)
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                                if showDeviceBadge {
                                    Text(row.device.name)
                                        .font(.system(size: 11))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            }
                            Spacer(minLength: 8)
                            Button(L("显示", "Show")) {
                                withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                                    store.unhideAgent(row.id)
                                }
                            }
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                            .buttonStyle(.plain)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)

                        if idx < rows.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 52)
                        }
                    }
                }
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
            }
        }
    }

    // MARK: - Navigation Helpers

    private func openMasterChat(_ row: AgentFeedRow) {
        Haptics.light()
        dismissKeyboard()
        let target = store.defaultSendChat(deviceId: row.device.id, agentId: row.agentId)
        onOpenChat(ChatRoute(
            deviceId: row.device.id,
            agentId: row.agentId,
            chatId: target?.chatId,
            isPrivate: target?.isPrivate ?? false,
            initialTopicId: nil
        ))
    }

    private func openAgent(
        _ row: AgentFeedRow,
        topicId: String?,
        chatIdOverride: String? = nil,
        isPrivateOverride: Bool? = nil
    ) {
        Haptics.light()
        dismissKeyboard()
        let chatId = chatIdOverride ?? row.latestChat?.id
        let isPrivate = isPrivateOverride ?? row.isPrivate
        if let topicId, let chatId {
            onOpenTopic(TopicRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: chatId,
                isPrivate: isPrivate,
                topicId: topicId
            ))
        } else if let chatIdOverride {
            onOpenChat(ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: chatIdOverride,
                isPrivate: isPrivate,
                initialTopicId: nil
            ))
        } else {
            let target = store.defaultSendChat(deviceId: row.device.id, agentId: row.agentId)
            onOpenChat(ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: target?.chatId,
                isPrivate: target?.isPrivate ?? false,
                initialTopicId: nil
            ))
        }
    }
}

/// Isolates scroll-driven search bar collapse observation to the search pill and top header actions
/// so `FeedView`'s Agent list and `SwipeableAgentRow` views never re-evaluate while scrolling at 120Hz.
@Observable
@MainActor
private final class FeedHeaderScrollState {
    var isSearchCollapsed = false
    var inlineCollapseProgress: CGFloat = 0

    @ObservationIgnored var lastScrollY: CGFloat = 0
    @ObservationIgnored var headerHeight: CGFloat = 54

    private let collapseThreshold: CGFloat = 24
    private let expandThreshold: CGFloat = 10
    private let collapseSpan: CGFloat = 32

    var currentInlineTravel: CGFloat {
        max(0, headerHeight - 8 - lastScrollY)
    }

    func update(scrollY: CGFloat) {
        let clamped = max(0, scrollY)
        lastScrollY = clamped

        let nextProgress = min(1, clamped / collapseSpan)
        if abs(inlineCollapseProgress - nextProgress) > 0.005 {
            inlineCollapseProgress = nextProgress
        }

        if !isSearchCollapsed && clamped >= collapseThreshold {
            withAnimation(.spring(response: 0.30, dampingFraction: 0.85)) {
                isSearchCollapsed = true
            }
        } else if isSearchCollapsed && clamped <= expandThreshold {
            withAnimation(.spring(response: 0.30, dampingFraction: 0.85)) {
                isSearchCollapsed = false
            }
        }
    }

    func reset() {
        lastScrollY = 0
        inlineCollapseProgress = 0
        isSearchCollapsed = false
    }
}

/// Scrollable full-width search bar at the top of the Chat feed that smoothly folds upward
/// into the compact top-bar magnifying glass button as the user scrolls down.
private struct FeedInlineSearchBar: View {
    var searchPresentation: SearchPresentationState
    var scrollState: FeedHeaderScrollState
    let onOpenSearch: () -> Void

    var body: some View {
        let progress = scrollState.inlineCollapseProgress
        let hiddenForOverlay = searchPresentation.isMounted && searchPresentation.origin == .inlineBar

        Button(action: onOpenSearch) {
            searchTriggerPill
        }
        .buttonStyle(.plain)
        .scaleEffect(x: 1 - 0.04 * progress, y: 1 - 0.08 * progress, anchor: .topTrailing)
        .opacity(hiddenForOverlay ? 0 : Double(1 - progress))
        .allowsHitTesting(!hiddenForOverlay && progress < 0.75)
        .accessibilityLabel(L("搜索 Agent、对话、话题或消息", "Search Agents, chats, topics, or messages"))
        .padding(.horizontal, 16)
        .padding(.bottom, 10)
    }

    @ViewBuilder
    private var searchTriggerPill: some View {
        let content = HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(L("搜索 Agent、对话、话题或消息", "Search Agents, chats, topics, or messages"))
                .font(.system(size: 15))
                .foregroundStyle(LeverTheme.inkTertiary)
                .lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .frame(height: 40)
        .contentShape(Capsule())

        if #available(iOS 26.0, *) {
            content.glassEffect(.regular.interactive(), in: Capsule())
        } else {
            content.background(LeverTheme.surfaceInset, in: Capsule())
        }
    }
}

/// Top-right action cluster in `FeedView` that seamlessly morphs a circular search button into
/// the floating header when the inline search bar collapses on downward scroll.
private struct FeedHeaderActionsView<DeviceFilter: View>: View {
    var scrollState: FeedHeaderScrollState
    let displayedUnreadCount: Int
    let topicsExpanded: Bool
    let onOpenSearch: () -> Void
    let onMarkAllRead: () -> Void
    let onToggleTopics: () -> Void
    let onCreateAgent: () -> Void
    @ViewBuilder let deviceFilterMenu: () -> DeviceFilter

    @Namespace private var headerGlassNamespace

    var body: some View {
        let isSearchCollapsed = scrollState.isSearchCollapsed

        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    if isSearchCollapsed {
                        Button(action: onOpenSearch) {
                            Image(systemName: "magnifyingglass")
                                .font(.system(size: 14.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 36, height: 36)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .glassEffect(.regular.interactive(), in: Circle())
                        .glassEffectID("feedCollapsedSearch", in: headerGlassNamespace)
                        .glassEffectTransition(.matchedGeometry)
                        .accessibilityLabel(L("搜索 Agent、对话、话题或消息", "Search Agents, chats, topics, or messages"))
                    }

                    if displayedUnreadCount > 0 {
                        Button(action: onMarkAllRead) {
                            Image(systemName: "checkmark")
                                .font(.system(size: 14, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 36, height: 36)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .glassEffect(.regular.interactive(), in: Circle())
                        .glassEffectID("feedMarkAllRead", in: headerGlassNamespace)
                        .accessibilityLabel(L("全部标为已读", "Mark all read"))
                    }

                    deviceFilterMenu()

                    Button(action: onToggleTopics) {
                        Image(systemName: topicsExpanded ? "list.bullet.indent" : "list.bullet")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 36, height: 36)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .glassEffect(.regular.interactive(), in: Circle())
                    .glassEffectID("feedTopicsToggle", in: headerGlassNamespace)
                    .accessibilityLabel(topicsExpanded ? L("收起子话题列表", "Collapse topics") : L("展开子话题列表", "Expand topics"))

                    Button(action: onCreateAgent) {
                        Image(systemName: "plus")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 36, height: 36)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .glassEffect(.regular.interactive(), in: Circle())
                    .glassEffectID("feedCreateAgent", in: headerGlassNamespace)
                    .accessibilityLabel(L("新建 Agent", "Create Agent"))
                }
            }
        } else {
            HStack(spacing: 6) {
                if isSearchCollapsed {
                    Button(action: onOpenSearch) {
                        Image(systemName: "magnifyingglass")
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 32, height: 32)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .transition(.scale(scale: 0.85).combined(with: .opacity))
                    .accessibilityLabel(L("搜索 Agent、对话、话题或消息", "Search Agents, chats, topics, or messages"))
                }

                if displayedUnreadCount > 0 {
                    Button(action: onMarkAllRead) {
                        Image(systemName: "checkmark")
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 32, height: 32)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("全部标为已读", "Mark all read"))
                }

                deviceFilterMenu()

                Button(action: onToggleTopics) {
                    Image(systemName: topicsExpanded ? "list.bullet.indent" : "list.bullet")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(topicsExpanded ? LeverTheme.surface : LeverTheme.inkSecondary)
                        .frame(width: 32, height: 32)
                        .background(topicsExpanded ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                        .clipShape(Circle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(topicsExpanded ? L("收起子话题列表", "Collapse topics") : L("展开子话题列表", "Expand topics"))

                Button(action: onCreateAgent) {
                    Image(systemName: "plus")
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .frame(width: 32, height: 32)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Circle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("新建 Agent", "Create Agent"))
            }
        }
    }
}

/// Isolates Search open/close animation observation to the header chrome only so `FeedView`'s
/// Agent list and `SwipeableAgentRow` views never re-evaluate during Search transitions.
private struct FeedSearchHeaderContainer<TitleRow: View>: View {
    var searchPresentation: SearchPresentationState
    var scrollState: FeedHeaderScrollState
    @ViewBuilder let titleRow: () -> TitleRow

    var body: some View {
        let isExpanded = searchPresentation.isExpanded

        titleRow()
            .opacity(isExpanded ? 0 : 1)
            .offset(y: isExpanded ? -10 : 0)
            .animation(
                isExpanded ? .easeOut(duration: 0.14) : .easeIn(duration: 0.22),
                value: isExpanded
            )
            .padding(.horizontal, 16)
            .padding(.top, 8)
            .padding(.bottom, 10)
            .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                if height > 10, abs(scrollState.headerHeight - height) > 0.5 {
                    scrollState.headerHeight = height
                }
            }
    }
}

struct FeedMultiDeviceMenu: View {
    @Bindable var store: LeverStore
    let hosts: [DeviceInfo]
    var size: CGFloat = 36
    var legacySize: CGFloat? = nil
    var unreadCount: (String) -> Int = { _ in 0 }
    var onSelect: () -> Void = {}

    var body: some View {
        let activeCount = hosts.filter { store.isFeedDeviceIncluded($0.id) }.count
        let isFiltered = activeCount < hosts.count
        let allLabel = L("全部设备", "All Devices")
        Menu {
            Button {
                onSelect()
                store.selectAllFeedDevices()
            } label: {
                if !isFiltered {
                    Label(allLabel, systemImage: "checkmark")
                } else {
                    Text(allLabel)
                }
            }
            Divider()
            ForEach(hosts) { host in
                let included = store.isFeedDeviceIncluded(host.id)
                let count = unreadCount(host.id)
                let status = host.online ? "" : L(" · 离线", " · Offline")
                let unread = count > 0 ? L(" · \(count) 未读", " · \(count) unread") : ""
                let title = (host.name.isEmpty ? host.id : host.name) + status + unread
                Button {
                    onSelect()
                    store.toggleFeedDevice(host.id)
                } label: {
                    if included {
                        Label(title, systemImage: "checkmark")
                    } else {
                        Text(title)
                    }
                }
            }
        } label: {
            LiquidGlassDeviceFilterLabel(
                isFiltered: isFiltered,
                size: size,
                legacySize: legacySize
            )
        }
        .accessibilityLabel(L("按设备筛选", "Filter by Device"))
        .accessibilityValue(isFiltered ? "\(activeCount)/\(hosts.count)" : allLabel)
    }
}

struct DeviceFilterStrip: View {
    let hosts: [DeviceInfo]
    @Binding var selectedDeviceId: String?
    var unreadCount: (String) -> Int = { _ in 0 }
    var onSelect: () -> Void = {}

    @Namespace private var pillNamespace

    private var activeSelectedDeviceId: String? {
        guard let id = selectedDeviceId,
              hosts.contains(where: { $0.id == id }) else {
            return nil
        }
        return id
    }

    var body: some View {
        let strip = ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 4) {
                tab(id: nil, title: L("全部", "All"), online: nil, unread: 0)
                ForEach(hosts) { host in
                    tab(
                        id: host.id,
                        title: host.name,
                        online: host.online,
                        unread: unreadCount(host.id)
                    )
                }
            }
            .padding(3)
        }
        .clipShape(Capsule())

        if #available(iOS 26.0, *) {
            strip.glassEffect(.regular, in: Capsule())
        } else {
            strip
                .background(LeverTheme.surfaceInset, in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
        }
    }

    private func tab(
        id: String?,
        title: String,
        online: Bool?,
        unread: Int
    ) -> some View {
        let selected = activeSelectedDeviceId == id
        return Button {
            guard activeSelectedDeviceId != id else { return }
            Haptics.light()
            onSelect()
            withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                selectedDeviceId = id
            }
        } label: {
            HStack(spacing: 5) {
                if let online {
                    Circle()
                        .fill(online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary.opacity(0.5))
                        .frame(width: 5.5, height: 5.5)
                }

                Text(title)
                    .font(.system(size: 13.5, weight: selected ? .semibold : .medium))
                    .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                    .lineLimit(1)

                if unread > 0 {
                    Text(unread > 99 ? "99+" : "\(unread)")
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .foregroundStyle(selected ? LeverTheme.surface : LeverTheme.inkSecondary)
                        .padding(.horizontal, unread > 9 ? 5.5 : 0)
                        .frame(minWidth: 18, minHeight: 18)
                        .background(
                            selected ? LeverTheme.inkPrimary : LeverTheme.surfacePill,
                            in: Capsule()
                        )
                }
            }
            .padding(.horizontal, 12)
            .frame(height: 31)
            .background {
                if selected {
                    Capsule()
                        .fill(LeverTheme.segmentedThumb)
                        .overlay(
                            Capsule()
                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                        )
                        .shadow(color: Color.black.opacity(0.06), radius: 3, x: 0, y: 1)
                        .matchedGeometryEffect(id: "deviceFilterPill", in: pillNamespace)
                }
            }
            .contentShape(Capsule())
        }
        .buttonStyle(.plain)
    }
}

// MARK: - Scheme A Agent Row + Smooth In-Place Collapsible Sub-Topics

private struct AgentWeChatGroupView: View {
    let store: LeverStore
    var works: WorksStore? = nil
    let row: AgentFeedRow
    var isMasterRow: Bool = false
    var masterPadSummary: MasterPadSummary? = nil
    let isPinned: Bool
    let isManualSort: Bool
    let canReorder: Bool
    let isTopicsExpanded: Bool
    let showDeviceBadge: Bool
    let swipeCoordinator: SwipeRowCoordinator
    let onOpenChat: () -> Void
    var onOpenMasterPad: (() -> Void)? = nil
    let onOpenMainChat: (ActiveMainSessionCue) -> Void
    let onOpenTopic: (ActiveTopicCue) -> Void
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    let onToggleTopics: () -> Void
    let onClearCompleted: () -> Void
    let onStartReorder: () -> Void
    let onOpenProfile: () -> Void
    let onDuplicateAgent: () -> Void

    private var leadingSwipeActions: [SwipeActionItem] {
        var actions: [SwipeActionItem] = []
        if row.unreadSessionCount > 0 {
            actions.append(
                SwipeActionItem(
                    id: "read",
                    title: L("已读", "Read"),
                    systemImage: "checkmark.circle.fill",
                    background: LeverTheme.surfacePill,
                    foreground: LeverTheme.inkPrimary,
                    action: { store.markAgentRead(row) }
                )
            )
        }
        if isManualSort {
            actions.append(
                SwipeActionItem(
                    id: "move-top",
                    title: L("移到顶部", "Move Top"),
                    systemImage: "arrow.up.to.line",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    action: {
                        withAnimation(.spring(response: 0.32, dampingFraction: 0.86)) {
                            store.moveAgentToTop(row.id)
                        }
                    }
                )
            )
        } else {
            actions.append(
                SwipeActionItem(
                    id: "pin",
                    title: isPinned ? L("取消置顶", "Unpin") : L("置顶", "Pin"),
                    systemImage: isPinned ? "pin.slash.fill" : "pin.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    action: {
                        withAnimation(.spring(response: 0.32, dampingFraction: 0.86)) {
                            store.togglePin(row.id)
                        }
                    }
                )
            )
        }
        return actions
    }

    private func isBusySubRowStatus(_ status: String) -> Bool {
        status == "approval" || status == "unknown" || status == "running" || status == "queued" || status == "syncing"
    }

    private func busySubRowActionTitle(_ status: String) -> String {
        switch status {
        case "approval": return L("待审批", "Pending")
        case "unknown": return L("需确认", "Needs check")
        case "syncing": return L("同步中", "Syncing")
        case "queued": return L("排队中", "Queued")
        default: return L("运行中", "Running")
        }
    }

    private var trailingSwipeActions: [SwipeActionItem] {
        let hasUnknownSubRow = row.activeTopics.contains(where: { $0.status == "unknown" })
            || row.activeMainSessions.contains(where: { $0.status == "unknown" })
        let hasQueuedSubRow = row.activeTopics.contains(where: { $0.status == "queued" })
            || row.activeMainSessions.contains(where: { $0.status == "queued" })
        if row.clearableCount > 0 {
            return [
                SwipeActionItem(
                    id: "clear",
                    title: L("清理", "Clear"),
                    fullSwipeTitle: L("松手清理", "Release to Clear"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: .returnHome,
                    action: onClearCompleted
                )
            ]
        } else if row.isRunning || row.pendingApprovalCount > 0 || hasUnknownSubRow || hasQueuedSubRow {
            return [
                SwipeActionItem(
                    id: "clear-busy",
                    title: row.pendingApprovalCount > 0
                        ? L("待审批", "Pending")
                        : (row.isRunning ? L("运行中", "Running") : (hasUnknownSubRow ? L("需确认", "Needs check") : L("排队中", "Queued"))),
                    systemImage: "archivebox",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: onClearCompleted
                )
            ]
        } else if row.draftCount > 0 {
            return [
                SwipeActionItem(
                    id: "clear-draft",
                    title: L("有草稿", "Draft"),
                    systemImage: "pencil.line",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("有未发送草稿的会话暂不支持清理", "Conversations with unsent drafts cannot be cleared"))
                    }
                )
            ]
        } else if row.activeWatchCount > 0 {
            return [
                SwipeActionItem(
                    id: "clear-watched",
                    title: L("盯盘中", "Watching"),
                    systemImage: "dot.radiowaves.left.and.right",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: onClearCompleted
                )
            ]
        } else if row.pinnedTopicCount > 0 {
            return [
                SwipeActionItem(
                    id: "clear-pinned",
                    title: L("已置顶", "Pinned"),
                    systemImage: "pin",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: onClearCompleted
                )
            ]
        } else {
            return [
                SwipeActionItem(
                    id: "clear-empty",
                    title: L("已清空", "Cleared"),
                    systemImage: "checkmark.circle",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: onClearCompleted
                )
            ]
        }
    }

    private func topicLeadingSwipeActions(_ cue: ActiveTopicCue) -> [SwipeActionItem] {
        guard !cue.isOptimistic else { return [] }
        return [
            SwipeActionItem(
                id: cue.isPinned ? "unpin-topic" : "pin-topic",
                title: cue.isPinned ? L("取消置顶", "Unpin") : L("置顶", "Pin"),
                systemImage: cue.isPinned ? "pin.slash.fill" : "pin.fill",
                background: LeverTheme.inkPrimary,
                foreground: LeverTheme.surface,
                action: {
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                        store.toggleTopicPin(
                            deviceId: row.device.id,
                            topicId: cue.id,
                            title: cue.title
                        )
                    }
                }
            )
        ]
    }

    private func topicTrailingSwipeActions(_ cue: ActiveTopicCue) -> [SwipeActionItem] {
        if cue.isOptimistic { return [] }
        if cue.canClear {
            return [
                SwipeActionItem(
                    id: "clear-topic",
                    title: L("清理", "Clear"),
                    fullSwipeTitle: L("松手清理", "Release to Clear"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: .sweepOut,
                    action: {
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearSingleTopic(
                                deviceId: row.device.id,
                                topicId: cue.id,
                                unreadSequence: cue.unreadSequence
                            )
                        }
                    }
                )
            ]
        } else if cue.hasActiveWatch && !isBusySubRowStatus(cue.status) {
            return [
                SwipeActionItem(
                    id: "clear-topic-watched",
                    title: L("盯盘中", "Watching"),
                    systemImage: "dot.radiowaves.left.and.right",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("盯盘中的话题暂不支持清理，请先暂停或停止盯盘", "Topics with active watches can't be cleared. Pause or stop the watch first."))
                    }
                )
            ]
        } else if cue.isPinned && !isBusySubRowStatus(cue.status) {
            return [
                SwipeActionItem(
                    id: "clear-topic-pinned",
                    title: L("已置顶", "Pinned"),
                    systemImage: "pin.fill",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("已置顶的话题暂不支持清理，右滑可取消置顶", "Pinned topics cannot be cleared. Swipe right to unpin."))
                    }
                )
            ]
        } else if cue.hasDraft && !isBusySubRowStatus(cue.status) {
            return [
                SwipeActionItem(
                    id: "clear-topic-draft",
                    title: L("有草稿", "Draft"),
                    systemImage: "pencil.line",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("有未发送草稿的话题暂不支持清理", "Topics with unsent drafts cannot be cleared"))
                    }
                )
            ]
        } else {
            return [
                SwipeActionItem(
                    id: "clear-topic-busy",
                    title: busySubRowActionTitle(cue.status),
                    systemImage: "archivebox",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.clearSingleTopic(
                            deviceId: row.device.id,
                            topicId: cue.id,
                            unreadSequence: cue.unreadSequence
                        )
                    }
                )
            ]
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            SwipeableAgentRow(
                rowId: row.id,
                coordinator: swipeCoordinator,
                leadingActions: leadingSwipeActions,
                trailingActions: trailingSwipeActions
            ) {
                HStack(alignment: .center, spacing: 12) {
                    Button(action: onOpenChat) {
                        ZStack(alignment: .topTrailing) {
                            AgentAvatarView(
                                name: row.name,
                                avatar: row.avatar,
                                avatarSpec: row.avatarSpec,
                                deviceId: row.device.id,
                                store: store,
                                seed: row.id,
                                size: 48
                            )

                            if isMasterRow, let pad = masterPadSummary {
                                let mainUnreadCount = row.activeMainSessions.filter(\.isUnread).count
                                if mainUnreadCount > 0 {
                                    UnreadBadgePill(count: mainUnreadCount)
                                        .offset(x: 4, y: -3)
                                } else if pad.hasUnreadDone && !pad.hasLive {
                                    Circle()
                                        .fill(LeverTheme.unreadRed)
                                        .frame(width: 10, height: 10)
                                        .overlay(Circle().stroke(LeverTheme.surface, lineWidth: 2))
                                        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing)
                                        .offset(x: 1, y: 1)
                                }
                            } else if row.unreadSessionCount > 0 {
                                UnreadBadgePill(count: row.unreadSessionCount)
                                    .offset(x: 4, y: -3)
                            }
                        }
                        .frame(width: 48, height: 48)
                    }
                    .buttonStyle(.plain)

                    VStack(alignment: .leading, spacing: 4) {
                        // Row 1: Name + Working Bars (Master) + Pin + Optional Device Tag + Right-aligned Timestamp
                        Button(action: onOpenChat) {
                            HStack(alignment: .center, spacing: 6) {
                                Text(row.name)
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)

                                if row.isMainRunning || (isMasterRow && row.isRunning) || (!isTopicsExpanded && row.isRunning) {
                                    MasterWorkingBarsView()
                                }

                                if isPinned && !isManualSort {
                                    Image(systemName: "pin.fill")
                                        .font(.system(size: 10))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }

                                if showDeviceBadge {
                                    Text(row.device.name)
                                        .font(.system(size: 10.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 1.5)
                                        .background(LeverTheme.surfaceInset, in: Capsule())
                                }

                                Spacer(minLength: 6)

                                if !row.timeText.isEmpty {
                                    Text(row.timeText)
                                        .font(.system(size: 12).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        // Row 2: Master A1 inline live-task telemetry OR Regular Agent status/preview + topic fold pill
                        HStack(alignment: .center, spacing: 6) {
                            if isMasterRow, let pad = masterPadSummary {
                                Button(action: onOpenChat) {
                                    MasterFeedRowTelemetryView(
                                        summary: pad,
                                        store: store,
                                        draftPreview: row.chatDraftPreview,
                                        isSyncingResult: row.isSyncingResult
                                    )
                                }
                                .buttonStyle(.plain)

                                if pad.hasTelemetry, let onOpenMasterPad {
                                    MasterFeedRightPillButton(summary: pad, action: onOpenMasterPad)
                                }
                            } else {
                                let visibleDraftPreview = row.chatDraftPreview ?? (!isTopicsExpanded ? row.topicDraftPreview : nil)
                                Button(action: onOpenChat) {
                                    HStack(spacing: 5) {
                                        if row.pendingApprovalCount > 0 {
                                            Circle()
                                                .fill(LeverTheme.approvalAmberDot)
                                                .frame(width: 6.5, height: 6.5)
                                            Text(L("[待审批]", "[Approval]"))
                                                .font(.system(size: 13.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.approvalAmber)
                                                .fixedSize()
                                            Text(row.cleanPreview.isEmpty ? row.preview : row.cleanPreview)
                                                .font(.system(size: 13.5))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .lineLimit(1)
                                        } else if let draftPreview = visibleDraftPreview, !draftPreview.isEmpty {
                                            if row.isRunning {
                                                Circle()
                                                    .fill(LeverTheme.runningEmerald)
                                                    .frame(width: 6.5, height: 6.5)
                                            }
                                            Text(L("[草稿]", "[Draft]"))
                                                .font(.system(size: 13.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.approvalAmber)
                                                .fixedSize()
                                            Text(draftPreview)
                                                .font(.system(size: 13.5))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .lineLimit(1)
                                        } else {
                                            if row.isRunning {
                                                Circle()
                                                    .fill(LeverTheme.runningEmerald)
                                                    .frame(width: 6.5, height: 6.5)
                                                Text(row.cleanPreview.isEmpty ? row.preview : row.cleanPreview)
                                                    .font(.system(size: 13.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                                    .lineLimit(1)
                                            } else if row.isSyncingResult {
                                                ProgressView()
                                                    .scaleEffect(0.54)
                                                    .frame(width: 11, height: 11)
                                                    .tint(LeverTheme.inkTertiary)
                                                Text(L("正在同步结果…", "Syncing result…"))
                                                    .font(.system(size: 13.5))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .lineLimit(1)
                                            } else {
                                                Text(row.cleanPreview.isEmpty ? row.preview : row.cleanPreview)
                                                    .font(.system(size: 13.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                                    .lineLimit(1)
                                            }
                                        }

                                        Spacer(minLength: 4)
                                    }
                                    .frame(minHeight: 22)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)

                                if row.totalVisibleSubRowCount > 0 {
                                    Button(action: onToggleTopics) {
                                        HStack(spacing: 3.5) {
                                            if !isTopicsExpanded {
                                                if row.unreadSessionCount > 0 {
                                                    Circle()
                                                        .fill(LeverTheme.unreadRed)
                                                        .frame(width: 5.5, height: 5.5)
                                                } else if row.activeWatchCount > 0 {
                                                    Image(systemName: "dot.radiowaves.left.and.right")
                                                        .font(.system(size: 9, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.runningEmerald)
                                                }
                                            }
                                            Text("\(row.totalVisibleSubRowCount)")
                                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                            Image(systemName: "chevron.down")
                                                .font(.system(size: 9, weight: .semibold))
                                                .rotationEffect(.degrees(isTopicsExpanded ? 0 : -90))
                                        }
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.horizontal, 7.5)
                                        .frame(height: 22)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Capsule())
                                        .contentShape(Capsule())
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel(isTopicsExpanded ? L("收起 \(row.name) 的会话与话题", "Collapse sessions for \(row.name)") : L("展开 \(row.name) 的会话与话题", "Expand sessions for \(row.name)"))
                                }
                            }
                        }
                        .frame(minHeight: 22)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 13)
                .background(LeverTheme.surface)
                .contextMenu {
                    Button {
                        onOpenProfile()
                    } label: {
                        Label(L("Agent 配置", "Agent Settings"), systemImage: "slider.horizontal.3")
                    }
                    if store.canManageAgents(on: row.device.id) {
                        Button {
                            onDuplicateAgent()
                        } label: {
                            Label(L("复制为新 Agent…", "Duplicate Agent…"), systemImage: "doc.on.doc")
                        }
                    }
                    Divider()
                    if let dk = row.chatDraftKey {
                        Button(role: .destructive) {
                            store.discardComposerDraft(forKey: dk)
                        } label: {
                            Label(L("放弃草稿", "Discard Draft"), systemImage: "trash")
                        }
                    }
                    if row.unreadSessionCount > 0 {
                        Button {
                            store.markAgentRead(row)
                        } label: {
                            Label(L("标为已读", "Mark Read"), systemImage: "checkmark.circle")
                        }
                    }
                    if isManualSort {
                        Button {
                            withAnimation(.spring(response: 0.32, dampingFraction: 0.86)) {
                                store.moveAgentToTop(row.id)
                            }
                        } label: {
                            Label(L("移到顶部", "Move to Top"), systemImage: "arrow.up.to.line")
                        }
                    } else {
                        Button {
                            store.togglePin(row.id)
                        } label: {
                            Label(
                                isPinned ? L("取消置顶", "Unpin") : L("置顶", "Pin"),
                                systemImage: isPinned ? "pin.slash" : "pin"
                            )
                        }
                    }
                    if canReorder {
                        Button {
                            onStartReorder()
                        } label: {
                            Label(L("调整顺序", "Reorder"), systemImage: "arrow.up.arrow.down")
                        }
                    }
                    if row.clearableCount > 0 {
                        Button {
                            onClearCompleted()
                        } label: {
                            Label(L("清理已完成 (\(row.clearableCount))", "Clear Completed (\(row.clearableCount))"), systemImage: "archivebox")
                        }
                    }
                    if isMasterRow {
                        if let onOpenMasterPad {
                            Button {
                                onOpenMasterPad()
                            } label: {
                                Label(L("查看在办任务", "View Live Tasks"), systemImage: "square.stack")
                            }
                        }
                    } else if row.totalVisibleSubRowCount > 0 {
                        Button {
                            onToggleTopics()
                        } label: {
                            Label(
                                isTopicsExpanded ? L("收起会话", "Collapse Sessions") : L("展开会话", "Expand Sessions"),
                                systemImage: isTopicsExpanded ? "chevron.up" : "chevron.down"
                            )
                        }
                    }
                    Divider()
                    Button {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                            store.hideAgent(row.id, name: row.name)
                        }
                    } label: {
                        Label(L("在本设备隐藏", "Hide on This Device"), systemImage: "eye.slash")
                    }
                }
            }
            .zIndex(1)

            // Smooth in-place expandable sub-sessions (unread/watched main chats + active topics)
            // clipped strictly below regular Agent rows; Master uses the unified A1 inline live pad instead.
            if !isMasterRow && row.totalVisibleSubRowCount > 0 {
                VStack(spacing: 0) {
                    if isTopicsExpanded {
                        VStack(spacing: 5) {
                            ForEach(row.activeMainSessions) { mainCue in
                                let watchSummary = works?.sessionWatchSummary(device: row.device.id, sessionId: mainCue.id)
                                SwipeableAgentRow(
                                    rowId: "main:\(row.device.id):\(mainCue.id)",
                                    coordinator: swipeCoordinator,
                                    style: .compact,
                                    leadingActions: [],
                                    trailingActions: mainSessionTrailingSwipeActions(mainCue)
                                ) {
                                    Button {
                                        onOpenMainChat(mainCue)
                                    } label: {
                                        HStack(spacing: 6) {
                                            if mainCue.status == "syncing" {
                                                ProgressView()
                                                    .scaleEffect(0.5)
                                                    .frame(width: 10, height: 10)
                                                    .tint(LeverTheme.inkTertiary)
                                            } else if let watchSummary {
                                                Image(systemName: "dot.radiowaves.left.and.right")
                                                    .font(.system(size: 10.5, weight: .semibold))
                                                    .foregroundStyle(watchIconColor(watchSummary))
                                            } else {
                                                Circle()
                                                    .fill(subStatusDotColor(mainCue.status))
                                                    .frame(width: 6, height: 6)
                                            }

                                            if mainCue.isPinned {
                                                Image(systemName: "pin.fill")
                                                    .font(.system(size: 9.5, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .rotationEffect(.degrees(30))
                                            }

                                            Text(mainCue.title)
                                                .font(.system(size: 13, weight: mainCue.isUnread ? .medium : .regular))
                                                .foregroundStyle(mainCue.isUnread ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                                .lineLimit(1)

                                            Spacer(minLength: 6)

                                            if mainCue.status == "approval" {
                                                Text(L("待审批", "Approval"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
                                            } else if mainCue.status == "unknown" {
                                                Text(L("需确认", "Needs check"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
                                            } else if mainCue.status == "syncing" {
                                                Text(L("同步中…", "Syncing…"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                            } else if mainCue.status == "running" {
                                                Text(L("运行中", "Running"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.runningEmerald)
                                            } else if mainCue.status == "queued" {
                                                Text(L("排队中", "Queued"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                            } else if let watchSummary {
                                                Text(SessionWatchFormatting.compactStatusLabel(for: watchSummary))
                                                    .font(.system(size: 11, weight: watchSummary.hasError ? .semibold : .medium).monospacedDigit())
                                                    .foregroundStyle(watchSummary.hasError ? LeverTheme.unreadRed : (watchSummary.isRunning ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                                            } else if !mainCue.updatedText.isEmpty {
                                                Text(mainCue.updatedText)
                                                    .font(.system(size: 11).monospacedDigit())
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }

                                            if mainCue.isUnread {
                                                Circle()
                                                    .fill(LeverTheme.unreadRed)
                                                    .frame(width: 6, height: 6)
                                            }
                                        }
                                        .frame(minHeight: 18)
                                        .padding(.horizontal, 11)
                                        .padding(.vertical, 8)
                                        .background(LeverTheme.surfaceElevated)
                                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                        .overlay(
                                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                                        )
                                        .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                    }
                                    .buttonStyle(.plain)
                                    .contextMenu {
                                        if let watch = watchSummary?.primaryWatch, let onOpenAutomationPlan {
                                            Button {
                                                onOpenAutomationPlan(PlanRoute(deviceId: row.device.id, planId: watch.id))
                                            } label: {
                                                Label(L("查看盯盘自动化", "View Watch Automation"), systemImage: "dot.radiowaves.left.and.right")
                                            }
                                        }
                                        if mainCue.isUnread {
                                            Button {
                                                store.markSessionsRead(
                                                    deviceId: row.device.id,
                                                    marks: [ReadMark(sessionId: mainCue.id, sequence: max(mainCue.unreadSequence, 1))],
                                                    banner: L("已将主对话「\(mainCue.title)」标为已读", "Marked \"\(mainCue.title)\" as read")
                                                )
                                            } label: {
                                                Label(L("标为已读", "Mark Read"), systemImage: "checkmark.circle")
                                            }
                                        }
                                        if mainCue.canClear {
                                            Button {
                                                withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                                                    store.clearSingleTopic(
                                                        deviceId: row.device.id,
                                                        topicId: mainCue.id,
                                                        unreadSequence: mainCue.unreadSequence
                                                    )
                                                }
                                            } label: {
                                                Label(L("清理主对话", "Clear Main Chat"), systemImage: "archivebox")
                                            }
                                        }
                                    }
                                }
                            }

                            ForEach(row.activeTopics) { cue in
                                let watchSummary = works?.sessionWatchSummary(device: row.device.id, sessionId: cue.id)
                                SwipeableAgentRow(
                                    rowId: "topic:\(row.device.id):\(cue.id)",
                                    coordinator: swipeCoordinator,
                                    style: .compact,
                                    leadingActions: topicLeadingSwipeActions(cue),
                                    trailingActions: topicTrailingSwipeActions(cue)
                                ) {
                                    Button {
                                        if cue.isOptimistic {
                                            onOpenChat()
                                        } else {
                                            onOpenTopic(cue)
                                        }
                                    } label: {
                                        HStack(spacing: 7) {
                                            if cue.status == "syncing" {
                                                ProgressView()
                                                    .scaleEffect(0.5)
                                                    .frame(width: 10, height: 10)
                                                    .tint(LeverTheme.inkTertiary)
                                            } else if let watchSummary {
                                                Image(systemName: "dot.radiowaves.left.and.right")
                                                    .font(.system(size: 10.5, weight: .semibold))
                                                    .foregroundStyle(watchIconColor(watchSummary))
                                            } else {
                                                Circle()
                                                    .fill(subTopicDotColor(cue))
                                                    .frame(width: 6, height: 6)
                                            }

                                            Text(cue.title)
                                                .font(.system(size: 13, weight: (cue.isUnread || cue.isPinned) ? .medium : .regular))
                                                .foregroundStyle(cue.isUnread ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                                .lineLimit(1)

                                            if cue.isPinned {
                                                Image(systemName: "pin.fill")
                                                    .font(.system(size: 9.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }

                                            Spacer(minLength: 6)

                                            if cue.status == "approval" {
                                                if cue.hasDraft {
                                                    Image(systemName: "pencil.line")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.approvalAmber)
                                                }
                                                Text(L("待审批", "Approval"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
                                            } else if cue.status == "unknown" {
                                                if cue.hasDraft {
                                                    Image(systemName: "pencil.line")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.approvalAmber)
                                                }
                                                Text(L("需确认", "Needs check"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
                                            } else if cue.status == "syncing" {
                                                if cue.hasDraft {
                                                    Image(systemName: "pencil.line")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.approvalAmber)
                                                }
                                                Text(L("同步中…", "Syncing…"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                            } else if cue.status == "running" {
                                                if cue.hasDraft {
                                                    Image(systemName: "pencil.line")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.approvalAmber)
                                                }
                                                Text(L("运行中", "Running"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.runningEmerald)
                                            } else if cue.status == "queued" {
                                                if cue.hasDraft {
                                                    Image(systemName: "pencil.line")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.approvalAmber)
                                                }
                                                Text(L("排队中", "Queued"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                            } else if cue.hasDraft {
                                                Text(L("草稿", "Draft"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
                                            } else if let watchSummary {
                                                Text(SessionWatchFormatting.compactStatusLabel(for: watchSummary))
                                                    .font(.system(size: 11, weight: watchSummary.hasError ? .semibold : .medium).monospacedDigit())
                                                    .foregroundStyle(watchSummary.hasError ? LeverTheme.unreadRed : (watchSummary.isRunning ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                                            } else if !cue.updatedText.isEmpty {
                                                Text(cue.updatedText)
                                                    .font(.system(size: 11).monospacedDigit())
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }

                                            if cue.isUnread {
                                                Circle()
                                                    .fill(LeverTheme.unreadRed)
                                                    .frame(width: 6, height: 6)
                                            }
                                        }
                                        .frame(minHeight: 18)
                                        .padding(.horizontal, 11)
                                        .padding(.vertical, 8)
                                        .background(LeverTheme.surfaceElevated)
                                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                        .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                    }
                                    .buttonStyle(.plain)
                                    .contextMenu {
                                        if !cue.isOptimistic {
                                            if let watch = watchSummary?.primaryWatch, let onOpenAutomationPlan {
                                                Button {
                                                    onOpenAutomationPlan(PlanRoute(deviceId: row.device.id, planId: watch.id))
                                                } label: {
                                                    Label(L("查看盯盘自动化", "View Watch Automation"), systemImage: "dot.radiowaves.left.and.right")
                                                }
                                            }
                                            Button {
                                                withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                                                    store.toggleTopicPin(
                                                        deviceId: row.device.id,
                                                        topicId: cue.id,
                                                        title: cue.title
                                                    )
                                                }
                                            } label: {
                                                Label(
                                                    cue.isPinned ? L("取消置顶", "Unpin") : L("置顶话题", "Pin Topic"),
                                                    systemImage: cue.isPinned ? "pin.slash" : "pin"
                                                )
                                            }
                                            if let dk = cue.draftKey {
                                                Button(role: .destructive) {
                                                    let cKey = store.chatKey(deviceId: row.device.id, chatId: cue.chatId, isPrivate: cue.isPrivate)
                                                    store.discardComposerDraft(forKey: dk, topicChatKey: cKey)
                                                } label: {
                                                    Label(L("放弃草稿", "Discard Draft"), systemImage: "trash")
                                                }
                                            }
                                            if cue.isUnread {
                                                Button {
                                                    store.markSessionsRead(
                                                        deviceId: row.device.id,
                                                        marks: [ReadMark(sessionId: cue.id, sequence: max(cue.unreadSequence, 1))],
                                                        banner: L("已将话题「\(cue.title)」标为已读", "Marked topic \"\(cue.title)\" as read")
                                                    )
                                                } label: {
                                                    Label(L("标为已读", "Mark Read"), systemImage: "checkmark.circle")
                                                }
                                            }
                                            if cue.canClear {
                                                Button {
                                                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                                                        store.clearSingleTopic(
                                                            deviceId: row.device.id,
                                                            topicId: cue.id,
                                                            unreadSequence: cue.unreadSequence
                                                        )
                                                    }
                                                } label: {
                                                    Label(L("清理话题", "Clear Topic"), systemImage: "archivebox")
                                                }
                                            }
                                        }
                                    }
                                }
                                .transition(.opacity)
                            }
                        }
                        .padding(.leading, 76)
                        .padding(.trailing, 16)
                        .padding(.bottom, 12)
                        .transition(.opacity.combined(with: .move(edge: .top)))
                    }
                }
                .frame(maxWidth: .infinity, alignment: .top)
                .clipped()
                .zIndex(0)
            }
        }
        .background(LeverTheme.surface)
        .clipped()
    }

    private func mainSessionTrailingSwipeActions(_ cue: ActiveMainSessionCue) -> [SwipeActionItem] {
        var actions: [SwipeActionItem] = [
            SwipeActionItem(
                id: "pin-main",
                title: cue.isPinned ? L("取消置顶", "Unpin") : L("置顶", "Pin"),
                systemImage: cue.isPinned ? "pin.slash.fill" : "pin.fill",
                background: LeverTheme.surfacePill,
                foreground: LeverTheme.inkPrimary,
                action: {
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                        store.toggleTopicPin(
                            deviceId: row.device.id,
                            topicId: cue.id,
                            title: cue.title
                        )
                    }
                }
            )
        ]
        if cue.canClear {
            actions.append(
                SwipeActionItem(
                    id: "clear-main",
                    title: L("清理", "Clear"),
                    fullSwipeTitle: L("松手清理", "Release to Clear"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: .returnHome,
                    action: {
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearSingleTopic(
                                deviceId: row.device.id,
                                topicId: cue.id,
                                unreadSequence: cue.unreadSequence
                            )
                        }
                    }
                )
            )
        } else if cue.isPinned {
            actions.append(
                SwipeActionItem(
                    id: "clear-main-pinned",
                    title: L("已置顶", "Pinned"),
                    systemImage: "pin.fill",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("已置顶会话不会自动清理，请先取消置顶", "Pinned sessions can't be cleared. Unpin first."))
                    }
                )
            )
        } else if cue.hasActiveWatch && !isBusySubRowStatus(cue.status) {
            actions.append(
                SwipeActionItem(
                    id: "clear-main-watched",
                    title: L("盯盘中", "Watching"),
                    systemImage: "dot.radiowaves.left.and.right",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("盯盘中的会话暂不支持清理，请先暂停或停止盯盘", "Watched sessions can't be cleared. Pause or stop the watch first."))
                    }
                )
            )
        } else {
            actions.append(
                SwipeActionItem(
                    id: "clear-main-busy",
                    title: busySubRowActionTitle(cue.status),
                    systemImage: "archivebox",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("运行中的对话暂不支持清理", "Running conversations can't be cleared"))
                    }
                )
            )
        }
        return actions
    }

    private func watchIconColor(_ summary: SessionWatchSummary) -> Color {
        if summary.hasError { return LeverTheme.unreadRed }
        if summary.hasActive { return LeverTheme.runningEmerald }
        return LeverTheme.inkTertiary
    }

    private func subStatusDotColor(_ status: String) -> Color {
        switch status {
        case "approval", "unknown": return LeverTheme.approvalAmberDot
        case "running": return LeverTheme.runningEmerald
        case "queued": return LeverTheme.inkSecondary
        case "syncing": return LeverTheme.inkTertiary
        case "unread": return LeverTheme.inkPrimary
        default: return LeverTheme.inkTertiary.opacity(0.6)
        }
    }

    private func subTopicDotColor(_ cue: ActiveTopicCue) -> Color {
        switch cue.status {
        case "approval", "unknown": return LeverTheme.approvalAmberDot
        case "running": return LeverTheme.runningEmerald
        case "queued": return LeverTheme.inkSecondary
        case "syncing": return LeverTheme.inkTertiary
        case "unread": return LeverTheme.inkPrimary
        default: return cue.hasDraft ? LeverTheme.approvalAmberDot : LeverTheme.inkTertiary.opacity(0.6)
        }
    }
}

struct UnreadBadgePill: View {
    let count: Int

    var body: some View {
        Text(count > 99 ? "99+" : "\(count)")
            .font(.system(size: 11, weight: .bold).monospacedDigit())
            .foregroundStyle(.white)
            .padding(.horizontal, count > 9 ? 5.5 : 0)
            .frame(minWidth: 19, minHeight: 19)
            .background(LeverTheme.unreadRed, in: Capsule())
            .overlay(Capsule().stroke(LeverTheme.surface, lineWidth: 2))
    }
}

// MARK: - Unified Attention Bar & Continuous Card Flow

private struct FeedAttentionBanner: View {
    let requestCount: Int
    let scriptCount: Int
    let leadTitle: String
    let onOpen: () -> Void

    private var totalCount: Int { requestCount + scriptCount }

    private var summaryText: String {
        var parts: [String] = []
        if requestCount > 0 {
            parts.append(L("\(requestCount) 项审批/提问", "\(requestCount) approvals/questions"))
        }
        if scriptCount > 0 {
            parts.append(L("\(scriptCount) 项脚本确认", "\(scriptCount) script decisions"))
        }
        if !leadTitle.isEmpty {
            parts.append(leadTitle)
        }
        return parts.joined(separator: " · ")
    }

    var body: some View {
        Button(action: onOpen) {
            HStack(spacing: 10) {
                Circle()
                    .fill(LeverTheme.approvalAmberDot)
                    .frame(width: 8, height: 8)

                VStack(alignment: .leading, spacing: 2) {
                    Text(L("\(totalCount) 项待处理", "\(totalCount) Needs Attention"))
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    if !summaryText.isEmpty {
                        Text(summaryText)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 8)

                Text(L("去处理", "Review"))
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
            )
        }
        .buttonStyle(.plain)
        .padding(.horizontal, 14)
        .padding(.top, 2)
        .padding(.bottom, 10)
    }
}

private enum AttentionSheetTab: String, CaseIterable, Identifiable {
    case pending
    case resolved
    var id: String { rawValue }
}

private enum UnifiedAttentionEntry: Identifiable, Equatable {
    case request(LeverStore.PendingAttentionRequestItem)
    case script(LeverStore.PendingScriptDecisionItem)

    var id: String {
        switch self {
        case .request(let item): return "req:\(item.id)"
        case .script(let item): return "scr:\(item.id)"
        }
    }

    var shortLabel: String {
        switch self {
        case .request(let item): return item.agentName
        case .script(let item):
            let src = item.decision.source?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return src.isEmpty ? L("脚本", "CLI") : src
        }
    }

    var kindLabel: String {
        switch self {
        case .request(let item):
            return item.isQuestion ? L("提问", "Question") : L("审批", "Approval")
        case .script:
            return L("脚本", "Script")
        }
    }

    var title: String {
        switch self {
        case .request(let item):
            let t = item.request.title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return t.isEmpty ? kindLabel : t
        case .script(let item):
            return item.decision.title
        }
    }

    var createdTimestamp: TimeInterval {
        switch self {
        case .request(let item): return item.createdTimestamp
        case .script(let item): return LeverDate.timestamp(item.decision.createdAt)
        }
    }
}

private struct ResolvedAttentionReceipt: Identifiable, Equatable {
    let id: String
    let title: String
    let subtitle: String
    let summary: String
    let deviceId: String
    let agentId: String?
    let chatId: String?
    let sessionId: String?
    let isPrivate: Bool
    let isTopicSession: Bool
    let resolvedAt: Date
}

private struct FeedAttentionSheet: View {
    @Bindable var store: LeverStore
    let includedDeviceIds: Set<String>?
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var tab: AttentionSheetTab = .pending
    @State private var selectedEntryId: String? = nil
    @State private var submittingRequests: Set<String> = []
    @State private var requestErrors: [String: String] = [:]
    @State private var resolvedItems: [ResolvedAttentionReceipt] = []
    @State private var armedDangerOptionKey: String? = nil

    private var entries: [UnifiedAttentionEntry] {
        let reqs = store.pendingAttentionRequests(includedDeviceIds: includedDeviceIds)
            .map(UnifiedAttentionEntry.request)
        let scripts = store.pendingScriptDecisions
            .filter { includedDeviceIds == nil || includedDeviceIds!.contains($0.deviceId) }
            .map(UnifiedAttentionEntry.script)
        return (reqs + scripts).sorted { lhs, rhs in
            if lhs.createdTimestamp != rhs.createdTimestamp {
                if lhs.createdTimestamp == 0 { return false }
                if rhs.createdTimestamp == 0 { return true }
                return lhs.createdTimestamp < rhs.createdTimestamp
            }
            return lhs.id < rhs.id
        }
    }

    private var activeIndex: Int {
        guard !entries.isEmpty else { return 0 }
        if let id = selectedEntryId, let idx = entries.firstIndex(where: { $0.id == id }) {
            return idx
        }
        return 0
    }

    private var activeEntry: UnifiedAttentionEntry? {
        guard !entries.isEmpty else { return nil }
        return entries[activeIndex]
    }

    private var showDeviceBadge: Bool {
        store.hostDevices.count > 1
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                Picker("", selection: $tab) {
                    Text(L("待处理 \(entries.count)", "Pending \(entries.count)"))
                        .tag(AttentionSheetTab.pending)
                    Text(L("已处理 \(resolvedItems.count)", "Resolved \(resolvedItems.count)"))
                        .tag(AttentionSheetTab.resolved)
                }
                .pickerStyle(.segmented)
                .padding(.horizontal, 16)
                .padding(.vertical, 10)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                if tab == .pending {
                    pendingBody
                } else {
                    resolvedBody
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(L("待处理", "Needs Attention"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
        }
        .presentationDetents([.large, .medium])
        .presentationDragIndicator(.visible)
        .task {
            for device in store.hostDevices where device.online && (includedDeviceIds?.contains(device.id) ?? true) {
                store.scheduleTargetedIndexSync(deviceId: device.id, delayNs: 0)
            }
        }
        .onChange(of: entries.map(\.id)) { _, ids in
            if let current = selectedEntryId, !ids.contains(current) {
                selectedEntryId = ids.first
            }
            armedDangerOptionKey = nil
        }
    }

    @ViewBuilder
    private var pendingBody: some View {
        if let current = activeEntry {
            VStack(spacing: 0) {
                if entries.count > 1 {
                    queueStrip(current: current)
                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)
                }

                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        switch current {
                        case .request(let item):
                            requestDetailView(item)
                        case .script(let item):
                            scriptDetailView(item)
                        }
                    }
                    .padding(16)
                }
            }
        } else {
            VStack(spacing: 10) {
                Spacer()
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 34, weight: .light))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("待处理已清空", "All caught up"))
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(L("当前没有等待审批、提问或脚本确认的事项", "No pending approvals, questions, or script decisions"))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .multilineTextAlignment(.center)
                if !resolvedItems.isEmpty {
                    Button(L("查看已处理 (\(resolvedItems.count))", "View Resolved (\(resolvedItems.count))")) {
                        tab = .resolved
                    }
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .buttonStyle(.plain)
                    .padding(.top, 4)
                }
                Spacer()
            }
            .padding(24)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        }
    }

    private func queueStrip(current: UnifiedAttentionEntry) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                Text("\(activeIndex + 1)/\(entries.count)")
                    .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(.trailing, 2)

                ForEach(entries) { entry in
                    let isSelected = entry.id == current.id
                    Button {
                        Haptics.light()
                        selectedEntryId = entry.id
                        armedDangerOptionKey = nil
                    } label: {
                        HStack(spacing: 5) {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(entry.shortLabel)
                                .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                                .lineLimit(1)
                            Text(entry.kindLabel)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(isSelected ? LeverTheme.surface.opacity(0.75) : LeverTheme.inkTertiary)
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.inkPrimary)
                        .background(
                            isSelected ? LeverTheme.inkPrimary : LeverTheme.surface,
                            in: Capsule()
                        )
                        .overlay(
                            Capsule()
                                .strokeBorder(isSelected ? Color.clear : LeverTheme.hairlineStrong, lineWidth: 0.75)
                        )
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
        }
        .background(LeverTheme.canvas)
    }

    private func requestDetailView(_ item: LeverStore.PendingAttentionRequestItem) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(alignment: .center, spacing: 10) {
                AgentAvatarView(
                    name: item.agentName,
                    avatar: item.agentAvatar,
                    avatarSpec: item.agentAvatarSpec,
                    deviceId: item.deviceId,
                    store: store,
                    seed: "\(item.deviceId):\(item.agentId)",
                    size: 38
                )

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(item.agentName)
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                        if showDeviceBadge {
                            Text(item.deviceName)
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                                .lineLimit(1)
                        }
                    }

                    let contextLine = [
                        item.topicTitle ?? L("主对话", "Main Chat"),
                        item.request.createdAt.map { LeverDate.compact($0) }
                    ]
                    .compactMap { $0 }
                    .filter { !$0.isEmpty }
                    .joined(separator: " · ")

                    if !contextLine.isEmpty {
                        Text(contextLine)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 6)

                if !item.agentId.isEmpty && !item.chatId.isEmpty {
                    Button {
                        Haptics.light()
                        openRequestOrigin(item)
                    } label: {
                        HStack(spacing: 3) {
                            Text(L("原对话", "Open"))
                            Image(systemName: "arrow.up.right")
                                .font(.system(size: 10, weight: .semibold))
                        }
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }

            if !item.canControl {
                HStack(spacing: 8) {
                    Image(systemName: "lock")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(
                        item.readOnly
                            ? L("当前设备为只读模式，请在桌面端处理", "This device is read-only; respond on Desktop")
                            : L("当前设备暂不可写入，请稍后重试", "This device is currently unavailable for writes")
                    )
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }

            RequestActionCard(
                uploadStore: store, uploadDevice: item.deviceId,
                request: item.request,
                disabled: !item.canControl || submittingRequests.contains(item.id),
                sourceLabel: item.isQuestion ? L("待回答", "Question") : L("待审批", "Approval"),
                onSubmit: { answer, allowRun in
                    guard submittingRequests.insert(item.id).inserted else { return }
                    requestErrors[item.id] = nil
                    let summary: String
                    if allowRun {
                        summary = L("已允许本轮后续审批", "Allowed remaining in run")
                    } else if answer?.allow == false {
                        summary = item.isQuestion ? L("已忽略", "Dismissed") : L("已拒绝", "Denied")
                    } else if item.isQuestion {
                        summary = L("已提交回答", "Submitted answer")
                    } else {
                        summary = L("已允许", "Allowed")
                    }
                    Task {
                        defer { submittingRequests.remove(item.id) }
                        do {
                            try await store.answerRequest(
                                deviceId: item.deviceId,
                                chatId: item.chatId,
                                isPrivate: item.isPrivate,
                                request: item.request,
                                answer: answer,
                                allowRun: allowRun
                            )
                            recordResolved(
                                id: "req:\(item.id)",
                                title: item.request.title?.isEmpty == false ? item.request.title! : (item.isQuestion ? L("提问", "Question") : L("审批", "Approval")),
                                subtitle: [item.agentName, item.topicTitle].compactMap { $0 }.joined(separator: " · "),
                                summary: summary,
                                deviceId: item.deviceId,
                                agentId: item.agentId,
                                chatId: item.chatId,
                                sessionId: item.sessionId,
                                isPrivate: item.isPrivate,
                                isTopicSession: item.isTopicSession
                            )
                        } catch {
                            requestErrors[item.id] = error.localizedDescription
                            store.scheduleTargetedIndexSync(deviceId: item.deviceId, delayNs: 0)
                        }
                    }
                },
                onCancelTimeout: item.canControl ? {
                    Task {
                        do {
                            try await store.cancelRequestTimeout(
                                deviceId: item.deviceId,
                                chatId: item.chatId,
                                isPrivate: item.isPrivate,
                                requestId: item.request.id
                            )
                        } catch {
                            store.errorMessage = error.localizedDescription
                        }
                    }
                } : nil,
                onClarify: item.canClarify ? { question in
                    _ = try await store.clarifyRequest(
                        deviceId: item.deviceId,
                        chatId: item.chatId,
                        isPrivate: item.isPrivate,
                        requestId: item.request.id,
                        question: question
                    )
                } : nil
            )
            .id(item.id)
            if submittingRequests.contains(item.id) {
                ProgressView(L("正在提交…", "Submitting…"))
            } else if let message = requestErrors[item.id] {
                Text(message)
                    .font(.footnote)
                    .foregroundStyle(.red)
            }
        }
    }

    private func scriptDetailView(_ entry: LeverStore.PendingScriptDecisionItem) -> some View {
        let d = entry.decision
        let busy = store.busyScriptDecisionIds.contains(entry.id)
        let sourceTitle = d.source?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
            ? d.source!
            : L("脚本请求", "CLI Request")

        return VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 8) {
                Image(systemName: "terminal")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .frame(width: 34, height: 34)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))

                VStack(alignment: .leading, spacing: 2) {
                    Text(sourceTitle)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text([showDeviceBadge ? entry.deviceName : nil, LeverDate.compact(d.createdAt)]
                        .compactMap { $0 }
                        .filter { !$0.isEmpty }
                        .joined(separator: " · "))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                Spacer()

                if !entry.readOnly {
                    Button(L("忽略", "Dismiss")) {
                        Haptics.light()
                        Task {
                            do {
                                try await store.withdrawScriptDecision(deviceId: entry.deviceId, decisionId: d.id)
                                recordResolved(
                                    id: "scr:\(entry.id)",
                                    title: d.title,
                                    subtitle: sourceTitle,
                                    summary: L("已忽略", "Dismissed"),
                                    deviceId: entry.deviceId,
                                    agentId: nil,
                                    chatId: nil,
                                    sessionId: nil,
                                    isPrivate: false,
                                    isTopicSession: false
                                )
                            } catch {
                                store.errorMessage = error.localizedDescription
                            }
                        }
                    }
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .disabled(busy)
                    .buttonStyle(.plain)
                }
            }

            VStack(alignment: .leading, spacing: 10) {
                Text(d.title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                if let body = d.body?.trimmingCharacters(in: .whitespacesAndNewlines), !body.isEmpty {
                    Text(body)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(10)
                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                }

                if entry.readOnly {
                    Text(L("当前设备为只读模式，请在桌面端处理", "Read-only mode on this device; respond on desktop"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else if let opts = d.options, !opts.isEmpty {
                    VStack(spacing: 8) {
                        ForEach(opts) { opt in
                            let isDanger = opt.style == "danger"
                            let isPrimary = opt.style == "primary"
                            let optKey = "\(entry.id):\(opt.id)"
                            let armed = isDanger && armedDangerOptionKey == optKey
                            Button {
                                Haptics.light()
                                if isDanger && !armed {
                                    armedDangerOptionKey = optKey
                                    return
                                }
                                armedDangerOptionKey = nil
                                Task {
                                    do {
                                        try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: true, selected: opt.id)
                                        recordResolved(
                                            id: "scr:\(entry.id)",
                                            title: d.title,
                                            subtitle: sourceTitle,
                                            summary: opt.label,
                                            deviceId: entry.deviceId,
                                            agentId: nil,
                                            chatId: nil,
                                            sessionId: nil,
                                            isPrivate: false,
                                            isTopicSession: false
                                        )
                                    } catch {
                                        store.errorMessage = error.localizedDescription
                                    }
                                }
                            } label: {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(armed ? L("再次点击确认：\(opt.label)", "Tap again to confirm: \(opt.label)") : opt.label)
                                        .font(.system(size: 13.5, weight: .semibold))
                                    if let desc = opt.description, !desc.isEmpty {
                                        Text(desc)
                                            .font(.system(size: 11.5))
                                            .opacity(0.8)
                                    }
                                }
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(.horizontal, 12)
                                .padding(.vertical, 10)
                                .background(
                                    isDanger ? LeverTheme.unreadRed : (isPrimary ? LeverTheme.inkPrimary : LeverTheme.surfaceInset),
                                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                                )
                                .foregroundStyle((isDanger || isPrimary) ? LeverTheme.surface : LeverTheme.inkPrimary)
                            }
                            .buttonStyle(.plain)
                            .disabled(busy)
                        }
                    }
                } else {
                    HStack(spacing: 8) {
                        Button {
                            Haptics.light()
                            Task {
                                do {
                                    try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: false)
                                    recordResolved(
                                        id: "scr:\(entry.id)",
                                        title: d.title,
                                        subtitle: sourceTitle,
                                        summary: L("已拒绝", "Denied"),
                                        deviceId: entry.deviceId,
                                        agentId: nil,
                                        chatId: nil,
                                        sessionId: nil,
                                        isPrivate: false,
                                        isTopicSession: false
                                    )
                                } catch {
                                    store.errorMessage = error.localizedDescription
                                }
                            }
                        } label: {
                            Text(L("拒绝", "Deny"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 40)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)

                        Button {
                            Haptics.light()
                            Task {
                                do {
                                    try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: true)
                                    recordResolved(
                                        id: "scr:\(entry.id)",
                                        title: d.title,
                                        subtitle: sourceTitle,
                                        summary: L("已批准", "Approved"),
                                        deviceId: entry.deviceId,
                                        agentId: nil,
                                        chatId: nil,
                                        sessionId: nil,
                                        isPrivate: false,
                                        isTopicSession: false
                                    )
                                } catch {
                                    store.errorMessage = error.localizedDescription
                                }
                            }
                        } label: {
                            Text(L("批准", "Approve"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 40)
                                .background(LeverTheme.inkPrimary, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                                .foregroundStyle(LeverTheme.surface)
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)
                    }
                }
            }
            .padding(14)
            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
            )
        }
    }

    @ViewBuilder
    private var resolvedBody: some View {
        if resolvedItems.isEmpty {
            VStack(spacing: 8) {
                Spacer()
                Text(L("本次会话尚未处理任何条目", "No items resolved in this session"))
                    .font(.system(size: 14))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Spacer()
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollView {
                LazyVStack(spacing: 10) {
                    ForEach(resolvedItems) { item in
                        HStack(alignment: .center, spacing: 10) {
                            Image(systemName: "checkmark.circle.fill")
                                .font(.system(size: 16))
                                .foregroundStyle(LeverTheme.runningEmerald)

                            VStack(alignment: .leading, spacing: 2) {
                                Text(item.title)
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                Text([item.subtitle, item.summary].filter { !$0.isEmpty }.joined(separator: " · "))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                            }

                            Spacer(minLength: 6)

                            if let agentId = item.agentId, let chatId = item.chatId, !agentId.isEmpty, !chatId.isEmpty {
                                Button(L("查看", "Open")) {
                                    if item.isTopicSession, let sid = item.sessionId, !sid.isEmpty {
                                        onOpenTopic(TopicRoute(
                                            deviceId: item.deviceId,
                                            agentId: agentId,
                                            chatId: chatId,
                                            isPrivate: item.isPrivate,
                                            topicId: sid
                                        ))
                                    } else {
                                        onOpenChat(ChatRoute(
                                            deviceId: item.deviceId,
                                            agentId: agentId,
                                            chatId: chatId,
                                            isPrivate: item.isPrivate,
                                            initialTopicId: nil
                                        ))
                                    }
                                }
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(12)
                        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
                        )
                    }
                }
                .padding(16)
            }
        }
    }

    private func openRequestOrigin(_ item: LeverStore.PendingAttentionRequestItem) {
        if item.isTopicSession, !item.sessionId.isEmpty {
            onOpenTopic(TopicRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                topicId: item.sessionId
            ))
        } else {
            onOpenChat(ChatRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                initialTopicId: nil
            ))
        }
    }

    private func recordResolved(
        id: String,
        title: String,
        subtitle: String,
        summary: String,
        deviceId: String,
        agentId: String?,
        chatId: String?,
        sessionId: String?,
        isPrivate: Bool,
        isTopicSession: Bool
    ) {
        resolvedItems.removeAll { $0.id == id }
        resolvedItems.insert(
            ResolvedAttentionReceipt(
                id: id,
                title: title,
                subtitle: subtitle,
                summary: summary,
                deviceId: deviceId,
                agentId: agentId,
                chatId: chatId,
                sessionId: sessionId,
                isPrivate: isPrivate,
                isTopicSession: isTopicSession,
                resolvedAt: .now
            ),
            at: 0
        )
    }
}

/// Isolated connection/sync indicator pill so `isShowingFeedSyncIndicator`, `directPeerEndpoints`,
/// `cloudStatus`, `relayConfigStatus`, and `isNetworkSatisfied` never invalidate `FeedView` or its rows.
private struct FeedConnectionDotPillView: View {
    let store: LeverStore
    let hasMultipleDevices: Bool
    let isDeviceFiltered: Bool
    let activeDeviceIds: Set<String>
    let activeSelectedDeviceId: String?
    let onReconnect: (DeviceInfo) -> Void

    var body: some View {
        let isSyncing = store.isShowingFeedSyncIndicator
        let host = store.hostDevices.first { $0.id == activeSelectedDeviceId }
        let activeHosts = hasMultipleDevices
            ? store.hostDevices.filter { activeDeviceIds.contains($0.id) }
            : store.hostDevices
        let online = host?.online ?? activeHosts.contains(where: \.online)
        let offlineDirect = activeHosts.first { !$0.online && (store.isDirectPeer($0.id) || store.isCloudOrRelayPeer($0)) }
        let pillLabel: String = {
            if isSyncing { return L("同步中…", "Syncing…") }
            if let host { return host.online ? host.name : "\(host.name) · \(store.conciseOfflineLabel(for: host))" }
            if isDeviceFiltered {
                if activeDeviceIds.isEmpty {
                    return L("未选设备", "No Devices")
                }
                return L("\(activeDeviceIds.count)/\(store.hostDevices.count) 台设备", "\(activeDeviceIds.count)/\(store.hostDevices.count) devices")
            }
            if !online, let offlineDirect {
                return store.conciseOfflineLabel(for: offlineDirect)
            }
            return store.connectionSummary
        }()
        let pill = HStack(spacing: 5) {
            if isSyncing {
                ProgressView()
                    .scaleEffect(0.54)
                    .frame(width: 10, height: 10)
                    .tint(LeverTheme.inkTertiary)
            } else {
                Circle()
                    .fill(online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                    .frame(width: 6, height: 6)
            }
            Text(pillLabel)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(isSyncing ? LeverTheme.inkSecondary : (offlineDirect != nil && !online ? LeverTheme.inkPrimary : LeverTheme.inkTertiary))
                .lineLimit(1)
            if !isSyncing && offlineDirect != nil && !online {
                Image(systemName: "chevron.right")
                    .font(.system(size: 8.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3.5)
        .background(LeverTheme.surfaceInset)
        .clipShape(Capsule())
        .animation(.easeOut(duration: 0.2), value: isSyncing)

        if !isSyncing, let offlineDirect, !online {
            Button {
                Haptics.light()
                onReconnect(offlineDirect)
            } label: {
                pill
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("重新连接 \(offlineDirect.name)", "Reconnect \(offlineDirect.name)"))
        } else {
            pill
        }
    }
}
