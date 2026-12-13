import SwiftUI

/// Desktop-aligned Multi-Provider Model, Starred Favorites, Reasoning Effort, and Speed Picker.
struct ModelPickerSheetView: View {
    let store: LeverStore
    let deviceId: String
    let agentId: String
    let defaultProviderId: String?
    let defaultModelId: String?
    let defaultEffort: String?
    let defaultSpeed: String
    let defaultBadgeText: String
    let fallbackAgent: ArchiveRecord?

    @Binding var selectedProviderId: String?
    @Binding var selectedModelId: String?
    @Binding var selectedEffort: String?
    @Binding var selectedSpeed: String?
    var showPermissionControl: Bool = false
    var defaultPermission: String? = nil
    var agentPermissionPolicy: String? = nil
    var selectedPermission: Binding<String?> = .constant(nil)
    var activeRun: ArchiveRecord? = nil
    var isUpdatingPermission: Bool = false
    var onSelectionChanged: ((String, String, String?, String) -> Void)? = nil
    var onSelectPermission: ((String, ArchiveRecord?) -> Void)? = nil
    var onToggleAllowApprovals: ((ArchiveRecord, Bool) -> Void)? = nil

    @Environment(\.dismiss) private var dismiss
    @State private var activeTab: ProviderRailTab
    @State private var searchText = ""
    @State private var didPerformInitialScroll = false
    @State private var suppressDockDuringDismiss = false
    @State private var isRefreshingModels = false
    @State private var refreshError: String? = nil
    @FocusState private var searchFocused: Bool

    init(
        store: LeverStore,
        deviceId: String,
        agentId: String,
        defaultProviderId: String?,
        defaultModelId: String?,
        defaultEffort: String?,
        defaultSpeed: String,
        defaultBadgeText: String,
        fallbackAgent: ArchiveRecord?,
        selectedProviderId: Binding<String?>,
        selectedModelId: Binding<String?>,
        selectedEffort: Binding<String?>,
        selectedSpeed: Binding<String?>,
        showPermissionControl: Bool = false,
        defaultPermission: String? = nil,
        agentPermissionPolicy: String? = nil,
        selectedPermission: Binding<String?> = .constant(nil),
        activeRun: ArchiveRecord? = nil,
        isUpdatingPermission: Bool = false,
        onSelectionChanged: ((String, String, String?, String) -> Void)? = nil,
        onSelectPermission: ((String, ArchiveRecord?) -> Void)? = nil,
        onToggleAllowApprovals: ((ArchiveRecord, Bool) -> Void)? = nil
    ) {
        self.store = store
        self.deviceId = deviceId
        self.agentId = agentId
        self.defaultProviderId = defaultProviderId
        self.defaultModelId = defaultModelId
        self.defaultEffort = defaultEffort
        self.defaultSpeed = defaultSpeed
        self.defaultBadgeText = defaultBadgeText
        self.fallbackAgent = fallbackAgent
        self._selectedProviderId = selectedProviderId
        self._selectedModelId = selectedModelId
        self._selectedEffort = selectedEffort
        self._selectedSpeed = selectedSpeed
        self.showPermissionControl = showPermissionControl
        self.defaultPermission = defaultPermission
        self.agentPermissionPolicy = agentPermissionPolicy
        self.selectedPermission = selectedPermission
        self.activeRun = activeRun
        self.isUpdatingPermission = isUpdatingPermission
        self.onSelectionChanged = onSelectionChanged
        self.onSelectPermission = onSelectPermission
        self.onToggleAllowApprovals = onToggleAllowApprovals

        let initialProviders = store.providerCatalogs(deviceId: deviceId, fallbackAgent: fallbackAgent)
        let initProviderId = selectedProviderId.wrappedValue ?? defaultProviderId ?? initialProviders.first?.id ?? ""
        let initModelId = selectedModelId.wrappedValue ?? defaultModelId ?? ""
        let starredByProvider = store.starredModelsByDevice[deviceId] ?? [:]
        let hasStarred = starredByProvider.values.contains { !$0.isEmpty }
        let isCurrentStarred = starredByProvider[initProviderId]?.contains(initModelId) == true

        if isCurrentStarred && hasStarred {
            _activeTab = State(initialValue: .favorites)
        } else if !initProviderId.isEmpty {
            _activeTab = State(initialValue: .provider(initProviderId))
        } else if let first = initialProviders.first {
            _activeTab = State(initialValue: .provider(first.id))
        } else {
            _activeTab = State(initialValue: .provider(""))
        }
    }

    private enum ProviderRailTab: Hashable {
        case favorites
        case provider(String)
    }

    private struct ModelRowEntry: Identifiable {
        let provider: ProviderCatalog
        let model: ModelOption
        let starred: Bool
        var id: String { "\(provider.id):\(model.id)" }
    }

    private var providers: [ProviderCatalog] {
        store.providerCatalogs(deviceId: deviceId, fallbackAgent: fallbackAgent)
    }

    private var effectiveProviderId: String {
        selectedProviderId ?? defaultProviderId ?? providers.first?.id ?? ""
    }

    private var effectiveModelId: String {
        selectedModelId ?? defaultModelId ?? ""
    }

    private var availableSpeeds: [String] {
        activeModelOption?.availableSpeeds ?? []
    }

    private var effectiveSpeed: String {
        let candidate = selectedSpeed ?? defaultSpeed
        return availableSpeeds.contains(candidate) ? candidate : ""
    }

    private var starredMap: [String: Set<String>] {
        store.starredModels(deviceId: deviceId)
    }

    private var activeProvider: ProviderCatalog? {
        providers.first(where: { $0.id == effectiveProviderId }) ?? providers.first
    }

