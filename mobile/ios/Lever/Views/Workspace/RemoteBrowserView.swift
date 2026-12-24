import SwiftUI
import UIKit

enum RemoteScreenMode: String, Equatable, Hashable {
    case browser
    case desktop
}

/// Option A unified host screen cover: keeps a single top-bar entry and lets
/// the user switch seamlessly between the single-tab Mac browser and full Mac
/// remote desktop inside the cover when both are available.
struct RemoteScreenContainerView: View {
    let device: DeviceInfo
    let session: String?
    let canUseBrowser: Bool
    let canUseDesktop: Bool
    var initialMode: RemoteScreenMode
    var onScreenshot: ((URL) -> Void)? = nil

    @AppStorage("lever.remoteScreen.lastMode") private var savedModeRaw = RemoteScreenMode.browser.rawValue
    @State private var activeMode: RemoteScreenMode

    init(
        device: DeviceInfo,
        session: String?,
        canUseBrowser: Bool,
        canUseDesktop: Bool,
        initialMode: RemoteScreenMode,
        onScreenshot: ((URL) -> Void)? = nil
    ) {
        self.device = device
        self.session = session
        self.canUseBrowser = canUseBrowser
        self.canUseDesktop = canUseDesktop
        self.initialMode = initialMode
        self.onScreenshot = onScreenshot
        let resolved: RemoteScreenMode = {
            if initialMode == .browser && canUseBrowser { return .browser }
            if initialMode == .desktop && canUseDesktop { return .desktop }
            return canUseBrowser ? .browser : .desktop
        }()
        _activeMode = State(initialValue: resolved)
    }

    var body: some View {
        Group {
            if activeMode == .browser && canUseBrowser {
                RemoteBrowserView(
                    device: device,
                    session: session,
                    canSwitchToDesktop: canUseDesktop,
                    onSwitchToDesktop: canUseDesktop ? { switchMode(.desktop) } : nil,
                    onScreenshot: onScreenshot
                )
            } else {
                RemoteDesktopView(
                    device: device,
                    onScreenshot: onScreenshot,
                    onSwitchToBrowser: canUseBrowser ? { switchMode(.browser) } : nil
                )
            }
        }
    }

    private func switchMode(_ next: RemoteScreenMode) {
        Haptics.light()
        activeMode = next
        savedModeRaw = next.rawValue
    }
}

/// Contextual 1-tap takeover pill that only appears under the conversation top
/// bar when the current chat session has an active browser session on the host.
struct LiveBrowserSessionBannerView: View {
    let device: DeviceInfo?
    let sessionId: String?
    var isAgentActive: Bool = false
    var onScreenshot: ((URL) -> Void)? = nil

    @Environment(\.scenePhase) private var scenePhase
    @State private var activeModeName: String?
    @State private var showBrowser = false

    private struct PollKey: Equatable {
        let deviceId: String
        let sessionId: String
        let agentActive: Bool
        let foreground: Bool
    }

    private var pollKey: PollKey? {
        guard let device, device.online, device.supportsRemoteBrowser,
              let sessionId, !sessionId.isEmpty else { return nil }
        return PollKey(
            deviceId: device.id,
            sessionId: sessionId,
            agentActive: isAgentActive,
            foreground: scenePhase == .active
        )
    }

