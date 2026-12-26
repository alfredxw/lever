package app.lever.mobile.model

import androidx.compose.runtime.Immutable
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

private val taskCommentRegex = Regex("""\s*<!--\s*lever:task=[0-9a-fA-F-]+\s*-->""")
private val whiteboardRegex = Regex("""\[!\[([^\]]*)\]\([^)]*\)\]\([^)]*\)""")
private val imageRegex = Regex("""!\[([^\]|]*)(?:\|[^\]]*)?\]\([^)]*\)""")
private val linkRegex = Regex("""\[([^\]]+)\]\([^)]*\)""")
private val blockPrefixRegex = Regex("""^\s*(?:#{1,6}\s+|>\s*(?:\[![A-Z]+\])?\s*|[-*+]\s+\[[ xX]\]\s+|[-*+]\s+|\d+[.)]\s+)""")
private val emphasisRegex = Regex("""`{1,3}|(\*\*|__|~~)""")

fun markdownPlainText(markdown: String): String {
    if (markdown.isEmpty()) return ""
    var text = taskCommentRegex.replace(markdown, "")
    text = whiteboardRegex.replace(text, "$1")
    text = imageRegex.replace(text, "$1")
    text = linkRegex.replace(text, "$1")
    return text.lineSequence()
        .map { line ->
            val stripped = blockPrefixRegex.replace(line, "")
            emphasisRegex.replace(stripped, "").trim()
        }
        .filter { it.isNotEmpty() }
        .joinToString("\n")
}

@Immutable
@Serializable
data class NoteTaskStats(
    val total: Int = 0,
    val done: Int = 0,
    val running: Int = 0,
    val attention: Int = 0,
    val review: Int = 0,
) {
    val hasActiveWork: Boolean get() = running > 0 || attention > 0 || review > 0
}

@Immutable
@Serializable
data class TaskNoteSummary(
    val id: String,
    val title: String = "",
    val project: String? = null,
    val version: String? = null,
    val updatedAt: Long? = null,
    val state: String = "active",
    val links: List<String>? = null,
    val sessionLinks: List<String>? = null,
    val directory: String? = null,
    val conflict: String? = null,
    val taskStats: NoteTaskStats? = null,
)

@Immutable
@Serializable
data class TaskNoteBase(
    val title: String,
    val project: String? = null,
    val markdown: String,
)

@Immutable
@Serializable
data class TaskNote(
    val id: String,
    val title: String = "",
    val project: String? = null,
    val state: String? = null,
    val version: String = "",
    val path: String = "",
    val directory: String? = null,
    val markdown: String,
    val base: TaskNoteBase? = null,
    val mutationId: String? = null,
    val prevMutationId: String? = null,
    val prevMutationIds: List<String>? = null,
    val merged: Boolean? = null,
) {
    val plainText: String
        get() = markdownPlainText(markdown)
}

@Immutable
@Serializable
data class RunLocation(
    val chatId: String = "",
    val sessionId: String = "",
    val runId: String = "",
    val topic: Boolean? = null,
)

@Immutable
@Serializable
data class TaskExecution(
    val automationId: String? = null,
    val title: String? = null,
    val topic: Boolean? = null,
    val record: String? = null,
    val taskId: String = "",
    val noteId: String? = null,
    val chatId: String = "",
    val agentId: String = "",
    val sessionId: String = "",
    val runId: String = "",
    val status: String = "",
    val activityAt: String? = null,
    val replyCount: Int? = null,
    val done: Boolean = false,
    val notificationState: String? = null,
    val resultSequence: Long? = null,
    val reportState: String? = null,
    val sessionRead: Boolean? = null,
    val sessionCleared: Boolean? = null,
)

