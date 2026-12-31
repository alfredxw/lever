package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowLeft
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowRight
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.History
import androidx.compose.material.icons.outlined.KeyboardArrowDown
import androidx.compose.material.icons.outlined.KeyboardArrowUp
import androidx.compose.material.icons.outlined.Layers
import androidx.compose.material.icons.outlined.Lock
import androidx.compose.material.icons.outlined.NorthEast
import androidx.compose.material.icons.outlined.Refresh
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.WifiOff
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.ChatRoute
import app.lever.mobile.model.ChatViewScope
import app.lever.mobile.model.MainTab
import app.lever.mobile.model.MasterAttentionBadgeTone
import app.lever.mobile.model.MasterAttentionDomain
import app.lever.mobile.model.MasterAttentionFilter
import app.lever.mobile.model.MasterAttentionItem
import app.lever.mobile.model.MasterAttentionKind
import app.lever.mobile.model.MasterAttentionSnapshot
import app.lever.mobile.model.MasterDateFormat
import app.lever.mobile.model.MasterResolvedReceipt
import app.lever.mobile.model.MasterSnoozedItem
import app.lever.mobile.model.MessageQuote
import app.lever.mobile.model.WorkAttentionReason
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

enum class MasterFloatingDeckMode {
    FOCUSED,
    EXPANDED,
    MINIMIZED,
}

/**
 * Scheme M1 Floating Decision Stack docked above Master Chat's ComposerBar:
 * - Focused card stack with exposed peeking next-card top strip (tap to expand flat in place)
 * - In-place flattened expansion with domain filter pills (no second tap to expand cards)
 * - IME/keyboard-aware auto-collapse to a single-line floating pill above the keyboard
 * - Optimistic zero-jitter dismissal across Blockers, Automations, and Works
 */
