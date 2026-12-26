import Nuke
import PhotosUI
import SwiftUI
import UIKit
import WebKit

/// Notes of the selected devices, supporting project filtering, task progress telemetry,
/// 120Hz swipe actions, and archive/trash lifecycle.
struct NotesListView: View {
    @Bindable var works: WorksStore
    let devices: [String]
    var search: String = ""
    var topContentPadding: CGFloat = 0
    var shouldWarmEditor: Bool = true
    var onScrollYChange: ((CGFloat) -> Void)? = nil
    var externalSwipeCoordinator: SwipeRowCoordinator? = nil
    let open: (NoteRoute) -> Void
    var onCreateNote: (() -> Void)? = nil

    @MainActor
    static func warmEditorPoolIfNeeded(store: LeverStore, isDark: Bool) {
        NoteWebViewPool.shared.warmIfNeeded(store: store, isDark: isDark)
    }

    @Environment(\.colorScheme) private var scheme
    @State private var stateFilter = "active"
    @State private var projectFilter: String? = nil
    @State private var freeNotesOnly = true
    @State private var movingNoteTarget: (device: String, note: TaskNoteSummary, currentProject: String)? = nil
    @State private var showingNoteReorder = false
    @State private var noteReorderDeviceId: String? = nil
    @State private var localSwipeCoordinator = SwipeRowCoordinator()
    @State private var ftsMatchedKeys: Set<String> = []

    private var swipeCoordinator: SwipeRowCoordinator {
        externalSwipeCoordinator ?? localSwipeCoordinator
    }

    private var term: String { search.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }

    private struct NoteListEntry: Identifiable {
        let device: String
        let note: TaskNoteSummary
        var id: String { WorksStore.key(device, note.id) }
    }

    private var archivedCount: Int {
        devices.reduce(0) { $0 + (works.works[$1]?.notes.filter { $0.state == "archived" }.count ?? 0) }
    }

    private var deletedCount: Int {
        devices.reduce(0) { $0 + (works.works[$1]?.notes.filter { $0.state == "deleted" }.count ?? 0) }
    }

    private var hasNonActive: Bool {
        archivedCount > 0 || deletedCount > 0 || stateFilter != "active"
    }

    private var notesErrors: [(deviceName: String?, message: String)] {
        devices.compactMap { dev in
            guard let err = works.works[dev]?.notesError?.trimmingCharacters(in: .whitespacesAndNewlines),
                  !err.isEmpty else { return nil }
            let name = devices.count > 1 ? works.device(dev)?.name : nil
            return (name, err)
        }
    }

    private var stateScopedNotes: [NoteListEntry] {
        devices.flatMap { device in
            (works.works[device]?.notes ?? [])
                .filter { $0.state == stateFilter }
                .map { NoteListEntry(device: device, note: $0) }
        }
        .filter { entry in
            term.isEmpty
                || works.matchesNoteSearch(entry.device, entry.note, term: term)
                || ftsMatchedKeys.contains(entry.id)
        }
        .sorted { lhs, rhs in
            if stateFilter == "active" {
                let lPin = works.notePinRank(lhs.device, noteId: lhs.note.id)
                let rPin = works.notePinRank(rhs.device, noteId: rhs.note.id)
                if lPin != nil || rPin != nil {
                    if let lp = lPin, let rp = rPin {
                        if lp != rp { return lp < rp }
                    } else {
                        return lPin != nil
                    }
                }
                let lOrd = works.noteOrderRank(lhs.device, noteId: lhs.note.id)
                let rOrd = works.noteOrderRank(rhs.device, noteId: rhs.note.id)
                if lOrd != nil || rOrd != nil {
                    if let lo = lOrd, let ro = rOrd {
                        if lo != ro { return lo < ro }
                    } else {
                        return lOrd != nil
                    }
                }
            }
            let lt = works.noteUpdatedAt(lhs.device, lhs.note)
            let rt = works.noteUpdatedAt(rhs.device, rhs.note)
            if lt != rt { return lt > rt }
            let cmp = lhs.note.title.localizedStandardCompare(rhs.note.title)
            if cmp != .orderedSame { return cmp == .orderedAscending }
            return lhs.id < rhs.id
        }
    }

    private func computeAvailableProjects(from entries: [NoteListEntry]) -> [String] {
        var seen = Set<String>()
        for entry in entries {
            let key = entry.id
            if let raw = (works.drafts[key]?.project ?? entry.note.project)?.trimmedFast,
               !raw.isEmpty {
                seen.insert(raw)
            }
        }
        return seen.sorted { $0.localizedStandardCompare($1) == .orderedAscending }
    }

    var body: some View {
        let scoped = stateScopedNotes
        let projects = computeAvailableProjects(from: scoped)
        let activeProject: String? = (projectFilter != nil && projects.contains(projectFilter!)) ? projectFilter : nil
        let hasProjectNotes = !projects.isEmpty
        let visibleNotes: [NoteListEntry] = {
            if let proj = activeProject {
                return scoped.filter { entry in
                    let resolved = (works.drafts[entry.id]?.project ?? entry.note.project)?.trimmedFast ?? ""
                    return resolved == proj
                }
            }
            if freeNotesOnly && hasProjectNotes && stateFilter == "active" && term.isEmpty {
                return scoped.filter { entry in
                    let resolved = (works.drafts[entry.id]?.project ?? entry.note.project)?.trimmedFast ?? ""
                    return resolved.isEmpty
                }
            }
            return scoped
        }()
        let archived = archivedCount
        let deleted = deletedCount
        let showStatePills = archived > 0 || deleted > 0 || stateFilter != "active"
        let showReorderPill = stateFilter == "active" && !scoped.isEmpty
        let showFilterBar = showStatePills || !projects.isEmpty || showReorderPill

        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if !notesErrors.isEmpty {
                    VStack(alignment: .leading, spacing: 8) {
                        ForEach(Array(notesErrors.enumerated()), id: \.offset) { _, item in
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: "exclamationmark.triangle.fill")
                                    .font(.system(size: 13))
                                    .foregroundStyle(LeverTheme.approvalAmber)
                                    .padding(.top, 1)
                                Text(item.deviceName.map { L("\($0)：\(item.message)", "\($0): \(item.message)") } ?? item.message)
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            .padding(.horizontal, 12)
                            .padding(.vertical, 10)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.approvalAmberSoft, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 6)
                    .padding(.bottom, 6)
                }

                if showFilterBar {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 7) {
                            if showStatePills {
                                noteStatePill(L("活跃", "Active"), tag: "active", count: nil)
                                if archived > 0 || stateFilter == "archived" {
                                    noteStatePill(L("已归档", "Archived"), tag: "archived", count: archived)
                                }
                                if deleted > 0 || stateFilter == "deleted" {
                                    noteStatePill(L("最近删除", "Recently Deleted"), tag: "deleted", count: deleted)
                                }
                            }

                            if showStatePills && !projects.isEmpty {
                                Rectangle()
                                    .fill(LeverTheme.hairlineStrong)
                                    .frame(width: 1, height: 16)
                                    .padding(.horizontal, 2)
                            }

                            if !projects.isEmpty {
                                Button {
                                    Haptics.light()
                                    swipeCoordinator.closeOpenRow()
                                    withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                                        projectFilter = nil
                                        freeNotesOnly = true
                                    }
                                } label: {
                                    let active = activeProject == nil && freeNotesOnly
                                    Text(L("自由笔记", "Free Notes"))
                                        .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                        .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                        .padding(.horizontal, 11)
                                        .frame(height: 30)
                                        .background(
                                            Capsule()
                                                .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                                                .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
                                        )
                                }
                                .buttonStyle(.plain)

                                Button {
                                    Haptics.light()
                                    swipeCoordinator.closeOpenRow()
                                    withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                                        projectFilter = nil
                                        freeNotesOnly = false
                                    }
                                } label: {
                                    let active = activeProject == nil && !freeNotesOnly
                                    Text(L("全部笔记", "All Notes"))
                                        .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                        .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                        .padding(.horizontal, 11)
                                        .frame(height: 30)
                                        .background(
                                            Capsule()
                                                .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                                                .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
                                        )
                                }
                                .buttonStyle(.plain)

                                ForEach(projects, id: \.self) { proj in
                                    projectPill(label: "#\(proj)", value: proj, active: activeProject)
                                }
                            }

