import AVFoundation
import SwiftUI
import UIKit

struct PairingView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore
    @State private var inputMode: InputMode = .link
    @State private var linkText = ""
    @State private var addressText = ""
    @State private var codeText = ""
    @State private var showScanner = false
    @State private var showCloudRelay = false
    @State private var showManualEntry = false
    @State private var pendingWebQRLink: String?
    @State private var pendingWebQRName: String = ""
    @State private var pendingWebQRIsWeb: Bool = true
    @State private var webQRBanner: String?

    private enum InputMode: String, CaseIterable, Identifiable {
        case link
        case manual
        var id: String { rawValue }
        var label: String {
            switch self {
            case .link: return L("配对链接", "Pairing Link")
            case .manual: return L("地址与配对码", "Address & Code")
            }
        }
    }

    private var effectivePairLink: String {
        switch inputMode {
        case .link:
            return linkText.trimmingCharacters(in: .whitespacesAndNewlines)
        case .manual:
            let addr = addressText.trimmingCharacters(in: .whitespacesAndNewlines)
            let code = codeText.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !addr.isEmpty, !code.isEmpty else { return "" }
            var comps = URLComponents()
            comps.scheme = "leverdevice"
            comps.host = "pair"
            comps.queryItems = [
                URLQueryItem(name: "addr", value: addr),
                URLQueryItem(name: "code", value: code),
            ]
            return comps.string ?? ""
        }
    }

    var body: some View {
        NavigationStack {
            ZStack {
                LeverTheme.canvas.ignoresSafeArea()
                ScrollView {
                    VStack(spacing: 26) {
                        Spacer(minLength: 28)

                        VStack(spacing: 12) {
                            LeverBrandMark(size: 68)
                            Text("Lever")
                                .font(.system(size: 28, weight: .bold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("登录 Lever Cloud 跨网直连你的电脑，或局域网扫码配对", "Sign in to Lever Cloud for cross-network access, or pair on your local network"))
                                .font(.system(size: 14))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .multilineTextAlignment(.center)
                                .padding(.horizontal, 12)
                        }

                        VStack(spacing: 12) {
                            Button {
                                Haptics.light()
                                showCloudRelay = true
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "icloud.fill")
                                        .font(.system(size: 18, weight: .semibold))
                                    Text(L("登录 Lever Cloud", "Sign in to Lever Cloud"))
                                        .font(.system(size: 16, weight: .semibold))
                                }
                                .frame(maxWidth: .infinity)
                                .frame(height: 50)
                                .background(LeverTheme.inkPrimary)
                                .foregroundStyle(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                            }
                            .buttonStyle(.plain)

                            Button {
                                Haptics.light()
                                showScanner = true
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "qrcode.viewfinder")
                                        .font(.system(size: 17, weight: .semibold))
                                    Text(L("扫码配对电脑或加入账号", "Scan Computer or Invite QR"))
                                        .font(.system(size: 15, weight: .semibold))
                                }
                                .frame(maxWidth: .infinity)
                                .frame(height: 46)
                                .background(LeverTheme.surfacePill)
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .clipShape(RoundedRectangle(cornerRadius: 13, style: .continuous))
                            }
                            .buttonStyle(.plain)

                            Text(L("支持 Lever Cloud 跨网自动发现与加密推送、自部署独立盲中继（lever-relay）及局域网直连", "Supports Lever Cloud cross-network discovery & push, self-hosted blind relay, and LAN direct pairing"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .multilineTextAlignment(.center)
                                .padding(.horizontal, 4)
                                .padding(.top, 2)

                            if let msg = webQRBanner, !msg.isEmpty {
                                Text(msg)
                                    .font(.system(size: 13))
                                    .foregroundStyle(LeverTheme.runningEmerald)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .padding(12)
                                    .background(LeverTheme.runningEmerald.opacity(0.10))
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }

                            if let err = store.errorMessage, !err.isEmpty {
                                Text(err)
                                    .font(.system(size: 13))
                                    .foregroundStyle(LeverTheme.unreadRed)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .padding(12)
                                    .background(LeverTheme.unreadRed.opacity(0.10))
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                            }
                        }
                        .padding(18)
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 20, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 20, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )

                        VStack(spacing: 0) {
                            Button {
                                Haptics.light()
                                withAnimation(.snappy(duration: 0.22)) {
                                    showManualEntry.toggle()
                                }
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "keyboard")
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(L("手动输入配对链接或局域网地址", "Enter Pairing Link or LAN Address"))
                                            .font(.system(size: 14.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        Text(L("粘贴配对链接，或填写局域网电脑 IP:端口 与配对码", "Paste a pairing link, or enter your computer's LAN IP:Port and code"))
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                    Spacer()
                                    Image(systemName: showManualEntry ? "chevron.up" : "chevron.down")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 16)
                                .padding(.vertical, 13)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)

                            if showManualEntry {
                                Rectangle()
                                    .fill(LeverTheme.hairline)
                                    .frame(height: 0.5)
                                    .padding(.horizontal, 16)

                                VStack(spacing: 12) {
                                    Picker(L("输入方式", "Input method"), selection: $inputMode) {
                                        ForEach(InputMode.allCases) { mode in
                                            Text(mode.label).tag(mode)
                                        }
                                    }
                                    .pickerStyle(.segmented)

                                    VStack(alignment: .leading, spacing: 8) {
                                        if inputMode == .link {
                                            HStack {
                                                TextField("leverdevice://pair?...", text: $linkText)
                                                    .textInputAutocapitalization(.never)
                                                    .autocorrectionDisabled()
                                                    .font(.system(size: 14, design: .monospaced))
                                                    .foregroundStyle(LeverTheme.inkPrimary)

                                                if linkText.isEmpty {
                                                    Button(L("粘贴", "Paste")) {
                                                        if let pasted = UIPasteboard.general.string {
                                                            linkText = pasted.trimmingCharacters(in: .whitespacesAndNewlines)
                                                            Haptics.light()
                                                        }
                                                    }
                                                    .font(.system(size: 13, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                } else {
                                                    Button {
                                                        linkText = ""
                                                    } label: {
                                                        Image(systemName: "xmark.circle.fill")
                                                            .foregroundStyle(LeverTheme.inkTertiary)
                                                    }
                                                }
                                            }
                                            .padding(.horizontal, 14)
                                            .frame(height: 46)
                                            .background(LeverTheme.surfaceInset)
                                            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                        } else {
                                            TextField(L("电脑局域网 IP:端口（如 192.0.2.10:4779）", "Computer LAN IP:Port (e.g. 192.0.2.10:4779)"), text: $addressText)
                                                .textInputAutocapitalization(.never)
                                                .autocorrectionDisabled()
                                                .keyboardType(.URL)
                                                .font(.system(size: 14, design: .monospaced))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .padding(.horizontal, 14)
                                                .frame(height: 46)
                                                .background(LeverTheme.surfaceInset)
                                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))

                                            TextField(L("配对码（如 ABCDE-123456）", "Pairing code (e.g. ABCDE-123456)"), text: $codeText)
                                                .textInputAutocapitalization(.characters)
                                                .autocorrectionDisabled()
                                                .font(.system(size: 14, design: .monospaced))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .padding(.horizontal, 14)
                                                .frame(height: 46)
                                                .background(LeverTheme.surfaceInset)
                                                .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                        }

                                        Button {
                                            let resolved = effectivePairLink
                                            if let parsed = Self.parseWebQR(from: resolved) {
                                                pendingWebQRLink = resolved
                                                pendingWebQRName = parsed.name
                                                pendingWebQRIsWeb = parsed.isWeb
                                            } else {
                                                Task { await store.pair(link: resolved) }
                                            }
                                        } label: {
                                            HStack(spacing: 8) {
                                                if store.isPairing {
                                                    ProgressView()
                                                        .tint(LeverTheme.inkPrimary)
                                                }
                                                Text(store.isPairing ? L("正在建立加密连接…", "Establishing encrypted connection…") : L("连接并配对", "Connect & Pair"))
                                                    .font(.system(size: 15, weight: .semibold))
                                            }
                                            .frame(maxWidth: .infinity)
                                            .frame(height: 46)
                                            .background(LeverTheme.surfacePill)
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(store.isPairing || effectivePairLink.isEmpty)
                                        .opacity(effectivePairLink.isEmpty ? 0.55 : 1)
                                    }
                                }
                                .padding(16)
                            }
                        }
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 16, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )

                        VStack(alignment: .leading, spacing: 8) {
                            Label(L("端到端加密 · 优先局域网直连，跨网自动走盲中继", "End-to-end encrypted · LAN direct with automatic blind relay"), systemImage: "lock.shield")
                            Label(L("桌面端「设置 → 远程与设备」登录同一账号或获取配对二维码", "Sign in or show a pairing QR code in Lever Desktop: Settings → Remote & Devices"), systemImage: "laptopcomputer")
                        }
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 6)

                        if !store.isPaired {
                            Button {
                                Haptics.light()
                                Task { await store.pair(link: LeverStore.demoPairLink) }
                            } label: {
                                HStack(spacing: 10) {
                                    Image(systemName: "play.circle")
                                        .font(.system(size: 16, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(L("体验演示模式 (Demo)", "Try Demo Mode"))
                                            .font(.system(size: 14.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        Text(L("无需连接电脑，预览对话、审批、工作与自动化", "Preview chats, approvals, tasks, and automations without pairing"))
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                    Spacer()
                                    Image(systemName: "chevron.right")
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 16)
                                .padding(.vertical, 13)
                                .background(LeverTheme.surface)
                                .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
                                .overlay(
                                    RoundedRectangle(cornerRadius: 16, style: .continuous)
                                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                                )
                            }
                            .buttonStyle(.plain)
                            .disabled(store.isPairing)
                        }
                    }
                    .padding(.horizontal, 20)
                    .padding(.bottom, 32)
                }
            }
            .onAppear {
                store.errorMessage = nil
            }
            .sheet(isPresented: $showScanner) {
                QRScannerSheet(
                    validator: { raw in
                        LeverBridge.shared.isValidPairLink(raw) || Self.parseWebQR(from: raw) != nil
                    }
                ) { scanned in
                    showScanner = false
                    inputMode = .link
                    linkText = scanned
                    if let parsed = Self.parseWebQR(from: scanned) {
                        pendingWebQRLink = scanned
                        pendingWebQRName = parsed.name
                        pendingWebQRIsWeb = parsed.isWeb
                    } else {
                        Task { await store.pair(link: scanned) }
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
                            Task { await approveScannedWebQR(link: link, name: name, isWeb: true, persistent: false) }
                        }
                    }
                    Button(L("长期登录（本人电脑）", "Keep Signed In (My Computer)")) {
                        if let link = pendingWebQRLink {
                            let name = pendingWebQRName
                            pendingWebQRLink = nil
                            Task { await approveScannedWebQR(link: link, name: name, isWeb: true, persistent: true) }
                        }
                    }
                } else {
                    Button(L("批准并背书", "Approve & Endorse")) {
                        if let link = pendingWebQRLink {
                            let name = pendingWebQRName
                            pendingWebQRLink = nil
                            Task { await approveScannedWebQR(link: link, name: name, isWeb: false, persistent: true) }
                        }
                    }
                }
                Button(L("取消", "Cancel"), role: .cancel) { pendingWebQRLink = nil }
            } message: {
                Text(
                    pendingWebQRIsWeb
                        ? L(
                            "为「\(pendingWebQRName)」选择登录期限：借用或公共电脑请选「临时登录（7 天）」；本人常用电脑可选「长期登录」，随时可撤销。",
                            "Choose access duration for \"\(pendingWebQRName)\": Temporary (7 days) for shared computers, or Keep Signed In for your own computer."
                        )
                        : L(
                            "将允许「\(pendingWebQRName)」登录你的 Lever Cloud 账号并自动签发端到端背书。",
                            "Signs \"\(pendingWebQRName)\" into your Lever Cloud account with E2EE endorsement."
                        )
                )
            }
            .sheet(isPresented: $showCloudRelay) {
                NavigationStack {
                    CloudRelaySettingsView(store: store, dismissOnPair: true)
                        .toolbar {
                            ToolbarItem(placement: .cancellationAction) {
                                Button(L("完成", "Done")) { showCloudRelay = false }
                            }
                        }
                }
            }
            .onChange(of: store.isPairing) { wasPairing, pairing in
                if wasPairing && !pairing && store.isPaired && store.errorMessage == nil { dismiss() }
            }
            .onChange(of: store.isDemoMode) { wasDemo, demo in
                if wasDemo && !demo && store.isPaired { dismiss() }
            }
            .onChange(of: store.pendingPairLink, initial: true) { _, newValue in
                if let newValue, !newValue.isEmpty {
                    linkText = newValue
                    inputMode = .link
                    showManualEntry = true
                }
            }
            .toolbar {
                if store.isPaired {
                    ToolbarItem(placement: .cancellationAction) {
                        Button(L("关闭", "Close")) { dismiss() }
                    }
                }
            }
        }
    }

    private struct WebQRApproveBody: Encodable {
        let qrLink: String
        let persistent: Bool
    }

    @MainActor
    private func approveScannedWebQR(link: String, name: String, isWeb: Bool, persistent: Bool) async {
        do {
            try await LeverBridge.shared.requestVoid(
                "POST",
                path: "/native/cloud/web-qr/approve",
                body: WebQRApproveBody(qrLink: link, persistent: persistent)
            )
            Haptics.success()
            store.errorMessage = nil
            if isWeb {
                webQRBanner = persistent
                    ? L("已批准「\(name)」长期登录", "Approved \"\(name)\" (persistent)")
                    : L("已批准「\(name)」临时登录（7 天自动过期）", "Approved \"\(name)\" (7 days)")
            } else {
                webQRBanner = L("已批准「\(name)」登录并完成端到端背书", "Approved & endorsed \"\(name)\"")
            }
        } catch {
            store.errorMessage = error.localizedDescription
        }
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
}

struct QRScannerSheet: View {
    @Environment(\.dismiss) private var dismiss
    var title: String = L("扫码配对", "Scan QR Code")
    var hint: String = L("对准电脑端 Lever 显示的配对或设备邀请二维码", "Align the pairing or device invite QR code from Lever Desktop")
    var unavailableHint: String = L("请返回上一页直接粘贴电脑端生成的配对链接", "Go back and paste the pairing link from Lever Desktop")
    var validator: ((String) -> Bool)? = nil
    let onScanned: (String) -> Void
    @State private var cameraUnavailable = false

    var body: some View {
        NavigationStack {
            ZStack {
                Color.black.ignoresSafeArea()
                if cameraUnavailable {
                    VStack(spacing: 12) {
                        Image(systemName: "camera.fill")
                            .font(.system(size: 36))
                            .foregroundStyle(.white.opacity(0.7))
                        Text(L("当前设备无法启用相机", "Camera unavailable on this device"))
                            .font(.system(size: 16, weight: .semibold))
                            .foregroundStyle(.white)
                        Text(unavailableHint)
                            .font(.system(size: 13))
                            .foregroundStyle(.white.opacity(0.65))
                    }
                    .padding(24)
                } else {
                    QRScannerRepresentable(
                        validator: validator,
                        onScanned: onScanned,
                        onUnavailable: { cameraUnavailable = true }
                    )
                    .ignoresSafeArea()

                    VStack {
                        Spacer()
                        RoundedRectangle(cornerRadius: 22, style: .continuous)
                            .strokeBorder(.white.opacity(0.88), lineWidth: 2)
                            .frame(width: 248, height: 248)
                            .background(Color.clear)
                        Spacer()
                        Text(hint)
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(.white)
                            .padding(.horizontal, 16)
                            .padding(.vertical, 9)
                            .background(.black.opacity(0.55))
                            .clipShape(Capsule())
                            .padding(.bottom, 42)
                    }
                }
            }
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(.white)
                }
            }
        }
    }
}

