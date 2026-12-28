package app.lever.mobile.ui.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverUiState
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.TabularNumberStyle
import kotlinx.coroutines.launch

@Composable
fun ComparisonTimelineCard(
    comparison: ComparisonRecord,
    deviceId: String,
    isPrivate: Boolean,
    canMutate: Boolean,
    store: LeverStore,
    state: LeverUiState,
    onOpenTopic: (topicId: String, agentId: String, chatId: String) -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    val scope = rememberCoroutineScope()

    val key = store.comparisonKey(deviceId, comparison.id)
    val results = state.comparisonResultsByKey[key].orEmpty()
    val isLoading = key in state.loadingComparisonKeys
    val isWorktreeMode = comparison.mode == "worktree"
    val decision = comparison.decision

    var selectedSessionId by remember(comparison.id) { mutableStateOf<String?>(null) }
    var mutating by remember(comparison.id) { mutableStateOf(false) }
    var showStrategyMenu by remember(comparison.id) { mutableStateOf(false) }
    var blockedPreflight by remember(comparison.id) { mutableStateOf<ComparisonAdoptPreflight?>(null) }

    LaunchedEffect(comparison.id) {
        if (results.isEmpty()) {
            store.loadComparisonResults(deviceId, comparison.id)
        }
    }

    val activeResult = remember(results, selectedSessionId, decision?.winnerSessionId) {
        selectedSessionId?.let { sid -> results.firstOrNull { it.session.id == sid } }
            ?: decision?.winnerSessionId?.let { wid -> results.firstOrNull { it.session.id == wid } }
            ?: results.firstOrNull()
    }
    val completedCount = remember(results) { results.count { it.run.status == "completed" } }
    val mixedAgents = remember(results) { results.mapNotNull { it.session.agentId }.toSet().size > 1 }

    fun runAdopt(sessionId: String, strategy: String) {
        if (mutating) return
        mutating = true
        scope.launch {
            val res = store.adoptComparison(
                deviceId = deviceId,
                chatId = comparison.chatId,
                isPrivate = isPrivate,
                comparisonId = comparison.id,
                sessionId = sessionId,
                strategy = strategy,
            )
            mutating = false
            res.onSuccess { updated ->
                val cleaned = updated.decision?.cleanedWorktrees ?: 0
                val msg = when (updated.decision?.strategy) {
                    "apply_to_base" -> L("已合入当前目录并清理 $cleaned 个 Worktree", "Applied & cleaned $cleaned worktrees")
                    "keep_worktree" -> L("已保留胜出 Worktree 并清理 $cleaned 个淘汰 Worktree", "Kept winner worktree & cleaned $cleaned")
                    else -> L("已采纳该方案", "Adopted candidate")
                }
                store.showBanner(msg)
            }.onFailure { err ->
                store.showBanner(err.message ?: L("采纳失败", "Failed to adopt"))
            }
        }
    }

    fun runPrimaryAdopt(sessionId: String) {
        if (mutating) return
        if (!isWorktreeMode) {
            runAdopt(sessionId, "adopt_topic")
            return
        }
        mutating = true
        scope.launch {
            val pfRes = store.preflightAdoptComparison(deviceId, comparison.id, sessionId)
            pfRes.onSuccess { pf ->
                if (pf.canApplyToBase) {
                    mutating = false
                    runAdopt(sessionId, "apply_to_base")
                } else {
                    mutating = false
                    blockedPreflight = pf
                }
            }.onFailure { err ->
                mutating = false
                store.showBanner(err.message ?: L("预检失败", "Preflight failed"))
            }
        }
    }

    fun runDiscard() {
        if (mutating) return
        mutating = true
        scope.launch {
            val res = store.discardComparison(
                deviceId = deviceId,
                chatId = comparison.chatId,
                isPrivate = isPrivate,
                comparisonId = comparison.id,
            )
            mutating = false
            res.onSuccess { updated ->
                val cleaned = updated.decision?.cleanedWorktrees ?: 0
                store.showBanner(L("已清理 $cleaned 个临时 Worktree", "Cleaned $cleaned temporary worktrees"))
            }.onFailure { err ->
                store.showBanner(err.message ?: L("清理失败", "Failed to clean up"))
            }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(colors.surface)
            .border(0.5.dp, colors.hairlineStrong, RoundedCornerShape(14.dp)),
    ) {
        // Prompt preview
        val prompt = comparison.message.input.trim()
        if (prompt.isNotEmpty()) {
            Text(
                text = prompt,
                style = MaterialTheme.typography.bodyMedium,
                color = colors.inkPrimary,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
            )
            HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
        }

        // Toolbar
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Icon(
                imageVector = if (isWorktreeMode) Icons.Outlined.AccountTree else Icons.Outlined.CompareArrows,
                contentDescription = null,
                tint = colors.inkPrimary,
                modifier = Modifier.size(15.dp),
            )
            Text(
                text = if (isWorktreeMode) L("隔离实作对比", "Isolated Compare") else L("多模型对比", "Compare"),
                style = MaterialTheme.typography.labelLarge.copy(fontWeight = FontWeight.SemiBold),
                color = colors.inkPrimary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (decision != null) {
                val badgeText = when {
                    decision.status == "discarded" -> L("已放弃", "Discarded")
                    decision.strategy == "apply_to_base" -> L("已合入", "Applied")
                    decision.strategy == "keep_worktree" -> L("保留 Worktree", "Kept WT")
                    else -> L("已采纳", "Adopted")
                }
                Text(
                    text = badgeText,
                    fontSize = 11.sp,
                    color = if (decision.status == "adopted") colors.runningEmerald else colors.inkTertiary,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .padding(horizontal = 7.dp, vertical = 2.dp),
                )
            }
            Spacer(Modifier.weight(1f))
            Text(
                text = "$completedCount/${maxOf(comparison.sessionIds.size, results.size)}",
                style = TabularNumberStyle.copy(fontSize = 11.sp),
                color = colors.inkTertiary,
            )
            if (isWorktreeMode && decision == null && canMutate) {
                Icon(
                    imageVector = Icons.Outlined.DeleteOutline,
                    contentDescription = L("放弃并清理", "Discard and clean"),
                    tint = colors.inkTertiary,
                    modifier = Modifier
                        .size(20.dp)
                        .clickable(enabled = !mutating) {
                            LeverHaptics.light(view)
                            runDiscard()
                        },
                )
            }
            Icon(
                imageVector = Icons.Outlined.Refresh,
                contentDescription = L("刷新", "Refresh"),
                tint = colors.inkTertiary,
                modifier = Modifier
                    .size(18.dp)
                    .clickable(enabled = !isLoading) {
                        LeverHaptics.light(view)
                        scope.launch { store.loadComparisonResults(deviceId, comparison.id) }
                    },
            )
        }

        HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)

        if (results.isEmpty()) {
            Row(
                modifier = Modifier.padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                if (isLoading) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(14.dp),
                        strokeWidth = 1.5.dp,
                        color = colors.inkTertiary,
                    )
                }
                Text(
                    text = if (isLoading) L("正在加载对比结果…", "Loading comparison…") else L("暂无结果", "No results yet"),
                    fontSize = 12.sp,
                    color = colors.inkTertiary,
                )
            }
        } else {
            // Contender tabs
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                results.forEachIndexed { index, item ->
                    val selected = item.session.id == activeResult?.session?.id
                    val isWinner = decision?.status == "adopted" && decision.winnerSessionId == item.session.id
                    val isEliminated = decision != null && !isWinner
                    val agent = item.session.agentId?.let { store.agentRecord(deviceId, it) }
                    val slotIdx = (item.session.comparison?.slotIndex ?: index) + 1
                    val modelLabel = item.session.comparison?.modelName?.takeIf { it.isNotBlank() }
                        ?: item.run.model?.takeIf { it.isNotBlank() }
                        ?: item.run.provider.orEmpty()
                    val tabLabel = if (mixedAgents) {
                        agent?.title?.takeIf { it.isNotBlank() } ?: item.session.agentId.orEmpty()
                    } else {
                        if (modelLabel.isNotBlank()) "#$slotIdx $modelLabel" else "#$slotIdx"
                    }
                    Row(
                        modifier = Modifier
                            .alpha(if (isEliminated && !selected) 0.55f else 1f)
                            .clip(CircleShape)
                            .background(if (selected) colors.inkPrimary else colors.surfaceInset)
                            .clickable {
                                LeverHaptics.light(view)
                                selectedSessionId = item.session.id
                            }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        if (isWinner) {
                            Icon(
                                imageVector = Icons.Outlined.Check,
                                contentDescription = null,
                                tint = if (selected) colors.surface else colors.runningEmerald,
                                modifier = Modifier.size(12.dp),
                            )
                        }
                        Text(
                            text = tabLabel,
                            fontSize = 12.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                            color = if (selected) colors.surface else colors.inkPrimary,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
            }

            if (activeResult != null) {
                HorizontalDivider(thickness = 0.5.dp, color = colors.hairline)
                val targetAgentId = activeResult.session.agentId.orEmpty()
                val targetChatId = activeResult.session.chatId?.ifEmpty { comparison.chatId } ?: comparison.chatId
                val busyStatus = activeResult.run.status in setOf("queued", "starting", "running", "waiting_user", "cancelling", "unknown")
                val canAdopt = decision == null &&
                    canMutate &&
                    !busyStatus &&
                    activeResult.run.status != "failed" &&
                    (!isWorktreeMode || activeResult.workingCopyState == "ready")

                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    // Header actions
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = activeResult.session.comparison?.modelName?.takeIf { it.isNotBlank() }
                                    ?: activeResult.run.model?.takeIf { it.isNotBlank() }
                                    ?: activeResult.run.provider.orEmpty(),
                                fontSize = 13.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            Text(
                                text = when {
                                    activeResult.workingCopyState == "preparing" -> L("正在准备独立 Worktree…", "Preparing isolated worktree…")
                                    activeResult.workingCopyState == "error" -> activeResult.workingCopyError ?: L("Worktree 准备失败", "Worktree failed")
                                    else -> activeResult.run.status.orEmpty()
                                },
                                fontSize = 11.sp,
                                color = if (activeResult.workingCopyState == "error" || activeResult.run.status == "failed") colors.unreadRed else colors.inkTertiary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                        if (canAdopt) {
                            Box {
                                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                    Row(
                                        modifier = Modifier
                                            .clip(CircleShape)
                                            .background(colors.inkPrimary)
                                            .clickable(enabled = !mutating) {
                                                LeverHaptics.light(view)
                                                runPrimaryAdopt(activeResult.session.id)
                                            }
                                            .padding(horizontal = 10.dp, vertical = 5.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    ) {
                                        Icon(
                                            imageVector = Icons.Outlined.Check,
                                            contentDescription = null,
                                            tint = colors.surface,
                                            modifier = Modifier.size(12.dp),
                                        )
                                        Text(
                                            text = if (mutating) L("采纳中…", "Adopting…") else L("采纳", "Adopt"),
                                            fontSize = 12.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = colors.surface,
                                        )
                                    }
                                    if (isWorktreeMode) {
                                        Box(
                                            modifier = Modifier
                                                .size(26.dp)
                                                .clip(CircleShape)
                                                .background(colors.surfaceInset)
                                                .clickable(enabled = !mutating) { showStrategyMenu = true },
                                            contentAlignment = Alignment.Center,
                                        ) {
                                            Icon(
                                                imageVector = Icons.Outlined.KeyboardArrowDown,
                                                contentDescription = L("更多采纳方式", "More options"),
                                                tint = colors.inkSecondary,
                                                modifier = Modifier.size(16.dp),
                                            )
                                        }
                                    }
                                }
                                DropdownMenu(
                                    expanded = showStrategyMenu,
                                    onDismissRequest = { showStrategyMenu = false },
                                ) {
                                    DropdownMenuItem(
                                        text = { Text(L("合入当前目录并清理全部 Worktree", "Apply to current directory & clean all")) },
                                        onClick = {
                                            showStrategyMenu = false
                                            runAdopt(activeResult.session.id, "apply_to_base")
                                        },
                                    )
                                    DropdownMenuItem(
                                        text = { Text(L("保留胜出 Worktree 继续并清理其余", "Keep winner worktree & clean others")) },
                                        onClick = {
                                            showStrategyMenu = false
                                            runAdopt(activeResult.session.id, "keep_worktree")
                                        },
                                    )
                                }
                            }
                        }
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(colors.surfaceInset)
                                .clickable {
                                    onOpenTopic(activeResult.session.id, targetAgentId, targetChatId)
                                }
                                .padding(horizontal = 9.dp, vertical = 5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp),
                        ) {
                            Text(
                                text = L("话题", "Topic"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkPrimary,
                            )
                            Icon(
                                imageVector = Icons.Outlined.ArrowOutward,
                                contentDescription = null,
                                tint = colors.inkPrimary,
                                modifier = Modifier.size(12.dp),
                            )
                        }
                    }

                    // Outcome badges (diff summary + evidences)
                    val diff = activeResult.run.diff
                    val hasDiff = (diff?.files ?: 0) > 0 || (diff?.additions ?: 0) > 0 || (diff?.deletions ?: 0) > 0
                    val evidences = activeResult.session.evidences.orEmpty()
                    if (hasDiff || evidences.isNotEmpty()) {
                        Row(
                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            if (hasDiff && diff != null) {
                                Text(
                                    text = L("${diff.files ?: 0} 个文件 +${diff.additions ?: 0}/-${diff.deletions ?: 0}", "${diff.files ?: 0} files +${diff.additions ?: 0}/-${diff.deletions ?: 0}"),
                                    style = TabularNumberStyle.copy(fontSize = 11.sp),
                                    color = colors.inkSecondary,
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(colors.surfaceInset)
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                )
                            }
                            evidences.take(3).forEach { ev ->
                                Row(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(colors.surfaceInset)
                                        .padding(horizontal = 8.dp, vertical = 3.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                ) {
                                    val dotColor = when (ev.status) {
                                        "passed" -> colors.runningEmerald
                                        "failed" -> colors.unreadRed
                                        "running", "pending" -> colors.approvalAmber
                                        else -> colors.inkTertiary
                                    }
                                    Box(
                                        modifier = Modifier
                                            .size(6.dp)
                                            .clip(CircleShape)
                                            .background(dotColor),
                                    )
                                    Text(
                                        text = ev.label,
                                        fontSize = 11.sp,
                                        color = colors.inkPrimary,
                                        maxLines = 1,
                                    )
                                }
                            }
                        }
                    }

                    // Reply text preview
                    val replyText = remember(activeResult.run.items, activeResult.run.error) {
                        activeResult.run.items.orEmpty()
                            .filter { it.kind == "message" || it.kind == "text" }
                            .mapNotNull { it.text?.takeIf { s -> s.isNotBlank() } }
                            .joinToString("\n\n")
                    }
                    if (replyText.isNotBlank()) {
                        Text(
                            text = replyText,
                            style = MaterialTheme.typography.bodyMedium,
                            color = colors.inkPrimary,
                            maxLines = 10,
                            overflow = TextOverflow.Ellipsis,
                        )
                    } else if (!activeResult.run.error.isNullOrBlank()) {
                        Text(
                            text = activeResult.run.error,
                            fontSize = 12.sp,
                            color = colors.unreadRed,
                        )
                    } else {
                        Text(
                            text = L("暂无回复", "No reply yet"),
                            fontSize = 12.sp,
                            color = colors.inkTertiary,
                        )
                    }
                }
            }
        }
    }

    val pf = blockedPreflight
    if (pf != null) {
        AlertDialog(
            onDismissRequest = { blockedPreflight = null },
            title = { Text(L("当前目录暂无法直接合入", "Cannot Apply Directly")) },
            text = { Text(pf.applyBlocker ?: L("请改用保留胜出 Worktree 继续", "Keep winner worktree instead")) },
            confirmButton = {
                TextButton(onClick = {
                    blockedPreflight = null
                    runAdopt(pf.sessionId, "keep_worktree")
                }) {
                    Text(L("保留胜出 Worktree 继续", "Keep Winner Worktree"))
                }
            },
            dismissButton = {
                TextButton(onClick = { blockedPreflight = null }) {
                    Text(L("取消", "Cancel"))
                }
            },
        )
    }
}
