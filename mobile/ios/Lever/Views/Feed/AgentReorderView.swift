import SwiftUI

/// Compact row rendered inside native `List` reorder mode (both in-place in `FeedView`
/// and inside the Settings reorder sheet). Relies on UIKit/SwiftUI's native drag handle
/// in `.editMode(.active)` for 120fps auto-scrolling drag-and-drop with smooth displacement.
struct AgentReorderRowView: View {
    let store: LeverStore
    let row: AgentFeedRow
    let showDeviceBadge: Bool

    private var subtitleText: String {
        let preview = row.cleanPreview.isEmpty ? row.preview : row.cleanPreview
        return preview.isEmpty ? L("暂无消息", "No messages") : preview
    }

    var body: some View {
        HStack(alignment: .center, spacing: 12) {
            AgentAvatarView(
                name: row.name,
                avatar: row.avatar,
                avatarSpec: row.avatarSpec,
                deviceId: row.device.id,
                store: store,
                seed: row.id,
                size: 40
            )

            VStack(alignment: .leading, spacing: 3) {
                HStack(alignment: .center, spacing: 6) {
                    Text(row.name)
                        .font(.system(size: 15.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)

                    if showDeviceBadge {
                        Text(row.device.name)
                            .font(.system(size: 10.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 1.5)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                    }
                }

                Text(subtitleText)
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }

            Spacer(minLength: 4)
        }
        .padding(.vertical, 10)
        .contentShape(Rectangle())
    }
}

/// Shared native drag-to-reorder `List` used by both `FeedView` (in-place reorder mode)
/// and `AgentReorderSheetView` (launched from `SettingsView`).
struct AgentReorderListView: View {
    let store: LeverStore
    let rows: [AgentFeedRow]
    let showDeviceBadge: Bool
    let onMove: (IndexSet, Int) -> Void

    var body: some View {
        List {
            ForEach(rows) { row in
                AgentReorderRowView(
                    store: store,
                    row: row,
                    showDeviceBadge: showDeviceBadge
                )
                .deleteDisabled(true)
                .listRowInsets(EdgeInsets(top: 0, leading: 16, bottom: 0, trailing: 16))
                .listRowBackground(LeverTheme.surface)
                .listRowSeparatorTint(LeverTheme.hairline)
            }
            .onMove(perform: onMove)
        }
        .listStyle(.plain)
        .scrollContentBackground(.hidden)
        .background(LeverTheme.canvas)
        .environment(\.editMode, .constant(.active))
    }
}

/// Modal sheet launched from `SettingsView` to arrange manual chat order.
struct AgentReorderSheetView: View {
    @Bindable var store: LeverStore
    @Environment(\.dismiss) private var dismiss
    @State private var selectedDeviceId: String? = nil

    private var hasMultipleDevices: Bool {
        store.hostDevices.count > 1
    }

    private var activeSelectedDeviceId: String? {
        guard let id = selectedDeviceId,
              store.hostDevices.contains(where: { $0.id == id }) else {
            return nil
        }
        return id
    }

    private var visibleRows: [AgentFeedRow] {
        guard let deviceId = activeSelectedDeviceId else {
            return store.cachedFeedRows
        }
        return store.cachedFeedRows.filter { $0.device.id == deviceId }
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                VStack(spacing: 10) {
                    HStack(spacing: 6) {
                        Image(systemName: "line.3.horizontal")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("拖动右侧手柄调整顺序，调整后自动切换为手动排序", "Drag handles to reorder. Switches to manual sort automatically."))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Spacer(minLength: 0)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 10)
                .background(LeverTheme.surface)
                .overlay(alignment: .bottom) {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if visibleRows.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "arrow.up.arrow.down")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("暂无可排序的 Agent 对话", "No Agent chats to reorder"))
                            .font(.system(size: 14.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    AgentReorderListView(
                        store: store,
                        rows: visibleRows,
                        showDeviceBadge: hasMultipleDevices && activeSelectedDeviceId == nil,
                        onMove: { from, to in
                            Haptics.light()
                            store.moveAgents(
                                visibleIds: visibleRows.map(\.id),
                                fromOffsets: from,
                                toOffset: to
                            )
                        }
                    )
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(L("调整手动顺序", "Reorder Agents"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Menu {
                        Button {
                            store.resetManualAgentOrder(using: .recent)
                        } label: {
                            Label(L("按最近活跃重排", "Sort by Recent Activity"), systemImage: "clock")
                        }
                        Button {
                            store.resetManualAgentOrder(using: .name)
                        } label: {
                            Label(L("按名称重排", "Sort by Name"), systemImage: "textformat.abc")
                        }
                    } label: {
                        Text(L("重置", "Reset"))
                            .font(.system(size: 15))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .disabled(store.cachedFeedRows.count < 2)
                }

                if hasMultipleDevices {
                    ToolbarItem(placement: .topBarTrailing) {
                        LiquidGlassDeviceFilterMenu(
                            hosts: store.hostDevices,
                            selectedDeviceId: $selectedDeviceId,
                            useGlassChrome: false
                        )
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        Haptics.light()
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .onChange(of: store.hostDevices) { _, hosts in
                if let current = selectedDeviceId, !hosts.contains(where: { $0.id == current }) {
                    selectedDeviceId = nil
                }
            }
        }
    }
}
