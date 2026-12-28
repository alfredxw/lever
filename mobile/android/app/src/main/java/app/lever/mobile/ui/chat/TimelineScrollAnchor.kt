package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.interaction.collectIsDraggedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.KeyboardArrowDown
import androidx.compose.material3.Icon
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import app.lever.mobile.i18n.L
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlin.math.roundToInt

/**
 * Pure JVM-testable bottom-follow policy mirrored from iOS `TimelineFollowTracker`:
 * - Accumulates directional drag deltas so slow 120Hz upward drags reliably unpin.
 * - Never re-pins during or right after an upward scroll just because the user stopped near bottom.
 * - Never breaks bottom-pin when a large streaming chunk grows layout height while idle.
 * - Re-pins when the user scrolls back down within `pinThresholdPx`, sits flush at bottom,
 *   or when the entire timeline fits inside the viewport.
 */
object TimelineScrollPolicy {
    const val BOTTOM_PIN_THRESHOLD_DP = 20f
    const val FLUSH_BOTTOM_TOLERANCE_DP = 2f
    const val DIRECTIONAL_INTENT_TRAVEL_DP = 4f
    const val FLING_VELOCITY_THRESHOLD_PX = 150f

    enum class UserScrollIntent {
        Neutral,
        AwayFromBottom,
        TowardBottom,
    }
}

class TimelineFollowTracker(
    private val pinThresholdPx: Int,
    private val flushTolerancePx: Int,
    private val intentTravelPx: Float,
    private val flingVelocityThresholdPx: Float = TimelineScrollPolicy.FLING_VELOCITY_THRESHOLD_PX,
) {
    var intent: TimelineScrollPolicy.UserScrollIntent = TimelineScrollPolicy.UserScrollIntent.Neutral
        private set
    private var directionalTravelY: Float = 0f

    fun reset() {
        intent = TimelineScrollPolicy.UserScrollIntent.Neutral
        directionalTravelY = 0f
    }

    /**
     * Compose `NestedScrollConnection.onPreScroll` delta convention:
     * `availableY > 0` means finger moved downward -> scrolling UP into history (away from bottom).
     * `availableY < 0` means finger moved upward -> scrolling DOWN toward latest output.
     */
    fun onUserScrollDelta(
        availableY: Float,
        isScrollable: Boolean,
        currentlyPinned: Boolean,
    ): Boolean {
        if (!isScrollable) return true
        if (availableY > 0.05f) {
            directionalTravelY = directionalTravelY.coerceAtLeast(0f) + availableY
            if (directionalTravelY >= intentTravelPx) {
                intent = TimelineScrollPolicy.UserScrollIntent.AwayFromBottom
                return false
            }
        } else if (availableY < -0.05f) {
            directionalTravelY = directionalTravelY.coerceAtMost(0f) + availableY
            if (directionalTravelY <= -intentTravelPx) {
                intent = TimelineScrollPolicy.UserScrollIntent.TowardBottom
            }
        }
        return currentlyPinned
    }

    fun onUserFlingVelocity(
        velocityY: Float,
        isScrollable: Boolean,
        currentlyPinned: Boolean,
    ): Boolean {
        if (!isScrollable) return true
        if (velocityY > flingVelocityThresholdPx) {
            intent = TimelineScrollPolicy.UserScrollIntent.AwayFromBottom
            directionalTravelY = intentTravelPx
            return false
        }
        if (velocityY < -flingVelocityThresholdPx) {
            intent = TimelineScrollPolicy.UserScrollIntent.TowardBottom
            directionalTravelY = -intentTravelPx
        }
        return currentlyPinned
    }

    fun onScrollPositionUpdated(
        isScrollable: Boolean,
        isLastItemVisible: Boolean,
        distanceFromBottomPx: Int,
        isUserDragging: Boolean,
        isScrollInProgress: Boolean,
        currentlyPinned: Boolean,
    ): Boolean {
        if (!isScrollable) {
            return true
        }
        val userMoving = isUserDragging || isScrollInProgress
        if (!isLastItemVisible) {
            // While idle, new messages or tall streaming chunks may temporarily push the bottom item
            // past the viewport before follow-scroll runs; preserve pin state until user moves.
            return if (userMoving) false else currentlyPinned
        }
        if (intent == TimelineScrollPolicy.UserScrollIntent.AwayFromBottom) {
            return !userMoving && distanceFromBottomPx <= flushTolerancePx
        }
        if (distanceFromBottomPx <= flushTolerancePx) {
            return true
        }
        if (distanceFromBottomPx <= pinThresholdPx) {
            return if (intent == TimelineScrollPolicy.UserScrollIntent.TowardBottom) true else currentlyPinned
        }
        // Outside bottom threshold: only unpin if the scroll came from user motion, not content growth.
        return if (userMoving) false else currentlyPinned
    }
}

