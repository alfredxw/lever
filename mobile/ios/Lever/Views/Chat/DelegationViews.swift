import SwiftUI

// MARK: - Peek Sheet Presentation Model

struct DelegationPeekItem: Identifiable, Equatable {
    let target: DelegationTargetSpec
    var remoteRowId: String? = nil
    var delegatedRun: DelegatedRunSpec? = nil

    var id: String {
        if let row = remoteRowId, !row.isEmpty { return "remote:\(row)" }
        return "\(target.deviceId ?? ""):\(target.sessionId):\(target.runId)"
    }

    static func fromRun(_ item: DelegatedRunSpec) -> DelegationPeekItem {
        DelegationPeekItem(
            target: item.asTargetSpec,
            remoteRowId: item.remoteRowId,
            delegatedRun: item
        )
    }

    static func fromReceipt(_ receipt: DelegationReceiptSpec) -> DelegationPeekItem {
        DelegationPeekItem(
            target: DelegationTargetSpec(
                chatId: receipt.chatId,
                sessionId: receipt.sessionId,
                runId: receipt.runId,
                topic: receipt.topic,
                hubId: receipt.hubId,
                spaceId: receipt.spaceId,
                deviceId: receipt.deviceId,
                deviceName: receipt.deviceName,
                agentId: receipt.agentId,
                agentName: receipt.agentName,
                title: receipt.title ?? receipt.agentName
            ),
            remoteRowId: nil,
            delegatedRun: nil
        )
    }
}

// MARK: - Auto-Wake Delegation Receipts Banner (Replaces User Bubble)

struct DelegationReceiptsBannerView: View {
    let receipts: [DelegationReceiptSpec]
    let parentDeviceId: String?
    let store: LeverStore?
    var onPeekReceipt: ((DelegationReceiptSpec) -> Void)? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize

    @State private var expanded = false

    var body: some View {
        let showCollapsedToggle = receipts.count > 2 && !expanded
        let visibleReceipts = showCollapsedToggle ? Array(receipts.prefix(1)) : receipts

        VStack(alignment: .leading, spacing: 6) {
            ForEach(visibleReceipts) { rec in
                receiptCard(rec)
            }

            if receipts.count > 2 {
                Button {
                    Haptics.light()
                    beginInlineResize()
                    expanded.toggle()
                } label: {
                    HStack(spacing: 4) {
                        Text(expanded ? L("收起其余回传结果", "Collapse replies") : L("展开全部 \(receipts.count) 条结果", "Show all \(receipts.count) results"))
                            .font(.system(size: 11.5, weight: .medium))
                        Image(systemName: "chevron.down")
                            .font(.system(size: 9.5, weight: .semibold))
                            .rotationEffect(.degrees(expanded ? 180 : 0))
                            .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: expanded)
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.leading, 4)
                }
                .buttonStyle(.plain)
            }
        }
    }

    private func receiptCard(_ rec: DelegationReceiptSpec) -> some View {
        let targetDev = (rec.deviceId?.isEmpty == false) ? rec.deviceId : parentDeviceId
        let agentRec = (targetDev != nil && store != nil)
            ? store?.agentRecord(deviceId: targetDev!, agentId: rec.agentId)
            : nil
        let isFailed = rec.status == "failed" || !(rec.error ?? "").isEmpty
        let summaryText = ((rec.error?.isEmpty == false) ? rec.error : rec.summary)?
            .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""

        return Button {
            Haptics.light()
            onPeekReceipt?(rec)
        } label: {
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 7) {
                    Image(systemName: "arrow.turn.down.left")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)

                    AgentAvatarView(
                        name: rec.agentName,
                        avatar: agentRec?.avatar,
                        avatarSpec: agentRec?.avatarSpec,
                        deviceId: targetDev,
                        store: store,
                        seed: rec.agentId,
                        size: 20
                    )

                    Text(rec.subagentModel ?? rec.agentName)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)

                    if let dName = rec.deviceName, !dName.isEmpty {
                        Text(dName)
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 5)
                            .padding(.vertical, 1.5)
                            .background(Capsule().fill(LeverTheme.surfaceInset))
                    }

                    Text(isFailed ? L("任务失败", "Task failed") : L("已回传结果", "Result returned"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(isFailed ? LeverTheme.unreadRed : LeverTheme.inkSecondary)

                    Spacer(minLength: 4)

                    if onPeekReceipt != nil {
                        Image(systemName: "arrow.up.right")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }

                if !summaryText.isEmpty {
                    Text(stripMarkdownPreview(summaryText))
                        .font(.system(size: 12))
                        .foregroundStyle(isFailed ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)
                }
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 9)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(LeverTheme.surfaceElevated)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
        }
        .buttonStyle(.plain)
    }
}

// MARK: - Created Agent Inline Result Card (`agent_create` MCP Tool)

