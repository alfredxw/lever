import SwiftUI

/// Desktop-aligned Task Workbench Sheet (`BoardTaskDetail`):
/// - In-place property pills (Status, Assignee Avatar, Priority, Project)
/// - 1-tap Liquid Glass deadline presets + custom DatePicker
/// - Live execution telemetry + inline quick follow-up composer
/// - Context-aware floating Liquid Glass action bar
struct TaskDetailView: View {
    @Bindable var works: WorksStore
    let task: BoardTask
    let openNote: (String) -> Void
    @Environment(\.dismiss) private var dismiss

    @State private var dispatching = false
    @State private var editing: EditingWorkItem?
    @State private var showSnoozeSheet = false
    @State private var showCancelSheet = false
    @State private var showDuplicateSheet = false
    @State private var showCreateProjectSheet = false
    @State private var showCustomDatePicker = false
    @State private var customDueDate: Date = .now
    @State private var editingProjectAlert = false
    @State private var projectDraft = ""
    @State private var localNoteDraft = ""
    @State private var editingLocalNote = false
    @State private var followUpText = ""
    @State private var isSendingFollowUp = false
    @State private var followUpError: String?
    @State private var confirmDelete = false

    private var current: BoardTask {
        works.boardTasks(task.deviceId).first { $0.taskId == task.taskId } ?? task
    }
    private var editable: Bool { works.canEditWorks(task.deviceId) }
    private var canToggleCompletion: Bool { works.canMutateTaskCompletion(current) }
    private var canMutateAutomationState: Bool { works.canMutateAutomationState(current) }
    private var online: Bool { works.isOnline(task.deviceId) }
    private var workItem: Issue? { works.workItem(task.deviceId, task.taskId) }
    private var allDay: String { works.allDayTime(for: task.deviceId) }
    private var agentRec: ArchiveRecord? { works.agentRecord(task.deviceId, current.agentId) }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    heroCard

                    if current.isDecisionClosed {
                        decisionAuditCard
                    }

                    if current.isTaskSnoozed() || current.isTaskSnoozeEnded() {
                        snoozeStatusCard
                    }

                    propertiesCard

                    if editable && current.record != "automation" {
                        deadlineCard
                    }

                    if current.record != "automation" && (editable || !current.localNote.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty) {
                        localNoteCard
                    }

