import Observation
import SwiftUI
import UIKit

/// Coordinates the in-place morphing Search overlay without invalidating `RootContainerView`
/// or `FeedView`'s Agent list on open/close transitions.
@Observable
@MainActor
final class SearchPresentationState {
    enum Origin: Equatable {
        case inlineBar
        case headerButton
    }

    var isMounted = false
    var isExpanded = false
    var initialDeviceId: String? = nil
    var origin: Origin = .inlineBar
    var sessionToken = 0
    var focusToken = 0
    var resignToken = 0
    var searchBarTravel: CGFloat = 46

    @ObservationIgnored private var dismissTask: Task<Void, Never>?
    @ObservationIgnored private var openToken = 0
    @ObservationIgnored private var pendingExpandSession: Int? = nil

    func open(initialDeviceId: String?, origin: Origin = .inlineBar, travel: CGFloat? = nil) {
        dismissTask?.cancel()
        dismissTask = nil
        openToken &+= 1
        self.initialDeviceId = initialDeviceId
        self.origin = origin
        if let travel {
            self.searchBarTravel = travel
        } else if origin == .headerButton {
            self.searchBarTravel = 0
        }

        if !isMounted {
            sessionToken &+= 1
            pendingExpandSession = sessionToken
            isExpanded = false
            isMounted = true
        } else {
            pendingExpandSession = nil
            focusToken &+= 1
            withAnimation(.spring(duration: 0.30, bounce: 0.0)) {
                isExpanded = true
            }
        }
    }

    func triggerPendingExpand(forSession session: Int) {
        guard isMounted, pendingExpandSession == session, !isExpanded else { return }
        pendingExpandSession = nil
        let currentOpen = openToken
        // Wait one runloop turn after the collapsed overlay frame has committed so
        // keyboard activation and the upward search-bar spring start in exact lockstep.
        DispatchQueue.main.async { [weak self] in
            guard let self, self.openToken == currentOpen, self.isMounted, !self.isExpanded else { return }
            self.focusToken &+= 1
            withAnimation(.spring(duration: 0.30, bounce: 0.0)) {
                self.isExpanded = true
            }
        }
    }

    func requestFocus() {
        focusToken &+= 1
    }

    func requestResign() {
        resignToken &+= 1
        dismissKeyboard()
    }

    func close() {
        guard isMounted else { return }
        dismissTask?.cancel()
        openToken &+= 1
        pendingExpandSession = nil
        resignToken &+= 1
        dismissKeyboard()
        withAnimation(.spring(duration: 0.26, bounce: 0.0)) {
            isExpanded = false
        }
        let closeToken = openToken
        dismissTask = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(300))
            guard !Task.isCancelled, let self, self.openToken == closeToken, !self.isExpanded else { return }
            self.isMounted = false
        }
    }

    func dismissImmediately() {
        let hadTask = dismissTask != nil
        dismissTask?.cancel()
        dismissTask = nil
        guard isExpanded || isMounted || pendingExpandSession != nil || hadTask else { return }
        openToken &+= 1
        pendingExpandSession = nil
        resignToken &+= 1
        if isExpanded { isExpanded = false }
        if isMounted { isMounted = false }
    }
}

/// Isolated host view so `RootContainerView` and `TabView` never re-evaluate when Search opens/closes.
struct SearchOverlayHost: View {
    let store: LeverStore
    let works: WorksStore?
    var presentation: SearchPresentationState
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void
    let onOpenNote: (NoteRoute) -> Void

    var body: some View {
        if presentation.isMounted {
            SearchView(
                store: store,
                works: works,
                presentation: presentation,
                initialDeviceId: presentation.initialDeviceId,
                sessionToken: presentation.sessionToken,
                onOpenChat: onOpenChat,
                onOpenTopic: onOpenTopic,
                onOpenNote: onOpenNote
            )
            .id(presentation.sessionToken)
            .zIndex(10)
        }
    }
}

