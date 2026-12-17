package app.lever.mobile.ui.works

import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.Article
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.automirrored.outlined.PlaylistPlay
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.WorksIssueApi
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Locale

private enum class WorksSubTab {
    INBOX,
    ACTIVE,
    NOTES,
    SOURCES;

    val label: String
        get() = when (this) {
            INBOX -> L("待办", "To-Do")
            ACTIVE -> L("进行中", "Active")
            NOTES -> L("笔记", "Notes")
            SOURCES -> L("任务源", "Sources")
        }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun WorksScreen(
    store: LeverStore,
    state: LeverUiState,
    worksStore: WorksStore,
    onOpenNote: (deviceId: String, noteId: String) -> Unit,
    onOpenPending: ((MasterAttentionFilter) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val worksState by worksStore.state.collectAsState()

    var activeTab by remember { mutableStateOf(WorksSubTab.INBOX) }
    var searchQuery by remember { mutableStateOf("") }
    var showCreateTask by remember { mutableStateOf(false) }
    var showCreateNote by remember { mutableStateOf(false) }
    var showQueueSheet by remember { mutableStateOf(false) }
    var editingViewTarget by remember { mutableStateOf<Pair<String, TaskView?>?>(null) }
    var selectedViewKey by remember { mutableStateOf<Pair<String, String>?>(null) } // deviceId to viewId
    var batchMode by remember { mutableStateOf(false) }
    var batchSelectedIds by remember { mutableStateOf<Set<String>>(emptySet()) } // compositeIds
    var noteStateFilter by remember { mutableStateOf("active") } // active | archived | deleted
    var removingSourceTarget by remember { mutableStateOf<Pair<String, TaskSource>?>(null) }
    var selectedTask by remember { mutableStateOf<UnifiedTaskItem?>(null) }

    val deviceFilter = remember(worksState.worksDeviceFilter, state.hostDevices) {
        worksState.worksDeviceFilter?.takeIf { id -> state.hostDevices.any { it.id == id } }
    }
    val agentNamesByKey = remember(state.feedRows) {
        state.feedRows.associate { "${it.device.id}:${it.agentId}" to it.name }
    }
    val allSavedViews = remember(worksState.worksByDevice, deviceFilter) {
        buildList {
            for ((devId, snap) in worksState.worksByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                snap.views.forEach { v -> add(devId to v) }
            }
        }
    }
    val activeSavedView = remember(allSavedViews, selectedViewKey) {
        selectedViewKey?.let { (devId, vid) ->
            allSavedViews.firstOrNull { it.first == devId && it.second.id == vid }
        }
    }
    val filteredTasks = remember(worksState.unifiedTasks, deviceFilter, searchQuery, activeTab, activeSavedView) {
        val base = worksState.unifiedTasks.filter { t ->
            (deviceFilter == null || t.deviceId == deviceFilter) &&
                (searchQuery.isBlank() ||
                    t.title.contains(searchQuery, ignoreCase = true) ||
                    t.project.orEmpty().contains(searchQuery, ignoreCase = true) ||
                    t.localNote.orEmpty().contains(searchQuery, ignoreCase = true) ||
                    t.externalRef.orEmpty().contains(searchQuery, ignoreCase = true)) &&
                when (activeTab) {
                    WorksSubTab.ACTIVE -> t.isActiveExecution || t.isQueued || t.needsAttention
                    else -> true
                }
        }
        if (activeSavedView != null) {
            applyTaskViewFilter(base, activeSavedView.first, activeSavedView.second)
        } else {
            base
        }
    }

    var ftsMatchedNotes by remember { mutableStateOf<Set<Pair<String, String>>>(emptySet()) }
    LaunchedEffect(searchQuery, activeTab) {
        val trimmed = searchQuery.trim()
        if (trimmed.isEmpty() || activeTab != WorksSubTab.NOTES) {
            ftsMatchedNotes = emptySet()
            return@LaunchedEffect
        }
        delay(120L)
        ftsMatchedNotes = withContext(Dispatchers.IO) {
            runCatching { store.db.searchNotes(trimmed).toSet() }.getOrDefault(emptySet())
        }
    }

    val allNotes = remember(worksState.worksByDevice, deviceFilter, searchQuery, ftsMatchedNotes, noteStateFilter) {
        val trimmed = searchQuery.trim()
        buildList {
            for ((devId, snap) in worksState.worksByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.notes.filter { n ->
                    when (noteStateFilter) {
                        "archived" -> n.state == "archived"
                        "deleted" -> n.state == "deleted"
                        else -> n.state != "archived" && n.state != "deleted"
                    }
                }.forEach { n ->
                    val matchesMeta = trimmed.isEmpty() ||
                        n.title.contains(trimmed, ignoreCase = true) ||
                        n.project.orEmpty().contains(trimmed, ignoreCase = true)
                    val matchesFts = trimmed.isNotEmpty() && (devId to n.id) in ftsMatchedNotes
                    if (matchesMeta || matchesFts) {
                        add(Triple(devId, devName, n))
                    }
                }
            }
        }.sortedByDescending { it.third.updatedAt ?: 0L }
    }

    val allSources = remember(worksState.worksByDevice, deviceFilter) {
        buildList {
            for ((devId, snap) in worksState.worksByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.sources.forEach { src -> add(Triple(devId, devName, src)) }
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas),
    ) {
        // Header
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(L("工作", "Works"), style = MaterialTheme.typography.headlineSmall, color = colors.inkPrimary)
                val pendingWorksCount = remember(
                    state.devices,
                    state.feedRows,
                    worksState.automationsByDevice,
                    worksState.unifiedTasks,
                    deviceFilter,
                    state.masterOptimisticDismissedIds,
                    state.masterSnoozedAutomationsMs,
                ) {
                    MasterAttentionProjector.project(
                        devices = state.devices,
                        feedRows = state.feedRows,
                        pendingRequests = state.pendingAttentionRequests,
                        pendingScripts = state.pendingScriptDecisions,
                        automationsByDevice = worksState.automationsByDevice,
                        unifiedTasks = worksState.unifiedTasks,
                        includedDeviceIds = deviceFilter?.let { setOf(it) },
                        dismissedIds = state.masterOptimisticDismissedIds,
                        snoozedAutomationUntilMs = state.masterSnoozedAutomationsMs,
                    ).worksCount
                }
                if (pendingWorksCount > 0 && onOpenPending != null) {
                    Text(
                        text = L("$pendingWorksCount 待处理 ›", "$pendingWorksCount pending ›"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenPending(MasterAttentionFilter.WORKS)
                            }
                            .padding(horizontal = 9.dp, vertical = 3.dp),
                    )
                }
                if (worksState.pendingChangesCount > 0) {
                    Text(
                        text = L("${worksState.pendingChangesCount} 待同步", "${worksState.pendingChangesCount} pending"),
                        fontSize = 11.sp,
                        color = colors.approvalAmber,
                        modifier = Modifier
                            .clip(RoundedCornerShape(9.dp))
                            .background(colors.approvalAmberSoft)
                            .padding(horizontal = 7.dp, vertical = 2.dp),
                    )
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (activeTab == WorksSubTab.INBOX || activeTab == WorksSubTab.ACTIVE) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(if (batchMode) colors.userBubbleBg else colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                batchMode = !batchMode
                                if (!batchMode) batchSelectedIds = emptySet()
                            },
                    ) {
                        Icon(
                            Icons.Outlined.Checklist,
                            contentDescription = L("批量操作", "Batch select"),
                            tint = if (batchMode) colors.userBubbleInk else colors.inkPrimary,
                            modifier = Modifier.size(19.dp),
                        )
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                showQueueSheet = true
                            },
                    ) {
                        Icon(
                            Icons.AutoMirrored.Outlined.PlaylistPlay,
                            contentDescription = L("Agent 队列控制", "Agent queues"),
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(20.dp),
                        )
                    }
                }
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(36.dp)
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            if (activeTab == WorksSubTab.NOTES) showCreateNote = true else showCreateTask = true
                        },
                ) {
                    Icon(Icons.Outlined.Add, contentDescription = L("新建", "New"), tint = colors.inkPrimary, modifier = Modifier.size(20.dp))
                }
            }
        }

        // Sub-Tab Segmented Control
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 4.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(colors.surfaceInset)
                .padding(3.dp),
        ) {
            WorksSubTab.entries.forEach { tab ->
                val picked = activeTab == tab
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .weight(1f)
                        .clip(RoundedCornerShape(9.dp))
                        .background(if (picked) colors.segmentedThumb else Color.Transparent)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            activeTab = tab
                        }
                        .padding(vertical = 7.dp),
                ) {
                    Text(
                        text = tab.label,
                        fontSize = 13.sp,
                        fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                        color = if (picked) colors.inkPrimary else colors.inkSecondary,
                    )
                }
            }
        }

        // Cross-device Filter Pills (hidden when single device)
        if (state.hostDevices.size > 1) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                SmallFilterChip(L("全部设备", "All Devices"), deviceFilter == null) { worksStore.selectWorksDeviceFilter(null) }
                state.hostDevices.forEach { dev ->
                    SmallFilterChip(dev.name.ifBlank { dev.id }, deviceFilter == dev.id) { worksStore.selectWorksDeviceFilter(dev.id) }
                }
            }
        }

        // Compact Search Bar
        OutlinedTextField(
            value = searchQuery,
            onValueChange = { searchQuery = it },
            placeholder = { Text(L("筛选任务或笔记…", "Filter tasks or notes…"), color = colors.inkTertiary, fontSize = 13.5.sp) },
            leadingIcon = { Icon(Icons.Outlined.Search, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp)) },
            singleLine = true,
            shape = RoundedCornerShape(12.dp),
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
            colors = OutlinedTextFieldDefaults.colors(
                focusedBorderColor = colors.inkPrimary,
                unfocusedBorderColor = colors.hairline,
                focusedContainerColor = colors.surface,
                unfocusedContainerColor = colors.surface,
                focusedTextColor = colors.inkPrimary,
                unfocusedTextColor = colors.inkPrimary,
            ),
        )

        // Saved Views Strip (for INBOX / ACTIVE) or Note State Filter (for NOTES)
        if (activeTab == WorksSubTab.INBOX || activeTab == WorksSubTab.ACTIVE) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                SmallFilterChip(L("全部视图", "All"), selectedViewKey == null) {
                    selectedViewKey = null
                }
                allSavedViews.forEach { (devId, tv) ->
                    val picked = selectedViewKey == (devId to tv.id)
                    SmallFilterChip(tv.name.ifBlank { tv.id }, picked) {
                        selectedViewKey = if (picked) null else (devId to tv.id)
                    }
                }
                if (activeSavedView != null) {
                    Text(
                        text = L("编辑视图", "Edit"),
                        fontSize = 11.5.sp,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                editingViewTarget = activeSavedView.first to activeSavedView.second
                            }
                            .padding(horizontal = 9.dp, vertical = 5.dp),
                    )
                }
                val defaultDev = deviceFilter ?: state.hostDevices.firstOrNull()?.id
                if (defaultDev != null) {
                    Text(
                        text = L("+ 视图", "+ View"),
                        fontSize = 11.5.sp,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                editingViewTarget = defaultDev to null
                            }
                            .padding(horizontal = 9.dp, vertical = 5.dp),
                    )
                }
            }
        } else if (activeTab == WorksSubTab.NOTES) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                listOf(
                    "active" to L("活跃", "Active"),
                    "archived" to L("已归档", "Archived"),
                    "deleted" to L("回收站", "Trash"),
                ).forEach { (k, lbl) ->
                    SmallFilterChip(lbl, noteStateFilter == k) { noteStateFilter = k }
                }
            }
        }

        PullToRefreshBox(
            isRefreshing = worksState.isSyncing,
            onRefresh = { worksStore.refreshAll(silent = false) },
            modifier = Modifier.weight(1f),
        ) {
            when (activeTab) {
                WorksSubTab.INBOX, WorksSubTab.ACTIVE -> {
                    if (filteredTasks.isEmpty()) {
                        EmptyWorksPlaceholder(
                            icon = Icons.Outlined.Checklist,
                            title = if (activeTab == WorksSubTab.ACTIVE) L("当前没有进行中的任务", "No active tasks") else L("暂无待办任务", "No tasks yet"),
                            subtitle = L("点击右上角 + 可快速创建任务，离线修改也会自动排队同步。", "Tap + in the top right to create a task. Offline edits sync automatically."),
                        )
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            items(filteredTasks, key = { it.compositeId }) { task ->
                                val assigneeName = task.assigneeAgentId?.let { agentNamesByKey["${task.deviceId}:$it"] }
                                val isBatchSelected = task.compositeId in batchSelectedIds
                                TaskRowCard(
                                    task = task,
                                    assigneeName = assigneeName,
                                    showDevice = state.hostDevices.size > 1,
                                    selectionMode = batchMode,
                                    isSelected = isBatchSelected,
                                    onToggleDone = {
                                        if (batchMode) {
                                            batchSelectedIds = if (isBatchSelected) batchSelectedIds - task.compositeId else batchSelectedIds + task.compositeId
                                        } else {
                                            LeverHaptics.confirm(view)
                                            worksStore.toggleTaskDone(task)
                                        }
                                    },
                                    onClick = {
                                        if (batchMode) {
                                            batchSelectedIds = if (isBatchSelected) batchSelectedIds - task.compositeId else batchSelectedIds + task.compositeId
                                        } else {
                                            selectedTask = task
                                        }
                                    },
                                    onJumpToExecution = if (batchMode) null else task.execution?.let { exec ->
                                        {
                                            store.openChat(
                                                ChatRoute(
                                                    deviceId = task.deviceId,
                                                    agentId = exec.agentId,
                                                    chatId = exec.chatId,
                                                    initialTopicId = if (exec.topic == true) exec.sessionId else null,
                                                ),
                                            )
                                        }
                                    },
                                )
                            }
                            item { Spacer(Modifier.height(16.dp)) }
                        }
                    }
                }

                WorksSubTab.NOTES -> {
                    if (allNotes.isEmpty()) {
                        EmptyWorksPlaceholder(
                            icon = Icons.Outlined.Description,
                            title = when (noteStateFilter) {
                                "archived" -> L("暂无已归档笔记", "No archived notes")
                                "deleted" -> L("回收站为空", "Trash is empty")
                                else -> L("暂无工作笔记", "No notes yet")
                            },
                            subtitle = L("点击右上角 + 创建富文本或 Markdown 笔记，与桌面端三方合并无损互通。", "Tap + in the top right to create a rich-text or Markdown note synced losslessly with Desktop."),
                        )
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            items(allNotes, key = { "${it.first}:${it.third.id}" }) { (devId, devName, note) ->
                                val hasLocalDraft = worksState.noteDrafts.containsKey("$devId|${note.id}")
                                var noteMenuExpanded by remember(devId, note.id) { mutableStateOf(false) }
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            onOpenNote(devId, note.id)
                                        }
                                        .padding(horizontal = 14.dp, vertical = 12.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    Icon(
                                        imageVector = Icons.AutoMirrored.Outlined.Article,
                                        contentDescription = null,
                                        tint = colors.inkSecondary,
                                        modifier = Modifier.size(20.dp),
                                    )
                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            Text(
                                                text = note.title.ifBlank { L("未命名笔记", "Untitled Note") },
                                                style = MaterialTheme.typography.titleSmall,
                                                color = colors.inkPrimary,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                            if (hasLocalDraft) {
                                                Text(L("未同步", "Unsynced"), fontSize = 10.sp, color = colors.approvalAmber)
                                            }
                                        }
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            note.project?.takeIf { it.isNotBlank() }?.let { proj ->
                                                Text(proj, fontSize = 11.5.sp, color = colors.inkSecondary)
                                            }
                                            note.taskStats?.takeIf { it.total > 0 }?.let { stats ->
                                                Text(
                                                    L("${stats.done}/${stats.total} 待办", "${stats.done}/${stats.total} tasks"),
                                                    fontSize = 11.sp,
                                                    color = if (stats.hasActiveWork) colors.runningEmerald else colors.inkTertiary,
                                                    style = TabularNumberStyle,
                                                )
                                            }
                                            if (state.hostDevices.size > 1) {
                                                Text(devName, fontSize = 11.sp, color = colors.inkTertiary)
                                            }
                                        }
                                    }
                                    Box {
                                        IconButton(
                                            onClick = { noteMenuExpanded = true },
                                            modifier = Modifier.size(28.dp),
                                        ) {
                                            Icon(Icons.Outlined.MoreVert, contentDescription = L("更多", "More"), tint = colors.inkTertiary, modifier = Modifier.size(17.dp))
                                        }
                                        DropdownMenu(
                                            expanded = noteMenuExpanded,
                                            onDismissRequest = { noteMenuExpanded = false },
                                            containerColor = colors.surface,
                                        ) {
                                            if (note.state == "archived" || note.state == "deleted") {
                                                DropdownMenuItem(
                                                    text = { Text(L("恢复为活跃", "Restore to Active"), color = colors.inkPrimary) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.setNoteState(devId, note.id, "active")
                                                    },
                                                )
                                            }
                                            if (note.state != "archived") {
                                                DropdownMenuItem(
                                                    text = { Text(L("归档", "Archive"), color = colors.inkPrimary) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.setNoteState(devId, note.id, "archived")
                                                    },
                                                )
                                            }
                                            if (note.state != "deleted") {
                                                DropdownMenuItem(
                                                    text = { Text(L("移入回收站", "Move to Trash"), color = colors.unreadRed) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.setNoteState(devId, note.id, "deleted")
                                                    },
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                            item { Spacer(Modifier.height(16.dp)) }
                        }
                    }
                }

                WorksSubTab.SOURCES -> {
                    if (allSources.isEmpty()) {
                        EmptyWorksPlaceholder(
                            icon = Icons.Outlined.Sync,
                            title = L("未配置外部任务源", "No external task sources"),
                            subtitle = L("在桌面端 Lever 绑定外部任务源后，可在此管理启停、接收模式与同步。", "Connect external task sources in Lever Desktop to manage sync, intake mode, and status here."),
                        )
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            items(allSources, key = { "${it.first}:${it.third.id}" }) { (devId, devName, src) ->
                                val dev = store.deviceById(devId)
                                val canManage = dev?.online == true && !dev.draining && dev.node?.accessLevel == "admin"
                                val devAgents = state.feedRows.filter { it.device.id == devId }
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                        .padding(14.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Column(modifier = Modifier.weight(1f).padding(end = 8.dp)) {
                                            Text(src.name.ifBlank { src.id }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                                            if (state.hostDevices.size > 1) {
                                                Text(devName, fontSize = 11.sp, color = colors.inkTertiary)
                                            }
                                        }
                                        Switch(
                                            checked = src.enabled,
                                            enabled = canManage,
                                            onCheckedChange = { want ->
                                                worksStore.updateTaskSource(devId, src.id, enabled = want)
                                            },
                                        )
                                    }
                                    src.summary?.takeIf { it.isNotBlank() }?.let {
                                        Text(it, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary)
                                    }
                                    src.error?.takeIf { it.isNotBlank() }?.let {
                                        Text(it, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                                    }
                                    if (canManage) {
                                        Row(
                                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            Text(L("接收", "Intake"), fontSize = 11.5.sp, color = colors.inkTertiary)
                                            listOf(
                                                "triage" to L("待确认", "Triage"),
                                                "todo" to L("直接待办", "To-Do"),
                                                "auto_assign" to L("自动分派", "Auto Assign"),
                                            ).forEach { (modeKey, modeLbl) ->
                                                SmallFilterChip(modeLbl, (src.intakeMode ?: "triage") == modeKey) {
                                                    worksStore.updateTaskSource(devId, src.id, intakeMode = modeKey)
                                                }
                                            }
                                        }
                                        if (devAgents.isNotEmpty()) {
                                            Row(
                                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                modifier = Modifier.horizontalScroll(rememberScrollState()),
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                Text(L("默认 Agent", "Default Agent"), fontSize = 11.5.sp, color = colors.inkTertiary)
                                                SmallFilterChip(L("无", "None"), src.defaultAgentId.isNullOrBlank()) {
                                                    worksStore.updateTaskSource(devId, src.id, defaultAgentId = "")
                                                }
                                                devAgents.forEach { a ->
                                                    SmallFilterChip(a.name, src.defaultAgentId == a.agentId) {
                                                        worksStore.updateTaskSource(devId, src.id, defaultAgentId = a.agentId)
                                                    }
                                                }
                                            }
                                        }
                                        Row(
                                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            OutlinedButton(
                                                onClick = { worksStore.syncTaskSource(devId, src.id) },
                                                shape = RoundedCornerShape(10.dp),
                                                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                            ) {
                                                Icon(Icons.Outlined.Sync, contentDescription = null, modifier = Modifier.size(15.dp))
                                                Spacer(Modifier.width(4.dp))
                                                Text(if (src.syncPending) L("同步中…", "Syncing…") else L("立即同步", "Sync Now"), fontSize = 12.sp)
                                            }
                                            TextButton(
                                                onClick = { removingSourceTarget = devId to src },
                                                contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                                            ) {
                                                Text(L("移除", "Remove"), color = colors.unreadRed, fontSize = 12.sp)
                                            }
                                        }
                                    }
                                }
                            }
                            item { Spacer(Modifier.height(16.dp)) }
                        }
                    }
                }
            }
        }

        // Batch Action Bar
        if (batchMode && (activeTab == WorksSubTab.INBOX || activeTab == WorksSubTab.ACTIVE)) {
            val selectedItems = filteredTasks.filter { it.compositeId in batchSelectedIds }
            fun runBatch(action: String) {
                selectedItems.groupBy { it.deviceId }.forEach { (devId, list) ->
                    worksStore.batchUpdateIssues(devId, list.map { it.taskId }, action)
                }
                batchSelectedIds = emptySet()
                batchMode = false
            }
            Surface(
                color = colors.surface,
                tonalElevation = 2.dp,
                modifier = Modifier.fillMaxWidth().border(0.5.dp, colors.hairline),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState())
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        L("已选 ${selectedItems.size} 项", "${selectedItems.size} selected"),
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                    )
                    if (selectedItems.isNotEmpty()) {
                        SmallFilterChip(L("采纳", "Accept"), false) { runBatch("accept") }
                        SmallFilterChip(L("完成", "Done"), false) { runBatch("done") }
                        SmallFilterChip(L("归档", "Archive"), false) { runBatch("archive") }
                        Text(
                            text = L("删除", "Delete"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.unreadRed,
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .background(colors.unreadRedSoft)
                                .iosPressClickable { runBatch("delete") }
                                .padding(horizontal = 11.dp, vertical = 5.dp),
                        )
                    }
                    TextButton(
                        onClick = {
                            batchMode = false
                            batchSelectedIds = emptySet()
                        },
                        contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                    ) {
                        Text(L("退出", "Cancel"), fontSize = 12.sp, color = colors.inkSecondary)
                    }
                }
            }
        }
    }

    // Create WorkItem Modal
    if (showCreateTask) {
        val defaultDeviceId = deviceFilter ?: state.hostDevices.firstOrNull()?.id
        if (defaultDeviceId != null) {
            CreateWorkItemModal(
                hosts = state.hostDevices,
                initialDeviceId = defaultDeviceId,
                onDismiss = { showCreateTask = false },
                onCreate = { devId, title, body, proj, prio ->
                    worksStore.createWorkItem(devId, title, body, proj, prio)
                    showCreateTask = false
                },
            )
        } else {
            showCreateTask = false
        }
    }

    // Create Note Modal
    if (showCreateNote) {
        val defaultDeviceId = deviceFilter ?: state.hostDevices.firstOrNull()?.id
        if (defaultDeviceId != null) {
            CreateNoteModal(
                hosts = state.hostDevices,
                initialDeviceId = defaultDeviceId,
                onDismiss = { showCreateNote = false },
                onCreate = { devId, title, proj ->
                    showCreateNote = false
                    scope.launch {
                        worksStore.createNote(devId, title, proj)
                            .onSuccess { created -> onOpenNote(devId, created.id) }
                            .onFailure { store.showBanner(it.message ?: L("新建笔记失败", "Failed to create note")) }
                    }
                },
            )
        } else {
            showCreateNote = false
        }
    }

    // Task Detail Sheet
    selectedTask?.let { initialTask ->
        val task = worksState.unifiedTasks.firstOrNull { it.compositeId == initialTask.compositeId } ?: initialTask
        val hostOnline = store.deviceById(task.deviceId)?.online == true
        TaskDetailModal(
            task = task,
            agents = state.feedRows.filter { it.device.id == task.deviceId },
            hostOnline = hostOnline,
            onDismiss = { selectedTask = null },
            onToggleDone = {
                worksStore.toggleTaskDone(task)
                selectedTask = null
            },
            onAccept = if (task.boardStatus == "triage") {
                {
                    worksStore.updateIssue(task.deviceId, task.taskId, action = "accept", successBanner = L("已采纳进看板", "Accepted to board"))
                    selectedTask = null
                }
            } else null,
            onReturnToTodo = if (task.sourceKind != "automation" && (task.boardStatus in setOf("review", "done", "attention") || (task.done && !task.isArchived))) {
                {
                    worksStore.updateIssue(task.deviceId, task.taskId, action = "return_to_todo", successBanner = L("已退回待办", "Returned to To-Do"))
                    selectedTask = null
                }
            } else null,
            onWithdraw = if (task.isQueued || task.queue != null) {
                {
                    worksStore.updateIssue(task.deviceId, task.taskId, action = "withdraw", successBanner = L("已撤回排队", "Withdrawn from queue"))
                    selectedTask = null
                }
            } else null,
            onUpdateContent = { newTitle, newBody, newProject ->
                worksStore.updateIssue(
                    task.deviceId,
                    task.taskId,
                    title = newTitle,
                    body = newBody,
                    project = newProject,
                    successBanner = L("已保存任务修改", "Task updated"),
                )
            },
            onSetDeadline = { dueAt, dueDate ->
                worksStore.setTaskDeadline(task.deviceId, task.taskId, dueAt, dueDate)
            },
            onUpdatePriority = { prio ->
                worksStore.updateIssue(task.deviceId, task.taskId, priority = prio)
            },
            onUpdateAssignee = { agentId ->
                worksStore.updateIssue(task.deviceId, task.taskId, assigneeAgentId = agentId)
            },
            onUpdateLocalNote = { noteText ->
                worksStore.updateIssue(task.deviceId, task.taskId, localNote = noteText, successBanner = L("已保存补充说明", "Note saved"))
            },
            onSnoozeMinutes = { mins ->
                val until = System.currentTimeMillis() + mins * 60_000L
                worksStore.snoozeTask(task.deviceId, task.taskId, until)
                selectedTask = null
            },
            onUnsnooze = if (task.isSnoozed()) {
                {
                    worksStore.snoozeTask(task.deviceId, task.taskId, 0L)
                    selectedTask = null
                }
            } else null,
            onToggleArchive = {
                worksStore.updateIssue(
                    task.deviceId,
                    task.taskId,
                    archived = !task.isArchived,
                    successBanner = if (task.isArchived) L("已重新打开", "Reopened") else L("已归档", "Archived"),
                )
                selectedTask = null
            },
            onDispatch = { agentId, immediate ->
                worksStore.dispatchTaskToAgent(task.deviceId, task.taskId, agentId, immediate = immediate)
                selectedTask = null
            },
            onOpenLinkedNote = task.noteId?.takeIf { it.isNotBlank() }?.let { noteId ->
                {
                    selectedTask = null
                    onOpenNote(task.deviceId, noteId)
                }
            },
            onDelete = if (task.sourceKind != "automation") {
                {
                    worksStore.deleteWorkItem(task.deviceId, task.taskId)
                    selectedTask = null
                }
            } else null,
        )
    }

    if (showQueueSheet) {
        AgentTaskQueueSheet(
            store = store,
            state = state,
            worksStore = worksStore,
            deviceFilter = deviceFilter,
            onDismiss = { showQueueSheet = false },
        )
    }

    editingViewTarget?.let { (targetDevId, existingView) ->
        SavedViewEditorSheet(
            hosts = state.hostDevices,
            initialDeviceId = targetDevId,
            existingView = existingView,
            agentsForDevice = { devId -> state.feedRows.filter { it.device.id == devId } },
            onDismiss = { editingViewTarget = null },
            onSave = { devId, viewObj ->
                editingViewTarget = null
                scope.launch {
                    worksStore.saveTaskView(devId, viewObj)
                        .onSuccess { saved -> selectedViewKey = devId to saved.id }
                        .onFailure { err -> store.showBanner(err.message ?: L("保存视图失败", "Failed to save view")) }
                }
            },
            onDelete = if (existingView != null) {
                { devId, viewObj ->
                    editingViewTarget = null
                    scope.launch {
                        worksStore.deleteTaskView(devId, viewObj.id, viewObj.revision)
                            .onSuccess {
                                if (selectedViewKey == (devId to viewObj.id)) selectedViewKey = null
                            }
                            .onFailure { err -> store.showBanner(err.message ?: L("删除视图失败", "Failed to delete view")) }
                    }
                }
            } else null,
        )
    }

    removingSourceTarget?.let { (devId, src) ->
        AlertDialog(
            onDismissRequest = { removingSourceTarget = null },
            containerColor = colors.surface,
            title = { Text(L("移除任务源「${src.name.ifBlank { src.id }}」？", "Remove source \"${src.name.ifBlank { src.id }}\"?"), color = colors.inkPrimary) },
            text = {
                Text(
                    L("移除后将不再自动同步该外部任务源，已同步的本地历史保留。", "Stops syncing from this external task source. Existing local history is preserved."),
                    color = colors.inkSecondary,
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        removingSourceTarget = null
                        worksStore.removeTaskSource(devId, src.id)
                    },
                ) {
                    Text(L("确认移除", "Remove"), color = colors.unreadRed, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { removingSourceTarget = null }) {
                    Text(L("取消", "Cancel"), color = colors.inkSecondary)
                }
            },
        )
    }
}

