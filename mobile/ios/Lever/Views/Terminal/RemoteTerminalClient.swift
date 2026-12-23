import Foundation
import Observation
import SwiftTerm

struct RemoteTerminalSummary: Decodable, Identifiable, Equatable {
    let id: String
    let agentId: String
    let sessionId: String?
    let cwd: String
    let cols: Int
    let rows: Int
    let status: String
    let exitCode: Int?
    let lastCommand: String?
    let lastExitCode: Int?
    let viewerCount: Int
    let createdAt: String
    let updatedAt: String
}

struct RemoteTerminalSnapshot: Decodable, Equatable {
    let terminalId: String
    let cwd: String?
    let status: String
    let command: String?
    let exitCode: Int?
    let text: String
    let lines: Int
    let truncated: Bool?
    let altScreen: Bool?
    let sensitiveHint: Bool?
}

enum RemoteTerminalMode: String, Equatable {
    case control
    case observe
}

@MainActor @Observable
final class RemoteTerminalClient {
    var status = L("正在连接", "Connecting")
    var connected = false
    var finished = false
    var canRestartFresh = false
    var mode: RemoteTerminalMode = .control
    var terminalId = UUID().uuidString
    var terminals: [RemoteTerminalSummary] = []
    var activeViewerCount = 1

    @ObservationIgnored weak var view: TerminalView?
    @ObservationIgnored private let clientId = UUID().uuidString
    @ObservationIgnored private var socket: URLSessionWebSocketTask?
    @ObservationIgnored private var output: AsyncStream<URLSessionWebSocketTask.Message>.Continuation?
    @ObservationIgnored private var ready = false
    @ObservationIgnored private var startedCurrent = false
    @ObservationIgnored private var lastSeq: Int64 = 0
    @ObservationIgnored private var generation: String?
    @ObservationIgnored private var size = GridSize(cols: 80, rows: 24)
    @ObservationIgnored private var remoteSize: GridSize?
    @ObservationIgnored private var lastSentSize: GridSize?
    @ObservationIgnored private var applyingSize = false
    @ObservationIgnored private var pendingResize: Task<Void, Never>?

    struct Request: Encodable {
        let node, agent, sessionId, terminalId: String
        let cols, rows: Int
        let start: Bool
        let mode: String
        let clientId: String
        let clientType: String
        let afterSeq: Int64?
        let generation: String?
        let proto: Int
    }
    private struct GridSize: Equatable { let cols, rows: Int }
    private struct Control: Decodable {
        let type: String
        let cols, rows, code, viewerCount: Int?
        let seq: Int64?
        let incremental, resync: Bool?
        let generation, mode, controllerType, message: String?
    }

