import SwiftUI
import UIKit

/// Lightweight imperative notification channel so live-text fast-path deltas can mark
/// a scrolled-up timeline as having unseen tail output without triggering SwiftUI body rebuilds.
@MainActor
final class TimelineLiveActivityNotifier {
    static let shared = TimelineLiveActivityNotifier()
    private var handlers: [ObjectIdentifier: (_ chatKey: String, _ sessionId: String?, _ agentKey: String?) -> Void] = [:]

    func register(_ owner: AnyObject, handler: @escaping (_ chatKey: String, _ sessionId: String?, _ agentKey: String?) -> Void) {
        handlers[ObjectIdentifier(owner)] = handler
    }

    func unregister(id: ObjectIdentifier) {
        handlers.removeValue(forKey: id)
    }

    func unregister(_ owner: AnyObject) {
        handlers.removeValue(forKey: ObjectIdentifier(owner))
    }

    func notify(chatKey: String, sessionId: String?, agentKey: String?) {
        guard !handlers.isEmpty else { return }
        for handler in handlers.values {
            handler(chatKey, sessionId, agentKey)
        }
    }
}

// MARK: - Persistent Per-Conversation Row Height Cache

/// Optional opt-in for timeline items whose stable `id` can switch between distinct vertical
/// layouts (e.g. a folded single-line cleared topic row vs. a full expanded topic card).
/// Distinct height keys keep `TimelineHeightStore` measurements isolated per layout variant
/// and allow `TimelineCollectionViewController` to refresh geometry cleanly across visible
/// and off-screen rows whenever a variant flips.
protocol TimelineHeightVaryingItem {
    var timelineHeightKey: String { get }
    var timelineEstimatedHeight: CGFloat? { get }
}

extension TimelineHeightVaryingItem {
    var timelineEstimatedHeight: CGFloat? { nil }
}

/// Bounded in-memory cache of exact measured row heights keyed by `(conversationKey, widthBucket)`
/// so recycling, switching back to a conversation, and upward scrolling have exact row geometry.
@MainActor
final class TimelineHeightStore {
    static let shared = TimelineHeightStore()

    private let maxConversations = 48
    private var heightsByBucketKey: [String: [String: CGFloat]] = [:]
    private var lruOrder: [String] = []

    private init() {}

    private func bucketKey(conversationKey: String, width: CGFloat) -> String {
        let bucket = Int(width.rounded())
        return "\(conversationKey)|\(bucket)"
    }

    func bucket(conversationKey: String, width: CGFloat) -> [String: CGFloat]? {
        guard !conversationKey.isEmpty, width > 1 else { return nil }
        return heightsByBucketKey[bucketKey(conversationKey: conversationKey, width: width)]
    }

    func height(for itemID: String, conversationKey: String, width: CGFloat) -> CGFloat? {
        guard !conversationKey.isEmpty, width > 1 else { return nil }
        let key = bucketKey(conversationKey: conversationKey, width: width)
        return heightsByBucketKey[key]?[itemID]
    }

    func setHeight(_ height: CGFloat, for itemID: String, conversationKey: String, width: CGFloat) {
        guard !conversationKey.isEmpty, width > 1, height > 1 else { return }
        let key = bucketKey(conversationKey: conversationKey, width: width)
        heightsByBucketKey[key, default: [:]][itemID] = height
        if lruOrder.last != key {
            touch(key)
        }
    }

    func prune(conversationKey: String, retaining validIDs: Set<String>) {
        guard !conversationKey.isEmpty else { return }
        let prefix = "\(conversationKey)|"
        for key in Array(heightsByBucketKey.keys) where key.hasPrefix(prefix) {
            guard var map = heightsByBucketKey[key], map.count > validIDs.count * 2 + 64 else { continue }
            map = map.filter { entryKey, _ in
                let baseID = entryKey.split(separator: "\u{1F}", maxSplits: 1).first.map(String.init) ?? entryKey
                return validIDs.contains(baseID)
            }
            heightsByBucketKey[key] = map
        }
    }

    private func touch(_ key: String) {
        if let idx = lruOrder.firstIndex(of: key) {
            lruOrder.remove(at: idx)
        }
        lruOrder.append(key)
        while lruOrder.count > maxConversations {
            let evicted = lruOrder.removeFirst()
            heightsByBucketKey.removeValue(forKey: evicted)
        }
    }
}

// MARK: - Streaming Scroll Anchor & Bottom-Follow Policy

/// Pure, UIKit-independent scroll anchoring and bottom-follow state machine shared by
/// `TimelineCollectionLayout` and `TimelineCollectionViewController`.
///
/// Design invariants (aligned with Lever Web's TanStack Virtual `anchorTo: "end"` / #1218
/// and `use-stick-to-bottom`):
/// 1. **Bottom-follow only when pinned & idle**: auto-follow tracks content height growth
///    exclusively when `following == true` and the user is neither touching nor scrolling.
/// 2. **First-measure vs. re-measure anchor rule when unpinned**:
///    - First measurement (`wasUnmeasured == true`, estimate -> actual) compensates items
///      whose top is above the viewport edge (or crossed upward above an already-measured
///      visible turn during a fast flick), preventing history jumps when scrolling up.
///    - Subsequent re-measurement (`wasUnmeasured == false`, e.g. streaming text growth,
///      async Markdown completion, expanding tool steps) compensates **only** items strictly
///      above the viewport (`maxY <= visibleTop + 1`). Items straddling `visibleTop`
///      (`minY < visibleTop < maxY`) keep their top origin fixed so bottom growth never
///      drags the user's reading line downward.
/// 3. **Intent-driven hysteresis**:
///    - Any upward user drag beyond `upwardUnpinTravel` (accumulated across frames so slow
///      120Hz drags unpin reliably) immediately breaks bottom-follow, ignoring rebound from
///      bottom rubber-band overscroll.
///    - Re-pinning requires scrolling back **down** within `bottomPinThreshold`, landing
///      flush at the bottom edge (`flushBottomTolerance`), fitting within one viewport, or
///      an explicit jump/send action.
enum TimelineScrollPolicy {
    static let bottomPinThreshold: CGFloat = 20
    static let flushBottomTolerance: CGFloat = 2
    static let upwardUnpinTravel: CGFloat = 4
    static let downwardIntentTravel: CGFloat = 4
    static let velocityIntentThreshold: CGFloat = 60

    static func effectiveUpwardDeltaY(
        userDeltaY: CGFloat,
        offsetY: CGFloat,
        maxOffsetY: CGFloat
    ) -> CGFloat {
        guard userDeltaY < 0, offsetY < maxOffsetY else { return 0 }
        let previousOffsetY = offsetY - userDeltaY
        if previousOffsetY > maxOffsetY {
            return offsetY - maxOffsetY
        }
        return userDeltaY
    }

    enum SelfSizingCompensationMode: Equatable {
        case anchoredItem(itemIndex: Int, anchorIndex: Int)
        case programmaticBottomGlide
        case preserveReadingPosition(isScrollingUp: Bool, isRecentlyTapped: Bool, hasMeasuredVisibleItemBelow: Bool)
        case followingBottom
    }

    static func shouldCompensateAboveResize(
        originalMinY: CGFloat,
        originalMaxY: CGFloat,
        visibleTop: CGFloat,
        wasUnmeasured: Bool,
        mode: SelfSizingCompensationMode
    ) -> Bool {
        let topEdge = visibleTop + 1
        let strictlyAbove = originalMaxY <= topEdge
        let startsAbove = originalMinY < topEdge

        switch mode {
        case .anchoredItem(let itemIndex, let anchorIndex):
            return itemIndex < anchorIndex

        case .programmaticBottomGlide:
            return strictlyAbove || (wasUnmeasured && startsAbove)

        case .preserveReadingPosition(let isScrollingUp, let isRecentlyTapped, let hasMeasuredVisibleItemBelow):
            if isRecentlyTapped && !strictlyAbove {
                return false
            }
            if strictlyAbove {
                return true
            }
            if wasUnmeasured {
                return startsAbove || (isScrollingUp && visibleTop > 1.0 && hasMeasuredVisibleItemBelow)
            }
            return false

        case .followingBottom:
            return false
        }
    }
}

struct TimelineFollowTracker: Equatable {
    enum UserScrollIntent: Equatable {
        case neutral
        case awayFromBottom
        case towardBottom
    }

    private(set) var intent: UserScrollIntent = .neutral
    private(set) var directionalTravelY: CGFloat = 0

    mutating func beginGesture() {
        reset()
    }

    mutating func reset() {
        intent = .neutral
        directionalTravelY = 0
    }

    mutating func recordUserScroll(
        userDeltaY: CGFloat,
        offsetY: CGFloat,
        minOffsetY: CGFloat,
        maxOffsetY: CGFloat,
        panVelocityY: CGFloat?,
        currentlyFollowing: Bool
    ) -> Bool {
        guard maxOffsetY > minOffsetY + 0.5 else {
            return true
        }
        let distanceFromBottom = max(0, maxOffsetY - offsetY)
        let effectiveUpwardDelta = TimelineScrollPolicy.effectiveUpwardDeltaY(
            userDeltaY: userDeltaY,
            offsetY: offsetY,
            maxOffsetY: maxOffsetY
        )

        if effectiveUpwardDelta < -0.05 {
            directionalTravelY = min(0, directionalTravelY) + effectiveUpwardDelta
            if directionalTravelY <= -TimelineScrollPolicy.upwardUnpinTravel
                || (panVelocityY ?? 0) > TimelineScrollPolicy.velocityIntentThreshold {
                intent = .awayFromBottom
            }
        } else if userDeltaY > 0.05 {
            directionalTravelY = max(0, directionalTravelY) + userDeltaY
            if directionalTravelY >= TimelineScrollPolicy.downwardIntentTravel
                || (panVelocityY ?? 0) < -TimelineScrollPolicy.velocityIntentThreshold {
                intent = .towardBottom
            }
        }

        if intent == .awayFromBottom {
            return false
        }
        if distanceFromBottom <= TimelineScrollPolicy.flushBottomTolerance {
            return true
        }
        if distanceFromBottom <= TimelineScrollPolicy.bottomPinThreshold {
            return intent == .towardBottom ? true : currentlyFollowing
        }
        return false
    }

    mutating func settle(
        minOffsetY: CGFloat,
        maxOffsetY: CGFloat,
        offsetY: CGFloat,
        currentlyFollowing: Bool
    ) -> Bool {
        let previousIntent = intent
        reset()
        guard maxOffsetY > minOffsetY + 0.5 else {
            return true
        }
        let distanceFromBottom = max(0, maxOffsetY - offsetY)
        if distanceFromBottom <= TimelineScrollPolicy.flushBottomTolerance {
            return true
        }
        if previousIntent == .awayFromBottom {
            return false
        }
        if distanceFromBottom <= TimelineScrollPolicy.bottomPinThreshold {
            return previousIntent == .towardBottom ? true : currentlyFollowing
        }
        return false
    }
}

// MARK: - Anchor-Locked Single-Column Timeline Layout

private final class TimelineSelfSizingInvalidationContext: UICollectionViewLayoutInvalidationContext {
    var isSelfSizingIncremental = false
}

/// Single-column upright chat timeline layout engineered for zero-jump scrolling:
/// - O(log N) visible-rect layout queries with binary search
/// - Atomic `contentOffsetAdjustment` during self-sizing so earlier cells materializing or resizing
///   above the reading line grow upward without shifting visible content or killing momentum
/// - Anchor-exact `targetContentOffset(forProposedContentOffset:)` during top history prepends
/// - Top alignment for short chats, instant bottom anchoring for long chats and live streaming
@MainActor
final class TimelineCollectionLayout: UICollectionViewLayout {
    struct PendingAnchor {
        let id: String
        let oldMinY: CGFloat
        let oldOffsetY: CGFloat
    }

    var conversationKey: String = ""
    var itemIDs: [String] = []
    var itemHeightKeys: [String] = []
    var itemEstimatedHeights: [CGFloat?] = []
    var topHeaderHeight: CGFloat = 0

    let horizontalInset: CGFloat = 15
    let topPadding: CGFloat = 12
    let bottomPadding: CGFloat = 16
    let headerBottomSpacing: CGFloat = 6
    let interItemSpacing: CGFloat = 14
    let defaultEstimatedHeight: CGFloat = 180

    var isFollowingBottom: Bool = true
    var isUserInteracting: Bool = false
    var isProgrammaticAnimating: Bool = false
    var isScrollingUp: Bool = false
    var activeAnchorID: String? = nil
    var pendingPrependAnchor: PendingAnchor? = nil

    private var recentlyTappedID: String? = nil
    private var recentlyTappedUntil: ContinuousClock.Instant? = nil
    private var inlineResizeID: String? = nil
    private var inlineResizeUntil: ContinuousClock.Instant? = nil

    private(set) var headerFrame: CGRect = .zero
    private(set) var frames: [CGRect] = []
    private(set) var indexByID: [String: Int] = [:]
    private(set) var totalHeight: CGFloat = 0
    private var lastPreparedWidth: CGFloat = 0
    private var lastPreparedBucketKey: String = ""
    private var measuredItemKeys: Set<String> = []
    private var fallbackHeights: [String: CGFloat] = [:]
    private var unconsumedOffsetAdjustmentY: CGFloat = 0
    private var pendingBottomPinVerification: Bool = false
    private var pendingInlineResizeFollowSync: Bool = false
    private var skipNextPrepare: Bool = false

    override class var invalidationContextClass: AnyClass {
        TimelineSelfSizingInvalidationContext.self
    }

    override func invalidateLayout(with context: UICollectionViewLayoutInvalidationContext) {
        if let selfSizing = context as? TimelineSelfSizingInvalidationContext,
           selfSizing.isSelfSizingIncremental,
           !context.invalidateEverything,
           !context.invalidateDataSourceCounts {
            skipNextPrepare = true
        } else {
            skipNextPrepare = false
        }
        super.invalidateLayout(with: context)
    }

    var onLayoutMetricsUpdated: (() -> Void)?
    var onProgrammaticAboveHeightShift: ((CGFloat) -> Void)?

    func recordExternalOffsetAdjustmentY(_ dy: CGFloat) {
        unconsumedOffsetAdjustmentY += dy
    }

    func consumeOffsetAdjustmentY() -> CGFloat {
        let value = unconsumedOffsetAdjustmentY
        unconsumedOffsetAdjustmentY = 0
        return value
    }

    func consumeBottomPinVerification() -> Bool {
        let value = pendingBottomPinVerification
        pendingBottomPinVerification = false
        return value
    }

    func consumeInlineResizeFollowSync() -> Bool {
        let value = pendingInlineResizeFollowSync
        pendingInlineResizeFollowSync = false
        return value
    }

    func resetTransientAdjustments() {
        unconsumedOffsetAdjustmentY = 0
        pendingBottomPinVerification = false
        pendingInlineResizeFollowSync = false
        clearInlineResize()
    }

    private func heightKey(at index: Int) -> String {
        index < itemHeightKeys.count ? itemHeightKeys[index] : itemIDs[index]
    }

    private func estimatedHeight(at index: Int) -> CGFloat {
        (index < itemEstimatedHeights.count ? itemEstimatedHeights[index] : nil) ?? defaultEstimatedHeight
    }

    private func hasMeasuredVisibleItemBelow(index: Int, visibleBottom: CGFloat) -> Bool {
        let next = index + 1
        guard next < frames.count, frames.count == itemIDs.count else { return false }
        for i in next..<frames.count {
            if frames[i].minY >= visibleBottom {
                break
            }
            if measuredItemKeys.contains(heightKey(at: i)) {
                return true
            }
        }
        return false
    }

    func markRecentlyTapped(itemID: String) {
        recentlyTappedID = itemID
        recentlyTappedUntil = ContinuousClock.now.advanced(by: .milliseconds(650))
    }

