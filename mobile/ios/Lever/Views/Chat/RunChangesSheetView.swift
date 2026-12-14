import SwiftUI

struct RunChangesSheetView: View {
    struct TurnPatch: Decodable {
        let root: Group.Root
        let reported: Bool
        let files: [File]?
        let error: String?
    }
    struct Review: Decodable {
        let turnDiff: TurnPatch?
        let changes: [Group]
    }
    struct Group: Decodable {
        struct Root: Decodable { let id: String }
        let root: Root
        let files: [File]?
    }
    struct File: Decodable, Hashable, Identifiable {
        let path, status: String
        let additions, deletions: Int
        let binary: Bool?
        var id: String { path }
    }

    let device: DeviceInfo?
    let agent: String
    var agentRoots: [WorkspaceRoot] = []
    let run: ArchiveRecord

    @State private var groups: [Group]?
    @State private var resolvedRoots: [WorkspaceRoot] = []
    @State private var error: String?
    @State private var retry = 0
    @State private var showWorkspace = false
    @Environment(\.dismiss) private var dismiss

    private var effectiveRoots: [WorkspaceRoot] {
        resolvedRoots.isEmpty ? agentRoots : resolvedRoots
    }

    var body: some View {
        NavigationStack {
            List {
                if let error {
                    Text(error)
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Button(L("重试", "Retry")) { retry += 1 }
                } else if let groups {
                    if groups.allSatisfy({ ($0.files ?? []).isEmpty }) {
                        Text(L("本轮没有可查看的文件变更", "No file changes in this turn"))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .listRowBackground(LeverTheme.surface)
                    }
                    ForEach(groups, id: \.root.id) { group in
                        let files = group.files ?? []
                        let wsRoot = effectiveRoots.first(where: { $0.id == group.root.id })
                            ?? WorkspaceRoot(id: group.root.id, path: group.root.id)
                        Section {
                            ForEach(Array(files.enumerated()), id: \.element.id) { idx, file in
                                NavigationLink {
                                    RunTurnFileDiffView(
                                        device: device,
                                        agent: agent,
                                        root: wsRoot,
                                        runId: run.id,
                                        files: files,
                                        initialIndex: idx
                                    )
                                } label: {
                                    HStack(spacing: 10) {
                                        runStatusBadge(file.status)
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
                                    }
                                }
                                .listRowBackground(LeverTheme.surface)
                            }
                        } header: {
                            if groups.count > 1 {
                                Text(wsRoot.displayName)
                                    .textCase(nil)
                            }
                        }
                    }
                } else {
                    HStack(spacing: 10) {
                        ProgressView()
                        Text(L("正在读取本轮变更", "Loading turn changes"))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .listRowBackground(LeverTheme.surface)
                }
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .background(LeverTheme.canvas)
            .navigationTitle(L("本轮文件变更", "Turn Changes"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
                if NodeAction.workspace.unavailable(on: device) == nil, device != nil {
                    ToolbarItem(placement: .primaryAction) {
                        Button(L("工作区", "Workspace")) {
                            Haptics.light()
                            showWorkspace = true
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                    }
                }
            }
            .task(id: retry) {
                error = NodeAction.changes.unavailable(on: device)
                guard error == nil, let device else { return }
                do {
                    async let reviewTask: Review = LeverBridge.shared.request(
                        "GET",
                        path: peerGitPath(device.id, agent, "changes", ["run": run.id])
                    )
                    if agentRoots.isEmpty,
                       NodeAction.workspace.unavailable(on: device) == nil,
                       let fetched = try? await WorkspaceAPI.fetchRoots(device: device.id, agent: agent) {
                        resolvedRoots = fetched.roots
                    }
                    let review = try await reviewTask
                    if let native = review.turnDiff {
                        if native.reported && (native.error ?? "").isEmpty {
                            groups = [Group(root: native.root, files: native.files)]
                        } else {
                            groups = []
                        }
                    } else {
                        groups = review.changes
                    }
                } catch { self.error = error.localizedDescription }
            }
        }
        .tint(LeverTheme.inkPrimary)
        .sheet(isPresented: $showWorkspace) {
            if let device {
                WorkspaceSheetView(
                    device: device,
                    agentId: agent,
                    initialRoots: effectiveRoots,
                    initialTab: .changes
                )
            }
        }
    }

    private func runStatusBadge(_ status: String) -> some View {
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
}

private func peerGitPath(_ device: String, _ agent: String, _ resource: String, _ parameters: [String: String]) -> String {
    var path = URLComponents()
    path.path = "/api/nodes/\(device)/agents/\(agent)/\(resource)"
    path.queryItems = parameters.map { URLQueryItem(name: $0.key, value: $0.value) }
    return path.string ?? ""
}

private struct RunTurnFileDiffView: View {
    struct Response: Decodable { let patch: String }
    let device: DeviceInfo?
    let agent: String
    let root: WorkspaceRoot
    let runId: String
    let files: [RunChangesSheetView.File]

    @State private var currentIndex: Int
    @State private var patch: String?
    @State private var message: String?
    @State private var ignoreWhitespace = false
    @State private var fullContext = false
    @State private var retry = 0
    @State private var openSourceFilePath: String?

    init(
        device: DeviceInfo?,
        agent: String,
        root: WorkspaceRoot,
        runId: String,
        files: [RunChangesSheetView.File],
        initialIndex: Int
    ) {
        self.device = device
        self.agent = agent
        self.root = root
        self.runId = runId
        self.files = files
        _currentIndex = State(initialValue: max(0, min(initialIndex, max(0, files.count - 1))))
    }

    private var currentFile: RunChangesSheetView.File? {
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
        let canOpenSource = device != nil && NodeAction.workspace.unavailable(on: device) == nil
        VStack(spacing: 0) {
            Group {
                if let message {
                    VStack(spacing: 12) {
                        Text(message)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        if NodeAction.workspace.unavailable(on: device) == nil && file?.binary != true {
                            Button(L("重试", "Retry")) { retry += 1 }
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
                        emptyMessage: L("此文件当前没有可显示的差异", "No diff available for this file"),
                        ignoreWhitespace: $ignoreWhitespace,
                        fullContext: $fullContext,
                        onOpenFile: canOpenSource ? {
                            openSourceFilePath = file.path
                        } : nil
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
        .navigationDestination(item: $openSourceFilePath) { path in
            if let device {
                WorkspaceFileView(
                    device: device,
                    agentId: agent,
                    root: root,
                    filePath: path
                )
            }
        }
        .task(id: FetchKey(
            path: file?.path ?? "",
            ignoreWhitespace: ignoreWhitespace,
            fullContext: fullContext,
            retry: retry
        )) {
            guard let file else { return }
            patch = nil
            message = NodeAction.workspace.unavailable(on: device)
            guard message == nil, let device else { return }
            if file.binary == true { message = L("二进制文件没有文本差异", "Binary file has no text diff"); return }

            var turnParams: [String: String] = [
                "root": root.id,
                "mode": "turn",
                "run": runId,
                "path": file.path,
            ]
            if ignoreWhitespace { turnParams["ignoreWhitespace"] = "true" }
            if fullContext { turnParams["full"] = "true" }

            // Prefer exact turn snapshot diff when host supports it; seamlessly fall back to working diff on older hosts.
            if let result: Response = try? await LeverBridge.shared.request(
                "GET",
                path: peerGitPath(device.id, agent, "diff", turnParams)
            ), !result.patch.isEmpty {
                if !Task.isCancelled { patch = result.patch }
                return
            }

            var workingParams: [String: String] = [
                "root": root.id,
                "mode": "working",
                "path": file.path,
            ]
            if ignoreWhitespace { workingParams["ignoreWhitespace"] = "true" }
            if fullContext { workingParams["full"] = "true" }

            do {
                let result: Response = try await LeverBridge.shared.request(
                    "GET",
                    path: peerGitPath(device.id, agent, "diff", workingParams)
                )
                if !Task.isCancelled { patch = result.patch }
            } catch {
                if !Task.isCancelled { message = error.localizedDescription }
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
