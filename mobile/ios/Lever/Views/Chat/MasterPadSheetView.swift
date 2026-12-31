import SwiftUI

// MARK: - Master Working Bars (1:1 Desktop AgentWorkingBars, Motion-Safe)

struct MasterWorkingBarsView: View {
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pulse = false

    var body: some View {
        HStack(alignment: .bottom, spacing: 1.5) {
            bar(low: 4.5, high: 8.5, delay: 0.0)
            bar(low: 5.5, high: 10.0, delay: 0.16)
            bar(low: 4.5, high: 7.5, delay: 0.32)
        }
        .frame(height: 10, alignment: .bottom)
        .onAppear {
            guard !reduceMotion else { return }
            pulse = true
        }
        .accessibilityLabel(L("工作中", "Working"))
    }

    private func bar(low: CGFloat, high: CGFloat, delay: Double) -> some View {
        let minScale = max(0.2, low / max(high, 1))
        return RoundedRectangle(cornerRadius: 1, style: .continuous)
            .fill(LeverTheme.runningEmerald)
            .frame(width: 2, height: high)
            .scaleEffect(
                x: 1,
                y: reduceMotion ? 0.85 : (pulse ? 1.0 : minScale),
                anchor: .bottom
            )
            .opacity(reduceMotion ? 0.9 : (pulse ? 1.0 : 0.55))
            .animation(
                reduceMotion
                    ? nil
                    : .easeInOut(duration: 0.55).repeatForever(autoreverses: true).delay(delay),
                value: pulse
            )
    }
}

// MARK: - Mini Delegation Avatar Stack (Up to 2 Active Leads)

struct MasterMiniAvatarLeadView: View {
    let item: MasterPadItem
    let store: LeverStore
    var size: CGFloat = 17
    var ringColor: Color = LeverTheme.surface

