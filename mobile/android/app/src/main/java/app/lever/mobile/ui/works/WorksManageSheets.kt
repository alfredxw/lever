package app.lever.mobile.ui.works

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.theme.LeverTheme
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
            val aid = t.assigneeAgentId ?: t.execution?.agentId ?: ""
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
