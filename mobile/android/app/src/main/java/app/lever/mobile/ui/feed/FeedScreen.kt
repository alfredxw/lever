package app.lever.mobile.ui.feed

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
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
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.chat.MasterFeedRightPill
import app.lever.mobile.ui.chat.MasterFeedRowTelemetry
import app.lever.mobile.ui.chat.MasterPadBottomSheet
import app.lever.mobile.ui.chat.MasterWorkingBars

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun FeedScreen(
    store: LeverStore,
    state: LeverUiState,
    onOpenSearch: () -> Unit,
    onOpenCreateAgent: (() -> Unit)? = null,
    onOpenPending: ((MasterAttentionFilter) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    var showSortMenu by remember { mutableStateOf(false) }
    var showReorderSheet by remember { mutableStateOf(false) }
    var showAttentionSheet by remember { mutableStateOf(false) }
    var showMasterPadSheet by remember { mutableStateOf(false) }
    var showHiddenAgents by remember { mutableStateOf(false) }
    val canCreateAgent = remember(state.hostDevices) {
        state.hostDevices.any { it.online && !it.draining && it.node?.supportsAgentManage == true }
    }

    val hosts = state.hostDevices
    val activeDeviceIds = remember(hosts, state.excludedFeedDeviceIds) {
        if (hosts.size <= 1) hosts.mapTo(LinkedHashSet()) { it.id }
        else hosts.asSequence().map { it.id }.filter { it !in state.excludedFeedDeviceIds }.toSet()
    }
    val isDeviceFiltered = hosts.size > 1 && activeDeviceIds.size < hosts.size
    val showDeviceTag = hosts.size > 1 && activeDeviceIds.size != 1

    val deviceScopedRows = remember(state.feedRows, hosts.size, activeDeviceIds) {
        if (hosts.size <= 1) state.feedRows else state.feedRows.filter { it.device.id in activeDeviceIds }
    }
    val filteredRows = remember(deviceScopedRows, state.hiddenAgentKeys) {
        deviceScopedRows.filter { it.id !in state.hiddenAgentKeys }
    }
    val hiddenRows = remember(deviceScopedRows, state.hiddenAgentKeys) {
        deviceScopedRows.filter { it.id in state.hiddenAgentKeys }
    }

    // Option A: Hidden agents still surface pending approvals/questions in Attention Inbox
    // so background agents never stall waiting for user confirmation.
    val worksState by store.worksStore.state.collectAsState()
    val attentionDeviceFilter = remember(isDeviceFiltered, activeDeviceIds) {
        if (!isDeviceFiltered || activeDeviceIds.isEmpty()) null else activeDeviceIds
    }
    val masterSnapshot = remember(
        state.devices,
        state.feedRows,
        state.pendingAttentionRequests,
        state.pendingScriptDecisions,
        state.masterOptimisticDismissedIds,
        state.masterSnoozedAutomationsMs,
        worksState.automationsByDevice,
        worksState.unifiedTasks,
        attentionDeviceFilter,
    ) {
        MasterAttentionProjector.project(
            devices = state.devices,
            feedRows = state.feedRows,
            pendingRequests = state.pendingAttentionRequests,
            pendingScripts = state.pendingScriptDecisions,
            automationsByDevice = worksState.automationsByDevice,
            unifiedTasks = worksState.unifiedTasks,
            includedDeviceIds = attentionDeviceFilter,
            dismissedIds = state.masterOptimisticDismissedIds,
            snoozedAutomationUntilMs = state.masterSnoozedAutomationsMs,
        )
    }
    val masterRow = remember(filteredRows) { MasterAgentIdentity.findMasterRow(filteredRows) }
    val totalAttentionCount = masterSnapshot.totalCount

    fun openMasterChat(row: AgentFeedRow) {
        val (chatId, isPrivate) = store.resolveNewTopicDestination(
            row.device.id, row.agentId, row.latestChat?.id.orEmpty(), row.isPrivate,
        )
        store.openChat(
            ChatRoute(
                deviceId = row.device.id,
                agentId = row.agentId,
                chatId = chatId?.takeIf { it.isNotBlank() },
                isPrivate = isPrivate,
                scope = ChatViewScope.SINGLE_CHAT,
            ),
        )
    }

    fun openMasterAttentionEntry() {
        LeverHaptics.light(view)
        if (onOpenPending != null) {
            onOpenPending(MasterAttentionFilter.ALL)
            return
        }
        val master = masterRow
        if (master != null) {
            openMasterChat(master)
        } else {
            showAttentionSheet = true
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas),
    ) {
        // Top monochrome IM header
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 16.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    text = L("对话", "Agents"),
                    style = MaterialTheme.typography.headlineSmall,
                    color = colors.inkPrimary,
                )
                if (state.isSyncing) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(14.dp),
                        strokeWidth = 1.8.dp,
                        color = colors.inkTertiary,
                    )
                }
            }

            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                if (canCreateAgent && onOpenCreateAgent != null) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenCreateAgent()
                            },
                    ) {
                        Icon(Icons.Outlined.Add, contentDescription = L("新建 Agent", "New Agent"), tint = colors.inkPrimary, modifier = Modifier.size(19.dp))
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
                            onOpenSearch()
                        },
                ) {
                    Icon(Icons.Outlined.Search, contentDescription = L("全局搜索", "Search"), tint = colors.inkPrimary, modifier = Modifier.size(19.dp))
                }

                Box {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                showSortMenu = true
                            },
                    ) {
                        Icon(
                            if (!isDeviceFiltered) Icons.Outlined.SwapVert else Icons.Outlined.FilterAlt,
                            contentDescription = L("排序与筛选", "Sort and filter") + if (isDeviceFiltered) " (${activeDeviceIds.size}/${hosts.size})" else "",
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(19.dp),
                        )
                    }
                    DropdownMenu(
                        expanded = showSortMenu,
                        onDismissRequest = { showSortMenu = false },
                        containerColor = colors.surfaceElevated,
                    ) {
                        if (hosts.size > 1) {
                            DropdownMenuItem(
                                text = {
                                    Text(
                                        L("全部设备", "All Devices"),
                                        color = colors.inkPrimary,
                                        fontWeight = if (!isDeviceFiltered) FontWeight.SemiBold else FontWeight.Normal,
                                    )
                                },
                                trailingIcon = {
                                    if (!isDeviceFiltered) {
                                        Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(16.dp))
                                    }
                                },
                                onClick = {
                                    store.selectAllFeedDevices()
                                },
                            )
                            hosts.forEach { host ->
                                val included = host.id in activeDeviceIds
                                val label = host.name.ifBlank { host.id } + if (host.online) "" else L(" · 离线", " · Offline")
                                DropdownMenuItem(
                                    text = { Text(label, color = colors.inkPrimary) },
                                    leadingIcon = {
                                        Icon(
                                            if (included) Icons.Outlined.CheckBox else Icons.Outlined.CheckBoxOutlineBlank,
                                            contentDescription = null,
                                            tint = if (included) colors.inkPrimary else colors.inkTertiary,
                                            modifier = Modifier.size(18.dp),
                                        )
                                    },
                                    onClick = {
                                        store.toggleFeedDeviceFilter(host.id)
                                    },
                                )
                            }
                            HorizontalDivider(color = colors.hairline)
                        }
                        AgentSortPreference.entries.forEach { pref ->
                            DropdownMenuItem(
                                text = {
                                    Text(
                                        text = pref.label,
                                        color = colors.inkPrimary,
                                        fontWeight = if (pref == state.agentSortPreference) FontWeight.SemiBold else FontWeight.Normal,
                                    )
                                },
                                trailingIcon = {
                                    if (pref == state.agentSortPreference) {
                                        Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(16.dp))
                                    }
                                },
                                onClick = {
                                    showSortMenu = false
                                    store.setAgentSortPreference(pref)
                                },
                            )
                        }
                        HorizontalDivider(color = colors.hairline)
                        DropdownMenuItem(
                            text = { Text(L("调整手动顺序…", "Reorder Manually…"), color = colors.inkPrimary) },
                            onClick = {
                                showSortMenu = false
                                showReorderSheet = true
                            },
                        )
                    }
                }
            }
        }

        // Offline / Error status strip
        state.errorMessage?.let { err ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(colors.surfaceInset)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(err, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary, modifier = Modifier.weight(1f))
                Text(
                    L("重试", "Retry"),
                    style = MaterialTheme.typography.labelMedium,
                    color = colors.inkPrimary,
                    modifier = Modifier.iosPressClickable { store.refreshAll(silent = false, forceReconnect = true) },
                )
            }
        }

        // Pull-to-refresh Agent Feed (Scheme M1: Master lives as a regular scrollable Agent row, no standalone banner)
        PullToRefreshBox(
            isRefreshing = state.isSyncing,
            onRefresh = {
                LeverHaptics.light(view)
                store.refreshAll(silent = false, forceReconnect = false)
            },
            modifier = Modifier.weight(1f),
        ) {
            val noDevicesSelected = hosts.size > 1 && activeDeviceIds.isEmpty()
            val allHidden = !noDevicesSelected && filteredRows.isEmpty() && hiddenRows.isNotEmpty()
            if (filteredRows.isEmpty() && hiddenRows.isEmpty()) {
                Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.padding(32.dp)) {
                        Icon(
                            if (noDevicesSelected) Icons.Outlined.FilterAlt else Icons.Outlined.Forum,
                            contentDescription = null,
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(38.dp),
                        )
                        Spacer(Modifier.height(10.dp))
                        Text(
                            text = when {
                                noDevicesSelected -> L("未选择任何设备", "No devices selected")
                                state.hostDevices.isEmpty() -> L("等待设备上线", "Waiting for devices")
                                else -> L("暂无已开放的 Agent", "No shared agents yet")
                            },
                            style = MaterialTheme.typography.titleSmall,
                            color = colors.inkPrimary,
                        )
                        Spacer(Modifier.height(4.dp))
                        Text(
                            text = if (noDevicesSelected) {
                                L("在右上角筛选菜单中勾选需要显示的设备", "Select one or more devices in the filter menu above")
                            } else {
                                L("请在电脑端「设置 → 远程与设备」中开放需要控制的 Agent，下拉即可刷新。", "Enable agents in Desktop Settings → Remote & Devices, then pull to refresh.")
                            },
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )
                        if (isDeviceFiltered) {
                            Spacer(Modifier.height(12.dp))
                            Text(
                                text = L("查看全部设备", "Show All Devices"),
                                style = MaterialTheme.typography.labelMedium,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(16.dp))
                                    .background(colors.surfaceInset)
                                    .iosPressClickable { store.selectAllFeedDevices() }
                                    .padding(horizontal = 14.dp, vertical = 7.dp),
                            )
                        }
                    }
                }
            } else {
                LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    if (allHidden) {
                        item(key = "all-hidden-banner") {
                            Column(
                                horizontalAlignment = Alignment.CenterHorizontally,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(vertical = 28.dp, horizontal = 16.dp),
                            ) {
                                Icon(
                                    Icons.Outlined.VisibilityOff,
                                    contentDescription = null,
                                    tint = colors.inkTertiary,
                                    modifier = Modifier.size(30.dp),
                                )
                                Spacer(Modifier.height(8.dp))
                                Text(
                                    text = L("当前范围的 Agent 均已隐藏", "All agents in this view are hidden"),
                                    style = MaterialTheme.typography.titleSmall,
                                    color = colors.inkPrimary,
                                )
                                Spacer(Modifier.height(4.dp))
                                Text(
                                    text = L("隐藏仅影响当前设备列表；审批提醒仍会正常送达", "Hiding only affects this device; pending approvals still notify you"),
                                    style = MaterialTheme.typography.bodySmall,
                                    color = colors.inkTertiary,
                                )
                                Spacer(Modifier.height(10.dp))
                                Text(
                                    text = L("全部恢复显示", "Show All Hidden"),
                                    style = MaterialTheme.typography.labelMedium,
                                    color = colors.inkPrimary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(16.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            store.unhideAgents(hiddenRows.map { it.id })
                                        }
                                        .padding(horizontal = 14.dp, vertical = 7.dp),
                                )
                            }
                        }
                    }
                    items(filteredRows, key = { it.id }) { row ->
                        val isPinned = row.id in state.pinnedAgentKeys
                        val isMasterRow = masterRow?.id == row.id
                        val masterPad = if (isMasterRow) {
                            state.masterPadSummary?.takeIf { it.deviceId == row.device.id && it.agentId == row.agentId }
                                ?: MasterPadSummary(deviceId = row.device.id, agentId = row.agentId, masterChatId = row.latestChat?.id, masterIsPrivate = row.isPrivate)
                        } else null
                        SwipeableAgentRow(
                            isPinned = isPinned,
                            hasUnread = row.unreadSessionCount > 0,
                            canClear = row.clearableCount > 0,
                            onTogglePin = { store.togglePinAgent(row.id) },
                            onMarkRead = { store.markSessionsRead(row.device.id, row.unreadSessionMarks) },
                            onClear = { store.clearSessions(row.device.id, row.clearableMarks, row.clearableReadMarks) },
                        ) {
                            AgentFeedCard(
                                row = row,
                                spaceId = state.spaceId,
                                showDeviceTag = showDeviceTag,
                                isPinned = isPinned,
                                isMasterRow = isMasterRow,
                                masterPadSummary = masterPad,
                                store = store,
                                onTogglePin = { store.togglePinAgent(row.id) },
                                onHide = { store.hideAgent(row.id, row.name) },
                                onMarkRead = { store.markSessionsRead(row.device.id, row.unreadSessionMarks) },
                                onClear = { store.clearSessions(row.device.id, row.clearableMarks, row.clearableReadMarks) },
                                onOpenMasterPad = if (isMasterRow) {
                                    { showMasterPadSheet = true }
                                } else null,
                                onOpenAgent = {
                                    LeverHaptics.light(view)
                                    if (isMasterRow) {
                                        openMasterChat(row)
                                    } else {
                                        store.openChat(
                                            ChatRoute(
                                                deviceId = row.device.id,
                                                agentId = row.agentId,
                                                chatId = row.latestChat?.id,
                                                isPrivate = row.isPrivate,
                                                scope = ChatViewScope.ALL_SESSIONS,
                                            ),
                                        )
                                    }
                                },
                                onOpenTopic = { topic ->
                                    LeverHaptics.light(view)
                                    val cid = topic.chatId.ifEmpty { row.latestChat?.id.orEmpty() }
                                    if (cid.isNotEmpty()) {
                                        store.openTopic(
                                            TopicRoute(
                                                deviceId = row.device.id,
                                                agentId = row.agentId,
                                                chatId = cid,
                                                isPrivate = topic.isPrivate,
                                                topicId = topic.id,
                                            ),
                                        )
                                    } else {
                                        store.openChat(
                                            ChatRoute(
                                                deviceId = row.device.id,
                                                agentId = row.agentId,
                                                chatId = null,
                                                isPrivate = topic.isPrivate,
                                                scope = ChatViewScope.ALL_SESSIONS,
                                            ),
                                        )
                                    }
                                },
                            )
                        }
                    }
                    if (hiddenRows.isNotEmpty()) {
                        item(key = "hidden-agents-section") {
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(top = 6.dp),
                                verticalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 4.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                ) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(8.dp))
                                            .iosPressClickable {
                                                LeverHaptics.light(view)
                                                showHiddenAgents = !showHiddenAgents
                                            }
                                            .padding(horizontal = 4.dp, vertical = 4.dp),
                                    ) {
                                        Icon(
                                            if (showHiddenAgents) Icons.Outlined.ExpandMore else Icons.Outlined.ChevronRight,
                                            contentDescription = null,
                                            tint = colors.inkTertiary,
                                            modifier = Modifier.size(16.dp),
                                        )
                                        Icon(
                                            Icons.Outlined.VisibilityOff,
                                            contentDescription = null,
                                            tint = colors.inkTertiary,
                                            modifier = Modifier.size(14.dp),
                                        )
                                        Text(
                                            text = L("已隐藏 (${hiddenRows.size})", "Hidden (${hiddenRows.size})"),
                                            style = MaterialTheme.typography.labelMedium,
                                            color = colors.inkTertiary,
                                        )
                                    }
                                    if (showHiddenAgents) {
                                        Text(
                                            text = L("全部恢复", "Restore All"),
                                            style = MaterialTheme.typography.labelMedium,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .iosPressClickable {
                                                    LeverHaptics.light(view)
                                                    store.unhideAgents(hiddenRows.map { it.id })
                                                    showHiddenAgents = false
                                                }
                                                .padding(horizontal = 6.dp, vertical = 4.dp),
                                        )
                                    }
                                }

                                if (showHiddenAgents) {
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(12.dp))
                                            .background(colors.surface)
                                            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
                                    ) {
                                        hiddenRows.forEachIndexed { idx, row ->
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .padding(horizontal = 12.dp, vertical = 9.dp),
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
                                                    size = 30.dp,
                                                )
                                                Column(modifier = Modifier.weight(1f)) {
                                                    Text(
                                                        text = row.name,
                                                        style = MaterialTheme.typography.bodyMedium,
                                                        color = colors.inkSecondary,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis,
                                                    )
                                                    if (showDeviceTag) {
                                                        Text(
                                                            text = row.device.name,
                                                            fontSize = 11.sp,
                                                            color = colors.inkTertiary,
                                                            maxLines = 1,
                                                            overflow = TextOverflow.Ellipsis,
                                                        )
                                                    }
                                                }
                                                Text(
                                                    text = L("显示", "Show"),
                                                    style = MaterialTheme.typography.labelSmall,
                                                    color = colors.inkPrimary,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(12.dp))
                                                        .background(colors.surfaceInset)
                                                        .iosPressClickable {
                                                            LeverHaptics.light(view)
                                                            store.unhideAgent(row.id)
                                                        }
                                                        .padding(horizontal = 10.dp, vertical = 5.dp),
                                                )
                                            }
                                            if (idx < hiddenRows.lastIndex) {
                                                HorizontalDivider(
                                                    color = colors.hairline,
                                                    thickness = 0.5.dp,
                                                    modifier = Modifier.padding(start = 52.dp),
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                    item { Spacer(Modifier.height(16.dp)) }
                }
            }
        }

        if (showMasterPadSheet && masterRow != null) {
            val padSummary = state.masterPadSummary?.takeIf {
                it.deviceId == masterRow.device.id && it.agentId == masterRow.agentId
            } ?: MasterPadSummary(
                deviceId = masterRow.device.id,
                agentId = masterRow.agentId,
                masterChatId = masterRow.latestChat?.id,
                masterIsPrivate = masterRow.isPrivate,
            )
            MasterPadBottomSheet(
                summary = padSummary,
                masterName = masterRow.name,
                masterAvatar = masterRow.avatar,
                masterAvatarSpec = masterRow.avatarSpec,
                spaceId = state.spaceId,
                store = store,
                showOpenMasterChatAction = true,
                onOpenMasterChat = { openMasterChat(masterRow) },
                onOpenProfile = null,
                onOpenTopic = { topicRoute -> store.openTopic(topicRoute) },
                onOpenAgentChat = { devId, aid, cid, isPriv, tid ->
                    if (!tid.isNullOrEmpty()) {
                        store.openTopic(TopicRoute(devId, aid, cid, isPriv, tid))
                    } else {
                        store.openChat(ChatRoute(deviceId = devId, agentId = aid, chatId = cid, isPrivate = isPriv, scope = ChatViewScope.SINGLE_CHAT))
                    }
                },
                onDismiss = { showMasterPadSheet = false },
            )
        }
    }

    if (showReorderSheet) {
        AgentReorderModal(
            rows = filteredRows,
            onDismiss = { showReorderSheet = false },
            onSave = { newOrder ->
                store.setManualAgentOrder(newOrder)
                showReorderSheet = false
            },
        )
    }

    if (showAttentionSheet) {
        AttentionInboxSheet(
            store = store,
            state = state,
            includedDeviceIds = attentionDeviceFilter,
            onDismiss = { showAttentionSheet = false },
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun AgentFeedCard(
    row: AgentFeedRow,
    spaceId: String?,
    showDeviceTag: Boolean,
    isPinned: Boolean,
    isMasterRow: Boolean = false,
    masterPadSummary: MasterPadSummary? = null,
    store: LeverStore,
    onTogglePin: () -> Unit,
    onHide: () -> Unit,
    onMarkRead: () -> Unit,
    onClear: () -> Unit,
    onOpenMasterPad: (() -> Unit)? = null,
    onOpenAgent: () -> Unit,
    onOpenTopic: (ActiveTopicCue) -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    var showContextMenu by remember { mutableStateOf(false) }

    Box {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(14.dp))
                .background(colors.surface)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp)),
        ) {
            // Primary Agent Row (tap opens chat; long-press opens quick context menu matching iOS)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .combinedClickable(
                        onClick = onOpenAgent,
                        onLongClick = {
                            LeverHaptics.longPress(view)
                            showContextMenu = true
                        },
                    )
                    .padding(horizontal = 13.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
            Box {
                AgentAvatarView(
                    name = row.name,
                    avatar = row.avatar,
                    avatarSpec = row.avatarSpec,
                    spaceId = spaceId,
                    deviceId = row.device.id,
                    imageLoader = store.imagePipeline.imageLoader,
                    size = 44.dp,
                )
                if (isMasterRow && masterPadSummary != null) {
                    if (masterPadSummary.hasUnreadDone && !masterPadSummary.hasLive) {
                        Box(
                            modifier = Modifier
                                .align(Alignment.BottomEnd)
                                .size(11.dp)
                                .clip(CircleShape)
                                .background(colors.surface)
                                .padding(2.dp)
                                .clip(CircleShape)
                                .background(colors.unreadRed),
                        )
                    }
                } else if (row.isRunning || row.pendingApprovalCount > 0) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomEnd)
                            .size(12.dp)
                            .clip(CircleShape)
                            .background(colors.surface)
                            .padding(2.dp)
                            .clip(CircleShape)
                            .background(if (row.pendingApprovalCount > 0) colors.approvalAmber else colors.runningEmerald),
                    )
                }
            }

            Spacer(Modifier.width(12.dp))

            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                        modifier = Modifier.weight(1f),
                    ) {
                        if (isPinned) {
                            Icon(
                                Icons.Outlined.PushPin,
                                contentDescription = L("置顶", "Pinned"),
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(12.dp),
                            )
                        }
                        Text(
                            text = row.name,
                            style = MaterialTheme.typography.titleMedium,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        if (isMasterRow && row.isRunning) {
                            MasterWorkingBars()
                        }
                        if (showDeviceTag) {
                            Text(
                                text = row.device.name,
                                fontSize = 10.5.sp,
                                color = colors.inkTertiary,
                                maxLines = 1,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(5.dp))
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 5.dp, vertical = 1.dp),
                            )
                        }
                        if (!row.device.online) {
                            Text(L("离线", "Offline"), fontSize = 10.5.sp, color = colors.inkTertiary)
                        }
                    }

                    Text(
                        text = row.timeText,
                        style = MaterialTheme.typography.labelSmall,
                        color = colors.inkTertiary,
                    )
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    if (isMasterRow && masterPadSummary != null) {
                        MasterFeedRowTelemetry(
                            summary = masterPadSummary,
                            spaceId = spaceId,
                            store = store,
                            draftPreview = row.chatDraftPreview,
                            modifier = Modifier.weight(1f),
                        )
                        if (masterPadSummary.hasTelemetry && onOpenMasterPad != null) {
                            Spacer(Modifier.width(6.dp))
                            MasterFeedRightPill(
                                summary = masterPadSummary,
                                onClick = onOpenMasterPad,
                            )
                        }
                    } else {
                        val subtitleText = when {
                            row.chatDraftPreview != null -> L("[草稿] ${row.chatDraftPreview}", "[Draft] ${row.chatDraftPreview}")
                            row.cleanPreview.isNotBlank() -> row.cleanPreview
                            !row.model.isNullOrBlank() -> compactModelDisplayName(row.model)
                            else -> L("点击开始对话", "Tap to start chatting")
                        }
                        Text(
                            text = subtitleText,
                            style = MaterialTheme.typography.bodySmall,
                            fontWeight = FontWeight.Normal,
                            color = if (row.chatDraftPreview != null) colors.approvalAmber else colors.inkSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )

                        Spacer(Modifier.width(8.dp))

                        Row(horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
                            if (row.pendingApprovalCount > 0) {
                                Text(
                                    text = L("待审批", "Approval"),
                                    fontSize = 10.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.approvalAmber,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .background(colors.approvalAmberSoft)
                                        .padding(horizontal = 6.dp, vertical = 2.dp),
                                )
                            }
                            if (row.unreadSessionCount > 0) {
                                Box(
                                    contentAlignment = Alignment.Center,
                                    modifier = Modifier
                                        .defaultMinSize(minWidth = 18.dp, minHeight = 18.dp)
                                        .clip(CircleShape)
                                        .background(colors.unreadRed)
                                        .padding(horizontal = 5.dp),
                                ) {
                                    Text(
                                        text = if (row.unreadSessionCount > 99) "99+" else "${row.unreadSessionCount}",
                                        color = Color.White,
                                        fontSize = 10.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        style = TabularNumberStyle,
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        // Inline Active Topic Cues (regular Agents only; Master uses unified A1 live pad instead)
        if (!isMasterRow && row.activeTopics.isNotEmpty()) {
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp, modifier = Modifier.padding(start = 69.dp))
            Column(modifier = Modifier.padding(start = 60.dp, end = 12.dp, top = 4.dp, bottom = 8.dp)) {
                row.activeTopics.take(3).forEach { topic ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable { onOpenTopic(topic) }
                            .padding(horizontal = 8.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        val dotColor = when (topic.status) {
                            "approval" -> colors.approvalAmber
                            "running" -> colors.runningEmerald
                            "unread" -> colors.unreadRed
                            else -> colors.inkTertiary
                        }
                        Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(dotColor))
                        Text(
                            text = topic.title,
                            style = MaterialTheme.typography.bodySmall,
                            fontWeight = if (topic.isUnread || topic.status == "approval") FontWeight.Medium else FontWeight.Normal,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f),
                        )
                        if (topic.isPinned) {
                            Icon(Icons.Outlined.PushPin, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(11.dp))
                        }
                        if (topic.updatedText.isNotEmpty()) {
                            Text(topic.updatedText, fontSize = 10.5.sp, color = colors.inkTertiary, style = TabularNumberStyle)
                        }
                    }
                }
            }
        }
        }

        DropdownMenu(
            expanded = showContextMenu,
            onDismissRequest = { showContextMenu = false },
            containerColor = colors.surfaceElevated,
        ) {
            DropdownMenuItem(
                text = { Text(if (isPinned) L("取消置顶", "Unpin") else L("置顶 Agent", "Pin Agent"), color = colors.inkPrimary) },
                leadingIcon = { Icon(Icons.Outlined.PushPin, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp)) },
                onClick = {
                    showContextMenu = false
                    onTogglePin()
                },
            )
            if (row.unreadSessionCount > 0) {
                DropdownMenuItem(
                    text = { Text(L("全部标为已读", "Mark All Read"), color = colors.inkPrimary) },
                    leadingIcon = { Icon(Icons.Outlined.DoneAll, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp)) },
                    onClick = {
                        showContextMenu = false
                        onMarkRead()
                    },
                )
            }
            if (row.clearableCount > 0) {
                DropdownMenuItem(
                    text = { Text(L("清理已读话题", "Clear Read Topics"), color = colors.inkPrimary) },
                    leadingIcon = { Icon(Icons.Outlined.CleaningServices, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp)) },
                    onClick = {
                        showContextMenu = false
                        onClear()
                    },
                )
            }
            HorizontalDivider(color = colors.hairline)
            DropdownMenuItem(
                text = { Text(L("在本设备隐藏", "Hide on This Device"), color = colors.inkPrimary) },
                leadingIcon = { Icon(Icons.Outlined.VisibilityOff, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp)) },
                onClick = {
                    showContextMenu = false
                    onHide()
                },
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AgentReorderModal(
    rows: List<AgentFeedRow>,
    onDismiss: () -> Unit,
    onSave: (List<String>) -> Unit,
) {
    val colors = LeverTheme.colors
    var ordered by remember(rows) { mutableStateOf(rows) }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.surface,
    ) {
        Column(modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(L("手动调整 Agent 顺序", "Reorder Agents"), style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                TextButton(onClick = { onSave(ordered.map { it.id }) }) {
                    Text(L("保存", "Save"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold)
                }
            }
            Spacer(Modifier.height(8.dp))
            ordered.forEachIndexed { idx, row ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(row.name, modifier = Modifier.weight(1f), color = colors.inkPrimary)
                    IconButton(
                        enabled = idx > 0,
                        onClick = {
                            val list = ordered.toMutableList()
                            val item = list.removeAt(idx)
                            list.add(idx - 1, item)
                            ordered = list
                        },
                    ) {
                        Icon(Icons.Outlined.ArrowUpward, contentDescription = L("上移", "Move up"), tint = if (idx > 0) colors.inkPrimary else colors.inkTertiary)
                    }
                    IconButton(
                        enabled = idx < ordered.lastIndex,
                        onClick = {
                            val list = ordered.toMutableList()
                            val item = list.removeAt(idx)
                            list.add(idx + 1, item)
                            ordered = list
                        },
                    ) {
                        Icon(Icons.Outlined.ArrowDownward, contentDescription = L("下移", "Move down"), tint = if (idx < ordered.lastIndex) colors.inkPrimary else colors.inkTertiary)
                    }
                }
            }
            Spacer(Modifier.height(24.dp))
        }
    }
}
