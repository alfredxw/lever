import Observation
import QuartzCore
import SwiftUI
import UIKit

// MARK: - Global & Master Chat Floating Pending Accessory Bar

/// Compact Liquid Glass floating pending bar docked above the bottom TabBar (via native
/// iOS 26.1+ `tabViewBottomAccessory` or floating capsule fallback) and reused directly
/// above Master Agent's chat composer. Disappears cleanly when `snapshot.totalCount == 0`.
struct UnifiedPendingAccessoryBar: View {
    @Bindable var store: LeverStore
    var works: WorksStore?
    let snapshot: MasterAttentionSnapshot
    let isNativeAccessory: Bool
    var horizontalPadding: CGFloat = 16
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
                .overlay {
                    if snapshot.hasBlockers {
                        Capsule()
                            .strokeBorder(LeverTheme.approvalAmber.opacity(0.32), lineWidth: 0.75)
                    }
                }
                .padding(.horizontal, horizontalPadding)
        } else {
            content
                .background {
                    Capsule()
                        .fill(LeverTheme.surfaceElevated.opacity(0.96))
                        .shadow(color: Color.black.opacity(0.14), radius: 14, x: 0, y: 6)
                }
                .overlay(
                    Capsule()
                        .strokeBorder(
                            snapshot.hasBlockers ? LeverTheme.approvalAmber.opacity(0.36) : LeverTheme.hairlineStrong,
                            lineWidth: 0.75
                        )
                )
                .padding(.horizontal, horizontalPadding)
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

// MARK: - 120Hz Zero-Invalidation Swipe Card Engine

private enum PendingSwipeDirection: Equatable {
    case left
    case right
}

private struct PendingAnalyticalSpring {
    var position: CGFloat = 0
    var velocity: CGFloat = 0
    var target: CGFloat = 0
    var response: CGFloat = 0.30
    var dampingFraction: CGFloat = 0.82

    mutating func advance(dt: CGFloat) {
        guard dt > 0 else { return }
        let x0 = position - target
        let v0 = velocity
        let omega0 = (2.0 * .pi) / max(response, 0.05)
        let zeta = max(dampingFraction, 0.05)

        let nextX: CGFloat
        let nextV: CGFloat
        if zeta < 0.999 {
            let wd = omega0 * sqrt(1.0 - zeta * zeta)
            let decay = exp(-zeta * omega0 * dt)
            let c = cos(wd * dt)
            let s = sin(wd * dt)
            let b = (v0 + zeta * omega0 * x0) / wd
            nextX = decay * (x0 * c + b * s)
            nextV = decay * ((b * wd - zeta * omega0 * x0) * c - (x0 * wd + zeta * omega0 * b) * s)
        } else if zeta > 1.001 {
            let root = sqrt(zeta * zeta - 1.0)
            let r1 = -omega0 * (zeta - root)
            let r2 = -omega0 * (zeta + root)
            let c2 = (v0 - r1 * x0) / (r2 - r1)
            let c1 = x0 - c2
            let e1 = exp(r1 * dt)
            let e2 = exp(r2 * dt)
            nextX = c1 * e1 + c2 * e2
            nextV = c1 * r1 * e1 + c2 * r2 * e2
        } else {
            let decay = exp(-omega0 * dt)
            let c2 = v0 + omega0 * x0
            nextX = decay * (x0 + c2 * dt)
            nextV = decay * (c2 - omega0 * (x0 + c2 * dt))
        }
        position = target + nextX
        velocity = nextV
    }

    func isSettled(positionTolerance: CGFloat = 0.25, velocityTolerance: CGFloat = 2.0) -> Bool {
        abs(position - target) <= positionTolerance && abs(velocity) <= velocityTolerance
    }

    mutating func snapToTarget() {
        position = target
        velocity = 0
    }
}

private final class PendingDisplayLinkProxy: NSObject {
    weak var owner: PendingSwipeCardAnimator?
    @objc func tick(_ link: CADisplayLink) {
        MainActor.assumeIsolated {
            owner?.stepDisplayLink(link)
        }
    }
}

/// Owns high-frequency 120Hz card swipe kinematics in isolation so `UnifiedPendingSheetView`,
/// `MasterAttentionProjector`, and the card's SwiftUI body perform 0 re-evaluations during drags.
@Observable
@MainActor
private final class PendingSwipeCardAnimator {
    var offsetX: CGFloat = 0
    var offsetY: CGFloat = 0
    var isDragging: Bool = false
    var isCommitting: Bool = false
    var armedDirection: PendingSwipeDirection? = nil
    var draggedItemId: String = ""

    @ObservationIgnored private var currentItemId: String = ""
    @ObservationIgnored var canSwipeRight: Bool = false
    @ObservationIgnored var canSwipeLeft: Bool = false
    @ObservationIgnored var rightThreshold: CGFloat = 90
    @ObservationIgnored var leftThreshold: CGFloat = 90
    @ObservationIgnored var onCommitRight: (() -> Void)? = nil
    @ObservationIgnored var onCommitLeft: (() -> Void)? = nil

    @ObservationIgnored private var cardWidth: CGFloat = 340
    @ObservationIgnored private var dragStartOffsetX: CGFloat = 0
    @ObservationIgnored private var springX = PendingAnalyticalSpring()
    @ObservationIgnored private var springY = PendingAnalyticalSpring()
    @ObservationIgnored private var isAnimatingSpring = false
    @ObservationIgnored private var displayLink: CADisplayLink?
    @ObservationIgnored private var lastTimestamp: CFTimeInterval = 0
    @ObservationIgnored private var commitFired = false
    @ObservationIgnored private var commitDirection: PendingSwipeDirection? = nil
    @ObservationIgnored private var commitTriggerDistance: CGFloat = 320
    @ObservationIgnored private var recoveryWork: DispatchWorkItem?

    func syncConfiguration(
        itemId: String,
        canSwipeRight: Bool,
        canSwipeLeft: Bool,
        rightThreshold: CGFloat,
        leftThreshold: CGFloat,
        onCommitRight: @escaping () -> Void,
        onCommitLeft: @escaping () -> Void
    ) {
        self.currentItemId = itemId
        self.canSwipeRight = canSwipeRight
        self.canSwipeLeft = canSwipeLeft
        self.rightThreshold = rightThreshold
        self.leftThreshold = leftThreshold
        self.onCommitRight = onCommitRight
        self.onCommitLeft = onCommitLeft
    }

    func resetImmediate() {
        recoveryWork?.cancel()
        recoveryWork = nil
        displayLink?.isPaused = true
        lastTimestamp = 0
        isAnimatingSpring = false
        isDragging = false
        isCommitting = false
        commitFired = false
        commitDirection = nil
        armedDirection = nil
        draggedItemId = ""
        springX = PendingAnalyticalSpring()
        springY = PendingAnalyticalSpring()
        if offsetX != 0 { offsetX = 0 }
        if offsetY != 0 { offsetY = 0 }
    }

    func teardown() {
        recoveryWork?.cancel()
        recoveryWork = nil
        displayLink?.invalidate()
        displayLink = nil
        isAnimatingSpring = false
        isDragging = false
    }

    func beginDrag(cardWidth: CGFloat) {
        guard !isCommitting else { return }
        if cardWidth > 40 { self.cardWidth = cardWidth }
        recoveryWork?.cancel()
        recoveryWork = nil
        displayLink?.isPaused = true
        isAnimatingSpring = false
        isDragging = true
        dragStartOffsetX = (draggedItemId == currentItemId) ? offsetX : 0
        draggedItemId = currentItemId
        armedDirection = nil
        Haptics.prepareSwipe()
    }

    func updateDrag(translation: CGPoint) {
        guard isDragging, !isCommitting else { return }
        let rawX = dragStartOffsetX + translation.x
        let rawY = translation.y

        let nextX: CGFloat
        if rawX > 0 && !canSwipeRight {
            nextX = rubberBand(rawX, cap: 54)
        } else if rawX < 0 && !canSwipeLeft {
            nextX = rubberBand(rawX, cap: 54)
        } else {
            nextX = rawX
        }
        let nextY = max(-22, min(22, rawY * 0.08))

        offsetX = nextX
        offsetY = nextY

        let nextArmed: PendingSwipeDirection?
        if canSwipeRight && nextX >= rightThreshold {
            nextArmed = .right
        } else if canSwipeLeft && nextX <= -leftThreshold {
            nextArmed = .left
        } else {
            nextArmed = nil
        }

        if nextArmed != armedDirection {
            Haptics.light()
            armedDirection = nextArmed
        }
    }

    func endDrag(translation: CGPoint, velocity: CGPoint, cancelled: Bool) {
        guard isDragging, !isCommitting else { return }
        isDragging = false

        if cancelled {
            springBack(velocityX: 0)
            return
        }

        let dx = offsetX
        let vx = velocity.x
        let predictedX = dx + vx * 0.14

        let shouldCommitRight = canSwipeRight && (
            dx >= rightThreshold || (dx > 28 && predictedX >= rightThreshold * 1.12 && vx > 340)
        )
        let shouldCommitLeft = canSwipeLeft && (
            dx <= -leftThreshold || (dx < -28 && predictedX <= -leftThreshold * 1.12 && vx < -340)
        )

        if shouldCommitRight {
            commitFlyOut(direction: .right, velocityX: vx)
        } else if shouldCommitLeft {
            commitFlyOut(direction: .left, velocityX: vx)
        } else {
            springBack(velocityX: vx * 0.35)
        }
    }

    private func rubberBand(_ raw: CGFloat, cap: CGFloat) -> CGFloat {
        let sign: CGFloat = raw >= 0 ? 1 : -1
        return sign * cap * (1 - exp(-abs(raw) / 130))
    }

    private func springBack(velocityX: CGFloat) {
        armedDirection = nil
        commitDirection = nil
        commitFired = false
        springX = PendingAnalyticalSpring(
            position: offsetX,
            velocity: max(-900, min(900, velocityX)),
            target: 0,
            response: 0.28,
            dampingFraction: 0.86
        )
        springY = PendingAnalyticalSpring(
            position: offsetY,
            velocity: 0,
            target: 0,
            response: 0.28,
            dampingFraction: 0.86
        )
        isAnimatingSpring = true
        ensureDisplayLinkRunning()
    }

    private func commitFlyOut(direction: PendingSwipeDirection, velocityX: CGFloat) {
        isCommitting = true
        commitFired = false
        commitDirection = direction
        armedDirection = direction
        let sign: CGFloat = direction == .right ? 1 : -1
        let exitX = sign * max(cardWidth + 130, 500)
        commitTriggerDistance = max(cardWidth + 56, 420)
        let launchVelocity: CGFloat = direction == .right
            ? max(960, min(2400, velocityX))
            : min(-960, max(-2400, velocityX))

        springX = PendingAnalyticalSpring(
            position: offsetX,
            velocity: launchVelocity,
            target: exitX,
            response: 0.22,
            dampingFraction: 0.96
        )
        springY = PendingAnalyticalSpring(
            position: offsetY,
            velocity: 0,
            target: offsetY * 0.35,
            response: 0.22,
            dampingFraction: 0.96
        )
        isAnimatingSpring = true
        ensureDisplayLinkRunning()

        // Safety recovery in case the underlying item cannot be dismissed (e.g. validation error).
        let itemSnapshot = currentItemId
        let work = DispatchWorkItem { [weak self] in
            guard let self, self.isCommitting, self.currentItemId == itemSnapshot else { return }
            self.isCommitting = false
            self.commitFired = false
            self.commitDirection = nil
            self.springBack(velocityX: 0)
        }
        recoveryWork?.cancel()
        recoveryWork = work
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.65, execute: work)
    }

    private func ensureDisplayLinkRunning() {
        if let link = displayLink {
            if link.isPaused {
                lastTimestamp = 0
                link.isPaused = false
            }
            return
        }
        let proxy = PendingDisplayLinkProxy()
        proxy.owner = self
        let link = CADisplayLink(target: proxy, selector: #selector(PendingDisplayLinkProxy.tick(_:)))
        link.preferredFrameRateRange = CAFrameRateRange(minimum: 80, maximum: 120, preferred: 120)
        link.add(to: .main, forMode: .common)
        displayLink = link
        lastTimestamp = 0
    }

    fileprivate func stepDisplayLink(_ link: CADisplayLink) {
        let dt: CGFloat
        if lastTimestamp == 0 {
            let nominal = link.targetTimestamp - link.timestamp
            dt = CGFloat(min(max(nominal > 0 ? nominal : (1.0 / 120.0), 1.0 / 240.0), 1.0 / 60.0))
        } else {
            dt = CGFloat(min(max(link.timestamp - lastTimestamp, 1.0 / 240.0), 1.0 / 30.0))
        }
        lastTimestamp = link.timestamp

        guard isAnimatingSpring else {
            displayLink?.isPaused = true
            return
        }

        springX.advance(dt: dt)
        springY.advance(dt: dt)
        offsetX = springX.position
        offsetY = springY.position

        if isCommitting, !commitFired, abs(offsetX) >= commitTriggerDistance {
            commitFired = true
            let dir = commitDirection
            if dir == .right {
                onCommitRight?()
            } else if dir == .left {
                onCommitLeft?()
            }
        }

        if springX.isSettled() && springY.isSettled() {
            springX.snapToTarget()
            springY.snapToTarget()
            offsetX = springX.position
            offsetY = springY.position
            isAnimatingSpring = false
            displayLink?.isPaused = true

            if isCommitting && !commitFired {
                commitFired = true
                let dir = commitDirection
                if dir == .right {
                    onCommitRight?()
                } else if dir == .left {
                    onCommitLeft?()
                }
            }
        }
    }
}

/// Attaches a horizontal-priority `UIPanGestureRecognizer` on the enclosing `UIScrollView`
/// hit-tested strictly to this stationary card container so vertical scrolling, text fields,
/// nested code-block horizontal scrolling, and button taps work with 0 contention.
private struct PendingSwipePanHost: UIViewRepresentable {
    let animator: PendingSwipeCardAnimator

    func makeCoordinator() -> Coordinator {
        Coordinator(animator: animator)
    }

    func makeUIView(context: Context) -> AnchorView {
        let view = AnchorView()
        view.isUserInteractionEnabled = false
        view.backgroundColor = .clear
        view.onAttach = { [weak coord = context.coordinator] anchor in
            coord?.attach(to: anchor)
        }
        view.onDetach = { [weak coord = context.coordinator] in
            coord?.detach()
        }
        return view
    }

    func updateUIView(_ uiView: AnchorView, context: Context) {
        context.coordinator.animator = animator
        context.coordinator.attach(to: uiView)
    }

    static func dismantleUIView(_ uiView: AnchorView, coordinator: Coordinator) {
        coordinator.detach()
    }

    final class AnchorView: UIView {
        var onAttach: ((UIView) -> Void)?
        var onDetach: (() -> Void)?

        override func didMoveToWindow() {
            super.didMoveToWindow()
            if window != nil {
                onAttach?(self)
            } else {
                onDetach?()
            }
        }
    }

    @MainActor
    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        var animator: PendingSwipeCardAnimator
        private weak var anchorView: UIView?
        private weak var attachedHost: UIView?
        private weak var attachedScrollView: UIScrollView?
        private var trackingTouch = false
        private var didBegin = false

        lazy var pan: UIPanGestureRecognizer = {
            let g = UIPanGestureRecognizer(target: self, action: #selector(handlePan(_:)))
            g.name = "lever.pendingCardSwipePan"
            g.delegate = self
            g.maximumNumberOfTouches = 1
            g.cancelsTouchesInView = true
            g.delaysTouchesBegan = false
            g.delaysTouchesEnded = false
            return g
        }()

        init(animator: PendingSwipeCardAnimator) {
            self.animator = animator
            super.init()
        }

        func attach(to anchor: UIView) {
            anchorView = anchor
            guard anchor.window != nil else { return }
            let scrollView = findEnclosingScrollView(from: anchor)
            let targetHost: UIView? = scrollView ?? anchor.superview
            guard let targetHost else { return }
            if attachedHost === targetHost { return }
            detach()
            targetHost.addGestureRecognizer(pan)
            attachedHost = targetHost
            attachedScrollView = scrollView
        }

        func detach() {
            attachedHost?.removeGestureRecognizer(pan)
            attachedHost = nil
            attachedScrollView = nil
            didBegin = false
        }

        private func findEnclosingScrollView(from view: UIView) -> UIScrollView? {
            var cur = view.superview
            while let v = cur {
                if let sv = v as? UIScrollView { return sv }
                cur = v.superview
            }
            return nil
        }

        private func isInsideEditableControl(_ view: UIView?) -> Bool {
            var cur = view
            while let v = cur {
                if v is UITextField || v is UITextView { return true }
                cur = v.superview
            }
            return false
        }

        private func isInsideNestedHorizontalScrollView(_ view: UIView?, outer: UIScrollView?) -> Bool {
            var cur = view
            while let v = cur, v !== outer {
                if let sv = v as? UIScrollView,
                   sv.isScrollEnabled,
                   sv.contentSize.width > sv.bounds.width + 2 {
                    return true
                }
                cur = v.superview
            }
            return false
        }

        @objc private func handlePan(_ recognizer: UIPanGestureRecognizer) {
            guard let anchor = anchorView, let host = attachedHost else { return }
            switch recognizer.state {
            case .began:
                didBegin = true
                recognizer.setTranslation(.zero, in: host)
                animator.beginDrag(cardWidth: anchor.bounds.width)
            case .changed:
                guard didBegin else { return }
                animator.updateDrag(translation: recognizer.translation(in: host))
            case .ended, .cancelled, .failed:
                trackingTouch = false
                guard didBegin else { return }
                didBegin = false
                let cancelled = recognizer.state == .cancelled || recognizer.state == .failed
                let trans = recognizer.translation(in: host)
                let vel = recognizer.velocity(in: host)
                if !cancelled {
                    animator.updateDrag(translation: trans)
                }
                animator.endDrag(translation: trans, velocity: vel, cancelled: cancelled)
            default:
                break
            }
        }

        nonisolated func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
            MainActor.assumeIsolated {
                guard gestureRecognizer === pan,
                      let anchor = anchorView,
                      anchor.window != nil,
                      !animator.isCommitting else {
                    trackingTouch = false
                    return false
                }
                if let sv = attachedScrollView, sv.isDecelerating {
                    trackingTouch = false
                    return false
                }
                if isInsideEditableControl(touch.view) || isInsideNestedHorizontalScrollView(touch.view, outer: attachedScrollView) {
                    trackingTouch = false
                    return false
                }
                let local = touch.location(in: anchor)
                let inside = anchor.bounds.contains(local)
                trackingTouch = inside
                return inside
            }
        }

        nonisolated func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            MainActor.assumeIsolated {
                guard gestureRecognizer === pan,
                      trackingTouch,
                      let host = attachedHost,
                      !animator.isCommitting else {
                    trackingTouch = false
                    return false
                }
                if let sv = attachedScrollView, sv.isDecelerating {
                    trackingTouch = false
                    return false
                }
                let vel = pan.velocity(in: host)
                let trans = pan.translation(in: host)
                let dx = abs(vel.x) > 1 ? vel.x : trans.x
                let dy = abs(vel.y) > 1 ? vel.y : trans.y
                let horizontal = abs(dx) > abs(dy) * 1.15 && abs(dx) > 1
                if !horizontal { trackingTouch = false }
                return horizontal
            }
        }

        nonisolated func gestureRecognizer(
            _ gestureRecognizer: UIGestureRecognizer,
            shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
        ) -> Bool {
            MainActor.assumeIsolated {
                guard gestureRecognizer === pan,
                      trackingTouch,
                      let sv = attachedScrollView,
                      otherGestureRecognizer === sv.panGestureRecognizer else {
                    return false
                }
                return !sv.isDecelerating && !animator.isCommitting
            }
        }
    }
}

