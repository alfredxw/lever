import SwiftUI

// MARK: - Inline Composer Strip for `/after` (Wait for Upstream Runs)

struct AfterComposerBar: View {
    let selectedIds: [String]
    let candidates: [WaitableRunCandidate]
    let resolvedDependencies: [String: RunDependency]
    let onOpenPicker: () -> Void
    let onRemoveRunId: (String) -> Void
    let onClearMode: () -> Void

    private var candidateById: [String: WaitableRunCandidate] {
        Dictionary(candidates.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
    }

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "clock.arrow.circlepath")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)

            Button {
                Haptics.light()
                onOpenPicker()
            } label: {
                HStack(spacing: 3) {
                    Image(systemName: "plus")
                        .font(.system(size: 10, weight: .bold))
                    Text(selectedIds.isEmpty ? L("选择前置任务", "Select upstream runs") : L("前置 (\(selectedIds.count))", "After (\(selectedIds.count))"))
                        .font(.system(size: 11.5, weight: .semibold))
                }
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(LeverTheme.glassControlFill)
                .foregroundStyle(LeverTheme.inkPrimary)
                .clipShape(Capsule())
            }
            .buttonStyle(.plain)

            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 5) {
                    ForEach(selectedIds, id: \.self) { runId in
                        let candidate = candidateById[runId]
                        let resolved = resolvedDependencies[runId]
                        let title = candidate?.title ?? resolved?.title ?? String(runId.prefix(8))
                        let status = candidate?.run.status ?? resolved?.status ?? "queued"
                        let blocked = resolved?.blocked ?? false
                        HStack(spacing: 4) {
                            DependencyStatusIcon(status: status, blocked: blocked, size: 10.5)
                            Text(title)
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(isDependencyBlocked(status: status, blocked: blocked) ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                                .lineLimit(1)
                                .frame(maxWidth: 120, alignment: .leading)
                            Button {
                                Haptics.light()
                                onRemoveRunId(runId)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 8.5, weight: .bold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .buttonStyle(.plain)
                        }
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3.5)
                        .background(LeverTheme.glassControlFill)
                        .clipShape(Capsule())
                    }
                }
            }
            .frame(maxWidth: .infinity)

            Button {
                Haptics.light()
                onClearMode()
            } label: {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: 15))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("退出等待前置任务", "Cancel waiting on runs"))
        }
        .padding(.bottom, 2)
    }
}

// MARK: - Wait Run Picker Sheet (Desktop WaitRunPicker.tsx Parity)

struct WaitRunPickerSheet: View {
    let deviceId: String
    let store: LeverStore
    let candidates: [WaitableRunCandidate]
    @Binding var selectedIds: [String]
    @Environment(\.dismiss) private var dismiss

    private var selectedSet: Set<String> { Set(selectedIds) }
    private var sameScope: [WaitableRunCandidate] { candidates.filter(\.sameScope) }
    private var otherScope: [WaitableRunCandidate] { candidates.filter { !$0.sameScope } }
    private var selectedCandidateCount: Int {
        candidates.filter { selectedSet.contains($0.id) }.count
    }
    private var allSelected: Bool {
        !candidates.isEmpty && selectedCandidateCount == candidates.count
    }

    var body: some View {
        NavigationStack {
            Group {
                if candidates.isEmpty {
                    VStack(spacing: 12) {
                        Image(systemName: "clock")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("当前没有运行中或排队中的任务", "No running or queued tasks"))
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        Text(L("当同设备上有其他正在运行或排队的对话时，可在此选择让新消息等待它们完成后再执行。", "When other chats are running or queued on this device, select them here to wait until they finish."))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 28)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    List {
                        Section {
                            HStack {
                                Text(L("已选 \(selectedCandidateCount) / \(candidates.count)", "Selected \(selectedCandidateCount) / \(candidates.count)"))
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Spacer()
                                if !selectedIds.isEmpty && !allSelected {
                                    Button(L("清空", "Clear")) {
                                        Haptics.light()
                                        selectedIds = []
                                    }
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .buttonStyle(.plain)
                                    .padding(.trailing, 10)
                                }
                                Button(allSelected ? L("取消全选", "Deselect All") : L("全选", "Select All")) {
                                    Haptics.light()
                                    if allSelected {
                                        selectedIds = []
                                    } else {
                                        var next = selectedIds
                                        for c in candidates where !selectedSet.contains(c.id) {
                                            next.append(c.id)
                                        }
                                        selectedIds = Array(next.prefix(50))
                                    }
                                }
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .buttonStyle(.plain)
                            }
                        }

                        if !sameScope.isEmpty {
                            Section(L("当前目录", "Current Workspace")) {
                                ForEach(sameScope) { item in
                                    candidateRow(item)
                                }
                            }
                        }

                        if !otherScope.isEmpty {
                            Section(sameScope.isEmpty ? L("运行中的任务", "Running Tasks") : L("其他目录", "Other Workspaces")) {
                                ForEach(otherScope) { item in
                                    candidateRow(item)
                                }
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                    .scrollContentBackground(.hidden)
                    .background(LeverTheme.canvas)
                }
            }
            .navigationTitle(L("等待前置任务", "Wait for Runs"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .fontWeight(.semibold)
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func candidateRow(_ item: WaitableRunCandidate) -> some View {
        let checked = selectedSet.contains(item.id)
        let progress = isRunWaiting(item.run) ? dependencyProgress(item.run.waitingOn) : nil
        let statusText: String = {
            if let p = progress {
                return L("等待前置 \(p.completed)/\(p.total)", "Waiting \(p.completed)/\(p.total)")
            }
            return runStatusLabel(item.run.status)
        }()
        let meta = [item.agent?.title, item.directoryLabel.isEmpty ? nil : item.directoryLabel, statusText]
            .compactMap { $0 }
            .filter { !$0.isEmpty }
            .joined(separator: " · ")

        return Button {
            Haptics.light()
            if checked {
                selectedIds.removeAll { $0 == item.id }
            } else if selectedIds.count < 50 {
                selectedIds.append(item.id)
            }
        } label: {
            HStack(spacing: 10) {
                Image(systemName: checked ? "checkmark.circle.fill" : "circle")
                    .font(.system(size: 19))
                    .foregroundStyle(checked ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)

                if let agent = item.agent {
                    AgentAvatarView(
                        name: agent.title ?? agent.id,
                        avatar: agent.avatar,
                        avatarSpec: agent.avatarSpec,
                        deviceId: deviceId,
                        store: store,
                        seed: "\(deviceId):\(agent.id)",
                        size: 26
                    )
                }

                VStack(alignment: .leading, spacing: 2.5) {
                    HStack(spacing: 5) {
                        DependencyStatusIcon(status: item.run.status ?? "queued", size: 11)
                        Text(item.title)
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                    }
                    if !meta.isEmpty {
                        Text(meta)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }
                Spacer(minLength: 4)
            }
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}
