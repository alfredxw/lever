package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.OpenInNew
import androidx.compose.material.icons.automirrored.outlined.Undo
import androidx.compose.material.icons.outlined.AutoAwesome
import androidx.compose.material.icons.outlined.CleaningServices
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.Edit
import androidx.compose.material.icons.outlined.ExpandLess
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.KeyboardArrowDown
import androidx.compose.material.icons.outlined.Pause
import androidx.compose.material.icons.outlined.PlayArrow
import androidx.compose.material.icons.outlined.Sensors
import androidx.compose.material.icons.outlined.Stop
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material.icons.outlined.Update
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.Automation
import app.lever.mobile.model.ChatRoute
import app.lever.mobile.model.ContextReset
import app.lever.mobile.model.LeverDate
import app.lever.mobile.model.MessageQuote
import app.lever.mobile.model.SendTargetMode
import app.lever.mobile.model.TopicRoute
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.store.PendingScriptDecisionItem
import app.lever.mobile.store.WorksStore
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.ceil

@Composable
fun QuotedMessageBanner(
    quote: MessageQuote,
    onRemove: (() -> Unit)? = null,
    isOnUserBubble: Boolean = false,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val authorLabel = if (quote.role == "user") {
        L("你", "You")
    } else {
        quote.author.trim().ifEmpty { L("助手", "Assistant") }
    }
    val previewText = quote.text
        .lineSequence()
        .map { it.trim() }
        .filter { it.isNotEmpty() }
        .joinToString(" ")
    val barColor = if (isOnUserBubble) colors.userBubbleInk.copy(alpha = 0.45f) else colors.inkTertiary

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        modifier = if (isOnUserBubble) {
            Modifier
                .height(IntrinsicSize.Min)
                .padding(vertical = 1.dp)
        } else {
            Modifier
                .fillMaxWidth()
                .height(IntrinsicSize.Min)
                .clip(RoundedCornerShape(10.dp))
                .background(colors.surfaceInset)
                .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                .padding(horizontal = 10.dp, vertical = 7.dp)
        },
    ) {
        Box(
            modifier = Modifier
                .width(2.5.dp)
                .fillMaxHeight()
                .padding(vertical = 1.5.dp)
                .clip(RoundedCornerShape(2.dp))
                .background(barColor),
        )
        Column(
            modifier = if (isOnUserBubble) Modifier else Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(1.dp),
        ) {
            Text(
                text = L("回复 $authorLabel", "Reply to $authorLabel"),
                fontSize = 11.sp,
                fontWeight = FontWeight.SemiBold,
                color = if (isOnUserBubble) colors.userBubbleInk.copy(alpha = 0.78f) else colors.inkSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (previewText.isNotEmpty()) {
                Text(
                    text = previewText,
                    fontSize = 12.sp,
                    color = if (isOnUserBubble) colors.userBubbleInk.copy(alpha = 0.85f) else colors.inkTertiary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (onRemove != null) {
            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .size(24.dp)
                    .clip(CircleShape)
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        onRemove()
                    },
            ) {
                Icon(
                    Icons.Outlined.Close,
                    contentDescription = L("取消引用", "Cancel quote"),
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(14.dp),
                )
            }
        }
    }
}

@Composable
fun EditingSentBanner(
    onCancel: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(colors.surfaceInset)
            .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
            .padding(horizontal = 10.dp, vertical = 7.dp),
    ) {
        Icon(
            Icons.Outlined.Edit,
            contentDescription = null,
            tint = colors.inkSecondary,
            modifier = Modifier.size(15.dp),
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(
                text = L("正在编辑历史消息", "Editing previous message"),
                fontSize = 12.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
            )
            Text(
                text = L("发送后将替换原轮次并重新生成", "Sending replaces that turn and regenerates"),
                fontSize = 11.sp,
                color = colors.inkTertiary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        Box(
            contentAlignment = Alignment.Center,
            modifier = Modifier
                .size(24.dp)
                .clip(CircleShape)
                .iosPressClickable {
                    LeverHaptics.light(view)
                    onCancel()
                },
        ) {
            Icon(
                Icons.Outlined.Close,
                contentDescription = L("取消编辑", "Cancel editing"),
                tint = colors.inkTertiary,
                modifier = Modifier.size(14.dp),
            )
        }
    }
}

@Composable
fun AutoRetryNoticeBar(
    run: ArchiveRecord,
    onCancel: () -> Unit,
) {
    val targetSec = remember(run.autoRetryAt) { LeverDate.timestamp(run.autoRetryAt) }
    if (run.status != "failed" || targetSec <= 0.0) return

    val colors = LeverTheme.colors
    val view = LocalView.current
    var nowMs by remember(run.id, run.autoRetryAt) { mutableLongStateOf(System.currentTimeMillis()) }
    var cancelling by remember(run.id, run.autoRetryAt) { mutableStateOf(false) }

    LaunchedEffect(run.id, run.autoRetryAt) {
        while (true) {
            nowMs = System.currentTimeMillis()
            delay(1000L)
        }
    }

    val remainingSec = ceil(((targetSec * 1000.0) - nowMs).coerceAtLeast(0.0) / 1000.0).toInt()
    val countdown = when {
        remainingSec < 60 -> "${remainingSec}s"
        remainingSec < 3600 -> {
            val m = remainingSec / 60
            val s = remainingSec % 60
            if (s > 0) "${m}m ${s}s" else "${m}m"
        }
        else -> {
            val h = remainingSec / 3600
            val m = (remainingSec % 3600) / 60
            if (m > 0) "${h}h ${m}m" else "${h}h"
        }
    }
    val label = if (run.autoRetryReason == "usage_limit") {
        L("额度受限，将于 $countdown 后自动重试", "Usage limit hit, retrying in $countdown")
    } else {
        val attempt = (run.autoRetryCount ?: 0) + 1
        L("将于 $countdown 后自动重试（第 $attempt 次）", "Auto-retrying in $countdown (attempt $attempt)")
    }

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(colors.surfaceInset)
            .padding(horizontal = 10.dp, vertical = 7.dp),
    ) {
        Icon(
            Icons.Outlined.Update,
            contentDescription = null,
            tint = colors.inkSecondary,
            modifier = Modifier.size(15.dp),
        )
        Text(
            text = label,
            fontSize = 12.sp,
            color = colors.inkSecondary,
            style = TabularNumberStyle,
            modifier = Modifier.weight(1f),
        )
        Box(
            modifier = Modifier
                .clip(RoundedCornerShape(999.dp))
                .background(colors.surfacePill)
                .iosPressClickable(enabled = !cancelling) {
                    LeverHaptics.light(view)
                    cancelling = true
                    onCancel()
                }
                .padding(horizontal = 10.dp, vertical = 4.dp),
        ) {
            Text(
                text = L("取消重试", "Cancel"),
                fontSize = 11.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
            )
        }
    }
}

@Composable
fun ChannelReplyStatusBar(
    status: String,
    canRetry: Boolean,
    onRetry: suspend (Boolean) -> Result<Unit>,
    onFeedback: (String) -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    var busy by remember { mutableStateOf(false) }
    var showConfirmUnknown by remember { mutableStateOf(false) }

    val label = when (status) {
        "pending" -> L("等待回发", "Waiting to send reply")
        "sending" -> L("正在回发", "Sending reply")
        "sent" -> L("回复已送达", "Reply delivered")
        "failed" -> L("回发失败", "Reply failed")
        "unknown" -> L("送达待确认，请查看原会话", "Delivery unconfirmed. Check the original chat.")
        "cancelled" -> L("已取消回发", "Reply cancelled")
        "local" -> L("仅在 Lever 处理（未回发）", "Handled in Lever only")
        else -> status
    }
    val tint = when (status) {
        "failed" -> colors.unreadRed
        "unknown" -> colors.approvalAmber
        else -> colors.inkSecondary
    }

    fun trigger(confirmUnknown: Boolean) {
        if (busy) return
        busy = true
        scope.launch {
            val res = onRetry(confirmUnknown)
            busy = false
            res.onSuccess {
                onFeedback(L("已重新加入回发队列", "Reply queued for retry"))
            }.onFailure { err ->
                onFeedback(err.message ?: L("重试回发失败", "Failed to retry reply"))
            }
        }
    }

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(colors.surfaceInset)
            .padding(horizontal = 10.dp, vertical = 7.dp),
    ) {
        Text(
            text = label,
            fontSize = 12.sp,
            color = tint,
            modifier = Modifier.weight(1f),
        )
        if (canRetry && (status == "failed" || status == "unknown")) {
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surfacePill)
                    .iosPressClickable(enabled = !busy) {
                        LeverHaptics.light(view)
                        if (status == "unknown") {
                            showConfirmUnknown = true
                        } else {
                            trigger(false)
                        }
                    }
                    .padding(horizontal = 10.dp, vertical = 4.dp),
            ) {
                Text(
                    text = if (status == "unknown") L("确认重发", "Resend") else L("重试回发", "Retry"),
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                )
            }
        }
    }

    if (showConfirmUnknown) {
        AlertDialog(
            onDismissRequest = { showConfirmUnknown = false },
            title = { Text(L("确认未送达并重发", "Confirm resend")) },
            text = {
                Text(
                    L(
                        "该回复上次发送结果未确认，请先确认原渠道会话中未收到后再重发。",
                        "Previous delivery could not be confirmed. Verify it was not received before resending.",
                    ),
                )
            },
            confirmButton = {
                TextButton(
                    onClick = {
                        showConfirmUnknown = false
                        trigger(true)
                    },
                ) {
                    Text(L("确认重发", "Resend"))
                }
            },
            dismissButton = {
                TextButton(onClick = { showConfirmUnknown = false }) {
                    Text(L("取消", "Cancel"))
                }
            },
        )
    }
}

