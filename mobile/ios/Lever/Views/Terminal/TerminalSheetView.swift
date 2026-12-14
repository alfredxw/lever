import SwiftTerm
import SwiftUI

struct TerminalSheetView: View {
    let device, agent: String
    let session: String?
    var onSendToChat: ((MessageReference) -> Void)? = nil
    @State private var client = RemoteTerminalClient()
    @State private var bootstrapped = false
    @State private var attempt = 0
    @State private var capturingSnapshot = false
    @State private var snapshotNotice: String?
    @State private var presentedWebURL: PresentedWebURL?
    @Environment(\.dismiss) private var dismiss
    @Environment(\.scenePhase) private var scene

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                HStack(spacing: 8) {
                    Text(scene == .background ? L("后台保活中", "Kept alive in background") : client.status)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    if client.connected && client.activeViewerCount > 1 {
                        Text(L("· \(client.activeViewerCount) 端共享", "· \(client.activeViewerCount) viewers"))
                            .font(.caption2)
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                    if client.connected {
                        Button(client.mode == .observe ? L("接管控制", "Take control") : L("切为只看", "View only")) {
                            client.setMode(client.mode == .observe ? .control : .observe)
                        }
                        .font(.caption)
                    }
                    if client.finished {
                        Button(client.canRestartFresh ? L("新建终端", "New Terminal") : L("重新连接", "Reconnect")) {
                            if client.canRestartFresh {
                                client.startNewTerminal()
                            }
                            attempt += 1
                        }
                        .font(.caption)
                    }
                }.padding(.horizontal).padding(.vertical, 6)
                SwiftTermView(client: client, onOpenURL: { url in
                    if let web = PresentedWebURL(url: url) {
                        presentedWebURL = web
                    } else if ["mailto", "tel"].contains(url.scheme?.lowercased() ?? "") {
                        UIApplication.shared.open(url)
                    }
                })
            }
            .navigationTitle(L("远程终端", "Terminal")).navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                }
                ToolbarItem(placement: .primaryAction) {
                    if let onSendToChat {
                        Button {
                            Haptics.light()
                            captureAndSend(onSendToChat)
                        } label: {
                            if capturingSnapshot {
                                ProgressView()
                                    .controlSize(.small)
                            } else {
                                Image(systemName: "text.badge.plus")
                            }
                        }
                        .disabled(capturingSnapshot)
                        .accessibilityLabel(L("发送输出到对话", "Send output to chat"))
                    }
                }
                ToolbarItem(placement: .primaryAction) {
                    Menu {
                        Button {
                            client.startNewTerminal()
                            attempt += 1
                        } label: {
                            Label(L("新建终端", "New Terminal"), systemImage: "plus")
                        }
                        Button {
                            Task { _ = await client.refreshTerminals(device: device, agent: agent, session: session) }
                        } label: {
                            Label(L("刷新活跃终端", "Refresh Active Terminals"), systemImage: "arrow.clockwise")
                        }
                        if !client.terminals.isEmpty {
                            Section(L("活跃终端", "Active Terminals")) {
                                ForEach(client.terminals) { item in
                                    Button {
                                        client.selectTerminal(item.id, observe: item.viewerCount > 0 && item.id != client.terminalId)
                                        attempt += 1
                                    } label: {
                                        let prefix = item.id == client.terminalId ? "● " : ""
                                        Text("\(prefix)\(String(item.id.prefix(8))) (\(item.cols)×\(item.rows))")
                                    }
                                }
                            }
                        }
                        Divider()
                        Button(role: .destructive) {
                            let targetId = client.terminalId
                            Task {
                                await client.terminateTerminal(device: device, agent: agent, session: session, id: targetId)
                                dismiss()
                            }
                        } label: {
                            Label(L("结束当前终端进程", "Terminate Current Shell"), systemImage: "trash")
                        }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                    }
                }
            }
            .task {
                if !bootstrapped {
                    await client.bootstrap(device: device, agent: agent, session: session)
                    bootstrapped = true
                }
            }
            .task(id: Connection(bootstrapped: bootstrapped, terminalId: client.terminalId, attempt: attempt, background: scene == .background)) {
                guard bootstrapped, scene != .background else { return }
                await client.connect(device: device, agent: agent, session: session)
            }
            .onChange(of: client.connected) { _, isConnected in
                if isConnected {
                    Task { _ = await client.refreshTerminals(device: device, agent: agent, session: session) }
                }
            }
            .alert(L("终端输出", "Terminal Output"), isPresented: Binding(get: { snapshotNotice != nil }, set: { if !$0 { snapshotNotice = nil } })) {
                Button(L("好", "OK")) {}
            } message: {
                Text(snapshotNotice ?? "")
            }
        }
        .inAppWebSheet(url: $presentedWebURL)
    }

    private func captureAndSend(_ deliver: @escaping (MessageReference) -> Void) {
        if let selected = client.selectedText() {
            let cwd = client.terminals.first(where: { $0.id == client.terminalId })?.cwd
            if let ref = client.buildTerminalReference(text: selected, cwd: cwd) {
                deliver(ref)
                dismiss()
                return
            }
        }
        guard !capturingSnapshot else { return }
        capturingSnapshot = true
        Task {
            defer { capturingSnapshot = false }
            do {
                let snap = try await client.fetchSnapshot(device: device, agent: agent, session: session, lines: 80)
                if snap.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    snapshotNotice = snap.altScreen == true
                        ? L("当前处于全屏交互界面，请先划选需要的文本再发送", "Terminal is in full-screen mode. Select the lines you want to send.")
                        : L("当前终端暂无可发送的输出", "No terminal output to send yet.")
                    return
                }
                if let ref = client.buildTerminalReference(from: snap) {
                    deliver(ref)
                    dismiss()
                }
            } catch {
                snapshotNotice = error.localizedDescription
            }
        }
    }
    private struct Connection: Hashable {
        let bootstrapped: Bool
        let terminalId: String
        let attempt: Int
        let background: Bool
    }
}

