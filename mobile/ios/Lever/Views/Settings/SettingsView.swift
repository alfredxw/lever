import SwiftUI
import UIKit

enum SettingsDestination: Hashable {
    case cloudRelay
    case usage
    case notifications
    case chatDisplay
    case agentCollaboration
    case archivedAgents
}

struct SettingsView: View {
    @Bindable var store: LeverStore
    var works: WorksStore? = nil
    var onOpenSettings: (SettingsDestination) -> Void = { _ in }

    @State private var confirmUnpair = false
    @State private var pairAnother = false
    @State private var reconnectTarget: DeviceInfo?
    @State private var unpairTarget: String?
    @State private var cloudStatus: MobileCloudStatus?
    @State private var relayStatus: MobileRelayConfigStatus?
    @State private var showQuickScanner = false
    @State private var pendingWebQRLink: String?
    @State private var pendingWebQRName: String = ""
    @State private var pendingWebQRIsWeb: Bool = true
    @State private var scanBannerMessage: String?
    @State private var scanErrorMessage: String?

    private var isPushOn: Bool {
        store.pushSettings.enabled || store.coreStatus.pushEnabled == true
    }

    private var hasNotificationPermissionIssue: Bool {
        store.systemNotificationStatus == .denied ||
            (store.liveActivityMode != .off && !store.systemLiveActivitiesEnabled)
    }

    private var hasNotificationSyncError: Bool {
        (store.pushErrorMessage?.isEmpty == false) ||
            (store.liveActivityMode != .off && store.liveActivityDiagnostics.lastError?.isEmpty == false)
    }

    private var notificationSummaryText: String {
        if hasNotificationPermissionIssue {
            return L("需开启权限", "Permission needed")
        }
        if hasNotificationSyncError {
            return L("同步异常", "Sync error")
        }
        let liveShort: String? = {
            switch store.liveActivityMode {
            case .always: return L("常驻", "Always")
            case .attention: return L("待处理", "Attention")
            case .off: return nil
            }
        }()
        if let liveShort {
            return isPushOn
                ? L("\(liveShort) · 推送已开", "\(liveShort) · Push On")
                : L("灵动岛\(liveShort)", "Live · \(liveShort)")
        }
        return isPushOn ? L("仅推送通知", "Push Only") : L("已关闭", "Off")
    }

    private var notificationSummaryColor: Color {
        if hasNotificationPermissionIssue {
            return LeverTheme.approvalAmber
        }
        if hasNotificationSyncError {
            return LeverTheme.unreadRed
        }
        return LeverTheme.inkSecondary
    }

    private var primaryAgentConfigDeviceId: String? {
        store.adminManageableDevices.first?.id ?? store.hostDevices.first?.id
    }

    private var isPrimaryPermissionYolo: Bool {
        guard let devId = primaryAgentConfigDeviceId else { return false }
        return store.effectiveGlobalPermissionMode(for: devId) == "yolo"
    }

    private var agentCollaborationSummaryText: String {
        guard let devId = primaryAgentConfigDeviceId else {
            return L("未连接设备", "No devices")
        }
        let modeLabel = store.effectiveGlobalPermissionMode(for: devId) == "yolo" ? "YOLO" : "Auto"
        let vis = store.delegationSettingsByDevice[devId]?.effectiveVisibility ?? "silent"
        let visLabel = vis == "always"
            ? L("始终可见", "Always Visible")
            : (vis == "running" ? L("运行时可见", "While Running") : L("默认静默", "Silent"))
        return "\(modeLabel) · \(visLabel)"
    }

