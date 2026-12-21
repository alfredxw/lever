import SwiftUI

// MARK: - Unified Subagent Model (Provider-Native + Lever-Managed)

enum SubagentOrigin: Equatable, Sendable {
    case native
    case managed
}

struct UnifiedSubagentItem: Identifiable, Equatable {
    let id: String
    let origin: SubagentOrigin
    let title: String
    let shortTitle: String
    let status: String
    let provider: String?
    let model: String?
    let prompt: String?
    let progress: String?
    let resultText: String?
    let imageFiles: [RunItemImageFile]
    let timing: RunTiming?
    let pendingRequests: [ArchiveRecord]
    let nativeItem: RunItem?
    let delegatedRun: DelegatedRunSpec?

    var isActive: Bool {
        isActiveRunStatus(status) || status == "queued"
    }

    var isWaiting: Bool {
        status == "waiting_user" || !pendingRequests.isEmpty
    }

    var canStopIndividually: Bool {
        origin == .managed && isActive && status != "cancelling" && delegatedRun != nil
    }

    var canOpenFullThread: Bool {
        guard origin == .managed, let d = delegatedRun else { return false }
        return !d.isRemote && !d.chatId.isEmpty && !d.sessionId.isEmpty
    }

    var inlineSubtitle: String? {
        if status == "failed" {
            let raw = (resultText?.isEmpty == false ? resultText : progress) ?? ""
            return Self.firstNonEmptyLine(raw)
        }
        if isWaiting || isActive {
            return Self.firstNonEmptyLine(progress ?? "")
        }
        return nil
    }

    private static func firstNonEmptyLine(_ text: String) -> String? {
        for raw in text.split(whereSeparator: \.isNewline) {
            let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty { return trimmed }
        }
        return nil
    }

    private static func shortLabel(for title: String, fallback: String) -> String {
        let cleaned = title.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard !cleaned.isEmpty else { return fallback }
        if cleaned.count > 10 {
            return String(cleaned.prefix(10)) + "…"
        }
        return cleaned
    }

    static func buildAll(
        run: ArchiveRecord,
        nativeItems: [RunItem],
        managedRuns: [DelegatedRunSpec],
        runRequests: [ArchiveRecord],
        localChildRequestsByRun: [String: [ArchiveRecord]]
    ) -> [UnifiedSubagentItem] {
        let fallback = L("子 Agent", "Subagent")
        let runProvider = run.provider
        var result: [UnifiedSubagentItem] = []

        for item in nativeItems {
            let linked = runRequests.filter { $0.subagentId == item.id && $0.status == "pending" }
            let rawStatus = item.status ?? "completed"
            let status = !linked.isEmpty ? "waiting_user" : rawStatus
            let title: String = {
                if let t = item.title?.trimmingCharacters(in: .whitespacesAndNewlines), !t.isEmpty {
                    return t
                }
                if let p = item.subagent?.prompt, let first = firstNonEmptyLine(p) {
                    return first
                }
                return fallback
            }()
            let timing: RunTiming? = {
                guard let sub = item.subagent,
                      let start = LeverDate.parse(sub.startedAt) else { return nil }
                if let end = LeverDate.parse(sub.finishedAt) {
                    return end >= start ? RunTiming(start: start, end: end, isTicking: false) : nil
                }
                let ticking = status == "running" || status == "waiting_user" || status == "starting"
                return ticking ? RunTiming(start: start, end: nil, isTicking: true) : nil
            }()
            let trimmedPrompt = item.subagent?.prompt?.trimmingCharacters(in: .whitespacesAndNewlines)
            let trimmedProgress = item.subagent?.progress?.trimmingCharacters(in: .whitespacesAndNewlines)
            let trimmedText = item.text?.trimmingCharacters(in: .whitespacesAndNewlines)
            result.append(
                UnifiedSubagentItem(
                    id: item.id,
                    origin: .native,
                    title: title,
                    shortTitle: shortLabel(for: title, fallback: fallback),
                    status: status,
                    provider: runProvider,
                    model: item.subagent?.model?.isEmpty == false ? item.subagent?.model : nil,
                    prompt: trimmedPrompt?.isEmpty == false ? trimmedPrompt : nil,
                    progress: trimmedProgress?.isEmpty == false ? trimmedProgress : nil,
                    resultText: trimmedText?.isEmpty == false ? trimmedText : nil,
                    imageFiles: item.imageFiles ?? [],
                    timing: timing,
                    pendingRequests: linked,
                    nativeItem: item,
                    delegatedRun: nil
                )
            )
        }

        for dRun in managedRuns {
            let pending: [ArchiveRecord] = dRun.isRemote
                ? dRun.remoteRequestRecords.filter { $0.status == "pending" }
                : (localChildRequestsByRun[dRun.runId] ?? []).filter { $0.status == "pending" }
            let status = !pending.isEmpty ? "waiting_user" : dRun.status
            let trimmedTitle = dRun.title.trimmingCharacters(in: .whitespacesAndNewlines)
            let title = !trimmedTitle.isEmpty
                ? trimmedTitle
                : (dRun.model?.isEmpty == false ? dRun.model! : fallback)
            let trimmedSummary = dRun.summary?.trimmingCharacters(in: .whitespacesAndNewlines)
            result.append(
                UnifiedSubagentItem(
                    id: dRun.id,
                    origin: .managed,
                    title: title,
                    shortTitle: shortLabel(for: title, fallback: fallback),
                    status: status,
                    provider: dRun.provider?.isEmpty == false ? dRun.provider : nil,
                    model: dRun.model?.isEmpty == false ? dRun.model : nil,
                    prompt: nil,
                    progress: trimmedSummary?.isEmpty == false ? trimmedSummary : nil,
                    resultText: nil,
                    imageFiles: [],
                    timing: nil,
                    pendingRequests: pending,
                    nativeItem: nil,
                    delegatedRun: dRun
                )
            )
        }

        return result
    }

