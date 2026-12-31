package app.lever.mobile.ui.chat

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Forum
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.ui.workspace.RemoteDesktopDialog
import app.lever.mobile.ui.works.BoundWorkTaskDetailSheet
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun TopicDetailScreen(
    route: TopicRoute,
    store: LeverStore,
    state: LeverUiState,
    onOpenWorkspace: (
        device: DeviceInfo,
        agentId: String,
        roots: List<WorkspaceRoot>,
        primaryRootId: String?,
        destination: InitialWorkspaceDestination?,
    ) -> Unit,
    onOpenTerminal: (device: DeviceInfo, agentId: String, sessionId: String?, draftKey: String) -> Unit,
    onOpenAgentProfile: (device: DeviceInfo, agent: ArchiveRecord) -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val device = store.deviceById(route.deviceId)
    val agent = store.agentRecord(route.deviceId, route.agentId)
    val topic = state.activeTimeline.topics.firstOrNull { it.id == route.topicId }
        ?: state.activeTimeline.mainSessionSummary?.takeIf { it.id == route.topicId }
    val isMainSession = topic?.isMainSession == true || state.activeTimeline.mainSession?.id == route.topicId
    val replyMode: SendTargetMode = if (isMainSession) SendTargetMode.Main else SendTargetMode.TopicReply(route.topicId)
    val cKey = LeverStore.chatKey(route.deviceId, route.chatId, route.isPrivate)
    val tKey = "$cKey|${route.topicId}"
    val isLoading = tKey in state.loadingChatKeys
    val topicError = state.topicErrorByKey[tKey]
    val hasMore = state.hasMoreTopicByKey[tKey] == true
    val isLoadingOlder = tKey in state.loadingOlderKeys
    val opening = topic?.opening?.takeIf { it.trimmedBrief.isNotEmpty() }
    val handoffFrom = topic?.handoffFrom
    val previewFallback = topic?.latestReplyText?.trim().orEmpty()
    val queued = topic?.queuedRuns.orEmpty()
    val openOrigin: (TopicOpening) -> Unit = { item ->
        val originSessionId = item.originSessionId.orEmpty()
        if (originSessionId.isNotEmpty()) {
            if (item.originTopic == true) {
                if (originSessionId != route.topicId) {
                    store.openTopic(route.copy(topicId = originSessionId))
                }
            } else {
                store.closeTopic()
            }
        }
    }
    val openHandoffOrigin: (SessionHandoff) -> Unit = { item ->
        if (item.sessionId.isNotEmpty()) {
            if (item.kind == "topic") {
                if (item.sessionId != route.topicId) {
                    store.openTopic(route.copy(topicId = item.sessionId))
                }
            } else {
                store.closeTopic()
            }
        }
    }

    val listState = rememberLazyListState()
    val anchor = rememberTimelineScrollAnchorState(listState)
    var changesRun by remember { mutableStateOf<ArchiveRecord?>(null) }
    var inspectingEvidence by remember { mutableStateOf<SessionEvidence?>(null) }
    var showPinEvidence by remember { mutableStateOf(false) }
    var externalPrompt by remember { mutableStateOf<Pair<Long, String>?>(null) }
    var quotedMessage by remember(route.deviceId, route.chatId, route.topicId) { mutableStateOf<MessageQuote?>(null) }
    var editingSentRun by remember(route.deviceId, route.chatId, route.topicId) { mutableStateOf<ArchiveRecord?>(null) }
    var forwardQuote by remember { mutableStateOf<MessageQuote?>(null) }
    var showRenameDialog by remember { mutableStateOf(false) }
    var inspectingWorkTask by remember { mutableStateOf<UnifiedTaskItem?>(null) }
    var showDrawer by remember { mutableStateOf(false) }
    var isLaunchingNewTopic by remember(route.deviceId, route.chatId, route.topicId) { mutableStateOf(false) }
    var stoppingBackgroundRunId by remember(route.deviceId, route.chatId, route.topicId) { mutableStateOf<String?>(null) }
    val worksState by store.worksStore.state.collectAsState()
    val sessionWatches = remember(worksState.automationsByDevice, route.deviceId, route.topicId) {
        store.worksStore.sessionWatches(route.deviceId, route.topicId)
    }
    val canMutatePeer = device?.online != false && device?.node?.readOnlyFs != true
    val evidences = topic?.evidences.orEmpty()
    val canEditEvidences = agent?.archived != true
    val canLaunchNewTopic = agent?.archived != true
    val agentName = agent?.title?.takeIf { it.isNotBlank() } ?: L("助手", "Agent")

    BackHandler { store.closeTopic() }

    ObserveTimelineScrollAnchor(anchor)

    val runs = topic?.runs.orEmpty()
    var inheritedRuns by remember(route.deviceId, route.topicId) { mutableStateOf<List<ArchiveRecord>>(emptyList()) }
    var inheritedTotal by remember(route.deviceId, route.topicId) { mutableIntStateOf(0) }
    var inheritedTruncated by remember(route.deviceId, route.topicId) { mutableStateOf(false) }
    var inheritedLoaded by remember(route.deviceId, route.topicId) { mutableStateOf(false) }
    var isLoadingInherited by remember(route.deviceId, route.topicId) { mutableStateOf(false) }
    var inheritedError by remember(route.deviceId, route.topicId) { mutableStateOf<String?>(null) }
    var inheritedReloadNonce by remember(route.deviceId, route.topicId) { mutableIntStateOf(0) }

    LaunchedEffect(
        route.deviceId,
        route.topicId,
        handoffFrom?.sessionId,
        handoffFrom?.upToRunId,
        hasMore,
        inheritedReloadNonce,
    ) {
        if (hasMore || handoffFrom == null || handoffFrom.sessionId.isBlank()) return@LaunchedEffect
        isLoadingInherited = true
        inheritedError = null
        store.fetchInheritedRuns(route.deviceId, route.topicId)
            .onSuccess { resp ->
                inheritedRuns = resp.runs.map { raw ->
                    raw.toRecord().let { r -> if (route.isPrivate) r.copy(privateFlag = true) else r }
                }
                inheritedTotal = resp.total
                inheritedTruncated = resp.truncated == true
                inheritedLoaded = true
                inheritedError = null
            }
            .onFailure { err ->
                inheritedRuns = emptyList()
                inheritedTotal = 0
                inheritedTruncated = false
                inheritedLoaded = true
                inheritedError = err.message ?: L("加载失败", "Load failed")
            }
        isLoadingInherited = false
    }

    LaunchedEffect(route.topicId, inheritedLoaded, inheritedRuns.size) {
        if (inheritedLoaded && runs.isEmpty() && inheritedRuns.isNotEmpty()) {
            anchor.scrollToBottom(animated = false)
        }
    }
    val topicTaskId = store.sessionRecord(route.deviceId, route.topicId)?.taskId?.takeIf { it.isNotBlank() }
    val boundWorkTask = remember(worksState.unifiedTasks, route.deviceId, route.topicId, topicTaskId) {
        findBoundExecutionTask(
            tasks = worksState.unifiedTasks,
            deviceId = route.deviceId,
            topicId = route.topicId,
            sessionTaskId = topicTaskId,
        )
    }
    val latestRun = remember(runs) { runs.lastOrNull() }
    val isTopicRunning = remember(runs) { runs.any { isActiveRunStatus(it.status) } }
    val actionableWorkStage = remember(boundWorkTask, isTopicRunning, latestRun) {
        boundWorkTask?.let { resolveActionableWorkStage(it, isTopicRunning, latestRun) }
    }

    val (newTopicChatId, newTopicIsPrivate) = store.resolveNewTopicDestination(
        deviceId = route.deviceId,
        agentId = route.agentId,
        currentChatId = route.chatId,
        currentIsPrivate = route.isPrivate,
    )
    val replyDraftKey = "${route.deviceId}|topic|${route.topicId}"
    val newTopicDraftKey = newTopicChatId?.let { "${route.deviceId}|chat|$it" } ?: "${route.deviceId}|draft|${route.agentId}"
    val activeDraftKey = if (isLaunchingNewTopic) newTopicDraftKey else replyDraftKey
    val otherModeHasDraft = state.composerDrafts[if (isLaunchingNewTopic) replyDraftKey else newTopicDraftKey]?.hasInput == true

    val linkContext = remember(device, route.agentId, agent?.workspaceRoots, agent?.primaryRootId) {
        ChatLinkContext(
            device = device,
            agentId = route.agentId,
            agentRoots = agent?.workspaceRoots.orEmpty(),
            primaryRootId = agent?.primaryRootId,
        )
    }

    var showDesktop by remember(route.deviceId, activeDraftKey) { mutableStateOf(false) }
    var desktopShot by remember(route.deviceId, activeDraftKey) { mutableStateOf<ByteArray?>(null) }
    if (showDesktop && device != null) {
        RemoteDesktopDialog(device, onScreenshot = { desktopShot = it }, onDismiss = { showDesktop = false })
    }

    ProvideChatLinkHandling(
        linkContext = linkContext,
        onOpenWorkspace = { dev, aid, roots, primaryRootId, dest ->
            onOpenWorkspace(dev, aid, roots, primaryRootId, dest)
        },
    ) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas),
    ) {
        ConversationTopBar(
            title = topic?.title ?: L("会话详情", "Session"),
            isSyncing = isLoading,
            device = device,
            showDrawerUnreadDot = state.activeDrawer.activeTopics.any { it.isUnread && it.id != route.topicId },
            onRename = if (canMutatePeer) {
                { showRenameDialog = true }
            } else {
                null
            },
            onInspectWorkItem = boundWorkTask?.let { task ->
                { inspectingWorkTask = task }
            },
            onBack = { store.closeTopic() },
            onOpenDrawer = {
                LeverHaptics.light(view)
                showDrawer = true
            },
            onOpenWorkspace = {
                val reason = NodeAction.WORKSPACE.unavailableReason(device)
                if (reason != null || device == null) store.showBanner(reason ?: L("无法打开工作区", "Unable to open workspace"))
                else onOpenWorkspace(device, route.agentId, agent?.workspaceRoots.orEmpty(), agent?.primaryRootId, null)
            },
            onOpenDesktop = { showDesktop = true },
            onOpenTerminal = {
                val reason = NodeAction.TERMINAL.unavailableReason(device)
                if (reason != null || device == null) store.showBanner(reason ?: L("无法打开终端", "Unable to open terminal"))
                else onOpenTerminal(device, route.agentId, route.topicId, activeDraftKey)
            },
        )

        if (boundWorkTask != null && actionableWorkStage != null) {
            val canControlWork = device?.online == true && device.node?.readOnlyFs != true && agent?.archived != true
            val stageLabel = when (actionableWorkStage) {
                BoundWorkActionStage.PLAN_READY -> L("方案待确认", "Plan Ready")
                BoundWorkActionStage.REVIEW -> L("待验收", "Ready for Review")
            }
            val workItemTitle = boundWorkTask.title.trim().ifBlank { boundWorkTask.project.orEmpty().trim() }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 6.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                    .padding(start = 12.dp, end = 6.dp, top = 5.dp, bottom = 5.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            inspectingWorkTask = boundWorkTask
                        },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(colors.approvalAmber))
                    Text(
                        text = stageLabel,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 1,
                        softWrap = false,
                    )
                    if (workItemTitle.isNotEmpty()) {
                        Text(
                            text = "·",
                            fontSize = 12.sp,
                            color = colors.inkTertiary,
                        )
                        Text(
                            text = workItemTitle,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                    }
                }
                if (actionableWorkStage == BoundWorkActionStage.PLAN_READY && canControlWork) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.inkPrimary)
                            .iosPressClickable {
                                LeverHaptics.confirm(view)
                                store.sendMessage(
                                    deviceId = route.deviceId,
                                    agentId = route.agentId,
                                    chatId = route.chatId,
                                    isPrivate = route.isPrivate,
                                    mode = SendTargetMode.TopicReply(route.topicId),
                                    text = L("方案清晰，按确认的方案开始执行。", "Plan approved. Proceed with executing the plan."),
                                )
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    ) {
                        Text(L("按方案开始执行", "Start Execution"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = colors.surface)
                    }
                } else if (actionableWorkStage == BoundWorkActionStage.REVIEW && canControlWork) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.inkPrimary)
                            .iosPressClickable {
                                LeverHaptics.confirm(view)
                                store.worksStore.toggleTaskDone(boundWorkTask)
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    ) {
                        Text(L("确认完成", "Approve & Done"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = colors.surface)
                    }
                } else {
                    Icon(
                        imageVector = Icons.Outlined.ChevronRight,
                        contentDescription = L("查看关联工作项", "View Work Item"),
                        tint = colors.inkTertiary,
                        modifier = Modifier
                            .size(18.dp)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                inspectingWorkTask = boundWorkTask
                            },
                    )
                }
            }
        }

        if (evidences.isNotEmpty()) {
            SessionEvidenceBar(
                evidences = evidences,
                canEdit = canEditEvidences,
                onSelect = { inspectingEvidence = it },
                onAdd = { showPinEvidence = true },
            )
        }

        if (sessionWatches.isNotEmpty()) {
            SessionWatchBar(
                deviceId = route.deviceId,
                watches = sessionWatches,
                readOnly = device?.node?.readOnlyFs == true || device?.node?.accessLevel != "admin",
                worksStore = store.worksStore,
                onOpenAutomations = {
                    store.closeTopic()
                    store.closeChat()
                    store.selectTab(MainTab.AUTOMATIONS)
                },
            )
        }

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            LazyColumn(
                state = listState,
                modifier = Modifier
                    .fillMaxSize()
                    .nestedScroll(anchor.nestedScrollConnection)
                    .imeNestedScroll(),
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                if (hasMore) {
                    item(key = "load-older-topic") {
                        Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                            TextButton(
                                enabled = !isLoadingOlder,
                                onClick = { store.loadOlderTopic(route.deviceId, route.chatId, route.isPrivate, route.topicId) },
                            ) {
                                if (isLoadingOlder) {
                                    CircularProgressIndicator(modifier = Modifier.size(14.dp), strokeWidth = 1.8.dp, color = colors.inkSecondary)
                                    Spacer(Modifier.width(6.dp))
                                }
                                Text(L("加载更早回复", "Load older replies"), color = colors.inkSecondary, fontSize = 13.sp)
                            }
                        }
                    }
                }

                val activeHandoff = if (!hasMore && (runs.isNotEmpty() || inheritedLoaded || inheritedError != null)) {
                    handoffFrom
                } else {
                    null
                }
                val showInheritedTimeline = activeHandoff != null

                if (activeHandoff != null) {
                    if (inheritedLoaded && inheritedTruncated) {
                        item(key = "topic-inherited-truncated") {
                            InheritedTruncatedBannerView(
                                shown = inheritedRuns.size,
                                total = inheritedTotal,
                                onOpenOrigin = if (activeHandoff.sessionId.isNotBlank()) {
                                    { openHandoffOrigin(activeHandoff) }
                                } else {
                                    null
                                },
                            )
                        }
                    }
                    items(inheritedRuns, key = { "inherited:${it.id}" }) { inheritedRun ->
                        val stepKey = "${route.deviceId}:${inheritedRun.id}"
                        RunTurnView(
                            run = inheritedRun,
                            requests = emptyList(),
                            device = device,
                            agentId = route.agentId,
                            spaceId = state.spaceId,
                            loadedSteps = state.runStepsByKey[stepKey],
                            isLoadingSteps = stepKey in state.loadingRunStepsKeys,
                            store = store,
                            highlightedNoticeId = null,
                            onOpenChanges = { changesRun = it },
                            onOpenCreatedTopic = { ref ->
                                val targetCid = ref.chatId.ifBlank { route.chatId }
                                if (ref.sessionId != route.topicId || targetCid != route.chatId) {
                                    if (targetCid == route.chatId) {
                                        store.openTopic(route.copy(chatId = targetCid, topicId = ref.sessionId))
                                    } else {
                                        store.openChat(
                                            ChatRoute(
                                                deviceId = route.deviceId,
                                                agentId = route.agentId,
                                                chatId = targetCid,
                                                isPrivate = route.isPrivate,
                                                initialTopicId = ref.sessionId,
                                            ),
                                        )
                                    }
                                }
                            },
                            onFork = if (device?.online != false && agent?.archived != true) {
                                { targetRun ->
                                    val sourceSessionId = targetRun.sessionId?.takeIf { it.isNotBlank() } ?: route.topicId
                                    scope.launch {
                                        store.forkSession(
                                            deviceId = route.deviceId,
                                            chatId = route.chatId,
                                            isPrivate = route.isPrivate,
                                            sessionId = sourceSessionId,
                                            upToRunId = targetRun.id,
                                        ).onSuccess { forked ->
                                            store.openTopic(route.copy(topicId = forked.id))
                                        }.onFailure { err ->
                                            store.showBanner(err.message ?: L("分叉话题失败", "Failed to fork topic"))
                                        }
                                    }
                                }
                            } else {
                                null
                            },
                            agentName = agentName,
                            canEditSent = false,
                            onClarifyRequest = null,
                            onCancelAutoRetry = null,
                            onQuote = if (agent?.archived != true) {
                                { q ->
                                    editingSentRun = null
                                    quotedMessage = q
                                }
                            } else {
                                null
                            },
                            onForward = { q -> forwardQuote = q },
                            onEditSent = null,
                            readOnly = true,
                        )
                    }
                    item(key = "topic-fork-boundary") {
                        ForkBoundaryDividerView(
                            handoff = activeHandoff,
                            shownCount = if (inheritedLoaded) inheritedRuns.size else null,
                            isLoading = isLoadingInherited && !inheritedLoaded,
                            errorMessage = if (inheritedLoaded) inheritedError else null,
                            onRetry = { inheritedReloadNonce += 1 },
                            onOpenOrigin = if (activeHandoff.sessionId.isNotBlank()) {
                                { openHandoffOrigin(activeHandoff) }
                            } else {
                                null
                            },
                        )
                    }
                }

                if (!hasMore && opening != null && (runs.isNotEmpty() || showInheritedTimeline)) {
                    item(key = "topic-opening") {
                        TopicOpeningCardView(
                            opening = opening,
                            spaceId = state.spaceId,
                            deviceId = device?.id,
                            store = store,
                            onOpenOrigin = openOrigin,
                        )
                    }
                }

                if (runs.isEmpty() && !showInheritedTimeline) {
                    item(key = "topic-empty") {
                        when {
                            handoffFrom != null -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 64.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    CircularProgressIndicator(
                                        modifier = Modifier.size(22.dp),
                                        strokeWidth = 2.dp,
                                        color = colors.inkSecondary,
                                    )
                                    Text(
                                        text = L("正在加载继承的上下文…", "Loading inherited context…"),
                                        fontSize = 13.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                            }
                            opening != null -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(top = 4.dp, bottom = 20.dp),
                                    verticalArrangement = Arrangement.spacedBy(12.dp),
                                ) {
                                    if (topicError != null) {
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(10.dp))
                                                .background(colors.surface)
                                                .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                                                .padding(horizontal = 12.dp, vertical = 8.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.SpaceBetween,
                                        ) {
                                            Text(
                                                text = L("刷新失败：$topicError", "Refresh failed: $topicError"),
                                                fontSize = 12.sp,
                                                color = colors.inkSecondary,
                                                modifier = Modifier.weight(1f),
                                            )
                                            TextButton(
                                                onClick = {
                                                    store.retryTopic(route.deviceId, route.chatId, route.isPrivate, route.topicId)
                                                },
                                                contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp),
                                            ) {
                                                Text(L("重试", "Retry"), fontSize = 12.sp, color = colors.inkPrimary)
                                            }
                                        }
                                    }
                                    TopicOpeningCardView(
                                        opening = opening,
                                        spaceId = state.spaceId,
                                        deviceId = device?.id,
                                        store = store,
                                        onOpenOrigin = openOrigin,
                                    )
                                    if (queued.isEmpty()) {
                                        Text(
                                            text = L("在下方输入内容即可继续讨论此话题", "Type a message below to continue this topic"),
                                            fontSize = 12.5.sp,
                                            color = colors.inkTertiary,
                                            textAlign = TextAlign.Center,
                                            modifier = Modifier.fillMaxWidth(),
                                        )
                                    }
                                }
                            }
                            isLoading -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 64.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    CircularProgressIndicator(
                                        modifier = Modifier.size(22.dp),
                                        strokeWidth = 2.dp,
                                        color = colors.inkSecondary,
                                    )
                                    Text(
                                        text = L("正在从电脑同步话题消息…", "Syncing topic messages from Desktop…"),
                                        fontSize = 13.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                            }
                            topicError != null -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(top = if (previewFallback.isNotEmpty()) 4.dp else 56.dp, bottom = 32.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(14.dp),
                                ) {
                                    if (previewFallback.isNotEmpty()) {
                                        Column(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(14.dp))
                                                .background(colors.surfaceElevated)
                                                .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(14.dp))
                                                .padding(horizontal = 14.dp, vertical = 12.dp),
                                            verticalArrangement = Arrangement.spacedBy(8.dp),
                                        ) {
                                            Row(
                                                modifier = Modifier.fillMaxWidth(),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.SpaceBetween,
                                            ) {
                                                Row(
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                                                ) {
                                                    Icon(
                                                        imageVector = Icons.Outlined.Forum,
                                                        contentDescription = null,
                                                        tint = colors.inkSecondary,
                                                        modifier = Modifier.size(14.dp),
                                                    )
                                                    Text(
                                                        text = L("摘要预览", "Summary Preview"),
                                                        fontSize = 12.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = colors.inkSecondary,
                                                    )
                                                }
                                                Text(
                                                    text = L("电脑在线后查看完整内容", "Connect Desktop to view full content"),
                                                    fontSize = 11.sp,
                                                    color = colors.inkTertiary,
                                                )
                                            }
                                            Text(
                                                text = previewFallback,
                                                fontSize = 14.sp,
                                                color = colors.inkPrimary,
                                                lineHeight = 20.sp,
                                            )
                                        }
                                    }
                                    Column(
                                        horizontalAlignment = Alignment.CenterHorizontally,
                                        verticalArrangement = Arrangement.spacedBy(8.dp),
                                    ) {
                                        Text(
                                            text = if (previewFallback.isEmpty()) L("加载话题失败", "Failed to load topic") else L("未能同步完整话题内容", "Couldn't sync full topic content"),
                                            fontSize = 14.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.inkPrimary,
                                        )
                                        Text(
                                            text = topicError,
                                            fontSize = 12.5.sp,
                                            color = colors.inkTertiary,
                                            textAlign = TextAlign.Center,
                                        )
                                        Text(
                                            text = L("重试", "Retry"),
                                            fontSize = 13.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.surface,
                                            modifier = Modifier
                                                .clip(CircleShape)
                                                .background(colors.inkPrimary)
                                                .iosPressClickable {
                                                    store.retryTopic(route.deviceId, route.chatId, route.isPrivate, route.topicId)
                                                }
                                                .padding(horizontal = 18.dp, vertical = 7.dp),
                                        )
                                    }
                                }
                            }
                            queued.isNotEmpty() -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 56.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Icon(
                                        imageVector = Icons.Outlined.Schedule,
                                        contentDescription = null,
                                        tint = colors.inkTertiary,
                                        modifier = Modifier.size(26.dp),
                                    )
                                    Text(
                                        text = L("话题消息排队等待中", "Topic message queued"),
                                        fontSize = 14.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = colors.inkSecondary,
                                    )
                                    Text(
                                        text = L("可在下方队列栏查看或立即运行", "View or run immediately from the queue bar below"),
                                        fontSize = 12.5.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                            }
                            else -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 64.dp),
                                    horizontalAlignment = Alignment.CenterHorizontally,
                                    verticalArrangement = Arrangement.spacedBy(8.dp),
                                ) {
                                    Icon(
                                        imageVector = Icons.Outlined.Forum,
                                        contentDescription = null,
                                        tint = colors.inkTertiary,
                                        modifier = Modifier.size(26.dp),
                                    )
                                    Text(
                                        text = L("暂无话题消息", "No messages in this topic yet"),
                                        fontSize = 14.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = colors.inkSecondary,
                                    )
                                    Text(
                                        text = L("在下方输入内容即可继续此话题", "Type a message below to continue this topic"),
                                        fontSize = 12.5.sp,
                                        color = colors.inkTertiary,
                                    )
                                }
                            }
                        }
                    }
                }

                items(runs, key = { it.sendKey }) { run ->
                    val stepKey = "${route.deviceId}:${run.id}"
                    RunTurnView(
                        run = run,
                        requests = topic?.requestsByRun?.get(run.id).orEmpty(),
                        device = device,
                        agentId = route.agentId,
                        spaceId = state.spaceId,
                        loadedSteps = state.runStepsByKey[stepKey],
                        isLoadingSteps = stepKey in state.loadingRunStepsKeys,
                        store = store,
                        highlightedNoticeId = state.highlightedNoticeId,
                        onOpenChanges = { changesRun = it },
                        onOpenCreatedTopic = { ref ->
                            val targetCid = ref.chatId.ifBlank { route.chatId }
                            if (ref.sessionId != route.topicId || targetCid != route.chatId) {
                                if (targetCid == route.chatId) {
                                    store.openTopic(route.copy(chatId = targetCid, topicId = ref.sessionId))
                                } else {
                                    store.openChat(
                                        ChatRoute(
                                            deviceId = route.deviceId,
                                            agentId = route.agentId,
                                            chatId = targetCid,
                                            isPrivate = route.isPrivate,
                                            initialTopicId = ref.sessionId,
                                        ),
                                    )
                                }
                            }
                        },
                        onFork = if (device?.online != false && agent?.archived != true) {
                            { targetRun ->
                                scope.launch {
                                    store.forkSession(
                                        deviceId = route.deviceId,
                                        chatId = route.chatId,
                                        isPrivate = route.isPrivate,
                                        sessionId = route.topicId,
                                        upToRunId = targetRun.id,
                                    ).onSuccess { forked ->
                                        store.openTopic(route.copy(topicId = forked.id))
                                    }.onFailure { err ->
                                        store.showBanner(err.message ?: L("分叉话题失败", "Failed to fork topic"))
                                    }
                                }
                            }
                        } else {
                            null
                        },
                        agentName = agentName,
                        canEditSent = agent?.archived != true && topic?.activeRun == null && canMutatePeer,
                        onClarifyRequest = if (canMutatePeer) {
                            { req, question ->
                                store.clarifyRequest(
                                    deviceId = route.deviceId,
                                    chatId = route.chatId,
                                    isPrivate = route.isPrivate,
                                    requestId = req.id,
                                    question = question,
                                )
                            }
                        } else {
                            null
                        },
                        onCancelAutoRetry = if (canMutatePeer) {
                            { targetRun ->
                                scope.launch {
                                    store.cancelAutoRetry(route.deviceId, route.chatId, route.isPrivate, targetRun.id)
                                        .onFailure { store.showBanner(it.message ?: L("取消重试失败", "Failed to cancel retry")) }
                                }
                            }
                        } else {
                            null
                        },
                        onQuote = if (agent?.archived != true) {
                            { q ->
                                editingSentRun = null
                                quotedMessage = q
                            }
                        } else {
                            null
                        },
                        onForward = { q -> forwardQuote = q },
                        onEditSent = { targetRun ->
                            isLaunchingNewTopic = false
                            editingSentRun = targetRun
                            quotedMessage = targetRun.quote
                        },
                    )
                }
                item(key = "topic-bottom") { Spacer(Modifier.height(8.dp)) }
            }

            ScrollToBottomPill(
                visible = anchor.showJumpButton,
                isStreaming = topic?.activeRun != null,
                onClick = { scope.launch { anchor.scrollToBottom(animated = true) } },
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 14.dp, bottom = 12.dp),
            )
        }

        if (!isLaunchingNewTopic && queued.isNotEmpty()) {
            QueuedRunsBanner(
                queuedRuns = queued,
                queuePaused = topic?.queuePaused == true,
                onSteer = { runId ->
                    store.sendQueueAction("steer", route.deviceId, route.chatId, route.isPrivate, runId)
                },
                onCancel = { runId ->
                    store.sendQueueAction("cancel", route.deviceId, route.chatId, route.isPrivate, runId)
                },
                onResumeQueue = { store.resumeSessionQueue(route.deviceId, route.chatId, route.isPrivate, route.topicId) },
            )
        }

        if (!isLaunchingNewTopic) {
            val activeBgRun = topic?.activeRun?.takeIf { it.isBackgroundWaiting }
            BackgroundTasksBar(
                run = activeBgRun,
                canStop = canStopBackgroundWaiting(activeBgRun, device, readOnly = agent?.archived == true),
                isStopping = activeBgRun != null && stoppingBackgroundRunId == activeBgRun.id,
                onStop = {
                    val target = activeBgRun ?: return@BackgroundTasksBar
                    if (stoppingBackgroundRunId == target.id) return@BackgroundTasksBar
                    stoppingBackgroundRunId = target.id
                    scope.launch {
                        try {
                            store.finishWaitingRun(route.deviceId, route.chatId, route.isPrivate, target.id)
                        } finally {
                            if (stoppingBackgroundRunId == target.id) {
                                stoppingBackgroundRunId = null
                            }
                        }
                    }
                },
            )
        }

        val topicSessionRec = store.sessionRecord(route.deviceId, route.topicId)
        val canStartSide = !isLaunchingNewTopic &&
            editingSentRun == null &&
            agent?.archived != true &&
            route.chatId.isNotBlank() &&
            route.topicId.isNotBlank() &&
            (opening != null ||
                handoffFrom != null ||
                topicSessionRec?.handoffFrom != null ||
                !topicSessionRec?.sourceRunId.isNullOrBlank() ||
                runs.any { SideCommandParser.isSettledHistoryStatus(it.status) } ||
                hasMore)

        ComposerBar(
            desktopScreenshot = desktopShot,
            onDesktopScreenshotConsumed = { desktopShot = null },
            deviceId = route.deviceId,
            agentId = route.agentId,
            chatId = if (isLaunchingNewTopic) newTopicChatId else route.chatId,
            isPrivate = if (isLaunchingNewTopic) newTopicIsPrivate else route.isPrivate,
            draftKey = activeDraftKey,
            isChatComposer = false,
            initialDraft = state.composerDrafts[activeDraftKey],
            externalPrompt = externalPrompt,
            quotedMessage = quotedMessage,
            onClearQuote = { quotedMessage = null },
            editingSentRun = editingSentRun,
            onCancelEditSent = {
                editingSentRun = null
                quotedMessage = null
            },
            isLaunchingNewTopic = isLaunchingNewTopic,
            hasOtherModeDraft = otherModeHasDraft,
            newTopicAgentName = agentName,
            onToggleNewTopic = if (canLaunchNewTopic) {
                { isLaunchingNewTopic = !isLaunchingNewTopic }
            } else {
                null
            },
            canStartSide = canStartSide,
            sideSourceIsTopic = !isMainSession,
            onSendSide = { text, attachments, references, selection ->
                val originTopicId = route.topicId
                val sourceDraftKey = activeDraftKey
                val activeQuote = quotedMessage
                quotedMessage = null
                store.sendMessage(
                    deviceId = route.deviceId,
                    agentId = route.agentId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    mode = SendTargetMode.NewTopic,
                    text = text,
                    attachments = attachments,
                    references = references,
                    quote = activeQuote,
                    selection = selection,
                    handoffFromSessionId = originTopicId,
                    onSent = { createdChatId, createdTopicId ->
                        val stillInOrigin = store.state.value.activeTopicRoute?.topicId == originTopicId
                        if (stillInOrigin && createdTopicId != null) {
                            store.openTopic(
                                route.copy(
                                    chatId = createdChatId ?: route.chatId,
                                    topicId = createdTopicId,
                                ),
                            )
                        } else {
                            store.showBanner(L("已创建分支话题", "Side topic created"))
                        }
                    },
                    onError = {
                        store.saveDraft(
                            sourceDraftKey,
                            ComposerDraft(
                                text = text,
                                composeNewTopic = false,
                                side = true,
                                references = references,
                                attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                            ),
                        )
                    },
                )
            },
            providers = state.providersByDevice[route.deviceId].orEmpty(),
            skills = store.composerSkills(
                state,
                route.deviceId,
                route.agentId,
                if (isLaunchingNewTopic) agent?.provider else (topic?.provider ?: agent?.provider),
            ),
            defaultProviderId = if (isLaunchingNewTopic) agent?.provider else (topic?.provider ?: agent?.provider),
            defaultModelId = if (isLaunchingNewTopic) agent?.model else (topic?.model ?: agent?.model),
            defaultEffort = if (isLaunchingNewTopic) agent?.effort else (topic?.effort ?: agent?.effort),
            defaultSpeed = if (isLaunchingNewTopic) agent?.resolvedSpeed else (topic?.speed ?: agent?.resolvedSpeed),
            defaultPermission = if (isLaunchingNewTopic) null else topic?.permission,
            agentPermissionPolicy = agent?.permission,
            activeRun = if (isLaunchingNewTopic) null else topic?.activeRun,
            store = store,
            onSend = { text, _, attachments, references, selection ->
                val activeSentEdit = editingSentRun
                val activeQuote = quotedMessage
                editingSentRun = null
                quotedMessage = null
                if (activeSentEdit != null) {
                    val sourceDraftKey = activeDraftKey
                    scope.launch { anchor.scrollToBottom(animated = true) }
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = route.chatId,
                        isPrivate = route.isPrivate,
                        mode = replyMode,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        replaceRunId = activeSentEdit.id,
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = false,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                } else if (isLaunchingNewTopic) {
                    val originTopicId = route.topicId
                    val targetChatId = newTopicChatId
                    val targetIsPrivate = newTopicIsPrivate
                    val sourceDraftKey = newTopicDraftKey
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = targetChatId,
                        isPrivate = targetIsPrivate,
                        mode = SendTargetMode.NewTopic,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        onSent = { createdChatId, createdTopicId ->
                            isLaunchingNewTopic = false
                            val stillInOrigin = store.state.value.activeTopicRoute?.topicId == originTopicId
                            if (stillInOrigin && createdChatId != null && createdTopicId != null) {
                                if (createdChatId == route.chatId && targetIsPrivate == route.isPrivate) {
                                    store.openTopic(route.copy(chatId = createdChatId, topicId = createdTopicId))
                                } else {
                                    store.openChat(
                                        ChatRoute(
                                            deviceId = route.deviceId,
                                            agentId = route.agentId,
                                            chatId = createdChatId,
                                            isPrivate = targetIsPrivate,
                                            initialTopicId = createdTopicId,
                                        ),
                                    )
                                }
                            } else {
                                store.showBanner(L("已创建新话题", "New topic created"))
                            }
                        },
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = true,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                } else {
                    val sourceDraftKey = activeDraftKey
                    scope.launch { anchor.scrollToBottom(animated = true) }
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = route.chatId,
                        isPrivate = route.isPrivate,
                        mode = replyMode,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = false,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                }
            },
            onSendWithDelivery = { text, _, attachments, references, selection, delivery, steerRunId ->
                val activeSentEdit = editingSentRun
                val activeQuote = quotedMessage
                editingSentRun = null
                quotedMessage = null
                if (activeSentEdit != null) {
                    val sourceDraftKey = activeDraftKey
                    scope.launch { anchor.scrollToBottom(animated = true) }
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = route.chatId,
                        isPrivate = route.isPrivate,
                        mode = replyMode,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        replaceRunId = activeSentEdit.id,
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = false,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                } else if (isLaunchingNewTopic) {
                    val originTopicId = route.topicId
                    val targetChatId = newTopicChatId
                    val targetIsPrivate = newTopicIsPrivate
                    val sourceDraftKey = newTopicDraftKey
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = targetChatId,
                        isPrivate = targetIsPrivate,
                        mode = SendTargetMode.NewTopic,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        onSent = { createdChatId, createdTopicId ->
                            isLaunchingNewTopic = false
                            val stillInOrigin = store.state.value.activeTopicRoute?.topicId == originTopicId
                            if (stillInOrigin && createdChatId != null && createdTopicId != null) {
                                if (createdChatId == route.chatId && targetIsPrivate == route.isPrivate) {
                                    store.openTopic(route.copy(chatId = createdChatId, topicId = createdTopicId))
                                } else {
                                    store.openChat(
                                        ChatRoute(
                                            deviceId = route.deviceId,
                                            agentId = route.agentId,
                                            chatId = createdChatId,
                                            isPrivate = targetIsPrivate,
                                            initialTopicId = createdTopicId,
                                        ),
                                    )
                                }
                            } else {
                                store.showBanner(L("已创建新话题", "New topic created"))
                            }
                        },
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = true,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                } else {
                    val sourceDraftKey = activeDraftKey
                    scope.launch { anchor.scrollToBottom(animated = true) }
                    store.sendMessage(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = route.chatId,
                        isPrivate = route.isPrivate,
                        mode = replyMode,
                        text = text,
                        attachments = attachments,
                        references = references,
                        quote = activeQuote,
                        selection = selection,
                        delivery = delivery,
                        steerRunId = steerRunId,
                        onError = {
                            store.saveDraft(
                                sourceDraftKey,
                                ComposerDraft(
                                    text = text,
                                    composeNewTopic = false,
                                    references = references,
                                    attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                                ),
                            )
                        },
                    )
                }
            },
            onStopActiveRun = if (isLaunchingNewTopic) {
                null
            } else {
                topic?.activeRun?.let { active ->
                    { store.sendRunAction("stop", route.deviceId, route.chatId, route.isPrivate, active.id) }
                }
            },
        )
    }

    inspectingEvidence?.let { item ->
        SessionEvidenceDetailDialog(
            item = item,
            canEdit = canEditEvidences,
            onDismiss = { inspectingEvidence = null },
            onFillPrompt = { prompt ->
                if (isLaunchingNewTopic) {
                    isLaunchingNewTopic = false
                }
                externalPrompt = System.currentTimeMillis() to prompt
            },
            onUpdateStatus = { nextStatus ->
                store.upsertSessionEvidence(
                    deviceId = route.deviceId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    sessionId = route.topicId,
                    input = SessionEvidenceInput(
                        key = item.key,
                        kind = item.kind,
                        label = item.label,
                        status = nextStatus,
                        summary = item.summary,
                        url = item.url,
                        source = item.source,
                    ),
                ).also { result ->
                    result.onSuccess { updated ->
                        inspectingEvidence = updated.firstOrNull { it.key == item.key } ?: item.copy(status = nextStatus)
                    }
                }
            },
            onRemove = {
                store.removeSessionEvidence(
                    deviceId = route.deviceId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    sessionId = route.topicId,
                    evidenceKey = item.key,
                )
            },
        )
    }

    if (showDrawer) {
        AgentDrawerSheet(
            device = device,
            agentId = route.agentId,
            agentName = agentName,
            currentChatId = route.chatId,
            currentTopicId = route.topicId,
            isCurrentTopicPinned = topic?.isPinned == true,
            currentTopicEvidenceCount = evidences.size,
            onToggleCurrentTopicPin = if (topic != null) {
                {
                    store.togglePinTopic(route.deviceId, topic.id, topic.isPinned, topic.pinnedAt)
                }
            } else {
                null
            },
            onPinCurrentTopicEvidence = if (canEditEvidences) {
                {
                    showDrawer = false
                    showPinEvidence = true
                }
            } else {
                null
            },
            drawer = state.activeDrawer,
            store = store,
            onDismiss = { showDrawer = false },
            onSelectMainChat = {
                val canonical = store.canonicalMainChat(route.deviceId, route.agentId)
                store.openChat(
                    ChatRoute(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = canonical?.id,
                        isPrivate = canonical?.isPrivate ?: false,
                    ),
                )
            },
            onSelectLegacyChat = { legacyChatId, legacyIsPrivate ->
                store.openChat(
                    ChatRoute(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = legacyChatId,
                        isPrivate = legacyIsPrivate,
                    ),
                )
            },
            onStartNewTopic = {
                val canonical = store.canonicalMainChat(route.deviceId, route.agentId)
                store.openChat(
                    ChatRoute(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = canonical?.id,
                        isPrivate = canonical?.isPrivate ?: false,
                        startWithNewTopic = true,
                    ),
                )
            },
            onSelectTopic = { topicItem ->
                if (topicItem.id == route.topicId && topicItem.chatId == route.chatId && topicItem.isPrivate == route.isPrivate) {
                    return@AgentDrawerSheet
                }
                val targetCid = topicItem.chatId.ifEmpty { route.chatId }
                store.openTopic(
                    TopicRoute(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = targetCid,
                        isPrivate = topicItem.isPrivate,
                        topicId = topicItem.id,
                    ),
                )
            },
            onOpenAgentProfile = {
                if (device != null && agent != null) onOpenAgentProfile(device, agent)
            },
        )
    }

    if (showPinEvidence) {
        PinSessionEvidenceDialog(
            onDismiss = { showPinEvidence = false },
            onSave = { input ->
                store.upsertSessionEvidence(
                    deviceId = route.deviceId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    sessionId = route.topicId,
                    input = input,
                )
            },
        )
    }

    changesRun?.let { run ->
        RunChangesSheet(
            device = device,
            agentId = route.agentId,
            agentRoots = agent?.workspaceRoots.orEmpty(),
            run = run,
            onDismiss = { changesRun = null },
            onOpenWorkspace = {
                changesRun = null
                if (device != null) {
                    onOpenWorkspace(device, route.agentId, agent?.workspaceRoots.orEmpty(), agent?.primaryRootId, null)
                }
            },
        )
    }

    if (showRenameDialog) {
        RenameConversationDialog(
            initialTitle = topic?.title.orEmpty(),
            isTopic = !isMainSession,
            onDismiss = { showRenameDialog = false },
            onSave = { nextTitle ->
                store.renameConversation(
                    deviceId = route.deviceId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    topicId = route.topicId,
                    title = nextTitle,
                )
            },
        )
    }

    forwardQuote?.let { q ->
        ForwardMessageSheet(
            sourceDeviceId = route.deviceId,
            sourceAgentId = route.agentId,
            sourceChatId = route.chatId,
            quote = q,
            store = store,
            onDismiss = { forwardQuote = null },
        )
    }

    inspectingWorkTask?.let { task ->
        BoundWorkTaskDetailSheet(
            initialTask = task,
            store = store,
            state = state,
            onDismiss = { inspectingWorkTask = null },
        )
    }
    }
}

internal enum class BoundWorkActionStage {
    PLAN_READY,
    REVIEW,
}

internal fun findBoundExecutionTask(
    tasks: List<UnifiedTaskItem>,
    deviceId: String,
    topicId: String,
    sessionTaskId: String? = null,
): UnifiedTaskItem? {
    val deviceTasks = tasks.filter { it.deviceId == deviceId }
    if (!sessionTaskId.isNullOrBlank()) {
        deviceTasks.firstOrNull { it.taskId == sessionTaskId }?.let { return it }
    }
    if (topicId.isBlank()) return null
    return deviceTasks.firstOrNull { it.execution?.sessionId == topicId }
}

internal fun resolveActionableWorkStage(
    task: UnifiedTaskItem,
    isTopicRunning: Boolean,
    latestRun: ArchiveRecord?,
): BoundWorkActionStage? {
    if (isTopicRunning) return null
    if (task.isCompletedOrClosed || task.isDecisionClosed) return null
    if (latestRun?.disableWriteTools == true && latestRun.status == "completed") {
        return BoundWorkActionStage.PLAN_READY
    }
    if (task.boardStatus == "review") {
        return BoundWorkActionStage.REVIEW
    }
    return null
}
