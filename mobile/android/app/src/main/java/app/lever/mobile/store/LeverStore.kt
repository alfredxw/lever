package app.lever.mobile.store

import android.content.Context
import android.net.Uri
import android.util.Base64
import android.util.Log
import androidx.compose.runtime.Immutable
import app.lever.mobile.core.CoreEvent
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.core.db.AppDatabase
import app.lever.mobile.core.media.LeverImagePipeline
import app.lever.mobile.core.push.LeverFirebaseManager
import app.lever.mobile.core.push.LeverPushCrypto
import app.lever.mobile.core.push.LiveProgressNotifier
import app.lever.mobile.core.push.PushDisplayMode
import app.lever.mobile.i18n.AppLanguagePreference
import app.lever.mobile.i18n.AppLocale
import app.lever.mobile.i18n.L
import app.lever.mobile.model.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.put
import java.io.File
import java.net.URI
import java.net.URLDecoder
import java.net.URLEncoder
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap

@Immutable
data class PendingScriptDecisionItem(
    val deviceId: String,
    val deviceName: String,
    val readOnly: Boolean,
    val decision: ScriptDecision,
) {
    val id: String get() = "$deviceId:${decision.id}"
}

@Immutable
data class PendingAttentionRequestItem(
    val deviceId: String,
    val deviceName: String,
    val readOnly: Boolean,
    val canControl: Boolean,
    val canClarify: Boolean,
    val agentId: String,
    val agentName: String,
    val agentAvatar: String?,
    val agentAvatarSpec: AvatarSpec?,
    val chatId: String,
    val isPrivate: Boolean,
    val sessionId: String,
    val isTopicSession: Boolean,
    val topicTitle: String?,
    val request: ArchiveRecord,
) {
    val id: String get() = "$deviceId:${request.id}"
    val isQuestion: Boolean get() = request.type == "question" || !request.questions.isNullOrEmpty()
    val createdTimestamp: Double get() = LeverDate.timestamp(request.createdAt ?: request.updatedAt)
}

@Immutable
data class LeverUiState(
    val bootstrapped: Boolean = false,
    val coreStatus: CoreStatus = CoreStatus(),
    val account: AccountInfo? = null,
    val devices: List<DeviceInfo> = emptyList(),
    val directPeers: List<DirectPeerEndpoint> = emptyList(),
    val cloudStatus: CloudStatusResponse? = null,
    val relayConfigStatus: RelayConfigStatus? = null,
    val networkConnected: Boolean = true,
    val feedRows: List<AgentFeedRow> = emptyList(),
    val totalUnread: Int = 0,
    val totalPending: Int = 0,
    val totalRunning: Int = 0,
    val isSyncing: Boolean = false,
    val errorMessage: String? = null,
    val bannerMessage: String? = null,
    val selectedTab: MainTab = MainTab.CHATS,
    val selectedDeviceFilter: String? = null,
    val excludedFeedDeviceIds: Set<String> = emptySet(),
    val hiddenAgentKeys: Set<String> = emptySet(),
    val activeChatRoute: ChatRoute? = null,
    val activeTopicRoute: TopicRoute? = null,
    val activeTimeline: TimelineSnapshot = TimelineSnapshot(),
    val activeDrawer: AgentDrawerData = AgentDrawerData(),
    val loadingChatKeys: Set<String> = emptySet(),
    val loadingOlderKeys: Set<String> = emptySet(),
    val topicErrorByKey: Map<String, String> = emptyMap(),
    val hasMoreMainByKey: Map<String, Boolean> = emptyMap(),
    val hasMoreTopicByKey: Map<String, Boolean> = emptyMap(),
    val runStepsByKey: Map<String, List<RunItem>> = emptyMap(),
    val loadingRunStepsKeys: Set<String> = emptySet(),
    val providersByDevice: Map<String, List<ProviderCatalog>> = emptyMap(),
    val starredModelsByDevice: Map<String, Map<String, List<String>>> = emptyMap(),
    val skillsByDevice: Map<String, List<MessageReference>> = emptyMap(),
    val composerDrafts: Map<String, ComposerDraft> = emptyMap(),
    val usageByDevice: Map<String, DeviceUsageOverview> = emptyMap(),
    val usageLoadingDevices: Set<String> = emptySet(),
    val usageErrorByDevice: Map<String, String> = emptyMap(),
    val pushSettings: PushSettings = PushSettings(),
    val pushTargets: PushTargets = PushTargets(),
    val highlightedNoticeId: String? = null,
    val pushDisplayMode: PushDisplayMode = PushDisplayMode.DETAILED,
    val liveProgressMode: LiveProgressMode = LiveProgressMode.ALWAYS,
    val themePreference: AppThemePreference = AppThemePreference.SYSTEM,
    val languagePreference: AppLanguagePreference = AppLanguagePreference.SYSTEM,
    val agentSortPreference: AgentSortPreference = AgentSortPreference.RECENT,
    val topicSortPreference: TopicSortPreference = TopicSortPreference.CREATED_ASC,
    val prioritizePendingApprovals: Boolean = true,
    val pinnedAgentKeys: Set<String> = emptySet(),
    val manualAgentOrder: List<String> = emptyList(),
    val deadlineRemindersEnabled: Boolean = true,
    val lastSyncAtMs: Long = 0L,
    val scriptDecisionsByDevice: Map<String, List<ScriptDecision>> = emptyMap(),
    val busyScriptDecisionIds: Set<String> = emptySet(),
    val pendingAttentionRequests: List<PendingAttentionRequestItem> = emptyList(),
    val masterResolvedReceipts: List<MasterResolvedReceipt> = emptyList(),
    val masterPadSummary: MasterPadSummary? = null,
    val masterSnoozedAutomationsMs: Map<String, Long> = emptyMap(),
    val masterOptimisticDismissedIds: Set<String> = emptySet(),
    val pendingPairLink: String? = null,
) {
    val isPaired: Boolean get() = coreStatus.paired
    val isDemoMode: Boolean get() = coreStatus.demo == true
    val spaceId: String? get() = account?.spaces?.firstOrNull()?.id ?: coreStatus.spaceId
    val spacePath: String? get() = spaceId?.takeIf { it.isNotEmpty() }?.let { "/api/spaces/$it" }
    val hostDevices: List<DeviceInfo>
        get() = devices.filter { (it.role == "workstation" || it.role == "executor") && !it.revoked }

    fun isCloudOrRelayPeer(dev: DeviceInfo): Boolean {
        if (dev.cloudManaged == true || dev.accessMode == "cloud" || dev.accessMode == "standalone_relay") return true
        if (coreStatus.cloudPeerIds?.contains(dev.id) == true) return true
        val ep = directPeers.firstOrNull { it.nodeId == dev.id }
        if (ep?.cloudManaged == true || ep?.accessMode == "cloud" || ep?.accessMode == "standalone_relay") return true
        val isLanOnly = coreStatus.lanOnlyPeerIds?.contains(dev.id) == true
        if (!isLanOnly && (cloudStatus?.signedIn == true || relayConfigStatus?.enabled == true)) return true
        return false
    }

    fun effectiveDisconnectStage(dev: DeviceInfo): String {
        if (dev.online) return ""
        if (!networkConnected) return "local_offline"
        val isCloudOrRelay = isCloudOrRelayPeer(dev)
        if (isCloudOrRelay && cloudStatus?.sessionExpired == true) return "cloud_auth_expired"
        dev.disconnectStage?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        directPeers.firstOrNull { it.nodeId == dev.id }?.disconnectStage?.trim()?.takeIf { it.isNotEmpty() }?.let { return it }
        return if (isCloudOrRelay) "relay_unreachable" else "lan_unreachable"
    }

    fun conciseOfflineLabel(dev: DeviceInfo): String = when (effectiveDisconnectStage(dev)) {
        "local_offline" -> L("本机无网络", "No Internet")
        "cloud_auth_expired" -> L("登录已过期", "Sign-In Expired")
        "cloud_unreachable" -> L("云端服务异常", "Cloud Unreachable")
        "relay_timeout" -> L("连接超时", "Connection Timed Out")
        "relay_unreachable" -> L("中继已断开", "Relay Disconnected")
        "host_offline" -> L("目标电脑离线", "Computer Offline")
        "revoked", "denied" -> L("授权已撤销", "Access Revoked")
        else -> if (isCloudOrRelayPeer(dev)) L("连接中断", "Disconnected") else L("局域网未连接", "LAN Disconnected")
    }
    val activeFeedDeviceIds: Set<String>
        get() {
            val hosts = hostDevices
            if (hosts.size <= 1) return hosts.mapTo(LinkedHashSet()) { it.id }
            return hosts.asSequence().map { it.id }.filter { it !in excludedFeedDeviceIds }.toSet()
        }
    val isFeedDeviceFiltered: Boolean
        get() = hostDevices.size > 1 && activeFeedDeviceIds.size < hostDevices.size
    val singleActiveFeedDeviceId: String?
        get() = activeFeedDeviceIds.singleOrNull()

    // A late history response can populate the cache, but may only mark the
    // conversation still on screen as read.
    internal fun showsConversation(key: String, topicId: String? = null): Boolean {
        activeTopicRoute?.let {
            return it.topicId == topicId && LeverStore.chatKey(it.deviceId, it.chatId, it.isPrivate) == key
        }
        val chat = activeChatRoute ?: return false
        return topicId == null && chat.scope == ChatViewScope.SINGLE_CHAT && chat.chatId != null &&
            LeverStore.chatKey(chat.deviceId, chat.chatId, chat.isPrivate) == key
    }

    val pendingScriptDecisions: List<PendingScriptDecisionItem>
        get() = buildList {
            for (dev in devices) {
                if (!dev.online) continue
                val list = scriptDecisionsByDevice[dev.id].orEmpty()
                val ro = dev.node?.readOnlyFs == true
                for (d in list) {
                    if (d.status == "pending") {
                        add(PendingScriptDecisionItem(dev.id, dev.name.ifBlank { dev.id }, ro, d))
                    }
                }
            }
        }
}

/**
 * Central StateFlow store for Lever Android mirroring iOS LeverStore + Sync + Composer + Outbox + ReadClear.
 */
class LeverStore(context: Context) {
    val appContext: Context = context.applicationContext
    val db = AppDatabase(appContext)
    val imagePipeline = LeverImagePipeline(appContext)
    private val prefs = appContext.getSharedPreferences("lever_prefs_v1", Context.MODE_PRIVATE)
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    private val _state = MutableStateFlow(loadInitialPrefsState())
    private val _pendingOAuthCallback = MutableStateFlow<CloudOAuthCallbackEvent?>(null)
    val pendingOAuthCallback: StateFlow<CloudOAuthCallbackEvent?> = _pendingOAuthCallback.asStateFlow()

    fun consumePendingOAuthCallback(): CloudOAuthCallbackEvent? {
        val current = _pendingOAuthCallback.value
        _pendingOAuthCallback.value = null
        return current
    }

    fun consumePendingPairLink(): String? {
        val current = _state.value.pendingPairLink
        if (current != null) {
            _state.update { it.copy(pendingPairLink = null) }
        }
        return current
    }

    fun clearPendingPairLink() {
        if (_state.value.pendingPairLink != null) {
            _state.update { it.copy(pendingPairLink = null) }
        }
    }
    val state: StateFlow<LeverUiState> = _state.asStateFlow()

    val worksStore: WorksStore by lazy { WorksStore(this) }

    // Internal indexed caches
    private val indexByDevice = mutableMapOf<String, List<ArchiveRecord>>()
    private val overviewRequestsByDevice = mutableMapOf<String, List<ArchiveRecord>>()
    private val chatRecordsByKey = mutableMapOf<String, List<ArchiveRecord>>()
    private val chatDelegationsByKey = mutableMapOf<String, ChatDelegationsSpec>()
    private val queuedRunsByKey = mutableMapOf<String, List<ArchiveRecord>>()
    private val comparisonsByKey = mutableMapOf<String, List<ComparisonRecord>>()
    private val nextBeforeMain = mutableMapOf<String, Long>()
    private val nextBeforeTopic = mutableMapOf<String, Long>()
    private val localReadCursors = mutableMapOf<String, Long>()
    private val localClearedCursors = mutableMapOf<String, Long>()
    private val localRestoreBase = mutableMapOf<String, Long>()
    private val localPinOverrides = mutableMapOf<String, LocalPinOverride>()
    private val pendingSends = mutableListOf<PendingSend>()

    private var eventsJob: Job? = null
    private var refreshJob: Job? = null
    private var pendingRefreshAfter: Job? = null
    private var pollJob: Job? = null
    private var lifecycleJob: Job? = null
    private var bannerJob: Job? = null
    private var isAppForeground = true
    private var pendingNetworkChangeOnForeground = false
    private val targetedIndexSyncJobs = mutableMapOf<String, Job>()
    private val failedSendCommandIds = mutableMapOf<String, String>()
    private val seenScriptNotificationIds = LinkedHashSet<String>()
    private var workspaceRevision = 0
    private var lastEffectiveLocaleTag: String = AppLocale.effectiveLanguageTag

    private fun loadInitialPrefsState(): LeverUiState = LeverUiState(
        themePreference = AppThemePreference.fromRaw(prefs.getString("theme", null)),
        languagePreference = AppLocale.preference,
        agentSortPreference = AgentSortPreference.fromRaw(prefs.getString("agent_sort", null)),
        topicSortPreference = TopicSortPreference.fromRaw(prefs.getString("topic_sort", null)),
        prioritizePendingApprovals = prefs.getBoolean("prioritize_pending", true),
        liveProgressMode = LiveProgressMode.fromRaw(prefs.getString("live_progress_mode", null)),
        pushDisplayMode = LeverPushCrypto.readDisplayMode(appContext),
        deadlineRemindersEnabled = prefs.getBoolean("deadline_reminders", true),
        pinnedAgentKeys = prefs.getStringSet("pinned_agents", emptySet()).orEmpty().toSet(),
        hiddenAgentKeys = prefs.getStringSet("hidden_agents", emptySet()).orEmpty().toSet(),
        excludedFeedDeviceIds = prefs.getStringSet("excluded_feed_devices", emptySet()).orEmpty().toSet(),
        manualAgentOrder = prefs.getString("manual_order", "")?.split(",")?.filter { it.isNotEmpty() }.orEmpty(),
    )

    fun bootstrap() {
        scope.launch {
            LeverBridge.start(appContext)
            syncCoreLocale()
            lastEffectiveLocaleTag = AppLocale.effectiveLanguageTag
            LiveProgressNotifier.ensureChannels(appContext)
            db.prepare()
            hydrateFromDatabase()
            val status = runCatching { LeverBridge.status() }.getOrDefault(CoreStatus())
            _state.update { it.copy(bootstrapped = true, coreStatus = status) }
            observeCoreEvents()
            if (status.paired) {
                if (isAppForeground) {
                    runCatching { LeverBridge.setWatch(true) }
                    startPollingLoop()
                }
                refreshAll(silent = false)
                loadPushSettings()
                worksStore.bootstrap()
            }
        }
    }

    private suspend fun hydrateFromDatabase() {
        val cachedAccount = db.loadKV<AccountInfo>("account")
        val cachedDevices = db.loadKV<List<DeviceInfo>>("devices").orEmpty()
        val cachedLocalRead = db.loadKV<Map<String, Long>>("local_read_cursors").orEmpty()
        val cachedLocalCleared = db.loadKV<Map<String, Long>>("local_cleared_cursors").orEmpty()
        val cachedDrafts = db.loadKV<Map<String, ComposerDraft>>("composer_drafts").orEmpty()
        val cachedUsage = db.loadKV<Map<String, DeviceUsageOverview>>("usage_overview_by_device").orEmpty()
        val cachedCursors = db.loadKV<Map<String, SyncCursor>>("sync_cursor_by_device").orEmpty()
        val cachedCloudStatus = db.loadKV<CloudStatusResponse>("cloud_status_snapshot")

        localReadCursors.putAll(cachedLocalRead)
        localClearedCursors.putAll(cachedLocalCleared)
        syncCursorByDevice.putAll(cachedCursors)

        for (dev in cachedDevices.filter { (it.role == "workstation" || it.role == "executor") && !it.revoked }) {
            val recs = db.loadAllRecords("index:${dev.id}")
            if (recs.isNotEmpty()) indexByDevice[dev.id] = recs
        }

        _state.update {
            it.copy(
                account = cachedAccount,
                devices = cachedDevices,
                cloudStatus = cachedCloudStatus ?: it.cloudStatus,
                composerDrafts = cachedDrafts,
                usageByDevice = cachedUsage,
            )
        }
        rebuildProjections()
        scope.launch { refreshCloudSummary(cachedFirst = true, includeSecurity = false) }
    }

    private fun observeCoreEvents() {
        eventsJob?.cancel()
        eventsJob = scope.launch {
            LeverBridge.events.collect { event ->
                handleCoreEvent(event)
            }
        }
    }

    private fun handleCoreEvent(event: CoreEvent) {
        when (event.kind) {
            "unpaired" -> {
                scope.launch { resetAfterUnpair(L("设备连接已撤销", "Device pairing revoked")) }
            }
            "refresh" -> {
                refreshAll(silent = true)
                worksStore.refreshAll(silent = true)
            }
            "node_event" -> {
                val sig = if (event.payload.isNotBlank()) {
                    runCatching { LeverJson.decodeFromString(PeerSignalEvent.serializer(), event.payload) }.getOrNull()
                } else {
                    null
                }
                if (sig == null) {
                    refreshAll(silent = true)
                    return
                }
                val evType = sig.type.orEmpty()
                if (evType == "script-notification" && sig.scriptNotification != null) {
                    handleScriptNotification(sig.scriptNotification)
                } else if (evType == "issues" || evType.startsWith("task") || evType.startsWith("work") || evType.startsWith("automation")) {
                    worksStore.refreshAll(silent = true)
                } else if (evType == "conversation-read" && !sig.nodeId.isNullOrBlank() && !sig.sessionId.isNullOrBlank() && sig.readSequence != null) {
                    applyRemoteReadCursor(sig.nodeId, sig.sessionId, sig.readSequence)
                } else if (evType == "conversation-cleared" && !sig.nodeId.isNullOrBlank() && !sig.sessionId.isNullOrBlank() && sig.clearedSequence != null) {
                    applyRemoteClearedCursor(sig.nodeId, sig.sessionId, sig.clearedSequence)
                } else if (!sig.nodeId.isNullOrBlank()) {
                    // Avoid hammering Relay with full refreshAll() on every streaming
                    // run/item checkpoint. For the currently watched chat, chat_event WS
                    // already updates the timeline; coalesce a targeted device index sync.
                    val isStreamingCheckpoint = evType == "item" || evType == "run-updated"
                    val isWatchedChat = !sig.chatId.isNullOrBlank() && (
                        (_state.value.activeChatRoute?.deviceId == sig.nodeId && _state.value.activeChatRoute?.chatId == sig.chatId) ||
                            (_state.value.activeTopicRoute?.deviceId == sig.nodeId && _state.value.activeTopicRoute?.chatId == sig.chatId)
                        )
                    val delayMs = if (isStreamingCheckpoint) {
                        if (isWatchedChat) 2_500L else 1_200L
                    } else {
                        350L
                    }
                    scheduleTargetedIndexSync(sig.nodeId, delayMs)
                } else {
                    refreshAll(silent = true)
                }
            }
            "run_progress" -> {
                val env = runCatching {
                    LeverJson.decodeFromString(PeerLiveProgressEnvelope.serializer(), event.payload)
                }.getOrNull() ?: return
                applyLiveTextProgress(env)
            }
            "chat_event" -> {
                val env = runCatching {
                    LeverJson.decodeFromString(PeerChatStreamEnvelope.serializer(), event.payload)
                }.getOrNull() ?: return
                applyChatStreamEvent(env)
            }
        }
    }

