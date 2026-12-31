package app.lever.mobile.ui.chat

import android.provider.OpenableColumns
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.ui.platform.LocalContext
import app.lever.mobile.model.AttachmentRef
import java.io.File
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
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
import androidx.compose.foundation.text.BasicTextField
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
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.SubcomposeLayout
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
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
import java.time.ZoneId
import java.time.format.DateTimeFormatter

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
    backgroundTopics: List<TopicSummary> = emptyList(),
    onFork: ((ArchiveRecord) -> Unit)? = null,
    agentName: String = "",
    canEditSent: Boolean = false,
    onClarifyRequest: (suspend (ArchiveRecord, String) -> Result<ArchiveRecord>)? = null,
    onCancelAutoRetry: ((ArchiveRecord) -> Unit)? = null,
    onQuote: ((MessageQuote) -> Unit)? = null,
    onForward: ((MessageQuote) -> Unit)? = null,
    onEditSent: ((ArchiveRecord) -> Unit)? = null,
    highlightedNoticeId: String? = null,
    readOnly: Boolean = false,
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
        val receipts = run.delegationReceipts.orEmpty()
        val userText = if (receipts.any { it.subagentModel != null }) {
            receipts.joinToString("\n") { listOfNotNull(it.subagentModel ?: it.agentName, it.title, it.summary ?: it.error).joinToString(" · ") }
        } else run.text.orEmpty().trim()
        val userAtts = run.attachments.orEmpty()
        val terminalRefs = run.references.orEmpty().filter { it.kind == "terminalOutput" && it.terminal != null }
        val secretRefs = run.references.orEmpty().filter { it.kind == "secret" && it.secret != null }
        var previewTerminalRef by remember { mutableStateOf<MessageReference?>(null) }
        var inspectingSecretRef by remember { mutableStateOf<MessageReference?>(null) }
        val locallyRevokedSecretIds = remember(run.id) { mutableStateListOf<String>() }
        var revokingSecret by remember { mutableStateOf(false) }
        val secretScope = rememberCoroutineScope()
        if (userText.isNotEmpty() || userAtts.isNotEmpty() || terminalRefs.isNotEmpty() || secretRefs.isNotEmpty() || run.quote != null) {
            Column(
                modifier = Modifier.fillMaxWidth(),
                horizontalAlignment = Alignment.End,
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (secretRefs.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .widthIn(max = 310.dp)
                            .horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        secretRefs.forEach { ref ->
                            val sec = ref.secret!!
                            val isRevoked = sec.revoked == true || sec.id in locallyRevokedSecretIds
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(colors.surface)
                                    .border(0.5.dp, colors.hairline, RoundedCornerShape(10.dp))
                                    .iosPressClickable { inspectingSecretRef = ref }
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                            ) {
                                Icon(
                                    imageVector = if (sec.source == "1password") Icons.Outlined.Key else Icons.Outlined.Lock,
                                    contentDescription = null,
                                    tint = if (isRevoked) colors.inkTertiary else colors.inkSecondary,
                                    modifier = Modifier.size(12.dp),
                                )
                                Text(
                                    text = ref.name,
                                    fontSize = 11.5.sp,
                                    fontFamily = MonoCodeFamily,
                                    textDecoration = if (isRevoked) TextDecoration.LineThrough else null,
                                    color = if (isRevoked) colors.inkTertiary else colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.widthIn(max = 180.dp),
                                )
                            }
                        }
                    }
                }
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
                if (inspectingSecretRef?.secret != null) {
                    val ref = inspectingSecretRef!!
                    val sec = ref.secret!!
                    val isRevoked = sec.revoked == true || sec.id in locallyRevokedSecretIds
                    AlertDialog(
                        onDismissRequest = { if (!revokingSecret) inspectingSecretRef = null },
                        containerColor = colors.surface,
                        title = {
                            Text(
                                text = ref.name,
                                fontSize = 15.sp,
                                fontFamily = MonoCodeFamily,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                            )
                        },
                        text = {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                if (!sec.hint.isNullOrBlank()) {
                                    Text(
                                        text = sec.hint,
                                        fontSize = 12.sp,
                                        fontFamily = MonoCodeFamily,
                                        color = colors.inkSecondary,
                                    )
                                }
                                Text(
                                    text = if (isRevoked) {
                                        L("状态：已吊销", "Status: Revoked")
                                    } else if (sec.source == "1password") {
                                        L("来源：1Password · 24 小时私有临时文件", "Source: 1Password · 24h private file")
                                    } else {
                                        L("仅存于宿主机 0600 私有临时文件（最长 24 小时），不落盘聊天历史。", "Stored only in an owner-only 0600 file on the host (up to 24h); never persisted in chat history.")
                                    },
                                    fontSize = 12.sp,
                                    color = colors.inkTertiary,
                                )
                            }
                        },
                        confirmButton = {
                            val sid = run.sessionId.orEmpty()
                            if (!isRevoked && device != null && sid.isNotBlank()) {
                                TextButton(
                                    enabled = !revokingSecret,
                                    onClick = {
                                        revokingSecret = true
                                        secretScope.launch {
                                            val res = store.revokeSessionSecret(device.id, sid, sec.id)
                                            revokingSecret = false
                                            res.onSuccess {
                                                locallyRevokedSecretIds.add(sec.id)
                                                inspectingSecretRef = null
                                            }.onFailure { err ->
                                                store.showBanner(err.message ?: L("吊销失败", "Failed to revoke secret"))
                                            }
                                        }
                                    },
                                ) {
                                    Text(L("立即吊销", "Revoke now"), color = colors.unreadRed, fontWeight = FontWeight.SemiBold)
                                }
                            } else {
                                TextButton(onClick = { inspectingSecretRef = null }) {
                                    Text(L("关闭", "Close"), color = colors.inkPrimary)
                                }
                            }
                        },
                        dismissButton = if (!isRevoked && device != null && !run.sessionId.isNullOrBlank()) {
                            {
                                TextButton(enabled = !revokingSecret, onClick = { inspectingSecretRef = null }) {
                                    Text(L("关闭", "Close"), color = colors.inkSecondary)
                                }
                            }
                        } else null,
                    )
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
        val managedSubagents = run.subagentRuns.orEmpty()
        val deferredSteps = run.status == "completed" && (run.stepCount ?: 0) > 0
        val allItems = (if (deferredSteps && loadedSteps != null) loadedSteps else run.items.orEmpty()).filterNot {
            managedSubagents.isNotEmpty() && it.kind == "tool" && it.title?.contains("subagent_start") == true
        }
        val nativeSubagents = allItems.filter { it.kind == "subagent" }
        val unifiedSubagents = UnifiedSubagentEntry.buildAll(
            run = run,
            nativeItems = nativeSubagents,
            managedRuns = managedSubagents,
            requests = requests,
        )
        val anchoredSubagentIds = nativeSubagents.mapTo(mutableSetOf()) { it.id }
        val subagentsBeforeBody = unifiedSubagents.isNotEmpty() && !isActive && run.status != "waiting_user"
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
            allItems.filter { it.kind != "text" && it.kind != "user" && it.kind != "subagent" }
        }
        val textItems = if (shouldFoldCommentary) {
            nonEmptyOrdinary.filterIndexed { idx, item ->
                item.kind == "text" && (idx == nonEmptyOrdinary.lastIndex || item.isRetainedCompletedText(run.continued == true))
            }
        } else {
            allItems.filter { it.kind == "text" && !it.text.isNullOrBlank() }
        }
        val totalStepCount = maxOf(run.stepCount ?: 0, stepItems.size)
        val resolvedApprovals = requests.filter { req ->
            req.status != "pending" && !(req.type == "question" && !req.questions.isNullOrEmpty())
        }
        val visibleRequests = requests.filter { req ->
            val isResolvedApproval = req.status != "pending" && !(req.type == "question" && !req.questions.isNullOrEmpty())
            val isPendingAnchoredSubagent = req.status == "pending" && !req.subagentId.isNullOrBlank() && anchoredSubagentIds.contains(req.subagentId)
            !isResolvedApproval && !isPendingAnchoredSubagent
        }
        val diff = run.resolvedDiff

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(end = 6.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            // Status / Model / Live Ticking Timing Header
            RunStatusHeader(run = run, isActive = isActive)

            // Collapsible Tool, Thinking Steps & Resolved Approvals (Two-stage lazy hydration)
            if (totalStepCount > 0 || resolvedApprovals.isNotEmpty()) {
                var expanded by remember(run.id) { mutableStateOf(false) }
                val expectedSteps = run.stepCount ?: 0
                LaunchedEffect(expanded, deferredSteps, device?.id, run.id, expectedSteps, loadedSteps?.size) {
                    if (expanded && deferredSteps && device != null && expectedSteps > 0) {
                        val needsFetch = loadedSteps == null || !LeverStore.satisfiesExpectedSteps(loadedSteps, expectedSteps)
                        if (needsFetch) {
                            store.loadRunSteps(device.id, run.id, expectedSteps)
                        }
                    }
                }
                val summaryLabel = buildList {
                    if (totalStepCount > 0) {
                        add(
                            if (isActive) {
                                L("执行步骤 · $totalStepCount 步", "Steps · $totalStepCount")
                            } else if (resolvedApprovals.isEmpty()) {
                                L("已执行 $totalStepCount 个步骤", if (totalStepCount == 1) "1 step" else "$totalStepCount steps")
                            } else {
                                L("$totalStepCount 个步骤", if (totalStepCount == 1) "1 step" else "$totalStepCount steps")
                            },
                        )
                    }
                    if (resolvedApprovals.isNotEmpty()) {
                        val n = resolvedApprovals.size
                        add(L("$n 项审批", if (n == 1) "1 approval" else "$n approvals"))
                    }
                }.joinToString(" · ")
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
                                text = summaryLabel,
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
                            if (totalStepCount > 0) {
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
                                                text = listOfNotNull(step.title?.takeIf { it.isNotBlank() } ?: step.kind, step.subagent?.model).joinToString(" · "),
                                                fontSize = 12.sp,
                                                fontWeight = FontWeight.Medium,
                                                color = colors.inkPrimary,
                                            )
                                            val body = if (device != null && step.text.isNullOrEmpty() && step.detailIds?.singleOrNull() == step.id) {
                                                key(device.id, run.id, step.id) {
                                                    val output by produceState(initialValue = "…") {
                                                        value = store.loadToolOutput(device.id, run.id, step.id)?.trim()
                                                            ?: L("暂时无法加载输出", "Output unavailable")
                                                    }
                                                    output
                                                }
                                            } else step.displayText.trim()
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
                            resolvedApprovals.forEach { req ->
                                key(req.id) {
                                    var detailExpanded by remember(req.id) { mutableStateOf(false) }
                                    val detail = req.text?.trim().orEmpty()
                                    val clarifications = req.clarifications.orEmpty()
                                    val canExpandDetail = detail.length > 90 || detail.contains('\n') || clarifications.isNotEmpty()
                                    val (outcomeLabel, dotColor) = when {
                                        req.autoAnswered == true -> L("已超时按推荐继续", "Auto-continued") to colors.runningEmerald
                                        req.status == "answered" && req.answer?.allow == false -> L("已拒绝", "Declined") to colors.unreadRed
                                        req.status == "answered" -> L("已允许", "Allowed") to colors.runningEmerald
                                        req.status == "cancelled" -> L("已取消", "Cancelled") to colors.inkTertiary
                                        req.status == "expired" -> L("已过期", "Expired") to colors.inkTertiary
                                        else -> req.status.orEmpty() to colors.inkTertiary
                                    }
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(colors.surfaceInset)
                                            .then(
                                                if (canExpandDetail) {
                                                    Modifier.iosPressClickable {
                                                        LeverHaptics.light(view)
                                                        detailExpanded = !detailExpanded
                                                    }
                                                } else {
                                                    Modifier
                                                },
                                            )
                                            .padding(horizontal = 9.dp, vertical = 6.dp),
                                        verticalArrangement = Arrangement.spacedBy(3.dp),
                                    ) {
                                        Row(
                                            modifier = Modifier.fillMaxWidth(),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                                        ) {
                                            Box(
                                                modifier = Modifier
                                                    .size(6.dp)
                                                    .clip(CircleShape)
                                                    .background(dotColor),
                                            )
                                            Text(
                                                text = req.title?.takeIf { it.isNotBlank() } ?: L("请求审批命令", "Approval"),
                                                fontSize = 12.sp,
                                                fontWeight = FontWeight.Medium,
                                                color = colors.inkPrimary,
                                                maxLines = if (detailExpanded) Int.MAX_VALUE else 1,
                                                overflow = TextOverflow.Ellipsis,
                                                modifier = Modifier.weight(1f),
                                            )
                                            Text(
                                                text = outcomeLabel,
                                                fontSize = 11.sp,
                                                color = colors.inkTertiary,
                                                maxLines = 1,
                                            )
                                            if (canExpandDetail) {
                                                Icon(
                                                    imageVector = if (detailExpanded) Icons.Outlined.ExpandLess else Icons.Outlined.ExpandMore,
                                                    contentDescription = null,
                                                    tint = colors.inkTertiary,
                                                    modifier = Modifier.size(15.dp),
                                                )
                                            }
                                        }
                                        if (detail.isNotEmpty()) {
                                            Text(
                                                text = if (detailExpanded) detail else detail.take(240),
                                                fontFamily = MonoCodeFamily,
                                                fontSize = 11.sp,
                                                color = colors.inkSecondary,
                                                maxLines = if (detailExpanded) Int.MAX_VALUE else 2,
                                                overflow = TextOverflow.Ellipsis,
                                            )
                                        }
                                        if (detailExpanded && clarifications.isNotEmpty()) {
                                            clarifications.forEach { item ->
                                                Text(
                                                    text = L("追问：${item.question}", "Q: ${item.question}"),
                                                    fontSize = 11.sp,
                                                    fontWeight = FontWeight.Medium,
                                                    color = colors.inkSecondary,
                                                )
                                                item.answer?.takeIf { it.isNotBlank() }?.let { ans ->
                                                    Text(
                                                        text = ans,
                                                        fontSize = 11.sp,
                                                        color = colors.inkTertiary,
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
            }

            if (subagentsBeforeBody) {
                CalmSubagentSection(
                    run = run,
                    items = unifiedSubagents,
                    device = device,
                    spaceId = spaceId,
                    store = store,
                    onOpenManagedTopic = onOpenCreatedTopic,
                    onClarifyRequest = onClarifyRequest,
                )
            }

            // Streaming / Completed Markdown Answer Body
            val parentMedia = LocalChatMediaContext.current
            val runMedia = remember(parentMedia, run.id) {
                parentMedia?.copy(runId = run.id)
            }
            CompositionLocalProvider(LocalChatMediaContext provides runMedia) {
                textItems.forEach { item ->
                    if (isActive && item.status == "running" && item.id.isNotBlank()) {
                        LiveStreamingMarkdownItem(
                            store = store,
                            runId = run.id,
                            itemId = item.id,
                            fallbackText = item.text.orEmpty(),
                            spaceId = spaceId,
                            deviceId = device?.id,
                        )
                    } else {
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

            if (!isActive && !run.backgroundOutcome.isNullOrBlank()) {
                BackgroundOutcomeNotice(outcome = run.backgroundOutcome)
            }

            if (run.status == "failed" && !run.autoRetryAt.isNullOrBlank() && onCancelAutoRetry != null) {
                AutoRetryNoticeBar(
                    run = run,
                    onCancel = { onCancelAutoRetry(run) },
                )
            }

            val channelStatus = run.channelTurn?.status?.takeIf { it.isNotBlank() }
            if (channelStatus != null && (channelStatus != "pending" || !isActive)) {
                val canRetryChannel = !readOnly &&
                    device != null &&
                    device.online &&
                    !device.revoked &&
                    !device.draining &&
                    device.node?.draining != true &&
                    device.node?.readOnlyFs != true
                ChannelReplyStatusBar(
                    status = channelStatus,
                    canRetry = canRetryChannel,
                    onRetry = { confirmUnknown ->
                        val dev = device ?: return@ChannelReplyStatusBar Result.failure(
                            IllegalStateException(L("当前设备不可用", "Device unavailable"))
                        )
                        store.retryChannelReply(
                            deviceId = dev.id,
                            chatId = run.chatId.orEmpty(),
                            isPrivate = run.isPrivate,
                            runId = run.id,
                            confirmUnknown = confirmUnknown,
                        )
                    },
                    onFeedback = { msg -> store.showBanner(msg) },
                )
            }

            val runNotifications = run.notifications.orEmpty()
            if (runNotifications.isNotEmpty()) {
                val canActNotices = !readOnly &&
                    device != null &&
                    device.online &&
                    !device.revoked &&
                    !device.draining &&
                    device.node?.draining != true &&
                    device.node?.readOnlyFs != true &&
                    run.superseded != true
                val noticeReadOnlyHint = when {
                    device == null || !device.online || device.revoked ->
                        L("宿主机离线，暂不可操作", "Host offline — read-only")
                    device.draining || device.node?.draining == true ->
                        L("设备正在下线，暂不可操作", "Device is draining")
                    device.node?.readOnlyFs == true ->
                        L("仅查看权限，暂不可操作", "Read-only access")
                    else -> null
                }
                RunNotificationsListView(
                    items = runNotifications,
                    highlightedNoticeId = highlightedNoticeId,
                    canInteract = canActNotices,
                    readOnlyHint = noticeReadOnlyHint,
                    onCopy = { content ->
                        clipboard.setText(AnnotatedString(content))
                        store.showBanner(L("已复制通知内容", "Notification copied"))
                    },
                    onAct = { actItems, globalNote ->
                        val dev = device ?: return@RunNotificationsListView Result.failure(
                            IllegalStateException(L("当前设备不可用", "Device unavailable"))
                        )
                        store.actOnRunNotifications(
                            deviceId = dev.id,
                            chatId = run.chatId.orEmpty(),
                            isPrivate = run.isPrivate,
                            runId = run.id,
                            items = actItems,
                            note = globalNote,
                        )
                    },
                    onFeedback = { msg -> store.showBanner(msg) },
                )
            }

            if (unifiedSubagents.isNotEmpty() && !subagentsBeforeBody) {
                CalmSubagentSection(
                    run = run,
                    items = unifiedSubagents,
                    device = device,
                    spaceId = spaceId,
                    store = store,
                    onOpenManagedTopic = onOpenCreatedTopic,
                    onClarifyRequest = onClarifyRequest,
                )
            }

            backgroundTopics.forEach { topic ->
                TopicTimelineCard(topic = topic, backgroundTask = true) {
                    onOpenCreatedTopic?.invoke(CreatedTopicRef(topic.id, topic.chatId, topic.title))
                }
            }
            val createdTopics = run.createdTopics.orEmpty().filterNot { ref ->
                backgroundTopics.any { it.id == ref.sessionId }
            }
            if (createdTopics.isNotEmpty()) {
                CreatedTopicsListView(
                    items = createdTopics,
                    onOpenTopic = onOpenCreatedTopic,
                )
            }

            // Interactive Pending Approvals & Question Cards (resolved approvals fold into the work section above)
            visibleRequests.forEach { req ->
                InteractiveRequestCard(
                    uploadStore = store, uploadDevice = device?.id,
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

                if (!readOnly && device != null && !run.chatId.isNullOrEmpty()) {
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
                            if (!(run.isBackgroundWaiting && run.canFinishWaiting == true)) {
                                SmallActionPill(L("停止", "Stop"), colors.unreadRed, colors.unreadRedSoft) {
                                    LeverHaptics.reject(view)
                                    store.sendRunAction("stop", device.id, run.chatId, run.isPrivate, run.id)
                                }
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
        val isBgWaiting = run.isBackgroundWaiting
        val hasQuietBg = run.hasQuietBackgroundTask
        val statusColor = when {
            isBgWaiting && hasQuietBg -> colors.approvalAmber
            isBgWaiting -> colors.runningEmerald
            run.status == "waiting_user" -> colors.approvalAmber
            run.status == "starting" || run.status == "running" -> colors.runningEmerald
            run.status == "failed" -> colors.unreadRed
            else -> colors.inkTertiary
        }
        if (isActive || run.status == "failed" || run.status == "paused") {
            Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(statusColor))
            Text(
                text = when {
                    isBgWaiting && hasQuietBg -> L("后台等待中 · 暂无新输出", "Waiting in background · Quiet")
                    isBgWaiting -> L("后台任务运行中", "Running in background")
                    else -> run.modelQueuePosition?.takeIf { run.status == "running" }?.let { position ->
                        if (position > 0) L("模型排队中 · 第 $position 位", "Model queue · Position $position")
                        else L("模型排队中", "Waiting for model capacity")
                    } ?: runStatusLabel(run.status)
                },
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
    uploadStore: LeverStore,
    uploadDevice: String?,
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
    val context = LocalContext.current
    val files = remember(request.id) { mutableStateMapOf<String, List<AttachmentRef>>() }
    var uploading by remember(request.id) { mutableStateOf(false) }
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
                    if (q.allowAttachments && q.allowsCustom && q.secret != true && request.delegationAgentId == null && uploadDevice != null && !request.chatId.isNullOrBlank()) {
                        val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
                            if (uri == null || uploading) return@rememberLauncherForActivityResult
                            uploading = true
                            scope.launch {
                                var temp: File? = null
                                try {
                                    val (file, name) = withContext(Dispatchers.IO) {
                                        val resolver = context.contentResolver
                                        val title = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
                                            if (it.moveToFirst()) it.getString(0) else null
                                        } ?: "attachment"
                                        val copy = File.createTempFile("question", ".tmp", context.cacheDir)
                                        temp = copy
                                        resolver.openInputStream(uri)!!.use { input ->
                                            copy.outputStream().use { out ->
                                                val buf = ByteArray(65536)
                                                var total = 0L
                                                while (true) {
                                                    val n = input.read(buf)
                                                    if (n < 0) break
                                                    total += n
                                                    require(total <= 200L * 1024 * 1024) { L("文件超过 200 MB", "File exceeds 200 MB") }
                                                    out.write(buf, 0, n)
                                                }
                                            }
                                        }
                                        copy to title
                                    }
                                    val ref = uploadStore.uploadAttachmentFile(uploadDevice, request.chatId, null, name, file.path, file.length()) {}.getOrThrow()
                                    files[q.id] = files[q.id].orEmpty() + ref
                                } catch (err: Exception) {
                                    uploadStore.showBanner(err.message ?: L("上传失败", "Upload failed"))
                                } finally {
                                    temp?.delete()
                                    uploading = false
                                }
                            }
                        }
                        Text(if (uploading) L("上传中…", "Uploading…") else L("＋ 添加附件", "+ Attach file"),
                            modifier = Modifier.iosPressClickable {
                                if (!uploading && !disabled) {
                                    onCancelTimeout?.invoke()
                                    picker.launch("*/*")
                                }
                            })
                        files[q.id].orEmpty().forEach { file ->
                            Text(file.name + "  ×", modifier = Modifier.iosPressClickable {
                                files[q.id] = files[q.id].orEmpty() - file
                            })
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
                        if (uploading || disabled) return@iosPressClickable
                        val finalMap = mutableMapOf<String, List<String>>()
                        request.questions.forEach { q ->
                            val picked = answersMap[q.id].orEmpty().toMutableList()
                            customInputs[q.id]?.trim()?.takeIf { it.isNotEmpty() }?.let { picked.add(it) }
                            if (picked.isNotEmpty()) finalMap[q.id] = picked
                        }
                        onSubmitAnswer(RequestAnswer(allow = true, answers = finalMap, attachmentIds = files.filterValues { it.isNotEmpty() }.mapValues { entry -> entry.value.map { it.id } }.takeIf { it.isNotEmpty() }), false)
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
    backgroundTask: Boolean = false,
    onClick: () -> Unit,
) {
    val colors = LeverTheme.colors
    val statusColor = when (topic.status) {
        "approval", "unknown" -> colors.approvalAmber
        "running", "sending" -> colors.runningEmerald
        "queued" -> colors.inkSecondary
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
                if (topic.isCleared || topic.isQuiet) {
                    Text(
                        text = if (topic.isCleared) L("已清理", "Cleared") else L("静默", "Quiet"),
                        fontSize = 10.5.sp,
                        color = colors.inkTertiary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 6.dp, vertical = 1.5.dp),
                    )
                }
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

        if (backgroundTask) {
            topic.previewLines.lastOrNull { !it.isUser }?.let { line ->
                Text(line.text, style = MaterialTheme.typography.bodySmall, color = colors.inkSecondary,
                    maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
        } else if (topic.previewLines.isNotEmpty()) {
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

private data class StagedNoticeChoice(
    val actionId: String,
    val label: String,
)

private val NotificationReceiptTimeFormatter: DateTimeFormatter =
    DateTimeFormatter.ofPattern("HH:mm").withZone(ZoneId.systemDefault())

private fun formatNotificationReceiptTime(raw: String?): String {
    if (raw.isNullOrBlank()) return ""
    return runCatching { NotificationReceiptTimeFormatter.format(Instant.parse(raw)) }.getOrDefault("")
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun RunNotificationsListView(
    items: List<PeerScriptNotification>,
    highlightedNoticeId: String? = null,
    canInteract: Boolean = false,
    readOnlyHint: String? = null,
    onCopy: (String) -> Unit,
    onAct: (suspend (List<NotificationActItemBody>, String?) -> Result<Boolean>)? = null,
    onFeedback: ((String) -> Unit)? = null,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()

    var staged by remember { mutableStateOf<Map<String, StagedNoticeChoice>>(emptyMap()) }
    var editedPayloads by remember { mutableStateOf<Map<String, String>>(emptyMap()) }
    var cardNotes by remember { mutableStateOf<Map<String, String>>(emptyMap()) }
    var editingPayloadId by remember { mutableStateOf<String?>(null) }
    var noteOpenId by remember { mutableStateOf<String?>(null) }
    var globalNoteOpen by remember { mutableStateOf(false) }
    var globalNote by remember { mutableStateOf("") }
    var submittingKey by remember { mutableStateOf<String?>(null) }

    val actedSignature = remember(items) { items.joinToString("|") { "${it.id}:${it.acted?.actedAt.orEmpty()}" } }
    LaunchedEffect(actedSignature) {
        val actedIds = items.filter { it.acted != null }.map { it.id }.toSet()
        if (actedIds.isNotEmpty() && staged.keys.any { it in actedIds }) {
            staged = staged.filterKeys { it !in actedIds }
        }
    }

    val multiMode = remember(items) {
        items.count { it.acted == null && (!it.actions.isNullOrEmpty() || it.payload != null) } >= 2
    }
    val pendingWithActions = remember(items) {
        items.count { it.acted == null && !it.actions.isNullOrEmpty() }
    }
    val stagedEntries = remember(items, staged) {
        items.mapNotNull { n ->
            if (n.acted != null) null else staged[n.id]?.let { n to it }
        }
    }
    val isSubmitting = submittingKey != null
    val effectiveCanInteract = canInteract && onAct != null
    val allStagedSilentDismiss = stagedEntries.isNotEmpty() &&
        globalNote.trim().isEmpty() &&
        stagedEntries.all { (notice, choice) ->
            val chosen = notice.actions?.firstOrNull { it.id == choice.actionId }
            val trimmedNote = cardNotes[notice.id].orEmpty().trim()
            val editedRaw = editedPayloads[notice.id]
            val modified = notice.payload != null && editedRaw != null &&
                editedRaw.trim() != notice.payload.text.trim()
            chosen?.style == "subtle" && trimmedNote.isEmpty() && !modified
        }

    fun buildActItem(notice: PeerScriptNotification, actionId: String): NotificationActItemBody {
        val trimmedNote = cardNotes[notice.id].orEmpty().trim()
        val editedRaw = editedPayloads[notice.id]
        val chosenAction = notice.actions?.firstOrNull { it.id == actionId }
        val isFirstAction = notice.actions?.firstOrNull()?.id == actionId && chosenAction?.style != "subtle"
        val modified = notice.payload != null && editedRaw != null &&
            editedRaw.trim() != notice.payload.text.trim()
        val finalEdited = when {
            notice.payload == null -> null
            modified -> editedRaw?.trim()?.takeIf { it.isNotEmpty() }
            isFirstAction -> notice.payload.text.trim().takeIf { it.isNotEmpty() }
            else -> null
        }
        return NotificationActItemBody(
            noticeId = notice.id,
            actionId = actionId.takeIf { it.isNotEmpty() },
            editedText = finalEdited,
            note = trimmedNote.takeIf { it.isNotEmpty() },
        )
    }

    fun submit(actItems: List<NotificationActItemBody>, note: String?, key: String, toastLabel: String?) {
        val actFn = onAct ?: return
        if (!effectiveCanInteract || isSubmitting || actItems.isEmpty()) return
        submittingKey = key
        scope.launch {
            val res = actFn(actItems, note)
            res.onSuccess { dismissed ->
                val actedIds = actItems.map { it.noticeId }.toSet()
                staged = staged.filterKeys { it !in actedIds }
                if (editingPayloadId in actedIds) editingPayloadId = null
                if (noteOpenId in actedIds) noteOpenId = null
                globalNote = ""
                globalNoteOpen = false
                submittingKey = null
                LeverHaptics.light(view)
                val msg = when {
                    dismissed && actItems.size > 1 -> L("已清理 ${actItems.size} 项卡片", "Cleared ${actItems.size} cards")
                    dismissed && !toastLabel.isNullOrBlank() -> L("$toastLabel · 已清理", "$toastLabel · Cleared")
                    dismissed -> L("已清理待处理", "Cleared")
                    actItems.size > 1 -> L("已合并发送 ${actItems.size} 项卡片操作", "Sent ${actItems.size} actions together")
                    !toastLabel.isNullOrBlank() -> L("已发送「$toastLabel」", "Sent \"$toastLabel\"")
                    else -> L("已发送卡片回复", "Reply sent")
                }
                onFeedback?.invoke(msg)
            }.onFailure { err ->
                submittingKey = null
                onFeedback?.invoke(err.message ?: L("发送失败", "Failed to send"))
            }
        }
    }

    fun autoStagePreferredIfNeeded(notice: PeerScriptNotification) {
        if (!multiMode || notice.acted != null || staged.containsKey(notice.id)) return
        val actions = notice.actions.orEmpty()
        if (actions.isEmpty()) return
        val preferred = actions.firstOrNull { it.style == "primary" } ?: actions.first()
        staged = staged + (notice.id to StagedNoticeChoice(preferred.id, preferred.label))
    }

    fun commitBatch() {
        if (stagedEntries.isEmpty()) return
        val actItems = stagedEntries.map { (notice, choice) -> buildActItem(notice, choice.actionId) }
        val trimmedGlobal = globalNote.trim().takeIf { it.isNotEmpty() }
        submit(
            actItems = actItems,
            note = trimmedGlobal,
            key = "batch",
            toastLabel = if (stagedEntries.size == 1) stagedEntries.first().second.label else null,
        )
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        items.forEachIndexed { idx, notice ->
            key(notice.id.ifBlank { "notice-$idx" }) {
                RunNotificationCardView(
                    notice = notice,
                    highlighted = !highlightedNoticeId.isNullOrBlank() && highlightedNoticeId == notice.id,
                    multiMode = multiMode,
                    canInteract = effectiveCanInteract,
                    readOnlyHint = readOnlyHint,
                    busy = isSubmitting,
                    submittingKey = submittingKey,
                    staged = staged[notice.id],
                    editedPayload = editedPayloads[notice.id],
                    note = cardNotes[notice.id].orEmpty(),
                    editingPayload = editingPayloadId == notice.id,
                    noteOpen = noteOpenId == notice.id,
                    onCopy = onCopy,
                    onSelectAction = { action ->
                        if (!effectiveCanInteract || isSubmitting || notice.acted != null) return@RunNotificationCardView
                        if (!multiMode) {
                            submit(
                                actItems = listOf(buildActItem(notice, action.id)),
                                note = null,
                                key = "${notice.id}:${action.id}",
                                toastLabel = action.label,
                            )
                        } else {
                            LeverHaptics.light(view)
                            staged = if (staged[notice.id]?.actionId == action.id) {
                                staged - notice.id
                            } else {
                                staged + (notice.id to StagedNoticeChoice(action.id, action.label))
                            }
                        }
                    },
                    onOpenPayloadEdit = { editingPayloadId = notice.id },
                    onChangePayload = { editedPayloads = editedPayloads + (notice.id to it) },
                    onResetPayload = { editedPayloads = editedPayloads - notice.id },
                    onFinishPayloadEdit = {
                        editingPayloadId = null
                        autoStagePreferredIfNeeded(notice)
                    },
                    onToggleNote = { open -> noteOpenId = if (open) notice.id else null },
                    onChangeNote = { cardNotes = cardNotes + (notice.id to it) },
                    onConfirmNote = {
                        noteOpenId = null
                        if (cardNotes[notice.id].orEmpty().trim().isNotEmpty()) {
                            autoStagePreferredIfNeeded(notice)
                        }
                    },
                    onSubmitPlainReply = {
                        val trimmed = cardNotes[notice.id].orEmpty().trim()
                        if (trimmed.isNotEmpty()) {
                            submit(
                                actItems = listOf(buildActItem(notice, "")),
                                note = null,
                                key = "${notice.id}:reply",
                                toastLabel = null,
                            )
                        }
                    },
                )
            }
        }

        if (multiMode && effectiveCanInteract) {
            if (stagedEntries.isEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(horizontal = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Text(
                        text = L("点选各卡片胶囊暂存，选完一次合并发送", "Select capsules across cards, then send once"),
                        fontSize = 11.5.sp,
                        color = colors.inkTertiary,
                        modifier = Modifier.weight(1f),
                    )
                    if (pendingWithActions >= 2) {
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .iosPressClickable(enabled = !isSubmitting) {
                                    LeverHaptics.light(view)
                                    val defaults = buildMap {
                                        items.forEach { n ->
                                            val actions = n.actions.orEmpty()
                                            if (n.acted == null && actions.isNotEmpty()) {
                                                val preferred = actions.firstOrNull { it.style == "primary" } ?: actions.first()
                                                put(n.id, StagedNoticeChoice(preferred.id, preferred.label))
                                            }
                                        }
                                    }
                                    staged = defaults
                                }
                                .padding(horizontal = 8.dp, vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Icon(Icons.Outlined.AutoAwesome, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(12.dp))
                            Text(L("全选默认建议", "Select Defaults"), fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = colors.inkSecondary)
                        }
                    }
                }
            } else {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(colors.surface)
                        .border(0.75.dp, colors.inkPrimary.copy(alpha = 0.24f), RoundedCornerShape(12.dp))
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .height(20.dp)
                                .clip(CircleShape)
                                .background(colors.inkPrimary)
                                .padding(horizontal = 7.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = "${stagedEntries.size}",
                                fontSize = 11.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.canvas,
                            )
                        }
                        stagedEntries.forEach { (notice, choice) ->
                            val badge = notice.badge.orEmpty().trim()
                            Box(
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 8.dp, vertical = 3.dp),
                            ) {
                                Text(
                                    text = if (badge.isNotEmpty()) "$badge · ${choice.label}" else choice.label,
                                    fontSize = 11.5.sp,
                                    color = colors.inkPrimary,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                    }

                    if (globalNoteOpen) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(CircleShape)
                                .background(colors.surfaceInset)
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            BasicTextField(
                                value = globalNote,
                                onValueChange = { globalNote = it },
                                enabled = !isSubmitting,
                                singleLine = true,
                                textStyle = TextStyle(fontSize = 12.5.sp, color = colors.inkPrimary),
                                cursorBrush = SolidColor(colors.inkPrimary),
                                modifier = Modifier.weight(1f),
                                decorationBox = { inner ->
                                    if (globalNote.isEmpty()) {
                                        Text(L("附加一句统一说明（可选）…", "Optional overall note…"), fontSize = 12.5.sp, color = colors.inkTertiary)
                                    }
                                    inner()
                                },
                            )
                            Icon(
                                imageVector = Icons.Outlined.Close,
                                contentDescription = L("收起", "Close"),
                                tint = colors.inkTertiary,
                                modifier = Modifier
                                    .size(16.dp)
                                    .iosPressClickable { globalNoteOpen = false },
                            )
                        }
                    }

                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        SmallActionPill(
                            label = if (globalNote.trim().isEmpty()) L("统一附言", "Add Note") else L("改统一附言", "Edit Note"),
                            fg = colors.inkSecondary,
                            bg = colors.surfaceInset,
                        ) {
                            if (!isSubmitting) globalNoteOpen = !globalNoteOpen
                        }
                        SmallActionPill(
                            label = L("清空", "Clear"),
                            fg = colors.inkSecondary,
                            bg = colors.surfaceInset,
                        ) {
                            if (!isSubmitting) {
                                staged = emptyMap()
                                globalNote = ""
                                globalNoteOpen = false
                            }
                        }
                        Spacer(modifier = Modifier.weight(1f))
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(colors.inkPrimary)
                                .iosPressClickable(enabled = !isSubmitting) {
                                    LeverHaptics.light(view)
                                    commitBatch()
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            if (submittingKey == "batch") {
                                CircularProgressIndicator(
                                    modifier = Modifier.size(12.dp),
                                    strokeWidth = 1.6.dp,
                                    color = colors.canvas,
                                )
                            } else {
                                Icon(
                                    imageVector = if (allStagedSilentDismiss) Icons.Outlined.Check else Icons.AutoMirrored.Outlined.Send,
                                    contentDescription = null,
                                    tint = colors.canvas,
                                    modifier = Modifier.size(12.dp),
                                )
                            }
                            Text(
                                text = when {
                                    allStagedSilentDismiss && stagedEntries.size > 1 ->
                                        L("清理已选（${stagedEntries.size} 项）", "Clear (${stagedEntries.size})")
                                    allStagedSilentDismiss ->
                                        L("清理已选（1 项）", "Clear (1)")
                                    stagedEntries.size > 1 ->
                                        L("合并发送（${stagedEntries.size} 项）", "Send (${stagedEntries.size})")
                                    else ->
                                        L("发送已选（1 项）", "Send (1)")
                                },
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.canvas,
                            )
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun RunNotificationCardView(
    notice: PeerScriptNotification,
    highlighted: Boolean,
    multiMode: Boolean,
    canInteract: Boolean,
    readOnlyHint: String?,
    busy: Boolean,
    submittingKey: String?,
    staged: StagedNoticeChoice?,
    editedPayload: String?,
    note: String,
    editingPayload: Boolean,
    noteOpen: Boolean,
    onCopy: (String) -> Unit,
    onSelectAction: (PeerNotificationAction) -> Unit,
    onOpenPayloadEdit: () -> Unit,
    onChangePayload: (String) -> Unit,
    onResetPayload: () -> Unit,
    onFinishPayloadEdit: () -> Unit,
    onToggleNote: (Boolean) -> Unit,
    onChangeNote: (String) -> Unit,
    onConfirmNote: () -> Unit,
    onSubmitPlainReply: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val body = notice.body.orEmpty().trim()
    val title = notice.title.trim().ifEmpty {
        if (notice.severity == "error") L("告警通知", "Alert") else L("任务通知", "Notification")
    }
    val isError = notice.severity == "error"
    val isInline = notice.inline && !isError
    val isLong = !isInline && body.isNotEmpty() && (body.length > 240 || body.count { it == '\n' } >= 4)
    var expanded by remember(notice.id) { mutableStateOf(!isLong || highlighted) }
    LaunchedEffect(highlighted) {
        if (highlighted) expanded = true
    }

    val actions = notice.actions.orEmpty()
    val badge = notice.badge.orEmpty().trim()
    val meta = notice.meta.orEmpty()
    val payload = notice.payload
    val payloadText = notice.acted?.editedText?.takeIf { it.isNotBlank() }
        ?: editedPayload ?: payload?.text.orEmpty()
    val payloadModified = payload != null && editedPayload != null && editedPayload.trim() != payload.text.trim()
    val acted = notice.acted
    val isStaged = staged != null && acted == null
    val hasKicker = badge.isNotEmpty() || meta.isNotEmpty() || isStaged

    val borderColor = when {
        isStaged -> colors.inkPrimary
        isError -> colors.unreadRed.copy(alpha = 0.35f)
        highlighted -> colors.hairlineStrong
        else -> colors.hairline
    }
    val borderWidth = if (isStaged) 1.dp else 0.5.dp
    val cardBg = if (isStaged) colors.canvas else colors.surface
    val iconTint = if (isError) colors.unreadRed else colors.inkSecondary
    val iconBg = if (isError) colors.unreadRedSoft else colors.surfaceInset
    val copyPayload = if (payload != null) payloadText else body.ifEmpty { title }

    Column(
        modifier = if (isInline) Modifier.fillMaxWidth().padding(vertical = 10.dp) else Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(cardBg)
            .border(borderWidth, borderColor, RoundedCornerShape(12.dp))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        if (hasKicker) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                FlowRow(
                    modifier = Modifier.weight(1f),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    if (badge.isNotEmpty()) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(if (isError) colors.unreadRedSoft else colors.surfaceInset)
                                .padding(horizontal = 7.dp, vertical = 2.dp),
                        ) {
                            Text(
                                text = badge,
                                fontSize = 11.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = if (isError) colors.unreadRed else colors.inkPrimary,
                            )
                        }
                    }
                    if (meta.isNotEmpty()) {
                        Text(
                            text = meta.joinToString(" · "),
                            fontSize = 11.5.sp,
                            color = colors.inkTertiary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.align(Alignment.CenterVertically),
                        )
                    }
                    if (staged != null && acted == null) {
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(colors.surfacePill)
                                .padding(horizontal = 7.dp, vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                        ) {
                            Icon(Icons.Outlined.Check, contentDescription = null, tint = colors.inkPrimary, modifier = Modifier.size(11.dp))
                            Text(
                                text = L("待发送：${staged.label}", "Staged: ${staged.label}"),
                                fontSize = 11.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                            )
                        }
                    }
                }
                if (actions.isEmpty() && acted == null && canInteract) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable(enabled = !busy) {
                                LeverHaptics.light(view)
                                onToggleNote(!noteOpen)
                            }
                            .padding(horizontal = 6.dp, vertical = 4.dp),
                    ) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Outlined.Reply,
                            contentDescription = L("回复", "Reply"),
                            tint = if (noteOpen) colors.inkPrimary else colors.inkTertiary,
                            modifier = Modifier.size(14.dp),
                        )
                    }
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
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            if (!hasKicker) {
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
            }
            Text(
                text = title,
                fontSize = 14.sp,
                fontWeight = FontWeight.SemiBold,
                color = colors.inkPrimary,
                lineHeight = 19.sp,
                modifier = Modifier.weight(1f),
            )
            if (!hasKicker) {
                if (actions.isEmpty() && acted == null && canInteract) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable(enabled = !busy) {
                                LeverHaptics.light(view)
                                onToggleNote(!noteOpen)
                            }
                            .padding(horizontal = 6.dp, vertical = 4.dp),
                    ) {
                        Icon(
                            imageVector = Icons.AutoMirrored.Outlined.Reply,
                            contentDescription = L("回复", "Reply"),
                            tint = if (noteOpen) colors.inkPrimary else colors.inkTertiary,
                            modifier = Modifier.size(14.dp),
                        )
                    }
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
        }

        if (body.isNotEmpty()) {
            if (isInline) {
                MarkdownContentView(text = body, modifier = Modifier.fillMaxWidth())
            } else if (expanded || !isLong) {
                MarkdownContentView(
                    text = body,
                    compact = true,
                    modifier = Modifier.fillMaxWidth(),
                )
            } else {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(max = 76.dp)
                        .clipToBounds(),
                ) {
                    MarkdownContentView(
                        text = body,
                        compact = true,
                        selectable = false,
                        modifier = Modifier.fillMaxWidth(),
                    )
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomCenter)
                            .fillMaxWidth()
                            .height(24.dp)
                            .background(
                                Brush.verticalGradient(
                                    colors = listOf(Color.Transparent, cardBg),
                                ),
                            ),
                    )
                    Box(
                        modifier = Modifier
                            .matchParentSize()
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                expanded = true
                            },
                    )
                }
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

        if (payload != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(9.dp))
                    .background(colors.canvas)
                    .border(
                        width = if (editingPayload) 1.dp else 0.5.dp,
                        color = if (editingPayload) colors.inkPrimary else colors.hairlineStrong,
                        shape = RoundedCornerShape(9.dp),
                    ),
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(colors.surfaceInset)
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Text(
                        text = payload.label.orEmpty().trim().ifEmpty { L("可编辑内容", "Editable content") },
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                    )
                    if (payloadModified) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(4.dp))
                                .background(colors.approvalAmberSoft)
                                .padding(horizontal = 5.dp, vertical = 1.dp),
                        ) {
                            Text(
                                text = L("已修改", "Edited"),
                                fontSize = 10.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.approvalAmber,
                            )
                        }
                    }
                    Spacer(modifier = Modifier.weight(1f))
                    if (acted == null && payload.isEditable && canInteract) {
                        if (editingPayload) {
                            if (payloadModified) {
                                Text(
                                    text = L("恢复默认", "Reset"),
                                    fontSize = 11.5.sp,
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .iosPressClickable(enabled = !busy) { onResetPayload() }
                                        .padding(horizontal = 5.dp, vertical = 2.dp),
                                )
                            }
                            Text(
                                text = L("完成", "Done"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .iosPressClickable(enabled = !busy) { onFinishPayloadEdit() }
                                    .padding(horizontal = 5.dp, vertical = 2.dp),
                            )
                        } else {
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(6.dp))
                                    .iosPressClickable(enabled = !busy) {
                                        LeverHaptics.light(view)
                                        onOpenPayloadEdit()
                                    }
                                    .padding(horizontal = 5.dp, vertical = 2.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(3.dp),
                            ) {
                                Icon(Icons.Outlined.Edit, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(12.dp))
                                Text(L("本地编辑", "Edit"), fontSize = 11.5.sp, color = colors.inkSecondary)
                            }
                        }
                    }
                }
                if (editingPayload) {
                    BasicTextField(
                        value = payloadText,
                        onValueChange = onChangePayload,
                        enabled = !busy,
                        textStyle = TextStyle(fontSize = 13.sp, lineHeight = 19.sp, color = colors.inkPrimary),
                        cursorBrush = SolidColor(colors.inkPrimary),
                        modifier = Modifier
                            .fillMaxWidth()
                            .defaultMinSize(minHeight = 72.dp)
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                    )
                } else {
                    Text(
                        text = payloadText,
                        fontSize = 13.sp,
                        lineHeight = 19.sp,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .fillMaxWidth()
                            .let { mod ->
                                if (acted == null && payload.isEditable && canInteract && !busy) {
                                    mod.iosPressClickable {
                                        LeverHaptics.light(view)
                                        onOpenPayloadEdit()
                                    }
                                } else {
                                    mod
                                }
                            }
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                    )
                }
            }
        }

        if (acted == null && noteOpen) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(CircleShape)
                    .background(colors.canvas)
                    .border(0.75.dp, colors.hairlineStrong, CircleShape)
                    .padding(start = 11.dp, end = 6.dp, top = 5.dp, bottom = 5.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                BasicTextField(
                    value = note,
                    onValueChange = onChangeNote,
                    enabled = !busy,
                    singleLine = true,
                    textStyle = TextStyle(fontSize = 12.5.sp, color = colors.inkPrimary),
                    cursorBrush = SolidColor(colors.inkPrimary),
                    modifier = Modifier.weight(1f),
                    decorationBox = { inner ->
                        if (note.isEmpty()) {
                            Text(L("针对此卡片补充要求或回复内容…", "Add a note or reply…"), fontSize = 12.5.sp, color = colors.inkTertiary)
                        }
                        inner()
                    },
                )
                if (actions.isEmpty()) {
                    val canSend = !busy && note.trim().isNotEmpty()
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(if (canSend) colors.inkPrimary else colors.surfaceInset)
                            .iosPressClickable(enabled = canSend) { onSubmitPlainReply() }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (submittingKey == "${notice.id}:reply") {
                            CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = colors.canvas)
                        } else {
                            Icon(Icons.AutoMirrored.Outlined.Send, contentDescription = null, tint = if (canSend) colors.canvas else colors.inkTertiary, modifier = Modifier.size(11.dp))
                        }
                        Text(L("发送", "Send"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = if (canSend) colors.canvas else colors.inkTertiary)
                    }
                } else {
                    Box(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(colors.inkPrimary)
                            .iosPressClickable(enabled = !busy) { onConfirmNote() }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    ) {
                        Text(L("确定", "Done"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = colors.canvas)
                    }
                }
            }
        } else if (acted == null && note.trim().isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(8.dp))
                    .background(colors.surfaceInset)
                    .padding(horizontal = 9.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(
                    text = L("补充说明：${note.trim()}", "Note: ${note.trim()}"),
                    fontSize = 12.sp,
                    color = colors.inkSecondary,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (canInteract) {
                    Text(
                        text = L("改附言", "Edit"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkSecondary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .iosPressClickable(enabled = !busy) { onToggleNote(true) }
                            .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                }
            }
        }

        if (acted != null) {
            val isMuted = acted.muted == true
            val isFollow = acted.actionId.startsWith("follow:") && isMuted
            val isAck = acted.actionId == "ack" && isMuted
            val isSilentDismiss = isMuted && acted.runId.isBlank() && !isFollow && !isAck
            val timeStr = formatNotificationReceiptTime(acted.actedAt)
            val hadEdit = !acted.note.isNullOrBlank() ||
                (!acted.editedText.isNullOrBlank() && acted.editedText.trim() != payload?.text?.trim())
            val receiptText = buildString {
                when {
                    isFollow && acted.actionId == "follow:open" ->
                        append(L("已有更新，原操作已失效", "Replaced by a newer reminder"))
                    isFollow ->
                        append(acted.label)
                    isAck ->
                        append(if (notice.severity == "error") L("已知晓", "Acknowledged") else L("已读", "Read"))
                    isSilentDismiss ->
                        append(acted.label.ifBlank { L("已忽略", "Dismissed") })
                    acted.label.isNotBlank() ->
                        append(L("已执行「${acted.label}」", "Ran \"${acted.label}\""))
                    else ->
                        append(L("已回复", "Replied"))
                }
                if (hadEdit) append(L("（含本地修改）", " (edited)"))
                if (timeStr.isNotEmpty()) append(" · $timeStr")
                if (!isFollow && !isAck && !isSilentDismiss) append(L(" · 已防重发", " · Deduplicated"))
            }
            val fg = if (isMuted) colors.inkSecondary else colors.runningEmerald
            val bg = if (isMuted) colors.surfaceInset else colors.runningEmerald.copy(alpha = 0.10f)
            val stroke = if (isMuted) colors.hairline else colors.runningEmerald.copy(alpha = 0.28f)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(8.dp))
                    .background(bg)
                    .border(0.5.dp, stroke, RoundedCornerShape(8.dp))
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Icon(Icons.Outlined.Check, contentDescription = null, tint = fg, modifier = Modifier.size(13.dp))
                Text(receiptText, fontSize = 12.sp, fontWeight = FontWeight.Medium, color = fg)
            }
        } else if (actions.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    actions.forEach { action ->
                        val isSelected = staged?.actionId == action.id
                        val dimmed = staged != null && !isSelected
                        val spinning = submittingKey == "${notice.id}:${action.id}"
                        val isDanger = action.style == "danger"
                        val isSubtle = action.style == "subtle"
                        val isPrimary = action.style == "primary"

                        val pillBg = when {
                            isSelected && isDanger -> colors.unreadRed
                            isSelected -> colors.inkPrimary
                            !multiMode && isPrimary -> colors.inkPrimary
                            isSubtle -> colors.surfaceInset
                            else -> colors.canvas
                        }
                        val pillFg = when {
                            isSelected && isDanger -> Color.White
                            isSelected -> colors.canvas
                            !multiMode && isPrimary -> colors.canvas
                            isDanger -> colors.unreadRed
                            isSubtle -> colors.inkSecondary
                            else -> colors.inkPrimary
                        }
                        val pillBorder = when {
                            isSelected -> pillBg
                            !multiMode && isPrimary -> colors.inkPrimary
                            isDanger -> colors.unreadRed.copy(alpha = 0.38f)
                            multiMode && isPrimary -> colors.inkPrimary.copy(alpha = 0.65f)
                            isSubtle -> Color.Transparent
                            else -> colors.hairlineStrong
                        }

                        Row(
                            modifier = Modifier
                                .alpha(if (!canInteract || busy) 0.45f else if (dimmed) 0.55f else 1f)
                                .clip(CircleShape)
                                .background(pillBg)
                                .border(0.75.dp, pillBorder, CircleShape)
                                .iosPressClickable(enabled = canInteract && !busy) {
                                    onSelectAction(action)
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            if (spinning) {
                                CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = pillFg)
                            } else if (isSelected) {
                                Icon(Icons.Outlined.Check, contentDescription = null, tint = pillFg, modifier = Modifier.size(12.dp))
                            } else if (!multiMode && isPrimary) {
                                Icon(Icons.AutoMirrored.Outlined.Send, contentDescription = null, tint = pillFg, modifier = Modifier.size(11.dp))
                            }
                            Text(
                                text = action.label,
                                fontSize = 12.sp,
                                fontWeight = if (isSelected || isPrimary) FontWeight.SemiBold else FontWeight.Medium,
                                color = pillFg,
                            )
                        }
                    }

                    if (canInteract) {
                        Row(
                            modifier = Modifier
                                .alpha(if (busy) 0.45f else 1f)
                                .clip(CircleShape)
                                .background(colors.surfaceInset)
                                .iosPressClickable(enabled = !busy) {
                                    LeverHaptics.light(view)
                                    onToggleNote(!noteOpen)
                                }
                                .padding(horizontal = 11.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp),
                        ) {
                            Icon(Icons.Outlined.Edit, contentDescription = null, tint = colors.inkSecondary, modifier = Modifier.size(12.dp))
                            Text(
                                text = if (note.trim().isEmpty()) L("附言", "Note") else L("改附言", "Edit Note"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkSecondary,
                            )
                        }
                    }
                }

                if (!canInteract && !readOnlyHint.isNullOrBlank()) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Icon(Icons.Outlined.Lock, contentDescription = null, tint = colors.inkTertiary, modifier = Modifier.size(12.dp))
                        Text(readOnlyHint, fontSize = 11.5.sp, color = colors.inkTertiary)
                    }
                }
            }
        }
    }
}

@Composable
fun CreatedTopicsListView(
    items: List<CreatedTopicRef>,
    onOpenTopic: ((CreatedTopicRef) -> Unit)? = null,
    subtitle: String = L("已创建话题", "Topic created"),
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
                            text = subtitle,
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
fun InheritedTruncatedBannerView(
    shown: Int,
    total: Int,
    onOpenOrigin: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = L(
                "仅展示最近 $shown / $total 轮",
                "Showing latest $shown of $total turns",
            ),
            fontSize = 11.5.sp,
            color = colors.inkTertiary,
        )
        if (onOpenOrigin != null) {
            Text(text = "·", fontSize = 11.5.sp, color = colors.inkTertiary)
            Row(
                modifier = Modifier
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        onOpenOrigin()
                    }
                    .padding(horizontal = 4.dp, vertical = 2.dp),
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
                    text = L("查看原会话", "View source"),
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkSecondary,
                )
            }
        }
    }
}

@Composable
fun ForkBoundaryDividerView(
    handoff: SessionHandoff,
    shownCount: Int?,
    isLoading: Boolean,
    errorMessage: String?,
    onRetry: (() -> Unit)? = null,
    onOpenOrigin: (() -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        if (!errorMessage.isNullOrBlank()) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Text(
                    text = errorMessage,
                    fontSize = 11.5.sp,
                    color = colors.unreadRed,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (onRetry != null) {
                    Text(
                        text = L("重试", "Retry"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                        modifier = Modifier
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onRetry()
                            }
                            .padding(horizontal = 4.dp, vertical = 2.dp),
                    )
                }
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            HorizontalDivider(modifier = Modifier.weight(1f), thickness = 0.5.dp, color = colors.hairline)
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                Icon(
                    imageVector = Icons.AutoMirrored.Outlined.CallSplit,
                    contentDescription = null,
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(12.dp),
                )
                Text(
                    text = L("从此处分叉", "Forked here"),
                    fontSize = 11.5.sp,
                    color = colors.inkTertiary,
                )
                if (isLoading) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(11.dp),
                        strokeWidth = 1.5.dp,
                        color = colors.inkTertiary,
                    )
                } else if (errorMessage.isNullOrBlank() && shownCount == 0) {
                    Text(
                        text = "· ${L("已继承上游上下文", "Inherited prior context")}",
                        fontSize = 11.5.sp,
                        color = colors.inkTertiary,
                    )
                }
                if (handoff.sessionId.isNotBlank() && onOpenOrigin != null) {
                    Row(
                        modifier = Modifier
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onOpenOrigin()
                            }
                            .padding(horizontal = 2.dp, vertical = 2.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        Text(text = "·", fontSize = 11.5.sp, color = colors.inkTertiary)
                        Text(
                            text = L("原会话", "Source"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkSecondary,
                        )
                    }
                }
            }
            HorizontalDivider(modifier = Modifier.weight(1f), thickness = 0.5.dp, color = colors.hairline)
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
private fun LiveStreamingMarkdownItem(
    store: LeverStore,
    runId: String,
    itemId: String,
    fallbackText: String,
    spaceId: String?,
    deviceId: String?,
) {
    val liveText by remember(store, runId, itemId) {
        store.liveItemTextFlow(runId, itemId, fallbackText)
    }.collectAsState()
    MarkdownContentView(
        text = liveText,
        isStreaming = true,
        inverted = false,
        spaceId = spaceId,
        deviceId = deviceId,
        imageLoader = store.imagePipeline.imageLoader,
        modifier = Modifier.fillMaxWidth(),
    )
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