    var body: some View {
        Group {
            if item.agentAvatarSpec != nil || item.agentAvatar != nil || (!item.isSubagent && item.remoteDeviceName == nil) {
                AgentAvatarView(
                    name: item.actorName,
                    avatar: item.agentAvatar,
                    avatarSpec: item.agentAvatarSpec,
                    deviceId: item.deviceId,
                    store: store,
                    seed: item.agentId.isEmpty ? item.id : item.agentId,
                    size: size
                )
            } else if item.remoteDeviceName != nil {
                Image(systemName: "desktopcomputer")
                    .font(.system(size: size * 0.52, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: size, height: size)
                    .background(LeverTheme.surfaceInset, in: Circle())
            } else {
                Image(systemName: "cpu")
                    .font(.system(size: size * 0.52, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: size, height: size)
                    .background(LeverTheme.surfaceInset, in: Circle())
            }
        }
        .overlay(Circle().strokeBorder(ringColor, lineWidth: 1.5))
    }
}

// MARK: - A1 Inline Row-2 Telemetry (Zero Vertical Growth inside FeedView)

struct MasterFeedRowTelemetryView: View {
    let summary: MasterPadSummary
    let store: LeverStore
    let draftPreview: String?
    let isSyncingResult: Bool

    var body: some View {
        HStack(spacing: 5) {
            if let draft = draftPreview, !draft.isEmpty {
                Text(L("[草稿]", "[Draft]"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.approvalAmber)
                    .fixedSize()
                Text(draft)
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            } else if !summary.activeTopics.isEmpty && !summary.activeDelegations.isEmpty {
                HStack(spacing: 3.5) {
                    Image(systemName: "bubble.left")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text("\(summary.activeTopics.count)")
                        .font(.system(size: 13, weight: .semibold).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text(L("话题", "topics"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .fixedSize()

                Text("·")
                    .font(.system(size: 13, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)

                HStack(spacing: 4) {
                    if !summary.avatarLeads.isEmpty {
                        HStack(spacing: -5) {
                            ForEach(summary.avatarLeads) { lead in
                                MasterMiniAvatarLeadView(item: lead, store: store, size: 17)
                            }
                        }
                    }
                    Text("\(summary.activeDelegations.count)")
                        .font(.system(size: 13, weight: .semibold).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text(L("子Agent", "subagents"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                }
            } else if !summary.activeTopics.isEmpty {
                Image(systemName: "bubble.left")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(L("\(summary.activeTopics.count) 条话题进行中", "\(summary.activeTopics.count) topics running"))
                    .font(.system(size: 13, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            } else if !summary.activeDelegations.isEmpty {
                if !summary.avatarLeads.isEmpty {
                    HStack(spacing: -5) {
                        ForEach(summary.avatarLeads) { lead in
                            MasterMiniAvatarLeadView(item: lead, store: store, size: 17)
                        }
                    }
                }
                Text(L("\(summary.activeDelegations.count) 个子Agent 执行中", "\(summary.activeDelegations.count) subagents running"))
                    .font(.system(size: 13, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            } else if !summary.unreadDoneItems.isEmpty {
                Circle()
                    .fill(LeverTheme.unreadRed)
                    .frame(width: 6, height: 6)
                Text(L("\(summary.unreadDoneItems.count) 项结果刚完成待看", "\(summary.unreadDoneItems.count) finished · unread"))
                    .font(.system(size: 13, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            } else if isSyncingResult {
                ProgressView()
                    .scaleEffect(0.54)
                    .frame(width: 11, height: 11)
                    .tint(LeverTheme.inkTertiary)
                Text(L("正在同步结果…", "Syncing result…"))
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            } else {
                Text(L("就绪 · 可直接对话或跨 Agent 委派", "Ready · Chat or delegate across Agents"))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }

            Spacer(minLength: 4)
        }
        .frame(minHeight: 22)
        .contentShape(Rectangle())
    }
}

// MARK: - A1 Right-Slot 22pt Capsule Trigger (Expanded >=44pt Hit Target)

struct MasterFeedRightPillButton: View {
    let summary: MasterPadSummary
    let action: () -> Void

    private var pillLabel: String {
        if summary.hasWaiting {
            return L("\(summary.waitingItems.count) 待批", "\(summary.waitingItems.count) waiting")
        }
        if summary.hasLive {
            return L("在办 \(summary.liveCount)", "Live \(summary.liveCount)")
        }
        return L("查看", "View")
    }

    var body: some View {
        Button {
            Haptics.light()
            action()
        } label: {
            HStack(spacing: 3.5) {
                if summary.hasWaiting {
                    Circle()
                        .fill(LeverTheme.approvalAmberDot)
                        .frame(width: 5.5, height: 5.5)
                }
                Text(pillLabel)
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                Image(systemName: "chevron.right")
                    .font(.system(size: 9, weight: .semibold))
            }
            .foregroundStyle(
                summary.hasWaiting
                    ? LeverTheme.approvalAmber
                    : (summary.hasLive ? LeverTheme.inkSecondary : LeverTheme.inkPrimary)
            )
            .padding(.horizontal, 8)
            .frame(height: 22)
            .background(
                summary.hasWaiting ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset,
                in: Capsule()
            )
            // Expand hit area silently to >=44pt without changing visual 22pt pill layout.
            .padding(.vertical, 10)
            .padding(.leading, 8)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.vertical, -10)
        .padding(.leading, -8)
        .accessibilityLabel(L("查看主助手在办任务，\(pillLabel)", "View Master live tasks, \(pillLabel)"))
    }
}

// MARK: - Native Liquid Glass "Lever 在办" Half-Sheet (Shared by FeedView & ChatDetailView)

struct MasterPadSheetView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    let deviceId: String
    let agentId: String
    let masterChatId: String?
    let masterIsPrivate: Bool
    var showOpenMasterChatAction: Bool = false
    var onOpenMasterChat: (() -> Void)? = nil
    var onOpenTopic: ((TopicRoute) -> Void)? = nil
    var onOpenProfile: (() -> Void)? = nil
    var onOpenFullConversation: ((ChatRoute) -> Void)? = nil

    @State private var filter: MasterPadFilter = .all
    @State private var showRecentDone = false
    @State private var busyApproveIds: Set<String> = []
    @State private var activePeekItem: DelegationPeekItem? = nil

    private var masterRecord: ArchiveRecord? {
        store.agentRecord(deviceId: deviceId, agentId: agentId)
    }

    private var masterName: String {
        let t = masterRecord?.title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return t.isEmpty ? "Lever" : t
    }

    private var summary: MasterPadSummary {
        MasterPadProjector.project(
            store: store,
            deviceId: deviceId,
            agentId: agentId,
            masterChatId: masterChatId,
            masterIsPrivate: masterIsPrivate
        )
    }

    private var effectiveFilter: MasterPadFilter {
        (summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0) ? filter : .all
    }

    private var filteredItems: [MasterPadItem] {
        summary.filteredVisible(by: effectiveFilter)
    }

    private var waitingItems: [MasterPadItem] {
        filteredItems.filter { $0.status == .waiting }
    }

    private var runningItems: [MasterPadItem] {
        filteredItems.filter { $0.status == .running }
    }

    private var unreadDoneItems: [MasterPadItem] {
        filteredItems.filter { $0.status == .done }
    }

    private var markableUnreadDoneItems: [MasterPadItem] {
        unreadDoneItems.filter {
            $0.unread && !$0.sessionId.isEmpty && $0.delegatedRun?.isRemote != true
        }
    }

    private var headerCountText: String {
        var parts: [String] = []
        if summary.liveCount > 0 {
            parts.append(L("\(summary.liveCount) 运行", "\(summary.liveCount) live"))
        }
        if !summary.unreadDoneItems.isEmpty {
            parts.append(L("\(summary.unreadDoneItems.count) 待看", "\(summary.unreadDoneItems.count) unread"))
        }
        return parts.joined(separator: " · ")
    }

    var body: some View {
        VStack(spacing: 0) {
            headerBar

            if (summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0) || showOpenMasterChatAction {
                filterBar
            }

            ScrollView {
                LazyVStack(alignment: .leading, spacing: 14) {
                    if filteredItems.isEmpty {
                        emptyStateView
                    } else {
                        if !waitingItems.isEmpty {
                            sectionBlock(
                                title: L("等你拍板", "Waiting for you"),
                                count: waitingItems.count,
                                isAttention: true,
                                items: waitingItems
                            )
                        }

                        if !runningItems.isEmpty {
                            sectionBlock(
                                title: L("后台进行中", "Running in background"),
                                count: runningItems.count,
                                isAttention: false,
                                items: runningItems
                            )
                        }

                        if !unreadDoneItems.isEmpty {
                            sectionBlock(
                                title: L("刚完成待看", "Completed · Unread"),
                                count: unreadDoneItems.count,
                                isAttention: false,
                                items: unreadDoneItems,
                                actionTitle: markableUnreadDoneItems.isEmpty ? nil : L("全部已读", "Mark all read"),
                                onAction: markableUnreadDoneItems.isEmpty ? nil : handleMarkAllDoneRead
                            )
                        }
                    }

                    if !summary.recentReadDoneItems.isEmpty {
                        recentClearedSection
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .task(id: "\(deviceId)|\(summary.masterChatId ?? "")") {
            if let cid = summary.masterChatId, !cid.isEmpty {
                await store.refreshChatDelegations(
                    deviceId: deviceId,
                    chatId: cid,
                    isPrivate: summary.masterIsPrivate
                )
            }
        }
        .sheet(item: $activePeekItem) { peek in
            DelegationPeekSheetView(
                store: store,
                parentDeviceId: deviceId,
                parentChatId: summary.masterChatId ?? "",
                parentIsPrivate: summary.masterIsPrivate,
                item: peek,
                onEnterFullConversation: { targetDev, target, isTopic in
                    activePeekItem = nil
                    dismiss()
                    let nextRoute = ChatRoute(
                        deviceId: targetDev,
                        agentId: target.agentId,
                        chatId: target.chatId,
                        isPrivate: false,
                        initialTopicId: isTopic ? target.sessionId : nil
                    )
                    if let onOpenFullConversation {
                        onOpenFullConversation(nextRoute)
                    } else {
                        store.pendingNavigationRoute = nextRoute
                    }
                }
            )
        }
    }

    private var headerBar: some View {
        HStack(spacing: 9) {
            AgentAvatarView(
                name: masterName,
                avatar: masterRecord?.avatar,
                avatarSpec: masterRecord?.avatarSpec,
                deviceId: deviceId,
                store: store,
                seed: "\(deviceId):\(agentId)",
                size: 26
            )

            Text(L("\(masterName) 在办", "\(masterName) Live"))
                .font(.system(size: 16.5, weight: .bold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(1)

            if !headerCountText.isEmpty {
                Text(headerCountText)
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .lineLimit(1)
            }

            Spacer(minLength: 4)

            if let onOpenProfile {
                LiquidGlassIconButton(
                    systemImage: "slider.horizontal.3",
                    accessibilityLabel: L("主助手配置", "Master settings"),
                    size: 30,
                    iconSize: 13
                ) {
                    dismiss()
                    onOpenProfile()
                }
            }

            LiquidGlassIconButton(
                systemImage: "xmark",
                accessibilityLabel: L("关闭", "Close"),
                size: 30,
                iconSize: 12
            ) {
                dismiss()
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 10)
        .overlay(alignment: .bottom) {
            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)
        }
    }

    private var filterBar: some View {
        HStack(spacing: 8) {
            if summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0 {
                HStack(spacing: 2) {
                    filterChip(.all, title: L("全部 \(summary.visibleCount)", "All \(summary.visibleCount)"))
                    filterChip(.topic, title: L("话题 \(summary.topicVisibleCount)", "Topics \(summary.topicVisibleCount)"))
                    filterChip(.delegation, title: L("子Agent \(summary.delegationVisibleCount)", "Subagents \(summary.delegationVisibleCount)"))
                }
                .padding(3)
                .background(LeverTheme.surfaceInset, in: Capsule())
            } else {
                Text(L("主助手后台并发任务", "Master background tasks"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            Spacer(minLength: 4)

            if showOpenMasterChatAction, let onOpenMasterChat {
                Button {
                    Haptics.light()
                    dismiss()
                    onOpenMasterChat()
                } label: {
                    HStack(spacing: 3) {
                        Text(L("进主对话", "Open Chat"))
                        Image(systemName: "arrow.right")
                            .font(.system(size: 10, weight: .semibold))
                    }
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 10)
                    .frame(height: 28)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 10)
        .padding(.bottom, 2)
    }

    private func filterChip(_ option: MasterPadFilter, title: String) -> some View {
        let selected = effectiveFilter == option
        return Button {
            Haptics.light()
            withAnimation(.easeOut(duration: 0.16)) {
                filter = option
            }
        } label: {
            Text(title)
                .font(.system(size: 12, weight: selected ? .semibold : .medium).monospacedDigit())
                .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                .padding(.horizontal, 10)
                .frame(height: 26)
                .background(
                    selected ? LeverTheme.segmentedThumb : Color.clear,
                    in: Capsule()
                )
        }
        .buttonStyle(.plain)
    }

    private func sectionBlock(
        title: String,
        count: Int,
        isAttention: Bool,
        items: [MasterPadItem],
        actionTitle: String? = nil,
        onAction: (() -> Void)? = nil
    ) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(isAttention ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                if actionTitle != nil {
                    Text("\(count)")
                        .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(isAttention ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                }
                Spacer()
                if let actionTitle, let onAction {
                    Button {
                        onAction()
                    } label: {
                        HStack(spacing: 3.5) {
                            Image(systemName: "checkmark")
                                .font(.system(size: 10, weight: .semibold))
                            Text(actionTitle)
                                .font(.system(size: 11.5, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .frame(height: 24)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                    }
                    .buttonStyle(.plain)
                } else {
                    Text("\(count)")
                        .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(isAttention ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                }
            }
            .padding(.horizontal, 2)

            ForEach(items) { item in
                itemCard(item, dimmed: false)
            }
        }
    }

    private func itemCard(_ item: MasterPadItem, dimmed: Bool) -> some View {
        let isBusy = busyApproveIds.contains(item.id)
        return HStack(spacing: 10) {
            itemLeadIcon(item)

            Button {
                handleOpenItem(item)
            } label: {
                VStack(alignment: .leading, spacing: 2.5) {
                    Text(item.title)
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)

                    HStack(spacing: 4) {
                        Text(item.actorName)
                            .lineLimit(1)
                        if let remote = item.remoteDeviceName, !remote.isEmpty {
                            Text("· \(remote)")
                                .lineLimit(1)
                        }
                        if !item.timeText.isEmpty {
                            Text("· \(item.timeText)")
                                .monospacedDigit()
                        }
                    }
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkSecondary)

                    if !item.summary.isEmpty && item.summary != item.title {
                        Text(item.summary)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if item.canDirectApprove {
                Button {
                    guard !isBusy else { return }
                    handleDirectApprove(item)
                } label: {
                    Group {
                        if isBusy {
                            ProgressView()
                                .controlSize(.mini)
                                .tint(LeverTheme.userBubbleInk)
                        } else {
                            Text(L("允许", "Allow"))
                                .font(.system(size: 12, weight: .semibold))
                        }
                    }
                    .foregroundStyle(LeverTheme.userBubbleInk)
                    .padding(.horizontal, 12)
                    .frame(height: 28)
                    .background(LeverTheme.userBubbleBg, in: Capsule())
                }
                .buttonStyle(.plain)
                .disabled(isBusy)
            } else {
                trailingStatusGlyph(item)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 11)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(
                    item.isWaiting ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairline,
                    lineWidth: item.isWaiting ? 0.85 : 0.5
                )
        )
        .opacity(dimmed ? 0.68 : 1.0)
    }

    @ViewBuilder
    private func itemLeadIcon(_ item: MasterPadItem) -> some View {
        if item.kind == .topic {
            Image(systemName: "bubble.left")
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 30, height: 30)
                .background(LeverTheme.surfaceInset, in: Circle())
        } else if item.agentAvatarSpec != nil || item.agentAvatar != nil || (!item.isSubagent && item.remoteDeviceName == nil) {
            AgentAvatarView(
                name: item.actorName,
                avatar: item.agentAvatar,
                avatarSpec: item.agentAvatarSpec,
                deviceId: item.deviceId,
                store: store,
                seed: item.agentId.isEmpty ? item.id : item.agentId,
                size: 30
            )
        } else if item.remoteDeviceName != nil {
            Image(systemName: "desktopcomputer")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 30, height: 30)
                .background(LeverTheme.surfaceInset, in: Circle())
        } else {
            Image(systemName: "cpu")
                .font(.system(size: 13, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 30, height: 30)
                .background(LeverTheme.surfaceInset, in: Circle())
        }
    }

    @ViewBuilder
    private func trailingStatusGlyph(_ item: MasterPadItem) -> some View {
        switch item.detailStatus {
        case .approval, .waitingReply:
            Image(systemName: "pause.circle.fill")
                .font(.system(size: 15))
                .foregroundStyle(LeverTheme.approvalAmber)
        case .needsCheck:
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 15))
                .foregroundStyle(LeverTheme.approvalAmber)
        case .running:
            MasterWorkingBarsView()
        case .queued, .paused:
            Image(systemName: "clock")
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary)
        case .done:
            if item.unread {
                Circle()
                    .fill(LeverTheme.unreadRed)
                    .frame(width: 7, height: 7)
            } else {
                Image(systemName: "checkmark")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.runningEmerald)
            }
        }
    }

    private var emptyStateView: some View {
        VStack(spacing: 8) {
            Image(systemName: "square.stack")
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(L("当前没有进行中的后台话题或子 Agent", "No active background topics or subagents"))
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 34)
    }

    private var recentClearedSection: some View {
        VStack(alignment: .leading, spacing: 7) {
            Button {
                Haptics.light()
                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                    showRecentDone.toggle()
                }
            } label: {
                HStack(spacing: 6) {
                    Text(L("近期已完成 (\(summary.recentReadDoneItems.count))", "Recently completed (\(summary.recentReadDoneItems.count))"))
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                    Image(systemName: showRecentDone ? "chevron.down" : "chevron.right")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .padding(.horizontal, 2)
                .padding(.vertical, 4)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if showRecentDone {
                ForEach(summary.recentReadDoneItems) { item in
                    itemCard(item, dimmed: true)
                }
            }
        }
        .padding(.top, 4)
    }

    private func handleMarkAllDoneRead() {
        let targets = markableUnreadDoneItems
        guard !targets.isEmpty else { return }
        Haptics.light()
        var marksByDevice: [String: [ReadMark]] = [:]
        var seenKeys = Set<String>()
        for item in targets {
            let key = "\(item.deviceId):\(item.sessionId)"
            guard seenKeys.insert(key).inserted else { continue }
            marksByDevice[item.deviceId, default: []].append(
                ReadMark(sessionId: item.sessionId, sequence: max(item.unreadSequence, 1))
            )
        }
        withAnimation(.easeOut(duration: 0.2)) {
            var showedBanner = false
            for (targetDeviceId, marks) in marksByDevice {
                store.markSessionsRead(
                    deviceId: targetDeviceId,
                    marks: marks,
                    banner: showedBanner ? nil : L("已全部标为已读", "Marked all as read")
                )
                showedBanner = true
            }
        }
    }

    private func handleOpenItem(_ item: MasterPadItem) {
        Haptics.light()
        if item.unread && !item.sessionId.isEmpty && item.delegatedRun?.isRemote != true {
            store.markSessionsRead(
                deviceId: item.deviceId,
                marks: [ReadMark(sessionId: item.sessionId, sequence: max(item.unreadSequence, 1))]
            )
        }
        if item.kind == .topic {
            if item.isOptimistic {
                dismiss()
                onOpenMasterChat?()
                return
            }
            let route = TopicRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                topicId: item.sessionId
            )
            dismiss()
            if let onOpenTopic {
                onOpenTopic(route)
            } else {
                store.pendingNavigationRoute = ChatRoute(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: route.chatId,
                    isPrivate: route.isPrivate,
                    initialTopicId: route.topicId
                )
            }
            return
        }
        if let dRun = item.delegatedRun {
            activePeekItem = DelegationPeekItem.fromRun(dRun)
        } else if !item.chatId.isEmpty && !item.sessionId.isEmpty {
            let route = TopicRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                topicId: item.sessionId
            )
            dismiss()
            onOpenTopic?(route)
        }
    }

    private func handleDirectApprove(_ item: MasterPadItem) {
        guard let req = item.directApprovalRequest else { return }
        Haptics.light()
        busyApproveIds.insert(item.id)
        let answer: RequestAnswer = {
            if let allowOpt = req.options?.first(where: { $0.allow == true }) {
                return RequestAnswer(allow: true, optionId: allowOpt.id, answers: nil)
            }
            return req.allowOnce ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
        }()
        Task {
            defer { busyApproveIds.remove(item.id) }
            if item.isRemoteApproval, let rowId = item.remoteRowId, !rowId.isEmpty, let mChatId = summary.masterChatId {
                await store.answerRemoteDelegationRequest(
                    parentDeviceId: deviceId,
                    chatId: mChatId,
                    isPrivate: summary.masterIsPrivate,
                    remoteRowId: rowId,
                    requestId: req.id,
                    answer: answer,
                    allowRun: false
                )
                store.showBanner(L("已允许：\(item.title)", "Allowed: \(item.title)"))
            } else {
                do {
                    let targetChatId = (req.chatId?.isEmpty == false) ? req.chatId! : item.chatId
                    try await store.answerRequest(
                        deviceId: item.deviceId,
                        chatId: targetChatId,
                        isPrivate: item.isPrivate,
                        request: req,
                        answer: answer,
                        allowRun: false
                    )
                    store.showBanner(L("已允许：\(item.title)", "Allowed: \(item.title)"))
                    if let mChatId = summary.masterChatId {
                        await store.refreshChatDelegations(
                            deviceId: deviceId,
                            chatId: mChatId,
                            isPrivate: summary.masterIsPrivate
                        )
                    }
                } catch {
                    store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
                }
            }
        }
    }
}
