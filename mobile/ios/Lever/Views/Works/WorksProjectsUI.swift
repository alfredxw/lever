import SwiftUI

// MARK: - Project Navigation Route & Sub-View Kinds

enum ProjectSubKind: String, Hashable, Codable, Sendable {
    case list
    case board
    case customList
    case customBoard
}

struct ProjectRoute: Hashable, Identifiable {
    let deviceId: String
    /// Nil represents the synthetic "Unassigned" bucket (`未归属`).
    let projectId: String?
    let projectName: String
    var initialSubKind: ProjectSubKind = .list
    var initialSubId: String? = nil

    var id: String {
        "\(deviceId)|\(projectId ?? "__unassigned__")|\(projectName)|\(initialSubKind.rawValue)|\(initialSubId ?? "")"
    }
}

// MARK: - Project Visual Accents (Restrained Semantic Dots)

enum ProjectAccentPalette {
    private static let colors: [Color] = [
        LeverTheme.syncBlue,
        LeverTheme.runningEmerald,
        LeverTheme.approvalAmber,
        Color(red: 0.55, green: 0.36, blue: 0.96),
        Color(red: 0.92, green: 0.28, blue: 0.60),
        Color(red: 0.08, green: 0.72, blue: 0.65),
    ]

    static func color(for projectId: String?, name: String) -> Color {
        guard let projectId, !projectId.isEmpty else { return LeverTheme.inkTertiary }
        let seed = projectId + "|" + name
        var hash: UInt64 = 5381
        for byte in seed.utf8 {
            hash = ((hash << 5) &+ hash) &+ UInt64(byte)
        }
        return colors[Int(hash % UInt64(colors.count))]
    }
}

// MARK: - Project Detail Screen (Pushed onto NavigationStack, TabBar Auto-Hidden)