private struct SwiftTermView: UIViewRepresentable {
    let client: RemoteTerminalClient
    let onOpenURL: (URL) -> Void
    @Environment(\.colorScheme) private var colors
    func makeCoordinator() -> Coordinator { Coordinator(client, onOpenURL: onOpenURL) }

    func makeUIView(context: Context) -> TerminalView {
        let view = TerminalView(frame: .zero)
        let saved = UserDefaults.standard.double(forKey: "lever.terminal.font")
        view.font = .monospacedSystemFont(ofSize: saved > 0 ? min(18, max(10, saved)) : 13, weight: .regular)
        view.terminalDelegate = context.coordinator
        client.view = view
        context.coordinator.configure(view)
        return view
    }

    func updateUIView(_ view: TerminalView, context: Context) {
        context.coordinator.onOpenURL = onOpenURL
        guard context.coordinator.colorScheme != colors else { return }
        context.coordinator.colorScheme = colors
        let traits = UITraitCollection(userInterfaceStyle: colors == .dark ? .dark : .light)
        view.nativeForegroundColor = UIColor.label.resolvedColor(with: traits)
        view.nativeBackgroundColor = UIColor.systemBackground.resolvedColor(with: traits)
        let palette: [UInt32] = colors == .dark
            ? [0x202024,0xcc7979,0x83b693,0xc1a673,0x8ca8c8,0xb59ac6,0x81b7bc,0xc4c4c8,
               0x787880,0xe69b9b,0xa0cba9,0xd9c292,0xa9c2df,0xcdb5df,0xa0cfd2,0xf0f0f2]
            : [0x202024,0x974646,0x396945,0x795b26,0x425e85,0x725480,0x386b70,0xc9c9ce,
               0x66666e,0xa65050,0x47794e,0x866429,0x4c7095,0x84638d,0x467e82,0xf5f5f6]
        view.installColors(palette.map {
            SwiftTerm.Color(red8: UInt16(($0 >> 16) & 255), green8: UInt16(($0 >> 8) & 255), blue8: UInt16($0 & 255))
        })
    }

