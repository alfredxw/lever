package app.lever.mobile.ui.automations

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
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.chat.InteractiveRequestCard
import app.lever.mobile.ui.chat.MarkdownContentView
import kotlinx.coroutines.launch

private enum class AutomationTab {
    RUNS,
    PLANS;

    val label: String
        get() = when (this) {
            RUNS -> L("产物记录", "Outputs")
            PLANS -> L("计划列表", "Plans")
        }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AutomationsScreen(
    store: LeverStore,
    state: LeverUiState,
    worksStore: WorksStore,
    onOpenPending: ((MasterAttentionFilter) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val worksState by worksStore.state.collectAsState()

    var activeTab by remember { mutableStateOf(AutomationTab.RUNS) }
    var selectedRun by remember { mutableStateOf<Pair<String, AutomationRun>?>(null) }
    var editingPlan by remember { mutableStateOf<Pair<String, Automation?>?>(null) }
    var memoryPlan by remember { mutableStateOf<Pair<String, Automation>?>(null) }

    val deviceFilter = remember(worksState.automationsDeviceFilter, state.hostDevices) {
        worksState.automationsDeviceFilter?.takeIf { id -> state.hostDevices.any { it.id == id } }
    }

    val runs = remember(worksState.automationsByDevice, deviceFilter) {
        buildList {
            for ((devId, snap) in worksState.automationsByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.runs.forEach { add(Triple(devId, devName, it)) }
            }
        }.sortedByDescending { LeverDate.timestamp(it.third.createdAt) }
    }

    val plans = remember(worksState.automationsByDevice, deviceFilter) {
        buildList {
            for ((devId, snap) in worksState.automationsByDevice) {
                if (deviceFilter != null && devId != deviceFilter) continue
                val devName = store.deviceById(devId)?.name ?: devId
                snap.automations.forEach { add(Triple(devId, devName, it)) }
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Text(L("自动化", "Automations"), style = MaterialTheme.typography.headlineSmall, color = colors.inkPrimary)
            val adminDevices = remember(state.hostDevices) {
                state.hostDevices.filter { it.online && !it.draining && it.node?.accessLevel == "admin" }
            }
            val defaultAdminDevice = adminDevices.firstOrNull { it.id == deviceFilter } ?: adminDevices.firstOrNull()
            if (defaultAdminDevice != null) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(36.dp)
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            editingPlan = defaultAdminDevice.id to null
                        },
                ) {
                    Icon(Icons.Outlined.Add, contentDescription = L("新建自动化", "New Automation"), tint = colors.inkPrimary, modifier = Modifier.size(20.dp))
                }
            }
        }

        // Cross-device Filter Pills (hidden when single device)
        if (state.hostDevices.size > 1) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                listOf(null to L("全部设备", "All Devices"))
                    .plus(state.hostDevices.map { it.id to it.name.ifBlank { it.id } })
                    .forEach { (id, label) ->
                        val picked = deviceFilter == id
                        Text(
                            text = label,
                            fontSize = 12.sp,
                            fontWeight = if (picked) FontWeight.SemiBold else FontWeight.Normal,
                            color = if (picked) colors.userBubbleInk else colors.inkSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .background(if (picked) colors.userBubbleBg else colors.surface)
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                .iosPressClickable { worksStore.selectAutomationsDeviceFilter(id) }
                                .padding(horizontal = 11.dp, vertical = 5.dp),
                        )
                    }
            }
        }

        // Segmented Tabs
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 4.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(colors.surfaceInset)
                .padding(3.dp),
        ) {
            AutomationTab.entries.forEach { tab ->
                val picked = activeTab == tab
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .weight(1f)
                        .clip(RoundedCornerShape(9.dp))
                        .background(if (picked) colors.segmentedThumb else Color.Transparent)
                        .iosPressClickable { activeTab = tab }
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

        PullToRefreshBox(
            isRefreshing = worksState.isSyncing,
            onRefresh = { worksStore.refreshAll(silent = false) },
            modifier = Modifier.weight(1f),
        ) {
            when (activeTab) {
                AutomationTab.RUNS -> {
                    val pendingAutoCount = remember(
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
                        ).automationCount
                    }
                    if (runs.isEmpty()) {
                        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                            Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.padding(32.dp)) {
                                Icon(Icons.Outlined.Bolt, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(36.dp))
                                Spacer(Modifier.height(10.dp))
                                Text(L("暂无自动化运行记录", "No automation runs yet"), style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                            }
                        }
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (pendingAutoCount > 0 && onOpenPending != null) {
                                item(key = "pending-auto-banner") {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(13.dp))
                                            .background(colors.surface)
                                            .border(0.6.dp, colors.hairlineStrong, RoundedCornerShape(13.dp))
                                            .iosPressClickable {
                                                LeverHaptics.light(view)
                                                onOpenPending(MasterAttentionFilter.AUTOMATION)
                                            }
                                            .padding(horizontal = 13.dp, vertical = 10.dp),
                                    ) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                                            Box(Modifier.size(7.dp).clip(CircleShape).background(colors.approvalAmber))
                                            Text(
                                                text = L("有 $pendingAutoCount 条自动化产物待确认", "$pendingAutoCount automation outputs awaiting review"),
                                                fontSize = 13.sp,
                                                fontWeight = FontWeight.SemiBold,
                                                color = colors.inkPrimary,
                                            )
                                        }
                                        Text(L("去处理 ›", "Review ›"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
                                    }
                                }
                            }
                            items(runs, key = { "${it.first}:${it.third.id}" }) { (devId, devName, run) ->
                                val statusColor = when (run.status) {
                                    "waiting_user" -> colors.approvalAmber
                                    "failed" -> colors.unreadRed
                                    "running", "starting" -> colors.runningEmerald
                                    else -> colors.inkTertiary
                                }
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                        .iosPressClickable { selectedRun = devId to run }
                                        .padding(14.dp),
                                    verticalArrangement = Arrangement.spacedBy(5.dp),
                                ) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                    ) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.weight(1f)) {
                                            Box(Modifier.size(7.dp).clip(CircleShape).background(statusColor))
                                            Text(run.name.ifBlank { run.automationId }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                        }
                                        Text(LeverDate.compact(run.createdAt), fontSize = 11.sp, color = colors.inkTertiary)
                                    }
                                    val snippet = run.summary?.takeIf { it.isNotBlank() } ?: run.error ?: runStatusLabel(run.status)
                                    Text(
                                        text = stripMarkdownPreview(snippet),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = if (!run.error.isNullOrBlank()) colors.unreadRed else colors.inkSecondary,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                                        Text(runStatusLabel(run.status), fontSize = 11.sp, color = statusColor, fontWeight = FontWeight.Medium)
                                        if (run.done == true) {
                                            Text(L("已处理", "Done"), fontSize = 11.sp, color = colors.inkTertiary)
                                        }
                                        if (state.hostDevices.size > 1) {
                                            Text(devName, fontSize = 11.sp, color = colors.inkTertiary)
                                        }
                                    }
                                }
                            }
                            item { Spacer(Modifier.height(16.dp)) }
                        }
                    }
                }

                AutomationTab.PLANS -> {
                    if (plans.isEmpty()) {
                        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                            Text(L("暂无自动化计划", "No automation plans yet"), color = colors.inkTertiary)
                        }
                    } else {
                        LazyColumn(
                            contentPadding = PaddingValues(horizontal = 14.dp, vertical = 8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            items(plans, key = { "${it.first}:${it.third.id}" }) { (devId, devName, plan) ->
                                val isAdmin = store.deviceById(devId)?.node?.accessLevel == "admin"
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                        .padding(14.dp),
                                    verticalArrangement = Arrangement.spacedBy(6.dp),
                                ) {
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween,
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(plan.name.ifBlank { plan.id }, style = MaterialTheme.typography.titleSmall, color = colors.inkPrimary)
                                            Text(
                                                text = AutomationScheduleCodec.describeTrigger(plan.trigger) + if (state.hostDevices.size > 1) " · $devName" else "",
                                                style = MaterialTheme.typography.bodySmall,
                                                color = colors.inkTertiary,
                                            )
                                        }
                                        Switch(
                                            checked = plan.enabled,
                                            onCheckedChange = {
                                                LeverHaptics.light(view)
                                                worksStore.toggleAutomation(devId, plan)
                                            },
                                            enabled = isAdmin,
                                        )
                                    }
                                    if (plan.prompt.isNotBlank()) {
                                        Text(plan.prompt, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                    }
                                    plan.error?.takeIf { it.isNotBlank() }?.let { err ->
                                        Text(err, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                                    }
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        if (isAdmin) {
                                            Text(
                                                text = L("立即运行", "Run Now"),
                                                fontSize = 12.sp,
                                                fontWeight = FontWeight.Medium,
                                                color = colors.inkPrimary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(colors.surfaceInset)
                                                    .iosPressClickable {
                                                        LeverHaptics.confirm(view)
                                                        worksStore.runAutomationNow(devId, plan.id)
                                                    }
                                                    .padding(horizontal = 10.dp, vertical = 5.dp),
                                            )
                                            Text(
                                                text = L("编辑", "Edit"),
                                                fontSize = 12.sp,
                                                color = colors.inkSecondary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(colors.surfaceInset)
                                                    .iosPressClickable { editingPlan = devId to plan }
                                                    .padding(horizontal = 10.dp, vertical = 5.dp),
                                            )
                                        }
                                        if (plan.supportsMemory) {
                                            Text(
                                                text = if (plan.isMemoryEnabled) L("记忆 · 开", "Memory · On") else L("记忆", "Memory"),
                                                fontSize = 12.sp,
                                                color = colors.inkSecondary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(8.dp))
                                                    .background(colors.surfaceInset)
                                                    .iosPressClickable { memoryPlan = devId to plan }
                                                    .padding(horizontal = 10.dp, vertical = 5.dp),
                                            )
                                        }
                                        if (!isAdmin) {
                                            Text(L("需桌面端授予管理员权限以编辑或运行", "Admin permission from Desktop required to edit or run"), fontSize = 11.sp, color = colors.inkTertiary)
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
    }

    // Run Reader BottomSheet with inline approvals & active run actions
    selectedRun?.let { (devId, initialRun) ->
        val run = worksState.automationsByDevice[devId]?.runs?.firstOrNull { it.id == initialRun.id } ?: initialRun
        val exec = run.execution
        var pendingRequests by remember(devId, run.id) { mutableStateOf<List<ArchiveRecord>>(emptyList()) }
        var requestsRefreshToken by remember(devId, run.id) { mutableIntStateOf(0) }

        LaunchedEffect(devId, run.id, exec?.chatId, exec?.runId, run.status, requestsRefreshToken) {
            if (exec != null && (run.status == "waiting_user" || run.status == "running" || run.status == "starting" || run.status == "paused")) {
                pendingRequests = store.fetchRunPendingRequests(
                    deviceId = devId,
                    chatId = exec.chatId,
                    sessionId = exec.sessionId,
                    isTopic = exec.topic == true,
                    runId = exec.runId,
                )
            } else {
                pendingRequests = emptyList()
            }
        }

        ModalBottomSheet(
            onDismissRequest = { selectedRun = null },
            containerColor = colors.surface,
            sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .fillMaxHeight(0.84f)
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp)
                    .padding(bottom = 28.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(run.name, style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary, modifier = Modifier.weight(1f))
                    TextButton(
                        onClick = {
                            worksStore.markAutomationRunDone(devId, run.id, done = run.done != true)
                            selectedRun = null
                        },
                    ) {
                        Text(if (run.done == true) L("标为未处理", "Mark Undone") else L("标为已处理", "Mark Done"), color = colors.inkPrimary)
                    }
                }
                Text("${runStatusLabel(run.status)} · ${LeverDate.compact(run.createdAt)}", style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)

                // Live run controls (Stop / Pause / Resume / Retry)
                if (exec != null && exec.runId.isNotBlank()) {
                    val isActive = run.status in setOf("running", "starting", "waiting_user", "queued")
                    val isPaused = run.status == "paused"
                    val isRetryable = run.status in setOf("failed", "cancelled")
                    if (isActive || isPaused || isRetryable) {
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                        ) {
                            if (isActive && run.canPause == true) {
                                OutlinedButton(
                                    onClick = {
                                        store.sendRunAction("pause", devId, exec.chatId, false, exec.runId)
                                        worksStore.refreshAll(silent = true)
                                    },
                                    shape = RoundedCornerShape(10.dp),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Text(L("暂停", "Pause"), fontSize = 12.5.sp)
                                }
                            }
                            if (isPaused) {
                                Button(
                                    onClick = {
                                        store.sendRunAction("resume", devId, exec.chatId, false, exec.runId)
                                        worksStore.refreshAll(silent = true)
                                    },
                                    shape = RoundedCornerShape(10.dp),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Text(L("继续", "Resume"), fontSize = 12.5.sp)
                                }
                            }
                            if (isActive || isPaused) {
                                OutlinedButton(
                                    onClick = {
                                        store.sendRunAction("cancel", devId, exec.chatId, false, exec.runId)
                                        worksStore.refreshAll(silent = true)
                                    },
                                    shape = RoundedCornerShape(10.dp),
                                    colors = ButtonDefaults.outlinedButtonColors(contentColor = colors.unreadRed),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Text(L("停止运行", "Stop Run"), fontSize = 12.5.sp)
                                }
                            }
                            if (isRetryable) {
                                Button(
                                    onClick = {
                                        store.sendRunAction("retry", devId, exec.chatId, false, exec.runId)
                                        worksStore.refreshAll(silent = true)
                                    },
                                    shape = RoundedCornerShape(10.dp),
                                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                ) {
                                    Text(L("重试", "Retry"), fontSize = 12.5.sp)
                                }
                            }
                        }
                    }
                }

                run.followUps.orEmpty().forEach { follow ->
                    Text(follow.title, fontWeight = FontWeight.SemiBold)
                    Text(when (follow.state) {
                        "wait" -> L("等待进展", "Waiting")
                        "resolve" -> L("已自动收起", "Resolved automatically")
                        else -> L("跟进中", "Following")
                    }, color = colors.inkSecondary)
                    follow.reason?.let { Text(it) }
                    follow.checkAt?.let { Text(java.text.DateFormat.getDateTimeInstance().format(java.util.Date(it * 1000))) }
                    if (follow.state != "active" && run.done != true) {
                        TextButton(onClick = { worksStore.restoreReminder(devId, run.id, follow.revision) }) {
                            Text(L("恢复提醒", "Restore reminder"))
                        }
                    }
                }

                // Inline Pending Approvals / Questions
                if (pendingRequests.isNotEmpty() && exec != null) {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(
                            L("待审批与提问 (${pendingRequests.size})", "Pending Approvals (${pendingRequests.size})"),
                            style = MaterialTheme.typography.labelMedium,
                            color = colors.approvalAmber,
                        )
                        pendingRequests.forEach { req ->
                            InteractiveRequestCard(
                                uploadStore = store, uploadDevice = devId,
                                request = req,
                                onSubmitAnswer = { answer, allowRun ->
                                    store.answerRequest(devId, exec.chatId, false, req, answer, allowRun)
                                    pendingRequests = pendingRequests.filterNot { it.id == req.id }
                                    worksStore.refreshAll(silent = true)
                                },
                                onCancelTimeout = {
                                    store.cancelRequestTimeout(devId, exec.chatId, false, req)
                                },
                                onClarify = { q ->
                                    store.clarifyRequest(devId, exec.chatId, false, req.id, q).also {
                                        requestsRefreshToken++
                                    }
                                },
                            )
                        }
                    }
                }

                run.summary?.takeIf { it.isNotBlank() }?.let { summary ->
                    MarkdownContentView(text = summary)
                }
                run.error?.takeIf { it.isNotBlank() }?.let { err ->
                    Text(err, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                }
                exec?.let { ex ->
                    Button(
                        onClick = {
                            selectedRun = null
                            store.openChat(
                                ChatRoute(
                                    deviceId = devId,
                                    agentId = ex.agentId,
                                    chatId = ex.chatId,
                                    initialTopicId = if (ex.topic == true) ex.sessionId else null,
                                ),
                            )
                        },
                        modifier = Modifier.fillMaxWidth(),
                        shape = RoundedCornerShape(12.dp),
                    ) {
                        Text(L("查看关联对话", "Open Linked Chat"))
                    }
                }
            }
        }
    }

    // Create / Edit Automation Sheet
    editingPlan?.let { (devId, existing) ->
        val adminDevices = state.hostDevices.filter { it.online && !it.draining && it.node?.accessLevel == "admin" }
        AutomationEditorSheet(
            adminDevices = adminDevices.ifEmpty { listOfNotNull(store.deviceById(devId)) },
            initialDeviceId = devId,
            existing = existing,
            isChannelSession = store.isChannelSession(
                devId,
                existing?.destination?.chatId,
                existing?.destination?.sessionId,
            ),
            agentsForDevice = { targetDevId -> state.feedRows.filter { it.device.id == targetDevId } },
            onCopyToast = { msg -> store.showBanner(msg) },
            onDismiss = { editingPlan = null },
            onSave = { targetDevId, input ->
                scope.launch {
                    worksStore.saveAutomation(targetDevId, existing?.id, input)
                        .onSuccess { editingPlan = null }
                        .onFailure { store.showBanner(it.message ?: L("保存自动化失败", "Failed to save automation")) }
                }
            },
            onDelete = if (existing != null) {
                { targetDevId, plan ->
                    editingPlan = null
                    worksStore.archiveAutomation(targetDevId, plan.id, L("已删除自动化计划", "Automation deleted"))
                }
            } else null,
        )
    }

    // Automation Memory Sheet
    memoryPlan?.let { (devId, plan) ->
        val isAdmin = store.deviceById(devId)?.node?.accessLevel == "admin"
        val livePlan = worksState.automationsByDevice[devId]?.automations?.find { it.id == plan.id } ?: plan
        AutomationMemoryModal(
            deviceId = devId,
            plan = livePlan,
            isAdmin = isAdmin,
            worksStore = worksStore,
            onDismiss = { memoryPlan = null },
            onError = { store.showBanner(it) },
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AutomationMemoryModal(
    deviceId: String,
    plan: Automation,
    isAdmin: Boolean,
    worksStore: WorksStore,
    onDismiss: () -> Unit,
    onError: (String) -> Unit,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    var loading by remember(plan.id) { mutableStateOf(true) }
    var saving by remember(plan.id) { mutableStateOf(false) }
    var toggling by remember(plan.id) { mutableStateOf(false) }
    var draft by remember(plan.id) { mutableStateOf("") }
    var savedContent by remember(plan.id) { mutableStateOf("") }
    var maxBytes by remember(plan.id) { mutableStateOf(16384) }

    LaunchedEffect(deviceId, plan.id) {
        loading = true
        worksStore.fetchAutomationMemory(deviceId, plan.id)
            .onSuccess { mem ->
                draft = mem.content
                savedContent = mem.content
                if (mem.maxBytes > 0) maxBytes = mem.maxBytes
            }
            .onFailure { onError(it.message ?: L("读取跨轮记忆失败", "Failed to load memory")) }
        loading = false
    }

    val draftBytes = draft.toByteArray(Charsets.UTF_8).size
    val overLimit = draftBytes > maxBytes
    val dirty = draft != savedContent

    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = colors.surface) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.82f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(L("跨轮记忆（MEMORY.md）", "Cross-Run Memory (MEMORY.md)"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                    Text(plan.name.ifBlank { plan.id }, style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                }
                Switch(
                    checked = plan.isMemoryEnabled,
                    enabled = isAdmin && !toggling,
                    onCheckedChange = { enabled ->
                        toggling = true
                        scope.launch {
                            worksStore.setAutomationMemoryEnabled(deviceId, plan.id, enabled)
                                .onFailure { onError(it.message ?: L("更新记忆开关失败", "Failed to update memory setting")) }
                            toggling = false
                        }
                    },
                )
            }
            if (!plan.isMemoryEnabled) {
                Text(L("跨轮记忆已关闭，运行自动化时不会注入以下内容；重新开启即可恢复。", "Cross-run memory is off and won't be injected on runs; re-enable anytime."), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
            }
            Text(
                text = if (draftBytes == 0) L("空", "Empty") else "$draftBytes / $maxBytes B",
                style = MaterialTheme.typography.labelSmall,
                color = if (overLimit) colors.unreadRed else colors.inkTertiary,
            )
            if (loading) {
                CircularProgressIndicator(modifier = Modifier.align(Alignment.CenterHorizontally))
            } else {
                OutlinedTextField(
                    value = draft,
                    onValueChange = { if (isAdmin) draft = it },
                    readOnly = !isAdmin,
                    minLines = 8,
                    maxLines = 16,
                    modifier = Modifier.fillMaxWidth(),
                    shape = RoundedCornerShape(12.dp),
                    placeholder = { Text(L("记录已汇报条目、已否决想法或跨轮状态…", "Track reported items, rejected ideas, or state across runs…")) },
                )
            }
            if (isAdmin && !loading) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    if (savedContent.isNotBlank()) {
                        OutlinedButton(
                            onClick = {
                                saving = true
                                scope.launch {
                                    worksStore.saveAutomationMemory(deviceId, plan.id, "")
                                        .onSuccess { mem ->
                                            draft = mem.content
                                            savedContent = mem.content
                                        }
                                        .onFailure { onError(it.message ?: L("清空失败", "Failed to clear")) }
                                    saving = false
                                }
                            },
                            enabled = !saving,
                            shape = RoundedCornerShape(12.dp),
                        ) {
                            Text(L("清空", "Clear"))
                        }
                    }
                    Button(
                        onClick = {
                            saving = true
                            scope.launch {
                                worksStore.saveAutomationMemory(deviceId, plan.id, draft)
                                    .onSuccess { mem ->
                                        draft = mem.content
                                        savedContent = mem.content
                                    }
                                    .onFailure { onError(it.message ?: L("保存失败", "Failed to save")) }
                                saving = false
                            }
                        },
                        enabled = dirty && !overLimit && !saving,
                        modifier = Modifier.weight(1f).height(46.dp),
                        shape = RoundedCornerShape(12.dp),
                    ) {
                        Text(if (saving) L("保存中…", "Saving…") else L("保存记忆", "Save Memory"))
                    }
                }
            }
        }
    }
}
