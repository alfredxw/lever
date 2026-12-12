import Observation
import SwiftUI

enum NavDestination: Hashable {
    case chat(ChatRoute)
    case topic(TopicRoute)
    case note(NoteRoute)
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
    var searchPresentation: SearchPresentationState
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void

    @State private var manuallyCollapsedAgentIds: Set<String> = []
    @State private var manuallyExpandedAgentIds: Set<String> = []
    @State private var selectedDeviceId: String? = nil
    @State private var isReordering = false
    @State private var swipeCoordinator = SwipeRowCoordinator()
    @State private var headerScrollState = FeedHeaderScrollState()
    @State private var showCreateAgentSheet = false
    @State private var showAdminAccessGuide = false
    @State private var duplicateAgentContext: (deviceId: String, template: ArchiveRecord)? = nil
    @State private var editingProfileTarget: ProfileSheetTarget? = nil
    @State private var reconnectTargetDevice: DeviceInfo? = nil

    private struct ProfileSheetTarget: Identifiable {
        let deviceId: String
        let agentId: String
        var id: String { "\(deviceId):\(agentId)" }
    }

    private var hasMultipleDevices: Bool {
        store.hostDevices.count > 1
    }

    private var activeSelectedDeviceId: String? {
        guard let id = selectedDeviceId,
              store.hostDevices.contains(where: { $0.id == id }) else {
            return nil
        }
        return id
    }

    private var allRows: [AgentFeedRow] {
        guard let deviceId = activeSelectedDeviceId else {
            return store.cachedFeedRows
        }
        return store.cachedFeedRows.filter { $0.device.id == deviceId }
    }

    private var displayedUnreadCount: Int {
        guard let deviceId = activeSelectedDeviceId else {
            return store.cachedTotalUnread
        }
        return unreadCount(forDevice: deviceId)
    }

    private func unreadCount(forDevice deviceId: String) -> Int {
        store.cachedFeedRows
            .filter { $0.device.id == deviceId }
            .reduce(0) { $0 + $1.unreadSessionCount }
    }