    @MainActor final class Coordinator: NSObject, TerminalViewDelegate {
        let client: RemoteTerminalClient
        var onOpenURL: (URL) -> Void
        var colorScheme: ColorScheme?
        weak var controlButton: UIButton?
        @objc private func resetControl() { controlButton?.isSelected = false }
        init(_ client: RemoteTerminalClient, onOpenURL: @escaping (URL) -> Void) {
            self.client = client
            self.onOpenURL = onOpenURL
        }
        func configure(_ view: TerminalView) {
            let bar = UIStackView()
            bar.frame.size.height = 42
            bar.backgroundColor = .secondarySystemBackground
            bar.distribution = .fillEqually
            enum KeyAction { case input(String), ctrl, paste, dismiss }
            let keys: [(String, KeyAction)] = [
                ("Esc", .input("\u{1b}")),
                ("Tab", .input("\t")),
                ("Ctrl", .ctrl),
                ("←", .input("\u{1b}[D")),
                ("↓", .input("\u{1b}[B")),
                ("↑", .input("\u{1b}[A")),
                ("→", .input("\u{1b}[C")),
                (L("粘贴", "Paste"), .paste),
                (L("收起", "Hide"), .dismiss),
            ]
            for (title, action) in keys {
                let button = UIButton(type: .system)
                button.setTitle(title, for: .normal)
                button.tintColor = .label
                button.addAction(UIAction { [weak self, weak view, weak button] _ in
                    guard let self, let view else { return }
                    switch action {
                    case .ctrl: view.controlModifier.toggle(); button?.isSelected = view.controlModifier
                    case .paste: view.paste(nil)
                    case .dismiss: _ = view.resignFirstResponder()
                    case .input(let value): self.client.input(Data(value.utf8))
                    }
                }, for: .touchUpInside)
                if case .ctrl = action {
                    controlButton = button
                    NotificationCenter.default.addObserver(self, selector: #selector(resetControl), name: .terminalViewControlModifierReset, object: view)
                }
                bar.addArrangedSubview(button)
            }
            view.inputAccessoryView = bar
            view.addGestureRecognizer(UIPinchGestureRecognizer(target: self, action: #selector(pinch(_:))))
        }

        @objc private func pinch(_ gesture: UIPinchGestureRecognizer) {
            guard let view = gesture.view as? TerminalView else { return }
            let size = min(18, max(10, view.font.pointSize * gesture.scale))
            gesture.scale = 1
            if abs(size - view.font.pointSize) > 0.01 {
                view.font = .monospacedSystemFont(ofSize: size, weight: .regular)
            }
            if gesture.state == .ended { UserDefaults.standard.set(size, forKey: "lever.terminal.font") }
        }

        func sizeChanged(source: TerminalView, newCols: Int, newRows: Int) { client.resize(cols: newCols, rows: newRows) }
        func send(source: TerminalView, data: ArraySlice<UInt8>) { client.input(Data(data)) }
        func setTerminalTitle(source: TerminalView, title: String) {}
        func hostCurrentDirectoryUpdate(source: TerminalView, directory: String?) {}
        func scrolled(source: TerminalView, position: Double) {}
        func requestOpenLink(source: TerminalView, request: TerminalLinkRequest) {
            if let url = URL(string: request.link) {
                onOpenURL(url)
            }
        }
        func bell(source: TerminalView) {}
        func clipboardCopy(source: TerminalView, content: Data) {}
        func clipboardRead(source: TerminalView) -> Data? { nil }
        func iTermContent(source: TerminalView, content: ArraySlice<UInt8>) {}
        func rangeChanged(source: TerminalView, startY: Int, endY: Int) {}
    }
}
