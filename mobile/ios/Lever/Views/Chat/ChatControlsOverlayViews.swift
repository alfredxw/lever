import SwiftUI

// MARK: - Quoted Message Preview (Bubble & Composer)

struct QuotedMessageBannerView: View {
    let quote: MessageQuote
    var onRemove: (() -> Void)? = nil
    var isOnUserBubble: Bool = false

    private var authorLabel: String {
        if quote.role == "user" {
            return L("你", "You")
        }
        let trimmed = quote.author.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? L("助手", "Assistant") : trimmed
    }

    private var previewText: String {
        quote.text
            .components(separatedBy: .newlines)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
            .joined(separator: " ")
    }

    var body: some View {
        let barColor = isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.45) : LeverTheme.inkTertiary
        let content = HStack(alignment: .center, spacing: 8) {
            VStack(alignment: .leading, spacing: 2) {
                Text(L("回复 \(authorLabel)", "Reply to \(authorLabel)"))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.75) : LeverTheme.inkSecondary)
                    .lineLimit(1)
                if !previewText.isEmpty {
                    Text(previewText)
                        .font(.system(size: 12))
                        .foregroundStyle(isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.82) : LeverTheme.inkTertiary)
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)
                }
            }
            .frame(maxWidth: isOnUserBubble ? nil : .infinity, alignment: .leading)
            .padding(.leading, 10.5)
            .overlay(alignment: .leading) {
                RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                    .fill(barColor)
                    .frame(width: 2.5)
                    .padding(.vertical, 1.5)
            }

            if let onRemove {
                Button {
                    Haptics.light()
                    onRemove()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(width: 24, height: 24)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("取消引用", "Cancel quote"))
            }
        }
        .fixedSize(horizontal: false, vertical: true)

        if isOnUserBubble {
            content
                .padding(.vertical, 1)
        } else {
            content
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
                .background(
                    LeverTheme.surfaceInset,
                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
        }
    }
}

// MARK: - Editing Sent Message Banner