@Immutable
@Serializable
data class WorksProject(
    val id: String,
    val name: String = "",
    val roots: List<WorkspaceRoot>? = null,
    val primaryRootId: String? = null,
    val createdAt: String? = null,
    val updatedAt: String? = null,
) {
    val primaryRootPath: String?
        get() {
            val list = roots.orEmpty()
            if (list.isEmpty()) return null
            if (!primaryRootId.isNullOrBlank()) {
                list.firstOrNull { it.id == primaryRootId }?.let { return it.path }
            }
            return list.firstOrNull()?.path
        }

    val compactScopeDisplay: String?
        get() {
            val raw = primaryRootPath?.trim().orEmpty()
            if (raw.isEmpty()) return null
            val parts = raw.split('/').filter { it.isNotEmpty() }
            if (parts.size <= 2) return raw
            return "…/" + parts.takeLast(2).joinToString("/")
        }
}

/**
 * Unified Works issue returned by `/api/tasks/issues` and `/api/tasks/snapshot`.
 */
@Immutable
@Serializable
data class Issue(
    val id: String,
    val sourceKind: String = "manual", // "manual" | "note" | "external" | "automation" | "agent"
    val source: String = "workItem",
    val sourceId: String? = null,
    val sourceName: String? = null,
    val pluginId: String? = null,
    val contributionId: String? = null,
    val defaultAgentId: String? = null,
    val externalRef: String? = null,
    val externalKind: String? = null,
    val externalState: String? = null,
    val externalUrl: String? = null,
    val noteId: String? = null,
    val noteTaskId: String? = null,
    val automationId: String? = null,
    val origin: RunLocation? = null,
    val title: String = "",
    val body: String? = null,
    val summary: String? = null,
    val localNote: String? = null,
    val meta: List<String>? = null,
    val project: String? = null,
    val status: String = "todo",
    val boardStatus: String? = null,
    val resolution: String? = null,
    val decisionReason: String? = null,
    val duplicateOfIssueId: String? = null,
    val resolvedAt: String? = null,
    val returnedTodo: Boolean? = null,
    val priority: String? = null,
    val assigneeAgentId: String? = null,
    val createdByAgentId: String? = null,
    val dueAt: Long? = null,
    val dueDate: String? = null,
    val localDueOverride: Boolean? = null,
    val remindOffsets: List<Int>? = null,
    val snoozedUntil: Long? = null,
    val archived: Boolean? = null,
    val done: Boolean = false,
    val execution: TaskExecution? = null,
    val createdAt: String = "",
    val updatedAt: String = "",
)

@Immutable
@Serializable
data class TaskViewFilters(
    val status: List<String>? = null,
    val project: List<String>? = null,
    val agent: List<String>? = null,
    val note: List<String>? = null,
    val source: List<String>? = null,
    val kind: List<String>? = null,
    val remote: List<String>? = null,
    val due: List<String>? = null,
)

@Immutable
@Serializable
data class TaskView(
    val id: String,
    val name: String = "",
    val projectId: String? = null,
    val display: String? = null,
    val group: String = "",
    val sort: String? = null,
    val filters: TaskViewFilters = TaskViewFilters(),
    val quickFilter: String? = null,
    val revision: Long = 0L,
)

@Immutable
@Serializable
data class TaskSource(
    val id: String,
    val pluginId: String = "",
    val contributionId: String = "",
    val name: String = "",
    val projectId: String? = null,
    val summary: String? = null,
    val intakeMode: String? = null,
    val defaultAgentId: String? = null,
    val enabled: Boolean = false,
    val pluginEnabled: Boolean = false,
    val syncPending: Boolean = false,
    val lastSyncedAt: Long? = null,
    val error: String? = null,
)

@Immutable
@Serializable
data class TaskReminderSettings(
    val keepReadReports: Boolean? = null,
    val defaultRemindOffsets: List<Int> = listOf(15),
    val allDayReminderTime: String = "09:00",
    val sidebarAutoClearMinutes: Int? = null,
    val sidebarAutoClearNoticeMinutes: Int? = null,
    val cardDoneClearMode: String? = null,
    val recoveryAutoConverge: Boolean? = null,
)

