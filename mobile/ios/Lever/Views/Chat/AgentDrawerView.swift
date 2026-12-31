import Observation
import SwiftUI
import UIKit
import WebKit

/// Right-edge slide-over drawer inside ChatDetailView & TopicDetailView displaying the current Agent's
/// unified One Chat ("主对话") entry and Topics list (active, filtered, cleared with restore, plus
/// on-demand legacy Chats fallback), with 120Hz left-swipe-to-clear.
struct AgentDrawerView: View {
    private enum DrawerTopicFilter: String, CaseIterable, Identifiable {
        case all
        case running
        case watching

        var id: String { rawValue }

        var label: String {
            switch self {
            case .all: return L("全部", "All")
            case .running: return L("运行中", "Running")
            case .watching: return L("盯盘中", "Watching")
            }
        }
    }

    @Bindable var store: LeverStore
    var works: WorksStore? = nil
    let deviceId: String
    let agentId: String
    let agentName: String
    let agentAvatar: String?
    let agentAvatarSpec: AvatarSpec?
    let currentChatId: String?
    var currentTopicId: String? = nil
    var isCurrentTopicPinned: Bool = false
    var currentTopicEvidenceCount: Int = 0
    let swipeCoordinator: SwipeRowCoordinator
    var onToggleCurrentTopicPin: (() -> Void)? = nil
    var onPinCurrentTopicEvidence: (() -> Void)? = nil
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    let onSelectMainChat: () -> Void
    let onSelectTopic: (AgentDrawerTopicItem) -> Void
    let onSelectLegacyChat: (AgentDrawerChatItem) -> Void
    let onStartNewTopic: () -> Void
    let onClose: () -> Void

    @State private var showCleared = false
    @State private var topicFilter: DrawerTopicFilter = .all
    @State private var showLegacyChatsSection: Bool? = nil
    @State private var showQuietDelegations = false
    @State private var showProfileSheet = false
    @State private var duplicateTemplate: ArchiveRecord? = nil
    @State private var renameTarget: RenameConversationTarget? = nil

    private var data: AgentDrawerData {
        store.agentDrawerData(deviceId: deviceId, agentId: agentId)
    }

    private var isViewingCanonicalMainChat: Bool {
        guard currentTopicId == nil else { return false }
        if let canonicalId = data.canonicalMainChat?.id {
            return currentChatId == nil || currentChatId == canonicalId
        }
        return currentChatId == nil || !data.legacyChats.contains(where: { $0.id == currentChatId })
    }

    private var isViewingLegacyChat: Bool {
        guard currentTopicId == nil, let cid = currentChatId, !cid.isEmpty else { return false }
        return data.legacyChats.contains(where: { $0.id == cid })
    }