                            if showReorderPill {
                                Button {
                                    Haptics.light()
                                    swipeCoordinator.closeOpenRow()
                                    noteReorderDeviceId = scoped.first?.device
                                    showingNoteReorder = true
                                } label: {
                                    HStack(spacing: 4) {
                                        Image(systemName: "arrow.up.arrow.down")
                                            .font(.system(size: 10.5, weight: .semibold))
                                        Text(L("排序", "Reorder"))
                                            .font(.system(size: 12.5, weight: .medium))
                                    }
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .padding(.horizontal, 11)
                                    .frame(height: 30)
                                    .background(
                                        Capsule()
                                            .fill(LeverTheme.surface)
                                            .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                                    )
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 16)
                    }
                    .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
                    .padding(.top, 4)
                    .padding(.bottom, 10)
                }

                if visibleNotes.isEmpty {
                    emptyNotesView(activeProject: activeProject)
                        .padding(.top, 48)
                        .padding(.horizontal, 20)
                } else {
                    let lastNoteKey = visibleNotes.last?.id

                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)
                        .padding(.top, showFilterBar ? 0 : 4)

                    ForEach(visibleNotes) { entry in
                        let rowKey = entry.id
                        SwipeableAgentRow(
                            rowId: rowKey,
                            coordinator: swipeCoordinator,
                            style: .standard,
                            leadingActions: leadingSwipeActions(for: (entry.device, entry.note)),
                            trailingActions: trailingSwipeActions(for: (entry.device, entry.note))
                        ) {
                            noteRow((entry.device, entry.note))
                        }

                        if rowKey != lastNoteKey {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 58)
                                .background(LeverTheme.surface)
                        }
                    }

                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)
                }
            }
            .padding(.top, topContentPadding)
            .padding(.bottom, 28)
        }
        .scrollDismissesKeyboard(.interactively)
        .onScrollGeometryChange(for: CGFloat.self) { geo in
            let scrollY = geo.contentOffset.y + geo.contentInsets.top
            if scrollY < 0 {
                return max(-120, scrollY)
            }
            guard geo.contentSize.height > geo.containerSize.height + 12 else { return 0 }
            return min(max(topContentPadding, 40) + 12, scrollY)
        } action: { _, clampedY in
            onScrollYChange?(clampedY)
        }
        .onScrollPhaseChange { _, newPhase in
            if newPhase == .interacting {
                swipeCoordinator.closeOpenRow()
            }
        }
        .refreshable {
            swipeCoordinator.closeOpenRow()
            await works.refresh(forceReconnect: true)
        }
        .task(id: "\(term)|\(devices.joined(separator: ","))") {
            guard !term.isEmpty else {
                if !ftsMatchedKeys.isEmpty { ftsMatchedKeys = [] }
                return
            }
            ftsMatchedKeys = await works.searchNoteKeys(term: term, devices: devices)
        }
        .task(id: "\(shouldWarmEditor)|\(scheme == .dark)") {
            guard shouldWarmEditor else { return }
            try? await Task.sleep(for: .milliseconds(380))
            guard !Task.isCancelled else { return }
            NoteWebViewPool.shared.warmIfNeeded(store: works.store, isDark: scheme == .dark)
        }
        .sheet(isPresented: Binding(
            get: { movingNoteTarget != nil },
            set: { if !$0 { movingNoteTarget = nil } }
        )) {
            if let target = movingNoteTarget {
                MoveNoteToProjectSheet(
                    works: works,
                    deviceId: target.device,
                    noteId: target.note.id,
                    noteTitle: target.note.title.isEmpty ? L("未命名笔记", "Untitled Note") : target.note.title,
                    currentProject: target.currentProject
                )
            }
        }
        .sheet(isPresented: $showingNoteReorder) {
            WorksNoteReorderSheet(
                works: works,
                scopedDevices: devices,
                initialDeviceId: noteReorderDeviceId
            )
        }
    }

    private func leadingSwipeActions(for entry: (device: String, note: TaskNoteSummary)) -> [SwipeActionItem] {
        guard entry.note.state == "active" else { return [] }
        let isPinned = works.isNotePinned(entry.device, noteId: entry.note.id)
        return [
            SwipeActionItem(
                id: "pin",
                title: isPinned ? L("取消置顶", "Unpin") : L("置顶", "Pin"),
                systemImage: isPinned ? "pin.slash.fill" : "pin.fill",
                background: LeverTheme.inkPrimary,
                foreground: LeverTheme.surface,
                action: {
                    withAnimation(.spring(response: 0.3, dampingFraction: 0.86)) {
                        works.togglePinNote(entry.device, noteId: entry.note.id)
                    }
                }
            ),
        ]
    }

    private func trailingSwipeActions(for entry: (device: String, note: TaskNoteSummary)) -> [SwipeActionItem] {
        let canManage = works.canEditNotes(entry.device)
        guard canManage else { return [] }
        if entry.note.state == "active" {
            return [
                SwipeActionItem(
                    id: "archive",
                    title: L("归档", "Archive"),
                    systemImage: "archivebox.fill",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    action: {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                            works.setNoteState(entry.device, entry.note.id, state: "archived")
                        }
                    }
                ),
                SwipeActionItem(
                    id: "trash",
                    title: L("删除", "Delete"),
                    systemImage: "trash.fill",
                    background: LeverTheme.unreadRed,
                    foreground: .white,
                    labelColor: LeverTheme.unreadRed,
                    action: {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                            works.setNoteState(entry.device, entry.note.id, state: "deleted")
                        }
                    }
                ),
            ]
        } else {
            return [
                SwipeActionItem(
                    id: "restore",
                    title: L("恢复", "Restore"),
                    fullSwipeTitle: L("松手恢复", "Release to Restore"),
                    systemImage: "arrow.uturn.backward",
                    background: LeverTheme.inkPrimary,
                    foreground: LeverTheme.surface,
                    fullSwipeBehavior: .returnHome,
                    action: {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.88)) {
                            works.setNoteState(entry.device, entry.note.id, state: "active")
                        }
                    }
                ),
            ]
        }
    }

    private func noteStatePill(_ label: String, tag: String, count: Int?) -> some View {
        let active = stateFilter == tag
        return Button {
            Haptics.light()
            swipeCoordinator.closeOpenRow()
            withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                stateFilter = tag
                projectFilter = nil
            }
        } label: {
            HStack(spacing: 4.5) {
                Text(label)
                    .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                if let count, count > 0 {
                    Text("\(count)")
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .opacity(active ? 0.85 : 0.65)
                }
            }
            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
            .padding(.horizontal, 12)
            .frame(height: 30)
            .background(
                Capsule()
                    .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                    .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
            )
        }
        .buttonStyle(.plain)
    }

    private func projectPill(label: String, value: String?, active activeProject: String?) -> some View {
        let active = activeProject == value
        return Button {
            Haptics.light()
            swipeCoordinator.closeOpenRow()
            withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                projectFilter = (active && value != nil) ? nil : value
            }
        } label: {
            Text(label)
                .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                .padding(.horizontal, 11)
                .frame(height: 30)
                .background(
                    Capsule()
                        .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                        .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
                )
        }
        .buttonStyle(.plain)
    }

    private func noteRow(_ entry: (device: String, note: TaskNoteSummary)) -> some View {
        let key = WorksStore.key(entry.device, entry.note.id)
        let rawTitle = works.drafts[key]?.title ?? entry.note.title
        let trimmedTitle = rawTitle.trimmingCharacters(in: .whitespacesAndNewlines)
        let shownTitle = trimmedTitle.isEmpty ? L("未命名笔记", "Untitled Note") : trimmedTitle
        let shownProject = (works.drafts[key]?.project ?? entry.note.project)?.trimmingCharacters(in: .whitespacesAndNewlines)
        let snippet = works.noteBodySnippet(entry.device, entry.note.id, matching: term)
        let previewLine = (snippet != nil && snippet != shownTitle)
            ? snippet
            : works.noteFirstPreviewLine(entry.device, entry.note.id, excludingTitle: shownTitle)
        let stats = works.noteTaskStats(entry.device, noteId: entry.note.id)
        let canManage = works.canEditNotes(entry.device)
        let isPinned = entry.note.state == "active" && works.isNotePinned(entry.device, noteId: entry.note.id)
        let isBookmark = entry.note.state == "active" && works.isBookmarkNote(entry.device, noteId: entry.note.id)
        let isDraft = entry.note.state == "active" && works.isDraftNote(entry.device, noteId: entry.note.id)
        let iconName = isPinned ? "pin.fill" : (isBookmark ? "bookmark.fill" : (isDraft ? "note.text" : "doc.text"))
        let folderName: String? = {
            guard let dir = entry.note.directory?.trimmingCharacters(in: .whitespacesAndNewlines), !dir.isEmpty else {
                return nil
            }
            return dir
        }()

        return Button {
            Haptics.light()
            swipeCoordinator.closeOpenRow()
            open(NoteRoute(deviceId: entry.device, noteId: entry.note.id))
        } label: {
            HStack(alignment: .center, spacing: 12) {
                ZStack {
                    RoundedRectangle(cornerRadius: 9, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(width: 34, height: 34)
                    Image(systemName: iconName)
                        .font(.system(size: 14.5, weight: .medium))
                        .foregroundStyle(
                            stats.running > 0
                                ? LeverTheme.runningEmerald
                                : (stats.attention > 0 || stats.review > 0 ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                        )
                }

                VStack(alignment: .leading, spacing: 4) {
                    HStack(spacing: 6) {
                        Text(shownTitle)
                            .font(.system(size: 15.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if entry.note.conflict != nil || works.drafts[key]?.conflict == true {
                            WorkbenchStatusPill(text: L("冲突", "Conflict"), tone: .danger)
                        } else if stats.attention > 0 {
                            WorkbenchStatusPill(text: L("需处理", "Attention"), showDot: true, tone: .danger)
                        } else if stats.review > 0 {
                            WorkbenchStatusPill(text: L("待验收", "Review"), showDot: true, tone: .attention)
                        } else if stats.running > 0 {
                            WorkbenchStatusPill(text: L("\(stats.running) 运行中", "\(stats.running) Running"), showDot: true, tone: .running)
                        } else if works.drafts[key] != nil {
                            WorkbenchStatusPill(text: L("待同步", "Pending Sync"), showDot: true, tone: .neutral)
                        }

                        Spacer(minLength: 4)
                    }

                    if let previewLine, !previewLine.isEmpty {
                        Text(previewLine)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }

                    let hasFooter = stats.total > 0
                        || isPinned
                        || isBookmark
                        || isDraft
                        || (shownProject?.isEmpty == false)
                        || folderName != nil
                        || (devices.count > 1 && works.device(entry.device) != nil)

                    if hasFooter {
                        HStack(spacing: 7) {
                            if isPinned {
                                Text(L("已置顶", "Pinned"))
                            }

                            if isBookmark {
                                Text(L("默认收藏", "Default Bookmark"))
                            }

                            if isDraft {
                                Text(L("默认草稿", "Drafts"))
                            }

                            if stats.total > 0 {
                                HStack(spacing: 3) {
                                    Image(systemName: stats.done == stats.total ? "checkmark.circle.fill" : "checklist")
                                        .font(.system(size: 10.5, weight: .semibold))
                                    Text("\(stats.done)/\(stats.total)")
                                        .monospacedDigit()
                                }
                                .foregroundStyle(
                                    stats.done == stats.total
                                        ? LeverTheme.runningEmerald
                                        : LeverTheme.inkSecondary
                                )
                            }

                            if let project = shownProject, !project.isEmpty {
                                Text("#\(project)")
                            }

                            if let folderName {
                                HStack(spacing: 2.5) {
                                    Image(systemName: "folder")
                                        .font(.system(size: 9.5))
                                    Text(folderName)
                                }
                            }

                            if devices.count > 1, let devName = works.device(entry.device)?.name {
                                Text(devName)
                            }
                        }
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                    }
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 12)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .contextMenu {
            if entry.note.state == "active" {
                Button {
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        works.togglePinNote(entry.device, noteId: entry.note.id)
                    }
                } label: {
                    Label(
                        isPinned ? L("取消置顶", "Unpin Note") : L("置顶笔记", "Pin Note"),
                        systemImage: isPinned ? "pin.slash" : "pin"
                    )
                }
                if canManage {
                    Button {
                        works.setBookmarkNote(entry.device, noteId: isBookmark ? "" : entry.note.id)
                    } label: {
                        Label(
                            isBookmark ? L("取消默认收藏笔记", "Unset Default Bookmark") : L("设为默认收藏笔记", "Set as Default Bookmark"),
                            systemImage: isBookmark ? "bookmark.slash" : "bookmark"
                        )
                    }
                    Button {
                        works.setDraftNote(entry.device, noteId: isDraft ? "" : entry.note.id)
                    } label: {
                        Label(
                            isDraft ? L("取消默认草稿笔记", "Unset Default Drafts") : L("设为默认草稿笔记", "Set as Default Drafts"),
                            systemImage: "note.text"
                        )
                    }
                }
                Button {
                    noteReorderDeviceId = entry.device
                    showingNoteReorder = true
                } label: {
                    Label(L("置顶与排序…", "Pin & Reorder…"), systemImage: "arrow.up.arrow.down")
                }
                if canManage {
                    Divider()
                }
            }
            if canManage {
                if entry.note.state == "active" {
                    Button {
                        movingNoteTarget = (entry.device, entry.note, shownProject ?? "")
                    } label: {
                        Label(
                            (shownProject?.isEmpty == false)
                                ? L("调整所属项目…", "Move to Project…")
                                : L("归入项目…", "Move to Project…"),
                            systemImage: "folder"
                        )
                    }
                    if shownProject?.isEmpty == false {
                        Button {
                            Task {
                                await works.setNoteProject(entry.device, noteId: entry.note.id, project: "")
                            }
                        } label: {
                            Label(L("移至自由笔记", "Move to Free Notes"), systemImage: "folder.badge.minus")
                        }
                    }
                    Divider()
                    Button {
                        works.setNoteState(entry.device, entry.note.id, state: "archived")
                    } label: {
                        Label(L("归档笔记", "Archive Note"), systemImage: "archivebox")
                    }
                    Button(role: .destructive) {
                        works.setNoteState(entry.device, entry.note.id, state: "deleted")
                    } label: {
                        Label(L("移入最近删除", "Move to Recently Deleted"), systemImage: "trash")
                    }
                } else {
                    Button {
                        works.setNoteState(entry.device, entry.note.id, state: "active")
                    } label: {
                        Label(L("恢复为活跃笔记", "Restore Note"), systemImage: "arrow.uturn.backward")
                    }
                }
            }
        }
    }

    private func emptyNotesView(activeProject: String?) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "doc.text")
                .font(.system(size: 32, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)

            Text(
                activeProject != nil
                    ? L("该项目下暂无笔记", "No notes in this project")
                    : (stateFilter == "active" ? (term.isEmpty ? L("还没有工作笔记", "No work notes yet") : L("没有匹配的笔记", "No matching notes")) : L("此列表为空", "This list is empty"))
            )
            .font(.system(size: 15.5, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)

            if activeProject != nil {
                LiquidGlassCapsuleButton(title: L("查看全部笔记", "Show All Notes"), systemImage: "xmark", size: .sm) {
                    projectFilter = nil
                }
                .padding(.top, 2)
            } else if stateFilter == "active" && term.isEmpty {
                Text(L("在笔记中记录需求、拆解待办并直接 @Agent 交接执行；离线修改会在恢复连接后自动同步。", "Capture specs, break down to-dos, and @mention Agents to hand off tasks. Offline edits sync automatically when back online."))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 12)

                if let onCreateNote {
                    LiquidGlassProminentButton(title: L("新建工作笔记", "New Note"), systemImage: "square.and.pencil", size: .sm, action: onCreateNote)
                        .padding(.top, 4)
                }
            }
        }
        .frame(maxWidth: .infinity)
    }
}

// MARK: - Note Editor View (Unified Scrollable Header + Inline Checkboxes/Handover + .md Preview)

private struct NoteLineDispatchContext: Identifiable {
    let task: BoardTask
    let prompt: String
    let images: [JSONValue]
    var id: String { task.id }
}

private struct SharedAttachmentFile: Identifiable {
    let id = UUID()
    let url: URL
}

private struct ActivityShareSheet: UIViewControllerRepresentable {
    let items: [Any]
    func makeUIViewController(context: Context) -> UIActivityViewController {
        UIActivityViewController(activityItems: items, applicationActivities: nil)
    }
    func updateUIViewController(_ uiViewController: UIActivityViewController, context: Context) {}
}

struct NoteEditorView: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let noteId: String
    var onOpenNote: ((NoteRoute) -> Void)? = nil
    var onOpenConversation: ((String, String?, String, String?) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @Environment(\.colorScheme) private var scheme
    @Environment(\.scenePhase) private var scenePhase

    @State private var note: TaskNote?
    @State private var title = ""
    @State private var project = ""
    @State private var hasLoadedIntoWeb = false
    @State private var loadedEditorBaseVersion = ""
    @State private var knownNotesByVersion: [String: TaskNote] = [:]
    @State private var isDismissing = false

    @State private var editor = NoteWebController()
    @State private var mentioning = false
    @State private var showingHandover = false
    @State private var photo: PhotosPickerItem?
    @State private var assets: [String] = []
    @State private var selectedLineTask: BoardTask?
    @State private var dispatchingLine: NoteLineDispatchContext?
    @State private var presentedWebURL: PresentedWebURL?
    @State private var sharedAttachment: SharedAttachmentFile?
    @State private var previewImageItem: MarkdownImagePreviewItem?
    @State private var imageZoomed = false

    private var key: String { WorksStore.key(deviceId, noteId) }
    private var draft: NoteDraft? { works.drafts[key] }
    private var summary: TaskNoteSummary? {
        works.works[deviceId]?.notes.first(where: { $0.id == noteId })
    }
    private var isWebEditorReady: Bool {
        editor.readyNoteId == noteId
    }
    private var appLocale: String {
        AppLocalization.shared.languageTag
    }
    private var currentState: String {
        summary?.state ?? note?.state ?? "active"
    }
    private var editable: Bool { works.canEditNotes(deviceId) && currentState != "deleted" }

    private func isUntitledNoteTitle(_ trimmed: String) -> Bool {
        trimmed.isEmpty
            || trimmed == L("未命名笔记", "Untitled Note")
            || trimmed == "Untitled Note"
            || trimmed == L("未命名笔记", "未命名笔记") // Also match host canonical untitled sentinel
    }

    private var navTitleText: String {
        let raw = !title.isEmpty ? title : (draft?.title ?? works.notes[key]?.title ?? summary?.title ?? "")
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? L("未命名笔记", "Untitled Note") : trimmed
    }

    private var placeholderTitle: String {
        let raw = !title.isEmpty ? title : (draft?.title ?? works.notes[key]?.title ?? summary?.title ?? "")
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        return isUntitledNoteTitle(trimmed) ? "" : trimmed
    }

    private var placeholderProject: String {
        let raw = !project.isEmpty ? project : (draft?.project ?? works.notes[key]?.project ?? summary?.project ?? "")
        return raw.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var placeholderBodyLines: [String] {
        let text = works.cachedNotePlainText(deviceId, noteId)
        guard !text.isEmpty else { return [] }
        return text
            .split(whereSeparator: \.isNewline)
            .map { String($0).trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
            .prefix(14)
            .map { $0 }
    }

    private var syncSubtitle: String? {
        if draft?.conflict == true { return L("冲突", "Conflict") }
        if !works.isOnline(deviceId) { return L("离线编辑", "Offline") }
        return nil
    }

    private var noteExecutions: [TaskExecution] {
        (works.works[deviceId]?.issues ?? []).compactMap { issue in
            guard let ex = issue.execution else { return nil }
            if ex.noteId == noteId || issue.noteId == noteId { return ex }
            return nil
        }
    }

    private var noteWorkflows: [TaskWorkflow] {
        (works.works[deviceId]?.issues ?? [])
            .filter { $0.noteId == noteId || $0.execution?.noteId == noteId || ($0.noteId == nil && $0.noteTaskId != nil) }
            .map(\.workflowBridge)
    }

    var body: some View {
        ZStack {
            LeverTheme.surface.ignoresSafeArea()

            NoteWebView(
                controller: editor,
                deviceId: deviceId,
                works: works,
                isDark: scheme == .dark,
                onOpenWebURL: { url in
                    if let web = PresentedWebURL(url: url) {
                        Haptics.light()
                        presentedWebURL = web
                    } else {
                        UIApplication.shared.open(url)
                    }
                },
                onOpenNote: { linkedId in
                    guard linkedId != noteId else { return }
                    Haptics.light()
                    onOpenNote?(NoteRoute(deviceId: deviceId, noteId: linkedId))
                },
                onOpenAttachment: { assetURL in
                    Task { await openNoteAttachment(assetURL) }
                }
            )
            .ignoresSafeArea(.container, edges: .bottom)
            .opacity(isWebEditorReady ? 1 : 0)
            .allowsHitTesting(isWebEditorReady)

            if !isWebEditorReady {
                noteFirstFramePlaceholder
                    .allowsHitTesting(false)
                    .transition(.opacity)
            }
        }
        .animation(.easeOut(duration: 0.12), value: isWebEditorReady)
        .floatingTopBar {
            if !editor.modalOpen {
                VStack(spacing: 0) {
                    LiquidGlassNavHeader(
                        title: navTitleText,
                        subtitle: syncSubtitle,
                        showsTitle: editor.titleScrolled,
                        onBack: {
                            guard !isDismissing else { return }
                            isDismissing = true
                            Task {
                                await flushPendingEditsAsync()
                                dismiss()
                            }
                        }
                    ) {
                        navTrailingControls
                    }
                    .animation(.spring(response: 0.26, dampingFraction: 0.88), value: editor.titleScrolled)

                    if draft?.conflict == true { conflictBanner }
                    if currentState == "deleted" { deletedBanner }
                }
            }
        }
        .floatingBottomBar {
            if !editor.modalOpen {
                bottomEditingToolbar
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(isPresented: $mentioning) {
            agentMentionPickerSheet
        }
        .sheet(isPresented: $showingHandover) {
            NoteHandoverSheet(works: works, deviceId: deviceId, noteId: noteId)
        }
        .sheet(item: $selectedLineTask) { task in
            TaskDetailView(works: works, task: task) { targetNoteId in
                selectedLineTask = nil
                if targetNoteId != noteId {
                    onOpenNote?(NoteRoute(deviceId: deviceId, noteId: targetNoteId))
                }
            }
        }
        .sheet(item: $dispatchingLine) { ctx in
            DispatchSheet(
                works: works,
                task: ctx.task,
                promptOverride: ctx.prompt,
                images: ctx.images
            )
        }
        .sheet(item: $sharedAttachment) { file in
            ActivityShareSheet(items: [file.url])
                .presentationDetents([.medium, .large])
        }
        .fullScreenCover(item: $previewImageItem) { item in
            MarkdownImageZoomSheet(item: item, zoomed: $imageZoomed)
        }
        .inAppWebSheet(url: $presentedWebURL)
        .onChange(of: photo) { _, item in
            guard let item else { return }
            Task { await insert(item) }
            photo = nil
        }
        .onChange(of: scheme) { _, nextScheme in
            editor.sync(
                editable: editable,
                dark: nextScheme == .dark,
                agents: richAgentPayload(),
                executions: noteExecutions,
                workflows: noteWorkflows,
                handover: works.handovers[key],
                locale: appLocale
            )
        }
        .onChange(of: AppLocalization.shared.languageTag) { _, nextLocale in
            editor.sync(
                editable: editable,
                dark: scheme == .dark,
                agents: richAgentPayload(),
                executions: noteExecutions,
                workflows: noteWorkflows,
                handover: works.handovers[key],
                locale: nextLocale
            )
        }
        .onChange(of: editable) { _, isEditable in
            editor.sync(
                editable: isEditable,
                dark: scheme == .dark,
                agents: richAgentPayload(),
                executions: noteExecutions,
                workflows: noteWorkflows,
                handover: works.handovers[key],
                locale: appLocale
            )
        }
        .onChange(of: noteExecutions) { _, nextExecs in
            editor.sync(
                editable: editable,
                dark: scheme == .dark,
                agents: richAgentPayload(),
                executions: nextExecs,
                workflows: noteWorkflows,
                handover: works.handovers[key],
                locale: appLocale
            )
        }
        .onChange(of: noteWorkflows) { _, nextFlows in
            editor.sync(
                editable: editable,
                dark: scheme == .dark,
                agents: richAgentPayload(),
                executions: noteExecutions,
                workflows: nextFlows,
                handover: works.handovers[key],
                locale: appLocale
            )
        }
        .onChange(of: works.handovers[key]) { _, nextHandover in
            editor.sync(
                editable: editable,
                dark: scheme == .dark,
                agents: richAgentPayload(),
                executions: noteExecutions,
                workflows: noteWorkflows,
                handover: nextHandover,
                locale: appLocale
            )
        }
        .onChange(of: works.lastSaveAck) { _, ack in
            guard let ack, ack.key == key else { return }
            recordKnownNoteVersion(ack.saved)
            note = ack.saved
            loadedEditorBaseVersion = ack.saved.version
            editor.ackSave(
                seq: ack.seq,
                version: ack.version,
                clientEditGen: ack.clientEditGen,
                clientSessionId: ack.clientSessionId,
                merged: ack.merged,
                savedMarkdown: ack.saved.markdown,
                title: ack.saved.title,
                project: ack.saved.project,
                sentMarkdown: ack.sentMarkdown,
                sentTitle: ack.sentTitle,
                sentProject: ack.sentProject
            )
        }
        .onChange(of: works.notes[key]?.version) { _, newVersion in
            guard let fresh = works.notes[key], let newVersion, !newVersion.isEmpty else { return }
            recordKnownNoteVersion(fresh)
            if fresh.version == loadedEditorBaseVersion { return }
            if works.isLocalSavedVersion(deviceId, noteId, version: fresh.version) {
                note = fresh
                loadedEditorBaseVersion = fresh.version
                return
            }
            if works.hasInFlightNoteSave(deviceId, noteId) { return }
            applyRemote(fresh)
        }
        .onChange(of: scenePhase) { _, phase in
            if phase != .active {
                let app = UIApplication.shared
                var bgTask: UIBackgroundTaskIdentifier = .invalid
                if phase == .background {
                    bgTask = app.beginBackgroundTask(withName: "lever.note.flush") {
                        if bgTask != .invalid {
                            app.endBackgroundTask(bgTask)
                            bgTask = .invalid
                        }
                    }
                }
                Task {
                    await flushPendingEditsAsync()
                    if bgTask != .invalid {
                        app.endBackgroundTask(bgTask)
                        bgTask = .invalid
                    }
                }
            }
        }
        .onAppear {
            wireEditorCallbacks()
            if !hasLoadedIntoWeb, let immediate = works.notes[key] ?? works.drafts[key]?.base {
                apply(immediate)
            }
        }
        .onDisappear {
            Task {
                await flushPendingEditsAsync()
            }
        }
        .task(id: key) {
            if note?.id != noteId {
                hasLoadedIntoWeb = false
                loadedEditorBaseVersion = ""
                knownNotesByVersion = [:]
            }
            wireEditorCallbacks()
            await load()
        }
    }

    // MARK: - First-Frame Placeholder (Eliminates White/Blank Flash Before WebView Paint)

    private var noteFirstFramePlaceholder: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 0) {
                VStack(alignment: .leading, spacing: 6) {
                    Text(placeholderTitle.isEmpty ? L("未命名笔记", "Untitled Note") : placeholderTitle)
                        .font(.system(size: 24, weight: .bold))
                        .foregroundStyle(placeholderTitle.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                        .lineLimit(3)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    if editable || !placeholderProject.isEmpty {
                        HStack(spacing: 3) {
                            Text("#")
                                .font(.system(size: 13.5, weight: .semibold))
                            Text(placeholderProject.isEmpty ? L("添加项目标签", "Add project tag") : placeholderProject)
                                .font(.system(size: 13.5, weight: .medium))
                        }
                        .foregroundStyle(placeholderProject.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkSecondary)
                        .frame(minHeight: 24)
                    }
                }
                .padding(.horizontal, 20)
                .padding(.top, 10)
                .padding(.bottom, 14)

                let previewLines = placeholderBodyLines
                if !previewLines.isEmpty {
                    VStack(alignment: .leading, spacing: 10) {
                        ForEach(Array(previewLines.enumerated()), id: \.offset) { _, line in
                            Text(line)
                                .font(.system(size: 16))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineSpacing(6)
                                .frame(maxWidth: .infinity, alignment: .leading)
                        }
                    }
                    .padding(.horizontal, 20)
                } else {
                    VStack(alignment: .leading, spacing: 12) {
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .fill(LeverTheme.surfaceInset)
                            .frame(height: 14)
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .fill(LeverTheme.surfaceInset)
                            .frame(maxWidth: 260, minHeight: 14, maxHeight: 14)
                        RoundedRectangle(cornerRadius: 4, style: .continuous)
                            .fill(LeverTheme.surfaceInset)
                            .frame(maxWidth: 200, minHeight: 14, maxHeight: 14)
                    }
                    .padding(.horizontal, 20)
                    .padding(.top, 4)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .scrollIndicators(.hidden)
        .background(LeverTheme.surface)
    }

    // MARK: - Navigation Trailing Controls

    @ViewBuilder
    private var navTrailingControls: some View {
        if works.canEditNotes(deviceId), note != nil {
            HStack(spacing: 8) {
                LiquidGlassIconButton(
                    systemImage: "person.badge.clock",
                    accessibilityLabel: L("任务交接设置", "Handover Settings"),
                    size: 38
                ) {
                    dismissNoteKeyboard()
                    showingHandover = true
                }

                noteOverflowMenu
            }
        }
    }

    // MARK: - Keyboard-Docked Bottom Toolbar (Hidden During Pure Reading)

    @ViewBuilder
    private var bottomEditingToolbar: some View {
        if editable, note != nil {
            switch editor.focusTarget {
            case .editor:
                liquidFormatBar
                    .transition(.opacity)
            case .meta:
                HStack {
                    Spacer(minLength: 0)
                    LiquidGlassIconButton(
                        systemImage: "keyboard.chevron.compact.down",
                        accessibilityLabel: L("收起键盘", "Dismiss keyboard"),
                        size: 38,
                        iconSize: 15
                    ) {
                        dismissNoteKeyboard()
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 6)
                .transition(.opacity)
            case .none:
                EmptyView()
            }
        }
    }

    @ViewBuilder
    private var liquidFormatBar: some View {
        let stripContent = ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 2) {
                formatButton("checklist", label: L("待办", "To-Do"), active: editor.block == "task") {
                    editor.run(["name": "block", "block": "task"])
                }
                formatButton("list.bullet", label: L("无序列表", "Bulleted List"), active: editor.block == "bulletList") {
                    editor.run(["name": "block", "block": "bulletList"])
                }
                formatButton("list.number", label: L("有序列表", "Numbered List"), active: editor.block == "orderedList") {
                    editor.run(["name": "block", "block": "orderedList"])
                }

                Divider().frame(height: 18).padding(.horizontal, 3)

                headingButton(level: 1, title: "H1")
                headingButton(level: 2, title: "H2")
                headingButton(level: 3, title: "H3")

                Divider().frame(height: 18).padding(.horizontal, 3)

                formatButton("bold", label: L("粗体", "Bold"), active: editor.marks.contains("bold")) {
                    editor.run(["name": "mark", "mark": "bold"])
                }
                formatButton("italic", label: L("斜体", "Italic"), active: editor.marks.contains("italic")) {
                    editor.run(["name": "mark", "mark": "italic"])
                }
                formatButton("strikethrough", label: L("删除线", "Strikethrough"), active: editor.marks.contains("strike")) {
                    editor.run(["name": "mark", "mark": "strike"])
                }
                formatButton("chevron.left.forwardslash.chevron.right", label: L("行内代码", "Inline Code"), active: editor.marks.contains("code")) {
                    editor.run(["name": "mark", "mark": "code"])
                }
                formatButton("curlybraces.square", label: L("代码块", "Code Block"), active: editor.block == "codeBlock") {
                    editor.run(["name": "block", "block": "codeBlock"])
                }
                formatButton("text.quote", label: L("引用", "Quote"), active: editor.block == "blockquote") {
                    editor.run(["name": "block", "block": "blockquote"])
                }
                formatButton("lightbulb", label: L("高亮提示块", "Callout"), active: editor.block == "callout") {
                    editor.run(["name": "block", "block": "callout"])
                }
                formatButton("minus", label: L("分割线", "Divider"), active: false) {
                    editor.run(["name": "block", "block": "horizontalRule"])
                }

                Divider().frame(height: 18).padding(.horizontal, 3)

                formatButton("at", label: L("提及 Agent", "Mention Agent"), active: false) {
                    mentioning = true
                }

                PhotosPicker(selection: $photo, matching: .images) {
                    Image(systemName: "photo")
                        .font(.system(size: 14.5, weight: .medium))
                        .frame(width: 35, height: 34)
                }
                .accessibilityLabel(L("插入图片", "Insert Image"))

                formatButton("arrow.uturn.backward", label: L("撤销", "Undo"), active: false) {
                    editor.run(["name": "undo"])
                }
                .disabled(!editor.canUndo)
                .opacity(editor.canUndo ? 1 : 0.35)

                formatButton("arrow.uturn.forward", label: L("重做", "Redo"), active: false) {
                    editor.run(["name": "redo"])
                }
                .disabled(!editor.canRedo)
                .opacity(editor.canRedo ? 1 : 0.35)
            }
            .foregroundStyle(LeverTheme.inkPrimary)
            .padding(.horizontal, 8)
            .padding(.vertical, 4)
        }

        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                if #available(iOS 26.0, *) {
                    stripContent
                        .glassEffect(.regular, in: Capsule())
                } else {
                    stripContent
                        .background(.ultraThinMaterial, in: Capsule())
                        .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                }

                LiquidGlassIconButton(
                    systemImage: "keyboard.chevron.compact.down",
                    accessibilityLabel: L("收起键盘", "Dismiss keyboard"),
                    size: 42,
                    iconSize: 15
                ) {
                    dismissNoteKeyboard()
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
        }
    }

    private func headingButton(level: Int, title: String) -> some View {
        let active = editor.block == "\(level)"
        return Button {
            Haptics.light()
            editor.run(["name": "block", "block": level])
        } label: {
            Text(title)
                .font(.system(size: 12.5, weight: .bold))
                .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                .frame(width: 34, height: 34)
                .background(active ? LeverTheme.inkPrimary : .clear, in: Capsule())
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(L("\(level) 级标题", "Heading \(level)"))
    }

    private func formatButton(_ symbol: String, label: String, active: Bool, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.light()
            action()
        } label: {
            Image(systemName: symbol)
                .font(.system(size: 14.5, weight: active ? .semibold : .medium))
                .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                .frame(width: 35, height: 34)
                .background(active ? LeverTheme.inkPrimary : .clear, in: Capsule())
                .contentShape(Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    // MARK: - Overflow Menus & Agent Picker Sheet

    private var noteOverflowMenu: some View {
        let isPinned = currentState == "active" && works.isNotePinned(deviceId, noteId: noteId)
        let isBookmark = currentState == "active" && works.isBookmarkNote(deviceId, noteId: noteId)
        let isDraft = currentState == "active" && works.isDraftNote(deviceId, noteId: noteId)
        let icon = Image(systemName: "ellipsis")
            .font(.system(size: 15, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
            .frame(width: 38, height: 38)
            .contentShape(Circle())

        return Menu {
            if currentState == "active" {
                Button {
                    works.togglePinNote(deviceId, noteId: noteId)
                } label: {
                    Label(
                        isPinned ? L("取消置顶", "Unpin Note") : L("置顶笔记", "Pin Note"),
                        systemImage: isPinned ? "pin.slash" : "pin"
                    )
                }
                if works.canEditNotes(deviceId) {
                    Button {
                        works.setBookmarkNote(deviceId, noteId: isBookmark ? "" : noteId)
                    } label: {
                        Label(
                            isBookmark ? L("取消默认收藏笔记", "Unset Default Bookmark") : L("设为默认收藏笔记", "Set as Default Bookmark"),
                            systemImage: isBookmark ? "bookmark.slash" : "bookmark"
                        )
                    }
                    Button {
                        works.setDraftNote(deviceId, noteId: isDraft ? "" : noteId)
                    } label: {
                        Label(
                            isDraft ? L("取消默认草稿笔记", "Unset Default Drafts") : L("设为默认草稿笔记", "Set as Default Drafts"),
                            systemImage: "note.text"
                        )
                    }
                }
                Divider()
            }
            Button {
                dismissNoteKeyboard()
                showingHandover = true
            } label: {
                Label(L("任务交接设置", "Handover Settings"), systemImage: "person.badge.clock")
            }
            Button {
                UIPasteboard.general.string = editor.markdown ?? note?.markdown ?? ""
                Haptics.light()
                works.store.showBanner(L("已复制 Markdown 内容", "Copied Markdown"))
            } label: {
                Label(L("复制 Markdown", "Copy Markdown"), systemImage: "doc.on.doc")
            }
            Divider()
            if currentState == "active" {
                Button {
                    guard !isDismissing else { return }
                    isDismissing = true
                    Task {
                        await flushPendingEditsAsync()
                        works.setNoteState(deviceId, noteId, state: "archived")
                        dismiss()
                    }
                } label: { Label(L("归档笔记", "Archive Note"), systemImage: "archivebox") }
                Button(role: .destructive) {
                    guard !isDismissing else { return }
                    isDismissing = true
                    Task {
                        await flushPendingEditsAsync()
                        works.setNoteState(deviceId, noteId, state: "deleted")
                        dismiss()
                    }
                } label: { Label(L("移入最近删除", "Move to Recently Deleted"), systemImage: "trash") }
            } else {
                Button {
                    works.setNoteState(deviceId, noteId, state: "active")
                } label: { Label(L("恢复为活跃笔记", "Restore Note"), systemImage: "arrow.uturn.backward") }
            }
        } label: {
            if #available(iOS 26.0, *) {
                icon.glassEffect(.regular.interactive(), in: Circle())
            } else {
                icon
                    .background(LeverTheme.surfaceInset, in: Circle())
                    .overlay(Circle().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
            }
        }
        .accessibilityLabel(L("更多笔记操作", "More note actions"))
    }

    private var agentMentionPickerSheet: some View {
        NavigationStack {
            ScrollView {
                VStack(spacing: 0) {
                    let list = works.store.mergedIndex(for: deviceId).filter { $0.kind == "agent" }
                    ForEach(Array(list.enumerated()), id: \.element.id) { idx, rec in
                        Button {
                            Haptics.light()
                            let aName = rec.title ?? "Agent"
                            editor.run(["name": "agent", "agent": ["id": rec.id, "name": aName]])
                            mentioning = false
                        } label: {
                            HStack(spacing: 12) {
                                AgentAvatarView(
                                    name: rec.title ?? "AG",
                                    avatar: rec.avatar,
                                    avatarSpec: rec.avatarSpec,
                                    deviceId: deviceId,
                                    store: works.store,
                                    seed: rec.id,
                                    size: 32
                                )
                                Text(rec.title ?? "Agent")
                                    .font(.system(size: 15, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer()
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 11)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        if idx < list.count - 1 {
                            Divider().overlay(LeverTheme.hairline).padding(.leading, 60)
                        }
                    }
                }
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                .padding(16)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("提及 Agent", "Mention Agent"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { mentioning = false }
                }
            }
        }
        .presentationDetents([.medium])
        .presentationDragIndicator(.visible)
    }

    // MARK: - Data Loading, Sync & Inline Task Actions

    private func recordKnownNoteVersion(_ candidate: TaskNote?) {
        guard let candidate, !candidate.version.isEmpty else { return }
        if knownNotesByVersion.count > 16 {
            knownNotesByVersion.removeAll(keepingCapacity: true)
        }
        knownNotesByVersion[candidate.version] = candidate
    }

    private func wireEditorCallbacks() {
        editor.onChange = { markdown, editGen, sessionId, immediate in
            save(markdownOverride: markdown, clientEditGen: editGen, clientSessionId: sessionId, immediate: immediate)
        }
        editor.onMetaChange = { nextTitle, nextProject, editGen, sessionId, immediate in
            title = nextTitle
            project = nextProject
            save(clientEditGen: editGen, clientSessionId: sessionId, immediate: immediate)
        }
        editor.onFlushCompleted = {
            works.flushNoteDraftImmediately(deviceId, noteId)
        }
        editor.onRebased = { rebasedVersion, nextTitle, nextProject, mergedMarkdown, editGen, sessionId in
            let safeTitle = nextTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? L("未命名笔记", "Untitled Note") : nextTitle
            title = nextTitle
            project = nextProject
            editor.markdown = mergedMarkdown
            let resolvedBase: TaskNote? = {
                if !rebasedVersion.isEmpty {
                    if let cached = knownNotesByVersion[rebasedVersion] { return cached }
                    if let live = works.notes[key], live.version == rebasedVersion { return live }
                    if let current = note, current.version == rebasedVersion { return current }
                    if var fallback = draft?.base ?? note ?? works.notes[key] {
                        fallback.version = rebasedVersion
                        return fallback
                    }
                }
                return works.notes[key] ?? note
            }()
            if let rebasedBase = resolvedBase {
                recordKnownNoteVersion(rebasedBase)
                note = rebasedBase
                loadedEditorBaseVersion = rebasedBase.version
                works.rebaseNoteDraft(
                    deviceId,
                    noteId,
                    newBase: rebasedBase,
                    title: safeTitle,
                    project: nextProject,
                    markdown: mergedMarkdown,
                    clientEditGen: editGen,
                    clientSessionId: sessionId
                )
                // If an even newer remote version arrived while JS was rebasing onto `rebasedVersion`,
                // feed it into `applyRemote` so those newer remote edits are merged next.
                if let newer = works.notes[key],
                   !newer.version.isEmpty,
                   newer.version != rebasedBase.version,
                   !works.hasInFlightNoteSave(deviceId, noteId),
                   !works.isLocalSavedVersion(deviceId, noteId, version: newer.version) {
                    applyRemote(newer)
                }
            }
        }
        editor.onRemoteConflict = { _ in
            works.markNoteConflict(deviceId, noteId)
        }
        editor.onProcessTerminated = {
            if let current = works.notes[key] ?? note {
                apply(current, force: true)
            }
        }
        editor.onCopyText = { text in
            UIPasteboard.general.string = text
            Haptics.light()
            works.store.showBanner(L("已复制代码", "Code copied"))
        }
        editor.onOpenNote = { linkedId in
            guard linkedId != noteId else { return }
            Haptics.light()
            onOpenNote?(NoteRoute(deviceId: deviceId, noteId: linkedId))
        }
        editor.onOpenConversation = { sessionId, chatId, kind, runId in
            Haptics.light()
            onOpenConversation?(sessionId, chatId, kind, runId)
        }
        editor.onTaskAction = { action in
            handleInlineTaskAction(action)
        }
        editor.onStoreAsset = { requestId, name, mimeType, data in
            do {
                let hash = try WorksStore.storeAsset(data)
                if !assets.contains(hash) {
                    assets.append(hash)
                }
                let sniffed = WorkspaceAssetCache.sniffDataMIME(data, rawMIME: mimeType, forPath: name)
                let isImage = sniffed.hasPrefix("image/")
                editor.resolveAsset(
                    requestId: requestId,
                    asset: [
                        "path": ".assets/\(hash)",
                        "name": name,
                        "image": isImage,
                    ],
                    error: nil
                )
            } catch {
                works.store.showBanner(L("附件保存失败：\(error.localizedDescription)", "Failed to save attachment: \(error.localizedDescription)"))
                editor.resolveAsset(requestId: requestId, asset: nil, error: error.localizedDescription)
            }
        }
        editor.onOpenAttachment = { hash, preferredName in
            Task { await openNoteAssetAttachment(hash: hash, preferredName: preferredName) }
        }
        editor.onPreviewImage = { hash, src, alt in
            Task { await openNoteImagePreview(hash: hash, src: src, alt: alt) }
        }
    }

    private func load(force: Bool = false) async {
        async let handoverLoad: NoteHandover = works.loadNoteHandover(deviceId, noteId)
        if !hasLoadedIntoWeb || force {
            if let saved = await works.note(deviceId, noteId) {
                apply(saved, force: force)
            }
        }
        _ = await handoverLoad
        if let fresh = await works.reloadNote(deviceId, noteId) {
            recordKnownNoteVersion(fresh)
            if !hasLoadedIntoWeb || force {
                apply(fresh, force: force)
            } else if fresh.version != loadedEditorBaseVersion,
                      !works.hasInFlightNoteSave(deviceId, noteId),
                      !works.isLocalSavedVersion(deviceId, noteId, version: fresh.version) {
                applyRemote(fresh)
            }
        }
    }

    private func richAgentPayload() -> [JSONValue] {
        works.store.mergedIndex(for: deviceId)
            .filter { $0.kind == "agent" }
            .map { rec in
                var obj: [String: JSONValue] = [
                    "id": .string(rec.id),
                    "name": .string(rec.title ?? "Agent"),
                ]
                if let spec = rec.avatarSpec,
                   let encoded = try? JSONEncoder().encode(spec),
                   let json = try? JSONDecoder().decode(JSONValue.self, from: encoded) {
                    obj["avatar"] = json
                }
                return .object(obj)
            }
    }

    private func apply(_ saved: TaskNote?, force: Bool = false) {
        guard var shown = saved ?? draft?.base else { return }
        let baseNote = draft?.base ?? shown
        recordKnownNoteVersion(baseNote)
        recordKnownNoteVersion(saved)
        if let draft {
            shown.title = draft.title
            shown.project = draft.project ?? shown.project
            shown.markdown = draft.markdown
            for h in draft.assets where !assets.contains(h) {
                assets.append(h)
            }
        }
        note = baseNote
        loadedEditorBaseVersion = baseNote.version
        let isFreshBlank = isUntitledNoteTitle(shown.title.trimmingCharacters(in: .whitespacesAndNewlines))
            && shown.markdown.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            && (shown.project?.isEmpty ?? true)
        title = isFreshBlank ? "" : shown.title
        project = shown.project ?? ""
        hasLoadedIntoWeb = true
        editor.load(
            id: noteId,
            version: baseNote.version,
            title: title,
            project: project,
            markdown: shown.markdown,
            baseMarkdown: baseNote.markdown,
            baseTitle: isFreshBlank ? "" : baseNote.title,
            baseProject: baseNote.project ?? "",
            agents: richAgentPayload(),
            executions: noteExecutions,
            workflows: noteWorkflows,
            handover: works.handovers[key],
            editable: editable,
            dark: scheme == .dark,
            locale: appLocale,
            force: force
        )
        // When opening with an existing offline/local draft based on V1 while the saved remote
        // note is already at V2, surface/merge V2 immediately so Desktop edits are never hidden.
        if let saved,
           draft != nil,
           !saved.version.isEmpty,
           saved.version != baseNote.version,
           !works.hasInFlightNoteSave(deviceId, noteId),
           !works.isLocalSavedVersion(deviceId, noteId, version: saved.version) {
            applyRemote(saved)
        }
    }

    /// Incrementally patches a genuine remote update into the open editor.
    private func applyRemote(_ fresh: TaskNote) {
        recordKnownNoteVersion(fresh)
        let base = draft?.base ?? note
        if !hasLoadedIntoWeb {
            apply(fresh)
            return
        }
        if draft == nil {
            note = fresh
            loadedEditorBaseVersion = fresh.version
            title = fresh.title
            project = fresh.project ?? ""
        }
        editor.applyRemote(
            version: fresh.version,
            title: fresh.title,
            project: fresh.project ?? "",
            markdown: fresh.markdown,
            baseMarkdown: base?.markdown,
            baseTitle: base?.title,
            baseProject: base?.project ?? ""
        )
    }

    private func save(
        markdownOverride: String? = nil,
        clientEditGen: Int? = nil,
        clientSessionId: String? = nil,
        immediate: Bool = false
    ) {
        guard editable, let note, let markdown = markdownOverride ?? editor.markdown else { return }
        let base = draft?.base ?? works.notes[key] ?? note
        let safeTitle = title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? L("未命名笔记", "Untitled Note") : title
        works.editNote(
            deviceId,
            base: base,
            title: safeTitle,
            project: project,
            markdown: markdown,
            assets: assets,
            clientEditGen: clientEditGen,
            clientSessionId: clientSessionId,
            immediate: immediate
        )
    }

    private func flushPendingEditsAsync() async {
        await editor.flush(timeoutMs: 300)
        works.flushNoteDraftImmediately(deviceId, noteId)
    }

    private func dismissNoteKeyboard() {
        editor.run(["name": "blur"])
        dismissKeyboard()
    }

    private func handleInlineTaskAction(_ action: NoteWebTaskAction) {
        Haptics.light()
        dismissNoteKeyboard()

        let existing = works.boardTasks(deviceId).first { $0.taskId == action.taskId }
        let fallbackTask = BoardTask(
            deviceId: deviceId,
            taskId: action.taskId,
            record: "note",
            title: action.title.isEmpty ? L("笔记待办", "Note To-Do") : action.title,
            status: action.done ? .done : .todo,
            noteId: noteId,
            noteTitle: navTitleText,
            agentId: action.agentId,
            project: project,
            kind: "note"
        )
        let resolvedTask = existing ?? fallbackTask

        if action.mode == "detail" {
            selectedLineTask = resolvedTask
            return
        }

        guard works.isOnline(deviceId) else {
            works.store.showBanner(L("设备当前离线，恢复连接后可派发 Agent 执行", "Device is offline. Dispatch will be available when back online."))
            return
        }

        if let oneClickId = action.oneClickAgentId, !oneClickId.isEmpty {
            let aName = works.agentName(deviceId, oneClickId) ?? "Agent"
            Task {
                do {
                    try await works.dispatch(
                        resolvedTask,
                        agentId: oneClickId,
                        note: "",
                        promptOverride: action.prompt,
                        images: action.images
                    )
                    Haptics.success()
                    works.store.showBanner(L("已交给 \(aName) 执行", "Dispatched to \(aName)"))
                } catch {
                    works.store.showBanner(L("交接失败：\(error.localizedDescription)", "Handover failed: \(error.localizedDescription)"))
                }
            }
            return
        }

        dispatchingLine = NoteLineDispatchContext(
            task: resolvedTask,
            prompt: action.prompt,
            images: action.images
        )
    }

    private func insert(_ item: PhotosPickerItem) async {
        guard let data = try? await item.loadTransferable(type: Data.self),
              let image = UIImage(data: data), let jpeg = image.jpegData(compressionQuality: 0.85),
              let hash = try? WorksStore.storeAsset(jpeg) else { return }
        assets.append(hash)
        editor.run(["name": "asset", "asset": ["path": ".assets/\(hash)", "name": "image.jpg", "image": true]])
    }

    private func openNoteAttachment(_ url: URL) async {
        guard let hash = url.path.split(separator: "/").last.map(String.init), !hash.isEmpty else { return }
        let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)
        let preferredName = comps?.queryItems?.first(where: { $0.name == "name" })?.value ?? hash
        await openNoteAssetAttachment(hash: hash, preferredName: preferredName)
    }

    private func loadNoteAssetData(hash: String) async -> Data? {
        guard NoteSchemeHandler.isValidNoteAssetHash(hash) else { return nil }
        let local = WorksStore.assetDirectory.appendingPathComponent(hash)
        if let localData = try? Data(contentsOf: local), !localData.isEmpty {
            return localData
        }
        if let fetched = try? await LeverBridge.shared.fetchBinaryWithContentType("/api/nodes/\(deviceId)/tasks/note-assets/\(hash)"),
           !fetched.data.isEmpty {
            WorkspaceAssetCache.persistNoteAssetToDisk(hash: hash, data: fetched.data)
            return fetched.data
        }
        return nil
    }

    private func openNoteAssetAttachment(hash: String, preferredName: String) async {
        guard NoteSchemeHandler.isValidNoteAssetHash(hash),
              let data = await loadNoteAssetData(hash: hash) else {
            works.store.showBanner(L("附件暂不可用", "Attachment unavailable"))
            return
        }
        let cleaned = (preferredName.isEmpty ? hash : preferredName)
            .replacingOccurrences(of: "/", with: "_")
            .replacingOccurrences(of: "\\", with: "_")
            .trimmingCharacters(in: CharacterSet(charactersIn: ". "))
        let safeName = cleaned.isEmpty ? hash : cleaned
        let tmpDir = FileManager.default.temporaryDirectory.appendingPathComponent("NoteShare", isDirectory: true)
        try? FileManager.default.createDirectory(at: tmpDir, withIntermediateDirectories: true)
        let dst = tmpDir.appendingPathComponent(safeName)
        try? data.write(to: dst, options: .atomic)
        sharedAttachment = SharedAttachmentFile(url: dst)
    }

    private func openNoteImagePreview(hash: String?, src: String, alt: String) async {
        var loadedData: Data?
        var fileName = alt.trimmingCharacters(in: .whitespacesAndNewlines)

        if let hash, !hash.isEmpty {
            loadedData = await loadNoteAssetData(hash: hash)
        } else if src.hasPrefix("data:image/"), let comma = src.firstIndex(of: ",") {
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
        imageZoomed = false
        previewImageItem = item
    }

    // MARK: - Top Status Banners

    private var deletedBanner: some View {
        HStack(spacing: 10) {
            Image(systemName: "trash")
                .font(.system(size: 13.5))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(L("此笔记位于最近删除，恢复后可继续编辑", "This note is in Recently Deleted. Restore it to edit."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
            Spacer()
            if works.canEditNotes(deviceId) {
                LiquidGlassProminentButton(title: L("恢复", "Restore"), size: .xs) {
                    works.setNoteState(deviceId, noteId, state: "active")
                    if let note { apply(note) }
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 9)
        .background(LeverTheme.surfaceInset)
    }

    private var conflictBanner: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 6) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .foregroundStyle(LeverTheme.approvalAmber)
                Text(L("这篇笔记在电脑端也有重叠修改", "This note also has conflicting edits from desktop"))
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
            }

            LiquidGlassGroup(spacing: 8) {
                HStack(spacing: 8) {
                    LiquidGlassProminentButton(title: L("另存恢复副本", "Save Copy"), size: .xs) {
                        Task { await works.keepNoteCopy(deviceId, noteId); await load(force: true) }
                    }
                    LiquidGlassCapsuleButton(title: L("覆盖为手机版", "Use Mobile"), size: .xs) {
                        Task { await works.overwriteNote(deviceId, noteId) }
                    }
                    LiquidGlassCapsuleButton(title: L("放弃修改", "Discard"), size: .xs, role: .destructive) {
                        works.discardDraft(deviceId, noteId)
                        Task { await load(force: true) }
                    }
                }
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 16)
        .padding(.vertical, 11)
        .background(LeverTheme.approvalAmberSoft)
    }
}

// MARK: - Note Handover Settings Sheet

private struct NoteHandoverSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let noteId: String
    @Environment(\.dismiss) private var dismiss

    @State private var agentId = ""
    @State private var oneClick = false

    private var agentRecords: [ArchiveRecord] {
        works.store.mergedIndex(for: deviceId).filter { $0.kind == "agent" && $0.archived != true }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(
                            title: L("默认交接 Agent", "Default Handover Agent"),
                            subtitle: L("优先使用行内提及的 @Agent，交接后在其主对话中新建话题", "Inline @Agent mentions take priority; items open a new Topic in the Agent's main chat")
                        )

                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 8) {
                                handoverAgentChip(id: "", name: L("每次询问", "Ask Every Time"), rec: nil)
                                ForEach(agentRecords) { rec in
                                    handoverAgentChip(id: rec.id, name: rec.title ?? "Agent", rec: rec)
                                }
                            }
                        }
                    }

                    WorkbenchCard {
                        Toggle(isOn: $oneClick) {
                            VStack(alignment: .leading, spacing: 3) {
                                Text(L("一键交接", "One-Click Handover"))
                                    .font(.system(size: 14.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("已确定接手 Agent 时，点击待办行右侧「交接」按钮即直接派发执行，无需重复确认。", "When a target Agent is resolved, tapping Hand Over dispatches immediately without confirmation."))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                        .tint(LeverTheme.switchTint)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .floatingBottomBar {
                LiquidGlassProminentButton(title: L("保存交接设置", "Save Settings"), systemImage: "checkmark", size: .md, fullWidth: true) {
                    let next = NoteHandover(
                        agentId: agentId.isEmpty ? nil : agentId,
                        chatId: nil,
                        oneClick: oneClick ? true : nil
                    )
                    works.saveNoteHandover(deviceId, noteId, next)
                    works.store.showBanner(L("已保存笔记交接设置", "Handover settings saved"))
                    dismiss()
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 10)
            }
            .navigationTitle(L("笔记任务交接", "Note Handover"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .task {
                let loaded = await works.loadNoteHandover(deviceId, noteId)
                agentId = loaded.agentId ?? ""
                oneClick = loaded.oneClick ?? false
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func handoverAgentChip(id: String, name: String, rec: ArchiveRecord?) -> some View {
        let active = agentId == id
        return Button {
            Haptics.light()
            agentId = id
        } label: {
            HStack(spacing: 7) {
                if let rec {
                    AgentAvatarView(
                        name: name,
                        avatar: rec.avatar,
                        avatarSpec: rec.avatarSpec,
                        deviceId: deviceId,
                        store: works.store,
                        seed: rec.id,
                        size: 22
                    )
                } else {
                    Image(systemName: "questionmark.circle")
                        .font(.system(size: 13))
                }
                Text(name)
                    .font(.system(size: 13, weight: active ? .semibold : .medium))
            }
            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
            .padding(.horizontal, 12)
            .frame(height: 34)
            .background(
                Capsule()
                    .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                    .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
            )
        }
        .buttonStyle(.plain)
    }
}

// MARK: - Web Editor Bridge & Controller

enum NoteFocusTarget: String, Equatable {
    case none
    case meta
    case editor
}

struct NoteWebTaskAction {
    let mode: String // "detail" | "handover"
    let taskId: String
    let title: String
    let prompt: String
    let images: [JSONValue]
    let done: Bool
    let agentId: String?
    let oneClickAgentId: String?
}

/// Bridges the bundled TipTap note editor and the native iOS app.
@Observable
@MainActor
final class NoteWebController {
    @ObservationIgnored weak var webView: WKWebView?
    @ObservationIgnored var onChange: ((String, Int, String, Bool) -> Void)?
    @ObservationIgnored var onMetaChange: ((String, String, Int, String, Bool) -> Void)?
    @ObservationIgnored var onRebased: ((String, String, String, String, Int, String) -> Void)?
    @ObservationIgnored var onRemoteConflict: ((String) -> Void)?
    @ObservationIgnored var onProcessTerminated: (() -> Void)?
    @ObservationIgnored var onTaskAction: ((NoteWebTaskAction) -> Void)?
    @ObservationIgnored var onOpenNote: ((String) -> Void)?
    @ObservationIgnored var onOpenConversation: ((String, String?, String, String?) -> Void)?
    @ObservationIgnored var onCopyText: ((String) -> Void)?
    @ObservationIgnored var onStoreAsset: ((String, String, String, Data) -> Void)?
    @ObservationIgnored var onOpenAttachment: ((String, String) -> Void)?
    @ObservationIgnored var onPreviewImage: ((String?, String, String) -> Void)?
    @ObservationIgnored var onFlushCompleted: (() -> Void)?

    @ObservationIgnored private var pendingLoadScript: String?
    @ObservationIgnored private var pendingSyncScript: String?
    @ObservationIgnored private var pendingPostReadyScripts: [(kind: String, script: String)] = []
    @ObservationIgnored private var loadedNoteId: String?
    @ObservationIgnored private var activeFlushTask: Task<Void, Never>?
    @ObservationIgnored private var loaded = false
    @ObservationIgnored private var lastBottomInset: CGFloat = 0

    var markdown: String?
    var marks: [String] = []
    var block = "paragraph"
    var canUndo = false
    var canRedo = false
    var focusTarget: NoteFocusTarget = .none
    var titleScrolled = false
    var modalOpen = false
    var readyNoteId: String? = nil

    func load(
        id: String,
        version: String = "",
        title: String,
        project: String,
        markdown: String,
        baseMarkdown: String? = nil,
        baseTitle: String? = nil,
        baseProject: String? = nil,
        agents: [JSONValue],
        executions: [TaskExecution],
        workflows: [TaskWorkflow],
        handover: NoteHandover?,
        editable: Bool,
        dark: Bool,
        locale: String? = nil,
        force: Bool = false
    ) {
        self.markdown = markdown
        if loadedNoteId != id || force {
            pendingPostReadyScripts.removeAll()
        }
        loadedNoteId = id
        if readyNoteId != id || force {
            readyNoteId = nil
        }
        var dict: [String: JSONValue] = [
            "id": .string(id),
            "version": .string(version),
            "title": .string(title),
            "project": .string(project),
            "markdown": .string(markdown),
            "agents": .array(agents),
            "editable": .bool(editable),
            "dark": .bool(dark),
            "force": .bool(force),
            "executions": encodeJSONValue(executions) ?? .array([]),
            "workflows": encodeJSONValue(workflows) ?? .array([]),
        ]
        if let locale { dict["locale"] = .string(locale) }
        if let baseMarkdown { dict["baseMarkdown"] = .string(baseMarkdown) }
        if let baseTitle { dict["baseTitle"] = .string(baseTitle) }
        if let baseProject { dict["baseProject"] = .string(baseProject) }
        if let handover, let hJSON = encodeJSONValue(handover) {
            dict["handover"] = hJSON
        }
        guard let script = buildCall("load", .object(dict)) else { return }
        if loaded {
            evaluate(script)
        } else {
            pendingLoadScript = script
        }
    }

    private func enqueueOrEvaluatePostReady(kind: String, script: String) {
        if loaded, let loadedNoteId, readyNoteId == loadedNoteId {
            evaluate(script)
        } else {
            pendingPostReadyScripts.removeAll { $0.kind == kind }
            pendingPostReadyScripts.append((kind: kind, script: script))
        }
    }

    func applyRemote(
        version: String,
        title: String,
        project: String,
        markdown: String,
        baseMarkdown: String? = nil,
        baseTitle: String? = nil,
        baseProject: String? = nil
    ) {
        var dict: [String: JSONValue] = [
            "version": .string(version),
            "title": .string(title),
            "project": .string(project),
            "markdown": .string(markdown),
        ]
        if let baseMarkdown { dict["baseMarkdown"] = .string(baseMarkdown) }
        if let baseTitle { dict["baseTitle"] = .string(baseTitle) }
        if let baseProject { dict["baseProject"] = .string(baseProject) }
        guard let script = buildCall("applyRemote", .object(dict)) else { return }
        enqueueOrEvaluatePostReady(kind: "applyRemote", script: script)
    }

    func ackSave(
        seq: Int,
        version: String,
        clientEditGen: Int,
        clientSessionId: String,
        merged: Bool,
        savedMarkdown: String?,
        title: String?,
        project: String?,
        sentMarkdown: String?,
        sentTitle: String?,
        sentProject: String?
    ) {
        var dict: [String: JSONValue] = [
            "seq": .int(Int64(seq)),
            "version": .string(version),
            "clientEditGen": .int(Int64(clientEditGen)),
            "clientSessionId": .string(clientSessionId),
            "merged": .bool(merged),
        ]
        if let savedMarkdown { dict["savedMarkdown"] = .string(savedMarkdown) }
        if let title { dict["title"] = .string(title) }
        if let project { dict["project"] = .string(project) }
        if let sentMarkdown { dict["sentMarkdown"] = .string(sentMarkdown) }
        if let sentTitle { dict["sentTitle"] = .string(sentTitle) }
        if let sentProject { dict["sentProject"] = .string(sentProject) }
        guard let script = buildCall("ackSave", .object(dict)) else { return }
        enqueueOrEvaluatePostReady(kind: "ackSave", script: script)
    }

    func setBottomInset(_ px: CGFloat) {
        let clamped = max(0, px.rounded())
        guard abs(clamped - lastBottomInset) >= 1 else { return }
        lastBottomInset = clamped
        guard loaded else { return }
        evaluate("window.leverNote.setBottomInset(\(Int(clamped)))")
    }

    func markPageLoaded() {
        guard !loaded else { return }
        loaded = true
        if lastBottomInset > 0 {
            evaluate("window.leverNote.setBottomInset(\(Int(lastBottomInset)))")
        }
        if let pendingLoadScript {
            evaluate(pendingLoadScript)
            self.pendingLoadScript = nil
        }
        if let pendingSyncScript {
            evaluate(pendingSyncScript)
            self.pendingSyncScript = nil
        }
        if let loadedNoteId, readyNoteId == loadedNoteId, !pendingPostReadyScripts.isEmpty {
            let queued = pendingPostReadyScripts
            pendingPostReadyScripts.removeAll()
            for item in queued {
                evaluate(item.script)
            }
        }
    }

    func markUnloadedForRecovery() {
        loaded = false
        readyNoteId = nil
        pendingLoadScript = nil
        pendingSyncScript = nil
        pendingPostReadyScripts.removeAll()
    }

    func sync(
        editable: Bool,
        dark: Bool,
        agents: [JSONValue],
        executions: [TaskExecution],
        workflows: [TaskWorkflow],
        handover: NoteHandover?,
        locale: String? = nil
    ) {
        var dict: [String: JSONValue] = [
            "editable": .bool(editable),
            "dark": .bool(dark),
            "agents": .array(agents),
            "executions": encodeJSONValue(executions) ?? .array([]),
            "workflows": encodeJSONValue(workflows) ?? .array([]),
        ]
        if let locale { dict["locale"] = .string(locale) }
        if let handover, let hJSON = encodeJSONValue(handover) {
            dict["handover"] = hJSON
        }
        guard let script = buildCall("sync", .object(dict)) else { return }
        if loaded {
            evaluate(script)
        } else {
            pendingSyncScript = script
        }
    }

    func run(_ command: [String: Any]) {
        guard let data = try? JSONSerialization.data(withJSONObject: command),
              let json = String(data: data, encoding: .utf8) else { return }
        evaluate("window.leverNote.command(\(json))")
    }

    func flush(timeoutMs: Int = 300) async {
        guard loaded, let webView else { return }
        if let existing = activeFlushTask {
            await existing.value
            return
        }
        let task = Task<Void, Never> { @MainActor [weak self, weak webView] in
            defer {
                self?.activeFlushTask = nil
            }
            guard let webView else { return }
            await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
                var finished = false
                let complete: @MainActor () -> Void = {
                    guard !finished else { return }
                    finished = true
                    continuation.resume()
                }
                let timeoutTask = Task { @MainActor in
                    try? await Task.sleep(for: .milliseconds(timeoutMs))
                    complete()
                }
                webView.evaluateJavaScript("window.leverNote && window.leverNote.flush && window.leverNote.flush(); true") { _, _ in
                    Task { @MainActor in
                        timeoutTask.cancel()
                        // Yield one turn so any WKScriptMessage emitted synchronously during flush
                        // is processed before callers detach the message proxy or dismiss.
                        await Task.yield()
                        complete()
                    }
                }
            }
        }
        activeFlushTask = task
        await task.value
    }

    func flush() {
        guard loaded else { return }
        Task { @MainActor [weak self] in
            await self?.flush(timeoutMs: 300)
        }
    }

    func resolveAsset(requestId: String, asset: [String: Any]?, error: String?) {
        guard let reqData = try? JSONSerialization.data(withJSONObject: [requestId]),
              let reqArr = String(data: reqData, encoding: .utf8) else { return }
        let reqLiteral = String(reqArr.dropFirst().dropLast())
        let assetLiteral: String
        if let asset,
           let data = try? JSONSerialization.data(withJSONObject: asset),
           let json = String(data: data, encoding: .utf8) {
            assetLiteral = json
        } else {
            assetLiteral = "undefined"
        }
        let errLiteral: String
        if let error,
           let data = try? JSONSerialization.data(withJSONObject: [error]),
           let arr = String(data: data, encoding: .utf8) {
            errLiteral = String(arr.dropFirst().dropLast())
        } else {
            errLiteral = "undefined"
        }
        evaluate("window.leverNote.resolveAsset(\(reqLiteral), \(assetLiteral), \(errLiteral))")
    }

    private func encodeJSONValue<T: Encodable>(_ value: T) -> JSONValue? {
        guard let data = try? JSONEncoder().encode(value) else { return nil }
        return try? JSONDecoder().decode(JSONValue.self, from: data)
    }

    private func buildCall(_ function: String, _ value: JSONValue) -> String? {
        guard let data = try? JSONEncoder().encode(value),
              let json = String(data: data, encoding: .utf8) else { return nil }
        return "window.leverNote.\(function)(\(json))"
    }

    private func evaluate(_ script: String) {
        webView?.evaluateJavaScript(script, completionHandler: nil)
    }

    func receive(_ body: Any) {
        guard let message = body as? [String: Any], let type = message["type"] as? String else { return }
        switch type {
        case "loaded":
            markPageLoaded()
        case "ready":
            if let id = message["noteId"] as? String, !id.isEmpty {
                readyNoteId = id
                if id == loadedNoteId && !pendingPostReadyScripts.isEmpty {
                    let queued = pendingPostReadyScripts
                    pendingPostReadyScripts.removeAll()
                    for item in queued {
                        evaluate(item.script)
                    }
                }
            }
        case "change":
            guard let value = message["markdown"] as? String else { return }
            let editGen = (message["editGen"] as? NSNumber)?.intValue ?? 0
            let sessionId = message["sessionId"] as? String ?? ""
            let immediate = message["immediate"] as? Bool ?? false
            markdown = value
            onChange?(value, editGen, sessionId, immediate)
        case "metaChange":
            let nextTitle = message["title"] as? String ?? ""
            let nextProject = message["project"] as? String ?? ""
            let editGen = (message["editGen"] as? NSNumber)?.intValue ?? 0
            let sessionId = message["sessionId"] as? String ?? ""
            let immediate = message["immediate"] as? Bool ?? false
            onMetaChange?(nextTitle, nextProject, editGen, sessionId, immediate)
        case "rebased":
            guard let value = message["markdown"] as? String else { return }
            let version = message["version"] as? String ?? ""
            let nextTitle = message["title"] as? String ?? ""
            let nextProject = message["project"] as? String ?? ""
            let editGen = (message["editGen"] as? NSNumber)?.intValue ?? 0
            let sessionId = message["sessionId"] as? String ?? ""
            markdown = value
            onRebased?(version, nextTitle, nextProject, value, editGen, sessionId)
        case "remoteConflict":
            let version = message["version"] as? String ?? ""
            onRemoteConflict?(version)
        case "state":
            marks = message["marks"] as? [String] ?? []
            block = message["block"] as? String ?? "paragraph"
            canUndo = message["canUndo"] as? Bool ?? false
            canRedo = message["canRedo"] as? Bool ?? false
        case "focus":
            let raw = message["target"] as? String ?? "none"
            let next = NoteFocusTarget(rawValue: raw) ?? .none
            if focusTarget != next {
                withAnimation(.easeOut(duration: 0.16)) {
                    focusTarget = next
                }
            }
        case "titleScrolled":
            let scrolled = message["scrolled"] as? Bool ?? false
            if titleScrolled != scrolled {
                titleScrolled = scrolled
            }
        case "taskAction":
            guard let mode = message["mode"] as? String,
                  let taskId = message["taskId"] as? String else { return }
            let title = message["title"] as? String ?? ""
            let prompt = message["prompt"] as? String ?? title
            let done = message["done"] as? Bool ?? false
            let agentId = message["agentId"] as? String
            let oneClickAgentId = message["oneClickAgentId"] as? String
            var decodedImages: [JSONValue] = []
            if let rawImages = message["images"],
               let imgData = try? JSONSerialization.data(withJSONObject: rawImages),
               let arr = try? JSONDecoder().decode([JSONValue].self, from: imgData) {
                decodedImages = arr
            }
            onTaskAction?(NoteWebTaskAction(
                mode: mode,
                taskId: taskId,
                title: title,
                prompt: prompt,
                images: decodedImages,
                done: done,
                agentId: agentId,
                oneClickAgentId: oneClickAgentId
            ))
        case "openNote":
            if let id = message["noteId"] as? String, !id.isEmpty {
                onOpenNote?(id)
            }
        case "openConversation":
            if let sessionId = message["sessionId"] as? String, !sessionId.isEmpty {
                let chatId = message["chatId"] as? String
                let kind = message["kind"] as? String ?? "topic"
                let runId = message["runId"] as? String
                onOpenConversation?(sessionId, chatId, kind, runId)
            }
        case "copy":
            if let text = message["text"] as? String {
                onCopyText?(text)
            }
        case "storeAsset":
            guard let requestId = message["requestId"] as? String,
                  let b64 = message["data"] as? String else { return }
            let name = message["name"] as? String ?? "asset"
            let mimeType = message["mimeType"] as? String ?? ""
            guard let data = Data(base64Encoded: b64, options: .ignoreUnknownCharacters) else {
                resolveAsset(requestId: requestId, asset: nil, error: L("无效的附件编码", "Invalid attachment encoding"))
                return
            }
            onStoreAsset?(requestId, name, mimeType, data)
        case "openAttachment":
            guard let hash = message["hash"] as? String, !hash.isEmpty else { return }
            let name = message["name"] as? String ?? hash
            onOpenAttachment?(hash, name)
        case "previewImage":
            let hash = message["hash"] as? String
            let src = message["src"] as? String ?? ""
            let alt = message["alt"] as? String ?? ""
            onPreviewImage?(hash, src, alt)
        case "modal":
            let open = message["open"] as? Bool ?? false
            if modalOpen != open {
                modalOpen = open
            }
            webView?.scrollView.isScrollEnabled = !open
        default:
            break
        }
    }
}

fileprivate final class WeakNoteMessageProxy: NSObject, WKScriptMessageHandler {
    weak var target: (any WKScriptMessageHandler)?
    init(_ target: any WKScriptMessageHandler) {
        self.target = target
    }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        target?.userContentController(userContentController, didReceive: message)
    }
}

@MainActor
fileprivate final class WarmNoteWebEntry {
    let webView: WKWebView
    let schemeHandler: NoteSchemeHandler
    let messageProxy: WeakNoteMessageProxy
    var isPageLoaded = false

    init(webView: WKWebView, schemeHandler: NoteSchemeHandler, messageProxy: WeakNoteMessageProxy) {
        self.webView = webView
        self.schemeHandler = schemeHandler
        self.messageProxy = messageProxy
    }
}

/// Keeps a single pre-warmed WKWebView with `mobile-note.html` + TipTap already booted
/// so opening a note renders on the first frame without a cold WebContent white screen.
@MainActor
fileprivate final class NoteWebViewPool {
    static let shared = NoteWebViewPool()

    private var idleEntry: WarmNoteWebEntry?
    private var warmupDelegate: WarmupDelegate?
    private var memoryObserver: NSObjectProtocol?

    private init() {
        memoryObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didReceiveMemoryWarningNotification,
            object: nil,
            queue: .main
        ) { [weak self] _ in
            MainActor.assumeIsolated {
                self?.clearIdle()
            }
        }
    }

    private static let editorURL = URL(string: "lever-note://editor/mobile-note.html")!

    private func makeEntry(deviceId: String, store: LeverStore?, isDark: Bool, target: any WKScriptMessageHandler, delegate: any WKNavigationDelegate) -> WarmNoteWebEntry {
        let schemeHandler = NoteSchemeHandler(deviceId: deviceId, store: store)
        let proxy = WeakNoteMessageProxy(target)
        let config = WKWebViewConfiguration()
        config.setURLSchemeHandler(schemeHandler, forURLScheme: "lever-note")
        config.websiteDataStore = .nonPersistent()
        config.allowsInlineMediaPlayback = true
        config.userContentController.add(proxy, name: "leverNote")

        let web = WKWebView(frame: CGRect(x: 0, y: 0, width: 390, height: 844), configuration: config)
        web.isOpaque = false
        web.navigationDelegate = delegate
        web.scrollView.contentInsetAdjustmentBehavior = .automatic
        web.scrollView.alwaysBounceVertical = true
        web.scrollView.keyboardDismissMode = .interactive
        NoteWebView.applySurfaceStyle(to: web, isDark: isDark)

        let entry = WarmNoteWebEntry(webView: web, schemeHandler: schemeHandler, messageProxy: proxy)
        web.load(URLRequest(url: Self.editorURL))
        return entry
    }

    func warmIfNeeded(store: LeverStore?, isDark: Bool) {
        if let entry = idleEntry {
            NoteWebView.applySurfaceStyle(to: entry.webView, isDark: isDark)
            if entry.isPageLoaded {
                entry.webView.evaluateJavaScript("window.leverNote && window.leverNote.setDark && window.leverNote.setDark(\(isDark ? "true" : "false"))", completionHandler: nil)
            }
            return
        }
        let listener = WarmupDelegate(pool: self, isDark: isDark)
        let entry = makeEntry(deviceId: "", store: store, isDark: isDark, target: listener, delegate: listener)
        listener.entry = entry
        warmupDelegate = listener
        idleEntry = entry
    }

    func acquire(deviceId: String, store: LeverStore?, isDark: Bool, coordinator: NoteWebView.Coordinator) -> WarmNoteWebEntry {
        if let entry = idleEntry {
            idleEntry = nil
            warmupDelegate = nil
            entry.schemeHandler.configure(deviceId: deviceId, store: store)
            entry.messageProxy.target = coordinator
            entry.webView.navigationDelegate = coordinator
            NoteWebView.applySurfaceStyle(to: entry.webView, isDark: isDark)
            entry.webView.scrollView.isScrollEnabled = true
            entry.webView.scrollView.setContentOffset(.zero, animated: false)
            if entry.isPageLoaded {
                entry.webView.evaluateJavaScript("window.leverNote && window.leverNote.setDark && window.leverNote.setDark(\(isDark ? "true" : "false"))", completionHandler: nil)
            }
            return entry
        }
        return makeEntry(deviceId: deviceId, store: store, isDark: isDark, target: coordinator, delegate: coordinator)
    }

    func release(
        _ entry: WarmNoteWebEntry,
        controller: NoteWebController,
        coordinator: NoteWebView.Coordinator,
        isDark: Bool
    ) {
        guard entry.isPageLoaded else {
            finalizeRelease(entry, isDark: isDark)
            return
        }
        // Keep coordinator & message proxy attached until JS finishes flushing debounced/IME edits
        // (crucial on interactive swipe-back where dismantleUIView runs without tapping Back).
        Task { @MainActor [weak self] in
            _ = coordinator
            await controller.flush(timeoutMs: 300)
            controller.onFlushCompleted?()
            self?.finalizeRelease(entry, isDark: isDark)
        }
    }

    private func finalizeRelease(_ entry: WarmNoteWebEntry, isDark: Bool) {
        entry.webView.scrollView.setContentOffset(.zero, animated: false)
        entry.webView.scrollView.isScrollEnabled = true
        if idleEntry == nil && entry.isPageLoaded {
            entry.webView.evaluateJavaScript(
                "window.leverNote && window.leverNote.clear && window.leverNote.clear(); window.leverNote && window.leverNote.setDark && window.leverNote.setDark(\(isDark ? "true" : "false"));",
                completionHandler: nil
            )
            let listener = WarmupDelegate(pool: self, isDark: isDark)
            listener.entry = entry
            entry.messageProxy.target = listener
            entry.webView.navigationDelegate = listener
            warmupDelegate = listener
            idleEntry = entry
        } else {
            teardown(entry)
        }
    }

    func discard(_ entry: WarmNoteWebEntry) {
        if idleEntry === entry {
            clearIdle()
        }
    }

    func clearIdle() {
        guard let entry = idleEntry else { return }
        idleEntry = nil
        warmupDelegate = nil
        teardown(entry)
    }

    private func teardown(_ entry: WarmNoteWebEntry) {
        entry.messageProxy.target = nil
        entry.webView.configuration.userContentController.removeScriptMessageHandler(forName: "leverNote")
        entry.webView.navigationDelegate = nil
    }

    private final class WarmupDelegate: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
        weak var pool: NoteWebViewPool?
        weak var entry: WarmNoteWebEntry?
        let isDark: Bool

        init(pool: NoteWebViewPool, isDark: Bool) {
            self.pool = pool
            self.isDark = isDark
        }

        func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
            guard let dict = message.body as? [String: Any],
                  (dict["type"] as? String) == "loaded" else { return }
            MainActor.assumeIsolated {
                guard let entry else { return }
                entry.isPageLoaded = true
                entry.webView.evaluateJavaScript(
                    "window.leverNote && window.leverNote.setDark && window.leverNote.setDark(\(isDark ? "true" : "false"))",
                    completionHandler: nil
                )
            }
        }

        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            MainActor.assumeIsolated {
                if let entry {
                    pool?.discard(entry)
                }
            }
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
            guard let url = action.request.url,
                  url.scheme?.lowercased() == "lever-note",
                  url.host == "editor" else {
                decisionHandler(.cancel)
                return
            }
            decisionHandler(.allow)
        }
    }
}

struct NoteWebView: UIViewRepresentable {
    let controller: NoteWebController
    let deviceId: String
    let works: WorksStore
    let isDark: Bool
    var onOpenWebURL: ((URL) -> Void)? = nil
    var onOpenNote: ((String) -> Void)? = nil
    var onOpenAttachment: ((URL) -> Void)? = nil

    func makeCoordinator() -> Coordinator {
        Coordinator(
            controller: controller,
            onOpenWebURL: onOpenWebURL,
            onOpenNote: onOpenNote,
            onOpenAttachment: onOpenAttachment
        )
    }

    func makeUIView(context: Context) -> WKWebView {
        let entry = NoteWebViewPool.shared.acquire(
            deviceId: deviceId,
            store: works.store,
            isDark: isDark,
            coordinator: context.coordinator
        )
        context.coordinator.poolEntry = entry
        context.coordinator.lastIsDark = isDark
        context.coordinator.attachKeyboardObservers(for: entry.webView)
        controller.webView = entry.webView
        if entry.isPageLoaded {
            controller.markPageLoaded()
        }
        return entry.webView
    }

    func updateUIView(_ web: WKWebView, context: Context) {
        context.coordinator.onOpenWebURL = onOpenWebURL
        context.coordinator.onOpenNote = onOpenNote
        context.coordinator.onOpenAttachment = onOpenAttachment
        context.coordinator.poolEntry?.schemeHandler.configure(deviceId: deviceId, store: works.store)
        if context.coordinator.lastIsDark != isDark {
            context.coordinator.lastIsDark = isDark
            Self.applySurfaceStyle(to: web, isDark: isDark)
        }
    }

    static func dismantleUIView(_ web: WKWebView, coordinator: Coordinator) {
        coordinator.detachKeyboardObservers()
        if let entry = coordinator.poolEntry {
            coordinator.poolEntry = nil
            NoteWebViewPool.shared.release(
                entry,
                controller: coordinator.controller,
                coordinator: coordinator,
                isDark: coordinator.lastIsDark
            )
        } else {
            let controller = coordinator.controller
            Task { @MainActor in
                _ = coordinator
                await controller.flush(timeoutMs: 300)
                controller.onFlushCompleted?()
                web.configuration.userContentController.removeScriptMessageHandler(forName: "leverNote")
                web.navigationDelegate = nil
            }
        }
    }

    static func applySurfaceStyle(to web: WKWebView, isDark: Bool) {
        web.overrideUserInterfaceStyle = isDark ? .dark : .light
        let bg = isDark
            ? UIColor(red: 0.078, green: 0.078, blue: 0.090, alpha: 1) // #141417
            : UIColor.white
        web.backgroundColor = bg
        web.scrollView.backgroundColor = bg
    }

    final class Coordinator: NSObject, WKScriptMessageHandler, WKNavigationDelegate {
        let controller: NoteWebController
        var onOpenWebURL: ((URL) -> Void)?
        var onOpenNote: ((String) -> Void)?
        var onOpenAttachment: ((URL) -> Void)?
        var lastIsDark: Bool = false
        fileprivate var poolEntry: WarmNoteWebEntry?
        private weak var observedWebView: WKWebView?
        private var keyboardObservers: [NSObjectProtocol] = []

        init(
            controller: NoteWebController,
            onOpenWebURL: ((URL) -> Void)?,
            onOpenNote: ((String) -> Void)?,
            onOpenAttachment: ((URL) -> Void)?
        ) {
            self.controller = controller
            self.onOpenWebURL = onOpenWebURL
            self.onOpenNote = onOpenNote
            self.onOpenAttachment = onOpenAttachment
        }

        deinit {
            detachKeyboardObservers()
        }

        func attachKeyboardObservers(for webView: WKWebView) {
            detachKeyboardObservers()
            observedWebView = webView
            let nc = NotificationCenter.default
            let changeObs = nc.addObserver(
                forName: UIResponder.keyboardWillChangeFrameNotification,
                object: nil,
                queue: .main
            ) { [weak self] note in
                guard let self,
                      let frame = (note.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? NSValue)?.cgRectValue,
                      let web = self.observedWebView,
                      let window = web.window else { return }
                let local = web.convert(frame, from: window)
                let overlap = max(0, web.bounds.maxY - local.minY)
                MainActor.assumeIsolated {
                    self.controller.setBottomInset(overlap > 0 ? overlap + 56 : 0)
                }
            }
            let hideObs = nc.addObserver(
                forName: UIResponder.keyboardWillHideNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                guard let self else { return }
                MainActor.assumeIsolated {
                    self.controller.setBottomInset(0)
                }
            }
            keyboardObservers = [changeObs, hideObs]
        }

        func detachKeyboardObservers() {
            for obs in keyboardObservers {
                NotificationCenter.default.removeObserver(obs)
            }
            keyboardObservers.removeAll()
        }

        func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
            let body = message.body
            MainActor.assumeIsolated {
                if let dict = body as? [String: Any], (dict["type"] as? String) == "loaded" {
                    poolEntry?.isPageLoaded = true
                }
                controller.receive(body)
            }
        }

        func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
            MainActor.assumeIsolated {
                poolEntry?.isPageLoaded = false
                controller.markUnloadedForRecovery()
                controller.onProcessTerminated?()
            }
            webView.load(URLRequest(url: URL(string: "lever-note://editor/mobile-note.html")!))
        }

        func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void) {
            guard let url = action.request.url else { return decisionHandler(.cancel) }
            let scheme = url.scheme?.lowercased() ?? ""

            if scheme == "lever-note" {
                // Internal @Note link (`lever-note:<uuid>`)
                if url.host == nil || url.host?.isEmpty == true {
                    let rawId = url.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
                    if !rawId.isEmpty {
                        onOpenNote?(rawId)
                    }
                    return decisionHandler(.cancel)
                }
                // Clicking a file attachment link (`<a href="/api/tasks/note-assets/...">`) opens native share/QuickLook
                if url.host == "editor", url.path.hasPrefix("/api/tasks/note-assets/") {
                    onOpenAttachment?(url)
                    return decisionHandler(.cancel)
                }
                if url.host == "editor" {
                    return decisionHandler(.allow)
                }
                return decisionHandler(.cancel)
            }

            if action.navigationType == .linkActivated {
                if scheme == "http" || scheme == "https" {
                    if let onOpenWebURL {
                        onOpenWebURL(url)
                    } else {
                        UIApplication.shared.open(url)
                    }
                    return decisionHandler(.cancel)
                }
                if ["mailto", "tel"].contains(scheme) {
                    UIApplication.shared.open(url)
                    return decisionHandler(.cancel)
                }
            }
            decisionHandler(.cancel)
        }
    }
}

/// Serves the bundled editor, Agent avatars, and note attachments.
/// Attachments come from the phone first so images added offline show before reaching the computer.
final class NoteSchemeHandler: NSObject, WKURLSchemeHandler {
    private var _deviceId: String
    private weak var _store: LeverStore?
    private let lock = NSLock()
    private var stopped = Set<ObjectIdentifier>()

    private var currentContext: (deviceId: String, store: LeverStore?) {
        lock.withLock { (_deviceId, _store) }
    }

    func configure(deviceId: String, store: LeverStore?) {
        lock.withLock {
            _deviceId = deviceId
            _store = store
        }
    }

    private static let mimeTypes: [String: String] = [
        "html": "text/html",
        "js": "text/javascript",
        "css": "text/css",
        "svg": "image/svg+xml",
        "woff2": "font/woff2",
        "woff": "font/woff",
        "ttf": "font/ttf",
        "otf": "font/otf",
        "wasm": "application/wasm",
        "json": "application/json",
        "png": "image/png",
        "jpg": "image/jpeg",
        "jpeg": "image/jpeg",
        "gif": "image/gif",
        "webp": "image/webp",
        "ico": "image/x-icon",
    ]

    init(deviceId: String, store: LeverStore?) {
        self._deviceId = deviceId
        self._store = store
    }

    static func isValidNoteAssetHash(_ hash: String) -> Bool {
        guard hash.count == 64 else { return false }
        return hash.utf8.allSatisfy { b in
            (b >= 0x30 && b <= 0x39) || (b >= 0x61 && b <= 0x66)
        }
    }

    func webView(_ webView: WKWebView, start task: any WKURLSchemeTask) {
        guard let url = task.request.url else { return task.didFailWithError(URLError(.badURL)) }
        let path = url.path

        if path.hasPrefix("/api/tasks/note-assets/") {
            let remainder = String(path.dropFirst("/api/tasks/note-assets/".count))
            let hash = remainder.split(separator: "/", maxSplits: 1).first.map(String.init) ?? ""
            guard Self.isValidNoteAssetHash(hash) else {
                return task.didFailWithError(URLError(.badURL))
            }
            let id = ObjectIdentifier(task)
            let device = currentContext.deviceId
            let preferredName = URLComponents(url: url, resolvingAgainstBaseURL: false)?
                .queryItems?.first(where: { $0.name == "name" })?.value ?? ""
            Task {
                let local = WorksStore.assetDirectory.appendingPathComponent(hash)
                var result: (Data, String)?
                if let data = try? Data(contentsOf: local), !data.isEmpty {
                    let mime = WorkspaceAssetCache.sniffDataMIME(data, forPath: preferredName)
                    result = (data, mime)
                } else if !device.isEmpty,
                          let fetched = try? await LeverBridge.shared.fetchBinaryWithContentType("/api/nodes/\(device)/tasks/note-assets/\(hash)"),
                          !fetched.data.isEmpty {
                    WorkspaceAssetCache.persistNoteAssetToDisk(hash: hash, data: fetched.data)
                    let mime = WorkspaceAssetCache.sniffDataMIME(fetched.data, rawMIME: fetched.contentType, forPath: preferredName)
                    result = (fetched.data, mime)
                }
                await MainActor.run {
                    guard !self.consume(id) else { return }
                    guard let (data, type) = result else { return task.didFailWithError(URLError(.fileDoesNotExist)) }
                    self.respond(task, url: url, data: data, type: type, isNoteAsset: true)
                }
            }
            return
        }

        if let hash = path.split(separator: "/").last.map(String.init), path.hasPrefix("/api/avatars/") {
            let id = ObjectIdentifier(task)
            let (device, store) = currentContext
            Task { @MainActor in
                var avatarData: Data?
                var contentType = "image/png"
                if let store, !device.isEmpty,
                   let ref = LeverMedia(space: store.activeSpace?.id, device: device, kind: .avatar, id: hash) {
                    if let fetched = try? await store.media.pipeline.data(for: ref.originalRequest) {
                        avatarData = fetched.0
                    }
                }
                if avatarData == nil, !device.isEmpty,
                   let fetched = try? await LeverBridge.shared.fetchBinaryWithContentType("/api/nodes/\(device)/avatars/\(hash)") {
                    avatarData = fetched.data
                    if !fetched.contentType.isEmpty { contentType = fetched.contentType }
                }
                guard !self.consume(id) else { return }
                guard let data = avatarData else { return task.didFailWithError(URLError(.fileDoesNotExist)) }
                self.respond(task, url: url, data: data, type: contentType)
            }
            return
        }

        guard let resourceRoot = Bundle.main.resourceURL?.appendingPathComponent("NoteEditor") else {
            return task.didFailWithError(URLError(.fileDoesNotExist))
        }
        let file = resourceRoot.appendingPathComponent(String(path.drop { $0 == "/" }))
        guard file.standardizedFileURL.path.hasPrefix(resourceRoot.standardizedFileURL.path) else {
            return task.didFailWithError(URLError(.fileDoesNotExist))
        }
        let ext = file.pathExtension.lowercased()
        let mime = Self.mimeTypes[ext] ?? "application/octet-stream"
        let cacheKey = file.standardizedFileURL.path as NSString
        if let cached = Self.bundleFileCache.object(forKey: cacheKey) {
            respond(task, url: url, data: cached as Data, type: mime)
            return
        }
        let id = ObjectIdentifier(task)
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            let data = try? Data(contentsOf: file)
            if let data {
                Self.bundleFileCache.setObject(data as NSData, forKey: cacheKey)
            }
            DispatchQueue.main.async {
                guard let self, !self.consume(id) else { return }
                guard let data else { return task.didFailWithError(URLError(.fileDoesNotExist)) }
                self.respond(task, url: url, data: data, type: mime)
            }
        }
    }

    private static let bundleFileCache: NSCache<NSString, NSData> = {
        let c = NSCache<NSString, NSData>()
        c.countLimit = 32
        return c
    }()

    func webView(_ webView: WKWebView, stop task: any WKURLSchemeTask) {
        lock.withLock { _ = stopped.insert(ObjectIdentifier(task)) }
    }

    private func consume(_ id: ObjectIdentifier) -> Bool { lock.withLock { stopped.remove(id) != nil } }

    private func respond(_ task: any WKURLSchemeTask, url: URL, data: Data, type: String, isNoteAsset: Bool = false) {
        var headers = [
            "Content-Type": type,
            "Content-Length": "\(data.count)",
            "Cache-Control": isNoteAsset ? "private, max-age=31536000, immutable" : "max-age=300",
            "X-Content-Type-Options": "nosniff",
        ]
        if isNoteAsset {
            headers["Content-Security-Policy"] = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:"
        }
        task.didReceive(HTTPURLResponse(url: url, statusCode: 200, httpVersion: "HTTP/1.1", headerFields: headers)!)
        task.didReceive(data)
        task.didFinish()
    }
}
