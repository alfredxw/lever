import SwiftUI
import UIKit
import WebKit

// MARK: - Cached Authenticated Workspace Binary Asset Loader

final class WorkspaceAssetCache: @unchecked Sendable {
    static let shared = WorkspaceAssetCache()

    final class Entry: NSObject {
        let data: Data
        let mimeType: String
        init(data: Data, mimeType: String) {
            self.data = data
            self.mimeType = mimeType
        }
    }

    private let cache: NSCache<NSString, Entry> = {
        let c = NSCache<NSString, Entry>()
        c.countLimit = 120
        c.totalCostLimit = 64 * 1024 * 1024
        return c
    }()

    func fetch(deviceId: String, agentId: String, rootId: String, path: String) async throws -> (data: Data, mimeType: String) {
        let key = "\(deviceId)|\(agentId)|\(rootId)|\(path)" as NSString
        if let hit = cache.object(forKey: key) {
            return (hit.data, hit.mimeType)
        }
        if let hash = Self.extractNoteAssetHash(from: path) {
            let local = WorksStore.assetDirectory.appendingPathComponent(hash)
            if let localData = try? Data(contentsOf: local), !localData.isEmpty {
                let mime = Self.sniffDataMIME(localData, forPath: path)
                cache.setObject(Entry(data: localData, mimeType: mime), forKey: key, cost: localData.count)
                return (localData, mime)
            }
            if let (data, rawMIME) = try? await LeverBridge.shared.fetchBinaryWithContentType("/api/nodes/\(deviceId)/tasks/note-assets/\(hash)"),
               !data.isEmpty {
                Self.persistNoteAssetToDisk(hash: hash, data: data)
                let mime = Self.sniffDataMIME(data, rawMIME: rawMIME, forPath: path)
                cache.setObject(Entry(data: data, mimeType: mime), forKey: key, cost: data.count)
                return (data, mime)
            }
            if agentId.isEmpty || rootId.isEmpty {
                throw URLError(.fileDoesNotExist)
            }
        }
        let binaryPath: String
        if rootId == WorkspaceRoot.hostID || ChatLinkResolver.isHostPath(path) {
            binaryPath = WorkspaceAPI.rawHostFileBinaryPath(device: deviceId, path: path)
            guard !binaryPath.isEmpty else {
                throw URLError(.fileDoesNotExist)
            }
        } else {
            guard !agentId.isEmpty, !rootId.isEmpty else {
                throw URLError(.fileDoesNotExist)
            }
            binaryPath = WorkspaceAPI.rawFileBinaryPath(
                device: deviceId,
                agent: agentId,
                rootId: rootId,
                path: path
            )
        }
        let (data, rawMIME) = try await LeverBridge.shared.fetchBinaryWithContentType(binaryPath)
        let mime = Self.sniffDataMIME(data, rawMIME: rawMIME, forPath: path)
        cache.setObject(Entry(data: data, mimeType: mime), forKey: key, cost: data.count)
        return (data, mime)
    }

    func removeAll() {
        cache.removeAllObjects()
    }

    static func extractNoteAssetHash(from path: String) -> String? {
        let normalized = path.replacingOccurrences(of: "\\", with: "/")
        let candidate: Substring?
        if normalized.hasPrefix(".assets/") {
            candidate = normalized.dropFirst(".assets/".count)
        } else if let range = normalized.range(of: "/.assets/", options: .backwards) {
            candidate = normalized[range.upperBound...]
        } else {
            candidate = nil
        }
        guard let sub = candidate, sub.count == 64 else { return nil }
        for b in sub.utf8 {
            let isHex = (b >= 0x30 && b <= 0x39) || (b >= 0x61 && b <= 0x66)
            if !isHex { return nil }
        }
        return String(sub)
    }

    static func persistNoteAssetToDisk(hash: String, data: Data) {
        guard hash.count == 64 else { return }
        let dir = WorksStore.assetDirectory
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let dst = dir.appendingPathComponent(hash)
        if !FileManager.default.fileExists(atPath: dst.path) {
            try? data.write(to: dst, options: .atomic)
        }
    }

    static func sniffDataMIME(_ data: Data, rawMIME: String = "", forPath path: String = "") -> String {
        let bytes = [UInt8](data.prefix(64))
        if bytes.count >= 8, bytes[0...7] == [0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A] {
            return "image/png"
        }
        if bytes.count >= 3, bytes[0...2] == [0xFF, 0xD8, 0xFF] {
            return "image/jpeg"
        }
        if bytes.count >= 6, (bytes.starts(with: Array("GIF87a".utf8)) || bytes.starts(with: Array("GIF89a".utf8))) {
            return "image/gif"
        }
        if bytes.count >= 12,
           bytes[0...3] == [0x52, 0x49, 0x46, 0x46],
           bytes[8...11] == [0x57, 0x45, 0x42, 0x50] {
            return "image/webp"
        }
        if let head = String(data: data.prefix(512), encoding: .utf8) {
            let trimmedHead = head.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmedHead.hasPrefix("<svg") || (trimmedHead.hasPrefix("<?xml") && trimmedHead.contains("<svg")) {
                return "image/svg+xml"
            }
            if trimmedHead.hasPrefix("{") || trimmedHead.hasPrefix("[") {
                return "application/json"
            }
        }
        return resolvedMIME(rawMIME, forPath: path)
    }

    static func resolvedMIME(_ raw: String, forPath path: String) -> String {
        let trimmed = raw.split(separator: ";", maxSplits: 1).first
            .map { String($0).trimmingCharacters(in: .whitespacesAndNewlines).lowercased() } ?? ""
        if !trimmed.isEmpty && trimmed != "application/octet-stream" {
            return trimmed
        }
        let ext = (path as NSString).pathExtension.lowercased()
        switch ext {
        case "png": return "image/png"
        case "jpg", "jpeg": return "image/jpeg"
        case "gif": return "image/gif"
        case "webp": return "image/webp"
        case "svg": return "image/svg+xml"
        case "avif": return "image/avif"
        case "heic": return "image/heic"
        case "heif": return "image/heif"
        case "ico": return "image/x-icon"
        case "bmp": return "image/bmp"
        case "tif", "tiff": return "image/tiff"
        case "mp4", "m4v": return "video/mp4"
        case "mov": return "video/quicktime"
        case "webm": return "video/webm"
        case "mp3": return "audio/mpeg"
        case "wav": return "audio/wav"
        case "m4a": return "audio/mp4"
        case "ogg": return "audio/ogg"
        default: return trimmed.isEmpty ? "application/octet-stream" : trimmed
        }
    }
}

// MARK: - Authenticated WKURLSchemeHandler (`lever-ws://file?path=...`)

private final class WorkspaceAssetSchemeHandler: NSObject, WKURLSchemeHandler {
    let deviceId: String
    let agentId: String
    let rootId: String

    private let lock = NSLock()
    private var activeTasks: [ObjectIdentifier: Task<Void, Never>] = [:]
    private var stoppedTasks = Set<ObjectIdentifier>()