struct CreatedAgentsListView: View {
    let items: [CreatedAgentRef]
    let deviceId: String?
    let store: LeverStore?
    var onOpenAgentChat: ((CreatedAgentRef) -> Void)? = nil
    var onInspectAgent: ((CreatedAgentRef) -> Void)? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(items) { item in
                let rec = (deviceId != nil && store != nil)
                    ? store?.agentRecord(deviceId: deviceId!, agentId: item.agentId)
                    : nil
                Button {
                    Haptics.light()
                    onOpenAgentChat?(item)
                } label: {
                    HStack(spacing: 10) {
                        AgentAvatarView(
                            name: rec?.title ?? item.name,
                            avatar: rec?.avatar,
                            avatarSpec: rec?.avatarSpec,
                            deviceId: deviceId,
                            store: store,
                            seed: item.agentId,
                            size: 32
                        )
                        VStack(alignment: .leading, spacing: 2) {
                            HStack(spacing: 6) {
                                Text(rec?.title ?? item.name)
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                Text(L("新建 Agent", "New Agent"))
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(LeverTheme.runningEmerald)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 1.5)
                                    .background(Capsule().fill(LeverTheme.runningEmeraldSoft))
                            }
                            if let desc = rec?.description, !desc.isEmpty {
                                Text(desc)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                            }
                        }
                        Spacer()
                        Text(L("开始对话", "Start Chat"))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
                }
                .buttonStyle(.plain)
                .contextMenu {
                    if let onOpenAgentChat {
                        Button {
                            onOpenAgentChat(item)
                        } label: {
                            Label(L("发起对话", "Start Chat"), image: "IconChat")
                        }
                    }
                    if let onInspectAgent {
                        Button {
                            onInspectAgent(item)
                        } label: {
                            Label(L("Agent 配置", "Agent Settings"), systemImage: "slider.horizontal.3")
                        }
                    }
                }
            }
        }
    }
}

// MARK: - Created Topic Inline Result Card (`lever topic create`)

struct CreatedTopicsListView: View {
    let items: [CreatedTopicRef]
    var onOpenTopic: ((CreatedTopicRef) -> Void)? = nil

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ForEach(items) { item in
                Button {
                    Haptics.light()
                    onOpenTopic?(item)
                } label: {
                    HStack(spacing: 10) {
                        ZStack {
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(LeverTheme.surfaceInset)
                                .frame(width: 30, height: 30)
                            ConversationIconView(kind: .topic, size: 15)
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        VStack(alignment: .leading, spacing: 2) {
                            Text(item.title)
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(2)
                                .multilineTextAlignment(.leading)
                            Text(L("已创建话题", "Topic created"))
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        Spacer(minLength: 6)
                        Text(L("打开", "Open"))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
                }
                .buttonStyle(.plain)
            }
        }
    }
}

// MARK: - Standalone Topic Opening Brief Card

struct TopicOpeningCardView: View, Equatable {
    let opening: TopicOpening
    let sessionId: String
    var deviceId: String? = nil
    var store: LeverStore? = nil
    var agentId: String = ""
    var agentRoots: [WorkspaceRoot] = []
    var primaryRootId: String? = nil
    var onOpenOrigin: ((TopicOpening) -> Void)? = nil

    static func == (lhs: TopicOpeningCardView, rhs: TopicOpeningCardView) -> Bool {
        lhs.opening == rhs.opening
            && lhs.sessionId == rhs.sessionId
            && lhs.deviceId == rhs.deviceId
            && lhs.agentId == rhs.agentId
            && lhs.agentRoots == rhs.agentRoots
            && lhs.primaryRootId == rhs.primaryRootId
    }

    private var device: DeviceInfo? {
        guard let deviceId else { return nil }
        return store?.devices.first { $0.id == deviceId }
    }

