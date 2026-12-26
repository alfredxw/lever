package app.lever.mobile.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.AccountCircle
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.agents.AgentProfileSheet
import app.lever.mobile.ui.agents.CreateAgentSheet
import app.lever.mobile.ui.automations.AutomationsScreen
import app.lever.mobile.ui.chat.ChatDetailScreen
import app.lever.mobile.ui.chat.ScriptDecisionsBanner
import app.lever.mobile.ui.chat.TopicDetailScreen
import app.lever.mobile.ui.chat.UnifiedPendingFloatingBar
import app.lever.mobile.ui.chat.UnifiedPendingSheet
import kotlinx.coroutines.delay
import app.lever.mobile.ui.feed.FeedScreen
import app.lever.mobile.ui.feed.GlobalSearchSheet
import app.lever.mobile.ui.onboarding.PairingScreen
import app.lever.mobile.ui.settings.SettingsScreen
import app.lever.mobile.ui.terminal.TerminalScreen
import app.lever.mobile.ui.works.NotesEditorScreen
import app.lever.mobile.ui.works.WorksScreen
import app.lever.mobile.ui.workspace.WorkspaceSheet

private data class WorkspaceModalState(
    val device: DeviceInfo,
    val agentId: String,
    val roots: List<WorkspaceRoot>,
    val primaryRootId: String? = null,
    val destination: InitialWorkspaceDestination? = null,
    val sessionId: String? = null,
)

private data class TerminalModalState(
    val device: DeviceInfo,
    val agentId: String,
    val sessionId: String? = null,
    val draftKey: String? = null,
)