    init(deviceId: String, agentId: String, rootId: String) {
        self.deviceId = deviceId
        self.agentId = agentId
        self.rootId = rootId
        super.init()
    }

    func webView(_ webView: WKWebView, start urlSchemeTask: any WKURLSchemeTask) {
        guard let url = urlSchemeTask.request.url,
              let comps = URLComponents(url: url, resolvingAgainstBaseURL: false),
              comps.host == "file",
              let rawPath = comps.queryItems?.first(where: { $0.name == "path" })?.value,
              !rawPath.isEmpty else {
            urlSchemeTask.didFailWithError(URLError(.badURL))
            return
        }

        let taskId = ObjectIdentifier(urlSchemeTask)
        let dev = deviceId
        let agent = agentId
        let root = rootId

        let task = Task { [weak self] in
            do {
                let (data, mime) = try await WorkspaceAssetCache.shared.fetch(
                    deviceId: dev,
                    agentId: agent,
                    rootId: root,
                    path: rawPath
                )
                try Task.checkCancellation()
                await MainActor.run {
                    guard let self, !self.consumeStopped(taskId) else { return }
                    let headers = [
                        "Content-Type": mime,
                        "Content-Length": "\(data.count)",
                        "Cache-Control": "max-age=300",
                    ]
                    let response = HTTPURLResponse(
                        url: url,
                        statusCode: 200,
                        httpVersion: "HTTP/1.1",
                        headerFields: headers
                    ) ?? URLResponse(
                        url: url,
                        mimeType: mime,
                        expectedContentLength: data.count,
                        textEncodingName: nil
                    )
                    urlSchemeTask.didReceive(response)
                    urlSchemeTask.didReceive(data)
                    urlSchemeTask.didFinish()
                }
            } catch {
                await MainActor.run {
                    guard let self, !self.consumeStopped(taskId) else { return }
                    urlSchemeTask.didFailWithError(error)
                }
            }
        }

        lock.lock()
        activeTasks[taskId] = task
        lock.unlock()
    }

    func webView(_ webView: WKWebView, stop urlSchemeTask: any WKURLSchemeTask) {
        let taskId = ObjectIdentifier(urlSchemeTask)
        lock.lock()
        stoppedTasks.insert(taskId)
        let task = activeTasks.removeValue(forKey: taskId)
        lock.unlock()
        task?.cancel()
    }

    private func consumeStopped(_ id: ObjectIdentifier) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        activeTasks.removeValue(forKey: id)
        return stoppedTasks.remove(id) != nil
    }
}

// MARK: - SwiftUI Workspace Markdown Preview (Full Images + HTML Tags + GFM)

private struct MarkdownRenderRequest: Encodable {
    let markdown: String
    let docPath: String
    let rootPath: String
    let allowHostPaths: Bool
}

private struct MarkdownRenderResponse: Decodable {
    let html: String
}

struct MarkdownImagePreviewItem: Identifiable {
    let id = UUID()
    let title: String
    let image: UIImage
    let tempURL: URL?

    static func make(title: String, data: Data) async -> MarkdownImagePreviewItem? {
        guard let image = UIImage(data: data) else { return nil }
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let displayTitle = trimmed.isEmpty ? L("图片预览", "Image Preview") : trimmed
        let tempURL = await Task.detached { () -> URL? in
            let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
            try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
            let base = (displayTitle as NSString).lastPathComponent
            let safe = ["", ".", "..", "/"].contains(base) ? "image.png" : base
            let target = dir.appendingPathComponent(safe.contains(".") ? safe : "\(safe).png")
            do {
                try data.write(to: target, options: [.atomic, .completeFileProtection])
                return target
            } catch {
                try? FileManager.default.removeItem(at: dir)
                return nil
            }
        }.value
        return MarkdownImagePreviewItem(title: displayTitle, image: image, tempURL: tempURL)
    }
}

private struct MarkdownMermaidPreviewItem: Identifiable {
    let id = UUID()
    let code: String
    let svg: String
    let naturalSize: CGSize
    let title: String?
}

struct WorkspaceMarkdownPreview: View {
    let device: DeviceInfo
    let agentId: String
    let root: WorkspaceRoot
    let filePath: String
    let markdown: String
    var reloadToken: Int = 0
    var allowHostPaths: Bool = false
    var onOpenFile: ((String, Int?) -> Void)? = nil
    var onToast: ((String) -> Void)? = nil

    @Environment(\.colorScheme) private var colorScheme
    @State private var renderedBodyHTML: String?
    @State private var previewImageItem: MarkdownImagePreviewItem?
    @State private var previewMermaidItem: MarkdownMermaidPreviewItem?
    @State private var presentedWebURL: PresentedWebURL?
    @State private var zoomed = false

    private struct RenderKey: Hashable {
        let markdown: String
        let filePath: String
        let rootPath: String
        let allowHostPaths: Bool
    }