    private fun applyRemoteReadCursor(deviceId: String, sessionId: String, seq: Long) {
        val key = "$deviceId:$sessionId"
        val cur = localReadCursors[key] ?: 0L
        if (seq > cur) {
            localReadCursors[key] = seq
            scope.launch { db.saveKV("local_read_cursors", localReadCursors.toMap()) }
            rebuildProjections()
        }
    }

    private fun applyRemoteClearedCursor(deviceId: String, sessionId: String, seq: Long) {
        val key = "$deviceId:$sessionId"
        val cur = localClearedCursors[key] ?: 0L
        if (seq > cur) {
            localClearedCursors[key] = seq
            scope.launch { db.saveKV("local_cleared_cursors", localClearedCursors.toMap()) }
            rebuildProjections()
        }
    }

    private val liveProgress = LiveTextProgress()
    private var liveTimelineJob: Job? = null

    private fun streamIsPrivate(deviceId: String, chatId: String): Boolean {
        val state = _state.value
        state.activeTopicRoute?.takeIf { it.deviceId == deviceId && it.chatId == chatId }?.let { return it.isPrivate }
        state.activeChatRoute?.takeIf { it.deviceId == deviceId && it.chatId == chatId }?.let { return it.isPrivate }
        return indexByDevice[deviceId]?.firstOrNull { it.kind == "chat" && it.id == chatId }?.isPrivate == true
    }

    private fun applyLiveTextProgress(env: PeerLiveProgressEnvelope) {
        val key = chatKey(env.nodeId, env.chatId, streamIsPrivate(env.nodeId, env.chatId))
        val records = chatRecordsByKey[key] ?: return
        chatRecordsByKey[key] = liveProgress.apply(key, records, env.event) ?: return
        // Apply in arrival order, batching only projection so a late flush cannot undo a chat snapshot.
        if (liveTimelineJob?.isActive == true) return
        liveTimelineJob = scope.launch {
            delay(16)
            rebuildActiveTimeline()
        }
    }

    private fun applyChatStreamEvent(env: PeerChatStreamEnvelope) {
        val ev = env.event
        val isPrivate = streamIsPrivate(env.nodeId, env.chatId)
        val key = chatKey(env.nodeId, env.chatId, isPrivate)
        val list = chatRecordsByKey[key]?.toMutableList() ?: mutableListOf()
        val persisted = mutableListOf<ArchiveRecord>()
        var changed = false

        if (ev.type == "reset") {
            val activeTopic = _state.value.activeTopicRoute
            if (activeTopic != null && activeTopic.deviceId == env.nodeId && activeTopic.chatId == env.chatId) {
                refreshTopic(activeTopic.deviceId, activeTopic.chatId, activeTopic.isPrivate, activeTopic.topicId, showLoading = false)
            } else {
                refreshChat(env.nodeId, env.chatId, isPrivate, showLoading = false)
            }
            return
        }
        if (ev.type == "conversation-read" && !ev.sessionId.isNullOrBlank() && ev.readSequence != null) {
            applyRemoteReadCursor(env.nodeId, ev.sessionId, ev.readSequence)
            return
        }
        if (ev.type == "conversation-cleared" && !ev.sessionId.isNullOrBlank() && ev.clearedSequence != null) {
            applyRemoteClearedCursor(env.nodeId, ev.sessionId, ev.clearedSequence)
            return
        }
        if (ev.type == "script-notification" && ev.scriptNotification != null) {
            handleScriptNotification(ev.scriptNotification)
            return
        }
        if (ev.type == "topic-created") {
            refreshAll(silent = true)
            refreshChat(env.nodeId, env.chatId, isPrivate, showLoading = false)
            return
        }

        ev.run?.toRecord()?.let { rec ->
            val i = list.indexOfFirst { it.kind == "run" && it.id == rec.id }
            if (i >= 0) list[i] = rec else list.add(rec)
            persisted.add(rec)
            changed = true
        }
        var requestUpdated = false
        ev.request?.toRecord()?.let { rec ->
            val i = list.indexOfFirst { it.kind == "request" && it.id == rec.id }
            if (i >= 0) list[i] = rec else list.add(rec)
            persisted.add(rec)
            applyOverviewRequestUpdate(env.nodeId, rec)
            requestUpdated = true
            changed = true
        }
        ev.conversation?.toRecord()?.let { rec ->
            val i = list.indexOfFirst { it.kind == "session" && it.id == rec.id }
            val updated = if (i >= 0) {
                val merged = mergeSessionRecord(list[i], rec)
                if (ev.type == "session-evidences") merged.copy(evidences = rec.evidences) else merged
            } else {
                rec
            }
            if (i >= 0) list[i] = updated else list.add(updated)
            persisted.add(updated)
            val idxList = indexByDevice[env.nodeId]?.toMutableList()
            if (idxList != null) {
                val idxPos = idxList.indexOfFirst { it.kind == "session" && it.id == rec.id }
                if (idxPos >= 0) {
                    val idxMerged = mergeSessionRecord(idxList[idxPos], rec)
                    idxList[idxPos] = if (ev.type == "session-evidences") idxMerged.copy(evidences = rec.evidences) else idxMerged
                    indexByDevice[env.nodeId] = idxList
                }
            }
            changed = true
        }

        if (changed) {
            chatRecordsByKey[key] = list
            if (persisted.isNotEmpty()) {
                val toPersist = persisted.toList()
                scope.launch { db.upsertRecords("chat:$key", toPersist) }
            }
            if (requestUpdated) {
                rebuildProjections()
            } else {
                rebuildActiveTimeline()
            }
        }
    }

    private fun applySessionEvidencesInPlace(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        evidences: List<SessionEvidence>,
    ) {
        val normalized = evidences.takeIf { it.isNotEmpty() }
        indexByDevice[deviceId]?.let { existing ->
            val pos = existing.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (pos >= 0) {
                val next = existing.toMutableList()
                next[pos] = next[pos].copy(evidences = normalized)
                indexByDevice[deviceId] = next
            }
        }
        val key = chatKey(deviceId, chatId, isPrivate)
        chatRecordsByKey[key]?.let { existing ->
            val pos = existing.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (pos >= 0) {
                val next = existing.toMutableList()
                next[pos] = next[pos].copy(evidences = normalized)
                chatRecordsByKey[key] = next
            }
        }
        rebuildActiveTimeline()
    }

