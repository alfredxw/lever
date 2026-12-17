import SwiftUI

// MARK: - Dependency Status Icon (Aligned with Desktop WaitRunPicker.tsx)

struct DependencyStatusIcon: View {
    let status: String
    var blocked: Bool? = nil
    var size: CGFloat = 11.5

    private var isWorking: Bool {
        status == "starting" || status == "running" || status == "cancelling"
    }

    private var isBlocked: Bool {
        isDependencyBlocked(status: status, blocked: blocked)
    }

    var body: some View {
        Group {
            if isWorking {
                ProgressView()
                    .scaleEffect(size / 18.0)
                    .frame(width: size, height: size)
                    .tint(LeverTheme.runningEmerald)
            } else if status == "completed" {
                Image(systemName: "checkmark.circle.fill")
                    .font(.system(size: size, weight: .semibold))
                    .foregroundStyle(LeverTheme.runningEmerald)
            } else if status == "waiting_user" || status == "paused" {
                Image(systemName: "pause.circle.fill")
                    .font(.system(size: size, weight: .semibold))
                    .foregroundStyle(status == "waiting_user" ? LeverTheme.approvalAmber : LeverTheme.unreadRed)
            } else if isBlocked {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: size, weight: .semibold))
                    .foregroundStyle(LeverTheme.unreadRed)
            } else if status == "queued" {
                Image(systemName: "clock")
                    .font(.system(size: size, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
            } else {
                Image(systemName: "questionmark.circle")
                    .font(.system(size: size, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
        }
    }
}

// MARK: - Waiting Dependencies Display (Desktop WaitingDependencies.tsx Parity)

struct WaitingDependenciesView: View {
    let run: ArchiveRecord
    var compact: Bool = false
    var showActions: Bool = true
    var disabled: Bool = false
    var onRunNow: ((ArchiveRecord) -> Void)? = nil
    var onEdit: ((ArchiveRecord) -> Void)? = nil
    var onRemove: ((ArchiveRecord) -> Void)? = nil
    var onOpenDependency: ((RunDependency) -> Void)? = nil

    private var deps: [RunDependency] {
        run.waitingOn ?? []
    }

    var body: some View {
        if !deps.isEmpty {
            let progress = dependencyProgress(deps)
            let queued = run.status == "queued"
            VStack(alignment: .leading, spacing: 7) {
                HStack(spacing: 8) {
                    Text(summaryText(progress: progress, queued: queued))
                        .font(.system(size: 11.5, weight: progress.blocked > 0 ? .semibold : .medium))
                        .foregroundStyle(progress.blocked > 0 ? LeverTheme.unreadRed : LeverTheme.inkTertiary)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    if queued && showActions {
                        HStack(spacing: 6) {
                            if let onRunNow {
                                Button {
                                    Haptics.light()
                                    onRunNow(run)
                                } label: {
                                    HStack(spacing: 3) {
                                        Image(systemName: "play.fill")
                                            .font(.system(size: 9))
                                        Text(progress.blocked > 0 ? L("仍要运行", "Run anyway") : L("立即运行", "Run now"))
                                            .font(.system(size: 11, weight: .semibold))
                                    }
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 3.5)
                                    .background(LeverTheme.surfacePill)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                                .disabled(disabled)
                            }
                            if let onEdit {
                                Button {
                                    Haptics.light()
                                    onEdit(run)
                                } label: {
                                    Image(systemName: "pencil")
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 24, height: 24)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Circle())
                                }
                                .buttonStyle(.plain)
                                .disabled(disabled)
                                .accessibilityLabel(L("编辑等待消息", "Edit waiting message"))
                            }
                            if let onRemove {
                                Button {
                                    Haptics.light()
                                    onRemove(run)
                                } label: {
                                    Image(systemName: "xmark")
                                        .font(.system(size: 10.5, weight: .bold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 24, height: 24)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Circle())
                                }
                                .buttonStyle(.plain)
                                .disabled(disabled)
                                .accessibilityLabel(L("取消等待", "Cancel waiting"))
                            }
                        }
                    }
                }

                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(deps) { dep in
                            dependencyChip(dep)
                        }
                    }
                }
            }
            .padding(compact ? 0 : 10)
            .background(compact ? Color.clear : LeverTheme.surfaceElevated)
            .clipShape(RoundedRectangle(cornerRadius: compact ? 0 : 12, style: .continuous))
            .overlay {
                if !compact {
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(
                            progress.blocked > 0 ? LeverTheme.unreadRed.opacity(0.45) : LeverTheme.hairlineStrong,
                            style: StrokeStyle(lineWidth: 1, dash: [4, 3])
                        )
                }
            }
        }
    }

    private func summaryText(progress: (total: Int, completed: Int, blocked: Int, pending: Int), queued: Bool) -> String {
        if progress.blocked > 0 {
            return L("\(progress.blocked) 个前置任务受阻（已完成 \(progress.completed)/\(progress.total)）", "\(progress.blocked) upstream blocked (\(progress.completed)/\(progress.total) done)")
        }
        if queued {
            return L("等待前置任务完成（\(progress.completed)/\(progress.total)）", "Waiting for upstream (\(progress.completed)/\(progress.total))")
        }
        return L("在前置 \(progress.total) 个任务完成后运行", progress.total == 1 ? "Runs after 1 upstream task completes" : "Runs after \(progress.total) upstream tasks complete")
    }

    @ViewBuilder
    private func dependencyChip(_ dep: RunDependency) -> some View {
        let title = dep.title.isEmpty ? String(dep.runId.prefix(8)) : dep.title
        let depBlocked = isDependencyBlocked(status: dep.status, blocked: dep.blocked)
        let content = HStack(spacing: 5) {
            DependencyStatusIcon(status: dep.status, blocked: dep.blocked, size: 11)
            Text(title)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(depBlocked ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                .lineLimit(1)
                .frame(maxWidth: 150, alignment: .leading)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 4)
        .background(LeverTheme.surfaceInset)
        .clipShape(Capsule())

        if let onOpenDependency {
            Button {
                Haptics.light()
                onOpenDependency(dep)
            } label: {
                content
            }
            .buttonStyle(.plain)
        } else {
            content
        }
    }
}