    var body: some View {
        Group {
            if let html = renderedBodyHTML {
                WorkspaceMarkdownWebView(
                    deviceId: device.id,
                    agentId: agentId,
                    rootId: root.id,
                    bodyHTML: html,
                    reloadToken: reloadToken,
                    isDark: colorScheme == .dark,
                    languageTag: AppLocalization.shared.languageTag,
                    onOpenFile: onOpenFile,
                    onOpenWebURL: { url in
                        if let web = PresentedWebURL(url: url) {
                            Haptics.light()
                            presentedWebURL = web
                        }
                    },
                    onCopyCode: { code in
                        UIPasteboard.general.string = code
                        Haptics.light()
                        onToast?(L("已复制代码", "Code copied"))
                    },
                    onTapImage: { src, alt in
                        Task { await openImagePreview(src: src, alt: alt) }
                    },
                    onExpandMermaid: { item in
                        Haptics.light()
                        previewMermaidItem = item
                    }
                )
                .ignoresSafeArea(.container, edges: .bottom)
            } else {
                VStack(spacing: 10) {
                    ProgressView()
                        .tint(LeverTheme.inkSecondary)
                    Text(L("正在渲染文档…", "Rendering document…"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(LeverTheme.surface)
            }
        }
        .task(id: RenderKey(markdown: markdown, filePath: filePath, rootPath: root.path, allowHostPaths: allowHostPaths)) {
            let req = MarkdownRenderRequest(markdown: markdown, docPath: filePath, rootPath: root.path, allowHostPaths: allowHostPaths)
            if let res: MarkdownRenderResponse = try? await LeverBridge.shared.request(
                "POST",
                path: "/native/markdown/render",
                body: req
            ), !Task.isCancelled {
                renderedBodyHTML = res.html
            } else if !Task.isCancelled {
                // Safe fallback if native renderer unexpectedly fails
                let escaped = markdown
                    .replacingOccurrences(of: "&", with: "&amp;")
                    .replacingOccurrences(of: "<", with: "&lt;")
                    .replacingOccurrences(of: ">", with: "&gt;")
                renderedBodyHTML = "<pre><code>\(escaped)</code></pre>"
            }
        }
        .inAppWebSheet(url: $presentedWebURL)
        .fullScreenCover(item: $previewImageItem, onDismiss: {
            zoomed = false
        }) { item in
            MarkdownImageZoomSheet(item: item, zoomed: $zoomed)
        }
        .fullScreenCover(item: $previewMermaidItem) { item in
            MermaidZoomSheet(
                code: item.code,
                svg: item.svg,
                naturalSize: item.naturalSize,
                title: item.title
            )
        }
    }

    private func openImagePreview(src: String, alt: String) async {
        guard !src.isEmpty else { return }
        var loadedData: Data?
        var fileName = alt.trimmingCharacters(in: .whitespacesAndNewlines)

        if src.hasPrefix("lever-ws://"),
           let comps = URLComponents(string: src),
           let wsPath = comps.queryItems?.first(where: { $0.name == "path" })?.value,
           !wsPath.isEmpty {
            if fileName.isEmpty {
                fileName = (wsPath as NSString).lastPathComponent
            }
            if let (data, _) = try? await WorkspaceAssetCache.shared.fetch(
                deviceId: device.id,
                agentId: agentId,
                rootId: root.id,
                path: wsPath
            ) {
                loadedData = data
            }
        } else if src.hasPrefix("data:image/"),
                  let comma = src.firstIndex(of: ",") {
            let meta = src[..<comma].lowercased()
            let payload = String(src[src.index(after: comma)...])
            if meta.contains(";base64") {
                loadedData = Data(base64Encoded: payload, options: .ignoreUnknownCharacters)
            }
        } else if let url = URL(string: src),
                  let scheme = url.scheme?.lowercased(),
                  scheme == "https" || scheme == "http" {
            if fileName.isEmpty {
                fileName = url.lastPathComponent
            }
            var req = URLRequest(url: url)
            req.timeoutInterval = 12
            if let (data, resp) = try? await URLSession.shared.data(for: req),
               let http = resp as? HTTPURLResponse,
               (200..<300).contains(http.statusCode),
               data.count <= 20 * 1024 * 1024 {
                loadedData = data
            }
        }

        guard let data = loadedData,
              let item = await MarkdownImagePreviewItem.make(title: fileName, data: data) else {
            return
        }
        Haptics.light()
        previewImageItem = item
    }
}

struct MarkdownImageZoomSheet: View {
    let item: MarkdownImagePreviewItem
    @Binding var zoomed: Bool
    @Environment(\.dismiss) private var dismiss
    @State private var feedback: String?

    var body: some View {
        NavigationStack {
            ZoomImage(image: item.image, zoomed: $zoomed)
                .background(LeverTheme.canvas)
                .simultaneousGesture(
                    DragGesture().onEnded { value in
                        if !zoomed && value.translation.height > 100 && abs(value.translation.width) < value.translation.height {
                            dismiss()
                        }
                    }
                )
                .navigationTitle(item.title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button(L("关闭", "Close")) { dismiss() }
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    if let url = item.tempURL {
                        ToolbarItemGroup(placement: .primaryAction) {
                            Button {
                                Task {
                                    do {
                                        try await PhotoLibrarySaver.save(fileURL: url)
                                        Haptics.success()
                                        feedback = L("已保存到相册", "Saved to Photos")
                                    } catch {
                                        feedback = error.localizedDescription
                                    }
                                }
                            } label: {
                                Label(L("保存到相册", "Save to Photos"), systemImage: "square.and.arrow.down")
                            }
                            ShareLink(item: url)
                        }
                    }
                }
        }
        .onDisappear {
            if let url = item.tempURL {
                try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
            }
        }
        .alert(L("图片", "Image"), isPresented: Binding(get: { feedback != nil }, set: { if !$0 { feedback = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(feedback ?? "")
        }
    }
}

// MARK: - Weak WKScriptMessageHandler Proxy (Prevents Retain Cycles)

private final class WeakScriptMessageProxy: NSObject, WKScriptMessageHandler {
    weak var target: (any WKScriptMessageHandler)?
    init(_ target: any WKScriptMessageHandler) {
        self.target = target
    }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}

// MARK: - Native Sandboxed WKWebView Wrapper

private struct WorkspaceMarkdownWebView: UIViewRepresentable {
    let deviceId: String
    let agentId: String
    let rootId: String
    let bodyHTML: String
    let reloadToken: Int
    let isDark: Bool
    let languageTag: String
    let onOpenFile: ((String, Int?) -> Void)?
    let onOpenWebURL: ((URL) -> Void)?
    let onCopyCode: ((String) -> Void)?
    let onTapImage: ((String, String) -> Void)?
    let onExpandMermaid: ((MarkdownMermaidPreviewItem) -> Void)?

    private static let handlerName = "leverMd"
    private static let baseDocumentURL = URL(string: "lever-ws://document/")!

    func makeCoordinator() -> Coordinator {
        Coordinator(
            onOpenFile: onOpenFile,
            onOpenWebURL: onOpenWebURL,
            onCopyCode: onCopyCode,
            onTapImage: onTapImage,
            onExpandMermaid: onExpandMermaid
        )
    }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.defaultWebpagePreferences.allowsContentJavaScript = false
        config.websiteDataStore = .nonPersistent()
        config.allowsInlineMediaPlayback = true

        let schemeHandler = WorkspaceAssetSchemeHandler(
            deviceId: deviceId,
            agentId: agentId,
            rootId: rootId
        )
        config.setURLSchemeHandler(schemeHandler, forURLScheme: "lever-ws")

        let contentController = WKUserContentController()
        contentController.add(
            WeakScriptMessageProxy(context.coordinator),
            contentWorld: .defaultClient,
            name: Self.handlerName
        )
        contentController.addUserScript(
            WKUserScript(
                source: Self.clientBridgeScript,
                injectionTime: .atDocumentEnd,
                forMainFrameOnly: true,
                in: .defaultClient
            )
        )
        config.userContentController = contentController

        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        web.isOpaque = false
        web.alpha = 0
        web.scrollView.contentInsetAdjustmentBehavior = .automatic
        web.scrollView.alwaysBounceVertical = true
        applyTheme(to: web, isDark: isDark)

        context.coordinator.webView = web
        context.coordinator.schemeHandler = schemeHandler
        context.coordinator.lastBodyHTML = bodyHTML
        context.coordinator.lastReloadToken = reloadToken
        context.coordinator.lastIsDark = isDark
        context.coordinator.lastLanguageTag = languageTag
        web.loadHTMLString(Self.wrapDocument(bodyHTML: bodyHTML, isDark: isDark, languageTag: languageTag), baseURL: Self.baseDocumentURL)
        return web
    }

    func updateUIView(_ web: WKWebView, context: Context) {
        context.coordinator.webView = web
        context.coordinator.onOpenFile = onOpenFile
        context.coordinator.onOpenWebURL = onOpenWebURL
        context.coordinator.onCopyCode = onCopyCode
        context.coordinator.onTapImage = onTapImage
        context.coordinator.onExpandMermaid = onExpandMermaid

        if context.coordinator.lastBodyHTML != bodyHTML
            || context.coordinator.lastReloadToken != reloadToken
            || context.coordinator.lastLanguageTag != languageTag {
            context.coordinator.lastBodyHTML = bodyHTML
            context.coordinator.lastReloadToken = reloadToken
            context.coordinator.lastIsDark = isDark
            context.coordinator.lastLanguageTag = languageTag
            context.coordinator.cancelMermaidTasks()
            applyTheme(to: web, isDark: isDark)
            web.loadHTMLString(Self.wrapDocument(bodyHTML: bodyHTML, isDark: isDark, languageTag: languageTag), baseURL: Self.baseDocumentURL)
        } else if context.coordinator.lastIsDark != isDark {
            context.coordinator.lastIsDark = isDark
            context.coordinator.cancelMermaidTasks()
            applyTheme(to: web, isDark: isDark)
            let theme = isDark ? "dark" : "light"
            web.evaluateJavaScript(
                "document.documentElement.setAttribute('data-theme', '\(theme)'); if (window.__leverRenderMermaid) window.__leverRenderMermaid();",
                in: nil,
                in: .defaultClient,
                completionHandler: nil
            )
        }
    }

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) {
        coordinator.cancelMermaidTasks()
        web.configuration.userContentController.removeScriptMessageHandler(forName: Self.handlerName, contentWorld: .defaultClient)
        web.navigationDelegate = nil
    }

    private func applyTheme(to web: WKWebView, isDark: Bool) {
        web.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark
            ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) // #141417
            : UIColor.white
        web.backgroundColor = bg
        web.scrollView.backgroundColor = bg
    }

    final class Coordinator: NSObject, WKNavigationDelegate, WKScriptMessageHandler {
        weak var webView: WKWebView?
        var onOpenFile: ((String, Int?) -> Void)?
        var onOpenWebURL: ((URL) -> Void)?
        var onCopyCode: ((String) -> Void)?
        var onTapImage: ((String, String) -> Void)?
        var onExpandMermaid: ((MarkdownMermaidPreviewItem) -> Void)?
        var schemeHandler: WorkspaceAssetSchemeHandler?
        var lastBodyHTML: String = ""
        var lastReloadToken: Int = 0
        var lastIsDark: Bool = false
        var lastLanguageTag: String = ""
        private var mermaidTasks: [Int: Task<Void, Never>] = [:]
        private var renderedMermaids: [Int: (code: String, diagram: MermaidRenderedDiagram)] = [:]

        init(
            onOpenFile: ((String, Int?) -> Void)?,
            onOpenWebURL: ((URL) -> Void)?,
            onCopyCode: ((String) -> Void)?,
            onTapImage: ((String, String) -> Void)?,
            onExpandMermaid: ((MarkdownMermaidPreviewItem) -> Void)?
        ) {
            self.onOpenFile = onOpenFile
            self.onOpenWebURL = onOpenWebURL
            self.onCopyCode = onCopyCode
            self.onTapImage = onTapImage
            self.onExpandMermaid = onExpandMermaid
        }

        func cancelMermaidTasks() {
            for t in mermaidTasks.values { t.cancel() }
            mermaidTasks.removeAll()
            renderedMermaids.removeAll()
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            revealIfNeeded(webView)
        }

        func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
            revealIfNeeded(webView)
        }

        func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
            revealIfNeeded(webView)
        }

        private func revealIfNeeded(_ webView: WKWebView) {
            guard webView.alpha < 1 else { return }
            UIView.animate(withDuration: 0.12) {
                webView.alpha = 1
            }
        }

        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            cancelMermaidTasks()
            webView.loadHTMLString(
                WorkspaceMarkdownWebView.wrapDocument(bodyHTML: lastBodyHTML, isDark: lastIsDark, languageTag: lastLanguageTag),
                baseURL: WorkspaceMarkdownWebView.baseDocumentURL
            )
        }

        func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let dict = message.body as? [String: Any],
                  let type = dict["type"] as? String else { return }
            switch type {
            case "copyCode":
                if let text = dict["text"] as? String {
                    onCopyCode?(text)
                }
            case "previewImage":
                if let src = dict["src"] as? String {
                    let alt = dict["alt"] as? String ?? ""
                    onTapImage?(src, alt)
                }
            case "renderMermaid":
                guard let id = (dict["id"] as? NSNumber)?.intValue,
                      let code = dict["code"] as? String else { return }
                let dark = lastIsDark
                mermaidTasks[id]?.cancel()
                mermaidTasks[id] = Task { @MainActor [weak self] in
                    guard let self else { return }
                    do {
                        let diagram = try await MermaidRenderEngine.shared.render(code: code, isDark: dark)
                        guard !Task.isCancelled, self.lastIsDark == dark else { return }
                        self.renderedMermaids[id] = (code, diagram)
                        let b64 = Data(diagram.svg.utf8).base64EncodedString()
                        let w = Int(ceil(diagram.naturalSize.width))
                        let h = Int(ceil(diagram.naturalSize.height))
                        self.webView?.evaluateJavaScript(
                            "window.__leverApplyMermaid && window.__leverApplyMermaid(\(id), 'data:image/svg+xml;base64,\(b64)', \(w), \(h), null);",
                            in: nil,
                            in: .defaultClient,
                            completionHandler: nil
                        )
                    } catch {
                        guard !Task.isCancelled else { return }
                        self.webView?.evaluateJavaScript(
                            "window.__leverApplyMermaid && window.__leverApplyMermaid(\(id), '', 0, 0, 'failed');",
                            in: nil,
                            in: .defaultClient,
                            completionHandler: nil
                        )
                    }
                }
            case "expandMermaid":
                guard let id = (dict["id"] as? NSNumber)?.intValue,
                      let entry = renderedMermaids[id] else { return }
                onExpandMermaid?(MarkdownMermaidPreviewItem(
                    code: entry.code,
                    svg: entry.diagram.svg,
                    naturalSize: entry.diagram.naturalSize,
                    title: entry.diagram.title
                ))
            default:
                break
            }
        }

