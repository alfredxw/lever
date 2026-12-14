import SwiftUI

private enum WorksSection: String, CaseIterable, Identifiable {
    case board
    case inbox
    case notes
    var id: String { rawValue }
}

private enum InboxTab: String, CaseIterable, Identifiable {
    case pending
    case snoozed
    var id: String { rawValue }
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

private struct QueueQuickTarget: Identifiable {
    let metric: AgentQueueMetric
    var id: String { metric.id }
}

/// Works across every paired device: Desktop-aligned Inbox triage, Agent Queue Dock, Saved Board Views, Notes, and Task Sources.
struct WorksView: View {
    @Bindable var works: WorksStore
    var searchPresentation: SearchPresentationState
    let onOpenNote: (NoteRoute) -> Void

    @State private var chromeState = WorkbenchTabChromeState(initial: WorksSection.board)
    @State private var tabStripHeight: CGFloat = 40
    @State private var notesSwipeCoordinator = SwipeRowCoordinator()
    @State private var inboxTab: InboxTab = .pending
    @State private var inboxReasonFilter: InboxReason? = nil
    @State private var isSelectingInbox = false
    @State private var selectedInboxIds: Set<String> = []
    @State private var isSelectingBoard = false
    @State private var selectedBoardIds: Set<String> = []
    @State private var snoozeTarget: SnoozeTarget?
    @State private var bulkArchiveConfirm: BulkArchiveConfirmation?
    @State private var nowTick = Date()

    @State private var selected: BoardTask?
    @State private var dispatchingTask: BoardTask?
    @State private var editingItem: EditingWorkItem?
    @State private var editingView: EditingTaskView?
    @State private var showingManage = false
    @State private var showingAccessGuide = false
    @State private var quickQueueTarget: QueueQuickTarget?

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
        let inboxItems = works.sortedInboxTasks(allTasks, now: now)
        let snoozedItems = works.sortedSnoozedTasks(allTasks, now: now)
        let pendingTriageCount = allTasks.filter { $0.status == .unconfirmed && !$0.isTaskSnoozed(now: now) }.count
        let boardTasksList = filteredBoardTasks(from: allTasks, now: now)
        let urgentInbox = inboxItems.contains { $0.reason == .request || $0.reason == .attention || $0.reason == .deadline || $0.reason == .snoozed }
        let consumingCount = allTasks.filter { $0.status == .running || $0.status == .queued }.count
        let tabItems: [SegmentedOptionItem<WorksSection>] = [
            SegmentedOptionItem(
                value: WorksSection.board,
                title: L("看板", "Board"),
                badge: consumingCount,
                badgeTone: .running
            ),
            SegmentedOptionItem(
                value: WorksSection.inbox,
                title: L("需处理", "Triage"),
                badge: inboxItems.count,
                badgeTone: urgentInbox ? .attention : .neutral
            ),
            SegmentedOptionItem(
                value: WorksSection.notes,
                title: L("笔记", "Notes")
            ),
        ]

