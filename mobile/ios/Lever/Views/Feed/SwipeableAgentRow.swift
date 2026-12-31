import QuartzCore
import SwiftUI
import UIKit

enum SwipeFullSwipeBehavior: Equatable {
    case none
    /// Row stays in the list after full-swipe executes (e.g. clearing an Agent's completed sessions).
    case returnHome
    /// Row sweeps completely off-screen to the left before collapsing out of the list (e.g. clearing a Sub-topic).
    case sweepOut
}

struct SwipeActionItem: Identifiable {
    let id: String
    let title: String
    let fullSwipeTitle: String?
    let systemImage: String
    let background: Color
    let foreground: Color
    let labelColor: Color
    let fullSwipeBehavior: SwipeFullSwipeBehavior
    let action: () -> Void

    init(
        id: String,
        title: String,
        fullSwipeTitle: String? = nil,
        systemImage: String,
        background: Color,
        foreground: Color,
        labelColor: Color = LeverTheme.inkSecondary,
        fullSwipeBehavior: SwipeFullSwipeBehavior = .none,
        action: @escaping () -> Void
    ) {
        self.id = id
        self.title = title
        self.fullSwipeTitle = fullSwipeTitle
        self.systemImage = systemImage
        self.background = background
        self.foreground = foreground
        self.labelColor = labelColor
        self.fullSwipeBehavior = fullSwipeBehavior
        self.action = action
    }
}

enum SwipeRowStyle: Equatable {
    case standard
    case compact
    case card

    var isInlinePill: Bool {
        self == .compact || self == .card
    }

    var pillCornerRadius: CGFloat {
        self == .card ? 11 : 10
    }
}

// MARK: - Zero-Invalidation Feed Swipe Coordinator & Single Shared UIPanGestureRecognizer

/// Coordinates mutually exclusive open rows and owns ONE single horizontal `UIPanGestureRecognizer`
/// on the enclosing `UIScrollView`, avoiding both `FeedView` body invalidations and per-row gesture pileup.
@MainActor
final class SwipeRowCoordinator {
    static let panGestureName = "lever.swipeRowPan"

    /// Optional gate to suspend row-swipe recognition during enclosing container transitions (e.g. drawer slide).
    var isInteractionEnabled: (() -> Bool)? = nil

    var hasOpenRow: Bool { openRowId != nil }

    fileprivate struct Entry {
        let rowId: String
        let token: ObjectIdentifier
        weak var anchorView: UIView?
        weak var animator: SwipeRowAnimator?
    }

    private var entries: [String: Entry] = [:]
    private var openRowId: String?
    private weak var attachedScrollView: UIScrollView?
    private lazy var panDriver = FeedSwipePanDriver(coordinator: self)

    fileprivate func attachIfNeeded(scrollView: UIScrollView) {
        if attachedScrollView === scrollView { return }
        detachGesture()
        scrollView.addGestureRecognizer(panDriver.pan)
        attachedScrollView = scrollView
        panDriver.scrollView = scrollView
    }

    private func detachGesture() {
        attachedScrollView?.removeGestureRecognizer(panDriver.pan)
        attachedScrollView = nil
        panDriver.scrollView = nil
    }

    fileprivate func register(rowId: String, anchorView: UIView, animator: SwipeRowAnimator) {
        entries[rowId] = Entry(
            rowId: rowId,
            token: ObjectIdentifier(animator),
            anchorView: anchorView,
            animator: animator
        )
    }

    fileprivate func unregister(rowId: String, animator: SwipeRowAnimator) {
        let token = ObjectIdentifier(animator)
        if entries[rowId]?.token == token {
            entries.removeValue(forKey: rowId)
            if openRowId == rowId {
                openRowId = nil
            }
        }
    }

    fileprivate func rowDidActivate(_ rowId: String) {
        if let prev = openRowId, prev != rowId {
            entries[prev]?.animator?.closeAnimated()
        }
        openRowId = rowId
    }

    fileprivate func rowDidClose(_ rowId: String) {
        if openRowId == rowId {
            openRowId = nil
        }
    }

    func closeOpenRow() {
        guard let prev = openRowId else { return }
        openRowId = nil
        entries[prev]?.animator?.closeAnimated()
    }

    fileprivate func hitTestEntry(for touch: UITouch, in scrollView: UIScrollView) -> (UIView, SwipeRowAnimator)? {
        // Ignore touches landing above the visible scrolled content area (e.g. safeAreaInset header).
        let ptInScroll = touch.location(in: scrollView)
        let visibleTop = scrollView.contentOffset.y + scrollView.adjustedContentInset.top - 2
        let visibleBottom = scrollView.contentOffset.y + scrollView.bounds.height - scrollView.adjustedContentInset.bottom + 2
        if ptInScroll.y < visibleTop || ptInScroll.y > visibleBottom {
            return nil
        }

        // Do not steal touches inside nested horizontal scroll views.
        if isInsideNestedHorizontalScrollView(touch.view, outer: scrollView) {
            return nil
        }

        var best: (area: CGFloat, view: UIView, animator: SwipeRowAnimator)?
        for entry in entries.values {
            guard let view = entry.anchorView,
                  let animator = entry.animator,
                  !animator.isCommitting,
                  view.window != nil,
                  !view.isHidden,
                  view.alpha > 0.01,
                  view.bounds.width > 1,
                  view.bounds.height > 1 else {
                continue
            }
            let local = touch.location(in: view)
            guard view.bounds.contains(local) else { continue }
            guard animator.canSwipeLeft || animator.canSwipeRight else { continue }
            let area = view.bounds.width * view.bounds.height
            if best == nil || area < best!.area {
                best = (area, view, animator)
            }
        }
        if let best {
            return (best.view, best.animator)
        }
        return nil
    }

    private func isInsideNestedHorizontalScrollView(_ view: UIView?, outer: UIScrollView) -> Bool {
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
}

/// `UIPanGestureRecognizer` subclass for horizontal row-swipe & drawer gestures that fails
/// immediately once vertical intent (`>= 3.5pt`, `|dy| > |dx| * 1.15`) is detected while still
/// `.possible`. Eliminates the ~10pt UIKit pan dead-zone that otherwise stalls vertical scrolling
/// whenever `shouldBeRequiredToFailBy` yields `UIScrollView`s to horizontal gestures, while
/// preserving crisp, jitter-free horizontal swipes.
final class HorizontalFailFastPanGestureRecognizer: UIPanGestureRecognizer {
    var shouldFailFastForVertical: (() -> Bool)?
    var shouldFailFastForRightward: (() -> Bool)?
    var onHorizontalIntentDetected: (() -> Void)?

    private var initialWindowPoint: CGPoint?
    private var didSignalHorizontalIntent = false

    override func reset() {
        super.reset()
        initialWindowPoint = nil
        didSignalHorizontalIntent = false
    }

    override func touchesBegan(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesBegan(touches, with: event)
        initialWindowPoint = touches.first?.location(in: nil)
        didSignalHorizontalIntent = false
    }