/// Dedicated global Search overlay morphed seamlessly in-place from `FeedView`:
/// - Native iOS 26 Liquid Glass search capsule & circular close button inside `GlassEffectContainer`
/// - Glides smoothly up from FeedView's exact search-bar position in lockstep with keyboard presentation
/// - Default empty-query state presents recent Topics & Chats chronologically across all Agents
///   with a compact inline filter (`全部` / `话题` / `对话`) and optional multi-device switcher
/// - Non-empty query runs local FTS5 full-text search across Agents, Chats, Topics, Messages, and Notes,
///   and progressively merges full-history matches from online paired Host nodes
struct SearchView: View {
    @Bindable var store: LeverStore
    let works: WorksStore?
    var presentation: SearchPresentationState
    let initialDeviceId: String?
    let sessionToken: Int
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void
    let onOpenNote: (NoteRoute) -> Void

    @State private var searchText = ""
    @State private var selectedDeviceId: String?
    @State private var recentFilter: RecentFilter = .all
    @State private var searchHits: [GlobalSearchHit] = []
    @State private var ftsNoteKeys: Set<String> = []
    @State private var completedSearchQuery = ""
    @State private var isSearching = false
    @State private var expandedHeaderHeight: CGFloat
    @State private var cancelButtonWidth: CGFloat = 34
    @State private var hasExpandedOnce = false
    @Namespace private var recentFilterNamespace
    @Namespace private var glassMorphNamespace

    private enum RecentFilter: String, CaseIterable, Identifiable {
        case all
        case topic
        case chat
        var id: String { rawValue }

        var label: String {
            switch self {
            case .all: return L("全部", "All")
            case .topic: return L("话题", "Topics")
            case .chat: return L("对话", "Chats")
            }
        }

        var itemKind: RecentConversationItem.Kind? {
            switch self {
            case .all: return nil
            case .topic: return .topic
            case .chat: return .chat
            }
        }
    }

    private struct SearchTaskKey: Hashable {
        let query: String
        let revision: Int
    }

    init(
        store: LeverStore,
        works: WorksStore? = nil,
        presentation: SearchPresentationState,
        initialDeviceId: String?,
        sessionToken: Int,
        onOpenChat: @escaping (ChatRoute) -> Void,
        onOpenTopic: @escaping (TopicRoute) -> Void,
        onOpenNote: @escaping (NoteRoute) -> Void = { _ in }
    ) {
        self.store = store
        self.works = works
        self.presentation = presentation
        self.initialDeviceId = initialDeviceId
        self.sessionToken = sessionToken
        self.onOpenChat = onOpenChat
        self.onOpenTopic = onOpenTopic
        self.onOpenNote = onOpenNote
        _selectedDeviceId = State(initialValue: initialDeviceId)
        _expandedHeaderHeight = State(initialValue: 58)
    }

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

    private var showDeviceBadge: Bool {
        hasMultipleDevices && activeSelectedDeviceId == nil
    }