/// Applies GPU-composited pure translation without invalidating card contents.
/// Avoid `.rotationEffect` on cards hosting iOS 26+ Liquid Glass buttons (`GlassEffectContainer` /
/// `.buttonStyle(.glass)` / `.buttonStyle(.glassProminent)`): Liquid Glass evaluates platters from
/// screen-aligned rotated bounding boxes, causing buttons to inflate and merge during swipe tilt.
/// Applies GPU-composited translation + subtle natural tilt without invalidating card contents.
/// Cards in the swipe deck render rigid capsule action buttons (via `leverUseSolidCardButtons`),
/// keeping tilt smooth at 120Hz with zero iOS 26+ Liquid Glass rotated-AABB inflation or flicker.
private struct PendingSwipeTransformModifier: ViewModifier {
    let animator: PendingSwipeCardAnimator
    let itemId: String
    let reduceMotion: Bool

    func body(content: Content) -> some View {
        let active = animator.draggedItemId == itemId
        let x = active ? animator.offsetX : 0
        let y = active ? animator.offsetY : 0
        let tilt = reduceMotion ? 0 : Double(max(-11, min(11, x * 0.022)))
        content
            .offset(x: x, y: y)
            .rotationEffect(.degrees(tilt), anchor: .bottom)
    }
}

/// Smoothly scales and lifts the underlying stacked card in lockstep with the front card's drag.
private struct PendingBackCardTransformModifier: ViewModifier {
    let animator: PendingSwipeCardAnimator
    let frontItemId: String
    let baseScale: CGFloat
    let targetScale: CGFloat
    let baseOffsetY: CGFloat
    let targetOffsetY: CGFloat
    let baseOpacity: Double
    let targetOpacity: Double

    func body(content: Content) -> some View {
        let activeX = animator.draggedItemId == frontItemId ? animator.offsetX : 0
        let raw = min(1, max(0, abs(activeX) / 180))
        let eased = raw * raw * (3 - 2 * raw)
        let scale = baseScale + (targetScale - baseScale) * eased
        let y = baseOffsetY + (targetOffsetY - baseOffsetY) * eased
        let alpha = baseOpacity + (targetOpacity - baseOpacity) * Double(eased)
        content
            .scaleEffect(scale, anchor: .bottom)
            .offset(y: y)
            .opacity(alpha)
    }
}

/// Opaque-frosted directional action veil overlaid inside the sliding front card.
/// Always kept structurally mounted (opacity-driven) so crossing the drag threshold never causes
/// a view-tree insertion/removal flicker, and scopes the armed pop animation strictly to the icon badge.
private struct PendingSwipeActionVeil: View {
    let animator: PendingSwipeCardAnimator
    let itemId: String
    let canSwipeLeft: Bool
    let canSwipeRight: Bool
    let leftLabel: String
    let leftIcon: String
    let leftDisabledLabel: String
    let rightDisabledLabel: String

