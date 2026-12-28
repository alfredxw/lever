import CoreImage.CIFilterBuiltins
import CryptoKit
import SwiftUI
import UIKit

// MARK: - 1. 通知与灵动岛

struct NotificationSettingsView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    var works: WorksStore? = nil

    private var isPushOn: Bool {
        store.pushSettings.enabled || store.coreStatus.pushEnabled == true
    }

    private var hasPushChannel: Bool {
        store.pushSettings.available || store.pushTargets.anyAvailable
    }

    private var pushChannelLabel: String {
        if store.pushTargets.cloud == true {
            return "Lever Cloud"
        }
        if !store.pushTargets.directHostIds.isEmpty {
            return L("局域网直连主机", "Direct Host")
        }
        return "Lever Cloud"
    }

    var body: some View {
        List {
            // Dynamic Island & Lock Screen Live Activity
            Section {
                VStack(alignment: .leading, spacing: 8) {
                    Text(L("显示模式", "Display Mode"))
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Picker(L("灵动岛显示模式", "Live Activity Mode"), selection: $store.liveActivityMode) {
                        ForEach(LiveActivityMode.allCases) { mode in
                            Text(mode.label).tag(mode)
                        }
                    }
                    .pickerStyle(.segmented)
                }
                .padding(.vertical, 2)

                if hasPushChannel && store.liveActivityMode != .off {
                    Toggle(isOn: $store.liveActivitySilence) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("桌面活跃时暂停灵动岛推送", "Pause Live Activity Push While Desktop Is Active"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("默认关闭，确保电脑未锁屏时手机灵动岛仍能同步状态", "Off by default so the Dynamic Island stays in sync even while your computer is unlocked."))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    HStack {
                        Text(L("推送通道状态", "Push Channel Status"))
                            .font(.system(size: 14.5))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        HStack(spacing: 6) {
                            Circle()
                                .fill(liveActivityStatusDotColor)
                                .frame(width: 7, height: 7)
                            Text(liveActivityStatusText)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                    }
                }

                if store.liveActivityMode != .off && !store.systemLiveActivitiesEnabled {
                    HStack(spacing: 10) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.approvalAmberDot)
                        Text(L("系统「实时活动」权限未开启，灵动岛无法显示", "System Live Activities permission is off; the Dynamic Island cannot be shown."))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        Button(L("去开启", "Enable")) {
                            openSystemSettings()
                        }
                        .font(.system(size: 12.5, weight: .semibold))
                        .buttonStyle(.borderless)
                    }
                }
            } header: {
                Text(L("灵动岛与锁屏状态", "Dynamic Island & Lock Screen"))
            } footer: {
                Text(liveActivityFooterText)
            }

            // Push Notification Policy
            Section {
                Toggle(isOn: Binding(
                    get: { isPushOn },
                    set: { enabled in
                        Task { await store.setPushEnabled(enabled) }
                    }
                )) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(L("锁屏与后台通知", "Lock Screen & Background Push"))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Text(hasPushChannel || isPushOn
                             ? L("通过 \(pushChannelLabel) 发送端到端加密 APNs 推送", "End-to-end encrypted APNs push via \(pushChannelLabel)")
                             : L("请先登录 Lever Cloud 以启用端到端加密推送（或为直连主机配置 push.json）", "Sign in to Lever Cloud to enable end-to-end encrypted push (or configure push.json on your host)"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .tint(LeverTheme.switchTint)
                .disabled(!hasPushChannel && !isPushOn)

                if let pushError = store.pushErrorMessage, !pushError.isEmpty {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.circle.fill")
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.top, 1)
                        Text(pushError)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer(minLength: 6)
                        if store.systemNotificationStatus == .denied {
                            Button(L("系统设置", "Settings")) {
                                openSystemSettings()
                            }
                            .font(.system(size: 12.5, weight: .semibold))
                            .buttonStyle(.borderless)
                        } else if store.pushRegistrationFailed && store.isPaired {
                            if store.isRetryingPushRegistration {
                                ProgressView()
                                    .scaleEffect(0.75)
                            } else {
                                Button(L("重试", "Retry")) {
                                    Haptics.light()
                                    Task { await store.retryPushRegistration() }
                                }
                                .font(.system(size: 12.5, weight: .semibold))
                                .buttonStyle(.borderless)
                            }
                        }
                    }
                } else if store.systemNotificationStatus == .denied {
                    HStack(spacing: 8) {
                        Image(systemName: "bell.slash.fill")
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.approvalAmberDot)
                        Text(L("iOS 系统已禁用 Lever 通知权限", "iOS notifications are disabled for Lever"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        Button(L("去开启", "Enable")) {
                            openSystemSettings()
                        }
                        .font(.system(size: 12.5, weight: .semibold))
                        .buttonStyle(.borderless)
                    }
                }

                if isPushOn && hasPushChannel {
                    Toggle(isOn: $store.notifyRequests) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("待审批与提问", "Approvals & Questions"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("Agent 等待你确认命令、权限或回答问题时立即提醒", "Alert immediately when an Agent waits for command approval, permission, or input"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    Toggle(isOn: $store.notifyAlerts) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("主动提醒与巡检通知", "Watch & Agent Alerts"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("巡检或 Agent 主动发起 notify 提醒时立即推送，不受「任务运行完成」开关影响", "Alert immediately when a watch or Agent sends an explicit notify alert, independent of Completed Runs"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    Toggle(isOn: $store.notifyResults) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("任务运行完成", "Completed Runs"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("对话或话题任务执行完成并产出回复时提醒", "Alert when a chat or topic run finishes with a response"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    Toggle(isOn: $store.notifyFailures) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("执行失败与中断", "Failures & Interruptions"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("运行异常失败或意外中断时提醒", "Alert when a run fails or stops unexpectedly"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    VStack(alignment: .leading, spacing: 8) {
                        Text(L("锁屏通知内容", "Lock Screen Preview"))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Picker(L("锁屏通知内容", "Lock Screen Preview"), selection: $store.pushDisplayMode) {
                            ForEach(PushDisplayMode.allCases) { mode in
                                Text(mode.label).tag(mode)
                            }
                        }
                        .pickerStyle(.segmented)
                        Text(store.pushDisplayMode == .detailed
                             ? L("本机解密后展示 Agent 名与话题或当前消息（APNs 全程加密传输）", "Decrypted on device to show Agent name and topic or current message (encrypted in transit via APNs)")
                             : L("锁屏仅展示泛化提示，不显示 Agent 名与消息内容", "Shows a generic alert on the Lock Screen without Agent or message details"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.vertical, 2)

                    Toggle(isOn: Binding(
                        get: { store.silenceWhenDesktopActive },
                        set: { enabled in
                            Haptics.light()
                            Task { await store.setSilenceWhenDesktopActive(enabled) }
                        }
                    )) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("桌面端活跃时静默通知", "Silence While Desktop Is Active"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("电脑端 Lever 打开且未锁屏时跳过弹窗响铃；锁屏或离开后自动恢复", "Skip alerts while Lever Desktop is open and unlocked; resumes automatically when locked or away"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)

                    HStack {
                        Text(L("当前桌面状态", "Desktop Presence"))
                            .font(.system(size: 14.5))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        HStack(spacing: 6) {
                            Circle()
                                .fill(desktopPresenceDotColor)
                                .frame(width: 7, height: 7)
                            Text(desktopPresenceText)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                    }

                    Button {
                        Haptics.light()
                        Task { await store.sendTestPush() }
                    } label: {
                        HStack {
                            Label(L("发送测试通知", "Send Test Notification"), systemImage: "bell.badge")
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                            if store.isTestingPush {
                                ProgressView().scaleEffect(0.78)
                            }
                        }
                    }
                    .disabled(store.isTestingPush)
                }
            } header: {
                Text(L("推送通知", "Push Notifications"))
            } footer: {
                Text(L(
                    "查看对话时会自动屏蔽同会话的前台横幅；未读角标与电脑端已读游标保持同步。",
                    "Foreground banners are suppressed for the conversation you are viewing. Badge counts stay in sync with Desktop read cursors."
                ))
            }

            // Local Task Deadline Reminders
            Section(L("本地提醒", "Local Reminders")) {
                Toggle(isOn: Binding(
                    get: { store.deadlineRemindersEnabled },
                    set: { enabled in
                        store.deadlineRemindersEnabled = enabled
                        Task {
                            if enabled {
                                let granted = await store.requestLocalNotificationAuthorization()
                                if !granted {
                                    store.deadlineRemindersEnabled = false
                                    return
                                }
                            }
                            await works?.scheduleReminders()
                        }
                    }
                )) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(L("任务截止本地提醒", "Task Deadline Reminders"))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Text(L("按工作看板截止时间在本机离线准时提醒，支持长按推迟", "Offline local reminders scheduled from your Works due dates, with long-press snooze"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .tint(LeverTheme.switchTint)
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            LiquidGlassNavHeader(title: L("通知与灵动岛", "Notifications & Live Activity"), onBack: { dismiss() }) {
                EmptyView()
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .task {
            await refreshDiagnostics()
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willEnterForegroundNotification)) { _ in
            Task { await refreshDiagnostics() }
        }
    }

    @MainActor
    private func refreshDiagnostics() async {
        await store.refreshNotificationDiagnostics()
        await store.refreshPushSettings()
    }

    private var liveActivityStatusDotColor: Color {
        if !store.systemLiveActivitiesEnabled { return LeverTheme.approvalAmberDot }
        if store.liveActivityDiagnostics.lastError != nil { return LeverTheme.unreadRed }
        if store.liveActivityDiagnostics.startTokenSynced || store.liveActivityDiagnostics.activeTokenSyncedCount > 0 {
            return LeverTheme.runningEmerald
        }
        return LeverTheme.approvalAmberDot
    }

    private var liveActivityStatusText: String {
        if !store.systemLiveActivitiesEnabled { return L("系统权限未开启", "Permission disabled") }
        let diag = store.liveActivityDiagnostics
        if let err = diag.lastError, !err.isEmpty {
            return L("同步异常", "Sync error")
        }
        if diag.activeCount > 0 {
            return diag.activeTokenSyncedCount > 0
                ? L("已连接（\(pushChannelLabel)）", "Connected (\(pushChannelLabel))")
                : L("令牌同步中…", "Syncing token…")
        }
        if diag.startTokenSynced {
            return L("已就绪（\(pushChannelLabel)）", "Ready (\(pushChannelLabel))")
        }
        return L("等待系统分配令牌", "Waiting for system token")
    }

    private var liveActivityFooterText: String {
        if store.liveActivityMode == .off {
            return store.liveActivityMode.descriptionText
        }
        if !hasPushChannel {
            return L(
                "\(store.liveActivityMode.descriptionText)。当前尚未启用推送通道，锁屏后台无法实时更新；请先登录 Lever Cloud（或在直连主机数据目录配置 push.json）即可启用。",
                "\(store.liveActivityMode.descriptionText) No push channel is active for background updates. Sign in to Lever Cloud (or add push.json in your host's data directory) to enable Live Activities."
            )
        }
        if let err = store.liveActivityDiagnostics.lastError, !err.isEmpty {
            return L(
                "\(store.liveActivityMode.descriptionText)。最近同步提示：\(err)",
                "\(store.liveActivityMode.descriptionText) Last sync notice: \(err)"
            )
        }
        return L(
            "\(store.liveActivityMode.descriptionText)。已通过 \(pushChannelLabel) 独立接入 APNs 实时更新与任务完成两阶段提醒（无需开启下方弹窗通知也可工作）。",
            "\(store.liveActivityMode.descriptionText) Uses \(pushChannelLabel) APNs independently for real-time updates and completion dwell (works even if push banners below are off)."
        )
    }

    private var desktopPresenceDotColor: Color {
        if store.anyDesktopActive { return LeverTheme.runningEmerald }
        if store.hostDevices.contains(where: \.online) { return LeverTheme.approvalAmberDot }
        return LeverTheme.inkTertiary
    }

    private var desktopPresenceText: String {
        if store.anyDesktopActive {
            return store.silenceWhenDesktopActive
                ? L("桌面活跃中（已静默）", "Desktop active (silenced)")
                : L("桌面活跃中", "Desktop active")
        }
        if store.hostDevices.contains(where: \.online) {
            return L("锁屏或后台（推送就绪）", "Locked or background (push ready)")
        }
        return L("离线", "Offline")
    }

    private func openSystemSettings() {
        if let url = URL(string: UIApplication.openSettingsURLString) {
            UIApplication.shared.open(url)
        }
    }
}

// MARK: - 2. 聊天与话题

struct ChatDisplaySettingsView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    @State private var showReorderSheet = false

    var body: some View {
        List {
            // Chat List Sorting
            Section {
                Picker(selection: $store.agentSortPreference) {
                    ForEach(AgentSortPreference.allCases) { option in
                        Text(option.label).tag(option)
                    }
                } label: {
                    Text(L("Agent 排序", "Agent Sorting"))
                        .foregroundStyle(LeverTheme.inkPrimary)
                }

                if store.agentSortPreference != .manual {
                    Toggle(isOn: $store.prioritizePendingApprovals) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(L("待审批优先", "Pin Pending Approvals"))
                                .font(.system(size: 15, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("有待审批或待确认操作时自动排在顶部", "Automatically float Agents with pending approvals or requests to the top"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .tint(LeverTheme.switchTint)
                }

                Button {
                    Haptics.light()
                    showReorderSheet = true
                } label: {
                    HStack {
                        Text(L("调整手动顺序", "Customize Manual Order"))
                            .foregroundStyle(store.cachedFeedRows.count >= 2 ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                        Spacer()
                        Text(store.cachedFeedRows.isEmpty
                            ? L("暂无对话", "No chats")
                            : L("\(store.cachedFeedRows.count) 个 Agent", "\(store.cachedFeedRows.count) Agents"))
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .disabled(store.cachedFeedRows.count < 2)
            } header: {
                Text(L("聊天列表", "Chat List"))
            } footer: {
                Text(store.agentSortPreference.descriptionText)
            }

            // Topic Sub-list & Home Display
            Section {
                VStack(alignment: .leading, spacing: 8) {
                    Text(L("话题子列表排序", "Topic Order"))
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Picker(L("话题子列表排序", "Topic Order"), selection: $store.topicSortPreference) {
                        ForEach(TopicSortPreference.allCases) { option in
                            Text(option.label).tag(option)
                        }
                    }
                    .pickerStyle(.segmented)
                    .labelsHidden()
                }
                .padding(.vertical, 2)

                Toggle(L("首页默认展开话题", "Expand Topics on Home by Default"), isOn: $store.homeTopicsExpanded)
                    .tint(LeverTheme.switchTint)
            } header: {
                Text(L("话题与显示", "Topics & Display"))
            } footer: {
                Text(L(
                    "\(store.topicSortPreference.descriptionText) 发送默认以话题模式为主，与桌面端保持一致。",
                    "\(store.topicSortPreference.descriptionText) Sending defaults to Topic mode to match Desktop."
                ))
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            LiquidGlassNavHeader(title: L("聊天与话题", "Chats & Topics"), onBack: { dismiss() }) {
                EmptyView()
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $showReorderSheet) {
            AgentReorderSheetView(store: store)
        }
    }
}

// MARK: - 3. Agent 与协作

struct AgentCollaborationSettingsView: View {
    @Environment(\.dismiss) private var dismiss
    let store: LeverStore
    let onOpenArchivedAgents: () -> Void

    @State private var selectedDeviceId: String = ""
    @State private var defaultMode: String = "auto"
    @State private var defaultPolicy: String = "none"
    @State private var waitMode: String = "async"
    @State private var visibility: String = "silent"
    @State private var chatMode: String = "single"
    @State private var maxDepth: Int = 1
    @State private var maxConcurrent: Int = 5
    @State private var confirmedDelegation = DelegationSettingsSpec()

    @State private var isLoading = false
    @State private var isSavingPermission = false
    @State private var isSavingDelegation = false
    @State private var permissionError: String?
    @State private var delegationError: String?
    @State private var permissionSaveSeq = 0
    @State private var delegationSaveSeq = 0
    @State private var loadSeq = 0
    @State private var pendingDelegationDebounce: Task<Void, Never>?
    @State private var pendingDelegationPayload: (deviceId: String, spec: DelegationSettingsSpec)?

    private var canEdit: Bool {
        !selectedDeviceId.isEmpty && store.canManageAgents(on: selectedDeviceId)
    }

    private var currentDelegationSpec: DelegationSettingsSpec {
        DelegationSettingsSpec(
            defaultPolicy: defaultPolicy,
            maxDepth: maxDepth,
            maxConcurrent: maxConcurrent,
            visibility: visibility,
            chatMode: chatMode,
            waitMode: waitMode
        )
    }

    private var defaultModeBinding: Binding<String> {
        Binding(
            get: { defaultMode },
            set: { next in
                guard next != defaultMode, canEdit else { return }
                Haptics.light()
                let previous = defaultMode
                defaultMode = next
                savePermissionMode(next, rollbackTo: previous)
            }
        )
    }

    private func delegationFieldBinding<Value: Equatable>(
        get: @escaping () -> Value,
        set: @escaping (Value) -> Void,
        debounced: Bool = false
    ) -> Binding<Value> {
        Binding(
            get: get,
            set: { next in
                guard next != get(), canEdit else { return }
                Haptics.light()
                set(next)
                scheduleDelegationSave(debounced: debounced)
            }
        )
    }

    var body: some View {
        Group {
            if store.hostDevices.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "cpu")
                        .font(.system(size: 26))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(L("暂无已连接设备", "No connected devices"))
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                List {
                    if store.hostDevices.count > 1 {
                        Section {
                            ScrollView(.horizontal, showsIndicators: false) {
                                HStack(spacing: 8) {
                                    ForEach(store.hostDevices) { host in
                                        let active = host.id == selectedDeviceId
                                        Button {
                                            guard host.id != selectedDeviceId else { return }
                                            Haptics.light()
                                            flushPendingDelegationSave()
                                            selectedDeviceId = host.id
                                            Task { await loadSettings(for: host.id) }
                                        } label: {
                                            Text(host.name)
                                                .font(.system(size: 13, weight: active ? .semibold : .medium))
                                                .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                                .padding(.horizontal, 12)
                                                .frame(height: 32)
                                                .background(
                                                    Capsule()
                                                        .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                                                        .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
                                                )
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }
                                .padding(.vertical, 2)
                            }
                            .listRowInsets(EdgeInsets(top: 4, leading: 0, bottom: 4, trailing: 0))
                            .listRowBackground(Color.clear)
                        }
                    }

                    if let reason = store.agentManageReadOnlyReason(for: selectedDeviceId) {
                        Section {
                            HStack(spacing: 8) {
                                Image(systemName: "lock.fill")
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                Text(reason)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            .padding(.vertical, 2)
                        }
                    }

                    // Global Default Permission Mode
                    Section {
                        VStack(alignment: .leading, spacing: 8) {
                            Text(L("新话题与跟随全局的 Agent 默认权限", "Default permission for new topics and global-default Agents"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Picker(L("默认权限模式", "Default Permission Mode"), selection: defaultModeBinding) {
                                Text(L("Auto · 智能自动", "Auto · Smart")).tag("auto")
                                Text(L("YOLO · 完全访问", "YOLO · Full Access")).tag("yolo")
                            }
                            .pickerStyle(.segmented)
                            .labelsHidden()
                            .disabled(!canEdit || isLoading)
                        }
                        .padding(.vertical, 2)

                        VStack(alignment: .leading, spacing: 6) {
                            HStack(spacing: 6) {
                                Image(systemName: defaultMode == "yolo" ? "exclamationmark.shield" : "checkmark.shield")
                                    .font(.system(size: 13.5, weight: .medium))
                                    .foregroundStyle(defaultMode == "yolo" ? LeverTheme.unreadRed : LeverTheme.runningEmerald)
                                Text(defaultMode == "yolo"
                                    ? L("完全访问模式（免审批）", "Full Access Mode (No Prompts)")
                                    : L("智能自动模式（推荐）", "Smart Auto Mode (Recommended)"))
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                            }
                            Text(defaultMode == "yolo"
                                 ? L("所有跟随全局的 Agent 将默认使用运行时的最高权限模式，跳过工具与命令确认。", "Agents following the global default will use the highest runtime permission mode without tool or command prompts.")
                                 : L("工作区内常规编辑与操作自动通过，高风险或沙箱外操作先自动审查或请求确认。", "Routine workspace edits pass automatically; risky or out-of-sandbox actions are reviewed or ask for approval."))
                                .font(.system(size: 12.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .fixedSize(horizontal: false, vertical: true)
                            Text(defaultMode == "yolo"
                                 ? L("运行时映射：Codex 完全访问 · Claude 完全访问 · Pi 完全访问 · Antigravity 极速", "Runtime mapping: Codex Full Access · Claude Bypass · Pi Full Access · Antigravity Fast")
                                 : L("运行时映射：Codex 代我审批 · Claude 自动 · Pi 自动接受编辑 · Antigravity 自动", "Runtime mapping: Codex Auto-Approve · Claude Auto · Pi Accept Edits · Antigravity Auto"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .fixedSize(horizontal: false, vertical: true)
                                .padding(.top, 2)
                        }
                        .padding(.vertical, 2)

                        if let permissionError, !permissionError.isEmpty {
                            Text(permissionError)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.unreadRed)
                        }
                    } header: {
                        Text(L("默认权限模式", "Default Permission Mode"))
                    } footer: {
                        Text(L(
                            "仅影响「执行权限」设为「默认 / 跟随全局」的 Agent，已单独指定权限的 Agent 与现有会话不受影响。",
                            "Applies only to Agents set to Global Default. Agents with explicit permissions and existing sessions are unaffected."
                        ))
                    }
                    .opacity(isLoading ? 0.65 : 1)

                    // Global Delegation Collaboration Policy
                    Section {
                        VStack(alignment: .leading, spacing: 8) {
                            Text(L("默认委派范围", "Default Delegation Scope"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Picker(
                                L("默认委派范围", "Default Delegation Scope"),
                                selection: delegationFieldBinding(
                                    get: { defaultPolicy },
                                    set: { defaultPolicy = $0 }
                                )
                            ) {
                                Text(L("默认关闭", "Off by Default")).tag("none")
                                Text(L("允许全部协作", "Allow All")).tag("all")
                            }
                            .pickerStyle(.segmented)
                            .labelsHidden()
                            .disabled(!canEdit || isLoading)
                        }
                        .padding(.vertical, 2)

                        VStack(alignment: .leading, spacing: 8) {
                            Text(L("委派等待方式", "Delegation Wait Mode"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Picker(
                                L("委派等待方式", "Delegation Wait Mode"),
                                selection: delegationFieldBinding(
                                    get: { waitMode },
                                    set: { waitMode = $0 }
                                )
                            ) {
                                Text(L("后台异步", "Background Async")).tag("async")
                                Text(L("按需等待", "Wait as Needed")).tag("auto")
                            }
                            .pickerStyle(.segmented)
                            .labelsHidden()
                            .disabled(!canEdit || isLoading)
                        }
                        .padding(.vertical, 2)

                        VStack(alignment: .leading, spacing: 8) {
                            Text(L("后台委派可见性", "Background Delegation Visibility"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Picker(
                                L("后台委派可见性", "Background Delegation Visibility"),
                                selection: delegationFieldBinding(
                                    get: { visibility },
                                    set: { visibility = $0 }
                                )
                            ) {
                                Text(L("默认静默", "Silent")).tag("silent")
                                Text(L("运行时显示", "While Running")).tag("running")
                                Text(L("始终显示", "Always")).tag("always")
                            }
                            .pickerStyle(.segmented)
                            .labelsHidden()
                            .disabled(!canEdit || isLoading)
                        }
                        .padding(.vertical, 2)

                        HStack {
                            Text(L("默认最大委派深度", "Default Max Depth"))
                                .font(.system(size: 14.5))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                            Picker(
                                L("默认最大委派深度", "Default Max Depth"),
                                selection: delegationFieldBinding(
                                    get: { maxDepth },
                                    set: { maxDepth = $0 }
                                )
                            ) {
                                Text("1").tag(1)
                                Text("2").tag(2)
                                Text("3").tag(3)
                            }
                            .pickerStyle(.segmented)
                            .labelsHidden()
                            .frame(width: 132)
                            .disabled(!canEdit || isLoading)
                        }

                        Stepper(
                            value: delegationFieldBinding(
                                get: { maxConcurrent },
                                set: { maxConcurrent = $0 },
                                debounced: true
                            ),
                            in: 1...20
                        ) {
                            HStack {
                                Text(L("并发协作上限", "Max Concurrent Delegations"))
                                    .font(.system(size: 14.5))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer()
                                Text("\(maxConcurrent)")
                                    .font(.system(size: 14, weight: .medium, design: .monospaced))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                        .disabled(!canEdit || isLoading)

                        if let delegationError, !delegationError.isEmpty {
                            Text(delegationError)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.unreadRed)
                        }
                    } header: {
                        Text(L("委派协作策略", "Delegation Policy"))
                    } footer: {
                        Text(L("修改后将自动保存并同步到当前所选设备。", "Changes save automatically and sync to the selected device."))
                    }
                    .opacity(isLoading ? 0.65 : 1)

                    // Archived Agents
                    Section(L("Agent 管理", "Agent Management")) {
                        SettingsNavigationRow(
                            icon: "archivebox",
                            title: L("已归档 Agent", "Archived Agents"),
                            summary: store.adminManageableDevices.isEmpty ? L("需管理权限", "Admin required") : nil,
                            disabled: store.adminManageableDevices.isEmpty
                        ) {
                            onOpenArchivedAgents()
                        }
                    }
                }
                .listStyle(.insetGrouped)
                .scrollContentBackground(.hidden)
            }
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            LiquidGlassNavHeader(
                title: L("Agent 与协作", "Agents & Collaboration"),
                subtitle: store.hostDevices.count == 1 ? store.hostDevices.first?.name : nil,
                onBack: { dismiss() }
            ) {
                if isSavingPermission || isSavingDelegation {
                    ProgressView()
                        .controlSize(.small)
                        .padding(.trailing, 4)
                }
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .task {
            if selectedDeviceId.isEmpty,
               let first = store.adminManageableDevices.first?.id ?? store.hostDevices.first?.id {
                selectedDeviceId = first
                await loadSettings(for: first)
            }
        }
        .onChange(of: store.hostDevices.map(\.id)) { _, ids in
            guard !ids.contains(selectedDeviceId) else { return }
            flushPendingDelegationSave()
            if let next = store.adminManageableDevices.first?.id ?? store.hostDevices.first?.id {
                selectedDeviceId = next
                Task { await loadSettings(for: next) }
            } else {
                selectedDeviceId = ""
            }
        }
        .onDisappear {
            flushPendingDelegationSave()
        }
    }

    @MainActor
    private func loadSettings(for devId: String) async {
        loadSeq += 1
        let seq = loadSeq
        permissionError = nil
        delegationError = nil

        defaultMode = store.effectiveGlobalPermissionMode(for: devId)
        if let cached = store.delegationSettingsByDevice[devId] {
            applyDelegationSpec(cached)
        } else {
            applyDelegationSpec(DelegationSettingsSpec())
        }

        guard store.hasNativeOwner(devId) else {
            isLoading = false
            return
        }
        isLoading = true
        defer {
            if seq == loadSeq {
                isLoading = false
            }
        }

        async let fetchedPermission = try? store.fetchPermissionSettings(deviceId: devId)
        async let fetchedDelegation = try? store.fetchDelegationSettings(deviceId: devId)
        let (perm, deleg) = await (fetchedPermission, fetchedDelegation)

        guard seq == loadSeq, selectedDeviceId == devId else { return }
        if let perm {
            defaultMode = perm.effectiveDefaultMode
        }
        if let deleg {
            applyDelegationSpec(deleg)
        }
    }

    private func applyDelegationSpec(_ spec: DelegationSettingsSpec) {
        defaultPolicy = spec.defaultPolicy == "all" ? "all" : "none"
        waitMode = spec.effectiveWaitMode
        visibility = spec.effectiveVisibility
        chatMode = spec.effectiveChatMode
        maxDepth = spec.effectiveMaxDepth
        maxConcurrent = spec.effectiveMaxConcurrent
        confirmedDelegation = currentDelegationSpec
    }

    @MainActor
    private func savePermissionMode(_ mode: String, rollbackTo previous: String) {
        let targetDeviceId = selectedDeviceId
        permissionSaveSeq += 1
        let seq = permissionSaveSeq
        permissionError = nil
        isSavingPermission = true

        Task {
            do {
                let saved = try await store.savePermissionSettings(deviceId: targetDeviceId, defaultMode: mode)
                guard seq == permissionSaveSeq else { return }
                isSavingPermission = false
                if selectedDeviceId == targetDeviceId {
                    defaultMode = saved.effectiveDefaultMode
                }
            } catch let LeverCoreError.http(code, _) where code == 404 {
                guard seq == permissionSaveSeq else { return }
                isSavingPermission = false
                if selectedDeviceId == targetDeviceId {
                    defaultMode = previous
                    permissionError = L(
                        "请升级桌面端 Lever 以支持移动端修改全局默认权限",
                        "Update Lever Desktop to edit the global default permission from mobile"
                    )
                }
            } catch {
                guard seq == permissionSaveSeq else { return }
                isSavingPermission = false
                if selectedDeviceId == targetDeviceId {
                    defaultMode = previous
                    permissionError = error.localizedDescription
                }
            }
        }
    }

    @MainActor
    private func scheduleDelegationSave(debounced: Bool) {
        let targetDeviceId = selectedDeviceId
        let spec = currentDelegationSpec
        pendingDelegationDebounce?.cancel()
        pendingDelegationDebounce = nil

        if debounced {
            pendingDelegationPayload = (targetDeviceId, spec)
            pendingDelegationDebounce = Task {
                try? await Task.sleep(for: .milliseconds(280))
                guard !Task.isCancelled else { return }
                pendingDelegationPayload = nil
                pendingDelegationDebounce = nil
                persistDelegation(deviceId: targetDeviceId, spec: spec)
            }
        } else {
            pendingDelegationPayload = nil
            persistDelegation(deviceId: targetDeviceId, spec: spec)
        }
    }

    @MainActor
    private func flushPendingDelegationSave() {
        pendingDelegationDebounce?.cancel()
        pendingDelegationDebounce = nil
        guard let pending = pendingDelegationPayload else { return }
        pendingDelegationPayload = nil
        persistDelegation(deviceId: pending.deviceId, spec: pending.spec)
    }

    @MainActor
    private func persistDelegation(deviceId: String, spec: DelegationSettingsSpec) {
        delegationSaveSeq += 1
        let seq = delegationSaveSeq
        delegationError = nil
        isSavingDelegation = true
        let fallback = confirmedDelegation

        Task {
            do {
                let saved = try await store.saveDelegationSettings(deviceId: deviceId, settings: spec)
                guard seq == delegationSaveSeq else { return }
                isSavingDelegation = false
                if selectedDeviceId == deviceId {
                    applyDelegationSpec(saved)
                }
            } catch {
                guard seq == delegationSaveSeq else { return }
                isSavingDelegation = false
                if selectedDeviceId == deviceId {
                    applyDelegationSpec(fallback)
                    delegationError = error.localizedDescription
                }
            }
        }
    }
}

// MARK: - 5. Lever Cloud 与自建中继

struct MobileCloudEntitlements: Codable, Sendable, Equatable {
    let plan: String?
    let status: String?
    let planSource: String?
    let monthlyRelayBytes: Int64?
    let relayUnmetered: Bool?
    let usedBytesIn: Int64?
    let usedBytesOut: Int64?
    let maxDevices: Int?
    let maxOnlineHosts: Int?
    let referralProUntil: String?
    let checkoutEnabled: Bool?
    let maxCheckoutEnabled: Bool?
    let portalEnabled: Bool?

    var isUnmetered: Bool {
        if relayUnmetered == true { return true }
        if let cap = monthlyRelayBytes, cap <= 0, let p = plan, !p.isEmpty { return true }
        return false
    }

    var isQuotaExceeded: Bool {
        guard !isUnmetered, let cap = monthlyRelayBytes, cap > 0 else { return false }
        let used = max(0, (usedBytesIn ?? 0) + (usedBytesOut ?? 0))
        return used >= cap
    }
}

struct MobileCloudReferralItem: Codable, Sendable, Identifiable, Equatable {
    let id: String
    let refereeEmail: String
    let status: String
    let rewardDays: Int
    let rewardType: String?
    let creditCents: Int?
    let createdAt: String?
    let activatedAt: String?
    let rewardedAt: String?
}

struct MobileCloudReferredByInfo: Codable, Sendable, Equatable {
    let code: String
    let referrerEmail: String
    let status: String
    let rewardDays: Int
    let createdAt: String?
    let rewardedAt: String?
}

struct MobileCloudReferralSummary: Codable, Sendable, Equatable {
    let code: String
    let inviteUrl: String
    let rewardDays: Int
    let maxYearlyRewards: Int?
    let claimWindowDays: Int?
    let activateWindowDays: Int?
    let rewardedCount: Int
    let pendingCount: Int
    let totalRewardDays: Int
    let totalCreditCents: Int?
    let yearlyRewardedCount: Int?
    let remainingYearlyRewards: Int?
    let canClaim: Bool
    let claimDeadline: String?
    let referredBy: MobileCloudReferredByInfo?
    let items: [MobileCloudReferralItem]
}

struct MobileCloudReferralClaimResult: Codable, Sendable, Equatable {
    let ok: Bool
    let rewarded: Bool
    let referral: MobileCloudReferralSummary?
    let entitlements: MobileCloudEntitlements?
}

struct MobileCloudDevice: Codable, Sendable, Identifiable, Equatable {
    let id: String
    let name: String
    let platform: String
    let role: String
    let publicKey: String?
    let safetyCode: String?
    let createdAt: String?
    let isRoot: Bool
    let online: Bool
    let relayNodeId: String?
    let relayRegion: String?
    let revokedAt: String?
    let verifiedEndorsed: Bool?
    let current: Bool?

    var relayDisplayLabel: String? {
        if let id = relayNodeId?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            return id
        }
        if let region = relayRegion?.trimmingCharacters(in: .whitespacesAndNewlines), !region.isEmpty {
            return region
        }
        return nil
    }

    var isWebPlatform: Bool {
        let p = platform.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return p == "web" || p == "web_ephemeral"
    }

    var resolvedSafetyCode: String {
        if let code = safetyCode?.trimmingCharacters(in: .whitespacesAndNewlines), !code.isEmpty {
            return code
        }
        return CloudAccountProfileHelper.deviceSafetyCode(deviceId: id, publicKeyBase64: publicKey)
    }

    var platformSymbolName: String {
        let p = platform.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        switch p {
        case "web", "web_ephemeral": return "globe"
        case "ios", "android": return "iphone"
        default: return "laptopcomputer"
        }
    }

    var kindLabel: String {
        let p = platform.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        switch p {
        case "web", "web_ephemeral": return L("浏览器会话", "Browser session")
        case "ios": return L("iOS 原生客户端", "iOS app")
        case "android": return L("Android 原生客户端", "Android app")
        default: return L("桌面客户端", "Desktop app")
        }
    }
}

struct MobileCloudAuthProvider: Codable, Sendable, Identifiable, Equatable {
    let id: String
    let name: String
    let webFlow: Bool
    let nativeIos: Bool?
}

struct MobileCloudAuthProvidersResponse: Codable, Sendable, Equatable {
    let emailOtp: Bool
    let oauth: [MobileCloudAuthProvider]
}

struct MobileCloudAuthIdentity: Codable, Sendable, Identifiable, Equatable {
    let provider: String
    let email: String?
    let createdAt: String?

    var id: String { "\(provider)-\(email ?? "")" }
}

private struct MobileCloudOAuthStartResponse: Decodable {
    let loginId: String
    let provider: String
    let authUrl: String
}

struct MobileCloudAvatar: Codable, Sendable, Equatable {
    let kind: String
    let color: String?
    let value: String?
}

struct MobileCloudSession: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let deviceId: String?
    let deviceName: String?
    let devicePlatform: String?
    let deviceRole: String?
    let userAgent: String?
    let accessExpiresAt: String?
    let refreshExpiresAt: String?
    let ephemeral: Bool?
    let maxExpiresAt: String?
    let createdAt: String?
    let current: Bool
}

struct MobileCloudStatus: Codable, Sendable, Equatable {
    let enabled: Bool
    let signedIn: Bool
    let sessionExpired: Bool?
    let cached: Bool?
    let error: String?
    let controlPlaneUrl: String?
    let email: String?
    let displayName: String?
    let avatar: MobileCloudAvatar?
    let createdAt: String?
    let accountId: String?
    let deviceId: String?
    let registered: Bool
    let isRoot: Bool
    let endorsed: Bool
    let freshPrimaryAuth: Bool?
    let ephemeral: Bool?
    let entitlements: MobileCloudEntitlements?
    let devices: [MobileCloudDevice]?
    let identities: [MobileCloudAuthIdentity]?
    let sessions: [MobileCloudSession]?
}

enum CloudAccountProfileHelper {
    static let paletteKeys: [String] = [
        "default", "slate", "blue", "green", "amber", "clay", "violet",
        "gradient-coast", "gradient-prism", "gradient-jade",
    ]

    static let curatedEmojis: [String] = [
        "🦊", "🐙", "⚡", "🧭", "🪐", "🌿", "🛠️", "🎯", "🚀", "✨", "🧠", "☕",
    ]

    static func isPrivateRelayEmail(_ email: String?) -> Bool {
        let lower = (email ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return lower.hasSuffix("@privaterelay.appleid.com") || lower.hasSuffix("@users.noreply.github.com")
    }

    static func hasCustomDisplayName(_ displayName: String?) -> Bool {
        !(displayName ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    static func resolvedDisplayName(displayName: String?, email: String?) -> String {
        let trimmed = (displayName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        let cleanEmail = (email ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if !cleanEmail.isEmpty && !isPrivateRelayEmail(cleanEmail) {
            if let at = cleanEmail.firstIndex(of: "@"), at > cleanEmail.startIndex {
                return String(cleanEmail[..<at])
            }
            return cleanEmail
        }
        return L("Lever 用户", "Lever User")
    }

    static func resolvedInitial(displayName: String?, email: String?) -> String {
        let trimmed = (displayName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if let first = trimmed.first { return String(first).uppercased() }
        let cleanEmail = (email ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if !cleanEmail.isEmpty && !isPrivateRelayEmail(cleanEmail), let first = cleanEmail.first {
            return String(first).uppercased()
        }
        return "L"
    }

    static func formatPlatform(_ raw: String?) -> String {
        switch (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "darwin", "macos": return "macOS"
        case "windows": return "Windows"
        case "linux": return "Linux"
        case "ios": return "iOS"
        case "android": return "Android"
        case "web", "web_ephemeral": return "Web"
        default: return (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        }
    }

    /// Derives the 8-character human-verifiable safety code ("XXXX · XXXX") bound
    /// to a device's ID and 32-byte Ed25519 public key. Wire-identical to Go
    /// `cloudclient.DeviceSafetyCode` and TypeScript `deviceSafetyCode`.
    static func deviceSafetyCode(deviceId: String, publicKeyBase64: String?) -> String {
        let id = deviceId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty,
              let rawB64 = publicKeyBase64?.trimmingCharacters(in: .whitespacesAndNewlines),
              !rawB64.isEmpty,
              let pub = Data(base64Encoded: rawB64),
              pub.count == 32 else {
            return ""
        }
        var input = Data("lever-safety-code-v1\n\(id)\n".utf8)
        input.append(pub)
        let digest = Array(SHA256.hash(data: input))
        guard digest.count >= 4 else { return "" }
        return String(format: "%02X%02X · %02X%02X", digest[0], digest[1], digest[2], digest[3])
    }

    static func formatSessionLabel(_ session: MobileCloudSession) -> String {
        let name = (session.deviceName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let plat = formatPlatform(session.devicePlatform)
        if !name.isEmpty && !plat.isEmpty { return "\(name) · \(plat)" }
        if !name.isEmpty { return name }
        let ua = (session.userAgent ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if ua.hasPrefix("Lever-Desktop") { return "Lever Desktop" }
        if ua.hasPrefix("Lever-Mobile") { return "Lever Mobile" }
        if ua.hasPrefix("Lever-Client") || ua.hasPrefix("Go-http-client") { return "Lever Client" }
        if ua.localizedCaseInsensitiveContains("Chrome") { return "Chrome" }
        if ua.localizedCaseInsensitiveContains("Safari") { return "Safari" }
        if ua.localizedCaseInsensitiveContains("Firefox") { return "Firefox" }
        return ua.isEmpty ? L("Lever 客户端", "Lever Client") : String(ua.prefix(40))
    }

    static func isReauthRequired(_ message: String) -> Bool {
        let lower = message.lowercased()
        return lower.contains("reauth_required") || lower.contains("recent sign-in verification")
    }

    @ViewBuilder
    static func swatchFill(for colorKey: String?) -> some View {
        switch (colorKey ?? "default").lowercased() {
        case "slate":
            Color(red: 0.28, green: 0.33, blue: 0.41)
        case "blue":
            Color(red: 0.15, green: 0.39, blue: 0.92)
        case "green":
            Color(red: 0.08, green: 0.50, blue: 0.24)
        case "amber":
            Color(red: 0.85, green: 0.47, blue: 0.02)
        case "clay":
            Color(red: 0.76, green: 0.25, blue: 0.05)
        case "violet":
            Color(red: 0.49, green: 0.23, blue: 0.93)
        case "gradient-coast":
            LinearGradient(
                colors: [Color(red: 0.01, green: 0.52, blue: 0.78), Color(red: 0.05, green: 0.58, blue: 0.53)],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
        case "gradient-prism":
            LinearGradient(
                colors: [Color(red: 0.31, green: 0.27, blue: 0.90), Color(red: 0.86, green: 0.15, blue: 0.47)],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
        case "gradient-jade":
            LinearGradient(
                colors: [Color(red: 0.02, green: 0.59, blue: 0.41), Color(red: 0.15, green: 0.39, blue: 0.92)],
                startPoint: .topLeading,
                endPoint: .bottomTrailing
            )
        default:
            LeverTheme.inkPrimary
        }
    }

    static func swatchForeground(for colorKey: String?) -> Color {
        let key = (colorKey ?? "default").lowercased()
        return (key.isEmpty || key == "default") ? LeverTheme.surface : .white
    }
}

struct CloudAccountAvatarView: View {
    let displayName: String?
    let email: String?
    let avatar: MobileCloudAvatar?
    var size: CGFloat = 48
    var statusColor: Color? = nil
    var showEditBadge: Bool = false

    private var isEmoji: Bool {
        avatar?.kind == "emoji" && !(avatar?.value?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
    }

    private var glyph: String {
        if isEmoji, let v = avatar?.value?.trimmingCharacters(in: .whitespacesAndNewlines) {
            return v
        }
        return CloudAccountProfileHelper.resolvedInitial(displayName: displayName, email: email)
    }

    var body: some View {
        ZStack(alignment: .bottomTrailing) {
            Circle()
                .fill(.clear)
                .frame(width: size, height: size)
                .background(
                    CloudAccountProfileHelper.swatchFill(for: avatar?.color)
                        .clipShape(Circle())
                )
                .overlay {
                    Text(glyph)
                        .font(.system(size: isEmoji ? size * 0.48 : size * 0.39, weight: .semibold))
                        .foregroundStyle(CloudAccountProfileHelper.swatchForeground(for: avatar?.color))
                }

            if showEditBadge {
                Circle()
                    .fill(LeverTheme.inkPrimary)
                    .frame(width: 20, height: 20)
                    .overlay {
                        Image(systemName: "pencil")
                            .font(.system(size: 10, weight: .bold))
                            .foregroundStyle(LeverTheme.surface)
                    }
                    .overlay(
                        Circle()
                            .strokeBorder(LeverTheme.surface, lineWidth: 2)
                    )
                    .offset(x: 2, y: 2)
            } else if let statusColor {
                Circle()
                    .fill(statusColor)
                    .frame(width: 13, height: 13)
                    .overlay(
                        Circle()
                            .strokeBorder(LeverTheme.surface, lineWidth: 2.5)
                    )
                    .offset(x: 1, y: 1)
            }
        }
    }
}

struct MobileRelayConfigStatus: Codable, Sendable, Equatable {
    let enabled: Bool
    let endpoint: String?
    let quicPort: Int?
    let tlsPin: String?
    let hasSecret: Bool
    let deviceId: String?
}

private struct MobileCloudVerifyResponse: Decodable {
    let registered: Bool?
    let isRoot: Bool?
    let endorsed: Bool?
}

private struct MobileCloudInviteStartResponse: Decodable {
    let inviteId: String
    let qrLink: String
    let expiresAt: String?
}

private struct MobileCloudInvitePollResponse: Decodable {
    let status: String
    let device: MobileCloudInviteDevice?
}

private struct MobileCloudInviteDevice: Decodable {
    let name: String?
}

private struct MobileCloudSyncResponse: Decodable {
    let syncedHosts: Int?
}

private struct CloudTactileButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .scaleEffect(configuration.isPressed ? 0.975 : 1.0)
            .opacity(configuration.isPressed ? 0.92 : 1.0)
            .animation(.easeOut(duration: 0.14), value: configuration.isPressed)
    }
}

struct CloudRelaySettingsView: View {
    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var colorScheme
    @Bindable var store: LeverStore
    var dismissOnPair: Bool = false

    private enum CloudFormField: Hashable {
        case email
        case otp
    }

    @FocusState private var focusedField: CloudFormField?

    @State private var cloudStatus: MobileCloudStatus?
    @State private var relayStatus: MobileRelayConfigStatus?
    @State private var referralSummary: MobileCloudReferralSummary?
    @State private var referralClaimInput = ""
    @State private var isClaimingReferral = false
    @State private var isLoading = false
    @State private var isLoadingSecurity = false
    @State private var showLoginSecuritySheet = false
    @State private var isBusy = false
    @State private var bannerMessage: String?
    @State private var errorMessage: String?

    // Cloud OTP & OAuth form
    @State private var emailInput = ""
    @State private var codeInput = ""
    @State private var otpSent = false
    @State private var otpResendCooldown = 0
    @State private var controlPlaneInput = ""
    @State private var authProviders: [MobileCloudAuthProvider] = []
    @State private var activeOAuthProvider: String? = nil

    // Sheets, confirmations & QR flows
    @State private var showRelaySheet = false
    @State private var showControlPlaneSheet = false
    @State private var showResetRootConfirm = false
    @State private var showDeleteSheet = false
    @State private var deleteEmailInput = ""
    @State private var showEditProfileSheet = false
    @State private var profileNameInput = ""
    @State private var profileAvatarKind = "monogram"
    @State private var profileAvatarColor = "default"
    @State private var profileAvatarEmoji = "🦊"
    @State private var showChangeEmailSheet = false
    @State private var changeEmailInput = ""
    @State private var changeEmailCodeInput = ""
    @State private var changeEmailStep = 0 // 0: email, 1: otp
    @State private var showReauthSheet = false
    @State private var reauthCodeSent = false
    @State private var reauthTargetEmail = ""
    @State private var reauthCodeInput = ""
    @State private var pendingReauthRetry: (@MainActor () async -> Void)? = nil
    @State private var pendingRevokeDevice: MobileCloudDevice? = nil
    @State private var pendingUnlinkIdentity: MobileCloudAuthIdentity? = nil
    @State private var showWebQRScanner = false
    @State private var showInviteJoinScanner = false
    @State private var showInviteQRSheet = false
    @State private var activeInviteID: String?
    @State private var activeInviteQRLink: String = ""
    @State private var activeInviteExpired = false
    @State private var pendingWebQRLink: String?
    @State private var pendingWebQRName: String = ""
    @State private var pendingWebQRIsWeb: Bool = true
    @State private var pendingEndorseWebDevice: MobileCloudDevice? = nil

    // Standalone blind relay form
    @State private var relayEnabled = false
    @State private var relayEndpoint = ""
    @State private var relayQuicPort = ""
    @State private var relaySecret = ""
    @State private var relayTlsPin = ""
    @State private var relayFormLoaded = false

    private var effectiveCloudStatus: MobileCloudStatus? {
        cloudStatus ?? store.cloudStatus
    }

    private var activeCloudDevices: [MobileCloudDevice] {
        (effectiveCloudStatus?.devices ?? []).filter { ($0.revokedAt ?? "").isEmpty }
    }

    private var availableIOSProviders: [MobileCloudAuthProvider] {
        let filtered = authProviders.filter { provider in
            if provider.id == "apple" {
                return (provider.nativeIos == true) || provider.webFlow
            }
            return provider.webFlow
        }
        // Place Sign in with Apple first on iOS to follow Apple HIG / Guideline 4.8.
        return filtered.sorted { a, b in
            let rank: (String) -> Int = { id in
                switch id {
                case "apple": return 0
                case "google": return 1
                case "github": return 2
                default: return 3
                }
            }
            return rank(a.id) < rank(b.id)
        }
    }

    private var linkedIdentities: [MobileCloudAuthIdentity] {
        effectiveCloudStatus?.identities ?? []
    }

    private var linkableProviders: [MobileCloudAuthProvider] {
        let linked = Set(linkedIdentities.map(\.provider))
        return availableIOSProviders.filter { !linked.contains($0.id) }
    }

    private var trimmedEmail: String {
        emailInput.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var normalizedOTPCode: String {
        String(codeInput.filter(\.isNumber).prefix(6))
    }

    private var canSendOTP: Bool {
        !isBusy && !trimmedEmail.isEmpty && trimmedEmail.contains("@")
    }

    private var canVerifyOTP: Bool {
        !isBusy && normalizedOTPCode.count == 6
    }

    private var canSaveEnabledRelay: Bool {
        !relayEndpoint.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && (!relaySecret.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || relayStatus?.hasSecret == true)
    }

    private var shouldShowRelaySaveButton: Bool {
        relayEnabled || (relayStatus?.enabled == true && !relayEnabled)
    }

    private var isStandaloneRelayActive: Bool {
        relayStatus?.enabled == true
    }

    private var cardShadowColor: Color {
        colorScheme == .dark ? .clear : Color.black.opacity(0.05)
    }

    var body: some View {
        ScrollView {
            VStack(spacing: 14) {
                if let banner = bannerMessage, !banner.isEmpty {
                    feedbackBanner(text: banner, isError: false) {
                        bannerMessage = nil
                    }
                }

                if let err = errorMessage, !err.isEmpty {
                    feedbackBanner(text: err, isError: true) {
                        errorMessage = nil
                    }
                }

                if effectiveCloudStatus?.signedIn == true {
                    if effectiveCloudStatus?.sessionExpired == true {
                        HStack(alignment: .top, spacing: 10) {
                            Image(systemName: "exclamationmark.triangle.fill")
                                .font(.system(size: 14))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .padding(.top, 1)
                            VStack(alignment: .leading, spacing: 4) {
                                Text(L("云端登录态已过期", "Cloud Session Expired"))
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("请退出并重新登录，以恢复跨网远程连接与设备同步。", "Sign out and sign in again to restore remote relay access and device sync."))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            Spacer(minLength: 4)
                        }
                        .padding(12)
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(LeverTheme.approvalAmber.opacity(0.45), lineWidth: 0.75)
                        )
                    }
                    signedInContent
                } else if effectiveCloudStatus == nil && isLoading {
                    VStack(spacing: 10) {
                        ProgressView()
                            .tint(LeverTheme.inkSecondary)
                        Text(L("正在加载账号状态…", "Loading account…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 48)
                } else {
                    signedOutContent
                }
            }
            .padding(.horizontal, 18)
            .padding(.top, 8)
            .padding(.bottom, 32)
        }
        .scrollDismissesKeyboard(.interactively)
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            LiquidGlassNavHeader(
                title: "Lever Cloud",
                backSystemImage: dismissOnPair ? "xmark" : "chevron.left",
                onBack: { dismiss() }
            ) {
                if effectiveCloudStatus?.signedIn == true {
                    LiquidGlassIconButton(
                        systemImage: "pencil",
                        accessibilityLabel: L("编辑昵称与头像", "Edit Nickname & Avatar"),
                        size: 38,
                        iconSize: 15
                    ) {
                        openEditProfileSheet()
                    }
                } else {
                    LiquidGlassIconButton(
                        systemImage: "slider.horizontal.3",
                        accessibilityLabel: L("自定义控制面地址", "Custom Control Plane URL"),
                        size: 38,
                        iconSize: 15
                    ) {
                        showControlPlaneSheet = true
                    }
                }
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .task {
            await loadAll()
        }
        .task(id: otpResendCooldown > 0) {
            guard otpResendCooldown > 0 else { return }
            while otpResendCooldown > 0 && !Task.isCancelled {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                guard !Task.isCancelled else { break }
                if otpResendCooldown > 0 {
                    otpResendCooldown -= 1
                }
            }
        }
        .sheet(isPresented: $showRelaySheet) {
            standaloneRelaySheet
        }
        .onChange(of: showRelaySheet) { _, isPresented in
            if isPresented, let rs = relayStatus {
                relayEnabled = rs.enabled
                relayEndpoint = rs.endpoint ?? ""
                relayQuicPort = (rs.quicPort ?? 0) > 0 ? String(rs.quicPort ?? 0) : ""
                relayTlsPin = rs.tlsPin ?? ""
                relaySecret = ""
            }
        }
        .sheet(isPresented: $showControlPlaneSheet) {
            controlPlaneSheet
        }
        .sheet(isPresented: $showLoginSecuritySheet) {
            loginSecuritySheet
        }
        .onChange(of: showLoginSecuritySheet) { _, presented in
            if presented {
                Task { await loadSecurityDetails() }
            }
        }
        .alert(L("重置设备信任并设为新根设备？", "Reset Device Trust?"), isPresented: $showResetRootConfirm) {
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("确认重置并接管", "Reset & Take Over"), role: .destructive) {
                Task { await resetRootDevice() }
            }
        } message: {
            Text(L(
                "若所有旧设备已丢失，此操作将吊销账号下全部旧设备与会话并立即断开旧中继，仅保留本机作为新根设备。账号与订阅不受影响。",
                "Revokes all previous devices and sessions, disconnects old relays, and sets this device as the new root. Your account and subscription are unaffected."
            ))
        }
        .alert(
            L("吊销此设备？", "Revoke Device?"),
            isPresented: Binding(
                get: { pendingRevokeDevice != nil },
                set: { if !$0 { pendingRevokeDevice = nil } }
            )
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { pendingRevokeDevice = nil }
            Button(L("确认吊销", "Revoke"), role: .destructive) {
                if let dev = pendingRevokeDevice {
                    pendingRevokeDevice = nil
                    Task { await revokeDevice(dev.id) }
                }
            }
        } message: {
            let name = pendingRevokeDevice?.name.isEmpty == false
                ? pendingRevokeDevice!.name
                : String((pendingRevokeDevice?.id ?? "").prefix(8))
            Text(L(
                "将立即断开「\(name)」的云中继会话并吊销其端到端背书。",
                "Immediately disconnects \"\(name)\" from cloud relays and revokes its E2EE endorsement."
            ))
        }
        .alert(
            L("解绑登录方式？", "Unlink Sign-In Method?"),
            isPresented: Binding(
                get: { pendingUnlinkIdentity != nil },
                set: { if !$0 { pendingUnlinkIdentity = nil } }
            )
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { pendingUnlinkIdentity = nil }
            Button(L("确认解绑", "Unlink"), role: .destructive) {
                if let identity = pendingUnlinkIdentity {
                    pendingUnlinkIdentity = nil
                    Task { await unlinkIdentity(identity.provider) }
                }
            }
        } message: {
            let label = Self.providerDisplayName(pendingUnlinkIdentity?.provider ?? "")
            Text(L(
                "解绑后将无法通过 \(label) 登录此 Lever Cloud 账号，可随时重新关联。",
                "You will no longer be able to sign in with \(label). You can re-link it anytime."
            ))
        }
        .sheet(isPresented: $showInviteJoinScanner) {
            QRScannerSheet(
                title: L("扫码加入已有账号", "Scan Invite QR"),
                hint: L("对准已登录电脑或手机上「生成添加二维码」显示的二维码", "Align the device invite QR code shown on your signed-in Lever device"),
                validator: { Self.isCloudInviteLink($0) }
            ) { scanned in
                showInviteJoinScanner = false
                Task { await joinCloudInvite(scanned) }
            }
        }
        .sheet(isPresented: $showInviteQRSheet, onDismiss: {
            Task { await cancelActiveInvite() }
        }) {
            NavigationStack {
                VStack(spacing: 18) {
                    Text(L("用新手机上的 Lever 扫描此二维码，一步完成账号登录与端到端背书。保持此页面打开直至完成。", "Scan this QR code with Lever on your new device to sign in and endorse in one step. Keep this screen open until finished."))
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 20)

                    if activeInviteExpired {
                        VStack(spacing: 12) {
                            Text(L("二维码已过期，请重新生成", "QR code expired"))
                                .font(.system(size: 14))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Button(L("重新生成", "Regenerate")) {
                                Task { await startInviteSession() }
                            }
                            .buttonStyle(.borderedProminent)
                        }
                        .frame(height: 220)
                    } else if let qrImg = Self.generateQRImage(from: activeInviteQRLink) {
                        Image(uiImage: qrImg)
                            .interpolation(.none)
                            .resizable()
                            .scaledToFit()
                            .frame(width: 210, height: 210)
                            .padding(14)
                            .background(Color.white)
                            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 16, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                    } else {
                        ProgressView()
                            .frame(height: 220)
                    }

                    if !activeInviteQRLink.isEmpty && !activeInviteExpired {
                        HStack(spacing: 12) {
                            ProgressView().scaleEffect(0.8)
                            Text(L("等待新设备扫码加入（5 分钟内有效）…", "Waiting for new device (valid 5 min)…"))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }

                        Button {
                            UIPasteboard.general.string = activeInviteQRLink
                            Haptics.success()
                            bannerMessage = L("已复制设备邀请链接", "Invite link copied")
                        } label: {
                            Label(L("复制邀请链接", "Copy Invite Link"), systemImage: "doc.on.doc")
                        }
                        .buttonStyle(.bordered)
                    }

                    Spacer()
                }
                .padding(.top, 24)
                .background(LeverTheme.canvas.ignoresSafeArea())
                .navigationTitle(L("扫码添加新设备", "Add New Device"))
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button(L("关闭", "Close")) { showInviteQRSheet = false }
                    }
                }
                .task(id: activeInviteID) {
                    await pollActiveInviteLoop()
                }
            }
        }
        .sheet(isPresented: $showWebQRScanner) {
            QRScannerSheet(
                title: L("扫码批准登录", "Approve Device / Web Login"),
                hint: L("对准新电脑或网页版 Lever 显示的登录二维码", "Align the login QR code shown on a new Lever Desktop or Web"),
                validator: { Self.parseWebQR($0) != nil }
            ) { scanned in
                showWebQRScanner = false
                if let parsed = Self.parseWebQR(scanned) {
                    pendingWebQRLink = scanned
                    pendingWebQRName = parsed.name
                    pendingWebQRIsWeb = parsed.isWeb
                } else {
                    errorMessage = L("未识别到有效的扫码登录二维码", "Invalid login QR code")
                }
            }
        }
        .alert(
            pendingWebQRIsWeb
                ? L("批准网页登录？", "Approve Web Login?")
                : L("批准新设备登录并背书？", "Approve New Device Login?"),
            isPresented: Binding(
                get: { pendingWebQRLink != nil },
                set: { if !$0 { pendingWebQRLink = nil } }
            )
        ) {
            if pendingWebQRIsWeb {
                Button(L("临时登录（7 天有效）", "Temporary (7 days)")) {
                    if let link = pendingWebQRLink {
                        let name = pendingWebQRName
                        pendingWebQRLink = nil
                        Task { await approveWebQR(link, deviceName: name, isWeb: true, persistent: false) }
                    }
                }
                Button(L("长期登录（本人电脑）", "Keep Signed In (My Computer)")) {
                    if let link = pendingWebQRLink {
                        let name = pendingWebQRName
                        pendingWebQRLink = nil
                        Task { await approveWebQR(link, deviceName: name, isWeb: true, persistent: true) }
                    }
                }
            } else {
                Button(L("批准并背书", "Approve & Endorse")) {
                    if let link = pendingWebQRLink {
                        let name = pendingWebQRName
                        pendingWebQRLink = nil
                        Task { await approveWebQR(link, deviceName: name, isWeb: false, persistent: true) }
                    }
                }
            }
            Button(L("取消", "Cancel"), role: .cancel) { pendingWebQRLink = nil }
        } message: {
            Text(
                pendingWebQRIsWeb
                    ? L(
                        "为「\(pendingWebQRName)」选择登录期限：借用或公共电脑请选「临时登录（7 天）」；本人常用电脑可选「长期登录」，随时可在云端设备列表中撤销。",
                        "Choose access duration for \"\(pendingWebQRName)\": use Temporary (7 days) on shared computers, or Keep Signed In on your own computer. Revocable anytime from Cloud Devices."
                    )
                    : L(
                        "将允许「\(pendingWebQRName)」登录你的 Lever Cloud 账号并自动签发端到端背书。",
                        "Signs \"\(pendingWebQRName)\" into your Lever Cloud account with E2EE endorsement."
                    )
            )
        }
        .alert(
            L("背书网页浏览器？", "Endorse Web Browser?"),
            isPresented: Binding(
                get: { pendingEndorseWebDevice != nil },
                set: { if !$0 { pendingEndorseWebDevice = nil } }
            )
        ) {
            Button(L("临时背书（7 天有效）", "Temporary (7 days)")) {
                if let dev = pendingEndorseWebDevice {
                    pendingEndorseWebDevice = nil
                    Task { await endorseDevice(dev.id, persistent: false, isWeb: true) }
                }
            }
            Button(L("长期背书（本人电脑）", "Keep Signed In (My Computer)")) {
                if let dev = pendingEndorseWebDevice {
                    pendingEndorseWebDevice = nil
                    Task { await endorseDevice(dev.id, persistent: true, isWeb: true) }
                }
            }
            Button(L("取消", "Cancel"), role: .cancel) { pendingEndorseWebDevice = nil }
        } message: {
            Text(
                L(
                    "为「\(pendingEndorseWebDevice?.name ?? "Web Browser")」选择背书期限，期间随时可在设备列表中撤销。",
                    "Choose endorsement duration for \"\(pendingEndorseWebDevice?.name ?? "Web Browser")\". You can revoke it anytime."
                )
            )
        }
        .sheet(isPresented: $showEditProfileSheet) {
            editProfileSheet
        }
        .sheet(isPresented: $showChangeEmailSheet) {
            changeEmailSheet
        }
        .sheet(isPresented: $showReauthSheet) {
            reauthSheet
        }
        .sheet(isPresented: $showDeleteSheet) {
            deleteAccountSheet
        }
    }

    // MARK: - Signed-Out View (Proposal B: Focused Auth Card + Clean Utility List)

    @ViewBuilder
    private var signedOutContent: some View {
        // Compact Brand Hero Row
        HStack(spacing: 13) {
            LeverBrandMark(size: 46)

            VStack(alignment: .leading, spacing: 3) {
                Text(L("登录 Lever Cloud", "Sign in to Lever Cloud"))
                    .font(.system(size: 20, weight: .bold))
                    .tracking(-0.3)
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(L("跨网端到端直连名下电脑与加密推送", "Zero-QR E2EE discovery & encrypted push"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(2)
            }

            Spacer(minLength: 0)
        }
        .padding(.horizontal, 2)
        .padding(.top, 4)
        .padding(.bottom, 4)

        // Focused Main Auth Card
        VStack(spacing: 0) {
            if !availableIOSProviders.isEmpty {
                VStack(spacing: 10) {
                    ForEach(availableIOSProviders) { provider in
                        oauthButton(for: provider)
                    }
                }

                HStack(spacing: 12) {
                    Rectangle()
                        .fill(LeverTheme.hairlineStrong)
                        .frame(height: 0.5)
                    Text(L("或使用邮箱验证码", "Or continue with email"))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .fixedSize()
                    Rectangle()
                        .fill(LeverTheme.hairlineStrong)
                        .frame(height: 0.5)
                }
                .padding(.vertical, 14)
            }

            emailOrOTPSection
        }
        .padding(16)
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 22, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 22, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
        .shadow(color: cardShadowColor, radius: 12, x: 0, y: 4)

        // Secondary Utility Card (Scan QR to Join + Standalone Blind Relay)
        VStack(spacing: 0) {
            utilityRow(
                icon: "qrcode.viewfinder",
                title: L("扫码加入已有账号", "Scan QR to Join Account"),
                subtitle: L("一步登录并自动完成端到端背书", "Sign in & endorse in one scan"),
                statusText: nil,
                statusActive: false
            ) {
                Haptics.light()
                showInviteJoinScanner = true
            }
            .disabled(isBusy)

            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)
                .padding(.leading, 60)
                .padding(.trailing, 14)

            utilityRow(
                icon: "server.rack",
                title: L("自建中继", "Self-hosted Relay"),
                subtitle: L("无需账号 · 自建 lever-relay", "Accountless self-hosted lever-relay"),
                statusText: isStandaloneRelayActive ? L("已启用", "On") : L("未启用", "Off"),
                statusActive: isStandaloneRelayActive
            ) {
                Haptics.light()
                showRelaySheet = true
            }
        }
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 18, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
        .shadow(color: cardShadowColor, radius: 10, x: 0, y: 3)

        // Bottom Trust & Control Plane Footer
        HStack(spacing: 8) {
            HStack(spacing: 4) {
                Image(systemName: "checkmark.shield")
                    .font(.system(size: 11.5, weight: .medium))
                Text(L("零知识端到端加密", "Zero-knowledge E2EE"))
                    .font(.system(size: 11.5))
            }
            .foregroundStyle(LeverTheme.inkTertiary)

            Text("·")
                .font(.system(size: 11.5))
                .foregroundStyle(LeverTheme.inkTertiary)

            Button {
                Haptics.light()
                showControlPlaneSheet = true
            } label: {
                Text(L("控制面地址", "Control Plane"))
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 4)
                    .padding(.vertical, 3)
            }
            .buttonStyle(.plain)
        }
        .padding(.top, 10)
    }

    @ViewBuilder
    private func oauthButton(for provider: MobileCloudAuthProvider) -> some View {
        let isApple = provider.id == "apple"
        let secondaryBg = colorScheme == .dark ? LeverTheme.surfaceInset : LeverTheme.surfaceElevated
        let secondaryBorder = colorScheme == .dark ? LeverTheme.hairlineStrong : LeverTheme.hairline

        Button {
            Haptics.light()
            Task { await performOAuth(provider: provider, intent: "login") }
        } label: {
            HStack(spacing: 9) {
                if activeOAuthProvider == provider.id {
                    ProgressView()
                        .controlSize(.small)
                        .tint(isApple ? LeverTheme.surface : LeverTheme.inkPrimary)
                } else {
                    OAuthProviderIconView(provider: provider.id, size: 18)
                }
                Text(Self.providerSignInTitle(provider))
                    .font(.system(size: 15, weight: .semibold))
            }
            .frame(maxWidth: .infinity)
            .frame(height: 48)
            .background(isApple ? LeverTheme.inkPrimary : secondaryBg)
            .foregroundStyle(isApple ? LeverTheme.surface : LeverTheme.inkPrimary)
            .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 13, style: .continuous)
                    .strokeBorder(isApple ? Color.clear : secondaryBorder, lineWidth: 0.75)
            )
        }
        .buttonStyle(CloudTactileButtonStyle())
        .disabled(isBusy)
    }

    @ViewBuilder
    private var emailOrOTPSection: some View {
        if otpSent {
            VStack(spacing: 12) {
                HStack(spacing: 8) {
                    HStack(spacing: 0) {
                        Text(L("验证码已发送至 ", "Code sent to "))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Text(trimmedEmail)
                            .fontWeight(.semibold)
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                    }
                    .font(.system(size: 12))

                    Spacer(minLength: 6)

                    Button {
                        Haptics.light()
                        withAnimation(.snappy(duration: 0.22)) {
                            otpSent = false
                            codeInput = ""
                            otpResendCooldown = 0
                        }
                        focusedField = .email
                    } label: {
                        Text(L("更换邮箱", "Change"))
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 3)
                    }
                    .buttonStyle(.plain)
                    .disabled(isBusy)
                }

                // 6-Box Segmented OTP Input backed by single `.oneTimeCode` TextField for native AutoFill & paste
                ZStack {
                    TextField("", text: $codeInput)
                        .keyboardType(.numberPad)
                        .textContentType(.oneTimeCode)
                        .focused($focusedField, equals: .otp)
                        .frame(width: 1, height: 1)
                        .opacity(0.01)
                        .onChange(of: codeInput) { _, newValue in
                            let filtered = String(newValue.filter(\.isNumber).prefix(6))
                            if filtered != newValue {
                                codeInput = filtered
                            }
                        }

                    HStack(spacing: 7) {
                        let chars = Array(normalizedOTPCode)
                        ForEach(0..<6, id: \.self) { idx in
                            let isActive = focusedField == .otp && (idx == min(chars.count, 5))
                            let digitText = idx < chars.count ? String(chars[idx]) : ""

                            Text(digitText)
                                .font(.system(size: 18, weight: .semibold, design: .monospaced))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(maxWidth: .infinity)
                                .frame(height: 44)
                                .background(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                                        .strokeBorder(
                                            isActive ? LeverTheme.inkPrimary : LeverTheme.hairline,
                                            lineWidth: isActive ? 1.5 : 0.75
                                        )
                                )
                        }
                    }
                    .contentShape(Rectangle())
                    .onTapGesture {
                        focusedField = .otp
                    }
                }

                HStack(spacing: 10) {
                    Button {
                        Task { await startCloudOTP() }
                    } label: {
                        Text(
                            otpResendCooldown > 0
                                ? L("\(otpResendCooldown)s 后可重发", "Resend in \(otpResendCooldown)s")
                                : L("重新发送验证码", "Resend code")
                        )
                        .font(.system(size: 12.5, weight: otpResendCooldown > 0 ? .regular : .medium))
                        .monospacedDigit()
                        .foregroundStyle(otpResendCooldown > 0 ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                    }
                    .buttonStyle(.plain)
                    .disabled(isBusy || otpResendCooldown > 0)

                    Spacer()

                    Button {
                        Haptics.light()
                        focusedField = nil
                        Task { await verifyCloudOTP() }
                    } label: {
                        HStack(spacing: 6) {
                            if isBusy && activeOAuthProvider == nil {
                                ProgressView()
                                    .controlSize(.mini)
                                    .tint(LeverTheme.surface)
                            }
                            Text(L("验证并登录", "Verify & Sign In"))
                                .font(.system(size: 13.5, weight: .semibold))
                        }
                        .padding(.horizontal, 16)
                        .frame(height: 38)
                        .background(canVerifyOTP ? LeverTheme.inkPrimary : LeverTheme.surfacePill)
                        .foregroundStyle(canVerifyOTP ? LeverTheme.surface : LeverTheme.inkTertiary)
                        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                    .buttonStyle(CloudTactileButtonStyle())
                    .disabled(!canVerifyOTP)
                }
            }
            .padding(13)
            .background(LeverTheme.surfaceInset)
            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
            .transition(.opacity.combined(with: .move(edge: .top)))
        } else {
            HStack(spacing: 8) {
                TextField(L("输入邮箱地址", "Email address"), text: $emailInput)
                    .keyboardType(.emailAddress)
                    .textContentType(.emailAddress)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .submitLabel(.send)
                    .focused($focusedField, equals: .email)
                    .font(.system(size: 14.5))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .onSubmit {
                        if canSendOTP {
                            Task { await startCloudOTP() }
                        }
                    }

                Button {
                    Haptics.light()
                    Task { await startCloudOTP() }
                } label: {
                    HStack(spacing: 5) {
                        if isBusy && activeOAuthProvider == nil {
                            ProgressView()
                                .controlSize(.mini)
                                .tint(canSendOTP ? LeverTheme.surface : LeverTheme.inkTertiary)
                        }
                        Text(L("发送验证码", "Send Code"))
                            .font(.system(size: 13, weight: .semibold))
                    }
                    .padding(.horizontal, 13)
                    .frame(height: 38)
                    .background(canSendOTP ? LeverTheme.inkPrimary : LeverTheme.surfacePill)
                    .foregroundStyle(canSendOTP ? LeverTheme.surface : LeverTheme.inkTertiary)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
                .buttonStyle(CloudTactileButtonStyle())
                .disabled(!canSendOTP)
            }
            .padding(.leading, 14)
            .padding(.trailing, 5)
            .frame(height: 48)
            .background(LeverTheme.surfaceInset)
            .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 13, style: .continuous)
                    .strokeBorder(
                        focusedField == .email ? LeverTheme.inkPrimary : LeverTheme.hairline,
                        lineWidth: focusedField == .email ? 1.5 : 0.5
                    )
            )
        }
    }

    @ViewBuilder
    private func utilityRow(
        icon: String,
        title: String,
        subtitle: String,
        statusText: String?,
        statusActive: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 12) {
                Image(systemName: icon)
                    .font(.system(size: 15.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .frame(width: 34, height: 34)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))

                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    Text(subtitle)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                }

                Spacer(minLength: 6)

                if let statusText {
                    Text(statusText)
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(statusActive ? LeverTheme.runningEmerald : LeverTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3.5)
                        .background(statusActive ? LeverTheme.runningEmeraldSoft : LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 13)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    // MARK: - Signed-In View (Crafted Cards + Official OAuth Icons)

    @ViewBuilder
    private var signedInContent: some View {
        // 1. Account Identity & Quota Hero Card
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 12) {
                Button {
                    Haptics.light()
                    openEditProfileSheet()
                } label: {
                    CloudAccountAvatarView(
                        displayName: cloudStatus?.displayName,
                        email: cloudStatus?.email,
                        avatar: cloudStatus?.avatar,
                        size: 52,
                        statusColor: nil,
                        showEditBadge: true
                    )
                }
                .buttonStyle(.plain)

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(CloudAccountProfileHelper.resolvedDisplayName(
                            displayName: cloudStatus?.displayName,
                            email: cloudStatus?.email
                        ))
                        .font(.system(size: 16.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)

                        if !CloudAccountProfileHelper.hasCustomDisplayName(cloudStatus?.displayName) {
                            miniTag(L("默认", "Default"))
                        }

                        if let plan = cloudStatus?.entitlements?.plan, !plan.isEmpty {
                            Text(plan.uppercased())
                                .font(.system(size: 10, weight: .bold))
                                .tracking(0.4)
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 7)
                                .padding(.vertical, 2)
                                .background(LeverTheme.surfacePill)
                                .clipShape(Capsule())
                        }

                        if cloudStatus?.entitlements?.planSource == "referral" {
                            miniTag(L("邀请获赠", "Referral"))
                        }
                    }

                    if let email = cloudStatus?.email, !email.isEmpty {
                        Text(email)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }

                    Text(cloudAccountHeroStatusText)
                        .font(.system(size: 11.5))
                        .foregroundStyle(cloudStatus?.endorsed == true ? LeverTheme.inkTertiary : LeverTheme.approvalAmber)
                        .fixedSize(horizontal: false, vertical: true)
                }

                Spacer(minLength: 0)
            }

            if CloudAccountProfileHelper.isPrivateRelayEmail(cloudStatus?.email) &&
                !CloudAccountProfileHelper.hasCustomDisplayName(cloudStatus?.displayName) {
                HStack(spacing: 10) {
                    Text(L("当前使用隐私中转邮箱，建议设置自定义昵称或绑定常用邮箱。", "Using a private relay email. Set a nickname or bind a regular email."))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer(minLength: 4)
                    Button {
                        Haptics.light()
                        openEditProfileSheet()
                    } label: {
                        Text(L("设昵称", "Set Name"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 9)
                            .padding(.vertical, 5)
                            .background(LeverTheme.surfacePill)
                            .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 11)
                .padding(.vertical, 9)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            }

            if let ent = cloudStatus?.entitlements {
                if ent.isUnmetered {
                    HStack {
                        Text(L("本月加密中继流量", "Monthly Encrypted Relay"))
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        let hostsText = (ent.maxOnlineHosts ?? 0) > 0
                            ? L(" · 最多 \(ent.maxOnlineHosts!) 台宿主机", " · Up to \(ent.maxOnlineHosts!) hosts")
                            : ""
                        Text(L("不限流量", "Unlimited") + hostsText)
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                } else if let cap = ent.monthlyRelayBytes, cap > 0 {
                    let used = max(0, (ent.usedBytesIn ?? 0) + (ent.usedBytesOut ?? 0))
                    let ratio = min(1.0, max(0.0, Double(used) / Double(cap)))

                    VStack(alignment: .leading, spacing: 6) {
                        HStack {
                            Text(L("本月加密中继流量", "Monthly Encrypted Relay"))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            Text("\(Self.formatBytes(used)) / \(Self.formatBytes(cap))")
                                .font(.system(size: 11.5, weight: .medium))
                                .monospacedDigit()
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }

                        GeometryReader { geo in
                            ZStack(alignment: .leading) {
                                Capsule()
                                    .fill(LeverTheme.surfaceInset)
                                Capsule()
                                    .fill(ratio >= 0.9 ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                                    .frame(width: max(ratio > 0 ? 6 : 0, geo.size.width * ratio))
                            }
                        }
                        .frame(height: 5)

                        if ent.isQuotaExceeded {
                            Text(L(
                                "本月 10 GiB 免费云端中继流量已用完：文字对话、审批与终端保底可用，已暂停跨网远程桌面中继（局域网/P2P 直连不受影响）。",
                                "Monthly 10 GiB Free relay allowance reached: chat, approvals, and terminals stay connected at fallback speed while cross-network TURN is paused (LAN/P2P direct unaffected)."
                            ))
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .fixedSize(horizontal: false, vertical: true)
                            .padding(.top, 2)
                        }
                    }
                }
            }

            // Quick Actions
            HStack(spacing: 8) {
                signedInQuickAction(
                    icon: "arrow.triangle.2.circlepath",
                    title: L("同步设备", "Sync"),
                    isLoading: isBusy && activeOAuthProvider == nil
                ) {
                    Task { await syncCloudHosts() }
                }

                if cloudStatus?.endorsed == true {
                    signedInQuickAction(
                        icon: "qrcode.viewfinder",
                        title: L("扫码批准", "Approve QR")
                    ) {
                        Haptics.light()
                        showWebQRScanner = true
                    }

                    signedInQuickAction(
                        icon: "qrcode",
                        title: L("添加设备", "Add Device")
                    ) {
                        Haptics.light()
                        Task { await openInviteQRSheet() }
                    }
                } else {
                    signedInQuickAction(
                        icon: "arrow.counterclockwise",
                        title: L("重置根设备", "Reset Root")
                    ) {
                        Haptics.light()
                        showResetRootConfirm = true
                    }
                }
            }
        }
        .padding(16)
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
        .shadow(color: cardShadowColor, radius: 12, x: 0, y: 4)

        // 2. Cloud Devices (High-Frequency Core Content)
        if !activeCloudDevices.isEmpty {
            VStack(alignment: .leading, spacing: 7) {
                sectionKicker(L("云端设备（\(activeCloudDevices.count)）", "Cloud Devices (\(activeCloudDevices.count))"))

                VStack(spacing: 0) {
                    ForEach(Array(activeCloudDevices.enumerated()), id: \.element.id) { idx, dev in
                        if idx > 0 {
                            insetRowDivider(leading: 54)
                        }
                        HStack(spacing: 11) {
                            Image(systemName: Self.devicePlatformIcon(dev.platform))
                                .font(.system(size: 14.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 30, height: 30)
                                .background(LeverTheme.surfaceInset)
                                .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))

                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 5) {
                                    Text(dev.name.isEmpty ? String(dev.id.prefix(8)) : dev.name)
                                        .font(.system(size: 14, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)

                                    if dev.current == true {
                                        miniTag(L("本机", "This"))
                                    }
                                    if dev.isRoot {
                                        miniTag(L("根设备", "Root"))
                                    }
                                }

                                let cloudDevMetaParts: [String] = {
                                    var parts = [dev.platform, dev.role]
                                    if dev.online, let relayLabel = dev.relayDisplayLabel {
                                        parts.append(relayLabel)
                                    }
                                    parts.append((dev.verifiedEndorsed == true) ? L("已背书", "Endorsed") : L("待背书", "Pending"))
                                    return parts
                                }()
                                Text(cloudDevMetaParts.joined(separator: " · "))
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }

                            Spacer(minLength: 6)

                            if dev.verifiedEndorsed != true && cloudStatus?.endorsed == true {
                                Button {
                                    Haptics.light()
                                    if dev.platform == "web" || dev.platform == "web_ephemeral" {
                                        pendingEndorseWebDevice = dev
                                    } else {
                                        Task { await endorseDevice(dev.id, persistent: true, isWeb: false) }
                                    }
                                } label: {
                                    Text(L("背书", "Endorse"))
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.surface)
                                        .padding(.horizontal, 10)
                                        .padding(.vertical, 5)
                                        .background(LeverTheme.inkPrimary)
                                        .clipShape(Capsule())
                                }
                                .buttonStyle(CloudTactileButtonStyle())
                                .disabled(isBusy)
                            }

                            if dev.current != true {
                                Button {
                                    Haptics.light()
                                    pendingRevokeDevice = dev
                                } label: {
                                    Text(L("吊销", "Revoke"))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.unreadRed)
                                        .padding(.horizontal, 8)
                                        .padding(.vertical, 4)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Capsule())
                                }
                                .buttonStyle(.plain)
                                .disabled(isBusy)
                            }

                            Circle()
                                .fill(dev.online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary.opacity(0.5))
                                .frame(width: 7, height: 7)
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 11)
                    }
                }
                .background(LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
                .shadow(color: cardShadowColor, radius: 10, x: 0, y: 3)
            }
        }

        // 2.5 Bilateral Referral Card
        if let ref = referralSummary {
            referralCardSection(ref)
        }

        // 3. Low-frequency Account & Connection Entries (Login Methods & Sessions moved to tertiary sheet)
        VStack(alignment: .leading, spacing: 7) {
            sectionKicker(L("安全与高级设置", "Security & Advanced"))

            VStack(spacing: 0) {
                utilityRow(
                    icon: "lock.shield",
                    title: L("登录方式与安全", "Sign-In & Security"),
                    subtitle: (effectiveCloudStatus?.email?.isEmpty == false)
                        ? (effectiveCloudStatus?.email ?? "")
                        : L("主邮箱、第三方登录与活跃会话", "Email, OAuth providers & active sessions"),
                    statusText: L("管理", "Manage"),
                    statusActive: false
                ) {
                    Haptics.light()
                    showLoginSecuritySheet = true
                }

                insetRowDivider(leading: 54)

                utilityRow(
                    icon: "server.rack",
                    title: L("自建中继", "Self-hosted Relay"),
                    subtitle: L("无需账号 · 自建 lever-relay", "Accountless self-hosted lever-relay"),
                    statusText: isStandaloneRelayActive ? L("已启用", "On") : L("未启用", "Off"),
                    statusActive: isStandaloneRelayActive
                ) {
                    Haptics.light()
                    showRelaySheet = true
                }
            }
            .background(LeverTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
            .shadow(color: cardShadowColor, radius: 10, x: 0, y: 3)
        }

        // 5. Sign Out & Delete Account
        VStack(spacing: 10) {
            Button {
                Haptics.light()
                Task { await logoutCloud() }
            } label: {
                Text(L("退出 Lever Cloud", "Sign Out"))
                    .font(.system(size: 14.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .frame(maxWidth: .infinity)
                    .frame(height: 46)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 14, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
            }
            .buttonStyle(CloudTactileButtonStyle())
            .disabled(isBusy)

            Button {
                Haptics.light()
                deleteEmailInput = ""
                showDeleteSheet = true
            } label: {
                Text(L("注销 Lever Cloud 账号", "Delete Cloud Account"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.unreadRed)
                    .frame(maxWidth: .infinity)
                    .frame(height: 40)
            }
            .buttonStyle(.plain)
            .disabled(isBusy)
        }
        .padding(.top, 6)
    }

    @ViewBuilder
    private func signedInQuickAction(
        icon: String,
        title: String,
        isLoading: Bool = false,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            VStack(spacing: 5) {
                if isLoading {
                    ProgressView()
                        .controlSize(.small)
                        .frame(height: 18)
                } else {
                    Image(systemName: icon)
                        .font(.system(size: 15.5, weight: .medium))
                        .frame(height: 18)
                }
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .lineLimit(1)
            }
            .foregroundStyle(LeverTheme.inkPrimary)
            .frame(maxWidth: .infinity)
            .padding(.vertical, 10)
            .background(LeverTheme.surfaceInset)
            .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
        }
        .buttonStyle(CloudTactileButtonStyle())
        .disabled(isBusy)
    }

    // MARK: - Self-hosted Relay Sheet

    private var standaloneRelaySheet: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    if let err = errorMessage, !err.isEmpty {
                        feedbackBanner(text: err, isError: true) {
                            errorMessage = nil
                        }
                    }

                    VStack(alignment: .leading, spacing: 14) {
                        Toggle(isOn: $relayEnabled.animation(.snappy(duration: 0.22))) {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(L("启用自建中继", "Enable Self-hosted Relay"))
                                    .font(.system(size: 15, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("无需账号或数据库，直连你自部署的无状态 lever-relay 节点", "Connect directly to your self-hosted stateless lever-relay without an account"))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                        .tint(LeverTheme.switchTint)

                        if relayEnabled {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)

                            VStack(alignment: .leading, spacing: 11) {
                                labeledMonoField(
                                    label: L("中继服务地址", "Relay Endpoint"),
                                    placeholder: "https://relay.example.com",
                                    text: $relayEndpoint,
                                    keyboard: .URL
                                )

                                VStack(alignment: .leading, spacing: 5) {
                                    Text(L("接入密钥（RELAY_SECRET）", "Relay Secret"))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.leading, 2)

                                    SecureField(
                                        relayStatus?.hasSecret == true
                                            ? L("已保存，留空保持不变", "Saved; leave blank to keep")
                                            : L("粘贴服务端配置的接入密钥", "Paste RELAY_SECRET"),
                                        text: $relaySecret
                                    )
                                    .textInputAutocapitalization(.never)
                                    .autocorrectionDisabled()
                                    .font(.system(size: 13, design: .monospaced))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 12)
                                    .frame(height: 42)
                                    .background(LeverTheme.surfaceInset)
                                    .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                                    )
                                }

                                HStack(spacing: 8) {
                                    labeledMonoField(
                                        label: L("QUIC 端口（可选）", "QUIC Port (opt.)"),
                                        placeholder: L("如 443", "e.g. 443"),
                                        text: $relayQuicPort,
                                        keyboard: .numberPad
                                    )
                                    .frame(maxWidth: 132)

                                    labeledMonoField(
                                        label: L("TLS 指纹（可选）", "TLS Pin (opt.)"),
                                        placeholder: "sha256:...",
                                        text: $relayTlsPin,
                                        keyboard: .asciiCapable
                                    )
                                }
                            }
                        } else {
                            Text(L("当前未启用自建中继。开启后可填写自建 lever-relay 地址与密钥，所有流量仍在设备间端到端加密。", "Self-hosted relay is off. Turn it on to configure your self-hosted lever-relay endpoint and secret; all traffic remains E2EE."))
                                .font(.system(size: 12.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .padding(13)
                                .background(LeverTheme.surfaceElevated)
                                .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 13, style: .continuous)
                                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                                )
                        }

                        if shouldShowRelaySaveButton {
                            let canSubmit = !isBusy && (!relayEnabled || canSaveEnabledRelay)
                            Button {
                                Haptics.light()
                                Task {
                                    let saved = await saveRelayConfig()
                                    if saved {
                                        showRelaySheet = false
                                    }
                                }
                            } label: {
                                HStack(spacing: 7) {
                                    if isBusy {
                                        ProgressView()
                                            .controlSize(.small)
                                            .tint(canSubmit ? LeverTheme.surface : LeverTheme.inkTertiary)
                                    }
                                    Text(relayEnabled ? L("保存并启用自建中继", "Save & Enable Relay") : L("确认关闭自建中继", "Disable Self-hosted Relay"))
                                        .font(.system(size: 14.5, weight: .semibold))
                                }
                                .frame(maxWidth: .infinity)
                                .frame(height: 46)
                                .background(canSubmit ? LeverTheme.inkPrimary : LeverTheme.surfacePill)
                                .foregroundStyle(canSubmit ? LeverTheme.surface : LeverTheme.inkTertiary)
                                .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
                            }
                            .buttonStyle(CloudTactileButtonStyle())
                            .disabled(!canSubmit)
                        }
                    }
                    .padding(16)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 20, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                }
                .padding(.horizontal, 18)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("自建中继", "Self-hosted Relay"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) {
                        showRelaySheet = false
                    }
                    .fontWeight(.semibold)
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    // MARK: - Custom Control Plane Sheet

    private var controlPlaneSheet: some View {
        NavigationStack {
            VStack(spacing: 14) {
                VStack(alignment: .leading, spacing: 12) {
                    labeledMonoField(
                        label: L("Lever Cloud 控制面 URL（可选）", "Control Plane URL (Optional)"),
                        placeholder: "https://api.lever.wang",
                        text: $controlPlaneInput,
                        keyboard: .URL
                    )

                    Text(L("默认连接官方控制面。仅在使用自托管 Lever Cloud 控制面或调试环境时需要修改；应用后将重新拉取可用登录方式。", "Uses the official control plane by default. Only customize for self-hosted Lever Cloud or staging environments."))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    Button {
                        Haptics.light()
                        Task {
                            isBusy = true
                            errorMessage = nil
                            await loadProviders()
                            isBusy = false
                            bannerMessage = L("已刷新控制面与可用登录方式", "Refreshed control plane and providers")
                            showControlPlaneSheet = false
                        }
                    } label: {
                        HStack(spacing: 6) {
                            if isBusy {
                                ProgressView()
                                    .controlSize(.small)
                                    .tint(LeverTheme.surface)
                            }
                            Text(L("应用并刷新登录方式", "Apply & Refresh Providers"))
                                .font(.system(size: 14, weight: .semibold))
                        }
                        .frame(maxWidth: .infinity)
                        .frame(height: 44)
                        .background(LeverTheme.inkPrimary)
                        .foregroundStyle(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                    }
                    .buttonStyle(CloudTactileButtonStyle())
                    .disabled(isBusy)
                }
                .padding(16)
                .background(LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )

                Spacer()
            }
            .padding(.horizontal, 18)
            .padding(.top, 12)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("自定义控制面地址", "Custom Control Plane"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) {
                        showControlPlaneSheet = false
                    }
                    .fontWeight(.semibold)
                }
            }
        }
        .presentationDetents([.height(320), .medium])
        .presentationDragIndicator(.visible)
    }

    // MARK: - Shared UI Helpers

    @ViewBuilder
    private func labeledMonoField(
        label: String,
        placeholder: String,
        text: Binding<String>,
        keyboard: UIKeyboardType
    ) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Text(label)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.leading, 2)

            TextField(placeholder, text: text)
                .keyboardType(keyboard)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .font(.system(size: 13, design: .monospaced))
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 12)
                .frame(height: 42)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 11, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
        }
    }

    @ViewBuilder
    private func feedbackBanner(text: String, isError: Bool, onDismiss: @escaping () -> Void) -> some View {
        HStack(spacing: 9) {
            Image(systemName: isError ? "exclamationmark.circle.fill" : "checkmark.circle.fill")
                .font(.system(size: 15))
                .foregroundStyle(isError ? LeverTheme.unreadRed : LeverTheme.runningEmerald)
            Text(text)
                .font(.system(size: 13))
                .foregroundStyle(isError ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                .frame(maxWidth: .infinity, alignment: .leading)
            Button(action: onDismiss) {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(4)
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 10)
        .background(isError ? LeverTheme.unreadRed.opacity(0.10) : LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(isError ? LeverTheme.unreadRed.opacity(0.22) : LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    @ViewBuilder
    private func sectionKicker(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.leading, 4)
            .padding(.top, 4)
    }

    @ViewBuilder
    private func insetRowDivider(leading: CGFloat) -> some View {
        Rectangle()
            .fill(LeverTheme.hairline)
            .frame(height: 0.5)
            .padding(.leading, leading)
            .padding(.trailing, 14)
    }

    @ViewBuilder
    private func miniTag(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 10.5, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .padding(.horizontal, 6)
            .padding(.vertical, 1.5)
            .background(LeverTheme.surfaceInset)
            .clipShape(Capsule())
    }

    private var accountInitial: String {
        let email = (cloudStatus?.email ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard let first = email.first else { return "L" }
        return String(first).uppercased()
    }

    private var cloudAccountHeroStatusText: String {
        guard let st = cloudStatus else { return "" }
        if !st.endorsed {
            return L("等待已有已背书设备批准背书；若旧设备已全部丢失，可重置根设备。", "Waiting for endorsement from a trusted device, or reset device trust if all old devices are lost.")
        }
        return st.isRoot
            ? L("根设备 · 端到端信任已建立", "Root Device · E2EE Trust Active")
            : L("已背书 · 端到端信任已建立", "Endorsed · E2EE Trust Active")
    }

    private static func devicePlatformIcon(_ platform: String) -> String {
        let lower = platform.lowercased()
        if lower.contains("ios") || lower.contains("android") || lower.contains("mobile") {
            return "iphone"
        }
        if lower.contains("web") || lower.contains("browser") {
            return "globe"
        }
        if lower.contains("darwin") || lower.contains("mac") {
            return "laptopcomputer"
        }
        return "desktopcomputer"
    }

    private static let binaryByteFormatter: ByteCountFormatter = {
        let f = ByteCountFormatter()
        f.countStyle = .binary
        return f
    }()

    private static func formatBytes(_ bytes: Int64) -> String {
        binaryByteFormatter.string(fromByteCount: max(0, bytes))
    }

    // MARK: - Tertiary Login Methods & Active Sessions Sheet

    private var loginSecuritySheet: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 14) {
                    if isLoadingSecurity && linkedIdentities.isEmpty && (cloudStatus?.sessions ?? []).isEmpty {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text(L("正在加载登录方式与会话…", "Loading sign-in methods & sessions…"))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 20)
                    }

                    // Primary Email & Linked Sign-In Methods
                    VStack(alignment: .leading, spacing: 7) {
                        sectionKicker(L("邮箱与登录方式", "Email & Sign-In Methods"))

                        VStack(spacing: 0) {
                            let hasEmailId = linkedIdentities.contains { $0.provider == "email" }
                            HStack(spacing: 11) {
                                Image(systemName: "envelope.fill")
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .frame(width: 30, height: 30)
                                    .background(LeverTheme.surfaceInset)
                                    .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))

                                VStack(alignment: .leading, spacing: 2) {
                                    Text(L("主邮箱", "Primary Email"))
                                        .font(.system(size: 14, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(effectiveCloudStatus?.email ?? L("未设置", "Not set"))
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }

                                Spacer(minLength: 6)

                                Button {
                                    Haptics.light()
                                    showLoginSecuritySheet = false
                                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.25) {
                                        openChangeEmailSheet()
                                    }
                                } label: {
                                    Text(hasEmailId ? L("更换", "Change") : L("绑定邮箱", "Link"))
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .padding(.horizontal, 11)
                                        .padding(.vertical, 5)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Capsule())
                                }
                                .buttonStyle(CloudTactileButtonStyle())
                                .disabled(isBusy)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 11)

                            let totalLinked = linkedIdentities.count
                            ForEach(Array(linkedIdentities.enumerated()), id: \.element.id) { _, identity in
                                insetRowDivider(leading: 54)
                                HStack(spacing: 11) {
                                    OAuthProviderIconView(provider: identity.provider, size: 16)
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .frame(width: 30, height: 30)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))

                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(Self.providerDisplayName(identity.provider))
                                            .font(.system(size: 14, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        if let email = identity.email, !email.isEmpty {
                                            Text(email)
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .lineLimit(1)
                                        }
                                    }

                                    Spacer(minLength: 6)

                                    Text(L("已关联", "Linked"))
                                        .font(.system(size: 11.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.runningEmerald)
                                        .padding(.horizontal, 8)
                                        .padding(.vertical, 3)
                                        .background(LeverTheme.runningEmeraldSoft)
                                        .clipShape(Capsule())

                                    if totalLinked > 1 {
                                        Button {
                                            Haptics.light()
                                            showLoginSecuritySheet = false
                                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.25) {
                                                pendingUnlinkIdentity = identity
                                            }
                                        } label: {
                                            Text(L("解绑", "Unlink"))
                                                .font(.system(size: 11.5, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .padding(.horizontal, 8)
                                                .padding(.vertical, 4)
                                                .background(LeverTheme.surfaceInset)
                                                .clipShape(Capsule())
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(isBusy)
                                    }
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 11)
                            }

                            ForEach(Array(linkableProviders.enumerated()), id: \.element.id) { _, provider in
                                insetRowDivider(leading: 54)
                                HStack(spacing: 11) {
                                    OAuthProviderIconView(provider: provider.id, size: 16)
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .frame(width: 30, height: 30)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))

                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(Self.providerDisplayName(provider.id))
                                            .font(.system(size: 14, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        Text(L("未关联", "Not linked"))
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }

                                    Spacer(minLength: 6)

                                    Button {
                                        Haptics.light()
                                        Task {
                                            await performOAuth(provider: provider, intent: "link")
                                            await loadSecurityDetails()
                                        }
                                    } label: {
                                        HStack(spacing: 4) {
                                            if activeOAuthProvider == provider.id {
                                                ProgressView()
                                                    .controlSize(.mini)
                                                    .tint(LeverTheme.inkPrimary)
                                            }
                                            Text(L("关联", "Link"))
                                                .font(.system(size: 12, weight: .semibold))
                                        }
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .padding(.horizontal, 11)
                                        .padding(.vertical, 5)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Capsule())
                                    }
                                    .buttonStyle(CloudTactileButtonStyle())
                                    .disabled(isBusy)
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 11)
                            }
                        }
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 18, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )
                    }

                    // Active Login Sessions
                    if let sessions = effectiveCloudStatus?.sessions, !sessions.isEmpty {
                        let otherCount = sessions.filter { !$0.current }.count
                        VStack(alignment: .leading, spacing: 7) {
                            HStack {
                                sectionKicker(L("活跃登录会话（\(sessions.count)）", "Active Sessions (\(sessions.count))"))
                                Spacer()
                                if otherCount > 0 {
                                    Button {
                                        Haptics.light()
                                        Task {
                                            await revokeOtherSessions()
                                            await loadSecurityDetails()
                                        }
                                    } label: {
                                        Text(L("下线其他 \(otherCount) 个", "Sign out \(otherCount) other"))
                                            .font(.system(size: 11.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .padding(.top, 4)
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(isBusy)
                                }
                            }

                            VStack(spacing: 0) {
                                ForEach(Array(sessions.enumerated()), id: \.element.id) { idx, sess in
                                    if idx > 0 {
                                        insetRowDivider(leading: 54)
                                    }
                                    HStack(spacing: 11) {
                                        Image(systemName: Self.devicePlatformIcon(sess.devicePlatform ?? ""))
                                            .font(.system(size: 14.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .frame(width: 30, height: 30)
                                            .background(LeverTheme.surfaceInset)
                                            .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))

                                        VStack(alignment: .leading, spacing: 2) {
                                            HStack(spacing: 5) {
                                                Text(CloudAccountProfileHelper.formatSessionLabel(sess))
                                                    .font(.system(size: 13.5, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                    .lineLimit(1)
                                                if sess.current {
                                                    miniTag(L("当前", "Current"))
                                                }
                                                if sess.ephemeral == true {
                                                    miniTag(L("7 天临时", "7-day"))
                                                }
                                            }
                                            if let exp = sess.refreshExpiresAt, !exp.isEmpty {
                                                Text(L("有效期至 \(String(exp.prefix(10)))", "Expires \(String(exp.prefix(10)))"))
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                                    .lineLimit(1)
                                            }
                                        }

                                        Spacer(minLength: 6)

                                        if !sess.current {
                                            Button {
                                                Haptics.light()
                                                Task {
                                                    await revokeSession(sess.id)
                                                    await loadSecurityDetails()
                                                }
                                            } label: {
                                                Text(L("下线", "Sign Out"))
                                                    .font(.system(size: 11.5, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .padding(.horizontal, 9)
                                                    .padding(.vertical, 4.5)
                                                    .background(LeverTheme.surfaceInset)
                                                    .clipShape(Capsule())
                                            }
                                            .buttonStyle(.plain)
                                            .disabled(isBusy)
                                        }
                                    }
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 11)
                                }
                            }
                            .background(LeverTheme.surface)
                            .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 18, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                        }
                    }
                }
                .padding(.horizontal, 18)
                .padding(.top, 10)
                .padding(.bottom, 28)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("登录方式与安全", "Sign-In & Security"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("完成", "Done")) { showLoginSecuritySheet = false }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
        }
    }

    @MainActor
    private func loadAll() async {
        // Hydrate immediately from store/Keychain cache so signed-in views open in 0ms without flicker.
        if cloudStatus == nil, let shared = store.cloudStatus {
            cloudStatus = shared
            if controlPlaneInput.isEmpty, let url = shared.controlPlaneUrl {
                controlPlaneInput = url
            }
        }
        if relayStatus == nil, let sharedRelay = store.relayConfigStatus {
            relayStatus = sharedRelay
        }

        isLoading = true
        defer { isLoading = false }
        LeverBridge.shared.start()

        if cloudStatus == nil {
            if let cached: MobileCloudStatus = try? await LeverBridge.shared.request("GET", path: "/native/cloud/status?cached=1&scope=summary") {
                cloudStatus = cached
                store.updateCachedCloudStatus(cached)
                if controlPlaneInput.isEmpty, let url = cached.controlPlaneUrl {
                    controlPlaneInput = url
                }
            }
        }

        async let liveCloudTask: MobileCloudStatus? = try? await LeverBridge.shared.request("GET", path: "/native/cloud/status?scope=summary")
        async let liveRelayTask: MobileRelayConfigStatus? = try? await LeverBridge.shared.request("GET", path: "/native/relay/config")

        if let st = await liveCloudTask {
            cloudStatus = st
            store.updateCachedCloudStatus(st)
            if controlPlaneInput.isEmpty, let url = st.controlPlaneUrl {
                controlPlaneInput = url
            }
        }
        if let rs = await liveRelayTask {
            relayStatus = rs
            store.relayConfigStatus = rs
            if !relayFormLoaded {
                relayEnabled = rs.enabled
                relayEndpoint = rs.endpoint ?? ""
                relayQuicPort = (rs.quicPort ?? 0) > 0 ? String(rs.quicPort ?? 0) : ""
                relayTlsPin = rs.tlsPin ?? ""
                relayFormLoaded = true
            }
        }
        if effectiveCloudStatus?.signedIn == true {
            await loadReferrals()
        } else {
            referralSummary = nil
            await loadProviders()
        }
    }

    @MainActor
    private func loadReferrals() async {
        if let summary: MobileCloudReferralSummary = try? await LeverBridge.shared.request("GET", path: "/native/cloud/referrals") {
            referralSummary = summary
        }
    }

    @MainActor
    private func claimReferralCode() async {
        let code = referralClaimInput.trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        guard code.count >= 4, !isClaimingReferral else { return }
        isClaimingReferral = true
        errorMessage = nil
        bannerMessage = nil
        defer { isClaimingReferral = false }
        do {
            let res: MobileCloudReferralClaimResult = try await LeverBridge.shared.request(
                "POST",
                path: "/native/cloud/referrals/claim",
                body: ["code": code]
            )
            referralClaimInput = ""
            if let updated = res.referral {
                referralSummary = updated
            }
            let days = res.referral?.rewardDays ?? 14
            bannerMessage = res.rewarded
                ? L("邀请码已生效，双方均已到账 \(days) 天不限流量 Pro", "Referral active — both accounts received \(days) days of Pro")
                : L("已绑定邀请码，连接首台电脑后自动发放 Pro 体验", "Referral code applied — Pro activates once your first host connects")
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private func referralStatusLabel(_ status: String, days: Int) -> String {
        switch status {
        case "rewarded":
            return L("已到账 +\(days) 天 Pro", "+\(days)d Pro")
        case "pending_host":
            return L("待绑定首台电脑", "Pending host")
        case "expired":
            return L("已过激活期", "Expired")
        case "rejected":
            return L("未通过校验", "Rejected")
        default:
            return status
        }
    }

    private func referralInstallPrompt(for ref: MobileCloudReferralSummary) -> String {
        let days = ref.rewardDays > 0 ? ref.rewardDays : 14
        return L(
            "帮我在这台电脑上安装并配置 Lever（https://github.com/alfredxw/lever），安装后登录 Lever Cloud 并在 7 天内填写好友邀请码 \(ref.code)（或通过 \(ref.inviteUrl) 登录），绑定首台电脑后双方各得 \(days) 天不限流量 Pro。",
            "Install and set up Lever (https://github.com/alfredxw/lever) on this machine, then remind me to sign in to Lever Cloud and apply referral code \(ref.code) within 7 days (or via \(ref.inviteUrl)) so both of us get \(days) days of unmetered Pro once this host connects."
        )
    }

    @ViewBuilder
    private func referralCardSection(_ ref: MobileCloudReferralSummary) -> some View {
        let days = ref.rewardDays > 0 ? ref.rewardDays : 14
        VStack(alignment: .leading, spacing: 7) {
            sectionKicker(L("邀请好友", "Invite Friends"))

            VStack(alignment: .leading, spacing: 12) {
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    Text(L("邀请好友，双方各得 \(days) 天 Pro", "Invite a friend, both get \(days)d Pro"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer(minLength: 4)
                    if ref.rewardedCount > 0 {
                        Text(L("已成功 \(ref.rewardedCount) 人 · +\(ref.totalRewardDays) 天", "\(ref.rewardedCount) joined · +\(ref.totalRewardDays)d"))
                            .font(.system(size: 11, weight: .medium))
                            .monospacedDigit()
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 7)
                            .padding(.vertical, 2.5)
                            .background(LeverTheme.surfacePill)
                            .clipShape(Capsule())
                    }
                }

                Text(L(
                    "好友注册并绑定首台电脑后自动到账，享不限流量与 10 台在线宿主机。",
                    "Unlocked automatically once they sign up and connect their first computer — unmetered relay and 10 online hosts."
                ))
                .font(.system(size: 12))
                .foregroundStyle(LeverTheme.inkSecondary)
                .fixedSize(horizontal: false, vertical: true)

                HStack(spacing: 8) {
                    Button {
                        Haptics.light()
                        UIPasteboard.general.string = ref.code
                        bannerMessage = L("已复制邀请码 \(ref.code)", "Copied referral code \(ref.code)")
                    } label: {
                        HStack(spacing: 5) {
                            Text(ref.code)
                                .font(.system(size: 13, weight: .semibold, design: .monospaced))
                            Image(systemName: "doc.on.doc")
                                .font(.system(size: 11.5))
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 11)
                        .frame(height: 36)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                    }
                    .buttonStyle(CloudTactileButtonStyle())

                    if let url = URL(string: ref.inviteUrl) {
                        ShareLink(
                            item: url,
                            message: Text(L(
                                "用 Lever 跨端管理你的 AI 编程工作台，绑定首台电脑双方各得 \(days) 天不限流量 Pro（邀请码：\(ref.code)）",
                                "Manage your AI coding agents from anywhere with Lever. Connect your first host and both of us get \(days) days of unmetered Pro (code: \(ref.code))"
                            ))
                        ) {
                            HStack(spacing: 5) {
                                Image(systemName: "square.and.arrow.up")
                                    .font(.system(size: 12.5, weight: .medium))
                                Text(L("分享链接", "Share"))
                                    .font(.system(size: 12.5, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 12)
                            .frame(height: 36)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                    }

                    Button {
                        Haptics.light()
                        UIPasteboard.general.string = referralInstallPrompt(for: ref)
                        bannerMessage = L("已复制带邀请码的 Agent 安装提示词", "Copied Agent install prompt with referral code")
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: "terminal")
                                .font(.system(size: 12))
                            Text(L("提示词", "Prompt"))
                                .font(.system(size: 12.5, weight: .medium))
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 10)
                        .frame(height: 36)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                    }
                    .buttonStyle(CloudTactileButtonStyle())
                }

                if let rb = ref.referredBy {
                    HStack(spacing: 6) {
                        Text(L("已绑定邀请码 \(rb.code)", "Referred with \(rb.code)"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        Text(referralStatusLabel(rb.status, days: rb.rewardDays > 0 ? rb.rewardDays : days))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 8)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                }

                if ref.canClaim {
                    HStack(spacing: 8) {
                        TextField(L("输入好友邀请码", "Enter friend's code"), text: $referralClaimInput)
                            .textInputAutocapitalization(.characters)
                            .autocorrectionDisabled()
                            .font(.system(size: 13, design: .monospaced))
                            .padding(.horizontal, 11)
                            .frame(height: 36)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            .onChange(of: referralClaimInput) { _, newValue in
                                let filtered = String(newValue.uppercased().prefix(16))
                                if filtered != newValue {
                                    referralClaimInput = filtered
                                }
                            }

                        Button {
                            Haptics.light()
                            Task { await claimReferralCode() }
                        } label: {
                            Group {
                                if isClaimingReferral {
                                    ProgressView().controlSize(.small)
                                } else {
                                    Text(L("绑定", "Apply"))
                                        .font(.system(size: 12.5, weight: .semibold))
                                }
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 14)
                            .frame(height: 36)
                            .background(LeverTheme.surfacePill)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                        .disabled(referralClaimInput.trimmingCharacters(in: .whitespacesAndNewlines).count < 4 || isClaimingReferral)
                    }
                }

                if !ref.items.isEmpty {
                    VStack(spacing: 6) {
                        ForEach(ref.items.prefix(5)) { item in
                            HStack(spacing: 8) {
                                Text(item.refereeEmail)
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                Spacer()
                                Text(referralStatusLabel(item.status, days: item.rewardDays > 0 ? item.rewardDays : days))
                                    .font(.system(size: 11, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                    }
                    .padding(.top, 2)
                }
            }
            .padding(14)
            .background(LeverTheme.surface)
            .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: 18, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
            )
            .shadow(color: cardShadowColor, radius: 10, x: 0, y: 3)
        }
    }

    @MainActor
    private func loadSecurityDetails() async {
        isLoadingSecurity = true
        defer { isLoadingSecurity = false }
        async let fullTask: MobileCloudStatus? = try? await LeverBridge.shared.request("GET", path: "/native/cloud/status?scope=security")
        async let providersTask: Void = loadProviders()
        if let st = await fullTask {
            cloudStatus = st
            store.updateCachedCloudStatus(st)
        }
        await providersTask
    }

    @MainActor
    private func startCloudOTP() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            var body: [String: String] = ["email": trimmedEmail]
            let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
            if !cp.isEmpty { body["controlPlaneUrl"] = cp }
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/email/start", body: body)
            withAnimation(.snappy(duration: 0.22)) {
                otpSent = true
            }
            otpResendCooldown = 60
            bannerMessage = L("6 位验证码已发送到邮箱", "Verification code sent")
            Haptics.success()
            focusedField = .otp
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func verifyCloudOTP() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            var body: [String: String] = [
                "email": trimmedEmail,
                "code": normalizedOTPCode,
                "deviceName": UIDevice.current.name,
            ]
            let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
            if !cp.isEmpty { body["controlPlaneUrl"] = cp }
            let _: MobileCloudVerifyResponse = try await LeverBridge.shared.request("POST", path: "/native/cloud/email/verify", body: body)
            otpSent = false
            otpResendCooldown = 0
            codeInput = ""
            focusedField = nil
            bannerMessage = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
            if dismissOnPair && store.isPaired {
                dismiss()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private static func providerDisplayName(_ id: String) -> String {
        switch id {
        case "apple": return "Apple"
        case "google": return "Google"
        case "github": return "GitHub"
        case "email": return L("邮箱验证码", "Email OTP")
        default: return id
        }
    }

    private static func providerSignInTitle(_ provider: MobileCloudAuthProvider) -> String {
        switch provider.id {
        case "apple": return L("通过 Apple 登录", "Sign in with Apple")
        case "google": return L("通过 Google 登录", "Continue with Google")
        case "github": return L("通过 GitHub 登录", "Continue with GitHub")
        default: return L("通过 \(provider.name) 登录", "Continue with \(provider.name)")
        }
    }

    @MainActor
    private func loadProviders() async {
        let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
        var path = "/native/cloud/providers"
        if !cp.isEmpty, let encoded = cp.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            path += "?controlPlaneUrl=\(encoded)"
        }
        if let res: MobileCloudAuthProvidersResponse = try? await LeverBridge.shared.request("GET", path: path) {
            authProviders = res.oauth
        }
    }

    @MainActor
    private func performOAuth(provider: MobileCloudAuthProvider, intent: String) async {
        isBusy = true
        activeOAuthProvider = provider.id
        errorMessage = nil
        bannerMessage = nil
        defer {
            isBusy = false
            activeOAuthProvider = nil
        }

        let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            if provider.id == "apple" && provider.nativeIos == true {
                let cred = try await CloudOAuthCoordinator.shared.signInWithApple()
                var body: [String: String] = [
                    "idToken": cred.idToken,
                    "authorizationCode": cred.authorizationCode,
                    "rawNonce": cred.rawNonce,
                    "deviceName": UIDevice.current.name,
                    "intent": intent,
                ]
                if let name = cred.displayName, !name.isEmpty, intent == "login" {
                    body["displayName"] = name
                }
                if intent == "login" && !cp.isEmpty {
                    body["controlPlaneUrl"] = cp
                }
                let res: MobileCloudVerifyResponse = try await LeverBridge.shared.request(
                    "POST",
                    path: "/native/cloud/oauth/apple/native",
                    body: body
                )
                await finishOAuthSuccess(providerID: provider.id, intent: intent, res: res)
                return
            }

            var startBody: [String: String] = [
                "provider": provider.id,
                "intent": intent,
            ]
            if intent == "login" && !cp.isEmpty {
                startBody["controlPlaneUrl"] = cp
            }
            let started: MobileCloudOAuthStartResponse = try await LeverBridge.shared.request(
                "POST",
                path: "/native/cloud/oauth/start",
                body: startBody
            )
            guard let authURL = URL(string: started.authUrl) else {
                throw CloudOAuthError.invalidCallback(L("无效的授权链接", "Invalid authorization URL"))
            }
            let cb = try await CloudOAuthCoordinator.shared.runWebOAuth(authURL: authURL)
            var exBody: [String: String] = [
                "code": cb.code,
                "loginId": cb.state ?? started.loginId,
                "deviceName": UIDevice.current.name,
            ]
            if exBody["loginId"]?.isEmpty == true {
                exBody["loginId"] = started.loginId
            }
            let res: MobileCloudVerifyResponse = try await LeverBridge.shared.request(
                "POST",
                path: "/native/cloud/oauth/exchange",
                body: exBody
            )
            await finishOAuthSuccess(providerID: provider.id, intent: intent, res: res)
        } catch is CancellationError {
            // User dismissed the system sign-in sheet; no error toast needed.
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func finishOAuthSuccess(providerID: String, intent: String, res: MobileCloudVerifyResponse) async {
        _ = res
        if intent == "reauth" {
            bannerMessage = L("身份验证通过", "Identity verified")
            Haptics.success()
            showReauthSheet = false
            await loadAll()
            if let retry = pendingReauthRetry {
                pendingReauthRetry = nil
                await retry()
            }
            return
        }
        if intent == "link" {
            bannerMessage = L("已关联 \(Self.providerDisplayName(providerID)) 登录", "Linked \(Self.providerDisplayName(providerID))")
            Haptics.success()
            await loadAll()
            return
        }
        bannerMessage = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
        Haptics.success()
        await loadAll()
        await store.reloadAfterCloudOrRelayChange()
        if dismissOnPair && store.isPaired {
            dismiss()
        }
    }

    @MainActor
    private func unlinkIdentity(_ provider: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("DELETE", path: "/native/cloud/identities/\(provider)")
            bannerMessage = L("已解绑 \(Self.providerDisplayName(provider)) 登录", "Unlinked \(Self.providerDisplayName(provider))")
            Haptics.light()
            await loadAll()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                triggerReauth { [provider] in
                    await unlinkIdentity(provider)
                }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    // MARK: - Profile, Email Change, Sessions & Step-Up Reauth Sheets + Actions

    private func openEditProfileSheet() {
        profileNameInput = cloudStatus?.displayName ?? ""
        profileAvatarKind = cloudStatus?.avatar?.kind == "emoji" ? "emoji" : "monogram"
        profileAvatarColor = cloudStatus?.avatar?.color ?? "default"
        profileAvatarEmoji = (cloudStatus?.avatar?.kind == "emoji" ? cloudStatus?.avatar?.value : nil) ?? "🦊"
        showEditProfileSheet = true
    }

    private func openChangeEmailSheet() {
        changeEmailInput = ""
        changeEmailCodeInput = ""
        changeEmailStep = 0
        showChangeEmailSheet = true
    }

    private func triggerReauth(retry: @escaping @MainActor () async -> Void) {
        pendingReauthRetry = retry
        reauthCodeSent = false
        reauthCodeInput = ""
        reauthTargetEmail = cloudStatus?.email ?? ""
        showReauthSheet = true
    }

    private var previewEditAvatar: MobileCloudAvatar? {
        if profileAvatarKind == "emoji" {
            return MobileCloudAvatar(kind: "emoji", color: profileAvatarColor, value: profileAvatarEmoji)
        }
        return profileAvatarColor == "default"
            ? nil
            : MobileCloudAvatar(kind: "monogram", color: profileAvatarColor, value: nil)
    }

    private var editProfileSheet: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 16) {
                    // Live preview
                    HStack(spacing: 14) {
                        CloudAccountAvatarView(
                            displayName: profileNameInput.trimmingCharacters(in: .whitespacesAndNewlines),
                            email: cloudStatus?.email,
                            avatar: previewEditAvatar,
                            size: 56
                        )
                        VStack(alignment: .leading, spacing: 3) {
                            Text(CloudAccountProfileHelper.resolvedDisplayName(
                                displayName: profileNameInput.trimmingCharacters(in: .whitespacesAndNewlines),
                                email: cloudStatus?.email
                            ))
                            .font(.system(size: 16, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                            if let email = cloudStatus?.email, !email.isEmpty {
                                Text(email)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                            }
                        }
                        Spacer()
                    }
                    .padding(14)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 16, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )

                    // Nickname
                    VStack(alignment: .leading, spacing: 6) {
                        let count = profileNameInput.trimmingCharacters(in: .whitespacesAndNewlines).count
                        HStack {
                            Text(L("昵称", "Nickname"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            Text("\(count)/40")
                                .font(.system(size: 11.5))
                                .monospacedDigit()
                                .foregroundStyle(count > 40 ? LeverTheme.unreadRed : LeverTheme.inkTertiary)
                        }
                        HStack(spacing: 8) {
                            TextField(L("输入昵称（留空恢复默认）", "Enter nickname (leave empty for default)"), text: $profileNameInput)
                                .font(.system(size: 15))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            if !profileNameInput.isEmpty {
                                Button {
                                    profileNameInput = ""
                                } label: {
                                    Image(systemName: "xmark.circle.fill")
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 12)
                        .frame(height: 44)
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )
                    }

                    // Avatar mode + palette
                    VStack(alignment: .leading, spacing: 12) {
                        Picker("", selection: $profileAvatarKind) {
                            Text(L("首字", "Initial")).tag("monogram")
                            Text(L("表情", "Emoji")).tag("emoji")
                        }
                        .pickerStyle(.segmented)

                        LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 10), count: 5), spacing: 10) {
                            ForEach(CloudAccountProfileHelper.paletteKeys, id: \.self) { key in
                                let selected = profileAvatarColor == key
                                Button {
                                    Haptics.light()
                                    profileAvatarColor = key
                                } label: {
                                    Circle()
                                        .fill(.clear)
                                        .frame(width: 36, height: 36)
                                        .background(
                                            CloudAccountProfileHelper.swatchFill(for: key)
                                                .clipShape(Circle())
                                        )
                                        .overlay {
                                            if selected {
                                                Image(systemName: "checkmark")
                                                    .font(.system(size: 13, weight: .bold))
                                                    .foregroundStyle(CloudAccountProfileHelper.swatchForeground(for: key))
                                            }
                                        }
                                        .overlay(
                                            Circle()
                                                .strokeBorder(selected ? LeverTheme.inkPrimary : .clear, lineWidth: 2)
                                                .padding(-3)
                                        )
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.vertical, 4)

                        if profileAvatarKind == "emoji" {
                            LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 8), count: 6), spacing: 8) {
                                ForEach(CloudAccountProfileHelper.curatedEmojis, id: \.self) { emoji in
                                    let selected = profileAvatarEmoji == emoji
                                    Button {
                                        Haptics.light()
                                        profileAvatarEmoji = emoji
                                    } label: {
                                        Text(emoji)
                                            .font(.system(size: 22))
                                            .frame(maxWidth: .infinity)
                                            .frame(height: 40)
                                            .background(selected ? LeverTheme.surfacePill : LeverTheme.surface)
                                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                            .overlay(
                                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                                    .strokeBorder(selected ? LeverTheme.inkPrimary : LeverTheme.hairline, lineWidth: selected ? 1.2 : 0.5)
                                            )
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                        }
                    }
                    .padding(14)
                    .background(LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 16, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                }
                .padding(18)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("编辑资料", "Edit Profile"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { showEditProfileSheet = false }
                }
                ToolbarItem(placement: .confirmationAction) {
                    let tooLong = profileNameInput.trimmingCharacters(in: .whitespacesAndNewlines).count > 40
                    Button(L("保存", "Save")) {
                        Task { await saveProfile() }
                    }
                    .fontWeight(.semibold)
                    .disabled(isBusy || tooLong)
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private var changeEmailSheet: some View {
        NavigationStack {
            VStack(spacing: 14) {
                VStack(alignment: .leading, spacing: 12) {
                    if changeEmailStep == 0 {
                        Text(L("输入新的邮箱地址并接收 6 位验证码以完成更换。", "Enter a new email address and verify the 6-digit code."))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        TextField(L("新邮箱地址", "New email address"), text: $changeEmailInput)
                            .keyboardType(.emailAddress)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .padding(.horizontal, 12)
                            .frame(height: 44)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))

                        Button {
                            Task { await startEmailChange() }
                        } label: {
                            Text(L("发送验证码", "Send Code"))
                                .font(.system(size: 14.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 44)
                                .background(LeverTheme.inkPrimary)
                                .foregroundStyle(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                        .disabled(isBusy || changeEmailInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    } else {
                        Text(L("请输入发送至 \(changeEmailInput.trimmingCharacters(in: .whitespacesAndNewlines)) 的 6 位验证码", "Enter the 6-digit code sent to \(changeEmailInput.trimmingCharacters(in: .whitespacesAndNewlines))"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        TextField(L("6 位验证码", "6-digit code"), text: $changeEmailCodeInput)
                            .keyboardType(.numberPad)
                            .font(.system(size: 16, weight: .semibold, design: .monospaced))
                            .padding(.horizontal, 12)
                            .frame(height: 44)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))

                        Button {
                            Task { await confirmEmailChange() }
                        } label: {
                            Text(L("确认更换邮箱", "Confirm Email Change"))
                                .font(.system(size: 14.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 44)
                                .background(LeverTheme.inkPrimary)
                                .foregroundStyle(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                        .disabled(isBusy || changeEmailCodeInput.trimmingCharacters(in: .whitespacesAndNewlines).count < 6)
                    }
                }
                .padding(16)
                .background(LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
                Spacer()
            }
            .padding(18)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("更换主邮箱", "Change Primary Email"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { showChangeEmailSheet = false }
                }
            }
        }
        .presentationDetents([.height(340), .medium])
        .presentationDragIndicator(.visible)
    }

    private var reauthSheet: some View {
        NavigationStack {
            VStack(spacing: 14) {
                VStack(alignment: .leading, spacing: 12) {
                    Text(L("此操作涉及账号安全，请完成一次即时身份验证（15 分钟内有效），验证后将自动继续。", "This sensitive action requires recent identity verification (valid for 15 minutes)."))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    let linkedOAuthIds = linkedIdentities.filter { $0.provider != "email" }
                    if !linkedOAuthIds.isEmpty {
                        ForEach(linkedOAuthIds) { id in
                            if let prov = availableIOSProviders.first(where: { $0.id == id.provider }) {
                                Button {
                                    Haptics.light()
                                    Task { await performOAuth(provider: prov, intent: "reauth") }
                                } label: {
                                    HStack(spacing: 8) {
                                        OAuthProviderIconView(provider: prov.id, size: 16)
                                        Text(L("使用 \(Self.providerDisplayName(prov.id)) 验证", "Verify with \(Self.providerDisplayName(prov.id))"))
                                            .font(.system(size: 14, weight: .semibold))
                                    }
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 44)
                                    .background(LeverTheme.surfaceInset)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                }
                                .buttonStyle(CloudTactileButtonStyle())
                                .disabled(isBusy)
                            }
                        }
                    }

                    if !reauthCodeSent {
                        Button {
                            Task { await startEmailReauth() }
                        } label: {
                            Text(L("发送邮箱安全验证码", "Send Email Security Code"))
                                .font(.system(size: 14.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 44)
                                .background(LeverTheme.inkPrimary)
                                .foregroundStyle(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                        .disabled(isBusy)
                    } else {
                        Text(L("已向 \(reauthTargetEmail) 发送 6 位安全验证码", "Enter the 6-digit code sent to \(reauthTargetEmail)"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)

                        TextField(L("6 位验证码", "6-digit code"), text: $reauthCodeInput)
                            .keyboardType(.numberPad)
                            .font(.system(size: 16, weight: .semibold, design: .monospaced))
                            .padding(.horizontal, 12)
                            .frame(height: 44)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))

                        Button {
                            Task { await verifyEmailReauth() }
                        } label: {
                            Text(L("完成验证并继续", "Verify & Continue"))
                                .font(.system(size: 14.5, weight: .semibold))
                                .frame(maxWidth: .infinity)
                                .frame(height: 44)
                                .background(LeverTheme.inkPrimary)
                                .foregroundStyle(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                        .buttonStyle(CloudTactileButtonStyle())
                        .disabled(isBusy || reauthCodeInput.trimmingCharacters(in: .whitespacesAndNewlines).count < 6)
                    }
                }
                .padding(16)
                .background(LeverTheme.surface)
                .clipShape(RoundedRectangle(cornerRadius: 18, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
                Spacer()
            }
            .padding(18)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("验证你的身份", "Verify Your Identity"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) {
                        pendingReauthRetry = nil
                        showReauthSheet = false
                    }
                }
            }
        }
        .presentationDetents([.medium])
        .presentationDragIndicator(.visible)
    }

    private var deleteAccountSheet: some View {
        NavigationStack {
            let expectedEmail = (cloudStatus?.email ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let isPaid = (cloudStatus?.entitlements?.plan ?? "free").lowercased() != "free"
            let matches = expectedEmail.isEmpty || deleteEmailInput.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == expectedEmail.lowercased()

            VStack(spacing: 14) {
                VStack(alignment: .leading, spacing: 10) {
                    Text(L("• 立即永久删除云端账号、登录会话与设备背书记录。", "• Permanently deletes your cloud account, sessions, and device endorsements."))
                    if isPaid {
                        Text(L("• 注销前将自动取消当前付费订阅，避免后续扣费。", "• Automatically cancels your active paid subscription before deletion."))
                    }
                    Text(L("• 电脑与手机本地代码与聊天记录不受影响。", "• Local files and chat history on your devices are not affected."))
                }
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkPrimary)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(14)
                .background(LeverTheme.unreadRed.opacity(0.08))
                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))

                if !expectedEmail.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        Text(L("请输入当前邮箱 \(expectedEmail) 确认注销", "Type \(expectedEmail) to confirm"))
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        TextField(expectedEmail, text: $deleteEmailInput)
                            .keyboardType(.emailAddress)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .padding(.horizontal, 12)
                            .frame(height: 44)
                            .background(LeverTheme.surface)
                            .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 11, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                    }
                }

                Button {
                    Task { await deleteCloudAccount() }
                } label: {
                    Text(L("确认永久注销", "Delete Account Permanently"))
                        .font(.system(size: 14.5, weight: .semibold))
                        .frame(maxWidth: .infinity)
                        .frame(height: 46)
                        .background(matches ? LeverTheme.unreadRed : LeverTheme.surfacePill)
                        .foregroundStyle(matches ? Color.white : LeverTheme.inkTertiary)
                        .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
                }
                .buttonStyle(CloudTactileButtonStyle())
                .disabled(isBusy || !matches)

                Spacer()
            }
            .padding(18)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("注销 Lever Cloud 账号", "Delete Cloud Account"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { showDeleteSheet = false }
                }
            }
        }
        .presentationDetents([.medium])
        .presentationDragIndicator(.visible)
    }

    @MainActor
    private func saveProfile() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        struct ProfileUpdateBody: Encodable {
            let displayName: String
            let avatarSet: Bool
            let avatar: MobileCloudAvatar?
        }
        do {
            try await LeverBridge.shared.requestVoid(
                "PATCH",
                path: "/native/cloud/profile",
                body: ProfileUpdateBody(
                    displayName: profileNameInput.trimmingCharacters(in: .whitespacesAndNewlines),
                    avatarSet: true,
                    avatar: previewEditAvatar
                )
            )
            showEditProfileSheet = false
            bannerMessage = L("账号资料已更新", "Account profile updated")
            Haptics.success()
            await loadAll()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func startEmailChange() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        let target = changeEmailInput.trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/email/change/start", body: ["email": target])
            changeEmailStep = 1
            Haptics.success()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                showChangeEmailSheet = false
                triggerReauth {
                    showChangeEmailSheet = true
                    await startEmailChange()
                }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func confirmEmailChange() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        let target = changeEmailInput.trimmingCharacters(in: .whitespacesAndNewlines)
        let code = changeEmailCodeInput.trimmingCharacters(in: .whitespacesAndNewlines)
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/email/change/confirm", body: ["email": target, "code": code])
            showChangeEmailSheet = false
            bannerMessage = L("账号邮箱已更新", "Account email updated")
            Haptics.success()
            await loadAll()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                showChangeEmailSheet = false
                triggerReauth {
                    showChangeEmailSheet = true
                    await confirmEmailChange()
                }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func startEmailReauth() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        struct ReauthStartRes: Decodable { let email: String? }
        do {
            let res: ReauthStartRes = try await LeverBridge.shared.request("POST", path: "/native/cloud/reauth/email/start")
            if let email = res.email, !email.isEmpty { reauthTargetEmail = email }
            reauthCodeSent = true
            Haptics.success()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func verifyEmailReauth() async {
        isBusy = true
        errorMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/reauth/email/verify",
                body: ["code": reauthCodeInput.trimmingCharacters(in: .whitespacesAndNewlines)]
            )
            showReauthSheet = false
            Haptics.success()
            await loadAll()
            if let retry = pendingReauthRetry {
                pendingReauthRetry = nil
                await retry()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func revokeSession(_ sessionId: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("DELETE", path: "/native/cloud/sessions/\(sessionId)")
            bannerMessage = L("已下线该登录会话", "Session signed out")
            Haptics.light()
            await loadAll()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                triggerReauth { await revokeSession(sessionId) }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func revokeOtherSessions() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/sessions/revoke-others")
            bannerMessage = L("已下线其他所有会话", "Signed out all other sessions")
            Haptics.success()
            await loadAll()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                triggerReauth { await revokeOtherSessions() }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func syncCloudHosts() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            let res: MobileCloudSyncResponse = try await LeverBridge.shared.request("POST", path: "/native/cloud/sync")
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
            let count = res.syncedHosts ?? 0
            bannerMessage = count > 0
                ? L("已同步 \(count) 台云端主机", "Synced \(count) cloud host(s)")
                : L("已刷新云端设备状态", "Cloud devices refreshed")
            Haptics.success()
            if dismissOnPair && store.isPaired {
                dismiss()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private struct CloudEndorseBody: Encodable {
        let targetDeviceId: String
        let persistent: Bool
    }

    private struct WebQRApproveBody: Encodable {
        let qrLink: String
        let persistent: Bool
    }

    @MainActor
    private func endorseDevice(_ targetId: String, persistent: Bool = false, isWeb: Bool = false) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/endorse",
                body: CloudEndorseBody(targetDeviceId: targetId, persistent: persistent)
            )
            if isWeb {
                bannerMessage = persistent
                    ? L("已签发长期端到端背书", "Endorsed browser (persistent)")
                    : L("已签发 7 天临时端到端背书", "Endorsed browser (7 days)")
            } else {
                bannerMessage = L("已签发设备端到端背书", "Device endorsed")
            }
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func revokeDevice(_ targetId: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("DELETE", path: "/native/cloud/devices/\(targetId)")
            bannerMessage = L("已吊销设备并断开中继", "Device revoked")
            Haptics.light()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func resetRootDevice() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/reset-root",
                body: ["deviceName": UIDevice.current.name]
            )
            bannerMessage = L("已重置设备信任并将本机设为新根设备", "Reset device trust and set as new root")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func joinCloudInvite(_ qrLink: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/invite/join",
                body: ["qrLink": qrLink, "deviceName": UIDevice.current.name]
            )
            bannerMessage = L("已扫码加入账号并完成端到端背书", "Joined account and endorsed")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
            if dismissOnPair && store.isPaired {
                dismiss()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func openInviteQRSheet() async {
        activeInviteID = nil
        activeInviteQRLink = ""
        activeInviteExpired = false
        showInviteQRSheet = true
        await startInviteSession()
    }

    @MainActor
    private func startInviteSession() async {
        activeInviteExpired = false
        errorMessage = nil
        do {
            let res: MobileCloudInviteStartResponse = try await LeverBridge.shared.request(
                "POST",
                path: "/native/cloud/invite/start",
                body: ["deviceName": UIDevice.current.name]
            )
            activeInviteID = res.inviteId
            activeInviteQRLink = res.qrLink
        } catch {
            activeInviteExpired = true
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func pollActiveInviteLoop() async {
        guard let inviteId = activeInviteID, !inviteId.isEmpty else { return }
        while showInviteQRSheet && activeInviteID == inviteId && !Task.isCancelled {
            try? await Task.sleep(nanoseconds: 1_200_000_000)
            guard showInviteQRSheet && activeInviteID == inviteId && !Task.isCancelled else { break }
            do {
                let res: MobileCloudInvitePollResponse = try await LeverBridge.shared.request(
                    "POST",
                    path: "/native/cloud/invite/poll",
                    body: ["inviteId": inviteId]
                )
                if res.status == "approved" {
                    let devName = res.device?.name?.trimmingCharacters(in: .whitespacesAndNewlines)
                    let label = (devName?.isEmpty == false) ? devName! : L("新设备", "New Device")
                    activeInviteID = nil
                    showInviteQRSheet = false
                    bannerMessage = L("已添加并背书「\(label)」", "Added & endorsed \"\(label)\"")
                    Haptics.success()
                    await loadAll()
                    break
                } else if res.status == "expired" || res.status == "consumed" {
                    activeInviteID = nil
                    activeInviteExpired = true
                    break
                }
            } catch {
                activeInviteID = nil
                activeInviteExpired = true
                errorMessage = error.localizedDescription
                break
            }
        }
    }

    @MainActor
    private func cancelActiveInvite() async {
        guard let inviteId = activeInviteID, !inviteId.isEmpty else { return }
        activeInviteID = nil
        try? await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/invite/cancel", body: ["inviteId": inviteId])
    }

    private static func isCloudInviteLink(_ raw: String) -> Bool {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "leverdevice",
              comps.host?.lowercased() == "cloud-invite" else {
            return false
        }
        let items = comps.queryItems ?? []
        let id = items.first(where: { $0.name == "id" })?.value ?? ""
        let key = items.first(where: { $0.name == "k" })?.value ?? ""
        return !id.isEmpty && !key.isEmpty
    }

    private static let qrCIContext = CIContext()
    private static let qrImageCache: NSCache<NSString, UIImage> = {
        let c = NSCache<NSString, UIImage>()
        c.countLimit = 16
        return c
    }()

    private static func generateQRImage(from text: String) -> UIImage? {
        guard !text.isEmpty else { return nil }
        let key = text as NSString
        if let cached = qrImageCache.object(forKey: key) {
            return cached
        }
        guard let data = text.data(using: .utf8) else { return nil }
        let filter = CIFilter.qrCodeGenerator()
        filter.message = data
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        let scaled = output.transformed(by: CGAffineTransform(scaleX: 8, y: 8))
        guard let cgImage = qrCIContext.createCGImage(scaled, from: scaled.extent) else { return nil }
        let image = UIImage(cgImage: cgImage)
        qrImageCache.setObject(image, forKey: key)
        return image
    }

    private static func parseWebQR(_ raw: String) -> (name: String, isWeb: Bool)? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "leverdevice",
              comps.host?.lowercased() == "web-auth" else {
            return nil
        }
        let items = comps.queryItems ?? []
        let id = items.first(where: { $0.name == "id" })?.value ?? ""
        let dev = items.first(where: { $0.name == "dev" })?.value ?? ""
        let pub = items.first(where: { $0.name == "pub" })?.value ?? ""
        guard !id.isEmpty, !dev.isEmpty, !pub.isEmpty else { return nil }
        let plat = items.first(where: { $0.name == "plat" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let isWeb = plat.isEmpty || plat == "web" || plat == "web_ephemeral"
        let name = items.first(where: { $0.name == "name" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedName = (name?.isEmpty == false) ? name! : (isWeb ? "Web Browser" : "Lever")
        return (resolvedName, isWeb)
    }

    @MainActor
    private func approveWebQR(_ link: String, deviceName: String, isWeb: Bool, persistent: Bool) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/web-qr/approve",
                body: WebQRApproveBody(qrLink: link, persistent: persistent)
            )
            if isWeb {
                bannerMessage = persistent
                    ? L("已批准「\(deviceName)」长期登录", "Approved \"\(deviceName)\" (persistent)")
                    : L("已批准「\(deviceName)」临时网页登录（7 天自动过期）", "Approved \"\(deviceName)\" temporary web login (7 days)")
            } else {
                bannerMessage = L("已批准「\(deviceName)」登录并完成端到端背书", "Approved & endorsed \"\(deviceName)\"")
            }
            Haptics.success()
            await loadAll()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func logoutCloud() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/logout")
            bannerMessage = L("已退出 Lever Cloud", "Signed out")
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func deleteCloudAccount() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("DELETE", path: "/native/cloud/account")
            showDeleteSheet = false
            bannerMessage = L("已注销 Lever Cloud 账号", "Cloud account deleted")
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            if CloudAccountProfileHelper.isReauthRequired(error.localizedDescription) {
                showDeleteSheet = false
                triggerReauth { await deleteCloudAccount() }
                return
            }
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    @discardableResult
    private func saveRelayConfig() async -> Bool {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        struct RelaySaveBody: Encodable {
            let enabled: Bool
            let endpoint: String
            let quicPort: Int
            let secret: String
            let tlsPin: String
        }
        let portVal = Int(relayQuicPort.trimmingCharacters(in: .whitespacesAndNewlines)) ?? 0
        do {
            try await LeverBridge.shared.requestVoid(
                "PUT",
                path: "/native/relay/config",
                body: RelaySaveBody(
                    enabled: relayEnabled,
                    endpoint: relayEndpoint.trimmingCharacters(in: .whitespacesAndNewlines),
                    quicPort: portVal,
                    secret: relaySecret.trimmingCharacters(in: .whitespacesAndNewlines),
                    tlsPin: relayTlsPin.trimmingCharacters(in: .whitespacesAndNewlines)
                )
            )
            relaySecret = ""
            bannerMessage = relayEnabled ? L("自建中继配置已生效", "Self-hosted relay saved") : L("已关闭自建中继", "Self-hosted relay disabled")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
            return true
        } catch {
            errorMessage = error.localizedDescription
            return false
        }
    }
}

// MARK: - 6. 新设备登录确认提醒卡与核对 Sheet

struct DeviceEndorsementBannerView: View {
    let devices: [MobileCloudDevice]
    let onTap: () -> Void

    private var first: MobileCloudDevice? { devices.first }
    private var isMulti: Bool { devices.count > 1 }

    private var subtitleText: String {
        guard let first else { return "" }
        if isMulti {
            let names = devices.prefix(3).map { $0.name.components(separatedBy: " · ").first ?? $0.name }
            return names.joined(separator: L("、", ", "))
        }
        let code = first.resolvedSafetyCode
        if !code.isEmpty {
            return "\(first.name) · \(code)"
        }
        return first.name
    }

    var body: some View {
        if let first {
            Button(action: onTap) {
                HStack(spacing: 10) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(LeverTheme.approvalAmberSoft)
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(LeverTheme.approvalAmber.opacity(0.26), lineWidth: 0.75)
                            )
                        Image(systemName: first.platformSymbolName)
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(LeverTheme.approvalAmber)
                    }
                    .frame(width: 34, height: 34)

                    VStack(alignment: .leading, spacing: 2) {
                        Text(isMulti
                             ? L("\(devices.count) 台新设备待确认", "\(devices.count) new devices awaiting approval")
                             : L("新设备等待确认", "New device awaiting approval"))
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        Text(subtitleText)
                            .font(.system(size: 12, weight: .regular))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .monospacedDigit()
                            .lineLimit(1)
                    }

                    Spacer(minLength: 8)

                    Text(isMulti ? L("逐台核对", "Review") : L("核对", "Review"))
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.userBubbleInk)
                        .padding(.horizontal, 12)
                        .frame(height: 28)
                        .background(Capsule().fill(LeverTheme.userBubbleBg))
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 10)
                .background(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .fill(LeverTheme.surface)
                        .shadow(color: .black.opacity(0.06), radius: 10, x: 0, y: 4)
                )
                .overlay(
                    RoundedRectangle(cornerRadius: 18, style: .continuous)
                        .strokeBorder(LeverTheme.approvalAmber.opacity(0.28), lineWidth: 0.9)
                )
            }
            .buttonStyle(.plain)
            .padding(.horizontal, 14)
            .padding(.top, 2)
            .padding(.bottom, 10)
        }
    }
}

struct DeviceEndorsementSheetView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore

    @State private var step: SheetStep = .review
    @State private var leaseByDevice: [String: Bool] = [:] // true = persistent, false = 7d
    @State private var isSubmitting = false
    @State private var errorMessage: String? = nil
    @State private var approvedDeviceName = ""

    private enum SheetStep {
        case review
        case confirmDeny
        case approved
    }

    private var pendingDevices: [MobileCloudDevice] {
        store.pendingCloudEndorsementDevices
    }

    private var selectedDevice: MobileCloudDevice? {
        if let targetId = store.selectedEndorsementDeviceId,
           let match = pendingDevices.first(where: { $0.id == targetId }) {
            return match
        }
        return pendingDevices.first
    }

    private var isPersistent: Bool {
        guard let dev = selectedDevice else { return false }
        return leaseByDevice[dev.id] ?? false
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            if step == .approved {
                approvedBody
            } else if step == .confirmDeny, let dev = selectedDevice {
                denyConfirmBody(dev)
            } else if let dev = selectedDevice {
                reviewBody(dev)
            } else {
                emptyResolvedBody
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, 18)
        .padding(.bottom, 22)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface)
        .onChange(of: pendingDevices.map(\.id)) { _, ids in
            guard step != .approved else { return }
            if ids.isEmpty {
                dismiss()
            } else if let sel = store.selectedEndorsementDeviceId, !ids.contains(sel) {
                store.selectedEndorsementDeviceId = ids.first
                step = .review
            }
        }
        .task {
            await store.refreshCloudSummary(cachedFirst: false)
        }
    }

    private func reviewBody(_ dev: MobileCloudDevice) -> some View {
        let code = dev.resolvedSafetyCode
        let email = store.cloudStatus?.email ?? ""
        return VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 6) {
                Image(systemName: "checkmark.shield.fill")
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.approvalAmber)
                Text(L("Lever Cloud · 端到端背书", "Lever Cloud · End-to-End Trust"))
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Spacer()
                Button {
                    dismiss()
                } label: {
                    Image(systemName: "xmark")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 28, height: 28)
                        .background(Circle().fill(LeverTheme.surfaceInset))
                }
                .buttonStyle(.plain)
            }

            if pendingDevices.count > 1 {
                Picker(L("待确认设备", "Pending devices"), selection: Binding(
                    get: { dev.id },
                    set: { nextId in
                        store.selectedEndorsementDeviceId = nextId
                        step = .review
                        errorMessage = nil
                    }
                )) {
                    ForEach(pendingDevices) { item in
                        Text(item.name.components(separatedBy: " · ").first ?? item.name)
                            .tag(item.id)
                    }
                }
                .pickerStyle(.segmented)
            }

            VStack(alignment: .leading, spacing: 4) {
                Text(dev.isWebPlatform
                     ? L("这是你刚登录的浏览器吗？", "Did you just sign in on this browser?")
                     : L("这是你刚登录的新设备吗？", "Did you just sign in on this device?"))
                    .font(.system(size: 18, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                Text(L("核对下方信息与新设备屏幕一致后批准，批准后即可安全访问你的 Lever 工作台。",
                       "Verify the details match your new screen before approving encrypted access to your hosts."))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            VStack(spacing: 0) {
                HStack(spacing: 12) {
                    ZStack {
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .fill(LeverTheme.surface)
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
                            )
                        Image(systemName: dev.platformSymbolName)
                            .font(.system(size: 17, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .frame(width: 40, height: 40)

                    VStack(alignment: .leading, spacing: 3) {
                        HStack(spacing: 6) {
                            Text(dev.name)
                                .font(.system(size: 14.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)
                            Text(dev.kindLabel)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(
                                    RoundedRectangle(cornerRadius: 5, style: .continuous)
                                        .fill(LeverTheme.surfacePill)
                                )
                        }
                        if !email.isEmpty {
                            Text(email)
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                    }
                    Spacer(minLength: 0)
                }
                .padding(13)

                if !code.isEmpty {
                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)

                    HStack {
                        Text(L("安全核对码", "Safety code"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        Text(code)
                            .font(.system(size: 13, weight: .semibold, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 9)
                            .padding(.vertical, 4)
                            .background(
                                RoundedRectangle(cornerRadius: 6, style: .continuous)
                                    .fill(LeverTheme.surface)
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                                    )
                            )
                    }
                    .padding(.horizontal, 13)
                    .padding(.vertical, 10)
                }
            }
            .background(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .fill(LeverTheme.surfaceElevated)
            )
            .overlay(
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
            )

            if dev.isWebPlatform {
                VStack(alignment: .leading, spacing: 6) {
                    Picker(L("访问期限", "Access duration"), selection: Binding(
                        get: { leaseByDevice[dev.id] ?? false },
                        set: { leaseByDevice[dev.id] = $0 }
                    )) {
                        Text(L("允许访问 7 天", "7 days")).tag(false)
                        Text(L("长期访问", "Permanent")).tag(true)
                    }
                    .pickerStyle(.segmented)

                    Text(isPersistent
                         ? L("仅推荐用于你本人常用浏览器，可随时在设备列表中撤销。",
                             "Recommended only for your personal browser. Revocable anytime.")
                         : L("默认 7 天后自动失效，适合临时或办公浏览器，随时可撤销。",
                             "Expires automatically in 7 days. Revocable anytime."))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }

            if let errorMessage, !errorMessage.isEmpty {
                Text(errorMessage)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.unreadRed)
            }

            VStack(spacing: 8) {
                Button {
                    Task { await submitApprove(dev) }
                } label: {
                    HStack(spacing: 6) {
                        if isSubmitting {
                            ProgressView()
                                .tint(LeverTheme.userBubbleInk)
                                .scaleEffect(0.85)
                        } else {
                            Image(systemName: "checkmark.shield")
                                .font(.system(size: 14, weight: .semibold))
                        }
                        Text(dev.isWebPlatform
                             ? (isPersistent ? L("批准长期访问", "Approve permanently") : L("批准访问 7 天", "Approve for 7 days"))
                             : L("批准此设备", "Approve device"))
                            .font(.system(size: 14.5, weight: .semibold))
                    }
                    .foregroundStyle(LeverTheme.userBubbleInk)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(LeverTheme.userBubbleBg)
                    )
                }
                .buttonStyle(.plain)
                .disabled(isSubmitting)

                HStack {
                    Button {
                        errorMessage = nil
                        step = .confirmDeny
                    } label: {
                        Text(L("不是我", "Not me"))
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.vertical, 6)
                            .padding(.horizontal, 4)
                    }
                    .buttonStyle(.plain)
                    .disabled(isSubmitting)

                    Spacer()

                    Button {
                        dismiss()
                    } label: {
                        Text(L("稍后处理", "Later"))
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.vertical, 6)
                            .padding(.horizontal, 4)
                    }
                    .buttonStyle(.plain)
                    .disabled(isSubmitting)
                }
            }
        }
    }

    private func denyConfirmBody(_ dev: MobileCloudDevice) -> some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 6) {
                Image(systemName: "exclamationmark.shield.fill")
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.unreadRed)
                Text(L("安全防护", "Security protection"))
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.unreadRed)
                Spacer()
            }

            VStack(alignment: .leading, spacing: 6) {
                Text(L("拒绝并撤销「\(dev.name)」？", "Reject and revoke “\(dev.name)”?"))
                    .font(.system(size: 18, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                Text(L("将立即撤销这台设备的云端注册记录，阻止其访问任何 Lever 主机。如非你本人操作，建议检查账号活跃会话。",
                       "Immediately revokes this device registration and blocks access to all hosts. Review active sessions if this wasn't you."))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if let errorMessage, !errorMessage.isEmpty {
                Text(errorMessage)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.unreadRed)
            }

            VStack(spacing: 8) {
                Button {
                    Task { await submitReject(dev) }
                } label: {
                    HStack(spacing: 6) {
                        if isSubmitting {
                            ProgressView()
                                .tint(.white)
                                .scaleEffect(0.85)
                        }
                        Text(L("确认拒绝并撤销", "Reject & revoke"))
                            .font(.system(size: 14.5, weight: .semibold))
                    }
                    .foregroundStyle(.white)
                    .frame(maxWidth: .infinity)
                    .frame(height: 44)
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(LeverTheme.unreadRed)
                    )
                }
                .buttonStyle(.plain)
                .disabled(isSubmitting)

                Button {
                    errorMessage = nil
                    step = .review
                } label: {
                    Text(L("返回核对", "Back"))
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .frame(maxWidth: .infinity)
                        .frame(height: 40)
                        .background(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .fill(LeverTheme.surfaceInset)
                        )
                }
                .buttonStyle(.plain)
                .disabled(isSubmitting)
            }
        }
    }

    private var approvedBody: some View {
        VStack(spacing: 10) {
            ZStack {
                RoundedRectangle(cornerRadius: 14, style: .continuous)
                    .fill(LeverTheme.runningEmeraldSoft)
                Image(systemName: "checkmark.shield.fill")
                    .font(.system(size: 22, weight: .semibold))
                    .foregroundStyle(LeverTheme.runningEmerald)
            }
            .frame(width: 48, height: 48)

            Text(L("已签发端到端背书", "Device endorsed"))
                .font(.system(size: 16.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            Text(L("「\(approvedDeviceName)」已获得信任，正在建立加密连接…",
                   "“\(approvedDeviceName)” is now trusted and connecting…"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 24)
    }

    private var emptyResolvedBody: some View {
        VStack(spacing: 10) {
            Text(L("没有待确认的设备请求", "No pending device requests"))
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(L("该请求可能已在其他设备上批准或已失效。", "This request may have been handled on another device or expired."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
            Button {
                dismiss()
            } label: {
                Text(L("关闭", "Close"))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 20)
                    .frame(height: 36)
                    .background(Capsule().fill(LeverTheme.surfaceInset))
            }
            .buttonStyle(.plain)
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 20)
    }

    @MainActor
    private func submitApprove(_ dev: MobileCloudDevice) async {
        guard !isSubmitting else { return }
        isSubmitting = true
        errorMessage = nil
        let persistent = dev.isWebPlatform ? (leaseByDevice[dev.id] ?? false) : true
        let wasLast = pendingDevices.count <= 1
        approvedDeviceName = dev.name
        do {
            try await store.endorseCloudDevice(dev, persistent: persistent)
            Haptics.success()
            if wasLast {
                step = .approved
                isSubmitting = false
                try? await Task.sleep(for: .milliseconds(650))
                dismiss()
            } else {
                isSubmitting = false
                step = .review
            }
        } catch {
            isSubmitting = false
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func submitReject(_ dev: MobileCloudDevice) async {
        guard !isSubmitting else { return }
        isSubmitting = true
        errorMessage = nil
        let wasLast = pendingDevices.count <= 1
        do {
            try await store.revokeCloudDevice(dev)
            Haptics.light()
            isSubmitting = false
            if wasLast {
                dismiss()
            } else {
                step = .review
            }
        } catch {
            isSubmitting = false
            errorMessage = error.localizedDescription
        }
    }
}
