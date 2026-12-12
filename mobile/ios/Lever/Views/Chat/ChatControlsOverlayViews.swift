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

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            RoundedRectangle(cornerRadius: 1.5, style: .continuous)
                .fill(isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.45) : LeverTheme.inkTertiary)
                .frame(width: 2.5)
                .padding(.vertical, 2)

            VStack(alignment: .leading, spacing: 2) {
                Text(L("回复 \(authorLabel)", "Reply to \(authorLabel)"))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.75) : LeverTheme.inkSecondary)
                    .lineLimit(1)
                Text(quote.text)
                    .font(.system(size: 12))
                    .foregroundStyle(isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.82) : LeverTheme.inkTertiary)
                    .lineLimit(2)
                    .multilineTextAlignment(.leading)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if let onRemove {
                Button {
                    Haptics.light()
                    onRemove()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(width: 24, height: 24)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("取消引用", "Cancel quote"))
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background(
            isOnUserBubble
                ? LeverTheme.userBubbleInk.opacity(0.08)
                : LeverTheme.surfaceInset,
            in: RoundedRectangle(cornerRadius: 10, style: .continuous)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(
                    isOnUserBubble ? LeverTheme.userBubbleInk.opacity(0.12) : LeverTheme.hairline,
                    lineWidth: 0.5
                )
        )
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

// MARK: - Session Watch Bar (Active Automation Watching This Session)

struct SessionWatchBarView: View {
    let deviceId: String
    let watches: [Automation]
    let readOnly: Bool
    let works: WorksStore
    var onOpenAutomation: ((PlanRoute) -> Void)? = nil

    @State private var busyIds: Set<String> = []

    private func formatRemaining(targetSec: Int64, now: Date) -> String {
        let diffSec = max(0, Int(round(TimeInterval(targetSec) - now.timeIntervalSince1970)))
        if diffSec < 60 { return "\(diffSec)s" }
        let mins = diffSec / 60
        if mins < 60 { return "\(mins)m" }
        let hours = mins / 60
        let remMins = mins % 60
        return remMins > 0 ? "\(hours)h \(remMins)m" : "\(hours)h"
    }

    private func isExpired(_ plan: Automation, now: Date) -> Bool {
        if let exp = plan.trigger.schedule?.expiresAt, exp > 0 {
            return TimeInterval(exp) <= now.timeIntervalSince1970 && !plan.enabled
        }
        return false
    }

    var body: some View {
        if !watches.isEmpty {
            TimelineView(.periodic(from: .now, by: 10.0)) { context in
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(watches) { watch in
                            watchChip(watch, now: context.date)
                        }
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                }
                .background(LeverTheme.surfaceInset.opacity(0.75))
                .overlay(alignment: .bottom) {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }
            }
        }
    }

    private func watchChip(_ watch: Automation, now: Date) -> some View {
        let expired = isExpired(watch, now: now)
        let busy = busyIds.contains(watch.id)
        var parts: [String] = []
        if let interval = watch.trigger.schedule?.intervalMinutes, interval > 0 {
            parts.append(L("每 \(interval)m", "Every \(interval)m"))
        }
        if watch.enabled, let nextAt = watch.nextAt, nextAt > 0 {
            parts.append(L("\(formatRemaining(targetSec: nextAt, now: now)) 后", "in \(formatRemaining(targetSec: nextAt, now: now))"))
        } else if expired {
            parts.append(L("已到期", "Expired"))
        } else if !watch.enabled {
            parts.append(L("已暂停", "Paused"))
        }
        if watch.enabled, let exp = watch.trigger.schedule?.expiresAt, TimeInterval(exp) > now.timeIntervalSince1970 {
            parts.append(L("剩余 \(formatRemaining(targetSec: exp, now: now))", "ends \(formatRemaining(targetSec: exp, now: now))"))
        }
        let meta = parts.joined(separator: " · ")

        return HStack(spacing: 6) {
            Button {
                Haptics.light()
                onOpenAutomation?(PlanRoute(deviceId: deviceId, planId: watch.id))
            } label: {
                HStack(spacing: 5) {
                    Image(systemName: "dot.radiowaves.left.and.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(watch.enabled ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                    Text(watch.name)
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    if !meta.isEmpty {
                        Text(meta)
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .monospacedDigit()
                            .lineLimit(1)
                    }
                    if onOpenAutomation != nil {
                        Image(systemName: "arrow.up.right")
                            .font(.system(size: 10, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
            }
            .buttonStyle(.plain)

            if !readOnly {
                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(width: 0.5, height: 14)

                if !expired {
                    Button {
                        Haptics.light()
                        busyIds.insert(watch.id)
                        Task {
                            defer { busyIds.remove(watch.id) }
                            do {
                                try await works.setPlanEnabled(deviceId, watch, !watch.enabled)
                            } catch {
                                works.store.errorMessage = error.localizedDescription
                            }
                        }
                    } label: {
                        Image(systemName: watch.enabled ? "pause.fill" : "play.fill")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 22, height: 22)
                    }
                    .buttonStyle(.plain)
                    .disabled(busy)
                    .accessibilityLabel(watch.enabled ? L("暂停盯盘", "Pause watch") : L("恢复盯盘", "Resume watch"))
                }

                Button {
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
                } label: {
                    Image(systemName: "stop.fill")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 22, height: 22)
                }
                .buttonStyle(.plain)
                .disabled(busy)
                .accessibilityLabel(L("停止盯盘", "Stop watch"))
            }
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 5)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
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
