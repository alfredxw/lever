package app.lever.mobile.ui.works

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch
import java.util.Calendar
import java.util.UUID

fun applyTaskViewFilter(
    tasks: List<UnifiedTaskItem>,
    viewDeviceId: String,
    view: TaskView,
    nowMs: Long = System.currentTimeMillis(),
): List<UnifiedTaskItem> {
    val statuses = view.filters.status.orEmpty().toSet()
    val projects = view.filters.project.orEmpty().toSet()
    val agents = view.filters.agent.orEmpty().toSet()
    val dueFilters = view.filters.due.orEmpty().toSet()

    val startOfToday = Calendar.getInstance().apply {
        timeInMillis = nowMs
        set(Calendar.HOUR_OF_DAY, 0)
        set(Calendar.MINUTE, 0)
        set(Calendar.SECOND, 0)
        set(Calendar.MILLISECOND, 0)
    }.timeInMillis
    val endOfToday = startOfToday + 24L * 3600L * 1000L
    val endOfWeek = startOfToday + 7L * 24L * 3600L * 1000L

    val filtered = tasks.filter { t ->
        if (t.deviceId != viewDeviceId) return@filter false
        if (statuses.isNotEmpty() && t.boardStatus !in statuses) return@filter false
        if (projects.isNotEmpty() && t.project.orEmpty() !in projects) return@filter false
        if (agents.isNotEmpty()) {
            val aid = t.assigneeAgentId ?: t.execution?.agentId ?: t.queue?.agentId ?: ""
            if (aid !in agents) return@filter false
        }
        if (dueFilters.isNotEmpty()) {
            val due = t.dueAt ?: 0L
            val ok = dueFilters.any { f ->
                when (f) {
                    "overdue" -> due in 1L until nowMs && !t.isCompletedOrClosed
                    "today" -> due in startOfToday until endOfToday
                    "week" -> due in startOfToday until endOfWeek
                    "none" -> due <= 0L && t.dueDate.isNullOrBlank()
                    else -> true
                }
            }
            if (!ok) return@filter false
        }
        true
    }

    return when (view.sort) {
        "deadline" -> filtered.sortedWith(compareBy<UnifiedTaskItem> { (it.dueAt ?: Long.MAX_VALUE).let { d -> if (d <= 0L) Long.MAX_VALUE else d } }.thenByDescending { it.createdAt })
        "priority" -> filtered.sortedWith(compareBy<UnifiedTaskItem> { priorityRank(it.priority) }.thenByDescending { it.createdAt })
        else -> filtered
    }
}