    var body: some View {
        let brief = opening.trimmedBrief
        if !brief.isEmpty {
            VStack(alignment: .leading, spacing: 10) {
                HStack(spacing: 6) {
                    ConversationIconView(kind: .topic, size: 13.5)
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(L("话题摘要", "Topic Brief"))
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer(minLength: 8)
                    if let originSessionId = opening.originSessionId, !originSessionId.isEmpty, let onOpenOrigin {
                        Button {
                            Haptics.light()
                            onOpenOrigin(opening)
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "arrow.uturn.backward")
                                    .font(.system(size: 10.5, weight: .semibold))
                                Text(L("回到来源", "Back to Source"))
                                    .font(.system(size: 11.5, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 4)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                        .buttonStyle(.plain)
                    }
                }

                MarkdownTextView(
                    text: brief,
                    foreground: LeverTheme.inkPrimary,
                    fullTurnText: brief,
                    enableTextMenu: true
                )
                .equatable()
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
            .environment(
                \.leverMarkdownMedia,
                MarkdownMediaLoader(
                    space: store?.activeSpace?.id,
                    device: deviceId,
                    agentId: agentId.isEmpty ? nil : agentId,
                    roots: agentRoots,
                    primaryRootId: primaryRootId,
                    runId: (opening.originRunId?.isEmpty == false ? opening.originRunId : nil) ?? sessionId,
                    canAccessWorkspace: NodeAction.workspace.unavailable(on: device) == nil,
                    pipeline: ["workspace", "admin"].contains(device?.node?.accessLevel ?? "") ? store?.media.pipeline : nil
                )
            )
        }
    }
}

// MARK: - Forked Topic Inherited Context Card

struct InheritedContextCardView: View {
    let handoff: SessionHandoff
    let sessionId: String
    let deviceId: String
    let store: LeverStore
    let agentName: String
    let hasOwnRuns: Bool
    var onOpenOrigin: ((SessionHandoff) -> Void)? = nil

    @State private var expanded = false
    @State private var loading = false
    @State private var loadError: String? = nil
    @State private var inherited: InheritedRunsResponse? = nil

    private var heading: String {
        let count = handoff.turnCount ?? inherited?.total ?? 0
        if count > 0 {
            return L("已继承 \(count) 轮上下文", count == 1 ? "Inherited 1 turn of context" : "Inherited \(count) turns of context")
        }
        return L("已继承上游上下文", "Inherited prior context")
    }

    private var modeLabel: String? {
        switch handoff.mode {
        case "native": return L("原生继承", "Native")
        case "handoff": return L("记录交接", "Handoff")
        default: return nil
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            VStack(alignment: .leading, spacing: 0) {
                HStack(spacing: 8) {
                    Button {
                        Haptics.light()
                        withAnimation(.easeInOut(duration: 0.18)) {
                            expanded.toggle()
                        }
                        if expanded && inherited == nil && !loading {
                            Task { await loadInherited() }
                        }
                    } label: {
                        HStack(spacing: 6) {
                            Image(systemName: "chevron.right")
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .rotationEffect(.degrees(expanded ? 90 : 0))
                            Image(systemName: "arrow.triangle.branch")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text(heading)
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)
                            if let modeLabel {
                                Text("· \(modeLabel)")
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                            Spacer(minLength: 4)
                        }
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)

                    if let onOpenOrigin, !handoff.sessionId.isEmpty {
                        Button {
                            Haptics.light()
                            onOpenOrigin(handoff)
                        } label: {
                            HStack(spacing: 3) {
                                Image(systemName: "arrow.uturn.backward")
                                    .font(.system(size: 10, weight: .semibold))
                                Text(L("原会话", "Source"))
                                    .font(.system(size: 11.5, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 4)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 9)

                if expanded {
                    Divider().overlay(LeverTheme.hairline)
                    VStack(alignment: .leading, spacing: 12) {
                        if loading {
                            HStack(spacing: 6) {
                                ProgressView().scaleEffect(0.75)
                                Text(L("正在加载上下文…", "Loading context…"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        } else if let loadError {
                            Text(loadError)
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.unreadRed)
                        } else if let inherited {
                            if inherited.truncated == true {
                                Text(L("仅展示最近 \(inherited.runs.count) / \(inherited.total) 轮", "Showing latest \(inherited.runs.count) of \(inherited.total) turns"))
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            if inherited.runs.isEmpty {
                                Text(L("暂无可展示的上游对话内容", "No prior dialogue to display"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            } else {
                                ForEach(inherited.runs, id: \.id) { run in
                                    let reply = (run.items ?? [])
                                        .filter { $0.kind == "text" }
                                        .compactMap(\.text)
                                        .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
                                        .filter { !$0.isEmpty }
                                        .joined(separator: "\n\n")
                                    VStack(alignment: .leading, spacing: 6) {
                                        if !run.input.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                            Text(run.input)
                                                .font(.system(size: 13))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .padding(.horizontal, 10)
                                                .padding(.vertical, 7)
                                                .frame(maxWidth: .infinity, alignment: .leading)
                                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                                        }
                                        if !reply.isEmpty {
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(agentName)
                                                    .font(.system(size: 11, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                                Text(reply)
                                                    .font(.system(size: 13))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .fixedSize(horizontal: false, vertical: true)
                                            }
                                        }
                                    }
                                    .padding(.leading, 10)
                                    .overlay(alignment: .leading) {
                                        Rectangle()
                                            .fill(LeverTheme.hairlineStrong)
                                            .frame(width: 2)
                                    }
                                }
                            }
                        }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(LeverTheme.surfaceElevated)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
            )

            if hasOwnRuns {
                HStack(spacing: 8) {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    Text(L("从此处分叉", "Forked here"))
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }
                .padding(.top, 2)
            }
        }
    }

    private func loadInherited() async {
        loading = true
        loadError = nil
        do {
            inherited = try await store.fetchInheritedRuns(deviceId: deviceId, sessionId: sessionId)
        } catch {
            loadError = error.localizedDescription
        }
        loading = false
    }
}

// MARK: - Inline Outgoing Delegated Collaborator Cards + Forwarded Approvals

struct InlineDelegatedTasksView: View, Equatable {
    let runs: [DelegatedRunSpec]
    let localChildRequestsByRun: [String: [ArchiveRecord]]
    let parentDeviceId: String?
    let store: LeverStore?
    let isBusy: Bool
    var onPeek: ((DelegatedRunSpec) -> Void)? = nil
    var onStop: ((DelegatedRunSpec) -> Void)? = nil
    var onAnswerLocalChild: ((ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil
    var onAnswerRemoteChild: ((DelegatedRunSpec, ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil

    static func == (lhs: InlineDelegatedTasksView, rhs: InlineDelegatedTasksView) -> Bool {
        lhs.runs == rhs.runs
            && lhs.localChildRequestsByRun == rhs.localChildRequestsByRun
            && lhs.parentDeviceId == rhs.parentDeviceId
            && lhs.isBusy == rhs.isBusy
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(runs) { item in
                delegatedCard(for: item)
            }
        }
    }

    private func delegatedCard(for item: DelegatedRunSpec) -> some View {
        let targetDev = (item.deviceId?.isEmpty == false) ? item.deviceId : parentDeviceId
        let agentRec = (targetDev != nil && store != nil)
            ? store?.agentRecord(deviceId: targetDev!, agentId: item.agentId)
            : nil
        let localPending = (localChildRequestsByRun[item.runId] ?? []).filter { $0.status == "pending" }
        let remotePending = item.remoteRequestRecords.filter { $0.status == "pending" }
        let hasPending = !localPending.isEmpty || !remotePending.isEmpty || item.status == "waiting_user"
        let active = isActiveRunStatus(item.status)
        let failed = item.status == "failed"

        return VStack(alignment: .leading, spacing: 8) {
            VStack(alignment: .leading, spacing: 7) {
                HStack(spacing: 8) {
                    AgentAvatarView(
                        name: item.displayAgentName,
                        avatar: agentRec?.avatar,
                        avatarSpec: agentRec?.avatarSpec,
                        deviceId: targetDev,
                        store: store,
                        seed: item.agentId,
                        size: 24
                    )

                    VStack(alignment: .leading, spacing: 1.5) {
                        HStack(spacing: 5) {
                            Text(item.displayAgentName)
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)

                            if let dName = item.deviceName, !dName.isEmpty {
                                HStack(spacing: 2.5) {
                                    Image(systemName: "desktopcomputer")
                                        .font(.system(size: 8.5))
                                    Text(dName)
                                        .font(.system(size: 10, weight: .medium))
                                }
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1.5)
                                .background(Capsule().fill(LeverTheme.surfaceInset))
                            }

                            if let turns = item.turns, turns > 1 {
                                Text(L("第 \(item.turn ?? turns)/\(turns) 轮", "Turn \(item.turn ?? turns)/\(turns)"))
                                    .font(.system(size: 10, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }

                            if let wc = item.workingCopyName, !wc.isEmpty {
                                HStack(spacing: 2) {
                                    Image(systemName: "arrow.triangle.branch")
                                        .font(.system(size: 8.5))
                                    Text(wc)
                                        .font(.system(size: 10, weight: .medium))
                                        .lineLimit(1)
                                }
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1.5)
                                .background(Capsule().fill(LeverTheme.surfaceInset))
                            }
                        }

                        if !item.title.isEmpty && item.title != item.displayAgentName {
                            Text(item.title)
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }
                    }

                    Spacer(minLength: 4)

                    statusBadge(item: item, hasPending: hasPending, active: active, failed: failed)

                    if active, let onStop {
                        Button {
                            onStop(item)
                        } label: {
                            Image(systemName: "stop.fill")
                                .font(.system(size: 9, weight: .bold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 24, height: 24)
                                .background(Circle().fill(LeverTheme.surfaceInset))
                        }
                        .buttonStyle(.plain)
                        .disabled(isBusy)
                        .accessibilityLabel(L("停止此协作任务", "Stop this delegation"))
                    }

                    if onPeek != nil {
                        Image(systemName: "arrow.up.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }

                if let summary = item.summary?.trimmingCharacters(in: .whitespacesAndNewlines), !summary.isEmpty {
                    Text(stripMarkdownPreview(summary))
                        .font(.system(size: 12))
                        .foregroundStyle(failed ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                        .lineLimit(2)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .background(LeverTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(hasPending ? LeverTheme.approvalAmber.opacity(0.45) : LeverTheme.hairlineStrong, lineWidth: 0.5)
            )
            .contentShape(Rectangle())
            .onTapGesture {
                guard let onPeek else { return }
                Haptics.light()
                onPeek(item)
            }

            // Inline child requests (local or remote) so approvals take 1 tap in place
            ForEach(localPending) { req in
                RequestActionCard(
                    request: req,
                    disabled: isBusy,
                    sourceLabel: L("来自协作 Agent「\(item.displayAgentName)」", "From collaborator “\(item.displayAgentName)”"),
                    onSubmit: { ans, allowRun in
                        onAnswerLocalChild?(req, ans, allowRun)
                    },
                    onCancelTimeout: parentDeviceId.flatMap { devId in
                        let targetChatId = req.chatId ?? item.chatId
                        guard !targetChatId.isEmpty else { return nil }
                        return {
                            Task {
                                try? await store?.cancelRequestTimeout(
                                    deviceId: devId,
                                    chatId: targetChatId,
                                    isPrivate: false,
                                    requestId: req.id
                                )
                            }
                        }
                    }
                )
                .padding(.leading, 12)
            }

            ForEach(remotePending) { req in
                RequestActionCard(
                    request: req,
                    disabled: isBusy,
                    sourceLabel: L("来自跨设备「\(item.displayAgentName)」", "From remote “\(item.displayAgentName)”"),
                    onSubmit: { ans, allowRun in
                        onAnswerRemoteChild?(item, req, ans, allowRun)
                    }
                )
                .padding(.leading, 12)
            }
        }
    }

    @ViewBuilder
    private func statusBadge(item: DelegatedRunSpec, hasPending: Bool, active: Bool, failed: Bool) -> some View {
        if hasPending {
            HStack(spacing: 4) {
                Circle().fill(LeverTheme.approvalAmberDot).frame(width: 5.5, height: 5.5)
                Text(L("待确认", "Pending"))
                    .font(.system(size: 10.5, weight: .semibold))
            }
            .foregroundStyle(LeverTheme.approvalAmber)
            .padding(.horizontal, 6.5)
            .padding(.vertical, 2.5)
            .background(Capsule().fill(LeverTheme.approvalAmberSoft))
        } else if active {
            HStack(spacing: 4) {
                Circle().fill(LeverTheme.runningEmerald).frame(width: 5.5, height: 5.5)
                Text(L("运行中", "Running"))
                    .font(.system(size: 10.5, weight: .semibold))
            }
            .foregroundStyle(LeverTheme.runningEmerald)
            .padding(.horizontal, 6.5)
            .padding(.vertical, 2.5)
            .background(Capsule().fill(LeverTheme.runningEmeraldSoft))
        } else if failed {
            Text(L("失败", "Failed"))
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(LeverTheme.unreadRed)
                .padding(.horizontal, 6.5)
                .padding(.vertical, 2.5)
                .background(Capsule().fill(LeverTheme.unreadRed.opacity(0.10)))
        } else {
            Text(runStatusLabel(item.status))
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary)
        }
    }
}

// MARK: - Docked Active Delegations Bar Above Composer

struct ActiveDelegationsBarView: View, Equatable {
    let store: LeverStore
    let parentDeviceId: String
    let sessionDelegations: [DelegatedRunSpec]
    let localChildRequestsByRun: [String: [ArchiveRecord]]
    var parentRunActive: Bool = false
    let onPeek: (DelegatedRunSpec) -> Void
    let onStopOne: (DelegatedRunSpec) -> Void
    let onStopAll: () -> Void

    static func == (lhs: ActiveDelegationsBarView, rhs: ActiveDelegationsBarView) -> Bool {
        lhs.parentDeviceId == rhs.parentDeviceId
            && lhs.sessionDelegations == rhs.sessionDelegations
            && lhs.localChildRequestsByRun == rhs.localChildRequestsByRun
            && lhs.parentRunActive == rhs.parentRunActive
    }

    @State private var expanded = false

    private var allSubagentsOnly: Bool {
        !sessionDelegations.isEmpty && sessionDelegations.allSatisfy { $0.subagent == true }
    }

    private var activeCount: Int {
        sessionDelegations.filter { isActiveRunStatus($0.status) }.count
    }

    private var pendingCount: Int {
        sessionDelegations.filter { item in
            if item.status == "waiting_user" { return true }
            if (localChildRequestsByRun[item.runId] ?? []).contains(where: { $0.status == "pending" }) { return true }
            if item.remoteRequestRecords.contains(where: { $0.status == "pending" }) { return true }
            return false
        }.count
    }

    var body: some View {
        if (activeCount > 0 || pendingCount > 0) && !(allSubagentsOnly && parentRunActive && !expanded) {
            let panel = VStack(spacing: 0) {
                Button {
                    Haptics.light()
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        expanded.toggle()
                    }
                } label: {
                    HStack(spacing: 8) {
                        Circle()
                            .fill(pendingCount > 0 ? LeverTheme.approvalAmberDot : LeverTheme.runningEmerald)
                            .frame(width: 7, height: 7)

                        Text(summaryLabel)
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        Spacer(minLength: 6)

                        if activeCount > 0 {
                            Button {
                                onStopAll()
                            } label: {
                                Text(L("全部停止", "Stop All"))
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 4)
                                    .background(Capsule().fill(LeverTheme.surfaceInset))
                            }
                            .buttonStyle(.plain)
                        }

                        Image(systemName: expanded ? "chevron.down" : "chevron.up")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 13)
                    .frame(height: 36)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if expanded {
                    Divider().overlay(LeverTheme.hairline)

                    ScrollView {
                        VStack(spacing: 0) {
                            ForEach(Array(sessionDelegations.enumerated()), id: \.element.id) { idx, item in
                                let targetDev = (item.deviceId?.isEmpty == false) ? item.deviceId! : parentDeviceId
                                let agentRec = store.agentRecord(deviceId: targetDev, agentId: item.agentId)
                                let itemActive = isActiveRunStatus(item.status)
                                HStack(spacing: 9) {
                                    AgentAvatarView(
                                        name: item.displayAgentName,
                                        avatar: agentRec?.avatar,
                                        avatarSpec: agentRec?.avatarSpec,
                                        deviceId: targetDev,
                                        store: store,
                                        seed: item.agentId,
                                        size: 24
                                    )
                                    VStack(alignment: .leading, spacing: 1.5) {
                                        HStack(spacing: 5) {
                                            Text(item.displayAgentName)
                                                .font(.system(size: 13, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .lineLimit(1)
                                            if let dName = item.deviceName, !dName.isEmpty {
                                                Text(dName)
                                                    .font(.system(size: 10))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }
                                        }
                                        if let s = item.summary, !s.isEmpty {
                                            Text(stripMarkdownPreview(s))
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .lineLimit(1)
                                        }
                                    }
                                    Spacer()
                                    Text(runStatusLabel(item.status))
                                        .font(.system(size: 11))
                                        .foregroundStyle(item.status == "waiting_user" ? LeverTheme.approvalAmber : (itemActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))

                                    if itemActive {
                                        Button {
                                            onStopOne(item)
                                        } label: {
                                            Image(systemName: "stop.fill")
                                                .font(.system(size: 9))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .frame(width: 24, height: 24)
                                                .background(Circle().fill(LeverTheme.surfaceInset))
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }
                                .padding(.horizontal, 13)
                                .padding(.vertical, 8)
                                .contentShape(Rectangle())
                                .onTapGesture {
                                    Haptics.light()
                                    onPeek(item)
                                }

                                if idx < sessionDelegations.count - 1 {
                                    Divider().overlay(LeverTheme.hairline).padding(.leading, 46)
                                }
                            }
                        }
                    }
                    .frame(maxHeight: 196)
                }
            }
            Group {
                if #available(iOS 26.0, *) {
                    let shape = RoundedRectangle(cornerRadius: 18, style: .continuous)
                    panel
                        .glassEffect(.regular, in: shape)
                        .overlay {
                            if pendingCount > 0 {
                                shape.strokeBorder(LeverTheme.approvalAmber.opacity(0.32), lineWidth: 0.75)
                            }
                        }
                } else {
                    let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
                    panel
                        .background {
                            shape
                                .fill(LeverTheme.surfaceElevated.opacity(0.96))
                                .shadow(color: Color.black.opacity(0.12), radius: 10, x: 0, y: 4)
                        }
                        .overlay(
                            shape.strokeBorder(
                                pendingCount > 0 ? LeverTheme.approvalAmber.opacity(0.35) : LeverTheme.hairlineStrong,
                                lineWidth: 0.5
                            )
                        )
                }
            }
            .padding(.horizontal, 12)
            .padding(.bottom, 6)
        }
    }

    private var summaryLabel: String {
        let label = sessionDelegations.allSatisfy { $0.subagent == true } ? L("子 Agent", "Subagents") : L("委派协作", "Delegation")
        if pendingCount > 0 && activeCount > 0 {
            return L("\(label) · \(pendingCount) 待确认 · \(activeCount) 运行中", "\(label) · \(pendingCount) pending · \(activeCount) running")
        }
        if pendingCount > 0 {
            return L("\(label) · \(pendingCount) 项等待你确认", pendingCount == 1 ? "\(label) · 1 awaiting confirmation" : "\(label) · \(pendingCount) awaiting confirmation")
        }
        return L("\(label) · \(activeCount) 个任务运行中", activeCount == 1 ? "\(label) · 1 running" : "\(label) · \(activeCount) running")
    }
}

// MARK: - Top Delegation Source Breadcrumb Banner

struct DelegationSourceBannerView: View {
    let source: DelegationTargetSpec
    let canNavigateBack: Bool
    let onReturnToParent: () -> Void

    var body: some View {
        Button {
            guard canNavigateBack else { return }
            Haptics.light()
            onReturnToParent()
        } label: {
            HStack(spacing: 6) {
                Image(systemName: canNavigateBack ? "arrow.turn.up.left" : "link")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)

                let senderLabel: String = {
                    if let dName = source.deviceName, !dName.isEmpty {
                        return "\(source.displayAgentName) · \(dName)"
                    }
                    return source.displayAgentName
                }()

                Text(canNavigateBack ? L("返回「\(senderLabel)」的委派消息", "Back to “\(senderLabel)” delegation") : L("来自「\(senderLabel)」的委派会话", "Delegated from “\(senderLabel)”"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                Spacer(minLength: 4)

                if canNavigateBack {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }
            .padding(.horizontal, 14)
            .frame(height: 32)
            .background(
                Capsule()
                    .fill(LeverTheme.surfaceElevated)
                    .overlay(
                        Capsule()
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
            )
        }
        .buttonStyle(.plain)
        .padding(.horizontal, 14)
        .padding(.top, 2)
    }
}

// MARK: - Two-Stage Delegation Peek Sheet (Local & Cross-Device Unified)

struct DelegationPeekSheetView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    let parentDeviceId: String
    let parentChatId: String
    let parentIsPrivate: Bool
    let item: DelegationPeekItem
    let onEnterFullConversation: (String, DelegationTargetSpec, Bool) -> Void

    @State private var payload: LeverStore.DelegationPeekPayload?
    @State private var isLoading = true
    @State private var loadError: String?
    @State private var isBusyAction = false

    private var targetDeviceId: String {
        payload?.effectiveDeviceId ?? ((item.target.deviceId?.isEmpty == false) ? item.target.deviceId! : parentDeviceId)
    }

    private var agentRecord: ArchiveRecord? {
        store.agentRecord(deviceId: targetDeviceId, agentId: item.target.agentId)
    }

    private var hasActiveRun: Bool {
        if let dRun = item.delegatedRun, isActiveRunStatus(dRun.status) { return true }
        return (payload?.runs ?? []).contains { isActiveRunStatus($0.status) }
    }

    var body: some View {
        NavigationStack {
            Group {
                if isLoading && payload == nil {
                    VStack(spacing: 10) {
                        ProgressView()
                        Text(L("正在加载协作对话…", "Loading delegated chat…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let err = loadError, payload == nil {
                    VStack(spacing: 10) {
                        Image(systemName: "exclamationmark.circle")
                            .font(.system(size: 24))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(err)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 28)
                        Button(L("重试", "Retry")) {
                            Task { await reload(showSpinner: true) }
                        }
                        .font(.system(size: 14, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let data = payload {
                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 20) {
                            ForEach(data.runs) { run in
                                RunTurnView(
                                    run: run,
                                    requests: data.requestsByRun[run.id] ?? [],
                                    agentName: agentRecord?.title ?? item.target.displayAgentName,
                                    agentAvatar: agentRecord?.avatar,
                                    agentAvatarSpec: agentRecord?.avatarSpec,
                                    deviceId: data.effectiveDeviceId,
                                    store: store,
                                    agentId: item.target.agentId,
                                    agentRoots: agentRecord?.workspaceRoots ?? [],
                                    primaryRootId: agentRecord?.primaryRootId,
                                    agentSeed: item.target.agentId,
                                    isBusy: isBusyAction,
                                    showUserBubble: true,
                                    canRetry: false,
                                    lazySteps: store.runSteps(deviceId: data.effectiveDeviceId, runId: run.id),
                                    isLoadingSteps: store.isLoadingRunSteps(deviceId: data.effectiveDeviceId, runId: run.id),
                                    onLoadSteps: { runId in
                                        let wantFull = run.status == "completed" && run.continued != true && RunResponseBreakdown.hasMultipleTextItems(in: run)
                                        let textIds = RunResponseBreakdown.visibleTextItemIDs(in: run)
                                        Task {
                                            await store.loadRunSteps(
                                                deviceId: data.effectiveDeviceId,
                                                runId: runId,
                                                expectedCount: run.stepCount ?? 0,
                                                requireFullTimeline: wantFull,
                                                requiredTextIds: textIds
                                            )
                                        }
                                    },
                                    onAnswer: { req, ans, allowRun in
                                        Task { await handleAnswer(req: req, ans: ans, allowRun: allowRun, data: data) }
                                    },
                                    onCancelTimeout: (data.canEnterFullChat || item.remoteRowId?.isEmpty != false) ? { reqId in
                                        Task { await handleCancelTimeout(reqId: reqId, data: data) }
                                    } : nil,
                                    onStop: { _ in
                                        if let dRun = item.delegatedRun {
                                            Task {
                                                await store.stopDelegationRun(
                                                    deviceId: parentDeviceId,
                                                    chatId: parentChatId,
                                                    isPrivate: parentIsPrivate,
                                                    run: dRun
                                                )
                                                await reload(showSpinner: false)
                                            }
                                        }
                                    }
                                )
                                .equatable()
                            }
                        }
                        .padding(.horizontal, 16)
                        .padding(.top, 12)
                        .padding(.bottom, 28)
                    }
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .font(.system(size: 15))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                ToolbarItem(placement: .principal) {
                    HStack(spacing: 7) {
                        AgentAvatarView(
                            name: agentRecord?.title ?? item.target.displayAgentName,
                            avatar: agentRecord?.avatar,
                            avatarSpec: agentRecord?.avatarSpec,
                            deviceId: targetDeviceId,
                            store: store,
                            seed: item.target.agentId,
                            size: 24
                        )
                        VStack(alignment: .leading, spacing: 1) {
                            Text(agentRecord?.title ?? item.target.displayAgentName)
                                .font(.system(size: 14, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)
                            if let dName = item.target.deviceName, !dName.isEmpty {
                                Text(dName)
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                        }
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    HStack(spacing: 10) {
                        if hasActiveRun, let dRun = item.delegatedRun {
                            Button {
                                Task {
                                    await store.stopDelegationRun(
                                        deviceId: parentDeviceId,
                                        chatId: parentChatId,
                                        isPrivate: parentIsPrivate,
                                        run: dRun
                                    )
                                    await reload(showSpinner: false)
                                }
                            } label: {
                                Image(systemName: "stop.circle.fill")
                                    .font(.system(size: 17))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                            }
                            .buttonStyle(.plain)
                        }

                        if let data = payload, data.canEnterFullChat {
                            Button {
                                Haptics.light()
                                dismiss()
                                DispatchQueue.main.asyncAfter(deadline: .now() + 0.22) {
                                    onEnterFullConversation(data.effectiveDeviceId, item.target, data.isTopic)
                                }
                            } label: {
                                HStack(spacing: 3) {
                                    Text(L("进入对话", "Open Chat"))
                                        .font(.system(size: 13.5, weight: .semibold))
                                    Image(systemName: "arrow.up.right")
                                        .font(.system(size: 11, weight: .semibold))
                                }
                                .foregroundStyle(LeverTheme.inkPrimary)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
            .task {
                await reload(showSpinner: true)
                while !Task.isCancelled {
                    try? await Task.sleep(nanoseconds: 2_500_000_000)
                    guard !Task.isCancelled, hasActiveRun else { continue }
                    await reload(showSpinner: false)
                }
            }
        }
        .presentationDetents([.fraction(0.78), .large])
        .presentationDragIndicator(.visible)
    }

    @MainActor
    private func reload(showSpinner: Bool) async {
        if showSpinner { isLoading = true }
        defer { if showSpinner { isLoading = false } }
        do {
            payload = try await store.fetchDelegationPeekPayload(
                parentDeviceId: parentDeviceId,
                target: item.target,
                remoteRowId: item.remoteRowId
            )
            loadError = nil
        } catch {
            loadError = error.localizedDescription
        }
    }

    @MainActor
    private func handleAnswer(
        req: ArchiveRecord,
        ans: RequestAnswer?,
        allowRun: Bool,
        data: LeverStore.DelegationPeekPayload
    ) async {
        isBusyAction = true
        defer { isBusyAction = false }
        let finalAns = ans ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
        if let rowId = item.remoteRowId, !rowId.isEmpty && !data.canEnterFullChat {
            await store.answerRemoteDelegationRequest(
                parentDeviceId: parentDeviceId,
                chatId: parentChatId,
                isPrivate: parentIsPrivate,
                remoteRowId: rowId,
                requestId: req.id,
                answer: finalAns,
                allowRun: allowRun
            )
        } else if let sPath = store.spacePath {
            if allowRun, let rid = req.runId, !rid.isEmpty {
                let allowIntent = CommandIntent(
                    id: UUID().uuidString.lowercased(),
                    kind: "allow_run",
                    deviceId: data.effectiveDeviceId,
                    runId: rid,
                    allowApprovals: true
                )
                _ = try? await store.submit(allowIntent, space: sPath)
            }
            let ansIntent = CommandIntent(
                id: UUID().uuidString.lowercased(),
                kind: "answer",
                deviceId: data.effectiveDeviceId,
                requestId: req.id,
                answer: finalAns
            )
            _ = try? await store.submit(ansIntent, space: sPath)
        }
        await reload(showSpinner: false)
    }

    @MainActor
    private func handleCancelTimeout(
        reqId: String,
        data: LeverStore.DelegationPeekPayload
    ) async {
        let targetChatId = data.requestsByRun.values
            .flatMap { $0 }
            .first(where: { $0.id == reqId })?.chatId ?? item.target.chatId
        guard !targetChatId.isEmpty else { return }
        try? await store.cancelRequestTimeout(
            deviceId: data.effectiveDeviceId,
            chatId: targetChatId,
            isPrivate: false,
            requestId: reqId
        )
        await reload(showSpinner: false)
    }
}