@Composable
fun MasterFloatingDecisionDeck(
    store: LeverStore,
    state: LeverUiState,
    snapshot: MasterAttentionSnapshot,
    isImeVisible: Boolean,
    showDeviceBadge: Boolean,
    deckMode: MasterFloatingDeckMode,
    onDeckModeChange: (MasterFloatingDeckMode) -> Unit,
    onAskMaster: (MessageQuote) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val keyboardController = LocalSoftwareKeyboardController.current

    var filter by remember { mutableStateOf(MasterAttentionFilter.ALL) }
    var activeIndex by remember { mutableIntStateOf(0) }
    val submittingIds = remember { mutableStateMapOf<String, Boolean>() }
    val errorById = remember { mutableStateMapOf<String, String>() }
    var armedDangerKey by remember { mutableStateOf<String?>(null) }
    var selectedIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var expandedRowId by remember { mutableStateOf<String?>(null) }
    var undoBanner by remember { mutableStateOf<Pair<String, () -> Unit>?>(null) }
    var undoJob by remember { mutableStateOf<kotlinx.coroutines.Job?>(null) }

    if (snapshot.pending.isEmpty() && undoBanner == null) return

    val filteredItems = remember(snapshot.pending, filter) {
        val list = snapshot.filtered(filter)
        if (list.isEmpty() && filter != MasterAttentionFilter.ALL) snapshot.pending else list
    }
    val filteredBlockers = remember(filteredItems) { filteredItems.filter { it.isBlocker } }
    val filteredAsyncItems = remember(filteredItems) { filteredItems.filter { !it.isBlocker } }
    val filteredCleanableAsync = remember(filteredAsyncItems) { filteredAsyncItems.filter { it.isBatchCleanable } }
    val filteredReportOrFailed = remember(filteredCleanableAsync) { filteredCleanableAsync.filter { it.isReportOrFailedAutomation } }
    val selectedAsyncItems = remember(filteredCleanableAsync, selectedIds) {
        filteredCleanableAsync.filter { it.id in selectedIds }
    }
    val selectedHasTriageWork = remember(selectedAsyncItems) {
        selectedAsyncItems.any { item ->
            val wk = item.kind as? MasterAttentionKind.WorkTaskItem
            wk?.reason == WorkAttentionReason.TRIAGE
        }
    }
    val allVisibleAsyncSelected =
        filteredCleanableAsync.isNotEmpty() && selectedAsyncItems.size == filteredCleanableAsync.size
    val safeIndex = if (filteredItems.isEmpty()) 0 else activeIndex.coerceIn(0, filteredItems.lastIndex)
    val activeItem = filteredItems.getOrNull(safeIndex)
    val nextItem = if (filteredItems.size > 1) filteredItems[(safeIndex + 1) % filteredItems.size] else null

    LaunchedEffect(snapshot.pending.map { it.id }, filter) {
        val activeSet = snapshot.pending.map { it.id }.toSet()
        selectedIds = selectedIds.intersect(activeSet)
        if (expandedRowId != null && expandedRowId !in activeSet) expandedRowId = null
        if (snapshot.pending.isEmpty()) {
            filter = MasterAttentionFilter.ALL
            activeIndex = 0
            if (deckMode == MasterFloatingDeckMode.EXPANDED) {
                onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
            }
        } else {
            if (snapshot.filtered(filter).isEmpty()) filter = MasterAttentionFilter.ALL
            if (activeIndex >= filteredItems.size) activeIndex = (filteredItems.size - 1).coerceAtLeast(0)
        }
    }

    fun showUndo(label: String, onUndo: () -> Unit) {
        undoJob?.cancel()
        undoBanner = label to onUndo
        undoJob = scope.launch {
            delay(8000)
            undoBanner = null
        }
    }

    fun batchClear(targets: List<MasterAttentionItem>, acceptTriage: Boolean) {
        val actionable = targets.filter { it.isBatchCleanable }
        if (actionable.isEmpty()) return
        LeverHaptics.light(view)

        val autoByDevice = LinkedHashMap<String, MutableList<String>>()
        val triageByDevice = LinkedHashMap<String, MutableList<String>>()
        val doneByDevice = LinkedHashMap<String, MutableList<String>>()
        val otherByDevice = LinkedHashMap<String, MutableList<String>>()
        val ids = actionable.map { it.id }

        for (item in actionable) {
            store.markMasterOptimisticDismissed(item.id)
            when (val kind = item.kind) {
                is MasterAttentionKind.AutomationRunItem -> {
                    autoByDevice.getOrPut(kind.deviceId) { mutableListOf() }.add(kind.run.id)
                }
                is MasterAttentionKind.WorkTaskItem -> {
                    when (kind.reason) {
                        WorkAttentionReason.TRIAGE ->
                            triageByDevice.getOrPut(kind.task.deviceId) { mutableListOf() }.add(kind.task.taskId)
                        WorkAttentionReason.REVIEW ->
                            doneByDevice.getOrPut(kind.task.deviceId) { mutableListOf() }.add(kind.task.taskId)
                        else ->
                            otherByDevice.getOrPut(kind.task.deviceId) { mutableListOf() }.add(kind.task.taskId)
                    }
                }
                else -> Unit
            }
        }
        selectedIds = selectedIds - ids.toSet()

        val receipt = if (acceptTriage) L("已批量纳入待办", "Batch accepted") else L("已批量标为已处理", "Batch handled")
        for ((deviceId, runIds) in autoByDevice) {
            store.worksStore.batchUpdateAutomationRuns(
                deviceId = deviceId,
                runIds = runIds,
                done = true,
                acceptLinkedIssues = acceptTriage,
                dismissLinkedIssues = !acceptTriage,
                silent = true,
            )
        }
        for ((deviceId, issueIds) in triageByDevice) {
            store.worksStore.batchUpdateIssues(deviceId, issueIds, if (acceptTriage) "accept" else "archive", silent = true)
        }
        for ((deviceId, issueIds) in doneByDevice) {
            store.worksStore.batchUpdateIssues(deviceId, issueIds, if (acceptTriage) "accept" else "done", silent = true)
        }
        for ((deviceId, issueIds) in otherByDevice) {
            store.worksStore.batchUpdateIssues(deviceId, issueIds, if (acceptTriage) "accept" else "archive", silent = true)
        }
        for (item in actionable) {
            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, receipt)
        }

        scope.launch {
            delay(4500)
            for (id in ids) store.clearMasterOptimisticDismissed(id)
        }

        val count = actionable.size
        val toastText = if (acceptTriage) {
            L("已批量纳入 $count 项到待办", "Accepted $count items")
        } else {
            L("已批量处理 $count 项", "Cleared $count items")
        }
        showUndo(toastText) {
            for (id in ids) store.clearMasterOptimisticDismissed(id)
            for ((deviceId, runIds) in autoByDevice) {
                store.worksStore.batchUpdateAutomationRuns(deviceId, runIds, done = false, silent = true)
            }
            for ((deviceId, issueIds) in triageByDevice) {
                store.worksStore.batchUpdateIssues(deviceId, issueIds, if (acceptTriage) "unaccept" else "reopen", silent = true)
            }
            for ((deviceId, issueIds) in doneByDevice) {
                store.worksStore.batchUpdateIssues(deviceId, issueIds, "todo", silent = true)
            }
            for ((deviceId, issueIds) in otherByDevice) {
                store.worksStore.batchUpdateIssues(deviceId, issueIds, if (acceptTriage) "unaccept" else "reopen", silent = true)
            }
            store.showBanner(L("已撤销，恢复 $count 项", "Restored $count items"))
        }
    }

    fun batchSnooze(targets: List<MasterAttentionItem>) {
        val actionable = targets.filter { it.isBatchCleanable }
        if (actionable.isEmpty()) return
        LeverHaptics.light(view)

        val untilMs = MasterDateFormat.tomorrowMorningMs()
        val autoByDevice = LinkedHashMap<String, MutableList<String>>()
        val worksByDevice = LinkedHashMap<String, MutableList<String>>()
        val ids = actionable.map { it.id }

        for (item in actionable) {
            when (val kind = item.kind) {
                is MasterAttentionKind.AutomationRunItem -> {
                    autoByDevice.getOrPut(kind.deviceId) { mutableListOf() }.add(kind.run.id)
                }
                is MasterAttentionKind.WorkTaskItem -> {
                    store.markMasterOptimisticDismissed(item.id)
                    worksByDevice.getOrPut(kind.task.deviceId) { mutableListOf() }.add(kind.task.taskId)
                }
                else -> Unit
            }
        }
        selectedIds = selectedIds - ids.toSet()

        for ((deviceId, runIds) in autoByDevice) {
            store.worksStore.batchSnoozeAutomationRuns(deviceId, runIds, untilMs, silent = true)
        }
        for ((deviceId, issueIds) in worksByDevice) {
            store.worksStore.batchUpdateIssues(deviceId, issueIds, "snooze", snoozedUntil = untilMs, silent = true)
        }
        scope.launch {
            delay(4500)
            for (id in ids) store.clearMasterOptimisticDismissed(id)
        }

        val count = actionable.size
        showUndo(L("已将 $count 项延后至明早 09:00", "Snoozed $count items until tomorrow 09:00")) {
            for (id in ids) store.clearMasterOptimisticDismissed(id)
            for ((deviceId, runIds) in autoByDevice) {
                store.worksStore.batchSnoozeAutomationRuns(deviceId, runIds, 0L, silent = true)
            }
            for ((deviceId, issueIds) in worksByDevice) {
                store.worksStore.batchUpdateIssues(deviceId, issueIds, "unsnooze", silent = true)
            }
            store.showBanner(L("已撤销延后，恢复 $count 项", "Restored $count items"))
        }
    }

    val effectiveMode = if (isImeVisible) MasterFloatingDeckMode.MINIMIZED else deckMode

    fun openOrigin(item: MasterAttentionItem) {
        onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
        when (val kind = item.kind) {
            is MasterAttentionKind.Request -> {
                val req = kind.item
                if (req.agentId.isNotEmpty() && req.chatId.isNotEmpty()) {
                    store.openChat(
                        ChatRoute(
                            deviceId = req.deviceId,
                            agentId = req.agentId,
                            chatId = req.chatId,
                            isPrivate = req.isPrivate,
                            initialTopicId = if (req.isTopicSession && req.sessionId.isNotEmpty()) req.sessionId else null,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                }
            }
            is MasterAttentionKind.Script -> Unit
            is MasterAttentionKind.AutomationRunItem -> {
                val exec = kind.run.execution
                if (exec != null && exec.chatId.isNotEmpty()) {
                    store.openChat(
                        ChatRoute(
                            deviceId = kind.deviceId,
                            agentId = exec.agentId,
                            chatId = exec.chatId,
                            initialTopicId = if (exec.topic == true && exec.sessionId.isNotEmpty()) exec.sessionId else null,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                } else {
                    store.closeChat()
                    store.selectTab(MainTab.AUTOMATIONS)
                }
            }
            is MasterAttentionKind.WorkTaskItem -> {
                val exec = kind.task.execution
                if (exec != null && exec.chatId.isNotEmpty()) {
                    store.openChat(
                        ChatRoute(
                            deviceId = kind.task.deviceId,
                            agentId = exec.agentId,
                            chatId = exec.chatId,
                            initialTopicId = if (exec.topic == true && exec.sessionId.isNotEmpty()) exec.sessionId else null,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                } else {
                    store.closeChat()
                    store.selectTab(MainTab.WORKS)
                }
            }
        }
    }

    fun quickDismissRow(item: MasterAttentionItem) {
        if (!item.canQuickActRow) return
        LeverHaptics.light(view)
        val label = L("已忽略", "Dismissed")
        selectedIds = selectedIds - item.id
        when (val kind = item.kind) {
            is MasterAttentionKind.AutomationRunItem -> {
                val hasLinked = !kind.run.workItemIds.isNullOrEmpty()
                store.markMasterOptimisticDismissed(item.id)
                store.worksStore.batchUpdateAutomationRuns(
                    deviceId = kind.deviceId,
                    runIds = listOf(kind.run.id),
                    done = true,
                    acceptLinkedIssues = false,
                    dismissLinkedIssues = hasLinked,
                    silent = true,
                )
                store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                scope.launch {
                    delay(4500)
                    store.clearMasterOptimisticDismissed(item.id)
                }
                showUndo(L("已忽略此项", "Dismissed item")) {
                    store.clearMasterOptimisticDismissed(item.id)
                    store.worksStore.batchUpdateAutomationRuns(
                        deviceId = kind.deviceId,
                        runIds = listOf(kind.run.id),
                        done = false,
                        silent = true,
                    )
                    store.showBanner(L("已撤销，恢复此项", "Restored item"))
                }
            }
            is MasterAttentionKind.WorkTaskItem -> {
                val task = kind.task
                val isTriage = kind.reason == WorkAttentionReason.TRIAGE
                store.markMasterOptimisticDismissed(item.id)
                store.worksStore.batchUpdateIssues(
                    task.deviceId,
                    listOf(task.taskId),
                    if (isTriage) "archive" else "done",
                    silent = true,
                )
                store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                scope.launch {
                    delay(4500)
                    store.clearMasterOptimisticDismissed(item.id)
                }
                showUndo(L("已忽略此项", "Dismissed item")) {
                    store.clearMasterOptimisticDismissed(item.id)
                    store.worksStore.batchUpdateIssues(
                        task.deviceId,
                        listOf(task.taskId),
                        if (isTriage) "unarchive" else "todo",
                        silent = true,
                    )
                    store.showBanner(L("已撤销，恢复此项", "Restored item"))
                }
            }
            else -> Unit
        }
    }

    fun quickHandleRow(item: MasterAttentionItem) {
        LeverHaptics.light(view)
        when (val kind = item.kind) {
            is MasterAttentionKind.AutomationRunItem -> {
                val label = L("已标为已处理", "Marked handled")
                store.markMasterOptimisticDismissed(item.id)
                store.worksStore.markAutomationRunDone(kind.deviceId, kind.run.id, done = true)
                store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                scope.launch {
                    delay(4000)
                    store.clearMasterOptimisticDismissed(item.id)
                }
            }
            is MasterAttentionKind.WorkTaskItem -> {
                val task = kind.task
                when (kind.reason) {
                    WorkAttentionReason.TRIAGE -> {
                        val label = L("已纳入待办", "Accepted")
                        store.markMasterOptimisticDismissed(item.id)
                        store.worksStore.updateIssue(task.deviceId, task.taskId, action = "accept", successBanner = label)
                        store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                    }
                    WorkAttentionReason.REVIEW -> {
                        val label = L("已完成", "Completed")
                        store.markMasterOptimisticDismissed(item.id)
                        store.worksStore.toggleTaskDone(task)
                        store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                        store.showBanner(label)
                    }
                    else -> openOrigin(item)
                }
            }
            else -> Unit
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (snapshot.pending.isNotEmpty()) {
            AnimatedContent(
                targetState = effectiveMode,
                transitionSpec = {
                    (fadeIn(tween(170)) + slideInVertically(
                        animationSpec = spring(dampingRatio = 0.86f, stiffness = Spring.StiffnessMediumLow),
                    ) { it / 6 }) togetherWith (fadeOut(tween(130)) + slideOutVertically(tween(140)) { it / 8 })
                },
                modifier = Modifier
                    .fillMaxWidth()
                    .animateContentSize(spring(dampingRatio = 0.86f, stiffness = Spring.StiffnessMediumLow)),
                label = "master-floating-deck",
            ) { mode ->
        when (mode) {
            MasterFloatingDeckMode.MINIMIZED -> {
                Box(
                    modifier = Modifier.fillMaxWidth(),
                    contentAlignment = Alignment.Center,
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(7.dp),
                        modifier = Modifier
                            .shadow(
                                elevation = if (colors.isDark) 8.dp else 6.dp,
                                shape = RoundedCornerShape(999.dp),
                                ambientColor = Color.Black.copy(alpha = 0.16f),
                                spotColor = Color.Black.copy(alpha = 0.16f),
                            )
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surface)
                            .border(
                                width = 0.75.dp,
                                color = if (snapshot.hasBlockers) colors.approvalAmber.copy(alpha = 0.42f) else colors.hairlineStrong,
                                shape = RoundedCornerShape(999.dp),
                            )
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                if (isImeVisible) keyboardController?.hide()
                                onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
                            }
                            .padding(horizontal = 13.dp, vertical = 8.dp),
                    ) {
                        if (snapshot.hasBlockers) {
                            Box(
                                modifier = Modifier
                                    .size(6.5.dp)
                                    .clip(CircleShape)
                                    .background(colors.approvalAmber),
                            )
                        }
                        Text(
                            text = L("待处理 ${snapshot.totalCount}", "Pending ${snapshot.totalCount}"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = if (snapshot.hasBlockers) colors.approvalAmber else colors.inkPrimary,
                            style = TabularNumberStyle,
                        )
                        Text("·", color = colors.inkTertiary, fontSize = 12.sp)
                        Text(
                            text = activeItem?.title ?: L("查看待处理事项", "Review pending items"),
                            fontSize = 12.sp,
                            color = colors.inkSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        Icon(
                            Icons.Outlined.KeyboardArrowUp,
                            contentDescription = L("展开叠卡", "Restore deck"),
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(16.dp),
                        )
                    }
                }
            }

            MasterFloatingDeckMode.FOCUSED -> {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    // Floating control rail
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        val statusLabel = when {
                            snapshot.hasBlockers && snapshot.totalCount > snapshot.blockerCount ->
                                L("阻塞 ${snapshot.blockerCount} · 共 ${snapshot.totalCount} 项", "${snapshot.blockerCount} blocked · ${snapshot.totalCount} total")
                            snapshot.hasBlockers ->
                                L("阻塞 ${snapshot.blockerCount}", "${snapshot.blockerCount} blocked")
                            else ->
                                L("待处理 ${snapshot.totalCount}", "Pending ${snapshot.totalCount}")
                        }
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(5.dp),
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.surface)
                                    .border(
                                        0.75.dp,
                                        if (snapshot.hasBlockers) colors.approvalAmber.copy(alpha = 0.42f) else colors.hairlineStrong,
                                        RoundedCornerShape(999.dp),
                                    )
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        onDeckModeChange(MasterFloatingDeckMode.EXPANDED)
                                    }
                                    .padding(horizontal = 10.dp, vertical = 5.dp),
                            ) {
                                if (snapshot.hasBlockers) {
                                    Box(
                                        modifier = Modifier
                                            .size(6.dp)
                                            .clip(CircleShape)
                                            .background(colors.approvalAmber),
                                    )
                                }
                                Text(
                                    text = statusLabel,
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = if (snapshot.hasBlockers) colors.approvalAmber else colors.inkPrimary,
                                    style = TabularNumberStyle,
                                )
                            }

                            if (snapshot.cleanableAsyncCount >= 2) {
                                Text(
                                    text = L("清非阻塞 ${snapshot.cleanableAsyncCount}", "Clear ${snapshot.cleanableAsyncCount}"),
                                    fontSize = 11.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.inkPrimary,
                                    style = TabularNumberStyle,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surface)
                                        .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                        .iosPressClickable {
                                            batchClear(snapshot.cleanableAsyncItems, acceptTriage = false)
                                        }
                                        .padding(horizontal = 9.dp, vertical = 5.dp),
                                )
                            }
                        }

                        Row(
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            if (filteredItems.size > 1) {
                                DeckRailIconPill(
                                    icon = Icons.AutoMirrored.Outlined.KeyboardArrowLeft,
                                    contentDescription = L("上一项", "Previous"),
                                    onClick = {
                                        LeverHaptics.light(view)
                                        activeIndex = (safeIndex - 1 + filteredItems.size) % filteredItems.size
                                    },
                                )
                                Text(
                                    text = "${safeIndex + 1}/${filteredItems.size}",
                                    fontSize = 11.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.inkSecondary,
                                    style = TabularNumberStyle,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surface)
                                        .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                        .padding(horizontal = 8.dp, vertical = 5.dp),
                                )
                                DeckRailIconPill(
                                    icon = Icons.AutoMirrored.Outlined.KeyboardArrowRight,
                                    contentDescription = L("下一项", "Next"),
                                    onClick = {
                                        LeverHaptics.light(view)
                                        activeIndex = (safeIndex + 1) % filteredItems.size
                                    },
                                )
                            }

                            if (snapshot.totalCount > 1) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surface)
                                        .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            onDeckModeChange(MasterFloatingDeckMode.EXPANDED)
                                        }
                                        .padding(horizontal = 9.dp, vertical = 5.dp),
                                ) {
                                    Icon(
                                        Icons.Outlined.Layers,
                                        contentDescription = null,
                                        tint = colors.inkPrimary,
                                        modifier = Modifier.size(13.dp),
                                    )
                                    Text(
                                        text = L("展开", "Expand"),
                                        fontSize = 11.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = colors.inkPrimary,
                                    )
                                }
                            }

                            DeckRailIconPill(
                                icon = Icons.Outlined.KeyboardArrowDown,
                                contentDescription = L("收起叠卡", "Minimize stack"),
                                onClick = {
                                    LeverHaptics.light(view)
                                    onDeckModeChange(MasterFloatingDeckMode.MINIMIZED)
                                },
                            )
                        }
                    }

                    // Stack scene: optional 2nd peek + exposed 1st peek strip + solid front card
                    Box(modifier = Modifier.fillMaxWidth()) {
                        if (filteredItems.size >= 3) {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 16.dp)
                                    .height(40.dp)
                                    .clip(RoundedCornerShape(15.dp))
                                    .background(colors.surfaceElevated)
                                    .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(15.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        onDeckModeChange(MasterFloatingDeckMode.EXPANDED)
                                    },
                            )
                        }

                        if (nextItem != null) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(
                                        start = 8.dp,
                                        end = 8.dp,
                                        top = if (filteredItems.size >= 3) 7.dp else 0.dp,
                                    )
                                    .clip(RoundedCornerShape(15.dp))
                                    .background(colors.surfaceElevated)
                                    .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(15.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        onDeckModeChange(MasterFloatingDeckMode.EXPANDED)
                                    }
                                    .padding(start = 12.dp, end = 12.dp, top = 7.dp, bottom = 18.dp),
                            ) {
                                AgentAvatarView(
                                    name = nextItem.agentName,
                                    avatar = nextItem.agentAvatar,
                                    avatarSpec = nextItem.agentAvatarSpec,
                                    spaceId = state.spaceId,
                                    deviceId = nextItem.deviceId,
                                    imageLoader = store.imagePipeline.imageLoader,
                                    size = 18.dp,
                                )
                                Text(
                                    text = nextItem.title,
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.inkSecondary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                                ) {
                                    Text(
                                        text = if (filteredItems.size > 2) {
                                            L("还有 ${filteredItems.size - 1} 项", "+${filteredItems.size - 1} more")
                                        } else {
                                            L("下一项", "Next")
                                        },
                                        fontSize = 11.sp,
                                        color = colors.inkTertiary,
                                        style = TabularNumberStyle,
                                    )
                                    Icon(
                                        Icons.Outlined.KeyboardArrowUp,
                                        contentDescription = null,
                                        tint = colors.inkTertiary,
                                        modifier = Modifier.size(13.dp),
                                    )
                                }
                            }
                        }

                        if (activeItem != null) {
                            val topOffset = when {
                                filteredItems.size >= 3 -> 38.dp
                                filteredItems.size == 2 -> 31.dp
                                else -> 0.dp
                            }
                            Box(modifier = Modifier.padding(top = topOffset)) {
                                MasterDecisionCard(
                                    item = activeItem,
                                    store = store,
                                    state = state,
                                    showDeviceBadge = showDeviceBadge,
                                    isSubmitting = submittingIds[activeItem.id] == true,
                                    errorText = errorById[activeItem.id],
                                    armedDangerKey = armedDangerKey,
                                    onArmDanger = { armedDangerKey = it },
                                    onSubmitStart = { id ->
                                        submittingIds[id] = true
                                        errorById.remove(id)
                                    },
                                    onSubmitFinish = { id, err ->
                                        submittingIds.remove(id)
                                        if (err != null) errorById[id] = err
                                    },
                                    onAskMaster = {
                                        onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
                                        onAskMaster(
                                            MessageQuote(
                                                role = "assistant",
                                                author = activeItem.quoteAuthor,
                                                text = activeItem.quoteText,
                                            ),
                                        )
                                    },
                                    onOpenOrigin = { openOrigin(activeItem) },
                                    scope = scope,
                                    elevated = true,
                                )
                            }
                        }
                    }
                }
            }

            MasterFloatingDeckMode.EXPANDED -> {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    // Filter chips + Fold button
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surface)
                                .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                .horizontalScroll(rememberScrollState())
                                .padding(3.dp),
                        ) {
                            FilterChipPill(
                                label = "${MasterAttentionFilter.ALL.label} ${snapshot.totalCount}",
                                selected = filter == MasterAttentionFilter.ALL,
                                onClick = {
                                    LeverHaptics.light(view)
                                    filter = MasterAttentionFilter.ALL
                                    activeIndex = 0
                                },
                            )
                            if (snapshot.blockerCount > 0) {
                                FilterChipPill(
                                    label = "${MasterAttentionFilter.BLOCKER.label} ${snapshot.blockerCount}",
                                    selected = filter == MasterAttentionFilter.BLOCKER,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        filter = MasterAttentionFilter.BLOCKER
                                        activeIndex = 0
                                    },
                                )
                            }
                            if (snapshot.automationCount > 0) {
                                FilterChipPill(
                                    label = "${MasterAttentionFilter.AUTOMATION.label} ${snapshot.automationCount}",
                                    selected = filter == MasterAttentionFilter.AUTOMATION,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        filter = MasterAttentionFilter.AUTOMATION
                                        activeIndex = 0
                                    },
                                )
                            }
                            if (snapshot.worksCount > 0) {
                                FilterChipPill(
                                    label = "${MasterAttentionFilter.WORKS.label} ${snapshot.worksCount}",
                                    selected = filter == MasterAttentionFilter.WORKS,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        filter = MasterAttentionFilter.WORKS
                                        activeIndex = 0
                                    },
                                )
                            }
                        }

                        if (filteredCleanableAsync.isNotEmpty()) {
                            Text(
                                text = if (allVisibleAsyncSelected) L("取消", "None") else L("全选", "All"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.surface)
                                    .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        selectedIds = if (allVisibleAsyncSelected) {
                                            emptySet()
                                        } else {
                                            filteredCleanableAsync.map { it.id }.toSet()
                                        }
                                    }
                                    .padding(horizontal = 9.dp, vertical = 7.dp),
                            )
                            Text(
                                text = L("清空 ${filteredCleanableAsync.size}", "Clear ${filteredCleanableAsync.size}"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                style = TabularNumberStyle,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.surface)
                                    .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                    .iosPressClickable {
                                        batchClear(filteredCleanableAsync, acceptTriage = false)
                                    }
                                    .padding(horizontal = 10.dp, vertical = 7.dp),
                            )
                        }

                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surface)
                                .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    selectedIds = emptySet()
                                    expandedRowId = null
                                    onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
                                }
                                .padding(horizontal = 10.dp, vertical = 7.dp),
                        ) {
                            Icon(
                                Icons.Outlined.KeyboardArrowDown,
                                contentDescription = null,
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(15.dp),
                            )
                            Text(
                                text = L("叠回", "Fold"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                            )
                        }
                    }

                    // Scheme A partitioned list: Protected Blockers + Compact Async Triage Rows
                    LazyColumn(
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                        contentPadding = PaddingValues(vertical = 2.dp),
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(max = 430.dp),
                    ) {
                        if (filteredBlockers.isNotEmpty()) {
                            item(key = "sec-blockers") {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 4.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                                    ) {
                                        Box(
                                            modifier = Modifier
                                                .size(6.dp)
                                                .clip(CircleShape)
                                                .background(colors.approvalAmber),
                                        )
                                        Text(
                                            text = L("必须你拍板（${filteredBlockers.size}）", "Needs decision (${filteredBlockers.size})"),
                                            fontSize = 11.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.approvalAmber,
                                            style = TabularNumberStyle,
                                        )
                                    }
                                    Text(
                                        text = L("保护项 · 不参与盲清", "Protected"),
                                        fontSize = 10.5.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                            }
                            items(filteredBlockers, key = { it.id }) { item ->
                                Box(modifier = Modifier.animateItem()) {
                                    MasterDecisionCard(
                                        item = item,
                                        store = store,
                                        state = state,
                                        showDeviceBadge = showDeviceBadge,
                                        isSubmitting = submittingIds[item.id] == true,
                                        errorText = errorById[item.id],
                                        armedDangerKey = armedDangerKey,
                                        onArmDanger = { armedDangerKey = it },
                                        onSubmitStart = { id ->
                                            submittingIds[id] = true
                                            errorById.remove(id)
                                        },
                                        onSubmitFinish = { id, err ->
                                            submittingIds.remove(id)
                                            if (err != null) errorById[id] = err
                                        },
                                        onAskMaster = {
                                            onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
                                            onAskMaster(
                                                MessageQuote(
                                                    role = "assistant",
                                                    author = item.quoteAuthor,
                                                    text = item.quoteText,
                                                ),
                                            )
                                        },
                                        onOpenOrigin = { openOrigin(item) },
                                        scope = scope,
                                        elevated = false,
                                    )
                                }
                            }
                        }

                        if (filteredAsyncItems.isNotEmpty()) {
                            item(key = "sec-async") {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 4.dp, vertical = 2.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Text(
                                        text = L("异步确认与汇报（${filteredAsyncItems.size}）", "Async updates (${filteredAsyncItems.size})"),
                                        fontSize = 11.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkSecondary,
                                        style = TabularNumberStyle,
                                    )
                                    if (filteredReportOrFailed.isNotEmpty() && filteredReportOrFailed.size < filteredCleanableAsync.size) {
                                        Text(
                                            text = L("仅清汇报/异常 (${filteredReportOrFailed.size})", "Clear reports (${filteredReportOrFailed.size})"),
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = colors.inkSecondary,
                                            style = TabularNumberStyle,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(999.dp))
                                                .iosPressClickable {
                                                    batchClear(filteredReportOrFailed, acceptTriage = false)
                                                }
                                                .padding(horizontal = 6.dp, vertical = 2.dp),
                                        )
                                    }
                                }
                            }
                            items(filteredAsyncItems, key = { it.id }) { item ->
                                val isSelected = item.id in selectedIds
                                val isExpanded = expandedRowId == item.id
                                val canSelect = item.isBatchCleanable
                                Box(modifier = Modifier.animateItem()) {
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(14.dp))
                                            .background(colors.surface)
                                            .border(
                                                width = if (isSelected) 1.dp else 0.75.dp,
                                                color = if (isSelected) colors.inkPrimary.copy(alpha = 0.45f) else colors.hairlineStrong,
                                                shape = RoundedCornerShape(14.dp),
                                            ),
                                    ) {
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .iosPressClickable {
                                                    LeverHaptics.light(view)
                                                    expandedRowId = if (isExpanded) null else item.id
                                                }
                                                .padding(horizontal = 10.dp, vertical = 9.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                                        ) {
                                            Box(
                                                contentAlignment = Alignment.Center,
                                                modifier = Modifier
                                                    .size(18.dp)
                                                    .clip(RoundedCornerShape(5.dp))
                                                    .background(if (isSelected) colors.userBubbleBg else Color.Transparent)
                                                    .border(
                                                        width = 1.25.dp,
                                                        color = if (isSelected) colors.userBubbleBg else colors.hairlineStrong,
                                                        shape = RoundedCornerShape(5.dp),
                                                    )
                                                    .then(
                                                        if (canSelect) {
                                                            Modifier.iosPressClickable {
                                                                LeverHaptics.light(view)
                                                                selectedIds = if (isSelected) selectedIds - item.id else selectedIds + item.id
                                                            }
                                                        } else {
                                                            Modifier
                                                        },
                                                    ),
                                            ) {
                                                if (isSelected) {
                                                    Icon(
                                                        Icons.Outlined.Check,
                                                        contentDescription = null,
                                                        tint = colors.userBubbleInk,
                                                        modifier = Modifier.size(12.dp),
                                                    )
                                                }
                                            }

                                            AgentAvatarView(
                                                name = item.agentName,
                                                avatar = item.agentAvatar,
                                                avatarSpec = item.agentAvatarSpec,
                                                spaceId = state.spaceId,
                                                deviceId = item.deviceId,
                                                imageLoader = store.imagePipeline.imageLoader,
                                                size = 19.dp,
                                            )

                                            Column(
                                                modifier = Modifier.weight(1f),
                                                verticalArrangement = Arrangement.spacedBy(2.dp),
                                            ) {
                                                Row(
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                                                ) {
                                                    DeckBadgePill(text = item.badge, tone = item.badgeTone, showDot = false)
                                                    Text(
                                                        text = item.title,
                                                        fontSize = 12.5.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.inkPrimary,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis,
                                                        modifier = Modifier.weight(1f),
                                                    )
                                                }
                                                Text(
                                                    text = if (item.timeText.isNotEmpty()) "${item.agentName} · ${item.timeText}" else item.agentName,
                                                    fontSize = 11.sp,
                                                    color = colors.inkTertiary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    style = TabularNumberStyle,
                                                )
                                            }

                                            if (item.canQuickActRow) {
                                                if (item.isPendingDecisionAutomation || item.isFailedAutomation) {
                                                    Text(
                                                        text = L("忽略", "Dismiss"),
                                                        fontSize = 11.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.inkPrimary,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(999.dp))
                                                            .background(colors.surfaceInset)
                                                            .iosPressClickable { quickDismissRow(item) }
                                                            .padding(horizontal = 9.dp, vertical = 4.dp),
                                                    )
                                                } else {
                                                    val quickLabel = when (val k = item.kind) {
                                                        is MasterAttentionKind.AutomationRunItem -> {
                                                            val eff = k.run.latestStatus ?: k.run.status
                                                            if (eff == "failed") L("忽略", "Dismiss") else L("已阅", "Done")
                                                        }
                                                        is MasterAttentionKind.WorkTaskItem -> when (k.reason) {
                                                            WorkAttentionReason.TRIAGE -> L("纳入", "Accept")
                                                            WorkAttentionReason.REVIEW -> L("完成", "Done")
                                                            else -> L("打开", "Open")
                                                        }
                                                        else -> L("处理", "Act")
                                                    }
                                                    Text(
                                                        text = quickLabel,
                                                        fontSize = 11.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.inkPrimary,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(999.dp))
                                                            .background(colors.surfaceInset)
                                                            .iosPressClickable { quickHandleRow(item) }
                                                            .padding(horizontal = 9.dp, vertical = 4.dp),
                                                    )
                                                    val showSeparateDismiss = when (val k = item.kind) {
                                                        is MasterAttentionKind.WorkTaskItem -> true
                                                        is MasterAttentionKind.AutomationRunItem -> !k.run.workItemIds.isNullOrEmpty()
                                                        else -> false
                                                    }
                                                    if (showSeparateDismiss) {
                                                        Box(
                                                            contentAlignment = Alignment.Center,
                                                            modifier = Modifier
                                                                .size(24.dp)
                                                                .clip(CircleShape)
                                                                .background(colors.surfaceInset.copy(alpha = 0.75f))
                                                                .iosPressClickable { quickDismissRow(item) },
                                                        ) {
                                                            Icon(
                                                                imageVector = Icons.Outlined.Close,
                                                                contentDescription = L("忽略", "Dismiss"),
                                                                tint = colors.inkSecondary,
                                                                modifier = Modifier.size(13.dp),
                                                            )
                                                        }
                                                    }
                                                }
                                            }

                                            Icon(
                                                imageVector = if (isExpanded) Icons.Outlined.KeyboardArrowDown else Icons.AutoMirrored.Outlined.KeyboardArrowRight,
                                                contentDescription = null,
                                                tint = colors.inkTertiary,
                                                modifier = Modifier.size(16.dp),
                                            )
                                        }

                                        if (isExpanded) {
                                            Box(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .height(0.75.dp)
                                                    .background(colors.hairline),
                                            )
                                            Box(modifier = Modifier.padding(6.dp)) {
                                                MasterDecisionCard(
                                                    item = item,
                                                    store = store,
                                                    state = state,
                                                    showDeviceBadge = showDeviceBadge,
                                                    isSubmitting = submittingIds[item.id] == true,
                                                    errorText = errorById[item.id],
                                                    armedDangerKey = armedDangerKey,
                                                    onArmDanger = { armedDangerKey = it },
                                                    onSubmitStart = { id ->
                                                        submittingIds[id] = true
                                                        errorById.remove(id)
                                                    },
                                                    onSubmitFinish = { id, err ->
                                                        submittingIds.remove(id)
                                                        if (err != null) errorById[id] = err
                                                    },
                                                    onAskMaster = {
                                                        onDeckModeChange(MasterFloatingDeckMode.FOCUSED)
                                                        onAskMaster(
                                                            MessageQuote(
                                                                role = "assistant",
                                                                author = item.quoteAuthor,
                                                                text = item.quoteText,
                                                            ),
                                                        )
                                                    },
                                                    onOpenOrigin = { openOrigin(item) },
                                                    scope = scope,
                                                    elevated = false,
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }

                    if (selectedAsyncItems.isNotEmpty()) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(13.dp))
                                .background(colors.userBubbleBg)
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            Text(
                                text = L("已选 ${selectedAsyncItems.size} 项", "${selectedAsyncItems.size} selected"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.userBubbleInk,
                                style = TabularNumberStyle,
                                modifier = Modifier.weight(1f),
                            )
                            if (selectedHasTriageWork) {
                                Text(
                                    text = L("纳入待办", "Accept"),
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.userBubbleInk,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.userBubbleInk.copy(alpha = 0.16f))
                                        .iosPressClickable { batchClear(selectedAsyncItems, acceptTriage = true) }
                                        .padding(horizontal = 9.dp, vertical = 5.dp),
                                )
                            }
                            Text(
                                text = L("标为已处理", "Done"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.userBubbleInk,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.userBubbleInk.copy(alpha = 0.16f))
                                    .iosPressClickable { batchClear(selectedAsyncItems, acceptTriage = false) }
                                    .padding(horizontal = 9.dp, vertical = 5.dp),
                            )
                            Text(
                                text = L("延后", "Snooze"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.userBubbleInk,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.userBubbleInk.copy(alpha = 0.16f))
                                    .iosPressClickable { batchSnooze(selectedAsyncItems) }
                                    .padding(horizontal = 9.dp, vertical = 5.dp),
                            )
                            Icon(
                                Icons.Outlined.Close,
                                contentDescription = L("取消", "Cancel"),
                                tint = colors.userBubbleInk.copy(alpha = 0.85f),
                                modifier = Modifier
                                    .size(20.dp)
                                    .iosPressClickable { selectedIds = emptySet() },
                            )
                        }
                    }
                }
            }
        }
        }
        }

        undoBanner?.let { (label, onUndo) ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.userBubbleBg)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = label,
                    fontSize = 12.sp,
                    color = colors.userBubbleInk,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                Text(
                    text = L("撤销", "Undo"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.userBubbleInk,
                    modifier = Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(colors.userBubbleInk.copy(alpha = 0.18f))
                        .iosPressClickable {
                            undoJob?.cancel()
                            undoBanner = null
                            onUndo()
                        }
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                )
            }
        }
    }
}

