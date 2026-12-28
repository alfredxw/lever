import ImageIO
import PhotosUI
import UniformTypeIdentifiers
import SwiftUI

/// Displays elapsed execution duration for a run (or subagent), matching Desktop `RunWork.tsx`.
/// Completed durations render as static `Text` with zero timer overhead; active runs isolate
/// their 1-second `TimelineView` tick inside this leaf view so surrounding Markdown never re-renders.
struct RunElapsedDurationView: View, Equatable {
    let timing: RunTiming
    var prefix: String = L("用时 ", "Elapsed ")

    var body: some View {
        if let end = timing.end {
            if let formatted = LeverDuration.format(end.timeIntervalSince(timing.start)) {
                Text("\(prefix)\(formatted)")
                    .monospacedDigit()
            }
        } else if timing.isTicking {
            TimelineView(.periodic(from: .now, by: 1.0)) { context in
                let elapsed = max(0, context.date.timeIntervalSince(timing.start))
                if let formatted = LeverDuration.format(elapsed) {
                    Text("\(prefix)\(formatted)")
                        .monospacedDigit()
                }
            }
        }
    }
}

/// Renders a single Run (user bubble + quiet Desktop-style continuous Agent prose +
/// collapsible tool steps + compact aggregate diff badge + interactive approval/question cards).
/// Conforms to `Equatable` so unchanged completed turns never re-evaluate during live streaming or scroll.
struct RunTurnView: View, Equatable {
    let run: ArchiveRecord
    let requests: [ArchiveRecord]
    let agentName: String
    let agentAvatar: String?
    var agentAvatarSpec: AvatarSpec? = nil
    var deviceId: String? = nil
    var store: LeverStore? = nil
    var agentId: String = ""
    var agentRoots: [WorkspaceRoot] = []
    var primaryRootId: String? = nil
    let agentSeed: String
    let isBusy: Bool
    var isSessionCleared: Bool = false
    var showUserBubble: Bool = true
    var canRetry: Bool = true
    var canEditSent: Bool = false
    var automationName: String? = nil
    var onOpenAutomation: ((String) -> Void)? = nil
    var syncTransition: RunSyncTransition? = nil
    var lazySteps: [RunItem]? = nil
    var isLoadingSteps: Bool = false
    var onLoadSteps: ((String) -> Void)? = nil
    let onAnswer: (ArchiveRecord, RequestAnswer?, Bool) -> Void
    var onCancelTimeout: ((String) -> Void)? = nil
    var onClarifyRequest: ((ArchiveRecord, String) async throws -> Void)? = nil
    let onStop: (String) -> Void
    var onPause: ((String) -> Void)? = nil
    var onResume: ((String) -> Void)? = nil
    var onRetry: ((String) -> Void)? = nil
    var onCancelAutoRetry: ((String) -> Void)? = nil
    var onResolveUnknown: ((String) -> Void)? = nil
    var onFork: ((String) -> Void)? = nil
    var onQuote: ((MessageQuote) -> Void)? = nil
    var onForward: ((MessageQuote) -> Void)? = nil
    var onEditSent: ((ArchiveRecord) -> Void)? = nil
    var onOpenRunDependency: ((RunDependency) -> Void)? = nil
    var delegatedRuns: [DelegatedRunSpec] = []
    var localChildRequestsByRun: [String: [ArchiveRecord]] = [:]
    var onPeekDelegation: ((DelegationPeekItem) -> Void)? = nil
    var onInspectSubagent: ((SubagentInspectSheetItem) -> Void)? = nil
    var onStopDelegation: ((DelegatedRunSpec) -> Void)? = nil
    var onAnswerRemoteDelegation: ((DelegatedRunSpec, ArchiveRecord, RequestAnswer?, Bool) -> Void)? = nil
    var onOpenCreatedAgent: ((CreatedAgentRef) -> Void)? = nil
    var onInspectCreatedAgent: ((CreatedAgentRef) -> Void)? = nil
    var onOpenCreatedTopic: ((CreatedTopicRef) -> Void)? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize

    @State private var showChanges = false
    @State private var showTools = false
    @State private var expandedToolIds: Set<String> = []
    @State private var toolOutputs: [String: String] = [:]
    @State private var failedOutputs: Set<String> = []
    @State private var expandQuietWatchTurn = false
    @State private var showWatchPrompt = false
    @State private var localSubagentSheet: SubagentInspectSheetItem? = nil

    static func == (lhs: RunTurnView, rhs: RunTurnView) -> Bool {
        lhs.run == rhs.run
            && lhs.deviceId == rhs.deviceId && lhs.agentId == rhs.agentId
            && lhs.agentRoots == rhs.agentRoots
            && lhs.primaryRootId == rhs.primaryRootId
            && lhs.requests == rhs.requests
            && lhs.delegatedRuns == rhs.delegatedRuns
            && lhs.localChildRequestsByRun == rhs.localChildRequestsByRun
            && lhs.agentName == rhs.agentName
            && lhs.agentAvatar == rhs.agentAvatar
            && lhs.agentAvatarSpec == rhs.agentAvatarSpec
            && lhs.isBusy == rhs.isBusy
            && lhs.isSessionCleared == rhs.isSessionCleared
            && lhs.showUserBubble == rhs.showUserBubble
            && lhs.canRetry == rhs.canRetry
            && lhs.canEditSent == rhs.canEditSent
            && lhs.automationName == rhs.automationName
            && lhs.syncTransition == rhs.syncTransition
            && lhs.lazySteps == rhs.lazySteps
            && lhs.isLoadingSteps == rhs.isLoadingSteps
    }

    private var device: DeviceInfo? { store?.devices.first { $0.id == deviceId } }

    private var userText: String {
        run.text?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    private var requestsById: [String: ArchiveRecord] {
        Dictionary(requests.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest })
    }

    private var breakdown: RunResponseBreakdown {
        RunResponseBreakdown.build(
            run: run,
            effectiveStatus: effectiveStatus,
            requestsById: requestsById,
            hasDelegatedRuns: !delegatedRuns.isEmpty,
            lazySteps: lazySteps
        )
    }

    private static func isResolvedQuestion(_ req: ArchiveRecord) -> Bool {
        req.status != "pending" && req.type == "question" && !(req.questions ?? []).isEmpty
    }

    private static func isResolvedApproval(_ req: ArchiveRecord) -> Bool {
        req.status != "pending" && !isResolvedQuestion(req)
    }

    private func unanchoredResolvedQuestions(anchored: Set<String>) -> [ArchiveRecord] {
        requests.filter { !anchored.contains($0.id) && Self.isResolvedQuestion($0) }
    }

    private func foldedResolvedApprovals(anchored: Set<String>) -> [ArchiveRecord] {
        requests.filter { !anchored.contains($0.id) && Self.isResolvedApproval($0) }
    }

    private func unanchoredPendingRequests(anchored: Set<String>, subagentIds: Set<String>) -> [ArchiveRecord] {
        requests.filter { req in
            guard req.status == "pending", !anchored.contains(req.id) else { return false }
            if let subId = req.subagentId, !subId.isEmpty, subagentIds.contains(subId) {
                return false
            }
            return true
        }
    }

    private static func workSummaryLabel(toolCount: Int, textCount: Int, approvalCount: Int = 0) -> String {
        var parts: [String] = []
        if toolCount > 0 {
            if textCount == 0 && approvalCount == 0 {
                parts.append(L("\(toolCount) 个执行步骤", toolCount == 1 ? "1 step" : "\(toolCount) steps"))
            } else {
                parts.append(L("\(toolCount) 个步骤", toolCount == 1 ? "1 step" : "\(toolCount) steps"))
            }
        }
        if textCount > 0 {
            if toolCount == 0 && approvalCount == 0 {
                parts.append(L("\(textCount) 条中间输出", textCount == 1 ? "1 intermediate output" : "\(textCount) intermediate outputs"))
            } else {
                parts.append(L("\(textCount) 条输出", textCount == 1 ? "1 output" : "\(textCount) outputs"))
            }
        }
        if approvalCount > 0 {
            parts.append(L("\(approvalCount) 项审批", approvalCount == 1 ? "1 approval" : "\(approvalCount) approvals"))
        }
        return parts.joined(separator: " · ")
    }

    private static func resolvedApprovalOutcome(_ req: ArchiveRecord) -> (label: String, color: Color) {
        if req.autoAnswered == true {
            return (L("已超时按推荐继续", "Auto-continued"), LeverTheme.runningEmerald)
        }
        switch req.status {
        case "answered":
            if req.answer?.allow == false {
                return (L("已拒绝", "Declined"), LeverTheme.unreadRed)
            }
            return (L("已允许", "Allowed"), LeverTheme.runningEmerald)
        case "cancelled":
            return (L("已取消", "Cancelled"), LeverTheme.inkTertiary)
        case "expired":
            return (L("已过期", "Expired"), LeverTheme.inkTertiary)
        default:
            return (runStatusLabel(req.status), LeverTheme.inkTertiary)
        }
    }

