package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.CallSplit
import androidx.compose.material.icons.automirrored.outlined.Forward
import androidx.compose.material.icons.automirrored.outlined.HelpOutline
import androidx.compose.material.icons.automirrored.outlined.KeyboardArrowRight
import androidx.compose.material.icons.automirrored.outlined.Reply
import androidx.compose.material.icons.automirrored.outlined.Send
import androidx.compose.material.icons.automirrored.outlined.Undo
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.theme.*
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.time.Instant

@Composable
fun RunTurnView(
    run: ArchiveRecord,
    requests: List<ArchiveRecord>,
    device: DeviceInfo?,
    agentId: String,
    spaceId: String?,
    loadedSteps: List<RunItem>?,
    isLoadingSteps: Boolean,
    store: LeverStore,
    onOpenChanges: (ArchiveRecord) -> Unit,
    onOpenCreatedTopic: ((CreatedTopicRef) -> Unit)? = null,
    onFork: ((ArchiveRecord) -> Unit)? = null,
    agentName: String = "",
    canEditSent: Boolean = false,
    onClarifyRequest: (suspend (ArchiveRecord, String) -> Result<ArchiveRecord>)? = null,
    onCancelAutoRetry: ((ArchiveRecord) -> Unit)? = null,
    onQuote: ((MessageQuote) -> Unit)? = null,
    onForward: ((MessageQuote) -> Unit)? = null,
    onEditSent: ((ArchiveRecord) -> Unit)? = null,
    highlightedNoticeId: String? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val clipboard = LocalClipboardManager.current
    val isActive = isActiveRunStatus(run.status)

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // 1. User Prompt Bubble (Inverted Monochrome matching iOS LeverTheme)
        val userText = run.text.orEmpty().trim()
        val userAtts = run.attachments.orEmpty()
        val terminalRefs = run.references.orEmpty().filter { it.kind == "terminalOutput" && it.terminal != null }
        var previewTerminalRef by remember { mutableStateOf<MessageReference?>(null) }
        if (userText.isNotEmpty() || userAtts.isNotEmpty() || terminalRefs.isNotEmpty() || run.quote != null) {
            Column(
                modifier = Modifier.fillMaxWidth(),
                horizontalAlignment = Alignment.End,
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (terminalRefs.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .widthIn(max = 310.dp)
                            .horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        terminalRefs.forEach { ref ->
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                                    .iosPressClickable { previewTerminalRef = ref }
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                            ) {
                                Icon(
                                    imageVector = Icons.Outlined.Terminal,
                                    contentDescription = null,
                                    tint = colors.inkSecondary,
                                    modifier = Modifier.size(12.dp),
                                )
                                Text(
                                    text = ref.name,
                                    fontSize = 11.5.sp,
                                    color = colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.widthIn(max = 180.dp),
                                )
                            }
                        }
                    }
                }
                if (userText.isNotEmpty() || userAtts.isNotEmpty() || run.quote != null) {
                Column(
                    modifier = Modifier
                        .widthIn(max = 310.dp)
                        .clip(RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp, bottomStart = 18.dp, bottomEnd = 5.dp))
                        .background(colors.userBubbleBg)
                        .border(0.5.dp, colors.userBubbleBorder, RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp, bottomStart = 18.dp, bottomEnd = 5.dp))
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    run.quote?.let { q ->
                        QuotedMessageBanner(quote = q, isOnUserBubble = true)
                    }
                    if (userAtts.isNotEmpty()) {
                        MessageAttachmentsView(userAtts, device, spaceId, store, inverted = true)
                    }
                    if (userText.isNotEmpty()) {
                        CollapsibleUserBubbleContent(messageKey = run.id) {
                            MarkdownContentView(
                                text = userText,
                                isStreaming = false,
                                inverted = true,
                                spaceId = spaceId,
                                deviceId = device?.id,
                                imageLoader = store.imagePipeline.imageLoader,
                            )
                        }
                    }
                }
                }
                if (previewTerminalRef?.terminal != null) {
                    val ref = previewTerminalRef!!
                    val snippet = ref.terminal!!
                    AlertDialog(
                        onDismissRequest = { previewTerminalRef = null },
                        containerColor = colors.surface,
                        title = {
                            Text(
                                text = snippet.command ?: ref.name,
                                fontSize = 15.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                            )
                        },
                        text = {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                if (!snippet.cwd.isNullOrEmpty()) {
                                    Text(
                                        text = snippet.cwd,
                                        fontSize = 11.sp,
                                        fontFamily = MonoCodeFamily,
                                        color = colors.inkSecondary,
                                        maxLines = 2,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .heightIn(max = 260.dp)
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(colors.canvas)
                                        .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                                        .verticalScroll(rememberScrollState())
                                        .padding(10.dp),
                                ) {
                                    Text(
                                        text = snippet.text,
                                        fontSize = 11.5.sp,
                                        fontFamily = MonoCodeFamily,
                                        color = colors.inkPrimary,
                                    )
                                }
                            }
                        },
                        confirmButton = {
                            TextButton(onClick = { previewTerminalRef = null }) {
                                Text(L("关闭", "Close"), color = colors.inkPrimary)
                            }
                        },
                        dismissButton = {
                            TextButton(
                                onClick = {
                                    clipboard.setText(AnnotatedString(snippet.text))
                                    previewTerminalRef = null
                                },
                            ) {
                                Text(L("复制", "Copy"), color = colors.inkSecondary)
                            }
                        },
                    )
                }
                if (run.status != "sending" && run.status != "queued" && userText.isNotEmpty()) {
                    val showEdit = canEditSent && run.canEditSentMessage && onEditSent != null
                    if (onQuote != null || onForward != null || showEdit) {
                        val userQuote = MessageQuote(
                            runId = run.id,
                            role = "user",
                            author = "",
                            text = userText.take(240),
                        )
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            modifier = Modifier.padding(end = 4.dp),
                        ) {
                            if (onQuote != null) {
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            onQuote(userQuote)
                                        }
                                        .padding(4.dp),
                                ) {
                                    Icon(Icons.AutoMirrored.Outlined.Reply, contentDescription = L("引用回复", "Quote"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                                }
                            }
                            if (onForward != null) {
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            onForward(userQuote)
                                        }
                                        .padding(4.dp),
                                ) {
                                    Icon(Icons.AutoMirrored.Outlined.Forward, contentDescription = L("转发消息", "Forward"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                                }
                            }
                            if (showEdit) {
                                Box(
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .iosPressClickable {
                                            LeverHaptics.light(view)
                                            onEditSent?.invoke(run)
                                        }
                                        .padding(4.dp),
                                ) {
                                    Icon(Icons.Outlined.Edit, contentDescription = L("编辑重发", "Edit and resend"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                                }
                            }
                        }
                    }
                }
            }
        }

        // 2. Assistant Turn Output
        val allItems = loadedSteps ?: run.items.orEmpty()
        val hasInteractive = allItems.any { it.kind == "user" || it.kind == "question" }
        val nonEmptyOrdinary = allItems.filter { item ->
            when (item.kind) {
                "subagent" -> false
                "text", "reasoning" -> !item.text.isNullOrBlank()
                else -> true
            }
        }
        val lastOrdinary = nonEmptyOrdinary.lastOrNull()
        val shouldFoldCommentary = run.status == "completed" &&
            !hasInteractive &&
            lastOrdinary?.kind == "text" &&
            (nonEmptyOrdinary.size > 1 || (run.stepCount ?: 0) > 0)
        val stepItems = if (shouldFoldCommentary) {
            nonEmptyOrdinary.filterIndexed { idx, item ->
                if (idx == nonEmptyOrdinary.lastIndex) {
                    false
                } else if (item.kind == "text") {
                    !item.isRetainedCompletedText(run.continued == true)
                } else {
                    true
                }
            }
        } else {
            allItems.filter { it.kind != "text" && it.kind != "user" }
        }
        val textItems = if (shouldFoldCommentary) {
            nonEmptyOrdinary.filterIndexed { idx, item ->
                item.kind == "text" && (idx == nonEmptyOrdinary.lastIndex || item.isRetainedCompletedText(run.continued == true))
            }
        } else {
            allItems.filter { it.kind == "text" && !it.text.isNullOrBlank() }
        }
        val totalStepCount = maxOf(run.stepCount ?: 0, stepItems.size)
        val diff = run.resolvedDiff

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(end = 6.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            // Status / Model / Live Ticking Timing Header
            RunStatusHeader(run = run, isActive = isActive)

            // Collapsible Tool & Thinking Steps (Two-stage lazy hydration)
            if (totalStepCount > 0) {
                var expanded by remember(run.id) { mutableStateOf(false) }
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairline, RoundedCornerShape(12.dp)),
                ) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                expanded = !expanded
                                if (expanded && loadedSteps == null && device != null) {
                                    store.loadRunSteps(device.id, run.id)
                                }
                            }
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.SpaceBetween,
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            Icon(
                                imageVector = Icons.Outlined.Psychology,
                                contentDescription = null,
                                tint = colors.inkSecondary,
                                modifier = Modifier.size(15.dp),
                            )
                            Text(
                                text = if (isActive) {
                                    L("执行步骤 · $totalStepCount 步", "Steps · $totalStepCount")
                                } else {
                                    L("已执行 $totalStepCount 个步骤", if (totalStepCount == 1) "1 step" else "$totalStepCount steps")
                                },
                                style = MaterialTheme.typography.labelMedium,
                                color = colors.inkSecondary,
                            )
                        }
                        if (isLoadingSteps) {
                            CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = colors.inkTertiary)
                        } else {
                            Icon(
                                imageVector = if (expanded) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore,
                                contentDescription = null,
                                tint = colors.inkTertiary,
                                modifier = Modifier.size(17.dp),
                            )
                        }
                    }

                    AnimatedVisibility(visible = expanded) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(start = 12.dp, end = 12.dp, bottom = 10.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
                            if (stepItems.isEmpty() && isLoadingSteps) {
                                Text(L("正在加载步骤详情…", "Loading step details…"), style = MaterialTheme.typography.bodySmall, color = colors.inkTertiary)
                            } else {
                                stepItems.forEach { step ->
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(colors.surfaceInset)
                                            .padding(horizontal = 9.dp, vertical = 6.dp),
                                        verticalArrangement = Arrangement.spacedBy(2.dp),
                                    ) {
                                        Text(
                                            text = step.title?.takeIf { it.isNotBlank() } ?: step.kind,
                                            fontSize = 12.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = colors.inkPrimary,
                                        )
                                        val body = step.displayText.trim()
                                        if (body.isNotEmpty()) {
                                            Text(
                                                text = body.take(400),
                                                fontFamily = MonoCodeFamily,
                                                fontSize = 11.5.sp,
                                                color = colors.inkSecondary,
                                                maxLines = 6,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }

            // Streaming / Completed Markdown Answer Body
            val parentMedia = LocalChatMediaContext.current
            val runMedia = remember(parentMedia, run.id) {
                parentMedia?.copy(runId = run.id)
            }
            CompositionLocalProvider(LocalChatMediaContext provides runMedia) {
                textItems.forEach { item ->
                    MarkdownContentView(
                        text = item.text.orEmpty(),
                        isStreaming = isActive,
                        inverted = false,
                        spaceId = spaceId,
                        deviceId = device?.id,
                        imageLoader = store.imagePipeline.imageLoader,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }

            // Error notice
            run.error?.takeIf { it.isNotBlank() }?.let { err ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(colors.unreadRedSoft)
                        .border(0.5.dp, colors.unreadRed.copy(alpha = 0.35f), RoundedCornerShape(10.dp))
                        .padding(horizontal = 12.dp, vertical = 9.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.Top,
                ) {
                    Icon(Icons.Outlined.ErrorOutline, contentDescription = null, tint = colors.unreadRed, modifier = Modifier.size(16.dp))
                    Text(err, style = MaterialTheme.typography.bodySmall, color = colors.unreadRed)
                }
            }

            if (run.status == "failed" && !run.autoRetryAt.isNullOrBlank() && onCancelAutoRetry != null) {
                AutoRetryNoticeBar(
                    run = run,
                    onCancel = { onCancelAutoRetry(run) },
                )
            }

            val runNotifications = run.notifications.orEmpty()
            if (runNotifications.isNotEmpty()) {
                RunNotificationsListView(
                    items = runNotifications,
                    highlightedNoticeId = highlightedNoticeId,
                    onCopy = { content ->
                        clipboard.setText(AnnotatedString(content))
                        store.showBanner(L("已复制通知内容", "Notification copied"))
                    },
                )
            }

            val createdTopics = run.createdTopics.orEmpty()
            if (createdTopics.isNotEmpty()) {
                CreatedTopicsListView(
                    items = createdTopics,
                    onOpenTopic = onOpenCreatedTopic,
                )
            }

            // Interactive Pending / Answered Approval & Question Cards
            requests.forEach { req ->
                InteractiveRequestCard(
                    request = req,
                    onSubmitAnswer = { answer, allowRun ->
                        val dev = device ?: return@InteractiveRequestCard
                        store.answerRequest(
                            deviceId = dev.id,
                            chatId = run.chatId.orEmpty(),
                            isPrivate = run.isPrivate,
                            request = req,
                            answer = answer,
                            allowRun = allowRun,
                        )
                    },
                    onCancelTimeout = if (device != null && !run.chatId.isNullOrEmpty()) {
                        {
                            store.cancelRequestTimeout(
                                deviceId = device.id,
                                chatId = run.chatId,
                                isPrivate = run.isPrivate,
                                request = req,
                            )
                        }
                    } else {
                        null
                    },
                    onClarify = onClarifyRequest?.let { handler ->
                        { question -> handler(req, question) }
                    },
                )
            }

            // Footer: Clickable DiffSummaryBadge + Copy + Run Actions (Stop / Pause / Resume / Retry)
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (diff != null) {
                    val (fileCount, adds, dels) = diff
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                        modifier = Modifier
                            .clip(RoundedCornerShape(9.dp))
                            .background(colors.surface)
                            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(9.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenChanges(run)
                            }
                            .padding(horizontal = 9.dp, vertical = 5.dp),
                    ) {
                        Icon(Icons.Outlined.Difference, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(13.dp))
                        Text(L("$fileCount 文件", if (fileCount == 1) "1 file" else "$fileCount files"), fontSize = 11.5.sp, color = colors.inkSecondary)
                        if (adds > 0) Text("+$adds", fontSize = 11.5.sp, fontFamily = MonoCodeFamily, color = colors.runningEmerald)
                        if (dels > 0) Text("-$dels", fontSize = 11.5.sp, fontFamily = MonoCodeFamily, color = colors.unreadRed)
                    }
                }

                if (textItems.isNotEmpty()) {
                    val replyFullText = textItems.joinToString("\n\n") { it.text.orEmpty() }.trim()
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                clipboard.setText(AnnotatedString(replyFullText))
                                store.showBanner(L("已复制回复内容", "Reply copied"))
                            }
                            .padding(horizontal = 6.dp, vertical = 4.dp),
                    ) {
                        Icon(Icons.Outlined.ContentCopy, contentDescription = L("复制", "Copy"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                    }
                    if (!isActive && run.status != "queued" && replyFullText.isNotEmpty()) {
                        val assistantQuote = MessageQuote(
                            runId = run.id,
                            role = "assistant",
                            author = agentName,
                            text = replyFullText.take(240),
                        )
                        if (onQuote != null) {
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        onQuote(assistantQuote)
                                    }
                                    .padding(horizontal = 6.dp, vertical = 4.dp),
                            ) {
                                Icon(Icons.AutoMirrored.Outlined.Reply, contentDescription = L("引用回复", "Quote reply"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                            }
                        }
                        if (onForward != null) {
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .iosPressClickable {
                                        LeverHaptics.light(view)
                                        onForward(assistantQuote)
                                    }
                                    .padding(horizontal = 6.dp, vertical = 4.dp),
                            ) {
                                Icon(Icons.AutoMirrored.Outlined.Forward, contentDescription = L("转发回复", "Forward reply"), tint = colors.inkTertiary, modifier = Modifier.size(14.dp))
                            }
                        }
                    }
                }

                if (!isActive && run.status == "completed" && run.superseded != true && onFork != null) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onFork(run)
                            }
                            .padding(horizontal = 6.dp, vertical = 4.dp),
                    ) {
                        Icon(
                            Icons.AutoMirrored.Outlined.CallSplit,
                            contentDescription = L("从此处开启新话题", "Fork new topic from here"),
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(14.dp),
                        )
                    }
                }

                Spacer(Modifier.weight(1f))

                if (device != null && !run.chatId.isNullOrEmpty()) {
                    if (isActive) {
                        if (run.status == "unknown") {
                            SmallActionPill(L("标记已停止", "Mark Stopped"), colors.inkPrimary, colors.surfacePill) {
                                LeverHaptics.confirm(view)
                                store.sendRunAction("resolve_unknown", device.id, run.chatId, run.isPrivate, run.id)
                            }
                        } else {
                            if (run.canPause == true && run.pauseRequested != true) {
                                SmallActionPill(L("暂停", "Pause"), colors.inkSecondary, colors.surfaceInset) {
                                    store.sendRunAction("pause", device.id, run.chatId, run.isPrivate, run.id)
                                }
                            }
                            SmallActionPill(L("停止", "Stop"), colors.unreadRed, colors.unreadRedSoft) {
                                LeverHaptics.reject(view)
                                store.sendRunAction("stop", device.id, run.chatId, run.isPrivate, run.id)
                            }
                        }
                    } else if (run.status == "paused" || run.status == "interrupted") {
                        SmallActionPill(L("继续", "Resume"), colors.inkPrimary, colors.surfacePill) {
                            store.sendRunAction("resume", device.id, run.chatId, run.isPrivate, run.id)
                        }
                    } else if (run.status == "failed") {
                        SmallActionPill(L("重试", "Retry"), colors.inkPrimary, colors.surfacePill) {
                            store.sendRunAction("retry", device.id, run.chatId, run.isPrivate, run.id)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun RunStatusHeader(run: ArchiveRecord, isActive: Boolean) {
    val colors = LeverTheme.colors
    val timing = remember(run.startedAt, run.createdAt, run.finishedAt, run.updatedAt, run.status) {
        run.resolvedRunTiming()
    }
    var nowSec by remember { mutableLongStateOf(Instant.now().epochSecond) }
    LaunchedEffect(timing?.isTicking) {
        if (timing?.isTicking == true) {
            while (true) {
                nowSec = Instant.now().epochSecond
                delay(1000L)
            }
        }
    }
    val durationLabel = remember(timing, nowSec) {
        timing?.let {
            val endSec = it.end?.epochSecond ?: nowSec
            LeverDuration.format((endSec - it.start.epochSecond).coerceAtLeast(0L).toDouble())
        }
    }

    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        val statusColor = when (run.status) {
            "waiting_user" -> colors.approvalAmber
            "starting", "running" -> colors.runningEmerald
            "failed" -> colors.unreadRed
            else -> colors.inkTertiary
        }
        if (isActive || run.status == "failed" || run.status == "paused") {
            Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(statusColor))
            Text(
                text = runStatusLabel(run.status),
                fontSize = 11.5.sp,
                fontWeight = FontWeight.Medium,
                color = statusColor,
            )
        }
        run.model?.takeIf { it.isNotBlank() }?.let { model ->
            Text(
                text = compactModelDisplayName(model),
                fontSize = 11.5.sp,
                color = colors.inkTertiary,
            )
        }
        if (!durationLabel.isNullOrEmpty()) {
            Text(
                text = "· $durationLabel",
                fontSize = 11.5.sp,
                color = colors.inkTertiary,
                style = TabularNumberStyle,
            )
        }
    }
}

@Composable
fun InteractiveRequestCard(
    request: ArchiveRecord,
    onSubmitAnswer: (answer: RequestAnswer?, allowRun: Boolean) -> Unit,
    onCancelTimeout: (() -> Unit)? = null,
    onClarify: (suspend (String) -> Result<ArchiveRecord>)? = null,
    disabled: Boolean = false,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    val isPending = request.status == "pending"
    val isQuestion = request.type == "question" || !request.questions.isNullOrEmpty()
    var clarifyOpen by remember(request.id) { mutableStateOf(false) }
    var clarifyDraft by remember(request.id) { mutableStateOf("") }
    var clarifying by remember(request.id) { mutableStateOf(false) }
    var clarifyError by remember(request.id) { mutableStateOf<String?>(null) }
    var timeoutCancelled by remember(request.id, request.expiresAt) { mutableStateOf(false) }
    val expiresSec = remember(request.expiresAt) { LeverDate.timestamp(request.expiresAt) }
    var nowSec by remember(request.id, request.expiresAt) { mutableLongStateOf(System.currentTimeMillis() / 1000L) }
    LaunchedEffect(isPending, expiresSec, timeoutCancelled) {
        if (isPending && expiresSec > 0.0 && !timeoutCancelled) {
            while (true) {
                nowSec = System.currentTimeMillis() / 1000L
                delay(1000L)
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(if (isPending) colors.surface else colors.surfaceElevated)
            .border(
                width = if (isPending) 1.dp else 0.5.dp,
                color = if (isPending) colors.approvalAmber.copy(alpha = 0.55f) else colors.hairline,
                shape = RoundedCornerShape(14.dp),
            )
            .padding(13.dp),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(
                    imageVector = if (isQuestion) Icons.AutoMirrored.Outlined.HelpOutline else Icons.Outlined.VerifiedUser,
                    contentDescription = null,
                    tint = if (isPending) colors.approvalAmber else colors.inkTertiary,
                    modifier = Modifier.size(16.dp),
                )
                Text(
                    text = request.title?.takeIf { it.isNotBlank() } ?: if (isQuestion) L("等待回答", "Question") else L("等待审批", "Approval Required"),
                    style = MaterialTheme.typography.titleSmall,
                    color = colors.inkPrimary,
                )
            }
            Text(
                text = if (isPending) L("待处理", "Pending") else L("已处理", "Resolved"),
                fontSize = 11.sp,
                fontWeight = FontWeight.Medium,
                color = if (isPending) colors.approvalAmber else colors.inkTertiary,
            )
        }

        if (isPending && expiresSec > 0.0 && !timeoutCancelled) {
            val remaining = (expiresSec.toLong() - nowSec).coerceAtLeast(0L)
            if (remaining > 0L) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(8.dp))
                        .background(colors.approvalAmberSoft)
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    Text(
                        text = L("将在 ${remaining} 秒后按推荐自动继续", "Auto-continuing with recommended in ${remaining}s"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.approvalAmber,
                        style = TabularNumberStyle,
                        modifier = Modifier.weight(1f),
                    )
                    if (onCancelTimeout != null) {
                        Text(
                            text = L("取消倒计时", "Cancel Timer"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                            modifier = Modifier.iosPressClickable {
                                LeverHaptics.light(view)
                                timeoutCancelled = true
                                onCancelTimeout()
                            },
                        )
                    }
                }
            }
        }

        request.text?.takeIf { it.isNotBlank() }?.let { detail ->
            Text(
                text = detail,
                fontFamily = MonoCodeFamily,
                fontSize = 12.sp,
                color = colors.inkSecondary,
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(8.dp))
                    .background(colors.surfaceInset)
                    .padding(9.dp),
            )
        }

        val clarifications = request.clarifications.orEmpty()
        if (clarifications.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(9.dp))
                    .background(colors.surfaceInset)
                    .border(0.5.dp, colors.hairline, RoundedCornerShape(9.dp))
                    .padding(9.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                clarifications.forEach { item ->
                    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = L("追问：${item.question}", "Q: ${item.question}"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = colors.inkPrimary,
                        )
                        when (item.status) {
                            "pending" -> Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                CircularProgressIndicator(modifier = Modifier.size(12.dp), strokeWidth = 1.5.dp, color = colors.inkTertiary)
                                Text(L("正在解释…", "Explaining…"), fontSize = 12.sp, color = colors.inkTertiary)
                            }
                            "failed" -> Text(
                                text = item.error?.takeIf { it.isNotBlank() } ?: L("追问失败", "Clarification failed"),
                                fontSize = 12.sp,
                                color = colors.unreadRed,
                            )
                            else -> item.answer?.takeIf { it.isNotBlank() }?.let { ans ->
                                Text(ans, fontSize = 12.5.sp, color = colors.inkSecondary)
                            }
                        }
                    }
                }
            }
        }

        if (!isPending || disabled) return@Column

        if (isQuestion && !request.questions.isNullOrEmpty()) {
            val answersMap = remember(request.id) { mutableStateMapOf<String, MutableList<String>>() }
            val customInputs = remember(request.id) { mutableStateMapOf<String, String>() }

            request.questions.forEach { q ->
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text(q.text, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Medium, color = colors.inkPrimary)
                    q.options.orEmpty().forEach { opt ->
                        val selectedList = answersMap.getOrPut(q.id) { mutableListOf() }
                        val selected = opt.displayName in selectedList || opt.id in selectedList
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(if (selected) colors.userBubbleBg else colors.surfaceInset)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    val list = answersMap.getOrPut(q.id) { mutableListOf() }
                                    if (q.multiple == true) {
                                        if (opt.displayName in list) list.remove(opt.displayName) else list.add(opt.displayName)
                                    } else {
                                        list.clear()
                                        list.add(opt.displayName)
                                    }
                                    answersMap[q.id] = list.toMutableList()
                                }
                                .padding(horizontal = 11.dp, vertical = 9.dp),
                        ) {
                            Text(
                                text = opt.displayName,
                                fontSize = 13.5.sp,
                                color = if (selected) colors.userBubbleInk else colors.inkPrimary,
                                modifier = Modifier.weight(1f),
                            )
                            if (opt.recommended == true) {
                                Text(
                                    text = L("推荐", "Recommended"),
                                    fontSize = 10.5.sp,
                                    color = if (selected) colors.userBubbleInk.copy(alpha = 0.8f) else colors.inkTertiary,
                                )
                            }
                        }
                    }
                    if (q.allowsCustom) {
                        OutlinedTextField(
                            value = customInputs[q.id].orEmpty(),
                            onValueChange = { customInputs[q.id] = it },
                            placeholder = { Text(q.placeholder ?: L("或输入自定义回答…", "Or type a custom answer…"), color = colors.inkTertiary) },
                            singleLine = true,
                            shape = RoundedCornerShape(10.dp),
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            }

            Box(
                contentAlignment = Alignment.Center,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(42.dp)
                    .clip(RoundedCornerShape(11.dp))
                    .background(colors.userBubbleBg)
                    .iosPressClickable {
                        LeverHaptics.confirm(view)
                        val finalMap = mutableMapOf<String, List<String>>()
                        request.questions.forEach { q ->
                            val picked = answersMap[q.id].orEmpty().toMutableList()
                            customInputs[q.id]?.trim()?.takeIf { it.isNotEmpty() }?.let { picked.add(it) }
                            if (picked.isNotEmpty()) finalMap[q.id] = picked
                        }
                        onSubmitAnswer(RequestAnswer(allow = true, answers = finalMap), false)
                    },
            ) {
                Text(L("提交回答", "Submit Answer"), color = colors.userBubbleInk, fontWeight = FontWeight.SemiBold, fontSize = 14.sp)
            }
        } else {
            // Approval request options or standard Allow / Deny
            val opts = request.options.orEmpty()
            if (opts.isNotEmpty()) {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    opts.forEach { opt ->
                        val isDeny = opt.allow == false
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(
                                    when {
                                        isDeny -> colors.unreadRedSoft
                                        opt.recommended == true -> colors.userBubbleBg
                                        else -> colors.surfaceInset
                                    },
                                )
                                .iosPressClickable {
                                    if (isDeny) LeverHaptics.reject(view) else LeverHaptics.confirm(view)
                                    onSubmitAnswer(RequestAnswer(allow = opt.allow ?: true, optionId = opt.id), false)
                                }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                        ) {
                            Text(
                                text = opt.displayName,
                                fontSize = 13.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = when {
                                    isDeny -> colors.unreadRed
                                    opt.recommended == true -> colors.userBubbleInk
                                    else -> colors.inkPrimary
                                },
                            )
                        }
                    }
                }
            } else {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .height(40.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.unreadRedSoft)
                            .iosPressClickable {
                                LeverHaptics.reject(view)
                                onSubmitAnswer(RequestAnswer(allow = false), false)
                            },
                    ) {
                        Text(L("拒绝", "Deny"), color = colors.unreadRed, fontWeight = FontWeight.Medium, fontSize = 14.sp)
                    }
                    Box(
                        contentAlignment = Alignment.Center,
                        modifier = Modifier
                            .weight(1f)
                            .height(40.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(colors.userBubbleBg)
                            .iosPressClickable {
                                LeverHaptics.confirm(view)
                                onSubmitAnswer(RequestAnswer(allow = true), false)
                            },
                    ) {
                        Text(L("允许", "Allow"), color = colors.userBubbleInk, fontWeight = FontWeight.SemiBold, fontSize = 14.sp)
                    }
                }
            }

            if (clarifyOpen && onClarify != null) {
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier.fillMaxWidth(),
                    ) {
                        OutlinedTextField(
                            value = clarifyDraft,
                            onValueChange = {
                                clarifyDraft = it
                                clarifyError = null
                            },
                            placeholder = { Text(L("先追问风险或细节…", "Ask about risk or details…"), fontSize = 13.sp, color = colors.inkTertiary) },
                            singleLine = true,
                            enabled = !clarifying,
                            shape = RoundedCornerShape(10.dp),
                            modifier = Modifier.weight(1f),
                        )
                        val canAsk = clarifyDraft.trim().isNotEmpty() && !clarifying
                        Box(
                            contentAlignment = Alignment.Center,
                            modifier = Modifier
                                .size(38.dp)
                                .clip(CircleShape)
                                .background(if (canAsk) colors.userBubbleBg else colors.surfaceInset)
                                .iosPressClickable(enabled = canAsk) {
                                    val q = clarifyDraft.trim()
                                    LeverHaptics.light(view)
                                    clarifying = true
                                    clarifyError = null
                                    scope.launch {
                                        onClarify(q)
                                            .onSuccess {
                                                clarifyDraft = ""
                                                clarifying = false
                                            }
                                            .onFailure { err ->
                                                clarifyError = err.message ?: L("追问失败", "Clarification failed")
                                                clarifying = false
                                            }
                                    }
                                },
                        ) {
                            if (clarifying) {
                                CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 1.8.dp, color = colors.userBubbleInk)
                            } else {
                                Icon(
                                    Icons.AutoMirrored.Outlined.Send,
                                    contentDescription = L("发送追问", "Send question"),
                                    tint = if (canAsk) colors.userBubbleInk else colors.inkTertiary,
                                    modifier = Modifier.size(16.dp),
                                )
                            }
                        }
                    }
                    clarifyError?.let { err ->
                        Text(err, fontSize = 11.5.sp, color = colors.unreadRed)
                    }
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                if (onClarify != null) {
                    Text(
                        text = if (clarifyOpen) L("收起追问", "Hide Question") else L("先追问再决定", "Ask Before Deciding"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                clarifyOpen = !clarifyOpen
                            }
                            .padding(vertical = 2.dp),
                    )
                } else {
                    Spacer(Modifier.width(1.dp))
                }
                if (!request.runId.isNullOrEmpty()) {
                    Text(
                        text = L("允许本轮所有后续审批", "Allow all remaining in this run"),
                        fontSize = 12.sp,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .iosPressClickable {
                                LeverHaptics.confirm(view)
                                onSubmitAnswer(null, true)
                            }
                            .padding(vertical = 2.dp),
                    )
                }
            }
        }
    }
}

