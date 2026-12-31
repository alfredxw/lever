import SwiftUI
import Textual
import UIKit
import WebKit

struct WorkspaceLiveFileSignal: Equatable, Sendable {
    var version: Int = 0
    var rootId: String? = nil
    var paths: Set<String> = []
    var overflow: Bool = false

    func affects(rootId targetRootId: String, filePath: String) -> Bool {
        guard version > 0 else { return false }
        if overflow { return true }
        if let rootId, !rootId.isEmpty, rootId != targetRootId { return false }
        if paths.contains(filePath) { return true }
        let trimmed = filePath.hasPrefix("./") ? String(filePath.dropFirst(2)) : filePath
        return paths.contains(trimmed)
    }
}

struct WorkspaceFileView: View {
    let device: DeviceInfo
    let agentId: String
    let root: WorkspaceRoot
    let filePath: String
    var sessionId: String? = nil
    var highlightLine: Int? = nil
    var initialHTMLPreview: Bool = false
    var liveSignal: WorkspaceLiveFileSignal = WorkspaceLiveFileSignal()
    var onOpenFile: ((String, Int?) -> Void)? = nil
    var onOpenDirectory: ((String) -> Void)? = nil

    @Environment(\.colorScheme) private var colorScheme
    @AppStorage("lever.file.wordWrap") private var wordWrap = true
    @State private var fileKind: WorkspaceFileKind
    @State private var content: WorkspaceFileContent?
    @State private var contentRevision = 0
    @State private var image: UIImage?
    @State private var tempFileURL: URL?
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var retryToken = 0

    // Display & edit modes
    @State private var markdownPreviewMode = true
    @State private var htmlPreviewMode: Bool
    @State private var svgPreviewMode = true
    @State private var htmlViewport = HTMLPreviewViewportState()
    @State private var htmlZoom = HTMLPreviewZoomController()
    @State private var showFullScreenHTML = false
    @State private var htmlExportURL: URL?
    @State private var isEditing = false
    @State private var draftText = ""
    @State private var isSaving = false
    @State private var showLineNumbers: Bool
    @State private var zoomed = false
    @State private var presentedWebURL: PresentedWebURL?
    @State private var toastMessage: String?
    @State private var alertMessage: String?
    @State private var showDiscardAlert = false
    @State private var showConflictAlert = false

    private var fileName: String {
        (filePath as NSString).lastPathComponent
    }

    private var isHost: Bool {
        root.isHost
    }

    private var isReadOnly: Bool {
        isHost || device.node?.readOnlyFs == true
    }

    private var canEdit: Bool {
        guard !isReadOnly, let content, !content.truncated else { return false }
        return fileKind == .text || fileKind == .markdown || fileKind == .html || fileKind == .svg
    }

    private var isShowingCodeSource: Bool {
        guard content != nil, !isEditing else { return false }
        if fileKind == .markdown && markdownPreviewMode { return false }
        if fileKind == .html && htmlPreviewMode { return false }
        if fileKind == .svg && svgPreviewMode { return false }
        return fileKind == .text || fileKind == .markdown || fileKind == .html || fileKind == .svg
    }

    private var hasUnsavedChanges: Bool {
        isEditing && draftText != (content?.content ?? "")
    }

    init(
        device: DeviceInfo,
        agentId: String,
        root: WorkspaceRoot,
        filePath: String,
        sessionId: String? = nil,
        highlightLine: Int? = nil,
        initialHTMLPreview: Bool = false,
        liveSignal: WorkspaceLiveFileSignal = WorkspaceLiveFileSignal(),
        onOpenFile: ((String, Int?) -> Void)? = nil,
        onOpenDirectory: ((String) -> Void)? = nil
    ) {
        self.device = device
        self.agentId = agentId
        self.root = root
        self.filePath = filePath
        self.sessionId = sessionId
        self.highlightLine = highlightLine
        self.initialHTMLPreview = initialHTMLPreview
        self.liveSignal = liveSignal
        self.onOpenFile = onOpenFile
        self.onOpenDirectory = onOpenDirectory
        let kind = WorkspaceFileKind.classify(path: filePath)
        _fileKind = State(initialValue: kind)
        _showLineNumbers = State(initialValue: highlightLine != nil)
        // If a specific line is requested (e.g. README.md#L42), open in source mode so the line highlight is visible.
        _markdownPreviewMode = State(initialValue: highlightLine == nil)
        _htmlPreviewMode = State(initialValue: kind == .html && highlightLine == nil && initialHTMLPreview)
        _svgPreviewMode = State(initialValue: highlightLine == nil)
    }

