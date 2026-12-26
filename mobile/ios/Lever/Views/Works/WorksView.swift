import SwiftUI

private enum WorksSection: String, CaseIterable, Identifiable {
    case overview
    case projects
    case notes
    var id: String { rawValue }
}

private enum WorksOverviewMode: String, CaseIterable, Identifiable {
    case dashboard
    case review
    case all
    var id: String { rawValue }
}

private struct ProjectDisplayGroup: Identifiable {
    let deviceId: String
    let projectId: String?
    let name: String
    let scopeDisplay: String?
    let linkedAgentIds: [String]
    let tasks: [BoardTask]
    let notes: [TaskNoteSummary]
    let customViews: [TaskView]
    let isUnassigned: Bool

    var id: String { "\(deviceId)|\(projectId ?? "__legacy__:\(name)")" }
    var activeCount: Int { tasks.filter(\.isActiveWork).count }
    var openCount: Int { tasks.filter { $0.status != .done && $0.status != .closed }.count }
    var latestActivityScore: String {
        tasks.map(\.updatedAt).max() ?? ""
    }
}

private struct CreatingProjectDevice: Identifiable {
    let deviceId: String
    var id: String { deviceId }
}

private struct CreatingSubItemTarget: Identifiable {
    let deviceId: String
    let projectId: String?
    let projectName: String
    var id: String { "\(deviceId)|\(projectId ?? projectName)" }
}

private struct SnoozeTarget: Identifiable {
    let id = UUID()
    let title: String
    let currentSnoozedUntil: Int64?
    let tasks: [BoardTask]
    let onApplied: (() -> Void)?
}

private struct BulkArchiveConfirmation: Identifiable {
    let id = UUID()
    let title: String
    let message: String
    let targets: [BoardTask]
    let onApplied: (() -> Void)?
}

struct SelectedTaskView: Hashable, Identifiable {
    let deviceId: String
    let viewId: String
    var id: String { "\(deviceId)|\(viewId)" }
}

private struct EditingTaskView: Identifiable {
    let deviceId: String
    let view: TaskView?
    var id: String { view?.id ?? "new:\(deviceId)" }
}

/// Works across every paired device: Overview-first (In-Progress + Recent Projects + Recent Notes + Global Review),
/// Scope-linked Projects tree, and independent Free Notes.
struct WorksView: View {
    @Bindable var works: WorksStore
    var searchPresentation: SearchPresentationState
    let onOpenNote: (NoteRoute) -> Void
    var onOpenProject: ((ProjectRoute) -> Void)? = nil
    var onOpenPending: ((MasterAttentionFilter) -> Void)? = nil

    @State private var chromeState = WorkbenchTabChromeState(initial: WorksSection.overview)
    @State private var overviewMode: WorksOverviewMode = .dashboard
    @State private var collapsedProjectIds: Set<String> = []
    @State private var creatingProjectTarget: CreatingProjectDevice?
    @State private var creatingSubItemTarget: CreatingSubItemTarget?
    @State private var cancelTargetTask: BoardTask?
    @State private var tabStripHeight: CGFloat = 40
    @State private var notesSwipeCoordinator = SwipeRowCoordinator()
    @State private var isSelectingBoard = false
    @State private var selectedBoardIds: Set<String> = []
    @State private var snoozeTarget: SnoozeTarget?
    @State private var bulkArchiveConfirm: BulkArchiveConfirmation?
    @State private var nowTick = Date()
    @State private var showSnoozed = false

    @State private var selected: BoardTask?
    @State private var dispatchingTask: BoardTask?
    @State private var editingItem: EditingWorkItem?
    @State private var editingView: EditingTaskView?
    @State private var showingManage = false
    @State private var showingAccessGuide = false
    @State private var showingProjectReorder = false
    @State private var projectReorderInitialDevice: String? = nil
    @State private var showingNoteReorder = false
    @State private var noteReorderInitialDevice: String? = nil

    // Board view / grouping / sorting / quick filters
    @State private var activeView: SelectedTaskView?
    @State private var boardGroup = "status"
    @State private var boardSort = "deadline"
    @State private var dueFilter = ""
    @State private var agentFilterId: String? = nil
    @State private var showDone = false
    @State private var collapsedGroups: Set<String> = []

    private var devices: [DeviceInfo] { works.devices }
    private var deviceFilter: String? {
        guard let stored = works.store.worksDeviceFilter,
              devices.contains(where: { $0.id == stored }) else {
            return nil
        }
        return stored
    }
    private var deviceFilterBinding: Binding<String?> {
        Binding(
            get: { deviceFilter },
            set: { works.store.worksDeviceFilter = $0 }
        )
    }
    private var scopedDevices: [String] { deviceFilter.map { [$0] } ?? devices.map(\.id) }
    private var writableDevices: [DeviceInfo] { devices.filter { works.canEditWorks($0.id) } }
    private var primaryWritableDevice: String? {
        if let deviceFilter, works.canEditWorks(deviceFilter) { return deviceFilter }
        return writableDevices.first?.id
    }

    private var savedViews: [(device: String, view: TaskView)] {
        scopedDevices.flatMap { dev in (works.works[dev]?.views ?? []).map { (dev, $0) } }
    }

    private var resolvedTaskView: (device: String, view: TaskView)? {
        guard let activeView,
              let view = works.works[activeView.deviceId]?.views.first(where: { $0.id == activeView.viewId }) else { return nil }
        return (activeView.deviceId, view)
    }

    private var effectiveGroup: String { resolvedTaskView?.view.group ?? boardGroup }
    private var effectiveSort: String { resolvedTaskView?.view.sort ?? boardSort }

    private var scopedTasks: [BoardTask] {
        scopedDevices.flatMap(works.boardTasks)
    }

    private var hasSourceWarning: Bool {
        scopedDevices.contains { dev in
            (works.works[dev]?.sources ?? []).contains { $0.error?.isEmpty == false }
        }
    }

    private var queueMetrics: [AgentQueueMetric] {
        works.agentQueueMetrics(for: scopedDevices)
    }

    private var singleNoteTargetDeviceId: String? {
        let targets = (deviceFilter.flatMap(works.device).map { [$0] } ?? writableDevices).filter { works.canEditNotes($0.id) }
        return targets.count == 1 ? targets.first?.id : nil
    }

    private func filteredBoardTasks(from tasks: [BoardTask], now: Date) -> [BoardTask] {
        let list: [BoardTask]
        if let resolved = resolvedTaskView {
            list = tasks.filter { task in
                guard task.deviceId == resolved.device else { return false }
                guard matches(task, filters: resolved.view.filters) else { return false }
                if let agentFilterId, task.agentId != agentFilterId { return false }
                let hasReq = works.hasPendingRequest(deviceId: task.deviceId, execution: task.execution)
                if task.isHiddenFromDefaultBoard(
                    now: now,
                    explicitStatuses: resolved.view.filters.status,
                    hasPendingRequest: hasReq
                ) {
                    return false
                }
                return true
            }
        } else {
            list = tasks.filter { task in
                if !showDone && (task.status == .done || task.status == .closed) { return false }
                if !dueFilter.isEmpty && !matchesDue(task, due: [dueFilter]) { return false }
                if let agentFilterId, task.agentId != agentFilterId { return false }
                let hasReq = works.hasPendingRequest(deviceId: task.deviceId, execution: task.execution)
                if task.isHiddenFromDefaultBoard(
                    now: now,
                    explicitStatuses: nil,
                    hasPendingRequest: hasReq
                ) {
                    return false
                }
                return true
            }
        }
        return sortTasks(list, by: effectiveSort)
    }

    var body: some View {
        let now = nowTick
        let allTasks = scopedTasks
        let pendingWorksCount = MasterAttentionProjector.project(
            store: works.store,
            works: works,
            includedDeviceIds: deviceFilter.map { Set([$0]) },
            dismissedIds: works.store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: works.store.masterSnoozedAutomations,
            now: now
        ).worksCount
        let snoozedItems = works.sortedSnoozedTasks(allTasks, now: now)
        let boardTasksList = filteredBoardTasks(from: allTasks, now: now)
        let consumingCount = allTasks.filter { $0.status == .running }.count
        let tabItems: [SegmentedOptionItem<WorksSection>] = [
            SegmentedOptionItem(
                value: WorksSection.overview,
                title: L("总览", "Overview"),
                badge: consumingCount,
                badgeTone: .running
            ),
            SegmentedOptionItem(
                value: WorksSection.projects,
                title: L("项目", "Projects")
            ),
            SegmentedOptionItem(
                value: WorksSection.notes,
                title: L("笔记", "Notes")
            ),
        ]
        let projectGroups = buildProjectGroups(from: allTasks)

        ZStack(alignment: .top) {
            HorizontalTabPager(chromeState: chromeState) {
                overviewScrollView(
                    allTasks: allTasks,
                    boardTasks: boardTasksList,
                    snoozedTasks: snoozedItems,
                    projectGroups: projectGroups,
                    pendingWorksCount: pendingWorksCount,
                    now: now
                )
                    .containerRelativeFrame(.horizontal)
                    .id(WorksSection.overview)

                projectsScrollView(
                    projectGroups: projectGroups,
                    now: now
                )
                    .containerRelativeFrame(.horizontal)
                    .id(WorksSection.projects)

                NotesListView(
                    works: works,
                    devices: scopedDevices,
                    topContentPadding: tabStripHeight,
                    shouldWarmEditor: false,
                    onScrollYChange: { chromeState.updateScrollY($0, for: .notes) },
                    externalSwipeCoordinator: notesSwipeCoordinator,
                    open: onOpenNote,
                    onCreateNote: createNoteAction
                )
                .containerRelativeFrame(.horizontal)
                .id(WorksSection.notes)
            }

            WorkbenchFloatingTabStrip(chromeState: chromeState) { measured in
                tabStripHeight = measured
            } content: {
                WorksFloatingTabBar(
                    chromeState: chromeState,
                    items: tabItems
                )
            }
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            WorksTopRowHeader(
                chromeState: chromeState,
                tabItems: tabItems,
                devices: devices,
                deviceFilter: deviceFilterBinding,
                pendingSyncCount: works.changes.count,
                consumingCount: consumingCount,
                hasSourceWarning: hasSourceWarning,
                canCreateDirectly: primaryWritableDevice != nil,
                singleNoteDeviceId: singleNoteTargetDeviceId,
                notesSwipeCoordinator: notesSwipeCoordinator,
                pendingCountForDevice: { devId in
                    works.sortedInboxTasks(works.boardTasks(devId)).count
                },
                onDeviceSelect: { nextDevice in
                    if let activeView, let nextDevice, activeView.deviceId != nextDevice {
                        self.activeView = nil
                    }
                    agentFilterId = nil
                },
                onOpenSearch: {
                    searchPresentation.open(initialDeviceId: deviceFilter, origin: .headerButton)
                },
                onShowManage: { showingManage = true },
                onShowAccessGuide: { showingAccessGuide = true },
                onQuickCreateNote: { dev in
                    let note = works.createNote(dev, title: L("未命名笔记", "Untitled Note"))
                    onOpenNote(NoteRoute(deviceId: dev, noteId: note.id))
                },
                createMenuItems: { createMenuItems }
            )
        }
        .modifier(SoftBottomScrollEdgeModifier())
        .sheet(item: $selected) { task in
            TaskDetailView(works: works, task: task) { noteId in
                let deviceId = task.deviceId
                selected = nil
                onOpenNote(NoteRoute(deviceId: deviceId, noteId: noteId))
            }
        }
        .sheet(item: $dispatchingTask) { task in
            DispatchSheet(works: works, task: task)
        }
        .sheet(item: $editingItem) { editing in
            WorkItemEditor(works: works, editing: editing)
        }
        .sheet(item: $editingView) { editing in
            TaskViewEditorSheet(
                works: works,
                deviceId: editing.deviceId,
                existing: editing.view,
                initialGroup: effectiveGroup,
                initialSort: effectiveSort
            ) { saved in
                if let saved {
                    activeView = SelectedTaskView(deviceId: editing.deviceId, viewId: saved.id)
                } else {
                    activeView = nil
                }
            }
        }
        .sheet(isPresented: $showingManage) {
            WorksManageSheet(works: works, initialDevice: deviceFilter)
        }
        .sheet(isPresented: $showingAccessGuide) {
            AdminAccessGuideSheet(store: works.store)
        }
        .sheet(isPresented: $showingProjectReorder) {
            WorksProjectReorderSheet(
                works: works,
                scopedDevices: scopedDevices,
                initialDeviceId: projectReorderInitialDevice
            )
        }
        .sheet(isPresented: $showingNoteReorder) {
            WorksNoteReorderSheet(
                works: works,
                scopedDevices: scopedDevices,
                initialDeviceId: noteReorderInitialDevice
            )
        }
        .sheet(item: $creatingProjectTarget) { target in
            CreateProjectSheet(works: works, deviceId: target.deviceId) { created in
                onOpenProject?(ProjectRoute(
                    deviceId: target.deviceId,
                    projectId: created.id,
                    projectName: created.name,
                    initialSubKind: .list
                ))
            }
        }
        .sheet(item: $creatingSubItemTarget) { target in
            CreateProjectSubItemSheet(
                works: works,
                deviceId: target.deviceId,
                projectId: target.projectId,
                projectName: target.projectName,
                onCreatedNote: { note in
                    onOpenNote(NoteRoute(deviceId: target.deviceId, noteId: note.id))
                },
                onCreatedView: { view in
                    onOpenProject?(ProjectRoute(
                        deviceId: target.deviceId,
                        projectId: target.projectId,
                        projectName: target.projectName,
                        initialSubKind: view.display == "board" ? .customBoard : .customList,
                        initialSubId: view.id
                    ))
                }
            )
        }
        .sheet(item: $cancelTargetTask) { task in
            TaskCancelSheet(taskTitle: task.title) { reason in
                works.cancelTask(task, reason: reason)
            }
        }
        .sheet(item: $snoozeTarget) { target in
            TaskSnoozeSheet(
                title: target.title,
                currentSnoozedUntil: target.currentSnoozedUntil,
                onSnooze: { untilMs in
                    if target.tasks.count == 1, let single = target.tasks.first {
                        works.applyWorkflowWithUndo(single, action: "snooze", snoozedUntil: untilMs)
                    } else {
                        works.applyBatchWorkflowWithUndo(target.tasks, action: "snooze", snoozedUntil: untilMs)
                    }
                    target.onApplied?()
                },
                onUnsnooze: (target.tasks.count == 1 && target.tasks.first?.isTaskSnoozed(now: now) == true) ? {
                    if let single = target.tasks.first {
                        works.applyWorkflowWithUndo(single, action: "unsnooze")
                    }
                    target.onApplied?()
                } : nil
            )
        }
        .confirmationDialog(
            bulkArchiveConfirm?.title ?? "",
            isPresented: Binding(
                get: { bulkArchiveConfirm != nil },
                set: { if !$0 { bulkArchiveConfirm = nil } }
            ),
            titleVisibility: .visible
        ) {
            Button(L("确认归档", "Archive"), role: .destructive) {
                if let confirm = bulkArchiveConfirm {
                    works.applyBatchWorkflowWithUndo(confirm.targets, action: "close")
                    confirm.onApplied?()
                    bulkArchiveConfirm = nil
                }
            }
            Button(L("取消", "Cancel"), role: .cancel) {
                bulkArchiveConfirm = nil
            }
        } message: {
            Text(bulkArchiveConfirm?.message ?? "")
        }
        .background {
            WorksNotesWebViewWarmer(chromeState: chromeState, store: works.store)
        }
        .overlay(alignment: .bottom) {
            VStack(spacing: 8) {
                WorksBoardBatchOverlayGate(
                    chromeState: chromeState,
                    isSelectingBoard: $isSelectingBoard,
                    selectedBoardIds: $selectedBoardIds
                ) {
                    boardBatchBar(boardTasks: boardTasksList)
                }
                noticeBanner
            }
        }
        .task {
            while !Task.isCancelled {
                try? await Task.sleep(for: .seconds(30))
                guard !Task.isCancelled else { break }
                if scopedTasks.contains(where: { ($0.taskSnoozedUntil ?? 0) > 0 }) {
                    nowTick = Date()
                }
            }
        }
        .onChange(of: works.store.pendingWorksTaskRoute, initial: true) { _, pending in
            guard let pending else { return }
            if let match = works.boardTasks(pending.deviceId).first(where: { $0.taskId == pending.taskId }) {
                selected = match
                works.store.pendingWorksTaskRoute = nil
            }
        }
        .onChange(of: works.store.pendingWorksTaskRoute != nil ? works.attentionStateVersion : 0) { _, _ in
            guard let pending = works.store.pendingWorksTaskRoute else { return }
            if let match = works.boardTasks(pending.deviceId).first(where: { $0.taskId == pending.taskId }) {
                selected = match
                works.store.pendingWorksTaskRoute = nil
            }
        }
    }