        ZStack(alignment: .top) {
            HorizontalTabPager(chromeState: chromeState) {
                boardScrollView(
                    boardTasks: boardTasksList,
                    pendingTriageCount: pendingTriageCount,
                    now: now
                )
                    .containerRelativeFrame(.horizontal)
                    .id(WorksSection.board)

                inboxScrollView(
                    allInbox: inboxItems,
                    allSnoozed: snoozedItems,
                    now: now
                )
                    .containerRelativeFrame(.horizontal)
                    .id(WorksSection.inbox)

                NotesListView(
                    works: works,
                    devices: scopedDevices,
                    topContentPadding: tabStripHeight,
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
        .sheet(item: $quickQueueTarget) { target in
            AgentQueueQuickSheet(works: works, metric: target.metric)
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
        .overlay(alignment: .bottom) {
            VStack(spacing: 8) {
                if chromeState.selection == .inbox && isSelectingInbox {
                    inboxBatchBar(allInbox: inboxItems, allSnoozed: snoozedItems)
                } else if chromeState.selection == .board && isSelectingBoard {
                    boardBatchBar(boardTasks: boardTasksList)
                }
                noticeBanner
            }
        }
        .onChange(of: chromeState.selection) { _, _ in
            if isSelectingInbox {
                isSelectingInbox = false
                selectedInboxIds.removeAll()
            }
            if isSelectingBoard {
                isSelectingBoard = false
                selectedBoardIds.removeAll()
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
        .onChange(of: works.tasks.count) { _, _ in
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
            if works.canEditNotes(dev) {
                Button {
                    let note = works.createNote(dev, title: L("未命名笔记", "Untitled Note"))
                    onOpenNote(NoteRoute(deviceId: dev, noteId: note.id))
                } label: {
                    Label(L("新建工作笔记", "New Note"), systemImage: "square.and.pencil")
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

    // MARK: - Section 1: Inbox (Reason-Classified Triage + Snoozed Tab + Batch Clear)

    private func displayedInboxTasks(
        allInbox: [(task: BoardTask, reason: InboxReason)],
        allSnoozed: [BoardTask]
    ) -> [BoardTask] {
        if inboxTab == .snoozed { return allSnoozed }
        let effectiveReason = inboxReasonFilter.flatMap { reason in
            allInbox.contains(where: { $0.reason == reason }) ? reason : nil
        }
        return effectiveReason.map { reason in
            allInbox.filter { $0.reason == reason }.map(\.task)
        } ?? allInbox.map(\.task)
    }

    private func inboxScrollView(
        allInbox: [(task: BoardTask, reason: InboxReason)],
        allSnoozed: [BoardTask],
        now: Date
    ) -> some View {
        let counts = Dictionary(grouping: allInbox, by: \.reason).mapValues(\.count)
        let activeReasons = InboxReason.allCases.filter { (counts[$0] ?? 0) > 0 }
        let effectiveReason = inboxReasonFilter.flatMap { (counts[$0] ?? 0) > 0 ? $0 : nil }
        let displayedInbox = effectiveReason.map { reason in allInbox.filter { $0.reason == reason } } ?? allInbox
        let showSnoozedTab = !allSnoozed.isEmpty || inboxTab == .snoozed
        let currentVisibleTasks = inboxTab == .snoozed ? allSnoozed : displayedInbox.map(\.task)
        let editableVisible = currentVisibleTasks.filter { works.canEditWorks($0.deviceId) }
        let unconfirmedEditable = displayedInbox.map(\.task).filter { $0.status == .unconfirmed && works.canEditWorks($0.deviceId) }
        let selectedEditableCount = editableVisible.filter { selectedInboxIds.contains($0.id) }.count

        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                if showSnoozedTab {
                    MonochromeSegmentedControl(
                        options: [
                            (InboxTab.pending, L("待处理 \(allInbox.count)", "Pending \(allInbox.count)")),
                            (InboxTab.snoozed, L("已暂缓 \(allSnoozed.count)", "Snoozed \(allSnoozed.count)")),
                        ],
                        selection: Binding(
                            get: { inboxTab },
                            set: { next in
                                inboxTab = next
                                isSelectingInbox = false
                                selectedInboxIds.removeAll()
                            }
                        )
                    )
                    .padding(.horizontal, 16)
                }

                if inboxTab == .pending && activeReasons.count > 1 {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 6) {
                            filterCapsule(
                                title: L("全部", "All"),
                                count: allInbox.count,
                                selected: effectiveReason == nil
                            ) {
                                inboxReasonFilter = nil
                                selectedInboxIds.removeAll()
                            }
                            ForEach(activeReasons) { reason in
                                filterCapsule(
                                    title: reason.label,
                                    count: counts[reason] ?? 0,
                                    selected: effectiveReason == reason
                                ) {
                                    inboxReasonFilter = (effectiveReason == reason) ? nil : reason
                                    selectedInboxIds.removeAll()
                                }
                            }
                        }
                        .padding(.horizontal, 16)
                    }
                    .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
                }

                if !currentVisibleTasks.isEmpty {
                    HStack(spacing: 8) {
                        if isSelectingInbox {
                            let allSelected = !editableVisible.isEmpty && selectedEditableCount == editableVisible.count
                            Button {
                                Haptics.light()
                                if allSelected {
                                    selectedInboxIds.removeAll()
                                } else {
                                    selectedInboxIds = Set(editableVisible.map(\.id))
                                }
                            } label: {
                                HStack(spacing: 6) {
                                    Image(systemName: allSelected ? "checkmark.circle.fill" : (selectedEditableCount > 0 ? "minus.circle.fill" : "circle"))
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(selectedEditableCount > 0 ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                    Text(selectedEditableCount > 0 ? L("已选 \(selectedEditableCount) 项", "\(selectedEditableCount) selected") : L("全选 (\(editableVisible.count))", "Select All (\(editableVisible.count))"))
                                        .font(.system(size: 12.5, weight: .medium).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                }
                            }
                            .buttonStyle(.plain)
                        } else {
                            Text(
                                inboxTab == .snoozed
                                    ? L("到期后自动回到「待处理」", "Returns to Pending automatically when due")
                                    : L("\(currentVisibleTasks.count) 项待处理", "\(currentVisibleTasks.count) pending")
                            )
                            .font(.system(size: 12).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                        }

                        Spacer(minLength: 4)

                        if !editableVisible.isEmpty {
                            LiquidGlassCapsuleButton(
                                title: isSelectingInbox ? L("完成", "Done") : L("批量", "Select"),
                                systemImage: isSelectingInbox ? nil : "checklist",
                                size: .xs
                            ) {
                                withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                                    isSelectingInbox.toggle()
                                    if !isSelectingInbox { selectedInboxIds.removeAll() }
                                }
                            }

                            if !isSelectingInbox {
                                Menu {
                                    if inboxTab == .pending {
                                        if !unconfirmedEditable.isEmpty {
                                            Button {
                                                works.applyBatchWorkflowWithUndo(unconfirmedEditable, action: "accept")
                                            } label: {
                                                Label(L("全部收下待确认 (\(unconfirmedEditable.count))", "Accept All Unconfirmed (\(unconfirmedEditable.count))"), systemImage: "checkmark.circle")
                                            }
                                            Button(role: .destructive) {
                                                requestBulkArchive(
                                                    title: L("归档全部 \(unconfirmedEditable.count) 项待确认？", "Archive all \(unconfirmedEditable.count) unconfirmed items?"),
                                                    message: L("这些待确认项将被归档，不再出现在「需处理」中（10 秒内可撤销）。", "These unconfirmed items will be archived and removed from Triage (undoable for 10s)."),
                                                    targets: unconfirmedEditable
                                                )
                                            } label: {
                                                Label(L("归档全部待确认 (\(unconfirmedEditable.count))", "Archive All Unconfirmed (\(unconfirmedEditable.count))"), systemImage: "archivebox")
                                            }
                                            Divider()
                                        }
                                        Button(role: .destructive) {
                                            requestBulkArchive(
                                                title: L("归档当前全部 \(editableVisible.count) 项？", "Archive all \(editableVisible.count) items?"),
                                                message: L("当前列表中的工作项将全部归档，原始外部记录与对话历史会保留（10 秒内可撤销）。", "All items in this list will be archived. External records and conversations are kept (undoable for 10s)."),
                                                targets: editableVisible
                                            )
                                        } label: {
                                            Label(L("归档当前全部 (\(editableVisible.count))", "Archive All Listed (\(editableVisible.count))"), systemImage: "archivebox")
                                        }
                                    } else {
                                        Button {
                                            works.applyBatchWorkflowWithUndo(editableVisible, action: "unsnooze")
                                        } label: {
                                            Label(L("唤回全部已暂缓 (\(editableVisible.count))", "Unsnooze All (\(editableVisible.count))"), systemImage: "bell")
                                        }
                                        Divider()
                                        Button(role: .destructive) {
                                            requestBulkArchive(
                                                title: L("归档全部 \(editableVisible.count) 项已暂缓？", "Archive all \(editableVisible.count) snoozed items?"),
                                                message: L("这些已暂缓项将被直接归档（10 秒内可撤销）。", "These snoozed items will be archived immediately (undoable for 10s)."),
                                                targets: editableVisible
                                            )
                                        } label: {
                                            Label(L("归档全部已暂缓 (\(editableVisible.count))", "Archive All Snoozed (\(editableVisible.count))"), systemImage: "archivebox")
                                        }
                                    }
                                } label: {
                                    Image(systemName: "ellipsis.circle")
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 28, height: 28)
                                        .contentShape(Circle())
                                }
                                .accessibilityLabel(L("批量清理选项", "Bulk cleanup options"))
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                }

                if inboxTab == .snoozed {
                    if allSnoozed.isEmpty {
                        snoozedEmptyView
                            .padding(.top, 44)
                            .padding(.horizontal, 20)
                    } else {
                        ForEach(allSnoozed) { task in
                            let canSelect = works.canEditWorks(task.deviceId)
                            InboxTaskCard(
                                works: works,
                                task: task,
                                mode: .snoozed,
                                now: now,
                                showDevice: devices.count > 1 && deviceFilter == nil,
                                isSelecting: isSelectingInbox,
                                isSelected: selectedInboxIds.contains(task.id),
                                onTap: {
                                    if isSelectingInbox {
                                        guard canSelect else { return }
                                        toggleInboxSelection(task.id)
                                    } else {
                                        selected = task
                                    }
                                },
                                onDispatch: { dispatchingTask = task },
                                onSnooze: { openSingleSnooze(task) },
                                onStartSelect: {
                                    guard canSelect else { return }
                                    isSelectingInbox = true
                                    selectedInboxIds = [task.id]
                                }
                            )
                            .padding(.horizontal, 16)
                        }
                    }
                } else if displayedInbox.isEmpty {
                    inboxEmptyView
                        .padding(.top, 44)
                        .padding(.horizontal, 20)
                } else {
                    ForEach(displayedInbox, id: \.task.id) { entry in
                        let canSelect = works.canEditWorks(entry.task.deviceId)
                        InboxTaskCard(
                            works: works,
                            task: entry.task,
                            mode: .pending(entry.reason),
                            now: now,
                            showDevice: devices.count > 1 && deviceFilter == nil,
                            isSelecting: isSelectingInbox,
                            isSelected: selectedInboxIds.contains(entry.task.id),
                            onTap: {
                                if isSelectingInbox {
                                    guard canSelect else { return }
                                    toggleInboxSelection(entry.task.id)
                                } else {
                                    selected = entry.task
                                }
                            },
                            onDispatch: { dispatchingTask = entry.task },
                            onSnooze: { openSingleSnooze(entry.task) },
                            onStartSelect: {
                                guard canSelect else { return }
                                isSelectingInbox = true
                                selectedInboxIds = [entry.task.id]
                            }
                        )
                        .padding(.horizontal, 16)
                    }
                }
            }
            .padding(.top, tabStripHeight + 2)
            .padding(.bottom, isSelectingInbox ? 92 : 28)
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
            chromeState.updateScrollY(clampedY, for: .inbox)
        }
        .refreshable { await works.refresh(forceReconnect: true) }
    }

    private var snoozedEmptyView: some View {
        VStack(spacing: 12) {
            Image(systemName: "alarm")
                .font(.system(size: 32, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)

            Text(L("暂无暂缓中的工作项", "No snoozed tasks"))
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            Text(L("暂时不需要处理的任务可以一键暂缓，到期后会自动回到「待处理」提醒你。", "Snooze tasks you don't need right now—they'll return to Pending automatically when due."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 12)

            LiquidGlassCapsuleButton(title: L("返回待处理", "Back to Pending"), systemImage: "tray", size: .sm) {
                inboxTab = .pending
            }
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
    }

    private func toggleInboxSelection(_ id: String) {
        Haptics.light()
        if selectedInboxIds.contains(id) {
            selectedInboxIds.remove(id)
        } else {
            selectedInboxIds.insert(id)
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
        inboxTab = .pending
        inboxReasonFilter = .unconfirmed
        isSelectingBoard = false
        selectedBoardIds.removeAll()
        isSelectingInbox = false
        selectedInboxIds.removeAll()
        chromeState.select(.inbox, animated: true)
    }

    @ViewBuilder
    private func inboxBatchBar(
        allInbox: [(task: BoardTask, reason: InboxReason)],
        allSnoozed: [BoardTask]
    ) -> some View {
        let visible = displayedInboxTasks(allInbox: allInbox, allSnoozed: allSnoozed)
        let selected = visible.filter { selectedInboxIds.contains($0.id) && works.canEditWorks($0.deviceId) }
        let unconfirmedSelected = selected.filter { $0.status == .unconfirmed }
        let snoozableSelected = selected.filter { $0.canSnooze }

        if !selected.isEmpty {
            batchActionShelf(count: selected.count) {
                if inboxTab == .snoozed {
                    LiquidGlassProminentButton(title: L("唤回", "Wake"), systemImage: "bell", size: .xs) {
                        works.applyBatchWorkflowWithUndo(selected, action: "unsnooze")
                        isSelectingInbox = false
                        selectedInboxIds.removeAll()
                    }
                    LiquidGlassCapsuleButton(title: L("调时", "Reschedule"), systemImage: "alarm", size: .xs) {
                        snoozeTarget = SnoozeTarget(
                            title: L("批量调整暂缓 (\(selected.count) 项)", "Adjust Snooze (\(selected.count))"),
                            currentSnoozedUntil: nil,
                            tasks: selected,
                            onApplied: {
                                isSelectingInbox = false
                                selectedInboxIds.removeAll()
                            }
                        )
                    }
                    .accessibilityLabel(L("调整暂缓时间", "Adjust snooze time"))
                    LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                        works.applyBatchWorkflowWithUndo(selected, action: "close")
                        isSelectingInbox = false
                        selectedInboxIds.removeAll()
                    }
                } else {
                    if !unconfirmedSelected.isEmpty {
                        LiquidGlassProminentButton(title: L("收下", "Accept"), systemImage: "checkmark", size: .xs) {
                            works.applyBatchWorkflowWithUndo(unconfirmedSelected, action: "accept")
                            isSelectingInbox = false
                            selectedInboxIds.removeAll()
                        }
                    }
                    if !snoozableSelected.isEmpty {
                        LiquidGlassCapsuleButton(title: L("暂缓", "Snooze"), systemImage: "alarm", size: .xs) {
                            snoozeTarget = SnoozeTarget(
                                title: L("批量暂缓 \(snoozableSelected.count) 项", "Snooze \(snoozableSelected.count) Items"),
                                currentSnoozedUntil: nil,
                                tasks: snoozableSelected,
                                onApplied: {
                                    isSelectingInbox = false
                                    selectedInboxIds.removeAll()
                                }
                            )
                        }
                    }
                    LiquidGlassCapsuleButton(title: L("归档", "Archive"), systemImage: "archivebox", size: .xs) {
                        works.applyBatchWorkflowWithUndo(selected, action: "close")
                        isSelectingInbox = false
                        selectedInboxIds.removeAll()
                    }
                }
            } onClear: {
                isSelectingInbox = false
                selectedInboxIds.removeAll()
            }
        }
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

    private var inboxEmptyView: some View {
        VStack(spacing: 12) {
            Image(systemName: "checkmark.circle")
                .font(.system(size: 34, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)

            Text(L("目前没有需要你处理的事项", "All caught up"))
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            Text(L("当 Agent 等待审批或提问、执行异常、交付待验收或任务即将截止时，会集中出现在这里。", "Approvals, questions, failed runs, items ready for review, and upcoming deadlines appear here."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 12)

            LiquidGlassGroup(spacing: 10) {
                HStack(spacing: 10) {
                    LiquidGlassCapsuleButton(title: L("查看全部看板", "View Board"), systemImage: "rectangle.split.3x1", size: .sm) {
                        chromeState.select(.board, animated: true)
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
            .padding(.top, 4)
        }
        .frame(maxWidth: .infinity)
    }

    // MARK: - Section 2: Board (Agent Queue Dock + Saved Views + Grouped Cards)

    private func boardScrollView(
        boardTasks: [BoardTask],
        pendingTriageCount: Int,
        now: Date
    ) -> some View {
        let groups = groupedSections(boardTasks, by: effectiveGroup)
        let hasEditableBoardTasks = boardTasks.contains { works.canEditWorks($0.deviceId) }

        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 14) {
                boardControlsBar(
                    pendingTriageCount: pendingTriageCount,
                    hasEditableTasks: hasEditableBoardTasks
                )

                if !queueMetrics.isEmpty {
                    agentQueueDockStrip
                }

                if groups.isEmpty {
                    boardEmptyView(pendingTriageCount: pendingTriageCount)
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
                                VStack(spacing: 0) {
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
            chromeState.updateScrollY(clampedY, for: .board)
        }
        .refreshable { await works.refresh(forceReconnect: true) }
    }

    private func boardControlsBar(pendingTriageCount: Int, hasEditableTasks: Bool) -> some View {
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

                if pendingTriageCount > 0 {
                    Button {
                        Haptics.light()
                        openTriageInbox()
                    } label: {
                        HStack(spacing: 4.5) {
                            Image(systemName: "tray")
                                .font(.system(size: 11, weight: .semibold))
                            Text(L("待分诊", "Triage"))
                                .font(.system(size: 12.5, weight: .medium))
                            Text("\(pendingTriageCount)")
                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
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
            Toggle(L("显示已完成与已归档", "Show Done & Archived"), isOn: $showDone)

            if agentFilterId != nil || !dueFilter.isEmpty || showDone {
                Button(role: .destructive) {
                    agentFilterId = nil
                    dueFilter = ""
                    showDone = false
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
                    HStack(spacing: 0) {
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
                                        slotPips(metric: metric, inverted: isFiltered)

                                        Text("\(metric.running)/\(metric.concurrency)")
                                            .font(.system(size: 10.5, weight: .medium).monospacedDigit())

                                        if metric.queued > 0 {
                                            Text(L("· +\(metric.queued)排", "· +\(metric.queued)Q"))
                                                .font(.system(size: 10.5, weight: .medium).monospacedDigit())
                                        }
                                        if metric.paused {
                                            Text(L("· 暂停", "· Paused"))
                                                .font(.system(size: 10.5, weight: .semibold))
                                                .foregroundStyle(isFiltered ? LeverTheme.canvas.opacity(0.85) : LeverTheme.approvalAmber)
                                        }
                                    }
                                    .foregroundStyle(isFiltered ? LeverTheme.canvas.opacity(0.8) : LeverTheme.inkTertiary)
                                }
                            }
                            .padding(.leading, 8)
                            .padding(.trailing, 7)
                            .padding(.vertical, 6)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)

                        Rectangle()
                            .fill(isFiltered ? LeverTheme.canvas.opacity(0.18) : LeverTheme.hairline)
                            .frame(width: 0.5, height: 22)

                        Button {
                            Haptics.light()
                            quickQueueTarget = QueueQuickTarget(metric: metric)
                        } label: {
                            Image(systemName: metric.paused ? "play.fill" : "slider.horizontal.3")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(isFiltered ? LeverTheme.canvas : (metric.paused ? LeverTheme.approvalAmber : LeverTheme.inkSecondary))
                                .frame(width: 30, height: 38)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("\(metric.name) 队列设置", "\(metric.name) queue settings"))
                    }
                    .background(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .fill(isFiltered ? LeverTheme.inkPrimary : LeverTheme.surface)
                            .overlay(
                                RoundedRectangle(cornerRadius: 12, style: .continuous)
                                    .strokeBorder(isFiltered ? Color.clear : LeverTheme.hairline, lineWidth: 0.5)
                            )
                    )
                }
            }
            .padding(.horizontal, 16)
        }
        .scrollBounceBehavior(.basedOnSize, axes: .horizontal)
    }

    private func slotPips(metric: AgentQueueMetric, inverted: Bool) -> some View {
        let count = min(max(1, metric.concurrency), 4)
        return HStack(spacing: 2.5) {
            ForEach(0..<count, id: \.self) { idx in
                let filled = idx < metric.running
                let isAttn = filled && idx < metric.attention
                Circle()
                    .fill(
                        metric.paused
                            ? LeverTheme.approvalAmber.opacity(0.75)
                            : isAttn
                                ? LeverTheme.approvalAmber
                                : filled
                                    ? LeverTheme.runningEmerald
                                    : (inverted ? LeverTheme.canvas.opacity(0.3) : LeverTheme.inkTertiary.opacity(0.28))
                    )
                    .frame(width: 5, height: 5)
            }
        }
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
                Text(L("有 \(pendingTriageCount) 项同步或提议的待分诊任务，可在「需处理」中快速筛选收下或归档。", "\(pendingTriageCount) synced or proposed items await triage. Review and accept or archive them in Triage."))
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
                        LiquidGlassCapsuleButton(title: L("查看待分诊 (\(pendingTriageCount))", "View Triage (\(pendingTriageCount))"), systemImage: "tray", size: .sm) {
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

    private let statusOrder: [BoardTask.Status] = [.unconfirmed, .attention, .review, .running, .queued, .todo, .done, .closed]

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
                        accessibilityLabel: L("队列并发与外部任务源", "Queues & external task sources"),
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
        if let qErr = task.queue?.error, !qErr.isEmpty { return qErr }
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
        let hasMeta = pBadge != nil || dlLabel != nil || snoozeLabel != nil || task.queue != nil || !task.project.isEmpty || !task.source.isEmpty || (showDevice && works.device(task.deviceId) != nil)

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

                if let pos = task.queue?.position {
                    Text(L("队列 #\(pos)", "Queue #\(pos)"))
                        .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                        .foregroundStyle(LeverTheme.runningEmerald)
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
        case .queued:
            Image(systemName: "clock.fill")
                .font(.system(size: 16, weight: .medium))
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

// MARK: - Quick Agent Queue Sheet (Desktop `TaskAgentDock` Popover Parity)

private struct AgentQueueQuickSheet: View {
    @Bindable var works: WorksStore
    let metric: AgentQueueMetric
    @Environment(\.dismiss) private var dismiss

    @State private var paused: Bool = false
    @State private var concurrency: Int = 1
    @State private var interval: Int = 0
    @State private var error: String?

    private var adminOnline: Bool {
        works.isAdmin(metric.deviceId) && works.isOnline(metric.deviceId)
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    WorkbenchCard {
                        HStack(spacing: 12) {
                            AgentAvatarView(
                                name: metric.name,
                                avatar: metric.avatar,
                                avatarSpec: metric.avatarSpec,
                                deviceId: metric.deviceId,
                                store: works.store,
                                seed: metric.agentId,
                                size: 42
                            )
                            VStack(alignment: .leading, spacing: 2) {
                                Text(metric.name)
                                    .font(.system(size: 16, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                Text(L("运行中 \(metric.running)/\(concurrency) · 排队 \(metric.queued)", "Running \(metric.running)/\(concurrency) · Queued \(metric.queued)"))
                                    .font(.system(size: 12.5).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            Spacer()
                        }
                    }

                    if !adminOnline {
                        Text(works.isAdmin(metric.deviceId) ? L("设备当前离线，连接后可调整队列参数。", "Device is offline. Queue settings can be changed when online.") : L("修改队列并发需在桌面端「远程与设备」开放管理权限。", "Changing queue concurrency requires Admin access in Desktop → Remote & Devices."))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 4)
                    }

                    WorkbenchCard {
                        VStack(alignment: .leading, spacing: 14) {
                            Toggle(isOn: Binding(
                                get: { !paused },
                                set: { autoConsume in
                                    paused = !autoConsume
                                    apply(AgentTaskQueueSettings(taskQueuePaused: paused))
                                }
                            )) {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(L("自动消费队列", "Auto-Consume Queue"))
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Text(L("暂停后排队中的任务会保留，恢复后继续按顺序执行", "Queued tasks remain waiting while paused and resume in order"))
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                            .tint(LeverTheme.switchTint)
                            .disabled(!adminOnline)

                            Divider().overlay(LeverTheme.hairline)

                            VStack(alignment: .leading, spacing: 7) {
                                Text(L("最大并发槽位", "Max Concurrency"))
                                    .font(.system(size: 13, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                MonochromeSegmentedControl(
                                    options: [1, 2, 3, 4].map { ($0, L("\($0) 并发", "\($0)")) },
                                    selection: Binding(
                                        get: { concurrency },
                                        set: { val in
                                            concurrency = val
                                            apply(AgentTaskQueueSettings(taskConcurrency: val))
                                        }
                                    )
                                )
                                .disabled(!adminOnline)
                                .opacity(adminOnline ? 1 : 0.5)
                            }

                            VStack(alignment: .leading, spacing: 7) {
                                Text(L("任务启动间隔", "Start Interval"))
                                    .font(.system(size: 13, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                MonochromeSegmentedControl(
                                    options: [(0, L("不限", "None")), (1, L("1 分", "1m")), (5, L("5 分", "5m")), (15, L("15 分", "15m")), (30, L("30 分", "30m"))],
                                    selection: Binding(
                                        get: { [0, 1, 5, 15, 30].contains(interval) ? interval : 15 },
                                        set: { val in
                                            interval = val
                                            apply(AgentTaskQueueSettings(taskStartIntervalMinutes: val))
                                        }
                                    )
                                )
                                .disabled(!adminOnline)
                                .opacity(adminOnline ? 1 : 0.5)
                            }
                        }
                    }

                    if let error {
                        Text(error)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 24)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(L("队列消费设置", "Queue Settings"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button(L("完成", "Done")) { dismiss() }
                        .fontWeight(.semibold)
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .onAppear {
                let q = works.agentQueue(metric.deviceId, metric.agentId)
                paused = q.taskQueuePaused ?? metric.paused
                concurrency = max(1, q.taskConcurrency ?? metric.concurrency)
                interval = max(0, q.taskStartIntervalMinutes ?? metric.intervalMinutes)
            }
        }
        .presentationDetents([.height(390), .large])
        .presentationDragIndicator(.visible)
    }

    private func apply(_ settings: AgentTaskQueueSettings) {
        Task {
            do {
                try await works.updateAgentQueue(metric.deviceId, agentId: metric.agentId, settings)
                error = nil
            } catch {
                self.error = error.localizedDescription
            }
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
            ("queued", L("排队中", "Queued")),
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
    @State private var error: String?

    private var devices: [DeviceInfo] { works.devices }
    private var adminOnline: Bool { works.isAdmin(selectedDevice) && works.isOnline(selectedDevice) }
    private var sources: [TaskSource] { works.works[selectedDevice]?.sources ?? [] }
    private var metrics: [AgentQueueMetric] { selectedDevice.isEmpty ? [] : works.agentQueueMetrics(for: [selectedDevice]) }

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
                                Text(L("当前设备未开启管理权限，仅供查看。如需修改队列并发或同步外部来源，请在电脑端「设置 → 远程与设备」设为管理权限。", "Admin access is off for this device (read-only). Enable Admin access in Desktop → Settings → Remote & Devices to manage queues or sources."))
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
                                            Text(archivedDefault ? L("原默认 Agent 已归档或不可用，请重新选择或清除。", "The previous default Agent is archived or unavailable. Choose another or clear it.") : L("派发该来源任务时自动预选，派发前仍可临时改选。", "Preselected when dispatching tasks from this source. Can still be changed per task."))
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

                    // Agent Task Queues
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("Agent 任务消费队列", "Agent Task Queues"), count: metrics.count)

                        if metrics.isEmpty {
                            WorkbenchCard {
                                Text(L("暂无可用 Agent", "No Agents available"))
                                    .font(.system(size: 13.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        } else {
                            ForEach(metrics) { metric in
                                WorkbenchCard {
                                    VStack(alignment: .leading, spacing: 11) {
                                        HStack(spacing: 10) {
                                            AgentAvatarView(
                                                name: metric.name,
                                                avatar: metric.avatar,
                                                avatarSpec: metric.avatarSpec,
                                                deviceId: metric.deviceId,
                                                store: works.store,
                                                seed: metric.agentId,
                                                size: 34
                                            )
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(metric.name)
                                                    .font(.system(size: 15, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                Text(L("进行中 \(metric.running)/\(metric.concurrency) · 排队 \(metric.queued)", "Running \(metric.running)/\(metric.concurrency) · Queued \(metric.queued)"))
                                                    .font(.system(size: 12).monospacedDigit())
                                                    .foregroundStyle(LeverTheme.inkSecondary)
                                            }
                                            Spacer()
                                            Toggle(L("自动消费", "Auto-Consume"), isOn: Binding(
                                                get: { !metric.paused },
                                                set: { auto in
                                                    run {
                                                        try await works.updateAgentQueue(
                                                            selectedDevice,
                                                            agentId: metric.agentId,
                                                            AgentTaskQueueSettings(taskQueuePaused: !auto)
                                                        )
                                                    }
                                                }
                                            ))
                                            .labelsHidden()
                                            .tint(LeverTheme.switchTint)
                                            .disabled(!adminOnline)
                                        }

                                        HStack(spacing: 8) {
                                            Text(L("并发", "Slots"))
                                                .font(.system(size: 12, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(minWidth: 34, alignment: .leading)
                                            MonochromeSegmentedControl(
                                                options: [1, 2, 3, 4].map { ($0, "\($0)") },
                                                selection: Binding(
                                                    get: { min(4, max(1, metric.concurrency)) },
                                                    set: { val in
                                                        run {
                                                            try await works.updateAgentQueue(
                                                                selectedDevice,
                                                                agentId: metric.agentId,
                                                                AgentTaskQueueSettings(taskConcurrency: val)
                                                            )
                                                        }
                                                    }
                                                )
                                            )
                                            .disabled(!adminOnline)
                                            .opacity(adminOnline ? 1 : 0.5)
                                        }

                                        HStack(spacing: 8) {
                                            Text(L("间隔", "Pace"))
                                                .font(.system(size: 12, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(minWidth: 34, alignment: .leading)
                                            MonochromeSegmentedControl(
                                                options: [(0, L("不限", "None")), (1, "1m"), (5, "5m"), (15, "15m"), (30, "30m")],
                                                selection: Binding(
                                                    get: { [0, 1, 5, 15, 30].contains(metric.intervalMinutes) ? metric.intervalMinutes : 15 },
                                                    set: { val in
                                                        run {
                                                            try await works.updateAgentQueue(
                                                                selectedDevice,
                                                                agentId: metric.agentId,
                                                                AgentTaskQueueSettings(taskStartIntervalMinutes: val)
                                                            )
                                                        }
                                                    }
                                                )
                                            )
                                            .disabled(!adminOnline)
                                            .opacity(adminOnline ? 1 : 0.5)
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
            .navigationTitle(L("队列与外部来源", "Queues & Sources"))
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
                WorksAgentPickerSheet(
                    works: works,
                    deviceId: selectedDevice,
                    title: L("默认 Agent · \(source.name)", "Default Agent · \(source.name)"),
                    selectedAgentId: source.defaultAgentId,
                    allowClear: true,
                    clearLabel: L("不指定（清除默认）", "None (Clear Default)"),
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
        case .queued: L("排队中", "Queued")
        case .running: L("进行中", "In Progress")
        case .attention: L("需处理", "Needs Attention")
        case .review: L("待验收", "Ready for Review")
        case .done: L("已完成", "Done")
        case .closed: L("已归档", "Archived")
        }
    }

    var pillTone: StatusPillTone {
        switch self {
        case .running, .queued: .running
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
        case .running, .queued: LeverTheme.runningEmerald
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
    var id: String { item?.id ?? "new:\(deviceId)" }
}