    func markInlineResize(itemID: String, duration: Duration) {
        inlineResizeID = itemID
        inlineResizeUntil = ContinuousClock.now.advanced(by: duration)
        markRecentlyTapped(itemID: itemID)
    }

    func clearInlineResize() {
        inlineResizeID = nil
        inlineResizeUntil = nil
    }

    private func isInlineResizing(itemID: String) -> Bool {
        guard inlineResizeID == itemID, let until = inlineResizeUntil else { return false }
        if ContinuousClock.now < until { return true }
        inlineResizeID = nil
        inlineResizeUntil = nil
        return false
    }

    private func isRecentlyTapped(itemID: String) -> Bool {
        guard recentlyTappedID == itemID, let until = recentlyTappedUntil else { return false }
        if ContinuousClock.now < until { return true }
        recentlyTappedID = nil
        recentlyTappedUntil = nil
        return false
    }

    var contentWidth: CGFloat {
        guard let cv = collectionView else { return 0 }
        return max(0, cv.bounds.width - horizontalInset * 2)
    }

    func frame(for itemID: String) -> CGRect? {
        guard let idx = indexByID[itemID], idx < frames.count else { return nil }
        return frames[idx]
    }

    func index(for itemID: String) -> Int? {
        indexByID[itemID]
    }

    /// Returns the visually topmost item intersecting `visibleTop` along with its offset
    /// `frame.minY - visibleTop` (<= 0 if scrolled partially past the top of a tall item).
    func topmostVisibleItem(visibleTop: CGFloat) -> (id: String, index: Int, offsetFromTop: CGFloat)? {
        guard !frames.isEmpty, frames.count == itemIDs.count else { return nil }
        var lo = 0
        var hi = frames.count
        while lo < hi {
            let mid = (lo + hi) / 2
            if frames[mid].maxY <= visibleTop + 0.5 {
                lo = mid + 1
            } else {
                hi = mid
            }
        }
        let idx = min(lo, frames.count - 1)
        let f = frames[idx]
        return (itemIDs[idx], idx, f.minY - visibleTop)
    }

    override func prepare() {
        super.prepare()
        guard let cv = collectionView else { return }
        let boundsWidth = cv.bounds.width
        if skipNextPrepare {
            skipNextPrepare = false
            if frames.count == itemIDs.count && abs(boundsWidth - lastPreparedWidth) <= 0.5 {
                return
            }
        }
        lastPreparedWidth = boundsWidth
        let width = max(0, boundsWidth - horizontalInset * 2)

        frames.removeAll(keepingCapacity: true)
        frames.reserveCapacity(itemIDs.count)
        indexByID.removeAll(keepingCapacity: true)
        indexByID.reserveCapacity(itemIDs.count)

        guard !itemIDs.isEmpty else {
            headerFrame = .zero
            totalHeight = 0
            return
        }

        var y = topPadding
        if topHeaderHeight > 0.5 {
            headerFrame = CGRect(x: horizontalInset, y: y, width: width, height: topHeaderHeight)
            y += topHeaderHeight + headerBottomSpacing
        } else {
            headerFrame = .zero
        }

        let heightStore = TimelineHeightStore.shared
        let bucketKey = "\(conversationKey)|\(Int(width.rounded()))"
        if bucketKey != lastPreparedBucketKey {
            lastPreparedBucketKey = bucketKey
            measuredItemKeys.removeAll(keepingCapacity: true)
            fallbackHeights.removeAll(keepingCapacity: true)
        }
        let bucketMap = heightStore.bucket(conversationKey: conversationKey, width: width)
        for (idx, id) in itemIDs.enumerated() {
            let hKey = heightKey(at: idx)
            let cached = bucketMap?[hKey] ?? fallbackHeights[hKey]
            if cached != nil {
                measuredItemKeys.insert(hKey)
            }
            let h = cached ?? estimatedHeight(at: idx)
            frames.append(CGRect(x: horizontalInset, y: y, width: width, height: h))
            indexByID[id] = idx
            y += h + interItemSpacing
        }
        totalHeight = max(0, y - interItemSpacing + bottomPadding)
    }

    override var collectionViewContentSize: CGSize {
        guard let cv = collectionView else { return .zero }
        return CGSize(width: cv.bounds.width, height: totalHeight)
    }

    override func shouldInvalidateLayout(forBoundsChange newBounds: CGRect) -> Bool {
        abs(newBounds.width - lastPreparedWidth) > 0.5
    }

    override func layoutAttributesForElements(in rect: CGRect) -> [UICollectionViewLayoutAttributes]? {
        var result: [UICollectionViewLayoutAttributes] = []
        if topHeaderHeight > 0.5, headerFrame.maxY >= rect.minY, headerFrame.minY <= rect.maxY {
            let headerAttr = UICollectionViewLayoutAttributes(
                forSupplementaryViewOfKind: UICollectionView.elementKindSectionHeader,
                with: IndexPath(item: 0, section: 0)
            )
            headerAttr.frame = headerFrame
            result.append(headerAttr)
        }
        guard !frames.isEmpty else { return result }

        // Binary search for first cell whose bottom enters `rect`.
        var lo = 0
        var hi = frames.count
        while lo < hi {
            let mid = (lo + hi) / 2
            if frames[mid].maxY < rect.minY {
                lo = mid + 1
            } else {
                hi = mid
            }
        }
        var idx = lo
        while idx < frames.count && frames[idx].minY <= rect.maxY {
            let attr = UICollectionViewLayoutAttributes(forCellWith: IndexPath(item: idx, section: 0))
            attr.frame = frames[idx]
            result.append(attr)
            idx += 1
        }
        return result
    }

    override func layoutAttributesForItem(at indexPath: IndexPath) -> UICollectionViewLayoutAttributes? {
        guard indexPath.section == 0, indexPath.item >= 0, indexPath.item < frames.count else { return nil }
        let attr = UICollectionViewLayoutAttributes(forCellWith: indexPath)
        attr.frame = frames[indexPath.item]
        return attr
    }

    override func layoutAttributesForSupplementaryView(
        ofKind elementKind: String,
        at indexPath: IndexPath
    ) -> UICollectionViewLayoutAttributes? {
        guard elementKind == UICollectionView.elementKindSectionHeader,
              topHeaderHeight > 0.5,
              indexPath.section == 0,
              indexPath.item == 0 else {
            return nil
        }
        let attr = UICollectionViewLayoutAttributes(forSupplementaryViewOfKind: elementKind, with: indexPath)
        attr.frame = headerFrame
        return attr
    }

    override func shouldInvalidateLayout(
        forPreferredLayoutAttributes preferredAttributes: UICollectionViewLayoutAttributes,
        withOriginalAttributes originalAttributes: UICollectionViewLayoutAttributes
    ) -> Bool {
        guard preferredAttributes.representedElementCategory == .cell,
              originalAttributes.indexPath.section == 0,
              originalAttributes.indexPath.item < frames.count else {
            return false
        }
        let newHeight = ceil(preferredAttributes.size.height)
        let currentHeight = frames[originalAttributes.indexPath.item].height
        return newHeight > 1 && abs(newHeight - currentHeight) > 0.5
    }

    override func invalidationContext(
        forPreferredLayoutAttributes preferredAttributes: UICollectionViewLayoutAttributes,
        withOriginalAttributes originalAttributes: UICollectionViewLayoutAttributes
    ) -> UICollectionViewLayoutInvalidationContext {
        let context = super.invalidationContext(
            forPreferredLayoutAttributes: preferredAttributes,
            withOriginalAttributes: originalAttributes
        )
        guard let cv = collectionView,
              preferredAttributes.representedElementCategory == .cell,
              originalAttributes.indexPath.section == 0 else {
            return context
        }
        let idx = originalAttributes.indexPath.item
        guard idx >= 0, idx < itemIDs.count, idx < frames.count else { return context }

        let id = itemIDs[idx]
        let hKey = heightKey(at: idx)
        let width = contentWidth
        let oldHeight = frames[idx].height
        let newHeight = ceil(preferredAttributes.size.height)
        let delta = newHeight - oldHeight
        guard newHeight > 1, abs(delta) > 0.5 else { return context }

        let heightStore = TimelineHeightStore.shared
        let storedHeight = heightStore.height(for: hKey, conversationKey: conversationKey, width: width)
        let wasUnmeasured = (storedHeight == nil) && !measuredItemKeys.contains(hKey)
        heightStore.setHeight(newHeight, for: hKey, conversationKey: conversationKey, width: width)
        measuredItemKeys.insert(hKey)
        if conversationKey.isEmpty {
            fallbackHeights[hKey] = newHeight
        }

        // Update cached frames and total height immediately so multiple self-sizing passes
        // within a single layout cycle never compound stale deltas.
        let insetTop = cv.adjustedContentInset.top
        let insetBottom = cv.adjustedContentInset.bottom
        let minOffsetY = -insetTop
        let currentOffsetY = cv.contentOffset.y
        let visibleTop = currentOffsetY + insetTop
        let visibleBottom = currentOffsetY + cv.bounds.height - insetBottom
        let originalFrame = frames[idx]
        let hasMeasuredBelow = hasMeasuredVisibleItemBelow(index: idx, visibleBottom: visibleBottom)
        frames[idx].size.height = newHeight
        if idx + 1 < frames.count {
            for i in (idx + 1)..<frames.count {
                frames[i].origin.y += delta
            }
        }
        totalHeight = max(0, totalHeight + delta)

        let newMaxOffsetY = max(minOffsetY, totalHeight - cv.bounds.height + insetBottom)
        let isActivelyInteracting = isUserInteracting || cv.isTracking || cv.isDragging || cv.isDecelerating

        let isInlineResize = isInlineResizing(itemID: id) && originalFrame.maxY > visibleTop + 1
        let isTapped = isInlineResize || isRecentlyTapped(itemID: id)

        let compensationMode: TimelineScrollPolicy.SelfSizingCompensationMode
        if let anchorID = activeAnchorID, let anchorIdx = indexByID[anchorID] {
            compensationMode = .anchoredItem(itemIndex: idx, anchorIndex: anchorIdx)
        } else if isProgrammaticAnimating && isFollowingBottom {
            compensationMode = .programmaticBottomGlide
        } else if !isFollowingBottom || isActivelyInteracting || isInlineResize {
            compensationMode = .preserveReadingPosition(
                isScrollingUp: isScrollingUp,
                isRecentlyTapped: isTapped,
                hasMeasuredVisibleItemBelow: hasMeasuredBelow
            )
        } else {
            compensationMode = .followingBottom
        }

        let shouldCompensateAbove = TimelineScrollPolicy.shouldCompensateAboveResize(
            originalMinY: originalFrame.minY,
            originalMaxY: originalFrame.maxY,
            visibleTop: visibleTop,
            wasUnmeasured: wasUnmeasured,
            mode: compensationMode
        )
        let shouldShiftProgrammaticStart = (compensationMode == .programmaticBottomGlide) && shouldCompensateAbove

        if shouldCompensateAbove {
            let desiredOffsetY = max(minOffsetY, currentOffsetY + delta)
            let adjustment = desiredOffsetY - currentOffsetY
            if abs(adjustment) > 0.25 {
                context.contentOffsetAdjustment = CGPoint(x: 0, y: adjustment)
                unconsumedOffsetAdjustmentY += adjustment
                if shouldShiftProgrammaticStart {
                    onProgrammaticAboveHeightShift?(adjustment)
                }
            }
        } else if compensationMode == .followingBottom {
            pendingBottomPinVerification = true
            if newMaxOffsetY > minOffsetY + 0.5 || currentOffsetY > newMaxOffsetY + 0.5 {
                let adjustment = newMaxOffsetY - currentOffsetY
                if abs(adjustment) > 0.5 {
                    context.contentOffsetAdjustment = CGPoint(x: 0, y: adjustment)
                    unconsumedOffsetAdjustmentY += adjustment
                }
            }
        } else {
            if isInlineResize {
                pendingInlineResizeFollowSync = true
                if delta > 0 && newMaxOffsetY - currentOffsetY > TimelineScrollPolicy.flushBottomTolerance {
                    isFollowingBottom = false
                    pendingBottomPinVerification = false
                }
            }
            if !isActivelyInteracting && currentOffsetY > newMaxOffsetY + 0.5 {
                let adjustment = newMaxOffsetY - currentOffsetY
                context.contentOffsetAdjustment = CGPoint(x: 0, y: adjustment)
                unconsumedOffsetAdjustmentY += adjustment
            } else {
                context.contentOffsetAdjustment = .zero
            }
        }

        context.contentSizeAdjustment = CGSize(width: 0, height: delta)
        let affected = (idx..<itemIDs.count).map { IndexPath(item: $0, section: 0) }
        context.invalidateItems(at: affected)
        (context as? TimelineSelfSizingInvalidationContext)?.isSelfSizingIncremental = true
        onLayoutMetricsUpdated?()
        return context
    }

    override func targetContentOffset(forProposedContentOffset proposedContentOffset: CGPoint) -> CGPoint {
        if let anchor = pendingPrependAnchor,
           let newIdx = indexByID[anchor.id],
           newIdx < frames.count,
           let cv = collectionView {
            let delta = frames[newIdx].minY - anchor.oldMinY
            let insetTop = cv.adjustedContentInset.top
            let insetBottom = cv.adjustedContentInset.bottom
            let minOffsetY = -insetTop
            let maxOffsetY = max(minOffsetY, totalHeight - cv.bounds.height + insetBottom)
            let targetY = min(maxOffsetY, max(minOffsetY, anchor.oldOffsetY + delta))
            return CGPoint(x: proposedContentOffset.x, y: targetY)
        }
        return super.targetContentOffset(forProposedContentOffset: proposedContentOffset)
    }
}

// MARK: - Self-Sizing SwiftUI Hosting Cell & Native Top History Header

@MainActor
final class TimelineRowCell: UICollectionViewCell {
    static let reuseIdentifier = "LeverTimelineRowCell"

    var boundItemID: String?
    var lastRenderedSnapshot: Any?
    var lastEnvVersion: Int = -1

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear
        contentView.backgroundColor = .clear
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func preferredLayoutAttributesFitting(
        _ layoutAttributes: UICollectionViewLayoutAttributes
    ) -> UICollectionViewLayoutAttributes {
        let targetWidth = layoutAttributes.size.width
        guard targetWidth > 1 else { return layoutAttributes }
        let fitted = contentView.systemLayoutSizeFitting(
            CGSize(width: targetWidth, height: UIView.layoutFittingCompressedSize.height),
            withHorizontalFittingPriority: .required,
            verticalFittingPriority: .fittingSizeLevel
        )
        let result = layoutAttributes.copy() as! UICollectionViewLayoutAttributes
        result.size = CGSize(width: targetWidth, height: ceil(max(1, fitted.height)))
        return result
    }
}

/// Minimal monochrome top header shown while earlier messages load or on retryable failure.
@MainActor
final class TimelineTopHeaderView: UICollectionReusableView {
    static let reuseIdentifier = "LeverTimelineTopHeaderView"

    private let pillButton = UIButton(type: .system)
    private let stackView = UIStackView()
    private let spinner = UIActivityIndicatorView(style: .medium)
    private let iconView = UIImageView()
    private let label = UILabel()
    private var onTap: (() -> Void)?