    private var headerSubtitle: String {
        let rec = store.agentRecord(deviceId: deviceId, agentId: agentId)
        var parts: [String] = []
        if let m = rec?.model, !m.isEmpty {
            parts.append(compactModelDisplayName(m))
        } else if let p = rec?.provider, !p.isEmpty {
            parts.append(p)
        }
        if let rootName = rec?.workspaceRoots?.first?.displayName, !rootName.isEmpty {
            parts.append(rootName)
        }
        return parts.isEmpty ? L("点击查看配置", "Tap for settings") : parts.joined(separator: " · ")
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 16) {
                if hasCurrentTopicSection {
                    currentTopicSection
                }

                mainChatRow

                // Section 1: Active (Un-cleared) Topics
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        Text(L("话题", "Topics"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text("\(data.activeTopics.count)")
                            .font(.system(size: 11, weight: .medium).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Spacer()
                        Menu {
                            ForEach(TopicSortPreference.allCases) { option in
                                Button {
                                    Haptics.light()
                                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                        store.topicSortPreference = option
                                    }
                                } label: {
                                    if store.topicSortPreference == option {
                                        Label(option.label, systemImage: "checkmark")
                                    } else {
                                        Text(option.label)
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 3) {
                                Image(systemName: "arrow.up.arrow.down")
                                    .font(.system(size: 10, weight: .medium))
                                Text(store.topicSortPreference.label)
                                    .font(.system(size: 11, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 3)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                        .accessibilityLabel(L("话题排序方式：\(store.topicSortPreference.label)", "Topic sort order: \(store.topicSortPreference.label)"))
                    }
                    .padding(.horizontal, 4)

                    let topics = data.activeTopics
                    let running = topics.count { isBusyDrawerStatus($0.status) }
                    let watching = topics.count(where: \.hasActiveWatch)
                    if topicFilter != .all || running > 0 || watching > 0 {
                        drawerTopicFilterStrip(total: topics.count, running: running, watching: watching)
                    }

                    let visibleTopics = switch topicFilter {
                    case .all: topics
                    case .running: topics.filter { isBusyDrawerStatus($0.status) }
                    case .watching: topics.filter(\.hasActiveWatch)
                    }
                    if visibleTopics.isEmpty {
                        emptyRow(
                            topicFilter == .all
                                ? L("暂无未清理的话题", "No active Topics")
                                : L("当前筛选下暂无话题", "No Topics match this filter")
                        )
                        .transition(.opacity)
                    } else {
                        ForEach(visibleTopics) { item in
                            SwipeableAgentRow(
                                rowId: "drawer-topic:\(deviceId):\(item.id)",
                                coordinator: swipeCoordinator,
                                style: .card,
                                leadingActions: [],
                                trailingActions: topicTrailingSwipeActions(item)
                            ) {
                                topicRow(item, clearedStyle: false)
                            }
                            .transition(.opacity)
                        }
                    }
                }

                clearedToggleRow

                // Optional Section 2: Cleared Topics when toggle is ON
                if showCleared {
                    VStack(alignment: .leading, spacing: 6) {
                        sectionHeader(title: L("已清理话题", "Cleared Topics"), count: data.clearedTopics.count)
                        if data.clearedTopics.isEmpty {
                            emptyRow(L("暂无已清理的话题", "No cleared Topics"))
                                .transition(.opacity)
                        } else {
                            ForEach(data.clearedTopics) { item in
                                topicRow(item, clearedStyle: true)
                                    .transition(.opacity)
                            }
                        }
                    }
                    .padding(.top, 2)
                }

                // On-demand fallback: ONLY shown when legacy multi-chat or dedicated SharedScope delegation chats exist
                if !data.legacyChats.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        let legacyHasAttention = data.legacyChats.contains {
                            $0.hasMainUnread || $0.mainPendingCount > 0 || $0.mainIsRunning || $0.mainHasActiveWatch
                        }
                        let legacyExpanded = showLegacyChatsSection ?? (isViewingLegacyChat || legacyHasAttention)

                        Button {
                            Haptics.light()
                            swipeCoordinator.closeOpenRow()
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                showLegacyChatsSection = !legacyExpanded
                            }
                        } label: {
                            HStack(spacing: 6) {
                                Text(L("其他历史对话", "Other Past Chats"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Text("\(data.legacyChats.count)")
                                    .font(.system(size: 11, weight: .medium).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                if legacyHasAttention && !legacyExpanded {
                                    Circle()
                                        .fill(data.legacyChats.contains(where: \.hasMainUnread) ? LeverTheme.unreadRed : LeverTheme.runningEmerald)
                                        .frame(width: 6, height: 6)
                                }
                                Spacer()
                                Image(systemName: legacyExpanded ? "chevron.up" : "chevron.down")
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 4)
                            .padding(.vertical, 3)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if legacyExpanded {
                            ForEach(data.legacyChats) { item in
                                SwipeableAgentRow(
                                    rowId: "drawer-chat:\(deviceId):\(item.id)",
                                    coordinator: swipeCoordinator,
                                    style: .card,
                                    leadingActions: [],
                                    trailingActions: chatTrailingSwipeActions(item)
                                ) {
                                    chatRow(item, historyStyle: item.isHistory)
                                }
                                .transition(.opacity)
                            }
                        }
                    }
                }

                if data.quietTotalCount > 0 {
                    VStack(alignment: .leading, spacing: 8) {
                        Button {
                            Haptics.light()
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                showQuietDelegations.toggle()
                            }
                        } label: {
                            HStack(spacing: 6) {
                                Image(systemName: "arrow.triangle.branch")
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Text(L("静默后台协作", "Quiet Background Delegations"))
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text("\(data.quietTotalCount)")
                                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 1.5)
                                    .background(LeverTheme.surfaceInset, in: Capsule())
                                Spacer()
                                Image(systemName: showQuietDelegations ? "chevron.up" : "chevron.down")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 4)
                            .padding(.vertical, 4)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if showQuietDelegations {
                            ForEach(data.quietTopics) { item in
                                topicRow(item, clearedStyle: true)
                            }
                            ForEach(data.quietChats) { item in
                                chatRow(item, historyStyle: true)
                            }
                        }
                    }
                    .padding(.top, 2)
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 4)
            .padding(.bottom, 16)
        }
        .scrollIndicators(.hidden)
        .onScrollPhaseChange { _, newPhase in
            if newPhase == .interacting {
                swipeCoordinator.closeOpenRow()
            }
        }
        .task(id: "\(deviceId):\(agentId)") {
            let prewarmChats = (data.canonicalMainChat.map { [$0] } ?? []) + Array(data.legacyChats.prefix(3))
            store.prewarmDrawerSessionsFromDisk(
                deviceId: deviceId,
                topics: data.activeTopics,
                chats: prewarmChats
            )
        }
        .drawerTopBar {
            drawerHeader
        }
        .floatingBottomBar {
            bottomActionBar
        }
        .background(LeverTheme.surface)
        .sheet(isPresented: $showProfileSheet) {
            AgentProfileSheetView(
                store: store,
                deviceId: deviceId,
                agentId: agentId,
                onDuplicateRequested: { tpl in
                    duplicateTemplate = tpl
                }
            )
        }
        .sheet(item: $duplicateTemplate) { tpl in
            CreateAgentSheetView(
                store: store,
                initialDeviceId: deviceId,
                initialTemplate: tpl
            )
        }
        .sheet(item: $renameTarget) { target in
            RenameConversationSheetView(store: store, target: target)
        }
    }

    private var currentClearedTopic: AgentDrawerTopicItem? {
        guard let tid = currentTopicId, !tid.isEmpty else { return nil }
        return data.clearedTopics.first { $0.id == tid }
    }

    private var hasCurrentTopicSection: Bool {
        onToggleCurrentTopicPin != nil
            || onPinCurrentTopicEvidence != nil
            || (currentClearedTopic != nil && !showCleared)
    }

    private var currentTopicSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(L("当前话题", "Current Topic"))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.horizontal, 4)

            if onToggleCurrentTopicPin != nil || onPinCurrentTopicEvidence != nil {
                HStack(spacing: 8) {
                    if let onToggleCurrentTopicPin {
                        Button {
                            swipeCoordinator.closeOpenRow()
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                onToggleCurrentTopicPin()
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: isCurrentTopicPinned ? "pin.fill" : "pin")
                                    .font(.system(size: 12.5, weight: isCurrentTopicPinned ? .semibold : .medium))
                                    .foregroundStyle(isCurrentTopicPinned ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                Text(isCurrentTopicPinned ? L("已置顶", "Pinned") : L("置顶话题", "Pin Topic"))
                                    .font(.system(size: 13, weight: isCurrentTopicPinned ? .semibold : .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                    .minimumScaleFactor(0.85)
                            }
                            .frame(maxWidth: .infinity)
                            .frame(height: 38)
                            .padding(.horizontal, 10)
                            .background(isCurrentTopicPinned ? LeverTheme.surfacePill : LeverTheme.surfaceElevated)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .strokeBorder(isCurrentTopicPinned ? LeverTheme.hairlineStrong : LeverTheme.hairline, lineWidth: 0.5)
                            )
                            .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(isCurrentTopicPinned ? L("取消置顶话题", "Unpin Topic") : L("置顶话题", "Pin Topic"))
                    }

                    if let onPinCurrentTopicEvidence {
                        Button {
                            Haptics.light()
                            swipeCoordinator.closeOpenRow()
                            onPinCurrentTopicEvidence()
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: currentTopicEvidenceCount > 0 ? "bookmark.fill" : "bookmark")
                                    .font(.system(size: 12.5, weight: currentTopicEvidenceCount > 0 ? .semibold : .medium))
                                    .foregroundStyle(currentTopicEvidenceCount > 0 ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                Text(L("钉选状态", "Pin Status"))
                                    .font(.system(size: 13, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                    .minimumScaleFactor(0.85)
                                if currentTopicEvidenceCount > 0 {
                                    Text("\(currentTopicEvidenceCount)")
                                        .font(.system(size: 10.5, weight: .semibold).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 1.5)
                                        .background(LeverTheme.surfaceInset, in: Capsule())
                                }
                            }
                            .frame(maxWidth: .infinity)
                            .frame(height: 38)
                            .padding(.horizontal, 10)
                            .background(LeverTheme.surfaceElevated)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                            .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("钉选状态或链接", "Pin status or link"))
                    }
                }
            }

            if let clearedCurrent = currentClearedTopic, !showCleared {
                HStack(spacing: 8) {
                    Image(systemName: "archivebox")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(L("当前话题已清理", "Current Topic cleared"))
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Button {
                        store.restoreSessions(
                            deviceId: deviceId,
                            sessionIds: [clearedCurrent.id],
                            banner: L("已恢复此话题", "Topic restored")
                        )
                    } label: {
                        Text(L("恢复", "Restore"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(LeverTheme.surfacePill)
                            .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .background(LeverTheme.surfaceElevated)
                .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
                .transition(.opacity)
            }
        }
    }

    // MARK: - Header, Cleared Toggle & Native Liquid Glass Footer

    private var drawerHeader: some View {
        HStack(spacing: 10) {
            Button {
                swipeCoordinator.closeOpenRow()
                Haptics.light()
                showProfileSheet = true
            } label: {
                HStack(spacing: 10) {
                    AgentAvatarView(
                        name: agentName,
                        avatar: agentAvatar,
                        avatarSpec: agentAvatarSpec,
                        deviceId: deviceId,
                        store: store,
                        seed: "\(deviceId):\(agentId)",
                        size: 34
                    )
                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 4) {
                            Text(agentName)
                                .font(.system(size: 16, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)
                            Image(systemName: "chevron.right")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        Text(headerSubtitle)
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                    Spacer(minLength: 4)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("查看或修改 Agent 配置", "View or edit Agent settings"))

            Button {
                Haptics.light()
                onClose()
            } label: {
                drawerCloseGlyph
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("关闭侧栏", "Close drawer"))
        }
        .padding(.horizontal, 14)
        .padding(.top, 14)
        .padding(.bottom, 10)
    }

    @ViewBuilder
    private var drawerCloseGlyph: some View {
        let icon = Image(systemName: "xmark")
            .font(.system(size: 12.5, weight: .semibold))
            .foregroundStyle(LeverTheme.inkSecondary)
            .frame(width: 32, height: 32)
        if #available(iOS 26.0, *) {
            icon.glassEffect(.regular.interactive(), in: Circle())
        } else {
            icon
                .background(LeverTheme.surfaceInset, in: Circle())
        }
    }

    private func drawerTopicFilterStrip(total: Int, running: Int, watching: Int) -> some View {
        let options: [DrawerTopicFilter] = DrawerTopicFilter.allCases.filter { opt in
            switch opt {
            case .all: return true
            case .running: return running > 0 || topicFilter == .running
            case .watching: return watching > 0 || topicFilter == .watching
            }
        }
        return ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 5) {
                ForEach(options) { option in
                    let selected = topicFilter == option
                    let count: Int = {
                        switch option {
                        case .all: return total
                        case .running: return running
                        case .watching: return watching
                        }
                    }()
                    Button {
                        guard topicFilter != option else { return }
                        Haptics.light()
                        withAnimation(.spring(response: 0.24, dampingFraction: 0.88)) {
                            topicFilter = option
                        }
                    } label: {
                        HStack(spacing: 3.5) {
                            if option == .watching {
                                Image(systemName: "dot.radiowaves.left.and.right")
                                    .font(.system(size: 9.5, weight: .semibold))
                                    .foregroundStyle(selected ? LeverTheme.surface : LeverTheme.runningEmerald)
                            }
                            Text(option.label)
                                .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                            Text("\(count)")
                                .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                                .opacity(selected ? 0.85 : 0.65)
                        }
                        .foregroundStyle(selected ? LeverTheme.surface : LeverTheme.inkSecondary)
                        .padding(.horizontal, 9)
                        .frame(height: 25)
                        .background(
                            selected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset,
                            in: Capsule()
                        )
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 2)
        }
        .padding(.bottom, 2)
    }

    private var mainChatRow: some View {
        let main = data.canonicalMainChat
        let isSelected = isViewingCanonicalMainChat
        let mainWatch = main?.mainSessionId.flatMap { works?.sessionWatchSummary(device: deviceId, sessionId: $0) }
        let draftPreview = main?.draftPreview ?? data.newChatDraftPreview

        return Button {
            Haptics.light()
            swipeCoordinator.closeOpenRow()
            onSelectMainChat()
        } label: {
            HStack(spacing: 9) {
                if let mainWatch {
                    Image(systemName: "dot.radiowaves.left.and.right")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(mainWatch.hasError ? LeverTheme.unreadRed : (mainWatch.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                        .frame(width: 22)
                } else {
                    ConversationIconView(kind: isSelected ? .chatFilled : .chat, size: 15)
                        .foregroundStyle(isSelected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                        .frame(width: 22)
                }

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(L("主对话", "Main Chat"))
                            .font(.system(size: 14, weight: isSelected ? .semibold : .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)

                        if main?.mainPendingCount ?? 0 > 0 {
                            Text(L("待审批", "Approval"))
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                        } else if main?.mainIsRunning == true {
                            MasterWorkingBarsView()
                        }
                    }

                    if let draftPreview, !draftPreview.isEmpty {
                        HStack(spacing: 4) {
                            Text(L("[草稿]", "[Draft]"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .fixedSize()
                            Text(draftPreview)
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }
                    } else if let preview = main?.preview, !preview.isEmpty {
                        Text(preview)
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 4)

                if main?.hasMainUnread == true && !isSelected {
                    Circle()
                        .fill(LeverTheme.unreadRed)
                        .frame(width: 6.5, height: 6.5)
                }

                if isSelected {
                    Image(systemName: "checkmark")
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                } else {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 9.5)
            .background(isSelected ? LeverTheme.surfacePill : LeverTheme.surfaceElevated)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(isSelected ? LeverTheme.hairlineStrong : LeverTheme.hairline, lineWidth: 0.5)
            )
            .contentShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        }
        .buttonStyle(.plain)
    }

    private var clearedToggleRow: some View {
        HStack(spacing: 8) {
            Image(systemName: "archivebox")
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(L("显示已清理", "Show Cleared"))
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
            if data.clearedTotalCount > 0 {
                Text("\(data.clearedTotalCount)")
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(LeverTheme.surfaceInset, in: Capsule())
            }
            Spacer(minLength: 8)
            Toggle("", isOn: Binding(
                get: { showCleared },
                set: { next in
                    Haptics.light()
                    swipeCoordinator.closeOpenRow()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        showCleared = next
                    }
                }
            ))
            .labelsHidden()
            .tint(LeverTheme.switchTint)
        }
        .padding(.leading, 4)
        .padding(.vertical, 2)
    }

    @ViewBuilder
    private var bottomActionBar: some View {
        let canClearAny = data.clearableCount > 0
        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: 10) {
                HStack(spacing: 10) {
                    Button {
                        swipeCoordinator.closeOpenRow()
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearAgentCompleted(
                                deviceId: deviceId,
                                agentName: agentName,
                                marks: data.clearableMarks,
                                readMarks: data.clearableReadMarks,
                                hasActive: data.hasActiveSessions,
                                hasPinned: data.hasPinnedTopics,
                                hasActiveWatch: data.hasActiveWatches
                            )
                        }
                    } label: {
                        HStack(spacing: 5) {
                            Image(systemName: "archivebox")
                                .font(.system(size: 13, weight: .semibold))
                            Text(canClearAny ? L("一键清理 (\(data.clearableCount))", "Clear All (\(data.clearableCount))") : L("一键清理", "Clear All"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .lineLimit(1)
                                .minimumScaleFactor(0.85)
                        }
                        .foregroundStyle(canClearAny ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                        .frame(maxWidth: .infinity)
                        .frame(height: 44)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .glassEffect(canClearAny ? .regular.interactive() : .regular, in: Capsule())
                    .disabled(!canClearAny)
                    .accessibilityLabel(canClearAny ? L("一键清理 \(data.clearableCount) 个已完成会话", "Clear \(data.clearableCount) completed sessions") : L("暂无可清理的已完成会话", "No completed sessions to clear"))

                    Button {
                        Haptics.light()
                        swipeCoordinator.closeOpenRow()
                        onStartNewTopic()
                    } label: {
                        HStack(spacing: 5) {
                            ConversationIconView(kind: .topic, size: 13.5)
                            Text(L("新话题", "New Topic"))
                                .font(.system(size: 13.5, weight: .medium))
                                .lineLimit(1)
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 16)
                        .frame(height: 44)
                        .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .glassEffect(.regular.interactive(), in: Capsule())
                    .accessibilityLabel(L("发起新话题", "Start a new Topic"))
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 8)
            .padding(.bottom, 10)
        } else {
            HStack(spacing: 10) {
                Button {
                    swipeCoordinator.closeOpenRow()
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                        store.clearAgentCompleted(
                            deviceId: deviceId,
                            agentName: agentName,
                            marks: data.clearableMarks,
                            readMarks: data.clearableReadMarks,
                            hasActive: data.hasActiveSessions,
                            hasPinned: data.hasPinnedTopics,
                            hasActiveWatch: data.hasActiveWatches
                        )
                    }
                } label: {
                    HStack(spacing: 5) {
                        Image(systemName: "archivebox")
                            .font(.system(size: 13, weight: .semibold))
                        Text(canClearAny ? L("一键清理 (\(data.clearableCount))", "Clear All (\(data.clearableCount))") : L("一键清理", "Clear All"))
                            .font(.system(size: 13.5, weight: .semibold))
                            .lineLimit(1)
                            .minimumScaleFactor(0.85)
                    }
                    .foregroundStyle(canClearAny ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(.ultraThinMaterial, in: Capsule())
                    .overlay(
                        Capsule()
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
                    .shadow(color: Color.black.opacity(0.08), radius: 10, x: 0, y: 3)
                    .opacity(canClearAny ? 1 : 0.65)
                }
                .buttonStyle(.plain)
                .disabled(!canClearAny)
                .accessibilityLabel(canClearAny ? L("一键清理 \(data.clearableCount) 个已完成会话", "Clear \(data.clearableCount) completed sessions") : L("暂无可清理的已完成会话", "No completed sessions to clear"))

                Button {
                    Haptics.light()
                    swipeCoordinator.closeOpenRow()
                    onStartNewTopic()
                } label: {
                    HStack(spacing: 5) {
                        ConversationIconView(kind: .topic, size: 13.5)
                        Text(L("新话题", "New Topic"))
                            .font(.system(size: 13.5, weight: .medium))
                            .lineLimit(1)
                    }
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 16)
                    .frame(height: 44)
                    .background(.ultraThinMaterial, in: Capsule())
                    .overlay(
                        Capsule()
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .shadow(color: Color.black.opacity(0.06), radius: 8, x: 0, y: 2)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("发起新话题", "Start a new Topic"))
            }
            .padding(.horizontal, 14)
            .padding(.top, 8)
            .padding(.bottom, 12)
        }
    }

    // MARK: - Swipe Actions (Feed-Aligned Left-Swipe-to-Clear)

    private func topicTrailingSwipeActions(_ item: AgentDrawerTopicItem) -> [SwipeActionItem] {
        if item.isOptimistic { return [] }
        if item.canClear {
            return [
                SwipeActionItem(
                    id: "clear-topic",
                    title: L("清理", "Clear"),
                    fullSwipeTitle: L("松手清理", "Release to clear"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: .sweepOut,
                    action: {
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearSingleTopic(
                                deviceId: deviceId,
                                topicId: item.id,
                                unreadSequence: item.unreadSequence
                            )
                        }
                    }
                )
            ]
        } else if item.hasActiveWatch && !isBusyDrawerStatus(item.status) {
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
        } else if item.isPinned && !isBusyDrawerStatus(item.status) {
            return [
                SwipeActionItem(
                    id: "clear-topic-pinned",
                    title: L("已置顶", "Pinned"),
                    systemImage: "pin.fill",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("已置顶的话题暂不支持清理，点击图钉或长按可取消置顶", "Pinned Topics can't be cleared. Tap the pin or long-press to unpin."))
                    }
                )
            ]
        } else if item.hasDraft && !isBusyDrawerStatus(item.status) {
            return [
                SwipeActionItem(
                    id: "clear-topic-draft",
                    title: L("有草稿", "Draft"),
                    systemImage: "pencil.line",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("有未发送草稿的话题暂不支持清理", "Topics with unsent drafts can't be cleared."))
                    }
                )
            ]
        } else {
            return [
                SwipeActionItem(
                    id: "clear-topic-busy",
                    title: busyDrawerActionTitle(item.status),
                    systemImage: "archivebox",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.clearSingleTopic(
                            deviceId: deviceId,
                            topicId: item.id,
                            unreadSequence: item.unreadSequence
                        )
                    }
                )
            ]
        }
    }

    private func chatTrailingSwipeActions(_ item: AgentDrawerChatItem) -> [SwipeActionItem] {
        if !item.clearMarks.isEmpty {
            let willLeaveActiveList = item.clearsCompletely && (showCleared || item.id != currentChatId)
            return [
                SwipeActionItem(
                    id: "clear-chat",
                    title: L("清理", "Clear"),
                    fullSwipeTitle: L("松手清理", "Release to clear"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: willLeaveActiveList ? .sweepOut : .returnHome,
                    action: {
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearSessions(
                                deviceId: deviceId,
                                marks: item.clearMarks,
                                alsoMarkRead: item.clearReadMarks
                            )
                        }
                    }
                )
            ]
        } else if item.hasAnyPending || item.hasAnyRunning {
            return [
                SwipeActionItem(
                    id: "clear-chat-busy",
                    title: item.hasAnyPending ? L("待审批", "Approval") : L("运行中", "Running"),
                    systemImage: "archivebox",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("运行中的会话或话题暂不支持清理", "Running chats or Topics can't be cleared."))
                    }
                )
            ]
        } else if item.hasAnyDraft {
            return [
                SwipeActionItem(
                    id: "clear-chat-draft",
                    title: L("有草稿", "Draft"),
                    systemImage: "pencil.line",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("有未发送草稿的会话暂不支持清理", "Chats with unsent drafts can't be cleared."))
                    }
                )
            ]
        } else if item.hasAnyActiveWatch {
            return [
                SwipeActionItem(
                    id: "clear-chat-watched",
                    title: L("盯盘中", "Watching"),
                    systemImage: "dot.radiowaves.left.and.right",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("包含活跃盯盘的会话不会被清理，请先暂停或停止盯盘", "Chats with active watches won't be cleared. Pause or stop the watch first."))
                    }
                )
            ]
        } else if item.hasPinnedTopics {
            return [
                SwipeActionItem(
                    id: "clear-chat-pinned",
                    title: L("已置顶", "Pinned"),
                    systemImage: "pin.fill",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("已置顶的话题不会被清理", "Pinned Topics won't be cleared."))
                    }
                )
            ]
        } else {
            return [
                SwipeActionItem(
                    id: "clear-chat-empty",
                    title: L("已清空", "Cleared"),
                    systemImage: "checkmark.circle",
                    background: LeverTheme.surfaceInset,
                    foreground: LeverTheme.inkTertiary,
                    labelColor: LeverTheme.inkTertiary,
                    action: {
                        store.showBanner(L("暂无可清理的已完成会话", "No completed sessions to clear."))
                    }
                )
            ]
        }
    }

    // MARK: - Section & Rows

    private func sectionHeader(title: String, count: Int) -> some View {
        HStack(spacing: 6) {
            Text(title)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text("\(count)")
                .font(.system(size: 11, weight: .medium).monospacedDigit())
                .foregroundStyle(LeverTheme.inkTertiary)
            Spacer()
        }
        .padding(.horizontal, 4)
    }

    private func emptyRow(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12.5))
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.horizontal, 10)
            .padding(.vertical, 10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(LeverTheme.surfaceElevated.opacity(0.7))
            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    private func topicRow(_ item: AgentDrawerTopicItem, clearedStyle: Bool) -> some View {
        let isCurrent = item.id == currentTopicId
        let watchSummary = works?.sessionWatchSummary(device: deviceId, sessionId: item.id)
        return HStack(spacing: 8) {
            Button {
                Haptics.light()
                swipeCoordinator.closeOpenRow()
                if item.isOptimistic {
                    if currentTopicId != nil {
                        onSelectMainChat()
                    } else {
                        onClose()
                    }
                } else {
                    onSelectTopic(item)
                }
            } label: {
                HStack(spacing: 8) {
                    if let watchSummary {
                        Image(systemName: "dot.radiowaves.left.and.right")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(watchSummary.hasError ? LeverTheme.unreadRed : (watchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                    } else {
                        Circle()
                            .fill(topicDotColor(item, cleared: clearedStyle))
                            .frame(width: 6.5, height: 6.5)
                    }

                    VStack(alignment: .leading, spacing: 2.5) {
                        HStack(spacing: 5) {
                            Text(item.title)
                                .font(.system(size: 13.5, weight: (isCurrent || item.isUnread) ? .semibold : .medium))
                                .foregroundStyle(clearedStyle ? LeverTheme.inkSecondary : LeverTheme.inkPrimary)
                                .lineLimit(1)
                            if let badge = item.sourceBadge, !badge.isEmpty {
                                Text(badge)
                                    .font(.system(size: 9.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                                    .padding(.horizontal, 5)
                                    .padding(.vertical, 1)
                                    .background(LeverTheme.surfaceInset, in: Capsule())
                            }
                        }

                        HStack(spacing: 5) {
                            if item.status == "approval" {
                                Text(L("待审批", "Approval"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                                if item.hasDraft {
                                    Text(L("· 草稿", "· Draft"))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.approvalAmber)
                                }
                            } else if item.status == "unknown" {
                                Text(L("需确认", "Needs check"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                                if item.hasDraft {
                                    Text(L("· 草稿", "· Draft"))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.approvalAmber)
                                }
                            } else if item.status == "syncing" {
                                Text(L("同步中…", "Syncing…"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                if item.hasDraft {
                                    Text(L("· 草稿", "· Draft"))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.approvalAmber)
                                }
                            } else if item.status == "running" {
                                Text(L("运行中", "Running"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.runningEmerald)
                                if item.hasDraft {
                                    Text(L("· 草稿", "· Draft"))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.approvalAmber)
                                }
                            } else if item.status == "queued" {
                                Text(L("排队中", "Queued"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                if item.hasDraft {
                                    Text(L("· 草稿", "· Draft"))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.approvalAmber)
                                }
                            } else if let draftPreview = item.draftPreview, !draftPreview.isEmpty {
                                Text(L("[草稿]", "[Draft]"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                                    .fixedSize()
                                Text(draftPreview)
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            } else if let watchSummary {
                                Text(L("盯盘 · \(SessionWatchFormatting.compactStatusLabel(for: watchSummary))", "Watch · \(SessionWatchFormatting.compactStatusLabel(for: watchSummary))"))
                                    .font(.system(size: 11, weight: .medium).monospacedDigit())
                                    .foregroundStyle(watchSummary.hasError ? LeverTheme.unreadRed : (watchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                                    .lineLimit(1)
                            } else {
                                Text(item.chatTitle)
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                            if !item.timeText.isEmpty && (isBusyDrawerStatus(item.status) || !item.hasDraft) {
                                Text("· \(item.timeText)")
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }

                    Spacer(minLength: 4)

                    if item.isUnread {
                        Circle()
                            .fill(LeverTheme.unreadRed)
                            .frame(width: 6.5, height: 6.5)
                    } else if isCurrent {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .bold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if clearedStyle {
                Button {
                    store.restoreSessions(deviceId: deviceId, sessionIds: [item.id], banner: L("已恢复话题「\(item.title)」", "Restored Topic “\(item.title)”"))
                } label: {
                    Text(L("恢复", "Restore"))
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(LeverTheme.surfacePill)
                        .clipShape(Capsule())
                }
                .buttonStyle(.plain)
            } else if item.isPinned {
                Button {
                    swipeCoordinator.closeOpenRow()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        store.toggleTopicPin(
                            deviceId: deviceId,
                            topicId: item.id,
                            title: item.title
                        )
                    }
                } label: {
                    Image(systemName: "pin.fill")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .frame(width: 26, height: 22)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("取消置顶话题「\(item.title)」", "Unpin Topic “\(item.title)”"))
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 9)
        .background(isCurrent ? LeverTheme.surfaceInset : (clearedStyle ? LeverTheme.surfaceElevated.opacity(0.6) : LeverTheme.surfaceElevated))
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(isCurrent ? LeverTheme.hairlineStrong : LeverTheme.hairline, lineWidth: 0.5)
        )
        .contextMenu {
            if !item.isOptimistic {
                if let watch = watchSummary?.primaryWatch, let onOpenAutomationPlan {
                    Button {
                        onClose()
                        onOpenAutomationPlan(PlanRoute(deviceId: deviceId, planId: watch.id))
                    } label: {
                        Label(L("查看盯盘自动化", "View Watch Automation"), systemImage: "dot.radiowaves.left.and.right")
                    }
                }
                if store.hasNativeOwner(deviceId),
                   store.devices.first(where: { $0.id == deviceId })?.node?.readOnlyFs != true {
                    Button {
                        renameTarget = RenameConversationTarget(
                            deviceId: deviceId,
                            chatId: item.chatId,
                            isPrivate: item.isPrivate,
                            topicId: item.id,
                            currentTitle: item.title
                        )
                    } label: {
                        Label(L("重命名话题", "Rename Topic"), systemImage: "pencil")
                    }
                }
                Button {
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        store.toggleTopicPin(
                            deviceId: deviceId,
                            topicId: item.id,
                            title: item.title
                        )
                    }
                } label: {
                    Label(
                        item.isPinned ? L("取消置顶", "Unpin") : L("置顶话题", "Pin Topic"),
                        systemImage: item.isPinned ? "pin.slash" : "pin"
                    )
                }
                if let dk = item.draftKey {
                    Button(role: .destructive) {
                        let cKey = store.chatKey(deviceId: deviceId, chatId: item.chatId, isPrivate: item.isPrivate)
                        store.discardComposerDraft(forKey: dk, topicChatKey: cKey)
                    } label: {
                        Label(L("放弃草稿", "Discard Draft"), systemImage: "trash")
                    }
                }
                if clearedStyle {
                    Button {
                        store.restoreSessions(deviceId: deviceId, sessionIds: [item.id], banner: L("已恢复话题「\(item.title)」", "Restored Topic “\(item.title)”"))
                    } label: {
                        Label(L("恢复话题", "Restore Topic"), systemImage: "arrow.uturn.backward")
                    }
                } else if item.canClear {
                    Button {
                        withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                            store.clearSingleTopic(
                                deviceId: deviceId,
                                topicId: item.id,
                                unreadSequence: item.unreadSequence
                            )
                        }
                    } label: {
                        Label(L("清理话题", "Clear Topic"), systemImage: "archivebox")
                    }
                }
            }
        }
    }

    private func chatRow(_ item: AgentDrawerChatItem, historyStyle: Bool) -> some View {
        let isCurrent = item.id == currentChatId && currentTopicId == nil
        let mainWatchSummary = item.mainSessionId.flatMap { works?.sessionWatchSummary(device: deviceId, sessionId: $0) }
        return Button {
            Haptics.light()
            swipeCoordinator.closeOpenRow()
            onSelectLegacyChat(item)
        } label: {
            HStack(spacing: 8) {
                if let mainWatchSummary {
                    Image(systemName: "dot.radiowaves.left.and.right")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(mainWatchSummary.hasError ? LeverTheme.unreadRed : (mainWatchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                        .frame(width: 18)
                } else {
                    ConversationIconView(kind: isCurrent ? .chatFilled : .chat, size: 14)
                        .foregroundStyle(isCurrent ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                        .frame(width: 18)
                }

                VStack(alignment: .leading, spacing: 2.5) {
                    HStack(spacing: 5) {
                        Text(item.title)
                            .font(.system(size: 13.5, weight: (isCurrent || item.hasMainUnread) ? .semibold : .medium))
                            .foregroundStyle(historyStyle ? LeverTheme.inkSecondary : LeverTheme.inkPrimary)
                            .lineLimit(1)
                        if let badge = item.sourceBadge, !badge.isEmpty {
                            Text(badge)
                                .font(.system(size: 9.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                    }

                    HStack(spacing: 5) {
                        if !historyStyle && item.mainPendingCount > 0 {
                            Text(L("主对话待审批", "Main Chat awaiting approval"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                            if item.hasDraft {
                                Text(L("· 草稿", "· Draft"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                            }
                        } else if !historyStyle && item.mainIsRunning {
                            Text(L("主对话运行中", "Main Chat running"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.runningEmerald)
                            if item.hasDraft {
                                Text(L("· 草稿", "· Draft"))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                            }
                        } else if !historyStyle, let draftPreview = item.draftPreview, !draftPreview.isEmpty {
                            Text(L("[草稿]", "[Draft]"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .fixedSize()
                            Text(draftPreview)
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        } else if let mainWatchSummary {
                            Text(L("主对话盯盘 · \(SessionWatchFormatting.compactStatusLabel(for: mainWatchSummary))", "Main watch · \(SessionWatchFormatting.compactStatusLabel(for: mainWatchSummary))"))
                                .font(.system(size: 11, weight: .medium).monospacedDigit())
                                .foregroundStyle(mainWatchSummary.hasError ? LeverTheme.unreadRed : (mainWatchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
                                .lineLimit(1)
                        } else {
                            if item.topicCount > 0 {
                                let topicLabel = (!historyStyle && item.activeTopicCount > 0 && item.activeTopicCount < item.topicCount)
                                    ? L("\(item.topicCount) 话题 · \(item.activeTopicCount) 未清理", "\(item.topicCount) \(item.topicCount == 1 ? "Topic" : "Topics") · \(item.activeTopicCount) active")
                                    : L("\(item.topicCount) 话题", item.topicCount == 1 ? "1 Topic" : "\(item.topicCount) Topics")
                                Text(topicLabel)
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                            if !item.timeText.isEmpty {
                                Text(item.topicCount > 0 ? "· \(item.timeText)" : item.timeText)
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }
                }

                Spacer(minLength: 4)

                if item.hasMainUnread {
                    Circle()
                        .fill(LeverTheme.unreadRed)
                        .frame(width: 6.5, height: 6.5)
                } else if isCurrent {
                    Image(systemName: "checkmark")
                        .font(.system(size: 11, weight: .bold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.horizontal, 10)
        .padding(.vertical, 9)
        .background(isCurrent ? LeverTheme.surfaceInset : (historyStyle ? LeverTheme.surfaceElevated.opacity(0.6) : LeverTheme.surfaceElevated))
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(isCurrent ? LeverTheme.hairlineStrong : LeverTheme.hairline, lineWidth: 0.5)
        )
        .contextMenu {
            if let watch = mainWatchSummary?.primaryWatch, let onOpenAutomationPlan {
                Button {
                    onClose()
                    onOpenAutomationPlan(PlanRoute(deviceId: deviceId, planId: watch.id))
                } label: {
                    Label(L("查看盯盘自动化", "View Watch Automation"), systemImage: "dot.radiowaves.left.and.right")
                }
            }
            if store.hasNativeOwner(deviceId),
               store.devices.first(where: { $0.id == deviceId })?.node?.readOnlyFs != true {
                Button {
                    renameTarget = RenameConversationTarget(
                        deviceId: deviceId,
                        chatId: item.id,
                        isPrivate: item.isPrivate,
                        topicId: nil,
                        currentTitle: item.title
                    )
                } label: {
                    Label(L("重命名对话", "Rename Chat"), systemImage: "pencil")
                }
            }
            if let dk = item.draftKey {
                Button(role: .destructive) {
                    store.discardComposerDraft(forKey: dk)
                } label: {
                    Label(L("放弃草稿", "Discard Draft"), systemImage: "trash")
                }
            }
            if !item.clearMarks.isEmpty {
                Button {
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.88)) {
                        store.clearSessions(
                            deviceId: deviceId,
                            marks: item.clearMarks,
                            alsoMarkRead: item.clearReadMarks
                        )
                    }
                } label: {
                    Label(L("清理此对话已完成会话", "Clear Completed Sessions"), systemImage: "archivebox")
                }
            }
        }
    }

    private func isBusyDrawerStatus(_ status: String) -> Bool {
        status == "approval" || status == "unknown" || status == "running" || status == "queued" || status == "syncing"
    }

    private func busyDrawerActionTitle(_ status: String) -> String {
        switch status {
        case "approval": return L("待审批", "Approval")
        case "unknown": return L("需确认", "Needs check")
        case "syncing": return L("同步中", "Syncing")
        case "queued": return L("排队中", "Queued")
        default: return L("运行中", "Running")
        }
    }

    private func topicDotColor(_ item: AgentDrawerTopicItem, cleared: Bool) -> Color {
        if cleared { return LeverTheme.inkTertiary.opacity(0.45) }
        switch item.status {
        case "approval", "unknown": return LeverTheme.approvalAmberDot
        case "running": return LeverTheme.runningEmerald
        case "queued": return LeverTheme.inkSecondary
        case "syncing": return LeverTheme.inkTertiary
        case "unread": return LeverTheme.inkPrimary
        default: return item.hasDraft ? LeverTheme.approvalAmberDot : LeverTheme.inkTertiary.opacity(0.65)
        }
    }
}

private extension View {
    @ViewBuilder
    func drawerTopBar<Bar: View>(@ViewBuilder content: () -> Bar) -> some View {
        if #available(iOS 26.0, *) {
            self
                .scrollEdgeEffectStyle(.soft, for: .top)
                .safeAreaBar(edge: .top, spacing: 0) {
                    content()
                }
        } else {
            self
                .safeAreaInset(edge: .top, spacing: 0) {
                    content()
                        .background(LeverTheme.surface)
                }
        }
    }
}

// MARK: - Isolated 120fps Interactive Right-Edge Drawer Controller & Overlay

/// Isolated `@Observable` drawer state controller shared by `ChatDetailView` and `TopicDetailView`.
/// Per-property observation guarantees that 120Hz `progress` updates ONLY invalidate
/// `DrawerBackdropView` and `DrawerSlideModifier` — never the underlying conversation timeline,
/// `RightEdgeDrawerOverlay`, or `AgentDrawerView`.
@Observable
@MainActor
final class RightEdgeDrawerController {
    static let drawerWidth: CGFloat = 312

    /// Low-frequency logical open state (observed only by pop-guard & hit-testing leaf views).
    var isOpen: Bool = false
    /// Low-frequency mount state (observed only by `RightEdgeDrawerOverlay`).
    var isPresented: Bool = false
    /// Low-frequency drag state (flips only on pan begin/end).
    var isDragging: Bool = false
    /// High-frequency 120Hz motion progress (observed ONLY by `DrawerBackdropView` & `DrawerSlideModifier`).
    var progress: CGFloat = 0

    @ObservationIgnored var dragStartProgress: CGFloat = 0
    @ObservationIgnored private var animationGeneration: Int = 0
    @ObservationIgnored let swipeCoordinator = SwipeRowCoordinator()

    init() {
        swipeCoordinator.isInteractionEnabled = { [weak self] in
            guard let self else { return false }
            return self.isOpen && !self.isDragging && self.progress >= 0.99
        }
    }

    func open(initialVelocity: Double = 0, haptic: Bool = false) {
        animationGeneration &+= 1
        let gen = animationGeneration
        if haptic {
            Haptics.light()
        }
        if !isPresented {
            var tx = Transaction()
            tx.disablesAnimations = true
            withTransaction(tx) {
                progress = 0
                isPresented = true
                isOpen = true
            }
            DispatchQueue.main.async { [weak self] in
                guard let self, self.animationGeneration == gen, self.isOpen, !self.isDragging else { return }
                withAnimation(.interpolatingSpring(duration: 0.28, bounce: 0.0, initialVelocity: initialVelocity)) {
                    self.progress = 1
                }
            }
        } else {
            isOpen = true
            withAnimation(.interpolatingSpring(duration: 0.28, bounce: 0.0, initialVelocity: initialVelocity)) {
                progress = 1
            }
        }
    }

    func close(
        fast: Bool = false,
        initialVelocity: Double = 0,
        completion: (() -> Void)? = nil
    ) {
        swipeCoordinator.closeOpenRow()
        animationGeneration &+= 1
        let gen = animationGeneration

        if !isPresented || progress <= 0.001 {
            isOpen = false
            progress = 0
            isPresented = false
            completion?()
            return
        }

        let duration: Double = fast ? 0.19 : 0.26
        isOpen = false
        withAnimation(
            .interpolatingSpring(duration: duration, bounce: 0.0, initialVelocity: initialVelocity),
            completionCriteria: .logicallyComplete
        ) {
            progress = 0
        } completion: { [weak self] in
            guard let self, self.animationGeneration == gen else { return }
            if !self.isOpen && !self.isDragging && self.progress <= 0.001 {
                self.isPresented = false
            }
            completion?()
        }
    }

    fileprivate func handlePanBegan(onDismissKeyboard: () -> Void, onFlushDrafts: () -> Void) {
        animationGeneration &+= 1
        swipeCoordinator.closeOpenRow()
        isDragging = true
        let start: CGFloat = isOpen ? (progress > 0.001 ? progress : 1) : progress
        dragStartProgress = start
        if start < 0.05 {
            onDismissKeyboard()
            onFlushDrafts()
        }
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            isPresented = true
            progress = start
        }
    }

    fileprivate func handlePanDelta(_ deltaX: CGFloat) {
        let clamped = max(0, min(1, progress - deltaX / Self.drawerWidth))
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            progress = clamped
        }
    }

    fileprivate func handlePanEnded(_ deltaX: CGFloat, velocityX: CGFloat) {
        let current = max(0, min(1, progress - deltaX / Self.drawerWidth))
        var tx = Transaction()
        tx.disablesAnimations = true
        withTransaction(tx) {
            progress = current
        }
        isDragging = false

        let targetOpen: Bool
        if velocityX < -350 {
            targetOpen = true
        } else if velocityX > 350 {
            targetOpen = false
        } else if dragStartProgress > 0.5 {
            targetOpen = current > 0.72
        } else {
            targetOpen = current > 0.26
        }

        let target: CGFloat = targetOpen ? 1 : 0
        let remaining = target - current
        let progressVelocity = -velocityX / Self.drawerWidth
        let initialVelocity: Double
        if abs(remaining) > 0.04 {
            initialVelocity = max(-6, min(12, Double(progressVelocity / remaining)))
        } else {
            initialVelocity = 0
        }

        if targetOpen {
            open(initialVelocity: initialVelocity, haptic: !isOpen)
        } else {
            close(fast: false, initialVelocity: initialVelocity)
        }
    }
}

/// Isolated leaf view that suspends native left-edge swipe-back only while the right drawer is open,
/// without ever invalidating `ChatDetailView` or `TopicDetailView`.
struct DrawerInteractivePopGuard: View {
    let controller: RightEdgeDrawerController

    var body: some View {
        InteractivePopEnabler(isEnabled: !controller.isOpen)
    }
}

/// Isolated dimmed backdrop observing ONLY `controller.progress`, `controller.isOpen`, and `controller.isDragging`.
private struct DrawerBackdropView: View {
    let controller: RightEdgeDrawerController
    let onTap: () -> Void

    var body: some View {
        Color.black
            .opacity(0.32 * Double(controller.progress))
            .ignoresSafeArea()
            .allowsHitTesting(controller.isOpen || controller.isDragging)
            .onTapGesture(perform: onTap)
    }
}

/// Isolated 120Hz translation & lightweight edge shadow modifier observing ONLY `controller.progress`
/// so `AgentDrawerView` performs 0 SwiftUI re-evaluations while dragging or animating.
private struct DrawerSlideModifier: ViewModifier {
    let controller: RightEdgeDrawerController
    let drawerWidth: CGFloat

    func body(content: Content) -> some View {
        let p = controller.progress
        content
            .overlay(alignment: .leading) {
                LinearGradient(
                    colors: [.clear, Color.black.opacity(0.14 * Double(p))],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .frame(width: 18)
                .ignoresSafeArea()
                .offset(x: -18)
                .allowsHitTesting(false)
            }
            .offset(x: (1 - p) * drawerWidth)
    }
}

/// Isolated hit-testing gate observing ONLY `controller.isOpen`.
private struct DrawerHitTestingModifier: ViewModifier {
    let controller: RightEdgeDrawerController

    func body(content: Content) -> some View {
        content.allowsHitTesting(controller.isOpen)
    }
}

/// Shared stepless interactive drawer overlay for ChatDetailView & TopicDetailView.
/// Delegates motion state to `RightEdgeDrawerController` so 120Hz dragging & closing never
/// re-evaluate the underlying timeline or `AgentDrawerView`.
struct RightEdgeDrawerOverlay: View {
    let controller: RightEdgeDrawerController
    let store: LeverStore
    var works: WorksStore? = nil
    let deviceId: String
    let agentId: String
    let agentName: String
    let agentAvatar: String?
    let agentAvatarSpec: AvatarSpec?
    let currentChatId: String?
    var currentTopicId: String? = nil
    var isCurrentTopicPinned: Bool = false
    var currentTopicEvidenceCount: Int = 0
    let onDismissKeyboard: () -> Void
    var onToggleCurrentTopicPin: (() -> Void)? = nil
    var onPinCurrentTopicEvidence: (() -> Void)? = nil
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    let onSelectMainChat: () -> Void
    let onSelectTopic: (AgentDrawerTopicItem) -> Void
    let onSelectLegacyChat: (AgentDrawerChatItem) -> Void
    let onStartNewTopic: () -> Void

    var body: some View {
        ZStack(alignment: .trailing) {
            if controller.isPresented {
                DrawerBackdropView(controller: controller) {
                    controller.close()
                }
                .zIndex(20)

                AgentDrawerView(
                    store: store,
                    works: works,
                    deviceId: deviceId,
                    agentId: agentId,
                    agentName: agentName,
                    agentAvatar: agentAvatar,
                    agentAvatarSpec: agentAvatarSpec,
                    currentChatId: currentChatId,
                    currentTopicId: currentTopicId,
                    isCurrentTopicPinned: isCurrentTopicPinned,
                    currentTopicEvidenceCount: currentTopicEvidenceCount,
                    swipeCoordinator: controller.swipeCoordinator,
                    onToggleCurrentTopicPin: onToggleCurrentTopicPin,
                    onPinCurrentTopicEvidence: onPinCurrentTopicEvidence,
                    onOpenAutomationPlan: onOpenAutomationPlan,
                    onSelectMainChat: onSelectMainChat,
                    onSelectTopic: onSelectTopic,
                    onSelectLegacyChat: onSelectLegacyChat,
                    onStartNewTopic: onStartNewTopic,
                    onClose: {
                        controller.close()
                    }
                )
                .frame(width: RightEdgeDrawerController.drawerWidth)
                .modifier(DrawerSlideModifier(controller: controller, drawerWidth: RightEdgeDrawerController.drawerWidth))
                .modifier(DrawerHitTestingModifier(controller: controller))
                .zIndex(30)
            }
        }
        .background(
            DrawerPanGestureInstaller(
                controller: controller,
                onDismissKeyboard: onDismissKeyboard,
                onFlushDrafts: {
                    store.flushComposerDrafts()
                }
            )
        )
    }
}

private struct DrawerPanGestureInstaller: UIViewControllerRepresentable {
    let controller: RightEdgeDrawerController
    let onDismissKeyboard: () -> Void
    let onFlushDrafts: () -> Void

    func makeUIViewController(context: Context) -> DrawerPanGestureController {
        let vc = DrawerPanGestureController()
        apply(to: vc)
        return vc
    }

    func updateUIViewController(_ uiViewController: DrawerPanGestureController, context: Context) {
        apply(to: uiViewController)
        uiViewController.installIfNeeded()
    }

    static func dismantleUIViewController(_ uiViewController: DrawerPanGestureController, coordinator: ()) {
        uiViewController.uninstall()
    }

    private func apply(to vc: DrawerPanGestureController) {
        vc.drawerController = controller
        vc.onDismissKeyboard = onDismissKeyboard
        vc.onFlushDrafts = onFlushDrafts
    }
}

private final class DrawerPanGestureController: UIViewController, UIGestureRecognizerDelegate {
    weak var drawerController: RightEdgeDrawerController?
    var onDismissKeyboard: () -> Void = {}
    var onFlushDrafts: () -> Void = {}

    private weak var installedView: UIView?
    private var touchStartX: CGFloat = 0
    private weak var touchView: UIView?
    private var didBeginPan = false

    private lazy var panGesture: UIPanGestureRecognizer = {
        let recognizer = HorizontalFailFastPanGestureRecognizer(target: self, action: #selector(handlePan(_:)))
        recognizer.delegate = self
        recognizer.maximumNumberOfTouches = 1
        recognizer.cancelsTouchesInView = true
        recognizer.delaysTouchesBegan = false
        recognizer.delaysTouchesEnded = false
        recognizer.shouldFailFastForVertical = { [weak self] in
            MainActor.assumeIsolated {
                guard let drawer = self?.drawerController else { return true }
                return drawer.progress <= 0.01 || drawer.progress >= 0.99
            }
        }
        recognizer.shouldFailFastForRightward = { [weak self] in
            MainActor.assumeIsolated {
                guard let drawer = self?.drawerController else { return false }
                return !(drawer.isOpen || drawer.progress > 0.01)
            }
        }
        return recognizer
    }()

    override func loadView() {
        let container = UIView()
        container.backgroundColor = .clear
        container.isUserInteractionEnabled = false
        view = container
    }

    override func didMove(toParent parent: UIViewController?) {
        super.didMove(toParent: parent)
        installIfNeeded()
    }

    override func viewDidAppear(_ animated: Bool) {
        super.viewDidAppear(animated)
        installIfNeeded()
    }

    deinit {
        uninstall()
    }

    func installIfNeeded() {
        guard let targetView = resolveScreenContainerView() else { return }
        if installedView === targetView { return }
        uninstall()
        targetView.addGestureRecognizer(panGesture)
        installedView = targetView
    }

    func uninstall() {
        installedView?.removeGestureRecognizer(panGesture)
        installedView = nil
    }

    private func resolveScreenContainerView() -> UIView? {
        if let nav = navigationController {
            var cur: UIViewController? = self
            while let vc = cur {
                if vc.parent === nav {
                    return vc.view
                }
                cur = vc.parent
            }
        }
        return parent?.view ?? view.superview
    }

    @objc private func handlePan(_ recognizer: UIPanGestureRecognizer) {
        MainActor.assumeIsolated {
            guard let host = installedView, let drawer = drawerController else { return }
            switch recognizer.state {
            case .began:
                didBeginPan = true
                recognizer.setTranslation(.zero, in: host)
                drawer.handlePanBegan(onDismissKeyboard: onDismissKeyboard, onFlushDrafts: onFlushDrafts)
            case .changed:
                guard didBeginPan else { return }
                let deltaX = recognizer.translation(in: host).x
                recognizer.setTranslation(.zero, in: host)
                drawer.handlePanDelta(deltaX)
            case .ended, .cancelled:
                guard didBeginPan else { return }
                didBeginPan = false
                let deltaX = recognizer.translation(in: host).x
                let velocityX = recognizer.velocity(in: host).x
                drawer.handlePanEnded(deltaX, velocityX: velocityX)
            default:
                break
            }
        }
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === panGesture,
                  let host = installedView,
                  let drawer = drawerController else { return true }
            touchStartX = touch.location(in: host).x
            touchView = touch.view
            let drawerActive = drawer.isOpen || drawer.progress > 0.01
            if !drawerActive && touchStartX < 44 {
                return false
            }
            if isInsideInteractiveControl(touch.view, drawerActive: drawerActive) {
                return false
            }
            return true
        }
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === panGesture,
                  let host = installedView,
                  let drawer = drawerController else { return false }
            let vel = panGesture.velocity(in: host)
            let trans = panGesture.translation(in: host)
            let dx = abs(vel.x) > 1 ? vel.x : trans.x
            let dy = abs(vel.y) > 1 ? vel.y : trans.y
            let drawerActive = drawer.isOpen || drawer.progress > 0.01

            if drawerActive {
                guard abs(dx) > abs(dy) * 1.1 else { return false }
                if drawer.isOpen && drawer.progress >= 0.99 {
                    return dx > 0
                }
                return true
            } else {
                guard dx < 0 else { return false }
                let isFromRightEdge = touchStartX >= host.bounds.width - 44
                let horizontalRatio: CGFloat = isFromRightEdge ? 1.15 : 1.5
                guard abs(dx) > abs(dy) * horizontalRatio else { return false }
                if !isFromRightEdge && hasHorizontalScrollRoomToRight(from: touchView) {
                    return false
                }
                if !isFromRightEdge && isScrollViewDecelerating(from: touchView) {
                    return false
                }
                return true
            }
        }
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRequireFailureOf otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === panGesture,
                  let drawer = drawerController,
                  drawer.isOpen && drawer.progress >= 0.99 else {
                return false
            }
            // When the drawer is fully open, give row-swipe first refusal so left-swiping a row
            // clears it and right-swiping an already-open row closes that row before dismissing the drawer.
            return otherGestureRecognizer.name == SwipeRowCoordinator.panGestureName
        }
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === panGesture, let drawer = drawerController else { return false }
            let drawerActive = drawer.isOpen || drawer.progress > 0.01

            if otherGestureRecognizer.name == SwipeRowCoordinator.panGestureName {
                return drawerActive && !(drawer.isOpen && drawer.progress >= 0.99)
            }

            if let scrollView = otherGestureRecognizer.view as? UIScrollView,
               otherGestureRecognizer === scrollView.panGestureRecognizer {
                if drawerActive {
                    return !scrollView.isDecelerating
                }
                if isInsideInteractiveControl(scrollView, drawerActive: false) {
                    return false
                }
                let hostWidth = installedView?.bounds.width ?? 0
                if touchStartX >= hostWidth - 44 {
                    return true
                }
                let isHorizontallyScrollable = scrollView.contentSize.width > scrollView.bounds.width + 2
                return !isHorizontallyScrollable && !scrollView.isDecelerating
            }

            if drawerActive, let nav = navigationController {
                if otherGestureRecognizer === nav.interactivePopGestureRecognizer {
                    return true
                }
                if #available(iOS 26.0, *),
                   otherGestureRecognizer === nav.interactiveContentPopGestureRecognizer {
                    return true
                }
            }

            return false
        }
    }

    private func isInsideInteractiveControl(_ view: UIView?, drawerActive: Bool) -> Bool {
        var cur = view
        while let v = cur {
            if v is UISwitch || v is UISlider {
                return true
            }
            if !drawerActive, (v is UITextField || v is UITextView || v is WKWebView) {
                return true
            }
            cur = v.superview
        }
        return false
    }

    private func hasHorizontalScrollRoomToRight(from view: UIView?) -> Bool {
        var cur = view
        while let v = cur {
            if let sv = v as? UIScrollView, sv.isScrollEnabled {
                let maxOffsetX = sv.contentSize.width - sv.bounds.width + sv.adjustedContentInset.right
                if maxOffsetX > 2 && sv.contentOffset.x < maxOffsetX - 2 {
                    return true
                }
            }
            cur = v.superview
        }
        return false
    }

    private func isScrollViewDecelerating(from view: UIView?) -> Bool {
        var cur = view
        while let v = cur {
            if let sv = v as? UIScrollView, sv.isDecelerating {
                return true
            }
            cur = v.superview
        }
        return false
    }
}