@Composable
fun TopicTimelineCard(
    topic: TopicSummary,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    val statusColor = when (topic.status) {
        "approval" -> colors.approvalAmber
        "running", "sending" -> colors.runningEmerald
        "failed" -> colors.unreadRed
        else -> colors.inkTertiary
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(
                width = if (topic.status == "approval") 1.dp else 0.5.dp,
                color = if (topic.status == "approval") colors.approvalAmber.copy(alpha = 0.5f) else colors.hairline,
                shape = RoundedCornerShape(14.dp),
            )
            .iosPressClickable { onClick() }
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                modifier = Modifier.weight(1f),
            ) {
                Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(statusColor))
                Text(
                    text = topic.title,
                    style = MaterialTheme.typography.titleSmall,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (topic.isPinned) {
                    Icon(Icons.Outlined.PushPin, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(12.dp))
                }
                if (topic.isUnread) {
                    Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(colors.unreadRed))
                }
                Text(
                    text = L("${topic.replyCount} 条", if (topic.replyCount == 1) "1 reply" else "${topic.replyCount} replies"),
                    fontSize = 11.5.sp,
                    color = colors.inkTertiary,
                    style = TabularNumberStyle,
                )
                Icon(Icons.Outlined.ChevronRight, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(16.dp))
            }
        }

        if (topic.previewLines.isNotEmpty()) {
            topic.previewLines.takeLast(2).forEach { line ->
                Text(
                    text = (if (line.isUser) L("你：", "You: ") else "") + line.text,
                    style = MaterialTheme.typography.bodySmall,
                    color = colors.inkSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        } else if (topic.latestReplyText.isNotBlank()) {
            Text(
                text = topic.latestReplyText,
                style = MaterialTheme.typography.bodySmall,
                color = colors.inkSecondary,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (topic.evidences.isNotEmpty()) {
            SessionEvidenceCompactRow(evidences = topic.evidences, maxVisible = 3)
        }
    }
}

@Composable
fun RunNotificationsListView(
    items: List<PeerScriptNotification>,
    highlightedNoticeId: String? = null,
    onCopy: (String) -> Unit,
) {
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        items.forEachIndexed { idx, notice ->
            key(notice.id.ifBlank { "notice-$idx" }) {
                RunNotificationCardView(
                    notice = notice,
                    highlighted = !highlightedNoticeId.isNullOrBlank() && highlightedNoticeId == notice.id,
                    onCopy = onCopy,
                )
            }
        }
    }
}

@Composable
private fun RunNotificationCardView(
    notice: PeerScriptNotification,
    highlighted: Boolean,
    onCopy: (String) -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val body = notice.body.orEmpty().trim()
    val title = notice.title.trim().ifEmpty {
        if (notice.severity == "error") L("告警通知", "Alert") else L("任务通知", "Notification")
    }
    val isError = notice.severity == "error"
    val isLong = body.isNotEmpty() && (body.length > 240 || body.count { it == '\n' } >= 4)
    var expanded by remember(notice.id) { mutableStateOf(!isLong || highlighted) }
    LaunchedEffect(highlighted) {
        if (highlighted) expanded = true
    }

    val borderColor = when {
        isError -> colors.unreadRed.copy(alpha = 0.35f)
        highlighted -> colors.hairlineStrong
        else -> colors.hairline
    }
    val iconTint = if (isError) colors.unreadRed else colors.inkSecondary
    val iconBg = if (isError) colors.unreadRedSoft else colors.surfaceInset
    val copyPayload = body.ifEmpty { title }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(colors.surface)
            .border(0.5.dp, borderColor, RoundedCornerShape(12.dp))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .padding(top = 1.dp)
                    .size(24.dp)
                    .clip(RoundedCornerShape(7.dp))
                    .background(iconBg),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    imageVector = if (isError) Icons.Outlined.ErrorOutline else Icons.Outlined.Notifications,
                    contentDescription = null,
                    tint = iconTint,
                    modifier = Modifier.size(14.dp),
                )
            }
            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = if (isError) L("告警", "Alert") else L("通知", "Notification"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = if (isError) colors.unreadRed else colors.inkTertiary,
                )
                Text(
                    text = title,
                    fontSize = 13.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    lineHeight = 18.sp,
                )
            }
            if (copyPayload.isNotEmpty()) {
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onCopy(copyPayload)
                        }
                        .padding(horizontal = 6.dp, vertical = 4.dp),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.ContentCopy,
                        contentDescription = L("复制", "Copy"),
                        tint = colors.inkTertiary,
                        modifier = Modifier.size(14.dp),
                    )
                }
            }
        }

        if (body.isNotEmpty()) {
            if (expanded || !isLong) {
                SelectionContainer {
                    Text(
                        text = body,
                        fontSize = 13.sp,
                        lineHeight = 19.sp,
                        color = colors.inkSecondary,
                    )
                }
            } else {
                Text(
                    text = body,
                    fontSize = 13.sp,
                    lineHeight = 19.sp,
                    color = colors.inkSecondary,
                    maxLines = 3,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier
                        .fillMaxWidth()
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            expanded = true
                        },
                )
            }

            if (isLong) {
                Row(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            expanded = !expanded
                        }
                        .padding(vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = if (expanded) L("收起", "Collapse") else L("展开全文", "Show full"),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                    )
                    Icon(
                        imageVector = if (expanded) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore,
                        contentDescription = null,
                        tint = colors.inkTertiary,
                        modifier = Modifier.size(15.dp),
                    )
                }
            }
        }
    }
}