private fun priorityRank(priority: String?): Int = when (priority?.trim()?.lowercase()) {
    "urgent" -> 0
    "high" -> 1
    "medium" -> 2
    "low" -> 3
    else -> 4
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AgentTaskQueueSheet(
    store: LeverStore,
    state: LeverUiState,
    worksStore: WorksStore,
    deviceFilter: String?,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    val worksState by worksStore.state.collectAsState()

    val rows = remember(state.feedRows, deviceFilter) {
        state.feedRows.filter { deviceFilter == null || it.device.id == deviceFilter }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.80f)
                .padding(horizontal = 16.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("Agent 任务队列控制", "Agent Task Queues"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                TextButton(onClick = onDismiss) { Text(L("完成", "Done"), color = colors.inkPrimary) }
            }

            if (rows.isEmpty()) {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    Text(L("暂无可用 Agent", "No agents available"), color = colors.inkTertiary)
                }
            } else {
                LazyColumn(
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                    modifier = Modifier.weight(1f),
                ) {
                    items(rows, key = { "${it.device.id}:${it.agentId}" }) { row ->
                        val snap = worksState.worksByDevice[row.device.id]
                        val currentCfg = snap?.agentQueues?.get(row.agentId)
                        val queuedCount = snap?.issues.orEmpty().count { it.queue?.agentId == row.agentId }
                        val canManage = row.device.online && !row.device.draining && row.device.node?.accessLevel == "admin"

                        var paused by remember(row.device.id, row.agentId, currentCfg?.taskQueuePaused) {
                            mutableStateOf(currentCfg?.taskQueuePaused == true)
                        }
                        var concurrency by remember(row.device.id, row.agentId, currentCfg?.taskConcurrency) {
                            mutableIntStateOf((currentCfg?.taskConcurrency ?: 1).coerceIn(1, 4))
                        }
                        var intervalMins by remember(row.device.id, row.agentId, currentCfg?.taskStartIntervalMinutes) {
                            mutableIntStateOf(currentCfg?.taskStartIntervalMinutes ?: 0)
                        }
                        var busy by remember { mutableStateOf(false) }

                        fun applyUpdate(nextConc: Int, nextInt: Int, nextPaused: Boolean) {
                            if (!canManage || busy) return
                            concurrency = nextConc
                            intervalMins = nextInt
                            paused = nextPaused
                            busy = true
                            scope.launch {
                                worksStore.updateAgentTaskQueue(row.device.id, row.agentId, nextConc, nextInt, nextPaused)
                                    .onFailure { err -> store.showBanner(err.message ?: L("更新队列失败", "Failed to update queue")) }
                                busy = false
                            }
                        }

                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(colors.surface)
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                            ) {
                                AgentAvatarView(
                                    name = row.name,
                                    avatar = row.avatar,
                                    avatarSpec = row.avatarSpec,
                                    spaceId = state.spaceId,
                                    deviceId = row.device.id,
                                    imageLoader = store.imagePipeline.imageLoader,
                                    size = 34.dp,
                                )
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(row.name, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    Text(
                                        L("排队中 $queuedCount 项 · ${row.device.name}", "$queuedCount queued · ${row.device.name}"),
                                        fontSize = 11.5.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                    Text(
                                        if (paused) L("已暂停", "Paused") else L("运行中", "Active"),
                                        fontSize = 11.5.sp,
                                        color = if (paused) colors.approvalAmber else colors.runningEmerald,
                                    )
                                    Switch(
                                        checked = !paused,
                                        enabled = canManage && !busy,
                                        onCheckedChange = { active -> applyUpdate(concurrency, intervalMins, !active) },
                                    )
                                }
                            }

                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                modifier = Modifier.horizontalScroll(rememberScrollState()),
                            ) {
                                Text(L("并发", "Parallel"), fontSize = 11.5.sp, color = colors.inkSecondary)
                                listOf(1, 2, 3, 4).forEach { n ->
                                    val picked = concurrency == n
                                    Text(
                                        text = "$n",
                                        fontSize = 11.5.sp,
                                        fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                        color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                            .iosPressClickable(enabled = canManage && !busy) { applyUpdate(n, intervalMins, paused) }
                                            .padding(horizontal = 9.dp, vertical = 4.dp),
                                    )
                                }
                                Spacer(Modifier.width(6.dp))
                                Text(L("启动间隔", "Cooldown"), fontSize = 11.5.sp, color = colors.inkSecondary)
                                listOf(0, 1, 5, 15, 30).forEach { mins ->
                                    val picked = intervalMins == mins
                                    Text(
                                        text = if (mins == 0) L("无", "0m") else "${mins}m",
                                        fontSize = 11.5.sp,
                                        fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                        color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(if (picked) colors.userBubbleBg else colors.surfaceInset)
                                            .iosPressClickable(enabled = canManage && !busy) { applyUpdate(concurrency, mins, paused) }
                                            .padding(horizontal = 8.dp, vertical = 4.dp),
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

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SavedViewEditorSheet(
    hosts: List<DeviceInfo>,
    initialDeviceId: String,
    existingView: TaskView? = null,
    agentsForDevice: (String) -> List<AgentFeedRow>,
    onDismiss: () -> Unit,
    onSave: (deviceId: String, view: TaskView) -> Unit,
    onDelete: ((deviceId: String, view: TaskView) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    var deviceId by remember(initialDeviceId) { mutableStateOf(initialDeviceId) }
    var name by remember(existingView?.id) { mutableStateOf(existingView?.name.orEmpty()) }
    var group by remember(existingView?.id) { mutableStateOf(existingView?.group?.ifBlank { "status" } ?: "status") }
    var sort by remember(existingView?.id) { mutableStateOf(existingView?.sort.orEmpty()) }
    var selectedStatuses by remember(existingView?.id) { mutableStateOf(existingView?.filters?.status.orEmpty().toSet()) }
    var selectedDue by remember(existingView?.id) { mutableStateOf(existingView?.filters?.due.orEmpty().toSet()) }
    var selectedAgents by remember(existingView?.id) { mutableStateOf(existingView?.filters?.agent.orEmpty().toSet()) }

    val deviceAgents = remember(deviceId) { agentsForDevice(deviceId) }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.surface,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(
                if (existingView == null) L("新建自定义视图", "New Saved View") else L("编辑视图", "Edit Saved View"),
                style = MaterialTheme.typography.titleMedium,
                color = colors.inkPrimary,
            )

            if (existingView == null && hosts.size > 1) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    hosts.forEach { h ->
                        FilterChip(
                            selected = h.id == deviceId,
                            onClick = { deviceId = h.id },
                            label = { Text(h.name.ifBlank { h.id }) },
                        )
                    }
                }
            }

            OutlinedTextField(
                value = name,
                onValueChange = { name = it },
                label = { Text(L("视图名称", "View Name")) },
                placeholder = { Text(L("例如：本周紧急待办", "e.g. Urgent This Week")) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(12.dp),
            )

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("排序方式", "Sort By"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "" to L("默认", "Default"),
                        "deadline" to L("按截止日期", "Deadline"),
                        "priority" to L("按优先级", "Priority"),
                    ).forEach { (k, lbl) ->
                        FilterChip(selected = sort == k, onClick = { sort = k }, label = { Text(lbl) })
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("分组依据（同步至桌面端）", "Grouping (Synced to Desktop)"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "status" to L("按状态", "Status"),
                        "project" to L("按项目", "Project"),
                        "agent" to L("按 Agent", "Agent"),
                    ).forEach { (k, lbl) ->
                        FilterChip(selected = group == k, onClick = { group = k }, label = { Text(lbl) })
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("按状态筛选（留空表示全部）", "Status Filter (empty = all)"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "triage" to L("待确认", "Triage"),
                        "todo" to L("待办", "To-Do"),
                        "queued" to L("排队中", "Queued"),
                        "running" to L("执行中", "Running"),
                        "attention" to L("需处理", "Attention"),
                        "review" to L("待验收", "Review"),
                        "done" to L("已完成", "Done"),
                    ).forEach { (k, lbl) ->
                        val picked = k in selectedStatuses
                        FilterChip(
                            selected = picked,
                            onClick = { selectedStatuses = if (picked) selectedStatuses - k else selectedStatuses + k },
                            label = { Text(lbl) },
                        )
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("按截止时间筛选", "Deadline Filter"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    listOf(
                        "overdue" to L("已逾期", "Overdue"),
                        "today" to L("今天到期", "Due Today"),
                        "week" to L("7 天内", "Within 7d"),
                        "none" to L("无截止日期", "No Deadline"),
                    ).forEach { (k, lbl) ->
                        val picked = k in selectedDue
                        FilterChip(
                            selected = picked,
                            onClick = { selectedDue = if (picked) selectedDue - k else selectedDue + k },
                            label = { Text(lbl) },
                        )
                    }
                }
            }

            if (deviceAgents.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("按负责 Agent 筛选", "Agent Filter"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        deviceAgents.forEach { a ->
                            val picked = a.agentId in selectedAgents
                            FilterChip(
                                selected = picked,
                                onClick = { selectedAgents = if (picked) selectedAgents - a.agentId else selectedAgents + a.agentId },
                                label = { Text(a.name) },
                            )
                        }
                    }
                }
            }

            Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                Button(
                    onClick = {
                        val viewObj = TaskView(
                            id = existingView?.id ?: UUID.randomUUID().toString().lowercase(),
                            name = name.trim(),
                            group = group,
                            sort = sort.ifBlank { null },
                            filters = (existingView?.filters ?: TaskViewFilters()).copy(
                                status = selectedStatuses.toList().takeIf { it.isNotEmpty() },
                                due = selectedDue.toList().takeIf { it.isNotEmpty() },
                                agent = selectedAgents.toList().takeIf { it.isNotEmpty() },
                            ),
                            quickFilter = existingView?.quickFilter,
                            revision = existingView?.revision ?: 0L,
                        )
                        onSave(deviceId, viewObj)
                    },
                    enabled = name.isNotBlank(),
                    modifier = Modifier.weight(1f).height(46.dp),
                    shape = RoundedCornerShape(12.dp),
                ) {
                    Text(L("保存视图", "Save View"))
                }
                if (existingView != null && onDelete != null) {
                    OutlinedButton(
                        onClick = { onDelete(deviceId, existingView) },
                        modifier = Modifier.height(46.dp),
                        shape = RoundedCornerShape(12.dp),
                        colors = ButtonDefaults.outlinedButtonColors(contentColor = colors.unreadRed),
                    ) {
                        Text(L("删除", "Delete"))
                    }
                }
            }
        }
    }
}