                    if current.execution != nil {
                        executionAndFollowUpCard
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 32)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .floatingBottomBar {
                if editable || current.execution != nil {
                    bottomActionBar
                }
            }
            .navigationTitle(L("任务详情", "Task Details"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    if editable {
                        moreMenuButton
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) { dismiss() }
                        .fontWeight(.semibold)
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
            .sheet(isPresented: $dispatching) {
                DispatchSheet(works: works, task: current)
            }
            .sheet(item: $editing) {
                WorkItemEditor(works: works, editing: $0)
            }
            .sheet(isPresented: $showSnoozeSheet) {
                TaskSnoozeSheet(
                    title: current.isTaskSnoozed() ? L("调整暂缓时间", "Adjust Snooze") : L("暂缓此工作项", "Snooze Task"),
                    currentSnoozedUntil: current.taskSnoozedUntil,
                    onSnooze: { untilMs in
                        works.applyWorkflowWithUndo(current, action: "snooze", snoozedUntil: untilMs)
                    },
                    onUnsnooze: current.isTaskSnoozed() ? {
                        works.applyWorkflowWithUndo(current, action: "unsnooze")
                    } : nil
                )
            }
            .sheet(isPresented: $showCancelSheet) {
                TaskCancelSheet(taskTitle: current.title) { reason in
                    works.cancelTask(current, reason: reason)
                }
            }
            .sheet(isPresented: $showDuplicateSheet) {
                TaskDuplicateSheet(works: works, task: current) { targetId in
                    works.markTaskDuplicate(current, of: targetId)
                }
            }
            .sheet(isPresented: $showCreateProjectSheet) {
                CreateProjectSheet(works: works, deviceId: current.deviceId) { created in
                    works.patchWorkItem(current.deviceId, id: current.taskId, project: created.name)
                }
            }
            .alert(L("设置项目标签", "Set Project Tag"), isPresented: $editingProjectAlert) {
                TextField(L("项目名称（留空清除）", "Project name (blank to clear)"), text: $projectDraft)
                Button(L("取消", "Cancel"), role: .cancel) {}
                Button(L("保存", "Save")) {
                    works.patchWorkItem(
                        current.deviceId,
                        id: current.taskId,
                        project: projectDraft.trimmingCharacters(in: .whitespacesAndNewlines)
                    )
                }
            }
            .confirmationDialog(L("从工作台删除此任务？", "Delete this task from Works?"), isPresented: $confirmDelete, titleVisibility: .visible) {
                Button(L("从工作台删除", "Delete from Works"), role: .destructive) {
                    works.workflow(current, "delete")
                    dismiss()
                }
                Button(L("取消", "Cancel"), role: .cancel) {}
            } message: {
                Text(L("原始笔记、外部记录和已有对话历史会保留。", "Source notes, external records, and existing conversations will be kept."))
            }
            .onAppear {
                localNoteDraft = current.localNote
                if let resolved = current.resolvedDueDate(allDayTime: allDay) {
                    customDueDate = resolved
                } else {
                    customDueDate = Calendar.current.date(byAdding: .day, value: 1, to: .now) ?? .now
                }
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }

    // MARK: - Hero Title & Body Card

    private var heroCard: some View {
        WorkbenchCard {
            VStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 6) {
                    WorkbenchStatusPill(
                        text: current.status.label,
                        showDot: true,
                        tone: current.status.pillTone
                    )

                    WorkbenchStatusPill(
                        text: recordBadgeLabel,
                        systemImage: recordBadgeIcon,
                        tone: .neutral
                    )

                    if works.devices.count > 1, let dev = works.device(current.deviceId) {
                        Text(dev.name)
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }

                    Spacer(minLength: 4)

                    if let item = workItem, editable, item.sourceKind != "external", item.sourceKind != "automation", item.sourceKind != "note" {
                        LiquidGlassCapsuleButton(title: L("编辑", "Edit"), systemImage: "pencil", size: .xs) {
                            editing = EditingWorkItem(deviceId: current.deviceId, item: item)
                        }
                    }
                }

                Text(current.title)
                    .font(.system(size: 18, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)

                if !current.body.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    Divider().overlay(LeverTheme.hairline)
                    MarkdownContentView(text: current.body, foreground: LeverTheme.inkSecondary)
                        .fixedSize(horizontal: false, vertical: true)
                }

                if current.noteId != nil || current.url != nil {
                    LiquidGlassGroup(spacing: 8) {
                        HStack(spacing: 8) {
                            if let noteId = current.noteId {
                                LiquidGlassCapsuleButton(
                                    title: current.noteTitle.map { L("笔记：\($0)", "Note: \($0)") } ?? L("在笔记中查看", "View in Note"),
                                    systemImage: "doc.text",
                                    size: .xs
                                ) {
                                    openNote(noteId)
                                }
                            }
                            if let urlStr = current.url, let url = URL(string: urlStr) {
                                Link(destination: url) {
                                    HStack(spacing: 4) {
                                        Image(systemName: "arrow.up.right.square")
                                            .font(.system(size: 11.5, weight: .semibold))
                                        Text(L("打开原始记录", "Open Source"))
                                            .font(.system(size: 12, weight: .medium))
                                    }
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 6)
                                    .background(LeverTheme.surfaceInset, in: Capsule())
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    private var recordBadgeLabel: String {
        switch current.record {
        case "note": return L("笔记待办", "Note To-Do")
        case "external":
            let src = current.source == "github" ? "GitHub" : (current.source == "lark-todos" ? L("飞书待办", "Lark Tasks") : current.source)
            return current.reference.isEmpty ? src : "\(src) \(current.reference)"
        case "automation": return L("自动化产出", "Automation")
        default:
            if current.createdByAgentId != nil {
                return current.status == .unconfirmed ? L("Agent 提议", "Agent Proposal") : "Agent"
            }
            return L("工作项", "Task")
        }
    }

    private var recordBadgeIcon: String {
        switch current.record {
        case "note": return "doc.text"
        case "external": return current.kind == "pr" ? "arrow.triangle.pull" : "link"
        case "automation": return "infinity"
        default: return current.createdByAgentId != nil ? "sparkles" : "checklist"
        }
    }

    // MARK: - Decision Audit Banner (Cancelled / Duplicate)

    private var decisionAuditCard: some View {
        let dupTarget = current.duplicateOfIssueId.flatMap { dupId in
            works.boardTasks(current.deviceId).first { $0.taskId == dupId }
        }
        return VStack(alignment: .leading, spacing: 9) {
            HStack(spacing: 7) {
                Image(systemName: current.isDuplicate ? "doc.on.doc" : "nosign")
                    .font(.system(size: 13.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(
                    current.isDuplicate
                        ? L("已标记为重复需求", "Marked as Duplicate")
                        : L("此需求已取消留痕", "Cancelled (Logged)")
                )
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                Spacer()
            }

            if let reason = current.decisionReason, !reason.isEmpty {
                Text(reason)
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if let dupTarget {
                Text(L("重复原需求：\(dupTarget.title)", "Duplicate of: \(dupTarget.title)"))
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(2)
            }

            if editable {
                LiquidGlassCapsuleButton(title: L("重新打开需求", "Reopen Work Item"), systemImage: "arrow.uturn.backward", size: .xs) {
                    works.reopenTask(current)
                }
            }
        }
        .padding(13)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(LeverTheme.surfaceInset)
                .overlay(RoundedRectangle(cornerRadius: 14, style: .continuous).strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
        )
    }

    // MARK: - Snooze Status Banner

    @ViewBuilder
    private var snoozeStatusCard: some View {
        let isEnded = current.isTaskSnoozeEnded()
        let untilLabel = current.taskSnoozedUntil.map { TaskSnoozePreset.formatSnoozeLabel(untilMs: $0) } ?? ""
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .top, spacing: 8) {
                Image(systemName: isEnded ? "alarm.fill" : "alarm")
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(isEnded ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                    .padding(.top, 1)
                Text(
                    isEnded
                        ? L("暂缓时间已到，请决定继续推进或再次暂缓", "Snooze ended. Move forward or snooze again.")
                        : L("已暂缓至 \(untilLabel)，到期前不显示在默认看板", "Snoozed until \(untilLabel). Hidden from default board until then.")
                )
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize(horizontal: false, vertical: true)
                Spacer(minLength: 0)
            }

            if editable {
                LiquidGlassGroup(spacing: 8) {
                    HStack(spacing: 8) {
                        if isEnded {
                            LiquidGlassProminentButton(
                                title: current.status == .unconfirmed ? L("收下待办", "Accept") : L("回到待办", "Back to To Do"),
                                systemImage: "checkmark",
                                size: .xs
                            ) {
                                let action = current.status == .unconfirmed ? "accept" : "unsnooze"
                                works.applyWorkflowWithUndo(current, action: action)
                            }
                            LiquidGlassCapsuleButton(title: L("再次暂缓", "Snooze Again"), systemImage: "alarm", size: .xs) {
                                showSnoozeSheet = true
                            }
                        } else {
                            LiquidGlassCapsuleButton(title: L("立即唤回", "Unsnooze Now"), systemImage: "bell", size: .xs) {
                                works.applyWorkflowWithUndo(current, action: "unsnooze")
                            }
                            LiquidGlassCapsuleButton(title: L("调整时间", "Change Time"), systemImage: "alarm", size: .xs) {
                                showSnoozeSheet = true
                            }
                        }
                        Spacer(minLength: 0)
                    }
                }
            }
        }
        .padding(13)
        .background(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .fill(isEnded ? LeverTheme.approvalAmberSoft : LeverTheme.surface)
                .overlay(
                    RoundedRectangle(cornerRadius: 14, style: .continuous)
                        .strokeBorder(
                            isEnded ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairline,
                            lineWidth: 0.75
                        )
                )
        )
    }

    // MARK: - In-Place Properties Grid

    private var propertiesCard: some View {
        let canPatchIssue = editable && current.record != "automation" && workItem != nil && current.execution == nil
        let canPatchProject = canPatchIssue && workItem?.sourceKind != "external" && workItem?.sourceKind != "note"

        return WorkbenchCard(padding: 0) {
            VStack(spacing: 0) {
                // Assignee Row
                HStack {
                    Label(L("负责人", "Assignee"), systemImage: "cpu")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer()
                    if canPatchIssue {
                        Menu {
                            Button {
                                works.patchWorkItem(current.deviceId, id: current.taskId, assignee: .some(nil))
                            } label: {
                                Label(L("未分配", "Unassigned"), systemImage: current.agentId == nil ? "checkmark" : "person.slash")
                            }
                            Divider()
                            ForEach(works.agents(on: current.deviceId), id: \.id) { ag in
                                Button {
                                    works.patchWorkItem(current.deviceId, id: current.taskId, assignee: .some(ag.id))
                                } label: {
                                    HStack {
                                        Text(ag.name)
                                        if current.agentId == ag.id { Image(systemName: "checkmark") }
                                    }
                                }
                            }
                        } label: {
                            assigneeValueView(interactive: true)
                        }
                    } else {
                        assigneeValueView(interactive: false)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 11)

                Divider().overlay(LeverTheme.hairline).padding(.leading, 14)

                // Priority Row
                HStack {
                    Label(L("优先级", "Priority"), systemImage: "flag")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer()
                    if canPatchIssue {
                        Menu {
                            ForEach([("", L("无优先级", "No Priority")), ("urgent", L("紧急", "Urgent")), ("high", L("高", "High")), ("medium", L("中", "Medium")), ("low", L("低", "Low"))], id: \.0) { item in
                                Button {
                                    works.patchWorkItem(current.deviceId, id: current.taskId, priority: item.0)
                                } label: {
                                    HStack {
                                        Text(item.1)
                                        if current.priority == item.0 { Image(systemName: "checkmark") }
                                    }
                                }
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Text(priorityDisplay(current.priority).label)
                                    .font(.system(size: 13.5, weight: .medium))
                                    .foregroundStyle(priorityDisplay(current.priority).color)
                                Image(systemName: "chevron.up.chevron.down")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    } else {
                        Text(priorityDisplay(current.priority).label)
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(priorityDisplay(current.priority).color)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 11)

                Divider().overlay(LeverTheme.hairline).padding(.leading, 14)

                // Project Row
                HStack {
                    Label(L("项目", "Project"), systemImage: "folder")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer()
                    if canPatchProject {
                        let projects = works.existingProjects(on: current.deviceId)
                        Menu {
                            if !current.project.isEmpty {
                                Button(role: .destructive) {
                                    works.patchWorkItem(current.deviceId, id: current.taskId, project: "")
                                } label: {
                                    Label(L("清除项目", "Clear Project"), systemImage: "xmark")
                                }
                            }
                            if !projects.isEmpty {
                                Section(L("已有项目", "Existing Projects")) {
                                    ForEach(projects, id: \.self) { proj in
                                        Button {
                                            works.patchWorkItem(current.deviceId, id: current.taskId, project: proj)
                                        } label: {
                                            HStack {
                                                Text(proj)
                                                if current.project == proj { Image(systemName: "checkmark") }
                                            }
                                        }
                                    }
                                }
                            }
                            if works.isAdmin(current.deviceId) && works.isOnline(current.deviceId) {
                                Button {
                                    showCreateProjectSheet = true
                                } label: {
                                    Label(L("新建项目（共享 Scope）…", "New Project (Shared Scope)…"), systemImage: "folder.badge.plus")
                                }
                            }
                            Button {
                                projectDraft = current.project
                                editingProjectAlert = true
                            } label: {
                                Label(L("输入自定义标签…", "Enter Custom Tag…"), systemImage: "pencil")
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Text(current.project.isEmpty ? L("未归项目", "No Project") : "#\(current.project)")
                                    .font(.system(size: 13.5, weight: .medium))
                                    .foregroundStyle(current.project.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                                Image(systemName: "chevron.up.chevron.down")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    } else {
                        Text(current.project.isEmpty ? L("未归项目", "No Project") : "#\(current.project)")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(current.project.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                    }
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 11)
            }
        }
    }

    private func assigneeValueView(interactive: Bool) -> some View {
        HStack(spacing: 6) {
            if let rec = agentRec {
                AgentAvatarView(
                    name: rec.title ?? "AG",
                    avatar: rec.avatar,
                    avatarSpec: rec.avatarSpec,
                    deviceId: current.deviceId,
                    store: works.store,
                    seed: rec.id,
                    size: 20
                )
                Text(rec.title ?? "Agent")
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
            } else {
                Text(L("未分配", "Unassigned"))
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            if interactive {
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
        }
    }

    private func priorityDisplay(_ p: String) -> (label: String, color: Color) {
        switch p {
        case "urgent": (L("紧急", "Urgent"), LeverTheme.unreadRed)
        case "high": (L("高", "High"), LeverTheme.approvalAmber)
        case "medium": (L("中", "Medium"), LeverTheme.inkPrimary)
        case "low": (L("低", "Low"), LeverTheme.inkSecondary)
        default: (L("无", "None"), LeverTheme.inkTertiary)
        }
    }

    // MARK: - Smart Deadline Card (1-Tap Presets + Custom Picker)

    private var deadlineCard: some View {
        let resolved = current.resolvedDueDate(allDayTime: allDay)
        let urgency = current.deadlineUrgency(allDayTime: allDay)

        return WorkbenchCard {
            VStack(alignment: .leading, spacing: 11) {
                HStack {
                    Label(L("截止时间", "Due Date"), systemImage: "calendar.badge.clock")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    Spacer()

                    if let label = current.deadlineLabel(allDayTime: allDay) {
                        WorkbenchStatusPill(
                            text: label,
                            tone: urgency == .overdue ? .danger : (urgency == .today ? .attention : .neutral)
                        )
                    } else {
                        Text(L("未设置", "Not Set"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }

                ScrollView(.horizontal, showsIndicators: false) {
                    LiquidGlassGroup(spacing: 7) {
                        HStack(spacing: 7) {
                            LiquidGlassCapsuleButton(title: L("今天 18:00", "Today 18:00"), size: .xs) {
                                applyDeadlinePreset(.todayEvening)
                            }
                            LiquidGlassCapsuleButton(title: L("明天", "Tomorrow"), size: .xs) {
                                applyDeadlinePreset(.tomorrow)
                            }
                            LiquidGlassCapsuleButton(title: L("本周五", "This Friday"), size: .xs) {
                                applyDeadlinePreset(.thisFriday)
                            }
                            LiquidGlassCapsuleButton(title: L("下周一", "Next Monday"), size: .xs) {
                                applyDeadlinePreset(.nextMonday)
                            }
                            LiquidGlassCapsuleButton(
                                title: showCustomDatePicker ? L("收起选择", "Hide Picker") : L("自定义…", "Custom…"),
                                systemImage: "calendar",
                                size: .xs
                            ) {
                                withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                                    if let resolved { customDueDate = resolved }
                                    showCustomDatePicker.toggle()
                                }
                            }
                            if resolved != nil {
                                LiquidGlassCapsuleButton(title: L("清除", "Clear"), size: .xs, role: .destructive) {
                                    showCustomDatePicker = false
                                    works.setDeadline(current, nil)
                                }
                            }
                        }
                    }
                }

                if showCustomDatePicker {
                    Divider().overlay(LeverTheme.hairline)
                    DatePicker(
                        L("精确时间", "Date & Time"),
                        selection: $customDueDate,
                        displayedComponents: [.date, .hourAndMinute]
                    )
                    .font(.system(size: 13.5, weight: .medium))
                    .environment(\.locale, AppLocalization.shared.locale)
                    .onChange(of: customDueDate) { _, nextDate in
                        works.setDeadline(current, nextDate)
                    }
                }
            }
        }
    }

    private enum DeadlinePreset {
        case todayEvening, tomorrow, thisFriday, nextMonday
    }

    private func applyDeadlinePreset(_ preset: DeadlinePreset) {
        let cal = Calendar.current
        let now = Date()
        var target = now
        switch preset {
        case .todayEvening:
            let sixPM = cal.date(bySettingHour: 18, minute: 0, second: 0, of: now) ?? now
            target = sixPM > now ? sixPM : (cal.date(bySettingHour: 23, minute: 59, second: 0, of: now) ?? now)
        case .tomorrow:
            let tom = cal.date(byAdding: .day, value: 1, to: now) ?? now
            target = cal.date(bySettingHour: 18, minute: 0, second: 0, of: tom) ?? tom
        case .thisFriday:
            let weekday = cal.component(.weekday, from: now) // 1=Sun..6=Fri..7=Sat
            let delta = weekday <= 6 ? (6 - weekday) : 6
            let fri = cal.date(byAdding: .day, value: max(1, delta), to: now) ?? now
            target = cal.date(bySettingHour: 18, minute: 0, second: 0, of: fri) ?? fri
        case .nextMonday:
            let weekday = cal.component(.weekday, from: now) // 1=Sun, 2=Mon..7=Sat
            let daysUntilMonday = weekday == 1 ? 1 : (9 - weekday)
            let mon = cal.date(byAdding: .day, value: daysUntilMonday, to: now) ?? now
            target = cal.date(bySettingHour: 10, minute: 0, second: 0, of: mon) ?? mon
        }
        customDueDate = target
        works.setDeadline(current, target)
    }

    // MARK: - Execution Telemetry & Inline Follow-Up Composer

    private var executionAndFollowUpCard: some View {
        let pendingReq = works.pendingRequest(deviceId: current.deviceId, runId: current.execution?.runId)

        return WorkbenchCard {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 10) {
                    if let rec = agentRec {
                        AgentAvatarView(
                            name: rec.title ?? "AG",
                            avatar: rec.avatar,
                            avatarSpec: rec.avatarSpec,
                            deviceId: current.deviceId,
                            store: works.store,
                            seed: rec.id,
                            size: 32
                        )
                    }
                    VStack(alignment: .leading, spacing: 2) {
                        Text(agentRec?.title ?? L("执行动态", "Execution"))
                            .font(.system(size: 14.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)

                        if let ex = current.execution {
                            Text(L("会话状态：\(executionStatusLabel(ex.status))", "Status: \(executionStatusLabel(ex.status))"))
                                .font(.system(size: 12))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                    }
                    Spacer()
                    if let ex = current.execution {
                        LiquidGlassCapsuleButton(title: L("打开对话", "Open Chat"), systemImage: "arrow.up.right", size: .xs) {
                            jumpToChat(ex)
                        }
                    }
                }

                if pendingReq != nil || current.execution?.status == "waiting_user" {
                    HStack(spacing: 8) {
                        Image(systemName: "hand.raised.fill")
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.approvalAmber)
                        Text(pendingReq?.text ?? pendingReq?.title ?? L("Agent 正在等待你确认权限或回答问题", "Agent is waiting for approval or your answer"))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(2)
                        Spacer(minLength: 4)
                        if let ex = current.execution {
                            LiquidGlassProminentButton(title: L("处理", "Handle"), size: .xs, tint: LeverTheme.approvalAmber, foreground: .black) {
                                jumpToChat(ex)
                            }
                        }
                    }
                    .padding(10)
                    .background(LeverTheme.approvalAmberSoft, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                }

                if let ex = current.execution, online {
                    Divider().overlay(LeverTheme.hairline)

                    HStack(spacing: 8) {
                        TextField(L("继续向 Agent 追问或补充说明…", "Send follow-up or additional context…"), text: $followUpText, axis: .vertical)
                            .font(.system(size: 13.5))
                            .lineLimit(1...4)
                            .padding(.horizontal, 11)
                            .padding(.vertical, 8)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 12, style: .continuous))

                        LiquidGlassIconButton(
                            systemImage: "arrow.up",
                            accessibilityLabel: L("发送追问", "Send follow-up"),
                            size: 34,
                            activeTint: followUpText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? nil : LeverTheme.inkPrimary,
                            isLoading: isSendingFollowUp
                        ) {
                            submitFollowUp(ex)
                        }
                        .disabled(followUpText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || isSendingFollowUp)
                    }

                    if let followUpError {
                        Text(followUpError)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                }
            }
        }
    }

    private func executionStatusLabel(_ raw: String) -> String {
        switch raw {
        case "running", "starting": L("运行中", "Running")
        case "queued": L("排队中", "Queued")
        case "completed": L("已完成交付", "Completed")
        case "waiting_user": L("等待确认", "Waiting for input")
        case "failed": L("执行失败", "Failed")
        case "cancelled", "interrupted": L("已中止", "Stopped")
        default: raw
        }
    }

    private func submitFollowUp(_ execution: TaskExecution) {
        let text = followUpText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !text.isEmpty else { return }
        isSendingFollowUp = true
        followUpError = nil
        Task {
            do {
                try await works.sendFollowUp(deviceId: current.deviceId, execution: execution, text: text)
                followUpText = ""
                works.store.showBanner(L("已发送追问", "Follow-up sent"))
            } catch {
                followUpError = error.localizedDescription
            }
            isSendingFollowUp = false
        }
    }

    private func jumpToChat(_ execution: TaskExecution) {
        works.store.pendingNavigationRoute = ChatRoute(
            deviceId: current.deviceId,
            agentId: execution.agentId,
            chatId: execution.chatId,
            isPrivate: false,
            initialTopicId: execution.topic == true ? execution.sessionId : nil
        )
        dismiss()
    }

    // MARK: - Floating Liquid Glass Bottom Action Bar & Overflow Menu

    private var bottomActionBar: some View {
        LiquidGlassGroup(spacing: 10) {
            HStack(spacing: 10) {
                switch current.status {
                case .unconfirmed:
                    if editable {
                        LiquidGlassProminentButton(title: L("收下待办", "Accept"), systemImage: "checkmark", size: .md, fullWidth: true) {
                            works.applyWorkflowWithUndo(current, action: "accept")
                        }
                        if online {
                            LiquidGlassCapsuleButton(title: L("收下并派发", "Accept & Dispatch"), systemImage: "paperplane", size: .md) {
                                dispatching = true
                            }
                        }
                        LiquidGlassIconButton(
                            systemImage: "alarm",
                            accessibilityLabel: L("暂缓", "Snooze"),
                            size: 40
                        ) {
                            showSnoozeSheet = true
                        }
                    }

                case .review:
                    if editable && canToggleCompletion {
                        LiquidGlassProminentButton(title: L("验收完成", "Approve & Done"), systemImage: "checkmark.circle.fill", size: .md, fullWidth: true) {
                            works.setDone(current, true)
                            dismiss()
                        }
                        LiquidGlassCapsuleButton(title: L("退回待办", "Back to To Do"), systemImage: "arrow.uturn.backward", size: .md) {
                            works.workflow(current, "todo")
                        }
                    } else if let ex = current.execution {
                        LiquidGlassProminentButton(title: L("打开对话", "Open Chat"), systemImage: "bubble.left.fill", size: .md, fullWidth: true) {
                            jumpToChat(ex)
                        }
                    }

                case .running, .attention:
                    if let ex = current.execution {
                        LiquidGlassProminentButton(title: L("打开对话", "Open Chat"), systemImage: "bubble.left.and.bubble.right.fill", size: .md, fullWidth: true) {
                            jumpToChat(ex)
                        }
                    }
                    if editable && canToggleCompletion {
                        LiquidGlassCapsuleButton(title: L("标记完成", "Mark Done"), systemImage: "checkmark", size: .md) {
                            works.setDone(current, true)
                            dismiss()
                        }
                    }

                case .done:
                    if editable && canToggleCompletion {
                        LiquidGlassCapsuleButton(title: L("重新打开任务", "Reopen Task"), systemImage: "arrow.uturn.backward", size: .md, fullWidth: true) {
                            works.setDone(current, false)
                        }
                    }

                case .closed:
                    if editable && canMutateAutomationState {
                        LiquidGlassCapsuleButton(title: L("取消归档", "Unarchive"), systemImage: "arrow.uturn.backward", size: .md, fullWidth: true) {
                            works.applyWorkflowWithUndo(current, action: "reopen")
                        }
                    }

                case .todo:
                    if editable {
                        if online && current.record != "automation" {
                            LiquidGlassProminentButton(title: L("交给 Agent", "Dispatch"), systemImage: "paperplane.fill", size: .md, fullWidth: true) {
                                dispatching = true
                            }
                        }
                        if canToggleCompletion {
                            LiquidGlassIconButton(
                                systemImage: "checkmark",
                                accessibilityLabel: L("标记完成", "Mark Done"),
                                size: 40
                            ) {
                                works.setDone(current, true)
                                dismiss()
                            }
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.top, 8)
            .padding(.bottom, 10)
        }
    }

    private var localNoteCard: some View {
        WorkbenchCard {
            VStack(alignment: .leading, spacing: 8) {
                HStack {
                    Label(L("本地补充说明", "Local Notes"), systemImage: "note.text")
                        .font(.system(size: 13, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Spacer()
                    if editable {
                        if editingLocalNote {
                            Button(L("保存", "Save")) {
                                works.patchWorkItem(current.deviceId, id: current.taskId, localNote: localNoteDraft)
                                editingLocalNote = false
                            }
                            .font(.system(size: 12.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                        } else {
                            Button(current.localNote.isEmpty ? L("添加", "Add") : L("编辑", "Edit")) {
                                localNoteDraft = current.localNote
                                editingLocalNote = true
                            }
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        }
                    }
                }
                if editingLocalNote {
                    TextField(L("补充背景、限制条件或给 Agent 的额外要求…", "Add context, constraints, or instructions for the Agent…"), text: $localNoteDraft, axis: .vertical)
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(3...8)
                        .padding(10)
                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                } else if !current.localNote.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    Text(current.localNote)
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    Text(L("仅保存在本地，派发给 Agent 时会自动附带", "Stored locally and automatically included when dispatched to an Agent"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }
        }
    }

    private var moreMenuButton: some View {
        Menu {
            if let item = workItem, item.sourceKind != "external", item.sourceKind != "automation", item.sourceKind != "note" {
                Button {
                    editing = EditingWorkItem(deviceId: current.deviceId, item: item)
                } label: {
                    Label(L("编辑标题与描述", "Edit Title & Details"), systemImage: "pencil")
                }
            }
            if current.record != "automation" && current.status != .done && current.status != .closed {
                Button {
                    showDuplicateSheet = true
                } label: {
                    Label(L("标记为重复…", "Mark as Duplicate…"), systemImage: "doc.on.doc")
                }
                Button(role: .destructive) {
                    showCancelSheet = true
                } label: {
                    Label(L("取消并留痕…", "Cancel with Reason…"), systemImage: "nosign")
                }
                Divider()
            } else if current.isDecisionClosed {
                Button {
                    works.reopenTask(current)
                } label: {
                    Label(L("重新打开", "Reopen"), systemImage: "arrow.uturn.backward")
                }
                Divider()
            }
            if let noteId = current.noteId {
                Button {
                    openNote(noteId)
                } label: {
                    Label(L("在笔记中查看", "View in Note"), systemImage: "doc.text")
                }
            }
            if current.canSnooze {
                Button {
                    showSnoozeSheet = true
                } label: {
                    Label(current.isTaskSnoozed() ? L("调整暂缓时间…", "Adjust Snooze…") : L("暂缓处理…", "Snooze…"), systemImage: "alarm")
                }
                if current.isTaskSnoozed() {
                    Button {
                        works.applyWorkflowWithUndo(current, action: "unsnooze")
                    } label: {
                        Label(L("立即唤回", "Unsnooze Now"), systemImage: "bell")
                    }
                }
            }
            if current.status != .closed && current.status != .done {
                Button {
                    works.applyWorkflowWithUndo(current, action: "close")
                    dismiss()
                } label: {
                    Label(L("关闭归档", "Archive"), systemImage: "archivebox")
                }
            }
            if current.record == "workItem" || current.record == "external" {
                Divider()
                Button(role: .destructive) {
                    confirmDelete = true
                } label: {
                    Label(L("从工作台删除…", "Delete from Works…"), systemImage: "trash")
                }
            }
        } label: {
            Image(systemName: "ellipsis.circle")
                .font(.system(size: 16.5, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
        }
    }
}

// MARK: - Reusable Searchable Works Agent Picker Sheet

struct WorksAgentPickerSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    var title: String = L("选择接手 Agent", "Select Agent")
    var selectedAgentId: String? = nil
    var recommendedAgentId: String? = nil
    var recommendedLabel: String? = nil
    var allowClear: Bool = false
    var clearLabel: String = L("不指定默认 Agent", "No Default Agent")
    var showLoadTelemetry: Bool = true
    let onSelect: (String?) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var searchText = ""

    private var metrics: [AgentQueueMetric] {
        works.agentQueueMetrics(for: [deviceId])
    }

    private var recentIds: [String] {
        works.recentDispatchAgentIds(on: deviceId)
    }

    private var normalizedQuery: String {
        searchText.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var recommendedMetrics: [AgentQueueMetric] {
        guard normalizedQuery.isEmpty, metrics.count > 1 else { return [] }
        let byId = Dictionary(metrics.map { ($0.agentId, $0) }, uniquingKeysWith: { a, _ in a })
        var ordered: [AgentQueueMetric] = []
        var seen: Set<String> = []
        if let recId = recommendedAgentId, let m = byId[recId], seen.insert(recId).inserted {
            ordered.append(m)
        }
        for id in recentIds where ordered.count < 4 {
            if let m = byId[id], seen.insert(id).inserted {
                ordered.append(m)
            }
        }
        return ordered
    }

    private var filteredMetrics: [AgentQueueMetric] {
        guard !normalizedQuery.isEmpty else { return metrics }
        return metrics.filter {
            $0.name.localizedCaseInsensitiveContains(normalizedQuery)
                || $0.agentId.localizedCaseInsensitiveContains(normalizedQuery)
        }
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if allowClear && normalizedQuery.isEmpty {
                        let isCleared = selectedAgentId == nil || selectedAgentId?.isEmpty == true
                        WorkbenchCard(padding: 0) {
                            Button {
                                Haptics.light()
                                onSelect(nil)
                                dismiss()
                            } label: {
                                HStack(spacing: 11) {
                                    Image(systemName: "person.slash")
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 34, height: 34)
                                        .background(LeverTheme.surfaceInset, in: Circle())

                                    Text(clearLabel)
                                        .font(.system(size: 14.5, weight: isCleared ? .semibold : .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)

                                    Spacer()

                                    selectionIndicator(isCleared)
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 10)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    if !recommendedMetrics.isEmpty {
                        VStack(alignment: .leading, spacing: 8) {
                            WorkbenchSectionHeader(title: L("推荐与最近使用", "Recommended & Recent"))
                            agentListCard(recommendedMetrics)
                        }
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        if normalizedQuery.isEmpty {
                            WorkbenchSectionHeader(title: L("全部 Agent", "All Agents"), count: metrics.count)
                        }

                        if filteredMetrics.isEmpty {
                            WorkbenchCard {
                                Text(metrics.isEmpty ? L("当前设备暂无可用 Agent", "No Agents available on this device") : L("未找到匹配的 Agent", "No matching Agents"))
                                    .font(.system(size: 13.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        } else {
                            agentListCard(filteredMetrics)
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 28)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .searchable(
                text: $searchText,
                placement: .navigationBarDrawer(displayMode: .always),
                prompt: L("搜索 Agent", "Search Agents")
            )
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
        }
        .presentationDetents([.fraction(0.75), .large])
        .presentationDragIndicator(.visible)
    }

    private func agentListCard(_ list: [AgentQueueMetric]) -> some View {
        WorkbenchCard(padding: 0) {
            VStack(spacing: 0) {
                ForEach(Array(list.enumerated()), id: \.element.id) { idx, metric in
                    let isSelected = metric.agentId == selectedAgentId
                    let badge = badgeLabel(for: metric.agentId)
                    Button {
                        Haptics.light()
                        onSelect(metric.agentId)
                        dismiss()
                    } label: {
                        HStack(spacing: 11) {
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
                                HStack(spacing: 6) {
                                    Text(metric.name)
                                        .font(.system(size: 14.5, weight: isSelected ? .semibold : .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    if let badge {
                                        WorkbenchStatusPill(text: badge, tone: .neutral)
                                    }
                                }
                                if showLoadTelemetry {
                                    Text(formatAgentLoadSubtitle(metric))
                                        .font(.system(size: 12).monospacedDigit())
                                        .foregroundStyle(metric.attention > 0 ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                                }
                            }

                            Spacer(minLength: 6)

                            selectionIndicator(isSelected)
                        }
                        .padding(.horizontal, 14)
                        .padding(.vertical, 10)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)

                    if idx < list.count - 1 {
                        Divider().overlay(LeverTheme.hairline).padding(.leading, 59)
                    }
                }
            }
        }
    }

    private func badgeLabel(for id: String) -> String? {
        if id == recommendedAgentId {
            return recommendedLabel ?? L("默认", "Default")
        }
        if recentIds.first == id {
            return L("上次使用", "Last Used")
        }
        return nil
    }

    @ViewBuilder
    private func selectionIndicator(_ selected: Bool) -> some View {
        if selected {
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 17, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
        } else {
            Circle()
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 1.2)
                .frame(width: 18, height: 18)
        }
    }
}

private func formatAgentLoadSubtitle(_ m: AgentQueueMetric) -> String {
    var parts: [String] = []
    if m.running > 0 {
        parts.append(L("\(m.running) 运行中", "\(m.running) running"))
    } else {
        parts.append(L("空闲", "Idle"))
    }
    if m.attention > 0 {
        parts.append(L("需审批 \(m.attention)", "Approval \(m.attention)"))
    }
    return parts.joined(separator: " · ")
}

// MARK: - Task Dispatch Sheet

struct DispatchSheet: View {
    private var notePresets: [String] {
        [
            L("先排查原因", "Investigate first"),
            L("不改代码", "Do not edit code"),
            L("先写测试", "Write tests first"),
        ]
    }

    @Bindable var works: WorksStore
    let task: BoardTask
    var promptOverride: String? = nil
    var images: [JSONValue]? = nil
    @Environment(\.dismiss) private var dismiss

    @State private var planMode = false
    @State private var agentId: String = ""
    @State private var agentReason: DispatchAgentReason? = nil
    @State private var didManuallyPickAgent = false
    @State private var saveAsSourceDefault = false
    @State private var showingAgentPicker = false
    @State private var showAdvanced = false
    @State private var workingCopyId = ""
    @State private var selection = AutomationSelection()
    @State private var note = ""
    @State private var sending = false
    @State private var error: String?

    private var metrics: [AgentQueueMetric] {
        works.agentQueueMetrics(for: [task.deviceId])
    }
    private var selectedMetric: AgentQueueMetric? {
        guard !agentId.isEmpty else { return nil }
        return metrics.first(where: { $0.agentId == agentId })
    }
    private var copies: [DirectoryGroup] {
        guard !agentId.isEmpty else { return [] }
        return works.workingCopies(task.deviceId, agentId)
    }
    private var currentSourceDefaultAgentId: String? {
        works.sourceDefaultAgentId(on: task.deviceId, sourceId: task.sourceId, fallback: task.defaultAgentId)
    }
    private var recommendedPick: (id: String, label: String)? {
        if let srcDef = currentSourceDefaultAgentId, metrics.contains(where: { $0.agentId == srcDef }) {
            return (srcDef, L("来源默认", "Source Default"))
        }
        if let noteId = task.noteId,
           let noteDef = works.handovers[WorksStore.key(task.deviceId, noteId)]?.agentId,
           !noteDef.isEmpty,
           metrics.contains(where: { $0.agentId == noteDef }) {
            return (noteDef, L("笔记默认", "Note Default"))
        }
        return nil
    }
    private var hasUnavailableExplicitOwner: Bool {
        guard let explicit = task.agentId, !explicit.isEmpty, agentId.isEmpty else { return false }
        return !metrics.contains(where: { $0.agentId == explicit })
    }
    private var canSaveAsSourceDefault: Bool {
        guard task.record == "external",
              let sourceId = task.sourceId, !sourceId.isEmpty,
              !agentId.isEmpty,
              works.isAdmin(task.deviceId) else { return false }
        return agentId != currentSourceDefaultAgentId
    }
    private var sourceSubtitle: String? {
        switch task.record {
        case "external":
            let kindName = task.source == "github" ? "GitHub" : (task.source == "lark-todos" ? L("飞书待办", "Lark Tasks") : task.source)
            let parts = [kindName, task.project, task.reference].filter { !$0.isEmpty }
            return parts.isEmpty ? nil : parts.joined(separator: " · ")
        case "note":
            if let title = task.noteTitle, !title.isEmpty {
                return L("笔记 · \(title)", "Note · \(title)")
            }
            return L("笔记待办", "Note To-Do")
        default:
            return task.project.isEmpty ? nil : "#\(task.project)"
        }
    }
    private var hasAdvancedOverrides: Bool {
        !workingCopyId.isEmpty || selection.cleaned != nil
    }
    private var advancedSummary: String {
        var parts: [String] = []
        if !workingCopyId.isEmpty, let copy = copies.first(where: { $0.id == workingCopyId }) {
            parts.append(copy.name)
        } else if !copies.isEmpty {
            parts.append(L("默认目录", "Default Dir"))
        }
        if let mid = selection.model, !mid.isEmpty {
            let modelLabel = works.models(task.deviceId, agentId).first(where: { $0.id == mid })?.compactDisplayName
                ?? compactModelDisplayName(mid)
            parts.append(modelLabel)
        } else if (selection.effort?.isEmpty == false) || (selection.speed?.isEmpty == false) {
            parts.append(L("已调推理", "Custom Effort"))
        } else {
            parts.append(L("默认模型", "Default Model"))
        }
        if let perm = selection.permission, !perm.isEmpty {
            let agentRec = works.agentRecord(task.deviceId, agentId)
            let pid = selection.provider ?? agentRec?.provider
            let providerCat = works.store.providerCatalogs(deviceId: task.deviceId, fallbackAgent: agentRec)
                .first(where: { $0.id == pid })
            let effectiveCat = PermissionHelper.effectiveCatalog(
                for: providerCat,
                fallbackProviderType: pid,
                globalMode: works.store.effectiveGlobalPermissionMode(for: task.deviceId)
            )
            parts.append(PermissionHelper.label(
                providerType: effectiveCat.providerType,
                optionId: perm,
                fallbackName: effectiveCat.find(perm)?.name
            ))
        } else {
            parts.append(L("默认权限", "Default Permissions"))
        }
        return parts.joined(separator: " · ")
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 15) {
                    // Compact Task Summary Banner
                    WorkbenchCard(padding: 12) {
                        HStack(alignment: .top, spacing: 10) {
                            TaskStatusGlyph(status: task.status)
                                .padding(.top, 1)
                            VStack(alignment: .leading, spacing: 3) {
                                Text(task.title)
                                    .font(.system(size: 14.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(2)
                                if let sourceSubtitle {
                                    Text(sourceSubtitle)
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            }
                        }
                    }

                    // 1. Compact Single-Row Agent Trigger Card
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(
                            title: L("接手 Agent", "Target Agent"),
                            subtitle: agentReason?.label
                        )

                        if metrics.isEmpty {
                            WorkbenchCard(padding: 12) {
                                Text(L("当前设备暂无可用 Agent", "No Agents available on this device"))
                                    .font(.system(size: 13.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        } else {
                            Button {
                                Haptics.light()
                                showingAgentPicker = true
                            } label: {
                                WorkbenchCard(padding: 12) {
                                    HStack(spacing: 11) {
                                        if let metric = selectedMetric {
                                            AgentAvatarView(
                                                name: metric.name,
                                                avatar: metric.avatar,
                                                avatarSpec: metric.avatarSpec,
                                                deviceId: metric.deviceId,
                                                store: works.store,
                                                seed: metric.agentId,
                                                size: 36
                                            )
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(metric.name)
                                                    .font(.system(size: 15, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                    .lineLimit(1)
                                                Text(formatAgentLoadSubtitle(metric))
                                                    .font(.system(size: 12).monospacedDigit())
                                                    .foregroundStyle(metric.attention > 0 ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                                                    .lineLimit(1)
                                            }
                                        } else {
                                            Image(systemName: hasUnavailableExplicitOwner ? "exclamationmark.triangle" : "cpu")
                                                .font(.system(size: 15, weight: .medium))
                                                .foregroundStyle(hasUnavailableExplicitOwner ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                                                .frame(width: 36, height: 36)
                                                .background(
                                                    hasUnavailableExplicitOwner ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset,
                                                    in: Circle()
                                                )
                                            VStack(alignment: .leading, spacing: 2) {
                                                Text(L("选择接手 Agent", "Select Agent"))
                                                    .font(.system(size: 15, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                Text(hasUnavailableExplicitOwner ? L("原指派 Agent 不可用，请重新选择", "Previously assigned Agent is unavailable; choose another") : L("点击搜索或从最近使用中选择", "Tap to search or choose from recent"))
                                                    .font(.system(size: 12))
                                                    .foregroundStyle(hasUnavailableExplicitOwner ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                                            }
                                        }

                                        Spacer(minLength: 6)

                                        if metrics.count > 1 || selectedMetric == nil {
                                            HStack(spacing: 4) {
                                                if selectedMetric != nil {
                                                    Text(L("切换", "Change"))
                                                        .font(.system(size: 12.5, weight: .medium))
                                                        .foregroundStyle(LeverTheme.inkSecondary)
                                                }
                                                Image(systemName: "chevron.right")
                                                    .font(.system(size: 11.5, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                            }
                                        }
                                    }
                                    .contentShape(Rectangle())
                                }
                            }
                            .buttonStyle(.plain)
                            .disabled(sending)

                            if canSaveAsSourceDefault {
                                Button {
                                    Haptics.light()
                                    saveAsSourceDefault.toggle()
                                } label: {
                                    HStack(spacing: 7) {
                                        Image(systemName: saveAsSourceDefault ? "checkmark.square.fill" : "square")
                                            .font(.system(size: 14, weight: .medium))
                                            .foregroundStyle(saveAsSourceDefault ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                        Text(currentSourceDefaultAgentId == nil ? L("同时设为该来源默认 Agent", "Set as default Agent for this source") : L("更新为该来源默认 Agent", "Update default Agent for this source"))
                                            .font(.system(size: 12.5, weight: saveAsSourceDefault ? .medium : .regular))
                                            .foregroundStyle(saveAsSourceDefault ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                        Spacer()
                                    }
                                    .padding(.horizontal, 4)
                                    .padding(.vertical, 2)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                                .disabled(sending)
                            }
                        }
                    }

                    // 2. Primary Supplementary Note + Quick Presets (Above the Fold)
                    VStack(alignment: .leading, spacing: 8) {
                        HStack(alignment: .firstTextBaseline) {
                            WorkbenchSectionHeader(title: L("交接备注", "Dispatch Note"), subtitle: L("可选", "Optional"))
                            Spacer()
                            if !note.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                                Button(L("清空", "Clear")) {
                                    Haptics.light()
                                    note = ""
                                }
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .buttonStyle(.plain)
                            }
                        }

                        WorkbenchCard(padding: 12) {
                            TextField(L("补充要求，如只出方案、关注路径或验收标准…", "Add guidance like plan only, relevant paths, or acceptance criteria…"), text: $note, axis: .vertical)
                                .font(.system(size: 14.5))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(3...8)
                                .disabled(sending)
                        }

                        ScrollView(.horizontal, showsIndicators: false) {
                            HStack(spacing: 7) {
                                ForEach(notePresets, id: \.self) { phrase in
                                    let active = hasNotePreset(phrase)
                                    Button {
                                        Haptics.light()
                                        toggleNotePreset(phrase)
                                    } label: {
                                        Text(phrase)
                                            .font(.system(size: 12.5, weight: active ? .semibold : .medium))
                                            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                            .padding(.horizontal, 11)
                                            .frame(height: 29)
                                            .background(
                                                Capsule()
                                                    .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                                                    .overlay(
                                                        Capsule().strokeBorder(
                                                            active ? Color.clear : LeverTheme.hairline,
                                                            lineWidth: 0.5
                                                        )
                                                    )
                                            )
                                    }
                                    .buttonStyle(.plain)
                                    .disabled(sending)
                                }
                            }
                        }
                    }

                    // 3. Execution Mode Switcher
                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(
                            title: L("执行方式", "Execution Mode"),
                            subtitle: planMode
                                ? L("先调研并给出实现方案，确认后再动手", "Research and propose a plan before editing")
                                : L("立即发起新会话执行任务", "Starts a new session immediately")
                        )
                        MonochromeSegmentedControl(
                            options: [(false, L("立即执行", "Start Now")), (true, L("先出方案", "Plan First"))],
                            selection: $planMode
                        )
                        .disabled(sending)
                    }

                    // 4. Collapsible Advanced Options (Working Copy + Model & Permission)
                    if !agentId.isEmpty {
                        VStack(alignment: .leading, spacing: 10) {
                            Button {
                                Haptics.light()
                                withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                                    showAdvanced.toggle()
                                }
                            } label: {
                                WorkbenchCard(padding: 12) {
                                    HStack(spacing: 8) {
                                        Image(systemName: "slider.horizontal.3")
                                            .font(.system(size: 13.5, weight: .medium))
                                            .foregroundStyle(hasAdvancedOverrides ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                                        Text(L("高级选项", "Advanced Options"))
                                            .font(.system(size: 13.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        if hasAdvancedOverrides {
                                            Circle()
                                                .fill(LeverTheme.inkPrimary)
                                                .frame(width: 6, height: 6)
                                        }
                                        Spacer(minLength: 6)
                                        Text(advancedSummary)
                                            .font(.system(size: 12))
                                            .foregroundStyle(hasAdvancedOverrides ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                        Image(systemName: showAdvanced ? "chevron.up" : "chevron.down")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                    .contentShape(Rectangle())
                                }
                            }
                            .buttonStyle(.plain)

                            if showAdvanced {
                                if !copies.isEmpty {
                                    VStack(alignment: .leading, spacing: 8) {
                                        WorkbenchSectionHeader(title: L("工作目录范围", "Working Directory"))
                                        ScrollView(.horizontal, showsIndicators: false) {
                                            HStack(spacing: 8) {
                                                scopeChip(id: "", label: L("默认目录", "Default Dir"))
                                                ForEach(copies) { copy in
                                                    scopeChip(id: copy.id, label: copy.name)
                                                }
                                            }
                                        }
                                    }
                                }

                                VStack(alignment: .leading, spacing: 8) {
                                    WorkbenchSectionHeader(title: L("模型与权限覆盖", "Model & Permission Overrides"), subtitle: L("可选", "Optional"))
                                    WorkbenchRuntimeOverrideCard(
                                        works: works,
                                        deviceId: task.deviceId,
                                        agentId: agentId,
                                        warnOnAskPermission: false,
                                        selection: $selection
                                    )
                                }
                            }
                        }
                    }

                    if let error {
                        Text(error)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.unreadRed)
                            .padding(.horizontal, 4)
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 32)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .floatingBottomBar {
                LiquidGlassGroup(spacing: 10) {
                    let buttonTitle: String = {
                        if let name = selectedMetric?.name {
                            return planMode ? L("让 \(name) 先出方案", "Plan with \(name)") : L("立即交给 \(name)", "Dispatch to \(name)")
                        }
                        return L("选择接手 Agent", "Select Agent")
                    }()
                    let buttonIcon: String = {
                        if selectedMetric == nil { return "person.crop.circle.badge.plus" }
                        return planMode ? "list.bullet.clipboard" : "paperplane.fill"
                    }()
                    LiquidGlassProminentButton(
                        title: buttonTitle,
                        systemImage: buttonIcon,
                        size: .md,
                        isLoading: sending,
                        fullWidth: true
                    ) {
                        if selectedMetric == nil {
                            showingAgentPicker = true
                        } else {
                            submitDispatch()
                        }
                    }
                    .disabled(metrics.isEmpty || sending)
                    .opacity(metrics.isEmpty ? 0.5 : 1)
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                    .padding(.bottom, 10)
                }
            }
            .navigationTitle(L("交给 Agent", "Dispatch"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .sheet(isPresented: $showingAgentPicker) {
                WorksAgentPickerSheet(
                    works: works,
                    deviceId: task.deviceId,
                    title: L("选择接手 Agent", "Select Agent"),
                    selectedAgentId: agentId.isEmpty ? nil : agentId,
                    recommendedAgentId: recommendedPick?.id,
                    recommendedLabel: recommendedPick?.label,
                    showLoadTelemetry: true
                ) { nextId in
                    guard let nextId, !nextId.isEmpty else { return }
                    if agentId != nextId {
                        agentId = nextId
                        workingCopyId = ""
                        selection = AutomationSelection()
                    }
                    didManuallyPickAgent = true
                    if nextId == currentSourceDefaultAgentId {
                        agentReason = .sourceDefault
                        saveAsSourceDefault = false
                    } else {
                        agentReason = .manual
                    }
                }
            }
            .onAppear {
                if agentId.isEmpty, let resolved = works.resolveDispatchAgent(for: task) {
                    agentId = resolved.agentId
                    agentReason = resolved.reason
                }
            }
            .task(id: task.noteId) {
                guard task.record == "note",
                      let noteId = task.noteId, !noteId.isEmpty,
                      works.handovers[WorksStore.key(task.deviceId, noteId)] == nil else { return }
                _ = await works.loadNoteHandover(task.deviceId, noteId)
                guard !didManuallyPickAgent,
                      agentReason != .assigned,
                      agentReason != .sourceDefault,
                      let resolved = works.resolveDispatchAgent(for: task),
                      resolved.reason == .noteDefault else { return }
                agentId = resolved.agentId
                agentReason = resolved.reason
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }

    private func hasNotePreset(_ phrase: String) -> Bool {
        note.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .contains { $0.trimmingCharacters(in: .whitespaces) == phrase }
    }

    private func toggleNotePreset(_ phrase: String) {
        let lines = note
            .split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
        if lines.contains(phrase) {
            note = lines.filter { $0 != phrase }.joined(separator: "\n")
        } else {
            let trimmed = note.trimmingCharacters(in: .whitespacesAndNewlines)
            note = trimmed.isEmpty ? phrase : "\(trimmed)\n\(phrase)"
        }
    }

    private func scopeChip(id: String, label: String) -> some View {
        let active = workingCopyId == id
        return Button {
            Haptics.light()
            workingCopyId = id
        } label: {
            HStack(spacing: 5) {
                Image(systemName: id.isEmpty ? "folder" : "arrow.triangle.branch")
                    .font(.system(size: 11.5, weight: .semibold))
                Text(label)
                    .font(.system(size: 13, weight: active ? .semibold : .medium))
            }
            .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkPrimary)
            .padding(.horizontal, 12)
            .frame(height: 32)
            .background(
                Capsule()
                    .fill(active ? LeverTheme.inkPrimary : LeverTheme.surface)
                    .overlay(Capsule().strokeBorder(active ? Color.clear : LeverTheme.hairline, lineWidth: 0.5))
            )
        }
        .buttonStyle(.plain)
    }

    private func submitDispatch() {
        guard !agentId.isEmpty else { return }
        sending = true
        error = nil
        let shouldSaveDefault = saveAsSourceDefault && canSaveAsSourceDefault
        let sourceId = task.sourceId
        let chosenAgentId = agentId
        Task {
            do {
                try await works.dispatch(
                    task,
                    agentId: chosenAgentId,
                    note: note,
                    workingCopyId: workingCopyId.isEmpty ? nil : workingCopyId,
                    selection: selection.cleaned,
                    promptOverride: promptOverride,
                    images: images,
                    mode: planMode ? "plan" : nil
                )
                if shouldSaveDefault, let sourceId, !sourceId.isEmpty {
                    do {
                        try await works.setSourceDefaultAgent(task.deviceId, sourceId: sourceId, agentId: chosenAgentId)
                        works.store.showBanner(planMode ? L("已交给 Agent 先出方案并设为来源默认", "Plan dispatched and set as source default") : L("已交给 Agent 并设为来源默认", "Dispatched and set as source default"))
                    } catch {
                        works.store.showBanner(L("任务已派发，但更新来源默认 Agent 失败", "Dispatched, but failed to update source default Agent"))
                    }
                } else {
                    works.store.showBanner(planMode ? L("已交给 Agent 先出方案", "Dispatched to plan") : L("已交给 Agent 执行", "Dispatched to Agent"))
                }
                dismiss()
            } catch {
                self.error = error.localizedDescription
            }
            sending = false
        }
    }
}

// MARK: - Shared Searchable Runtime & Permission Card (Reuses Chat `ModelPickerSheetView`)

struct WorkbenchRuntimeOverrideCard: View {
    let works: WorksStore
    let deviceId: String
    let agentId: String
    var warnOnAskPermission: Bool = false
    @Binding var selection: AutomationSelection

    @State private var showingModelPicker = false

    private var agent: ArchiveRecord? { works.agentRecord(deviceId, agentId) }

    private var effectiveProviderId: String? {
        selection.provider ?? agent?.provider
    }

    private var effectiveProviderCatalog: ProviderCatalog? {
        let providers = works.store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent)
        if let pid = effectiveProviderId, !pid.isEmpty {
            return providers.first(where: { $0.id == pid })
        }
        return providers.first
    }

    private var globalPermissionMode: String {
        works.store.effectiveGlobalPermissionMode(for: deviceId)
    }

    private var permissionCatalog: PermissionHelper.EffectiveCatalog {
        PermissionHelper.effectiveCatalog(
            for: effectiveProviderCatalog,
            fallbackProviderType: effectiveProviderId,
            globalMode: globalPermissionMode
        )
    }

    private var effectiveModelDisplay: String {
        if let mid = selection.model, !mid.isEmpty {
            if let match = works.models(deviceId, agentId).first(where: { $0.id == mid }) {
                return match.compactDisplayName
            }
            return compactModelDisplayName(mid)
        }
        if let defModel = agent?.model, !defModel.isEmpty {
            return L("默认 (\(compactModelDisplayName(defModel)))", "Default (\(compactModelDisplayName(defModel)))")
        }
        return L("跟随 Agent 默认模型", "Follow Agent Default Model")
    }

    private var hasModelOverride: Bool {
        (selection.model?.isEmpty == false) || (selection.effort?.isEmpty == false) || (selection.speed?.isEmpty == false)
    }

    private var effectivePermission: String {
        selection.permission ?? ""
    }

    private var isEffectiveAsk: Bool {
        let resolved = effectivePermission.isEmpty
            ? permissionCatalog.resolveAgentPolicy(agent?.permission)
            : effectivePermission
        return PermissionHelper.isAskPermission(resolved, catalog: permissionCatalog)
    }

    private var recommendedUnattended: PermissionOption? {
        PermissionHelper.recommendedUnattendedPermission(
            for: permissionCatalog,
            globalMode: globalPermissionMode
        )
    }

    private var permissionChoices: [(String, String)] {
        let cat = permissionCatalog
        var list: [(String, String)] = [("", L("默认", "Default"))]
        for opt in cat.permissions {
            let label = PermissionHelper.label(
                providerType: cat.providerType,
                optionId: opt.id,
                fallbackName: opt.name
            )
            list.append((opt.id, label))
        }
        return list
    }

    var body: some View {
        WorkbenchCard(padding: 13) {
            VStack(alignment: .leading, spacing: 12) {
                HStack(spacing: 8) {
                    Button {
                        Haptics.light()
                        showingModelPicker = true
                    } label: {
                        HStack(spacing: 8) {
                            ProviderIconView(providerId: effectiveProviderId, size: 16)
                                .foregroundStyle(LeverTheme.inkPrimary)

                            Text(effectiveModelDisplay)
                                .font(.system(size: 13.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(1)

                            if let eff = selection.effort, !eff.isEmpty {
                                EffortIconView(effort: eff, size: 11.5)
                            }
                            if let spd = selection.speed, !spd.isEmpty {
                                SpeedIconView(speed: spd, size: 10.5)
                                    .foregroundStyle(LeverTheme.inkPrimary)
                            }

                            Spacer(minLength: 4)

                            Image(systemName: "chevron.right")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .padding(.horizontal, 11)
                        .frame(height: 36)
                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                    .buttonStyle(.plain)

                    if hasModelOverride {
                        Button {
                            Haptics.light()
                            let oldCat = permissionCatalog
                            selection.provider = nil
                            selection.model = nil
                            selection.effort = nil
                            selection.speed = nil
                            selection.fast = nil
                            if let curPerm = selection.permission, !curPerm.isEmpty {
                                let baseProviderId = agent?.provider
                                let baseCatalog = works.store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent)
                                    .first(where: { $0.id == baseProviderId })
                                let targetCat = PermissionHelper.effectiveCatalog(
                                    for: baseCatalog,
                                    fallbackProviderType: baseProviderId,
                                    globalMode: globalPermissionMode
                                )
                                selection.permission = PermissionHelper.mapPermission(curPerm, from: oldCat, to: targetCat)
                            }
                        } label: {
                            Image(systemName: "arrow.counterclockwise")
                                .font(.system(size: 12, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .frame(width: 34, height: 36)
                                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("恢复默认模型", "Reset to default model"))
                    }
                }

                if !permissionCatalog.permissions.isEmpty {
                    VStack(alignment: .leading, spacing: 6) {
                        HStack {
                            Text(L("执行权限", "Permissions"))
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            Text(permissionHint(effectivePermission))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }

                        if permissionChoices.count <= 4 {
                            MonochromeSegmentedControl(
                                options: permissionChoices,
                                selection: Binding(
                                    get: { selection.permission ?? "" },
                                    set: { selection.permission = $0.isEmpty ? nil : $0 }
                                )
                            )
                        } else {
                            permissionDropdownControl
                        }
                    }
                }

                if warnOnAskPermission && isEffectiveAsk, let rec = recommendedUnattended {
                    let recLabel = PermissionHelper.label(
                        providerType: permissionCatalog.providerType,
                        optionId: rec.id,
                        fallbackName: rec.name
                    )
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.approvalAmber)
                            .padding(.top, 1)
                        Text(L("当前为询问审批模式，无人值守自动运行遇到操作时会暂停等待审批，建议切换为「\(recLabel)」。", "Ask mode pauses unattended runs for approval. Consider switching to \"\(recLabel)\"."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer(minLength: 4)
                        LiquidGlassCapsuleButton(title: L("切为\(recLabel)", "Use \(recLabel)"), size: .xs) {
                            selection.permission = rec.id
                        }
                    }
                    .padding(10)
                    .background(LeverTheme.approvalAmberSoft, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                }
            }
        }
        .task(id: "\(deviceId):\(agentId)") {
            guard !deviceId.isEmpty, !agentId.isEmpty else { return }
            await works.store.loadComposerMeta(deviceId: deviceId, agentId: agentId)
        }
        .sheet(isPresented: $showingModelPicker) {
            ModelPickerSheetView(
                store: works.store,
                deviceId: deviceId,
                agentId: agentId,
                defaultProviderId: agent?.provider,
                defaultModelId: agent?.model,
                defaultEffort: agent?.effort,
                defaultSpeed: agent?.resolvedSpeed ?? "",
                defaultBadgeText: L("Agent 默认", "Agent Default"),
                fallbackAgent: agent,
                selectedProviderId: Binding(
                    get: { selection.provider },
                    set: { nextProvider in
                        let oldCat = permissionCatalog
                        selection.provider = nextProvider
                        if let curPerm = selection.permission, !curPerm.isEmpty, oldCat.providerType != PermissionHelper.inferredProviderType(catalog: works.store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent).first(where: { $0.id == (nextProvider ?? agent?.provider) }), fallbackProviderType: nextProvider ?? agent?.provider) {
                            let targetPid = nextProvider ?? agent?.provider
                            let targetProv = works.store.providerCatalogs(deviceId: deviceId, fallbackAgent: agent).first(where: { $0.id == targetPid })
                            let targetCat = PermissionHelper.effectiveCatalog(for: targetProv, fallbackProviderType: targetPid, globalMode: globalPermissionMode)
                            selection.permission = PermissionHelper.mapPermission(curPerm, from: oldCat, to: targetCat)
                        }
                    }
                ),
                selectedModelId: Binding(
                    get: { selection.model },
                    set: { selection.model = $0 }
                ),
                selectedEffort: Binding(
                    get: { selection.effort },
                    set: { selection.effort = $0 }
                ),
                selectedSpeed: Binding(
                    get: { selection.speed },
                    set: {
                        selection.speed = ($0?.isEmpty == true) ? nil : $0
                        selection.fast = ($0 == "fast" || $0 == "ultrafast") ? true : nil
                    }
                )
            )
            .presentationDetents([.fraction(0.78), .large])
            .presentationDragIndicator(.visible)
        }
    }

    private var permissionDropdownControl: some View {
        let cat = permissionCatalog
        let currentId = selection.permission ?? ""
        let resolvedOpt = currentId.isEmpty ? nil : cat.find(currentId)
        let appearance = PermissionHelper.appearance(for: resolvedOpt)
        let displayTitle: String = {
            if currentId.isEmpty {
                let inheritedId = cat.resolveAgentPolicy(agent?.permission)
                let inheritedLabel = PermissionHelper.label(
                    providerType: cat.providerType,
                    optionId: inheritedId,
                    fallbackName: cat.find(inheritedId)?.name
                )
                return inheritedId.isEmpty ? L("默认（跟随 Agent）", "Default (Agent)") : L("默认（\(inheritedLabel)）", "Default (\(inheritedLabel))")
            }
            return PermissionHelper.label(
                providerType: cat.providerType,
                optionId: currentId,
                fallbackName: resolvedOpt?.name
            )
        }()

        return Menu {
            Button {
                Haptics.light()
                selection.permission = nil
            } label: {
                Text(L("继承 Agent 默认", "Inherit Agent Default"))
                Image(systemName: currentId.isEmpty ? "checkmark" : "shield")
            }

            Divider()

            ForEach(cat.permissions) { opt in
                let isSelected = currentId == opt.id
                let label = PermissionHelper.label(
                    providerType: cat.providerType,
                    optionId: opt.id,
                    fallbackName: opt.name
                )
                let detail = PermissionHelper.detail(providerType: cat.providerType, option: opt)
                let optApp = PermissionHelper.appearance(for: opt)
                Button {
                    Haptics.light()
                    selection.permission = opt.id
                } label: {
                    Text(label)
                    if !detail.isEmpty {
                        Text(detail)
                    }
                    Image(systemName: isSelected ? "checkmark" : optApp.symbol)
                }
            }
        } label: {
            HStack(spacing: 8) {
                Image(systemName: appearance.symbol)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(currentId.isEmpty ? LeverTheme.inkSecondary : appearance.color)
                Text(displayTitle)
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                Spacer(minLength: 4)
                Image(systemName: "chevron.up.chevron.down")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 11)
            .frame(height: 36)
            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
    }

    private func permissionHint(_ p: String) -> String {
        let cat = permissionCatalog
        if p.isEmpty {
            let inheritedId = cat.resolveAgentPolicy(agent?.permission)
            if !inheritedId.isEmpty {
                let inheritedLabel = PermissionHelper.label(
                    providerType: cat.providerType,
                    optionId: inheritedId,
                    fallbackName: cat.find(inheritedId)?.name
                )
                return L("继承默认 · \(inheritedLabel)", "Inherited · \(inheritedLabel)")
            }
            return L("继承 Agent 默认设置", "Inherits Agent default")
        }
        if let opt = cat.find(p) {
            let detail = PermissionHelper.detail(providerType: cat.providerType, option: opt)
            if !detail.isEmpty { return detail }
            return PermissionHelper.label(providerType: cat.providerType, optionId: opt.id, fallbackName: opt.name)
        }
        return PermissionHelper.label(providerType: cat.providerType, optionId: p)
    }
}

extension AutomationSelection {
    var cleaned: AutomationSelection? {
        let hasAny = (model?.isEmpty == false) || (effort?.isEmpty == false) || (permission?.isEmpty == false) || (speed?.isEmpty == false) || fast == true
        return hasAny ? self : nil
    }
}

// MARK: - Redesigned WorkItem Creator / Editor (`TaskQuickCreate` Parity)

struct WorkItemEditor: View {
    @Bindable var works: WorksStore
    let editing: EditingWorkItem
    @Environment(\.dismiss) private var dismiss

    @State private var targetDevice = ""
    @State private var title = ""
    @State private var detail = ""
    @State private var project = ""
    @State private var priority = ""
    @State private var assignee: String?
    @State private var dispatching = false
    @State private var error: String?

    private var priorities: [(String, String)] {
        [
            ("", L("无", "None")),
            ("low", L("低", "Low")),
            ("medium", L("中", "Med")),
            ("high", L("高", "High")),
            ("urgent", L("紧急", "Urgent")),
        ]
    }
    private var writableDevices: [DeviceInfo] { works.devices.filter { works.canEditWorks($0.id) } }
    private var existingProjects: [String] { works.existingProjects(on: targetDevice) }
    private var agentsOnDevice: [ArchiveRecord] {
        works.store.mergedIndex(for: targetDevice).filter { $0.kind == "agent" }
    }

    private var trimmedTitle: String {
        title.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var canSubmit: Bool {
        !trimmedTitle.isEmpty && trimmedTitle.count <= 120 && !dispatching
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    if editing.item == nil && writableDevices.count > 1 {
                        DeviceFilterStrip(
                            hosts: writableDevices,
                            selectedDeviceId: Binding(
                                get: { targetDevice },
                                set: { if let id = $0 { targetDevice = id; assignee = nil } }
                            )
                        )
                    }

                    WorkbenchCard(padding: 0) {
                        VStack(spacing: 0) {
                            TextField(L("工作项标题", "Task title"), text: $title)
                                .font(.system(size: 16.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 13)

                            Divider().overlay(LeverTheme.hairline).padding(.leading, 14)

                            TextField(L("详细说明、上下文或验收标准（可选）", "Details, context, or acceptance criteria (optional)"), text: $detail, axis: .vertical)
                                .font(.system(size: 14.5))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .lineLimit(4...10)
                                .padding(.horizontal, 14)
                                .padding(.vertical, 12)
                        }
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("优先级", "Priority"))
                        MonochromeSegmentedControl(options: priorities, selection: $priority)
                    }

                    VStack(alignment: .leading, spacing: 8) {
                        WorkbenchSectionHeader(title: L("所属项目", "Project"), subtitle: L("可选", "Optional"))
                        WorkbenchCard(padding: 12) {
                            VStack(alignment: .leading, spacing: 10) {
                                HStack(spacing: 6) {
                                    Text("#")
                                        .font(.system(size: 14, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                    TextField(L("输入项目标识…", "Enter project tag…"), text: $project)
                                        .font(.system(size: 14))
                                    if !project.isEmpty {
                                        Button { project = "" } label: {
                                            Image(systemName: "xmark.circle.fill")
                                                .font(.system(size: 14))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                        }
                                        .buttonStyle(.plain)
                                    }
                                }

                                if !existingProjects.isEmpty {
                                    ScrollView(.horizontal, showsIndicators: false) {
                                        HStack(spacing: 6) {
                                            ForEach(existingProjects, id: \.self) { proj in
                                                let active = project == proj
                                                Button {
                                                    Haptics.light()
                                                    project = active ? "" : proj
                                                } label: {
                                                    Text("#\(proj)")
                                                        .font(.system(size: 12, weight: active ? .semibold : .medium))
                                                        .foregroundStyle(active ? LeverTheme.canvas : LeverTheme.inkSecondary)
                                                        .padding(.horizontal, 10)
                                                        .padding(.vertical, 5)
                                                        .background(active ? LeverTheme.inkPrimary : LeverTheme.surfaceInset, in: Capsule())
                                                }
                                                .buttonStyle(.plain)
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    if !agentsOnDevice.isEmpty {
                        VStack(alignment: .leading, spacing: 8) {
                            WorkbenchSectionHeader(title: L("指派负责人", "Assignee"))
                            ScrollView(.horizontal, showsIndicators: false) {
                                HStack(spacing: 8) {
                                    assigneeChip(id: nil, name: L("不指派", "Unassigned"), record: nil)
                                    ForEach(agentsOnDevice) { rec in
                                        assigneeChip(id: rec.id, name: rec.title ?? "Agent", record: rec)
                                    }
                                }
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
                .padding(.top, 12)
                .padding(.bottom, 32)
            }
            .scrollDismissesKeyboard(.interactively)
            .background(LeverTheme.canvas.ignoresSafeArea())
            .floatingBottomBar {
                LiquidGlassGroup(spacing: 10) {
                    HStack(spacing: 10) {
                        if editing.item == nil,
                           let targetAgent = assignee ?? agentsOnDevice.first?.id,
                           works.isOnline(targetDevice) {
                            LiquidGlassCapsuleButton(title: L("仅存待办", "Save Only"), systemImage: "checkmark", size: .md) {
                                saveOnly()
                            }
                            .disabled(!canSubmit)

                            LiquidGlassProminentButton(
                                title: L("创建并派发", "Create & Dispatch"),
                                systemImage: "paperplane.fill",
                                size: .md,
                                isLoading: dispatching,
                                fullWidth: true
                            ) {
                                createAndDispatch(agentId: targetAgent)
                            }
                            .disabled(!canSubmit)
                        } else {
                            LiquidGlassProminentButton(
                                title: editing.item == nil ? L("创建工作项", "Create Task") : L("保存修改", "Save Changes"),
                                systemImage: "checkmark",
                                size: .md,
                                fullWidth: true
                            ) {
                                saveOnly()
                            }
                            .disabled(!canSubmit)
                        }
                    }
                    .opacity(canSubmit ? 1 : 0.45)
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                    .padding(.bottom, 10)
                }
            }
            .navigationTitle(editing.item == nil ? L("新建工作项", "New Task") : L("编辑工作项", "Edit Task"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .onAppear {
                targetDevice = editing.deviceId
                if let item = editing.item {
                    title = item.title
                    detail = item.body ?? ""
                    project = item.project ?? ""
                    priority = item.priority ?? ""
                    assignee = item.assigneeAgentId
                } else if !editing.initialProject.isEmpty {
                    project = editing.initialProject
                    if let proj = works.project(on: editing.deviceId, named: editing.initialProject),
                       let linked = works.linkedAgents(deviceId: editing.deviceId, projectId: proj.id).first {
                        assignee = linked.id
                    }
                }
            }
        }
        .presentationDetents([.large])
        .presentationDragIndicator(.visible)
    }

    private func assigneeChip(id: String?, name: String, record: ArchiveRecord?) -> some View {
        let active = assignee == id
        return Button {
            Haptics.light()
            assignee = id
        } label: {
            HStack(spacing: 7) {
                if let record {
                    AgentAvatarView(
                        name: name,
                        avatar: record.avatar,
                        avatarSpec: record.avatarSpec,
                        deviceId: targetDevice,
                        store: works.store,
                        seed: record.id,
                        size: 22
                    )
                } else {
                    Image(systemName: "person.slash")
                        .font(.system(size: 11.5, weight: .medium))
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

    private func saveOnly() {
        works.saveWorkItem(
            targetDevice,
            id: editing.item?.id,
            title: trimmedTitle,
            body: detail,
            project: project.trimmingCharacters(in: .whitespacesAndNewlines),
            priority: priority,
            assignee: assignee
        )
        works.store.showBanner(editing.item == nil ? L("已添加到待办", "Added to To Do") : L("已保存修改", "Changes saved"))
        dismiss()
    }

    private func createAndDispatch(agentId: String) {
        dispatching = true
        let cleanProject = project.trimmingCharacters(in: .whitespacesAndNewlines)
        let created = works.createWorkItem(
            targetDevice,
            title: trimmedTitle,
            body: detail,
            project: cleanProject,
            priority: priority,
            assignee: agentId
        )
        let boardTask = BoardTask(
            deviceId: targetDevice,
            taskId: created.id,
            record: "workItem",
            title: created.title,
            status: .todo,
            agentId: agentId,
            project: cleanProject,
            priority: priority,
            body: detail
        )
        Task {
            do {
                try await works.dispatch(boardTask, agentId: agentId, note: "")
                let aName = works.agentName(targetDevice, agentId) ?? "Agent"
                works.store.showBanner(L("已创建并交给 \(aName) 执行", "Created and dispatched to \(aName)"))
                dismiss()
            } catch {
                self.error = error.localizedDescription
            }
            dispatching = false
        }
    }
}

// MARK: - Task-Level Snooze Picker Sheet (Desktop `TaskSnoozeMenu` Parity)

struct TaskSnoozeSheet: View {
    let title: String
    var currentSnoozedUntil: Int64? = nil
    let onSnooze: (Int64) -> Void
    var onUnsnooze: (() -> Void)? = nil
    @Environment(\.dismiss) private var dismiss

    @State private var showCustomPicker = false
    @State private var customDate: Date = TaskSnoozePreset.tomorrow.targetDate()

    private var hasActiveSnooze: Bool {
        guard let ts = currentSnoozedUntil, ts > 0 else { return false }
        return ts > Int64(Date().timeIntervalSince1970 * 1000)
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    WorkbenchCard(padding: 0) {
                        VStack(spacing: 0) {
                            let presets = TaskSnoozePreset.allCases
                            ForEach(Array(presets.enumerated()), id: \.element.id) { idx, preset in
                                Button {
                                    Haptics.light()
                                    let untilMs = Int64(preset.targetDate().timeIntervalSince1970 * 1000)
                                    onSnooze(untilMs)
                                    dismiss()
                                } label: {
                                    HStack(spacing: 11) {
                                        Image(systemName: "alarm")
                                            .font(.system(size: 14, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .frame(width: 20)
                                        Text(preset.label)
                                            .font(.system(size: 15, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                        Spacer()
                                        Text(preset.hint())
                                            .font(.system(size: 13).monospacedDigit())
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 12)
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)

                                if idx < presets.count - 1 {
                                    Divider().overlay(LeverTheme.hairline).padding(.leading, 45)
                                }
                            }
                        }
                    }

                    WorkbenchCard(padding: 0) {
                        VStack(spacing: 0) {
                            Button {
                                Haptics.light()
                                withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                                    showCustomPicker.toggle()
                                }
                            } label: {
                                HStack(spacing: 11) {
                                    Image(systemName: "calendar.badge.clock")
                                        .font(.system(size: 14, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .frame(width: 20)
                                    Text(L("自定义时间…", "Custom Time…"))
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                    Spacer()
                                    Image(systemName: showCustomPicker ? "chevron.up" : "chevron.down")
                                        .font(.system(size: 11.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.horizontal, 14)
                                .padding(.vertical, 12)
                                .contentShape(Rectangle())
                            }
                            .buttonStyle(.plain)

                            if showCustomPicker {
                                Divider().overlay(LeverTheme.hairline)
                                VStack(spacing: 12) {
                                    DatePicker(
                                        L("唤回时间", "Wake Time"),
                                        selection: $customDate,
                                        in: Date().addingTimeInterval(60)...Date().addingTimeInterval(365 * 86_400),
                                        displayedComponents: [.date, .hourAndMinute]
                                    )
                                    .font(.system(size: 14, weight: .medium))
                                    .environment(\.locale, AppLocalization.shared.locale)

                                    LiquidGlassProminentButton(
                                        title: L("暂缓至所选时间", "Snooze Until Selected Time"),
                                        systemImage: "alarm",
                                        size: .sm,
                                        fullWidth: true
                                    ) {
                                        let untilMs = Int64(customDate.timeIntervalSince1970 * 1000)
                                        guard untilMs > Int64(Date().timeIntervalSince1970 * 1000) else { return }
                                        onSnooze(untilMs)
                                        dismiss()
                                    }
                                }
                                .padding(14)
                            }
                        }
                    }

                    if hasActiveSnooze, let onUnsnooze {
                        LiquidGlassCapsuleButton(
                            title: L("立即唤回", "Unsnooze Now"),
                            systemImage: "bell",
                            size: .md,
                            fullWidth: true
                        ) {
                            onUnsnooze()
                            dismiss()
                        }
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, 12)
                .padding(.bottom, 24)
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .navigationTitle(title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }
            .onAppear {
                if let ts = currentSnoozedUntil, ts > Int64(Date().timeIntervalSince1970 * 1000) {
                    customDate = Date(timeIntervalSince1970: Double(ts) / 1000)
                } else {
                    customDate = TaskSnoozePreset.tomorrow.targetDate()
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }
}
