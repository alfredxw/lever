package app.lever.mobile.ui.chat

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material.icons.automirrored.outlined.ViewSidebar
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.ui.workspace.RemoteDesktopDialog
import app.lever.mobile.ui.workspace.canOpenDesktop
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.launch

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ChatDetailScreen(
    route: ChatRoute,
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
    val agentName = agent?.title?.takeIf { it.isNotBlank() } ?: route.agentId
    val timeline = state.activeTimeline
    val isAllSessions = route.scope == ChatViewScope.ALL_SESSIONS
    val agentLoadKey = "agent:${route.deviceId}:${route.agentId}"
    val chatKey = route.chatId?.let { LeverStore.chatKey(route.deviceId, it, route.isPrivate) }
    val isLoading = if (isAllSessions) agentLoadKey in state.loadingChatKeys else (chatKey != null && chatKey in state.loadingChatKeys)
    val hasMore = !isAllSessions && chatKey != null && state.hasMoreMainByKey[chatKey] == true
    val isLoadingOlder = !isAllSessions && chatKey != null && chatKey in state.loadingOlderKeys

    val listState = rememberLazyListState()
    val anchor = rememberTimelineScrollAnchorState(listState)

    var showDrawer by remember { mutableStateOf(false) }
    var changesRun by remember { mutableStateOf<ArchiveRecord?>(null) }
    var quotedMessage by remember(route.deviceId, route.chatId) { mutableStateOf<MessageQuote?>(null) }
    var editingSentRun by remember(route.deviceId, route.chatId) { mutableStateOf<ArchiveRecord?>(null) }
    var forwardQuote by remember { mutableStateOf<MessageQuote?>(null) }
    var showRenameDialog by remember { mutableStateOf(false) }
    val worksState by store.worksStore.state.collectAsState()
    val mainSessionId = timeline.mainSession?.id.orEmpty()
    val sessionWatches = remember(worksState.automationsByDevice, route.deviceId, mainSessionId) {
        store.worksStore.sessionWatches(route.deviceId, mainSessionId)
    }
    val canMutatePeer = device?.online != false && device?.node?.readOnlyFs != true
    val isMasterChat = remember(state.feedRows, agent, route.deviceId, route.agentId) {
        MasterAgentIdentity.isMasterAgent(state.feedRows, agent, route.deviceId, route.agentId)
    }
    val masterSnapshot = remember(
        isMasterChat,
        state.devices,
        state.feedRows,
        state.pendingAttentionRequests,
        state.pendingScriptDecisions,
        state.masterOptimisticDismissedIds,
        state.masterSnoozedAutomationsMs,
        worksState.automationsByDevice,
        worksState.unifiedTasks,
    ) {
        if (!isMasterChat) {
            MasterAttentionSnapshot()
        } else {
            MasterAttentionProjector.project(
                devices = state.devices,
                feedRows = state.feedRows,
                pendingRequests = state.pendingAttentionRequests,
                pendingScripts = state.pendingScriptDecisions,
                automationsByDevice = worksState.automationsByDevice,
                unifiedTasks = worksState.unifiedTasks,
                dismissedIds = state.masterOptimisticDismissedIds,
                snoozedAutomationUntilMs = state.masterSnoozedAutomationsMs,
            )
        }
    }
    var masterDeckMode by remember(route.deviceId, route.agentId) { mutableStateOf(MasterFloatingDeckMode.FOCUSED) }
    var showMasterHistory by remember { mutableStateOf(false) }
    var showMasterPad by remember { mutableStateOf(false) }
    val masterPadSummary = remember(isMasterChat, state.masterPadSummary, route.deviceId, route.agentId, route.chatId, route.isPrivate) {
        if (!isMasterChat) {
            null
        } else {
            state.masterPadSummary?.takeIf { it.deviceId == route.deviceId && it.agentId == route.agentId }
                ?: MasterPadSummary(
                    deviceId = route.deviceId,
                    agentId = route.agentId,
                    masterChatId = route.chatId,
                    masterIsPrivate = route.isPrivate,
                )
        }
    }
    val isImeVisible = WindowInsets.isImeVisible
    val showMasterExpandedScrim = isMasterChat &&
        masterDeckMode == MasterFloatingDeckMode.EXPANDED &&
        masterSnapshot.pending.isNotEmpty() &&
        !isImeVisible

    BackHandler { store.closeChat() }

    ObserveTimelineScrollAnchor(anchor)

    val draftKey = if (isAllSessions) {
        "${route.deviceId}|draft|${route.agentId}"
    } else {
        route.chatId?.let { "${route.deviceId}|chat|$it" } ?: "${route.deviceId}|draft|${route.agentId}"
    }
    val (allSessionsSendChatId, allSessionsSendIsPrivate) = remember(
        isAllSessions,
        route.deviceId,
        route.agentId,
        route.chatId,
        route.isPrivate,
        state.feedRows,
    ) {
        if (isAllSessions) {
            store.resolveNewTopicDestination(
                deviceId = route.deviceId,
                agentId = route.agentId,
                currentChatId = route.chatId.orEmpty(),
                currentIsPrivate = route.isPrivate,
            )
        } else {
            route.chatId to route.isPrivate
        }
    }

    val linkContext = remember(device, route.agentId, agent?.workspaceRoots, agent?.primaryRootId) {
        ChatLinkContext(
            device = device,
            agentId = route.agentId,
            agentRoots = agent?.workspaceRoots.orEmpty(),
            primaryRootId = agent?.primaryRootId,
        )
    }

    var showDesktop by remember(route.deviceId, draftKey) { mutableStateOf(false) }
    var desktopShot by remember(route.deviceId, draftKey) { mutableStateOf<ByteArray?>(null) }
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
        val chatDisplayTitle = when {
            isMasterChat -> agentName
            isAllSessions -> "$agentName · ${L("全部会话", "All sessions")}"
            else -> timeline.mainSession?.title?.takeIf { it.isNotBlank() } ?: agentName
        }
        ConversationTopBar(
            title = chatDisplayTitle,
            isSyncing = isLoading || state.isSyncing,
            device = device,
            showDrawerUnreadDot = state.activeDrawer.activeTopics.any { it.isUnread },
            isMasterMode = isMasterChat,
            masterPadCount = masterPadSummary?.visibleCount ?: 0,
            masterPadHasWaiting = masterPadSummary?.hasWaiting == true,
            masterPadHasUnread = masterPadSummary?.hasUnreadDone == true,
            onOpenMasterPad = if (isMasterChat) {
                {
                    LeverHaptics.light(view)
                    showMasterPad = true
                }
            } else null,
            onOpenMasterProfile = if (isMasterChat && device != null && agent != null) {
                {
                    LeverHaptics.light(view)
                    onOpenAgentProfile(device, agent)
                }
            } else null,
            masterHistoryCount = if (isMasterChat) {
                masterSnapshot.snoozed.size + state.masterResolvedReceipts.size
            } else null,
            onOpenMasterHistory = if (isMasterChat) {
                {
                    LeverHaptics.light(view)
                    showMasterHistory = true
                }
            } else null,
            onRename = if (!isMasterChat && !isAllSessions && canMutatePeer && !route.chatId.isNullOrEmpty()) {
                { showRenameDialog = true }
            } else {
                null
            },
            onBack = { store.closeChat() },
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
                else onOpenTerminal(device, route.agentId, timeline.mainSession?.id, draftKey)
            },
        )

        if (sessionWatches.isNotEmpty()) {
            SessionWatchBar(
                deviceId = route.deviceId,
                watches = sessionWatches,
                readOnly = device?.node?.readOnlyFs == true || device?.node?.accessLevel != "admin",
                worksStore = store.worksStore,
                onOpenAutomations = {
                    store.closeChat()
                    store.selectTab(MainTab.AUTOMATIONS)
                },
            )
        }

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            if (timeline.entries.isEmpty() && !isLoading) {
                Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, modifier = Modifier.padding(32.dp)) {
                        Text(agentName, style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                        Spacer(Modifier.height(6.dp))
                        Text(
                            text = agent?.description?.takeIf { it.isNotBlank() } ?: L("在下方输入消息即可发起对话或独立话题", "Type a message below to start a chat or new topic"),
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )
                    }
                }
            } else {
                LazyColumn(
                    state = listState,
                    modifier = Modifier
                        .fillMaxSize()
                        .nestedScroll(anchor.nestedScrollConnection)
                        .imeNestedScroll(),
                    contentPadding = PaddingValues(horizontal = 14.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp),
                ) {
                    val loadOlderChatId = if (hasMore) route.chatId else null
                    if (loadOlderChatId != null) {
                        item(key = "load-older") {
                            Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                                TextButton(
                                    enabled = !isLoadingOlder,
                                    onClick = { store.loadOlderMain(route.deviceId, loadOlderChatId, route.isPrivate) },
                                ) {
                                    if (isLoadingOlder) {
                                        CircularProgressIndicator(modifier = Modifier.size(14.dp), strokeWidth = 1.8.dp, color = colors.inkSecondary)
                                        Spacer(Modifier.width(6.dp))
                                    }
                                    Text(L("加载更早历史", "Load older messages"), color = colors.inkSecondary, fontSize = 13.sp)
                                }
                            }
                        }
                    }

                    items(timeline.entries, key = { it.id }) { entry ->
                        when (entry) {
                            is TimelineEntry.MainRun -> {
                                val stepKey = "${route.deviceId}:${entry.run.id}"
                                RunTurnView(
                                    run = entry.run,
                                    requests = entry.requests,
                                    backgroundTopics = entry.backgroundTopics,
                                    device = device,
                                    agentId = route.agentId,
                                    spaceId = state.spaceId,
                                    loadedSteps = state.runStepsByKey[stepKey],
                                    isLoadingSteps = stepKey in state.loadingRunStepsKeys,
                                    store = store,
                                    highlightedNoticeId = state.highlightedNoticeId,
                                    onOpenChanges = { changesRun = it },
                                    onOpenCreatedTopic = { ref ->
                                        val targetCid = ref.chatId.ifBlank { route.chatId.orEmpty() }
                                        if (targetCid.isNotEmpty()) {
                                            if (targetCid == route.chatId) {
                                                store.openTopic(
                                                    TopicRoute(
                                                        deviceId = route.deviceId,
                                                        agentId = route.agentId,
                                                        chatId = targetCid,
                                                        isPrivate = route.isPrivate,
                                                        topicId = ref.sessionId,
                                                    ),
                                                )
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
                                            val cid = route.chatId.orEmpty()
                                            val sid = targetRun.sessionId.orEmpty()
                                            if (cid.isNotEmpty() && sid.isNotEmpty()) {
                                                scope.launch {
                                                    store.forkSession(
                                                        deviceId = route.deviceId,
                                                        chatId = cid,
                                                        isPrivate = route.isPrivate,
                                                        sessionId = sid,
                                                        upToRunId = targetRun.id,
                                                    ).onSuccess { forked ->
                                                        store.openTopic(
                                                            TopicRoute(
                                                                deviceId = route.deviceId,
                                                                agentId = route.agentId,
                                                                chatId = cid,
                                                                isPrivate = route.isPrivate,
                                                                topicId = forked.id,
                                                            ),
                                                        )
                                                    }.onFailure { err ->
                                                        store.showBanner(err.message ?: L("分叉话题失败", "Failed to fork topic"))
                                                    }
                                                }
                                            }
                                        }
                                    } else {
                                        null
                                    },
                                    agentName = agentName,
                                    canEditSent = agent?.archived != true && timeline.mainActiveRun == null && canMutatePeer,
                                    onClarifyRequest = if (canMutatePeer) {
                                        { req, question ->
                                            store.clarifyRequest(
                                                deviceId = route.deviceId,
                                                chatId = route.chatId.orEmpty(),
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
                                            val cid = route.chatId.orEmpty()
                                            if (cid.isNotEmpty()) {
                                                scope.launch {
                                                    store.cancelAutoRetry(route.deviceId, cid, route.isPrivate, targetRun.id)
                                                        .onFailure { store.showBanner(it.message ?: L("取消重试失败", "Failed to cancel retry")) }
                                                }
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
                                        editingSentRun = targetRun
                                        quotedMessage = targetRun.quote
                                    },
                                )
                            }
                            is TimelineEntry.TopicCard -> {
                                TopicTimelineCard(
                                    topic = entry.topic,
                                    onClick = {
                                        val cid = entry.topic.chatId.ifEmpty { route.chatId.orEmpty() }
                                        if (cid.isNotEmpty() && entry.topic.status != "sending") {
                                            LeverHaptics.light(view)
                                            store.openTopic(
                                                TopicRoute(
                                                    deviceId = route.deviceId,
                                                    agentId = route.agentId,
                                                    chatId = cid,
                                                    isPrivate = route.isPrivate,
                                                    topicId = entry.topic.id,
                                                ),
                                            )
                                        }
                                    },
                                )
                            }
                            is TimelineEntry.ComparisonCard -> {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                                        .padding(12.dp),
                                ) {
                                    Text(L("多模型对比 (${entry.comparison.sessionIds.size})", "Multi-Model Comparison (${entry.comparison.sessionIds.size})"), style = MaterialTheme.typography.labelMedium, color = colors.inkSecondary)
                                    Spacer(Modifier.height(4.dp))
                                    Text(entry.comparison.message.input, style = MaterialTheme.typography.bodyMedium, color = colors.inkPrimary, maxLines = 3)
                                }
                            }
                        }
                    }
                    item(key = "bottom-spacer") {
                        val extraDeckPad = when {
                            !isMasterChat || masterSnapshot.pending.isEmpty() -> 8.dp
                            isImeVisible || masterDeckMode == MasterFloatingDeckMode.MINIMIZED -> 54.dp
                            else -> 240.dp
                        }
                        Spacer(Modifier.height(extraDeckPad))
                    }
                }
            }

            ScrollToBottomPill(
                visible = anchor.showJumpButton && !showMasterExpandedScrim,
                isStreaming = timeline.mainActiveRun != null,
                onClick = { scope.launch { anchor.scrollToBottom(animated = true) } },
                modifier = Modifier
                    .align(Alignment.BottomEnd)
                    .padding(end = 14.dp, bottom = if (isMasterChat && masterSnapshot.pending.isNotEmpty()) 58.dp else 12.dp),
            )

            // Soft tap-to-fold scrim behind Master's expanded flat deck
            androidx.compose.animation.AnimatedVisibility(
                visible = showMasterExpandedScrim,
                enter = fadeIn(),
                exit = fadeOut(),
                modifier = Modifier.matchParentSize(),
            ) {
                Box(
                    modifier = Modifier
                        .matchParentSize()
                        .background(colors.canvas.copy(alpha = 0.72f))
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null,
                        ) {
                            LeverHaptics.light(view)
                            masterDeckMode = MasterFloatingDeckMode.FOCUSED
                        },
                )
            }

            if (isMasterChat && masterSnapshot.pending.isNotEmpty()) {
                MasterFloatingDecisionDeck(
                    store = store,
                    state = state,
                    snapshot = masterSnapshot,
                    isImeVisible = isImeVisible,
                    showDeviceBadge = state.hostDevices.size > 1,
                    deckMode = masterDeckMode,
                    onDeckModeChange = { masterDeckMode = it },
                    onAskMaster = { quote ->
                        quotedMessage = quote
                    },
                    modifier = Modifier.align(Alignment.BottomCenter),
                )
            }
        }

        if (timeline.mainQueuedRuns.isNotEmpty() && route.chatId != null) {
            QueuedRunsBanner(
                queuedRuns = timeline.mainQueuedRuns,
                queuePaused = timeline.mainSession?.queuePaused == true,
                onSteer = { runId ->
                    store.sendQueueAction("steer", route.deviceId, route.chatId, route.isPrivate, runId)
                },
                onCancel = { runId ->
                    store.sendQueueAction("cancel", route.deviceId, route.chatId, route.isPrivate, runId)
                },
                onResumeQueue = timeline.mainSession?.id?.let { sid ->
                    { store.resumeSessionQueue(route.deviceId, route.chatId, route.isPrivate, sid) }
                },
            )
        }

        ComposerBar(
            desktopScreenshot = desktopShot,
            onDesktopScreenshotConsumed = { desktopShot = null },
            deviceId = route.deviceId,
            agentId = route.agentId,
            chatId = if (isAllSessions) allSessionsSendChatId else route.chatId,
            isPrivate = if (isAllSessions) allSessionsSendIsPrivate else route.isPrivate,
            draftKey = draftKey,
            isChatComposer = true,
            newSessionOnly = isAllSessions,
            defaultToMain = isMasterChat && !isAllSessions,
            initialDraft = state.composerDrafts[draftKey],
            quotedMessage = quotedMessage,
            onClearQuote = { quotedMessage = null },
            editingSentRun = editingSentRun,
            onCancelEditSent = {
                editingSentRun = null
                quotedMessage = null
            },
            providers = state.providersByDevice[route.deviceId].orEmpty(),
            skills = state.skillsByDevice[route.deviceId].orEmpty(),
            defaultProviderId = if (isAllSessions) agent?.provider else (timeline.mainProvider ?: agent?.provider),
            defaultModelId = if (isAllSessions) agent?.model else (timeline.mainModel ?: agent?.model),
            defaultEffort = if (isAllSessions) agent?.effort else (timeline.mainEffort ?: agent?.effort),
            defaultSpeed = if (isAllSessions) agent?.resolvedSpeed.orEmpty() else timeline.mainSpeed.ifEmpty { agent?.resolvedSpeed.orEmpty() },
            defaultPermission = if (isAllSessions) agent?.permission else (timeline.mainPermission ?: agent?.permission),
            activeRun = if (isAllSessions) null else timeline.mainActiveRun,
            store = store,
            onSend = { text, newTopic, attachments, references, selection ->
                scope.launch { anchor.scrollToBottom(animated = true) }
                val activeSentEdit = editingSentRun
                val activeQuote = quotedMessage
                val sourceDraftKey = draftKey
                editingSentRun = null
                quotedMessage = null
                val targetChatId = if (isAllSessions) allSessionsSendChatId else (route.chatId ?: activeSentEdit?.chatId)
                val targetIsPrivate = if (isAllSessions) allSessionsSendIsPrivate else route.isPrivate
                val targetMode = when {
                    activeSentEdit != null -> SendTargetMode.Main
                    isAllSessions || newTopic -> SendTargetMode.NewTopic
                    else -> SendTargetMode.Main
                }
                store.sendMessage(
                    deviceId = route.deviceId,
                    agentId = route.agentId,
                    chatId = targetChatId,
                    isPrivate = targetIsPrivate,
                    mode = targetMode,
                    text = text,
                    attachments = attachments,
                    references = references,
                    quote = activeQuote,
                    selection = selection,
                    replaceRunId = activeSentEdit?.id,
                    onError = {
                        store.saveDraft(
                            sourceDraftKey,
                            ComposerDraft(
                                text = text,
                                composeNewTopic = newTopic,
                                references = references,
                                attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                            ),
                        )
                    },
                )
            },
            onSendWithDelivery = { text, newTopic, attachments, references, selection, delivery, steerRunId ->
                scope.launch { anchor.scrollToBottom(animated = true) }
                val activeSentEdit = editingSentRun
                val activeQuote = quotedMessage
                val sourceDraftKey = draftKey
                editingSentRun = null
                quotedMessage = null
                val targetChatId = if (isAllSessions) allSessionsSendChatId else (route.chatId ?: activeSentEdit?.chatId)
                val targetIsPrivate = if (isAllSessions) allSessionsSendIsPrivate else route.isPrivate
                val targetMode = when {
                    activeSentEdit != null -> SendTargetMode.Main
                    isAllSessions || newTopic -> SendTargetMode.NewTopic
                    else -> SendTargetMode.Main
                }
                store.sendMessage(
                    deviceId = route.deviceId,
                    agentId = route.agentId,
                    chatId = targetChatId,
                    isPrivate = targetIsPrivate,
                    mode = targetMode,
                    text = text,
                    attachments = attachments,
                    references = references,
                    quote = activeQuote,
                    selection = selection,
                    delivery = if (activeSentEdit != null || isAllSessions) null else delivery,
                    steerRunId = if (activeSentEdit != null || isAllSessions) null else steerRunId,
                    replaceRunId = activeSentEdit?.id,
                    onError = {
                        store.saveDraft(
                            sourceDraftKey,
                            ComposerDraft(
                                text = text,
                                composeNewTopic = newTopic,
                                references = references,
                                attachments = attachments.map { PersistedDraftAttachment(it.id, it.name, it.isImage, it) },
                            ),
                        )
                    },
                )
            },
            onStopActiveRun = if (isAllSessions) {
                null
            } else {
                timeline.mainActiveRun?.let { active ->
                    {
                        route.chatId?.let { cid ->
                            store.sendRunAction("stop", route.deviceId, cid, route.isPrivate, active.id)
                        }
                    }
                }
            },
        )
    }

    if (showDrawer) {
        AgentDrawerSheet(
            device = device,
            agentId = route.agentId,
            agentName = agentName,
            currentChatId = route.chatId,
            currentTopicId = null,
            drawer = state.activeDrawer,
            store = store,
            onDismiss = { showDrawer = false },
            onSelectChat = { newChatId ->
                store.openChat(
                    ChatRoute(
                        deviceId = route.deviceId,
                        agentId = route.agentId,
                        chatId = newChatId,
                        isPrivate = route.isPrivate,
                        scope = if (newChatId == null) ChatViewScope.ALL_SESSIONS else ChatViewScope.SINGLE_CHAT,
                    ),
                )
            },
            onSelectTopic = { topicItem ->
                val cid = topicItem.chatId.ifEmpty { route.chatId.orEmpty() }
                if (cid.isNotEmpty()) {
                    store.openTopic(
                        TopicRoute(
                            deviceId = route.deviceId,
                            agentId = route.agentId,
                            chatId = cid,
                            isPrivate = topicItem.isPrivate,
                            topicId = topicItem.id,
                        ),
                    )
                }
            },
            onOpenAgentProfile = {
                if (device != null && agent != null) onOpenAgentProfile(device, agent)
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

    if (showRenameDialog && !route.chatId.isNullOrEmpty()) {
        RenameConversationDialog(
            initialTitle = timeline.mainSession?.title?.takeIf { it.isNotBlank() } ?: agentName,
            isTopic = false,
            onDismiss = { showRenameDialog = false },
            onSave = { nextTitle ->
                store.renameConversation(
                    deviceId = route.deviceId,
                    chatId = route.chatId,
                    isPrivate = route.isPrivate,
                    topicId = null,
                    title = nextTitle,
                )
            },
        )
    }

    forwardQuote?.let { q ->
        ForwardMessageSheet(
            sourceDeviceId = route.deviceId,
            sourceAgentId = route.agentId,
            sourceChatId = route.chatId.orEmpty(),
            quote = q,
            store = store,
            onDismiss = { forwardQuote = null },
        )
    }

    if (isMasterChat && showMasterHistory) {
        MasterAttentionHistorySheet(
            store = store,
            state = state,
            snapshot = masterSnapshot,
            onDismiss = { showMasterHistory = false },
        )
    }

    if (isMasterChat && showMasterPad && masterPadSummary != null) {
        MasterPadBottomSheet(
            summary = masterPadSummary,
            masterName = agentName,
            masterAvatar = agent?.avatar,
            masterAvatarSpec = agent?.avatarSpec,
            spaceId = state.spaceId,
            store = store,
            showOpenMasterChatAction = false,
            onOpenMasterChat = null,
            onOpenProfile = if (device != null && agent != null) {
                { onOpenAgentProfile(device, agent) }
            } else null,
            onOpenTopic = { topicRoute -> store.openTopic(topicRoute) },
            onOpenAgentChat = { devId, aid, cid, isPriv, tid ->
                if (!tid.isNullOrEmpty()) {
                    store.openTopic(TopicRoute(devId, aid, cid, isPriv, tid))
                } else {
                    store.openChat(ChatRoute(deviceId = devId, agentId = aid, chatId = cid, isPrivate = isPriv, scope = ChatViewScope.SINGLE_CHAT))
                }
            },
            onDismiss = { showMasterPad = false },
        )
    }
    }
}

@Composable
fun ConversationTopBar(
    title: String,
    isSyncing: Boolean,
    device: DeviceInfo?,
    showDrawerUnreadDot: Boolean,
    isMasterMode: Boolean = false,
    masterPadCount: Int = 0,
    masterPadHasWaiting: Boolean = false,
    masterPadHasUnread: Boolean = false,
    onOpenMasterPad: (() -> Unit)? = null,
    onOpenMasterProfile: (() -> Unit)? = null,
    masterHistoryCount: Int? = null,
    onOpenMasterHistory: (() -> Unit)? = null,
    onRename: (() -> Unit)? = null,
    onInspectWorkItem: (() -> Unit)? = null,
    onBack: () -> Unit,
    onOpenDrawer: () -> Unit,
    onOpenWorkspace: () -> Unit,
    onOpenDesktop: () -> Unit,
    onOpenTerminal: () -> Unit,
) {
    val colors = LeverTheme.colors
    var titleMenuExpanded by remember { mutableStateOf(false) }
    val showTitleMenu = onInspectWorkItem != null
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(
            contentAlignment = Alignment.Center,
            modifier = Modifier
                .size(38.dp)
                .clip(CircleShape)
                .background(colors.surface)
                .border(0.5.dp, colors.hairline, CircleShape)
                .iosPressClickable { onBack() },
        ) {
            Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = L("返回", "Back"), tint = colors.inkPrimary, modifier = Modifier.size(19.dp))
        }

        Box(modifier = Modifier.weight(1f)) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(18.dp))
                    .iosPressClickable {
                        if (showTitleMenu) {
                            titleMenuExpanded = true
                        } else if (isMasterMode) {
                            onOpenMasterProfile?.invoke()
                        } else {
                            (onRename ?: onOpenDrawer)()
                        }
                    }
                    .padding(horizontal = 4.dp, vertical = 6.dp),
            ) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (showTitleMenu) {
                    Icon(
                        Icons.Outlined.KeyboardArrowDown,
                        contentDescription = L("话题选项", "Topic options"),
                        tint = colors.inkTertiary,
                        modifier = Modifier.size(15.dp),
                    )
                } else if (onRename != null) {
                    Icon(
                        Icons.Outlined.Edit,
                        contentDescription = L("重命名", "Rename"),
                        tint = colors.inkTertiary,
                        modifier = Modifier.size(13.dp),
                    )
                }
                if (isSyncing) {
                    CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = colors.inkTertiary)
                }
            }

            if (showTitleMenu) {
                DropdownMenu(
                    expanded = titleMenuExpanded,
                    containerColor = colors.surface,
                    onDismissRequest = { titleMenuExpanded = false },
                ) {
                    if (onRename != null) {
                        DropdownMenuItem(
                            text = { Text(L("重命名话题", "Rename Topic"), color = colors.inkPrimary, fontSize = 14.sp) },
                            leadingIcon = {
                                Icon(Icons.Outlined.Edit, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                            },
                            onClick = {
                                titleMenuExpanded = false
                                onRename()
                            },
                        )
                    }
                    DropdownMenuItem(
                        text = { Text(L("查看关联工作项", "View Work Item"), color = colors.inkPrimary, fontSize = 14.sp) },
                        leadingIcon = {
                            Icon(Icons.Outlined.CheckBox, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(18.dp))
                        },
                        onClick = {
                            titleMenuExpanded = false
                            onInspectWorkItem?.invoke()
                        },
                    )
                }
            }
        }

        if (isMasterMode && onOpenMasterPad != null) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
                modifier = Modifier
                    .height(38.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(if (masterPadHasWaiting) colors.approvalAmberSoft else colors.surface)
                    .border(
                        width = if (masterPadHasWaiting) 0.75.dp else 0.5.dp,
                        color = if (masterPadHasWaiting) colors.approvalAmber.copy(alpha = 0.35f) else colors.hairline,
                        shape = RoundedCornerShape(999.dp),
                    )
                    .iosPressClickable { onOpenMasterPad() }
                    .padding(horizontal = 11.dp),
            ) {
                Icon(
                    Icons.Outlined.Layers,
                    contentDescription = L("在办任务", "Live tasks"),
                    tint = if (masterPadHasWaiting) colors.approvalAmber else colors.inkPrimary,
                    modifier = Modifier.size(15.dp),
                )
                Text(
                    text = if (masterPadCount > 0) L("在办 $masterPadCount", "Live $masterPadCount") else L("在办", "Live"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = if (masterPadHasWaiting) colors.approvalAmber else colors.inkPrimary,
                    style = TabularNumberStyle,
                )
                if (masterPadHasWaiting) {
                    Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(colors.approvalAmber))
                } else if (masterPadHasUnread) {
                    Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(colors.unreadRed))
                }
            }
        }

        if (onOpenMasterHistory != null) {
            val historyCount = masterHistoryCount ?: 0
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                modifier = Modifier
                    .height(38.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(999.dp))
                    .iosPressClickable { onOpenMasterHistory() }
                    .padding(horizontal = if (historyCount > 0) 11.dp else 10.dp),
            ) {
                Icon(
                    Icons.Outlined.History,
                    contentDescription = L("延后与已处理", "Snoozed & History"),
                    tint = colors.inkPrimary,
                    modifier = Modifier.size(17.dp),
                )
                if (historyCount > 0) {
                    Text(
                        text = "$historyCount",
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        style = TabularNumberStyle,
                    )
                }
            }
        }

        // Grouped Workspace + Terminal Capsule matching iOS WorkspaceActions
        Row(
            modifier = Modifier
                .clip(RoundedCornerShape(20.dp))
                .background(colors.surface)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(20.dp))
                .padding(horizontal = 3.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(36.dp)
                    .iosPressClickable { onOpenWorkspace() },
            ) {
                Icon(
                    Icons.Outlined.Folder,
                    contentDescription = L("工作区", "Workspace"),
                    tint = if (NodeAction.WORKSPACE.unavailableReason(device) == null) colors.inkPrimary else colors.inkTertiary,
                    modifier = Modifier.size(18.dp),
                )
            }
            if (device?.canOpenDesktop == true) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier.size(36.dp).iosPressClickable { onOpenDesktop() },
                ) {
                    Icon(Icons.Outlined.DesktopWindows, contentDescription = L("远程桌面", "Remote Desktop"), tint = colors.inkPrimary, modifier = Modifier.size(18.dp))
                }
            }
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(36.dp)
                    .iosPressClickable { onOpenTerminal() },
            ) {
                Icon(
                    Icons.Outlined.Terminal,
                    contentDescription = L("远程终端", "Terminal"),
                    tint = if (NodeAction.TERMINAL.unavailableReason(device) == null) colors.inkPrimary else colors.inkTertiary,
                    modifier = Modifier.size(18.dp),
                )
            }
        }

        if (!isMasterMode) {
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(38.dp)
                    .clip(CircleShape)
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, CircleShape)
                    .iosPressClickable { onOpenDrawer() },
            ) {
                Icon(Icons.AutoMirrored.Outlined.ViewSidebar, contentDescription = L("话题侧栏", "Topics drawer"), tint = colors.inkPrimary, modifier = Modifier.size(18.dp))
                if (showDrawerUnreadDot) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.TopEnd)
                            .padding(top = 6.dp, end = 6.dp)
                            .size(7.dp)
                            .clip(CircleShape)
                            .background(colors.unreadRed),
                    )
                }
            }
        }
    }
}