    func refreshTerminals(device: String, agent: String, session: String?) async -> [RemoteTerminalSummary] {
        var path = "/api/nodes/\(device)/agents/\(agent)/terminals"
        if let session, !session.isEmpty,
           let encoded = session.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            path += "?sessionId=\(encoded)"
        }
        let list: [RemoteTerminalSummary] = (try? await LeverBridge.shared.request("GET", path: path)) ?? []
        terminals = list
        return list
    }

    func bootstrap(device: String, agent: String, session: String?) async {
        let list = await refreshTerminals(device: device, agent: agent, session: session)
        if let existing = list.last(where: { $0.status == "running" }) {
            // If another client (e.g. Desktop) is already attached, attach in observe
            // mode by default so opening on mobile does not shrink the desktop grid.
            selectTerminal(existing.id, observe: existing.viewerCount > 0)
        } else {
            startNewTerminal()
        }
    }

    func selectTerminal(_ id: String, observe: Bool) {
        terminalId = id
        mode = observe ? .observe : .control
        startedCurrent = true
        lastSeq = 0
        generation = nil
        finished = false
        canRestartFresh = false
        connected = false
    }

    func startNewTerminal() {
        terminalId = UUID().uuidString
        mode = .control
        startedCurrent = false
        lastSeq = 0
        generation = nil
        finished = false
        canRestartFresh = false
        connected = false
    }

    func terminateTerminal(device: String, agent: String, session: String?, id: String) async {
        var path = "/api/nodes/\(device)/agents/\(agent)/terminal"
        if let session, !session.isEmpty,
           let encoded = session.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            path += "?sessionId=\(encoded)"
        }
        try? await LeverBridge.shared.requestVoid("DELETE", path: path, body: ["ids": [id]])
        _ = await refreshTerminals(device: device, agent: agent, session: session)
    }

    func fetchSnapshot(device: String, agent: String, session: String?, lines: Int = 80) async throws -> RemoteTerminalSnapshot {
        let encodedId = terminalId.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? terminalId
        var query: [String] = ["lines=\(max(1, min(lines, 400)))"]
        if let session, !session.isEmpty,
           let encoded = session.addingPercentEncoding(withAllowedCharacters: .urlQueryAllowed) {
            query.append("sessionId=\(encoded)")
        }
        let path = "/api/nodes/\(device)/agents/\(agent)/terminals/\(encodedId)/snapshot?\(query.joined(separator: "&"))"
        return try await LeverBridge.shared.request("GET", path: path)
    }

    func selectedText() -> String? {
        guard let view, view.selectionActive, let raw = view.getSelection() else { return nil }
        let cleaned = Self.normalizeSnippetText(raw)
        return cleaned.isEmpty ? nil : cleaned
    }

    func buildTerminalReference(from snapshot: RemoteTerminalSnapshot) -> MessageReference? {
        buildTerminalReference(
            text: snapshot.text,
            terminalId: snapshot.terminalId.isEmpty ? terminalId : snapshot.terminalId,
            cwd: snapshot.cwd,
            command: snapshot.command,
            exitCode: snapshot.exitCode,
            truncated: snapshot.truncated ?? false,
            sensitiveHint: snapshot.sensitiveHint ?? false
        )
    }

    func buildTerminalReference(
        text rawText: String,
        terminalId id: String? = nil,
        cwd: String? = nil,
        command: String? = nil,
        exitCode: Int? = nil,
        truncated initialTruncated: Bool = false,
        sensitiveHint: Bool = false
    ) -> MessageReference? {
        let normalized = Self.normalizeSnippetText(rawText)
        guard !normalized.isEmpty else { return nil }
        let (clipped, wasClipped) = Self.clipTailUTF8(normalized, maxBytes: 16 * 1024)
        let lines = clipped.split(separator: "\n", omittingEmptySubsequences: false).count
        let trimmedCmd = command?.trimmingCharacters(in: .whitespacesAndNewlines)
        let label: String
        if let cmd = trimmedCmd, !cmd.isEmpty {
            let shortCmd = cmd.count > 30 ? String(cmd.prefix(29)) + "…" : cmd
            if let code = exitCode, code != 0 {
                label = "\(shortCmd) · exit \(code)"
            } else {
                label = "\(shortCmd) · \(L("\(lines) 行", "\(lines) lines"))"
            }
        } else {
            let dir = cwd.map { ($0 as NSString).lastPathComponent }.flatMap { $0.isEmpty ? nil : $0 }
            let head = dir ?? L("终端", "Terminal")
            if let code = exitCode, code != 0 {
                label = "\(head) · exit \(code)"
            } else {
                label = "\(head) · \(L("\(lines) 行", "\(lines) lines"))"
            }
        }
        let snippet = TerminalSnippet(
            terminalId: id ?? terminalId,
            cwd: cwd,
            command: trimmedCmd?.isEmpty == true ? nil : trimmedCmd,
            exitCode: exitCode,
            text: clipped,
            lines: lines,
            truncated: (initialTruncated || wasClipped) ? true : nil,
            sensitiveHint: sensitiveHint ? true : nil
        )
        return MessageReference(
            kind: "terminalOutput",
            name: label,
            refId: nil,
            path: "",
            provider: nil,
            description: cwd,
            argumentHint: nil,
            start: nil,
            end: nil,
            terminal: snippet
        )
    }

    private static func normalizeSnippetText(_ raw: String) -> String {
        let unified = raw.replacingOccurrences(of: "\r\n", with: "\n").replacingOccurrences(of: "\r", with: "\n")
        var lines = unified.split(separator: "\n", omittingEmptySubsequences: false).map { line -> String in
            var s = String(line)
            while let last = s.last, last == " " || last == "\t" { s.removeLast() }
            return s
        }
        while let first = lines.first, first.isEmpty { lines.removeFirst() }
        while let last = lines.last, last.isEmpty { lines.removeLast() }
        return lines.joined(separator: "\n")
    }

    private static func clipTailUTF8(_ text: String, maxBytes: Int) -> (String, Bool) {
        let data = Data(text.utf8)
        guard data.count > maxBytes else { return (text, false) }
        var start = data.count - maxBytes
        while start < data.count && (data[start] & 0xC0) == 0x80 {
            start += 1
        }
        let clipped = String(decoding: data[start...], as: UTF8.self)
        return (clipped, true)
    }

    func setMode(_ next: RemoteTerminalMode) {
        guard mode != next else { return }
        mode = next
        guard ready else { return }
        if next == .control {
            enqueue(.string("{\"type\":\"control\",\"cols\":\(size.cols),\"rows\":\(size.rows)}"))
            lastSentSize = nil
            sendResizeIfNeeded()
        } else {
            enqueue(.string("{\"type\":\"observe\"}"))
        }
        status = next == .observe ? L("只看中", "View-only") : L("已连接", "Connected")
    }

    func connect(device: String, agent: String, session: String?) async {
        finished = false
        canRestartFresh = false
        connected = false
        var retryDelayNs: UInt64 = 500_000_000
        var reconnectStartedAt: Date?

        while !Task.isCancelled {
            ready = false
            remoteSize = nil
            lastSentSize = nil
            pendingResize?.cancel()
            pendingResize = nil
            status = reconnectStartedAt == nil ? (startedCurrent ? L("正在重连…", "Reconnecting…") : L("正在连接", "Connecting")) : L("正在重连…", "Reconnecting…")

            let request = Request(
                node: device,
                agent: agent,
                sessionId: session ?? "",
                terminalId: terminalId,
                cols: size.cols,
                rows: size.rows,
                start: !startedCurrent,
                mode: mode.rawValue,
                clientId: clientId,
                clientType: "mobile",
                afterSeq: lastSeq > 0 ? lastSeq : nil,
                generation: lastSeq > 0 ? generation : nil,
                proto: 3
            )

            var terminalStop = false
            var transientFailureMessage: String?

            do {
                let location: String = try await LeverBridge.shared.request("POST", path: "/native/terminal", body: request)
                guard let url = URL(string: location), url.scheme == "ws", url.host == "127.0.0.1", let port = url.port else {
                    throw LeverCoreError.invalidResponse
                }
                defer {
                    Task { try? await LeverBridge.shared.requestVoid("POST", path: "/native/terminal/close", body: ["host": "127.0.0.1:\(port)"]) }
                }
                try Task.checkCancellation()
                let ws = URLSession.shared.webSocketTask(with: url)
                let (stream, continuation) = AsyncStream<URLSessionWebSocketTask.Message>.makeStream(bufferingPolicy: .bufferingOldest(64))
                socket = ws
                output = continuation
                ws.resume()
                let writer = Task {
                    do { for await frame in stream { try await ws.send(frame) } }
                    catch { ws.cancel(with: .goingAway, reason: nil) }
                }
                defer {
                    continuation.finish()
                    writer.cancel()
                    ws.cancel(with: .goingAway, reason: nil)
                    if socket === ws {
                        pendingResize?.cancel()
                        pendingResize = nil
                        socket = nil
                        output = nil
                        ready = false
                        connected = false
                        remoteSize = nil
                        lastSentSize = nil
                    }
                }
                try await withTaskCancellationHandler {
                    while !Task.isCancelled {
                        switch try await ws.receive() {
                        case .data(let bytes):
                            guard let view else { terminalStop = true; return }
                            lastSeq += 1
                            view.feed(byteArray: Array(bytes)[...])
                            try await ws.send(.string(#"{"type":"ack"}"#))
                        case .string(let json):
                            let control = try JSONDecoder().decode(Control.self, from: Data(json.utf8))
                            switch control.type {
                            case "replay":
                                ready = false
                                startedCurrent = true
                                if let seq = control.seq { lastSeq = seq }
                                if let gen = control.generation { generation = gen }
                                if let vc = control.viewerCount { activeViewerCount = vc }
                                if let serverMode = control.mode, let parsed = RemoteTerminalMode(rawValue: serverMode) {
                                    mode = parsed
                                }
                                if control.incremental != true || control.resync == true {
                                    view?.resetToInitialState()
                                }
                                if let cols = control.cols, let rows = control.rows,
                                   (2...500).contains(cols), (1...300).contains(rows) {
                                    let next = GridSize(cols: cols, rows: rows)
                                    remoteSize = next
                                    applyRemoteSize(next)
                                }
                            case "state":
                                let prevMode = mode
                                if let vc = control.viewerCount { activeViewerCount = vc }
                                if let serverMode = control.mode, let parsed = RemoteTerminalMode(rawValue: serverMode) {
                                    mode = parsed
                                }
                                if connected {
                                    status = mode == .observe ? L("只看中", "View-only") : L("已连接", "Connected")
                                }
                                if ready && mode == .control && prevMode != .control {
                                    lastSentSize = nil
                                    sendResizeIfNeeded()
                                }
                            case "size":
                                if let seq = control.seq { lastSeq = seq }
                                if let cols = control.cols, let rows = control.rows,
                                   (2...500).contains(cols), (1...300).contains(rows) {
                                    let next = GridSize(cols: cols, rows: rows)
                                    remoteSize = next
                                    applyRemoteSize(next)
                                }
                            case "ready":
                                ready = true
                                connected = true
                                retryDelayNs = 500_000_000
                                reconnectStartedAt = nil
                                if let seq = control.seq { lastSeq = seq }
                                if let gen = control.generation { generation = gen }
                                if let vc = control.viewerCount { activeViewerCount = vc }
                                if let serverMode = control.mode, let parsed = RemoteTerminalMode(rawValue: serverMode) {
                                    mode = parsed
                                }
                                status = mode == .observe ? L("只看中", "View-only") : L("已连接", "Connected")
                                lastSentSize = remoteSize
                                pendingResize?.cancel()
                                if mode == .control {
                                    sendResizeIfNeeded()
                                }
                            case "exit":
                                status = L("终端已退出（\(control.code ?? 0)）", "Exited (\(control.code ?? 0))")
                                finished = true
                                canRestartFresh = true
                                terminalStop = true
                                return
                            case "ended", "error":
                                status = control.message ?? L("终端已关闭", "Terminal ended")
                                finished = true
                                canRestartFresh = true
                                terminalStop = true
                                return
                            case "busy":
                                // Transient handoff; retry in outer loop.
                                return
                            default:
                                continue
                            }
                        @unknown default:
                            continue
                        }
                    }
                } onCancel: { ws.cancel(with: .goingAway, reason: nil) }
            } catch {
                if Task.isCancelled { return }
                transientFailureMessage = error.localizedDescription
            }

            if Task.isCancelled || terminalStop {
                return
            }

            let started = reconnectStartedAt ?? Date()
            reconnectStartedAt = started
            if Date().timeIntervalSince(started) >= 30 {
                status = transientFailureMessage ?? L("连接已断开", "Connection closed")
                finished = true
                canRestartFresh = false
                return
            }

            status = L("正在重连…", "Reconnecting…")
            try? await Task.sleep(nanoseconds: retryDelayNs)
            retryDelayNs = min(retryDelayNs * 2, 5_000_000_000)
        }
    }

    func input(_ data: Data) {
        if ready && mode == .control {
            enqueue(.data(data))
        }
    }

    func resize(cols: Int, rows: Int) {
        // TerminalView.resize(cols:rows:) synchronously invokes sizeChanged(_:newCols:newRows:);
        // ignore echoes from remote replay/size frames to avoid clobbering viewport size or looping.
        guard !applyingSize, (2...500).contains(cols), (1...300).contains(rows) else { return }
        let next = GridSize(cols: cols, rows: rows)
        guard next != size else { return }
        size = next
        guard ready && mode == .control else { return }
        scheduleResize()
    }

    private func applyRemoteSize(_ next: GridSize) {
        guard let view else { return }
        let current = view.terminalDimensions
        guard current.cols != next.cols || current.rows != next.rows else { return }
        applyingSize = true
        defer { applyingSize = false }
        view.resize(cols: next.cols, rows: next.rows)
    }

    private func scheduleResize() {
        pendingResize?.cancel()
        pendingResize = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(100))
            guard !Task.isCancelled else { return }
            self?.sendResizeIfNeeded()
        }
    }

    private func sendResizeIfNeeded() {
        pendingResize = nil
        guard ready, mode == .control, size != lastSentSize else { return }
        lastSentSize = size
        enqueue(.string("{\"type\":\"resize\",\"cols\":\(size.cols),\"rows\":\(size.rows)}"))
    }

    private func enqueue(_ frame: URLSessionWebSocketTask.Message) {
        if case .dropped = output?.yield(frame) {
            socket?.cancel(with: .goingAway, reason: nil)
        }
    }
}