internal data class TimelineScrollSnapshot(
    val totalItems: Int,
    val isScrollable: Boolean,
    val canScrollForward: Boolean,
    val isLastItemVisible: Boolean,
    val distanceFromBottomPx: Int,
    val isUserDragging: Boolean,
    val isScrollInProgress: Boolean,
    val pinned: Boolean,
)

/**
 * Android counterpart to iOS `TimelineScrollAnchor`:
 * - Immediately unpins when the user drags/flings upward (including slow 120Hz drags)
 * - Keeps upright `LazyColumn` scroll position untouched during streaming height growth when unpinned
 * - Pauses auto-follow while the user's finger holds the list
 * - Automatically tracks live layout height growth (text, steps, diffs, cards, IME) when pinned,
 *   with zero debounce starvation
 * - Shows a restrained monochrome floating "scroll to bottom" capsule when scrolled away
 */
@Stable
class TimelineScrollAnchorState(
    val listState: LazyListState,
    pinThresholdPx: Int = 60,
    flushTolerancePx: Int = 6,
    intentTravelPx: Float = 12f,
) {
    private val tracker = TimelineFollowTracker(
        pinThresholdPx = pinThresholdPx,
        flushTolerancePx = flushTolerancePx,
        intentTravelPx = intentTravelPx,
    )
    private var isProgrammaticScrolling = false

    var isPinnedToBottom by mutableStateOf(true)
        private set

    val showJumpButton: Boolean
        get() = !isPinnedToBottom

    val nestedScrollConnection = object : NestedScrollConnection {
        override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
            if (source == NestedScrollSource.UserInput) {
                val scrollable = listState.canScrollForward || listState.canScrollBackward
                isPinnedToBottom = tracker.onUserScrollDelta(
                    availableY = available.y,
                    isScrollable = scrollable,
                    currentlyPinned = isPinnedToBottom,
                )
            }
            return Offset.Zero
        }

        override suspend fun onPreFling(available: Velocity): Velocity {
            val scrollable = listState.canScrollForward || listState.canScrollBackward
            isPinnedToBottom = tracker.onUserFlingVelocity(
                velocityY = available.y,
                isScrollable = scrollable,
                currentlyPinned = isPinnedToBottom,
            )
            return Velocity.Zero
        }
    }

    internal suspend fun applySnapshot(snapshot: TimelineScrollSnapshot) {
        if (isProgrammaticScrolling) return

        val nextPinned = tracker.onScrollPositionUpdated(
            isScrollable = snapshot.isScrollable,
            isLastItemVisible = snapshot.isLastItemVisible,
            distanceFromBottomPx = snapshot.distanceFromBottomPx,
            isUserDragging = snapshot.isUserDragging,
            isScrollInProgress = snapshot.isScrollInProgress,
            currentlyPinned = isPinnedToBottom,
        )
        if (isPinnedToBottom != nextPinned) {
            isPinnedToBottom = nextPinned
        }
        if (!snapshot.isUserDragging && !snapshot.isScrollInProgress) {
            tracker.reset()
        }

        if (isPinnedToBottom
            && !snapshot.isUserDragging
            && !snapshot.isScrollInProgress
            && snapshot.totalItems > 0
            && snapshot.canScrollForward
            && snapshot.distanceFromBottomPx > 1
        ) {
            followToBottomNow(snapshot)
        }
    }

    suspend fun scrollToBottom(animated: Boolean = true) {
        tracker.reset()
        isPinnedToBottom = true
        val count = listState.layoutInfo.totalItemsCount
        if (count <= 0) return
        val target = count - 1
        isProgrammaticScrolling = true
        try {
            if (animated) {
                listState.animateScrollToItem(target, scrollOffset = Int.MAX_VALUE / 4)
            } else {
                listState.scrollToItem(target, scrollOffset = Int.MAX_VALUE / 4)
            }
        } catch (_: CancellationException) {
            // Survive Compose MutationInterruptedException when the user grabs the list mid-scroll,
            // while still propagating real composition/scope cancellation.
            currentCoroutineContext().ensureActive()
        } finally {
            isProgrammaticScrolling = false
        }
    }

    private suspend fun followToBottomNow(snapshot: TimelineScrollSnapshot) {
        isProgrammaticScrolling = true
        try {
            if (snapshot.isLastItemVisible && snapshot.distanceFromBottomPx < Int.MAX_VALUE) {
                listState.scrollBy(snapshot.distanceFromBottomPx.toFloat())
            } else {
                listState.scrollToItem(snapshot.totalItems - 1, scrollOffset = Int.MAX_VALUE / 4)
            }
        } catch (_: CancellationException) {
            currentCoroutineContext().ensureActive()
        } finally {
            isProgrammaticScrolling = false
        }
    }
}