@Composable
private fun TaskRowCard(
    task: UnifiedTaskItem,
    assigneeName: String?,
    showDevice: Boolean,
    selectionMode: Boolean = false,
    isSelected: Boolean = false,
    onToggleDone: () -> Unit,
    onClick: () -> Unit,
    onJumpToExecution: (() -> Unit)?,
) {
    val colors = LeverTheme.colors
    val completed = task.isCompletedOrClosed
    val prioLabel = WorksIssueApi.priorityLabel(task.priority)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(if (selectionMode && isSelected) colors.surfaceInset else colors.surface)
            .border(
                width = if (selectionMode && isSelected) 1.dp else 0.5.dp,
                color = if (selectionMode && isSelected) colors.inkPrimary else colors.hairline,
                shape = RoundedCornerShape(14.dp),
            )
            .iosPressClickable { onClick() }
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.Top,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        IconButton(onClick = onToggleDone, modifier = Modifier.size(24.dp)) {
            if (selectionMode) {
                Icon(
                    imageVector = if (isSelected) Icons.Outlined.CheckBox else Icons.Outlined.CheckBoxOutlineBlank,
                    contentDescription = L("选择", "Select"),
                    tint = if (isSelected) colors.inkPrimary else colors.inkTertiary,
                    modifier = Modifier.size(20.dp),
                )
            } else {
                Icon(
                    imageVector = if (completed) Icons.Outlined.CheckCircle else Icons.Outlined.RadioButtonUnchecked,
                    contentDescription = L("完成状态", "Completion status"),
                    tint = if (completed) colors.runningEmerald else colors.inkTertiary,
                    modifier = Modifier.size(20.dp),
                )
            }
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(
                text = task.title,
                style = MaterialTheme.typography.bodyMedium,
                fontWeight = FontWeight.Medium,
                color = if (completed) colors.inkTertiary else colors.inkPrimary,
                textDecoration = if (completed) TextDecoration.LineThrough else TextDecoration.None,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            task.localNote?.trim()?.takeIf { it.isNotEmpty() }?.let { note ->
                Text(
                    text = note,
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.horizontalScroll(rememberScrollState()),
            ) {
                boardStatusBadge(task)?.let { (label, tone) ->
                    Text(
                        text = label,
                        fontSize = 11.sp,
                        fontWeight = FontWeight.Medium,
                        color = tone,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(tone.copy(alpha = 0.14f))
                            .let { mod ->
                                if (task.execution != null && onJumpToExecution != null) {
                                    mod.iosPressClickable { onJumpToExecution() }
                                } else mod
                            }
                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                    )
                }
                if (prioLabel.isNotEmpty()) {
                    val prioColor = when (WorksIssueApi.normalizePriority(task.priority)) {
                        "urgent" -> colors.unreadRed
                        "high" -> colors.approvalAmber
                        else -> colors.inkSecondary
                    }
                    Text(
                        text = prioLabel,
                        fontSize = 11.sp,
                        fontWeight = FontWeight.Medium,
                        color = prioColor,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                    )
                }
                task.externalRef?.takeIf { it.isNotBlank() }?.let { ref ->
                    Text(
                        text = ref,
                        fontSize = 11.sp,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                    )
                }
                assigneeName?.takeIf { it.isNotBlank() }?.let { name ->
                    Text(
                        text = "@$name",
                        fontSize = 11.sp,
                        color = colors.inkSecondary,
                    )
                }
                task.project?.takeIf { it.isNotBlank() }?.let { proj ->
                    Text(
                        text = proj,
                        fontSize = 11.sp,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                    )
                }
                task.dueDate?.takeIf { it.isNotBlank() }?.let { due ->
                    Text(due, fontSize = 11.sp, color = colors.approvalAmber, style = TabularNumberStyle)
                }
                if (showDevice) {
                    Text(task.deviceName, fontSize = 11.sp, color = colors.inkTertiary)
                }
            }
        }
    }
}

@Composable
private fun boardStatusBadge(task: UnifiedTaskItem): Pair<String, Color>? {
    val colors = LeverTheme.colors
    if (task.isSnoozed()) return L("已暂缓", "Snoozed") to colors.inkSecondary
    return when (task.boardStatus) {
        "triage" -> L("待确认", "Triage") to colors.approvalAmber
        "queued" -> L("排队中", "Queued") to colors.inkSecondary
        "running" -> (task.execution?.let { runStatusLabel(it.status) } ?: L("执行中", "Running")) to colors.runningEmerald
        "attention" -> (task.execution?.let { runStatusLabel(it.status) } ?: L("需处理", "Needs Attention")) to colors.unreadRed
        "review" -> L("待验收", "In Review") to colors.runningEmerald
        "archived" -> L("已归档", "Archived") to colors.inkTertiary
        else -> null
    }
}

@Composable
private fun SmallFilterChip(label: String, selected: Boolean, onClick: () -> Unit) {
    val colors = LeverTheme.colors
    Text(
        text = label,
        fontSize = 12.sp,
        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
        color = if (selected) colors.userBubbleInk else colors.inkSecondary,
        modifier = Modifier
            .clip(RoundedCornerShape(14.dp))
            .background(if (selected) colors.userBubbleBg else colors.surface)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
            .iosPressClickable { onClick() }
            .padding(horizontal = 11.dp, vertical = 5.dp),
    )
}

@Composable
private fun EmptyWorksPlaceholder(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    title: String,
    subtitle: String,
) {
    val colors = LeverTheme.colors
    Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
        Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.padding(32.dp)) {
            Icon(icon, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(36.dp))
            Spacer(Modifier.height(10.dp))
            Text(title, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
            Spacer(Modifier.height(4.dp))
            Text(subtitle, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CreateWorkItemModal(
    hosts: List<DeviceInfo>,
    initialDeviceId: String,
    onDismiss: () -> Unit,
    onCreate: (deviceId: String, title: String, body: String?, project: String?, priority: String?) -> Unit,
) {
    val colors = LeverTheme.colors
    var deviceId by remember { mutableStateOf(initialDeviceId) }
    var title by remember { mutableStateOf("") }
    var body by remember { mutableStateOf("") }
    var project by remember { mutableStateOf("") }
    var priority by remember { mutableStateOf("") }

    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = colors.surface) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(L("新建待办任务", "New Task"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
            if (hosts.size > 1) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    hosts.forEach { h ->
                        SmallFilterChip(h.name, h.id == deviceId) { deviceId = h.id }
                    }
                }
            }
            OutlinedTextField(value = title, onValueChange = { title = it }, label = { Text(L("标题", "Title")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            OutlinedTextField(value = body, onValueChange = { body = it }, label = { Text(L("补充说明（可选）", "Notes (optional)")) }, minLines = 2, maxLines = 4, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            OutlinedTextField(value = project, onValueChange = { project = it }, label = { Text(L("项目分组（可选）", "Project (optional)")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                WorksIssueApi.priorityChoices.forEach { (k, label) ->
                    SmallFilterChip(label, priority == k) { priority = k }
                }
            }
            Button(
                onClick = { onCreate(deviceId, title, body, project, priority) },
                enabled = title.isNotBlank(),
                modifier = Modifier.fillMaxWidth().height(46.dp),
                shape = RoundedCornerShape(12.dp),
            ) {
                Text(L("创建任务", "Create Task"))
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun CreateNoteModal(
    hosts: List<DeviceInfo>,
    initialDeviceId: String,
    onDismiss: () -> Unit,
    onCreate: (deviceId: String, title: String, project: String?) -> Unit,
) {
    val colors = LeverTheme.colors
    var deviceId by remember { mutableStateOf(initialDeviceId) }
    var title by remember { mutableStateOf("") }
    var project by remember { mutableStateOf("") }

    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = colors.surface) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp).padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Text(L("新建笔记", "New Note"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
            if (hosts.size > 1) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    hosts.forEach { h -> SmallFilterChip(h.name, h.id == deviceId) { deviceId = h.id } }
                }
            }
            OutlinedTextField(value = title, onValueChange = { title = it }, label = { Text(L("笔记标题", "Note Title")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            OutlinedTextField(value = project, onValueChange = { project = it }, label = { Text(L("所属项目（可选）", "Project (optional)")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            Button(
                onClick = { onCreate(deviceId, title, project) },
                modifier = Modifier.fillMaxWidth().height(46.dp),
                shape = RoundedCornerShape(12.dp),
            ) {
                Text(L("创建并编辑", "Create & Edit"))
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TaskDetailModal(
    task: UnifiedTaskItem,
    agents: List<AgentFeedRow>,
    hostOnline: Boolean,
    onDismiss: () -> Unit,
    onToggleDone: () -> Unit,
    onAccept: (() -> Unit)?,
    onReturnToTodo: (() -> Unit)?,
    onWithdraw: (() -> Unit)?,
    onUpdateContent: (title: String, body: String, project: String) -> Unit,
    onSetDeadline: (dueAt: Long?, dueDate: String?) -> Unit,
    onUpdatePriority: (String) -> Unit,
    onUpdateAssignee: (String) -> Unit,
    onUpdateLocalNote: (String) -> Unit,
    onSnoozeMinutes: (Int) -> Unit,
    onUnsnooze: (() -> Unit)?,
    onToggleArchive: () -> Unit,
    onDispatch: (agentId: String, immediate: Boolean) -> Unit,
    onOpenLinkedNote: (() -> Unit)?,
    onDelete: (() -> Unit)?,
) {
    val colors = LeverTheme.colors
    val context = LocalContext.current
    var localNoteDraft by remember(task.taskId, task.localNote) { mutableStateOf(task.localNote.orEmpty()) }
    var editingContent by remember(task.taskId) { mutableStateOf(false) }
    var titleDraft by remember(task.taskId, task.title) { mutableStateOf(task.title) }
    var bodyDraft by remember(task.taskId, task.body) { mutableStateOf(task.body.orEmpty()) }
    var projectDraft by remember(task.taskId, task.project) { mutableStateOf(task.project.orEmpty()) }
    var showCustomDeadline by remember(task.taskId) { mutableStateOf(false) }
    var customDateInput by remember(task.taskId, task.dueDate) { mutableStateOf(task.dueDate.orEmpty()) }
    var dispatchImmediate by remember(task.taskId) { mutableStateOf(false) }

    fun deadlineForOffsetDays(days: Int): Pair<Long, String> {
        val cal = Calendar.getInstance()
        cal.add(Calendar.DAY_OF_YEAR, days)
        cal.set(Calendar.HOUR_OF_DAY, 23)
        cal.set(Calendar.MINUTE, 59)
        cal.set(Calendar.SECOND, 0)
        cal.set(Calendar.MILLISECOND, 0)
        val fmt = SimpleDateFormat("yyyy-MM-dd", Locale.US)
        return cal.timeInMillis to fmt.format(cal.time)
    }

    fun parseCustomDate(raw: String): Pair<Long, String>? {
        val trimmed = raw.trim()
        if (!Regex("""^\d{4}-\d{2}-\d{2}$""").matches(trimmed)) return null
        val fmt = SimpleDateFormat("yyyy-MM-dd", Locale.US).apply { isLenient = false }
        val date = runCatching { fmt.parse(trimmed) }.getOrNull() ?: return null
        val cal = Calendar.getInstance().apply {
            time = date
            set(Calendar.HOUR_OF_DAY, 23)
            set(Calendar.MINUTE, 59)
            set(Calendar.SECOND, 0)
            set(Calendar.MILLISECOND, 0)
        }
        return cal.timeInMillis to trimmed
    }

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
            if (editingContent) {
                Text(L("编辑任务", "Edit Task"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                OutlinedTextField(
                    value = titleDraft,
                    onValueChange = { titleDraft = it },
                    label = { Text(L("标题", "Title")) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                )
                OutlinedTextField(
                    value = bodyDraft,
                    onValueChange = { bodyDraft = it },
                    label = { Text(L("描述（可选）", "Description (optional)")) },
                    minLines = 2,
                    maxLines = 5,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                )
                OutlinedTextField(
                    value = projectDraft,
                    onValueChange = { projectDraft = it },
                    label = { Text(L("项目（可选）", "Project (optional)")) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                )
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Button(
                        onClick = {
                            onUpdateContent(titleDraft.trim(), bodyDraft, projectDraft.trim())
                            editingContent = false
                        },
                        enabled = titleDraft.isNotBlank(),
                        shape = RoundedCornerShape(10.dp),
                    ) {
                        Text(L("保存修改", "Save"))
                    }
                    OutlinedButton(
                        onClick = {
                            titleDraft = task.title
                            bodyDraft = task.body.orEmpty()
                            projectDraft = task.project.orEmpty()
                            editingContent = false
                        },
                        shape = RoundedCornerShape(10.dp),
                    ) {
                        Text(L("取消", "Cancel"))
                    }
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.Top,
                ) {
                    Text(
                        task.title,
                        style = MaterialTheme.typography.titleMedium,
                        color = colors.inkPrimary,
                        modifier = Modifier.weight(1f),
                    )
                    if (task.canEditIssue && task.sourceKind != "external") {
                        TextButton(
                            onClick = { editingContent = true },
                            contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                        ) {
                            Icon(Icons.Outlined.Edit, contentDescription = null, modifier = Modifier.size(15.dp))
                            Spacer(Modifier.width(4.dp))
                            Text(L("编辑", "Edit"), fontSize = 12.5.sp)
                        }
                    }
                }
                task.body?.takeIf { it.isNotBlank() }?.let {
                    Text(it, style = MaterialTheme.typography.bodyMedium, color = colors.inkSecondary)
                }
            }

            // External link & linked note quick actions
            if (!task.externalUrl.isNullOrBlank() || onOpenLinkedNote != null) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    modifier = Modifier.horizontalScroll(rememberScrollState()),
                ) {
                    task.externalUrl?.takeIf { it.isNotBlank() }?.let { extUrl ->
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable {
                                    runCatching {
                                        context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(extUrl)))
                                    }
                                }
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                        ) {
                            Icon(Icons.AutoMirrored.Outlined.OpenInNew, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(14.dp))
                            Text(
                                task.externalRef?.takeIf { it.isNotBlank() } ?: L("打开外部链接", "Open External Link"),
                                fontSize = 12.sp,
                                color = colors.inkPrimary,
                            )
                        }
                    }
                    if (onOpenLinkedNote != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable { onOpenLinkedNote() }
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                        ) {
                            Icon(Icons.AutoMirrored.Outlined.Article, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(14.dp))
                            Text(L("打开关联笔记", "Open Linked Note"), fontSize = 12.sp, color = colors.inkPrimary)
                        }
                    }
                }
            }

            if (task.canEditIssue) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("优先级", "Priority"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                    ) {
                        val currentPrio = WorksIssueApi.normalizePriority(task.priority)
                        WorksIssueApi.priorityChoices.forEach { (key, label) ->
                            SmallFilterChip(label, currentPrio == key) { onUpdatePriority(key) }
                        }
                    }
                }
                if (agents.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(L("负责人", "Assignee"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                        ) {
                            SmallFilterChip(L("未指派", "Unassigned"), task.assigneeAgentId.isNullOrBlank()) { onUpdateAssignee("") }
                            agents.forEach { a ->
                                SmallFilterChip(a.name, task.assigneeAgentId == a.agentId) { onUpdateAssignee(a.agentId) }
                            }
                        }
                    }
                }
            }

            if (task.sourceKind != "automation") {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    val currentDueText = task.dueDate?.takeIf { it.isNotBlank() }
                        ?: task.dueAt?.takeIf { it > 0L }?.let { SimpleDateFormat("yyyy-MM-dd", Locale.US).format(it) }
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(L("截止日期", "Deadline"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                        if (currentDueText != null) {
                            Text(currentDueText, fontSize = 12.sp, color = colors.approvalAmber, style = TabularNumberStyle)
                        }
                    }
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                    ) {
                        SmallFilterChip(L("今天", "Today"), false) {
                            val (ms, d) = deadlineForOffsetDays(0)
                            onSetDeadline(ms, d)
                        }
                        SmallFilterChip(L("明天", "Tomorrow"), false) {
                            val (ms, d) = deadlineForOffsetDays(1)
                            onSetDeadline(ms, d)
                        }
                        SmallFilterChip(L("一周后", "+7 Days"), false) {
                            val (ms, d) = deadlineForOffsetDays(7)
                            onSetDeadline(ms, d)
                        }
                        SmallFilterChip(L("自定义日期", "Custom"), showCustomDeadline) {
                            showCustomDeadline = !showCustomDeadline
                        }
                        if (currentDueText != null) {
                            SmallFilterChip(L("清除", "Clear"), false) {
                                onSetDeadline(null, null)
                                showCustomDeadline = false
                            }
                        }
                    }
                    if (showCustomDeadline) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            OutlinedTextField(
                                value = customDateInput,
                                onValueChange = { customDateInput = it },
                                placeholder = { Text("YYYY-MM-DD", fontSize = 13.sp, color = colors.inkTertiary) },
                                singleLine = true,
                                modifier = Modifier.weight(1f),
                                shape = RoundedCornerShape(10.dp),
                            )
                            val parsed = parseCustomDate(customDateInput)
                            Button(
                                onClick = {
                                    parsed?.let { (ms, d) ->
                                        onSetDeadline(ms, d)
                                        showCustomDeadline = false
                                    }
                                },
                                enabled = parsed != null,
                                shape = RoundedCornerShape(10.dp),
                            ) {
                                Text(L("应用", "Set"))
                            }
                        }
                    }
                }

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(L("本地补充说明", "Local Note"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                        if (localNoteDraft != task.localNote.orEmpty()) {
                            TextButton(
                                onClick = { onUpdateLocalNote(localNoteDraft) },
                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 0.dp),
                            ) {
                                Text(L("保存", "Save"), fontSize = 12.5.sp)
                            }
                        }
                    }
                    OutlinedTextField(
                        value = localNoteDraft,
                        onValueChange = { localNoteDraft = it },
                        placeholder = { Text(L("仅保存在本地，派发给 Agent 时会自动附带…", "Saved locally and attached automatically when dispatched to an agent…"), fontSize = 13.sp, color = colors.inkTertiary) },
                        minLines = 2,
                        maxLines = 4,
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(12.dp),
                    )
                }
            }

            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                if (onAccept != null) {
                    SmallFilterChip(L("采纳进看板", "Accept"), true, onAccept)
                }
                if (onReturnToTodo != null) {
                    SmallFilterChip(L("退回待办", "Return to To-Do"), false, onReturnToTodo)
                }
                if (onWithdraw != null) {
                    SmallFilterChip(L("撤回排队", "Withdraw"), false, onWithdraw)
                }
                SmallFilterChip(if (task.done) L("标记未完成", "Mark Incomplete") else L("标记完成", "Mark Done"), false, onToggleDone)
                if (onUnsnooze != null) {
                    SmallFilterChip(L("取消暂缓", "Unsnooze"), false, onUnsnooze)
                } else if (!task.isCompletedOrClosed) {
                    SmallFilterChip(L("暂缓 1 小时", "Snooze 1h"), false) { onSnoozeMinutes(60) }
                    SmallFilterChip(L("暂缓 3 小时", "Snooze 3h"), false) { onSnoozeMinutes(180) }
                    SmallFilterChip(L("暂缓至明天", "Snooze Tomorrow"), false) { onSnoozeMinutes(24 * 60) }
                }
                SmallFilterChip(if (task.isArchived) L("取消归档", "Unarchive") else L("归档", "Archive"), false, onToggleArchive)
            }

            if (agents.isNotEmpty() && task.sourceKind != "automation") {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = if (hostOnline) L("派发给 Agent 执行", "Dispatch to Agent") else L("派发给 Agent（设备离线）", "Dispatch to Agent (offline)"),
                        style = MaterialTheme.typography.labelMedium,
                        color = colors.inkSecondary,
                    )
                    if (hostOnline) {
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(colors.surfaceInset)
                                .padding(2.dp),
                            horizontalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            listOf(false to L("加入队列", "Queue"), true to L("立即执行", "Run Now")).forEach { (imm, lbl) ->
                                val picked = dispatchImmediate == imm
                                Text(
                                    text = lbl,
                                    fontSize = 11.sp,
                                    fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                    color = if (picked) colors.inkPrimary else colors.inkTertiary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .background(if (picked) colors.segmentedThumb else Color.Transparent)
                                        .iosPressClickable { dispatchImmediate = imm }
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                )
                            }
                        }
                    }
                }
                if (hostOnline) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        agents.forEach { a ->
                            SmallFilterChip(a.name, false) { onDispatch(a.agentId, dispatchImmediate) }
                        }
                    }
                }
            }
            if (onDelete != null) {
                TextButton(onClick = onDelete) {
                    Text(L("删除任务", "Delete Task"), color = colors.unreadRed)
                }
            }
        }
    }
}