@Immutable
@Serializable
data class WorksOrganizationSettings(
    val pinnedProjectIds: List<String> = emptyList(),
    val projectOrder: List<String> = emptyList(),
    val pinnedNoteIds: List<String> = emptyList(),
    val noteOrder: List<String> = emptyList(),
) {
    val isEmpty: Boolean
        get() = pinnedProjectIds.isEmpty() && projectOrder.isEmpty() && pinnedNoteIds.isEmpty() && noteOrder.isEmpty()
}

@Immutable
@Serializable
data class WorksSnapshot(
    val projects: List<WorksProject> = emptyList(),
    val issues: List<Issue> = emptyList(),
    val notes: List<TaskNoteSummary> = emptyList(),
    val views: List<TaskView> = emptyList(),
    val sources: List<TaskSource> = emptyList(),
    val reminderSettings: TaskReminderSettings = TaskReminderSettings(),
    val bookmarkNoteId: String? = null,
    val draftNoteId: String? = null,
    val organization: WorksOrganizationSettings = WorksOrganizationSettings(),
    val notesError: String? = null,
)

// MARK: - Automations

@Immutable
@Serializable
data class AutomationSchedule(
    val date: String? = null,
    val time: String? = null,
    val timezone: String? = null,
    val weekdays: List<Int>? = null,
    val dayOfMonth: Int? = null,
    val intervalMinutes: Int? = null,
    val afterFinish: Boolean? = null,
    val expiresAt: Long? = null,
)

@Immutable
@Serializable
data class AutomationPreRunHook(
    val kind: String? = null,
    val command: String? = null,
    val timeoutSeconds: Int? = null,
)

@Immutable
@Serializable
data class AutomationEventSource(
    val pluginId: String = "",
    val contributionId: String = "",
    val config: Map<String, String>? = null,
)

@Immutable
@Serializable
data class AutomationTrigger(
    val kind: String = "interval",
    val schedule: AutomationSchedule? = null,
    val batchSize: Int? = null,
    val source: AutomationEventSource? = null,
)

@Immutable
@Serializable
data class AutomationDestination(
    val mode: String = "agent",
    val chatId: String? = null,
    val sessionId: String? = null,
    val agentId: String? = null,
    val workingCopyId: String? = null,
)

@Immutable
@Serializable
data class AutomationSelection(
    val provider: String? = null,
    val model: String? = null,
    val permission: String? = null,
    val effort: String? = null,
    val speed: String? = null,
    val fast: Boolean? = null,
)

@Immutable
@Serializable
data class AutomationTarget(
    val id: String = "primary",
    val agentId: String = "",
    val chatId: String? = null,
    val workingCopyId: String? = null,
    val selection: AutomationSelection? = null,
    val prompt: String? = null,
    val enabled: Boolean? = true,
)

@Immutable
@Serializable
data class AutomationMemory(
    val content: String = "",
    val bytes: Int = 0,
    val maxBytes: Int = 16384,
    val truncated: Boolean = false,
)

@Serializable
data class AutomationMemoryUpdate(
    val content: String,
)

@Serializable
data class AutomationInput(
    val name: String,
    val prompt: String,
    val trigger: AutomationTrigger,
    val destination: AutomationDestination,
    val selection: AutomationSelection? = null,
    val targets: List<AutomationTarget>? = null,
    val preRunHook: AutomationPreRunHook? = null,
    val notifyPolicy: String? = null,
    val deliveryMode: String? = null,
    val memoryReview: String? = null,
    val memoryEnabled: Boolean? = null,
    val sessionBound: Boolean? = null,
    val deliverToChannel: Boolean? = null,
    val workItem: Boolean? = null,
    val quiet: Boolean? = null,
)

@Immutable
@Serializable
data class AutomationRunSummary(
    val runId: String? = null,
    val targetId: String? = null,
    val agentId: String? = null,
    val status: String = "",
    val done: Boolean? = null,
    val createdAt: String = "",
)