    suspend fun upsertSessionEvidence(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        input: SessionEvidenceInput,
    ): Result<List<SessionEvidence>> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.requestTyped<SessionEvidenceInput, List<SessionEvidence>>(
            "PUT",
            "$space/nodes/$deviceId/sessions/${enc(sessionId)}/evidences",
            input,
        )
        applySessionEvidencesInPlace(deviceId, chatId, isPrivate, sessionId, updated)
        updated
    }

    suspend fun removeSessionEvidence(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        evidenceKey: String,
    ): Result<List<SessionEvidence>> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.request<List<SessionEvidence>>(
            "DELETE",
            "$space/nodes/$deviceId/sessions/${enc(sessionId)}/evidences?key=${enc(evidenceKey)}",
        )
        applySessionEvidencesInPlace(deviceId, chatId, isPrivate, sessionId, updated)
        updated
    }

    suspend fun forkSession(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        upToRunId: String? = null,
    ): Result<ArchiveRecord> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val res = LeverBridge.requestTyped<ForkSessionInput, ForkSessionViewResponse>(
            "POST",
            "$space/nodes/$deviceId/sessions/${enc(sessionId)}/fork",
            ForkSessionInput(upToRunId = upToRunId),
        )
        val rec = res.session.toRecord().let { if (isPrivate) it.copy(privateFlag = true) else it }
        val nextIndex = indexByDevice[deviceId].orEmpty().toMutableList()
        val idxPos = nextIndex.indexOfFirst { it.kind == "session" && it.id == rec.id }
        if (idxPos >= 0) nextIndex[idxPos] = rec else nextIndex.add(rec)
        indexByDevice[deviceId] = nextIndex

        val key = chatKey(deviceId, chatId, isPrivate)
        val nextChat = chatRecordsByKey[key].orEmpty().toMutableList()
        val chatPos = nextChat.indexOfFirst { it.kind == "session" && it.id == rec.id }
        if (chatPos >= 0) nextChat[chatPos] = rec else nextChat.add(rec)
        chatRecordsByKey[key] = nextChat
        rebuildActiveTimeline()
        rec
    }

    suspend fun fetchInheritedRuns(
        deviceId: String,
        sessionId: String,
    ): Result<InheritedRunsResponse> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        LeverBridge.request<InheritedRunsResponse>(
            "GET",
            "$space/nodes/$deviceId/sessions/${enc(sessionId)}/inherited-runs",
        )
    }

    private fun upsertRecordInCaches(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        record: ArchiveRecord,
    ) {
        val rec = if (isPrivate) record.copy(privateFlag = true) else record
        val key = chatKey(deviceId, chatId, isPrivate)
        chatRecordsByKey[key]?.let { existing ->
            val next = existing.toMutableList()
            val pos = next.indexOfFirst { it.kind == rec.kind && it.id == rec.id }
            if (pos >= 0) next[pos] = rec else next.add(rec)
            chatRecordsByKey[key] = next
        }
        indexByDevice[deviceId]?.let { existing ->
            val pos = existing.indexOfFirst { it.kind == rec.kind && it.id == rec.id }
            if (pos >= 0) {
                val next = existing.toMutableList()
                next[pos] = rec
                indexByDevice[deviceId] = next
            }
        }
        rebuildProjections()
        rebuildActiveTimeline()
    }

    suspend fun clarifyRequest(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        requestId: String,
        question: String,
    ): Result<ArchiveRecord> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val trimmed = question.trim()
        require(trimmed.isNotEmpty()) { L("请输入追问内容", "Enter a clarification question") }
        val body = LeverJson.encodeToString(buildJsonObject { put("question", trimmed) })
        val updated = LeverBridge.request<PeerHistory.Request>(
            "POST",
            "$space/nodes/${enc(deviceId)}/requests/${enc(requestId)}/clarify",
            body,
        )
        val rec = updated.toRecord()
        upsertRecordInCaches(deviceId, chatId, isPrivate, rec)
        applyOverviewRequestUpdate(deviceId, rec)
        rebuildProjections()
        rec
    }

    suspend fun retryChannelReply(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        runId: String,
        confirmUnknown: Boolean = false,
    ): Result<Unit> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val body = if (confirmUnknown) """{"confirmUnknown":true}""" else "{}"
        LeverBridge.requestVoid(
            "POST",
            "$space/nodes/${enc(deviceId)}/runs/${enc(runId)}/channel-reply/retry",
            body,
        )
        refreshChat(deviceId, chatId, isPrivate)
    }

    suspend fun cancelAutoRetry(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        runId: String,
    ): Result<Unit> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.request<PeerHistory.Run>(
            "POST",
            "$space/nodes/${enc(deviceId)}/runs/${enc(runId)}/cancel-retry",
            "{}",
        )
        upsertRecordInCaches(deviceId, chatId, isPrivate, updated.toRecord())
        refreshChat(deviceId, chatId, isPrivate)
    }

    suspend fun actOnRunNotifications(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        runId: String,
        items: List<NotificationActItemBody>,
        note: String? = null,
    ): Result<Boolean> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        require(items.isNotEmpty()) { L("请至少选择一项操作", "Select at least one action") }
        val trimmedNote = note?.trim()?.takeIf { it.isNotEmpty() }
        val body = NotificationActBody(
            commandId = "notif-act:${java.util.UUID.randomUUID()}",
            items = items,
            note = trimmedNote,
        )
        val result = LeverBridge.requestTyped<NotificationActBody, NotificationActResponse>(
            "POST",
            "$space/nodes/${enc(deviceId)}/runs/${enc(runId)}/notifications/act",
            body,
        )
        upsertRecordInCaches(deviceId, chatId, isPrivate, result.sourceRun.toRecord())
        if (!result.dismissed && result.run.id.isNotEmpty() && result.run.id != result.sourceRun.id) {
            upsertRecordInCaches(deviceId, chatId, isPrivate, result.run.toRecord())
        }
        refreshChat(deviceId, chatId, isPrivate)
        worksStore.refreshAll(silent = true)
        result.dismissed
    }

    suspend fun renameConversation(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        topicId: String?,
        title: String,
    ): Result<Unit> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val trimmed = title.trim()
        require(trimmed.isNotEmpty() && trimmed.length <= 120) {
            L("请输入 1~120 字的单行标题", "Enter a single-line title of 1-120 characters")
        }
        val rawTopic = topicId?.takeIf { it.isNotEmpty() }
        val key = chatKey(deviceId, chatId, isPrivate)
        val isMainTarget = rawTopic == null ||
            indexByDevice[deviceId].orEmpty().any { it.kind == "session" && it.id == rawTopic && it.type == "main" } ||
            chatRecordsByKey[key].orEmpty().any { it.kind == "session" && it.id == rawTopic && it.type == "main" }
        val wireTopic = if (isMainTarget) null else rawTopic
        val body = LeverJson.encodeToString(
            buildJsonObject {
                put("title", trimmed)
                if (wireTopic != null) put("topicId", wireTopic)
            },
        )
        LeverBridge.requestVoid(
            "PUT",
            "$space/nodes/${enc(deviceId)}/chats/${enc(chatId)}/title",
            body,
        )
        indexByDevice[deviceId]?.let { list ->
            var changed = false
            val next = list.map { rec ->
                val matches = if (isMainTarget) {
                    (rec.kind == "chat" && rec.id == chatId) ||
                        (rec.kind == "session" && rec.chatId == chatId && rec.type == "main")
                } else {
                    rec.kind == "session" && rec.id == wireTopic
                }
                if (matches) {
                    changed = true
                    rec.copy(title = trimmed)
                } else {
                    rec
                }
            }
            if (changed) indexByDevice[deviceId] = next
        }
        chatRecordsByKey[key]?.let { list ->
            var changed = false
            val next = list.map { rec ->
                val matches = if (isMainTarget) {
                    (rec.kind == "chat" && rec.id == chatId) ||
                        (rec.kind == "session" && rec.chatId == chatId && rec.type == "main")
                } else {
                    rec.kind == "session" && rec.id == wireTopic
                }
                if (matches) {
                    changed = true
                    rec.copy(title = trimmed)
                } else {
                    rec
                }
            }
            if (changed) chatRecordsByKey[key] = next
        }
        rebuildProjections()
        rebuildActiveTimeline()
        refreshAll(silent = true)
    }

    suspend fun refreshScriptDecisions() {
        val st = _state.value
        val space = st.spacePath
        if (!st.isPaired || space == null) {
            if (st.scriptDecisionsByDevice.isNotEmpty()) {
                _state.update { it.copy(scriptDecisionsByDevice = emptyMap()) }
            }
            return
        }
        val adminHosts = st.devices.filter { dev ->
            dev.online && dev.node?.accessLevel == "admin" && hasNativeOwner(dev.id)
        }
        if (adminHosts.isEmpty()) {
            if (st.scriptDecisionsByDevice.isNotEmpty()) {
                _state.update { it.copy(scriptDecisionsByDevice = emptyMap()) }
            }
            return
        }
        val fetched = coroutineScope {
            adminHosts.map { dev ->
                async {
                    val list = runCatching {
                        LeverBridge.request<List<ScriptDecision>>(
                            "GET",
                            "$space/nodes/${enc(dev.id)}/script/decisions?status=pending",
                        )
                    }.getOrNull()
                    dev.id to list
                }
            }.awaitAll()
        }
        val next = mutableMapOf<String, List<ScriptDecision>>()
        for ((devId, list) in fetched) {
            if (list != null) {
                val pending = list.filter { it.status == "pending" }
                if (pending.isNotEmpty()) next[devId] = pending
            } else {
                st.scriptDecisionsByDevice[devId]?.let { next[devId] = it }
            }
        }
        if (next != st.scriptDecisionsByDevice) {
            _state.update { it.copy(scriptDecisionsByDevice = next) }
        }
    }

    suspend fun answerScriptDecision(
        deviceId: String,
        decisionId: String,
        allow: Boolean,
        selected: String? = null,
    ): Result<Unit> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val busyKey = "$deviceId:$decisionId"
        _state.update { it.copy(busyScriptDecisionIds = it.busyScriptDecisionIds + busyKey) }
        try {
            LeverBridge.requestTyped<ScriptDecisionAnswer, ScriptDecision>(
                "POST",
                "$space/nodes/${enc(deviceId)}/script/decisions/${enc(decisionId)}/answer",
                ScriptDecisionAnswer(allow = allow, selected = selected),
            )
            _state.update { st ->
                val remaining = st.scriptDecisionsByDevice[deviceId].orEmpty().filterNot { it.id == decisionId }
                val nextMap = st.scriptDecisionsByDevice.toMutableMap()
                if (remaining.isEmpty()) nextMap.remove(deviceId) else nextMap[deviceId] = remaining
                st.copy(scriptDecisionsByDevice = nextMap)
            }
        } finally {
            _state.update { it.copy(busyScriptDecisionIds = it.busyScriptDecisionIds - busyKey) }
        }
    }

    suspend fun withdrawScriptDecision(
        deviceId: String,
        decisionId: String,
    ): Result<Unit> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val busyKey = "$deviceId:$decisionId"
        _state.update { it.copy(busyScriptDecisionIds = it.busyScriptDecisionIds + busyKey) }
        try {
            LeverBridge.request<ScriptDecision>(
                "POST",
                "$space/nodes/${enc(deviceId)}/script/decisions/${enc(decisionId)}/withdraw",
                "{}",
            )
            _state.update { st ->
                val remaining = st.scriptDecisionsByDevice[deviceId].orEmpty().filterNot { it.id == decisionId }
                val nextMap = st.scriptDecisionsByDevice.toMutableMap()
                if (remaining.isEmpty()) nextMap.remove(deviceId) else nextMap[deviceId] = remaining
                st.copy(scriptDecisionsByDevice = nextMap)
            }
        } finally {
            _state.update { it.copy(busyScriptDecisionIds = it.busyScriptDecisionIds - busyKey) }
        }
    }

    fun recordMasterResolved(
        id: String,
        domain: MasterAttentionDomain,
        agentName: String,
        title: String,
        summary: String,
    ) {
        val now = System.currentTimeMillis()
        val receipt = MasterResolvedReceipt(
            id = "$id:$now",
            domain = domain,
            agentName = agentName,
            title = title,
            summary = summary,
            resolvedAtMs = now,
        )
        _state.update { st ->
            st.copy(masterResolvedReceipts = (listOf(receipt) + st.masterResolvedReceipts).take(40))
        }
    }

    fun snoozeMasterAutomation(deviceId: String, runId: String, untilMs: Long) {
        _state.update { st ->
            st.copy(masterSnoozedAutomationsMs = st.masterSnoozedAutomationsMs + ("$deviceId:$runId" to untilMs))
        }
    }

    fun unsnoozeMasterAutomation(deviceId: String, runId: String) {
        _state.update { st ->
            st.copy(masterSnoozedAutomationsMs = st.masterSnoozedAutomationsMs - "$deviceId:$runId")
        }
    }

    fun markMasterOptimisticDismissed(itemId: String) {
        _state.update { st ->
            st.copy(masterOptimisticDismissedIds = st.masterOptimisticDismissedIds + itemId)
        }
    }

    fun clearMasterOptimisticDismissed(itemId: String) {
        _state.update { st ->
            st.copy(masterOptimisticDismissedIds = st.masterOptimisticDismissedIds - itemId)
        }
    }

    fun onlineAgentsForForward(): List<Triple<DeviceInfo, ArchiveRecord, List<ArchiveRecord>>> {
        val result = mutableListOf<Triple<DeviceInfo, ArchiveRecord, List<ArchiveRecord>>>()
        for (dev in _state.value.devices) {
            if (!dev.online || !hasNativeOwner(dev.id)) continue
            val records = indexByDevice[dev.id].orEmpty()
            val agents = records
                .filter { it.kind == "agent" && it.archived != true }
                .sortedBy { it.title.orEmpty().lowercase() }
            for (agent in agents) {
                val chats = records
                    .filter { it.kind == "chat" && it.agentId == agent.id && it.channel.isNullOrEmpty() }
                    .sortedByDescending { LeverDate.timestamp(it.updatedAt ?: it.createdAt) }
                result.add(Triple(dev, agent, chats))
            }
        }
        return result
    }

    fun isChannelChat(deviceId: String, chatId: String?): Boolean {
        if (chatId.isNullOrBlank()) return false
        return indexByDevice[deviceId].orEmpty().any { it.id == chatId && !it.channel.isNullOrBlank() }
    }

    fun openNoteConversation(
        deviceId: String,
        sessionId: String,
        chatId: String?,
        kind: String,
    ): Boolean {
        val records = indexByDevice[deviceId].orEmpty()
        val session = records.firstOrNull { it.kind == "session" && it.id == sessionId }
        val resolvedChatId = chatId?.takeIf { it.isNotEmpty() }
            ?: session?.chatId?.takeIf { it.isNotEmpty() }
            ?: if (kind == "chat") sessionId else null
        val chat = resolvedChatId?.let { cid -> records.firstOrNull { it.kind == "chat" && it.id == cid } }
        val resolvedAgentId = session?.agentId ?: chat?.agentId.orEmpty()
        val isPrivate = session?.isPrivate ?: chat?.isPrivate ?: false
        if (resolvedAgentId.isEmpty() || resolvedChatId.isNullOrEmpty()) return false
        if (kind == "topic" || session?.type == "topic") {
            val tid = session?.id ?: sessionId
            openTopic(TopicRoute(deviceId, resolvedAgentId, resolvedChatId, isPrivate, tid))
        } else {
            openChat(ChatRoute(deviceId, resolvedAgentId, resolvedChatId, isPrivate))
        }
        return true
    }

    // MARK: - Pairing & Lifecycle

    suspend fun pair(link: String, deviceName: String = android.os.Build.MODEL.orEmpty().ifBlank { "Android" }): Result<Unit> {
        return runCatching {
            val trimmed = link.trim()
            if (isLegacyHubPairLink(trimmed)) {
                throw LeverCoreException.Message(
                    L(
                        "当前版本已下线 Lever Hub，请改用 Lever Cloud、独立盲中继或局域网直连配对",
                        "Lever Hub is no longer supported. Use Lever Cloud, Standalone Blind Relay, or LAN direct pairing instead.",
                    ),
                )
            }
            val wasDemo = _state.value.isDemoMode
            LeverBridge.pair(trimmed, deviceName)
            val status = LeverBridge.status()
            if (wasDemo && status.demo != true) {
                resetAfterUnpair(null)
            }
            workspaceRevision++
            _state.update { it.copy(coreStatus = status, errorMessage = null) }
            runCatching { LeverBridge.setWatch(true) }
            refreshAll(silent = false)
            loadPushSettings()
            worksStore.bootstrap()
            showBanner(if (status.demo == true) L("已进入离线演示模式", "Entered offline demo mode") else L("设备配对成功", "Device paired"))
        }
    }

    suspend fun reloadAfterCloudOrRelayChange() {
        runCatching {
            val wasDemo = _state.value.isDemoMode
            val status = LeverBridge.status()
            if (wasDemo && status.demo != true && status.paired) {
                resetAfterUnpair(null)
            }
            workspaceRevision++
            _state.update { it.copy(coreStatus = status, errorMessage = null) }
            if (status.paired) {
                runCatching { LeverBridge.setWatch(true) }
                startPollingLoop()
                refreshAll(silent = false)
                syncPushStateOnForeground()
                worksStore.bootstrap()
            } else {
                runCatching { LeverBridge.setWatch(false) }
                resetAfterUnpair(null)
            }
        }
    }

    suspend fun unpair(): Result<Unit> = runCatching {
        val wasDemo = _state.value.isDemoMode
        runCatching { LeverBridge.setWatch(false) }
        LeverBridge.unpair()
        resetAfterUnpair(if (wasDemo) L("已退出演示模式", "Exited demo mode") else L("已解除设备配对", "Device unpaired"))
    }

    private suspend fun resetAfterUnpair(banner: String?) {
        workspaceRevision++
        val status = runCatching { LeverBridge.status() }.getOrDefault(CoreStatus())
        if (status.paired) {
            // Remaining Cloud / direct peers stay intact after removing a peer:
            // prune stale peer caches, reset push state, and resume live sync.
            val keepPeers = status.directPeerIds.orEmpty().toSet()
            indexByDevice.keys.retainAll(keepPeers)
            overviewRequestsByDevice.keys.retainAll(keepPeers)
            chatRecordsByKey.keys.retainAll { it.substringBefore("|") in keepPeers }
            chatDelegationsByKey.keys.retainAll { it.substringBefore("|") in keepPeers }
            queuedRunsByKey.keys.retainAll { it.substringBefore("|") in keepPeers }
            comparisonsByKey.keys.retainAll { it.substringBefore("|") in keepPeers }
            LeverFirebaseManager.clear(appContext)
            LiveProgressNotifier.dismiss(appContext)
            _state.update {
                it.copy(
                    coreStatus = status,
                    account = null,
                    errorMessage = null,
                )
            }
            runCatching { LeverBridge.setWatch(true) }
            refreshAll(silent = false)
            loadPushSettings()
            worksStore.bootstrap()
            banner?.let { showBanner(it) }
            return
        }
        indexByDevice.clear()
        overviewRequestsByDevice.clear()
        chatRecordsByKey.clear()
        chatDelegationsByKey.clear()
        queuedRunsByKey.clear()
        comparisonsByKey.clear()
        localReadCursors.clear()
        localClearedCursors.clear()
        pendingSends.clear()
        db.clearAll()
        imagePipeline.clear()
        LeverFirebaseManager.clear(appContext)
        LiveProgressNotifier.dismiss(appContext)
        _state.update {
            it.copy(
                coreStatus = status,
                account = null,
                devices = emptyList(),
                directPeers = emptyList(),
                feedRows = emptyList(),
                totalUnread = 0,
                totalPending = 0,
                totalRunning = 0,
                activeChatRoute = null,
                activeTopicRoute = null,
                activeTimeline = TimelineSnapshot(),
                activeDrawer = AgentDrawerData(),
                composerDrafts = emptyMap(),
                usageByDevice = emptyMap(),
                scriptDecisionsByDevice = emptyMap(),
                pendingAttentionRequests = emptyList(),
            )
        }
        banner?.let { showBanner(it) }
    }

    private var backgroundedAtMs: Long = 0L
    private val syncCursorByDevice = ConcurrentHashMap<String, SyncCursor>()

    suspend fun refreshCloudSummary(cachedFirst: Boolean = true, includeSecurity: Boolean = false) {
        if (cachedFirst && _state.value.cloudStatus == null) {
            runCatching {
                LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?cached=1&scope=summary")
            }.onSuccess { cached ->
                _state.update { it.copy(cloudStatus = cached) }
            }
        }
        val scopeParam = if (includeSecurity) "security" else "summary"
        val liveCloud = runCatching {
            LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?scope=$scopeParam")
        }.getOrNull()
        val liveRelay = runCatching {
            LeverBridge.request<RelayConfigStatus>("GET", "/native/relay/config")
        }.getOrNull()
        if (liveCloud != null) {
            db.saveKV("cloud_status_snapshot", liveCloud)
        }
        if (liveCloud != null || liveRelay != null) {
            _state.update { st ->
                st.copy(
                    cloudStatus = liveCloud ?: st.cloudStatus,
                    relayConfigStatus = liveRelay ?: st.relayConfigStatus,
                )
            }
        }
    }

    fun updateCachedCloudStatus(status: CloudStatusResponse?) {
        _state.update { it.copy(cloudStatus = status) }
        if (status != null) {
            scope.launch { db.saveKV("cloud_status_snapshot", status) }
        }
    }

    fun onAppForeground() {
        isAppForeground = true
        lifecycleJob?.cancel()
        lifecycleJob = null
        if (!_state.value.isPaired) return
        val bgDuration = if (backgroundedAtMs > 0L) System.currentTimeMillis() - backgroundedAtMs else 0L
        backgroundedAtMs = 0L
        val hadPendingNetChange = pendingNetworkChangeOnForeground
        pendingNetworkChangeOnForeground = false
        lifecycleJob = scope.launch {
            if (hadPendingNetChange) {
                withContext(Dispatchers.IO) { runCatching { LeverBridge.networkChanged() } }
            } else {
                runCatching { LeverBridge.prepareReconnect(bgDuration >= 30_000L) }
            }
            if (!isActive || !isAppForeground) return@launch
            runCatching { LeverBridge.setWatch(true) }
            if (!isActive || !isAppForeground) return@launch
            refreshAll(silent = true, forceReconnect = false)
            worksStore.refreshAll(silent = true)
            startPollingLoop()
            syncPushStateOnForeground()
        }
    }

    private suspend fun syncPushStateOnForeground() {
        if (!_state.value.isPaired) return
        val targets = runCatching { LeverBridge.request<PushTargets>("GET", "/native/push/targets") }.getOrNull()
        val settings = runCatching { LeverBridge.request<PushSettings>("GET", "/native/push") }.getOrNull()
        settings?.firebase?.takeIf { it.isValid }?.let {
            LeverFirebaseManager.configureAndPersist(appContext, it)
        }
        if (targets != null || settings != null) {
            _state.update { st ->
                st.copy(
                    pushTargets = targets ?: st.pushTargets,
                    pushSettings = settings ?: st.pushSettings,
                )
            }
        }
        val st = _state.value
        val hasPushChannel = (settings?.available == true) || st.pushSettings.available ||
            (targets?.anyAvailable == true) || st.pushTargets.anyAvailable
        val pushEnabled = (settings?.enabled == true) || st.pushSettings.enabled ||
            (st.coreStatus.pushEnabled == true)
        if (pushEnabled && hasPushChannel && LiveProgressNotifier.canPostNotifications(appContext)) {
            runCatching {
                val token = LeverFirebaseManager.fetchFcmToken(appContext)
                if (token.isNotBlank()) {
                    LeverBridge.registerPushToken(token)
                    val nextStatus = runCatching { LeverBridge.status() }.getOrNull()
                    if (nextStatus != null) {
                        _state.update { it.copy(coreStatus = nextStatus) }
                    }
                }
            }
        }
    }

    fun onAppBackground() {
        isAppForeground = false
        backgroundedAtMs = System.currentTimeMillis()
        lifecycleJob?.cancel()
        lifecycleJob = null
        pollJob?.cancel()
        pollJob = null
        if (!_state.value.isPaired) return
        lifecycleJob = scope.launch {
            runCatching { LeverBridge.setWatch(false) }
        }
    }

    fun setInitialNetworkConnected(connected: Boolean) {
        _state.update { if (it.networkConnected == connected) it else it.copy(networkConnected = connected) }
    }

    fun onNetworkChanged(connected: Boolean) {
        _state.update { it.copy(networkConnected = connected) }
        if (!_state.value.isPaired) return
        if (!isAppForeground) {
            pendingNetworkChangeOnForeground = true
            return
        }
        scope.launch {
            withContext(Dispatchers.IO) { runCatching { LeverBridge.networkChanged() } }
            if (connected && isAppForeground) {
                // networkChanged already reset transports and restarted subscriptions.
                refreshAll(silent = true, forceReconnect = false)
                worksStore.refreshAll(silent = true)
            }
        }
    }

    private fun startPollingLoop() {
        pollJob?.cancel()
        pollJob = scope.launch {
            val rev = workspaceRevision
            while (isAppForeground && _state.value.isPaired && rev == workspaceRevision) {
                val st = _state.value
                val hosts = st.hostDevices
                val intervalMs = when {
                    hosts.isEmpty() || hosts.all { !it.online } -> 5_000L
                    hosts.any { !it.online } -> 15_000L
                    st.totalRunning > 0 || st.totalPending > 0 -> 30_000L
                    else -> 60_000L
                }
                delay(intervalMs)
                if (!isAppForeground || !_state.value.isPaired || rev != workspaceRevision) break
                if (!_state.value.networkConnected) continue
                refreshAll(silent = true)
            }
        }
    }

    private fun scheduleTargetedIndexSync(deviceId: String, delayMs: Long = 350L) {
        val space = _state.value.spacePath ?: return
        val rev = workspaceRevision
        if (targetedIndexSyncJobs[deviceId]?.isActive == true) return
        targetedIndexSyncJobs[deviceId] = scope.launch {
            try {
                delay(delayMs)
                if (rev != workspaceRevision || !_state.value.isPaired) return@launch
                if (syncDeviceIndex(deviceId, space) && rev == workspaceRevision) {
                    rebuildProjections()
                    updateLiveProgressNotification()
                }
            } finally {
                targetedIndexSyncJobs.remove(deviceId)
            }
        }
    }

    // MARK: - Sync Engine

    fun refreshAll(silent: Boolean = false, forceReconnect: Boolean = false) {
        if (!_state.value.isPaired) return
        val rev = workspaceRevision
        val running = refreshJob
        if (silent && running?.isActive == true) {
            // Keep one trailing sync for events arriving during a slow refresh.
            if (pendingRefreshAfter !== running) {
                pendingRefreshAfter = running
                running.invokeOnCompletion {
                    scope.launch {
                        if (pendingRefreshAfter === running) pendingRefreshAfter = null
                        if (rev == workspaceRevision && refreshJob === running) refreshAll(silent = true)
                    }
                }
            }
            return
        }
        if (!silent && running?.isActive == true) {
            running.cancel()
        }
        refreshJob = scope.launch {
            if (!silent) _state.update { it.copy(isSyncing = true) }
            try {
                if (forceReconnect) LeverBridge.prepareReconnect(true)
                val me = LeverBridge.request<AccountInfo>("GET", "/api/me")
                if (rev != workspaceRevision) return@launch
                db.saveKV("account", me)
                val spacePath = me.spaces.firstOrNull()?.id?.let { "/api/spaces/$it" } ?: _state.value.spacePath
                if (spacePath == null) return@launch

                // A paired, visible conversation can resolve its own host before the
                // directory finishes checking every other device.
                val warm = _state.value.spacePath == spacePath
                if (warm) refreshVisibleConversation()
                val (fetchedDevices, directList) = coroutineScope {
                    val devicesDeferred = async {
                        LeverBridge.request<List<DeviceInfo>>("GET", "$spacePath/devices")
                    }
                    val directDeferred = async {
                        runCatching {
                            LeverBridge.request<List<DirectPeerEndpoint>>("GET", "/native/direct-peers")
                        }.getOrDefault(emptyList())
                    }
                    devicesDeferred.await() to directDeferred.await()
                }
                if (rev != workspaceRevision) return@launch
                db.saveKV("devices", fetchedDevices)

                if (rev != workspaceRevision) return@launch
                _state.update { it.copy(account = me, devices = fetchedDevices, directPeers = directList) }
                syncActiveChatWatch()
                if (!warm) refreshVisibleConversation()

                val hosts = fetchedDevices.filter { (it.role == "workstation" || it.role == "executor") && !it.revoked }
                var anyHostOk = hosts.isEmpty()
                coroutineScope {
                    hosts.map { host ->
                        async {
                            val ok = syncDeviceIndex(host.id, spacePath)
                            if (ok && hosts.size > 1 && rev == workspaceRevision) rebuildProjections()
                            ok
                        }
                    }.awaitAll().forEach { ok -> if (ok) anyHostOk = true }
                }

                if (rev != workspaceRevision) return@launch
                rebuildProjections()
                refreshMasterChatDelegationsIfNeeded()
                updateLiveProgressNotification()

                _state.update {
                    it.copy(
                        isSyncing = false,
                        lastSyncAtMs = System.currentTimeMillis(),
                        errorMessage = if (anyHostOk) null else if (!silent) L("暂时无法连接到设备", "Unable to reach device right now") else it.errorMessage,
                    )
                }
            } catch (t: Throwable) {
                if (rev == workspaceRevision) {
                    _state.update {
                        it.copy(
                            isSyncing = false,
                            errorMessage = if (!silent) t.message else it.errorMessage,
                        )
                    }
                }
            }
        }
    }

    private fun refreshVisibleConversation() {
        val state = _state.value
        val topic = state.activeTopicRoute
        val chat = state.activeChatRoute
        when {
            topic != null -> refreshTopic(topic.deviceId, topic.chatId, topic.isPrivate, topic.topicId)
            chat?.scope == ChatViewScope.ALL_SESSIONS -> refreshAgentSessions(chat.deviceId, chat.agentId)
            chat?.chatId != null -> refreshChat(chat.deviceId, chat.chatId, chat.isPrivate)
        }
    }

    private suspend fun syncDeviceIndex(deviceId: String, spacePath: String): Boolean {
        val revision = workspaceRevision
        return runCatching {
            val prevRows = indexByDevice[deviceId].orEmpty()
            var overviewPath = "$spacePath/nodes/$deviceId/overview?progress=1"
            val prevCursor = syncCursorByDevice[deviceId]
            if (prevRows.isNotEmpty() && prevCursor != null && prevCursor.epoch.isNotBlank() && prevCursor.sequence > 0L) {
                overviewPath += "&epoch=${enc(prevCursor.epoch)}&after=${prevCursor.sequence}"
            }
            val resp = LeverBridge.requestWithSource<PeerIndex>("GET", overviewPath)
            if (revision != workspaceRevision) return false
            val index = resp.value
            if (!resp.fromCache && index.syncCursor != null) {
                val cur = index.syncCursor
                if (syncCursorByDevice[deviceId] != cur) {
                    syncCursorByDevice[deviceId] = cur
                    db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
                }
            }
            val records: List<ArchiveRecord> = if (index.incremental == true && index.reset != true) {
                if (index.noChanges == true) {
                    prevRows
                } else {
                    val byKey = LinkedHashMap<String, ArchiveRecord>(prevRows.size + 16)
                    prevRows.forEach { byKey["${it.kind}:${it.id}"] = it }
                    index.allAgentIds?.let { keep ->
                        val keepSet = keep.toHashSet()
                        byKey.entries.removeAll { it.value.kind == "agent" && it.value.id !in keepSet }
                    }
                    index.allChatIds?.let { keep ->
                        val keepSet = keep.toHashSet()
                        byKey.entries.removeAll { it.value.kind == "chat" && it.value.id !in keepSet }
                    }
                    index.allConversationIds?.let { keep ->
                        val keepSet = keep.toHashSet()
                        byKey.entries.removeAll { it.value.kind == "session" && it.value.id !in keepSet }
                    }
                    index.toRecords().forEach { byKey["${it.kind}:${it.id}"] = it }
                    byKey.values.toList()
                }
            } else {
                index.toRecords()
            }
            if (records != prevRows) {
                indexByDevice[deviceId] = records
                db.replaceScopeRecords("index:$deviceId", records)
            }
            if (!resp.fromCache || deviceId !in overviewRequestsByDevice) {
                overviewRequestsByDevice[deviceId] = index.requests.orEmpty()
                    .map { it.toRecord() }
                    .filter { it.status == "pending" }
            }
            true
        }.getOrDefault(false)
    }

    // MARK: - Navigation & Chat/Topic Loading

    fun selectTab(tab: MainTab) {
        _state.update { it.copy(selectedTab = tab) }
        if (tab == MainTab.WORKS || tab == MainTab.AUTOMATIONS) {
            worksStore.refreshAll(silent = true)
        }
    }

    fun selectDeviceFilter(deviceId: String?) {
        if (deviceId == null) {
            selectAllFeedDevices()
        } else {
            val excluded = _state.value.hostDevices.asSequence().map { it.id }.filter { it != deviceId }.toSet()
            prefs.edit().putStringSet("excluded_feed_devices", HashSet(excluded)).apply()
            _state.update { it.copy(selectedDeviceFilter = deviceId, excludedFeedDeviceIds = excluded) }
        }
    }

    fun toggleFeedDeviceFilter(deviceId: String) {
        val next = _state.value.excludedFeedDeviceIds.toMutableSet()
        if (!next.add(deviceId)) next.remove(deviceId)
        if (next.isEmpty()) {
            prefs.edit().remove("excluded_feed_devices").apply()
        } else {
            prefs.edit().putStringSet("excluded_feed_devices", HashSet(next)).apply()
        }
        val active = _state.value.hostDevices.map { it.id }.filter { it !in next }
        _state.update {
            it.copy(
                excludedFeedDeviceIds = next,
                selectedDeviceFilter = active.singleOrNull(),
            )
        }
    }

    fun selectAllFeedDevices() {
        prefs.edit().remove("excluded_feed_devices").apply()
        _state.update { it.copy(excludedFeedDeviceIds = emptySet(), selectedDeviceFilter = null) }
    }

    fun openChat(route: ChatRoute) {
        _state.update {
            it.copy(
                selectedTab = MainTab.CHATS,
                activeChatRoute = route,
                activeTopicRoute = null,
            )
        }
        rebuildActiveDrawer()
        rebuildActiveTimeline()
        syncActiveChatWatch()

        // Composer metadata may require a remote round trip. Disk history and
        // the visible page must not wait behind it.
        scope.launch { fetchComposerMeta(route.deviceId, route.agentId) }
        scope.launch {
            if (route.scope == ChatViewScope.ALL_SESSIONS) {
                val agentChats = indexByDevice[route.deviceId].orEmpty()
                    .filter { it.kind == "chat" && it.agentId == route.agentId }
                var loadedFromDisk = false
                for (chat in agentChats) {
                    val key = chatKey(route.deviceId, chat.id, chat.isPrivate)
                    if (chatRecordsByKey[key].isNullOrEmpty()) {
                        val cached = db.loadAllRecords("chat:$key")
                        if (cached.isNotEmpty()) {
                            chatRecordsByKey[key] = cached
                            loadedFromDisk = true
                        }
                    }
                }
                if (loadedFromDisk) rebuildActiveTimeline()
                refreshAgentSessions(route.deviceId, route.agentId, showLoading = !loadedFromDisk && agentChats.isNotEmpty())
            } else {
                val cid = route.chatId
                if (cid != null) {
                    val key = chatKey(route.deviceId, cid, route.isPrivate)
                    if (chatRecordsByKey[key].isNullOrEmpty()) {
                        val cached = db.loadAllRecords("chat:$key")
                        if (cached.isNotEmpty()) {
                            chatRecordsByKey[key] = cached
                            rebuildActiveTimeline()
                        }
                    }
                    refreshChat(route.deviceId, cid, route.isPrivate, showLoading = chatRecordsByKey[key].isNullOrEmpty())
                }
            }
            route.initialTopicId?.takeIf { it.isNotEmpty() }?.let { tid ->
                val targetCid = route.chatId ?: _state.value.activeDrawer.activeTopics.firstOrNull { it.id == tid }?.chatId
                if (!targetCid.isNullOrEmpty()) {
                    openTopic(TopicRoute(route.deviceId, route.agentId, targetCid, route.isPrivate, tid))
                }
            }
        }
    }

    fun closeChat() {
        _state.update { it.copy(activeChatRoute = null, activeTopicRoute = null) }
        syncActiveChatWatch()
    }

    fun openTopic(route: TopicRoute) {
        _state.update { it.copy(selectedTab = MainTab.CHATS, activeTopicRoute = route) }
        rebuildActiveDrawer()
        rebuildActiveTimeline()
        syncActiveChatWatch()
        scope.launch { fetchComposerMeta(route.deviceId, route.agentId) }
        scope.launch {
            val key = chatKey(route.deviceId, route.chatId, route.isPrivate)
            if (chatRecordsByKey[key].isNullOrEmpty()) {
                val cached = db.loadAllRecords("chat:$key")
                if (cached.isNotEmpty()) {
                    chatRecordsByKey[key] = cached
                    rebuildActiveTimeline()
                }
            }
            val hasRuns = chatRecordsByKey[key].orEmpty().any { it.kind == "run" && it.sessionId == route.topicId }
            refreshTopic(route.deviceId, route.chatId, route.isPrivate, route.topicId, showLoading = !hasRuns)
        }
    }

    fun closeTopic() {
        _state.update { it.copy(activeTopicRoute = null) }
        rebuildActiveDrawer()
        rebuildActiveTimeline()
        syncActiveChatWatch()
    }

    private fun syncActiveChatWatch() {
        val topicRoute = _state.value.activeTopicRoute
        val chatRoute = _state.value.activeChatRoute
        val targetDevice = topicRoute?.deviceId ?: chatRoute?.deviceId
        val targetChat = topicRoute?.chatId ?: chatRoute?.chatId
        if (targetDevice != null && !targetChat.isNullOrEmpty()) {
            LeverBridge.watchChat(targetDevice, targetChat, "")
        } else {
            LeverBridge.watchChat("", "", "")
        }
    }

    fun refreshAgentSessions(deviceId: String, agentId: String, showLoading: Boolean = false) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val loadKey = "agent:$deviceId:$agentId"
        scope.launch {
            if (showLoading) _state.update { it.copy(loadingChatKeys = it.loadingChatKeys + loadKey) }
            runCatching {
                val path = "$space/nodes/$deviceId/agents/${enc(agentId)}/topics?limit=30&before=0&steps=lazy&includeMain=1"
                val resp = LeverBridge.requestWithSource<PeerAgentTopicsPage>("GET", path)
                if (revision != workspaceRevision) return@runCatching
                val page = resp.value
                val privateByChatId = indexByDevice[deviceId].orEmpty()
                    .filter { it.kind == "chat" && it.agentId == agentId }
                    .associate { it.id to it.isPrivate }
                val chatTitleById = page.chats.orEmpty().associate { it.id to it.title }
                val replyCountBySession = page.entries.orEmpty()
                    .mapNotNull { e ->
                        val sid = e.sessionId?.takeIf { it.isNotEmpty() } ?: return@mapNotNull null
                        val cnt = e.replyCount ?: return@mapNotNull null
                        sid to (cnt + 1)
                    }
                    .toMap()
                val recordsByChat = mutableMapOf<String, MutableList<ArchiveRecord>>()
                for (ch in page.chats.orEmpty()) {
                    recordsByChat.getOrPut(ch.id) { mutableListOf() }.add(ch.toRecord())
                }
                for (sess in page.sessions.orEmpty()) {
                    var rec = sess.toRecord()
                    if (rec.type == "main" && rec.title.isNullOrBlank()) {
                        val fallback = chatTitleById[sess.chatId]
                        if (!fallback.isNullOrBlank()) rec = rec.copy(title = fallback)
                    }
                    replyCountBySession[sess.id]?.let { rc ->
                        rec = rec.copy(replyCount = maxOf(rec.replyCount ?: 0, rc))
                    }
                    recordsByChat.getOrPut(sess.chatId) { mutableListOf() }.add(rec)
                }
                val seenRuns = mutableSetOf<String>()
                for (run in page.runs.orEmpty()) {
                    if (seenRuns.add(run.id)) {
                        recordsByChat.getOrPut(run.chatId) { mutableListOf() }.add(run.toRecord(page.delegations))
                    }
                }
                for (previewList in page.topicPreviews.orEmpty().values) {
                    for (run in previewList) {
                        if (seenRuns.add(run.id)) {
                            recordsByChat.getOrPut(run.chatId) { mutableListOf() }.add(run.toRecord(page.delegations))
                        }
                    }
                }
                for (req in page.requests.orEmpty()) {
                    recordsByChat.getOrPut(req.chatId) { mutableListOf() }.add(req.toRecord())
                }
                for ((cid, incoming) in recordsByChat) {
                    if (cid.isEmpty()) continue
                    val key = chatKey(deviceId, cid, privateByChatId[cid] == true)
                    val merged = mergeChatRecords(chatRecordsByKey[key].orEmpty(), incoming)
                    chatRecordsByKey[key] = merged
                    db.upsertRecords("chat:$key", incoming)
                }
                for (comp in page.comparisons.orEmpty()) {
                    if (comp.chatId.isEmpty()) continue
                    val key = chatKey(deviceId, comp.chatId, privateByChatId[comp.chatId] == true)
                    val existing = comparisonsByKey[key].orEmpty().filterNot { it.id == comp.id }
                    comparisonsByKey[key] = existing + comp
                }
                rebuildActiveDrawer()
                rebuildActiveTimeline()
            }
            _state.update { it.copy(loadingChatKeys = it.loadingChatKeys - loadKey) }
        }
    }

    fun refreshChat(deviceId: String, chatId: String, isPrivate: Boolean, showLoading: Boolean = false) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val key = chatKey(deviceId, chatId, isPrivate)
        scope.launch {
            if (showLoading) _state.update { it.copy(loadingChatKeys = it.loadingChatKeys + key) }
            runCatching {
                val existing = chatRecordsByKey[key].orEmpty()
                val afterSeq = computeDeltaAfterSequence(existing, sessionId = null)
                val afterParam = if (afterSeq > 0L) "&after=$afterSeq" else ""
                val path = "$space/nodes/$deviceId/chats/${enc(chatId)}?limit=30&before=0&steps=lazy$afterParam"
                val resp = LeverBridge.requestWithSource<PeerHistory>("GET", path)
                if (revision != workspaceRevision) return@runCatching
                val incoming = resp.value.toRecords()
                val merged = mergeChatRecords(existing, incoming)
                chatRecordsByKey[key] = merged
                resp.value.delegations?.let { incomingDel ->
                    if (chatDelegationsByKey[key] != incomingDel) {
                        chatDelegationsByKey[key] = incomingDel
                        rebuildProjections()
                    }
                }
                queuedRunsByKey[key] = resp.value.toQueuedRecords()
                comparisonsByKey[key] = resp.value.comparisons.orEmpty()
                resp.value.nextBefore?.let { nextBeforeMain[key] = it }
                _state.update {
                    it.copy(hasMoreMainByKey = it.hasMoreMainByKey + (key to (resp.value.hasMore == true)))
                }
                val incomingKeys = incoming.mapTo(HashSet(incoming.size)) { "${it.kind}:${it.id}" }
                db.upsertRecords("chat:$key", merged.filter { "${it.kind}:${it.id}" in incomingKeys })
                if (revision != workspaceRevision) return@runCatching
                rebuildActiveTimeline()
                if (_state.value.showsConversation(key)) {
                    markSessionReadIfNeeded(deviceId, merged.firstOrNull { it.kind == "session" && it.type == "main" })
                }
            }
            _state.update { it.copy(loadingChatKeys = it.loadingChatKeys - key) }
        }
    }

    fun loadOlderMain(deviceId: String, chatId: String, isPrivate: Boolean) {
        val space = _state.value.spacePath ?: return
        val key = chatKey(deviceId, chatId, isPrivate)
        val before = nextBeforeMain[key] ?: _state.value.activeTimeline.oldestMainSequence ?: return
        if (key in _state.value.loadingOlderKeys) return
        scope.launch {
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys + key) }
            runCatching {
                val path = "$space/nodes/$deviceId/chats/${enc(chatId)}?limit=30&before=$before&steps=lazy"
                val resp = LeverBridge.request<PeerHistory>("GET", path)
                val merged = mergeChatRecords(chatRecordsByKey[key].orEmpty(), resp.valueOrSelf().toRecords())
                chatRecordsByKey[key] = merged
                resp.nextBefore?.let { nextBeforeMain[key] = it }
                _state.update {
                    it.copy(hasMoreMainByKey = it.hasMoreMainByKey + (key to (resp.hasMore == true)))
                }
                db.upsertRecords("chat:$key", resp.toRecords())
                rebuildActiveTimeline()
            }
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys - key) }
        }
    }

    fun refreshTopic(deviceId: String, chatId: String, isPrivate: Boolean, topicId: String, showLoading: Boolean = false) {
        val space = _state.value.spacePath ?: return
        val cKey = chatKey(deviceId, chatId, isPrivate)
        val tKey = "$cKey|$topicId"
        scope.launch {
            fetchTopicOnce(space, deviceId, cKey, tKey, topicId, showLoading)
        }
    }

    fun retryTopic(deviceId: String, chatId: String, isPrivate: Boolean, topicId: String) {
        if (!_state.value.isPaired) return
        val cKey = chatKey(deviceId, chatId, isPrivate)
        val tKey = "$cKey|$topicId"
        val rev = workspaceRevision
        scope.launch {
            runCatching { LeverBridge.prepareReconnect(true) }
            if (rev != workspaceRevision) return@launch
            val space = _state.value.spacePath
            if (space == null) {
                refreshAll(silent = true, forceReconnect = false)
                return@launch
            }
            val ok = fetchTopicOnce(space, deviceId, cKey, tKey, topicId, showLoading = true)
            if (rev != workspaceRevision) return@launch
            if (!ok) {
                val refreshed = runCatching {
                    LeverBridge.request<List<DeviceInfo>>("GET", "$space/devices")
                }.getOrNull()
                if (refreshed != null && rev == workspaceRevision) {
                    db.saveKV("devices", refreshed)
                    _state.update { it.copy(devices = refreshed) }
                    syncActiveChatWatch()
                    fetchTopicOnce(space, deviceId, cKey, tKey, topicId, showLoading = true)
                }
            } else if (_state.value.hostDevices.firstOrNull { it.id == deviceId }?.online != true) {
                refreshAll(silent = true)
            }
        }
    }

    private suspend fun fetchTopicOnce(
        space: String,
        deviceId: String,
        cKey: String,
        tKey: String,
        topicId: String,
        showLoading: Boolean,
    ): Boolean {
        val revision = workspaceRevision
        _state.update {
            it.copy(
                loadingChatKeys = if (showLoading) it.loadingChatKeys + tKey else it.loadingChatKeys,
                topicErrorByKey = it.topicErrorByKey - tKey,
            )
        }
        val ok = runCatching {
            val existing = chatRecordsByKey[cKey].orEmpty()
            val afterSeq = computeDeltaAfterSequence(existing, sessionId = topicId)
            val afterParam = if (afterSeq > 0L) "&after=$afterSeq" else ""
            val path = "$space/nodes/$deviceId/sessions/${enc(topicId)}/runs?limit=30&before=0&steps=lazy$afterParam"
            val resp = LeverBridge.request<PeerHistory>("GET", path)
            if (revision != workspaceRevision) return@runCatching false
            val incoming = resp.toRecords()
            val merged = mergeChatRecords(existing, incoming)
            chatRecordsByKey[cKey] = merged
            resp.nextBefore?.let { nextBeforeTopic[tKey] = it }
            _state.update {
                it.copy(hasMoreTopicByKey = it.hasMoreTopicByKey + (tKey to (resp.hasMore == true)))
            }
            val incomingKeys = incoming.mapTo(HashSet(incoming.size)) { "${it.kind}:${it.id}" }
            db.upsertRecords("chat:$cKey", merged.filter { "${it.kind}:${it.id}" in incomingKeys })
            if (revision != workspaceRevision) return@runCatching false
            rebuildActiveTimeline()
            if (_state.value.showsConversation(cKey, topicId)) {
                markSessionReadIfNeeded(deviceId, resp.session?.toRecord())
            }
            true
        }.onFailure { err ->
            if (revision != workspaceRevision) return@onFailure
            val message = err.message?.takeIf { it.isNotBlank() } ?: L("连接失败", "Connection failed")
            _state.update { it.copy(topicErrorByKey = it.topicErrorByKey + (tKey to message)) }
        }.getOrDefault(false)
        _state.update { it.copy(loadingChatKeys = it.loadingChatKeys - tKey) }
        return ok
    }

    fun loadOlderTopic(deviceId: String, chatId: String, isPrivate: Boolean, topicId: String) {
        val space = _state.value.spacePath ?: return
        val cKey = chatKey(deviceId, chatId, isPrivate)
        val tKey = "$cKey|$topicId"
        val before = nextBeforeTopic[tKey] ?: return
        if (tKey in _state.value.loadingOlderKeys) return
        scope.launch {
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys + tKey) }
            runCatching {
                val path = "$space/nodes/$deviceId/sessions/${enc(topicId)}/runs?limit=30&before=$before&steps=lazy"
                val resp = LeverBridge.request<PeerHistory>("GET", path)
                chatRecordsByKey[cKey] = mergeChatRecords(chatRecordsByKey[cKey].orEmpty(), resp.toRecords())
                resp.nextBefore?.let { nextBeforeTopic[tKey] = it }
                _state.update { it.copy(hasMoreTopicByKey = it.hasMoreTopicByKey + (tKey to (resp.hasMore == true))) }
                rebuildActiveTimeline()
            }
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys - tKey) }
        }
    }

    suspend fun loadToolOutput(deviceId: String, runId: String, itemId: String): String? {
        val space = _state.value.spacePath ?: return null
        val path = "$space/nodes/$deviceId/runs/${Uri.encode(runId)}/details/${Uri.encode(itemId)}"
        return runCatching { LeverBridge.request<String>("GET", path) }.getOrNull()
    }

    fun loadRunSteps(deviceId: String, runId: String) {
        val space = _state.value.spacePath ?: return
        val key = "$deviceId:$runId"
        if (key in _state.value.loadingRunStepsKeys || _state.value.runStepsByKey.containsKey(key)) return
        scope.launch {
            _state.update { it.copy(loadingRunStepsKeys = it.loadingRunStepsKeys + key) }
            val cached = db.loadSteps(deviceId, runId)?.takeUnless { items -> items.any { it.status == "running" } }
            if (cached != null) {
                _state.update {
                    it.copy(
                        runStepsByKey = it.runStepsByKey + (key to cached),
                        loadingRunStepsKeys = it.loadingRunStepsKeys - key,
                    )
                }
                return@launch
            }
            runCatching {
                val run = LeverBridge.request<PeerHistory.Run>("GET", "$space/nodes/$deviceId/runs/${enc(runId)}")
                if (run.status != "completed") return@runCatching
                val items = run.items.orEmpty()
                db.saveSteps(deviceId, runId, items)
                _state.update { it.copy(runStepsByKey = it.runStepsByKey + (key to items)) }
            }
            _state.update { it.copy(loadingRunStepsKeys = it.loadingRunStepsKeys - key) }
        }
    }

    // MARK: - Composer, Send, Approvals & Run Controls

    fun modelRefreshUnavailableReason(deviceId: String): String? {
        val dev = _state.value.devices.firstOrNull { it.id == deviceId }
            ?: return L("该设备已不可用", "This device is no longer available")
        if (!dev.online) {
            return L("电脑当前离线，无法刷新模型列表", "Computer is offline and cannot refresh models")
        }
        val node = dev.node
        if (!hasNativeOwner(deviceId) || node == null) {
            return L("当前设备暂不支持远程刷新模型列表", "This device does not support remote model refresh yet")
        }
        if (!node.supportsModelRefresh) {
            return L("请升级电脑端 Lever 以支持远程刷新模型列表", "Update Lever Desktop on this computer to refresh models remotely")
        }
        return null
    }

    suspend fun fetchComposerMeta(deviceId: String, agentId: String, providerId: String? = null) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        if (agentId.isBlank()) return
        val q = if (!providerId.isNullOrBlank()) "?provider=${enc(providerId)}" else ""
        runCatching {
            val meta = LeverBridge.request<ComposerMeta>(
                "GET",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/composer$q",
            )
            if (revision != workspaceRevision) return
            _state.update {
                it.copy(
                    providersByDevice = if (meta.providers.isNotEmpty()) {
                        it.providersByDevice + (deviceId to meta.providers)
                    } else {
                        it.providersByDevice
                    },
                    starredModelsByDevice = it.starredModelsByDevice + (deviceId to meta.starredModels),
                    skillsByDevice = it.skillsByDevice + (deviceId to meta.skills),
                )
            }
        }
    }

    suspend fun refreshComposerModels(
        deviceId: String,
        agentId: String,
        providerId: String? = null,
    ): Result<ComposerMeta> {
        val space = _state.value.spacePath
            ?: return Result.failure(LeverCoreException.Message(L("尚未连接工作区", "Workspace not connected")))
        modelRefreshUnavailableReason(deviceId)?.let { reason ->
            return Result.failure(LeverCoreException.Message(reason))
        }
        if (agentId.isBlank()) {
            return Result.failure(LeverCoreException.Message(L("未找到目标 Agent", "Target agent not found")))
        }
        val qs = buildString {
            append("?refresh=true")
            if (!providerId.isNullOrBlank()) {
                append("&provider=").append(enc(providerId))
            }
        }
        return runCatching {
            val meta = LeverBridge.request<ComposerMeta>(
                "GET",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/composer$qs",
            )
            _state.update {
                it.copy(
                    providersByDevice = if (meta.providers.isNotEmpty()) {
                        it.providersByDevice + (deviceId to meta.providers)
                    } else {
                        it.providersByDevice
                    },
                    starredModelsByDevice = it.starredModelsByDevice + (deviceId to meta.starredModels),
                    skillsByDevice = it.skillsByDevice + (deviceId to meta.skills),
                )
            }
            meta
        }
    }

    fun saveDraft(key: String, draft: ComposerDraft) {
        val next = _state.value.composerDrafts.toMutableMap()
        if (draft.hasInput) next[key] = draft.copy(updatedAt = System.currentTimeMillis() / 1000.0)
        else next.remove(key)
        _state.update { it.copy(composerDrafts = next) }
        scope.launch { db.saveKV("composer_drafts", next) }
        rebuildProjections()
    }

    private fun hasNativeOwner(deviceId: String): Boolean {
        val node = _state.value.devices.firstOrNull { it.id == deviceId }?.node ?: return false
        return node.supportsChat && node.accessLevel in setOf("chat", "workspace", "admin")
    }

    suspend fun uploadAttachment(deviceId: String, chatId: String?, agentId: String?, fileName: String, bytes: ByteArray): Result<AttachmentRef> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接工作区", "Workspace not connected")))
        val cleanChatId = chatId?.trim().orEmpty()
        val cleanAgentId = agentId?.trim().orEmpty()
        return try {
            val b64 = Base64.encodeToString(bytes, Base64.NO_WRAP)
            val body = AttachmentUploadRequest(
                chatId = cleanChatId.ifEmpty { null },
                agentId = if (cleanChatId.isEmpty()) cleanAgentId.ifEmpty { null } else null,
                name = fileName,
                data = b64,
            )
            val path = when {
                hasNativeOwner(deviceId) && cleanChatId.isNotEmpty() ->
                    "$space/nodes/$deviceId/chats/${enc(cleanChatId)}/attachments"
                hasNativeOwner(deviceId) && cleanAgentId.isNotEmpty() ->
                    "$space/nodes/$deviceId/agents/${enc(cleanAgentId)}/attachments"
                else ->
                    "$space/attachments/$deviceId"
            }
            Result.success(LeverBridge.requestTyped<AttachmentUploadRequest, AttachmentRef>("POST", path, body))
        } catch (ce: CancellationException) {
            throw ce
        } catch (t: Throwable) {
            Result.failure(t)
        }
    }

    suspend fun uploadAttachmentFile(
        deviceId: String,
        chatId: String?,
        agentId: String?,
        fileName: String,
        filePath: String,
        fileSize: Long,
        onProgress: (Float) -> Unit,
    ): Result<AttachmentRef> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接工作区", "Workspace not connected")))
        val cleanChatId = chatId?.trim().orEmpty()
        val cleanAgentId = agentId?.trim().orEmpty()
        if (!hasNativeOwner(deviceId)) {
            if (fileSize > AttachmentLimits.MAX_OFFLINE_BYTES) {
                return Result.failure(LeverCoreException.Message(L("目标设备当前离线，超过 20 MB 的视频或文件需等设备在线后发送", "Target device is offline. Videos or files over 20 MB require the device to be online.")))
            }
            return try {
                val bytes = withContext(Dispatchers.IO) { File(filePath).readBytes() }
                uploadAttachment(deviceId, cleanChatId.ifEmpty { null }, cleanAgentId.ifEmpty { null }, fileName, bytes).also {
                    if (it.isSuccess) onProgress(1f)
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                Result.failure(t)
            }
        }

        val transferId = UUID.randomUUID().toString().lowercase()
        return try {
            coroutineScope {
                val progressJob = launch {
                    LeverBridge.events.collect { event ->
                        if (event.kind != "transfer.progress") return@collect
                        val prog = runCatching {
                            LeverJson.decodeFromString(TransferProgressEvent.serializer(), event.payload)
                        }.getOrNull() ?: return@collect
                        if (prog.transferId == transferId && prog.direction == "upload") {
                            val total = if (prog.total > 0) prog.total else fileSize
                            val frac = if (total > 0) (prog.done.toFloat() / total.toFloat()).coerceIn(0f, 1f) else 0f
                            onProgress(frac)
                        }
                    }
                }
                try {
                    val ref = LeverBridge.uploadAttachmentFile(
                        transferId = transferId,
                        deviceId = deviceId,
                        chatId = cleanChatId,
                        agentId = if (cleanChatId.isEmpty()) cleanAgentId else "",
                        fileName = fileName,
                        filePath = filePath,
                    )
                    onProgress(1f)
                    Result.success(ref)
                } finally {
                    progressJob.cancel()
                }
            }
        } catch (ce: CancellationException) {
            throw ce
        } catch (e: LeverCoreException.Http) {
            val mapped = when {
                e.status == 503 && fileSize > AttachmentLimits.MAX_OFFLINE_BYTES ->
                    LeverCoreException.Message(L("目标设备当前离线，超过 20 MB 的视频或文件需等设备在线后发送", "Target device is offline. Videos or files over 20 MB require the device to be online."))
                e.status == 426 ->
                    LeverCoreException.Message(L("目标桌面端版本过旧，请升级后再上传超过 20 MB 的文件", "Desktop Lever is outdated. Update it to upload files over 20 MB."))
                else -> e
            }
            Result.failure(mapped)
        } catch (t: Throwable) {
            Result.failure(t)
        }
    }

    fun deleteAttachment(deviceId: String, attachmentId: String) {
        val space = _state.value.spacePath ?: return
        if (!hasNativeOwner(deviceId) || attachmentId.isBlank()) return
        scope.launch {
            runCatching {
                LeverBridge.requestVoid("DELETE", "$space/nodes/$deviceId/attachments/${enc(attachmentId)}")
            }
        }
    }

    fun agentsForProject(deviceId: String, projectId: String): List<ArchiveRecord> =
        indexByDevice[deviceId].orEmpty().filter {
            it.kind == "agent" && it.archived != true && it.projectId == projectId
        }

    fun sendMessage(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Boolean,
        mode: SendTargetMode,
        text: String,
        attachments: List<AttachmentRef> = emptyList(),
        references: List<MessageReference> = emptyList(),
        quote: MessageQuote? = null,
        selection: ModelSelection? = null,
        delivery: String? = null,
        steerRunId: String? = null,
        replaceRunId: String? = null,
        onSent: ((chatId: String?, topicId: String?) -> Unit)? = null,
        onError: (() -> Unit)? = null,
    ) {
        val space = _state.value.spacePath ?: return
        val fingerprint = "$deviceId|${chatId.orEmpty()}|$mode|${text.trim()}|${attachments.joinToString(",") { it.id }}"
        val cmdId = failedSendCommandIds[fingerprint] ?: UUID.randomUUID().toString().lowercase()
        val existingChatKey = chatId?.takeIf { it.isNotEmpty() }?.let { chatKey(deviceId, it, isPrivate) }
        val existingRecords = existingChatKey?.let { chatRecordsByKey[it] }.orEmpty()
        val existingQueued = existingChatKey?.let { queuedRunsByKey[it] }.orEmpty()
        val excludedRunIds = buildSet {
            for (rec in existingRecords) {
                if (rec.kind == "run") {
                    add(rec.id)
                    rec.items.orEmpty().forEach { item ->
                        if (item.kind == "user" && item.id.isNotEmpty()) add(item.id)
                    }
                }
            }
            existingQueued.forEach { add(it.id) }
        }
        val excludedSessionIds = buildSet {
            existingRecords.forEach { if (it.kind == "session" && it.type == "topic") add(it.id) }
            indexByDevice[deviceId].orEmpty().forEach { rec ->
                if (rec.kind == "session" && rec.type == "topic" && (chatId == null || rec.chatId == chatId)) {
                    add(rec.id)
                }
            }
        }
        if (replaceRunId == null) {
            val pending = PendingSend(
                localId = cmdId,
                deviceId = deviceId,
                agentId = agentId,
                chatId = chatId,
                isPrivate = isPrivate,
                mode = mode,
                text = text.trim(),
                attachments = attachments,
                selection = selection,
                excludedRunIds = excludedRunIds,
                excludedSessionIds = excludedSessionIds,
            )
            pendingSends.add(pending)
            rebuildActiveTimeline()
        }

        val operation = when (mode) {
            SendTargetMode.Main -> "main"
            SendTargetMode.NewTopic -> "topic"
            is SendTargetMode.TopicReply -> "reply"
        }
        val sessionId = when (mode) {
            is SendTargetMode.TopicReply -> mode.topicId
            SendTargetMode.Main -> _state.value.activeTimeline.mainSession?.id
            SendTargetMode.NewTopic -> null
        }

        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = cmdId,
            kind = "send",
            deviceId = deviceId,
            agentId = if (chatId.isNullOrEmpty()) agentId else null,
            chatId = chatId,
            sessionId = sessionId,
            operation = operation,
            delivery = delivery,
            steerRunId = steerRunId,
            replaceRunId = replaceRunId,
            text = text,
            selection = selection,
            attachmentIds = attachments.map { it.id }.takeIf { it.isNotEmpty() },
            references = references.takeIf { it.isNotEmpty() },
            quote = quote,
        )

        scope.launch {
            runCatching {
                val item = submitCommand(intent, space)
                failedSendCommandIds.remove(fingerprint)
                val resolvedChatId = item.receipt.chatId ?: chatId
                val createdTopicId = item.receipt.sessionId?.takeIf { it.isNotEmpty() }
                pendingSends.removeAll { it.localId == cmdId }
                if (resolvedChatId != null && _state.value.activeChatRoute?.chatId == null) {
                    _state.update { st ->
                        st.copy(activeChatRoute = st.activeChatRoute?.copy(chatId = resolvedChatId))
                    }
                    syncActiveChatWatch()
                }
                if (mode == SendTargetMode.NewTopic || onSent != null) {
                    onSent?.invoke(resolvedChatId, createdTopicId)
                }
                if (mode is SendTargetMode.TopicReply && resolvedChatId != null) {
                    refreshTopic(deviceId, resolvedChatId, isPrivate, mode.topicId)
                } else if (resolvedChatId != null) {
                    refreshChat(deviceId, resolvedChatId, isPrivate)
                }
                if (_state.value.activeChatRoute?.scope == ChatViewScope.ALL_SESSIONS) {
                    refreshAgentSessions(deviceId, agentId)
                }
                scheduleTargetedIndexSync(deviceId, 250L)
            }.onFailure { err ->
                if (isDefinitiveRejection(err)) {
                    failedSendCommandIds.remove(fingerprint)
                } else {
                    // Reuse the same commandId on manual retry so host-side
                    // deduplication guarantees zero duplicate messages.
                    failedSendCommandIds[fingerprint] = cmdId
                }
                pendingSends.removeAll { it.localId == cmdId }
                rebuildActiveTimeline()
                onError?.invoke()
                showBanner(err.message ?: L("发送失败", "Failed to send"))
            }
        }
    }

    fun refreshChatDelegations(deviceId: String, chatId: String, isPrivate: Boolean) {
        val space = _state.value.spacePath ?: return
        if (deviceId.isBlank() || chatId.isBlank()) return
        val rev = workspaceRevision
        val key = chatKey(deviceId, chatId, isPrivate)
        scope.launch {
            runCatching {
                val del = LeverBridge.request<ChatDelegationsSpec>(
                    "GET",
                    "$space/nodes/$deviceId/chats/${enc(chatId)}/delegations",
                )
                if (rev != workspaceRevision) return@runCatching
                if (chatDelegationsByKey[key] != del) {
                    chatDelegationsByKey[key] = del
                    rebuildProjections()
                }
            }
        }
    }

    fun refreshMasterChatDelegationsIfNeeded() {
        val st = _state.value
        if (!st.isPaired || st.spacePath == null) return
        val masterRow = MasterAgentIdentity.findMasterRow(st.feedRows) ?: return
        if (!masterRow.device.online || masterRow.device.draining || masterRow.device.node?.supportsDelegation != true) return
        val (resolvedChatId, resolvedPrivate) = resolveNewTopicDestination(
            deviceId = masterRow.device.id,
            agentId = masterRow.agentId,
            currentChatId = masterRow.latestChat?.id.orEmpty(),
            currentIsPrivate = masterRow.isPrivate,
        )
        val cid = resolvedChatId?.takeIf { it.isNotEmpty() } ?: masterRow.latestChat?.id ?: return
        refreshChatDelegations(masterRow.device.id, cid, resolvedPrivate)
    }

    fun answerRemoteDelegationRequest(
        parentDeviceId: String,
        chatId: String,
        isPrivate: Boolean,
        remoteRowId: String,
        requestId: String,
        answer: RequestAnswer,
        allowRun: Boolean = false,
        onResult: ((String?) -> Unit)? = null,
    ) {
        val space = _state.value.spacePath ?: run {
            onResult?.invoke(L("尚未连接工作区", "Workspace not connected"))
            return
        }
        scope.launch {
            val result = runCatching {
                val body = LeverJson.encodeToString(
                    buildJsonObject {
                        put("requestId", requestId)
                        put("answer", LeverJson.encodeToJsonElement(answer))
                        if (allowRun) put("allowRun", true)
                    },
                )
                LeverBridge.request<kotlinx.serialization.json.JsonObject>(
                    "POST",
                    "$space/nodes/$parentDeviceId/delegations/remote/${enc(remoteRowId)}/answer",
                    body,
                )
            }
            if (result.isSuccess) {
                refreshChatDelegations(parentDeviceId, chatId, isPrivate)
                onResult?.invoke(null)
            } else {
                onResult?.invoke(result.exceptionOrNull()?.message ?: L("操作失败", "Action failed"))
            }
        }
    }

    fun answerRequest(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        request: ArchiveRecord,
        answer: RequestAnswer? = null,
        allowRun: Boolean = false,
        onResult: ((String?) -> Unit)? = null,
    ) {
        val space = _state.value.spacePath ?: run {
            onResult?.invoke(L("尚未连接工作区", "Workspace not connected"))
            return
        }
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = if (allowRun) "allow_run" else "answer",
            deviceId = deviceId,
            chatId = chatId,
            sessionId = request.sessionId,
            runId = if (allowRun) request.runId else null,
            requestId = if (allowRun) null else request.id,
            allowApprovals = if (allowRun) true else null,
            answer = if (allowRun) null else answer,
        )
        scope.launch {
            runCatching { submitCommand(intent, space) }.onFailure {
                val message = it.message ?: L("提交失败", "Submission failed")
                if (onResult != null) onResult(message) else showBanner(message)
                refreshAll(silent = true)
                return@launch
            }
            onResult?.invoke(null)
            if (allowRun) {
                removeOverviewRequests(deviceId, runId = request.runId)
            } else {
                removeOverviewRequests(deviceId, requestId = request.id)
            }
            rebuildProjections()
            showBanner(if (allowRun) L("已允许本轮后续审批", "Approved remaining requests in this run") else L("已提交响应", "Response submitted"))
            val tid = _state.value.activeTopicRoute?.topicId
            if (tid != null && tid == request.sessionId) {
                refreshTopic(deviceId, chatId, isPrivate, tid)
            } else {
                refreshChat(deviceId, chatId, isPrivate)
            }
            refreshAll(silent = true)
        }
    }

    fun sendRunAction(kind: String, deviceId: String, chatId: String, isPrivate: Boolean, runId: String) {
        val space = _state.value.spacePath ?: return
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = kind,
            deviceId = deviceId,
            chatId = chatId,
            runId = runId,
        )
        scope.launch {
            runCatching {
                submitCommand(intent, space)
                val tid = _state.value.activeTopicRoute?.topicId
                if (tid != null) refreshTopic(deviceId, chatId, isPrivate, tid)
                else refreshChat(deviceId, chatId, isPrivate)
                refreshAll(silent = true)
            }.onFailure { showBanner(it.message ?: L("操作失败", "Action failed")) }
        }
    }

    suspend fun fetchRunPendingRequests(
        deviceId: String,
        chatId: String,
        sessionId: String?,
        isTopic: Boolean,
        runId: String,
    ): List<ArchiveRecord> {
        val space = _state.value.spacePath ?: return emptyList()
        val path = if (isTopic && !sessionId.isNullOrBlank()) {
            "$space/nodes/${enc(deviceId)}/sessions/${enc(sessionId)}/runs?limit=30&before=0&steps=lazy"
        } else {
            "$space/nodes/${enc(deviceId)}/chats/${enc(chatId)}?limit=30&before=0&steps=lazy"
        }
        return runCatching {
            val resp = LeverBridge.request<PeerHistory>("GET", path)
            resp.toRecords().filter {
                it.kind == "request" &&
                    it.status == "pending" &&
                    (runId.isBlank() || it.runId == runId)
            }
        }.getOrDefault(emptyList())
    }

    fun cancelRequestTimeout(deviceId: String, chatId: String, isPrivate: Boolean, request: ArchiveRecord) {
        val space = _state.value.spacePath ?: return
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = "cancel_request_timeout",
            deviceId = deviceId,
            chatId = chatId,
            sessionId = request.sessionId,
            requestId = request.id,
        )
        scope.launch {
            runCatching {
                submitCommand(intent, space)
                val list = overviewRequestsByDevice[deviceId]?.toMutableList()
                if (list != null) {
                    val idx = list.indexOfFirst { it.id == request.id }
                    if (idx >= 0) {
                        list[idx] = list[idx].copy(expiresAt = null)
                        overviewRequestsByDevice[deviceId] = list
                        rebuildProjections()
                    }
                }
                showBanner(L("已取消自动超时", "Timeout paused"))
                val tid = _state.value.activeTopicRoute?.topicId
                if (tid != null && tid == request.sessionId) refreshTopic(deviceId, chatId, isPrivate, tid)
                else refreshChat(deviceId, chatId, isPrivate)
            }.onFailure { showBanner(it.message ?: L("取消超时失败", "Failed to cancel timeout")) }
        }
    }

    fun setRunPermission(deviceId: String, chatId: String, isPrivate: Boolean, runId: String, permission: String) {
        val space = _state.value.spacePath ?: return
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = "set_permission",
            deviceId = deviceId,
            chatId = chatId,
            runId = runId,
            permission = permission,
        )
        scope.launch {
            runCatching {
                submitCommand(intent, space)
                showBanner(L("已切换本轮审批模式", "Updated active run permission"))
                val tid = _state.value.activeTopicRoute?.topicId
                if (tid != null) refreshTopic(deviceId, chatId, isPrivate, tid)
                else refreshChat(deviceId, chatId, isPrivate)
            }.onFailure { showBanner(it.message ?: L("切换权限失败", "Failed to switch permission")) }
        }
    }

    fun toggleStarredModel(deviceId: String, providerId: String, modelId: String) {
        val space = _state.value.spacePath ?: return
        if (providerId.isBlank() || modelId.isBlank()) return
        val currentMap = _state.value.starredModelsByDevice[deviceId].orEmpty().toMutableMap()
        val list = currentMap[providerId].orEmpty().toMutableList()
        if (modelId in list) list.remove(modelId) else list.add(0, modelId)
        if (list.isEmpty()) currentMap.remove(providerId) else currentMap[providerId] = list
        val updated = currentMap.toMap()
        _state.update { it.copy(starredModelsByDevice = it.starredModelsByDevice + (deviceId to updated)) }
        scope.launch {
            runCatching {
                val body = LeverJson.encodeToString(updated)
                LeverBridge.requestVoid("PUT", "$space/nodes/${enc(deviceId)}/settings/starred-models", body)
            }.onFailure {
                showBanner(it.message ?: L("更新星标模型失败", "Failed to save starred model"))
            }
        }
    }

    fun sendQueueAction(operation: String, deviceId: String, chatId: String, isPrivate: Boolean, runId: String) {
        val space = _state.value.spacePath ?: return
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = "queue_action",
            deviceId = deviceId,
            chatId = chatId,
            runId = runId,
            operation = operation,
        )
        scope.launch {
            runCatching {
                submitCommand(intent, space)
                showBanner(if (operation == "steer") L("已插队发送", "Sent ahead of queue") else L("已更新排队消息", "Queued message updated"))
                val tid = _state.value.activeTopicRoute?.topicId
                if (tid != null) refreshTopic(deviceId, chatId, isPrivate, tid)
                else refreshChat(deviceId, chatId, isPrivate)
            }.onFailure { showBanner(it.message ?: L("排队操作失败", "Queue action failed")) }
        }
    }

    fun resumeSessionQueue(deviceId: String, chatId: String, isPrivate: Boolean, sessionId: String) {
        val space = _state.value.spacePath ?: return
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = "resume_queue",
            deviceId = deviceId,
            chatId = chatId,
            sessionId = sessionId,
        )
        scope.launch {
            runCatching {
                submitCommand(intent, space)
                showBanner(L("已恢复队列执行", "Queue resumed"))
                refreshAll(silent = true)
            }.onFailure { showBanner(it.message ?: L("恢复队列失败", "Failed to resume queue")) }
        }
    }

    private suspend fun submitCommand(intent: CommandIntent, space: String): InboxItem {
        val suffix = when (intent.kind) {
            "send" -> "messages"
            "answer" -> "requests/${enc(intent.requestId.orEmpty())}/answer"
            "cancel_request_timeout" -> "requests/${enc(intent.requestId.orEmpty())}/cancel-timeout"
            "allow_run" -> "runs/${enc(intent.runId.orEmpty())}/approvals"
            "set_permission" -> "runs/${enc(intent.runId.orEmpty())}/permission"
            "queue_action" -> "runs/${enc(intent.runId.orEmpty())}/queue"
            "stop" -> "runs/${enc(intent.runId.orEmpty())}/stop"
            "pause" -> "runs/${enc(intent.runId.orEmpty())}/pause"
            "retry" -> "runs/${enc(intent.runId.orEmpty())}/retry"
            "resume" -> "runs/${enc(intent.runId.orEmpty())}/resume"
            "resolve_unknown" -> "runs/${enc(intent.runId.orEmpty())}/resolve"
            "resume_queue" -> "sessions/${enc(intent.sessionId.orEmpty())}/queue/resume"
            else -> throw LeverCoreException.Message(L("此设备不支持该操作", "This device doesn't support this action"))
        }
        val base = "$space/nodes/${enc(intent.deviceId)}"
        val body = LeverJson.encodeToString(intent.toPeerCommandJson())
        return try {
            val receipt = LeverBridge.request<CommandReceipt>("POST", "$base/$suffix", body)
            InboxItem(intent, receipt)
        } catch (t: Throwable) {
            if (!shouldReconcileReceipt(t)) throw t
            val existing = runCatching {
                LeverBridge.request<CommandReceipt>("GET", "$base/commands/${enc(intent.id)}")
            }.getOrNull()
            if (existing != null) InboxItem(intent, existing) else throw t
        }
    }

    private fun shouldReconcileReceipt(t: Throwable): Boolean {
        if (isDefinitiveRejection(t)) return false
        if (t is LeverCoreException.Http && t.status == 503) return false
        return true
    }

    private fun isDefinitiveRejection(t: Throwable): Boolean =
        t is LeverCoreException.Http && t.status in 400..499 && t.status != 408 && t.status != 429

    // MARK: - Read, Clear, Pin & Agent Preferences

    private fun markSessionReadIfNeeded(deviceId: String, session: ArchiveRecord?) {
        val sid = session?.id ?: return
        val seq = session.unreadSequence ?: 0L
        if (seq <= 0L) return
        markSessionsRead(deviceId, listOf(ReadMark(sid, seq)))
    }

    fun markSessionsRead(deviceId: String, marks: List<ReadMark>) {
        if (marks.isEmpty() || !_state.value.isPaired) return
        for (m in marks) {
            val key = "$deviceId:${m.sessionId}"
            localReadCursors[key] = maxOf(localReadCursors[key] ?: 0L, m.sequence)
        }
        rebuildProjections()
        scope.launch {
            db.saveKV("local_read_cursors", localReadCursors.toMap())
            runCatching {
                val payload = LeverJson.encodeToString(
                    buildJsonObject {
                        put("items", LeverJson.encodeToJsonElement(marks))
                    },
                )
                LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/read", payload)
            }
        }
    }

    fun clearSessions(deviceId: String, marks: List<ClearMark>, readMarks: List<ReadMark> = emptyList()) {
        if (marks.isEmpty() || !_state.value.isPaired) return
        for (m in marks) {
            localClearedCursors["$deviceId:${m.sessionId}"] = m.sequence
        }
        if (readMarks.isNotEmpty()) markSessionsRead(deviceId, readMarks)
        rebuildProjections()
        scope.launch {
            db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
            runCatching {
                val payload = LeverJson.encodeToString(
                    buildJsonObject {
                        put("items", LeverJson.encodeToJsonElement(marks))
                    },
                )
                LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/cleared", payload)
            }
        }
    }

    fun restoreClearedSession(deviceId: String, sessionId: String, serverClearedSeq: Long) {
        if (!_state.value.isPaired) return
        val key = "$deviceId:$sessionId"
        localClearedCursors[key] = 0L
        localRestoreBase[key] = serverClearedSeq
        rebuildProjections()
        scope.launch {
            db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
            runCatching {
                val payload = LeverJson.encodeToString(
                    buildJsonObject {
                        put("items", LeverJson.encodeToJsonElement(listOf(ClearMark(sessionId, 0L))))
                    },
                )
                LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/cleared", payload)
            }
        }
    }

    fun togglePinTopic(deviceId: String, topicId: String, currentlyPinned: Boolean, serverPinnedAt: Long = 0L) {
        if (!_state.value.isPaired) return
        val nextPinnedAt = if (currentlyPinned) 0L else System.currentTimeMillis()
        localPinOverrides["$deviceId:$topicId"] = LocalPinOverride(nextPinnedAt, serverPinnedAt)
        rebuildProjections()
        scope.launch {
            runCatching {
                val payload = LeverJson.encodeToString(
                    buildJsonObject {
                        put("items", LeverJson.encodeToJsonElement(listOf(PinMark(topicId, nextPinnedAt))))
                    },
                )
                LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/pinned", payload)
            }
        }
    }

    fun togglePinAgent(agentRowId: String) {
        val next = _state.value.pinnedAgentKeys.toMutableSet()
        if (!next.add(agentRowId)) next.remove(agentRowId)
        prefs.edit().putStringSet("pinned_agents", HashSet(next)).apply()
        _state.update { it.copy(pinnedAgentKeys = next) }
        rebuildProjections()
    }

    fun hideAgent(agentRowId: String, name: String? = null) {
        if (agentRowId.isEmpty() || agentRowId in _state.value.hiddenAgentKeys) return
        val next = _state.value.hiddenAgentKeys.toMutableSet()
        next.add(agentRowId)
        prefs.edit().putStringSet("hidden_agents", HashSet(next)).apply()
        _state.update { it.copy(hiddenAgentKeys = next) }
        if (!name.isNullOrBlank()) {
            showBanner(L("已在本设备隐藏「$name」", "Hidden \"$name\" on this device"))
        } else {
            showBanner(L("已在本设备隐藏该 Agent", "Hidden agent on this device"))
        }
    }

    fun unhideAgent(agentRowId: String) {
        if (agentRowId !in _state.value.hiddenAgentKeys) return
        val next = _state.value.hiddenAgentKeys.toMutableSet()
        next.remove(agentRowId)
        if (next.isEmpty()) {
            prefs.edit().remove("hidden_agents").apply()
        } else {
            prefs.edit().putStringSet("hidden_agents", HashSet(next)).apply()
        }
        _state.update { it.copy(hiddenAgentKeys = next) }
    }

    fun unhideAgents(agentRowIds: Collection<String>) {
        if (agentRowIds.isEmpty()) return
        val next = _state.value.hiddenAgentKeys.toMutableSet()
        if (!next.removeAll(agentRowIds.toSet())) return
        if (next.isEmpty()) {
            prefs.edit().remove("hidden_agents").apply()
        } else {
            prefs.edit().putStringSet("hidden_agents", HashSet(next)).apply()
        }
        _state.update { it.copy(hiddenAgentKeys = next) }
    }

    fun setManualAgentOrder(order: List<String>) {
        prefs.edit().putString("manual_order", order.joinToString(",")).apply()
        _state.update { it.copy(manualAgentOrder = order, agentSortPreference = AgentSortPreference.MANUAL) }
        prefs.edit().putString("agent_sort", AgentSortPreference.MANUAL.rawValue).apply()
        rebuildProjections()
    }

    fun setThemePreference(pref: AppThemePreference) {
        prefs.edit().putString("theme", pref.rawValue).apply()
        _state.update { it.copy(themePreference = pref) }
    }

    fun setLanguagePreference(pref: AppLanguagePreference) {
        AppLocale.setPreference(appContext, pref)
        lastEffectiveLocaleTag = AppLocale.effectiveLanguageTag
        _state.update { it.copy(languagePreference = pref) }
        LiveProgressNotifier.ensureChannels(appContext)
        rebuildProjections()
        updateLiveProgressNotification()
        scope.launch {
            syncCoreLocale()
            if (_state.value.isDemoMode) {
                refreshAll(silent = true)
                worksStore.refreshAll(silent = true)
            }
        }
    }

    fun onSystemLocaleChanged() {
        val tag = AppLocale.effectiveLanguageTag
        if (tag == lastEffectiveLocaleTag) return
        lastEffectiveLocaleTag = tag
        LiveProgressNotifier.ensureChannels(appContext)
        rebuildProjections()
        updateLiveProgressNotification()
        if (_state.value.bootstrapped) {
            scope.launch {
                syncCoreLocale()
                if (_state.value.isDemoMode) {
                    refreshAll(silent = true)
                    worksStore.refreshAll(silent = true)
                }
            }
        }
    }

    suspend fun syncCoreLocale() {
        val body = LeverJson.encodeToString(
            buildJsonObject {
                put("locale", AppLocale.effectiveLanguageTag)
            },
        )
        runCatching {
            LeverBridge.request<JsonElement>("POST", "/native/locale", body)
        }
    }

    fun setAgentSortPreference(pref: AgentSortPreference) {
        prefs.edit().putString("agent_sort", pref.rawValue).apply()
        _state.update { it.copy(agentSortPreference = pref) }
        rebuildProjections()
    }

    fun setTopicSortPreference(pref: TopicSortPreference) {
        prefs.edit().putString("topic_sort", pref.rawValue).apply()
        _state.update { it.copy(topicSortPreference = pref) }
        rebuildProjections()
    }

    fun setPrioritizePendingApprovals(enabled: Boolean) {
        prefs.edit().putBoolean("prioritize_pending", enabled).apply()
        _state.update { it.copy(prioritizePendingApprovals = enabled) }
        rebuildProjections()
    }

    fun setLiveProgressMode(mode: LiveProgressMode) {
        prefs.edit().putString("live_progress_mode", mode.rawValue).apply()
        _state.update { it.copy(liveProgressMode = mode) }
        updateLiveProgressNotification()
        scope.launch {
            updatePushPreferences(PushPreferencesRequest(liveActivityMode = mode.rawValue))
        }
    }

    fun setPushDisplayMode(mode: PushDisplayMode) {
        LeverPushCrypto.writeDisplayMode(appContext, mode)
        _state.update { it.copy(pushDisplayMode = mode) }
    }

    fun setDeadlineRemindersEnabled(enabled: Boolean) {
        prefs.edit().putBoolean("deadline_reminders", enabled).apply()
        _state.update { it.copy(deadlineRemindersEnabled = enabled) }
        worksStore.rescheduleDeadlines()
    }

    // MARK: - Push Management & Direct Peers & Usage & Agents

    fun loadPushSettings() {
        scope.launch {
            val targets = runCatching { LeverBridge.request<PushTargets>("GET", "/native/push/targets") }.getOrNull()
            val settings = runCatching { LeverBridge.request<PushSettings>("GET", "/native/push") }.getOrNull()
            settings?.firebase?.takeIf { it.isValid }?.let {
                LeverFirebaseManager.configureAndPersist(appContext, it)
            }
            if (targets != null || settings != null) {
                _state.update { st ->
                    st.copy(
                        pushTargets = targets ?: st.pushTargets,
                        pushSettings = settings ?: st.pushSettings,
                    )
                }
            }
        }
    }

    suspend fun setPushEnabled(enabled: Boolean): Result<Unit> = runCatching {
        if (!enabled) {
            LeverBridge.disablePush()
            val status = LeverBridge.status()
            _state.update { it.copy(coreStatus = status, pushSettings = it.pushSettings.copy(enabled = false)) }
            showBanner(L("已关闭系统推送", "Push notifications disabled"))
            return@runCatching
        }
        val targets = runCatching { LeverBridge.request<PushTargets>("GET", "/native/push/targets") }.getOrNull()
        val settings = LeverBridge.request<PushSettings>("GET", "/native/push")
        if (!settings.available && targets?.anyAvailable != true) {
            throw LeverCoreException.Message(
                L(
                    "请先登录 Lever Cloud 以启用加密推送（或在直连主机数据目录配置 push.json 后重启）",
                    "Sign in to Lever Cloud to enable encrypted push (or add push.json in your host data directory and restart)",
                ),
            )
        }
        settings.firebase?.takeIf { it.isValid }?.let {
            LeverFirebaseManager.configureAndPersist(appContext, it)
        }
        val token = LeverFirebaseManager.fetchFcmToken(appContext)
        LeverBridge.registerPushToken(token)
        val status = LeverBridge.status()
        _state.update {
            it.copy(
                coreStatus = status,
                pushTargets = targets ?: it.pushTargets,
                pushSettings = settings.copy(enabled = true),
            )
        }
        showBanner(L("已开启系统推送通知", "Push notifications enabled"))
    }

    suspend fun updatePushPreferences(req: PushPreferencesRequest) {
        runCatching {
            val updated = LeverBridge.requestTyped<PushPreferencesRequest, PushSettings>("PATCH", "/native/push", req)
            _state.update { it.copy(pushSettings = updated) }
        }
    }

    suspend fun sendTestPush(): Result<Unit> = runCatching {
        LeverBridge.requestVoid("POST", "/native/push/test")
        showBanner(L("测试推送已发送", "Test notification sent"))
    }

    private fun computeDeltaAfterSequence(existing: List<ArchiveRecord>, sessionId: String?): Long {
        if (existing.isEmpty()) return 0L
        val runs = existing.filter {
            it.kind == "run" && it.superseded != true && (sessionId == null || it.sessionId == sessionId)
        }
        if (runs.isEmpty()) return 0L
        val activeStatuses = setOf("starting", "running", "waiting_user", "cancelling", "unknown", "queued", "paused")
        val oldestUnsettled = runs
            .filter { it.status in activeStatuses || it.finishedAt.isNullOrBlank() }
            .mapNotNull { it.sequence }
            .minOrNull()
        if (oldestUnsettled != null) {
            return maxOf(0L, oldestUnsettled - 1L)
        }
        return runs.mapNotNull { it.sequence }.maxOrNull()?.takeIf { it > 0L } ?: 0L
    }

    suspend fun reconnectPeer(nodeId: String): Result<DeviceInfo> = runCatching {
        val updated = LeverBridge.request<DeviceInfo>("POST", "/native/peers/${enc(nodeId)}/reconnect")
        _state.update { st ->
            val next = st.devices.map { if (it.id == updated.id) updated else it }
            st.copy(devices = next)
        }
        if (updated.online) {
            runCatching { LeverBridge.setWatch(true) }
            refreshAll(silent = true)
            showBanner(L("已重连到 ${updated.name}", "Reconnected to ${updated.name}"))
        }
        updated
    }

    suspend fun reconnectDirectPeer(nodeId: String, address: String): Result<DirectReconnectResult> = runCatching {
        val trimmed = address.trim()
        val res = if (trimmed.startsWith("leverdevice://")) {
            val body = LeverJson.encodeToString(buildJsonObject { put("link", trimmed) })
            LeverBridge.request<DirectReconnectResult>("POST", "/native/direct-peers/reconnect-link", body)
        } else {
            val body = LeverJson.encodeToString(buildJsonObject { put("address", trimmed) })
            LeverBridge.request<DirectReconnectResult>("POST", "/native/direct-peers/${enc(nodeId)}/reconnect", body)
        }
        refreshAll(silent = false)
        showBanner(L("已重连到 ${res.device.name}", "Reconnected to ${res.device.name}"))
        res
    }

    suspend fun removeDirectPeer(nodeId: String): Result<Unit> = runCatching {
        LeverBridge.requestVoid("DELETE", "/native/direct-peers/${enc(nodeId)}")
        val status = runCatching { LeverBridge.status() }.getOrDefault(CoreStatus())
        if (!status.paired) {
            resetAfterUnpair(L("已移除直连设备", "Direct device removed"))
            return@runCatching
        }
        _state.update { it.copy(coreStatus = status) }
        refreshAll(silent = false)
        showBanner(L("已移除直连设备", "Direct device removed"))
    }

    fun fetchUsageOverview(deviceId: String) {
        val space = _state.value.spacePath ?: return
        scope.launch {
            _state.update { it.copy(usageLoadingDevices = it.usageLoadingDevices + deviceId) }
            runCatching {
                val overview = LeverBridge.request<DeviceUsageOverview>("GET", "$space/nodes/${enc(deviceId)}/usage")
                _state.update { st ->
                    val next = st.usageByDevice + (deviceId to overview)
                    st.copy(
                        usageByDevice = next,
                        usageLoadingDevices = st.usageLoadingDevices - deviceId,
                        usageErrorByDevice = st.usageErrorByDevice - deviceId,
                    )
                }
                db.saveKV("usage_overview_by_device", _state.value.usageByDevice)
            }.onFailure { err ->
                _state.update {
                    it.copy(
                        usageLoadingDevices = it.usageLoadingDevices - deviceId,
                        usageErrorByDevice = it.usageErrorByDevice + (deviceId to (err.message ?: L("无法读取用量", "Unable to load usage"))),
                    )
                }
            }
        }
    }

    suspend fun updateAgentProfile(deviceId: String, agentId: String, body: PeerAgentEditBody): Result<Unit> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestVoidTyped("PATCH", "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}", body)
            refreshAll(silent = true)
            showBanner(L("已保存 Agent 配置", "Agent settings saved"))
        }
    }

    suspend fun archiveAgent(
        deviceId: String,
        agentId: String,
        archived: Boolean,
        updatedAt: String? = null,
    ): Result<Unit> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestVoidTyped(
                "PATCH",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}",
                PeerAgentEditBody(updatedAt = updatedAt, archived = archived),
            )
            refreshAll(silent = true)
            showBanner(if (archived) L("已归档 Agent", "Agent archived") else L("已恢复 Agent", "Agent restored"))
        }
    }

    suspend fun fetchArchivedAgents(deviceId: String): Result<List<ArchiveRecord>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val raw = LeverBridge.requestWithSource<List<PeerIndex.Agent>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/agents/archived",
            ).value
            raw.map { it.toRecord() }
        }
    }

    suspend fun uploadAvatar(deviceId: String, bytes: ByteArray): Result<AvatarSpec> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val encoded = android.util.Base64.encodeToString(bytes, android.util.Base64.NO_WRAP)
            val payload = LeverJson.encodeToString(buildJsonObject { put("data", encoded) })
            LeverBridge.request<AvatarSpec>(
                "POST",
                "$space/nodes/${enc(deviceId)}/avatars",
                payload,
            )
        }
    }

    suspend fun fetchInstalledSkills(deviceId: String, agentId: String? = null): Result<List<InstalledSkillInfo>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        val qs = agentId?.takeIf { it.isNotBlank() }?.let { "?agent=${enc(it)}" }.orEmpty()
        return runCatching {
            LeverBridge.requestWithSource<List<InstalledSkillInfo>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/skills$qs",
            ).value
        }
    }

    suspend fun fetchPermissionSettings(deviceId: String): Result<PermissionSettingsSpec> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<PermissionSettingsSpec>(
                "GET",
                "$space/nodes/${enc(deviceId)}/settings/permissions",
            ).value
        }
    }

    suspend fun savePermissionSettings(deviceId: String, defaultMode: String): Result<PermissionSettingsSpec> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<PermissionSettingsSpec, PermissionSettingsSpec>(
                "PUT",
                "$space/nodes/${enc(deviceId)}/settings/permissions",
                PermissionSettingsSpec(defaultMode = defaultMode),
            )
            showBanner(L("已更新默认权限策略", "Default permission updated"))
            saved
        }
    }

    suspend fun fetchDelegationSettings(deviceId: String): Result<DelegationSettingsSpec> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<DelegationSettingsSpec>(
                "GET",
                "$space/nodes/${enc(deviceId)}/settings/delegation",
            ).value
        }
    }

    suspend fun saveDelegationSettings(deviceId: String, spec: DelegationSettingsSpec): Result<DelegationSettingsSpec> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<DelegationSettingsSpec, DelegationSettingsSpec>(
                "PUT",
                "$space/nodes/${enc(deviceId)}/settings/delegation",
                spec,
            )
            showBanner(L("已更新全局协作设置", "Delegation settings updated"))
            saved
        }
    }

    suspend fun fetchAdminProviders(deviceId: String): Result<List<PeerAdminChoice>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<List<PeerAdminChoice>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/providers",
            ).value
        }
    }

    suspend fun fetchAdminModels(
        deviceId: String,
        providerId: String,
        refresh: Boolean = false,
    ): Result<List<PeerAdminModelInfo>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        if (refresh) {
            modelRefreshUnavailableReason(deviceId)?.let { reason ->
                return Result.failure(LeverCoreException.Message(reason))
            }
        }
        val qs = if (refresh) "?refresh=true" else ""
        return runCatching {
            val list = LeverBridge.requestWithSource<List<PeerAdminModelInfo>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/providers/${enc(providerId)}/models$qs",
            ).value
            if (refresh) {
                _state.update { cur ->
                    val existing = cur.providersByDevice[deviceId] ?: return@update cur
                    val updated = existing.map { pc ->
                        if (pc.id == providerId) pc.copy(models = list.map { it.toModelOption() }) else pc
                    }
                    cur.copy(providersByDevice = cur.providersByDevice + (deviceId to updated))
                }
            }
            list
        }
    }

    suspend fun fetchAdminProjects(deviceId: String): Result<List<PeerAdminChoice>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<List<PeerAdminChoice>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/projects",
            ).value
        }
    }

    suspend fun fetchBrowseRoots(deviceId: String): Result<List<PeerBrowseRoot>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<List<PeerBrowseRoot>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/fs/browse",
            ).value
        }
    }

    suspend fun browseRemoteDirectory(
        deviceId: String,
        rootId: String,
        path: String = "",
    ): Result<List<PeerBrowseEntry>> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        val query = buildString {
            append("root=").append(enc(rootId))
            if (path.isNotBlank()) {
                append("&path=").append(enc(path))
            }
        }
        return runCatching {
            LeverBridge.requestWithSource<List<PeerBrowseEntry>>(
                "GET",
                "$space/nodes/${enc(deviceId)}/fs/browse?$query",
            ).value
        }
    }

    suspend fun createRemoteDirectory(
        deviceId: String,
        rootId: String,
        parentPath: String,
        name: String,
    ): Result<PeerMkdirResponse> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestTyped<PeerMkdirRequest, PeerMkdirResponse>(
                "POST",
                "$space/nodes/${enc(deviceId)}/fs/mkdir",
                PeerMkdirRequest(rootId = rootId, path = parentPath, name = name),
            )
        }
    }

    suspend fun createRemoteAgent(deviceId: String, body: PeerAgentEditBody): Result<PeerCreatedAgent> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val created = LeverBridge.requestTyped<PeerAgentEditBody, PeerCreatedAgent>(
                "POST",
                "$space/nodes/${enc(deviceId)}/agents",
                body,
            )
            refreshAll(silent = true)
            showBanner(L("已创建远程 Agent", "Remote agent created"))
            created
        }
    }

    suspend fun fetchAgentMemory(deviceId: String, agentId: String): Result<AgentMemoryPayload> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            LeverBridge.requestWithSource<AgentMemoryPayload>(
                "GET",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/memory",
            ).value
        }
    }

    suspend fun saveAgentMemory(deviceId: String, agentId: String, content: String): Result<AgentMemoryPayload> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<AgentMemoryUpdateBody, AgentMemoryPayload>(
                "PUT",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/memory",
                AgentMemoryUpdateBody(content = content),
            )
            showBanner(L("已保存 MEMORY.md", "MEMORY.md saved"))
            saved
        }
    }

    suspend fun resolveAgentMemorySuggestion(
        deviceId: String,
        agentId: String,
        suggestionId: String,
        action: String,
        text: String? = null,
    ): Result<AgentMemoryPayload> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<MemorySuggestionActionBody, AgentMemoryPayload>(
                "POST",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/memory/suggestions/${enc(suggestionId)}",
                MemorySuggestionActionBody(action = action, text = text),
            )
            showBanner(if (action == "accept") L("已更新 MEMORY.md", "MEMORY.md updated") else L("已忽略该建议", "Suggestion ignored"))
            saved
        }
    }

    suspend fun removeAgentMemoryIgnored(deviceId: String, agentId: String, text: String): Result<AgentMemoryPayload> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<MemoryIgnoredRemoveBody, AgentMemoryPayload>(
                "POST",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/memory/ignored/remove",
                MemoryIgnoredRemoveBody(text = text),
            )
            showBanner(L("已解除屏蔽", "Unblocked"))
            saved
        }
    }

    suspend fun actOnAgentMemoryAutoUpdate(
        deviceId: String,
        agentId: String,
        action: String,
        line: String? = null,
        ignore: Boolean? = null,
    ): Result<AgentMemoryPayload> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接", "Not connected")))
        return runCatching {
            val saved = LeverBridge.requestTyped<MemoryAutoUpdateActionBody, AgentMemoryPayload>(
                "POST",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/memory/auto-update",
                MemoryAutoUpdateActionBody(action = action, line = line, ignore = ignore),
            )
            when (action) {
                "undo" -> showBanner(L("已撤回上次自动更新", "Last auto-update undone"))
                "remove_line" -> showBanner(L("已移除并屏蔽该条目", "Entry removed and blocked"))
            }
            saved
        }
    }

    fun agentRecord(deviceId: String, agentId: String): ArchiveRecord? =
        indexByDevice[deviceId].orEmpty().firstOrNull { it.kind == "agent" && it.id == agentId }

    fun sessionRecord(deviceId: String, sessionId: String): ArchiveRecord? =
        indexByDevice[deviceId].orEmpty().firstOrNull { it.kind == "session" && it.id == sessionId }

    fun resolveNewTopicDestination(
        deviceId: String,
        agentId: String,
        currentChatId: String,
        currentIsPrivate: Boolean,
    ): Pair<String?, Boolean> = LeverStoreProjections.resolveNewTopicDestination(
        deviceId = deviceId,
        agentId = agentId,
        currentChatId = currentChatId,
        currentIsPrivate = currentIsPrivate,
        records = indexByDevice[deviceId].orEmpty(),
        composerDrafts = _state.value.composerDrafts,
    )

    fun deviceById(deviceId: String): DeviceInfo? =
        _state.value.devices.firstOrNull { it.id == deviceId }

    // MARK: - Global Full-Text Search (FTS4 + In-Memory Merge)

    suspend fun searchGlobal(query: String): List<GlobalSearchHit> {
        val q = query.trim()
        if (q.isEmpty()) return emptyList()
        data class RankedHit(val timestamp: Double, val kindRank: Int, val hit: GlobalSearchHit)
        val ranked = mutableListOf<RankedHit>()
        val seen = mutableSetOf<String>()
        val lower = q.lowercase()
        val feedRowByKey = _state.value.feedRows.associateBy { "${it.device.id}:${it.agentId}" }
        val chatLatestActivity = mutableMapOf<String, Pair<String?, Double>>()

        fun bestRawTime(vararg raws: String?): Pair<String?, Double> {
            var bestRaw: String? = null
            var bestTs = 0.0
            for (raw in raws) {
                if (raw.isNullOrBlank()) continue
                val ts = LeverDate.timestamp(raw)
                if (ts > bestTs) {
                    bestTs = ts
                    bestRaw = raw
                }
            }
            return bestRaw to bestTs
        }

        fun kindPriority(kind: GlobalSearchHit.Kind): Int = when (kind) {
            GlobalSearchHit.Kind.MESSAGE -> 0
            GlobalSearchHit.Kind.TOPIC -> 1
            GlobalSearchHit.Kind.CHAT -> 2
            GlobalSearchHit.Kind.AGENT -> 3
        }

        for ((devId, records) in indexByDevice) {
            for (rec in records) {
                when (rec.kind) {
                    "chat" -> {
                        val key = "$devId:${rec.id}"
                        val candidate = bestRawTime(rec.updatedAt, rec.createdAt)
                        if (candidate.second > (chatLatestActivity[key]?.second ?: 0.0)) {
                            chatLatestActivity[key] = candidate
                        }
                    }
                    "session" -> {
                        val cid = rec.chatId ?: continue
                        val key = "$devId:$cid"
                        val candidate = bestRawTime(rec.finishedAt, rec.messageAt, rec.updatedAt, rec.createdAt)
                        if (candidate.second > (chatLatestActivity[key]?.second ?: 0.0)) {
                            chatLatestActivity[key] = candidate
                        }
                    }
                }
            }
        }

        for (row in _state.value.feedRows) {
            if (row.name.lowercase().contains(lower) || row.cleanPreview.lowercase().contains(lower)) {
                val id = "agent:${row.device.id}:${row.agentId}"
                if (seen.add(id)) {
                    ranked.add(
                        RankedHit(
                            timestamp = row.sortTimestamp,
                            kindRank = kindPriority(GlobalSearchHit.Kind.AGENT),
                            hit = GlobalSearchHit(
                                id = id,
                                kind = GlobalSearchHit.Kind.AGENT,
                                deviceId = row.device.id,
                                deviceName = row.device.name,
                                agentId = row.agentId,
                                agentName = row.name,
                                avatar = row.avatar,
                                avatarSpec = row.avatarSpec,
                                chatId = row.latestChat?.id,
                                title = row.name,
                                subtitle = row.cleanPreview.ifEmpty { row.device.name },
                                timeText = row.timeText,
                            ),
                        ),
                    )
                }
            }
        }

        val ftsMatches = db.searchRecords(q)
        for (match in ftsMatches) {
            val rec = match.record
            val devId = when {
                match.scope.startsWith("index:") -> match.scope.removePrefix("index:")
                match.scope.startsWith("chat:") -> match.scope.removePrefix("chat:").substringBefore("|")
                else -> continue
            }
            val dev = deviceById(devId)
            val aid = rec.agentId ?: if (rec.kind == "agent") rec.id else continue
            val agent = agentRecord(devId, aid)
            val feedRow = feedRowByKey["$devId:$aid"]
            val agentName = agent?.title ?: feedRow?.name ?: aid
            val hitId = "${rec.kind}:$devId:${rec.id}"
            if (!seen.add(hitId)) continue

            val kind = when (rec.kind) {
                "agent" -> GlobalSearchHit.Kind.AGENT
                "chat" -> GlobalSearchHit.Kind.CHAT
                "session" -> if (rec.type == "topic") GlobalSearchHit.Kind.TOPIC else GlobalSearchHit.Kind.CHAT
                else -> GlobalSearchHit.Kind.MESSAGE
            }
            val chatId = if (rec.kind == "chat") rec.id else rec.chatId
            val (hitRaw, hitTs) = when (kind) {
                GlobalSearchHit.Kind.AGENT ->
                    if (feedRow != null) null to feedRow.sortTimestamp
                    else bestRawTime(rec.updatedAt, rec.createdAt)
                GlobalSearchHit.Kind.CHAT -> {
                    val chatAct = chatId?.let { chatLatestActivity["$devId:$it"] }
                    if (chatAct != null && chatAct.second > 0.0) chatAct
                    else bestRawTime(rec.finishedAt, rec.messageAt, rec.updatedAt, rec.createdAt)
                }
                GlobalSearchHit.Kind.TOPIC -> bestRawTime(rec.finishedAt, rec.messageAt, rec.updatedAt, rec.createdAt)
                GlobalSearchHit.Kind.MESSAGE -> bestRawTime(rec.createdAt, rec.updatedAt, rec.messageAt)
            }
            val timeText = if (kind == GlobalSearchHit.Kind.AGENT && !feedRow?.timeText.isNullOrEmpty()) {
                feedRow!!.timeText
            } else {
                LeverDate.compact(hitRaw)
            }
            val rawSnippet = rec.text?.takeIf { it.isNotBlank() }
                ?: rec.items.orEmpty().firstOrNull { !it.text.isNullOrBlank() }?.text
                ?: rec.preview
                ?: rec.title.orEmpty()
            ranked.add(
                RankedHit(
                    timestamp = hitTs,
                    kindRank = kindPriority(kind),
                    hit = GlobalSearchHit(
                        id = hitId,
                        kind = kind,
                        deviceId = devId,
                        deviceName = dev?.name.orEmpty(),
                        agentId = aid,
                        agentName = agentName,
                        avatar = agent?.avatar,
                        avatarSpec = agent?.avatarSpec,
                        chatId = chatId,
                        topicId = if (rec.kind == "session" && rec.type == "topic") rec.id else null,
                        isPrivate = rec.isPrivate,
                        title = rec.title?.takeIf { it.isNotBlank() } ?: agentName,
                        subtitle = stripMarkdownPreview(rawSnippet).take(140),
                        timeText = timeText,
                    ),
                ),
            )
        }
        return ranked
            .sortedWith(
                compareByDescending<RankedHit> { it.timestamp }
                    .thenBy { it.kindRank }
                    .thenBy { it.hit.id },
            )
            .take(100)
            .map { it.hit }
    }

    // MARK: - Deep Link & Push Navigation

    fun handleIncomingUri(uri: Uri) {
        val raw = uri.toString()
        if (isLegacyHubPairLink(raw)) {
            showBanner(
                L(
                    "当前版本已下线 Lever Hub，请改用 Lever Cloud、独立盲中继或局域网直连配对",
                    "Lever Hub is no longer supported. Use Lever Cloud, Standalone Blind Relay, or LAN direct pairing instead.",
                ),
            )
            return
        }
        if (LeverBridge.isValidPairLink(raw)) {
            scope.launch {
                LeverBridge.start(appContext)
                val status = if (_state.value.bootstrapped) {
                    _state.value.coreStatus
                } else {
                    runCatching { LeverBridge.status() }.getOrDefault(_state.value.coreStatus)
                }
                val cloudSignedIn = _state.value.cloudStatus?.signedIn == true || runCatching {
                    LeverBridge.request<CloudStatusResponse>("GET", "/native/cloud/status?cached=1&scope=summary").signedIn
                }.getOrDefault(false)
                if (status.paired || cloudSignedIn) {
                    // Match iOS LeverStore.swift: never silently auto-pair or overwrite
                    // an already-paired / Cloud-signed-in device from an incoming URI.
                    _state.update { it.copy(pendingPairLink = raw) }
                    showBanner(
                        L(
                            "检测到外部配对链接，请在下方确认",
                            "External pairing link detected — review and confirm below",
                        ),
                    )
                } else {
                    pair(raw)
                }
            }
            return
        }
        when (uri.host) {
            "oauth-callback" -> {
                _pendingOAuthCallback.value = CloudOAuthCallbackEvent(
                    code = uri.getQueryParameter("oauth_code")?.trim()?.ifBlank { null },
                    error = uri.getQueryParameter("oauth_error")?.trim()?.ifBlank { null },
                    provider = uri.getQueryParameter("provider")?.trim()?.ifBlank { null },
                    intent = uri.getQueryParameter("intent")?.trim()?.ifBlank { null },
                    state = uri.getQueryParameter("state")?.trim()?.ifBlank { null },
                )
            }
            "open" -> {
                val dev = uri.getQueryParameter("device").orEmpty()
                val agent = uri.getQueryParameter("agent").orEmpty()
                val chat = uri.getQueryParameter("chat")
                val topic = uri.getQueryParameter("topic") ?: uri.getQueryParameter("session")
                val noticeId = uri.getQueryParameter("notice")?.trim()?.ifBlank { null }
                if (dev.isNotEmpty() && agent.isNotEmpty()) {
                    if (noticeId != null) {
                        _state.update { it.copy(highlightedNoticeId = noticeId) }
                    }
                    openChat(ChatRoute(dev, agent, chat, false, topic))
                }
            }
            "works" -> {
                selectTab(MainTab.WORKS)
                worksStore.refreshAll(silent = true)
            }
        }
    }

    fun handlePushPayloadOpen(payload: String) {
        scope.launch {
            val notice = runCatching { LeverBridge.openPush(payload) }.getOrNull() ?: return@launch
            val noticeId = notice.noticeId?.trim()?.takeIf { it.isNotEmpty() && notice.subKind == "script_notice" }
            val agentId = notice.agentId ?: indexByDevice[notice.deviceId]
                .orEmpty()
                .firstOrNull { it.kind == "chat" && it.id == notice.chatId }
                ?.agentId ?: return@launch
            val topicId = notice.sessionId?.takeIf { sid ->
                indexByDevice[notice.deviceId].orEmpty().any { it.kind == "session" && it.id == sid && it.type == "topic" }
            }
            if (noticeId != null) {
                _state.update { it.copy(highlightedNoticeId = noticeId) }
            }
            openChat(ChatRoute(notice.deviceId, agentId, notice.chatId, false, topicId))
        }
    }

    // MARK: - Projections & Live Progress Notification

    private fun applyOverviewRequestUpdate(deviceId: String, record: ArchiveRecord) {
        val list = overviewRequestsByDevice[deviceId].orEmpty().toMutableList()
        if (record.status == "pending") {
            val idx = list.indexOfFirst { it.id == record.id }
            if (idx >= 0) list[idx] = record else list.add(record)
        } else {
            list.removeAll { it.id == record.id }
        }
        overviewRequestsByDevice[deviceId] = list
    }

    private fun removeOverviewRequests(deviceId: String, requestId: String? = null, runId: String? = null) {
        val existing = overviewRequestsByDevice[deviceId] ?: return
        val next = when {
            !runId.isNullOrEmpty() -> existing.filterNot { it.runId == runId }
            !requestId.isNullOrEmpty() -> existing.filterNot { it.id == requestId }
            else -> existing
        }
        if (next.size != existing.size) {
            overviewRequestsByDevice[deviceId] = next
        }
    }

    private fun buildPendingAttentionRequests(devices: List<DeviceInfo>): List<PendingAttentionRequestItem> {
        val out = mutableListOf<PendingAttentionRequestItem>()
        val seen = mutableSetOf<String>()

        for (dev in devices) {
            if ((dev.role != "workstation" && dev.role != "executor") || dev.revoked || !dev.online) continue

            val idxRecords = indexByDevice[dev.id].orEmpty()
            val agentsById = mutableMapOf<String, ArchiveRecord>()
            val chatsById = mutableMapOf<String, ArchiveRecord>()
            val sessionsById = mutableMapOf<String, ArchiveRecord>()
            for (rec in idxRecords) {
                when (rec.kind) {
                    "agent" -> agentsById[rec.id] = rec
                    "chat" -> chatsById[rec.id] = rec
                    "session" -> sessionsById[rec.id] = rec
                }
            }

            // History can confirm resolution, but old pages cannot restore removed requests.
            val resolvedIds = mutableSetOf<String>()
            val prefix = "${dev.id}|"
            for ((key, records) in chatRecordsByKey) {
                if (!key.startsWith(prefix)) continue
                for (record in records) {
                    if (record.kind == "request" && record.status != "pending") resolvedIds.add(record.id)
                }
            }

            val readOnly = dev.node?.readOnlyFs == true
            val canControl = !dev.draining && !readOnly
            val canClarify = canControl && hasNativeOwner(dev.id)

            for (req in overviewRequestsByDevice[dev.id].orEmpty()) {
                if (req.id in resolvedIds) continue
                val dedupeKey = "${dev.id}:${req.id}"
                if (!seen.add(dedupeKey)) continue

                val sessionId = req.sessionId.orEmpty()
                val session = sessionsById[sessionId]
                val chatId = req.chatId?.takeIf { it.isNotEmpty() } ?: session?.chatId.orEmpty()
                val chat = chatsById[chatId]
                val agentId = session?.agentId ?: chat?.agentId.orEmpty()
                val agent = agentsById[agentId]
                val isTopicSession = session?.type == "topic"
                val topicTitle = if (isTopicSession) {
                    session?.title?.takeIf { it.isNotBlank() } ?: L("未命名话题", "Untitled topic")
                } else null

                out.add(
                    PendingAttentionRequestItem(
                        deviceId = dev.id,
                        deviceName = dev.name.ifBlank { dev.id },
                        readOnly = readOnly,
                        canControl = canControl,
                        canClarify = canClarify,
                        agentId = agentId,
                        agentName = agent?.title?.takeIf { it.isNotBlank() } ?: agentId.ifBlank { "Agent" },
                        agentAvatar = agent?.avatar,
                        agentAvatarSpec = agent?.avatarSpec,
                        chatId = chatId,
                        isPrivate = session?.isPrivate ?: chat?.isPrivate ?: false,
                        sessionId = sessionId,
                        isTopicSession = isTopicSession,
                        topicTitle = topicTitle,
                        request = req,
                    ),
                )
            }
        }

        out.sortWith(
            compareBy<PendingAttentionRequestItem>(
                { if (it.createdTimestamp == 0.0) Double.MAX_VALUE else it.createdTimestamp },
                { it.id },
            ),
        )
        return out
    }

    fun rebuildProjections() {
        val st = _state.value
        val rows = LeverStoreProjections.buildFeedRows(
            devices = st.devices,
            indexByDevice = indexByDevice,
            localReadCursors = localReadCursors,
            localClearedCursors = localClearedCursors,
            localRestoreBase = localRestoreBase,
            localPinOverrides = localPinOverrides,
            composerDrafts = st.composerDrafts,
            sortPreference = st.agentSortPreference,
            topicSortPreference = st.topicSortPreference,
            prioritizePendingApprovals = st.prioritizePendingApprovals,
            pinnedAgentKeys = st.pinnedAgentKeys,
            manualOrder = st.manualAgentOrder,
        )
        val attentionRequests = buildPendingAttentionRequests(st.devices)
        val masterRow = MasterAgentIdentity.findMasterRow(rows)
        val masterPad = masterRow?.let { mRow ->
            val (resolvedChatId, resolvedPrivate) = resolveNewTopicDestination(
                deviceId = mRow.device.id,
                agentId = mRow.agentId,
                currentChatId = mRow.latestChat?.id.orEmpty(),
                currentIsPrivate = mRow.isPrivate,
            )
            val mChatId = resolvedChatId?.takeIf { it.isNotEmpty() } ?: mRow.latestChat?.id
            val mKey = mChatId?.let { chatKey(mRow.device.id, it, resolvedPrivate) }
            MasterPadProjector.project(
                deviceId = mRow.device.id,
                agentId = mRow.agentId,
                masterChatId = mChatId,
                masterIsPrivate = resolvedPrivate,
                indexRecords = indexByDevice[mRow.device.id].orEmpty(),
                overviewRequests = overviewRequestsByDevice[mRow.device.id].orEmpty(),
                delegations = mKey?.let { chatDelegationsByKey[it] },
                localReadCursors = localReadCursors,
            )
        }
        _state.update {
            it.copy(
                feedRows = rows,
                totalUnread = rows.sumOf { r -> r.unreadSessionCount },
                totalPending = maxOf(rows.sumOf { r -> r.pendingApprovalCount }, attentionRequests.size),
                totalRunning = rows.count { r -> r.isRunning },
                pendingAttentionRequests = attentionRequests,
                masterPadSummary = masterPad,
            )
        }
        rebuildActiveDrawer()
        rebuildActiveTimeline()
    }

    private fun rebuildActiveDrawer() {
        val topicRoute = _state.value.activeTopicRoute
        val chatRoute = _state.value.activeChatRoute
        val deviceId = topicRoute?.deviceId ?: chatRoute?.deviceId ?: return
        val agentId = topicRoute?.agentId ?: chatRoute?.agentId ?: return
        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = deviceId,
            agentId = agentId,
            indexRecords = indexByDevice[deviceId].orEmpty(),
            localReadCursors = localReadCursors,
            localClearedCursors = localClearedCursors,
            localRestoreBase = localRestoreBase,
            localPinOverrides = localPinOverrides,
            composerDrafts = _state.value.composerDrafts,
            topicSortPreference = _state.value.topicSortPreference,
        )
        _state.update { it.copy(activeDrawer = drawer) }
    }

    private fun rebuildActiveTimeline() {
        val topicRoute = _state.value.activeTopicRoute
        if (topicRoute != null) {
            val key = chatKey(topicRoute.deviceId, topicRoute.chatId, topicRoute.isPrivate)
            val indexForChat = indexByDevice[topicRoute.deviceId].orEmpty().filter {
                (it.kind == "chat" && it.id == topicRoute.chatId) ||
                    (it.kind == "session" && it.chatId == topicRoute.chatId)
            }
            val detailRecords = chatRecordsByKey[key].orEmpty()
            val combinedRecords = if (indexForChat.isEmpty()) detailRecords else mergeChatRecords(indexForChat, detailRecords)
            val snap = LeverStoreProjections.buildTimelineSnapshot(
                deviceId = topicRoute.deviceId,
                chatId = topicRoute.chatId,
                agentId = topicRoute.agentId,
                records = combinedRecords,
                queuedRuns = queuedRunsByKey[key].orEmpty(),
                comparisons = comparisonsByKey[key].orEmpty(),
                pendingSends = pendingSends,
                localReadCursors = localReadCursors,
                localClearedCursors = localClearedCursors,
                localRestoreBase = localRestoreBase,
                localPinOverrides = localPinOverrides,
                composerDrafts = _state.value.composerDrafts,
            )
            _state.update { it.copy(activeTimeline = snap) }
            return
        }

        val route = _state.value.activeChatRoute ?: return
        if (route.scope == ChatViewScope.ALL_SESSIONS) {
            val indexRecords = indexByDevice[route.deviceId].orEmpty()
            val agentChats = indexRecords.filter { it.kind == "chat" && it.agentId == route.agentId }
            val byChatRecords = agentChats.associate { ch ->
                ch.id to chatRecordsByKey[chatKey(route.deviceId, ch.id, ch.isPrivate)].orEmpty()
            }
            val byChatQueued = agentChats.associate { ch ->
                ch.id to queuedRunsByKey[chatKey(route.deviceId, ch.id, ch.isPrivate)].orEmpty()
            }
            val byChatComps = agentChats.associate { ch ->
                ch.id to comparisonsByKey[chatKey(route.deviceId, ch.id, ch.isPrivate)].orEmpty()
            }
            val snap = LeverStoreProjections.buildAgentSessionsSnapshot(
                deviceId = route.deviceId,
                agentId = route.agentId,
                indexRecords = indexRecords,
                chatRecordsByChatId = byChatRecords,
                queuedRunsByChatId = byChatQueued,
                comparisonsByChatId = byChatComps,
                pendingSends = pendingSends,
                localReadCursors = localReadCursors,
                localClearedCursors = localClearedCursors,
                localRestoreBase = localRestoreBase,
                localPinOverrides = localPinOverrides,
                composerDrafts = _state.value.composerDrafts,
            )
            _state.update { it.copy(activeTimeline = snap) }
            return
        }

        val key = route.chatId?.let { chatKey(route.deviceId, it, route.isPrivate) }
        val indexSessions = route.chatId?.let { cid ->
            indexByDevice[route.deviceId].orEmpty().filter {
                (it.kind == "chat" && it.id == cid) || (it.kind == "session" && it.chatId == cid)
            }
        }.orEmpty()
        val detailRecords = key?.let { chatRecordsByKey[it] }.orEmpty()
        val combinedRecords = if (indexSessions.isEmpty()) detailRecords else mergeChatRecords(indexSessions, detailRecords)
        val snap = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = route.deviceId,
            chatId = route.chatId,
            agentId = route.agentId,
            records = combinedRecords,
            queuedRuns = key?.let { queuedRunsByKey[it] }.orEmpty(),
            comparisons = key?.let { comparisonsByKey[it] }.orEmpty(),
            pendingSends = pendingSends,
            localReadCursors = localReadCursors,
            localClearedCursors = localClearedCursors,
            localRestoreBase = localRestoreBase,
            localPinOverrides = localPinOverrides,
            composerDrafts = _state.value.composerDrafts,
        )
        _state.update { it.copy(activeTimeline = snap) }
    }

    private fun updateLiveProgressNotification() {
        val st = _state.value
        val activeRow = st.feedRows.firstOrNull { it.pendingApprovalCount > 0 }
            ?: st.feedRows.firstOrNull { it.isRunning }
        val deepLink = activeRow?.let {
            "leverdevice://open?device=${enc(it.device.id)}&agent=${enc(it.agentId)}&chat=${enc(it.latestChat?.id.orEmpty())}"
        }
        LiveProgressNotifier.update(
            context = appContext,
            mode = st.liveProgressMode,
            runningCount = st.totalRunning,
            pendingApprovalCount = st.totalPending,
            primaryAgentName = activeRow?.name,
            primaryTitle = activeRow?.latestChat?.title ?: activeRow?.cleanPreview,
            deepLinkUri = deepLink,
        )
    }

    private fun handleScriptNotification(notice: PeerScriptNotification) {
        val id = notice.id.trim()
        if (id.isNotEmpty()) {
            if (!seenScriptNotificationIds.add(id)) return
            if (seenScriptNotificationIds.size > 256) {
                seenScriptNotificationIds.iterator().let {
                    if (it.hasNext()) {
                        it.next()
                        it.remove()
                    }
                }
            }
        }
        val title = notice.title.trim()
        val body = notice.body?.trim().orEmpty()
        val message = when {
            title.isNotEmpty() && body.isNotEmpty() -> "$title · $body"
            title.isNotEmpty() -> title
            body.isNotEmpty() -> body
            else -> return
        }
        showBanner(message)
    }

    fun showBanner(message: String) {
        bannerJob?.cancel()
        _state.update { it.copy(bannerMessage = message) }
        bannerJob = scope.launch {
            delay(2800L)
            _state.update { it.copy(bannerMessage = null) }
        }
    }

    fun clearMediaCache() {
        imagePipeline.clear()
        showBanner(L("已清理媒体缓存", "Media cache cleared"))
    }

    private fun mergeChatRecords(existing: List<ArchiveRecord>, incoming: List<ArchiveRecord>): List<ArchiveRecord> {
        val map = LinkedHashMap<String, ArchiveRecord>(existing.size + incoming.size)
        for (r in existing) map["${r.kind}:${r.id}"] = r
        for (r in incoming) {
            val key = "${r.kind}:${r.id}"
            val prev = map[key]
            map[key] = if (prev != null && r.kind == "session") {
                mergeSessionRecord(prev, r)
            } else {
                r
            }
        }
        return map.values.toList()
    }

    private fun PeerHistory.valueOrSelf(): PeerHistory = this

    companion object {
        const val DEMO_PAIR_LINK = "leverdevice://pair?demo=1"

        fun isLegacyHubPairLink(raw: String): Boolean {
            val trimmed = raw.trim()
            val uri = runCatching { URI(trimmed) }.getOrNull() ?: return false
            if (!uri.scheme.equals("leverdevice", ignoreCase = true) || !uri.host.equals("pair", ignoreCase = true)) {
                return false
            }
            val query = uri.rawQuery ?: return false
            val params = mutableMapOf<String, String>()
            for (part in query.split('&')) {
                if (part.isEmpty()) continue
                val eq = part.indexOf('=')
                val k = if (eq >= 0) part.substring(0, eq) else part
                val v = if (eq >= 0) part.substring(eq + 1) else ""
                val decodedKey = runCatching { URLDecoder.decode(k, "UTF-8") }.getOrDefault(k)
                val decodedVal = runCatching { URLDecoder.decode(v, "UTF-8") }.getOrDefault(v)
                if (decodedKey.isNotEmpty() && decodedVal.isNotEmpty()) {
                    params[decodedKey] = decodedVal
                }
            }
            val demo = params["demo"]?.lowercase()
            if (demo == "1" || demo == "true") return false
            val hasDirect = !params["addr"].isNullOrBlank() || !params["lan"].isNullOrBlank()
            val hasHub = !params["hub"].isNullOrBlank()
            return hasHub && !hasDirect
        }

        internal fun mergeSessionRecord(existing: ArchiveRecord, incoming: ArchiveRecord): ArchiveRecord {
            val inUnread = incoming.unreadSequence ?: 0L
            val exUnread = existing.unreadSequence ?: 0L
            val inMsgTs = LeverDate.timestamp(incoming.messageAt)
            val exMsgTs = LeverDate.timestamp(existing.messageAt)
            val inFinTs = LeverDate.timestamp(incoming.finishedAt)
            val exFinTs = LeverDate.timestamp(existing.finishedAt)
            val inUpdTs = LeverDate.timestamp(incoming.updatedAt)
            val exUpdTs = LeverDate.timestamp(existing.updatedAt)
            val incomingHasActivity = inUnread > 0L || inMsgTs > 0.0 || inFinTs > 0.0 || !incoming.preview.isNullOrBlank()
            val incomingFresher = inUnread >= exUnread && inMsgTs >= exMsgTs && inUpdTs >= exUpdTs

            return existing.copy(
                title = incoming.title?.takeIf { it.isNotBlank() }?.takeIf { existing.title.isNullOrBlank() || incomingFresher || !incomingHasActivity }
                    ?: existing.title,
                type = incoming.type?.takeIf { it.isNotBlank() } ?: existing.type,
                provider = incoming.provider?.takeIf { it.isNotBlank() } ?: existing.provider,
                model = incoming.model?.takeIf { it.isNotBlank() } ?: existing.model,
                effort = incoming.effort?.takeIf { it.isNotBlank() } ?: existing.effort,
                fast = incoming.fast ?: existing.fast,
                speed = incoming.speed?.takeIf { it.isNotBlank() } ?: existing.speed,
                permission = incoming.permission?.takeIf { it.isNotBlank() } ?: existing.permission,
                comparison = incoming.comparison ?: existing.comparison,
                opening = incoming.opening ?: existing.opening,
                handoffFrom = incoming.handoffFrom ?: existing.handoffFrom,
                evidences = if (incomingFresher && incoming.evidences != null) incoming.evidences else (incoming.evidences ?: existing.evidences),
                queuePaused = incoming.queuePaused ?: existing.queuePaused,
                backgroundOnly = incoming.backgroundOnly ?: existing.backgroundOnly,
                parentRunId = incoming.parentRunId?.takeIf { it.isNotBlank() } ?: existing.parentRunId,
                workingCopyId = incoming.workingCopyId?.takeIf { it.isNotBlank() } ?: existing.workingCopyId,
                workingCopyName = incoming.workingCopyName?.takeIf { it.isNotBlank() } ?: existing.workingCopyName,
                sourceRunId = incoming.sourceRunId?.takeIf { it.isNotBlank() } ?: existing.sourceRunId,
                createdAt = incoming.createdAt?.takeIf { it.isNotBlank() } ?: existing.createdAt,
                updatedAt = if (inUpdTs > exUpdTs || existing.updatedAt.isNullOrBlank()) (incoming.updatedAt ?: existing.updatedAt) else existing.updatedAt,
                preview = incoming.preview?.takeIf { it.isNotBlank() }?.takeIf { existing.preview.isNullOrBlank() || inMsgTs >= exMsgTs }
                    ?: existing.preview,
                messageAt = if (inMsgTs > exMsgTs) incoming.messageAt else (existing.messageAt ?: incoming.messageAt),
                finishedAt = if (inFinTs > exFinTs) incoming.finishedAt else (existing.finishedAt ?: incoming.finishedAt),
                activeStatus = incoming.activeStatus ?: existing.activeStatus,
                pendingCount = incoming.pendingCount ?: existing.pendingCount,
                replyCount = maxOf(existing.replyCount ?: 0, incoming.replyCount ?: 0).takeIf { it > 0 } ?: (existing.replyCount ?: incoming.replyCount),
                unreadSequence = maxOf(exUnread, inUnread).takeIf { it > 0L } ?: (existing.unreadSequence ?: incoming.unreadSequence),
                readSequence = maxOf(existing.readSequence ?: 0L, incoming.readSequence ?: 0L).takeIf { it > 0L } ?: (existing.readSequence ?: incoming.readSequence),
                clearedSequence = maxOf(existing.clearedSequence ?: 0L, incoming.clearedSequence ?: 0L).takeIf { it > 0L } ?: (existing.clearedSequence ?: incoming.clearedSequence),
                pinnedAt = existing.pinnedAt ?: incoming.pinnedAt,
            )
        }

        fun chatKey(deviceId: String, chatId: String, isPrivate: Boolean): String =
            "$deviceId|$chatId|${if (isPrivate) "1" else "0"}"

        fun enc(s: String): String = URLEncoder.encode(s, "UTF-8").replace("+", "%20")
    }
}
