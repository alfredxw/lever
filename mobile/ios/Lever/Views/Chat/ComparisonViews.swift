import SwiftUI

// MARK: - Remembered Comparison Mode

enum ComparisonModePreference {
    private static let key = "lever:comparison-mode"

    static func saved() -> String? {
        guard let raw = UserDefaults.standard.string(forKey: key),
              raw == "chat" || raw == "worktree" else {
            return nil
        }
        return raw
    }

    static func save(_ mode: String) {
        guard mode == "chat" || mode == "worktree" else { return }
        UserDefaults.standard.set(mode, forKey: key)
    }
}

// MARK: - Inline Composer Bar for `/compare` (Desktop ComparisonPicker.tsx Parity)

struct ComparisonComposerBar: View {
    let deviceId: String
    let ownerAgentId: String
    let store: LeverStore
    let slots: [ComparisonDraftSlot]
    let availableAgents: [ArchiveRecord]
    let canUseWorktrees: Bool
    let scopeInfo: ComparisonScopeInfo?
    let maxSlots: Int
    @Binding var mode: String
    @Binding var sharedScope: Bool
    let onOpenSlotPicker: () -> Void
    let onPickModelForSlot: (String) -> Void
    let onRemoveSlot: (String) -> Void
    let onClearMode: () -> Void

    private var agentById: [String: ArchiveRecord] {
        Dictionary(availableAgents.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
    }

    private var mixedAgents: Bool {
        Set(slots.map(\.agentId)).count > 1
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: "square.split.2x1")
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)

