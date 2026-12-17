import SwiftUI

// MARK: - P3 Global Bottom Floating Pending Accessory Bar

/// Compact Liquid Glass floating pending bar docked directly above the bottom TabBar
/// (via native iOS 26.1+ `tabViewBottomAccessory`, with floating Liquid Glass / elevated
/// capsule fallback on iOS < 26.1). Disappears cleanly when `snapshot.totalCount == 0`.
struct UnifiedPendingAccessoryBar: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    let snapshot: MasterAttentionSnapshot
    let isNativeAccessory: Bool
    let onOpenSheet: (MasterAttentionFilter) -> Void

    @State private var quickBusyId: String? = nil

    private var leadItem: MasterAttentionItem? {
        snapshot.pending.first
    }

    private var quickAction: QuickBarAction? {
        guard let item = leadItem, item.canControl else { return nil }
        switch item.kind {
        case .request(let reqItem):
            if reqItem.isQuestion {
                return .openSheet(label: L("去回答", "Answer"), filter: .blocker)
            }
            if let options = reqItem.request.options, !options.isEmpty {
                if let allowOpt = options.first(where: { $0.allow == true }) {
                    return .approveRequest(
                        item: item,
                        reqItem: reqItem,
                        answer: RequestAnswer(allow: true, optionId: allowOpt.id, answers: nil)
                    )
                }
                return .openSheet(label: L("去选择", "Choose"), filter: .blocker)
            }
            return .approveRequest(
                item: item,
                reqItem: reqItem,
                answer: reqItem.request.allowOnce ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
            )
        case .script(let scriptItem):
            if let opts = scriptItem.decision.options, !opts.isEmpty {
                return .openSheet(label: L("去选择", "Choose"), filter: .blocker)
            }
            return .approveScript(item: item, scriptItem: scriptItem)
        case .automationRun, .workTask:
            return nil
        }
    }

    private enum QuickBarAction {
        case approveRequest(item: MasterAttentionItem, reqItem: LeverStore.PendingAttentionRequestItem, answer: RequestAnswer)
        case approveScript(item: MasterAttentionItem, scriptItem: LeverStore.PendingScriptDecisionItem)
        case openSheet(label: String, filter: MasterAttentionFilter)
    }

    var body: some View {
        let content = HStack(spacing: 10) {
            Button {
                Haptics.light()
                onOpenSheet(.all)
            } label: {
                HStack(spacing: 8) {
                    Circle()
                        .fill(snapshot.hasBlockers ? LeverTheme.approvalAmberDot : LeverTheme.inkPrimary)
                        .frame(width: 7, height: 7)

                    VStack(alignment: .leading, spacing: 1) {
                        HStack(spacing: 5) {
                            Text(
                                snapshot.hasBlockers
                                    ? L("\(snapshot.blockerCount) 项阻塞审批", "\(snapshot.blockerCount) Blocked")
                                    : L("\(snapshot.totalCount) 项待处理", "\(snapshot.totalCount) Pending")
                            )
                            .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(snapshot.hasBlockers ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                            .lineLimit(1)

                            if snapshot.hasBlockers && snapshot.totalCount > snapshot.blockerCount {
                                Text(L("· 共 \(snapshot.totalCount)", "· \(snapshot.totalCount) total"))
                                    .font(.system(size: 11.5, weight: .medium).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .lineLimit(1)
                            }
                        }

                        if let lead = leadItem {
                            Text("\(lead.agentName) · \(lead.title)")
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        }
                    }

                    Spacer(minLength: 4)
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            trailingControl
        }
        .padding(.leading, 14)
        .padding(.trailing, 8)
        .frame(height: isNativeAccessory ? nil : 48)
        .padding(.vertical, isNativeAccessory ? 4 : 0)

        if isNativeAccessory {
            content
        } else if #available(iOS 26.0, *) {
            content
                .glassEffect(.regular.interactive(), in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(
                            snapshot.hasBlockers ? LeverTheme.approvalAmber.opacity(0.32) : Color.clear,
                            lineWidth: 0.75
                        )
                )
                .shadow(color: Color.black.opacity(0.10), radius: 14, x: 0, y: 6)
                .padding(.horizontal, 16)
        } else {
            content
                .background(LeverTheme.surfaceElevated.opacity(0.96), in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(
                            snapshot.hasBlockers ? LeverTheme.approvalAmber.opacity(0.36) : LeverTheme.hairlineStrong,
                            lineWidth: 0.75
                        )
                )
                .shadow(color: Color.black.opacity(0.14), radius: 14, x: 0, y: 6)
                .padding(.horizontal, 16)
        }
    }

    @ViewBuilder
    private var trailingControl: some View {
        switch quickAction {
        case .approveRequest(let item, let reqItem, let answer):
            let busy = quickBusyId == item.id
            Button {
                guard !busy else { return }
                runQuickApproveRequest(item: item, reqItem: reqItem, answer: answer)
            } label: {
                HStack(spacing: 4) {
                    if busy {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(LeverTheme.surface)
                    } else {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .bold))
                    }
                    Text(L("允许", "Allow"))
                        .font(.system(size: 12.5, weight: .semibold))
                }
                .foregroundStyle(LeverTheme.surface)
                .padding(.horizontal, 12)
                .frame(height: 32)
                .background(LeverTheme.inkPrimary, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(busy)

        case .approveScript(let item, let scriptItem):
            let busy = quickBusyId == item.id
            Button {
                guard !busy else { return }
                runQuickApproveScript(item: item, scriptItem: scriptItem)
            } label: {
                HStack(spacing: 4) {
                    if busy {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(LeverTheme.surface)
                    } else {
                        Image(systemName: "checkmark")
                            .font(.system(size: 11, weight: .bold))
                    }
                    Text(L("允许", "Allow"))
                        .font(.system(size: 12.5, weight: .semibold))
                }
                .foregroundStyle(LeverTheme.surface)
                .padding(.horizontal, 12)
                .frame(height: 32)
                .background(LeverTheme.inkPrimary, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(busy)

        case .openSheet(let label, let filter):
            Button {
                Haptics.light()
                onOpenSheet(filter)
            } label: {
                Text(label)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.approvalAmber)
                    .padding(.horizontal, 11)
                    .frame(height: 32)
                    .background(LeverTheme.approvalAmberSoft, in: Capsule())
            }
            .buttonStyle(.plain)

        case nil:
            Button {
                Haptics.light()
                onOpenSheet(.all)
            } label: {
                HStack(spacing: 4) {
                    Text(L("处理", "Triage"))
                        .font(.system(size: 12.5, weight: .semibold))
                    Image(systemName: "chevron.up")
                        .font(.system(size: 10, weight: .bold))
                }
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 11)
                .frame(height: 32)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)
        }
    }

    private func runQuickApproveRequest(
        item: MasterAttentionItem,
        reqItem: LeverStore.PendingAttentionRequestItem,
        answer: RequestAnswer
    ) {
        quickBusyId = item.id
        Haptics.light()
        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
            store.markMasterOptimisticDismissed(item.id)
        }
        Task {
            defer { quickBusyId = nil }
            do {
                try await store.answerRequest(
                    deviceId: reqItem.deviceId,
                    chatId: reqItem.chatId,
                    isPrivate: reqItem.isPrivate,
                    request: reqItem.request,
                    answer: answer,
                    allowRun: false
                )
                let label = L("已允许：\(item.title)", "Allowed: \(item.title)")
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: L("已允许", "Allowed")
                )
                store.showBanner(label)
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
                store.scheduleTargetedIndexSync(deviceId: reqItem.deviceId, delayNs: 0)
            }
        }
    }

    private func runQuickApproveScript(
        item: MasterAttentionItem,
        scriptItem: LeverStore.PendingScriptDecisionItem
    ) {
        quickBusyId = item.id
        Haptics.light()
        withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
            store.markMasterOptimisticDismissed(item.id)
        }
        Task {
            defer { quickBusyId = nil }
            do {
                try await store.answerScriptDecision(
                    deviceId: scriptItem.deviceId,
                    decisionId: scriptItem.decision.id,
                    allow: true,
                    selected: nil
                )
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: L("已允许", "Allowed")
                )
                store.showBanner(L("已允许脚本操作", "Script allowed"))
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(.spring(response: 0.28, dampingFraction: 0.86)) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
            }
        }
    }
}

// MARK: - P3 Unified Pending Triage Sheet (Swipe + List/Batch Dual Mode)

enum UnifiedPendingViewMode: String, CaseIterable, Identifiable {
    case swipe
    case list
    var id: String { rawValue }
}

