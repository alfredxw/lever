package app.lever.mobile.ui.chat

import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowForward
import androidx.compose.material.icons.outlined.ChatBubbleOutline
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.DesktopWindows
import androidx.compose.material.icons.outlined.DoneAll
import androidx.compose.material.icons.outlined.ErrorOutline
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.Layers
import androidx.compose.material.icons.outlined.Memory
import androidx.compose.material.icons.outlined.PauseCircleOutline
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Tune
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.MasterPadDetailStatus
import app.lever.mobile.model.MasterPadFilter
import app.lever.mobile.model.MasterPadItem
import app.lever.mobile.model.MasterPadItemKind
import app.lever.mobile.model.MasterPadItemStatus
import app.lever.mobile.model.MasterPadSummary
import app.lever.mobile.model.ReadMark
import app.lever.mobile.model.RequestAnswer
import app.lever.mobile.model.TopicRoute
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable

@Composable
fun MasterWorkingBars(modifier: Modifier = Modifier) {
    val colors = LeverTheme.colors
    val transition = rememberInfiniteTransition(label = "master-working-bars")
    val bar1 by transition.animateFloat(
        initialValue = 0.45f,
        targetValue = 0.9f,
        animationSpec = infiniteRepeatable(tween(550, easing = FastOutSlowInEasing), RepeatMode.Reverse),
        label = "b1",
    )
    val bar2 by transition.animateFloat(
        initialValue = 0.55f,
        targetValue = 1.0f,
        animationSpec = infiniteRepeatable(tween(550, delayMillis = 160, easing = FastOutSlowInEasing), RepeatMode.Reverse),
        label = "b2",
    )
    val bar3 by transition.animateFloat(
        initialValue = 0.45f,
        targetValue = 0.8f,
        animationSpec = infiniteRepeatable(tween(550, delayMillis = 320, easing = FastOutSlowInEasing), RepeatMode.Reverse),
        label = "b3",
    )
    Row(
        modifier = modifier.height(10.dp),
        horizontalArrangement = Arrangement.spacedBy(1.5.dp),
        verticalAlignment = Alignment.Bottom,
    ) {
        for (h in listOf(bar1, bar2, bar3)) {
            Box(
                modifier = Modifier
                    .width(2.dp)
                    .height((10f * h).dp)
                    .clip(RoundedCornerShape(1.dp))
                    .background(colors.runningEmerald),
            )
        }
    }
}

@Composable
fun MasterMiniAvatarLead(
    item: MasterPadItem,
    spaceId: String?,
    store: LeverStore,
    size: Dp = 17.dp,
    ringColor: Color = LeverTheme.colors.surface,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    Box(
        contentAlignment = Alignment.Center,
        modifier = modifier
            .size(size)
            .clip(CircleShape)
            .background(colors.surfaceInset)
            .border(1.5.dp, ringColor, CircleShape),
    ) {
        if (item.agentAvatarSpec != null || item.agentAvatar != null || (!item.isSubagent && item.remoteDeviceName == null)) {
            AgentAvatarView(
                name = item.actorName,
                avatar = item.agentAvatar,
                avatarSpec = item.agentAvatarSpec,
                spaceId = spaceId,
                deviceId = item.deviceId,
                imageLoader = store.imagePipeline.imageLoader,
                size = size - 2.dp,
            )
        } else {
            Icon(
                imageVector = if (item.remoteDeviceName != null) Icons.Outlined.DesktopWindows else Icons.Outlined.Memory,
                contentDescription = null,
                tint = colors.inkSecondary,
                modifier = Modifier.size(size * 0.56f),
            )
        }
    }
}

