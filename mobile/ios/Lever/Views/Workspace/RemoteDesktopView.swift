import SwiftUI
import WebKit

@MainActor
@Observable
private final class DesktopReceiver: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
    let device: String
    let systemLogin: Bool
    private var endpoint: String?
    private var screenHost: String?
    var loginOrigin: URL? { screenHost.flatMap { URL(string: "http://" + $0 + "/") } }
    var askForCredentials = false
    var needsUsername = false
    var status: RemoteDesktopStatus?
    var ready: JSONValue?
    var error: String?
    var route = ""
    var details = ""
    var recovering = false
    var controlling = false
    var audio = false
    var quality = "balanced"
    var screenshotError = false
    var displayNotice: String?
    var showPad = false
    var privateDesktop: Bool { privacy && ready?["display"]?.string == "virtual" }
    var privacy: Bool { ready?["privacy"]?.bool == true && !recovering }
    @ObservationIgnored weak var web: WKWebView?
    @ObservationIgnored var onScreenshot: ((URL) -> Void)?
    private var sessionID: String?
    private var requestedShot = false
    private var path: String { "/api/nodes/\(device)/remote-desktop" }

    init(device: String, systemLogin: Bool = false) {
        self.device = device
        self.systemLogin = systemLogin
    }

    func load() async {
        do {
            var response = try await WorkspaceAPI.desktopStatus(device: device)
            // Dismissing the login viewer and closing its tunnel are asynchronous.
            for _ in 0..<5 {
                guard !systemLogin, response.resumeDesktop == true else { break }
                try await Task.sleep(for: .milliseconds(300))
                response = try await WorkspaceAPI.desktopStatus(device: device)
            }
            defer { status = response }
            if response.mode == "off" {
                error = L("请在电脑的「设置 → 远程与设备」开启远程桌面。", "Enable Remote Desktop under Settings → Remote & Devices on the computer.")
            } else if !response.online {
                error = L("请先打开电脑上的 Lever 桌面应用。", "Open the Lever desktop app on the computer.")
            } else if response.busy {
                error = L("这台电脑已有远程会话。", "This computer already has a remote session.")
            } else if systemLogin {
                guard response.canSignIn, response.os == "darwin" else {
                    error = L("请在 Mac 上启用屏幕共享。", "Enable Screen Sharing on your Mac.")
                    return
                }
                let location: String = try await LeverBridge.shared.request("POST", path: "/native/remote-desktop/screen", body: ["node": device])
                guard let url = URL(string: location), url.scheme == "ws", url.host == "127.0.0.1", let port = url.port else {
                    throw LeverCoreError.invalidResponse
                }
                screenHost = "127.0.0.1:\(port)"
                endpoint = location
                route = L("系统登录", "System sign-in")
                if Task.isCancelled { close() }
            } else if response.locked {
                if response.canSignIn {
                    error = L("电脑已锁屏，请使用系统登录或在电脑上解锁。", "Computer locked. Use system sign-in or unlock it locally.")
                } else if response.system {
                    error = response.os == "darwin"
                        ? L("电脑已锁屏。请在 Mac「系统设置 → 通用 → 共享」中开启「屏幕共享」，允许登录账号访问，再重新连接。", "Computer locked. On the Mac, enable Screen Sharing under System Settings → General → Sharing, allow your account and reconnect.")
                        : L("电脑已锁屏。请在 Windows「设置 → 系统 → 远程桌面」启用服务后重试。家庭版不支持系统登录。", "Computer locked. Enable Remote Desktop in Windows Settings → System → Remote Desktop. Windows Home cannot host sign-in.")
                } else {
                    error = L("电脑已锁屏。请在电脑上解锁。若要远程登录，需提前在主机允许控制和系统登录。", "Unlock the computer locally. Remote sign-in requires the host to allow control and system sign-in in advance.")
                }
            } else if !response.capture {
                error = L("请在电脑上允许 Lever 录制屏幕。", "Allow Lever to record the screen on the computer.")
            }
        } catch LeverCoreError.http(403, _) {
            self.error = L("请确认手机与电脑直接配对，并在电脑的「远程与设备」中授予管理权限。", "Pair the phone directly with the computer and grant Admin access under Remote & Devices.")
        } catch LeverCoreError.http(404, _), LeverCoreError.http(426, _) {
            self.error = L("请确认设备仍已配对，并更新电脑端 Lever 后重试。", "Check that the device is still paired and update Lever Desktop.")
        } catch {
            self.error = L("无法连接电脑。请确认两端在线，并在电脑的「远程与设备 → 远程桌面」检查本机状态。", "Cannot reach the computer. Check both devices are online and review Remote & Devices → Remote Desktop on the host.")
        }
    }

    func canReturnToDesktop() async -> Bool {
        let state = try? await WorkspaceAPI.desktopStatus(device: device)
        return state?.resumeDesktop == true
    }

    func send(_ action: String, _ value: Any = true) {
        guard let web else { return }
        web.callAsyncJavaScript("window.desktopAction?.(action, value)", arguments: ["action": action, "value": value], in: nil, in: .page, completionHandler: nil)
    }

    func capture() {
        requestedShot = true
        send("shot")
    }

    func close() {
        send("close")
        web = nil
        endpoint = nil
        askForCredentials = false
        if let screenHost {
            self.screenHost = nil
            Task { try? await LeverBridge.shared.requestVoid("POST", path: "/native/remote-desktop/screen/close", body: ["host": screenHost]) }
        }
        if let sessionID {
            self.sessionID = nil
            Task { try? await LeverBridge.shared.requestVoid("POST", path: path + "/close", body: ["id": sessionID]) }
        }
    }

    private func request(_ event: JSONValue, from web: WKWebView) async {
        guard let action = event["action"]?.string, ["prepare", "offer", "close", "stream", "ice"].contains(action),
              let id = event["id"]?.int64 else { return }
        do {
            let value: JSONValue
            if action == "stream" {
                guard sessionID != nil, self.web === web else { throw LeverCoreError.invalidResponse }
                value = try await LeverBridge.shared.request("POST", path: "/native/remote-desktop/stream", body: ["node": device])
                guard let location = value.string, let url = URL(string: location), url.scheme == "ws",
                      url.host == "127.0.0.1", let port = url.port else { throw LeverCoreError.invalidResponse }
                screenHost = "127.0.0.1:\(port)"
                if self.web !== web { close(); return }
            } else {
                value = try await LeverBridge.shared.request("POST", path: path + "/" + action, body: event["body"])
            }
            if action == "offer" {
                sessionID = value["id"]?.string
                if self.web !== web { close(); return }
            }
            let result = try JSONSerialization.jsonObject(with: JSONEncoder().encode(value), options: .fragmentsAllowed)
            web.callAsyncJavaScript("window.desktopReply(id, result)", arguments: ["id": id, "result": result], in: nil, in: .page, completionHandler: nil)
        } catch {
            var reason = "desktop_network"
            if case let LeverCoreError.http(status, message) = error {
                let code = String(message.split(separator: " ").last ?? "")
                if code.hasPrefix("desktop_") { reason = code }
                else if status == 403 { reason = "desktop_denied" }
            }
            web.callAsyncJavaScript("window.desktopReply(id, null, reason)", arguments: ["id": id, "reason": reason], in: nil, in: .page, completionHandler: nil)
        }
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let web, message.webView === web, message.frameInfo.isMainFrame,
              let raw = message.body as? String, raw.utf8.count <= 8 << 20,
              let event = try? JSONDecoder().decode(JSONValue.self, from: Data(raw.utf8)) else { return }
        switch event["type"]?.string {
        case "request" where !systemLogin: Task { await request(event, from: web) }
        case "screen" where systemLogin:
            if let endpoint {
                self.endpoint = nil
                send("connect", endpoint)
            }
        case "credentials" where systemLogin:
            needsUsername = event["username"]?.bool == true
            askForCredentials = true
        case "ready":
            ready = event
            send("hint", L("双指缩放画面 · 轻点单击 · 长按拖动 · 双指滚动", "Pinch the screen to zoom · Tap to click · Hold to drag · Two fingers to scroll"))
        case "recovering":
            recovering = event["value"]?.bool == true
        case "stats":
            let label = switch event["route"]?.string {
            case "pictures": L("低帧率 · 暂无声音", "Low frame rate · No audio")
            case "relay": L("中继", "Relay")
            case "direct": L("直连", "Direct")
            default: L("已连接", "Connected")
            }
            let ms = event["ms"]?.int64 ?? 0
            route = ms > 0 ? "\(label) · \(ms) ms" : label
            details = event["details"]?.string ?? ""
            if let loss = event["lossPercent"]?.string {
                details += L(" · 丢包率 \(loss)%", " · \(loss)% packet loss")
            }
        case "notice":
            if event["reason"]?.string == "privacy" { controlling = false }
            displayNotice = switch event["reason"]?.string {
            case "restore": L("未能关闭隐私屏。断开远程桌面可恢复本机屏幕。", "Could not turn off the privacy screen. Disconnect to restore local displays.")
            case "privacy": L("隐私屏未开启，已切到只看。电脑本机的屏幕仍然可见。", "Privacy screen did not turn on. Switched to view only. Local displays are still visible.")
            case "window": L("无法移入当前窗口。请选择可移动的普通窗口后再试。", "Could not move the focused window. Try a regular, movable window.")
            default: nil
            }
        case "drag": Haptics.light()
        case "shot":
            guard requestedShot, let onScreenshot else { return }
            requestedShot = false
            guard let base64 = event["data"]?.string, let data = Data(base64Encoded: base64), data.count <= AttachmentLimits.maxImageBytes else {
                screenshotError = true
                return
            }
            let url = FileManager.default.temporaryDirectory.appendingPathComponent("desktop-\(UUID().uuidString).jpg")
            do {
                try data.write(to: url, options: [.atomic, .completeFileProtection])
                onScreenshot(url)
            } catch { screenshotError = true }
        case "shotError":
            requestedShot = false
            screenshotError = true
        case "error": failed(event["error"]?.string)
        default: break
        }
    }

    func failed(_ reason: String? = nil) {
        ready = nil
        recovering = false
        route = ""
        error = switch reason {
        case "desktop_locked": L("电脑已锁屏。请重新连接以检查系统登录，或在电脑上解锁。", "Computer locked. Reconnect to check system sign-in or unlock it locally.")
        case "desktop_busy": L("电脑正在共享，或连接请求过多。请稍后重试。", "The computer is sharing or has too many pending connections. Try again shortly.")
        case "desktop_offline": L("请打开电脑上的 Lever 桌面应用后重试。", "Open Lever Desktop on the computer and retry.")
        case "desktop_capture": L("无法获取画面。请在电脑的 Lever「设置 → 远程与设备 → 远程桌面」检查录屏权限和显示器。", "Cannot capture the screen. Check recording access and the display in Lever under Settings → Remote & Devices → Remote Desktop.")
        case "desktop_display": L("电脑的显示器已更改或不可用。请确认显示器已连接后重试。", "The display changed or is unavailable. Check the display connection and retry.")
        case "desktop_input": L("电脑无法接收操作。请在电脑的远程桌面设置中检查控制权限。", "The computer cannot accept input. Check control permissions in Remote Desktop settings.")
        case "desktop_timeout": L("等待远程桌面响应超时，请检查两端网络后重新连接。", "Remote desktop timed out. Check both connections and reconnect.")
        case "desktop_expired": L("连接请求已过期，请重新连接。", "Connection request expired. Reconnect to try again.")
        case "desktop_denied": L("请确认手机与电脑直接配对，并在电脑的「远程与设备」中授予管理权限。", "Pair the phone directly with the computer and grant Admin access under Remote & Devices.")
        case "desktop_stopped": L("远程桌面已断开。", "Remote desktop disconnected.")
        case "desktop_auth": L("系统登录失败，请检查账号和屏幕共享权限。", "Sign-in failed. Check your account and screen sharing permissions.")
        default: L("无法连接电脑。请确认两端在线，并在电脑的「远程与设备 → 远程桌面」检查本机状态。", "Cannot reach the computer. Check both devices are online and review Remote & Devices → Remote Desktop on the host.")
        }
        close()
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) { failed() }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
        let url = action.request.url
        let origin = systemLogin ? loginOrigin : URL(string: "http://127.0.0.1/")
        let allowed = url?.absoluteString == "about:blank" || (origin != nil && url == origin)
        decisionHandler(allowed ? .allow : .cancel)
    }
}