    private var activeModelOption: ModelOption? {
        guard !effectiveModelId.isEmpty else { return nil }
        if let prov = activeProvider,
           let match = (prov.models ?? []).first(where: { $0.id == effectiveModelId }) {
            return match
        }
        if effectiveProviderId.isEmpty || effectiveProviderId == fallbackAgent?.provider,
           let match = (fallbackAgent?.models ?? []).first(where: { $0.id == effectiveModelId }) {
            return match
        }
        return nil
    }

    private var activeModelDisplayName: String {
        if let opt = activeModelOption { return opt.compactDisplayName }
        return compactModelDisplayName(effectiveModelId)
    }

    private var refreshUnavailableReason: String? {
        store.modelRefreshUnavailableReason(for: deviceId)
    }

    private var refreshTargetProviderId: String? {
        switch activeTab {
        case .favorites:
            return nil
        case .provider(let pid):
            return pid.isEmpty ? nil : pid
        }
    }

    private var hasDockControls: Bool {
        !availableEfforts.isEmpty || !availableSpeeds.isEmpty
    }

    private func computeVisibleEntries(
        providers: [ProviderCatalog],
        starredMap: [String: Set<String>],
        effectiveProviderId: String,
        effectiveModelId: String,
        activeProvider: ProviderCatalog?
    ) -> [ModelRowEntry] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let sourceProviders: [ProviderCatalog]
        let onlyStarred: Bool
        switch activeTab {
        case .favorites:
            sourceProviders = providers
            onlyStarred = true
        case .provider(let pid):
            if let match = providers.first(where: { $0.id == pid }) {
                sourceProviders = [match]
            } else {
                sourceProviders = activeProvider.map { [$0] } ?? []
            }
            onlyStarred = false
        }

        var starredEntries: [ModelRowEntry] = []
        var unstarredEntries: [ModelRowEntry] = []
        for prov in sourceProviders {
            let starredSet = starredMap[prov.id] ?? []
            var list = prov.models ?? []
            if !onlyStarred && prov.id == effectiveProviderId && !effectiveModelId.isEmpty && !list.contains(where: { $0.id == effectiveModelId }) {
                list.insert(
                    ModelOption(id: effectiveModelId, name: effectiveModelId, description: nil, resolvedModel: nil, efforts: nil, defaultEffort: nil, fast: nil, speeds: nil),
                    at: 0
                )
            }
            for m in list {
                let isStar = starredSet.contains(m.id)
                if onlyStarred && !isStar { continue }
                if !q.isEmpty {
                    let hay = [m.displayName, m.compactDisplayName, m.id, m.resolvedModel ?? "", onlyStarred ? prov.name : ""]
                        .joined(separator: " ")
                        .lowercased()
                    if !hay.contains(q) { continue }
                }
                let row = ModelRowEntry(provider: prov, model: m, starred: isStar)
                if isStar {
                    starredEntries.append(row)
                } else {
                    unstarredEntries.append(row)
                }
            }
        }