@Immutable
@Serializable
data class Automation(
    val id: String,
    val name: String = "",
    val prompt: String = "",
    val trigger: AutomationTrigger = AutomationTrigger(),
    val destination: AutomationDestination = AutomationDestination(),
    val selection: AutomationSelection? = null,
    val targets: List<AutomationTarget>? = null,
    val preRunHook: AutomationPreRunHook? = null,
    val notifyPolicy: String? = null,
    val deliveryMode: String? = null,
    val memoryReview: String? = null,
    val memoryEnabled: Boolean? = null,
    val sessionBound: Boolean? = null,
    val deliverToChannel: Boolean? = null,
    val workItem: Boolean? = null,
    val quiet: Boolean? = null,
    val enabled: Boolean = false,
    val nextAt: Long? = null,
    val pendingEvents: Int = 0,
    val eventUrl: String? = null,
    val eventToken: String? = null,
    val error: String? = null,
    val sourceReady: Boolean? = null,
    val sourceError: String? = null,
    val sourceDisabled: Boolean? = null,
    val sourceSecrets: List<String>? = null,
    val boundChatId: String? = null,
    val boundChats: Map<String, String>? = null,
    val recentRuns: List<AutomationRunSummary>? = null,
) {
    val supportsMemory: Boolean
        get() = sessionBound != true && memoryReview.isNullOrEmpty()

    val isMemoryEnabled: Boolean
        get() = supportsMemory && memoryEnabled == true

    fun toInput(): AutomationInput = AutomationInput(
        name = name,
        prompt = prompt,
        trigger = trigger,
        destination = destination,
        selection = selection,
        targets = targets,
        preRunHook = preRunHook,
        notifyPolicy = notifyPolicy,
        deliveryMode = deliveryMode,
        memoryReview = memoryReview,
        memoryEnabled = memoryEnabled,
        sessionBound = sessionBound,
        deliverToChannel = deliverToChannel,
        workItem = workItem,
        quiet = quiet,
    )
}

@Immutable
@Serializable
data class AutomationPullRequest(
    val repository: String = "",
    val number: String = "",
    val label: String? = null,
)

@Immutable
@Serializable
data class AutomationChangeSummary(
    val files: Int = 0,
    val additions: Int = 0,
    val deletions: Int = 0,
)

@Immutable
@Serializable
data class AutomationFollowUp(
    val revision: String,
    val title: String,
    val state: String,
    val reason: String? = null,
    val checkAt: Long? = null,
)

@Immutable
@Serializable
data class AutomationRun(
    val followUps: List<AutomationFollowUp>? = null,
    val canPause: Boolean? = null,
    val id: String,
    val automationId: String = "",
    val targetId: String? = null,
    val agentId: String? = null,
    val name: String = "",
    val trigger: String = "",
    val createdAt: String = "",
    val finishedAt: String? = null,
    val plannedAt: Long? = null,
    val eventCount: Int? = null,
    val eventPayload: String? = null,
    val status: String = "",
    val done: Boolean? = null,
    val snoozedUntil: Long? = null,
    val error: String? = null,
    val summary: String? = null,
    val pullRequests: List<AutomationPullRequest>? = null,
    val reportItems: List<String>? = null,
    val changeSummary: AutomationChangeSummary? = null,
    val scopePath: String? = null,
    val nextFireSequence: Long? = null,
    val replyCount: Int? = null,
    val latestRunId: String? = null,
    val latestStatus: String? = null,
    val latestError: String? = null,
    val latestSummary: String? = null,
    val latestFinishedAt: String? = null,
    val latestActivityAt: String? = null,
    val notificationState: String? = null,
    val latestNotificationState: String? = null,
    val pendingNotificationRunId: String? = null,
    val workItemIds: List<String>? = null,
    val execution: TaskExecution? = null,
)

