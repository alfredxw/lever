import SwiftUI

enum NodeAction {
    case changes, workspace, attachment, terminal

    func unavailable(on device: DeviceInfo?) -> String? {
        guard let device, !device.revoked else { return L("设备未配对", "Device not paired") }
        guard device.online else { return L("设备离线", "Device offline") }
        guard let node = device.node, node.supportsChat else { return L("请升级电脑端 Lever", "Please update Lever Desktop") }
        let feature = switch self {
        case .changes: "git_v1"
        case .workspace, .attachment: "fs_v1"
        case .terminal: "terminal_v1"
        }
        if self == .terminal && node.isDemo {
            return L("演示模式暂不支持远程终端，配对真实电脑后可用", "Terminal isn't available in Demo Mode. Pair a real computer to use it.")
        }
        guard node.features.contains(feature) else { return L("请升级电脑端 Lever 以使用此功能", "Please update Lever Desktop to use this feature") }
        switch self {
        case .terminal:
            guard node.accessLevel == "admin" else { return L("需要电脑端授予管理员权限", "Requires admin permission on desktop") }
            guard node.readOnlyFs != true else { return L("设备当前为只读", "Device is currently read-only") }
            guard !device.draining && node.draining != true else { return L("设备正在停止接受新任务", "Device is draining and not accepting new tasks") }
        case .workspace, .attachment:
            guard ["workspace", "admin"].contains(node.accessLevel) else { return L("需要电脑端授予工作区权限", "Requires workspace permission on desktop") }
        case .changes:
            guard ["chat", "workspace", "admin"].contains(node.accessLevel) else { return L("需要电脑端授予对话权限", "Requires chat permission on desktop") }
        }
        return nil
    }
}

struct WorkspaceActions: View {
    let device: DeviceInfo?
    let agent: String
    var agentName: String? = nil
    var agentRoots: [WorkspaceRoot] = []
    var primaryRootId: String? = nil
    let chat, session: String?
    var onDesktopScreenshot: ((URL) -> Void)? = nil
    var onSendTerminalReference: ((MessageReference) -> Void)? = nil

    @Environment(\.scenePhase) private var scenePhase
    @AppStorage("lever.remoteScreen.lastMode") private var savedScreenModeRaw = RemoteScreenMode.browser.rawValue
    @State private var desktopShortcutID: String?
    @State private var browserShortcutID: String?
    @State private var browserLiveActive = false
    @State private var showWorkspace = false
    @State private var remoteScreenMode: RemoteScreenMode?
    @State private var terminal = false
    @State private var error: String?

    private struct ScreenProbeKey: Equatable {
        let deviceId: String
        let sessionId: String
        let canDesktop: Bool
        let canBrowser: Bool
    }

    private var screenProbeKey: ScreenProbeKey? {
        guard let device, device.online,
              scenePhase != .background, remoteScreenMode == nil, !showWorkspace else { return nil }
        let canDesktop = device.supportsRemoteDesktop
        let canBrowser = device.supportsRemoteBrowser
        guard canDesktop || canBrowser else { return nil }
        return ScreenProbeKey(
            deviceId: device.id,
            sessionId: session ?? "",
            canDesktop: canDesktop,
            canBrowser: canBrowser
        )
    }

    private var hasDesktopShortcut: Bool {
        guard let key = screenProbeKey else { return false }
        return desktopShortcutID == key.deviceId
    }

    private var hasBrowserShortcut: Bool {
        guard let key = screenProbeKey else { return false }
        return browserShortcutID == key.deviceId
    }

    private var preferredScreenMode: RemoteScreenMode {
        if hasBrowserShortcut && !hasDesktopShortcut { return .browser }
        if hasDesktopShortcut && !hasBrowserShortcut { return .desktop }
        if browserLiveActive { return .browser }
        return RemoteScreenMode(rawValue: savedScreenModeRaw) ?? .browser
    }

