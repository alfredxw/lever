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
        if store.pushTargets.hub && !store.pushTargets.directHostIds.isEmpty {
            return L("Lever Hub + 直连主机", "Lever Hub + Direct Host")
        }
        if store.pushTargets.hub {
            return "Lever Hub"
        }
        if !store.pushTargets.directHostIds.isEmpty {
            return L("局域网直连主机", "LAN Direct Host")
        }
        return store.isDirectMode ? L("直连主机", "Direct Host") : "Lever Hub"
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
                             : (store.isDirectMode
                                ? L("当前直连主机未配置 APNs / Push Relay（数据目录放 push.json 即可启用）", "This direct host has no APNs / Push Relay configured (add push.json in its data directory to enable)")
                                : L("当前 Hub 尚未配置 APNs 推送服务", "This Hub does not have APNs push configured")))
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
                             ? L("本机解密后展示 Agent 名与话题标题（APNs 全程加密传输）", "Decrypted on device to show Agent name and topic title (encrypted in transit via APNs)")
                             : L("锁屏仅展示泛化提示，不显示 Agent 名与话题标题", "Shows a generic alert on the Lock Screen without Agent or topic details"))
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
        if !store.isDirectMode {
            await store.refreshPushSettings()
        }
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
            if store.isDirectMode {
                return L(
                    "\(store.liveActivityMode.descriptionText)。当前直连主机未配置 APNs / Push Relay，锁屏后台无法实时更新，因此不会创建离线灵动岛；在电脑端数据目录配置 push.json 或连接 Hub 即可启用。",
                    "\(store.liveActivityMode.descriptionText) This direct host has no APNs / Push Relay configured, so background updates are unavailable. Add push.json in Desktop's data directory or connect via Hub to enable."
                )
            }
            return L(
                "\(store.liveActivityMode.descriptionText)。当前 Hub 尚未配置 APNs 推送服务，灵动岛暂不可用。",
                "\(store.liveActivityMode.descriptionText) This Hub does not have APNs push configured, so Live Activities are unavailable."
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
                            Text(L("新对话与跟随全局的 Agent 默认权限", "Default permission for new chats and global-default Agents"))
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

                        VStack(alignment: .leading, spacing: 8) {
                            Text(L("接收委派会话归组", "Incoming Delegation Grouping"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Picker(
                                L("接收委派会话归组", "Incoming Delegation Grouping"),
                                selection: delegationFieldBinding(
                                    get: { chatMode },
                                    set: { chatMode = $0 }
                                )
                            ) {
                                Text(L("合并对话", "Single Chat")).tag("single")
                                Text(L("按发起方", "By Sender")).tag("bySender")
                                Text(L("每次新对话", "New Chat")).tag("newChat")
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

// MARK: - 5. Lever Cloud 与独立盲中继

struct MobileCloudEntitlements: Decodable, Equatable {
    let plan: String?
    let status: String?
    let monthlyRelayBytes: Int64?
    let usedBytesIn: Int64?
    let usedBytesOut: Int64?
}

struct MobileCloudDevice: Decodable, Identifiable, Equatable {
    let id: String
    let name: String
    let platform: String
    let role: String
    let isRoot: Bool
    let online: Bool
    let revokedAt: String?
    let verifiedEndorsed: Bool?
    let current: Bool?
}

struct MobileCloudAuthProvider: Decodable, Identifiable, Equatable {
    let id: String
    let name: String
    let webFlow: Bool
    let nativeIos: Bool?
}

struct MobileCloudAuthProvidersResponse: Decodable, Equatable {
    let emailOtp: Bool
    let oauth: [MobileCloudAuthProvider]
}

struct MobileCloudAuthIdentity: Decodable, Identifiable, Equatable {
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

struct MobileCloudStatus: Decodable, Equatable {
    let enabled: Bool
    let signedIn: Bool
    let controlPlaneUrl: String?
    let email: String?
    let accountId: String?
    let deviceId: String?
    let registered: Bool
    let isRoot: Bool
    let endorsed: Bool
    let entitlements: MobileCloudEntitlements?
    let devices: [MobileCloudDevice]?
    let identities: [MobileCloudAuthIdentity]?
}

struct MobileRelayConfigStatus: Decodable, Equatable {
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
    let recoveryKey: String?
}

private struct MobileCloudRecoverResponse: Decodable {
    let recoveryKey: String?
}

private struct MobileCloudSyncResponse: Decodable {
    let syncedHosts: Int?
}

struct CloudRelaySettingsView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    var dismissOnPair: Bool = false

    @State private var cloudStatus: MobileCloudStatus?
    @State private var relayStatus: MobileRelayConfigStatus?
    @State private var isLoading = false
    @State private var isBusy = false
    @State private var bannerMessage: String?
    @State private var errorMessage: String?

    // Cloud OTP & OAuth form
    @State private var emailInput = ""
    @State private var codeInput = ""
    @State private var otpSent = false
    @State private var showAdvancedCloud = false
    @State private var controlPlaneInput = ""
    @State private var recoveryKeyBanner = ""
    @State private var authProviders: [MobileCloudAuthProvider] = []
    @State private var activeOAuthProvider: String? = nil

    // Root recovery, Web QR approver & delete account dialogs
    @State private var showRecoverDialog = false
    @State private var recoverKeyInput = ""
    @State private var showDeleteConfirm = false
    @State private var showWebQRScanner = false
    @State private var pendingWebQRLink: String?
    @State private var pendingWebQRName: String = ""

    // Standalone blind relay form
    @State private var relayEnabled = false
    @State private var relayEndpoint = ""
    @State private var relayQuicPort = ""
    @State private var relaySecret = ""
    @State private var relayTlsPin = ""
    @State private var relayFormLoaded = false

    private var activeCloudDevices: [MobileCloudDevice] {
        (cloudStatus?.devices ?? []).filter { ($0.revokedAt ?? "").isEmpty }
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
        cloudStatus?.identities ?? []
    }

    private var linkableProviders: [MobileCloudAuthProvider] {
        let linked = Set(linkedIdentities.map(\.provider))
        return availableIOSProviders.filter { !linked.contains($0.id) }
    }

    var body: some View {
        List {
            if let banner = bannerMessage, !banner.isEmpty {
                Section {
                    HStack(spacing: 8) {
                        Image(systemName: "checkmark.circle.fill")
                            .foregroundStyle(LeverTheme.runningEmerald)
                        Text(banner)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                }
            }

            if let err = errorMessage, !err.isEmpty {
                Section {
                    Text(err)
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.unreadRed)
                }
            }

            if !recoveryKeyBanner.isEmpty {
                Section(L("请立即保存离线恢复密钥（仅显示一次）", "Save Recovery Key Offline (Shown Once)")) {
                    Text(L("若所有已背书设备丢失，仅此恢复密钥可在新设备上重建根设备身份；Lever Cloud 不保存明文。", "If all endorsed devices are lost, only this key can recover root trust. Lever Cloud does not store it."))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    Text(recoveryKeyBanner)
                        .font(.system(size: 13, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .textSelection(.enabled)

                    HStack {
                        Button {
                            UIPasteboard.general.string = recoveryKeyBanner
                            Haptics.success()
                            bannerMessage = L("已复制离线恢复密钥", "Recovery key copied")
                        } label: {
                            Label(L("复制密钥", "Copy Key"), systemImage: "doc.on.doc")
                        }
                        Spacer()
                        Button(L("我已保存", "Saved")) {
                            recoveryKeyBanner = ""
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                    }
                }
            }

            // 1. Lever Cloud
            Section {
                if cloudStatus?.signedIn == true {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack(spacing: 8) {
                            Circle()
                                .fill(cloudStatus?.endorsed == true ? LeverTheme.runningEmerald : LeverTheme.approvalAmber)
                                .frame(width: 8, height: 8)
                            Text(cloudStatus?.email ?? "Lever Cloud")
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                            if let plan = cloudStatus?.entitlements?.plan, !plan.isEmpty {
                                Text(plan.uppercased())
                                    .font(.system(size: 11, weight: .semibold))
                                    .padding(.horizontal, 7)
                                    .padding(.vertical, 2)
                                    .background(LeverTheme.surfacePill)
                                    .clipShape(Capsule())
                            }
                        }
                        Text(cloudAccountSubtitle)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .padding(.vertical, 2)

                    Button {
                        Task { await syncCloudHosts() }
                    } label: {
                        HStack {
                            Label(L("同步云端设备并自动握手", "Sync Cloud Devices"), systemImage: "arrow.triangle.2.circlepath")
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                            if isBusy { ProgressView().scaleEffect(0.8) }
                        }
                    }
                    .disabled(isBusy)

                    if cloudStatus?.endorsed == true {
                        Button {
                            Haptics.light()
                            showWebQRScanner = true
                        } label: {
                            Label(L("扫码批准临时网页登录", "Scan QR to Approve Web Login"), systemImage: "qrcode.viewfinder")
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }
                        .disabled(isBusy)
                    } else {
                        Button {
                            showRecoverDialog = true
                        } label: {
                            Label(L("使用离线恢复密钥接管根设备", "Recover Root with Recovery Key"), systemImage: "key")
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }
                        .disabled(isBusy)
                    }

                    Button {
                        Task { await logoutCloud() }
                    } label: {
                        Label(L("退出 Lever Cloud", "Sign Out"), systemImage: "rectangle.portrait.and.arrow.right")
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .disabled(isBusy)

                    Button(role: .destructive) {
                        showDeleteConfirm = true
                    } label: {
                        Label(L("注销 Lever Cloud 账号", "Delete Cloud Account"), systemImage: "trash")
                    }
                    .disabled(isBusy)
                } else {
                    Text(
                        availableIOSProviders.isEmpty
                            ? L("使用邮箱验证码登录即可跨网端到端直连名下电脑，并自动启用推送与灵动岛。", "Sign in with email OTP to connect to your computers E2EE across networks with Push & Live Activity.")
                            : L("支持 Apple、Google、GitHub 一键登录或邮箱验证码登录，自动发现名下电脑并启用加密推送。", "Sign in with Apple, Google, GitHub, or email OTP to connect to your computers E2EE with Push & Live Activity.")
                    )
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)

                    if !availableIOSProviders.isEmpty {
                        VStack(spacing: 10) {
                            ForEach(availableIOSProviders) { provider in
                                let isApple = provider.id == "apple"
                                Button {
                                    Haptics.light()
                                    Task { await performOAuth(provider: provider, intent: "login") }
                                } label: {
                                    HStack(spacing: 8) {
                                        if activeOAuthProvider == provider.id {
                                            ProgressView()
                                                .tint(isApple ? LeverTheme.surface : LeverTheme.inkPrimary)
                                                .scaleEffect(0.85)
                                        } else {
                                            Image(systemName: Self.providerSymbolName(provider.id))
                                                .font(.system(size: 15, weight: .semibold))
                                        }
                                        Text(Self.providerSignInTitle(provider))
                                            .font(.system(size: 15, weight: .semibold))
                                    }
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 44)
                                    .background(isApple ? LeverTheme.inkPrimary : LeverTheme.surfacePill)
                                    .foregroundStyle(isApple ? LeverTheme.surface : LeverTheme.inkPrimary)
                                    .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                }
                                .buttonStyle(.plain)
                                .disabled(isBusy)
                            }
                        }
                        .padding(.vertical, 4)

                        HStack(spacing: 10) {
                            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                            Text(L("或使用邮箱验证码", "Or continue with email"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                        }
                        .padding(.vertical, 2)
                    }

                    TextField(L("输入邮箱地址", "Email address"), text: $emailInput)
                        .keyboardType(.emailAddress)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .foregroundStyle(LeverTheme.inkPrimary)

                    if otpSent {
                        TextField(L("6 位验证码", "6-digit code"), text: $codeInput)
                            .keyboardType(.numberPad)
                            .font(.system(size: 15, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkPrimary)

                        HStack {
                            Button {
                                Task { await verifyCloudOTP() }
                            } label: {
                                HStack(spacing: 6) {
                                    if isBusy { ProgressView().scaleEffect(0.8) }
                                    Text(L("验证并登录", "Verify & Sign In"))
                                        .fontWeight(.semibold)
                                }
                            }
                            .disabled(isBusy || codeInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                            Spacer()

                            Button(L("重新发送", "Resend")) {
                                Task { await startCloudOTP() }
                            }
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .disabled(isBusy)
                        }
                    } else {
                        Button {
                            Task { await startCloudOTP() }
                        } label: {
                            HStack(spacing: 6) {
                                if isBusy { ProgressView().scaleEffect(0.8) }
                                Text(L("发送验证码", "Send Code"))
                                    .fontWeight(.semibold)
                            }
                        }
                        .disabled(isBusy || emailInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }

                    DisclosureGroup(L("自定义控制面地址（可选）", "Custom Control Plane URL (Optional)"), isExpanded: $showAdvancedCloud) {
                        HStack {
                            TextField("https://api.lever.wang", text: $controlPlaneInput)
                                .keyboardType(.URL)
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                                .font(.system(size: 13.5, design: .monospaced))
                            Button(L("刷新", "Refresh")) {
                                Task { await loadProviders() }
                            }
                            .font(.system(size: 13, weight: .medium))
                            .disabled(isBusy)
                        }
                    }
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                }
            } header: {
                Text("Lever Cloud")
            }

            // 1.5 Linked Sign-In Methods
            if cloudStatus?.signedIn == true && (!linkedIdentities.isEmpty || !linkableProviders.isEmpty) {
                Section(L("已关联登录方式", "Linked Sign-In Methods")) {
                    ForEach(linkedIdentities) { identity in
                        HStack(spacing: 10) {
                            Image(systemName: Self.providerSymbolName(identity.provider))
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 20)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(Self.providerDisplayName(identity.provider))
                                    .font(.system(size: 14.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                if let email = identity.email, !email.isEmpty {
                                    Text(email)
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                            Spacer()
                        }
                        .swipeActions {
                            if linkedIdentities.count > 1 {
                                Button(L("解绑", "Unlink"), role: .destructive) {
                                    Task { await unlinkIdentity(identity.provider) }
                                }
                            }
                        }
                    }
                    ForEach(linkableProviders) { provider in
                        Button {
                            Haptics.light()
                            Task { await performOAuth(provider: provider, intent: "link") }
                        } label: {
                            HStack {
                                Label(
                                    L("关联 \(Self.providerDisplayName(provider.id)) 登录", "Link \(Self.providerDisplayName(provider.id))"),
                                    systemImage: Self.providerSymbolName(provider.id)
                                )
                                .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer()
                                if activeOAuthProvider == provider.id {
                                    ProgressView().scaleEffect(0.8)
                                }
                            }
                        }
                        .disabled(isBusy)
                    }
                }
            }

            // 2. Cloud Devices (Endorse / Revoke)
            if cloudStatus?.signedIn == true && !activeCloudDevices.isEmpty {
                Section(L("云端设备 (\(activeCloudDevices.count))", "Cloud Devices (\(activeCloudDevices.count))")) {
                    ForEach(activeCloudDevices) { dev in
                        HStack(spacing: 10) {
                            Circle()
                                .fill(dev.online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                                .frame(width: 7, height: 7)
                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    Text(dev.name.isEmpty ? String(dev.id.prefix(8)) : dev.name)
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    if dev.current == true {
                                        Text(L("本机", "This Device"))
                                            .font(.system(size: 11, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                    if dev.isRoot {
                                        Text(L("根设备", "Root"))
                                            .font(.system(size: 11, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                }
                                Text("\(dev.platform) · \(dev.role) · \((dev.verifiedEndorsed == true) ? L("已背书", "Endorsed") : L("待背书", "Pending"))")
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            Spacer()
                            if dev.verifiedEndorsed != true && cloudStatus?.endorsed == true {
                                Button(L("背书", "Endorse")) {
                                    Task { await endorseDevice(dev.id) }
                                }
                                .buttonStyle(.borderedProminent)
                                .controlSize(.small)
                                .disabled(isBusy)
                            }
                        }
                        .swipeActions {
                            if dev.current != true {
                                Button(L("吊销", "Revoke"), role: .destructive) {
                                    Task { await revokeDevice(dev.id) }
                                }
                            }
                        }
                    }
                }
            }

            // 3. Standalone Self-Hosted Blind Relay
            Section {
                Toggle(isOn: $relayEnabled) {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(L("启用独立盲中继", "Enable Standalone Blind Relay"))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Text(L("无需账号或数据库，连接自部署的 lever-relay 节点", "Connect to a self-hosted stateless lever-relay without an account"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .tint(LeverTheme.switchTint)

                if relayEnabled {
                    TextField("https://relay.example.com", text: $relayEndpoint)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .font(.system(size: 13.5, design: .monospaced))

                    TextField(L("QUIC UDP 端口（可选，如 443）", "QUIC UDP Port (optional, e.g. 443)"), text: $relayQuicPort)
                        .keyboardType(.numberPad)
                        .font(.system(size: 13.5, design: .monospaced))

                    SecureField(
                        relayStatus?.hasSecret == true
                            ? L("接入密钥（已保存，留空保持不变）", "Secret (saved; leave blank to keep)")
                            : L("接入密钥 RELAY_SECRET", "Relay Secret"),
                        text: $relaySecret
                    )
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .font(.system(size: 13.5, design: .monospaced))

                    TextField(L("自签证书 TLS SPKI 指纹（可选，sha256:...）", "Self-Signed TLS SPKI Pin (optional)"), text: $relayTlsPin)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .font(.system(size: 13, design: .monospaced))
                }

                Button {
                    Task { await saveRelayConfig() }
                } label: {
                    HStack {
                        Text(relayEnabled ? L("保存并应用盲中继", "Save & Apply Relay") : L("保存关闭状态", "Save Disabled State"))
                            .fontWeight(.semibold)
                        Spacer()
                        if isBusy { ProgressView().scaleEffect(0.8) }
                    }
                }
                .disabled(isBusy || (relayEnabled && (relayEndpoint.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || (relaySecret.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && relayStatus?.hasSecret != true))))
            } header: {
                Text(L("独立盲中继（自部署 lever-relay）", "Standalone Blind Relay"))
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(LeverTheme.canvas)
        .navigationTitle(L("Lever Cloud 与盲中继", "Cloud & Relay"))
        .navigationBarTitleDisplayMode(.inline)
        .task {
            await loadAll()
        }
        .alert(L("使用离线恢复密钥接管根设备", "Recover Root Device"), isPresented: $showRecoverDialog) {
            TextField("lvrec_...", text: $recoverKeyInput)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button(L("取消", "Cancel"), role: .cancel) { recoverKeyInput = "" }
            Button(L("确认接管", "Recover")) {
                let rk = recoverKeyInput.trimmingCharacters(in: .whitespacesAndNewlines)
                recoverKeyInput = ""
                if !rk.isEmpty {
                    Task { await recoverRoot(rk) }
                }
            }
        } message: {
            Text(L("输入首次初始化账号时保存的恢复密钥，成功后旧密钥将作废并生成新密钥。", "Enter the recovery key saved during initial account setup. It will be rotated upon success."))
        }
        .sheet(isPresented: $showWebQRScanner) {
            QRScannerSheet(
                title: L("扫码授权网页登录", "Approve Web Login"),
                hint: L("对准陌生电脑网页版 Lever 显示的临时登录二维码", "Align the temporary web login QR code shown in Lever Web")
            ) { scanned in
                showWebQRScanner = false
                if let name = Self.parseWebQRDeviceName(scanned) {
                    pendingWebQRLink = scanned
                    pendingWebQRName = name
                } else {
                    errorMessage = L("未识别到有效的网页临时登录二维码", "Invalid temporary web login QR code")
                }
            }
        }
        .alert(
            L("批准临时网页登录？", "Approve Temporary Web Login?"),
            isPresented: Binding(
                get: { pendingWebQRLink != nil },
                set: { if !$0 { pendingWebQRLink = nil } }
            )
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { pendingWebQRLink = nil }
            Button(L("批准（7 天有效）", "Approve (7 days)")) {
                if let link = pendingWebQRLink {
                    pendingWebQRLink = nil
                    Task { await approveWebQR(link) }
                }
            }
        } message: {
            Text(L(
                "将为「\(pendingWebQRName)」签发 7 天自动过期的临时端到端访问权限，期间可随时在云端设备列表中撤销。",
                "Grants 7-day auto-expiring E2EE access to \"\(pendingWebQRName)\". You can revoke it anytime from Cloud Devices."
            ))
        }
        .alert(L("确认注销 Lever Cloud 账号？", "Delete Lever Cloud Account?"), isPresented: $showDeleteConfirm) {
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("确认注销", "Delete"), role: .destructive) {
                Task { await deleteCloudAccount() }
            }
        } message: {
            Text(L("将永久删除云端账号与背书记录并立即断开云中继，不会影响电脑本地数据。", "Permanently deletes your cloud account and disconnects cloud relays. Local computer data is unaffected."))
        }
    }

    private var cloudAccountSubtitle: String {
        guard let st = cloudStatus else { return "" }
        if !st.endorsed {
            return L("等待已有已背书设备批准背书，或使用离线恢复密钥接管。", "Waiting for endorsement from an existing trusted device, or use your recovery key.")
        }
        var parts: [String] = []
        parts.append(st.isRoot ? L("根设备", "Root Device") : L("已背书", "Endorsed"))
        if let ent = st.entitlements, let cap = ent.monthlyRelayBytes, cap > 0 {
            let used = (ent.usedBytesIn ?? 0) + (ent.usedBytesOut ?? 0)
            parts.append(L("本月已用 \(Self.formatBytes(used)) / \(Self.formatBytes(cap))", "Monthly \(Self.formatBytes(used)) / \(Self.formatBytes(cap))"))
        }
        return parts.joined(separator: " · ")
    }

    private static func formatBytes(_ bytes: Int64) -> String {
        let f = ByteCountFormatter()
        f.countStyle = .binary
        return f.string(fromByteCount: max(0, bytes))
    }

    @MainActor
    private func loadAll() async {
        isLoading = true
        defer { isLoading = false }
        LeverBridge.shared.start()
        if let st: MobileCloudStatus = try? await LeverBridge.shared.request("GET", path: "/native/cloud/status") {
            cloudStatus = st
            if controlPlaneInput.isEmpty, let url = st.controlPlaneUrl {
                controlPlaneInput = url
            }
        }
        await loadProviders()
        if let rs: MobileRelayConfigStatus = try? await LeverBridge.shared.request("GET", path: "/native/relay/config") {
            relayStatus = rs
            if !relayFormLoaded {
                relayEnabled = rs.enabled
                relayEndpoint = rs.endpoint ?? ""
                relayQuicPort = (rs.quicPort ?? 0) > 0 ? String(rs.quicPort ?? 0) : ""
                relayTlsPin = rs.tlsPin ?? ""
                relayFormLoaded = true
            }
        }
    }

    @MainActor
    private func startCloudOTP() async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            var body: [String: String] = ["email": emailInput.trimmingCharacters(in: .whitespacesAndNewlines)]
            let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
            if !cp.isEmpty { body["controlPlaneUrl"] = cp }
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/email/start", body: body)
            otpSent = true
            bannerMessage = L("验证码已发送到邮箱", "Verification code sent")
            Haptics.success()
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
                "email": emailInput.trimmingCharacters(in: .whitespacesAndNewlines),
                "code": codeInput.trimmingCharacters(in: .whitespacesAndNewlines),
                "deviceName": UIDevice.current.name,
            ]
            let cp = controlPlaneInput.trimmingCharacters(in: .whitespacesAndNewlines)
            if !cp.isEmpty { body["controlPlaneUrl"] = cp }
            let res: MobileCloudVerifyResponse = try await LeverBridge.shared.request("POST", path: "/native/cloud/email/verify", body: body)
            otpSent = false
            codeInput = ""
            if let rk = res.recoveryKey, !rk.isEmpty {
                recoveryKeyBanner = rk
            }
            bannerMessage = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
            if dismissOnPair && store.isPaired && recoveryKeyBanner.isEmpty {
                dismiss()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private static func providerSymbolName(_ id: String) -> String {
        switch id {
        case "apple": return "apple.logo"
        case "google": return "g.circle"
        case "github": return "chevron.left.forwardslash.chevron.right"
        case "email": return "envelope"
        default: return "person.crop.circle"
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
        if intent == "link" {
            bannerMessage = L("已关联 \(Self.providerDisplayName(providerID)) 登录", "Linked \(Self.providerDisplayName(providerID))")
            Haptics.success()
            await loadAll()
            return
        }
        if let rk = res.recoveryKey, !rk.isEmpty {
            recoveryKeyBanner = rk
        }
        bannerMessage = L("已登录 Lever Cloud", "Signed in to Lever Cloud")
        Haptics.success()
        await loadAll()
        await store.reloadAfterCloudOrRelayChange()
        if dismissOnPair && store.isPaired && recoveryKeyBanner.isEmpty {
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
            if dismissOnPair && store.isPaired && recoveryKeyBanner.isEmpty {
                dismiss()
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func endorseDevice(_ targetId: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/endorse", body: ["targetDeviceId": targetId])
            bannerMessage = L("已签发设备端到端背书", "Device endorsed")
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
    private func recoverRoot(_ recoveryKey: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            let res: MobileCloudRecoverResponse = try await LeverBridge.shared.request(
                "POST",
                path: "/native/cloud/recover-root",
                body: ["recoveryKey": recoveryKey, "deviceName": UIDevice.current.name]
            )
            if let rk = res.recoveryKey, !rk.isEmpty {
                recoveryKeyBanner = rk
            }
            bannerMessage = L("已接管为新的根设备", "Recovered as new root device")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    private static func parseWebQRDeviceName(_ raw: String) -> String? {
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
        let name = items.first(where: { $0.name == "name" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines)
        return (name?.isEmpty == false) ? name! : "Web Browser"
    }

    @MainActor
    private func approveWebQR(_ link: String) async {
        isBusy = true
        errorMessage = nil
        bannerMessage = nil
        defer { isBusy = false }
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/web-qr/approve", body: ["qrLink": link])
            bannerMessage = L("已批准临时网页登录（7 天自动过期）", "Approved temporary web login (expires in 7 days)")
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
            recoveryKeyBanner = ""
            bannerMessage = L("已退出 Lever Cloud", "Signed out")
            await loadAll()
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
            recoveryKeyBanner = ""
            bannerMessage = L("已注销 Lever Cloud 账号", "Cloud account deleted")
            await loadAll()
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    @MainActor
    private func saveRelayConfig() async {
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
            bannerMessage = relayEnabled ? L("独立盲中继配置已生效", "Standalone relay saved") : L("已关闭独立盲中继", "Standalone relay disabled")
            Haptics.success()
            await loadAll()
            await store.reloadAfterCloudOrRelayChange()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