@Composable
fun RootContainer(store: LeverStore) {
    val state by store.state.collectAsState()
    val colors = LeverTheme.colors
    val view = LocalView.current

    var showGlobalSearch by remember { mutableStateOf(false) }
    var showCreateAgent by remember { mutableStateOf(false) }
    var duplicateAgentTemplate by remember { mutableStateOf<Pair<String, ArchiveRecord>?>(null) }
    var workspaceModal by remember { mutableStateOf<WorkspaceModalState?>(null) }
    var terminalTarget by remember { mutableStateOf<TerminalModalState?>(null) }
    var profileModal by remember { mutableStateOf<Pair<DeviceInfo, ArchiveRecord>?>(null) }
    var openedNote by remember { mutableStateOf<Pair<String, String>?>(null) }
    var showAddPairing by remember { mutableStateOf(false) }
    var showUnifiedPendingSheet by remember { mutableStateOf(false) }
    var unifiedPendingFilter by remember { mutableStateOf(MasterAttentionFilter.ALL) }

    val worksState by store.worksStore.state.collectAsState()
    val rootPendingSnapshot = remember(
        state.devices,
        state.feedRows,
        state.pendingAttentionRequests,
        state.pendingScriptDecisions,
        state.masterOptimisticDismissedIds,
        state.masterSnoozedAutomationsMs,
        worksState.automationsByDevice,
        worksState.unifiedTasks,
    ) {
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
    fun openUnifiedPending(filter: MasterAttentionFilter = MasterAttentionFilter.ALL) {
        unifiedPendingFilter = filter
        showUnifiedPendingSheet = true
    }

    LaunchedEffect(state.pendingPairLink) {
        if (!state.pendingPairLink.isNullOrBlank()) {
            showAddPairing = true
        }
    }

    LaunchedEffect(state.isPaired, state.devices.size) {
        if (!state.isPaired) return@LaunchedEffect
        while (true) {
            store.refreshScriptDecisions()
            delay(30_000L)
        }
    }

    Box(modifier = Modifier.fillMaxSize().background(colors.canvas)) {
        when {
            !state.bootstrapped -> {
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    CircularProgressIndicator(modifier = Modifier.size(24.dp), strokeWidth = 2.dp, color = colors.inkPrimary)
                }
            }
            state.credentialStorageError != null -> {
                CredentialStorageRecoveryView(
                    errorMessage = state.credentialStorageError!!,
                    retrying = state.retryingCredentialStorage,
                    onRetry = { store.retryCredentialStorageBootstrap() },
                    onReset = { store.resetCorruptedLocalCredentials() },
                )
            }
            !state.isPaired || showAddPairing -> {
                PairingScreen(
                    store = store,
                    onClose = if (state.isPaired) ({ showAddPairing = false }) else null,
                )
            }
            terminalTarget != null -> {
                val target = terminalTarget!!
                TerminalScreen(
                    deviceId = target.device.id,
                    deviceName = target.device.name.ifBlank { target.device.id },
                    agentId = target.agentId,
                    sessionId = target.sessionId,
                    onSendToChat = target.draftKey?.let { key ->
                        { ref ->
                            val existing = store.state.value.composerDrafts[key]
                                ?: ComposerDraft()
                            val nextRefs = if (existing.references.any { it.stableId == ref.stableId }) {
                                existing.references
                            } else {
                                existing.references + ref
                            }
                            store.saveDraft(
                                key,
                                existing.copy(
                                    references = nextRefs,
                                    updatedAt = System.currentTimeMillis().toDouble(),
                                ),
                            )
                            terminalTarget = null
                        }
                    },
                    onClose = { terminalTarget = null },
                )
            }
            openedNote != null -> {
                val (devId, noteId) = openedNote!!
                NotesEditorScreen(
                    deviceId = devId,
                    noteId = noteId,
                    store = store,
                    worksStore = store.worksStore,
                    onClose = { openedNote = null },
                )
            }
            state.activeTopicRoute != null -> {
                val topicRoute = state.activeTopicRoute!!
                TopicDetailScreen(
                    route = topicRoute,
                    store = store,
                    state = state,
                    onOpenWorkspace = { dev, aid, roots, primaryRootId, dest ->
                        workspaceModal = WorkspaceModalState(dev, aid, roots, primaryRootId, dest, sessionId = topicRoute.topicId)
                    },
                    onOpenTerminal = { dev, aid, sid, draftKey ->
                        terminalTarget = TerminalModalState(dev, aid, sid, draftKey)
                    },
                    onOpenAgentProfile = { dev, agent -> profileModal = dev to agent },
                )
            }
            state.activeChatRoute != null -> {
                val chatRoute = state.activeChatRoute!!
                val mainSessionId = state.activeTimeline.mainSession?.id
                ChatDetailScreen(
                    route = chatRoute,
                    store = store,
                    state = state,
                    onOpenWorkspace = { dev, aid, roots, primaryRootId, dest ->
                        workspaceModal = WorkspaceModalState(dev, aid, roots, primaryRootId, dest, sessionId = mainSessionId)
                    },
                    onOpenTerminal = { dev, aid, sid, draftKey ->
                        terminalTarget = TerminalModalState(dev, aid, sid, draftKey)
                    },
                    onOpenAgentProfile = { dev, agent -> profileModal = dev to agent },
                )
            }
            else -> {
                // 4-Tab Monochrome Shell mirroring iOS LeverApp: Chats | Works | Automations | Settings
                Column(modifier = Modifier.fillMaxSize()) {
                    Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
                        when (state.selectedTab) {
                            MainTab.CHATS -> FeedScreen(
                                store = store,
                                state = state,
                                onOpenSearch = { showGlobalSearch = true },
                                onOpenCreateAgent = { showCreateAgent = true },
                                onOpenPending = { openUnifiedPending(it) },
                            )
                            MainTab.WORKS -> WorksScreen(
                                store = store,
                                state = state,
                                worksStore = store.worksStore,
                                onOpenNote = { devId, noteId -> openedNote = devId to noteId },
                                onOpenPending = { openUnifiedPending(it) },
                            )
                            MainTab.AUTOMATIONS -> AutomationsScreen(
                                store = store,
                                state = state,
                                worksStore = store.worksStore,
                                onOpenPending = { openUnifiedPending(it) },
                            )
                            MainTab.SETTINGS -> SettingsScreen(
                                store = store,
                                state = state,
                                onOpenAddPairing = { showAddPairing = true },
                            )
                        }
                    }

                    UnifiedPendingFloatingBar(
                        store = store,
                        snapshot = rootPendingSnapshot,
                        onOpenSheet = { openUnifiedPending(it) },
                    )

                    MonochromeTabBar(
                        selectedTab = state.selectedTab,
                        unreadChats = state.totalUnread,
                        onSelect = { tab ->
                            LeverHaptics.light(view)
                            store.selectTab(tab)
                        },
                    )
                }
            }
        }

        val isViewingMasterChat = state.activeChatRoute?.let { route ->
            state.activeTopicRoute == null && MasterAgentIdentity.isMasterAgent(
                rows = state.feedRows,
                record = store.agentRecord(route.deviceId, route.agentId),
                deviceId = route.deviceId,
                agentId = route.agentId,
            )
        } == true

        if (state.isPaired && !isViewingMasterChat && (state.activeChatRoute != null || state.activeTopicRoute != null) && state.pendingScriptDecisions.isNotEmpty() && terminalTarget == null && openedNote == null) {
            ScriptDecisionsBanner(
                state = state,
                store = store,
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .navigationBarsPadding()
                    .padding(bottom = 88.dp),
            )
        }

        // Floating Monochrome Banner Toast (iOS top pill toast)
        AnimatedVisibility(
            visible = state.bannerMessage != null,
            enter = fadeIn() + slideInVertically { -it },
            exit = fadeOut() + slideOutVertically { -it },
            modifier = Modifier
                .align(Alignment.TopCenter)
                .statusBarsPadding()
                .padding(top = 10.dp),
        ) {
            state.bannerMessage?.let { msg ->
                Text(
                    text = msg,
                    color = colors.userBubbleInk,
                    fontSize = 13.sp,
                    fontWeight = FontWeight.Medium,
                    modifier = Modifier
                        .clip(RoundedCornerShape(20.dp))
                        .background(colors.userBubbleBg)
                        .padding(horizontal = 16.dp, vertical = 9.dp),
                )
            }
        }
    }

    if (showUnifiedPendingSheet) {
        UnifiedPendingSheet(
            store = store,
            state = state,
            snapshot = rootPendingSnapshot,
            initialFilter = unifiedPendingFilter,
            onDismiss = { showUnifiedPendingSheet = false },
        )
    }

    if (showGlobalSearch) {
        GlobalSearchSheet(
            store = store,
            spaceId = state.spaceId,
            onOpenNote = { devId, noteId ->
                showGlobalSearch = false
                openedNote = devId to noteId
            },
            onDismiss = { showGlobalSearch = false },
        )
    }

    workspaceModal?.let { modal ->
        WorkspaceSheet(
            device = modal.device,
            agentId = modal.agentId,
            initialRoots = modal.roots,
            initialPrimaryRootId = modal.primaryRootId,
            initialDestination = modal.destination,
            sessionId = modal.sessionId,
            store = store,
            onDismiss = { workspaceModal = null },
        )
    }

    profileModal?.let { (dev, agent) ->
        AgentProfileSheet(
            device = dev,
            agent = agent,
            store = store,
            onDuplicate = { targetDev, templateAgent ->
                profileModal = null
                duplicateAgentTemplate = targetDev.id to templateAgent
                showCreateAgent = true
            },
            onDismiss = { profileModal = null },
        )
    }

    if (showCreateAgent) {
        val adminDevices = state.hostDevices.filter {
            it.online && !it.draining && it.node?.supportsAgentManage == true
        }
        if (adminDevices.isNotEmpty()) {
            CreateAgentSheet(
                devices = adminDevices,
                initialDeviceId = duplicateAgentTemplate?.first ?: state.singleActiveFeedDeviceId,
                initialTemplate = duplicateAgentTemplate?.second,
                store = store,
                onDismiss = {
                    showCreateAgent = false
                    duplicateAgentTemplate = null
                },
            )
        } else {
            showCreateAgent = false
            duplicateAgentTemplate = null
        }
    }
}