    var body: some View {
        actionButtons
            .task(id: screenProbeKey) {
                guard let key = screenProbeKey else {
                    desktopShortcutID = nil
                    browserShortcutID = nil
                    browserLiveActive = false
                    return
                }
                async let dStatus: RemoteDesktopStatus? = key.canDesktop
                    ? (try? await WorkspaceAPI.desktopStatus(device: key.deviceId))
                    : nil
                async let bStatus: RemoteBrowserStatus? = key.canBrowser
                    ? (try? await WorkspaceAPI.browserStatus(device: key.deviceId, sessionId: key.sessionId))
                    : nil
                let (desktopRes, browserRes) = await (dStatus, bStatus)
                guard !Task.isCancelled else { return }
                desktopShortcutID = desktopRes?.canOpen == true ? key.deviceId : nil
                browserShortcutID = browserRes?.canOpen == true ? key.deviceId : nil
                browserLiveActive = browserRes?.connected == true
            }
            .sheet(isPresented: $showWorkspace) {
                if let device {
                    WorkspaceSheetView(
                        device: device,
                        agentId: agent,
                        agentName: agentName,
                        initialRoots: agentRoots,
                        initialPrimaryRootId: primaryRootId,
                        sessionId: session,
                        onBrowserScreenshot: onDesktopScreenshot
                    )
                }
            }
            .fullScreenCover(isPresented: Binding(
                get: { remoteScreenMode != nil },
                set: { if !$0 { remoteScreenMode = nil } }
            )) {
                if let device, let mode = remoteScreenMode {
                    RemoteScreenContainerView(
                        device: device,
                        session: session,
                        canUseBrowser: hasBrowserShortcut || device.supportsRemoteBrowser,
                        canUseDesktop: hasDesktopShortcut || device.supportsRemoteDesktop,
                        initialMode: mode,
                        onScreenshot: onDesktopScreenshot
                    )
                }
            }
            .fullScreenCover(isPresented: $terminal) {
                if let device {
                    TerminalSheetView(
                        device: device.id,
                        agent: agent,
                        session: session,
                        onSendToChat: onSendTerminalReference
                    )
                }
            }
            .alert(L("设备操作", "Device Action"), isPresented: Binding(get: { error != nil }, set: { if !$0 { error = nil } })) {
                Button(L("好", "OK")) {}
            } message: { Text(error ?? "") }
    }

    @ViewBuilder
    private var actionButtons: some View {
        let group = HStack(spacing: 0) {
            Button {
                Haptics.light()
                dismissKeyboard()
                if check(.workspace) { showWorkspace = true }
            } label: {
                Image(systemName: "folder")
                    .font(.system(size: 15.5, weight: .medium))
                    .frame(width: 36, height: 38)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("打开工作区", "Open Workspace"))

            Button {
                Haptics.light()
                dismissKeyboard()
                if check(.terminal) { terminal = true }
            } label: {
                Image(systemName: "terminal")
                    .font(.system(size: 15.5, weight: .medium))
                    .frame(width: 36, height: 38)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("远程终端", "Terminal"))

            if hasDesktopShortcut || hasBrowserShortcut {
                let iconName = (hasBrowserShortcut && !hasDesktopShortcut) ? "globe" : "display"
                Button {
                    Haptics.light()
                    dismissKeyboard()
                    remoteScreenMode = preferredScreenMode
                } label: {
                    Image(systemName: iconName)
                        .font(.system(size: 15.5, weight: .medium))
                        .frame(width: 36, height: 38)
                        .contentShape(Rectangle())
                        .overlay(alignment: .topTrailing) {
                            if browserLiveActive {
                                Circle()
                                    .fill(LeverTheme.inkPrimary)
                                    .frame(width: 6, height: 6)
                                    .offset(x: -5, y: 7)
                            }
                        }
                }
                .buttonStyle(.plain)
                .contextMenu {
                    if hasBrowserShortcut {
                        Button {
                            remoteScreenMode = .browser
                        } label: {
                            Label(L("Mac 浏览器", "Computer Browser"), systemImage: "globe")
                        }
                    }
                    if hasDesktopShortcut {
                        Button {
                            remoteScreenMode = .desktop
                        } label: {
                            Label(L("整屏远程桌面", "Full Remote Desktop"), systemImage: "display")
                        }
                    }
                }
                .accessibilityLabel(
                    hasBrowserShortcut && !hasDesktopShortcut
                        ? L("电脑浏览器", "Computer Browser")
                        : L("电脑画面与浏览器", "Computer Screen & Browser")
                )
            }
        }
        .padding(.horizontal, 4)
        .foregroundStyle(LeverTheme.inkPrimary)

        if #available(iOS 26.0, *) {
            group
                .glassEffect(.regular.interactive(), in: Capsule())
        } else {
            group
                .background(LeverTheme.surfaceInset, in: Capsule())
                .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        }
    }

    private func check(_ action: NodeAction) -> Bool {
        error = action.unavailable(on: device)
        return error == nil
    }
}

