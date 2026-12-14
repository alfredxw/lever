import SwiftUI
import UIKit

// MARK: - Isolated Search Overlay Hosts (Zero RootContainerView / TabView Invalidation)

struct WorksSearchOverlayHost: View {
    let works: WorksStore?
    var presentation: SearchPresentationState
    let onOpenNote: (NoteRoute) -> Void

    var body: some View {
        if presentation.isMounted, let works {
            WorksSearchView(
                works: works,
                presentation: presentation,
                initialDeviceId: presentation.initialDeviceId,
                sessionToken: presentation.sessionToken,
                onOpenNote: onOpenNote
            )
            .id(presentation.sessionToken)
            .zIndex(10)
        }
    }
}

struct AutomationsSearchOverlayHost: View {
    let works: WorksStore?
    var presentation: SearchPresentationState
    let onOpenPlan: (PlanRoute) -> Void
    let onOpenRun: (RunRoute) -> Void

    var body: some View {
        if presentation.isMounted, let works {
            AutomationsSearchView(
                works: works,
                presentation: presentation,
                initialDeviceId: presentation.initialDeviceId,
                sessionToken: presentation.sessionToken,
                onOpenPlan: onOpenPlan,
                onOpenRun: onOpenRun
            )
            .id(presentation.sessionToken)
            .zIndex(10)
        }
    }
}

// MARK: - Shared 120Hz Morphing Search Overlay Scaffold

private struct WorkbenchSearchScaffold<Content: View>: View {
    var presentation: SearchPresentationState
    let sessionToken: Int
    let placeholder: String
    @Binding var searchText: String
    let devices: [DeviceInfo]
    @Binding var selectedDeviceId: String?
    @ViewBuilder let content: () -> Content

    @State private var expandedHeaderHeight: CGFloat
    @State private var cancelButtonWidth: CGFloat = 34
    @State private var hasExpandedOnce = false
    @Namespace private var glassMorphNamespace

    init(
        presentation: SearchPresentationState,
        sessionToken: Int,
        placeholder: String,
        searchText: Binding<String>,
        devices: [DeviceInfo],
        selectedDeviceId: Binding<String?>,
        @ViewBuilder content: @escaping () -> Content
    ) {
        self.presentation = presentation
        self.sessionToken = sessionToken
        self.placeholder = placeholder
        self._searchText = searchText
        self.devices = devices
        self._selectedDeviceId = selectedDeviceId
        self.content = content
        self._expandedHeaderHeight = State(initialValue: 58)
    }

    var body: some View {
        let isExpanded = presentation.isExpanded
        let travel = presentation.searchBarTravel

        rootLayout(isExpanded: isExpanded, travel: travel)
            .contentShape(Rectangle())
            .onAppear {
                presentation.triggerPendingExpand(forSession: sessionToken)
            }
            .onChange(of: presentation.isExpanded) { _, expanded in
                if expanded && !hasExpandedOnce {
                    hasExpandedOnce = true
                }
            }
            .onChange(of: devices) { _, list in
                if let current = selectedDeviceId, !list.contains(where: { $0.id == current }) {
                    selectedDeviceId = nil
                }
            }
    }

    @ViewBuilder
    private func rootLayout(isExpanded: Bool, travel: CGFloat) -> some View {
        let fromHeaderButton = presentation.origin == .headerButton
        let effectiveTravel: CGFloat = fromHeaderButton ? -6 : travel
        let listCollapsedOffset: CGFloat = fromHeaderButton ? 14 : travel * 0.55
        let fadeOutHeaderOnClose = fromHeaderButton && hasExpandedOnce && !isExpanded

        if #available(iOS 26.0, *) {
            ZStack(alignment: .top) {
                LeverTheme.canvas
                    .ignoresSafeArea()
                    .opacity(isExpanded ? 1 : 0)
                    .animation(
                        isExpanded ? .easeOut(duration: 0.18) : .easeIn(duration: 0.22),
                        value: isExpanded
                    )

                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        content()
                    }
                    .padding(.bottom, 28)
                }
                .scrollDismissesKeyboard(.interactively)
                .scrollEdgeEffectStyle(.soft, for: .top)
                .safeAreaBar(edge: .top, spacing: 0) {
                    Color.clear
                        .frame(height: expandedHeaderHeight)
                        .allowsHitTesting(false)
                }
                .offset(y: isExpanded ? 0 : listCollapsedOffset)
                .opacity(isExpanded ? 1 : 0)
                .allowsHitTesting(isExpanded)