private struct DesktopCanvas: UIViewRepresentable {
    let receiver: DesktopReceiver

    func makeCoordinator() -> DesktopReceiver { receiver }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = []
        config.websiteDataStore = .nonPersistent()
        config.userContentController.add(receiver, name: "desktop")
        let web = WKWebView(frame: .zero, configuration: config)
        receiver.web = web
        web.isOpaque = false
        web.navigationDelegate = receiver
        web.scrollView.isScrollEnabled = false
        web.scrollView.contentInsetAdjustmentBehavior = .never
        let name = receiver.systemLogin ? "login" : "desktop"
        guard let url = Bundle.main.url(forResource: name, withExtension: "html", subdirectory: "Desktop") else {
            Task { receiver.failed() }
            return web
        }
        let origin = receiver.systemLogin ? receiver.loginOrigin : URL(string: "http://127.0.0.1/")
        if let origin, let html = try? String(contentsOf: url, encoding: .utf8) {
            web.loadHTMLString(html, baseURL: origin)
        } else {
            Task { receiver.failed() }
        }
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {}

    static func dismantleUIView(_ web: WKWebView, coordinator: DesktopReceiver) {
        coordinator.close()
        web.configuration.userContentController.removeScriptMessageHandler(forName: "desktop")
        web.stopLoading()
    }
}