    override func touchesMoved(_ touches: Set<UITouch>, with event: UIEvent) {
        super.touchesMoved(touches, with: event)
        guard state == .possible,
              let start = initialWindowPoint,
              let touch = touches.first else {
            return
        }
        let current = touch.location(in: nil)
        let rawDx = current.x - start.x
        let dx = abs(rawDx)
        let dy = abs(current.y - start.y)
        if dy >= 3.5 && dy > dx * 1.15 && (shouldFailFastForVertical?() ?? true) {
            state = .failed
            return
        }
        if rawDx >= 4.0 && dx > dy * 1.15 && (shouldFailFastForRightward?() ?? false) {
            state = .failed
            return
        }
        if !didSignalHorizontalIntent && dx >= 3.0 && dx > dy * 1.15 {
            didSignalHorizontalIntent = true
            onHorizontalIntentDetected?()
        }
    }
}

private final class FeedSwipePanDriver: NSObject, UIGestureRecognizerDelegate {
    weak var coordinator: SwipeRowCoordinator?
    weak var scrollView: UIScrollView?

    private weak var activeAnchor: UIView?
    private weak var activeAnimator: SwipeRowAnimator?
    private var didBegin = false

    lazy var pan: UIPanGestureRecognizer = {
        let g = HorizontalFailFastPanGestureRecognizer(target: self, action: #selector(handlePan(_:)))
        g.name = SwipeRowCoordinator.panGestureName
        g.delegate = self
        g.maximumNumberOfTouches = 1
        g.cancelsTouchesInView = true
        g.delaysTouchesBegan = false
        g.delaysTouchesEnded = false
        g.onHorizontalIntentDetected = {
            MainActor.assumeIsolated {
                Haptics.prepareSwipe()
            }
        }
        return g
    }()

    init(coordinator: SwipeRowCoordinator) {
        self.coordinator = coordinator
        super.init()
    }

    @objc private func handlePan(_ recognizer: UIPanGestureRecognizer) {
        MainActor.assumeIsolated {
            guard let host = scrollView else { return }
            switch recognizer.state {
            case .began:
                guard let animator = activeAnimator, let anchor = activeAnchor else { return }
                didBegin = true
                // Zero out initial recognition slop so the row starts gliding from 0pt with zero snap.
                recognizer.setTranslation(.zero, in: host)
                animator.beginDrag(rowWidth: anchor.bounds.width)
            case .changed:
                guard didBegin, let animator = activeAnimator else { return }
                animator.updateDrag(translationX: recognizer.translation(in: host).x)
            case .ended, .cancelled, .failed:
                let animator = activeAnimator
                let wasActive = didBegin
                didBegin = false
                activeAnimator = nil
                activeAnchor = nil
                guard wasActive, let animator else { return }
                let cancelled = recognizer.state == .cancelled || recognizer.state == .failed
                if !cancelled {
                    animator.updateDrag(translationX: recognizer.translation(in: host).x)
                }
                animator.endDrag(velocityX: recognizer.velocity(in: host).x, cancelled: cancelled)
            default:
                break
            }
        }
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === pan,
                  let scrollView,
                  let coordinator,
                  coordinator.isInteractionEnabled?() ?? true,
                  !scrollView.isDecelerating else {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            guard let match = coordinator.hitTestEntry(for: touch, in: scrollView) else {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            activeAnchor = match.0
            activeAnimator = match.1
            return true
        }
    }

    func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === pan,
                  let host = scrollView,
                  let coordinator,
                  coordinator.isInteractionEnabled?() ?? true,
                  let animator = activeAnimator,
                  !host.isDecelerating,
                  !animator.isCommitting else {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            let vel = pan.velocity(in: host)
            let trans = pan.translation(in: host)
            let dx = abs(vel.x) > 1 ? vel.x : trans.x
            let dy = abs(vel.y) > 1 ? vel.y : trans.y
            guard abs(dx) > abs(dy) * 1.25 else {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            if dx > 0 && !animator.canSwipeRight {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            if dx < 0 && !animator.canSwipeLeft {
                activeAnchor = nil
                activeAnimator = nil
                return false
            }
            return true
        }
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldBeRequiredToFailBy otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        MainActor.assumeIsolated {
            guard gestureRecognizer === pan, activeAnimator != nil else { return false }
            if let sv = scrollView {
                if otherGestureRecognizer === sv.panGestureRecognizer {
                    return !sv.isDecelerating
                }
                // Yield enclosing horizontal paging ScrollViews (e.g. Works tab pager) when a row swipe
                // gesture is eligible in this direction, while allowing opposite-direction page swipes
                // once `gestureRecognizerShouldBegin` returns false.
                var ancestor = sv.superview
                while let view = ancestor {
                    if let ancestorSV = view as? UIScrollView,
                       otherGestureRecognizer === ancestorSV.panGestureRecognizer {
                        return !sv.isDecelerating
                    }
                    ancestor = view.superview
                }
            }
            return false
        }
    }
}

// MARK: - Analytical Closed-Form Spring Physics (Exact Apple Response / Damping)

private struct AnalyticalSpring {
    var position: CGFloat
    var velocity: CGFloat = 0
    var target: CGFloat
    var response: CGFloat
    var dampingFraction: CGFloat

    mutating func advance(dt: CGFloat) {
        guard dt > 0 else { return }
        let x0 = position - target
        let v0 = velocity
        let omega0 = (2.0 * .pi) / max(response, 0.05)
        let zeta = max(dampingFraction, 0.05)

        let nextX: CGFloat
        let nextV: CGFloat
        if abs(zeta - 1.0) < 0.0005 {
            let decay = exp(-omega0 * dt)
            let a = x0
            let b = v0 + omega0 * x0
            let poly = a + b * dt
            nextX = decay * poly
            nextV = decay * (b - omega0 * poly)
        } else if zeta < 1.0 {
            let omegaD = omega0 * sqrt(1.0 - zeta * zeta)
            let decay = exp(-zeta * omega0 * dt)
            let a = x0
            let b = (v0 + zeta * omega0 * x0) / omegaD
            let c = cos(omegaD * dt)
            let s = sin(omegaD * dt)
            nextX = decay * (a * c + b * s)
            nextV = decay * ((b * omegaD - a * zeta * omega0) * c - (a * omegaD + b * zeta * omega0) * s)
        } else {
            let s = omega0 * sqrt(zeta * zeta - 1.0)
            let r1 = -zeta * omega0 + s
            let r2 = -zeta * omega0 - s
            let c1 = (v0 - r2 * x0) / (r1 - r2)
            let c2 = x0 - c1
            let e1 = exp(r1 * dt)
            let e2 = exp(r2 * dt)
            nextX = c1 * e1 + c2 * e2
            nextV = c1 * r1 * e1 + c2 * r2 * e2
        }

        position = target + nextX
        velocity = nextV
    }

    func isSettled(positionTolerance: CGFloat, velocityTolerance: CGFloat) -> Bool {
        abs(position - target) <= positionTolerance && abs(velocity) <= velocityTolerance
    }

    mutating func snapToTarget() {
        position = target
        velocity = 0
    }
}

// MARK: - 120Hz ProMotion CADisplayLink Row Animator

private final class DisplayLinkProxy: NSObject {
    weak var owner: SwipeRowAnimator?

    @objc func tick(_ link: CADisplayLink) {
        MainActor.assumeIsolated {
            guard let owner else {
                link.invalidate()
                return
            }
            owner.stepDisplayLink(link)
        }
    }
}

@Observable
@MainActor
final class SwipeRowAnimator {
    // High-frequency properties observed ONLY by SwipeOffsetModifier & SwipeActionsBackdrop
    var offset: CGFloat = 0
    var armProgress: CGFloat = 0
    var iconPop: CGFloat = 0
    var isCommitting: Bool = false
    var committedAction: SwipeActionItem? = nil

    // Low-frequency properties observed ONLY by SwipeOpenTapInterceptor (never change mid-drag/mid-spring)
    var isSettledOpen: Bool = false
    var settledOffset: CGFloat = 0

    // Configuration & internal state (excluded from SwiftUI observation)
    @ObservationIgnored var rowId: String = ""
    @ObservationIgnored weak var coordinator: SwipeRowCoordinator?
    @ObservationIgnored var style: SwipeRowStyle = .standard
    @ObservationIgnored var leadingRevealWidth: CGFloat = 0
    @ObservationIgnored var trailingRevealWidth: CGFloat = 0
    @ObservationIgnored var fullSwipeAction: SwipeActionItem? = nil
    @ObservationIgnored var rowWidth: CGFloat = 360

    @ObservationIgnored private(set) var isDragging: Bool = false
    @ObservationIgnored private(set) var isFullSwipeArmed: Bool = false
    @ObservationIgnored private var dragStartOffset: CGFloat = 0
    @ObservationIgnored private var crossedOpenThreshold: Bool = false

    @ObservationIgnored private var isAnimatingOffset: Bool = false
    @ObservationIgnored private var offsetSpring = AnalyticalSpring(position: 0, target: 0, response: 0.30, dampingFraction: 0.84)
    @ObservationIgnored private var armSpring = AnalyticalSpring(position: 0, target: 0, response: 0.25, dampingFraction: 0.72)
    @ObservationIgnored private var iconPopSpring = AnalyticalSpring(position: 0, target: 0, response: 0.24, dampingFraction: 0.52)

    @ObservationIgnored private var displayLink: CADisplayLink?
    @ObservationIgnored private var lastTimestamp: CFTimeInterval = 0
    @ObservationIgnored private var onOffsetSettled: (() -> Void)?
    @ObservationIgnored private var pendingCommitWork: DispatchWorkItem?
    @ObservationIgnored private var commitFallbackWork: DispatchWorkItem?

    var allowsFullSwipe: Bool {
        guard let action = fullSwipeAction else { return false }
        return action.fullSwipeBehavior != .none
    }

    var canSwipeRight: Bool {
        guard !isCommitting else { return false }
        return leadingRevealWidth > 0 || offset < -1
    }

    var canSwipeLeft: Bool {
        guard !isCommitting else { return false }
        return trailingRevealWidth > 0 || offset > 1
    }

    var armThreshold: CGFloat {
        let w = max(rowWidth, style.isInlinePill ? 260 : 320)
        if style.isInlinePill {
            return min(max(trailingRevealWidth + 52, w * 0.42), 146)
        } else {
            return min(max(trailingRevealWidth + 68, w * 0.40), 172)
        }
    }

    private var disarmThreshold: CGFloat {
        max(trailingRevealWidth + 16, armThreshold - (style.isInlinePill ? 16 : 18))
    }

    func syncConfiguration(
        rowId: String,
        coordinator: SwipeRowCoordinator,
        style: SwipeRowStyle,
        leadingRevealWidth: CGFloat,
        trailingRevealWidth: CGFloat,
        fullSwipeAction: SwipeActionItem?
    ) {
        self.rowId = rowId
        self.coordinator = coordinator
        self.style = style
        self.leadingRevealWidth = leadingRevealWidth
        self.trailingRevealWidth = trailingRevealWidth
        self.fullSwipeAction = fullSwipeAction
    }

    func reconcileActionLimits() {
        guard !isDragging, !isCommitting else { return }
        if !allowsFullSwipe && isFullSwipeArmed {
            isFullSwipeArmed = false
            armSpring.target = 0
            ensureDisplayLinkRunning()
        }
        if offset > leadingRevealWidth + 0.5 {
            animateOffset(to: leadingRevealWidth, velocity: 0, response: 0.28, dampingFraction: 0.88)
            settledOffset = leadingRevealWidth
            isSettledOpen = leadingRevealWidth > 1
            if leadingRevealWidth <= 1 {
                coordinator?.rowDidClose(rowId)
            }
        } else if -offset > trailingRevealWidth + 0.5 {
            animateOffset(to: -trailingRevealWidth, velocity: 0, response: 0.28, dampingFraction: 0.88)
            settledOffset = -trailingRevealWidth
            isSettledOpen = trailingRevealWidth > 1
            if trailingRevealWidth <= 1 {
                coordinator?.rowDidClose(rowId)
            }
        }
    }

    // MARK: - Gesture Lifecycle

    func beginDrag(rowWidth: CGFloat) {
        guard !isCommitting else { return }
        if rowWidth > 1 {
            self.rowWidth = rowWidth
        }
        // Catch any in-flight spring cleanly at its exact live sub-pixel position (zero teleport).
        isDragging = true
        isAnimatingOffset = false
        onOffsetSettled = nil
        offsetSpring.position = offset
        offsetSpring.velocity = 0
        dragStartOffset = offset
        crossedOpenThreshold = abs(offset) > 1
        isSettledOpen = false

        coordinator?.rowDidActivate(rowId)
        ensureDisplayLinkRunning()
    }

    func updateDrag(translationX: CGFloat) {
        guard isDragging else { return }
        let raw = dragStartOffset + translationX
        let clamped = mappedDragOffset(forRaw: raw)

        let openThreshold: CGFloat = raw > 0
            ? max(34, leadingRevealWidth * 0.45)
            : max(34, trailingRevealWidth * 0.45)
        let hasDirectionActions = (raw > 0 && leadingRevealWidth > 0) || (raw < 0 && trailingRevealWidth > 0)
        let nowCrossed = abs(clamped) >= openThreshold && hasDirectionActions
        if nowCrossed != crossedOpenThreshold {
            crossedOpenThreshold = nowCrossed
            if nowCrossed && !isFullSwipeArmed {
                Haptics.swipeThreshold()
            }
        }

        // Hysteresis arm / disarm for continuing left swipe to clear.
        if allowsFullSwipe && clamped < 0 {
            let exposed = -clamped
            if !isFullSwipeArmed && exposed >= armThreshold {
                isFullSwipeArmed = true
                armSpring.target = 1.0
                armSpring.response = style.isInlinePill ? 0.24 : 0.26
                armSpring.dampingFraction = 0.72
                // Tactile micro-pop impulse on the icon.
                iconPopSpring.position = 0
                iconPopSpring.target = 0
                iconPopSpring.velocity = 11.5
                Haptics.swipeFullArm()
                ensureDisplayLinkRunning()
            } else if isFullSwipeArmed && exposed <= disarmThreshold {
                isFullSwipeArmed = false
                armSpring.target = 0.0
                armSpring.response = 0.24
                armSpring.dampingFraction = 0.84
                Haptics.swipeFullDisarm()
                ensureDisplayLinkRunning()
            }
        } else if isFullSwipeArmed {
            isFullSwipeArmed = false
            armSpring.target = 0.0
            armSpring.response = 0.24
            armSpring.dampingFraction = 0.84
            ensureDisplayLinkRunning()
        }

        offset = clamped
        offsetSpring.position = clamped
    }

    func endDrag(velocityX: CGFloat, cancelled: Bool) {
        guard isDragging else { return }
        isDragging = false

        // Commit full-swipe Clear when armed (or on a decisive second left flick from an already-open row)
        // as long as the user did not flick right to cancel.
        let briskContinueFromOpen = allowsFullSwipe
            && dragStartOffset <= -trailingRevealWidth * 0.85
            && -offset >= trailingRevealWidth + 28
            && velocityX < -650

        if !cancelled,
           (isFullSwipeArmed || briskContinueFromOpen),
           velocityX <= 320,
           let action = fullSwipeAction,
           action.fullSwipeBehavior != .none {
            if !isFullSwipeArmed {
                isFullSwipeArmed = true
                Haptics.swipeFullArm()
            }
            commitFullSwipe(action, releaseVelocityX: velocityX)
            return
        }

        if isFullSwipeArmed {
            isFullSwipeArmed = false
            armSpring.target = 0
            armSpring.response = 0.24
            armSpring.dampingFraction = 0.86
        }

        let current = offset
        let target: CGFloat
        if cancelled {
            target = 0
        } else if current > 0 && leadingRevealWidth > 0 {
            if velocityX > 320 {
                target = leadingRevealWidth
            } else if velocityX < -320 {
                target = 0
            } else {
                target = current >= leadingRevealWidth * 0.45 ? leadingRevealWidth : 0
            }
        } else if current < 0 && trailingRevealWidth > 0 {
            if velocityX < -320 {
                target = -trailingRevealWidth
            } else if velocityX > 320 {
                target = 0
            } else {
                target = -current >= trailingRevealWidth * 0.45 ? -trailingRevealWidth : 0
            }
        } else if abs(current) <= 0.5 {
            if velocityX > 320 && leadingRevealWidth > 0 {
                target = leadingRevealWidth
            } else if velocityX < -320 && trailingRevealWidth > 0 {
                target = -trailingRevealWidth
            } else {
                target = 0
            }
        } else {
            target = 0
        }

        // Clamp extreme flick velocities so springs remain silky and controlled.
        let clampedVel = max(-1800, min(1800, velocityX))
        let isOpening = abs(target) > 1
        let response: CGFloat = isOpening ? 0.30 : 0.28
        let damping: CGFloat = isOpening ? 0.82 : 0.88

        settledOffset = target
        isSettledOpen = isOpening
        if isOpening {
            coordinator?.rowDidActivate(rowId)
        } else {
            coordinator?.rowDidClose(rowId)
        }

        animateOffset(to: target, velocity: clampedVel, response: response, dampingFraction: damping)
    }

    // MARK: - Action Execution & Programmatic Close

    func triggerButtonAction(_ item: SwipeActionItem) {
        guard !isCommitting else { return }
        Haptics.light()
        if item.fullSwipeBehavior == .sweepOut {
            isFullSwipeArmed = true
            armSpring.target = 1.0
            armSpring.response = 0.22
            armSpring.dampingFraction = 0.86
            commitFullSwipe(item, releaseVelocityX: -680)
        } else {
            isCommitting = true
            committedAction = item
            isSettledOpen = false
            coordinator?.rowDidClose(rowId)
            animateOffset(to: 0, velocity: 0, response: 0.28, dampingFraction: 0.88) { [weak self] in
                guard let self else { return }
                self.isCommitting = false
                self.committedAction = nil
                self.isFullSwipeArmed = false
                self.armProgress = 0
                self.armSpring.position = 0
                self.armSpring.target = 0
                self.armSpring.velocity = 0
            }
            let work = DispatchWorkItem {
                item.action()
            }
            pendingCommitWork?.cancel()
            pendingCommitWork = work
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.06, execute: work)
        }
    }

    private func commitFullSwipe(_ action: SwipeActionItem, releaseVelocityX: CGFloat) {
        isCommitting = true
        committedAction = action
        isSettledOpen = false
        coordinator?.rowDidClose(rowId)

        armSpring.target = 1.0
        armSpring.response = 0.22
        armSpring.dampingFraction = 0.84

        switch action.fullSwipeBehavior {
        case .sweepOut:
            let exitTarget = -max(rowWidth + 8, 320)
            let launchVel = min(max(releaseVelocityX, -2000), -560)
            animateOffset(to: exitTarget, velocity: launchVel, response: 0.24, dampingFraction: 0.94)

            let fire = DispatchWorkItem {
                action.action()
            }
            pendingCommitWork?.cancel()
            pendingCommitWork = fire
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.14, execute: fire)

            // Safety recovery if the item could not be removed (e.g. a remote run started right on release).
            let fallback = DispatchWorkItem { [weak self] in
                guard let self, self.isCommitting else { return }
                self.isFullSwipeArmed = false
                self.armSpring.target = 0
                self.animateOffset(to: 0, velocity: 0, response: 0.30, dampingFraction: 0.88) { [weak self] in
                    guard let self else { return }
                    self.isCommitting = false
                    self.committedAction = nil
                }
            }
            commitFallbackWork?.cancel()
            commitFallbackWork = fallback
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.44, execute: fallback)

        case .returnHome, .none:
            // Execute immediately while keeping the committed pill snapshotted during the smooth return glide.
            action.action()
            let gentleVel = max(-220, min(220, releaseVelocityX * 0.20))
            animateOffset(to: 0, velocity: gentleVel, response: 0.34, dampingFraction: 0.88) { [weak self] in
                guard let self else { return }
                self.isCommitting = false
                self.committedAction = nil
                self.isFullSwipeArmed = false
                self.armProgress = 0
                self.armSpring.position = 0
                self.armSpring.target = 0
                self.armSpring.velocity = 0
            }
        }
    }

