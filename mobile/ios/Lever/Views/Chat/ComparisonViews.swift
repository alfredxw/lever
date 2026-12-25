import SwiftUI

// MARK: - Per-Agent Selection Override for `/compare`

struct ComparisonAgentSelection: Equatable {
    var providerId: String?
    var modelId: String?
    var effort: String?
    var speed: String?
    var permission: String?
}

// MARK: - Inline Composer Bar for `/compare` (Desktop ComparisonPicker.tsx Parity)

struct ComparisonComposerBar: View {
    let deviceId: String
    let store: LeverStore
    let selectedAgentIds: [String]
    let availableAgents: [ArchiveRecord]
    let selections: [String: ComparisonAgentSelection]
    @Binding var sharedScope: Bool
    let onOpenAgentPicker: () -> Void
    let onPickModelForAgent: (String) -> Void
    let onRemoveAgent: (String) -> Void
    let onClearMode: () -> Void

    private var agentById: [String: ArchiveRecord] {
        Dictionary(availableAgents.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: "square.split.2x1")
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)

                Text(L("多 Agent 对比", "Compare Agents"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                Button {
                    Haptics.light()
                    sharedScope.toggle()
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: sharedScope ? "checkmark.circle.fill" : "folder")
                            .font(.system(size: 10.5))
                        Text(L("共用当前目录", "Shared workspace"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .padding(.horizontal, 7.5)
                    .padding(.vertical, 3.5)
                    .background(sharedScope ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                    .foregroundStyle(sharedScope ? LeverTheme.surface : LeverTheme.inkSecondary)
                    .clipShape(Capsule())
                }
                .buttonStyle(.plain)

                Spacer(minLength: 4)

                Button {
                    Haptics.light()
                    onClearMode()
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 15))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("退出多 Agent 对比", "Exit Agent comparison"))
            }

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(selectedAgentIds, id: \.self) { aid in
                        let agent = agentById[aid]
                        let label = resolvedModelLabel(for: aid, agent: agent)
                        HStack(spacing: 4) {
                            Button {
                                Haptics.light()
                                onPickModelForAgent(aid)
                            } label: {
                                HStack(spacing: 5) {
                                    AgentAvatarView(
                                        name: agent?.title ?? aid,
                                        avatar: agent?.avatar,
                                        avatarSpec: agent?.avatarSpec,
                                        deviceId: deviceId,
                                        store: store,
                                        seed: "\(deviceId):\(aid)",
                                        size: 18
                                    )
                                    Text(agent?.title ?? aid)
                                        .font(.system(size: 11.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    if !label.isEmpty {
                                        Text(label)
                                            .font(.system(size: 11))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                    }
                                    Image(systemName: "chevron.down")
                                        .font(.system(size: 8.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                            .buttonStyle(.plain)

                            Button {
                                Haptics.light()
                                onRemoveAgent(aid)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 8.5, weight: .bold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .frame(width: 16, height: 16)
                            }
                            .buttonStyle(.plain)
                        }
                        .padding(.leading, 4)
                        .padding(.trailing, 6)
                        .padding(.vertical, 3.5)
                        .background(LeverTheme.glassControlFill)
                        .clipShape(Capsule())
                    }

                    Button {
                        Haptics.light()
                        onOpenAgentPicker()
                    } label: {
                        HStack(spacing: 3.5) {
                            Image(systemName: "plus")
                                .font(.system(size: 10, weight: .bold))
                            Text(L("添加 Agent", "Add Agent"))
                                .font(.system(size: 11.5, weight: .semibold))
                        }
                        .padding(.horizontal, 8.5)
                        .padding(.vertical, 4.5)
                        .background(LeverTheme.glassControlFill)
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }

            if selectedAgentIds.count < 2 {
                Text(L("至少选择 2 个 Agent 进行对比", "Select at least 2 Agents to compare"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.approvalAmber)
            }
        }
        .padding(.bottom, 2)
    }

    private func resolvedModelLabel(for agentId: String, agent: ArchiveRecord?) -> String {
        let ov = selections[agentId]
        let providers = store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent)
        let resolved = ResolvedComposerModel.resolve(
            providers: providers,
            fallbackAgent: agent,
            selectedProviderId: ov?.providerId,
            selectedModelId: ov?.modelId,
            selectedEffort: ov?.effort,
            selectedSpeed: ov?.speed,
            defaultProviderId: agent?.provider,
            defaultModelId: agent?.model,
            defaultEffort: agent?.effort,
            defaultSpeed: agent?.resolvedSpeed ?? ""
        )
        return resolved.modelName.isEmpty ? "" : compactModelDisplayName(resolved.modelName)
    }
}

// MARK: - Comparison Agent Picker Sheet

struct ComparisonAgentPickerSheet: View {
    let deviceId: String
    let store: LeverStore
    let agents: [ArchiveRecord]
    @Binding var selectedAgentIds: [String]
    @Environment(\.dismiss) private var dismiss

    private let maxAgents = 16
    private var selectedSet: Set<String> { Set(selectedAgentIds) }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    ForEach(agents) { agent in
                        let checked = selectedSet.contains(agent.id)
                        let disabled = !checked && selectedAgentIds.count >= maxAgents
                        Button {
                            Haptics.light()
                            if checked {
                                selectedAgentIds.removeAll { $0 == agent.id }
                            } else if selectedAgentIds.count < maxAgents {
                                selectedAgentIds.append(agent.id)
                            }
                        } label: {
                            HStack(spacing: 10) {
                                Image(systemName: checked ? "checkmark.circle.fill" : "circle")
                                    .font(.system(size: 19))
                                    .foregroundStyle(checked ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)

                                AgentAvatarView(
                                    name: agent.title ?? agent.id,
                                    avatar: agent.avatar,
                                    avatarSpec: agent.avatarSpec,
                                    deviceId: deviceId,
                                    store: store,
                                    seed: "\(deviceId):\(agent.id)",
                                    size: 30
                                )

                                VStack(alignment: .leading, spacing: 2) {
                                    Text(agent.title ?? agent.id)
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    let modelText = [agent.provider, agent.model.map(compactModelDisplayName)]
                                        .compactMap { $0 }
                                        .filter { !$0.isEmpty }
                                        .joined(separator: " · ")
                                    if !modelText.isEmpty {
                                        Text(modelText)
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                    }
                                }
                                Spacer(minLength: 4)
                            }
                            .opacity(disabled ? 0.45 : 1)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                } header: {
                    Text(L("已选 \(selectedAgentIds.count) 个 Agent（至少 2 个，最多 \(maxAgents) 个）", "\(selectedAgentIds.count) selected (min 2, max \(maxAgents))"))
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(LeverTheme.canvas)
            .navigationTitle(L("选择对比 Agent", "Compare Agents"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .fontWeight(.semibold)
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}

// MARK: - Comparison Timeline Card (Desktop ComparisonMessage.tsx Parity)

struct ComparisonCardView: View {
    let comparison: ComparisonRecord
    let deviceId: String
    let isPrivate: Bool
    @Bindable var store: LeverStore
    let isBusy: Bool
    let onOpenTopic: (TopicRoute) -> Void
    let onAnswer: (String, ArchiveRecord, RequestAnswer?, Bool) -> Void
    let onCancelTimeout: (String, String) -> Void
    let onRunAction: (String, String, String) -> Void

    @State private var selectedSessionId: String?

    private var results: [ComparisonResultItem] {
        store.comparisonResults(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var isLoading: Bool {
        store.isLoadingComparison(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var loadError: String? {
        store.comparisonError(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var activeResult: ComparisonResultItem? {
        if let sid = selectedSessionId, let match = results.first(where: { $0.session.id == sid }) {
            return match
        }
        return results.first
    }

    private var completedCount: Int {
        results.filter { $0.run.status == "completed" }.count
    }

    private var device: DeviceInfo? {
        store.devices.first { $0.id == deviceId }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 11) {
            // Original shared user prompt
            let userText = comparison.message.input.trimmingCharacters(in: .whitespacesAndNewlines)
            let attachments = comparison.message.attachments ?? []
            if !userText.isEmpty || !attachments.isEmpty {
                HStack {
                    Spacer(minLength: 48)
                    VStack(alignment: .trailing, spacing: 6) {
                        if !attachments.isEmpty {
                            AttachmentPreviewViews(attachments: attachments, device: device, store: store)
                        }
                        if !userText.isEmpty {
                            CollapsibleUserBubbleContent(messageId: comparison.id) {
                                MarkdownTextView(
                                    text: userText,
                                    foreground: LeverTheme.userBubbleInk,
                                    isUserBubble: true,
                                    enableTextMenu: false
                                )
                            }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 10)
                                .background(LeverTheme.userBubbleBg)
                                .clipShape(
                                    UnevenRoundedRectangle(
                                        topLeadingRadius: 17,
                                        bottomLeadingRadius: 17,
                                        bottomTrailingRadius: 5,
                                        topTrailingRadius: 17,
                                        style: .continuous
                                    )
                                )
                                .overlay(
                                    UnevenRoundedRectangle(
                                        topLeadingRadius: 17,
                                        bottomLeadingRadius: 17,
                                        bottomTrailingRadius: 5,
                                        topTrailingRadius: 17,
                                        style: .continuous
                                    )
                                    .strokeBorder(LeverTheme.userBubbleBorder, lineWidth: 0.5)
                                )
                                .leverTextEditMenu(text: userText, isUserBubble: true)
                        }
                    }
                }
            }

            // Comparison Panel
            VStack(alignment: .leading, spacing: 0) {
                // Toolbar
                HStack(spacing: 8) {
                    Image(systemName: "square.split.2x1")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text(L("多 Agent 对比", "Compare Agents"))
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer()
                    Text(L("已完成 \(completedCount)/\(max(comparison.sessionIds.count, results.count))", "\(completedCount)/\(max(comparison.sessionIds.count, results.count)) completed"))
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .monospacedDigit()
                    if isLoading {
                        ProgressView()
                            .scaleEffect(0.62)
                            .tint(LeverTheme.inkTertiary)
                    } else {
                        Button {
                            Haptics.light()
                            Task {
                                await store.loadComparisonResults(deviceId: deviceId, comparisonId: comparison.id)
                            }
                        } label: {
                            Image(systemName: "arrow.clockwise")
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .frame(width: 24, height: 24)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("刷新对比结果", "Refresh comparison"))
                    }
                }
                .padding(.horizontal, 13)
                .padding(.vertical, 10)

                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

                if let loadError, results.isEmpty {
                    HStack(spacing: 8) {
                        Text(loadError)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                        Spacer()
                        Button(L("重试", "Retry")) {
                            Task {
                                await store.loadComparisonResults(deviceId: deviceId, comparisonId: comparison.id)
                            }
                        }
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .padding(13)
                } else if results.isEmpty {
                    HStack(spacing: 8) {
                        ProgressView().scaleEffect(0.72).tint(LeverTheme.inkTertiary)
                        Text(L("正在加载对比结果…", "Loading comparison…"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(13)
                } else {
                    // Horizontal Agent Tab Bar
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(results) { item in
                                let isSelected = item.session.id == activeResult?.session.id
                                let agent = item.session.agentId.flatMap { store.agentRecord(deviceId: deviceId, agentId: $0) }
                                let name = agent?.title ?? item.session.agentId ?? "Agent"
                                Button {
                                    Haptics.light()
                                    selectedSessionId = item.session.id
                                } label: {
                                    HStack(spacing: 6) {
                                        AgentAvatarView(
                                            name: name,
                                            avatar: agent?.avatar,
                                            avatarSpec: agent?.avatarSpec,
                                            deviceId: deviceId,
                                            store: store,
                                            seed: "\(deviceId):\(item.session.agentId ?? "")",
                                            size: 18
                                        )
                                        Text(name)
                                            .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                                            .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                        statusDot(for: item.run.status, pending: !item.requests.isEmpty)
                                    }
                                    .padding(.horizontal, 9)
                                    .padding(.vertical, 6)
                                    .background(isSelected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                                    .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                    }

                    if let item = activeResult {
                        let agentId = item.session.agentId ?? ""
                        let agent = store.agentRecord(deviceId: deviceId, agentId: agentId)
                        let agentName = agent?.title ?? agentId
                        let modelLabel: String = {
                            if let mn = item.session.comparison?.modelName, !mn.isEmpty {
                                return compactModelDisplayName(mn)
                            }
                            if let m = item.run.model, !m.isEmpty {
                                return compactModelDisplayName(m)
                            }
                            return ""
                        }()
                        let needsReview = item.run.status == "waiting_user" || item.run.status == "unknown" || !item.requests.isEmpty

                        Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

                        VStack(alignment: .leading, spacing: 10) {
                            HStack(spacing: 8) {
                                VStack(alignment: .leading, spacing: 2) {
                                    HStack(spacing: 6) {
                                        Text(agentName)
                                            .font(.system(size: 13.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                        if !modelLabel.isEmpty {
                                            Text(modelLabel)
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .lineLimit(1)
                                        }
                                    }
                                    Text(runStatusLabel(item.run.status))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(statusTextColor(item.run.status))
                                }
                                Spacer(minLength: 6)
                                Button {
                                    Haptics.light()
                                    onOpenTopic(TopicRoute(
                                        deviceId: deviceId,
                                        agentId: agentId,
                                        chatId: item.session.chatId ?? comparison.chatId,
                                        isPrivate: isPrivate,
                                        topicId: item.session.id
                                    ))
                                } label: {
                                    HStack(spacing: 4) {
                                        Text(needsReview ? L("去审批", "Review") : L("打开话题", "Open Topic"))
                                            .font(.system(size: 12, weight: .semibold))
                                        Image(systemName: "arrow.up.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 5.5)
                                    .background(needsReview ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset)
                                    .foregroundStyle(needsReview ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                                    .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                            }

                            RunTurnView(
                                run: item.run,
                                requests: item.requests,
                                agentName: agentName,
                                agentAvatar: agent?.avatar,
                                agentAvatarSpec: agent?.avatarSpec,
                                deviceId: deviceId,
                                store: store,
                                agentId: agentId,
                                agentRoots: agent?.workspaceRoots ?? [],
                                primaryRootId: agent?.primaryRootId,
                                agentSeed: "\(deviceId):\(agentId)",
                                isBusy: isBusy,
                                showUserBubble: false,
                                canRetry: true,
                                lazySteps: store.runSteps(deviceId: deviceId, runId: item.run.id),
                                isLoadingSteps: store.isLoadingRunSteps(deviceId: deviceId, runId: item.run.id),
                                onLoadSteps: { rid in
                                    let wantFull = item.run.status == "completed" && item.run.continued != true && RunResponseBreakdown.hasMultipleTextItems(in: item.run)
                                    let textIds = RunResponseBreakdown.visibleTextItemIDs(in: item.run)
                                    Task {
                                        await store.loadRunSteps(
                                            deviceId: deviceId,
                                            runId: rid,
                                            expectedCount: item.run.stepCount ?? 0,
                                            requireFullTimeline: wantFull,
                                            requiredTextIds: textIds
                                        )
                                    }
                                },
                                onAnswer: { req, ans, allowRun in
                                    onAnswer(item.session.chatId ?? comparison.chatId, req, ans, allowRun)
                                },
                                onCancelTimeout: { reqId in
                                    onCancelTimeout(item.session.chatId ?? comparison.chatId, reqId)
                                },
                                onStop: { rid in
                                    onRunAction(item.session.chatId ?? comparison.chatId, rid, "stop")
                                },
                                onPause: { rid in
                                    onRunAction(item.session.chatId ?? comparison.chatId, rid, "pause")
                                },
                                onResume: { rid in
                                    onRunAction(item.session.chatId ?? comparison.chatId, rid, "resume")
                                },
                                onRetry: { rid in
                                    onRunAction(item.session.chatId ?? comparison.chatId, rid, "retry")
                                },
                                onResolveUnknown: { rid in
                                    onRunAction(item.session.chatId ?? comparison.chatId, rid, "resolve_unknown")
                                }
                            )
                            .equatable()
                        }
                        .padding(13)
                    }
                }
            }
            .background(LeverTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 15, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
            )
            .shadow(color: Color.black.opacity(0.03), radius: 6, x: 0, y: 2)
        }
        .task(id: comparison.id) {
            if results.isEmpty {
                await store.loadComparisonResults(deviceId: deviceId, comparisonId: comparison.id)
            }
        }
    }

    @ViewBuilder
    private func statusDot(for status: String?, pending: Bool) -> some View {
        if pending || status == "waiting_user" || status == "unknown" {
            Circle().fill(LeverTheme.approvalAmberDot).frame(width: 6, height: 6)
        } else if isActiveRunStatus(status) {
            PulsingStatusDot(color: LeverTheme.runningEmerald, size: 5.5)
        } else if status == "failed" {
            Circle().fill(LeverTheme.unreadRed).frame(width: 6, height: 6)
        } else if status == "completed" {
            Image(systemName: "checkmark")
                .font(.system(size: 8.5, weight: .bold))
                .foregroundStyle(LeverTheme.runningEmerald)
        }
    }

    private func statusTextColor(_ status: String?) -> Color {
        switch status {
        case "waiting_user", "unknown": return LeverTheme.approvalAmber
        case "starting", "running": return LeverTheme.runningEmerald
        case "failed": return LeverTheme.unreadRed
        default: return LeverTheme.inkTertiary
        }
    }
}