    var body: some View {
        let x = animator.draggedItemId == itemId ? animator.offsetX : 0
        let isLeft = x < 0
        let rawProgress = min(1, max(0, (abs(x) - 14) / 76))
        let eased = rawProgress * rawProgress * (3 - 2 * rawProgress)
        let enabled = isLeft ? canSwipeLeft : canSwipeRight
        let armed = (isLeft && animator.armedDirection == .left)
            || (!isLeft && animator.armedDirection == .right)
        let accent: Color = {
            if !enabled { return LeverTheme.inkSecondary }
            return isLeft ? LeverTheme.runningEmerald : LeverTheme.approvalAmber
        }()
        let softBg: Color = {
            if !enabled { return LeverTheme.surfaceInset }
            return isLeft ? LeverTheme.runningEmeraldSoft : LeverTheme.approvalAmberSoft
        }()
        let iconName: String = {
            if !enabled { return isLeft ? "hand.tap" : "lock.fill" }
            return isLeft ? leftIcon : "alarm.fill"
        }()
        let titleText: String = {
            if !enabled { return isLeft ? leftDisabledLabel : rightDisabledLabel }
            return isLeft ? leftLabel : L("延后至明早", "Snooze")
        }()
        let hintText: String = {
            if !enabled { return L("请直接点击卡片内按钮操作", "Use the card actions directly") }
            if armed {
                return isLeft
                    ? L("松手立即执行", "Release to confirm")
                    : L("松手延后至明早 09:00", "Release to snooze until 09:00")
            }
            return isLeft
                ? L("继续向左滑动处理", "Keep swiping left")
                : L("继续向右滑动延后", "Keep swiping right")
        }()

        ZStack {
            // High-opacity card surface veil completely separates badge text from underlying card text.
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .fill(LeverTheme.surface.opacity(Double(eased) * 0.92))

            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .fill(accent.opacity(Double(eased) * (armed ? 0.10 : 0.05)))

            VStack(spacing: 10) {
                ZStack {
                    Circle()
                        .fill(armed ? accent : softBg)
                        .frame(width: 50, height: 50)
                    Image(systemName: iconName)
                        .font(.system(size: 20, weight: .bold))
                        .foregroundStyle(armed ? LeverTheme.surface : accent)
                }
                .scaleEffect(armed ? 1.08 : (0.86 + 0.14 * eased))
                .animation(.spring(response: 0.20, dampingFraction: 0.78), value: armed)

                Text(titleText)
                    .font(.system(size: 16, weight: .bold))
                    .foregroundStyle(enabled ? accent : LeverTheme.inkPrimary)
                    .lineLimit(1)

                Text(hintText)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(armed ? accent : LeverTheme.inkSecondary)
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 4)
                    .background(
                        (armed ? softBg : LeverTheme.surfaceInset),
                        in: Capsule()
                    )
            }
            .padding(.horizontal, 20)
            .scaleEffect(0.90 + 0.10 * eased)
            .opacity(Double(eased))
        }
        .overlay(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .strokeBorder(accent.opacity(Double(eased) * (armed ? 0.80 : 0.45)), lineWidth: armed ? 1.6 : 1.0)
        )
        .opacity(eased > 0.005 ? 1 : 0)
        .allowsHitTesting(false)
    }
}

/// Circular overflow menu trigger inside Work cards that adapts cleanly between native Liquid Glass
/// (stationary surfaces) and a rigid capsule circle inside swipe-rotated cards.
private struct PendingCardOverflowMenuGlyph: View {
    @Environment(\.leverUseSolidCardButtons) private var useSolidCardButtons

    var body: some View {
        let glyph = Image(systemName: "chevron.down")
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
            .frame(width: 34, height: 34)
            .contentShape(Circle())
        if #available(iOS 26.0, *), !useSolidCardButtons {
            glyph.glassEffect(.regular.interactive(), in: Circle())
        } else {
            glyph
                .background(LeverTheme.surfaceInset, in: Circle())
                .overlay(Circle().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.55))
        }
    }
}

// MARK: - Cached Run Decision Context Loader

/// Lazily loads and caches full run output (`items` + `notifications`) for online pending cards
/// so Automation & Work cards display the real Agent report and interactive notification drafts
/// instead of a truncated one-line summary.
@Observable
@MainActor
private final class PendingRunContextLoader {
    private(set) var recordsByKey: [String: ArchiveRecord] = [:]
    private(set) var loadingKeys: Set<String> = []
    private(set) var failedKeys: Set<String> = []

    func cacheKey(deviceId: String, runId: String) -> String {
        "\(deviceId):\(runId)"
    }

    func record(deviceId: String, runId: String) -> ArchiveRecord? {
        recordsByKey[cacheKey(deviceId: deviceId, runId: runId)]
    }

    func isLoading(deviceId: String, runId: String) -> Bool {
        loadingKeys.contains(cacheKey(deviceId: deviceId, runId: runId))
    }

    func loadIfNeeded(store: LeverStore, deviceId: String, runId: String, force: Bool = false) async {
        guard !deviceId.isEmpty, !runId.isEmpty else { return }
        let key = cacheKey(deviceId: deviceId, runId: runId)
        if !force {
            if recordsByKey[key] != nil || loadingKeys.contains(key) || failedKeys.contains(key) {
                return
            }
            // Instant 0ms hit if the run is already hydrated in an open chat cache.
            if let cached = findInMemoryRecord(store: store, deviceId: deviceId, runId: runId) {
                recordsByKey[key] = cached
                return
            }
        }
        guard let sPath = store.spacePath, store.hasNativeOwner(deviceId) else { return }
        loadingKeys.insert(key)
        failedKeys.remove(key)
        defer { loadingKeys.remove(key) }

        do {
            let runDTO: PeerHistory.Run = try await store.bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/runs/\(store.urlEncode(runId))?toolOutput=lazy"
            )
            recordsByKey[key] = runDTO.record
        } catch {
            if recordsByKey[key] == nil {
                failedKeys.insert(key)
            }
        }
    }

    private func findInMemoryRecord(store: LeverStore, deviceId: String, runId: String) -> ArchiveRecord? {
        let prefix = "\(deviceId)|"
        for (chatKey, records) in store.chatRecordsByKey where chatKey.hasPrefix(prefix) {
            if let match = records.first(where: { $0.kind == "run" && $0.id == runId }),
               (!(match.items ?? []).isEmpty || !(match.notifications ?? []).isEmpty) {
                return match
            }
        }
        return nil
    }

    static func extractAssistantReply(from record: ArchiveRecord) -> (text: String, citations: [Citation]?)? {
        let items = record.items ?? []
        let textItems = items.filter { $0.kind == "text" && $0.displayText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false }
        guard !textItems.isEmpty else { return nil }
        let finals = textItems.filter(\.isFinalPhase)
        let chosen = finals.isEmpty ? [textItems.last!] : finals
        let joined = chosen
            .map { $0.displayText.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
            .joined(separator: "\n\n")
        guard !joined.isEmpty else { return nil }
        let citations = chosen.flatMap { $0.citations ?? [] }
        return (joined, citations.isEmpty ? nil : citations)
    }
}

/// Bounded-height Markdown preview with soft bottom fade and inline expand/collapse toggle.
private struct ExpandableDecisionMarkdownView: View {
    let text: String
    var citations: [Citation]? = nil
    var collapsedHeight: CGFloat = 210
    var openReport: (() -> Void)? = nil
    @State private var expanded = false
    @State private var contentHeight: CGFloat = 0

    private var likelyLong: Bool {
        text.count > 280 || text.components(separatedBy: "\n").count > 7
    }

    private var needsClamp: Bool {
        contentHeight > collapsedHeight + 12 || (contentHeight == 0 && likelyLong)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            ZStack(alignment: .bottom) {
                MarkdownContentView(
                    text: text,
                    foreground: LeverTheme.inkPrimary,
                    citations: citations,
                    enableTextMenu: true
                )
                .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { measured in
                    if measured > 0, abs(contentHeight - measured) > 1 {
                        contentHeight = measured
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .frame(maxHeight: (!expanded && needsClamp) ? collapsedHeight : nil, alignment: .top)
                .clipped()

                if !expanded && needsClamp {
                    LinearGradient(
                        colors: [LeverTheme.surfaceInset.opacity(0), LeverTheme.surfaceInset],
                        startPoint: .top,
                        endPoint: .bottom
                    )
                    .frame(height: 36)
                    .allowsHitTesting(false)
                }
            }

            if let openReport {
                LiquidGlassCapsuleButton(title: L("查看完整报告", "View Full Report"), systemImage: "doc.text", size: .xs, action: openReport)
            } else if needsClamp {
                Button {
                    Haptics.light()
                    withAnimation(.spring(response: 0.26, dampingFraction: 0.88)) {
                        expanded.toggle()
                    }
                } label: {
                    HStack(spacing: 4) {
                        Text(expanded ? L("收起内容", "Show Less") : L("展开全文", "Show Full Content"))
                            .font(.system(size: 12, weight: .semibold))
                        Image(systemName: expanded ? "chevron.up" : "chevron.down")
                            .font(.system(size: 10, weight: .semibold))
                    }
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.top, 2)
                }
                .buttonStyle(.plain)
            }
        }
    }
}

// MARK: - Unified Pending Triage Sheet (Swipe + List/Batch Dual Mode)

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

private struct PendingReport: Identifiable {
    let id: String
    let title: String
    let text: String
    let citations: [Citation]?
}

private enum UnifiedPendingChildSheet: Hashable {
    case snooze
    case report
    case dispatch
    case cancel
    case duplicate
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

    @State private var viewMode: UnifiedPendingViewMode
    @State private var activeFilter: UnifiedPendingTabFilter
    @State private var swipeIndex: Int = 0
    @State private var swipeAnimator = PendingSwipeCardAnimator()
    @State private var runContextLoader = PendingRunContextLoader()
    @State private var isRefreshing: Bool = false
    @State private var submittingIds: Set<String> = []
    @State private var errorById: [String: String] = [:]
    @State private var armedDangerKey: String? = nil
    @State private var selectedIds: Set<String> = []
    @State private var expandedListRowId: String? = nil
    @State private var expandedPayloadIds: Set<String> = []
    @State private var snoozeRequest: UnifiedSnoozeRequest? = nil
    @State private var dispatchWorkTask: BoardTask? = nil
    @State private var cancelWorkTarget: (item: MasterAttentionItem, task: BoardTask)? = nil
    @State private var duplicateWorkTarget: (item: MasterAttentionItem, task: BoardTask)? = nil
    @State private var readingReport: PendingReport?
    @State private var hasSeenPendingItems: Bool
    @State private var activeChildSheets: Set<UnifiedPendingChildSheet> = []
    @State private var pendingAutoDismissAfterChildSheet: Bool = false
    @State private var didTriggerAutoDismiss: Bool = false

    init(
        store: LeverStore,
        works: WorksStore?,
        initialFilter: MasterAttentionFilter = .all,
        onOpenChat: @escaping (ChatRoute) -> Void,
        onOpenTopic: @escaping (TopicRoute) -> Void,
        onOpenAutomationPlan: @escaping (PlanRoute) -> Void,
        onOpenAutomationRun: @escaping (RunRoute) -> Void,
        onOpenWorkTask: @escaping (String, String) -> Void,
        onAskMaster: @escaping (MessageQuote) -> Void
    ) {
        self.store = store
        self.works = works
        self.initialFilter = initialFilter
        self.onOpenChat = onOpenChat
        self.onOpenTopic = onOpenTopic
        self.onOpenAutomationPlan = onOpenAutomationPlan
        self.onOpenAutomationRun = onOpenAutomationRun
        self.onOpenWorkTask = onOpenWorkTask
        self.onAskMaster = onAskMaster
        let snap = MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
        let resolvedFilter: UnifiedPendingTabFilter = (initialFilter != .all && !snap.filtered(by: initialFilter).isEmpty)
            ? .domain(initialFilter)
            : .domain(.all)
        _activeFilter = State(initialValue: resolvedFilter)
        _viewMode = State(initialValue: snap.totalCount >= 8 ? .list : .swipe)
        _hasSeenPendingItems = State(initialValue: !snap.pending.isEmpty)
    }

    private var hasPresentedChildSheet: Bool {
        snoozeRequest != nil
            || readingReport != nil
            || dispatchWorkTask != nil
            || cancelWorkTarget != nil
            || duplicateWorkTarget != nil
    }