/// Shared native Liquid Glass conversation top navigation bar for `ChatDetailView` & `TopicDetailView`:
/// - Pure back-arrow circular glass button (no text)
/// - Clean single-line session/topic title (with inline sync spinner only while loading)
/// - Grouped Liquid Glass workspace capsule (Files + Terminal) and circular drawer trigger
struct ConversationTopBar<TitleMenu: View>: View {
    let title: String
    let isSyncing: Bool
    let device: DeviceInfo?
    let agentId: String
    let agentName: String
    let agentRoots: [WorkspaceRoot]
    let primaryRootId: String?
    let chatId: String?
    let sessionId: String?
    let showDrawerUnreadDot: Bool
    var showTitleChevron: Bool = false
    var isMasterMode: Bool = false
    var masterPadCount: Int = 0
    var masterPadHasWaiting: Bool = false
    var masterPadHasUnread: Bool = false
    var onOpenMasterPad: (() -> Void)? = nil
    var onOpenMasterProfile: (() -> Void)? = nil
    var masterHistoryCount: Int? = nil
    var onOpenMasterHistory: (() -> Void)? = nil
    let onBack: () -> Void
    let onOpenDrawer: () -> Void
    var onDesktopScreenshot: ((URL) -> Void)? = nil
    var onSendTerminalReference: ((MessageReference) -> Void)? = nil
    private let hasTitleMenu: Bool
    @ViewBuilder private let titleMenu: () -> TitleMenu

    init(
        title: String,
        isSyncing: Bool,
        device: DeviceInfo?,
        agentId: String,
        agentName: String,
        agentRoots: [WorkspaceRoot],
        primaryRootId: String?,
        chatId: String?,
        sessionId: String?,
        showDrawerUnreadDot: Bool,
        showTitleChevron: Bool = false,
        isMasterMode: Bool = false,
        masterPadCount: Int = 0,
        masterPadHasWaiting: Bool = false,
        masterPadHasUnread: Bool = false,
        onOpenMasterPad: (() -> Void)? = nil,
        onOpenMasterProfile: (() -> Void)? = nil,
        masterHistoryCount: Int? = nil,
        onOpenMasterHistory: (() -> Void)? = nil,
        onBack: @escaping () -> Void,
        onOpenDrawer: @escaping () -> Void,
        onDesktopScreenshot: ((URL) -> Void)? = nil,
        onSendTerminalReference: ((MessageReference) -> Void)? = nil,
        @ViewBuilder titleMenu: @escaping () -> TitleMenu
    ) {
        self.title = title
        self.isSyncing = isSyncing
        self.device = device
        self.agentId = agentId
        self.agentName = agentName
        self.agentRoots = agentRoots
        self.primaryRootId = primaryRootId
        self.chatId = chatId
        self.sessionId = sessionId
        self.showDrawerUnreadDot = showDrawerUnreadDot
        self.showTitleChevron = showTitleChevron
        self.isMasterMode = isMasterMode
        self.masterPadCount = masterPadCount
        self.masterPadHasWaiting = masterPadHasWaiting
        self.masterPadHasUnread = masterPadHasUnread
        self.onOpenMasterPad = onOpenMasterPad
        self.onOpenMasterProfile = onOpenMasterProfile
        self.masterHistoryCount = masterHistoryCount
        self.onOpenMasterHistory = onOpenMasterHistory
        self.onBack = onBack
        self.onOpenDrawer = onOpenDrawer
        self.onDesktopScreenshot = onDesktopScreenshot
        self.onSendTerminalReference = onSendTerminalReference
        self.hasTitleMenu = !isMasterMode
        self.titleMenu = titleMenu
    }

    var body: some View {
        barContainer
            .padding(.horizontal, 12)
            .padding(.top, 4)
            .padding(.bottom, 8)
    }