// MARK: - Queued Messages Floating Bar (Desktop QueuedMessages.tsx Parity)

struct QueuedMessagesBarView: View {
    let runs: [ArchiveRecord]
    let activeRun: ArchiveRecord?
    let queuePaused: Bool
    let deviceId: String
    let store: LeverStore
    var allowTopicBranch: Bool = true
    var disabled: Bool = false
    var editingRunId: String? = nil

    let onResumeQueue: () -> Void
    let onSteer: (ArchiveRecord) -> Void
    let onRunNow: (ArchiveRecord) -> Void
    let onEdit: (ArchiveRecord) -> Void
    let onRemove: (ArchiveRecord) -> Void
    var onSwitchOperation: ((ArchiveRecord, String) -> Void)? = nil
    var onBranchTopicWithReference: ((ArchiveRecord) -> Void)? = nil
    var onOpenDependency: ((RunDependency) -> Void)? = nil

    @State private var isExpanded = true
    @State private var queueHeight: CGFloat?

    private var sortedRuns: [ArchiveRecord] {
        runs.sorted {
            let ls = $0.sequence ?? 0
            let rs = $1.sequence ?? 0
            if ls != rs { return ls < rs }
            return $0.id < $1.id
        }
    }

    var body: some View {
        let sorted = sortedRuns
        if !sorted.isEmpty {
            let head = sorted[0]
            let headDeps = dependencyProgress(head.waitingOn)
            let waiting = activeRun == nil && headDeps.completed < headDeps.total
            let paused = activeRun == nil && !waiting && queuePaused

            VStack(alignment: .leading, spacing: 0) {
                // Header Row
                HStack(spacing: 8) {
                    Button {
                        Haptics.light()
                        withAnimation(.easeInOut(duration: 0.18)) {
                            isExpanded.toggle()
                        }
                    } label: {
                        HStack(spacing: 6) {
                            Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(headingText(count: sorted.count, waiting: waiting, blocked: headDeps.blocked > 0, paused: paused))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(
                                    (waiting && headDeps.blocked > 0)
                                        ? LeverTheme.unreadRed
                                        : (paused ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                                )
                        }
                    }
                    .buttonStyle(.plain)

                    Spacer()

                    if paused {
                        Button {
                            Haptics.light()
                            onResumeQueue()
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "play.fill")
                                    .font(.system(size: 9))
                                Text(L("恢复队列", "Resume Queue"))
                                    .font(.system(size: 11.5, weight: .semibold))
                            }
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4)
                            .background(LeverTheme.inkPrimary)
                            .foregroundStyle(LeverTheme.surface)
                            .clipShape(Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)

                if isExpanded {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    ScrollView {
                        VStack(spacing: 0) {
                            let lastIdx = sorted.count - 1
                            ForEach(Array(sorted.enumerated()), id: \.element.id) { idx, run in
                                queuedRow(run)
                                if idx < lastIdx {
                                    Rectangle()
                                        .fill(LeverTheme.hairline)
                                        .frame(height: 0.5)
                                        .padding(.leading, 12)
                                }
                            }
                        }
                    }
                    .onScrollGeometryChange(for: CGFloat.self) { geometry in
                        min(geometry.contentSize.height, 190)
                    } action: { _, height in
                        queueHeight = height
                    }
                    .frame(maxHeight: queueHeight ?? 190)
                    .scrollBounceBehavior(.basedOnSize)
                }
            }
            .composerGlassSurface(
                cornerRadius: 16,
                tint: paused ? LeverTheme.approvalAmberSoft : nil
            )
            .padding(.horizontal, 12)
        }
    }

    private func headingText(count: Int, waiting: Bool, blocked: Bool, paused: Bool) -> String {
        if waiting {
            return blocked ? L("前置任务受阻（\(count) 条等待中）", "Upstream blocked (\(count) waiting)") : L("等待前置任务（\(count) 条）", "Waiting on upstream (\(count))")
        }
        if paused {
            return L("队列已暂停（\(count) 条）", "\(count) queued · Paused")
        }
        return L("排队中（\(count) 条）", "\(count) queued")
    }

    @ViewBuilder
    private func queuedRow(_ run: ArchiveRecord) -> some View {
        let isEditing = editingRunId == run.id
        let editable = (run.comparisonId ?? "").isEmpty
        let hasWaiting = isRunWaiting(run)
        let supportsReference = store.providerSupportsMCP(deviceId: deviceId, providerId: run.provider)
        let activeEligible = activeRun != nil
            && activeRun?.sessionId == run.sessionId
            && (activeRun?.status == "starting" || activeRun?.status == "running")
        let differentPolicy: Bool = {
            guard activeEligible, let active = activeRun else { return false }
            if let ap = active.provider, !ap.isEmpty, let rp = run.provider, !rp.isEmpty, ap != rp {
                return true
            }
            if let rp = run.permission, !rp.isEmpty, let ap = active.permission, !ap.isEmpty, ap != rp {
                return true
            }
            return false
        }()
        let hasLeverRefs = (run.references ?? []).contains(where: isLeverMCPReference)
        let canSteerItem = !hasWaiting
            && activeEligible
            && (activeRun?.canSteer == true || activeRun?.steerPending == true)
            && !hasLeverRefs
            && !differentPolicy
            && run.steerRunId != activeRun?.id
        let steerHint: String? = {
            guard editable && !hasWaiting else { return nil }
            if differentPolicy {
                return L("运行时或权限不同，将在下一轮生效", "Different runtime or permission; applies next turn")
            }
            if canSteerItem, let active = activeRun {
                return steerModelDifferenceHint(
                    activeProvider: active.provider,
                    activeModel: active.model,
                    activeEffort: active.effort,
                    activeSpeed: active.resolvedSpeed,
                    nextModel: run.model,
                    nextEffort: run.effort,
                    nextSpeed: run.resolvedSpeed
                )
            }
            return nil
        }()

        HStack(alignment: .top, spacing: 8) {
            VStack(alignment: .leading, spacing: 4) {
                let text = (run.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                if !text.isEmpty {
                    Text(text)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(2)
                } else if let firstAtt = run.attachments?.first {
                    HStack(spacing: 4) {
                        Image(systemName: firstAtt.isImage ? "photo" : "paperclip")
                            .font(.system(size: 11))
                        Text(firstAtt.name)
                            .font(.system(size: 12.5))
                            .lineLimit(1)
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                }

                if let atts = run.attachments, !atts.isEmpty, !text.isEmpty {
                    HStack(spacing: 4) {
                        Image(systemName: "paperclip")
                            .font(.system(size: 10))
                        Text(L("\(atts.count) 个附件", atts.count == 1 ? "1 attachment" : "\(atts.count) attachments"))
                            .font(.system(size: 11))
                    }
                    .foregroundStyle(LeverTheme.inkTertiary)
                }

                if hasWaiting {
                    WaitingDependenciesView(
                        run: run,
                        compact: true,
                        showActions: false,
                        onOpenDependency: onOpenDependency
                    )
                }

                if let active = activeRun, run.steerRunId == active.id {
                    Text(L("等待当前轮次可接收时追加…", "Will steer into current turn when ready…"))
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else if let hint = steerHint {
                    Text(hint)
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                if let err = run.error, !err.isEmpty {
                    Text(err)
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.unreadRed)
                        .lineLimit(2)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            HStack(spacing: 4) {
                if hasWaiting {
                    Button {
                        Haptics.light()
                        onRunNow(run)
                    } label: {
                        Image(systemName: "play.fill")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 26, height: 26)
                            .background(LeverTheme.glassControlFill)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(disabled || editingRunId != nil)
                    .accessibilityLabel(L("立即运行", "Run now"))
                } else if canSteerItem {
                    Button {
                        Haptics.light()
                        onSteer(run)
                    } label: {
                        Image(systemName: "arrow.turn.up.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.surface)
                            .frame(width: 26, height: 26)
                            .background(LeverTheme.inkPrimary)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(disabled || editingRunId != nil)
                    .accessibilityLabel(L("立即追加到当前轮次", "Steer into current turn"))
                }

                if editable {
                    Button {
                        Haptics.light()
                        onEdit(run)
                    } label: {
                        Image(systemName: "pencil")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(isEditing ? LeverTheme.surface : LeverTheme.inkSecondary)
                            .frame(width: 26, height: 26)
                            .background(isEditing ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(disabled || (editingRunId != nil && !isEditing))
                    .accessibilityLabel(L("编辑排队消息", "Edit queued message"))
                }

                let canSwitchMode = editable && allowTopicBranch && run.operation != "reply" && onSwitchOperation != nil
                let canBranch = editable && allowTopicBranch && (run.operation == "main" || run.operation == "reply") && onBranchTopicWithReference != nil
                if canSwitchMode || canBranch {
                    Menu {
                        if canSwitchMode {
                            let isTopic = run.operation == "topic"
                            Button {
                                onSwitchOperation?(run, isTopic ? "main" : "topic")
                            } label: {
                                Label(
                                    isTopic ? L("转为主对话发送", "Send in Main Chat") : L("转为独立话题", "Send as Topic"),
                                    image: isTopic ? "IconChat" : "IconTopic"
                                )
                            }
                        }
                        if canBranch {
                            Button {
                                onBranchTopicWithReference?(run)
                            } label: {
                                Label(L("引用上下文新开话题", "Branch New Topic"), image: "IconChatPlus")
                            }
                            .disabled(!supportsReference)
                        }
                    } label: {
                        Image(systemName: "ellipsis")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 26, height: 26)
                            .background(LeverTheme.glassControlFill)
                            .clipShape(Circle())
                    }
                    .disabled(disabled || editingRunId != nil)
                }

                Button {
                    Haptics.light()
                    onRemove(run)
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 10.5, weight: .bold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 26, height: 26)
                        .background(LeverTheme.glassControlFill)
                        .clipShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(disabled || editingRunId != nil)
                .accessibilityLabel(L("移除排队消息", "Remove queued message"))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(isEditing ? LeverTheme.inkPrimary.opacity(0.05) : Color.clear)
    }
}