    override init(frame: CGRect) {
        super.init(frame: frame)
        backgroundColor = .clear

        pillButton.translatesAutoresizingMaskIntoConstraints = false
        pillButton.backgroundColor = UIColor(LeverTheme.surfaceInset)
        pillButton.layer.cornerRadius = 15
        pillButton.layer.cornerCurve = .continuous
        pillButton.addTarget(self, action: #selector(handleTap), for: .touchUpInside)
        addSubview(pillButton)

        stackView.translatesAutoresizingMaskIntoConstraints = false
        stackView.axis = .horizontal
        stackView.alignment = .center
        stackView.spacing = 6
        stackView.isUserInteractionEnabled = false
        pillButton.addSubview(stackView)

        spinner.transform = CGAffineTransform(scaleX: 0.72, y: 0.72)
        spinner.color = UIColor(LeverTheme.inkSecondary)
        spinner.hidesWhenStopped = true

        iconView.contentMode = .scaleAspectFit
        iconView.tintColor = UIColor(LeverTheme.inkSecondary)
        iconView.setContentHuggingPriority(.required, for: .horizontal)

        label.font = .systemFont(ofSize: 12, weight: .medium)
        label.textColor = UIColor(LeverTheme.inkSecondary)

        stackView.addArrangedSubview(spinner)
        stackView.addArrangedSubview(iconView)
        stackView.addArrangedSubview(label)

        NSLayoutConstraint.activate([
            pillButton.centerXAnchor.constraint(equalTo: centerXAnchor),
            pillButton.centerYAnchor.constraint(equalTo: centerYAnchor),
            pillButton.heightAnchor.constraint(equalToConstant: 30),

            stackView.leadingAnchor.constraint(equalTo: pillButton.leadingAnchor, constant: 13),
            stackView.trailingAnchor.constraint(equalTo: pillButton.trailingAnchor, constant: -13),
            stackView.centerYAnchor.constraint(equalTo: pillButton.centerYAnchor),
        ])
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    func configure(
        isLoading: Bool,
        error: String?,
        idleLabel: String,
        onTap: (() -> Void)?
    ) {
        self.onTap = onTap
        if isLoading {
            pillButton.isEnabled = false
            pillButton.backgroundColor = .clear
            spinner.startAnimating()
            iconView.isHidden = true
            label.text = L("正在加载更早的消息…", "Loading earlier messages…")
            label.textColor = UIColor(LeverTheme.inkTertiary)
        } else if let error, !error.isEmpty {
            pillButton.isEnabled = true
            pillButton.backgroundColor = UIColor(LeverTheme.surfaceInset)
            spinner.stopAnimating()
            iconView.isHidden = false
            let cfg = UIImage.SymbolConfiguration(pointSize: 11, weight: .semibold)
            iconView.image = UIImage(systemName: "arrow.clockwise", withConfiguration: cfg)
            iconView.tintColor = UIColor(LeverTheme.inkSecondary)
            label.text = L("加载更早消息失败 · 点击重试", "Failed to load earlier messages · Tap to retry")
            label.textColor = UIColor(LeverTheme.inkSecondary)
            pillButton.accessibilityLabel = L("加载更早消息失败：\(error)，点击重试", "Failed to load earlier messages: \(error). Tap to retry")
        } else {
            pillButton.isEnabled = true
            pillButton.backgroundColor = UIColor(LeverTheme.surfaceInset)
            spinner.stopAnimating()
            iconView.isHidden = false
            let cfg = UIImage.SymbolConfiguration(pointSize: 10.5, weight: .semibold)
            iconView.image = UIImage(systemName: "arrow.up", withConfiguration: cfg)
            iconView.tintColor = UIColor(LeverTheme.inkSecondary)
            label.text = idleLabel
            label.textColor = UIColor(LeverTheme.inkSecondary)
            pillButton.accessibilityLabel = idleLabel
        }
    }

    @objc private func handleTap() {
        onTap?()
    }
}

// MARK: - Inline Row Resize Anchoring Action

/// Notifies the enclosing timeline collection view that a visible row is about to expand or
/// collapse inline (e.g. execution steps, tool detail cards, resolved question cards) so the
/// layout keeps the tapped row's top edge pinned in place instead of sticking to the bottom edge,
/// and avoids treating the button tap as a blank-area keyboard dismissal.
struct TimelineInlineResizeAction: Sendable {
    let handler: @MainActor @Sendable (_ awaitsAsyncContent: Bool) -> Void

    @MainActor func callAsFunction(awaitsAsyncContent: Bool = false) {
        handler(awaitsAsyncContent)
    }
}

extension EnvironmentValues {
    @Entry var leverTimelineBeginInlineResize = TimelineInlineResizeAction { _ in }
}

// MARK: - SwiftUI Environment Snapshot Forwarded into UIHostingConfiguration

private struct ForwardedTimelineEnvironment {
    let openURL: OpenURLAction
    let leverPreviewImage: ChatImagePreviewAction?
    let reduceMotion: Bool
}

// MARK: - Non-Animating Self-Sizing Collection View

/// `UICollectionView` subclass that suppresses UIKit's implicit ~0.44s spring animation
/// inside `_recomputePreferredAttributesForInvalidatedElementsIfNeeded` (triggered by
/// `selfSizingInvalidation = .enabledIncludingConstraints` whenever hosted SwiftUI Markdown,
/// tables, media, or async content resizes). Without this, UIKit animates `bounds.origin`
/// and cell `position`/`bounds.size` in lockstep while unclipped `UIHostingContentView`
/// content is already laid out at its final height, causing earlier turns to overlap the
/// current viewport and visibly float upward across adjacent messages.
@MainActor
private final class TimelineCollectionView: UICollectionView {
    private(set) var isInLayoutSubviews = false
    private(set) var isRunningAfterLayout = false
    var onAfterLayoutSubviews: (() -> Void)?

    override func layoutSubviews() {
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            isInLayoutSubviews = true
            super.layoutSubviews()
            isInLayoutSubviews = false
            CATransaction.commit()
        }
        if !isRunningAfterLayout {
            isRunningAfterLayout = true
            onAfterLayoutSubviews?()
            isRunningAfterLayout = false
        }
    }
}

// MARK: - Native UIKit Collection View Controller Engine

@MainActor
private final class TimelineCollectionViewController<Item: Identifiable & Equatable, RowContent: View>:
    UIViewController,
    UICollectionViewDataSource,
    UICollectionViewDelegate,
    UIGestureRecognizerDelegate
where Item.ID == String {
    struct Configuration {
        let conversationKey: String
        let items: [Item]
        let latestToken: String?
        let followRequest: Int
        let animatedFollowRequest: Int
        let animateNewArrivals: Bool
        let isInitialLoadComplete: Bool
        let hasMoreOlder: Bool
        let isLoadingOlder: Bool
        let olderLoadError: String?
        let olderIdleLabel: String
        let holdBottomFollow: Bool
        let anchorTargetID: String?
        let anchorOffsetFromTop: CGFloat
        let anchorRequest: Int
        let tapDismissKeyboardEnabled: Bool
        let desiredTopInset: CGFloat
        let desiredBottomInset: CGFloat
        let hasMeasuredSafeInsets: Bool
        let environment: ForwardedTimelineEnvironment
        let rowContent: (Int, Item) -> RowContent
        let onLoadOlder: (() -> Void)?
        let onTapDismissKeyboard: (() -> Void)?
        let onUserScrollInteraction: (() -> Void)?
        let onAnchorFinished: ((String) -> Void)?
        let onSaveScrollState: ((String, SavedTimelineScrollState) -> Void)?
        let onScrollChromeChange: ((_ following: Bool, _ farFromBottom: Bool, _ unseen: Bool, _ contentVisible: Bool, _ showHoldingSkeleton: Bool) -> Void)?
    }

    let layout: TimelineCollectionLayout
    let collectionView: TimelineCollectionView

    private var currentConfig: Configuration?
    private var items: [Item] = []
    private var conversationKey: String = ""
    private var envVersion: Int = 0
    private var isApplyingConfiguration = false

    init() {
        let layout = TimelineCollectionLayout()
        self.layout = layout
        self.collectionView = TimelineCollectionView(frame: .zero, collectionViewLayout: layout)
        super.init(nibName: nil, bundle: nil)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    // Scroll & chrome state
    private struct ChromeState: Equatable {
        var following: Bool
        var farFromBottom: Bool
        var unseen: Bool
        var contentVisible: Bool
        var showHoldingSkeleton: Bool
    }
    private var following: Bool = true
    private var farFromBottom: Bool = false
    private var unseen: Bool = false
    private var contentVisible: Bool = true
    private var showHoldingSkeleton: Bool = false
    private var lastEmittedChrome: ChromeState? = nil

    // Tracking & coalescing
    private var followTracker = TimelineFollowTracker()
    private var hasUserScrolled = false
    private var needsInitialPositioning = true
    private var hasPendingInitialReload = false
    private var lastPersistedScrollSnapshot: (key: String, state: SavedTimelineScrollState)? = nil
    private var lastOffsetY: CGFloat = 0
    private var lastAdjustedTopInset: CGFloat = 0
    private var lastAdjustedBottomInset: CGFloat = 0
    private var lastLatestToken: String? = nil
    private var lastFollowRequest: Int? = nil
    private var lastAnimatedFollowRequest: Int? = nil
    private var lastAnchorRequest: Int? = nil
    private var lastAutoLoadFirstID: String? = nil
    private var lastAutoLoadAt: ContinuousClock.Instant? = nil
    private var lastInlineResizeTriggeredAt: ContinuousClock.Instant? = nil
    private var preferAnimatedFollowUntil: ContinuousClock.Instant? = nil
    private var deferredPrependConfig: Configuration? = nil
    private var hasPendingVisibleReconfigure = false

    private var anchorVerifyTask: Task<Void, Never>?
    private var revealFailsafeTask: Task<Void, Never>?
    private var holdingSkeletonTask: Task<Void, Never>?
    private var suppressDecelerationSettle = false
    private var hasScheduledChromeEmit = false
    private var bottomScrollDisplayLink: CADisplayLink?
    private var bottomScrollStartTime: CFTimeInterval = 0
    private var bottomScrollDuration: CFTimeInterval = 0.28
    private var bottomScrollStartOffsetY: CGFloat = 0

    /// Weak-referencing display link trampoline so `CADisplayLink` never retains the view controller.
    private final class DisplayLinkProxy: NSObject {
        weak var owner: TimelineCollectionViewController?
        init(owner: TimelineCollectionViewController) { self.owner = owner }
        @MainActor @objc func tick(_ link: CADisplayLink) {
            owner?.handleBottomScrollTick(link)
        }
    }

    private lazy var tapRecognizer: UITapGestureRecognizer = {
        let tap = UITapGestureRecognizer(target: self, action: #selector(handleCollectionTap(_:)))
        tap.cancelsTouchesInView = false
        tap.delegate = self
        return tap
    }()

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .clear

        collectionView.frame = view.bounds
        collectionView.translatesAutoresizingMaskIntoConstraints = false
        collectionView.backgroundColor = .clear
        collectionView.alwaysBounceVertical = true
        collectionView.keyboardDismissMode = .interactive
        collectionView.selfSizingInvalidation = .enabledIncludingConstraints
        collectionView.isPrefetchingEnabled = true
        collectionView.contentInsetAdjustmentBehavior = .always
        collectionView.showsHorizontalScrollIndicator = false
        if #available(iOS 26.0, *) {
            collectionView.topEdgeEffect.style = .soft
            collectionView.bottomEdgeEffect.style = .soft
        }
        collectionView.dataSource = self
        collectionView.delegate = self
        collectionView.register(TimelineRowCell.self, forCellWithReuseIdentifier: TimelineRowCell.reuseIdentifier)
        collectionView.register(
            TimelineTopHeaderView.self,
            forSupplementaryViewOfKind: UICollectionView.elementKindSectionHeader,
            withReuseIdentifier: TimelineTopHeaderView.reuseIdentifier
        )
        collectionView.addGestureRecognizer(tapRecognizer)
        collectionView.alpha = contentVisible ? 1 : 0
        view.addSubview(collectionView)

        NSLayoutConstraint.activate([
            collectionView.topAnchor.constraint(equalTo: view.topAnchor),
            collectionView.leadingAnchor.constraint(equalTo: view.leadingAnchor),
            collectionView.trailingAnchor.constraint(equalTo: view.trailingAnchor),
            collectionView.bottomAnchor.constraint(equalTo: view.bottomAnchor),
        ])

        layout.onLayoutMetricsUpdated = { [weak self] in
            self?.syncFarFromBottomIfNeeded()
        }
        layout.onProgrammaticAboveHeightShift = { [weak self] delta in
            self?.bottomScrollStartOffsetY += delta
        }
        collectionView.onAfterLayoutSubviews = { [weak self] in
            self?.reconcileAfterSelfSizingIfNeeded()
        }
        TimelineLiveActivityNotifier.shared.register(self) { [weak self] chatKey, sessionId, agentKey in
            self?.handleLiveTextActivity(chatKey: chatKey, sessionId: sessionId, agentKey: agentKey)
        }
        applySafeAreaInsetsIfNeeded()
    }

    private func handleLiveTextActivity(chatKey: String, sessionId: String?, agentKey: String?) {
        guard !following,
              !unseen,
              !items.isEmpty,
              layout.activeAnchorID == nil,
              currentConfig?.holdBottomFollow != true else {
            return
        }
        let matches: Bool
        if conversationKey == chatKey {
            matches = true
        } else if let sessionId, !sessionId.isEmpty, conversationKey == "\(chatKey)|\(sessionId)" {
            matches = true
        } else if let agentKey, !agentKey.isEmpty, conversationKey == agentKey {
            matches = true
        } else {
            matches = false
        }
        if matches {
            unseen = true
            emitChromeState()
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        let wasApplying = isApplyingConfiguration
        isApplyingConfiguration = true
        defer { isApplyingConfiguration = wasApplying }
        applySafeAreaInsetsIfNeeded()
        if needsInitialPositioning,
           collectionView.bounds.width > 1,
           !items.isEmpty,
           currentConfig?.hasMeasuredSafeInsets != false {
            needsInitialPositioning = false
            performInitialLanding()
        }
    }

    override func viewSafeAreaInsetsDidChange() {
        super.viewSafeAreaInsetsDidChange()
        applySafeAreaInsetsIfNeeded()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        cancelProgrammaticAnimation()
        persistCurrentScrollState()
    }

    deinit {
        let id = ObjectIdentifier(self)
        Task { @MainActor in
            TimelineLiveActivityNotifier.shared.unregister(id: id)
        }
        bottomScrollDisplayLink?.invalidate()
        anchorVerifyTask?.cancel()
        revealFailsafeTask?.cancel()
        holdingSkeletonTask?.cancel()
    }

    // MARK: - Public Imperative Triggers (Called from SwiftUI Overlay)

    func requestGoToBottom(animated: Bool) {
        let wasApplying = isApplyingConfiguration
        isApplyingConfiguration = true
        defer { isApplyingConfiguration = wasApplying }
        stopDecelerationIfNeeded()
        flushDeferredPrependIfNeeded(force: true)
        goToBottom(animated: animated)
    }

    func persistCurrentScrollState() {
        guard !conversationKey.isEmpty, let cfg = currentConfig, let onSave = cfg.onSaveScrollState else { return }
        if cfg.holdBottomFollow && layout.activeAnchorID == nil { return }
        let nextState: SavedTimelineScrollState
        if let activeID = layout.activeAnchorID {
            nextState = SavedTimelineScrollState(
                isAtBottom: false,
                anchorViewID: activeID,
                anchorOffsetFromTop: cfg.anchorOffsetFromTop
            )
        } else if following || distanceFromBottom <= TimelineScrollPolicy.flushBottomTolerance || items.isEmpty {
            nextState = SavedTimelineScrollState(isAtBottom: true, anchorViewID: nil, anchorOffsetFromTop: 0)
        } else {
            let visibleTop = collectionView.contentOffset.y + collectionView.adjustedContentInset.top
            guard let top = layout.topmostVisibleItem(visibleTop: visibleTop) else { return }
            nextState = SavedTimelineScrollState(
                isAtBottom: false,
                anchorViewID: top.id,
                anchorOffsetFromTop: top.offsetFromTop
            )
        }
        if let prev = lastPersistedScrollSnapshot,
           prev.key == conversationKey,
           prev.state == nextState {
            return
        }
        lastPersistedScrollSnapshot = (conversationKey, nextState)
        onSave(conversationKey, nextState)
    }

    // MARK: - Configuration Application

    func apply(_ config: Configuration) {
        isApplyingConfiguration = true
        defer { isApplyingConfiguration = false }
        let isFirstApply = (currentConfig == nil)
        let previousConfig = currentConfig
        let switchingConversation = !isFirstApply && (config.conversationKey != conversationKey)

        if switchingConversation {
            persistCurrentScrollState()
            deferredPrependConfig = nil
            cancelTasks()
        }

        if let prevEnv = previousConfig?.environment,
           prevEnv.reduceMotion != config.environment.reduceMotion ||
           (prevEnv.leverPreviewImage == nil) != (config.environment.leverPreviewImage == nil) {
            envVersion &+= 1
        }
        currentConfig = config
        applySafeAreaInsetsIfNeeded()

        if isFirstApply || switchingConversation {
            resetForConversation(config)
            return
        }

        if needsInitialPositioning,
           config.hasMeasuredSafeInsets,
           collectionView.bounds.width > 1,
           !items.isEmpty {
            view.layoutIfNeeded()
            if needsInitialPositioning {
                needsInitialPositioning = false
                performInitialLanding()
            }
        }

        // Handle explicit bottom-follow or anchor requests first.
        let followRequested = lastFollowRequest.map { $0 != config.followRequest } ?? false
        let animatedFollowRequested = lastAnimatedFollowRequest.map { $0 != config.animatedFollowRequest } ?? false
        let anchorRequested = lastAnchorRequest.map { $0 != config.anchorRequest } ?? false
        lastFollowRequest = config.followRequest
        lastAnimatedFollowRequest = config.animatedFollowRequest
        lastAnchorRequest = config.anchorRequest

        if followRequested || animatedFollowRequested {
            stopDecelerationIfNeeded()
            deferredPrependConfig = nil
            commitPendingInitialReloadIfNeeded(config: config)
            applyDataUpdate(config, forceImmediate: true)
            goToBottom(animated: animatedFollowRequested)
            return
        }

        // Track holdBottomFollow transitions.
        if let prevHold = previousConfig?.holdBottomFollow, prevHold != config.holdBottomFollow {
            if config.holdBottomFollow {
                cancelProgrammaticAnimation()
                following = false
                unseen = false
                layout.isFollowingBottom = false
                emitChromeState()
            } else if let activeID = layout.activeAnchorID {
                scheduleAnchorVerification(targetID: activeID, offsetFromTop: config.anchorOffsetFromTop)
            } else {
                revealContentIfHidden()
            }
        }

        // Apply data & header updates (with smart deferral only for pure top-prepend mid-flick).
        applyDataUpdate(config, forceImmediate: false)

        // Anchor requests / anchor target updates.
        if anchorRequested {
            if let target = config.anchorTargetID {
                commitPendingInitialReloadIfNeeded(config: config)
                armAnchor(targetID: target, offsetFromTop: config.anchorOffsetFromTop)
            } else {
                cancelAnchor(notifyFinished: false)
            }
        } else if config.anchorTargetID == nil && layout.activeAnchorID != nil {
            cancelAnchor(notifyFinished: false)
        } else if let newTarget = config.anchorTargetID, newTarget != layout.activeAnchorID {
            commitPendingInitialReloadIfNeeded(config: config)
            armAnchor(targetID: newTarget, offsetFromTop: config.anchorOffsetFromTop)
        }

        // Live streaming token change on newest item (e.g. text growing / status update).
        if let prevToken = lastLatestToken, prevToken != config.latestToken {
            if !config.holdBottomFollow && layout.activeAnchorID == nil {
                if following && !isUserScrolling {
                    // Self-sizing handles height growth atomically; snap offset in a single pass
                    // without running an 8-pass layoutIfNeeded() convergence loop on every token.
                    if maxOffsetY > minOffsetY + 0.5 && distanceFromBottom > 2.0 && !layout.isProgrammaticAnimating {
                        let targetY = maxOffsetY
                        UIView.performWithoutAnimation {
                            CATransaction.begin()
                            CATransaction.setDisableActions(true)
                            collectionView.contentOffset = CGPoint(x: 0, y: targetY)
                            CATransaction.commit()
                        }
                        syncObservedOffset()
                    }
                } else if !following {
                    if !unseen {
                        unseen = true
                        emitChromeState()
                    }
                }
            }
        }
        lastLatestToken = config.latestToken
    }

    private func heightKey(for item: Item) -> String {
        (item as? TimelineHeightVaryingItem)?.timelineHeightKey ?? item.id
    }

    private func estimatedHeight(for item: Item) -> CGFloat? {
        (item as? TimelineHeightVaryingItem)?.timelineEstimatedHeight
    }

    private func heightKeysDiffer(from list: [Item]) -> Bool {
        guard layout.itemHeightKeys.count == list.count else { return true }
        for i in list.indices {
            if heightKey(for: list[i]) != layout.itemHeightKeys[i] {
                return true
            }
        }
        return false
    }

    private func syncLayoutDataSource(from list: [Item], config: Configuration) {
        layout.itemIDs = list.map(\.id)
        layout.itemHeightKeys = list.map(heightKey(for:))
        layout.itemEstimatedHeights = list.map(estimatedHeight(for:))
        layout.topHeaderHeight = resolvedHeaderHeight(for: config)
    }

    private func commitPendingInitialReloadIfNeeded(config: Configuration) {
        guard hasPendingInitialReload else { return }
        hasPendingInitialReload = false
        syncLayoutDataSource(from: items, config: config)
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            collectionView.reloadData()
            CATransaction.commit()
        }
    }

    private func resetForConversation(_ config: Configuration) {
        conversationKey = config.conversationKey
        layout.conversationKey = config.conversationKey
        items = deduplicated(config.items)
        layout.pendingPrependAnchor = nil
        layout.activeAnchorID = nil
        layout.isUserInteracting = false
        layout.isProgrammaticAnimating = false
        layout.isScrollingUp = false
        layout.resetTransientAdjustments()
        followTracker.reset()

        hasUserScrolled = false
        lastLatestToken = config.latestToken
        lastFollowRequest = config.followRequest
        lastAnimatedFollowRequest = config.animatedFollowRequest
        lastAnchorRequest = config.anchorRequest
        lastAutoLoadFirstID = nil
        lastAutoLoadAt = nil
        lastInlineResizeTriggeredAt = nil
        preferAnimatedFollowUntil = nil
        farFromBottom = false
        unseen = false
        deferredPrependConfig = nil
        hasPendingVisibleReconfigure = false

        if let targetID = config.anchorTargetID {
            following = false
            layout.isFollowingBottom = false
            layout.activeAnchorID = targetID
            contentVisible = true
            showHoldingSkeleton = false
        } else if config.holdBottomFollow {
            following = false
            layout.isFollowingBottom = false
            contentVisible = items.isEmpty
            showHoldingSkeleton = false
            if !contentVisible {
                armRevealFailsafe(.milliseconds(2500), scheduleHoldingSkeleton: true)
            }
        } else {
            following = true
            layout.isFollowingBottom = true
            contentVisible = true
            showHoldingSkeleton = false
        }

        collectionView.alpha = contentVisible ? 1 : 0
        lastPersistedScrollSnapshot = nil
        emitChromeState()

        let collectionHasNoLoadedItems = !isViewLoaded
            || collectionView.numberOfSections == 0
            || collectionView.numberOfItems(inSection: 0) == 0

        if isViewLoaded && collectionView.bounds.width > 1 && !items.isEmpty && config.hasMeasuredSafeInsets {
            hasPendingInitialReload = false
            syncLayoutDataSource(from: items, config: config)
            UIView.performWithoutAnimation {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                collectionView.reloadData()
                CATransaction.commit()
            }
            needsInitialPositioning = false
            performInitialLanding()
        } else if !items.isEmpty && collectionHasNoLoadedItems {
            // Defer initial reload until bounds + safe-area insets are ready so UIKit never
            // dequeues and sizes top-of-chat cells at y = 0 only to jump to bottom 1 frame later.
            // Keep layout metadata empty so layout and dataSource consistently report 0 items.
            hasPendingInitialReload = true
            layout.itemIDs = []
            layout.itemHeightKeys = []
            layout.itemEstimatedHeights = []
            layout.topHeaderHeight = 0
            needsInitialPositioning = true
        } else {
            hasPendingInitialReload = false
            syncLayoutDataSource(from: items, config: config)
            UIView.performWithoutAnimation {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                collectionView.reloadData()
                CATransaction.commit()
            }
            needsInitialPositioning = !items.isEmpty
        }
    }

    private func performInitialLanding() {
        guard let cfg = currentConfig, !items.isEmpty else { return }
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            if hasPendingInitialReload {
                hasPendingInitialReload = false
                syncLayoutDataSource(from: items, config: cfg)
                collectionView.reloadData()
            }
            // Pre-compute frames mathematically before first cell dequeue so UIKit jumps directly
            // to the bottom or target anchor without instantiating top-of-conversation cells at y = 0.
            layout.prepare()
            if let targetID = cfg.anchorTargetID ?? layout.activeAnchorID {
                layout.activeAnchorID = targetID
                applyAnchorOffsetNow(targetID: targetID, offsetFromTop: cfg.anchorOffsetFromTop)
                collectionView.layoutIfNeeded()
                scheduleAnchorVerification(targetID: targetID, offsetFromTop: cfg.anchorOffsetFromTop)
            } else if cfg.holdBottomFollow {
                collectionView.layoutIfNeeded()
            } else if following {
                let initialTargetY = maxOffsetY
                let initialDesiredY = initialTargetY > minOffsetY + 0.5 ? initialTargetY : minOffsetY
                collectionView.contentOffset = CGPoint(x: 0, y: initialDesiredY)
                convergeBottomOffsetWithoutAnimation()
            } else {
                collectionView.layoutIfNeeded()
            }
            CATransaction.commit()
        }
        syncObservedOffset()
        syncFarFromBottomIfNeeded()
    }

