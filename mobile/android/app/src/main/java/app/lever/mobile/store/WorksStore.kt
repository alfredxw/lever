package app.lever.mobile.store

import android.content.Context
import androidx.compose.runtime.Immutable
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.core.push.DeadlineReminderScheduler
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import java.io.File
import java.security.MessageDigest
import java.util.UUID

@Immutable
data class WorksUiState(
    val worksByDevice: Map<String, WorksSnapshot> = emptyMap(),
    val automationsByDevice: Map<String, AutomationSnapshot> = emptyMap(),
    val unifiedTasks: List<UnifiedTaskItem> = emptyList(),
    val pendingChangesCount: Int = 0,
    val noteDrafts: Map<String, NoteDraft> = emptyMap(),
    val isSyncing: Boolean = false,
    val selectedDeviceFilter: String? = null,
    val worksDeviceFilter: String? = null,
    val automationsDeviceFilter: String? = null,
    val noteConflict: NoteConflictState? = null,
)

@Immutable
data class NoteConflictState(
    val deviceId: String,
    val noteId: String,
    val localTitle: String,
    val localProject: String?,
    val localMarkdown: String,
    val serverNote: TaskNote,
)

/**
 * Cross-device Works, Notes (offline TipTap + Markdown + 3-way merge),
 * Automations, and Offline WorkChange Outbox store
 * mirroring iOS WorksStore.swift.
 */
class WorksStore(private val parent: LeverStore) {
    private val prefs = parent.appContext.getSharedPreferences("lever_prefs_v1", Context.MODE_PRIVATE)
    private val _state = MutableStateFlow(
        WorksUiState(
            worksDeviceFilter = prefs.getString("works_device_filter", null),
            automationsDeviceFilter = prefs.getString("automations_device_filter", null),
        ),
    )
    val state: StateFlow<WorksUiState> = _state.asStateFlow()

    private val outboxChanges = mutableListOf<WorkChange>()
    private val localOrgFallback = mutableMapOf<String, WorksOrganizationSettings>()
    private val lastAutomationRefreshMs = mutableMapOf<String, Long>()
    private val inFlightAutomationRefresh = mutableSetOf<String>()
    private val noteAssetsDir: File = File(parent.appContext.filesDir, "NoteAssets").apply { mkdirs() }

    fun bootstrap() {
        parent.scope.launch {
            val savedChanges = parent.db.loadKV<List<WorkChange>>("works-outbox").orEmpty()
            outboxChanges.clear()
            outboxChanges.addAll(savedChanges)
            val savedOrg = parent.db.loadKV<Map<String, WorksOrganizationSettings>>("works-org-fallback").orEmpty()
            localOrgFallback.clear()
            localOrgFallback.putAll(savedOrg)
            val savedDrafts = parent.db.loadKV<Map<String, NoteDraft>>("note-drafts").orEmpty()

            val cachedWorks = mutableMapOf<String, WorksSnapshot>()
            val cachedAutos = mutableMapOf<String, AutomationSnapshot>()
            for (dev in parent.state.value.hostDevices) {
                parent.db.loadKV<WorksSnapshot>("works:${dev.id}")?.let { snap ->
                    val merged = if (snap.organization.isEmpty && localOrgFallback[dev.id]?.isEmpty == false) {
                        snap.copy(organization = localOrgFallback[dev.id]!!)
                    } else snap
                    cachedWorks[dev.id] = merged
                }
                parent.db.loadKV<AutomationSnapshot>("automations:${dev.id}")?.let { cachedAutos[dev.id] = it }
            }
            _state.update {
                it.copy(
                    worksByDevice = cachedWorks,
                    automationsByDevice = cachedAutos,
                    noteDrafts = savedDrafts,
                    pendingChangesCount = outboxChanges.size,
                )
            }
            rebuildUnifiedTasks()
            refreshAll(silent = true)
        }
    }

    fun selectDeviceFilter(deviceId: String?) {
        selectWorksDeviceFilter(deviceId)
        selectAutomationsDeviceFilter(deviceId)
    }

    fun selectWorksDeviceFilter(deviceId: String?) {
        val clean = deviceId?.takeIf { it.isNotBlank() }
        if (clean == null) prefs.edit().remove("works_device_filter").apply()
        else prefs.edit().putString("works_device_filter", clean).apply()
        _state.update { it.copy(worksDeviceFilter = clean, selectedDeviceFilter = clean) }
    }

    fun selectAutomationsDeviceFilter(deviceId: String?) {
        val clean = deviceId?.takeIf { it.isNotBlank() }
        if (clean == null) prefs.edit().remove("automations_device_filter").apply()
        else prefs.edit().putString("automations_device_filter", clean).apply()
        _state.update { it.copy(automationsDeviceFilter = clean) }
    }

    fun refreshAll(silent: Boolean = false) {
        if (!parent.state.value.isPaired) return
        parent.scope.launch {
            if (!silent) _state.update { it.copy(isSyncing = true) }
            drainWorkChanges()
            val hosts = parent.state.value.hostDevices
            val nextWorks = _state.value.worksByDevice.toMutableMap()
            val nextAutos = _state.value.automationsByDevice.toMutableMap()

            coroutineScope {
                hosts.map { host ->
                    async {
                        if (host.node?.supportsWorks != false) {
                            runCatching {
                                LeverBridge.requestWithSource<WorksSnapshot>(
                                    "GET",
                                    "/api/nodes/${LeverStore.enc(host.id)}/tasks/snapshot",
                                )
                            }.getOrNull()?.let { res ->
                                val snap = if (res.value.organization.isEmpty && localOrgFallback[host.id]?.isEmpty == false) {
                                    res.value.copy(organization = localOrgFallback[host.id]!!)
                                } else res.value
                                nextWorks[host.id] = snap
                                parent.db.saveKV("works:${host.id}", snap)
                            }
                        }
                        if (host.node?.supportsAutomations != false) {
                            runCatching {
                                LeverBridge.requestWithSource<AutomationSnapshot>(
                                    "GET",
                                    "/api/nodes/${LeverStore.enc(host.id)}/tasks/automation-snapshot",
                                )
                            }.getOrNull()?.let { res ->
                                if (!res.fromCache) {
                                    lastAutomationRefreshMs[host.id] = System.currentTimeMillis()
                                }
                                nextAutos[host.id] = res.value
                                parent.db.saveKV("automations:${host.id}", res.value)
                            }
                        }
                    }
                }.awaitAll()
            }

            _state.update {
                it.copy(
                    worksByDevice = nextWorks,
                    automationsByDevice = nextAutos,
                    isSyncing = false,
                )
            }
            rebuildUnifiedTasks()
        }
    }

