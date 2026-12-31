package app.lever.mobile.ui.chat

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.CheckCircle
import androidx.compose.material.icons.outlined.Description
import androidx.compose.material.icons.outlined.FlashOff
import androidx.compose.material.icons.outlined.KeyboardArrowUp
import androidx.compose.material.icons.outlined.Schedule
import androidx.compose.material.icons.outlined.Stop
import androidx.compose.material.icons.outlined.StopCircle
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
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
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
import app.lever.mobile.model.DeviceInfo
import app.lever.mobile.model.LeverDate
import app.lever.mobile.model.RunBackgroundTask
import app.lever.mobile.theme.LeverHaptics
import app.lever.mobile.theme.LeverTheme
import app.lever.mobile.theme.MonoCodeFamily
import app.lever.mobile.theme.TabularNumberStyle
import app.lever.mobile.theme.iosPressClickable
import kotlinx.coroutines.delay
import java.time.Instant

internal fun canStopBackgroundWaiting(
    run: ArchiveRecord?,
    device: DeviceInfo?,
    readOnly: Boolean = false,
): Boolean {
    if (readOnly || run == null || !run.isBackgroundWaiting || run.canFinishWaiting != true) return false
    if (device == null || !device.online || device.revoked || device.draining) return false
    if (device.node?.draining == true || device.node?.readOnlyFs == true) return false
    return true
}

internal fun earliestBackgroundTaskStart(
    run: ArchiveRecord,
    tasks: List<RunBackgroundTask>,
): Instant? {
    var earliest: Instant? = null
    for (task in tasks) {
        val parsed = LeverDate.parse(task.startedAt) ?: continue
        if (earliest == null || parsed.isBefore(earliest)) {
            earliest = parsed
        }
    }
    return earliest ?: LeverDate.parse(run.startedAt) ?: LeverDate.parse(run.createdAt)
}

internal fun formatBackgroundTaskElapsed(start: Instant?, now: Instant): String {
    if (start == null) return ""
    val totalSeconds = (now.epochSecond - start.epochSecond).coerceAtLeast(0L)
    val hours = totalSeconds / 3600L
    val minutes = (totalSeconds % 3600L) / 60L
    val seconds = totalSeconds % 60L
    return when {
        hours > 0L -> "${hours}h ${minutes}m"
        minutes > 0L -> "${minutes}m ${seconds}s"
        else -> "${seconds}s"
    }
}

internal fun backgroundTaskSummaryTitle(tasks: List<RunBackgroundTask>): String {
    if (tasks.size == 1) {
        val trimmed = tasks.first().title.trim()
        if (trimmed.isNotEmpty()) return trimmed
    }
    return L("${tasks.size} 个后台任务运行中", "${tasks.size} background tasks running")
}

internal fun backgroundTaskKindLabel(kind: String): String = when (kind) {
    "schedule" -> L("定时", "Schedule")
    "subagent" -> L("子任务", "Subagent")
    "monitor" -> L("监听", "Monitor")
    else -> L("命令", "Command")
}

internal fun quietDurationLabel(silentSince: String?, now: Instant): String? {
    val parsed = LeverDate.parse(silentSince) ?: return null
    val mins = ((now.epochSecond - parsed.epochSecond) / 60L).coerceAtLeast(1L)
    return L("已静默 $mins 分钟", "Quiet for ${mins}m")
}

/**
 * Compact background-tasks status strip above the Composer mirroring Web BackgroundTasksDock
 * and iOS BackgroundTasksBarView, with an expandable detail bottom sheet.
 */
