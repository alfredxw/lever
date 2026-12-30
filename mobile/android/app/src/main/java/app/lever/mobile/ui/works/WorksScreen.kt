package app.lever.mobile.ui.works

import android.content.Intent
import android.net.Uri
import androidx.activity.compose.BackHandler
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
    OVERVIEW,
    PROJECTS,
    NOTES;

    val label: String
        get() = when (this) {
            OVERVIEW -> L("总览", "Overview")
            PROJECTS -> L("项目", "Projects")
            NOTES -> L("笔记", "Notes")
        }
}

private enum class OverviewSubMode {
    DASHBOARD,
    REVIEW,
    ALL_TASKS;

    val label: String
        get() = when (this) {
            DASHBOARD -> L("工作台", "Workspace")
            REVIEW -> L("全局回顾", "Review")
            ALL_TASKS -> L("全部需求", "All Items")
        }
}

private enum class ReviewBucket {
    DONE,
    DEFERRED,
    CANCELLED,
    DUPLICATE;

    val label: String
        get() = when (this) {
            DONE -> L("已完成", "Done")
            DEFERRED -> L("已延后", "Deferred")
            CANCELLED -> L("已取消", "Cancelled")
            DUPLICATE -> L("已标重", "Duplicate")
        }
}

private enum class ProjectSubView {
    REQUIREMENTS,
    BOARD;

    val label: String
        get() = when (this) {
            REQUIREMENTS -> L("需求列表", "Requirements")
            BOARD -> L("看板", "Board")
        }
}

private data class ProjectCardModel(
    val deviceId: String,
    val deviceName: String,
    val projectId: String?,
    val name: String,
    val scopeDisplay: String?,
    val linkedAgents: List<ArchiveRecord>,
    val openTaskCount: Int,
    val activeTaskCount: Int,
    val noteCount: Int,
    val sortStamp: Long,
    val isPinned: Boolean = false,
    val pinRank: Int? = null,
    val orderRank: Int? = null,
)

private data class ActiveProjectNav(
    val deviceId: String,
    val projectId: String?,
    val name: String,
    val subView: ProjectSubView = ProjectSubView.REQUIREMENTS,
)

private val ProjectDotPalette = listOf(
    Color(0xFF2563EB),
    Color(0xFF059669),
    Color(0xFFD97706),
    Color(0xFF7C3AED),
    Color(0xFFE11D48),
    Color(0xFF0891B2),
)

