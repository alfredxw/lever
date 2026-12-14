import SwiftUI
import UIKit

enum WorkspaceSheetTab: String, CaseIterable, Identifiable {
    case files
    case changes
    var id: String { rawValue }
    var label: String {
        switch self {
        case .files: return L("文件", "Files")
        case .changes: return L("变更", "Changes")
        }
    }
}

private enum WorkspaceNavRoute: Hashable {
    case directory(root: WorkspaceRoot, path: String)
    case file(root: WorkspaceRoot, path: String, highlightLine: Int?, preferHTMLPreview: Bool)
    case diff(root: WorkspaceRoot, files: [WorkspaceDiffFile], selectedIndex: Int, mode: WorkspaceDiffScopeMode, commitHash: String?)
}

enum WorkspaceDiffScopeMode: String, CaseIterable, Identifiable, Hashable {
    case working
    case staged
    case unstaged
    case committed

    var id: String { rawValue }

    var label: String {
        switch self {
        case .working: return L("工作区", "Working")
        case .staged: return L("已暂存", "Staged")
        case .unstaged: return L("未暂存", "Unstaged")
        case .committed: return L("提交", "Commits")
        }
    }

    var apiMode: String { rawValue }
}

/// Pure native SwiftUI Remote Workspace Explorer & Git Changes Sheet.
/// Talks directly to `/api/nodes/{device}/agents/{agent}/files|file|git-summary|diff` via LeverCore,
/// eliminating the jarring localhost SFSafariViewController popup completely.
struct WorkspaceSheetView: View {
    let device: DeviceInfo
    let agentId: String
    var agentName: String? = nil
    var initialRoots: [WorkspaceRoot] = []
    var initialPrimaryRootId: String? = nil
    var initialTab: WorkspaceSheetTab = .files
    var initialDestination: InitialWorkspaceDestination? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var activeTab: WorkspaceSheetTab
    @State private var roots: [WorkspaceRoot]
    @State private var selectedRootId: String?
    @State private var isLoadingRoots = false
    @State private var rootsError: String?
    @State private var navPath: [WorkspaceNavRoute]

    // Search state
    @State private var searchText = ""
    @State private var searchMode: FileSearchMode = .path
    @State private var searchMatches: [WorkspaceFileMatch] = []
    @State private var searchTruncated = false
    @State private var isSearching = false
    @State private var searchError: String?

    // Display options
    @State private var showGitIgnored = false
    @State private var showRemoteScreen = false

    private enum FileSearchMode: String, CaseIterable, Identifiable {
        case path
        case content
        var id: String { rawValue }
        var apiValue: String { self == .path ? "path" : "content" }
        var label: String {
            switch self {
            case .path: return L("文件名", "Filename")
            case .content: return L("内容", "Content")
            }
        }
    }

    private struct SearchKey: Hashable {
        let query: String
        let mode: FileSearchMode
        let rootId: String
    }

    init(
        device: DeviceInfo,
        agentId: String,
        agentName: String? = nil,
        initialRoots: [WorkspaceRoot] = [],
        initialPrimaryRootId: String? = nil,
        initialTab: WorkspaceSheetTab = .files,
        initialDestination: InitialWorkspaceDestination? = nil
    ) {
        self.device = device
        self.agentId = agentId
        self.agentName = agentName
        self.initialRoots = initialRoots
        self.initialPrimaryRootId = initialPrimaryRootId
        self.initialTab = initialTab
        self.initialDestination = initialDestination
        _activeTab = State(initialValue: initialDestination != nil ? .files : initialTab)
        _roots = State(initialValue: initialRoots)

        var resolvedRootId = initialPrimaryRootId ?? initialRoots.first?.id
        var initialPath: [WorkspaceNavRoute] = []
        if let dest = initialDestination {
            switch dest {
            case .file(let root, let path, let line, let preferHTML):
                resolvedRootId = root.id
                let parent = (path as NSString).deletingLastPathComponent
                if !parent.isEmpty && parent != "." && parent != "/" {
                    initialPath.append(.directory(root: root, path: parent))
                }
                initialPath.append(.file(root: root, path: path, highlightLine: line, preferHTMLPreview: preferHTML))
            case .directory(let root, let path):
                resolvedRootId = root.id
                if !path.isEmpty && path != "." && path != "/" {
                    initialPath.append(.directory(root: root, path: path))
                }
            case .hostFile(let path, let line, let preferHTML):
                let parent = ChatLinkResolver.hostParentDirectory(of: path)
                let hostRoot = WorkspaceRoot.host(path: parent)
                if !parent.isEmpty && parent != path {
                    initialPath.append(.directory(root: hostRoot, path: parent))
                }
                initialPath.append(.file(root: hostRoot, path: path, highlightLine: line, preferHTMLPreview: preferHTML))
            case .hostDirectory(let path):
                let hostRoot = WorkspaceRoot.host(path: path)
                initialPath.append(.directory(root: hostRoot, path: path))
            }
        }
        _selectedRootId = State(initialValue: resolvedRootId)
        _navPath = State(initialValue: initialPath)
    }

    private var supportsGit: Bool {
        device.node?.features.contains("git_v1") == true
    }

    private var isReadOnly: Bool {
        device.node?.readOnlyFs == true
    }

    private var selectedRoot: WorkspaceRoot? {
        if let id = selectedRootId, let found = roots.first(where: { $0.id == id }) {
            return found
        }
        return roots.first
    }