    func closeAnimated() {
        guard !isDragging, !isCommitting else { return }
        isSettledOpen = false
        settledOffset = 0
        coordinator?.rowDidClose(rowId)
        if isFullSwipeArmed {
            isFullSwipeArmed = false
            armSpring.target = 0
        }
        guard abs(offset) > 0.05 || isAnimatingOffset else {
            offset = 0
            return
        }
        animateOffset(to: 0, velocity: offsetSpring.velocity, response: 0.28, dampingFraction: 0.88)
    }

    func handleDetachedFromWindow() {
        displayLink?.isPaused = true
        lastTimestamp = 0
        guard !isCommitting else { return }
        isDragging = false
        isAnimatingOffset = false
        onOffsetSettled = nil
        if isSettledOpen { isSettledOpen = false }
        if settledOffset != 0 { settledOffset = 0 }
        isFullSwipeArmed = false
        if offset != 0 { offset = 0 }
        offsetSpring.position = 0
        offsetSpring.target = 0
        offsetSpring.velocity = 0
        if armProgress != 0 { armProgress = 0 }
        armSpring.position = 0
        armSpring.target = 0
        armSpring.velocity = 0
        if iconPop != 0 { iconPop = 0 }
        iconPopSpring.position = 0
        iconPopSpring.target = 0
        iconPopSpring.velocity = 0
    }

