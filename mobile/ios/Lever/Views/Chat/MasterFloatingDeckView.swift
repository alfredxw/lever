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

    private var filteredItems: [MasterAttentionItem] {
        let list = snapshot.filtered(by: filter)
        if list.isEmpty && filter != .all {
            return snapshot.pending
        }
        return list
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
        .onChange(of: snapshot.pending.count) { _, newCount in
            if newCount == 0 {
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

    // MARK: - 3. In-Place Flattened Expanded View

    private var expandedFlatView: some View {
        let maxListHeight = min(UIScreen.main.bounds.height * 0.54, 450)
        return VStack(spacing: 8) {
            // Filter bar + Fold button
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

                Button {
                    Haptics.light()
                    withAnimation(deckAnimation) {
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
                    .padding(.horizontal, 11)
                    .frame(height: 31)
                    .background(LeverTheme.surface, in: Capsule())
                    .overlay(
                        Capsule()
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
                    )
                }
                .buttonStyle(.plain)
            }

            // Flattened scrollable list — every card immediately actionable (zero second click!)
            ScrollView {
                LazyVStack(spacing: 10) {
                    ForEach(filteredItems) { item in
                        attentionCard(item, compact: false)
                            .transition(.asymmetric(
                                insertion: .opacity.combined(with: .move(edge: .top)),
                                removal: .opacity.combined(with: .scale(scale: 0.96))
                            ))
                    }
                }
                .padding(.vertical, 2)
            }
            .scrollIndicators(.hidden)
            .frame(maxHeight: maxListHeight)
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
        .padding(.leading, item.isBlocker ? 15 : 12)
        .padding(.trailing, 12)
        .padding(.vertical, 11)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(LeverTheme.surface, in: RoundedRectangle(cornerRadius: 16, style: .continuous))
        .overlay(alignment: .leading) {
            if item.isBlocker {
                RoundedRectangle(cornerRadius: 2, style: .continuous)
                    .fill(LeverTheme.approvalAmber)
                    .frame(width: 3)
                    .padding(.vertical, 12)
            }
        }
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

                deckGhostButton(title: L("延后", "Snooze"), disabled: false) {
                    Haptics.light()
                    withAnimation(deckAnimation) {
                        store.snoozeMasterAutomation(
                            deviceId: deviceId,
                            runId: run.id,
                            until: MasterDateFormat.tomorrowMorning()
                        )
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
                if reason == .unconfirmed {
                    deckPrimaryButton(title: L("纳入待办", "Accept"), systemImage: "checkmark", disabled: disabled) {
                        mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入待办", "Accepted"))
                    }
                    deckSecondaryButton(title: L("归档", "Close"), disabled: disabled) {
                        mutateWorkTask(item: item, task: task, action: "close", label: L("已归档", "Closed"))
                    }
                } else if reason == .review {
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
                        let untilMs = Int64(MasterDateFormat.tomorrowMorning().timeIntervalSince1970 * 1000)
                        mutateWorkTask(
                            item: item,
                            task: task,
                            action: "snooze",
                            snoozedUntil: untilMs,
                            label: L("已延后至明早 09:00", "Snoozed until tomorrow 09:00")
                        )
                    }
                }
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
                title: L("恢复到叠卡", "Restore to Deck"),
                systemImage: "arrow.uturn.backward",
                size: .xs
            ) {
                Haptics.light()
                switch item.source {
                case .automationRun(let deviceId, let run, _):
                    store.unsnoozeMasterAutomation(deviceId: deviceId, runId: run.id)
                case .workTask(let task):
                    works?.workflow(task, "unsnooze")
                }
                store.showBanner(L("已恢复到悬浮叠卡", "Restored to deck"))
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