                Text(L("多模型对比", "Compare"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                if canUseWorktrees {
                    HStack(spacing: 2) {
                        modeChip(title: L("纯对话", "Chat"), value: "chat", icon: nil)
                        modeChip(title: L("隔离实作", "Worktree"), value: "worktree", icon: "arrow.triangle.branch")
                    }
                    .padding(2)
                    .background(LeverTheme.glassControlFill)
                    .clipShape(Capsule())
                } else if mixedAgents {
                    Button {
                        Haptics.light()
                        sharedScope.toggle()
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: sharedScope ? "checkmark.circle.fill" : "folder")
                                .font(.system(size: 10.5))
                            Text(L("共用当前目录", "Shared scope"))
                                .font(.system(size: 11, weight: .medium))
                        }
                        .padding(.horizontal, 7.5)
                        .padding(.vertical, 3.5)
                        .background(sharedScope ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                        .foregroundStyle(sharedScope ? LeverTheme.surface : LeverTheme.inkSecondary)
                        .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }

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
                .accessibilityLabel(L("退出对比", "Exit comparison"))
            }

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(Array(slots.enumerated()), id: \.element.id) { index, slot in
                        let agent = agentById[slot.agentId]
                        let label = resolvedModelLabel(for: slot, agent: agent)
                        HStack(spacing: 4) {
                            Button {
                                Haptics.light()
                                onPickModelForSlot(slot.id)
                            } label: {
                                HStack(spacing: 5) {
                                    if mixedAgents {
                                        AgentAvatarView(
                                            name: agent?.title ?? slot.agentId,
                                            avatar: agent?.avatar,
                                            avatarSpec: agent?.avatarSpec,
                                            deviceId: deviceId,
                                            store: store,
                                            seed: "\(deviceId):\(slot.agentId)",
                                            size: 18
                                        )
                                        Text(agent?.title ?? slot.agentId)
                                            .font(.system(size: 11.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                    } else {
                                        Text("#\(index + 1)")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                    if !label.isEmpty {
                                        Text(label)
                                            .font(.system(size: 11.5, weight: mixedAgents ? .regular : .medium))
                                            .foregroundStyle(mixedAgents ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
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
                                onRemoveSlot(slot.id)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 8.5, weight: .bold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .frame(width: 16, height: 16)
                            }
                            .buttonStyle(.plain)
                        }
                        .padding(.leading, mixedAgents ? 4 : 8)
                        .padding(.trailing, 6)
                        .padding(.vertical, 3.5)
                        .background(LeverTheme.glassControlFill)
                        .clipShape(Capsule())
                    }

                    if slots.count < maxSlots {
                        Button {
                            Haptics.light()
                            onOpenSlotPicker()
                        } label: {
                            HStack(spacing: 3.5) {
                                Image(systemName: "plus")
                                    .font(.system(size: 10, weight: .bold))
                                Text(L("添加模型", "Add"))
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
            }

            if mode == "worktree", scopeInfo?.dirty == true {
                let head = scopeInfo?.headShort ?? "HEAD"
                Text(L("将基于当前 HEAD (\(head)) 启动隔离 Worktree，不影响当前未提交改动", "Starts from HEAD (\(head)) in isolated worktrees without touching local edits"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.inkTertiary)
            } else if slots.count < 2 {
                Text(L("至少选择 2 个方案进行对比", "Select at least 2 contenders to compare"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.approvalAmber)
            } else if slots.count > maxSlots {
                Text(L("隔离实作最多同时对比 \(maxSlots) 个方案", "Isolated mode supports up to \(maxSlots) contenders"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.approvalAmber)
            }
        }
        .padding(.bottom, 2)
    }

    @ViewBuilder
    private func modeChip(title: String, value: String, icon: String?) -> some View {
        let selected = mode == value
        Button {
            Haptics.light()
            mode = value
            ComparisonModePreference.save(value)
        } label: {
            HStack(spacing: 3) {
                if let icon {
                    Image(systemName: icon)
                        .font(.system(size: 9.5, weight: .semibold))
                }
                Text(title)
                    .font(.system(size: 11, weight: selected ? .semibold : .medium))
            }
            .padding(.horizontal, 7.5)
            .padding(.vertical, 3)
            .background(selected ? LeverTheme.inkPrimary : Color.clear)
            .foregroundStyle(selected ? LeverTheme.surface : LeverTheme.inkSecondary)
            .clipShape(Capsule())
        }
        .buttonStyle(.plain)
    }

    private func resolvedModelLabel(for slot: ComparisonDraftSlot, agent: ArchiveRecord?) -> String {
        let providers = store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent)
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
        let provName = providers.first(where: { $0.id == resolved.providerId })?.name ?? resolved.providerId ?? ""
        let model = resolved.modelName.isEmpty ? "" : compactModelDisplayName(resolved.modelName)
        return [provName, model].filter { !$0.isEmpty }.joined(separator: " · ")
    }
}

// MARK: - Comparison Contender Picker Sheet

struct ComparisonAgentPickerSheet: View {
    let deviceId: String
    let ownerAgentId: String
    let store: LeverStore
    let agents: [ArchiveRecord]
    let maxSlots: Int
    @Binding var slots: [ComparisonDraftSlot]
    @Environment(\.dismiss) private var dismiss

    private var ownerAgent: ArchiveRecord? {
        agents.first(where: { $0.id == ownerAgentId })
    }

    private var availableProviders: [ProviderCatalog] {
        store.providerCatalogs(deviceId: deviceId, fallbackAgent: ownerAgent)
    }

    private var otherAgents: [ArchiveRecord] {
        agents.filter { $0.id != ownerAgentId }
    }

    var body: some View {
        NavigationStack {
            List {
                if !availableProviders.isEmpty {
                    Section {
                        ForEach(availableProviders, id: \.id) { provider in
                            let disabled = slots.count >= maxSlots
                            Button {
                                Haptics.light()
                                guard slots.count < maxSlots else { return }
                                slots.append(ComparisonDraftSlot(
                                    id: UUID().uuidString.lowercased(),
                                    agentId: ownerAgentId,
                                    providerId: provider.id
                                ))
                                dismiss()
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "plus.circle.fill")
                                        .font(.system(size: 18))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(provider.name)
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Spacer()
                                }
                                .opacity(disabled ? 0.45 : 1)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)
                        }
                    } header: {
                        Text(L("当前 Agent 再加模型（已选 \(slots.count)/\(maxSlots)）", "Add model on current Agent (\(slots.count)/\(maxSlots))"))
                    }
                }

                if !otherAgents.isEmpty {
                    Section {
                        ForEach(otherAgents) { agent in
                            let disabled = slots.count >= maxSlots
                            Button {
                                Haptics.light()
                                guard slots.count < maxSlots else { return }
                                slots.append(ComparisonDraftSlot(
                                    id: UUID().uuidString.lowercased(),
                                    agentId: agent.id
                                ))
                                dismiss()
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "plus.circle")
                                        .font(.system(size: 18))
                                        .foregroundStyle(LeverTheme.inkSecondary)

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
                        Text(L("其他 Agent", "Other Agents"))
                    }
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(LeverTheme.canvas)
            .navigationTitle(L("添加对比方案", "Add Contender"))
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

// MARK: - Comparison Timeline Card (Outcome-First Verdict & Adoption)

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
    @State private var isMutatingDecision = false
    @State private var blockedPreflight: ComparisonAdoptPreflight? = nil

    private var results: [ComparisonResultItem] {
        store.comparisonResults(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var isLoading: Bool {
        store.isLoadingComparison(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var loadError: String? {
        store.comparisonError(deviceId: deviceId, comparisonId: comparison.id)
    }

    private var isWorktreeMode: Bool {
        comparison.mode == "worktree"
    }

    private var decision: ComparisonDecision? {
        comparison.decision
    }

    private var activeResult: ComparisonResultItem? {
        if let sid = selectedSessionId, let match = results.first(where: { $0.session.id == sid }) {
            return match
        }
        if let win = decision?.winnerSessionId, let match = results.first(where: { $0.session.id == win }) {
            return match
        }
        return results.first
    }

    private var completedCount: Int {
        results.filter { $0.run.status == "completed" }.count
    }

    private var mixedAgents: Bool {
        Set(results.compactMap(\.session.agentId)).count > 1
    }

    private var device: DeviceInfo? {
        store.devices.first { $0.id == deviceId }
    }

    private var canControl: Bool {
        guard let device else { return false }
        return device.online && store.hasNativeOwner(deviceId)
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
                HStack(spacing: 6) {
                    Image(systemName: isWorktreeMode ? "arrow.triangle.branch" : "square.split.2x1")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Text(isWorktreeMode ? L("隔离实作对比", "Isolated Compare") : L("回复对比", "Compare"))
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    if let dec = decision {
                        Text(decisionLabel(dec))
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(dec.status == "adopted" ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                            .padding(.horizontal, 6.5)
                            .padding(.vertical, 2.5)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Capsule())
                            .lineLimit(1)
                    }
                    Spacer(minLength: 4)
                    Text("\(completedCount)/\(max(comparison.sessionIds.count, results.count))")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .monospacedDigit()
                    if isWorktreeMode, decision == nil, canControl {
                        Button {
                            Haptics.light()
                            performDiscard()
                        } label: {
                            Image(systemName: "trash")
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .frame(width: 24, height: 24)
                        }
                        .buttonStyle(.plain)
                        .disabled(isMutatingDecision)
                        .accessibilityLabel(L("放弃并清理", "Discard and clean"))
                    }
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
                    // Horizontal Contender Tab Bar
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            ForEach(Array(results.enumerated()), id: \.element.id) { index, item in
                                let isSelected = item.session.id == activeResult?.session.id
                                let agent = item.session.agentId.flatMap { store.agentRecord(deviceId: deviceId, agentId: $0) }
                                let isWinner = decision?.status == "adopted" && decision?.winnerSessionId == item.session.id
                                let isEliminated = decision != nil && !isWinner
                                let tabTitle: String = {
                                    if mixedAgents {
                                        return agent?.title ?? item.session.agentId ?? "Agent"
                                    }
                                    let slot = (item.session.comparison?.slotIndex ?? index) + 1
                                    let model = item.session.comparison?.modelName
                                        ?? item.run.model
                                        ?? item.run.provider
                                        ?? ""
                                    let shortModel = model.isEmpty ? "" : compactModelDisplayName(model)
                                    return shortModel.isEmpty ? "#\(slot)" : "#\(slot) \(shortModel)"
                                }()
                                Button {
                                    Haptics.light()
                                    selectedSessionId = item.session.id
                                } label: {
                                    HStack(spacing: 5) {
                                        if mixedAgents {
                                            AgentAvatarView(
                                                name: agent?.title ?? item.session.agentId ?? "Agent",
                                                avatar: agent?.avatar,
                                                avatarSpec: agent?.avatarSpec,
                                                deviceId: deviceId,
                                                store: store,
                                                seed: "\(deviceId):\(item.session.agentId ?? "")",
                                                size: 18
                                            )
                                        }
                                        if isWinner {
                                            Image(systemName: "checkmark.circle.fill")
                                                .font(.system(size: 11))
                                                .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.runningEmerald)
                                        }
                                        Text(tabTitle)
                                            .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                                            .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                        statusDot(for: item.run.status, pending: !item.requests.isEmpty)
                                    }
                                    .padding(.horizontal, 9)
                                    .padding(.vertical, 6)
                                    .background(isSelected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                                    .opacity(isEliminated && !isSelected ? 0.55 : 1)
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
                        let canAdopt = decision == nil
                            && canControl
                            && !isActiveRunStatus(item.run.status)
                            && item.run.status != "queued"
                            && item.run.status != "waiting_user"
                            && item.run.status != "failed"
                            && (!isWorktreeMode || item.workingCopyState == "ready")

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
                                    Text(item.workingCopyState == "preparing"
                                        ? L("正在准备独立 Worktree…", "Preparing isolated worktree…")
                                        : runStatusLabel(item.run.status))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(statusTextColor(item.run.status))
                                }
                                Spacer(minLength: 6)

                                if canAdopt {
                                    HStack(spacing: 4) {
                                        Button {
                                            Haptics.light()
                                            performPrimaryAdopt(sessionId: item.session.id)
                                        } label: {
                                            HStack(spacing: 4) {
                                                Image(systemName: "checkmark")
                                                    .font(.system(size: 10, weight: .bold))
                                                Text(isMutatingDecision ? L("采纳中…", "Adopting…") : L("采纳", "Adopt"))
                                                    .font(.system(size: 12, weight: .semibold))
                                            }
                                            .padding(.horizontal, 10)
                                            .padding(.vertical, 5.5)
                                            .background(LeverTheme.inkPrimary)
                                            .foregroundStyle(LeverTheme.surface)
                                            .clipShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(isMutatingDecision)

                                        if isWorktreeMode {
                                            Menu {
                                                Button {
                                                    performAdopt(sessionId: item.session.id, strategy: "apply_to_base")
                                                } label: {
                                                    Label(L("合入当前目录并清理全部 Worktree", "Apply to current directory & clean all"), systemImage: "checkmark.circle")
                                                }
                                                Button {
                                                    performAdopt(sessionId: item.session.id, strategy: "keep_worktree")
                                                } label: {
                                                    Label(L("保留胜出 Worktree 继续并清理其余", "Keep winner worktree & clean others"), systemImage: "arrow.triangle.branch")
                                                }
                                            } label: {
                                                Image(systemName: "chevron.down")
                                                    .font(.system(size: 10, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .frame(width: 24, height: 24)
                                                    .background(LeverTheme.surfaceInset)
                                                    .clipShape(Circle())
                                            }
                                            .disabled(isMutatingDecision)
                                        }
                                    }
                                }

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
                                        Text(needsReview ? L("去审批", "Review") : L("话题", "Topic"))
                                            .font(.system(size: 12, weight: .semibold))
                                        Image(systemName: "arrow.up.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .padding(.horizontal, 9)
                                    .padding(.vertical, 5.5)
                                    .background(needsReview ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset)
                                    .foregroundStyle(needsReview ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                                    .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                            }

                            // Outcome signals strip (diff stat + evidences + worktree error)
                            outcomeSignalsStrip(for: item)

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
        .alert(
            L("当前目录暂无法直接合入", "Cannot Apply Directly"),
            isPresented: Binding(
                get: { blockedPreflight != nil },
                set: { if !$0 { blockedPreflight = nil } }
            )
        ) {
            if let pf = blockedPreflight {
                Button(L("保留胜出 Worktree 继续并清理其余", "Keep Winner Worktree")) {
                    performAdopt(sessionId: pf.sessionId, strategy: "keep_worktree")
                }
            }
            Button(L("取消", "Cancel"), role: .cancel) {
                blockedPreflight = nil
            }
        } message: {
            Text(blockedPreflight?.applyBlocker ?? "")
        }
    }

    @ViewBuilder
    private func outcomeSignalsStrip(for item: ComparisonResultItem) -> some View {
        let diff = item.run.diff
        let hasDiff = (diff?.files ?? 0) > 0 || (diff?.additions ?? 0) > 0 || (diff?.deletions ?? 0) > 0
        let evidences = item.session.evidences ?? []
        let hasErr = item.workingCopyState == "error" && !(item.workingCopyError ?? "").isEmpty
        if hasDiff || !evidences.isEmpty || hasErr {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    if hasErr, let err = item.workingCopyError {
                        Text(err)
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 8)
                            .padding(.vertical, 3.5)
                            .background(LeverTheme.unreadRed.opacity(0.1))
                            .clipShape(Capsule())
                    }
                    if hasDiff, let diff {
                        HStack(spacing: 4) {
                            Image(systemName: "doc.text")
                                .font(.system(size: 10))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(L("\(diff.files ?? 0) 个文件", "\(diff.files ?? 0) files"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            if (diff.additions ?? 0) > 0 || (diff.deletions ?? 0) > 0 {
                                Text("+\(diff.additions ?? 0)/-\(diff.deletions ?? 0)")
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                    }
                    ForEach(evidences.prefix(3), id: \.key) { ev in
                        HStack(spacing: 4) {
                            Circle()
                                .fill(evidenceColor(ev.status))
                                .frame(width: 5.5, height: 5.5)
                            Text(ev.label)
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)
                        }
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                    }
                }
            }
        }
    }

    private func evidenceColor(_ status: String?) -> Color {
        switch status {
        case "passed": return LeverTheme.runningEmerald
        case "failed": return LeverTheme.unreadRed
        case "running", "pending": return LeverTheme.approvalAmberDot
        default: return LeverTheme.inkTertiary
        }
    }

    private func decisionLabel(_ dec: ComparisonDecision) -> String {
        if dec.status == "discarded" {
            return L("已放弃并清理", "Discarded")
        }
        if dec.strategy == "apply_to_base" {
            return L("已合入当前目录", "Applied")
        }
        if dec.strategy == "keep_worktree" {
            return L("已采纳（保留 Worktree）", "Kept Worktree")
        }
        return L("已采纳", "Adopted")
    }

    private func performPrimaryAdopt(sessionId: String) {
        guard !isMutatingDecision else { return }
        if !isWorktreeMode {
            performAdopt(sessionId: sessionId, strategy: "adopt_topic")
            return
        }
        isMutatingDecision = true
        Task {
            defer { isMutatingDecision = false }
            do {
                let pf = try await store.preflightAdoptComparison(
                    deviceId: deviceId,
                    comparisonId: comparison.id,
                    sessionId: sessionId
                )
                if pf.canApplyToBase {
                    let updated = try await store.adoptComparison(
                        deviceId: deviceId,
                        comparisonId: comparison.id,
                        chatId: comparison.chatId,
                        isPrivate: isPrivate,
                        sessionId: sessionId,
                        strategy: "apply_to_base"
                    )
                    store.showBanner(L("已合入当前目录并清理 \(updated.decision?.cleanedWorktrees ?? 0) 个 Worktree", "Applied to directory & cleaned \(updated.decision?.cleanedWorktrees ?? 0) worktrees"))
                } else {
                    blockedPreflight = pf
                }
            } catch {
                Haptics.error()
                store.showBanner(error.localizedDescription)
            }
        }
    }

    private func performAdopt(sessionId: String, strategy: String) {
        guard !isMutatingDecision else { return }
        isMutatingDecision = true
        Task {
            defer { isMutatingDecision = false }
            do {
                let updated = try await store.adoptComparison(
                    deviceId: deviceId,
                    comparisonId: comparison.id,
                    chatId: comparison.chatId,
                    isPrivate: isPrivate,
                    sessionId: sessionId,
                    strategy: strategy
                )
                let cleaned = updated.decision?.cleanedWorktrees ?? 0
                if updated.decision?.strategy == "apply_to_base" {
                    store.showBanner(L("已合入当前目录并清理 \(cleaned) 个 Worktree", "Applied & cleaned \(cleaned) worktrees"))
                } else if updated.decision?.strategy == "keep_worktree" {
                    store.showBanner(L("已保留胜出 Worktree 并清理 \(cleaned) 个淘汰 Worktree", "Kept winner worktree & cleaned \(cleaned)"))
                } else {
                    store.showBanner(L("已采纳该方案", "Adopted candidate"))
                }
            } catch {
                Haptics.error()
                store.showBanner(error.localizedDescription)
            }
        }
    }

    private func performDiscard() {
        guard !isMutatingDecision else { return }
        isMutatingDecision = true
        Task {
            defer { isMutatingDecision = false }
            do {
                let updated = try await store.discardComparison(
                    deviceId: deviceId,
                    comparisonId: comparison.id,
                    chatId: comparison.chatId,
                    isPrivate: isPrivate
                )
                let cleaned = updated.decision?.cleanedWorktrees ?? 0
                store.showBanner(L("已清理 \(cleaned) 个临时 Worktree", "Cleaned \(cleaned) temporary worktrees"))
            } catch {
                Haptics.error()
                store.showBanner(error.localizedDescription)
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