    var body: some View {
        List {
            if let banner = scanBannerMessage, !banner.isEmpty {
                Section {
                    HStack(spacing: 8) {
                        Image(systemName: "checkmark.circle.fill")
                            .foregroundStyle(LeverTheme.runningEmerald)
                        Text(banner)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        Button {
                            scanBannerMessage = nil
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            if let err = scanErrorMessage, !err.isEmpty {
                Section {
                    HStack(spacing: 8) {
                        Image(systemName: "exclamationmark.circle.fill")
                            .foregroundStyle(LeverTheme.unreadRed)
                        Text(err)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                        Spacer()
                        Button {
                            scanErrorMessage = nil
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            // Scheme A: Lever Cloud Identity Card (Apple Settings Profile Card style)
            Section {
                MeAccountIdentityCard(
                    cloud: cloudStatus,
                    relay: relayStatus
                ) {
                    onOpenSettings(.cloudRelay)
                }
            }

            // Connected Computers & Channel Actions
            Section(L("连接设备 (\(store.hostDevices.count))", "Connected Devices (\(store.hostDevices.count))")) {
                if store.hostDevices.isEmpty {
                    Text(L("暂无在线执行机", "No connected hosts"))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else {
                    ForEach(store.hostDevices) { host in
                        let isDirect = store.isDirectPeer(host.id)
                        let rowContent = HStack(spacing: 10) {
                            Image(systemName: host.platform == "darwin" ? "laptopcomputer" : "desktopcomputer")
                                .font(.system(size: 17))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 26)

                            VStack(alignment: .leading, spacing: 2) {
                                Text(host.name)
                                    .font(.system(size: 15, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(hostSubtitle(host))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }

                            Spacer()

                            if isDirect && !host.online {
                                Text(L("重连", "Reconnect"))
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 4)
                                    .background(LeverTheme.surfacePill)
                                    .clipShape(Capsule())
                            } else {
                                HStack(spacing: 5) {
                                    Circle()
                                        .fill(host.online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                                        .frame(width: 7, height: 7)
                                    Text(host.online ? L("在线", "Online") : L("离线", "Offline"))
                                        .font(.system(size: 12.5))
                                        .foregroundStyle(host.online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                                }
                            }

                            if isDirect {
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .padding(.vertical, 2)
                        .contentShape(Rectangle())

                        Group {
                            if isDirect {
                                Button {
                                    Haptics.light()
                                    reconnectTarget = host
                                } label: {
                                    rowContent
                                }
                                .buttonStyle(.plain)
                            } else {
                                rowContent
                            }
                        }
                        .swipeActions {
                            if isDirect {
                                Button(L("解除直连", "Unpair"), role: .destructive) {
                                    unpairTarget = host.id
                                    confirmUnpair = true
                                }
                            }
                        }
                    }
                }

                HStack {
                    Text(L("连接通道", "Channel"))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer()
                    Text(activeChannelSummary)
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }

                if let origin = store.coreStatus.origin, !origin.isEmpty {
                    HStack {
                        Text(L("Hub 地址", "Hub URL"))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        Text(origin)
                            .font(.system(size: 13, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }
                }

                HStack {
                    Text(L("状态同步", "Sync Status"))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer()
                    Text(syncTimeText)
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.runningEmerald)
                }

                Button {
                    Haptics.light()
                    Task { await store.refreshAll(silent: false, forceReconnect: true) }
                } label: {
                    HStack {
                        Label(L("立即同步对话、已读与清理状态", "Sync Chats, Read & Clear States Now"), systemImage: "arrow.clockwise")
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Spacer()
                        if store.isSyncing {
                            ProgressView().scaleEffect(0.78)
                        }
                    }
                }

                Button {
                    Haptics.light()
                    pairAnother = true
                } label: {
                    Label(
                        store.isDemoMode
                            ? L("配对真实电脑或 Hub", "Pair Real Computer or Hub")
                            : L("配对另一台设备", "Pair Another Device"),
                        systemImage: "qrcode.viewfinder"
                    )
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }

            // Compact Paired-Device Usage & Subscription Limits Overview
            Section(L("用量", "Usage")) {
                SettingsUsagePreviewRow(store: store) {
                    onOpenSettings(.usage)
                }
            }

            // Grouped Settings Subpages (3 focused groups)
            Section(L("偏好与策略", "Preferences & Policies")) {
                SettingsNavigationRow(
                    icon: "bell.badge",
                    title: L("通知与灵动岛", "Notifications & Live Activity"),
                    summary: notificationSummaryText,
                    summaryColor: notificationSummaryColor,
                    warningDotColor: hasNotificationPermissionIssue
                        ? LeverTheme.approvalAmber
                        : (hasNotificationSyncError ? LeverTheme.unreadRed : nil)
                ) {
                    onOpenSettings(.notifications)
                }

                SettingsNavigationRow(
                    icon: "bubble.left.and.bubble.right",
                    title: L("聊天与话题", "Chats & Topics"),
                    summary: store.agentSortPreference.label
                ) {
                    onOpenSettings(.chatDisplay)
                }

                SettingsNavigationRow(
                    icon: "cpu",
                    title: L("Agent 与协作", "Agents & Collaboration"),
                    summary: agentCollaborationSummaryText,
                    summaryColor: isPrimaryPermissionYolo ? LeverTheme.unreadRed : LeverTheme.inkSecondary,
                    disabled: store.hostDevices.isEmpty
                ) {
                    onOpenSettings(.agentCollaboration)
                }
            }

            // Appearance directly on Level 1 for 1-tap switching
            Section(L("外观", "Appearance")) {
                Picker(L("外观模式", "Appearance"), selection: $store.themePreference) {
                    ForEach(AppThemePreference.allCases) { pref in
                        Text(pref.label).tag(pref)
                    }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .onChange(of: store.themePreference) { _, _ in
                    Haptics.light()
                }
            }

            // Language directly on Level 1 for 1-tap switching
            Section(L("语言", "Language")) {
                Picker(L("应用语言", "Language"), selection: $store.languagePreference) {
                    ForEach(AppLanguagePreference.allCases) { pref in
                        Text(pref.label).tag(pref)
                    }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .onChange(of: store.languagePreference) { _, _ in
                    Haptics.light()
                }
            }

            // Disconnect / Unpair
            Section {
                Button(role: .destructive) {
                    unpairTarget = nil
                    confirmUnpair = true
                } label: {
                    Label(
                        store.isDemoMode
                            ? L("退出演示模式", "Exit Demo Mode")
                            : (store.isDirectMode ? L("解除当前设备配对", "Unpair This Device") : L("退出当前 Hub 连接", "Disconnect from Hub")),
                        systemImage: store.isDemoMode ? "rectangle.portrait.and.arrow.right" : "link.badge.plus"
                    )
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .background(LeverTheme.canvas)
        .safeAreaInset(edge: .top, spacing: 0) {
            HStack(alignment: .center) {
                Text(L("我", "Me"))
                    .font(.system(size: 27, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Spacer()
                LiquidGlassIconButton(
                    systemImage: "qrcode.viewfinder",
                    accessibilityLabel: L("扫一扫", "Scan QR Code"),
                    size: 36
                ) {
                    scanErrorMessage = nil
                    showQuickScanner = true
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 8)
            .padding(.bottom, 10)
            .background(LeverTheme.surface)
            .overlay(alignment: .bottom) {
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }
        }
        .modifier(SoftBottomScrollEdgeModifier())
        .task {
            await refreshDiagnostics()
            await refreshCloudRelaySummary()
        }
        .onAppear {
            Task { await refreshCloudRelaySummary() }
        }
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willEnterForegroundNotification)) { _ in
            Task {
                await refreshDiagnostics()
                await refreshCloudRelaySummary()
            }
        }
        .sheet(isPresented: $showQuickScanner) {
            QRScannerSheet(
                title: L("扫一扫", "Scan QR Code"),
                hint: cloudStatus?.signedIn == true
                    ? L("对准网页登录、新设备添加或电脑配对二维码", "Align a web login, device invite, or pairing QR code")
                    : L("对准已有设备的添加二维码或电脑配对二维码", "Align a cloud invite QR or computer pairing QR code"),
                validator: { raw in
                    Self.parseWebQR(from: raw) != nil
                        || Self.isCloudInviteQR(raw)
                        || LeverBridge.shared.isValidPairLink(raw)
                }
            ) { scanned in
                showQuickScanner = false
                handleQuickScannedQR(scanned)
            }
        }
        .alert(
            pendingWebQRIsWeb
                ? L("批准临时网页登录？", "Approve Temporary Web Login?")
                : L("批准新设备登录并背书？", "Approve New Device Login?"),
            isPresented: Binding(
                get: { pendingWebQRLink != nil },
                set: { if !$0 { pendingWebQRLink = nil } }
            )
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { pendingWebQRLink = nil }
            Button(pendingWebQRIsWeb ? L("批准（7 天有效）", "Approve (7 days)") : L("批准并背书", "Approve & Endorse")) {
                if let link = pendingWebQRLink {
                    let isWeb = pendingWebQRIsWeb
                    let name = pendingWebQRName
                    pendingWebQRLink = nil
                    Task { await approveWebQR(link, deviceName: name, isWeb: isWeb) }
                }
            }
        } message: {
            Text(
                pendingWebQRIsWeb
                    ? L(
                        "将为「\(pendingWebQRName)」签发 7 天自动过期的临时端到端访问权限，期间可随时在云端设备列表中撤销。",
                        "Grants 7-day auto-expiring E2EE access to \"\(pendingWebQRName)\". You can revoke it anytime from Cloud Devices."
                    )
                    : L(
                        "将允许「\(pendingWebQRName)」登录你的 Lever Cloud 账号并自动签发端到端背书。",
                        "Signs \"\(pendingWebQRName)\" into your Lever Cloud account with E2EE endorsement."
                    )
            )
        }
        .sheet(isPresented: $pairAnother) {
            PairingView(store: store)
        }
        .sheet(item: $reconnectTarget) { device in
            DirectReconnectSheet(store: store, device: device)
        }
        .alert(
            store.isDemoMode
                ? L("退出演示模式？", "Exit Demo Mode?")
                : (unpairTarget != nil || store.isDirectMode ? L("解除设备配对？", "Unpair Device?") : L("退出当前 Hub 连接？", "Disconnect from Hub?")),
            isPresented: $confirmUnpair
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { unpairTarget = nil }
            Button(
                store.isDemoMode
                    ? L("退出演示", "Exit Demo")
                    : (unpairTarget != nil || store.isDirectMode ? L("解除配对", "Unpair") : L("退出连接", "Disconnect")),
                role: .destructive
            ) {
                let id = unpairTarget
                unpairTarget = nil
                Task { await store.unpair(peer: id) }
            }
        } message: {
            Text(
                store.isDemoMode
                    ? L("将退出本地离线演示工作区并清除示例缓存，返回配对页。", "Exits the offline demo workspace, clears sample cache, and returns to pairing.")
                    : (unpairTarget != nil
                        ? L("将解除与该直连电脑的配对。", "Unpairs this direct LAN computer.")
                        : store.isDirectMode
                            ? L("将解除当前电脑直连配对。", "Unpairs the current direct LAN computer.")
                            : L("将退出当前 Hub 空间连接；其他独立直连的电脑仍保留。", "Disconnects from the current Hub space. Separately paired LAN computers will remain."))
            )
        }
    }

    @MainActor
    private func refreshDiagnostics() async {
        async let usageTask: Void = store.loadAllUsageOverviews(force: false)
        await store.refreshNotificationDiagnostics()
        await store.refreshDirectPeerEndpoints()
        await store.refreshPushSettings()
        await usageTask
    }

    @MainActor
    private func refreshCloudRelaySummary() async {
        cloudStatus = try? await LeverBridge.shared.request("GET", path: "/native/cloud/status")
        relayStatus = try? await LeverBridge.shared.request("GET", path: "/native/relay/config")
    }

    private func handleQuickScannedQR(_ raw: String) {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        scanErrorMessage = nil
        scanBannerMessage = nil
        if let parsed = Self.parseWebQR(from: trimmed) {
            pendingWebQRLink = trimmed
            pendingWebQRName = parsed.name
            pendingWebQRIsWeb = parsed.isWeb
            return
        }
        if Self.isCloudInviteQR(trimmed) {
            Task {
                do {
                    try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/invite/join", body: ["qrLink": trimmed])
                    Haptics.success()
                    await refreshCloudRelaySummary()
                    await store.refreshAll(silent: false, forceReconnect: true)
                    scanBannerMessage = L("已通过邀请二维码加入 Lever Cloud 并完成背书", "Joined Lever Cloud and endorsed via invite QR")
                } catch {
                    scanErrorMessage = error.localizedDescription
                }
            }
            return
        }
        Task {
            await store.pair(link: trimmed)
            if let err = store.errorMessage, !err.isEmpty {
                scanErrorMessage = err
            } else {
                Haptics.success()
                scanBannerMessage = L("已配对新设备", "Paired new device")
            }
        }
    }

    @MainActor
    private func approveWebQR(_ link: String, deviceName: String, isWeb: Bool) async {
        do {
            try await LeverBridge.shared.requestVoid("POST", path: "/native/cloud/web-qr/approve", body: ["qrLink": link])
            Haptics.success()
            scanBannerMessage = isWeb
                ? L("已批准「\(deviceName)」临时登录（7 天自动过期）", "Approved \"\(deviceName)\" (7 days)")
                : L("已批准「\(deviceName)」登录并完成端到端背书", "Approved & endorsed \"\(deviceName)\"")
            await refreshCloudRelaySummary()
        } catch {
            scanErrorMessage = error.localizedDescription
        }
    }

    private static func isCloudInviteQR(_ raw: String) -> Bool {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "leverdevice",
              comps.host?.lowercased() == "cloud-invite" else {
            return false
        }
        return true
    }

    private static func parseWebQR(from raw: String) -> (name: String, isWeb: Bool)? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let comps = URLComponents(string: trimmed),
              comps.scheme?.lowercased() == "leverdevice",
              comps.host?.lowercased() == "web-auth" else {
            return nil
        }
        let items = comps.queryItems ?? []
        guard let id = items.first(where: { $0.name == "id" })?.value, !id.isEmpty,
              let dev = items.first(where: { $0.name == "dev" })?.value, !dev.isEmpty,
              let pub = items.first(where: { $0.name == "pub" })?.value, !pub.isEmpty else {
            return nil
        }
        let plat = items.first(where: { $0.name == "plat" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let isWeb = plat.isEmpty || plat == "web_ephemeral"
        let name = items.first(where: { $0.name == "name" })?.value?.trimmingCharacters(in: .whitespacesAndNewlines)
        let resolvedName = (name?.isEmpty == false) ? name! : (isWeb ? "Web Browser" : "Lever")
        return (resolvedName, isWeb)
    }

    private var activeChannelSummary: String {
        if store.isDemoMode {
            return L("离线演示模式 (Demo)", "Demo Mode (Offline)")
        }
        let activeRoutes = Set(
            store.hostDevices
                .filter(\.online)
                .compactMap { $0.route?.trimmingCharacters(in: .whitespacesAndNewlines) }
                .filter { !$0.isEmpty }
        )
        if store.isDirectMode {
            if activeRoutes.contains("relay") && activeRoutes.contains("lan") {
                return L("局域网 + 盲中继", "LAN + Relay")
            }
            if activeRoutes == ["relay"] {
                return L("盲中继", "Blind Relay")
            }
            return L("局域网直连", "LAN Direct")
        }
        if activeRoutes.isEmpty {
            return "Lever Hub"
        }
        if activeRoutes == ["lan"] {
            return L("局域网直连（Hub 兜底）", "LAN Direct (Hub fallback)")
        }
        if activeRoutes == ["hub"] {
            return L("Hub 转发（未走局域网）", "Hub Relay (LAN inactive)")
        }
        if activeRoutes.contains("lan") && activeRoutes.contains("hub") {
            return L("局域网 + Hub 混合", "LAN + Hub")
        }
        if activeRoutes.contains("relay") {
            return L("盲中继 + Hub", "Relay + Hub")
        }
        return "Lever Hub"
    }

    private func routeBadgeText(route: String?, rttMs: Int64?) -> String? {
        guard let raw = route?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        let label: String
        switch raw {
        case "lan": label = L("局域网", "LAN")
        case "hub": label = "Hub"
        case "relay": label = L("盲中继", "Relay")
        case "ssh": label = "SSH"
        default: label = raw.uppercased()
        }
        if let rtt = rttMs, rtt > 0 {
            return "\(label) \(rtt)ms"
        }
        return label
    }

    private func hostSubtitle(_ host: DeviceInfo) -> String {
        let presence: String
        if !host.online {
            presence = L("离线", "Offline")
        } else if host.isDesktopActive {
            presence = L("桌面打开活跃", "Desktop Active")
        } else {
            presence = L("后台或已锁屏", "Background or Locked")
        }
        var parts = [host.platform]
        if host.online, let routeText = routeBadgeText(route: host.route, rttMs: host.rttMs) {
            parts.append(routeText)
        }
        parts.append(presence)
        if let lanAddr = store.directPeerEndpoints[host.id]?.lanAddr, !lanAddr.isEmpty {
            parts.append(lanAddr)
        }
        return parts.joined(separator: " · ")
    }

    private var syncTimeText: String {
        guard let ts = store.lastSyncAt else { return L("等待同步", "Waiting to sync") }
        let f = DateFormatter()
        f.dateFormat = "HH:mm:ss"
        return L("已同步 \(f.string(from: ts))", "Synced \(f.string(from: ts))")
    }
}

private struct MeAccountIdentityCard: View {
    let cloud: MobileCloudStatus?
    let relay: MobileRelayConfigStatus?
    let action: () -> Void

    private var isSignedIn: Bool {
        cloud?.signedIn == true
    }

    private var emailText: String {
        cloud?.email?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    private var handleText: String {
        guard !emailText.isEmpty else { return "Lever Cloud" }
        if let at = emailText.firstIndex(of: "@"), at > emailText.startIndex {
            return String(emailText[..<at])
        }
        return emailText
    }

    private var initialGlyph: String {
        guard let first = handleText.first else { return "L" }
        return String(first).uppercased()
    }

    private var planLabel: String? {
        guard let raw = cloud?.entitlements?.plan?.trimmingCharacters(in: .whitespacesAndNewlines),
              !raw.isEmpty else { return nil }
        return raw.uppercased()
    }

    private var activeDeviceCount: Int {
        (cloud?.devices ?? []).filter { ($0.revokedAt ?? "").isEmpty }.count
    }

    private var signedInMetaText: String {
        guard let cloud, cloud.signedIn else { return "" }
        if !cloud.endorsed {
            return L("等待已有设备批准背书", "Waiting for device endorsement")
        }
        var parts: [String] = [L("在线", "Online")]
        if activeDeviceCount > 0 {
            parts.append(L("\(activeDeviceCount) 台设备", "\(activeDeviceCount) devices"))
        } else {
            parts.append(cloud.isRoot ? L("根设备", "Root") : L("已背书", "Endorsed"))
        }
        if let ent = cloud.entitlements, let cap = ent.monthlyRelayBytes, cap > 0 {
            let used = max(0, (ent.usedBytesIn ?? 0) + (ent.usedBytesOut ?? 0))
            parts.append("\(Self.formatCompactBytes(used)) / \(Self.formatCompactBytes(cap))")
        }
        return parts.joined(separator: " · ")
    }

    private var signedOutSubtitle: String {
        if relay?.enabled == true {
            return L("已启用独立盲中继 · 点击管理", "Standalone Relay On · Manage")
        }
        return L("跨网端到端直连名下电脑与推送", "Zero-QR E2EE discovery & encrypted push")
    }

    private static func formatCompactBytes(_ bytes: Int64) -> String {
        let f = ByteCountFormatter()
        f.countStyle = .binary
        return f.string(fromByteCount: max(0, bytes))
    }

    var body: some View {
        Button {
            Haptics.light()
            action()
        } label: {
            HStack(spacing: 12) {
                avatarView

                VStack(alignment: .leading, spacing: 2.5) {
                    if isSignedIn {
                        HStack(spacing: 6) {
                            Text(handleText)
                                .font(.system(size: 16.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)

                            if let planLabel {
                                Text(planLabel)
                                    .font(.system(size: 10, weight: .semibold))
                                    .tracking(0.3)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(LeverTheme.surfacePill)
                                    .clipShape(Capsule())
                            }
                        }

                        if !emailText.isEmpty && emailText != handleText {
                            Text(emailText)
                                .font(.system(size: 12.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }

                        Text(signedInMetaText)
                            .font(.system(size: 11.5, weight: cloud?.endorsed == true ? .regular : .medium))
                            .monospacedDigit()
                            .foregroundStyle(cloud?.endorsed == true ? LeverTheme.inkTertiary : LeverTheme.approvalAmber)
                            .lineLimit(1)
                            .padding(.top, 1)
                    } else {
                        Text(L("登录 Lever Cloud", "Sign in to Lever Cloud"))
                            .font(.system(size: 16, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        Text(signedOutSubtitle)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 6)

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.vertical, 4)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private var avatarView: some View {
        if isSignedIn {
            ZStack(alignment: .bottomTrailing) {
                Circle()
                    .fill(LeverTheme.inkPrimary)
                    .frame(width: 48, height: 48)
                    .overlay {
                        Text(initialGlyph)
                            .font(.system(size: 19, weight: .semibold))
                            .foregroundStyle(LeverTheme.surface)
                    }

                Circle()
                    .fill(cloud?.endorsed == true ? LeverTheme.runningEmerald : LeverTheme.approvalAmber)
                    .frame(width: 13, height: 13)
                    .overlay(
                        Circle()
                            .strokeBorder(LeverTheme.surface, lineWidth: 2.5)
                    )
                    .offset(x: 1, y: 1)
            }
        } else {
            Circle()
                .fill(LeverTheme.surfaceInset)
                .frame(width: 48, height: 48)
                .overlay(
                    Circle()
                        .strokeBorder(
                            LeverTheme.hairlineStrong,
                            style: StrokeStyle(lineWidth: 1.25, dash: [4, 3])
                        )
                )
                .overlay {
                    Image(systemName: "icloud")
                        .font(.system(size: 19, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
        }
    }
}

struct SettingsNavigationRow: View {
    let icon: String
    let title: String
    var summary: String? = nil
    var summaryColor: Color = LeverTheme.inkSecondary
    var warningDotColor: Color? = nil
    var disabled: Bool = false
    let action: () -> Void

    var body: some View {
        Button {
            Haptics.light()
            action()
        } label: {
            HStack(spacing: 11) {
                Image(systemName: icon)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(disabled ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                    .frame(width: 28, height: 28)
                    .background(
                        RoundedRectangle(cornerRadius: 7, style: .continuous)
                            .fill(LeverTheme.surfaceInset)
                    )

                Text(title)
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(disabled ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)

                Spacer(minLength: 8)

                if let warningDotColor {
                    Circle()
                        .fill(warningDotColor)
                        .frame(width: 7, height: 7)
                }

                if let summary, !summary.isEmpty {
                    Text(summary)
                        .font(.system(size: 13.5))
                        .foregroundStyle(disabled ? LeverTheme.inkTertiary : summaryColor)
                        .lineLimit(1)
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.vertical, 1)
            .contentShape(Rectangle())
        }
        .disabled(disabled)
    }
}

struct DirectReconnectSheet: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    let device: DeviceInfo

    @State private var addressText = ""
    @State private var isConnecting = false
    @State private var activeSavedAddress: String?
    @State private var errorMessage: String?
    @State private var showScanner = false
    @State private var confirmUnpair = false

    private var liveDevice: DeviceInfo {
        store.hostDevices.first { $0.id == device.id } ?? device
    }

    private var savedAddresses: [String] {
        store.directPeerEndpoints[device.id]?.savedAddresses ?? []
    }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    HStack(spacing: 12) {
                        Image(systemName: liveDevice.platform == "darwin" ? "laptopcomputer" : "desktopcomputer")
                            .font(.system(size: 20))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 36, height: 36)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))

                        VStack(alignment: .leading, spacing: 3) {
                            Text(liveDevice.name)
                                .font(.system(size: 16, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            HStack(spacing: 5) {
                                Circle()
                                    .fill(liveDevice.online ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                                    .frame(width: 7, height: 7)
                                Text(liveDevice.online ? L("当前在线", "Online") : L("局域网未连接", "LAN Disconnected"))
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(liveDevice.online ? LeverTheme.runningEmerald : LeverTheme.inkSecondary)
                            }
                        }
                        Spacer()
                    }
                    .padding(.vertical, 2)
                } footer: {
                    Text(L(
                        "设备身份与配对凭证保持不变，换网后只需更新当前局域网地址即可恢复直连，无需重新配对。",
                        "Device identity and pairing credentials stay intact. Update the current LAN address after switching networks to reconnect without re-pairing."
                    ))
                }

                Section {
                    Button {
                        Haptics.light()
                        errorMessage = nil
                        showScanner = true
                    } label: {
                        HStack(spacing: 10) {
                            Image(systemName: "qrcode.viewfinder")
                                .font(.system(size: 16, weight: .semibold))
                            Text(L("扫描电脑端地址码", "Scan Desktop Address QR"))
                                .font(.system(size: 15, weight: .semibold))
                        }
                        .frame(maxWidth: .infinity)
                        .frame(height: 44)
                        .background(LeverTheme.inkPrimary)
                        .foregroundStyle(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(isConnecting)
                    .listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 10, trailing: 16))
                } footer: {
                    Text(L(
                        "在电脑端「设置 → 远程与设备」点击本机旁的「地址码」即可扫码。",
                        "On Desktop, open Settings → Remote & Devices and click Address QR next to this computer."
                    ))
                }

                Section {
                    HStack(spacing: 8) {
                        TextField(L("输入电脑 IP（如 192.0.2.10）", "Enter computer IP (e.g. 192.0.2.10)"), text: $addressText)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .keyboardType(.URL)
                            .font(.system(size: 14, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .submitLabel(.go)
                            .onSubmit {
                                let trimmed = addressText.trimmingCharacters(in: .whitespacesAndNewlines)
                                if !trimmed.isEmpty {
                                    Task { await connect(using: trimmed) }
                                }
                            }

                        if addressText.isEmpty {
                            Button(L("粘贴", "Paste")) {
                                if let pasted = UIPasteboard.general.string {
                                    addressText = pasted.trimmingCharacters(in: .whitespacesAndNewlines)
                                    Haptics.light()
                                }
                            }
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        } else {
                            Button {
                                addressText = ""
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    Button {
                        let trimmed = addressText.trimmingCharacters(in: .whitespacesAndNewlines)
                        Task { await connect(using: trimmed) }
                    } label: {
                        HStack(spacing: 8) {
                            Spacer()
                            if isConnecting && activeSavedAddress == nil {
                                ProgressView().controlSize(.small)
                            }
                            Text(isConnecting && activeSavedAddress == nil
                                ? L("正在校验并连接…", "Verifying & connecting…")
                                : L("连接并更新地址", "Connect & Update Address"))
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer()
                        }
                    }
                    .disabled(isConnecting || addressText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

                    if let err = errorMessage, !err.isEmpty {
                        Text(err)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                } header: {
                    Text(L("手动输入局域网地址", "Manual LAN Address"))
                } footer: {
                    Text(L(
                        "默认使用固定端口 4779，直接输入电脑 IP 即可；也可输入完整 IP:端口。连接前会校验设备 Ed25519 公钥，不会误连其他设备。",
                        "Defaults to port 4779—just enter the computer's IP, or specify IP:port. Verifies the device's Ed25519 public key before connecting."
                    ))
                }

                if !savedAddresses.isEmpty {
                    Section {
                        ForEach(Array(savedAddresses.enumerated()), id: \.element) { index, addr in
                            Button {
                                Task { await connect(using: addr, savedAddress: addr) }
                            } label: {
                                HStack(spacing: 10) {
                                    Text(addr)
                                        .font(.system(size: 13.5, design: .monospaced))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)

                                    if index == 0 {
                                        Text(L("最近使用", "Recent"))
                                            .font(.system(size: 11, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 2)
                                            .background(LeverTheme.surfaceInset)
                                            .clipShape(Capsule())
                                    }

                                    Spacer()

                                    if isConnecting && activeSavedAddress == addr {
                                        ProgressView().controlSize(.small)
                                    } else {
                                        Text(L("尝试", "Try"))
                                            .font(.system(size: 12.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                }
                            }
                            .disabled(isConnecting)
                        }
                    } header: {
                        Text(L("已记住的局域网地址", "Saved LAN Addresses"))
                    } footer: {
                        Text(L(
                            "回到常用局域网时会自动并发尝试这些地址，也可以点按任意一条立即重连。",
                            "These addresses are tried automatically on known networks, or tap any entry to reconnect immediately."
                        ))
                    }
                }

                Section {
                    Button(role: .destructive) {
                        confirmUnpair = true
                    } label: {
                        Text(L("解除此设备直连", "Unpair Direct Connection"))
                    }
                    .disabled(isConnecting)
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(LeverTheme.canvas)
            .navigationTitle(liveDevice.online ? L("连接地址", "Connection Address") : L("重新连接设备", "Reconnect Device"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .task {
                await store.refreshDirectPeerEndpoints()
            }
            .sheet(isPresented: $showScanner) {
                QRScannerSheet(
                    title: L("扫描地址码", "Scan Address QR"),
                    hint: L("对准电脑端「设置 → 远程与设备 → 地址码」", "Point at Desktop Settings → Remote & Devices → Address QR"),
                    unavailableHint: L("请返回上一页直接输入电脑端显示的局域网 IP", "Go back and enter the LAN IP shown on Desktop"),
                    validator: { raw in
                        let lower = raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                        return lower.hasPrefix("leverdevice://addr?") || LeverBridge.shared.isValidPairLink(raw)
                    }
                ) { scanned in
                    showScanner = false
                    Task { await connect(using: scanned) }
                }
            }
            .alert(L("解除设备配对？", "Unpair Device?"), isPresented: $confirmUnpair) {
                Button(L("取消", "Cancel"), role: .cancel) {}
                Button(L("解除配对", "Unpair"), role: .destructive) {
                    Task {
                        await store.unpair(peer: device.id)
                        dismiss()
                    }
                }
            } message: {
                Text(L("将解除与「\(liveDevice.name)」的局域网直连配对。", "Unpairs the direct LAN connection with \(liveDevice.name)."))
            }
        }
    }

    @MainActor
    private func connect(using input: String, savedAddress: String? = nil) async {
        let trimmed = input.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        isConnecting = true
        activeSavedAddress = savedAddress
        errorMessage = nil
        defer {
            isConnecting = false
            activeSavedAddress = nil
        }
        do {
            let result = try await store.reconnectDirectPeer(hostId: device.id, address: trimmed)
            store.showBanner(L("已重新连接「\(result.device.name)」(\(result.lanAddr))", "Reconnected to \(result.device.name) (\(result.lanAddr))"))
            dismiss()
        } catch {
            errorMessage = error.localizedDescription
        }
    }
}
