package app.lever.mobile.store

import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import java.net.URLEncoder

/**
 * Pure, JVM-testable contract helpers for the unified Works Issues API
 * (`/tasks/issues`, `/tasks/issues/{id}`, `/tasks/issues/{id}/dispatch`,
 * `/tasks/issues/{id}/remind-snooze`) and WorksSnapshot -> UnifiedTaskItem projection.
 */
object WorksIssueApi {
    private val validPrioritySet = setOf("urgent", "high", "medium", "low")

    val priorityChoices: List<Pair<String, String>>
        get() = listOf(
            "" to L("无", "None"),
            "low" to L("低", "Low"),
            "medium" to L("中", "Medium"),
            "high" to L("高", "High"),
            "urgent" to L("紧急", "Urgent"),
        )

    fun normalizePriority(raw: String?): String {
        val clean = raw?.trim()?.lowercase().orEmpty()
        return if (clean in validPrioritySet) clean else ""
    }

    fun priorityLabel(priority: String?): String = when (normalizePriority(priority)) {
        "urgent" -> L("紧急", "Urgent")
        "high" -> L("高", "High")
        "medium" -> L("中", "Medium")
        "low" -> L("低", "Low")
        else -> ""
    }

    private fun enc(raw: String): String = URLEncoder.encode(raw, "UTF-8").replace("+", "%20")

    fun issuesPath(): String = "/tasks/issues"
    fun issuePath(issueId: String): String = "/tasks/issues/${enc(issueId)}"
    fun issueDispatchPath(deviceId: String, issueId: String): String =
        "/api/nodes/${enc(deviceId)}/tasks/issues/${enc(issueId)}/dispatch"
    fun issueRemindSnoozePath(issueId: String): String =
        "/tasks/issues/${enc(issueId)}/remind-snooze"

    fun buildCreateIssuePayload(
        id: String,
        title: String,
        body: String? = null,
        localNote: String? = null,
        project: String? = null,
        priority: String? = null,
        assigneeAgentId: String? = null,
    ): JsonObject = buildJsonObject {
        put("id", id)
        put("title", title.trim())
        body?.trim()?.takeIf { it.isNotEmpty() }?.let { put("body", it) }
        localNote?.trim()?.takeIf { it.isNotEmpty() }?.let { put("localNote", it) }
        project?.trim()?.takeIf { it.isNotEmpty() }?.let { put("project", it) }
        val normalizedPriority = normalizePriority(priority)
        if (normalizedPriority.isNotEmpty()) put("priority", normalizedPriority)
        assigneeAgentId?.trim()?.takeIf { it.isNotEmpty() }?.let { put("assigneeAgentId", it) }
    }

    fun buildToggleDonePayload(done: Boolean, resultSequence: Long? = null): JsonObject = buildJsonObject {
        put("done", done)
        resultSequence?.let { put("resultSequence", it) }
    }

    fun buildUpdateIssuePayload(
        title: String? = null,
        body: String? = null,
        localNote: String? = null,
        project: String? = null,
        priority: String? = null,
        assigneeAgentId: String? = null,
        archived: Boolean? = null,
        snoozedUntil: Long? = null,
        deadlineDueAt: Long? = null,
        deadlineDueDate: String? = null,
        clearDeadline: Boolean = false,
        action: String? = null,
        decisionReason: String? = null,
        duplicateOfIssueId: String? = null,
        resultSequence: Long? = null,
    ): JsonObject = buildJsonObject {
        resultSequence?.let { put("resultSequence", it) }
        title?.let { put("title", it.trim()) }
        body?.let { put("body", it) }
        localNote?.let { put("localNote", it) }
        project?.let { put("project", it.trim()) }
        priority?.let { put("priority", normalizePriority(it)) }
        assigneeAgentId?.let { put("assigneeAgentId", it.trim()) }
        archived?.let { put("archived", it) }
        snoozedUntil?.let { put("snoozedUntil", it) }
        if (clearDeadline) {
            put("clearDeadline", true)
        } else if (deadlineDueAt != null && deadlineDueAt > 0L) {
            put(
                "deadline",
                buildJsonObject {
                    put("dueAt", deadlineDueAt)
                    deadlineDueDate?.takeIf { it.isNotBlank() }?.let { put("dueDate", it) }
                },
            )
        }
        action?.takeIf { it.isNotBlank() }?.let { put("action", it) }
        decisionReason?.takeIf { it.isNotBlank() }?.let { put("decisionReason", it.trim()) }
        duplicateOfIssueId?.takeIf { it.isNotBlank() }?.let { put("duplicateOfIssueId", it.trim()) }
    }

    fun buildSnoozePayload(snoozedUntilMs: Long): JsonObject = buildJsonObject {
        put("snoozedUntil", snoozedUntilMs.coerceAtLeast(0L))
    }

    fun buildDispatchPayload(
        commandId: String,
        agentId: String,
        note: String? = null,
        mode: String? = null,
        readOnly: Boolean = false,
    ): JsonObject = buildJsonObject {
        put("commandId", commandId)
        put("agentId", agentId.trim())
        note?.trim()?.takeIf { it.isNotEmpty() }?.let { put("note", it) }
        mode?.trim()?.takeIf { it.isNotEmpty() }?.let { put("mode", it) }
        if (readOnly) put("readOnly", true)
    }