    var body: some View {
        Group {
            if let device, let modeName = activeModeName {
                Button {
                    Haptics.light()
                    showBrowser = true
                } label: {
                    HStack(spacing: 8) {
                        Image(systemName: "globe")
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Text(isAgentActive
                             ? L("正在使用 Mac 浏览器", "Using Computer Browser")
                             : L("Mac 浏览器会话进行中", "Computer Browser Session Active"))
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                        if !modeName.isEmpty {
                            Text(modeName)
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                        Spacer(minLength: 0)
                        Text(L("接管", "Take Over"))
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Image(systemName: "chevron.right")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 7)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                }
                .buttonStyle(.plain)
                .padding(.horizontal, 12)
                .fullScreenCover(isPresented: $showBrowser) {
                    RemoteScreenContainerView(
                        device: device,
                        session: sessionId,
                        canUseBrowser: true,
                        canUseDesktop: device.supportsRemoteDesktop,
                        initialMode: .browser,
                        onScreenshot: onScreenshot
                    )
                }
            }
        }
        .task(id: pollKey) {
            guard let key = pollKey, key.foreground else {
                if pollKey == nil { activeModeName = nil }
                return
            }
            while !Task.isCancelled {
                if let st = try? await WorkspaceAPI.browserStatus(device: key.deviceId, sessionId: key.sessionId) {
                    if st.connected {
                        activeModeName = st.mode == "ego-lite" ? "Ego Lite" : "Chrome"
                    } else {
                        activeModeName = nil
                    }
                }
                let interval: Duration = key.agentActive ? .seconds(4) : .seconds(20)
                do { try await Task.sleep(for: interval) } catch { return }
            }
        }
    }
}

struct RemoteBrowserView: View {
    let device: DeviceInfo
    let session: String?
    var canSwitchToDesktop: Bool = false
    var onSwitchToDesktop: (() -> Void)? = nil
    var onScreenshot: ((URL) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var client = RemoteBrowserClient()
    @State private var attempt = 0
    @State private var showAddressEditor = false
    @State private var addressDraft = ""
    @State private var showTextBar = false
    @State private var textDraft = ""
    @State private var openingChrome = false
    @State private var zoomScale: CGFloat = 1.0
    @State private var resetZoomToken = 0
    @State private var landscapeToken: UUID?
    @FocusState private var textFieldFocused: Bool

    var body: some View {
        VStack(spacing: 0) {
            topHeader
            if client.connected {
                addressStrip
            }
            if client.agentBusy && client.connected {
                agentBusyBanner
            }
            canvasArea
            if showTextBar && client.connected && client.mode == .control {
                textInputBar
            }
            if client.connected {
                bottomControls
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
            }
        }
        .background(LeverTheme.canvas)
        .task(id: attempt) {
            await client.connect(device: device.id, sessionId: session)
        }
        .onAppear {
            if landscapeToken == nil {
                landscapeToken = AppOrientationLock.shared.acquireLandscape()
            }
        }
        .onDisappear {
            client.disconnect()
            if let token = landscapeToken {
                landscapeToken = nil
                AppOrientationLock.shared.releaseLandscape(token)
            }
        }
        .alert(L("打开网址", "Open URL"), isPresented: $showAddressEditor) {
            TextField("https://", text: $addressDraft)
                .keyboardType(.URL)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("前往", "Go")) {
                client.navigate(addressDraft)
            }
        }
    }

    private var topHeader: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                LiquidGlassIconButton(
                    systemImage: "xmark",
                    accessibilityLabel: L("关闭", "Close"),
                    size: 38,
                    iconSize: 14.5
                ) {
                    client.disconnect()
                    dismiss()
                }

                if canSwitchToDesktop, let onSwitchToDesktop {
                    LiquidGlassSegmentedBar(
                        items: [
                            SegmentedOptionItem(value: RemoteScreenMode.browser, title: L("浏览器", "Browser")),
                            SegmentedOptionItem(value: RemoteScreenMode.desktop, title: L("整屏", "Screen")),
                        ],
                        selection: Binding(
                            get: { .browser },
                            set: { next in
                                if next == .desktop {
                                    client.disconnect()
                                    onSwitchToDesktop()
                                }
                            }
                        )
                    )
                    .frame(width: 148)
                } else {
                    Text(device.name)
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                }

                Spacer(minLength: 0)

                if client.connected {
                    tabsMenuButton
                }

                LiquidGlassIconButton(
                    systemImage: "arrow.clockwise",
                    accessibilityLabel: L("刷新", "Reload"),
                    size: 38,
                    iconSize: 14.5,
                    isLoading: client.connecting
                ) {
                    if client.connected {
                        client.reload()
                    } else {
                        attempt += 1
                    }
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.top, 6)
        .padding(.bottom, 6)
    }