                glassHeader(isExpanded: isExpanded)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                        if height > 0, abs(expandedHeaderHeight - height) > 0.5 {
                            expandedHeaderHeight = height
                        }
                    }
                    .opacity(fadeOutHeaderOnClose ? 0 : 1)
                    .offset(y: isExpanded ? 0 : effectiveTravel)
            }
        } else {
            ZStack(alignment: .top) {
                ZStack(alignment: .top) {
                    LeverTheme.canvas
                        .ignoresSafeArea(edges: .bottom)
                        .ignoresSafeArea(.keyboard)

                    ScrollView {
                        LazyVStack(alignment: .leading, spacing: 0) {
                            content()
                        }
                        .padding(.bottom, 28)
                    }
                    .scrollDismissesKeyboard(.interactively)
                    .allowsHitTesting(isExpanded)
                }
                .padding(.top, expandedHeaderHeight)
                .offset(y: isExpanded ? 0 : listCollapsedOffset)
                .opacity(isExpanded ? 1 : 0)

                legacyHeader(isExpanded: isExpanded)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                        if height > 0, abs(expandedHeaderHeight - height) > 0.5 {
                            expandedHeaderHeight = height
                        }
                    }
                    .opacity(fadeOutHeaderOnClose ? 0 : 1)
                    .offset(y: isExpanded ? 0 : effectiveTravel)
            }
        }
    }

    @available(iOS 26.0, *)
    private func glassHeader(isExpanded: Bool) -> some View {
        VStack(spacing: 10) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    searchCapsuleField(iconColor: LeverTheme.inkSecondary)
                        .padding(.horizontal, 14)
                        .frame(height: 40)
                        .contentShape(Capsule())
                        .glassEffect(.regular.interactive(), in: Capsule())
                        .glassEffectID("workbenchSearchBar", in: glassMorphNamespace)

                    if isExpanded && devices.count > 1 {
                        LiquidGlassDeviceFilterMenu(
                            hosts: devices,
                            selectedDeviceId: $selectedDeviceId,
                            size: 40
                        )
                    }

                    if isExpanded {
                        Button {
                            Haptics.light()
                            presentation.close()
                        } label: {
                            Image(systemName: "xmark")
                                .font(.system(size: 15, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 40, height: 40)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .glassEffect(.regular.interactive(), in: Circle())
                        .glassEffectID("workbenchSearchClose", in: glassMorphNamespace)
                        .glassEffectTransition(.matchedGeometry)
                        .accessibilityLabel(L("取消搜索", "Cancel search"))
                    }
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 10)
    }

    private func legacyHeader(isExpanded: Bool) -> some View {
        VStack(spacing: 10) {
            HStack(spacing: isExpanded ? 10 : 0) {
                searchCapsuleField(iconColor: LeverTheme.inkTertiary)
                    .padding(.horizontal, 14)
                    .frame(height: 40)
                    .background(LeverTheme.surfaceInset, in: Capsule())

                if isExpanded && devices.count > 1 {
                    LiquidGlassDeviceFilterMenu(
                        hosts: devices,
                        selectedDeviceId: $selectedDeviceId,
                        size: 36
                    )
                }

                Button {
                    Haptics.light()
                    presentation.close()
                } label: {
                    Text(L("取消", "Cancel"))
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .fixedSize()
                        .padding(.vertical, 6)
                        .padding(.horizontal, 2)
                }
                .buttonStyle(.plain)
                .opacity(isExpanded ? 1 : 0)
                .offset(x: isExpanded ? 0 : 12)
                .frame(width: isExpanded ? cancelButtonWidth : 0, alignment: .leading)
                .clipped()
                .allowsHitTesting(isExpanded)
                .accessibilityLabel(L("取消搜索", "Cancel search"))
            }
            .background {
                Text(L("取消", "Cancel"))
                    .font(.system(size: 15, weight: .medium))
                    .fixedSize()
                    .padding(.horizontal, 2)
                    .hidden()
                    .allowsHitTesting(false)
                    .onGeometryChange(for: CGFloat.self) { $0.size.width } action: { width in
                        if width > 0, abs(cancelButtonWidth - width) > 0.5 {
                            cancelButtonWidth = width
                        }
                    }
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 8)
        .padding(.bottom, 10)
        .background(LeverTheme.surface)
        .overlay(alignment: .bottom) {
            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
        }
    }

    private func searchCapsuleField(iconColor: Color) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 15, weight: .medium))
                .foregroundStyle(iconColor)

            SearchInputField(
                text: $searchText,
                placeholder: placeholder,
                focusToken: presentation.focusToken,
                resignToken: presentation.resignToken,
                onSubmit: {}
            )
            .frame(height: 24)

            if !searchText.isEmpty {
                Button {
                    searchText = ""
                    presentation.requestFocus()
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 16))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("清除搜索内容", "Clear search"))
            }
        }
    }
}