    func teardown() {
        pendingCommitWork?.cancel()
        pendingCommitWork = nil
        commitFallbackWork?.cancel()
        commitFallbackWork = nil
        displayLink?.invalidate()
        displayLink = nil
        lastTimestamp = 0
        isAnimatingOffset = false
        isDragging = false
    }

    // MARK: - 120Hz DisplayLink Engine

    private func animateOffset(
        to target: CGFloat,
        velocity: CGFloat,
        response: CGFloat,
        dampingFraction: CGFloat,
        onSettled: (() -> Void)? = nil
    ) {
        offsetSpring.position = offset
        offsetSpring.velocity = velocity
        offsetSpring.target = target
        offsetSpring.response = response
        offsetSpring.dampingFraction = dampingFraction
        isAnimatingOffset = true
        onOffsetSettled = onSettled
        ensureDisplayLinkRunning()
    }

    private func ensureDisplayLinkRunning() {
        if let link = displayLink {
            if link.isPaused {
                lastTimestamp = 0
                link.isPaused = false
            }
            return
        }
        let proxy = DisplayLinkProxy()
        proxy.owner = self
        let link = CADisplayLink(target: proxy, selector: #selector(DisplayLinkProxy.tick(_:)))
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

        var needsNextFrame = isDragging

        if isAnimatingOffset {
            offsetSpring.advance(dt: dt)
            if offsetSpring.isSettled(positionTolerance: 0.08, velocityTolerance: 1.5) {
                offsetSpring.snapToTarget()
                offset = offsetSpring.position
                isAnimatingOffset = false
                let cb = onOffsetSettled
                onOffsetSettled = nil
                cb?()
            } else {
                offset = offsetSpring.position
                needsNextFrame = true
            }
        }

        if !armSpring.isSettled(positionTolerance: 0.002, velocityTolerance: 0.01) {
            armSpring.advance(dt: dt)
            if armSpring.isSettled(positionTolerance: 0.002, velocityTolerance: 0.01) {
                armSpring.snapToTarget()
            } else {
                needsNextFrame = true
            }
            armProgress = armSpring.position
        } else if armProgress != armSpring.target {
            armSpring.snapToTarget()
            armProgress = armSpring.position
        }

        if !iconPopSpring.isSettled(positionTolerance: 0.002, velocityTolerance: 0.01) {
            iconPopSpring.advance(dt: dt)
            if iconPopSpring.isSettled(positionTolerance: 0.002, velocityTolerance: 0.01) {
                iconPopSpring.snapToTarget()
            } else {
                needsNextFrame = true
            }
            iconPop = iconPopSpring.position
        } else if iconPop != 0 {
            iconPopSpring.snapToTarget()
            iconPop = 0
        }

        if !needsNextFrame {
            displayLink?.isPaused = true
            lastTimestamp = 0
        }
    }

    // MARK: - Drag Mapping Curves

    private func mappedDragOffset(forRaw raw: CGFloat) -> CGFloat {
        if raw > 0 {
            if leadingRevealWidth <= 0 {
                return rubberBand(raw, limit: 20)
            } else if raw > leadingRevealWidth {
                return leadingRevealWidth + rubberBand(raw - leadingRevealWidth, limit: 44)
            } else {
                return raw
            }
        } else if raw < 0 {
            let mag = -raw
            if trailingRevealWidth <= 0 {
                return -rubberBand(mag, limit: 20)
            } else if mag <= trailingRevealWidth {
                return raw
            } else if allowsFullSwipe {
                let excess = mag - trailingRevealWidth
                let softZone = (armThreshold - trailingRevealWidth) + 44
                let trackingGain: CGFloat = 0.86
                if excess <= softZone {
                    return -(trailingRevealWidth + excess * trackingGain)
                } else {
                    let base = trailingRevealWidth + softZone * trackingGain
                    let extraLimit = max(48, rowWidth * 0.86 - base)
                    return -(base + rubberBand(excess - softZone, limit: extraLimit))
                }
            } else {
                return -(trailingRevealWidth + rubberBand(mag - trailingRevealWidth, limit: 34))
            }
        } else {
            return 0
        }
    }

    private func rubberBand(_ excess: CGFloat, limit: CGFloat) -> CGFloat {
        guard excess > 0, limit > 0 else { return 0 }
        return (1.0 - (1.0 / ((excess * 0.55 / limit) + 1.0))) * limit
    }
}

// MARK: - SwipeableAgentRow

/// 120Hz ProMotion bidirectional swipe row for FeedView's `ScrollView + LazyVStack`:
/// - Standard style (Agent rows): right swipe reveals leading circular actions (Read, Pin);
///   left swipe reveals trailing Clear action, and continuing left smoothly morphs into
///   full-swipe "松手清理" to clear completed sessions directly on release.
/// - Compact style (Sub-topic rows): left swipe reveals compact Clear pill, and continuing left
///   expands into full-swipe "松手清理" that sweeps the topic cleanly out on release.
/// - Isolates 120Hz offset & morph updates away from `content` and `FeedView` so row subviews
///   never re-evaluate while dragging or settling.
struct SwipeableAgentRow<Content: View>: View {
    let rowId: String
    let coordinator: SwipeRowCoordinator
    let style: SwipeRowStyle
    let leadingActions: [SwipeActionItem]
    let trailingActions: [SwipeActionItem]
    let content: Content