@Composable
fun SessionWatchBar(
    deviceId: String,
    watches: List<Automation>,
    readOnly: Boolean,
    worksStore: WorksStore,
    onOpenAutomations: () -> Unit,
) {
    if (watches.isEmpty()) return
    val colors = LeverTheme.colors
    val view = LocalView.current
    val isOnline = worksStore.isDeviceOnline(deviceId)
    var nowSec by remember { mutableLongStateOf(System.currentTimeMillis() / 1000L) }

    LaunchedEffect(watches, deviceId, isOnline) {
        while (true) {
            val currentSec = System.currentTimeMillis() / 1000L
            nowSec = currentSec
            val hasOverdue = isOnline && watches.any { w ->
                val nextAt = w.nextAt
                w.enabled && nextAt != null && nextAt > 0L && nextAt <= currentSec
            }
            if (hasOverdue) {
                worksStore.refreshAutomationsIfOverdue(deviceId)
            }
            delay(10_000L)
        }
    }

    fun formatRemaining(targetSec: Long): String? {
        val diff = (targetSec - nowSec).toInt()
        if (diff <= 0) return null
        if (diff < 60) return "${diff}s"
        val mins = diff / 60
        if (mins < 60) return "${mins}m"
        val hours = mins / 60
        val remMins = mins % 60
        return if (remMins > 0) "${hours}h ${remMins}m" else "${hours}h"
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(colors.surfaceInset.copy(alpha = 0.75f))
            .horizontalScroll(rememberScrollState())
            .padding(horizontal = 12.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        watches.forEach { watch ->
            val exp = watch.trigger.schedule?.expiresAt
            val expired = exp != null && exp > 0L && exp <= nowSec && !watch.enabled
            val parts = buildList {
                val interval = watch.trigger.schedule?.intervalMinutes
                if (interval != null && interval > 0) add(L("每 ${interval}m", "Every ${interval}m"))
                val nextAt = watch.nextAt
                when {
                    watch.enabled && nextAt != null && nextAt > 0L -> {
                        val rem = formatRemaining(nextAt)
                        if (rem != null) {
                            add(L("$rem 后", "in $rem"))
                        } else if (isOnline) {
                            add(L("即将巡检", "Due soon"))
                        } else {
                            add(L("待宿主上线", "Awaiting host"))
                        }
                    }
                    expired -> add(L("已到期", "Expired"))
                    !watch.enabled -> add(L("已暂停", "Paused"))
                }
                if (watch.enabled && exp != null) {
                    formatRemaining(exp)?.let { rem ->
                        add(L("剩余 $rem", "ends $rem"))
                    }
                }
            }
            val meta = parts.joinToString(" · ")

            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(8.dp))
                    .padding(horizontal = 9.dp, vertical = 5.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                    modifier = Modifier.iosPressClickable {
                        LeverHaptics.light(view)
                        onOpenAutomations()
                    },
                ) {
                    Icon(
                        Icons.Outlined.Sensors,
                        contentDescription = null,
                        tint = if (watch.enabled) colors.runningEmerald else colors.inkTertiary,
                        modifier = Modifier.size(13.dp),
                    )
                    Text(
                        text = watch.name.ifBlank { L("会话盯盘", "Session Watch") },
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (meta.isNotEmpty()) {
                        Text(
                            text = meta,
                            fontSize = 11.sp,
                            color = colors.inkTertiary,
                            style = TabularNumberStyle,
                            maxLines = 1,
                        )
                    }
                    Icon(
                        Icons.AutoMirrored.Outlined.OpenInNew,
                        contentDescription = null,
                        tint = colors.inkTertiary,
                        modifier = Modifier.size(12.dp),
                    )
                }

                if (!readOnly) {
                    Box(
                        modifier = Modifier
                            .width(0.5.dp)
                            .height(14.dp)
                            .background(colors.hairline),
                    )
                    if (!expired) {
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .size(24.dp)
                                .clip(CircleShape)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    worksStore.toggleAutomation(deviceId, watch)
                                },
                        ) {
                            Icon(
                                imageVector = if (watch.enabled) Icons.Outlined.Pause else Icons.Outlined.PlayArrow,
                                contentDescription = if (watch.enabled) L("暂停盯盘", "Pause watch") else L("恢复盯盘", "Resume watch"),
                                tint = colors.inkSecondary,
                                modifier = Modifier.size(15.dp),
                            )
                        }
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .size(24.dp)
                            .clip(CircleShape)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                worksStore.archiveAutomation(deviceId, watch.id)
                            },
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.Stop,
                            contentDescription = L("停止盯盘", "Stop watch"),
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(15.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
fun RenameConversationDialog(
    initialTitle: String,
    isTopic: Boolean,
    onDismiss: () -> Unit,
    onSave: suspend (String) -> Result<Unit>,
) {
    val colors = LeverTheme.colors
    val scope = rememberCoroutineScope()
    var title by remember(initialTitle) { mutableStateOf(initialTitle) }
    var saving by remember { mutableStateOf(false) }
    var errorMsg by remember { mutableStateOf<String?>(null) }
    val trimmed = title.trim()
    val tooLong = trimmed.length > 120

    AlertDialog(
        onDismissRequest = { if (!saving) onDismiss() },
        containerColor = colors.surface,
        title = {
            Text(
                text = if (isTopic) L("重命名话题", "Rename Topic") else L("重命名对话", "Rename Chat"),
                color = colors.inkPrimary,
                fontWeight = FontWeight.SemiBold,
            )
        },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(
                    value = title,
                    onValueChange = {
                        title = it.replace("\n", "")
                        errorMsg = null
                    },
                    placeholder = {
                        Text(
                            if (isTopic) L("输入话题标题", "Topic title") else L("输入对话标题", "Conversation title"),
                            color = colors.inkTertiary,
                        )
                    },
                    singleLine = true,
                    shape = RoundedCornerShape(10.dp),
                    modifier = Modifier.fillMaxWidth(),
                )
                if (tooLong) {
                    Text(
                        text = L("标题不能超过 120 个字符", "Title must be 120 characters or fewer"),
                        fontSize = 12.sp,
                        color = colors.unreadRed,
                    )
                } else if (errorMsg != null) {
                    Text(
                        text = errorMsg!!,
                        fontSize = 12.sp,
                        color = colors.unreadRed,
                    )
                }
            }
        },
        confirmButton = {
            TextButton(
                enabled = trimmed.isNotEmpty() && !tooLong && !saving,
                onClick = {
                    saving = true
                    errorMsg = null
                    scope.launch {
                        onSave(trimmed)
                            .onSuccess { onDismiss() }
                            .onFailure {
                                errorMsg = it.message ?: L("重命名失败", "Rename failed")
                                saving = false
                            }
                    }
                },
            ) {
                Text(L("保存", "Save"), color = colors.inkPrimary, fontWeight = FontWeight.SemiBold)
            }
        },
        dismissButton = {
            TextButton(enabled = !saving, onClick = onDismiss) {
                Text(L("取消", "Cancel"), color = colors.inkSecondary)
            }
        },
    )
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ForwardMessageSheet(
    sourceDeviceId: String,
    sourceAgentId: String,
    sourceChatId: String,
    quote: MessageQuote,
    store: LeverStore,
    onDismiss: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true)
    val choices = remember(store.state.value.devices, store.state.value.feedRows) {
        store.onlineAgentsForForward()
    }
    var selectedIdx by remember(choices) {
        val def = choices.indexOfFirst { it.first.id == sourceDeviceId && it.second.id == sourceAgentId }
        mutableStateOf(if (def >= 0) def else 0)
    }
    var agentMenuExpanded by remember { mutableStateOf(false) }
    var chatMenuExpanded by remember { mutableStateOf(false) }
    var toNewTopic by remember { mutableStateOf(true) }
    var selectedChatId by remember { mutableStateOf("") }
    var noteText by remember { mutableStateOf("") }
    var sending by remember { mutableStateOf(false) }

    val activeChoice = choices.getOrNull(selectedIdx)
    val eligibleChats = activeChoice?.third.orEmpty()
    val resolvedChatId = remember(activeChoice, toNewTopic, selectedChatId, eligibleChats) {
        if (!toNewTopic) null
        else if (selectedChatId.isNotEmpty() && eligibleChats.any { it.id == selectedChatId }) selectedChatId
        else if (activeChoice != null &&
            activeChoice.first.id == sourceDeviceId &&
            activeChoice.second.id == sourceAgentId &&
            eligibleChats.any { it.id == sourceChatId }
        ) sourceChatId
        else eligibleChats.firstOrNull { it.isNormalUserChat }?.id ?: eligibleChats.firstOrNull()?.id
    }

    ModalBottomSheet(
        onDismissRequest = { if (!sending) onDismiss() },
        sheetState = sheetState,
        containerColor = colors.surface,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Text(
                text = L("转发消息", "Forward Message"),
                style = MaterialTheme.typography.titleMedium,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
            )

            QuotedMessageBanner(quote = quote)

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("目标 Agent", "Target Agent"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
                if (choices.isEmpty()) {
                    Text(L("暂无可用的在线 Agent", "No online agents available"), fontSize = 13.sp, color = colors.inkTertiary)
                } else {
                    Box {
                        val label = activeChoice?.let { (dev, ag, _) ->
                            val name = ag.title?.takeIf { it.isNotBlank() } ?: ag.id
                            if (store.state.value.devices.size > 1) "$name · ${dev.name}" else name
                        }.orEmpty()
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable { agentMenuExpanded = true }
                                .padding(horizontal = 12.dp, vertical = 11.dp),
                        ) {
                            Text(label, fontSize = 14.sp, color = colors.inkPrimary, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Icon(Icons.Outlined.KeyboardArrowDown, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
                        }
                        DropdownMenu(expanded = agentMenuExpanded, onDismissRequest = { agentMenuExpanded = false }) {
                            choices.forEachIndexed { idx, (dev, ag, _) ->
                                val name = ag.title?.takeIf { it.isNotBlank() } ?: ag.id
                                val itemLabel = if (store.state.value.devices.size > 1) "$name · ${dev.name}" else name
                                DropdownMenuItem(
                                    text = { Text(itemLabel, color = colors.inkPrimary) },
                                    onClick = {
                                        selectedIdx = idx
                                        selectedChatId = ""
                                        agentMenuExpanded = false
                                    },
                                )
                            }
                        }
                    }
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(L("转发方式", "Destination"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.surfaceInset)
                        .padding(3.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    listOf(true to L("新话题", "New Topic"), false to L("新对话", "New Chat")).forEach { (flag, title) ->
                        val active = toNewTopic == flag
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (active) colors.surface else colors.surfaceInset)
                                .iosPressClickable { toNewTopic = flag }
                                .padding(vertical = 8.dp),
                        ) {
                            Text(
                                text = title,
                                fontSize = 13.sp,
                                fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (active) colors.inkPrimary else colors.inkSecondary,
                            )
                        }
                    }
                }
            }

            if (toNewTopic && eligibleChats.size > 1) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(L("目标对话", "Target Chat"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
                    Box {
                        val activeTitle = eligibleChats.firstOrNull { it.id == resolvedChatId }?.title
                            ?.takeIf { it.isNotBlank() } ?: L("默认对话", "Default Chat")
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(colors.surfaceInset)
                                .iosPressClickable { chatMenuExpanded = true }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                        ) {
                            Text(activeTitle, fontSize = 13.5.sp, color = colors.inkPrimary, modifier = Modifier.weight(1f), maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Icon(Icons.Outlined.KeyboardArrowDown, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(18.dp))
                        }
                        DropdownMenu(expanded = chatMenuExpanded, onDismissRequest = { chatMenuExpanded = false }) {
                            eligibleChats.forEach { chat ->
                                DropdownMenuItem(
                                    text = { Text(chat.title?.takeIf { it.isNotBlank() } ?: L("未命名对话", "Untitled Chat"), color = colors.inkPrimary) },
                                    onClick = {
                                        selectedChatId = chat.id
                                        chatMenuExpanded = false
                                    },
                                )
                            }
                        }
                    }
                }
            }

            OutlinedTextField(
                value = noteText,
                onValueChange = { noteText = it },
                placeholder = { Text(L("附言（可选）…", "Note (optional)…"), color = colors.inkTertiary) },
                minLines = 2,
                maxLines = 4,
                shape = RoundedCornerShape(10.dp),
                modifier = Modifier.fillMaxWidth(),
            )

            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(44.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(if (activeChoice != null && !sending) colors.userBubbleBg else colors.surfaceInset)
                    .iosPressClickable(enabled = activeChoice != null && !sending) {
                        val (dev, ag, chats) = activeChoice ?: return@iosPressClickable
                        LeverHaptics.confirm(view)
                        sending = true
                        val targetIsPrivate = resolvedChatId?.let { cid ->
                            chats.firstOrNull { it.id == cid }?.isPrivate
                        } ?: false
                        val mode = if (toNewTopic) SendTargetMode.NewTopic else SendTargetMode.Main
                        store.sendMessage(
                            deviceId = dev.id,
                            agentId = ag.id,
                            chatId = resolvedChatId,
                            isPrivate = targetIsPrivate,
                            mode = mode,
                            text = noteText.trim(),
                            quote = quote,
                            onSent = { createdChatId, createdTopicId ->
                                store.showBanner(L("已转发给 ${ag.title ?: ag.id}", "Forwarded to ${ag.title ?: ag.id}"))
                                onDismiss()
                                if (!createdChatId.isNullOrEmpty()) {
                                    if (toNewTopic && !createdTopicId.isNullOrEmpty()) {
                                        store.openTopic(TopicRoute(dev.id, ag.id, createdChatId, targetIsPrivate, createdTopicId))
                                    } else {
                                        store.openChat(ChatRoute(dev.id, ag.id, createdChatId, targetIsPrivate))
                                    }
                                }
                            },
                            onError = { sending = false },
                        )
                    },
            ) {
                Text(
                    text = if (sending) L("转发中…", "Forwarding…") else L("转发", "Forward"),
                    color = if (activeChoice != null && !sending) colors.userBubbleInk else colors.inkTertiary,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                )
            }
        }
    }
}

@Composable
fun ScriptDecisionsBanner(
    state: LeverUiState,
    store: LeverStore,
    modifier: Modifier = Modifier,
) {
    val items = state.pendingScriptDecisions
    if (items.isEmpty()) return

    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    var collapsed by remember { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (collapsed) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surface)
                    .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(12.dp))
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        collapsed = false
                    }
                    .padding(horizontal = 12.dp, vertical = 10.dp),
            ) {
                Icon(Icons.Outlined.Terminal, contentDescription = null, tint = colors.approvalAmber, modifier = Modifier.size(15.dp))
                Text(
                    text = L("${items.size} 条待确认的脚本决策", "${items.size} pending script decisions"),
                    fontSize = 12.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    modifier = Modifier.weight(1f),
                )
                Text(L("展开", "Show"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = colors.inkSecondary)
            }
        } else {
            items.take(3).forEach { entry ->
                ScriptDecisionCard(
                    entry = entry,
                    showDevice = state.devices.size > 1,
                    totalCount = items.size,
                    busy = entry.id in state.busyScriptDecisionIds,
                    onCollapse = { collapsed = true },
                    onAnswer = { allow, selected ->
                        scope.launch {
                            store.answerScriptDecision(entry.deviceId, entry.decision.id, allow, selected)
                                .onFailure { store.showBanner(it.message ?: L("提交失败", "Failed to respond")) }
                        }
                    },
                    onWithdraw = {
                        scope.launch {
                            store.withdrawScriptDecision(entry.deviceId, entry.decision.id)
                                .onFailure { store.showBanner(it.message ?: L("忽略失败", "Failed to dismiss")) }
                        }
                    },
                )
            }
        }
    }
}

