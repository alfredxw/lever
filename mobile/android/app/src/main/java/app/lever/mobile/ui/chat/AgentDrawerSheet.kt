package app.lever.mobile.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Bookmark
import androidx.compose.material.icons.filled.PushPin
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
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
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.iosPressClickable

private enum class DrawerTopicFilter {
    ALL,
    ACTIVE,
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AgentDrawerSheet(
    device: DeviceInfo?,
    agentId: String,
    agentName: String,
    currentChatId: String?,
    currentTopicId: String?,
    isCurrentTopicPinned: Boolean = false,
    currentTopicEvidenceCount: Int = 0,
    onToggleCurrentTopicPin: (() -> Unit)? = null,
    onPinCurrentTopicEvidence: (() -> Unit)? = null,
    drawer: AgentDrawerData,
    store: LeverStore,
    onDismiss: () -> Unit,
    onSelectMainChat: () -> Unit,
    onSelectLegacyChat: (String, Boolean) -> Unit,
    onStartNewTopic: () -> Unit,
    onSelectTopic: (AgentDrawerTopicItem) -> Unit,
    onOpenAgentProfile: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val uiState by store.state.collectAsState()
    var showCleared by remember { mutableStateOf(false) }
    var topicFilter by remember { mutableStateOf(DrawerTopicFilter.ALL) }
    var showLegacyChats by remember { mutableStateOf(false) }
    var showSortMenu by remember { mutableStateOf(false) }

    val canonicalMain = drawer.canonicalMainChat
    val isViewingMainChat = currentTopicId == null && (
        canonicalMain == null ||
            canonicalMain.id.isEmpty() ||
            currentChatId.isNullOrEmpty() ||
            currentChatId == canonicalMain.id
        )

    val runningOrPendingCount = remember(drawer.activeTopics) {
        drawer.activeTopics.count {
            it.status == "running" || it.status == "approval" || it.status == "unknown" || it.status == "queued"
        }
    }
    val visibleActiveTopics = remember(drawer.activeTopics, topicFilter) {
        when (topicFilter) {
            DrawerTopicFilter.ALL -> drawer.activeTopics
            DrawerTopicFilter.ACTIVE -> drawer.activeTopics.filter {
                it.status == "running" || it.status == "approval" || it.status == "unknown" || it.status == "queued"
            }
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.86f)
                .padding(horizontal = 16.dp),
        ) {
            // Header
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(agentName, style = MaterialTheme.typography.titleMedium, color = colors.inkPrimary)
                    device?.let {
                        Text(
                            text = "${it.name} · ${if (it.online) L("在线", "Online") else L("离线", "Offline")}",
                            style = MaterialTheme.typography.bodySmall,
                            color = colors.inkTertiary,
                        )
                    }
                }
                IconButton(onClick = {
                    LeverHaptics.light(view)
                    onDismiss()
                    onOpenAgentProfile()
                }) {
                    Icon(Icons.Outlined.Tune, contentDescription = L("Agent 配置", "Agent Settings"), tint = colors.inkPrimary)
                }
            }

            Spacer(Modifier.height(8.dp))