private fun projectDotColor(name: String): Color {
    val idx = (name.hashCode() and Int.MAX_VALUE) % ProjectDotPalette.size
    return ProjectDotPalette[idx]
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

    var activeTab by remember { mutableStateOf(WorksSubTab.OVERVIEW) }
    var overviewMode by remember { mutableStateOf(OverviewSubMode.DASHBOARD) }
    var reviewBucket by remember { mutableStateOf(ReviewBucket.DONE) }
    var activeProject by remember { mutableStateOf<ActiveProjectNav?>(null) }
    var showSourcesInProjects by remember { mutableStateOf(false) }
    var searchQuery by remember { mutableStateOf("") }
    var showCreateTask by remember { mutableStateOf(false) }
    var createTaskInitialProject by remember { mutableStateOf("") }
    var showCreateNote by remember { mutableStateOf(false) }
    var createNoteInitialProject by remember { mutableStateOf("") }
    var editingViewTarget by remember { mutableStateOf<Pair<String, TaskView?>?>(null) }
    var selectedViewKey by remember { mutableStateOf<Pair<String, String>?>(null) } // deviceId to viewId
    var batchMode by remember { mutableStateOf(false) }
    var batchSelectedIds by remember { mutableStateOf<Set<String>>(emptySet()) } // compositeIds
    var noteStateFilter by remember { mutableStateOf("active") } // active | archived | deleted
    var noteScopeFilter by remember { mutableStateOf("free") } // free | all
    var removingSourceTarget by remember { mutableStateOf<Pair<String, TaskSource>?>(null) }
    var selectedTask by remember { mutableStateOf<UnifiedTaskItem?>(null) }

    LaunchedEffect(worksState.pendingOpenTask, worksState.unifiedTasks) {
        val pending = worksState.pendingOpenTask ?: return@LaunchedEffect
        val (targetDeviceId, targetTaskId) = pending
        val matched = worksState.unifiedTasks.firstOrNull {
            it.deviceId == targetDeviceId && (it.taskId == targetTaskId || it.compositeId == targetTaskId)
        }
        if (matched != null) {
            if (worksState.worksDeviceFilter != null && worksState.worksDeviceFilter != targetDeviceId) {
                worksStore.selectWorksDeviceFilter(null)
            }
            activeTab = WorksSubTab.OVERVIEW
            selectedTask = matched
            worksStore.consumePendingOpenTask()
        }
    }

    BackHandler(enabled = activeTab == WorksSubTab.PROJECTS && activeProject != null) {
        activeProject = null
    }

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

    val deviceTasks = remember(worksState.unifiedTasks, deviceFilter) {
        worksState.unifiedTasks.filter { deviceFilter == null || it.deviceId == deviceFilter }
    }
    val activeWorkTasks = remember(deviceTasks) {
        deviceTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && it.isActiveWork }
    }
    val doneReviewTasks = remember(deviceTasks) {
        deviceTasks.filter { it.done && !it.isDecisionClosed }
    }
    val deferredReviewTasks = remember(deviceTasks) {
        deviceTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && it.isSnoozed() }
    }
    val cancelledReviewTasks = remember(deviceTasks) {
        deviceTasks.filter { it.isCancelled || (it.isArchived && !it.done && !it.isDuplicate) }
    }
    val duplicateReviewTasks = remember(deviceTasks) {
        deviceTasks.filter { it.isDuplicate }
    }

    val filteredTasks = remember(deviceTasks, searchQuery, activeSavedView) {
        val base = deviceTasks.filter { t ->
            searchQuery.isBlank() ||
                t.title.contains(searchQuery, ignoreCase = true) ||
                t.project.orEmpty().contains(searchQuery, ignoreCase = true) ||
                t.localNote.orEmpty().contains(searchQuery, ignoreCase = true) ||
                t.externalRef.orEmpty().contains(searchQuery, ignoreCase = true)
        }
        if (activeSavedView != null) {
            applyTaskViewFilter(base, activeSavedView.first, activeSavedView.second)
        } else {
            base
        }
    }

    val allProjects = remember(worksState.worksByDevice, deviceFilter, deviceTasks, state.feedRows) {
        val out = mutableListOf<ProjectCardModel>()
        val seenKeys = mutableSetOf<String>()
        for ((devId, snap) in worksState.worksByDevice) {
            if (deviceFilter != null && devId != deviceFilter) continue
            val devName = store.deviceById(devId)?.name ?: devId
            val devTasks = deviceTasks.filter { it.deviceId == devId }
            val devNotes = snap.notes.filter { it.state != "deleted" && it.state != "archived" }
            for (proj in snap.projects) {
                val pName = proj.name.trim()
                if (pName.isEmpty()) continue
                val key = "$devId|${pName.lowercase()}"
                if (!seenKeys.add(key)) continue
                val pTasks = devTasks.filter { it.project.orEmpty().equals(pName, ignoreCase = true) }
                val openCount = pTasks.count { !it.isCompletedOrClosed && !it.isDecisionClosed }
                val activeCount = pTasks.count { !it.isCompletedOrClosed && !it.isDecisionClosed && it.isActiveWork }
                val pNotes = devNotes.filter { it.project.orEmpty().equals(pName, ignoreCase = true) }
                val latestNoteAt = pNotes.maxOfOrNull { it.updatedAt ?: 0L } ?: 0L
                val linked = store.agentsForProject(devId, proj.id)
                val pPinRank = worksStore.projectPinRank(devId, proj.id)
                val pOrderRank = worksStore.projectOrderRank(devId, proj.id)
                out.add(
                    ProjectCardModel(
                        deviceId = devId,
                        deviceName = devName,
                        projectId = proj.id,
                        name = pName,
                        scopeDisplay = proj.compactScopeDisplay,
                        linkedAgents = linked,
                        openTaskCount = openCount,
                        activeTaskCount = activeCount,
                        noteCount = pNotes.size,
                        sortStamp = maxOf(latestNoteAt, if (activeCount > 0) Long.MAX_VALUE / 2 else 0L),
                        isPinned = pPinRank != null,
                        pinRank = pPinRank,
                        orderRank = pOrderRank,
                    ),
                )
            }
        }
        out.sortedWith(
            compareBy<ProjectCardModel> { it.pinRank ?: Int.MAX_VALUE }
                .thenBy { it.orderRank ?: Int.MAX_VALUE }
                .thenByDescending { it.activeTaskCount > 0 }
                .thenByDescending { it.sortStamp }
                .thenByDescending { it.openTaskCount }
                .thenBy { it.name.lowercase() },
        )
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

    val allActiveNotes = remember(worksState.worksByDevice, deviceFilter) {
        buildList {
            for ((devId, snap) in worksState.worksByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.notes.filter { it.state != "archived" && it.state != "deleted" }.forEach { n ->
                    add(Triple(devId, devName, n))
                }
            }
        }.sortedWith(
            compareBy<Triple<String, String, TaskNoteSummary>> { worksStore.notePinRank(it.first, it.third.id) ?: Int.MAX_VALUE }
                .thenBy { worksStore.noteOrderRank(it.first, it.third.id) ?: Int.MAX_VALUE }
                .thenByDescending { it.third.updatedAt ?: 0L },
        )
    }

    val hasAnyProjectNotes = remember(allActiveNotes) {
        allActiveNotes.any { !it.third.project.isNullOrBlank() }
    }

    val allNotes = remember(worksState.worksByDevice, deviceFilter, searchQuery, ftsMatchedNotes, noteStateFilter, noteScopeFilter, hasAnyProjectNotes) {
        val trimmed = searchQuery.trim()
        buildList {
            for ((devId, snap) in worksState.worksByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.notes.filter { n ->
                    val stateOk = when (noteStateFilter) {
                        "archived" -> n.state == "archived"
                        "deleted" -> n.state == "deleted"
                        else -> n.state != "archived" && n.state != "deleted"
                    }
                    val scopeOk = if (noteStateFilter == "active" && hasAnyProjectNotes && noteScopeFilter == "free") {
                        n.project.isNullOrBlank()
                    } else {
                        true
                    }
                    stateOk && scopeOk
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
        }.sortedWith(
            if (noteStateFilter == "active") {
                compareBy<Triple<String, String, TaskNoteSummary>> { worksStore.notePinRank(it.first, it.third.id) ?: Int.MAX_VALUE }
                    .thenBy { worksStore.noteOrderRank(it.first, it.third.id) ?: Int.MAX_VALUE }
                    .thenByDescending { it.third.updatedAt ?: 0L }
            } else {
                compareByDescending { it.third.updatedAt ?: 0L }
            },
        )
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

    val showTaskToolbar = (activeTab == WorksSubTab.OVERVIEW && overviewMode == OverviewSubMode.ALL_TASKS)
    val openProjectDrilldown: (ProjectCardModel, ProjectSubView) -> Unit = { proj, subView ->
        LeverHaptics.light(view)
        showSourcesInProjects = false
        activeProject = ActiveProjectNav(
            deviceId = proj.deviceId,
            projectId = proj.projectId,
            name = proj.name,
            subView = subView,
        )
        activeTab = WorksSubTab.PROJECTS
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
                if (showTaskToolbar) {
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
                }
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(36.dp)
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            if (activeTab == WorksSubTab.NOTES) {
                                createNoteInitialProject = ""
                                showCreateNote = true
                            } else {
                                createTaskInitialProject = activeProject?.name.orEmpty()
                                showCreateTask = true
                            }
                        },
                ) {
                    Icon(Icons.Outlined.Add, contentDescription = L("新建", "New"), tint = colors.inkPrimary, modifier = Modifier.size(20.dp))
                }
            }
        }

        // 3-Tab Segmented Control: 总览 | 项目 | 笔记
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
                            if (tab != WorksSubTab.OVERVIEW || overviewMode != OverviewSubMode.ALL_TASKS) {
                                batchMode = false
                                batchSelectedIds = emptySet()
                            }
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

        // Sub-controls per active tab
        if (activeTab == WorksSubTab.OVERVIEW) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 5.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                OverviewSubMode.entries.forEach { mode ->
                    val label = when (mode) {
                        OverviewSubMode.REVIEW -> {
                            val totalClosed = doneReviewTasks.size + deferredReviewTasks.size + cancelledReviewTasks.size + duplicateReviewTasks.size
                            if (totalClosed > 0) "${mode.label} ($totalClosed)" else mode.label
                        }
                        else -> mode.label
                    }
                    SmallFilterChip(label, overviewMode == mode) {
                        overviewMode = mode
                        if (mode != OverviewSubMode.ALL_TASKS) {
                            batchMode = false
                            batchSelectedIds = emptySet()
                        }
                    }
                }
            }
        }

        // Compact Search Bar (for All Items and Notes)
        if (showTaskToolbar || activeTab == WorksSubTab.NOTES) {
            OutlinedTextField(
                value = searchQuery,
                onValueChange = { searchQuery = it },
                placeholder = {
                    Text(
                        if (activeTab == WorksSubTab.NOTES) L("全文检索笔记…", "Search notes…")
                        else L("筛选需求、项目或外部单号…", "Filter tasks, projects, or refs…"),
                        color = colors.inkTertiary,
                        fontSize = 13.5.sp,
                    )
                },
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
        }

        // Saved Views Strip (in Overview -> ALL_TASKS) or Note Scope + State Filter (in NOTES)
        if (showTaskToolbar) {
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
                if (noteStateFilter == "active" && hasAnyProjectNotes) {
                    SmallFilterChip(L("自由笔记", "Free Notes"), noteScopeFilter == "free") { noteScopeFilter = "free" }
                    SmallFilterChip(L("全部笔记", "All Notes"), noteScopeFilter == "all") { noteScopeFilter = "all" }
                }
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
                WorksSubTab.OVERVIEW -> {
                    when (overviewMode) {
                        OverviewSubMode.DASHBOARD -> {
                            val recentTodoTasks = remember(deviceTasks) {
                                deviceTasks
                                    .filter {
                                        !it.isCompletedOrClosed && !it.isDecisionClosed && !it.isActiveWork && !it.isSnoozed()
                                    }
                                    .sortedWith(
                                        compareBy<UnifiedTaskItem> { it.dueAt == null }
                                            .thenBy { it.dueAt ?: Long.MAX_VALUE }
                                            .thenBy {
                                                when (it.priority?.lowercase()) {
                                                    "urgent" -> 0
                                                    "high" -> 1
                                                    "medium" -> 2
                                                    "low" -> 3
                                                    else -> 4
                                                }
                                            }
                                            .thenByDescending { it.createdAt },
                                    )
                            }
                            LazyColumn(
                                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                                verticalArrangement = Arrangement.spacedBy(14.dp),
                            ) {
                                // Section 1: 进行中 (仅在有运行中任务时展示，空态不占位)
                                if (activeWorkTasks.isNotEmpty()) {
                                    item(key = "ov-active-header") {
                                        Row(
                                            modifier = Modifier.fillMaxWidth().padding(horizontal = 2.dp),
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                            verticalAlignment = Alignment.CenterVertically,
                                        ) {
                                            Text(
                                                L("进行中", "In Progress"),
                                                style = MaterialTheme.typography.labelLarge,
                                                color = colors.inkPrimary,
                                            )
                                            Text(
                                                L("全部需求 ›", "All ›"),
                                                fontSize = 12.sp,
                                                color = colors.inkSecondary,
                                                modifier = Modifier.iosPressClickable { overviewMode = OverviewSubMode.ALL_TASKS },
                                            )
                                        }
                                    }
                                    items(activeWorkTasks.take(3), key = { "ov-act-${it.compositeId}" }) { task ->
                                        val assigneeName = task.assigneeAgentId?.let { agentNamesByKey["${task.deviceId}:$it"] }
                                        TaskRowCard(
                                            task = task,
                                            assigneeName = assigneeName,
                                            showDevice = state.hostDevices.size > 1,
                                            onToggleDone = {
                                                LeverHaptics.confirm(view)
                                                worksStore.toggleTaskDone(task)
                                            },
                                            onClick = { selectedTask = task },
                                            onJumpToExecution = task.execution?.let { exec ->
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
                                }

                                // Section 1.5: 最近待办
                                item(key = "ov-todo-header") {
                                    Row(
                                        modifier = Modifier.fillMaxWidth().padding(horizontal = 2.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            L("最近待办", "Recent To-Do"),
                                            style = MaterialTheme.typography.labelLarge,
                                            color = colors.inkPrimary,
                                        )
                                        Text(
                                            L("全部待办 ›", "All ›"),
                                            fontSize = 12.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier.iosPressClickable { overviewMode = OverviewSubMode.ALL_TASKS },
                                        )
                                    }
                                }
                                if (recentTodoTasks.isEmpty()) {
                                    item(key = "ov-todo-empty") {
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(14.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                                .padding(horizontal = 14.dp, vertical = 12.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                        ) {
                                            Text(
                                                L("暂无待办事项", "No open to-do items"),
                                                fontSize = 13.sp,
                                                color = colors.inkTertiary,
                                            )
                                            Text(
                                                L("+ 新建", "+ New"),
                                                fontSize = 12.sp,
                                                fontWeight = FontWeight.SemiBold,
                                                color = colors.inkPrimary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(colors.surfaceInset)
                                                    .iosPressClickable {
                                                        createTaskInitialProject = ""
                                                        showCreateTask = true
                                                    }
                                                    .padding(horizontal = 9.dp, vertical = 4.dp),
                                            )
                                        }
                                    }
                                } else {
                                    items(recentTodoTasks.take(3), key = { "ov-todo-${it.compositeId}" }) { task ->
                                        val assigneeName = task.assigneeAgentId?.let { agentNamesByKey["${task.deviceId}:$it"] }
                                        TaskRowCard(
                                            task = task,
                                            assigneeName = assigneeName,
                                            showDevice = state.hostDevices.size > 1,
                                            onToggleDone = {
                                                LeverHaptics.confirm(view)
                                                worksStore.toggleTaskDone(task)
                                            },
                                            onClick = { selectedTask = task },
                                            onJumpToExecution = null,
                                        )
                                    }
                                }

                                // Section 2: 最近项目 (Agents Scope 联动)
                                item(key = "ov-projects-header") {
                                    Row(
                                        modifier = Modifier.fillMaxWidth().padding(horizontal = 2.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            L("最近项目", "Recent Projects"),
                                            style = MaterialTheme.typography.labelLarge,
                                            color = colors.inkPrimary,
                                        )
                                        Text(
                                            L("全部项目 ›", "All ›"),
                                            fontSize = 12.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier.iosPressClickable {
                                                activeProject = null
                                                activeTab = WorksSubTab.PROJECTS
                                            },
                                        )
                                    }
                                }
                                if (allProjects.isEmpty()) {
                                    item(key = "ov-projects-empty") {
                                        Text(
                                            L("暂无项目，在桌面端配置 Agent 工作区项目或新建带项目名的需求即可联动展示。", "No projects yet. Projects linked to Agent scopes appear here automatically."),
                                            fontSize = 12.5.sp,
                                            color = colors.inkTertiary,
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(14.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                                .padding(14.dp),
                                        )
                                    }
                                } else {
                                    item(key = "ov-projects-strip") {
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .horizontalScroll(rememberScrollState()),
                                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                                        ) {
                                            allProjects.take(6).forEach { proj ->
                                                Column(
                                                    modifier = Modifier
                                                        .width(214.dp)
                                                        .clip(RoundedCornerShape(16.dp))
                                                        .background(colors.surface)
                                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp))
                                                        .iosPressClickable { openProjectDrilldown(proj, ProjectSubView.REQUIREMENTS) }
                                                        .padding(13.dp),
                                                    verticalArrangement = Arrangement.spacedBy(7.dp),
                                                ) {
                                                    Row(
                                                        verticalAlignment = Alignment.CenterVertically,
                                                        horizontalArrangement = Arrangement.spacedBy(7.dp),
                                                    ) {
                                                        Box(
                                                            modifier = Modifier
                                                                .size(8.dp)
                                                                .clip(CircleShape)
                                                                .background(projectDotColor(proj.name)),
                                                        )
                                                        Text(
                                                            text = proj.name,
                                                            style = MaterialTheme.typography.titleSmall,
                                                            color = colors.inkPrimary,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis,
                                                            modifier = Modifier.weight(1f),
                                                        )
                                                        if (proj.isPinned) {
                                                            Icon(
                                                                imageVector = Icons.Outlined.PushPin,
                                                                contentDescription = L("已置顶", "Pinned"),
                                                                tint = colors.inkTertiary,
                                                                modifier = Modifier.size(13.dp),
                                                            )
                                                        }
                                                    }
                                                    val scopeLine = proj.scopeDisplay ?: L("${proj.openTaskCount} 项待办", "${proj.openTaskCount} open")
                                                    Text(
                                                        text = scopeLine,
                                                        fontSize = 11.5.sp,
                                                        color = colors.inkTertiary,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis,
                                                    )
                                                    if (proj.linkedAgents.isNotEmpty()) {
                                                        Text(
                                                            text = L("${proj.linkedAgents.size} 个关联 Agent · ${proj.openTaskCount} 需求", "${proj.linkedAgents.size} agents · ${proj.openTaskCount} items"),
                                                            fontSize = 11.sp,
                                                            color = colors.inkSecondary,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis,
                                                        )
                                                    }
                                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                        Text(
                                                            text = L("需求 (${proj.openTaskCount})", "List (${proj.openTaskCount})"),
                                                            fontSize = 11.5.sp,
                                                            fontWeight = FontWeight.Medium,
                                                            color = colors.inkPrimary,
                                                            modifier = Modifier
                                                                .clip(RoundedCornerShape(8.dp))
                                                                .background(colors.surfaceInset)
                                                                .iosPressClickable { openProjectDrilldown(proj, ProjectSubView.REQUIREMENTS) }
                                                                .padding(horizontal = 9.dp, vertical = 4.dp),
                                                        )
                                                        Text(
                                                            text = L("看板", "Board"),
                                                            fontSize = 11.5.sp,
                                                            fontWeight = FontWeight.Medium,
                                                            color = colors.inkPrimary,
                                                            modifier = Modifier
                                                                .clip(RoundedCornerShape(8.dp))
                                                                .background(colors.surfaceInset)
                                                                .iosPressClickable { openProjectDrilldown(proj, ProjectSubView.BOARD) }
                                                                .padding(horizontal = 9.dp, vertical = 4.dp),
                                                        )
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }

                                // Section 3: 最近笔记
                                item(key = "ov-notes-header") {
                                    Row(
                                        modifier = Modifier.fillMaxWidth().padding(horizontal = 2.dp),
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        verticalAlignment = Alignment.CenterVertically,
                                    ) {
                                        Text(
                                            L("最近笔记", "Recent Notes"),
                                            style = MaterialTheme.typography.labelLarge,
                                            color = colors.inkPrimary,
                                        )
                                        Text(
                                            L("全部笔记 ›", "All ›"),
                                            fontSize = 12.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier.iosPressClickable { activeTab = WorksSubTab.NOTES },
                                        )
                                    }
                                }
                                if (allActiveNotes.isEmpty()) {
                                    item(key = "ov-notes-empty") {
                                        Text(
                                            L("暂无笔记，自由记录想法或沉淀项目文档。", "No notes yet."),
                                            fontSize = 12.5.sp,
                                            color = colors.inkTertiary,
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(14.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                                .padding(14.dp),
                                        )
                                    }
                                } else {
                                    items(allActiveNotes.take(3), key = { "ov-note-${it.first}:${it.third.id}" }) { (devId, devName, note) ->
                                        val isPinned = worksStore.isNotePinned(devId, note.id)
                                        val isBookmark = worksStore.isBookmarkNote(devId, note.id)
                                        val isDraft = worksStore.isDraftNote(devId, note.id)
                                        var ovNoteMenu by remember(devId, note.id) { mutableStateOf(false) }
                                        val subtitle = when {
                                            isPinned && !note.project.isNullOrBlank() -> L("已置顶 · ${note.project}", "Pinned · ${note.project}")
                                            isPinned && isBookmark -> L("已置顶 · 默认收藏", "Pinned · Default Bookmark")
                                            isPinned && isDraft -> L("已置顶 · 默认草稿", "Pinned · Drafts")
                                            isPinned -> L("已置顶 · 自由笔记", "Pinned · Free Note")
                                            isBookmark && !note.project.isNullOrBlank() -> L("默认收藏 · ${note.project}", "Default Bookmark · ${note.project}")
                                            isBookmark -> L("默认收藏", "Default Bookmark")
                                            isDraft && !note.project.isNullOrBlank() -> L("默认草稿 · ${note.project}", "Drafts · ${note.project}")
                                            isDraft -> L("默认草稿", "Drafts")
                                            else -> note.project?.takeIf { it.isNotBlank() } ?: L("自由笔记", "Free Note")
                                        }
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
                                                .padding(horizontal = 13.dp, vertical = 11.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                                        ) {
                                            Icon(
                                                imageVector = when {
                                                    isPinned -> Icons.Outlined.PushPin
                                                    isBookmark -> Icons.Outlined.Bookmark
                                                    else -> Icons.AutoMirrored.Outlined.Article
                                                },
                                                contentDescription = null,
                                                tint = colors.inkSecondary,
                                                modifier = Modifier.size(18.dp),
                                            )
                                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                                Text(
                                                    text = note.title.ifBlank { L("未命名笔记", "Untitled Note") },
                                                    style = MaterialTheme.typography.titleSmall,
                                                    color = colors.inkPrimary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                )
                                                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                                    Text(
                                                        text = subtitle,
                                                        fontSize = 11.sp,
                                                        color = colors.inkTertiary,
                                                    )
                                                    if (state.hostDevices.size > 1) {
                                                        Text(devName, fontSize = 11.sp, color = colors.inkTertiary)
                                                    }
                                                }
                                            }
                                            Box {
                                                IconButton(
                                                    onClick = { ovNoteMenu = true },
                                                    modifier = Modifier.size(26.dp),
                                                ) {
                                                    Icon(
                                                        imageVector = Icons.Outlined.MoreVert,
                                                        contentDescription = L("更多", "More"),
                                                        tint = colors.inkTertiary,
                                                        modifier = Modifier.size(16.dp),
                                                    )
                                                }
                                                DropdownMenu(
                                                    expanded = ovNoteMenu,
                                                    onDismissRequest = { ovNoteMenu = false },
                                                    containerColor = colors.surface,
                                                ) {
                                                    DropdownMenuItem(
                                                        text = { Text(if (isPinned) L("取消置顶", "Unpin Note") else L("置顶笔记", "Pin Note"), color = colors.inkPrimary) },
                                                        onClick = {
                                                            ovNoteMenu = false
                                                            worksStore.togglePinNote(devId, note.id)
                                                        },
                                                    )
                                                    DropdownMenuItem(
                                                        text = { Text(if (isBookmark) L("取消默认收藏笔记", "Unset Default Bookmark") else L("设为默认收藏笔记", "Set as Default Bookmark"), color = colors.inkPrimary) },
                                                        onClick = {
                                                            ovNoteMenu = false
                                                            worksStore.setBookmarkNote(devId, if (isBookmark) "" else note.id)
                                                        },
                                                    )
                                                    DropdownMenuItem(
                                                        text = { Text(if (isDraft) L("取消默认草稿笔记", "Unset Default Drafts") else L("设为默认草稿笔记", "Set as Default Drafts"), color = colors.inkPrimary) },
                                                        onClick = {
                                                            ovNoteMenu = false
                                                            worksStore.setDraftNote(devId, if (isDraft) "" else note.id)
                                                        },
                                                    )
                                                }
                                            }
                                        }
                                    }
                                }

                                // Section 4: 全局回顾入口卡
                                item(key = "ov-review-entry") {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(14.dp))
                                            .background(colors.surface)
                                            .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                            .iosPressClickable {
                                                LeverHaptics.light(view)
                                                overviewMode = OverviewSubMode.REVIEW
                                            }
                                            .padding(horizontal = 14.dp, vertical = 12.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                    ) {
                                        Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                            Text(
                                                L("全局回顾", "Global Review"),
                                                style = MaterialTheme.typography.titleSmall,
                                                color = colors.inkPrimary,
                                            )
                                            Text(
                                                L(
                                                    "已完成 ${doneReviewTasks.size} · 已延后 ${deferredReviewTasks.size} · 已取消 ${cancelledReviewTasks.size} · 已标重 ${duplicateReviewTasks.size}",
                                                    "Done ${doneReviewTasks.size} · Deferred ${deferredReviewTasks.size} · Cancelled ${cancelledReviewTasks.size} · Duplicate ${duplicateReviewTasks.size}",
                                                ),
                                                fontSize = 11.5.sp,
                                                color = colors.inkSecondary,
                                                style = TabularNumberStyle,
                                            )
                                        }
                                        Icon(
                                            imageVector = Icons.Outlined.ChevronRight,
                                            contentDescription = null,
                                            tint = colors.inkTertiary,
                                            modifier = Modifier.size(18.dp),
                                        )
                                    }
                                }
                                item { Spacer(Modifier.height(16.dp)) }
                            }
                        }

                        OverviewSubMode.REVIEW -> {
                            val bucketTasks = when (reviewBucket) {
                                ReviewBucket.DONE -> doneReviewTasks
                                ReviewBucket.DEFERRED -> deferredReviewTasks
                                ReviewBucket.CANCELLED -> cancelledReviewTasks
                                ReviewBucket.DUPLICATE -> duplicateReviewTasks
                            }
                            Column(modifier = Modifier.fillMaxSize()) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .horizontalScroll(rememberScrollState())
                                        .padding(horizontal = 16.dp, vertical = 4.dp),
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    listOf(
                                        ReviewBucket.DONE to doneReviewTasks.size,
                                        ReviewBucket.DEFERRED to deferredReviewTasks.size,
                                        ReviewBucket.CANCELLED to cancelledReviewTasks.size,
                                        ReviewBucket.DUPLICATE to duplicateReviewTasks.size,
                                    ).forEach { (bucket, count) ->
                                        SmallFilterChip("${bucket.label} ($count)", reviewBucket == bucket) {
                                            reviewBucket = bucket
                                        }
                                    }
                                }
                                if (bucketTasks.isEmpty()) {
                                    EmptyWorksPlaceholder(
                                        icon = Icons.Outlined.History,
                                        title = L("暂无「${reviewBucket.label}」记录", "No ${reviewBucket.label} items"),
                                        subtitle = L("所有完结、延后、取消或标重的需求都会自动留痕于此，支持随时一键重新打开。", "Completed, deferred, cancelled, and duplicate items appear here with 1-tap reopen."),
                                    )
                                } else {
                                    LazyColumn(
                                        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                                        verticalArrangement = Arrangement.spacedBy(8.dp),
                                    ) {
                                        items(bucketTasks, key = { "rev-${it.compositeId}" }) { task ->
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clip(RoundedCornerShape(14.dp))
                                                    .background(colors.surface)
                                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                                    .iosPressClickable { selectedTask = task }
                                                    .padding(horizontal = 13.dp, vertical = 11.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                                            ) {
                                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                                    Text(
                                                        text = task.title,
                                                        style = MaterialTheme.typography.bodyMedium,
                                                        fontWeight = FontWeight.Medium,
                                                        color = colors.inkPrimary,
                                                        maxLines = 2,
                                                        overflow = TextOverflow.Ellipsis,
                                                    )
                                                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                        task.project?.takeIf { it.isNotBlank() }?.let { proj ->
                                                            Text(proj, fontSize = 11.sp, color = colors.inkSecondary)
                                                        }
                                                        task.decisionReason?.takeIf { it.isNotBlank() }?.let { reason ->
                                                            Text(
                                                                reason,
                                                                fontSize = 11.sp,
                                                                color = colors.inkTertiary,
                                                                maxLines = 1,
                                                                overflow = TextOverflow.Ellipsis,
                                                            )
                                                        }
                                                    }
                                                }
                                                Text(
                                                    text = L("重开", "Reopen"),
                                                    fontSize = 12.sp,
                                                    fontWeight = FontWeight.SemiBold,
                                                    color = colors.inkPrimary,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(8.dp))
                                                        .background(colors.surfaceInset)
                                                        .iosPressClickable {
                                                            LeverHaptics.confirm(view)
                                                            if (reviewBucket == ReviewBucket.DEFERRED) {
                                                                worksStore.snoozeTask(task.deviceId, task.taskId, 0L)
                                                            } else {
                                                                worksStore.reopenIssue(task.deviceId, task.taskId)
                                                            }
                                                        }
                                                        .padding(horizontal = 10.dp, vertical = 5.dp),
                                                )
                                            }
                                        }
                                        item { Spacer(Modifier.height(16.dp)) }
                                    }
                                }
                            }
                        }

                        OverviewSubMode.ALL_TASKS -> {
                            if (filteredTasks.isEmpty()) {
                                EmptyWorksPlaceholder(
                                    icon = Icons.Outlined.Checklist,
                                    title = L("暂无待办任务", "No tasks yet"),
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
                    }
                }

                WorksSubTab.PROJECTS -> {
                    val nav = activeProject
                    if (nav != null) {
                        val currentProjModel = allProjects.firstOrNull {
                            it.deviceId == nav.deviceId && it.name.equals(nav.name, ignoreCase = true)
                        }
                        val projTasks = remember(deviceTasks, nav) {
                            deviceTasks.filter {
                                it.deviceId == nav.deviceId && it.project.orEmpty().equals(nav.name, ignoreCase = true)
                            }
                        }
                        val projNotes = remember(allActiveNotes, nav) {
                            allActiveNotes.filter {
                                it.first == nav.deviceId && it.third.project.orEmpty().equals(nav.name, ignoreCase = true)
                            }
                        }
                        Column(modifier = Modifier.fillMaxSize()) {
                            // Project Drilldown Bar
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(horizontal = 16.dp, vertical = 6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Text(
                                    text = L("‹ 项目", "‹ Projects"),
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable { activeProject = null }
                                        .padding(horizontal = 9.dp, vertical = 5.dp),
                                )
                                Box(
                                    modifier = Modifier
                                        .size(8.dp)
                                        .clip(CircleShape)
                                        .background(projectDotColor(nav.name)),
                                )
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = nav.name,
                                        style = MaterialTheme.typography.titleSmall,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    currentProjModel?.scopeDisplay?.let { path ->
                                        Text(path, fontSize = 11.sp, color = colors.inkTertiary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                    }
                                }
                                Text(
                                    text = L("+ 笔记", "+ Note"),
                                    fontSize = 12.sp,
                                    color = colors.inkPrimary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(8.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable {
                                            createNoteInitialProject = nav.name
                                            showCreateNote = true
                                        }
                                        .padding(horizontal = 9.dp, vertical = 5.dp),
                                )
                            }

                            // Linked Agents & Sub-Item Switcher
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .horizontalScroll(rememberScrollState())
                                    .padding(horizontal = 16.dp, vertical = 4.dp),
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                ProjectSubView.entries.forEach { sv ->
                                    SmallFilterChip(sv.label, nav.subView == sv) {
                                        activeProject = nav.copy(subView = sv)
                                    }
                                }
                                projNotes.forEach { (devId, _, note) ->
                                    SmallFilterChip("📄 ${note.title.ifBlank { L("笔记", "Note") }}", false) {
                                        onOpenNote(devId, note.id)
                                    }
                                }
                            }

                            if (nav.subView == ProjectSubView.REQUIREMENTS) {
                                val openProjTasks = projTasks.filter { !it.isDecisionClosed && !it.isArchived }
                                if (openProjTasks.isEmpty()) {
                                    EmptyWorksPlaceholder(
                                        icon = Icons.Outlined.Checklist,
                                        title = L("项目暂无需求", "No requirements yet"),
                                        subtitle = L("点击右上角 + 为「${nav.name}」创建需求。", "Tap + in the top right to add an item to ${nav.name}."),
                                    )
                                } else {
                                    LazyColumn(
                                        contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                                        verticalArrangement = Arrangement.spacedBy(8.dp),
                                    ) {
                                        items(openProjTasks, key = { "pr-${it.compositeId}" }) { task ->
                                            val assigneeName = task.assigneeAgentId?.let { agentNamesByKey["${task.deviceId}:$it"] }
                                            TaskRowCard(
                                                task = task,
                                                assigneeName = assigneeName,
                                                showDevice = false,
                                                onToggleDone = {
                                                    LeverHaptics.confirm(view)
                                                    worksStore.toggleTaskDone(task)
                                                },
                                                onClick = { selectedTask = task },
                                                onJumpToExecution = task.execution?.let { exec ->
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
                            } else {
                                // Kanban Board (horizontal stage columns)
                                val stages = listOf(
                                    Triple("triage", L("待确认", "Triage"), projTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && it.boardStatus == "triage" }),
                                    Triple("todo", L("待办", "To Do"), projTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && it.boardStatus == "todo" }),
                                    Triple("running", L("进行中", "In Progress"), projTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && (it.isActiveExecution || it.needsAttention) }),
                                    Triple("review", L("待验收", "Review"), projTasks.filter { !it.isCompletedOrClosed && !it.isDecisionClosed && it.boardStatus == "review" }),
                                    Triple("done", L("已完成", "Done"), projTasks.filter { it.done && !it.isDecisionClosed }),
                                )
                                Row(
                                    modifier = Modifier
                                        .fillMaxSize()
                                        .horizontalScroll(rememberScrollState())
                                        .padding(horizontal = 14.dp, vertical = 8.dp),
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    stages.forEach { (_, stageTitle, stageItems) ->
                                        Column(
                                            modifier = Modifier
                                                .width(268.dp)
                                                .fillMaxHeight()
                                                .clip(RoundedCornerShape(16.dp))
                                                .background(colors.surfaceInset)
                                                .padding(10.dp),
                                            verticalArrangement = Arrangement.spacedBy(8.dp),
                                        ) {
                                            Row(
                                                modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                Text(stageTitle, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                                                Text("${stageItems.size}", fontSize = 12.sp, color = colors.inkTertiary, style = TabularNumberStyle)
                                            }
                                            LazyColumn(
                                                verticalArrangement = Arrangement.spacedBy(8.dp),
                                                modifier = Modifier.weight(1f),
                                            ) {
                                                items(stageItems, key = { "kb-${it.compositeId}" }) { task ->
                                                    val assigneeName = task.assigneeAgentId?.let { agentNamesByKey["${task.deviceId}:$it"] }
                                                    TaskRowCard(
                                                        task = task,
                                                        assigneeName = assigneeName,
                                                        showDevice = false,
                                                        onToggleDone = {
                                                            LeverHaptics.confirm(view)
                                                            worksStore.toggleTaskDone(task)
                                                        },
                                                        onClick = { selectedTask = task },
                                                        onJumpToExecution = task.execution?.let { exec ->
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
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    } else {
                        // Projects List + Optional External Task Sources Toggle
                        Column(modifier = Modifier.fillMaxSize()) {
                            if (allSources.isNotEmpty()) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 16.dp, vertical = 4.dp),
                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    SmallFilterChip(L("项目 (${allProjects.size})", "Projects (${allProjects.size})"), !showSourcesInProjects) {
                                        showSourcesInProjects = false
                                    }
                                    SmallFilterChip(L("外部任务源 (${allSources.size})", "Sources (${allSources.size})"), showSourcesInProjects) {
                                        showSourcesInProjects = true
                                    }
                                }
                            }
                            if (showSourcesInProjects) {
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
                                                val devProjects = worksState.worksByDevice[devId]?.projects.orEmpty()
                                                val linkedAgents = src.projectId?.takeIf { it.isNotBlank() }?.let { store.agentsForProject(devId, it) }.orEmpty()
                                                val inheritedAgent = linkedAgents.singleOrNull()
                                                val orderedAgents = if (linkedAgents.isNotEmpty()) {
                                                    val linkedIds = linkedAgents.map { it.id }.toSet()
                                                    devAgents.filter { it.agentId in linkedIds } + devAgents.filter { it.agentId !in linkedIds }
                                                } else {
                                                    devAgents
                                                }
                                                if (devProjects.isNotEmpty()) {
                                                    Row(
                                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                                                        verticalAlignment = Alignment.CenterVertically,
                                                    ) {
                                                        Text(L("所属项目", "Project"), fontSize = 11.5.sp, color = colors.inkTertiary)
                                                        SmallFilterChip(L("不归属", "None"), src.projectId.isNullOrBlank()) {
                                                            worksStore.updateTaskSource(devId, src.id, projectId = "")
                                                        }
                                                        devProjects.forEach { proj ->
                                                            SmallFilterChip(proj.name, src.projectId == proj.id) {
                                                                worksStore.updateTaskSource(devId, src.id, projectId = proj.id)
                                                            }
                                                        }
                                                    }
                                                    if (inheritedAgent != null) {
                                                        Text(
                                                            text = L("已自动关联项目 Agent：${inheritedAgent.title?.ifBlank { inheritedAgent.id } ?: inheritedAgent.id}", "Auto-linked to project Agent: ${inheritedAgent.title?.ifBlank { inheritedAgent.id } ?: inheritedAgent.id}"),
                                                            fontSize = 11.sp,
                                                            color = colors.runningEmerald,
                                                        )
                                                    } else if (linkedAgents.size > 1) {
                                                        Text(
                                                            text = L("该项目关联了 ${linkedAgents.size} 个 Agent，可在下方按需指定默认 Agent", "This project has ${linkedAgents.size} linked Agents; pick a default below if needed"),
                                                            fontSize = 11.sp,
                                                            color = colors.inkTertiary,
                                                        )
                                                    }
                                                }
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
                                                if (orderedAgents.isNotEmpty()) {
                                                    Row(
                                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                        modifier = Modifier.horizontalScroll(rememberScrollState()),
                                                        verticalAlignment = Alignment.CenterVertically,
                                                    ) {
                                                        Text(L("默认 Agent", "Default Agent"), fontSize = 11.5.sp, color = colors.inkTertiary)
                                                        val noneLabel = inheritedAgent?.let {
                                                            L("跟随项目（${it.title?.ifBlank { it.id } ?: it.id}）", "Follow Project (${it.title?.ifBlank { it.id } ?: it.id})")
                                                        } ?: L("无", "None")
                                                        SmallFilterChip(noneLabel, src.defaultAgentId.isNullOrBlank()) {
                                                            worksStore.updateTaskSource(devId, src.id, defaultAgentId = "")
                                                        }
                                                        orderedAgents.forEach { a ->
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
                            } else if (allProjects.isEmpty()) {
                                EmptyWorksPlaceholder(
                                    icon = Icons.Outlined.FolderOpen,
                                    title = L("暂无项目", "No projects yet"),
                                    subtitle = L("项目与桌面端 Agents Scope 共用同一项目实体，配置工作区目录或新建带项目名的需求即可联动。", "Projects sync directly with Desktop Agent scopes and workspace roots."),
                                )
                            } else {
                                LazyColumn(
                                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                                    verticalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    items(allProjects, key = { "${it.deviceId}:${it.projectId ?: it.name}" }) { proj ->
                                        val projNotes = allActiveNotes.filter {
                                            it.first == proj.deviceId && it.third.project.orEmpty().equals(proj.name, ignoreCase = true)
                                        }
                                        val sameHostTierIds = allProjects
                                            .filter { it.deviceId == proj.deviceId && it.isPinned == proj.isPinned }
                                            .mapNotNull { it.projectId }
                                        val tierIndex = proj.projectId?.let { sameHostTierIds.indexOf(it) } ?: -1
                                        var projMenuExpanded by remember(proj.deviceId, proj.projectId) { mutableStateOf(false) }
                                        Column(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(16.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(16.dp))
                                                .iosPressClickable { openProjectDrilldown(proj, ProjectSubView.REQUIREMENTS) }
                                                .padding(14.dp),
                                            verticalArrangement = Arrangement.spacedBy(8.dp),
                                        ) {
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                            ) {
                                                Box(
                                                    modifier = Modifier
                                                        .size(9.dp)
                                                        .clip(CircleShape)
                                                        .background(projectDotColor(proj.name)),
                                                )
                                                Text(
                                                    text = proj.name,
                                                    style = MaterialTheme.typography.titleSmall,
                                                    color = colors.inkPrimary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                    modifier = Modifier.weight(1f),
                                                )
                                                if (proj.isPinned) {
                                                    Icon(
                                                        imageVector = Icons.Outlined.PushPin,
                                                        contentDescription = L("已置顶", "Pinned"),
                                                        tint = colors.inkTertiary,
                                                        modifier = Modifier.size(14.dp),
                                                    )
                                                }
                                                if (proj.activeTaskCount > 0) {
                                                    Text(
                                                        text = L("${proj.activeTaskCount} 进行中", "${proj.activeTaskCount} active"),
                                                        fontSize = 11.sp,
                                                        fontWeight = FontWeight.Medium,
                                                        color = colors.runningEmerald,
                                                        modifier = Modifier
                                                            .clip(RoundedCornerShape(6.dp))
                                                            .background(colors.runningEmeraldSoft)
                                                            .padding(horizontal = 7.dp, vertical = 2.dp),
                                                    )
                                                }
                                                proj.projectId?.let { pid ->
                                                    Box {
                                                        IconButton(
                                                            onClick = { projMenuExpanded = true },
                                                            modifier = Modifier.size(26.dp),
                                                        ) {
                                                            Icon(
                                                                imageVector = Icons.Outlined.MoreVert,
                                                                contentDescription = L("项目操作", "Project actions"),
                                                                tint = colors.inkTertiary,
                                                                modifier = Modifier.size(17.dp),
                                                            )
                                                        }
                                                        DropdownMenu(
                                                            expanded = projMenuExpanded,
                                                            onDismissRequest = { projMenuExpanded = false },
                                                            containerColor = colors.surface,
                                                        ) {
                                                            DropdownMenuItem(
                                                                text = { Text(if (proj.isPinned) L("取消置顶", "Unpin Project") else L("置顶项目", "Pin Project"), color = colors.inkPrimary) },
                                                                onClick = {
                                                                    projMenuExpanded = false
                                                                    worksStore.togglePinProject(proj.deviceId, pid)
                                                                },
                                                            )
                                                            if (tierIndex > 0) {
                                                                DropdownMenuItem(
                                                                    text = { Text(L("移至顶部", "Move to Top"), color = colors.inkPrimary) },
                                                                    onClick = {
                                                                        projMenuExpanded = false
                                                                        worksStore.moveProjectToTop(proj.deviceId, pid, sameHostTierIds)
                                                                    },
                                                                )
                                                                DropdownMenuItem(
                                                                    text = { Text(L("上移", "Move Up"), color = colors.inkPrimary) },
                                                                    onClick = {
                                                                        projMenuExpanded = false
                                                                        worksStore.moveProject(proj.deviceId, pid, -1, sameHostTierIds)
                                                                    },
                                                                )
                                                            }
                                                            if (tierIndex >= 0 && tierIndex < sameHostTierIds.lastIndex) {
                                                                DropdownMenuItem(
                                                                    text = { Text(L("下移", "Move Down"), color = colors.inkPrimary) },
                                                                    onClick = {
                                                                        projMenuExpanded = false
                                                                        worksStore.moveProject(proj.deviceId, pid, 1, sameHostTierIds)
                                                                    },
                                                                )
                                                            }
                                                            if (worksStore.hasCustomProjectOrder(proj.deviceId)) {
                                                                DropdownMenuItem(
                                                                    text = { Text(L("恢复默认排序", "Reset Order"), color = colors.inkSecondary) },
                                                                    onClick = {
                                                                        projMenuExpanded = false
                                                                        worksStore.resetProjectOrder(proj.deviceId)
                                                                    },
                                                                )
                                                            }
                                                        }
                                                    }
                                                }
                                            }
                                            proj.scopeDisplay?.let { path ->
                                                Text(
                                                    text = path,
                                                    fontSize = 11.5.sp,
                                                    color = colors.inkTertiary,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis,
                                                )
                                            }
                                            if (proj.linkedAgents.isNotEmpty()) {
                                                Row(
                                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                    modifier = Modifier.horizontalScroll(rememberScrollState()),
                                                ) {
                                                    proj.linkedAgents.forEach { agent ->
                                                        Text(
                                                            text = "@${agent.title?.takeIf { it.isNotBlank() } ?: agent.id}",
                                                            fontSize = 11.sp,
                                                            color = colors.inkSecondary,
                                                            modifier = Modifier
                                                                .clip(RoundedCornerShape(6.dp))
                                                                .background(colors.surfaceInset)
                                                                .padding(horizontal = 7.dp, vertical = 2.dp),
                                                        )
                                                    }
                                                }
                                            }
                                            Row(
                                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                                modifier = Modifier.horizontalScroll(rememberScrollState()),
                                            ) {
                                                SmallFilterChip(L("需求列表 (${proj.openTaskCount})", "Requirements (${proj.openTaskCount})"), false) {
                                                    openProjectDrilldown(proj, ProjectSubView.REQUIREMENTS)
                                                }
                                                SmallFilterChip(L("看板", "Board"), false) {
                                                    openProjectDrilldown(proj, ProjectSubView.BOARD)
                                                }
                                                projNotes.take(2).forEach { (devId, _, note) ->
                                                    SmallFilterChip("📄 ${note.title.ifBlank { L("笔记", "Note") }}", false) {
                                                        onOpenNote(devId, note.id)
                                                    }
                                                }
                                            }
                                        }
                                    }
                                    val unboundSources = allSources.filter { it.third.projectId.isNullOrBlank() }
                                    if (unboundSources.isNotEmpty()) {
                                        item(key = "proj-unbound-sources") {
                                            Column(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clip(RoundedCornerShape(14.dp))
                                                    .background(colors.surface)
                                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                                    .iosPressClickable { showSourcesInProjects = true }
                                                    .padding(14.dp),
                                                verticalArrangement = Arrangement.spacedBy(4.dp),
                                            ) {
                                                Row(
                                                    modifier = Modifier.fillMaxWidth(),
                                                    horizontalArrangement = Arrangement.SpaceBetween,
                                                    verticalAlignment = Alignment.CenterVertically,
                                                ) {
                                                    Text(
                                                        text = L("待绑定共享项目的外部来源 (${unboundSources.size})", "Unbound External Sources (${unboundSources.size})"),
                                                        style = MaterialTheme.typography.titleSmall,
                                                        color = colors.inkPrimary,
                                                    )
                                                    Text(
                                                        text = L("去绑定 ›", "Bind ›"),
                                                        fontSize = 12.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.inkPrimary,
                                                    )
                                                }
                                                Text(
                                                    text = unboundSources.joinToString(" · ") { it.third.name.ifBlank { it.third.id } },
                                                    fontSize = 12.sp,
                                                    color = colors.inkSecondary,
                                                    maxLines = 2,
                                                    overflow = TextOverflow.Ellipsis,
                                                )
                                            }
                                        }
                                    }
                                    item { Spacer(Modifier.height(16.dp)) }
                                }
                            }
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
                                else -> if (noteScopeFilter == "free" && hasAnyProjectNotes) L("暂无自由笔记", "No free notes yet") else L("暂无工作笔记", "No notes yet")
                            },
                            subtitle = L("自由笔记独立于项目存在，点击右上角 + 随时记录想法，与桌面端三方合并无损互通。", "Free notes live independently from projects. Tap + to create a note synced with Desktop."),
                        )
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            items(allNotes, key = { "${it.first}:${it.third.id}" }) { (devId, devName, note) ->
                                val hasLocalDraft = worksState.noteDrafts.containsKey("$devId|${note.id}")
                                val isActiveNote = note.state != "archived" && note.state != "deleted"
                                val isPinned = isActiveNote && worksStore.isNotePinned(devId, note.id)
                                val isBookmark = isActiveNote && worksStore.isBookmarkNote(devId, note.id)
                                val isDraft = isActiveNote && worksStore.isDraftNote(devId, note.id)
                                val sameHostNoteTierIds = if (isActiveNote) {
                                    allNotes
                                        .filter { it.first == devId && worksStore.isNotePinned(devId, it.third.id) == isPinned }
                                        .map { it.third.id }
                                } else emptyList()
                                val noteTierIdx = sameHostNoteTierIds.indexOf(note.id)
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
                                        imageVector = when {
                                            isPinned -> Icons.Outlined.PushPin
                                            isBookmark -> Icons.Outlined.Bookmark
                                            else -> Icons.AutoMirrored.Outlined.Article
                                        },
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
                                            if (isPinned) {
                                                Text(L("已置顶", "Pinned"), fontSize = 11.sp, color = colors.inkSecondary)
                                            }
                                            if (isBookmark) {
                                                Text(L("默认收藏", "Default Bookmark"), fontSize = 11.sp, color = colors.inkSecondary)
                                            }
                                            if (isDraft) {
                                                Text(L("默认草稿", "Drafts"), fontSize = 11.sp, color = colors.inkSecondary)
                                            }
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
                                            if (isActiveNote) {
                                                DropdownMenuItem(
                                                    text = { Text(if (isPinned) L("取消置顶", "Unpin Note") else L("置顶笔记", "Pin Note"), color = colors.inkPrimary) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.togglePinNote(devId, note.id)
                                                    },
                                                )
                                                DropdownMenuItem(
                                                    text = { Text(if (isBookmark) L("取消默认收藏笔记", "Unset Default Bookmark") else L("设为默认收藏笔记", "Set as Default Bookmark"), color = colors.inkPrimary) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.setBookmarkNote(devId, if (isBookmark) "" else note.id)
                                                    },
                                                )
                                                DropdownMenuItem(
                                                    text = { Text(if (isDraft) L("取消默认草稿笔记", "Unset Default Drafts") else L("设为默认草稿笔记", "Set as Default Drafts"), color = colors.inkPrimary) },
                                                    onClick = {
                                                        noteMenuExpanded = false
                                                        worksStore.setDraftNote(devId, if (isDraft) "" else note.id)
                                                    },
                                                )
                                                if (noteTierIdx > 0) {
                                                    DropdownMenuItem(
                                                        text = { Text(L("上移", "Move Up"), color = colors.inkPrimary) },
                                                        onClick = {
                                                            noteMenuExpanded = false
                                                            worksStore.moveNote(devId, note.id, -1, sameHostNoteTierIds)
                                                        },
                                                    )
                                                }
                                                if (noteTierIdx >= 0 && noteTierIdx < sameHostNoteTierIds.lastIndex) {
                                                    DropdownMenuItem(
                                                        text = { Text(L("下移", "Move Down"), color = colors.inkPrimary) },
                                                        onClick = {
                                                            noteMenuExpanded = false
                                                            worksStore.moveNote(devId, note.id, 1, sameHostNoteTierIds)
                                                        },
                                                    )
                                                }
                                                if (worksStore.hasCustomNoteOrder(devId)) {
                                                    DropdownMenuItem(
                                                        text = { Text(L("恢复默认排序", "Reset Order"), color = colors.inkSecondary) },
                                                        onClick = {
                                                            noteMenuExpanded = false
                                                            worksStore.resetNoteOrder(devId)
                                                        },
                                                    )
                                                }
                                            }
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
            }
        }

        // Batch Action Bar
        if (batchMode && showTaskToolbar) {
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
        val defaultDeviceId = activeProject?.deviceId ?: deviceFilter ?: state.hostDevices.firstOrNull()?.id
        if (defaultDeviceId != null) {
            CreateWorkItemModal(
                hosts = state.hostDevices,
                initialDeviceId = defaultDeviceId,
                initialProject = createTaskInitialProject,
                knownProjects = allProjects.map { it.name }.distinct(),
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
        val defaultDeviceId = activeProject?.deviceId ?: deviceFilter ?: state.hostDevices.firstOrNull()?.id
        if (defaultDeviceId != null) {
            CreateNoteModal(
                hosts = state.hostDevices,
                initialDeviceId = defaultDeviceId,
                initialProject = createNoteInitialProject,
                knownProjects = allProjects.map { it.name }.distinct(),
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
        BoundWorkTaskDetailSheet(
            initialTask = initialTask,
            store = store,
            state = state,
            onOpenNote = onOpenNote,
            onDismiss = { selectedTask = null },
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
    initialProject: String = "",
    knownProjects: List<String> = emptyList(),
    onDismiss: () -> Unit,
    onCreate: (deviceId: String, title: String, body: String?, project: String?, priority: String?) -> Unit,
) {
    val colors = LeverTheme.colors
    var deviceId by remember { mutableStateOf(initialDeviceId) }
    var title by remember { mutableStateOf("") }
    var body by remember { mutableStateOf("") }
    var project by remember(initialProject) { mutableStateOf(initialProject) }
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
            OutlinedTextField(value = project, onValueChange = { project = it }, label = { Text(L("所属项目（可选）", "Project (optional)")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            if (knownProjects.isNotEmpty()) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    knownProjects.take(8).forEach { name ->
                        SmallFilterChip(name, project.equals(name, ignoreCase = true)) { project = name }
                    }
                }
            }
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
    initialProject: String = "",
    knownProjects: List<String> = emptyList(),
    onDismiss: () -> Unit,
    onCreate: (deviceId: String, title: String, project: String?) -> Unit,
) {
    val colors = LeverTheme.colors
    var deviceId by remember { mutableStateOf(initialDeviceId) }
    var title by remember { mutableStateOf("") }
    var project by remember(initialProject) { mutableStateOf(initialProject) }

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
            OutlinedTextField(value = project, onValueChange = { project = it }, label = { Text(L("所属项目（留空则为自由笔记）", "Project (blank = Free Note)")) }, singleLine = true, modifier = Modifier.fillMaxWidth(), shape = RoundedCornerShape(12.dp))
            if (knownProjects.isNotEmpty()) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    SmallFilterChip(L("自由笔记", "Free Note"), project.isBlank()) { project = "" }
                    knownProjects.take(8).forEach { name ->
                        SmallFilterChip(name, project.equals(name, ignoreCase = true)) { project = name }
                    }
                }
            }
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

@Composable
internal fun BoundWorkTaskDetailSheet(
    initialTask: UnifiedTaskItem,
    store: LeverStore,
    state: LeverUiState,
    onOpenNote: ((deviceId: String, noteId: String) -> Unit)? = null,
    onDismiss: () -> Unit,
) {
    val worksStore = store.worksStore
    val worksState by worksStore.state.collectAsState()
    val task = worksState.unifiedTasks.firstOrNull { it.compositeId == initialTask.compositeId } ?: initialTask
    val hostOnline = store.deviceById(task.deviceId)?.online == true
    val canMutateCompletion = worksStore.canMutateTaskCompletion(task)
    val canMutateAutomation = worksStore.canMutateAutomationState(task)
    TaskDetailModal(
        task = task,
        agents = state.feedRows.filter { it.device.id == task.deviceId },
        hostOnline = hostOnline,
        onDismiss = onDismiss,
        onToggleDone = if (canMutateCompletion) {
            {
                worksStore.toggleTaskDone(task)
                onDismiss()
            }
        } else null,
        onAccept = if (task.boardStatus == "triage") {
            {
                worksStore.updateIssue(task.deviceId, task.taskId, action = "accept", successBanner = L("已采纳进看板", "Accepted to board"))
                onDismiss()
            }
        } else null,
        onReturnToTodo = if (canMutateCompletion && task.sourceKind != "automation" && (task.boardStatus in setOf("review", "done", "attention") || (task.done && !task.isArchived))) {
            {
                worksStore.updateIssue(task.deviceId, task.taskId, action = "return_to_todo", successBanner = L("已退回待办", "Returned to To-Do"))
                onDismiss()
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
            onDismiss()
        },
        onUnsnooze = if (task.isSnoozed()) {
            {
                worksStore.snoozeTask(task.deviceId, task.taskId, 0L)
                onDismiss()
            }
        } else null,
        onToggleArchive = if (canMutateAutomation) {
            {
                worksStore.updateIssue(
                    task.deviceId,
                    task.taskId,
                    archived = !task.isArchived,
                    successBanner = if (task.isArchived) L("已重新打开", "Reopened") else L("已归档", "Archived"),
                )
                onDismiss()
            }
        } else null,
        onCancel = if (!task.isCompletedOrClosed && !task.isDecisionClosed && task.sourceKind != "automation") {
            {
                worksStore.cancelIssue(task.deviceId, task.taskId)
                onDismiss()
            }
        } else null,
        onReopen = if ((task.isDecisionClosed || task.isArchived || task.done) && canMutateAutomation && (!task.done || canMutateCompletion)) {
            {
                worksStore.reopenIssue(task.deviceId, task.taskId)
                onDismiss()
            }
        } else null,
        onDispatch = { agentId, mode ->
            worksStore.dispatchTaskToAgent(task.deviceId, task.taskId, agentId, mode = mode)
            onDismiss()
        },
        onOpenLinkedNote = onOpenNote?.let { open ->
            task.noteId?.takeIf { it.isNotBlank() }?.let { noteId ->
                {
                    onDismiss()
                    open(task.deviceId, noteId)
                }
            }
        },
        onDelete = if (task.sourceKind != "automation") {
            {
                worksStore.deleteWorkItem(task.deviceId, task.taskId)
                onDismiss()
            }
        } else null,
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TaskDetailModal(
    task: UnifiedTaskItem,
    agents: List<AgentFeedRow>,
    hostOnline: Boolean,
    onDismiss: () -> Unit,
    onToggleDone: (() -> Unit)?,
    onAccept: (() -> Unit)?,
    onReturnToTodo: (() -> Unit)?,
    onUpdateContent: (title: String, body: String, project: String) -> Unit,
    onSetDeadline: (dueAt: Long?, dueDate: String?) -> Unit,
    onUpdatePriority: (String) -> Unit,
    onUpdateAssignee: (String) -> Unit,
    onUpdateLocalNote: (String) -> Unit,
    onSnoozeMinutes: (Int) -> Unit,
    onUnsnooze: (() -> Unit)?,
    onToggleArchive: (() -> Unit)?,
    onCancel: (() -> Unit)? = null,
    onReopen: (() -> Unit)? = null,
    onDispatch: (agentId: String, mode: String?) -> Unit,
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
    var dispatchKind by remember(task.taskId) { mutableStateOf("run") } // run | plan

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
                if (onReopen != null) {
                    SmallFilterChip(L("重新打开", "Reopen"), true, onReopen)
                } else if (onToggleDone != null) {
                    SmallFilterChip(if (task.done) L("标记未完成", "Mark Incomplete") else L("标记完成", "Mark Done"), false, onToggleDone)
                }
                if (onUnsnooze != null) {
                    SmallFilterChip(L("取消暂缓", "Unsnooze"), false, onUnsnooze)
                } else if (!task.isCompletedOrClosed) {
                    SmallFilterChip(L("暂缓 1 小时", "Snooze 1h"), false) { onSnoozeMinutes(60) }
                    SmallFilterChip(L("暂缓 3 小时", "Snooze 3h"), false) { onSnoozeMinutes(180) }
                    SmallFilterChip(L("暂缓至明天", "Snooze Tomorrow"), false) { onSnoozeMinutes(24 * 60) }
                }
                if (onCancel != null) {
                    SmallFilterChip(L("取消需求", "Cancel"), false, onCancel)
                }
                if (onToggleArchive != null) {
                    SmallFilterChip(if (task.isArchived) L("取消归档", "Unarchive") else L("归档", "Archive"), false, onToggleArchive)
                }
            }

            if (task.isDecisionClosed && !task.decisionReason.isNullOrBlank()) {
                Text(
                    text = (if (task.isDuplicate) L("重复说明：", "Duplicate note: ") else L("取消原因：", "Cancelled reason: ")) + task.decisionReason,
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(horizontal = 11.dp, vertical = 8.dp),
                )
            }

            if (agents.isNotEmpty() && task.sourceKind != "automation") {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(
                        text = if (hostOnline) L("派发给 Agent", "Dispatch to Agent") else L("派发给 Agent（设备离线）", "Dispatch to Agent (offline)"),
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
                            listOf(
                                "run" to L("立即执行", "Run Now"),
                                "plan" to L("先出方案", "Plan"),
                            ).forEach { (kind, lbl) ->
                                val picked = dispatchKind == kind
                                Text(
                                    text = lbl,
                                    fontSize = 11.sp,
                                    fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                                    color = if (picked) colors.inkPrimary else colors.inkTertiary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .background(if (picked) colors.segmentedThumb else Color.Transparent)
                                        .iosPressClickable { dispatchKind = kind }
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                )
                            }
                        }
                    }
                }
                if (hostOnline) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                        agents.forEach { a ->
                            SmallFilterChip(a.name, false) {
                                onDispatch(a.agentId, if (dispatchKind == "plan") "plan" else null)
                            }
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
