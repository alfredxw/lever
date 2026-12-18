package app.lever.mobile.ui.feed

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
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowRight
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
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
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.PendingAttentionRequestItem
import app.lever.mobile.store.PendingScriptDecisionItem
import app.lever.mobile.theme.AgentAvatarView
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import app.lever.mobile.ui.chat.InteractiveRequestCard
import kotlinx.coroutines.launch

@Composable
fun FeedAttentionBanner(
    requestCount: Int,
    scriptCount: Int,
    leadTitle: String,
    onOpen: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val totalCount = requestCount + scriptCount
    if (totalCount <= 0) return

    val summary = remember(requestCount, scriptCount, leadTitle) {
        buildList {
            if (requestCount > 0) add(L("$requestCount 项审批/提问", "$requestCount approvals/questions"))
            if (scriptCount > 0) add(L("$scriptCount 项脚本确认", "$scriptCount script decisions"))
            if (leadTitle.isNotBlank()) add(leadTitle)
        }.joinToString(" · ")
    }

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 4.dp)
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surface)
            .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(12.dp))
            .iosPressClickable {
                LeverHaptics.light(view)
                onOpen()
            }
            .padding(horizontal = 13.dp, vertical = 10.dp),
    ) {
        Box(
            modifier = Modifier
                .size(8.dp)
                .clip(CircleShape)
                .background(colors.approvalAmber),
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(
                text = L("$totalCount 项待处理", "$totalCount Needs Attention"),
                fontSize = 14.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
                style = TabularNumberStyle,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (summary.isNotEmpty()) {
                Text(
                    text = summary,
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(
                text = L("去处理", "Review"),
                fontSize = 12.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
            )
            Icon(
                Icons.AutoMirrored.Outlined.KeyboardArrowRight,
                contentDescription = null,
                tint = colors.inkTertiary,
                modifier = Modifier.size(16.dp),
            )
        }
    }
}

private enum class AttentionSheetTab { PENDING, RESOLVED }

private sealed interface UnifiedAttentionEntry {
    val id: String
    val shortLabel: String
    val kindLabel: String
    val createdTimestamp: Double

    data class Request(val item: PendingAttentionRequestItem) : UnifiedAttentionEntry {
        override val id: String get() = "req:${item.id}"
        override val shortLabel: String get() = item.agentName
        override val kindLabel: String get() = if (item.isQuestion) L("提问", "Question") else L("审批", "Approval")
        override val createdTimestamp: Double get() = item.createdTimestamp
    }

    data class Script(val item: PendingScriptDecisionItem) : UnifiedAttentionEntry {
        override val id: String get() = "scr:${item.id}"
        override val shortLabel: String get() = item.decision.source?.takeIf { it.isNotBlank() } ?: L("脚本", "CLI")
        override val kindLabel: String get() = L("脚本", "Script")
        override val createdTimestamp: Double get() = LeverDate.timestamp(item.decision.createdAt)
    }
}

private data class ResolvedAttentionReceipt(
    val id: String,
    val title: String,
    val subtitle: String,
    val summary: String,
    val deviceId: String,
    val agentId: String?,
    val chatId: String?,
    val sessionId: String?,
    val isPrivate: Boolean,
    val isTopicSession: Boolean,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AttentionInboxSheet(
    store: LeverStore,
    state: LeverUiState,
    includedDeviceIds: Set<String>? = null,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)

    var tab by remember { mutableStateOf(AttentionSheetTab.PENDING) }
    var selectedEntryId by remember { mutableStateOf<String?>(null) }
    var armedDangerOptionKey by remember { mutableStateOf<String?>(null) }
    val submissions = remember { mutableStateMapOf<String, String>() }
    LaunchedEffect(Unit) { store.refreshAll(silent = true) }
    val resolvedItems = remember { mutableStateListOf<ResolvedAttentionReceipt>() }

    val entries = remember(state.pendingAttentionRequests, state.pendingScriptDecisions, includedDeviceIds) {
        val reqs = state.pendingAttentionRequests
            .filter { includedDeviceIds == null || it.deviceId in includedDeviceIds }
            .map { UnifiedAttentionEntry.Request(it) }
        val scripts = state.pendingScriptDecisions
            .filter { includedDeviceIds == null || it.deviceId in includedDeviceIds }
            .map { UnifiedAttentionEntry.Script(it) }
        (reqs + scripts).sortedWith(
            compareBy<UnifiedAttentionEntry>(
                { if (it.createdTimestamp == 0.0) Double.MAX_VALUE else it.createdTimestamp },
                { it.id },
            ),
        )
    }

    LaunchedEffect(entries.map { it.id }) {
        val ids = entries.map { it.id }
        if (selectedEntryId == null || selectedEntryId !in ids) {
            selectedEntryId = ids.firstOrNull()
        }
        armedDangerOptionKey = null
    }

    val activeIndex = remember(entries, selectedEntryId) {
        if (entries.isEmpty()) 0
        else entries.indexOfFirst { it.id == selectedEntryId }.takeIf { it >= 0 } ?: 0
    }
    val activeEntry = entries.getOrNull(activeIndex)
    val showDeviceBadge = state.hostDevices.size > 1

    fun recordResolved(receipt: ResolvedAttentionReceipt) {
        resolvedItems.removeAll { it.id == receipt.id }
        resolvedItems.add(0, receipt)
    }

    fun openOrigin(deviceId: String, agentId: String, chatId: String, isPrivate: Boolean, sessionId: String?, isTopic: Boolean) {
        LeverHaptics.light(view)
        onDismiss()
        store.openChat(
            ChatRoute(
                deviceId = deviceId,
                agentId = agentId,
                chatId = chatId,
                isPrivate = isPrivate,
                initialTopicId = if (isTopic && !sessionId.isNullOrEmpty()) sessionId else null,
            ),
        )
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = sheetState,
        containerColor = colors.canvas,
        dragHandle = { BottomSheetDefaults.DragHandle(color = colors.hairlineStrong) },
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.88f)
                .navigationBarsPadding(),
        ) {
            // Sheet Header
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = L("待处理", "Needs Attention"),
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                )
                Text(
                    text = L("完成", "Done"),
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onDismiss()
                        }
                        .padding(horizontal = 8.dp, vertical = 4.dp),
                )
            }

            // Segmented Tab Toggle (Pending / Resolved)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 8.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(colors.surfaceInset)
                    .padding(3.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                listOf(
                    AttentionSheetTab.PENDING to L("待处理 ${entries.size}", "Pending ${entries.size}"),
                    AttentionSheetTab.RESOLVED to L("已处理 ${resolvedItems.size}", "Resolved ${resolvedItems.size}"),
                ).forEach { (itemTab, label) ->
                    val selected = tab == itemTab
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .clip(RoundedCornerShape(8.dp))
                            .background(if (selected) colors.surface else Color.Transparent)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                tab = itemTab
                            }
                            .padding(vertical = 7.dp),
                    ) {
                        Text(
                            text = label,
                            fontSize = 13.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            color = if (selected) colors.inkPrimary else colors.inkSecondary,
                            style = TabularNumberStyle,
                        )
                    }
                }
            }

            HorizontalDivider(color = colors.hairline)

            if (tab == AttentionSheetTab.PENDING) {
                if (activeEntry == null) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f),
                        contentAlignment = Alignment.Center,
                    ) {
                        Column(
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                            modifier = Modifier.padding(28.dp),
                        ) {
                            Icon(
                                Icons.Outlined.CheckCircle,
                                contentDescription = null,
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(36.dp),
                            )
                            Text(
                                text = L("待处理已清空", "All caught up"),
                                style = MaterialTheme.typography.titleSmall,
                                color = colors.inkPrimary,
                            )
                            Text(
                                text = L("当前没有等待审批、提问或脚本确认的事项", "No pending approvals, questions, or script decisions"),
                                style = MaterialTheme.typography.bodySmall,
                                color = colors.inkTertiary,
                            )
                            if (resolvedItems.isNotEmpty()) {
                                Spacer(Modifier.height(4.dp))
                                Text(
                                    text = L("查看已处理 (${resolvedItems.size})", "View Resolved (${resolvedItems.size})"),
                                    fontSize = 13.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = colors.inkPrimary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(colors.surfaceInset)
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            tab = AttentionSheetTab.RESOLVED
                                        }
                                        .padding(horizontal = 14.dp, vertical = 7.dp),
                                )
                            }
                        }
                    }
                } else {
                    if (entries.size > 1) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            modifier = Modifier
                                .fillMaxWidth()
                                .horizontalScroll(rememberScrollState())
                                .padding(horizontal = 16.dp, vertical = 10.dp),
                        ) {
                            Text(
                                text = "${activeIndex + 1}/${entries.size}",
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkTertiary,
                                style = TabularNumberStyle,
                            )
                            entries.forEach { entry ->
                                val selected = entry.id == activeEntry.id
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(999.dp))
                                        .background(if (selected) colors.userBubbleBg else colors.surface)
                                        .border(
                                            width = if (selected) 0.dp else 0.75.dp,
                                            color = if (selected) Color.Transparent else colors.hairlineStrong,
                                            shape = RoundedCornerShape(999.dp),
                                        )
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            selectedEntryId = entry.id
                                            armedDangerOptionKey = null
                                        }
                                        .padding(horizontal = 10.dp, vertical = 6.dp),
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(6.dp)
                                            .clip(CircleShape)
                                            .background(colors.approvalAmber),
                                    )
                                    Text(
                                        text = entry.shortLabel,
                                        fontSize = 12.5.sp,
                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                        color = if (selected) colors.userBubbleInk else colors.inkPrimary,
                                        maxLines = 1,
                                    )
                                    Text(
                                        text = entry.kindLabel,
                                        fontSize = 10.5.sp,
                                        color = if (selected) colors.userBubbleInk.copy(alpha = 0.75f) else colors.inkTertiary,
                                    )
                                }
                            }
                        }
                        HorizontalDivider(color = colors.hairline)
                    }

                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f)
                            .verticalScroll(rememberScrollState())
                            .padding(16.dp),
                        verticalArrangement = Arrangement.spacedBy(12.dp),
                    ) {
                        when (activeEntry) {
                            is UnifiedAttentionEntry.Request -> {
                                val item = activeEntry.item
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    modifier = Modifier.fillMaxWidth(),
                                ) {
                                    AgentAvatarView(
                                        name = item.agentName,
                                        avatar = item.agentAvatar,
                                        avatarSpec = item.agentAvatarSpec,
                                        spaceId = state.spaceId,
                                        deviceId = item.deviceId,
                                        imageLoader = store.imagePipeline.imageLoader,
                                        size = 38.dp,
                                    )
                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            Text(
                                                text = item.agentName,
                                                fontSize = 15.sp,
                                                fontWeight = FontWeight.SemiBold,
                                                color = colors.inkPrimary,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                            if (showDeviceBadge) {
                                                Text(
                                                    text = item.deviceName,
                                                    fontSize = 11.sp,
                                                    fontWeight = FontWeight.Medium,
                                                    color = colors.inkSecondary,
                                                    modifier = Modifier
                                                        .clip(RoundedCornerShape(999.dp))
                                                        .background(colors.surfaceInset)
                                                        .padding(horizontal = 6.dp, vertical = 2.dp),
                                                    maxLines = 1,
                                                )
                                            }
                                        }
                                        val contextLine = listOfNotNull(
                                            item.topicTitle ?: L("主对话", "Main Chat"),
                                            item.request.createdAt?.let { LeverDate.compact(it) }?.takeIf { it.isNotEmpty() },
                                        ).joinToString(" · ")
                                        if (contextLine.isNotEmpty()) {
                                            Text(
                                                text = contextLine,
                                                fontSize = 12.sp,
                                                color = colors.inkTertiary,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
                                    }
                                    if (item.agentId.isNotEmpty() && item.chatId.isNotEmpty()) {
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(999.dp))
                                                .background(colors.surfaceInset)
                                                .iosPressClickable {
                                                    openOrigin(
                                                        deviceId = item.deviceId,
                                                        agentId = item.agentId,
                                                        chatId = item.chatId,
                                                        isPrivate = item.isPrivate,
                                                        sessionId = item.sessionId,
                                                        isTopic = item.isTopicSession,
                                                    )
                                                }
                                                .padding(horizontal = 10.dp, vertical = 6.dp),
                                        ) {
                                            Text(
                                                text = L("原对话", "Open"),
                                                fontSize = 12.sp,
                                                fontWeight = FontWeight.SemiBold,
                                                color = colors.inkPrimary,
                                            )
                                            Icon(
                                                Icons.AutoMirrored.Outlined.OpenInNew,
                                                contentDescription = null,
                                                tint = colors.inkPrimary,
                                                modifier = Modifier.size(12.dp),
                                            )
                                        }
                                    }
                                }

                                if (!item.canControl) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(10.dp))
                                            .background(colors.surfaceInset)
                                            .padding(11.dp),
                                    ) {
                                        Icon(Icons.Outlined.Lock, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(14.dp))
                                        Text(
                                            text = if (item.readOnly) {
                                                L("当前设备为只读模式，请在桌面端处理", "This device is read-only; respond on Desktop")
                                            } else {
                                                L("当前设备暂不可写入，请稍后重试", "This device is currently unavailable for writes")
                                            },
                                            fontSize = 12.5.sp,
                                            color = colors.inkSecondary,
                                        )
                                    }
                                }

                                key(item.id) {
                                    val submitting = submissions[item.id] == ""
                                    InteractiveRequestCard(
                                        uploadStore = store, uploadDevice = item.deviceId,
                                        request = item.request,
                                        disabled = !item.canControl || submitting,
                                        onSubmitAnswer = { answer, allowRun ->
                                            if (submissions[item.id] == "") return@InteractiveRequestCard
                                            submissions[item.id] = ""
                                            val summary = when {
                                                item.isQuestion && answer?.allow == false -> L("已忽略", "Dismissed")
                                                allowRun -> L("已允许本轮后续审批", "Allowed remaining in run")
                                                answer?.allow == false -> L("已拒绝", "Denied")
                                                item.isQuestion -> L("已提交回答", "Submitted answer")
                                                else -> L("已允许", "Allowed")
                                            }
                                            store.answerRequest(
                                                deviceId = item.deviceId,
                                                chatId = item.chatId,
                                                isPrivate = item.isPrivate,
                                                request = item.request,
                                                answer = answer,
                                                allowRun = allowRun,
                                            ) { error ->
                                                if (error != null) {
                                                    submissions[item.id] = error
                                                    return@answerRequest
                                                }
                                                submissions.remove(item.id)
                                                recordResolved(
                                                    ResolvedAttentionReceipt(
                                                        id = "req:${item.id}",
                                                        title = item.request.title?.takeIf { it.isNotBlank() }
                                                            ?: if (item.isQuestion) L("提问", "Question") else L("审批", "Approval"),
                                                        subtitle = listOfNotNull(item.agentName, item.topicTitle).joinToString(" · "),
                                                        summary = summary,
                                                        deviceId = item.deviceId,
                                                        agentId = item.agentId,
                                                        chatId = item.chatId,
                                                        sessionId = item.sessionId,
                                                        isPrivate = item.isPrivate,
                                                        isTopicSession = item.isTopicSession,
                                                    ),
                                                )
                                            }
                                        },
                                        onCancelTimeout = if (item.canControl) {
                                            {
                                                store.cancelRequestTimeout(
                                                    deviceId = item.deviceId,
                                                    chatId = item.chatId,
                                                    isPrivate = item.isPrivate,
                                                    request = item.request,
                                                )
                                            }
                                        } else null,
                                        onClarify = if (item.canClarify) {
                                            { q ->
                                                store.clarifyRequest(
                                                    deviceId = item.deviceId,
                                                    chatId = item.chatId,
                                                    isPrivate = item.isPrivate,
                                                    requestId = item.request.id,
                                                    question = q,
                                                )
                                            }
                                        } else null,
                                    )
                                    submissions[item.id]?.let { message ->
                                        Text(message.ifEmpty { L("正在提交…", "Submitting…") }, fontSize = 13.sp)
                                    }
                                }
                            }

                            is UnifiedAttentionEntry.Script -> {
                                val entry = activeEntry.item
                                val d = entry.decision
                                val busy = entry.id in state.busyScriptDecisionIds
                                val sourceTitle = d.source?.takeIf { it.isNotBlank() } ?: L("脚本请求", "CLI Request")

                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    modifier = Modifier.fillMaxWidth(),
                                ) {
                                    Box(
                                        contentAlignment = Alignment.Center,
                                        modifier = Modifier
                                            .size(34.dp)
                                            .clip(RoundedCornerShape(9.dp))
                                            .background(colors.surfaceInset),
                                    ) {
                                        Icon(Icons.Outlined.Terminal, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(17.dp))
                                    }
                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        Text(sourceTitle, fontSize = 14.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                                        val meta = listOfNotNull(
                                            if (showDeviceBadge) entry.deviceName else null,
                                            LeverDate.compact(d.createdAt).takeIf { it.isNotEmpty() },
                                        ).joinToString(" · ")
                                        if (meta.isNotEmpty()) {
                                            Text(meta, fontSize = 12.sp, color = colors.inkTertiary)
                                        }
                                    }
                                    if (!entry.readOnly) {
                                        Text(
                                            text = L("忽略", "Dismiss"),
                                            fontSize = 12.5.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .iosPressClickable(enabled = !busy) {
                                                    LeverHaptics.light(view)
                                                    scope.launch {
                                                        store.withdrawScriptDecision(entry.deviceId, d.id)
                                                            .onSuccess {
                                                                recordResolved(
                                                                    ResolvedAttentionReceipt(
                                                                        id = "scr:${entry.id}",
                                                                        title = d.title,
                                                                        subtitle = sourceTitle,
                                                                        summary = L("已忽略", "Dismissed"),
                                                                        deviceId = entry.deviceId,
                                                                        agentId = null,
                                                                        chatId = null,
                                                                        sessionId = null,
                                                                        isPrivate = false,
                                                                        isTopicSession = false,
                                                                    ),
                                                                )
                                                            }
                                                            .onFailure { store.showBanner(it.message ?: L("忽略失败", "Failed to dismiss")) }
                                                    }
                                                }
                                                .padding(horizontal = 6.dp, vertical = 4.dp),
                                        )
                                    }
                                }

                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(14.dp))
                                        .background(colors.surface)
                                        .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(14.dp))
                                        .padding(14.dp),
                                    verticalArrangement = Arrangement.spacedBy(10.dp),
                                ) {
                                    Text(d.title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                                    d.body?.trim()?.takeIf { it.isNotEmpty() }?.let { bodyText ->
                                        Text(
                                            text = bodyText,
                                            fontSize = 13.sp,
                                            color = colors.inkSecondary,
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(RoundedCornerShape(9.dp))
                                                .background(colors.surfaceInset)
                                                .padding(10.dp),
                                        )
                                    }

                                    if (entry.readOnly) {
                                        Text(
                                            text = L("当前设备为只读模式，请在桌面端处理", "Read-only mode on this device; respond on desktop"),
                                            fontSize = 12.5.sp,
                                            color = colors.inkTertiary,
                                        )
                                    } else {
                                        val opts = d.options.orEmpty()
                                        if (opts.isNotEmpty()) {
                                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                                opts.forEach { opt ->
                                                    val isDanger = opt.style == "danger"
                                                    val isPrimary = opt.style == "primary"
                                                    val optKey = "${entry.id}:${opt.id}"
                                                    val armed = isDanger && armedDangerOptionKey == optKey
                                                    Column(
                                                        modifier = Modifier
                                                            .fillMaxWidth()
                                                            .clip(RoundedCornerShape(10.dp))
                                                            .background(
                                                                when {
                                                                    isDanger -> colors.unreadRed
                                                                    isPrimary -> colors.userBubbleBg
                                                                    else -> colors.surfaceInset
                                                                },
                                                            )
                                                            .iosPressClickable(enabled = !busy) {
                                                                if (isDanger && !armed) {
                                                                    LeverHaptics.light(view)
                                                                    armedDangerOptionKey = optKey
                                                                    return@iosPressClickable
                                                                }
                                                                armedDangerOptionKey = null
                                                                LeverHaptics.confirm(view)
                                                                scope.launch {
                                                                    store.answerScriptDecision(entry.deviceId, d.id, true, opt.id)
                                                                        .onSuccess {
                                                                            recordResolved(
                                                                                ResolvedAttentionReceipt(
                                                                                    id = "scr:${entry.id}",
                                                                                    title = d.title,
                                                                                    subtitle = sourceTitle,
                                                                                    summary = opt.label,
                                                                                    deviceId = entry.deviceId,
                                                                                    agentId = null,
                                                                                    chatId = null,
                                                                                    sessionId = null,
                                                                                    isPrivate = false,
                                                                                    isTopicSession = false,
                                                                                ),
                                                                            )
                                                                        }
                                                                        .onFailure { store.showBanner(it.message ?: L("提交失败", "Failed to respond")) }
                                                                }
                                                            }
                                                            .padding(horizontal = 12.dp, vertical = 10.dp),
                                                        verticalArrangement = Arrangement.spacedBy(2.dp),
                                                    ) {
                                                        val fg = if (isDanger || isPrimary) colors.userBubbleInk else colors.inkPrimary
                                                        Text(
                                                            text = if (armed) L("再次点击确认：${opt.label}", "Tap again to confirm: ${opt.label}") else opt.label,
                                                            fontSize = 13.5.sp,
                                                            fontWeight = FontWeight.SemiBold,
                                                            color = fg,
                                                        )
                                                        opt.description?.takeIf { it.isNotBlank() }?.let { desc ->
                                                            Text(text = desc, fontSize = 11.5.sp, color = fg.copy(alpha = 0.8f))
                                                        }
                                                    }
                                                }
                                            }
                                        } else {
                                            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                                Box(
                                                    contentAlignment = Alignment.Center,
                                                    modifier = Modifier
                                                        .weight(1f)
                                                        .height(40.dp)
                                                        .clip(RoundedCornerShape(10.dp))
                                                        .background(colors.surfaceInset)
                                                        .iosPressClickable(enabled = !busy) {
                                                            LeverHaptics.reject(view)
                                                            scope.launch {
                                                                store.answerScriptDecision(entry.deviceId, d.id, false, null)
                                                                    .onSuccess {
                                                                        recordResolved(
                                                                            ResolvedAttentionReceipt(
                                                                                id = "scr:${entry.id}",
                                                                                title = d.title,
                                                                                subtitle = sourceTitle,
                                                                                summary = L("已拒绝", "Denied"),
                                                                                deviceId = entry.deviceId,
                                                                                agentId = null,
                                                                                chatId = null,
                                                                                sessionId = null,
                                                                                isPrivate = false,
                                                                                isTopicSession = false,
                                                                            ),
                                                                        )
                                                                    }
                                                                    .onFailure { store.showBanner(it.message ?: L("提交失败", "Failed to respond")) }
                                                            }
                                                        },
                                                ) {
                                                    Text(L("拒绝", "Deny"), fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                                                }
                                                Box(
                                                    contentAlignment = Alignment.Center,
                                                    modifier = Modifier
                                                        .weight(1f)
                                                        .height(40.dp)
                                                        .clip(RoundedCornerShape(10.dp))
                                                        .background(colors.userBubbleBg)
                                                        .iosPressClickable(enabled = !busy) {
                                                            LeverHaptics.confirm(view)
                                                            scope.launch {
                                                                store.answerScriptDecision(entry.deviceId, d.id, true, null)
                                                                    .onSuccess {
                                                                        recordResolved(
                                                                            ResolvedAttentionReceipt(
                                                                                id = "scr:${entry.id}",
                                                                                title = d.title,
                                                                                subtitle = sourceTitle,
                                                                                summary = L("已批准", "Approved"),
                                                                                deviceId = entry.deviceId,
                                                                                agentId = null,
                                                                                chatId = null,
                                                                                sessionId = null,
                                                                                isPrivate = false,
                                                                                isTopicSession = false,
                                                                            ),
                                                                        )
                                                                    }
                                                                    .onFailure { store.showBanner(it.message ?: L("提交失败", "Failed to respond")) }
                                                            }
                                                        },
                                                ) {
                                                    Text(L("批准", "Approve"), fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = colors.userBubbleInk)
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            } else {
                if (resolvedItems.isEmpty()) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(
                            text = L("本次会话尚未处理任何条目", "No items resolved in this session"),
                            fontSize = 14.sp,
                            color = colors.inkTertiary,
                        )
                    }
                } else {
                    LazyColumn(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f),
                        contentPadding = PaddingValues(16.dp),
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        items(resolvedItems, key = { it.id }) { item ->
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(10.dp),
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(colors.surface)
                                    .border(0.75.dp, colors.hairline, RoundedCornerShape(12.dp))
                                    .padding(12.dp),
                            ) {
                                Icon(
                                    Icons.Outlined.CheckCircle,
                                    contentDescription = null,
                                    tint = colors.runningEmerald,
                                    modifier = Modifier.size(18.dp),
                                )
                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                    Text(
                                        text = item.title,
                                        fontSize = 14.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    Text(
                                        text = listOf(item.subtitle, item.summary).filter { it.isNotBlank() }.joinToString(" · "),
                                        fontSize = 12.sp,
                                        color = colors.inkSecondary,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                if (!item.agentId.isNullOrEmpty() && !item.chatId.isNullOrEmpty()) {
                                    Text(
                                        text = L("查看", "Open"),
                                        fontSize = 12.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = colors.inkPrimary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(999.dp))
                                            .background(colors.surfaceInset)
                                            .iosPressClickable {
                                                openOrigin(
                                                    deviceId = item.deviceId,
                                                    agentId = item.agentId,
                                                    chatId = item.chatId,
                                                    isPrivate = item.isPrivate,
                                                    sessionId = item.sessionId,
                                                    isTopic = item.isTopicSession,
                                                )
                                            }
                                            .padding(horizontal = 10.dp, vertical = 5.dp),
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}
