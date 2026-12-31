package app.lever.mobile.model

import androidx.compose.runtime.Immutable
import app.lever.mobile.i18n.L
import app.lever.mobile.store.PendingAttentionRequestItem
import app.lever.mobile.store.PendingScriptDecisionItem
import java.text.SimpleDateFormat
import java.util.Calendar
import java.util.Date
import java.util.Locale

enum class MasterAttentionDomain {
    BLOCKER,
    AUTOMATION,
    WORKS,
    ;

    val label: String
        get() = when (this) {
            BLOCKER -> L("阻塞", "Blockers")
            AUTOMATION -> L("自动化", "Automations")
            WORKS -> L("工作", "Works")
        }
}

enum class MasterAttentionFilter {
    ALL,
    BLOCKER,
    AUTOMATION,
    WORKS,
    ;

    val label: String
        get() = when (this) {
            ALL -> L("全部", "All")
            BLOCKER -> L("阻塞", "Blockers")
            AUTOMATION -> L("自动化", "Automations")
            WORKS -> L("工作", "Works")
        }
}

enum class MasterAttentionBadgeTone {
    ATTENTION,
    DANGER,
    INFO,
    NEUTRAL,
}

sealed interface MasterAttentionKind {
    data class Request(val item: PendingAttentionRequestItem) : MasterAttentionKind
    data class Script(val item: PendingScriptDecisionItem) : MasterAttentionKind
    data class AutomationRunItem(
        val deviceId: String,
        val deviceName: String,
        val run: AutomationRun,
        val plan: Automation?,
        val online: Boolean,
        val canControl: Boolean,
    ) : MasterAttentionKind

    data class WorkTaskItem(
        val task: UnifiedTaskItem,
        val reason: WorkAttentionReason,
        val online: Boolean,
        val canControl: Boolean,
    ) : MasterAttentionKind
}

enum class WorkAttentionReason {
    ATTENTION,
    DEADLINE,
    REVIEW,
    TRIAGE,
}

@Immutable
data class MasterAttentionItem(
    val id: String,
    val domain: MasterAttentionDomain,
    val kind: MasterAttentionKind,
    val deviceId: String,
    val deviceName: String,
    val agentId: String?,
    val agentName: String,
    val agentAvatar: String?,
    val agentAvatarSpec: AvatarSpec?,
    val title: String,
    val subtitle: String,
    val badge: String,
    val badgeTone: MasterAttentionBadgeTone,
    val timeText: String,
    val sortTimestamp: Double,
    val isOnline: Boolean,
    val canControl: Boolean,
) {
    val isBlocker: Boolean get() = domain == MasterAttentionDomain.BLOCKER
    val canQuickActRow: Boolean get() = !isBlocker && isOnline && canControl
    val isPendingDecisionAutomation: Boolean
        get() {
            val auto = kind as? MasterAttentionKind.AutomationRunItem ?: return false
            if (!auto.run.pendingNotificationRunId.isNullOrEmpty()) return true
            val hasFollowUp = (auto.run.replyCount ?: 0) > 0 ||
                (!auto.run.latestRunId.isNullOrEmpty() && !auto.run.execution?.runId.isNullOrEmpty() && auto.run.latestRunId != auto.run.execution?.runId)
            val status = if (hasFollowUp && !auto.run.latestStatus.isNullOrEmpty()) auto.run.latestStatus else (auto.run.latestStatus ?: auto.run.status)
            return status == "waiting_user"
        }
    val isFailedAutomation: Boolean
        get() {
            val auto = kind as? MasterAttentionKind.AutomationRunItem ?: return false
            val hasFollowUp = (auto.run.replyCount ?: 0) > 0 ||
                (!auto.run.latestRunId.isNullOrEmpty() && !auto.run.execution?.runId.isNullOrEmpty() && auto.run.latestRunId != auto.run.execution?.runId)
            val status = if (hasFollowUp && !auto.run.latestStatus.isNullOrEmpty()) auto.run.latestStatus else (auto.run.latestStatus ?: auto.run.status)
            val err = (if (hasFollowUp) auto.run.latestError else auto.run.error)?.trim().orEmpty()
            return status == "failed" || err.isNotEmpty()
        }
    val isBatchCleanable: Boolean
        get() {
            if (isBlocker || !isOnline || !canControl) return false
            if (isPendingDecisionAutomation || isFailedAutomation) return false
            return true
        }
    val isReportOrFailedAutomation: Boolean
        get() {
            val auto = kind as? MasterAttentionKind.AutomationRunItem ?: return false
            val hasPendingDecision = !auto.run.pendingNotificationRunId.isNullOrEmpty()
            return !hasPendingDecision && auto.run.workItemIds.isNullOrEmpty()
        }

    val quoteAuthor: String get() = agentName.ifBlank { "Lever" }

    val quoteText: String
        get() {
            val combined = if (subtitle.isBlank()) title else "$title — $subtitle"
            return combined.take(240)
        }
}

