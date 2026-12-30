package app.lever.mobile.store

import android.content.Context
import androidx.compose.runtime.Immutable
import app.lever.mobile.core.CoreWriteResult
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.core.push.DeadlineReminderScheduler
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.io.File
import java.net.URLDecoder
import java.security.MessageDigest
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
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
    val pendingOpenTask: Pair<String, String>? = null,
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

@Immutable
data class NoteSaveResult(
    val note: TaskNote,
    val committed: Boolean,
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
    private val outboxMutex = Mutex()
    private var isDrainingOutbox = false
    private var redrainRequested = false
    private var refreshJob: Job? = null
    private var pendingRefresh = false
    private var pendingRefreshSilent = true
    private val serverWorksByDevice = mutableMapOf<String, WorksSnapshot>()
    private val serverAutomationsByDevice = mutableMapOf<String, AutomationSnapshot>()
    private val localOrgFallback = mutableMapOf<String, WorksOrganizationSettings>()
    private val hostOnlineSinceMs = mutableMapOf<String, Long>()
    private val recentLocalSavedVersions = mutableMapOf<String, LinkedHashSet<String>>()
    private val lastAutomationRefreshMs = mutableMapOf<String, Long>()
    private val inFlightAutomationRefresh = mutableSetOf<String>()
    private val noteAssetsDir: File = File(parent.appContext.filesDir, "NoteAssets").apply { mkdirs() }

    private val _remoteNoteUpdates = MutableSharedFlow<Pair<String, TaskNote>>(
        replay = 0,
        extraBufferCapacity = 32,
    )
    val remoteNoteUpdates: SharedFlow<Pair<String, TaskNote>> = _remoteNoteUpdates.asSharedFlow()

    fun requestOpenTask(deviceId: String, taskId: String) {
        if (deviceId.isBlank() || taskId.isBlank()) return
        _state.update { it.copy(pendingOpenTask = deviceId to taskId) }
    }

    fun consumePendingOpenTask(): Pair<String, String>? {
        val current = _state.value.pendingOpenTask
        if (current != null) {
            _state.update { it.copy(pendingOpenTask = null) }
        }
        return current
    }

    fun isLocalSavedVersion(deviceId: String, noteId: String, version: String): Boolean {
        if (version.isBlank()) return false
        return synchronized(recentLocalSavedVersions) {
            recentLocalSavedVersions["$deviceId|$noteId"]?.contains(version) == true
        }
    }

    private fun recordLocalSavedVersion(deviceId: String, noteId: String, version: String) {
        if (version.isBlank()) return
        synchronized(recentLocalSavedVersions) {
            val set = recentLocalSavedVersions.getOrPut("$deviceId|$noteId") { LinkedHashSet() }
            set.remove(version)
            set.add(version)
            while (set.size > 12) {
                val it = set.iterator()
                if (it.hasNext()) {
                    it.next()
                    it.remove()
                }
            }
        }
    }

    suspend fun discardLocalNoteChanges(deviceId: String, noteId: String) {
        val draftKey = "$deviceId|$noteId"
        removeNoteDraft(draftKey)
        val remainingCount = outboxMutex.withLock {
            val removed = outboxChanges.removeAll { it.deviceId == deviceId && it.noteId == noteId }
            if (removed) parent.db.saveKV("works-outbox", outboxChanges.toList())
            outboxChanges.size
        }
        _state.update {
            it.copy(
                pendingChangesCount = remainingCount,
                noteConflict = it.noteConflict?.takeUnless { c -> c.deviceId == deviceId && c.noteId == noteId },
            )
        }
        reprojectDeviceWorks(deviceId)
    }

    suspend fun fetchRemoteNoteForApply(deviceId: String, noteId: String): TaskNote? {
        val fresh = runCatching {
            LeverBridge.request<TaskNote>(
                "GET",
                "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(noteId)}",
            )
        }.getOrNull() ?: return null
        parent.db.saveNoteDoc(deviceId, fresh, fresh.plainText)
        updateSummaryFromNote(deviceId, fresh)
        return fresh
    }

    fun handleRemoteNoteSignal(deviceId: String, noteId: String, version: String?) {
        if (!parent.state.value.isPaired || deviceId.isBlank() || noteId.isBlank()) return
        if (!version.isNullOrBlank() && isLocalSavedVersion(deviceId, noteId, version)) return
        parent.scope.launch {
            val fresh = fetchRemoteNoteForApply(deviceId, noteId) ?: return@launch
            if (isLocalSavedVersion(deviceId, noteId, fresh.version)) return@launch
            _remoteNoteUpdates.tryEmit(deviceId to fresh)
        }
    }

    private fun updateSummaryFromNote(deviceId: String, note: TaskNote, updatedAt: Long = System.currentTimeMillis()) {
        val raw = synchronized(serverWorksByDevice) {
            val cur = serverWorksByDevice[deviceId] ?: _state.value.worksByDevice[deviceId] ?: return
            val idx = cur.notes.indexOfFirst { it.id == note.id }
            val nextNotes = if (idx >= 0) {
                cur.notes.mapIndexed { i, n ->
                    if (i != idx) n else n.copy(
                        title = note.title,
                        project = note.project,
                        version = note.version,
                        state = note.state ?: n.state,
                        updatedAt = maxOf(updatedAt, n.updatedAt ?: 0L),
                    )
                }
            } else {
                listOf(
                    TaskNoteSummary(
                        id = note.id,
                        title = note.title,
                        project = note.project,
                        version = note.version,
                        updatedAt = updatedAt,
                        state = note.state ?: "active",
                        directory = note.directory,
                    ),
                ) + cur.notes
            }
            val updated = cur.copy(notes = nextNotes)
            serverWorksByDevice[deviceId] = updated
            updated
        }
        parent.scope.launch {
            parent.db.saveKV("works:$deviceId", raw)
            reprojectDeviceWorks(deviceId)
        }
    }

    suspend fun pruneRemovedDevices(keepDeviceIds: Set<String>) {
        val removedDevices = mutableSetOf<String>()
        synchronized(serverWorksByDevice) {
            removedDevices.addAll(serverWorksByDevice.keys.filter { it !in keepDeviceIds })
            serverWorksByDevice.keys.retainAll(keepDeviceIds)
        }
        synchronized(serverAutomationsByDevice) {
            removedDevices.addAll(serverAutomationsByDevice.keys.filter { it !in keepDeviceIds })
            serverAutomationsByDevice.keys.retainAll(keepDeviceIds)
        }
        removedDevices.addAll(_state.value.worksByDevice.keys.filter { it !in keepDeviceIds })
        removedDevices.addAll(_state.value.automationsByDevice.keys.filter { it !in keepDeviceIds })
        localOrgFallback.keys.retainAll(keepDeviceIds)
        hostOnlineSinceMs.keys.retainAll(keepDeviceIds)
        lastAutomationRefreshMs.keys.retainAll(keepDeviceIds)
        inFlightAutomationRefresh.retainAll(keepDeviceIds)
        synchronized(recentLocalSavedVersions) {
            recentLocalSavedVersions.keys.retainAll { it.substringBefore("|") in keepDeviceIds }
        }
        val remainingOutbox = outboxMutex.withLock {
            val changed = outboxChanges.removeAll { it.deviceId !in keepDeviceIds }
            if (changed) parent.db.saveKV("works-outbox", outboxChanges.toList())
            outboxChanges.size
        }
        val filteredDrafts = _state.value.noteDrafts.filterKeys { it.substringBefore("|") in keepDeviceIds }
        if (filteredDrafts.size != _state.value.noteDrafts.size) {
            parent.db.saveKV("note-drafts", filteredDrafts)
        }
        parent.db.saveKV("works-org-fallback", localOrgFallback.toMap())
        for (devId in removedDevices) {
            parent.db.deleteDeviceNotes(devId)
            parent.updateActiveWatchedSessions(devId, emptySet())
        }
        _state.update { s ->
            s.copy(
                worksByDevice = s.worksByDevice.filterKeys { it in keepDeviceIds },
                automationsByDevice = s.automationsByDevice.filterKeys { it in keepDeviceIds },
                noteDrafts = filteredDrafts,
                pendingChangesCount = remainingOutbox,
                worksDeviceFilter = s.worksDeviceFilter?.takeIf { it in keepDeviceIds },
                automationsDeviceFilter = s.automationsDeviceFilter?.takeIf { it in keepDeviceIds },
                selectedDeviceFilter = s.selectedDeviceFilter?.takeIf { it in keepDeviceIds },
                noteConflict = s.noteConflict?.takeIf { it.deviceId in keepDeviceIds },
                pendingOpenTask = s.pendingOpenTask?.takeIf { it.first in keepDeviceIds },
            )
        }
        rebuildUnifiedTasks()
    }

    suspend fun clearAll() {
        refreshJob?.cancel()
        refreshJob = null
        pendingRefresh = false
        pendingRefreshSilent = true
        outboxMutex.withLock {
            outboxChanges.clear()
            redrainRequested = false
        }
        synchronized(serverWorksByDevice) { serverWorksByDevice.clear() }
        synchronized(serverAutomationsByDevice) { serverAutomationsByDevice.clear() }
        synchronized(recentLocalSavedVersions) { recentLocalSavedVersions.clear() }
        localOrgFallback.clear()
        hostOnlineSinceMs.clear()
        lastAutomationRefreshMs.clear()
        inFlightAutomationRefresh.clear()
        parent.clearAllActiveWatchedSessions()
        _state.update { s ->
            s.copy(
                worksByDevice = emptyMap(),
                automationsByDevice = emptyMap(),
                unifiedTasks = emptyList(),
                pendingChangesCount = 0,
                noteDrafts = emptyMap(),
                isSyncing = false,
                noteConflict = null,
                pendingOpenTask = null,
            )
        }
        rescheduleDeadlines()
    }

    private fun activeWatchedSessionIds(snap: AutomationSnapshot?): Set<String> {
        if (snap == null) return emptySet()
        return snap.automations.asSequence()
            .filter { it.sessionBound == true && it.enabled }
            .mapNotNull { it.destination.sessionId?.trim()?.takeIf { sid -> sid.isNotEmpty() } }
            .toSet()
    }

    private fun syncActiveWatchedSessionsToStore(deviceId: String, snap: AutomationSnapshot?) {
        parent.updateActiveWatchedSessions(deviceId, activeWatchedSessionIds(snap))
    }

    private suspend fun reprojectDeviceWorks(deviceId: String) {
        val raw = synchronized(serverWorksByDevice) { serverWorksByDevice[deviceId] } ?: return
        val outboxSnapshot = outboxMutex.withLock { outboxChanges.toList() }
        val projected = applyOptimisticWorksOverlay(
            raw = raw,
            deviceId = deviceId,
            outboxChanges = outboxSnapshot,
            noteDrafts = _state.value.noteDrafts,
            localOrgFallback = localOrgFallback[deviceId],
        )
        _state.update { s ->
            if (s.worksByDevice[deviceId] == projected) s
            else s.copy(worksByDevice = s.worksByDevice + (deviceId to projected))
        }
        rebuildUnifiedTasks()
    }

    fun bootstrap() {
        parent.scope.launch {
            val savedChanges = parent.db.loadKV<List<WorkChange>>("works-outbox").orEmpty()
            val pendingCount = outboxMutex.withLock {
                outboxChanges.clear()
                outboxChanges.addAll(savedChanges)
                outboxChanges.size
            }
            val savedOrg = parent.db.loadKV<Map<String, WorksOrganizationSettings>>("works-org-fallback").orEmpty()
            localOrgFallback.clear()
            localOrgFallback.putAll(savedOrg)
            val savedDrafts = parent.db.loadKV<Map<String, NoteDraft>>("note-drafts").orEmpty()

            val outboxSnapshot = outboxMutex.withLock { outboxChanges.toList() }
            val cachedWorks = mutableMapOf<String, WorksSnapshot>()
            val cachedAutos = mutableMapOf<String, AutomationSnapshot>()
            for (dev in parent.state.value.hostDevices) {
                parent.db.loadKV<WorksSnapshot>("works:${dev.id}")?.let { snap ->
                    synchronized(serverWorksByDevice) { serverWorksByDevice[dev.id] = snap }
                    cachedWorks[dev.id] = applyOptimisticWorksOverlay(
                        raw = snap,
                        deviceId = dev.id,
                        outboxChanges = outboxSnapshot,
                        noteDrafts = savedDrafts,
                        localOrgFallback = localOrgFallback[dev.id],
                    )
                }
                parent.db.loadKV<AutomationSnapshot>("automations:${dev.id}")?.let { snap ->
                    synchronized(serverAutomationsByDevice) { serverAutomationsByDevice[dev.id] = snap }
                    val projected = applyOptimisticAutomationsOverlay(snap, dev.id, outboxSnapshot)
                    cachedAutos[dev.id] = projected
                    syncActiveWatchedSessionsToStore(dev.id, projected)
                }
            }
            _state.update {
                it.copy(
                    worksByDevice = cachedWorks,
                    automationsByDevice = cachedAutos,
                    noteDrafts = savedDrafts,
                    pendingChangesCount = pendingCount,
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
        if (refreshJob?.isActive == true) {
            pendingRefresh = true
            if (!silent) pendingRefreshSilent = false
            return
        }
        refreshJob = parent.scope.launch {
            var currentSilent = silent
            try {
                while (parent.state.value.isPaired) {
                    if (!currentSilent) _state.update { it.copy(isSyncing = true) }
                    performSingleRefreshPass()
                    if (pendingRefresh) {
                        currentSilent = pendingRefreshSilent
                        pendingRefresh = false
                        pendingRefreshSilent = true
                        continue
                    }
                    break
                }
            } catch (ce: CancellationException) {
                throw ce
            } finally {
                _state.update { it.copy(isSyncing = false) }
            }
        }
    }

    private suspend fun performSingleRefreshPass() {
        val nowOnlineMs = System.currentTimeMillis()
        val hosts = parent.state.value.hostDevices
        val onlineHostIds = mutableSetOf<String>()
        for (h in hosts) {
            if (h.online) {
                onlineHostIds.add(h.id)
                hostOnlineSinceMs.putIfAbsent(h.id, nowOnlineMs)
            } else {
                hostOnlineSinceMs.remove(h.id)
            }
        }
        hostOnlineSinceMs.keys.retainAll(onlineHostIds)

        drainWorkChanges()

        val liveRefreshedWorks = mutableMapOf<String, Pair<Long, WorksSnapshot>>()
        val fetchedWorksByDevice = mutableMapOf<String, Pair<Boolean, WorksSnapshot>>()
        val fetchedAutosByDevice = mutableMapOf<String, Pair<Boolean, AutomationSnapshot>>()

        coroutineScope {
            hosts.map { host ->
                async {
                    coroutineScope {
                        val worksTask = async {
                            if (host.node?.supportsWorks != false) {
                                val startedMs = System.currentTimeMillis()
                                runCatching {
                                    LeverBridge.requestWithSource<WorksSnapshot>(
                                        "GET",
                                        "/api/nodes/${LeverStore.enc(host.id)}/tasks/snapshot",
                                    )
                                }.getOrNull()?.let { res ->
                                    synchronized(fetchedWorksByDevice) {
                                        fetchedWorksByDevice[host.id] = res.fromCache to res.value
                                    }
                                    if (!res.fromCache) {
                                        hostOnlineSinceMs.putIfAbsent(host.id, startedMs)
                                        synchronized(liveRefreshedWorks) {
                                            liveRefreshedWorks[host.id] = startedMs to res.value
                                        }
                                        synchronized(serverWorksByDevice) {
                                            serverWorksByDevice[host.id] = res.value
                                        }
                                        parent.db.saveKV("works:${host.id}", res.value)
                                    } else {
                                        val hadServer = synchronized(serverWorksByDevice) {
                                            if (serverWorksByDevice[host.id] == null) {
                                                serverWorksByDevice[host.id] = res.value
                                                false
                                            } else true
                                        }
                                        if (!hadServer && _state.value.worksByDevice[host.id] == null) {
                                            parent.db.saveKV("works:${host.id}", res.value)
                                        }
                                    }
                                }
                            }
                        }
                        val autoTask = async {
                            if (host.node?.supportsAutomations != false) {
                                runCatching {
                                    LeverBridge.requestWithSource<AutomationSnapshot>(
                                        "GET",
                                        "/api/nodes/${LeverStore.enc(host.id)}/tasks/automation-snapshot",
                                    )
                                }.getOrNull()?.let { res ->
                                    synchronized(fetchedAutosByDevice) {
                                        fetchedAutosByDevice[host.id] = res.fromCache to res.value
                                    }
                                    if (!res.fromCache) {
                                        lastAutomationRefreshMs[host.id] = System.currentTimeMillis()
                                        synchronized(serverAutomationsByDevice) {
                                            serverAutomationsByDevice[host.id] = res.value
                                        }
                                        parent.db.saveKV("automations:${host.id}", res.value)
                                    } else {
                                        val hadServer = synchronized(serverAutomationsByDevice) {
                                            if (serverAutomationsByDevice[host.id] == null) {
                                                serverAutomationsByDevice[host.id] = res.value
                                                false
                                            } else true
                                        }
                                        if (!hadServer && _state.value.automationsByDevice[host.id] == null) {
                                            parent.db.saveKV("automations:${host.id}", res.value)
                                        }
                                    }
                                }
                            }
                        }
                        worksTask.await()
                        autoTask.await()
                    }
                }
            }.awaitAll()
        }

        // Reconcile Dropbox queued changes only against live (!fromCache) snapshots once Host has been online.
        val (pendingCount, remainingOutboxSnapshot) = outboxMutex.withLock {
            if (liveRefreshedWorks.isNotEmpty()) {
                val pruned = outboxChanges.removeAll { ch ->
                    val (startedMs, snap) = liveRefreshedWorks[ch.deviceId] ?: return@removeAll false
                    shouldPruneDropboxQueuedChange(
                        change = ch,
                        snapshot = snap,
                        refreshStartedMs = startedMs,
                        hostOnlineSinceMs = hostOnlineSinceMs[ch.deviceId],
                        noteDrafts = _state.value.noteDrafts,
                    )
                }
                if (pruned) {
                    parent.db.saveKV("works-outbox", outboxChanges.toList())
                }
            }
            outboxChanges.size to outboxChanges.toList()
        }

        // Reconcile Dropbox-queued note drafts whose remote version has advanced on the live host.
        if (liveRefreshedWorks.isNotEmpty()) {
            val currentDrafts = _state.value.noteDrafts
            for ((devId, pair) in liveRefreshedWorks) {
                val liveSnap = pair.second
                val prefix = "$devId|"
                for ((draftKey, draft) in currentDrafts) {
                    if (!draftKey.startsWith(prefix) || !draft.queuedInDropbox || draft.conflict) continue
                    val noteId = draftKey.removePrefix(prefix)
                    val hasUnqueued = remainingOutboxSnapshot.any {
                        it.deviceId == devId && it.noteId == noteId && !it.queuedInDropbox
                    }
                    if (hasUnqueued) continue
                    val summaryVer = liveSnap.notes.firstOrNull { it.id == noteId }?.version.orEmpty()
                    if (summaryVer.isNotEmpty() && summaryVer != draft.base.version) {
                        parent.scope.launch {
                            reconcileQueuedDraftFromLiveHost(devId, noteId, draft.updatedAt)
                        }
                    }
                }
            }
        }

        // Re-read LATEST state AFTER awaitAll so concurrent optimistic mutations are never clobbered.
        val latestDrafts = _state.value.noteDrafts
        val nextWorks = _state.value.worksByDevice.toMutableMap()
        val nextAutos = _state.value.automationsByDevice.toMutableMap()

        for ((devId, pair) in fetchedWorksByDevice) {
            val (fromCache, fetchedSnap) = pair
            if (fromCache && nextWorks.containsKey(devId)) continue
            val baseSnap = synchronized(serverWorksByDevice) { serverWorksByDevice[devId] } ?: fetchedSnap
            nextWorks[devId] = applyOptimisticWorksOverlay(
                raw = baseSnap,
                deviceId = devId,
                outboxChanges = remainingOutboxSnapshot,
                noteDrafts = latestDrafts,
                localOrgFallback = localOrgFallback[devId],
            )
        }
        // Also re-apply overlays for any host with live server snapshot that was skipped or had outbox pruned.
        val serverWorkDevices = synchronized(serverWorksByDevice) { serverWorksByDevice.toMap() }
        for ((devId, rawSnap) in serverWorkDevices) {
            if (devId !in fetchedWorksByDevice && devId in nextWorks) {
                nextWorks[devId] = applyOptimisticWorksOverlay(
                    raw = rawSnap,
                    deviceId = devId,
                    outboxChanges = remainingOutboxSnapshot,
                    noteDrafts = latestDrafts,
                    localOrgFallback = localOrgFallback[devId],
                )
            }
        }

        for ((devId, pair) in fetchedAutosByDevice) {
            val (fromCache, fetchedSnap) = pair
            if (fromCache && nextAutos.containsKey(devId)) continue
            val baseSnap = synchronized(serverAutomationsByDevice) { serverAutomationsByDevice[devId] } ?: fetchedSnap
            val projected = applyOptimisticAutomationsOverlay(baseSnap, devId, remainingOutboxSnapshot)
            nextAutos[devId] = projected
            syncActiveWatchedSessionsToStore(devId, projected)
        }

        _state.update {
            it.copy(
                worksByDevice = nextWorks,
                automationsByDevice = nextAutos,
                pendingChangesCount = pendingCount,
            )
        }
        rebuildUnifiedTasks()
    }

    private suspend fun reconcileQueuedDraftFromLiveHost(deviceId: String, noteId: String, expectedUpdatedAt: Long) {
        val draftKey = "$deviceId|$noteId"
        val beforeDraft = _state.value.noteDrafts[draftKey] ?: return
        if (!beforeDraft.queuedInDropbox || beforeDraft.conflict) return
        val fresh = runCatching {
            LeverBridge.request<TaskNote>(
                "GET",
                "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(noteId)}",
            )
        }.getOrNull() ?: return
        val latestDraft = _state.value.noteDrafts[draftKey] ?: return
        if (!latestDraft.queuedInDropbox || latestDraft.conflict) return
        parent.db.saveNoteDoc(deviceId, fresh, fresh.plainText)
        updateSummaryFromNote(deviceId, fresh)
        if (latestDraft.updatedAt == expectedUpdatedAt && noteMatchesDraft(fresh, latestDraft)) {
            removeNoteDraft(draftKey)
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

    fun isDeviceReadOnlyFs(deviceId: String): Boolean =
        parent.deviceById(deviceId)?.node?.readOnlyFs == true

    fun canMutateTaskCompletion(item: UnifiedTaskItem): Boolean {
        if ((item.sourceKind == "note" || item.sourceKind == "automation") && isDeviceReadOnlyFs(item.deviceId)) {
            return false
        }
        return true
    }

    fun canMutateAutomationState(item: UnifiedTaskItem): Boolean =
        item.sourceKind != "automation" || !isDeviceReadOnlyFs(item.deviceId)

    fun toggleTaskDone(item: UnifiedTaskItem) {
        if (!canMutateTaskCompletion(item)) {
            parent.showBanner(L("该设备为只读，无法修改笔记或自动化任务完成状态", "This device is read-only; note and automation completion cannot be modified"))
            return
        }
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
                    readOnly = isDeviceReadOnlyFs(deviceId),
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

    suspend fun saveTaskView(deviceId: String, view: TaskView): Result<TaskView> {
        val raw = LeverJson.encodeToString(view)
        val payload = LeverJson.encodeToJsonElement(view)
        val changeId = UUID.randomUUID().toString().lowercase()
        val relativePath = "/tasks/views/${LeverStore.enc(view.id)}"
        fun applyOptimisticView() {
            _state.update { s ->
                val snap = s.worksByDevice[deviceId] ?: return@update s
                val idx = snap.views.indexOfFirst { it.id == view.id }
                val nextViews = if (idx >= 0) {
                    snap.views.mapIndexed { i, v -> if (i == idx) view else v }
                } else {
                    snap.views + view
                }
                s.copy(worksByDevice = s.worksByDevice + (deviceId to snap.copy(views = nextViews)))
            }
        }
        return try {
            when (
                val res = LeverBridge.requestWrite<TaskView>(
                    "PUT",
                    "/api/nodes/${LeverStore.enc(deviceId)}$relativePath",
                    raw,
                    allowDropbox = true,
                    dropboxId = changeId,
                )
            ) {
                is CoreWriteResult.Committed -> {
                    parent.showBanner(L("已保存任务视图", "View saved"))
                    refreshAll(silent = true)
                    Result.success(res.value)
                }
                CoreWriteResult.QueuedInDropbox -> {
                    applyOptimisticView()
                    recordDropboxQueuedChange(
                        WorkChange(
                            id = changeId,
                            deviceId = deviceId,
                            method = "PUT",
                            path = relativePath,
                            body = payload,
                            queuedInDropbox = true,
                            queuedAtMs = System.currentTimeMillis(),
                        ),
                    )
                    parent.showBanner(L("离线已暂存，电脑唤醒后自动同步", "Saved offline; will sync once desktop wakes"))
                    Result.success(view)
                }
            }
        } catch (err: Throwable) {
            if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                return Result.failure(err)
            }
            applyOptimisticView()
            enqueueWorkChange(
                WorkChange(
                    id = changeId,
                    deviceId = deviceId,
                    method = "PUT",
                    path = relativePath,
                    body = payload,
                ),
            )
            parent.showBanner(L("离线已暂存，恢复连接后自动同步", "Saved offline; will sync when reconnected"))
            Result.success(view)
        }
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

    private fun noteMatchesDraft(note: TaskNote, draft: NoteDraft): Boolean {
        val rawTitle = draft.title.trim()
        val titleMatches = if (rawTitle.isEmpty()) {
            note.title == L("未命名笔记", "Untitled Note") ||
                note.title.equals("Untitled Note", ignoreCase = true) ||
                note.title == "未命名笔记"
        } else {
            note.title == rawTitle || note.title == rawTitle.take(100)
        }
        return titleMatches &&
            (note.project ?: "") == (draft.project?.trim() ?: "") &&
            note.markdown == draft.markdown
    }

    private fun snapshotHasNote(deviceId: String, noteId: String): Boolean {
        val liveSnap = synchronized(serverWorksByDevice) { serverWorksByDevice[deviceId] }
        if (liveSnap != null) {
            return liveSnap.notes.any { it.id == noteId }
        }
        return _state.value.worksByDevice[deviceId]?.notes?.any { it.id == noteId && !it.version.isNullOrBlank() } == true
    }

    suspend fun loadNote(deviceId: String, noteId: String): TaskNote? {
        val draftKey = "$deviceId|$noteId"
        val draft = _state.value.noteDrafts[draftKey]
        val fresh = runCatching {
            LeverBridge.request<TaskNote>("GET", "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes/${LeverStore.enc(noteId)}")
        }.getOrNull()
        if (fresh != null) {
            parent.db.saveNoteDoc(deviceId, fresh, fresh.plainText)
            if (draft != null) {
                if (noteMatchesDraft(fresh, draft)) {
                    removeNoteDraft(draftKey)
                    return fresh
                }
                // NEVER stamp fresh.version onto an unmerged stale draft; preserve draft.base.version
                // so the next save runs through Host 3-way merge (base = draft.base) and protects Desktop edits.
                return draft.base.copy(title = draft.title, project = draft.project, markdown = draft.markdown)
            }
            return fresh
        }
        val cached = parent.db.loadNoteDoc(deviceId, noteId)
        if (draft != null) {
            return draft.base.copy(title = draft.title, project = draft.project, markdown = draft.markdown)
        }
        return cached
    }

    suspend fun createNote(deviceId: String, title: String, project: String?, markdown: String = ""): Result<TaskNote> {
        val id = UUID.randomUUID().toString().lowercase()
        val safeTitle = title.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
        val cleanProject = project?.trim()?.takeIf { it.isNotEmpty() }
        val mutationId = UUID.randomUUID().toString().lowercase()
        val payload = buildJsonObject {
            put("id", id)
            put("title", safeTitle)
            cleanProject?.let { put("project", it) }
            put("markdown", markdown)
            put("mutationId", mutationId)
        }
        val body = LeverJson.encodeToString(payload)
        fun insertOptimisticSummary(nowMs: Long) {
            _state.update { s ->
                val snap = s.worksByDevice[deviceId] ?: return@update s
                if (snap.notes.any { it.id == id }) return@update s
                val summary = TaskNoteSummary(
                    id = id,
                    title = safeTitle,
                    project = cleanProject,
                    updatedAt = nowMs,
                    state = "active",
                )
                val updatedSnap = snap.copy(notes = listOf(summary) + snap.notes)
                s.copy(worksByDevice = s.worksByDevice + (deviceId to updatedSnap))
            }
        }
        return try {
            when (
                val res = LeverBridge.requestWrite<TaskNote>(
                    "POST",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/notes",
                    body,
                    allowDropbox = true,
                    dropboxId = mutationId,
                )
            ) {
                is CoreWriteResult.Committed -> {
                    parent.db.saveNoteDoc(deviceId, res.value, res.value.plainText)
                    refreshAll(silent = true)
                    Result.success(res.value)
                }
                CoreWriteResult.QueuedInDropbox -> {
                    val nowMs = System.currentTimeMillis()
                    val localNote = TaskNote(
                        id = id,
                        title = safeTitle,
                        project = cleanProject,
                        state = "active",
                        version = "",
                        path = "",
                        markdown = markdown,
                    )
                    persistNoteDraft(
                        "$deviceId|$id",
                        NoteDraft(
                            base = localNote,
                            title = safeTitle,
                            project = cleanProject,
                            markdown = markdown,
                            updatedAt = nowMs,
                            queuedInDropbox = true,
                            lastQueuedMutationId = mutationId,
                            queuedMutationIds = listOf(mutationId),
                        ),
                    )
                    recordDropboxQueuedChange(
                        WorkChange(
                            id = mutationId,
                            deviceId = deviceId,
                            method = "POST",
                            path = "/tasks/notes",
                            body = payload,
                            noteId = id,
                            queuedInDropbox = true,
                            queuedAtMs = nowMs,
                        ),
                    )
                    insertOptimisticSummary(nowMs)
                    parent.showBanner(L("离线已暂存，电脑唤醒后自动同步", "Saved offline; will sync once desktop wakes"))
                    Result.success(localNote)
                }
            }
        } catch (err: Throwable) {
            if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                return Result.failure(err)
            }
            val nowMs = System.currentTimeMillis()
            val localNote = TaskNote(
                id = id,
                title = safeTitle,
                project = cleanProject,
                state = "active",
                version = "",
                path = "",
                markdown = markdown,
            )
            persistNoteDraft(
                "$deviceId|$id",
                NoteDraft(
                    base = localNote,
                    title = safeTitle,
                    project = cleanProject,
                    markdown = markdown,
                    updatedAt = nowMs,
                    queuedInDropbox = false,
                ),
            )
            enqueueWorkChange(
                WorkChange(
                    id = mutationId,
                    deviceId = deviceId,
                    method = "POST",
                    path = "/tasks/notes",
                    body = payload,
                    noteId = id,
                ),
            )
            insertOptimisticSummary(nowMs)
            parent.showBanner(L("离线已暂存，联网或电脑唤醒后自动同步", "Saved offline; will sync once connected or desktop wakes"))
            Result.success(localNote)
        }
    }

    suspend fun saveNote(
        deviceId: String,
        baseNote: TaskNote,
        title: String,
        project: String?,
        markdown: String,
        assets: List<String> = emptyList(),
        forceOverwrite: Boolean = false,
    ): Result<NoteSaveResult> {
        val draftKey = "$deviceId|${baseNote.id}"
        val existingDraft = _state.value.noteDrafts[draftKey]
        val trueBase = if (forceOverwrite) baseNote else (existingDraft?.base ?: baseNote)
        val mergedAssets = (existingDraft?.assets.orEmpty() + assets).distinct()
        val mutationId = UUID.randomUUID().toString().lowercase()
        val (prevMutationId, prevMutationIds) = effectivePrevMutationIds(existingDraft, excluding = mutationId)
        val isOfflineCreatedNote = trueBase.version.isBlank() && !snapshotHasNote(deviceId, baseNote.id)
        val draft = NoteDraft(
            base = trueBase,
            title = title,
            project = project,
            markdown = markdown,
            assets = mergedAssets,
            queuedInDropbox = false,
            lastQueuedMutationId = existingDraft?.lastQueuedMutationId,
            queuedMutationIds = existingDraft?.queuedMutationIds.orEmpty(),
        )
        persistNoteDraft(draftKey, draft)

        val method = if (isOfflineCreatedNote) "POST" else "PUT"
        val relativePath = if (isOfflineCreatedNote) "/tasks/notes" else "/tasks/notes/${LeverStore.enc(baseNote.id)}"
        val body = buildJsonObject {
            put("id", baseNote.id)
            put("title", title)
            project?.let { put("project", it) }
            put("markdown", markdown)
            put("mutationId", mutationId)
            if (prevMutationId != null && prevMutationId != mutationId) {
                put("prevMutationId", prevMutationId)
            }
            if (prevMutationIds.isNotEmpty()) {
                put("prevMutationIds", JsonArray(prevMutationIds.map { JsonPrimitive(it) }))
            }
            if (!isOfflineCreatedNote) {
                put("version", trueBase.version)
                if (!forceOverwrite) {
                    put("base", LeverJson.encodeToJsonElement(TaskNoteBase(trueBase.title, trueBase.project, trueBase.markdown)))
                } else {
                    put("force", true)
                }
            }
        }

        return try {
            for (hash in mergedAssets) {
                uploadCachedNoteAsset(deviceId, hash)
            }
            when (
                val res = LeverBridge.requestWrite<TaskNote>(
                    method,
                    "/api/nodes/${LeverStore.enc(deviceId)}$relativePath",
                    LeverJson.encodeToString(body),
                    allowDropbox = mergedAssets.isEmpty(),
                    dropboxId = mutationId,
                )
            ) {
                is CoreWriteResult.Committed -> {
                    val saved = res.value
                    recordLocalSavedVersion(deviceId, saved.id, saved.version)
                    parent.db.saveNoteDoc(deviceId, saved, saved.plainText)
                    updateSummaryFromNote(deviceId, saved)
                    removeNoteDraft(draftKey)
                    val remainingCount = outboxMutex.withLock {
                        outboxChanges.removeAll { it.deviceId == deviceId && it.noteId == baseNote.id }
                        parent.db.saveKV("works-outbox", outboxChanges.toList())
                        outboxChanges.size
                    }
                    _state.update { it.copy(noteConflict = null, pendingChangesCount = remainingCount) }
                    refreshAll(silent = true)
                    Result.success(NoteSaveResult(note = saved, committed = true))
                }
                CoreWriteResult.QueuedInDropbox -> {
                    val nowMs = System.currentTimeMillis()
                    val nextQueuedIds = appendQueuedMutationId(
                        existing = existingDraft?.queuedMutationIds.orEmpty(),
                        lastQueued = existingDraft?.lastQueuedMutationId,
                        mutationId = mutationId,
                    )
                    persistNoteDraft(
                        draftKey,
                        draft.copy(
                            base = trueBase,
                            updatedAt = nowMs,
                            queuedInDropbox = true,
                            lastQueuedMutationId = mutationId,
                            queuedMutationIds = nextQueuedIds,
                        ),
                    )
                    recordDropboxQueuedChange(
                        WorkChange(
                            id = mutationId,
                            deviceId = deviceId,
                            method = method,
                            path = relativePath,
                            body = body,
                            assets = mergedAssets,
                            noteId = baseNote.id,
                            queuedInDropbox = true,
                            queuedAtMs = nowMs,
                        ),
                    )
                    parent.showBanner(L("离线已暂存，电脑唤醒后自动同步", "Saved offline; will sync once desktop wakes"))
                    Result.success(NoteSaveResult(note = trueBase, committed = false))
                }
            }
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
                method = method,
                path = relativePath,
                body = body,
                assets = mergedAssets,
                noteId = baseNote.id,
                queuedAtMs = System.currentTimeMillis(),
            )
            enqueueWorkChange(change)
            parent.showBanner(L("离线已暂存，联网或电脑唤醒后自动同步", "Saved offline; will sync once connected or desktop wakes"))
            Result.success(NoteSaveResult(note = trueBase, committed = false))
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
                    if (!res.fromCache) {
                        synchronized(serverAutomationsByDevice) { serverAutomationsByDevice[deviceId] = res.value }
                        parent.db.saveKV("automations:$deviceId", res.value)
                    }
                    val outboxSnap = outboxMutex.withLock { outboxChanges.toList() }
                    val projected = applyOptimisticAutomationsOverlay(res.value, deviceId, outboxSnap)
                    syncActiveWatchedSessionsToStore(deviceId, projected)
                    _state.update { current ->
                        val next = current.automationsByDevice.toMutableMap()
                        next[deviceId] = projected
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

    fun isDraftNote(deviceId: String, noteId: String): Boolean =
        _state.value.worksByDevice[deviceId]?.draftNoteId == noteId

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
            val changeId = UUID.randomUUID().toString().lowercase()
            runCatching {
                val queued = LeverBridge.requestWriteVoid(
                    "PUT",
                    "/api/nodes/${LeverStore.enc(deviceId)}/tasks/organization",
                    raw,
                    allowDropbox = true,
                    dropboxId = changeId,
                )
                if (queued) {
                    recordDropboxQueuedChange(
                        WorkChange(
                            id = changeId,
                            deviceId = deviceId,
                            method = "PUT",
                            path = "/tasks/organization",
                            body = payload,
                            queuedInDropbox = true,
                            queuedAtMs = System.currentTimeMillis(),
                        ),
                    )
                    banner?.let { parent.showBanner(it) }
                } else {
                    banner?.let { parent.showBanner(it) }
                    refreshAll(silent = true)
                }
            }.onFailure { err ->
                if (err is LeverCoreException.Http && (err.status == 404 || err.status == 405 || err.status == 501)) {
                    banner?.let { parent.showBanner(it) }
                } else if (err is LeverCoreException.Http && err.status in 400..499) {
                    parent.showBanner(err.message ?: L("操作被拒绝", "Action rejected"))
                } else {
                    enqueueWorkChange(
                        WorkChange(
                            id = changeId,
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

    fun setDraftNote(deviceId: String, noteId: String, showBanner: Boolean = true) {
        val clean = noteId.trim()
        _state.update { s ->
            val snap = s.worksByDevice[deviceId] ?: return@update s
            s.copy(worksByDevice = s.worksByDevice + (deviceId to snap.copy(draftNoteId = clean.ifEmpty { null })))
        }
        val payload = if (clean.isEmpty()) buildJsonObject {} else buildJsonObject { put("noteId", clean) }
        queueOrSendChange(
            deviceId,
            "PUT",
            "/tasks/notes/draft",
            payload,
            successBanner = if (!showBanner) null else if (clean.isEmpty()) L("已取消默认草稿笔记", "Cleared default draft note") else L("已设为默认草稿笔记", "Set as default draft note"),
        )
    }

    // MARK: - Composer Input Drafts (Backed by Default Draft Note)

    @Immutable
    data class NoteInputDraftItem(
        val id: String,
        val index: Int,
        val rawSection: String,
        val bodyMarkdown: String,
        val preview: String,
        val searchText: String,
        val sessionId: String? = null,
        val sessionLabel: String? = null,
        val agentId: String? = null,
        val agentLabel: String? = null,
        val timestampLabel: String? = null,
    )

    fun activeDraftNoteId(deviceId: String): String? {
        val snap = _state.value.worksByDevice[deviceId] ?: return null
        val id = snap.draftNoteId?.trim().orEmpty()
        if (id.isEmpty()) return null
        val summary = snap.notes.firstOrNull { it.id == id }
        if (summary != null && (summary.state != "active" || !summary.conflict.isNullOrBlank())) {
            return null
        }
        return id
    }

    suspend fun loadInputDrafts(
        deviceId: String,
        sessionId: String? = null,
        agentId: String? = null,
    ): Pair<String?, List<NoteInputDraftItem>> {
        val noteId = activeDraftNoteId(deviceId) ?: return null to emptyList()
        val note = loadNote(deviceId, noteId) ?: return noteId to emptyList()
        val items = parseInputDraftMarkdown(note.markdown)
        if (items.isEmpty()) return noteId to emptyList()
        val sorted = items.sortedWith(
            compareBy<NoteInputDraftItem>(
                { item ->
                    when {
                        !sessionId.isNullOrBlank() && item.sessionId == sessionId -> 0
                        !agentId.isNullOrBlank() && item.agentId == agentId -> 1
                        else -> 2
                    }
                },
                { it.index },
            ),
        )
        return noteId to sorted
    }

    suspend fun saveInputDraft(
        deviceId: String,
        text: String,
        sessionId: String? = null,
        sessionLabel: String? = null,
        agentId: String? = null,
        agentName: String? = null,
    ): Triple<String, String, String>? {
        val cleaned = text.replace("\r\n", "\n").replace("\r", "\n").trim()
        if (cleaned.isEmpty()) return null
        val escapedBody = cleaned.lines().joinToString("\n") { line ->
            if (line.trim() == "---") "\\---" else line
        }
        val ts = SimpleDateFormat("yyyy-MM-dd HH:mm", Locale.US).format(Date())
        val footer = when {
            !sessionId.isNullOrBlank() -> {
                val safeLabel = (sessionLabel?.trim()?.takeIf { it.isNotEmpty() } ?: L("对话", "Chat"))
                    .replace("[", "(").replace("]", ")")
                "[@$safeLabel](lever-session:${sessionId.trim()}) · $ts"
            }
            !agentId.isNullOrBlank() && !agentName.isNullOrBlank() -> {
                val safeName = agentName.trim().replace("[", "(").replace("]", ")")
                "[@$safeName](lever-agent:${agentId.trim()}) · $ts"
            }
            else -> ts
        }
        val section = "$escapedBody\n\n$footer"
        val existingId = activeDraftNoteId(deviceId)
        if (existingId != null) {
            val base = loadNote(deviceId, existingId)
                ?: TaskNote(
                    id = existingId,
                    title = _state.value.worksByDevice[deviceId]?.notes?.firstOrNull { it.id == existingId }?.title ?: L("输入草稿", "Drafts"),
                    state = "active",
                    markdown = "",
                )
            val currentMd = base.markdown.trim()
            val nextMd = if (currentMd.isEmpty()) section else "$section\n\n---\n\n$currentMd"
            val saved = saveNote(deviceId, base, base.title, base.project, nextMd)
            return if (saved.isSuccess) Triple(existingId, base.title.ifBlank { L("输入草稿", "Drafts") }, section) else null
        }
        val defaultTitle = L("输入草稿", "Drafts")
        val created = createNote(deviceId, defaultTitle, project = null, markdown = section).getOrNull() ?: return null
        setDraftNote(deviceId, created.id, showBanner = false)
        return Triple(created.id, created.title.ifBlank { defaultTitle }, section)
    }

    suspend fun removeInputDraft(deviceId: String, noteId: String, rawSection: String): Boolean {
        if (noteId.isBlank()) return false
        val base = loadNote(deviceId, noteId) ?: return false
        val sections = splitTopLevelMarkdownSections(base.markdown)
        val targetNorm = normalizeDraftSection(rawSection)
        val idx = sections.indexOfFirst { normalizeDraftSection(it) == targetNorm }
        if (idx < 0) return false
        val next = sections.toMutableList().apply { removeAt(idx) }
        val nextMd = next.joinToString("\n\n---\n\n")
        return saveNote(deviceId, base, base.title, base.project, nextMd).isSuccess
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
                val queued = LeverBridge.requestWriteVoid(
                    method,
                    "/api/nodes/${LeverStore.enc(deviceId)}$path",
                    raw,
                    allowDropbox = true,
                    dropboxId = change.id,
                )
                if (queued) {
                    recordDropboxQueuedChange(change.copy(queuedInDropbox = true, queuedAtMs = System.currentTimeMillis()))
                    parent.showBanner(L("离线已暂存，电脑唤醒后自动同步", "Saved offline; will sync once desktop wakes"))
                } else {
                    successBanner?.let { parent.showBanner(it) }
                    refreshAll(silent = true)
                }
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

    private fun appendQueuedMutationId(
        existing: List<String>,
        lastQueued: String?,
        mutationId: String,
    ): List<String> {
        val out = mutableListOf<String>()
        fun addUnique(raw: String?) {
            val clean = raw?.trim().orEmpty()
            if (clean.isEmpty()) return
            out.removeAll { it == clean }
            out.add(clean)
        }
        existing.forEach { addUnique(it) }
        addUnique(lastQueued)
        addUnique(mutationId)
        return if (out.size > MAX_QUEUED_MUTATION_IDS) out.takeLast(MAX_QUEUED_MUTATION_IDS) else out
    }

    private fun effectivePrevMutationIds(
        draft: NoteDraft?,
        excluding: String,
    ): Pair<String?, List<String>> {
        if (draft == null) return null to emptyList()
        val excluded = excluding.trim()
        val out = mutableListOf<String>()
        fun addUnique(raw: String?) {
            val clean = raw?.trim().orEmpty()
            if (clean.isEmpty() || clean == excluded) return
            out.removeAll { it == clean }
            out.add(clean)
        }
        draft.queuedMutationIds.forEach { addUnique(it) }
        addUnique(draft.lastQueuedMutationId)
        val bounded = if (out.size > MAX_QUEUED_MUTATION_IDS) out.takeLast(MAX_QUEUED_MUTATION_IDS) else out
        return bounded.lastOrNull() to bounded
    }

    private suspend fun recordDropboxQueuedChange(change: WorkChange) {
        val count = outboxMutex.withLock {
            if (change.noteId != null) {
                outboxChanges.removeAll { it.deviceId == change.deviceId && it.noteId == change.noteId }
            } else if (change.method == "PUT" && (change.path == "/tasks/organization" || change.path == "/tasks/notes/bookmark" || change.path == "/tasks/notes/draft" || change.path.startsWith("/tasks/views/"))) {
                outboxChanges.removeAll { it.deviceId == change.deviceId && it.method == change.method && it.path == change.path }
            }
            outboxChanges.add(change)
            parent.db.saveKV("works-outbox", outboxChanges.toList())
            outboxChanges.size
        }
        _state.update { it.copy(pendingChangesCount = count) }
    }

    private suspend fun enqueueWorkChange(change: WorkChange) {
        val stamped = if (change.queuedAtMs > 0L) change else change.copy(queuedAtMs = System.currentTimeMillis())
        val count = outboxMutex.withLock {
            if (stamped.noteId != null) {
                outboxChanges.removeAll { it.deviceId == stamped.deviceId && it.noteId == stamped.noteId }
            } else if (stamped.method == "PUT" && (stamped.path == "/tasks/organization" || stamped.path == "/tasks/notes/bookmark" || stamped.path == "/tasks/notes/draft" || stamped.path.startsWith("/tasks/views/"))) {
                outboxChanges.removeAll { it.deviceId == stamped.deviceId && it.method == stamped.method && it.path == stamped.path }
            }
            outboxChanges.add(stamped)
            parent.db.saveKV("works-outbox", outboxChanges.toList())
            outboxChanges.size
        }
        _state.update { it.copy(pendingChangesCount = count) }
        drainWorkChanges()
    }

    private suspend fun drainWorkChanges() {
        val shouldStart = outboxMutex.withLock {
            if (isDrainingOutbox) {
                redrainRequested = true
                false
            } else {
                isDrainingOutbox = true
                redrainRequested = false
                true
            }
        }
        if (!shouldStart) return

        try {
            while (true) {
                val snapshot = outboxMutex.withLock { outboxChanges.toList() }
                if (snapshot.isEmpty()) {
                    val loopAgain = outboxMutex.withLock {
                        if (redrainRequested) {
                            redrainRequested = false
                            true
                        } else {
                            isDrainingOutbox = false
                            false
                        }
                    }
                    if (!loopAgain) break
                    continue
                }

                for (change in snapshot) {
                    if (change.queuedInDropbox) continue
                    val live = outboxMutex.withLock {
                        outboxChanges.firstOrNull { it.id == change.id }
                    } ?: continue
                    if (live.queuedInDropbox) continue

                    val device = parent.deviceById(live.deviceId)
                    val rawBody = live.body?.let { LeverJson.encodeToString(JsonElement.serializer(), it) }.orEmpty()
                    if (device?.online == true || live.assets.isEmpty()) {
                        if (live.noteId != null && (live.method == "PUT" || live.method == "POST")) {
                            val noteResult = runCatching {
                                for (h in live.assets) uploadCachedNoteAsset(live.deviceId, h)
                                LeverBridge.requestWrite<TaskNote>(
                                    live.method,
                                    "/api/nodes/${LeverStore.enc(live.deviceId)}${live.path}",
                                    rawBody,
                                    allowDropbox = live.assets.isEmpty(),
                                    dropboxId = live.id,
                                )
                            }
                            if (noteResult.isSuccess) {
                                when (val writeRes = noteResult.getOrThrow()) {
                                    CoreWriteResult.QueuedInDropbox -> {
                                        val nowMs = System.currentTimeMillis()
                                        val count = outboxMutex.withLock {
                                            val idx = outboxChanges.indexOfFirst { it.id == live.id }
                                            if (idx >= 0) {
                                                outboxChanges[idx] = outboxChanges[idx].copy(
                                                    queuedInDropbox = true,
                                                    queuedAtMs = nowMs,
                                                )
                                                parent.db.saveKV("works-outbox", outboxChanges.toList())
                                            }
                                            outboxChanges.size
                                        }
                                        _state.update { it.copy(pendingChangesCount = count) }
                                        val draftKey = "${live.deviceId}|${live.noteId}"
                                        _state.value.noteDrafts[draftKey]?.let { existing ->
                                            if (existing.updatedAt <= live.queuedAtMs || live.queuedAtMs == 0L) {
                                                persistNoteDraft(
                                                    draftKey,
                                                    existing.copy(
                                                        updatedAt = nowMs,
                                                        queuedInDropbox = true,
                                                        lastQueuedMutationId = live.id,
                                                        queuedMutationIds = appendQueuedMutationId(
                                                            existing = existing.queuedMutationIds,
                                                            lastQueued = existing.lastQueuedMutationId,
                                                            mutationId = live.id,
                                                        ),
                                                    ),
                                                )
                                            }
                                        }
                                    }
                                    is CoreWriteResult.Committed -> {
                                        val saved = writeRes.value
                                        recordLocalSavedVersion(live.deviceId, saved.id, saved.version)
                                        parent.db.saveNoteDoc(live.deviceId, saved, saved.plainText)
                                        updateSummaryFromNote(live.deviceId, saved)
                                        val count = outboxMutex.withLock {
                                            outboxChanges.removeAll { it.id == live.id }
                                            parent.db.saveKV("works-outbox", outboxChanges.toList())
                                            outboxChanges.size
                                        }
                                        _state.update { it.copy(pendingChangesCount = count) }
                                        val draftKey = "${live.deviceId}|${live.noteId}"
                                        val currentDraft = _state.value.noteDrafts[draftKey]
                                        // Never delete newer edits typed while this outbox change was draining.
                                        if (currentDraft != null &&
                                            (currentDraft.updatedAt <= live.queuedAtMs || noteMatchesDraft(saved, currentDraft))
                                        ) {
                                            removeNoteDraft(draftKey)
                                        }
                                    }
                                }
                                continue
                            }
                            val err = noteResult.exceptionOrNull()
                            if (err is LeverCoreException.Http && err.status == 409) {
                                // Surface 409 Conflict to the user instead of silently deleting the offline edit!
                                val count = outboxMutex.withLock {
                                    outboxChanges.removeAll { it.id == live.id }
                                    parent.db.saveKV("works-outbox", outboxChanges.toList())
                                    outboxChanges.size
                                }
                                val draftKey = "${live.deviceId}|${live.noteId}"
                                val existingDraft = _state.value.noteDrafts[draftKey]
                                if (existingDraft != null) {
                                    persistNoteDraft(draftKey, existingDraft.copy(conflict = true, queuedInDropbox = false))
                                }
                                val latest = runCatching {
                                    LeverBridge.request<TaskNote>(
                                        "GET",
                                        "/api/nodes/${LeverStore.enc(live.deviceId)}/tasks/notes/${LeverStore.enc(live.noteId)}",
                                    )
                                }.getOrNull()
                                if (latest != null) {
                                    parent.db.saveNoteDoc(live.deviceId, latest, latest.plainText)
                                    val localTitle = existingDraft?.title
                                        ?: live.body?.jsonObject?.get("title")?.jsonPrimitive?.contentOrNull
                                        ?: latest.title
                                    val localProject = existingDraft?.project
                                        ?: live.body?.jsonObject?.get("project")?.jsonPrimitive?.contentOrNull
                                    val localMarkdown = existingDraft?.markdown
                                        ?: live.body?.jsonObject?.get("markdown")?.jsonPrimitive?.contentOrNull
                                        ?: latest.markdown
                                    _state.update {
                                        it.copy(
                                            pendingChangesCount = count,
                                            noteConflict = NoteConflictState(
                                                deviceId = live.deviceId,
                                                noteId = live.noteId,
                                                localTitle = localTitle,
                                                localProject = localProject,
                                                localMarkdown = localMarkdown,
                                                serverNote = latest,
                                            ),
                                        )
                                    }
                                } else {
                                    _state.update { it.copy(pendingChangesCount = count) }
                                }
                                parent.showBanner(L("笔记存在并发编辑冲突，请打开笔记处理", "Note edit conflict detected — open the note to resolve"))
                                continue
                            }
                            if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                                val count = outboxMutex.withLock {
                                    outboxChanges.removeAll { it.id == live.id }
                                    parent.db.saveKV("works-outbox", outboxChanges.toList())
                                    outboxChanges.size
                                }
                                _state.update { it.copy(pendingChangesCount = count) }
                                parent.showBanner(err.message ?: L("离线变更已被拒绝（HTTP ${err.status}）", "Offline change rejected (HTTP ${err.status})"))
                                continue
                            }
                            continue
                        }

                        val result = runCatching {
                            for (h in live.assets) uploadCachedNoteAsset(live.deviceId, h)
                            LeverBridge.requestWriteVoid(
                                live.method,
                                "/api/nodes/${LeverStore.enc(live.deviceId)}${live.path}",
                                rawBody,
                                allowDropbox = live.assets.isEmpty(),
                                dropboxId = live.id,
                            )
                        }
                        if (result.isSuccess) {
                            val queued = result.getOrDefault(false)
                            if (queued) {
                                val nowMs = System.currentTimeMillis()
                                val count = outboxMutex.withLock {
                                    val idx = outboxChanges.indexOfFirst { it.id == live.id }
                                    if (idx >= 0) {
                                        outboxChanges[idx] = outboxChanges[idx].copy(
                                            queuedInDropbox = true,
                                            queuedAtMs = nowMs,
                                        )
                                        parent.db.saveKV("works-outbox", outboxChanges.toList())
                                    }
                                    outboxChanges.size
                                }
                                _state.update { it.copy(pendingChangesCount = count) }
                            } else {
                                val count = outboxMutex.withLock {
                                    outboxChanges.removeAll { it.id == live.id }
                                    parent.db.saveKV("works-outbox", outboxChanges.toList())
                                    outboxChanges.size
                                }
                                _state.update { it.copy(pendingChangesCount = count) }
                            }
                            continue
                        }
                        val err = result.exceptionOrNull()
                        if (err is LeverCoreException.Http && WorksIssueApi.isPermanentClientError(err.status)) {
                            val count = outboxMutex.withLock {
                                outboxChanges.removeAll { it.id == live.id }
                                parent.db.saveKV("works-outbox", outboxChanges.toList())
                                outboxChanges.size
                            }
                            _state.update { it.copy(pendingChangesCount = count) }
                            parent.showBanner(err.message ?: L("离线变更已被拒绝（HTTP ${err.status}）", "Offline change rejected (HTTP ${err.status})"))
                            continue
                        }
                    }
                }

                val loopAgain = outboxMutex.withLock {
                    if (redrainRequested) {
                        redrainRequested = false
                        true
                    } else {
                        isDrainingOutbox = false
                        false
                    }
                }
                if (!loopAgain) break
            }
        } catch (t: Throwable) {
            withContext(NonCancellable) {
                outboxMutex.withLock {
                    isDrainingOutbox = false
                    redrainRequested = false
                }
            }
            throw t
        }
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
        val settingsByDevice = _state.value.worksByDevice.mapValues { it.value.reminderSettings }
        DeadlineReminderScheduler.syncReminders(
            context = parent.appContext,
            enabled = parent.state.value.deadlineRemindersEnabled,
            tasks = _state.value.unifiedTasks,
            settingsByDevice = settingsByDevice,
        )
    }

    companion object {
        private val NOTE_ASSET_HASH_REGEX = Regex("^[a-f0-9]{64}$")
        private const val MAX_QUEUED_MUTATION_IDS = 16
        internal const val DROPBOX_PRUNE_GRACE_MS = 30_000L

        private fun decodePathSegment(raw: String): String =
            runCatching { URLDecoder.decode(raw, "UTF-8") }.getOrDefault(raw)

        internal fun shouldPruneDropboxQueuedChange(
            change: WorkChange,
            snapshot: WorksSnapshot,
            refreshStartedMs: Long,
            hostOnlineSinceMs: Long?,
            noteDrafts: Map<String, NoteDraft> = emptyMap(),
        ): Boolean {
            if (!change.queuedInDropbox) return false
            // Offline-created notes MUST stay protected until the live Host snapshot actually contains the note,
            // preventing optimistic vanish or premature conversion of POST into 404 PUT while drainDropbox runs.
            if (change.method == "POST" && change.path == "/tasks/notes") {
                val noteId = change.noteId ?: change.body?.jsonObject?.get("id")?.jsonPrimitive?.contentOrNull
                if (!noteId.isNullOrBlank()) {
                    return snapshot.notes.any { it.id == noteId }
                }
            }
            if (snapshotReflectsDropboxChange(change, snapshot, noteDrafts)) {
                return true
            }
            // Wait for the host to actually have been ONLINE for the grace window after queuing
            // (not just elapsed sleep time while the laptop was offline).
            val onlineSince = hostOnlineSinceMs ?: return false
            val effectiveStart = maxOf(change.queuedAtMs, onlineSince)
            return refreshStartedMs - effectiveStart >= DROPBOX_PRUNE_GRACE_MS
        }

        internal fun snapshotReflectsDropboxChange(
            change: WorkChange,
            snapshot: WorksSnapshot,
            noteDrafts: Map<String, NoteDraft> = emptyMap(),
        ): Boolean {
            if (change.method == "POST" && change.path == "/tasks/issues") {
                val id = change.body?.jsonObject?.get("id")?.jsonPrimitive?.contentOrNull
                if (!id.isNullOrBlank()) {
                    return snapshot.issues.any { it.id == id }
                }
            }
            if (change.method == "DELETE" && change.path.startsWith("/tasks/issues/")) {
                val issueId = decodePathSegment(change.path.removePrefix("/tasks/issues/"))
                if (issueId.isNotBlank() && !issueId.contains('/')) {
                    return snapshot.issues.none { it.id == issueId }
                }
            }
            if (change.method == "PATCH" && change.path.startsWith("/tasks/notes/")) {
                val noteId = decodePathSegment(change.path.removePrefix("/tasks/notes/"))
                val targetState = change.body?.jsonObject?.get("state")?.jsonPrimitive?.contentOrNull
                if (noteId.isNotBlank() && !noteId.contains('/') && !targetState.isNullOrBlank()) {
                    return snapshot.notes.firstOrNull { it.id == noteId }?.state == targetState
                }
            }
            if (change.method == "PUT" && change.path.startsWith("/tasks/notes/") && !change.noteId.isNullOrBlank()) {
                val noteId = change.noteId
                val draft = noteDrafts["${change.deviceId}|$noteId"] ?: return true
                val summaryVer = snapshot.notes.firstOrNull { it.id == noteId }?.version.orEmpty()
                return summaryVer.isNotEmpty() && summaryVer != draft.base.version
            }
            if (change.method == "PUT" && change.path == "/tasks/notes/bookmark") {
                val target = change.body?.jsonObject?.get("noteId")?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
                return (snapshot.bookmarkNoteId ?: "") == target
            }
            if (change.method == "PUT" && change.path == "/tasks/notes/draft") {
                val target = change.body?.jsonObject?.get("noteId")?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
                return (snapshot.draftNoteId ?: "") == target
            }
            if (change.method == "PUT" && change.path == "/tasks/organization" && change.body != null) {
                val submitted = runCatching {
                    LeverJson.decodeFromJsonElement(WorksOrganizationSettings.serializer(), change.body)
                }.getOrNull()
                if (submitted != null) {
                    return snapshot.organization == submitted
                }
            }
            if (change.method == "PUT" && change.path.startsWith("/tasks/views/")) {
                val viewId = decodePathSegment(change.path.removePrefix("/tasks/views/"))
                val submittedRev = change.body?.jsonObject?.get("revision")?.jsonPrimitive?.longOrNull
                if (viewId.isNotBlank() && !viewId.contains('/') && submittedRev != null) {
                    val liveView = snapshot.views.firstOrNull { it.id == viewId }
                    return liveView != null && liveView.revision > submittedRev
                }
            }
            return false
        }

        private fun applyIssuePatchToIssue(iss: Issue, patch: JsonObject): Issue {
            var next = iss
            patch["title"]?.jsonPrimitive?.contentOrNull?.let { next = next.copy(title = it) }
            patch["body"]?.jsonPrimitive?.contentOrNull?.let { next = next.copy(body = it) }
            patch["localNote"]?.jsonPrimitive?.contentOrNull?.let { next = next.copy(localNote = it) }
            patch["project"]?.jsonPrimitive?.contentOrNull?.let { next = next.copy(project = it.trim().ifEmpty { null }) }
            patch["priority"]?.jsonPrimitive?.contentOrNull?.let {
                next = next.copy(priority = WorksIssueApi.normalizePriority(it).ifEmpty { null })
            }
            patch["assigneeAgentId"]?.jsonPrimitive?.contentOrNull?.let {
                next = next.copy(assigneeAgentId = it.trim().ifEmpty { null })
            }
            patch["done"]?.jsonPrimitive?.booleanOrNull?.let { done ->
                next = next.copy(
                    done = done,
                    status = if (done) "done" else "todo",
                    snoozedUntil = if (done) 0L else next.snoozedUntil,
                    boardStatus = if (done) "done" else null,
                )
            }
            patch["archived"]?.jsonPrimitive?.booleanOrNull?.let { archived ->
                next = next.copy(archived = archived, snoozedUntil = 0L, boardStatus = null)
            }
            patch["snoozedUntil"]?.jsonPrimitive?.longOrNull?.let { snoozed ->
                next = next.copy(snoozedUntil = snoozed.coerceAtLeast(0L))
            }
            if (patch["clearDeadline"]?.jsonPrimitive?.booleanOrNull == true) {
                next = next.copy(
                    dueAt = if (next.sourceKind != "external" || next.localDueOverride == true) null else next.dueAt,
                    dueDate = if (next.sourceKind != "external" || next.localDueOverride == true) null else next.dueDate,
                    localDueOverride = false,
                    remindOffsets = null,
                )
            } else {
                (patch["deadline"] as? JsonObject)?.let { dl ->
                    dl["dueAt"]?.jsonPrimitive?.longOrNull?.let { dueAt ->
                        next = next.copy(dueAt = dueAt, localDueOverride = true)
                    }
                    dl["dueDate"]?.jsonPrimitive?.contentOrNull?.let { dueDate ->
                        next = next.copy(dueDate = dueDate.ifEmpty { null })
                    }
                }
            }
            patch["resolution"]?.jsonPrimitive?.contentOrNull?.let {
                next = next.copy(resolution = it.ifEmpty { null })
            }
            patch["decisionReason"]?.jsonPrimitive?.contentOrNull?.let {
                next = next.copy(decisionReason = it.ifEmpty { null })
            }
            patch["duplicateOfIssueId"]?.jsonPrimitive?.contentOrNull?.let {
                next = next.copy(duplicateOfIssueId = it.ifEmpty { null })
            }
            when (patch["action"]?.jsonPrimitive?.contentOrNull) {
                "accept" -> next = next.copy(
                    status = if (next.status == "triage") "todo" else next.status,
                    snoozedUntil = 0L,
                    boardStatus = null,
                )
                "unaccept" -> next = next.copy(status = "triage", snoozedUntil = 0L, boardStatus = null)
                "return_to_todo" -> next = next.copy(
                    status = "todo",
                    archived = false,
                    returnedTodo = true,
                    execution = null,
                    snoozedUntil = 0L,
                    boardStatus = null,
                )
                "cancel" -> next = next.copy(
                    archived = true,
                    done = false,
                    resolution = "cancelled",
                    duplicateOfIssueId = null,
                    snoozedUntil = 0L,
                    boardStatus = "archived",
                )
                "duplicate" -> next = next.copy(
                    archived = true,
                    done = false,
                    resolution = "duplicate",
                    snoozedUntil = 0L,
                    boardStatus = "archived",
                )
                "reopen" -> next = next.copy(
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
            return next
        }

        internal fun applyOptimisticWorksOverlay(
            raw: WorksSnapshot,
            deviceId: String,
            outboxChanges: List<WorkChange>,
            noteDrafts: Map<String, NoteDraft> = emptyMap(),
            localOrgFallback: WorksOrganizationSettings? = null,
        ): WorksSnapshot {
            val deviceChanges = outboxChanges.filter { it.deviceId == deviceId }
            var issues = raw.issues.toMutableList()
            var notes = raw.notes.toMutableList()
            var views = raw.views.toMutableList()
            var bookmarkNoteId = raw.bookmarkNoteId
            var draftNoteId = raw.draftNoteId
            var organization = raw.organization

            // 1. Offline-created note summaries
            for (ch in deviceChanges) {
                if (ch.method == "POST" && ch.path == "/tasks/notes") {
                    val noteId = ch.noteId ?: ch.body?.jsonObject?.get("id")?.jsonPrimitive?.contentOrNull ?: continue
                    if (notes.none { it.id == noteId }) {
                        val draft = noteDrafts["$deviceId|$noteId"]
                        val title = draft?.title?.trim()?.ifEmpty { null }
                            ?: ch.body?.jsonObject?.get("title")?.jsonPrimitive?.contentOrNull
                            ?: L("未命名笔记", "Untitled Note")
                        val project = draft?.project?.trim()?.ifEmpty { null }
                            ?: ch.body?.jsonObject?.get("project")?.jsonPrimitive?.contentOrNull
                        val updatedAt = draft?.updatedAt ?: ch.queuedAtMs.takeIf { it > 0L } ?: System.currentTimeMillis()
                        notes.add(
                            0,
                            TaskNoteSummary(
                                id = noteId,
                                title = title,
                                project = project,
                                updatedAt = updatedAt,
                                state = "active",
                            ),
                        )
                    }
                }
            }

            // 2. Apply remaining device mutations in FIFO order
            for (ch in deviceChanges) {
                val bodyObj = ch.body as? JsonObject
                when {
                    ch.method == "PATCH" && ch.path.startsWith("/tasks/notes/") -> {
                        val noteId = decodePathSegment(ch.path.removePrefix("/tasks/notes/"))
                        val nextState = bodyObj?.get("state")?.jsonPrimitive?.contentOrNull
                        if (!noteId.contains('/') && !nextState.isNullOrBlank()) {
                            val idx = notes.indexOfFirst { it.id == noteId }
                            if (idx >= 0) notes[idx] = notes[idx].copy(state = nextState)
                        }
                    }
                    ch.method == "POST" && ch.path == "/tasks/issues" && bodyObj != null -> {
                        val id = bodyObj["id"]?.jsonPrimitive?.contentOrNull?.takeIf { it.isNotBlank() } ?: continue
                        if (issues.none { it.id == id }) {
                            val nowIso = LeverDate.isoNow()
                            val sourceKind = bodyObj["sourceKind"]?.jsonPrimitive?.contentOrNull ?: "manual"
                            issues.add(
                                0,
                                Issue(
                                    id = id,
                                    sourceKind = sourceKind,
                                    source = if (sourceKind == "note") "written" else "workItem",
                                    noteId = bodyObj["noteId"]?.jsonPrimitive?.contentOrNull,
                                    noteTaskId = bodyObj["noteTaskId"]?.jsonPrimitive?.contentOrNull,
                                    title = bodyObj["title"]?.jsonPrimitive?.contentOrNull.orEmpty(),
                                    body = bodyObj["body"]?.jsonPrimitive?.contentOrNull,
                                    localNote = bodyObj["localNote"]?.jsonPrimitive?.contentOrNull,
                                    project = bodyObj["project"]?.jsonPrimitive?.contentOrNull?.trim()?.ifEmpty { null },
                                    status = "todo",
                                    boardStatus = "todo",
                                    priority = bodyObj["priority"]?.jsonPrimitive?.contentOrNull?.let {
                                        WorksIssueApi.normalizePriority(it).ifEmpty { null }
                                    },
                                    assigneeAgentId = bodyObj["assigneeAgentId"]?.jsonPrimitive?.contentOrNull?.trim()?.ifEmpty { null },
                                    done = false,
                                    createdAt = nowIso,
                                    updatedAt = nowIso,
                                ),
                            )
                        }
                    }
                    ch.method == "PATCH" && ch.path.startsWith("/tasks/issues/") && bodyObj != null -> {
                        val issueId = decodePathSegment(ch.path.removePrefix("/tasks/issues/"))
                        if (issueId.isNotBlank() && !issueId.contains('/')) {
                            val idx = issues.indexOfFirst { it.id == issueId }
                            if (idx >= 0) {
                                issues[idx] = applyIssuePatchToIssue(issues[idx], bodyObj)
                            }
                        }
                    }
                    ch.method == "DELETE" && ch.path.startsWith("/tasks/issues/") -> {
                        val issueId = decodePathSegment(ch.path.removePrefix("/tasks/issues/"))
                        if (issueId.isNotBlank() && !issueId.contains('/')) {
                            issues.removeAll { it.id == issueId }
                        }
                    }
                    ch.method == "PATCH" && ch.path.startsWith("/tasks/automation-runs/") && bodyObj != null -> {
                        val runId = decodePathSegment(ch.path.removePrefix("/tasks/automation-runs/"))
                        if (runId.isNotBlank() && !runId.contains('/')) {
                            val done = bodyObj["done"]?.jsonPrimitive?.booleanOrNull
                            if (done != null) {
                                for (i in issues.indices) {
                                    if (issues[i].id == runId) {
                                        issues[i] = issues[i].copy(
                                            done = done,
                                            execution = issues[i].execution?.copy(done = done),
                                            boardStatus = if (done) "done" else null,
                                        )
                                    }
                                }
                            }
                        }
                    }
                    ch.method == "PUT" && ch.path == "/tasks/notes/bookmark" && bodyObj != null -> {
                        val noteId = bodyObj["noteId"]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
                        bookmarkNoteId = noteId.ifEmpty { null }
                    }
                    ch.method == "PUT" && ch.path == "/tasks/notes/draft" && bodyObj != null -> {
                        val noteId = bodyObj["noteId"]?.jsonPrimitive?.contentOrNull?.trim().orEmpty()
                        draftNoteId = noteId.ifEmpty { null }
                    }
                    ch.method == "PUT" && ch.path.startsWith("/tasks/views/") && bodyObj != null -> {
                        val parsedView = runCatching {
                            LeverJson.decodeFromJsonElement<TaskView>(bodyObj)
                        }.getOrNull()
                        if (parsedView != null && parsedView.id.isNotBlank()) {
                            val idx = views.indexOfFirst { it.id == parsedView.id }
                            if (idx >= 0) views[idx] = parsedView else views.add(parsedView)
                        }
                    }
                    ch.method == "PUT" && ch.path == "/tasks/organization" && bodyObj != null -> {
                        runCatching {
                            LeverJson.decodeFromJsonElement<WorksOrganizationSettings>(bodyObj)
                        }.getOrNull()?.let { organization = it }
                    }
                }
            }

            if (organization.isEmpty && localOrgFallback != null && !localOrgFallback.isEmpty) {
                organization = localOrgFallback
            }

            // 3. Overlay active local note drafts (title, project, recency)
            for (i in notes.indices) {
                val draft = noteDrafts["$deviceId|${notes[i].id}"] ?: continue
                val title = draft.title.trim().ifEmpty { L("未命名笔记", "Untitled Note") }
                val project = draft.project?.trim()?.ifEmpty { null }
                notes[i] = notes[i].copy(
                    title = title,
                    project = project,
                    updatedAt = maxOf(draft.updatedAt, notes[i].updatedAt ?: 0L),
                )
            }

            return raw.copy(
                issues = issues,
                notes = notes,
                views = views,
                bookmarkNoteId = bookmarkNoteId,
                draftNoteId = draftNoteId,
                organization = organization,
            )
        }

        private val draftSessionFooterRe = Regex("""^\[@?([^\]]*)]\(lever-session:([^)\s?]+)[^)]*\)\s*·\s*(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)$""")
        private val draftAgentFooterRe = Regex("""^\[@?([^\]]*)]\(lever-agent:([^)\s]+)\)\s*·\s*(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)$""")
        private val draftTimeOnlyFooterRe = Regex("""^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2})$""")

        internal fun normalizeDraftSection(raw: String): String =
            raw.replace("\r\n", "\n").replace("\r", "\n").trim()

        internal fun splitTopLevelMarkdownSections(markdown: String): List<String> {
            val lines = markdown.replace("\r\n", "\n").replace("\r", "\n").split("\n")
            val sections = mutableListOf<String>()
            val current = mutableListOf<String>()
            var inFence = false
            var fenceMarker = '`'
            var fenceLen = 0
            for (line in lines) {
                val trimmed = line.trim()
                if (!inFence) {
                    if (trimmed.startsWith("```") || trimmed.startsWith("~~~")) {
                        val ch = trimmed.first()
                        val count = trimmed.takeWhile { it == ch }.length
                        if (count >= 3) {
                            inFence = true
                            fenceMarker = ch
                            fenceLen = count
                        }
                    } else if (trimmed == "---" || trimmed == "***" || trimmed == "___") {
                        val joined = current.joinToString("\n").trim()
                        if (joined.isNotEmpty()) sections.add(joined)
                        current.clear()
                        continue
                    }
                } else {
                    if (trimmed.length >= fenceLen && trimmed.all { it == fenceMarker }) {
                        inFence = false
                    }
                }
                current.add(line)
            }
            val trailing = current.joinToString("\n").trim()
            if (trailing.isNotEmpty()) sections.add(trailing)
            return sections
        }

        internal fun parseInputDraftMarkdown(markdown: String): List<NoteInputDraftItem> {
            val sections = splitTopLevelMarkdownSections(markdown)
            val out = mutableListOf<NoteInputDraftItem>()
            sections.forEachIndexed { idx, section ->
                val lines = section.split("\n").toMutableList()
                while (lines.isNotEmpty() && lines.last().isBlank()) lines.removeAt(lines.lastIndex)
                if (lines.isEmpty()) return@forEachIndexed

                var sessionId: String? = null
                var sessionLabel: String? = null
                var agentId: String? = null
                var agentLabel: String? = null
                var timestampLabel: String? = null

                if (lines.size > 1) {
                    val last = lines.last().trim()
                    val sm = draftSessionFooterRe.matchEntire(last)
                    val am = if (sm == null) draftAgentFooterRe.matchEntire(last) else null
                    val tm = if (sm == null && am == null) draftTimeOnlyFooterRe.matchEntire(last) else null
                    when {
                        sm != null -> {
                            sessionLabel = sm.groupValues[1].trim()
                            sessionId = sm.groupValues[2].trim()
                            timestampLabel = sm.groupValues[3]
                            lines.removeAt(lines.lastIndex)
                        }
                        am != null -> {
                            agentLabel = am.groupValues[1].trim()
                            agentId = am.groupValues[2].trim()
                            timestampLabel = am.groupValues[3]
                            lines.removeAt(lines.lastIndex)
                        }
                        tm != null -> {
                            timestampLabel = tm.groupValues[1]
                            lines.removeAt(lines.lastIndex)
                        }
                    }
                }
                while (lines.isNotEmpty() && lines.last().isBlank()) lines.removeAt(lines.lastIndex)
                val body = lines.joinToString("\n") { if (it.trim() == "\\---") "---" else it }.trim()
                if (body.isEmpty()) return@forEachIndexed
                val firstLine = body.lines().map { it.trim() }.firstOrNull { it.isNotEmpty() } ?: body
                val preview = if (firstLine.length <= 120) firstLine else firstLine.take(119) + "…"
                val searchText = listOfNotNull(body, sessionLabel, agentLabel, timestampLabel).joinToString("\n")
                out.add(
                    NoteInputDraftItem(
                        id = "draft:$idx:${section.hashCode()}",
                        index = idx,
                        rawSection = section,
                        bodyMarkdown = body,
                        preview = preview,
                        searchText = searchText,
                        sessionId = sessionId,
                        sessionLabel = sessionLabel,
                        agentId = agentId,
                        agentLabel = agentLabel,
                        timestampLabel = timestampLabel,
                    ),
                )
            }
            return out
        }

        internal fun applyOptimisticAutomationsOverlay(
            raw: AutomationSnapshot,
            deviceId: String,
            outboxChanges: List<WorkChange>,
        ): AutomationSnapshot {
            val deviceChanges = outboxChanges.filter { it.deviceId == deviceId }
            data class RunOverride(var done: Boolean? = null, var snoozedUntil: Long? = null)
            val overrides = mutableMapOf<String, RunOverride>()
            for (ch in deviceChanges) {
                val bodyObj = ch.body as? JsonObject ?: continue
                if (ch.method == "PATCH" && ch.path.startsWith("/tasks/automation-runs/")) {
                    val runId = decodePathSegment(ch.path.removePrefix("/tasks/automation-runs/"))
                    if (runId.isBlank() || runId.contains('/')) continue
                    val entry = overrides.getOrPut(runId) { RunOverride() }
                    bodyObj["done"]?.jsonPrimitive?.booleanOrNull?.let { d ->
                        entry.done = d
                        if (d) entry.snoozedUntil = 0L
                    }
                    bodyObj["snoozedUntil"]?.jsonPrimitive?.longOrNull?.let { s ->
                        entry.snoozedUntil = s.coerceAtLeast(0L)
                    }
                } else if (ch.method == "POST" && ch.path == "/tasks/automation-runs/batch") {
                    val ids = runCatching { bodyObj["ids"]?.jsonArray?.mapNotNull { it.jsonPrimitive.contentOrNull } }.getOrNull().orEmpty()
                    val done = bodyObj["done"]?.jsonPrimitive?.booleanOrNull
                    val snoozed = bodyObj["snoozedUntil"]?.jsonPrimitive?.longOrNull
                    for (runId in ids) {
                        if (runId.isBlank()) continue
                        val entry = overrides.getOrPut(runId) { RunOverride() }
                        if (snoozed != null) {
                            entry.snoozedUntil = snoozed.coerceAtLeast(0L)
                        } else if (done != null) {
                            entry.done = done
                            if (done) entry.snoozedUntil = 0L
                        }
                    }
                }
            }
            if (overrides.isEmpty()) return raw

            val execRunDoneByRunId = mutableMapOf<String, Boolean>()
            val nextRuns = raw.runs.map { run ->
                val ov = overrides[run.id] ?: return@map run
                var updated = run
                ov.done?.let { d ->
                    updated = updated.copy(done = d, execution = updated.execution?.copy(done = d))
                    updated.execution?.runId?.takeIf { it.isNotBlank() }?.let { execRunDoneByRunId[it] = d }
                }
                ov.snoozedUntil?.let { s ->
                    updated = updated.copy(snoozedUntil = s.takeIf { it > 0L })
                }
                updated
            }
            val nextAutomations = if (execRunDoneByRunId.isEmpty()) {
                raw.automations
            } else {
                raw.automations.map { plan ->
                    val recent = plan.recentRuns ?: return@map plan
                    plan.copy(
                        recentRuns = recent.map { r ->
                            val done = r.runId?.let { execRunDoneByRunId[it] }
                            if (done != null) r.copy(done = done) else r
                        },
                    )
                }
            }
            return raw.copy(runs = nextRuns, automations = nextAutomations)
        }
    }
}