struct RemoteDesktopView: View {
    let device: DeviceInfo
    var onScreenshot: ((URL) -> Void)?
    var onSwitchToBrowser: (() -> Void)? = nil
    @State private var receiver: DesktopReceiver
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var phase
    @State private var showText = false
    @State private var text = ""
    @State private var showLogin = false
    @State private var username = ""
    @State private var password = ""
    @State private var toolsHidden = false
    @State private var landscapeToken: UUID?

    init(
        device: DeviceInfo,
        onScreenshot: ((URL) -> Void)? = nil,
        onSwitchToBrowser: (() -> Void)? = nil
    ) {
        self.device = device
        self.onScreenshot = onScreenshot
        self.onSwitchToBrowser = onSwitchToBrowser
        _receiver = State(initialValue: DesktopReceiver(device: device.id))
    }

    var body: some View {
        GeometryReader { proxy in
            let wide = proxy.size.width > proxy.size.height && receiver.ready != nil
            VStack(spacing: 0) {
                if !wide {
                    LiquidGlassNavHeader(title: device.name, subtitle: receiver.privacy ? L("隐私屏 · ", "Privacy · ") + receiver.route : receiver.route, backSystemImage: "xmark", onBack: { dismiss() }) {
                        if let onSwitchToBrowser {
                            LiquidGlassIconButton(systemImage: "globe", accessibilityLabel: L("切换到浏览器", "Switch to Browser")) {
                                receiver.close()
                                onSwitchToBrowser()
                            }
                        }
                        if receiver.ready != nil { options.disabled(receiver.recovering) }
                    }
                }
                ZStack {
                    if let error = receiver.error {
                        unavailable(error)
                    } else {
                        if receiver.status != nil {
                            DesktopCanvas(receiver: receiver).id(ObjectIdentifier(receiver))
                        }
                        if receiver.ready == nil || receiver.recovering {
                            ProgressView(receiver.recovering ? L("正在更新画面，已暂停远程输入。", "Refreshing the screen. Remote input is paused.") : L("正在连接远程桌面…", "Connecting to remote desktop…"))
                                .frame(maxWidth: .infinity, maxHeight: .infinity)
                                .background(LeverTheme.canvas)
                        }
                    }
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                if !wide && receiver.ready != nil { controls.disabled(receiver.recovering).padding(.vertical, 10) }
            }
            .overlay(alignment: .topTrailing) {
                if wide {
                    HStack(spacing: 6) {
                        if receiver.privacy {
                            Image(systemName: "eye.slash.fill")
                                .accessibilityLabel(L("隐私屏已开启", "Privacy screen on"))
                                .padding(8).background(.regularMaterial, in: Circle())
                        }
                        if !toolsHidden {
                            LiquidGlassIconButton(systemImage: "xmark", accessibilityLabel: L("关闭", "Close")) { dismiss() }
                            if let onSwitchToBrowser {
                                LiquidGlassIconButton(systemImage: "globe", accessibilityLabel: L("切换到浏览器", "Switch to Browser")) {
                                    receiver.close()
                                    onSwitchToBrowser()
                                }
                            }
                            controls.disabled(receiver.recovering)
                            options.disabled(receiver.recovering)
                        }
                        LiquidGlassIconButton(systemImage: toolsHidden ? "ellipsis" : "chevron.right", accessibilityLabel: L("工具栏", "Toolbar")) { toolsHidden.toggle() }
                    }.padding(10)
                }
            }
        }
        .background(LeverTheme.canvas)
        .task(id: ObjectIdentifier(receiver)) {
            let current = receiver
            if !current.systemLogin, let onScreenshot {
                current.onScreenshot = { url in onScreenshot(url); dismiss() }
            }
            await current.load()
            try? await Task.sleep(for: .seconds(35))
            if !Task.isCancelled && current.ready == nil && current.error == nil && !current.askForCredentials { current.failed() }
        }
        .task(id: receiver.systemLogin && receiver.ready != nil && phase == .active) {
            let current = receiver
            guard current.systemLogin, current.status?.locked == true else { return }
            while !Task.isCancelled && current.ready != nil && phase == .active {
                do { try await Task.sleep(for: .seconds(2)) } catch { return }
                if await current.canReturnToDesktop(), !Task.isCancelled, current === receiver,
                   current.ready != nil, phase == .active {
                    current.close()
                    receiver = DesktopReceiver(device: device.id)
                    return
                }
            }
        }
        .onAppear {
            if landscapeToken == nil { landscapeToken = AppOrientationLock.shared.acquireLandscape() }
        }
        .onDisappear {
            username = ""; password = ""
            if let token = landscapeToken {
                landscapeToken = nil
                AppOrientationLock.shared.releaseLandscape(token)
            }
        }
        .onChange(of: receiver.recovering) { _, recovering in
            if recovering { showText = false }
        }
        .onChange(of: receiver.error) { _, error in
            if error != nil {
                username = ""; password = ""; text = ""; showText = false
            }
        }
        .onChange(of: phase) { _, next in
            if receiver.systemLogin && next == .background {
                username = ""; password = ""
                receiver.failed("desktop_stopped")
            } else { receiver.send("pause", next != .active) }
        }
        .sheet(isPresented: $showLogin) { SystemLoginSheet(device: device) }
        .alert(L("Mac 屏幕共享", "Mac Screen Sharing"), isPresented: $receiver.askForCredentials) {
            if receiver.needsUsername {
                TextField(L("Mac 用户名", "Mac username"), text: $username)
                    .textInputAutocapitalization(.never).autocorrectionDisabled()
            }
            SecureField(receiver.needsUsername ? L("Mac 账户密码", "Mac account password") : L("VNC 专用密码", "VNC password"), text: $password)
            Button(L("取消", "Cancel"), role: .cancel) {
                username = ""; password = ""
                receiver.failed("desktop_stopped")
            }
            Button(L("登录", "Sign in")) {
                receiver.send("credentials", ["username": username, "password": password])
                username = ""; password = ""
            }
        } message: {
            Text(L("连接到 \(device.name)。Lever 不保存登录密码。", "Connecting to \(device.name). Lever does not save your password."))
        }
        .alert(L("输入文字", "Type text"), isPresented: $showText) {
            TextField(L("发送到电脑", "Send to computer"), text: $text)
            Button(L("取消", "Cancel"), role: .cancel) { text = "" }
            Button(L("输入", "Type")) { receiver.send("text", String(text.prefix(16384))); text = "" }
        }
        .alert(L("显示器", "Display"), isPresented: Binding(
            get: { receiver.displayNotice != nil },
            set: { if !$0 { receiver.displayNotice = nil } }
        )) {
            Button(L("好", "OK")) {}
        } message: { Text(receiver.displayNotice ?? "") }
        .alert(L("无法添加截图", "Cannot add screenshot"), isPresented: $receiver.screenshotError) {
            Button(L("好", "OK")) {}
        }
    }

    private func unavailable(_ message: String) -> some View {
        ScrollView {
            VStack(spacing: 18) {
                Image(systemName: "display").font(.system(size: 34))
                Text(message).font(.subheadline).foregroundStyle(LeverTheme.inkSecondary)
                let canLogin = receiver.status?.canSignIn == true
                let loginFirst = canLogin && receiver.status?.locked == true
                if !loginFirst { reconnect }
                if canLogin {
                    LiquidGlassCapsuleButton(title: L("系统登录", "System sign-in"), systemImage: "lock") {
                        if receiver.status?.os == "darwin" {
                            receiver = DesktopReceiver(device: device.id, systemLogin: true)
                        } else { showLogin = true }
                    }
                    if receiver.systemLogin {
                        LiquidGlassCapsuleButton(title: L("使用系统客户端", "Use external client")) { showLogin = true }
                    }
                }
                if loginFirst { reconnect }
            }.multilineTextAlignment(.center).padding(24).frame(maxWidth: .infinity)
        }.scrollBounceBehavior(.basedOnSize)
    }

    private var reconnect: some View {
        LiquidGlassCapsuleButton(title: L("重新连接", "Reconnect"), systemImage: "arrow.clockwise") {
            receiver = DesktopReceiver(device: device.id)
        }
    }

    private var controls: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                if receiver.ready?["control"]?.bool == true {
                    LiquidGlassSegmentedBar(items: [
                        SegmentedOptionItem(value: false, title: L("只看", "View")),
                        SegmentedOptionItem(value: true, title: L("控制", "Control"))
                    ], selection: Binding(get: { receiver.controlling }, set: { value in
                        receiver.controlling = value
                        receiver.send("control", value)
                    })).frame(width: 142)
                    if receiver.controlling {
                        LiquidGlassIconButton(systemImage: "keyboard", accessibilityLabel: L("输入文字", "Type text")) { showText = true }
                        if !receiver.systemLogin {
                            LiquidGlassIconButton(systemImage: "computermouse", accessibilityLabel: L("右键", "Right click")) { receiver.send("right") }
                        }
                    }
                } else {
                    Text(L("只看", "View only")).font(.caption)
                }
                if receiver.systemLogin {
                    LiquidGlassCapsuleButton(title: L("返回桌面", "Desktop"), systemImage: "display") {
                        receiver.close()
                        receiver = DesktopReceiver(device: device.id)
                    }
                } else if onScreenshot != nil {
                    LiquidGlassIconButton(systemImage: "camera", accessibilityLabel: L("截屏添加到对话", "Add screenshot to chat")) { receiver.capture() }
                }
            }
        }
    }

    @ViewBuilder private var screenOptions: some View {
        if let displays = receiver.ready?["displays"]?.array, displays.count > 1 {
            Picker(L("显示器", "Displays"), selection: Binding(
                get: { receiver.ready?["display"]?.string ?? "" },
                set: { receiver.send("display", $0) }
            )) {
                ForEach(displays, id: \.self) { display in
                    let id = display["id"]?.string ?? ""
                    Text(display["name"]?.string ?? "").tag(id)
                }
            }
        }
        if let privacy = receiver.ready?["privacy"]?.bool, receiver.controlling || privacy {
            Toggle(isOn: Binding(get: { privacy }, set: { receiver.send("privacy", $0) })) {
                Label(L("隐私屏", "Privacy screen"), systemImage: "eye.slash")
            }
        }
        if receiver.privateDesktop && receiver.controlling {
            Button(L("移入当前窗口", "Move focused window here"), systemImage: "macwindow.on.rectangle") {
                receiver.send("move-window")
            }
            Toggle(L("竖屏触控板", "Portrait trackpad"), isOn: Binding(
                get: { receiver.showPad },
                set: { receiver.showPad = $0; receiver.send("pad", $0) }
            ))
        }
    }

    private var options: some View {
        Menu {
            if UIDevice.current.userInterfaceIdiom == .phone {
                Button(L("旋转屏幕", "Rotate screen"), systemImage: "rotate.right") {
                    let scene = UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }
                        .first { $0.activationState == .foregroundActive }
                    AppOrientationLock.shared.setLandscape(scene?.interfaceOrientation.isLandscape != true)
                }
            }
            screenOptions
            if !receiver.systemLogin {
                if !receiver.details.isEmpty { Text(receiver.details) }
                Picker(L("画质", "Quality"), selection: Binding(get: { receiver.quality }, set: { next in receiver.quality = next; receiver.send("quality", next) })) {
                    Text(L("省流", "Data saver")).tag("low")
                    Text(L("平衡", "Balanced")).tag("balanced")
                    Text(L("高清", "High")).tag("high")
                }
            }
            if receiver.ready?["audio"]?.bool == true {
                Toggle(L("系统声音", "System audio"), isOn: Binding(get: { receiver.audio }, set: { next in receiver.audio = next; receiver.send("audio", next) }))
            }
            if receiver.controlling {
                Section(L("快捷键", "Shortcuts")) {
                    let mac = receiver.status?.os == "darwin"
                    ForEach(["Escape", "Tab", "Enter", "Backspace", "KeyC", "KeyV", "KeyZ"], id: \.self) { key in
                        Button(key.hasPrefix("Key") ? (mac ? "⌘" : "Ctrl+") + key.suffix(1) : key) {
                            receiver.send("shortcut", key.hasPrefix("Key") ? [mac ? "MetaLeft" : "ControlLeft", key] : [key])
                        }
                    }
                }
            }
        } label: {
            let icon = Image(systemName: "ellipsis").font(.body.weight(.semibold))
                .frame(width: 36, height: 36).foregroundStyle(LeverTheme.inkPrimary)
            if #available(iOS 26.0, *) {
                icon.glassEffect(.regular.interactive(), in: Circle())
            } else {
                icon.background(.regularMaterial, in: Circle())
            }
        }.accessibilityLabel(L("桌面选项", "Desktop options"))
    }
}