@Composable
fun CreatedTopicsListView(
    items: List<CreatedTopicRef>,
    onOpenTopic: ((CreatedTopicRef) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        items.forEach { item ->
            key(item.stableId) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(12.dp))
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onOpenTopic?.invoke(item)
                        }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(30.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = Icons.Outlined.Forum,
                            contentDescription = null,
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(16.dp),
                        )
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
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Text(
                            text = L("已创建话题", "Topic created"),
                            fontSize = 11.sp,
                            color = colors.inkTertiary,
                        )
                    }
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(2.dp),
                    ) {
                        Text(
                            text = L("打开", "Open"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                        )
                        Icon(
                            imageVector = Icons.Outlined.ChevronRight,
                            contentDescription = null,
                            tint = colors.inkTertiary,
                            modifier = Modifier.size(15.dp),
                        )
                    }
                }
            }
        }
    }
}

@Composable
fun TopicOpeningCardView(
    opening: TopicOpening,
    spaceId: String?,
    deviceId: String?,
    store: LeverStore,
    onOpenOrigin: ((TopicOpening) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val brief = opening.trimmedBrief
    if (brief.isEmpty()) return
    val colors = LeverTheme.colors
    val view = LocalView.current
    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surfaceElevated)
            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(14.dp))
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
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
                    text = L("话题摘要", "Topic Brief"),
                    fontSize = 12.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkSecondary,
                )
            }
            if (!opening.originSessionId.isNullOrBlank() && onOpenOrigin != null) {
                Row(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onOpenOrigin(opening)
                        }
                        .padding(horizontal = 8.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Outlined.Undo,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(12.dp),
                    )
                    Text(
                        text = L("回到来源", "Back to Origin"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                    )
                }
            }
        }
        MarkdownContentView(
            text = brief,
            isStreaming = false,
            inverted = false,
            spaceId = spaceId,
            deviceId = deviceId,
            imageLoader = store.imagePipeline.imageLoader,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
fun InheritedContextCardView(
    handoff: SessionHandoff,
    sessionId: String,
    deviceId: String,
    agentName: String,
    hasOwnRuns: Boolean,
    store: LeverStore,
    onOpenOrigin: ((SessionHandoff) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()
    var expanded by remember(sessionId) { mutableStateOf(false) }
    var loading by remember(sessionId) { mutableStateOf(false) }
    var loadError by remember(sessionId) { mutableStateOf<String?>(null) }
    var inherited by remember(sessionId) { mutableStateOf<InheritedRunsResponse?>(null) }

    val turnCount = handoff.turnCount ?: inherited?.total ?: 0
    val heading = if (turnCount > 0) {
        L("已继承 $turnCount 轮上下文", if (turnCount == 1) "Inherited 1 turn of context" else "Inherited $turnCount turns of context")
    } else {
        L("已继承上游上下文", "Inherited prior context")
    }
    val modeLabel = when (handoff.mode) {
        "native" -> L("原生继承", "Native")
        "handoff" -> L("记录交接", "Handoff")
        else -> null
    }

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(12.dp))
                .background(colors.surfaceElevated)
                .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(12.dp)),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            expanded = !expanded
                            if (expanded && inherited == null && !loading) {
                                loading = true
                                loadError = null
                                scope.launch {
                                    store.fetchInheritedRuns(deviceId, sessionId)
                                        .onSuccess { inherited = it }
                                        .onFailure { loadError = it.message ?: L("加载失败", "Load failed") }
                                    loading = false
                                }
                            }
                        },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp),
                ) {
                    Icon(
                        imageVector = Icons.AutoMirrored.Outlined.KeyboardArrowRight,
                        contentDescription = null,
                        tint = colors.inkTertiary,
                        modifier = Modifier
                            .size(15.dp)
                            .rotate(if (expanded) 90f else 0f),
                    )
                    Icon(
                        imageVector = Icons.AutoMirrored.Outlined.CallSplit,
                        contentDescription = null,
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(13.dp),
                    )
                    Text(
                        text = heading,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (modeLabel != null) {
                        Text(
                            text = "· $modeLabel",
                            fontSize = 11.5.sp,
                            color = colors.inkTertiary,
                            maxLines = 1,
                        )
                    }
                }
                if (handoff.sessionId.isNotBlank() && onOpenOrigin != null) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenOrigin(handoff)
                            }
                            .padding(horizontal = 8.dp, vertical = 4.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Outlined.Undo,
                            contentDescription = null,
                            tint = colors.inkSecondary,
                            modifier = Modifier.size(11.5.dp),
                        )
                        Text(
                            text = L("原会话", "Source"),
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                        )
                    }
                }
            }

            AnimatedVisibility(visible = expanded) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .border(0.5.dp, colors.hairline)
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    when {
                        loading -> {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                CircularProgressIndicator(
                                    modifier = Modifier.size(13.dp),
                                    strokeWidth = 1.6.dp,
                                    color = colors.inkSecondary,
                                )
                                Text(L("正在加载上下文…", "Loading context…"), fontSize = 12.sp, color = colors.inkTertiary)
                            }
                        }
                        loadError != null -> {
                            Text(loadError.orEmpty(), fontSize = 12.sp, color = colors.unreadRed)
                        }
                        inherited != null -> {
                            val data = inherited!!
                            if (data.truncated == true) {
                                Text(
                                    text = L(
                                        "仅展示最近 ${data.runs.size} / ${data.total} 轮",
                                        "Showing latest ${data.runs.size} of ${data.total} turns",
                                    ),
                                    fontSize = 11.5.sp,
                                    color = colors.inkTertiary,
                                )
                            }
                            if (data.runs.isEmpty()) {
                                Text(L("暂无可展示的上游对话内容", "No prior dialogue to display"), fontSize = 12.sp, color = colors.inkTertiary)
                            } else {
                                data.runs.forEach { run ->
                                    val reply = run.items.orEmpty()
                                        .filter { it.kind == "text" }
                                        .mapNotNull { it.text?.trim() }
                                        .filter { it.isNotEmpty() }
                                        .joinToString("\n\n")
                                    Row(
                                        modifier = Modifier.fillMaxWidth(),
                                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                                    ) {
                                        Box(
                                            modifier = Modifier
                                                .width(2.dp)
                                                .fillMaxHeight()
                                                .background(colors.hairlineStrong),
                                        )
                                        Column(
                                            modifier = Modifier.weight(1f),
                                            verticalArrangement = Arrangement.spacedBy(6.dp),
                                        ) {
                                            if (run.input.isNotBlank()) {
                                                Text(
                                                    text = run.input,
                                                    fontSize = 13.sp,
                                                    color = colors.inkPrimary,
                                                    modifier = Modifier
                                                        .fillMaxWidth()
                                                        .clip(RoundedCornerShape(8.dp))
                                                        .background(colors.surfaceInset)
                                                        .padding(horizontal = 10.dp, vertical = 7.dp),
                                                )
                                            }
                                            if (reply.isNotEmpty()) {
                                                Text(agentName, fontSize = 11.sp, fontWeight = FontWeight.Medium, color = colors.inkTertiary)
                                                Text(reply, fontSize = 13.sp, color = colors.inkSecondary)
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        if (hasOwnRuns) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                HorizontalDivider(modifier = Modifier.weight(1f), thickness = 0.5.dp, color = colors.hairline)
                Text(L("从此处分叉", "Forked here"), fontSize = 11.sp, color = colors.inkTertiary)
                HorizontalDivider(modifier = Modifier.weight(1f), thickness = 0.5.dp, color = colors.hairline)
            }
        }
    }
}

@Composable
fun CollapsibleUserBubbleContent(
    messageKey: String,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val colors = LeverTheme.colors
    val density = LocalDensity.current
    val view = LocalView.current

    var expanded by remember(messageKey) { mutableStateOf(false) }
    val expandProgress by animateFloatAsState(
        targetValue = if (expanded) 1f else 0f,
        animationSpec = tween(durationMillis = 200),
        label = "userBubbleExpand",
    )

    // ~6 visible lines at 15sp * 1.48 lineHeight; require ~1.6+ extra lines before folding.
    val collapsedHeightPx = with(density) { 136.sp.roundToPx() }
    val overflowThresholdPx = with(density) { 172.sp.roundToPx() }
    val fadeHeightPx = with(density) { 56.sp.roundToPx() }
    val expandedGapPx = with(density) { 2.dp.roundToPx() }
    val minCollapsibleWidthPx = with(density) { 48.dp.roundToPx() }

    val pillFill = colors.userBubbleInk.copy(alpha = if (colors.isDark) 0.10f else 0.18f)
    val pillBorder = colors.userBubbleInk.copy(alpha = if (colors.isDark) 0.14f else 0.16f)
    val iconTint = colors.userBubbleInk.copy(alpha = if (colors.isDark) 0.84f else 0.92f)

    SubcomposeLayout(modifier = modifier.clipToBounds()) { constraints ->
        val contentConstraints = constraints.copy(
            minWidth = 0,
            minHeight = 0,
            maxHeight = Constraints.Infinity,
        )
        val contentPlaceables = subcompose("content", content).map {
            it.measure(contentConstraints)
        }
        val naturalWidth = contentPlaceables.maxOfOrNull { it.width } ?: 0
        val naturalHeight = contentPlaceables.maxOfOrNull { it.height } ?: 0
        val canCollapse = naturalHeight > overflowThresholdPx

        if (!canCollapse) {
            val width = naturalWidth.coerceIn(constraints.minWidth, constraints.maxWidth)
            val height = naturalHeight.coerceIn(constraints.minHeight, constraints.maxHeight)
            return@SubcomposeLayout layout(width, height) {
                contentPlaceables.forEach { it.placeRelative(0, 0) }
            }
        }

        val p = expandProgress.coerceIn(0f, 1f)
        val layoutWidth = maxOf(naturalWidth, minCollapsibleWidthPx)
            .coerceIn(constraints.minWidth, constraints.maxWidth)
        val collapsedH = collapsedHeightPx.coerceAtMost(naturalHeight)
        val viewportHeight = (collapsedH + (naturalHeight - collapsedH) * p).roundToInt()

        val toggleConstraints = Constraints(
            minWidth = 0,
            maxWidth = layoutWidth.coerceAtLeast(0),
            minHeight = 0,
            maxHeight = Constraints.Infinity,
        )
        val togglePlaceables = subcompose("toggle") {
            Box(
                modifier = Modifier
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        expanded = !expanded
                    }
                    .padding(start = 8.dp, top = if (expanded) 4.dp else 8.dp),
                contentAlignment = Alignment.BottomEnd,
            ) {
                Box(
                    modifier = Modifier
                        .size(width = 34.dp, height = 22.dp)
                        .clip(CircleShape)
                        .background(pillFill)
                        .border(0.5.dp, pillBorder, CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = Icons.Outlined.ExpandMore,
                        contentDescription = if (expanded) {
                            L("收起消息", "Collapse message")
                        } else {
                            L("展开完整消息", "Expand full message")
                        },
                        tint = iconTint,
                        modifier = Modifier
                            .size(15.dp)
                            .rotate(p * 180f),
                    )
                }
            }
        }.map { it.measure(toggleConstraints) }
        val toggleWidth = togglePlaceables.maxOfOrNull { it.width } ?: 0
        val toggleHeight = togglePlaceables.maxOfOrNull { it.height } ?: 0

        val footerExtra = ((expandedGapPx + toggleHeight) * p).roundToInt()
        val totalHeight = (viewportHeight + footerExtra)
            .coerceIn(constraints.minHeight, constraints.maxHeight)

        val fadeAlpha = (1f - p * 1.5f).coerceIn(0f, 1f)
        val fadeH = fadeHeightPx.coerceAtMost(totalHeight).coerceAtLeast(0)
        val fadePlaceables = if (fadeAlpha > 0.01f && layoutWidth > 0 && fadeH > 0) {
            subcompose("fade") {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(
                            Brush.verticalGradient(
                                0.0f to colors.userBubbleBg.copy(alpha = 0f),
                                0.42f to colors.userBubbleBg.copy(alpha = 0.45f * fadeAlpha),
                                0.78f to colors.userBubbleBg.copy(alpha = 0.88f * fadeAlpha),
                                1.0f to colors.userBubbleBg.copy(alpha = fadeAlpha),
                            ),
                        ),
                )
            }.map { it.measure(Constraints.fixed(layoutWidth, fadeH)) }
        } else {
            emptyList()
        }

        layout(layoutWidth, totalHeight) {
            contentPlaceables.forEach { it.placeRelative(0, 0) }
            fadePlaceables.forEach { it.placeRelative(0, (totalHeight - fadeH).coerceAtLeast(0)) }
            togglePlaceables.forEach {
                it.placeRelative(
                    x = (layoutWidth - toggleWidth).coerceAtLeast(0),
                    y = (totalHeight - toggleHeight).coerceAtLeast(0),
                )
            }
        }
    }
}

@Composable
private fun SmallActionPill(
    label: String,
    fg: Color,
    bg: Color,
    onClick: () -> Unit,
) {
    Text(
        text = label,
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        color = fg,
        modifier = Modifier
            .clip(RoundedCornerShape(9.dp))
            .background(bg)
            .iosPressClickable { onClick() }
            .padding(horizontal = 10.dp, vertical = 5.dp),
    )
}
