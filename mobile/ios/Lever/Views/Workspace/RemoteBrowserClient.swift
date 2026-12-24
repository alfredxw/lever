import Foundation
import Observation
import UIKit

enum RemoteBrowserControlMode: String, Equatable, Hashable {
    case control
    case observe
}

@MainActor
@Observable
final class RemoteBrowserClient {
    var connected = false
    var connecting = true
    var backend = ""
    var sessionName = ""
    var tabs: [RemoteBrowserTabInfo] = []
    var activeTabId = ""
    var currentURL = ""
    var currentTitle = ""
    var viewportSize = CGSize(width: 1280, height: 800)
    var currentImage: UIImage?
    var mode: RemoteBrowserControlMode = .control
    var agentBusy = false
    var errorMessage: String?
    var recovery: [String] = []
    var statusText = L("正在连接电脑浏览器…", "Connecting to computer browser…")

    @ObservationIgnored private var socket: URLSessionWebSocketTask?
    @ObservationIgnored private var output: AsyncStream<URLSessionWebSocketTask.Message>.Continuation?
    @ObservationIgnored private var loopbackHost: String?

    private struct StreamRequest: Encodable {
        let node: String
        let sessionId: String
        let tabId: String
        let ensure: Bool
    }

    private struct ViewportDTO: Decodable {
        let width: Int
        let height: Int
    }

    private struct ControlMessage: Decodable {
        let type: String
        let backend: String?
        let sessionName: String?
        let tabs: [RemoteBrowserTabInfo]?
        let activeTabId: String?
        let viewport: ViewportDTO?
        let agentBusy: Bool?
        let code: String?
        let message: String?
        let recovery: [String]?
    }

    func connect(device: String, sessionId: String?, tabId: String? = nil) async {
        connected = false
        connecting = true
        errorMessage = nil
        recovery = []
        statusText = L("正在连接电脑浏览器…", "Connecting to computer browser…")

        let req = StreamRequest(
            node: device,
            sessionId: sessionId ?? "",
            tabId: tabId ?? "",
            ensure: true
        )

        do {
            let location: String = try await LeverBridge.shared.request(
                "POST",
                path: "/native/browser/stream",
                body: req
            )
            guard let url = URL(string: location),
                  url.scheme == "ws",
                  url.host == "127.0.0.1",
                  let port = url.port else {
                throw LeverCoreError.invalidResponse
            }
            let hostAddr = "127.0.0.1:\(port)"
            loopbackHost = hostAddr
            defer {
                if loopbackHost == hostAddr { loopbackHost = nil }
                Task {
                    try? await LeverBridge.shared.requestVoid(
                        "POST",
                        path: "/native/browser/stream/close",
                        body: ["host": hostAddr]
                    )
                }
            }

            try Task.checkCancellation()
            let ws = URLSession.shared.webSocketTask(with: url)
            let (stream, continuation) = AsyncStream<URLSessionWebSocketTask.Message>.makeStream(
                bufferingPolicy: .bufferingOldest(64)
            )
            socket = ws
            output = continuation
            ws.resume()

            let writer = Task {
                do {
                    for await frame in stream {
                        try await ws.send(frame)
                    }
                } catch {
                    ws.cancel(with: .goingAway, reason: nil)
                }
            }

            defer {
                continuation.finish()
                writer.cancel()
                ws.cancel(with: .goingAway, reason: nil)
                if socket === ws {
                    socket = nil
                    output = nil
                    connected = false
                    connecting = false
                }
            }

            try await withTaskCancellationHandler {
                while !Task.isCancelled {
                    let message = try await ws.receive()
                    switch message {
                    case .data(let data):
                        handleBinaryFrame(data)
                    case .string(let text):
                        handleControlText(text)
                    @unknown default:
                        continue
                    }
                }
            } onCancel: {
                ws.cancel(with: .goingAway, reason: nil)
            }
        } catch {
            if Task.isCancelled { return }
            connecting = false
            connected = false
            if errorMessage == nil {
                errorMessage = error.localizedDescription
            }
            if recovery.isEmpty {
                recovery = ["retry", "open_desktop"]
            }
        }
    }

    func disconnect() {
        output?.finish()
        output = nil
        socket?.cancel(with: .goingAway, reason: nil)
        socket = nil
        if let host = loopbackHost {
            loopbackHost = nil
            Task {
                try? await LeverBridge.shared.requestVoid(
                    "POST",
                    path: "/native/browser/stream/close",
                    body: ["host": host]
                )
            }
        }
        connected = false
        connecting = false
    }

    private func handleBinaryFrame(_ data: Data) {
        // Binary header: [1B version=1][2B width BE][2B height BE][4B seq BE][JPEG bytes]
        guard data.count > 9, data[data.startIndex] == 0x01 else { return }
        let b1 = data.startIndex
        let width = Int(UInt16(data[b1 + 1]) << 8 | UInt16(data[b1 + 2]))
        let height = Int(UInt16(data[b1 + 3]) << 8 | UInt16(data[b1 + 4]))
        let seq = UInt32(data[b1 + 5]) << 24
            | UInt32(data[b1 + 6]) << 16
            | UInt32(data[b1 + 7]) << 8
            | UInt32(data[b1 + 8])
        let jpeg = data.subdata(in: (b1 + 9)..<data.endIndex)
        if width > 0 && height > 0 {
            viewportSize = CGSize(width: width, height: height)
        }
        if let image = UIImage(data: jpeg) {
            currentImage = image
            if !connected {
                connected = true
                connecting = false
            }
        }
        sendJSON(["type": "ack", "seq": seq])
    }