@Composable
fun MasterFeedRowTelemetry(
    summary: MasterPadSummary,
    spaceId: String?,
    store: LeverStore,
    draftPreview: String?,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    Row(
        modifier = modifier,
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        when {
            !draftPreview.isNullOrBlank() -> {
                Text(
                    text = L("[草稿]", "[Draft]"),
                    style = MaterialTheme.typography.bodySmall,
                    fontWeight = FontWeight.Medium,
                    color = colors.approvalAmber,
                )
                Text(
                    text = draftPreview,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            summary.activeTopics.isNotEmpty() && summary.activeDelegations.isNotEmpty() -> {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(3.dp),
                ) {
                    Icon(
                        Icons.Outlined.ChatBubbleOutline,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(12.dp),
                    )
                    Text(
                        text = "${summary.activeTopics.size}",
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        style = TabularNumberStyle,
                    )
                    Text(
                        text = L("话题", "topics"),
                        fontSize = 12.5.sp,
                        color = colors.inkSecondary,
                    )
                }
                Text("·", fontSize = 12.5.sp, color = colors.inkTertiary)
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    if (summary.avatarLeads.isNotEmpty()) {
                        Box(
                            modifier = Modifier.width(if (summary.avatarLeads.size > 1) 29.dp else 17.dp),
                            contentAlignment = Alignment.CenterStart,
                        ) {
                            summary.avatarLeads.forEachIndexed { idx, lead ->
                                MasterMiniAvatarLead(
                                    item = lead,
                                    spaceId = spaceId,
                                    store = store,
                                    size = 17.dp,
                                    modifier = Modifier.offset(x = (idx * 12).dp),
                                )
                            }
                        }
                    }
                    Text(
                        text = "${summary.activeDelegations.size}",
                        fontSize = 12.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        style = TabularNumberStyle,
                    )
                    Text(
                        text = L("子Agent", "subagents"),
                        fontSize = 12.5.sp,
                        color = colors.inkSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            summary.activeTopics.isNotEmpty() -> {
                Icon(
                    Icons.Outlined.ChatBubbleOutline,
                    contentDescription = null,
                    tint = colors.inkSecondary,
                    modifier = Modifier.size(12.dp),
                )
                Text(
                    text = L("${summary.activeTopics.size} 条话题进行中", "${summary.activeTopics.size} topics running"),
                    fontSize = 12.5.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    style = TabularNumberStyle,
                )
            }
            summary.activeDelegations.isNotEmpty() -> {
                if (summary.avatarLeads.isNotEmpty()) {
                    Box(
                        modifier = Modifier.width(if (summary.avatarLeads.size > 1) 29.dp else 17.dp),
                        contentAlignment = Alignment.CenterStart,
                    ) {
                        summary.avatarLeads.forEachIndexed { idx, lead ->
                            MasterMiniAvatarLead(
                                item = lead,
                                spaceId = spaceId,
                                store = store,
                                size = 17.dp,
                                modifier = Modifier.offset(x = (idx * 12).dp),
                            )
                        }
                    }
                }
                Text(
                    text = L("${summary.activeDelegations.size} 个子Agent 执行中", "${summary.activeDelegations.size} subagents running"),
                    fontSize = 12.5.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    style = TabularNumberStyle,
                )
            }
            summary.unreadDoneItems.isNotEmpty() -> {
                Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(colors.unreadRed))
                Text(
                    text = L("${summary.unreadDoneItems.size} 项结果刚完成待看", "${summary.unreadDoneItems.size} finished · unread"),
                    fontSize = 12.5.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    style = TabularNumberStyle,
                )
            }
            else -> {
                Text(
                    text = L("就绪 · 可直接对话或跨 Agent 委派", "Ready · Chat or delegate across Agents"),
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkTertiary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
fun MasterFeedRightPill(
    summary: MasterPadSummary,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val label = when {
        summary.hasWaiting -> L("${summary.waitingItems.size} 待批", "${summary.waitingItems.size} waiting")
        summary.hasLive -> L("在办 ${summary.liveCount}", "Live ${summary.liveCount}")
        else -> L("查看", "View")
    }
    Box(
        contentAlignment = Alignment.CenterEnd,
        modifier = Modifier
            .defaultMinSize(minWidth = 44.dp, minHeight = 32.dp)
            .iosPressClickable {
                LeverHaptics.light(view)
                onClick()
            },
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(3.dp),
            modifier = Modifier
                .clip(RoundedCornerShape(999.dp))
                .background(if (summary.hasWaiting) colors.approvalAmberSoft else colors.surfaceInset)
                .padding(horizontal = 8.dp, vertical = 3.dp),
        ) {
            if (summary.hasWaiting) {
                Box(modifier = Modifier.size(5.5.dp).clip(CircleShape).background(colors.approvalAmber))
            }
            Text(
                text = label,
                fontSize = 11.sp,
                fontWeight = FontWeight.SemiBold,
                color = if (summary.hasWaiting) colors.approvalAmber else if (summary.hasLive) colors.inkSecondary else colors.inkPrimary,
                style = TabularNumberStyle,
            )
            Icon(
                Icons.Outlined.ChevronRight,
                contentDescription = null,
                tint = if (summary.hasWaiting) colors.approvalAmber else colors.inkSecondary,
                modifier = Modifier.size(12.dp),
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MasterPadBottomSheet(
    summary: MasterPadSummary,
    masterName: String,
    masterAvatar: String?,
    masterAvatarSpec: app.lever.mobile.model.AvatarSpec?,
    spaceId: String?,
    store: LeverStore,
    showOpenMasterChatAction: Boolean,
    onOpenMasterChat: (() -> Unit)? = null,
    onOpenProfile: (() -> Unit)? = null,
    onOpenTopic: (TopicRoute) -> Unit,
    onOpenAgentChat: (deviceId: String, agentId: String, chatId: String, isPrivate: Boolean, topicId: String?) -> Unit,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false)
    var filter by remember { mutableStateOf(MasterPadFilter.ALL) }
    var showRecentDone by remember { mutableStateOf(false) }
    var busyIds by remember { mutableStateOf(setOf<String>()) }

    LaunchedEffect(summary.deviceId, summary.masterChatId) {
        val cid = summary.masterChatId
        if (!cid.isNullOrEmpty()) {
            store.refreshChatDelegations(summary.deviceId, cid, summary.masterIsPrivate)
        }
    }

    val effectiveFilter = if (summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0) filter else MasterPadFilter.ALL
    val filtered = remember(summary, effectiveFilter) { summary.filteredVisible(effectiveFilter) }
    val waitingItems = remember(filtered) { filtered.filter { it.status == MasterPadItemStatus.WAITING } }
    val runningItems = remember(filtered) { filtered.filter { it.status == MasterPadItemStatus.RUNNING } }
    val unreadDoneItems = remember(filtered) { filtered.filter { it.status == MasterPadItemStatus.DONE } }
    val markableUnreadDone = remember(unreadDoneItems) {
        unreadDoneItems.filter { it.unread && it.sessionId.isNotEmpty() && it.delegatedRun?.isRemote != true }
    }

    val countLabel = buildList {
        if (summary.liveCount > 0) add(L("${summary.liveCount} 运行", "${summary.liveCount} live"))
        if (summary.unreadDoneItems.isNotEmpty()) add(L("${summary.unreadDoneItems.size} 待看", "${summary.unreadDoneItems.size} unread"))
    }.joinToString(" · ")

    fun handleMarkAllDoneRead() {
        if (markableUnreadDone.isEmpty()) return
        LeverHaptics.light(view)
        val marksByDevice = LinkedHashMap<String, MutableList<ReadMark>>()
        val seen = HashSet<String>()
        for (item in markableUnreadDone) {
            val key = "${item.deviceId}:${item.sessionId}"
            if (!seen.add(key)) continue
            marksByDevice.getOrPut(item.deviceId) { mutableListOf() }
                .add(ReadMark(item.sessionId, maxOf(item.unreadSequence, 1L)))
        }
        for ((targetDeviceId, marks) in marksByDevice) {
            store.markSessionsRead(targetDeviceId, marks)
        }
        store.showBanner(L("已全部标为已读", "Marked all as read"))
    }

    fun handleOpenItem(item: MasterPadItem) {
        LeverHaptics.light(view)
        if (item.unread && item.sessionId.isNotEmpty() && item.delegatedRun?.isRemote != true) {
            store.markSessionsRead(item.deviceId, listOf(ReadMark(item.sessionId, maxOf(item.unreadSequence, 1L))))
        }
        onDismiss()
        if (item.kind == MasterPadItemKind.TOPIC) {
            onOpenTopic(
                TopicRoute(
                    deviceId = item.deviceId,
                    agentId = item.agentId,
                    chatId = item.chatId,
                    isPrivate = item.isPrivate,
                    topicId = item.sessionId,
                ),
            )
        } else if (item.chatId.isNotEmpty()) {
            val isTopic = item.delegatedRun?.topic == true && item.sessionId.isNotEmpty()
            val targetDev = item.delegatedRun?.deviceId?.takeIf { it.isNotBlank() } ?: item.deviceId
            onOpenAgentChat(
                targetDev,
                item.agentId,
                item.chatId,
                false,
                if (isTopic) item.sessionId else null,
            )
        }
    }

    fun handleDirectApprove(item: MasterPadItem) {
        val req = item.directApprovalRequest ?: return
        if (item.id in busyIds) return
        LeverHaptics.light(view)
        busyIds = busyIds + item.id
        val allowOpt = req.options?.firstOrNull { it.allow == true }
        val answer = allowOpt?.let { RequestAnswer(allow = true, optionId = it.id) }
            ?: req.allowOnce
            ?: RequestAnswer(allow = true)

        if (item.isRemoteApproval && !item.remoteRowId.isNullOrEmpty() && !summary.masterChatId.isNullOrEmpty()) {
            store.answerRemoteDelegationRequest(
                parentDeviceId = summary.deviceId,
                chatId = summary.masterChatId,
                isPrivate = summary.masterIsPrivate,
                remoteRowId = item.remoteRowId,
                requestId = req.id,
                answer = answer,
            ) { err ->
                busyIds = busyIds - item.id
                if (err != null) store.showBanner(err)
                else store.showBanner(L("已允许：${item.title}", "Allowed: ${item.title}"))
            }
        } else {
            val targetChatId = req.chatId?.takeIf { it.isNotEmpty() } ?: item.chatId
            store.answerRequest(
                deviceId = item.deviceId,
                chatId = targetChatId,
                isPrivate = item.isPrivate,
                request = req,
                answer = answer,
                allowRun = false,
            ) { err ->
                busyIds = busyIds - item.id
                if (err != null) {
                    store.showBanner(err)
                } else {
                    store.showBanner(L("已允许：${item.title}", "Allowed: ${item.title}"))
                    summary.masterChatId?.let { store.refreshChatDelegations(summary.deviceId, it, summary.masterIsPrivate) }
                }
            }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = colors.canvas,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding(),
        ) {
            // Header
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AgentAvatarView(
                    name = masterName,
                    avatar = masterAvatar,
                    avatarSpec = masterAvatarSpec,
                    spaceId = spaceId,
                    deviceId = summary.deviceId,
                    imageLoader = store.imagePipeline.imageLoader,
                    size = 26.dp,
                )
                Text(
                    text = L("$masterName 在办", "$masterName Live"),
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.Bold,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (countLabel.isNotEmpty()) {
                    Text(
                        text = countLabel,
                        fontSize = 11.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkSecondary,
                        style = TabularNumberStyle,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 8.dp, vertical = 3.dp),
                    )
                }
                Spacer(Modifier.weight(1f))
                if (onOpenProfile != null) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(30.dp)
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                onDismiss()
                                onOpenProfile()
                            },
                    ) {
                        Icon(Icons.Outlined.Tune, contentDescription = L("主助手配置", "Settings"), tint = colors.inkPrimary, modifier = Modifier.size(15.dp))
                    }
                }
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(30.dp)
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable { onDismiss() },
                ) {
                    Icon(Icons.Outlined.Close, contentDescription = L("关闭", "Close"), tint = colors.inkSecondary, modifier = Modifier.size(15.dp))
                }
            }

            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            if ((summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0) || showOpenMasterChatAction) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 16.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    if (summary.topicVisibleCount > 0 && summary.delegationVisibleCount > 0) {
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surfaceInset)
                                .padding(3.dp),
                            horizontalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            listOf(
                                MasterPadFilter.ALL to L("全部 ${summary.visibleCount}", "All ${summary.visibleCount}"),
                                MasterPadFilter.TOPIC to L("话题 ${summary.topicVisibleCount}", "Topics ${summary.topicVisibleCount}"),
                                MasterPadFilter.DELEGATION to L("子Agent ${summary.delegationVisibleCount}", "Subagents ${summary.delegationVisibleCount}"),
                            ).forEach { (opt, text) ->
                                val sel = effectiveFilter == opt
                                Text(
                                    text = text,
                                    fontSize = 12.sp,
                                    fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Medium,
                                    color = if (sel) colors.inkPrimary else colors.inkSecondary,
                                    style = TabularNumberStyle,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(if (sel) colors.surface else Color.Transparent)
                                        .iosPressClickable { filter = opt }
                                        .padding(horizontal = 10.dp, vertical = 4.dp),
                                )
                            }
                        }
                    } else {
                        Text(
                            text = L("主助手后台并发任务", "Master background tasks"),
                            fontSize = 12.sp,
                            color = colors.inkTertiary,
                        )
                    }

                    if (showOpenMasterChatAction && onOpenMasterChat != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable {
                                    onDismiss()
                                    onOpenMasterChat()
                                }
                                .padding(horizontal = 10.dp, vertical = 5.dp),
                        ) {
                            Text(
                                text = L("进主对话", "Open Chat"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                            )
                            Icon(Icons.AutoMirrored.Outlined.ArrowForward, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(12.dp))
                        }
                    }
                }
            }

            LazyColumn(
                modifier = Modifier.fillMaxWidth(),
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (filtered.isEmpty()) {
                    item(key = "empty") {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 32.dp),
                        ) {
                            Icon(Icons.Outlined.Layers, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(28.dp))
                            Spacer(Modifier.height(8.dp))
                            Text(
                                text = L("当前没有进行中的后台话题或子 Agent", "No active background topics or subagents"),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkSecondary,
                            )
                        }
                    }
                }

                if (waitingItems.isNotEmpty()) {
                    item(key = "sec-waiting") {
                        MasterPadSectionHeader(L("等你拍板", "Waiting for you"), waitingItems.size, isAttention = true)
                    }
                    items(waitingItems, key = { it.id }) { item ->
                        MasterPadItemCard(
                            item = item,
                            spaceId = spaceId,
                            store = store,
                            isBusy = item.id in busyIds,
                            dimmed = false,
                            onOpen = { handleOpenItem(item) },
                            onApprove = { handleDirectApprove(item) },
                        )
                    }
                }

                if (runningItems.isNotEmpty()) {
                    item(key = "sec-running") {
                        MasterPadSectionHeader(L("后台进行中", "Running in background"), runningItems.size, isAttention = false)
                    }
                    items(runningItems, key = { it.id }) { item ->
                        MasterPadItemCard(
                            item = item,
                            spaceId = spaceId,
                            store = store,
                            isBusy = item.id in busyIds,
                            dimmed = false,
                            onOpen = { handleOpenItem(item) },
                            onApprove = { handleDirectApprove(item) },
                        )
                    }
                }

                if (unreadDoneItems.isNotEmpty()) {
                    item(key = "sec-unread-done") {
                        MasterPadSectionHeader(
                            title = L("刚完成待看", "Completed · Unread"),
                            count = unreadDoneItems.size,
                            isAttention = false,
                            actionLabel = if (markableUnreadDone.isNotEmpty()) L("全部已读", "Mark all read") else null,
                            onAction = if (markableUnreadDone.isNotEmpty()) ({ handleMarkAllDoneRead() }) else null,
                        )
                    }
                    items(unreadDoneItems, key = { it.id }) { item ->
                        MasterPadItemCard(
                            item = item,
                            spaceId = spaceId,
                            store = store,
                            isBusy = false,
                            dimmed = false,
                            onOpen = { handleOpenItem(item) },
                            onApprove = {},
                        )
                    }
                }

                if (summary.recentReadDoneItems.isNotEmpty()) {
                    item(key = "sec-recent-toggle") {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .iosPressClickable { showRecentDone = !showRecentDone }
                                .padding(top = 4.dp, bottom = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween,
                        ) {
                            Text(
                                text = L("近期已完成 (${summary.recentReadDoneItems.size})", "Recently completed (${summary.recentReadDoneItems.size})"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkTertiary,
                                style = TabularNumberStyle,
                            )
                            Icon(
                                imageVector = if (showRecentDone) Icons.Outlined.ExpandMore else Icons.Outlined.ChevronRight,
                                contentDescription = null,
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(16.dp),
                            )
                        }
                    }
                    if (showRecentDone) {
                        items(summary.recentReadDoneItems, key = { "recent-${it.id}" }) { item ->
                            MasterPadItemCard(
                                item = item,
                                spaceId = spaceId,
                                store = store,
                                isBusy = false,
                                dimmed = true,
                                onOpen = { handleOpenItem(item) },
                                onApprove = {},
                            )
                        }
                    }
                }

                item(key = "bottom-pad") { Spacer(Modifier.height(16.dp)) }
            }
        }
    }
}

