package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.spring
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.PendingAttentionRequestItem
import app.lever.mobile.store.PendingScriptDecisionItem
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// MARK: - P3 Global Bottom Floating Pending Bar (docked above MonochromeTabBar)

private sealed interface QuickFloatingAction {
    data class ApproveRequest(
        val item: MasterAttentionItem,
        val reqItem: PendingAttentionRequestItem,
        val answer: RequestAnswer,
    ) : QuickFloatingAction

    data class ApproveScript(
        val item: MasterAttentionItem,
        val scriptItem: PendingScriptDecisionItem,
    ) : QuickFloatingAction

    data class OpenSheet(val label: String, val filter: MasterAttentionFilter) : QuickFloatingAction
}

@Composable
fun UnifiedPendingFloatingBar(
    store: LeverStore,
    snapshot: MasterAttentionSnapshot,
    onOpenSheet: (MasterAttentionFilter) -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    var quickBusyId by remember { mutableStateOf<String?>(null) }

    val leadItem = snapshot.pending.firstOrNull()
    val quickAction = remember(leadItem) {
        if (leadItem == null || !leadItem.canControl) {
            null
        } else {
            when (val kind = leadItem.kind) {
                is MasterAttentionKind.Request -> {
                    val reqItem = kind.item
                    val isQuestion = reqItem.isQuestion
                    if (isQuestion) {
                        QuickFloatingAction.OpenSheet(L("去回答", "Answer"), MasterAttentionFilter.BLOCKER)
                    } else {
                        val opts = reqItem.request.options.orEmpty()
                        if (opts.isNotEmpty()) {
                            val allowOpt = opts.firstOrNull { it.allow == true }
                            if (allowOpt != null) {
                                QuickFloatingAction.ApproveRequest(
                                    leadItem,
                                    reqItem,
                                    RequestAnswer(allow = true, optionId = allowOpt.id, answers = null),
                                )
                            } else {
                                QuickFloatingAction.OpenSheet(L("去选择", "Choose"), MasterAttentionFilter.BLOCKER)
                            }
                        } else {
                            QuickFloatingAction.ApproveRequest(
                                leadItem,
                                reqItem,
                                reqItem.request.allowOnce ?: RequestAnswer(allow = true, optionId = null, answers = null),
                            )
                        }
                    }
                }
                is MasterAttentionKind.Script -> {
                    if (!kind.item.decision.options.isNullOrEmpty()) {
                        QuickFloatingAction.OpenSheet(L("去选择", "Choose"), MasterAttentionFilter.BLOCKER)
                    } else {
                        QuickFloatingAction.ApproveScript(leadItem, kind.item)
                    }
                }
                else -> null
            }
        }
    }

    AnimatedVisibility(
        visible = snapshot.totalCount > 0,
        enter = fadeIn() + slideInVertically { it / 2 },
        exit = fadeOut() + slideOutVertically { it / 2 },
        modifier = modifier,
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 6.dp),
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .shadow(elevation = 10.dp, shape = RoundedCornerShape(999.dp))
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfaceElevated)
                    .border(
                        width = 0.75.dp,
                        color = if (snapshot.hasBlockers) colors.approvalAmber.copy(alpha = 0.42f) else colors.hairlineStrong,
                        shape = RoundedCornerShape(999.dp),
                    )
                    .padding(start = 14.dp, end = 8.dp, top = 7.dp, bottom = 7.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(9.dp),
                    modifier = Modifier
                        .weight(1f)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onOpenSheet(MasterAttentionFilter.ALL)
                        },
                ) {
                    Box(
                        modifier = Modifier
                            .size(7.dp)
                            .clip(CircleShape)
                            .background(if (snapshot.hasBlockers) colors.approvalAmber else colors.inkPrimary),
                    )
                    Column(modifier = Modifier.weight(1f)) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            Text(
                                text = if (snapshot.hasBlockers) {
                                    L("${snapshot.blockerCount} 项阻塞审批", "${snapshot.blockerCount} Blocked")
                                } else {
                                    L("${snapshot.totalCount} 项待处理", "${snapshot.totalCount} Pending")
                                },
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = if (snapshot.hasBlockers) colors.approvalAmber else colors.inkPrimary,
                                style = TabularNumberStyle,
                                maxLines = 1,
                            )
                            if (snapshot.hasBlockers && snapshot.totalCount > snapshot.blockerCount) {
                                Text(
                                    text = L("· 共 ${snapshot.totalCount}", "· ${snapshot.totalCount} total"),
                                    fontSize = 11.5.sp,
                                    color = colors.inkTertiary,
                                    style = TabularNumberStyle,
                                    maxLines = 1,
                                )
                            }
                        }
                        if (leadItem != null) {
                            Text(
                                text = "${leadItem.agentName} · ${leadItem.title}",
                                fontSize = 11.5.sp,
                                color = colors.inkSecondary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }

                when (val act = quickAction) {
                    is QuickFloatingAction.ApproveRequest -> {
                        val busy = quickBusyId == act.item.id
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.inkPrimary)
                                .iosPressClickable(enabled = !busy) {
                                    LeverHaptics.light(view)
                                    quickBusyId = act.item.id
                                    store.markMasterOptimisticDismissed(act.item.id)
                                    store.answerRequest(
                                        deviceId = act.reqItem.deviceId,
                                        chatId = act.reqItem.chatId,
                                        isPrivate = act.reqItem.isPrivate,
                                        request = act.reqItem.request,
                                        answer = act.answer,
                                        allowRun = false,
                                    ) { err ->
                                        quickBusyId = null
                                        if (err != null) {
                                            store.clearMasterOptimisticDismissed(act.item.id)
                                            store.showBanner(err)
                                        } else {
                                            store.recordMasterResolved(
                                                act.item.id,
                                                act.item.domain,
                                                act.item.agentName,
                                                act.item.title,
                                                L("已允许", "Allowed"),
                                            )
                                            store.showBanner(L("已允许：${act.item.title}", "Allowed: ${act.item.title}"))
                                            scope.launch {
                                                delay(4000L)
                                                store.clearMasterOptimisticDismissed(act.item.id)
                                            }
                                        }
                                    }
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                        ) {
                            if (busy) {
                                CircularProgressIndicator(
                                    modifier = Modifier.size(12.dp),
                                    strokeWidth = 1.6.dp,
                                    color = colors.surface,
                                )
                            } else {
                                Icon(
                                    Icons.Outlined.Check,
                                    contentDescription = null,
                                    tint = colors.surface,
                                    modifier = Modifier.size(13.dp),
                                )
                            }
                            Text(
                                text = L("允许", "Allow"),
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.surface,
                            )
                        }
                    }

                    is QuickFloatingAction.ApproveScript -> {
                        val busy = quickBusyId == act.item.id
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.inkPrimary)
                                .iosPressClickable(enabled = !busy) {
                                    LeverHaptics.light(view)
                                    quickBusyId = act.item.id
                                    store.markMasterOptimisticDismissed(act.item.id)
                                    scope.launch {
                                        val res = store.answerScriptDecision(
                                            deviceId = act.scriptItem.deviceId,
                                            decisionId = act.scriptItem.decision.id,
                                            allow = true,
                                            selected = null,
                                        )
                                        quickBusyId = null
                                        res.onSuccess {
                                            store.recordMasterResolved(
                                                act.item.id,
                                                act.item.domain,
                                                act.item.agentName,
                                                act.item.title,
                                                L("已允许", "Allowed"),
                                            )
                                            store.showBanner(L("已允许脚本操作", "Script allowed"))
                                            delay(4000L)
                                            store.clearMasterOptimisticDismissed(act.item.id)
                                        }.onFailure { err ->
                                            store.clearMasterOptimisticDismissed(act.item.id)
                                            store.showBanner(err.message ?: L("操作失败", "Failed"))
                                        }
                                    }
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                        ) {
                            if (busy) {
                                CircularProgressIndicator(
                                    modifier = Modifier.size(12.dp),
                                    strokeWidth = 1.6.dp,
                                    color = colors.surface,
                                )
                            } else {
                                Icon(
                                    Icons.Outlined.Check,
                                    contentDescription = null,
                                    tint = colors.surface,
                                    modifier = Modifier.size(13.dp),
                                )
                            }
                            Text(
                                text = L("允许", "Allow"),
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.surface,
                            )
                        }
                    }

                    is QuickFloatingAction.OpenSheet -> {
                        Text(
                            text = act.label,
                            fontSize = 12.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.approvalAmber,
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.approvalAmberSoft)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    onOpenSheet(act.filter)
                                }
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                        )
                    }

                    null -> {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    onOpenSheet(MasterAttentionFilter.ALL)
                                }
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                        ) {
                            Text(
                                text = L("处理", "Triage"),
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                            )
                            Icon(
                                Icons.Outlined.KeyboardArrowUp,
                                contentDescription = null,
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(14.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

// MARK: - P3 Unified Pending Triage Sheet (Swipe + List/Batch Dual Mode)

private enum class UnifiedPendingMode {
    SWIPE,
    LIST,
}

private enum class UnifiedPendingSheetFilter {
    ALL,
    BLOCKER,
    AUTOMATION,
    WORKS,
    SNOOZED,
}

private data class SnoozeSheetTarget(
    val title: String,
    val items: List<MasterAttentionItem> = emptyList(),
    val snoozedEntry: MasterSnoozedItem? = null,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun UnifiedPendingSheet(
    store: LeverStore,
    state: LeverUiState,
    snapshot: MasterAttentionSnapshot,
    initialFilter: MasterAttentionFilter = MasterAttentionFilter.ALL,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)

    var viewMode by remember {
        mutableStateOf(if (snapshot.totalCount >= 8) UnifiedPendingMode.LIST else UnifiedPendingMode.SWIPE)
    }
    var activeFilter by remember(initialFilter) {
        val mapped = when (initialFilter) {
            MasterAttentionFilter.BLOCKER -> UnifiedPendingSheetFilter.BLOCKER
            MasterAttentionFilter.AUTOMATION -> UnifiedPendingSheetFilter.AUTOMATION
            MasterAttentionFilter.WORKS -> UnifiedPendingSheetFilter.WORKS
            MasterAttentionFilter.ALL -> UnifiedPendingSheetFilter.ALL
        }
        val effective = if (mapped != UnifiedPendingSheetFilter.ALL && snapshot.filtered(initialFilter).isEmpty()) {
            UnifiedPendingSheetFilter.ALL
        } else {
            mapped
        }
        mutableStateOf(effective)
    }
    var swipeIndex by remember { mutableIntStateOf(0) }
    var selectedIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var expandedListRowId by remember { mutableStateOf<String?>(null) }
    var expandedVerdictIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var submittingIds by remember { mutableStateOf<Set<String>>(emptySet()) }
    var armedDangerKey by remember { mutableStateOf<String?>(null) }
    var snoozeTarget by remember { mutableStateOf<SnoozeSheetTarget?>(null) }

    LaunchedEffect(Unit) {
        store.worksStore.refreshAll(silent = true)
        store.refreshScriptDecisions()
    }

    val domainFilter = when (activeFilter) {
        UnifiedPendingSheetFilter.BLOCKER -> MasterAttentionFilter.BLOCKER
        UnifiedPendingSheetFilter.AUTOMATION -> MasterAttentionFilter.AUTOMATION
        UnifiedPendingSheetFilter.WORKS -> MasterAttentionFilter.WORKS
        else -> MasterAttentionFilter.ALL
    }

    val visibleItems = remember(snapshot, domainFilter) {
        val list = snapshot.filtered(domainFilter)
        if (list.isEmpty() && domainFilter != MasterAttentionFilter.ALL) snapshot.pending else list
    }
    val visibleBlockers = remember(visibleItems) { visibleItems.filter { it.isBlocker } }
    val visibleAsync = remember(visibleItems) { visibleItems.filter { !it.isBlocker } }
    val visibleCleanable = remember(visibleAsync) { visibleAsync.filter { it.isBatchCleanable } }
    val selectedCleanable = remember(visibleCleanable, selectedIds) {
        visibleCleanable.filter { it.id in selectedIds }
    }
    val selectedHasTriage = remember(selectedCleanable) {
        selectedCleanable.any { item ->
            when (val k = item.kind) {
                is MasterAttentionKind.WorkTaskItem -> k.reason == WorkAttentionReason.TRIAGE
                is MasterAttentionKind.AutomationRunItem -> !k.run.workItemIds.isNullOrEmpty()
                else -> false
            }
        }
    }

    LaunchedEffect(snapshot.pending.map { it.id }) {
        val valid = snapshot.pending.mapTo(HashSet()) { it.id }
        selectedIds = selectedIds.intersect(valid)
        if (expandedListRowId != null && expandedListRowId !in valid) expandedListRowId = null
        if (swipeIndex >= visibleItems.size) swipeIndex = (visibleItems.size - 1).coerceAtLeast(0)
    }

    fun applySnooze(targets: List<MasterAttentionItem>, untilMs: Long) {
        val actionable = targets.filter { it.isBatchCleanable }
        if (actionable.isEmpty()) return
        LeverHaptics.light(view)
        val autoByDevice = LinkedHashMap<String, MutableList<String>>()
        val worksByDevice = LinkedHashMap<String, MutableList<String>>()
        for (item in actionable) {
            when (val k = item.kind) {
                is MasterAttentionKind.AutomationRunItem ->
                    autoByDevice.getOrPut(k.deviceId) { mutableListOf() }.add(k.run.id)
                is MasterAttentionKind.WorkTaskItem ->
                    worksByDevice.getOrPut(k.task.deviceId) { mutableListOf() }.add(k.task.taskId)
                else -> Unit
            }
        }
        selectedIds = selectedIds - actionable.map { it.id }.toSet()
        for ((devId, runIds) in autoByDevice) {
            store.worksStore.batchSnoozeAutomationRuns(devId, runIds, untilMs, silent = true)
        }
        for ((devId, issueIds) in worksByDevice) {
            store.worksStore.batchUpdateIssues(devId, issueIds, "snooze", snoozedUntil = untilMs, silent = true)
        }
        val whenText = MasterDateFormat.shortDateTime(untilMs)
        store.showBanner(
            if (actionable.size == 1) L("已延后至 $whenText", "Snoozed until $whenText")
            else L("已将 ${actionable.size} 项延后至 $whenText", "Snoozed ${actionable.size} items until $whenText"),
        )
    }

    fun batchClear(targets: List<MasterAttentionItem>, acceptTriage: Boolean) {
        val actionable = targets.filter { it.isBatchCleanable }
        if (actionable.isEmpty()) return
        LeverHaptics.light(view)
        val autoByDevice = LinkedHashMap<String, MutableList<String>>()
        val triageByDevice = LinkedHashMap<String, MutableList<String>>()
        val doneByDevice = LinkedHashMap<String, MutableList<String>>()
        for (item in actionable) {
            store.markMasterOptimisticDismissed(item.id)
            when (val k = item.kind) {
                is MasterAttentionKind.AutomationRunItem ->
                    autoByDevice.getOrPut(k.deviceId) { mutableListOf() }.add(k.run.id)
                is MasterAttentionKind.WorkTaskItem -> {
                    if (k.reason == WorkAttentionReason.TRIAGE) {
                        triageByDevice.getOrPut(k.task.deviceId) { mutableListOf() }.add(k.task.taskId)
                    } else {
                        doneByDevice.getOrPut(k.task.deviceId) { mutableListOf() }.add(k.task.taskId)
                    }
                }
                else -> Unit
            }
        }
        selectedIds = selectedIds - actionable.map { it.id }.toSet()
        val receipt = if (acceptTriage) L("已批量采纳", "Batch accepted") else L("已批量清理", "Batch cleared")
        for ((devId, runIds) in autoByDevice) {
            store.worksStore.batchUpdateAutomationRuns(
                deviceId = devId,
                runIds = runIds,
                done = true,
                acceptLinkedIssues = acceptTriage,
                dismissLinkedIssues = !acceptTriage,
                silent = true,
            )
        }
        for ((devId, issueIds) in triageByDevice) {
            store.worksStore.batchUpdateIssues(devId, issueIds, if (acceptTriage) "accept" else "archive", silent = true)
        }
        for ((devId, issueIds) in doneByDevice) {
            store.worksStore.batchUpdateIssues(devId, issueIds, if (acceptTriage) "accept" else "done", silent = true)
        }
        for (item in actionable) {
            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, receipt)
        }
        store.showBanner(
            if (acceptTriage) L("已批量采纳 ${actionable.size} 项", "Accepted ${actionable.size} items")
            else L("已清理 ${actionable.size} 项非阻塞待处理", "Cleared ${actionable.size} items"),
        )
        scope.launch {
            delay(4500L)
            for (item in actionable) store.clearMasterOptimisticDismissed(item.id)
        }
    }

    fun triggerPrimary(item: MasterAttentionItem) {
        if (!item.canControl || item.id in submittingIds) return
        LeverHaptics.light(view)
        when (val k = item.kind) {
            is MasterAttentionKind.Request -> {
                if (k.item.isQuestion) return
                val ans = k.item.request.options?.firstOrNull { it.allow == true }?.let {
                    RequestAnswer(allow = true, optionId = it.id, answers = null)
                } ?: k.item.request.allowOnce ?: RequestAnswer(allow = true, optionId = null, answers = null)
                submittingIds = submittingIds + item.id
                store.markMasterOptimisticDismissed(item.id)
                store.answerRequest(
                    deviceId = k.item.deviceId,
                    chatId = k.item.chatId,
                    isPrivate = k.item.isPrivate,
                    request = k.item.request,
                    answer = ans,
                    allowRun = false,
                ) { err ->
                    submittingIds = submittingIds - item.id
                    if (err != null) {
                        store.clearMasterOptimisticDismissed(item.id)
                        store.showBanner(err)
                    } else {
                        store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, L("已允许", "Allowed"))
                        store.showBanner(L("已允许", "Allowed"))
                        scope.launch {
                            delay(4000L)
                            store.clearMasterOptimisticDismissed(item.id)
                        }
                    }
                }
            }
            is MasterAttentionKind.Script -> {
                if (!k.item.decision.options.isNullOrEmpty()) return
                submittingIds = submittingIds + item.id
                store.markMasterOptimisticDismissed(item.id)
                scope.launch {
                    val res = store.answerScriptDecision(k.item.deviceId, k.item.decision.id, allow = true, selected = null)
                    submittingIds = submittingIds - item.id
                    res.onSuccess {
                        store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, L("已允许", "Allowed"))
                        store.showBanner(L("已允许", "Allowed"))
                        delay(4000L)
                        store.clearMasterOptimisticDismissed(item.id)
                    }.onFailure { err ->
                        store.clearMasterOptimisticDismissed(item.id)
                        store.showBanner(err.message ?: L("操作失败", "Failed"))
                    }
                }
            }
            is MasterAttentionKind.AutomationRunItem -> {
                val hasProposals = !k.run.workItemIds.isNullOrEmpty()
                store.markMasterOptimisticDismissed(item.id)
                store.worksStore.batchUpdateAutomationRuns(
                    deviceId = k.deviceId,
                    runIds = listOf(k.run.id),
                    done = true,
                    acceptLinkedIssues = hasProposals,
                    dismissLinkedIssues = !hasProposals,
                    silent = true,
                )
                val lbl = if (hasProposals) L("已采纳提案", "Accepted") else L("已标为已阅", "Marked read")
                store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, lbl)
                store.showBanner(lbl)
                scope.launch {
                    delay(4000L)
                    store.clearMasterOptimisticDismissed(item.id)
                }
            }
            is MasterAttentionKind.WorkTaskItem -> {
                val task = k.task
                store.markMasterOptimisticDismissed(item.id)
                if (k.reason == WorkAttentionReason.TRIAGE) {
                    val lbl = L("已收下到看板", "Accepted to board")
                    store.worksStore.updateIssue(task.deviceId, task.taskId, action = "accept", successBanner = lbl)
                    store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, lbl)
                } else {
                    val lbl = L("已完成", "Completed")
                    store.worksStore.toggleTaskDone(task)
                    store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, lbl)
                }
                scope.launch {
                    delay(4000L)
                    store.clearMasterOptimisticDismissed(item.id)
                }
            }
        }
    }

    fun openOrigin(item: MasterAttentionItem) {
        onDismiss()
        when (val k = item.kind) {
            is MasterAttentionKind.Request -> {
                val req = k.item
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
                val exec = k.run.execution
                if (exec != null && exec.chatId.isNotEmpty()) {
                    store.openChat(
                        ChatRoute(
                            deviceId = k.deviceId,
                            agentId = exec.agentId,
                            chatId = exec.chatId,
                            initialTopicId = if (exec.topic == true && exec.sessionId.isNotEmpty()) exec.sessionId else null,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                } else {
                    store.selectTab(MainTab.AUTOMATIONS)
                }
            }
            is MasterAttentionKind.WorkTaskItem -> {
                val exec = k.task.execution
                if (exec != null && exec.chatId.isNotEmpty()) {
                    store.openChat(
                        ChatRoute(
                            deviceId = k.task.deviceId,
                            agentId = exec.agentId,
                            chatId = exec.chatId,
                            initialTopicId = if (exec.topic == true && exec.sessionId.isNotEmpty()) exec.sessionId else null,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                } else {
                    store.selectTab(MainTab.WORKS)
                }
            }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = colors.canvas,
        dragHandle = { BottomSheetDefaults.DragHandle(color = colors.hairlineStrong) },
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.90f),
        ) {
            Column(modifier = Modifier.fillMaxSize()) {
                // Header
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 4.dp),
                ) {
                    Text(
                        text = L("待处理", "Pending"),
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                        color = colors.inkPrimary,
                    )
                    if (snapshot.totalCount > 0) {
                        Text(
                            text = "${snapshot.totalCount}",
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            style = TabularNumberStyle,
                            color = if (snapshot.hasBlockers) colors.approvalAmber else colors.inkSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(if (snapshot.hasBlockers) colors.approvalAmberSoft else colors.surfaceInset)
                                .padding(horizontal = 8.dp, vertical = 2.dp),
                        )
                    }
                    Spacer(Modifier.weight(1f))
                    if (activeFilter != UnifiedPendingSheetFilter.SNOOZED && visibleItems.isNotEmpty()) {
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surfaceInset)
                                .padding(2.dp),
                        ) {
                            listOf(
                                UnifiedPendingMode.SWIPE to L("滑卡", "Swipe"),
                                UnifiedPendingMode.LIST to L("列表", "List"),
                            ).forEach { (m, label) ->
                                val active = viewMode == m
                                Text(
                                    text = label,
                                    fontSize = 12.sp,
                                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                                    color = if (active) colors.inkPrimary else colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(if (active) colors.surface else Color.Transparent)
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            viewMode = m
                                            if (m == UnifiedPendingMode.SWIPE) selectedIds = emptySet()
                                        }
                                        .padding(horizontal = 11.dp, vertical = 5.dp),
                                )
                            }
                        }
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(32.dp)
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable { onDismiss() },
                    ) {
                        Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = colors.inkPrimary, modifier = Modifier.size(16.dp))
                    }
                }

                // Filter Rail
                Row(
                    horizontalArrangement = Arrangement.spacedBy(7.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState())
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                ) {
                    SheetFilterChip(
                        label = L("全部", "All"),
                        count = snapshot.totalCount,
                        selected = activeFilter == UnifiedPendingSheetFilter.ALL,
                        amber = false,
                        onClick = { activeFilter = UnifiedPendingSheetFilter.ALL; swipeIndex = 0; selectedIds = emptySet() },
                    )
                    if (snapshot.blockerCount > 0) {
                        SheetFilterChip(
                            label = L("阻塞", "Blocked"),
                            count = snapshot.blockerCount,
                            selected = activeFilter == UnifiedPendingSheetFilter.BLOCKER,
                            amber = true,
                            onClick = { activeFilter = UnifiedPendingSheetFilter.BLOCKER; swipeIndex = 0; selectedIds = emptySet() },
                        )
                    }
                    if (snapshot.automationCount > 0) {
                        SheetFilterChip(
                            label = L("自动化", "Automations"),
                            count = snapshot.automationCount,
                            selected = activeFilter == UnifiedPendingSheetFilter.AUTOMATION,
                            amber = false,
                            onClick = { activeFilter = UnifiedPendingSheetFilter.AUTOMATION; swipeIndex = 0; selectedIds = emptySet() },
                        )
                    }
                    if (snapshot.worksCount > 0) {
                        SheetFilterChip(
                            label = L("工作", "Works"),
                            count = snapshot.worksCount,
                            selected = activeFilter == UnifiedPendingSheetFilter.WORKS,
                            amber = false,
                            onClick = { activeFilter = UnifiedPendingSheetFilter.WORKS; swipeIndex = 0; selectedIds = emptySet() },
                        )
                    }
                    if (snapshot.snoozed.isNotEmpty()) {
                        SheetFilterChip(
                            label = L("已延后", "Snoozed"),
                            count = snapshot.snoozed.size,
                            selected = activeFilter == UnifiedPendingSheetFilter.SNOOZED,
                            amber = false,
                            onClick = { activeFilter = UnifiedPendingSheetFilter.SNOOZED; selectedIds = emptySet() },
                        )
                    }
                }

                when {
                    activeFilter == UnifiedPendingSheetFilter.SNOOZED -> {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                            modifier = Modifier.weight(1f),
                        ) {
                            if (snapshot.snoozed.isEmpty()) {
                                item {
                                    Text(
                                        text = L("暂无延后事项", "No snoozed items"),
                                        color = colors.inkTertiary,
                                        fontSize = 14.sp,
                                        textAlign = TextAlign.Center,
                                        modifier = Modifier.fillMaxWidth().padding(top = 48.dp),
                                    )
                                }
                            } else {
                                items(snapshot.snoozed, key = { it.id }) { entry ->
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(16.dp))
                                            .background(colors.surface)
                                            .border(0.7.dp, colors.hairline, RoundedCornerShape(16.dp))
                                            .padding(13.dp),
                                    ) {
                                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                                                Text(entry.agentName, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
                                                Text(
                                                    entry.badge,
                                                    fontSize = 11.sp,
                                                    color = colors.inkSecondary,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(999.dp))
                                                        .background(colors.surfaceInset)
                                                        .padding(horizontal = 7.dp, vertical = 2.dp),
                                                )
                                            }
                                            Text(entry.title, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary, maxLines = 2)
                                        }
                                        Text(
                                            text = L("唤回", "Wake"),
                                            fontSize = 12.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.surface,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(999.dp))
                                                .background(colors.inkPrimary)
                                                .iosPressClickable {
                                                    LeverHaptics.light(view)
                                                    if (entry.automationDeviceId != null && entry.automationRunId != null) {
                                                        store.worksStore.snoozeAutomationRun(entry.automationDeviceId, entry.automationRunId, 0L, silent = true)
                                                        store.unsnoozeMasterAutomation(entry.automationDeviceId, entry.automationRunId)
                                                    } else if (entry.workTask != null) {
                                                        store.worksStore.snoozeTask(entry.workTask.deviceId, entry.workTask.taskId, 0L)
                                                    }
                                                    store.showBanner(L("已唤回至待处理", "Woke back to Pending"))
                                                }
                                                .padding(horizontal = 12.dp, vertical = 6.dp),
                                        )
                                    }
                                }
                            }
                        }
                    }

                    visibleItems.isEmpty() -> {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.Center,
                            modifier = Modifier.weight(1f).fillMaxWidth().padding(32.dp),
                        ) {
                            Icon(Icons.Outlined.CheckCircle, contentDescription = null, tint = colors.runningEmerald, modifier = Modifier.size(44.dp))
                            Spacer(Modifier.height(12.dp))
                            Text(L("待处理已全部清零", "All Caught Up"), fontSize = 18.sp, fontWeight = FontWeight.Bold, color = colors.inkPrimary)
                            Spacer(Modifier.height(6.dp))
                            Text(
                                L("审批、自动化与工作待处理均已同步清空，底部悬浮栏也会自动隐藏。", "Approvals, automations, and works are all synced and clear."),
                                fontSize = 13.sp,
                                color = colors.inkSecondary,
                                textAlign = TextAlign.Center,
                            )
                            Spacer(Modifier.height(16.dp))
                            Text(
                                text = L("完成", "Done"),
                                fontSize = 13.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.surface,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.inkPrimary)
                                    .iosPressClickable { onDismiss() }
                                    .padding(horizontal = 24.dp, vertical = 9.dp),
                            )
                        }
                    }

                    viewMode == UnifiedPendingMode.SWIPE -> {
                        val safeIdx = swipeIndex.coerceIn(0, visibleItems.lastIndex)
                        val activeItem = visibleItems[safeIdx]
                        var rawDragX by remember(activeItem.id) { mutableFloatStateOf(0f) }
                        val animDragX by animateFloatAsState(targetValue = rawDragX, animationSpec = spring(), label = "swipeX")
                        val canSwipeRight = activeItem.canControl && when (val k = activeItem.kind) {
                            is MasterAttentionKind.Request -> !k.item.isQuestion && (k.item.request.options.isNullOrEmpty() || k.item.request.options.any { it.allow == true })
                            is MasterAttentionKind.Script -> k.item.decision.options.isNullOrEmpty()
                            else -> true
                        }
                        val canSwipeLeft = !activeItem.isBlocker && activeItem.canControl

                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .verticalScroll(rememberScrollState())
                                .padding(horizontal = 16.dp),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween,
                                modifier = Modifier.fillMaxWidth(),
                            ) {
                                Text(
                                    text = L("右滑允许/已阅 · 左滑延后至明早", "Swipe right to approve/clear · left to snooze"),
                                    fontSize = 11.5.sp,
                                    color = colors.inkTertiary,
                                )
                                if (visibleCleanable.size >= 2) {
                                    Text(
                                        text = L("一键清非阻塞 ${visibleCleanable.size}", "Clear ${visibleCleanable.size}"),
                                        fontSize = 11.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkPrimary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                            .iosPressClickable { batchClear(visibleCleanable, acceptTriage = false) }
                                            .padding(horizontal = 10.dp, vertical = 4.dp),
                                    )
                                }
                            }

                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .graphicsLayer {
                                        translationX = animDragX
                                        rotationZ = animDragX * 0.025f
                                    }
                                    .pointerInput(activeItem.id, canSwipeRight, canSwipeLeft) {
                                        detectHorizontalDragGestures(
                                            onDragEnd = {
                                                val rightThreshold = if (activeItem.isBlocker) 220f else 170f
                                                if (rawDragX > rightThreshold && canSwipeRight) {
                                                    rawDragX = 0f
                                                    triggerPrimary(activeItem)
                                                } else if (rawDragX < -170f && canSwipeLeft) {
                                                    rawDragX = 0f
                                                    applySnooze(listOf(activeItem), MasterDateFormat.tomorrowMorningMs())
                                                } else {
                                                    rawDragX = 0f
                                                }
                                            },
                                            onDragCancel = { rawDragX = 0f },
                                        ) { _, dragAmount ->
                                            val next = rawDragX + dragAmount
                                            rawDragX = when {
                                                next < 0f && !canSwipeLeft -> next * 0.35f
                                                next > 0f && !canSwipeRight -> next * 0.35f
                                                else -> next
                                            }
                                        }
                                    },
                            ) {
                                UnifiedPendingCard(
                                    store = store,
                                    state = state,
                                    item = activeItem,
                                    submitting = activeItem.id in submittingIds,
                                    armedDangerKey = armedDangerKey,
                                    verdictOpen = activeItem.id in expandedVerdictIds,
                                    onArmDanger = { armedDangerKey = it },
                                    onToggleVerdict = {
                                        expandedVerdictIds = if (activeItem.id in expandedVerdictIds) expandedVerdictIds - activeItem.id else expandedVerdictIds + activeItem.id
                                    },
                                    onPrimary = { triggerPrimary(activeItem) },
                                    onSnooze = { snoozeTarget = SnoozeSheetTarget(title = activeItem.title, items = listOf(activeItem)) },
                                    onOpenOrigin = { openOrigin(activeItem) },
                                    onAskLever = {
                                        onDismiss()
                                        val master = MasterAgentIdentity.findMasterRow(state.feedRows)
                                        if (master != null) {
                                            store.openChat(
                                                ChatRoute(
                                                    deviceId = master.device.id,
                                                    agentId = master.agentId,
                                                    chatId = master.latestChat?.id,
                                                    isPrivate = master.isPrivate,
                                                    scope = if (master.latestChat != null) ChatViewScope.SINGLE_CHAT else ChatViewScope.ALL_SESSIONS,
                                                ),
                                            )
                                        }
                                    },
                                    onSubmitting = { busy ->
                                        submittingIds = if (busy) submittingIds + activeItem.id else submittingIds - activeItem.id
                                    },
                                )

                                val rightAlpha = ((animDragX - 40f) / 140f).coerceIn(0f, 1f)
                                if (rightAlpha > 0.05f && canSwipeRight) {
                                    Text(
                                        text = if (activeItem.isBlocker) L("允许", "Allow") else L("标为已处理", "Clear"),
                                        fontSize = 13.sp,
                                        fontWeight = FontWeight.Bold,
                                        color = colors.runningEmerald,
                                        modifier = Modifier
                                            .align(Alignment.TopStart)
                                            .padding(14.dp)
                                            .alpha(rightAlpha)
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.runningEmeraldSoft)
                                            .border(1.dp, colors.runningEmerald, RoundedCornerShape(999.dp))
                                            .padding(horizontal = 12.dp, vertical = 4.dp),
                                    )
                                }
                                val leftAlpha = ((-animDragX - 40f) / 140f).coerceIn(0f, 1f)
                                if (leftAlpha > 0.05f) {
                                    Text(
                                        text = if (canSwipeLeft) L("延后至明早", "Snooze") else L("审批不可延后", "Cannot snooze"),
                                        fontSize = 13.sp,
                                        fontWeight = FontWeight.Bold,
                                        color = colors.approvalAmber,
                                        modifier = Modifier
                                            .align(Alignment.TopEnd)
                                            .padding(14.dp)
                                            .alpha(leftAlpha)
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.approvalAmberSoft)
                                            .border(1.dp, colors.approvalAmber, RoundedCornerShape(999.dp))
                                            .padding(horizontal = 12.dp, vertical = 4.dp),
                                    )
                                }
                            }

                            if (visibleItems.size > 1) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    modifier = Modifier.fillMaxWidth().padding(bottom = 24.dp),
                                ) {
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .size(34.dp)
                                            .clip(CircleShape)
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairline, CircleShape)
                                            .iosPressClickable {
                                                swipeIndex = (safeIdx - 1 + visibleItems.size) % visibleItems.size
                                            },
                                    ) {
                                        Icon(Icons.Outlined.ChevronLeft, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(18.dp))
                                    }
                                    Text(
                                        text = "${safeIdx + 1} / ${visibleItems.size}",
                                        fontSize = 12.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        style = TabularNumberStyle,
                                        color = colors.inkSecondary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairline, RoundedCornerShape(999.dp))
                                            .padding(horizontal = 12.dp, vertical = 6.dp),
                                    )
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .size(34.dp)
                                            .clip(CircleShape)
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairline, CircleShape)
                                            .iosPressClickable {
                                                swipeIndex = (safeIdx + 1) % visibleItems.size
                                            },
                                    ) {
                                        Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(18.dp))
                                    }
                                    Spacer(Modifier.weight(1f))
                                    Text(
                                        text = L("跳过看下一张", "Skip"),
                                        fontSize = 12.5.sp,
                                        color = colors.inkSecondary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairline, RoundedCornerShape(999.dp))
                                            .iosPressClickable {
                                                swipeIndex = (safeIdx + 1) % visibleItems.size
                                            }
                                            .padding(horizontal = 12.dp, vertical = 6.dp),
                                    )
                                }
                            }
                        }
                    }

                    else -> {
                        val allSelected = visibleCleanable.isNotEmpty() && selectedCleanable.size == visibleCleanable.size
                        LazyColumn(
                            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = if (selectedCleanable.isNotEmpty()) 96.dp else 28.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                            modifier = Modifier.weight(1f),
                        ) {
                            if (visibleCleanable.isNotEmpty()) {
                                item {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        modifier = Modifier.fillMaxWidth(),
                                    ) {
                                        Text(
                                            text = if (allSelected) L("取消全选", "Deselect") else L("全选可清项", "Select All"),
                                            fontSize = 12.5.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = colors.inkPrimary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(999.dp))
                                                .background(colors.surface)
                                                .border(0.6.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                                                .iosPressClickable {
                                                    selectedIds = if (allSelected) emptySet() else visibleCleanable.mapTo(HashSet()) { it.id }
                                                }
                                                .padding(horizontal = 11.dp, vertical = 5.dp),
                                        )
                                        Text(
                                            text = L("一键清非阻塞 (${visibleCleanable.size})", "Clear Async (${visibleCleanable.size})"),
                                            fontSize = 12.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.surface,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(999.dp))
                                                .background(colors.inkPrimary)
                                                .iosPressClickable { batchClear(visibleCleanable, acceptTriage = false) }
                                                .padding(horizontal = 12.dp, vertical = 5.dp),
                                        )
                                    }
                                }
                            }

                            if (visibleBlockers.isNotEmpty()) {
                                item {
                                    Text(
                                        text = L("阻塞审批（逐条确认）· ${visibleBlockers.size}", "Blockers · ${visibleBlockers.size}"),
                                        fontSize = 12.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.approvalAmber,
                                        modifier = Modifier.padding(top = 4.dp),
                                    )
                                }
                                items(visibleBlockers, key = { it.id }) { item ->
                                    UnifiedPendingCard(
                                        store = store,
                                        state = state,
                                        item = item,
                                        submitting = item.id in submittingIds,
                                        armedDangerKey = armedDangerKey,
                                        verdictOpen = item.id in expandedVerdictIds,
                                        onArmDanger = { armedDangerKey = it },
                                        onToggleVerdict = {
                                            expandedVerdictIds = if (item.id in expandedVerdictIds) expandedVerdictIds - item.id else expandedVerdictIds + item.id
                                        },
                                        onPrimary = { triggerPrimary(item) },
                                        onSnooze = {},
                                        onOpenOrigin = { openOrigin(item) },
                                        onAskLever = { onDismiss() },
                                        onSubmitting = { busy ->
                                            submittingIds = if (busy) submittingIds + item.id else submittingIds - item.id
                                        },
                                    )
                                }
                            }

                            if (visibleAsync.isNotEmpty()) {
                                item {
                                    Text(
                                        text = L("自动化与工作（支持批量处理）· ${visibleAsync.size}", "Automations & Works · ${visibleAsync.size}"),
                                        fontSize = 12.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkSecondary,
                                        modifier = Modifier.padding(top = 4.dp),
                                    )
                                }
                                items(visibleAsync, key = { it.id }) { item ->
                                    val selected = item.id in selectedIds
                                    val expanded = expandedListRowId == item.id
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(16.dp))
                                            .background(colors.surface)
                                            .border(
                                                width = if (selected) 1.dp else 0.7.dp,
                                                color = if (selected) colors.inkPrimary.copy(alpha = 0.5f) else colors.hairline,
                                                shape = RoundedCornerShape(16.dp),
                                            ),
                                    ) {
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                                            modifier = Modifier.fillMaxWidth().padding(12.dp),
                                        ) {
                                            if (item.isBatchCleanable) {
                                                Icon(
                                                    imageVector = if (selected) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked,
                                                    contentDescription = null,
                                                    tint = if (selected) colors.inkPrimary else colors.inkTertiary,
                                                    modifier = Modifier
                                                        .size(20.dp)
                                                        .iosPressClickable {
                                                            selectedIds = if (selected) selectedIds - item.id else selectedIds + item.id
                                                        },
                                                )
                                            }
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(9.dp),
                                                modifier = Modifier
                                                    .weight(1f)
                                                    .iosPressClickable {
                                                        expandedListRowId = if (expanded) null else item.id
                                                    },
                                            ) {
                                                AgentAvatarView(
                                                    name = item.agentName,
                                                    avatar = item.agentAvatar,
                                                    avatarSpec = item.agentAvatarSpec,
                                                    spaceId = state.spaceId,
                                                    deviceId = item.deviceId,
                                                    size = 28.dp,
                                                )
                                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                                    Text(item.title, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                                    Text("${item.badge} · ${item.agentName}", fontSize = 11.5.sp, color = colors.inkSecondary, maxLines = 1)
                                                }
                                            }
                                            if (item.canControl && !expanded) {
                                                Box(
                                                    contentAlignment = Alignment.Center,
                                                    modifier = Modifier
                                                        .size(28.dp)
                                                        .clip(CircleShape)
                                                        .background(colors.surfaceInset)
                                                        .iosPressClickable { triggerPrimary(item) },
                                                ) {
                                                    Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
                                                }
                                            }
                                        }
                                        if (expanded) {
                                            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                                            Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                                if (item.subtitle.isNotBlank()) {
                                                    Text(item.subtitle, fontSize = 13.sp, color = colors.inkSecondary, maxLines = 4)
                                                }
                                                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                                    Text(
                                                        text = L("标为已处理", "Clear"),
                                                        fontSize = 12.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.surface,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(999.dp))
                                                            .background(colors.inkPrimary)
                                                            .iosPressClickable { triggerPrimary(item) }
                                                            .padding(horizontal = 12.dp, vertical = 6.dp),
                                                    )
                                                    Text(
                                                        text = L("延后", "Snooze"),
                                                        fontSize = 12.sp,
                                                        fontWeight = FontWeight.Medium,
                                                        color = colors.inkPrimary,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(999.dp))
                                                            .background(colors.surfaceInset)
                                                            .iosPressClickable { snoozeTarget = SnoozeSheetTarget(title = item.title, items = listOf(item)) }
                                                            .padding(horizontal = 12.dp, vertical = 6.dp),
                                                    )
                                                    Text(
                                                        text = L("原会话", "Origin"),
                                                        fontSize = 12.sp,
                                                        color = colors.inkSecondary,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(999.dp))
                                                            .iosPressClickable { openOrigin(item) }
                                                            .padding(horizontal = 8.dp, vertical = 6.dp),
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }

            // Bottom Batch Selection Dock
            if (activeFilter != UnifiedPendingSheetFilter.SNOOZED && viewMode == UnifiedPendingMode.LIST && selectedCleanable.isNotEmpty()) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .padding(horizontal = 16.dp, vertical = 12.dp)
                        .fillMaxWidth()
                        .shadow(12.dp, RoundedCornerShape(999.dp))
                        .clip(RoundedCornerShape(999.dp))
                        .background(colors.surfaceElevated)
                        .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                        .padding(horizontal = 14.dp, vertical = 9.dp),
                ) {
                    Text(
                        text = L("已选 ${selectedCleanable.size}", "${selectedCleanable.size} selected"),
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                    )
                    Spacer(Modifier.weight(1f))
                    if (selectedHasTriage) {
                        Text(
                            text = L("采纳", "Accept"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.surface,
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.inkPrimary)
                                .iosPressClickable { batchClear(selectedCleanable, acceptTriage = true) }
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                        )
                    }
                    Text(
                        text = L("延后", "Snooze"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                snoozeTarget = SnoozeSheetTarget(
                                    title = L("批量延后 ${selectedCleanable.size} 项", "Snooze ${selectedCleanable.size} Items"),
                                    items = selectedCleanable,
                                )
                            }
                            .padding(horizontal = 11.dp, vertical = 6.dp),
                    )
                    Text(
                        text = L("清理", "Clear"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable { batchClear(selectedCleanable, acceptTriage = false) }
                            .padding(horizontal = 11.dp, vertical = 6.dp),
                    )
                }
            }
        }
    }

    // Multi-preset Snooze Dialog
    snoozeTarget?.let { target ->
        AlertDialog(
            onDismissRequest = { snoozeTarget = null },
            containerColor = colors.surface,
            title = { Text(target.title, fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    MasterSnoozePreset.entries.forEach { preset ->
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable {
                                    val untilMs = preset.targetMs()
                                    if (target.items.isNotEmpty()) {
                                        applySnooze(target.items, untilMs)
                                    }
                                    snoozeTarget = null
                                }
                                .padding(horizontal = 14.dp, vertical = 11.dp),
                        ) {
                            Text(preset.label, fontSize = 14.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                            Text(MasterDateFormat.shortDateTime(preset.targetMs()), fontSize = 12.sp, color = colors.inkTertiary)
                        }
                    }
                }
            },
            confirmButton = {},
            dismissButton = {
                TextButton(onClick = { snoozeTarget = null }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }
}

@Composable
private fun SheetFilterChip(
    label: String,
    count: Int,
    selected: Boolean,
    amber: Boolean,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        modifier = Modifier
            .clip(RoundedCornerShape(999.dp))
            .background(
                when {
                    selected -> colors.inkPrimary
                    amber -> colors.approvalAmberSoft
                    else -> colors.surface
                },
            )
            .border(
                width = 0.6.dp,
                color = when {
                    selected -> Color.Transparent
                    amber -> colors.approvalAmber.copy(alpha = 0.30f)
                    else -> colors.hairline
                },
                shape = RoundedCornerShape(999.dp),
            )
            .iosPressClickable { onClick() }
            .padding(horizontal = 11.dp, vertical = 6.dp),
    ) {
        if (amber) {
            Box(
                modifier = Modifier
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(if (selected) colors.surface else colors.approvalAmber),
            )
        }
        Text(
            text = label,
            fontSize = 12.5.sp,
            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            color = when {
                selected -> colors.surface
                amber -> colors.approvalAmber
                else -> colors.inkSecondary
            },
        )
        Text(
            text = "$count",
            fontSize = 11.5.sp,
            fontWeight = FontWeight.SemiBold,
            style = TabularNumberStyle,
            color = when {
                selected -> colors.surface.copy(alpha = 0.85f)
                amber -> colors.approvalAmber
                else -> colors.inkTertiary
            },
        )
    }
}

@Composable
private fun UnifiedPendingCard(
    store: LeverStore,
    state: LeverUiState,
    item: MasterAttentionItem,
    submitting: Boolean,
    armedDangerKey: String?,
    verdictOpen: Boolean,
    onArmDanger: (String?) -> Unit,
    onToggleVerdict: () -> Unit,
    onPrimary: () -> Unit,
    onSnooze: () -> Unit,
    onOpenOrigin: () -> Unit,
    onAskLever: () -> Unit,
    onSubmitting: (Boolean) -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    val disabled = !item.canControl || submitting

    Column(
        verticalArrangement = Arrangement.spacedBy(10.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(20.dp))
            .background(colors.surface)
            .border(
                width = 0.8.dp,
                color = if (item.isBlocker) colors.approvalAmber.copy(alpha = 0.42f) else colors.hairlineStrong,
                shape = RoundedCornerShape(20.dp),
            )
            .padding(14.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(9.dp)) {
            AgentAvatarView(
                name = item.agentName,
                avatar = item.agentAvatar,
                avatarSpec = item.agentAvatarSpec,
                spaceId = state.spaceId,
                deviceId = item.deviceId,
                size = 30.dp,
            )
            Column(modifier = Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(item.agentName, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary, maxLines = 1)
                    val (bg, fg) = when (item.badgeTone) {
                        MasterAttentionBadgeTone.ATTENTION -> colors.approvalAmberSoft to colors.approvalAmber
                        MasterAttentionBadgeTone.DANGER -> colors.unreadRed.copy(alpha = 0.12f) to colors.unreadRed
                        else -> colors.surfaceInset to colors.inkSecondary
                    }
                    Text(
                        text = item.badge,
                        fontSize = 10.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = fg,
                        modifier = Modifier.clip(RoundedCornerShape(999.dp)).background(bg).padding(horizontal = 7.dp, vertical = 2.dp),
                    )
                }
                if (item.timeText.isNotEmpty()) {
                    Text(item.timeText, fontSize = 11.sp, color = colors.inkTertiary)
                }
            }
        }

        when (val k = item.kind) {
            is MasterAttentionKind.Request -> {
                InteractiveRequestCard(
                    uploadStore = store, uploadDevice = k.item.deviceId,
                    request = k.item.request,
                    disabled = disabled,
                    onSubmitAnswer = { answer, allowRun ->
                        if (submitting) return@InteractiveRequestCard
                        onSubmitting(true)
                        store.markMasterOptimisticDismissed(item.id)
                        store.answerRequest(
                            deviceId = k.item.deviceId,
                            chatId = k.item.chatId,
                            isPrivate = k.item.isPrivate,
                            request = k.item.request,
                            answer = answer,
                            allowRun = allowRun,
                        ) { err ->
                            onSubmitting(false)
                            if (err != null) {
                                store.clearMasterOptimisticDismissed(item.id)
                                store.showBanner(err)
                            } else {
                                val lbl = if (allowRun) L("已批准本次运行", "Approved run") else L("已确认", "Confirmed")
                                store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, lbl)
                                store.showBanner(lbl)
                                scope.launch {
                                    delay(4000L)
                                    store.clearMasterOptimisticDismissed(item.id)
                                }
                            }
                        }
                    },
                )
            }

            is MasterAttentionKind.Script -> {
                Text(item.title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                if (item.subtitle.isNotBlank()) {
                    Text(item.subtitle, fontSize = 13.sp, color = colors.inkSecondary, maxLines = 4)
                }
                val opts = k.item.decision.options.orEmpty()
                if (opts.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        opts.forEach { opt ->
                            val isDanger = opt.style == "danger"
                            val key = "${item.id}:${opt.id}"
                            val armed = armedDangerKey == key
                            Box(
                                contentAlignment = Alignment.Center,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(11.dp))
                                    .background(if (isDanger) colors.unreadRed.copy(alpha = 0.12f) else colors.surfaceInset)
                                    .iosPressClickable(enabled = !disabled) {
                                        if (isDanger && !armed) {
                                            onArmDanger(key)
                                        } else {
                                            onArmDanger(null)
                                            onSubmitting(true)
                                            store.markMasterOptimisticDismissed(item.id)
                                            scope.launch {
                                                val res = store.answerScriptDecision(k.item.deviceId, k.item.decision.id, allow = true, selected = opt.id)
                                                onSubmitting(false)
                                                res.onSuccess {
                                                    store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, opt.label)
                                                    store.showBanner(L("已选择：${opt.label}", "Selected: ${opt.label}"))
                                                    delay(4000L)
                                                    store.clearMasterOptimisticDismissed(item.id)
                                                }.onFailure { err ->
                                                    store.clearMasterOptimisticDismissed(item.id)
                                                    store.showBanner(err.message ?: L("提交失败", "Failed"))
                                                }
                                            }
                                        }
                                    }
                                    .padding(vertical = 9.dp),
                            ) {
                                Text(
                                    text = if (armed) L("再次点击确认：${opt.label}", "Tap again: ${opt.label}") else opt.label,
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = if (isDanger) colors.unreadRed else colors.inkPrimary,
                                )
                            }
                        }
                    }
                } else {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.inkPrimary)
                                .iosPressClickable(enabled = !disabled) { onPrimary() }
                                .padding(vertical = 9.dp),
                        ) {
                            Text(L("允许", "Allow"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = colors.surface)
                        }
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.unreadRed.copy(alpha = 0.12f))
                                .iosPressClickable(enabled = !disabled) {
                                    onSubmitting(true)
                                    store.markMasterOptimisticDismissed(item.id)
                                    scope.launch {
                                        val res = store.answerScriptDecision(k.item.deviceId, k.item.decision.id, allow = false, selected = null)
                                        onSubmitting(false)
                                        res.onSuccess {
                                            store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, L("已拒绝", "Denied"))
                                            store.showBanner(L("已拒绝", "Denied"))
                                            delay(4000L)
                                            store.clearMasterOptimisticDismissed(item.id)
                                        }.onFailure { err ->
                                            store.clearMasterOptimisticDismissed(item.id)
                                            store.showBanner(err.message ?: L("操作失败", "Failed"))
                                        }
                                    }
                                }
                                .padding(vertical = 9.dp),
                        ) {
                            Text(L("拒绝", "Deny"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = colors.unreadRed)
                        }
                    }
                }
            }

            is MasterAttentionKind.AutomationRunItem -> {
                Text(item.title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                if (item.subtitle.isNotBlank()) {
                    Text(item.subtitle, fontSize = 13.sp, color = colors.inkSecondary, maxLines = 4)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.inkPrimary)
                            .iosPressClickable(enabled = !disabled) { onPrimary() }
                            .padding(vertical = 9.dp),
                    ) {
                        Text(
                            text = if (!k.run.workItemIds.isNullOrEmpty()) L("采纳提案", "Accept") else L("标为已阅", "Mark Read"),
                            fontSize = 13.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.surface,
                        )
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable(enabled = !disabled) { onSnooze() }
                            .padding(horizontal = 14.dp, vertical = 9.dp),
                    ) {
                        Text(L("延后", "Snooze"), fontSize = 13.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                    }
                }
            }

            is MasterAttentionKind.WorkTaskItem -> {
                Text(item.title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                if (item.subtitle.isNotBlank()) {
                    Text(item.subtitle, fontSize = 13.sp, color = colors.inkSecondary, maxLines = 4)
                }
                if (k.reason == WorkAttentionReason.TRIAGE) {
                    val preferredAgentId = remember(k.task, state.feedRows) {
                        store.worksStore.preferredAgentIdFor(k.task)
                    }
                    val preferredAgentName = remember(preferredAgentId, k.task.deviceId, state.feedRows) {
                        preferredAgentId?.let { aid ->
                            state.feedRows.firstOrNull { it.device.id == k.task.deviceId && it.agentId == aid }?.name
                        }
                    }
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Box(
                                contentAlignment = Alignment.Center,
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.inkPrimary)
                                    .iosPressClickable(enabled = !disabled) {
                                        val targetAid = preferredAgentId
                                        if (targetAid != null) {
                                            store.markMasterOptimisticDismissed(item.id)
                                            store.worksStore.dispatchTaskToAgent(
                                                deviceId = k.task.deviceId,
                                                taskId = k.task.taskId,
                                                agentId = targetAid,
                                                mode = "plan",
                                            )
                                            store.recordMasterResolved(item.id, item.domain, preferredAgentName ?: item.agentName, item.title, L("已派发出方案", "Plan dispatched"))
                                            scope.launch {
                                                delay(4000L)
                                                store.clearMasterOptimisticDismissed(item.id)
                                            }
                                        } else {
                                            onPrimary()
                                        }
                                    }
                                    .padding(vertical = 9.dp),
                            ) {
                                Text(
                                    text = if (preferredAgentName != null) {
                                        L("让 $preferredAgentName 出方案", "Plan with $preferredAgentName")
                                    } else {
                                        L("纳入需求列表", "Accept")
                                    },
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.surface,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            if (preferredAgentId != null) {
                                Box(
                                    contentAlignment = Alignment.Center,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable(enabled = !disabled) { onPrimary() }
                                        .padding(horizontal = 12.dp, vertical = 9.dp),
                                ) {
                                    Text(L("仅入列表", "Accept"), fontSize = 12.5.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                                }
                            }
                        }
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Box(
                                contentAlignment = Alignment.Center,
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.surfaceInset)
                                    .iosPressClickable(enabled = !disabled) { onSnooze() }
                                    .padding(vertical = 7.dp),
                            ) {
                                Text(L("延后", "Defer"), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                            }
                            Box(
                                contentAlignment = Alignment.Center,
                                modifier = Modifier
                                    .weight(1f)
                                    .clip(RoundedCornerShape(999.dp))
                                    .background(colors.unreadRedSoft)
                                    .iosPressClickable(enabled = !disabled) {
                                        store.markMasterOptimisticDismissed(item.id)
                                        store.worksStore.cancelIssue(k.task.deviceId, k.task.taskId)
                                        store.recordMasterResolved(item.id, item.domain, item.agentName, item.title, L("已取消", "Cancelled"))
                                        scope.launch {
                                            delay(4000L)
                                            store.clearMasterOptimisticDismissed(item.id)
                                        }
                                    }
                                    .padding(vertical = 7.dp),
                            ) {
                                Text(L("取消", "Cancel"), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = colors.unreadRed)
                            }
                        }
                    }
                } else {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.inkPrimary)
                                .iosPressClickable(enabled = !disabled) { onPrimary() }
                                .padding(vertical = 9.dp),
                        ) {
                            Text(
                                text = L("确认完成", "Mark Done"),
                                fontSize = 13.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.surface,
                            )
                        }
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable(enabled = !disabled) { onSnooze() }
                                .padding(horizontal = 14.dp, vertical = 9.dp),
                        ) {
                            Text(L("延后", "Snooze"), fontSize = 13.sp, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                        }
                    }
                }
            }
        }

        if (verdictOpen) {
            Column(
                verticalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surfaceInset)
                    .padding(11.dp),
            ) {
                Text(L("快速摘要", "Quick Context"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                Text(
                    text = "${item.deviceName} · ${item.agentName} · ${item.subtitle.ifBlank { item.title }}",
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                )
                Text(
                    text = L("交给 Lever 深度分析 ↗", "Ask Lever to Analyze ↗"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    modifier = Modifier.iosPressClickable { onAskLever() },
                )
            }
        }

        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
            modifier = Modifier.fillMaxWidth(),
        ) {
            Text(
                text = if (verdictOpen) L("收起速判", "Hide Context") else L("AI 速判", "Quick Context"),
                fontSize = 12.sp,
                fontWeight = FontWeight.Medium,
                color = colors.inkPrimary,
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfaceInset)
                    .iosPressClickable { onToggleVerdict() }
                    .padding(horizontal = 10.dp, vertical = 5.dp),
            )
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(3.dp),
                modifier = Modifier.iosPressClickable { onOpenOrigin() }.padding(horizontal = 6.dp, vertical = 4.dp),
            ) {
                Text(L("原会话", "Origin"), fontSize = 12.sp, color = colors.inkSecondary)
                Icon(Icons.AutoMirrored.Outlined.OpenInNew, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(13.dp))
            }
        }
    }
}