    private func applyDataUpdate(_ config: Configuration, forceImmediate: Bool) {
        let newHeaderHeight = resolvedHeaderHeight(for: config)
        lastPersistedScrollSnapshot = nil
        if hasPendingInitialReload {
            let newItems = deduplicated(config.items)
            items = newItems
            if newItems.isEmpty {
                hasPendingInitialReload = false
                needsInitialPositioning = false
                revealContentIfHidden()
            }
            return
        }
        let oldItems = items

        // Zero-allocation fast path when count & IDs match in order (already deduplicated
        // because `oldItems` has unique IDs). Avoids Set + [Item] + two [String] allocations
        // on every typing keystroke and structural update.
        if !oldItems.isEmpty && oldItems.count == config.items.count {
            var identicalIDs = true
            for i in oldItems.indices where oldItems[i].id != config.items[i].id {
                identicalIDs = false
                break
            }
            if identicalIDs {
                if heightKeysDiffer(from: config.items) {
                    applyLayoutVariantReload(
                        newItems: config.items,
                        newIDs: layout.itemIDs,
                        newHeightKeys: config.items.map(heightKey(for:)),
                        newEstimatedHeights: config.items.map(estimatedHeight(for:)),
                        newHeaderHeight: newHeaderHeight,
                        config: config
                    )
                    return
                }
                items = config.items
                let headerChanged = abs(newHeaderHeight - layout.topHeaderHeight) > 0.5
                if headerChanged {
                    applyHeaderHeightChange(newHeaderHeight)
                } else {
                    refreshVisibleTopHeader(config: config)
                }
                reconfigureChangedVisibleCells(
                    oldItems: oldItems,
                    newItems: config.items,
                    config: config,
                    deferWhileScrolling: !forceImmediate
                )
                if forceImmediate {
                    flushPendingVisibleReconfigureIfNeeded()
                }
                return
            }
        }

        let newItems = deduplicated(config.items)
        let oldIDs = oldItems.map(\.id)
        let newIDs = newItems.map(\.id)

        // Empty -> Non-empty or Non-empty -> Empty
        if oldItems.isEmpty && !newItems.isEmpty {
            items = newItems
            layout.itemIDs = newIDs
            layout.itemHeightKeys = newItems.map(heightKey(for:))
            layout.itemEstimatedHeights = newItems.map(estimatedHeight(for:))
            layout.topHeaderHeight = newHeaderHeight
            UIView.performWithoutAnimation {
                CATransaction.begin()
                CATransaction.setDisableActions(true)
                collectionView.reloadData()
                CATransaction.commit()
            }
            if let target = config.anchorTargetID ?? layout.activeAnchorID {
                armAnchor(targetID: target, offsetFromTop: config.anchorOffsetFromTop)
            } else if config.holdBottomFollow {
                hideContentForInitialLanding(failsafe: .milliseconds(2500), scheduleHoldingSkeleton: true)
            } else if following {
                revealContentIfHidden()
                if collectionView.bounds.width > 1 {
                    collectionView.layoutIfNeeded()
                    let animated = isPreferAnimatedFollowActive()
                    scrollToBottomOffset(animated: animated, duration: 0.28, spring: true)
                } else {
                    needsInitialPositioning = true
                }
            }
            return
        }

        if newItems.isEmpty {
            items = []
            layout.itemIDs = []
            layout.itemHeightKeys = []
            layout.itemEstimatedHeights = []
            layout.topHeaderHeight = 0
            deferredPrependConfig = nil
            collectionView.reloadData()
            revealContentIfHidden()
            syncFarFromBottomIfNeeded()
            return
        }

        // Fast path: identical IDs (typing in composer, streaming token, lazy steps, header spinner toggle).
        if oldIDs == newIDs {
            if heightKeysDiffer(from: newItems) {
                applyLayoutVariantReload(
                    newItems: newItems,
                    newIDs: newIDs,
                    newHeightKeys: newItems.map(heightKey(for:)),
                    newEstimatedHeights: newItems.map(estimatedHeight(for:)),
                    newHeaderHeight: newHeaderHeight,
                    config: config
                )
                return
            }
            items = newItems
            let headerChanged = abs(newHeaderHeight - layout.topHeaderHeight) > 0.5
            if headerChanged {
                applyHeaderHeightChange(newHeaderHeight)
            } else {
                refreshVisibleTopHeader(config: config)
            }
            reconfigureChangedVisibleCells(
                oldItems: oldItems,
                newItems: newItems,
                config: config,
                deferWhileScrolling: !forceImmediate
            )
            if forceImmediate {
                flushPendingVisibleReconfigureIfNeeded()
            }
            return
        }

        // Classify pure top prepend: `oldIDs` is a contiguous suffix of `newIDs` at `shift > 0`.
        let shift = newIDs.count - oldIDs.count
        let isPurePrepend = shift > 0 && Array(newIDs.dropFirst(shift)) == oldIDs

        // If user is mid-flick or mid-drag well away from the top when a pure prepend arrives,
        // defer committing the batch update until deceleration ends or scroll nears top so
        // native UIScrollView deceleration velocity is NEVER interrupted!
        if !forceImmediate && isPurePrepend && !following && layout.activeAnchorID == nil {
            let sy = currentScrollY
            if (collectionView.isDecelerating && sy > 200) || (collectionView.isDragging && sy > 160) {
                deferredPrependConfig = config
                refreshVisibleTopHeader(config: config)
                return
            }
        }
        deferredPrependConfig = nil

        let tailAppended: Bool = {
            guard let oldLast = oldIDs.last, let newLast = newIDs.last, oldLast != newLast else { return false }
            return newIDs.contains(oldLast)
        }()

        // Capture visual anchor BEFORE mutating the collection view whenever we aren't following bottom
        // or whenever items are prepended/removed above the visible area.
        let newIDSet = Set(newIDs)
        var capturedAnchor: TimelineCollectionLayout.PendingAnchor? = nil
        if let activeID = layout.activeAnchorID,
           newIDSet.contains(activeID),
           let f = layout.frame(for: activeID) {
            capturedAnchor = .init(id: activeID, oldMinY: f.minY, oldOffsetY: collectionView.contentOffset.y)
        } else if !following || isPurePrepend {
            let visibleTop = collectionView.contentOffset.y + collectionView.adjustedContentInset.top
            if let top = layout.topmostVisibleItem(visibleTop: visibleTop), newIDSet.contains(top.id),
               let f = layout.frame(for: top.id) {
                capturedAnchor = .init(id: top.id, oldMinY: f.minY, oldOffsetY: collectionView.contentOffset.y)
            } else if let shared = oldIDs.first(where: { newIDSet.contains($0) }),
                      let f = layout.frame(for: shared) {
                capturedAnchor = .init(id: shared, oldMinY: f.minY, oldOffsetY: collectionView.contentOffset.y)
            }
        }

        // Snapshot previous items by ID so unchanged visible cells stay untouched after batch update.
        let oldByID = Dictionary(oldItems.map { ($0.id, $0) }, uniquingKeysWith: { first, _ in first })
        let newHeightKeys = newItems.map(heightKey(for:))
        let newEstimatedHeights = newItems.map(estimatedHeight(for:))
        let survivingHeightKeyChanged = newItems.enumerated().contains { idx, newItem in
            guard let oldItem = oldByID[newItem.id] else { return false }
            return heightKey(for: oldItem) != newHeightKeys[idx]
        }

        if survivingHeightKeyChanged {
            applyLayoutVariantReload(
                newItems: newItems,
                newIDs: newIDs,
                newHeightKeys: newHeightKeys,
                newEstimatedHeights: newEstimatedHeights,
                newHeaderHeight: newHeaderHeight,
                config: config
            )
            TimelineHeightStore.shared.prune(conversationKey: conversationKey, retaining: newIDSet)
            if isPurePrepend {
                lastAutoLoadFirstID = nil
            }
            return
        }

        let diff = newIDs.difference(from: oldIDs)
        var deletions: [IndexPath] = []
        var insertions: [IndexPath] = []
        for change in diff {
            switch change {
            case .remove(let offset, _, _):
                deletions.append(IndexPath(item: offset, section: 0))
            case .insert(let offset, _, _):
                insertions.append(IndexPath(item: offset, section: 0))
            }
        }

        let isDisjointReplacement = deletions.count == oldIDs.count && insertions.count == newIDs.count

        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            if isDisjointReplacement {
                self.items = newItems
                self.layout.itemIDs = newIDs
                self.layout.itemHeightKeys = newHeightKeys
                self.layout.itemEstimatedHeights = newEstimatedHeights
                self.layout.topHeaderHeight = newHeaderHeight
                self.layout.pendingPrependAnchor = nil
                self.collectionView.reloadData()
                self.collectionView.layoutIfNeeded()
            } else {
                self.layout.pendingPrependAnchor = capturedAnchor
                self.collectionView.performBatchUpdates({
                    self.items = newItems
                    self.layout.itemIDs = newIDs
                    self.layout.itemHeightKeys = newHeightKeys
                    self.layout.itemEstimatedHeights = newEstimatedHeights
                    self.layout.topHeaderHeight = newHeaderHeight
                    if !deletions.isEmpty {
                        self.collectionView.deleteItems(at: deletions)
                    }
                    if !insertions.isEmpty {
                        self.collectionView.insertItems(at: insertions)
                    }
                }, completion: { _ in
                    self.layout.pendingPrependAnchor = nil
                })
                self.collectionView.layoutIfNeeded()
                if let anchor = capturedAnchor,
                   let newFrame = self.layout.frame(for: anchor.id) {
                    let desiredScreenY = anchor.oldMinY - anchor.oldOffsetY
                    let targetOffsetY = min(self.maxOffsetY, max(self.minOffsetY, newFrame.minY - desiredScreenY))
                    if abs(self.collectionView.contentOffset.y - targetOffsetY) > 0.5 {
                        self.collectionView.contentOffset = CGPoint(x: self.collectionView.contentOffset.x, y: targetOffsetY)
                        self.collectionView.layoutIfNeeded()
                    }
                }
                self.layout.pendingPrependAnchor = nil
            }
            CATransaction.commit()
        }