private struct SystemLoginSheet: View {
    let device: DeviceInfo
    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @Environment(\.scenePhase) private var scenePhase

    @State private var presented = false
    @State private var status: RemoteDesktopStatus?
    @State private var forward: MobilePortForwardInfo?
    @State private var isLoading = true
    @State private var isBusy = false
    @State private var error: String?
    @State private var copied = false

    private var localAddress: String? {
        forward.map { "127.0.0.1:\($0.localPort)" }
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 16) {
                if let unavailable = NodeAction.workspace.unavailable(on: device) {
                    statusCard(icon: "display.trianglebadge.exclamationmark", title: L("当前不可用", "Unavailable"), detail: unavailable)
                } else if isLoading {
                    ProgressView().tint(LeverTheme.inkSecondary)
                    Text(L("正在检测系统登录状态…", "Checking system sign-in…"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else if let error {
                    statusCard(icon: "exclamationmark.circle", title: L("无法获取状态", "Unable to Check Status"), detail: error)
                    LiquidGlassCapsuleButton(title: L("重试", "Retry")) { Task { await refresh() } }
                } else if let status, status.system, let port = status.systemPort {
                    let client = port == 3389 ? "RDP" : "VNC"
                    if !status.systemReady {
                        statusCard(
                            icon: "desktopcomputer",
                            title: L("未检测到系统登录服务", "System sign-in service unavailable"),
                            detail: port == 3389
                                ? L("请在支持远程桌面的 Windows 电脑上开启「设置 → 系统 → 远程桌面」。", "Enable Settings → System → Remote Desktop on a supported Windows PC.")
                                : L("请在 Mac 的「系统设置 → 通用 → 共享」中开启屏幕共享。", "Enable Screen Sharing under System Settings → General → Sharing on your Mac.")
                        )
                        LiquidGlassCapsuleButton(title: L("重新检测", "Check Again")) { Task { await refresh() } }
                    } else {
                        statusCard(
                            icon: "display",
                            title: forward == nil ? L("系统登录已就绪", "System Sign-in Ready") : L("加密 \(client) 隧道运行中", "Encrypted \(client) Tunnel Active"),
                            detail: forward == nil
                                ? L("将在本机开启临时回环隧道转发至 \(device.name) 的 127.0.0.1:\(port)。", "Opens a temporary local loopback tunnel forwarding to 127.0.0.1:\(port) on \(device.name).")
                                : L("使用 \(client) 客户端连接下方地址。iOS 挂起 Lever 时隧道可能中断。", "Connect a \(client) client to this address. iOS may suspend the tunnel when Lever is in the background.")
                        )

                        if let addr = localAddress {
                            HStack(spacing: 10) {
                                Text(addr)
                                    .font(.system(size: 14, weight: .medium, design: .monospaced))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .textSelection(.enabled)
                                Spacer()
                                Button(copied ? L("已复制", "Copied") : L("复制", "Copy")) {
                                    UIPasteboard.general.string = addr
                                    Haptics.light()
                                    copied = true
                                    Task {
                                        try? await Task.sleep(for: .seconds(1.5))
                                        copied = false
                                    }
                                }
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            }
                            .padding(.horizontal, 14)
                            .padding(.vertical, 12)
                            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                            .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))

                            HStack(spacing: 10) {
                                if port == 5900 {
                                    LiquidGlassCapsuleButton(title: L("打开 VNC 客户端", "Open VNC Client"), fullWidth: true) {
                                        if let url = URL(string: "vnc://\(addr)") { openURL(url) }
                                    }
                                }
                                LiquidGlassCapsuleButton(title: L("停止隧道", "Stop Tunnel")) {
                                    Task { await stopTunnel() }
                                }
                            }
                        } else {
                            LiquidGlassCapsuleButton(title: isBusy ? L("正在启动…", "Starting…") : L("开启加密隧道", "Start Encrypted Tunnel"), fullWidth: true) {
                                Task { await startTunnel(port: port) }
                            }
                            .disabled(isBusy)
                        }
                    }
                } else {
                    statusCard(
                        icon: "lock.desktopcomputer",
                        title: L("系统登录未开启", "System sign-in is off"),
                        detail: L("请在主机的远程桌面设置中允许系统登录。", "Allow system sign-in in Remote Desktop settings on the host.")
                    )
                    LiquidGlassCapsuleButton(title: L("重新检测", "Check Again")) { Task { await refresh() } }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(LeverTheme.canvas)
            .navigationTitle(L("系统登录", "System Sign-in"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        Task { await refresh() }
                    } label: {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 14.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .disabled(isLoading || isBusy)
                }
            }
        }
        .presentationDetents([.medium, .large])
        .task {
            presented = true
            await refresh()
            if presented, let status, status.system, status.systemReady, let port = status.systemPort, forward == nil {
                await startTunnel(port: port)
            }
        }
        .task(id: scenePhase == .active ? forward?.id : nil) {
            guard scenePhase == .active, let id = forward?.id else { return }
            while !Task.isCancelled {
                if let list = try? await WorkspaceAPI.listPortForwards(),
                   forward?.id == id, !list.contains(where: { $0.id == id }) {
                    forward = nil
                    return
                }
                try? await Task.sleep(for: .seconds(5))
            }
        }
        .onDisappear {
            presented = false
            if let id = forward?.id {
                Task { try? await WorkspaceAPI.stopPortForward(id: id) }
            }
        }
    }

    @ViewBuilder
    private func statusCard(icon: String, title: String, detail: String) -> some View {
        VStack(spacing: 10) {
            Image(systemName: icon)
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(title)
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(detail)
                .font(.system(size: 13.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
        }
        .padding(.horizontal, 8)
    }

    @MainActor
    private func refresh() async {
        isLoading = true
        error = nil
        do {
            async let list = WorkspaceAPI.listPortForwards()
            let fetched = try await WorkspaceAPI.desktopStatus(device: device.id)
            status = fetched
            let forwards = (try? await list) ?? []
            forward = forwards.first { $0.nodeId == device.id && $0.system == true && $0.remotePort == fetched.systemPort }
        } catch let err {
            error = err.localizedDescription
        }
        isLoading = false
    }

    @MainActor
    private func startTunnel(port: Int) async {
        isBusy = true
        error = nil
        do {
            let opened = try await WorkspaceAPI.startSystemForward(device: device.id, port: port)
            if !presented {
                try? await WorkspaceAPI.stopPortForward(id: opened.id)
            } else {
                forward = opened
                Haptics.light()
            }
        } catch let err {
            error = err.localizedDescription
        }
        isBusy = false
    }

    @MainActor
    private func stopTunnel() async {
        guard let current = forward else { return }
        isBusy = true
        try? await WorkspaceAPI.stopPortForward(id: current.id)
        forward = nil
        isBusy = false
    }
}