    private var trimmedQuery: String {
        searchText.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private var allDeviceMatchingRecentCount: Int {
        store.recentConversationCount(deviceId: nil, kind: recentFilter.itemKind)
    }

    private var recentItems: [RecentConversationItem] {
        store.recentConversations(
            deviceId: activeSelectedDeviceId,
            kind: recentFilter.itemKind,
            limit: 60
        )
    }

    private var filteredSearchHits: [GlobalSearchHit] {
        guard let deviceId = activeSelectedDeviceId else { return searchHits }
        return searchHits.filter { $0.deviceId == deviceId }
    }

    private struct NoteHitEntry: Identifiable, Equatable {
        let id: String
        let deviceId: String
        let deviceName: String
        let note: TaskNoteSummary
        let snippet: String?
    }

    private var filteredNoteHits: [NoteHitEntry] {
        guard let works, !trimmedQuery.isEmpty else { return [] }
        let lower = trimmedQuery.lowercased()
        let hosts: [DeviceInfo] = if let deviceId = activeSelectedDeviceId {
            store.hostDevices.filter { $0.id == deviceId }
        } else {
            store.hostDevices
        }
        var results: [(updatedAt: Int64, entry: NoteHitEntry)] = []
        for dev in hosts {
            for note in works.works[dev.id]?.notes ?? [] {
                if note.state == "deleted" { continue }
                let key = WorksStore.key(dev.id, note.id)
                let matched = ftsNoteKeys.contains(key) || works.matchesNoteSearch(dev.id, note, term: lower)
                if !matched { continue }
                let snippet = works.noteBodySnippet(dev.id, note.id, matching: lower)
                    ?? works.noteFirstPreviewLine(dev.id, note.id, excludingTitle: note.title)
                results.append((
                    updatedAt: works.noteUpdatedAt(dev.id, note),
                    entry: NoteHitEntry(
                        id: key,
                        deviceId: dev.id,
                        deviceName: dev.name,
                        note: note,
                        snippet: snippet
                    )
                ))
            }
        }
        results.sort { $0.updatedAt > $1.updatedAt }
        return Array(results.prefix(20).map(\.entry))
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
            .onChange(of: store.hostDevices) { _, hosts in
                if let current = selectedDeviceId, !hosts.contains(where: { $0.id == current }) {
                    selectedDeviceId = nil
                }
            }
            .task(id: SearchTaskKey(query: trimmedQuery, revision: trimmedQuery.isEmpty ? 0 : store.dataVersion)) {
                guard !trimmedQuery.isEmpty else {
                    if !searchHits.isEmpty { searchHits = [] }
                    if !ftsNoteKeys.isEmpty { ftsNoteKeys = [] }
                    if !completedSearchQuery.isEmpty { completedSearchQuery = "" }
                    if isSearching { isSearching = false }
                    return
                }
                isSearching = true
                do { try await Task.sleep(for: .milliseconds(40)) } catch { return }
                let deviceIds = store.hostDevices.map(\.id)
                async let localTask = store.globalSearch(query: trimmedQuery)
                async let noteKeysTask: Set<String> = works?.searchNoteKeys(term: trimmedQuery, devices: deviceIds) ?? []
                let (localHits, noteKeys) = await (localTask, noteKeysTask)
                guard !Task.isCancelled else { return }
                searchHits = localHits
                ftsNoteKeys = noteKeys
                completedSearchQuery = trimmedQuery
                if !localHits.isEmpty || !noteKeys.isEmpty {
                    isSearching = false
                }
                // Progressively merge full-history matches from online paired Host nodes.
                let remoteHits = await store.searchRemoteMessages(query: trimmedQuery)
                guard !Task.isCancelled else { return }
                if !remoteHits.isEmpty {
                    searchHits = store.mergeGlobalSearchHits(local: localHits, remote: remoteHits)
                }
                isSearching = false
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
                // Full-screen canvas crossfading cleanly over FeedView & bottom Liquid Glass TabBar
                // slightly ahead of the incoming list to avoid double-text ghosting mid-transition.
                LeverTheme.canvas
                    .ignoresSafeArea()
                    .opacity(isExpanded ? 1 : 0)
                    .animation(
                        isExpanded ? .easeOut(duration: 0.18) : .easeIn(duration: 0.22),
                        value: isExpanded
                    )

                // Results scroll behind the floating Liquid Glass search capsule with native soft edge feathering.
                // Constant top safe-area placeholder keeps layout zero-thrash during the morph animation.
                ScrollView {
                    LazyVStack(spacing: 0) {
                        if trimmedQuery.isEmpty {
                            recentSection
                        } else {
                            searchResultsSection
                        }
                    }
                    .padding(.bottom, 24)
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

                // Floating Liquid Glass search bar + circular close button gliding up from FeedView's exact slot
                // (or gliding cleanly in-place from the top bar when opened via compact search button).
                // Keep initial mount at opacity 1 with no scaleEffect so iOS 26 GlassEffectContainer
                // preserves full button hit-testing across open/close transitions.
                glassSearchHeader(isExpanded: isExpanded)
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
                        LazyVStack(spacing: 0) {
                            if trimmedQuery.isEmpty {
                                recentSection
                            } else {
                                searchResultsSection
                            }
                        }
                        .padding(.bottom, 24)
                    }
                    .scrollDismissesKeyboard(.interactively)
                    .allowsHitTesting(isExpanded)
                }
                .padding(.top, expandedHeaderHeight)
                .offset(y: isExpanded ? 0 : listCollapsedOffset)
                .opacity(isExpanded ? 1 : 0)

                legacySearchHeader(isExpanded: isExpanded)
                    .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { height in
                        if height > 0, abs(expandedHeaderHeight - height) > 0.5 {
                            expandedHeaderHeight = height
                        }
                    }
                    .opacity(fadeOutHeaderOnClose ? 0 : 1)
                    .offset(y: isExpanded ? 0 : effectiveTravel)

                Color.clear
                    .frame(height: 0)
                    .frame(maxWidth: .infinity)
                    .overlay(alignment: .bottom) {
                        LeverTheme.surface
                            .frame(height: 120)
                    }
                    .allowsHitTesting(false)
            }
        }
    }

    // MARK: - Top Search Bar + Close/Cancel + Optional Device Filter

    @available(iOS 26.0, *)
    private func glassSearchHeader(isExpanded: Bool) -> some View {
        VStack(spacing: 10) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    searchCapsuleField(iconColor: LeverTheme.inkSecondary)
                        .padding(.horizontal, 14)
                        .frame(height: 40)
                        .contentShape(Capsule())
                        .glassEffect(.regular.interactive(), in: Capsule())
                        .glassEffectID("searchBar", in: glassMorphNamespace)

                    if isExpanded && hasMultipleDevices {
                        LiquidGlassDeviceFilterMenu(
                            hosts: store.hostDevices,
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
                        .glassEffectID("searchClose", in: glassMorphNamespace)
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

    private func legacySearchHeader(isExpanded: Bool) -> some View {
        VStack(spacing: 10) {
            HStack(spacing: isExpanded ? 10 : 0) {
                searchCapsuleField(iconColor: LeverTheme.inkTertiary)
                    .padding(.horizontal, 14)
                    .frame(height: 40)
                    .background(LeverTheme.surfaceInset, in: Capsule())

                if isExpanded && hasMultipleDevices {
                    LiquidGlassDeviceFilterMenu(
                        hosts: store.hostDevices,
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
                placeholder: L("搜索 Agent、对话、话题或消息", "Search Agents, chats, topics, or messages"),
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

    // MARK: - Recent Topics & Chats Section

    @ViewBuilder
    private var recentSection: some View {
        let items = recentItems
        let pinnedItems = items.filter(\.isPinned)
        let unpinnedItems = items.filter { !$0.isPinned }
        let pinnedLastId = pinnedItems.last?.id
        let unpinnedLastId = unpinnedItems.last?.id

        if items.isEmpty {
            HStack(spacing: 8) {
                Text(L("最近话题与对话", "Recent Topics & Chats"))
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)

                Spacer(minLength: 8)

                recentKindToggle
            }
            .padding(.horizontal, 16)
            .padding(.top, 10)
            .padding(.bottom, 8)

            VStack(spacing: 8) {
                Image(systemName: "clock")
                    .font(.system(size: 28, weight: .light))
                    .foregroundStyle(LeverTheme.inkTertiary)

                Text(emptyRecentTitle)
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)

                if activeSelectedDeviceId != nil {
                    let allCount = allDeviceMatchingRecentCount
                    if allCount > 0 {
                        Button(L("在全部设备中查看 (\(allCount))", "View on All Devices (\(allCount))")) {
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
        } else {
            if !pinnedItems.isEmpty {
                HStack(spacing: 8) {
                    Text(L("已置顶", "Pinned"))
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)

                    Spacer(minLength: 8)

                    recentKindToggle
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 8)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                ForEach(pinnedItems) { item in
                    RecentConversationRow(
                        item: item,
                        showDeviceBadge: showDeviceBadge,
                        store: store,
                        onTap: {
                            openRecentItem(item)
                        },
                        onTogglePin: item.topicId.map { tid in
                            {
                                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                    store.toggleTopicPin(
                                        deviceId: item.deviceId,
                                        topicId: tid,
                                        title: item.title
                                    )
                                }
                            }
                        }
                    )
                    .equatable()

                    if item.id != pinnedLastId {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(height: 0.5)
                            .padding(.leading, 68)
                            .background(LeverTheme.surface)
                    }
                }

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)
            }

            if !unpinnedItems.isEmpty {
                HStack(spacing: 8) {
                    Text(L("最近话题与对话", "Recent Topics & Chats"))
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)

                    Spacer(minLength: 8)

                    if pinnedItems.isEmpty {
                        recentKindToggle
                    }
                }
                .padding(.horizontal, 16)
                .padding(.top, pinnedItems.isEmpty ? 10 : 14)
                .padding(.bottom, 8)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                ForEach(unpinnedItems) { item in
                    RecentConversationRow(
                        item: item,
                        showDeviceBadge: showDeviceBadge,
                        store: store,
                        onTap: {
                            openRecentItem(item)
                        },
                        onTogglePin: item.topicId.map { tid in
                            {
                                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                                    store.toggleTopicPin(
                                        deviceId: item.deviceId,
                                        topicId: tid,
                                        title: item.title
                                    )
                                }
                            }
                        }
                    )
                    .equatable()

                    if item.id != unpinnedLastId {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(height: 0.5)
                            .padding(.leading, 68)
                            .background(LeverTheme.surface)
                    }
                }

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)
            }
        }
    }

    private var emptyRecentTitle: String {
        switch recentFilter {
        case .all: return L("暂无最近的话题或对话", "No recent topics or chats")
        case .topic: return L("暂无最近的话题", "No recent topics")
        case .chat: return L("暂无最近的对话", "No recent chats")
        }
    }

    private var recentKindToggle: some View {
        HStack(spacing: 2) {
            ForEach(RecentFilter.allCases) { option in
                let selected = recentFilter == option
                Button {
                    guard recentFilter != option else { return }
                    Haptics.light()
                    withAnimation(.spring(response: 0.26, dampingFraction: 0.86)) {
                        recentFilter = option
                    }
                } label: {
                    Text(option.label)
                        .font(.system(size: 12, weight: selected ? .semibold : .medium))
                        .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                        .padding(.horizontal, 10)
                        .frame(height: 24)
                        .background {
                            if selected {
                                Capsule()
                                    .fill(LeverTheme.segmentedThumb)
                                    .overlay(
                                        Capsule()
                                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                                    )
                                    .shadow(color: Color.black.opacity(0.05), radius: 2, x: 0, y: 1)
                                    .matchedGeometryEffect(id: "recentFilterPill", in: recentFilterNamespace)
                            }
                        }
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(2)
        .background(LeverTheme.surfaceInset, in: Capsule())
        .overlay(
            Capsule()
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    // MARK: - Search Results Section

    @ViewBuilder
    private var searchResultsSection: some View {
        let hits = filteredSearchHits
        let notes = filteredNoteHits
        let lastHitId = hits.last?.id
        let lastNoteId = notes.last?.id
        if hits.isEmpty && notes.isEmpty && (isSearching || completedSearchQuery != trimmedQuery) {
            ProgressView()
                .tint(LeverTheme.inkTertiary)
                .frame(maxWidth: .infinity)
                .padding(.vertical, 64)
        } else if hits.isEmpty && notes.isEmpty {
            VStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 28, weight: .light))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("未找到与「\(trimmedQuery)」相关的内容", "No results for \"\(trimmedQuery)\""))
                    .font(.system(size: 14, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                if activeSelectedDeviceId != nil && !searchHits.isEmpty {
                    Button(L("在全部设备中查看 (\(searchHits.count))", "View on All Devices (\(searchHits.count))")) {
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
            .frame(maxWidth: .infinity)
            .padding(.vertical, 64)
            .padding(.horizontal, 24)
        } else {
            if !notes.isEmpty {
                HStack {
                    Text(L("工作笔记 (\(notes.count))", "Notes (\(notes.count))"))
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                }
                .padding(.horizontal, 16)
                .padding(.top, 10)
                .padding(.bottom, 8)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                ForEach(notes) { entry in
                    Button {
                        Haptics.light()
                        presentation.requestResign()
                        onOpenNote(NoteRoute(deviceId: entry.deviceId, noteId: entry.note.id))
                    } label: {
                        HStack(spacing: 12) {
                            RoundedRectangle(cornerRadius: 10, style: .continuous)
                                .fill(LeverTheme.surfaceInset)
                                .frame(width: 40, height: 40)
                                .overlay(
                                    Image(systemName: "doc.text")
                                        .font(.system(size: 16, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                )
                            VStack(alignment: .leading, spacing: 3) {
                                HStack(spacing: 6) {
                                    Text(entry.note.title.isEmpty ? L("未命名笔记", "Untitled Note") : entry.note.title)
                                        .font(.system(size: 15, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                    Text(L("笔记", "Note"))
                                        .font(.system(size: 10.5, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.horizontal, 5)
                                        .padding(.vertical, 1)
                                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
                                    Spacer(minLength: 4)
                                }
                                let meta = [entry.note.project, showDeviceBadge ? entry.deviceName : nil]
                                    .compactMap { $0?.isEmpty == false ? $0 : nil }
                                    .joined(separator: " · ")
                                let sub = entry.snippet ?? meta
                                if !sub.isEmpty {
                                    Text(sub)
                                        .font(.system(size: 13))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .lineLimit(2)
                                }
                            }
                        }
                        .padding(.horizontal, 16)
                        .padding(.vertical, 10)
                        .background(LeverTheme.surface)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)

                    if entry.id != lastNoteId {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(height: 0.5)
                            .padding(.leading, 68)
                            .background(LeverTheme.surface)
                    }
                }

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)
            }

            if !hits.isEmpty {
                HStack {
                    Text(notes.isEmpty ? L("搜索结果 (\(hits.count))", "Results (\(hits.count))") : L("对话与消息 (\(hits.count))", "Chats & Messages (\(hits.count))"))
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                }
                .padding(.horizontal, 16)
                .padding(.top, notes.isEmpty ? 10 : 14)
                .padding(.bottom, 8)

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)

                ForEach(hits) { hit in
                    SearchHitRow(
                        hit: hit,
                        query: trimmedQuery,
                        showDeviceBadge: showDeviceBadge,
                        store: store,
                        onTap: {
                            openSearchHit(hit)
                        }
                    )
                    .equatable()

                    if hit.id != lastHitId {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(height: 0.5)
                            .padding(.leading, 68)
                            .background(LeverTheme.surface)
                    }
                }

                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)
            }
        }
    }

    // MARK: - Navigation

    private func openRecentItem(_ item: RecentConversationItem) {
        Haptics.light()
        presentation.requestResign()
        if let topicId = item.topicId {
            onOpenTopic(TopicRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                topicId: topicId
            ))
        } else {
            onOpenChat(ChatRoute(
                deviceId: item.deviceId,
                agentId: item.agentId,
                chatId: item.chatId,
                isPrivate: item.isPrivate,
                initialTopicId: nil
            ))
        }
    }

    private func openSearchHit(_ hit: GlobalSearchHit) {
        Haptics.light()
        presentation.requestResign()
        if let tid = hit.topicId, let cid = hit.chatId {
            onOpenTopic(TopicRoute(
                deviceId: hit.deviceId,
                agentId: hit.agentId,
                chatId: cid,
                isPrivate: hit.isPrivate,
                topicId: tid
            ))
        } else {
            let canonical = hit.kind == .agent
                ? store.defaultSendChat(deviceId: hit.deviceId, agentId: hit.agentId)
                : nil
            onOpenChat(ChatRoute(
                deviceId: hit.deviceId,
                agentId: hit.agentId,
                chatId: canonical?.chatId ?? hit.chatId,
                isPrivate: canonical?.isPrivate ?? hit.isPrivate,
                initialTopicId: nil
            ))
        }
    }
}

// MARK: - Zero-Invalidation Native UITextField Wrapper

struct SearchInputField: UIViewRepresentable {
    @Binding var text: String
    let placeholder: String
    let focusToken: Int
    let resignToken: Int
    let onSubmit: () -> Void

    func makeCoordinator() -> Coordinator {
        Coordinator(
            text: $text,
            onSubmit: onSubmit,
            lastFocusToken: focusToken,
            lastResignToken: resignToken
        )
    }

    func makeUIView(context: Context) -> FocusAwareSearchTextField {
        let field = FocusAwareSearchTextField()
        field.delegate = context.coordinator
        field.font = .systemFont(ofSize: 15)
        field.textColor = UIColor(LeverTheme.inkPrimary)
        field.tintColor = UIColor(LeverTheme.inkPrimary)
        field.attributedPlaceholder = NSAttributedString(
            string: placeholder,
            attributes: [
                .font: UIFont.systemFont(ofSize: 15),
                .foregroundColor: UIColor(LeverTheme.inkTertiary),
            ]
        )
        field.autocapitalizationType = .none
        field.autocorrectionType = .no
        field.spellCheckingType = .no
        field.returnKeyType = .search
        field.clearButtonMode = .never
        field.borderStyle = .none
        field.backgroundColor = .clear
        field.setContentHuggingPriority(.defaultLow, for: .horizontal)
        field.setContentCompressionResistancePriority(.defaultLow, for: .horizontal)
        field.accessibilityLabel = placeholder
        field.accessibilityIdentifier = "lever.search.input"
        field.addTarget(context.coordinator, action: #selector(Coordinator.textDidChange(_:)), for: .editingChanged)
        return field
    }

    func updateUIView(_ uiView: FocusAwareSearchTextField, context: Context) {
        context.coordinator.text = $text
        context.coordinator.onSubmit = onSubmit

        if uiView.attributedPlaceholder?.string != placeholder {
            uiView.attributedPlaceholder = NSAttributedString(
                string: placeholder,
                attributes: [
                    .font: UIFont.systemFont(ofSize: 15),
                    .foregroundColor: UIColor(LeverTheme.inkTertiary),
                ]
            )
            uiView.accessibilityLabel = placeholder
        }

        if (uiView.markedTextRange == nil || text.isEmpty), uiView.text != text {
            uiView.text = text
        }

        if resignToken != context.coordinator.lastResignToken {
            context.coordinator.lastResignToken = resignToken
            uiView.pendingBecomeFirstResponder = false
            if uiView.isFirstResponder {
                uiView.resignFirstResponder()
            }
        }

        if focusToken != context.coordinator.lastFocusToken {
            context.coordinator.lastFocusToken = focusToken
            uiView.requestFocus()
        }
    }

    final class FocusAwareSearchTextField: UITextField {
        var pendingBecomeFirstResponder = false

        func requestFocus() {
            if window != nil {
                pendingBecomeFirstResponder = false
                if !isFirstResponder {
                    becomeFirstResponder()
                }
            } else {
                pendingBecomeFirstResponder = true
            }
        }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window != nil && pendingBecomeFirstResponder {
                pendingBecomeFirstResponder = false
                if !isFirstResponder {
                    becomeFirstResponder()
                }
            }
        }
    }

    final class Coordinator: NSObject, UITextFieldDelegate {
        var text: Binding<String>
        var onSubmit: () -> Void
        var lastFocusToken: Int
        var lastResignToken: Int

        init(text: Binding<String>, onSubmit: @escaping () -> Void, lastFocusToken: Int, lastResignToken: Int) {
            self.text = text
            self.onSubmit = onSubmit
            self.lastFocusToken = lastFocusToken
            self.lastResignToken = lastResignToken
        }

        @objc func textDidChange(_ sender: UITextField) {
            let next = sender.text ?? ""
            if text.wrappedValue != next {
                text.wrappedValue = next
            }
        }

        func textFieldShouldReturn(_ textField: UITextField) -> Bool {
            textField.resignFirstResponder()
            onSubmit()
            return true
        }
    }
}

// MARK: - Equatable Search Hit & Recent Rows

private struct SearchHitRow: View, Equatable {
    let hit: GlobalSearchHit
    let query: String
    let showDeviceBadge: Bool
    let store: LeverStore
    let onTap: () -> Void

    static func == (lhs: SearchHitRow, rhs: SearchHitRow) -> Bool {
        lhs.hit == rhs.hit
            && lhs.query == rhs.query
            && lhs.showDeviceBadge == rhs.showDeviceBadge
    }

    private func searchHitSubtitle(_ hit: GlobalSearchHit) -> AttributedString {
        if hit.kind == .agent {
            return highlighted(hit.subtitle)
        }
        if hit.subtitle.isEmpty {
            return AttributedString(hit.agentName)
        }
        var combined = AttributedString("\(hit.agentName) · ")
        combined.append(highlighted(hit.subtitle))
        return combined
    }

    private func highlighted(_ text: String) -> AttributedString {
        var value = AttributedString(text)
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

    private func kindLabel(_ kind: GlobalSearchHit.Kind) -> String {
        switch kind {
        case .agent: return "Agent"
        case .chat: return L("对话", "Chat")
        case .message: return L("消息", "Message")
        case .topic: return L("话题", "Topic")
        }
    }

    var body: some View {
        Button(action: onTap) {
            HStack(spacing: 12) {
                AgentAvatarView(
                    name: hit.agentName,
                    avatar: hit.avatar,
                    avatarSpec: hit.avatarSpec,
                    deviceId: hit.deviceId,
                    store: store,
                    seed: "\(hit.deviceId):\(hit.agentId)",
                    size: 40
                )
                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(highlighted(hit.title))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        Text(kindLabel(hit.kind))
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 6.5)
                            .padding(.vertical, 2)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Capsule())
                            .fixedSize()

                        if showDeviceBadge && !hit.deviceName.isEmpty {
                            Text(hit.deviceName)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1.5)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }

                        Spacer(minLength: 4)

                        if !hit.timeText.isEmpty {
                            Text(hit.timeText)
                                .font(.system(size: 11.5).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .fixedSize()
                        }
                    }

                    Text(searchHitSubtitle(hit))
                        .font(.system(size: 13))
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
}

private struct RecentConversationRow: View, Equatable {
    let item: RecentConversationItem
    let showDeviceBadge: Bool
    let store: LeverStore
    let onTap: () -> Void
    var onTogglePin: (() -> Void)? = nil

    static func == (lhs: RecentConversationRow, rhs: RecentConversationRow) -> Bool {
        lhs.item == rhs.item
            && lhs.showDeviceBadge == rhs.showDeviceBadge
            && (lhs.onTogglePin != nil) == (rhs.onTogglePin != nil)
    }

    private func kindLabel(_ kind: RecentConversationItem.Kind) -> String {
        switch kind {
        case .topic: return L("话题", "Topic")
        case .chat: return L("对话", "Chat")
        }
    }

    var body: some View {
        Button(action: onTap) {
            HStack(spacing: 12) {
                AgentAvatarView(
                    name: item.agentName,
                    avatar: item.avatar,
                    avatarSpec: item.avatarSpec,
                    deviceId: item.deviceId,
                    store: store,
                    seed: "\(item.deviceId):\(item.agentId)",
                    size: 40
                )

                VStack(alignment: .leading, spacing: 3.5) {
                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(item.title)
                            .font(.system(size: 15, weight: item.isUnread ? .semibold : .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if item.isPinned {
                            Image(systemName: "pin.fill")
                                .font(.system(size: 10))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }

                        Text(kindLabel(item.kind))
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 6.5)
                            .padding(.vertical, 2)
                            .background(LeverTheme.surfaceInset)
                            .clipShape(Capsule())
                            .fixedSize()

                        if showDeviceBadge && !item.deviceName.isEmpty {
                            Text(item.deviceName)
                                .font(.system(size: 10.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                                .padding(.horizontal, 6)
                                .padding(.vertical, 1.5)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }

                        Spacer(minLength: 4)

                        if !item.timeText.isEmpty {
                            Text(item.timeText)
                                .font(.system(size: 11.5).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .fixedSize()
                        }
                    }

                    HStack(alignment: .center, spacing: 5) {
                        if item.status == "approval" {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(L("[待审批]", "[Approval]"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .fixedSize()
                        } else if item.status == "unknown" {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(L("[需确认]", "[Needs check]"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .fixedSize()
                        } else if item.status == "running" {
                            Circle()
                                .fill(LeverTheme.runningEmerald)
                                .frame(width: 6, height: 6)
                        } else if item.status == "queued" {
                            Circle()
                                .fill(LeverTheme.inkSecondary)
                                .frame(width: 6, height: 6)
                            Text(L("[排队中]", "[Queued]"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .fixedSize()
                        } else if item.hasDraft {
                            Text(L("[草稿]", "[Draft]"))
                                .font(.system(size: 13, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .fixedSize()
                        }

                        Text(item.secondarySummary)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)

                        Spacer(minLength: 6)

                        if item.isUnread {
                            Circle()
                                .fill(LeverTheme.unreadRed)
                                .frame(width: 6.5, height: 6.5)
                        } else if item.isCleared {
                            Image(systemName: "archivebox")
                                .font(.system(size: 10.5))
                                .foregroundStyle(LeverTheme.inkTertiary.opacity(0.65))
                                .accessibilityLabel(L("已清理", "Cleared"))
                        }
                    }
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 11)
            .background(LeverTheme.surface)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .contextMenu {
            if let onTogglePin {
                Button {
                    onTogglePin()
                } label: {
                    Label(
                        item.isPinned ? L("取消置顶", "Unpin") : L("置顶话题", "Pin Topic"),
                        systemImage: item.isPinned ? "pin.slash" : "pin"
                    )
                }
            }
        }
    }
}