private func highlightedSearchText(_ text: String, query: String) -> AttributedString {
    var value = AttributedString(text)
    guard !query.isEmpty else { return value }
    for word in query.split(whereSeparator: \.isWhitespace) {
        var remainder = value.startIndex..<value.endIndex
        while let match = value[remainder].range(of: String(word), options: [.caseInsensitive, .diacriticInsensitive]) {
            value[match].inlinePresentationIntent = .stronglyEmphasized
            value[match].foregroundColor = LeverTheme.inkPrimary
            remainder = match.upperBound..<value.endIndex
        }
    }
    return value
}

// MARK: - Unified Works Search Overlay (Tasks + Notes Across All Sub-Tabs)

struct WorksSearchView: View {
    @Bindable var works: WorksStore
    var presentation: SearchPresentationState
    let initialDeviceId: String?
    let sessionToken: Int
    let onOpenNote: (NoteRoute) -> Void

    @State private var searchText = ""
    @State private var selectedDeviceId: String?
    @State private var scope: Scope = .all
    @State private var selectedTask: BoardTask?
    @State private var ftsMatchedNoteKeys: Set<String> = []
    @Namespace private var scopeNamespace

    private enum Scope: String, CaseIterable, Identifiable {
        case all
        case tasks
        case notes
        var id: String { rawValue }
        var label: String {
            switch self {
            case .all: L("全部", "All")
            case .tasks: L("任务", "Tasks")
            case .notes: L("笔记", "Notes")
            }
        }
    }

    init(
        works: WorksStore,
        presentation: SearchPresentationState,
        initialDeviceId: String?,
        sessionToken: Int,
        onOpenNote: @escaping (NoteRoute) -> Void
    ) {
        self.works = works
        self.presentation = presentation
        self.initialDeviceId = initialDeviceId
        self.sessionToken = sessionToken
        self.onOpenNote = onOpenNote
        self._selectedDeviceId = State(initialValue: initialDeviceId)
    }

