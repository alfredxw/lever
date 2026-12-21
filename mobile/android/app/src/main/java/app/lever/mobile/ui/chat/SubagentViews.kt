package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Check
import androidx.compose.material.icons.outlined.ChevronRight
import androidx.compose.material.icons.outlined.Close
import androidx.compose.material.icons.outlined.ExpandMore
import androidx.compose.material.icons.outlined.NorthEast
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
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.delay

enum class SubagentOrigin {
    NATIVE,
    MANAGED,
}

@Immutable
data class UnifiedSubagentEntry(
    val id: String,
    val origin: SubagentOrigin,
    val title: String,
    val shortTitle: String,
    val status: String,
    val provider: String?,
    val model: String?,
    val prompt: String?,
    val progress: String?,
    val resultText: String?,
    val startedAt: String?,
    val finishedAt: String?,
    val pendingRequests: List<ArchiveRecord>,
    val managedTarget: DelegationTargetSpec?,
) {
    val isActive: Boolean
        get() = isActiveRunStatus(status) || status == "queued"

    val isWaiting: Boolean
        get() = status == "waiting_user" || pendingRequests.isNotEmpty()

    val inlineSubtitle: String?
        get() = when {
            status == "failed" -> firstLine(resultText?.takeIf { it.isNotBlank() } ?: progress)
            isWaiting || isActive -> firstLine(progress)
            else -> null
        }

    companion object {
        private fun firstLine(raw: String?): String? {
            if (raw.isNullOrBlank()) return null
            return raw.lineSequence().map { it.trim() }.firstOrNull { it.isNotEmpty() }
        }

        private fun shortLabel(title: String, fallback: String): String {
            val clean = title.trim().replace(Regex("\\s+"), " ")
            if (clean.isEmpty()) return fallback
            return if (clean.length > 10) clean.take(10) + "…" else clean
        }

        fun buildAll(
            run: ArchiveRecord,
            nativeItems: List<RunItem>,
            managedRuns: List<DelegationTargetSpec>,
            requests: List<ArchiveRecord>,
        ): List<UnifiedSubagentEntry> {
            val fallback = L("子 Agent", "Subagent")
            val result = mutableListOf<UnifiedSubagentEntry>()

            for (item in nativeItems) {
                val linked = requests.filter { it.subagentId == item.id && it.status == "pending" }
                val rawStatus = item.status?.takeIf { it.isNotBlank() } ?: "completed"
                val status = if (linked.isNotEmpty()) "waiting_user" else rawStatus
                val title = item.title?.trim()?.takeIf { it.isNotEmpty() }
                    ?: firstLine(item.subagent?.prompt)
                    ?: fallback
                result += UnifiedSubagentEntry(
                    id = item.id,
                    origin = SubagentOrigin.NATIVE,
                    title = title,
                    shortTitle = shortLabel(title, fallback),
                    status = status,
                    provider = run.provider,
                    model = item.subagent?.model?.takeIf { it.isNotBlank() },
                    prompt = item.subagent?.prompt?.trim()?.takeIf { it.isNotEmpty() },
                    progress = item.subagent?.progress?.trim()?.takeIf { it.isNotEmpty() },
                    resultText = item.text?.trim()?.takeIf { it.isNotEmpty() },
                    startedAt = item.subagent?.startedAt,
                    finishedAt = item.subagent?.finishedAt,
                    pendingRequests = linked,
                    managedTarget = null,
                )
            }

            for (child in managedRuns) {
                val status = child.status?.takeIf { it.isNotBlank() } ?: "completed"
                val title = child.title.trim().takeIf { it.isNotEmpty() }
                    ?: child.model?.takeIf { it.isNotBlank() }
                    ?: fallback
                val id = child.delegationId?.takeIf { it.isNotBlank() }
                    ?: child.runId.takeIf { it.isNotBlank() }
                    ?: "managed:${child.sessionId}"
                result += UnifiedSubagentEntry(
                    id = id,
                    origin = SubagentOrigin.MANAGED,
                    title = title,
                    shortTitle = shortLabel(title, fallback),
                    status = status,
                    provider = child.provider?.takeIf { it.isNotBlank() },
                    model = child.model?.takeIf { it.isNotBlank() },
                    prompt = null,
                    progress = child.summary?.trim()?.takeIf { it.isNotEmpty() },
                    resultText = null,
                    startedAt = null,
                    finishedAt = null,
                    pendingRequests = emptyList(),
                    managedTarget = child,
                )
            }

            return result
        }

        fun summaryPhrase(items: List<UnifiedSubagentEntry>): String {
            val total = items.size
            if (total == 0) return ""
            val waiting = items.count { it.isWaiting }
            val running = items.count { it.isActive && !it.isWaiting }
            val failed = items.count { it.status == "failed" }
            val completed = items.count { it.status == "completed" }

            if (waiting == 0 && running == 0 && failed == 0 && completed == total) {
                return L(
                    "$total 个子 Agent 已完成",
                    if (total == 1) "1 subagent completed" else "$total subagents completed",
                )
            }
            val parts = mutableListOf(
                L("$total 个子 Agent", if (total == 1) "1 subagent" else "$total subagents"),
            )
            if (waiting > 0) parts += L("$waiting 待确认", "$waiting waiting")
            if (running > 0) parts += L("$running 运行中", "$running running")
            if (failed > 0 && waiting == 0 && running == 0) parts += L("$failed 失败", "$failed failed")
            return parts.joinToString(" · ")
        }
    }
}