    static func summaryPhrase(for items: [UnifiedSubagentItem]) -> String {
        let total = items.count
        guard total > 0 else { return "" }
        let waiting = items.filter(\.isWaiting).count
        let running = items.filter { $0.isActive && !$0.isWaiting }.count
        let failed = items.filter { $0.status == "failed" }.count
        let completed = items.filter { $0.status == "completed" }.count

        if waiting == 0 && running == 0 && failed == 0 && completed == total {
            return L(
                "\(total) 个子 Agent 已完成",
                total == 1 ? "1 subagent completed" : "\(total) subagents completed"
            )
        }
        var parts: [String] = [
            L("\(total) 个子 Agent", total == 1 ? "1 subagent" : "\(total) subagents")
        ]
        if waiting > 0 {
            parts.append(L("\(waiting) 待确认", "\(waiting) waiting"))
        }
        if running > 0 {
            parts.append(L("\(running) 运行中", "\(running) running"))
        }
        if failed > 0 && waiting == 0 && running == 0 {
            parts.append(L("\(failed) 失败", "\(failed) failed"))
        }
        return parts.joined(separator: " · ")
    }
}

struct SubagentInspectSheetItem: Identifiable, Equatable {
    let runId: String
    let items: [UnifiedSubagentItem]
    let selectedId: String
    let deviceId: String?
    let parentChatId: String
    let parentIsPrivate: Bool
    let agentId: String
    let agentRoots: [WorkspaceRoot]
    let primaryRootId: String?

    var id: String { "\(runId):\(selectedId)" }
}

// MARK: - Scheme 1 Calm In-Timeline Subagent List