    private var createNoteAction: (() -> Void)? {
        let targets = (deviceFilter.flatMap(works.device).map { [$0] } ?? writableDevices).filter { works.canEditNotes($0.id) }
        guard let dev = targets.first?.id else { return nil }
        return {
            Haptics.light()
            let note = works.createNote(dev, title: L("未命名笔记", "Untitled Note"))
            onOpenNote(NoteRoute(deviceId: dev, noteId: note.id))
        }
    }

    // MARK: - Create Menu Items

    @ViewBuilder
    private var createMenuItems: some View {
        let targets = deviceFilter.flatMap(works.device).map { [$0] } ?? writableDevices
        if targets.count <= 1, let dev = targets.first?.id {
            Button {
                editingItem = EditingWorkItem(deviceId: dev, item: nil)
            } label: {
                Label(L("新建工作项", "New Task"), systemImage: "checklist")
            }
            if works.isAdmin(dev) && works.isOnline(dev) {
                Button {
                    creatingProjectTarget = CreatingProjectDevice(deviceId: dev)
                } label: {
                    Label(L("新建项目（共享 Scope）", "New Project (Shared Scope)"), systemImage: "folder.badge.plus")
                }
            }
            if works.canEditNotes(dev) {
                Button {
                    let note = works.createNote(dev, title: L("未命名笔记", "Untitled Note"))
                    onOpenNote(NoteRoute(deviceId: dev, noteId: note.id))
                } label: {
                    Label(L("新建自由笔记", "New Free Note"), systemImage: "square.and.pencil")
                }
            }
        } else {
            Menu {
                ForEach(targets) { dev in
                    Button(dev.name) { editingItem = EditingWorkItem(deviceId: dev.id, item: nil) }
                }
            } label: {
                Label(L("新建工作项", "New Task"), systemImage: "checklist")
            }
            let noteTargets = targets.filter { works.canEditNotes($0.id) }
            if !noteTargets.isEmpty {
                Menu {
                    ForEach(noteTargets) { dev in
                        Button(dev.name) {
                            let note = works.createNote(dev.id, title: L("未命名笔记", "Untitled Note"))
                            onOpenNote(NoteRoute(deviceId: dev.id, noteId: note.id))
                        }
                    }
                } label: {
                    Label(L("新建工作笔记", "New Note"), systemImage: "square.and.pencil")
                }
            }
        }
    }

    private func toggleBoardSelection(_ id: String) {
        Haptics.light()
        if selectedBoardIds.contains(id) {
            selectedBoardIds.remove(id)
        } else {
            selectedBoardIds.insert(id)
        }
    }

    private func openSingleSnooze(_ task: BoardTask) {
        snoozeTarget = SnoozeTarget(
            title: task.isTaskSnoozed(now: nowTick) ? L("调整暂缓时间", "Adjust Snooze") : L("暂缓此工作项", "Snooze Task"),
            currentSnoozedUntil: task.taskSnoozedUntil,
            tasks: [task],
            onApplied: nil
        )
    }

    private func requestBulkArchive(
        title: String,
        message: String,
        targets: [BoardTask],
        onApplied: (() -> Void)? = nil
    ) {
        guard !targets.isEmpty else { return }
        if targets.count == 1 {
            works.applyBatchWorkflowWithUndo(targets, action: "close")
            onApplied?()
        } else {
            bulkArchiveConfirm = BulkArchiveConfirmation(
                title: title,
                message: message,
                targets: targets,
                onApplied: onApplied
            )
        }
    }

    private func openTriageInbox() {
        isSelectingBoard = false
        selectedBoardIds.removeAll()
        onOpenPending?(.works)
    }