    private var isAnyChildSheetActive: Bool {
        hasPresentedChildSheet || !activeChildSheets.isEmpty
    }

    private func triggerAutoDismiss() {
        guard !didTriggerAutoDismiss else { return }
        didTriggerAutoDismiss = true
        pendingAutoDismissAfterChildSheet = false
        swipeAnimator.resetImmediate()
        dismiss()
    }

    private func handlePendingBecameEmpty() {
        guard hasSeenPendingItems, activeFilter != .snoozed else { return }
        if isAnyChildSheetActive {
            pendingAutoDismissAfterChildSheet = true
        } else {
            triggerAutoDismiss()
        }
    }

    private func handleChildSheetDismissed(_ sheet: UnifiedPendingChildSheet) {
        activeChildSheets.remove(sheet)
        guard pendingAutoDismissAfterChildSheet,
              !isAnyChildSheetActive,
              activeFilter != .snoozed,
              computeSnapshot().pending.isEmpty else {
            return
        }
        triggerAutoDismiss()
    }

    private var showDeviceBadge: Bool {
        store.hostDevices.count > 1
    }

    private func computeSnapshot() -> MasterAttentionSnapshot {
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

    private func visibleItems(in snap: MasterAttentionSnapshot) -> [MasterAttentionItem] {
        let list = snap.filtered(by: domainFilter)
        if list.isEmpty && domainFilter != .all {
            return snap.pending
        }
        return list
    }

    private var motionAnimation: Animation {
        reduceMotion
            ? .easeOut(duration: 0.16)
            : .spring(response: 0.28, dampingFraction: 0.86)
    }

    var body: some View {
        let snap = computeSnapshot()
        let visible = visibleItems(in: snap)
        let blockers = visible.filter(\.isBlocker)
        let asyncItems = visible.filter { !$0.isBlocker }
        let cleanableAsync = asyncItems.filter(\.isBatchCleanable)
        let selectedCleanable = cleanableAsync.filter { selectedIds.contains($0.id) }
        let safeIdx = visible.isEmpty ? 0 : min(max(swipeIndex, 0), visible.count - 1)
        let activeItem = visible.isEmpty ? nil : visible[safeIdx]
        let nextItem = visible.count > 1 ? visible[(safeIdx + 1) % visible.count] : nil

        NavigationStack {
            VStack(spacing: 0) {
                sheetHeader(snapshot: snap, hasVisibleItems: !visible.isEmpty)
                filterRail(snapshot: snap)

                if activeFilter == .snoozed {
                    snoozedListBody(snapshot: snap)
                } else if visible.isEmpty {
                    inboxZeroBody
                } else if viewMode == .swipe {
                    swipeDeckBody(
                        visibleItems: visible,
                        cleanableAsync: cleanableAsync,
                        safeIndex: safeIdx,
                        activeItem: activeItem,
                        nextItem: nextItem
                    )
                } else {
                    batchListBody(
                        blockers: blockers,
                        asyncItems: asyncItems,
                        cleanableAsync: cleanableAsync,
                        selectedCleanable: selectedCleanable
                    )
                }
            }
            .background(LeverTheme.canvas.ignoresSafeArea())
            .toolbar(.hidden, for: .navigationBar)
            .overlay(alignment: .bottom) {
                if activeFilter != .snoozed && viewMode == .list && !selectedCleanable.isEmpty {
                    batchSelectionDock(selectedCleanable: selectedCleanable)
                }
            }
        }
        .onAppear {
            triggerSilentRefresh()
        }
        .onDisappear {
            swipeAnimator.teardown()
        }
        .task(id: "\(activeItem?.id ?? "")|\(nextItem?.id ?? "")|\(viewMode.rawValue)") {
            guard viewMode == .swipe else { return }
            if let activeItem {
                await prefetchDecisionContext(for: activeItem)
            }
            if let nextItem {
                await prefetchDecisionContext(for: nextItem)
            }
        }
        .task(id: expandedListRowId) {
            guard let expandedId = expandedListRowId,
                  let target = visible.first(where: { $0.id == expandedId }) else { return }
            await prefetchDecisionContext(for: target)
        }
        .onChange(of: activeItem?.id) { _, _ in
            swipeAnimator.resetImmediate()
        }
        .onChange(of: snap.pending.map(\.id)) { _, newIds in
            let valid = Set(newIds)
            selectedIds = selectedIds.intersection(valid)
            if let exp = expandedListRowId, !valid.contains(exp) {
                expandedListRowId = nil
            }
            if newIds.isEmpty {
                swipeIndex = 0
                swipeAnimator.resetImmediate()
                handlePendingBecameEmpty()
            } else {
                hasSeenPendingItems = true
                pendingAutoDismissAfterChildSheet = false
                didTriggerAutoDismiss = false
                if case .domain(let f) = activeFilter, f != .all, snap.filtered(by: f).isEmpty {
                    activeFilter = .domain(.all)
                }
                let nextVisibleCount = visibleItems(in: snap).count
                if swipeIndex >= nextVisibleCount {
                    swipeIndex = max(0, nextVisibleCount - 1)
                }
            }
        }
        .sheet(item: $snoozeRequest, onDismiss: {
            handleChildSheetDismissed(.snooze)
        }) { req in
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
            .onAppear { activeChildSheets.insert(.snooze) }
        }
        .sheet(item: $readingReport, onDismiss: {
            handleChildSheetDismissed(.report)
        }) { report in
            NavigationStack {
                ScrollView {
                    MarkdownContentView(text: report.text, foreground: LeverTheme.inkPrimary,
                                        citations: report.citations, enableTextMenu: true)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding()
                }
                .navigationTitle(report.title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .confirmationAction) {
                        Button(L("完成", "Done")) { readingReport = nil }
                    }
                }
            }
            .onAppear { activeChildSheets.insert(.report) }
        }
        .sheet(item: $dispatchWorkTask, onDismiss: {
            handleChildSheetDismissed(.dispatch)
        }) { task in
            if let works {
                DispatchSheet(works: works, task: task)
                    .onAppear { activeChildSheets.insert(.dispatch) }
            }
        }
        .sheet(isPresented: Binding(
            get: { cancelWorkTarget != nil },
            set: { if !$0 { cancelWorkTarget = nil } }
        ), onDismiss: {
            handleChildSheetDismissed(.cancel)
        }) {
            if let target = cancelWorkTarget, let works {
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
                .onAppear { activeChildSheets.insert(.cancel) }
            }
        }
        .sheet(isPresented: Binding(
            get: { duplicateWorkTarget != nil },
            set: { if !$0 { duplicateWorkTarget = nil } }
        ), onDismiss: {
            handleChildSheetDismissed(.duplicate)
        }) {
            if let target = duplicateWorkTarget, let works {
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
                .onAppear { activeChildSheets.insert(.duplicate) }
            }
        }
    }

    // MARK: - Header & Mode Switcher

    private func sheetHeader(snapshot: MasterAttentionSnapshot, hasVisibleItems: Bool) -> some View {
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

            LiquidGlassGroup(spacing: 8) {
                HStack(spacing: 8) {
                    if activeFilter != .snoozed && hasVisibleItems {
                        modeSwitcherPill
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
            }
        }
        .padding(.horizontal, 16)
        .padding(.top, 16)
        .padding(.bottom, 10)
    }

    @ViewBuilder
    private var modeSwitcherPill: some View {
        let pills = HStack(spacing: 2) {
            modeToggleButton(.swipe, icon: "rectangle.stack", title: L("滑卡", "Swipe"))
            modeToggleButton(.list, icon: "checklist", title: L("列表", "List"))
        }
        .padding(2.5)

        if #available(iOS 26.0, *) {
            pills.glassEffect(.regular, in: Capsule())
        } else {
            pills.background(LeverTheme.surfaceInset, in: Capsule())
        }
    }