struct CalmSubagentListView: View {
    let runId: String
    let items: [UnifiedSubagentItem]
    let deviceId: String?
    let store: LeverStore?
    let isBusy: Bool
    let onInspect: (UnifiedSubagentItem) -> Void
    let onAnswerLocal: (ArchiveRecord, RequestAnswer?, Bool) -> Void
    var onCancelTimeout: ((String) -> Void)? = nil
    var onClarifyRequest: ((ArchiveRecord, String) async throws -> Void)? = nil
    var onAnswerRemote: ((DelegatedRunSpec, ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize

    @State private var userExpanded: Bool? = nil
    @State private var showAllOverflow: Bool = false

    private static let initialVisibleLimit = 4

    private var hasAttentionOrRunning: Bool {
        items.contains { $0.isWaiting || $0.isActive || $0.status == "failed" }
    }

    private var isExpanded: Bool {
        userExpanded ?? hasAttentionOrRunning
    }

    private var prioritizedItems: [UnifiedSubagentItem] {
        guard items.count > Self.initialVisibleLimit && !showAllOverflow else { return items }
        let sorted = items.sorted { lhs, rhs in
            priorityRank(lhs) < priorityRank(rhs)
        }
        return Array(sorted.prefix(Self.initialVisibleLimit))
    }

    private func priorityRank(_ item: UnifiedSubagentItem) -> Int {
        if item.isWaiting { return 0 }
        if item.isActive { return 1 }
        if item.status == "failed" { return 2 }
        return 3
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            Button {
                Haptics.light()
                beginInlineResize()
                userExpanded = !isExpanded
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(width: 10, height: 10)
                        .rotationEffect(.degrees(isExpanded ? 90 : 0))
                        .animation(reduceMotion ? nil : .easeInOut(duration: 0.15), value: isExpanded)
                    Text(UnifiedSubagentItem.summaryPhrase(for: items))
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                }
                .padding(.vertical, 2)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if isExpanded {
                VStack(alignment: .leading, spacing: 2) {
                    ForEach(prioritizedItems) { item in
                        subagentRow(item)
                    }

                    if items.count > Self.initialVisibleLimit {
                        let hiddenCount = items.count - Self.initialVisibleLimit
                        Button {
                            Haptics.light()
                            beginInlineResize()
                            showAllOverflow.toggle()
                        } label: {
                            Text(
                                showAllOverflow
                                    ? L("收起其余子 Agent", "Show fewer")
                                    : L("展开其余 \(hiddenCount) 个子 Agent", "Show \(hiddenCount) more")
                            )
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 5)
                .padding(.vertical, 4)
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            }
        }
    }

    @ViewBuilder
    private func subagentRow(_ item: UnifiedSubagentItem) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Button {
                Haptics.light()
                onInspect(item)
            } label: {
                HStack(alignment: .top, spacing: 8) {
                    subagentGlyph(for: item)
                        .frame(width: 14, height: 18)

                    VStack(alignment: .leading, spacing: 2) {
                        Text(item.title)
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if let subtitle = item.inlineSubtitle, !subtitle.isEmpty {
                            Text(subtitle)
                                .font(.system(size: 12))
                                .foregroundStyle(
                                    item.status == "failed"
                                        ? LeverTheme.unreadRed
                                        : (item.isWaiting ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                                )
                                .lineLimit(1)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    if let timing = item.timing {
                        RunElapsedDurationView(timing: timing, prefix: "")
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.top, 1)
                    } else if item.origin == .managed {
                        Image(systemName: "chevron.right")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary.opacity(0.7))
                            .padding(.top, 3)
                    }
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 7)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if !item.pendingRequests.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    ForEach(item.pendingRequests) { req in
                        if item.origin == .managed, let dRun = item.delegatedRun, dRun.isRemote {
                            RequestActionCard(
                                uploadStore: store,
                                uploadDevice: deviceId,
                                request: req,
                                disabled: isBusy,
                                sourceLabel: L("来自子 Agent · \(item.title)", "From subagent · \(item.title)"),
                                onSubmit: { ans, allowRun in
                                    onAnswerRemote?(dRun, req, ans, allowRun)
                                }
                            )
                        } else {
                            RequestActionCard(
                                uploadStore: store,
                                uploadDevice: deviceId,
                                request: req,
                                disabled: isBusy,
                                sourceLabel: L("来自子 Agent · \(item.title)", "From subagent · \(item.title)"),
                                onSubmit: { ans, allowRun in
                                    onAnswerLocal(req, ans, allowRun)
                                },
                                onCancelTimeout: onCancelTimeout.map { handler in
                                    { handler(req.id) }
                                },
                                onClarify: onClarifyRequest.map { handler in
                                    { question in try await handler(req, question) }
                                }
                            )
                        }
                    }
                }
                .padding(.horizontal, 6)
                .padding(.bottom, 6)
            }
        }
    }

    @ViewBuilder
    private func subagentGlyph(for item: UnifiedSubagentItem) -> some View {
        if item.isWaiting {
            Circle()
                .fill(LeverTheme.approvalAmberDot)
                .frame(width: 6.5, height: 6.5)
        } else if item.isActive {
            ProgressView()
                .scaleEffect(0.58)
                .tint(LeverTheme.runningEmerald)
        } else if item.status == "failed" {
            Circle()
                .fill(LeverTheme.unreadRed)
                .frame(width: 6.5, height: 6.5)
        } else if item.status == "completed" {
            Image(systemName: "checkmark")
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)
        } else {
            Circle()
                .fill(LeverTheme.inkTertiary.opacity(0.6))
                .frame(width: 6, height: 6)
        }
    }
}