    @ViewBuilder
    private func resolvedApprovalWorkRow(_ req: ArchiveRecord) -> some View {
        let expandKey = "approval:\(req.id)"
        let isExpanded = expandedToolIds.contains(expandKey)
        let outcome = Self.resolvedApprovalOutcome(req)
        let title = (req.title?.isEmpty == false) ? req.title! : L("请求审批命令", "Approval")
        let detail = (req.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let clarifications = req.clarifications ?? []
        let source = requestSourceLabel(for: req)
        let canExpand = Self.canExpandDetail(detail) || detail.count > 90 || !clarifications.isEmpty

        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Circle()
                    .fill(outcome.color)
                    .frame(width: 6, height: 6)
                Text(title)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(isExpanded ? nil : 1)
                Spacer(minLength: 4)
                Text(outcome.label)
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
                if !detail.isEmpty {
                    Button {
                        UIPasteboard.general.string = detail
                        Haptics.light()
                    } label: {
                        Image(systemName: "doc.on.doc")
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 22, height: 20)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("复制审批内容", "Copy approval detail"))
                }
                if canExpand {
                    Image(systemName: "chevron.down")
                        .font(.system(size: 9.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .rotationEffect(.degrees(isExpanded ? 180 : 0))
                        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: isExpanded)
                }
            }
            if let source, !source.isEmpty {
                Text(source)
                    .font(.system(size: 10.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }
            if !detail.isEmpty {
                let shown = isExpanded ? detail : Self.collapsedDetailPreview(detail)
                Text(verbatim: shown)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(isExpanded ? nil : 2)
                    .textSelection(.enabled)
            }
            if isExpanded && !clarifications.isEmpty {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(clarifications) { item in
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("追问：\(item.question)", "Q: \(item.question)"))
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            if let ans = item.answer, !ans.isEmpty {
                                Text(ans)
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .textSelection(.enabled)
                            } else if item.status == "failed" {
                                Text(item.error?.isEmpty == false ? item.error! : L("追问失败", "Clarification failed"))
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.unreadRed)
                            }
                        }
                    }
                }
                .padding(.top, 2)
            }
        }
        .padding(8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        .contentShape(Rectangle())
        .onTapGesture {
            guard canExpand else { return }
            Haptics.light()
            beginInlineResize()
            if isExpanded {
                expandedToolIds.remove(expandKey)
            } else {
                expandedToolIds.insert(expandKey)
            }
        }
    }

    private func requestSourceLabel(for req: ArchiveRecord) -> String? {
        if let targetAid = req.delegationAgentId, !targetAid.isEmpty {
            if let dev = deviceId, let targetRec = store?.agentRecord(deviceId: dev, agentId: targetAid) {
                return L("委派协作确认 · 目标：\(targetRec.title ?? targetAid)", "Delegation confirmation · Target: \(targetRec.title ?? targetAid)")
            }
            return L("委派协作确认", "Delegation confirmation")
        }
        if let sub = req.subagentId, !sub.isEmpty {
            if let matched = breakdown.subagentItems.first(where: { $0.id == sub }) {
                let rawTitle = matched.title?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                if !rawTitle.isEmpty {
                    return L("来自子 Agent · \(rawTitle)", "From subagent · \(rawTitle)")
                }
            }
            return L("来自子 Agent", "From subagent")
        }
        return nil
    }

    @ViewBuilder
    private func requestCardView(for req: ArchiveRecord) -> some View {
        RequestActionCard(
            uploadStore: store, uploadDevice: deviceId,
            request: req,
            disabled: isBusy,
            sourceLabel: requestSourceLabel(for: req),
            onSubmit: { ans, allowRun in
                onAnswer(req, ans, allowRun)
            },
            onCancelTimeout: onCancelTimeout.map { handler in
                { handler(req.id) }
            },
            onClarify: onClarifyRequest.map { handler in
                { question in try await handler(req, question) }
            }
        )
        .transition(.opacity.combined(with: .scale(scale: 0.97, anchor: .top)))
    }

    @ViewBuilder
    private func collapsedTextRow(_ item: RunItem) -> some View {
        HStack(alignment: .top, spacing: 8) {
            RoundedRectangle(cornerRadius: 1, style: .continuous)
                .fill(LeverTheme.hairlineStrong)
                .frame(width: 2)
            MarkdownTextView(
                text: item.displayText,
                foreground: LeverTheme.inkSecondary,
                isStreaming: false,
                citations: item.citations
            )
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .fixedSize(horizontal: false, vertical: true)
        .padding(.horizontal, 4)
        .padding(.vertical, 3)
    }

    private static func canExpandDetail(_ detail: String) -> Bool {
        if detail.utf8.count > 480 { return true }
        if detail.utf8.contains(0x0A) { return true }
        return detail.count > 160
    }

    private static func collapsedDetailPreview(_ detail: String) -> String {
        guard detail.utf8.count > 600 else { return detail }
        var lines = 0
        var chars = 0
        var idx = detail.startIndex
        while idx < detail.endIndex && chars < 560 && lines < 6 {
            if detail[idx] == "\n" { lines += 1 }
            chars += 1
            idx = detail.index(after: idx)
        }
        return idx < detail.endIndex ? String(detail[..<idx]) + "…" : detail
    }

    @ViewBuilder
    private func toolStepCard(_ item: RunItem) -> some View {
        let isExpanded = expandedToolIds.contains(item.id)
        let liveBox = isActive && item.streamsText ? store?.liveItemTextBox(runId: run.id, itemId: item.id, initialText: item.text ?? "") : nil
        let needsOutput = (item.text ?? "").isEmpty && item.detailIds == [item.id]
        let detail = (needsOutput ? toolOutputs[item.id] : item.text) ?? ""
        let canExpand = liveBox != nil || Self.canExpandDetail(detail)
        let subagentTiming: RunTiming? = {
            guard let sub = item.subagent,
                  let subStart = LeverDate.parse(sub.startedAt) else { return nil }
            if let subEnd = LeverDate.parse(sub.finishedAt) {
                return subEnd >= subStart ? RunTiming(start: subStart, end: subEnd, isTicking: false) : nil
            }
            let ticking = item.status == "running" || item.status == "waiting_user"
            return ticking ? RunTiming(start: subStart, end: nil, isTicking: true) : nil
        }()
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                Text(item.title?.isEmpty == false ? item.title! : item.kind)
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(isExpanded ? nil : 2)
                Spacer(minLength: 4)
                if let model = item.subagent?.model, !model.isEmpty {
                    Text(model).font(.caption2).lineLimit(1).foregroundStyle(LeverTheme.inkSecondary)
                }
                if let subagentTiming {
                    RunElapsedDurationView(timing: subagentTiming, prefix: "")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                if !detail.isEmpty || liveBox != nil {
                    Button {
                        UIPasteboard.general.string = liveBox?.text ?? detail
                        Haptics.light()
                    } label: {
                        Image(systemName: "doc.on.doc")
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 22, height: 20)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("复制步骤内容", "Copy step content"))
                }
                if canExpand {
                    Image(systemName: "chevron.down")
                        .font(.system(size: 9.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .rotationEffect(.degrees(isExpanded ? 180 : 0))
                        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: isExpanded)
                }
            }
            if let liveBox {
                LiveToolDetailTextView(box: liveBox, isExpanded: isExpanded)
            } else if needsOutput && toolOutputs[item.id] == nil {
                Text(failedOutputs.contains(item.id) ? L("暂时无法加载输出", "Output unavailable") : "…")
                    .font(.caption)
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .task(id: item.id) {
                        guard let store, let deviceId else { return }
                        do {
                            let output = try await store.loadToolOutput(deviceId: deviceId, runId: run.id, itemId: item.id)
                            if !Task.isCancelled { toolOutputs[item.id] = output }
                        } catch {
                            if !Task.isCancelled { failedOutputs.insert(item.id) }
                        }
                    }
            } else if !detail.isEmpty {
                let shown = isExpanded ? detail : Self.collapsedDetailPreview(detail)
                Text(verbatim: shown)
                    .font(.system(size: 11, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(isExpanded ? nil : 4)
                    .textSelection(.enabled)
            }
            if let imageFiles = item.imageFiles, !imageFiles.isEmpty,
               let deviceId, !deviceId.isEmpty,
               NodeAction.workspace.unavailable(on: device) == nil {
                RunItemImagesStrip(
                    deviceId: deviceId,
                    runId: run.id,
                    files: imageFiles
                )
            }
        }
        .padding(8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        .contentShape(Rectangle())
        .onTapGesture {
            guard canExpand else { return }
            Haptics.light()
            beginInlineResize()
            if isExpanded {
                expandedToolIds.remove(item.id)
            } else {
                expandedToolIds.insert(item.id)
            }
        }
    }

    @ViewBuilder
    private var loadingStepsRow: some View {
        HStack(spacing: 8) {
            ProgressView()
                .scaleEffect(0.68)
                .tint(LeverTheme.inkTertiary)
            Text(L("正在按需加载执行步骤…", "Loading execution steps…"))
                .font(.system(size: 11.5))
                .foregroundStyle(LeverTheme.inkTertiary)
            Spacer()
        }
        .padding(10)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    @ViewBuilder
    private var retryStepsRow: some View {
        HStack(spacing: 8) {
            Text(L("未能加载执行步骤", "Failed to load steps"))
                .font(.system(size: 11.5))
                .foregroundStyle(LeverTheme.inkTertiary)
            Spacer()
            Button(L("重试", "Retry")) {
                beginInlineResize(awaitsAsyncContent: true)
                onLoadSteps?(run.id)
            }
            .font(.system(size: 11.5, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .buttonStyle(.plain)
        }
        .padding(10)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    private var effectiveStatus: String? {
        if isSessionCleared && run.status == "paused" {
            return "interrupted"
        }
        return run.status
    }

    private var activeRunLabel: String {
        if run.pauseRequested == true { return L("暂停中…", "Pausing…") }
        if effectiveStatus == "running", let position = run.modelQueuePosition {
            return position > 0
                ? L("模型排队中 · 第 \(position) 位", "Model queue · Position \(position)")
                : L("模型排队中", "Waiting for model capacity")
        }
        return runStatusLabel(effectiveStatus)
    }

    private var isSendingPending: Bool {
        effectiveStatus == "sending"
    }

    private var isActive: Bool {
        isActiveRunStatus(effectiveStatus)
    }

    private var isPaused: Bool {
        !isSessionCleared && run.status == "paused"
    }

    private var isUnverifiable: Bool {
        effectiveStatus == "unverifiable"
    }

    private var isAutomationRun: Bool {
        !(run.automationId ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var resolvedAutomationTitle: String {
        let trimmed = automationName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? L("会话盯盘", "Session Watch") : trimmed
    }

    private var isCollapsibleQuietWatchRun: Bool {
        isAutomationRun
            && run.quiet == true
            && effectiveStatus == "completed"
            && (run.notifications ?? []).isEmpty
            && requests.isEmpty
            && (run.error ?? "").isEmpty
            && delegatedRuns.isEmpty
            && (run.createdAgents ?? []).isEmpty
            && (run.createdTopics ?? []).isEmpty
    }

    private var watchTriggerColor: Color {
        if effectiveStatus == "failed" || !(run.error ?? "").isEmpty {
            return LeverTheme.unreadRed
        }
        if effectiveStatus == "waiting_user" || !(run.notifications ?? []).isEmpty {
            return LeverTheme.approvalAmber
        }
        if isActive {
            return LeverTheme.runningEmerald
        }
        return LeverTheme.inkTertiary
    }

    private var watchTriggerCaption: String {
        let title = resolvedAutomationTitle
        if isActive {
            return L("盯盘「\(title)」触发 · 巡检中", "Watch “\(title)” · Checking")
        }
        if effectiveStatus == "failed" || !(run.error ?? "").isEmpty {
            return L("盯盘「\(title)」触发异常", "Watch “\(title)” failed")
        }
        if !(run.notifications ?? []).isEmpty {
            return L("盯盘「\(title)」触发提醒", "Watch “\(title)” alerted")
        }
        if run.quiet == true {
            return L("盯盘「\(title)」静默巡检", "Quiet watch “\(title)”")
        }
        return L("盯盘「\(title)」触发", "Triggered by “\(title)”")
    }

    @ViewBuilder
    private var collapsedQuietWatchRow: some View {
        let timeLabel = LeverDate.compact(run.createdAt)
        Button {
            Haptics.light()
            beginInlineResize()
            expandQuietWatchTurn = true
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "dot.radiowaves.left.and.right")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("静默巡检 · \(resolvedAutomationTitle)", "Quiet check · \(resolvedAutomationTitle)"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
                if !timeLabel.isEmpty {
                    Text("· \(timeLabel)")
                        .font(.system(size: 11.5).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
                Spacer(minLength: 4)
                Image(systemName: "chevron.down")
                    .font(.system(size: 9.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 7)
            .background(LeverTheme.surfaceInset.opacity(0.8), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private var watchTriggerHeaderView: some View {
        let timeLabel = LeverDate.compact(run.createdAt)
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                Image(systemName: "dot.radiowaves.left.and.right")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(watchTriggerColor)

                if let aid = run.automationId, !aid.isEmpty, let onOpenAutomation {
                    Button {
                        Haptics.light()
                        onOpenAutomation(aid)
                    } label: {
                        HStack(spacing: 3) {
                            Text(watchTriggerCaption)
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(effectiveStatus == "failed" ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                                .lineLimit(1)
                            Image(systemName: "arrow.up.right")
                                .font(.system(size: 9, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .buttonStyle(.plain)
                } else {
                    Text(watchTriggerCaption)
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(effectiveStatus == "failed" ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                        .lineLimit(1)
                }

                if !timeLabel.isEmpty {
                    Text("· \(timeLabel)")
                        .font(.system(size: 11).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }

                Spacer(minLength: 4)

                if !userText.isEmpty {
                    Button {
                        Haptics.light()
                        beginInlineResize()
                        showWatchPrompt.toggle()
                    } label: {
                        Text(showWatchPrompt ? L("收起指令", "Hide") : L("指令", "Prompt"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .buttonStyle(.plain)
                }

                if isCollapsibleQuietWatchRun {
                    Button {
                        Haptics.light()
                        beginInlineResize()
                        expandQuietWatchTurn = false
                    } label: {
                        Image(systemName: "chevron.up")
                            .font(.system(size: 9.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 20, height: 20)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("折叠静默巡检", "Collapse quiet check"))
                }
            }

            if showWatchPrompt && !userText.isEmpty {
                Text(userText)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 7)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .textSelection(.enabled)
            }
        }
        .padding(.leading, 35)
    }

    private var diffSummary: (files: Int, additions: Int, deletions: Int)? {
        run.resolvedDiff
    }

    private var runTiming: RunTiming? {
        if syncTransition == .completedSyncing || syncTransition == .failedSyncing {
            return nil
        }
        return run.resolvedRunTiming(effectiveStatus: effectiveStatus)
    }

    private func syncTransitionLabel(_ transition: RunSyncTransition) -> String {
        switch transition {
        case .completedSyncing:
            return L("任务已完成，正在同步结果…", "Task completed, syncing result…")
        case .failedSyncing:
            return L("执行已结束，正在同步状态…", "Run ended, syncing status…")
        case .refreshingState:
            return L("正在同步最新状态…", "Syncing latest status…")
        }
    }

    private struct StructuralMotionKey: Equatable {
        let contentCount: Int
        let hasWork: Bool
        let isWorkCollapsed: Bool
        let collapsedTextCount: Int
        let hasTiming: Bool
        let isSendingPending: Bool
        let isActive: Bool
        let isPaused: Bool
        let isUnverifiable: Bool
        let hasError: Bool
        let hasDiff: Bool
        let requestCount: Int
        let resolvedApprovalCount: Int
        let notificationCount: Int
    }

    private func structuralMotionKey(for breakdown: RunResponseBreakdown, resolvedApprovalCount: Int) -> StructuralMotionKey {
        StructuralMotionKey(
            contentCount: breakdown.visibleContentItems.count,
            hasWork: breakdown.hasCollapsibleWork || resolvedApprovalCount > 0,
            isWorkCollapsed: breakdown.isWorkCollapsed,
            collapsedTextCount: breakdown.collapsedTextItems.count,
            hasTiming: runTiming != nil,
            isSendingPending: isSendingPending,
            isActive: isActive,
            isPaused: isPaused,
            isUnverifiable: isUnverifiable,
            hasError: !(run.error ?? "").isEmpty,
            hasDiff: diffSummary != nil,
            requestCount: requests.count,
            resolvedApprovalCount: resolvedApprovalCount,
            notificationCount: (run.notifications ?? []).count
        )
    }

    var body: some View {
        let resolvedDevice = self.device
        let breakdown = self.breakdown
        let visibleContentItems = breakdown.visibleContentItems
        let lastTextItemId = visibleContentItems.last(where: { $0.kind == "text" })?.id
        let textItemCount = visibleContentItems.reduce(0) { $0 + ($1.kind == "text" ? 1 : 0) }
        let managedSubagents = delegatedRuns.filter { $0.subagent == true }
        let peerDelegatedRuns = delegatedRuns.filter { $0.subagent != true }
        let unifiedSubagents = UnifiedSubagentItem.buildAll(
            run: run,
            nativeItems: breakdown.subagentItems,
            managedRuns: managedSubagents,
            runRequests: requests,
            localChildRequestsByRun: localChildRequestsByRun
        )
        let nativeSubagentIdSet = Set(breakdown.subagentItems.map(\.id))
        let subagentsBeforeBody = !unifiedSubagents.isEmpty && !isActive && effectiveStatus != "waiting_user"
        let resolvedUnanchored = unanchoredResolvedQuestions(anchored: breakdown.anchoredQuestionIds)
        let resolvedApprovals = foldedResolvedApprovals(anchored: breakdown.anchoredQuestionIds)
        let hasCollapsibleWorkSection = breakdown.hasCollapsibleWork || !resolvedApprovals.isEmpty
        let trailingUnanchored = unanchoredPendingRequests(
            anchored: breakdown.anchoredQuestionIds,
            subagentIds: nativeSubagentIdSet
        )
        VStack(alignment: .leading, spacing: 11) {
            if isCollapsibleQuietWatchRun && !expandQuietWatchTurn {
                collapsedQuietWatchRow
            } else {
            let runAttachments = run.attachments ?? []
            let terminalRefs = (run.references ?? []).filter { $0.kind == "terminalOutput" && $0.terminal != nil }
            let receipts = run.delegationReceipts ?? []
            if !receipts.isEmpty {
                DelegationReceiptsBannerView(
                    receipts: receipts,
                    parentDeviceId: deviceId,
                    store: store,
                    onPeekReceipt: onPeekDelegation.map { handler in
                        { receipt in handler(.fromReceipt(receipt)) }
                    }
                )
            } else if isAutomationRun {
                watchTriggerHeaderView
            } else if showUserBubble && (!userText.isEmpty || !runAttachments.isEmpty || !terminalRefs.isEmpty || run.quote != nil) {
                HStack {
                    Spacer(minLength: 48)
                    VStack(alignment: .trailing, spacing: 6) {
                        if !terminalRefs.isEmpty {
                            TerminalOutputChipsRow(references: terminalRefs)
                        }
                        if !runAttachments.isEmpty {
                            AttachmentPreviewViews(attachments: runAttachments, device: device, store: store)
                        }

                        if !userText.isEmpty || run.quote != nil {
                            VStack(alignment: .leading, spacing: 6) {
                                if let q = run.quote {
                                    QuotedMessageBannerView(quote: q, isOnUserBubble: true)
                                }
                                if !userText.isEmpty {
                                    CollapsibleUserBubbleContent(messageId: run.id) {
                                        MarkdownTextView(
                                            text: userText,
                                            foreground: LeverTheme.userBubbleInk,
                                            isUserBubble: true,
                                            enableTextMenu: false
                                        )
                                    }
                                }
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

                        if !isSendingPending && !isUnverifiable && run.status != "queued" && !userText.isEmpty {
                            let showEdit = canEditSent && run.canEditSentMessage && onEditSent != nil
                            if onQuote != nil || onForward != nil || showEdit {
                                let userQuote = MessageQuote(
                                    runId: run.id,
                                    role: "user",
                                    author: "",
                                    text: String(userText.prefix(240))
                                )
                                HStack(spacing: 12) {
                                    if let onQuote {
                                        Button {
                                            Haptics.light()
                                            onQuote(userQuote)
                                        } label: {
                                            Image(systemName: "arrowshape.turn.up.left")
                                                .font(.system(size: 11.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        .buttonStyle(.plain)
                                        .accessibilityLabel(L("引用回复", "Quote"))
                                    }
                                    if let onForward {
                                        Button {
                                            Haptics.light()
                                            onForward(userQuote)
                                        } label: {
                                            Image(systemName: "arrowshape.turn.up.forward")
                                                .font(.system(size: 11.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        .buttonStyle(.plain)
                                        .accessibilityLabel(L("转发消息", "Forward"))
                                    }
                                    if showEdit, let onEditSent {
                                        Button {
                                            Haptics.light()
                                            onEditSent(run)
                                        } label: {
                                            Image(systemName: "pencil")
                                                .font(.system(size: 11.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(isBusy)
                                        .accessibilityLabel(L("编辑重发", "Edit and resend"))
                                    }
                                }
                                .padding(.trailing, 4)
                            }
                        }
                    }
                }
            }

            if !(run.waitingOn ?? []).isEmpty {
                WaitingDependenciesView(
                    run: run,
                    compact: false,
                    showActions: false,
                    onOpenDependency: onOpenRunDependency
                )
            }

            if !visibleContentItems.isEmpty || !unifiedSubagents.isEmpty || !resolvedUnanchored.isEmpty || hasCollapsibleWorkSection || runTiming != nil || isActive || isSendingPending || isPaused || isUnverifiable || diffSummary != nil || !(run.error ?? "").isEmpty || !(run.backgroundOutcome ?? "").isEmpty {
                HStack(alignment: .top, spacing: 9) {
                    AgentAvatarView(
                        name: agentName,
                        avatar: agentAvatar,
                        avatarSpec: agentAvatarSpec,
                        deviceId: deviceId,
                        store: store,
                        seed: agentSeed,
                        size: 26
                    )
                    .padding(.top, 2)

                    VStack(alignment: .leading, spacing: 8) {
                        if hasCollapsibleWorkSection {
                            Button {
                                let nextOpen = !showTools
                                let needsLazy = nextOpen && breakdown.needsLazyStepsLoad
                                beginInlineResize(awaitsAsyncContent: needsLazy)
                                showTools = nextOpen
                                if needsLazy {
                                    onLoadSteps?(run.id)
                                }
                            } label: {
                                HStack(spacing: 6) {
                                    Image(systemName: "chevron.right")
                                        .font(.system(size: 10, weight: .semibold))
                                        .frame(width: 10, height: 10)
                                        .rotationEffect(.degrees(showTools ? 90 : 0))
                                        .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: showTools)
                                    if let timing = runTiming {
                                        RunElapsedDurationView(timing: timing)
                                            .font(.system(size: 12, weight: .medium))
                                            .lineLimit(1)
                                            .layoutPriority(1)
                                        Text("·")
                                            .font(.system(size: 12, weight: .medium))
                                    }
                                    Text(Self.workSummaryLabel(
                                        toolCount: breakdown.displayedToolStepCount,
                                        textCount: breakdown.collapsedTextItems.count,
                                        approvalCount: resolvedApprovals.count
                                    ))
                                        .font(.system(size: 12, weight: .medium))
                                        .lineLimit(1)
                                    Spacer(minLength: 4)
                                    if isLoadingSteps {
                                        ProgressView()
                                            .scaleEffect(0.62)
                                            .tint(LeverTheme.inkTertiary)
                                    }
                                }
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .background(LeverTheme.surfaceInset)
                                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                            }
                            .buttonStyle(.plain)

                            if showTools {
                                VStack(alignment: .leading, spacing: 6) {
                                    if breakdown.hasCollapsibleWork {
                                        if breakdown.hasChronologicalInterleaving {
                                            if breakdown.expandedWorkItems.isEmpty && isLoadingSteps {
                                                loadingStepsRow
                                            } else if breakdown.expandedWorkItems.isEmpty {
                                                retryStepsRow
                                            } else {
                                                ForEach(breakdown.expandedWorkItems) { item in
                                                    if item.kind == "text" {
                                                        collapsedTextRow(item)
                                                    } else {
                                                        toolStepCard(item)
                                                    }
                                                }
                                            }
                                        } else {
                                            ForEach(breakdown.collapsedTextItems) { item in
                                                collapsedTextRow(item)
                                            }
                                            if breakdown.effectiveToolItems.isEmpty && isLoadingSteps {
                                                loadingStepsRow
                                            } else if breakdown.effectiveToolItems.isEmpty && breakdown.displayedToolStepCount > 0 {
                                                retryStepsRow
                                            } else {
                                                ForEach(breakdown.effectiveToolItems) { item in
                                                    toolStepCard(item)
                                                }
                                            }
                                        }
                                    }
                                    ForEach(resolvedApprovals) { req in
                                        resolvedApprovalWorkRow(req)
                                    }
                                }
                            }
                        } else if let timing = runTiming {
                            RunElapsedDurationView(timing: timing)
                                .font(.system(size: 12, weight: .regular))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.top, 3)
                        }

                        if subagentsBeforeBody {
                            CalmSubagentListView(
                                runId: run.id,
                                items: unifiedSubagents,
                                deviceId: deviceId,
                                store: store,
                                isBusy: isBusy,
                                onInspect: { picked in
                                    let sheetItem = SubagentInspectSheetItem(
                                        runId: run.id,
                                        items: unifiedSubagents,
                                        selectedId: picked.id,
                                        deviceId: deviceId,
                                        parentChatId: run.chatId ?? "",
                                        parentIsPrivate: run.isPrivate,
                                        agentId: agentId,
                                        agentRoots: agentRoots,
                                        primaryRootId: primaryRootId
                                    )
                                    if let onInspectSubagent {
                                        onInspectSubagent(sheetItem)
                                    } else {
                                        localSubagentSheet = sheetItem
                                    }
                                },
                                onAnswerLocal: onAnswer,
                                onCancelTimeout: onCancelTimeout,
                                onClarifyRequest: onClarifyRequest,
                                onAnswerRemote: onAnswerRemoteDelegation
                            )
                        }

                        ForEach(resolvedUnanchored) { req in
                            requestCardView(for: req)
                        }

                        ForEach(visibleContentItems) { item in
                            Group {
                                if item.kind == "question", let req = requestsById[item.id] {
                                    requestCardView(for: req)
                                } else if item.kind == "user" {
                                    let steerText = item.displayText.trimmingCharacters(in: .whitespacesAndNewlines)
                                    let steerAtts = item.displayAttachments
                                    VStack(alignment: .leading, spacing: 5) {
                                        HStack(spacing: 5) {
                                            Image(systemName: "arrow.turn.up.right")
                                                .font(.system(size: 9.5, weight: .semibold))
                                            Text(item.status == "running" ? L("追加中…", "Steering…") : (item.status == "unknown" ? L("追加状态待确认", "Steer status unconfirmed") : L("中途追加", "Steered")))
                                                .font(.system(size: 10.5, weight: .semibold))
                                        }
                                        .foregroundStyle(LeverTheme.inkTertiary)

                                        if !steerAtts.isEmpty {
                                            AttachmentPreviewViews(attachments: steerAtts, device: device, store: store, alignment: .leading)
                                        }
                                        if !steerText.isEmpty {
                                            CollapsibleUserBubbleContent(messageId: "\(run.id):\(item.id)") {
                                                MarkdownTextView(
                                                    text: steerText,
                                                    foreground: LeverTheme.userBubbleInk,
                                                    isUserBubble: true,
                                                    enableTextMenu: false
                                                )
                                                .equatable()
                                            }
                                                .padding(.horizontal, 12)
                                                .padding(.vertical, 8)
                                                .background(LeverTheme.userBubbleBg)
                                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                                .overlay(
                                                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                                                        .strokeBorder(LeverTheme.userBubbleBorder, lineWidth: 0.5)
                                                )
                                                .leverTextEditMenu(text: steerText, isUserBubble: true)
                                        }
                                    }
                                    .padding(.vertical, 2)
                                } else {
                                    let itemText = item.displayText
                                    let isItemStreaming = isActive && item.id == lastTextItemId
                                    let hasReports = run.notifications?.contains { $0.inline == true } == true
                                    let fullTurnProvider: (() -> String?)? = textItemCount > 1 || hasReports ? { [weak store, deviceId, chatId = run.chatId, runId = run.id, notices = run.notifications] in
                                        let text = store?.resolveFullTurnAssistantText(deviceId: deviceId, chatId: chatId, runId: runId)
                                            ?? breakdown.allVisibleAssistantText
                                        let reports = notices?.compactMap(\.inlineReportText) ?? []
                                        let full = ([text] + reports).filter { !$0.isEmpty }.joined(separator: "\n\n")
                                        return full.isEmpty ? nil : full
                                    } : nil
                                    let liveBox: LiveItemTextBox? = (isItemStreaming && item.status == "running")
                                        ? store?.liveItemTextBox(runId: run.id, itemId: item.id, initialText: itemText)
                                        : nil
                                    LiveStreamingMarkdownView(
                                        box: liveBox,
                                        fallbackText: itemText,
                                        foreground: LeverTheme.inkPrimary,
                                        isStreaming: isItemStreaming,
                                        citations: item.citations,
                                        fullTurnTextProvider: fullTurnProvider
                                    )
                                    .equatable()
                                }
                            }
                            .transition(.opacity.combined(with: .offset(y: 6)))
                        }

                        if !unifiedSubagents.isEmpty && !subagentsBeforeBody {
                            CalmSubagentListView(
                                runId: run.id,
                                items: unifiedSubagents,
                                deviceId: deviceId,
                                store: store,
                                isBusy: isBusy,
                                onInspect: { picked in
                                    let sheetItem = SubagentInspectSheetItem(
                                        runId: run.id,
                                        items: unifiedSubagents,
                                        selectedId: picked.id,
                                        deviceId: deviceId,
                                        parentChatId: run.chatId ?? "",
                                        parentIsPrivate: run.isPrivate,
                                        agentId: agentId,
                                        agentRoots: agentRoots,
                                        primaryRootId: primaryRootId
                                    )
                                    if let onInspectSubagent {
                                        onInspectSubagent(sheetItem)
                                    } else {
                                        localSubagentSheet = sheetItem
                                    }
                                },
                                onAnswerLocal: onAnswer,
                                onCancelTimeout: onCancelTimeout,
                                onClarifyRequest: onClarifyRequest,
                                onAnswerRemote: onAnswerRemoteDelegation
                            )
                        }

                        if let err = run.error, !err.isEmpty {
                            Text(err)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.unreadRed)
                                .padding(10)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(LeverTheme.unreadRed.opacity(0.09))
                                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                .transition(.opacity.combined(with: .offset(y: 4)))
                        }

                        if !isActive, let bgOutcome = run.backgroundOutcome, !bgOutcome.isEmpty {
                            BackgroundOutcomeNoticeView(outcome: bgOutcome)
                                .transition(.opacity)
                        }

                        if effectiveStatus == "failed", run.autoRetryAt != nil, let onCancelAutoRetry {
                            AutoRetryNoticeView(
                                run: run,
                                disabled: isBusy,
                                onCancel: { onCancelAutoRetry(run.id) }
                            )
                            .transition(.opacity)
                        }

                        if let chStatus = run.channelTurn?.status, !chStatus.isEmpty, (chStatus != "pending" || !isActive) {
                            let targetDevId = deviceId ?? resolvedDevice?.id ?? ""
                            let canRetryChannel = store != nil
                                && resolvedDevice?.online == true
                                && resolvedDevice?.revoked == false
                                && resolvedDevice?.draining != true
                                && resolvedDevice?.node?.draining != true
                                && resolvedDevice?.node?.readOnlyFs != true
                                && !targetDevId.isEmpty
                                && store?.hasNativeOwner(targetDevId) == true
                            ChannelReplyStatusView(
                                status: chStatus,
                                canRetry: canRetryChannel,
                                onRetry: { confirmUnknown in
                                    guard let store, !targetDevId.isEmpty else { return }
                                    try await store.retryChannelReply(
                                        deviceId: targetDevId,
                                        chatId: run.chatId ?? "",
                                        isPrivate: run.isPrivate,
                                        runId: run.id,
                                        confirmUnknown: confirmUnknown
                                    )
                                },
                                onFeedback: { msg in store?.showBanner(msg) }
                            )
                            .transition(.opacity)
                        }

                        let assistantReplyText = visibleContentItems
                            .filter { $0.kind == "text" }
                            .map(\.displayText)
                            .joined(separator: "\n\n")
                            .trimmingCharacters(in: .whitespacesAndNewlines)
                        let visibleDiffSummary = (!isActive && !isSendingPending && !isUnverifiable && run.status != "queued") ? diffSummary : nil
                        let showForkAction = !isActive && !isSendingPending && !isUnverifiable && effectiveStatus == "completed" && run.superseded != true && onFork != nil
                        let showAssistantQuoteActions = !isActive && !isSendingPending && !isUnverifiable && run.status != "queued" && !assistantReplyText.isEmpty && (onQuote != nil || onForward != nil)

                        if visibleDiffSummary != nil || showForkAction || showAssistantQuoteActions {
                            HStack(spacing: 8) {
                                if let diff = visibleDiffSummary {
                                    Button {
                                        Haptics.light()
                                        showChanges = true
                                    } label: {
                                        DiffSummaryBadge(files: diff.files, additions: diff.additions, deletions: diff.deletions)
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel(L("查看本轮变更", "View Turn Changes"))
                                    .sheet(isPresented: $showChanges) {
                                        RunChangesSheetView(
                                            device: device,
                                            agent: agentId,
                                            agentRoots: agentRoots,
                                            run: run
                                        )
                                    }
                                }
                                if showForkAction, let onFork {
                                    Button {
                                        Haptics.light()
                                        onFork(run.id)
                                    } label: {
                                        Image(systemName: "arrow.triangle.branch")
                                            .font(.system(size: 11, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .frame(width: 26, height: 22)
                                            .background(LeverTheme.surfaceInset, in: Capsule())
                                            .contentShape(Capsule())
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(isBusy)
                                    .accessibilityLabel(L("从此处开启新话题", "Fork new topic from here"))
                                }
                                if showAssistantQuoteActions {
                                    let assistantQuote = MessageQuote(
                                        runId: run.id,
                                        role: "assistant",
                                        author: agentName,
                                        text: String(assistantReplyText.prefix(240))
                                    )
                                    if let onQuote {
                                        Button {
                                            Haptics.light()
                                            onQuote(assistantQuote)
                                        } label: {
                                            Image(systemName: "arrowshape.turn.up.left")
                                                .font(.system(size: 11, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(width: 26, height: 22)
                                                .background(LeverTheme.surfaceInset, in: Capsule())
                                                .contentShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .accessibilityLabel(L("引用回复", "Quote reply"))
                                    }
                                    if let onForward {
                                        Button {
                                            Haptics.light()
                                            onForward(assistantQuote)
                                        } label: {
                                            Image(systemName: "arrowshape.turn.up.forward")
                                                .font(.system(size: 11, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(width: 26, height: 22)
                                                .background(LeverTheme.surfaceInset, in: Capsule())
                                                .contentShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .accessibilityLabel(L("转发回复", "Forward reply"))
                                    }
                                }
                                Spacer(minLength: 0)
                            }
                            .transition(.opacity)
                        }

                        if isSendingPending {
                            HStack(spacing: 8) {
                                PulsingStatusDot(color: LeverTheme.inkTertiary, size: 6.5)
                                Text(L("发送中…", "Sending…"))
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Spacer()
                            }
                            .frame(minHeight: 24)
                            .padding(.top, 2)
                            .transition(.opacity)
                        } else if isActive {
                            if let syncTransition {
                                HStack(spacing: 8) {
                                    ProgressView()
                                        .scaleEffect(0.72)
                                        .tint(LeverTheme.inkTertiary)
                                    Text(syncTransitionLabel(syncTransition))
                                        .font(.system(size: 12, weight: .medium))
                                        .foregroundStyle(syncTransition == .refreshingState ? LeverTheme.inkTertiary : LeverTheme.inkSecondary)
                                    Spacer()
                                }
                                .frame(minHeight: 24)
                                .padding(.top, 2)
                                .transition(.opacity)
                            } else if !run.isBackgroundWaiting {
                            HStack(spacing: 8) {
                                ProgressView()
                                    .scaleEffect(0.72)
                                    .tint(effectiveStatus == "unknown" ? LeverTheme.approvalAmber : LeverTheme.runningEmerald)
                                Text(activeRunLabel)
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle((effectiveStatus == "waiting_user" || effectiveStatus == "unknown") ? LeverTheme.approvalAmber : LeverTheme.runningEmerald)
                                Spacer()
                                if effectiveStatus == "unknown", let onResolveUnknown {
                                    Button {
                                        onResolveUnknown(run.id)
                                    } label: {
                                        HStack(spacing: 4) {
                                            Image(systemName: "checkmark.circle")
                                                .font(.system(size: 10, weight: .semibold))
                                            Text(L("标记已停止", "Mark Stopped"))
                                                .font(.system(size: 11.5, weight: .semibold))
                                        }
                                        .padding(.horizontal, 9)
                                        .padding(.vertical, 4)
                                        .background(LeverTheme.surfacePill)
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .clipShape(Capsule())
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(isBusy)
                                } else if effectiveStatus != "cancelling" {
                                    if run.canPause == true, let onPause {
                                        Button {
                                            onPause(run.id)
                                        } label: {
                                            HStack(spacing: 4) {
                                                Image(systemName: "pause.fill")
                                                    .font(.system(size: 9))
                                                Text(run.pauseRequested == true ? L("暂停中", "Pausing") : L("暂停", "Pause"))
                                                    .font(.system(size: 11.5, weight: .semibold))
                                            }
                                            .padding(.horizontal, 9)
                                            .padding(.vertical, 4)
                                            .background(LeverTheme.surfacePill)
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .clipShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(isBusy || run.pauseRequested == true)
                                    } else {
                                        Button {
                                            onStop(run.id)
                                        } label: {
                                            HStack(spacing: 4) {
                                                Image(systemName: "stop.fill")
                                                    .font(.system(size: 9))
                                                Text(L("停止", "Stop"))
                                                    .font(.system(size: 11.5, weight: .semibold))
                                            }
                                            .padding(.horizontal, 9)
                                            .padding(.vertical, 4)
                                            .background(LeverTheme.surfacePill)
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .clipShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(isBusy)
                                    }
                                }
                            }
                            .frame(minHeight: 24)
                            .padding(.top, 2)
                            .transition(.opacity)
                            }
                        } else if isPaused {
                            HStack(spacing: 8) {
                                HStack(spacing: 5) {
                                    Image(systemName: "pause.circle")
                                        .font(.system(size: 12, weight: .medium))
                                    Text(L("已暂停", "Paused"))
                                        .font(.system(size: 12, weight: .medium))
                                }
                                .foregroundStyle(LeverTheme.inkTertiary)

                                if run.superseded != true, let onResume {
                                    Button {
                                        onResume(run.id)
                                    } label: {
                                        HStack(spacing: 4) {
                                            Image(systemName: "play.fill")
                                                .font(.system(size: 9))
                                            Text(L("继续", "Resume"))
                                                .font(.system(size: 11.5, weight: .semibold))
                                        }
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 4)
                                        .background(LeverTheme.inkPrimary)
                                        .foregroundStyle(LeverTheme.surface)
                                        .clipShape(Capsule())
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(isBusy)
                                }
                                Spacer()
                            }
                            .padding(.top, 2)
                            .transition(.opacity)
                        } else if isUnverifiable {
                            HStack(spacing: 6) {
                                Image(systemName: "wifi.exclamationmark")
                                    .font(.system(size: 12, weight: .medium))
                                Text(L("连接中断，运行结果待确认", "Connection lost; run result unconfirmed"))
                                    .font(.system(size: 12, weight: .medium))
                                Spacer()
                            }
                            .foregroundStyle(LeverTheme.approvalAmber)
                            .padding(.top, 2)
                            .transition(.opacity)
                        } else if (effectiveStatus == "failed" || effectiveStatus == "interrupted"),
                                  run.superseded != true,
                                  canRetry,
                                  let onRetry {
                            let hasPartial = !visibleContentItems.isEmpty || breakdown.hasCollapsibleWork
                            HStack(spacing: 8) {
                                Text(runStatusLabel(effectiveStatus))
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(effectiveStatus == "failed" ? LeverTheme.unreadRed : LeverTheme.inkTertiary)

                                Button {
                                    onRetry(run.id)
                                } label: {
                                    HStack(spacing: 4) {
                                        Image(systemName: hasPartial ? "play.fill" : "arrow.clockwise")
                                            .font(.system(size: 9.5, weight: .semibold))
                                        Text(hasPartial ? L("继续", "Resume") : L("重试", "Retry"))
                                            .font(.system(size: 11.5, weight: .semibold))
                                    }
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 4)
                                    .background(LeverTheme.surfacePill)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                                .disabled(isBusy)
                                Spacer()
                            }
                            .padding(.top, 2)
                            .transition(.opacity)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
            }

            if !(run.notifications ?? []).isEmpty {
                let targetDeviceId = deviceId ?? resolvedDevice?.id ?? ""
                let canActNotices: Bool = {
                    guard let store, let dev = resolvedDevice, !targetDeviceId.isEmpty, run.superseded != true else { return false }
                    return dev.online && !dev.revoked && !dev.draining && dev.node?.draining != true && dev.node?.readOnlyFs != true && store.hasNativeOwner(targetDeviceId)
                }()
                let noticeReadOnlyHint: String? = {
                    guard let dev = resolvedDevice else { return L("宿主机离线，暂不可操作", "Host offline — read-only") }
                    if !dev.online || dev.revoked { return L("宿主机离线，暂不可操作", "Host offline — read-only") }
                    if dev.draining || dev.node?.draining == true { return L("设备正在下线，暂不可操作", "Device is draining") }
                    if dev.node?.readOnlyFs == true || targetDeviceId.isEmpty || store?.hasNativeOwner(targetDeviceId) != true { return L("仅查看权限，暂不可操作", "Read-only access") }
                    return nil
                }()
                RunNotificationsListView(
                    items: run.notifications ?? [],
                    highlightedNoticeId: store?.highlightedNoticeId,
                    canInteract: canActNotices,
                    readOnlyHint: noticeReadOnlyHint,
                    onCopy: { text in
                        UIPasteboard.general.string = text
                        Haptics.light()
                        store?.showBanner(L("已复制通知内容", "Notification copied"))
                    },
                    onAct: { actItems, globalNote in
                        guard let store, !targetDeviceId.isEmpty else { return false }
                        return try await store.actOnRunNotifications(
                            deviceId: targetDeviceId,
                            chatId: run.chatId ?? "",
                            isPrivate: run.isPrivate,
                            runId: run.id,
                            items: actItems,
                            note: globalNote
                        )
                    },
                    onFeedback: { msg in
                        store?.showBanner(msg)
                    }
                )
            }

            if !(run.createdAgents ?? []).isEmpty {
                CreatedAgentsListView(
                    items: run.createdAgents ?? [],
                    deviceId: deviceId,
                    store: store,
                    onOpenAgentChat: onOpenCreatedAgent,
                    onInspectAgent: onInspectCreatedAgent
                )
            }

            let createdTopics = (run.createdTopics ?? []).filter { topic in
                !delegatedRuns.contains {
                    $0.isBackgroundTopic && $0.chatId == topic.chatId && $0.sessionId == topic.sessionId
                }
            }
            if !createdTopics.isEmpty {
                CreatedTopicsListView(
                    items: createdTopics,
                    onOpenTopic: onOpenCreatedTopic
                )
            }

            if !peerDelegatedRuns.isEmpty {
                InlineDelegatedTasksView(
                    runs: peerDelegatedRuns,
                    localChildRequestsByRun: localChildRequestsByRun,
                    parentDeviceId: deviceId,
                    store: store,
                    isBusy: isBusy,
                    onPeek: onPeekDelegation.map { handler in
                        { dRun in
                            if dRun.isBackgroundTopic, dRun.chatId == run.chatId, let onOpenCreatedTopic {
                                onOpenCreatedTopic(CreatedTopicRef(sessionId: dRun.sessionId, chatId: dRun.chatId, title: dRun.title, requestKey: nil))
                            } else {
                                handler(.fromRun(dRun))
                            }
                        }
                    },
                    onStop: onStopDelegation,
                    onAnswerLocalChild: onAnswer,
                    onAnswerRemoteChild: onAnswerRemoteDelegation
                )
                .equatable()
            }

            ForEach(trailingUnanchored) { req in
                requestCardView(for: req)
            }
            }
        }
        .animation(showTools ? nil : .easeOut(duration: 0.22), value: structuralMotionKey(for: breakdown, resolvedApprovalCount: resolvedApprovals.count))
        .sheet(item: $localSubagentSheet) { sheet in
            SubagentDetailSheetView(
                store: store,
                sheet: sheet,
                onAnswerLocal: onAnswer,
                onAnswerRemote: onAnswerRemoteDelegation,
                onStopManaged: onStopDelegation
            )
        }
        .environment(
            \.leverMarkdownMedia,
            MarkdownMediaLoader(
                space: store?.activeSpace?.id,
                device: deviceId,
                agentId: agentId.isEmpty ? nil : agentId,
                roots: agentRoots,
                primaryRootId: primaryRootId,
                runId: run.id,
                canAccessWorkspace: NodeAction.workspace.unavailable(on: resolvedDevice) == nil,
                pipeline: ["workspace", "admin"].contains(resolvedDevice?.node?.accessLevel ?? "") ? store?.media.pipeline : nil
            )
        )
    }
}

private struct NotificationFlowLayout: Layout {
    var horizontalSpacing: CGFloat = 6
    var verticalSpacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        var rowWidth: CGFloat = 0
        var rowHeight: CGFloat = 0
        var totalHeight: CGFloat = 0
        var widest: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if rowWidth > 0 && rowWidth + horizontalSpacing + size.width > maxWidth {
                totalHeight += rowHeight + verticalSpacing
                widest = max(widest, rowWidth)
                rowWidth = size.width
                rowHeight = size.height
            } else {
                if rowWidth > 0 { rowWidth += horizontalSpacing }
                rowWidth += size.width
                rowHeight = max(rowHeight, size.height)
            }
        }
        totalHeight += rowHeight
        widest = max(widest, rowWidth)
        return CGSize(width: min(maxWidth, widest), height: totalHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        var y = bounds.minY
        var rowHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > bounds.minX && x + size.width > bounds.maxX {
                x = bounds.minX
                y += rowHeight + verticalSpacing
                rowHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + horizontalSpacing
            rowHeight = max(rowHeight, size.height)
        }
    }
}

private struct StagedNoticeChoice: Equatable {
    let actionId: String
    let label: String
}

struct RunNotificationsListView: View {
    let items: [PeerScriptNotification]
    var highlightedNoticeId: String? = nil
    var canInteract: Bool = false
    var readOnlyHint: String? = nil
    var onCopy: ((String) -> Void)? = nil
    var onAct: (([NotificationActItemBody], String?) async throws -> Bool)? = nil
    var onFeedback: ((String) -> Void)? = nil

    @State private var staged: [String: StagedNoticeChoice] = [:]
    @State private var editedPayloads: [String: String] = [:]
    @State private var cardNotes: [String: String] = [:]
    @State private var editingPayloadId: String? = nil
    @State private var noteOpenId: String? = nil
    @State private var globalNoteOpen: Bool = false
    @State private var globalNote: String = ""
    @State private var submittingKey: String? = nil

    private var multiMode: Bool {
        items.filter { $0.acted == nil && (!($0.actions ?? []).isEmpty || $0.payload != nil) }.count >= 2
    }

    private var pendingWithActionsCount: Int {
        items.filter { $0.acted == nil && !($0.actions ?? []).isEmpty }.count
    }

    private var stagedEntries: [(notice: PeerScriptNotification, choice: StagedNoticeChoice)] {
        items.compactMap { notice in
            guard notice.acted == nil, let choice = staged[notice.id] else { return nil }
            return (notice, choice)
        }
    }

    private var isSubmitting: Bool { submittingKey != nil }

    private var allStagedSilentDismiss: Bool {
        let entries = stagedEntries
        guard !entries.isEmpty else { return false }
        guard globalNote.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return false }
        return entries.allSatisfy { entry in
            guard let chosen = entry.notice.actions?.first(where: { $0.id == entry.choice.actionId }),
                  chosen.style == "subtle" else { return false }
            let trimmedNote = (cardNotes[entry.notice.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmedNote.isEmpty { return false }
            if let payload = entry.notice.payload, let editedRaw = editedPayloads[entry.notice.id],
               editedRaw.trimmingCharacters(in: .whitespacesAndNewlines) != payload.text.trimmingCharacters(in: .whitespacesAndNewlines) {
                return false
            }
            return true
        }
    }

    private func buildActItem(notice: PeerScriptNotification, actionId: String) -> NotificationActItemBody {
        let trimmedNote = (cardNotes[notice.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let editedRaw = editedPayloads[notice.id]
        let chosenAction = notice.actions?.first(where: { $0.id == actionId })
        let isFirstAction = (notice.actions?.first?.id == actionId) && chosenAction?.style != "subtle"
        let modified: Bool = {
            guard let payload = notice.payload, let editedRaw else { return false }
            return editedRaw.trimmingCharacters(in: .whitespacesAndNewlines) != payload.text.trimmingCharacters(in: .whitespacesAndNewlines)
        }()
        var finalEdited: String? = nil
        if let payload = notice.payload {
            if modified {
                let t = (editedRaw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                if !t.isEmpty { finalEdited = t }
            } else if isFirstAction {
                let t = payload.text.trimmingCharacters(in: .whitespacesAndNewlines)
                if !t.isEmpty { finalEdited = t }
            }
        }
        return NotificationActItemBody(
            noticeId: notice.id,
            actionId: actionId.isEmpty ? nil : actionId,
            editedText: finalEdited,
            note: trimmedNote.isEmpty ? nil : trimmedNote
        )
    }

    private func submit(actItems: [NotificationActItemBody], note: String?, key: String, toastLabel: String?) {
        guard canInteract, !isSubmitting, let onAct, !actItems.isEmpty else { return }
        submittingKey = key
        Task {
            do {
                let dismissed = try await onAct(actItems, note)
                await MainActor.run {
                    let actedIds = Set(actItems.map(\.noticeId))
                    for id in actedIds { staged.removeValue(forKey: id) }
                    if let ep = editingPayloadId, actedIds.contains(ep) { editingPayloadId = nil }
                    if let np = noteOpenId, actedIds.contains(np) { noteOpenId = nil }
                    globalNote = ""
                    globalNoteOpen = false
                    submittingKey = nil
                    Haptics.light()
                    if dismissed {
                        if actItems.count > 1 {
                            onFeedback?(L("已清理 \(actItems.count) 项卡片", "Cleared \(actItems.count) cards"))
                        } else if let toastLabel, !toastLabel.isEmpty {
                            onFeedback?(L("\(toastLabel) · 已清理", "\(toastLabel) · Cleared"))
                        } else {
                            onFeedback?(L("已清理待处理", "Cleared"))
                        }
                    } else if actItems.count > 1 {
                        onFeedback?(L("已合并发送 \(actItems.count) 项卡片操作", "Sent \(actItems.count) actions together"))
                    } else if let toastLabel, !toastLabel.isEmpty {
                        onFeedback?(L("已发送「\(toastLabel)」", "Sent \"\(toastLabel)\""))
                    } else {
                        onFeedback?(L("已发送卡片回复", "Reply sent"))
                    }
                }
            } catch {
                await MainActor.run {
                    submittingKey = nil
                    onFeedback?(error.localizedDescription)
                }
            }
        }
    }

    private func handleSelectAction(notice: PeerScriptNotification, action: PeerNotificationAction) {
        guard canInteract, !isSubmitting, notice.acted == nil else { return }
        if !multiMode {
            let item = buildActItem(notice: notice, actionId: action.id)
            submit(actItems: [item], note: nil, key: "\(notice.id):\(action.id)", toastLabel: action.label)
            return
        }
        Haptics.light()
        if staged[notice.id]?.actionId == action.id {
            staged.removeValue(forKey: notice.id)
        } else {
            staged[notice.id] = StagedNoticeChoice(actionId: action.id, label: action.label)
        }
    }

    private func autoStagePreferredIfNeeded(_ notice: PeerScriptNotification) {
        guard multiMode, notice.acted == nil, staged[notice.id] == nil, let actions = notice.actions, !actions.isEmpty else { return }
        let preferred = actions.first(where: { $0.style == "primary" }) ?? actions[0]
        staged[notice.id] = StagedNoticeChoice(actionId: preferred.id, label: preferred.label)
    }

    private func commitBatch() {
        let entries = stagedEntries
        guard !entries.isEmpty else { return }
        let actItems = entries.map { buildActItem(notice: $0.notice, actionId: $0.choice.actionId) }
        let trimmedGlobal = globalNote.trimmingCharacters(in: .whitespacesAndNewlines)
        submit(
            actItems: actItems,
            note: trimmedGlobal.isEmpty ? nil : trimmedGlobal,
            key: "batch",
            toastLabel: entries.count == 1 ? entries[0].choice.label : nil
        )
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            ForEach(items) { notice in
                RunNotificationCardView(
                    notice: notice,
                    isHighlighted: highlightedNoticeId == notice.id,
                    multiMode: multiMode,
                    canInteract: canInteract && onAct != nil,
                    readOnlyHint: readOnlyHint,
                    busy: isSubmitting,
                    submittingKey: submittingKey,
                    staged: staged[notice.id],
                    editedPayload: editedPayloads[notice.id],
                    note: cardNotes[notice.id] ?? "",
                    editingPayload: editingPayloadId == notice.id,
                    noteOpen: noteOpenId == notice.id,
                    onCopy: onCopy,
                    onSelectAction: { action in handleSelectAction(notice: notice, action: action) },
                    onOpenPayloadEdit: { editingPayloadId = notice.id },
                    onChangePayload: { editedPayloads[notice.id] = $0 },
                    onResetPayload: { editedPayloads.removeValue(forKey: notice.id) },
                    onFinishPayloadEdit: {
                        editingPayloadId = nil
                        autoStagePreferredIfNeeded(notice)
                    },
                    onToggleNote: { open in noteOpenId = open ? notice.id : nil },
                    onChangeNote: { cardNotes[notice.id] = $0 },
                    onConfirmNote: {
                        noteOpenId = nil
                        if !(cardNotes[notice.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            autoStagePreferredIfNeeded(notice)
                        }
                    },
                    onSubmitPlainReply: {
                        let trimmed = (cardNotes[notice.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                        guard !trimmed.isEmpty else { return }
                        let item = buildActItem(notice: notice, actionId: "")
                        submit(actItems: [item], note: nil, key: "\(notice.id):reply", toastLabel: nil)
                    }
                )
            }

            if multiMode && canInteract && onAct != nil {
                if stagedEntries.isEmpty {
                    HStack(spacing: 8) {
                        Text(L("点选各卡片胶囊暂存，选完一次合并发送", "Select capsules across cards, then send once"))
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .fixedSize(horizontal: false, vertical: true)
                        Spacer(minLength: 4)
                        if pendingWithActionsCount >= 2 {
                            LiquidGlassCapsuleButton(
                                title: L("全选默认建议", "Select Defaults"),
                                systemImage: "sparkles",
                                size: .xs
                            ) {
                                for n in items where n.acted == nil {
                                    if let actions = n.actions, !actions.isEmpty {
                                        let preferred = actions.first(where: { $0.style == "primary" }) ?? actions[0]
                                        staged[n.id] = StagedNoticeChoice(actionId: preferred.id, label: preferred.label)
                                    }
                                }
                            }
                            .disabled(isSubmitting)
                        }
                    }
                    .padding(.horizontal, 2)
                } else {
                    VStack(alignment: .leading, spacing: 8) {
                        NotificationFlowLayout(horizontalSpacing: 5, verticalSpacing: 5) {
                            Text("\(stagedEntries.count)")
                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.canvas)
                                .padding(.horizontal, 7)
                                .frame(height: 20)
                                .background(LeverTheme.inkPrimary, in: Capsule())

                            ForEach(stagedEntries, id: \.notice.id) { entry in
                                let badge = entry.notice.badge?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                                Text(badge.isEmpty ? entry.choice.label : "\(badge) · \(entry.choice.label)")
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                    .padding(.horizontal, 8)
                                    .padding(.vertical, 3)
                                    .background(LeverTheme.surfaceInset, in: Capsule())
                            }
                        }

                        if globalNoteOpen {
                            HStack(spacing: 6) {
                                TextField(L("附加一句统一说明（可选）…", "Optional overall note…"), text: $globalNote)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .textFieldStyle(.plain)
                                    .disabled(isSubmitting)
                                    .onSubmit { commitBatch() }
                                Button {
                                    globalNoteOpen = false
                                } label: {
                                    Image(systemName: "xmark")
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .frame(width: 24, height: 24)
                                }
                                .buttonStyle(.plain)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 6)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                        }

                        HStack(spacing: 6) {
                            LiquidGlassCapsuleButton(
                                title: globalNote.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                                    ? L("统一附言", "Add Note")
                                    : L("改统一附言", "Edit Note"),
                                systemImage: "text.bubble",
                                size: .xs
                            ) {
                                globalNoteOpen.toggle()
                            }
                            .disabled(isSubmitting)

                            LiquidGlassCapsuleButton(
                                title: L("清空", "Clear"),
                                size: .xs
                            ) {
                                staged.removeAll()
                                globalNote = ""
                                globalNoteOpen = false
                            }
                            .disabled(isSubmitting)

                            Spacer(minLength: 4)

                            LiquidGlassProminentButton(
                                title: allStagedSilentDismiss
                                    ? (stagedEntries.count > 1
                                        ? L("清理已选（\(stagedEntries.count) 项）", "Clear (\(stagedEntries.count))")
                                        : L("清理已选（1 项）", "Clear (1)"))
                                    : (stagedEntries.count > 1
                                        ? L("合并发送（\(stagedEntries.count) 项）", "Send (\(stagedEntries.count))")
                                        : L("发送已选（1 项）", "Send (1)")),
                                systemImage: allStagedSilentDismiss ? "checkmark" : "paperplane.fill",
                                size: .xs,
                                isLoading: submittingKey == "batch"
                            ) {
                                commitBatch()
                            }
                            .disabled(isSubmitting)
                        }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 10)
                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(LeverTheme.inkPrimary.opacity(0.24), lineWidth: 0.75)
                    )
                }
            }
        }
        .onChange(of: items.map { "\($0.id):\($0.acted?.actedAt ?? "")" }) { _, _ in
            for notice in items where notice.acted != nil {
                staged.removeValue(forKey: notice.id)
            }
        }
    }
}

private struct RunNotificationCardView: View {
    let notice: PeerScriptNotification
    let isHighlighted: Bool
    let multiMode: Bool
    let canInteract: Bool
    let readOnlyHint: String?
    let busy: Bool
    let submittingKey: String?
    let staged: StagedNoticeChoice?
    let editedPayload: String?
    let note: String
    let editingPayload: Bool
    let noteOpen: Bool
    var onCopy: ((String) -> Void)? = nil
    let onSelectAction: (PeerNotificationAction) -> Void
    let onOpenPayloadEdit: () -> Void
    let onChangePayload: (String) -> Void
    let onResetPayload: () -> Void
    let onFinishPayloadEdit: () -> Void
    let onToggleNote: (Bool) -> Void
    let onChangeNote: (String) -> Void
    let onConfirmNote: () -> Void
    let onSubmitPlainReply: () -> Void

    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize
    @State private var expanded: Bool

    init(
        notice: PeerScriptNotification,
        isHighlighted: Bool,
        multiMode: Bool,
        canInteract: Bool,
        readOnlyHint: String?,
        busy: Bool,
        submittingKey: String?,
        staged: StagedNoticeChoice?,
        editedPayload: String?,
        note: String,
        editingPayload: Bool,
        noteOpen: Bool,
        onCopy: ((String) -> Void)? = nil,
        onSelectAction: @escaping (PeerNotificationAction) -> Void,
        onOpenPayloadEdit: @escaping () -> Void,
        onChangePayload: @escaping (String) -> Void,
        onResetPayload: @escaping () -> Void,
        onFinishPayloadEdit: @escaping () -> Void,
        onToggleNote: @escaping (Bool) -> Void,
        onChangeNote: @escaping (String) -> Void,
        onConfirmNote: @escaping () -> Void,
        onSubmitPlainReply: @escaping () -> Void
    ) {
        self.notice = notice
        self.isHighlighted = isHighlighted
        self.multiMode = multiMode
        self.canInteract = canInteract
        self.readOnlyHint = readOnlyHint
        self.busy = busy
        self.submittingKey = submittingKey
        self.staged = staged
        self.editedPayload = editedPayload
        self.note = note
        self.editingPayload = editingPayload
        self.noteOpen = noteOpen
        self.onCopy = onCopy
        self.onSelectAction = onSelectAction
        self.onOpenPayloadEdit = onOpenPayloadEdit
        self.onChangePayload = onChangePayload
        self.onResetPayload = onResetPayload
        self.onFinishPayloadEdit = onFinishPayloadEdit
        self.onToggleNote = onToggleNote
        self.onChangeNote = onChangeNote
        self.onConfirmNote = onConfirmNote
        self.onSubmitPlainReply = onSubmitPlainReply
        self._expanded = State(initialValue: isHighlighted)
    }

    private var bodyText: String {
        notice.body?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    private var isInline: Bool { notice.inline == true && !isError }

    private var isLong: Bool {
        guard !isInline else { return false }
        guard !bodyText.isEmpty else { return false }
        if bodyText.count > 240 { return true }
        return bodyText.split(separator: "\n", omittingEmptySubsequences: false).count > 4
    }

    private var isError: Bool {
        notice.severity == "error"
    }

    private var actions: [PeerNotificationAction] {
        notice.actions ?? []
    }

    private var badgeText: String {
        notice.badge?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    private var metaItems: [String] {
        notice.meta ?? []
    }

    private var payloadText: String {
        if let submitted = notice.acted?.editedText, !submitted.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return submitted
        }
        return editedPayload ?? notice.payload?.text ?? ""
    }

    private var isPayloadModified: Bool {
        guard let payload = notice.payload, let editedPayload else { return false }
        return editedPayload.trimmingCharacters(in: .whitespacesAndNewlines) != payload.text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func formatReceiptTime(_ raw: String?) -> String {
        guard let date = LeverDate.parse(raw) else { return "" }
        return MasterDateFormat.shortTime(date)
    }

    private func toggleExpanded() {
        Haptics.light()
        beginInlineResize()
        withAnimation(.easeOut(duration: 0.2)) {
            expanded.toggle()
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            if !badgeText.isEmpty || !metaItems.isEmpty || (staged != nil && notice.acted == nil) {
                HStack(alignment: .center, spacing: 6) {
                    NotificationFlowLayout(horizontalSpacing: 6, verticalSpacing: 4) {
                        if !badgeText.isEmpty {
                            Text(badgeText)
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(isError ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 2)
                                .background(
                                    isError ? LeverTheme.unreadRed.opacity(0.12) : LeverTheme.surfaceInset,
                                    in: RoundedRectangle(cornerRadius: 6, style: .continuous)
                                )
                        }
                        if !metaItems.isEmpty {
                            Text(metaItems.joined(separator: " · "))
                                .font(.system(size: 11.5).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                        if let staged, notice.acted == nil {
                            HStack(spacing: 3) {
                                Image(systemName: "checkmark")
                                    .font(.system(size: 9.5, weight: .bold))
                                Text(L("待发送：\(staged.label)", "Staged: \(staged.label)"))
                                    .font(.system(size: 11, weight: .semibold))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2)
                            .background(LeverTheme.surfacePill, in: Capsule())
                        }
                    }

                    Spacer(minLength: 4)

                    if actions.isEmpty && notice.acted == nil && canInteract {
                        Button {
                            Haptics.light()
                            onToggleNote(!noteOpen)
                        } label: {
                            Image(systemName: "arrowshape.turn.up.left")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(noteOpen ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                .frame(width: 26, height: 24)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)
                    }

                    if let onCopy, !bodyText.isEmpty || !notice.title.isEmpty || notice.payload != nil {
                        Button {
                            let content = notice.payload != nil ? payloadText : (bodyText.isEmpty ? notice.title : bodyText)
                            onCopy(content)
                        } label: {
                            Image(systemName: "doc.on.doc")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .frame(width: 26, height: 24)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("复制通知内容", "Copy notification"))
                    }
                }
            }

            HStack(alignment: .top, spacing: 8) {
                if badgeText.isEmpty && metaItems.isEmpty && (staged == nil || notice.acted != nil) {
                    Image(systemName: isError ? "exclamationmark.triangle.fill" : "bell.fill")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(isError ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                        .padding(.top, 2)
                }

                Text(notice.title)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: false, vertical: true)

                Spacer(minLength: 6)

                if badgeText.isEmpty && metaItems.isEmpty && (staged == nil || notice.acted != nil) {
                    if actions.isEmpty && notice.acted == nil && canInteract {
                        Button {
                            Haptics.light()
                            onToggleNote(!noteOpen)
                        } label: {
                            Image(systemName: "arrowshape.turn.up.left")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(noteOpen ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                .frame(width: 26, height: 24)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)
                    }

                    if let onCopy, !bodyText.isEmpty || !notice.title.isEmpty || notice.payload != nil {
                        Button {
                            let content = notice.payload != nil ? payloadText : (bodyText.isEmpty ? notice.title : bodyText)
                            onCopy(content)
                        } label: {
                            Image(systemName: "doc.on.doc")
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .frame(width: 26, height: 24)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("复制通知内容", "Copy notification"))
                    }
                }
            }

            if !bodyText.isEmpty {
                if isInline {
                    MarkdownContentView(text: bodyText, foreground: LeverTheme.inkPrimary)
                } else if isLong && !expanded {
                    Text(bodyText)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineSpacing(3)
                        .lineLimit(3)
                        .multilineTextAlignment(.leading)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .contentShape(Rectangle())
                        .onTapGesture { toggleExpanded() }
                } else {
                    Text(bodyText)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineSpacing(3)
                        .multilineTextAlignment(.leading)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .textSelection(.enabled)
                }

                if isLong {
                    Button {
                        toggleExpanded()
                    } label: {
                        HStack(spacing: 4) {
                            Text(expanded ? L("收起", "Collapse") : L("展开全文", "Show full notice"))
                                .font(.system(size: 12, weight: .medium))
                            Image(systemName: expanded ? "chevron.up" : "chevron.down")
                                .font(.system(size: 10.5, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.vertical, 2)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
            }

            if let payload = notice.payload {
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 6) {
                        Text(payload.label?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
                             ? (payload.label ?? "")
                             : L("可编辑内容", "Editable content"))
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        if isPayloadModified {
                            Text(L("已修改", "Edited"))
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .padding(.horizontal, 5)
                                .padding(.vertical, 1)
                                .background(LeverTheme.approvalAmber.opacity(0.14), in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                        }
                        Spacer(minLength: 4)
                        if notice.acted == nil && payload.isEditable && canInteract {
                            if editingPayload {
                                if isPayloadModified {
                                    Button(L("恢复默认", "Reset")) { onResetPayload() }
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .buttonStyle(.plain)
                                        .disabled(busy)
                                }
                                Button(L("完成", "Done")) { onFinishPayloadEdit() }
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .buttonStyle(.plain)
                                    .disabled(busy)
                            } else {
                                Button {
                                    Haptics.light()
                                    onOpenPayloadEdit()
                                } label: {
                                    HStack(spacing: 3) {
                                        Image(systemName: "pencil")
                                            .font(.system(size: 10.5, weight: .medium))
                                        Text(L("本地编辑", "Edit"))
                                            .font(.system(size: 11.5, weight: .medium))
                                    }
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                }
                                .buttonStyle(.plain)
                                .disabled(busy)
                            }
                        }
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .background(LeverTheme.surfaceInset)

                    if editingPayload {
                        TextEditor(text: Binding(get: { payloadText }, set: { onChangePayload($0) }))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(minHeight: 72, maxHeight: 160)
                            .scrollContentBackground(.hidden)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 4)
                            .disabled(busy)
                    } else {
                        Text(payloadText)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineSpacing(3)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .contentShape(Rectangle())
                            .onTapGesture {
                                if notice.acted == nil && payload.isEditable && canInteract && !busy {
                                    Haptics.light()
                                    onOpenPayloadEdit()
                                }
                            }
                    }
                }
                .background(LeverTheme.canvas)
                .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .strokeBorder(editingPayload ? LeverTheme.inkPrimary : LeverTheme.hairlineStrong, lineWidth: editingPayload ? 1 : 0.5)
                )
            }

            if notice.acted == nil && noteOpen {
                HStack(spacing: 6) {
                    TextField(
                        L("针对此卡片补充要求或回复内容…", "Add a note or reply…"),
                        text: Binding(get: { note }, set: { onChangeNote($0) })
                    )
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .textFieldStyle(.plain)
                    .disabled(busy)
                    .onSubmit {
                        if actions.isEmpty {
                            onSubmitPlainReply()
                        } else {
                            onConfirmNote()
                        }
                    }

                    if actions.isEmpty {
                        LiquidGlassProminentButton(
                            title: L("发送", "Send"),
                            systemImage: "paperplane.fill",
                            size: .xs,
                            isLoading: submittingKey == "\(notice.id):reply"
                        ) {
                            onSubmitPlainReply()
                        }
                        .disabled(busy || note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    } else {
                        LiquidGlassProminentButton(title: L("确定", "Done"), size: .xs) {
                            onConfirmNote()
                        }
                        .disabled(busy)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(LeverTheme.canvas, in: Capsule())
                .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75))
            } else if notice.acted == nil && !note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                HStack(spacing: 6) {
                    Text(L("补充说明：\(note.trimmingCharacters(in: .whitespacesAndNewlines))", "Note: \(note.trimmingCharacters(in: .whitespacesAndNewlines))"))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(2)
                    Spacer(minLength: 4)
                    if canInteract {
                        Button(L("改附言", "Edit")) { onToggleNote(true) }
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .buttonStyle(.plain)
                            .disabled(busy)
                    }
                }
                .padding(.horizontal, 9)
                .padding(.vertical, 6)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            if let acted = notice.acted {
                let isMuted = acted.muted == true
                let isFollow = acted.actionId.hasPrefix("follow:") && isMuted
                let isAck = acted.actionId == "ack" && isMuted
                let isSilentDismiss = isMuted && acted.runId.isEmpty && !isFollow && !isAck
                let timeLabel = formatReceiptTime(acted.actedAt)
                let hadEdit = (acted.note?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
                    || (acted.editedText?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false
                        && acted.editedText?.trimmingCharacters(in: .whitespacesAndNewlines) != notice.payload?.text.trimmingCharacters(in: .whitespacesAndNewlines))
                let primaryReceiptText: String = {
                    if isFollow {
                        return acted.actionId == "follow:open"
                            ? L("已有更新，原操作已失效", "Replaced by a newer reminder")
                            : acted.label
                    }
                    if isAck {
                        return notice.severity == "error" ? L("已知晓", "Acknowledged") : L("已读", "Read")
                    }
                    if isSilentDismiss {
                        return acted.label.isEmpty ? L("已忽略", "Dismissed") : acted.label
                    }
                    return acted.label.isEmpty ? L("已回复", "Replied") : L("已执行「\(acted.label)」", "Ran \"\(acted.label)\"")
                }()
                HStack(spacing: 6) {
                    Image(systemName: "checkmark")
                        .font(.system(size: 11, weight: .semibold))
                    Text(
                        primaryReceiptText
                        + (hadEdit ? L("（含本地修改）", " (edited)") : "")
                        + (timeLabel.isEmpty ? "" : " · \(timeLabel)")
                        + (!isFollow && !isAck && !isSilentDismiss ? L(" · 已防重发", " · Deduplicated") : "")
                    )
                    .font(.system(size: 12, weight: .medium))
                    .lineLimit(2)
                }
                .foregroundStyle(isMuted ? LeverTheme.inkSecondary : LeverTheme.runningEmerald)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(
                    isMuted ? LeverTheme.surfaceInset : LeverTheme.runningEmerald.opacity(0.10),
                    in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .strokeBorder(
                            isMuted ? LeverTheme.hairline : LeverTheme.runningEmerald.opacity(0.28),
                            lineWidth: 0.5
                        )
                )
            } else if !actions.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    NotificationFlowLayout(horizontalSpacing: 6, verticalSpacing: 6) {
                        ForEach(actions) { action in
                            let isSelected = staged?.actionId == action.id
                            let dimmed = staged != nil && !isSelected
                            let spinning = submittingKey == "\(notice.id):\(action.id)"
                            let isDanger = action.style == "danger"
                            let isPrimary = action.style == "primary"

                            if isSelected || (!multiMode && isPrimary) {
                                LiquidGlassProminentButton(
                                    title: action.label,
                                    systemImage: isSelected ? "checkmark" : "paperplane.fill",
                                    size: .xs,
                                    tint: isDanger ? LeverTheme.unreadRed : LeverTheme.inkPrimary,
                                    foreground: isDanger ? .white : LeverTheme.canvas,
                                    isLoading: spinning
                                ) {
                                    onSelectAction(action)
                                }
                                .disabled(!canInteract || busy)
                            } else {
                                LiquidGlassCapsuleButton(
                                    title: action.label,
                                    size: .xs,
                                    role: isDanger ? .destructive : nil,
                                    foreground: action.style == "subtle" ? LeverTheme.inkSecondary : nil,
                                    isLoading: spinning
                                ) {
                                    onSelectAction(action)
                                }
                                .opacity(dimmed ? 0.55 : 1)
                                .disabled(!canInteract || busy)
                            }
                        }

                        if canInteract {
                            LiquidGlassCapsuleButton(
                                title: note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                                    ? L("附言", "Note")
                                    : L("改附言", "Edit Note"),
                                systemImage: "pencil",
                                size: .xs,
                                foreground: LeverTheme.inkSecondary
                            ) {
                                onToggleNote(!noteOpen)
                            }
                            .disabled(busy)
                        }
                    }

                    if !canInteract, let readOnlyHint {
                        HStack(spacing: 4) {
                            Image(systemName: "lock.fill")
                                .font(.system(size: 10))
                            Text(readOnlyHint)
                                .font(.system(size: 11.5))
                        }
                        .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
            }
        }
        .padding(.horizontal, isInline ? 0 : 12)
        .padding(.vertical, 10)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(isInline ? Color.clear : (staged != nil && notice.acted == nil ? LeverTheme.canvas : LeverTheme.surface))
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(
                    staged != nil && notice.acted == nil
                        ? LeverTheme.inkPrimary
                        : (isError ? LeverTheme.unreadRed.opacity(0.35) : LeverTheme.hairlineStrong),
                    lineWidth: isInline ? 0 : (staged != nil && notice.acted == nil ? 1 : 0.5)
                )
        )
        .onChange(of: isHighlighted) { _, highlighted in
            if highlighted && !expanded {
                beginInlineResize()
                expanded = true
            }
        }
    }
}

@MainActor
private enum RunItemImageCache {
    static let shared: NSCache<NSString, UIImage> = {
        let cache = NSCache<NSString, UIImage>()
        cache.countLimit = 96
        cache.totalCostLimit = 32 * 1024 * 1024
        return cache
    }()

    nonisolated static func decodeDownsampled(_ data: Data, maxPixels: Int = 1280) -> UIImage? {
        guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary) else {
            return UIImage(data: data)
        }
        let opts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceShouldCacheImmediately: true,
            kCGImageSourceThumbnailMaxPixelSize: maxPixels,
        ]
        if let cg = CGImageSourceCreateThumbnailAtIndex(source, 0, opts as CFDictionary) {
            return UIImage(cgImage: cg)
        }
        return UIImage(data: data)
    }

    static func cost(of image: UIImage) -> Int {
        if let cg = image.cgImage {
            return max(1, cg.bytesPerRow * cg.height)
        }
        return max(1, Int(image.size.width * image.size.height * image.scale * image.scale * 4))
    }
}

struct RunItemImagesStrip: View {
    let deviceId: String
    let runId: String
    let files: [RunItemImageFile]

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(files) { file in
                    RunItemImageThumbnail(deviceId: deviceId, runId: runId, file: file)
                }
            }
            .padding(.top, 4)
        }
    }
}

private struct RunItemImageThumbnail: View {
    let deviceId: String
    let runId: String
    let file: RunItemImageFile

    @Environment(\.leverPreviewImage) private var previewImage
    @State private var image: UIImage?
    @State private var failed = false

    private var cacheKey: NSString {
        "\(deviceId)|\(runId)|\(file.path)" as NSString
    }

    var body: some View {
        Group {
            if let image {
                Button {
                    Haptics.light()
                    previewImage?(image, title: file.displayName)
                } label: {
                    Image(uiImage: image)
                        .resizable()
                        .scaledToFill()
                        .frame(width: 112, height: 76)
                        .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .stroke(LeverTheme.hairline, lineWidth: 0.5)
                        )
                }
                .buttonStyle(.plain)
                .accessibilityLabel(file.displayName)
            } else if failed {
                HStack(spacing: 4) {
                    Image(systemName: "photo")
                        .font(.system(size: 11))
                    Text(file.displayName)
                        .font(.system(size: 10.5))
                        .lineLimit(1)
                }
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.horizontal, 8)
                .frame(height: 36)
                .background(LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
            } else {
                RoundedRectangle(cornerRadius: 6, style: .continuous)
                    .fill(LeverTheme.surface)
                    .frame(width: 112, height: 76)
                    .overlay(
                        ProgressView()
                            .scaleEffect(0.6)
                            .tint(LeverTheme.inkTertiary)
                    )
            }
        }
        .task(id: cacheKey) {
            if let cached = RunItemImageCache.shared.object(forKey: cacheKey) {
                image = cached
                return
            }
            let previewPath = WorkspaceAPI.runPreviewBinaryPath(
                device: deviceId,
                runId: runId,
                kind: "image",
                path: file.path
            )
            guard !previewPath.isEmpty,
                  let (data, _) = try? await LeverBridge.shared.fetchBinaryWithContentType(previewPath) else {
                failed = true
                return
            }
            let loaded = await Task.detached(priority: .userInitiated) {
                RunItemImageCache.decodeDownsampled(data, maxPixels: 1280)
            }.value
            guard !Task.isCancelled else { return }
            guard let loaded else {
                failed = true
                return
            }
            RunItemImageCache.shared.setObject(loaded, forKey: cacheKey, cost: RunItemImageCache.cost(of: loaded))
            image = loaded
        }
    }
}

/// Quiet Scheme A / Lever Desktop `Topic.tsx`-aligned inline Topic card inside the main Chat timeline.
struct InlineTopicCardView: View, Equatable {
    let topic: TopicSummary
    let agentName: String
    let agentAvatar: String?
    var agentAvatarSpec: AvatarSpec? = nil
    var deviceId: String? = nil
    var store: LeverStore? = nil
    let agentSeed: String
    var foldedCleared: Bool = false
    var watchSummary: SessionWatchSummary? = nil
    let onOpen: () -> Void

    static func == (lhs: InlineTopicCardView, rhs: InlineTopicCardView) -> Bool {
        lhs.topic == rhs.topic
            && lhs.agentName == rhs.agentName
            && lhs.agentAvatar == rhs.agentAvatar
            && lhs.agentAvatarSpec == rhs.agentAvatarSpec
            && lhs.deviceId == rhs.deviceId
            && lhs.agentSeed == rhs.agentSeed
            && lhs.foldedCleared == rhs.foldedCleared
            && lhs.watchSummary == rhs.watchSummary
    }

    private var isSending: Bool { topic.status == "sending" }
    private var isApproval: Bool { topic.status == "approval" }
    private var isUnknown: Bool { topic.status == "unknown" }
    private var isSyncingResult: Bool { topic.status == "syncing" }
    private var isRunning: Bool { topic.status == "running" }
    private var isQueued: Bool { topic.status == "queued" }

    private struct CardMotionKey: Equatable {
        let status: String
        let previewLineIDs: [String]
        let hasAssistantLatest: Bool
        let hasDraft: Bool
        let hasPendingRequest: Bool
        let replyCount: Int
        let isPinned: Bool
    }

    private var cardMotionKey: CardMotionKey {
        CardMotionKey(
            status: topic.status,
            previewLineIDs: topic.previewLines.prefix(2).map(\.id),
            hasAssistantLatest: !topic.latestReplyText.isEmpty && !topic.latestReplyIsUser,
            hasDraft: !(topic.draftPreview ?? "").isEmpty,
            hasPendingRequest: topic.pendingRequest != nil,
            replyCount: topic.replyCount,
            isPinned: topic.isPinned
        )
    }

    private func previewDisplayText(_ raw: String) -> String {
        let cleaned = stripMarkdownPreview(raw)
        if !cleaned.isEmpty { return cleaned }
        let firstLine = raw
            .replacingOccurrences(of: "\r\n", with: "\n")
            .components(separatedBy: "\n")
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .first { !$0.isEmpty } ?? ""
        return firstLine.isEmpty ? "…" : firstLine
    }

    private var isFoldedClearedRow: Bool {
        foldedCleared && topic.isCleared && !isSending
    }

    private var openingBriefPreview: String? {
        guard let raw = topic.opening?.trimmedBrief, !raw.isEmpty else { return nil }
        return previewDisplayText(raw)
    }

    var body: some View {
        Button {
            guard !isSending else { return }
            onOpen()
        } label: {
            if isFoldedClearedRow {
                foldedClearedRowContent
            } else {
                expandedCardContent
            }
        }
        .buttonStyle(.plain)
        .disabled(isSending)
    }

    private var foldedClearedRowContent: some View {
        HStack(spacing: 8) {
            Image(systemName: "archivebox")
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary)

            Text(topic.title)
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .lineLimit(1)

            if let badge = topic.chatSourceBadge {
                HStack(spacing: 2.5) {
                    Image(systemName: badge.systemImage)
                        .font(.system(size: 8.5, weight: .semibold))
                    Text(badge.label)
                        .font(.system(size: 10, weight: .medium))
                        .lineLimit(1)
                }
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.horizontal, 5.5)
                .padding(.vertical, 1.5)
                .background(LeverTheme.surfaceInset)
                .clipShape(Capsule())
                .fixedSize(horizontal: true, vertical: false)
            }

            Spacer(minLength: 4)

            if let watchSummary {
                Image(systemName: "dot.radiowaves.left.and.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(watchSummary.hasError ? LeverTheme.unreadRed : (watchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary))
            }

            if topic.replyCount > 0 {
                Text("\(topic.replyCount)")
                    .font(.system(size: 11.5).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            Image(systemName: "chevron.right")
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary.opacity(0.8))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface.opacity(0.72))
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
        .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
    }

    private var expandedCardContent: some View {
            VStack(alignment: .leading, spacing: 9) {
                // Root prompt / title
                Text(topic.rootPrompt)
                    .font(.system(size: 14.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(2)
                    .multilineTextAlignment(.leading)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                // Compact Desktop-style recent reply previews
                VStack(alignment: .leading, spacing: 6) {
                    if !topic.previewLines.isEmpty {
                        ForEach(topic.previewLines.prefix(2)) { line in
                            HStack(alignment: .center, spacing: 7) {
                                if line.isUser {
                                    Text(L("你", "You"))
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 18, height: 18)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Circle())
                                } else {
                                    AgentAvatarView(
                                        name: agentName,
                                        avatar: agentAvatar,
                                        avatarSpec: agentAvatarSpec,
                                        deviceId: deviceId,
                                        store: store,
                                        seed: agentSeed,
                                        size: 18
                                    )
                                }
                                if isRunning, let deviceId, let store, line.id == topic.previewLines.prefix(2).last?.id {
                                    let initial = previewDisplayText(line.text)
                                    let liveBox = store.liveTopicPreviewBox(
                                        deviceId: deviceId,
                                        sessionId: topic.id,
                                        initialText: initial,
                                        isUser: line.isUser,
                                        itemKey: line.id
                                    )
                                    LiveTopicPreviewTextView(box: liveBox, expectedItemKey: line.id, fallbackText: initial)
                                } else {
                                    Text(previewDisplayText(line.text))
                                        .font(.system(size: 13))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .lineLimit(1)
                                }
                            }
                            .frame(minHeight: 19)
                            .transition(.opacity.combined(with: .offset(y: 4)))
                        }
                    } else if !topic.latestReplyText.isEmpty && !topic.latestReplyIsUser {
                        HStack(alignment: .center, spacing: 7) {
                            AgentAvatarView(
                                name: agentName,
                                avatar: agentAvatar,
                                avatarSpec: agentAvatarSpec,
                                deviceId: deviceId,
                                store: store,
                                seed: agentSeed,
                                size: 18
                            )
                            if isRunning, let deviceId, let store {
                                let initial = previewDisplayText(topic.latestReplyText)
                                let liveBox = store.liveTopicPreviewBox(
                                    deviceId: deviceId,
                                    sessionId: topic.id,
                                    initialText: initial,
                                    isUser: false,
                                    itemKey: ""
                                )
                                LiveTopicPreviewTextView(box: liveBox, expectedItemKey: nil, fallbackText: initial)
                            } else {
                                Text(previewDisplayText(topic.latestReplyText))
                                    .font(.system(size: 13))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                            }
                        }
                        .frame(minHeight: 19)
                        .transition(.opacity)
                    } else if isSending || isRunning {
                        HStack(alignment: .center, spacing: 7) {
                            AgentAvatarView(
                                name: agentName,
                                avatar: agentAvatar,
                                avatarSpec: agentAvatarSpec,
                                deviceId: deviceId,
                                store: store,
                                seed: agentSeed,
                                size: 18
                            )
                            Text(isSending ? L("正在发起话题…", "Starting Topic…") : L("正在思考…", "Thinking…"))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                        .frame(minHeight: 19)
                        .transition(.opacity)
                    } else if !topic.latestReplyText.isEmpty {
                        HStack(alignment: .center, spacing: 7) {
                            if topic.latestReplyIsUser {
                                Text(L("你", "You"))
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .frame(width: 18, height: 18)
                                    .background(LeverTheme.surfaceInset)
                                    .clipShape(Circle())
                            } else {
                                AgentAvatarView(
                                    name: agentName,
                                    avatar: agentAvatar,
                                    avatarSpec: agentAvatarSpec,
                                    deviceId: deviceId,
                                    store: store,
                                    seed: agentSeed,
                                    size: 18
                                )
                            }
                            Text(previewDisplayText(topic.latestReplyText))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }
                        .frame(minHeight: 19)
                    } else if let brief = openingBriefPreview {
                        Text(brief)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(2)
                            .multilineTextAlignment(.leading)
                    }

                    if let draftPreview = topic.draftPreview, !draftPreview.isEmpty {
                        HStack(alignment: .center, spacing: 5) {
                            Text(L("[草稿]", "[Draft]"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                            Text(draftPreview)
                                .font(.system(size: 12.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }
                        .frame(minHeight: 19)
                    }

                    if let req = topic.pendingRequest {
                        HStack(spacing: 5) {
                            Circle().fill(LeverTheme.approvalAmberDot).frame(width: 6, height: 6)
                            Text((req.text?.isEmpty == false ? req.text! : req.title) ?? L("等待确认命令", "Approval required"))
                                .font(.system(size: 11.5, design: .monospaced))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .lineLimit(1)
                        }
                    }

                    if !topic.evidences.isEmpty {
                        SessionEvidenceCompactRow(evidences: topic.evidences, maxVisible: 3)
                    }
                }

                // Quiet Footer
                HStack(spacing: 8) {
                    if !isSending {
                        HStack(spacing: 5) {
                            ConversationIconView(kind: .chat, size: 12)
                            Text(topic.replyCount == 0 && openingBriefPreview != nil ? L("待开始", "Ready") : L("\(topic.replyCount) 条回复", topic.replyCount == 1 ? "1 reply" : "\(topic.replyCount) replies"))
                                .font(.system(size: 12))
                                .contentTransition(.numericText())
                        }
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .transition(.opacity)
                    }

                    if isSending {
                        HStack(spacing: 4.5) {
                            PulsingStatusDot(color: LeverTheme.inkSecondary, size: 5.5)
                            Text(L("发送中", "Sending"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if isApproval {
                        HStack(spacing: 4) {
                            Circle().fill(LeverTheme.approvalAmberDot).frame(width: 5.5, height: 5.5)
                            Text(L("等你审批", "Needs Approval"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.approvalAmber)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.approvalAmberSoft)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if isUnknown {
                        HStack(spacing: 4) {
                            Circle().fill(LeverTheme.approvalAmberDot).frame(width: 5.5, height: 5.5)
                            Text(L("需确认", "Needs check"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.approvalAmber)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.approvalAmberSoft)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if isSyncingResult {
                        HStack(spacing: 4) {
                            ProgressView()
                                .scaleEffect(0.5)
                                .frame(width: 10, height: 10)
                                .tint(LeverTheme.inkTertiary)
                            Text(L("同步结果中…", "Syncing…"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if isRunning {
                        HStack(spacing: 4) {
                            PulsingStatusDot(color: LeverTheme.runningEmerald, size: 5.5)
                            Text(L("运行中", "Running"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.runningEmerald)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.runningEmeraldSoft)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if isQueued {
                        HStack(spacing: 4) {
                            Circle().fill(LeverTheme.inkSecondary).frame(width: 5.5, height: 5.5)
                            Text(L("排队中", "Queued"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                        .transition(.opacity)
                    } else if topic.status == "failed" {
                        Text(L("执行失败", "Failed"))
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2.5)
                            .background(LeverTheme.unreadRed.opacity(0.11))
                            .clipShape(Capsule())
                            .transition(.opacity)
                    } else if topic.isCleared {
                        Text(L("已清理", "Cleared"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2.5)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Capsule())
                            .transition(.opacity)
                    } else if topic.isQuiet {
                        Text(L("静默", "Quiet"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2.5)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Capsule())
                            .transition(.opacity)
                    }

                    if let watchSummary {
                        let toneColor: Color = watchSummary.hasError
                            ? LeverTheme.unreadRed
                            : (watchSummary.hasActive ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                        let toneBg: Color = watchSummary.hasError
                            ? LeverTheme.unreadRed.opacity(0.11)
                            : (watchSummary.hasActive ? LeverTheme.runningEmeraldSoft : LeverTheme.surfaceInset)
                        HStack(spacing: 3.5) {
                            Image(systemName: "dot.radiowaves.left.and.right")
                                .font(.system(size: 9.5, weight: .semibold))
                            Text(L("盯盘 · \(SessionWatchFormatting.compactStatusLabel(for: watchSummary))", "Watch · \(SessionWatchFormatting.compactStatusLabel(for: watchSummary))"))
                                .font(.system(size: 10.5, weight: .semibold).monospacedDigit())
                                .lineLimit(1)
                        }
                        .foregroundStyle(toneColor)
                        .padding(.horizontal, 6.5)
                        .padding(.vertical, 2)
                        .background(toneBg)
                        .clipShape(Capsule())
                    }

                    if let delSource = topic.delegationSource {
                        HStack(spacing: 3) {
                            Image(systemName: "arrow.turn.down.right")
                                .font(.system(size: 9, weight: .semibold))
                            Text(L("来自 \(delSource.displayAgentName)", "From \(delSource.displayAgentName)"))
                                .font(.system(size: 10.5, weight: .medium))
                                .lineLimit(1)
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 6.5)
                        .padding(.vertical, 2)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                    }

                    if let badge = topic.chatSourceBadge {
                        HStack(spacing: 3) {
                            Image(systemName: badge.systemImage)
                                .font(.system(size: 9, weight: .semibold))
                            Text(badge.label)
                                .font(.system(size: 10.5, weight: .medium))
                                .lineLimit(1)
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 6.5)
                        .padding(.vertical, 2)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                    }

                    if topic.hasDraft && (topic.draftPreview?.isEmpty ?? true) {
                        HStack(spacing: 3) {
                            Image(systemName: "pencil.line")
                                .font(.system(size: 9.5, weight: .semibold))
                            Text(L("草稿", "Draft"))
                                .font(.system(size: 11, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.approvalAmber)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(LeverTheme.approvalAmberSoft)
                        .clipShape(Capsule())
                    }

                    Spacer(minLength: 4)

                    if !isSending && topic.isPinned {
                        Image(systemName: "pin.fill")
                            .font(.system(size: 10.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .accessibilityLabel(L("已置顶", "Pinned"))
                            .transition(.opacity)
                    }

                    if topic.isUnread {
                        Circle()
                            .fill(LeverTheme.unreadRed)
                            .frame(width: 6.5, height: 6.5)
                    }

                    Text(isSending ? L("准备中…", "Preparing…") : L("查看 ›", "View ›"))
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(isSending ? LeverTheme.inkTertiary : LeverTheme.inkSecondary)
                }
                .frame(minHeight: 20)
                .padding(.top, 2)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 13)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background {
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .fill(LeverTheme.surface)
                    .shadow(color: Color.black.opacity(0.03), radius: 6, x: 0, y: 2)
            }
            .overlay(
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
            )
            .contentShape(RoundedRectangle(cornerRadius: 15, style: .continuous))
            .animation(.easeOut(duration: 0.22), value: cardMotionKey)
    }
}

/// Interactive Permission Approval & Multi-choice Question Card.
struct RequestActionCard: View {
    var uploadStore: LeverStore? = nil
    var uploadDevice: String? = nil
    @State private var files: [String: [AttachmentRef]] = [:]
    @State private var uploading = false

    private static let questionTimeoutFallbackAnswer =
        "No user response before timeout. Please proceed with your recommended option."

    let request: ArchiveRecord
    let disabled: Bool
    var sourceLabel: String? = nil
    let onSubmit: (RequestAnswer?, Bool) -> Void
    var onCancelTimeout: (() -> Void)? = nil
    var onClarify: ((String) async throws -> Void)? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize

    @State private var selectedOptions: [String: [String]] = [:]
    @State private var customAnswers: [String: String] = [:]
    @State private var initializedDefaults = false
    @State private var expandedResolved = false
    @State private var didCancelTimeout = false
    @State private var clarifyOpen = false
    @State private var clarifyDraft = ""
    @State private var clarifying = false
    @State private var clarifyError: String? = nil

    private var isPending: Bool { request.status == "pending" }
    private var expiresDate: Date? { LeverDate.parse(request.expiresAt) }
    private var isResolvedQuestionCard: Bool {
        !isPending && request.type == "question" && !(request.questions ?? []).isEmpty
    }

    private enum ResolvedQuestionOutcome {
        case autoAnswered
        case answered
        case dismissed
        case expired

        var label: String {
            switch self {
            case .autoAnswered: return L("已超时按推荐继续", "Auto-continued with recommended")
            case .answered: return L("已回答", "Answered")
            case .dismissed: return L("已忽略", "Dismissed")
            case .expired: return L("已过期", "Expired")
            }
        }
    }

    private struct ResolvedQuestionRow: Identifiable {
        let question: RequestQuestion
        let label: String
        let selectedOptionIds: Set<String>
        let selectedOptionLabels: [String]
        let customValues: [String]
        let usedRecommendationFallback: Bool
        let maskedSecret: Bool
        let skipped: Bool

        var id: String { question.id }

        func formattedValue(outcome: ResolvedQuestionOutcome) -> String {
            if outcome == .dismissed { return L("已忽略", "Dismissed") }
            if outcome == .expired { return L("已过期", "Expired") }
            if maskedSecret { return "••••••" }
            var parts = selectedOptionLabels + customValues
            if usedRecommendationFallback {
                parts.append(L("由 Agent 按推荐方案继续", "Agent continued with recommended option"))
            }
            return parts.isEmpty ? L("已跳过", "Skipped") : parts.joined(separator: " · ")
        }
    }

    private var resolvedQuestionOutcome: ResolvedQuestionOutcome {
        if request.status == "expired" { return .expired }
        if request.answer?.allow == false { return .dismissed }
        if request.autoAnswered == true { return .autoAnswered }
        return .answered
    }

    private var resolvedQuestionRows: [ResolvedQuestionRow] {
        let outcome = resolvedQuestionOutcome
        let answeredMap: [String: [String]]? = (outcome == .dismissed || outcome == .expired) ? nil : request.answer?.answers
        return (request.questions ?? []).map { q in
            let header = q.header?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let label = header.isEmpty ? q.text : header
            let rawValues = (answeredMap?[q.id] ?? []).filter { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }

            if q.secret == true {
                return ResolvedQuestionRow(
                    question: q,
                    label: label,
                    selectedOptionIds: [],
                    selectedOptionLabels: [],
                    customValues: [],
                    usedRecommendationFallback: false,
                    maskedSecret: !rawValues.isEmpty,
                    skipped: rawValues.isEmpty
                )
            }

            let optionById = Dictionary((q.options ?? []).map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
            var selectedIds = Set<String>()
            var selectedLabels: [String] = []
            var customValues: [String] = []
            let attached = request.answer?.attachmentIds?[q.id]?.count ?? 0
            if attached > 0 { customValues.append(L("\(attached) 个附件", "\(attached) attachment(s)")) }
            var usedFallback = false

            for raw in rawValues {
                if raw == Self.questionTimeoutFallbackAnswer {
                    usedFallback = true
                    continue
                }
                if let match = optionById[raw] {
                    if selectedIds.insert(match.id).inserted {
                        selectedLabels.append(match.name)
                    }
                } else {
                    customValues.append(raw)
                }
            }

            return ResolvedQuestionRow(
                question: q,
                label: label,
                selectedOptionIds: selectedIds,
                selectedOptionLabels: selectedLabels,
                customValues: customValues,
                usedRecommendationFallback: usedFallback,
                maskedSecret: false,
                skipped: rawValues.isEmpty && attached == 0
            )
        }
    }

    private static let recommendationRegex = try! NSRegularExpression(
        pattern: #"(?i)(?:^|[\s(\[（【—\-:：])recommended(?:$|[\s)\]）】—\-:：,.!])|(?:^|[\s(\[（【—\-:：])推荐(?:$|[\s)\]）】—\-:：，。！使选])"#
    )

    private func optionHasRecommendationText(_ text: String) -> Bool {
        let trimmed = text.trimmedFast
        guard !trimmed.isEmpty else { return false }
        let ns = trimmed as NSString
        return Self.recommendationRegex.firstMatch(in: trimmed, options: [], range: NSRange(location: 0, length: ns.length)) != nil
    }

    private func pauseTimeoutIfNeeded() {
        guard isPending, expiresDate != nil, !didCancelTimeout, !disabled, let onCancelTimeout else { return }
        didCancelTimeout = true
        onCancelTimeout()
    }

    private func submitClarify(_ handler: @escaping (String) async throws -> Void) {
        let trimmed = clarifyDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !clarifying else { return }
        Haptics.light()
        clarifying = true
        clarifyError = nil
        Task {
            do {
                try await handler(trimmed)
                clarifyDraft = ""
                clarifying = false
            } catch {
                clarifyError = error.localizedDescription
                clarifying = false
            }
        }
    }

    var body: some View {
        Group {
            if isResolvedQuestionCard {
                resolvedQuestionCardBody
            } else {
                standardCardBody
            }
        }
    }

    private var resolvedQuestionCardBody: some View {
        let outcome = resolvedQuestionOutcome
        let rows = resolvedQuestionRows
        let compactRows = Array(rows.prefix(3))
        let hiddenCount = max(0, rows.count - compactRows.count)

        return VStack(alignment: .leading, spacing: 0) {
            Button {
                Haptics.light()
                beginInlineResize()
                expandedResolved.toggle()
            } label: {
                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 6) {
                        Group {
                            switch outcome {
                            case .autoAnswered:
                                Image(systemName: "clock")
                                    .foregroundStyle(LeverTheme.approvalAmber)
                            case .answered:
                                Image(systemName: "checkmark")
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            case .dismissed, .expired:
                                Image(systemName: "xmark")
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .font(.system(size: 11, weight: .semibold))
                        .frame(width: 14, alignment: .center)

                        Text(outcome.label)
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(outcome == .autoAnswered ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                            .lineLimit(1)

                        if let sourceLabel, !sourceLabel.isEmpty {
                            Text("· \(sourceLabel)")
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }

                        Spacer(minLength: 6)

                        if rows.count > 1 {
                            Text(L("\(rows.count) 个问题", "\(rows.count) questions"))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .monospacedDigit()
                        }

                        Image(systemName: "chevron.down")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .rotationEffect(.degrees(expandedResolved ? 180 : 0))
                            .animation(reduceMotion ? nil : .easeInOut(duration: 0.16), value: expandedResolved)
                    }

                    if !expandedResolved {
                        VStack(alignment: .leading, spacing: 2.5) {
                            if outcome == .dismissed || outcome == .expired {
                                if let first = rows.first {
                                    Text(rows.count > 1 ? "\(first.question.text) (+\(rows.count - 1))" : first.question.text)
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            } else {
                                ForEach(compactRows) { row in
                                    HStack(alignment: .firstTextBaseline, spacing: 5) {
                                        Text(row.label)
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                            .layoutPriority(0)
                                        Text("·")
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkTertiary.opacity(0.6))
                                        Text(row.formattedValue(outcome: outcome))
                                            .font(.system(size: 12, weight: row.skipped ? .regular : .medium))
                                            .foregroundStyle(row.skipped ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                            .layoutPriority(1)
                                    }
                                }
                                if hiddenCount > 0 {
                                    Text("+\(hiddenCount)")
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .monospacedDigit()
                                }
                            }
                        }
                        .padding(.leading, 20)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if expandedResolved {
                Divider()
                    .overlay(LeverTheme.hairlineStrong)

                VStack(alignment: .leading, spacing: 12) {
                    ForEach(rows) { row in
                        let q = row.question
                        let opts = q.options ?? []
                        let showHeader = (q.header?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
                            && q.header?.trimmingCharacters(in: .whitespacesAndNewlines) != q.text.trimmingCharacters(in: .whitespacesAndNewlines)
                        let hasCustomOrNote = row.maskedSecret
                            || !row.customValues.isEmpty
                            || row.usedRecommendationFallback
                            || (outcome != .dismissed && outcome != .expired && row.skipped)
                            || (opts.isEmpty && (outcome == .dismissed || outcome == .expired))

                        VStack(alignment: .leading, spacing: 6) {
                            if showHeader, let header = q.header {
                                Text(header)
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            Text(q.text)
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)

                            if !opts.isEmpty {
                                VStack(alignment: .leading, spacing: 4) {
                                    ForEach(opts) { opt in
                                        let isSelected = row.selectedOptionIds.contains(opt.id)
                                        HStack(alignment: .top, spacing: 7) {
                                            Group {
                                                if isSelected {
                                                    Image(systemName: "checkmark")
                                                        .font(.system(size: 10.5, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.inkPrimary)
                                                } else {
                                                    Circle()
                                                        .fill(LeverTheme.hairlineStrong)
                                                        .frame(width: 5, height: 5)
                                                        .padding(.top, 5)
                                                }
                                            }
                                            .frame(width: 14, alignment: .center)
                                            .padding(.top, 1.5)

                                            VStack(alignment: .leading, spacing: 2) {
                                                HStack(spacing: 5) {
                                                    Text(opt.name)
                                                        .font(.system(size: 12.5, weight: isSelected ? .semibold : .regular))
                                                        .foregroundStyle(isSelected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                                    if opt.recommended == true && !optionHasRecommendationText(opt.name) {
                                                        Text(L("推荐", "Recommended"))
                                                            .font(.system(size: 10, weight: .semibold))
                                                            .foregroundStyle(LeverTheme.inkSecondary)
                                                            .padding(.horizontal, 5)
                                                            .padding(.vertical, 1.5)
                                                            .background(LeverTheme.surfacePill)
                                                            .clipShape(Capsule())
                                                    }
                                                }
                                                if let desc = opt.description, !desc.isEmpty, desc != opt.name {
                                                    Text(desc)
                                                        .font(.system(size: 11.5))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                }
                                            }
                                            Spacer(minLength: 0)
                                        }
                                        .padding(.horizontal, 9)
                                        .padding(.vertical, 6)
                                        .background(isSelected ? LeverTheme.surfacePill : Color.clear)
                                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                                    }
                                }
                            }

                            if hasCustomOrNote {
                                VStack(alignment: .leading, spacing: 2) {
                                    if !row.customValues.isEmpty && !opts.isEmpty {
                                        Text(L("自定义回答", "Custom answer"))
                                            .font(.system(size: 10.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                    Text(
                                        row.maskedSecret
                                            ? "••••••"
                                            : row.usedRecommendationFallback
                                                ? L("由 Agent 按推荐方案继续", "Agent continued with recommended option")
                                                : !row.customValues.isEmpty
                                                    ? row.customValues.joined(separator: "\n")
                                                    : row.formattedValue(outcome: outcome)
                                    )
                                    .font(.system(size: 12, design: row.maskedSecret ? .monospaced : .default))
                                    .foregroundStyle(row.customValues.isEmpty ? LeverTheme.inkSecondary : LeverTheme.inkPrimary)
                                }
                                .padding(.horizontal, 9)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(LeverTheme.surfaceInset)
                                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                            }
                        }
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 11)
            }
        }
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 13, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
    }

    private var standardCardBody: some View {
        VStack(alignment: .leading, spacing: 10) {
            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Circle()
                        .fill(isPending ? LeverTheme.approvalAmberDot : LeverTheme.runningEmerald)
                        .frame(width: 7, height: 7)
                    Text(request.title?.isEmpty == false ? request.title! : (request.type == "question" ? L("需要回答", "Question") : L("请求审批命令", "Approval Requested")))
                        .font(.system(size: 13.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer()
                    Text(isPending ? L("等待确认", "Pending") : (request.autoAnswered == true ? L("已超时按推荐继续", "Auto-continued with recommended") : runStatusLabel(request.status)))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                if let sourceLabel, !sourceLabel.isEmpty {
                    Text(sourceLabel)
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.leading, 13)
                }
            }

            if isPending, !didCancelTimeout, let exp = expiresDate {
                TimelineView(.periodic(from: .now, by: 1)) { ctx in
                    let remaining = Int(ceil(exp.timeIntervalSince(ctx.date)))
                    if remaining > 0 {
                        HStack(spacing: 8) {
                            Image(systemName: "timer")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                            Text(L("将在 \(remaining) 秒后按推荐自动继续", "Auto-continuing with recommended in \(remaining)s"))
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .monospacedDigit()
                            Spacer()
                            if onCancelTimeout != nil {
                                Button(L("取消倒计时", "Cancel Timer")) {
                                    Haptics.light()
                                    pauseTimeoutIfNeeded()
                                }
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .buttonStyle(.plain)
                                .disabled(disabled)
                            }
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .background(LeverTheme.approvalAmberSoft)
                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                    }
                }
            }

            if let detail = request.text, !detail.isEmpty {
                Text(detail)
                    .font(.system(size: 12, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(10)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            }

            if let clarifications = request.clarifications, !clarifications.isEmpty {
                VStack(alignment: .leading, spacing: 8) {
                    ForEach(clarifications) { item in
                        VStack(alignment: .leading, spacing: 4) {
                            Text(L("追问：\(item.question)", "Q: \(item.question)"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            if item.status == "pending" {
                                HStack(spacing: 6) {
                                    ProgressView()
                                        .scaleEffect(0.65)
                                        .tint(LeverTheme.inkTertiary)
                                    Text(L("正在解释…", "Explaining…"))
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            } else if item.status == "failed" {
                                Text(item.error?.isEmpty == false ? item.error! : L("追问失败", "Clarification failed"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.unreadRed)
                            } else if let ans = item.answer, !ans.isEmpty {
                                Text(ans)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .textSelection(.enabled)
                            }
                        }
                    }
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
            }

            if isPending, request.type != "question", let onClarify {
                if clarifyOpen {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 6) {
                            TextField(L("先追问风险或细节…", "Ask about risk or details…"), text: $clarifyDraft)
                                .font(.system(size: 13))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 7)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                                .disabled(clarifying)
                                .submitLabel(.send)
                                .onSubmit { submitClarify(onClarify) }

                            Button {
                                submitClarify(onClarify)
                            } label: {
                                Group {
                                    if clarifying {
                                        ProgressView()
                                            .scaleEffect(0.7)
                                            .tint(LeverTheme.surface)
                                    } else {
                                        Image(systemName: "arrow.up")
                                            .font(.system(size: 12, weight: .bold))
                                            .foregroundStyle(LeverTheme.surface)
                                    }
                                }
                                .frame(width: 32, height: 32)
                                .background(
                                    clarifyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || clarifying
                                        ? LeverTheme.inkTertiary
                                        : LeverTheme.inkPrimary,
                                    in: Circle()
                                )
                            }
                            .buttonStyle(.plain)
                            .disabled(clarifyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || clarifying)
                        }
                        if let clarifyError {
                            Text(clarifyError)
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.unreadRed)
                        }
                    }
                }
            }

            if !isPending {
                Text(resolvedSummary)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            } else if request.type == "question" {
                VStack(alignment: .leading, spacing: 11) {
                    ForEach(request.questions ?? []) { q in
                        questionSection(q)
                    }

                    HStack(spacing: 8) {
                        Button {
                            guard let payload = builtQuestionAnswers else { return }
                            onSubmit(RequestAnswer(allow: true, optionId: nil, answers: payload, attachmentIds: files.isEmpty ? nil : files.mapValues { $0.map(\.id) }), false)
                        } label: {
                            Text(L("提交回答", "Submit"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 38)
                                .background(builtQuestionAnswers != nil ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                                .foregroundStyle(builtQuestionAnswers != nil ? LeverTheme.surface : LeverTheme.inkTertiary)
                                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled || builtQuestionAnswers == nil)

                        Button {
                            onSubmit(RequestAnswer(allow: false, optionId: nil, answers: [:]), false)
                        } label: {
                            Text(L("忽略", "Dismiss"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .padding(.horizontal, 16)
                                .frame(height: 38)
                                .background(LeverTheme.surfaceInset)
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                }
            } else {
                VStack(spacing: 8) {
                    if let opts = request.options, !opts.isEmpty {
                        let hasAllowOption = opts.contains { $0.allow == true }
                        HStack(spacing: 8) {
                            ForEach(opts) { opt in
                                Button {
                                    onSubmit(RequestAnswer(allow: opt.allow ?? false, optionId: opt.id, answers: nil), false)
                                } label: {
                                    Text(opt.name)
                                        .font(.system(size: 13, weight: .semibold))
                                        .frame(maxWidth: .infinity)
                                        .frame(height: 38)
                                        .background(opt.allow == true ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                                        .foregroundStyle(opt.allow == true ? LeverTheme.surface : LeverTheme.inkPrimary)
                                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                }
                                .buttonStyle(.plain)
                                .disabled(disabled)
                            }
                        }
                        if hasAllowOption {
                            Button {
                                onSubmit(nil, true)
                            } label: {
                                Text(L("本轮全部允许", "Allow All This Turn"))
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 34)
                                    .background(LeverTheme.surfaceInset)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)
                        }
                    } else {
                        HStack(spacing: 8) {
                            Button {
                                onSubmit(request.allowOnce ?? RequestAnswer(allow: true, optionId: nil, answers: nil), false)
                            } label: {
                                Text(L("允许一次", "Allow Once"))
                                    .font(.system(size: 13, weight: .semibold))
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 38)
                                    .background(LeverTheme.inkPrimary)
                                    .foregroundStyle(LeverTheme.surface)
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)

                            Button {
                                onSubmit(nil, true)
                            } label: {
                                Text(L("本轮允许", "Allow Turn"))
                                    .font(.system(size: 13, weight: .semibold))
                                    .padding(.horizontal, 12)
                                    .frame(height: 38)
                                    .background(LeverTheme.surfaceInset)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)

                            Button {
                                onSubmit(RequestAnswer(allow: false, optionId: nil, answers: nil), false)
                            } label: {
                                Text(L("拒绝", "Deny"))
                                    .font(.system(size: 13, weight: .semibold))
                                    .padding(.horizontal, 14)
                                    .frame(height: 38)
                                    .background(LeverTheme.surfaceInset)
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)
                        }
                    }
                    if onClarify != nil {
                        Button {
                            Haptics.light()
                            beginInlineResize()
                            clarifyOpen.toggle()
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: "questionmark.bubble")
                                    .font(.system(size: 11.5, weight: .medium))
                                Text(clarifyOpen ? L("收起追问", "Hide Question") : L("先追问再决定", "Ask Before Deciding"))
                                    .font(.system(size: 12, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(maxWidth: .infinity)
                            .frame(height: 30)
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                }
            }
        }
        .padding(13)
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 15, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 15, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
        .onAppear {
            guard !initializedDefaults else { return }
            initializedDefaults = true
            for q in request.questions ?? [] {
                if let initVal = q.initialAnswer, !initVal.isEmpty {
                    if q.options?.contains(where: { $0.id == initVal }) == true {
                        selectedOptions[q.id] = [initVal]
                    } else {
                        customAnswers[q.id] = initVal
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func questionSection(_ q: RequestQuestion) -> some View {
        let customText = customAnswers[q.id] ?? ""
        let activeChoices = customText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? (selectedOptions[q.id] ?? []) : []
        VStack(alignment: .leading, spacing: 6) {
            HStack(alignment: .firstTextBaseline, spacing: 5) {
                let heading: String = {
                    if let h = q.header, !h.isEmpty, h != q.text {
                        return "\(h) · \(q.text)"
                    }
                    return q.text
                }()
                Text(heading)
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                if !q.isRequired {
                    Text(L("(选填)", "(Optional)"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }

            if let opts = q.options, !opts.isEmpty {
                ForEach(opts) { opt in
                    let selected = activeChoices.contains(opt.id)
                    VStack(alignment: .leading, spacing: 4) {
                        Button {
                            Haptics.light()
                            pauseTimeoutIfNeeded()
                            customAnswers[q.id] = ""
                            toggleOption(question: q, option: opt)
                        } label: {
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: selected ? (q.multiple == true ? "checkmark.square.fill" : "largecircle.fill.circle") : (q.multiple == true ? "square" : "circle"))
                                    .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    .padding(.top, 1.5)
                                VStack(alignment: .leading, spacing: 2) {
                                    HStack(spacing: 5) {
                                        Text(opt.name)
                                            .font(.system(size: 13, weight: selected ? .semibold : .regular))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        if opt.recommended == true && !optionHasRecommendationText(opt.name) {
                                            Text(L("推荐", "Recommended"))
                                                .font(.system(size: 10, weight: .semibold))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .padding(.horizontal, 5)
                                                .padding(.vertical, 1.5)
                                                .background(LeverTheme.surfacePill)
                                                .clipShape(Capsule())
                                        }
                                    }
                                    if let desc = opt.description, !desc.isEmpty, desc != opt.name {
                                        Text(desc)
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                }
                                Spacer()
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .background(selected ? LeverTheme.surfacePill : LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                        }
                        .buttonStyle(.plain)

                        if let preview = opt.preview?.trimmingCharacters(in: .whitespacesAndNewlines), !preview.isEmpty {
                            Text(preview)
                                .font(.system(size: 11.5, design: .monospaced))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .padding(.horizontal, 10)
                                .padding(.vertical, 6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(LeverTheme.surfaceInset.opacity(0.6))
                                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                                .padding(.leading, 22)
                        }
                    }
                }
            }

            if q.allowsCustom || (q.options?.isEmpty ?? true) {
                let placeholder = q.placeholder?.isEmpty == false
                    ? q.placeholder!
                    : ((q.options?.isEmpty == false) ? L("或输入自定义回答…", "Or type a custom answer…") : L("输入回答…", "Type your answer…"))
                let binding = Binding<String>(
                    get: { customAnswers[q.id] ?? "" },
                    set: { next in
                        if next != (customAnswers[q.id] ?? "") {
                            pauseTimeoutIfNeeded()
                        }
                        customAnswers[q.id] = next
                        if !next.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            selectedOptions[q.id] = []
                        }
                    }
                )
                Group {
                    if q.secret == true {
                        SecureField(placeholder, text: binding)
                    } else {
                        TextField(placeholder, text: binding)
                            .keyboardType(
                                q.inputType == "integer"
                                    ? .numberPad
                                    : (q.inputType == "number" ? .decimalPad : .default)
                            )
                    }
                }
                .font(.system(size: 13.5))
                .padding(.horizontal, 10)
                .frame(height: 38)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 9, style: .continuous))
                if q.allowAttachments == true, q.secret != true, request.delegationAgentId == nil,
                   let uploadStore, let uploadDevice, let chat = request.chatId {
                    QuestionFiles(store: uploadStore, device: uploadDevice, chat: chat,
                                  files: Binding(get: { files[q.id] ?? [] }, set: { files[q.id] = $0.isEmpty ? nil : $0 }),
                                  uploading: $uploading, pause: pauseTimeoutIfNeeded)
                        .disabled(disabled || uploading)
                }
            }
        }
    }

    private var builtQuestionAnswers: [String: [String]]? {
        guard !uploading, let qs = request.questions, !qs.isEmpty else { return nil }
        var out: [String: [String]] = [:]
        for q in qs {
            let custom = (customAnswers[q.id] ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if !custom.isEmpty {
                out[q.id] = [custom]
                continue
            }
            let choices = (selectedOptions[q.id] ?? []).filter { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
            if !choices.isEmpty {
                out[q.id] = choices
                continue
            }
            if q.isRequired && files[q.id, default: []].isEmpty {
                return nil
            }
            out[q.id] = []
        }
        return out
    }

    private var resolvedSummary: String {
        if let ans = request.answer {
            if let optId = ans.optionId,
               let match = request.options?.first(where: { $0.id == optId }) {
                return L("已选择：\(match.name)", "Selected: \(match.name)")
            }
            if request.type == "question" {
                if !ans.allow { return L("已忽略", "Dismissed") }
                if let qa = ans.answers, !qa.isEmpty {
                    let joined = qa.values.flatMap { $0 }.filter { !$0.isEmpty }.joined(separator: L("，", ", "))
                    return joined.isEmpty ? L("已提交回答", "Answered") : L("已回答：\(joined)", "Answered: \(joined)")
                }
                return L("已提交回答", "Answered")
            }
            return ans.allow ? L("已允许执行", "Allowed") : L("已拒绝", "Denied")
        }
        return L("已同步处理状态", "Status synced")
    }

    private func toggleOption(question: RequestQuestion, option: RequestOption) {
        var list = selectedOptions[question.id] ?? []
        if question.multiple == true {
            if let idx = list.firstIndex(of: option.id) {
                list.remove(at: idx)
            } else {
                list.append(option.id)
            }
        } else {
            list = [option.id]
        }
        selectedOptions[question.id] = list
    }
}

/// Compact aggregate diff pill displayed right after an assistant reply (no per-file breakdown).
struct DiffSummaryBadge: View {
    let files: Int
    let additions: Int
    let deletions: Int

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "doc.text")
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(files > 0 ? L("\(files) 个文件变更", files == 1 ? "1 file changed" : "\(files) files changed") : L("文件变更", "Changes"))
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .lineLimit(1)
            if additions > 0 {
                Text("+\(additions)")
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(LeverTheme.runningEmerald)
                    .lineLimit(1)
            }
            if deletions > 0 {
                Text("-\(deletions)")
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(LeverTheme.unreadRed)
                    .lineLimit(1)
            }
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 4)
        .background(LeverTheme.surfaceElevated)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }
}

/// Stable-identity leaf observer for assistant text items.
/// When `box != nil` (actively streaming), reading `box.text` inside this tiny leaf ensures
/// only this streaming Markdown view invalidates on live deltas — not `RunTurnView`,
/// `ChatDetailView`, or `TopicDetailView`. Keeping the same view type when `box` becomes `nil`
/// on completion preserves `LeverMarkdown`'s split-block state with zero flash or re-parse.
private struct LiveStreamingMarkdownView: View, Equatable {
    let box: LiveItemTextBox?
    let fallbackText: String
    let foreground: Color
    let isStreaming: Bool
    let citations: [Citation]?
    let fullTurnTextProvider: (() -> String?)?

    static func == (lhs: LiveStreamingMarkdownView, rhs: LiveStreamingMarkdownView) -> Bool {
        lhs.box === rhs.box
            && lhs.isStreaming == rhs.isStreaming
            && lhs.foreground == rhs.foreground
            && lhs.citations == rhs.citations
            && lhs.fallbackText == rhs.fallbackText
    }

    var body: some View {
        MarkdownTextView(
            text: box?.text ?? fallbackText,
            foreground: foreground,
            isStreaming: isStreaming,
            citations: citations,
            fullTurnTextProvider: fullTurnTextProvider
        )
        .equatable()
    }
}

/// Leaf observer for an expanded streaming reasoning step inside `toolStepCard`.
private struct LiveToolDetailTextView: View {
    let box: LiveItemTextBox
    let isExpanded: Bool

    var body: some View {
        let raw = box.text
        if !raw.isEmpty {
            let shown: String = {
                if isExpanded || raw.utf8.count <= 600 { return raw }
                var lines = 0
                var chars = 0
                var idx = raw.startIndex
                while idx < raw.endIndex && chars < 560 && lines < 6 {
                    if raw[idx] == "\n" { lines += 1 }
                    chars += 1
                    idx = raw.index(after: idx)
                }
                return idx < raw.endIndex ? String(raw[..<idx]) + "…" : raw
            }()
            Text(verbatim: shown)
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(LeverTheme.inkTertiary)
                .lineLimit(isExpanded ? nil : 4)
                .textSelection(.enabled)
        }
    }
}

/// Leaf observer for a throttled 1-line streaming preview inside `InlineTopicCardView`.
private struct LiveTopicPreviewTextView: View {
    let box: LiveTopicPreviewBox
    let expectedItemKey: String?
    let fallbackText: String

    var body: some View {
        let shown: String = {
            if let expectedItemKey, !box.itemKey.isEmpty, box.itemKey != expectedItemKey {
                return fallbackText
            }
            return box.text
        }()
        Text(verbatim: shown)
            .font(.system(size: 13))
            .foregroundStyle(LeverTheme.inkSecondary)
            .lineLimit(1)
    }
}

/// Environment callback allowing inline HTML previews inside a user bubble to temporarily
/// suppress auto-collapse while expanded.
extension EnvironmentValues {
    @Entry var leverUserBubbleInlinePreviewCountChange: ((Int) -> Void)? = nil
}

/// Measures a user message body at its natural unconstrained vertical height while clipping
/// overflowing messages synchronously on frame 1 (preventing UICollectionView cell height bounces).
private struct CollapsibleUserBubbleLayout: Layout {
    let collapsed: Bool
    let maxCollapsedHeight: CGFloat
    let overflowThreshold: CGFloat

    func sizeThatFits(
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) -> CGSize {
        guard let subview = subviews.first else { return .zero }
        let natural = subview.sizeThatFits(
            ProposedViewSize(width: proposal.width, height: nil)
        )
        let overflows = natural.height > overflowThreshold
        let height = (collapsed && overflows) ? maxCollapsedHeight : natural.height
        let minWidth: CGFloat = overflows ? 48 : 0
        let width: CGFloat
        if let proposedWidth = proposal.width {
            width = min(proposedWidth, max(natural.width, minWidth))
        } else {
            width = max(natural.width, minWidth)
        }
        return CGSize(width: width, height: height)
    }

    func placeSubviews(
        in bounds: CGRect,
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) {
        guard let subview = subviews.first else { return }
        let natural = subview.sizeThatFits(
            ProposedViewSize(width: bounds.width, height: nil)
        )
        subview.place(
            at: bounds.origin,
            anchor: .topLeading,
            proposal: ProposedViewSize(width: bounds.width, height: natural.height)
        )
    }
}

/// Auto-collapses long sent user messages (~6 visible lines) with a smooth bottom fade into
/// `LeverTheme.userBubbleBg` and a bottom-right capsule chevron button to expand/collapse.
struct CollapsibleUserBubbleContent<Content: View>: View {
    let messageId: String
    var maxCollapsedHeight: CGFloat = 136
    var overflowTolerance: CGFloat = 36
    var fadeHeight: CGFloat = 56
    @ViewBuilder let content: () -> Content

    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.leverTimelineBeginInlineResize) private var beginInlineResize

    @State private var isExpanded = false
    @State private var isOverflowing = false
    @State private var activeInlinePreviewCount = 0

    private var overflowThreshold: CGFloat {
        maxCollapsedHeight + overflowTolerance
    }

    private var canCollapse: Bool {
        isOverflowing && activeInlinePreviewCount <= 0
    }

    private var isCollapsed: Bool {
        canCollapse && !isExpanded
    }

    var body: some View {
        VStack(alignment: .trailing, spacing: 0) {
            CollapsibleUserBubbleLayout(
                collapsed: !isExpanded && activeInlinePreviewCount <= 0,
                maxCollapsedHeight: maxCollapsedHeight,
                overflowThreshold: overflowThreshold
            ) {
                content()
                    .onGeometryChange(for: Bool.self) { proxy in
                        proxy.size.height > overflowThreshold
                    } action: { overflows in
                        if isOverflowing != overflows {
                            isOverflowing = overflows
                        }
                    }
            }
            .clipped()
            .contentShape(Rectangle())
            .overlay(alignment: .bottom) {
                if isCollapsed {
                    LinearGradient(
                        stops: [
                            .init(color: LeverTheme.userBubbleBg.opacity(0), location: 0.0),
                            .init(color: LeverTheme.userBubbleBg.opacity(0.45), location: 0.42),
                            .init(color: LeverTheme.userBubbleBg.opacity(0.88), location: 0.78),
                            .init(color: LeverTheme.userBubbleBg, location: 1.0),
                        ],
                        startPoint: .top,
                        endPoint: .bottom
                    )
                    .frame(height: fadeHeight)
                    .allowsHitTesting(false)
                }
            }
            .overlay(alignment: .bottomTrailing) {
                if isCollapsed {
                    toggleButton
                }
            }

            if canCollapse && isExpanded {
                toggleButton
                    .padding(.top, 6)
            }
        }
        .environment(\.leverUserBubbleInlinePreviewCountChange) { delta in
            let next = max(0, activeInlinePreviewCount + delta)
            if next != activeInlinePreviewCount {
                activeInlinePreviewCount = next
            }
        }
        .onChange(of: messageId) { _, _ in
            isExpanded = false
            activeInlinePreviewCount = 0
        }
    }

    private var toggleButton: some View {
        let pillFill = LeverTheme.userBubbleInk.opacity(colorScheme == .dark ? 0.10 : 0.18)
        let pillBorder = LeverTheme.userBubbleInk.opacity(colorScheme == .dark ? 0.14 : 0.16)
        let iconColor = LeverTheme.userBubbleInk.opacity(colorScheme == .dark ? 0.84 : 0.92)
        return Button {
            Haptics.light()
            beginInlineResize()
            isExpanded.toggle()
        } label: {
            Image(systemName: "chevron.down")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(iconColor)
                .rotationEffect(.degrees(isExpanded ? 180 : 0))
                .animation(reduceMotion ? nil : .easeInOut(duration: 0.18), value: isExpanded)
                .frame(width: 34, height: 22)
                .background(Capsule().fill(pillFill))
                .overlay(Capsule().strokeBorder(pillBorder, lineWidth: 0.5))
                .padding(.top, 8)
                .padding(.leading, 8)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.top, -8)
        .padding(.leading, -8)
        .accessibilityLabel(isExpanded ? L("收起消息", "Collapse message") : L("展开完整消息", "Expand full message"))
    }
}

/// Full Block + Inline cached Markdown renderer (headings, fenced code blocks, lists, quotes, tables, inline code).
struct MarkdownTextView: View, Equatable {
    let text: String
    let foreground: Color
    var isUserBubble: Bool = false
    var isStreaming = false
    var citations: [Citation]? = nil
    var fullTurnText: String? = nil
    var fullTurnTextProvider: (() -> String?)? = nil
    var enableTextMenu: Bool = true

    static func == (lhs: MarkdownTextView, rhs: MarkdownTextView) -> Bool {
        lhs.text == rhs.text
            && lhs.isUserBubble == rhs.isUserBubble
            && lhs.isStreaming == rhs.isStreaming
            && lhs.foreground == rhs.foreground
            && lhs.citations == rhs.citations
            && lhs.fullTurnText == rhs.fullTurnText
            && lhs.enableTextMenu == rhs.enableTextMenu
    }

    var body: some View {
        let trimmed = text.trimmedFast
        if !trimmed.isEmpty {
            MarkdownContentView(
                text: trimmed,
                foreground: foreground,
                isUserBubble: isUserBubble,
                isStreaming: isStreaming,
                citations: citations,
                fullTurnText: fullTurnText,
                fullTurnTextProvider: fullTurnTextProvider,
                enableTextMenu: enableTextMenu
            )
            .equatable()
        }
    }
}

/// Subtle grayscale shimmer skeleton shown during cold-cache first sync so users immediately
/// see that messages are being fetched from Desktop instead of staring at a blank screen.
struct ConversationLoadingSkeleton: View {
    var message: String = L("正在同步消息…", "Syncing messages…")
    @State private var pulse = false

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 7) {
                ProgressView()
                    .scaleEffect(0.75)
                    .tint(LeverTheme.inkSecondary)
                Text(message)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .frame(maxWidth: .infinity)
            .padding(.top, 12)

            // User bubble placeholder
            HStack {
                Spacer(minLength: 90)
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .fill(LeverTheme.surfaceInset)
                    .frame(height: 38)
            }

            // Assistant reply placeholder
            HStack(alignment: .top, spacing: 9) {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(LeverTheme.surfaceInset)
                    .frame(width: 26, height: 26)
                VStack(alignment: .leading, spacing: 8) {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(height: 14)
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(maxWidth: 240, minHeight: 14, maxHeight: 14)
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(maxWidth: 170, minHeight: 14, maxHeight: 14)
                }
            }

            // Second turn placeholder
            HStack {
                Spacer(minLength: 130)
                RoundedRectangle(cornerRadius: 15, style: .continuous)
                    .fill(LeverTheme.surfaceInset)
                    .frame(height: 34)
            }

            HStack(alignment: .top, spacing: 9) {
                RoundedRectangle(cornerRadius: 7, style: .continuous)
                    .fill(LeverTheme.surfaceInset)
                    .frame(width: 26, height: 26)
                VStack(alignment: .leading, spacing: 8) {
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(height: 14)
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(maxWidth: 200, minHeight: 14, maxHeight: 14)
                }
            }
        }
        .opacity(pulse ? 0.52 : 0.92)
        .animation(.easeInOut(duration: 0.95).repeatForever(autoreverses: true), value: pulse)
        .onAppear { pulse = true }
        .padding(.vertical, 10)
    }
}

/// Non-blocking inline sync indicator displayed in navigation subtitles while warm-cached
/// conversations refresh their latest delta in the background.
struct NavSyncSubtitleView: View {
    let isSyncing: Bool
    let text: String

    var body: some View {
        HStack(spacing: 5) {
            if isSyncing {
                ProgressView()
                    .scaleEffect(0.56)
                    .frame(width: 11, height: 11)
                    .tint(LeverTheme.inkTertiary)
            }
            Text(isSyncing ? L("同步中…", "Syncing…") : text)
                .font(.system(size: 11.5))
                .foregroundStyle(LeverTheme.inkTertiary)
                .lineLimit(1)
                .contentTransition(.numericText())
        }
        .animation(.easeOut(duration: 0.2), value: isSyncing)
        .animation(.easeOut(duration: 0.2), value: text)
    }
}

/// Calm monochrome pill shown above the composer when a completion/failure push arrived for a
/// brand-new turn that started and finished while the phone was asleep and isn't in local cache yet.
struct UnseenPushSyncPillView: View {
    let isFailure: Bool

    var body: some View {
        HStack(spacing: 7) {
            ProgressView()
                .scaleEffect(0.62)
                .frame(width: 12, height: 12)
                .tint(LeverTheme.inkTertiary)
            Text(
                isFailure
                    ? L("执行已结束，正在同步最新状态…", "Run ended, syncing latest status…")
                    : L("任务已完成，正在同步最新回复…", "Task completed, syncing latest reply…")
            )
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .composerGlassSurface(cornerRadius: 14)
        .padding(.horizontal, 12)
    }
}

/// Subtle breathing status indicator for live sending/running pills (respects Reduce Motion).
struct PulsingStatusDot: View {
    let color: Color
    var size: CGFloat = 5.5

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pulsing = false

    var body: some View {
        Circle()
            .fill(color)
            .frame(width: size, height: size)
            .opacity(reduceMotion ? 1.0 : (pulsing ? 0.36 : 1.0))
            .scaleEffect(reduceMotion ? 1.0 : (pulsing ? 0.84 : 1.0))
            .onAppear {
                guard !reduceMotion else { return }
                withAnimation(.easeInOut(duration: 0.85).repeatForever(autoreverses: true)) {
                    pulsing = true
                }
            }
    }
}

/// Tracks which timeline items belong to the initial/prepended history vs live bottom arrivals
/// so only newly sent or live-arrived topics and replies play entrance motion.
struct TimelineArrivalState: Equatable {
    var baselineEstablished: Bool = false
    var knownIDs: Set<String> = []
    var previousTailID: String? = nil
    var animatedIDs: Set<String> = []
    var highlightedIDs: Set<String> = []

    mutating func reset() {
        baselineEstablished = false
        knownIDs.removeAll()
        previousTailID = nil
        animatedIDs.removeAll()
        highlightedIDs.removeAll()
    }

    mutating func markSent(viewID: String, highlight: Bool = true) {
        baselineEstablished = true
        animatedIDs.insert(viewID)
        if highlight {
            highlightedIDs.insert(viewID)
        }
    }

    func shouldAnimateEntrance(
        for viewID: String,
        at index: Int,
        in allViewIDs: [String],
        isVisible: Bool,
        isLoadingOlder: Bool
    ) -> Bool {
        if animatedIDs.contains(viewID) { return true }
        guard baselineEstablished, isVisible, !isLoadingOlder else { return false }
        guard !knownIDs.contains(viewID) else { return false }
        if let prevTail = previousTailID, let tailIdx = allViewIDs.lastIndex(of: prevTail) {
            return index > tailIdx
        }
        return knownIDs.isEmpty
    }

    func shouldHighlightArrival(for viewID: String) -> Bool {
        highlightedIDs.contains(viewID)
    }

    @discardableResult
    mutating func reconcile(
        viewIDs: [String],
        initialLoadFinished: Bool,
        isVisible: Bool,
        isLoadingOlder: Bool
    ) -> Int {
        var appendedCount = 0
        if baselineEstablished {
            let tailIdx = previousTailID.flatMap { viewIDs.lastIndex(of: $0) }
            for (idx, id) in viewIDs.enumerated() where !knownIDs.contains(id) {
                let isAppendedAtBottom: Bool = {
                    if let tailIdx { return idx > tailIdx }
                    return knownIDs.isEmpty
                }()
                if isVisible && !isLoadingOlder && isAppendedAtBottom {
                    animatedIDs.insert(id)
                    appendedCount += 1
                }
                knownIDs.insert(id)
            }
        } else {
            knownIDs.formUnion(viewIDs)
            if initialLoadFinished {
                baselineEstablished = true
            }
        }
        if let last = viewIDs.last {
            previousTailID = last
        } else if baselineEstablished {
            previousTailID = nil
        }
        return appendedCount
    }
}

/// Pure GPU-composited entrance animation (rise + subtle scale + fade + optional brief monochrome rim)
/// applied only to newly sent or live-arrived timeline rows so layout height settles on frame 0.
struct TimelineItemEntranceModifier: ViewModifier {
    let animate: Bool
    let anchor: UnitPoint
    let highlightCornerRadius: CGFloat?

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var revealed: Bool
    @State private var highlightStrength: Double

    init(animate: Bool, anchor: UnitPoint = .bottom, highlightCornerRadius: CGFloat? = nil) {
        self.animate = animate
        self.anchor = anchor
        self.highlightCornerRadius = highlightCornerRadius
        _revealed = State(initialValue: !animate)
        _highlightStrength = State(initialValue: (animate && highlightCornerRadius != nil) ? 1.0 : 0.0)
    }

    func body(content: Content) -> some View {
        content
            .overlay {
                if let radius = highlightCornerRadius, highlightStrength > 0.005 {
                    RoundedRectangle(cornerRadius: radius, style: .continuous)
                        .fill(LeverTheme.inkPrimary.opacity(0.032 * highlightStrength))
                        .overlay(
                            RoundedRectangle(cornerRadius: radius, style: .continuous)
                                .strokeBorder(LeverTheme.inkPrimary.opacity(0.28 * highlightStrength), lineWidth: 1.2)
                        )
                        .allowsHitTesting(false)
                }
            }
            .opacity(revealed ? 1 : 0)
            .offset(y: (revealed || reduceMotion) ? 0 : 12)
            .scaleEffect((revealed || reduceMotion) ? 1 : 0.98, anchor: anchor)
            .onAppear {
                guard !revealed else { return }
                if reduceMotion {
                    withAnimation(.easeOut(duration: 0.18)) {
                        revealed = true
                    }
                } else {
                    withAnimation(.spring(response: 0.30, dampingFraction: 0.96)) {
                        revealed = true
                    }
                }
                if highlightCornerRadius != nil && highlightStrength > 0 {
                    Task { @MainActor in
                        try? await Task.sleep(for: .milliseconds(320))
                        withAnimation(.easeOut(duration: 0.85)) {
                            highlightStrength = 0
                        }
                    }
                }
            }
    }
}

extension View {
    func timelineItemEntrance(
        animate: Bool,
        anchor: UnitPoint = .bottom,
        highlightCornerRadius: CGFloat? = nil
    ) -> some View {
        modifier(TimelineItemEntranceModifier(
            animate: animate,
            anchor: anchor,
            highlightCornerRadius: highlightCornerRadius
        ))
    }
}


// MARK: - Session Evidences (Compact Status & Link Pins)

private struct SessionEvidencePalette {
    let fg: Color
    let accent: Color?
    let fill: Color
    let border: Color
}

private func sessionEvidencePalette(for status: String, colorScheme: ColorScheme) -> SessionEvidencePalette {
    let isDark = colorScheme == .dark
    switch status {
    case "failed":
        let accent = LeverTheme.unreadRed
        return SessionEvidencePalette(
            fg: accent,
            accent: accent,
            fill: accent.opacity(isDark ? 0.14 : 0.08),
            border: accent.opacity(isDark ? 0.28 : 0.19)
        )
    case "running", "pending":
        let accent = LeverTheme.approvalAmber
        return SessionEvidencePalette(
            fg: accent,
            accent: accent,
            fill: accent.opacity(isDark ? 0.14 : 0.085),
            border: accent.opacity(isDark ? 0.27 : 0.20)
        )
    case "passed":
        let accent = LeverTheme.runningEmerald
        return SessionEvidencePalette(
            fg: accent,
            accent: accent,
            fill: accent.opacity(isDark ? 0.14 : 0.08),
            border: accent.opacity(isDark ? 0.27 : 0.19)
        )
    default:
        return SessionEvidencePalette(
            fg: isDark ? LeverTheme.inkPrimary.opacity(0.88) : LeverTheme.inkPrimary.opacity(0.82),
            accent: nil,
            fill: isDark ? Color.white.opacity(0.08) : LeverTheme.surfaceElevated,
            border: isDark ? Color.white.opacity(0.13) : Color.black.opacity(0.10)
        )
    }
}

private func sessionEvidenceStatusTitle(_ status: String) -> String {
    switch status {
    case "failed": return L("失败", "Failed")
    case "running": return L("进行中", "Running")
    case "pending": return L("等待中", "Pending")
    case "passed": return L("通过", "Passed")
    default: return L("信息", "Info")
    }
}

private struct SessionEvidenceGlyph: View {
    let status: String
    let kind: String
    let url: String?
    let color: Color
    let compact: Bool

    var body: some View {
        switch status {
        case "failed":
            Image(systemName: "xmark")
                .font(.system(size: compact ? 8.5 : 9.5, weight: .bold))
                .foregroundStyle(color)
        case "running":
            ProgressView()
                .controlSize(.mini)
                .tint(color)
                .scaleEffect(compact ? 0.62 : 0.72)
                .frame(width: compact ? 10 : 12, height: compact ? 10 : 12)
        case "pending":
            Image(systemName: "clock")
                .font(.system(size: compact ? 9 : 10, weight: .semibold))
                .foregroundStyle(color)
        case "passed":
            Image(systemName: kind == "preview" ? "arrow.up.right" : "checkmark")
                .font(.system(size: compact ? 8.5 : 9.5, weight: .bold))
                .foregroundStyle(color)
        default:
            let trimmed = url?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let isHttp = trimmed.lowercased().hasPrefix("http://") || trimmed.lowercased().hasPrefix("https://")
            if kind == "artifact" || (!trimmed.isEmpty && !isHttp) {
                Image(systemName: "doc.text")
                    .font(.system(size: compact ? 9 : 10, weight: .medium))
                    .foregroundStyle(color.opacity(0.85))
            } else if isHttp || kind == "preview" {
                Image(systemName: "arrow.up.right")
                    .font(.system(size: compact ? 8.5 : 9.5, weight: .semibold))
                    .foregroundStyle(color.opacity(0.85))
            } else {
                Circle()
                    .fill(color.opacity(0.45))
                    .frame(width: compact ? 5 : 5.5, height: compact ? 5 : 5.5)
            }
        }
    }
}

struct SessionEvidencePillView: View {
    let item: SessionEvidence
    var compact: Bool = true
    var floating: Bool = false

    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let palette = sessionEvidencePalette(for: item.effectiveStatus, colorScheme: colorScheme)
        let label = HStack(spacing: compact ? 4.5 : 5.5) {
            SessionEvidenceGlyph(
                status: item.effectiveStatus,
                kind: item.effectiveKind,
                url: item.url,
                color: palette.fg,
                compact: compact
            )
            Text(item.label)
                .font(.system(size: compact ? 11 : 12, weight: .medium))
                .tracking(-0.08)
                .lineLimit(1)
        }
        .foregroundStyle(palette.fg)
        .padding(.leading, compact ? 7 : 9)
        .padding(.trailing, compact ? 8.5 : 11)
        .frame(height: compact ? 22 : (floating ? 28 : 26))
        .frame(maxWidth: compact ? 138 : 176)

        if floating, #available(iOS 26.0, *) {
            if let accent = palette.accent {
                label
                    .glassEffect(
                        .regular.tint(accent.opacity(colorScheme == .dark ? 0.20 : 0.11)).interactive(),
                        in: Capsule()
                    )
            } else {
                label
                    .glassEffect(.regular.interactive(), in: Capsule())
            }
        } else {
            label
                .background {
                    if floating {
                        Capsule().fill(.ultraThinMaterial)
                    } else if palette.accent != nil {
                        Capsule().fill(colorScheme == .dark ? Color(white: 0.11) : Color.white)
                    }
                    Capsule().fill(palette.fill)
                }
                .overlay(
                    Capsule()
                        .strokeBorder(palette.border, lineWidth: 0.65)
                )
        }
    }
}

struct SessionEvidenceCompactRow: View {
    let evidences: [SessionEvidence]
    var maxVisible: Int = 3

    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        let sorted = SessionEvidence.sorted(evidences)
        let visible = Array(sorted.prefix(maxVisible))
        let overflow = max(0, sorted.count - visible.count)
        let isDark = colorScheme == .dark
        HStack(spacing: 5.5) {
            ForEach(visible) { item in
                SessionEvidencePillView(item: item, compact: true)
            }
            if overflow > 0 {
                Text("+\(overflow)")
                    .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 7.5)
                    .frame(height: 22)
                    .background(
                        isDark ? Color.white.opacity(0.08) : LeverTheme.surfaceElevated,
                        in: Capsule()
                    )
                    .overlay(
                        Capsule()
                            .strokeBorder(isDark ? Color.white.opacity(0.13) : Color.black.opacity(0.10), lineWidth: 0.65)
                    )
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .clipped()
    }
}

struct SessionEvidenceBarView: View {
    let evidences: [SessionEvidence]
    var canEdit: Bool = true
    let onSelect: (SessionEvidence) -> Void
    let onAdd: () -> Void

    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6.5) {
                ForEach(SessionEvidence.sorted(evidences)) { item in
                    Button {
                        onSelect(item)
                    } label: {
                        SessionEvidencePillView(item: item, compact: false, floating: true)
                    }
                    .buttonStyle(.plain)
                }
                if canEdit {
                    Button {
                        onAdd()
                    } label: {
                        addButtonLabel
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("钉选状态或链接", "Pin status or link"))
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 2)
            .padding(.bottom, 6)
        }
        .scrollClipDisabled()
    }

    @ViewBuilder
    private var addButtonLabel: some View {
        let icon = Image(systemName: "plus")
            .font(.system(size: 11.5, weight: .semibold))
            .foregroundStyle(LeverTheme.inkSecondary)
            .frame(width: 28, height: 28)
        if #available(iOS 26.0, *) {
            icon.glassEffect(.regular.interactive(), in: Circle())
        } else {
            let isDark = colorScheme == .dark
            icon
                .background(.ultraThinMaterial, in: Circle())
                .overlay(
                    Circle().strokeBorder(
                        isDark ? Color.white.opacity(0.14) : Color.black.opacity(0.10),
                        lineWidth: 0.65
                    )
                )
                .shadow(color: Color.black.opacity(isDark ? 0.24 : 0.05), radius: 4, x: 0, y: 1.5)
        }
    }
}

struct SessionEvidenceDetailSheet: View {
    let item: SessionEvidence
    var canEdit: Bool = true
    let onFillPrompt: (String) -> Void
    var onUpdateStatus: ((String) async throws -> Void)? = nil
    let onRemove: () async throws -> Void

    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var currentStatus: String
    @State private var isUpdatingStatus = false
    @State private var isRemoving = false
    @State private var errorText: String?

    init(
        item: SessionEvidence,
        canEdit: Bool = true,
        onFillPrompt: @escaping (String) -> Void,
        onUpdateStatus: ((String) async throws -> Void)? = nil,
        onRemove: @escaping () async throws -> Void
    ) {
        self.item = item
        self.canEdit = canEdit
        self.onFillPrompt = onFillPrompt
        self.onUpdateStatus = onUpdateStatus
        self.onRemove = onRemove
        _currentStatus = State(initialValue: item.effectiveStatus)
    }

    private var displayItem: SessionEvidence {
        var copy = item
        copy.status = currentStatus
        return copy
    }

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 14) {
                HStack {
                    SessionEvidencePillView(item: displayItem, compact: false)
                    Spacer()
                    Text(sessionEvidenceStatusTitle(currentStatus))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }

                if let summary = item.summary, !summary.isEmpty {
                    Text(summary)
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(11)
                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.6)
                        )
                        .textSelection(.enabled)
                }

                if item.isLocalhostURL {
                    Text(L("该地址仅监听执行设备本机，手机端可能无法直接访问。", "This URL points to localhost on the host device and may not be reachable remotely."))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.approvalAmber)
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(LeverTheme.approvalAmber.opacity(0.11), in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                }

                if let rawURL = item.url, !rawURL.isEmpty {
                    Text(rawURL)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(2)
                        .textSelection(.enabled)
                }

                if canEdit, let onUpdateStatus {
                    Picker(L("状态", "Status"), selection: Binding(
                        get: { currentStatus == "pending" ? "running" : currentStatus },
                        set: { next in
                            guard next != currentStatus, !isUpdatingStatus else { return }
                            let previous = currentStatus
                            currentStatus = next
                            isUpdatingStatus = true
                            errorText = nil
                            Task {
                                do {
                                    try await onUpdateStatus(next)
                                } catch {
                                    currentStatus = previous
                                    errorText = error.localizedDescription
                                }
                                isUpdatingStatus = false
                            }
                        }
                    )) {
                        Text(L("信息", "Info")).tag("info")
                        Text(L("进行中", "Running")).tag("running")
                        Text(L("通过", "Passed")).tag("passed")
                        Text(L("失败", "Failed")).tag("failed")
                    }
                    .pickerStyle(.segmented)
                    .disabled(isUpdatingStatus || isRemoving)
                }

                HStack(spacing: 6) {
                    if let source = item.source, !source.isEmpty {
                        Text(source)
                            .font(.system(size: 11, design: .monospaced))
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                    }
                    Text("key: \(item.key)")
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                if let errorText {
                    Text(errorText)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.unreadRed)
                }

                VStack(spacing: 8) {
                    if canEdit && currentStatus == "failed" {
                        Button {
                            var lines = [L("外部检查「\(item.label)」失败，请排查修复并更新状态：", "Check \"\(item.label)\" failed. Please investigate, fix it, and update the pinned status:")]
                            if let summary = item.summary, !summary.isEmpty { lines.append("- \(summary)") }
                            if let url = item.url, !url.isEmpty { lines.append("- \(url)") }
                            onFillPrompt(lines.joined(separator: "\n"))
                            dismiss()
                        } label: {
                            Label(L("带摘要发回修复", "Send Fix to Topic"), systemImage: "wrench.and.screwdriver")
                                .font(.system(size: 14, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 40)
                        }
                        .buttonStyle(.borderedProminent)
                        .tint(LeverTheme.inkPrimary)
                    }

                    if let target = item.httpURL {
                        Button {
                            openURL(target)
                            dismiss()
                        } label: {
                            Label(L("打开链接", "Open Link"), systemImage: "arrow.up.right")
                                .font(.system(size: 14, weight: .medium))
                                .frame(maxWidth: .infinity)
                                .frame(height: 38)
                        }
                        .buttonStyle(.bordered)
                    }

                    if canEdit {
                        HStack(spacing: 8) {
                            Button {
                                var lines = [L("请复查「\(item.label)」（key: \(item.key)）的最新状态，并用 lever evidence set 更新。", "Please recheck the latest status of \"\(item.label)\" (key: \(item.key)) and update it with lever evidence set.")]
                                if let url = item.url, !url.isEmpty { lines.append("- \(url)") }
                                onFillPrompt(lines.joined(separator: "\n"))
                                dismiss()
                            } label: {
                                Label(L("让 Agent 复查", "Ask Agent to Recheck"), systemImage: "arrow.clockwise")
                                    .font(.system(size: 13.5, weight: .medium))
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 36)
                            }
                            .buttonStyle(.bordered)

                            Button(role: .destructive) {
                                isRemoving = true
                                errorText = nil
                                Task {
                                    do {
                                        try await onRemove()
                                        dismiss()
                                    } catch {
                                        errorText = error.localizedDescription
                                    }
                                    isRemoving = false
                                }
                            } label: {
                                Label(L("取消钉选", "Unpin"), systemImage: "trash")
                                    .font(.system(size: 13.5, weight: .medium))
                                    .frame(height: 36)
                                    .padding(.horizontal, 10)
                            }
                            .buttonStyle(.bordered)
                            .disabled(isRemoving || isUpdatingStatus)
                        }
                    }
                }
                Spacer(minLength: 0)
            }
            .padding(16)
            .navigationTitle(L("已钉选内容", "Pinned Item"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                }
            }
        }
    }
}

struct PinSessionEvidenceSheet: View {
    let onSave: (SessionEvidenceInput) async throws -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var url = ""
    @State private var label = ""
    @State private var status = "info"
    @State private var summary = ""
    @State private var showSummary = false
    @State private var isSaving = false
    @State private var errorText: String?

    private var derivedLabel: String {
        SessionEvidence.deriveLabel(from: url)
    }

    private var canSubmit: Bool {
        !label.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || !url.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var summaryVisible: Bool {
        showSummary
            || status == "failed"
            || !summary.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField(L("粘贴链接或工作区路径（可选）", "Paste URL or workspace path (optional)"), text: $url)
                        .font(.system(size: 14, design: .monospaced))
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .keyboardType(.URL)
                    TextField(
                        derivedLabel.isEmpty
                            ? L("标签（如 PPE 就绪、待 QA 回归）", "Label (e.g. PPE ready, Needs QA)")
                            : L("标签（留空自动显示「\(derivedLabel)」）", "Label (defaults to \"\(derivedLabel)\")"),
                        text: $label
                    )
                } footer: {
                    Text(L("链接或标签填一项即可。", "Enter a URL or label."))
                }
                Section(L("状态", "Status")) {
                    Picker(L("状态", "Status"), selection: $status) {
                        Text(L("信息", "Info")).tag("info")
                        Text(L("进行中", "Running")).tag("running")
                        Text(L("通过", "Passed")).tag("passed")
                        Text(L("失败", "Failed")).tag("failed")
                    }
                    .pickerStyle(.segmented)
                }
                if summaryVisible {
                    Section(status == "failed" ? L("报错摘要（可选）", "Error Snippet (Optional)") : L("备注（可选）", "Note (Optional)")) {
                        TextField(
                            status == "failed"
                                ? L("粘贴报错摘要，方便一键发回修复", "Paste error snippet to send back for fixing")
                                : L("补充备注说明", "Add a note"),
                            text: $summary,
                            axis: .vertical
                        )
                        .lineLimit(2...4)
                    }
                } else {
                    Section {
                        Button {
                            showSummary = true
                        } label: {
                            Label(L("添加备注或报错", "Add note or error"), systemImage: "plus")
                                .font(.system(size: 14))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                    }
                }
                if let errorText {
                    Section {
                        Text(errorText)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                }
            }
            .navigationTitle(L("钉选状态或链接", "Pin Status or Link"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(isSaving ? L("保存中…", "Saving…") : L("钉选", "Pin")) {
                        let trimmedLabel = label.trimmingCharacters(in: .whitespacesAndNewlines)
                        let trimmedURL = url.trimmingCharacters(in: .whitespacesAndNewlines)
                        guard !trimmedLabel.isEmpty || !trimmedURL.isEmpty else { return }
                        isSaving = true
                        errorText = nil
                        let trimmedSummary = summary.trimmingCharacters(in: .whitespacesAndNewlines)
                        let input = SessionEvidenceInput(
                            key: nil,
                            kind: nil,
                            label: trimmedLabel,
                            status: status,
                            summary: trimmedSummary.isEmpty ? nil : trimmedSummary,
                            url: trimmedURL.isEmpty ? nil : trimmedURL
                        )
                        Task {
                            do {
                                try await onSave(input)
                                dismiss()
                            } catch {
                                errorText = error.localizedDescription
                            }
                            isSaving = false
                        }
                    }
                    .disabled(isSaving || !canSubmit)
                }
            }
        }
    }
}

private struct QuestionFiles: View {
    let store: LeverStore
    let device: String
    let chat: String
    @Binding var files: [AttachmentRef]
    @Binding var uploading: Bool
    let pause: () -> Void
    @State private var picking = false
    @State private var photo: PhotosPickerItem?
    @State private var failure: String?

    var body: some View {
        VStack(alignment: .leading) {
            HStack {
                Button { pause(); picking = true } label: {
                    Label(L("文件", "File"), systemImage: "paperclip")
                }
                PhotosPicker(selection: $photo, matching: .images) {
                    Label(L("照片", "Photo"), systemImage: "photo")
                }
                .simultaneousGesture(TapGesture().onEnded { pause() })
                if uploading { ProgressView() }
            }
            .buttonStyle(.borderless)
            .font(.footnote)
            ForEach(files) { file in
                Button { files.removeAll { $0.id == file.id } } label: {
                    Label(file.name, systemImage: "xmark.circle").lineLimit(1)
                }
            }
            if let failure { Text(failure).font(.caption).foregroundStyle(.red) }
        }
        .fileImporter(isPresented: $picking, allowedContentTypes: [.data]) { result in
            guard case .success(let url) = result else { return }
            upload {
                let access = url.startAccessingSecurityScopedResource()
                defer { if access { url.stopAccessingSecurityScopedResource() } }
                let size = try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0
                return try await store.uploadAttachmentFile(deviceId: device, chatId: chat, agentId: "",
                    fileName: url.lastPathComponent, fileURL: url, fileSize: Int64(size)) { _ in }
            }
        }
        .onChange(of: photo) { _, item in
            guard let item else { return }
            photo = nil
            upload {
                guard let data = try await item.loadTransferable(type: Data.self) else { throw URLError(.cannotDecodeContentData) }
                let ext = item.supportedContentTypes.first?.preferredFilenameExtension ?? "jpg"
                return try await store.uploadAttachment(deviceId: device, chatId: chat, agentId: "", fileName: "photo." + ext, data: data)
            }
        }
    }

    private func upload(_ operation: @escaping @MainActor () async throws -> AttachmentRef) {
        guard !uploading else { return }
        uploading = true
        failure = nil
        Task { @MainActor in
            defer { uploading = false }
            do { let file = try await operation(); files.append(file) }
            catch { failure = error.localizedDescription }
        }
    }
}

private struct BackgroundOutcomeNoticeView: View {
    let outcome: String

    var body: some View {
        switch outcome {
        case "completed":
            HStack(spacing: 5) {
                Image(systemName: "checkmark.circle")
                    .font(.system(size: 11, weight: .medium))
                Text(L("后台任务已完成并自动汇总", "Background tasks completed and resumed automatically"))
                    .font(.system(size: 11.5))
            }
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.top, 2)
        case "stopped":
            outcomeCard(
                icon: "stop.circle",
                text: L("已手动停止后台等待，本轮不会再自动回调。", "Background wait stopped manually. This turn will not resume automatically.")
            )
        case "timed_out":
            outcomeCard(
                icon: "clock.badge.exclamationmark",
                text: L("后台等待已超时结束，本轮不会再自动回调。如需查看结果可发送新消息继续。", "Background wait timed out. This turn will not resume automatically. Send a new message to check results.")
            )
        case "interrupted":
            outcomeCard(
                icon: "bolt.slash",
                text: L("后台等待因连接或进程中断结束，本轮不会再自动回调。", "Background wait ended due to interruption. This turn will not resume automatically.")
            )
        default:
            EmptyView()
        }
    }

    private func outcomeCard(icon: String, text: String) -> some View {
        HStack(alignment: .top, spacing: 7) {
            Image(systemName: icon)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.top, 1.5)
            Text(text)
                .font(.system(size: 12.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }
}

struct SessionRecapBanner: View {
    let recap: SessionRecap
    let onDismiss: () -> Void

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                if let ask = recap.ask?.trimmingCharacters(in: .whitespacesAndNewlines), !ask.isEmpty {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(L("最初目标", "Original goal"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Text(ask)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(2)
                    }
                }
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Text(L("当前进展", "Where things stand"))
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(recap.recap)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button(action: onDismiss) {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(width: 24, height: 24)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("收起回看摘要", "Dismiss return recap"))
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
        .padding(.horizontal, 12)
    }
}