    private var trimmedSearch: String {
        searchText.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    var body: some View {
        NavigationStack(path: $navPath) {
            VStack(spacing: 0) {
                topControlsBar

                if isLoadingRoots && roots.isEmpty {
                    VStack(spacing: 10) {
                        ProgressView().tint(LeverTheme.inkSecondary)
                        Text(L("正在连接工作区…", "Connecting to workspace…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else if let rootsError, roots.isEmpty {
                    errorPlaceholder(rootsError) {
                        Task { await loadRoots() }
                    }
                } else if roots.isEmpty {
                    VStack(spacing: 10) {
                        Image(systemName: "folder.badge.questionmark")
                            .font(.system(size: 30, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("此 Agent 尚未配置工作区目录", "No workspace directory configured for this Agent"))
                            .font(.system(size: 14.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else if activeTab == .changes && supportsGit {
                    WorkspaceGitChangesView(
                        device: device,
                        agentId: agentId,
                        roots: roots,
                        onOpenDiff: { root, files, index, mode, commitHash in
                            navPath.append(.diff(root: root, files: files, selectedIndex: index, mode: mode, commitHash: commitHash))
                        }
                    )
                } else if let root = selectedRoot {
                    if !trimmedSearch.isEmpty {
                        searchResultsView(root: root)
                    } else {
                        WorkspaceDirectoryView(
                            device: device,
                            agentId: agentId,
                            root: root,
                            directoryPath: ".",
                            isReadOnly: isReadOnly,
                            showGitIgnored: showGitIgnored,
                            isRootLevel: true,
                            onOpenDirectory: { path in
                                navPath.append(.directory(root: root, path: path))
                            },
                            onOpenFile: { path in
                                navPath.append(.file(root: root, path: path, highlightLine: nil, preferHTMLPreview: false))
                            },
                            onJumpToBreadcrumb: { _ in }
                        )
                        .id("\(root.id):root")
                    }
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(agentName.map { L("\($0) · 工作区", "\($0) · Workspace") } ?? L("工作区", "Workspace"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) {
                        dismiss()
                    }
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
                ToolbarItem(placement: .primaryAction) {
                    Menu {
                        if roots.count > 1 {
                            Section(L("切换工作区目录", "Switch Workspace Root")) {
                                ForEach(roots) { r in
                                    Button {
                                        Haptics.light()
                                        selectedRootId = r.id
                                        navPath = []
                                    } label: {
                                        if r.id == selectedRoot?.id {
                                            Label(r.displayName, systemImage: "checkmark")
                                        } else {
                                            Text(r.displayName)
                                        }
                                    }
                                }
                            }
                        }

                        Toggle(isOn: $showGitIgnored) {
                            Label(L("显示忽略文件", "Show Ignored Files"), systemImage: "eye")
                        }

                        Button {
                            Haptics.light()
                            showRemoteScreen = true
                        } label: {
                            Label(L("远程屏幕（VNC）", "Remote Screen (VNC)"), systemImage: "display")
                        }

                        Button {
                            Task { await loadRoots() }
                        } label: {
                            Label(L("刷新工作区", "Refresh Workspace"), systemImage: "arrow.clockwise")
                        }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                }
            }
            .navigationDestination(for: WorkspaceNavRoute.self) { route in
                switch route {
                case .directory(let root, let path):
                    WorkspaceDirectoryView(
                        device: device,
                        agentId: agentId,
                        root: root,
                        directoryPath: path,
                        isReadOnly: isReadOnly || root.isHost,
                        showGitIgnored: showGitIgnored,
                        isRootLevel: false,
                        onOpenDirectory: { next in
                            let nextRoot = root.isHost ? WorkspaceRoot.host(path: next) : root
                            navPath.append(.directory(root: nextRoot, path: next))
                        },
                        onOpenFile: { filePath in
                            let ext = (filePath as NSString).pathExtension.lowercased()
                            let nextRoot = root.isHost ? WorkspaceRoot.host(path: ChatLinkResolver.hostParentDirectory(of: filePath)) : root
                            navPath.append(.file(
                                root: nextRoot,
                                path: filePath,
                                highlightLine: nil,
                                preferHTMLPreview: ext == "html" || ext == "htm"
                            ))
                        },
                        onJumpToBreadcrumb: { targetPath in
                            jumpToBreadcrumb(root: root, targetPath: targetPath)
                        }
                    )
                    .id("\(root.id):\(path)")

                case .file(let root, let path, let line, let preferHTML):
                    WorkspaceFileView(
                        device: device,
                        agentId: agentId,
                        root: root,
                        filePath: path,
                        highlightLine: line,
                        initialHTMLPreview: preferHTML,
                        onOpenFile: { nextPath, nextLine in
                            openLinkedFile(from: root, targetPath: nextPath, line: nextLine)
                        },
                        onOpenDirectory: { dirPath in
                            if !navPath.isEmpty {
                                navPath.removeLast()
                            }
                            let dirRoot = root.isHost ? WorkspaceRoot.host(path: dirPath) : root
                            navPath.append(.directory(root: dirRoot, path: dirPath))
                        }
                    )

                case .diff(let root, let files, let selectedIndex, let mode, let commitHash):
                    WorkspaceWorkingDiffView(
                        device: device,
                        agentId: agentId,
                        root: root,
                        files: files,
                        initialIndex: selectedIndex,
                        diffMode: mode,
                        commitHash: commitHash,
                        onOpenFile: { path in
                            navPath.append(.file(root: root, path: path, highlightLine: nil, preferHTMLPreview: false))
                        }
                    )
                }
            }
        }
        .tint(LeverTheme.inkPrimary)
        .sheet(isPresented: $showRemoteScreen) {
            RemoteScreenSheet(device: device)
        }
        .task {
            if roots.isEmpty {
                await loadRoots()
            } else if selectedRootId == nil {
                selectedRootId = initialPrimaryRootId ?? roots.first?.id
            }
        }
        .task(id: SearchKey(query: trimmedSearch, mode: searchMode, rootId: selectedRoot?.id ?? "")) {
            guard activeTab == .files, !trimmedSearch.isEmpty, let root = selectedRoot else {
                searchMatches = []
                searchError = nil
                isSearching = false
                return
            }
            isSearching = true
            searchError = nil
            do {
                try await Task.sleep(for: .milliseconds(220))
                let path = WorkspaceAPI.agentPath(
                    device: device.id,
                    agent: agentId,
                    resource: "files/search",
                    query: [
                        ("root", root.id),
                        ("query", trimmedSearch),
                        ("mode", searchMode.apiValue),
                    ]
                )
                let res: WorkspaceFileSearch = try await LeverBridge.shared.request("GET", path: path)
                guard !Task.isCancelled else { return }
                searchMatches = res.matches ?? []
                searchTruncated = res.truncated == true
                isSearching = false
            } catch {
                if !Task.isCancelled {
                    searchError = error.localizedDescription
                    isSearching = false
                }
            }
        }
    }

    // MARK: - Top Controls Bar

    private var topControlsBar: some View {
        VStack(spacing: 9) {
            HStack(spacing: 8) {
                if supportsGit {
                    HStack(spacing: 3) {
                        ForEach(WorkspaceSheetTab.allCases) { tab in
                            let selected = activeTab == tab
                            Button {
                                guard activeTab != tab else { return }
                                Haptics.light()
                                withAnimation(.easeInOut(duration: 0.18)) {
                                    activeTab = tab
                                }
                            } label: {
                                Text(tab.label)
                                    .font(.system(size: 13, weight: selected ? .semibold : .medium))
                                    .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                    .padding(.horizontal, 14)
                                    .frame(height: 28)
                                    .background {
                                        if selected {
                                            Capsule()
                                                .fill(LeverTheme.segmentedThumb)
                                                .overlay(
                                                    Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                                                )
                                                .shadow(color: Color.black.opacity(0.05), radius: 2, x: 0, y: 1)
                                        }
                                    }
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(3)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }

                Spacer(minLength: 4)

                if let root = selectedRoot {
                    if roots.count > 1 {
                        Menu {
                            ForEach(roots) { r in
                                Button {
                                    Haptics.light()
                                    selectedRootId = r.id
                                    navPath = []
                                } label: {
                                    if r.id == root.id {
                                        Label(r.displayName, systemImage: "checkmark")
                                    } else {
                                        Text(r.displayName)
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "folder")
                                    .font(.system(size: 11.5, weight: .medium))
                                Text(root.displayName)
                                    .font(.system(size: 12.5, weight: .medium))
                                    .lineLimit(1)
                                Image(systemName: "chevron.down")
                                    .font(.system(size: 9.5, weight: .semibold))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .frame(height: 30)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                    } else {
                        HStack(spacing: 4) {
                            Image(systemName: "folder")
                                .font(.system(size: 11.5, weight: .medium))
                            Text(root.displayName)
                                .font(.system(size: 12.5, weight: .medium))
                                .lineLimit(1)
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 10)
                        .frame(height: 30)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                    }
                }
            }

            if activeTab == .files && !roots.isEmpty {
                VStack(spacing: 7) {
                    HStack(spacing: 8) {
                        Image(systemName: "magnifyingglass")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        TextField(
                            searchMode == .path ? L("搜索文件名或路径…", "Search filename or path…") : L("全文搜索文件内容…", "Search file contents…"),
                            text: $searchText
                        )
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()

                        if !searchText.isEmpty {
                            Button {
                                searchText = ""
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 15))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .padding(.horizontal, 11)
                    .frame(height: 35)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))

                    if !trimmedSearch.isEmpty {
                        HStack(spacing: 6) {
                            ForEach(FileSearchMode.allCases) { mode in
                                let active = searchMode == mode
                                Button {
                                    Haptics.light()
                                    searchMode = mode
                                } label: {
                                    Text(mode.label)
                                        .font(.system(size: 12, weight: active ? .semibold : .medium))
                                        .foregroundStyle(active ? LeverTheme.surface : LeverTheme.inkSecondary)
                                        .padding(.horizontal, 10)
                                        .frame(height: 25)
                                        .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
                                }
                                .buttonStyle(.plain)
                            }
                            Spacer()
                            if isSearching {
                                ProgressView().scaleEffect(0.68)
                            } else {
                                Text(searchTruncated ? L("\(searchMatches.count)+ 项结果", "\(searchMatches.count)+ results") : L("\(searchMatches.count) 项结果", "\(searchMatches.count) \(searchMatches.count == 1 ? "result" : "results")"))
                                    .font(.system(size: 11.5).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(LeverTheme.surface)
        .overlay(alignment: .bottom) {
            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
        }
    }

    // MARK: - Search Results

    @ViewBuilder
    private func searchResultsView(root: WorkspaceRoot) -> some View {
        if let searchError {
            errorPlaceholder(searchError) {
                let q = searchText
                searchText = ""
                searchText = q
            }
        } else if isSearching && searchMatches.isEmpty {
            VStack(spacing: 10) {
                ProgressView().tint(LeverTheme.inkSecondary)
                Text(L("正在搜索工作区…", "Searching workspace…"))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if searchMatches.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 26, weight: .light))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("未找到与「\(trimmedSearch)」匹配的文件", "No files matching \"\(trimmedSearch)\""))
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollView {
                LazyVStack(spacing: 0) {
                    ForEach(Array(searchMatches.enumerated()), id: \.element.id) { idx, match in
                        let targetRoot = roots.first(where: { $0.id == match.rootId }) ?? root
                        Button {
                            Haptics.light()
                            navPath.append(.file(
                                root: targetRoot,
                                path: match.path,
                                highlightLine: match.line > 0 ? match.line : nil,
                                preferHTMLPreview: false
                            ))
                        } label: {
                            HStack(alignment: .top, spacing: 11) {
                                Image(systemName: WorkspaceFileKind.sfSymbol(forPath: match.path))
                                    .font(.system(size: 15))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .frame(width: 22, height: 22)
                                    .padding(.top, 1)

                                VStack(alignment: .leading, spacing: 3) {
                                    HStack(spacing: 6) {
                                        Text((match.path as NSString).lastPathComponent)
                                            .font(.system(size: 14.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                        if match.line > 0 {
                                            Text(":\(match.line)")
                                                .font(.system(size: 11.5, design: .monospaced).monospacedDigit())
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 1)
                                                .background(LeverTheme.surfaceInset, in: Capsule())
                                        }
                                        Spacer()
                                    }

                                    Text(match.path)
                                        .font(.system(size: 11.5, design: .monospaced))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)

                                    if !match.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                        Text(match.text.trimmingCharacters(in: .whitespaces))
                                            .font(.system(size: 12, design: .monospaced))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .lineLimit(2)
                                            .padding(.top, 1)
                                    }
                                }

                                Image(systemName: "chevron.right")
                                    .font(.system(size: 11, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary.opacity(0.6))
                                    .padding(.top, 4)
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 11)
                            .background(LeverTheme.surface)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if idx < searchMatches.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 49)
                                .background(LeverTheme.surface)
                        }
                    }
                }
            }
            .scrollDismissesKeyboard(.interactively)
        }
    }

    // MARK: - Helpers

    private func loadRoots() async {
        isLoadingRoots = true
        rootsError = nil
        do {
            let result = try await WorkspaceAPI.fetchRoots(device: device.id, agent: agentId)
            guard !Task.isCancelled else { return }
            roots = result.roots
            if selectedRootId == nil || !result.roots.contains(where: { $0.id == selectedRootId }) {
                selectedRootId = result.primaryRootId ?? result.roots.first?.id
            }
            isLoadingRoots = false
        } catch {
            if !Task.isCancelled {
                rootsError = error.localizedDescription
                isLoadingRoots = false
            }
        }
    }

    private func openLinkedFile(from currentRoot: WorkspaceRoot, targetPath: String, line: Int?) {
        let ext = (targetPath as NSString).pathExtension.lowercased()
        let preferHTML = ext == "html" || ext == "htm"
        if ChatLinkResolver.isHostPath(targetPath) {
            let clean = targetPath.replacingOccurrences(of: "\\", with: "/")
            let isExplicitDir = clean.hasSuffix("/") && clean.count > 1
            let linkTarget = ChatFileLinkTarget(
                path: clean,
                line: line,
                column: nil,
                fragment: "",
                isExplicitDirectory: isExplicitDir,
                rawDisplayPath: clean
            )
            if let matched = ChatLinkResolver.resolveWorkspaceTarget(
                linkTarget,
                roots: roots,
                primaryRootId: selectedRootId ?? initialPrimaryRootId
            ) {
                if matched.isDirectory {
                    navPath.append(.directory(root: matched.root, path: matched.path))
                } else {
                    navPath.append(.file(
                        root: matched.root,
                        path: matched.path,
                        highlightLine: line,
                        preferHTMLPreview: preferHTML
                    ))
                }
                return
            }
            if device.supportsHostFiles, let hostPath = ChatLinkResolver.normalizeHostPath(clean) {
                let isRootDir = hostPath == "/" || hostPath == "~" || (hostPath.count == 3 && hostPath.hasSuffix(":/"))
                if isExplicitDir || isRootDir {
                    navPath.append(.directory(root: WorkspaceRoot.host(path: hostPath), path: hostPath))
                } else {
                    let hostRoot = WorkspaceRoot.host(path: ChatLinkResolver.hostParentDirectory(of: hostPath))
                    navPath.append(.file(
                        root: hostRoot,
                        path: hostPath,
                        highlightLine: line,
                        preferHTMLPreview: preferHTML
                    ))
                }
            }
            return
        }
        if currentRoot.isHost {
            let joined = ChatLinkResolver.joinHostPath(currentRoot.path, targetPath)
            let hostRoot = WorkspaceRoot.host(path: ChatLinkResolver.hostParentDirectory(of: joined))
            navPath.append(.file(
                root: hostRoot,
                path: joined,
                highlightLine: line,
                preferHTMLPreview: preferHTML
            ))
            return
        }
        navPath.append(.file(
            root: currentRoot,
            path: targetPath,
            highlightLine: line,
            preferHTMLPreview: preferHTML
        ))
    }

    private func jumpToBreadcrumb(root: WorkspaceRoot, targetPath: String) {
        if root.isHost {
            navPath = [.directory(root: WorkspaceRoot.host(path: targetPath), path: targetPath)]
            return
        }
        if targetPath == "." {
            navPath = []
            return
        }
        let segments = targetPath.split(separator: "/").map(String.init)
        var built: [WorkspaceNavRoute] = []
        var prefix = ""
        for seg in segments {
            prefix = prefix.isEmpty ? seg : "\(prefix)/\(seg)"
            built.append(.directory(root: root, path: prefix))
        }
        navPath = built
    }

    private func errorPlaceholder(_ message: String, onRetry: @escaping () -> Void) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(message)
                .font(.system(size: 13.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 24)
            Button(L("重试", "Retry"), action: onRetry)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.surface)
                .padding(.horizontal, 18)
                .frame(height: 34)
                .background(LeverTheme.inkPrimary, in: Capsule())
                .buttonStyle(.plain)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}

// MARK: - Native Directory Browser View (Reusable for Root & Pushed Folders)

private struct WorkspaceDirectoryView: View {
    let device: DeviceInfo
    let agentId: String
    let root: WorkspaceRoot
    let directoryPath: String
    let isReadOnly: Bool
    let showGitIgnored: Bool
    let isRootLevel: Bool
    let onOpenDirectory: (String) -> Void
    let onOpenFile: (String) -> Void
    let onJumpToBreadcrumb: (String) -> Void

    @State private var entries: [WorkspaceFileEntry] = []
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var reloadToken = 0

    // Create / Rename / Delete state
    @State private var showCreatePrompt = false
    @State private var createDirectory = false
    @State private var newItemName = ""
    @State private var renameTarget: WorkspaceFileEntry?
    @State private var renameText = ""
    @State private var deleteTarget: WorkspaceFileEntry?
    @State private var mutationError: String?

    private var visibleEntries: [WorkspaceFileEntry] {
        let filtered = showGitIgnored ? entries : entries.filter { !$0.isIgnored }
        return filtered.sorted { lhs, rhs in
            if lhs.directory != rhs.directory { return lhs.directory }
            return lhs.name.localizedStandardCompare(rhs.name) == .orderedAscending
        }
    }

    private var currentFolderTitle: String {
        if root.isHost {
            if directoryPath == "/" || directoryPath == "~" || (directoryPath.count == 3 && directoryPath.hasSuffix(":/")) {
                return directoryPath
            }
            return (directoryPath as NSString).lastPathComponent
        }
        if directoryPath == "." || directoryPath.isEmpty {
            return root.displayName
        }
        return (directoryPath as NSString).lastPathComponent
    }

    private var breadcrumbItems: [(label: String, path: String)] {
        if root.isHost {
            let clean = directoryPath.replacingOccurrences(of: "\\", with: "/")
            if clean == "~" || clean.hasPrefix("~/") {
                var crumbs: [(String, String)] = [("~", "~")]
                var acc = "~"
                for seg in clean.dropFirst(clean == "~" ? 1 : 2).split(separator: "/").map(String.init) {
                    acc = "\(acc)/\(seg)"
                    crumbs.append((seg, acc))
                }
                return crumbs
            }
            if clean.count >= 3, clean[clean.index(after: clean.startIndex)] == ":" {
                let drive = String(clean.prefix(2)) + "/"
                var crumbs: [(String, String)] = [(drive, drive)]
                var acc = String(clean.prefix(2))
                for seg in clean.dropFirst(3).split(separator: "/").map(String.init) {
                    acc = "\(acc)/\(seg)"
                    crumbs.append((seg, acc))
                }
                return crumbs
            }
            var crumbs: [(String, String)] = [("/", "/")]
            var acc = ""
            for seg in clean.split(separator: "/").map(String.init) {
                acc = "\(acc)/\(seg)"
                crumbs.append((seg, acc))
            }
            return crumbs
        }
        var crumbs: [(String, String)] = [(root.displayName, ".")]
        if directoryPath != "." && !directoryPath.isEmpty {
            var acc = ""
            for seg in directoryPath.split(separator: "/").map(String.init) {
                acc = acc.isEmpty ? seg : "\(acc)/\(seg)"
                crumbs.append((seg, acc))
            }
        }
        return crumbs
    }

    var body: some View {
        VStack(spacing: 0) {
            if !isRootLevel {
                breadcrumbBar
            }

            if isLoading && entries.isEmpty {
                VStack(spacing: 10) {
                    ProgressView().tint(LeverTheme.inkSecondary)
                    Text(L("正在读取目录…", "Loading folder…"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(LeverTheme.canvas)
            } else if let errorMessage, entries.isEmpty {
                VStack(spacing: 12) {
                    Image(systemName: "exclamationmark.triangle")
                        .font(.system(size: 26, weight: .light))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(errorMessage)
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .multilineTextAlignment(.center)
                        .padding(.horizontal, 24)
                    Button(L("重试", "Retry")) {
                        Haptics.light()
                        reloadToken &+= 1
                    }
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 18)
                    .frame(height: 34)
                    .background(LeverTheme.inkPrimary, in: Capsule())
                    .buttonStyle(.plain)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(LeverTheme.canvas)
            } else if visibleEntries.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "folder")
                        .font(.system(size: 28, weight: .light))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(entries.isEmpty ? L("此目录为空", "This folder is empty") : L("仅包含已忽略文件", "Only ignored files"))
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(LeverTheme.canvas)
            } else {
                List {
                    ForEach(visibleEntries) { entry in
                        Button {
                            Haptics.light()
                            if entry.directory {
                                onOpenDirectory(entry.path)
                            } else {
                                onOpenFile(entry.path)
                            }
                        } label: {
                            HStack(spacing: 12) {
                                Image(systemName: WorkspaceFileKind.sfSymbol(for: entry))
                                    .font(.system(size: entry.directory ? 17 : 15.5, weight: .medium))
                                    .foregroundStyle(entry.directory ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                    .frame(width: 24, alignment: .center)

                                VStack(alignment: .leading, spacing: 2) {
                                    Text(entry.name)
                                        .font(.system(size: 15, weight: entry.directory ? .medium : .regular))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    if !entry.directory && entry.size > 0 {
                                        Text(formatByteSize(entry.size))
                                            .font(.system(size: 11.5).monospacedDigit())
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                }

                                Spacer(minLength: 4)

                                Image(systemName: "chevron.right")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary.opacity(0.6))
                            }
                            .opacity(entry.isIgnored ? 0.52 : 1.0)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .listRowBackground(LeverTheme.surface)
                        .listRowInsets(EdgeInsets(top: 10, leading: 16, bottom: 10, trailing: 14))
                        .swipeActions(edge: .trailing, allowsFullSwipe: false) {
                            if !isReadOnly {
                                Button(role: .destructive) {
                                    deleteTarget = entry
                                } label: {
                                    Label(L("删除", "Delete"), systemImage: "trash")
                                }
                                Button {
                                    renameTarget = entry
                                    renameText = entry.name
                                } label: {
                                    Label(L("重命名", "Rename"), systemImage: "pencil")
                                }
                                .tint(LeverTheme.inkSecondary)
                            }
                        }
                        .contextMenu {
                            Button {
                                UIPasteboard.general.string = entry.path
                                Haptics.light()
                            } label: {
                                Label(L("复制路径", "Copy Path"), systemImage: "doc.on.doc")
                            }
                            if !isReadOnly {
                                Button {
                                    renameTarget = entry
                                    renameText = entry.name
                                } label: {
                                    Label(L("重命名", "Rename"), systemImage: "pencil")
                                }
                                Button(role: .destructive) {
                                    deleteTarget = entry
                                } label: {
                                    Label(L("删除", "Delete"), systemImage: "trash")
                                }
                            }
                        }
                    }
                }
                .listStyle(.plain)
                .scrollContentBackground(.hidden)
                .background(LeverTheme.canvas)
                .refreshable {
                    await fetchEntries(silent: true)
                }
            }
        }
        .modifier(ConditionalNavigationTitle(title: isRootLevel ? nil : currentFolderTitle))
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if !isReadOnly {
                ToolbarItem(placement: .primaryAction) {
                    Menu {
                        Button {
                            createDirectory = false
                            newItemName = ""
                            showCreatePrompt = true
                        } label: {
                            Label(L("新建文件", "New File"), systemImage: "doc.badge.plus")
                        }
                        Button {
                            createDirectory = true
                            newItemName = ""
                            showCreatePrompt = true
                        } label: {
                            Label(L("新建文件夹", "New Folder"), systemImage: "folder.badge.plus")
                        }
                    } label: {
                        Image(systemName: "plus")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .accessibilityLabel(L("新建文件或文件夹", "New file or folder"))
                }
            }
        }
        .task(id: reloadToken) {
            await fetchEntries(silent: false)
        }
        .alert(createDirectory ? L("新建文件夹", "New Folder") : L("新建文件", "New File"), isPresented: $showCreatePrompt) {
            TextField(createDirectory ? L("文件夹名称", "Folder name") : L("文件名（例如 notes.md）", "File name (e.g. notes.md)"), text: $newItemName)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("创建", "Create")) {
                Task { await createItem() }
            }
        }
        .alert(L("重命名", "Rename"), isPresented: Binding(get: { renameTarget != nil }, set: { if !$0 { renameTarget = nil } })) {
            TextField(L("新名称", "New name"), text: $renameText)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
            Button(L("取消", "Cancel"), role: .cancel) { renameTarget = nil }
            Button(L("确定", "OK")) {
                if let target = renameTarget {
                    Task { await renameItem(target) }
                }
            }
        }
        .alert(L("删除「\(deleteTarget?.name ?? "")」？", "Delete \"\(deleteTarget?.name ?? "")\"?"), isPresented: Binding(get: { deleteTarget != nil }, set: { if !$0 { deleteTarget = nil } })) {
            Button(L("取消", "Cancel"), role: .cancel) { deleteTarget = nil }
            Button(L("删除", "Delete"), role: .destructive) {
                if let target = deleteTarget {
                    Task { await deleteItem(target) }
                }
            }
        } message: {
            Text(L("该操作将直接删除电脑工作区中的文件，无法撤销。", "This permanently deletes the item from the desktop workspace and cannot be undone."))
        }
        .alert(L("操作失败", "Operation Failed"), isPresented: Binding(get: { mutationError != nil }, set: { if !$0 { mutationError = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(mutationError ?? "")
        }
    }

    private var breadcrumbBar: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 4) {
                ForEach(Array(breadcrumbItems.enumerated()), id: \.offset) { idx, crumb in
                    let isLast = idx == breadcrumbItems.count - 1
                    Button {
                        guard !isLast else { return }
                        Haptics.light()
                        onJumpToBreadcrumb(crumb.path)
                    } label: {
                        Text(crumb.label)
                            .font(.system(size: 12.5, weight: isLast ? .semibold : .regular))
                            .foregroundStyle(isLast ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 3)
                            .background(isLast ? LeverTheme.surfaceInset : Color.clear, in: Capsule())
                    }
                    .buttonStyle(.plain)

                    if !isLast {
                        Image(systemName: "chevron.right")
                            .font(.system(size: 9.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
        }
        .background(LeverTheme.surface)
        .overlay(alignment: .bottom) {
            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
        }
    }

    private func fetchEntries(silent: Bool) async {
        if !silent { isLoading = true }
        errorMessage = nil
        do {
            let path = root.isHost
                ? WorkspaceAPI.hostFilesPath(device: device.id, path: directoryPath)
                : WorkspaceAPI.agentPath(
                    device: device.id,
                    agent: agentId,
                    resource: "files",
                    query: [("root", root.id), ("path", directoryPath)]
                )
            let list: [WorkspaceFileEntry] = try await LeverBridge.shared.request("GET", path: path)
            guard !Task.isCancelled else { return }
            if root.isHost {
                entries = list.map { entry in
                    WorkspaceFileEntry(
                        name: entry.name,
                        path: ChatLinkResolver.joinHostPath(directoryPath, entry.name),
                        directory: entry.directory,
                        size: entry.size,
                        gitIgnored: entry.gitIgnored
                    )
                }
            } else {
                entries = list
            }
            isLoading = false
        } catch let LeverCoreError.http(code, _) where root.isHost && code == 404 {
            if !Task.isCancelled {
                errorMessage = L("目录不存在，或属于受保护路径暂不支持远程读取", "Folder does not exist or is in a protected path that cannot be read remotely")
                isLoading = false
            }
        } catch {
            if !Task.isCancelled {
                errorMessage = error.localizedDescription
                isLoading = false
            }
        }
    }

    private func createItem() async {
        let name = newItemName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !name.isEmpty, !name.contains("/") else {
            mutationError = L("名称不能为空且不能包含斜杠", "Name cannot be empty or contain slashes")
            return
        }
        let targetPath = (directoryPath == "." || directoryPath.isEmpty) ? name : "\(directoryPath)/\(name)"
        do {
            let path = WorkspaceAPI.agentPath(
                device: device.id,
                agent: agentId,
                resource: "files",
                query: [("root", root.id), ("path", targetPath)]
            )
            let created: WorkspaceFileEntry = try await LeverBridge.shared.request(
                "POST",
                path: path,
                body: WorkspaceCreateRequest(rootPath: root.path, directory: createDirectory)
            )
            Haptics.success()
            await fetchEntries(silent: true)
            if !created.directory {
                onOpenFile(created.path)
            }
        } catch {
            mutationError = error.localizedDescription
        }
    }

    private func renameItem(_ entry: WorkspaceFileEntry) async {
        let nextName = renameText.trimmingCharacters(in: .whitespacesAndNewlines)
        renameTarget = nil
        guard !nextName.isEmpty, !nextName.contains("/"), nextName != entry.name else { return }
        let parent = (entry.path as NSString).deletingLastPathComponent
        let dest = (parent.isEmpty || parent == ".") ? nextName : "\(parent)/\(nextName)"
        do {
            let path = WorkspaceAPI.agentPath(
                device: device.id,
                agent: agentId,
                resource: "files/operation",
                query: [("root", root.id), ("path", entry.path)]
            )
            let _: WorkspaceFileEntry = try await LeverBridge.shared.request(
                "POST",
                path: path,
                body: WorkspaceFileOperationRequest(rootPath: root.path, operation: "rename", destination: dest)
            )
            Haptics.success()
            await fetchEntries(silent: true)
        } catch {
            mutationError = error.localizedDescription
        }
    }

    private func deleteItem(_ entry: WorkspaceFileEntry) async {
        deleteTarget = nil
        do {
            let path = WorkspaceAPI.agentPath(
                device: device.id,
                agent: agentId,
                resource: "files/operation",
                query: [("root", root.id), ("path", entry.path)]
            )
            let _: WorkspaceFileEntry = try await LeverBridge.shared.request(
                "POST",
                path: path,
                body: WorkspaceFileOperationRequest(rootPath: root.path, operation: "delete", destination: nil)
            )
            Haptics.light()
            await fetchEntries(silent: true)
        } catch {
            mutationError = error.localizedDescription
        }
    }
}

// MARK: - Native Git Changes Tab (Working / Staged / Unstaged / Commits)

private struct WorkspaceGitChangesView: View {
    let device: DeviceInfo
    let agentId: String
    let roots: [WorkspaceRoot]
    let onOpenDiff: (WorkspaceRoot, [WorkspaceDiffFile], Int, WorkspaceDiffScopeMode, String?) -> Void

    private struct RepoChanges: Identifiable {
        let summary: WorkspaceGitSummary
        let files: [WorkspaceDiffFile]
        let commits: [WorkspaceGitCommit]
        var id: String { summary.root.id }
    }

    @State private var scopeMode: WorkspaceDiffScopeMode = .working
    @State private var selectedCommitByRoot: [String: String] = [:]
    @State private var repos: [RepoChanges] = []
    @State private var isLoading = true
    @State private var errorMessage: String?
    @State private var reloadToken = 0

    private struct LoadKey: Hashable {
        let mode: WorkspaceDiffScopeMode
        let selectedCommits: [String: String]
        let reloadToken: Int
    }

    var body: some View {
        VStack(spacing: 0) {
            // Compact mobile diff scope filter strip
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(WorkspaceDiffScopeMode.allCases) { mode in
                        let active = scopeMode == mode
                        Button {
                            guard scopeMode != mode else { return }
                            Haptics.light()
                            scopeMode = mode
                        } label: {
                            Text(mode.label)
                                .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                .foregroundStyle(active ? LeverTheme.surface : LeverTheme.inkSecondary)
                                .padding(.horizontal, 12)
                                .frame(height: 27)
                                .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
                        }
                        .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 8)
            }
            .background(LeverTheme.surface)
            .overlay(alignment: .bottom) {
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }

            Group {
                if isLoading && repos.isEmpty {
                    VStack(spacing: 10) {
                        ProgressView().tint(LeverTheme.inkSecondary)
                        Text(L("正在读取 Git 变更…", "Loading Git changes…"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if let errorMessage, repos.isEmpty {
                    VStack(spacing: 12) {
                        Text(errorMessage)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        Button(L("重试", "Retry")) { reloadToken &+= 1 }
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.surface)
                            .padding(.horizontal, 18)
                            .frame(height: 34)
                            .background(LeverTheme.inkPrimary, in: Capsule())
                            .buttonStyle(.plain)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else if repos.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "arrow.triangle.branch")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("当前工作区没有 Git 仓库", "No Git repository in this workspace"))
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                } else {
                    List {
                        ForEach(repos) { repo in
                            Section {
                                if scopeMode == .committed && !repo.commits.isEmpty {
                                    commitPickerRow(for: repo)
                                        .listRowBackground(LeverTheme.surface)
                                        .listRowInsets(EdgeInsets(top: 6, leading: 12, bottom: 6, trailing: 12))
                                }

                                if repo.files.isEmpty {
                                    Text(emptyScopeLabel)
                                        .font(.system(size: 13.5))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .listRowBackground(LeverTheme.surface)
                                } else {
                                    ForEach(Array(repo.files.enumerated()), id: \.element.id) { idx, file in
                                        Button {
                                            Haptics.light()
                                            let commitHash = scopeMode == .committed
                                                ? (selectedCommitByRoot[repo.summary.root.id] ?? repo.commits.first?.hash ?? "HEAD")
                                                : nil
                                            onOpenDiff(repo.summary.root, repo.files, idx, scopeMode, commitHash)
                                        } label: {
                                            HStack(spacing: 10) {
                                                gitStatusBadge(file.status)
                                                VStack(alignment: .leading, spacing: 2) {
                                                    Text((file.path as NSString).lastPathComponent)
                                                        .font(.system(size: 14.5, weight: .medium))
                                                        .foregroundStyle(LeverTheme.inkPrimary)
                                                        .lineLimit(1)
                                                    Text(file.path)
                                                        .font(.system(size: 11.5, design: .monospaced))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                        .lineLimit(1)
                                                        .truncationMode(.head)
                                                }
                                                Spacer(minLength: 4)
                                                if file.binary == true {
                                                    Text(L("二进制", "Binary"))
                                                        .font(.system(size: 11))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                } else {
                                                    HStack(spacing: 5) {
                                                        if file.additions > 0 {
                                                            Text("+\(file.additions)")
                                                                .foregroundStyle(LeverTheme.runningEmerald)
                                                        }
                                                        if file.deletions > 0 {
                                                            Text("−\(file.deletions)")
                                                                .foregroundStyle(LeverTheme.unreadRed)
                                                        }
                                                    }
                                                    .font(.system(size: 11.5, weight: .medium, design: .monospaced).monospacedDigit())
                                                }
                                                Image(systemName: "chevron.right")
                                                    .font(.system(size: 11, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkTertiary.opacity(0.6))
                                            }
                                            .contentShape(Rectangle())
                                        }
                                        .buttonStyle(.plain)
                                        .listRowBackground(LeverTheme.surface)
                                    }
                                }
                            } header: {
                                HStack(spacing: 6) {
                                    Image(systemName: "arrow.triangle.branch")
                                        .font(.system(size: 11))
                                    Text(repo.summary.root.displayName)
                                        .font(.system(size: 12.5, weight: .semibold))
                                    if let branch = repo.summary.branch, !branch.isEmpty {
                                        Text(branch)
                                            .font(.system(size: 11.5, design: .monospaced))
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 1.5)
                                            .background(LeverTheme.surfaceInset, in: Capsule())
                                    }
                                    Spacer()
                                    if !repo.files.isEmpty {
                                        Text(L("\(repo.files.count) 文件", "\(repo.files.count) \(repo.files.count == 1 ? "file" : "files")"))
                                            .font(.system(size: 11.5).monospacedDigit())
                                    }
                                }
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .textCase(nil)
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                    .scrollContentBackground(.hidden)
                    .background(LeverTheme.canvas)
                    .refreshable {
                        await loadChanges(silent: true)
                    }
                }
            }
        }
        .background(LeverTheme.canvas)
        .task(id: LoadKey(mode: scopeMode, selectedCommits: selectedCommitByRoot, reloadToken: reloadToken)) {
            await loadChanges(silent: !repos.isEmpty)
        }
    }

    private var emptyScopeLabel: String {
        switch scopeMode {
        case .working: return L("工作区干净，没有未提交的变更", "Working tree clean — no uncommitted changes")
        case .staged: return L("暂存区没有已暂存的变更", "No staged changes")
        case .unstaged: return L("没有未暂存的修改", "No unstaged changes")
        case .committed: return L("该提交没有可显示的文本文件变更", "No displayable text changes in this commit")
        }
    }

    private func commitPickerRow(for repo: RepoChanges) -> some View {
        let currentHash = selectedCommitByRoot[repo.summary.root.id] ?? repo.commits.first?.hash ?? "HEAD"
        let current = repo.commits.first(where: { $0.hash == currentHash }) ?? repo.commits.first
        return Menu {
            ForEach(repo.commits.prefix(20)) { commit in
                Button {
                    Haptics.light()
                    selectedCommitByRoot[repo.summary.root.id] = commit.hash
                } label: {
                    let label = "\(commit.shortHash) · \(commit.subject)"
                    if commit.hash == current?.hash {
                        Label(label, systemImage: "checkmark")
                    } else {
                        Text(label)
                    }
                }
            }
        } label: {
            HStack(spacing: 8) {
                Text(current?.shortHash ?? "HEAD")
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
                Text(current?.subject ?? L("选择提交", "Select commit"))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .contentShape(Rectangle())
        }
    }

    private func gitStatusBadge(_ status: String) -> some View {
        let letter: String
        let color: Color
        switch status.lowercased() {
        case "added", "a", "untracked", "?":
            letter = status.lowercased().hasPrefix("u") || status == "?" ? "?" : "A"
            color = LeverTheme.runningEmerald
        case "deleted", "d":
            letter = "D"
            color = LeverTheme.unreadRed
        case "renamed", "r":
            letter = "R"
            color = LeverTheme.approvalAmber
        default:
            letter = "M"
            color = LeverTheme.inkSecondary
        }
        return Text(letter)
            .font(.system(size: 11, weight: .bold, design: .monospaced))
            .foregroundStyle(color)
            .frame(width: 22, height: 22)
            .background(color.opacity(0.12), in: RoundedRectangle(cornerRadius: 6, style: .continuous))
    }

    private func loadChanges(silent: Bool) async {
        if !silent { isLoading = true }
        errorMessage = nil
        do {
            let summaryPath = WorkspaceAPI.agentPath(device: device.id, agent: agentId, resource: "git-summary")
            let summaries: [WorkspaceGitSummary] = try await LeverBridge.shared.request("GET", path: summaryPath)
            var loaded: [RepoChanges] = []
            for s in summaries {
                var commits: [WorkspaceGitCommit] = []
                var query: [(String, String)] = [("root", s.root.id), ("mode", scopeMode.apiMode)]
                if scopeMode == .committed {
                    let commitsPath = WorkspaceAPI.agentPath(
                        device: device.id,
                        agent: agentId,
                        resource: "commits",
                        query: [("root", s.root.id)]
                    )
                    commits = (try? await LeverBridge.shared.request("GET", path: commitsPath)) ?? []
                    let head = selectedCommitByRoot[s.root.id] ?? commits.first?.hash ?? "HEAD"
                    query.append(("head", head))
                }
                let diffPath = WorkspaceAPI.agentPath(
                    device: device.id,
                    agent: agentId,
                    resource: "diff",
                    query: query
                )
                let diff: WorkspaceDiffResult = try await LeverBridge.shared.request("GET", path: diffPath)
                var files = diff.files ?? []
                if scopeMode == .working {
                    let known = Set(files.map(\.path))
                    for u in diff.untracked ?? [] where !known.contains(u) {
                        files.append(WorkspaceDiffFile(path: u, status: "untracked", additions: 0, deletions: 0, binary: nil))
                    }
                }
                loaded.append(RepoChanges(summary: s, files: files, commits: commits))
            }
            guard !Task.isCancelled else { return }
            repos = loaded
            isLoading = false
        } catch {
            if !Task.isCancelled {
                errorMessage = error.localizedDescription
                isLoading = false
            }
        }
    }
}

// MARK: - Single File Diff View with Prev/Next File Navigation & Diff Display Options

private struct WorkspaceWorkingDiffView: View {
    let device: DeviceInfo
    let agentId: String
    let root: WorkspaceRoot
    let files: [WorkspaceDiffFile]
    let diffMode: WorkspaceDiffScopeMode
    let commitHash: String?
    let onOpenFile: (String) -> Void

    @State private var currentIndex: Int
    @State private var patch: String?
    @State private var errorMessage: String?
    @State private var ignoreWhitespace = false
    @State private var fullContext = false
    @State private var retryToken = 0

    init(
        device: DeviceInfo,
        agentId: String,
        root: WorkspaceRoot,
        files: [WorkspaceDiffFile],
        initialIndex: Int,
        diffMode: WorkspaceDiffScopeMode = .working,
        commitHash: String? = nil,
        onOpenFile: @escaping (String) -> Void
    ) {
        self.device = device
        self.agentId = agentId
        self.root = root
        self.files = files
        self.diffMode = diffMode
        self.commitHash = commitHash
        self.onOpenFile = onOpenFile
        _currentIndex = State(initialValue: max(0, min(initialIndex, max(0, files.count - 1))))
    }

    private var currentFile: WorkspaceDiffFile? {
        guard files.indices.contains(currentIndex) else { return nil }
        return files[currentIndex]
    }

    private struct FetchKey: Hashable {
        let path: String
        let ignoreWhitespace: Bool
        let fullContext: Bool
        let retry: Int
    }

    var body: some View {
        let file = currentFile
        VStack(spacing: 0) {
            Group {
                if let errorMessage {
                    VStack(spacing: 12) {
                        Text(errorMessage)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        if file?.binary != true {
                            Button(L("重试", "Retry")) { retryToken &+= 1 }
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.surface)
                                .padding(.horizontal, 18)
                                .frame(height: 34)
                                .background(LeverTheme.inkPrimary, in: Capsule())
                                .buttonStyle(.plain)
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else if let patch, let file {
                    UnifiedDiffView(
                        patch: patch,
                        filePath: file.path,
                        emptyMessage: L("此文件当前没有可显示的文本差异", "No displayable text diff for this file"),
                        ignoreWhitespace: $ignoreWhitespace,
                        fullContext: $fullContext,
                        onOpenFile: {
                            onOpenFile(file.path)
                        }
                    )
                } else {
                    ProgressView(L("正在读取差异…", "Loading diff…"))
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(LeverTheme.canvas)
                }
            }

            if files.count > 1 {
                filePagerBar
            }
        }
        .navigationTitle(((file?.path ?? "") as NSString).lastPathComponent)
        .navigationBarTitleDisplayMode(.inline)
        .task(id: FetchKey(
            path: file?.path ?? "",
            ignoreWhitespace: ignoreWhitespace,
            fullContext: fullContext,
            retry: retryToken
        )) {
            guard let file else { return }
            patch = nil
            if file.binary == true {
                errorMessage = L("二进制文件没有文本差异", "No text diff available for binary files")
                return
            }
            errorMessage = nil
            do {
                var query: [(String, String)] = [
                    ("root", root.id),
                    ("mode", diffMode.apiMode),
                    ("path", file.path),
                ]
                if let commitHash, diffMode == .committed {
                    query.append(("head", commitHash))
                }
                if ignoreWhitespace {
                    query.append(("ignoreWhitespace", "true"))
                }
                if fullContext {
                    query.append(("full", "true"))
                }
                let path = WorkspaceAPI.agentPath(
                    device: device.id,
                    agent: agentId,
                    resource: "diff",
                    query: query
                )
                let result: WorkspaceDiffResult = try await LeverBridge.shared.request("GET", path: path)
                if !Task.isCancelled { patch = result.patch }
            } catch {
                if !Task.isCancelled { errorMessage = error.localizedDescription }
            }
        }
    }

    private var filePagerBar: some View {
        HStack(spacing: 10) {
            Button {
                guard currentIndex > 0 else { return }
                Haptics.light()
                currentIndex -= 1
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "chevron.left")
                        .font(.system(size: 11.5, weight: .semibold))
                    Text(L("上一个", "Prev"))
                        .font(.system(size: 12.5, weight: .medium))
                }
                .foregroundStyle(currentIndex > 0 ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                .padding(.horizontal, 10)
                .frame(height: 32)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(currentIndex <= 0)

            Spacer(minLength: 4)

            Menu {
                ForEach(Array(files.enumerated()), id: \.element.id) { idx, item in
                    Button {
                        Haptics.light()
                        currentIndex = idx
                    } label: {
                        if idx == currentIndex {
                            Label(item.path, systemImage: "checkmark")
                        } else {
                            Text(item.path)
                        }
                    }
                }
            } label: {
                HStack(spacing: 4) {
                    Text("\(currentIndex + 1) / \(files.count)")
                        .font(.system(size: 12, weight: .semibold, design: .monospaced).monospacedDigit())
                    Image(systemName: "chevron.up.chevron.down")
                        .font(.system(size: 9.5, weight: .semibold))
                }
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 10)
                .frame(height: 32)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }

            Spacer(minLength: 4)

            Button {
                guard currentIndex < files.count - 1 else { return }
                Haptics.light()
                currentIndex += 1
            } label: {
                HStack(spacing: 4) {
                    Text(L("下一个", "Next"))
                        .font(.system(size: 12.5, weight: .medium))
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11.5, weight: .semibold))
                }
                .foregroundStyle(currentIndex < files.count - 1 ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                .padding(.horizontal, 10)
                .frame(height: 32)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(currentIndex >= files.count - 1)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8)
        .background(LeverTheme.surface)
        .overlay(alignment: .top) {
            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
        }
    }
}

private struct ConditionalNavigationTitle: ViewModifier {
    let title: String?

    func body(content: Content) -> some View {
        if let title {
            content.navigationTitle(title)
        } else {
            content
        }
    }
}

private struct RemoteScreenSheet: View {
    let device: DeviceInfo

    @Environment(\.dismiss) private var dismiss
    @Environment(\.openURL) private var openURL
    @State private var status: ScreenShareStatus?
    @State private var forward: MobilePortForwardInfo?
    @State private var isLoading = true
    @State private var isBusy = false
    @State private var error: String?
    @State private var copied = false

    private var targetPort: Int { status?.port ?? 5900 }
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
                    Text(L("正在检测远程屏幕共享状态…", "Checking remote screen sharing status…"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else if let error {
                    statusCard(icon: "exclamationmark.circle", title: L("无法获取状态", "Unable to Check Status"), detail: error)
                    actionButton(L("重试", "Retry")) { Task { await refresh() } }
                } else if let status, !status.enabled {
                    statusCard(
                        icon: "lock.desktopcomputer",
                        title: L("主机未开启远程屏幕共享", "Remote Screen Sharing Is Off"),
                        detail: L("请在「\(device.name)」的 Lever「设置 → 远程与设备」中开启「远程屏幕共享（VNC 5900）」。", "Enable Remote Screen Sharing (VNC 5900) in Lever on \"\(device.name)\" under Settings → Remote & Devices.")
                    )
                    actionButton(L("重新检测", "Check Again")) { Task { await refresh() } }
                } else if let status, !status.listening {
                    statusCard(
                        icon: "desktopcomputer",
                        title: L("未检测到屏幕共享服务", "Screen Sharing Service Not Running"),
                        detail: status.os == "darwin"
                            ? L("请先在「\(device.name)」的「系统设置 → 通用 → 共享 → 屏幕共享」中开启服务。", "Enable Screen Sharing on \"\(device.name)\" under System Settings → General → Sharing → Screen Sharing.")
                            : L("请先在「\(device.name)」本机 127.0.0.1:\(status.port) 启动 VNC 服务。", "Start a VNC server on \"\(device.name)\" at 127.0.0.1:\(status.port) first.")
                    )
                    actionButton(L("重新检测", "Check Again")) { Task { await refresh() } }
                } else if let status {
                    statusCard(
                        icon: "display",
                        title: forward == nil ? L("远程屏幕已就绪", "Remote Screen Ready") : L("加密 VNC 隧道运行中", "Encrypted VNC Tunnel Active"),
                        detail: forward == nil
                            ? L("将在本机开启临时回环隧道转发至 \(device.name) 的 127.0.0.1:\(status.port)\(status.banner.map { "（\($0)）" } ?? "")。", "Opens a temporary local loopback tunnel forwarding to 127.0.0.1:\(status.port) on \(device.name)\(status.banner.map { " (\($0))" } ?? "").")
                            : L("保持 Lever 在前台或后台运行，使用任意 VNC 客户端连接下方地址即可查看远程桌面。", "Keep Lever running and connect any VNC client to the address below to view the remote desktop.")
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
                            actionButton(L("打开 VNC 客户端", "Open VNC Client"), prominent: true) {
                                if let url = URL(string: "vnc://\(addr)") {
                                    openURL(url)
                                }
                            }
                            actionButton(L("停止隧道", "Stop Tunnel")) {
                                Task { await stopTunnel() }
                            }
                        }
                    } else {
                        actionButton(isBusy ? L("正在启动…", "Starting…") : L("开启加密隧道", "Start Encrypted Tunnel"), prominent: true) {
                            Task { await startTunnel() }
                        }
                        .disabled(isBusy)
                    }
                }
            }
            .padding(20)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(LeverTheme.canvas)
            .navigationTitle(L("远程屏幕", "Remote Screen"))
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
        .presentationDetents([.medium])
        .task { await refresh() }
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

    @ViewBuilder
    private func actionButton(_ label: String, prominent: Bool = false, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(label)
                .font(.system(size: 14, weight: .medium))
                .frame(maxWidth: .infinity)
                .frame(height: 40)
                .foregroundStyle(prominent ? LeverTheme.canvas : LeverTheme.inkPrimary)
                .background(
                    prominent ? LeverTheme.inkPrimary : LeverTheme.surfaceInset,
                    in: RoundedRectangle(cornerRadius: 10, style: .continuous)
                )
        }
        .buttonStyle(.plain)
    }

    @MainActor
    private func refresh() async {
        isLoading = true
        error = nil
        do {
            async let st = WorkspaceAPI.fetchScreenShare(device: device.id)
            async let list = WorkspaceAPI.listPortForwards()
            let fetched = try await st
            status = fetched
            let forwards = (try? await list) ?? []
            forward = forwards.first(where: { $0.nodeId == device.id && $0.remotePort == fetched.port })
        } catch let err {
            error = err.localizedDescription
        }
        isLoading = false
    }

    @MainActor
    private func startTunnel() async {
        isBusy = true
        error = nil
        do {
            forward = try await WorkspaceAPI.startPortForward(device: device.id, port: targetPort)
            Haptics.light()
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