struct WorksProjectDetailView: View {
    @Bindable var works: WorksStore
    let route: ProjectRoute
    let onOpenNote: (NoteRoute) -> Void
    var onOpenTopic: ((TopicRoute) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var activeKind: ProjectSubKind
    @State private var activeViewId: String?
    @State private var selectedTask: BoardTask?
    @State private var dispatchingTask: BoardTask?
    @State private var editingItem: EditingWorkItem?
    @State private var snoozeTask: BoardTask?
    @State private var cancelTask: BoardTask?
    @State private var duplicateTask: BoardTask?
    @State private var showCreateSubItem = false
    @State private var kanbanCompactList = false
    @State private var activeKanbanStage: KanbanStage = .todo

    init(
        works: WorksStore,
        route: ProjectRoute,
        onOpenNote: @escaping (NoteRoute) -> Void,
        onOpenTopic: ((TopicRoute) -> Void)? = nil
    ) {
        self.works = works
        self.route = route
        self.onOpenNote = onOpenNote
        self.onOpenTopic = onOpenTopic
        _activeKind = State(initialValue: route.initialSubKind)
        _activeViewId = State(initialValue: route.initialSubId)
    }

    private var liveProject: WorksProject? {
        if let pid = route.projectId {
            return works.projects(on: route.deviceId).first { $0.id == pid }
        }
        return nil
    }

    private var displayName: String {
        if let liveProject { return liveProject.name }
        return route.projectName.isEmpty ? L("未归属", "Unassigned") : route.projectName
    }

    private var isUnassignedBucket: Bool {
        route.projectId == nil && route.projectName.isEmpty
    }

    private var accentColor: Color {
        ProjectAccentPalette.color(for: route.projectId, name: displayName)
    }

    private var editable: Bool { works.canEditWorks(route.deviceId) }
    private var online: Bool { works.isOnline(route.deviceId) }

    private var linkedAgentRecords: [ArchiveRecord] {
        guard let pid = route.projectId else { return [] }
        return works.linkedAgents(deviceId: route.deviceId, projectId: pid)
    }

    private var projectTasks: [BoardTask] {
        works.boardTasks(route.deviceId).filter { task in
            if isUnassignedBucket {
                return task.project.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            }
            return task.project.compare(displayName, options: [.caseInsensitive, .diacriticInsensitive]) == .orderedSame
        }
    }

    private var projectNotes: [TaskNoteSummary] {
        guard !isUnassignedBucket else { return [] }
        return (works.works[route.deviceId]?.notes ?? [])
            .filter { note in
                guard note.state == "active" else { return false }
                let key = WorksStore.key(route.deviceId, note.id)
                let proj = (works.drafts[key]?.project ?? note.project ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
                return proj.compare(displayName, options: [.caseInsensitive, .diacriticInsensitive]) == .orderedSame
            }
            .sorted { works.noteUpdatedAt(route.deviceId, $0) > works.noteUpdatedAt(route.deviceId, $1) }
    }

    private var projectViews: [TaskView] {
        guard let pid = route.projectId else { return [] }
        return (works.works[route.deviceId]?.views ?? []).filter { $0.projectId == pid }
    }

    private var currentCustomView: TaskView? {
        guard let activeViewId else { return nil }
        return projectViews.first { $0.id == activeViewId }
    }

    private var activeSubTitle: String {
        switch activeKind {
        case .list: return L("需求列表", "Requirements")
        case .board: return L("看板", "Board")
        case .customList, .customBoard:
            return currentCustomView?.name ?? L("自定义视图", "Custom View")
        }
    }

    private var filteredTasks: [BoardTask] {
        guard let customView = currentCustomView, activeKind == .customList || activeKind == .customBoard else {
            return projectTasks
        }
        return projectTasks.filter { task in
            if let statuses = customView.filters.status, !statuses.isEmpty {
                if !statuses.contains(task.status.rawValue) { return false }
            }
            if let agents = customView.filters.agent, !agents.isEmpty {
                if !agents.contains(task.agentId ?? "") { return false }
            }
            return true
        }
    }

    var body: some View {
        ZStack(alignment: .top) {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if !online || !editable {
                        offlineReadOnlyBanner
                    }

                    if let scopePath = liveProject?.compactScopeDisplay {
                        scopeHeaderStrip(scopePath: scopePath)
                    }

                    if activeKind == .board || activeKind == .customBoard {
                        ProjectKanbanBoardView(
                            works: works,
                            tasks: filteredTasks,
                            compactList: $kanbanCompactList,
                            activeStage: $activeKanbanStage,
                            editable: editable,
                            onSelectTask: { selectedTask = $0 },
                            onSnooze: { snoozeTask = $0 },
                            onCancel: { cancelTask = $0 }
                        )
                    } else {
                        projectRequirementsList
                    }

                    if !projectNotes.isEmpty {
                        projectNotesSection
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 34)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .refreshable { await works.refresh(forceReconnect: true) }
        }
        .floatingTopBar {
            projectTopBar
        }
        .modifier(SoftBottomScrollEdgeModifier())
        .toolbar(.hidden, for: .navigationBar)
        .sheet(item: $selectedTask) { task in
            TaskDetailView(works: works, task: task) { noteId in
                selectedTask = nil
                onOpenNote(NoteRoute(deviceId: task.deviceId, noteId: noteId))
            }
        }
        .sheet(item: $dispatchingTask) { task in
            DispatchSheet(works: works, task: task)
        }
        .sheet(item: $editingItem) { editing in
            WorkItemEditor(works: works, editing: editing)
        }
        .sheet(item: $snoozeTask) { task in
            TaskSnoozeSheet(
                title: L("延后决定", "Defer Work Item"),
                currentSnoozedUntil: task.taskSnoozedUntil,
                onSnooze: { untilMs in
                    works.applyWorkflowWithUndo(task, action: "snooze", snoozedUntil: untilMs)
                },
                onUnsnooze: task.isTaskSnoozed() ? {
                    works.applyWorkflowWithUndo(task, action: "unsnooze")
                } : nil
            )
        }
        .sheet(item: $cancelTask) { task in
            TaskCancelSheet(taskTitle: task.title) { reason in
                works.cancelTask(task, reason: reason)
            }
        }
        .sheet(item: $duplicateTask) { task in
            TaskDuplicateSheet(works: works, task: task) { targetId in
                works.markTaskDuplicate(task, of: targetId)
            }
        }
        .sheet(isPresented: $showCreateSubItem) {
            CreateProjectSubItemSheet(
                works: works,
                deviceId: route.deviceId,
                projectId: route.projectId,
                projectName: displayName,
                onCreatedNote: { note in
                    onOpenNote(NoteRoute(deviceId: route.deviceId, noteId: note.id))
                },
                onCreatedView: { view in
                    activeViewId = view.id
                    activeKind = view.display == "board" ? .customBoard : .customList
                }
            )
        }
    }

    private var projectTopBar: some View {
        LiquidGlassGroup(spacing: 8) {
            HStack(spacing: 8) {
                LiquidGlassIconButton(
                    systemImage: "chevron.left",
                    accessibilityLabel: L("返回", "Back"),
                    size: 38,
                    iconSize: 16
                ) {
                    dismiss()
                }

                Menu {
                    Section(displayName) {
                        Button {
                            Haptics.light()
                            activeKind = .list
                            activeViewId = nil
                        } label: {
                            let label = L("需求列表（固定）", "Requirements (Pinned)")
                            if activeKind == .list { Label(label, systemImage: "checkmark") } else { Label(label, systemImage: "checklist") }
                        }

                        Button {
                            Haptics.light()
                            activeKind = .board
                            activeViewId = nil
                        } label: {
                            let label = L("看板（默认）", "Board (Default)")
                            if activeKind == .board { Label(label, systemImage: "checkmark") } else { Label(label, systemImage: "rectangle.split.3x1") }
                        }
                    }

                    if !projectViews.isEmpty {
                        Section(L("自定义视图", "Custom Views")) {
                            ForEach(projectViews) { view in
                                Button {
                                    Haptics.light()
                                    activeViewId = view.id
                                    activeKind = view.display == "board" ? .customBoard : .customList
                                } label: {
                                    let selected = (activeKind == .customBoard || activeKind == .customList) && activeViewId == view.id
                                    if selected {
                                        Label(view.name, systemImage: "checkmark")
                                    } else {
                                        Label(view.name, systemImage: view.display == "board" ? "rectangle.split.3x1" : "list.bullet")
                                    }
                                }
                            }
                        }
                    }

                    if !projectNotes.isEmpty {
                        Section(L("项目笔记", "Project Notes")) {
                            ForEach(projectNotes) { note in
                                Button {
                                    Haptics.light()
                                    onOpenNote(NoteRoute(deviceId: route.deviceId, noteId: note.id))
                                } label: {
                                    Label(note.title.isEmpty ? L("未命名笔记", "Untitled Note") : note.title, systemImage: "doc.text")
                                }
                            }
                        }
                    }

                    if let pid = route.projectId, !isUnassignedBucket {
                        Divider()
                        let isPinned = works.isProjectPinned(route.deviceId, projectId: pid)
                        Button {
                            works.togglePinProject(route.deviceId, projectId: pid)
                        } label: {
                            Label(
                                isPinned ? L("取消置顶项目", "Unpin Project") : L("置顶项目", "Pin Project"),
                                systemImage: isPinned ? "pin.slash" : "pin"
                            )
                        }
                    }

                    if editable && !isUnassignedBucket {
                        Divider()
                        Button {
                            Haptics.light()
                            showCreateSubItem = true
                        } label: {
                            Label(L("新建笔记或视图…", "New Note or View…"), systemImage: "plus")
                        }
                    }
                } label: {
                    let pill = HStack(spacing: 6) {
                        RoundedRectangle(cornerRadius: 3, style: .continuous)
                            .fill(accentColor)
                            .frame(width: 8, height: 8)
                        Text("\(displayName) · \(activeSubTitle)")
                            .font(.system(size: 14.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                        Image(systemName: "chevron.down")
                            .font(.system(size: 10, weight: .bold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.horizontal, 13)
                    .frame(height: 38)
                    .contentShape(Capsule())

                    if #available(iOS 26.0, *) {
                        pill.glassEffect(.regular.interactive(), in: Capsule())
                    } else {
                        pill
                            .background(LeverTheme.surfaceInset, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                    }
                }

                Spacer(minLength: 0)

                if editable {
                    Menu {
                        Button {
                            editingItem = EditingWorkItem(
                                deviceId: route.deviceId,
                                item: nil,
                                initialProject: isUnassignedBucket ? "" : displayName
                            )
                        } label: {
                            Label(L("新建需求", "New Work Item"), systemImage: "checklist")
                        }
                        if !isUnassignedBucket {
                            Button {
                                showCreateSubItem = true
                            } label: {
                                Label(L("新建项目笔记或视图…", "New Note or View…"), systemImage: "plus.rectangle.on.folder")
                            }
                        }
                    } label: {
                        let plusGlyph = Image(systemName: "plus")
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 38, height: 38)
                            .contentShape(Circle())
                        if #available(iOS 26.0, *) {
                            plusGlyph.glassEffect(.regular.interactive(), in: Circle())
                        } else {
                            plusGlyph
                                .background(LeverTheme.surfaceInset, in: Circle())
                                .overlay(Circle().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }
                    }
                    .accessibilityLabel(L("新建需求、笔记或视图", "New work item, note, or view"))
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.top, 4)
        .padding(.bottom, 8)
    }

    private var offlineReadOnlyBanner: some View {
        HStack(spacing: 8) {
            Image(systemName: online ? "lock" : "wifi.slash")
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(
                !online
                    ? L("宿主机离线 · 当前仅只读查看，触发 Agent 运行已禁用", "Host offline · read-only browsing; starting Agent runs is disabled")
                    : L("只读权限 · 可浏览需求与看板，请在桌面端修改", "Read-only access · view only on this device")
            )
            .font(.system(size: 12))
            .foregroundStyle(LeverTheme.inkSecondary)
            .fixedSize(horizontal: false, vertical: true)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
    }

    private func scopeHeaderStrip(scopePath: String) -> some View {
        HStack(spacing: 8) {
            HStack(spacing: 5) {
                Image(systemName: "folder")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(scopePath)
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 4)
            if !linkedAgentRecords.isEmpty {
                HStack(spacing: 5) {
                    AgentAvatarStack(
                        store: works.store,
                        deviceId: route.deviceId,
                        agentIds: linkedAgentRecords.map(\.id),
                        size: 19
                    )
                    Text(L("共享 Scope", "Shared Scope"))
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }

    private var projectRequirementsList: some View {
        let openTasks = filteredTasks.filter { $0.status != .done && $0.status != .closed }
        let closedTasks = filteredTasks.filter { $0.status == .done || $0.status == .closed }

        return VStack(alignment: .leading, spacing: 14) {
            if openTasks.isEmpty && closedTasks.isEmpty {
                WorkbenchCard {
                    VStack(spacing: 8) {
                        Image(systemName: "checklist")
                            .font(.system(size: 26, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("该项目下暂无需求", "No work items in this project yet"))
                            .font(.system(size: 14.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        if editable {
                            LiquidGlassProminentButton(title: L("新建需求", "New Work Item"), systemImage: "plus", size: .xs) {
                                editingItem = EditingWorkItem(
                                    deviceId: route.deviceId,
                                    item: nil,
                                    initialProject: isUnassignedBucket ? "" : displayName
                                )
                            }
                            .padding(.top, 2)
                        }
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 12)
                }
            } else {
                if !openTasks.isEmpty {
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: activeSubTitle, count: openTasks.count)
                        taskListContainer(openTasks)
                    }
                }
                if !closedTasks.isEmpty {
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("已收口与留痕", "Closed & Decisions"), count: closedTasks.count)
                        taskListContainer(closedTasks)
                    }
                }
            }
        }
    }

    private func taskListContainer(_ items: [BoardTask]) -> some View {
        LazyVStack(spacing: 0) {
            ForEach(Array(items.enumerated()), id: \.element.id) { idx, task in
                CompactProjectTaskRow(
                    works: works,
                    task: task,
                    editable: editable,
                    onTap: { selectedTask = task },
                    onSnooze: { snoozeTask = task },
                    onCancel: { cancelTask = task }
                )
                if idx < items.count - 1 {
                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)
                        .padding(.leading, 36)
                }
            }
        }
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }

    private var projectNotesSection: some View {
        VStack(alignment: .leading, spacing: 8) {
            WorkbenchSectionHeader(title: L("项目笔记", "Project Notes"), count: projectNotes.count)
            VStack(spacing: 0) {
                ForEach(Array(projectNotes.enumerated()), id: \.element.id) { idx, note in
                    let key = WorksStore.key(route.deviceId, note.id)
                    let title = (works.drafts[key]?.title ?? note.title).trimmedFast
                    Button {
                        Haptics.light()
                        onOpenNote(NoteRoute(deviceId: route.deviceId, noteId: note.id))
                    } label: {
                        HStack(spacing: 10) {
                            Image(systemName: "doc.text")
                                .font(.system(size: 14, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .frame(width: 28, height: 28)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))

                            VStack(alignment: .leading, spacing: 2) {
                                Text(title.isEmpty ? L("未命名笔记", "Untitled Note") : title)
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                if let preview = works.noteFirstPreviewLine(route.deviceId, note.id, excludingTitle: title) {
                                    Text(preview)
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            }
                            Spacer(minLength: 4)
                            Image(systemName: "chevron.right")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .padding(.horizontal, 12)
                        .padding(.vertical, 10)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .contextMenu {
                        if works.canEditNotes(route.deviceId) {
                            Button {
                                Task {
                                    await works.setNoteProject(route.deviceId, noteId: note.id, project: "")
                                }
                            } label: {
                                Label(L("移至自由笔记", "Move to Free Notes"), systemImage: "folder.badge.minus")
                            }
                        }
                    }

                    if idx < projectNotes.count - 1 {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(height: 0.5)
                            .padding(.leading, 48)
                    }
                }
            }
            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        }
    }
}

// MARK: - Mobile Kanban Snap-Scroll Columns + Compact List Toggle

enum KanbanStage: String, CaseIterable, Identifiable, Hashable {
    case todo
    case running
    case review
    case done

    var id: String { rawValue }

    var title: String {
        switch self {
        case .todo: L("待办", "To Do")
        case .running: L("进行中", "In Progress")
        case .review: L("待验收", "Review")
        case .done: L("已完成", "Done")
        }
    }

    var dotColor: Color {
        switch self {
        case .todo: LeverTheme.inkTertiary
        case .running: LeverTheme.runningEmerald
        case .review: LeverTheme.approvalAmber
        case .done: LeverTheme.runningEmerald
        }
    }

    func matches(_ task: BoardTask) -> Bool {
        switch self {
        case .todo: return task.status == .todo || task.status == .unconfirmed
        case .running: return task.status == .running
        case .review: return task.status == .review || task.status == .attention
        case .done: return task.status == .done
        }
    }
}

struct ProjectKanbanBoardView: View {
    @Bindable var works: WorksStore
    let tasks: [BoardTask]
    @Binding var compactList: Bool
    @Binding var activeStage: KanbanStage
    let editable: Bool
    let onSelectTask: (BoardTask) -> Void
    let onSnooze: (BoardTask) -> Void
    let onCancel: (BoardTask) -> Void

    var body: some View {
        VStack(alignment: .leading, spacing: 11) {
            HStack(spacing: 8) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 7) {
                        ForEach(KanbanStage.allCases) { stage in
                            let count = tasks.filter { stage.matches($0) }.count
                            let selected = activeStage == stage
                            Button {
                                Haptics.light()
                                withAnimation(.snappy(duration: 0.24)) {
                                    activeStage = stage
                                }
                            } label: {
                                HStack(spacing: 4.5) {
                                    Text(stage.title)
                                        .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                                    Text("\(count)")
                                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                        .opacity(selected ? 0.8 : 0.6)
                                }
                                .foregroundStyle(selected ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                .padding(.horizontal, 11)
                                .frame(height: 30)
                                .background(
                                    Capsule()
                                        .fill(selected ? LeverTheme.inkPrimary : LeverTheme.surface)
                                        .overlay(Capsule().strokeBorder(selected ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                LiquidGlassCapsuleButton(
                    title: compactList ? L("列卡片", "Columns") : L("列表", "List"),
                    systemImage: compactList ? "rectangle.split.3x1" : "list.bullet",
                    size: .xs
                ) {
                    withAnimation(.snappy(duration: 0.22)) {
                        compactList.toggle()
                    }
                }
            }

            if compactList {
                VStack(alignment: .leading, spacing: 12) {
                    ForEach(KanbanStage.allCases) { stage in
                        let items = tasks.filter { stage.matches($0) }
                        if !items.isEmpty {
                            VStack(alignment: .leading, spacing: 6) {
                                WorkbenchSectionHeader(title: stage.title, count: items.count)
                                LazyVStack(spacing: 0) {
                                    ForEach(Array(items.enumerated()), id: \.element.id) { idx, task in
                                        CompactProjectTaskRow(
                                            works: works,
                                            task: task,
                                            editable: editable,
                                            onTap: { onSelectTask(task) },
                                            onSnooze: { onSnooze(task) },
                                            onCancel: { onCancel(task) }
                                        )
                                        if idx < items.count - 1 {
                                            Rectangle()
                                                .fill(LeverTheme.hairline)
                                                .frame(height: 0.5)
                                                .padding(.leading, 36)
                                        }
                                    }
                                }
                                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                            }
                        }
                    }
                }
            } else {
                ScrollViewReader { proxy in
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(alignment: .top, spacing: 10) {
                            ForEach(KanbanStage.allCases) { stage in
                                kanbanColumn(stage)
                                    .id(stage)
                            }
                        }
                        .scrollTargetLayout()
                        .padding(.horizontal, 16)
                    }
                    .scrollTargetBehavior(.viewAligned)
                    .padding(.horizontal, -16)
                    .onChange(of: activeStage) { _, next in
                        withAnimation(.snappy(duration: 0.26)) {
                            proxy.scrollTo(next, anchor: .center)
                        }
                    }
                }

                Text(L("左右滑动切换看板列 · 点「流转 ▾」单手改阶段", "Swipe columns · tap Move ▾ for one-handed stage changes"))
                    .font(.system(size: 11))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(maxWidth: .infinity, alignment: .center)
            }
        }
    }

    private func kanbanColumn(_ stage: KanbanStage) -> some View {
        let items = tasks.filter { stage.matches($0) }
        return VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Circle()
                    .strokeBorder(stage.dotColor, lineWidth: stage == .todo ? 1.5 : 0)
                    .background(Circle().fill(stage == .todo ? .clear : stage.dotColor))
                    .frame(width: 8, height: 8)
                Text(stage.title)
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text("\(items.count)")
                    .font(.system(size: 12, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
                Spacer()
            }
            .padding(.horizontal, 3)

            if items.isEmpty {
                Text(L("此阶段暂无工作项", "No items in this stage"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 28)
                    .overlay(
                        RoundedRectangle(cornerRadius: 11, style: .continuous)
                            .strokeBorder(LeverTheme.hairlineStrong, style: StrokeStyle(lineWidth: 0.8, dash: [4, 4]))
                    )
            } else {
                ForEach(items) { task in
                    kanbanCard(task)
                }
            }

            Spacer(minLength: 0)
        }
        .padding(11)
        .frame(width: 304, alignment: .topLeading)
        .frame(minHeight: 360, alignment: .topLeading)
        .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 16, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }

    private func kanbanCard(_ task: BoardTask) -> some View {
        let agentRec = works.agentRecord(task.deviceId, task.agentId)
        let dueText = task.deadlineLabel(allDayTime: works.allDayTime(for: task.deviceId))

        return VStack(alignment: .leading, spacing: 9) {
            Button {
                Haptics.light()
                onSelectTask(task)
            } label: {
                Text(task.title)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(3)
                    .multilineTextAlignment(.leading)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .buttonStyle(.plain)

            HStack(spacing: 6) {
                if let agentRec {
                    AgentAvatarView(
                        name: agentRec.title ?? "AG",
                        avatar: agentRec.avatar,
                        avatarSpec: agentRec.avatarSpec,
                        deviceId: task.deviceId,
                        store: works.store,
                        seed: agentRec.id,
                        size: 20
                    )
                }

                if !task.priority.isEmpty {
                    Text(task.priority.uppercased())
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                if let dueText {
                    Text("· \(dueText)")
                        .font(.system(size: 11))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }

                Spacer(minLength: 4)

                if editable {
                    Menu {
                        if task.status != .todo {
                            Button {
                                works.applyWorkflowWithUndo(task, action: "todo")
                            } label: {
                                Label(L("退回待办", "Move to To Do"), systemImage: "circle")
                            }
                        }
                        if task.canSnooze {
                            Button {
                                onSnooze(task)
                            } label: {
                                Label(L("延后处理…", "Defer…"), systemImage: "alarm")
                            }
                        }
                        if task.status != .done {
                            Button {
                                works.setDone(task, true)
                            } label: {
                                Label(L("确认完成", "Mark Done"), systemImage: "checkmark.circle")
                            }
                        }
                        if task.status != .closed {
                            Divider()
                            Button(role: .destructive) {
                                onCancel(task)
                            } label: {
                                Label(L("取消留痕…", "Cancel with Reason…"), systemImage: "nosign")
                            }
                        }
                    } label: {
                        HStack(spacing: 3) {
                            Text(L("流转", "Move"))
                                .font(.system(size: 11, weight: .semibold))
                            Image(systemName: "chevron.down")
                                .font(.system(size: 8.5, weight: .bold))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .frame(height: 24)
                        .background(LeverTheme.surfaceElevated, in: Capsule())
                        .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                    }
                }
            }
        }
        .padding(11)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 13, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }
}

// MARK: - Compact Reusable Task Row (Overview / Project Detail)

struct CompactProjectTaskRow: View {
    @Bindable var works: WorksStore
    let task: BoardTask
    var showProject: Bool = false
    let editable: Bool
    let onTap: () -> Void
    let onSnooze: () -> Void
    let onCancel: () -> Void

    private var agentRec: ArchiveRecord? { works.agentRecord(task.deviceId, task.agentId) }
    private var dueLabel: String? { task.deadlineLabel(allDayTime: works.allDayTime(for: task.deviceId)) }
    private var projectOrSourceLabel: String? {
        if !task.project.isEmpty { return task.project }
        if let sid = task.sourceId,
           let name = works.works[task.deviceId]?.sources.first(where: { $0.id == sid })?.name,
           !name.isEmpty {
            return name
        }
        if !task.source.isEmpty && task.source != "workItem" && task.source != "written" {
            return task.source
        }
        return nil
    }

    var body: some View {
        Button {
            Haptics.light()
            onTap()
        } label: {
            HStack(alignment: .top, spacing: 10) {
                TaskStatusDot(status: task.status)

                VStack(alignment: .leading, spacing: 4.5) {
                    Text(task.title)
                        .font(.system(size: 14, weight: (task.status == .done || task.status == .closed) ? .regular : .medium))
                        .foregroundStyle((task.status == .done || task.status == .closed) ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                        .strikethrough(task.status == .done || task.isDecisionClosed)
                        .lineLimit(2)
                        .multilineTextAlignment(.leading)

                    HStack(spacing: 6) {
                        WorkbenchStatusPill(
                            text: task.isCancelled
                                ? L("已取消", "Cancelled")
                                : (task.isDuplicate ? L("已标重", "Duplicate") : task.status.label),
                            tone: task.isDecisionClosed ? .neutral : task.status.pillTone
                        )

                        if showProject, let label = projectOrSourceLabel {
                            Text(label)
                                .font(.system(size: 11.5, weight: task.project.isEmpty ? .regular : .medium))
                                .foregroundStyle(task.project.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }

                        if let dueLabel {
                            Text("· \(dueLabel)")
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                    }
                }

                Spacer(minLength: 4)

                if let agentRec {
                    AgentAvatarView(
                        name: agentRec.title ?? "AG",
                        avatar: agentRec.avatar,
                        avatarSpec: agentRec.avatarSpec,
                        deviceId: task.deviceId,
                        store: works.store,
                        seed: agentRec.id,
                        size: 22
                    )
                    .padding(.top, 2)
                }
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 11)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .contextMenu {
            if editable {
                if task.status != .done && task.status != .closed {
                    Button {
                        works.setDone(task, true)
                    } label: {
                        Label(L("确认完成", "Mark Done"), systemImage: "checkmark.circle")
                    }
                    if task.canSnooze {
                        Button(action: onSnooze) {
                            Label(L("延后处理…", "Defer…"), systemImage: "alarm")
                        }
                    }
                    Button(role: .destructive, action: onCancel) {
                        Label(L("取消留痕…", "Cancel with Reason…"), systemImage: "nosign")
                    }
                } else {
                    Button {
                        works.reopenTask(task)
                    } label: {
                        Label(L("重新打开", "Reopen"), systemImage: "arrow.uturn.backward")
                    }
                }
            }
        }
    }
}

// MARK: - Global Review Ledger (Done / Deferred / Cancelled / Duplicate + Reopen)

enum GlobalReviewSegment: String, CaseIterable, Identifiable {
    case done
    case deferred
    case cancelled
    case duplicate

    var id: String { rawValue }

    var label: String {
        switch self {
        case .done: L("已完成", "Completed")
        case .deferred: L("已延后", "Deferred")
        case .cancelled: L("已取消", "Cancelled")
        case .duplicate: L("已标重", "Duplicate")
        }
    }
}

struct WorksGlobalReviewSection: View {
    @Bindable var works: WorksStore
    let tasks: [BoardTask]
    let now: Date
    let onSelectTask: (BoardTask) -> Void

    @State private var segment: GlobalReviewSegment = .done

    private func filtered(_ seg: GlobalReviewSegment) -> [BoardTask] {
        tasks.filter { task in
            switch seg {
            case .done: return task.status == .done
            case .deferred: return task.isTaskSnoozed(now: now)
            case .cancelled: return task.isCancelled || (task.status == .closed && !task.isDuplicate)
            case .duplicate: return task.isDuplicate
            }
        }
    }

    var body: some View {
        var doneCount = 0
        var deferredCount = 0
        var cancelledCount = 0
        var duplicateCount = 0
        var items: [BoardTask] = []
        for task in tasks {
            let isDone = task.status == .done
            let isDeferred = task.isTaskSnoozed(now: now)
            let isCancelled = task.isCancelled || (task.status == .closed && !task.isDuplicate)
            let isDuplicate = task.isDuplicate
            if isDone { doneCount += 1 }
            if isDeferred { deferredCount += 1 }
            if isCancelled { cancelledCount += 1 }
            if isDuplicate { duplicateCount += 1 }
            switch segment {
            case .done where isDone,
                 .deferred where isDeferred,
                 .cancelled where isCancelled,
                 .duplicate where isDuplicate:
                items.append(task)
            default:
                break
            }
        }

        return VStack(alignment: .leading, spacing: 12) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 7) {
                    ForEach(GlobalReviewSegment.allCases) { seg in
                        let count: Int = switch seg {
                        case .done: doneCount
                        case .deferred: deferredCount
                        case .cancelled: cancelledCount
                        case .duplicate: duplicateCount
                        }
                        let active = segment == seg
                        Button {
                            Haptics.light()
                            withAnimation(.snappy(duration: 0.2)) {
                                segment = seg
                            }
                        } label: {
                            HStack(spacing: 4.5) {
                                Text(seg.label)
                                    .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                Text("\(count)")
                                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                    .opacity(active ? 0.8 : 0.6)
                            }
                            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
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
                }
            }

            if items.isEmpty {
                WorkbenchCard {
                    Text(L("当前分组暂无记录", "No records in this bucket"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 18)
                }
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(items.enumerated()), id: \.element.id) { idx, task in
                        reviewRow(task)
                        if idx < items.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 34)
                        }
                    }
                }
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
            }
        }
    }

    private func reviewRow(_ task: BoardTask) -> some View {
        let dupTarget = task.duplicateOfIssueId.flatMap { dupId in
            works.boardTasks(task.deviceId).first { $0.taskId == dupId }
        }
        let editable = works.canEditWorks(task.deviceId)

        return VStack(alignment: .leading, spacing: 8) {
            Button {
                Haptics.light()
                onSelectTask(task)
            } label: {
                HStack(alignment: .top, spacing: 10) {
                    TaskStatusDot(status: task.status)
                    VStack(alignment: .leading, spacing: 4) {
                        Text(task.title)
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(task.isDecisionClosed ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .strikethrough(task.isDecisionClosed)
                            .lineLimit(2)
                            .multilineTextAlignment(.leading)

                        HStack(spacing: 6) {
                            if !task.project.isEmpty {
                                Text(task.project)
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            if let until = task.taskSnoozedUntil, task.isTaskSnoozed(now: now) {
                                Text(L("延后至 \(TaskSnoozePreset.formatSnoozeLabel(untilMs: until, now: now))", "Deferred until \(TaskSnoozePreset.formatSnoozeLabel(untilMs: until, now: now))"))
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            } else if let resolvedAt = task.resolvedAt {
                                Text(WorksDateFormatting.formatCompactRunTime(resolvedAt, now: now))
                                    .font(.system(size: 11.5).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }
                    Spacer(minLength: 0)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if let reason = task.decisionReason, !reason.isEmpty {
                Text(L("原因：\(reason)", "Reason: \(reason)"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .padding(.leading, 20)
            }

            if let dupTarget {
                Text(L("重复原需求：\(dupTarget.title)", "Duplicate of: \(dupTarget.title)"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                    .padding(.leading, 20)
            }

            if editable {
                HStack {
                    LiquidGlassCapsuleButton(
                        title: task.isTaskSnoozed(now: now) ? L("立即唤回", "Unsnooze") : L("重新打开", "Reopen"),
                        systemImage: "arrow.uturn.backward",
                        size: .xs
                    ) {
                        if task.isTaskSnoozed(now: now) {
                            works.applyWorkflowWithUndo(task, action: "unsnooze")
                        } else {
                            works.reopenTask(task)
                        }
                    }
                    Spacer()
                }
                .padding(.leading, 20)
            }
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 12)
    }
}

// MARK: - Create Project Sheet (Unified with Agent Scope via RemoteDirectoryPickerView)

struct CreateProjectSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    var onCreated: ((WorksProject) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var name = ""
    @State private var selectedProjectId: String? = nil
    @State private var selectedProjectName: String? = nil
    @State private var selectedRoots: [PeerRootInput] = []
    @State private var primaryRootId: String = "root"
    @State private var showingDirPicker = false
    @State private var isSaving = false
    @State private var error: String?

    private var canSubmit: Bool {
        !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty && !selectedRoots.isEmpty && !isSaving
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    VStack(alignment: .leading, spacing: 6) {
                        Text(L("项目名称", "Project Name"))
                            .font(.system(size: 13, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        TextField(L("例如：Lever iOS", "e.g. Lever iOS"), text: $name)
                            .font(.system(size: 15))
                            .padding(.horizontal, 12)
                            .frame(height: 42)
                            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                            .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        HStack {
                            Text(L("工作区目录 Scope（与 Agent 共享）", "Workspace Scope (Shared with Agents)"))
                                .font(.system(size: 13, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            LiquidGlassCapsuleButton(title: L("选择目录…", "Pick Folder…"), systemImage: "folder", size: .xs) {
                                showingDirPicker = true
                            }
                        }

                        if selectedRoots.isEmpty {
                            Button {
                                showingDirPicker = true
                            } label: {
                                HStack(spacing: 8) {
                                    Image(systemName: "folder.badge.plus")
                                        .font(.system(size: 15))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                    Text(L("选择宿主机上的工作区目录", "Choose a workspace directory on your Host"))
                                        .font(.system(size: 13.5))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                    Spacer()
                                    Image(systemName: "chevron.right")
                                        .font(.system(size: 11, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(13)
                                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                                .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                            }
                            .buttonStyle(.plain)
                        } else {
                            VStack(spacing: 0) {
                                ForEach(Array(selectedRoots.enumerated()), id: \.element.id) { idx, root in
                                    HStack(spacing: 8) {
                                        Image(systemName: "folder.fill")
                                            .font(.system(size: 13))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                        Text(root.path ?? root.displayLabel)
                                            .font(.system(size: 12.5, design: .monospaced))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                            .truncationMode(.middle)
                                        Spacer()
                                    }
                                    .padding(.horizontal, 12)
                                    .padding(.vertical, 10)
                                    if idx < selectedRoots.count - 1 {
                                        Divider().overlay(LeverTheme.hairline)
                                    }
                                }
                            }
                            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                            .overlay(RoundedRectangle(cornerRadius: 12, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }

                        Text(L("创建后自动内置固定「需求列表」与默认「看板」，并同步至宿主机 projects，在创建或编辑 Agent 时可直接复用同一工作区 Scope。", "Creates pinned Requirements & default Board views and syncs with Host projects so Agents can share the exact same workspace Scope."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .fixedSize(horizontal: false, vertical: true)
                    }

                    if let error, !error.isEmpty {
                        Text(error)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }

                    LiquidGlassProminentButton(
                        title: L("创建项目", "Create Project"),
                        systemImage: "folder.badge.plus",
                        size: .md,
                        isLoading: isSaving,
                        fullWidth: true
                    ) {
                        submit()
                    }
                    .disabled(!canSubmit)
                    .opacity(canSubmit ? 1 : 0.45)
                }
                .padding(16)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("新建项目", "New Project"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                }
            }
            .sheet(isPresented: $showingDirPicker) {
                RemoteDirectoryPickerView(
                    store: works.store,
                    deviceId: deviceId,
                    selectedProjectId: $selectedProjectId,
                    selectedProjectName: $selectedProjectName,
                    selectedRoots: $selectedRoots,
                    primaryRootId: $primaryRootId
                )
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func submit() {
        guard canSubmit else { return }
        let paths = selectedRoots.compactMap(\.path)
        isSaving = true
        error = nil
        Task {
            defer { isSaving = false }
            do {
                let created = try await works.createProject(deviceId: deviceId, name: name, rootPaths: paths)
                works.store.showBanner(L("已创建项目「\(created.name)」", "Created project \"\(created.name)\""))
                onCreated?(created)
                dismiss()
            } catch {
                self.error = error.localizedDescription
            }
        }
    }
}

// MARK: - Create Project Sub-Item Sheet (Project Note / Custom Board / Custom List)

struct CreateProjectSubItemSheet: View {
    enum Kind: String, CaseIterable, Identifiable {
        case note
        case board
        case list
        var id: String { rawValue }
        var title: String {
            switch self {
            case .note: L("项目笔记", "Note")
            case .board: L("自定义看板", "Board")
            case .list: L("自定义列表", "List")
            }
        }
    }

    @Bindable var works: WorksStore
    let deviceId: String
    let projectId: String?
    let projectName: String
    let onCreatedNote: (TaskNote) -> Void
    let onCreatedView: (TaskView) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var kind: Kind = .note
    @State private var title = ""

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 14) {
                LiquidGlassSegmentedBar(
                    items: Kind.allCases.map { SegmentedOptionItem(value: $0, title: $0.title) },
                    selection: $kind
                )

                TextField(
                    kind == .note
                        ? L("例如：发布前检查清单 RFC", "e.g. Release Checklist RFC")
                        : (kind == .board ? L("例如：本周冲刺看板", "e.g. Weekly Sprint Board") : L("例如：高优需求列表", "e.g. High Priority List")),
                    text: $title
                )
                .font(.system(size: 15))
                .padding(.horizontal, 12)
                .frame(height: 42)
                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))

                Text(
                    kind == .note
                        ? L("创建后作为专属笔记归属「\(projectName)」，随时可「移至自由笔记」。", "Attached to \"\(projectName)\"; can be moved to Free Notes anytime.")
                        : L("创建后立即出现在「\(projectName)」的子项树与视图切换菜单中。", "Appears immediately under \"\(projectName)\" and in its view switcher.")
                )
                .font(.system(size: 12))
                .foregroundStyle(LeverTheme.inkSecondary)

                LiquidGlassProminentButton(
                    title: L("创建并打开", "Create & Open"),
                    systemImage: "plus",
                    size: .md,
                    fullWidth: true
                ) {
                    submit()
                }

                Spacer()
            }
            .padding(16)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("在「\(projectName)」下新建", "New in \"\(projectName)\""))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                }
            }
        }
        .presentationDetents([.height(310), .medium])
        .presentationDragIndicator(.visible)
    }

    private func submit() {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if kind == .note {
            let finalTitle = trimmed.isEmpty ? L("未命名项目笔记", "Untitled Project Note") : trimmed
            let created = works.createNote(deviceId, title: finalTitle, project: projectName)
            dismiss()
            onCreatedNote(created)
        } else {
            let finalTitle = trimmed.isEmpty
                ? (kind == .board ? L("自定义看板", "Custom Board") : L("自定义列表", "Custom List"))
                : trimmed
            let view = TaskView(
                id: UUID().uuidString.lowercased(),
                name: finalTitle,
                projectId: projectId,
                display: kind == .board ? "board" : "list",
                group: "status",
                sort: "deadline",
                filters: TaskViewFilters(project: projectName.isEmpty ? nil : [projectName]),
                quickFilter: nil,
                revision: 0
            )
            works.saveView(deviceId, view)
            dismiss()
            onCreatedView(view)
        }
    }
}

// MARK: - Reusable Decision Audit Sheets (Cancel with Reason & Mark Duplicate)

struct TaskCancelSheet: View {
    let taskTitle: String
    let onConfirm: (String?) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var reason = ""

    private var quickReasons: [String] {
        [
            L("方案已变更，不再需要", "Plan changed, no longer needed"),
            L("收益偏低，暂不投入", "Low ROI, deferring indefinitely"),
            L("已由其他能力覆盖", "Already covered elsewhere"),
        ]
    }

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 12) {
                Text(taskTitle)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(2)

                Text(L("取消后会留痕在「全局回顾 · 已取消」，可随时重开。原因选填：", "Logged under Review → Cancelled and can be reopened anytime. Reason is optional:"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)

                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        ForEach(quickReasons, id: \.self) { chip in
                            Button {
                                Haptics.light()
                                reason = chip
                            } label: {
                                Text(chip)
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 10)
                                    .frame(height: 27)
                                    .background(LeverTheme.surfaceInset, in: Capsule())
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                TextField(L("可选：记录不做的原因…", "Optional reason…"), text: $reason, axis: .vertical)
                    .lineLimit(3...5)
                    .font(.system(size: 14))
                    .padding(10)
                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 11, style: .continuous).strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))

                LiquidGlassProminentButton(
                    title: L("确认取消", "Confirm Cancel"),
                    systemImage: "nosign",
                    size: .md,
                    tint: LeverTheme.unreadRed,
                    foreground: .white,
                    fullWidth: true
                ) {
                    onConfirm(reason.trimmingCharacters(in: .whitespacesAndNewlines))
                    dismiss()
                }

                Spacer()
            }
            .padding(16)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("取消此需求", "Cancel Work Item"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("返回", "Back")) { dismiss() }
                }
            }
        }
        .presentationDetents([.height(340), .medium])
        .presentationDragIndicator(.visible)
    }
}

struct TaskDuplicateSheet: View {
    @Bindable var works: WorksStore
    let task: BoardTask
    let onSelectTarget: (String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private var candidates: [BoardTask] {
        let q = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let all = works.boardTasks(task.deviceId).filter { other in
            other.taskId != task.taskId && !other.isDecisionClosed && other.status != .closed
        }
        let filtered = q.isEmpty ? all : all.filter {
            $0.title.lowercased().contains(q) || $0.project.lowercased().contains(q)
        }
        return filtered.sorted { lhs, rhs in
            let lSame = !task.project.isEmpty && lhs.project.caseInsensitiveCompare(task.project) == .orderedSame
            let rSame = !task.project.isEmpty && rhs.project.caseInsensitiveCompare(task.project) == .orderedSame
            if lSame != rSame { return lSame }
            return lhs.updatedAt > rhs.updatedAt
        }
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 10) {
                LiquidGlassSearchField(placeholder: L("搜索已有需求…", "Search existing work items…"), text: $query)
                    .padding(.horizontal, 16)
                    .padding(.top, 8)

                ScrollView {
                    LazyVStack(spacing: 0) {
                        if candidates.isEmpty {
                            Text(L("没有可关联的已有需求", "No matching work items"))
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.vertical, 32)
                        } else {
                            ForEach(Array(candidates.prefix(20).enumerated()), id: \.element.id) { idx, cand in
                                Button {
                                    Haptics.light()
                                    onSelectTarget(cand.taskId)
                                    dismiss()
                                } label: {
                                    HStack(spacing: 10) {
                                        TaskStatusDot(status: cand.status)
                                        VStack(alignment: .leading, spacing: 2) {
                                            Text(cand.title)
                                                .font(.system(size: 14, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                .lineLimit(2)
                                                .multilineTextAlignment(.leading)
                                            if !cand.project.isEmpty {
                                                Text(cand.project)
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }
                                        }
                                        Spacer()
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                    .padding(.horizontal, 13)
                                    .padding(.vertical, 11)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)

                                if idx < min(candidates.count, 20) - 1 {
                                    Rectangle()
                                        .fill(LeverTheme.hairline)
                                        .frame(height: 0.5)
                                        .padding(.leading, 34)
                                }
                            }
                        }
                    }
                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                    .padding(.horizontal, 16)
                    .padding(.bottom, 24)
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("标记为重复需求", "Mark as Duplicate"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}

// MARK: - Move Note Between Free Notes and Projects

struct MoveNoteToProjectSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let noteId: String
    let noteTitle: String
    let currentProject: String

    @Environment(\.dismiss) private var dismiss

    var body: some View {
        let projectNames = works.existingProjects(on: deviceId)
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    Text(L("选择「\(noteTitle)」的归属（内容与反链完全保留）：", "Choose destination for \"\(noteTitle)\" (content and backlinks are preserved):"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    VStack(spacing: 0) {
                        Button {
                            Haptics.light()
                            dismiss()
                            Task { await works.setNoteProject(deviceId, noteId: noteId, project: "") }
                        } label: {
                            HStack {
                                Label(L("自由笔记（不归属项目）", "Free Notes (No Project)"), systemImage: "doc.text")
                                    .font(.system(size: 14, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer()
                                if currentProject.isEmpty {
                                    Image(systemName: "checkmark")
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                }
                            }
                            .padding(.horizontal, 13)
                            .padding(.vertical, 12)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        ForEach(projectNames, id: \.self) { projName in
                            Divider().overlay(LeverTheme.hairline)
                            let matched = works.project(on: deviceId, named: projName)
                            Button {
                                Haptics.light()
                                dismiss()
                                Task { await works.setNoteProject(deviceId, noteId: noteId, project: projName) }
                            } label: {
                                HStack(spacing: 8) {
                                    RoundedRectangle(cornerRadius: 3, style: .continuous)
                                        .fill(ProjectAccentPalette.color(for: matched?.id, name: projName))
                                        .frame(width: 8, height: 8)
                                    Text(projName)
                                        .font(.system(size: 14, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Spacer()
                                    if currentProject.caseInsensitiveCompare(projName) == .orderedSame {
                                        Image(systemName: "checkmark")
                                            .font(.system(size: 12.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                    }
                                }
                                .padding(.horizontal, 13)
                                .padding(.vertical, 12)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                        }
                    }
                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                }
                .padding(16)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("笔记归属", "Move Note"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}

// MARK: - Native Project Pin & Reorder Sheet (Synced Across Devices)

struct WorksProjectReorderSheet: View {
    @Bindable var works: WorksStore
    let scopedDevices: [String]
    var initialDeviceId: String? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var selectedDeviceId: String = ""

    private var candidateDevices: [String] {
        let withProjects = scopedDevices.filter { !works.projects(on: $0).isEmpty }
        return withProjects.isEmpty ? scopedDevices : withProjects
    }

    private var activeDeviceId: String {
        if candidateDevices.contains(selectedDeviceId) {
            return selectedDeviceId
        }
        if let initialDeviceId, candidateDevices.contains(initialDeviceId) {
            return initialDeviceId
        }
        return candidateDevices.first ?? ""
    }

    private var allProjects: [WorksProject] {
        guard !activeDeviceId.isEmpty else { return [] }
        return works.projects(on: activeDeviceId)
    }

    private var pinnedProjects: [WorksProject] {
        allProjects.filter { works.isProjectPinned(activeDeviceId, projectId: $0.id) }
    }

    private var unpinnedProjects: [WorksProject] {
        allProjects.filter { !works.isProjectPinned(activeDeviceId, projectId: $0.id) }
    }

    private var hasCustomOrder: Bool {
        !activeDeviceId.isEmpty && works.hasCustomProjectOrder(for: [activeDeviceId])
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                VStack(spacing: 8) {
                    if candidateDevices.count > 1 {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 7) {
                                ForEach(candidateDevices, id: \.self) { devId in
                                    let selected = devId == activeDeviceId
                                    let name = works.device(devId)?.name ?? devId
                                    Button {
                                        Haptics.light()
                                        selectedDeviceId = devId
                                    } label: {
                                        Text(name)
                                            .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                                            .foregroundStyle(selected ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                            .padding(.horizontal, 11)
                                            .frame(height: 28)
                                            .background(
                                                Capsule()
                                                    .fill(selected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                                            )
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(.horizontal, 16)
                        }
                    }

                    HStack(spacing: 6) {
                        Image(systemName: "line.3.horizontal")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("点按图钉可置顶或取消置顶，拖动右侧手柄调整顺序并跨端同步", "Tap pin to pin/unpin. Drag handles to reorder and sync across devices."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 16)
                }
                .padding(.vertical, 10)
                .background(LeverTheme.surface)
                .overlay(alignment: .bottom) {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if allProjects.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "folder")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("暂无可排序的项目", "No projects to reorder"))
                            .font(.system(size: 14.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    List {
                        if !pinnedProjects.isEmpty {
                            Section {
                                ForEach(pinnedProjects) { project in
                                    projectReorderRow(project, isPinned: true)
                                }
                                .onMove { from, to in
                                    Haptics.light()
                                    works.reorderPinnedProjects(
                                        activeDeviceId,
                                        visibleIds: pinnedProjects.map(\.id),
                                        fromOffsets: from,
                                        toOffset: to
                                    )
                                }
                            } header: {
                                Text(L("已置顶", "Pinned"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }

                        if !unpinnedProjects.isEmpty {
                            Section {
                                ForEach(unpinnedProjects) { project in
                                    projectReorderRow(project, isPinned: false)
                                }
                                .onMove { from, to in
                                    Haptics.light()
                                    works.reorderUnpinnedProjects(
                                        activeDeviceId,
                                        visibleIds: unpinnedProjects.map(\.id),
                                        fromOffsets: from,
                                        toOffset: to
                                    )
                                }
                            } header: {
                                Text(pinnedProjects.isEmpty ? L("全部项目", "All Projects") : L("其他项目", "Other Projects"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                    .scrollContentBackground(.hidden)
                    .background(LeverTheme.canvas)
                    .environment(\.editMode, .constant(.active))
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(L("项目置顶与排序", "Pin & Reorder Projects"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button(L("恢复默认", "Reset")) {
                        works.resetProjectOrder(for: [activeDeviceId])
                    }
                    .font(.system(size: 14.5))
                    .foregroundStyle(hasCustomOrder ? LeverTheme.inkSecondary : LeverTheme.inkTertiary)
                    .disabled(!hasCustomOrder)
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        Haptics.light()
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                }
            }
        }
        .onAppear {
            if selectedDeviceId.isEmpty {
                selectedDeviceId = initialDeviceId ?? candidateDevices.first ?? ""
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func projectReorderRow(_ project: WorksProject, isPinned: Bool) -> some View {
        let accent = ProjectAccentPalette.color(for: project.id, name: project.name)
        return HStack(spacing: 10) {
            Button {
                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                    works.togglePinProject(activeDeviceId, projectId: project.id)
                }
            } label: {
                Image(systemName: isPinned ? "pin.fill" : "pin")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(isPinned ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                    .frame(width: 28, height: 28)
                    .background(LeverTheme.surfaceInset, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(isPinned ? L("取消置顶 \(project.name)", "Unpin \(project.name)") : L("置顶 \(project.name)", "Pin \(project.name)"))

            RoundedRectangle(cornerRadius: 3, style: .continuous)
                .fill(accent)
                .frame(width: 8, height: 8)

            VStack(alignment: .leading, spacing: 2) {
                Text(project.name)
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                if let scope = project.compactScopeDisplay {
                    Text(scope)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
            }

            Spacer(minLength: 4)
        }
        .padding(.vertical, 3)
        .deleteDisabled(true)
        .listRowBackground(LeverTheme.surface)
        .listRowSeparatorTint(LeverTheme.hairline)
    }
}

// MARK: - Native Note Pin & Reorder Sheet (Synced Across Devices)

struct WorksNoteReorderSheet: View {
    @Bindable var works: WorksStore
    let scopedDevices: [String]
    var initialDeviceId: String? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var selectedDeviceId: String = ""

    private var candidateDevices: [String] {
        let withNotes = scopedDevices.filter { dev in
            (works.works[dev]?.notes ?? []).contains { $0.state == "active" }
        }
        return withNotes.isEmpty ? scopedDevices : withNotes
    }

    private var activeDeviceId: String {
        if candidateDevices.contains(selectedDeviceId) {
            return selectedDeviceId
        }
        if let initialDeviceId, candidateDevices.contains(initialDeviceId) {
            return initialDeviceId
        }
        return candidateDevices.first ?? ""
    }

    private var activeNotes: [TaskNoteSummary] {
        guard !activeDeviceId.isEmpty else { return [] }
        let org = works.organization(for: activeDeviceId)
        let pinned = org.effectivePinnedNoteIds
        let order = org.effectiveNoteOrder
        return (works.works[activeDeviceId]?.notes ?? [])
            .filter { $0.state == "active" }
            .sorted { lhs, rhs in
                let lPin = pinned.firstIndex(of: lhs.id)
                let rPin = pinned.firstIndex(of: rhs.id)
                if lPin != nil || rPin != nil {
                    if let lp = lPin, let rp = rPin { return lp < rp }
                    return lPin != nil
                }
                let lOrd = order.firstIndex(of: lhs.id)
                let rOrd = order.firstIndex(of: rhs.id)
                if lOrd != nil || rOrd != nil {
                    if let lo = lOrd, let ro = rOrd { return lo < ro }
                    return lOrd != nil
                }
                return works.noteUpdatedAt(activeDeviceId, lhs) > works.noteUpdatedAt(activeDeviceId, rhs)
            }
    }

    private var pinnedNotes: [TaskNoteSummary] {
        activeNotes.filter { works.isNotePinned(activeDeviceId, noteId: $0.id) }
    }

    private var unpinnedNotes: [TaskNoteSummary] {
        activeNotes.filter { !works.isNotePinned(activeDeviceId, noteId: $0.id) }
    }

    private var hasCustomOrder: Bool {
        !activeDeviceId.isEmpty && works.hasCustomNoteOrder(for: [activeDeviceId])
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                VStack(spacing: 8) {
                    if candidateDevices.count > 1 {
                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 7) {
                                ForEach(candidateDevices, id: \.self) { devId in
                                    let selected = devId == activeDeviceId
                                    let name = works.device(devId)?.name ?? devId
                                    Button {
                                        Haptics.light()
                                        selectedDeviceId = devId
                                    } label: {
                                        Text(name)
                                            .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                                            .foregroundStyle(selected ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                            .padding(.horizontal, 11)
                                            .frame(height: 28)
                                            .background(
                                                Capsule()
                                                    .fill(selected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                                            )
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                            .padding(.horizontal, 16)
                        }
                    }

                    HStack(spacing: 6) {
                        Image(systemName: "line.3.horizontal")
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("点按图钉可置顶或取消置顶，拖动右侧手柄调整顺序并跨端同步", "Tap pin to pin/unpin. Drag handles to reorder and sync across devices."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 16)
                }
                .padding(.vertical, 10)
                .background(LeverTheme.surface)
                .overlay(alignment: .bottom) {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if activeNotes.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "doc.text")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("暂无可排序的笔记", "No notes to reorder"))
                            .font(.system(size: 14.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    List {
                        if !pinnedNotes.isEmpty {
                            Section {
                                ForEach(pinnedNotes) { note in
                                    noteReorderRow(note, isPinned: true)
                                }
                                .onMove { from, to in
                                    Haptics.light()
                                    works.reorderPinnedNotes(
                                        activeDeviceId,
                                        visibleIds: pinnedNotes.map(\.id),
                                        fromOffsets: from,
                                        toOffset: to
                                    )
                                }
                            } header: {
                                Text(L("已置顶", "Pinned"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }

                        if !unpinnedNotes.isEmpty {
                            Section {
                                ForEach(unpinnedNotes) { note in
                                    noteReorderRow(note, isPinned: false)
                                }
                                .onMove { from, to in
                                    Haptics.light()
                                    works.reorderUnpinnedNotes(
                                        activeDeviceId,
                                        visibleIds: unpinnedNotes.map(\.id),
                                        fromOffsets: from,
                                        toOffset: to
                                    )
                                }
                            } header: {
                                Text(pinnedNotes.isEmpty ? L("全部笔记", "All Notes") : L("其他笔记", "Other Notes"))
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                    .scrollContentBackground(.hidden)
                    .background(LeverTheme.canvas)
                    .environment(\.editMode, .constant(.active))
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(L("笔记置顶与排序", "Pin & Reorder Notes"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button(L("恢复默认", "Reset")) {
                        works.resetNoteOrder(for: [activeDeviceId])
                    }
                    .font(.system(size: 14.5))
                    .foregroundStyle(hasCustomOrder ? LeverTheme.inkSecondary : LeverTheme.inkTertiary)
                    .disabled(!hasCustomOrder)
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        Haptics.light()
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                }
            }
        }
        .onAppear {
            if selectedDeviceId.isEmpty {
                selectedDeviceId = initialDeviceId ?? candidateDevices.first ?? ""
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    private func noteReorderRow(_ note: TaskNoteSummary, isPinned: Bool) -> some View {
        let key = WorksStore.key(activeDeviceId, note.id)
        let rawTitle = (works.drafts[key]?.title ?? note.title).trimmedFast
        let shownTitle = rawTitle.isEmpty ? L("未命名笔记", "Untitled Note") : rawTitle
        let proj = (works.drafts[key]?.project ?? note.project)?.trimmedFast ?? ""
        let isBookmark = works.isBookmarkNote(activeDeviceId, noteId: note.id)
        let subtitle: String = {
            if isBookmark && !proj.isEmpty { return L("默认收藏 · \(proj)", "Default Bookmark · \(proj)") }
            if isBookmark { return L("默认收藏", "Default Bookmark") }
            return proj.isEmpty ? L("自由笔记", "Free Note") : proj
        }()

        return HStack(spacing: 10) {
            Button {
                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                    works.togglePinNote(activeDeviceId, noteId: note.id)
                }
            } label: {
                Image(systemName: isPinned ? "pin.fill" : "pin")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(isPinned ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                    .frame(width: 28, height: 28)
                    .background(LeverTheme.surfaceInset, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(isPinned ? L("取消置顶 \(shownTitle)", "Unpin \(shownTitle)") : L("置顶 \(shownTitle)", "Pin \(shownTitle)"))

            VStack(alignment: .leading, spacing: 2) {
                Text(shownTitle)
                    .font(.system(size: 15, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                Text(subtitle)
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
            }

            Spacer(minLength: 4)
        }
        .padding(.vertical, 3)
        .deleteDisabled(true)
        .listRowBackground(LeverTheme.surface)
        .listRowSeparatorTint(LeverTheme.hairline)
    }
}