        syncObservedOffset()
        refreshVisibleTopHeader(config: config)
        reconfigureChangedVisibleCells(
            oldByID: oldByID,
            newItems: newItems,
            config: config,
            deferWhileScrolling: !forceImmediate
        )
        if forceImmediate {
            flushPendingVisibleReconfigureIfNeeded()
        }
        TimelineHeightStore.shared.prune(conversationKey: conversationKey, retaining: newIDSet)

        if isPurePrepend {
            lastAutoLoadFirstID = nil
        }

        // Follow bottom smoothly when a new message is appended at the tail.
        if tailAppended && !config.holdBottomFollow && layout.activeAnchorID == nil {
            if following && !isUserScrolling {
                let wantAnim = config.animateNewArrivals || isPreferAnimatedFollowActive()
                scrollToBottomOffset(
                    animated: wantAnim,
                    duration: isPreferAnimatedFollowActive() ? 0.28 : 0.24,
                    spring: true
                )
            } else if !following && !unseen {
                unseen = true
                emitChromeState()
            }
        }
        syncFarFromBottomIfNeeded()
    }

    private func applyLayoutVariantReload(
        newItems: [Item],
        newIDs: [String],
        newHeightKeys: [String],
        newEstimatedHeights: [CGFloat?],
        newHeaderHeight: CGFloat,
        config: Configuration
    ) {
        let newIDSet = Set(newIDs)
        let wasFollowing = following && !config.holdBottomFollow && layout.activeAnchorID == nil
        let capturedTopAnchor: (id: String, offsetFromTop: CGFloat)? = {
            guard !wasFollowing, layout.activeAnchorID == nil else { return nil }
            let visibleTop = collectionView.contentOffset.y + collectionView.adjustedContentInset.top
            if let top = layout.topmostVisibleItem(visibleTop: visibleTop), newIDSet.contains(top.id) {
                return (top.id, top.offsetFromTop)
            }
            if let shared = items.first(where: { newIDSet.contains($0.id) }),
               let f = layout.frame(for: shared.id) {
                return (shared.id, f.minY - visibleTop)
            }
            return nil
        }()

        cancelProgrammaticAnimation()
        stopDecelerationIfNeeded()
        layout.clearInlineResize()
        layout.pendingPrependAnchor = nil
        layout.resetTransientAdjustments()
        hasPendingVisibleReconfigure = false

        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            self.items = newItems
            self.layout.itemIDs = newIDs
            self.layout.itemHeightKeys = newHeightKeys
            self.layout.itemEstimatedHeights = newEstimatedHeights
            self.layout.topHeaderHeight = newHeaderHeight
            self.collectionView.reloadData()
            self.collectionView.layoutIfNeeded()

            if let activeID = self.layout.activeAnchorID {
                self.applyAnchorOffsetNow(targetID: activeID, offsetFromTop: config.anchorOffsetFromTop)
            } else if wasFollowing {
                self.convergeBottomOffsetWithoutAnimation(maxPasses: 8)
            } else if let anchor = capturedTopAnchor,
                      let initialFrame = self.layout.frame(for: anchor.id) {
                let minVisibleOffset = -max(0, initialFrame.height - min(initialFrame.height, 24))
                let preservedOffset = max(anchor.offsetFromTop, minVisibleOffset)
                let insetTop = self.collectionView.adjustedContentInset.top
                for _ in 0..<4 {
                    guard let latestFrame = self.layout.frame(for: anchor.id) else { break }
                    let rawY = latestFrame.minY - insetTop - preservedOffset
                    let targetY = min(self.maxOffsetY, max(self.minOffsetY, rawY))
                    if abs(self.collectionView.contentOffset.y - targetY) <= 0.5 {
                        break
                    }
                    self.collectionView.contentOffset = CGPoint(x: self.collectionView.contentOffset.x, y: targetY)
                    self.collectionView.layoutIfNeeded()
                }
            } else if self.collectionView.bounds.width > 1 {
                let clampedY = min(self.maxOffsetY, max(self.minOffsetY, self.collectionView.contentOffset.y))
                if abs(self.collectionView.contentOffset.y - clampedY) > 0.5 {
                    self.collectionView.contentOffset = CGPoint(x: self.collectionView.contentOffset.x, y: clampedY)
                    self.collectionView.layoutIfNeeded()
                }
            }
            CATransaction.commit()
        }

        if !wasFollowing && layout.activeAnchorID == nil && !config.holdBottomFollow {
            let fitsOneScreen = maxOffsetY <= minOffsetY + 0.5
            let atBottom = fitsOneScreen || distanceFromBottom <= TimelineScrollPolicy.flushBottomTolerance
            if atBottom && !following {
                following = true
                layout.isFollowingBottom = true
                if unseen { unseen = false }
            }
        }
        syncObservedOffset()
        refreshVisibleTopHeader(config: config)
        syncFarFromBottomIfNeeded()
        emitChromeState()
    }

    private func flushDeferredPrependIfNeeded(force: Bool) {
        guard let deferred = deferredPrependConfig else { return }
        if !force {
            let sy = currentScrollY
            if collectionView.isDecelerating && sy > 200 { return }
            if collectionView.isDragging && sy > 160 { return }
        }
        deferredPrependConfig = nil
        applyDataUpdate(deferred, forceImmediate: true)
    }

    private func applyHeaderHeightChange(_ newHeaderHeight: CGFloat) {
        let oldHeaderHeight = layout.topHeaderHeight
        let oldStep = oldHeaderHeight > 0.5 ? (oldHeaderHeight + layout.headerBottomSpacing) : 0
        let newStep = newHeaderHeight > 0.5 ? (newHeaderHeight + layout.headerBottomSpacing) : 0
        let delta = newStep - oldStep

        let ctx = UICollectionViewLayoutInvalidationContext()
        ctx.contentSizeAdjustment = CGSize(width: 0, height: delta)
        if !items.isEmpty {
            ctx.invalidateItems(at: (0..<items.count).map { IndexPath(item: $0, section: 0) })
        }
        if oldHeaderHeight > 0.5 || newHeaderHeight > 0.5 {
            ctx.invalidateSupplementaryElements(
                ofKind: UICollectionView.elementKindSectionHeader,
                at: [IndexPath(item: 0, section: 0)]
            )
        }
        if currentScrollY > 0.5 {
            let newMaxOffsetY = max(
                minOffsetY,
                (layout.totalHeight + delta) - collectionView.bounds.height + collectionView.adjustedContentInset.bottom
            )
            let desiredY = min(newMaxOffsetY, max(minOffsetY, collectionView.contentOffset.y + delta))
            let adj = desiredY - collectionView.contentOffset.y
            if abs(adj) > 0.25 {
                ctx.contentOffsetAdjustment = CGPoint(x: 0, y: adj)
                layout.recordExternalOffsetAdjustmentY(adj)
            }
        }
        layout.topHeaderHeight = newHeaderHeight
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            layout.invalidateLayout(with: ctx)
            collectionView.layoutIfNeeded()
            CATransaction.commit()
        }
        if let cfg = currentConfig {
            refreshVisibleTopHeader(config: cfg)
        }
        syncObservedOffset()
    }

    private func reconfigureChangedVisibleCells(
        oldItems: [Item],
        newItems: [Item],
        config: Configuration,
        deferWhileScrolling: Bool
    ) {
        let count = collectionView.numberOfItems(inSection: 0)
        let isActivelyScrolling = deferWhileScrolling && (collectionView.isDragging || collectionView.isDecelerating)
        var changedIndexPaths: [IndexPath] = []
        var deferredAny = false
        for indexPath in collectionView.indexPathsForVisibleItems {
            let idx = indexPath.item
            guard idx < count, idx < oldItems.count, idx < newItems.count,
                  let cell = collectionView.cellForItem(at: indexPath) as? TimelineRowCell else { continue }
            let oldItem = oldItems[idx]
            let newItem = newItems[idx]
            let boundMismatch = cell.boundItemID != newItem.id
            let cachedItem = cell.lastRenderedSnapshot as? Item
            if boundMismatch || oldItem != newItem || cachedItem != newItem || cell.lastEnvVersion != envVersion {
                if isActivelyScrolling && !boundMismatch {
                    deferredAny = true
                } else {
                    changedIndexPaths.append(indexPath)
                }
            }
        }
        if deferredAny {
            hasPendingVisibleReconfigure = true
        }
        reconfigureVisibleIndexPaths(changedIndexPaths)
    }

    private func reconfigureChangedVisibleCells(
        oldByID: [String: Item],
        newItems: [Item],
        config: Configuration,
        deferWhileScrolling: Bool
    ) {
        let count = collectionView.numberOfItems(inSection: 0)
        let isActivelyScrolling = deferWhileScrolling && (collectionView.isDragging || collectionView.isDecelerating)
        var changedIndexPaths: [IndexPath] = []
        var deferredAny = false
        for indexPath in collectionView.indexPathsForVisibleItems {
            let idx = indexPath.item
            guard idx < count, idx < newItems.count,
                  let cell = collectionView.cellForItem(at: indexPath) as? TimelineRowCell else { continue }
            let newItem = newItems[idx]
            let oldItem = oldByID[newItem.id]
            let boundMismatch = cell.boundItemID != newItem.id
            let cachedItem = cell.lastRenderedSnapshot as? Item
            if boundMismatch || oldItem != newItem || cachedItem != newItem || cell.lastEnvVersion != envVersion {
                if isActivelyScrolling && !boundMismatch {
                    deferredAny = true
                } else {
                    changedIndexPaths.append(indexPath)
                }
            }
        }
        if deferredAny {
            hasPendingVisibleReconfigure = true
        }
        reconfigureVisibleIndexPaths(changedIndexPaths)
    }

    private func flushPendingVisibleReconfigureIfNeeded() {
        guard hasPendingVisibleReconfigure else { return }
        hasPendingVisibleReconfigure = false
        let count = collectionView.numberOfItems(inSection: 0)
        var changedIndexPaths: [IndexPath] = []
        for indexPath in collectionView.indexPathsForVisibleItems {
            let idx = indexPath.item
            guard idx < count, idx < items.count,
                  let cell = collectionView.cellForItem(at: indexPath) as? TimelineRowCell else { continue }
            let item = items[idx]
            let cachedItem = cell.lastRenderedSnapshot as? Item
            if cell.boundItemID != item.id || cachedItem != item || cell.lastEnvVersion != envVersion {
                changedIndexPaths.append(indexPath)
            }
        }
        reconfigureVisibleIndexPaths(changedIndexPaths)
    }

    private func reconfigureVisibleIndexPaths(_ indexPaths: [IndexPath]) {
        guard !indexPaths.isEmpty else { return }
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            collectionView.reconfigureItems(at: indexPaths)
            collectionView.layoutIfNeeded()
            CATransaction.commit()
        }
        syncObservedOffset()
    }

    private func configureCell(_ cell: TimelineRowCell, at index: Int, item: Item, config: Configuration) {
        cell.boundItemID = item.id
        cell.lastRenderedSnapshot = item
        cell.lastEnvVersion = envVersion
        let env = config.environment
        let itemID = item.id
        let viewIdentity = heightKey(for: item)
        let rowView = config.rowContent(index, item)
        let beginResize = TimelineInlineResizeAction { [weak self] awaitsAsync in
            self?.beginInlineResize(for: itemID, awaitsAsyncContent: awaitsAsync)
        }
        cell.contentConfiguration = UIHostingConfiguration {
            rowView
                .frame(maxWidth: .infinity, alignment: .topLeading)
                .id(viewIdentity)
                .environment(\.openURL, env.openURL)
                .environment(\.leverPreviewImage, env.leverPreviewImage)
                .environment(\.leverTimelineBeginInlineResize, beginResize)
        }
        .margins(.all, 0)
    }

    private func beginInlineResize(for itemID: String, awaitsAsyncContent: Bool) {
        lastInlineResizeTriggeredAt = ContinuousClock.now
        let ttl: Duration = awaitsAsyncContent ? .seconds(12) : .milliseconds(750)
        layout.markInlineResize(itemID: itemID, duration: ttl)
        cancelProgrammaticAnimation()
    }

    private func refreshVisibleTopHeader(config: Configuration) {
        guard layout.topHeaderHeight > 0.5 else { return }
        let ip = IndexPath(item: 0, section: 0)
        if let header = collectionView.supplementaryView(
            forElementKind: UICollectionView.elementKindSectionHeader,
            at: ip
        ) as? TimelineTopHeaderView {
            header.configure(
                isLoading: config.isLoadingOlder,
                error: config.olderLoadError,
                idleLabel: config.olderIdleLabel,
                onTap: config.onLoadOlder
            )
        }
    }

    private func resolvedHeaderHeight(for config: Configuration) -> CGFloat {
        guard !config.items.isEmpty else { return 0 }
        if config.hasMoreOlder || config.isLoadingOlder || (config.olderLoadError?.isEmpty == false) {
            return 40
        }
        return 0
    }

    private func deduplicated(_ list: [Item]) -> [Item] {
        var seen = Set<String>()
        seen.reserveCapacity(list.count)
        var out: [Item] = []
        out.reserveCapacity(list.count)
        for item in list {
            if seen.insert(item.id).inserted {
                out.append(item)
            }
        }
        return out
    }

    // MARK: - Safe Area Inset Management (Full-Bleed Liquid Glass + Keyboard Tracking)

    private func applySafeAreaInsetsIfNeeded() {
        guard isViewLoaded, let cfg = currentConfig else { return }
        let baseTop = max(0, view.safeAreaInsets.top - additionalSafeAreaInsets.top)
        let baseBottom = max(0, view.safeAreaInsets.bottom - additionalSafeAreaInsets.bottom)
        let nextTop = max(0, cfg.desiredTopInset - baseTop)
        let nextBottom = max(0, cfg.desiredBottomInset - baseBottom)
        let cur = additionalSafeAreaInsets
        if abs(cur.top - nextTop) > 0.5 || abs(cur.bottom - nextBottom) > 0.5 {
            additionalSafeAreaInsets = UIEdgeInsets(top: nextTop, left: 0, bottom: nextBottom, right: 0)
        }
    }

    // MARK: - Scroll Geometry Helpers

    private var minOffsetY: CGFloat {
        -collectionView.adjustedContentInset.top
    }

    private var maxOffsetY: CGFloat {
        let insetBottom = collectionView.adjustedContentInset.bottom
        return max(minOffsetY, layout.totalHeight - collectionView.bounds.height + insetBottom)
    }

    private var currentScrollY: CGFloat {
        collectionView.contentOffset.y + collectionView.adjustedContentInset.top
    }

    private var distanceFromBottom: CGFloat {
        max(0, maxOffsetY - collectionView.contentOffset.y)
    }

    private var isUserScrolling: Bool {
        collectionView.isDragging || collectionView.isTracking || collectionView.isDecelerating
    }

    private func isPreferAnimatedFollowActive() -> Bool {
        guard let until = preferAnimatedFollowUntil else { return false }
        return ContinuousClock.now < until
    }

    private func syncFarFromBottomIfNeeded() {
        let nextFar = distanceFromBottom > 240
        if farFromBottom != nextFar {
            farFromBottom = nextFar
            emitChromeState()
        }
    }

    private func syncObservedOffset() {
        _ = layout.consumeOffsetAdjustmentY()
        lastOffsetY = collectionView.contentOffset.y
    }

    private func reconcileAfterSelfSizingIfNeeded() {
        let shouldSyncInlineResize = layout.consumeInlineResizeFollowSync()
        let shouldVerifyBottomPin = layout.consumeBottomPinVerification()

        if shouldSyncInlineResize {
            let clampedY = max(minOffsetY, min(maxOffsetY, collectionView.contentOffset.y))
            if !isUserScrolling && abs(collectionView.contentOffset.y - clampedY) > 0.5 {
                UIView.performWithoutAnimation {
                    CATransaction.begin()
                    CATransaction.setDisableActions(true)
                    collectionView.contentOffset = CGPoint(x: collectionView.contentOffset.x, y: clampedY)
                    CATransaction.commit()
                }
            }
            if !isUserScrolling,
               !layout.isProgrammaticAnimating,
               !needsInitialPositioning,
               layout.activeAnchorID == nil,
               currentConfig?.holdBottomFollow != true,
               !items.isEmpty {
                let nextFollowing = distanceFromBottom <= TimelineScrollPolicy.flushBottomTolerance
                if following != nextFollowing || layout.isFollowingBottom != nextFollowing {
                    following = nextFollowing
                    layout.isFollowingBottom = nextFollowing
                    if nextFollowing && unseen {
                        unseen = false
                    }
                    emitChromeState()
                }
            }
            syncObservedOffset()
            syncFarFromBottomIfNeeded()
        }

        guard shouldVerifyBottomPin,
              following,
              !isUserScrolling,
              !layout.isProgrammaticAnimating,
              !needsInitialPositioning,
              layout.activeAnchorID == nil,
              currentConfig?.holdBottomFollow != true,
              !items.isEmpty else {
            return
        }
        let targetY = maxOffsetY > minOffsetY + 0.5 ? maxOffsetY : minOffsetY
        guard abs(collectionView.contentOffset.y - targetY) > 0.5 else { return }
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            collectionView.contentOffset = CGPoint(x: collectionView.contentOffset.x, y: targetY)
            CATransaction.commit()
        }
        syncObservedOffset()
        syncFarFromBottomIfNeeded()
    }

    private func emitChromeState() {
        let state = ChromeState(
            following: following,
            farFromBottom: farFromBottom,
            unseen: unseen,
            contentVisible: contentVisible,
            showHoldingSkeleton: showHoldingSkeleton
        )
        guard lastEmittedChrome != state else { return }
        lastEmittedChrome = state
        guard let callback = currentConfig?.onScrollChromeChange else { return }
        if isApplyingConfiguration
            || collectionView.isInLayoutSubviews
            || collectionView.isRunningAfterLayout
            || isUserScrolling
            || layout.isProgrammaticAnimating {
            guard !hasScheduledChromeEmit else { return }
            hasScheduledChromeEmit = true
            DispatchQueue.main.async { [weak self] in
                guard let self else { return }
                self.hasScheduledChromeEmit = false
                guard let latest = self.lastEmittedChrome else { return }
                self.currentConfig?.onScrollChromeChange?(
                    latest.following,
                    latest.farFromBottom,
                    latest.unseen,
                    latest.contentVisible,
                    latest.showHoldingSkeleton
                )
            }
        } else {
            callback(state.following, state.farFromBottom, state.unseen, state.contentVisible, state.showHoldingSkeleton)
        }
    }

    // MARK: - Bottom Navigation & Anchor Landing

    private func stopDecelerationIfNeeded() {
        guard isViewLoaded, collectionView.isDecelerating, !collectionView.isTracking else { return }
        let clampedY = max(minOffsetY, min(maxOffsetY, collectionView.contentOffset.y))
        layout.isUserInteracting = false
        layout.isScrollingUp = false
        suppressDecelerationSettle = true
        collectionView.setContentOffset(CGPoint(x: collectionView.contentOffset.x, y: clampedY), animated: false)
        suppressDecelerationSettle = false
        syncObservedOffset()
    }

    private func convergeBottomOffsetWithoutAnimation(maxPasses: Int = 8) {
        guard isViewLoaded, collectionView.bounds.width > 1, !items.isEmpty else { return }
        UIView.performWithoutAnimation {
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            collectionView.layoutIfNeeded()
            for _ in 0..<maxPasses {
                let targetY = maxOffsetY
                let desiredY = targetY > minOffsetY + 0.5 ? targetY : minOffsetY
                if abs(collectionView.contentOffset.y - desiredY) <= 0.5 {
                    break
                }
                collectionView.contentOffset = CGPoint(x: 0, y: desiredY)
                collectionView.layoutIfNeeded()
            }
            CATransaction.commit()
        }
        syncObservedOffset()
    }

    private func hasUnmeasuredTailItems(tailCount: Int = 3) -> Bool {
        let width = layout.contentWidth
        guard width > 1, !items.isEmpty else { return false }
        let start = max(0, items.count - tailCount)
        let store = TimelineHeightStore.shared
        for idx in start..<items.count {
            if store.height(for: heightKey(for: items[idx]), conversationKey: conversationKey, width: width) == nil {
                return true
            }
        }
        return false
    }

    private func goToBottom(animated: Bool) {
        cancelAnchor(notifyFinished: true)
        cancelProgrammaticAnimation()
        stopDecelerationIfNeeded()
        flushPendingVisibleReconfigureIfNeeded()
        layout.clearInlineResize()
        layout.isUserInteracting = false
        layout.isScrollingUp = false
        followTracker.reset()
        following = true
        layout.isFollowingBottom = true
        unseen = false
        revealContentIfHidden()
        emitChromeState()

        if animated {
            preferAnimatedFollowUntil = ContinuousClock.now.advanced(by: .milliseconds(500))
        } else {
            preferAnimatedFollowUntil = nil
        }

        if collectionView.bounds.width > 1 {
            collectionView.layoutIfNeeded()
            if maxOffsetY > minOffsetY + 0.5
                || collectionView.contentOffset.y > maxOffsetY + 0.5
                || hasUnmeasuredTailItems() {
                scrollToBottomOffset(animated: animated, duration: 0.28)
            }
        }
        currentConfig?.onSaveScrollState?(
            conversationKey,
            SavedTimelineScrollState(isAtBottom: true, anchorViewID: nil, anchorOffsetFromTop: 0)
        )
    }

    private func scrollToBottomOffset(animated: Bool, duration: Double = 0.24, spring: Bool = false) {
        guard isViewLoaded, collectionView.bounds.width > 1 else { return }
        stopDecelerationIfNeeded()
        let reduceMotion = currentConfig?.environment.reduceMotion ?? false

        if animated && !reduceMotion && !items.isEmpty {
            cancelProgrammaticAnimation()
            let originalOffsetY = collectionView.contentOffset.y
            let viewportHeight = max(
                1,
                collectionView.bounds.height
                    - collectionView.adjustedContentInset.top
                    - collectionView.adjustedContentInset.bottom
            )
            let maxGlideSpan = max(viewportHeight * 1.35, 720)
            let rawDistance = maxOffsetY - originalOffsetY

            // For long jumps across many/very-long turns or unmeasured tail turns, measure the
            // bottom viewport atomically off-frame first, then stage ~1.35 viewports above the
            // converged bottom so the glide shows live cells on every frame with zero blank void,
            // zero short-stopping, and zero end-of-animation teleport.
            if rawDistance > maxGlideSpan || hasUnmeasuredTailItems() {
                UIView.performWithoutAnimation {
                    CATransaction.begin()
                    CATransaction.setDisableActions(true)
                    convergeBottomOffsetWithoutAnimation(maxPasses: 8)
                    let convergedMaxY = maxOffsetY
                    let clampedOriginalY = max(minOffsetY, min(originalOffsetY, convergedMaxY))
                    let totalDist = max(0, convergedMaxY - clampedOriginalY)
                    // Hold `isProgrammaticAnimating` while staging so self-sizing cells above the
                    // bottom viewport don't snap `contentOffset` all the way to `maxOffsetY` before
                    // the glide even starts.
                    layout.isProgrammaticAnimating = true
                    for _ in 0..<3 {
                        let curMaxY = maxOffsetY
                        let desiredStartY = max(
                            clampedOriginalY,
                            max(minOffsetY, curMaxY - min(totalDist, maxGlideSpan))
                        )
                        if abs(collectionView.contentOffset.y - desiredStartY) <= 1.0 && collectionView.contentOffset.y < curMaxY - 1.0 {
                            break
                        }
                        collectionView.contentOffset = CGPoint(x: 0, y: desiredStartY)
                        collectionView.layoutIfNeeded()
                    }
                    layout.isProgrammaticAnimating = false
                    CATransaction.commit()
                }
            }

            let startY = collectionView.contentOffset.y
            let targetY = maxOffsetY
            guard abs(targetY - startY) > 1 else {
                convergeBottomOffsetWithoutAnimation(maxPasses: 4)
                syncFarFromBottomIfNeeded()
                return
            }

            layout.isProgrammaticAnimating = true
            bottomScrollStartOffsetY = startY
            bottomScrollStartTime = CACurrentMediaTime()
            bottomScrollDuration = max(0.14, duration)
            let link = CADisplayLink(target: DisplayLinkProxy(owner: self), selector: #selector(DisplayLinkProxy.tick(_:)))
            if #available(iOS 15.0, *) {
                link.preferredFrameRateRange = CAFrameRateRange(minimum: 60, maximum: 120, preferred: 120)
            }
            link.add(to: .main, forMode: .common)
            bottomScrollDisplayLink = link
        } else {
            cancelProgrammaticAnimation()
            convergeBottomOffsetWithoutAnimation(maxPasses: 8)
            syncFarFromBottomIfNeeded()
        }
    }

    private func handleBottomScrollTick(_ link: CADisplayLink) {
        guard layout.isProgrammaticAnimating, !collectionView.isTracking else {
            cancelProgrammaticAnimation()
            return
        }
        let elapsed = CACurrentMediaTime() - bottomScrollStartTime
        let progress = min(1.0, max(0.0, elapsed / bottomScrollDuration))
        // Smooth cubic ease-out (critically damped, zero overshoot) tracking live `maxOffsetY`
        // on every frame so late-arriving Markdown or streaming height growth lands cleanly at 0pt.
        let eased = 1.0 - pow(1.0 - progress, 3.0)
        let liveTargetY = maxOffsetY
        let nextY = bottomScrollStartOffsetY + (liveTargetY - bottomScrollStartOffsetY) * CGFloat(eased)

        collectionView.contentOffset = CGPoint(x: 0, y: nextY)
        lastOffsetY = collectionView.contentOffset.y

        if progress >= 1.0 {
            cancelProgrammaticAnimation()
            if following && !isUserScrolling {
                convergeBottomOffsetWithoutAnimation(maxPasses: 4)
            }
            syncFarFromBottomIfNeeded()
            emitChromeState()
            persistCurrentScrollState()
        }
    }

    private func cancelProgrammaticAnimation() {
        bottomScrollDisplayLink?.invalidate()
        bottomScrollDisplayLink = nil
        layout.isProgrammaticAnimating = false
    }

    private func armAnchor(targetID: String, offsetFromTop: CGFloat) {
        cancelProgrammaticAnimation()
        stopDecelerationIfNeeded()
        layout.clearInlineResize()
        anchorVerifyTask?.cancel()
        anchorVerifyTask = nil
        layout.activeAnchorID = targetID
        followTracker.reset()
        following = false
        layout.isFollowingBottom = false
        unseen = false
        emitChromeState()

        if collectionView.bounds.width > 1 {
            applyAnchorOffsetNow(targetID: targetID, offsetFromTop: offsetFromTop)
        } else {
            needsInitialPositioning = true
        }
        if !contentVisible {
            armRevealFailsafe(.milliseconds(180), scheduleHoldingSkeleton: false)
        }
        scheduleAnchorVerification(targetID: targetID, offsetFromTop: offsetFromTop)
    }

    private func applyAnchorOffsetNow(targetID: String, offsetFromTop: CGFloat) {
        guard let frame = layout.frame(for: targetID) else { return }
        let insetTop = collectionView.adjustedContentInset.top
        let rawY = frame.minY - insetTop - offsetFromTop
        let clampedY = max(minOffsetY, min(maxOffsetY, rawY))
        UIView.performWithoutAnimation {
            collectionView.contentOffset = CGPoint(x: 0, y: clampedY)
            collectionView.layoutIfNeeded()
        }
        syncObservedOffset()
        syncFarFromBottomIfNeeded()
    }

    private func scheduleAnchorVerification(targetID: String, offsetFromTop: CGFloat) {
        anchorVerifyTask?.cancel()
        anchorVerifyTask = Task { @MainActor [weak self] in
            do { try await Task.sleep(for: .milliseconds(28)) } catch { return }
            guard !Task.isCancelled, let self, !self.isUserScrolling, self.layout.activeAnchorID == targetID else { return }

            if let frame = self.layout.frame(for: targetID) {
                let insetTop = self.collectionView.adjustedContentInset.top
                let desiredY = max(self.minOffsetY, min(self.maxOffsetY, frame.minY - insetTop - offsetFromTop))
                if abs(self.collectionView.contentOffset.y - desiredY) > 1.5 {
                    self.applyAnchorOffsetNow(targetID: targetID, offsetFromTop: offsetFromTop)
                }
            }

            self.revealContentIfHidden()

            guard self.currentConfig?.holdBottomFollow != true else { return }
            do { try await Task.sleep(for: .milliseconds(160)) } catch { return }
            guard !Task.isCancelled, !self.isUserScrolling,
                  self.layout.activeAnchorID == targetID,
                  self.currentConfig?.holdBottomFollow != true else { return }
            self.finishAnchor()
        }
    }

    private func finishAnchor() {
        let finishedID = layout.activeAnchorID
        anchorVerifyTask?.cancel()
        anchorVerifyTask = nil
        layout.activeAnchorID = nil
        revealContentIfHidden()
        let atBottom = distanceFromBottom <= TimelineScrollPolicy.bottomPinThreshold
        if following != atBottom {
            following = atBottom
            layout.isFollowingBottom = atBottom
        }
        syncFarFromBottomIfNeeded()
        emitChromeState()
        persistCurrentScrollState()
        if let finishedID {
            currentConfig?.onAnchorFinished?(finishedID)
        }
    }

    private func cancelAnchor(notifyFinished: Bool) {
        let previousID = layout.activeAnchorID
        anchorVerifyTask?.cancel()
        anchorVerifyTask = nil
        layout.activeAnchorID = nil
        if notifyFinished, let previousID {
            currentConfig?.onAnchorFinished?(previousID)
        }
    }

    private func revealContentIfHidden() {
        revealFailsafeTask?.cancel()
        revealFailsafeTask = nil
        holdingSkeletonTask?.cancel()
        holdingSkeletonTask = nil
        if !contentVisible || showHoldingSkeleton {
            contentVisible = true
            showHoldingSkeleton = false
            collectionView.alpha = 1
            emitChromeState()
        }
    }

    private func hideContentForInitialLanding(failsafe: Duration, scheduleHoldingSkeleton: Bool) {
        if contentVisible {
            contentVisible = false
            collectionView.alpha = 0
        }
        if !scheduleHoldingSkeleton && showHoldingSkeleton {
            showHoldingSkeleton = false
        }
        emitChromeState()
        armRevealFailsafe(failsafe, scheduleHoldingSkeleton: scheduleHoldingSkeleton)
    }

    private func armRevealFailsafe(_ duration: Duration, scheduleHoldingSkeleton: Bool) {
        revealFailsafeTask?.cancel()
        holdingSkeletonTask?.cancel()
        if scheduleHoldingSkeleton {
            holdingSkeletonTask = Task { @MainActor [weak self] in
                do { try await Task.sleep(for: .milliseconds(80)) } catch { return }
                guard !Task.isCancelled, let self else { return }
                self.holdingSkeletonTask = nil
                if !self.contentVisible,
                   self.currentConfig?.holdBottomFollow == true,
                   self.currentConfig?.anchorTargetID == nil,
                   self.layout.activeAnchorID == nil,
                   !self.items.isEmpty {
                    self.showHoldingSkeleton = true
                    self.emitChromeState()
                }
            }
        }
        revealFailsafeTask = Task { @MainActor [weak self] in
            do { try await Task.sleep(for: duration) } catch { return }
            guard !Task.isCancelled, let self else { return }
            self.revealFailsafeTask = nil
            self.revealContentIfHidden()
        }
    }

    private func cancelTasks() {
        anchorVerifyTask?.cancel()
        anchorVerifyTask = nil
        revealFailsafeTask?.cancel()
        revealFailsafeTask = nil
        holdingSkeletonTask?.cancel()
        holdingSkeletonTask = nil
    }

    // MARK: - Proactive Seamless Top Pagination

    private func maybeTriggerAutoLoadOlder() {
        guard let cfg = currentConfig,
              cfg.hasMoreOlder,
              !cfg.isLoadingOlder,
              cfg.olderLoadError == nil,
              cfg.isInitialLoadComplete,
              !cfg.holdBottomFollow,
              !layout.isProgrammaticAnimating,
              layout.activeAnchorID == nil,
              deferredPrependConfig == nil,
              hasUserScrolled,
              !items.isEmpty else {
            return
        }
        let sy = currentScrollY
        guard sy < 720, (layout.isScrollingUp || sy <= 120) else { return }

        let now = ContinuousClock.now
        if let lastFirst = lastAutoLoadFirstID, lastFirst == items.first?.id,
           let lastAt = lastAutoLoadAt, now < lastAt.advanced(by: .milliseconds(700)) {
            return
        }
        lastAutoLoadFirstID = items.first?.id
        lastAutoLoadAt = now
        cfg.onLoadOlder?()
    }

    // MARK: - UICollectionViewDataSource

    func numberOfSections(in collectionView: UICollectionView) -> Int {
        1
    }

    func collectionView(_ collectionView: UICollectionView, numberOfItemsInSection section: Int) -> Int {
        hasPendingInitialReload ? 0 : items.count
    }

    func collectionView(_ collectionView: UICollectionView, cellForItemAt indexPath: IndexPath) -> UICollectionViewCell {
        let cell = collectionView.dequeueReusableCell(
            withReuseIdentifier: TimelineRowCell.reuseIdentifier,
            for: indexPath
        ) as! TimelineRowCell
        if indexPath.item < items.count, let cfg = currentConfig {
            configureCell(cell, at: indexPath.item, item: items[indexPath.item], config: cfg)
        }
        return cell
    }

    func collectionView(
        _ collectionView: UICollectionView,
        viewForSupplementaryElementOfKind kind: String,
        at indexPath: IndexPath
    ) -> UICollectionReusableView {
        let view = collectionView.dequeueReusableSupplementaryView(
            ofKind: kind,
            withReuseIdentifier: TimelineTopHeaderView.reuseIdentifier,
            for: indexPath
        ) as! TimelineTopHeaderView
        if let cfg = currentConfig {
            view.configure(
                isLoading: cfg.isLoadingOlder,
                error: cfg.olderLoadError,
                idleLabel: cfg.olderIdleLabel,
                onTap: cfg.onLoadOlder
            )
        }
        return view
    }

    func collectionView(
        _ collectionView: UICollectionView,
        willDisplay cell: UICollectionViewCell,
        forItemAt indexPath: IndexPath
    ) {
        guard let rowCell = cell as? TimelineRowCell,
              indexPath.item < items.count,
              let cfg = currentConfig else { return }
        let item = items[indexPath.item]
        let cachedItem = rowCell.lastRenderedSnapshot as? Item
        if rowCell.boundItemID != item.id || cachedItem != item || rowCell.lastEnvVersion != envVersion {
            configureCell(rowCell, at: indexPath.item, item: item, config: cfg)
        }
    }

    // MARK: - UIScrollViewDelegate

    func scrollViewWillBeginDragging(_ scrollView: UIScrollView) {
        resignEmptyTextViewFirstResponders()
        hasUserScrolled = true
        layout.clearInlineResize()
        layout.isUserInteracting = true
        syncObservedOffset()
        followTracker.beginGesture()
        cancelProgrammaticAnimation()
        preferAnimatedFollowUntil = nil
        revealContentIfHidden()
        cancelAnchor(notifyFinished: true)
        flushDeferredPrependIfNeeded(force: true)

        if distanceFromBottom > TimelineScrollPolicy.bottomPinThreshold && following {
            following = false
            layout.isFollowingBottom = false
            emitChromeState()
        }
        currentConfig?.onUserScrollInteraction?()
    }

    func scrollViewDidScroll(_ scrollView: UIScrollView) {
        let offsetY = scrollView.contentOffset.y
        let layoutAdjustmentY = layout.consumeOffsetAdjustmentY()
        let rawDeltaY = offsetY - lastOffsetY
        let userDeltaY = rawDeltaY - layoutAdjustmentY
        lastOffsetY = offsetY

        let isProgrammaticPass = isApplyingConfiguration
            || collectionView.isInLayoutSubviews
            || collectionView.isRunningAfterLayout
            || suppressDecelerationSettle
            || layout.isProgrammaticAnimating

        if !isProgrammaticPass {
            let effectiveUpward = TimelineScrollPolicy.effectiveUpwardDeltaY(
                userDeltaY: userDeltaY,
                offsetY: offsetY,
                maxOffsetY: maxOffsetY
            )
            let isInBottomOverscroll = offsetY > maxOffsetY + 0.25
            if scrollView.isDragging {
                let panVelY = scrollView.panGestureRecognizer.velocity(in: scrollView).y
                if abs(panVelY) > 10 {
                    layout.isScrollingUp = panVelY > 0 && !isInBottomOverscroll
                } else if effectiveUpward < -0.25 {
                    layout.isScrollingUp = true
                } else if userDeltaY > 0.25 {
                    layout.isScrollingUp = false
                }
            } else if effectiveUpward < -0.25 {
                layout.isScrollingUp = true
            } else if userDeltaY > 0.25 {
                layout.isScrollingUp = false
            }

            if isUserScrolling {
                hasUserScrolled = true
                let panVelY: CGFloat? = scrollView.isDragging
                    ? scrollView.panGestureRecognizer.velocity(in: scrollView).y
                    : nil
                let nextFollowing = followTracker.recordUserScroll(
                    userDeltaY: userDeltaY,
                    offsetY: offsetY,
                    minOffsetY: minOffsetY,
                    maxOffsetY: maxOffsetY,
                    panVelocityY: panVelY,
                    currentlyFollowing: following
                )
                if following != nextFollowing {
                    following = nextFollowing
                    layout.isFollowingBottom = nextFollowing
                }
                if nextFollowing && unseen {
                    unseen = false
                }
            }
        }

        syncFarFromBottomIfNeeded()
        emitChromeState()

        if !isProgrammaticPass {
            if deferredPrependConfig != nil {
                flushDeferredPrependIfNeeded(force: false)
            } else {
                maybeTriggerAutoLoadOlder()
            }
        }
    }

    func scrollViewDidEndDragging(_ scrollView: UIScrollView, willDecelerate decelerate: Bool) {
        if !decelerate {
            handleScrollSettled()
        }
    }

    func scrollViewDidEndDecelerating(_ scrollView: UIScrollView) {
        guard !suppressDecelerationSettle, !layout.isProgrammaticAnimating else { return }
        handleScrollSettled()
    }

    func scrollViewShouldScrollToTop(_ scrollView: UIScrollView) -> Bool {
        guard maxOffsetY > minOffsetY + 0.5 else { return true }
        cancelProgrammaticAnimation()
        cancelAnchor(notifyFinished: true)
        layout.clearInlineResize()
        hasUserScrolled = true
        followTracker.reset()
        layout.isScrollingUp = true
        if following {
            following = false
            layout.isFollowingBottom = false
            emitChromeState()
        }
        return true
    }

    func scrollViewDidScrollToTop(_ scrollView: UIScrollView) {
        cancelProgrammaticAnimation()
        hasUserScrolled = true
        layout.isScrollingUp = true
        handleScrollSettled()
        maybeTriggerAutoLoadOlder()
    }

    private var hasActiveModalPresentation: Bool {
        var vc: UIViewController? = self
        while let cur = vc {
            if cur.presentedViewController != nil {
                return true
            }
            vc = cur.parent
        }
        return false
    }

    func scrollViewDidChangeAdjustedContentInset(_ scrollView: UIScrollView) {
        let newTop = scrollView.adjustedContentInset.top
        let newBottom = scrollView.adjustedContentInset.bottom
        let topDelta = newTop - lastAdjustedTopInset
        let bottomDelta = newBottom - lastAdjustedBottomInset
        let hadPreviousInsets = (lastAdjustedTopInset > 0.5 || lastAdjustedBottomInset > 0.5)
        lastAdjustedTopInset = newTop
        lastAdjustedBottomInset = newBottom

        guard !needsInitialPositioning, !items.isEmpty else { return }

        if let activeID = layout.activeAnchorID, !isUserScrolling, let cfg = currentConfig {
            if abs(topDelta) > 0.5 || abs(bottomDelta) > 0.5 {
                applyAnchorOffsetNow(targetID: activeID, offsetFromTop: cfg.anchorOffsetFromTop)
            }
            return
        }

        if following && !isUserScrolling && abs(bottomDelta) > 0.5 {
            let targetY = maxOffsetY
            if abs(scrollView.contentOffset.y - targetY) > 1.0 {
                // Skip competing CADisplayLink scroll animations while a modal sheet is
                // presenting/dismissing over the timeline so sheet transitions stay 120Hz smooth.
                let isKeyboardResize = hadPreviousInsets
                    && !hasActiveModalPresentation
                    && (currentConfig?.animateNewArrivals == true)
                    && abs(bottomDelta) > 60
                if isKeyboardResize {
                    scrollToBottomOffset(animated: true, duration: 0.24)
                } else {
                    scrollToBottomOffset(animated: false)
                }
            }
        } else if hadPreviousInsets && !following && !isUserScrolling && abs(topDelta) > 0.5 {
            let targetY = max(minOffsetY, scrollView.contentOffset.y - topDelta)
            if abs(targetY - scrollView.contentOffset.y) > 0.5 {
                UIView.performWithoutAnimation {
                    scrollView.contentOffset = CGPoint(x: 0, y: targetY)
                }
                syncObservedOffset()
            }
        }
    }

    private func handleScrollSettled() {
        layout.isUserInteracting = false
        layout.isScrollingUp = false
        flushDeferredPrependIfNeeded(force: true)
        flushPendingVisibleReconfigureIfNeeded()

        let nextFollowing = followTracker.settle(
            minOffsetY: minOffsetY,
            maxOffsetY: maxOffsetY,
            offsetY: collectionView.contentOffset.y,
            currentlyFollowing: following
        )
        if following != nextFollowing {
            following = nextFollowing
            layout.isFollowingBottom = nextFollowing
        }
        if nextFollowing && unseen {
            unseen = false
        }
        syncObservedOffset()
        syncFarFromBottomIfNeeded()
        emitChromeState()
        persistCurrentScrollState()
        maybeTriggerAutoLoadOlder()
    }

    // MARK: - Tap Tracking (Cell Expand Direction + Keyboard Dismiss)

    private func isInteractiveUIKitControl(_ view: UIView?) -> Bool {
        var current = view
        while let candidate = current, candidate !== collectionView {
            if candidate is UIControl {
                return true
            }
            if let textView = candidate as? UITextView {
                if textView.isEditable || textView.isFirstResponder || textView.selectedRange.length > 0 {
                    return true
                }
            }
            current = candidate.superview
        }
        return false
    }

    private func containsFirstResponder(in view: UIView) -> Bool {
        if view.isFirstResponder { return true }
        for subview in view.subviews where containsFirstResponder(in: subview) {
            return true
        }
        return false
    }

    /// Resigns any non-editable `UITextView` stuck as first responder with an empty selection
    /// so stale responder state never interferes with scrolling or subsequent tap handling,
    /// while preserving intentional non-empty text selections across short scrolls.
    private func resignEmptyTextViewFirstResponders() {
        if InlineSelectableTextViewPool.shared.resignEmptyFirstResponderIfNeeded() {
            return
        }
        guard InlineSelectableTextViewPool.shared.hasEmbeddedFallbackPresent else { return }
        for cell in collectionView.visibleCells {
            if resignEmptyTextViewFirstResponder(in: cell) {
                return
            }
        }
    }

    private func resignEmptyTextViewFirstResponder(in view: UIView) -> Bool {
        if let textView = view as? UITextView,
           !textView.isEditable,
           textView.isFirstResponder,
           textView.selectedRange.length == 0 {
            _ = textView.resignFirstResponder()
            return true
        }
        for subview in view.subviews {
            if resignEmptyTextViewFirstResponder(in: subview) {
                return true
            }
        }
        return false
    }

    private func hasRecentInlineResizeTap() -> Bool {
        guard let triggeredAt = lastInlineResizeTriggeredAt else { return false }
        return ContinuousClock.now < triggeredAt.advanced(by: .milliseconds(150))
    }

    @objc private func handleCollectionTap(_ gesture: UITapGestureRecognizer) {
        guard gesture.state == .ended else { return }
        let point = gesture.location(in: collectionView)
        if let indexPath = collectionView.indexPathForItem(at: point), indexPath.item < items.count {
            layout.markRecentlyTapped(itemID: items[indexPath.item].id)
        }
        if isInteractiveUIKitControl(collectionView.hitTest(point, with: nil)) || hasRecentInlineResizeTap() {
            return
        }
        let shouldDismissKeyboard = currentConfig?.tapDismissKeyboardEnabled == true
        let hasFirstResponder = !shouldDismissKeyboard && containsFirstResponder(in: collectionView)
        guard shouldDismissKeyboard || hasFirstResponder else { return }
        // Defer one runloop turn so simultaneous SwiftUI Button actions inside
        // UIHostingConfiguration fire first and suppress unwanted keyboard dismissal.
        DispatchQueue.main.async { [weak self] in
            guard let self, !self.hasRecentInlineResizeTap() else { return }
            if self.currentConfig?.tapDismissKeyboardEnabled == true {
                self.currentConfig?.onTapDismissKeyboard?()
            } else if !self.isInteractiveUIKitControl(self.collectionView.hitTest(point, with: nil)),
                      self.containsFirstResponder(in: self.collectionView) {
                self.collectionView.endEditing(false)
            }
        }
    }

    func gestureRecognizer(
        _ gestureRecognizer: UIGestureRecognizer,
        shouldRecognizeSimultaneouslyWith otherGestureRecognizer: UIGestureRecognizer
    ) -> Bool {
        true
    }

    func gestureRecognizer(_ gestureRecognizer: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        let point = touch.location(in: collectionView)
        if let indexPath = collectionView.indexPathForItem(at: point), indexPath.item < items.count {
            layout.markRecentlyTapped(itemID: items[indexPath.item].id)
        }
        if isInteractiveUIKitControl(touch.view) {
            return false
        }
        return true
    }
}

