import SwiftUI

enum MasterFloatingDeckMode: Equatable {
    case focused
    case expanded
    case minimized
}

/// Scheme M1 Floating Decision Stack docked above Master Chat's composer.
/// Supports:
/// - Focused compact card deck with peeking next-card strip (tap to expand flat in place)
/// - In-place flattened expansion with domain filter pills (no second tap to expand cards)
/// - Keyboard-aware auto-collapse into a single-line Liquid Glass pill above the keyboard
/// - Optimistic zero-jitter dismissal across Blockers, Automations, and Works
struct MasterFloatingDeckView: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    let snapshot: MasterAttentionSnapshot
    let isKeyboardActive: Bool
    let showDeviceBadge: Bool
    @Binding var deckMode: MasterFloatingDeckMode
    let onAskMaster: (MessageQuote) -> Void
    let onOpenOriginChat: (ChatRoute) -> Void
    let onOpenOriginTopic: (TopicRoute) -> Void
    var onOpenAutomationPlan: ((PlanRoute) -> Void)? = nil
    let onDismissKeyboard: () -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var filter: MasterAttentionFilter = .all
    @State private var activeIndex: Int = 0
    @State private var submittingIds: Set<String> = []
    @State private var errorById: [String: String] = [:]
    @State private var armedDangerKey: String? = nil
    @State private var selectedIds: Set<String> = []
    @State private var expandedRowId: String? = nil
    @State private var snoozeTaskTarget: (item: MasterAttentionItem, task: BoardTask)? = nil
    @State private var duplicateTaskTarget: (item: MasterAttentionItem, task: BoardTask)? = nil
    @State private var cancelTaskTarget: (item: MasterAttentionItem, task: BoardTask)? = nil

    private var filteredItems: [MasterAttentionItem] {
        let list = snapshot.filtered(by: filter)
        if list.isEmpty && filter != .all {
            return snapshot.pending
        }
        return list
    }

    private var filteredBlockers: [MasterAttentionItem] {
        filteredItems.filter(\.isBlocker)
    }

    private var filteredAsyncItems: [MasterAttentionItem] {
        filteredItems.filter { !$0.isBlocker }
    }

    private var filteredCleanableAsync: [MasterAttentionItem] {
        filteredAsyncItems.filter(\.isBatchCleanable)
    }

    private var filteredReportOrFailed: [MasterAttentionItem] {
        filteredCleanableAsync.filter(\.isReportOrFailedAutomation)
    }

    private var selectedAsyncItems: [MasterAttentionItem] {
        filteredCleanableAsync.filter { selectedIds.contains($0.id) }
    }

    private var selectedHasTriageWork: Bool {
        selectedAsyncItems.contains { item in
            if case .workTask(_, let reason, _, _, _) = item.kind {
                return reason == .unconfirmed
            }
            return false
        }
    }

    private var allVisibleAsyncSelected: Bool {
        !filteredCleanableAsync.isEmpty && selectedAsyncItems.count == filteredCleanableAsync.count
    }

    private var safeIndex: Int {
        guard !filteredItems.isEmpty else { return 0 }
        return min(max(activeIndex, 0), filteredItems.count - 1)
    }

    private var activeItem: MasterAttentionItem? {
        guard !filteredItems.isEmpty else { return nil }
        return filteredItems[safeIndex]
    }

    private var nextItem: MasterAttentionItem? {
        guard filteredItems.count > 1 else { return nil }
        return filteredItems[(safeIndex + 1) % filteredItems.count]
    }

    private var effectiveMode: MasterFloatingDeckMode {
        if snapshot.pending.isEmpty { return .minimized }
        if isKeyboardActive { return .minimized }
        return deckMode
    }

    private var deckAnimation: Animation {
        reduceMotion
            ? .easeOut(duration: 0.16)
            : .spring(response: 0.30, dampingFraction: 0.86)
    }

    var body: some View {
        Group {
            if snapshot.pending.isEmpty {
                EmptyView()
            } else {
                switch effectiveMode {
                case .minimized:
                    minimizedPillView
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                case .focused:
                    focusedStackView
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                case .expanded:
                    expandedFlatView
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                }
            }
        }
        .padding(.horizontal, 12)
        .animation(deckAnimation, value: effectiveMode)
        .animation(deckAnimation, value: snapshot.pending.map(\.id))
        .onChange(of: snapshot.pending.map(\.id)) { _, newIds in
            let activeSet = Set(newIds)
            selectedIds = selectedIds.intersection(activeSet)
            if let exp = expandedRowId, !activeSet.contains(exp) {
                expandedRowId = nil
            }
            if newIds.isEmpty {
                filter = .all
                activeIndex = 0
                if deckMode == .expanded {
                    deckMode = .focused
                }
            } else {
                if snapshot.filtered(by: filter).isEmpty {
                    filter = .all
                }
                if activeIndex >= filteredItems.count {
                    activeIndex = max(0, filteredItems.count - 1)
                }
            }
        }
        .sheet(isPresented: Binding(
            get: { snoozeTaskTarget != nil },
            set: { if !$0 { snoozeTaskTarget = nil } }
        )) {
            if let target = snoozeTaskTarget {
                TaskSnoozeSheet(
                    title: L("延后决定", "Defer Work Item"),
                    currentSnoozedUntil: target.task.taskSnoozedUntil,
                    onSnooze: { untilMs in
                        mutateWorkTask(
                            item: target.item,
                            task: target.task,
                            action: "snooze",
                            snoozedUntil: untilMs,
                            label: L("已延后至 \(TaskSnoozePreset.formatSnoozeLabel(untilMs: untilMs))", "Deferred until \(TaskSnoozePreset.formatSnoozeLabel(untilMs: untilMs))")
                        )
                    },
                    onUnsnooze: nil
                )
            }
        }
        .sheet(isPresented: Binding(
            get: { duplicateTaskTarget != nil },
            set: { if !$0 { duplicateTaskTarget = nil } }
        )) {
            if let target = duplicateTaskTarget, let works {
                TaskDuplicateSheet(works: works, task: target.task) { dupOfId in
                    works.markTaskDuplicate(target.task, of: dupOfId)
                    store.recordMasterResolved(
                        id: target.item.id,
                        domain: .works,
                        agentName: target.item.agentName,
                        title: target.item.title,
                        summary: L("已标重复", "Marked duplicate")
                    )
                }
            }
        }
        .sheet(isPresented: Binding(
            get: { cancelTaskTarget != nil },
            set: { if !$0 { cancelTaskTarget = nil } }
        )) {
            if let target = cancelTaskTarget, let works {
                TaskCancelSheet(taskTitle: target.task.title) { reason in
                    works.cancelTask(target.task, reason: reason)
                    store.recordMasterResolved(
                        id: target.item.id,
                        domain: .works,
                        agentName: target.item.agentName,
                        title: target.item.title,
                        summary: L("已取消留痕", "Cancelled")
                    )
                }
            }
        }
    }

    // MARK: - 1. Minimized / Keyboard-Active Floating Pill

    @ViewBuilder
    private var minimizedPillView: some View {
        let leadTitle = activeItem?.title ?? L("查看待处理事项", "Review pending items")
        Button {
            Haptics.light()
            if isKeyboardActive {
                onDismissKeyboard()
            }
            withAnimation(deckAnimation) {
                deckMode = .focused
            }
        } label: {
            HStack(spacing: 7) {
                if snapshot.hasBlockers {
                    Circle()
                        .fill(LeverTheme.approvalAmberDot)
                        .frame(width: 6.5, height: 6.5)
                }
                Text(L("待处理 \(snapshot.totalCount)", "Pending \(snapshot.totalCount)"))
                    .font(.system(size: 12, weight: .semibold).monospacedDigit())
                    .foregroundStyle(snapshot.hasBlockers ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                    .fixedSize()

                Text("·")
                    .foregroundStyle(LeverTheme.inkTertiary)

                Text(leadTitle)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)

                Image(systemName: "chevron.up")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 13)
            .frame(height: 34)
            .frame(maxWidth: .infinity, alignment: .center)
            .modifier(DeckCapsuleGlassModifier(highlightAmber: snapshot.hasBlockers))
        }
        .buttonStyle(.plain)
        .frame(maxWidth: 340)
        .frame(maxWidth: .infinity, alignment: .center)
    }

    // MARK: - 2. Compact Focused Stack

    private var focusedStackView: some View {
        VStack(spacing: 6) {
            // Top floating control rail
            HStack(spacing: 6) {
                Button {
                    Haptics.light()
                    withAnimation(deckAnimation) {
                        deckMode = .expanded
                    }
                } label: {
                    HStack(spacing: 5) {
                        if snapshot.hasBlockers {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                        }
                        Text(railStatusLabel)
                            .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(snapshot.hasBlockers ? LeverTheme.approvalAmber : LeverTheme.inkPrimary)
                    }
                    .padding(.horizontal, 10)
                    .frame(height: 27)
                    .modifier(DeckCapsuleGlassModifier(highlightAmber: snapshot.hasBlockers))
                }
                .buttonStyle(.plain)

                if snapshot.cleanableAsyncCount >= 2 {
                    Button {
                        batchClear(snapshot.cleanableAsyncItems, acceptTriage: false)
                    } label: {
                        Text(L("清非阻塞 \(snapshot.cleanableAsyncCount)", "Clear \(snapshot.cleanableAsyncCount)"))
                            .font(.system(size: 11, weight: .medium).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 9)
                            .frame(height: 27)
                            .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
                    }
                    .buttonStyle(.plain)
                }

                Spacer(minLength: 4)

                LiquidGlassGroup(spacing: 5) {
                    HStack(spacing: 5) {
                        if filteredItems.count > 1 {
                            deckRailIconButton(systemImage: "chevron.left", label: L("上一项", "Previous")) {
                                Haptics.light()
                                withAnimation(deckAnimation) {
                                    activeIndex = (safeIndex - 1 + filteredItems.count) % filteredItems.count
                                }
                            }

                            Text("\(safeIndex + 1)/\(filteredItems.count)")
                                .font(.system(size: 11, weight: .medium).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .padding(.horizontal, 8)
                                .frame(height: 27)
                                .modifier(DeckCapsuleGlassModifier(highlightAmber: false))

                            deckRailIconButton(systemImage: "chevron.right", label: L("下一项", "Next")) {
                                Haptics.light()
                                withAnimation(deckAnimation) {
                                    activeIndex = (safeIndex + 1) % filteredItems.count
                                }
                            }
                        }

                        if snapshot.totalCount > 1 {
                            Button {
                                Haptics.light()
                                withAnimation(deckAnimation) {
                                    deckMode = .expanded
                                }
                            } label: {
                                HStack(spacing: 4) {
                                    Image(systemName: "square.stack.3d.up")
                                        .font(.system(size: 10.5, weight: .semibold))
                                    Text(L("展开", "Expand"))
                                        .font(.system(size: 11.5, weight: .medium))
                                }
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 9)
                                .frame(height: 27)
                                .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
                            }
                            .buttonStyle(.plain)
                        }

                        deckRailIconButton(systemImage: "chevron.down", label: L("收起叠卡", "Minimize stack")) {
                            Haptics.light()
                            withAnimation(deckAnimation) {
                                deckMode = .minimized
                            }
                        }
                    }
                }
            }

            // Card stack scene (optional 2nd edge + exposed peeking 1st edge + front solid card)
            ZStack(alignment: .top) {
                if filteredItems.count >= 3 {
                    RoundedRectangle(cornerRadius: 16, style: .continuous)
                        .fill(LeverTheme.surfaceElevated)
                        .overlay(
                            RoundedRectangle(cornerRadius: 16, style: .continuous)
                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                        )
                        .frame(height: 44)
                        .padding(.horizontal, 16)
                        .onTapGesture {
                            Haptics.light()
                            withAnimation(deckAnimation) {
                                deckMode = .expanded
                            }
                        }
                }

                if let next = nextItem {
                    Button {
                        Haptics.light()
                        withAnimation(deckAnimation) {
                            deckMode = .expanded
                        }
                    } label: {
                        HStack(spacing: 6) {
                            itemAvatar(next, size: 17)
                            Text(next.title)
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                            Spacer(minLength: 4)
                            HStack(spacing: 3) {
                                Text(filteredItems.count > 2
                                    ? L("还有 \(filteredItems.count - 1) 项", "+\(filteredItems.count - 1) more")
                                    : L("下一项", "Next"))
                                    .font(.system(size: 11, weight: .medium).monospacedDigit())
                                Image(systemName: "chevron.up")
                                    .font(.system(size: 9.5, weight: .semibold))
                            }
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .fixedSize()
                        }
                        .padding(.horizontal, 12)
                        .padding(.top, 7)
                        .padding(.bottom, 18)
                        .frame(maxWidth: .infinity)
                        .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
                        .overlay(
                            RoundedRectangle(cornerRadius: 16, style: .continuous)
                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                        )
                    }
                    .buttonStyle(.plain)
                    .padding(.horizontal, 8)
                    .padding(.top, filteredItems.count >= 3 ? 7 : 0)
                }

                if let active = activeItem {
                    attentionCard(active, compact: true)
                        .id(active.id)
                        .padding(.top, filteredItems.count >= 3 ? 38 : (filteredItems.count == 2 ? 31 : 0))
                        .transition(.asymmetric(
                            insertion: .opacity.combined(with: .scale(scale: 0.98)),
                            removal: .opacity.combined(with: .scale(scale: 0.95))
                        ))
                }
            }
        }
    }

    // MARK: - 3. In-Place Scheme A Compact Batch Triage View

    private var expandedFlatView: some View {
        let maxListHeight = min(UIScreen.main.bounds.height * 0.56, 470)
        return VStack(spacing: 8) {
            // Top bar: domain filter pills + batch actions + fold
            HStack(spacing: 6) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 4) {
                        filterChip(.all, count: snapshot.totalCount)
                        if snapshot.blockerCount > 0 {
                            filterChip(.blocker, count: snapshot.blockerCount)
                        }
                        if snapshot.automationCount > 0 {
                            filterChip(.automation, count: snapshot.automationCount)
                        }
                        if snapshot.worksCount > 0 {
                            filterChip(.works, count: snapshot.worksCount)
                        }
                    }
                    .padding(3)
                }
                .background(LeverTheme.surface, in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                )

                LiquidGlassGroup(spacing: 5) {
                    HStack(spacing: 5) {
                        if !filteredCleanableAsync.isEmpty {
                            Button {
                                Haptics.light()
                                withAnimation(deckAnimation) {
                                    if allVisibleAsyncSelected {
                                        selectedIds.removeAll()
                                    } else {
                                        selectedIds = Set(filteredCleanableAsync.map(\.id))
                                    }
                                }
                            } label: {
                                Text(allVisibleAsyncSelected ? L("取消", "None") : L("全选", "All"))
                                    .font(.system(size: 11.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 9)
                                    .frame(height: 31)
                                    .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
                            }
                            .buttonStyle(.plain)

                            Button {
                                batchClear(filteredCleanableAsync, acceptTriage: false)
                            } label: {
                                Text(L("清空 \(filteredCleanableAsync.count)", "Clear \(filteredCleanableAsync.count)"))
                                    .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .padding(.horizontal, 10)
                                    .frame(height: 31)
                                    .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
                            }
                            .buttonStyle(.plain)
                        }

                        Button {
                            Haptics.light()
                            withAnimation(deckAnimation) {
                                selectedIds.removeAll()
                                expandedRowId = nil
                                deckMode = .focused
                            }
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: "chevron.down")
                                    .font(.system(size: 10.5, weight: .semibold))
                                Text(L("叠回", "Fold"))
                                    .font(.system(size: 12, weight: .semibold))
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .frame(height: 31)
                            .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
                        }
                        .buttonStyle(.plain)
                    }
                }
            }

            // Partitioned triage list: Protected Blockers (actionable) + Compact Async Rows (selectable)
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 8) {
                    if !filteredBlockers.isEmpty {
                        HStack(spacing: 6) {
                            Circle()
                                .fill(LeverTheme.approvalAmberDot)
                                .frame(width: 6, height: 6)
                            Text(L("必须你拍板（\(filteredBlockers.count)）", "Needs decision (\(filteredBlockers.count))"))
                                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.approvalAmber)
                            Spacer(minLength: 4)
                            Text(L("保护项 · 不参与盲清", "Protected"))
                                .font(.system(size: 10.5))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .padding(.horizontal, 4)

                        ForEach(filteredBlockers) { item in
                            attentionCard(item, compact: false)
                                .transition(.asymmetric(
                                    insertion: .opacity.combined(with: .move(edge: .top)),
                                    removal: .opacity.combined(with: .scale(scale: 0.96))
                                ))
                        }
                    }

                    if !filteredAsyncItems.isEmpty {
                        HStack(spacing: 6) {
                            Text(L("异步确认与汇报（\(filteredAsyncItems.count)）", "Async updates (\(filteredAsyncItems.count))"))
                                .font(.system(size: 11.5, weight: .semibold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer(minLength: 4)
                            if !filteredReportOrFailed.isEmpty && filteredReportOrFailed.count < filteredCleanableAsync.count {
                                Button {
                                    batchClear(filteredReportOrFailed, acceptTriage: false)
                                } label: {
                                    Text(L("仅清汇报/异常 (\(filteredReportOrFailed.count))", "Clear reports (\(filteredReportOrFailed.count))"))
                                        .font(.system(size: 11, weight: .medium).monospacedDigit())
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.horizontal, 4)
                        .padding(.top, filteredBlockers.isEmpty ? 0 : 4)

                        ForEach(filteredAsyncItems) { item in
                            compactAsyncRow(item)
                                .transition(.asymmetric(
                                    insertion: .opacity.combined(with: .move(edge: .top)),
                                    removal: .opacity.combined(with: .scale(scale: 0.96))
                                ))
                        }
                    }
                }
                .padding(.vertical, 2)
            }
            .scrollIndicators(.hidden)
            .frame(maxHeight: maxListHeight)

            // Floating multi-select bulk bar
            if !selectedAsyncItems.isEmpty {
                HStack(spacing: 8) {
                    Text(L("已选 \(selectedAsyncItems.count) 项", "\(selectedAsyncItems.count) selected"))
                        .font(.system(size: 12, weight: .semibold).monospacedDigit())
                        .foregroundStyle(LeverTheme.userBubbleInk)

                    Spacer(minLength: 4)

                    if selectedHasTriageWork {
                        bulkBarButton(title: L("纳入待办", "Accept")) {
                            batchClear(selectedAsyncItems, acceptTriage: true)
                        }
                    }
                    bulkBarButton(title: L("标为已处理", "Done")) {
                        batchClear(selectedAsyncItems, acceptTriage: false)
                    }
                    bulkBarButton(title: L("延后", "Snooze")) {
                        batchSnooze(selectedAsyncItems)
                    }
                    Button {
                        Haptics.light()
                        withAnimation(deckAnimation) {
                            selectedIds.removeAll()
                        }
                    } label: {
                        Image(systemName: "xmark")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.userBubbleInk.opacity(0.85))
                            .frame(width: 24, height: 24)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 8)
                .background(LeverTheme.userBubbleBg, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
    }

    @ViewBuilder
    private func bulkBarButton(title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(LeverTheme.userBubbleInk)
                .padding(.horizontal, 9)
                .frame(height: 26)
                .background(LeverTheme.userBubbleInk.opacity(0.16), in: Capsule())
        }
        .buttonStyle(.plain)
    }

    @ViewBuilder
    private func compactAsyncRow(_ item: MasterAttentionItem) -> some View {
        let isSelected = selectedIds.contains(item.id)
        let isExpanded = expandedRowId == item.id
        let canSelect = item.isBatchCleanable

        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Button {
                    guard canSelect else { return }
                    Haptics.light()
                    withAnimation(deckAnimation) {
                        if isSelected {
                            selectedIds.remove(item.id)
                        } else {
                            selectedIds.insert(item.id)
                        }
                    }
                } label: {
                    ZStack {
                        RoundedRectangle(cornerRadius: 5, style: .continuous)
                            .fill(isSelected ? LeverTheme.userBubbleBg : Color.clear)
                            .frame(width: 18, height: 18)
                        RoundedRectangle(cornerRadius: 5, style: .continuous)
                            .strokeBorder(
                                isSelected ? LeverTheme.userBubbleBg : LeverTheme.hairlineStrong,
                                lineWidth: 1.25
                            )
                            .frame(width: 18, height: 18)
                        if isSelected {
                            Image(systemName: "checkmark")
                                .font(.system(size: 10, weight: .bold))
                                .foregroundStyle(LeverTheme.userBubbleInk)
                        }
                    }
                    .opacity(canSelect ? 1 : 0.35)
                }
                .buttonStyle(.plain)
                .disabled(!canSelect)

                Button {
                    Haptics.light()
                    withAnimation(deckAnimation) {
                        expandedRowId = isExpanded ? nil : item.id
                    }
                } label: {
                    HStack(spacing: 8) {
                        itemAvatar(item, size: 19)

                        VStack(alignment: .leading, spacing: 2) {
                            HStack(spacing: 5) {
                                badgePill(item.badge, tone: item.badgeTone, showDot: false)
                                Text(item.title)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                            }
                            HStack(spacing: 4) {
                                Text(item.agentName)
                                    .lineLimit(1)
                                if !item.timeText.isEmpty {
                                    Text("·")
                                    Text(item.timeText)
                                        .monospacedDigit()
                                }
                            }
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                .buttonStyle(.plain)

                if item.canQuickActRow {
                    if item.isPendingDecisionAutomation || item.isFailedAutomation {
                        Button {
                            quickDismissRow(item)
                        } label: {
                            Text(L("忽略", "Dismiss"))
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 9)
                                .frame(height: 25)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                        .buttonStyle(.plain)
                    } else {
                        Button {
                            quickHandleRow(item)
                        } label: {
                            Text(quickRowActionLabel(item))
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .padding(.horizontal, 9)
                                .frame(height: 25)
                                .background(LeverTheme.surfaceInset, in: Capsule())
                        }
                        .buttonStyle(.plain)

                        if rowSupportsSeparateDismiss(item) {
                            Button {
                                quickDismissRow(item)
                            } label: {
                                Image(systemName: "xmark")
                                    .font(.system(size: 10, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .frame(width: 24, height: 24)
                                    .background(LeverTheme.surfaceInset.opacity(0.75), in: Circle())
                            }
                            .buttonStyle(.plain)
                            .accessibilityLabel(L("忽略", "Dismiss"))
                        }
                    }
                }

                Image(systemName: isExpanded ? "chevron.down" : "chevron.right")
                    .font(.system(size: 10, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 9)

            if isExpanded {
                Divider()
                    .overlay(LeverTheme.hairline)
                attentionCard(item, compact: false)
                    .padding(6)
            }
        }
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(isSelected ? LeverTheme.inkPrimary.opacity(0.45) : LeverTheme.hairlineStrong, lineWidth: isSelected ? 1 : 0.75)
        )
    }

    private func quickRowActionLabel(_ item: MasterAttentionItem) -> String {
        switch item.kind {
        case .automationRun(_, _, let run, _, _, _):
            let effStatus = (run.replyCount ?? 0) > 0 ? (run.latestStatus ?? run.status) : run.status
            return effStatus == "failed" ? L("忽略", "Dismiss") : L("已阅", "Done")
        case .workTask(_, let reason, _, _, _):
            if reason == .unconfirmed { return L("纳入", "Accept") }
            if reason == .review { return L("完成", "Complete") }
            return L("打开", "Open")
        default:
            return L("处理", "Act")
        }
    }

    private func rowSupportsSeparateDismiss(_ item: MasterAttentionItem) -> Bool {
        switch item.kind {
        case .workTask:
            return true
        case .automationRun(_, _, let run, _, _, _):
            return !(run.workItemIds ?? []).isEmpty
        default:
            return false
        }
    }

    private func quickDismissRow(_ item: MasterAttentionItem) {
        guard let works else { return }
        Haptics.light()
        let label = L("已忽略", "Dismissed")
        switch item.kind {
        case .automationRun(let deviceId, _, let run, _, _, _):
            let runs = item.allAutomationRuns(primary: run)
            let entries = runs.map { (device: deviceId, run: $0) }
            let hasLinked = runs.contains { !($0.workItemIds ?? []).isEmpty }
            withAnimation(deckAnimation) {
                selectedIds.remove(item.id)
                works.setAutomationRunsDone(
                    entries,
                    done: true,
                    acceptLinkedIssues: false,
                    dismissLinkedIssues: hasLinked
                )
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: label
                )
            }
            store.showBanner(L("已忽略此项", "Dismissed item"), actionLabel: L("撤销", "Undo"), duration: 8) {
                withAnimation(deckAnimation) {
                    works.setAutomationRunsDone(entries, done: false)
                }
                store.showBanner(L("已撤销，恢复此项", "Restored item"))
            }
        case .workTask(let task, let reason, _, _, _):
            withAnimation(deckAnimation) {
                selectedIds.remove(item.id)
                if reason == .unconfirmed {
                    works.workflow(task, "close")
                } else {
                    works.setDone(task, true)
                }
                store.recordMasterResolved(
                    id: item.id,
                    domain: item.domain,
                    agentName: item.agentName,
                    title: item.title,
                    summary: label
                )
            }
            if reason != .unconfirmed {
                store.showBanner(L("已忽略此项", "Dismissed item"), actionLabel: L("撤销", "Undo"), duration: 8) {
                    withAnimation(deckAnimation) {
                        works.setDone(task, false)
                    }
                    store.showBanner(L("已撤销，恢复此项", "Restored item"))
                }
            }
        default:
            break
        }
    }

    private func quickHandleRow(_ item: MasterAttentionItem) {
        switch item.kind {
        case .automationRun(let deviceId, _, let run, _, _, _):
            markAutomationDone(item: item, deviceId: deviceId, run: run, label: L("已标为已处理", "Marked handled"))
        case .workTask(let task, let reason, _, _, _):
            if reason == .unconfirmed {
                mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入待办", "Accepted"))
            } else if reason == .review {
                completeWorkTask(item: item, task: task)
            } else {
                openOrigin(item)
            }
        default:
            break
        }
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
                } else if reason == .review {
                    doneTasks.append(task)
                } else {
                    otherTasks.append(task)
                }
            default:
                break
            }
        }

        let idsToClear = Set(actionable.map(\.id))
        let receiptSummary = acceptTriage ? L("已批量纳入待办", "Batch accepted") : L("已批量标为已处理", "Batch handled")
        withAnimation(deckAnimation) {
            selectedIds.subtract(idsToClear)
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
            if !doneTasks.isEmpty {
                for task in doneTasks {
                    works.setDone(task, true)
                }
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
                    summary: receiptSummary
                )
            }
        }

        let count = actionable.count
        let bannerText = acceptTriage
            ? L("已批量纳入 \(count) 项到待办", "Accepted \(count) items")
            : L("已批量处理 \(count) 项", "Cleared \(count) items")
        store.showBanner(bannerText, actionLabel: L("撤销", "Undo"), duration: 8) {
            withAnimation(deckAnimation) {
                if !autoEntries.isEmpty {
                    works.setAutomationRunsDone(autoEntries, done: false)
                }
                if !triageTasks.isEmpty {
                    works.batchWorkflow(triageTasks, action: acceptTriage ? "unaccept" : "reopen")
                }
                if !doneTasks.isEmpty {
                    for task in doneTasks {
                        works.setDone(task, false)
                    }
                }
                if !otherTasks.isEmpty {
                    works.batchWorkflow(otherTasks, action: acceptTriage ? "unaccept" : "reopen")
                }
            }
            store.showBanner(L("已撤销，恢复 \(count) 项", "Restored \(count) items"))
        }
    }

    private func batchSnooze(_ targets: [MasterAttentionItem]) {
        guard let works else { return }
        let actionable = targets.filter(\.isBatchCleanable)
        guard !actionable.isEmpty else { return }
        Haptics.light()

        let untilDate = MasterDateFormat.tomorrowMorning()
        let untilMs = Int64(untilDate.timeIntervalSince1970 * 1000)
        var snoozedAutos: [(device: String, run: AutomationRun)] = []
        var snoozedTasks: [BoardTask] = []

        for item in actionable {
            switch item.kind {
            case .automationRun(let deviceId, _, let run, _, _, _):
                snoozedAutos.append((device: deviceId, run: run))
            case .workTask(let task, _, _, _, _) where task.canSnooze:
                snoozedTasks.append(task)
            default:
                break
            }
        }
        let count = snoozedAutos.count + snoozedTasks.count
        guard count > 0 else { return }

        let idsToClear = Set(actionable.map(\.id))
        withAnimation(deckAnimation) {
            selectedIds.subtract(idsToClear)
            if !snoozedAutos.isEmpty {
                works.batchSetAutomationRunsSnoozedUntil(snoozedAutos, untilMs: untilMs)
            }
            if !snoozedTasks.isEmpty {
                works.batchWorkflow(snoozedTasks, action: "snooze", snoozedUntil: untilMs)
            }
        }

        store.showBanner(
            L("已将 \(count) 项延后至明早 09:00", "Snoozed \(count) items until tomorrow 09:00"),
            actionLabel: L("撤销", "Undo"),
            duration: 8
        ) {
            withAnimation(deckAnimation) {
                if !snoozedAutos.isEmpty {
                    works.batchSetAutomationRunsSnoozedUntil(snoozedAutos, untilMs: 0)
                }
                if !snoozedTasks.isEmpty {
                    works.batchWorkflow(snoozedTasks, action: "unsnooze")
                }
            }
            store.showBanner(L("已撤销延后，恢复 \(count) 项", "Restored \(count) items"))
        }
    }

    @ViewBuilder
    private func filterChip(_ candidate: MasterAttentionFilter, count: Int) -> some View {
        let isSelected = filter == candidate
        Button {
            Haptics.light()
            withAnimation(deckAnimation) {
                filter = candidate
                activeIndex = 0
            }
        } label: {
            Text("\(candidate.label) \(count)")
                .font(.system(size: 11.5, weight: isSelected ? .semibold : .medium).monospacedDigit())
                .foregroundStyle(isSelected ? LeverTheme.userBubbleInk : LeverTheme.inkSecondary)
                .padding(.horizontal, 10)
                .frame(height: 25)
                .background(
                    isSelected ? LeverTheme.userBubbleBg : Color.clear,
                    in: Capsule()
                )
        }
        .buttonStyle(.plain)
    }

    // MARK: - Unified Decision Card

    @ViewBuilder
    private func attentionCard(_ item: MasterAttentionItem, compact: Bool) -> some View {
        let isSubmitting = submittingIds.contains(item.id)
        let cardBorderColor = item.isBlocker
            ? LeverTheme.approvalAmber.opacity(0.38)
            : LeverTheme.hairlineStrong

        VStack(alignment: .leading, spacing: 8) {
            // Card Meta Header
            HStack(spacing: 6) {
                itemAvatar(item, size: 19)

                Text(item.agentName)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                badgePill(item.badge, tone: item.badgeTone, showDot: item.isBlocker)

                if showDeviceBadge && !item.deviceName.isEmpty {
                    Text(item.deviceName)
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .lineLimit(1)
                        .padding(.horizontal, 6)
                        .padding(.vertical, 2)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                }

                Spacer(minLength: 4)

                if !item.timeText.isEmpty {
                    Text(item.timeText)
                        .font(.system(size: 11).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }

            // Offline / Read-only degradation hint
            if !item.isOnline || !item.canControl {
                HStack(spacing: 6) {
                    Image(systemName: item.isOnline ? "lock" : "wifi.slash")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(!item.isOnline
                        ? L("设备离线 · 当前仅只读查看", "Host offline · read-only")
                        : L("只读权限 · 请在桌面端操作", "Read-only · respond on Desktop"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .padding(.horizontal, 9)
                .padding(.vertical, 6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            // Body & Direct Actions by Kind
            switch item.kind {
            case .request(let reqItem):
                requestCardBody(item: item, reqItem: reqItem, disabled: !item.canControl || isSubmitting)
            case .script(let scriptItem):
                scriptCardBody(item: item, scriptItem: scriptItem, disabled: !item.canControl || isSubmitting)
            case .automationRun(let deviceId, _, let run, let plan, _, _):
                automationCardBody(item: item, deviceId: deviceId, run: run, plan: plan, disabled: !item.canControl || isSubmitting)
            case .workTask(let task, let reason, _, _, _):
                workTaskCardBody(item: item, task: task, reason: reason, disabled: !item.canControl || isSubmitting)
            }

            if let err = errorById[item.id], !err.isEmpty {
                Text(err)
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.unreadRed)
                    .lineLimit(2)
            }

            // Footer utility actions: Ask Master + Origin
            HStack(spacing: 6) {
                Spacer(minLength: 0)

                Button {
                    Haptics.light()
                    let quote = MessageQuote(
                        runId: item.id,
                        role: "assistant",
                        author: item.quoteAuthor,
                        text: item.quoteText
                    )
                    withAnimation(deckAnimation) {
                        deckMode = .focused
                    }
                    onAskMaster(quote)
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: "sparkles")
                            .font(.system(size: 10.5, weight: .semibold))
                        Text(L("问 Master", "Ask Master"))
                            .font(.system(size: 11.5, weight: .medium))
                    }
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 9)
                    .frame(height: 26)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }
                .buttonStyle(.plain)

                if hasOriginDestination(item) {
                    Button {
                        Haptics.light()
                        openOrigin(item)
                    } label: {
                        HStack(spacing: 3) {
                            Text(originButtonTitle(item))
                            Image(systemName: "arrow.up.right")
                                .font(.system(size: 9.5, weight: .semibold))
                        }
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 8)
                        .frame(height: 26)
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 11)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 16, style: .continuous)
                .strokeBorder(cardBorderColor, lineWidth: 0.75)
        )
        .shadow(color: Color.black.opacity(compact ? 0.10 : 0.06), radius: compact ? 14 : 8, x: 0, y: compact ? 6 : 3)
    }

    // MARK: - Kind Bodies

    @ViewBuilder
    private func requestCardBody(
        item: MasterAttentionItem,
        reqItem: LeverStore.PendingAttentionRequestItem,
        disabled: Bool
    ) -> some View {
        RequestActionCard(
            uploadStore: store, uploadDevice: reqItem.deviceId,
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
    }

    @ViewBuilder
    private func scriptCardBody(
        item: MasterAttentionItem,
        scriptItem: LeverStore.PendingScriptDecisionItem,
        disabled: Bool
    ) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            Text(item.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)

            if !item.subtitle.isEmpty {
                Text(item.subtitle)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(3)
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
                                label: opt.label
                            )
                        } label: {
                            HStack(spacing: 8) {
                                VStack(alignment: .leading, spacing: 2) {
                                    Text(isArmed ? L("再次点击确认：\(opt.label)", "Tap again: \(opt.label)") : opt.label)
                                        .font(.system(size: 12.5, weight: .semibold))
                                        .foregroundStyle(isDanger ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                                    if let desc = opt.description, !desc.isEmpty {
                                        Text(desc)
                                            .font(.system(size: 11))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .lineLimit(2)
                                    }
                                }
                                Spacer(minLength: 4)
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 10.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 8)
                            .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 10, style: .continuous)
                                    .strokeBorder(isArmed ? LeverTheme.unreadRed : LeverTheme.hairline, lineWidth: 0.75)
                            )
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                }
                HStack(spacing: 8) {
                    deckGhostButton(title: L("忽略", "Dismiss"), disabled: disabled) {
                        withdrawScriptDecision(item: item, scriptItem: scriptItem)
                    }
                }
            } else {
                HStack(spacing: 8) {
                    deckPrimaryButton(title: L("批准继续", "Approve"), systemImage: "checkmark", disabled: disabled) {
                        submitScriptDecision(item: item, scriptItem: scriptItem, allow: true, selected: nil, label: L("已批准", "Approved"))
                    }
                    deckSecondaryButton(title: L("拒绝", "Deny"), disabled: disabled) {
                        submitScriptDecision(item: item, scriptItem: scriptItem, allow: false, selected: nil, label: L("已拒绝", "Denied"))
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func automationCardBody(
        item: MasterAttentionItem,
        deviceId: String,
        run: AutomationRun,
        plan: Automation?,
        disabled: Bool
    ) -> some View {
        let isFailed = run.status == "failed"
        VStack(alignment: .leading, spacing: 7) {
            Text(item.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)

            if !item.subtitle.isEmpty {
                Text(item.subtitle)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(3)
            }

            HStack(spacing: 8) {
                if isFailed {
                    deckPrimaryButton(title: L("立即重跑", "Retry"), systemImage: "arrow.clockwise", disabled: disabled) {
                        retryAutomationRun(item: item, deviceId: deviceId, run: run)
                    }
                    deckSecondaryButton(title: L("忽略", "Dismiss"), disabled: disabled) {
                        markAutomationDone(item: item, deviceId: deviceId, run: run, label: L("已忽略", "Dismissed"))
                    }
                } else {
                    deckPrimaryButton(title: L("确认已读", "Mark Done"), systemImage: "checkmark", disabled: disabled) {
                        markAutomationDone(item: item, deviceId: deviceId, run: run, label: L("已确认", "Marked done"))
                    }
                }

                deckGhostButton(title: L("延后", "Snooze"), disabled: disabled) {
                    Haptics.light()
                    let until = MasterDateFormat.tomorrowMorning()
                    let untilMs = Int64(until.timeIntervalSince1970 * 1000)
                    withAnimation(deckAnimation) {
                        if let works {
                            works.setAutomationRunSnoozedUntil(deviceId, run, untilMs: untilMs)
                        } else {
                            store.snoozeMasterAutomation(deviceId: deviceId, runId: run.id, until: until)
                        }
                    }
                    store.showBanner(L("已延后至明早 09:00", "Snoozed until tomorrow 09:00"))
                }
            }
        }
    }

    @ViewBuilder
    private func workTaskCardBody(
        item: MasterAttentionItem,
        task: BoardTask,
        reason: InboxReason,
        disabled: Bool
    ) -> some View {
        let preferredAgentId = works?.preferredAgentId(for: task)
        let preferredAgentName = preferredAgentId.flatMap { works?.agentRecord(task.deviceId, $0)?.title } ?? "Agent"

        VStack(alignment: .leading, spacing: 8) {
            if !task.project.isEmpty {
                HStack(spacing: 5) {
                    Image(systemName: "folder")
                        .font(.system(size: 10, weight: .semibold))
                    Text(task.project)
                        .font(.system(size: 11, weight: .medium))
                        .lineLimit(1)
                }
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 3)
                .background(LeverTheme.surfaceInset, in: Capsule())
            }

            Text(item.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)

            if !item.subtitle.isEmpty {
                Text(item.subtitle)
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(3)
            }

            if reason == .unconfirmed {
                VStack(spacing: 6) {
                    // Row 1: Primary plan-first CTA + split chevron menu (direct execute / accept to list)
                    HStack(spacing: 6) {
                        if let agentId = preferredAgentId, item.isOnline, works != nil {
                            deckPrimaryButton(
                                title: L("让 \(preferredAgentName) 出方案", "Plan with \(preferredAgentName)"),
                                systemImage: "sparkles",
                                disabled: disabled
                            ) {
                                dispatchWorkTaskFromDeck(item: item, task: task, agentId: agentId, mode: "plan")
                            }
                        } else {
                            deckPrimaryButton(title: L("纳入需求列表", "Accept"), systemImage: "checkmark", disabled: disabled) {
                                mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入需求列表", "Accepted"))
                            }
                        }

                        Menu {
                            if let agentId = preferredAgentId, item.isOnline, works != nil {
                                Button {
                                    dispatchWorkTaskFromDeck(item: item, task: task, agentId: agentId, mode: nil)
                                } label: {
                                    Label(L("跳过方案，直接让 \(preferredAgentName) 执行", "Skip Plan & Execute with \(preferredAgentName)"), systemImage: "play.fill")
                                }
                            }
                            Button {
                                mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入需求列表", "Accepted"))
                            } label: {
                                Label(L("仅纳入需求列表", "Accept to List Only"), systemImage: "checklist")
                            }
                            Button {
                                openOrigin(item)
                            } label: {
                                Label(L("打开详情调整 Agent…", "Open Details…"), systemImage: "slider.horizontal.3")
                            }
                        } label: {
                            Image(systemName: "chevron.down")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkPrimary)
                                .frame(width: 32, height: 32)
                                .background(LeverTheme.surfaceInset, in: Circle())
                                .overlay(Circle().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                        }
                        .disabled(disabled)
                        .opacity(disabled ? 0.45 : 1)
                    }

                    // Row 2: Compact 3-button decision row (Defer / Duplicate / Cancel)
                    HStack(spacing: 6) {
                        if task.canSnooze {
                            deckSecondaryButton(title: L("延后", "Defer"), disabled: disabled) {
                                snoozeTaskTarget = (item, task)
                            }
                        }
                        deckSecondaryButton(title: L("标重复", "Duplicate"), disabled: disabled) {
                            duplicateTaskTarget = (item, task)
                        }
                        Button {
                            Haptics.light()
                            cancelTaskTarget = (item, task)
                        } label: {
                            Text(L("取消", "Cancel"))
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.unreadRed)
                                .frame(maxWidth: .infinity)
                                .frame(height: 30)
                                .background(LeverTheme.surfaceElevated, in: Capsule())
                                .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                        .opacity(disabled ? 0.45 : 1)
                    }
                }
            } else {
                HStack(spacing: 8) {
                    if reason == .review {
                        deckPrimaryButton(title: L("确认完成", "Complete"), systemImage: "checkmark", disabled: disabled) {
                            completeWorkTask(item: item, task: task)
                        }
                        deckSecondaryButton(title: L("退回待办", "To Do"), disabled: disabled) {
                            mutateWorkTask(item: item, task: task, action: "todo", label: L("已退回待办", "Returned to To Do"))
                        }
                    } else {
                        deckPrimaryButton(title: L("打开查看", "Open"), systemImage: "arrow.up.right", disabled: false) {
                            openOrigin(item)
                        }
                    }

                    if task.canSnooze {
                        deckGhostButton(title: L("延后", "Snooze"), disabled: disabled) {
                            snoozeTaskTarget = (item, task)
                        }
                    }
                }
            }
        }
    }

    private func dispatchWorkTaskFromDeck(
        item: MasterAttentionItem,
        task: BoardTask,
        agentId: String,
        mode: String?
    ) {
        guard let works else { return }
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.medium()
        let agentName = works.agentRecord(task.deviceId, agentId)?.title ?? "Agent"
        let label = mode == "plan"
            ? L("已派发 \(agentName) 先出方案", "Planning started with \(agentName)")
            : L("已派发 \(agentName) 开始执行", "Dispatched to \(agentName)")

        withAnimation(deckAnimation) {
            store.markMasterOptimisticDismissed(item.id)
        }

        Task {
            defer { submittingIds.remove(item.id) }
            do {
                try await works.dispatch(task, agentId: agentId, note: "", mode: mode)
                store.recordMasterResolved(
                    id: item.id,
                    domain: .works,
                    agentName: agentName,
                    title: item.title,
                    summary: label
                )
                store.showBanner(label)
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(deckAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
            }
        }
    }

    // MARK: - Optimistic Mutation Actions

    private func submitRequestDecision(
        item: MasterAttentionItem,
        reqItem: LeverStore.PendingAttentionRequestItem,
        answer: RequestAnswer?,
        allowRun: Bool
    ) {
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()

        let summary: String
        if allowRun {
            summary = L("已允许本轮后续审批", "Allowed remaining in run")
        } else if answer?.allow == false {
            summary = reqItem.isQuestion ? L("已忽略", "Dismissed") : L("已拒绝", "Denied")
        } else if reqItem.isQuestion {
            summary = L("已提交回答", "Answered")
        } else {
            summary = L("已批准并继续", "Approved")
        }

        withAnimation(deckAnimation) {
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
                // Clean optimistic key once server sync removes the pending item
                try? await Task.sleep(for: .seconds(4))
                store.clearMasterOptimisticDismissed(item.id)
            } catch {
                withAnimation(deckAnimation) {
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

        withAnimation(deckAnimation) {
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
                withAnimation(deckAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
            }
        }
    }

    private func withdrawScriptDecision(
        item: MasterAttentionItem,
        scriptItem: LeverStore.PendingScriptDecisionItem
    ) {
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()

        withAnimation(deckAnimation) {
            store.markMasterOptimisticDismissed(item.id)
        }

        Task {
            defer { submittingIds.remove(item.id) }
            do {
                try await store.withdrawScriptDecision(
                    deviceId: scriptItem.deviceId,
                    decisionId: scriptItem.decision.id
                )
                let label = L("已忽略", "Dismissed")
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
                withAnimation(deckAnimation) {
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

        withAnimation(deckAnimation) {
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
                withAnimation(deckAnimation) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
            }
        }
    }

    private func markAutomationDone(item: MasterAttentionItem, deviceId: String, run: AutomationRun, label: String) {
        guard let works else { return }
        Haptics.light()
        withAnimation(deckAnimation) {
            works.markRunDone(deviceId, run)
        }
        store.recordMasterResolved(
            id: item.id,
            domain: .automation,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        store.showBanner(label)
    }

    private func mutateWorkTask(
        item: MasterAttentionItem,
        task: BoardTask,
        action: String,
        snoozedUntil: Int64? = nil,
        label: String
    ) {
        guard let works else { return }
        Haptics.light()
        withAnimation(deckAnimation) {
            works.workflow(task, action, snoozedUntil: snoozedUntil)
        }
        if action != "snooze" {
            store.recordMasterResolved(
                id: item.id,
                domain: .works,
                agentName: item.agentName,
                title: item.title,
                summary: label
            )
        }
        store.showBanner(label)
    }

    private func completeWorkTask(item: MasterAttentionItem, task: BoardTask) {
        guard let works else { return }
        Haptics.light()
        let label = L("已完成", "Completed")
        withAnimation(deckAnimation) {
            works.setDone(task, true)
        }
        store.recordMasterResolved(
            id: item.id,
            domain: .works,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        store.showBanner(label)
    }

    // MARK: - Origin Routing

    private func hasOriginDestination(_ item: MasterAttentionItem) -> Bool {
        switch item.kind {
        case .request(let reqItem):
            return !reqItem.agentId.isEmpty && !reqItem.chatId.isEmpty
        case .script:
            return false
        case .automationRun(_, _, let run, let plan, _, _):
            return (run.execution != nil && !(run.execution?.chatId ?? "").isEmpty) || plan != nil
        case .workTask:
            return true
        }
    }

    private func originButtonTitle(_ item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request:
            return L("原会话", "Origin")
        case .script:
            return L("详情", "Details")
        case .automationRun(_, _, let run, _, _, _):
            return (run.execution != nil && !(run.execution?.chatId ?? "").isEmpty)
                ? L("原会话", "Origin")
                : L("查看计划", "Plan")
        case .workTask(let task, _, _, _, _):
            return (task.execution != nil && !(task.execution?.chatId ?? "").isEmpty)
                ? L("原会话", "Origin")
                : L("打开工作", "Works")
        }
    }

    private func openOrigin(_ item: MasterAttentionItem) {
        withAnimation(deckAnimation) {
            deckMode = .focused
        }
        switch item.kind {
        case .request(let reqItem):
            if reqItem.isTopicSession && !reqItem.sessionId.isEmpty {
                onOpenOriginTopic(TopicRoute(
                    deviceId: reqItem.deviceId,
                    agentId: reqItem.agentId,
                    chatId: reqItem.chatId,
                    isPrivate: reqItem.isPrivate,
                    topicId: reqItem.sessionId
                ))
            } else {
                onOpenOriginChat(ChatRoute(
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
                    onOpenOriginTopic(TopicRoute(
                        deviceId: deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        topicId: exec.sessionId
                    ))
                } else {
                    onOpenOriginChat(ChatRoute(
                        deviceId: deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        initialTopicId: nil
                    ))
                }
            } else if let plan, let onOpenAutomationPlan {
                onOpenAutomationPlan(PlanRoute(deviceId: deviceId, planId: plan.id))
            }
        case .workTask(let task, _, _, _, _):
            if let exec = task.execution, !exec.chatId.isEmpty {
                if exec.topic == true && !exec.sessionId.isEmpty {
                    onOpenOriginTopic(TopicRoute(
                        deviceId: task.deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        topicId: exec.sessionId
                    ))
                } else {
                    onOpenOriginChat(ChatRoute(
                        deviceId: task.deviceId,
                        agentId: exec.agentId,
                        chatId: exec.chatId,
                        isPrivate: false,
                        initialTopicId: nil
                    ))
                }
            } else {
                store.pendingWorksTaskRoute = PendingWorksTaskRoute(deviceId: task.deviceId, taskId: task.taskId)
                store.pendingTabSelection = "works"
            }
        }
    }

    // MARK: - Small Reusable Visual Atoms

    private var railStatusLabel: String {
        if snapshot.hasBlockers {
            if snapshot.totalCount > snapshot.blockerCount {
                return L("阻塞 \(snapshot.blockerCount) · 共 \(snapshot.totalCount) 项", "\(snapshot.blockerCount) blocked · \(snapshot.totalCount) total")
            }
            return L("阻塞 \(snapshot.blockerCount)", "\(snapshot.blockerCount) blocked")
        }
        return L("待处理 \(snapshot.totalCount)", "Pending \(snapshot.totalCount)")
    }

    @ViewBuilder
    private func itemAvatar(_ item: MasterAttentionItem, size: CGFloat) -> some View {
        AgentAvatarView(
            name: item.agentName,
            avatar: item.agentAvatar,
            avatarSpec: item.agentAvatarSpec,
            deviceId: item.deviceId,
            store: store,
            seed: "\(item.deviceId):\(item.agentId ?? item.agentName)",
            size: size
        )
    }

    @ViewBuilder
    private func badgePill(_ text: String, tone: MasterAttentionBadgeTone, showDot: Bool) -> some View {
        let colors: (Color, Color) = {
            switch tone {
            case .attention:
                return (LeverTheme.approvalAmber, LeverTheme.approvalAmberSoft)
            case .danger:
                return (LeverTheme.unreadRed, LeverTheme.unreadRed.opacity(0.12))
            case .info:
                return (LeverTheme.syncBlue, LeverTheme.syncBlueSoft)
            case .neutral:
                return (LeverTheme.inkSecondary, LeverTheme.surfaceInset)
            }
        }()
        let fg = colors.0
        let bg = colors.1
        HStack(spacing: 4) {
            if showDot {
                Circle()
                    .fill(fg)
                    .frame(width: 5.5, height: 5.5)
            }
            Text(text)
                .font(.system(size: 10.5, weight: .semibold))
                .foregroundStyle(fg)
        }
        .padding(.horizontal, 7)
        .frame(height: 19)
        .background(bg, in: Capsule())
    }

    @ViewBuilder
    private func deckRailIconButton(systemImage: String, label: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Image(systemName: systemImage)
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .frame(width: 27, height: 27)
                .modifier(DeckCapsuleGlassModifier(highlightAmber: false))
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    @ViewBuilder
    private func deckPrimaryButton(title: String, systemImage: String, disabled: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack(spacing: 4) {
                Image(systemName: systemImage)
                    .font(.system(size: 11, weight: .semibold))
                Text(title)
                    .font(.system(size: 12, weight: .semibold))
            }
            .foregroundStyle(LeverTheme.userBubbleInk)
            .padding(.horizontal, 12)
            .frame(height: 30)
            .background(LeverTheme.userBubbleBg, in: Capsule())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.45 : 1)
    }

    @ViewBuilder
    private func deckSecondaryButton(title: String, disabled: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .padding(.horizontal, 11)
                .frame(height: 30)
                .background(LeverTheme.surfaceElevated, in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                )
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.45 : 1)
    }

    @ViewBuilder
    private func deckGhostButton(title: String, disabled: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(title)
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.horizontal, 8)
                .frame(height: 30)
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.45 : 1)
    }
}

private struct DeckCapsuleGlassModifier: ViewModifier {
    let highlightAmber: Bool

    func body(content: Content) -> some View {
        if #available(iOS 26.0, *) {
            content
                .glassEffect(.regular.interactive(), in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(
                            highlightAmber ? LeverTheme.approvalAmber.opacity(0.35) : Color.clear,
                            lineWidth: 0.75
                        )
                )
        } else {
            content
                .background(LeverTheme.surface, in: Capsule())
                .overlay(
                    Capsule()
                        .strokeBorder(
                            highlightAmber ? LeverTheme.approvalAmber.opacity(0.35) : LeverTheme.hairlineStrong,
                            lineWidth: 0.75
                        )
                )
                .shadow(color: Color.black.opacity(0.08), radius: 8, x: 0, y: 3)
        }
    }
}

// MARK: - Master History & Snoozed Sheet

struct MasterAttentionHistorySheet: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    let snapshot: MasterAttentionSnapshot

    @Environment(\.dismiss) private var dismiss
    @State private var activeTab: HistoryTab = .snoozed

    enum HistoryTab: String, Hashable {
        case snoozed
        case resolved
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 12) {
                LiquidGlassSegmentedBar(
                    items: [
                        SegmentedOptionItem(
                            value: HistoryTab.snoozed,
                            title: L("延后 (\(snapshot.snoozed.count))", "Snoozed (\(snapshot.snoozed.count))")
                        ),
                        SegmentedOptionItem(
                            value: HistoryTab.resolved,
                            title: L("已处理 (\(store.masterResolvedReceipts.count))", "Resolved (\(store.masterResolvedReceipts.count))")
                        ),
                    ],
                    selection: $activeTab
                )
                .padding(.horizontal, 16)
                .padding(.top, 4)

                ScrollView {
                    LazyVStack(spacing: 10) {
                        if activeTab == .snoozed {
                            if snapshot.snoozed.isEmpty {
                                emptyPlaceholder(
                                    icon: "clock",
                                    text: L("暂无延后事项", "No snoozed items")
                                )
                            } else {
                                ForEach(snapshot.snoozed) { item in
                                    snoozedRow(item)
                                }
                            }
                        } else {
                            if store.masterResolvedReceipts.isEmpty {
                                emptyPlaceholder(
                                    icon: "checkmark.circle",
                                    text: L("本次会话尚未处理任何卡片", "No resolved items in this session yet")
                                )
                            } else {
                                ForEach(store.masterResolvedReceipts) { receipt in
                                    resolvedRow(receipt)
                                }
                            }
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.bottom, 24)
                }
            }
            .background(LeverTheme.canvas)
            .navigationTitle(L("延后与已处理", "Snoozed & History"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 15, weight: .semibold))
                }
            }
        }
        .presentationDetents([.medium, .large])
        .presentationDragIndicator(.visible)
    }

    @ViewBuilder
    private func snoozedRow(_ item: MasterSnoozedItem) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Text(item.agentName)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(item.badge)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                Spacer(minLength: 0)
            }

            Text(item.title)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)

            LiquidGlassProminentButton(
                title: L("恢复到待处理", "Restore to Pending"),
                systemImage: "arrow.uturn.backward",
                size: .xs
            ) {
                Haptics.light()
                switch item.source {
                case .automationRun(let deviceId, let run, _):
                    let runs = item.allAutomationRuns(primary: run)
                    let entries = runs.map { (device: deviceId, run: $0) }
                    store.unsnoozeMasterAutomations(deviceId: deviceId, runIds: runs.map(\.id))
                    works?.batchSetAutomationRunsSnoozedUntil(entries, untilMs: 0)
                case .workTask(let task):
                    works?.workflow(task, "unsnooze")
                }
                store.showBanner(L("已恢复到待处理", "Restored to Pending"))
                dismiss()
            }
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
        )
    }

    @ViewBuilder
    private func resolvedRow(_ receipt: MasterResolvedReceipt) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            HStack(spacing: 6) {
                Text(receipt.agentName)
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                Text(receipt.summary)
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.runningEmerald)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(LeverTheme.runningEmeraldSoft, in: Capsule())
                Spacer(minLength: 4)
                Text(receipt.timeText)
                    .font(.system(size: 11).monospacedDigit())
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            Text(receipt.title)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 14, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 14, style: .continuous)
                .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
        )
    }

    @ViewBuilder
    private func emptyPlaceholder(icon: String, text: String) -> some View {
        VStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 24, weight: .regular))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(text)
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 44)
    }
}