    @State private var animator = SwipeRowAnimator()

    init(
        rowId: String,
        coordinator: SwipeRowCoordinator,
        style: SwipeRowStyle = .standard,
        leadingActions: [SwipeActionItem],
        trailingActions: [SwipeActionItem],
        @ViewBuilder content: () -> Content
    ) {
        self.rowId = rowId
        self.coordinator = coordinator
        self.style = style
        self.leadingActions = leadingActions
        self.trailingActions = trailingActions
        self.content = content()
    }

    private var actionSlotWidth: CGFloat {
        style.isInlinePill ? 74 : 68
    }

    private var horizontalPadding: CGFloat {
        style.isInlinePill ? 4 : 10
    }

    private func compactLeadingSlotWidth(for item: SwipeActionItem) -> CGFloat {
        item.title.count >= 4 ? 92 : 74
    }

    private var leadingRevealWidth: CGFloat {
        guard !leadingActions.isEmpty else { return 0 }
        if style.isInlinePill {
            let sum = leadingActions.reduce(CGFloat(0)) { $0 + compactLeadingSlotWidth(for: $1) }
            let spacing = CGFloat(max(0, leadingActions.count - 1)) * 4
            return sum + spacing + 6
        }
        return CGFloat(leadingActions.count) * actionSlotWidth + horizontalPadding * 2
    }

    private var trailingRevealWidth: CGFloat {
        guard !trailingActions.isEmpty else { return 0 }
        if style.isInlinePill {
            return CGFloat(trailingActions.count) * actionSlotWidth + 6
        }
        return CGFloat(trailingActions.count) * actionSlotWidth + horizontalPadding * 2
    }

    private var fullSwipeTrailingAction: SwipeActionItem? {
        guard trailingActions.count == 1, let first = trailingActions.first, first.fullSwipeBehavior != .none else {
            return nil
        }
        return first
    }