        func webView(
            _ webView: WKWebView,
            decidePolicyFor navigationAction: WKNavigationAction,
            decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void
        ) {
            guard let url = navigationAction.request.url else {
                decisionHandler(.cancel)
                return
            }

            let scheme = url.scheme?.lowercased() ?? ""

            // Allow initial HTML load and in-document anchor jumps (`lever-ws://document/#section`).
            if scheme == "about" {
                decisionHandler(.allow)
                return
            }
            if scheme == "lever-ws", url.host == "document" {
                decisionHandler(.allow)
                return
            }

            // Intercept workspace-relative file links (`lever-ws-link://open?path=...&fragment=...`).
            if scheme == "lever-ws-link", url.host == "open" {
                if let comps = URLComponents(url: url, resolvingAgainstBaseURL: false),
                   let targetPath = comps.queryItems?.first(where: { $0.name == "path" })?.value,
                   !targetPath.isEmpty {
                    let frag = comps.queryItems?.first(where: { $0.name == "fragment" })?.value ?? ""
                    let line = ChatLinkResolver.parseLineFragment(frag)?.line
                    onOpenFile?(targetPath, line)
                }
                decisionHandler(.cancel)
                return
            }

            // Open external web links in in-app WebView; mail/tel in system handler.
            if navigationAction.navigationType == .linkActivated {
                if scheme == "https" || scheme == "http" {
                    if let onOpenWebURL {
                        onOpenWebURL(url)
                    } else {
                        UIApplication.shared.open(url)
                    }
                    decisionHandler(.cancel)
                    return
                }
                if scheme == "mailto" || scheme == "tel" {
                    UIApplication.shared.open(url)
                    decisionHandler(.cancel)
                    return
                }
            }

            decisionHandler(.cancel)
        }
    }

    // Isolated app-only script running in `WKContentWorld.defaultClient` while untrusted page JS remains disabled.
    private static let clientBridgeScript = """
    (function() {
      var rootEl = document.documentElement;
      function i18n(key, fallback) {
        return (rootEl && rootEl.getAttribute('data-label-' + key)) || fallback;
      }

      function applyLocalizedLabels() {
        document.querySelectorAll('.md-mermaid-toggle').forEach(function(el) {
          var b = el.closest('.md-mermaid-block');
          var showingSource = b && b.classList.contains('md-mermaid-show-source');
          el.textContent = showingSource ? i18n('diagram', 'Diagram') : i18n('source', 'Source');
        });
        document.querySelectorAll('.md-mermaid-expand').forEach(function(el) {
          el.textContent = i18n('expand', 'Expand');
        });
        document.querySelectorAll('.md-code-copy').forEach(function(el) {
          if (!el.classList.contains('copied')) {
            el.textContent = i18n('copy', 'Copy');
          }
        });
      }

      function requestMermaidRenders() {
        var blocks = document.querySelectorAll('.md-mermaid-block');
        blocks.forEach(function(block, idx) {
          block.setAttribute('data-mmd-id', String(idx));
          var codeEl = block.querySelector('pre code');
          var stage = block.querySelector('.md-mermaid-stage');
          if (!codeEl || !stage) return;
          if (!block.classList.contains('md-mermaid-ready')) {
            stage.textContent = i18n('rendering', 'Rendering diagram…');
          }
          window.webkit.messageHandlers.leverMd.postMessage({
            type: 'renderMermaid',
            id: idx,
            code: codeEl.textContent || ''
          });
        });
      }

      window.__leverRenderMermaid = requestMermaidRenders;
      window.__leverApplyMermaid = function(id, dataUrl, w, h, err) {
        var block = document.querySelector('.md-mermaid-block[data-mmd-id="' + id + '"]');
        if (!block) return;
        var stage = block.querySelector('.md-mermaid-stage');
        if (!stage) return;
        if (err || !dataUrl) {
          block.classList.add('md-mermaid-show-source');
          block.classList.add('md-mermaid-failed');
          stage.textContent = i18n('failed', 'Unable to render diagram');
          return;
        }
        block.classList.add('md-mermaid-ready');
        block.classList.remove('md-mermaid-failed');
        stage.innerHTML = '';
        var img = document.createElement('img');
        img.src = dataUrl;
        img.alt = 'Mermaid Diagram';
        img.className = 'md-mermaid-img';
        // Wide diagrams stay readable with horizontal pan instead of crushing text to 2px.
        var avail = Math.max(260, stage.clientWidth - 20);
        if (w > avail * 1.45 && (w / Math.max(h, 1)) > 1.35) {
          var targetW = Math.min(Math.round(w * 0.85), Math.round(avail * 2.5));
          img.style.width = targetW + 'px';
          img.style.maxWidth = 'none';
          img.style.height = 'auto';
        }
        stage.appendChild(img);
      };

      function updateTableScrollEdges(frame, wrap) {
        if (!frame || !wrap) return;
        var scrollLeft = wrap.scrollLeft;
        var clientWidth = wrap.clientWidth;
        var scrollWidth = wrap.scrollWidth;
        var canLeft = scrollLeft > 1;
        var canRight = scrollWidth > clientWidth + 2 && scrollLeft + clientWidth < scrollWidth - 1;
        if (canLeft) {
          frame.setAttribute('data-scroll-left', '');
        } else {
          frame.removeAttribute('data-scroll-left');
        }
        if (canRight) {
          frame.setAttribute('data-scroll-right', '');
        } else {
          frame.removeAttribute('data-scroll-right');
        }
      }

      function setupTables() {
        var wraps = document.querySelectorAll('.md-table-wrap');
        if (!wraps.length) return;
        var syncAll = function() {
          wraps.forEach(function(wrap) {
            updateTableScrollEdges(wrap.closest('.md-table-frame'), wrap);
          });
        };
        var ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(function(entries) {
          entries.forEach(function(entry) {
            var el = entry.target;
            var wrap = el.classList && el.classList.contains('md-table-wrap') ? el : el.closest('.md-table-wrap');
            var frame = wrap ? wrap.closest('.md-table-frame') : null;
            updateTableScrollEdges(frame, wrap);
          });
        }) : null;

        wraps.forEach(function(wrap) {
          var frame = wrap.closest('.md-table-frame');
          if (!frame) return;
          var sync = function() { updateTableScrollEdges(frame, wrap); };
          wrap.addEventListener('scroll', sync, { passive: true });
          if (ro) {
            ro.observe(wrap);
            var tbl = wrap.querySelector('table');
            if (tbl) ro.observe(tbl);
          }
          sync();
        });

        window.addEventListener('resize', syncAll, { passive: true });
        document.addEventListener('toggle', function(e) {
          if (e.target && e.target.querySelectorAll) {
            e.target.querySelectorAll('.md-table-wrap').forEach(function(wrap) {
              updateTableScrollEdges(wrap.closest('.md-table-frame'), wrap);
            });
          }
        }, true);
        if (typeof requestAnimationFrame === 'function') {
          requestAnimationFrame(syncAll);
        }
        if (document.fonts && document.fonts.ready) {
          document.fonts.ready.then(syncAll);
        }
      }

      applyLocalizedLabels();
      setupTables();
      requestMermaidRenders();

      document.addEventListener('error', function(e) {
        var el = e.target;
        if (el && el.tagName === 'IMG' && !el.classList.contains('md-mermaid-img')) {
          el.classList.add('md-img-broken');
        }
      }, true);

      document.addEventListener('click', function(e) {
        var target = e.target;
        if (!target || !target.closest) return;

        var mmdToggle = target.closest('.md-mermaid-toggle');
        if (mmdToggle) {
          var mmdBlock = mmdToggle.closest('.md-mermaid-block');
          if (mmdBlock) {
            var showingSource = mmdBlock.classList.toggle('md-mermaid-show-source');
            mmdToggle.textContent = showingSource ? i18n('diagram', 'Diagram') : i18n('source', 'Source');
          }
          e.preventDefault();
          return;
        }

        var mmdExpand = target.closest('.md-mermaid-expand') || target.closest('.md-mermaid-img');
        if (mmdExpand) {
          var mmdBlock2 = mmdExpand.closest('.md-mermaid-block');
          if (mmdBlock2 && mmdBlock2.classList.contains('md-mermaid-ready')) {
            var mmdId = parseInt(mmdBlock2.getAttribute('data-mmd-id') || '-1', 10);
            if (mmdId >= 0) {
              window.webkit.messageHandlers.leverMd.postMessage({
                type: 'expandMermaid',
                id: mmdId
              });
            }
          }
          e.preventDefault();
          return;
        }

        var copyBtn = target.closest('.md-code-copy');
        if (copyBtn) {
          var block = copyBtn.closest('.md-code-block');
          var codeEl = block ? block.querySelector('pre code') : null;
          if (codeEl) {
            window.webkit.messageHandlers.leverMd.postMessage({
              type: 'copyCode',
              text: codeEl.textContent || ''
            });
            copyBtn.textContent = i18n('copied', 'Copied');
            copyBtn.classList.add('copied');
            setTimeout(function() {
              copyBtn.textContent = i18n('copy', 'Copy');
              copyBtn.classList.remove('copied');
            }, 1500);
          }
          e.preventDefault();
          return;
        }

        var anchor = target.closest('a[href^="#"]');
        if (anchor) {
          var rawHash = (anchor.getAttribute('href') || '').slice(1);
          if (rawHash) {
            var decoded = rawHash;
            try { decoded = decodeURIComponent(rawHash); } catch (_) {}
            var dest = document.getElementById(decoded) || document.getElementById(rawHash);
            if (dest) {
              dest.scrollIntoView({ behavior: 'smooth', block: 'start' });
              e.preventDefault();
              return;
            }
          }
        }

        var img = target.closest('img');
        var parentLink = img ? img.closest('a') : null;
        var linkHref = parentLink ? (parentLink.getAttribute('href') || '') : '';
        var isNoteAssetLink = linkHref.indexOf('lever-ws-link://') === 0 && (linkHref.indexOf('.assets%2F') !== -1 || linkHref.indexOf('.assets/') !== -1);
        if (img && (!parentLink || isNoteAssetLink) && !img.classList.contains('md-img-broken') && !img.classList.contains('md-mermaid-img')) {
          var rect = img.getBoundingClientRect();
          if (rect.height >= 48 || (img.naturalHeight || 0) >= 64) {
            var rawSrc = img.getAttribute('src') || img.currentSrc || img.src || '';
            if (rawSrc && !rawSrc.toLowerCase().endsWith('.svg') && rawSrc.toLowerCase().indexOf('image/svg+xml') === -1) {
              if (parentLink) e.preventDefault();
              window.webkit.messageHandlers.leverMd.postMessage({
                type: 'previewImage',
                src: rawSrc,
                alt: img.getAttribute('alt') || ''
              });
            }
          }
        }
      });
    })();
    """

    private static func escapeAttr(_ value: String) -> String {
        value
            .replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "\"", with: "&quot;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
    }

    private static func wrapDocument(bodyHTML: String, isDark: Bool, languageTag: String) -> String {
        let theme = isDark ? "dark" : "light"
        let lang = languageTag.isEmpty ? AppLocalization.shared.languageTag : languageTag
        let labelRendering = escapeAttr(L("正在渲染图表…", "Rendering diagram…"))
        let labelFailed = escapeAttr(L("图表语法无法渲染", "Unable to render diagram"))
        let labelDiagram = escapeAttr(L("图表", "Diagram"))
        let labelSource = escapeAttr(L("源码", "Source"))
        let labelExpand = escapeAttr(L("放大", "Expand"))
        let labelCopy = escapeAttr(L("复制", "Copy"))
        let labelCopied = escapeAttr(L("已复制", "Copied"))
        return """
        <!doctype html>
        <html lang="\(lang)" data-theme="\(theme)" data-label-rendering="\(labelRendering)" data-label-failed="\(labelFailed)" data-label-diagram="\(labelDiagram)" data-label-source="\(labelSource)" data-label-expand="\(labelExpand)" data-label-copy="\(labelCopy)" data-label-copied="\(labelCopied)">
        <head>
        <meta charset="utf-8">
        <meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src lever-ws: https: http: data:; media-src lever-ws: https: http: data:; style-src 'unsafe-inline'; font-src data: -apple-system;">
        <style>
        :root, html[data-theme="light"] {
          color-scheme: light;
          --bg: #ffffff;
          --bg-elevated: #f7f7f8;
          --bg-inset: #f0f0f2;
          --bg-pill: #eaecef;
          --ink: #111114;
          --ink-2: #52525b;
          --ink-3: #8a8a93;
          --line: rgba(0, 0, 0, 0.08);
          --line-strong: rgba(0, 0, 0, 0.14);
          --link: #2563eb;
          --note: #2563eb;
          --note-bg: rgba(37, 99, 235, 0.08);
          --tip: #10b981;
          --tip-bg: rgba(16, 185, 129, 0.09);
          --important: #7c3aed;
          --important-bg: rgba(124, 58, 237, 0.08);
          --warning: #d97706;
          --warning-bg: rgba(217, 119, 6, 0.09);
          --caution: #f43f3f;
          --caution-bg: rgba(244, 63, 63, 0.09);
          --mark-bg: rgba(250, 204, 21, 0.32);
          --table-fade: rgba(17, 17, 20, 0.10);
        }
        html[data-theme="dark"] {
          color-scheme: dark;
          --bg: #141417;
          --bg-elevated: #1a1a1e;
          --bg-inset: #222227;
          --bg-pill: #2a2a30;
          --ink: #f4f4f6;
          --ink-2: #a1a1aa;
          --ink-3: #71717a;
          --line: rgba(255, 255, 255, 0.09);
          --line-strong: rgba(255, 255, 255, 0.15);
          --link: #60a5fa;
          --note: #60a5fa;
          --note-bg: rgba(96, 165, 250, 0.12);
          --tip: #34d399;
          --tip-bg: rgba(52, 211, 153, 0.12);
          --important: #a78bfa;
          --important-bg: rgba(167, 139, 250, 0.12);
          --warning: #fbbf24;
          --warning-bg: rgba(251, 191, 36, 0.12);
          --caution: #ff453a;
          --caution-bg: rgba(255, 69, 58, 0.12);
          --mark-bg: rgba(250, 204, 21, 0.24);
          --table-fade: rgba(0, 0, 0, 0.52);
        }

        * { box-sizing: border-box; -webkit-tap-highlight-color: transparent; }

        html, body {
          margin: 0;
          padding: 0;
          background: var(--bg);
          color: var(--ink);
          font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC", "Helvetica Neue", sans-serif;
          font-size: 15px;
          line-height: 1.66;
          -webkit-font-smoothing: antialiased;
          -webkit-text-size-adjust: 100%;
          word-wrap: break-word;
          overflow-wrap: break-word;
        }

        article.md-root {
          padding: 16px 16px 40px;
          max-width: 820px;
          margin: 0 auto;
        }

        article.md-root > :first-child { margin-top: 0; }
        article.md-root > :last-child { margin-bottom: 0; }

        /* Headings */
        h1, h2, h3, h4, h5, h6 {
          margin: 1.35em 0 0.55em;
          font-weight: 650;
          line-height: 1.3;
          color: var(--ink);
          scroll-margin-top: 12px;
        }
        h1 { font-size: 1.52em; padding-bottom: 0.3em; border-bottom: 0.5px solid var(--line); }
        h2 { font-size: 1.28em; padding-bottom: 0.24em; border-bottom: 0.5px solid var(--line); }
        h3 { font-size: 1.12em; }
        h4 { font-size: 1.02em; }
        h5 { font-size: 0.94em; color: var(--ink-2); }
        h6 { font-size: 0.88em; color: var(--ink-3); }

        p { margin: 0 0 0.9em; }

        a {
          color: var(--link);
          text-decoration: none;
        }
        a:active { opacity: 0.7; }

        strong, b { font-weight: 600; }
        small { font-size: 0.85em; color: var(--ink-2); }
        mark {
          background: var(--mark-bg);
          color: var(--ink);
          padding: 0.08em 0.3em;
          border-radius: 4px;
        }
        del, s { color: var(--ink-3); }
        ins, u { text-decoration-thickness: 1px; text-underline-offset: 2px; }
        abbr[title] { text-decoration: underline dotted; }

        kbd {
          display: inline-block;
          padding: 0.14em 0.42em;
          font-family: ui-monospace, "SF Mono", Menlo, monospace;
          font-size: 0.82em;
          line-height: 1.25;
          color: var(--ink);
          background: var(--bg-elevated);
          border: 0.5px solid var(--line-strong);
          border-bottom-width: 1.5px;
          border-radius: 5px;
        }

        hr {
          border: none;
          border-top: 0.5px solid var(--line-strong);
          margin: 1.4em 0;
        }

        /* Alignment attributes from HTML tags */
        [align="center"] { text-align: center; }
        [align="right"] { text-align: right; }
        [align="left"] { text-align: left; }
        td[valign="top"], th[valign="top"] { vertical-align: top; }
        td[valign="middle"], th[valign="middle"] { vertical-align: middle; }
        td[valign="bottom"], th[valign="bottom"] { vertical-align: bottom; }

        /* Images & Media */
        img {
          max-width: 100%;
          height: auto;
          vertical-align: middle;
          border-radius: 6px;
        }
        p img {
          margin: 2.5px 1.5px;
        }
        p > img:only-child,
        p > picture:only-child > img {
          margin: 0;
        }
        a > img {
          border-radius: 4px;
        }
        img[align="left"] { float: left; margin: 0 14px 10px 0; }
        img[align="right"] { float: right; margin: 0 0 10px 14px; }
        picture { display: inline-block; max-width: 100%; }
        figure {
          margin: 1em 0;
          text-align: center;
        }
        figcaption {
          margin-top: 6px;
          font-size: 12.5px;
          color: var(--ink-3);
        }
        video, audio {
          max-width: 100%;
          border-radius: 8px;
          margin: 0.6em 0;
        }
        img.md-img-broken {
          display: inline-flex;
          align-items: center;
          min-height: 28px;
          padding: 4px 10px;
          font-size: 12px;
          color: var(--ink-3);
          background: var(--bg-inset);
          border: 0.5px dashed var(--line-strong);
          border-radius: 8px;
        }

        /* GitHub light/dark image fragment convention */
        html[data-theme="light"] img[src$="#gh-dark-mode-only"] { display: none; }
        html[data-theme="dark"] img[src$="#gh-light-mode-only"] { display: none; }

        /* Inline SVG safety sizing */
        svg {
          max-width: 100%;
          height: auto;
          vertical-align: middle;
        }

        /* Lists & Task Lists */
        ul, ol {
          margin: 0 0 0.95em;
          padding-left: 1.55em;
        }
        ul { list-style-type: disc; }
        ul ul { list-style-type: circle; }
        ul ul ul { list-style-type: square; }
        ol { list-style-type: decimal; }
        ol ol { list-style-type: lower-alpha; }
        li { margin: 0.28em 0; }
        li > ul, li > ol { margin-top: 0.25em; margin-bottom: 0.25em; }
        li:has(> input.md-task-checkbox),
        li:has(> p:first-child > input.md-task-checkbox) {
          list-style: none;
          margin-left: -1.35em;
        }
        input.md-task-checkbox {
          margin: 0 0.45em 0 0;
          vertical-align: -1px;
          accent-color: var(--ink);
        }

        dl { margin: 0 0 1em; }
        dt { font-weight: 600; margin-top: 0.6em; }
        dd { margin: 0.2em 0 0.5em 1.2em; color: var(--ink-2); }

        /* Blockquotes */
        blockquote {
          margin: 0.9em 0;
          padding: 0.15em 0 0.15em 12px;
          border-left: 3px solid var(--line-strong);
          color: var(--ink-2);
        }
        blockquote > :last-child { margin-bottom: 0; }

        /* GitHub Alerts */
        .md-alert {
          margin: 0.95em 0;
          padding: 10px 13px;
          border-radius: 10px;
          border-left: 3px solid var(--line-strong);
          background: var(--bg-elevated);
        }
        .md-alert > :last-child { margin-bottom: 0; }
        .md-alert-title {
          font-size: 12.5px;
          font-weight: 650;
          margin-bottom: 4px;
          letter-spacing: 0.01em;
        }
        .md-alert-note { border-left-color: var(--note); background: var(--note-bg); }
        .md-alert-note .md-alert-title { color: var(--note); }
        .md-alert-tip { border-left-color: var(--tip); background: var(--tip-bg); }
        .md-alert-tip .md-alert-title { color: var(--tip); }
        .md-alert-important { border-left-color: var(--important); background: var(--important-bg); }
        .md-alert-important .md-alert-title { color: var(--important); }
        .md-alert-warning { border-left-color: var(--warning); background: var(--warning-bg); }
        .md-alert-warning .md-alert-title { color: var(--warning); }
        .md-alert-caution { border-left-color: var(--caution); background: var(--caution-bg); }
        .md-alert-caution .md-alert-title { color: var(--caution); }

        /* Collapsible <details> */
        details {
          margin: 0.95em 0;
          padding: 10px 13px;
          background: var(--bg-elevated);
          border: 0.5px solid var(--line-strong);
          border-radius: 11px;
        }
        summary {
          cursor: pointer;
          font-weight: 600;
          color: var(--ink);
          list-style: none;
          display: flex;
          align-items: center;
          gap: 6px;
        }
        summary::-webkit-details-marker { display: none; }
        summary::before {
          content: "▸";
          display: inline-block;
          width: 12px;
          font-size: 13px;
          line-height: 1;
          color: var(--ink-3);
          transition: transform 0.15s ease;
        }
        details[open] > summary::before {
          transform: rotate(90deg);
        }
        details[open] > summary {
          margin-bottom: 10px;
          padding-bottom: 8px;
          border-bottom: 0.5px solid var(--line);
        }
        details > :last-child { margin-bottom: 0; }

        /* Inline & Block Code */
        code {
          font-family: ui-monospace, "SF Mono", Menlo, monospace;
          font-size: 0.87em;
          padding: 0.14em 0.38em;
          background: var(--bg-inset);
          border-radius: 5px;
        }
        pre {
          margin: 0;
          padding: 11px 12px;
          overflow-x: auto;
          -webkit-overflow-scrolling: touch;
          font-family: ui-monospace, "SF Mono", Menlo, monospace;
          font-size: 12.5px;
          line-height: 1.55;
        }
        pre code {
          padding: 0;
          background: transparent;
          border-radius: 0;
          font-size: inherit;
          white-space: pre;
        }
        .md-code-block {
          margin: 0.9em 0;
          background: var(--bg-inset);
          border: 0.5px solid var(--line-strong);
          border-radius: 11px;
          overflow: hidden;
        }
        .md-code-header {
          display: flex;
          align-items: center;
          justify-content: space-between;
          padding: 6px 11px;
          background: var(--bg-pill);
          border-bottom: 0.5px solid var(--line);
        }
        .md-code-lang {
          font-family: ui-monospace, "SF Mono", Menlo, monospace;
          font-size: 11px;
          font-weight: 500;
          color: var(--ink-3);
        }
        .md-code-actions {
          display: flex;
          align-items: center;
          gap: 6px;
        }
        .md-code-action, .md-code-copy {
          font-size: 11.5px;
          font-weight: 500;
          color: var(--ink-2);
          padding: 2px 6px;
          border-radius: 5px;
          cursor: pointer;
          user-select: none;
          -webkit-user-select: none;
        }
        .md-code-copy.copied {
          color: var(--tip);
        }

        /* Mermaid Diagrams */
        .md-mermaid-block {
          background: var(--bg);
        }
        .md-mermaid-block:not(.md-mermaid-show-source) pre {
          display: none;
        }
        .md-mermaid-block.md-mermaid-show-source .md-mermaid-stage {
          display: none;
        }
        .md-mermaid-block:not(.md-mermaid-ready) .md-mermaid-expand {
          display: none;
        }
        .md-mermaid-stage {
          padding: 12px;
          overflow-x: auto;
          -webkit-overflow-scrolling: touch;
          text-align: center;
          font-size: 12.5px;
          color: var(--ink-3);
          background: var(--bg);
        }
        .md-mermaid-img {
          display: block;
          margin: 0 auto;
          max-width: 100%;
          height: auto;
          border-radius: 0;
        }

        /* Tables (Markdown GFM & HTML <table>) */
        .md-table-frame {
          position: relative;
          margin: 0.95em 0;
          border: 0.5px solid var(--line-strong);
          border-radius: 10px;
          background: var(--bg);
          overflow: hidden;
        }
        .md-table-frame::before,
        .md-table-frame::after {
          content: "";
          position: absolute;
          top: 0;
          bottom: 0;
          z-index: 2;
          width: 22px;
          pointer-events: none;
          opacity: 0;
          transition: opacity 150ms ease;
        }
        .md-table-frame::before {
          left: 0;
          background: linear-gradient(to right, var(--table-fade), transparent);
        }
        .md-table-frame::after {
          right: 0;
          background: linear-gradient(to left, var(--table-fade), transparent);
        }
        .md-table-frame[data-scroll-left]::before,
        .md-table-frame[data-scroll-right]::after {
          opacity: 1;
        }
        .md-table-wrap {
          margin: 0.95em 0;
          overflow-x: auto;
          overflow-y: hidden;
          -webkit-overflow-scrolling: touch;
          overscroll-behavior-x: contain;
          border: 0.5px solid var(--line-strong);
          border-radius: 10px;
          background: var(--bg);
        }
        .md-table-frame > .md-table-wrap {
          margin: 0;
          border: none;
          border-radius: 0;
          background: transparent;
        }
        table {
          width: 100%;
          min-width: max(100%, var(--table-min-width, 0px));
          border-collapse: collapse;
          font-size: 13.5px;
          font-variant-numeric: tabular-nums;
          line-height: 1.55;
        }
        table[data-sized] {
          table-layout: fixed;
        }
        th, td {
          min-width: 6em;
          padding: 8px 10px;
          border-bottom: 0.5px solid var(--line);
          border-right: 0.5px solid var(--line);
          text-align: left;
          vertical-align: top;
          white-space: normal;
          overflow-wrap: break-word;
        }
        th[width], td[width] {
          min-width: 0;
        }
        table[data-sized] th,
        table[data-sized] td {
          min-width: 3.5em;
        }
        th {
          text-wrap: balance;
        }
        th:last-child, td:last-child { border-right: none; }
        table > tbody:last-child > tr:last-child > td,
        table > tbody:last-child > tr:last-child > th,
        table > tfoot:last-child > tr:last-child > td,
        table > tfoot:last-child > tr:last-child > th,
        table > tr:last-child > td,
        table > tr:last-child > th,
        table > thead:last-child > tr:last-child > th,
        table > thead:last-child > tr:last-child > td {
          border-bottom: none;
        }
        thead th {
          background: var(--bg-inset);
          border-bottom-color: var(--line-strong);
          font-weight: 600;
          color: var(--ink);
        }
        td code, th code {
          font-size: 0.88em;
          overflow-wrap: anywhere;
        }
        td a, th a {
          overflow-wrap: anywhere;
        }
        td pre, th pre {
          max-width: 100%;
        }
        td > :first-child, th > :first-child { margin-top: 0; }
        td > :last-child, th > :last-child { margin-bottom: 0; }

        /* Frontmatter Header */
        .md-frontmatter {
          margin: 0 0 16px;
          padding: 10px 12px;
          background: var(--bg-elevated);
          border: 0.5px solid var(--line);
          border-radius: 10px;
          font-size: 12.5px;
        }
        .md-fm-row {
          display: flex;
          gap: 10px;
          padding: 2.5px 0;
        }
        .md-fm-key {
          color: var(--ink-3);
          font-weight: 500;
          min-width: 72px;
          flex-shrink: 0;
        }
        .md-fm-val {
          color: var(--ink-2);
          word-break: break-word;
        }

        /* Footnotes */
        .footnotes {
          margin-top: 2em;
          padding-top: 1em;
          border-top: 0.5px solid var(--line);
          font-size: 13px;
          color: var(--ink-2);
        }
        </style>
        </head>
        <body>
        <article class="md-root">
        \(bodyHTML)
        </article>
        </body>
        </html>
        """
    }
}