@Immutable
@Serializable
data class EventSourceField(
    val id: String,
    val label: String = "",
    val kind: String = "text",
    val required: Boolean? = null,
    val default: String? = null,
    val placeholder: String? = null,
)

@Immutable
@Serializable
data class EventSourceContribution(
    val id: String,
    val name: String = "",
    val fields: List<EventSourceField> = emptyList(),
)

@Immutable
@Serializable
data class AutomationEventType(
    val pluginId: String = "",
    val enabled: Boolean = false,
    val label: String = "",
    val contribution: EventSourceContribution = EventSourceContribution(""),
)

@Immutable
@Serializable
data class AutomationSnapshot(
    val automations: List<Automation> = emptyList(),
    val runs: List<AutomationRun> = emptyList(),
    val eventTypes: List<AutomationEventType> = emptyList(),
)

// MARK: - Offline Work Change & Note Draft

@Serializable
data class WorkChange(
    val id: String,
    val deviceId: String,
    val method: String,
    val path: String,
    val body: JsonElement? = null,
    val assets: List<String> = emptyList(),
    val noteId: String? = null,
    val attempted: Boolean = false,
    val queuedInDropbox: Boolean = false,
    val queuedAtMs: Long = 0L,
)

@Serializable
data class NoteDraft(
    val base: TaskNote,
    val title: String,
    val project: String? = null,
    val markdown: String,
    val assets: List<String> = emptyList(),
    val conflict: Boolean = false,
    val updatedAt: Long = System.currentTimeMillis(),
    val queuedInDropbox: Boolean = false,
    val lastQueuedMutationId: String? = null,
    val queuedMutationIds: List<String> = emptyList(),
)

@Immutable
data class UnifiedTaskItem(
    val deviceId: String,
    val deviceName: String,
    val taskId: String,
    val sourceKind: String, // "manual" | "note" | "external" | "automation" | "agent"
    val source: String = "workItem",
    val sourceName: String? = null,
    val externalRef: String? = null,
    val title: String,
    val body: String? = null,
    val localNote: String? = null,
    val project: String? = null,
    val priority: String? = null,
    val noteId: String? = null,
    val assigneeAgentId: String? = null,
    val boardStatus: String = "todo", // triage | todo | running | attention | review | done | archived
    val done: Boolean = false,
    val closed: Boolean = false,
    val accepted: Boolean = true,
    val dueAt: Long? = null,
    val dueDate: String? = null,
    val localDueOverride: Boolean = false,
    val remindOffsets: List<Int>? = null,
    val snoozedUntil: Long? = null,
    val execution: TaskExecution? = null,
    val externalUrl: String? = null,
    val createdAt: String = "",
    val resolution: String? = null,
    val decisionReason: String? = null,
    val duplicateOfIssueId: String? = null,
    val resolvedAt: String? = null,
) {
    val compositeId: String get() = "$deviceId:$taskId"
    val isCancelled: Boolean get() = resolution == "cancelled"
    val isDuplicate: Boolean get() = resolution == "duplicate"
    val isDecisionClosed: Boolean get() = isCancelled || isDuplicate
    val isArchived: Boolean get() = closed || boardStatus == "archived"
    val isCompletedOrClosed: Boolean get() = done || isArchived || boardStatus == "done"
    val isActiveExecution: Boolean
        get() = boardStatus == "running" || (execution != null && isActiveRunStatus(execution.status))
    val isActiveWork: Boolean
        get() = isActiveExecution || needsAttention || boardStatus == "review"
    val needsAttention: Boolean
        get() = boardStatus == "attention" ||
            execution?.status == "waiting_user" ||
            execution?.status == "failed"
    val canEditIssue: Boolean
        get() = sourceKind != "automation" && !isActiveExecution

    fun isSnoozed(nowMs: Long = System.currentTimeMillis()): Boolean =
        !isCompletedOrClosed && (snoozedUntil ?: 0L) > nowMs
}