@Composable
private fun MonochromeTabBar(
    selectedTab: MainTab,
    unreadChats: Int,
    onSelect: (MainTab) -> Unit,
) {
    val colors = LeverTheme.colors
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surface)
            .navigationBarsPadding(),
    ) {
        HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(58.dp)
                .padding(horizontal = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MainTab.entries.forEach { tab ->
                val selected = tab == selectedTab
                val icon = when (tab) {
                    MainTab.CHATS -> Icons.Outlined.ChatBubbleOutline
                    MainTab.WORKS -> Icons.Outlined.CheckBox
                    MainTab.AUTOMATIONS -> Icons.Outlined.Bolt
                    MainTab.SETTINGS -> if (selected) Icons.Filled.AccountCircle else Icons.Outlined.AccountCircle
                }
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxHeight()
                        .iosPressClickable { onSelect(tab) },
                ) {
                    Box {
                        Icon(
                            imageVector = icon,
                            contentDescription = tab.label,
                            tint = if (selected) colors.inkPrimary else colors.inkTertiary,
                            modifier = Modifier.size(22.dp),
                        )
                        if (tab == MainTab.CHATS && unreadChats > 0) {
                            Box(
                                contentAlignment = Alignment.Center,
                                modifier = Modifier
                                    .align(Alignment.TopEnd)
                                    .offset(x = 8.dp, y = (-4).dp)
                                    .defaultMinSize(minWidth = 15.dp, minHeight = 15.dp)
                                    .clip(CircleShape)
                                    .background(colors.unreadRed)
                                    .padding(horizontal = 4.dp),
                            ) {
                                Text(
                                    text = if (unreadChats > 99) "99" else "$unreadChats",
                                    color = Color.White,
                                    fontSize = 9.5.sp,
                                    fontWeight = FontWeight.Bold,
                                    style = TabularNumberStyle,
                                )
                            }
                        }
                    }
                    Spacer(Modifier.height(2.dp))
                    Text(
                        text = tab.label,
                        fontSize = 10.5.sp,
                        maxLines = 1,
                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                        color = if (selected) colors.inkPrimary else colors.inkTertiary,
                    )
                }
            }
        }
    }
}