private struct QRScannerRepresentable: UIViewControllerRepresentable {
    let validator: ((String) -> Bool)?
    let onScanned: (String) -> Void
    let onUnavailable: () -> Void

    func makeUIViewController(context: Context) -> QRScannerController {
        let vc = QRScannerController()
        vc.validator = validator
        vc.onScanned = onScanned
        vc.onUnavailable = onUnavailable
        return vc
    }

    func updateUIViewController(_ uiViewController: QRScannerController, context: Context) {}
}

private final class QRScannerController: UIViewController, AVCaptureMetadataOutputObjectsDelegate {
    var validator: ((String) -> Bool)?
    var onScanned: ((String) -> Void)?
    var onUnavailable: (() -> Void)?

    private let session = AVCaptureSession()
    private var previewLayer: AVCaptureVideoPreviewLayer?
    private var didScan = false

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black

        guard let device = AVCaptureDevice.default(for: .video),
              let input = try? AVCaptureDeviceInput(device: device),
              session.canAddInput(input) else {
            DispatchQueue.main.async { self.onUnavailable?() }
            return
        }
        session.addInput(input)

        let output = AVCaptureMetadataOutput()
        guard session.canAddOutput(output) else {
            DispatchQueue.main.async { self.onUnavailable?() }
            return
        }
        session.addOutput(output)
        output.setMetadataObjectsDelegate(self, queue: .main)
        output.metadataObjectTypes = [.qr]

        let preview = AVCaptureVideoPreviewLayer(session: session)
        preview.videoGravity = .resizeAspectFill
        preview.frame = view.bounds
        view.layer.addSublayer(preview)
        previewLayer = preview

        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            self?.session.startRunning()
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        previewLayer?.frame = view.bounds
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        if session.isRunning {
            DispatchQueue.global(qos: .userInitiated).async { [weak self] in
                self?.session.stopRunning()
            }
        }
    }

    func metadataOutput(
        _ output: AVCaptureMetadataOutput,
        didOutput metadataObjects: [AVMetadataObject],
        from connection: AVCaptureConnection
    ) {
        guard !didScan,
              let obj = metadataObjects.first as? AVMetadataMachineReadableCodeObject,
              let raw = obj.stringValue else { return }
        let accepted = validator?(raw) ?? LeverBridge.shared.isValidPairLink(raw)
        guard accepted else { return }
        didScan = true
        Haptics.success()
        session.stopRunning()
        onScanned?(raw)
    }
}