@Composable
fun rememberTimelineScrollAnchorState(listState: LazyListState): TimelineScrollAnchorState {
    val density = LocalDensity.current
    val pinThresholdPx = with(density) { TimelineScrollPolicy.BOTTOM_PIN_THRESHOLD_DP.dp.toPx().roundToInt().coerceAtLeast(1) }
    val flushTolerancePx = with(density) { TimelineScrollPolicy.FLUSH_BOTTOM_TOLERANCE_DP.dp.toPx().roundToInt().coerceAtLeast(1) }
    val intentTravelPx = with(density) { TimelineScrollPolicy.DIRECTIONAL_INTENT_TRAVEL_DP.dp.toPx().coerceAtLeast(1f) }
    return remember(listState, pinThresholdPx, flushTolerancePx, intentTravelPx) {
        TimelineScrollAnchorState(
            listState = listState,
            pinThresholdPx = pinThresholdPx,
            flushTolerancePx = flushTolerancePx,
            intentTravelPx = intentTravelPx,
        )
    }
}

@Composable
fun ObserveTimelineScrollAnchor(anchor: TimelineScrollAnchorState) {
    val listState = anchor.listState
    val isDraggedState = listState.interactionSource.collectIsDraggedAsState()

    LaunchedEffect(anchor) {
        snapshotFlow {
            val info = listState.layoutInfo
            val total = info.totalItemsCount
            val lastVisible = info.visibleItemsInfo.lastOrNull()
            val canForward = listState.canScrollForward
            val canBackward = listState.canScrollBackward
            val viewportContentEnd = info.viewportEndOffset - info.afterContentPadding
            val isLastVisible = total > 0 && lastVisible != null && lastVisible.index >= total - 1
            val distPx = when {
                total == 0 || !canForward -> 0
                !isLastVisible -> Int.MAX_VALUE
                else -> ((lastVisible!!.offset + lastVisible.size) - viewportContentEnd).coerceAtLeast(0)
            }
            TimelineScrollSnapshot(
                totalItems = total,
                isScrollable = canForward || canBackward,
                canScrollForward = canForward,
                isLastItemVisible = isLastVisible,
                distanceFromBottomPx = distPx,
                isUserDragging = isDraggedState.value,
                isScrollInProgress = listState.isScrollInProgress,
                pinned = anchor.isPinnedToBottom,
            )
        }
            .distinctUntilChanged()
            .collect { snap ->
                anchor.applySnapshot(snap)
            }
    }
}

@Composable
fun ScrollToBottomPill(
    visible: Boolean,
    isStreaming: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    AnimatedVisibility(
        visible = visible,
        enter = fadeIn() + scaleIn(initialScale = 0.85f),
        exit = fadeOut() + scaleOut(targetScale = 0.85f),
        modifier = modifier,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
            modifier = Modifier
                .clip(RoundedCornerShape(20.dp))
                .background(colors.surface)
                .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(20.dp))
                .iosPressClickable { onClick() }
                .padding(horizontal = 11.dp, vertical = 7.dp),
        ) {
            if (isStreaming) {
                Box(
                    modifier = Modifier
                        .size(7.dp)
                        .clip(CircleShape)
                        .background(colors.runningEmerald),
                )
            }
            Icon(
                imageVector = Icons.Outlined.KeyboardArrowDown,
                contentDescription = L("回到底部", "Scroll to bottom"),
                tint = colors.inkPrimary,
                modifier = Modifier.size(18.dp),
            )
        }
    }
}