    var body: some View {
        let _ = animator.syncConfiguration(
            rowId: rowId,
            coordinator: coordinator,
            style: style,
            leadingRevealWidth: leadingRevealWidth,
            trailingRevealWidth: trailingRevealWidth,
            fullSwipeAction: fullSwipeTrailingAction
        )

        content
            .modifier(SwipeOffsetModifier(animator: animator, style: style))
            .overlay {
                SwipeOpenTapInterceptor(animator: animator)
            }
            .background {
                SwipeActionsBackdrop(
                    animator: animator,
                    style: style,
                    actionSlotWidth: actionSlotWidth,
                    horizontalPadding: horizontalPadding,
                    leadingRevealWidth: leadingRevealWidth,
                    trailingRevealWidth: trailingRevealWidth,
                    leadingActions: leadingActions,
                    trailingActions: trailingActions
                )
            }
            .background(
                SwipeRowPanRegistrationView(
                    rowId: rowId,
                    coordinator: coordinator,
                    animator: animator
                )
            )
            .modifier(SwipeRowClipModifier(style: style))
            .onChange(of: leadingRevealWidth) { _, _ in
                animator.reconcileActionLimits()
            }
            .onChange(of: trailingRevealWidth) { _, _ in
                animator.reconcileActionLimits()
            }
            .onChange(of: fullSwipeTrailingAction?.id) { _, _ in
                animator.reconcileActionLimits()
            }
    }
}

// MARK: - Isolated 120Hz Subviews (Zero Content Re-Evaluation)

/// Applies only GPU-accelerated `CALayer.cornerRadius` + translation to the opaque `content` node,
/// so 120Hz drag/spring frames never re-evaluate or diff the Agent/Sub-topic row hierarchy.
private struct SwipeOffsetModifier: ViewModifier {
    let animator: SwipeRowAnimator
    let style: SwipeRowStyle

    func body(content: Content) -> some View {
        let x = animator.offset
        if style == .standard {
            // Because r = min(14, |x| * 0.28) < |x| for all x != 0, the opposite edge's rounded
            // corners always lie strictly outside the clipped row container, giving pixel-identical
            // one-sided rounding using hardware CALayer.cornerRadius (zero offscreen CAShapeLayer mask).
            let radius = min(14, abs(x) * 0.28)
            content
                .clipShape(RoundedRectangle(cornerRadius: radius, style: .continuous))
                .offset(x: x)
        } else {
            content
                .offset(x: x)
        }
    }
}

/// Captures taps on the shifted foreground content while open without ever observing high-frequency `offset`.
private struct SwipeOpenTapInterceptor: View {
    let animator: SwipeRowAnimator

    var body: some View {
        if animator.isSettledOpen {
            Color.clear
                .contentShape(Rectangle())
                .offset(x: animator.settledOffset)
                .onTapGesture {
                    animator.closeAnimated()
                }
        }
    }
}

private struct SwipeActionsBackdrop: View {
    let animator: SwipeRowAnimator
    let style: SwipeRowStyle
    let actionSlotWidth: CGFloat
    let horizontalPadding: CGFloat
    let leadingRevealWidth: CGFloat
    let trailingRevealWidth: CGFloat
    let leadingActions: [SwipeActionItem]
    let trailingActions: [SwipeActionItem]

    var body: some View {
        let x = animator.offset
        let isCommitting = animator.isCommitting

        if abs(x) > 0.01 || isCommitting {
            let arm = animator.armProgress
            let pop = animator.iconPop
            let committed = animator.committedAction

            ZStack {
                style.isInlinePill ? LeverTheme.surface : LeverTheme.canvas

                if x > 0.01 && !leadingActions.isEmpty {
                    leadingLayer(exposed: x)
                } else if x < -0.01 {
                    let activeTrailing: [SwipeActionItem] = {
                        if isCommitting, let committed {
                            return [committed]
                        }
                        return trailingActions
                    }()
                    if !activeTrailing.isEmpty {
                        trailingLayer(
                            actions: activeTrailing,
                            exposed: -x,
                            arm: arm,
                            pop: pop,
                            isCommitting: isCommitting
                        )
                    }
                }
            }
        }
    }

    // MARK: Leading Actions (Right Swipe)