// MARK: - Scheme 1 Native Detent Subagent Detail Sheet

struct SubagentDetailSheetView: View {
    @Environment(\.dismiss) private var dismiss
    let store: LeverStore?
    let sheet: SubagentInspectSheetItem
    var liveItems: [UnifiedSubagentItem]? = nil
    let onAnswerLocal: (ArchiveRecord, RequestAnswer?, Bool) -> Void
    var onAnswerRemote: ((DelegatedRunSpec, ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil
    var onStopManaged: ((DelegatedRunSpec) -> Void)? = nil
    var onEnterFullConversation: ((String, DelegationTargetSpec, Bool) -> Void)? = nil

    @State private var selectedId: String
    @State private var promptExpanded: Bool = false
    @State private var managedPayload: LeverStore.DelegationPeekPayload? = nil
    @State private var isLoadingManaged: Bool = false
    @State private var managedError: String? = nil

    init(
        store: LeverStore?,
        sheet: SubagentInspectSheetItem,
        liveItems: [UnifiedSubagentItem]? = nil,
        onAnswerLocal: @escaping (ArchiveRecord, RequestAnswer?, Bool) -> Void,
        onAnswerRemote: ((DelegatedRunSpec, ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil,
        onStopManaged: ((DelegatedRunSpec) -> Void)? = nil,
        onEnterFullConversation: ((String, DelegationTargetSpec, Bool) -> Void)? = nil
    ) {
        self.store = store
        self.sheet = sheet
        self.liveItems = liveItems
        self.onAnswerLocal = onAnswerLocal
        self.onAnswerRemote = onAnswerRemote
        self.onStopManaged = onStopManaged
        self.onEnterFullConversation = onEnterFullConversation
        _selectedId = State(initialValue: sheet.selectedId)
    }

    private var currentItems: [UnifiedSubagentItem] {
        if let live = liveItems, !live.isEmpty { return live }
        return sheet.items
    }

    private var selected: UnifiedSubagentItem {
        currentItems.first(where: { $0.id == selectedId }) ?? currentItems[0]
    }

    private var device: DeviceInfo? {
        guard let devId = sheet.deviceId else { return nil }
        return store?.devices.first { $0.id == devId }
    }

    private var hostWritable: Bool {
        guard let dev = device, let devId = sheet.deviceId else { return false }
        return dev.online && !dev.revoked && !dev.draining && dev.node?.draining != true && dev.node?.readOnlyFs != true && (store?.hasNativeOwner(devId) == true)
    }

    private var statusColor: Color {
        if selected.isWaiting { return LeverTheme.approvalAmber }
        if selected.isActive { return LeverTheme.runningEmerald }
        if selected.status == "failed" { return LeverTheme.unreadRed }
        return LeverTheme.inkTertiary
    }

    private var managedSteps: [RunItem] {
        guard let runs = managedPayload?.runs else { return [] }
        return runs
            .flatMap { $0.items ?? [] }
            .filter { $0.kind == "tool" || $0.kind == "plan" }
            .suffix(12)
            .map { $0 }
    }

    private var managedAnswerText: String? {
        guard let latest = managedPayload?.runs.last else { return nil }
        let joined = (latest.items ?? [])
            .filter { $0.kind == "text" }
            .map(\.displayText)
            .filter(\.hasNonWhitespace)
            .joined(separator: "\n\n")
        if !joined.isEmpty { return joined }
        if let err = latest.error, !err.isEmpty { return err }
        return nil
    }

    private var managedPrompt: String? {
        managedPayload?.runs.first?.text?.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var managedImages: (runId: String, files: [RunItemImageFile])? {
        guard let latest = managedPayload?.runs.last else { return nil }
        let files = (latest.items ?? []).flatMap { $0.imageFiles ?? [] }
        return files.isEmpty ? nil : (latest.id, files)
    }

    var body: some View {
        VStack(spacing: 0) {
            // Sheet Header
            HStack(spacing: 10) {
                Text(L("子 Agent", "Subagent"))
                    .font(.system(size: 16, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Spacer()
                LiquidGlassIconButton(
                    systemImage: "xmark",
                    accessibilityLabel: L("关闭", "Close"),
                    size: 32,
                    iconSize: 12.5,
                    weight: .semibold
                ) {
                    dismiss()
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 14)
            .padding(.bottom, 10)

            // Sibling Switcher Tabs
            if currentItems.count > 1 {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 4) {
                        ForEach(currentItems) { item in
                            let isSel = item.id == selected.id
                            Button {
                                Haptics.light()
                                selectedId = item.id
                                promptExpanded = false
                            } label: {
                                HStack(spacing: 5) {
                                    Circle()
                                        .fill(dotColor(for: item))
                                        .frame(width: 6, height: 6)
                                    Text(item.shortTitle)
                                        .font(.system(size: 12, weight: isSel ? .semibold : .regular))
                                        .foregroundStyle(isSel ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                        .lineLimit(1)
                                }
                                .padding(.horizontal, 10)
                                .frame(height: 28)
                                .background(
                                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                                        .fill(isSel ? LeverTheme.surfaceInset : Color.clear)
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal, 14)
                }
                .padding(.bottom, 8)
                Divider().overlay(LeverTheme.hairline)
            } else {
                Divider().overlay(LeverTheme.hairline)
            }

            // Content Body
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if let dev = device, (!dev.online || dev.revoked) {
                        Text(L("宿主机离线 · 当前展示最近同步快照，历史报告可正常查看", "Host offline · Showing latest synced snapshot"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 7)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                    }

                    // Title + Quiet Single Metadata Line
                    VStack(alignment: .leading, spacing: 6) {
                        Text(selected.title)
                            .font(.system(size: 15.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .fixedSize(horizontal: false, vertical: true)

                        HStack(spacing: 5) {
                            if let provider = selected.provider, !provider.isEmpty {
                                ProviderIconView(providerId: provider, size: 12.5)
                            }
                            if let model = selected.model, !model.isEmpty {
                                Text(model)
                                    .lineLimit(1)
                                Text("·")
                            }
                            Text(selected.origin == .managed ? L("托管", "Managed") : L("原生", "Native"))
                            Text("·")
                            Text(runStatusLabel(selected.status))
                                .foregroundStyle(statusColor)
                            if let timing = selected.timing {
                                Text("·")
                                RunElapsedDurationView(timing: timing, prefix: "")
                            }
                        }
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    }

                    // Inline Pending Approvals
                    if !selected.pendingRequests.isEmpty {
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(selected.pendingRequests) { req in
                                if selected.origin == .managed, let dRun = selected.delegatedRun, dRun.isRemote {
                                    RequestActionCard(
                                        uploadStore: store,
                                        uploadDevice: sheet.deviceId,
                                        request: req,
                                        disabled: !hostWritable,
                                        sourceLabel: nil,
                                        onSubmit: { ans, allowRun in
                                            onAnswerRemote?(dRun, req, ans, allowRun)
                                        }
                                    )
                                } else {
                                    RequestActionCard(
                                        uploadStore: store,
                                        uploadDevice: sheet.deviceId,
                                        request: req,
                                        disabled: !hostWritable,
                                        sourceLabel: nil,
                                        onSubmit: { ans, allowRun in
                                            onAnswerLocal(req, ans, allowRun)
                                        }
                                    )
                                }
                            }
                        }
                    }

                    // Live Progress (Native or Managed while active)
                    let liveProgress: String? = {
                        if selected.origin == .native {
                            return selected.resultText == nil ? selected.progress : nil
                        }
                        return selected.isActive ? selected.progress : nil
                    }()
                    if let liveProgress, !liveProgress.isEmpty {
                        VStack(alignment: .leading, spacing: 5) {
                            Text(L("最近进展", "Latest progress"))
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(liveProgress)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .fixedSize(horizontal: false, vertical: true)
                                .textSelection(.enabled)
                        }
                    }

                    // Collapsible Prompt
                    let effectivePrompt = selected.prompt ?? (selected.origin == .managed ? managedPrompt : nil)
                    if let prompt = effectivePrompt, !prompt.isEmpty {
                        VStack(alignment: .leading, spacing: 5) {
                            HStack {
                                Text(L("任务指令", "Task prompt"))
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Spacer()
                                if prompt.count > 90 {
                                    Button(promptExpanded ? L("收起", "Collapse") : L("展开", "Expand")) {
                                        promptExpanded.toggle()
                                    }
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .buttonStyle(.plain)
                                }
                            }
                            Text(prompt)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(promptExpanded ? nil : 3)
                                .fixedSize(horizontal: false, vertical: true)
                                .textSelection(.enabled)
                        }
                    }

                    // Managed Child Live Steps
                    if selected.origin == .managed {
                        if isLoadingManaged && managedPayload == nil {
                            HStack(spacing: 8) {
                                ProgressView().scaleEffect(0.75)
                                Text(L("正在加载执行轨迹…", "Loading execution steps…"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        } else if let managedError, managedPayload == nil {
                            Text(managedError)
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        } else if !managedSteps.isEmpty {
                            VStack(alignment: .leading, spacing: 6) {
                                HStack {
                                    Text(L("执行轨迹", "Execution steps"))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                    Spacer()
                                    Text("\(managedSteps.count)")
                                        .font(.system(size: 11.5).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                ForEach(managedSteps) { step in
                                    HStack(alignment: .firstTextBaseline, spacing: 7) {
                                        if step.status == "running" {
                                            ProgressView().scaleEffect(0.55).tint(LeverTheme.runningEmerald)
                                        } else if step.status == "failed" {
                                            Circle().fill(LeverTheme.unreadRed).frame(width: 5.5, height: 5.5)
                                        } else {
                                            Image(systemName: "checkmark")
                                                .font(.system(size: 9.5, weight: .semibold))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        Text(step.title?.isEmpty == false ? step.title! : step.kind)
                                            .font(.system(size: 12, design: .monospaced))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .lineLimit(2)
                                    }
                                }
                            }
                        }
                    }

                    // Structured Markdown Report + Generated Images
                    let reportText: String? = {
                        if selected.origin == .managed {
                            if let ans = managedAnswerText, !ans.isEmpty { return ans }
                            return !selected.isActive ? selected.progress : nil
                        }
                        return selected.resultText
                    }()
                    let hasNativeImages = !selected.imageFiles.isEmpty && sheet.deviceId?.isEmpty == false
                    let hasManagedImages = managedImages != nil && (managedPayload?.effectiveDeviceId.isEmpty == false)

                    if (reportText?.isEmpty == false) || hasNativeImages || hasManagedImages {
                        VStack(alignment: .leading, spacing: 7) {
                            Text(
                                selected.status == "failed"
                                    ? L("错误详情", "Error")
                                    : L("回传报告", "Report")
                            )
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)

                            if let reportText, !reportText.isEmpty {
                                MarkdownTextView(
                                    text: reportText,
                                    foreground: selected.status == "failed" ? LeverTheme.unreadRed : LeverTheme.inkPrimary,
                                    isStreaming: selected.isActive
                                )
                                .frame(maxWidth: .infinity, alignment: .leading)
                            }

                            if hasNativeImages, let devId = sheet.deviceId,
                               NodeAction.workspace.unavailable(on: device) == nil {
                                RunItemImagesStrip(
                                    deviceId: devId,
                                    runId: sheet.runId,
                                    files: selected.imageFiles
                                )
                            } else if let mImgs = managedImages, let devId = managedPayload?.effectiveDeviceId {
                                RunItemImagesStrip(
                                    deviceId: devId,
                                    runId: mImgs.runId,
                                    files: mImgs.files
                                )
                            }
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 14)
                .padding(.bottom, 24)
            }

            // Honest Bottom Capability Footer
            Divider().overlay(LeverTheme.hairline)
            HStack(spacing: 10) {
                if selected.origin == .managed, let dRun = selected.delegatedRun {
                    if let data = managedPayload, data.canEnterFullChat, let onEnterFullConversation {
                        Button {
                            Haptics.light()
                            dismiss()
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.2) {
                                onEnterFullConversation(data.effectiveDeviceId, dRun.asTargetSpec, data.isTopic)
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text(L("进入完整对话", "Open full thread"))
                                    .font(.system(size: 12.5, weight: .medium))
                                Image(systemName: "arrow.up.right")
                                    .font(.system(size: 10.5, weight: .semibold))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        }
                        .buttonStyle(.plain)
                    } else {
                        Text(L("托管子 Agent", "Managed subagent"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }

                    Spacer()

                    if selected.canStopIndividually, let onStopManaged {
                        Button {
                            onStopManaged(dRun)
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "stop.fill")
                                    .font(.system(size: 9))
                                Text(L("停止", "Stop"))
                                    .font(.system(size: 12.5, weight: .semibold))
                            }
                            .foregroundStyle(hostWritable ? LeverTheme.surface : LeverTheme.inkTertiary)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 6)
                            .background(
                                RoundedRectangle(cornerRadius: 8, style: .continuous)
                                    .fill(hostWritable ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                            )
                        }
                        .buttonStyle(.plain)
                        .disabled(!hostWritable)
                    } else {
                        Text(runStatusLabel(selected.status))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                } else {
                    Text(L("由运行时原生管理 · 随主轮次结束", "Managed by runtime · ends with parent turn"))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
            .background(LeverTheme.surface)
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .presentationDetents([.fraction(0.78), .large])
        .presentationDragIndicator(.visible)
        .task(id: selected.id) {
            managedPayload = nil
            managedError = nil
            guard selected.origin == .managed,
                  let dRun = selected.delegatedRun,
                  let store,
                  let parentDev = sheet.deviceId else { return }
            await loadManaged(store: store, parentDeviceId: parentDev, dRun: dRun, showSpinner: true)
            while !Task.isCancelled && selected.isActive {
                try? await Task.sleep(nanoseconds: 2_500_000_000)
                guard !Task.isCancelled else { break }
                await loadManaged(store: store, parentDeviceId: parentDev, dRun: dRun, showSpinner: false)
            }
        }
    }

    @MainActor
    private func loadManaged(
        store: LeverStore,
        parentDeviceId: String,
        dRun: DelegatedRunSpec,
        showSpinner: Bool
    ) async {
        if showSpinner { isLoadingManaged = true }
        defer { if showSpinner { isLoadingManaged = false } }
        do {
            managedPayload = try await store.fetchDelegationPeekPayload(
                parentDeviceId: parentDeviceId,
                target: dRun.asTargetSpec,
                remoteRowId: dRun.remoteRowId
            )
            managedError = nil
        } catch {
            managedError = error.localizedDescription
        }
    }

    private func dotColor(for item: UnifiedSubagentItem) -> Color {
        if item.isWaiting { return LeverTheme.approvalAmberDot }
        if item.isActive { return LeverTheme.runningEmerald }
        if item.status == "failed" { return LeverTheme.unreadRed }
        return LeverTheme.inkTertiary.opacity(0.55)
    }
}