@Composable
private fun rememberSubagentDurationLabel(entry: UnifiedSubagentEntry): String? {
    val startInstant = remember(entry.startedAt) { LeverDate.parse(entry.startedAt) } ?: return null
    val endInstant = remember(entry.finishedAt) { LeverDate.parse(entry.finishedAt) }
    val ticking = endInstant == null && entry.isActive
    var nowMs by remember(entry.id, ticking) { mutableLongStateOf(System.currentTimeMillis()) }
    LaunchedEffect(entry.id, ticking) {
        if (!ticking) return@LaunchedEffect
        while (true) {
            delay(1000L)
            nowMs = System.currentTimeMillis()
        }
    }
    val elapsedSec = if (endInstant != null) {
        (endInstant.toEpochMilli() - startInstant.toEpochMilli()) / 1000.0
    } else if (ticking) {
        ((nowMs - startInstant.toEpochMilli()).coerceAtLeast(0L)) / 1000.0
    } else {
        return null
    }
    return LeverDuration.format(elapsedSec)
}

@Composable
fun CalmSubagentSection(
    run: ArchiveRecord,
    items: List<UnifiedSubagentEntry>,
    device: DeviceInfo?,
    spaceId: String?,
    store: LeverStore,
    onOpenManagedTopic: ((CreatedTopicRef) -> Unit)? = null,
    onClarifyRequest: (suspend (ArchiveRecord, String) -> Result<ArchiveRecord>)? = null,
) {
    if (items.isEmpty()) return
    val colors = LeverTheme.colors
    val view = LocalView.current

    val hasAttentionOrRunning = remember(items) {
        items.any { it.isWaiting || it.isActive || it.status == "failed" }
    }
    var userExpanded by remember(run.id) { mutableStateOf<Boolean?>(null) }
    val expanded = userExpanded ?: hasAttentionOrRunning
    var showAllOverflow by remember(run.id) { mutableStateOf(false) }
    var inspectingId by remember(run.id) { mutableStateOf<String?>(null) }

    val initialLimit = 4
    val visibleItems = remember(items, showAllOverflow) {
        if (items.size <= initialLimit || showAllOverflow) {
            items
        } else {
            items.sortedBy {
                when {
                    it.isWaiting -> 0
                    it.isActive -> 1
                    it.status == "failed" -> 2
                    else -> 3
                }
            }.take(initialLimit)
        }
    }

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(8.dp))
                .iosPressClickable {
                    LeverHaptics.light(view)
                    userExpanded = !expanded
                }
                .padding(vertical = 3.dp, horizontal = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            Icon(
                imageVector = if (expanded) Icons.Outlined.ExpandMore else Icons.Outlined.ChevronRight,
                contentDescription = null,
                tint = colors.inkTertiary,
                modifier = Modifier.size(15.dp),
            )
            Text(
                text = UnifiedSubagentEntry.summaryPhrase(items),
                fontSize = 12.5.sp,
                fontWeight = FontWeight.Medium,
                color = colors.inkPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        AnimatedVisibility(visible = expanded) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(colors.surface)
                    .padding(horizontal = 6.dp, vertical = 4.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                visibleItems.forEach { entry ->
                    CalmSubagentRow(
                        entry = entry,
                        run = run,
                        device = device,
                        store = store,
                        onClick = {
                            LeverHaptics.light(view)
                            inspectingId = entry.id
                        },
                        onClarifyRequest = onClarifyRequest,
                    )
                }

                if (items.size > initialLimit) {
                    val hiddenCount = items.size - initialLimit
                    Text(
                        text = if (showAllOverflow) {
                            L("收起其余子 Agent", "Show fewer")
                        } else {
                            L("展开其余 $hiddenCount 个子 Agent", "Show $hiddenCount more")
                        },
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkTertiary,
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                showAllOverflow = !showAllOverflow
                            }
                            .padding(horizontal = 10.dp, vertical = 6.dp),
                    )
                }
            }
        }
    }

    val selectedId = inspectingId
    if (selectedId != null) {
        SubagentDetailBottomSheet(
            run = run,
            items = items,
            initialSelectedId = selectedId,
            device = device,
            spaceId = spaceId,
            store = store,
            onDismiss = { inspectingId = null },
            onOpenManagedTopic = onOpenManagedTopic,
            onClarifyRequest = onClarifyRequest,
        )
    }
}

