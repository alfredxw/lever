import SwiftUI
import UIKit

/// Option A: Native Liquid Glass "Choose an Agent" sheet presented immediately when the
/// Share Extension hands off images/files/text to the main Lever app.
struct ShareToAgentSheetView: View {
    @Bindable var store: LeverStore
    let batch: SharedInboxBatch
    let onSelectAgent: (AgentFeedRow) -> Void
    let onRemoveItem: (String) -> Void
    let onCancel: () -> Void

    @State private var searchText = ""
    @State private var selectedDeviceId: String? = nil
    @State private var thumbnails: [String: UIImage] = [:]

    private var hasMultipleDevices: Bool {
        store.hostDevices.count > 1
    }

    private var filteredRows: [AgentFeedRow] {
        let hidden = Set(store.hiddenAgentKeys)
        let baseRows: [AgentFeedRow] = {
            let visible = store.cachedFeedRows.filter { !hidden.contains($0.id) }
            return visible.isEmpty ? store.cachedFeedRows : visible
        }()

        let deviceScoped: [AgentFeedRow]
        if let devId = selectedDeviceId, !devId.isEmpty {
            deviceScoped = baseRows.filter { $0.device.id == devId }
        } else {
            deviceScoped = baseRows
        }

        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return deviceScoped }
        return deviceScoped.filter { row in
            row.name.lowercased().contains(q)
                || row.device.name.lowercased().contains(q)
                || row.cleanPreview.lowercased().contains(q)
                || row.preview.lowercased().contains(q)
        }
    }

    private var trimmedSharedText: String? {
        let trimmed = (batch.sharedText ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? nil : trimmed
    }

    var body: some View {
        VStack(spacing: 0) {
            headerBar

            mediaPreviewSection

            LiquidGlassSearchField(
                placeholder: L("搜索 Agent 或电脑名称", "Search Agents or computers"),
                text: $searchText
            )
            .padding(.horizontal, 16)
            .padding(.bottom, hasMultipleDevices ? 8 : 10)

            if hasMultipleDevices {
                DeviceFilterStrip(
                    hosts: store.hostDevices,
                    selectedDeviceId: $selectedDeviceId
                )
                .padding(.horizontal, 16)
                .padding(.bottom, 10)
            }

            agentListSection
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .task(id: batch.items.map(\.id)) {
            await loadMissingThumbnails()
        }
    }

    // MARK: - Header

    private var headerBar: some View {
        HStack(spacing: 10) {
            LiquidGlassIconButton(
                systemImage: "xmark",
                accessibilityLabel: L("取消分享", "Cancel share"),
                size: 34,
                iconSize: 13,
                action: onCancel
            )

            Spacer(minLength: 4)

            VStack(spacing: 2) {
                Text(L("选择接收的 Agent", "Choose an Agent"))
                    .font(.system(size: 16, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                Text(L("轻点 Agent 立即进入对话草稿", "Tap an Agent to open draft composer"))
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }

            Spacer(minLength: 4)

            if hasMultipleDevices {
                LiquidGlassDeviceFilterMenu(
                    hosts: store.hostDevices,
                    selectedDeviceId: $selectedDeviceId,
                    size: 34
                )
            } else {
                Color.clear
                    .frame(width: 34, height: 34)
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 14)
        .padding(.bottom, 10)
    }

    // MARK: - Media Preview Strip

    @ViewBuilder
    private var mediaPreviewSection: some View {
        VStack(spacing: 8) {
            if batch.items.count == 1, let single = batch.items.first {
                singleItemCard(single)
            } else if batch.items.count > 1 {
                multiItemsStrip
            } else if let text = trimmedSharedText {
                sharedTextCard(text)
            }

            if !batch.items.isEmpty, let text = trimmedSharedText {
                HStack(spacing: 6) {
                    Image(systemName: "text.quote")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(text)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 7)
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                )
            }

            if batch.truncatedCount > 0 {
                HStack(spacing: 6) {
                    Image(systemName: "info.circle.fill")
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(
                        L(
                            "已选取前 \(LeverSharedInboxStore.maxItems) 项，超出上限的 \(batch.truncatedCount) 项已跳过",
                            "Included first \(LeverSharedInboxStore.maxItems) items; \(batch.truncatedCount) skipped"
                        )
                    )
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
                    Spacer(minLength: 0)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 10)
    }

    private func singleItemCard(_ item: SharedInboxItem) -> some View {
        let metaParts = [item.dimensionText, LeverSharedInboxStore.formattedByteSize(item.fileSize)]
            .compactMap { $0 }
            .filter { !$0.isEmpty }
        let badgeText: String = {
            switch item.kind {
            case .image: return L("1 张图", "1 image")
            case .video: return L("1 个视频", "1 video")
            case .file: return L("1 个文件", "1 file")
            }
        }()

        return HStack(spacing: 11) {
            thumbnailBox(for: item, size: 52, cornerRadius: 11)

            VStack(alignment: .leading, spacing: 3) {
                Text(item.fileName)
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                if !metaParts.isEmpty {
                    Text(metaParts.joined(separator: " · "))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 6)

            Text(badgeText)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(LeverTheme.surfacePill, in: Capsule())
        }
        .padding(9)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    private var multiItemsStrip: some View {
        let countLabel: String = batch.allImages
            ? L("\(batch.items.count) 张图片", "\(batch.items.count) images")
            : L("\(batch.items.count) 个附件", "\(batch.items.count) items")

        return HStack(spacing: 10) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 10) {
                    ForEach(batch.items) { item in
                        ZStack(alignment: .topTrailing) {
                            thumbnailBox(for: item, size: 56, cornerRadius: 12)

                            Button {
                                onRemoveItem(item.id)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 9, weight: .bold))
                                    .foregroundStyle(LeverTheme.canvas)
                                    .frame(width: 19, height: 19)
                                    .background(LeverTheme.inkPrimary, in: Circle())
                                    .shadow(color: Color.black.opacity(0.22), radius: 3, x: 0, y: 1)
                            }
                            .buttonStyle(.plain)
                            .offset(x: 5, y: -5)
                            .accessibilityLabel(L("移除 \(item.fileName)", "Remove \(item.fileName)"))
                        }
                        .padding(.top, 5)
                        .padding(.trailing, 5)
                    }
                }
                .padding(.leading, 2)
            }

            VStack(alignment: .trailing, spacing: 2) {
                Text(countLabel)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                Text(L("将加入附件", "Added to draft"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            }
            .fixedSize()
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    private func sharedTextCard(_ text: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: text.lowercased().hasPrefix("http") ? "link" : "doc.text")
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 40, height: 40)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))

            Text(text)
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)

            Spacer(minLength: 4)
        }
        .padding(10)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    @ViewBuilder
    private func thumbnailBox(for item: SharedInboxItem, size: CGFloat, cornerRadius: CGFloat) -> some View {
        ZStack {
            if let img = thumbnails[item.id] {
                Image(uiImage: img)
                    .resizable()
                    .scaledToFill()
            } else {
                LeverTheme.surfaceInset
                Image(systemName: iconName(for: item))
                    .font(.system(size: size * 0.36, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }

            if item.isVideo {
                Image(systemName: "play.fill")
                    .font(.system(size: 11, weight: .bold))
                    .foregroundStyle(.white)
                    .padding(5)
                    .background(Color.black.opacity(0.55), in: Circle())
            }
        }
        .frame(width: size, height: size)
        .clipShape(RoundedRectangle(cornerRadius: cornerRadius, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
    }

    private func iconName(for item: SharedInboxItem) -> String {
        switch item.kind {
        case .image: return "photo"
        case .video: return "video.fill"
        case .file: return "doc.fill"
        }
    }

    // MARK: - Agent Picker List

    private var agentListSection: some View {
        let rows = filteredRows
        let pinnedSet = Set(store.pinnedAgentKeys)
        let isManualSort = store.agentSortPreference == .manual
        let showDeviceTag = hasMultipleDevices && selectedDeviceId == nil

        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if rows.isEmpty {
                    emptyAgentState
                        .frame(maxWidth: .infinity)
                        .padding(.top, 48)
                        .padding(.horizontal, 24)
                } else {
                    Text(
                        hasMultipleDevices
                            ? L("可用 Agent（按首页排序）", "Available Agents")
                            : L("最近活跃", "Recent")
                    )
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(.horizontal, 20)
                    .padding(.top, 2)
                    .padding(.bottom, 7)

                    VStack(spacing: 0) {
                        ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                            agentRowView(
                                row: row,
                                isPinned: pinnedSet.contains(row.id) && !isManualSort,
                                isLastShared: store.lastSharedAgentKey == row.id,
                                showDeviceTag: showDeviceTag || !row.device.online
                            )

                            if index < rows.count - 1 {
                                Rectangle()
                                    .fill(LeverTheme.hairline)
                                    .frame(height: 0.5)
                                    .padding(.leading, 66)
                            }
                        }
                    }
                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 18, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 18, style: .continuous)
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .padding(.horizontal, 14)
                    .padding(.bottom, 24)
                }
            }
        }
        .scrollDismissesKeyboard(.interactively)
    }

    private func agentRowView(
        row: AgentFeedRow,
        isPinned: Bool,
        isLastShared: Bool,
        showDeviceTag: Bool
    ) -> some View {
        let subtitle: String = {
            let clean = row.cleanPreview.trimmingCharacters(in: .whitespacesAndNewlines)
            if !clean.isEmpty { return clean }
            let raw = row.preview.trimmingCharacters(in: .whitespacesAndNewlines)
            if !raw.isEmpty { return raw }
            return row.model ?? row.device.name
        }()

        return Button {
            onSelectAgent(row)
        } label: {
            HStack(alignment: .center, spacing: 11) {
                ZStack(alignment: .bottomTrailing) {
                    AgentAvatarView(
                        name: row.name,
                        avatar: row.avatar,
                        avatarSpec: row.avatarSpec,
                        deviceId: row.device.id,
                        store: store,
                        seed: row.id,
                        size: 42
                    )

                    if row.isRunning {
                        Circle()
                            .fill(LeverTheme.runningEmerald)
                            .frame(width: 11, height: 11)
                            .overlay(
                                Circle()
                                    .strokeBorder(LeverTheme.surface, lineWidth: 2)
                            )
                            .offset(x: 1, y: 1)
                    }
                }

                VStack(alignment: .leading, spacing: 3) {
                    HStack(alignment: .center, spacing: 6) {
                        Text(row.name)
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if isPinned {
                            Image(systemName: "pin.fill")
                                .font(.system(size: 9.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }

                        if isLastShared {
                            Text(L("上次分享", "Last used"))
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .fixedSize()
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                                .overlay(
                                    Capsule()
                                        .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                                )
                        }

                        if showDeviceTag {
                            let label = row.device.online
                                ? row.device.name
                                : "\(row.device.name)\(L(" · 离线", " · Offline"))"
                            Text(label)
                                .font(.system(size: 10, weight: .semibold))
                                .foregroundStyle(row.device.online ? LeverTheme.inkSecondary : LeverTheme.approvalAmber)
                                .lineLimit(1)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 2)
                                .background(
                                    row.device.online ? LeverTheme.surfacePill : LeverTheme.approvalAmberSoft,
                                    in: Capsule()
                                )
                        }
                    }

                    Text(subtitle)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                }

                Spacer(minLength: 6)

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 11)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private var emptyAgentState: some View {
        if store.cachedFeedRows.isEmpty && (store.isSyncing || store.isForegroundSyncing) {
            VStack(spacing: 10) {
                ProgressView()
                    .tint(LeverTheme.inkSecondary)
                Text(L("正在同步 Agent 列表…", "Syncing Agents…"))
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
        } else if !searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 24))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("没有匹配的 Agent", "No matching Agents"))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
        } else {
            VStack(spacing: 8) {
                Image(systemName: "bubble.left.and.bubble.right")
                    .font(.system(size: 24))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("暂无可用的 Agent", "No Agents available"))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
        }
    }

    // MARK: - Thumbnail Loading

    private func loadMissingThumbnails() async {
        for item in batch.items where item.isImage || item.isVideo {
            if thumbnails[item.id] != nil { continue }
            guard let url = LeverSharedInboxStore.fileURL(batchId: batch.id, storedFileName: item.storedFileName) else {
                continue
            }
            if let img = await ComposerMediaHelper.thumbnailForFile(url: url, isVideo: item.isVideo),
               !Task.isCancelled {
                thumbnails[item.id] = img
            }
        }
    }
}
