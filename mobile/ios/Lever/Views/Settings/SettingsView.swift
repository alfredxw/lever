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
    @State private var showDemoPairing = false
    @State private var reconnectTarget: DeviceInfo?
    @State private var unpairTarget: String?
    @State private var showManualPairing = false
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
                    cloud: store.cloudStatus,
                    relay: store.relayConfigStatus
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
                        let isCloudOrRelay = store.isCloudOrRelayPeer(host)
                        let canInspect = isDirect || isCloudOrRelay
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
                                    .foregroundStyle(host.online ? LeverTheme.inkTertiary : LeverTheme.approvalAmber)
                                    .lineLimit(2)
                            }

                            Spacer()

                            if canInspect && !host.online {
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

                            if canInspect {
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .padding(.vertical, 2)
                        .contentShape(Rectangle())

                        Group {
                            if canInspect {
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
                            if isDirect && !isCloudOrRelay {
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

                if store.isDemoMode || store.hostDevices.isEmpty {
                    Button {
                        Haptics.light()
                        if store.isDemoMode {
                            showDemoPairing = true
                        } else {
                            openScanner()
                        }
                    } label: {
                        Label(
                            store.isDemoMode
                                ? L("配对真实电脑", "Pair Real Computer")
                                : L("添加电脑", "Add Computer"),
                            systemImage: "qrcode.viewfinder"
                        )
                        .foregroundStyle(LeverTheme.inkPrimary)
                    }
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
                            : L("解除设备配对", "Unpair Devices"),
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
                    openScanner()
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
        .onReceive(NotificationCenter.default.publisher(for: UIApplication.willEnterForegroundNotification)) { _ in
            Task {
                await refreshDiagnostics()
                await refreshCloudRelaySummary()
            }
        }
        .sheet(isPresented: $showQuickScanner) {
            if showManualPairing {
                PairingView(store: store, manualOnly: true)
            } else {
                QRScannerSheet(
                    title: L("扫一扫", "Scan QR Code"),
                    hint: store.cloudStatus?.signedIn == true
                        ? L("对准网页登录、新设备添加或电脑配对二维码", "Align a web login, device invite, or pairing QR code")
                        : L("对准已有设备的添加二维码或电脑配对二维码", "Align a cloud invite QR or computer pairing QR code"),
                    unavailableHint: L("可在下方粘贴配对链接，或输入电脑地址与配对码", "Enter a pairing link or your computer’s address and code below."),
                    onManualEntry: { showManualPairing = true },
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
        .sheet(isPresented: $showDemoPairing) {
            PairingView(store: store)
        }
        .sheet(item: $reconnectTarget) { device in
            DirectReconnectSheet(store: store, device: device) {
                onOpenSettings(.cloudRelay)
            }
        }
        .alert(
            store.isDemoMode
                ? L("退出演示模式？", "Exit Demo Mode?")
                : L("解除设备配对？", "Unpair Device?"),
            isPresented: $confirmUnpair
        ) {
            Button(L("取消", "Cancel"), role: .cancel) { unpairTarget = nil }
            Button(
                store.isDemoMode
                    ? L("退出演示", "Exit Demo")
                    : L("解除配对", "Unpair"),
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
                        ? L("将解除与该电脑的直连配对。", "Unpairs this connected computer.")
                        : L("将解除已配对电脑的连接并清除本地缓存，返回配对页。", "Unpairs connected computers, clears local cache, and returns to pairing."))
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
        await store.refreshCloudSummary(cachedFirst: true, includeSecurity: false)
    }

    private func openScanner() {
        scanErrorMessage = nil
        scanBannerMessage = nil
        showManualPairing = false
        showQuickScanner = true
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

    private struct WebQRApproveBody: Encodable {
        let qrLink: String
        let persistent: Bool
    }

    @MainActor
    private func approveWebQR(_ link: String, deviceName: String, isWeb: Bool, persistent: Bool) async {
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/web-qr/approve",
                body: WebQRApproveBody(qrLink: link, persistent: persistent)
            )
            Haptics.success()
            if isWeb {
                scanBannerMessage = persistent
                    ? L("已批准「\(deviceName)」长期登录", "Approved \"\(deviceName)\" (persistent)")
                    : L("已批准「\(deviceName)」临时登录（7 天自动过期）", "Approved \"\(deviceName)\" (7 days)")
            } else {
                scanBannerMessage = L("已批准「\(deviceName)」登录并完成端到端背书", "Approved & endorsed \"\(deviceName)\"")
            }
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
        let isWeb = plat.isEmpty || plat == "web" || plat == "web_ephemeral"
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
        if activeRoutes.contains("relay") && activeRoutes.contains("lan") {
            return L("局域网 + 中继", "LAN + Relay")
        }
        if activeRoutes.contains("relay") {
            return L("加密中继", "Encrypted Relay")
        }
        if activeRoutes.contains("lan") {
            return L("局域网直连", "LAN Direct")
        }
        if store.cloudStatus?.signedIn == true || store.hostDevices.contains(where: { $0.cloudManaged == true || $0.accessMode == "cloud" }) {
            return "Lever Cloud"
        }
        if store.relayConfigStatus?.enabled == true || store.hostDevices.contains(where: { $0.accessMode == "standalone_relay" }) {
            return L("自建中继", "Self-hosted Relay")
        }
        return L("局域网直连", "LAN Direct")
    }

    private func resolvedRelayLabel(for host: DeviceInfo) -> String? {
        if let label = host.relayDisplayLabel {
            return label
        }
        if let label = store.directPeerEndpoints[host.id]?.relayDisplayLabel {
            return label
        }
        return store.cloudStatus?.devices?.first(where: { $0.id == host.id })?.relayDisplayLabel
    }

    private func routeBadgeText(route: String?, rttMs: Int64?, relayLabel: String? = nil) -> String? {
        guard let raw = route?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        let label: String
        switch raw {
        case "lan": label = L("局域网", "LAN")
        case "relay":
            if let node = relayLabel?.trimmingCharacters(in: .whitespacesAndNewlines), !node.isEmpty {
                label = L("中继 \(node)", "Relay \(node)")
            } else {
                label = L("云端中继", "Relay")
            }
        case "ssh": label = "SSH"
        default: label = L("远程", "Remote")
        }
        if let rtt = rttMs, rtt > 0 {
            return "\(label) \(rtt)ms"
        }
        return label
    }

    private func hostSubtitle(_ host: DeviceInfo) -> String {
        let presence: String
        if !host.online {
            presence = store.conciseOfflineLabel(for: host)
        } else if host.isDesktopActive {
            presence = L("桌面打开活跃", "Desktop Active")
        } else {
            presence = L("后台或已锁屏", "Background or Locked")
        }
        let relayLabel = host.accessMode == "standalone_relay" ? nil : resolvedRelayLabel(for: host)
        var parts = [host.platform]
        if host.online, let routeText = routeBadgeText(route: host.route, rttMs: store.deviceRttMs(for: host), relayLabel: relayLabel) {
            parts.append(routeText)
        } else if !host.online && store.isCloudOrRelayPeer(host) {
            parts.append(host.accessMode == "standalone_relay" ? L("自建中继", "Self-hosted Relay") : "Lever Cloud")
        }
        parts.append(presence)
        if !store.isCloudOrRelayPeer(host), let lanAddr = store.directPeerEndpoints[host.id]?.lanAddr, !lanAddr.isEmpty {
            parts.append(lanAddr)
        }
        return parts.joined(separator: " · ")
    }

    private static let syncTimeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm:ss"
        return f
    }()

    private var syncTimeText: String {
        guard let ts = store.lastSyncAt else { return L("等待同步", "Waiting to sync") }
        let formatted = Self.syncTimeFormatter.string(from: ts)
        return L("已同步 \(formatted)", "Synced \(formatted)")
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
        CloudAccountProfileHelper.resolvedDisplayName(
            displayName: cloud?.displayName,
            email: cloud?.email
        )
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
        if cloud.sessionExpired == true {
            return L("登录态已过期 · 点击重新登录", "Session expired · Tap to sign in again")
        }
        if !cloud.endorsed {
            return L("等待已有设备批准背书", "Waiting for device endorsement")
        }
        var parts: [String] = []
        if activeDeviceCount > 0 {
            parts.append(L("\(activeDeviceCount) 台设备", "\(activeDeviceCount) devices"))
        } else {
            parts.append(cloud.isRoot ? L("根设备", "Root") : L("已背书", "Endorsed"))
        }
        if let ent = cloud.entitlements {
            if ent.isUnmetered {
                parts.append(L("不限流量", "Unlimited"))
            } else if let cap = ent.monthlyRelayBytes, cap > 0 {
                let used = max(0, (ent.usedBytesIn ?? 0) + (ent.usedBytesOut ?? 0))
                parts.append("\(Self.formatCompactBytes(used)) / \(Self.formatCompactBytes(cap))")
            }
        }
        return parts.joined(separator: " · ")
    }

    private var signedOutSubtitle: String {
        if relay?.enabled == true {
            return L("已启用自建中继 · 点击管理", "Self-hosted Relay On · Manage")
        }
        return L("跨网端到端直连名下电脑与推送", "Zero-QR E2EE discovery & encrypted push")
    }

    private static let compactByteFormatter: ByteCountFormatter = {
        let f = ByteCountFormatter()
        f.countStyle = .binary
        return f
    }()

    private static func formatCompactBytes(_ bytes: Int64) -> String {
        compactByteFormatter.string(fromByteCount: max(0, bytes))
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
                            .font(.system(size: 11.5, weight: (cloud?.endorsed == true && cloud?.sessionExpired != true) ? .regular : .medium))
                            .monospacedDigit()
                            .foregroundStyle((cloud?.endorsed == true && cloud?.sessionExpired != true) ? LeverTheme.inkTertiary : LeverTheme.approvalAmber)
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
            CloudAccountAvatarView(
                displayName: cloud?.displayName,
                email: cloud?.email,
                avatar: cloud?.avatar,
                size: 48,
                statusColor: (cloud?.endorsed == true && cloud?.sessionExpired != true) ? LeverTheme.runningEmerald : LeverTheme.approvalAmber,
                showEditBadge: false
            )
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
    var onOpenCloudAccount: (() -> Void)? = nil

    @State private var addressText = ""
    @State private var isConnecting = false
    @State private var isRetryingChannel = false
    @State private var activeSavedAddress: String?
    @State private var errorMessage: String?
    @State private var statusBanner: String?
    @State private var showScanner = false
    @State private var showAdvancedLAN = false
    @State private var confirmUnpair = false

    private var liveDevice: DeviceInfo {
        store.hostDevices.first { $0.id == device.id } ?? device
    }

    private var isCloudOrRelay: Bool {
        store.isCloudOrRelayPeer(liveDevice)
    }

    private var disconnectStage: String {
        store.effectiveDisconnectStage(for: liveDevice)
    }

    private var savedAddresses: [String] {
        store.directPeerEndpoints[device.id]?.savedAddresses ?? []
    }

    private enum HopState {
        case ok, failed, unknown
    }

    private var phoneToRelayState: HopState {
        if liveDevice.online { return .ok }
        switch disconnectStage {
        case "relay_timeout":
            return .unknown
        case "host_offline":
            return .ok
        case "local_offline", "cloud_auth_expired", "cloud_unreachable", "relay_unreachable":
            return .failed
        default:
            return .failed
        }
    }

    private var relayToHostState: HopState {
        if liveDevice.online { return .ok }
        switch disconnectStage {
        case "host_offline", "revoked", "denied":
            return .failed
        case "local_offline", "cloud_auth_expired", "cloud_unreachable", "relay_unreachable":
            return .unknown
        default:
            return .unknown
        }
    }

    private var relayNodeLabel: String? {
        if liveDevice.accessMode == "standalone_relay" {
            return nil
        }
        if let label = liveDevice.relayDisplayLabel {
            return label
        }
        if let label = store.directPeerEndpoints[liveDevice.id]?.relayDisplayLabel {
            return label
        }
        return store.cloudStatus?.devices?.first(where: { $0.id == liveDevice.id })?.relayDisplayLabel
    }

    private var diagnosisTitle: String {
        if liveDevice.online {
            if liveDevice.route == "lan" {
                return L("已通过局域网直连", "Connected via LAN Direct")
            }
            if liveDevice.route == "relay" {
                if liveDevice.accessMode == "standalone_relay" {
                    return L("已通过自建中继连接", "Connected via Self-hosted Relay")
                }
                if let node = relayNodeLabel {
                    return L("已通过 Lever Cloud 中继连接（\(node)）", "Connected via Lever Cloud Relay (\(node))")
                }
                return L("已通过 Lever Cloud 中继连接", "Connected via Lever Cloud Relay")
            }
            return L("当前在线", "Connected")
        }
        return store.conciseOfflineLabel(for: liveDevice)
    }

    private var diagnosisDetail: String {
        if liveDevice.online {
            return isCloudOrRelay
                ? L("同局域网时会自动升级直连，跨网时自动经端到端加密中继转发。", "Automatically upgrades to LAN direct on the same Wi-Fi, and relays end-to-end encrypted across networks.")
                : L("当前已与电脑保持局域网直连。", "Currently connected directly over LAN.")
        }
        switch disconnectStage {
        case "local_offline":
            return L("当前手机无可用网络连接，请检查 Wi-Fi 或蜂窝网络后重试。", "This device has no network connection. Check Wi-Fi or cellular data and retry.")
        case "cloud_auth_expired":
            return L("Lever Cloud 登录态已失效，无法获取中继凭证。请重新登录后恢复远程连接。", "Your Lever Cloud sign-in has expired and cannot mint relay credentials. Sign in again to restore remote access.")
        case "cloud_unreachable":
            return L("手机暂时无法连接到 Lever Cloud 控制面，可能是当前网络受限或服务短暂波动，可直接点击重试。", "Unable to reach Lever Cloud control plane right now. Check your network or retry shortly.")
        case "relay_timeout":
            return L("等待电脑响应超时。请检查手机和电脑的网络，确认电脑已唤醒并运行 Lever 后重试。", "Timed out waiting for the computer. Check both devices’ connections and make sure the computer is awake and running Lever, then retry.")
        case "relay_unreachable":
            return liveDevice.accessMode == "standalone_relay"
                ? L("手机无法连接到自建中继服务器（本机 ↔ 中继中断），请检查网络或中继状态后重试。", "Cannot reach the self-hosted relay server. Check your network or relay server and retry.")
                : L("手机无法连接到云端中继节点（本机 ↔ Relay 中断），请检查当前网络、VPN 或代理设置后重试。", "Cannot reach the Cloud Relay server (Phone ↔ Relay disconnected). Check your network, VPN, or proxy and retry.")
        case "host_offline":
            if liveDevice.role == "executor" || liveDevice.platform.lowercased() == "linux" {
                return L("手机已连上中继，但远端节点「\(liveDevice.name)」当前离线（可能容器已重启或 Lever 进程未运行，可在桌面端通过 SSH 一键唤醒）。", "Connected to Relay, but remote node \"\(liveDevice.name)\" is offline (its daemon may have stopped; wake it via SSH from Desktop).")
            }
            return L("手机已连上云端中继，但目标电脑「\(liveDevice.name)」当前未在线（可能已休眠、断网或未启动 Lever）。", "Connected to Cloud Relay, but \"\(liveDevice.name)\" is offline (it may be asleep, disconnected, or Lever is not running).")
        case "revoked", "denied":
            return L("目标电脑已撤销本设备的访问授权，请在电脑端重新背书或重新配对。", "Access for this device was revoked by the host computer. Re-endorse or pair again from Desktop.")
        default:
            return L("无法在当前局域网连接到电脑，确认在同一 Wi-Fi 后可点击重试或更新局域网地址。", "Could not reach this computer on the current LAN. Retry on the same Wi-Fi or update its LAN address.")
        }
    }

    var body: some View {
        NavigationStack {
            List {
                // 1. Device & Three-Segment Topology Card
                Section {
                    VStack(alignment: .leading, spacing: 14) {
                        HStack(spacing: 12) {
                            Image(
                                systemName: (liveDevice.role == "executor" || liveDevice.platform.lowercased() == "linux")
                                    ? "server.rack"
                                    : (liveDevice.platform == "darwin" ? "laptopcomputer" : "desktopcomputer")
                            )
                                .font(.system(size: 20))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 38, height: 38)
                                .background(LeverTheme.surfaceInset)
                                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))

                            VStack(alignment: .leading, spacing: 3) {
                                Text(liveDevice.name)
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                HStack(spacing: 5) {
                                    Circle()
                                        .fill(liveDevice.online ? LeverTheme.runningEmerald : (disconnectStage == "host_offline" ? LeverTheme.approvalAmber : LeverTheme.unreadRed))
                                        .frame(width: 7, height: 7)
                                    Text(diagnosisTitle)
                                        .font(.system(size: 12.5, weight: .medium))
                                        .foregroundStyle(liveDevice.online ? LeverTheme.runningEmerald : LeverTheme.inkSecondary)
                                }
                            }
                            Spacer()
                            if let rtt = store.deviceRttMs(for: liveDevice), liveDevice.online, rtt > 0 {
                                Text("\(rtt) ms")
                                    .font(.system(size: 11.5, design: .monospaced))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }

                        if isCloudOrRelay {
                            threeSegmentChainView
                        }

                        Text(diagnosisDetail)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .fixedSize(horizontal: false, vertical: true)

                        if let rawErr = liveDevice.disconnectReason, !rawErr.isEmpty, !liveDevice.online {
                            Text(rawErr)
                                .font(.system(size: 11, design: .monospaced))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(2)
                        }
                    }
                    .padding(.vertical, 4)
                }

                // 2. Primary One-Tap Retry / Reconnect Action
                Section {
                    if disconnectStage == "cloud_auth_expired", let onOpenCloudAccount {
                        Button {
                            Haptics.light()
                            dismiss()
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.25) {
                                onOpenCloudAccount()
                            }
                        } label: {
                            HStack(spacing: 8) {
                                Image(systemName: "person.badge.key.fill")
                                    .font(.system(size: 15, weight: .semibold))
                                Text(L("前往重新登录 Lever Cloud", "Sign In to Lever Cloud"))
                                    .font(.system(size: 15, weight: .semibold))
                            }
                            .frame(maxWidth: .infinity)
                            .frame(height: 44)
                            .background(LeverTheme.inkPrimary)
                            .foregroundStyle(LeverTheme.surface)
                            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 10, trailing: 16))
                    }

                    Button {
                        Haptics.light()
                        Task { await retryPeerConnection() }
                    } label: {
                        HStack(spacing: 8) {
                            if isRetryingChannel {
                                ProgressView()
                                    .controlSize(.small)
                                    .tint(disconnectStage == "cloud_auth_expired" ? LeverTheme.inkPrimary : LeverTheme.surface)
                            } else {
                                Image(systemName: "arrow.clockwise")
                                    .font(.system(size: 15, weight: .semibold))
                            }
                            Text(isRetryingChannel
                                ? L("正在重试连接…", "Retrying connection…")
                                : (liveDevice.online ? L("刷新连接状态", "Refresh Connection") : L("立即重试重连", "Retry Connection Now")))
                                .font(.system(size: 15, weight: .semibold))
                        }
                        .frame(maxWidth: .infinity)
                        .frame(height: 44)
                        .background(disconnectStage == "cloud_auth_expired" ? LeverTheme.surfaceInset : LeverTheme.inkPrimary)
                        .foregroundStyle(disconnectStage == "cloud_auth_expired" ? LeverTheme.inkPrimary : LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(isRetryingChannel || isConnecting)
                    .listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 10, trailing: 16))

                    if let statusBanner, !statusBanner.isEmpty {
                        Text(statusBanner)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.runningEmerald)
                    }
                    if let err = errorMessage, !err.isEmpty {
                        Text(err)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                }

                // 3. LAN Direct Address Override (Primary for LAN-only peers; collapsed advanced option for Cloud/Relay peers)
                if !isCloudOrRelay {
                    lanManualSections
                } else {
                    Section {
                        DisclosureGroup(isExpanded: $showAdvancedLAN) {
                            lanQuickControls
                        } label: {
                            HStack(spacing: 8) {
                                Image(systemName: "wifi")
                                    .font(.system(size: 13, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text(L("高级：手动指定同局域网直连地址", "Advanced: Manual LAN Direct Address"))
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                            }
                        }
                    } footer: {
                        Text(L("仅当手机与电脑在同一 Wi-Fi 且想跳过云端中继时才需要手动填写。", "Only needed if you want to pin a same-Wi-Fi LAN address directly."))
                    }
                }

                if !isCloudOrRelay {
                    Section {
                        Button(role: .destructive) {
                            confirmUnpair = true
                        } label: {
                            Text(L("解除此设备直连", "Unpair Direct Connection"))
                        }
                        .disabled(isConnecting || isRetryingChannel)
                    }
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(LeverTheme.canvas)
            .navigationTitle(isCloudOrRelay
                ? L("连接状态与重连", "Connection & Reconnect")
                : (liveDevice.online ? L("连接地址", "Connection Address") : L("局域网重连", "LAN Reconnect")))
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

    private var threeSegmentChainView: some View {
        HStack(spacing: 6) {
            chainNode(icon: "iphone", label: L("本机", "Phone"), state: store.isNetworkSatisfied ? .ok : .failed)
            chainConnector(state: phoneToRelayState)
            chainNode(
                icon: "icloud",
                label: liveDevice.accessMode == "standalone_relay"
                    ? L("自建中继", "Self-hosted Relay")
                    : (relayNodeLabel ?? L("云端中继", "Cloud Relay")),
                state: phoneToRelayState
            )
            chainConnector(state: relayToHostState)
            chainNode(
                icon: liveDevice.platform == "darwin" ? "laptopcomputer" : "desktopcomputer",
                label: L("目标电脑", "Host"),
                state: relayToHostState
            )
        }
        .padding(.vertical, 10)
        .padding(.horizontal, 10)
        .background(LeverTheme.surfaceInset)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func chainNode(icon: String, label: String, state: HopState) -> some View {
        let color: Color = {
            switch state {
            case .ok: return LeverTheme.runningEmerald
            case .failed: return LeverTheme.unreadRed
            case .unknown: return LeverTheme.inkTertiary
            }
        }()
        return VStack(spacing: 4) {
            Image(systemName: icon)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(color)
                .frame(width: 28, height: 28)
                .background(LeverTheme.surface)
                .clipShape(Circle())
            Text(label)
                .font(.system(size: 10.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .lineLimit(1)
        }
        .frame(maxWidth: .infinity)
    }

    private func chainConnector(state: HopState) -> some View {
        let color: Color = {
            switch state {
            case .ok: return LeverTheme.runningEmerald
            case .failed: return LeverTheme.unreadRed
            case .unknown: return LeverTheme.inkTertiary.opacity(0.45)
            }
        }()
        let symbol: String = {
            switch state {
            case .ok: return "checkmark.circle.fill"
            case .failed: return "xmark.circle.fill"
            case .unknown: return "questionmark.circle"
            }
        }()
        return HStack(spacing: 2) {
            Rectangle().fill(color.opacity(0.6)).frame(height: 1.5)
            Image(systemName: symbol)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(color)
            Rectangle().fill(color.opacity(0.6)).frame(height: 1.5)
        }
        .frame(width: 44)
        .padding(.bottom, 14)
    }

    @ViewBuilder
    private var lanManualSections: some View {
        Section {
            Button {
                Haptics.light()
                errorMessage = nil
                showScanner = true
            } label: {
                HStack(spacing: 10) {
                    Image(systemName: "qrcode.viewfinder")
                        .font(.system(size: 15, weight: .semibold))
                    Text(L("扫描电脑端地址码", "Scan Desktop Address QR"))
                        .font(.system(size: 14.5, weight: .semibold))
                }
                .frame(maxWidth: .infinity)
                .frame(height: 40)
                .background(LeverTheme.surfaceInset)
                .foregroundStyle(LeverTheme.inkPrimary)
                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(isConnecting)
        } footer: {
            Text(L("在电脑端「设置 → 远程与设备」点击本机旁的「地址码」即可扫码。", "On Desktop, open Settings → Remote & Devices and click Address QR next to this computer."))
        }

        Section {
            lanQuickControls
        } header: {
            Text(L("手动输入局域网地址", "Manual LAN Address"))
        }
    }

    @ViewBuilder
    private var lanQuickControls: some View {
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
                    : L("连接并更新局域网地址", "Connect & Update LAN Address"))
                    .font(.system(size: 14.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Spacer()
            }
        }
        .disabled(isConnecting || addressText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)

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
    }

    @MainActor
    private func retryPeerConnection() async {
        isRetryingChannel = true
        errorMessage = nil
        statusBanner = nil
        defer { isRetryingChannel = false }
        do {
            let updated = try await store.reconnectPeer(hostId: device.id)
            if updated.online {
                statusBanner = L("已重新连接「\(updated.name)」", "Reconnected to \(updated.name)")
                store.showBanner(statusBanner ?? "")
                try? await Task.sleep(for: .milliseconds(450))
                dismiss()
            } else {
                errorMessage = store.conciseOfflineLabel(for: updated)
            }
        } catch {
            errorMessage = error.localizedDescription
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