// MARK: - UIViewControllerRepresentable Bridge

private struct TimelineCollectionBridge<Item: Identifiable & Equatable, RowContent: View>: UIViewControllerRepresentable
where Item.ID == String {
    let conversationKey: String
    let items: [Item]
    let latestToken: String?
    let followRequest: Int
    let animatedFollowRequest: Int
    let animateNewArrivals: Bool
    let isInitialLoadComplete: Bool
    let hasMoreOlder: Bool
    let isLoadingOlder: Bool
    let olderLoadError: String?
    let olderIdleLabel: String
    let holdBottomFollow: Bool
    let anchorTargetID: String?
    let anchorOffsetFromTop: CGFloat
    let anchorRequest: Int
    let tapDismissKeyboardEnabled: Bool
    let desiredTopInset: CGFloat
    let desiredBottomInset: CGFloat
    let hasMeasuredSafeInsets: Bool
    let scrollToBottomTrigger: Int
    let rowContent: (Int, Item) -> RowContent
    let onLoadOlder: (() -> Void)?
    let onTapDismissKeyboard: (() -> Void)?
    let onUserScrollInteraction: (() -> Void)?
    let onAnchorFinished: ((String) -> Void)?
    let onSaveScrollState: ((String, SavedTimelineScrollState) -> Void)?
    let onScrollChromeChange: ((_ following: Bool, _ farFromBottom: Bool, _ unseen: Bool, _ contentVisible: Bool, _ showHoldingSkeleton: Bool) -> Void)?

    final class Coordinator {
        var lastScrollToBottomTrigger: Int = 0
    }

    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIViewController(context: Context) -> TimelineCollectionViewController<Item, RowContent> {
        let vc = TimelineCollectionViewController<Item, RowContent>()
        context.coordinator.lastScrollToBottomTrigger = scrollToBottomTrigger
        vc.apply(makeConfig(context: context))
        return vc
    }

    func updateUIViewController(_ vc: TimelineCollectionViewController<Item, RowContent>, context: Context) {
        vc.apply(makeConfig(context: context))
        if context.coordinator.lastScrollToBottomTrigger != scrollToBottomTrigger {
            context.coordinator.lastScrollToBottomTrigger = scrollToBottomTrigger
            vc.requestGoToBottom(animated: true)
        }
    }

    static func dismantleUIViewController(
        _ vc: TimelineCollectionViewController<Item, RowContent>,
        coordinator: Coordinator
    ) {
        TimelineLiveActivityNotifier.shared.unregister(vc)
        vc.persistCurrentScrollState()
    }

    private func makeConfig(context: Context) -> TimelineCollectionViewController<Item, RowContent>.Configuration {
        let env = ForwardedTimelineEnvironment(
            openURL: context.environment.openURL,
            leverPreviewImage: context.environment.leverPreviewImage,
            reduceMotion: context.environment.accessibilityReduceMotion
        )
        return .init(
            conversationKey: conversationKey,
            items: items,
            latestToken: latestToken,
            followRequest: followRequest,
            animatedFollowRequest: animatedFollowRequest,
            animateNewArrivals: animateNewArrivals,
            isInitialLoadComplete: isInitialLoadComplete,
            hasMoreOlder: hasMoreOlder,
            isLoadingOlder: isLoadingOlder,
            olderLoadError: olderLoadError,
            olderIdleLabel: olderIdleLabel,
            holdBottomFollow: holdBottomFollow,
            anchorTargetID: anchorTargetID,
            anchorOffsetFromTop: anchorOffsetFromTop,
            anchorRequest: anchorRequest,
            tapDismissKeyboardEnabled: tapDismissKeyboardEnabled,
            desiredTopInset: desiredTopInset,
            desiredBottomInset: desiredBottomInset,
            hasMeasuredSafeInsets: hasMeasuredSafeInsets,
            environment: env,
            rowContent: rowContent,
            onLoadOlder: onLoadOlder,
            onTapDismissKeyboard: onTapDismissKeyboard,
            onUserScrollInteraction: onUserScrollInteraction,
            onAnchorFinished: onAnchorFinished,
            onSaveScrollState: onSaveScrollState,
            onScrollChromeChange: onScrollChromeChange
        )
    }
}