    @ViewBuilder
    private var barContainer: some View {
        if #available(iOS 26.0, *) {
            GlassEffectContainer(spacing: 8) {
                barContent
            }
        } else {
            barContent
        }
    }

    private var barContent: some View {
        HStack(spacing: 8) {
            Button {
                onBack()
            } label: {
                backGlyph
            }
            .buttonStyle(.plain)
            .fixedSize()
            .accessibilityLabel(L("返回", "Back"))

            if hasTitleMenu {
                Menu {
                    titleMenu()
                } label: {
                    titlePill
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("切换范围，当前：\(title)", "Switch scope, current: \(title)"))
            } else if isMasterMode || onOpenMasterProfile != nil {
                Button {
                    Haptics.light()
                    onOpenMasterProfile?()
                } label: {
                    titlePill
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("Agent 配置，当前：\(title)", "Agent settings, current: \(title)"))
            } else {
                Button {
                    onOpenDrawer()
                } label: {
                    titlePill
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("切换对话与话题，当前：\(title)", "Switch chat or topic, current: \(title)"))
            }

            Spacer(minLength: 0)

            HStack(spacing: 8) {
                if let onOpenMasterPad, isMasterMode {
                    Button {
                        Haptics.light()
                        onOpenMasterPad()
                    } label: {
                        masterPadGlyph
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(
                        masterPadCount > 0
                            ? L("查看主助手在办任务，\(masterPadCount) 项", "View Master live tasks, \(masterPadCount) items")
                            : L("查看主助手在办任务", "View Master live tasks")
                    )
                }

                if let onOpenMasterHistory {
                    Button {
                        Haptics.light()
                        onOpenMasterHistory()
                    } label: {
                        masterHistoryGlyph
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("查看延后与已处理记录", "View snoozed and resolved history"))
                }

                WorkspaceActions(
                    device: device,
                    agent: agentId,
                    agentName: agentName,
                    agentRoots: agentRoots,
                    primaryRootId: primaryRootId,
                    chat: chatId,
                    session: sessionId,
                    onDesktopScreenshot: onDesktopScreenshot,
                    onSendTerminalReference: onSendTerminalReference
                )

                if !isMasterMode {
                    Button {
                        onOpenDrawer()
                    } label: {
                        drawerGlyph
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("展开当前 Agent 话题与对话侧栏", "Open Agent chats and topics drawer"))
                }
            }
            .fixedSize()
        }
    }

    @ViewBuilder
    private var titlePill: some View {
        let content = HStack(spacing: 6) {
            Text(title)
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(1)
                .truncationMode(.tail)

            if isSyncing {
                ProgressView()
                    .scaleEffect(0.58)
                    .frame(width: 12, height: 12)
                    .tint(LeverTheme.inkTertiary)
                    .transition(.opacity)
            } else if showTitleChevron {
                Image(systemName: "chevron.down")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
        }
        .animation(.easeOut(duration: 0.2), value: isSyncing)

        if #available(iOS 26.0, *) {
            content
                .padding(.horizontal, 13)
                .frame(height: 38)
                .contentShape(Capsule())
                .glassEffect(.regular.interactive(), in: Capsule())
        } else {
            content
                .padding(.horizontal, 4)
                .frame(minHeight: 38)
                .contentShape(Rectangle())
        }
    }

    @ViewBuilder
    private var backGlyph: some View {
        let icon = Image(systemName: "chevron.left")
            .font(.system(size: 16.5, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
            .offset(x: -0.5)
            .frame(width: 38, height: 38)
            .contentShape(Circle())
        if #available(iOS 26.0, *) {
            icon.glassEffect(.regular.interactive(), in: Circle())
        } else {
            icon
                .background(LeverTheme.surfaceInset, in: Circle())
                .overlay(Circle().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        }
    }

    @ViewBuilder
    private var masterPadGlyph: some View {
        let content = HStack(spacing: 5) {
            Image(systemName: "square.stack")
                .font(.system(size: 13, weight: .semibold))
            Text(masterPadCount > 0 ? L("在办 \(masterPadCount)", "Live \(masterPadCount)") : L("在办", "Live"))
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
            if masterPadHasWaiting {
                Circle()
                    .fill(LeverTheme.approvalAmberDot)
                    .frame(width: 6, height: 6)
            } else if masterPadHasUnread {
                Circle()
                    .fill(LeverTheme.unreadRed)
                    .frame(width: 6, height: 6)
            }
        }
        .foregroundStyle(masterPadHasWaiting ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
        .padding(.horizontal, 11)
        .frame(height: 38)
        .contentShape(Capsule())

        if #available(iOS 26.0, *) {
            content
                .glassEffect(.regular.interactive(), in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(
                            masterPadHasWaiting ? LeverTheme.approvalAmber.opacity(0.32) : Color.clear,
                            lineWidth: 0.75
                        )
                )
        } else {
            content
                .background(
                    masterPadHasWaiting ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset,
                    in: Capsule()
                )
                .overlay(
                    Capsule()
                        .strokeBorder(
                            masterPadHasWaiting ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairline,
                            lineWidth: 0.5
                        )
                )
        }
    }

    @ViewBuilder
    private var masterHistoryGlyph: some View {
        let count = masterHistoryCount ?? 0
        let content = HStack(spacing: 4) {
            Image(systemName: "clock.arrow.circlepath")
                .font(.system(size: 14.5, weight: .medium))
            if count > 0 {
                Text("\(count)")
                    .font(.system(size: 12, weight: .semibold).monospacedDigit())
            }
        }
        .foregroundStyle(LeverTheme.inkPrimary)
        .padding(.horizontal, count > 0 ? 11 : 0)
        .frame(minWidth: 38, minHeight: 38)
        .contentShape(Capsule())

        if #available(iOS 26.0, *) {
            content.glassEffect(.regular.interactive(), in: Capsule())
        } else {
            content
                .background(LeverTheme.surfaceInset, in: Capsule())
                .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        }
    }

    @ViewBuilder
    private var drawerGlyph: some View {
        let icon = Image(systemName: "sidebar.right")
            .font(.system(size: 15.5, weight: .medium))
            .foregroundStyle(LeverTheme.inkPrimary)
            .frame(width: 38, height: 38)
            .contentShape(Circle())
        if #available(iOS 26.0, *) {
            // Keep the unread badge inside `.glassEffect`'s content pass so `GlassEffectContainer`
            // does not composite the circular glass surface on top of the dot.
            icon
                .overlay(alignment: .topTrailing) {
                    drawerUnreadDot
                }
                .glassEffect(.regular.interactive(), in: Circle())
        } else {
            icon
                .background(LeverTheme.surfaceInset, in: Circle())
                .overlay(Circle().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                .overlay(alignment: .topTrailing) {
                    drawerUnreadDot
                }
        }
    }

    @ViewBuilder
    private var drawerUnreadDot: some View {
        if showDrawerUnreadDot {
            Circle()
                .fill(LeverTheme.unreadRed)
                .frame(width: 8, height: 8)
                .offset(x: -1.5, y: 1.5)
                .allowsHitTesting(false)
        }
    }
}

extension ConversationTopBar where TitleMenu == EmptyView {
    init(
        title: String,
        isSyncing: Bool,
        device: DeviceInfo?,
        agentId: String,
        agentName: String,
        agentRoots: [WorkspaceRoot],
        primaryRootId: String?,
        chatId: String?,
        sessionId: String?,
        showDrawerUnreadDot: Bool,
        isMasterMode: Bool = false,
        masterPadCount: Int = 0,
        masterPadHasWaiting: Bool = false,
        masterPadHasUnread: Bool = false,
        onOpenMasterPad: (() -> Void)? = nil,
        onOpenProfile: (() -> Void)? = nil,
        masterHistoryCount: Int? = nil,
        onOpenMasterHistory: (() -> Void)? = nil,
        onBack: @escaping () -> Void,
        onOpenDrawer: @escaping () -> Void,
        onDesktopScreenshot: ((URL) -> Void)? = nil,
        onSendTerminalReference: ((MessageReference) -> Void)? = nil
    ) {
        self.title = title
        self.isSyncing = isSyncing
        self.device = device
        self.agentId = agentId
        self.agentName = agentName
        self.agentRoots = agentRoots
        self.primaryRootId = primaryRootId
        self.chatId = chatId
        self.sessionId = sessionId
        self.showDrawerUnreadDot = showDrawerUnreadDot
        self.showTitleChevron = false
        self.isMasterMode = isMasterMode
        self.masterPadCount = masterPadCount
        self.masterPadHasWaiting = masterPadHasWaiting
        self.masterPadHasUnread = masterPadHasUnread
        self.onOpenMasterPad = onOpenMasterPad
        self.onOpenMasterProfile = onOpenProfile
        self.masterHistoryCount = masterHistoryCount
        self.onOpenMasterHistory = onOpenMasterHistory
        self.onBack = onBack
        self.onOpenDrawer = onOpenDrawer
        self.onDesktopScreenshot = onDesktopScreenshot
        self.onSendTerminalReference = onSendTerminalReference
        self.hasTitleMenu = false
        self.titleMenu = { EmptyView() }
    }
}