    private func modeToggleButton(_ mode: UnifiedPendingViewMode, icon: String, title: String) -> some View {
        let active = viewMode == mode
        return Button {
            Haptics.light()
            withAnimation(motionAnimation) {
                viewMode = mode
                swipeAnimator.resetImmediate()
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
                    .lineLimit(1)
                    .fixedSize(horizontal: true, vertical: false)
            }
            .foregroundStyle(active ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
            .padding(.horizontal, 10)
            .frame(height: 27)
            .background(active ? LeverTheme.segmentedThumb : Color.clear, in: Capsule())
            .shadow(color: active ? Color.black.opacity(0.08) : .clear, radius: 3, x: 0, y: 1)
        }
        .buttonStyle(.plain)
    }

    // MARK: - Domain Filter Rail

    private func filterRail(snapshot: MasterAttentionSnapshot) -> some View {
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
                swipeAnimator.resetImmediate()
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

    // MARK: - Mode 1: 120Hz Swipe Card Deck

    private func swipeDeckBody(
        visibleItems: [MasterAttentionItem],
        cleanableAsync: [MasterAttentionItem],
        safeIndex: Int,
        activeItem: MasterAttentionItem?,
        nextItem: MasterAttentionItem?
    ) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                Text(L("左滑已处理 · 右滑延后至明早", "Swipe left to handle · right to snooze"))
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .lineLimit(1)

                Spacer(minLength: 4)

                if cleanableAsync.count >= 2 {
                    LiquidGlassCapsuleButton(
                        title: L("一键清非阻塞 \(cleanableAsync.count)", "Clear \(cleanableAsync.count)"),
                        size: .xs
                    ) {
                        batchClear(cleanableAsync, acceptTriage: false)
                    }
                }
            }
            .frame(minHeight: 32)
            .padding(.horizontal, 16)
            .padding(.bottom, 10)

            ScrollView {
                VStack(spacing: 14) {
                    if let active = activeItem {
                        let canSwipeLeft = canTriggerSwipePrimary(for: active)
                        let canSwipeRight = !active.isBlocker && active.canControl
                        let leftLabel = swipePrimaryLabel(for: active)
                        let leftIcon = swipePrimaryIcon(for: active)
                        let leftThreshold: CGFloat = active.isBlocker ? 112 : 88
                        let _ = swipeAnimator.syncConfiguration(
                            itemId: active.id,
                            canSwipeRight: canSwipeRight,
                            canSwipeLeft: canSwipeLeft,
                            rightThreshold: 88,
                            leftThreshold: leftThreshold,
                            onCommitRight: {
                                let until = MasterDateFormat.tomorrowMorning()
                                applySnooze([active], untilMs: Int64(until.timeIntervalSince1970 * 1000))
                            },
                            onCommitLeft: {
                                triggerSwipePrimaryAction(active)
                            }
                        )

                        // Stationary deck stage: back cards sit cleanly aligned to the card slot's frame,
                        // peeking smoothly at the bottom edge and rising to scale 1.0 as the front card glides away.
                        pendingCardContent(active)
                            .id(active.id)
                            .transition(.identity)
                            .environment(\.leverUseSolidCardButtons, true)
                            .overlay {
                                PendingSwipeActionVeil(
                                    animator: swipeAnimator,
                                    itemId: active.id,
                                    canSwipeLeft: canSwipeLeft,
                                    canSwipeRight: canSwipeRight,
                                    leftLabel: leftLabel,
                                    leftIcon: leftIcon,
                                    leftDisabledLabel: active.canControl
                                        ? L("需在卡片内选择", "Choose on card")
                                        : L("当前离线只读", "Offline read-only"),
                                    rightDisabledLabel: active.isBlocker
                                        ? L("审批不可延后", "Cannot snooze")
                                        : L("当前离线只读", "Offline read-only")
                                )
                            }
                            .modifier(PendingSwipeTransformModifier(animator: swipeAnimator, itemId: active.id, reduceMotion: reduceMotion))
                            .background {
                                if visibleItems.count >= 3 {
                                    RoundedRectangle(cornerRadius: 20, style: .continuous)
                                        .fill(LeverTheme.surfaceElevated)
                                        .overlay(
                                            RoundedRectangle(cornerRadius: 20, style: .continuous)
                                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.75)
                                        )
                                        .modifier(PendingBackCardTransformModifier(
                                            animator: swipeAnimator,
                                            frontItemId: active.id,
                                            baseScale: 0.90,
                                            targetScale: 0.95,
                                            baseOffsetY: 16,
                                            targetOffsetY: 9,
                                            baseOpacity: 0.48,
                                            targetOpacity: 0.78
                                        ))
                                        .allowsHitTesting(false)
                                }

                                if let next = nextItem {
                                    backCardPreview(next)
                                        .modifier(PendingBackCardTransformModifier(
                                            animator: swipeAnimator,
                                            frontItemId: active.id,
                                            baseScale: 0.95,
                                            targetScale: 1.0,
                                            baseOffsetY: 9,
                                            targetOffsetY: 0,
                                            baseOpacity: 0.72,
                                            targetOpacity: 1.0
                                        ))
                                        .allowsHitTesting(false)
                                }
                            }
                            .background(PendingSwipePanHost(animator: swipeAnimator))
                            .padding(.bottom, visibleItems.count >= 3 ? 18 : (visibleItems.count == 2 ? 10 : 0))
                            .padding(.horizontal, 16)
                            .padding(.top, 2)
                    }

                    if visibleItems.count > 1 {
                        swipeDeckStepper(count: visibleItems.count, safeIndex: safeIndex)
                            .padding(.horizontal, 16)
                    }
                }
                .padding(.bottom, 28)
            }
            .scrollIndicators(.hidden)
        }
    }

    /// Clean, opaque full-height preview of the next card sitting behind the front card.
    /// Completely hidden behind the front card at rest except its rounded bottom edge;
    /// cleanly revealed without overlapping text as the front card glides aside.
    private func backCardPreview(_ item: MasterAttentionItem) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .center, spacing: 9) {
                itemAvatar(item, size: 28)
                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 6) {
                        Text(item.agentName)
                            .font(.system(size: 13.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                        badgeCapsule(item.badge, tone: item.badgeTone)
                    }
                    if !item.timeText.isEmpty {
                        Text(item.timeText)
                            .font(.system(size: 11).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                Spacer(minLength: 4)
            }

            Text(item.title)
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)

            if !item.subtitle.isEmpty {
                Text(item.subtitle)
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(3)
            }

            Spacer(minLength: 0)
        }
        .padding(.leading, item.isBlocker ? 16 : 14)
        .padding(.trailing, 14)
        .padding(.vertical, 14)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
        .background(LeverTheme.surfaceElevated, in: RoundedRectangle(cornerRadius: 20, style: .continuous))
        .overlay(alignment: .leading) {
            if item.isBlocker {
                RoundedRectangle(cornerRadius: 2, style: .continuous)
                    .fill(LeverTheme.approvalAmber.opacity(0.75))
                    .frame(width: 3.5)
                    .padding(.vertical, 14)
            }
        }
        .overlay(
            RoundedRectangle(cornerRadius: 20, style: .continuous)
                .strokeBorder(item.isBlocker ? LeverTheme.approvalAmber.opacity(0.28) : LeverTheme.hairlineStrong, lineWidth: 0.75)
        )
    }

    private func swipeDeckStepper(count: Int, safeIndex: Int) -> some View {
        HStack(spacing: 10) {
            LiquidGlassGroup(spacing: 8) {
                HStack(spacing: 8) {
                    LiquidGlassIconButton(
                        systemImage: "chevron.left",
                        accessibilityLabel: L("上一项", "Previous"),
                        size: 34,
                        iconSize: 13
                    ) {
                        swipeAnimator.resetImmediate()
                        withAnimation(motionAnimation) {
                            swipeIndex = (safeIndex - 1 + count) % count
                        }
                    }

                    Text("\(safeIndex + 1) / \(count)")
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
                        swipeAnimator.resetImmediate()
                        withAnimation(motionAnimation) {
                            swipeIndex = (safeIndex + 1) % count
                        }
                    }
                }
            }

            Spacer(minLength: 4)

            LiquidGlassCapsuleButton(title: L("跳过看下一张", "Skip"), size: .sm) {
                swipeAnimator.resetImmediate()
                withAnimation(motionAnimation) {
                    swipeIndex = (safeIndex + 1) % count
                }
            }
        }
    }

    // MARK: - Mode 2: List & Batch Triage

    private func batchListBody(
        blockers: [MasterAttentionItem],
        asyncItems: [MasterAttentionItem],
        cleanableAsync: [MasterAttentionItem],
        selectedCleanable: [MasterAttentionItem]
    ) -> some View {
        let allSelected = !cleanableAsync.isEmpty && selectedCleanable.count == cleanableAsync.count
        return ScrollView {
            LazyVStack(alignment: .leading, spacing: 12) {
                if !cleanableAsync.isEmpty {
                    HStack(spacing: 8) {
                        LiquidGlassCapsuleButton(
                            title: allSelected ? L("取消全选", "Deselect") : L("全选可清项", "Select All"),
                            systemImage: allSelected ? "checkmark.circle.fill" : "circle",
                            size: .xs
                        ) {
                            withAnimation(motionAnimation) {
                                if allSelected {
                                    selectedIds.removeAll()
                                } else {
                                    selectedIds = Set(cleanableAsync.map(\.id))
                                }
                            }
                        }

                        Spacer(minLength: 4)

                        LiquidGlassProminentButton(
                            title: L("一键清非阻塞 (\(cleanableAsync.count))", "Clear Async (\(cleanableAsync.count))"),
                            systemImage: "sparkles",
                            size: .xs
                        ) {
                            batchClear(cleanableAsync, acceptTriage: false)
                        }
                    }
                    .padding(.horizontal, 16)
                }

                if !blockers.isEmpty {
                    sectionHeader(
                        title: L("阻塞审批（逐条确认）", "Blockers (Confirm Individually)"),
                        count: blockers.count,
                        amber: true
                    )
                    ForEach(blockers) { item in
                        pendingCardContent(item)
                            .padding(.horizontal, 16)
                    }
                }

                if !asyncItems.isEmpty {
                    sectionHeader(
                        title: L("自动化与工作（支持多选批量处理）", "Automations & Works (Batch Cleanable)"),
                        count: asyncItems.count,
                        amber: false
                    )
                    ForEach(asyncItems) { item in
                        compactBatchRow(item)
                            .padding(.horizontal, 16)
                    }
                }
            }
            .padding(.top, 4)
            .padding(.bottom, selectedCleanable.isEmpty ? 28 : 96)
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
                            if !isExpanded, let preview = compactRowPreviewText(item), !preview.isEmpty {
                                Text(preview)
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    .lineLimit(1)
                            }
                        }
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if item.canControl && !isExpanded {
                    Button {
                        triggerSwipePrimaryAction(item)
                    } label: {
                        Image(systemName: "checkmark")
                            .font(.system(size: 12, weight: .bold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .frame(width: 28, height: 28)
                            .background(LeverTheme.surfaceInset, in: Circle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(swipePrimaryLabel(for: item))
                }
            }
            .padding(12)

            if isExpanded {
                Divider().overlay(LeverTheme.hairline)
                VStack(alignment: .leading, spacing: 11) {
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

    private func compactRowPreviewText(_ item: MasterAttentionItem) -> String? {
        switch item.kind {
        case .automationRun(_, _, let run, _, _, _):
            if let firstFinding = run.reportItems?.first, !firstFinding.isEmpty {
                return firstFinding
            }
            return item.subtitle
        default:
            return item.subtitle
        }
    }

    private func batchSelectionDock(selectedCleanable: [MasterAttentionItem]) -> some View {
        let hasTriageWork = selectedCleanable.contains { item in
            switch item.kind {
            case .workTask(_, let reason, _, _, _):
                return reason == .unconfirmed
            case .automationRun(let deviceId, _, let run, _, _, _):
                return item.allAutomationRuns(primary: run).contains { works?.hasPendingRunWorkItems(deviceId, $0) == true }
            default:
                return false
            }
        }

        let bar = HStack(spacing: 8) {
            Text(L("已选 \(selectedCleanable.count)", "\(selectedCleanable.count) selected"))
                .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(LeverTheme.inkPrimary)

            Spacer(minLength: 4)

            LiquidGlassGroup(spacing: 6) {
                HStack(spacing: 6) {
                    if hasTriageWork {
                        LiquidGlassProminentButton(title: L("采纳", "Accept"), systemImage: "checkmark", size: .xs) {
                            batchClear(selectedCleanable, acceptTriage: true)
                        }
                    }

                    LiquidGlassCapsuleButton(title: L("延后", "Snooze"), systemImage: "alarm", size: .xs) {
                        snoozeRequest = UnifiedSnoozeRequest(
                            title: L("批量延后 \(selectedCleanable.count) 项", "Snooze \(selectedCleanable.count) Items"),
                            currentSnoozedUntil: nil,
                            items: selectedCleanable,
                            snoozedEntry: nil,
                            onApplied: { selectedIds.removeAll() }
                        )
                    }

                    LiquidGlassCapsuleButton(title: L("标为已处理", "Clear"), systemImage: "tray.and.arrow.down", size: .xs) {
                        batchClear(selectedCleanable, acceptTriage: false)
                    }
                }
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)

        return Group {
            if #available(iOS 26.0, *) {
                bar
                    .glassEffect(.regular.interactive(), in: Capsule())
                    .shadow(color: Color.black.opacity(0.14), radius: 14, x: 0, y: 6)
            } else {
                bar
                    .background(LeverTheme.surfaceElevated.opacity(0.97), in: Capsule())
                    .overlay(Capsule().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75))
                    .shadow(color: Color.black.opacity(0.18), radius: 14, x: 0, y: 6)
            }
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 14)
        .transition(.move(edge: .bottom).combined(with: .opacity))
    }

    // MARK: - Snoozed View

    private func snoozedListBody(snapshot: MasterAttentionSnapshot) -> some View {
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
                            LiquidGlassGroup(spacing: 6) {
                                HStack(spacing: 6) {
                                    LiquidGlassCapsuleButton(title: L("调时", "Time"), size: .xs) {
                                        let currentTs: Int64? = {
                                            switch entry.source {
                                            case .automationRun(let deviceId, let run, _):
                                                if let serverTs = run.snoozedUntil, serverTs > 0 { return serverTs }
                                                if let local = store.masterSnoozedAutomations["\(deviceId):\(run.id)"] {
                                                    return Int64(local.timeIntervalSince1970 * 1000)
                                                }
                                                return nil
                                            case .workTask(let task):
                                                return task.taskSnoozedUntil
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

            if !didTriggerAutoDismiss {
                Text(L("审批、自动化与工作待处理均已同步清空，底部悬浮胶囊也会自动收起。", "Approvals, automations, and work items are all clear across Desktop and Mobile."))
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 28)

                LiquidGlassGroup(spacing: 10) {
                    HStack(spacing: 10) {
                        LiquidGlassProminentButton(title: L("完成", "Done"), size: .sm) {
                            dismiss()
                        }
                        if let master = MasterAgentIdentity.findMasterRow(in: store.cachedFeedRows) {
                            LiquidGlassCapsuleButton(title: L("和 Lever 对话", "Chat with Lever"), systemImage: "message", size: .sm) {
                                dismiss()
                                let canonical = store.defaultSendChat(deviceId: master.device.id, agentId: master.agentId)
                                onOpenChat(ChatRoute(
                                    deviceId: master.device.id,
                                    agentId: master.agentId,
                                    chatId: canonical?.chatId,
                                    isPrivate: canonical?.isPrivate ?? false,
                                    initialTopicId: nil
                                ))
                            }
                        }
                    }
                }
                .padding(.top, 4)
            }
            Spacer(minLength: 48)
        }
        .frame(maxWidth: .infinity)
    }

    // MARK: - Unified Decision Card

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
            VStack(alignment: .leading, spacing: 8) {
                if let topicTitle = reqItem.topicTitle?.trimmingCharacters(in: .whitespacesAndNewlines), !topicTitle.isEmpty {
                    metaChip(icon: "bubble.left.and.text.bubble.right", text: topicTitle)
                }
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

        case .script(let scriptItem):
            scriptCardBody(item: item, scriptItem: scriptItem, disabled: disabled)

        case .automationRun(let deviceId, _, let run, let plan, _, _):
            automationCardBody(item: item, deviceId: deviceId, run: run, plan: plan, disabled: disabled)

        case .workTask(let task, let reason, _, _, _):
            workTaskCardBody(item: item, task: task, reason: reason, disabled: disabled)
        }
    }

    // MARK: - Rich Script Card Body

    private func scriptCardBody(
        item: MasterAttentionItem,
        scriptItem: LeverStore.PendingScriptDecisionItem,
        disabled: Bool
    ) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            if let ref = scriptItem.decision.ref, !ref.isEmpty {
                metaChip(icon: "terminal", text: ref)
            }

            Text(item.title)
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)

            if !item.subtitle.isEmpty {
                VStack(alignment: .leading, spacing: 0) {
                    ExpandableDecisionMarkdownView(text: item.subtitle, collapsedHeight: 180)
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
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
                            VStack(alignment: .leading, spacing: 2) {
                                Text(isArmed ? L("再次点击确认：\(opt.label)", "Tap again to confirm: \(opt.label)") : opt.label)
                                    .font(.system(size: 13.5, weight: .semibold))
                                    .foregroundStyle(isDanger ? LeverTheme.unreadRed : LeverTheme.inkPrimary)
                                if let desc = opt.description, !desc.isEmpty {
                                    Text(desc)
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .lineLimit(2)
                                }
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.horizontal, 12)
                            .padding(.vertical, 9)
                            .background(
                                isDanger ? LeverTheme.unreadRed.opacity(0.10) : LeverTheme.surfaceInset,
                                in: RoundedRectangle(cornerRadius: 12, style: .continuous)
                            )
                        }
                        .buttonStyle(.plain)
                        .disabled(disabled)
                    }
                }
            } else {
                LiquidGlassGroup(spacing: 8) {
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
        }
    }

    // MARK: - Rich Automation Card Body

    private func automationCardBody(
        item: MasterAttentionItem,
        deviceId: String,
        run: AutomationRun,
        plan: Automation?,
        disabled: Bool
    ) -> some View {
        let allRuns = item.allAutomationRuns(primary: run)
        let hasFollowUp = (run.replyCount ?? 0) > 0
            || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
        let effectiveStatus = (hasFollowUp ? run.latestStatus : nil) ?? run.status
        let effectiveError = (hasFollowUp ? run.latestError : run.error)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let isFailed = effectiveStatus == "failed" || !effectiveError.isEmpty
        let linkedIssues = resolveLinkedTriageIssues(deviceId: deviceId, runs: allRuns)
        let hasProposals = !linkedIssues.isEmpty

        let targetRunId = targetDecisionRunId(for: item)
        let liveRecord = targetRunId.flatMap { runContextLoader.record(deviceId: deviceId, runId: $0) }
        let isFetchingLive = targetRunId.map { runContextLoader.isLoading(deviceId: deviceId, runId: $0) } ?? false
        let liveReply = liveRecord.flatMap { PendingRunContextLoader.extractAssistantReply(from: $0) }
        let liveNotifications = liveRecord?.notifications ?? []
        let hasLiveContent = (liveReply != nil) || !liveNotifications.isEmpty

        let triggerLabel: String = {
            switch run.trigger {
            case "event": return L("事件触发", "Event")
            case "manual": return L("手动触发", "Manual")
            default: return L("定时巡检", "Scheduled")
            }
        }()

        return VStack(alignment: .leading, spacing: 10) {
            Text(item.title)
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize(horizontal: false, vertical: true)

            // Context Metadata Chips
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    metaChip(icon: run.trigger == "event" ? "bolt" : "clock", text: triggerLabel)
                    if allRuns.count > 1 {
                        metaChip(icon: "square.stack", text: L("合并 \(allRuns.count) 次运行", "\(allRuns.count) runs"))
                    }
                    if let replies = run.replyCount, replies > 0 {
                        metaChip(icon: "arrow.turn.down.right", text: L("已跟进 \(replies) 轮", "\(replies) follow-up"))
                    }
                    if let scopePath = run.scopePath, !scopePath.isEmpty {
                        let folder = URL(fileURLWithPath: scopePath).lastPathComponent
                        metaChip(icon: "folder", text: folder.isEmpty ? scopePath : folder)
                    }
                    if let eventCount = run.eventCount, eventCount > 1 {
                        metaChip(icon: "tray.full", text: L("\(eventCount) 条事件", "\(eventCount) events"))
                    }
                }
            }

            // Error callout if failed
            if !effectiveError.isEmpty {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 12, weight: .semibold))
                        .foregroundStyle(LeverTheme.unreadRed)
                        .padding(.top, 1.5)
                    Text(effectiveError)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.unreadRed)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.unreadRed.opacity(0.10), in: RoundedRectangle(cornerRadius: 11, style: .continuous))
            }

            // Rich Decision Context Surface: Live full report + interactive notifications,
            // or immediate local summary + full findings list while loading / offline.
            if hasLiveContent {
                VStack(alignment: .leading, spacing: 9) {
                    HStack(spacing: 6) {
                        Image(systemName: "doc.text")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                        Text(hasFollowUp ? L("最新一轮回复", "Latest Round") : L("本次执行内容", "Run Output"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                        if let ts = liveRecord?.finishedAt ?? liveRecord?.createdAt {
                            let compact = LeverDate.compact(ts)
                            if !compact.isEmpty {
                                Text(compact)
                                    .font(.system(size: 11).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                            }
                        }
                    }

                    if let reply = liveReply {
                        ExpandableDecisionMarkdownView(
                            text: reply.text,
                            citations: reply.citations,
                            collapsedHeight: 220,
                            openReport: !disabled && !isFailed && !hasProposals && effectiveStatus == "completed"
                                && (run.pendingNotificationRunId ?? "").isEmpty && run.execution?.resultSequence != nil
                                ? {
                                    readingReport = PendingReport(id: item.id, title: item.title, text: reply.text, citations: reply.citations)
                                    readReport(deviceId, run, item: item)
                                } : nil
                        )
                    }

                    if !liveNotifications.isEmpty, let rec = liveRecord, let runId = targetRunId {
                        RunNotificationsListView(
                            items: liveNotifications,
                            highlightedNoticeId: store.highlightedNoticeId,
                            canInteract: item.canControl,
                            readOnlyHint: item.canControl ? nil : L("当前只读，暂不可操作", "Read-only"),
                            onCopy: { text in
                                UIPasteboard.general.string = text
                                Haptics.light()
                                store.showBanner(L("已复制通知内容", "Copied"))
                            },
                            onAct: { actItems, globalNote in
                                let dismissed = try await store.actOnRunNotifications(
                                    deviceId: deviceId,
                                    chatId: rec.chatId ?? run.execution?.chatId ?? "",
                                    isPrivate: rec.isPrivate,
                                    runId: runId,
                                    items: actItems,
                                    note: globalNote
                                )
                                await runContextLoader.loadIfNeeded(store: store, deviceId: deviceId, runId: runId, force: true)
                                if let works {
                                    await works.refreshAutomations(deviceId)
                                }
                                return dismissed
                            },
                            onFeedback: { msg in
                                store.showBanner(msg)
                            }
                        )
                    }
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            } else {
                // Immediate offline / pre-hydration decision details
                if !item.subtitle.isEmpty
                    && item.subtitle != item.title
                    && item.subtitle != effectiveError
                    && item.subtitle != run.reportItems?.first {
                    Text(item.subtitle)
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .fixedSize(horizontal: false, vertical: true)
                }

                if let findings = run.reportItems, !findings.isEmpty {
                    VStack(alignment: .leading, spacing: 7) {
                        HStack(spacing: 5) {
                            Image(systemName: "list.bullet.rectangle")
                                .font(.system(size: 11, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text(L("关键发现（\(findings.count)）", "Key Findings (\(findings.count))"))
                                .font(.system(size: 11.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Spacer()
                            if isFetchingLive {
                                ProgressView()
                                    .controlSize(.mini)
                                    .tint(LeverTheme.inkTertiary)
                            }
                        }

                        VStack(alignment: .leading, spacing: 6) {
                            ForEach(Array(findings.enumerated()), id: \.offset) { _, finding in
                                HStack(alignment: .top, spacing: 7) {
                                    Circle()
                                        .fill(LeverTheme.inkTertiary)
                                        .frame(width: 4.5, height: 4.5)
                                        .padding(.top, 6)
                                    Text(finding)
                                        .font(.system(size: 13))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .fixedSize(horizontal: false, vertical: true)
                                }
                            }
                        }
                    }
                    .padding(11)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                } else if isFetchingLive {
                    HStack(spacing: 7) {
                        ProgressView()
                            .controlSize(.mini)
                            .tint(LeverTheme.inkTertiary)
                        Text(L("正在加载执行内容…", "Loading run output…"))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .padding(.vertical, 4)
                }
            }

            // Linked Triage Proposals (exact list so user knows what Accept will promote)
            if !linkedIssues.isEmpty {
                VStack(alignment: .leading, spacing: 7) {
                    HStack(spacing: 5) {
                        Image(systemName: "checklist")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.approvalAmber)
                        Text(L("待采纳提案（\(linkedIssues.count)）", "Proposed Tasks (\(linkedIssues.count))"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.approvalAmber)
                        Spacer()
                    }
                    ForEach(linkedIssues.prefix(4)) { issue in
                        HStack(alignment: .top, spacing: 7) {
                            Image(systemName: "sparkles")
                                .font(.system(size: 10.5, weight: .semibold))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .padding(.top, 2.5)
                            VStack(alignment: .leading, spacing: 2) {
                                Text(issue.title)
                                    .font(.system(size: 13, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .fixedSize(horizontal: false, vertical: true)
                                if let summary = (issue.summary ?? issue.body)?.trimmingCharacters(in: .whitespacesAndNewlines),
                                   !summary.isEmpty, summary != issue.title {
                                    Text(summary)
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .lineLimit(2)
                                }
                            }
                        }
                    }
                    if linkedIssues.count > 4 {
                        Text(L("另有 \(linkedIssues.count - 4) 条提案", "+\(linkedIssues.count - 4) more proposals"))
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.approvalAmberSoft.opacity(0.65), in: RoundedRectangle(cornerRadius: 13, style: .continuous))
                .overlay(
                    RoundedRectangle(cornerRadius: 13, style: .continuous)
                        .strokeBorder(LeverTheme.approvalAmber.opacity(0.24), lineWidth: 0.6)
                )
            }

            // Deliverable Artifacts: PRs & Diff Stats
            if (run.changeSummary?.files ?? 0) > 0 || !(run.pullRequests ?? []).isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    if let prs = run.pullRequests, !prs.isEmpty {
                        ForEach(prs, id: \.number) { pr in
                            let url = URL(string: "https://github.com/\(pr.repository)/pull/\(pr.number)")
                            HStack(spacing: 6) {
                                Image(systemName: "arrow.triangle.pull")
                                    .font(.system(size: 11.5, weight: .semibold))
                                    .foregroundStyle(LeverTheme.runningEmerald)
                                Text("PR #\(pr.number) · \(pr.label?.isEmpty == false ? pr.label! : pr.repository)")
                                    .font(.system(size: 12.5, weight: .medium))
                                    .foregroundStyle(LeverTheme.inkPrimary)
                                    .lineLimit(1)
                                Spacer(minLength: 4)
                                if let url {
                                    Link(destination: url) {
                                        Image(systemName: "arrow.up.right")
                                            .font(.system(size: 11, weight: .semibold))
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                    }
                                }
                            }
                            .padding(.horizontal, 10)
                            .padding(.vertical, 7)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                        }
                    }

                    if let changes = run.changeSummary, changes.files > 0 {
                        HStack(spacing: 6) {
                            Image(systemName: "doc.text.magnifyingglass")
                                .font(.system(size: 11.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkSecondary)
                            Text(L("\(changes.files) 个文件改动", "\(changes.files) files changed"))
                                .font(.system(size: 12.5, weight: .medium))
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Spacer(minLength: 4)
                            HStack(spacing: 5) {
                                Text("+\(changes.additions)")
                                    .foregroundStyle(LeverTheme.runningEmerald)
                                Text("-\(changes.deletions)")
                                    .foregroundStyle(LeverTheme.unreadRed)
                            }
                            .font(.system(size: 12, weight: .semibold).monospacedDigit())
                        }
                        .padding(.horizontal, 10)
                        .padding(.vertical, 7)
                        .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                }
            }

            // Optional Event Payload Preview
            if let payload = run.eventPayload, !payload.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                let isOpen = expandedPayloadIds.contains(item.id)
                VStack(alignment: .leading, spacing: 6) {
                    Button {
                        Haptics.light()
                        withAnimation(motionAnimation) {
                            if isOpen {
                                expandedPayloadIds.remove(item.id)
                            } else {
                                expandedPayloadIds.insert(item.id)
                            }
                        }
                    } label: {
                        HStack(spacing: 4) {
                            Image(systemName: isOpen ? "chevron.down" : "chevron.right")
                                .font(.system(size: 10, weight: .semibold))
                            Text(L("查看触发事件数据", "Event Payload"))
                                .font(.system(size: 12, weight: .medium))
                        }
                        .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .buttonStyle(.plain)

                    if isOpen {
                        Text(formatJSONPreview(payload))
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(9)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
                    }
                }
            }

            // Action Bar
            LiquidGlassGroup(spacing: 7) {
                HStack(spacing: 7) {
                    if isFailed {
                        LiquidGlassProminentButton(title: L("重跑", "Retry"), systemImage: "arrow.clockwise", size: .sm, fullWidth: true) {
                            retryAutomationRun(item: item, deviceId: deviceId, run: run)
                        }
                        .disabled(disabled)
                        LiquidGlassCapsuleButton(title: L("忽略", "Dismiss"), size: .sm) {
                            markAutomationDone(
                                item: item,
                                deviceId: deviceId,
                                runs: allRuns,
                                acceptLinked: false,
                                dismissLinked: hasProposals,
                                label: L("已忽略", "Dismissed")
                            )
                        }
                        .disabled(disabled)
                    } else if hasProposals {
                        LiquidGlassProminentButton(title: L("采纳提案", "Accept"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            markAutomationDone(
                                item: item,
                                deviceId: deviceId,
                                runs: allRuns,
                                acceptLinked: true,
                                dismissLinked: false,
                                label: L("已采纳提案", "Accepted")
                            )
                        }
                        .disabled(disabled)
                        LiquidGlassCapsuleButton(title: L("忽略", "Dismiss"), size: .sm) {
                            markAutomationDone(
                                item: item,
                                deviceId: deviceId,
                                runs: allRuns,
                                acceptLinked: false,
                                dismissLinked: true,
                                label: L("已忽略", "Dismissed")
                            )
                        }
                        .disabled(disabled)
                    } else {
                        LiquidGlassProminentButton(title: L("标为已阅", "Mark Read"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            markAutomationDone(
                                item: item,
                                deviceId: deviceId,
                                runs: allRuns,
                                acceptLinked: false,
                                dismissLinked: false,
                                label: L("已标为已阅", "Marked read")
                            )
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
        }
    }

    // MARK: - Rich Work Task Card Body

    private func workTaskCardBody(
        item: MasterAttentionItem,
        task: BoardTask,
        reason: InboxReason,
        disabled: Bool
    ) -> some View {
        let priorityInfo = formatPriorityPill(task.priority)
        let deadlineInfo = formatDeadlinePill(task)
        let trimmedBody = task.body.trimmingCharacters(in: .whitespacesAndNewlines)
        let trimmedNote = task.localNote.trimmingCharacters(in: .whitespacesAndNewlines)
        let targetRunId = targetDecisionRunId(for: item)
        let liveRecord = targetRunId.flatMap { runContextLoader.record(deviceId: task.deviceId, runId: $0) }
        let liveReply = liveRecord.flatMap { PendingRunContextLoader.extractAssistantReply(from: $0) }
        let isFetchingLive = targetRunId.map { runContextLoader.isLoading(deviceId: task.deviceId, runId: $0) } ?? false

        return VStack(alignment: .leading, spacing: 10) {
            if priorityInfo != nil || deadlineInfo != nil || !task.project.isEmpty || !task.reference.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 6) {
                        if let p = priorityInfo {
                            badgeCapsule(p.label, tone: p.tone)
                        }
                        if let d = deadlineInfo {
                            badgeCapsule(d.label, tone: d.overdue ? .danger : .attention)
                        }
                        if !task.project.isEmpty {
                            metaChip(icon: "folder", text: task.project)
                        }
                        if !task.reference.isEmpty {
                            metaChip(icon: "link", text: task.reference)
                        }
                    }
                }
            }

            Text(item.title)
                .font(.system(size: 15.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize(horizontal: false, vertical: true)

            if !trimmedBody.isEmpty {
                VStack(alignment: .leading, spacing: 0) {
                    ExpandableDecisionMarkdownView(text: trimmedBody, collapsedHeight: 170)
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            }

            if !trimmedNote.isEmpty && trimmedNote != trimmedBody {
                HStack(alignment: .top, spacing: 7) {
                    Image(systemName: "note.text")
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.top, 2)
                    Text(trimmedNote)
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset.opacity(0.75), in: RoundedRectangle(cornerRadius: 11, style: .continuous))
            }

            if let reply = liveReply {
                VStack(alignment: .leading, spacing: 7) {
                    HStack(spacing: 5) {
                        Image(systemName: "checkmark.bubble")
                            .font(.system(size: 11, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Text(reason == .review ? L("Agent 执行交付", "Agent Deliverable") : L("最近执行进展", "Latest Execution"))
                            .font(.system(size: 11.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Spacer()
                    }
                    ExpandableDecisionMarkdownView(text: reply.text, citations: reply.citations, collapsedHeight: 190)
                }
                .padding(11)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 13, style: .continuous))
            } else if isFetchingLive {
                HStack(spacing: 7) {
                    ProgressView()
                        .controlSize(.mini)
                        .tint(LeverTheme.inkTertiary)
                    Text(L("正在加载执行结果…", "Loading execution output…"))
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            } else if trimmedBody.isEmpty && trimmedNote.isEmpty && !item.subtitle.isEmpty {
                Text(item.subtitle)
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            if reason == .unconfirmed {
                let preferredAgentId = works?.preferredAgentId(for: task)
                let preferredAgentName = preferredAgentId.flatMap { works?.agentRecord(task.deviceId, $0)?.title } ?? "Agent"

                VStack(spacing: 8) {
                    LiquidGlassGroup(spacing: 7) {
                        HStack(spacing: 7) {
                            if let agentId = preferredAgentId, item.isOnline, works != nil {
                                LiquidGlassProminentButton(
                                    title: L("让 \(preferredAgentName) 出方案", "Plan with \(preferredAgentName)"),
                                    systemImage: "sparkles",
                                    size: .sm,
                                    fullWidth: true
                                ) {
                                    dispatchWorkTaskPlanOrDirect(item: item, task: task, agentId: agentId, mode: "plan")
                                }
                                .disabled(disabled)
                            } else {
                                LiquidGlassProminentButton(title: L("纳入需求列表", "Accept"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                                    mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入需求列表", "Accepted"))
                                }
                                .disabled(disabled)
                            }

                            Menu {
                                if let agentId = preferredAgentId, item.isOnline, works != nil {
                                    Button {
                                        dispatchWorkTaskPlanOrDirect(item: item, task: task, agentId: agentId, mode: nil)
                                    } label: {
                                        Label(L("跳过方案，直接执行", "Skip Plan & Execute"), systemImage: "play.fill")
                                    }
                                }
                                Button {
                                    mutateWorkTask(item: item, task: task, action: "accept", label: L("已纳入需求列表", "Accepted"))
                                } label: {
                                    Label(L("仅纳入需求列表", "Accept to List Only"), systemImage: "checklist")
                                }
                                if item.isOnline && works != nil {
                                    Button {
                                        dispatchWorkTask = task
                                    } label: {
                                        Label(L("选择 Agent / 模型派发…", "Choose Agent / Model…"), systemImage: "paperplane")
                                    }
                                }
                            } label: {
                                PendingCardOverflowMenuGlyph()
                            }
                            .disabled(disabled)
                            .opacity(disabled ? 0.45 : 1)
                        }
                    }

                    LiquidGlassGroup(spacing: 6) {
                        HStack(spacing: 6) {
                            if task.canSnooze {
                                LiquidGlassCapsuleButton(title: L("延后", "Defer"), systemImage: "alarm", size: .xs, fullWidth: true) {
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
                            LiquidGlassCapsuleButton(title: L("标重复", "Duplicate"), systemImage: "doc.on.doc", size: .xs, fullWidth: true) {
                                duplicateWorkTarget = (item, task)
                            }
                            .disabled(disabled)

                            LiquidGlassCapsuleButton(title: L("取消", "Cancel"), systemImage: "nosign", size: .xs, role: .destructive, fullWidth: true) {
                                cancelWorkTarget = (item, task)
                            }
                            .disabled(disabled)
                        }
                    }
                }
            } else {
                LiquidGlassGroup(spacing: 7) {
                    HStack(spacing: 7) {
                        LiquidGlassProminentButton(title: L("确认完成", "Done"), systemImage: "checkmark", size: .sm, fullWidth: true) {
                            completeWorkTask(item: item, task: task)
                        }
                        .disabled(disabled)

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
    }

    private func dispatchWorkTaskPlanOrDirect(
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

        let anim = motionAnimation
        withAnimation(anim) {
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
                withAnimation(anim) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
            }
        }
    }

    // MARK: - Utility Footer & Decision Helpers

    private func cardUtilityFooter(_ item: MasterAttentionItem) -> some View {
        HStack(spacing: 8) {
            Button {
                Haptics.light()
                let quote = MessageQuote(
                    runId: item.id,
                    role: "assistant",
                    author: item.quoteAuthor,
                    text: richQuoteText(for: item)
                )
                dismiss()
                onAskMaster(quote)
            } label: {
                HStack(spacing: 4) {
                    Image(systemName: "sparkles")
                        .font(.system(size: 11, weight: .semibold))
                    Text(L("问 Lever", "Ask Lever"))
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

    private func richQuoteText(for item: MasterAttentionItem) -> String {
        switch item.kind {
        case .automationRun(_, _, let run, _, _, _):
            if let findings = run.reportItems, !findings.isEmpty {
                let joined = findings.joined(separator: "；")
                return String("\(item.title) — \(joined)".prefix(280))
            }
            return item.quoteText
        default:
            return item.quoteText
        }
    }

    private func targetDecisionRunId(for item: MasterAttentionItem) -> String? {
        guard item.isOnline else { return nil }
        switch item.kind {
        case .automationRun(_, _, let run, _, _, _):
            if let pending = run.pendingNotificationRunId, !pending.isEmpty { return pending }
            let hasFollowUp = (run.replyCount ?? 0) > 0
                || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
            if hasFollowUp, let latest = run.latestRunId, !latest.isEmpty { return latest }
            if let execId = run.execution?.runId, !execId.isEmpty { return execId }
            return nil
        case .workTask(let task, _, _, _, _):
            if let execId = task.execution?.runId, !execId.isEmpty { return execId }
            return nil
        case .request, .script:
            return nil
        }
    }

    private func prefetchDecisionContext(for item: MasterAttentionItem) async {
        guard let runId = targetDecisionRunId(for: item) else { return }
        await runContextLoader.loadIfNeeded(store: store, deviceId: item.deviceId, runId: runId)
    }

    private func resolveLinkedTriageIssues(deviceId: String, runs: [AutomationRun]) -> [Issue] {
        guard let works else { return [] }
        var seen: Set<String> = []
        var out: [Issue] = []
        for run in runs {
            for wid in run.workItemIds ?? [] where seen.insert(wid).inserted {
                guard let issue = works.workItem(deviceId, wid),
                      !issue.done,
                      issue.archived != true else { continue }
                let wf = works.workflow(deviceId, wid)
                let ex = works.execution(deviceId, wid)
                if wf?.accepted != true && wf?.closed != true && ex == nil {
                    out.append(issue)
                }
            }
        }
        return out
    }

    private func metaChip(icon: String, text: String) -> some View {
        HStack(spacing: 4) {
            Image(systemName: icon)
                .font(.system(size: 10, weight: .semibold))
                .foregroundStyle(LeverTheme.inkTertiary)
            Text(text)
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .lineLimit(1)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 3.5)
        .background(LeverTheme.surfaceInset, in: Capsule())
    }

    private func formatPriorityPill(_ raw: String) -> (label: String, tone: MasterAttentionBadgeTone)? {
        switch raw.lowercased() {
        case "urgent": return (L("紧急", "Urgent"), .danger)
        case "high": return (L("高优先级", "High"), .attention)
        case "medium": return (L("中优先级", "Medium"), .neutral)
        case "low": return (L("低优先级", "Low"), .neutral)
        default: return nil
        }
    }

    private func formatDeadlinePill(_ task: BoardTask) -> (label: String, overdue: Bool)? {
        if let dueAt = task.dueAt, dueAt > 0 {
            let dueDate = Date(timeIntervalSince1970: TimeInterval(dueAt) / 1000.0)
            let diffSec = dueDate.timeIntervalSinceNow
            let short = MasterDateFormat.shortDateTime(dueDate)
            if diffSec < 0 {
                let hours = max(1, Int(round(abs(diffSec) / 3600)))
                return (L("已逾期 \(hours)h · \(short)", "Overdue \(hours)h"), true)
            }
            let hours = max(1, Int(round(diffSec / 3600)))
            if hours <= 24 {
                return (L("剩 \(hours)h · \(short)", "Due in \(hours)h"), hours <= 4)
            }
            return (L("截止 \(short)", "Due \(short)"), false)
        }
        if let dueStr = task.dueDate, !dueStr.isEmpty {
            return (L("截止 \(dueStr)", "Due \(dueStr)"), false)
        }
        return nil
    }

    private static let jsonPreviewCache: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 48
        return c
    }()

    private func formatJSONPreview(_ raw: String) -> String {
        let key = raw as NSString
        if let hit = Self.jsonPreviewCache.object(forKey: key) {
            return hit as String
        }
        guard let data = raw.data(using: .utf8),
              let obj = try? JSONSerialization.jsonObject(with: data),
              let pretty = try? JSONSerialization.data(withJSONObject: obj, options: [.prettyPrinted, .sortedKeys]),
              let str = String(data: pretty, encoding: .utf8) else {
            return raw
        }
        Self.jsonPreviewCache.setObject(str as NSString, forKey: key)
        return str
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

    private func canTriggerSwipePrimary(for item: MasterAttentionItem) -> Bool {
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

    private func swipePrimaryLabel(for item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request, .script:
            return L("允许", "Allow")
        case .automationRun(let deviceId, _, let run, _, _, _):
            let isFailed = (run.latestStatus ?? run.status) == "failed" || !(run.latestError ?? run.error ?? "").isEmpty
            if isFailed { return L("标为已处理", "Handled") }
            if !resolveLinkedTriageIssues(deviceId: deviceId, runs: item.allAutomationRuns(primary: run)).isEmpty {
                return L("采纳提案", "Accept")
            }
            return L("标为已阅", "Mark Read")
        case .workTask(_, let reason, _, _, _):
            return reason == .unconfirmed ? L("收下待办", "Accept") : L("标为完成", "Complete")
        }
    }

    private func swipePrimaryIcon(for item: MasterAttentionItem) -> String {
        switch item.kind {
        case .request, .script:
            return "checkmark"
        case .automationRun:
            return "checkmark"
        case .workTask(_, let reason, _, _, _):
            return reason == .unconfirmed ? "tray.and.arrow.down.fill" : "checkmark"
        }
    }

    private func triggerSwipePrimaryAction(_ item: MasterAttentionItem) {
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
            let allRuns = item.allAutomationRuns(primary: run)
            let hasProposals = !resolveLinkedTriageIssues(deviceId: deviceId, runs: allRuns).isEmpty
            markAutomationDone(
                item: item,
                deviceId: deviceId,
                runs: allRuns,
                acceptLinked: hasProposals,
                dismissLinked: false,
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

        let anim = motionAnimation
        store.markMasterOptimisticDismissed(item.id)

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
                withAnimation(anim) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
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
        let anim = motionAnimation
        store.markMasterOptimisticDismissed(item.id)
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
                withAnimation(anim) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
            }
        }
    }

    private func retryAutomationRun(item: MasterAttentionItem, deviceId: String, run: AutomationRun) {
        guard let works else { return }
        guard submittingIds.insert(item.id).inserted else { return }
        errorById[item.id] = nil
        Haptics.light()
        let anim = motionAnimation
        store.markMasterOptimisticDismissed(item.id)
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
                withAnimation(anim) {
                    store.clearMasterOptimisticDismissed(item.id)
                }
                errorById[item.id] = error.localizedDescription
                store.showBanner(error.localizedDescription, actionLabel: nil, duration: 4.0, tone: .error, action: nil)
            }
        }
    }

    private func readReport(_ deviceId: String, _ run: AutomationRun, item: MasterAttentionItem) {
        guard let works, run.execution?.reportState == "unread",
              let runId = targetDecisionRunId(for: item), let sequence = run.execution?.resultSequence else { return }
        Task { @MainActor in
            let path = "/tasks/automation-runs/\(run.id)/read"
            var receipt: [String: JSONValue] = ["runId": .string(runId), "sequence": .int(sequence)]
            do {
                try await works.perform(deviceId, "POST", path, body: receipt)
                await works.refreshAutomations(deviceId)
                if works.automations[deviceId]?.runs.first(where: { $0.id == run.id })?.execution?.reportState == "read" {
                    store.recordMasterResolved(id: item.id, domain: .automation, agentName: item.agentName,
                                               title: item.title, summary: L("已读", "Read"))
                    receipt["keep"] = .bool(true)
                    let keep = receipt
                    store.showBanner(L("已读", "Read"), actionLabel: L("稍后再看", "Read later"), duration: 7) {
                        Task { @MainActor in
                            do { try await works.perform(deviceId, "POST", path, body: keep) }
                            catch { store.showBanner(error.localizedDescription) }
                        }
                    }
                }
            } catch { store.showBanner(error.localizedDescription) }
        }
    }

    private func markAutomationDone(
        item: MasterAttentionItem,
        deviceId: String,
        runs: [AutomationRun],
        acceptLinked: Bool,
        dismissLinked: Bool,
        label: String
    ) {
        guard let works, !runs.isEmpty else { return }
        Haptics.light()
        let entries = runs.map { (device: deviceId, run: $0) }
        works.setAutomationRunsDone(
            entries,
            done: true,
            acceptLinkedIssues: acceptLinked,
            dismissLinkedIssues: dismissLinked
        )
        store.unsnoozeMasterAutomations(deviceId: deviceId, runIds: runs.map(\.id))
        store.recordMasterResolved(
            id: item.id,
            domain: .automation,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        let anim = motionAnimation
        store.showBanner(label, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(anim) {
                works.setAutomationRunsDone(entries, done: false)
            }
            store.showBanner(L("已撤销", "Undone"))
        }
    }

    private func mutateWorkTask(item: MasterAttentionItem, task: BoardTask, action: String, label: String) {
        guard let works else { return }
        Haptics.light()
        works.applyWorkflowWithUndo(task, action: action)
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
        works.setDone(task, true)
        store.recordMasterResolved(
            id: item.id,
            domain: .works,
            agentName: item.agentName,
            title: item.title,
            summary: label
        )
        let anim = motionAnimation
        store.showBanner(label, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(anim) {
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
                for r in item.allAutomationRuns(primary: run) {
                    autoEntries.append((device: deviceId, run: r))
                }
            case .workTask(let task, _, _, _, _) where task.canSnooze:
                workTasks.append(task)
            default:
                break
            }
        }
        let itemCount = actionable.count
        guard !autoEntries.isEmpty || !workTasks.isEmpty else { return }

        selectedIds.subtract(actionable.map(\.id))
        if !autoEntries.isEmpty {
            works.batchSetAutomationRunsSnoozedUntil(autoEntries, untilMs: untilMs)
        }
        if !workTasks.isEmpty {
            works.batchWorkflow(workTasks, action: "snooze", snoozedUntil: untilMs)
        }

        let untilDate = Date(timeIntervalSince1970: TimeInterval(untilMs) / 1000.0)
        let whenText = MasterDateFormat.shortDateTime(untilDate)
        let msg = itemCount == 1
            ? L("已延后至 \(whenText)", "Snoozed until \(whenText)")
            : L("已将 \(itemCount) 项延后至 \(whenText)", "Snoozed \(itemCount) items until \(whenText)")
        let anim = motionAnimation
        store.showBanner(msg, actionLabel: L("撤销", "Undo"), duration: 7) {
            withAnimation(anim) {
                if !autoEntries.isEmpty {
                    let byDev = Dictionary(grouping: autoEntries, by: \.device)
                    for (dev, list) in byDev {
                        store.unsnoozeMasterAutomations(deviceId: dev, runIds: list.map(\.run.id))
                    }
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
            let runs = entry.allAutomationRuns(primary: run)
            let entries = runs.map { (device: deviceId, run: $0) }
            store.unsnoozeMasterAutomations(deviceId: deviceId, runIds: runs.map(\.id))
            works.batchSetAutomationRunsSnoozedUntil(entries, untilMs: untilMs)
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
                let runs = entry.allAutomationRuns(primary: run)
                let entries = runs.map { (device: deviceId, run: $0) }
                store.unsnoozeMasterAutomations(deviceId: deviceId, runIds: runs.map(\.id))
                works.batchSetAutomationRunsSnoozedUntil(entries, untilMs: 0)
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
                for r in item.allAutomationRuns(primary: run) {
                    autoEntries.append((device: deviceId, run: r))
                }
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
                let byDev = Dictionary(grouping: autoEntries, by: \.device)
                for (dev, list) in byDev {
                    store.unsnoozeMasterAutomations(deviceId: dev, runIds: list.map(\.run.id))
                }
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
        let anim = motionAnimation
        store.showBanner(msg, actionLabel: L("撤销", "Undo"), duration: 8) {
            withAnimation(anim) {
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