    // MARK: - Task Mutations (Unified Issues API)

    fun createWorkItem(
        deviceId: String,
        title: String,
        body: String?,
        project: String?,
        priority: String?,
        localNote: String? = null,
        assigneeAgentId: String? = null,
    ) {
        val id = UUID.randomUUID().toString().lowercase()
        val cleanTitle = title.trim()
        if (cleanTitle.isEmpty()) return
        val normalizedPriority = WorksIssueApi.normalizePriority(priority)
        val payload = WorksIssueApi.buildCreateIssuePayload(
            id = id,
            title = cleanTitle,
            body = body,
            localNote = localNote,
            project = project,
            priority = normalizedPriority,
            assigneeAgentId = assigneeAgentId,
        )
        mutateLocalIssues(deviceId) { list ->
            val nowIso = java.time.Instant.now().toString()
            listOf(
                Issue(
                    id = id,
                    sourceKind = "manual",
                    source = "workItem",
                    title = cleanTitle,
                    body = body?.takeIf { it.isNotBlank() },
                    localNote = localNote?.takeIf { it.isNotBlank() },
                    project = project?.trim()?.takeIf { it.isNotEmpty() },
                    status = "todo",
                    boardStatus = "todo",
                    priority = normalizedPriority.ifEmpty { null },
                    assigneeAgentId = assigneeAgentId?.takeIf { it.isNotBlank() },
                    done = false,
                    createdAt = nowIso,
                    updatedAt = nowIso,
                ),
            ) + list
        }
        queueOrSendChange(deviceId, "POST", WorksIssueApi.issuesPath(), payload, successBanner = L("已新建任务", "Task created"))
    }

    fun toggleTaskDone(item: UnifiedTaskItem) {
        val nextDone = !item.done
        val payload = WorksIssueApi.buildToggleDonePayload(nextDone, item.execution?.resultSequence)
        mutateLocalIssues(item.deviceId) { list ->
            list.map { iss ->
                if (iss.id != item.taskId) iss
                else iss.copy(
                    done = nextDone,
                    status = if (nextDone) "done" else "todo",
                    boardStatus = if (nextDone) "done" else null,
                    snoozedUntil = if (nextDone) 0L else iss.snoozedUntil,
                )
            }
        }
        queueOrSendChange(
            item.deviceId,
            "PATCH",
            WorksIssueApi.issuePath(item.taskId),
            payload,
        )
    }

    fun updateIssue(
        deviceId: String,
        issueId: String,
        title: String? = null,
        body: String? = null,
        project: String? = null,
        priority: String? = null,
        assigneeAgentId: String? = null,
        localNote: String? = null,
        archived: Boolean? = null,
        action: String? = null,
        successBanner: String? = null,
    ) {
        val payload = WorksIssueApi.buildUpdateIssuePayload(
            title = title,
            body = body,
            project = project,
            priority = priority,
            assigneeAgentId = assigneeAgentId,
            localNote = localNote,
            archived = archived,
            action = action,
            resultSequence = if (action == "accept" || archived == true) {
                _state.value.worksByDevice[deviceId]?.issues?.find { it.id == issueId }?.execution?.resultSequence
            } else null,
        )
        if (payload.isEmpty()) return
        mutateLocalIssues(deviceId) { list ->
            list.map { iss ->
                if (iss.id != issueId) iss
                else iss.copy(
                    title = title?.trim()?.takeIf { it.isNotEmpty() } ?: iss.title,
                    body = body ?: iss.body,
                    project = project?.let { it.trim().ifEmpty { null } } ?: iss.project,
                    priority = priority?.let { WorksIssueApi.normalizePriority(it).ifEmpty { null } } ?: iss.priority,
                    assigneeAgentId = assigneeAgentId?.let { it.trim().ifEmpty { null } } ?: iss.assigneeAgentId,
                    localNote = localNote ?: iss.localNote,
                    archived = archived ?: iss.archived,
                    status = when (action) {
                        "accept" -> if (iss.status == "triage") "todo" else iss.status
                        "return_to_todo" -> "todo"
                        else -> iss.status
                    },
                    snoozedUntil = if (archived != null || action == "accept" || action == "return_to_todo") 0L else iss.snoozedUntil,
                    boardStatus = null,
                )
            }
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            WorksIssueApi.issuePath(issueId),
            payload,
            successBanner = successBanner,
        )
    }

    fun snoozeTask(deviceId: String, taskId: String, untilMs: Long) {
        val payload = WorksIssueApi.buildSnoozePayload(untilMs)
        mutateLocalIssues(deviceId) { list ->
            list.map { iss ->
                if (iss.id != taskId) iss else iss.copy(snoozedUntil = untilMs.coerceAtLeast(0L))
            }
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            WorksIssueApi.issuePath(taskId),
            payload,
            successBanner = if (untilMs > 0L) L("已暂缓处理", "Task snoozed") else L("已取消暂缓", "Snooze cleared"),
        )
    }

    fun setTaskDeadline(deviceId: String, taskId: String, dueAt: Long?, dueDate: String?) {
        val clear = dueAt == null || dueAt <= 0L
        val payload = WorksIssueApi.buildUpdateIssuePayload(
            deadlineDueAt = dueAt,
            deadlineDueDate = dueDate,
            clearDeadline = clear,
        )
        mutateLocalIssues(deviceId) { list ->
            list.map { iss ->
                if (iss.id != taskId) iss
                else if (clear) iss.copy(dueAt = null, dueDate = null, localDueOverride = false)
                else iss.copy(dueAt = dueAt, dueDate = dueDate, localDueOverride = true)
            }
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            WorksIssueApi.issuePath(taskId),
            payload,
            successBanner = if (clear) L("已清除截止时间", "Deadline cleared") else L("已更新截止时间", "Deadline updated"),
        )
    }

    fun deleteWorkItem(deviceId: String, issueId: String) {
        mutateLocalIssues(deviceId) { list -> list.filterNot { it.id == issueId } }
        queueOrSendChange(
            deviceId,
            "DELETE",
            WorksIssueApi.issuePath(issueId),
            null,
            successBanner = L("已删除任务", "Task deleted"),
        )
    }