@Immutable
data class MasterResolvedReceipt(
    val id: String,
    val domain: MasterAttentionDomain,
    val agentName: String,
    val title: String,
    val summary: String,
    val resolvedAtMs: Long,
) {
    val timeText: String get() = MasterDateFormat.shortTime(resolvedAtMs)
}

@Immutable
data class MasterSnoozedItem(
    val id: String,
    val domain: MasterAttentionDomain,
    val agentName: String,
    val title: String,
    val badge: String,
    val automationDeviceId: String? = null,
    val automationRunId: String? = null,
    val workTask: UnifiedTaskItem? = null,
)

@Immutable
data class MasterAttentionSnapshot(
    val pending: List<MasterAttentionItem> = emptyList(),
    val snoozed: List<MasterSnoozedItem> = emptyList(),
    val blockerCount: Int = 0,
    val automationCount: Int = 0,
    val worksCount: Int = 0,
) {
    val totalCount: Int get() = pending.size
    val hasBlockers: Boolean get() = blockerCount > 0
    val cleanableAsyncItems: List<MasterAttentionItem> get() = pending.filter { it.isBatchCleanable }
    val cleanableAsyncCount: Int get() = cleanableAsyncItems.size

    val breakdownSummary: String
        get() {
            val parts = mutableListOf<String>()
            if (blockerCount > 0) parts += L("$blockerCount 阻塞", "$blockerCount blocked")
            if (automationCount > 0) parts += L("$automationCount 自动化", "$automationCount auto")
            if (worksCount > 0) parts += L("$worksCount 工作", "$worksCount works")
            pending.firstOrNull()?.title?.takeIf { it.isNotBlank() }?.let { parts += it }
            return parts.joinToString(" · ")
        }

    fun filtered(filter: MasterAttentionFilter): List<MasterAttentionItem> = when (filter) {
        MasterAttentionFilter.ALL -> pending
        MasterAttentionFilter.BLOCKER -> pending.filter { it.domain == MasterAttentionDomain.BLOCKER }
        MasterAttentionFilter.AUTOMATION -> pending.filter { it.domain == MasterAttentionDomain.AUTOMATION }
        MasterAttentionFilter.WORKS -> pending.filter { it.domain == MasterAttentionDomain.WORKS }
    }
}

object MasterDateFormat {
    private val timeFormat = ThreadLocal.withInitial { SimpleDateFormat("HH:mm", Locale.getDefault()) }
    private val dateTimeFormat = ThreadLocal.withInitial { SimpleDateFormat("M/d HH:mm", Locale.getDefault()) }

    fun shortTime(ms: Long): String = timeFormat.get()?.format(Date(ms)).orEmpty()