// MARK: - TimelineScaffold Public SwiftUI Container

/// Native upright conversation timeline container backed by an anchor-locked `UICollectionView`
/// (`TimelineCollectionLayout` + `UIHostingConfiguration`):
/// - Zero-jump upward scrolling across variable-height Markdown/table/code/media turns
/// - Seamless proactive top pagination with momentum preservation and exact anchor locking
/// - iOS 26+ Liquid Glass `.floatingTopBar` / `.floatingBottomBar` + `.soft` edge feathering
/// - Native `.interactive` keyboard dismissal, Frame-0 bottom opening, top alignment for short chats,
///   exact sub-row scroll restoration, and clean unread-start landing.
struct TimelineScaffold<
    Item: Identifiable & Equatable,
    RowContent: View,
    EmptyContent: View,
    TopBar: View,
    BottomBar: View
>: View where Item.ID == String {
    var conversationKey: String
    var items: [Item]
    var latestToken: String? = nil
    var followRequest: Int
    var animatedFollowRequest: Int = 0
    var animateNewArrivals: Bool = false
    var isInitialLoadComplete: Bool = true
    var hasMoreOlder: Bool = false
    var isLoadingOlder: Bool = false
    var olderLoadError: String? = nil
    var olderIdleLabel: String = L("加载更早的历史消息", "Load earlier messages")
    var onLoadOlder: (() -> Void)? = nil
    var holdBottomFollow: Bool = false
    var anchorTargetID: String? = nil
    var anchorOffsetFromTop: CGFloat = 0
    var anchorRequest: Int = 0
    var tapDismissKeyboardEnabled: Bool = false
    var onTapDismissKeyboard: (() -> Void)? = nil
    var onUserScrollInteraction: (() -> Void)? = nil
    var onAnchorFinished: ((String) -> Void)? = nil
    var onSaveScrollState: ((String, SavedTimelineScrollState) -> Void)? = nil
    var showDimScrim: Bool = false
    var onTapDimScrim: (() -> Void)? = nil
    @ViewBuilder var rowContent: (Int, Item) -> RowContent
    @ViewBuilder var emptyContent: () -> EmptyContent
    @ViewBuilder var topBar: () -> TopBar
    @ViewBuilder var bottomBar: () -> BottomBar

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var following: Bool = true
    @State private var farFromBottom: Bool = false
    @State private var unseen: Bool = false
    @State private var initialContentVisible: Bool = true
    @State private var showDelayedHoldingSkeleton: Bool = false
    @State private var scrollToBottomTrigger: Int = 0
    @State private var safeTopInset: CGFloat = 0
    @State private var safeBottomInset: CGFloat = 0
    @State private var hasMeasuredSafeInsets: Bool = false

    var body: some View {
        ZStack {
            TimelineCollectionBridge(
                conversationKey: conversationKey,
                items: items,
                latestToken: latestToken,
                followRequest: followRequest,
                animatedFollowRequest: animatedFollowRequest,
                animateNewArrivals: animateNewArrivals,
                isInitialLoadComplete: isInitialLoadComplete,
                hasMoreOlder: hasMoreOlder,
                isLoadingOlder: isLoadingOlder,
                olderLoadError: olderLoadError,
                olderIdleLabel: olderIdleLabel,
                holdBottomFollow: holdBottomFollow,
                anchorTargetID: anchorTargetID,
                anchorOffsetFromTop: anchorOffsetFromTop,
                anchorRequest: anchorRequest,
                tapDismissKeyboardEnabled: tapDismissKeyboardEnabled,
                desiredTopInset: safeTopInset,
                desiredBottomInset: safeBottomInset,
                hasMeasuredSafeInsets: hasMeasuredSafeInsets,
                scrollToBottomTrigger: scrollToBottomTrigger,
                rowContent: rowContent,
                onLoadOlder: onLoadOlder,
                onTapDismissKeyboard: onTapDismissKeyboard,
                onUserScrollInteraction: onUserScrollInteraction,
                onAnchorFinished: onAnchorFinished,
                onSaveScrollState: onSaveScrollState,
                onScrollChromeChange: { nextFollowing, nextFar, nextUnseen, nextVisible, nextHolding in
                    if following != nextFollowing { following = nextFollowing }
                    if farFromBottom != nextFar { farFromBottom = nextFar }
                    if unseen != nextUnseen { unseen = nextUnseen }
                    if initialContentVisible != nextVisible { initialContentVisible = nextVisible }
                    if showDelayedHoldingSkeleton != nextHolding { showDelayedHoldingSkeleton = nextHolding }
                }
            )
            .ignoresSafeArea()

            if items.isEmpty {
                ScrollView {
                    emptyContent()
                        .padding(.horizontal, 15)
                        .padding(.top, 12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .scrollDismissesKeyboard(.interactively)
                .contentShape(Rectangle())
                .simultaneousGesture(
                    TapGesture().onEnded {
                        guard tapDismissKeyboardEnabled else { return }
                        onTapDismissKeyboard?()
                    },
                    isEnabled: tapDismissKeyboardEnabled
                )
            }
        }
        .background(
            GeometryReader { proxy in
                Color.clear
                    .onAppear {
                        syncSafeInsets(proxy.safeAreaInsets)
                    }
                    .onChange(of: proxy.safeAreaInsets) { _, next in
                        syncSafeInsets(next)
                    }
            }
        )
        .overlay(alignment: .top) {
            if showDelayedHoldingSkeleton && !initialContentVisible && !items.isEmpty {
                ConversationLoadingSkeleton(message: L("正在定位未读消息…", "Jumping to unread messages…"))
                    .padding(.horizontal, 15)
                    .padding(.top, 12)
                    .allowsHitTesting(false)
            }
        }
        .overlay(alignment: .bottomTrailing) {
            ZStack {
                if initialContentVisible && !items.isEmpty && !following && farFromBottom {
                    Button {
                        Haptics.light()
                        onUserScrollInteraction?()
                        scrollToBottomTrigger &+= 1
                    } label: {
                        scrollToBottomGlyph
                            .overlay(alignment: .topTrailing) {
                                if unseen {
                                    Circle()
                                        .fill(LeverTheme.runningEmerald)
                                        .frame(width: 7, height: 7)
                                        .allowsHitTesting(false)
                                }
                            }
                            .padding(6)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(unseen ? L("回到底部，有新消息", "Scroll to bottom, new messages") : L("回到底部", "Scroll to bottom"))
                    .padding(6)
                    .transition(.scale(scale: 0.84).combined(with: .opacity))
                }
            }
            .animation(
                reduceMotion ? .easeOut(duration: 0.15) : .spring(response: 0.26, dampingFraction: 0.88),
                value: initialContentVisible && !items.isEmpty && !following && farFromBottom
            )

            if showDimScrim {
                Rectangle()
                    .fill(LeverTheme.canvas.opacity(0.62))
                    .background(.ultraThinMaterial)
                    .ignoresSafeArea()
                    .contentShape(Rectangle())
                    .onTapGesture {
                        onTapDimScrim?()
                    }
                    .transition(.opacity)
                    .zIndex(2)
            }
        }
        .animation(.easeOut(duration: 0.18), value: showDimScrim)
        .floatingTopBar {
            topBar()
        }
        .floatingBottomBar {
            bottomBar()
        }
        .background(LeverTheme.canvas)
    }

    private func syncSafeInsets(_ insets: EdgeInsets) {
        if abs(safeTopInset - insets.top) > 0.5 {
            safeTopInset = insets.top
        }
        if abs(safeBottomInset - insets.bottom) > 0.5 {
            safeBottomInset = insets.bottom
        }
        if !hasMeasuredSafeInsets {
            hasMeasuredSafeInsets = true
        }
    }

    @ViewBuilder
    private var scrollToBottomGlyph: some View {
        let icon = Image(systemName: "arrow.down")
            .font(.system(size: 14, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
            .frame(width: 38, height: 38)
            .contentShape(Circle())
        if #available(iOS 26.0, *) {
            icon.glassEffect(.regular.interactive(), in: Circle())
        } else {
            icon
                .background(.regularMaterial, in: Circle())
                .overlay(Circle().strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5))
                .shadow(color: Color.black.opacity(0.08), radius: 8, x: 0, y: 2)
        }
    }
}