    fun dispatchTaskToAgent(
        deviceId: String,
        taskId: String,
        agentId: String,
        mode: String? = null,
    ) {
        parent.scope.launch {
            runCatching {
                val payload = WorksIssueApi.buildDispatchPayload(
                    commandId = UUID.randomUUID().toString().lowercase(),
                    agentId = agentId,
                    mode = mode,
                )
                LeverBridge.requestVoid(
                    "POST",
                    WorksIssueApi.issueDispatchPath(deviceId, taskId),
                    LeverJson.encodeToString(payload),
                )
                val msg = if (mode == "plan") {
                    L("已派发给 Agent 先出方案", "Dispatched to agent for planning")
                } else {
                    L("已派发给 Agent 执行", "Dispatched to agent")
                }
                parent.showBanner(msg)
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("派发失败（需在线且具备工作区权限）", "Dispatch failed (device must be online with Workspace permission)")) }
        }
    }

    fun cancelIssue(deviceId: String, issueId: String, reason: String? = null) {
        val payload = WorksIssueApi.buildUpdateIssuePayload(
            action = "cancel",
            decisionReason = reason,
        )
        mutateLocalIssues(deviceId) { list ->
            list.map { iss ->
                if (iss.id != issueId) iss
                else iss.copy(
                    archived = true,
                    done = false,
                    resolution = "cancelled",
                    decisionReason = reason?.trim()?.ifEmpty { null },
                    duplicateOfIssueId = null,
                    snoozedUntil = 0L,
                    boardStatus = "archived",
                )
            }
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            WorksIssueApi.issuePath(issueId),
            payload,
            successBanner = L("已取消并写入全局回顾留痕", "Cancelled and logged in Review"),
        )
    }

    fun reopenIssue(deviceId: String, issueId: String) {
        val payload = WorksIssueApi.buildUpdateIssuePayload(action = "reopen")
        mutateLocalIssues(deviceId) { list ->
            list.map { iss ->
                if (iss.id != issueId) iss
                else iss.copy(
                    archived = false,
                    done = false,
                    status = "todo",
                    resolution = null,
                    decisionReason = null,
                    duplicateOfIssueId = null,
                    resolvedAt = null,
                    snoozedUntil = 0L,
                    boardStatus = "todo",
                )
            }
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            WorksIssueApi.issuePath(issueId),
            payload,
            successBanner = L("已重新打开需求", "Work item reopened"),
        )
    }

    fun projectsFor(deviceId: String): List<WorksProject> =
        _state.value.worksByDevice[deviceId]?.projects.orEmpty()
            .sortedBy { it.name.lowercase() }

    fun preferredAgentIdFor(task: UnifiedTaskItem): String? {
        task.assigneeAgentId?.takeIf { it.isNotBlank() }?.let { return it }
        val projName = task.project?.trim().orEmpty()
        if (projName.isNotEmpty()) {
            val proj = projectsFor(task.deviceId).firstOrNull { it.name.equals(projName, ignoreCase = true) }
            if (proj != null) {
                parent.agentsForProject(task.deviceId, proj.id).firstOrNull()?.let { return it.id }
            }
        }
        return parent.state.value.feedRows.firstOrNull { it.device.id == task.deviceId }?.agentId
    }

    fun batchUpdateIssues(
        deviceId: String,
        issueIds: List<String>,
        action: String,
        snoozedUntil: Long? = null,
        silent: Boolean = false,
    ) {
        if (issueIds.isEmpty()) return
        val sequences = if (action in setOf("accept", "archive", "done")) {
            _state.value.worksByDevice[deviceId]?.issues.orEmpty()
                .filter { it.id in issueIds }
                .mapNotNull { issue -> issue.execution?.resultSequence?.let { issue.id to it } }
                .toMap()
        } else emptyMap()
        parent.scope.launch {
            runCatching {
                val payload = WorksIssueApi.buildBatchIssuesPayload(issueIds, action, snoozedUntil, sequences)
                LeverBridge.requestVoid(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/issues/batch",
                    LeverJson.encodeToString(payload),
                )
                if (!silent) {
                    parent.showBanner(L("批量操作已完成（${issueIds.size} 项）", "Batch action completed (${issueIds.size})"))
                }
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("批量操作失败", "Batch update failed")) }
        }
    }

    suspend fun saveTaskView(deviceId: String, view: TaskView): Result<TaskView> = runCatching {
        val saved = LeverBridge.request<TaskView>(
            "PUT",
            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/views/${LeverStore.enc(view.id)}",
            LeverJson.encodeToString(view),
        )
        parent.showBanner(L("已保存任务视图", "View saved"))
        refreshAll(silent = true)
        saved
    }

    suspend fun deleteTaskView(deviceId: String, viewId: String, revision: Long): Result<Unit> = runCatching {
        val body = LeverJson.encodeToString(buildJsonObject { put("revision", revision) })
        LeverBridge.requestVoid(
            "DELETE",
            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/views/${LeverStore.enc(viewId)}",
            body,
        )
        parent.showBanner(L("已删除任务视图", "View deleted"))
        refreshAll(silent = true)
    }

    fun updateTaskSource(
        deviceId: String,
        sourceId: String,
        enabled: Boolean? = null,
        intakeMode: String? = null,
        defaultAgentId: String? = null,
        projectId: String? = null,
    ) {
        parent.scope.launch {
            runCatching {
                val payload = WorksIssueApi.buildTaskSourceUpdatePayload(enabled, intakeMode, defaultAgentId, projectId)
                LeverBridge.requestVoid(
                    "PUT",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/sources/${LeverStore.enc(sourceId)}",
                    LeverJson.encodeToString(payload),
                )
                parent.showBanner(L("已更新任务源配置", "Task source updated"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("更新任务源失败（需要管理员权限）", "Failed to update task source (Admin required)")) }
        }
    }

    fun syncTaskSource(deviceId: String, sourceId: String) {
        parent.scope.launch {
            runCatching {
                LeverBridge.requestVoid(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/sources/${LeverStore.enc(sourceId)}/sync",
                )
                parent.showBanner(L("已触发任务源同步", "Sync requested"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("同步触发失败", "Failed to trigger sync")) }
        }
    }

    fun removeTaskSource(deviceId: String, sourceId: String) {
        parent.scope.launch {
            runCatching {
                LeverBridge.requestVoid(
                    "DELETE",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/sources/${LeverStore.enc(sourceId)}",
                )
                parent.showBanner(L("已移除任务源", "Task source removed"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("移除任务源失败（需要管理员权限）", "Failed to remove task source (Admin required)")) }
        }
    }

    fun setNoteState(deviceId: String, noteId: String, nextState: String) {
        val current = _state.value.worksByDevice[deviceId]
        if (current != null) {
            val updatedNotes = current.notes.map { n ->
                if (n.id == noteId) n.copy(state = nextState) else n
            }
            _state.update { st -> st.copy(worksByDevice = st.worksByDevice + (deviceId to current.copy(notes = updatedNotes))) }
        }
        val payload = WorksIssueApi.buildNoteStatePayload(nextState)
        val banner = when (nextState) {
            "archived" -> L("已归档笔记", "Note archived")
            "deleted" -> L("已移入回收站", "Moved to trash")
            else -> L("已恢复笔记", "Note restored")
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            "/tasks/notes/${LeverStore.enc(noteId)}",
            payload,
            successBanner = banner,
        )
    }

    private fun mutateLocalIssues(deviceId: String, transform: (List<Issue>) -> List<Issue>) {
        val current = _state.value.worksByDevice[deviceId] ?: return
        val updated = current.copy(issues = transform(current.issues))
        _state.update { st -> st.copy(worksByDevice = st.worksByDevice + (deviceId to updated)) }
        rebuildUnifiedTasks()
    }

    // MARK: - Notes Load, Save (3-Way Merge + Offline Outbox), Conflict Resolution & Assets

    suspend fun loadNote(deviceId: String, noteId: String): TaskNote? {
        val draftKey = "$deviceId|$noteId"
        val draft = _state.value.noteDrafts[draftKey]
        val fresh = runCatching {
            LeverBridge.request<TaskNote>("GET", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(noteId)}")
        }.getOrNull()
        if (fresh != null) {
            parent.db.saveNoteDoc(deviceId, fresh, fresh.plainText)
            if (draft != null) {
                return fresh.copy(title = draft.title, project = draft.project, markdown = draft.markdown)
            }
            return fresh
        }
        val cached = parent.db.loadNoteDoc(deviceId, noteId)
        if (draft != null) {
            return (cached ?: draft.base).copy(title = draft.title, project = draft.project, markdown = draft.markdown)
        }
        return cached
    }

    suspend fun createNote(deviceId: String, title: String, project: String?, markdown: String = ""): Result<TaskNote> = runCatching {
        val id = UUID.randomUUID().toString().lowercase()
        val body = LeverJson.encodeToString(
            buildJsonObject {
                put("id", id)
                put("title", title.trim().ifEmpty { L("未命名笔记", "Untitled note") })
                project?.takeIf { it.isNotBlank() }?.let { put("project", it) }
                put("markdown", markdown)
            },
        )
        val created = LeverBridge.request<TaskNote>("POST", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes", body)
        parent.db.saveNoteDoc(deviceId, created, created.plainText)
        refreshAll(silent = true)
        created
    }

    suspend fun saveNote(
        deviceId: String,
        baseNote: TaskNote,
        title: String,
        project: String?,
        markdown: String,
        assets: List<String> = emptyList(),
        forceOverwrite: Boolean = false,
    ): Result<TaskNote> {
        val draftKey = "$deviceId|${baseNote.id}"
        val draft = NoteDraft(
            base = baseNote,
            title = title,
            project = project,
            markdown = markdown,
            assets = assets,
        )
        persistNoteDraft(draftKey, draft)

        val mutationId = UUID.randomUUID().toString().lowercase()
        val body = buildJsonObject {
            put("id", baseNote.id)
            put("title", title)
            project?.let { put("project", it) }
            put("markdown", markdown)
            put("version", baseNote.version)
            put("mutationId", mutationId)
            if (!forceOverwrite) {
                put("base", LeverJson.encodeToJsonElement(TaskNoteBase(baseNote.title, baseNote.project, baseNote.markdown)))
            } else {
                put("force", true)
            }
        }

        return try {
            for (hash in assets) {
                uploadCachedNoteAsset(deviceId, hash)
            }
            val saved = LeverBridge.request<TaskNote>(
                "PUT",
                "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(baseNote.id)}",
                LeverJson.encodeToString(body),
            )
            parent.db.saveNoteDoc(deviceId, saved, saved.plainText)
            removeNoteDraft(draftKey)
            _state.update { it.copy(noteConflict = null) }
            refreshAll(silent = true)
            Result.success(saved)
        } catch (err: Throwable) {
            if (err is LeverCoreException.Http && err.status == 409) {
                val latest = runCatching {
                    LeverBridge.request<TaskNote>("GET", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(baseNote.id)}")
                }.getOrNull()
                if (latest != null) {
                    _state.update {
                        it.copy(noteConflict = NoteConflictState(deviceId, baseNote.id, title, project, markdown, latest))
                    }
                }
                return Result.failure(err)
            }
            if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                parent.showBanner(err.message ?: L("保存失败（HTTP ${err.status}）", "Save failed (HTTP ${err.status})"))
                return Result.failure(err)
            }
            // Offline or transient failure: queue into durable WorkChange outbox (routed via Relay Dropbox when available)
            val change = WorkChange(
                id = mutationId,
                deviceId = deviceId,
                method = "PUT",
                path = "/tasks/notes/${LeverStore.enc(baseNote.id)}",
                body = body,
                assets = assets,
                noteId = baseNote.id,
            )
            enqueueWorkChange(change)
            val localPreview = baseNote.copy(title = title, project = project, markdown = markdown)
            parent.db.saveNoteDoc(deviceId, localPreview, localPreview.plainText)
            parent.showBanner(L("离线已暂存，联网或电脑唤醒后自动同步", "Saved offline; will sync once connected or desktop wakes"))
            Result.success(localPreview)
        }
    }

    fun renewTasks(markdown: String): String {
        val commentRegex = Regex("""<!--\s*lever:task=[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\s*-->""")
        val checkRegex = Regex("""^(\s*(?:[-*+]|\d+[.)])\s+)\[[xX]\]""")
        return markdown.lineSequence().map { line ->
            if (!commentRegex.containsMatchIn(line)) return@map line
            val fresh = UUID.randomUUID().toString().lowercase()
            val withNewId = commentRegex.replace(line, "<!-- lever:task=$fresh -->")
            checkRegex.replace(withNewId, "$1[ ]")
        }.joinToString("\n")
    }

    fun dismissNoteConflict() {
        _state.update { it.copy(noteConflict = null) }
    }

    fun storeLocalNoteAsset(bytes: ByteArray): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(bytes)
        val hash = digest.joinToString("") { "%02x".format(it) }
        val file = File(noteAssetsDir, hash)
        if (!file.exists()) file.writeBytes(bytes)
        return hash
    }

    fun readCachedNoteAsset(hash: String): ByteArray? {
        if (!NOTE_ASSET_HASH_REGEX.matches(hash)) return null
        val file = File(noteAssetsDir, hash)
        if (!file.exists() || !file.isFile) return null
        return runCatching { file.readBytes() }.getOrNull()?.takeIf { it.isNotEmpty() }
    }

    fun cacheNoteAssetBytes(hash: String, bytes: ByteArray) {
        if (!NOTE_ASSET_HASH_REGEX.matches(hash) || bytes.isEmpty()) return
        val file = File(noteAssetsDir, hash)
        if (!file.exists()) {
            runCatching { file.writeBytes(bytes) }
        }
    }

    private suspend fun uploadCachedNoteAsset(deviceId: String, hash: String) {
        val file = File(noteAssetsDir, hash)
        if (!file.exists()) return
        val b64 = android.util.Base64.encodeToString(file.readBytes(), android.util.Base64.NO_WRAP)
        val payload = LeverJson.encodeToString(buildJsonObject { put("name", hash); put("data", b64) })
        LeverBridge.requestVoid("POST", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/note-assets", payload)
    }

    // MARK: - Automations CRUD & Run Control

    fun toggleAutomation(deviceId: String, automation: Automation) {
        parent.scope.launch {
            runCatching {
                val body = LeverJson.encodeToString(buildJsonObject { put("enabled", !automation.enabled) })
                LeverBridge.requestVoid(
                    "PATCH",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automation.id)}",
                    body,
                )
                parent.showBanner(if (automation.enabled) L("已暂停自动化", "Automation paused") else L("已启用自动化", "Automation enabled"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("操作失败（需要管理员权限）", "Action failed (requires Admin permission)")) }
        }
    }

    fun archiveAutomation(deviceId: String, automationId: String, banner: String? = null) {
        parent.scope.launch {
            runCatching {
                LeverBridge.requestVoid(
                    "DELETE",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automationId)}",
                )
                parent.showBanner(banner ?: L("已停止会话盯盘", "Stopped session watch"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("删除失败（需要管理员权限）", "Delete failed (requires Admin permission)")) }
        }
    }

    fun isDeviceOnline(deviceId: String): Boolean {
        return parent.state.value.hostDevices.firstOrNull { it.id == deviceId }?.online == true
    }

    fun refreshAutomationsIfOverdue(deviceId: String, minIntervalMs: Long = 12_000L) {
        if (!parent.state.value.isPaired || !isDeviceOnline(deviceId)) return
        val nowMs = System.currentTimeMillis()
        val last = lastAutomationRefreshMs[deviceId] ?: 0L
        if (nowMs - last < minIntervalMs) return
        if (!inFlightAutomationRefresh.add(deviceId)) return
        lastAutomationRefreshMs[deviceId] = nowMs
        parent.scope.launch {
            try {
                val res = runCatching {
                    LeverBridge.requestWithSource<AutomationSnapshot>(
                        "GET",
                        "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-snapshot",
                    )
                }.getOrNull() ?: return@launch
                if (!res.fromCache || _state.value.automationsByDevice[deviceId] == null) {
                    parent.db.saveKV("automations:$deviceId", res.value)
                    _state.update { current ->
                        val next = current.automationsByDevice.toMutableMap()
                        next[deviceId] = res.value
                        current.copy(automationsByDevice = next)
                    }
                    rebuildUnifiedTasks()
                }
            } finally {
                inFlightAutomationRefresh.remove(deviceId)
            }
        }
    }

    fun sessionWatches(deviceId: String, sessionId: String): List<Automation> {
        if (sessionId.isBlank()) return emptyList()
        return _state.value.automationsByDevice[deviceId]?.automations.orEmpty().filter { plan ->
            plan.sessionBound == true && plan.destination.sessionId == sessionId
        }
    }

    fun runAutomationNow(deviceId: String, automationId: String) {
        parent.scope.launch {
            runCatching {
                LeverBridge.requestVoid(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automationId)}/run",
                )
                parent.showBanner(L("已触发立即运行", "Triggered immediate run"))
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("运行失败（需在线且具备管理员权限）", "Run failed (device must be online with Admin permission)")) }
        }
    }

    fun restoreReminder(deviceId: String, runId: String, revision: String) {
        parent.scope.launch {
            runCatching {
                LeverBridge.requestVoid(
                    "PATCH",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-runs/${LeverStore.enc(runId)}",
                    LeverJson.encodeToString(buildJsonObject { put("restoreRevision", revision) }),
                )
                refreshAll(silent = true)
            }.onFailure { parent.showBanner(it.message ?: L("恢复提醒失败", "Could not restore reminder")) }
        }
    }

    fun markAutomationRunDone(deviceId: String, runId: String, done: Boolean = true) {
        val sequence = _state.value.automationsByDevice[deviceId]?.runs?.find { it.id == runId }?.execution?.resultSequence
        val payload = buildJsonObject {
            put("done", done)
            sequence?.let { put("resultSequence", it) }
        }
        _state.update { s ->
            val snap = s.automationsByDevice[deviceId] ?: return@update s
            val updatedSnap = snap.copy(
                runs = snap.runs.map { run ->
                    if (run.id != runId) run else run.copy(
                        done = done,
                        snoozedUntil = if (done) null else run.snoozedUntil,
                        execution = run.execution?.copy(done = done),
                    )
                },
            )
            s.copy(automationsByDevice = s.automationsByDevice + (deviceId to updatedSnap))
        }
        queueOrSendChange(
            deviceId,
            "PATCH",
            "/tasks/automation-runs/${LeverStore.enc(runId)}",
            payload,
            successBanner = if (done) L("已标为已处理", "Marked as done") else L("已恢复未处理", "Marked as open"),
        )
    }

    fun snoozeAutomationRun(deviceId: String, runId: String, untilMs: Long, silent: Boolean = false) {
        val clamped = untilMs.coerceAtLeast(0L)
        _state.update { s ->
            val snap = s.automationsByDevice[deviceId] ?: return@update s
            val updatedSnap = snap.copy(
                runs = snap.runs.map { run ->
                    if (run.id != runId) run else run.copy(snoozedUntil = clamped.takeIf { it > 0L })
                },
            )
            s.copy(automationsByDevice = s.automationsByDevice + (deviceId to updatedSnap))
        }
        val payload = buildJsonObject { put("snoozedUntil", clamped) }
        queueOrSendChange(
            deviceId,
            "PATCH",
            "/tasks/automation-runs/${LeverStore.enc(runId)}",
            payload,
            successBanner = if (silent) null else (if (clamped > 0L) L("已延后", "Snoozed") else L("已唤回", "Unsnoozed")),
        )
    }

    fun batchSnoozeAutomationRuns(
        deviceId: String,
        runIds: List<String>,
        untilMs: Long,
        silent: Boolean = false,
    ) {
        if (runIds.isEmpty()) return
        val clamped = untilMs.coerceAtLeast(0L)
        val idSet = runIds.toSet()
        _state.update { s ->
            val snap = s.automationsByDevice[deviceId] ?: return@update s
            val updatedSnap = snap.copy(
                runs = snap.runs.map { run ->
                    if (run.id !in idSet) run else run.copy(snoozedUntil = clamped.takeIf { it > 0L })
                },
            )
            s.copy(automationsByDevice = s.automationsByDevice + (deviceId to updatedSnap))
        }
        parent.scope.launch {
            val payload = WorksIssueApi.buildBatchAutomationRunsPayload(
                ids = runIds,
                done = false,
                snoozedUntil = clamped,
            )
            val batchAttempt = runCatching {
                LeverBridge.requestVoid(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-runs/batch",
                    LeverJson.encodeToString(payload),
                )
            }
            if (batchAttempt.isFailure) {
                val singlePayload = buildJsonObject { put("snoozedUntil", clamped) }
                for (runId in runIds) {
                    runCatching {
                        LeverBridge.requestVoid(
                            "PATCH",
                            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-runs/${LeverStore.enc(runId)}",
                            LeverJson.encodeToString(singlePayload),
                        )
                    }
                }
            }
            if (!silent) {
                parent.showBanner(
                    if (clamped > 0L) L("已延后 ${runIds.size} 条自动化", "Snoozed ${runIds.size} automations")
                    else L("已唤回 ${runIds.size} 条自动化", "Unsnoozed ${runIds.size} automations"),
                )
            }
            refreshAll(silent = true)
        }
    }

    fun batchUpdateAutomationRuns(
        deviceId: String,
        runIds: List<String>,
        done: Boolean = true,
        acceptLinkedIssues: Boolean = false,
        dismissLinkedIssues: Boolean = false,
        silent: Boolean = false,
    ) {
        if (runIds.isEmpty()) return
        val idSet = runIds.toSet()
        val sequences = _state.value.automationsByDevice[deviceId]?.runs.orEmpty()
            .filter { it.id in idSet }
            .mapNotNull { run -> run.execution?.resultSequence?.let { run.id to it } }
            .toMap()
        _state.update { s ->
            val snap = s.automationsByDevice[deviceId] ?: return@update s
            val updatedSnap = snap.copy(
                runs = snap.runs.map { run ->
                    if (run.id !in idSet) run else run.copy(
                        done = done,
                        snoozedUntil = if (done) null else run.snoozedUntil,
                        execution = run.execution?.copy(done = done),
                    )
                },
            )
            s.copy(automationsByDevice = s.automationsByDevice + (deviceId to updatedSnap))
        }
        parent.scope.launch {
            val payload = WorksIssueApi.buildBatchAutomationRunsPayload(
                ids = runIds,
                done = done,
                resultSequences = sequences,
                acceptLinkedIssues = acceptLinkedIssues,
                dismissLinkedIssues = dismissLinkedIssues,
            )
            val batchAttempt = runCatching {
                LeverBridge.requestVoid(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-runs/batch",
                    LeverJson.encodeToString(payload),
                )
            }
            if (batchAttempt.isFailure && sequences.isNotEmpty()) {
                parent.showBanner(batchAttempt.exceptionOrNull()?.message ?: L("提交失败", "Failed to submit"))
                refreshAll(silent = true)
                return@launch
            }
            if (batchAttempt.isFailure) {
                val singlePayload = buildJsonObject { put("done", done) }
                for (runId in runIds) {
                    runCatching {
                        LeverBridge.requestVoid(
                            "PATCH",
                            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automation-runs/${LeverStore.enc(runId)}",
                            LeverJson.encodeToString(singlePayload),
                        )
                    }
                }
            }
            if (!silent) {
                parent.showBanner(
                    if (done) L("已批量处理 ${runIds.size} 条自动化", "Cleared ${runIds.size} automations")
                    else L("已恢复 ${runIds.size} 条自动化", "Restored ${runIds.size} automations"),
                )
            }
            refreshAll(silent = true)
        }
    }

    suspend fun saveAutomation(deviceId: String, existingId: String?, input: AutomationInput): Result<Unit> = runCatching {
        val body = LeverJson.encodeToString(input)
        if (existingId == null) {
            LeverBridge.requestVoid("POST", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations", body)
            parent.showBanner(L("已创建自动化", "Automation created"))
        } else {
            LeverBridge.requestVoid("PUT", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(existingId)}", body)
            parent.showBanner(L("已更新自动化", "Automation updated"))
        }
        refreshAll(silent = true)
    }

    suspend fun fetchAutomationMemory(deviceId: String, automationId: String): Result<AutomationMemory> = runCatching {
        LeverBridge.request<AutomationMemory>(
            "GET",
            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automationId)}/memory",
        )
    }

    suspend fun saveAutomationMemory(deviceId: String, automationId: String, content: String): Result<AutomationMemory> = runCatching {
        val body = LeverJson.encodeToString(AutomationMemoryUpdate(content = content))
        val saved = LeverBridge.request<AutomationMemory>(
            "PUT",
            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automationId)}/memory",
            body,
        )
        parent.showBanner(L("已保存跨轮记忆", "Memory saved"))
        saved
    }

    suspend fun setAutomationMemoryEnabled(deviceId: String, automationId: String, enabled: Boolean): Result<Unit> = runCatching {
        val body = buildJsonObject { put("memoryEnabled", enabled) }.toString()
        LeverBridge.requestVoid(
            "PATCH",
            "/api/nodes/${LeverStore.enc(deviceId)}/tasks/automations/${LeverStore.enc(automationId)}",
            body,
        )
        parent.showBanner(if (enabled) L("已开启跨轮记忆", "Memory enabled") else L("已关闭跨轮记忆", "Memory disabled"))
        refreshAll(silent = true)
    }

    // MARK: - Works Organization (Pinning, Custom Ordering & Default Bookmark Note)

    fun organization(deviceId: String): WorksOrganizationSettings {
        val snapOrg = _state.value.worksByDevice[deviceId]?.organization
        if (snapOrg != null && !snapOrg.isEmpty) return snapOrg
        return localOrgFallback[deviceId] ?: WorksOrganizationSettings()
    }

    fun isProjectPinned(deviceId: String, projectId: String): Boolean =
        projectId in organization(deviceId).pinnedProjectIds

    fun projectPinRank(deviceId: String, projectId: String): Int? =
        organization(deviceId).pinnedProjectIds.indexOf(projectId).takeIf { it >= 0 }

    fun projectOrderRank(deviceId: String, projectId: String): Int? =
        organization(deviceId).projectOrder.indexOf(projectId).takeIf { it >= 0 }

    fun hasCustomProjectOrder(deviceId: String): Boolean =
        organization(deviceId).projectOrder.isNotEmpty()

    fun isNotePinned(deviceId: String, noteId: String): Boolean =
        noteId in organization(deviceId).pinnedNoteIds

    fun notePinRank(deviceId: String, noteId: String): Int? =
        organization(deviceId).pinnedNoteIds.indexOf(noteId).takeIf { it >= 0 }

    fun noteOrderRank(deviceId: String, noteId: String): Int? =
        organization(deviceId).noteOrder.indexOf(noteId).takeIf { it >= 0 }

    fun hasCustomNoteOrder(deviceId: String): Boolean =
        organization(deviceId).noteOrder.isNotEmpty()

    fun isBookmarkNote(deviceId: String, noteId: String): Boolean =
        _state.value.worksByDevice[deviceId]?.bookmarkNoteId == noteId

    private fun persistOrganization(deviceId: String, next: WorksOrganizationSettings, banner: String? = null) {
        if (next.isEmpty) localOrgFallback.remove(deviceId) else localOrgFallback[deviceId] = next
        _state.update { s ->
            val snap = s.worksByDevice[deviceId] ?: return@update s
            s.copy(worksByDevice = s.worksByDevice + (deviceId to snap.copy(organization = next)))
        }
        val payload = LeverJson.encodeToJsonElement(WorksOrganizationSettings.serializer(), next)
        parent.scope.launch {
            parent.db.saveKV("works-org-fallback", localOrgFallback.toMap())
            _state.value.worksByDevice[deviceId]?.let { parent.db.saveKV("works:$deviceId", it) }
            val raw = LeverJson.encodeToString(JsonElement.serializer(), payload)
            runCatching {
                LeverBridge.requestVoid("PUT", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/organization", raw)
                banner?.let { parent.showBanner(it) }
                refreshAll(silent = true)
            }.onFailure { err ->
                if (err is LeverCoreException.Http && (err.status == 404 || err.status == 405 || err.status == 501)) {
                    banner?.let { parent.showBanner(it) }
                } else if (err is LeverCoreException.Http && err.status in 400..499) {
                    parent.showBanner(err.message ?: L("操作被拒绝", "Action rejected"))
                } else {
                    enqueueWorkChange(
                        WorkChange(
                            id = UUID.randomUUID().toString().lowercase(),
                            deviceId = deviceId,
                            method = "PUT",
                            path = "/tasks/organization",
                            body = payload,
                        ),
                    )
                    banner?.let { parent.showBanner(it) }
                }
            }
        }
    }

    private fun mergeTierOrder(base: List<String>, visible: List<String>, reordered: List<String>): List<String> {
        val visibleSet = visible.toSet()
        val full = LinkedHashSet<String>()
        visible.forEach { full.add(it) }
        base.forEach { full.add(it) }
        var cursor = 0
        return full.map { id ->
            if (id in visibleSet && cursor < reordered.size) reordered[cursor++] else id
        }
    }

    fun togglePinProject(deviceId: String, projectId: String) {
        val clean = projectId.trim()
        if (clean.isEmpty()) return
        val org = organization(deviceId)
        val wasPinned = clean in org.pinnedProjectIds
        val nextPinned = if (wasPinned) {
            org.pinnedProjectIds.filterNot { it == clean }
        } else {
            listOf(clean) + org.pinnedProjectIds.filterNot { it == clean }
        }
        persistOrganization(
            deviceId,
            org.copy(pinnedProjectIds = nextPinned),
            banner = if (wasPinned) L("已取消项目置顶", "Project unpinned") else L("已置顶项目", "Project pinned"),
        )
    }

    fun moveProject(deviceId: String, projectId: String, delta: Int, tierVisibleIds: List<String>) {
        val idx = tierVisibleIds.indexOf(projectId)
        val target = (idx + delta).coerceIn(0, tierVisibleIds.lastIndex)
        if (idx < 0 || idx == target) return
        val reordered = tierVisibleIds.toMutableList().apply { add(target, removeAt(idx)) }
        val org = organization(deviceId)
        val next = if (projectId in org.pinnedProjectIds) {
            org.copy(pinnedProjectIds = mergeTierOrder(org.pinnedProjectIds, tierVisibleIds, reordered))
        } else {
            org.copy(projectOrder = mergeTierOrder(org.projectOrder, tierVisibleIds, reordered))
        }
        persistOrganization(deviceId, next)
    }

    fun moveProjectToTop(deviceId: String, projectId: String, tierVisibleIds: List<String>) {
        val idx = tierVisibleIds.indexOf(projectId)
        if (idx <= 0) return
        val reordered = listOf(projectId) + tierVisibleIds.filterNot { it == projectId }
        val org = organization(deviceId)
        val next = if (projectId in org.pinnedProjectIds) {
            org.copy(pinnedProjectIds = mergeTierOrder(org.pinnedProjectIds, tierVisibleIds, reordered))
        } else {
            org.copy(projectOrder = mergeTierOrder(org.projectOrder, tierVisibleIds, reordered))
        }
        persistOrganization(deviceId, next, banner = L("已移至顶部", "Moved to top"))
    }

    fun resetProjectOrder(deviceId: String) {
        val org = organization(deviceId)
        if (org.projectOrder.isEmpty()) return
        persistOrganization(deviceId, org.copy(projectOrder = emptyList()), banner = L("已恢复默认项目排序", "Project order reset"))
    }

    fun togglePinNote(deviceId: String, noteId: String) {
        val clean = noteId.trim()
        if (clean.isEmpty()) return
        val org = organization(deviceId)
        val wasPinned = clean in org.pinnedNoteIds
        val nextPinned = if (wasPinned) {
            org.pinnedNoteIds.filterNot { it == clean }
        } else {
            listOf(clean) + org.pinnedNoteIds.filterNot { it == clean }
        }
        persistOrganization(
            deviceId,
            org.copy(pinnedNoteIds = nextPinned),
            banner = if (wasPinned) L("已取消置顶", "Note unpinned") else L("已置顶笔记", "Note pinned"),
        )
    }

    fun moveNote(deviceId: String, noteId: String, delta: Int, tierVisibleIds: List<String>) {
        val idx = tierVisibleIds.indexOf(noteId)
        val target = (idx + delta).coerceIn(0, tierVisibleIds.lastIndex)
        if (idx < 0 || idx == target) return
        val reordered = tierVisibleIds.toMutableList().apply { add(target, removeAt(idx)) }
        val org = organization(deviceId)
        val next = if (noteId in org.pinnedNoteIds) {
            org.copy(pinnedNoteIds = mergeTierOrder(org.pinnedNoteIds, tierVisibleIds, reordered))
        } else {
            org.copy(noteOrder = mergeTierOrder(org.noteOrder, tierVisibleIds, reordered))
        }
        persistOrganization(deviceId, next)
    }

    fun resetNoteOrder(deviceId: String) {
        val org = organization(deviceId)
        if (org.noteOrder.isEmpty()) return
        persistOrganization(deviceId, org.copy(noteOrder = emptyList()), banner = L("已恢复默认笔记排序", "Note order reset"))
    }

    fun setBookmarkNote(deviceId: String, noteId: String) {
        val clean = noteId.trim()
        _state.update { s ->
            val snap = s.worksByDevice[deviceId] ?: return@update s
            s.copy(worksByDevice = s.worksByDevice + (deviceId to snap.copy(bookmarkNoteId = clean.ifEmpty { null })))
        }
        val payload = if (clean.isEmpty()) buildJsonObject {} else buildJsonObject { put("noteId", clean) }
        queueOrSendChange(
            deviceId,
            "PUT",
            "/tasks/notes/bookmark",
            payload,
            successBanner = if (clean.isEmpty()) L("已取消默认收藏笔记", "Cleared default bookmark note") else L("已设为默认收藏笔记", "Set as default bookmark note"),
        )
    }

    // MARK: - Offline Outbox & Relay Encrypted Dropbox Sync

    private fun queueOrSendChange(
        deviceId: String,
        method: String,
        path: String,
        body: JsonElement?,
        successBanner: String? = null,
    ) {
        val change = WorkChange(
            id = UUID.randomUUID().toString().lowercase(),
            deviceId = deviceId,
            method = method,
            path = path,
            body = body,
        )
        parent.scope.launch {
            runCatching {
                val raw = body?.let { LeverJson.encodeToString(JsonElement.serializer(), it) }.orEmpty()
                LeverBridge.requestVoid(method, "/api/nodes/${LeverStore.enc(deviceId)}$path", raw)
                successBanner?.let { parent.showBanner(it) }
                refreshAll(silent = true)
            }.onFailure { err ->
                if (err is LeverCoreException.Http && err.status in 400..499) {
                    parent.showBanner(err.message ?: L("操作被拒绝", "Action rejected"))
                } else {
                    enqueueWorkChange(change)
                    parent.showBanner(L("离线已暂存，恢复连接后自动同步", "Saved offline; will sync when reconnected"))
                }
            }
        }
    }

    private suspend fun enqueueWorkChange(change: WorkChange) {
        if (change.method == "PUT" && (change.path == "/tasks/organization" || change.path == "/tasks/notes/bookmark")) {
            outboxChanges.removeAll { it.deviceId == change.deviceId && it.method == change.method && it.path == change.path }
        }
        outboxChanges.add(change)
        parent.db.saveKV("works-outbox", outboxChanges.toList())
        _state.update { it.copy(pendingChangesCount = outboxChanges.size) }
        drainWorkChanges()
    }

    private suspend fun drainWorkChanges() {
        if (outboxChanges.isEmpty()) return
        val remaining = mutableListOf<WorkChange>()

        for (change in outboxChanges) {
            val device = parent.deviceById(change.deviceId)
            val rawBody = change.body?.let { LeverJson.encodeToString(JsonElement.serializer(), it) }.orEmpty()
            if (device?.online == true || change.assets.isEmpty()) {
                val result = runCatching {
                    for (h in change.assets) uploadCachedNoteAsset(change.deviceId, h)
                    LeverBridge.requestVoid(change.method, "/api/nodes/${LeverStore.enc(change.deviceId)}${change.path}", rawBody)
                }
                if (result.isSuccess) {
                    change.noteId?.let { removeNoteDraft("${change.deviceId}|$it") }
                    continue
                }
                val err = result.exceptionOrNull()
                if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                    parent.showBanner(err.message ?: L("离线变更已被拒绝（HTTP ${err.status}）", "Offline change rejected (HTTP ${err.status})"))
                    continue
                }
            }
            remaining.add(change)
        }
        outboxChanges.clear()
        outboxChanges.addAll(remaining)
        parent.db.saveKV("works-outbox", outboxChanges.toList())
        _state.update { it.copy(pendingChangesCount = outboxChanges.size) }
    }

    private suspend fun persistNoteDraft(key: String, draft: NoteDraft) {
        val next = _state.value.noteDrafts + (key to draft)
        _state.update { it.copy(noteDrafts = next) }
        parent.db.saveKV("note-drafts", next)
    }

    private suspend fun removeNoteDraft(key: String) {
        if (!_state.value.noteDrafts.containsKey(key)) return
        val next = _state.value.noteDrafts - key
        _state.update { it.copy(noteDrafts = next) }
        parent.db.saveKV("note-drafts", next)
    }

    private fun rebuildUnifiedTasks() {
        val deviceNames = parent.state.value.hostDevices.associate { it.id to it.name }
        val items = WorksIssueApi.projectUnifiedTasks(_state.value.worksByDevice, deviceNames)
        _state.update { it.copy(unifiedTasks = items) }
        rescheduleDeadlines()
    }

    fun rescheduleDeadlines() {
        DeadlineReminderScheduler.syncReminders(
            context = parent.appContext,
            enabled = parent.state.value.deadlineRemindersEnabled,
            tasks = _state.value.unifiedTasks,
        )
    }

    companion object {
        private val NOTE_ASSET_HASH_REGEX = Regex("^[a-f0-9]{64}$")
    }
}