    @ViewBuilder
    private func leadingLayer(exposed: CGFloat) -> some View {
        let progress = leadingRevealWidth > 0 ? min(1, exposed / leadingRevealWidth) : 0
        let overscroll = max(0, exposed - leadingRevealWidth)
        let count = leadingActions.count

        if style.isInlinePill {
            let eased = smoothstep(progress)
            let scale = 0.84 + 0.16 * eased + min(0.03, overscroll / 800)
            let opacity = min(1, Double(eased) * 1.3)
            let compactShape = RoundedRectangle(cornerRadius: style.pillCornerRadius, style: .continuous)
            HStack(spacing: 0) {
                HStack(spacing: 4) {
                    ForEach(leadingActions) { item in
                        let pillWidth: CGFloat = (item.title.count >= 4 ? 92 : 74) - 2
                        Button {
                            animator.triggerButtonAction(item)
                        } label: {
                            HStack(spacing: 4) {
                                Image(systemName: item.systemImage)
                                    .font(.system(size: style == .card ? 12.5 : 11.5, weight: .semibold))
                                Text(item.title)
                                    .font(.system(size: style == .card ? 12.5 : 12, weight: .semibold))
                                    .lineLimit(1)
                            }
                            .foregroundStyle(item.foreground)
                            .frame(width: pillWidth, height: style == .card ? nil : 32)
                            .frame(maxHeight: style == .card ? .infinity : nil)
                            .background(item.background, in: compactShape)
                            .overlay(
                                compactShape
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                            .contentShape(compactShape)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(item.title)
                    }
                }
                .scaleEffect(scale, anchor: .leading)
                .opacity(opacity)
                Spacer(minLength: 0)
            }
        } else {
            HStack(spacing: 0) {
                HStack(spacing: 4) {
                    ForEach(Array(leadingActions.enumerated()), id: \.element.id) { idx, item in
                        let stagger = count > 1 ? CGFloat(idx) * 0.12 : 0
                        let localP = clamp01((progress - stagger) / max(0.01, 1 - stagger))
                        let eased = smoothstep(localP)
                        let scale = 0.68 + 0.32 * eased + min(0.045, overscroll / 700)
                        let opacity = min(1, Double(eased) * 1.15)
                        let glideX = -(1 - eased) * 14 + overscroll * (0.14 + CGFloat(idx) * 0.14)

                        circularActionButton(item, scale: scale, opacity: opacity)
                            .offset(x: glideX)
                    }
                }
                .padding(.horizontal, horizontalPadding)
                Spacer(minLength: 0)
            }
        }
    }

    // MARK: Trailing Actions (Left Swipe + Full-Swipe Clear Morph)

    @ViewBuilder
    private func trailingLayer(
        actions: [SwipeActionItem],
        exposed: CGFloat,
        arm: CGFloat,
        pop: CGFloat,
        isCommitting: Bool
    ) -> some View {
        if actions.count == 1, let item = actions.first {
            if style.isInlinePill {
                compactTrailingAction(item, exposed: exposed, arm: arm, pop: pop, isCommitting: isCommitting)
            } else if item.fullSwipeBehavior != .none {
                standardFullSwipeTrailingAction(item, exposed: exposed, arm: arm, pop: pop, isCommitting: isCommitting)
            } else {
                standardStaticTrailingAction(item, exposed: exposed)
            }
        } else {
            let progress = trailingRevealWidth > 0 ? min(1, exposed / trailingRevealWidth) : 0
            let eased = smoothstep(progress)
            HStack(spacing: 0) {
                Spacer(minLength: 0)
                HStack(spacing: 4) {
                    ForEach(actions) { item in
                        circularActionButton(item, scale: 0.72 + 0.28 * eased, opacity: min(1, Double(eased) * 1.2))
                    }
                }
                .padding(.horizontal, horizontalPadding)
            }
        }
    }

    /// Standard Agent row trailing action with fluid 120Hz circle -> full-gutter pill morph.
    private func standardFullSwipeTrailingAction(
        _ item: SwipeActionItem,
        exposed: CGFloat,
        arm: CGFloat,
        pop: CGFloat,
        isCommitting: Bool
    ) -> some View {
        let revealP = trailingRevealWidth > 0 ? min(1, exposed / trailingRevealWidth) : 0
        let easedReveal = smoothstep(revealP)
        let clampedArm = clamp01(arm)

        let preArmSpan = max(1, animator.armThreshold - trailingRevealWidth)
        let preArmPull = clamp01((exposed - trailingRevealWidth) / preArmSpan)

        // Smooth morph dimensions from 46x46 circle -> full-gutter rounded pill
        let baseCircleWidth: CGFloat = 46 + preArmPull * 12
        let armedPillWidth: CGFloat = max(124, exposed - 16)
        let rawPillWidth = max(46, lerp(baseCircleWidth, armedPillWidth, arm))
        let pillWidth = isCommitting ? rawPillWidth : min(max(46, exposed - 8), rawPillWidth)
        let pillHeight = max(44, lerp(46, 52, arm))
        let cornerRadius = max(14, lerp(23, 16, clampedArm))

        // Vertical centering: circle sits slightly high to leave room for caption; armed pill centers cleanly.
        let pillYOffset = lerp(-9, 0, clampedArm)

        let overallScale = 0.68 + 0.32 * easedReveal
        let overallOpacity = min(1, Double(easedReveal) * 1.25)
        let captionOpacity = max(0, Double(1 - clampedArm * 1.65)) * overallOpacity
        let armedTextOpacity = max(0, Double((clampedArm - 0.16) / 0.84))
        let iconScale = 1.0 + max(-0.08, pop * 0.14) + preArmPull * 0.05 * (1 - clampedArm)

        let armedDisplayTitle = isCommitting ? L("已清理", "Cleared") : (item.fullSwipeTitle ?? item.title)
        let armedDisplayIcon = isCommitting ? "checkmark" : item.systemImage

        // Bias armed label slightly toward the sliding row's trailing edge only when pulled very wide.
        let leadingBias = max(0, (pillWidth - 176) * 0.32 * clampedArm)
        let anchorTrailingForCommit = isCommitting && clampedArm > 0.01
        let pillShape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)

        return HStack(spacing: 0) {
            Spacer(minLength: 0)
            Button {
                animator.triggerButtonAction(item)
            } label: {
                ZStack {
                    // Morphing monochrome badge / full-gutter pill.
                    // Keep the pill shape sized strictly to (pillWidth, pillHeight) and clip overlays inside
                    // so the hidden fixedSize "松手清理" label never stretches the 46x46 circle when unarmed.
                    pillShape
                        .fill(item.background)
                        .frame(width: pillWidth, height: pillHeight)
                        .overlay {
                            ZStack {
                                // Unarmed centered circle icon
                                Image(systemName: item.systemImage)
                                    .font(.system(size: 18, weight: .semibold))
                                    .foregroundStyle(item.foreground)
                                    .scaleEffect(iconScale)
                                    .opacity(max(0, Double(1 - clampedArm * 1.8)))

                                // Armed inline icon + "松手清理" / "已清理"
                                HStack(spacing: 6) {
                                    Image(systemName: armedDisplayIcon)
                                        .font(.system(size: 16, weight: .semibold))
                                        .scaleEffect(1.0 + max(-0.08, pop * 0.16))
                                    Text(armedDisplayTitle)
                                        .font(.system(size: 13.5, weight: .semibold))
                                        .lineLimit(1)
                                        .fixedSize(horizontal: true, vertical: false)
                                }
                                .foregroundStyle(item.foreground)
                                .padding(.trailing, leadingBias)
                                .scaleEffect(0.88 + 0.12 * clampedArm)
                                .opacity(armedTextOpacity)
                            }
                            .frame(width: pillWidth, height: pillHeight)
                            .clipShape(pillShape)
                        }
                        .overlay(
                            pillShape
                                .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                        )
                        .offset(y: pillYOffset)

                    // Bottom caption ("清理") fades smoothly away as the circle expands into the pill
                    Text(item.title)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(item.labelColor)
                        .lineLimit(1)
                        .offset(y: 25.5 - 6 * clampedArm)
                        .scaleEffect(1 - 0.12 * clampedArm)
                        .opacity(captionOpacity)
                }
                .frame(
                    width: anchorTrailingForCommit ? max(exposed, pillWidth + 16) : max(exposed, 1),
                    alignment: anchorTrailingForCommit ? .trailing : .center
                )
                .padding(.trailing, anchorTrailingForCommit ? 8 : 0)
                .frame(maxHeight: .infinity)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .scaleEffect(overallScale)
            .opacity(overallOpacity)
            .accessibilityLabel(item.title)
        }
    }

    private func standardStaticTrailingAction(_ item: SwipeActionItem, exposed: CGFloat) -> some View {
        let revealP = trailingRevealWidth > 0 ? min(1, exposed / trailingRevealWidth) : 0
        let eased = smoothstep(revealP)
        let overscroll = max(0, exposed - trailingRevealWidth)
        let scale = 0.68 + 0.32 * eased + min(0.04, overscroll / 700)
        let opacity = min(1, Double(eased) * 1.25)

        return HStack(spacing: 0) {
            Spacer(minLength: 0)
            circularActionButton(item, scale: scale, opacity: opacity)
                .frame(width: max(exposed, 1), alignment: .center)
        }
    }

    /// Compact Sub-topic row trailing pill that smoothly stretches to fill the gutter and morphs into "松手清理".
    private func compactTrailingAction(
        _ item: SwipeActionItem,
        exposed: CGFloat,
        arm: CGFloat,
        pop: CGFloat,
        isCommitting: Bool
    ) -> some View {
        let revealP = trailingRevealWidth > 0 ? min(1, exposed / trailingRevealWidth) : 0
        let eased = smoothstep(revealP)
        let clampedArm = clamp01(arm)
        let allowsFull = item.fullSwipeBehavior != .none

        // Shrink the 6pt leading gap gracefully to 0 only as the row finishes sweeping completely off-screen.
        let gapProgress = clamp01((animator.rowWidth - exposed) / 18)
        let leadingGap: CGFloat = allowsFull ? 6 * gapProgress : 6
        let availableWidth = max(0, exposed - leadingGap)

        let restPillWidth = actionSlotWidth - 2
        let pillWidth: CGFloat = allowsFull
            ? max(min(restPillWidth, max(44, availableWidth)), availableWidth)
            : restPillWidth

        let scale = allowsFull
            ? (0.86 + 0.14 * eased)
            : (0.84 + 0.16 * eased + min(0.03, max(0, exposed - trailingRevealWidth) / 800))
        let opacity = min(1, Double(eased) * 1.3)

        let armedDisplayTitle = isCommitting ? L("已清理", "Cleared") : (item.fullSwipeTitle ?? item.title)
        let armedDisplayIcon = isCommitting ? "checkmark" : item.systemImage
        let leadingBias = allowsFull ? max(0, (pillWidth - 168) * 0.32 * clampedArm) : 0
        let compactShape = RoundedRectangle(cornerRadius: style.pillCornerRadius, style: .continuous)
        let isCard = style == .card
        let pillHeight: CGFloat? = isCard ? nil : 32
        let pillMaxHeight: CGFloat? = isCard ? .infinity : nil
        let restIconSize: CGFloat = isCard ? 13 : 11.5
        let armedIconSize: CGFloat = isCard ? 13.5 : 12
        let labelSize: CGFloat = isCard ? 12.5 : 12

        return HStack(spacing: 0) {
            Spacer(minLength: 0)
            Button {
                animator.triggerButtonAction(item)
            } label: {
                compactShape
                    .fill(item.background)
                    .frame(width: max(pillWidth, 1), height: pillHeight)
                    .frame(maxHeight: pillMaxHeight)
                    .overlay {
                        Group {
                            if allowsFull {
                                ZStack {
                                    HStack(spacing: 4) {
                                        Image(systemName: item.systemImage)
                                            .font(.system(size: restIconSize, weight: .semibold))
                                        Text(item.title)
                                            .font(.system(size: labelSize, weight: .semibold))
                                            .lineLimit(1)
                                    }
                                    .opacity(max(0, Double(1 - clampedArm * 1.75)))
                                    .scaleEffect(1 - 0.08 * clampedArm)

                                    HStack(spacing: 5) {
                                        Image(systemName: armedDisplayIcon)
                                            .font(.system(size: armedIconSize, weight: .semibold))
                                            .scaleEffect(1.0 + max(-0.08, pop * 0.16))
                                        Text(armedDisplayTitle)
                                            .font(.system(size: labelSize, weight: .semibold))
                                            .lineLimit(1)
                                            .fixedSize(horizontal: true, vertical: false)
                                    }
                                    .padding(.trailing, leadingBias)
                                    .opacity(max(0, Double((clampedArm - 0.16) / 0.84)))
                                    .scaleEffect(0.88 + 0.12 * clampedArm)
                                }
                                .foregroundStyle(item.foreground)
                            } else {
                                HStack(spacing: 4) {
                                    Image(systemName: item.systemImage)
                                        .font(.system(size: restIconSize, weight: .semibold))
                                    Text(item.title)
                                        .font(.system(size: labelSize, weight: .semibold))
                                        .lineLimit(1)
                                }
                                .foregroundStyle(item.foreground)
                            }
                        }
                        .frame(width: max(pillWidth, 1), height: pillHeight)
                        .frame(maxHeight: pillMaxHeight)
                        .clipShape(compactShape)
                    }
                    .overlay(
                        compactShape
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .contentShape(compactShape)
            }
            .buttonStyle(.plain)
            .scaleEffect(scale, anchor: .trailing)
            .opacity(opacity)
            .accessibilityLabel(item.title)
        }
    }

    private func circularActionButton(_ item: SwipeActionItem, scale: CGFloat, opacity: Double) -> some View {
        Button {
            animator.triggerButtonAction(item)
        } label: {
            VStack(spacing: 5) {
                Image(systemName: item.systemImage)
                    .font(.system(size: 18, weight: .semibold))
                    .foregroundStyle(item.foreground)
                    .frame(width: 46, height: 46)
                    .background(item.background, in: Circle())
                    .overlay(
                        Circle()
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )

                Text(item.title)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(item.labelColor)
                    .lineLimit(1)
            }
            .frame(width: actionSlotWidth - 4)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .scaleEffect(scale)
        .opacity(opacity)
        .accessibilityLabel(item.title)
    }

    private func clamp01(_ v: CGFloat) -> CGFloat {
        min(1, max(0, v))
    }

    private func smoothstep(_ t: CGFloat) -> CGFloat {
        let x = clamp01(t)
        return x * x * (3 - 2 * x)
    }

    private func lerp(_ a: CGFloat, _ b: CGFloat, _ t: CGFloat) -> CGFloat {
        a + (b - a) * t
    }
}

private struct SwipeRowClipModifier: ViewModifier {
    let style: SwipeRowStyle

    func body(content: Content) -> some View {
        if style.isInlinePill {
            content.clipShape(RoundedRectangle(cornerRadius: style.pillCornerRadius, style: .continuous))
        } else {
            content.clipped()
        }
    }
}

// MARK: - Lightweight Row Bounds Anchor (Registers Once With Shared Coordinator)

private struct SwipeRowPanRegistrationView: UIViewRepresentable {
    let rowId: String
    let coordinator: SwipeRowCoordinator
    let animator: SwipeRowAnimator

    func makeUIView(context: Context) -> SwipeRowAnchorView {
        let view = SwipeRowAnchorView()
        view.configure(rowId: rowId, coordinator: coordinator, animator: animator)
        return view
    }

    func updateUIView(_ uiView: SwipeRowAnchorView, context: Context) {
        uiView.configure(rowId: rowId, coordinator: coordinator, animator: animator)
    }

    static func dismantleUIView(_ uiView: SwipeRowAnchorView, coordinator: ()) {
        uiView.teardown()
    }
}

private final class SwipeRowAnchorView: UIView {
    private var rowId: String = ""
    private weak var coordinator: SwipeRowCoordinator?
    private weak var animator: SwipeRowAnimator?
    private var hasAttachedScrollView = false

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        isUserInteractionEnabled = false
    }

    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(rowId: String, coordinator: SwipeRowCoordinator, animator: SwipeRowAnimator) {
        if self.rowId == rowId, self.coordinator === coordinator, self.animator === animator, hasAttachedScrollView {
            return
        }
        let rowIdChanged = !self.rowId.isEmpty && self.rowId != rowId
        if rowIdChanged, let oldCoord = self.coordinator, let oldAnim = self.animator {
            oldCoord.unregister(rowId: self.rowId, animator: oldAnim)
        }
        self.rowId = rowId
        self.coordinator = coordinator
        self.animator = animator
        if window != nil {
            registerIfMounted()
        }
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        if window == nil {
            hasAttachedScrollView = false
            if let coordinator, let animator, !rowId.isEmpty {
                coordinator.unregister(rowId: rowId, animator: animator)
                animator.handleDetachedFromWindow()
            }
        } else {
            registerIfMounted()
        }
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        if bounds.width > 1, let animator {
            animator.rowWidth = bounds.width
        }
        if window != nil && !hasAttachedScrollView {
            registerIfMounted()
        }
    }

    func teardown() {
        if let coordinator, let animator, !rowId.isEmpty {
            coordinator.unregister(rowId: rowId, animator: animator)
        }
        animator?.teardown()
        hasAttachedScrollView = false
    }

    private func registerIfMounted() {
        guard window != nil, let coordinator, let animator, !rowId.isEmpty else { return }
        if bounds.width > 1 {
            animator.rowWidth = bounds.width
        }
        coordinator.register(rowId: rowId, anchorView: self, animator: animator)
        if !hasAttachedScrollView, let scrollView = findEnclosingScrollView() {
            coordinator.attachIfNeeded(scrollView: scrollView)
            hasAttachedScrollView = true
        }
    }

    private func findEnclosingScrollView() -> UIScrollView? {
        var cur = superview
        while let v = cur {
            if let sv = v as? UIScrollView {
                return sv
            }
            cur = v.superview
        }
        return nil
    }
}