@Composable
private fun MasterPadSectionHeader(
    title: String,
    count: Int,
    isAttention: Boolean,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val tint = if (isAttention) colors.approvalAmber else colors.inkTertiary
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 4.dp, start = 2.dp, end = 2.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Text(text = title, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = tint)
            if (actionLabel != null && onAction != null) {
                Text(text = "$count", fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = tint, style = TabularNumberStyle)
            }
        }
        if (actionLabel != null && onAction != null) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(3.5.dp),
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfaceInset)
                    .iosPressClickable { onAction() }
                    .padding(horizontal = 8.dp, vertical = 4.dp),
            ) {
                Icon(
                    imageVector = Icons.Outlined.DoneAll,
                    contentDescription = null,
                    tint = colors.inkSecondary,
                    modifier = Modifier.size(12.dp),
                )
                Text(
                    text = actionLabel,
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkSecondary,
                )
            }
        } else {
            Text(text = "$count", fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = tint, style = TabularNumberStyle)
        }
    }
}

@Composable
private fun MasterPadItemCard(
    item: MasterPadItem,
    spaceId: String?,
    store: LeverStore,
    isBusy: Boolean,
    dimmed: Boolean,
    onOpen: () -> Unit,
    onApprove: () -> Unit,
) {
    val colors = LeverTheme.colors
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .alpha(if (dimmed) 0.68f else 1f)
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(
                width = if (item.isWaiting) 0.85.dp else 0.5.dp,
                color = if (item.isWaiting) colors.approvalAmber.copy(alpha = 0.35f) else colors.hairline,
                shape = RoundedCornerShape(14.dp),
            )
            .iosPressClickable { onOpen() }
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            contentAlignment = Alignment.Center,
            modifier = Modifier
                .size(30.dp)
                .clip(CircleShape)
                .background(colors.surfaceInset),
        ) {
            when {
                item.kind == MasterPadItemKind.TOPIC -> Icon(
                    Icons.Outlined.ChatBubbleOutline,
                    contentDescription = null,
                    tint = colors.inkSecondary,
                    modifier = Modifier.size(15.dp),
                )
                item.agentAvatarSpec != null || item.agentAvatar != null || (!item.isSubagent && item.remoteDeviceName == null) -> AgentAvatarView(
                    name = item.actorName,
                    avatar = item.agentAvatar,
                    avatarSpec = item.agentAvatarSpec,
                    spaceId = spaceId,
                    deviceId = item.deviceId,
                    imageLoader = store.imagePipeline.imageLoader,
                    size = 30.dp,
                )
                item.remoteDeviceName != null -> Icon(
                    Icons.Outlined.DesktopWindows,
                    contentDescription = null,
                    tint = colors.inkSecondary,
                    modifier = Modifier.size(15.dp),
                )
                else -> Icon(
                    Icons.Outlined.Memory,
                    contentDescription = null,
                    tint = colors.inkSecondary,
                    modifier = Modifier.size(15.dp),
                )
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            Text(
                text = item.title,
                fontSize = 13.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val meta = buildList {
                add(item.actorName)
                item.remoteDeviceName?.takeIf { it.isNotBlank() }?.let { add(it) }
                if (item.timeText.isNotEmpty()) add(item.timeText)
            }.joinToString(" · ")
            Text(
                text = meta,
                fontSize = 11.5.sp,
                color = colors.inkSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                style = TabularNumberStyle,
            )
            if (item.summary.isNotBlank() && item.summary != item.title) {
                Text(
                    text = item.summary,
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (item.canDirectApprove) {
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .height(28.dp)
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.userBubbleBg)
                    .iosPressClickable { if (!isBusy) onApprove() }
                    .padding(horizontal = 12.dp),
            ) {
                if (isBusy) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(13.dp),
                        strokeWidth = 1.6.dp,
                        color = colors.userBubbleInk,
                    )
                } else {
                    Text(
                        text = L("允许", "Allow"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.userBubbleInk,
                    )
                }
            }
        } else {
            when (item.detailStatus) {
                MasterPadDetailStatus.APPROVAL, MasterPadDetailStatus.WAITING_REPLY -> Icon(
                    Icons.Outlined.PauseCircleOutline,
                    contentDescription = null,
                    tint = colors.approvalAmber,
                    modifier = Modifier.size(16.dp),
                )
                MasterPadDetailStatus.NEEDS_CHECK -> Icon(
                    Icons.Outlined.ErrorOutline,
                    contentDescription = null,
                    tint = colors.approvalAmber,
                    modifier = Modifier.size(16.dp),
                )
                MasterPadDetailStatus.RUNNING -> MasterWorkingBars()
                MasterPadDetailStatus.QUEUED, MasterPadDetailStatus.PAUSED -> Icon(
                    Icons.Outlined.Schedule,
                    contentDescription = null,
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(15.dp),
                )
                MasterPadDetailStatus.DONE -> if (item.unread) {
                    Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(colors.unreadRed))
                } else {
                    Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.runningEmerald, modifier = Modifier.size(15.dp))
                }
            }
        }
    }
}