@Composable
fun BackgroundTasksBar(
    run: ArchiveRecord?,
    canStop: Boolean,
    isStopping: Boolean,
    onStop: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val activeTasks = remember(run?.id, run?.status, run?.backgroundTasks) {
        if (run?.isBackgroundWaiting == true) run.activeBackgroundTasks else emptyList()
    }
    var showDetailSheet by remember(run?.id) { mutableStateOf(false) }

    LaunchedEffect(activeTasks.isEmpty()) {
        if (activeTasks.isEmpty()) {
            showDetailSheet = false
        }
    }

    AnimatedVisibility(
        visible = run != null && activeTasks.isNotEmpty(),
        enter = fadeIn() + slideInVertically(initialOffsetY = { it / 2 }),
        exit = fadeOut() + slideOutVertically(targetOffsetY = { it / 2 }),
        modifier = modifier,
    ) {
        val activeRun = run ?: return@AnimatedVisibility
        val colors = LeverTheme.colors
        val view = LocalView.current
        val hasQuiet = activeTasks.any { it.isQuiet }
        val earliestStart = remember(activeRun.id, activeRun.startedAt, activeRun.createdAt, activeTasks) {
            earliestBackgroundTaskStart(activeRun, activeTasks)
        }
        var nowEpochSec by remember(activeRun.id) { mutableLongStateOf(Instant.now().epochSecond) }
        LaunchedEffect(activeRun.id, activeTasks.isNotEmpty()) {
            while (activeTasks.isNotEmpty()) {
                nowEpochSec = Instant.now().epochSecond
                delay(1000L)
            }
        }
        val elapsed = formatBackgroundTaskElapsed(earliestStart, Instant.ofEpochSecond(nowEpochSec))
        val shape = RoundedCornerShape(16.dp)
        val borderColor = if (hasQuiet) colors.approvalAmber.copy(alpha = 0.34f) else colors.hairlineStrong

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 4.dp)
                .clip(shape)
                .background(colors.surface)
                .border(0.5.dp, borderColor, shape)
                .padding(start = 12.dp, end = if (canStop) 8.dp else 12.dp, top = 6.dp, bottom = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                modifier = Modifier
                    .weight(1f)
                    .iosPressClickable {
                        LeverHaptics.light(view)
                        showDetailSheet = true
                    }
                    .padding(vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Row(
                    modifier = Modifier.weight(1f),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(7.dp)
                            .clip(CircleShape)
                            .background(if (hasQuiet) colors.approvalAmber else colors.runningEmerald),
                    )
                    Text(
                        text = backgroundTaskSummaryTitle(activeTasks),
                        fontSize = 13.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkPrimary,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (hasQuiet) {
                        Text(
                            text = L("暂无新输出", "Quiet"),
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Medium,
                            color = colors.approvalAmber,
                            maxLines = 1,
                        )
                    }
                }
                if (elapsed.isNotEmpty()) {
                    Text(
                        text = elapsed,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = colors.inkTertiary,
                        style = TabularNumberStyle,
                        maxLines = 1,
                    )
                }
                Icon(
                    imageVector = Icons.Outlined.KeyboardArrowUp,
                    contentDescription = L("查看后台任务详情", "View background tasks"),
                    tint = colors.inkTertiary,
                    modifier = Modifier.size(16.dp),
                )
            }

            if (canStop) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(colors.surfaceInset)
                        .iosPressClickable(enabled = !isStopping) {
                            LeverHaptics.reject(view)
                            onStop()
                        }
                        .padding(horizontal = 9.dp, vertical = 5.dp),
                ) {
                    if (isStopping) {
                        CircularProgressIndicator(
                            modifier = Modifier.size(10.dp),
                            strokeWidth = 1.5.dp,
                            color = colors.inkSecondary,
                        )
                    } else {
                        Icon(
                            imageVector = Icons.Outlined.Stop,
                            contentDescription = null,
                            tint = colors.inkPrimary,
                            modifier = Modifier.size(12.dp),
                        )
                    }
                    Text(
                        text = if (isStopping) L("停止中", "Stopping") else L("停止", "Stop"),
                        fontSize = 11.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = colors.inkPrimary,
                        maxLines = 1,
                    )
                }
            }
        }

        if (showDetailSheet && activeTasks.isNotEmpty()) {
            BackgroundTasksDetailSheet(
                run = activeRun,
                tasks = activeTasks,
                canStop = canStop,
                isStopping = isStopping,
                onDismiss = { showDetailSheet = false },
                onStop = {
                    showDetailSheet = false
                    onStop()
                },
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun BackgroundTasksDetailSheet(
    run: ArchiveRecord,
    tasks: List<RunBackgroundTask>,
    canStop: Boolean,
    isStopping: Boolean,
    onDismiss: () -> Unit,
    onStop: () -> Unit,
) {
    val colors = LeverTheme.colors
    val view = LocalView.current
    var nowEpochSec by remember(run.id) { mutableLongStateOf(Instant.now().epochSecond) }
    LaunchedEffect(run.id) {
        while (true) {
            nowEpochSec = Instant.now().epochSecond
            delay(1000L)
        }
    }
    val nowInstant = Instant.ofEpochSecond(nowEpochSec)

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = colors.canvas,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false),
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding(),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp),
            ) {
                if (canStop) {
                    Text(
                        text = if (isStopping) L("停止中", "Stopping") else L("停止等待", "Stop Waiting"),
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = if (isStopping) colors.inkTertiary else colors.unreadRed,
                        modifier = Modifier
                            .align(Alignment.CenterStart)
                            .clip(RoundedCornerShape(8.dp))
                            .iosPressClickable(enabled = !isStopping) {
                                LeverHaptics.reject(view)
                                onStop()
                            }
                            .padding(horizontal = 6.dp, vertical = 4.dp),
                    )
                }

                Text(
                    text = L("后台任务", "Background Tasks"),
                    style = MaterialTheme.typography.titleMedium,
                    color = colors.inkPrimary,
                    modifier = Modifier.align(Alignment.Center),
                )

                Text(
                    text = L("完成", "Done"),
                    fontSize = 14.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = colors.inkPrimary,
                    modifier = Modifier
                        .align(Alignment.CenterEnd)
                        .clip(RoundedCornerShape(8.dp))
                        .iosPressClickable {
                            LeverHaptics.light(view)
                            onDismiss()
                        }
                        .padding(horizontal = 6.dp, vertical = 4.dp),
                )
            }

            HorizontalDivider(color = colors.hairline, thickness = 0.5.dp, modifier = Modifier.padding(top = 6.dp))

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 520.dp)
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                tasks.forEach { task ->
                    val taskStart = LeverDate.parse(task.startedAt) ?: LeverDate.parse(run.startedAt)
                    val elapsed = formatBackgroundTaskElapsed(taskStart, nowInstant)
                    val command = task.command?.trim().orEmpty()
                    val redirectTarget = task.redirectTarget?.trim().orEmpty()
                    val outputPreview = task.outputPreview?.trim().orEmpty()

                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(14.dp))
                            .background(colors.surfaceElevated)
                            .border(0.5.dp, colors.hairline, RoundedCornerShape(14.dp))
                            .padding(12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(7.dp),
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(7.dp)
                                    .clip(CircleShape)
                                    .background(if (task.isQuiet) colors.approvalAmber else colors.runningEmerald),
                            )
                            Text(
                                text = task.title.trim().ifEmpty { backgroundTaskKindLabel(task.kind) },
                                fontSize = 14.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = colors.inkPrimary,
                                maxLines = 2,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            Text(
                                text = backgroundTaskKindLabel(task.kind),
                                fontSize = 11.sp,
                                fontWeight = FontWeight.Medium,
                                color = colors.inkSecondary,
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 7.dp, vertical = 2.dp),
                            )
                        }

                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (elapsed.isNotEmpty()) {
                                Text(
                                    text = elapsed,
                                    fontSize = 12.sp,
                                    color = colors.inkTertiary,
                                    style = TabularNumberStyle,
                                )
                            }
                            if (task.isQuiet) {
                                Text(
                                    text = quietDurationLabel(task.silentSince, nowInstant)
                                        ?: L("暂无新输出", "No recent output"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = colors.approvalAmber,
                                )
                            } else if (task.autoCallback != false) {
                                Text(
                                    text = L("完成后自动汇总", "Auto-resumes when done"),
                                    fontSize = 12.sp,
                                    color = colors.inkTertiary,
                                )
                            }
                        }

                        if (command.isNotEmpty()) {
                            Text(
                                text = command,
                                fontSize = 11.5.sp,
                                fontFamily = MonoCodeFamily,
                                color = colors.inkSecondary,
                                maxLines = 3,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(colors.surfaceInset)
                                    .padding(horizontal = 9.dp, vertical = 6.dp),
                            )
                        }

                        if (redirectTarget.isNotEmpty()) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(5.dp),
                            ) {
                                Icon(
                                    imageVector = Icons.Outlined.Description,
                                    contentDescription = null,
                                    tint = colors.inkSecondary,
                                    modifier = Modifier.size(13.dp),
                                )
                                Text(
                                    text = L("输出重定向至 $redirectTarget", "Output redirected to $redirectTarget"),
                                    fontSize = 11.5.sp,
                                    color = colors.inkSecondary,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }

                        if (outputPreview.isNotEmpty()) {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .heightIn(max = 160.dp)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(colors.surfaceInset)
                                    .verticalScroll(rememberScrollState())
                                    .padding(10.dp),
                            ) {
                                SelectionContainer {
                                    Text(
                                        text = outputPreview,
                                        fontSize = 11.5.sp,
                                        lineHeight = 16.sp,
                                        fontFamily = MonoCodeFamily,
                                        color = colors.inkPrimary,
                                        modifier = Modifier.fillMaxWidth(),
                                    )
                                }
                            }
                        } else if (task.isQuiet) {
                            Text(
                                text = L(
                                    "该任务当前暂无新终端输出，仍在后台继续运行中。你也可以随时手动停止等待。",
                                    "No new terminal output yet; task is still running in the background. You can stop waiting at any time.",
                                ),
                                fontSize = 12.sp,
                                color = colors.inkSecondary,
                            )
                        }
                    }
                }

                Text(
                    text = L(
                        "后台任务完成后本轮会自动继续并汇总结果；如果提前停止，本轮会结束等待且不再自动回调。",
                        "This turn will automatically resume and summarize once background tasks finish. Stopping ends waiting and disables automatic callback.",
                    ),
                    fontSize = 12.sp,
                    color = colors.inkTertiary,
                    modifier = Modifier.padding(horizontal = 4.dp),
                )
                Spacer(Modifier.height(4.dp))
            }
        }
    }
}