    fun shortDateTime(ms: Long, nowMs: Long = System.currentTimeMillis()): String {
        val nowCal = Calendar.getInstance().apply { timeInMillis = nowMs }
        val targetCal = Calendar.getInstance().apply { timeInMillis = ms }
        val time = shortTime(ms)
        if (nowCal.get(Calendar.YEAR) == targetCal.get(Calendar.YEAR)) {
            val diffDays = targetCal.get(Calendar.DAY_OF_YEAR) - nowCal.get(Calendar.DAY_OF_YEAR)
            if (diffDays == 0) return L("今天 $time", "Today $time")
            if (diffDays == 1) return L("明早 $time", "Tomorrow $time")
        }
        return dateTimeFormat.get()?.format(Date(ms)).orEmpty()
    }

    fun tomorrowMorningMs(nowMs: Long = System.currentTimeMillis()): Long {
        val cal = Calendar.getInstance().apply {
            timeInMillis = nowMs
            add(Calendar.DAY_OF_YEAR, 1)
            set(Calendar.HOUR_OF_DAY, 9)
            set(Calendar.MINUTE, 0)
            set(Calendar.SECOND, 0)
            set(Calendar.MILLISECOND, 0)
        }
        return cal.timeInMillis
    }

    fun nextMondayMorningMs(nowMs: Long = System.currentTimeMillis()): Long {
        val cal = Calendar.getInstance().apply {
            timeInMillis = nowMs
            var daysUntilMonday = (Calendar.MONDAY - get(Calendar.DAY_OF_WEEK) + 7) % 7
            if (daysUntilMonday == 0) daysUntilMonday = 7
            add(Calendar.DAY_OF_YEAR, daysUntilMonday)
            set(Calendar.HOUR_OF_DAY, 9)
            set(Calendar.MINUTE, 0)
            set(Calendar.SECOND, 0)
            set(Calendar.MILLISECOND, 0)
        }
        return cal.timeInMillis
    }
}

enum class MasterSnoozePreset {
    ONE_HOUR,
    THREE_HOURS,
    TOMORROW,
    THREE_DAYS,
    NEXT_MONDAY,
    ;

    val label: String
        get() = when (this) {
            ONE_HOUR -> L("1 小时后", "In 1 hour")
            THREE_HOURS -> L("3 小时后", "In 3 hours")
            TOMORROW -> L("明早 09:00", "Tomorrow 09:00")
            THREE_DAYS -> L("3 天后 09:00", "In 3 days")
            NEXT_MONDAY -> L("下周一 09:00", "Next Monday")
        }

    fun targetMs(nowMs: Long = System.currentTimeMillis()): Long = when (this) {
        ONE_HOUR -> nowMs + 3_600_000L
        THREE_HOURS -> nowMs + 3L * 3_600_000L
        TOMORROW -> MasterDateFormat.tomorrowMorningMs(nowMs)
        THREE_DAYS -> {
            val cal = Calendar.getInstance().apply {
                timeInMillis = nowMs
                add(Calendar.DAY_OF_YEAR, 3)
                set(Calendar.HOUR_OF_DAY, 9)
                set(Calendar.MINUTE, 0)
                set(Calendar.SECOND, 0)
                set(Calendar.MILLISECOND, 0)
            }
            cal.timeInMillis
        }
        NEXT_MONDAY -> MasterDateFormat.nextMondayMorningMs(nowMs)
    }
}

object MasterAgentIdentity {
    const val STARTER_AVATAR_PRESET = "lever"

    fun isPresetLever(avatarSpec: AvatarSpec?): Boolean =
        avatarSpec?.kind == "preset" && avatarSpec.value == STARTER_AVATAR_PRESET

    fun isNameFallback(name: String): Boolean {
        val normalized = name.trim().lowercase(Locale.ROOT)
        return normalized == "lever" || normalized == "master"
    }