    @ViewBuilder
    private func boardBatchBar(boardTasks: [BoardTask]) -> some View {
        let selected = boardTasks.filter { selectedBoardIds.contains($0.id) && works.canEditWorks($0.deviceId) }
        let unconfirmedSelected = selected.filter { $0.status == .unconfirmed }
        let snoozableSelected = selected.filter { $0.canSnooze }
        let archivableSelected = selected.filter { $0.status != .closed }
        let restorableSelected = selected.filter { $0.status == .closed }

        if !selected.isEmpty {
            batchActionShelf(count: selected.count) {
                if !unconfirmedSelected.isEmpty {
                    LiquidGlassProminentButton(title: L("收下", "Accept"), systemImage: "checkmark", size: .xs) {
                        works.applyBatchWorkflowWithUndo(unconfirmedSelected, action: "accept")
                        isSelectingBoard = false
                        selectedBoardIds.removeAll()
                    }
                }
                if !snoozableSelected.isEmpty {
                    LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs) {
                        snoozeTarget = SnoozeTarget(
                            title: L("批量暂缓 \(snoozableSelected.count) 项", "Snooze \(snoozableSelected.count) Items"),
                            currentSnoozedUntil: nil,
                            tasks: snoozableSelected,
                            onApplied: {
                                isSelectingBoard = false
                                selectedBoardIds.removeAll()
                            }
                        )
                    }
                }
                if !archivableSelected.isEmpty {
                    LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                        works.applyBatchWorkflowWithUndo(archivableSelected, action: "close")
                        isSelectingBoard = false
                        selectedBoardIds.removeAll()
                    }
                }
                if !restorableSelected.isEmpty {
                    LiquidGlassCapsuleButton(title: L("恢复", "Restore"), systemImage: "arrow.uturn.backward", size: .xs) {
                        works.applyBatchWorkflowWithUndo(restorableSelected, action: "reopen")
                        isSelectingBoard = false
                        selectedBoardIds.removeAll()
                    }
                }
            } onClear: {
                isSelectingBoard = false
                selectedBoardIds.removeAll()
            }
        }
    }

    private func batchActionShelf<Actions: View>(
        count: Int,
        @ViewBuilder actions: @escaping () -> Actions,
        onClear: @escaping () -> Void
    ) -> some View {
        HStack(spacing: 8) {
            Text(L("已选 \(count) 项", "\(count) selected"))
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize()

            Spacer(minLength: 2)

            LiquidGlassGroup(spacing: 6) {
                HStack(spacing: 6) {
                    actions()
                }
            }
            .controlSize(.small)

            Button {
                Haptics.light()
                onClear()
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: 26, height: 26)
                    .background(LeverTheme.surfaceInset, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("取消选择", "Clear selection"))
        }
        .padding(.leading, 14)
        .padding(.trailing, 10)
        .padding(.vertical, 9)
        .background(
            Capsule()
                .fill(LeverTheme.surfaceElevated.opacity(0.97))
                .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75))
                .shadow(color: Color.black.opacity(0.18), radius: 14, x: 0, y: 6)
        )
        .padding(.horizontal, 16)
        .padding(.bottom, 12)
        .transition(.move(edge: .bottom).combined(with: .opacity))
    }

    // MARK: - Section 1: Board (Agent Queue Dock + Saved Views + Grouped Cards)

    private func boardScrollView(
        boardTasks: [BoardTask],
        snoozedTasks: [BoardTask],
        pendingWorksCount: Int,
        now: Date
    ) -> some View {
        let groups = groupedSections(boardTasks, by: effectiveGroup)
        let hasEditableBoardTasks = boardTasks.contains { works.canEditWorks($0.deviceId) }

        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                boardControlsBar(
                    pendingWorksCount: pendingWorksCount,
                    snoozedCount: snoozedTasks.count,
                    hasEditableTasks: hasEditableBoardTasks
                )

                if !queueMetrics.isEmpty {
                    agentQueueDockStrip
                }

                if showSnoozed && !snoozedTasks.isEmpty {
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(spacing: 6) {
                            Image(systemName: "alarm")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text(L("已暂缓", "Snoozed"))
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text("\(snoozedTasks.count)")
                                .font(.system(size: 12, weight: .medium).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Spacer()
                            Button {
                                Haptics.light()
                                withAnimation(.spring(response: 0.25, dampingFraction: 0.88)) {
                                    showSnoozed = false
                                }
                            } label: {
                                Text(L("收起", "Hide"))
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .buttonStyle(.plain)
                        }
                        .padding(.horizontal, 4)

                        LazyVStack(spacing: 0) {
                            ForEach(Array(snoozedTasks.enumerated()), id: \.element.id) { idx, task in
                                BoardTaskRowView(
                                    works: works,
                                    task: task,
                                    now: now,
                                    showDevice: devices.count > 1 && deviceFilter == nil,
                                    isSelecting: false,
                                    isSelected: false,
                                    onOpen: { selected = task },
                                    onDispatch: { dispatchingTask = task },
                                    onSnooze: { openSingleSnooze(task) },
                                    onStartSelect: {}
                                )
                                if idx < snoozedTasks.count - 1 {
                                    Rectangle()
                                        .fill(LeverTheme.hairline)
                                        .frame(height: 0.5)
                                        .padding(.leading, 14)
                                }
                            }
                        }
                        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )
                    }
                    .padding(.horizontal, 16)
                }

                if groups.isEmpty {
                    boardEmptyView(pendingTriageCount: pendingWorksCount)
                        .padding(.top, 40)
                        .padding(.horizontal, 20)
                } else {
                    ForEach(groups, id: \.title) { sec in
                        let isCollapsed = collapsedGroups.contains(sec.title)
                        let editableInGroup = sec.items.filter { works.canEditWorks($0.deviceId) }
                        let groupSelectedCount = editableInGroup.filter { selectedBoardIds.contains($0.id) }.count
                        let groupAllSelected = !editableInGroup.isEmpty && groupSelectedCount == editableInGroup.count
                        VStack(alignment: .leading, spacing: 8) {
                            HStack(spacing: 8) {
                                if isSelectingBoard && !editableInGroup.isEmpty {
                                    Button {
                                        Haptics.light()
                                        if groupAllSelected {
                                            for item in editableInGroup { selectedBoardIds.remove(item.id) }
                                        } else {
                                            for item in editableInGroup { selectedBoardIds.insert(item.id) }
                                        }
                                    } label: {
                                        Image(systemName: groupAllSelected ? "checkmark.circle.fill" : (groupSelectedCount > 0 ? "minus.circle.fill" : "circle"))
                                            .font(.system(size: 16, weight: .medium))
                                            .foregroundStyle(groupSelectedCount > 0 ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    }
                                    .buttonStyle(.plain)
                                    .accessibilityLabel(L("全选 \(sec.title)", "Select all in \(sec.title)"))
                                }

                                Button {
                                    Haptics.light()
                                    withAnimation(.spring(response: 0.26, dampingFraction: 0.88)) {
                                        if isCollapsed {
                                            collapsedGroups.remove(sec.title)
                                        } else {
                                            collapsedGroups.insert(sec.title)
                                        }
                                    }
                                } label: {
                                    HStack(spacing: 6) {
                                        if let st = sec.status {
                                            TaskStatusDot(status: st)
                                                .padding(.top, -5)
                                        }
                                        Text(sec.title)
                                            .font(.system(size: 13.5, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                        Text("\(sec.items.count)")
                                            .font(.system(size: 12, weight: .medium).monospacedDigit())
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                        Spacer()
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                            .rotationEffect(.degrees(isCollapsed ? 0 : 90))
                                    }
                                    .padding(.horizontal, 4)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                            }

                            if !isCollapsed {
                                LazyVStack(spacing: 0) {
                                    ForEach(Array(sec.items.enumerated()), id: \.element.id) { idx, task in
                                        let canSelect = works.canEditWorks(task.deviceId)
                                        BoardTaskRowView(
                                            works: works,
                                            task: task,
                                            now: now,
                                            showDevice: devices.count > 1 && deviceFilter == nil,
                                            isSelecting: isSelectingBoard,
                                            isSelected: selectedBoardIds.contains(task.id),
                                            onOpen: {
                                                if isSelectingBoard {
                                                    guard canSelect else { return }
                                                    toggleBoardSelection(task.id)
                                                } else {
                                                    selected = task
                                                }
                                            },
                                            onDispatch: { dispatchingTask = task },
                                            onSnooze: { openSingleSnooze(task) },
                                            onStartSelect: {
                                                guard canSelect else { return }
                                                isSelectingBoard = true
                                                selectedBoardIds = [task.id]
                                            }
                                        )
                                        if idx < sec.items.count - 1 {
                                            Rectangle()
                                                .fill(LeverTheme.hairline)
                                                .frame(height: 0.5)
                                                .padding(.leading, 44)
                                        }
                                    }
                                }
                                .background(
                                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                                        .fill(LeverTheme.surface)
                                        .overlay(
                                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                                        )
                                )
                            }
                        }
                        .padding(.horizontal, 16)
                    }
                }
            }
            .padding(.top, tabStripHeight + 2)
            .padding(.bottom, isSelectingBoard ? 92 : 28)
        }
        .scrollDismissesKeyboard(.interactively)
        .onScrollGeometryChange(for: CGFloat.self) { geo in
            let scrollY = geo.contentOffset.y + geo.contentInsets.top
            if scrollY < 0 {
                return max(-120, scrollY)
            }
            guard geo.contentSize.height > geo.containerSize.height + 12 else { return 0 }
            return min(tabStripHeight + 12, scrollY)
        } action: { _, clampedY in
            chromeState.updateScrollY(clampedY, for: .overview)
        }
        .refreshable { await works.refresh(forceReconnect: true) }
    }

    // MARK: - Section 0: Overview-First Dashboard (Agent Status / In-Progress + Recent To-Do + Shared Projects + Recent Notes + Global Review)

    private func buildProjectGroups(from allTasks: [BoardTask]) -> [ProjectDisplayGroup] {
        var result: [ProjectDisplayGroup] = []
        for dev in scopedDevices {
            let devTasks = allTasks.filter { $0.deviceId == dev }
            let devNotes = (works.works[dev]?.notes ?? []).filter { $0.state == "active" }
            let devViews = works.works[dev]?.views ?? []
            let syncedProjects = works.projects(on: dev)

            // Only real shared Projects (same source of truth as Agent Scope) appear as Projects.
            for proj in syncedProjects {
                let norm = proj.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                let pTasks = devTasks.filter { $0.project.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() == norm }
                let pNotes = devNotes
                    .filter {
                        let key = WorksStore.key(dev, $0.id)
                        let np = (works.drafts[key]?.project ?? $0.project ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
                        return np == norm
                    }
                    .sorted { works.noteUpdatedAt(dev, $0) > works.noteUpdatedAt(dev, $1) }
                let pViews = devViews.filter { $0.projectId == proj.id }
                let linkedIds = works.linkedAgents(deviceId: dev, projectId: proj.id).map(\.id)
                result.append(ProjectDisplayGroup(
                    deviceId: dev,
                    projectId: proj.id,
                    name: proj.name,
                    scopeDisplay: proj.compactScopeDisplay,
                    linkedAgentIds: linkedIds,
                    tasks: pTasks,
                    notes: pNotes,
                    customViews: pViews,
                    isUnassigned: false
                ))
            }
        }
        return result.sorted { lhs, rhs in
            let lPin = lhs.projectId.flatMap { works.projectPinRank(lhs.deviceId, projectId: $0) }
            let rPin = rhs.projectId.flatMap { works.projectPinRank(rhs.deviceId, projectId: $0) }
            if lPin != nil || rPin != nil {
                if let lp = lPin, let rp = rPin {
                    if lp != rp { return lp < rp }
                } else {
                    return lPin != nil
                }
            }
            let lOrd = lhs.projectId.flatMap { works.projectOrderRank(lhs.deviceId, projectId: $0) }
            let rOrd = rhs.projectId.flatMap { works.projectOrderRank(rhs.deviceId, projectId: $0) }
            if lOrd != nil || rOrd != nil {
                if let lo = lOrd, let ro = rOrd {
                    if lo != ro { return lo < ro }
                } else {
                    return lOrd != nil
                }
            }
            return lhs.name.localizedStandardCompare(rhs.name) == .orderedAscending
        }
    }

    private var unboundExternalSources: [(device: String, source: TaskSource)] {
        scopedDevices.flatMap { dev in
            (works.works[dev]?.sources ?? [])
                .filter { ($0.projectId ?? "").trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
                .map { (dev, $0) }
        }
    }

    @ViewBuilder
    private func overviewScrollView(
        allTasks: [BoardTask],
        boardTasks: [BoardTask],
        snoozedTasks: [BoardTask],
        projectGroups: [ProjectDisplayGroup],
        pendingWorksCount: Int,
        now: Date
    ) -> some View {
        if overviewMode == .all {
            VStack(spacing: 0) {
                boardScrollView(
                    boardTasks: boardTasks,
                    snoozedTasks: snoozedTasks,
                    pendingWorksCount: pendingWorksCount,
                    now: now
                )
            }
            .safeAreaInset(edge: .top, spacing: 0) {
                overviewModeStrip(allTasks: allTasks, snoozedTasks: snoozedTasks, pendingWorksCount: pendingWorksCount, now: now)
                    .padding(.top, tabStripHeight + 2)
                    .padding(.bottom, 6)
                    .background(LeverTheme.canvas.opacity(0.94))
            }
        } else {
            let activeList = allTasks.filter { task in
                guard task.isActiveWork else { return false }
                if let agentFilterId, task.agentId != agentFilterId { return false }
                return true
            }
            let recentTodos = allTasks
                .filter { task in
                    guard (task.status == .todo || task.status == .unconfirmed),
                          !task.isTaskSnoozed(now: now) else { return false }
                    if let agentFilterId {
                        let effectiveAgent = task.agentId ?? works.sourceDefaultAgentId(
                            on: task.deviceId,
                            sourceId: task.sourceId,
                            fallback: task.defaultAgentId
                        )
                        return effectiveAgent == agentFilterId
                    }
                    return true
                }
                .sorted { lhs, rhs in
                    let lDue = lhs.dueAt ?? Int64.max
                    let rDue = rhs.dueAt ?? Int64.max
                    if (lDue < Int64.max) != (rDue < Int64.max) { return lDue < rDue }
                    if lDue != rDue { return lDue < rDue }
                    let lPrio = WorksStore.priorityRank(lhs.priority)
                    let rPrio = WorksStore.priorityRank(rhs.priority)
                    if lPrio != rPrio { return lPrio < rPrio }
                    return lhs.updatedAt > rhs.updatedAt
                }
            let recentProjects = projectGroups
                .filter { group in
                    guard !group.isUnassigned else { return false }
                    if let agentFilterId {
                        return group.linkedAgentIds.contains(agentFilterId)
                    }
                    return true
                }
                .sorted { lhs, rhs in
                    let lPin = lhs.projectId.flatMap { works.projectPinRank(lhs.deviceId, projectId: $0) }
                    let rPin = rhs.projectId.flatMap { works.projectPinRank(rhs.deviceId, projectId: $0) }
                    if lPin != nil || rPin != nil {
                        if let lp = lPin, let rp = rPin {
                            if lp != rp { return lp < rp }
                        } else {
                            return lPin != nil
                        }
                    }
                    let lOrd = lhs.projectId.flatMap { works.projectOrderRank(lhs.deviceId, projectId: $0) }
                    let rOrd = rhs.projectId.flatMap { works.projectOrderRank(rhs.deviceId, projectId: $0) }
                    if lOrd != nil || rOrd != nil {
                        if let lo = lOrd, let ro = rOrd {
                            if lo != ro { return lo < ro }
                        } else {
                            return lOrd != nil
                        }
                    }
                    if lhs.activeCount != rhs.activeCount { return lhs.activeCount > rhs.activeCount }
                    if lhs.latestActivityScore != rhs.latestActivityScore { return lhs.latestActivityScore > rhs.latestActivityScore }
                    return lhs.name.localizedStandardCompare(rhs.name) == .orderedAscending
                }
            let recentNotes: [(device: String, note: TaskNoteSummary)] = scopedDevices
                .flatMap { dev in
                    (works.works[dev]?.notes ?? [])
                        .filter { $0.state == "active" }
                        .map { (dev, $0) }
                }
                .sorted { lhs, rhs in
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
                    return works.noteUpdatedAt(lhs.device, lhs.note) > works.noteUpdatedAt(rhs.device, rhs.note)
                }

            ScrollView {
                LazyVStack(alignment: .leading, spacing: 15) {
                    overviewModeStrip(allTasks: allTasks, snoozedTasks: snoozedTasks, pendingWorksCount: pendingWorksCount, now: now)

                    if overviewMode == .review {
                        WorksGlobalReviewSection(
                            works: works,
                            tasks: allTasks,
                            now: now,
                            onSelectTask: { selected = $0 }
                        )
                        .padding(.horizontal, 16)
                    } else {
                        // 1. Live Agent Status Capsules + In-Progress Items (no empty hint box when 0)
                        if !queueMetrics.isEmpty || !activeList.isEmpty {
                            VStack(alignment: .leading, spacing: 9) {
                                if !activeList.isEmpty {
                                    HStack {
                                        WorkbenchSectionHeader(title: L("进行中", "In Progress"))
                                        Button {
                                            Haptics.light()
                                            withAnimation(.snappy(duration: 0.22)) {
                                                overviewMode = .all
                                            }
                                        } label: {
                                            HStack(spacing: 2) {
                                                Text(L("全部需求", "All"))
                                                Image(systemName: "chevron.right")
                                                    .font(.system(size: 10, weight: .semibold))
                                            }
                                            .font(.system(size: 12, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        .buttonStyle(.plain)
                                    }
                                    .padding(.horizontal, 16)
                                }

                                if !queueMetrics.isEmpty {
                                    agentQueueDockStrip
                                }

                                if !activeList.isEmpty {
                                    LazyVStack(spacing: 0) {
                                        let shown = Array(activeList.prefix(3))
                                        ForEach(Array(shown.enumerated()), id: \.element.id) { idx, task in
                                            CompactProjectTaskRow(
                                                works: works,
                                                task: task,
                                                showProject: true,
                                                editable: works.canEditWorks(task.deviceId),
                                                onTap: { selected = task },
                                                onSnooze: { openSingleSnooze(task) },
                                                onCancel: { cancelTargetTask = task }
                                            )
                                            if idx < shown.count - 1 {
                                                Rectangle()
                                                    .fill(LeverTheme.hairline)
                                                    .frame(height: 0.5)
                                                    .padding(.leading, 36)
                                            }
                                        }
                                    }
                                    .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                                    .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                                    .padding(.horizontal, 16)
                                }
                            }
                        }

                        // 2. Recent To-Do (Quick actionable workbench shortlist)
                        VStack(alignment: .leading, spacing: 9) {
                            HStack {
                                WorkbenchSectionHeader(title: L("最近待办", "Recent To-Do"))
                                Button {
                                    Haptics.light()
                                    withAnimation(.snappy(duration: 0.22)) {
                                        overviewMode = .all
                                    }
                                } label: {
                                    HStack(spacing: 2) {
                                        Text(L("全部待办", "All To-Do"))
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .buttonStyle(.plain)
                            }
                            .padding(.horizontal, 16)

                            if recentTodos.isEmpty {
                                WorkbenchCard {
                                    HStack(spacing: 10) {
                                        Text(agentFilterId != nil
                                            ? L("该 Agent 暂无待办事项", "No to-do items for this Agent")
                                            : L("暂无待办事项", "No open to-do items"))
                                            .font(.system(size: 13))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                        Spacer(minLength: 8)
                                        if agentFilterId != nil {
                                            LiquidGlassCapsuleButton(title: L("查看全部", "Show All"), size: .xs) {
                                                withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                                                    agentFilterId = nil
                                                }
                                            }
                                        } else if let dev = primaryWritableDevice {
                                            LiquidGlassCapsuleButton(title: L("新建", "New"), systemImage: "plus", size: .xs) {
                                                editingItem = EditingWorkItem(deviceId: dev, item: nil)
                                            }
                                        }
                                    }
                                }
                                .padding(.horizontal, 16)
                            } else {
                                LazyVStack(spacing: 0) {
                                    let shown = Array(recentTodos.prefix(3))
                                    ForEach(Array(shown.enumerated()), id: \.element.id) { idx, task in
                                        CompactProjectTaskRow(
                                            works: works,
                                            task: task,
                                            showProject: true,
                                            editable: works.canEditWorks(task.deviceId),
                                            onTap: { selected = task },
                                            onSnooze: { openSingleSnooze(task) },
                                            onCancel: { cancelTargetTask = task }
                                        )
                                        if idx < shown.count - 1 {
                                            Rectangle()
                                                .fill(LeverTheme.hairline)
                                                .frame(height: 0.5)
                                                .padding(.leading, 36)
                                        }
                                    }
                                }
                                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                                .padding(.horizontal, 16)
                            }
                        }

                        // 3. Recent Projects (Strictly shared Projects linked to Agents Scope)
                        VStack(alignment: .leading, spacing: 9) {
                            HStack {
                                WorkbenchSectionHeader(title: L("最近项目", "Recent Projects"))
                                Button {
                                    Haptics.light()
                                    chromeState.select(.projects, animated: true)
                                } label: {
                                    HStack(spacing: 2) {
                                        Text(L("全部项目", "All Projects"))
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .buttonStyle(.plain)
                            }
                            .padding(.horizontal, 16)

                            if recentProjects.isEmpty {
                                WorkbenchCard {
                                    HStack {
                                        Text(L("暂无同步的项目，可新建项目并与 Agent 共享目录 Scope", "No projects yet. Create one to share workspace Scope with Agents."))
                                            .font(.system(size: 13))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                        Spacer(minLength: 8)
                                        if let dev = primaryWritableDevice, works.isAdmin(dev), works.isOnline(dev) {
                                            LiquidGlassCapsuleButton(title: L("新建", "New"), systemImage: "plus", size: .xs) {
                                                creatingProjectTarget = CreatingProjectDevice(deviceId: dev)
                                            }
                                        }
                                    }
                                }
                                .padding(.horizontal, 16)
                            } else {
                                ScrollView(.horizontal, showsIndicators: false) {
                                    HStack(spacing: 10) {
                                        ForEach(recentProjects.prefix(6)) { group in
                                            recentProjectCard(group)
                                        }
                                    }
                                    .padding(.horizontal, 16)
                                }
                            }
                        }

                        // 3. Recent Notes (Direct open without switching tabs)
                        VStack(alignment: .leading, spacing: 9) {
                            HStack {
                                WorkbenchSectionHeader(title: L("最近笔记", "Recent Notes"))
                                Button {
                                    Haptics.light()
                                    chromeState.select(.notes, animated: true)
                                } label: {
                                    HStack(spacing: 2) {
                                        Text(L("全部笔记", "All Notes"))
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .buttonStyle(.plain)
                            }
                            .padding(.horizontal, 16)

                            if recentNotes.isEmpty {
                                WorkbenchCard {
                                    HStack {
                                        Text(L("随手记录想法，成熟后随时归入项目或转需求", "Jot down ideas anytime and move or promote them later."))
                                            .font(.system(size: 13))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                        Spacer(minLength: 8)
                                        if let createNoteAction {
                                            LiquidGlassCapsuleButton(title: L("新建笔记", "New Note"), systemImage: "square.and.pencil", size: .xs, action: createNoteAction)
                                        }
                                    }
                                }
                                .padding(.horizontal, 16)
                            } else {
                                let shownNotes = Array(recentNotes.prefix(3))
                                LazyVStack(spacing: 0) {
                                    ForEach(Array(shownNotes.enumerated()), id: \.element.note.id) { idx, entry in
                                        recentNoteRow(entry)
                                        if idx < shownNotes.count - 1 {
                                            Rectangle()
                                                .fill(LeverTheme.hairline)
                                                .frame(height: 0.5)
                                                .padding(.leading, 50)
                                        }
                                    }
                                }
                                .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                                .padding(.horizontal, 16)
                            }
                        }

                        // 4. Compact Global Review Entry Card
                        let doneCount = allTasks.filter { $0.status == .done }.count
                        let deferCount = snoozedTasks.count
                        let auditCount = allTasks.filter { $0.isDecisionClosed || $0.status == .closed }.count
                        Button {
                            Haptics.light()
                            withAnimation(.snappy(duration: 0.22)) {
                                overviewMode = .review
                            }
                        } label: {
                            HStack(spacing: 10) {
                                Image(systemName: "clock.arrow.circlepath")
                                    .font(.system(size: 14.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .frame(width: 32, height: 32)
                                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))

                                VStack(alignment: .leading, spacing: 2) {
                                    Text(L("全局回顾 · 交付与决策留痕", "Global Review · Delivery & Decisions"))
                                        .font(.system(size: 13.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(L("\(doneCount) 已完成 · \(deferCount) 已延后 · \(auditCount) 取消/标重留痕", "\(doneCount) done · \(deferCount) deferred · \(auditCount) logged"))
                                        .font(.system(size: 11.5).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                Spacer()
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 13)
                            .padding(.vertical, 11)
                            .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                            .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }
                        .buttonStyle(.plain)
                        .padding(.horizontal, 16)
                    }
                }
                .padding(.top, tabStripHeight + 2)
                .padding(.bottom, 32)
            }
            .scrollDismissesKeyboard(.interactively)
            .onScrollGeometryChange(for: CGFloat.self) { geo in
                let scrollY = geo.contentOffset.y + geo.contentInsets.top
                if scrollY < 0 { return max(-120, scrollY) }
                guard geo.contentSize.height > geo.containerSize.height + 12 else { return 0 }
                return min(tabStripHeight + 12, scrollY)
            } action: { _, clampedY in
                chromeState.updateScrollY(clampedY, for: .overview)
            }
            .refreshable { await works.refresh(forceReconnect: true) }
        }
    }

    private func overviewModeStrip(
        allTasks: [BoardTask],
        snoozedTasks: [BoardTask],
        pendingWorksCount: Int,
        now: Date
    ) -> some View {
        let reviewTotal = allTasks.filter { $0.status == .done || $0.status == .closed || $0.isDecisionClosed }.count + snoozedTasks.count
        return ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                filterCapsule(title: L("工作台", "Dashboard"), count: nil, selected: overviewMode == .dashboard) {
                    overviewMode = .dashboard
                }
                filterCapsule(title: L("全局回顾", "Review"), count: reviewTotal > 0 ? reviewTotal : nil, selected: overviewMode == .review) {
                    overviewMode = .review
                }
                filterCapsule(title: L("全部需求", "All Tasks"), count: allTasks.count > 0 ? allTasks.count : nil, selected: overviewMode == .all) {
                    overviewMode = .all
                }
                if pendingWorksCount > 0 {
                    Button {
                        Haptics.light()
                        openTriageInbox()
                    } label: {
                        HStack(spacing: 4.5) {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(L("待拍板 \(pendingWorksCount)", "Triage \(pendingWorksCount)"))
                                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 11)
                        .frame(height: 30)
                        .background(
                            Capsule()
                                .fill(LeverTheme.surface)
                                .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.6))
                        )
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 16)
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
    }

    private func recentProjectCard(_ group: ProjectDisplayGroup) -> some View {
        let accent = ProjectAccentPalette.color(for: group.projectId, name: group.name)
        let isPinned = group.projectId.map { works.isProjectPinned(group.deviceId, projectId: $0) } ?? false
        return VStack(alignment: .leading, spacing: 9) {
            Button {
                Haptics.light()
                onOpenProject?(ProjectRoute(
                    deviceId: group.deviceId,
                    projectId: group.projectId,
                    projectName: group.name,
                    initialSubKind: .list
                ))
            } label: {
                HStack(spacing: 7) {
                    RoundedRectangle(cornerRadius: 3, style: .continuous)
                        .fill(accent)
                        .frame(width: 8, height: 8)
                    Text(group.name)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    if isPinned {
                        Image(systemName: "pin.fill")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    Spacer(minLength: 4)
                    if !group.linkedAgentIds.isEmpty {
                        AgentAvatarStack(
                            store: works.store,
                            deviceId: group.deviceId,
                            agentIds: group.linkedAgentIds,
                            size: 19
                        )
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            HStack(spacing: 6) {
                if let scope = group.scopeDisplay {
                    HStack(spacing: 4) {
                        Image(systemName: "folder")
                            .font(.system(size: 9.5))
                        Text(scope)
                            .font(.system(size: 10.5, design: .monospaced))
                            .lineLimit(1)
                    }
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(.horizontal, 6)
                    .padding(.vertical, 2.5)
                    .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                Spacer(minLength: 2)
                if group.activeCount > 0 {
                    WorkbenchStatusPill(text: L("\(group.activeCount) 进行中", "\(group.activeCount) Active"), tone: .running)
                }
            }

            HStack(spacing: 6) {
                projectQuickChip(title: L("需求 \(group.openCount)", "Items \(group.openCount)"), systemImage: "checklist") {
                    onOpenProject?(ProjectRoute(
                        deviceId: group.deviceId,
                        projectId: group.projectId,
                        projectName: group.name,
                        initialSubKind: .list
                    ))
                }
                projectQuickChip(title: L("看板", "Board"), systemImage: "rectangle.split.3x1") {
                    onOpenProject?(ProjectRoute(
                        deviceId: group.deviceId,
                        projectId: group.projectId,
                        projectName: group.name,
                        initialSubKind: .board
                    ))
                }
                if let firstNote = group.notes.first {
                    projectQuickChip(title: String(firstNote.title.prefix(6)), systemImage: "doc.text") {
                        onOpenNote(NoteRoute(deviceId: group.deviceId, noteId: firstNote.id))
                    }
                }
            }
        }
        .padding(12)
        .frame(width: 248, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 15, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 15, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
        .contextMenu {
            if let pid = group.projectId {
                Button {
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        works.togglePinProject(group.deviceId, projectId: pid)
                    }
                } label: {
                    Label(
                        isPinned ? L("取消置顶", "Unpin Project") : L("置顶项目", "Pin Project"),
                        systemImage: isPinned ? "pin.slash" : "pin"
                    )
                }
                Button {
                    let unpinnedIds = works.projects(on: group.deviceId)
                        .filter { !works.isProjectPinned(group.deviceId, projectId: $0.id) }
                        .map(\.id)
                    withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                        works.moveProjectToTop(group.deviceId, projectId: pid, currentUnpinnedIds: unpinnedIds)
                    }
                } label: {
                    Label(L("移至顶部", "Move to Top"), systemImage: "arrow.up.to.line")
                }
                Button {
                    projectReorderInitialDevice = group.deviceId
                    showingProjectReorder = true
                } label: {
                    Label(L("置顶与排序…", "Pin & Reorder…"), systemImage: "arrow.up.arrow.down")
                }
                Divider()
            }
            Button {
                onOpenProject?(ProjectRoute(
                    deviceId: group.deviceId,
                    projectId: group.projectId,
                    projectName: group.name,
                    initialSubKind: .list
                ))
            } label: {
                Label(L("打开需求列表", "Open Requirements"), systemImage: "checklist")
            }
            Button {
                onOpenProject?(ProjectRoute(
                    deviceId: group.deviceId,
                    projectId: group.projectId,
                    projectName: group.name,
                    initialSubKind: .board
                ))
            } label: {
                Label(L("打开看板", "Open Board"), systemImage: "rectangle.split.3x1")
            }
        }
    }

    private func projectQuickChip(title: String, systemImage: String, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.light()
            action()
        } label: {
            HStack(spacing: 4) {
                Image(systemName: systemImage)
                    .font(.system(size: 10.5, weight: .medium))
                Text(title)
                    .font(.system(size: 11.5, weight: .medium))
                    .lineLimit(1)
            }
            .foregroundStyle(LeverTheme.inkPrimary)
            .padding(.horizontal, 9)
            .frame(height: 27)
            .background(LeverTheme.surfaceInset, in: Capsule())
        }
        .buttonStyle(.plain)
    }

    private func recentNoteRow(_ entry: (device: String, note: TaskNoteSummary)) -> some View {
        let key = WorksStore.key(entry.device, entry.note.id)
        let title = (works.drafts[key]?.title ?? entry.note.title).trimmedFast
        let shownTitle = title.isEmpty ? L("未命名笔记", "Untitled Note") : title
        let proj = (works.drafts[key]?.project ?? entry.note.project)?.trimmedFast ?? ""
        let isPinned = works.isNotePinned(entry.device, noteId: entry.note.id)
        let isBookmark = works.isBookmarkNote(entry.device, noteId: entry.note.id)
        let isDraft = works.isDraftNote(entry.device, noteId: entry.note.id)
        let canManage = works.canEditNotes(entry.device)
        let preview = works.noteFirstPreviewLine(entry.device, entry.note.id, excludingTitle: shownTitle)
        let iconName = isPinned ? "pin.fill" : (isBookmark ? "bookmark.fill" : (isDraft ? "note.text" : "doc.text"))
        let subtitle: String = {
            if isPinned {
                if !proj.isEmpty { return L("已置顶 · \(proj)", "Pinned · \(proj)") }
                if isBookmark { return L("已置顶 · 默认收藏", "Pinned · Default Bookmark") }
                if isDraft { return L("已置顶 · 默认草稿", "Pinned · Drafts") }
                return L("已置顶 · 自由笔记", "Pinned · Free Note")
            }
            if isBookmark {
                return proj.isEmpty ? L("默认收藏", "Default Bookmark") : L("默认收藏 · \(proj)", "Default Bookmark · \(proj)")
            }
            if isDraft {
                return proj.isEmpty ? L("默认草稿", "Drafts") : L("默认草稿 · \(proj)", "Drafts · \(proj)")
            }
            return proj.isEmpty ? L("自由笔记", "Free Note") : proj
        }()

        return Button {
            Haptics.light()
            onOpenNote(NoteRoute(deviceId: entry.device, noteId: entry.note.id))
        } label: {
            HStack(spacing: 10) {
                Image(systemName: iconName)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: 30, height: 30)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 9, style: .continuous))

                VStack(alignment: .leading, spacing: 2.5) {
                    Text(shownTitle)
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)

                    if let preview, !preview.isEmpty {
                        Text(preview)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }

                    Text(subtitle)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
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
                noteReorderInitialDevice = entry.device
                showingNoteReorder = true
            } label: {
                Label(L("置顶与排序…", "Pin & Reorder…"), systemImage: "arrow.up.arrow.down")
            }
            if canManage {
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
            }
        }
    }

    // MARK: - Section 1: Projects Tree (Unified with Agents Scope)

    private func projectsScrollView(projectGroups: [ProjectDisplayGroup], now: Date) -> some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 8) {
                    WorkbenchSectionHeader(title: L("项目 · 与 Agents Scope 同步", "Projects · Synced with Agent Scope"))
                    if !projectGroups.isEmpty {
                        LiquidGlassCapsuleButton(title: L("排序", "Reorder"), systemImage: "arrow.up.arrow.down", size: .xs) {
                            projectReorderInitialDevice = deviceFilter ?? projectGroups.first?.deviceId
                            showingProjectReorder = true
                        }
                    }
                    if let dev = primaryWritableDevice, works.isAdmin(dev) && works.isOnline(dev) {
                        LiquidGlassCapsuleButton(title: L("新建项目", "New Project"), systemImage: "plus", size: .xs) {
                            creatingProjectTarget = CreatingProjectDevice(deviceId: dev)
                        }
                    }
                }
                .padding(.horizontal, 16)

                if projectGroups.isEmpty {
                    WorkbenchCard {
                        VStack(spacing: 10) {
                            Image(systemName: "folder")
                                .font(.system(size: 28, weight: .light))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(L("还没有同步的项目", "No synced projects yet"))
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("新建项目后，工作页需求与 Agent 工作区目录 Scope 自动联动共用。", "Projects share workspace Scope directly with your Agents."))
                                .font(.system(size: 12.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .multilineTextAlignment(.center)
                            if let dev = primaryWritableDevice, works.isAdmin(dev) && works.isOnline(dev) {
                                LiquidGlassProminentButton(title: L("新建项目", "New Project"), systemImage: "folder.badge.plus", size: .sm) {
                                    creatingProjectTarget = CreatingProjectDevice(deviceId: dev)
                                }
                            }
                        }
                        .frame(maxWidth: .infinity)
                        .padding(.vertical, 16)
                    }
                    .padding(.horizontal, 16)
                } else {
                    ForEach(projectGroups) { group in
                        projectTreeCard(group)
                            .padding(.horizontal, 16)
                    }
                }

                let unbound = unboundExternalSources
                if !unbound.isEmpty {
                    WorkbenchCard {
                        VStack(alignment: .leading, spacing: 8) {
                            HStack(spacing: 8) {
                                Image(systemName: "tray.2")
                                    .font(.system(size: 13.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text(L("待绑定共享项目的外部来源（\(unbound.count)）", "Unbound External Sources (\(unbound.count))"))
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Spacer(minLength: 6)
                                Button {
                                    Haptics.light()
                                    showingManage = true
                                } label: {
                                    HStack(spacing: 2) {
                                        Text(L("去绑定", "Bind"))
                                        Image(systemName: "chevron.right")
                                            .font(.system(size: 10, weight: .semibold))
                                    }
                                    .font(.system(size: 12, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                }
                                .buttonStyle(.plain)
                            }
                            Text(
                                unbound.map(\.source.name).joined(separator: " · ")
                            )
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(2)
                            Text(L("给来源绑定共享项目后，同步需求会自动归入项目并继承该项目关联的 Agent。", "Bind a source to a shared Project so synced tasks join the project and inherit its linked Agent."))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .padding(.horizontal, 16)
                }
            }
            .padding(.top, tabStripHeight + 2)
            .padding(.bottom, 32)
        }
        .scrollDismissesKeyboard(.interactively)
        .onScrollGeometryChange(for: CGFloat.self) { geo in
            let scrollY = geo.contentOffset.y + geo.contentInsets.top
            if scrollY < 0 { return max(-120, scrollY) }
            guard geo.contentSize.height > geo.containerSize.height + 12 else { return 0 }
            return min(tabStripHeight + 12, scrollY)
        } action: { _, clampedY in
            chromeState.updateScrollY(clampedY, for: .projects)
        }
        .refreshable { await works.refresh(forceReconnect: true) }
    }

    private func projectTreeCard(_ group: ProjectDisplayGroup) -> some View {
        let isCollapsed = collapsedProjectIds.contains(group.id)
        let accent = ProjectAccentPalette.color(for: group.projectId, name: group.name)
        let editable = works.canEditWorks(group.deviceId)
        let isPinned = group.projectId.map { works.isProjectPinned(group.deviceId, projectId: $0) } ?? false

        return VStack(spacing: 0) {
            HStack(alignment: .top, spacing: 10) {
                Button {
                    Haptics.light()
                    withAnimation(.spring(response: 0.25, dampingFraction: 0.88)) {
                        if isCollapsed {
                            collapsedProjectIds.remove(group.id)
                        } else {
                            collapsedProjectIds.insert(group.id)
                        }
                    }
                } label: {
                    HStack(alignment: .top, spacing: 9) {
                        RoundedRectangle(cornerRadius: 3, style: .continuous)
                            .fill(accent)
                            .frame(width: 9, height: 9)
                            .padding(.top, 5)

                        VStack(alignment: .leading, spacing: 5) {
                            HStack(spacing: 6) {
                                Text(group.name)
                                    .font(.system(size: 15, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                if isPinned {
                                    Image(systemName: "pin.fill")
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                if group.activeCount > 0 {
                                    WorkbenchStatusPill(text: L("\(group.activeCount) 进行中", "\(group.activeCount) Active"), tone: .running)
                                }
                                if devices.count > 1 && deviceFilter == nil, let devName = works.device(group.deviceId)?.name {
                                    Text(devName)
                                        .font(.system(size: 11))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            }

                            HStack(spacing: 8) {
                                if let scope = group.scopeDisplay {
                                    HStack(spacing: 4) {
                                        Image(systemName: "folder")
                                            .font(.system(size: 9.5))
                                        Text(scope)
                                            .font(.system(size: 11, design: .monospaced))
                                            .lineLimit(1)
                                    }
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .padding(.horizontal, 6)
                                    .padding(.vertical, 2)
                                    .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                                }

                                if !group.linkedAgentIds.isEmpty {
                                    HStack(spacing: 4) {
                                        AgentAvatarStack(
                                            store: works.store,
                                            deviceId: group.deviceId,
                                            agentIds: group.linkedAgentIds,
                                            size: 18
                                        )
                                        Text(L("\(group.linkedAgentIds.count) 个关联 Agent", "\(group.linkedAgentIds.count) linked"))
                                            .font(.system(size: 11))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                }
                            }
                        }
                        Spacer(minLength: 4)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if editable && !group.isUnassigned {
                    Button {
                        Haptics.light()
                        creatingSubItemTarget = CreatingSubItemTarget(
                            deviceId: group.deviceId,
                            projectId: group.projectId,
                            projectName: group.name
                        )
                    } label: {
                        Image(systemName: "plus")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 28, height: 28)
                            .background(LeverTheme.surfaceInset, in: Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("在 \(group.name) 下新建笔记或视图", "Add note or view in \(group.name)"))
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .rotationEffect(.degrees(isCollapsed ? 0 : 90))
                    .padding(.top, 8)
                    .onTapGesture {
                        Haptics.light()
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.88)) {
                            if isCollapsed { collapsedProjectIds.remove(group.id) } else { collapsedProjectIds.insert(group.id) }
                        }
                    }
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 12)
            .contextMenu {
                if let pid = group.projectId {
                    Button {
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            works.togglePinProject(group.deviceId, projectId: pid)
                        }
                    } label: {
                        Label(
                            isPinned ? L("取消置顶", "Unpin Project") : L("置顶项目", "Pin Project"),
                            systemImage: isPinned ? "pin.slash" : "pin"
                        )
                    }
                    Button {
                        let unpinnedIds = works.projects(on: group.deviceId)
                            .filter { !works.isProjectPinned(group.deviceId, projectId: $0.id) }
                            .map(\.id)
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            works.moveProjectToTop(group.deviceId, projectId: pid, currentUnpinnedIds: unpinnedIds)
                        }
                    } label: {
                        Label(L("移至顶部", "Move to Top"), systemImage: "arrow.up.to.line")
                    }
                    Button {
                        projectReorderInitialDevice = group.deviceId
                        showingProjectReorder = true
                    } label: {
                        Label(L("置顶与排序…", "Pin & Reorder…"), systemImage: "arrow.up.arrow.down")
                    }
                    Divider()
                }
                if editable && !group.isUnassigned {
                    Button {
                        creatingSubItemTarget = CreatingSubItemTarget(
                            deviceId: group.deviceId,
                            projectId: group.projectId,
                            projectName: group.name
                        )
                    } label: {
                        Label(L("新建笔记或视图…", "New Note or View…"), systemImage: "plus")
                    }
                }
                Button {
                    onOpenProject?(ProjectRoute(
                        deviceId: group.deviceId,
                        projectId: group.projectId,
                        projectName: group.isUnassigned ? "" : group.name,
                        initialSubKind: .list
                    ))
                } label: {
                    Label(L("打开需求列表", "Open Requirements"), systemImage: "checklist")
                }
                Button {
                    onOpenProject?(ProjectRoute(
                        deviceId: group.deviceId,
                        projectId: group.projectId,
                        projectName: group.isUnassigned ? "" : group.name,
                        initialSubKind: .board
                    ))
                } label: {
                    Label(L("打开看板", "Open Board"), systemImage: "rectangle.split.3x1")
                }
            }

            if !isCollapsed {
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

                VStack(spacing: 0) {
                    projectSubItemRow(
                        title: L("需求列表", "Requirements"),
                        tag: L("固定", "Pinned"),
                        count: group.openCount,
                        systemImage: "checklist"
                    ) {
                        onOpenProject?(ProjectRoute(
                            deviceId: group.deviceId,
                            projectId: group.projectId,
                            projectName: group.isUnassigned ? "" : group.name,
                            initialSubKind: .list
                        ))
                    }

                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5).padding(.leading, 44)

                    projectSubItemRow(
                        title: L("看板", "Board"),
                        tag: L("默认", "Default"),
                        count: group.activeCount,
                        systemImage: "rectangle.split.3x1"
                    ) {
                        onOpenProject?(ProjectRoute(
                            deviceId: group.deviceId,
                            projectId: group.projectId,
                            projectName: group.isUnassigned ? "" : group.name,
                            initialSubKind: .board
                        ))
                    }

                    if !group.notes.isEmpty || !group.customViews.isEmpty {
                        Rectangle().fill(LeverTheme.hairline).frame(height: 0.5).padding(.horizontal, 13)

                        ForEach(group.notes) { note in
                            let key = WorksStore.key(group.deviceId, note.id)
                            let title = (works.drafts[key]?.title ?? note.title).trimmedFast
                            projectSubItemRow(
                                title: title.isEmpty ? L("未命名笔记", "Untitled Note") : title,
                                tag: L("笔记", "Note"),
                                count: nil,
                                systemImage: "doc.text"
                            ) {
                                onOpenNote(NoteRoute(deviceId: group.deviceId, noteId: note.id))
                            }
                        }

                        ForEach(group.customViews) { view in
                            let isBoard = view.display == "board"
                            projectSubItemRow(
                                title: view.name,
                                tag: isBoard ? L("看板视图", "Board View") : L("列表视图", "List View"),
                                count: nil,
                                systemImage: isBoard ? "rectangle.split.3x1" : "list.bullet"
                            ) {
                                onOpenProject?(ProjectRoute(
                                    deviceId: group.deviceId,
                                    projectId: group.projectId,
                                    projectName: group.name,
                                    initialSubKind: isBoard ? .customBoard : .customList,
                                    initialSubId: view.id
                                ))
                            }
                        }
                    }
                }
            }
        }
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 15, style: .continuous))
        .overlay(RoundedRectangle(cornerRadius: 15, style: .continuous).strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
    }

    private func projectSubItemRow(
        title: String,
        tag: String,
        count: Int?,
        systemImage: String,
        action: @escaping () -> Void
    ) -> some View {
        Button {
            Haptics.light()
            action()
        } label: {
            HStack(spacing: 10) {
                Image(systemName: systemImage)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: 24, height: 24)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 6, style: .continuous))

                Text(title)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                Spacer(minLength: 4)

                Text(tag)
                    .font(.system(size: 10.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .padding(.horizontal, 6.5)
                    .padding(.vertical, 2)
                    .background(LeverTheme.surfaceInset, in: Capsule())

                if let count {
                    Text("\(count)")
                        .font(.system(size: 12, weight: .medium).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 13)
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func boardControlsBar(pendingWorksCount: Int, snoozedCount: Int, hasEditableTasks: Bool) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                filterCapsule(title: L("全部", "All"), count: nil, selected: activeView == nil) {
                    activeView = nil
                }

                ForEach(savedViews, id: \.view.id) { entry in
                    let label = devices.count > 1 && deviceFilter == nil
                        ? "\(entry.view.name) · \(works.device(entry.device)?.name ?? "")"
                        : entry.view.name
                    let sel = SelectedTaskView(deviceId: entry.device, viewId: entry.view.id)
                    filterCapsule(title: label, count: nil, selected: activeView == sel) {
                        activeView = sel
                    }
                }

                if pendingWorksCount > 0 {
                    Button {
                        Haptics.light()
                        openTriageInbox()
                    } label: {
                        HStack(spacing: 4.5) {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(L("待处理", "Pending"))
                                .font(.system(size: 12.5, weight: .semibold))
                            Text("\(pendingWorksCount)")
                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Image(systemName: "chevron.right")
                                .font(.system(size: 9.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 11)
                        .frame(height: 30)
                        .background(
                            Capsule()
                                .fill(LeverTheme.surface)
                                .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.6))
                        )
                    }
                    .buttonStyle(.plain)
                }

                if snoozedCount > 0 {
                    filterCapsule(
                        title: L("已暂缓", "Snoozed"),
                        count: snoozedCount,
                        selected: showSnoozed
                    ) {
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.88)) {
                            showSnoozed.toggle()
                        }
                    }
                }

                if let resolved = resolvedTaskView, works.canEditWorks(resolved.device) {
                    LiquidGlassCapsuleButton(title: L("编辑视图", "Edit View"), systemImage: "slider.horizontal.3", size: .xs) {
                        editingView = EditingTaskView(deviceId: resolved.device, view: resolved.view)
                    }
                } else {
                    boardFilterMenu
                }

                if hasEditableTasks {
                    LiquidGlassCapsuleButton(
                        title: isSelectingBoard ? L("完成", "Done") : L("批量", "Select"),
                        systemImage: isSelectingBoard ? nil : "checklist",
                        size: .xs
                    ) {
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                            isSelectingBoard.toggle()
                            if !isSelectingBoard { selectedBoardIds.removeAll() }
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
    }

    private var boardFilterMenu: some View {
        let labelView = HStack(spacing: 4.5) {
            Image(systemName: "line.3.horizontal.decrease")
                .font(.system(size: 11, weight: .semibold))
            Text(groupMenuTitle)
                .font(.system(size: 12.5, weight: .medium))
                .lineLimit(1)
            Image(systemName: "chevron.down")
                .font(.system(size: 9.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)
        }
        .foregroundStyle(LeverTheme.inkPrimary)
        .padding(.horizontal, 11)
        .frame(height: 30)
        .contentShape(Capsule())

        return Menu {
            Section(L("分组方式", "Group By")) {
                Picker(L("分组", "Group"), selection: $boardGroup) {
                    Label(L("按状态", "By Status"), systemImage: "circle.dotted").tag("status")
                    Label(L("按项目", "By Project"), systemImage: "folder").tag("project")
                    Label(L("按 Agent", "By Agent"), systemImage: "cpu").tag("agent")
                }
            }
            Section(L("排序方式", "Sort By")) {
                Picker(L("排序", "Sort"), selection: $boardSort) {
                    Text(L("截止优先", "Due Date")).tag("deadline")
                    Text(L("优先级", "Priority")).tag("priority")
                    Text(L("默认排序", "Default")).tag("")
                }
            }
            Section(L("截止时间", "Due Date")) {
                Picker(L("截止筛选", "Due Filter"), selection: $dueFilter) {
                    Text(L("全部时间", "Any Time")).tag("")
                    Text(L("已逾期", "Overdue")).tag("overdue")
                    Text(L("今天截止", "Due Today")).tag("today")
                    Text(L("7 天内", "Next 7 Days")).tag("week")
                    Text(L("设有截止", "Has Due Date")).tag("hasDue")
                }
            }
            Toggle(L("显示已暂缓", "Show Snoozed"), isOn: $showSnoozed)
            Toggle(L("显示已完成与已归档", "Show Done & Archived"), isOn: $showDone)

            if agentFilterId != nil || !dueFilter.isEmpty || showDone || showSnoozed {
                Button(role: .destructive) {
                    agentFilterId = nil
                    dueFilter = ""
                    showDone = false
                    showSnoozed = false
                } label: {
                    Label(L("重置筛选", "Reset Filters"), systemImage: "arrow.counterclockwise")
                }
            }

            if let dev = primaryWritableDevice {
                Divider()
                Button {
                    editingView = EditingTaskView(deviceId: dev, view: nil)
                } label: {
                    Label(L("保存为视图…", "Save as View…"), systemImage: "plus.square.on.square")
                }
            }
        } label: {
            if #available(iOS 26.0, *) {
                labelView.glassEffect(.regular.interactive(), in: Capsule())
            } else {
                labelView
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
            }
        }
    }

    private var agentQueueDockStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 8) {
                ForEach(queueMetrics) { metric in
                    let isFiltered = agentFilterId == metric.agentId
                    let statusDotColor: Color = metric.attention > 0
                        ? LeverTheme.approvalAmber
                        : (metric.running > 0
                            ? LeverTheme.runningEmerald
                            : (isFiltered ? LeverTheme.canvas.opacity(0.35) : LeverTheme.inkTertiary.opacity(0.35)))
                    let statusText: String = {
                        if metric.attention > 0 {
                            return metric.running > 0
                                ? L("\(metric.running) 运行中 · 需审批", "\(metric.running) running · Approval")
                                : L("需审批 \(metric.attention)", "Approval \(metric.attention)")
                        }
                        if metric.running > 0 {
                            return L("\(metric.running) 运行中", "\(metric.running) running")
                        }
                        return L("空闲", "Idle")
                    }()
                    Button {
                        Haptics.light()
                        withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                            agentFilterId = isFiltered ? nil : metric.agentId
                        }
                    } label: {
                        HStack(spacing: 8) {
                            AgentAvatarView(
                                name: metric.name,
                                avatar: metric.avatar,
                                avatarSpec: metric.avatarSpec,
                                deviceId: metric.deviceId,
                                store: works.store,
                                seed: metric.agentId,
                                size: 26
                            )

                            VStack(alignment: .leading, spacing: 1.5) {
                                Text(metric.name)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(isFiltered ? LeverTheme.canvas : LeverTheme.inkPrimary)
                                    .lineLimit(1)

                                HStack(spacing: 4) {
                                    Circle()
                                        .fill(statusDotColor)
                                        .frame(width: 5.5, height: 5.5)

                                    Text(statusText)
                                        .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                                        .lineLimit(1)
                                }
                                .foregroundStyle(isFiltered ? LeverTheme.canvas.opacity(0.8) : LeverTheme.inkTertiary)
                            }
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .contentShape(Rectangle())
                        .background(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .fill(isFiltered ? LeverTheme.inkPrimary : LeverTheme.surface)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                                        .strokeBorder(isFiltered ? Color.clear : LeverTheme.hairline, lineWidth: 0.5)
                                )
                        )
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 16)
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
    }

    private func boardEmptyView(pendingTriageCount: Int) -> some View {
        VStack(spacing: 12) {
            Image(systemName: "checklist")
                .font(.system(size: 32, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)

            Text(agentFilterId != nil || !dueFilter.isEmpty ? L("没有匹配筛选条件的任务", "No matching tasks") : L("当前看板还没有任务", "No tasks on this board"))
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            if pendingTriageCount > 0 && agentFilterId == nil && dueFilter.isEmpty {
                Text(L("有 \(pendingTriageCount) 项工作待处理，可打开底部统一待处理面板快速确认、派发或延后。", "\(pendingTriageCount) work items need attention. Review, accept, dispatch, or snooze them in unified Pending."))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 12)
            }

            LiquidGlassGroup(spacing: 10) {
                HStack(spacing: 10) {
                    if agentFilterId != nil || !dueFilter.isEmpty {
                        LiquidGlassCapsuleButton(title: L("清除筛选", "Clear Filters"), systemImage: "xmark", size: .sm) {
                            agentFilterId = nil
                            dueFilter = ""
                        }
                    } else if pendingTriageCount > 0 {
                        LiquidGlassCapsuleButton(title: L("处理待办 (\(pendingTriageCount))", "Review Pending (\(pendingTriageCount))"), systemImage: "tray", size: .sm) {
                            openTriageInbox()
                        }
                    }
                    LiquidGlassProminentButton(title: L("新建工作项", "New Task"), systemImage: "plus", size: .sm) {
                        if let dev = primaryWritableDevice {
                            editingItem = EditingWorkItem(deviceId: dev, item: nil)
                        } else {
                            showingAccessGuide = true
                        }
                    }
                }
            }
        }
        .frame(maxWidth: .infinity)
    }

    private func filterCapsule(title: String, count: Int?, selected: Bool, action: @escaping () -> Void) -> some View {
        Button {
            Haptics.light()
            withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                action()
            }
        } label: {
            HStack(spacing: 4.5) {
                Text(title)
                    .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                    .lineLimit(1)
                if let count {
                    Text("\(count)")
                        .font(.system(size: 11, weight: .semibold).monospacedDigit())
                        .opacity(selected ? 0.85 : 0.65)
                }
            }
            .foregroundStyle(selected ? LeverTheme.canvas : LeverTheme.inkPrimary)
            .padding(.horizontal, 12)
            .frame(height: 30)
            .background(
                Capsule()
                    .fill(selected ? LeverTheme.inkPrimary : LeverTheme.surface)
                    .overlay(
                        Capsule()
                            .strokeBorder(selected ? Color.clear : LeverTheme.hairline, lineWidth: 0.5)
                    )
            )
        }
        .buttonStyle(.plain)
    }

    private var groupMenuTitle: String {
        var parts = [boardGroup == "project" ? L("按项目", "Project") : boardGroup == "agent" ? L("按 Agent", "Agent") : L("按状态", "Status")]
        if boardSort == "deadline" { parts.append(L("截止优先", "Due")) }
        else if boardSort == "priority" { parts.append(L("优先级", "Priority")) }
        if !dueFilter.isEmpty || showDone { parts.append(L("已筛选", "Filtered")) }
        return parts.joined(separator: " · ")
    }

    // MARK: - Grouping, Filtering & Sorting

    private let statusOrder: [BoardTask.Status] = [.unconfirmed, .attention, .review, .running, .todo, .done, .closed]

    private func groupedSections(_ list: [BoardTask], by mode: String) -> [(title: String, status: BoardTask.Status?, items: [BoardTask])] {
        switch mode {
        case "project":
            let noProject = L("未归项目", "No Project")
            let buckets = Dictionary(grouping: list) { $0.project.isEmpty ? noProject : $0.project }
            return buckets.keys.sorted { a, b in
                if a == noProject { return false }
                if b == noProject { return true }
                return a.localizedStandardCompare(b) == .orderedAscending
            }.map { ($0, nil, buckets[$0] ?? []) }
        case "agent":
            let unassigned = L("未分配", "Unassigned")
            let buckets = Dictionary(grouping: list) { task in
                works.agentName(task.deviceId, task.agentId) ?? unassigned
            }
            return buckets.keys.sorted { a, b in
                if a == unassigned { return false }
                if b == unassigned { return true }
                return a.localizedStandardCompare(b) == .orderedAscending
            }.map { ($0, nil, buckets[$0] ?? []) }
        default:
            return statusOrder.compactMap { status in
                let items = list.filter { $0.status == status }
                return items.isEmpty ? nil : (status.label, status, items)
            }
        }
    }

    private func matches(_ task: BoardTask, filters: TaskViewFilters) -> Bool {
        if let statuses = filters.status, !statuses.isEmpty {
            if !statuses.contains(task.status.rawValue) { return false }
        } else if task.status == .done || task.status == .closed {
            return false
        }
        if let projects = filters.project, !projects.isEmpty, !projects.contains(task.project) { return false }
        if let agents = filters.agent, !agents.isEmpty {
            let id = task.agentId ?? ""
            if !agents.contains(id) { return false }
        }
        if let notes = filters.note, !notes.isEmpty {
            guard let nid = task.noteId, notes.contains(nid) else { return false }
        }
        if let sources = filters.source, !sources.isEmpty, !sources.contains(task.source) { return false }
        if let kinds = filters.kind, !kinds.isEmpty {
            if !kinds.contains(task.record) && !kinds.contains(task.kind) { return false }
        }
        if let due = filters.due, !due.isEmpty, !matchesDue(task, due: due) { return false }
        return true
    }

    private func matchesDue(_ task: BoardTask, due: [String]) -> Bool {
        let now = Date()
        let cal = Calendar.current
        let endOfToday = cal.date(byAdding: .day, value: 1, to: cal.startOfDay(for: now)) ?? now
        let weekEnd = now.addingTimeInterval(7 * 86_400)
        let resolved = task.resolvedDueDate(allDayTime: works.allDayTime(for: task.deviceId))
        return due.contains { token in
            switch token {
            case "overdue": return resolved != nil && resolved! < now
            case "today": return resolved != nil && resolved! < endOfToday
            case "week": return resolved != nil && resolved! <= weekEnd
            case "hasDue": return resolved != nil
            case "noDue", "none": return resolved == nil
            default: return true
            }
        }
    }

    private func sortTasks(_ list: [BoardTask], by sort: String) -> [BoardTask] {
        switch sort {
        case "deadline":
            return list.sorted { a, b in
                let da = a.resolvedDueDate(allDayTime: works.allDayTime(for: a.deviceId))?.timeIntervalSince1970 ?? .greatestFiniteMagnitude
                let db = b.resolvedDueDate(allDayTime: works.allDayTime(for: b.deviceId))?.timeIntervalSince1970 ?? .greatestFiniteMagnitude
                if abs(da - db) > 0.5 { return da < db }
                let pa = WorksStore.priorityRank(a.priority)
                let pb = WorksStore.priorityRank(b.priority)
                if pa != pb { return pa < pb }
                return a.title < b.title
            }
        case "priority":
            return list.sorted { a, b in
                let pa = WorksStore.priorityRank(a.priority)
                let pb = WorksStore.priorityRank(b.priority)
                if pa != pb { return pa < pb }
                let da = a.resolvedDueDate(allDayTime: works.allDayTime(for: a.deviceId))?.timeIntervalSince1970 ?? .greatestFiniteMagnitude
                let db = b.resolvedDueDate(allDayTime: works.allDayTime(for: b.deviceId))?.timeIntervalSince1970 ?? .greatestFiniteMagnitude
                return da < db
            }
        default:
            return list
        }
    }

    @ViewBuilder
    private var noticeBanner: some View {
        if let notice = works.notice {
            LeverFloatingToast(message: notice)
                .padding(.bottom, 12)
                .transition(.move(edge: .bottom).combined(with: .opacity))
                .allowsHitTesting(false)
                .task {
                    try? await Task.sleep(for: .seconds(4))
                    works.notice = nil
                }
        }
    }
}

/// Isolated top bar row for `WorksView` so tab-collapse and active-tab changes never invalidate
/// `WorksView` or its three paged list views.
private struct WorksTopRowHeader<CreateMenu: View>: View {
    var chromeState: WorkbenchTabChromeState<WorksSection>
    let tabItems: [SegmentedOptionItem<WorksSection>]
    let devices: [DeviceInfo]
    @Binding var deviceFilter: String?
    let pendingSyncCount: Int
    let consumingCount: Int
    let hasSourceWarning: Bool
    let canCreateDirectly: Bool
    let singleNoteDeviceId: String?
    let notesSwipeCoordinator: SwipeRowCoordinator
    let pendingCountForDevice: (String) -> Int
    let onDeviceSelect: (String?) -> Void
    let onOpenSearch: () -> Void
    let onShowManage: () -> Void
    let onShowAccessGuide: () -> Void
    let onQuickCreateNote: (String) -> Void
    @ViewBuilder let createMenuItems: () -> CreateMenu

    private var selectedHost: DeviceInfo? {
        guard let id = deviceFilter else { return nil }
        return devices.first { $0.id == id }
    }

    var body: some View {
        HStack(alignment: .center, spacing: 8) {
            Text(L("工作", "Works"))
                .font(.system(size: 27, weight: .bold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize()

            WorkbenchCollapsedTabMenu(items: tabItems, chromeState: chromeState)

            if !chromeState.isTabBarCollapsed {
                if pendingSyncCount > 0 {
                    WorkbenchStatusPill(
                        text: L("\(pendingSyncCount) 待同步", "\(pendingSyncCount) Pending"),
                        systemImage: "arrow.triangle.2.circlepath",
                        tone: .neutral
                    )
                } else if let selectedHost {
                    WorkbenchStatusPill(
                        text: selectedHost.name,
                        showDot: true,
                        tone: selectedHost.online ? .running : .neutral
                    )
                    .layoutPriority(-1)
                }
            }

            Spacer(minLength: 4)

            LiquidGlassGroup(spacing: 8) {
                HStack(spacing: 8) {
                    LiquidGlassIconButton(
                        systemImage: "magnifyingglass",
                        accessibilityLabel: L("搜索工作内容", "Search Works"),
                        size: 36,
                        action: onOpenSearch
                    )

                    if devices.count > 1 {
                        LiquidGlassDeviceFilterMenu(
                            hosts: devices,
                            selectedDeviceId: $deviceFilter,
                            badgeCount: pendingCountForDevice,
                            badgeLabel: { L("\($0) 待处理", "\($0) pending") },
                            onSelect: onDeviceSelect
                        )
                    }

                    LiquidGlassIconButton(
                        systemImage: "tray.2",
                        accessibilityLabel: L("外部任务来源", "External task sources"),
                        size: 36,
                        badgeDotColor: hasSourceWarning
                            ? LeverTheme.approvalAmber
                            : (consumingCount > 0 ? LeverTheme.runningEmerald : nil),
                        action: onShowManage
                    )

                    if canCreateDirectly {
                        createTriggerButton
                    } else {
                        LiquidGlassIconButton(
                            systemImage: "plus",
                            accessibilityLabel: L("新建工作项或笔记", "New task or note"),
                            size: 36,
                            action: onShowAccessGuide
                        )
                    }
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 8)
        .onChange(of: chromeState.selection) { _, next in
            if next != .notes {
                notesSwipeCoordinator.closeOpenRow()
            }
        }
    }

    @ViewBuilder
    private var createTriggerButton: some View {
        if chromeState.selection == .notes, let dev = singleNoteDeviceId {
            LiquidGlassIconButton(
                systemImage: "plus",
                accessibilityLabel: L("新建工作笔记", "New Note"),
                size: 36
            ) {
                onQuickCreateNote(dev)
            }
        } else {
            let menuGlyph = Image(systemName: "plus")
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .frame(width: 36, height: 36)
                .contentShape(Circle())

            Menu {
                createMenuItems()
            } label: {
                if #available(iOS 26.0, *) {
                    menuGlyph.glassEffect(.regular.interactive(), in: Circle())
                } else {
                    menuGlyph
                        .background(LeverTheme.surfaceInset, in: Circle())
                        .overlay(Circle().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                }
            }
            .accessibilityLabel(L("新建待办或笔记", "New task or note"))
        }
    }
}

/// Isolated compact Liquid Glass tab strip for `WorksView` that scrolls away smoothly on scroll.
private struct WorksFloatingTabBar: View {
    var chromeState: WorkbenchTabChromeState<WorksSection>
    let items: [SegmentedOptionItem<WorksSection>]

    var body: some View {
        LiquidGlassSegmentedBar(
            items: items,
            selection: Binding(
                get: { chromeState.selection },
                set: { chromeState.select($0, animated: true) }
            )
        )
        .padding(.horizontal, 16)
        .padding(.bottom, 8)
    }
}

// MARK: - Inbox Triage Card (Desktop `TaskInbox` Parity + Native Liquid Glass Quick Actions)

private enum InboxCardMode {
    case pending(InboxReason)
    case snoozed
}

private struct InboxTaskCard: View {
    @Bindable var works: WorksStore
    let task: BoardTask
    let mode: InboxCardMode
    let now: Date
    let showDevice: Bool
    var isSelecting: Bool = false
    var isSelected: Bool = false
    let onTap: () -> Void
    let onDispatch: () -> Void
    let onSnooze: () -> Void
    let onStartSelect: () -> Void

    private var editable: Bool { works.canEditWorks(task.deviceId) }
    private var online: Bool { works.isOnline(task.deviceId) }
    private var agentRec: ArchiveRecord? { works.agentRecord(task.deviceId, task.agentId) }
    private var allDay: String { works.allDayTime(for: task.deviceId) }

    private var reasonPill: (text: String, icon: String, tone: StatusPillTone) {
        switch mode {
        case .snoozed:
            let label = task.taskSnoozedUntil.map { TaskSnoozePreset.formatSnoozeLabel(untilMs: $0, now: now) } ?? L("已暂缓", "Snoozed")
            return (label, "alarm", .neutral)
        case .pending(let reason):
            if reason == .deadline, task.deadlineUrgency(now: now, allDayTime: allDay) == .overdue {
                return (L("已逾期", "Overdue"), reason.icon, .danger)
            }
            switch reason {
            case .request: return (L("需审批", "Approval"), reason.icon, .attention)
            case .attention: return (L("执行失败", "Failed"), reason.icon, .danger)
            case .deadline: return (L("即将截止", "Due Soon"), reason.icon, .attention)
            case .snoozed: return (L("暂缓到期", "Snooze Ended"), reason.icon, .attention)
            case .review: return (L("待验收", "Review"), reason.icon, .running)
            case .unconfirmed:
                let label = task.record == "external" ? L("待确认同步", "Synced Item") : L("待确认提议", "Proposed")
                return (label, reason.icon, .neutral)
            }
        }
    }

    private var previewText: String? {
        if case .snoozed = mode, let until = task.taskSnoozedUntil {
            let untilLabel = TaskSnoozePreset.formatSnoozeLabel(untilMs: until, now: now)
            return L("暂缓至 \(untilLabel)", "Snoozed until \(untilLabel)")
        }
        if case .pending(.request) = mode, let req = works.pendingRequest(deviceId: task.deviceId, runId: task.execution?.runId) {
            if let t = req.text?.trimmingCharacters(in: .whitespacesAndNewlines), !t.isEmpty { return t }
            if let title = req.title, !title.isEmpty { return title }
        }
        if !task.body.isEmpty {
            let firstLine = task.body.split(whereSeparator: \.isNewline).first.map(String.init) ?? ""
            if !firstLine.isEmpty { return firstLine }
        }
        if let noteTitle = task.noteTitle, !noteTitle.isEmpty {
            return L("来自笔记：\(noteTitle)", "From note: \(noteTitle)")
        }
        return nil
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            Button(action: onTap) {
                HStack(alignment: .top, spacing: 10) {
                    if isSelecting {
                        Image(systemName: isSelected ? "checkmark.circle.fill" : "circle")
                            .font(.system(size: 18, weight: .medium))
                            .foregroundStyle(
                                editable
                                    ? (isSelected ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    : LeverTheme.inkTertiary.opacity(0.35)
                            )
                            .padding(.top, 2)
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        HStack(spacing: 6) {
                            WorkbenchStatusPill(text: reasonPill.text, systemImage: reasonPill.icon, tone: reasonPill.tone)

                            if let dlText = task.deadlineLabel(now: now, allDayTime: allDay) {
                                let urg = task.deadlineUrgency(now: now, allDayTime: allDay)
                                WorkbenchStatusPill(
                                    text: dlText,
                                    systemImage: "calendar.badge.clock",
                                    tone: urg == .overdue ? .danger : (urg == .today ? .attention : .neutral)
                                )
                            }

                            if !task.project.isEmpty || !task.reference.isEmpty {
                                Text([task.project, task.reference].filter { !$0.isEmpty }.joined(separator: " "))
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }

                            Spacer(minLength: 4)

                            if let rec = agentRec {
                                AgentAvatarView(
                                    name: rec.title ?? "AG",
                                    avatar: rec.avatar,
                                    avatarSpec: rec.avatarSpec,
                                    deviceId: task.deviceId,
                                    store: works.store,
                                    seed: rec.id,
                                    size: 24
                                )
                            } else if showDevice, let devName = works.device(task.deviceId)?.name {
                                Text(devName)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }

                        Text(task.title)
                            .font(.system(size: 15.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(2)
                            .multilineTextAlignment(.leading)

                        if let previewText {
                            Text(previewText)
                                .font(.system(size: 13))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(2)
                                .multilineTextAlignment(.leading)
                        }
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if !isSelecting {
                let row = LiquidGlassGroup(spacing: 6) {
                    HStack(spacing: 6) {
                        quickActions
                    }
                }
                .controlSize(.small)

                ViewThatFits(in: .horizontal) {
                    row.fixedSize(horizontal: true, vertical: false)
                    ScrollView(.horizontal, showsIndicators: false) {
                        row
                    }
                    .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: 15, style: .continuous)
                .fill(isSelected ? LeverTheme.surfaceInset : LeverTheme.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 15, style: .continuous)
                        .strokeBorder(
                            isSelected ? LeverTheme.inkPrimary.opacity(0.45) : LeverTheme.hairline,
                            lineWidth: isSelected ? 1 : 0.5
                        )
                )
        )
        .contextMenu {
            if editable {
                Button(action: onStartSelect) {
                    Label(L("批量选择", "Select Multiple"), systemImage: "checklist")
                }
                if task.status == .unconfirmed {
                    Button {
                        works.applyWorkflowWithUndo(task, action: "accept")
                    } label: {
                        Label(L("收下待办", "Accept"), systemImage: "checkmark")
                    }
                }
                if task.canSnooze {
                    Button(action: onSnooze) {
                        Label(task.isTaskSnoozed(now: now) ? L("调整暂缓时间…", "Adjust Snooze…") : L("暂缓处理…", "Snooze…"), systemImage: "alarm")
                    }
                    if task.isTaskSnoozed(now: now) {
                        Button {
                            works.applyWorkflowWithUndo(task, action: "unsnooze")
                        } label: {
                            Label(L("立即唤回", "Unsnooze Now"), systemImage: "bell")
                        }
                    }
                }
                if task.canHandOff && online {
                    Button(action: onDispatch) {
                        Label(L("交给 Agent / 入队…", "Dispatch / Queue…"), systemImage: "paperplane")
                    }
                }
                Divider()
                Button(role: .destructive) {
                    works.applyWorkflowWithUndo(task, action: "close")
                } label: {
                    Label(L("关闭归档", "Archive"), systemImage: "archivebox")
                }
            }
        }
    }

    @ViewBuilder
    private var quickActions: some View {
        switch mode {
        case .snoozed:
            if editable {
                LiquidGlassProminentButton(title: L("唤回", "Wake"), systemImage: "bell", size: .xs) {
                    works.applyWorkflowWithUndo(task, action: "unsnooze")
                }
                .accessibilityLabel(L("立即唤回", "Unsnooze Now"))
                LiquidGlassCapsuleButton(title: L("调时", "Reschedule"), systemImage: "alarm", size: .xs, action: onSnooze)
                    .accessibilityLabel(L("调整暂缓时间", "Adjust snooze time"))
                LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                    works.applyWorkflowWithUndo(task, action: "close")
                }
            }

        case .pending(let reason):
            switch reason {
            case .unconfirmed:
                if editable {
                    LiquidGlassProminentButton(title: L("收下", "Accept"), systemImage: "checkmark", size: .xs) {
                        works.applyWorkflowWithUndo(task, action: "accept")
                    }
                    LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs, action: onSnooze)
                    if online {
                        LiquidGlassCapsuleButton(title: L("派发", "Dispatch"), systemImage: "paperplane", size: .xs, action: onDispatch)
                            .accessibilityLabel(L("交给 Agent", "Dispatch to Agent"))
                    }
                    LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                        works.applyWorkflowWithUndo(task, action: "close")
                    }
                }

            case .snoozed:
                if editable {
                    LiquidGlassProminentButton(
                        title: task.status == .unconfirmed ? L("收下", "Accept") : L("恢复", "Restore"),
                        systemImage: "checkmark",
                        size: .xs
                    ) {
                        let action = task.status == .unconfirmed ? "accept" : "unsnooze"
                        works.applyWorkflowWithUndo(task, action: action)
                    }
                    .accessibilityLabel(task.status == .unconfirmed ? L("收下待办", "Accept task") : L("回到待办", "Return to To Do"))
                    LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs, action: onSnooze)
                        .accessibilityLabel(L("再次暂缓", "Snooze again"))
                    if online && task.canHandOff {
                        LiquidGlassCapsuleButton(title: L("派发", "Dispatch"), systemImage: "paperplane", size: .xs, action: onDispatch)
                            .accessibilityLabel(L("交给 Agent", "Dispatch to Agent"))
                    }
                    LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                        works.applyWorkflowWithUndo(task, action: "close")
                    }
                }

            case .review:
                if editable {
                    LiquidGlassProminentButton(title: L("验收", "Approve"), systemImage: "checkmark.circle.fill", size: .xs) {
                        works.setDone(task, true)
                    }
                    .accessibilityLabel(L("验收完成", "Approve and complete"))
                }
                if let execution = task.execution {
                    LiquidGlassCapsuleButton(title: L("对话", "Chat"), systemImage: "bubble.left", size: .xs) {
                        openChat(execution)
                    }
                    .accessibilityLabel(L("查看对话", "Open Chat"))
                }
                if editable {
                    LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs, action: onSnooze)
                    LiquidGlassCapsuleButton(title: L("退回", "Return"), size: .xs) {
                        works.workflow(task, "todo")
                    }
                    .accessibilityLabel(L("退回待办", "Return to To Do"))
                }

            case .request, .attention:
                if let execution = task.execution {
                    LiquidGlassProminentButton(
                        title: reason == .request ? L("前往审批", "Review") : L("对话", "Chat"),
                        systemImage: "arrow.up.right",
                        size: .xs
                    ) {
                        openChat(execution)
                    }
                    .accessibilityLabel(reason == .request ? L("前往审批", "Review approval") : L("查看对话", "Open Chat"))
                } else if editable && online && task.canHandOff {
                    LiquidGlassProminentButton(title: L("派发", "Dispatch"), systemImage: "paperplane", size: .xs, action: onDispatch)
                        .accessibilityLabel(L("交给 Agent", "Dispatch to Agent"))
                }
                if editable {
                    LiquidGlassCapsuleButton(title: L("完成", "Done"), systemImage: "checkmark", size: .xs) {
                        works.setDone(task, true)
                    }
                    .accessibilityLabel(L("标记完成", "Mark Done"))
                    if reason == .attention {
                        LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs, action: onSnooze)
                    }
                }

            case .deadline:
                if editable && online && task.canHandOff {
                    LiquidGlassProminentButton(title: L("派发", "Dispatch"), systemImage: "paperplane", size: .xs, action: onDispatch)
                        .accessibilityLabel(L("交给 Agent", "Dispatch to Agent"))
                }
                if editable {
                    LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs, action: onSnooze)
                    LiquidGlassCapsuleButton(title: L("顺延", "Postpone"), systemImage: "calendar.badge.plus", size: .xs) {
                        postponeTomorrow()
                    }
                    .accessibilityLabel(L("顺延明天", "Postpone to tomorrow"))
                    LiquidGlassCapsuleButton(title: L("完成", "Done"), systemImage: "checkmark", size: .xs) {
                        works.setDone(task, true)
                    }
                }
            }
        }
    }

    private func openChat(_ execution: TaskExecution) {
        works.store.pendingNavigationRoute = ChatRoute(
            deviceId: task.deviceId,
            agentId: execution.agentId,
            chatId: execution.chatId,
            isPrivate: false,
            initialTopicId: execution.topic == true ? execution.sessionId : nil
        )
    }

    private func postponeTomorrow() {
        let cal = Calendar.current
        let tomorrow = cal.date(byAdding: .day, value: 1, to: Date()) ?? Date()
        let due = cal.date(bySettingHour: 18, minute: 0, second: 0, of: tomorrow) ?? tomorrow
        works.setDeadline(task, due)
        works.store.showBanner(L("已顺延至明天 18:00", "Postponed to tomorrow 18:00"))
    }
}

// MARK: - Board Task Row (Clean Hierarchy + Agent Avatar + Deadline Badge)

private struct BoardTaskRowView: View {
    @Bindable var works: WorksStore
    let task: BoardTask
    let now: Date
    let showDevice: Bool
    var isSelecting: Bool = false
    var isSelected: Bool = false
    let onOpen: () -> Void
    let onDispatch: () -> Void
    let onSnooze: () -> Void
    let onStartSelect: () -> Void

    private var editable: Bool { works.canEditWorks(task.deviceId) }
    private var agentRec: ArchiveRecord? { works.agentRecord(task.deviceId, task.agentId) }
    private var allDay: String { works.allDayTime(for: task.deviceId) }

    var body: some View {
        HStack(alignment: .center, spacing: 11) {
            if isSelecting {
                Button(action: onOpen) {
                    Image(systemName: isSelected ? "checkmark.circle.fill" : "circle")
                        .font(.system(size: 18, weight: .medium))
                        .foregroundStyle(
                            editable
                                ? (isSelected ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                : LeverTheme.inkTertiary.opacity(0.35)
                        )
                        .frame(width: 24, height: 24)
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(!editable)
            } else {
                statusToggleButton
            }

            Button(action: onOpen) {
                HStack(alignment: .center, spacing: 0) {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(task.title)
                            .font(.system(size: 15, weight: task.status == .done || task.status == .closed ? .regular : .medium))
                            .foregroundStyle(task.status == .done || task.status == .closed ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .strikethrough(task.status == .done)
                            .lineLimit(2)
                            .multilineTextAlignment(.leading)

                        metadataRow
                    }
                    Spacer(minLength: 4)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if !isSelecting {
                trailingAccessory
            }
        }
        .padding(.horizontal, 13)
        .padding(.vertical, 11)
        .background(isSelected ? LeverTheme.surfaceInset : Color.clear)
        .contextMenu {
            if editable {
                Button(action: onStartSelect) {
                    Label(L("批量选择", "Select Multiple"), systemImage: "checklist")
                }
                if task.status == .unconfirmed {
                    Button {
                        works.applyWorkflowWithUndo(task, action: "accept")
                    } label: {
                        Label(L("收下待办", "Accept"), systemImage: "checkmark")
                    }
                }
                if task.canHandOff && works.isOnline(task.deviceId) {
                    Button(action: onDispatch) {
                        Label(L("交给 Agent / 入队…", "Dispatch / Queue…"), systemImage: "paperplane")
                    }
                }
                if task.canSnooze {
                    Button(action: onSnooze) {
                        Label(task.isTaskSnoozed(now: now) ? L("调整暂缓时间…", "Adjust Snooze…") : L("暂缓处理…", "Snooze…"), systemImage: "alarm")
                    }
                    if task.isTaskSnoozed(now: now) {
                        Button {
                            works.applyWorkflowWithUndo(task, action: "unsnooze")
                        } label: {
                            Label(L("立即唤回", "Unsnooze Now"), systemImage: "bell")
                        }
                    }
                }
                if task.status != .done && task.status != .closed {
                    Button {
                        works.setDone(task, true)
                    } label: {
                        Label(L("标记完成", "Mark Done"), systemImage: "checkmark.circle")
                    }
                } else if task.status == .done {
                    Button {
                        works.setDone(task, false)
                    } label: {
                        Label(L("重新打开", "Reopen"), systemImage: "arrow.uturn.backward")
                    }
                } else if task.status == .closed {
                    Button {
                        works.applyWorkflowWithUndo(task, action: "reopen")
                    } label: {
                        Label(L("恢复工作项", "Unarchive"), systemImage: "arrow.uturn.backward")
                    }
                }
                if task.record != "automation" && task.status != .done && task.status != .closed {
                    Button {
                        let cal = Calendar.current
                        let tomorrow = cal.date(byAdding: .day, value: 1, to: Date()) ?? Date()
                        let due = cal.date(bySettingHour: 18, minute: 0, second: 0, of: tomorrow) ?? tomorrow
                        works.setDeadline(task, due)
                    } label: {
                        Label(L("顺延至明天", "Postpone to Tomorrow"), systemImage: "calendar.badge.plus")
                    }
                }
                if task.status != .closed && task.status != .done {
                    Divider()
                    Button(role: .destructive) {
                        works.applyWorkflowWithUndo(task, action: "close")
                    } label: {
                        Label(L("关闭归档", "Archive"), systemImage: "archivebox")
                    }
                }
            }
        }
    }

    @ViewBuilder
    private var statusToggleButton: some View {
        let canToggleDone = editable && [.todo, .review, .done].contains(task.status)
        if canToggleDone {
            Button {
                Haptics.light()
                works.setDone(task, task.status != .done)
            } label: {
                TaskStatusGlyph(status: task.status)
                    .frame(width: 24, height: 24)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(task.status == .done ? L("重新打开任务", "Reopen task") : L("完成任务", "Complete task"))
        } else {
            TaskStatusGlyph(status: task.status)
                .frame(width: 24, height: 24)
        }
    }

    @ViewBuilder
    private var metadataRow: some View {
        let dlLabel = task.deadlineLabel(now: now, allDayTime: allDay)
        let snoozeLabel: String? = task.isTaskSnoozed(now: now)
            ? task.taskSnoozedUntil.map { TaskSnoozePreset.formatSnoozeLabel(untilMs: $0, now: now) }
            : nil
        let pBadge = priorityMeta(task.priority)
        let hasMeta = pBadge != nil || dlLabel != nil || snoozeLabel != nil || !task.project.isEmpty || !task.source.isEmpty || (showDevice && works.device(task.deviceId) != nil)

        if hasMeta {
            HStack(spacing: 6) {
                if let snoozeLabel {
                    HStack(spacing: 2.5) {
                        Image(systemName: "alarm")
                            .font(.system(size: 9.5))
                        Text(snoozeLabel)
                    }
                    .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkSecondary)
                }

                if let pBadge {
                    HStack(spacing: 2.5) {
                        Image(systemName: "flag.fill")
                            .font(.system(size: 9.5))
                        Text(pBadge.label)
                    }
                    .font(.system(size: 11.5, weight: .semibold))
                    .foregroundStyle(pBadge.color)
                }

                if let dlLabel {
                    let urg = task.deadlineUrgency(allDayTime: allDay)
                    Text(dlLabel)
                        .font(.system(size: 11.5, weight: urg == .overdue || urg == .today ? .semibold : .regular).monospacedDigit())
                        .foregroundStyle(
                            urg == .overdue
                                ? LeverTheme.unreadRed
                                : urg == .today
                                    ? LeverTheme.approvalAmber
                                    : LeverTheme.inkTertiary
                        )
                }

                if !task.source.isEmpty {
                    Text(sourceShortLabel)
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else if task.record == "note" {
                    Image(systemName: "doc.text")
                        .font(.system(size: 10))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                if !task.project.isEmpty {
                    Text("#\(task.project)")
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }

                if showDevice, let devName = works.device(task.deviceId)?.name {
                    Text(devName)
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
            }
            .lineLimit(1)
        }
    }

    @ViewBuilder
    private var trailingAccessory: some View {
        if let rec = agentRec {
            Button(action: onOpen) {
                AgentAvatarView(
                    name: rec.title ?? "AG",
                    avatar: rec.avatar,
                    avatarSpec: rec.avatarSpec,
                    deviceId: task.deviceId,
                    store: works.store,
                    seed: rec.id,
                    size: 25
                )
            }
            .buttonStyle(.plain)
        } else if editable && task.canHandOff {
            let online = works.isOnline(task.deviceId)
            Button {
                Haptics.light()
                if online {
                    onDispatch()
                } else {
                    works.store.showBanner(L("设备当前离线，恢复连接后可派发 Agent", "Device is offline. Dispatch will be available when back online."))
                }
            } label: {
                Image(systemName: "paperplane")
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: 28, height: 28)
                    .background(LeverTheme.surfaceInset, in: Circle())
                    .opacity(online ? 1 : 0.42)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(L("交给 Agent", "Dispatch to Agent"))
        }
    }

    private var sourceShortLabel: String {
        let base = task.source == "github" ? "GitHub" : (task.source == "lark-todos" ? L("飞书", "Lark") : task.source)
        return task.reference.isEmpty ? base : "\(base) \(task.reference)"
    }

    private func priorityMeta(_ p: String) -> (label: String, color: Color)? {
        switch p {
        case "urgent": (L("紧急", "Urgent"), LeverTheme.unreadRed)
        case "high": (L("高", "High"), LeverTheme.approvalAmber)
        case "medium": (L("中", "Med"), LeverTheme.inkSecondary)
        case "low": (L("低", "Low"), LeverTheme.inkTertiary)
        default: nil
        }
    }
}

struct TaskStatusGlyph: View {
    let status: BoardTask.Status

    var body: some View {
        switch status {
        case .done:
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary)
        case .closed:
            Image(systemName: "xmark.circle.fill")
                .font(.system(size: 16.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkTertiary.opacity(0.7))
        case .running:
            Image(systemName: "arrow.triangle.2.circlepath.circle.fill")
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(LeverTheme.runningEmerald)
        case .attention:
            Image(systemName: "exclamationmark.circle.fill")
                .font(.system(size: 17, weight: .medium))
                .foregroundStyle(LeverTheme.approvalAmber)
        case .review:
            Image(systemName: "checkmark.circle.badge.questionmark")
                .font(.system(size: 16.5, weight: .medium))
                .foregroundStyle(LeverTheme.approvalAmber)
        case .unconfirmed:
            Circle()
                .strokeBorder(LeverTheme.approvalAmber, style: StrokeStyle(lineWidth: 1.6, dash: [3, 2.5]))
                .frame(width: 16, height: 16)
        case .todo:
            Circle()
                .strokeBorder(LeverTheme.inkTertiary, lineWidth: 1.6)
                .frame(width: 16, height: 16)
        }
    }
}

// MARK: - Saved View Editor (Workbench Cards + Direct Segmented & Chip Pickers)

private struct TaskViewEditorSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let existing: TaskView?
    let initialGroup: String
    let initialSort: String
    let onSaved: (TaskView?) -> Void
    @Environment(\.dismiss) private var dismiss

    @State private var name = ""
    @State private var group = "status"
    @State private var sort = "deadline"
    @State private var statuses: Set<String> = []
    @State private var kinds: Set<String> = []
    @State private var due = ""

    private var statusChoices: [(String, String)] {
        [
            ("unconfirmed", L("待确认", "Unconfirmed")),
            ("attention", L("需处理", "Attention")),
            ("review", L("待验收", "Review")),
            ("running", L("进行中", "In Progress")),
            ("todo", L("待办", "To Do")),
            ("done", L("已完成", "Done")),
        ]
    }
    private var kindChoices: [(String, String)] {
        [
            ("workItem", L("工作项", "Task")),
            ("note", L("笔记任务", "Note Task")),
            ("external", L("外部任务", "External")),
            ("automation", L("自动化", "Automation")),
        ]
    }
    private var dueChoices: [(String, String)] {
        [
            ("", L("不限", "Any")),
            ("overdue", L("已逾期", "Overdue")),
            ("today", L("今天", "Today")),
            ("week", L("7 天内", "7 Days")),
            ("hasDue", L("有截止", "Has Due")),
        ]
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    WorkbenchCard {
                        VStack(alignment: .leading, spacing: 12) {
                            TextField(L("视图名称（如：本周重点、待验收）", "View name (e.g. This Week, Review)"), text: $name)
                                .font(.system(size: 16, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)

                            Divider().overlay(LeverTheme.hairline)

                            VStack(alignment: .leading, spacing: 6) {
                                Text(L("分组方式", "Group By"))
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                MonochromeSegmentedControl(
                                    options: [("status", L("按状态", "Status")), ("project", L("按项目", "Project")), ("agent", L("按 Agent", "Agent"))],
                                    selection: $group
                                )
                            }

                            VStack(alignment: .leading, spacing: 6) {
                                Text(L("排序方式", "Sort By"))
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                MonochromeSegmentedControl(
                                    options: [("deadline", L("截止优先", "Due Date")), ("priority", L("优先级", "Priority")), ("", L("默认", "Default"))],
                                    selection: $sort
                                )
                            }
                        }
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("截止时间范围", "Due Date Range"))
                        WorkbenchCard(padding: 12) {
                            FlowChipWrap(items: dueChoices, isSelected: { due == $0 }) { due = $0 }
                        }
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("任务类型", "Task Type"), subtitle: L("不选默认包含全部", "Includes all when empty"))
                        WorkbenchCard(padding: 12) {
                            FlowChipWrap(items: kindChoices, isSelected: { kinds.contains($0) }) { id in
                                if kinds.contains(id) { kinds.remove(id) } else { kinds.insert(id) }
                            }
                        }
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("包含状态", "Statuses"), subtitle: L("不选默认隐藏已完成", "Hides completed when empty"))
                        WorkbenchCard(padding: 12) {
                            FlowChipWrap(items: statusChoices, isSelected: { statuses.contains($0) }) { id in
                                if statuses.contains(id) { statuses.remove(id) } else { statuses.insert(id) }
                            }
                        }
                    }

                    if let existing {
                        LiquidGlassCapsuleButton(title: L("删除此视图", "Delete View"), systemImage: "trash", size: .md, role: .destructive, fullWidth: true) {
                            works.deleteView(deviceId, existing)
                            onSaved(nil)
                            dismiss()
                        }
                        .padding(.top, 4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(existing == nil ? L("新建看板视图", "New Board View") : L("编辑看板视图", "Edit Board View"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("保存", "Save")) {
                        var filters = existing?.filters ?? TaskViewFilters()
                        filters.status = statuses.isEmpty ? nil : statuses.sorted()
                        filters.kind = kinds.isEmpty ? nil : kinds.sorted()
                        filters.due = due.isEmpty ? nil : [due]
                        let view = TaskView(
                            id: existing?.id ?? UUID().uuidString.lowercased(),
                            name: String(name.trimmingCharacters(in: .whitespacesAndNewlines).prefix(100)),
                            group: group,
                            sort: sort.isEmpty ? nil : sort,
                            filters: filters,
                            quickFilter: existing?.quickFilter,
                            revision: existing?.revision ?? 0
                        )
                        works.saveView(deviceId, view)
                        onSaved(view)
                        dismiss()
                    }
                    .fontWeight(.semibold)
                    .disabled(name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .onAppear {
                if let existing {
                    name = existing.name
                    group = existing.group
                    sort = existing.sort ?? ""
                    statuses = Set(existing.filters.status ?? [])
                    kinds = Set(existing.filters.kind ?? [])
                    due = existing.filters.due?.first ?? ""
                } else {
                    group = initialGroup
                    sort = initialSort
                }
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }
}

/// Wrapping chip grid for compact multi/single selection without dropdowns.
struct FlowChipWrap: View {
    let items: [(String, String)]
    let isSelected: (String) -> Bool
    let onTap: (String) -> Void

    var body: some View {
        LazyVGrid(columns: [GridItem(.adaptive(minimum: 78), spacing: 8)], alignment: .leading, spacing: 8) {
            ForEach(items, id: \.0) { item in
                let active = isSelected(item.0)
                Button {
                    Haptics.light()
                    onTap(item.0)
                } label: {
                    Text(item.1)
                        .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                        .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity)
                        .frame(height: 32)
                        .background(
                            Capsule()
                                .fill(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                        )
                }
                .buttonStyle(.plain)
            }
        }
    }
}

// MARK: - Task Sources & Agent Queue Management Sheet

private struct WorksManageSheet: View {
    @Bindable var works: WorksStore
    let initialDevice: String?
    @Environment(\.dismiss) private var dismiss
    @State private var selectedDevice: String = ""
    @State private var editingDefaultAgentSource: TaskSource?
    @State private var creatingProjectForSource: TaskSource?
    @State private var error: String?

    private var devices: [DeviceInfo] { works.devices }
    private var adminOnline: Bool { works.isAdmin(selectedDevice) && works.isOnline(selectedDevice) }
    private var sources: [TaskSource] { works.works[selectedDevice]?.sources ?? [] }
    private var sharedProjects: [WorksProject] { works.projects(on: selectedDevice) }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    if devices.count > 1 {
                        DeviceFilterStrip(
                            hosts: devices,
                            selectedDeviceId: Binding(
                                get: { selectedDevice },
                                set: { if let id = $0 { selectedDevice = id } }
                            )
                        )
                    }

                    if !works.isAdmin(selectedDevice) {
                        WorkbenchCard(padding: 12) {
                            HStack(alignment: .top, spacing: 8) {
                                Image(systemName: "lock.circle")
                                    .font(.system(size: 15))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                Text(L("当前设备未开启管理权限，仅供查看。如需配置或同步外部来源，请在电脑端「设置 → 远程与设备」设为管理权限。", "Admin access is off for this device (read-only). Enable Admin access in Desktop → Settings → Remote & Devices to manage external sources."))
                                    .font(.system(size: 12.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                    }

                    if let error {
                        Text(error)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 4)
                    }

                    // External Task Sources
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("外部任务来源", "External Task Sources"), count: sources.count)

                        if sources.isEmpty {
                            WorkbenchCard {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(L("尚未连接外部任务源", "No external task sources connected"))
                                        .font(.system(size: 14, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(L("可在桌面端工作页接入 GitHub Issues / PR 或飞书待办，同步后将自动汇入手机看板。", "Connect GitHub Issues/PRs or Lark Tasks on Desktop to sync them automatically to mobile."))
                                        .font(.system(size: 12.5))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                        } else {
                            ForEach(sources) { source in
                                WorkbenchCard {
                                    VStack(alignment: .leading, spacing: 10) {
                                        HStack(alignment: .center, spacing: 10) {
                                            VStack(alignment: .leading, spacing: 2) {
                                                HStack(spacing: 6) {
                                                    Text(source.name)
                                                        .font(.system(size: 15, weight: .semibold))
                                                        .foregroundStyle(LeverTheme.inkPrimary)
                                                    if !source.pluginEnabled {
                                                        WorkbenchStatusPill(text: L("插件已停用", "Plugin Disabled"), tone: .attention)
                                                    } else if source.syncPending {
                                                        WorkbenchStatusPill(text: L("同步中…", "Syncing…"), showDot: true, tone: .running)
                                                    }
                                                }
                                                if let summary = source.summary, !summary.isEmpty {
                                                    Text(summary)
                                                        .font(.system(size: 12))
                                                        .foregroundStyle(LeverTheme.inkSecondary)
                                                }
                                            }
                                            Spacer()
                                            Toggle("", isOn: Binding(
                                                get: { source.enabled },
                                                set: { on in run { try await works.setSourceEnabled(selectedDevice, source, on) } }
                                            ))
                                            .labelsHidden()
                                            .tint(LeverTheme.switchTint)
                                            .disabled(!adminOnline)
                                        }

                                        if let err = source.error, !err.isEmpty {
                                            Text(err)
                                                .font(.system(size: 12))
                                                .foregroundStyle(LeverTheme.approvalAmber)
                                        }

                                        let currentProjectId = source.projectId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                                        let boundProject = currentProjectId.isEmpty ? nil : sharedProjects.first(where: { $0.id == currentProjectId })
                                        let linkedProjectAgents = currentProjectId.isEmpty ? [] : works.linkedAgents(deviceId: selectedDevice, projectId: currentProjectId)
                                        let inheritedProjectAgent = linkedProjectAgents.count == 1 ? linkedProjectAgents[0] : nil

                                        VStack(alignment: .leading, spacing: 5) {
                                            HStack(spacing: 8) {
                                                Text(L("所属项目", "Project"))
                                                    .font(.system(size: 12, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .fixedSize()
                                                Spacer(minLength: 6)
                                                Menu {
                                                    Button {
                                                        guard !currentProjectId.isEmpty else { return }
                                                        run { try await works.setSourceProject(selectedDevice, sourceId: source.id, projectId: "") }
                                                    } label: {
                                                        Label(L("不归属项目", "No Project"), systemImage: currentProjectId.isEmpty ? "checkmark" : "minus")
                                                    }
                                                    if !sharedProjects.isEmpty {
                                                        Divider()
                                                        ForEach(sharedProjects) { proj in
                                                            let isPicked = proj.id == currentProjectId
                                                            let pAgents = works.linkedAgents(deviceId: selectedDevice, projectId: proj.id)
                                                            let agentHint = pAgents.count == 1 ? " · \(pAgents[0].title ?? "Agent")" : (pAgents.count > 1 ? " · \(pAgents.count) Agents" : "")
                                                            Button {
                                                                guard !isPicked else { return }
                                                                run { try await works.setSourceProject(selectedDevice, sourceId: source.id, projectId: proj.id) }
                                                            } label: {
                                                                Label("\(proj.name)\(agentHint)", systemImage: isPicked ? "checkmark" : "folder")
                                                            }
                                                        }
                                                    }
                                                    Divider()
                                                    Button {
                                                        creatingProjectForSource = source
                                                    } label: {
                                                        Label(L("新建共享项目…", "New Shared Project…"), systemImage: "folder.badge.plus")
                                                    }
                                                } label: {
                                                    HStack(spacing: 6) {
                                                        if let proj = boundProject {
                                                            RoundedRectangle(cornerRadius: 2.5, style: .continuous)
                                                                .fill(ProjectAccentPalette.color(for: proj.id, name: proj.name))
                                                                .frame(width: 8, height: 8)
                                                            Text(proj.name)
                                                                .font(.system(size: 12.5, weight: .medium))
                                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                                .lineLimit(1)
                                                        } else {
                                                            Text(L("未绑定共享项目", "Not Bound"))
                                                                .font(.system(size: 12.5))
                                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                        }
                                                        if adminOnline {
                                                            Image(systemName: "chevron.up.chevron.down")
                                                                .font(.system(size: 9.5, weight: .semibold))
                                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                        }
                                                    }
                                                    .padding(.horizontal, 10)
                                                    .frame(height: 30)
                                                    .background(LeverTheme.surfaceInset, in: Capsule())
                                                }
                                                .disabled(!adminOnline)
                                                .opacity(adminOnline ? 1 : 0.65)
                                            }
                                            if let inherited = inheritedProjectAgent {
                                                HStack(spacing: 5) {
                                                    Circle()
                                                        .fill(LeverTheme.runningEmerald)
                                                        .frame(width: 5.5, height: 5.5)
                                                    Text(L("已自动关联项目 Agent：\(inherited.title ?? "Agent")", "Auto-linked to project Agent: \(inherited.title ?? "Agent")"))
                                                        .font(.system(size: 11.5))
                                                        .foregroundStyle(LeverTheme.inkSecondary)
                                                }
                                            } else if linkedProjectAgents.count > 1 {
                                                Text(L("该项目关联了 \(linkedProjectAgents.count) 个 Agent，可在下方按需指定默认 Agent。", "This project has \(linkedProjectAgents.count) linked Agents. Pick a default Agent below if needed."))
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            } else if boundProject != nil {
                                                Text(L("同步需求将自动归入该共享项目，在 Agent 绑定此项目后将自动联动。", "Synced items join this shared project and auto-link once an Agent uses it."))
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            } else {
                                                Text(L("与 Agent 共享目录 Scope 一致；绑定后单 Agent 项目自动继承负责人。", "Shared with Agent Scope; binding auto-links when a single Agent owns the project."))
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }
                                        }

                                        VStack(alignment: .leading, spacing: 5) {
                                            HStack(spacing: 8) {
                                                Text(L("同步后进入", "Intake"))
                                                    .font(.system(size: 12, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .fixedSize()
                                                MonochromeSegmentedControl(
                                                    options: [("triage", L("先入待分诊", "Triage")), ("todo", L("直接入待办", "To Do")), ("auto_assign", L("自动指派", "Auto-Assign"))],
                                                    selection: Binding(
                                                        get: {
                                                            if source.intakeMode == "todo" || source.intakeMode == "auto_assign" {
                                                                return source.intakeMode!
                                                            }
                                                            return "triage"
                                                        },
                                                        set: { mode in
                                                            guard mode != (source.intakeMode ?? "triage") else { return }
                                                            run { try await works.setSourceIntakeMode(selectedDevice, source, mode) }
                                                        }
                                                    )
                                                )
                                                .disabled(!adminOnline)
                                                .opacity(adminOnline ? 1 : 0.5)
                                            }
                                            Text(L("选择先进入「需处理」待确认，避免无关同步项直接涌入看板。", "Send new synced items to Triage first so noise stays off your active board."))
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }

                                        let rawDefaultId = source.defaultAgentId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                                        let matchedDefault = rawDefaultId.isEmpty ? nil : works.agentRecord(selectedDevice, rawDefaultId)
                                        let defaultAgent = matchedDefault?.archived == true ? nil : matchedDefault
                                        let archivedDefault = !rawDefaultId.isEmpty && defaultAgent == nil
                                        VStack(alignment: .leading, spacing: 5) {
                                            HStack(spacing: 8) {
                                                Text(L("默认 Agent", "Default Agent"))
                                                    .font(.system(size: 12, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                                    .fixedSize()
                                                Spacer(minLength: 6)
                                                Button {
                                                    Haptics.light()
                                                    editingDefaultAgentSource = source
                                                } label: {
                                                    HStack(spacing: 6) {
                                                        if let rec = defaultAgent {
                                                            AgentAvatarView(
                                                                name: rec.title ?? "AG",
                                                                avatar: rec.avatar,
                                                                avatarSpec: rec.avatarSpec,
                                                                deviceId: selectedDevice,
                                                                store: works.store,
                                                                seed: rec.id,
                                                                size: 18
                                                            )
                                                            Text(rec.title ?? "Agent")
                                                                .font(.system(size: 12.5, weight: .medium))
                                                                .foregroundStyle(LeverTheme.inkPrimary)
                                                                .lineLimit(1)
                                                        } else if archivedDefault {
                                                            Text(L("原默认已归档", "Previous Archived"))
                                                                .font(.system(size: 12.5, weight: .medium))
                                                                .foregroundStyle(LeverTheme.approvalAmber)
                                                        } else if let inherited = inheritedProjectAgent {
                                                            AgentAvatarView(
                                                                name: inherited.title ?? "AG",
                                                                avatar: inherited.avatar,
                                                                avatarSpec: inherited.avatarSpec,
                                                                deviceId: selectedDevice,
                                                                store: works.store,
                                                                seed: inherited.id,
                                                                size: 18
                                                            )
                                                            Text(L("跟随项目（\(inherited.title ?? "Agent")）", "Follow Project (\(inherited.title ?? "Agent"))"))
                                                                .font(.system(size: 12.5, weight: .medium))
                                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                                .lineLimit(1)
                                                        } else {
                                                            Text(L("未指定", "None"))
                                                                .font(.system(size: 12.5))
                                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                        }
                                                        if adminOnline {
                                                            Image(systemName: "chevron.right")
                                                                .font(.system(size: 10.5, weight: .semibold))
                                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                        }
                                                    }
                                                    .padding(.horizontal, 10)
                                                    .frame(height: 30)
                                                    .background(LeverTheme.surfaceInset, in: Capsule())
                                                }
                                                .buttonStyle(.plain)
                                                .disabled(!adminOnline)
                                                .opacity(adminOnline ? 1 : 0.65)
                                            }
                                            Text(
                                                archivedDefault
                                                    ? L("原默认 Agent 已归档或不可用，请重新选择或清除。", "The previous default Agent is archived or unavailable. Choose another or clear it.")
                                                    : (defaultAgent == nil && inheritedProjectAgent != nil
                                                        ? L("已自动跟随项目绑定的 Agent；仅在需要指定其他 Agent 时覆盖。", "Automatically follows the project's Agent; pick here only to override.")
                                                        : L("派发该来源任务时自动预选，派发前仍可临时改选。", "Preselected when dispatching tasks from this source. Can still be changed per task."))
                                            )
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(archivedDefault ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                                        }

                                        HStack(spacing: 8) {
                                            if let ts = source.lastSyncedAt, ts > 0 {
                                                let syncedRelative = Date(timeIntervalSince1970: Double(ts) / 1000)
                                                    .formatted(Date.RelativeFormatStyle(presentation: .named, locale: AppLocalization.shared.locale))
                                                Text(L("上次同步 \(syncedRelative)", "Synced \(syncedRelative)"))
                                                    .font(.system(size: 11.5))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }
                                            Spacer()
                                            if adminOnline {
                                                LiquidGlassGroup(spacing: 8) {
                                                    HStack(spacing: 8) {
                                                        LiquidGlassCapsuleButton(
                                                            title: L("立即同步", "Sync Now"),
                                                            systemImage: "arrow.triangle.2.circlepath",
                                                            size: .xs,
                                                            isLoading: source.syncPending
                                                        ) {
                                                            run { try await works.syncSource(selectedDevice, source) }
                                                        }
                                                        .disabled(source.syncPending)

                                                        LiquidGlassCapsuleButton(title: L("移除", "Remove"), size: .xs, role: .destructive) {
                                                            run { try await works.deleteSource(selectedDevice, source) }
                                                        }
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("外部任务来源", "External Sources"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) { dismiss() }
                        .fontWeight(.semibold)
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .onAppear {
                selectedDevice = initialDevice ?? devices.first(where: { works.isAdmin($0.id) })?.id ?? devices.first?.id ?? ""
            }
            .sheet(item: $editingDefaultAgentSource) { source in
                let linked = (source.projectId ?? "").isEmpty
                    ? []
                    : works.linkedAgents(deviceId: selectedDevice, projectId: source.projectId!)
                WorksAgentPickerSheet(
                    works: works,
                    deviceId: selectedDevice,
                    title: L("默认 Agent · \(source.name)", "Default Agent · \(source.name)"),
                    selectedAgentId: source.defaultAgentId,
                    recommendedAgentId: linked.first?.id,
                    recommendedLabel: linked.isEmpty ? nil : L("同项目", "Same Project"),
                    allowClear: true,
                    clearLabel: linked.count == 1
                        ? L("跟随项目（\(linked[0].title ?? "Agent")）", "Follow Project (\(linked[0].title ?? "Agent"))")
                        : L("不指定（清除默认）", "None (Clear Default)"),
                    showLoadTelemetry: false
                ) { nextId in
                    let prev = source.defaultAgentId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                    let next = nextId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                    guard prev != next else { return }
                    run {
                        try await works.setSourceDefaultAgent(selectedDevice, sourceId: source.id, agentId: nextId)
                    }
                }
            }
            .sheet(item: $creatingProjectForSource) { source in
                CreateProjectSheet(works: works, deviceId: selectedDevice) { created in
                    run {
                        try await works.setSourceProject(selectedDevice, sourceId: source.id, projectId: created.id)
                    }
                }
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }

    private func run(_ op: @escaping () async throws -> Void) {
        Task {
            do { try await op(); error = nil } catch { self.error = error.localizedDescription }
        }
    }
}

extension BoardTask.Status {
    var label: String {
        switch self {
        case .unconfirmed: L("待确认", "Unconfirmed")
        case .todo: L("待办", "To Do")
        case .running: L("进行中", "In Progress")
        case .attention: L("需处理", "Needs Attention")
        case .review: L("待验收", "Ready for Review")
        case .done: L("已完成", "Done")
        case .closed: L("已归档", "Archived")
        }
    }

    var pillTone: StatusPillTone {
        switch self {
        case .running: .running
        case .attention, .review, .unconfirmed: .attention
        case .done, .closed, .todo: .neutral
        }
    }
}

struct TaskStatusDot: View {
    let status: BoardTask.Status
    var body: some View {
        Circle()
            .strokeBorder(color, lineWidth: status == .todo || status == .unconfirmed ? 1.5 : 0)
            .background(Circle().fill(status == .todo || status == .unconfirmed ? .clear : color))
            .frame(width: 10, height: 10)
            .padding(.top, 5)
    }
    private var color: Color {
        switch status {
        case .running: LeverTheme.runningEmerald
        case .attention, .review, .unconfirmed: LeverTheme.approvalAmber
        case .done, .closed, .todo: LeverTheme.inkTertiary
        }
    }
}

struct NoteRoute: Hashable, Identifiable {
    let deviceId: String
    let noteId: String
    var id: String { "\(deviceId)|\(noteId)" }
}

struct EditingWorkItem: Identifiable {
    let deviceId: String
    let item: Issue?
    var initialProject: String = ""
    var id: String { item?.id ?? "new:\(deviceId):\(initialProject)" }
}

/// Isolates `chromeState.selection` observation for board batch-selection controls so
/// switching Overview <-> Projects <-> Notes never invalidates `WorksView.body`.
private struct WorksBoardBatchOverlayGate<Bar: View>: View {
    var chromeState: WorkbenchTabChromeState<WorksSection>
    @Binding var isSelectingBoard: Bool
    @Binding var selectedBoardIds: Set<String>
    @ViewBuilder let bar: () -> Bar

    var body: some View {
        ZStack {
            if chromeState.selection == .overview && isSelectingBoard {
                bar()
            }
        }
        .onChange(of: chromeState.selection) { _, _ in
            if isSelectingBoard {
                isSelectingBoard = false
                selectedBoardIds.removeAll()
            }
        }
    }
}

/// Defers warming the TipTap `WKWebView` until the user actually switches to the Notes tab
/// (and after the horizontal slide transition completes), eliminating cold `WKWebView` hitches
/// when first switching to the Works (Board) tab while preserving 2-tab scroll state.
private struct WorksNotesWebViewWarmer: View {
    var chromeState: WorkbenchTabChromeState<WorksSection>
    let store: LeverStore
    @Environment(\.colorScheme) private var scheme

    var body: some View {
        Color.clear
            .allowsHitTesting(false)
            .task(id: "\(chromeState.selection == .notes)|\(scheme == .dark)") {
                guard chromeState.selection == .notes else { return }
                try? await Task.sleep(for: .milliseconds(380))
                guard !Task.isCancelled else { return }
                NotesListView.warmEditorPoolIfNeeded(store: store, isDark: scheme == .dark)
            }
    }
}