@Composable
fun BackgroundOutcomeNotice(
    outcome: String,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    when (outcome) {
        "completed" -> {
            Row(
                modifier = modifier.padding(top = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                Icon(
                    imageVector = Icons.Outlined.CheckCircle,
                    contentDescription = null,
                    tint = colors.runningEmerald,
                    modifier = Modifier.size(13.dp),
                )
                Text(
                    text = L("后台任务已完成并自动汇总", "Background tasks completed and resumed automatically"),
                    fontSize = 11.5.sp,
                    color = colors.inkTertiary,
                )
            }
        }

        "stopped" -> BackgroundOutcomeCard(
            icon = Icons.Outlined.StopCircle,
            text = L(
                "已手动停止后台等待，本轮不会再自动回调。",
                "Background wait stopped manually. This turn will not resume automatically.",
            ),
            modifier = modifier,
        )

        "timed_out" -> BackgroundOutcomeCard(
            icon = Icons.Outlined.Schedule,
            text = L(
                "后台等待已超时结束，本轮不会再自动回调。如需查看结果可发送新消息继续。",
                "Background wait timed out. This turn will not resume automatically. Send a new message to check results.",
            ),
            modifier = modifier,
        )

        "interrupted" -> BackgroundOutcomeCard(
            icon = Icons.Outlined.FlashOff,
            text = L(
                "后台等待因连接或进程中断结束，本轮不会再自动回调。",
                "Background wait ended due to interruption. This turn will not resume automatically.",
            ),
            modifier = modifier,
        )
    }
}

@Composable
private fun BackgroundOutcomeCard(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    text: String,
    modifier: Modifier = Modifier,
) {
    val colors = LeverTheme.colors
    val shape = RoundedCornerShape(10.dp)
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(colors.surfaceInset)
            .border(0.5.dp, colors.hairline, shape)
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(7.dp),
        verticalAlignment = Alignment.Top,
    ) {
        Icon(
            imageVector = icon,
            contentDescription = null,
            tint = colors.inkSecondary,
            modifier = Modifier
                .padding(top = 1.dp)
                .size(14.dp),
        )
        Text(
            text = text,
            fontSize = 12.5.sp,
            lineHeight = 17.5.sp,
            color = colors.inkSecondary,
        )
    }
}