struct EditingSentBannerView: View {
    let run: ArchiveRecord
    let onCancel: () -> Void

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: "pencil")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
            VStack(alignment: .leading, spacing: 1) {
                Text(L("正在编辑历史消息", "Editing previous message"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(L("发送后将替换原轮次并重新生成", "Sending replaces that turn and regenerates"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }
            Spacer(minLength: 4)
            Button {
                Haptics.light()
                onCancel()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(width: 24, height: 24)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("取消编辑", "Cancel editing"))
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }
}

// MARK: - Auto-Retry Countdown & Cancel Notice

struct AutoRetryNoticeView: View {
    let run: ArchiveRecord
    let disabled: Bool
    let onCancel: () -> Void

    @State private var cancelling = false

    private var targetDate: Date? {
        LeverDate.parse(run.autoRetryAt)
    }

    private func formatCountdown(_ remaining: TimeInterval) -> String {
        let totalSeconds = max(0, Int(ceil(remaining)))
        if totalSeconds < 60 { return "\(totalSeconds)s" }
        let minutes = totalSeconds / 60
        let seconds = totalSeconds % 60
        if minutes < 60 {
            return seconds > 0 ? "\(minutes)m \(seconds)s" : "\(minutes)m"
        }
        let hours = minutes / 60
        let remMin = minutes % 60
        return remMin > 0 ? "\(hours)h \(remMin)m" : "\(hours)h"
    }

    var body: some View {
        if run.status == "failed", let targetDate {
            TimelineView(.periodic(from: .now, by: 1.0)) { context in
                let remaining = max(0, targetDate.timeIntervalSince(context.date))
                let countdown = formatCountdown(remaining)
                let label: String = {
                    if run.autoRetryReason == "usage_limit" {
                        return L("额度受限，将于 \(countdown) 后自动重试", "Usage limit hit, retrying in \(countdown)")
                    }
                    let attempt = (run.autoRetryCount ?? 0) + 1
                    return L("将于 \(countdown) 后自动重试（第 \(attempt) 次）", "Auto-retrying in \(countdown) (attempt \(attempt))")
                }()

                HStack(spacing: 8) {
                    Image(systemName: "clock.arrow.circlepath")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(label)
                        .font(.system(size: 12, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .monospacedDigit()
                        .lineLimit(2)
                    Spacer(minLength: 4)
                    Button {
                        guard !cancelling else { return }
                        Haptics.light()
                        cancelling = true
                        onCancel()
                    } label: {
                        HStack(spacing: 3) {
                            Image(systemName: "xmark")
                                .font(.system(size: 9.5, weight: .semibold))
                            Text(L("取消重试", "Cancel"))
                                .font(.system(size: 11.5, weight: .semibold))
                        }
                        .padding(.horizontal, 9)
                        .padding(.vertical, 4)
                        .background(LeverTheme.surfacePill, in: Capsule())
                        .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .buttonStyle(.plain)
                    .disabled(disabled || cancelling)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 7)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
            }
        }
    }
}

struct ChannelReplyStatusView: View {
    let status: String
    let canRetry: Bool
    let onRetry: (Bool) async throws -> Void
    let onFeedback: (String) -> Void

    @State private var busy = false
    @State private var confirmUnknown = false

    private var label: String {
        switch status {
        case "pending": return L("等待回发", "Waiting to send reply")
        case "sending": return L("正在回发", "Sending reply")
        case "sent": return L("回复已送达", "Reply delivered")
        case "failed": return L("回发失败", "Reply failed")
        case "unknown": return L("送达待确认，请查看原会话", "Delivery unconfirmed. Check the original chat.")
        case "cancelled": return L("已取消回发", "Reply cancelled")
        case "local": return L("仅在 Lever 处理（未回发）", "Handled in Lever only")
        default: return status
        }
    }

    private var statusColor: Color {
        switch status {
        case "failed": return LeverTheme.unreadRed
        case "unknown": return LeverTheme.approvalAmber
        default: return LeverTheme.inkSecondary
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: status == "failed" ? "exclamationmark.triangle" : "paperplane")
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(statusColor)
            Text(label)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(statusColor)
                .lineLimit(2)
            Spacer(minLength: 4)
            if canRetry && (status == "failed" || status == "unknown") {
                Button {
                    Haptics.light()
                    if status == "unknown" {
                        confirmUnknown = true
                    } else {
                        performRetry(confirmUnknown: false)
                    }
                } label: {
                    let pill = Text(status == "unknown" ? L("确认重发", "Resend") : L("重试回发", "Retry"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 4)
                    if #available(iOS 26.0, *) {
                        pill.glassEffect(.regular.interactive(), in: Capsule())
                    } else {
                        pill.background(LeverTheme.surfacePill, in: Capsule())
                    }
                }
                .buttonStyle(.plain)
                .disabled(busy)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
        .alert(L("确认未送达并重发", "Confirm resend"), isPresented: $confirmUnknown) {
            Button(L("确认重发", "Resend"), role: .destructive) {
                performRetry(confirmUnknown: true)
            }
            Button(L("取消", "Cancel"), role: .cancel) {}
        } message: {
            Text(L("该回复上次发送结果未确认，请先确认原渠道会话中未收到后再重发。", "Previous delivery could not be confirmed. Verify it was not received before resending."))
        }
    }

    private func performRetry(confirmUnknown: Bool) {
        guard !busy else { return }
        busy = true
        Task { @MainActor in
            defer { busy = false }
            do {
                try await onRetry(confirmUnknown)
                onFeedback(L("已重新加入回发队列", "Reply queued for retry"))
            } catch {
                onFeedback(error.localizedDescription)
            }
        }
    }
}

// MARK: - Session Watch Bar (Active Automation Watching This Session)

private struct InspectingSessionWatch: Identifiable, Equatable {
    let id: String
    let fallback: Automation

    static func == (lhs: InspectingSessionWatch, rhs: InspectingSessionWatch) -> Bool {
        lhs.id == rhs.id
    }
}

struct SessionWatchBarView: View {
    let deviceId: String
    let watches: [Automation]
    let readOnly: Bool
    let works: WorksStore
    var onOpenAutomation: ((PlanRoute) -> Void)? = nil

    @State private var busyIds: Set<String> = []
    @State private var inspectingWatch: InspectingSessionWatch? = nil
    @State private var confirmStopWatch: Automation? = nil

    private var canControl: Bool {
        !readOnly && works.isOnline(deviceId)
    }

    private func latestRun(for watch: Automation) -> AutomationRun? {
        works.runsForPlan(deviceId, watch.id).first
    }

    private func pulseRuns(for watch: Automation) -> [AutomationRunSummary] {
        works.resolvedPulseRuns(for: watch, device: deviceId, limit: 5)
    }

    private var overdueRefreshKey: String {
        let nextPart = watches
            .filter { $0.enabled }
            .compactMap { w -> String? in
                guard let nextAt = w.nextAt, nextAt > 0 else { return nil }
                return "\(w.id):\(nextAt)"
            }
            .joined(separator: ",")
        return "\(deviceId)|\(works.isOnline(deviceId))|\(nextPart)"
    }

    var body: some View {
        if !watches.isEmpty {
            TimelineView(.periodic(from: .now, by: 10.0)) { context in
                Group {
                    if watches.count == 1, let only = watches.first {
                        watchPill(only, now: context.date, fillsWidth: true)
                            .padding(.horizontal, 12)
                            .padding(.top, 2)
                            .padding(.bottom, 6)
                    } else {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 8) {
                                ForEach(watches) { watch in
                                    watchPill(watch, now: context.date, fillsWidth: false)
                                }
                            }
                            .padding(.horizontal, 12)
                            .padding(.top, 2)
                            .padding(.bottom, 6)
                        }
                    }
                }
            }
            .task(id: overdueRefreshKey) {
                guard works.isOnline(deviceId) else { return }
                let earliestNextAt = watches
                    .filter { $0.enabled }
                    .compactMap { $0.nextAt }
                    .filter { $0 > 0 }
                    .min()
                guard let earliestNextAt else { return }
                while !Task.isCancelled {
                    let waitSec = TimeInterval(earliestNextAt) - Date().timeIntervalSince1970 + 1.0
                    if waitSec > 0 {
                        try? await Task.sleep(for: .seconds(waitSec))
                        guard !Task.isCancelled else { return }
                    }
                    await works.refreshAutomations(deviceId, minInterval: 12)
                    try? await Task.sleep(for: .seconds(12))
                }
            }
            .sheet(item: $inspectingWatch) { item in
                SessionWatchInspectorSheet(
                    deviceId: deviceId,
                    watchId: item.id,
                    fallbackWatch: item.fallback,
                    readOnly: readOnly,
                    works: works,
                    onOpenAutomation: onOpenAutomation
                )
            }
            .alert(
                L("停止此会话盯盘？", "Stop this session watch?"),
                isPresented: Binding(
                    get: { confirmStopWatch != nil },
                    set: { if !$0 { confirmStopWatch = nil } }
                ),
                presenting: confirmStopWatch
            ) { watch in
                Button(L("停止盯盘", "Stop Watch"), role: .destructive) {
                    stopWatch(watch)
                }
                Button(L("取消", "Cancel"), role: .cancel) {}
            } message: { watch in
                Text(L("将归档「\(watch.name)」并停止后续自动巡检，已有对话记录会保留。", "This archives “\(watch.name)” and stops future checks. Existing chat history will be kept."))
            }
        }
    }

    @ViewBuilder
    private func watchPill(_ watch: Automation, now: Date, fillsWidth: Bool) -> some View {
        let expired = watch.isExpired(at: now)
        let busy = busyIds.contains(watch.id)
        let latest = latestRun(for: watch)
        let hasError = !(watch.error ?? "").isEmpty || !(watch.sourceError ?? "").isEmpty || latest?.status == "failed"
        let isRunning = watch.enabled && (latest.map { isActiveRunStatus($0.status) } == true
            || (watch.recentRuns ?? []).contains(where: { isActiveRunStatus($0.status) }))
        let meta = SessionWatchFormatting.barStatusMeta(for: watch, latestRun: latest, now: now, isOnline: works.isOnline(deviceId))
        let pulses = pulseRuns(for: watch)
        let iconColor: Color = hasError
            ? LeverTheme.unreadRed
            : (watch.enabled ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)

        let pillInner = HStack(spacing: 6) {
            Button {
                Haptics.light()
                inspectingWatch = InspectingSessionWatch(id: watch.id, fallback: watch)
            } label: {
                HStack(spacing: 6) {
                    if isRunning {
                        Image(systemName: "dot.radiowaves.left.and.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(iconColor)
                            .symbolEffect(.pulse)
                    } else {
                        Image(systemName: "dot.radiowaves.left.and.right")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(iconColor)
                    }

                    Text(watch.name)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(watch.enabled ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                        .lineLimit(1)

                    if !meta.isEmpty {
                        Text(meta)
                            .font(.system(size: 11.5, weight: .regular))
                            .foregroundStyle(hasError ? LeverTheme.unreadRed : LeverTheme.inkSecondary)
                            .monospacedDigit()
                            .lineLimit(1)
                            .truncationMode(.tail)
                    }

                    if fillsWidth {
                        Spacer(minLength: 4)
                    }

                    if !pulses.isEmpty {
                        AutomationPulseDots(
                            runs: pulses,
                            maxSlots: 5,
                            dotWidth: 3.5,
                            dotHeight: 10.5,
                            emptyHeight: 6,
                            spacing: 2.5
                        )
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if canControl {
                Rectangle()
                    .fill(LeverTheme.hairlineStrong)
                    .frame(width: 0.5, height: 14)

                if !expired {
                    Button {
                        togglePause(watch)
                    } label: {
                        Image(systemName: watch.enabled ? "pause.fill" : "play.fill")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 24, height: 24)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(busy)
                    .accessibilityLabel(watch.enabled ? L("暂停盯盘", "Pause watch") : L("恢复盯盘", "Resume watch"))
                }

                Button {
                    Haptics.light()
                    confirmStopWatch = watch
                } label: {
                    Image(systemName: "stop.fill")
                        .font(.system(size: 9.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 24, height: 24)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(busy)
                .accessibilityLabel(L("停止盯盘", "Stop watch"))
            }
        }
        .padding(.leading, 11)
        .padding(.trailing, canControl ? 6 : 11)
        .frame(minHeight: 34)
        .frame(maxWidth: fillsWidth ? .infinity : nil, alignment: .leading)

        if #available(iOS 26.0, *) {
            pillInner
                .glassEffect(.regular.interactive(), in: Capsule())
        } else {
            pillInner
                .background(.ultraThinMaterial, in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(hasError ? LeverTheme.unreadRed.opacity(0.35) : LeverTheme.hairline, lineWidth: 0.5)
                )
        }
    }

    private func togglePause(_ watch: Automation) {
        Haptics.light()
        let nextEnabled = !watch.enabled
        busyIds.insert(watch.id)
        Task {
            defer { busyIds.remove(watch.id) }
            do {
                try await works.setPlanEnabled(deviceId, watch, nextEnabled)
                works.store.showBanner(nextEnabled ? L("已恢复会话盯盘", "Resumed session watch") : L("已暂停会话盯盘", "Paused session watch"))
            } catch {
                works.store.errorMessage = error.localizedDescription
            }
        }
    }

    private func stopWatch(_ watch: Automation) {
        Haptics.medium()
        busyIds.insert(watch.id)
        Task {
            defer { busyIds.remove(watch.id) }
            do {
                try await works.archivePlan(deviceId, watch)
                works.store.showBanner(L("已停止会话盯盘", "Stopped session watch"))
            } catch {
                works.store.errorMessage = error.localizedDescription
            }
        }
    }
}

// MARK: - Session Watch Half-Sheet Inspector (Scheme A)

private struct SessionWatchInspectorSheet: View {
    let deviceId: String
    let watchId: String
    let fallbackWatch: Automation
    let readOnly: Bool
    @Bindable var works: WorksStore
    var onOpenAutomation: ((PlanRoute) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss

    @State private var loadingHistory = false
    @State private var runningNow = false
    @State private var togglingPause = false
    @State private var stopping = false
    @State private var showStopConfirm = false

    private var watch: Automation {
        works.plan(deviceId, watchId) ?? fallbackWatch
    }

    private var canControl: Bool {
        !readOnly && works.isOnline(deviceId)
    }

    private var runs: [AutomationRun] {
        works.runsForPlan(deviceId, watchId)
    }

    private var pulseRuns: [AutomationRunSummary] {
        works.resolvedPulseRuns(for: watch, device: deviceId, limit: 7)
    }

    private var isRunning: Bool {
        watch.enabled && (runs.first.map { isActiveRunStatus($0.status) } == true
            || (watch.recentRuns ?? []).contains(where: { isActiveRunStatus($0.status) }))
    }

    private var overdueRefreshKey: String {
        "\(deviceId)|\(watchId)|\(works.isOnline(deviceId))|\(watch.enabled)|\(watch.nextAt ?? 0)"
    }

    private var boundTargetLabel: String {
        if let target = works.boundSessionTarget(device: deviceId, plan: watch) {
            return target.isTopic
                ? L("绑定至当前话题", "Bound to this topic")
                : L("绑定至当前主对话", "Bound to this main chat")
        }
        return L("绑定至当前会话", "Bound to this session")
    }

    private func openAutomationDetails(_ handler: @escaping (PlanRoute) -> Void) {
        let route = PlanRoute(deviceId: deviceId, planId: watch.id)
        dismiss()
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
            handler(route)
        }
    }

    var body: some View {
        TimelineView(.periodic(from: .now, by: 10.0)) { context in
            let now = context.date
            let expired = watch.isExpired(at: now)
            let scheduleLine = SessionWatchFormatting.scheduleDetailLine(
                for: watch,
                notifyPolicy: works.notifyPolicy(of: watch),
                now: now,
                isOnline: works.isOnline(deviceId),
                isRunning: isRunning
            )

            VStack(spacing: 0) {
                // Header
                HStack(alignment: .top, spacing: 10) {
                    VStack(alignment: .leading, spacing: 4) {
                        HStack(spacing: 6) {
                            Image(systemName: "dot.radiowaves.left.and.right")
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(headerAccentColor)
                            Text(watch.name)
                                .font(.system(size: 17, weight: .bold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(2)
                        }
                        Text("\(boundTargetLabel) · \(scheduleLine)")
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .monospacedDigit()
                            .fixedSize(horizontal: false, vertical: true)
                    }
                    Spacer(minLength: 6)
                    LiquidGlassGroup(spacing: 8) {
                        HStack(spacing: 8) {
                            if canControl, let onOpenAutomation {
                                LiquidGlassIconButton(
                                    systemImage: "slider.horizontal.3",
                                    accessibilityLabel: L("规则配置", "Settings"),
                                    size: 30,
                                    iconSize: 13
                                ) {
                                    openAutomationDetails(onOpenAutomation)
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
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 18)
                .padding(.bottom, 12)

                ScrollView {
                    VStack(alignment: .leading, spacing: 12) {
                        // 7-dot pulse overview card
                        HStack(spacing: 10) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(L("近 7 次巡检脉搏", "Recent 7-Run Pulse"))
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(pulseCaptionText)
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            Spacer(minLength: 8)
                            AutomationPulseDots(runs: pulseRuns)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                        .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )

                        // Optional preRunHook preview
                        if let hook = watch.preRunHook, hook.isActive {
                            VStack(alignment: .leading, spacing: 5) {
                                HStack(spacing: 5) {
                                    Image(systemName: "terminal")
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                    Text(L("前置检查脚本（无变化零 Token 跳过）", "Pre-run Check (Zero-Token Skip)"))
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                    Spacer(minLength: 4)
                                    if let sec = hook.timeoutSeconds, sec > 0 {
                                        Text("\(sec)s")
                                            .font(.system(size: 10.5).monospacedDigit())
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                }
                                Text(verbatim: hook.trimmedCommand)
                                    .font(.system(size: 11.5, design: .monospaced))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(3)
                                    .textSelection(.enabled)
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                        }

                        // Plan-level error banner
                        if let err = activePlanError {
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: "exclamationmark.triangle.fill")
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.unreadRed)
                                    .padding(.top, 1)
                                Text(err)
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.unreadRed)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.unreadRed.opacity(0.09), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }

                        // Offline / Read-only notice
                        if !canControl {
                            HStack(spacing: 6) {
                                Image(systemName: works.isOnline(deviceId) ? "lock.fill" : "wifi.slash")
                                    .font(.system(size: 11))
                                Text(
                                    works.isOnline(deviceId)
                                        ? L("当前设备为只读权限，仅可查看盯盘记录", "Read-only access on this host; watch controls disabled")
                                        : L("宿主当前离线，正展示本地缓存的盯盘记录", "Host offline; showing cached watch history")
                                )
                                .font(.system(size: 11.5))
                            }
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 2)
                        }

                        // Run history list
                        VStack(alignment: .leading, spacing: 8) {
                            HStack {
                                Text(L("最近巡检记录", "Recent Checks"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Spacer()
                                if loadingHistory {
                                    ProgressView()
                                        .controlSize(.mini)
                                        .tint(LeverTheme.inkTertiary)
                                }
                            }

                            if runs.isEmpty && !loadingHistory {
                                Text(L("尚未触发巡检，到达下次计划时间或点击「立即巡检」后会在此展示记录。", "No checks yet. Runs will appear here on schedule or after tapping Run Now."))
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .padding(.vertical, 14)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                            } else {
                                ForEach(runs.prefix(12)) { run in
                                    watchRunRow(run)
                                }
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.bottom, 16)
                }

                // Bottom Liquid Glass Action Bar
                if canControl || onOpenAutomation != nil {
                    Divider().overlay(LeverTheme.hairline)

                    LiquidGlassGroup(spacing: 8) {
                        HStack(spacing: 8) {
                            if canControl {
                                LiquidGlassProminentButton(
                                    title: L("立即巡检", "Run Now"),
                                    systemImage: "play.fill",
                                    size: .sm,
                                    isLoading: runningNow,
                                    fullWidth: true
                                ) {
                                    triggerRunNow()
                                }
                                .layoutPriority(1)
                                .disabled(runningNow || togglingPause || stopping)

                                if !expired {
                                    LiquidGlassCapsuleButton(
                                        title: watch.enabled ? L("暂停", "Pause") : L("恢复", "Resume"),
                                        systemImage: watch.enabled ? "pause.fill" : "play.fill",
                                        size: .sm,
                                        isLoading: togglingPause
                                    ) {
                                        triggerTogglePause()
                                    }
                                    .disabled(runningNow || togglingPause || stopping)
                                }

                                LiquidGlassCapsuleButton(
                                    title: L("停止", "Stop"),
                                    systemImage: "stop.fill",
                                    size: .sm,
                                    role: .destructive,
                                    isLoading: stopping
                                ) {
                                    showStopConfirm = true
                                }
                                .disabled(runningNow || togglingPause || stopping)
                            } else if let onOpenAutomation {
                                LiquidGlassCapsuleButton(
                                    title: L("规则配置", "Settings"),
                                    systemImage: "slider.horizontal.3",
                                    size: .sm,
                                    fullWidth: true
                                ) {
                                    openAutomationDetails(onOpenAutomation)
                                }
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.vertical, 12)
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
        .task(id: "\(watchId)|\(works.isOnline(deviceId))") {
            guard works.isOnline(deviceId) else { return }
            loadingHistory = true
            async let refreshSnap: Bool = works.refreshAutomations(deviceId)
            async let refreshHist: Void = works.loadPlanHistory(deviceId, watchId)
            _ = await (refreshSnap, refreshHist)
            loadingHistory = false
        }
        .task(id: overdueRefreshKey) {
            guard works.isOnline(deviceId), watch.enabled, let nextAt = watch.nextAt, nextAt > 0 else { return }
            while !Task.isCancelled {
                let waitSec = TimeInterval(nextAt) - Date().timeIntervalSince1970 + 1.0
                if waitSec > 0 {
                    try? await Task.sleep(for: .seconds(waitSec))
                    guard !Task.isCancelled else { return }
                }
                if await works.refreshAutomations(deviceId, minInterval: 12) {
                    await works.loadPlanHistory(deviceId, watchId)
                }
                try? await Task.sleep(for: .seconds(12))
            }
        }
        .alert(L("停止此会话盯盘？", "Stop this session watch?"), isPresented: $showStopConfirm) {
            Button(L("停止盯盘", "Stop Watch"), role: .destructive) {
                triggerStop()
            }
            Button(L("取消", "Cancel"), role: .cancel) {}
        } message: {
            Text(L("将归档「\(watch.name)」并停止后续自动巡检，已有对话记录会保留。", "This archives “\(watch.name)” and stops future checks. Existing chat history will be kept."))
        }
    }

    private var activePlanError: String? {
        if let err = watch.error, !err.isEmpty { return err }
        if let sErr = watch.sourceError, !sErr.isEmpty { return sErr }
        return nil
    }

    private var headerAccentColor: Color {
        if activePlanError != nil || runs.first?.status == "failed" {
            return LeverTheme.unreadRed
        }
        return watch.enabled ? LeverTheme.runningEmerald : LeverTheme.inkTertiary
    }

    private var pulseCaptionText: String {
        if pulseRuns.isEmpty {
            return L("暂无历史记录", "No history yet")
        }
        let ok = pulseRuns.filter { $0.status == "completed" }.count
        let skipped = pulseRuns.filter { $0.status == "skipped" }.count
        let failed = pulseRuns.filter { $0.status == "failed" }.count
        var parts: [String] = []
        if ok > 0 { parts.append(L("\(ok) 正常", "\(ok) OK")) }
        if skipped > 0 { parts.append(L("\(skipped) 跳过", "\(skipped) skipped")) }
        if failed > 0 { parts.append(L("\(failed) 异常", "\(failed) failed")) }
        return parts.isEmpty ? L("运行中", "Active") : parts.joined(separator: " · ")
    }

    private func watchRunRow(_ run: AutomationRun) -> some View {
        let dotColor: Color = {
            switch run.status {
            case "failed": return LeverTheme.unreadRed
            case "waiting_user": return LeverTheme.approvalAmber
            case "skipped": return LeverTheme.inkTertiary
            case "running", "starting", "queued": return LeverTheme.syncBlue
            case "completed": return LeverTheme.runningEmerald
            default: return LeverTheme.inkTertiary
            }
        }()
        let titleText: String = {
            switch run.status {
            case "skipped":
                return L("无变化跳过（零 Token）", "Skipped · No Change")
            case "failed":
                return L("巡检异常", "Check Failed")
            case "waiting_user":
                return L("等待确认 / 审批", "Waiting for Approval")
            case "running", "starting", "queued":
                return L("正在巡检…", "Checking…")
            case "completed":
                let hasSummary = !(run.summary ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                return hasSummary ? L("巡检完成", "Check Completed") : L("静默巡检完成", "Quiet Check Completed")
            default:
                return run.status
            }
        }()
        let detailText: String? = {
            if let err = run.error?.trimmingCharacters(in: .whitespacesAndNewlines), !err.isEmpty {
                return err
            }
            if let summary = run.summary?.trimmingCharacters(in: .whitespacesAndNewlines), !summary.isEmpty {
                return summary
            }
            if run.status == "skipped" {
                return L("前置检查脚本未触发变化，未调用模型。", "Pre-run hook reported no change; model was not invoked.")
            }
            return nil
        }()

        return HStack(alignment: .top, spacing: 9) {
            Circle()
                .fill(dotColor)
                .frame(width: 7, height: 7)
                .padding(.top, 5)

            VStack(alignment: .leading, spacing: 3) {
                HStack(spacing: 6) {
                    Text(titleText)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(run.status == "failed" ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                        .lineLimit(1)
                    Spacer(minLength: 4)
                    Text(LeverDate.compact(run.createdAt))
                        .font(.system(size: 11).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                if let detailText {
                    Text(detailText)
                        .font(.system(size: 12))
                        .foregroundStyle(run.status == "failed" ? LeverTheme.unreadRed.opacity(0.9) : LeverTheme.inkSecondary)
                        .lineLimit(3)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
        }
        .padding(.horizontal, 11)
        .padding(.vertical, 9)
        .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(run.status == "failed" ? LeverTheme.unreadRed.opacity(0.28) : LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    private func triggerRunNow() {
        guard !runningNow else { return }
        runningNow = true
        Task {
            defer { runningNow = false }
            do {
                try await works.runNow(deviceId, watch)
                works.store.showBanner(L("已触发「\(watch.name)」立即巡检", "Triggered check for “\(watch.name)”"))
                async let refreshSnap = works.refreshAutomations(deviceId)
                async let refreshHist: Void = works.loadPlanHistory(deviceId, watchId)
                _ = await (refreshSnap, refreshHist)
            } catch {
                works.store.errorMessage = error.localizedDescription
            }
        }
    }

    private func triggerTogglePause() {
        guard !togglingPause else { return }
        let target = watch
        let nextEnabled = !target.enabled
        togglingPause = true
        Task {
            defer { togglingPause = false }
            do {
                try await works.setPlanEnabled(deviceId, target, nextEnabled)
                works.store.showBanner(nextEnabled ? L("已恢复会话盯盘", "Resumed session watch") : L("已暂停会话盯盘", "Paused session watch"))
            } catch {
                works.store.errorMessage = error.localizedDescription
            }
        }
    }

    private func triggerStop() {
        guard !stopping else { return }
        stopping = true
        Task {
            defer { stopping = false }
            do {
                try await works.archivePlan(deviceId, watch)
                works.store.showBanner(L("已停止会话盯盘", "Stopped session watch"))
                dismiss()
            } catch {
                works.store.errorMessage = error.localizedDescription
            }
        }
    }
}

// MARK: - Rename Conversation Sheet

struct RenameConversationTarget: Identifiable, Equatable {
    let deviceId: String
    let chatId: String
    let isPrivate: Bool
    let topicId: String?
    let currentTitle: String

    var id: String { "\(deviceId):\(chatId):\(topicId ?? "main")" }
}

struct RenameConversationSheetView: View {
    let store: LeverStore
    let target: RenameConversationTarget
    @Environment(\.dismiss) private var dismiss

    @State private var title: String
    @State private var saving = false
    @State private var errorMessage: String? = nil
    @FocusState private var focused: Bool

    init(store: LeverStore, target: RenameConversationTarget) {
        self.store = store
        self.target = target
        _title = State(initialValue: target.currentTitle)
    }

    private var trimmed: String {
        title.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var tooLong: Bool {
        trimmed.count > 120
    }

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 14) {
                TextField(
                    target.topicId != nil ? L("输入话题标题", "Topic title") : L("输入对话标题", "Conversation title"),
                    text: $title
                )
                .font(.system(size: 15))
                .padding(.horizontal, 12)
                .padding(.vertical, 11)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                .focused($focused)
                .submitLabel(.done)
                .onSubmit { save() }

                if tooLong {
                    Text(L("标题不能超过 120 个字符", "Title must be 120 characters or fewer"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.unreadRed)
                } else if let errorMessage {
                    Text(errorMessage)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.unreadRed)
                }
                Spacer()
            }
            .padding(16)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(target.topicId != nil ? L("重命名话题", "Rename Topic") : L("重命名对话", "Rename Chat"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .disabled(saving)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("保存", "Save")) { save() }
                        .fontWeight(.semibold)
                        .disabled(trimmed.isEmpty || tooLong || saving)
                }
            }
            .onAppear { focused = true }
        }
        .presentationDetents([.height(220)])
        .presentationDragIndicator(.visible)
    }

    private func save() {
        guard !trimmed.isEmpty, !tooLong, !saving else { return }
        saving = true
        errorMessage = nil
        Task {
            do {
                try await store.renameConversation(
                    deviceId: target.deviceId,
                    chatId: target.chatId,
                    isPrivate: target.isPrivate,
                    topicId: target.topicId,
                    title: trimmed
                )
                Haptics.light()
                dismiss()
            } catch {
                errorMessage = error.localizedDescription
                saving = false
            }
        }
    }
}

// MARK: - Forward Message Sheet (Cross-Chat / Cross-Node)

struct ForwardMessageRequest: Identifiable, Equatable {
    let sourceDeviceId: String
    let sourceAgentId: String
    let sourceChatId: String
    let quote: MessageQuote

    var id: String { "\(sourceDeviceId):\(sourceChatId):\(quote.runId):\(quote.role)" }
}

struct ForwardMessageSheetView: View {
    let store: LeverStore
    let request: ForwardMessageRequest
    var onOpenChat: ((ChatRoute) -> Void)? = nil
    var onOpenTopic: ((TopicRoute) -> Void)? = nil
    @Environment(\.dismiss) private var dismiss

    private enum DestinationMode: String, CaseIterable {
        case topic
        case newChat
    }

    @State private var selectedTargetKey: String = ""
    @State private var mode: DestinationMode = .topic
    @State private var selectedChatId: String = ""
    @State private var noteText: String = ""
    @State private var sending = false
    @State private var errorMessage: String? = nil

    private struct AgentChoice: Identifiable {
        let deviceId: String
        let deviceName: String
        let agent: ArchiveRecord
        var id: String { "\(deviceId):\(agent.id)" }
    }

    private var availableAgents: [AgentChoice] {
        var out: [AgentChoice] = []
        for dev in store.devices where dev.online && store.hasNativeOwner(dev.id) {
            let agents = (store.indexByDevice[dev.id] ?? [])
                .filter { $0.kind == "agent" && $0.archived != true }
                .sorted { ($0.title ?? "").localizedStandardCompare($1.title ?? "") == .orderedAscending }
            for ag in agents {
                out.append(AgentChoice(deviceId: dev.id, deviceName: dev.name, agent: ag))
            }
        }
        return out
    }

    private var selectedChoice: AgentChoice? {
        availableAgents.first(where: { $0.id == selectedTargetKey }) ?? availableAgents.first
    }

    private var eligibleChats: [ArchiveRecord] {
        guard let choice = selectedChoice else { return [] }
        return (store.indexByDevice[choice.deviceId] ?? [])
            .filter { $0.kind == "chat" && $0.agentId == choice.agent.id && ($0.channel?.isEmpty ?? true) }
            .sorted { LeverDate.timestamp($0.updatedAt ?? $0.createdAt) > LeverDate.timestamp($1.updatedAt ?? $1.createdAt) }
    }

    private var resolvedChatId: String? {
        guard mode == .topic else { return nil }
        if !selectedChatId.isEmpty, eligibleChats.contains(where: { $0.id == selectedChatId }) {
            return selectedChatId
        }
        if let choice = selectedChoice,
           choice.deviceId == request.sourceDeviceId,
           choice.agent.id == request.sourceAgentId,
           eligibleChats.contains(where: { $0.id == request.sourceChatId }) {
            return request.sourceChatId
        }
        return eligibleChats.first(where: { $0.isNormalUserChat })?.id ?? eligibleChats.first?.id
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    QuotedMessageBannerView(quote: request.quote)

                    VStack(alignment: .leading, spacing: 6) {
                        Text(L("目标 Agent", "Target Agent"))
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        if availableAgents.isEmpty {
                            Text(L("暂无可用的在线 Agent", "No online agents available"))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        } else {
                            Menu {
                                ForEach(availableAgents) { choice in
                                    Button {
                                        selectedTargetKey = choice.id
                                        selectedChatId = ""
                                    } label: {
                                        let label = store.devices.count > 1
                                            ? "\(choice.agent.title ?? choice.agent.id) · \(choice.deviceName)"
                                            : (choice.agent.title ?? choice.agent.id)
                                        if choice.id == selectedChoice?.id {
                                            Label(label, systemImage: "checkmark")
                                        } else {
                                            Text(label)
                                        }
                                    }
                                }
                            } label: {
                                HStack {
                                    Text(selectedChoice.map {
                                        store.devices.count > 1
                                            ? "\($0.agent.title ?? $0.agent.id) · \($0.deviceName)"
                                            : ($0.agent.title ?? $0.agent.id)
                                    } ?? L("选择 Agent", "Select Agent"))
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    Spacer()
                                    Image(systemName: "chevron.up.chevron.down")
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 12)
                                .padding(.vertical, 11)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                        }
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        Text(L("转发方式", "Destination"))
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        Picker(L("转发方式", "Destination"), selection: $mode) {
                            Text(L("新话题", "New Topic")).tag(DestinationMode.topic)
                            Text(L("新对话", "New Chat")).tag(DestinationMode.newChat)
                        }
                        .pickerStyle(.segmented)
                    }

                    if mode == .topic && eligibleChats.count > 1 {
                        VStack(alignment: .leading, spacing: 6) {
                            Text(L("目标对话", "Target Chat"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)

                            Menu {
                                ForEach(eligibleChats) { chat in
                                    Button {
                                        selectedChatId = chat.id
                                    } label: {
                                        let label = (chat.title?.isEmpty == false ? chat.title! : L("未命名对话", "Untitled Chat"))
                                        if chat.id == resolvedChatId {
                                            Label(label, systemImage: "checkmark")
                                        } else {
                                            Text(label)
                                        }
                                    }
                                }
                            } label: {
                                HStack {
                                    let activeTitle = eligibleChats.first(where: { $0.id == resolvedChatId })?.title
                                    Text((activeTitle?.isEmpty == false ? activeTitle! : L("默认对话", "Default Chat")))
                                        .font(.system(size: 14))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    Spacer()
                                    Image(systemName: "chevron.up.chevron.down")
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 12)
                                .padding(.vertical, 10)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                        }
                    }

                    VStack(alignment: .leading, spacing: 6) {
                        Text(L("附言（可选）", "Note (optional)"))
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        TextField(L("补充说明或指示…", "Add context or instructions…"), text: $noteText, axis: .vertical)
                            .lineLimit(3...6)
                            .font(.system(size: 14))
                            .padding(11)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }

                    if let errorMessage {
                        Text(errorMessage)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                }
                .padding(16)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("转发消息", "Forward Message"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .disabled(sending)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("转发", "Forward")) { sendForward() }
                        .fontWeight(.semibold)
                        .disabled(selectedChoice == nil || sending)
                }
            }
            .onAppear {
                let defaultKey = "\(request.sourceDeviceId):\(request.sourceAgentId)"
                if availableAgents.contains(where: { $0.id == defaultKey }) {
                    selectedTargetKey = defaultKey
                } else if let first = availableAgents.first {
                    selectedTargetKey = first.id
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func sendForward() {
        guard let choice = selectedChoice, !sending else { return }
        sending = true
        errorMessage = nil
        let targetChatId = resolvedChatId
        let targetIsPrivate = targetChatId.flatMap { cid in
            eligibleChats.first(where: { $0.id == cid })?.isPrivate
        } ?? false
        let sendMode: SendTargetMode = (mode == .topic) ? .newTopic : .main
        Task {
            do {
                let receipt = try await store.sendMessage(
                    deviceId: choice.deviceId,
                    agentId: choice.agent.id,
                    chatId: targetChatId,
                    isPrivate: targetIsPrivate,
                    text: noteText,
                    mode: sendMode,
                    quote: request.quote
                )
                Haptics.light()
                store.showBanner(L("已转发给 \(choice.agent.title ?? choice.agent.id)", "Forwarded to \(choice.agent.title ?? choice.agent.id)"))
                dismiss()
                if let cid = receipt.chatId, !cid.isEmpty {
                    if mode == .topic, let sid = receipt.sessionId, !sid.isEmpty {
                        onOpenTopic?(TopicRoute(deviceId: choice.deviceId, agentId: choice.agent.id, chatId: cid, isPrivate: targetIsPrivate, topicId: sid))
                    } else {
                        onOpenChat?(ChatRoute(deviceId: choice.deviceId, agentId: choice.agent.id, chatId: cid, isPrivate: targetIsPrivate, initialTopicId: nil))
                    }
                }
            } catch {
                errorMessage = error.localizedDescription
                sending = false
            }
        }
    }
}

// MARK: - Script / CLI Decisions Floating Banner

struct ScriptDecisionsBannerView: View {
    let store: LeverStore
    @State private var collapsed = false

    var body: some View {
        let items = store.pendingScriptDecisions
        if !items.isEmpty {
            VStack(spacing: 8) {
                if collapsed {
                    Button {
                        Haptics.light()
                        withAnimation(.easeInOut(duration: 0.18)) { collapsed = false }
                    } label: {
                        HStack(spacing: 8) {
                            Image(systemName: "terminal")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                            Text(L("\(items.count) 条待确认的脚本决策", "\(items.count) pending script decisions"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                            Text(L("展开", "Show"))
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 9)
                        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                        )
                        .shadow(color: .black.opacity(0.12), radius: 10, y: 4)
                    }
                    .buttonStyle(.plain)
                } else {
                    ForEach(Array(items.prefix(3))) { entry in
                        decisionCard(entry, totalCount: items.count)
                    }
                }
            }
            .padding(.horizontal, 14)
        }
    }

    private func decisionCard(_ entry: LeverStore.PendingScriptDecisionItem, totalCount: Int) -> some View {
        let busy = store.busyScriptDecisionIds.contains(entry.id)
        let d = entry.decision
        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Image(systemName: "terminal")
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(d.source?.isEmpty == false ? d.source! : L("脚本请求", "CLI Request"))
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
                if store.devices.count > 1 {
                    Text("· \(entry.deviceName)")
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
                Spacer(minLength: 4)
                if totalCount > 1 {
                    Button {
                        Haptics.light()
                        withAnimation(.easeInOut(duration: 0.18)) { collapsed = true }
                    } label: {
                        Image(systemName: "chevron.down")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 22, height: 22)
                    }
                    .buttonStyle(.plain)
                }
                if !entry.readOnly {
                    Button {
                        Haptics.light()
                        Task {
                            do {
                                try await store.withdrawScriptDecision(deviceId: entry.deviceId, decisionId: d.id)
                            } catch {
                                store.errorMessage = error.localizedDescription
                            }
                        }
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 22, height: 22)
                    }
                    .buttonStyle(.plain)
                    .disabled(busy)
                    .accessibilityLabel(L("忽略", "Dismiss"))
                }
            }

            Text(d.title)
                .font(.system(size: 14, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            if let body = d.body, !body.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                Text(body)
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(4)
            }

            if entry.readOnly {
                Text(L("当前设备为只读模式，请在桌面端处理", "Read-only mode on this device; respond on desktop"))
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
            } else {
                HStack(spacing: 8) {
                    if let opts = d.options, !opts.isEmpty {
                        ForEach(opts) { opt in
                            let isDanger = opt.style == "danger"
                            let isPrimary = opt.style == "primary"
                            Button {
                                Haptics.light()
                                Task {
                                    do {
                                        try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: true, selected: opt.id)
                                    } catch {
                                        store.errorMessage = error.localizedDescription
                                    }
                                }
                            } label: {
                                Text(opt.label)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 34)
                                    .background(
                                        isDanger ? LeverTheme.unreadRed : (isPrimary ? LeverTheme.inkPrimary : LeverTheme.surfaceInset),
                                        in: RoundedRectangle(cornerRadius: 9, style: .continuous)
                                    )
                                    .foregroundStyle(
                                        (isDanger || isPrimary) ? LeverTheme.surface : LeverTheme.inkPrimary
                                    )
                            }
                            .buttonStyle(.plain)
                            .disabled(busy)
                        }
                    } else {
                        Button {
                            Haptics.light()
                            Task {
                                do {
                                    try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: false)
                                } catch {
                                    store.errorMessage = error.localizedDescription
                                }
                            }
                        } label: {
                            Text(L("拒绝", "Deny"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 34)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)

                        Button {
                            Haptics.light()
                            Task {
                                do {
                                    try await store.answerScriptDecision(deviceId: entry.deviceId, decisionId: d.id, allow: true)
                                } catch {
                                    store.errorMessage = error.localizedDescription
                                }
                            }
                        } label: {
                            Text(L("批准", "Approve"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 34)
                                .background(LeverTheme.inkPrimary, in: RoundedRectangle(cornerRadius: 9, style: .continuous))
                                .foregroundStyle(LeverTheme.surface)
                        }
                        .buttonStyle(.plain)
                        .disabled(busy)
                    }
                }
            }
        }
        .padding(12)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
        )
        .shadow(color: .black.opacity(0.14), radius: 12, y: 4)
    }
}

// MARK: - In-Stream Context Reset Divider (/new & /clear — Desktop ContextResetDivider parity)

struct ContextResetDividerView: View {
    let reset: ContextReset
    let canUndo: Bool
    let undoing: Bool
    let onUndo: () -> Void

    @State private var expanded = false

    private var hasDetails: Bool {
        !(reset.bullets ?? []).isEmpty || !(reset.summary?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
    }

    private var label: String {
        if reset.mode == "clear" {
            return L("上下文已清空", "Context cleared")
        }
        if reset.trigger == "idle" {
            return L("长离席已自动整理上一段对话", "Auto-summarized after idle period")
        }
        return L("已整理上一段对话", "Earlier conversation summarized")
    }

    var body: some View {
        VStack(spacing: 8) {
            HStack(spacing: 10) {
                Rectangle()
                    .fill(LeverTheme.hairlineStrong)
                    .frame(height: 0.5)

                HStack(spacing: 6) {
                    if hasDetails {
                        Button {
                            Haptics.light()
                            withAnimation(.spring(response: 0.26, dampingFraction: 0.88)) {
                                expanded.toggle()
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Text(label)
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text("·")
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Text(expanded ? L("收起摘要", "Hide summary") : L("查看摘要", "View summary"))
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4)
                            .background(LeverTheme.surfaceInset.opacity(0.75), in: Capsule())
                            .contentShape(Capsule())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(label)
                    } else {
                        Text(label)
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 3)
                    }

                    if canUndo {
                        Button {
                            Haptics.light()
                            onUndo()
                        } label: {
                            Group {
                                if undoing {
                                    ProgressView()
                                        .scaleEffect(0.6)
                                        .frame(width: 14, height: 14)
                                        .tint(LeverTheme.inkSecondary)
                                } else {
                                    Text(L("撤销", "Undo"))
                                        .font(.system(size: 11.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                }
                            }
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4)
                            .background(LeverTheme.surfacePill, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                            .contentShape(Capsule())
                        }
                        .buttonStyle(.plain)
                        .disabled(undoing)
                        .opacity(undoing ? 0.6 : 1)
                    }
                }
                .fixedSize()

                Rectangle()
                    .fill(LeverTheme.hairlineStrong)
                    .frame(height: 0.5)
            }

            if expanded && hasDetails {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 8) {
                        Text(L("承接要点", "Carried over"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer(minLength: 4)
                        Text(L("上方记录完整保留", "Messages above remain intact"))
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }

                    if let bullets = reset.bullets, !bullets.isEmpty {
                        VStack(alignment: .leading, spacing: 4) {
                            ForEach(Array(bullets.enumerated()), id: \.offset) { _, bullet in
                                HStack(alignment: .top, spacing: 6) {
                                    Text("•")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                    Text(bullet)
                                        .font(.system(size: 12.5))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .fixedSize(horizontal: false, vertical: true)
                                }
                            }
                        }
                    } else if let summary = reset.summary?.trimmingCharacters(in: .whitespacesAndNewlines), !summary.isEmpty {
                        Text(summary)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
                .padding(.horizontal, 13)
                .padding(.vertical, 10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
                .transition(.opacity.combined(with: .scale(scale: 0.98, anchor: .top)))
            }
        }
        .padding(.vertical, 6)
    }
}