        return starredEntries + unstarredEntries
    }

    private var availableEfforts: [String] {
        activeModelOption?.efforts ?? []
    }

    private var effectiveEffort: String {
        if let e = selectedEffort, !e.isEmpty { return e }
        if selectedModelId == nil && selectedProviderId == nil, let def = defaultEffort, !def.isEmpty {
            return def
        }
        if let def = activeModelOption?.defaultEffort, !def.isEmpty {
            return def
        }
        return EffortMapper.fallback(availableEfforts) ?? ""
    }

    private var globalPermissionMode: String {
        store.effectiveGlobalPermissionMode(for: deviceId)
    }

    private var activePermissionCatalog: PermissionHelper.EffectiveCatalog {
        PermissionHelper.effectiveCatalog(
            for: activeProvider,
            fallbackProviderType: effectiveProviderId,
            globalMode: globalPermissionMode
        )
    }

    private var matchingActiveRun: ArchiveRecord? {
        guard let run = activeRun,
              (run.status == "running" || run.status == "waiting_user"),
              let rp = run.provider, !rp.isEmpty,
              rp == effectiveProviderId else {
            return nil
        }
        return run
    }

    private var livePermissionRun: ArchiveRecord? {
        guard let run = matchingActiveRun, run.permissionMutable == true else { return nil }
        return run
    }

    private var approvalRun: ArchiveRecord? {
        guard let run = matchingActiveRun,
              (run.permission == "ask" || run.allowApprovals == true) else {
            return nil
        }
        return run
    }

    private var effectivePermissionId: String {
        let cat = activePermissionCatalog
        if let explicit = selectedPermission.wrappedValue, !explicit.isEmpty {
            if cat.find(explicit) != nil { return explicit }
        }
        if let live = livePermissionRun, let lp = live.permission, !lp.isEmpty, cat.find(lp) != nil {
            return lp
        }
        let sameProviderAsDefault = selectedProviderId == nil || selectedProviderId == defaultProviderId
        if sameProviderAsDefault, let defPerm = defaultPermission, !defPerm.isEmpty, cat.find(defPerm) != nil {
            return defPerm
        }
        return cat.resolveAgentPolicy(agentPermissionPolicy ?? fallbackAgent?.permission)
    }

    private var activePermissionOption: PermissionOption? {
        activePermissionCatalog.find(effectivePermissionId)
    }

    private var permissionMenuHeader: String {
        let cat = activePermissionCatalog
        let currentLabel = PermissionHelper.label(
            providerType: cat.providerType,
            optionId: effectivePermissionId,
            fallbackName: activePermissionOption?.name
        )
        if let run = matchingActiveRun {
            if livePermissionRun != nil {
                if let activePerm = run.permission, !activePerm.isEmpty, activePerm != effectivePermissionId {
                    let activeLabel = PermissionHelper.label(
                        providerType: cat.providerType,
                        optionId: activePerm,
                        fallbackName: cat.find(activePerm)?.name
                    )
                    return L("执行权限 · 本轮 \(activeLabel)，下轮 \(currentLabel)", "Permission · This turn: \(activeLabel), Next: \(currentLabel)")
                }
                return L("执行权限 · \(currentLabel)（支持实时切换）", "Permission · \(currentLabel) (live switch)")
            }
            return L("执行权限 · \(currentLabel)（下条消息生效）", "Permission · \(currentLabel) (applies next message)")
        }
        return L("执行权限 · \(currentLabel)", "Permission · \(currentLabel)")
    }

    var body: some View {
        let currentProviders = providers
        let currentStarredMap = starredMap
        let currentEffectiveProviderId = selectedProviderId ?? defaultProviderId ?? currentProviders.first?.id ?? ""
        let currentEffectiveModelId = selectedModelId ?? defaultModelId ?? ""
        let currentActiveProvider = currentProviders.first(where: { $0.id == currentEffectiveProviderId }) ?? currentProviders.first
        let currentStarredCount = currentStarredMap.values.reduce(0) { $0 + $1.count }
        let entries = computeVisibleEntries(
            providers: currentProviders,
            starredMap: currentStarredMap,
            effectiveProviderId: currentEffectiveProviderId,
            effectiveModelId: currentEffectiveModelId,
            activeProvider: currentActiveProvider
        )
        let lastEntryId = entries.last?.id
        let inFavoritesTab = activeTab == .favorites
        let targetEntryId = "\(currentEffectiveProviderId):\(currentEffectiveModelId)"

        VStack(spacing: 0) {
            sheetHeader
            providerRail(providers: currentProviders, totalStarredCount: currentStarredCount)
            searchBar
            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 10) {
                        if let err = refreshError, !err.isEmpty {
                            refreshErrorBanner(err)
                        }

                        LazyVStack(alignment: .leading, spacing: 0) {
                            if entries.isEmpty {
                                emptyState
                            } else {
                                ForEach(entries) { entry in
                                    let isSelected = entry.provider.id == currentEffectiveProviderId && entry.model.id == currentEffectiveModelId
                                    let isDefault = entry.provider.id == defaultProviderId && entry.model.id == defaultModelId
                                    let subtitle = [
                                        inFavoritesTab ? entry.provider.name : nil,
                                        entry.model.subtitleText,
                                    ]
                                    .compactMap { $0 }
                                    .filter { !$0.isEmpty }
                                    .joined(separator: " · ")

                                    ModelPickerRowView(
                                        title: rowModelTitle(for: entry),
                                        subtitle: subtitle,
                                        showProviderIcon: inFavoritesTab,
                                        providerId: entry.provider.id,
                                        providerType: entry.provider.type,
                                        pluginId: entry.provider.pluginId,
                                        isSelected: isSelected,
                                        isDefault: isDefault,
                                        defaultBadgeText: defaultBadgeText,
                                        starred: entry.starred,
                                        showDivider: entry.id != lastEntryId,
                                        onSelect: { selectModel(entry) },
                                        onToggleStar: {
                                            store.toggleStarredModel(
                                                deviceId: deviceId,
                                                providerId: entry.provider.id,
                                                modelId: entry.model.id
                                            )
                                        }
                                    )
                                    .equatable()
                                    .id(entry.id)
                                }
                            }
                        }
                        .background(LeverTheme.surface)
                        .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 14, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )
                    }
                    .padding(.horizontal, 14)
                    .padding(.vertical, 12)
                }
                .scrollDismissesKeyboard(.interactively)
                .refreshable {
                    await triggerModelRefresh()
                }
                .background(LeverTheme.canvas)
                .onAppear {
                    guard !didPerformInitialScroll else { return }
                    didPerformInitialScroll = true
                    scrollToSelectedModelIfNeeded(proxy: proxy, entries: entries, targetId: targetEntryId, skipTopRows: true)
                }
                .onChange(of: activeTab) { _, _ in
                    refreshError = nil
                    scrollToSelectedModelIfNeeded(proxy: proxy, entries: entries, targetId: targetEntryId, skipTopRows: false)
                }
            }

            if !searchFocused && !suppressDockDuringDismiss {
                pinnedBottomDock(
                    providers: currentProviders,
                    activeProvider: currentActiveProvider
                )
                .transition(.opacity)
            }
        }
        .animation(suppressDockDuringDismiss ? nil : .easeInOut(duration: 0.16), value: searchFocused)
        .background(LeverTheme.canvas)
        .task {
            let hasCachedProviders = !store.providerCatalogs(deviceId: deviceId, fallbackAgent: nil).isEmpty
            if hasCachedProviders {
                // Defer background refreshes past the sheet presentation spring so network replies
                // never contend with opening animation frames.
                try? await Task.sleep(for: .milliseconds(380))
                guard !Task.isCancelled else { return }
            }
            async let usageLoad: Void = store.loadUsageOverview(deviceId: deviceId, force: false)
            await store.loadComposerMeta(deviceId: deviceId, agentId: agentId)
            guard !Task.isCancelled else { return }
            if case .provider(let pid) = activeTab, pid.isEmpty, let first = providers.first {
                activeTab = .provider(first.id)
            }
            await usageLoad
        }
    }

    private func closePicker() {
        if searchFocused {
            suppressDockDuringDismiss = true
        }
        dismiss()
    }

    private var sheetHeader: some View {
        ZStack {
            Text(L("模型与推理强度", "Model & Effort"))
                .font(.system(size: 16, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(1)

            HStack(spacing: 8) {
                if showPermissionControl && !activePermissionCatalog.permissions.isEmpty {
                    permissionToolbarMenu
                }
                Spacer(minLength: 8)
                Button {
                    closePicker()
                } label: {
                    Text(L("完成", "Done"))
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 6)
                        .frame(height: 32)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 14)
        .padding(.top, 16)
        .padding(.bottom, 6)
        .background(LeverTheme.surface)
    }

    private var permissionToolbarMenu: some View {
        let cat = activePermissionCatalog
        let autoApproving = approvalRun?.allowApprovals == true
        let appearance = PermissionHelper.appearance(for: activePermissionOption, autoApproving: autoApproving)
        let currentLabel = PermissionHelper.label(
            providerType: cat.providerType,
            optionId: effectivePermissionId,
            fallbackName: activePermissionOption?.name
        )
        let isLegacyCurrent = !effectivePermissionId.isEmpty
            && !cat.permissions.contains(where: { $0.id == effectivePermissionId })

        return Menu {
            Section(permissionMenuHeader) {
                ForEach(cat.permissions) { opt in
                    let isSelected = opt.id == effectivePermissionId
                    let optLabel = PermissionHelper.label(
                        providerType: cat.providerType,
                        optionId: opt.id,
                        fallbackName: opt.name
                    )
                    let baseDetail = PermissionHelper.detail(providerType: cat.providerType, option: opt)
                    let subtitle: String = {
                        if matchingActiveRun != nil && opt.nextTurnOnly == true {
                            return baseDetail.isEmpty ? L("下条消息生效", "Applies next message") : L("\(baseDetail)（下条消息生效）", "\(baseDetail) (applies next message)")
                        }
                        return baseDetail
                    }()
                    let optAppearance = PermissionHelper.appearance(for: opt)
                    Button {
                        Haptics.light()
                        let liveTarget = (opt.nextTurnOnly == true) ? nil : livePermissionRun
                        if liveTarget == nil {
                            selectedPermission.wrappedValue = opt.id
                        }
                        onSelectPermission?(opt.id, liveTarget)
                    } label: {
                        Text(optLabel)
                        if !subtitle.isEmpty {
                            Text(subtitle)
                        }
                        Image(systemName: isSelected ? "checkmark" : optAppearance.symbol)
                    }
                }
                if isLegacyCurrent {
                    Text(L("当前已保存：\(currentLabel)", "Currently saved: \(currentLabel)"))
                }
            }

            if let run = approvalRun, let onToggleAllowApprovals {
                Section {
                    if run.allowApprovals == true {
                        Button {
                            Haptics.light()
                            onToggleAllowApprovals(run, false)
                        } label: {
                            Label(L("本次运行恢复询问", "Resume asking this turn"), systemImage: "shield.lefthalf.filled")
                        }
                    } else {
                        Button {
                            Haptics.light()
                            onToggleAllowApprovals(run, true)
                        } label: {
                            Text(L("本轮自动批准", "Auto-approve this turn"))
                            Text(L("本轮内可单次批准的操作将自动获准", "Single-approval actions in this turn will be approved automatically"))
                            Image(systemName: "checkmark.shield")
                        }
                    }
                }
            }
        } label: {
            Group {
                if isUpdatingPermission {
                    ProgressView()
                        .controlSize(.small)
                } else {
                    Image(systemName: appearance.symbol)
                        .font(.system(size: 16, weight: .medium))
                        .foregroundStyle(appearance.color)
                }
            }
            .frame(width: 32, height: 32)
            .contentShape(Rectangle())
        }
        .disabled(isUpdatingPermission)
        .accessibilityLabel(L("执行权限：\(autoApproving ? "\(currentLabel)，本轮自动批准" : currentLabel)", "Permission: \(autoApproving ? "\(currentLabel), auto-approve this turn" : currentLabel)"))
    }

    private func scrollToSelectedModelIfNeeded(
        proxy: ScrollViewProxy,
        entries: [ModelRowEntry],
        targetId: String,
        skipTopRows: Bool
    ) {
        guard let idx = entries.firstIndex(where: { $0.id == targetId }) else { return }
        if skipTopRows && idx < 4 { return }
        DispatchQueue.main.async {
            proxy.scrollTo(targetId, anchor: .center)
        }
    }

    // MARK: - Provider Rail (Favorites + All Enabled Providers with Authentic Icons)

    private func providerRail(providers: [ProviderCatalog], totalStarredCount: Int) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                railChip(
                    tab: .favorites,
                    title: totalStarredCount > 0 ? L("收藏 \(totalStarredCount)", "Starred \(totalStarredCount)") : L("收藏", "Starred"),
                    icon: {
                        Image(systemName: "star.fill")
                            .font(.system(size: 12, weight: .semibold))
                    }
                )

                ForEach(providers) { prov in
                    railChip(
                        tab: .provider(prov.id),
                        title: prov.name,
                        icon: {
                            ProviderIconView(
                                providerId: prov.id,
                                providerType: prov.type,
                                pluginId: prov.pluginId,
                                size: 15
                            )
                        }
                    )
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
        }
        .background(LeverTheme.surface)
    }

    private func railChip<Icon: View>(
        tab: ProviderRailTab,
        title: String,
        @ViewBuilder icon: () -> Icon
    ) -> some View {
        let selected = activeTab == tab
        return Button {
            Haptics.light()
            withAnimation(.easeInOut(duration: 0.16)) {
                activeTab = tab
            }
        } label: {
            HStack(spacing: 6) {
                icon()
                Text(title)
                    .font(.system(size: 13, weight: selected ? .semibold : .medium))
                    .lineLimit(1)
            }
            .foregroundStyle(selected ? LeverTheme.surface : LeverTheme.inkSecondary)
            .padding(.horizontal, 11)
            .frame(height: 34)
            .background(selected ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
            .clipShape(Capsule())
        }
        .buttonStyle(.plain)
    }

    // MARK: - Search Bar & Live Model Refresh

    private var searchBar: some View {
        let unavailable = refreshUnavailableReason != nil
        return HStack(spacing: 8) {
            HStack(spacing: 8) {
                Image(systemName: "magnifyingglass")
                    .font(.system(size: 13.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkTertiary)
                TextField(L("搜索模型或 Provider", "Search models or providers"), text: $searchText)
                    .font(.system(size: 14))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .focused($searchFocused)
                if !searchText.isEmpty {
                    Button {
                        searchText = ""
                    } label: {
                        Image(systemName: "xmark.circle.fill")
                            .font(.system(size: 14))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 11)
            .frame(height: 36)
            .background(LeverTheme.surfaceInset)
            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))

            Button {
                Haptics.light()
                Task { await triggerModelRefresh() }
            } label: {
                Group {
                    if isRefreshingModels {
                        ProgressView()
                            .controlSize(.small)
                    } else {
                        Image(systemName: "arrow.clockwise")
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(unavailable ? LeverTheme.inkTertiary : LeverTheme.inkSecondary)
                    }
                }
                .frame(width: 36, height: 36)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isRefreshingModels)
            .accessibilityLabel(L("刷新模型列表", "Refresh model list"))
        }
        .padding(.horizontal, 14)
        .padding(.bottom, 10)
        .background(LeverTheme.surface)
    }

    @ViewBuilder
    private func refreshErrorBanner(_ message: String) -> some View {
        HStack(alignment: .center, spacing: 8) {
            Image(systemName: "exclamationmark.circle")
                .font(.system(size: 13.5, weight: .medium))
                .foregroundStyle(LeverTheme.approvalAmber)
            Text(message)
                .font(.system(size: 12.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 4)
            if refreshUnavailableReason == nil && !isRefreshingModels {
                Button(L("重试", "Retry")) {
                    Haptics.light()
                    Task { await triggerModelRefresh() }
                }
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .buttonStyle(.plain)
            }
            Button {
                refreshError = nil
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(width: 24, height: 24)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 9)
        .background(LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    @MainActor
    private func triggerModelRefresh() async {
        guard !isRefreshingModels else { return }
        if let reason = refreshUnavailableReason {
            refreshError = reason
            return
        }
        isRefreshingModels = true
        refreshError = nil
        defer { isRefreshingModels = false }
        let targetPid = refreshTargetProviderId
        do {
            let meta = try await store.refreshComposerModels(
                deviceId: deviceId,
                agentId: agentId,
                providerId: targetPid
            )
            if case .provider(let pid) = activeTab, pid.isEmpty, let first = providers.first {
                activeTab = .provider(first.id)
            }
            if let errs = meta.providerErrors, !errs.isEmpty {
                let summary = errs.values.sorted().joined(separator: " · ")
                refreshError = summary
            } else {
                Haptics.light()
                store.showBanner(L("已刷新模型列表", "Model list refreshed"))
            }
        } catch {
            refreshError = error.localizedDescription
        }
    }

    // MARK: - Compact Subscription Limits Footer (Pinned Bottom, Zero-Height When Unavailable)

    private enum UsageFooterContent {
        case favorites([(PeerProviderUsage, UsageWindow, UsageWindowPace)])
        case provider(sub: PeerProviderUsage, windows: [UsageWindow], isStale: Bool)
    }

    private func resolveUsageFooter(
        providers: [ProviderCatalog],
        activeProvider: ProviderCatalog?,
        now: Date
    ) -> UsageFooterContent? {
        switch activeTab {
        case .favorites:
            let subs = store.deviceLiveSubscriptions(deviceId, now: now)
                .compactMap { sub -> (PeerProviderUsage, UsageWindow, UsageWindowPace)? in
                    guard let lead = UsageDisplay.leadWindow(for: sub, now: now) else { return nil }
                    return (sub, lead, UsageWindowPace.compute(for: lead, now: now))
                }
            return subs.isEmpty ? nil : .favorites(subs)
        case .provider(let pid):
            let tabProv = providers.first(where: { $0.id == pid }) ?? activeProvider
            let targetId = tabProv?.id ?? pid
            guard let sub = store.subscriptionUsage(
                deviceId: deviceId,
                providerId: targetId,
                providerType: tabProv?.type,
                now: now
            ) else {
                return nil
            }
            let windows = sub.liveWindows(at: now)
            guard !windows.isEmpty else { return nil }
            let isStale = sub.stale == true || store.hostDevices.first(where: { $0.id == deviceId })?.online == false
            return .provider(sub: sub, windows: windows, isStale: isStale)
        }
    }

    @ViewBuilder
    private func subscriptionLimitsFooter(
        _ content: UsageFooterContent,
        providers: [ProviderCatalog],
        now: Date
    ) -> some View {
        switch content {
        case .favorites(let subs):
            favoritesLimitsFooter(subs: subs, providers: providers, now: now)
        case .provider(let sub, let windows, let isStale):
            providerLimitsFooter(sub: sub, windows: windows, isStale: isStale, now: now)
        }
    }

    private func compactFooterWindowTag(_ win: UsageWindow, for sub: PeerProviderUsage) -> String {
        if let group = win.group?.trimmingCharacters(in: .whitespacesAndNewlines), !group.isEmpty {
            let normalized = group.lowercased()
            let matchesProvider = normalized == sub.providerId.lowercased()
                || normalized == sub.type.lowercased()
                || normalized == sub.name.lowercased()
            if matchesProvider {
                return UsageDisplay.windowLabel(win)
            }
        }
        return UsageDisplay.compactWindowTag(win)
    }

    private func favoritesLimitsFooter(
        subs: [(PeerProviderUsage, UsageWindow, UsageWindowPace)],
        providers: [ProviderCatalog],
        now: Date
    ) -> some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(subs, id: \.0.id) { sub, win, pace in
                    let targetProviderId = providers.first(where: {
                        sub.matches(providerId: $0.id, providerType: $0.type)
                    })?.id ?? sub.providerId
                    let warningStroke: Color = pace.remainingPercent <= 10
                        ? LeverTheme.unreadRed.opacity(0.42)
                        : (pace.remainingPercent <= 25 ? LeverTheme.approvalAmber.opacity(0.42) : .clear)

                    Button {
                        Haptics.light()
                        withAnimation(.easeInOut(duration: 0.16)) {
                            activeTab = .provider(targetProviderId)
                        }
                    } label: {
                        HStack(spacing: 4) {
                            ProviderIconView(
                                providerId: sub.providerId,
                                providerType: sub.type,
                                pluginId: sub.pluginId,
                                size: 11.5
                            )
                            .foregroundStyle(LeverTheme.inkPrimary)

                            Text(compactFooterWindowTag(win, for: sub))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)

                            Text("\(pace.remainingPercent)%")
                                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                                .foregroundStyle(UsageDisplay.remainingColor(for: pace))
                                .lineLimit(1)

                            if subs.count <= 2,
                               let countdown = UsageDisplay.resetCountdown(until: win.resetDate, now: now) {
                                Text("· \(countdown)")
                                    .font(.system(size: 10.5).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                        }
                        .padding(.horizontal, 8)
                        .frame(height: 22)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                        .overlay(
                            Capsule()
                                .strokeBorder(warningStroke, lineWidth: 0.5)
                        )
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 14)
        }
    }

    @ViewBuilder
    private func providerLimitsFooter(
        sub: PeerProviderUsage,
        windows: [UsageWindow],
        isStale: Bool,
        now: Date
    ) -> some View {
        let canFitTwoInline = windows.count == 2 && windows.allSatisfy { win in
            compactFooterWindowTag(win, for: sub).count <= 4
        }

        if windows.count == 1, let win = windows.first {
            let pace = UsageWindowPace.compute(for: win, now: now)
            let countdown = UsageDisplay.resetCountdown(until: win.resetDate, now: now)
            HStack(spacing: 6) {
                ProviderIconView(
                    providerId: sub.providerId,
                    providerType: sub.type,
                    pluginId: sub.pluginId,
                    size: 12
                )
                .foregroundStyle(LeverTheme.inkPrimary)

                Text(compactFooterWindowTag(win, for: sub))
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)

                if let countdown {
                    Text(countdown)
                        .font(.system(size: 10.5).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                } else if isStale {
                    Text(L("缓存", "Cached"))
                        .font(.system(size: 10))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                        .fixedSize(horizontal: true, vertical: false)
                }

                Spacer(minLength: 6)

                UsagePaceBarView(pace: pace, height: 3)
                    .frame(width: 56)
                    .accessibilityHidden(true)

                Text(L("剩 \(pace.remainingPercent)%", "\(pace.remainingPercent)% left"))
                    .font(.system(size: 11, weight: .semibold).monospacedDigit())
                    .foregroundStyle(UsageDisplay.remainingColor(for: pace))
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
            .accessibilityElement(children: .combine)
            .frame(minHeight: 20)
            .padding(.horizontal, 14)
        } else if canFitTwoInline {
            HStack(spacing: 0) {
                ProviderIconView(
                    providerId: sub.providerId,
                    providerType: sub.type,
                    pluginId: sub.pluginId,
                    size: 12
                )
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.trailing, 6)

                ForEach(Array(windows.enumerated()), id: \.element.id) { idx, win in
                    if idx > 0 {
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(width: 0.5, height: 11)
                            .padding(.horizontal, 8)
                    }
                    compactInlineWindow(
                        win: win,
                        tag: compactFooterWindowTag(win, for: sub),
                        now: now,
                        showStaleTag: isStale && idx == windows.count - 1,
                        fixedBarWidth: nil
                    )
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
            }
            .frame(minHeight: 20)
            .padding(.horizontal, 14)
        } else {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 0) {
                    ProviderIconView(
                        providerId: sub.providerId,
                        providerType: sub.type,
                        pluginId: sub.pluginId,
                        size: 12
                    )
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.trailing, 6)

                    ForEach(Array(windows.enumerated()), id: \.element.id) { idx, win in
                        if idx > 0 {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(width: 0.5, height: 11)
                                .padding(.horizontal, 8)
                        }
                        compactInlineWindow(
                            win: win,
                            tag: compactFooterWindowTag(win, for: sub),
                            now: now,
                            showStaleTag: isStale && idx == 0,
                            fixedBarWidth: 36
                        )
                    }
                }
                .frame(minHeight: 20)
                .padding(.horizontal, 14)
            }
        }
    }

    private func compactInlineWindow(
        win: UsageWindow,
        tag: String,
        now: Date,
        showStaleTag: Bool,
        fixedBarWidth: CGFloat?
    ) -> some View {
        let pace = UsageWindowPace.compute(for: win, now: now)
        let countdown = UsageDisplay.resetCountdown(until: win.resetDate, now: now)
        return HStack(spacing: 4) {
            Text(tag)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)

            if let fixedBarWidth {
                UsagePaceBarView(pace: pace, height: 3)
                    .frame(width: fixedBarWidth)
                    .accessibilityHidden(true)
            } else {
                UsagePaceBarView(pace: pace, height: 3)
                    .frame(minWidth: 20, maxWidth: .infinity)
                    .accessibilityHidden(true)
            }

            Text(L("剩 \(pace.remainingPercent)%", "\(pace.remainingPercent)%"))
                .font(.system(size: 11, weight: .semibold).monospacedDigit())
                .foregroundStyle(UsageDisplay.remainingColor(for: pace))
                .lineLimit(1)
                .fixedSize(horizontal: true, vertical: false)

            if let countdown {
                Text(countdown)
                    .font(.system(size: 10).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            } else if showStaleTag {
                Text(L("缓存", "Cached"))
                    .font(.system(size: 10))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
        }
        .accessibilityElement(children: .combine)
    }

    // MARK: - Model Row (With Provider Icon in Favorites + Synced Star Toggle)

    private func rowModelTitle(for entry: ModelRowEntry) -> String {
        let type = entry.provider.type.lowercased()
        let isSingleFamily = type == "codex"
            || type == "claude"
            || type == "antigravity"
            || entry.provider.pluginId == "lever.dsh"
        return isSingleFamily ? entry.model.compactDisplayName : entry.model.displayName
    }

    // MARK: - Pinned Bottom Dock (Controls + Ultra-Compact Usage Footnote)

    @ViewBuilder
    private func pinnedBottomDock(
        providers: [ProviderCatalog],
        activeProvider: ProviderCatalog?
    ) -> some View {
        TimelineView(.periodic(from: .now, by: 60)) { context in
            let now = context.date
            let usageFooter = resolveUsageFooter(
                providers: providers,
                activeProvider: activeProvider,
                now: now
            )
            if hasDockControls || usageFooter != nil {
                VStack(alignment: .leading, spacing: 0) {
                    if hasDockControls {
                        VStack(alignment: .leading, spacing: 10) {
                            if !availableEfforts.isEmpty {
                                effortSection
                            }
                            if !availableSpeeds.isEmpty {
                                speedSection
                            }
                        }
                        .padding(.horizontal, 14)
                        .padding(.top, 11)
                        .padding(.bottom, usageFooter != nil ? 10 : 12)
                    }

                    if let usageFooter {
                        if hasDockControls {
                            Rectangle()
                                .fill(LeverTheme.hairline)
                                .frame(height: 0.5)
                        }
                        subscriptionLimitsFooter(usageFooter, providers: providers, now: now)
                            .padding(.top, hasDockControls ? 6.5 : 8)
                            .padding(.bottom, 7.5)
                    }
                }
                .background(LeverTheme.surface, ignoresSafeAreaEdges: .bottom)
                .overlay(alignment: .top) {
                    Rectangle()
                        .fill(LeverTheme.hairline)
                        .frame(height: 0.5)
                }
            }
        }
    }

    // MARK: - Reasoning Effort Section

    private var effortSection: some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 6) {
                Text(L("推理强度", "Reasoning Effort"))
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)

                Spacer(minLength: 8)

                if !activeModelDisplayName.isEmpty {
                    Text(activeModelDisplayName)
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 2)

            if availableEfforts.count <= 5 {
                HStack(spacing: 3) {
                    ForEach(availableEfforts, id: \.self) { effort in
                        effortSegment(effort, expands: true)
                    }
                }
                .padding(3)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 10.5, style: .continuous))
            } else {
                ScrollViewReader { proxy in
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 4) {
                            ForEach(availableEfforts, id: \.self) { effort in
                                effortSegment(effort, expands: false)
                                    .id(effort.lowercased())
                            }
                        }
                        .padding(3)
                    }
                    .background(LeverTheme.surfaceInset)
                    .clipShape(RoundedRectangle(cornerRadius: 10.5, style: .continuous))
                    .onAppear {
                        let target = effectiveEffort.lowercased()
                        if !target.isEmpty {
                            proxy.scrollTo(target, anchor: .center)
                        }
                    }
                }
            }
        }
    }

    private func effortSegment(_ effort: String, expands: Bool) -> some View {
        let isSelected = EffortMapper.normalizeKey(effort) == EffortMapper.normalizeKey(effectiveEffort)
        return Button {
            Haptics.light()
            withAnimation(.easeInOut(duration: 0.14)) {
                selectedEffort = effort
            }
            onSelectionChanged?(effectiveProviderId, effectiveModelId, effort, effectiveSpeed)
        } label: {
            Text(formatEffortLabel(effort))
                .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                .lineLimit(1)
                .minimumScaleFactor(0.82)
                .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.inkSecondary)
                .padding(.horizontal, expands ? 4 : 12)
                .frame(maxWidth: expands ? .infinity : nil)
                .frame(height: 32)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(isSelected ? LeverTheme.inkPrimary : Color.clear)
                )
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    // MARK: - Speed Section (Compact Inline Row: Standard / Fast / Ultrafast)

    private var speedSection: some View {
        HStack(spacing: 10) {
            Text(L("响应速度", "Speed"))
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.leading, 2)

            Spacer(minLength: 6)

            HStack(spacing: 3) {
                speedChip(title: L("标准", "Standard"), speed: "")
                if availableSpeeds.contains("fast") {
                    speedChip(title: L("快速", "Fast"), speed: "fast")
                }
                if availableSpeeds.contains("ultrafast") {
                    speedChip(title: L("极速", "Ultrafast"), speed: "ultrafast")
                }
            }
            .padding(3)
            .background(LeverTheme.surfaceInset)
            .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
    }

    private func speedChip(title: String, speed: String) -> some View {
        let isSelected = effectiveSpeed == speed
        return Button {
            Haptics.light()
            withAnimation(.easeInOut(duration: 0.14)) {
                selectedSpeed = speed
            }
            let currentEffort = effectiveEffort.isEmpty ? nil : effectiveEffort
            onSelectionChanged?(effectiveProviderId, effectiveModelId, currentEffort, speed)
        } label: {
            HStack(spacing: 4) {
                if !speed.isEmpty {
                    SpeedIconView(speed: speed, size: 11)
                }
                Text(title)
                    .font(.system(size: 12.5, weight: isSelected ? .semibold : .medium))
                    .lineLimit(1)
            }
            .foregroundStyle(isSelected ? LeverTheme.surface : LeverTheme.inkSecondary)
            .padding(.horizontal, 11)
            .frame(height: 30)
            .background(
                RoundedRectangle(cornerRadius: 7.5, style: .continuous)
                    .fill(isSelected ? LeverTheme.inkPrimary : Color.clear)
            )
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private var emptyState: some View {
        VStack(spacing: 10) {
            Image(systemName: activeTab == .favorites ? "star" : "magnifyingglass")
                .font(.system(size: 24, weight: .light))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(activeTab == .favorites && searchText.isEmpty ? L("暂无收藏模型，点击任意模型右侧星标即可收藏并同步桌面", "No starred models yet. Tap the star next to any model to sync with Desktop.") : L("未找到匹配的模型", "No matching models"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .multilineTextAlignment(.center)
            if searchText.isEmpty && activeTab != .favorites {
                Button {
                    Haptics.light()
                    Task { await triggerModelRefresh() }
                } label: {
                    HStack(spacing: 5) {
                        if isRefreshingModels {
                            ProgressView()
                                .controlSize(.mini)
                        } else {
                            Image(systemName: "arrow.clockwise")
                                .font(.system(size: 12, weight: .medium))
                        }
                        Text(L("刷新模型列表", "Refresh model list"))
                            .font(.system(size: 13, weight: .medium))
                    }
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 12)
                    .frame(height: 32)
                    .background(LeverTheme.surfaceInset)
                    .clipShape(Capsule())
                }
                .buttonStyle(.plain)
                .disabled(isRefreshingModels)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 34)
        .padding(.horizontal, 20)
    }

    private func selectModel(_ entry: ModelRowEntry) {
        Haptics.light()
        let previousProviderId = effectiveProviderId
        let previousPermissionCatalog = activePermissionCatalog
        let previousExplicitPermission = selectedPermission.wrappedValue
        let previousEffort = effectiveEffort
        let previousEfforts = availableEfforts
        let previousSpeed = effectiveSpeed
        let efforts = entry.model.efforts ?? []
        let nextSpeeds = entry.model.availableSpeeds
        let willDismiss = efforts.isEmpty && nextSpeeds.isEmpty

        if willDismiss {
            if searchFocused {
                suppressDockDuringDismiss = true
            }
        } else {
            searchFocused = false
        }
        selectedProviderId = entry.provider.id
        selectedModelId = entry.model.id

        // Harmonize explicit permission across providers when switching provider.
        if showPermissionControl && entry.provider.id != previousProviderId {
            let targetCatalog = PermissionHelper.effectiveCatalog(
                for: entry.provider,
                fallbackProviderType: entry.provider.id,
                globalMode: globalPermissionMode
            )
            if let prevPerm = previousExplicitPermission, !prevPerm.isEmpty {
                selectedPermission.wrappedValue = PermissionHelper.mapPermission(
                    prevPerm,
                    from: previousPermissionCatalog,
                    to: targetCatalog
                )
            } else {
                selectedPermission.wrappedValue = nil
            }
        }

        // Harmonize effort for the newly chosen model while preserving the user's effort habit across scales.
        let nextEffort = EffortMapper.harmonize(
            previousEffort: previousEffort,
            previousEfforts: previousEfforts,
            targetEfforts: efforts,
            targetDefault: entry.model.defaultEffort
        )
        selectedEffort = nextEffort

        let nextSpeed = (!previousSpeed.isEmpty && nextSpeeds.contains(previousSpeed)) ? previousSpeed : ""
        selectedSpeed = nextSpeed

        onSelectionChanged?(entry.provider.id, entry.model.id, nextEffort, nextSpeed)

        // Refresh skills for the newly selected provider in background
        let targetStore = store
        let targetDeviceId = deviceId
        let targetAgentId = agentId
        let targetProviderId = entry.provider.id
        Task {
            if willDismiss {
                try? await Task.sleep(for: .milliseconds(320))
            }
            await targetStore.loadComposerMeta(deviceId: targetDeviceId, agentId: targetAgentId, providerId: targetProviderId)
        }
        if willDismiss {
            dismiss()
        }
    }
}

private struct ModelPickerRowView: View, Equatable {
    let title: String
    let subtitle: String
    let showProviderIcon: Bool
    let providerId: String
    let providerType: String
    let pluginId: String?
    let isSelected: Bool
    let isDefault: Bool
    let defaultBadgeText: String
    let starred: Bool
    let showDivider: Bool
    let onSelect: () -> Void
    let onToggleStar: () -> Void

    static func == (lhs: ModelPickerRowView, rhs: ModelPickerRowView) -> Bool {
        lhs.title == rhs.title
            && lhs.subtitle == rhs.subtitle
            && lhs.showProviderIcon == rhs.showProviderIcon
            && lhs.providerId == rhs.providerId
            && lhs.providerType == rhs.providerType
            && lhs.pluginId == rhs.pluginId
            && lhs.isSelected == rhs.isSelected
            && lhs.isDefault == rhs.isDefault
            && lhs.defaultBadgeText == rhs.defaultBadgeText
            && lhs.starred == rhs.starred
            && lhs.showDivider == rhs.showDivider
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                Button(action: onSelect) {
                    HStack(spacing: 10) {
                        if showProviderIcon {
                            ProviderIconView(
                                providerId: providerId,
                                providerType: providerType,
                                pluginId: pluginId,
                                size: 18
                            )
                        }

                        VStack(alignment: .leading, spacing: 2.5) {
                            HStack(spacing: 6) {
                                Text(title)
                                    .font(.system(size: 14.5, weight: isSelected ? .semibold : .regular))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)

                                if isDefault {
                                    Text(defaultBadgeText)
                                        .font(.system(size: 10.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .padding(.horizontal, 6)
                                        .padding(.vertical, 1.5)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(Capsule())
                                }
                            }

                            if !subtitle.isEmpty {
                                Text(subtitle)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                        }

                        Spacer(minLength: 6)

                        if isSelected {
                            Image(systemName: "checkmark")
                                .font(.system(size: 13.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                // Star / Favorite Toggle (bidirectionally synced with Lever Desktop!)
                Button(action: onToggleStar) {
                    Image(systemName: starred ? "star.fill" : "star")
                        .font(.system(size: 14, weight: .medium))
                        .foregroundStyle(starred ? LeverTheme.approvalAmber : LeverTheme.inkTertiary.opacity(0.65))
                        .frame(width: 30, height: 30)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(starred ? L("取消收藏", "Unstar model") : L("收藏模型", "Star model"))
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)

            if showDivider {
                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(height: 0.5)
                    .padding(.leading, 16)
            }
        }
    }
}