    var body: some View {
        ZStack(alignment: .bottom) {
            Group {
                if isLoading {
                    VStack(spacing: 10) {
                        ProgressView()
                            .tint(LeverTheme.inkSecondary)
                        Text(L("正在读取文件…", "Loading file…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else if let errorMessage {
                    VStack(spacing: 12) {
                        Image(systemName: "exclamationmark.triangle")
                            .font(.system(size: 26, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(errorMessage)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        HStack(spacing: 10) {
                            Button {
                                Haptics.light()
                                retryToken &+= 1
                            } label: {
                                Text(L("重试", "Retry"))
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.surface)
                                    .padding(.horizontal, 18)
                                    .frame(height: 34)
                                    .background(LeverTheme.inkPrimary, in: Capsule())
                            }
                            .buttonStyle(.plain)

                            if isHost {
                                Button {
                                    UIPasteboard.general.string = filePath
                                    Haptics.light()
                                    showToast(L("已复制文件路径", "File path copied"))
                                } label: {
                                    Text(L("复制路径", "Copy Path"))
                                        .font(.system(size: 13.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .padding(.horizontal, 16)
                                        .frame(height: 34)
                                        .background(LeverTheme.surfaceElevated, in: Capsule())
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    fileBody
                }
            }

            if let toastMessage {
                Text(toastMessage)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(LeverTheme.inkPrimary.opacity(0.92), in: Capsule())
                    .padding(.bottom, 18)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .navigationTitle(fileName)
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden(isEditing)
        .interactiveDismissDisabled(hasUnsavedChanges)
        .toolbar {
            if isEditing {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) {
                        if hasUnsavedChanges {
                            showDiscardAlert = true
                        } else {
                            isEditing = false
                        }
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                }
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        Task { await saveFile() }
                    } label: {
                        if isSaving {
                            ProgressView().scaleEffect(0.75)
                        } else {
                            Text(L("保存", "Save"))
                                .fontWeight(.semibold)
                        }
                    }
                    .disabled(!hasUnsavedChanges || isSaving)
                    .foregroundStyle(hasUnsavedChanges ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                }
            } else {
                ToolbarItemGroup(placement: .primaryAction) {
                    if fileKind == .markdown, content != nil {
                        Button {
                            Haptics.light()
                            markdownPreviewMode.toggle()
                        } label: {
                            Image(systemName: markdownPreviewMode ? "chevron.left.forwardslash.chevron.right" : "doc.richtext")
                                .font(.system(size: 14, weight: .medium))
                        }
                        .accessibilityLabel(markdownPreviewMode ? L("查看源码", "View source") : L("渲染预览", "Rendered preview"))
                    } else if fileKind == .html, content != nil {
                        if htmlPreviewMode {
                            Button {
                                Haptics.light()
                                showFullScreenHTML = true
                            } label: {
                                Image(systemName: "arrow.up.left.and.arrow.down.right")
                                    .font(.system(size: 13.5, weight: .medium))
                            }
                            .accessibilityLabel(L("全屏预览 HTML", "Full-screen HTML preview"))
                        }
                        Button {
                            Haptics.light()
                            htmlPreviewMode.toggle()
                        } label: {
                            Image(systemName: htmlPreviewMode ? "chevron.left.forwardslash.chevron.right" : "eye")
                                .font(.system(size: 14, weight: .medium))
                        }
                        .accessibilityLabel(htmlPreviewMode ? L("查看源码", "View source") : L("预览 HTML", "Preview HTML"))
                    } else if fileKind == .svg, content != nil {
                        Button {
                            Haptics.light()
                            svgPreviewMode.toggle()
                        } label: {
                            Image(systemName: svgPreviewMode ? "chevron.left.forwardslash.chevron.right" : "eye")
                                .font(.system(size: 14, weight: .medium))
                        }
                        .accessibilityLabel(svgPreviewMode ? L("查看 SVG 源码", "View SVG source") : L("预览 SVG", "Preview SVG"))
                    }

                    if canEdit {
                        Button {
                            Haptics.light()
                            draftText = content?.content ?? ""
                            markdownPreviewMode = false
                            htmlPreviewMode = false
                            svgPreviewMode = false
                            isEditing = true
                        } label: {
                            Image(systemName: "pencil")
                                .font(.system(size: 14, weight: .medium))
                        }
                        .accessibilityLabel(L("编辑文件", "Edit file"))
                    }

                    fileMoreMenu
                }
            }
        }
        .task(id: retryToken) {
            await loadFile()
        }
        .onChange(of: liveSignal) { _, next in
            guard !isHost, next.affects(rootId: root.id, filePath: filePath) else { return }
            if hasUnsavedChanges {
                toastMessage = L("文件已在磁盘更新，请重新加载或保存副本", "File changed on disk — reload before saving")
                return
            }
            guard !isEditing, !isSaving else { return }
            Task { await loadFile(silent: true) }
        }
        .onDisappear {
            let dirToRemove = tempFileURL?.deletingLastPathComponent()
            let exportToRemove = htmlExportURL
            htmlExportURL = nil
            if dirToRemove != nil || exportToRemove != nil {
                DispatchQueue.global(qos: .utility).async {
                    if let dirToRemove {
                        try? FileManager.default.removeItem(at: dirToRemove)
                    }
                    HTMLPreviewTempFile.remove(exportToRemove)
                }
            }
        }
        .task(id: "\(fileKind == .html)|\(contentRevision)") {
            HTMLPreviewTempFile.remove(htmlExportURL)
            htmlExportURL = nil
            guard fileKind == .html, let text = content?.content else { return }
            let name = fileName
            let written = await Task.detached(priority: .utility) {
                HTMLPreviewTempFile.write(text, suggestedName: name)
            }.value
            guard !Task.isCancelled else {
                HTMLPreviewTempFile.remove(written)
                return
            }
            htmlExportURL = written
        }
        .fullScreenCover(isPresented: $showFullScreenHTML) {
            if let current = content {
                FullScreenHTMLPreviewSheet(
                    title: fileName,
                    displayPath: filePath,
                    currentPath: filePath,
                    assetContext: HTMLPreviewAssetContext(device: device.id, agentId: agentId, root: root),
                    html: current.content,
                    initialViewport: htmlViewport,
                    onReload: {
                        let path = isHost
                            ? WorkspaceAPI.hostFilePath(device: device.id, path: filePath)
                            : WorkspaceAPI.agentPath(
                                device: device.id,
                                agent: agentId,
                                resource: "file",
                                query: [("root", root.id), ("path", filePath)],
                                sessionId: sessionId
                            )
                        let loaded: WorkspaceFileContent = try await LeverBridge.shared.request("GET", path: path)
                        content = loaded
                        contentRevision &+= 1
                        draftText = loaded.content
                        return loaded.content
                    },
                    onNavigateHTML: { nextPath, _ in
                        onOpenFile?(nextPath, nil)
                    }
                )
            }
        }
        .alert(L("放弃未保存的修改？", "Discard unsaved changes?"), isPresented: $showDiscardAlert) {
            Button(L("继续编辑", "Keep Editing"), role: .cancel) {}
            Button(L("放弃修改", "Discard"), role: .destructive) {
                isEditing = false
                draftText = content?.content ?? ""
            }
        } message: {
            Text(L("当前文件的修改尚未保存到电脑端。", "Changes to this file haven't been saved to Desktop yet."))
        }
        .alert(L("文件已被修改", "File Modified Externally"), isPresented: $showConflictAlert) {
            Button(L("保留当前编辑", "Keep My Edits"), role: .cancel) {}
            Button(L("重新加载最新版本", "Reload Latest"), role: .destructive) {
                isEditing = false
                retryToken &+= 1
            }
        } message: {
            Text(L("电脑端该文件已被其他程序更新，重新加载后可基于最新版本继续编辑。", "This file was modified by another program on Desktop. Reload to continue editing from the latest version."))
        }
        .alert(L("文件操作", "File Operation"), isPresented: Binding(get: { alertMessage != nil }, set: { if !$0 { alertMessage = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(alertMessage ?? "")
        }
        .inAppWebSheet(url: $presentedWebURL)
    }

    // MARK: - Body Dispatch

    @ViewBuilder
    private var fileBody: some View {
        if isEditing {
            NativeCodeEditorView(text: $draftText)
                .background(LeverTheme.surface)
                .ignoresSafeArea(.container, edges: .bottom)
        } else if fileKind == .image, let image {
            ZoomImage(image: image, zoomed: $zoomed)
                .background(LeverTheme.canvas)
        } else if fileKind == .quickLook, let tempFileURL {
            FileQuickLook(url: tempFileURL)
                .ignoresSafeArea(.container, edges: .bottom)
        } else if let content {
            VStack(spacing: 0) {
                if content.truncated {
                    HStack(spacing: 6) {
                        Image(systemName: "info.circle")
                            .font(.system(size: 12))
                        Text(L("文件较大，当前仅显示前段内容（只读）", "Large file — showing the beginning only (read-only)"))
                            .font(.system(size: 12))
                        Spacer()
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(LeverTheme.surfaceElevated)
                    .overlay(alignment: .bottom) {
                        Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    }
                }

                if fileKind == .markdown && markdownPreviewMode {
                    WorkspaceMarkdownPreview(
                        device: device,
                        agentId: agentId,
                        root: root,
                        filePath: filePath,
                        markdown: content.content,
                        reloadToken: retryToken,
                        allowHostPaths: device.supportsHostFiles,
                        onOpenFile: onOpenFile,
                        onToast: { msg in showToast(msg) }
                    )
                } else if fileKind == .html && htmlPreviewMode {
                    let mode = htmlViewport.resolvedMode(for: content.content)
                    SandboxedInteractiveHTMLWebView(
                        html: content.content,
                        isDark: colorScheme == .dark,
                        currentPath: filePath,
                        assetContext: HTMLPreviewAssetContext(device: device.id, agentId: agentId, root: root),
                        reloadToken: retryToken,
                        isFullScreen: true,
                        viewportMode: mode,
                        allowAutoPromoteToDesktop: htmlViewport.isAutoMode,
                        allowAutoExpandDesktopWidth: htmlViewport.canAutoExpandDesktopWidth,
                        zoomController: htmlZoom,
                        onAutoDetectDesktopWidth: { detectedWidth in
                            htmlViewport.recordRuntimeDesktopWidth(detectedWidth)
                        },
                        onOpenWebURL: { url in
                            if let web = PresentedWebURL(url: url) {
                                Haptics.light()
                                presentedWebURL = web
                            }
                        },
                        onNavigateHTML: { nextPath, _ in
                            Haptics.light()
                            if nextPath == filePath {
                                htmlViewport.resetForReload()
                                retryToken += 1
                            } else {
                                onOpenFile?(nextPath, nil)
                            }
                        }
                    )
                    .ignoresSafeArea(.container, edges: .bottom)
                } else if fileKind == .svg && svgPreviewMode {
                    SandboxedSVGPreview(svg: content.content, isDark: colorScheme == .dark)
                        .ignoresSafeArea(.container, edges: .bottom)
                } else {
                    codeViewer(content.content)
                }
            }
        }
    }

    @ViewBuilder
    private func codeViewer(_ text: String) -> some View {
        let isLarge = text.utf8.count > 60_000 || text.components(separatedBy: "\n").count > 1200
        if showLineNumbers || highlightLine != nil || isLarge {
            LineNumberedCodeView(
                text: text,
                wordWrap: wordWrap,
                showLineNumbers: showLineNumbers || highlightLine != nil,
                highlightLine: highlightLine
            )
        } else {
            HighlightedCodeView(
                text: text,
                language: WorkspaceFileKind.syntaxLanguage(for: filePath),
                wordWrap: wordWrap
            )
        }
    }

    @ViewBuilder
    private var fileMoreMenu: some View {
        Menu {
            if let content {
                Button {
                    UIPasteboard.general.string = content.content
                    Haptics.light()
                    showToast(L("已复制文件内容", "File content copied"))
                } label: {
                    Label(L("复制全部内容", "Copy All"), systemImage: "doc.on.doc")
                }

                Button {
                    UIPasteboard.general.string = filePath
                    Haptics.light()
                    showToast(isHost ? L("已复制文件路径", "File path copied") : L("已复制相对路径", "Relative path copied"))
                } label: {
                    Label(L("复制路径", "Copy Path"), systemImage: "link")
                }

                if fileKind == .html && htmlPreviewMode {
                    HTMLPreviewViewportMenuItems(
                        html: content.content,
                        viewport: $htmlViewport,
                        zoomController: htmlZoom
                    )

                    Divider()
                }

                if isShowingCodeSource {
                    Divider()

                    Toggle(isOn: $wordWrap) {
                        Label(L("自动换行", "Word Wrap"), systemImage: "text.alignleft")
                    }

                    Toggle(isOn: $showLineNumbers) {
                        Label(L("显示行号", "Show Line Numbers"), systemImage: "list.number")
                    }
                }
            }

            if fileKind == .image, let tempFileURL {
                Button {
                    Task { await saveImageToPhotos(tempFileURL) }
                } label: {
                    Label(L("保存到相册", "Save to Photos"), systemImage: "square.and.arrow.down")
                }
            }

            if let shareURL = tempFileURL ?? htmlExportURL {
                ShareLink(item: shareURL) {
                    Label(L("分享文件", "Share File"), systemImage: "square.and.arrow.up")
                }
            } else if let content {
                ShareLink(item: content.content) {
                    Label(L("分享文本", "Share Text"), systemImage: "square.and.arrow.up")
                }
            }

            Divider()

            Button {
                Haptics.light()
                WorkspaceAssetCache.shared.removeAll()
                htmlViewport.resetForReload()
                retryToken &+= 1
            } label: {
                Label(L("重新加载", "Reload"), systemImage: "arrow.clockwise")
            }
        } label: {
            Image(systemName: "ellipsis.circle")
                .font(.system(size: 15, weight: .medium))
        }
        .foregroundStyle(LeverTheme.inkPrimary)
    }

    // MARK: - Networking

    private func loadFile(silent: Bool = false) async {
        if !silent {
            isLoading = true
            errorMessage = nil
        }
        do {
            if fileKind == .image || fileKind == .quickLook {
                try await loadBinaryFile()
            } else {
                do {
                    let path = isHost
                        ? WorkspaceAPI.hostFilePath(device: device.id, path: filePath)
                        : WorkspaceAPI.agentPath(
                            device: device.id,
                            agent: agentId,
                            resource: "file",
                            query: [("root", root.id), ("path", filePath)],
                            sessionId: sessionId
                        )
                    let loaded: WorkspaceFileContent = try await LeverBridge.shared.request("GET", path: path)
                    guard !Task.isCancelled else { return }
                    if content?.version != loaded.version || content?.content != loaded.content {
                        content = loaded
                        contentRevision &+= 1
                        if !isEditing {
                            draftText = loaded.content
                        }
                    }
                } catch let LeverCoreError.http(code, _) where code == 400 {
                    // Check if the path is actually a directory (e.g. a chat link without trailing slash).
                    if let onOpenDirectory {
                        let dirPath = isHost
                            ? WorkspaceAPI.hostFilesPath(device: device.id, path: filePath)
                            : WorkspaceAPI.agentPath(
                                device: device.id,
                                agent: agentId,
                                resource: "files",
                                query: [("root", root.id), ("path", filePath)],
                                sessionId: sessionId
                            )
                        if let _: [WorkspaceFileEntry] = try? await LeverBridge.shared.request("GET", path: dirPath) {
                            guard !Task.isCancelled else { return }
                            onOpenDirectory(filePath)
                            return
                        }
                    }
                    // Server rejected non-UTF8 / binary file for text read — transparently fall back to binary QuickLook!
                    fileKind = .quickLook
                    try await loadBinaryFile()
                }
            }
            if !Task.isCancelled {
                isLoading = false
            }
        } catch let LeverCoreError.http(code, _) where isHost && code == 404 {
            if !Task.isCancelled {
                errorMessage = L("文件不存在，或属于受保护路径暂不支持远程读取", "File does not exist or is in a protected path that cannot be read remotely")
                isLoading = false
            }
        } catch {
            if !Task.isCancelled {
                errorMessage = error.localizedDescription
                isLoading = false
            }
        }
    }

    private func loadBinaryFile() async throws {
        let binaryPath = isHost
            ? WorkspaceAPI.rawHostFileBinaryPath(device: device.id, path: filePath)
            : WorkspaceAPI.rawFileBinaryPath(
                device: device.id,
                agent: agentId,
                rootId: root.id,
                path: filePath,
                sessionId: sessionId
            )
        let data = try await LeverBridge.shared.fetchBinary(binaryPath)
        try Task.checkCancellation()
        if fileKind == .image, let decoded = UIImage(data: data) {
            image = decoded
        } else if fileKind == .image {
            fileKind = .quickLook
        }
        let targetName = fileName
        let localURL = try await Task.detached {
            try Self.writeTemporaryFile(data, named: targetName)
        }.value
        guard !Task.isCancelled else {
            try? FileManager.default.removeItem(at: localURL.deletingLastPathComponent())
            return
        }
        if let old = tempFileURL {
            try? FileManager.default.removeItem(at: old.deletingLastPathComponent())
        }
        tempFileURL = localURL
    }

    private func saveFile() async {
        guard let current = content, !isSaving else { return }
        isSaving = true
        defer { isSaving = false }
        do {
            let path = WorkspaceAPI.agentPath(
                device: device.id,
                agent: agentId,
                resource: "file",
                query: [("root", root.id), ("path", filePath)],
                sessionId: sessionId
            )
            let body = WorkspaceFileWriteRequest(
                content: draftText,
                version: current.version,
                rootPath: root.path
            )
            let saved: WorkspaceFileContent = try await LeverBridge.shared.request("PUT", path: path, body: body)
            content = saved
            contentRevision &+= 1
            draftText = saved.content
            isEditing = false
            Haptics.success()
            showToast(L("已保存到电脑", "Saved to Desktop"))
        } catch let LeverCoreError.http(code, _) where code == 409 {
            showConflictAlert = true
        } catch {
            alertMessage = L("保存失败：\(error.localizedDescription)", "Save failed: \(error.localizedDescription)")
        }
    }

    private func saveImageToPhotos(_ fileURL: URL) async {
        do {
            try await PhotoLibrarySaver.save(fileURL: fileURL)
            Haptics.success()
            showToast(L("已保存到相册", "Saved to Photos"))
        } catch {
            alertMessage = error.localizedDescription
        }
    }

    private func showToast(_ text: String) {
        withAnimation(.easeOut(duration: 0.2)) {
            toastMessage = text
        }
        Task {
            try? await Task.sleep(for: .seconds(2))
            withAnimation(.easeOut(duration: 0.2)) {
                if toastMessage == text { toastMessage = nil }
            }
        }
    }

    private nonisolated static func writeTemporaryFile(_ data: Data, named: String) throws -> URL {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
        let base = (named as NSString).lastPathComponent
        let safe = ["", ".", "..", "/"].contains(base) ? "file" : base
        let url = dir.appendingPathComponent(safe)
        try data.write(to: url, options: [.atomic, .completeFileProtection])
        return url
    }
}

// MARK: - Prism Syntax-Highlighted Full-Bleed Code View (Textual)

private struct PreparedCodeMarkup: MarkupParser {
    let source: String
    let value: AttributedString
    func attributedString(for input: String) throws -> AttributedString { value }
}

private struct HighlightedCodeView: View {
    let text: String
    let language: String
    let wordWrap: Bool

    @State private var prepared: PreparedCodeMarkup?

    private struct ParseKey: Hashable {
        let text: String
        let language: String
    }

    var body: some View {
        ScrollView(.vertical) {
            if let prepared {
                StructuredText(prepared.source, parser: prepared)
                    .font(.system(size: 13, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .textual.highlighterTheme(Self.theme)
                    .textual.codeBlockStyle(FullBleedCodeBlockStyle(wordWrap: wordWrap))
                    .textual.textSelection(.enabled)
                    .hardenEmbeddedTextSelectionForScrolling()
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                Text(verbatim: text)
                    .font(.system(size: 13, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
            }
        }
        .background(LeverTheme.surface)
        .task(id: ParseKey(text: text, language: language)) {
            let sourceText = text
            let lang = language
            let work = Task.detached(priority: .userInitiated) { () -> PreparedCodeMarkup? in
                let longest = sourceText
                    .components(separatedBy: .newlines)
                    .map { $0.prefix(while: { $0 == "~" }).count }
                    .max() ?? 0
                let fence = String(repeating: "~", count: max(3, longest + 1))
                let fenced = "\(fence)\(lang)\n\(sourceText)\n\(fence)"
                try Task.checkCancellation()
                guard let parsed = try? AttributedString(markdown: fenced, including: \.textual) else {
                    return nil
                }
                return PreparedCodeMarkup(source: fenced, value: parsed)
            }
            let result = await withTaskCancellationHandler { try? await work.value } onCancel: { work.cancel() }
            if !Task.isCancelled {
                prepared = result
            }
        }
    }

    private static let theme = StructuredText.HighlighterTheme(
        foregroundColor: .init(LeverTheme.inkPrimary),
        backgroundColor: .init(LeverTheme.surface),
        tokenProperties: [
            .keyword: AnyTextProperty(.fontWeight(.semibold)),
            .comment: AnyTextProperty(.foregroundColor(LeverTheme.inkTertiary)),
            .string: AnyTextProperty(.foregroundColor(LeverTheme.inkSecondary)),
            "inserted": AnyTextProperty(.foregroundColor(LeverTheme.runningEmerald)),
            "deleted": AnyTextProperty(.foregroundColor(LeverTheme.unreadRed)),
        ]
    )
}

private struct FullBleedCodeBlockStyle: StructuredText.CodeBlockStyle {
    let wordWrap: Bool

    func makeBody(configuration: Configuration) -> some View {
        if wordWrap {
            configuration.label
                .textual.lineSpacing(.fontScaled(0.28))
                .monospaced()
                .multilineTextAlignment(.leading)
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 14)
                .padding(.vertical, 12)
        } else {
            Overflow { state in
                configuration.label
                    .textual.lineSpacing(.fontScaled(0.28))
                    .monospaced()
                    .multilineTextAlignment(.leading)
                    .fixedSize(horizontal: true, vertical: true)
                    .frame(minWidth: state.containerWidth, alignment: .leading)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
            }
        }
    }
}

// MARK: - Fast LazyVStack Line-Numbered Code View (Large Files & Search Jump)

private struct LineNumberedCodeView: View {
    let text: String
    let wordWrap: Bool
    let showLineNumbers: Bool
    let highlightLine: Int?

    private var lines: [String] {
        text.replacingOccurrences(of: "\r\n", with: "\n").components(separatedBy: "\n")
    }

    var body: some View {
        let allLines = lines
        let gutterDigits = max(2, String(allLines.count).count)
        let gutterWidth = CGFloat(gutterDigits) * 8 + 14

        ScrollViewReader { proxy in
            Group {
                if wordWrap {
                    ScrollView(.vertical) {
                        linesStack(allLines, gutterWidth: gutterWidth, wrap: true)
                    }
                } else {
                    ScrollView([.vertical, .horizontal]) {
                        linesStack(allLines, gutterWidth: gutterWidth, wrap: false)
                            .frame(minWidth: UIScreen.main.bounds.width, alignment: .leading)
                    }
                }
            }
            .background(LeverTheme.surface)
            .onAppear {
                if let target = highlightLine, target >= 1, target <= allLines.count {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                        withAnimation(.easeOut(duration: 0.2)) {
                            proxy.scrollTo(target, anchor: .center)
                        }
                    }
                }
            }
        }
    }

    private func linesStack(_ allLines: [String], gutterWidth: CGFloat, wrap: Bool) -> some View {
        LazyVStack(alignment: .leading, spacing: 0) {
            ForEach(Array(allLines.enumerated()), id: \.offset) { idx, line in
                let number = idx + 1
                let isHit = highlightLine == number
                HStack(alignment: .top, spacing: 0) {
                    if showLineNumbers {
                        Text("\(number)")
                            .font(.system(size: 11, design: .monospaced).monospacedDigit())
                            .foregroundStyle(isHit ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                            .frame(width: gutterWidth, alignment: .trailing)
                            .padding(.trailing, 10)
                            .padding(.vertical, 2.5)
                    }

                    Text(verbatim: line.isEmpty ? " " : line)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .fixedSize(horizontal: !wrap, vertical: true)
                        .frame(maxWidth: wrap ? .infinity : nil, alignment: .leading)
                        .textSelection(.enabled)
                        .padding(.leading, showLineNumbers ? 0 : 14)
                        .padding(.trailing, 14)
                        .padding(.vertical, 2.5)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(isHit ? LeverTheme.approvalAmberSoft : Color.clear)
                .id(number)
            }
        }
        .padding(.vertical, 10)
    }
}

// MARK: - Native UIKit Monospace Code Editor

private struct NativeCodeEditorView: UIViewRepresentable {
    @Binding var text: String

    func makeCoordinator() -> Coordinator {
        Coordinator(text: $text)
    }

    func makeUIView(context: Context) -> UITextView {
        let tv = UITextView()
        tv.delegate = context.coordinator
        tv.font = .monospacedSystemFont(ofSize: 13.5, weight: .regular)
        tv.textColor = UIColor.label
        tv.backgroundColor = .clear
        tv.autocorrectionType = .no
        tv.autocapitalizationType = .none
        tv.smartQuotesType = .no
        tv.smartDashesType = .no
        tv.smartInsertDeleteType = .no
        tv.spellCheckingType = .no
        tv.keyboardDismissMode = .interactive
        tv.alwaysBounceVertical = true
        tv.textContainerInset = UIEdgeInsets(top: 12, left: 10, bottom: 24, right: 10)
        tv.text = text
        tv.inputAccessoryView = context.coordinator.makeToolbar(for: tv)
        return tv
    }

    func updateUIView(_ uiView: UITextView, context: Context) {
        context.coordinator.doneButton?.title = L("完成", "Done")
        if uiView.text != text {
            let selected = uiView.selectedRange
            uiView.text = text
            if selected.location <= (text as NSString).length {
                uiView.selectedRange = selected
            }
        }
    }

    final class Coordinator: NSObject, UITextViewDelegate {
        @Binding var text: String
        weak var textView: UITextView?
        weak var doneButton: UIBarButtonItem?

        init(text: Binding<String>) {
            _text = text
        }

        func textViewDidChange(_ textView: UITextView) {
            text = textView.text
        }

        func makeToolbar(for textView: UITextView) -> UIToolbar {
            self.textView = textView
            let bar = UIToolbar(frame: CGRect(x: 0, y: 0, width: UIScreen.main.bounds.width, height: 42))
            bar.barStyle = .default
            let tab = UIBarButtonItem(title: "Tab", style: .plain, target: self, action: #selector(insertTab))
            let undo = UIBarButtonItem(image: UIImage(systemName: "arrow.uturn.backward"), style: .plain, target: self, action: #selector(triggerUndo))
            let redo = UIBarButtonItem(image: UIImage(systemName: "arrow.uturn.forward"), style: .plain, target: self, action: #selector(triggerRedo))
            let flex = UIBarButtonItem(barButtonSystemItem: .flexibleSpace, target: nil, action: nil)
            let done = UIBarButtonItem(title: L("完成", "Done"), style: .done, target: self, action: #selector(dismissKeyboard))
            self.doneButton = done
            bar.items = [tab, undo, redo, flex, done]
            bar.tintColor = .label
            bar.sizeToFit()
            return bar
        }

        @objc private func insertTab() {
            textView?.insertText("  ")
        }

        @objc private func triggerUndo() {
            textView?.undoManager?.undo()
        }

        @objc private func triggerRedo() {
            textView?.undoManager?.redo()
        }

        @objc private func dismissKeyboard() {
            textView?.resignFirstResponder()
        }
    }
}

// MARK: - Inline Chrome-Free Sandboxed SVG Preview (Mobile Viewport)

private struct SandboxedSVGPreview: UIViewRepresentable {
    let svg: String
    let isDark: Bool

    func makeCoordinator() -> Coordinator { Coordinator() }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.defaultWebpagePreferences.allowsContentJavaScript = true
        config.websiteDataStore = .nonPersistent()
        let web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = context.coordinator
        web.isOpaque = false
        web.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) : .white
        web.backgroundColor = bg
        web.scrollView.backgroundColor = bg
        web.scrollView.minimumZoomScale = 0.5
        web.scrollView.maximumZoomScale = 8.0
        context.coordinator.lastKey = "\(isDark):\(svg.hashValue)"
        web.loadHTMLString(Self.wrapSVG(svg, isDark: isDark), baseURL: nil)
        return web
    }

    func updateUIView(_ uiView: WKWebView, context: Context) {
        let key = "\(isDark):\(svg.hashValue)"
        guard context.coordinator.lastKey != key else { return }
        context.coordinator.lastKey = key
        uiView.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) : .white
        uiView.backgroundColor = bg
        uiView.scrollView.backgroundColor = bg
        uiView.loadHTMLString(Self.wrapSVG(svg, isDark: isDark), baseURL: nil)
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        var lastKey = ""

        func webView(
            _ webView: WKWebView,
            decidePolicyFor navigationAction: WKNavigationAction,
            decisionHandler: @escaping (WKNavigationActionPolicy) -> Void
        ) {
            if navigationAction.navigationType == .other,
               navigationAction.request.url?.absoluteString == "about:blank" {
                decisionHandler(.allow)
                return
            }
            decisionHandler(.cancel)
        }
    }

    private static func wrapSVG(_ svg: String, isDark: Bool) -> String {
        let bg = isDark ? "#141417" : "#ffffff"
        return """
        <!doctype html>
        <html>
        <head>
        <meta charset="utf-8">
        <meta name="viewport" content="width=device-width, initial-scale=1, minimum-scale=0.5, maximum-scale=8, user-scalable=yes, viewport-fit=cover">
        <meta http-equiv="Content-Security-Policy" content="default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'unsafe-inline';">
        <style>
          html, body {
            margin: 0; padding: 16px; width: 100%; min-height: 100%;
            box-sizing: border-box;
            background: \(bg);
            display: flex; align-items: center; justify-content: center;
          }
          svg {
            max-width: calc(100vw - 32px);
            max-height: calc(100vh - 32px);
            width: auto; height: auto;
            display: block;
          }
        </style>
        </head>
        <body>\(svg)</body>
        </html>
        """
    }
}