@Composable
private fun CredentialStorageRecoveryView(
    errorMessage: String,
    retrying: Boolean,
    onRetry: () -> Unit,
    onReset: () -> Unit,
) {
    val colors = LeverTheme.colors
    var showResetConfirm by remember { mutableStateOf(false) }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(colors.canvas)
            .padding(horizontal = 28.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier.widthIn(max = 420.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(
                imageVector = Icons.Outlined.Lock,
                contentDescription = null,
                tint = colors.inkPrimary,
                modifier = Modifier.size(40.dp),
            )
            Text(
                text = L("无法读取系统安全凭证", "Unable to Access Secure Credentials"),
                color = colors.inkPrimary,
                fontSize = 19.sp,
                fontWeight = FontWeight.SemiBold,
                textAlign = TextAlign.Center,
            )
            Text(
                text = errorMessage,
                color = colors.inkSecondary,
                fontSize = 14.sp,
                textAlign = TextAlign.Center,
            )
            Text(
                text = L(
                    "为保护已配对的电脑与设备身份，Lever 不会在系统安全存储暂不可用时覆盖原有配对信息。请先解锁设备后重试。",
                    "To protect your paired computers and device identity, Lever will not overwrite existing credentials while secure storage is unavailable. Unlock your device and retry.",
                ),
                color = colors.inkTertiary,
                fontSize = 13.sp,
                textAlign = TextAlign.Center,
            )
            Spacer(Modifier.height(8.dp))
            Button(
                onClick = onRetry,
                enabled = !retrying,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(999.dp),
                colors = ButtonDefaults.buttonColors(
                    containerColor = colors.inkPrimary,
                    contentColor = colors.canvas,
                ),
            ) {
                if (retrying) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(16.dp),
                        strokeWidth = 2.dp,
                        color = colors.canvas,
                    )
                    Spacer(Modifier.width(8.dp))
                }
                Text(L("重试读取", "Retry"))
            }
            OutlinedButton(
                onClick = { showResetConfirm = true },
                enabled = !retrying,
                modifier = Modifier.fillMaxWidth(),
                shape = RoundedCornerShape(999.dp),
                colors = ButtonDefaults.outlinedButtonColors(
                    contentColor = colors.unreadRed,
                ),
            ) {
                Text(L("重置本地凭证并重新配对", "Reset Local Credentials"))
            }
        }
    }

    if (showResetConfirm) {
        AlertDialog(
            onDismissRequest = { showResetConfirm = false },
            title = { Text(L("重置本地凭证？", "Reset Local Credentials?")) },
            text = {
                Text(
                    L(
                        "仅当重试仍无法恢复时使用。将清除本机保存的配对记录与本地缓存，之后需要重新配对电脑或重新登录 Lever Cloud。",
                        "Use only if retrying cannot recover access. This clears local pairings and caches on this device, and you will need to pair or sign in again.",
                    ),
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        showResetConfirm = false
                        onReset()
                    },
                ) {
                    Text(L("确认重置", "Reset"), color = colors.unreadRed)
                }
            },
            dismissButton = {
                TextButton(onClick = { showResetConfirm = false }) {
                    Text(L("取消", "Cancel"))
                }
            },
        )
    }
}