    private func isAgentTopicsExpanded(_ row: AgentFeedRow) -> Bool {
        guard !row.activeTopics.isEmpty else { return false }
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
        let rows = allRows
        let pinnedSet = Set(store.pinnedAgentKeys)
        let canReorderRows = rows.count >= 2
        let lastRowId = rows.last?.id
        let showDeviceBadge = hasMultipleDevices && activeSelectedDeviceId == nil
        let isManualSort = store.agentSortPreference == .manual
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

                        if rows.isEmpty {
                            emptyFeedView
                                .padding(.top, 72)
                                .padding(.horizontal, 24)
                        } else {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)

                            ForEach(rows) { row in
                                let expanded = isAgentTopicsExpanded(row)
                                AgentWeChatGroupView(
                                    store: store,
                                    row: row,
                                    isPinned: pinnedSet.contains(row.id),
                                    isManualSort: isManualSort,
                                    canReorder: canReorderRows,
                                    isTopicsExpanded: expanded,
                                    showDeviceBadge: showDeviceBadge,
                                    swipeCoordinator: swipeCoordinator,
                                    onOpenChat: {
                                        swipeCoordinator.closeOpenRow()
                                        openAgent(row, topicId: nil)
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
                    feedHeader
                }
                .modifier(SoftBottomScrollEdgeModifier())
            }
        }
        .onChange(of: store.hostDevices) { _, hosts in
            if let current = selectedDeviceId, !hosts.contains(where: { $0.id == current }) {
                selectedDeviceId = nil
            }
        }
        .onChange(of: allRows.count) { _, count in
            if isReordering && count < 2 {
                isReordering = false
            }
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

    private var feedHeader: some View {
        FeedSearchHeaderContainer(
            searchPresentation: searchPresentation,
            scrollState: headerScrollState
        ) {
            HStack(alignment: .center, spacing: 6) {
                Text(L("聊天", "Chats"))
                    .font(.system(size: 27, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .fixedSize()

                connectionDotPill
                    .layoutPriority(-1)

                Spacer(minLength: 4)

                FeedHeaderActionsView(
                    scrollState: headerScrollState,
                    displayedUnreadCount: displayedUnreadCount,
                    topicsExpanded: store.homeTopicsExpanded,
                    onOpenSearch: openCollapsedHeaderSearch,
                    onMarkAllRead: {
                        swipeCoordinator.closeOpenRow()
                        store.markAllRead(deviceId: activeSelectedDeviceId)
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
                    onCreateAgent: triggerCreateAgent
                )
            }
        } deviceStrip: {
            if hasMultipleDevices {
                DeviceFilterStrip(
                    hosts: store.hostDevices,
                    selectedDeviceId: $selectedDeviceId,
                    unreadCount: { unreadCount(forDevice: $0) },
                    onSelect: { swipeCoordinator.closeOpenRow() }
                )
            }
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

            if hasMultipleDevices {
                DeviceFilterStrip(
                    hosts: store.hostDevices,
                    selectedDeviceId: $selectedDeviceId,
                    unreadCount: { unreadCount(forDevice: $0) }
                )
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

    @ViewBuilder
    private var connectionDotPill: some View {
        let isSyncing = store.isShowingFeedSyncIndicator
        let online = store.hostDevices.contains(where: \.online)
        let offlineDirect = store.firstOfflineDirectDevice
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
            Text(isSyncing ? L("同步中…", "Syncing…") : store.connectionSummary)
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
                reconnectTargetDevice = offlineDirect
            } label: {
                pill
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("重新连接 \(offlineDirect.name)", "Reconnect \(offlineDirect.name)"))
        } else {
            pill
        }
    }

    private var emptyFeedView: some View {
        let selectedHost = activeSelectedDeviceId.flatMap { id in store.hostDevices.first { $0.id == id } }
        return VStack(spacing: 10) {
            Image(systemName: "message")
                .font(.system(size: 32, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(selectedHost.map { L("「\($0.name)」暂无已开放的 Agent 对话", "No shared Agent chats on \"\($0.name)\"") } ?? L("暂无已开放的 Agent 对话", "No shared Agent chats yet"))
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(L("在电脑端开放 Agent，或直接在移动端新建第一个 Agent", "Share an Agent on Desktop, or create your first Agent here"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)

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
            if selectedHost != nil {
                Button(L("查看全部设备", "Show All Devices")) {
                    Haptics.light()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        selectedDeviceId = nil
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
        .frame(maxWidth: .infinity)
    }

    // MARK: - Navigation Helpers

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
        } else if chatIdOverride == nil && store.shouldDefaultToAllTopics(deviceId: row.device.id, agentId: row.agentId) {
            onOpenChat(ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: nil,
                isPrivate: false,
                initialTopicId: nil,
                scope: .allTopics
            ))
        } else {
            onOpenChat(ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: chatId,
                isPrivate: isPrivate,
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
private struct FeedHeaderActionsView: View {
    var scrollState: FeedHeaderScrollState
    let displayedUnreadCount: Int
    let topicsExpanded: Bool
    let onOpenSearch: () -> Void
    let onMarkAllRead: () -> Void
    let onToggleTopics: () -> Void
    let onCreateAgent: () -> Void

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
private struct FeedSearchHeaderContainer<TitleRow: View, DeviceStrip: View>: View {
    var searchPresentation: SearchPresentationState
    var scrollState: FeedHeaderScrollState
    @ViewBuilder let titleRow: () -> TitleRow
    @ViewBuilder let deviceStrip: () -> DeviceStrip

    var body: some View {
        let isExpanded = searchPresentation.isExpanded
        let isMounted = searchPresentation.isMounted

        VStack(spacing: 10) {
            titleRow()
                .opacity(isExpanded ? 0 : 1)
                .offset(y: isExpanded ? -10 : 0)
                .animation(
                    isExpanded ? .easeOut(duration: 0.14) : .easeIn(duration: 0.22),
                    value: isExpanded
                )

            deviceStrip()
                .opacity(isMounted ? 0 : 1)
        }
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
    let row: AgentFeedRow
    let isPinned: Bool
    let isManualSort: Bool
    let canReorder: Bool
    let isTopicsExpanded: Bool
    let showDeviceBadge: Bool
    let swipeCoordinator: SwipeRowCoordinator
    let onOpenChat: () -> Void
    let onOpenTopic: (ActiveTopicCue) -> Void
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

    private var trailingSwipeActions: [SwipeActionItem] {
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
        } else if row.isRunning || row.pendingApprovalCount > 0 {
            return [
                SwipeActionItem(
                    id: "clear-busy",
                    title: L("运行中", "Running"),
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
        [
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
        } else if cue.isPinned && cue.status != "approval" && cue.status != "running" && cue.status != "syncing" {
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
        } else if cue.hasDraft && cue.status != "approval" && cue.status != "running" && cue.status != "syncing" {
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
                    title: cue.status == "approval" ? L("待审批", "Pending") : (cue.status == "syncing" ? L("同步中", "Syncing") : L("运行中", "Running")),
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

                            if row.unreadSessionCount > 0 {
                                UnreadBadgePill(count: row.unreadSessionCount)
                                    .offset(x: 4, y: -3)
                            }
                        }
                    }
                    .buttonStyle(.plain)

                    VStack(alignment: .leading, spacing: 4) {
                        // Row 1: Name + Pin + Optional Device Tag + Right-aligned Timestamp
                        Button(action: onOpenChat) {
                            HStack(alignment: .firstTextBaseline, spacing: 6) {
                                Text(row.name)
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)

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

                        // Row 2: Status + Preview + Independent right-aligned Topic fold/unfold pill
                        HStack(alignment: .center, spacing: 6) {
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

                            if !row.activeTopics.isEmpty {
                                Button(action: onToggleTopics) {
                                    HStack(spacing: 3) {
                                        Text("\(row.activeTopics.count)")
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
                                .accessibilityLabel(isTopicsExpanded ? L("收起 \(row.name) 的话题", "Collapse topics for \(row.name)") : L("展开 \(row.name) 的话题", "Expand topics for \(row.name)"))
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
                    if !row.activeTopics.isEmpty {
                        Button {
                            onToggleTopics()
                        } label: {
                            Label(
                                isTopicsExpanded ? L("收起话题", "Collapse Topics") : L("展开话题", "Expand Topics"),
                                systemImage: isTopicsExpanded ? "chevron.up" : "chevron.down"
                            )
                        }
                    }
                }
            }
            .zIndex(1)

            // Smooth in-place expandable sub-topics clipped strictly below the Agent row
            // so expansion emerges from the fold seam rather than flying over the Agent item.
            if !row.activeTopics.isEmpty {
                VStack(spacing: 0) {
                    if isTopicsExpanded {
                        VStack(spacing: 5) {
                            ForEach(row.activeTopics) { cue in
                                SwipeableAgentRow(
                                    rowId: "topic:\(row.device.id):\(cue.id)",
                                    coordinator: swipeCoordinator,
                                    style: .compact,
                                    leadingActions: topicLeadingSwipeActions(cue),
                                    trailingActions: topicTrailingSwipeActions(cue)
                                ) {
                                    Button {
                                        onOpenTopic(cue)
                                    } label: {
                                        HStack(spacing: 7) {
                                            if cue.status == "syncing" {
                                                ProgressView()
                                                    .scaleEffect(0.5)
                                                    .frame(width: 10, height: 10)
                                                    .tint(LeverTheme.inkTertiary)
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
                                            } else if cue.hasDraft {
                                                Text(L("草稿", "Draft"))
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.approvalAmber)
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
                                        if cue.isUnread && cue.unreadSequence > 0 {
                                            Button {
                                                store.markSessionsRead(
                                                    deviceId: row.device.id,
                                                    marks: [ReadMark(sessionId: cue.id, sequence: cue.unreadSequence)],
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

    private func subTopicDotColor(_ cue: ActiveTopicCue) -> Color {
        switch cue.status {
        case "approval": return LeverTheme.approvalAmberDot
        case "running": return LeverTheme.runningEmerald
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