            if (onToggleCurrentTopicPin != null || onPinCurrentTopicEvidence != null) {
                Text(
                    text = L("当前话题", "Current Topic"),
                    style = MaterialTheme.typography.labelMedium,
                    color = colors.inkTertiary,
                    modifier = Modifier.padding(bottom = 6.dp),
                )
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    if (onToggleCurrentTopicPin != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
                            modifier = Modifier
                                .weight(1f)
                                .height(38.dp)
                                .clip(RoundedCornerShape(11.dp))
                                .background(if (isCurrentTopicPinned) colors.surfacePill else colors.surface)
                                .border(
                                    0.5.dp,
                                    if (isCurrentTopicPinned) colors.hairlineStrong else colors.hairline,
                                    RoundedCornerShape(11.dp),
                                )
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    onToggleCurrentTopicPin()
                                }
                                .padding(horizontal = 10.dp),
                        ) {
                            Icon(
                                imageVector = if (isCurrentTopicPinned) Icons.Filled.PushPin else Icons.Outlined.PushPin,
                                contentDescription = if (isCurrentTopicPinned) L("取消置顶话题", "Unpin Topic") else L("置顶话题", "Pin Topic"),
                                tint = if (isCurrentTopicPinned) colors.inkPrimary else colors.inkSecondary,
                                modifier = Modifier.size(15.dp),
                            )
                            Text(
                                text = if (isCurrentTopicPinned) L("已置顶", "Pinned") else L("置顶话题", "Pin Topic"),
                                fontSize = 13.sp,
                                fontWeight = if (isCurrentTopicPinned) FontWeight.SemiBold else FontWeight.Medium,
                                color = colors.inkPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }

                    if (onPinCurrentTopicEvidence != null) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
                            modifier = Modifier
                                .weight(1f)
                                .height(38.dp)
                                .clip(RoundedCornerShape(11.dp))
                                .background(colors.surface)
                                .border(0.5.dp, colors.hairline, RoundedCornerShape(11.dp))
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    onPinCurrentTopicEvidence()
                                }
                                .padding(horizontal = 10.dp),
                        ) {
                            Icon(
                                imageVector = if (currentTopicEvidenceCount > 0) Icons.Filled.Bookmark else Icons.Outlined.BookmarkBorder,
                                contentDescription = L("钉选状态或链接", "Pin status or link"),
                                tint = if (currentTopicEvidenceCount > 0) colors.inkPrimary else colors.inkSecondary,
                                modifier = Modifier.size(15.dp),
                            )
                            Text(
                                text = L("钉选状态", "Pin Status"),
                                fontSize = 13.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            if (currentTopicEvidenceCount > 0) {
                                Text(
                                    text = "$currentTopicEvidenceCount",
                                    fontSize = 11.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(colors.surfaceInset)
                                        .padding(horizontal = 6.dp, vertical = 1.dp),
                                )
                            }
                        }
                    }
                }
                Spacer(Modifier.height(10.dp))
            }

            // Pinned Canonical Main Chat Card (One Chat anchor — always visible, never cleared)
            val mainDotColor = when {
                (canonicalMain?.mainPendingCount ?: 0) > 0 -> colors.approvalAmber
                canonicalMain?.mainIsRunning == true -> colors.runningEmerald
                canonicalMain?.hasMainUnread == true -> colors.unreadRed
                else -> colors.inkTertiary
            }
            val mainSubtitle = when {
                !canonicalMain?.draftPreview.isNullOrBlank() ->
                    L("[草稿] ${canonicalMain?.draftPreview}", "[Draft] ${canonicalMain?.draftPreview}")
                !canonicalMain?.preview.isNullOrBlank() -> canonicalMain?.preview.orEmpty()
                else -> L("与 $agentName 的唯一主对话", "Primary conversation with $agentName")
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(if (isViewingMainChat) colors.surfacePill else colors.surface)
                    .border(
                        if (isViewingMainChat) 0.75.dp else 0.5.dp,
                        if (isViewingMainChat) colors.hairlineStrong else colors.hairline,
                        RoundedCornerShape(14.dp),
                    )
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        onDismiss()
                        onSelectMainChat()
                    }
                    .padding(horizontal = 12.dp, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(30.dp)
                        .clip(CircleShape)
                        .background(if (isViewingMainChat) colors.surface else colors.surfaceInset),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.ChatBubbleOutline,
                        contentDescription = null,
                        tint = colors.inkPrimary,
                        modifier = Modifier.size(16.dp),
                    )
                    if (canonicalMain != null && (canonicalMain.mainPendingCount > 0 || canonicalMain.mainIsRunning || canonicalMain.hasMainUnread)) {
                        Box(
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .size(7.dp)
                                .clip(CircleShape)
                                .background(mainDotColor),
                        )
                    }
                }
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Text(
                            text = L("主对话", "Main Chat"),
                            style = MaterialTheme.typography.titleSmall,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                        )
                        if (canonicalMain?.mainPendingCount ?: 0 > 0) {
                            Text(
                                text = L("待审批", "Approval"),
                                fontSize = 10.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.approvalAmber,
                            )
                        } else if (canonicalMain?.mainIsRunning == true) {
                            Text(
                                text = L("运行中", "Running"),
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.runningEmerald,
                            )
                        }
                    }
                    Text(
                        text = mainSubtitle,
                        style = MaterialTheme.typography.bodySmall,
                        color = colors.inkSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
                if (!canonicalMain?.timeText.isNullOrEmpty()) {
                    Text(
                        text = canonicalMain?.timeText.orEmpty(),
                        fontSize = 11.sp,
                        color = colors.inkTertiary,
                    )
                }
                if (isViewingMainChat) {
                    Icon(
                        imageVector = Icons.Outlined.Check,
                        contentDescription = null,
                        tint = colors.inkPrimary,
                        modifier = Modifier.size(16.dp),
                    )
                }
            }

            Spacer(Modifier.height(12.dp))

            // Topics section header: Segmented Active / Cleared (Topics only) + Sort Menu
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .clip(RoundedCornerShape(11.dp))
                        .background(colors.surfaceInset)
                        .padding(3.dp),
                ) {
                    listOf(
                        false to L("话题 (${drawer.activeTopics.size})", "Topics (${drawer.activeTopics.size})"),
                        true to L("已清理 (${drawer.clearedTopics.size})", "Cleared (${drawer.clearedTopics.size})"),
                    ).forEach { (isClearedTab, label) ->
                        val selected = showCleared == isClearedTab
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (selected) colors.segmentedThumb else Color.Transparent)
                                .iosPressClickable { showCleared = isClearedTab }
                                .padding(vertical = 6.dp),
                        ) {
                            Text(
                                text = label,
                                fontSize = 12.5.sp,
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (selected) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                }

                Box {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(34.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                showSortMenu = true
                            },
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.SwapVert,
                            contentDescription = L("话题排序", "Sort Topics"),
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(17.dp),
                        )
                    }
                    DropdownMenu(
                        expanded = showSortMenu,
                        containerColor = colors.surface,
                        onDismissRequest = { showSortMenu = false },
                    ) {
                        TopicSortPreference.entries.forEach { pref ->
                            val selected = uiState.topicSortPreference == pref
                            DropdownMenuItem(
                                text = {
                                    Text(
                                        text = pref.label,
                                        color = colors.inkPrimary,
                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                                    )
                                },
                                trailingIcon = {
                                    if (selected) {
                                        Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(16.dp))
                                    }
                                },
                                onClick = {
                                    showSortMenu = false
                                    store.setTopicSortPreference(pref)
                                },
                            )
                        }
                    }
                }
            }

            // On-demand status filter chips when active topics include running/approval items
            if (!showCleared && runningOrPendingCount > 0) {
                Spacer(Modifier.height(8.dp))
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    listOf(
                        DrawerTopicFilter.ALL to L("全部 (${drawer.activeTopics.size})", "All (${drawer.activeTopics.size})"),
                        DrawerTopicFilter.ACTIVE to L("运行/待处理 ($runningOrPendingCount)", "Active ($runningOrPendingCount)"),
                    ).forEach { (filter, label) ->
                        val selected = topicFilter == filter
                        Text(
                            text = label,
                            fontSize = 11.5.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                            color = if (selected) colors.userBubbleInk else colors.inkSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .background(if (selected) colors.userBubbleBg else colors.surfaceInset)
                                .iosPressClickable { topicFilter = filter }
                                .padding(horizontal = 10.dp, vertical = 4.dp),
                        )
                    }
                }
            }

            Spacer(Modifier.height(10.dp))

            LazyColumn(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(8.dp),
                contentPadding = PaddingValues(bottom = 12.dp),
            ) {
                val topics = if (showCleared) drawer.clearedTopics else visibleActiveTopics
                if (topics.isEmpty()) {
                    item(key = "topics-empty") {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 28.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = when {
                                    showCleared -> L("暂无已清理的话题", "No cleared topics")
                                    topicFilter == DrawerTopicFilter.ACTIVE -> L("当前没有运行中或待处理的话题", "No active topics right now")
                                    else -> L("暂无话题，点下方「新话题」发起并行任务", "No topics yet — tap New Topic below to start one")
                                },
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                        }
                    }
                } else {
                    items(topics, key = { "t:${it.id}" }) { topic ->
                        val active = topic.id == currentTopicId
                        val dot = when (topic.status) {
                            "approval", "unknown" -> colors.approvalAmber
                            "running" -> colors.runningEmerald
                            "queued" -> colors.inkSecondary
                            "unread" -> colors.unreadRed
                            else -> colors.inkTertiary
                        }
                        val previewText = when {
                            !topic.draftPreview.isNullOrBlank() ->
                                L("[草稿] ${topic.draftPreview}", "[Draft] ${topic.draftPreview}")
                            else -> topic.preview
                        }
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(if (active) colors.surfacePill else colors.surface)
                                .border(0.5.dp, if (active) colors.hairlineStrong else colors.hairline, RoundedCornerShape(12.dp))
                                .iosPressClickable {
                                    onDismiss()
                                    onSelectTopic(topic)
                                }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(dot))
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                                ) {
                                    Text(
                                        text = topic.title,
                                        style = MaterialTheme.typography.titleSmall,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f, fill = false),
                                    )
                                    if (!topic.sourceBadge.isNullOrBlank()) {
                                        Text(
                                            text = topic.sourceBadge,
                                            fontSize = 10.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(4.dp))
                                                .background(colors.surfaceInset)
                                                .padding(horizontal = 5.dp, vertical = 1.dp),
                                        )
                                    }
                                }
                                if (previewText.isNotBlank()) {
                                    Text(
                                        text = previewText,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkSecondary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            if (topic.timeText.isNotEmpty()) {
                                Text(topic.timeText, fontSize = 11.sp, color = colors.inkTertiary)
                            }
                            if (device != null) {
                                IconButton(
                                    onClick = {
                                        LeverHaptics.light(view)
                                        if (showCleared) {
                                            store.restoreClearedSession(device.id, topic.id, topic.unreadSequence)
                                        } else {
                                            store.togglePinTopic(device.id, topic.id, topic.isPinned, topic.pinnedAt)
                                        }
                                    },
                                    modifier = Modifier.size(30.dp),
                                ) {
                                    Icon(
                                        imageVector = if (showCleared) Icons.Outlined.Restore else if (topic.isPinned) Icons.Filled.PushPin else Icons.Outlined.PushPin,
                                        contentDescription = null,
                                        tint = if (topic.isPinned) colors.inkPrimary else colors.inkTertiary,
                                        modifier = Modifier.size(16.dp),
                                    )
                                }
                            }
                        }
                    }
                }

                // On-demand collapsed Legacy Chats section (only shown when extra non-canonical chats exist)
                if (drawer.legacyChats.isNotEmpty()) {
                    item(key = "legacy-chats-header") {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(top = 6.dp)
                                .clip(RoundedCornerShape(8.dp))
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    showLegacyChats = !showLegacyChats
                                }
                                .padding(vertical = 6.dp, horizontal = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Icon(
                                imageVector = if (showLegacyChats) Icons.Outlined.ExpandMore else Icons.Outlined.ChevronRight,
                                contentDescription = null,
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(16.dp),
                            )
                            Text(
                                text = L("其他历史对话 (${drawer.legacyChats.size})", "Other Past Chats (${drawer.legacyChats.size})"),
                                style = MaterialTheme.typography.labelMedium,
                                color = colors.inkTertiary,
                            )
                        }
                    }
                    if (showLegacyChats) {
                        items(drawer.legacyChats, key = { "legacy:${it.id}" }) { chat ->
                            val active = chat.id == currentChatId && currentTopicId == null
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(if (active) colors.surfacePill else colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                                    .iosPressClickable {
                                        onDismiss()
                                        onSelectLegacyChat(chat.id, chat.isPrivate)
                                    }
                                    .padding(horizontal = 12.dp, vertical = 10.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                                    ) {
                                        Text(
                                            text = chat.title,
                                            style = MaterialTheme.typography.titleSmall,
                                            color = colors.inkPrimary,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                            modifier = Modifier.weight(1f, fill = false),
                                        )
                                        if (!chat.sourceBadge.isNullOrBlank()) {
                                            Text(
                                                text = chat.sourceBadge,
                                                fontSize = 10.sp,
                                                color = colors.inkSecondary,
                                                modifier = Modifier
                                                    .clip(RoundedCornerShape(4.dp))
                                                    .background(colors.surfaceInset)
                                                    .padding(horizontal = 5.dp, vertical = 1.dp),
                                            )
                                        }
                                    }
                                    Text(
                                        text = chat.preview.ifBlank {
                                            L(
                                                "${chat.topicCount} 个话题",
                                                if (chat.topicCount == 1) "1 topic" else "${chat.topicCount} topics",
                                            )
                                        },
                                        style = MaterialTheme.typography.bodySmall,
                                        color = colors.inkSecondary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                if (chat.timeText.isNotEmpty()) {
                                    Text(chat.timeText, fontSize = 11.sp, color = colors.inkTertiary)
                                }
                            }
                        }
                    }
                }
            }

            // Bottom Action Bar: Clear Read (when available) + New Topic
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .navigationBarsPadding()
                    .padding(vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (drawer.clearableMarks.isNotEmpty() && device != null) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
                        modifier = Modifier
                            .weight(1f)
                            .height(40.dp)
                            .clip(RoundedCornerShape(12.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                store.clearSessions(device.id, drawer.clearableMarks, drawer.clearableReadMarks)
                            }
                            .padding(horizontal = 10.dp),
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.CleaningServices,
                            contentDescription = null,
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(15.dp),
                        )
                        Text(
                            text = L("一键清理 (${drawer.clearableMarks.size})", "Clear (${drawer.clearableMarks.size})"),
                            fontSize = 13.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally),
                    modifier = Modifier
                        .weight(1f)
                        .height(40.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.userBubbleBg)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onDismiss()
                            onStartNewTopic()
                        }
                        .padding(horizontal = 12.dp),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.Add,
                        contentDescription = null,
                        tint = colors.userBubbleInk,
                        modifier = Modifier.size(16.dp),
                    )
                    Text(
                        text = L("新话题", "New Topic"),
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.userBubbleInk,
                        maxLines = 1,
                    )
                }
            }
        }
    }
}