@Composable
private fun MasterDecisionCard(
    item: MasterAttentionItem,
    store: LeverStore,
    state: LeverUiState,
    showDeviceBadge: Boolean,
    isSubmitting: Boolean,
    errorText: String?,
    armedDangerKey: String?,
    onArmDanger: (String?) -> Unit,
    onSubmitStart: (String) -> Unit,
    onSubmitFinish: (String, String?) -> Unit,
    onAskMaster: () -> Unit,
    onOpenOrigin: () -> Unit,
    scope: kotlinx.coroutines.CoroutineScope,
    elevated: Boolean,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val disabled = !item.canControl || isSubmitting
    val borderColor = if (item.isBlocker) colors.approvalAmber.copy(alpha = 0.42f) else colors.hairlineStrong
    val cardShape = RoundedCornerShape(16.dp)

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .shadow(
                elevation = if (elevated) (if (colors.isDark) 10.dp else 6.dp) else 2.dp,
                shape = cardShape,
                ambientColor = Color.Black.copy(alpha = 0.14f),
                spotColor = Color.Black.copy(alpha = 0.14f),
            )
            .clip(cardShape)
            .background(colors.surface)
            .border(0.75.dp, borderColor, cardShape),
    ) {
        Column(
            verticalArrangement = Arrangement.spacedBy(8.dp),
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 11.dp),
        ) {
            // Card Meta Header
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier.fillMaxWidth(),
            ) {
                AgentAvatarView(
                    name = item.agentName,
                    avatar = item.agentAvatar,
                    avatarSpec = item.agentAvatarSpec,
                    spaceId = state.spaceId,
                    deviceId = item.deviceId,
                    imageLoader = store.imagePipeline.imageLoader,
                    size = 20.dp,
                )
                Text(
                    text = item.agentName,
                    fontSize = 12.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                DeckBadgePill(
                    text = item.badge,
                    tone = item.badgeTone,
                    showDot = item.isBlocker,
                )
                if (showDeviceBadge && item.deviceName.isNotBlank()) {
                    Text(
                        text = item.deviceName,
                        fontSize = 10.5.sp,
                        color = colors.inkTertiary,
                        maxLines = 1,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 6.dp, vertical = 2.dp),
                    )
                }
                Spacer(Modifier.weight(1f))
                if (item.timeText.isNotEmpty()) {
                    Text(
                        text = item.timeText,
                        fontSize = 11.sp,
                        color = colors.inkTertiary,
                        style = TabularNumberStyle,
                    )
                }
            }

            // Offline / Read-only degradation notice
            if (!item.isOnline || !item.canControl) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(8.dp))
                        .background(colors.surfaceInset)
                        .padding(horizontal = 9.dp, vertical = 6.dp),
                ) {
                    Icon(
                        if (item.isOnline) Icons.Outlined.Lock else Icons.Outlined.WifiOff,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(13.dp),
                    )
                    Text(
                        text = if (!item.isOnline) {
                            L("设备离线 · 当前仅只读查看", "Host offline · read-only")
                        } else {
                            L("只读权限 · 请在桌面端操作", "Read-only · respond on Desktop")
                        },
                        fontSize = 11.5.sp,
                        color = colors.inkSecondary,
                    )
                }
            }

            // Domain-specific body & direct actions
            when (val kind = item.kind) {
                is MasterAttentionKind.Request -> {
                    val req = kind.item
                    InteractiveRequestCard(
                        uploadStore = store, uploadDevice = req.deviceId,
                        request = req.request,
                        disabled = disabled,
                        onSubmitAnswer = { answer, allowRun ->
                            if (isSubmitting) return@InteractiveRequestCard
                            LeverHaptics.light(view)
                            onSubmitStart(item.id)
                            val summary = when {
                                allowRun -> L("已允许本轮后续审批", "Allowed remaining in run")
                                answer?.allow == false -> if (req.isQuestion) L("已忽略", "Dismissed") else L("已拒绝", "Denied")
                                req.isQuestion -> L("已提交回答", "Answered")
                                else -> L("已批准并继续", "Approved")
                            }
                            store.markMasterOptimisticDismissed(item.id)
                            store.answerRequest(
                                deviceId = req.deviceId,
                                chatId = req.chatId,
                                isPrivate = req.isPrivate,
                                request = req.request,
                                answer = answer,
                                allowRun = allowRun,
                            ) { err ->
                                if (err == null) {
                                    onSubmitFinish(item.id, null)
                                    store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, summary)
                                    store.showBanner(summary)
                                    scope.launch {
                                        delay(4000)
                                        store.clearMasterOptimisticDismissed(item.id)
                                    }
                                } else {
                                    store.clearMasterOptimisticDismissed(item.id)
                                    onSubmitFinish(item.id, err)
                                }
                            }
                        },
                        onCancelTimeout = {
                            store.cancelRequestTimeout(req.deviceId, req.chatId, req.isPrivate, req.request)
                        },
                        onClarify = if (req.canClarify) {
                            { question ->
                                store.clarifyRequest(req.deviceId, req.chatId, req.isPrivate, req.request.id, question)
                            }
                        } else null,
                    )
                }

                is MasterAttentionKind.Script -> {
                    val script = kind.item
                    Text(
                        text = item.title,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (item.subtitle.isNotBlank()) {
                        Text(
                            text = item.subtitle,
                            fontSize = 12.sp,
                            color = colors.inkSecondary,
                            maxLines = 3,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    val options = script.decision.options.orEmpty()
                    if (options.isNotEmpty()) {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            options.forEach { opt ->
                                val isDanger = opt.style == "danger"
                                val armKey = "${item.id}:${opt.id}"
                                val armed = armedDangerKey == armKey
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(colors.surfaceElevated)
                                        .border(
                                            0.75.dp,
                                            if (armed) colors.unreadRed else colors.hairline,
                                            RoundedCornerShape(10.dp),
                                        )
                                        .iosPressClickable(enabled = !disabled) {
                                            if (isDanger && !armed) {
                                                LeverHaptics.light(view)
                                                onArmDanger(armKey)
                                                return@iosPressClickable
                                            }
                                            onArmDanger(null)
                                            LeverHaptics.light(view)
                                            onSubmitStart(item.id)
                                            store.markMasterOptimisticDismissed(item.id)
                                            scope.launch {
                                                val res = store.answerScriptDecision(script.deviceId, script.decision.id, allow = true, selected = opt.id)
                                                if (res.isSuccess) {
                                                    onSubmitFinish(item.id, null)
                                                    store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, opt.label)
                                                    store.showBanner(opt.label)
                                                    delay(4000)
                                                    store.clearMasterOptimisticDismissed(item.id)
                                                } else {
                                                    store.clearMasterOptimisticDismissed(item.id)
                                                    onSubmitFinish(item.id, res.exceptionOrNull()?.message ?: L("操作失败", "Failed"))
                                                }
                                            }
                                        }
                                        .padding(horizontal = 10.dp, vertical = 8.dp),
                                ) {
                                    Column(modifier = Modifier.weight(1f)) {
                                        Text(
                                            text = if (armed) L("再次点击确认：${opt.label}", "Tap again: ${opt.label}") else opt.label,
                                            fontSize = 12.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = if (isDanger) colors.unreadRed else colors.inkPrimary,
                                        )
                                        opt.description?.takeIf { it.isNotBlank() }?.let { desc ->
                                            Text(desc, fontSize = 11.sp, color = colors.inkSecondary, maxLines = 2)
                                        }
                                    }
                                    Icon(
                                        Icons.AutoMirrored.Outlined.KeyboardArrowRight,
                                        contentDescription = null,
                                        tint = colors.inkTertiary,
                                        modifier = Modifier.size(16.dp),
                                    )
                                }
                            }
                        }
                        Row {
                            DeckGhostBtn(
                                text = L("忽略", "Dismiss"),
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    onSubmitStart(item.id)
                                    store.markMasterOptimisticDismissed(item.id)
                                    scope.launch {
                                        val res = store.withdrawScriptDecision(script.deviceId, script.decision.id)
                                        if (res.isSuccess) {
                                            val label = L("已忽略", "Dismissed")
                                            onSubmitFinish(item.id, null)
                                            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                                            store.showBanner(label)
                                            delay(4000)
                                            store.clearMasterOptimisticDismissed(item.id)
                                        } else {
                                            store.clearMasterOptimisticDismissed(item.id)
                                            onSubmitFinish(item.id, res.exceptionOrNull()?.message ?: L("操作失败", "Failed"))
                                        }
                                    }
                                },
                            )
                        }
                    } else {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            DeckPrimaryBtn(
                                text = L("批准继续", "Approve"),
                                icon = Icons.Outlined.Check,
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    onSubmitStart(item.id)
                                    store.markMasterOptimisticDismissed(item.id)
                                    scope.launch {
                                        val res = store.answerScriptDecision(script.deviceId, script.decision.id, allow = true)
                                        if (res.isSuccess) {
                                            val label = L("已批准", "Approved")
                                            onSubmitFinish(item.id, null)
                                            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                                            store.showBanner(label)
                                            delay(4000)
                                            store.clearMasterOptimisticDismissed(item.id)
                                        } else {
                                            store.clearMasterOptimisticDismissed(item.id)
                                            onSubmitFinish(item.id, res.exceptionOrNull()?.message ?: L("操作失败", "Failed"))
                                        }
                                    }
                                },
                            )
                            DeckSecondaryBtn(
                                text = L("拒绝", "Deny"),
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    onSubmitStart(item.id)
                                    store.markMasterOptimisticDismissed(item.id)
                                    scope.launch {
                                        val res = store.answerScriptDecision(script.deviceId, script.decision.id, allow = false)
                                        if (res.isSuccess) {
                                            val label = L("已拒绝", "Denied")
                                            onSubmitFinish(item.id, null)
                                            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, label)
                                            store.showBanner(label)
                                            delay(4000)
                                            store.clearMasterOptimisticDismissed(item.id)
                                        } else {
                                            store.clearMasterOptimisticDismissed(item.id)
                                            onSubmitFinish(item.id, res.exceptionOrNull()?.message ?: L("操作失败", "Failed"))
                                        }
                                    }
                                },
                            )
                        }
                    }
                }

                is MasterAttentionKind.AutomationRunItem -> {
                    val run = kind.run
                    val isFailed = run.status == "failed"
                    Text(
                        text = item.title,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (item.subtitle.isNotBlank()) {
                        Text(
                            text = item.subtitle,
                            fontSize = 12.sp,
                            color = colors.inkSecondary,
                            maxLines = 3,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        if (isFailed) {
                            DeckPrimaryBtn(
                                text = L("立即重跑", "Retry"),
                                icon = Icons.Outlined.Refresh,
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    val label = L("已触发重跑", "Retry started")
                                    store.markMasterOptimisticDismissed(item.id)
                                    val exec = run.execution
                                    if (exec != null && exec.chatId.isNotEmpty() && exec.runId.isNotEmpty()) {
                                        store.sendRunAction("retry", kind.deviceId, exec.chatId, false, exec.runId)
                                    } else if (run.automationId.isNotEmpty()) {
                                        store.worksStore.runAutomationNow(kind.deviceId, run.automationId)
                                    }
                                    store.recordMasterResolved(item.id, MasterAttentionDomain.AUTOMATION, item.agentName, item.title, label)
                                    store.showBanner(label)
                                    scope.launch {
                                        delay(4000)
                                        store.clearMasterOptimisticDismissed(item.id)
                                    }
                                },
                            )
                            DeckSecondaryBtn(
                                text = L("忽略", "Dismiss"),
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    val label = L("已忽略", "Dismissed")
                                    store.worksStore.markAutomationRunDone(kind.deviceId, run.id, done = true)
                                    store.recordMasterResolved(item.id, MasterAttentionDomain.AUTOMATION, item.agentName, item.title, label)
                                    store.showBanner(label)
                                },
                            )
                        } else {
                            DeckPrimaryBtn(
                                text = L("确认已读", "Mark Done"),
                                icon = Icons.Outlined.Check,
                                enabled = !disabled,
                                onClick = {
                                    LeverHaptics.light(view)
                                    val label = L("已确认", "Marked done")
                                    store.worksStore.markAutomationRunDone(kind.deviceId, run.id, done = true)
                                    store.recordMasterResolved(item.id, MasterAttentionDomain.AUTOMATION, item.agentName, item.title, label)
                                    store.showBanner(label)
                                },
                            )
                        }
                        DeckGhostBtn(
                            text = L("延后", "Snooze"),
                            enabled = !disabled,
                            onClick = {
                                LeverHaptics.light(view)
                                store.worksStore.snoozeAutomationRun(kind.deviceId, run.id, MasterDateFormat.tomorrowMorningMs(), silent = true)
                                store.showBanner(L("已延后至明早 09:00", "Snoozed until tomorrow 09:00"))
                            },
                        )
                    }
                }

                is MasterAttentionKind.WorkTaskItem -> {
                    val task = kind.task
                    Text(
                        text = item.title,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (item.subtitle.isNotBlank()) {
                        Text(
                            text = item.subtitle,
                            fontSize = 12.sp,
                            color = colors.inkSecondary,
                            maxLines = 3,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        when (kind.reason) {
                            WorkAttentionReason.TRIAGE -> {
                                val preferredAgentId = store.worksStore.preferredAgentIdFor(task)
                                val preferredAgentName = preferredAgentId?.let { aid ->
                                    state.feedRows.firstOrNull { it.device.id == task.deviceId && it.agentId == aid }?.name
                                } ?: "Agent"
                                Column(verticalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.fillMaxWidth()) {
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                                        if (preferredAgentId != null && item.isOnline) {
                                            DeckPrimaryBtn(
                                                text = L("让 $preferredAgentName 出方案", "Plan with $preferredAgentName"),
                                                icon = Icons.Outlined.AutoAwesome,
                                                enabled = !disabled,
                                                onClick = {
                                                    LeverHaptics.light(view)
                                                    val label = L("已派发 $preferredAgentName 出方案", "Planning with $preferredAgentName")
                                                    store.worksStore.dispatchTaskToAgent(
                                                        deviceId = task.deviceId,
                                                        taskId = task.taskId,
                                                        agentId = preferredAgentId,
                                                        mode = "plan",
                                                    )
                                                    store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, preferredAgentName, item.title, label)
                                                },
                                            )
                                        } else {
                                            DeckPrimaryBtn(
                                                text = L("纳入需求列表", "Accept"),
                                                icon = Icons.Outlined.Check,
                                                enabled = !disabled,
                                                onClick = {
                                                    LeverHaptics.light(view)
                                                    val label = L("已纳入需求列表", "Accepted")
                                                    store.worksStore.updateIssue(
                                                        deviceId = task.deviceId,
                                                        issueId = task.taskId,
                                                        action = "accept",
                                                        successBanner = label,
                                                    )
                                                    store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, item.agentName, item.title, label)
                                                },
                                            )
                                        }
                                        DeckSecondaryBtn(
                                            text = L("入列表", "List"),
                                            enabled = !disabled,
                                            onClick = {
                                                LeverHaptics.light(view)
                                                val label = L("已纳入需求列表", "Accepted")
                                                store.worksStore.updateIssue(
                                                    deviceId = task.deviceId,
                                                    issueId = task.taskId,
                                                    action = "accept",
                                                    successBanner = label,
                                                )
                                                store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, item.agentName, item.title, label)
                                            },
                                        )
                                        DeckSecondaryBtn(
                                            text = L("取消", "Cancel"),
                                            enabled = !disabled,
                                            onClick = {
                                                LeverHaptics.light(view)
                                                val label = L("已取消留痕", "Cancelled")
                                                store.worksStore.cancelIssue(task.deviceId, task.taskId)
                                                store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, item.agentName, item.title, label)
                                            },
                                        )
                                    }
                                }
                            }
                            WorkAttentionReason.REVIEW -> {
                                DeckPrimaryBtn(
                                    text = L("确认完成", "Complete"),
                                    icon = Icons.Outlined.Check,
                                    enabled = !disabled,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        val label = L("已完成", "Completed")
                                        store.worksStore.toggleTaskDone(task)
                                        store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, item.agentName, item.title, label)
                                        store.showBanner(label)
                                    },
                                )
                                DeckSecondaryBtn(
                                    text = L("退回待办", "To Do"),
                                    enabled = !disabled,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        val label = L("已退回待办", "Returned to To Do")
                                        store.worksStore.updateIssue(
                                            deviceId = task.deviceId,
                                            issueId = task.taskId,
                                            action = "return_to_todo",
                                            successBanner = label,
                                        )
                                        store.recordMasterResolved(item.id, MasterAttentionDomain.WORKS, item.agentName, item.title, label)
                                    },
                                )
                            }
                            WorkAttentionReason.ATTENTION, WorkAttentionReason.DEADLINE -> {
                                DeckPrimaryBtn(
                                    text = L("打开查看", "Open"),
                                    icon = Icons.Outlined.NorthEast,
                                    enabled = true,
                                    onClick = {
                                        LeverHaptics.light(view)
                                        onOpenOrigin()
                                    },
                                )
                            }
                        }
                        DeckGhostBtn(
                            text = L("延后", "Snooze"),
                            enabled = !disabled,
                            onClick = {
                                LeverHaptics.light(view)
                                store.worksStore.snoozeTask(task.deviceId, task.taskId, MasterDateFormat.tomorrowMorningMs())
                                store.showBanner(L("已延后至明早 09:00", "Snoozed until tomorrow 09:00"))
                            },
                        )
                    }
                }
            }

            if (!errorText.isNullOrBlank()) {
                Text(
                    text = errorText,
                    fontSize = 11.5.sp,
                    color = colors.unreadRed,
                    maxLines = 2,
                )
            }

            // Footer utility row: Ask Master + Origin
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    modifier = Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(colors.surfaceInset)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onAskMaster()
                        }
                        .padding(horizontal = 9.dp, vertical = 5.dp),
                ) {
                    Icon(
                        Icons.Outlined.AutoAwesome,
                        contentDescription = null,
                        tint = colors.inkPrimary,
                        modifier = Modifier.size(12.dp),
                    )
                    Text(
                        text = L("问 Master", "Ask Master"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                    )
                }

                val hasOrigin = when (val k = item.kind) {
                    is MasterAttentionKind.Request -> k.item.agentId.isNotEmpty() && k.item.chatId.isNotEmpty()
                    is MasterAttentionKind.Script -> false
                    is MasterAttentionKind.AutomationRunItem -> true
                    is MasterAttentionKind.WorkTaskItem -> true
                }
                if (hasOrigin) {
                    Spacer(Modifier.width(6.dp))
                    val originText = when (val k = item.kind) {
                        is MasterAttentionKind.Request -> L("原会话", "Origin")
                        is MasterAttentionKind.AutomationRunItem ->
                            if (k.run.execution?.chatId?.isNotEmpty() == true) L("原会话", "Origin") else L("自动化", "Auto")
                        is MasterAttentionKind.WorkTaskItem ->
                            if (k.task.execution?.chatId?.isNotEmpty() == true) L("原会话", "Origin") else L("打开工作", "Works")
                        is MasterAttentionKind.Script -> L("详情", "Details")
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(2.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenOrigin()
                            }
                            .padding(horizontal = 7.dp, vertical = 5.dp),
                    ) {
                        Text(originText, fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = colors.inkSecondary)
                        Icon(
                            Icons.Outlined.NorthEast,
                            contentDescription = null,
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(12.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun DeckRailIconPill(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Box(
        contentAlignment = Alignment.Center,
        modifier = Modifier
            .size(27.dp)
            .clip(CircleShape)
            .background(colors.surface)
            .border(0.75.dp, colors.hairlineStrong, CircleShape)
            .iosPressClickable(onClick = onClick),
    ) {
        Icon(icon, contentDescription = contentDescription, tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
    }
}

@Composable
private fun FilterChipPill(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Text(
        text = label,
        fontSize = 11.5.sp,
        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
        color = if (selected) colors.userBubbleInk else colors.inkSecondary,
        style = TabularNumberStyle,
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(if (selected) colors.userBubbleBg else Color.Transparent)
            .iosPressClickable(onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 5.dp),
    )
}

@Composable
private fun DeckBadgePill(
    text: String,
    tone: MasterAttentionBadgeTone,
    showDot: Boolean,
) {
    val colors = LeverTheme.colors
    val (fg, bg) = when (tone) {
        MasterAttentionBadgeTone.ATTENTION -> colors.approvalAmber to colors.approvalAmberSoft
        MasterAttentionBadgeTone.DANGER -> colors.unreadRed to colors.unreadRedSoft
        MasterAttentionBadgeTone.INFO -> colors.accentBlue to colors.accentBlueSoft
        MasterAttentionBadgeTone.NEUTRAL -> colors.inkSecondary to colors.surfaceInset
    }
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(bg)
            .padding(horizontal = 7.dp, vertical = 2.dp),
    ) {
        if (showDot) {
            Box(
                modifier = Modifier
                    .size(5.dp)
                    .clip(CircleShape)
                    .background(fg),
            )
        }
        Text(text, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold, color = fg)
    }
}

@Composable
private fun DeckPrimaryBtn(
    text: String,
    icon: ImageVector,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(if (enabled) colors.userBubbleBg else colors.surfaceInset)
            .iosPressClickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp),
    ) {
        Icon(
            icon,
            contentDescription = null,
            tint = if (enabled) colors.userBubbleInk else colors.inkTertiary,
            modifier = Modifier.size(13.dp),
        )
        Text(
            text = text,
            fontSize = 12.sp,
            fontWeight = FontWeight.SemiBold,
            color = if (enabled) colors.userBubbleInk else colors.inkTertiary,
        )
    }
}

@Composable
private fun DeckSecondaryBtn(
    text: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Text(
        text = text,
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        color = if (enabled) colors.inkPrimary else colors.inkTertiary,
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(colors.surfaceElevated)
            .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
            .iosPressClickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 11.dp, vertical = 6.dp),
    )
}

@Composable
private fun DeckGhostBtn(
    text: String,
    enabled: Boolean,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Text(
        text = text,
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        color = if (enabled) colors.inkSecondary else colors.inkTertiary,
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .iosPressClickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 6.dp),
    )
}

// MARK: - Master History & Snoozed ModalBottomSheet

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MasterAttentionHistorySheet(
    store: LeverStore,
    state: LeverUiState,
    snapshot: MasterAttentionSnapshot,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false)
    var tab by remember { mutableIntStateOf(0) } // 0 = Snoozed, 1 = Resolved

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = colors.canvas,
        contentColor = colors.inkPrimary,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = L("延后与已处理", "Snoozed & History"),
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                )
                Text(
                    text = L("完成", "Done"),
                    fontSize = 13.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    modifier = Modifier
                        .clip(RoundedCornerShape(999.dp))
                        .background(colors.surfaceInset)
                        .iosPressClickable(onClick = onDismiss)
                        .padding(horizontal = 12.dp, vertical = 5.dp),
                )
            }

            // Segmented tabs
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfaceInset)
                    .padding(3.dp),
            ) {
                listOf(
                    L("延后 (${snapshot.snoozed.size})", "Snoozed (${snapshot.snoozed.size})"),
                    L("已处理 (${state.masterResolvedReceipts.size})", "Resolved (${state.masterResolvedReceipts.size})"),
                ).forEachIndexed { idx, label ->
                    val selected = tab == idx
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .clip(RoundedCornerShape(999.dp))
                            .background(if (selected) colors.surface else Color.Transparent)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                tab = idx
                            }
                            .padding(vertical = 7.dp),
                    ) {
                        Text(
                            text = label,
                            fontSize = 12.5.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            color = if (selected) colors.inkPrimary else colors.inkSecondary,
                            style = TabularNumberStyle,
                        )
                    }
                }
            }

            LazyColumn(
                verticalArrangement = Arrangement.spacedBy(10.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 380.dp),
            ) {
                if (tab == 0) {
                    if (snapshot.snoozed.isEmpty()) {
                        item {
                            HistoryEmptyRow(
                                icon = Icons.Outlined.Schedule,
                                text = L("暂无延后事项", "No snoozed items"),
                            )
                        }
                    } else {
                        items(snapshot.snoozed, key = { it.id }) { snoozed ->
                            SnoozedHistoryCard(
                                item = snoozed,
                                onRestore = {
                                    LeverHaptics.light(view)
                                    if (snoozed.automationDeviceId != null && snoozed.automationRunId != null) {
                                        store.worksStore.snoozeAutomationRun(snoozed.automationDeviceId, snoozed.automationRunId, 0L, silent = true)
                                        store.unsnoozeMasterAutomation(snoozed.automationDeviceId, snoozed.automationRunId)
                                    } else if (snoozed.workTask != null) {
                                        store.worksStore.snoozeTask(snoozed.workTask.deviceId, snoozed.workTask.taskId, 0L)
                                    }
                                    store.showBanner(L("已恢复到悬浮叠卡", "Restored to deck"))
                                    onDismiss()
                                },
                            )
                        }
                    }
                } else {
                    if (state.masterResolvedReceipts.isEmpty()) {
                        item {
                            HistoryEmptyRow(
                                icon = Icons.Outlined.History,
                                text = L("本次会话尚未处理任何卡片", "No resolved items in this session yet"),
                            )
                        }
                    } else {
                        items(state.masterResolvedReceipts, key = { it.id }) { receipt ->
                            ResolvedHistoryCard(receipt)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SnoozedHistoryCard(
    item: MasterSnoozedItem,
    onRestore: () -> Unit,
) {
    val colors = LeverTheme.colors
    Column(
        verticalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(0.75.dp, colors.hairline, RoundedCornerShape(14.dp))
            .padding(12.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(item.agentName, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
            Text(
                item.badge,
                fontSize = 11.sp,
                color = colors.inkSecondary,
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfaceInset)
                    .padding(horizontal = 7.dp, vertical = 2.dp),
            )
        }
        Text(
            item.title,
            fontSize = 13.5.sp,
            fontWeight = FontWeight.SemiBold,
            color = colors.inkPrimary,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
        DeckPrimaryBtn(
            text = L("恢复到叠卡", "Restore to Deck"),
            icon = Icons.Outlined.Refresh,
            enabled = true,
            onClick = onRestore,
        )
    }
}

@Composable
private fun ResolvedHistoryCard(receipt: MasterResolvedReceipt) {
    val colors = LeverTheme.colors
    Column(
        verticalArrangement = Arrangement.spacedBy(5.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(0.75.dp, colors.hairline, RoundedCornerShape(14.dp))
            .padding(12.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(receipt.agentName, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
            Text(
                receipt.summary,
                fontSize = 11.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.runningEmerald,
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.runningEmeraldSoft)
                    .padding(horizontal = 7.dp, vertical = 2.dp),
            )
            Spacer(Modifier.weight(1f))
            Text(receipt.timeText, fontSize = 11.sp, color = colors.inkTertiary, style = TabularNumberStyle)
        }
        Text(
            receipt.title,
            fontSize = 13.sp,
            fontWeight = FontWeight.Medium,
            color = colors.inkPrimary,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun HistoryEmptyRow(icon: ImageVector, text: String) {
    val colors = LeverTheme.colors
    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 36.dp),
    ) {
        Icon(icon, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(24.dp))
        Text(text, fontSize = 13.sp, color = colors.inkSecondary)
    }
}