private enum UnifiedPendingTabFilter: Hashable, Identifiable {
    case domain(MasterAttentionFilter)
    case snoozed

    var id: String {
        switch self {
        case .domain(let f): return "d:\(f.rawValue)"
        case .snoozed: return "snoozed"
        }
    }
}

private struct UnifiedSnoozeRequest: Identifiable {
    let id = UUID()
    let title: String
    let currentSnoozedUntil: Int64?
    let items: [MasterAttentionItem]
    let snoozedEntry: MasterSnoozedItem?
    let onApplied: (() -> Void)?
}

struct UnifiedPendingSheetView: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    var initialFilter: MasterAttentionFilter = .all
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void
    let onOpenAutomationPlan: (PlanRoute) -> Void
    let onOpenAutomationRun: (RunRoute) -> Void
    let onOpenWorkTask: (String, String) -> Void
    let onAskMaster: (MessageQuote) -> Void

    @Environment(\.dismiss) private var dismiss
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var viewMode: UnifiedPendingViewMode = .swipe
    @State private var activeFilter: UnifiedPendingTabFilter = .domain(.all)
    @State private var swipeIndex: Int = 0
    @State private var dragOffset: CGSize = .zero
    @State private var isRefreshing: Bool = false
    @State private var submittingIds: Set<String> = []
    @State private var errorById: [String: String] = [:]
    @State private var armedDangerKey: String? = nil
    @State private var selectedIds: Set<String> = []
    @State private var expandedListRowId: String? = nil
    @State private var expandedVerdictIds: Set<String> = []
    @State private var snoozeRequest: UnifiedSnoozeRequest? = nil
    @State private var dispatchWorkTask: BoardTask? = nil
    @State private var didInitFilter = false

    private var showDeviceBadge: Bool {
        store.hostDevices.count > 1
    }

    private var snapshot: MasterAttentionSnapshot {
        MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
    }

    private var domainFilter: MasterAttentionFilter {
        switch activeFilter {
        case .domain(let f): return f
        case .snoozed: return .all
        }
    }

    private var visiblePendingItems: [MasterAttentionItem] {
        let list = snapshot.filtered(by: domainFilter)
        if list.isEmpty && domainFilter != .all {
            return snapshot.pending
        }
        return list
    }

    private var visibleBlockers: [MasterAttentionItem] {
        visiblePendingItems.filter(\.isBlocker)
    }

    private var visibleAsyncItems: [MasterAttentionItem] {
        visiblePendingItems.filter { !$0.isBlocker }
    }

    private var visibleCleanableAsync: [MasterAttentionItem] {
        visibleAsyncItems.filter(\.isBatchCleanable)
    }

    private var selectedCleanableItems: [MasterAttentionItem] {
        visibleCleanableAsync.filter { selectedIds.contains($0.id) }
    }

    private var selectedHasTriageWork: Bool {
        selectedCleanableItems.contains { item in
            switch item.kind {
            case .workTask(_, let reason, _, _, _):
                return reason == .unconfirmed
            case .automationRun(let deviceId, _, let run, _, _, _):
                return works?.hasPendingRunWorkItems(deviceId, run) == true
            default:
                return false
            }
        }
    }

    private var safeSwipeIndex: Int {
        guard !visiblePendingItems.isEmpty else { return 0 }
        return min(max(swipeIndex, 0), visiblePendingItems.count - 1)
    }

    private var currentSwipeItem: MasterAttentionItem? {
        guard !visiblePendingItems.isEmpty else { return nil }
        return visiblePendingItems[safeSwipeIndex]
    }

    private var nextSwipeItem: MasterAttentionItem? {
        guard visiblePendingItems.count > 1 else { return nil }
        return visiblePendingItems[(safeSwipeIndex + 1) % visiblePendingItems.count]
    }

    private var motionAnimation: Animation {
        reduceMotion
            ? .easeOut(duration: 0.16)
            : .spring(response: 0.30, dampingFraction: 0.86)
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                sheetHeader
                filterRail

                if activeFilter == .snoozed {
                    snoozedListBody
                } else if visiblePendingItems.isEmpty {
                    inboxZeroBody
                } else if viewMode == .swipe {
                    swipeDeckBody
                } else {
                    batchListBody
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .toolbar(.hidden, for: .navigationBar)
            .overlay(alignment: .bottom) {
                if activeFilter != .snoozed && viewMode == .list && !selectedCleanableItems.isEmpty {
                    batchSelectionDock
                }
            }
        }
        .onAppear {
            if !didInitFilter {
                didInitFilter = true
                if initialFilter != .all && !snapshot.filtered(by: initialFilter).isEmpty {
                    activeFilter = .domain(initialFilter)
                }
                if snapshot.totalCount >= 8 {
                    viewMode = .list
                }
            }
            triggerSilentRefresh()
        }
        .onChange(of: snapshot.pending.map(\.id)) { _, newIds in
            let valid = Set(newIds)
            selectedIds = selectedIds.intersection(valid)
            if let exp = expandedListRowId, !valid.contains(exp) {
                expandedListRowId = nil
            }
            if newIds.isEmpty {
                swipeIndex = 0
                dragOffset = .zero
            } else {
                if case .domain(let f) = activeFilter, f != .all, snapshot.filtered(by: f).isEmpty {
                    activeFilter = .domain(.all)
                }
                if swipeIndex >= visiblePendingItems.count {
                    swipeIndex = max(0, visiblePendingItems.count - 1)
                }
            }
        }
        .sheet(item: $snoozeRequest) { req in
            TaskSnoozeSheet(
                title: req.title,
                currentSnoozedUntil: req.currentSnoozedUntil,
                onSnooze: { untilMs in
                    if let entry = req.snoozedEntry {
                        rescheduleSnoozedEntry(entry, untilMs: untilMs)
                    } else {
                        applySnooze(req.items, untilMs: untilMs)
                    }
                    req.onApplied?()
                },
                onUnsnooze: req.snoozedEntry != nil ? {
                    if let entry = req.snoozedEntry {
                        unsnoozeEntry(entry)
                    }
                    req.onApplied?()
                } : nil
            )
        }
        .sheet(item: $dispatchWorkTask) { task in
            if let works {
                DispatchSheet(works: works, task: task)
            }
        }
    }

    // MARK: - Header & Mode Switcher

    private var sheetHeader: some View {
        HStack(spacing: 10) {
            HStack(spacing: 7) {
                Text(L("待处理", "Pending"))
                    .font(.system(size: 21, weight: .bold))
                    .foregroundStyle(LeverTheme.inkPrimary)

                if snapshot.totalCount > 0 {
                    Text("\(snapshot.totalCount)")
                        .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                        .foregroundStyle(snapshot.hasBlockers ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 3)
                        .background(
                            snapshot.hasBlockers ? LeverTheme.approvalAmberSoft : LeverTheme.surfaceInset,
                            in: Capsule()
                        )
                }

                if isRefreshing {
                    ProgressView()
                        .controlSize(.mini)
                        .tint(LeverTheme.inkTertiary)
                }
            }

            Spacer(minLength: 4)

            if activeFilter != .snoozed && !visiblePendingItems.isEmpty {
                HStack(spacing: 2) {
                    modeToggleButton(.swipe, icon: "rectangle.stack", title: L("滑卡", "Swipe"))
                    modeToggleButton(.list, icon: "checklist", title: L("列表", "List"))
                }
                .padding(2.5)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }

            LiquidGlassIconButton(
                systemImage: "xmark",
                accessibilityLabel: L("关闭待处理", "Close Pending"),
                size: 32,
                iconSize: 13
            ) {
                dismiss()
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 10)
    }

    private func modeToggleButton(_ mode: UnifiedPendingViewMode, icon: String, title: String) -> some View {
        let active = viewMode == mode
        return Button {
            Haptics.light()
            withAnimation(motionAnimation) {
                viewMode = mode
                dragOffset = .zero
                if mode == .swipe {
                    selectedIds.removeAll()
                }
            }
        } label: {
            HStack(spacing: 4) {
                Image(systemName: icon)
                    .font(.system(size: 11, weight: .semibold))
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
            }
            .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
            .padding(.horizontal, 10)
            .frame(height: 27)
            .background(active ? LeverTheme.surface : Color.clear, in: Capsule())
            .shadow(color: active ? Color.black.opacity(0.06) : .clear, radius: 3, x: 0, y: 1)
        }
        .buttonStyle(.plain)
    }

    // MARK: - Domain Filter Rail

    private var filterRail: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 7) {
                filterPill(
                    target: .domain(.all),
                    title: L("全部", "All"),
                    count: snapshot.totalCount,
                    amber: false
                )
                if snapshot.blockerCount > 0 {
                    filterPill(
                        target: .domain(.blocker),
                        title: L("阻塞", "Blocked"),
                        count: snapshot.blockerCount,
                        amber: true
                    )
                }
                if snapshot.automationCount > 0 {
                    filterPill(
                        target: .domain(.automation),
                        title: L("自动化", "Automations"),
                        count: snapshot.automationCount,
                        amber: false
                    )
                }
                if snapshot.worksCount > 0 {
                    filterPill(
                        target: .domain(.works),
                        title: L("工作", "Works"),
                        count: snapshot.worksCount,
                        amber: false
                    )
                }
                if !snapshot.snoozed.isEmpty {
                    filterPill(
                        target: .snoozed,
                        title: L("已延后", "Snoozed"),
                        count: snapshot.snoozed.count,
                        amber: false
                    )
                }
            }
            .padding(.horizontal, 16)
            .padding(.bottom, 10)
        }
    }

    private func filterPill(target: UnifiedPendingTabFilter, title: String, count: Int, amber: Bool) -> some View {
        let selected = activeFilter == target
        return Button {
            Haptics.light()
            withAnimation(motionAnimation) {
                activeFilter = target
                swipeIndex = 0
                dragOffset = .zero
                selectedIds.removeAll()
            }
        } label: {
            HStack(spacing: 4.5) {
                if amber {
                    Circle()
                        .fill(selected ? LeverTheme.surface : LeverTheme.approvalAmberDot)
                        .frame(width: 6, height: 6)
                }
                Text(title)
                    .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                Text("\(count)")
                    .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                    .opacity(selected ? 0.85 : 0.7)
            }
            .foregroundStyle(
                selected
                    ? LeverTheme.surface
                    : (amber ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
            )
            .padding(.horizontal, 11)
            .frame(height: 30)
            .background(
                selected
                    ? LeverTheme.inkPrimary
                    : (amber ? LeverTheme.approvalAmberSoft : LeverTheme.surface),
                in: Capsule()
            )
            .overlay(
                Capsule()
                    .strokeBorder(
                        selected
                            ? Color.clear
                            : (amber ? LeverTheme.approvalAmber.opacity(0.28) : LeverTheme.hairline),
                        lineWidth: 0.6
                    )
            )
        }
        .buttonStyle(.plain)
    }

    // MARK: - Mode 1: Swipe Card Deck

    private var swipeDeckBody: some View {
        VStack(spacing: 0) {
            if visibleCleanableAsync.count >= 2 {
                HStack(spacing: 8) {
                    Text(L("右滑允许/已阅 · 左滑延后至明早", "Swipe right to approve/clear · left to snooze"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)

                    Spacer(minLength: 4)

                    Button {
                        batchClear(visibleCleanableAsync, acceptTriage: false)
                    } label: {
                        Text(L("一键清非阻塞 \(visibleCleanableAsync.count)", "Clear \(visibleCleanableAsync.count)"))
                            .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .frame(height: 26)
                            .background(LeverTheme.surface, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.6))
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 16)
                .padding(.bottom, 8)
            } else {
                Text(L("右滑允许或标为已阅 · 左滑延后至明早 · 点下方按钮也可操作", "Swipe right to approve/clear · left to snooze · or use buttons below"))
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(.horizontal, 16)
                    .padding(.bottom, 8)
            }

            ScrollView {
                VStack(spacing: 14) {
                    ZStack(alignment: .top) {
                        if visiblePendingItems.count >= 3 {
                            RoundedRectangle(cornerRadius: 20, style: .continuous)
                                .fill(LeverTheme.surfaceElevated)
                                .overlay(
                                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                                        .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
                                )
                                .frame(height: 54)
                                .padding(.horizontal, 26)
                                .offset(y: 0)
                        }

                        if let next = nextSwipeItem {
                            HStack(spacing: 6) {
                                itemAvatar(next, size: 18)
                                Text(next.title)
                                    .font(.system(size: 12, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                                Spacer(minLength: 4)
                                Text(L("下一项", "Next"))
                                    .font(.system(size: 11))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 14)
                            .padding(.top, 9)
                            .padding(.bottom, 22)
                            .frame(maxWidth: .infinity)
                            .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 20, style: .continuous)
                                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                            )
                            .padding(.horizontal, 14)
                            .offset(y: visiblePendingItems.count >= 3 ? 8 : 0)
                        }

                        if let active = currentSwipeItem {
                            swipeableCard(active)
                                .id(active.id)
                                .padding(.top, visiblePendingItems.count >= 3 ? 40 : (visiblePendingItems.count == 2 ? 32 : 0))
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.top, 4)

                    if visiblePendingItems.count > 1 {
                        swipeDeckStepper
                            .padding(.horizontal, 16)
                    }
                }
                .padding(.bottom, 28)
            }
            .scrollIndicators(.hidden)
        }
    }

    private func swipeableCard(_ item: MasterAttentionItem) -> some View {
        let rightProgress = min(1, max(0, (dragOffset.width - 24) / 76))
        let leftProgress = min(1, max(0, (-dragOffset.width - 24) / 76))
        let rightLabel = swipeRightLabel(for: item)
        let canSwipeRight = canTriggerSwipeRight(for: item)
        let canSwipeLeft = !item.isBlocker && item.canControl

        return pendingCardContent(item)
            .overlay(alignment: .topLeading) {
                if rightProgress > 0.05 && canSwipeRight {
                    Text(rightLabel)
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(LeverTheme.runningEmerald)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 5)
                        .background(LeverTheme.runningEmeraldSoft, in: Capsule())
                        .overlay(Capsule().strokeBorder(LeverTheme.runningEmerald.opacity(0.6), lineWidth: 1))
                        .padding(14)
                        .opacity(rightProgress)
                        .allowsHitTesting(false)
                }
            }
            .overlay(alignment: .topTrailing) {
                if leftProgress > 0.05 {
                    Text(canSwipeLeft ? L("延后至明早", "Snooze") : L("审批不可延后", "Cannot snooze"))
                        .font(.system(size: 13, weight: .bold))
                        .foregroundStyle(LeverTheme.approvalAmber)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 5)
                        .background(LeverTheme.approvalAmberSoft, in: Capsule())
                        .overlay(Capsule().strokeBorder(LeverTheme.approvalAmber.opacity(0.6), lineWidth: 1))
                        .padding(14)
                        .opacity(leftProgress)
                        .allowsHitTesting(false)
                }
            }
            .offset(x: dragOffset.width, y: dragOffset.height * 0.12)
            .rotationEffect(.degrees(Double(dragOffset.width) * 0.03))
            .gesture(
                DragGesture(minimumDistance: 16)
                    .onChanged { value in
                        guard abs(value.translation.width) > abs(value.translation.height) * 0.85 else { return }
                        if value.translation.width < 0 && !canSwipeLeft {
                            dragOffset = CGSize(width: value.translation.width * 0.35, height: 0)
                        } else if value.translation.width > 0 && !canSwipeRight {
                            dragOffset = CGSize(width: value.translation.width * 0.35, height: 0)
                        } else {
                            dragOffset = value.translation
                        }
                    }
                    .onEnded { value in
                        let rightThreshold: CGFloat = item.isBlocker ? 128 : 96
                        if value.translation.width > rightThreshold && canSwipeRight {
                            withAnimation(.easeOut(duration: 0.18)) {
                                dragOffset = CGSize(width: 420, height: 0)
                            }
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.16) {
                                dragOffset = .zero
                                triggerSwipeRightAction(item)
                            }
                        } else if value.translation.width < -96 && canSwipeLeft {
                            withAnimation(.easeOut(duration: 0.18)) {
                                dragOffset = CGSize(width: -420, height: 0)
                            }
                            DispatchQueue.main.asyncAfter(deadline: .now() + 0.16) {
                                dragOffset = .zero
                                let until = MasterDateFormat.tomorrowMorning()
                                applySnooze([item], untilMs: Int64(until.timeIntervalSince1970 * 1000))
                            }
                        } else {
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.78)) {
                                dragOffset = .zero
                            }
                        }
                    }
            )
    }

    private var swipeDeckStepper: some View {
        HStack(spacing: 10) {
            LiquidGlassIconButton(
                systemImage: "chevron.left",
                accessibilityLabel: L("上一项", "Previous"),
                size: 34,
                iconSize: 13
            ) {
                withAnimation(motionAnimation) {
                    dragOffset = .zero
                    swipeIndex = (safeSwipeIndex - 1 + visiblePendingItems.count) % visiblePendingItems.count
                }
            }

            Text("\(safeSwipeIndex + 1) / \(visiblePendingItems.count)")
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 12)
                .frame(height: 32)
                .background(LeverTheme.surface, in: Capsule())
                .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.6))

            LiquidGlassIconButton(
                systemImage: "chevron.right",
                accessibilityLabel: L("下一项", "Next"),
                size: 34,
                iconSize: 13
            ) {
                withAnimation(motionAnimation) {
                    dragOffset = .zero
                    swipeIndex = (safeSwipeIndex + 1) % visiblePendingItems.count
                }
            }

            Spacer(minLength: 4)

            Button {
                Haptics.light()
                withAnimation(motionAnimation) {
                    dragOffset = .zero
                    swipeIndex = (safeSwipeIndex + 1) % visiblePendingItems.count
                }
            } label: {
                Text(L("跳过看下一张", "Skip"))
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 12)
                    .frame(height: 32)
                    .background(LeverTheme.surface, in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.6))
            }
            .buttonStyle(.plain)
        }
    }

    // MARK: - Mode 2: List & Batch Triage

    private var batchListBody: some View {
        let allSelected = !visibleCleanableAsync.isEmpty && selectedCleanableItems.count == visibleCleanableAsync.count
        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                if !visibleCleanableAsync.isEmpty {
                    HStack(spacing: 8) {
                        Button {
                            Haptics.light()
                            withAnimation(motionAnimation) {
                                if allSelected {
                                    selectedIds.removeAll()
                                } else {
                                    selectedIds = Set(visibleCleanableAsync.map(\.id))
                                }
                            }
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: allSelected ? "checkmark.circle.fill" : "circle")
                                    .font(.system(size: 14, weight: .medium))
                                Text(allSelected ? L("取消全选", "Deselect") : L("全选可清项", "Select All"))
                                    .font(.system(size: 12.5, weight: .medium))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 11)
                            .frame(height: 30)
                            .background(LeverTheme.surface, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.6))
                        }
                        .buttonStyle(.plain)

                        Spacer(minLength: 4)

                        Button {
                            batchClear(visibleCleanableAsync, acceptTriage: false)
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "sparkles")
                                    .font(.system(size: 11, weight: .semibold))
                                Text(L("一键清非阻塞 (\(visibleCleanableAsync.count))", "Clear Async (\(visibleCleanableAsync.count))"))
                                    .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                            }
                            .foregroundStyle(LeverTheme.surface)
                            .padding(.horizontal, 12)
                            .frame(height: 30)
                            .background(LeverTheme.inkPrimary, in: Capsule())
                        }
                        .buttonStyle(.plain)
                    }
                    .padding(.horizontal, 16)
                }

                if !visibleBlockers.isEmpty {
                    sectionHeader(
                        title: L("阻塞审批（逐条确认）", "Blockers (Confirm Individually)"),
                        count: visibleBlockers.count,
                        amber: true
                    )
                    ForEach(visibleBlockers) { item in
                        pendingCardContent(item)
                            .padding(.horizontal, 16)
                    }
                }

                if !visibleAsyncItems.isEmpty {
                    sectionHeader(
                        title: L("自动化与工作（支持多选批量处理）", "Automations & Works (Batch Cleanable)"),
                        count: visibleAsyncItems.count,
                        amber: false
                    )
                    ForEach(visibleAsyncItems) { item in
                        compactBatchRow(item)
                            .padding(.horizontal, 16)
                    }
                }
            }
            .padding(.top, 4)
            .padding(.bottom, selectedCleanableItems.isEmpty ? 28 : 96)
        }
        .refreshable {
            await performRefresh()
        }
    }

    private func sectionHeader(title: String, count: Int, amber: Bool) -> some View {
        HStack(spacing: 6) {
            if amber {
                Circle()
                    .fill(LeverTheme.approvalAmberDot)
                    .frame(width: 6, height: 6)
            }
            Text(title)
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(amber ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
            Text("\(count)")
                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(LeverTheme.inkTertiary)
            Spacer()
        }
        .padding(.horizontal, 18)
        .padding(.top, 4)
    }

    private func compactBatchRow(_ item: MasterAttentionItem) -> some View {
        let isSelected = selectedIds.contains(item.id)
        let isExpanded = expandedListRowId == item.id

        return VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .center, spacing: 10) {
                if item.isBatchCleanable {
                    Button {
                        Haptics.light()
                        if isSelected {
                            selectedIds.remove(item.id)
                        } else {
                            selectedIds.insert(item.id)
                        }
                    } label: {
                        Image(systemName: isSelected ? "checkmark.circle.fill" : "circle")
                            .font(.system(size: 18, weight: .medium))
                            .foregroundStyle(isSelected ? LeverTheme.inkPrimary : LeverTheme.inkTertiary)
                    }
                    .buttonStyle(.plain)
                }

                Button {
                    Haptics.light()
                    withAnimation(motionAnimation) {
                        expandedListRowId = isExpanded ? nil : item.id
                    }
                } label: {
                    HStack(spacing: 9) {
                        itemAvatar(item, size: 28)

                        VStack(alignment: .leading, spacing: 2.5) {
                            HStack(spacing: 6) {
                                Text(item.title)
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                Spacer(minLength: 4)
                                Text(item.timeText)
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            HStack(spacing: 5) {
                                badgeCapsule(item.badge, tone: item.badgeTone)
                                Text(item.agentName)
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                                if showDeviceBadge {
                                    Text("· \(item.deviceName)")
                                        .font(.system(size: 11))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                        .lineLimit(1)
                                }
                            }
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if item.canControl && !isExpanded {
                    Button {
                        triggerSwipeRightAction(item)
                    } label: {
                        Image(systemName: "checkmark")
                            .font(.system(size: 12, weight: .bold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 28, height: 28)
                            .background(LeverTheme.surfaceInset, in: Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(swipeRightLabel(for: item))
                }
            }
            .padding(12)

            if isExpanded {
                Divider().overlay(LeverTheme.hairline)
                VStack(alignment: .leading, spacing: 10) {
                    if !item.subtitle.isEmpty {
                        Text(item.subtitle)
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(4)
                    }
                    itemActionBody(item)
                    cardUtilityFooter(item)
                }
                .padding(12)
            }
        }
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(isSelected ? LeverTheme.inkPrimary.opacity(0.45) : LeverTheme.hairline, lineWidth: isSelected ? 1 : 0.7)
        )
    }

    private var batchSelectionDock: some View {
        HStack(spacing: 8) {
            Text(L("已选 \(selectedCleanableItems.count)", "\(selectedCleanableItems.count) selected"))
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(LeverTheme.inkPrimary)

            Spacer(minLength: 4)

            if selectedHasTriageWork {
                LiquidGlassProminentButton(title: L("采纳", "Accept"), systemImage: "checkmark", size: .xs) {
                    batchClear(selectedCleanableItems, acceptTriage: true)
                }
            }

            LiquidGlassCapsuleButton(title: L("延后", "Snooze"), systemImage: "alarm", size: .xs) {
                let targets = selectedCleanableItems
                snoozeRequest = UnifiedSnoozeRequest(
                    title: L("批量延后 \(targets.count) 项", "Snooze \(targets.count) Items"),
                    currentSnoozedUntil: nil,
                    items: targets,
                    snoozedEntry: nil,
                    onApplied: { selectedIds.removeAll() }
                )
            }

            LiquidGlassCapsuleButton(title: L("标为已处理", "Clear"), systemImage: "tray.and.arrow.down", size: .xs) {
                batchClear(selectedCleanableItems, acceptTriage: false)
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(LeverTheme.surfaceElevated.opacity(0.97), in: Capsule())
        .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75))
        .shadow(color: Color.black.opacity(0.18), radius: 14, x: 0, y: 6)
        .padding(.horizontal, 16)
        .padding(.bottom, 14)
        .transition(.move(edge: .bottom).combined(with: .opacity))
    }

    // MARK: - Snoozed View

    private var snoozedListBody: some View {
        ScrollView {
            LazyVStack(spacing: 10) {
                if snapshot.snoozed.isEmpty {
                    VStack(spacing: 8) {
                        Image(systemName: "alarm")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(L("暂无延后事项", "No snoozed items"))
                            .font(.system(size: 15, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.top, 56)
                } else {
                    ForEach(snapshot.snoozed) { entry in
                        HStack(alignment: .center, spacing: 10) {
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 6) {
                                    Text(entry.agentName)
                                        .font(.system(size: 12, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                    Text(entry.badge)
                                        .font(.system(size: 11, weight: .medium).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.horizontal, 7)
                                        .padding(.vertical, 2)
                                        .background(LeverTheme.surfaceInset, in: Capsule())
                                }
                                Text(entry.title)
                                    .font(.system(size: 14, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(2)
                            }
                            Spacer(minLength: 6)
                            HStack(spacing: 6) {
                                LiquidGlassCapsuleButton(title: L("调时", "Time"), size: .xs) {
                                    let currentTs: Int64? = {
                                        switch entry.source {
                                        case .automationRun(_, let run, _): return run.snoozedUntil
                                        case .workTask(let task): return task.taskSnoozedUntil
                                        }
                                    }()
                                    snoozeRequest = UnifiedSnoozeRequest(
                                        title: L("调整延后时间", "Adjust Snooze"),
                                        currentSnoozedUntil: currentTs,
                                        items: [],
                                        snoozedEntry: entry,
                                        onApplied: nil
                                    )
                                }
                                LiquidGlassProminentButton(title: L("唤回", "Wake"), systemImage: "bell", size: .xs) {
                                    unsnoozeEntry(entry)
                                }
                            }
                        }
                        .padding(13)
                        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 16, style: .continuous)
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.7)
                        )
                        .padding(.horizontal, 16)
                    }
                }
            }
            .padding(.top, 4)
            .padding(.bottom, 28)
        }
    }

    // MARK: - Inbox Zero State

    private var inboxZeroBody: some View {
        VStack(spacing: 14) {
            Spacer(minLength: 32)
            Image(systemName: "checkmark.circle.fill")
                .font(.system(size: 46, weight: .light))
                .foregroundStyle(LeverTheme.runningEmerald)

            Text(L("待处理已全部清零", "All Caught Up"))
                .font(.system(size: 18, weight: .bold))
                .foregroundStyle(LeverTheme.inkPrimary)

            Text(L("审批、自动化与工作待处理均已同步清空，底部悬浮胶囊也会自动收起。", "Approvals, automations, and work items are all clear across Desktop and Mobile."))
                .font(.system(size: 13.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .multilineTextAlignment(.center)
                .padding(.horizontal, 28)

            HStack(spacing: 10) {
                LiquidGlassProminentButton(title: L("完成", "Done"), size: .sm) {
                    dismiss()
                }
                if let master = MasterAgentIdentity.findMasterRow(in: store.cachedFeedRows) {
                    LiquidGlassCapsuleButton(title: L("和 Lever 对话", "Chat with Lever"), systemImage: "message", size: .sm) {
                        dismiss()
                        onOpenChat(ChatRoute(
                            deviceId: master.device.id,
                            agentId: master.agentId,
                            chatId: master.latestChat?.id,
                            isPrivate: master.isPrivate,
                            initialTopicId: nil
                        ))
                    }
                }
            }
            .padding(.top, 4)
            Spacer(minLength: 48)
        }
        .frame(maxWidth: .infinity)
    }

    // MARK: - Unified Card Presentation

    private func pendingCardContent(_ item: MasterAttentionItem) -> some View {
        VStack(alignment: .leading, spacing: 11) {
            // Card Header
            HStack(alignment: .center, spacing: 9) {
                itemAvatar(item, size: 30)

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(item.agentName)
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        badgeCapsule(item.badge, tone: item.badgeTone)

                        if showDeviceBadge {
                            Text(item.deviceName)
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .lineLimit(1)
                        }
                    }

                    if !item.timeText.isEmpty {
                        Text(item.timeText)
                            .font(.system(size: 11).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }

                Spacer(minLength: 4)

                if !item.isOnline {
                    Text(L("离线只读", "Offline"))
                        .font(.system(size: 10.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .padding(.horizontal, 7)
                        .padding(.vertical, 3)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                }
            }

            if let err = errorById[item.id], !err.isEmpty {
                Text(err)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.unreadRed)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 6)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.unreadRed.opacity(0.10), in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }

            itemActionBody(item)

            if expandedVerdictIds.contains(item.id) {
                quickVerdictBox(item)
            }

            cardUtilityFooter(item)
        }
        .padding(.leading, item.isBlocker ? 16 : 14)
        .padding(.trailing, 14)
        .padding(.vertical, 14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        .overlay(alignment: .leading) {
            if item.isBlocker {
                RoundedRectangle(cornerRadius: 2, style: .continuous)
                    .fill(LeverTheme.approvalAmber)
                    .frame(width: 3.5)
                    .padding(.vertical, 14)
            }
        }
        .overlay(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .strokeBorder(item.isBlocker ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairlineStrong, lineWidth: 0.75)
        )
        .shadow(color: Color.black.opacity(0.08), radius: 14, x: 0, y: 6)
    }

    @ViewBuilder
    private func itemActionBody(_ item: MasterAttentionItem) -> some View {
        let disabled = !item.canControl || submittingIds.contains(item.id)
        switch item.kind {
        case .request(let reqItem):
            RequestActionCard(
                request: reqItem.request,
                disabled: disabled,
                sourceLabel: reqItem.isQuestion ? L("待回答", "Question") : L("待审批", "Approval"),
                onSubmit: { answer, allowRun in
                    submitRequestDecision(item: item, reqItem: reqItem, answer: answer, allowRun: allowRun)
                },
                onCancelTimeout: {
                    Task {
                        try? await store.cancelRequestTimeout(
                            deviceId: reqItem.deviceId,
                            chatId: reqItem.chatId,
                            isPrivate: reqItem.isPrivate,
                            requestId: reqItem.request.id
                        )
                    }
                },
                onClarify: reqItem.canClarify ? { question in
                    _ = try await store.clarifyRequest(
                        deviceId: reqItem.deviceId,
                        chatId: reqItem.chatId,
                        isPrivate: reqItem.isPrivate,
                        requestId: reqItem.request.id,
                        question: question
                    )
                } : nil
            )

        case .script(let scriptItem):
            VStack(alignment: .leading, spacing: 9) {
                Text(item.title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                if !item.subtitle.isEmpty {
                    Text(item.subtitle)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(4)
                }
                if let options = scriptItem.decision.options, !options.isEmpty {
                    VStack(spacing: 6) {
                        ForEach(options) { opt in
                            let isDanger = opt.style == "danger"
                            let key = "\(item.id):\(opt.id)"
                            let isArmed = armedDangerKey == key
                            Button {
                                if isDanger && !isArmed {
                                    Haptics.light()
                                    armedDangerKey = key
                                    return
                                }
                                armedDangerKey = nil
                                submitScriptDecision(
                                    item: item,
                                    scriptItem: scriptItem,
                                    allow: true,
                                    selected: opt.id,
                                    label: L("已选择：\(opt.label)", "Selected: \(opt.label)")
                                )
                            } label: {
                                Text(isArmed ? L("再次点击确认：\(opt.label)", "Tap again to confirm: \(opt.label)") : opt.label)
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(isDanger ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                                    .frame(maxWidth: .infinity)
                                    .frame(height: 36)
                                    .background(isDanger ? LeverTheme.unreadRed.opacity(0.10) : LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 11, style: .continuous))
                            }
                            .buttonStyle(.plain)
                            .disabled(disabled)
                        }
                    }
                } else {
                    HStack(spacing: 8) {
                        LiquidGlassProminentButton(title: L("允许", "Allow"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            submitScriptDecision(item: item, scriptItem: scriptItem, allow: true, selected: nil, label: L("已允许", "Allowed"))
                        }
                        .disabled(disabled)
                        LiquidGlassCapsuleButton(title: L("拒绝", "Deny"), size: .sm, role: .destructive, fullWidth: true) {
                            submitScriptDecision(item: item, scriptItem: scriptItem, allow: false, selected: nil, label: L("已拒绝", "Denied"))
                        }
                        .disabled(disabled)
                    }
                }
            }

        case .automationRun(let deviceId, _, let run, let plan, _, _):
            let isFailed = (run.latestStatus ?? run.status) == "failed" || !(run.latestError ?? run.error ?? "").isEmpty
            let hasProposals = works?.hasPendingRunWorkItems(deviceId, run) == true
            VStack(alignment: .leading, spacing: 9) {
                Text(item.title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                if !item.subtitle.isEmpty {
                    Text(item.subtitle)
                        .font(.system(size: 13))
                        .foregroundStyle(isFailed ? LeverTheme.approvalAmber : LeverTheme.inkSecondary)
                        .lineLimit(4)
                }

                // Deliverable metrics strip
                if (run.changeSummary?.files ?? 0) > 0 || !(run.pullRequests ?? []).isEmpty || !(run.reportItems ?? []).isEmpty || hasProposals {
                    HStack(spacing: 8) {
                        if let changes = run.changeSummary, changes.files > 0 {
                            Text("+\(changes.additions) -\(changes.deletions)")
                                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        if let pr = run.pullRequests?.first {
                            Text("PR #\(pr.number)")
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        if let count = run.reportItems?.count, count > 0 {
                            Text(L("\(count) 条发现", "\(count) findings"))
                                .font(.system(size: 11.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        if hasProposals {
                            Text(L("含待采纳提案", "Has proposals"))
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                        }
                    }
                }

                HStack(spacing: 7) {
                    if isFailed {
                        LiquidGlassProminentButton(title: L("重跑", "Retry"), systemImage: "arrow.clockwise", size: .sm, fullWidth: true) {
                            retryAutomationRun(item: item, deviceId: deviceId, run: run)
                        }
                        .disabled(disabled)
                        LiquidGlassCapsuleButton(title: L("忽略", "Dismiss"), size: .sm) {
                            markAutomationDone(item: item, deviceId: deviceId, run: run, acceptLinked: false, dismissLinked: true, label: L("已忽略", "Dismissed"))
                        }
                        .disabled(disabled)
                    } else if hasProposals {
                        LiquidGlassProminentButton(title: L("采纳提案", "Accept"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            markAutomationDone(item: item, deviceId: deviceId, run: run, acceptLinked: true, dismissLinked: false, label: L("已采纳提案", "Accepted"))
                        }
                        .disabled(disabled)
                        LiquidGlassCapsuleButton(title: L("忽略", "Dismiss"), size: .sm) {
                            markAutomationDone(item: item, deviceId: deviceId, run: run, acceptLinked: false, dismissLinked: true, label: L("已忽略", "Dismissed"))
                        }
                        .disabled(disabled)
                    } else {
                        LiquidGlassProminentButton(title: L("标为已阅", "Mark Read"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            markAutomationDone(item: item, deviceId: deviceId, run: run, acceptLinked: false, dismissLinked: true, label: L("已标为已阅", "Marked read"))
                        }
                        .disabled(disabled)
                    }

                    LiquidGlassCapsuleButton(title: L("延后", "Snooze"), systemImage: "alarm", size: .sm) {
                        snoozeRequest = UnifiedSnoozeRequest(
                            title: plan?.name ?? item.title,
                            currentSnoozedUntil: run.snoozedUntil,
                            items: [item],
                            snoozedEntry: nil,
                            onApplied: nil
                        )
                    }
                    .disabled(disabled)
                }
            }

        case .workTask(let task, let reason, _, _, _):
            VStack(alignment: .leading, spacing: 9) {
                Text(item.title)
                    .font(.system(size: 15, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                if !item.subtitle.isEmpty {
                    Text(item.subtitle)
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(4)
                }

                HStack(spacing: 7) {
                    if reason == .unconfirmed {
                        LiquidGlassProminentButton(title: L("收下待办", "Accept"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            mutateWorkTask(item: item, task: task, action: "accept", label: L("已收下到看板", "Accepted to board"))
                        }
                        .disabled(disabled)
                    } else {
                        LiquidGlassProminentButton(title: L("完成", "Done"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            completeWorkTask(item: item, task: task)
                        }
                        .disabled(disabled)
                    }

                    if item.isOnline && works != nil {
                        LiquidGlassCapsuleButton(title: L("派发", "Dispatch"), systemImage: "paperplane", size: .sm) {
                            dispatchWorkTask = task
                        }
                        .disabled(disabled)
                    }

                    if task.canSnooze {
                        LiquidGlassCapsuleButton(title: L("延后", "Snooze"), systemImage: "alarm", size: .sm) {
                            snoozeRequest = UnifiedSnoozeRequest(
                                title: task.title,
                                currentSnoozedUntil: task.taskSnoozedUntil,
                                items: [item],
                                snoozedEntry: nil,
                                onApplied: nil
                            )
                        }
                        .disabled(disabled)
                    }
                }
            }
        }
    }

    // MARK: - Inline Quick Verdict & Utility Footer

    private func quickVerdictBox(_ item: MasterAttentionItem) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            HStack(spacing: 5) {
                Image(systemName: "sparkles")
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(L("快速摘要", "Quick Context"))
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Spacer()
            }
            Text(quickContextSummary(for: item))
                .font(.system(size: 12.5))
                .foregroundStyle(LeverTheme.inkSecondary)
                .fixedSize(horizontal: false, vertical: true)

            Button {
                Haptics.light()
                let quote = MessageQuote(
                    runId: item.id,
                    role: "assistant",
                    author: item.quoteAuthor,
                    text: item.quoteText
                )
                dismiss()
                onAskMaster(quote)
            } label: {
                HStack(spacing: 4) {
                    Text(L("交给 Lever 深度分析", "Ask Lever to Analyze"))
                        .font(.system(size: 12, weight: .semibold))
                    Image(systemName: "arrow.up.right")
                        .font(.system(size: 10, weight: .semibold))
                }
                .foregroundStyle(LeverTheme.inkPrimary)
            }
            .buttonStyle(.plain)
        }
        .padding(11)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func quickContextSummary(for item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request(let reqItem):
            let kindText = reqItem.isQuestion
                ? L("Agent 正在等待你的选择才能继续执行。", "The Agent is paused waiting for your choice.")
                : L("该操作需要你的权限确认后才会执行；如不确定影响，可点下方直接向 Lever 提问或查看原会话。", "This action requires your approval before running; ask Lever or open the origin chat to inspect details.")
            return "\(item.deviceName) · \(kindText)"
        case .script(let scriptItem):
            let src = scriptItem.decision.source?.isEmpty == false ? scriptItem.decision.source! : L("外部脚本", "Script")
            return L("来源：\(src)（\(item.deviceName)）。脚本正挂起等待放行或拒绝。", "Source: \(src) (\(item.deviceName)). Script is waiting for your decision.")
        case .automationRun(_, _, let run, let plan, _, _):
            let planTitle = plan?.name ?? run.name
            let changesText = (run.changeSummary?.files ?? 0) > 0
                ? L("，涉及 \(run.changeSummary!.files) 个文件改动", ", touching \(run.changeSummary!.files) files")
                : ""
            let proposalText = !(run.workItemIds ?? []).isEmpty
                ? L("，生成 \((run.workItemIds ?? []).count) 条关联提案", ", with \((run.workItemIds ?? []).count) linked proposals")
                : ""
            return L("计划「\(planTitle)」运行结果（\(item.deviceName)）\(changesText)\(proposalText)。", "Result from plan \"\(planTitle)\" on \(item.deviceName)\(changesText)\(proposalText).")
        case .workTask(let task, let reason, _, _, _):
            let proj = task.project.isEmpty ? L("未分组", "No project") : task.project
            let reasonDesc: String = {
                switch reason {
                case .unconfirmed: return L("新捕获任务，待确认是否纳入看板", "Newly captured item awaiting triage")
                case .deadline: return L("即将到期或已逾期，建议尽快处理或重新延后", "Overdue or due within 24h")
                case .review: return L("Agent 已完成执行，等待你验收或归档", "Agent finished execution; ready for review")
                case .attention: return L("执行过程中遇到阻塞或报错", "Blocked or errored during execution")
                case .snoozed: return L("此前暂缓的任务已到唤回时间", "Previously snoozed task is now due")
                case .request: return L("等待审批确认", "Waiting for approval")
                }
            }()
            return L("项目：\(proj) · \(reasonDesc)。", "Project: \(proj) · \(reasonDesc).")
        }
    }

    private func cardUtilityFooter(_ item: MasterAttentionItem) -> some View {
        let isVerdictOpen = expandedVerdictIds.contains(item.id)
        return HStack(spacing: 8) {
            Button {
                Haptics.light()
                withAnimation(motionAnimation) {
                    if isVerdictOpen {
                        expandedVerdictIds.remove(item.id)
                    } else {
                        expandedVerdictIds.insert(item.id)
                    }
                }
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "sparkles")
                        .font(.system(size: 11, weight: .semibold))
                    Text(isVerdictOpen ? L("收起速判", "Hide Context") : L("AI 速判", "Quick Context"))
                        .font(.system(size: 12, weight: .medium))
                }
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 10)
                .frame(height: 28)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }
            .buttonStyle(.plain)

            Spacer(minLength: 4)

            if canOpenOrigin(item) {
                Button {
                    Haptics.light()
                    openOrigin(item)
                } label: {
                    HStack(spacing: 3.5) {
                        Text(originLabel(item))
                        Image(systemName: "arrow.up.right")
                            .font(.system(size: 10, weight: .semibold))
                    }
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 8)
                    .frame(height: 28)
                }
                .buttonStyle(.plain)
            }
        }
    }

    // MARK: - Helpers & Badge Styling

    private func itemAvatar(_ item: MasterAttentionItem, size: CGFloat) -> some View {
        AgentAvatarView(
            name: item.agentName,
            avatar: item.agentAvatar,
            avatarSpec: item.agentAvatarSpec,
            deviceId: item.deviceId,
            store: store,
            seed: item.agentId ?? item.id,
            size: size
        )
    }

    private func badgeCapsule(_ text: String, tone: MasterAttentionBadgeTone) -> some View {
        let fg: Color
        let bg: Color
        switch tone {
        case .attention:
            fg = LeverTheme.approvalAmber
            bg = LeverTheme.approvalAmberSoft
        case .danger:
            fg = LeverTheme.unreadRed
            bg = LeverTheme.unreadRed.opacity(0.12)
        case .info:
            fg = LeverTheme.inkPrimary
            bg = LeverTheme.surfaceInset
        case .neutral:
            fg = LeverTheme.inkSecondary
            bg = LeverTheme.surfaceInset
        }
        return Text(text)
            .font(.system(size: 10.5, weight: .semibold))
            .foregroundStyle(fg)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background(bg, in: Capsule())
            .fixedSize()
    }

    // MARK: - Swipe Primary Action Resolution

    private func canTriggerSwipeRight(for item: MasterAttentionItem) -> Bool {
        guard item.canControl && !submittingIds.contains(item.id) else { return false }
        switch item.kind {
        case .request(let reqItem):
            if reqItem.isQuestion { return false }
            if let opts = reqItem.request.options, !opts.isEmpty {
                return opts.contains(where: { $0.allow == true })
            }
            return true
        case .script(let scriptItem):
            return (scriptItem.decision.options ?? []).isEmpty
        case .automationRun, .workTask:
            return true
        }
    }

    private func swipeRightLabel(for item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request, .script:
            return L("允许", "Allow")
        case .automationRun(let deviceId, _, let run, _, _, _):
            let isFailed = (run.latestStatus ?? run.status) == "failed" || !(run.latestError ?? run.error ?? "").isEmpty
            if isFailed { return L("标为已处理", "Handled") }
            if works?.hasPendingRunWorkItems(deviceId, run) == true { return L("采纳提案", "Accept") }
            return L("标为已阅", "Mark Read")
        case .workTask(_, let reason, _, _, _):
            return reason == .unconfirmed ? L("收下待办", "Accept") : L("标为完成", "Complete")
        }
    }

    private func triggerSwipeRightAction(_ item: MasterAttentionItem) {
        switch item.kind {
        case .request(let reqItem):
            let ans: RequestAnswer = {
                if let opts = reqItem.request.options, let allowOpt = opts.first(where: { $0.allow == true }) {
                    return RequestAnswer(allow: true, optionId: allowOpt.id, answers: nil)
                }
                return reqItem.request.allowOnce ?? RequestAnswer(allow: true, optionId: nil, answers: nil)
            }()
            submitRequestDecision(item: item, reqItem: reqItem, answer: ans, allowRun: false)
        case .script(let scriptItem):
            submitScriptDecision(item: item, scriptItem: scriptItem, allow: true, selected: nil, label: L("已允许", "Allowed"))
        case .automationRun(let deviceId, _, let run, _, _, _):
            let hasProposals = works?.hasPendingRunWorkItems(deviceId, run) == true
            markAutomationDone(
                item: item,
                deviceId: deviceId,
                run: run,
                acceptLinked: hasProposals,
                dismissLinked: !hasProposals,
                label: hasProposals ? L("已采纳提案", "Accepted") : L("已标为已阅", "Marked read")
            )
        case .workTask(let task, let reason, _, _, _):
            if reason == .unconfirmed {
                mutateWorkTask(item: item, task: task, action: "accept", label: L("已收下到看板", "Accepted to board"))
            } else {
                completeWorkTask(item: item, task: task)
            }
        }
    }

    // MARK: - Actions & Sync

    private func triggerSilentRefresh() {
        Task { await performRefresh() }
    }

    private func performRefresh() async {
        guard !isRefreshing else { return }
        isRefreshing = true
        defer { isRefreshing = false }
        async let scriptsDone: Void = store.refreshScriptDecisions()
        if let works {
            await works.refresh()
        }
        _ = await scriptsDone
    }

    private func submitRequestDecision(
        item: MasterAttentionItem,
        reqItem: LeverStore.PendingAttentionRequestItem,
        answer: RequestAnswer?,
        allowRun: Bool
    ) {
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()
        let summary = allowRun
            ? L("已批准本次运行", "Approved for this run")
            : (answer?.allow == false ? L("已拒绝", "Denied") : L("已确认", "Confirmed"))

        withAnimation(motionAnimation) {
            store.markMasterOptimisticDismissed(item.id)
        }

        Task {
            defer { submittingIds.remove(item.id) }
            do {
                try await store.answerRequest(
                    deviceId: reqItem.deviceId,
                    chatId: reqItem.chatId,
                    isPrivate: reqItem.isPrivate,
                    request: reqItem.request,
                    answer: answer,
                    allowRun: allowRun
                )
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: summary
                )
                store.showBanner(summary)
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(motionAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
                store.scheduleTargetedIndexSync(deviceId: reqItem.deviceId, delayNs: 0)
            }
        }
    }

    private func submitScriptDecision(
        item: MasterAttentionItem,
        scriptItem: LeverStore.PendingScriptDecisionItem,
        allow: Bool,
        selected: String?,
        label: String
    ) {
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()
        withAnimation(motionAnimation) {
            store.markMasterOptimisticDismissed(item.id)
        }
        Task {
            defer { submittingIds.remove(item.id) }
            do {
                try await store.answerScriptDecision(
                    deviceId: scriptItem.deviceId,
                    decisionId: scriptItem.decision.id,
                    allow: allow,
                    selected: selected
                )
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: label
                )
                store.showBanner(label)
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(motionAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
            }
        }
    }

    private func retryAutomationRun(item: MasterAttentionItem, deviceId: String, run: AutomationRun) {
        guard let works else { return }
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()
        withAnimation(motionAnimation) {
            store.markMasterOptimisticDismissed(item.id)
        }
        Task {
            defer { submittingIds.remove(item.id) }
            do {
                try await works.controlAutomationRun(deviceId: deviceId, run: run, action: .retry)
                let label = L("已触发重跑", "Retry started")
                store.recordMasterResolved(
                    id: item.id,
                    domain: .automation,
                    agentName: item.agentName,
                    title: item.title,
                    summary: label
                )
                store.showBanner(label)
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(motionAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
            }
        }
    }

    private func markAutomationDone(
        item: MasterAttentionItem,
        deviceId: String,
        run: AutomationRun,
        acceptLinked: Bool,
        dismissLinked: Bool,
        label: String
    ) {
        guard let works else { return }
        Haptics.light()
        withAnimation(motionAnimation) {
            works.setAutomationRunsDone(
                [(device: deviceId, run: run)],
                done: true,
                acceptLinkedIssues: acceptLinked,
                dismissLinkedIssues: dismissLinked
            )
            store.unsnoozeMasterAutomation(deviceId: deviceId, runId: run.id)
        }
        store.recordMasterResolved(
            id: item.id,
            domain: .automation,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        store.showBanner(label, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(motionAnimation) {
                works.setAutomationRunDone(deviceId, run, done: false)
            }
            store.showBanner(L("已撤销", "Undone"))
        }
    }

    private func mutateWorkTask(item: MasterAttentionItem, task: BoardTask, action: String, label: String) {
        guard let works else { return }
        Haptics.light()
        withAnimation(motionAnimation) {
            works.applyWorkflowWithUndo(task, action: action)
        }
        store.recordMasterResolved(
            id: item.id,
            domain: .works,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
    }

    private func completeWorkTask(item: MasterAttentionItem, task: BoardTask) {
        guard let works else { return }
        Haptics.light()
        let label = L("已完成", "Completed")
        withAnimation(motionAnimation) {
            works.setDone(task, true)
        }
        store.recordMasterResolved(
            id: item.id,
            domain: .works,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        store.showBanner(label, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(motionAnimation) {
                works.setDone(task, false)
            }
            store.showBanner(L("已撤销完成", "Reopened"))
        }
    }

    private func applySnooze(_ targets: [MasterAttentionItem], untilMs: Int64) {
        guard let works else { return }
        let actionable = targets.filter(\.isBatchCleanable)
        guard !actionable.isEmpty else { return }
        Haptics.light()

        var autoEntries: [(device: String, run: AutomationRun)] = []
        var workTasks: [BoardTask] = []
        for item in actionable {
            switch item.kind {
            case .automationRun(let deviceId, _, let run, _, _, _):
                autoEntries.append((device: deviceId, run: run))
            case .workTask(let task, _, _, _, _) where task.canSnooze:
                workTasks.append(task)
            default:
                break
            }
        }
        let count = autoEntries.count + workTasks.count
        guard count > 0 else { return }

        withAnimation(motionAnimation) {
            selectedIds.subtract(actionable.map(\.id))
            if !autoEntries.isEmpty {
                works.batchSetAutomationRunsSnoozedUntil(autoEntries, untilMs: untilMs)
            }
            if !workTasks.isEmpty {
                works.batchWorkflow(workTasks, action: "snooze", snoozedUntil: untilMs)
            }
        }

        let untilDate = Date(timeIntervalSince1970: TimeInterval(untilMs) / 1000.0)
        let whenText = MasterDateFormat.shortDateTime(untilDate)
        let msg = count == 1
            ? L("已延后至 \(whenText)", "Snoozed until \(whenText)")
            : L("已将 \(count) 项延后至 \(whenText)", "Snoozed \(count) items until \(whenText)")
        store.showBanner(msg, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(motionAnimation) {
                if !autoEntries.isEmpty {
                    works.batchSetAutomationRunsSnoozedUntil(autoEntries, untilMs: 0)
                }
                if !workTasks.isEmpty {
                    works.batchWorkflow(workTasks, action: "unsnooze")
                }
            }
            store.showBanner(L("已撤销延后", "Snooze undone"))
        }
    }

    private func rescheduleSnoozedEntry(_ entry: MasterSnoozedItem, untilMs: Int64) {
        guard let works else { return }
        Haptics.light()
        switch entry.source {
        case .automationRun(let deviceId, let run, _):
            works.setAutomationRunSnoozedUntil(deviceId, run, untilMs: untilMs)
            store.unsnoozeMasterAutomation(deviceId: deviceId, runId: run.id)
        case .workTask(let task):
            works.workflow(task, "snooze", snoozedUntil: untilMs)
        }
        let whenText = MasterDateFormat.shortDateTime(Date(timeIntervalSince1970: TimeInterval(untilMs) / 1000.0))
        store.showBanner(L("已调整延后至 \(whenText)", "Rescheduled to \(whenText)"))
    }

    private func unsnoozeEntry(_ entry: MasterSnoozedItem) {
        guard let works else { return }
        Haptics.light()
        withAnimation(motionAnimation) {
            switch entry.source {
            case .automationRun(let deviceId, let run, _):
                works.setAutomationRunSnoozedUntil(deviceId, run, untilMs: 0)
                store.unsnoozeMasterAutomation(deviceId: deviceId, runId: run.id)
            case .workTask(let task):
                works.workflow(task, "unsnooze")
            }
        }
        store.showBanner(L("已唤回至待处理", "Woke back to Pending"))
    }

    private func batchClear(_ targets: [MasterAttentionItem], acceptTriage: Bool) {
        guard let works else { return }
        let actionable = targets.filter(\.isBatchCleanable)
        guard !actionable.isEmpty else { return }
        Haptics.light()

        var autoEntries: [(device: String, run: AutomationRun)] = []
        var triageTasks: [BoardTask] = []
        var doneTasks: [BoardTask] = []
        var otherTasks: [BoardTask] = []

        for item in actionable {
            switch item.kind {
            case .automationRun(let deviceId, _, let run, _, _, _):
                autoEntries.append((device: deviceId, run: run))
            case .workTask(let task, let reason, _, _, _):
                if reason == .unconfirmed {
                    triageTasks.append(task)
                } else if reason == .review || reason == .attention {
                    doneTasks.append(task)
                } else {
                    otherTasks.append(task)
                }
            default:
                break
            }
        }

        let summary = acceptTriage ? L("已批量采纳", "Batch accepted") : L("已批量清理", "Batch cleared")
        withAnimation(motionAnimation) {
            selectedIds.subtract(actionable.map(\.id))
            if !autoEntries.isEmpty {
                works.setAutomationRunsDone(
                    autoEntries,
                    done: true,
                    acceptLinkedIssues: acceptTriage,
                    dismissLinkedIssues: !acceptTriage
                )
            }
            if !triageTasks.isEmpty {
                works.batchWorkflow(triageTasks, action: acceptTriage ? "accept" : "close")
            }
            for task in doneTasks {
                works.setDone(task, true)
            }
            if !otherTasks.isEmpty {
                works.batchWorkflow(otherTasks, action: acceptTriage ? "accept" : "close")
            }
            for item in actionable {
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: summary
                )
            }
        }

        let count = actionable.count
        let msg = acceptTriage
            ? L("已批量采纳 \(count) 项", "Accepted \(count) items")
            : L("已清理 \(count) 项非阻塞待处理", "Cleared \(count) items")
        store.showBanner(msg, actionLabel: L("撤销", "Undo"), duration: 8) {
            withAnimation(motionAnimation) {
                if !autoEntries.isEmpty {
                    works.setAutomationRunsDone(autoEntries, done: false)
                }
                if !triageTasks.isEmpty {
                    works.batchWorkflow(triageTasks, action: acceptTriage ? "unaccept" : "reopen")
                }
                for task in doneTasks {
                    works.setDone(task, false)
                }
                if !otherTasks.isEmpty {
                    works.batchWorkflow(otherTasks, action: acceptTriage ? "unaccept" : "reopen")
                }
            }
            store.showBanner(L("已撤销，恢复 \(count) 项", "Restored \(count) items"))
        }
    }

    // MARK: - Origin Navigation

    private func canOpenOrigin(_ item: MasterAttentionItem) -> Bool {
        switch item.kind {
        case .request(let reqItem):
            return !reqItem.agentId.isEmpty && !reqItem.chatId.isEmpty
        case .script:
            return false
        case .automationRun:
            return true
        case .workTask:
            return true
        }
    }

    private func originLabel(_ item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request:
            return L("原对话", "Origin Chat")
        case .script:
            return L("详情", "Details")
        case .automationRun(_, _, let run, _, _, _):
            return (run.execution != nil && !(run.execution?.chatId ?? "").isEmpty)
                ? L("原对话", "Origin Chat")
                : L("查看详情", "View Run")
        case .workTask(let task, _, _, _, _):
            return (task.execution != nil && !(task.execution?.chatId ?? "").isEmpty)
                ? L("原对话", "Origin Chat")
                : L("查看工作", "Open Task")
        }
    }

    private func openOrigin(_ item: MasterAttentionItem) {
        dismiss()
        switch item.kind {
        case .request(let reqItem):
            if reqItem.isTopicSession && !reqItem.sessionId.isEmpty {
                onOpenTopic(TopicRoute(
                    deviceId: reqItem.deviceId,
                    agentId: reqItem.agentId,
                    chatId: reqItem.chatId,
                    isPrivate: reqItem.isPrivate,
                    topicId: reqItem.sessionId
                ))
            } else {
                onOpenChat(ChatRoute(
                    deviceId: reqItem.deviceId,
                    agentId: reqItem.agentId,
                    chatId: reqItem.chatId,
                    isPrivate: reqItem.isPrivate,
                    initialTopicId: nil
                ))
            }
        case .script:
            break
        case .automationRun(let deviceId, _, let run, let plan, _, _):
            if let exec = run.execution, !exec.chatId.isEmpty {
                if exec.topic == true && !exec.sessionId.isEmpty {
                    onOpenTopic(TopicRoute(
                        deviceId: deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        topicId: exec.sessionId
                    ))
                } else {
                    onOpenChat(ChatRoute(
                        deviceId: deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        initialTopicId: nil
                    ))
                }
            } else if !run.id.isEmpty {
                onOpenAutomationRun(RunRoute(deviceId: deviceId, runId: run.id))
            } else if let plan {
                onOpenAutomationPlan(PlanRoute(deviceId: deviceId, planId: plan.id))
            }
        case .workTask(let task, _, _, _, _):
            if let exec = task.execution, !exec.chatId.isEmpty {
                if exec.topic == true && !exec.sessionId.isEmpty {
                    onOpenTopic(TopicRoute(
                        deviceId: task.deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        topicId: exec.sessionId
                    ))
                } else {
                    onOpenChat(ChatRoute(
                        deviceId: task.deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        initialTopicId: nil
                    ))
                }
            } else {
                onOpenWorkTask(task.deviceId, task.taskId)
            }
        }
    }
}