@Composable
private fun ScriptDecisionCard(
    entry: PendingScriptDecisionItem,
    showDevice: Boolean,
    totalCount: Int,
    busy: Boolean,
    onCollapse: () -> Unit,
    onAnswer: (allow: Boolean, selected: String?) -> Unit,
    onWithdraw: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val d = entry.decision

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(0.75.dp, colors.hairlineStrong, RoundedCornerShape(14.dp))
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            Icon(Icons.Outlined.Terminal, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(14.dp))
            Text(
                text = d.source?.takeIf { it.isNotBlank() } ?: L("脚本请求", "CLI Request"),
                fontSize = 11.5.sp,
                fontWeight = FontWeight.Medium,
                color = colors.inkSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (showDevice) {
                Text("· ${entry.deviceName}", fontSize = 11.sp, color = colors.inkTertiary, maxLines = 1)
            }
            Spacer(Modifier.weight(1f))
            if (totalCount > 1) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(24.dp)
                        .clip(CircleShape)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onCollapse()
                        },
                ) {
                    Icon(Icons.Outlined.KeyboardArrowDown, contentDescription = L("收起", "Collapse"), tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
                }
            }
            if (!entry.readOnly) {
                Box(
                    contentAlignment = Alignment.Center,
                    modifier = Modifier
                        .size(24.dp)
                        .clip(CircleShape)
                        .iosPressClickable(enabled = !busy) {
                            LeverHaptics.light(view)
                            onWithdraw()
                        },
                ) {
                    Icon(Icons.Outlined.Close, contentDescription = L("忽略", "Dismiss"), tint = colors.inkTertiary, modifier = Modifier.size(15.dp))
                }
            }
        }

        Text(text = d.title, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)

        d.body?.trim()?.takeIf { it.isNotEmpty() }?.let { bodyText ->
            Text(
                text = bodyText,
                fontSize = 12.5.sp,
                color = colors.inkSecondary,
                maxLines = 4,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.heightIn(max = 96.dp),
            )
        }

        if (entry.readOnly) {
            Text(
                text = L("当前设备为只读模式，请在桌面端处理", "Read-only mode on this device; respond on desktop"),
                fontSize = 11.5.sp,
                color = colors.inkTertiary,
            )
        } else {
            val opts = d.options.orEmpty()
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (opts.isNotEmpty()) {
                    opts.forEach { opt ->
                        val isDanger = opt.style == "danger"
                        val isPrimary = opt.style == "primary"
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .weight(1f)
                                .height(36.dp)
                                .clip(RoundedCornerShape(9.dp))
                                .background(
                                    when {
                                        isDanger -> colors.unreadRed
                                        isPrimary -> colors.userBubbleBg
                                        else -> colors.surfaceInset
                                    },
                                )
                                .iosPressClickable(enabled = !busy) {
                                    LeverHaptics.confirm(view)
                                    onAnswer(true, opt.id)
                                },
                        ) {
                            Text(
                                text = opt.label,
                                fontSize = 12.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = if (isDanger || isPrimary) colors.userBubbleInk else colors.inkPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                } else {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .height(36.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable(enabled = !busy) {
                                LeverHaptics.light(view)
                                onAnswer(false, null)
                            },
                    ) {
                        Text(L("拒绝", "Deny"), fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = colors.inkPrimary)
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .height(36.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(colors.userBubbleBg)
                            .iosPressClickable(enabled = !busy) {
                                LeverHaptics.confirm(view)
                                onAnswer(true, null)
                            },
                    ) {
                        Text(L("批准", "Approve"), fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = colors.userBubbleInk)
                    }
                }
            }
        }
    }
}