    private var devices: [DeviceInfo] { works.devices }
    private var activeDeviceId: String? {
        guard let id = selectedDeviceId, devices.contains(where: { $0.id == id }) else { return nil }
        return id
    }
    private var scopedDevices: [String] {
        activeDeviceId.map { [$0] } ?? devices.map(\.id)
    }
    private var showDeviceBadge: Bool {
        devices.count > 1 && activeDeviceId == nil
    }
    private var term: String {
        searchText.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    private var lowerTerm: String { term.lowercased() }

    private func taskMatches(_ task: BoardTask, lowerTerm: String) -> Bool {
        guard !lowerTerm.isEmpty else { return task.status != .done && task.status != .closed }
        return task.title.lowercased().contains(lowerTerm)
            || task.project.lowercased().contains(lowerTerm)
            || task.body.lowercased().contains(lowerTerm)
            || task.reference.lowercased().contains(lowerTerm)
            || (task.noteTitle?.lowercased().contains(lowerTerm) == true)
            || (works.agentName(task.deviceId, task.agentId)?.lowercased().contains(lowerTerm) == true)
    }

    private func rankStatus(_ status: BoardTask.Status) -> Int {
        switch status {
        case .attention: 0
        case .review: 1
        case .unconfirmed: 2
        case .running: 3
        case .queued: 4
        case .todo: 5
        case .done: 6
        case .closed: 7
        }
    }

    private var matchedTasks: [BoardTask] {
        let q = lowerTerm
        let list = scopedDevices.flatMap(works.boardTasks).filter { taskMatches($0, lowerTerm: q) }
        let sorted = list.sorted { a, b in
            let ra = rankStatus(a.status)
            let rb = rankStatus(b.status)
            if ra != rb { return ra < rb }
            let pa = WorksStore.priorityRank(a.priority)
            let pb = WorksStore.priorityRank(b.priority)
            if pa != pb { return pa < pb }
            return a.title < b.title
        }
        return q.isEmpty ? Array(sorted.prefix(24)) : sorted
    }

    private var matchedNotes: [(noteKey: String, device: String, note: TaskNoteSummary)] {
        let q = lowerTerm
        let list: [(noteKey: String, device: String, note: TaskNoteSummary)] = scopedDevices.flatMap { dev -> [(noteKey: String, device: String, note: TaskNoteSummary)] in
            (works.works[dev]?.notes ?? [])
                .filter { q.isEmpty ? $0.state == "active" : $0.state != "deleted" }
                .map { (noteKey: WorksStore.key(dev, $0.id), device: dev, note: $0) }
        }
        .filter { entry in
            q.isEmpty
                || works.matchesNoteSearch(entry.device, entry.note, term: q)
                || ftsMatchedNoteKeys.contains(entry.noteKey)
        }
        .sorted { lhs, rhs in
            let lt = works.noteUpdatedAt(lhs.device, lhs.note)
            let rt = works.noteUpdatedAt(rhs.device, rhs.note)
            if lt != rt { return lt > rt }
            let cmp = lhs.note.title.localizedStandardCompare(rhs.note.title)
            if cmp != .orderedSame { return cmp == .orderedAscending }
            return lhs.noteKey < rhs.noteKey
        }
        return q.isEmpty ? Array(list.prefix(30)) : list
    }

    private var allDevicesTotalMatches: Int {
        guard activeDeviceId != nil else { return 0 }
        let q = lowerTerm
        let tCount = scope == .notes ? 0 : devices.map(\.id).flatMap(works.boardTasks).filter { taskMatches($0, lowerTerm: q) }.count
        let nCount = scope == .tasks ? 0 : devices.map(\.id).flatMap { dev in
            (works.works[dev]?.notes ?? [])
                .filter { q.isEmpty ? $0.state == "active" : $0.state != "deleted" }
                .filter {
                    q.isEmpty
                        || works.matchesNoteSearch(dev, $0, term: q)
                        || ftsMatchedNoteKeys.contains(WorksStore.key(dev, $0.id))
                }
        }.count
        return tCount + nCount
    }

    var body: some View {
        WorkbenchSearchScaffold(
            presentation: presentation,
            sessionToken: sessionToken,
            placeholder: L("搜索任务、项目、笔记或 Agent", "Search tasks, projects, notes, or agents"),
            searchText: $searchText,
            devices: devices,
            selectedDeviceId: $selectedDeviceId
        ) {
            scopeHeaderRow

            let tasks = scope == .notes ? [] : matchedTasks
            let notes = scope == .tasks ? [] : matchedNotes

            if tasks.isEmpty && notes.isEmpty {
                emptyResultView
            } else {
                if !tasks.isEmpty {
                    sectionLabel(term.isEmpty ? L("活跃任务", "Active Tasks") : L("任务 (\(tasks.count))", "Tasks (\(tasks.count))"))
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    ForEach(Array(tasks.enumerated()), id: \.element.id) { idx, task in
                        taskResultRow(task)
                        if idx < tasks.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 52)
                                .background(LeverTheme.surface)
                        }
                    }
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if !notes.isEmpty {
                    sectionLabel(term.isEmpty ? L("工作笔记", "Work Notes") : L("笔记 (\(notes.count))", "Notes (\(notes.count))"))
                        .padding(.top, tasks.isEmpty ? 0 : 10)
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    ForEach(Array(notes.enumerated()), id: \.element.noteKey) { idx, entry in
                        noteResultRow((entry.device, entry.note))
                        if idx < notes.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 52)
                                .background(LeverTheme.surface)
                        }
                    }
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }
            }
        }
        .sheet(item: $selectedTask) { task in
            TaskDetailView(works: works, task: task) { noteId in
                let dev = task.deviceId
                selectedTask = nil
                presentation.requestResign()
                onOpenNote(NoteRoute(deviceId: dev, noteId: noteId))
            }
        }
        .task(id: "\(lowerTerm)|\(devices.map(\.id).joined(separator: ","))") {
            guard !lowerTerm.isEmpty else {
                if !ftsMatchedNoteKeys.isEmpty { ftsMatchedNoteKeys = [] }
                return
            }
            ftsMatchedNoteKeys = await works.searchNoteKeys(term: lowerTerm, devices: devices.map(\.id))
        }
    }

    private var scopeHeaderRow: some View {
        HStack(spacing: 8) {
            Text(term.isEmpty ? L("快速跳转", "Quick Jump") : L("搜索范围", "Scope"))
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)

            Spacer(minLength: 8)

            HStack(spacing: 2) {
                ForEach(Scope.allCases) { item in
                    let active = scope == item
                    Button {
                        guard scope != item else { return }
                        Haptics.light()
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                            scope = item
                        }
                    } label: {
                        Text(item.label)
                            .font(.system(size: 12, weight: active ? .semibold : .medium))
                            .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                            .padding(.horizontal, 10)
                            .frame(height: 25)
                            .background {
                                if active {
                                    Capsule()
                                        .fill(LeverTheme.segmentedThumb)
                                        .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                                        .matchedGeometryEffect(id: "worksSearchScope", in: scopeNamespace)
                                }
                            }
                            .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(2)
            .background(LeverTheme.surfaceInset, in: Capsule())
        }
        .padding(.horizontal, 16)
        .padding(.top, 10)
        .padding(.bottom, 8)
    }

    private func sectionLabel(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.horizontal, 16)
            .padding(.top, 6)
            .padding(.bottom, 6)
    }

    private func taskResultRow(_ task: BoardTask) -> some View {
        let agentName = works.agentName(task.deviceId, task.agentId)
        let dlLabel = task.deadlineLabel(allDayTime: works.allDayTime(for: task.deviceId))
        var metaParts: [String] = []
        if !task.project.isEmpty { metaParts.append("#\(task.project)") }
        if let agentName { metaParts.append(agentName) }
        if !task.reference.isEmpty { metaParts.append(task.reference) }
        else if let nt = task.noteTitle, !nt.isEmpty { metaParts.append(L("笔记：\(nt)", "Note: \(nt)")) }
        if let dlLabel { metaParts.append(dlLabel) }
        if showDeviceBadge, let devName = works.device(task.deviceId)?.name { metaParts.append(devName) }
        let subtitle = metaParts.joined(separator: " · ")

        return Button {
            Haptics.light()
            presentation.requestResign()
            selectedTask = task
        } label: {
            HStack(spacing: 12) {
                TaskStatusGlyph(status: task.status)
                    .frame(width: 24, height: 24)

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(highlightedSearchText(task.title, query: term))
                            .font(.system(size: 15, weight: task.status == .done || task.status == .closed ? .regular : .medium))
                            .foregroundStyle(task.status == .done || task.status == .closed ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .strikethrough(task.status == .done)
                            .lineLimit(1)

                        Spacer(minLength: 4)

                        WorkbenchStatusPill(
                            text: task.status.label,
                            tone: task.status.pillTone
                        )
                    }

                    if !subtitle.isEmpty {
                        Text(highlightedSearchText(subtitle, query: term))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func noteResultRow(_ entry: (device: String, note: TaskNoteSummary)) -> some View {
        let key = WorksStore.key(entry.device, entry.note.id)
        let rawTitle = works.drafts[key]?.title ?? entry.note.title
        let shownTitle = rawTitle.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? L("未命名笔记", "Untitled Note") : rawTitle
        let shownProject = works.drafts[key]?.project ?? entry.note.project
        let snippet = works.noteBodySnippet(entry.device, entry.note.id, matching: lowerTerm)
            ?? works.noteFirstPreviewLine(entry.device, entry.note.id, excludingTitle: shownTitle)
        let stats = works.noteTaskStats(entry.device, noteId: entry.note.id)

        return Button {
            Haptics.light()
            presentation.requestResign()
            onOpenNote(NoteRoute(deviceId: entry.device, noteId: entry.note.id))
        } label: {
            HStack(spacing: 12) {
                ZStack {
                    RoundedRectangle(cornerRadius: 7, style: .continuous)
                        .fill(LeverTheme.surfaceInset)
                        .frame(width: 28, height: 28)
                    Image(systemName: "doc.text")
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(highlightedSearchText(shownTitle, query: term))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if entry.note.state == "archived" {
                            Text(L("已归档", "Archived"))
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1.5)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }

                        if let proj = shownProject, !proj.isEmpty {
                            Text(highlightedSearchText("#\(proj)", query: term))
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }

                        Spacer(minLength: 4)

                        if stats.total > 0 {
                            HStack(spacing: 3) {
                                Image(systemName: "checklist")
                                    .font(.system(size: 10, weight: .semibold))
                                Text("\(stats.done)/\(stats.total)")
                                    .font(.system(size: 11, weight: .medium).monospacedDigit())
                            }
                            .foregroundStyle(stats.running > 0 ? LeverTheme.runningEmerald : LeverTheme.inkTertiary)
                        }
                    }

                    if let snippet, !snippet.isEmpty {
                        Text(highlightedSearchText(snippet, query: term))
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    } else if showDeviceBadge, let devName = works.device(entry.device)?.name {
                        Text(devName)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private var emptyResultView: some View {
        VStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(term.isEmpty ? L("当前范围内暂无任务或笔记", "No tasks or notes in this scope") : L("未找到与「\(term)」相关的任务或笔记", "No tasks or notes matching \"\(term)\""))
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
            if activeDeviceId != nil {
                let allCount = allDevicesTotalMatches
                if allCount > 0 {
                    Button(L("在全部设备中查看 (\(allCount))", "Show across all devices (\(allCount))")) {
                        Haptics.light()
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            selectedDeviceId = nil
                        }
                    }
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .buttonStyle(.plain)
                    .padding(.top, 4)
                }
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
        .padding(.horizontal, 24)
    }
}

// MARK: - Unified Automations Search Overlay (Runs + Plans Across All Sub-Tabs)

struct AutomationsSearchView: View {
    @Bindable var works: WorksStore
    var presentation: SearchPresentationState
    let initialDeviceId: String?
    let sessionToken: Int
    let onOpenPlan: (PlanRoute) -> Void
    let onOpenRun: (RunRoute) -> Void

    @State private var searchText = ""
    @State private var selectedDeviceId: String?
    @State private var scope: Scope = .all
    @Namespace private var scopeNamespace

    private enum Scope: String, CaseIterable, Identifiable {
        case all
        case runs
        case plans
        var id: String { rawValue }
        var label: String {
            switch self {
            case .all: L("全部", "All")
            case .runs: L("产物", "Outputs")
            case .plans: L("计划", "Plans")
            }
        }
    }

    init(
        works: WorksStore,
        presentation: SearchPresentationState,
        initialDeviceId: String?,
        sessionToken: Int,
        onOpenPlan: @escaping (PlanRoute) -> Void,
        onOpenRun: @escaping (RunRoute) -> Void
    ) {
        self.works = works
        self.presentation = presentation
        self.initialDeviceId = initialDeviceId
        self.sessionToken = sessionToken
        self.onOpenPlan = onOpenPlan
        self.onOpenRun = onOpenRun
        self._selectedDeviceId = State(initialValue: initialDeviceId)
    }

    private var devices: [DeviceInfo] { works.devices }
    private var activeDeviceId: String? {
        guard let id = selectedDeviceId, devices.contains(where: { $0.id == id }) else { return nil }
        return id
    }
    private var showDeviceBadge: Bool {
        devices.count > 1 && activeDeviceId == nil
    }
    private var term: String {
        searchText.trimmingCharacters(in: .whitespacesAndNewlines)
    }
    private var lowerTerm: String { term.lowercased() }

    private func inScope(_ dev: String) -> Bool {
        activeDeviceId == nil || activeDeviceId == dev
    }

    private func planMatches(_ device: String, _ plan: Automation, lowerTerm: String) -> Bool {
        guard !lowerTerm.isEmpty else { return true }
        if plan.name.lowercased().contains(lowerTerm) || plan.prompt.lowercased().contains(lowerTerm) {
            return true
        }
        if scheduleSummary(plan.trigger).lowercased().contains(lowerTerm) {
            return true
        }
        return plan.effectiveTargets.contains { target in
            works.agentName(device, target.agentId)?.lowercased().contains(lowerTerm) == true
        }
    }

    private func runMatches(_ device: String, _ run: AutomationRun, lowerTerm: String) -> Bool {
        let plan = works.plan(device, run.automationId)
        guard !lowerTerm.isEmpty else {
            return !works.isSilentOutcome(run, plan: plan)
        }
        if run.name.lowercased().contains(lowerTerm)
            || (run.summary?.lowercased().contains(lowerTerm) == true)
            || (run.error?.lowercased().contains(lowerTerm) == true) {
            return true
        }
        if let agentTitle = works.resolveRunAgentRecord(device, run: run, plan: plan)?.title,
           agentTitle.lowercased().contains(lowerTerm) {
            return true
        }
        if let findings = run.reportItems, findings.contains(where: { $0.lowercased().contains(lowerTerm) }) {
            return true
        }
        if let prs = run.pullRequests, prs.contains(where: { $0.number.lowercased().contains(lowerTerm) || $0.repository.lowercased().contains(lowerTerm) }) {
            return true
        }
        return false
    }

    private var matchedPlans: [(device: String, plan: Automation)] {
        let q = lowerTerm
        let list = works.plans.filter { inScope($0.device) && planMatches($0.device, $0.plan, lowerTerm: q) }
        return q.isEmpty ? Array(list.prefix(20)) : list
    }

    private var matchedRuns: [(device: String, run: AutomationRun)] {
        let q = lowerTerm
        let list = works.runs.filter { inScope($0.device) && runMatches($0.device, $0.run, lowerTerm: q) }
        return q.isEmpty ? Array(list.prefix(25)) : list
    }

    private var allDevicesTotalMatches: Int {
        guard activeDeviceId != nil else { return 0 }
        let q = lowerTerm
        let pCount = scope == .runs ? 0 : works.plans.filter { planMatches($0.device, $0.plan, lowerTerm: q) }.count
        let rCount = scope == .plans ? 0 : works.runs.filter { runMatches($0.device, $0.run, lowerTerm: q) }.count
        return pCount + rCount
    }

    var body: some View {
        WorkbenchSearchScaffold(
            presentation: presentation,
            sessionToken: sessionToken,
            placeholder: L("搜索自动化计划、运行产物或 Agent", "Search automations, outputs, or agents"),
            searchText: $searchText,
            devices: devices,
            selectedDeviceId: $selectedDeviceId
        ) {
            scopeHeaderRow

            let plans = scope == .runs ? [] : matchedPlans
            let runs = scope == .plans ? [] : matchedRuns

            if plans.isEmpty && runs.isEmpty {
                emptyResultView
            } else {
                if !plans.isEmpty {
                    sectionLabel(term.isEmpty ? L("自动化计划", "Automations") : L("计划 (\(plans.count))", "Plans (\(plans.count))"))
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    ForEach(Array(plans.enumerated()), id: \.element.plan.id) { idx, entry in
                        planResultRow(entry)
                        if idx < plans.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 56)
                                .background(LeverTheme.surface)
                        }
                    }
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if !runs.isEmpty {
                    sectionLabel(term.isEmpty ? L("最近运行产物", "Recent Outputs") : L("运行记录 (\(runs.count))", "Runs (\(runs.count))"))
                        .padding(.top, plans.isEmpty ? 0 : 10)
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                    ForEach(Array(runs.enumerated()), id: \.element.run.id) { idx, entry in
                        runResultRow(entry)
                        if idx < runs.count - 1 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                                .padding(.leading, 52)
                                .background(LeverTheme.surface)
                        }
                    }
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }
            }
        }
    }

    private var scopeHeaderRow: some View {
        HStack(spacing: 8) {
            Text(term.isEmpty ? L("快速跳转", "Quick Jump") : L("搜索范围", "Scope"))
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)

            Spacer(minLength: 8)

            HStack(spacing: 2) {
                ForEach(Scope.allCases) { item in
                    let active = scope == item
                    Button {
                        guard scope != item else { return }
                        Haptics.light()
                        withAnimation(.spring(response: 0.25, dampingFraction: 0.86)) {
                            scope = item
                        }
                    } label: {
                        Text(item.label)
                            .font(.system(size: 12, weight: active ? .semibold : .medium))
                            .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                            .padding(.horizontal, 10)
                            .frame(height: 25)
                            .background {
                                if active {
                                    Capsule()
                                        .fill(LeverTheme.segmentedThumb)
                                        .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                                        .matchedGeometryEffect(id: "automationsSearchScope", in: scopeNamespace)
                                }
                            }
                            .contentShape(Capsule())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(2)
            .background(LeverTheme.surfaceInset, in: Capsule())
        }
        .padding(.horizontal, 16)
        .padding(.top, 10)
        .padding(.bottom, 8)
    }

    private func sectionLabel(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.horizontal, 16)
            .padding(.top, 6)
            .padding(.bottom, 6)
    }

    private func planResultRow(_ entry: (device: String, plan: Automation)) -> some View {
        let subtitleParts: [String] = {
            var out = [scheduleSummary(entry.plan.trigger), nextRunSummary(entry.plan)]
            if showDeviceBadge, let devName = works.device(entry.device)?.name {
                out.append(devName)
            }
            return out
        }()

        return Button {
            Haptics.light()
            presentation.requestResign()
            onOpenPlan(PlanRoute(deviceId: entry.device, planId: entry.plan.id))
        } label: {
            HStack(spacing: 12) {
                AgentAvatarStack(
                    store: works.store,
                    deviceId: entry.device,
                    agentIds: entry.plan.effectiveTargets.map(\.agentId),
                    size: 30
                )

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(highlightedSearchText(entry.plan.name, query: term))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(entry.plan.enabled ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                            .lineLimit(1)

                        Spacer(minLength: 4)

                        if let recent = entry.plan.recentRuns, !recent.isEmpty {
                            AutomationPulseDots(runs: recent)
                        }
                    }

                    Text(highlightedSearchText(subtitleParts.joined(separator: " · "), query: term))
                        .font(.system(size: 12.5).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func runResultRow(_ entry: (device: String, run: AutomationRun)) -> some View {
        let plan = works.plan(entry.device, entry.run.automationId)
        let agentRec = works.resolveRunAgentRecord(entry.device, run: entry.run, plan: plan)
        let silent = works.isSilentOutcome(entry.run, plan: plan)
        let statusInfo = runStatusMeta(entry.run.status, silent: silent)
        let preview = (entry.run.error ?? entry.run.summary).map(WorksDateFormatting.cleanPreview) ?? ""
        let timeStr = WorksDateFormatting.formatCompactRunTime(entry.run.createdAt)

        return Button {
            Haptics.light()
            presentation.requestResign()
            onOpenRun(RunRoute(deviceId: entry.device, runId: entry.run.id))
        } label: {
            HStack(spacing: 12) {
                if let rec = agentRec {
                    AgentAvatarView(
                        name: rec.title ?? "AG",
                        avatar: rec.avatar,
                        avatarSpec: rec.avatarSpec,
                        deviceId: entry.device,
                        store: works.store,
                        seed: rec.id,
                        size: 28
                    )
                } else {
                    Image(systemName: "infinity.circle")
                        .font(.system(size: 20))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .frame(width: 28, height: 28)
                }

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(highlightedSearchText(entry.run.name, query: term))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        Spacer(minLength: 4)

                        Text(timeStr)
                            .font(.system(size: 11.5).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)

                        let handled = entry.run.status == "failed" && works.isAutomationRunDone(entry.device, entry.run)
                        if handled {
                            WorkbenchStatusPill(
                                text: L("已处理", "Handled"),
                                systemImage: "checkmark",
                                tone: .neutral
                            )
                        }

                        WorkbenchStatusPill(
                            text: statusInfo.label,
                            showDot: true,
                            tone: statusInfo.tone
                        )
                    }

                    if !preview.isEmpty {
                        Text(highlightedSearchText(preview, query: term))
                            .font(.system(size: 12.5))
                            .foregroundStyle(entry.run.error != nil ? LeverTheme.approvalAmber : LeverTheme.inkTertiary)
                            .lineLimit(1)
                    } else if showDeviceBadge, let devName = works.device(entry.device)?.name {
                        Text(devName)
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private var emptyResultView: some View {
        VStack(spacing: 8) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 28, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(term.isEmpty ? L("暂无可展示的自动化计划或产物", "No automations or outputs to show") : L("未找到与「\(term)」相关的自动化记录", "No automations matching \"\(term)\""))
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
            if activeDeviceId != nil {
                let allCount = allDevicesTotalMatches
                if allCount > 0 {
                    Button(L("在全部设备中查看 (\(allCount))", "Show across all devices (\(allCount))")) {
                        Haptics.light()
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                            selectedDeviceId = nil
                        }
                    }
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 6)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                    .buttonStyle(.plain)
                    .padding(.top, 4)
                }
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 64)
        .padding(.horizontal, 24)
    }
}