    fun buildBatchIssuesPayload(
        ids: List<String>,
        action: String,
        snoozedUntil: Long? = null,
        resultSequences: Map<String, Long> = emptyMap(),
    ): JsonObject = buildJsonObject {
        put("ids", JsonArray(ids.map { JsonPrimitive(it) }))
        put("action", action)
        if (resultSequences.isNotEmpty()) {
            put("resultSequences", buildJsonObject { resultSequences.forEach { (id, seq) -> put(id, seq) } })
        }
        if (snoozedUntil != null && snoozedUntil > 0L) {
            put("snoozedUntil", snoozedUntil)
        }
    }

    fun buildBatchAutomationRunsPayload(
        ids: List<String>,
        done: Boolean,
        acceptLinkedIssues: Boolean = false,
        dismissLinkedIssues: Boolean = false,
        snoozedUntil: Long? = null,
        resultSequences: Map<String, Long> = emptyMap(),
    ): JsonObject = buildJsonObject {
        put("ids", JsonArray(ids.map { JsonPrimitive(it) }))
        put("done", done)
        if (resultSequences.isNotEmpty()) {
            put("resultSequences", buildJsonObject { resultSequences.forEach { (id, seq) -> put(id, seq) } })
        }
        if (snoozedUntil != null) {
            put("snoozedUntil", snoozedUntil.coerceAtLeast(0L))
        }
        if (acceptLinkedIssues) {
            put("acceptLinkedIssues", true)
        }
        if (dismissLinkedIssues) {
            put("dismissLinkedIssues", true)
        }
    }

    fun buildTaskSourceUpdatePayload(
        enabled: Boolean? = null,
        intakeMode: String? = null,
        defaultAgentId: String? = null,
        projectId: String? = null,
    ): JsonObject = buildJsonObject {
        enabled?.let { put("enabled", it) }
        intakeMode?.let { put("intakeMode", it) }
        defaultAgentId?.let { put("defaultAgentId", it) }
        projectId?.let { put("projectId", it) }
    }

    fun buildNoteStatePayload(state: String): JsonObject = buildJsonObject {
        put("state", state)
    }

    /**
     * Permanent HTTP 4xx errors that will never succeed on retry (unlike 408/429).
     */
    fun isPermanentClientError(status: Int): Boolean =
        status in 400..499 && status != 408 && status != 429

    fun resolveBoardStatus(issue: Issue): String {
        issue.boardStatus?.takeIf { it.isNotBlank() }?.let { return it }
        if (issue.archived == true) return "archived"
        if (issue.returnedTodo == true) {
            return if (issue.done) "done" else "todo"
        }
        when (issue.execution?.status) {
            "queued", "starting", "running", "cancelling" -> return "running"
            "waiting_user", "unknown" -> return "attention"
        }
        if (issue.done) return "done"
        issue.execution?.let { exec ->
            return if (exec.status == "completed") "review" else "attention"
        }
        return if (issue.status == "triage") "triage" else "todo"
    }

    fun projectUnifiedTasks(
        worksByDevice: Map<String, WorksSnapshot>,
        deviceNames: Map<String, String>,
    ): List<UnifiedTaskItem> {
        val items = mutableListOf<UnifiedTaskItem>()
        for ((devId, snap) in worksByDevice) {
            val devName = deviceNames[devId]?.takeIf { it.isNotBlank() } ?: devId
            for (issue in snap.issues) {
                val exec = issue.execution
                val boardStatus = resolveBoardStatus(issue)
                val agentId = exec?.agentId?.takeIf { it.isNotBlank() }
                    ?: issue.assigneeAgentId?.takeIf { it.isNotBlank() }
                items.add(
                    UnifiedTaskItem(
                        deviceId = devId,
                        deviceName = devName,
                        taskId = issue.id,
                        sourceKind = issue.sourceKind,
                        source = issue.source,
                        sourceName = issue.sourceName,
                        externalRef = issue.externalRef,
                        title = issue.title,
                        body = issue.body,
                        localNote = issue.localNote,
                        project = issue.project,
                        priority = normalizePriority(issue.priority).ifEmpty { null },
                        noteId = issue.noteId?.takeIf { it.isNotBlank() },
                        assigneeAgentId = agentId,
                        boardStatus = boardStatus,
                        done = issue.done,
                        closed = issue.archived == true || boardStatus == "archived",
                        accepted = issue.status != "triage",
                        dueAt = issue.dueAt?.takeIf { it > 0L },
                        dueDate = issue.dueDate?.takeIf { it.isNotBlank() },
                        localDueOverride = issue.localDueOverride == true,
                        remindOffsets = issue.remindOffsets,
                        snoozedUntil = issue.snoozedUntil?.takeIf { it > 0L },
                        execution = exec,
                        externalUrl = issue.externalUrl?.takeIf { it.isNotBlank() },
                        createdAt = issue.createdAt,
                        resolution = issue.resolution?.takeIf { it.isNotBlank() },
                        decisionReason = issue.decisionReason?.takeIf { it.isNotBlank() },
                        duplicateOfIssueId = issue.duplicateOfIssueId?.takeIf { it.isNotBlank() },
                        resolvedAt = issue.resolvedAt?.takeIf { it.isNotBlank() },
                    ),
                )
            }
        }
        items.sortWith(
            compareBy<UnifiedTaskItem> { it.isCompletedOrClosed }
                .thenByDescending { it.needsAttention }
                .thenByDescending { it.isActiveExecution }
                .thenBy { it.dueAt ?: Long.MAX_VALUE }
                .thenBy { prioritySortRank(it.priority) }
                .thenByDescending { LeverDate.timestamp(it.createdAt) },
        )
        return items
    }

    private fun prioritySortRank(priority: String?): Int = when (normalizePriority(priority)) {
        "urgent" -> 0
        "high" -> 1
        "medium" -> 2
        "low" -> 3
        else -> 4
    }
}