@Composable
private fun CalmSubagentRow(
    entry: UnifiedSubagentEntry,
    run: ArchiveRecord,
    device: DeviceInfo?,
    store: LeverStore,
    onClick: () -> Unit,
    onClarifyRequest: (suspend (ArchiveRecord, String) -> Result<ArchiveRecord>)?,
) {
    val colors = LeverTheme.colors
    val duration = rememberSubagentDurationLabel(entry)

    Column(
        modifier = Modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(10.dp))
                .iosPressClickable(onClick = onClick)
                .padding(horizontal = 8.dp, vertical = 7.dp),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Box(
                modifier = Modifier
                    .padding(top = 3.dp)
                    .size(14.dp),
                contentAlignment = Alignment.Center,
            ) {
                SubagentGlyph(entry = entry)
            }

            Column(
                modifier = Modifier.weight(1f),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                Text(
                    text = entry.title,
                    fontSize = 13.sp,
                    fontWeight = FontWeight.Medium,
                    color = colors.inkPrimary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                entry.inlineSubtitle?.let { sub ->
                    Text(
                        text = sub,
                        fontSize = 12.sp,
                        color = when {
                            entry.status == "failed" -> colors.unreadRed
                            entry.isWaiting -> colors.approvalAmber
                            else -> colors.inkTertiary
                        },
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            if (duration != null) {
                Text(
                    text = duration,
                    fontSize = 11.5.sp,
                    style = TabularNumberStyle,
                    color = colors.inkTertiary,
                    modifier = Modifier.padding(top = 1.dp),
                )
            } else {
                Icon(
                    imageVector = Icons.Outlined.ChevronRight,
                    contentDescription = null,
                    tint = colors.inkTertiary.copy(alpha = 0.7f),
                    modifier = Modifier
                        .padding(top = 2.dp)
                        .size(15.dp),
                )
            }
        }

        if (entry.pendingRequests.isNotEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 6.dp, end = 6.dp, bottom = 6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                entry.pendingRequests.forEach { req ->
                    InteractiveRequestCard(
                        uploadStore = store,
                        uploadDevice = device?.id,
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
            }
        }
    }
}

@Composable
private fun SubagentGlyph(entry: UnifiedSubagentEntry) {
    val colors = LeverTheme.colors
    when {
        entry.isWaiting -> Box(
            modifier = Modifier
                .size(6.5.dp)
                .clip(CircleShape)
                .background(colors.approvalAmber),
        )
        entry.isActive -> CircularProgressIndicator(
            modifier = Modifier.size(11.dp),
            strokeWidth = 1.7.dp,
            color = colors.runningEmerald,
        )
        entry.status == "failed" -> Box(
            modifier = Modifier
                .size(6.5.dp)
                .clip(CircleShape)
                .background(colors.unreadRed),
        )
        entry.status == "completed" -> Icon(
            imageVector = Icons.Outlined.Check,
            contentDescription = null,
            tint = colors.inkTertiary,
            modifier = Modifier.size(13.dp),
        )
        else -> Box(
            modifier = Modifier
                .size(6.dp)
                .clip(CircleShape)
                .background(colors.inkTertiary.copy(alpha = 0.6f)),
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SubagentDetailBottomSheet(
    run: ArchiveRecord,
    items: List<UnifiedSubagentEntry>,
    initialSelectedId: String,
    device: DeviceInfo?,
    spaceId: String?,
    store: LeverStore,
    onDismiss: () -> Unit,
    onOpenManagedTopic: ((CreatedTopicRef) -> Unit)?,
    onClarifyRequest: (suspend (ArchiveRecord, String) -> Result<ArchiveRecord>)?,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    var selectedId by remember(initialSelectedId) { mutableStateOf(initialSelectedId) }
    val selected = items.firstOrNull { it.id == selectedId } ?: items.first()
    var promptExpanded by remember(selected.id) { mutableStateOf(false) }
    val duration = rememberSubagentDurationLabel(selected)

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .fillMaxHeight(0.84f),
        ) {
            // Header
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = L("子 Agent", "Subagent"),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                )
                IconButton(
                    onClick = onDismiss,
                    modifier = Modifier.size(32.dp),
                ) {
                    Icon(
                        imageVector = Icons.Outlined.Close,
                        contentDescription = L("关闭", "Close"),
                        tint = colors.inkSecondary,
                        modifier = Modifier.size(18.dp),
                    )
                }
            }

            // Sibling Switcher
            if (items.size > 1) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .horizontalScroll(rememberScrollState())
                        .padding(horizontal = 14.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    items.forEach { item ->
                        val isSel = item.id == selected.id
                        val dotColor = when {
                            item.isWaiting -> colors.approvalAmber
                            item.isActive -> colors.runningEmerald
                            item.status == "failed" -> colors.unreadRed
                            else -> colors.inkTertiary.copy(alpha = 0.55f)
                        }
                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(if (isSel) colors.surfaceInset else Color.Transparent)
                                .iosPressClickable {
                                    LeverHaptics.light(view)
                                    selectedId = item.id
                                }
                                .padding(horizontal = 10.dp, vertical = 6.dp),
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
                                text = item.shortTitle,
                                fontSize = 12.sp,
                                fontWeight = if (isSel) FontWeight.SemiBold else FontWeight.Normal,
                                color = if (isSel) colors.inkPrimary else colors.inkSecondary,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }

            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)

            // Body
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                if (device != null && (!device.online || device.revoked)) {
                    Text(
                        text = L("宿主机离线 · 当前展示最近同步快照", "Host offline · Showing latest synced snapshot"),
                        fontSize = 12.sp,
                        color = colors.inkTertiary,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(9.dp))
                            .background(colors.surfaceInset)
                            .padding(horizontal = 10.dp, vertical = 7.dp),
                    )
                }

                // Title + Quiet Meta Row
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    Text(
                        text = selected.title,
                        fontSize = 15.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                    )
                    val metaParts = listOfNotNull(
                        selected.model,
                        if (selected.origin == SubagentOrigin.MANAGED) L("托管", "Managed") else L("原生", "Native"),
                        runStatusLabel(selected.status),
                        duration,
                    )
                    Text(
                        text = metaParts.joinToString(" · "),
                        fontSize = 12.sp,
                        style = TabularNumberStyle,
                        color = when {
                            selected.isWaiting -> colors.approvalAmber
                            selected.isActive -> colors.runningEmerald
                            selected.status == "failed" -> colors.unreadRed
                            else -> colors.inkSecondary
                        },
                    )
                }

                // Inline Pending Requests
                if (selected.pendingRequests.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        selected.pendingRequests.forEach { req ->
                            InteractiveRequestCard(
                                uploadStore = store,
                                uploadDevice = device?.id,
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
                                onClarify = onClarifyRequest?.let { handler ->
                                    { question -> handler(req, question) }
                                },
                            )
                        }
                    }
                }

                // Live Progress
                val liveProgress = if (selected.origin == SubagentOrigin.NATIVE) {
                    selected.progress?.takeIf { selected.resultText.isNullOrBlank() }
                } else {
                    selected.progress?.takeIf { selected.isActive }
                }
                if (!liveProgress.isNullOrBlank()) {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text(
                            text = L("最近进展", "Latest progress"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkTertiary,
                        )
                        Text(
                            text = liveProgress,
                            fontSize = 13.sp,
                            color = colors.inkPrimary,
                        )
                    }
                }

                // Collapsible Prompt
                if (!selected.prompt.isNullOrBlank()) {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            Text(
                                text = L("任务指令", "Task prompt"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkTertiary,
                            )
                            if (selected.prompt.length > 90) {
                                Text(
                                    text = if (promptExpanded) L("收起", "Collapse") else L("展开", "Expand"),
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(RoundedCornerShape(6.dp))
                                        .iosPressClickable { promptExpanded = !promptExpanded }
                                        .padding(horizontal = 4.dp, vertical = 2.dp),
                                )
                            }
                        }
                        Text(
                            text = selected.prompt,
                            fontSize = 13.sp,
                            color = colors.inkSecondary,
                            maxLines = if (promptExpanded) Int.MAX_VALUE else 3,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }

                // Markdown Report
                val reportText = if (selected.origin == SubagentOrigin.MANAGED) {
                    selected.progress?.takeIf { !selected.isActive }
                } else {
                    selected.resultText
                }
                if (!reportText.isNullOrBlank()) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text(
                            text = if (selected.status == "failed") L("错误详情", "Error") else L("回传报告", "Report"),
                            fontSize = 11.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkTertiary,
                        )
                        MarkdownContentView(
                            text = reportText,
                            isStreaming = selected.isActive,
                            inverted = false,
                            spaceId = spaceId,
                            deviceId = device?.id,
                            imageLoader = store.imagePipeline.imageLoader,
                            modifier = Modifier.fillMaxWidth(),
                        )
                    }
                }
            }

            // Honest Bottom Capability Footer
            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(colors.surface)
                    .padding(horizontal = 16.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                val target = selected.managedTarget
                if (selected.origin == SubagentOrigin.MANAGED && target != null && onOpenManagedTopic != null) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(colors.surfaceInset)
                            .iosPressClickable {
                                LeverHaptics.light(view)
                                onDismiss()
                                onOpenManagedTopic(CreatedTopicRef(target.sessionId, target.chatId, selected.title))
                            }
                            .padding(horizontal = 10.dp, vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Text(
                            text = L("进入完整对话", "Open full thread"),
                            fontSize = 12.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.inkPrimary,
                        )
                        Icon(
                            imageVector = Icons.Outlined.NorthEast,
                            contentDescription = null,
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(13.dp),
                        )
                    }
                    Text(
                        text = runStatusLabel(selected.status),
                        fontSize = 12.sp,
                        color = colors.inkTertiary,
                    )
                } else {
                    Text(
                        text = L("由运行时原生管理 · 随主轮次结束", "Managed by runtime · ends with parent turn"),
                        fontSize = 12.sp,
                        color = colors.inkTertiary,
                    )
                }
            }
        }
    }
}