    fun findMasterRow(rows: List<AgentFeedRow>): AgentFeedRow? {
        val online = rows.filter { it.device.online && !it.device.draining }
        online.firstOrNull { isPresetLever(it.avatarSpec) }?.let { return it }
        rows.firstOrNull { isPresetLever(it.avatarSpec) }?.let { return it }
        online.firstOrNull { isNameFallback(it.name) }?.let { return it }
        return rows.firstOrNull { isNameFallback(it.name) }
    }

    fun isMasterAgent(
        rows: List<AgentFeedRow>,
        record: ArchiveRecord?,
        deviceId: String,
        agentId: String,
    ): Boolean {
        if (record != null) {
            if (record.archived == true) return false
            if (isPresetLever(record.avatarSpec)) return true
            val masterRow = findMasterRow(rows)
            if (masterRow != null) {
                return masterRow.device.id == deviceId && masterRow.agentId == agentId
            }
            return isNameFallback(record.title.orEmpty())
        }
        val masterRow = findMasterRow(rows)
        return masterRow != null && masterRow.device.id == deviceId && masterRow.agentId == agentId
    }
}

object MasterAttentionProjector {
    private const val DEADLINE_SOON_MS = 24L * 60L * 60L * 1000L

    fun project(
        devices: List<DeviceInfo>,
        feedRows: List<AgentFeedRow>,
        pendingRequests: List<PendingAttentionRequestItem>,
        pendingScripts: List<PendingScriptDecisionItem>,
        automationsByDevice: Map<String, AutomationSnapshot>,
        unifiedTasks: List<UnifiedTaskItem>,
        includedDeviceIds: Set<String>? = null,
        dismissedIds: Set<String> = emptySet(),
        snoozedAutomationUntilMs: Map<String, Long> = emptyMap(),
        nowMs: Long = System.currentTimeMillis(),
    ): MasterAttentionSnapshot {
        val items = mutableListOf<MasterAttentionItem>()
        val snoozed = mutableListOf<MasterSnoozedItem>()
        val coveredRunKeys = HashSet<String>()
        val coveredSessionKeys = HashSet<String>()

        val deviceMap = devices.associateBy { it.id }
        val agentMap = feedRows.associateBy { "${it.device.id}:${it.agentId}" }

        // 1. Blockers: Pending requests (approvals & questions)
        for (reqItem in pendingRequests) {
            if (includedDeviceIds != null && reqItem.deviceId !in includedDeviceIds) continue
            val itemId = "req:${reqItem.id}"
            reqItem.request.runId?.takeIf { it.isNotEmpty() }?.let { coveredRunKeys += "${reqItem.deviceId}|$it" }
            if (reqItem.sessionId.isNotEmpty()) coveredSessionKeys += "${reqItem.deviceId}|${reqItem.sessionId}"
            if (itemId in dismissedIds) continue

            val dev = deviceMap[reqItem.deviceId]
            val online = dev?.let { it.online && !it.draining } ?: true
            val canControl = online && !reqItem.readOnly && reqItem.canControl
            val title = reqItem.request.title?.trim()?.takeIf { it.isNotEmpty() }
                ?: if (reqItem.isQuestion) L("等待你回答问题", "Waiting for your answer") else L("等待审批确认", "Approval required")
            val subtitle = reqItem.request.description?.trim()?.takeIf { it.isNotEmpty() }
                ?: reqItem.topicTitle?.trim()?.takeIf { it.isNotEmpty() }
                ?: ""

            items += MasterAttentionItem(
                id = itemId,
                domain = MasterAttentionDomain.BLOCKER,
                kind = MasterAttentionKind.Request(reqItem),
                deviceId = reqItem.deviceId,
                deviceName = reqItem.deviceName,
                agentId = reqItem.agentId,
                agentName = reqItem.agentName,
                agentAvatar = reqItem.agentAvatar,
                agentAvatarSpec = reqItem.agentAvatarSpec,
                title = title,
                subtitle = subtitle,
                badge = if (reqItem.isQuestion) L("等待选择", "Needs Input") else L("等待审批", "Approval"),
                badgeTone = MasterAttentionBadgeTone.ATTENTION,
                timeText = LeverDate.compact(reqItem.request.createdAt ?: reqItem.request.updatedAt),
                sortTimestamp = reqItem.createdTimestamp,
                isOnline = online,
                canControl = canControl,
            )
        }

        // 2. Blockers: Pending script decisions
        for (scriptItem in pendingScripts) {
            if (includedDeviceIds != null && scriptItem.deviceId !in includedDeviceIds) continue
            val itemId = "script:${scriptItem.id}"
            if (itemId in dismissedIds) continue

            val dev = deviceMap[scriptItem.deviceId]
            val online = dev?.let { it.online && !it.draining } ?: true
            val canControl = online && !scriptItem.readOnly
            val title = scriptItem.decision.title.trim().ifEmpty { L("脚本操作确认", "Script confirmation") }
            val subtitle = scriptItem.decision.body?.trim().orEmpty()

            items += MasterAttentionItem(
                id = itemId,
                domain = MasterAttentionDomain.BLOCKER,
                kind = MasterAttentionKind.Script(scriptItem),
                deviceId = scriptItem.deviceId,
                deviceName = scriptItem.deviceName,
                agentId = null,
                agentName = scriptItem.decision.source?.takeIf { it.isNotBlank() } ?: L("脚本", "Script"),
                agentAvatar = null,
                agentAvatarSpec = null,
                title = title,
                subtitle = subtitle,
                badge = L("脚本确认", "Script"),
                badgeTone = MasterAttentionBadgeTone.ATTENTION,
                timeText = LeverDate.compact(scriptItem.decision.createdAt),
                sortTimestamp = LeverDate.timestamp(scriptItem.decision.createdAt),
                isOnline = online,
                canControl = canControl,
            )
        }

        // 3. Automations: Attention runs across active devices
        val taskByDeviceAndId = unifiedTasks.associateBy { "${it.deviceId}|${it.taskId}" }
        val coveredTaskKeys = HashSet<String>()
        fun isActiveRunStatus(status: String?): Boolean =
            status == "queued" || status == "starting" || status == "running" || status == "cancelling"

        for ((deviceId, snapshot) in automationsByDevice) {
            if (includedDeviceIds != null && deviceId !in includedDeviceIds) continue
            val planMap = snapshot.automations.associateBy { it.id }
            val dev = deviceMap[deviceId]
            val online = dev?.let { it.online && !it.draining } ?: false
            val canControl = online && dev?.node?.readOnlyFs != true && dev?.node?.accessLevel == "admin"
            val seenSessionPlan = HashSet<String>()

            for (run in snapshot.runs) {
                if (run.done == true || run.execution?.done == true) continue
                val hasFollowUp = (run.replyCount ?: 0) > 0 ||
                    (!run.latestRunId.isNullOrEmpty() && !run.execution?.runId.isNullOrEmpty() && run.latestRunId != run.execution?.runId)
                val status = if (hasFollowUp && !run.latestStatus.isNullOrEmpty()) run.latestStatus else (run.latestStatus ?: run.status)
                val effectiveError = (if (hasFollowUp) run.latestError else run.error)?.trim()?.takeIf { it.isNotEmpty() }
                    ?: run.latestError?.trim()?.takeIf { it.isNotEmpty() }
                val state = if (hasFollowUp) run.latestNotificationState else (run.latestNotificationState ?: run.notificationState)
                val hasDecision = !run.pendingNotificationRunId.isNullOrEmpty()
                if (status == "skipped") continue
                if (isActiveRunStatus(status) && (!hasDecision || isActiveRunStatus(run.status))) continue

                val hasExplicitProposal = (run.workItemIds ?: emptyList()).any { wid ->
                    val linked = taskByDeviceAndId["$deviceId|$wid"]
                    if (linked == null) {
                        true
                    } else {
                        !linked.isCompletedOrClosed && (linked.boardStatus == "triage" || !linked.accepted)
                    }
                }
                val sessionCleared = run.execution?.sessionCleared == true
                val reportState = run.execution?.reportState
                val read = reportState?.let { it == "read" } ?: (run.execution?.sessionRead == true)
                val deferred = reportState == "kept" || (run.snoozedUntil ?: 0L) > 0 ||
                    (snoozedAutomationUntilMs["$deviceId:${run.id}"] ?: 0L) > nowMs
                val plain = status == "completed" && !hasDecision && !hasExplicitProposal && effectiveError == null
                if ((sessionCleared && !hasDecision && !hasExplicitProposal && status != "waiting_user" && status != "failed" && effectiveError == null && !deferred) ||
                    (plain && (state == "handled" || (read && !deferred)))) {
                    for (wid in run.workItemIds ?: emptyList()) coveredTaskKeys += "$deviceId|$wid"
                    continue
                }
                val runKey = "$deviceId:${run.id}"
                val itemId = "auto:$runKey"
                val plan = planMap[run.automationId]
                val resolvedAgentId = run.execution?.agentId ?: run.agentId ?: plan?.destination?.agentId
                val agentRow = resolvedAgentId?.let { agentMap["$deviceId:$it"] }
                val agentName = agentRow?.name ?: plan?.name?.takeIf { it.isNotBlank() } ?: L("自动化", "Automation")
                val runTitle = run.name.takeIf { it.isNotBlank() } ?: plan?.name?.takeIf { it.isNotBlank() } ?: L("自动化执行", "Automation run")

                val serverSnooze = run.snoozedUntil?.takeIf { it > nowMs }
                val fallbackSnooze = snoozedAutomationUntilMs[runKey]?.takeIf { it > nowMs }
                val snoozedUntil = when {
                    serverSnooze != null && fallbackSnooze != null -> maxOf(serverSnooze, fallbackSnooze)
                    else -> serverSnooze ?: fallbackSnooze
                }
                if (snoozedUntil != null && snoozedUntil > nowMs) {
                    for (wid in run.workItemIds ?: emptyList()) coveredTaskKeys += "$deviceId|$wid"
                    snoozed += MasterSnoozedItem(
                        id = itemId,
                        domain = MasterAttentionDomain.AUTOMATION,
                        agentName = agentName,
                        title = runTitle,
                        badge = L(
                            "延后至 ${MasterDateFormat.shortDateTime(snoozedUntil, nowMs)}",
                            "Snoozed until ${MasterDateFormat.shortDateTime(snoozedUntil, nowMs)}",
                        ),
                        automationDeviceId = deviceId,
                        automationRunId = run.id,
                    )
                    continue
                }

                val isFailed = status == "failed" || effectiveError != null
                val isWaiting = status == "waiting_user" || status == "unknown"
                val legacySilent = state.isNullOrEmpty() && plan?.let {
                    when (it.notifyPolicy) {
                        "always", "actionable", "silent" -> it.notifyPolicy == "silent"
                        else -> it.quiet == true
                    }
                } == true
                val hidesRoutineReport = state == "quiet" || state == "handled" || legacySilent
                val hasReportProposal = !hidesRoutineReport && (hasFollowUp || !run.reportItems.isNullOrEmpty() ||
                    !run.pullRequests.isNullOrEmpty() || (run.changeSummary?.files ?: 0) > 0)
                val hasProposal = status == "completed" && (hasDecision || hasExplicitProposal || hasReportProposal)
                if (!isFailed && !isWaiting && !hasProposal) continue

                val execRunId = run.execution?.runId
                if (!execRunId.isNullOrEmpty() && "$deviceId|$execRunId" in coveredRunKeys) continue
                val execSessionId = run.execution?.sessionId
                if (!execSessionId.isNullOrEmpty() && "$deviceId|$execSessionId" in coveredSessionKeys) continue
                if (plain && !deferred && !execSessionId.isNullOrEmpty()) {
                    val sessionPlanKey = "$deviceId|${run.automationId}|$execSessionId"
                    if (!seenSessionPlan.add(sessionPlanKey)) continue
                }
                for (wid in run.workItemIds ?: emptyList()) coveredTaskKeys += "$deviceId|$wid"
                if (itemId in dismissedIds) continue

                val effectiveSummary = if (hasFollowUp && (!hasDecision || run.pendingNotificationRunId == run.latestRunId)) {
                    run.latestSummary ?: run.summary
                } else {
                    run.summary
                }
                val subtitle = effectiveError
                    ?: effectiveSummary?.trim()?.takeIf { it.isNotEmpty() }
                    ?: if (isFailed) L("自动化执行失败，可立即重跑或忽略", "Automation failed; retry or dismiss")
                    else L("自动化产生待确认结果", "Automation produced items to review")

                val badge = when {
                    isFailed -> L("巡检异常", "Failed")
                    isWaiting || hasDecision -> L("待确认", "Needs action")
                    plain && reportState == "kept" -> L("已读", "Read")
                    else -> L("自动化提案", "Proposal")
                }
                val tone = when {
                    isFailed -> MasterAttentionBadgeTone.DANGER
                    isWaiting || hasDecision -> MasterAttentionBadgeTone.ATTENTION
                    else -> MasterAttentionBadgeTone.INFO
                }

                val timeSource = run.latestActivityAt ?: run.latestFinishedAt ?: run.finishedAt ?: run.createdAt
                items += MasterAttentionItem(
                    id = itemId,
                    domain = MasterAttentionDomain.AUTOMATION,
                    kind = MasterAttentionKind.AutomationRunItem(
                        deviceId = deviceId,
                        deviceName = dev?.name ?: deviceId,
                        run = run,
                        plan = plan,
                        online = online,
                        canControl = canControl,
                    ),
                    deviceId = deviceId,
                    deviceName = dev?.name ?: deviceId,
                    agentId = resolvedAgentId,
                    agentName = agentName,
                    agentAvatar = agentRow?.avatar,
                    agentAvatarSpec = agentRow?.avatarSpec,
                    title = runTitle,
                    subtitle = subtitle,
                    badge = badge,
                    badgeTone = tone,
                    timeText = LeverDate.compact(timeSource),
                    sortTimestamp = LeverDate.timestamp(timeSource),
                    isOnline = online,
                    canControl = canControl,
                )
            }
        }

        // 4. Works: Triage, Review, Attention, Deadline-soon tasks
        for (task in unifiedTasks) {
            if (includedDeviceIds != null && task.deviceId !in includedDeviceIds) continue
            if (task.sourceKind == "automation") continue
            if (task.isCompletedOrClosed) continue
            if ((task.boardStatus == "triage" || !task.accepted) && "${task.deviceId}|${task.taskId}" in coveredTaskKeys) continue
            if (isActiveRunStatus(task.execution?.status)) continue

            val itemId = "work:${task.compositeId}"
            val resolvedAgentId = task.execution?.agentId ?: task.assigneeAgentId
            val agentRow = resolvedAgentId?.let { agentMap["${task.deviceId}:$it"] }
            val agentName = agentRow?.name ?: task.sourceName?.takeIf { it.isNotBlank() } ?: L("工作", "Works")

            if (task.isSnoozed(nowMs)) {
                val untilMs = task.snoozedUntil ?: continue
                snoozed += MasterSnoozedItem(
                    id = itemId,
                    domain = MasterAttentionDomain.WORKS,
                    agentName = agentName,
                    title = task.title,
                    badge = L(
                        "延后至 ${MasterDateFormat.shortDateTime(untilMs, nowMs)}",
                        "Snoozed until ${MasterDateFormat.shortDateTime(untilMs, nowMs)}",
                    ),
                    workTask = task,
                )
                continue
            }

            val reason: WorkAttentionReason? = when {
                task.needsAttention -> WorkAttentionReason.ATTENTION
                task.dueAt != null && task.dueAt <= nowMs + DEADLINE_SOON_MS -> WorkAttentionReason.DEADLINE
                task.boardStatus == "review" -> WorkAttentionReason.REVIEW
                task.boardStatus == "triage" || !task.accepted -> WorkAttentionReason.TRIAGE
                else -> null
            }
            if (reason == null) continue
            if (reason == WorkAttentionReason.REVIEW || reason == WorkAttentionReason.ATTENTION) {
                if ((task.execution?.replyCount ?: 0) > 0 && task.execution?.status == "completed") continue
            }

            val execRunId = task.execution?.runId
            if (!execRunId.isNullOrEmpty() && "${task.deviceId}|$execRunId" in coveredRunKeys) continue
            if (itemId in dismissedIds) continue

            val dev = deviceMap[task.deviceId]
            val online = dev?.let { it.online && !it.draining } ?: false
            val canControl = online && dev?.node?.readOnlyFs != true && dev?.node?.accessLevel == "admin"

            val (badge, tone) = when (reason) {
                WorkAttentionReason.ATTENTION -> L("执行受阻", "Blocked") to MasterAttentionBadgeTone.DANGER
                WorkAttentionReason.DEADLINE -> L("临期提醒", "Due Soon") to MasterAttentionBadgeTone.ATTENTION
                WorkAttentionReason.REVIEW -> L("待验收", "Review") to MasterAttentionBadgeTone.INFO
                WorkAttentionReason.TRIAGE -> L("待分诊", "Triage") to MasterAttentionBadgeTone.NEUTRAL
            }

            val subtitle = task.localNote?.trim()?.takeIf { it.isNotEmpty() }
                ?: task.body?.trim()?.takeIf { it.isNotEmpty() }
                ?: when (reason) {
                    WorkAttentionReason.TRIAGE -> L("新捕获的工作项，待确认是否纳入待办", "Captured work item awaiting triage")
                    WorkAttentionReason.REVIEW -> L("Agent 已完成执行，待你验收确认", "Execution completed; ready for review")
                    else -> L("需要你关注并推进处理", "Needs your attention")
                }

            val tsRaw = task.execution?.activityAt ?: task.createdAt
            items += MasterAttentionItem(
                id = itemId,
                domain = MasterAttentionDomain.WORKS,
                kind = MasterAttentionKind.WorkTaskItem(
                    task = task,
                    reason = reason,
                    online = online,
                    canControl = canControl,
                ),
                deviceId = task.deviceId,
                deviceName = task.deviceName.ifBlank { dev?.name ?: task.deviceId },
                agentId = resolvedAgentId,
                agentName = agentName,
                agentAvatar = agentRow?.avatar,
                agentAvatarSpec = agentRow?.avatarSpec,
                title = task.title,
                subtitle = subtitle,
                badge = badge,
                badgeTone = tone,
                timeText = LeverDate.compact(tsRaw),
                sortTimestamp = LeverDate.timestamp(tsRaw),
                isOnline = online,
                canControl = canControl,
            )
        }

        items.sortWith(
            compareBy<MasterAttentionItem> {
                when (it.domain) {
                    MasterAttentionDomain.BLOCKER -> 0
                    MasterAttentionDomain.AUTOMATION -> 1
                    MasterAttentionDomain.WORKS -> 2
                }
            }.thenByDescending { it.sortTimestamp }.thenBy { it.id },
        )

        return MasterAttentionSnapshot(
            pending = items,
            snoozed = snoozed,
            blockerCount = items.count { it.domain == MasterAttentionDomain.BLOCKER },
            automationCount = items.count { it.domain == MasterAttentionDomain.AUTOMATION },
            worksCount = items.count { it.domain == MasterAttentionDomain.WORKS },
        )
    }
}