    private func handleControlText(_ text: String) {
        guard let msg = try? JSONDecoder().decode(ControlMessage.self, from: Data(text.utf8)) else {
            return
        }
        switch msg.type {
        case "ready":
            connected = true
            connecting = false
            errorMessage = nil
            recovery = []
            if let b = msg.backend { backend = b }
            if let s = msg.sessionName { sessionName = s }
            if let vp = msg.viewport, vp.width > 0, vp.height > 0 {
                viewportSize = CGSize(width: vp.width, height: vp.height)
            }
            if let busy = msg.agentBusy { agentBusy = busy }
            if let nextTabs = msg.tabs {
                applyTabs(nextTabs, activeId: msg.activeTabId)
            }
            statusText = L("已连接", "Connected")
        case "tabs":
            if let nextTabs = msg.tabs {
                applyTabs(nextTabs, activeId: msg.activeTabId)
            }
        case "state":
            if let busy = msg.agentBusy { agentBusy = busy }
        case "error":
            connecting = false
            errorMessage = msg.message ?? L("浏览器连接失败", "Browser connection failed")
            if let rec = msg.recovery, !rec.isEmpty {
                recovery = rec
            } else if recovery.isEmpty {
                recovery = ["retry", "open_desktop"]
            }
        default:
            break
        }
    }

    private func applyTabs(_ nextTabs: [RemoteBrowserTabInfo], activeId: String?) {
        tabs = nextTabs
        let resolvedId = activeId ?? nextTabs.first(where: { $0.active })?.id ?? nextTabs.first?.id ?? ""
        activeTabId = resolvedId
        if let active = nextTabs.first(where: { $0.id == resolvedId }) ?? nextTabs.first {
            currentURL = active.url
            currentTitle = active.title.isEmpty ? active.url : active.title
        }
    }

    // MARK: - Remote Actions

    func setMode(_ next: RemoteBrowserControlMode) {
        mode = next
        sendJSON(["type": "mode", "mode": next.rawValue])
    }

    func click(x: Double, y: Double, button: String = "left") {
        guard connected, mode == .control else { return }
        sendJSON(["type": "mouse", "action": "click", "x": x, "y": y, "button": button, "clickCount": 1])
    }

    func doubleClick(x: Double, y: Double) {
        guard connected, mode == .control else { return }
        sendJSON(["type": "mouse", "action": "dblclick", "x": x, "y": y, "button": "left"])
    }

    func scroll(x: Double, y: Double, deltaX: Double, deltaY: Double) {
        guard connected, mode == .control else { return }
        sendJSON(["type": "wheel", "x": x, "y": y, "deltaX": deltaX, "deltaY": deltaY])
    }

    func insertText(_ text: String) {
        guard connected, mode == .control, !text.isEmpty else { return }
        sendJSON(["type": "insertText", "text": text])
    }

    func pressKey(_ key: String, modifiers: [String] = []) {
        guard connected, mode == .control, !key.isEmpty else { return }
        var payload: [String: Any] = ["type": "key", "key": key]
        if !modifiers.isEmpty {
            payload["modifiers"] = modifiers
        }
        sendJSON(payload)
    }

    func navigate(_ rawURL: String) {
        guard connected, mode == .control else { return }
        let trimmed = rawURL.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        sendJSON(["type": "nav", "action": "goto", "url": trimmed])
    }

    func goBack() {
        guard connected, mode == .control else { return }
        sendJSON(["type": "nav", "action": "back"])
    }

    func goForward() {
        guard connected, mode == .control else { return }
        sendJSON(["type": "nav", "action": "forward"])
    }

    func reload() {
        guard connected else { return }
        sendJSON(["type": "nav", "action": "reload"])
    }

    func selectTab(_ tabId: String) {
        guard connected else { return }
        sendJSON(["type": "tab", "action": "select", "tabId": tabId])
    }

    func newTab(url: String? = nil) {
        guard connected, mode == .control else { return }
        var payload: [String: Any] = ["type": "tab", "action": "new"]
        if let url, !url.isEmpty { payload["url"] = url }
        sendJSON(payload)
    }

    func closeTab(_ tabId: String) {
        guard connected, mode == .control else { return }
        sendJSON(["type": "tab", "action": "close", "tabId": tabId])
    }

    func captureCurrentImageToTempFile() -> URL? {
        guard let image = currentImage, let data = image.pngData() else { return nil }
        let fileURL = FileManager.default.temporaryDirectory
            .appendingPathComponent("lever-browser-\(UUID().uuidString).png")
        do {
            try data.write(to: fileURL, options: .atomic)
            return fileURL
        } catch {
            return nil
        }
    }

    private func sendJSON(_ object: [String: Any]) {
        guard let data = try? JSONSerialization.data(withJSONObject: object),
              let text = String(data: data, encoding: .utf8) else { return }
        if case .dropped = output?.yield(.string(text)) {
            socket?.cancel(with: .goingAway, reason: nil)
        }
    }
}