@Composable
fun ContextResetDividerView(
    reset: ContextReset,
    canUndo: Boolean,
    undoing: Boolean,
    onUndo: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val bullets = remember(reset.bullets) {
        reset.bullets.orEmpty().map { it.trim() }.filter { it.isNotEmpty() }
    }
    val summaryText = reset.summary?.trim().orEmpty()
    val hasSummary = !reset.isClear && (bullets.isNotEmpty() || summaryText.isNotEmpty())
    var expanded by remember(reset.id) { mutableStateOf(false) }

    val label = when {
        reset.isClear -> L("上下文已清空", "Context cleared")
        reset.isIdle -> L("长离席已自动整理上一段对话", "Auto-summarized after idle period")
        else -> L("已整理上一段对话", "Earlier conversation summarized")
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            HorizontalDivider(
                modifier = Modifier.weight(1f),
                thickness = 0.5.dp,
                color = colors.hairlineStrong,
            )
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
                modifier = Modifier
                    .clip(RoundedCornerShape(999.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(999.dp))
                    .padding(horizontal = 10.dp, vertical = 5.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    modifier = if (hasSummary) {
                        Modifier.iosPressClickable {
                            LeverHaptics.light(view)
                            expanded = !expanded
                        }
                    } else {
                        Modifier
                    },
                ) {
                    Icon(
                        imageVector = if (reset.isClear) Icons.Outlined.CleaningServices else Icons.Outlined.AutoAwesome,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(13.dp),
                    )
                    Text(
                        text = label,
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (hasSummary) {
                        Icon(
                            imageVector = if (expanded) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore,
                            contentDescription = if (expanded) L("收起摘要", "Hide summary") else L("查看摘要", "View summary"),
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(14.dp),
                        )
                    }
                }
                if (canUndo) {
                    Box(
                        modifier = Modifier
                            .width(0.5.dp)
                            .height(12.dp)
                            .background(colors.hairlineStrong),
                    )
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .iosPressClickable(enabled = !undoing) {
                                LeverHaptics.light(view)
                                onUndo()
                            }
                            .padding(horizontal = 3.dp, vertical = 1.dp),
                    ) {
                        if (undoing) {
                            CircularProgressIndicator(
                                modifier = Modifier.size(11.dp),
                                strokeWidth = 1.5.dp,
                                color = colors.inkPrimary,
                            )
                        } else {
                            Icon(
                                imageVector = Icons.AutoMirrored.Outlined.Undo,
                                contentDescription = L("撤销", "Undo"),
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(12.dp),
                            )
                        }
                        Text(
                            text = L("撤销", "Undo"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                        )
                    }
                }
            }
            HorizontalDivider(
                modifier = Modifier.weight(1f),
                thickness = 0.5.dp,
                color = colors.hairlineStrong,
            )
        }

        AnimatedVisibility(visible = expanded && hasSummary) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(colors.surface)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp))
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = L("承接要点", "Carried over"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                    )
                    Text(
                        text = L("上方记录完整保留", "Messages above remain intact"),
                        fontSize = 11.sp,
                        color = colors.inkTertiary,
                    )
                }
                if (bullets.isNotEmpty()) {
                    bullets.forEach { bullet ->
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalAlignment = Alignment.Top,
                        ) {
                            Text(
                                text = "•",
                                fontSize = 12.5.sp,
                                color = colors.inkTertiary,
                            )
                            Text(
                                text = bullet,
                                fontSize = 12.5.sp,
                                lineHeight = 18.sp,
                                color = colors.inkSecondary,
                                modifier = Modifier.weight(1f),
                            )
                        }
                    }
                } else if (summaryText.isNotEmpty()) {
                    Text(
                        text = summaryText,
                        fontSize = 12.5.sp,
                        lineHeight = 18.sp,
                        color = colors.inkSecondary,
                    )
                }
            }
        }
    }
}