    private var tabsMenuButton: some View {
        Menu {
            ForEach(client.tabs) { tab in
                Button {
                    client.selectTab(tab.id)
                } label: {
                    Label(
                        tab.title.isEmpty ? (tab.url.isEmpty ? tab.id : tab.url) : tab.title,
                        systemImage: tab.id == client.activeTabId ? "checkmark" : "globe"
                    )
                }
            }
            if client.mode == .control {
                Divider()
                Button {
                    client.newTab()
                } label: {
                    Label(L("新建标签页", "New Tab"), systemImage: "plus")
                }
                if client.tabs.count > 1, !client.activeTabId.isEmpty {
                    Button(role: .destructive) {
                        client.closeTab(client.activeTabId)
                    } label: {
                        Label(L("关闭当前标签页", "Close Current Tab"), systemImage: "xmark")
                    }
                }
            }
        } label: {
            let label = HStack(spacing: 4) {
                Image(systemName: "square.on.square")
                    .font(.system(size: 12.5, weight: .semibold))
                Text("\(max(1, client.tabs.count))")
                    .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
            }
            .foregroundStyle(LeverTheme.inkPrimary)
            .padding(.horizontal, 10)
            .frame(height: 36)

            if #available(iOS 26.0, *) {
                label.glassEffect(.regular.interactive(), in: Capsule())
            } else {
                label
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
            }
        }
        .accessibilityLabel(L("切换标签页", "Switch Tabs"))
    }

    private var addressStrip: some View {
        HStack(spacing: 6) {
            Button {
                Haptics.light()
                client.goBack()
            } label: {
                Image(systemName: "chevron.left")
                    .font(.system(size: 13.5, weight: .semibold))
                    .frame(width: 30, height: 30)
            }
            .buttonStyle(.plain)
            .foregroundStyle(client.mode == .control ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
            .disabled(client.mode != .control)

            Button {
                Haptics.light()
                client.goForward()
            } label: {
                Image(systemName: "chevron.right")
                    .font(.system(size: 13.5, weight: .semibold))
                    .frame(width: 30, height: 30)
            }
            .buttonStyle(.plain)
            .foregroundStyle(client.mode == .control ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
            .disabled(client.mode != .control)

            Button {
                guard client.mode == .control else { return }
                Haptics.light()
                addressDraft = client.currentURL
                showAddressEditor = true
            } label: {
                HStack(spacing: 6) {
                    Image(systemName: "globe")
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(displayAddress)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .frame(height: 30)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)

            if zoomScale > 1.05 {
                Button {
                    Haptics.light()
                    resetZoomToken += 1
                } label: {
                    Text("1x")
                        .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 8)
                        .frame(height: 28)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 12)
        .padding(.bottom, 6)
    }

    private var displayAddress: String {
        if let url = URL(string: client.currentURL), let host = url.host, !host.isEmpty {
            let path = url.path
            return path.isEmpty || path == "/" ? host : "\(host)\(path)"
        }
        if !client.currentTitle.isEmpty { return client.currentTitle }
        return L("输入网址…", "Enter URL…")
    }

    private var agentBusyBanner: some View {
        HStack(spacing: 6) {
            Circle()
                .fill(Color.orange)
                .frame(width: 6, height: 6)
            Text(L("Agent 正在此对话操作浏览器", "Agent is actively using this conversation"))
                .font(.caption)
                .foregroundStyle(LeverTheme.inkSecondary)
            Spacer()
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 5)
        .background(LeverTheme.surfaceInset.opacity(0.6))
    }

    private var canvasArea: some View {
        ZStack {
            if let image = client.currentImage {
                BrowserZoomableCanvas(
                    image: image,
                    viewportSize: client.viewportSize,
                    controlEnabled: client.connected && client.mode == .control,
                    resetZoomToken: resetZoomToken,
                    onZoomChange: { zoomScale = $0 },
                    onTap: { pt in
                        Haptics.light()
                        client.click(x: pt.x, y: pt.y)
                    },
                    onScroll: { pt, dx, dy in
                        client.scroll(x: pt.x, y: pt.y, deltaX: dx, deltaY: dy)
                    }
                )
            } else if client.connecting {
                VStack(spacing: 12) {
                    ProgressView()
                    Text(client.statusText)
                        .font(.subheadline)
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            } else {
                unavailableCard
            }

            if client.currentImage != nil, let err = client.errorMessage, !client.connected {
                VStack(spacing: 12) {
                    Text(err)
                        .font(.footnote)
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .multilineTextAlignment(.center)
                    LiquidGlassCapsuleButton(title: L("重新连接", "Reconnect"), systemImage: "arrow.clockwise") {
                        attempt += 1
                    }
                }
                .padding(16)
                .background(.ultraThinMaterial, in: RoundedRectangle(cornerRadius: 16))
                .padding(24)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }

    private var unavailableCard: some View {
        ScrollView {
            VStack(spacing: 16) {
                Image(systemName: "globe")
                    .font(.system(size: 34))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(client.errorMessage ?? L("暂无法连接到电脑浏览器。", "Unable to connect to the computer browser."))
                    .font(.subheadline)
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .multilineTextAlignment(.center)

                VStack(spacing: 10) {
                    LiquidGlassCapsuleButton(title: L("重新连接", "Reconnect"), systemImage: "arrow.clockwise") {
                        attempt += 1
                    }

                    if client.recovery.contains("open_chrome") || client.backend != "ego-lite" {
                        LiquidGlassCapsuleButton(
                            title: L("在电脑打开 Chrome", "Open Chrome on Computer"),
                            systemImage: "arrow.up.forward.app",
                            isLoading: openingChrome
                        ) {
                            Task {
                                openingChrome = true
                                try? await WorkspaceAPI.openChrome(device: device.id)
                                try? await Task.sleep(for: .milliseconds(900))
                                openingChrome = false
                                attempt += 1
                            }
                        }
                    }

                    if canSwitchToDesktop, let onSwitchToDesktop {
                        LiquidGlassCapsuleButton(
                            title: L("切换到整屏远程桌面", "Switch to Full Remote Desktop"),
                            systemImage: "display"
                        ) {
                            client.disconnect()
                            onSwitchToDesktop()
                        }
                    }
                }
            }
            .padding(24)
            .frame(maxWidth: .infinity)
        }
        .scrollBounceBehavior(.basedOnSize)
    }

    private var textInputBar: some View {
        VStack(spacing: 6) {
            HStack(spacing: 6) {
                TextField(
                    L("输入中文、粘贴内容或自动填充密码…", "Type, paste, or AutoFill into focused field…"),
                    text: $textDraft
                )
                .focused($textFieldFocused)
                .font(.system(size: 14))
                .padding(.horizontal, 12)
                .frame(height: 36)
                .background(LeverTheme.surfaceInset, in: Capsule())
                .submitLabel(.send)
                .onSubmit { submitText(pressEnter: true) }

                Button {
                    submitText(pressEnter: false)
                } label: {
                    Text(L("填入", "Insert"))
                        .font(.system(size: 13, weight: .semibold))
                        .padding(.horizontal, 12)
                        .frame(height: 36)
                        .background(LeverTheme.inkPrimary, in: Capsule())
                        .foregroundStyle(LeverTheme.canvas)
                }
                .buttonStyle(.plain)
                .disabled(textDraft.isEmpty)
            }

            HStack(spacing: 8) {
                quickKeyChip("Enter", label: L("回车", "Enter"))
                quickKeyChip("Tab", label: "Tab")
                quickKeyChip("Escape", label: "Esc")
                quickKeyChip("Backspace", label: "⌫")
                Spacer()
                Button {
                    textFieldFocused = false
                    showTextBar = false
                } label: {
                    Text(L("收起", "Done"))
                        .font(.caption.weight(.medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(LeverTheme.surface)
        .overlay(alignment: .top) { Divider() }
    }

    private func quickKeyChip(_ key: String, label: String) -> some View {
        Button {
            Haptics.light()
            client.pressKey(key)
        } label: {
            Text(label)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 10)
                .frame(height: 26)
                .background(LeverTheme.surfaceInset, in: Capsule())
        }
        .buttonStyle(.plain)
    }

    private func submitText(pressEnter: Bool) {
        Haptics.light()
        if !textDraft.isEmpty {
            client.insertText(textDraft)
            textDraft = ""
        }
        if pressEnter {
            client.pressKey("Enter")
        }
    }

    private var bottomControls: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                LiquidGlassSegmentedBar(
                    items: [
                        SegmentedOptionItem(value: RemoteBrowserControlMode.observe, title: L("只看", "View")),
                        SegmentedOptionItem(value: RemoteBrowserControlMode.control, title: L("控制", "Control")),
                    ],
                    selection: Binding(
                        get: { client.mode },
                        set: { next in
                            client.setMode(next)
                            if next == .observe {
                                textFieldFocused = false
                                showTextBar = false
                            }
                        }
                    )
                )
                .frame(width: 138)

                if client.mode == .control {
                    LiquidGlassIconButton(
                        systemImage: "keyboard",
                        accessibilityLabel: L("输入文字", "Type Text"),
                        activeTint: showTextBar ? LeverTheme.inkPrimary : nil
                    ) {
                        showTextBar.toggle()
                        textFieldFocused = showTextBar
                    }
                }

                Spacer(minLength: 0)

                if let onScreenshot {
                    LiquidGlassIconButton(
                        systemImage: "camera",
                        accessibilityLabel: L("截图发送到对话", "Send Screenshot to Chat")
                    ) {
                        if let fileURL = client.captureCurrentImageToTempFile() {
                            client.disconnect()
                            onScreenshot(fileURL)
                            dismiss()
                        }
                    }
                }
            }
        }
    }
}

// MARK: - Pinch-to-zoom + Tap + Scroll Native Canvas

private struct BrowserZoomableCanvas: UIViewRepresentable {
    let image: UIImage
    let viewportSize: CGSize
    let controlEnabled: Bool
    let resetZoomToken: Int
    let onZoomChange: (CGFloat) -> Void
    let onTap: (CGPoint) -> Void
    let onScroll: (CGPoint, Double, Double) -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(parent: self)
    }

    func makeUIView(context: Context) -> UIScrollView {
        let scroll = UIScrollView()
        scroll.delegate = context.coordinator
        scroll.minimumZoomScale = 1.0
        scroll.maximumZoomScale = 4.0
        scroll.bouncesZoom = true
        scroll.showsHorizontalScrollIndicator = false
        scroll.showsVerticalScrollIndicator = false
        scroll.backgroundColor = .clear

        let imageView = UIImageView(image: image)
        imageView.contentMode = .scaleAspectFit
        imageView.isUserInteractionEnabled = true
        imageView.translatesAutoresizingMaskIntoConstraints = true
        scroll.addSubview(imageView)

        let tap = UITapGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.handleTap(_:)))
        imageView.addGestureRecognizer(tap)

        let pan = UIPanGestureRecognizer(target: context.coordinator, action: #selector(Coordinator.handleScrollPan(_:)))
        pan.maximumNumberOfTouches = 1
        pan.delegate = context.coordinator
        scroll.addGestureRecognizer(pan)

        context.coordinator.scrollView = scroll
        context.coordinator.imageView = imageView
        context.coordinator.pageScrollPan = pan
        return scroll
    }

    func updateUIView(_ scroll: UIScrollView, context: Context) {
        context.coordinator.parent = self
        guard let imageView = context.coordinator.imageView else { return }
        imageView.image = image

        let bounds = scroll.bounds.size
        if bounds.width > 0, bounds.height > 0,
           scroll.zoomScale <= 1.01,
           imageView.frame.size != bounds {
            imageView.frame = CGRect(origin: .zero, size: bounds)
            scroll.contentSize = bounds
        }

        if context.coordinator.lastResetToken != resetZoomToken {
            context.coordinator.lastResetToken = resetZoomToken
            scroll.setZoomScale(1.0, animated: true)
            onZoomChange(1.0)
        }
    }

    final class Coordinator: NSObject, UIScrollViewDelegate, UIGestureRecognizerDelegate {
        var parent: BrowserZoomableCanvas
        weak var scrollView: UIScrollView?
        weak var imageView: UIImageView?
        weak var pageScrollPan: UIPanGestureRecognizer?
        var lastResetToken = 0
        private var lastPanPoint: CGPoint = .zero

        init(parent: BrowserZoomableCanvas) {
            self.parent = parent
        }

        func viewForZooming(in scrollView: UIScrollView) -> UIView? {
            imageView
        }

        func scrollViewDidZoom(_ scrollView: UIScrollView) {
            DispatchQueue.main.async { [weak self] in
                self?.parent.onZoomChange(scrollView.zoomScale)
            }
        }

        func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            if gestureRecognizer === pageScrollPan {
                guard let scroll = scrollView else { return false }
                // At 1x zoom, 1-finger drag scrolls the remote webpage; when zoomed
                // in, UIScrollView pans the magnified viewport locally.
                return parent.controlEnabled && scroll.zoomScale <= 1.05
            }
            return true
        }

        @objc func handleTap(_ recognizer: UITapGestureRecognizer) {
            guard parent.controlEnabled, let imageView else { return }
            let loc = recognizer.location(in: imageView)
            guard let pt = mapPoint(loc, in: imageView) else { return }
            showTapFeedback(at: loc, in: imageView)
            parent.onTap(pt)
        }

        @objc func handleScrollPan(_ recognizer: UIPanGestureRecognizer) {
            guard parent.controlEnabled, let imageView else { return }
            let loc = recognizer.location(in: imageView)
            switch recognizer.state {
            case .began:
                lastPanPoint = loc
            case .changed:
                let dx = Double(lastPanPoint.x - loc.x) * 2.0
                let dy = Double(lastPanPoint.y - loc.y) * 2.0
                lastPanPoint = loc
                guard abs(dx) > 0.5 || abs(dy) > 0.5 else { return }
                let pt = mapPoint(loc, in: imageView) ?? CGPoint(
                    x: parent.viewportSize.width / 2,
                    y: parent.viewportSize.height / 2
                )
                parent.onScroll(pt, dx, dy)
            default:
                break
            }
        }

        private func mapPoint(_ point: CGPoint, in imageView: UIImageView) -> CGPoint? {
            guard let img = imageView.image, img.size.width > 0, img.size.height > 0 else { return nil }
            let rect = aspectFitRect(imageSize: img.size, container: imageView.bounds)
            guard rect.width > 0, rect.height > 0, rect.contains(point) else { return nil }
            let nx = (point.x - rect.minX) / rect.width
            let ny = (point.y - rect.minY) / rect.height
            return CGPoint(
                x: max(0, min(parent.viewportSize.width, nx * parent.viewportSize.width)),
                y: max(0, min(parent.viewportSize.height, ny * parent.viewportSize.height))
            )
        }

        private func aspectFitRect(imageSize: CGSize, container: CGRect) -> CGRect {
            let scale = min(container.width / imageSize.width, container.height / imageSize.height)
            let w = imageSize.width * scale
            let h = imageSize.height * scale
            return CGRect(
                x: container.midX - w / 2,
                y: container.midY - h / 2,
                width: w,
                height: h
            )
        }

        private func showTapFeedback(at point: CGPoint, in container: UIView) {
            let ring = UIView(frame: CGRect(x: point.x - 14, y: point.y - 14, width: 28, height: 28))
            ring.layer.cornerRadius = 14
            ring.layer.borderWidth = 2
            ring.layer.borderColor = UIColor.label.withAlphaComponent(0.6).cgColor
            ring.backgroundColor = UIColor.label.withAlphaComponent(0.12)
            ring.isUserInteractionEnabled = false
            container.addSubview(ring)
            UIView.animate(withDuration: 0.24, animations: {
                ring.transform = CGAffineTransform(scaleX: 1.5, y: 1.5)
                ring.alpha = 0
            }, completion: { _ in
                ring.removeFromSuperview()
            })
        }
    }
}
