package app.lever.mobile.store

import android.content.Context
import android.net.Uri
import android.util.Base64
import android.util.Log
import androidx.compose.runtime.Immutable
import app.lever.mobile.core.CoreEvent
import app.lever.mobile.core.CoreWriteResult
import app.lever.mobile.core.LeverBridge
import app.lever.mobile.core.LeverCoreException
import app.lever.mobile.core.RequestResult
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
import kotlinx.coroutines.flow.filter
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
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
    val credentialStorageError: String? = null,
    val retryingCredentialStorage: Boolean = false,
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
    val comparisonResultsByKey: Map<String, List<ComparisonResultItem>> = emptyMap(),
    val loadingComparisonKeys: Set<String> = emptySet(),
    val topicErrorByKey: Map<String, String> = emptyMap(),
    val hasMoreMainByKey: Map<String, Boolean> = emptyMap(),
    val hasMoreTopicByKey: Map<String, Boolean> = emptyMap(),
    val runStepsByKey: Map<String, List<RunItem>> = emptyMap(),
    val loadingRunStepsKeys: Set<String> = emptySet(),
    val providersByDevice: Map<String, List<ProviderCatalog>> = emptyMap(),
    val starredModelsByDevice: Map<String, Map<String, List<String>>> = emptyMap(),
    val skillsByScopeKey: Map<String, List<MessageReference>> = emptyMap(),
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
    val state: StateFlow<LeverUiState> = _state.asStateFlow()

    val worksStore: WorksStore by lazy { WorksStore(this) }

    // Internal indexed caches
    private val indexByDevice = mutableMapOf<String, List<ArchiveRecord>>()
    private val liveRunsByDevice = mutableMapOf<String, List<ArchiveRecord>>()
    private val overviewRequestsByDevice = mutableMapOf<String, List<ArchiveRecord>>()
    private val chatRecordsByKey = mutableMapOf<String, List<ArchiveRecord>>()
    private val chatDelegationsByKey = mutableMapOf<String, ChatDelegationsSpec>()
    private val queuedRunsByKey = mutableMapOf<String, List<ArchiveRecord>>()
    private val queuedRunsByTopicKey = mutableMapOf<String, List<ArchiveRecord>>()
    private val comparisonsByKey = mutableMapOf<String, List<ComparisonRecord>>()
    private val nextBeforeMain = mutableMapOf<String, Long>()
    private val nextBeforeTopic = mutableMapOf<String, Long>()
    private val loadedTailKeys = mutableSetOf<String>()
    private val reachedStartMainKeys = mutableSetOf<String>()
    private val activeWatchedSessionIdsByDevice = mutableMapOf<String, Set<String>>()
    private var activeWatchedChatTarget: Pair<String, String>? = null
    private val localReadCursors = mutableMapOf<String, Long>()
    private val localClearedCursors = mutableMapOf<String, Long>()
    private val localRestoreBase = mutableMapOf<String, Long>()
    private val localPinOverrides = mutableMapOf<String, LocalPinOverride>()
    private val syncOutboxByDevice = mutableMapOf<String, MutableList<SyncOutboxMutation>>()
    private val lastAckedMutationIdByDevice = mutableMapOf<String, Long>()
    private var nextSyncMutationId: Long = 1L
    private val inFlightOutboxFlushDevices = mutableSetOf<String>()
    private val pendingReadSyncByDevice = mutableMapOf<String, MutableMap<String, Long>>()
    private val pendingClearSyncByDevice = mutableMapOf<String, MutableMap<String, Long>>()
    private val pendingPinSyncByDevice = mutableMapOf<String, MutableMap<String, Long>>()
    private val clearReconcileBackoffMs = mutableMapOf<String, Long>()
    private val pinReconcileBackoffMs = mutableMapOf<String, Long>()
    private val realtimeSessionTouchSeq = mutableMapOf<String, Long>()
    private val sessionReadTouchSeq = mutableMapOf<String, Long>()
    private val bidirectionalMainReadSyncedSeq = mutableMapOf<String, Long>()
    private val sessionManualTouchSeq = mutableMapOf<String, Long>()
    private val sessionClearTouchSeq = mutableMapOf<String, Long>()
    private val pendingSends = mutableListOf<PendingSend>()

    private var controlEventsJob: Job? = null
    private var ephemeralEventsJob: Job? = null
    private var refreshJob: Job? = null
    private var refreshEventJob: Job? = null
    private var pendingRefreshAfter: Job? = null
    private var pollJob: Job? = null
    private var lifecycleJob: Job? = null
    private var bannerJob: Job? = null
    private var draftSaveJob: Job? = null
    private var draftProjectionJob: Job? = null
    @Volatile
    private var isAppForeground = true
    @Volatile
    private var pendingNetworkChangeOnForeground = false
    private var pendingIncomingUri: Uri? = null
    private var pendingPushPayload: String? = null
    private var pendingPushNotice: PushNotice? = null
    private val targetedIndexSyncJobs = mutableMapOf<String, Job>()
    private val targetedIndexSyncDelayMs = mutableMapOf<String, Long>()
    private val chatRefreshJobs = mutableMapOf<String, Job>()
    private val chatRefreshPending = mutableSetOf<String>()
    private val topicRefreshJobs = mutableMapOf<String, Job>()
    private val topicRefreshPending = mutableSetOf<String>()
    private val failedSendCommandIds = mutableMapOf<String, String>()
    private val seenScriptNotificationIds = LinkedHashSet<String>()
    private var workspaceRevision = 0
    private var lastEffectiveLocaleTag: String = AppLocale.effectiveLanguageTag

    private fun nextRealtimeTouch(deviceId: String): Long {
        val next = (realtimeSessionTouchSeq[deviceId] ?: 0L) + 1L
        realtimeSessionTouchSeq[deviceId] = next
        return next
    }

    fun isSessionProtectedByWatch(deviceId: String, sessionId: String): Boolean {
        if (deviceId.isBlank() || sessionId.isBlank()) return false
        return activeWatchedSessionIdsByDevice[deviceId]?.contains(sessionId) == true
    }

    fun updateActiveWatchedSessions(deviceId: String, sessionIds: Set<String>) {
        if (deviceId.isBlank()) return
        val prev = activeWatchedSessionIdsByDevice[deviceId].orEmpty()
        if (prev == sessionIds) return
        if (sessionIds.isEmpty()) activeWatchedSessionIdsByDevice.remove(deviceId)
        else activeWatchedSessionIdsByDevice[deviceId] = sessionIds
        rebuildProjections()
    }

    fun clearAllActiveWatchedSessions() {
        if (activeWatchedSessionIdsByDevice.isEmpty()) return
        activeWatchedSessionIdsByDevice.clear()
        rebuildProjections()
    }

    fun isActivelyViewingNotice(notice: PushNotice): Boolean {
        if (!isAppForeground) return false
        val st = _state.value
        val topic = st.activeTopicRoute
        if (topic != null) {
            if (topic.deviceId != notice.deviceId) return false
            if (!notice.sessionId.isNullOrBlank()) return topic.topicId == notice.sessionId
            return !notice.chatId.isNullOrBlank() && topic.chatId == notice.chatId
        }
        val chat = st.activeChatRoute ?: return false
        if (chat.deviceId != notice.deviceId || chat.scope != ChatViewScope.SINGLE_CHAT) return false
        if (chat.chatId.isNullOrBlank() || notice.chatId != chat.chatId) return false
        val noticeSid = notice.sessionId?.takeIf { it.isNotBlank() } ?: return true
        val mainSid = st.activeTimeline.mainSession?.id
        return mainSid != null && noticeSid == mainSid
    }

    fun onBackgroundNotificationRequestAnswered(deviceId: String, requestId: String) {
        scope.launch {
            removeOverviewRequests(deviceId, requestId = requestId)
            rebuildProjections()
            updateLiveProgressNotification()
            refreshAll(silent = true)
        }
    }

    fun onBackgroundNotificationMarkedRead(deviceId: String, marks: List<ReadMark>) {
        if (marks.isEmpty()) return
        scope.launch {
            val touch = nextRealtimeTouch(deviceId)
            var cursorsChanged = false
            val currentRecords = indexByDevice[deviceId]?.toMutableList()
            val updatedRecords = mutableListOf<ArchiveRecord>()
            for (m in marks) {
                val key = "$deviceId:${m.sessionId}"
                sessionReadTouchSeq[key] = touch
                sessionManualTouchSeq[key] = touch
                val cur = localReadCursors[key] ?: 0L
                if (m.sequence > cur) {
                    localReadCursors[key] = m.sequence
                    cursorsChanged = true
                }
                if (currentRecords != null) {
                    val idx = currentRecords.indexOfFirst { it.kind == "session" && it.id == m.sessionId }
                    if (idx >= 0) {
                        val prev = currentRecords[idx]
                        val next = prev.copy(
                            readSequence = maxOf(prev.readSequence ?: 0L, m.sequence),
                            manualUnreadSequence = null,
                        )
                        if (next != prev) {
                            currentRecords[idx] = next
                            updatedRecords.add(next)
                        }
                    }
                }
            }
            if (updatedRecords.isNotEmpty() && currentRecords != null) {
                indexByDevice[deviceId] = currentRecords
                db.upsertRecords("index:$deviceId", updatedRecords)
            }
            if (cursorsChanged) {
                db.saveKV("local_read_cursors", localReadCursors.toMap())
            }
            rebuildProjections()
            updateLiveProgressNotification()
        }
    }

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
            // Attach event collectors BEFORE startup async work so early Go Core events are never missed.
            observeCoreEvents()
            syncCoreLocale()
            lastEffectiveLocaleTag = AppLocale.effectiveLanguageTag
            LiveProgressNotifier.ensureChannels(appContext)
            db.prepare()
            hydrateFromDatabase()
            val statusResult = runCatching { LeverBridge.status() }
            val status = statusResult.getOrElse { err ->
                _state.update {
                    it.copy(
                        bootstrapped = true,
                        credentialStorageError = err.message?.takeIf { msg -> msg.isNotBlank() }
                            ?: L("系统安全存储暂不可用，请解锁设备后重试", "Secure credential storage is temporarily unavailable. Unlock your device and retry."),
                        retryingCredentialStorage = false,
                    )
                }
                return@launch
            }
            _state.update {
                it.copy(
                    bootstrapped = true,
                    coreStatus = status,
                    credentialStorageError = null,
                    retryingCredentialStorage = false,
                )
            }
            if (status.paired) {
                if (isAppForeground) {
                    runCatching { LeverBridge.setWatch(true) }
                    syncActiveChatWatch(forceRestart = true)
                    startPollingLoop()
                }
                refreshAll(silent = false)
                loadPushSettings()
                worksStore.bootstrap()
            }
            consumeDeferredLaunchNavigation()
        }
    }

    fun retryCredentialStorageBootstrap() {
        if (_state.value.retryingCredentialStorage) return
        _state.update { it.copy(retryingCredentialStorage = true) }
        bootstrap()
    }

    fun resetCorruptedLocalCredentials() {
        if (_state.value.retryingCredentialStorage) return
        _state.update { it.copy(retryingCredentialStorage = true) }
        scope.launch {
            withContext(Dispatchers.IO) {
                LeverBridge.getSecretStore()?.resetAll()
            }
            runCatching { LeverBridge.clearSecretCache() }
            worksStore.clearAll()
            db.clearAll()
            _state.update {
                it.copy(
                    coreStatus = CoreStatus(),
                    credentialStorageError = null,
                    retryingCredentialStorage = false,
                )
            }
            bootstrap()
        }
    }

    private fun consumeDeferredLaunchNavigation() {
        val push = pendingPushPayload
        if (push != null) {
            pendingPushPayload = null
            handlePushPayloadOpen(push)
            return
        }
        val uri = pendingIncomingUri
        if (uri != null) {
            pendingIncomingUri = null
            handleIncomingUri(uri)
        }
    }

    private suspend fun hydrateFromDatabase() {
        val cachedAccount = db.loadKV<AccountInfo>("account")
        val cachedDevices = db.loadKV<List<DeviceInfo>>("devices").orEmpty()
        val cachedLocalRead = db.loadKV<Map<String, Long>>("local_read_cursors").orEmpty()
        val cachedLocalCleared = db.loadKV<Map<String, Long>>("local_cleared_cursors").orEmpty()
        val cachedRestoreBase = db.loadKV<Map<String, Long>>("local_restore_base").orEmpty()
        val cachedPinOverrides = db.loadKV<Map<String, LocalPinOverride>>("local_pin_overrides").orEmpty()
        val cachedFailedSendIds = db.loadKV<Map<String, String>>("failed_send_command_ids").orEmpty()
        val cachedDrafts = db.loadKV<Map<String, ComposerDraft>>("composer_drafts").orEmpty()
        val cachedUsage = db.loadKV<Map<String, DeviceUsageOverview>>("usage_overview_by_device").orEmpty()
        val cachedCursors = db.loadKV<Map<String, SyncCursor>>("sync_cursor_by_device").orEmpty()
        val cachedLastAcked = db.loadKV<Map<String, Long>>("last_acked_mutation_by_device").orEmpty()
        val lastIssuedId = db.loadKV<Long>("last_issued_mutation_id") ?: 0L
        val cachedOutbox = db.loadAllSyncMutations()
        val cachedCloudStatus = db.loadKV<CloudStatusResponse>("cloud_status_snapshot")

        localReadCursors.putAll(cachedLocalRead)
        localClearedCursors.putAll(cachedLocalCleared)
        localRestoreBase.putAll(cachedRestoreBase)
        localPinOverrides.putAll(cachedPinOverrides)
        failedSendCommandIds.putAll(cachedFailedSendIds)
        syncCursorByDevice.putAll(cachedCursors)
        lastAckedMutationIdByDevice.putAll(cachedLastAcked)
        var maxMutId = maxOf(lastIssuedId, lastAckedMutationIdByDevice.values.maxOrNull() ?: 0L)
        for (mut in cachedOutbox) {
            syncOutboxByDevice.getOrPut(mut.deviceId) { mutableListOf() }.add(mut)
            if (mut.id > maxMutId) maxMutId = mut.id
        }
        nextSyncMutationId = maxOf(nextSyncMutationId, maxMutId + 1L)
        migrateLegacyKVToSyncOutboxIfNeeded()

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
        updateLiveProgressNotification()
        scope.launch { refreshCloudSummary(cachedFirst = true, includeSecurity = false) }
    }

    private sealed interface DecodedControlEvent {
        data class Raw(val event: CoreEvent) : DecodedControlEvent
        data class Node(val signal: PeerSignalEvent?) : DecodedControlEvent
        data class Chat(val envelope: PeerChatStreamEnvelope) : DecodedControlEvent
    }

    private fun observeCoreEvents() {
        controlEventsJob?.cancel()
        controlEventsJob = scope.launch {
            LeverBridge.controlEvents
                .mapNotNull { event ->
                    when (event.kind) {
                        "node_event" -> {
                            val sig = if (event.payload.isNotBlank()) {
                                runCatching { LeverJson.decodeFromString(PeerSignalEvent.serializer(), event.payload) }.getOrNull()
                            } else {
                                null
                            }
                            DecodedControlEvent.Node(sig)
                        }
                        "chat_event" -> {
                            val env = runCatching {
                                LeverJson.decodeFromString(PeerChatStreamEnvelope.serializer(), event.payload)
                            }.getOrNull() ?: return@mapNotNull null
                            DecodedControlEvent.Chat(env)
                        }
                        else -> DecodedControlEvent.Raw(event)
                    }
                }
                .flowOn(Dispatchers.Default)
                .collect { decoded ->
                    when (decoded) {
                        is DecodedControlEvent.Raw -> handleCoreEvent(decoded.event)
                        is DecodedControlEvent.Node -> handleDecodedNodeEvent(decoded.signal)
                        is DecodedControlEvent.Chat -> applyChatStreamEvent(decoded.envelope)
                    }
                }
        }
        ephemeralEventsJob?.cancel()
        ephemeralEventsJob = scope.launch {
            LeverBridge.ephemeralEvents
                .filter { it.kind == "run_progress" }
                .mapNotNull { event ->
                    runCatching {
                        LeverJson.decodeFromString(PeerLiveProgressEnvelope.serializer(), event.payload)
                    }.getOrNull()
                }
                .flowOn(Dispatchers.Default)
                .collect { env ->
                    applyLiveTextProgress(env)
                }
        }
    }

    private fun handleCoreEvent(event: CoreEvent) {
        when (event.kind) {
            "unpaired" -> {
                scope.launch { resetAfterUnpair(L("设备连接已撤销", "Device pairing revoked")) }
            }
            "refresh" -> {
                scheduleRefreshEvent()
            }
            "node_event" -> {
                val sig = if (event.payload.isNotBlank()) {
                    runCatching { LeverJson.decodeFromString(PeerSignalEvent.serializer(), event.payload) }.getOrNull()
                } else {
                    null
                }
                handleDecodedNodeEvent(sig)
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

    private fun handleDecodedNodeEvent(sig: PeerSignalEvent?) {
                if (sig == null) {
                    refreshAll(silent = true)
                    return
                }
                val evType = sig.type.orEmpty()
                if (evType == "session-runtime") {
                    // Mobile does not render SessionRuntime (context meter / prompt cache).
                    return
                }
                if (!sig.nodeId.isNullOrBlank() && !sig.epoch.isNullOrBlank()) {
                    val knownEpoch = syncCursorByDevice[sig.nodeId]?.epoch
                    if (!knownEpoch.isNullOrBlank() && knownEpoch != sig.epoch) {
                        val targetNode = sig.nodeId
                        scope.launch {
                            handleDeviceEpochReset(targetNode)
                            syncCursorByDevice.remove(targetNode)
                            db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
                            rebuildProjections()
                            scheduleTargetedIndexSync(targetNode, 50L)
                            refreshVisibleConversation()
                        }
                        return
                    }
                }
                if (evType == "reset" || evType == "peer-visibility") {
                    if (evType == "peer-visibility" && !sig.nodeId.isNullOrBlank()) {
                        syncCursorByDevice.remove(sig.nodeId)
                        scope.launch { db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice)) }
                        scheduleTargetedIndexSync(sig.nodeId, 50L)
                        worksStore.refreshAll(silent = true)
                        return
                    }
                    refreshAll(silent = true)
                    worksStore.refreshAll(silent = true)
                    refreshVisibleConversation()
                    return
                }
                if (evType == "starred-models") {
                    val targetDevice = sig.nodeId?.takeIf { it.isNotBlank() }
                    if (targetDevice != null) {
                        val activeAgent = _state.value.activeChatRoute
                            ?.takeIf { it.deviceId == targetDevice && it.agentId.isNotBlank() }
                            ?.agentId
                            ?: indexByDevice[targetDevice].orEmpty().firstOrNull { it.kind == "agent" }?.id
                        if (!activeAgent.isNullOrBlank()) {
                            scope.launch { fetchComposerMeta(targetDevice, activeAgent) }
                        }
                    }
                    return
                }
                if (evType == "script-notification" && sig.scriptNotification != null) {
                    handleScriptNotification(sig.scriptNotification)
                    return
                }
                if (evType == "script-decision") {
                    scope.launch { refreshScriptDecisions() }
                    return
                }
                if (evType == "provider-usage") {
                    if (!sig.nodeId.isNullOrBlank()) {
                        fetchUsageOverview(sig.nodeId)
                    }
                    return
                }
                if (evType == "task-note") {
                    if (!sig.nodeId.isNullOrBlank() && !sig.taskNoteId.isNullOrBlank()) {
                        worksStore.handleRemoteNoteSignal(sig.nodeId, sig.taskNoteId, sig.taskNoteVersion)
                    }
                    worksStore.refreshAll(silent = true)
                    return
                }
                if (evType in WORKS_NODE_EVENT_TYPES || evType.startsWith("task") || evType.startsWith("work") || evType.startsWith("automation")) {
                    worksStore.refreshAll(silent = true)
                    if ((evType == "session-pr" || evType == "sync") && !sig.nodeId.isNullOrBlank()) {
                        scheduleTargetedIndexSync(sig.nodeId, 250L)
                    }
                    return
                }
                if (evType == "conversation-read" && !sig.nodeId.isNullOrBlank()) {
                    if (!sig.sessionId.isNullOrBlank()) {
                        applyRemoteReadEvent(
                            deviceId = sig.nodeId,
                            sessionId = sig.sessionId,
                            readSequence = sig.readSequence,
                            readAt = sig.readAt,
                            manualUnreadSequence = sig.manualUnreadSequence,
                            readAheadChanged = sig.readAheadChanged,
                        )
                    } else {
                        scheduleTargetedIndexSync(sig.nodeId, 200L)
                    }
                    return
                }
                if (evType == "conversation-cleared" && !sig.nodeId.isNullOrBlank()) {
                    if (!sig.sessionId.isNullOrBlank()) {
                        // Go omits zero `clearedSequence` via omitempty: null means restored (0).
                        applyRemoteClearedCursor(sig.nodeId, sig.sessionId, sig.clearedSequence ?: 0L)
                    }
                    scheduleTargetedIndexSync(sig.nodeId, 200L)
                    return
                }
                if (evType == "session-context-reset" && !sig.nodeId.isNullOrBlank()) {
                    scheduleTargetedIndexSync(sig.nodeId, 100L)
                    val cid = sig.chatId?.takeIf { it.isNotBlank() }
                    if (cid != null) {
                        refreshChat(sig.nodeId, cid, streamIsPrivate(sig.nodeId, cid), showLoading = false)
                    }
                    return
                }
                if (evType == "delegations" && !sig.nodeId.isNullOrBlank()) {
                    scheduleTargetedIndexSync(sig.nodeId, 200L)
                    refreshMasterChatDelegationsIfNeeded()
                    val cid = sig.chatId?.takeIf { it.isNotBlank() }
                    if (cid != null) {
                        refreshChatDelegations(sig.nodeId, cid, streamIsPrivate(sig.nodeId, cid))
                    }
                    return
                }
                if (!sig.nodeId.isNullOrBlank()) {
                    val isWatchedChat = !sig.chatId.isNullOrBlank() &&
                        activeWatchedChatTarget?.first == sig.nodeId &&
                        activeWatchedChatTarget?.second == sig.chatId
                    val delayMs = nodeSignalIndexSyncDelayMs(
                        signal = sig,
                        watchedByChatStream = isWatchedChat,
                        knownLiveRuns = liveRunsByDevice[sig.nodeId].orEmpty(),
                        knownChatRecords = sig.chatId?.takeIf { it.isNotBlank() }?.let { cid ->
                            chatRecordsByKey[chatKey(sig.nodeId, cid, streamIsPrivate(sig.nodeId, cid))].orEmpty()
                        }.orEmpty(),
                    )
                    if (delayMs != null) {
                        scheduleTargetedIndexSync(sig.nodeId, delayMs)
                    }
                    val st = _state.value
                    val activeChat = st.activeChatRoute
                    val activeTopic = st.activeTopicRoute
                    if (activeTopic != null && activeTopic.deviceId == sig.nodeId) {
                        val matchesChat = sig.chatId.isNullOrBlank() || sig.chatId == activeTopic.chatId
                        if (matchesChat && !isWatchedChat) {
                            refreshTopic(activeTopic.deviceId, activeTopic.chatId, activeTopic.isPrivate, activeTopic.topicId, showLoading = false)
                        }
                    } else if (activeChat != null && activeChat.deviceId == sig.nodeId && !activeChat.chatId.isNullOrBlank()) {
                        val matchesChat = sig.chatId.isNullOrBlank() || sig.chatId == activeChat.chatId
                        if (matchesChat && !isWatchedChat) {
                            refreshChat(activeChat.deviceId, activeChat.chatId, activeChat.isPrivate, showLoading = false)
                        }
                    }
                    if (evType == "run" || evType == "run-updated" || evType == "delegation") {
                        val masterRow = MasterAgentIdentity.findMasterRow(st.feedRows)
                        if (masterRow != null && masterRow.device.id == sig.nodeId) {
                            refreshMasterChatDelegationsIfNeeded()
                        }
                    }
                } else {
                    refreshAll(silent = true)
                }
    }

    private fun applyRemoteReadEvent(
        deviceId: String,
        sessionId: String,
        readSequence: Long?,
        readAt: Long?,
        manualUnreadSequence: Long?,
        readAheadChanged: Boolean?,
    ) {
        val key = "$deviceId:$sessionId"
        val touch = nextRealtimeTouch(deviceId)
        sessionReadTouchSeq[key] = touch
        sessionManualTouchSeq[key] = touch
        var readCursorsChanged = false
        var clearedCursorsChanged = false
        var indexChanged = false
        var foundSession = false

        val nextReadSeq = readSequence ?: 0L
        if (nextReadSeq > 0L) {
            val cur = localReadCursors[key] ?: 0L
            if (nextReadSeq > cur) {
                localReadCursors[key] = nextReadSeq
                readCursorsChanged = true
            }
        }

        // Go omits zero `manualUnreadSequence` via omitempty: null on `conversation-read` means 0 (cleared).
        val nextManualSeq = manualUnreadSequence ?: 0L
        val normalizedManual = nextManualSeq.takeIf { it > 0L }
        if (nextManualSeq > 0L && pendingClearSyncByDevice[deviceId]?.get(sessionId) == null) {
            sessionClearTouchSeq[key] = touch
            if (localClearedCursors.remove(key) != null) clearedCursorsChanged = true
            if (localRestoreBase.remove(key) != null) clearedCursorsChanged = true
        }

        val currentRecords = indexByDevice[deviceId]
        var sessionChatId: String? = null
        if (currentRecords != null) {
            val idx = currentRecords.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (idx >= 0) {
                foundSession = true
                val prev = currentRecords[idx]
                sessionChatId = prev.chatId
                var updated = prev
                if (nextReadSeq > (updated.readSequence ?: 0L)) {
                    updated = updated.copy(readSequence = nextReadSeq)
                }
                if (readAt != null && readAt > (updated.readAt ?: 0L)) {
                    updated = updated.copy(readAt = readAt)
                }
                if (updated.manualUnreadSequence != normalizedManual) {
                    updated = updated.copy(manualUnreadSequence = normalizedManual)
                }
                if (nextManualSeq > 0L && (updated.clearedSequence ?: 0L) > 0L) {
                    updated = updated.copy(clearedSequence = null)
                }
                if (updated != prev) {
                    val mutable = currentRecords.toMutableList()
                    mutable[idx] = updated
                    indexByDevice[deviceId] = mutable
                    indexChanged = true
                    scope.launch { db.upsertRecords("index:$deviceId", listOf(updated)) }
                }
            }
        }

        if (nextReadSeq > 0L && nextManualSeq == 0L) {
            LiveProgressNotifier.cancelNotificationsForSession(
                context = appContext,
                deviceId = deviceId,
                sessionId = sessionId,
                chatId = sessionChatId,
            )
        }

        if (readCursorsChanged) {
            scope.launch { db.saveKV("local_read_cursors", localReadCursors.toMap()) }
        }
        if (clearedCursorsChanged) {
            scope.launch {
                db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
                db.saveKV("local_restore_base", localRestoreBase.toMap())
            }
        }
        if (readCursorsChanged || clearedCursorsChanged || indexChanged) {
            rebuildProjections()
            updateLiveProgressNotification()
        }
        if (!foundSession || readAheadChanged == true) {
            scheduleTargetedIndexSync(deviceId, 200L)
        }
    }

    private fun applyRemoteClearedCursor(deviceId: String, sessionId: String, seq: Long) {
        val key = "$deviceId:$sessionId"
        val touch = nextRealtimeTouch(deviceId)
        sessionClearTouchSeq[key] = touch
        var clearedCursorsChanged = false
        var indexChanged = false
        var foundSession = false

        if (seq <= 0L) {
            if (pendingClearSyncByDevice[deviceId]?.get(sessionId) == null) {
                if (localClearedCursors.remove(key) != null) clearedCursorsChanged = true
                if (localRestoreBase.remove(key) != null) clearedCursorsChanged = true
            }
            val currentRecords = indexByDevice[deviceId]
            if (currentRecords != null) {
                val idx = currentRecords.indexOfFirst { it.kind == "session" && it.id == sessionId }
                if (idx >= 0) {
                    foundSession = true
                    if ((currentRecords[idx].clearedSequence ?: 0L) > 0L) {
                        val updated = currentRecords[idx].copy(clearedSequence = null)
                        val mutable = currentRecords.toMutableList()
                        mutable[idx] = updated
                        indexByDevice[deviceId] = mutable
                        indexChanged = true
                        scope.launch { db.upsertRecords("index:$deviceId", listOf(updated)) }
                    }
                }
            }
            if (clearedCursorsChanged) {
                scope.launch {
                    db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
                    db.saveKV("local_restore_base", localRestoreBase.toMap())
                }
            }
            if (clearedCursorsChanged || indexChanged) {
                rebuildProjections()
            }
            scheduleTargetedIndexSync(deviceId, 200L)
            return
        }

        var recordedCleared: Long? = null
        val currentRecords = indexByDevice[deviceId]
        if (currentRecords != null) {
            val idx = currentRecords.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (idx >= 0) {
                foundSession = true
                val prevCleared = currentRecords[idx].clearedSequence ?: 0L
                val unreadSeq = currentRecords[idx].unreadSequence ?: 0L
                val prevRead = currentRecords[idx].readSequence ?: 0L
                if (seq > prevCleared || unreadSeq > prevRead) {
                    val updated = currentRecords[idx].copy(
                        clearedSequence = maxOf(seq, prevCleared),
                        readSequence = maxOf(prevRead, unreadSeq),
                    )
                    val mutable = currentRecords.toMutableList()
                    mutable[idx] = updated
                    indexByDevice[deviceId] = mutable
                    indexChanged = true
                    recordedCleared = maxOf(seq, prevCleared)
                    scope.launch { db.upsertRecords("index:$deviceId", listOf(updated)) }
                } else {
                    recordedCleared = prevCleared
                }
            }
        }

        if (foundSession) {
            val local = localClearedCursors[key]
            if (local != null && recordedCleared != null && pendingClearSyncByDevice[deviceId]?.get(sessionId) == null) {
                val base = localRestoreBase[key] ?: 0L
                if ((local == 0L && recordedCleared > base) || (local > 0L && recordedCleared >= local)) {
                    localClearedCursors.remove(key)
                    localRestoreBase.remove(key)
                    clearedCursorsChanged = true
                }
            }
        } else {
            val cur = localClearedCursors[key] ?: 0L
            if (seq > cur) {
                localClearedCursors[key] = seq
                clearedCursorsChanged = true
            }
            scheduleTargetedIndexSync(deviceId, 200L)
        }
        if (clearedCursorsChanged) {
            scope.launch {
                db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
                db.saveKV("local_restore_base", localRestoreBase.toMap())
            }
        }
        if (clearedCursorsChanged || indexChanged) {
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

    private fun isViewingConversation(key: String, topicId: String? = null): Boolean =
        isAppForeground && _state.value.showsConversation(key, topicId)

    private val liveItemTextFlows = ConcurrentHashMap<String, MutableStateFlow<String>>()

    fun liveItemTextFlow(runId: String, itemId: String, fallbackText: String): StateFlow<String> {
        val key = "$runId:$itemId"
        val existing = liveItemTextFlows[key]
        if (existing != null) {
            if (fallbackText.length > existing.value.length && fallbackText.startsWith(existing.value)) {
                existing.value = fallbackText
            }
            return existing.asStateFlow()
        }
        val created = MutableStateFlow(fallbackText)
        val raced = liveItemTextFlows.putIfAbsent(key, created)
        if (liveItemTextFlows.size > 128) {
            liveItemTextFlows.keys.firstOrNull { it != key }?.let { liveItemTextFlows.remove(it) }
        }
        return (raced ?: created).asStateFlow()
    }

    private fun syncLiveItemTextFlows(run: ArchiveRecord) {
        val prefix = "${run.id}:"
        if (isTerminalRunStatus(run.status) || run.superseded == true) {
            liveItemTextFlows.keys.removeAll { it.startsWith(prefix) }
            return
        }
        run.items.orEmpty().forEach { item ->
            if (item.id.isNotBlank()) {
                val flow = liveItemTextFlows["${run.id}:${item.id}"] ?: return@forEach
                val next = item.text.orEmpty()
                if (flow.value != next) {
                    flow.value = next
                }
            }
        }
    }

    private fun applyLiveTextProgress(env: PeerLiveProgressEnvelope) {
        val key = chatKey(env.nodeId, env.chatId, streamIsPrivate(env.nodeId, env.chatId))
        val records = chatRecordsByKey[key] ?: return
        val applied = liveProgress.applyDetailed(key, records, env.event) ?: return
        chatRecordsByKey[key] = applied.records
        val flowKey = "${applied.runId}:${applied.itemId}"
        val existingFlow = liveItemTextFlows[flowKey]
        if (existingFlow != null) {
            existingFlow.value = applied.nextText
        }
        // When an already-visible streaming text leaf is observing its dedicated
        // StateFlow, push the delta directly to that leaf without rebuilding
        // TimelineSnapshot or recomposing RootContainer / ComposerBar.
        if (applied.kind == "text" && applied.previousText.isNotBlank() && applied.nextText.isNotBlank() && existingFlow != null) {
            return
        }
        // Coalesce structural/fallback timeline projection rebuilds (~50ms).
        if (liveTimelineJob?.isActive == true) return
        liveTimelineJob = scope.launch {
            delay(50)
            rebuildActiveTimeline()
        }
    }

    private fun refreshActiveConversationForChat(deviceId: String, chatId: String, isPrivate: Boolean) {
        val activeTopic = _state.value.activeTopicRoute
        if (activeTopic != null && activeTopic.deviceId == deviceId && activeTopic.chatId == chatId) {
            refreshTopic(activeTopic.deviceId, activeTopic.chatId, activeTopic.isPrivate, activeTopic.topicId, showLoading = false)
        } else {
            refreshChat(deviceId, chatId, isPrivate, showLoading = false)
        }
    }

    private fun applySettledRunsToLiveAndIndex(deviceId: String, chatKey: String, incoming: List<ArchiveRecord>): Boolean {
        val terminalRunIds = mutableSetOf<String>()
        val latestTerminalBySession = mutableMapOf<String, ArchiveRecord>()
        val activeSessions = mutableSetOf<String>()
        val pendingReqSessions = mutableSetOf<String>()

        for (rec in incoming) {
            if (rec.kind == "request" && rec.status == "pending" && !rec.sessionId.isNullOrBlank()) {
                pendingReqSessions.add(rec.sessionId)
            } else if (rec.kind == "run") {
                val isTerm = isTerminalRunStatus(rec.status) || rec.superseded == true
                if (isTerm) {
                    terminalRunIds.add(rec.id)
                    if (rec.superseded != true && !rec.sessionId.isNullOrBlank()) {
                        val existing = latestTerminalBySession[rec.sessionId]
                        if (existing == null || (rec.sequence ?: 0L) >= (existing.sequence ?: 0L)) {
                            latestTerminalBySession[rec.sessionId] = rec
                        }
                    }
                } else if (rec.superseded != true && blocksClearingRunStatus(rec.status) && !rec.sessionId.isNullOrBlank()) {
                    activeSessions.add(rec.sessionId)
                }
            }
        }
        if (terminalRunIds.isEmpty()) return false

        var changed = false
        liveRunsByDevice[deviceId]?.let { live ->
            val filtered = live.filterNot { it.id in terminalRunIds }
            if (filtered.size != live.size) {
                liveRunsByDevice[deviceId] = filtered
                changed = true
            }
        }
        liveRunsByDevice[deviceId].orEmpty().forEach { r ->
            if (r.superseded != true && !r.sessionId.isNullOrBlank() && (blocksClearingRunStatus(r.status) || (r.pendingCount ?: 0) > 0)) {
                activeSessions.add(r.sessionId)
            }
        }
        chatRecordsByKey[chatKey].orEmpty().forEach { r ->
            if (r.kind == "run" && r.superseded != true && r.id !in terminalRunIds && !r.sessionId.isNullOrBlank() && blocksClearingRunStatus(r.status)) {
                activeSessions.add(r.sessionId)
            }
        }

        val idxRecords = indexByDevice[deviceId]?.toMutableList()
        if (idxRecords != null && latestTerminalBySession.isNotEmpty()) {
            val persistedIndex = mutableListOf<ArchiveRecord>()
            for ((sid, termRun) in latestTerminalBySession) {
                if (sid in activeSessions) continue
                val pos = idxRecords.indexOfFirst { it.kind == "session" && it.id == sid }
                if (pos < 0) continue
                val prev = idxRecords[pos]
                val hasPending = sid in pendingReqSessions
                var next = prev
                if (!next.activeStatus.isNullOrBlank() && (blocksClearingRunStatus(next.activeStatus) || next.activeStatus == "paused")) {
                    if (!(next.activeStatus == "waiting_user" && hasPending)) {
                        next = next.copy(activeStatus = null)
                    }
                }
                if (!hasPending && (next.pendingCount ?: 0) > 0) {
                    next = next.copy(pendingCount = null)
                }
                val uSeq = termRun.unreadSequence ?: 0L
                if (uSeq > (next.unreadSequence ?: 0L)) {
                    next = next.copy(unreadSequence = uSeq)
                }
                val fin = termRun.finishedAt?.takeIf { it.isNotBlank() }
                if (fin != null && LeverDate.timestamp(fin) > LeverDate.timestamp(next.finishedAt)) {
                    next = next.copy(finishedAt = fin)
                }
                val rawAct = fin ?: termRun.updatedAt?.takeIf { it.isNotBlank() }
                if (rawAct != null && LeverDate.timestamp(rawAct) > LeverDate.timestamp(next.messageAt)) {
                    next = next.copy(messageAt = rawAct)
                }
                val replyText = termRun.items.orEmpty()
                    .lastOrNull { it.kind == "text" && it.displayText.isNotBlank() }
                    ?.displayText?.trim()?.take(160)
                    ?: termRun.error?.trim()?.takeIf { it.isNotEmpty() }?.take(160)
                if (!replyText.isNullOrEmpty() && LeverDate.timestamp(rawAct) >= LeverDate.timestamp(next.messageAt) - 1.0) {
                    next = next.copy(preview = replyText)
                }
                if (next != prev) {
                    idxRecords[pos] = next
                    persistedIndex.add(next)
                    changed = true
                }
            }
            if (persistedIndex.isNotEmpty()) {
                indexByDevice[deviceId] = idxRecords
                scope.launch { db.upsertRecords("index:$deviceId", persistedIndex) }
            }
        }
        return changed
    }

    private fun pruneStaleQueuedForIncoming(chatKey: String, incoming: List<ArchiveRecord>) {
        val staleIds = mutableSetOf<String>()
        val touchedSessions = mutableSetOf<String>()
        for (rec in incoming) {
            if (rec.kind != "run") continue
            if (rec.superseded == true || rec.status != "queued") {
                staleIds.add(rec.id)
                rec.sessionId?.takeIf { it.isNotBlank() }?.let { touchedSessions.add(it) }
            }
            if (rec.superseded != true) {
                rec.items.orEmpty().forEach { item ->
                    if (item.kind == "user" && item.id.isNotBlank()) {
                        staleIds.add(item.id)
                        rec.sessionId?.takeIf { it.isNotBlank() }?.let { touchedSessions.add(it) }
                    }
                }
            }
        }
        if (staleIds.isEmpty()) return
        queuedRunsByKey[chatKey]?.let { cur ->
            val next = cur.filterNot { it.id in staleIds }
            if (next.size != cur.size) queuedRunsByKey[chatKey] = next
        }
        val prefix = "$chatKey|"
        val topicKeys = if (touchedSessions.isEmpty()) {
            queuedRunsByTopicKey.keys.filter { it.startsWith(prefix) }
        } else {
            touchedSessions.map { "$chatKey|$it" }
        }
        for (tKey in topicKeys) {
            queuedRunsByTopicKey[tKey]?.let { cur ->
                val next = cur.filterNot { it.id in staleIds }
                if (next.size != cur.size) queuedRunsByTopicKey[tKey] = next
            }
        }
    }

    private fun applyChatStreamEvent(env: PeerChatStreamEnvelope) {
        val ev = env.event
        val isPrivate = streamIsPrivate(env.nodeId, env.chatId)
        val key = chatKey(env.nodeId, env.chatId, isPrivate)
        val evType = ev.type.orEmpty()

        // Detect Host DB epoch reset immediately.
        if (!ev.epoch.isNullOrBlank()) {
            val knownEpoch = syncCursorByDevice[env.nodeId]?.epoch
            if (!knownEpoch.isNullOrBlank() && knownEpoch != ev.epoch) {
                scope.launch {
                    handleDeviceEpochReset(env.nodeId)
                    syncCursorByDevice.remove(env.nodeId)
                    db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
                    rebuildProjections()
                    scheduleTargetedIndexSync(env.nodeId, 50L)
                    refreshActiveConversationForChat(env.nodeId, env.chatId, isPrivate)
                }
                return
            }
        }

        if (evType == "session-runtime") {
            return
        }
        if (evType == "reset" || evType == "queue" || evType == "queued" || evType == "comparison" || evType == "topic-created" || evType == "session-context-reset" || evType == "delegations") {
            if (evType == "topic-created" || evType == "session-context-reset" || evType == "delegations") {
                scheduleTargetedIndexSync(env.nodeId, 100L)
            }
            if (evType == "delegations") {
                refreshChatDelegations(env.nodeId, env.chatId, isPrivate)
                refreshMasterChatDelegationsIfNeeded()
            }
            refreshActiveConversationForChat(env.nodeId, env.chatId, isPrivate)
            return
        }
        if (evType == "conversation-read" && !ev.sessionId.isNullOrBlank()) {
            applyRemoteReadEvent(
                deviceId = env.nodeId,
                sessionId = ev.sessionId,
                readSequence = ev.readSequence,
                readAt = ev.readAt,
                manualUnreadSequence = ev.manualUnreadSequence,
                readAheadChanged = ev.readAheadChanged,
            )
            return
        }
        if (evType == "conversation-cleared") {
            if (!ev.sessionId.isNullOrBlank()) {
                // Go omits zero `clearedSequence` via omitempty: null means restored (0).
                applyRemoteClearedCursor(env.nodeId, ev.sessionId, ev.clearedSequence ?: 0L)
            }
            scheduleTargetedIndexSync(env.nodeId, 200L)
            return
        }
        if (evType == "script-notification" && ev.scriptNotification != null) {
            handleScriptNotification(ev.scriptNotification)
            return
        }

        val list = chatRecordsByKey[key]?.toMutableList() ?: mutableListOf()
        val persisted = mutableListOf<ArchiveRecord>()
        val persistedIndex = mutableListOf<ArchiveRecord>()
        var changed = false
        var needsProjectionsRebuild = false
        var needsAuthoritativeResync = false
        var terminalRunRecord: ArchiveRecord? = null
        var updatedConversationRecord: ArchiveRecord? = null

        ev.run?.toRecord()?.let { rawRec ->
            val i = list.indexOfFirst { it.kind == "run" && it.id == rawRec.id }
            val rec = if (i >= 0) LiveTextProgress.preserveActiveRunProgress(list[i], rawRec) else rawRec
            if (i >= 0) list[i] = rec else list.add(rec)
            syncLiveItemTextFlows(rec)
            persisted.add(rec)
            changed = true
            if (isTerminalRunStatus(rec.status) || rec.superseded == true) {
                terminalRunRecord = rec
                needsAuthoritativeResync = true
                needsProjectionsRebuild = true
            }
        }
        ev.request?.toRecord()?.let { rec ->
            val i = list.indexOfFirst { it.kind == "request" && it.id == rec.id }
            if (i >= 0) list[i] = rec else list.add(rec)
            persisted.add(rec)
            applyOverviewRequestUpdate(env.nodeId, rec)
            if (rec.status != "pending") {
                LiveProgressNotifier.cancelNotificationsForRequest(appContext, env.nodeId, requestId = rec.id)
            }
            needsProjectionsRebuild = true
            changed = true
        }
        ev.conversation?.toRecord()?.let { rec ->
            val i = list.indexOfFirst { it.kind == "session" && it.id == rec.id }
            val updated = if (i >= 0) {
                val merged = mergeSessionRecord(list[i], rec, preserveLiveStatus = true)
                if (evType == "session-evidences") merged.copy(evidences = rec.evidences) else merged
            } else {
                rec
            }
            if (i >= 0) list[i] = updated else list.add(updated)
            persisted.add(updated)
            updatedConversationRecord = updated

            val idxList = indexByDevice[env.nodeId]?.toMutableList()
            if (idxList != null) {
                val idxPos = idxList.indexOfFirst { it.kind == "session" && it.id == rec.id }
                val idxUpdated = if (idxPos >= 0) {
                    val idxMerged = mergeSessionRecord(idxList[idxPos], rec, preserveLiveStatus = true)
                    if (evType == "session-evidences") idxMerged.copy(evidences = rec.evidences) else idxMerged
                } else {
                    rec
                }
                if (idxPos >= 0) idxList[idxPos] = idxUpdated else idxList.add(idxUpdated)
                indexByDevice[env.nodeId] = idxList
                persistedIndex.add(idxUpdated)
            }
            needsProjectionsRebuild = true
            changed = true
        }

        if (changed) {
            chatRecordsByKey[key] = list
            pruneStaleQueuedForIncoming(key, persisted)
            if (applySettledRunsToLiveAndIndex(env.nodeId, key, persisted)) {
                needsProjectionsRebuild = true
            }
            reconcilePendingSends(env.nodeId, env.chatId, isPrivate)
            if (persisted.isNotEmpty()) {
                val toPersist = persisted.toList()
                scope.launch { db.upsertRecords("chat:$key", toPersist) }
            }
            if (persistedIndex.isNotEmpty()) {
                val toPersistIdx = persistedIndex.toList()
                scope.launch { db.upsertRecords("index:${env.nodeId}", toPersistIdx) }
            }
            if (needsProjectionsRebuild) {
                rebuildProjections()
                updateLiveProgressNotification()
            } else {
                rebuildActiveTimeline()
            }

            // Auto-mark-read when a run finishes or conversation unread advances in the currently visible chat/topic.
            val finishedRun = terminalRunRecord
            if (finishedRun != null && finishedRun.superseded != true) {
                val sid = finishedRun.sessionId
                val sess = indexByDevice[env.nodeId]?.firstOrNull { it.kind == "session" && it.id == sid }
                    ?: list.firstOrNull { it.kind == "session" && it.id == sid }
                val topicIdForCheck = if (sess?.type == "topic") sess.id else null
                if (sess != null && isViewingConversation(key, topicIdForCheck)) {
                    val boosted = if ((finishedRun.unreadSequence ?: 0L) > (sess.unreadSequence ?: 0L)) {
                        sess.copy(unreadSequence = finishedRun.unreadSequence)
                    } else sess
                    markSessionReadIfNeeded(env.nodeId, boosted)
                }
            } else if (updatedConversationRecord != null) {
                val conv = updatedConversationRecord!!
                val topicIdForCheck = if (conv.type == "topic") conv.id else null
                if (isViewingConversation(key, topicIdForCheck)) {
                    markSessionReadIfNeeded(env.nodeId, conv)
                }
            }
        }

        if (needsAuthoritativeResync) {
            scheduleTargetedIndexSync(env.nodeId, 180L)
            refreshActiveConversationForChat(env.nodeId, env.chatId, isPrivate)
        } else if (!changed && evType.isNotBlank()) {
            refreshActiveConversationForChat(env.nodeId, env.chatId, isPrivate)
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

    fun comparisonKey(deviceId: String, comparisonId: String): String = "$deviceId:$comparisonId"

    suspend fun loadComparisonResults(deviceId: String, comparisonId: String, silent: Boolean = false) {
        val space = _state.value.spacePath ?: return
        val key = comparisonKey(deviceId, comparisonId)
        if (!silent) {
            _state.update { it.copy(loadingComparisonKeys = it.loadingComparisonKeys + key) }
        }
        try {
            val resp = LeverBridge.request<PeerComparisonResponse>(
                "GET",
                "$space/nodes/$deviceId/comparisons/${enc(comparisonId)}?steps=lazy",
            )
            val reqsByRun = resp.requests.orEmpty().map { it.toRecord() }.groupBy { it.runId.orEmpty() }
            val items = resp.results.map { entry ->
                val runRec = entry.run.toRecord()
                ComparisonResultItem(
                    session = entry.session.toRecord(),
                    run = runRec,
                    requests = reqsByRun[runRec.id].orEmpty(),
                    workingCopyState = entry.workingCopyState,
                    workingCopyError = entry.workingCopyError,
                )
            }
            _state.update {
                it.copy(
                    comparisonResultsByKey = it.comparisonResultsByKey + (key to items),
                    loadingComparisonKeys = it.loadingComparisonKeys - key,
                )
            }
        } catch (_: Throwable) {
            _state.update { it.copy(loadingComparisonKeys = it.loadingComparisonKeys - key) }
        }
    }

    suspend fun preflightAdoptComparison(
        deviceId: String,
        comparisonId: String,
        sessionId: String,
    ): Result<ComparisonAdoptPreflight> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        LeverBridge.request<ComparisonAdoptPreflight>(
            "GET",
            "$space/nodes/$deviceId/comparisons/${enc(comparisonId)}/adopt-preflight?sessionId=${enc(sessionId)}",
        )
    }

    private fun applyComparisonDecisionInPlace(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        updated: ComparisonRecord,
    ) {
        val key = chatKey(deviceId, updated.chatId.ifEmpty { chatId }, isPrivate)
        val existing = comparisonsByKey[key].orEmpty().filterNot { it.id == updated.id }
        comparisonsByKey[key] = (existing + updated).sortedBy { it.sequence }
        rebuildActiveTimeline()
    }

    suspend fun adoptComparison(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        comparisonId: String,
        sessionId: String,
        strategy: String? = null,
    ): Result<ComparisonRecord> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.requestTyped<ComparisonAdoptBody, ComparisonRecord>(
            "POST",
            "$space/nodes/$deviceId/comparisons/${enc(comparisonId)}/adopt",
            ComparisonAdoptBody(sessionId = sessionId, strategy = strategy),
        )
        applyComparisonDecisionInPlace(deviceId, chatId, isPrivate, updated)
        loadComparisonResults(deviceId, comparisonId, silent = true)
        updated
    }

    suspend fun discardComparison(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        comparisonId: String,
    ): Result<ComparisonRecord> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.request<ComparisonRecord>(
            "POST",
            "$space/nodes/$deviceId/comparisons/${enc(comparisonId)}/discard",
            "{}",
        )
        applyComparisonDecisionInPlace(deviceId, chatId, isPrivate, updated)
        loadComparisonResults(deviceId, comparisonId, silent = true)
        updated
    }

    private fun applySessionContextResetsInPlace(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        resets: List<ContextReset>?,
    ) {
        val normalized = resets?.takeIf { it.isNotEmpty() }
        indexByDevice[deviceId]?.let { existing ->
            val pos = existing.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (pos >= 0) {
                val next = existing.toMutableList()
                next[pos] = next[pos].copy(contextResets = normalized)
                indexByDevice[deviceId] = next
            }
        }
        val key = chatKey(deviceId, chatId, isPrivate)
        chatRecordsByKey[key]?.let { existing ->
            val pos = existing.indexOfFirst { it.kind == "session" && it.id == sessionId }
            if (pos >= 0) {
                val next = existing.toMutableList()
                next[pos] = next[pos].copy(contextResets = normalized)
                chatRecordsByKey[key] = next
            }
        }
        rebuildActiveTimeline()
    }

    suspend fun resetSessionContext(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        mode: String = "summary",
        expectEpoch: Int? = null,
    ): Result<ContextResetResult> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val res = try {
            LeverBridge.requestTyped<ContextResetInput, ContextResetResult>(
                "POST",
                "$space/nodes/$deviceId/sessions/${enc(sessionId)}/context-reset",
                ContextResetInput(mode = mode, expectEpoch = expectEpoch),
            )
        } catch (t: Throwable) {
            val msg = t.message.orEmpty()
            if ("404" in msg || "405" in msg || "501" in msg || "not found" in msg.lowercase()) {
                error(
                    L(
                        "当前电脑端 Lever 版本暂不支持整理上下文，请先升级桌面端",
                        "Your desktop Lever version doesn't support context reset yet. Please update desktop Lever.",
                    ),
                )
            }
            throw t
        }
        if (res.session != null) {
            applySessionContextResetsInPlace(deviceId, chatId, isPrivate, sessionId, res.session.contextResets)
        } else if (res.reset != null) {
            val key = chatKey(deviceId, chatId, isPrivate)
            val existing = chatRecordsByKey[key]?.firstOrNull { it.kind == "session" && it.id == sessionId }?.contextResets
                ?: indexByDevice[deviceId]?.firstOrNull { it.kind == "session" && it.id == sessionId }?.contextResets
                ?: emptyList()
            val merged = existing.filterNot { it.id == res.reset.id } + res.reset
            applySessionContextResetsInPlace(deviceId, chatId, isPrivate, sessionId, merged)
        }
        refreshChat(deviceId, chatId, isPrivate, showLoading = false)
        res
    }

    suspend fun undoSessionContextReset(
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
        sessionId: String,
        resetId: String,
    ): Result<ArchiveRecord> = runCatching {
        val space = _state.value.spacePath ?: error(L("当前未连接空间", "Not connected to a space"))
        val updated = LeverBridge.requestTyped<UndoContextResetInput, PeerIndex.Session>(
            "POST",
            "$space/nodes/$deviceId/sessions/${enc(sessionId)}/context-reset/undo",
            UndoContextResetInput(resetId = resetId),
        )
        val rec = updated.toRecord().let { if (isPrivate) it.copy(privateFlag = true) else it }
        applySessionContextResetsInPlace(deviceId, chatId, isPrivate, sessionId, rec.contextResets)
        refreshChat(deviceId, chatId, isPrivate, showLoading = false)
        rec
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

    fun onlineAgentsForForward(): List<Triple<DeviceInfo, ArchiveRecord, ArchiveRecord?>> {
        val result = mutableListOf<Triple<DeviceInfo, ArchiveRecord, ArchiveRecord?>>()
        for (dev in _state.value.devices) {
            if (!dev.online || dev.draining || !hasNativeOwner(dev.id)) continue
            val records = indexByDevice[dev.id].orEmpty()
            val agents = records
                .filter { it.kind == "agent" && it.archived != true }
                .sortedBy { it.title.orEmpty().lowercase() }
            for (agent in agents) {
                result.add(Triple(dev, agent, canonicalMainChat(dev.id, agent.id)))
            }
        }
        return result
    }

    fun isChannelChat(deviceId: String, chatId: String?): Boolean {
        if (chatId.isNullOrBlank()) return false
        return indexByDevice[deviceId].orEmpty().any { it.id == chatId && !it.channel.isNullOrBlank() }
    }

    fun isChannelSession(deviceId: String, chatId: String?, sessionId: String?): Boolean {
        val records = indexByDevice[deviceId].orEmpty()
        if (!sessionId.isNullOrBlank() && records.any { it.kind == "session" && it.id == sessionId && !it.channel.isNullOrBlank() }) {
            return true
        }
        return isChannelChat(deviceId, chatId)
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
            openChat(ChatRoute(deviceId, resolvedAgentId, resolvedChatId, isPrivate, scope = ChatViewScope.SINGLE_CHAT))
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
                        "当前版本已下线 Lever Hub，请改用 Lever Cloud、自建中继或局域网直连配对",
                        "Lever Hub is no longer supported. Use Lever Cloud, Self-hosted Relay, or LAN direct pairing instead.",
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

    private suspend fun cleanupDeviceData(deviceId: String) {
        if (deviceId.isBlank()) return
        historyRevisions.invalidate(deviceId)
        targetedIndexSyncJobs.remove(deviceId)?.cancel()
        targetedIndexSyncDelayMs.remove(deviceId)
        val colonPrefix = "$deviceId:"
        val pipePrefix = "$deviceId|"

        indexByDevice.remove(deviceId)
        liveRunsByDevice.remove(deviceId)
        overviewRequestsByDevice.remove(deviceId)
        chatRecordsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        chatDelegationsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        queuedRunsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        queuedRunsByTopicKey.keys.removeAll { it.startsWith(pipePrefix) }
        comparisonsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        nextBeforeMain.keys.removeAll { it.startsWith(pipePrefix) }
        nextBeforeTopic.keys.removeAll { it.startsWith(pipePrefix) }
        loadedTailKeys.removeAll { it.startsWith(pipePrefix) }
        reachedStartMainKeys.removeAll { it.startsWith(pipePrefix) }
        activeWatchedSessionIdsByDevice.remove(deviceId)
        if (activeWatchedChatTarget?.first == deviceId) {
            activeWatchedChatTarget = null
            LeverBridge.stopWatchChat()
        }
        liveProgress.clearDevice(deviceId)
        pendingSends.removeAll { it.deviceId == deviceId }
        deviceIndexSyncMutex.remove(deviceId)
        realtimeSessionTouchSeq.remove(deviceId)
        sessionReadTouchSeq.keys.removeAll { it.startsWith(colonPrefix) }
        bidirectionalMainReadSyncedSeq.keys.removeAll { it.startsWith(colonPrefix) }
        sessionManualTouchSeq.keys.removeAll { it.startsWith(colonPrefix) }
        sessionClearTouchSeq.keys.removeAll { it.startsWith(colonPrefix) }

        val readRemoved = localReadCursors.keys.removeAll { it.startsWith(colonPrefix) }
        val clearedRemoved = localClearedCursors.keys.removeAll { it.startsWith(colonPrefix) }
        val restoreRemoved = localRestoreBase.keys.removeAll { it.startsWith(colonPrefix) }
        val pinRemoved = localPinOverrides.keys.removeAll { it.startsWith(colonPrefix) }
        syncOutboxByDevice.remove(deviceId)
        val ackedRemoved = lastAckedMutationIdByDevice.remove(deviceId) != null
        val failedSendRemoved = failedSendCommandIds.keys.removeAll { it.startsWith(pipePrefix) }
        val cursorRemoved = syncCursorByDevice.remove(deviceId) != null
        pendingReadSyncByDevice.remove(deviceId)
        pendingClearSyncByDevice.remove(deviceId)
        pendingPinSyncByDevice.remove(deviceId)
        readReconcileBackoffMs.keys.removeAll { it.startsWith(colonPrefix) }
        clearReconcileBackoffMs.keys.removeAll { it.startsWith(colonPrefix) }
        pinReconcileBackoffMs.keys.removeAll { it.startsWith(colonPrefix) }

        if (readRemoved) db.saveKV("local_read_cursors", localReadCursors.toMap())
        if (clearedRemoved) db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
        if (restoreRemoved) db.saveKV("local_restore_base", localRestoreBase.toMap())
        if (pinRemoved) db.saveKV("local_pin_overrides", localPinOverrides.toMap())
        if (ackedRemoved) db.saveKV("last_acked_mutation_by_device", HashMap(lastAckedMutationIdByDevice))
        if (failedSendRemoved) db.saveKV("failed_send_command_ids", failedSendCommandIds.toMap())
        if (cursorRemoved) db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
        db.deleteDeviceAll(deviceId)

        var draftsChanged = false
        var usageChanged = false
        _state.update { st ->
            val nextDrafts = st.composerDrafts.filterKeys { !it.startsWith(pipePrefix) }
            draftsChanged = nextDrafts.size != st.composerDrafts.size
            val nextUsage = st.usageByDevice - deviceId
            usageChanged = nextUsage.size != st.usageByDevice.size
            val closeChat = st.activeChatRoute?.deviceId == deviceId
            val closeTopic = st.activeTopicRoute?.deviceId == deviceId
            st.copy(
                activeChatRoute = if (closeChat) null else st.activeChatRoute,
                activeTopicRoute = if (closeTopic) null else st.activeTopicRoute,
                activeTimeline = if (closeChat || closeTopic) TimelineSnapshot() else st.activeTimeline,
                activeDrawer = if (closeChat || closeTopic) AgentDrawerData() else st.activeDrawer,
                loadingChatKeys = st.loadingChatKeys.filterNot { it.startsWith(pipePrefix) || it.startsWith("agent:$colonPrefix") }.toSet(),
                loadingOlderKeys = st.loadingOlderKeys.filterNot { it.startsWith(pipePrefix) || it.startsWith("agent:$colonPrefix") }.toSet(),
                topicErrorByKey = st.topicErrorByKey.filterKeys { !it.startsWith(pipePrefix) },
                hasMoreMainByKey = st.hasMoreMainByKey.filterKeys { !it.startsWith(pipePrefix) },
                hasMoreTopicByKey = st.hasMoreTopicByKey.filterKeys { !it.startsWith(pipePrefix) },
                runStepsByKey = st.runStepsByKey.filterKeys { !it.startsWith(colonPrefix) },
                loadingRunStepsKeys = st.loadingRunStepsKeys.filterNot { it.startsWith(colonPrefix) }.toSet(),
                providersByDevice = st.providersByDevice - deviceId,
                starredModelsByDevice = st.starredModelsByDevice - deviceId,
                skillsByScopeKey = st.skillsByScopeKey.filterKeys { !it.startsWith(pipePrefix) },
                composerDrafts = nextDrafts,
                usageByDevice = nextUsage,
                usageLoadingDevices = st.usageLoadingDevices - deviceId,
                usageErrorByDevice = st.usageErrorByDevice - deviceId,
                scriptDecisionsByDevice = st.scriptDecisionsByDevice - deviceId,
                busyScriptDecisionIds = st.busyScriptDecisionIds.filterNot { it.startsWith(colonPrefix) }.toSet(),
                masterSnoozedAutomationsMs = st.masterSnoozedAutomationsMs.filterKeys { !it.startsWith(colonPrefix) },
            )
        }
        if (draftsChanged) db.saveKV("composer_drafts", _state.value.composerDrafts)
        if (usageChanged) db.saveKV("usage_overview_by_device", _state.value.usageByDevice)
    }

    private suspend fun handleDeviceEpochReset(deviceId: String): Long {
        val historyRevision = historyRevisions.invalidate(deviceId)
        val colonPrefix = "$deviceId:"
        val pipePrefix = "$deviceId|"
        chatRecordsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        chatDelegationsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        queuedRunsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        queuedRunsByTopicKey.keys.removeAll { it.startsWith(pipePrefix) }
        comparisonsByKey.keys.removeAll { it.startsWith(pipePrefix) }
        nextBeforeMain.keys.removeAll { it.startsWith(pipePrefix) }
        nextBeforeTopic.keys.removeAll { it.startsWith(pipePrefix) }
        loadedTailKeys.removeAll { it.startsWith(pipePrefix) }
        reachedStartMainKeys.removeAll { it.startsWith(pipePrefix) }
        liveProgress.clearDevice(deviceId)
        val pinRemoved = localPinOverrides.keys.removeAll { it.startsWith(colonPrefix) }
        if (syncOutboxByDevice.remove(deviceId) != null) {
            db.deleteDeviceSyncMutations(deviceId)
        }
        if (lastAckedMutationIdByDevice.remove(deviceId) != null) {
            db.saveKV("last_acked_mutation_by_device", HashMap(lastAckedMutationIdByDevice))
        }
        pendingPinSyncByDevice.remove(deviceId)
        pinReconcileBackoffMs.keys.removeAll { it.startsWith(colonPrefix) }
        if (pinRemoved) db.saveKV("local_pin_overrides", localPinOverrides.toMap())
        resetDeviceLocalCursorsForEpochChange(deviceId)
        db.deleteDeviceChatCaches(deviceId)
        _state.update { st ->
            st.copy(
                hasMoreMainByKey = st.hasMoreMainByKey.filterKeys { !it.startsWith(pipePrefix) },
                hasMoreTopicByKey = st.hasMoreTopicByKey.filterKeys { !it.startsWith(pipePrefix) },
                runStepsByKey = st.runStepsByKey.filterKeys { !it.startsWith(colonPrefix) },
                loadingRunStepsKeys = st.loadingRunStepsKeys.filterNot { it.startsWith(colonPrefix) }.toSet(),
                topicErrorByKey = st.topicErrorByKey.filterKeys { !it.startsWith(pipePrefix) },
            )
        }
        return historyRevision
    }

    private suspend fun resetAfterUnpair(banner: String?) {
        workspaceRevision++
        refreshJob?.cancel()
        refreshJob = null
        pendingRefreshAfter = null
        pollJob?.cancel()
        pollJob = null
        liveTimelineJob?.cancel()
        liveTimelineJob = null
        targetedIndexSyncJobs.values.forEach { it.cancel() }
        targetedIndexSyncJobs.clear()
        targetedIndexSyncDelayMs.clear()

        val status = runCatching { LeverBridge.status() }.getOrDefault(CoreStatus())
        if (status.paired) {
            // Remaining Cloud / direct peers stay intact after removing a peer:
            // prune stale peer caches, reset push state, and resume live sync.
            val keepPeers = (status.directPeerIds.orEmpty() + status.cloudPeerIds.orEmpty()).toSet()
            val allKnown = (indexByDevice.keys + _state.value.devices.map { it.id }).toSet()
            for (removed in allKnown - keepPeers) {
                cleanupDeviceData(removed)
            }
            worksStore.pruneRemovedDevices(keepPeers)
            LeverFirebaseManager.clear(appContext)
            LiveProgressNotifier.dismiss(appContext)
            _state.update {
                it.copy(
                    coreStatus = status,
                    account = null,
                    isSyncing = false,
                    errorMessage = null,
                )
            }
            runCatching { LeverBridge.setWatch(true) }
            syncActiveChatWatch(forceRestart = true)
            refreshAll(silent = false)
            loadPushSettings()
            worksStore.bootstrap()
            banner?.let { showBanner(it) }
            return
        }
        activeWatchedChatTarget = null
        LeverBridge.stopWatchChat()
        refreshEventJob?.cancel()
        refreshEventJob = null
        draftSaveJob?.cancel()
        draftSaveJob = null
        draftProjectionJob?.cancel()
        draftProjectionJob = null
        chatRefreshJobs.values.forEach { it.cancel() }
        chatRefreshJobs.clear()
        chatRefreshPending.clear()
        topicRefreshJobs.values.forEach { it.cancel() }
        topicRefreshJobs.clear()
        topicRefreshPending.clear()
        indexByDevice.clear()
        liveRunsByDevice.clear()
        overviewRequestsByDevice.clear()
        chatRecordsByKey.clear()
        chatDelegationsByKey.clear()
        queuedRunsByKey.clear()
        queuedRunsByTopicKey.clear()
        comparisonsByKey.clear()
        nextBeforeMain.clear()
        nextBeforeTopic.clear()
        loadedTailKeys.clear()
        reachedStartMainKeys.clear()
        activeWatchedSessionIdsByDevice.clear()
        liveProgress.clearAll()
        localReadCursors.clear()
        localClearedCursors.clear()
        localRestoreBase.clear()
        localPinOverrides.clear()
        syncOutboxByDevice.clear()
        lastAckedMutationIdByDevice.clear()
        inFlightOutboxFlushDevices.clear()
        pendingReadSyncByDevice.clear()
        pendingClearSyncByDevice.clear()
        pendingPinSyncByDevice.clear()
        readReconcileBackoffMs.clear()
        clearReconcileBackoffMs.clear()
        pinReconcileBackoffMs.clear()
        realtimeSessionTouchSeq.clear()
        sessionReadTouchSeq.clear()
        bidirectionalMainReadSyncedSeq.clear()
        sessionManualTouchSeq.clear()
        sessionClearTouchSeq.clear()
        failedSendCommandIds.clear()
        syncCursorByDevice.clear()
        deviceIndexSyncMutex.clear()
        pendingSends.clear()
        pendingPushNotice = null
        worksStore.clearAll()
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
                isSyncing = false,
                errorMessage = null,
                activeChatRoute = null,
                activeTopicRoute = null,
                activeTimeline = TimelineSnapshot(),
                activeDrawer = AgentDrawerData(),
                loadingChatKeys = emptySet(),
                loadingOlderKeys = emptySet(),
                topicErrorByKey = emptyMap(),
                hasMoreMainByKey = emptyMap(),
                hasMoreTopicByKey = emptyMap(),
                runStepsByKey = emptyMap(),
                loadingRunStepsKeys = emptySet(),
                providersByDevice = emptyMap(),
                starredModelsByDevice = emptyMap(),
                skillsByScopeKey = emptyMap(),
                composerDrafts = emptyMap(),
                usageByDevice = emptyMap(),
                usageLoadingDevices = emptySet(),
                usageErrorByDevice = emptyMap(),
                scriptDecisionsByDevice = emptyMap(),
                busyScriptDecisionIds = emptySet(),
                pendingAttentionRequests = emptyList(),
                masterResolvedReceipts = emptyList(),
                masterPadSummary = null,
                masterSnoozedAutomationsMs = emptyMap(),
                masterOptimisticDismissedIds = emptySet(),
            )
        }
        banner?.let { showBanner(it) }
    }

    private var backgroundedAtMs: Long = 0L
    private val syncCursorByDevice = ConcurrentHashMap<String, SyncCursor>()
    private val historyRevisions = HistoryRevisions()
    private val deviceIndexSyncMutex = ConcurrentHashMap<String, Mutex>()
    private val readReconcileBackoffMs = mutableMapOf<String, Long>()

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
        if (_state.value.credentialStorageError != null) {
            retryCredentialStorageBootstrap()
            return
        }
        if (!_state.value.isPaired) return
        val bgDuration = if (backgroundedAtMs > 0L) System.currentTimeMillis() - backgroundedAtMs else 0L
        backgroundedAtMs = 0L
        val hadPendingNetChange = pendingNetworkChangeOnForeground
        pendingNetworkChangeOnForeground = false
        lifecycleJob = scope.launch {
            refreshEventJob?.cancel()
            refreshEventJob = null
            if (hadPendingNetChange) {
                withContext(Dispatchers.IO) { runCatching { LeverBridge.networkChanged() } }
            } else {
                runCatching { LeverBridge.prepareReconnect(bgDuration >= 30_000L) }
            }
            if (!isActive || !isAppForeground) return@launch
            runCatching { LeverBridge.setWatch(true) }
            // Re-attach chat stream watch immediately alongside setWatch(true), never stuck behind /api/me.
            syncActiveChatWatch(forceRestart = true)
            if (!isActive || !isAppForeground) return@launch
            refreshAll(silent = true, forceReconnect = false)
            worksStore.refreshAll(silent = true)
            startPollingLoop()
            syncPushStateOnForeground()
        }
    }

    private suspend fun syncPushStateOnForeground() {
        if (!_state.value.isPaired) return
        val (targets, settings) = coroutineScope {
            val targetsDeferred = async {
                runCatching { LeverBridge.request<PushTargets>("GET", "/native/push/targets") }.getOrNull()
            }
            val settingsDeferred = async {
                runCatching { LeverBridge.request<PushSettings>("GET", "/native/push") }.getOrNull()
            }
            targetsDeferred.await() to settingsDeferred.await()
        }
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
        activeWatchedChatTarget = null
        if (!_state.value.isPaired) return
        LeverBridge.cancelPendingChatWatch()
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
            refreshEventJob?.cancel()
            refreshEventJob = null
            withContext(Dispatchers.IO) { runCatching { LeverBridge.networkChanged() } }
            if (connected && isAppForeground) {
                // Cancel any debounced refresh emitted by networkChanged() before running one pass.
                refreshEventJob?.cancel()
                refreshEventJob = null
                refreshAll(silent = true, forceReconnect = false)
                worksStore.refreshAll(silent = true)
            }
        }
    }

    private fun scheduleRefreshEvent(delayMs: Long = 180L) {
        if (!isAppForeground || !_state.value.isPaired) return
        val rev = workspaceRevision
        refreshEventJob?.cancel()
        refreshEventJob = scope.launch {
            delay(delayMs)
            if (rev != workspaceRevision || !isAppForeground || !_state.value.isPaired) return@launch
            refreshEventJob = null
            refreshAll(silent = true)
            worksStore.refreshAll(silent = true)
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
        val existing = targetedIndexSyncJobs[deviceId]
        if (existing?.isActive == true) {
            val prevDelay = targetedIndexSyncDelayMs[deviceId] ?: 350L
            // Let an urgent sync (<= 350ms) preempt a throttled background checkpoint sync,
            // while throttled checkpoints never starve or cancel an already-scheduled sync.
            if (delayMs > 350L || prevDelay <= 350L) return
            existing.cancel()
        }
        targetedIndexSyncDelayMs[deviceId] = delayMs
        targetedIndexSyncJobs[deviceId] = scope.launch {
            try {
                delay(delayMs)
                if (rev != workspaceRevision || !_state.value.isPaired) return@launch
                if (syncDeviceIndex(deviceId, space) && rev == workspaceRevision) {
                    rebuildProjections()
                    updateLiveProgressNotification()
                }
            } finally {
                if (targetedIndexSyncJobs[deviceId] === coroutineContext[Job]) {
                    targetedIndexSyncJobs.remove(deviceId)
                    targetedIndexSyncDelayMs.remove(deviceId)
                }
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
        refreshEventJob?.cancel()
        refreshEventJob = null
        val thisJob = scope.launch {
            if (!silent) _state.update { it.copy(isSyncing = true) }
            try {
                if (forceReconnect) LeverBridge.prepareReconnect(true)
                val cachedSpacePath = _state.value.spacePath
                val cachedHosts = _state.value.hostDevices
                val forceFullOverview = !silent && forceReconnect

                // Start the visible conversation before a slow Host can block the outbox.
                if (cachedSpacePath != null && cachedHosts.isNotEmpty()) refreshVisibleConversation()

                // Only already paired, write-free peers can start without a directory entry.
                val discovering = _state.value.coreStatus.directPeerIds.orEmpty().toMutableSet()
                discovering.removeAll(_state.value.devices.map { it.id }.toSet())
                discovering.removeAll { it.isBlank() || !syncOutboxByDevice[it].isNullOrEmpty() }
                // Order writes before their own overview, without blocking other hosts.
                suspend fun refreshHost(deviceId: String, path: String): Boolean {
                    if (rev != workspaceRevision) return false
                    if (!syncOutboxByDevice[deviceId].isNullOrEmpty()) {
                        flushSyncOutbox(deviceId)
                        if (rev != workspaceRevision) return false
                    }
                    return syncDeviceIndex(deviceId, path, forceFull = forceFullOverview, discovering = discovering)
                }

                // A paired host can respond even while the directory probes its siblings.
                val warmSyncJobs = mutableMapOf<String, kotlinx.coroutines.Deferred<Boolean>>()
                if (cachedSpacePath != null) {
                    for (id in cachedHosts.map { it.id } + discovering) {
                        warmSyncJobs[id] = async {
                            val ok = refreshHost(id, cachedSpacePath)
                            if (ok && rev == workspaceRevision) rebuildProjections()
                            ok
                        }
                    }
                }

                val meResult = runCatching { LeverBridge.request<AccountInfo>("GET", "/api/me") }
                meResult.exceptionOrNull()?.let { if (it is CancellationException) throw it }
                if (rev != workspaceRevision) return@launch

                var effectiveSpacePath = cachedSpacePath
                var meError: Throwable? = null
                val me = meResult.getOrNull()
                if (me != null) {
                    db.saveKV("account", me)
                    effectiveSpacePath = me.spaces.firstOrNull()?.id?.let { "/api/spaces/$it" } ?: cachedSpacePath
                } else {
                    meError = meResult.exceptionOrNull()
                    val isAuthErr = meError is LeverCoreException.Http && (meError.status == 401 || meError.status == 403)
                    if (isAuthErr || effectiveSpacePath == null || cachedHosts.isEmpty()) {
                        warmSyncJobs.values.forEach { it.cancel() }
                        throw meError ?: LeverCoreException.InvalidResponse()
                    }
                }
                val spacePath = effectiveSpacePath ?: return@launch

                val warm = cachedSpacePath == spacePath && warmSyncJobs.isNotEmpty()
                if (!warm && _state.value.spacePath == spacePath) refreshVisibleConversation()
                val (fetchedDevicesRes, directList) = coroutineScope {
                    val devicesDeferred = async {
                        runCatching { LeverBridge.request<List<DeviceInfo>>("GET", "$spacePath/devices") }
                    }
                    val directDeferred = async {
                        runCatching {
                            LeverBridge.request<List<DirectPeerEndpoint>>("GET", "/native/direct-peers")
                        }.getOrDefault(emptyList())
                    }
                    devicesDeferred.await() to directDeferred.await()
                }
                fetchedDevicesRes.exceptionOrNull()?.let { if (it is CancellationException) throw it }
                if (rev != workspaceRevision) return@launch

                val fetchedDevices = fetchedDevicesRes.getOrNull()
                if (fetchedDevices != null) {
                    discovering.clear()
                    val oldHostIds = _state.value.hostDevices.mapTo(HashSet()) { it.id }
                    db.saveKV("devices", fetchedDevices)
                    _state.update {
                        it.copy(
                            account = me ?: it.account,
                            devices = fetchedDevices,
                            directPeers = directList,
                        )
                    }
                    val activeHostIds = _state.value.hostDevices.mapTo(HashSet()) { it.id }
                    for (id in warmSyncJobs.keys - activeHostIds) warmSyncJobs.remove(id)?.cancel()
                    val removedIds = oldHostIds - activeHostIds
                    if (removedIds.isNotEmpty()) {
                        for (removedId in removedIds) {
                            cleanupDeviceData(removedId)
                        }
                        worksStore.pruneRemovedDevices(activeHostIds)
                    }
                } else if (me != null || directList.isNotEmpty()) {
                    _state.update {
                        it.copy(
                            account = me ?: it.account,
                            directPeers = if (directList.isNotEmpty()) directList else it.directPeers,
                        )
                    }
                }
                if (fetchedDevices == null && discovering.isNotEmpty()) {
                    // Live peers can still finish if a different host stalls the directory.
                    warmSyncJobs.values.awaitAll()
                }
                syncActiveChatWatch()
                if (!warm) refreshVisibleConversation()

                val hosts = _state.value.hostDevices
                var anyHostOk = hosts.isEmpty() && meError == null && fetchedDevices != null
                coroutineScope {
                    hosts.map { host ->
                        val existingWarm = if (cachedSpacePath == spacePath) warmSyncJobs[host.id] else null
                        async {
                            if (existingWarm != null) {
                                val synced = existingWarm.await()
                                // Only retry a speculative read after discovery confirms a new host.
                                if (synced || !host.online || fetchedDevices == null ||
                                    cachedHosts.any { it.id == host.id }) return@async synced
                            }
                            val ok = refreshHost(host.id, spacePath)
                            if (ok && hosts.size > 1 && rev == workspaceRevision) rebuildProjections()
                            ok
                        }
                    }.awaitAll().forEach { ok -> if (ok) anyHostOk = true }
                }

                if (rev != workspaceRevision) return@launch
                rebuildProjections()
                refreshMasterChatDelegationsIfNeeded()
                scope.launch { refreshScriptDecisions() }
                consumePendingPushNoticeIfReady()
                updateLiveProgressNotification()

                if (!anyHostOk && meError != null) {
                    throw meError
                }
                if (!anyHostOk && fetchedDevices == null) {
                    fetchedDevicesRes.exceptionOrNull()?.let { throw it }
                }

                if (refreshJob === coroutineContext[Job]) {
                    _state.update {
                        it.copy(
                            isSyncing = false,
                            errorMessage = if (anyHostOk) null else if (!silent) L("暂时无法连接到设备", "Unable to reach device right now") else it.errorMessage,
                        )
                    }
                }
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                if (rev == workspaceRevision && refreshJob === coroutineContext[Job]) {
                    _state.update {
                        it.copy(
                            isSyncing = false,
                            errorMessage = if (!silent) t.message else it.errorMessage,
                        )
                    }
                }
            }
        }
        refreshJob = thisJob
    }

    private fun refreshVisibleConversation() {
        val state = _state.value
        val topic = state.activeTopicRoute
        val chat = state.activeChatRoute
        when {
            topic != null -> refreshTopic(topic.deviceId, topic.chatId, topic.isPrivate, topic.topicId)
            chat?.chatId != null -> refreshChat(chat.deviceId, chat.chatId, chat.isPrivate)
        }
    }

    private suspend fun resetDeviceLocalCursorsForEpochChange(deviceId: String) {
        val prefix = "$deviceId:"
        val readRemoved = localReadCursors.keys.removeAll { it.startsWith(prefix) }
        val clearedRemoved = localClearedCursors.keys.removeAll { it.startsWith(prefix) }
        val restoreRemoved = localRestoreBase.keys.removeAll { it.startsWith(prefix) }
        pendingReadSyncByDevice.remove(deviceId)
        pendingClearSyncByDevice.remove(deviceId)
        readReconcileBackoffMs.keys.removeAll { it.startsWith(prefix) }
        clearReconcileBackoffMs.keys.removeAll { it.startsWith(prefix) }
        if (readRemoved) db.saveKV("local_read_cursors", localReadCursors.toMap())
        if (clearedRemoved) db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
        if (restoreRemoved) db.saveKV("local_restore_base", localRestoreBase.toMap())
    }

    private suspend fun reconcileReadState(deviceId: String, records: List<ArchiveRecord>) {
        val prefix = "$deviceId:"
        val sessionsById = records.asSequence()
            .filter { it.kind == "session" }
            .associateBy { it.id }
        val nowMs = System.currentTimeMillis()
        var readCursorsChanged = false
        val toRetry = mutableListOf<ReadMark>()

        for ((key, localSeq) in localReadCursors.toMap()) {
            if (!key.startsWith(prefix)) continue
            val sid = key.removePrefix(prefix)
            val sess = sessionsById[sid]
            if (sess == null) {
                localReadCursors.remove(key)
                readReconcileBackoffMs.remove(key)
                pendingReadSyncByDevice[deviceId]?.remove(sid)
                readCursorsChanged = true
                continue
            }
            val serverRead = sess.readSequence ?: 0L
            val unreadSeq = sess.unreadSequence ?: 0L
            val manualUnread = sess.manualUnreadSequence ?: 0L
            val hasManualUnread = manualUnread > 0L && manualUnread >= unreadSeq
            if (serverRead >= localSeq || localSeq <= 0L) {
                localReadCursors.remove(key)
                readReconcileBackoffMs.remove(key)
                readCursorsChanged = true
                continue
            }
            val targetSeq = minOf(localSeq, unreadSeq)
            if (targetSeq > serverRead && !hasManualUnread && pendingReadSyncByDevice[deviceId]?.get(sid) == null) {
                val lastRetry = readReconcileBackoffMs[key] ?: 0L
                if (nowMs - lastRetry >= 15_000L) {
                    readReconcileBackoffMs[key] = nowMs
                    toRetry.add(ReadMark(sid, targetSeq))
                }
            }
        }
        if (pendingReadSyncByDevice[deviceId]?.isEmpty() == true) {
            pendingReadSyncByDevice.remove(deviceId)
        }
        if (readCursorsChanged) {
            db.saveKV("local_read_cursors", localReadCursors.toMap())
        }
        if (toRetry.isNotEmpty() && _state.value.isPaired) {
            scope.launch {
                postReadMarks(deviceId, toRetry)
            }
        }
    }

    private suspend fun reconcileClearedState(deviceId: String, records: List<ArchiveRecord>) {
        val prefix = "$deviceId:"
        val localEntries = localClearedCursors.filterKeys { it.startsWith(prefix) }
        if (localEntries.isEmpty()) return
        val sessionsById = records.asSequence()
            .filter { it.kind == "session" }
            .associateBy { it.id }
        val nowMs = System.currentTimeMillis()
        var clearedChanged = false
        val toRetryClear = mutableListOf<ClearMark>()
        val toRetryRead = mutableListOf<ReadMark>()

        for ((key, localVal) in localEntries) {
            val sid = key.removePrefix(prefix)
            if (localVal == 0L) {
                // Local restore override: wait while restore request is still in flight.
                if (pendingClearSyncByDevice[deviceId]?.get(sid) == 0L) continue
                val sess = sessionsById[sid]
                val serverCleared = sess?.clearedSequence ?: 0L
                val base = localRestoreBase[key] ?: 0L
                if (sess == null || serverCleared == 0L || serverCleared > base) {
                    localClearedCursors.remove(key)
                    localRestoreBase.remove(key)
                    clearReconcileBackoffMs.remove(key)
                    clearedChanged = true
                } else {
                    val lastRetry = clearReconcileBackoffMs[key] ?: 0L
                    if (nowMs - lastRetry >= 15_000L) {
                        clearReconcileBackoffMs[key] = nowMs
                        toRetryClear.add(ClearMark(sid, 0L))
                    }
                }
                continue
            }

            val sess = sessionsById[sid]
            if (sess == null) {
                localClearedCursors.remove(key)
                localRestoreBase.remove(key)
                clearReconcileBackoffMs.remove(key)
                pendingClearSyncByDevice[deviceId]?.remove(sid)
                clearedChanged = true
                continue
            }
            val serverCleared = sess.clearedSequence ?: 0L
            val unreadSeq = sess.unreadSequence ?: 0L
            if (serverCleared >= localVal) {
                // Host confirmed this clear: prune local override so future Desktop restores work immediately.
                localClearedCursors.remove(key)
                localRestoreBase.remove(key)
                clearReconcileBackoffMs.remove(key)
                clearedChanged = true
                continue
            }
            val pinned = LeverStoreProjections.effectivePinnedAt(deviceId, sid, sess.pinnedAt, localPinOverrides) > 0L
            val blocked = blocksClearingRunStatus(sess.activeStatus) || (sess.pendingCount ?: 0) > 0
            if (unreadSeq > localVal || pinned || blocked || isSessionProtectedByWatch(deviceId, sid)) {
                localClearedCursors.remove(key)
                localRestoreBase.remove(key)
                clearReconcileBackoffMs.remove(key)
                pendingClearSyncByDevice[deviceId]?.remove(sid)
                clearedChanged = true
                continue
            }
            if (pendingClearSyncByDevice[deviceId]?.get(sid) == null) {
                val lastRetry = clearReconcileBackoffMs[key] ?: 0L
                if (nowMs - lastRetry >= 15_000L) {
                    clearReconcileBackoffMs[key] = nowMs
                    val targetSeq = maxOf(localVal, unreadSeq, 1L)
                    toRetryClear.add(ClearMark(sid, targetSeq))
                    if (unreadSeq > 0L && unreadSeq > (sess.readSequence ?: 0L)) {
                        toRetryRead.add(ReadMark(sid, unreadSeq))
                    }
                }
            }
        }
        if (pendingClearSyncByDevice[deviceId]?.isEmpty() == true) {
            pendingClearSyncByDevice.remove(deviceId)
        }
        if (clearedChanged) {
            db.saveKV("local_cleared_cursors", localClearedCursors.toMap())
            db.saveKV("local_restore_base", localRestoreBase.toMap())
        }
        if (toRetryClear.isNotEmpty() && _state.value.isPaired) {
            scope.launch {
                if (toRetryRead.isNotEmpty()) postReadMarks(deviceId, toRetryRead)
                postClearMarks(deviceId, toRetryClear)
            }
        }
    }

    private suspend fun reconcilePinOverrides(deviceId: String, records: List<ArchiveRecord>) {
        val prefix = "$deviceId:"
        val matchingKeys = localPinOverrides.keys.filter { it.startsWith(prefix) }
        if (matchingKeys.isEmpty()) return
        val serverPinnedBySession = records.asSequence()
            .filter { it.kind == "session" }
            .associate { it.id to (it.pinnedAt ?: 0L) }
        val nowMs = System.currentTimeMillis()
        var changed = false
        val toRetry = mutableListOf<PinMark>()

        for (key in matchingKeys) {
            val ov = localPinOverrides[key] ?: continue
            val sid = key.removePrefix(prefix)
            if (pendingPinSyncByDevice[deviceId]?.containsKey(sid) == true) continue
            val serverPinned = serverPinnedBySession[sid]
            if (serverPinned == null) {
                localPinOverrides.remove(key)
                pinReconcileBackoffMs.remove(key)
                changed = true
                continue
            }
            if (serverPinned == ov.pinnedAt || serverPinned != ov.baseServerPinnedAt) {
                localPinOverrides.remove(key)
                pinReconcileBackoffMs.remove(key)
                changed = true
                continue
            }
            val lastRetry = pinReconcileBackoffMs[key] ?: 0L
            if (nowMs - lastRetry >= 15_000L) {
                pinReconcileBackoffMs[key] = nowMs
                toRetry.add(PinMark(sid, ov.pinnedAt))
            }
        }
        if (changed) {
            db.saveKV("local_pin_overrides", localPinOverrides.toMap())
        }
        if (toRetry.isNotEmpty() && _state.value.isPaired) {
            scope.launch {
                postPinMarks(deviceId, toRetry)
            }
        }
    }

    private suspend fun postReadMarks(deviceId: String, marks: List<ReadMark>) {
        if (marks.isEmpty()) return
        val map = pendingReadSyncByDevice.getOrPut(deviceId) { mutableMapOf() }
        marks.forEach { map[it.sessionId] = maxOf(map[it.sessionId] ?: 0L, it.sequence) }
        try {
            val payload = LeverJson.encodeToString(
                buildJsonObject {
                    put("items", LeverJson.encodeToJsonElement(marks))
                },
            )
            LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/read", payload)
        } catch (ce: CancellationException) {
            throw ce
        } catch (_: Throwable) {
            // Kept in localReadCursors for retry with backoff on next reconcile/reconnect.
        } finally {
            val current = pendingReadSyncByDevice[deviceId]
            if (current != null) {
                marks.forEach { m ->
                    if (current[m.sessionId] == m.sequence) current.remove(m.sessionId)
                }
                if (current.isEmpty()) pendingReadSyncByDevice.remove(deviceId)
            }
        }
    }

    private suspend fun postClearMarks(deviceId: String, marks: List<ClearMark>) {
        if (marks.isEmpty()) return
        val map = pendingClearSyncByDevice.getOrPut(deviceId) { mutableMapOf() }
        marks.forEach { map[it.sessionId] = it.sequence }
        try {
            val payload = LeverJson.encodeToString(
                buildJsonObject {
                    put("items", LeverJson.encodeToJsonElement(marks))
                },
            )
            LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/cleared", payload)
        } catch (ce: CancellationException) {
            throw ce
        } catch (_: Throwable) {
            // Kept in localClearedCursors / localRestoreBase for retry with backoff on next reconcile.
        } finally {
            val current = pendingClearSyncByDevice[deviceId]
            if (current != null) {
                marks.forEach { m ->
                    if (current[m.sessionId] == m.sequence) current.remove(m.sessionId)
                }
                if (current.isEmpty()) pendingClearSyncByDevice.remove(deviceId)
            }
        }
    }

    private suspend fun postPinMarks(deviceId: String, marks: List<PinMark>) {
        if (marks.isEmpty()) return
        val map = pendingPinSyncByDevice.getOrPut(deviceId) { mutableMapOf() }
        marks.forEach { map[it.sessionId] = it.pinnedAt }
        try {
            val payload = LeverJson.encodeToString(
                buildJsonObject {
                    put("items", LeverJson.encodeToJsonElement(marks))
                },
            )
            LeverBridge.requestVoid("POST", "/api/nodes/${enc(deviceId)}/sessions/pinned", payload)
        } catch (ce: CancellationException) {
            throw ce
        } catch (_: Throwable) {
            // Kept in localPinOverrides for retry with backoff on next reconcile.
        } finally {
            val current = pendingPinSyncByDevice[deviceId]
            if (current != null) {
                marks.forEach { m ->
                    if (current[m.sessionId] == m.pinnedAt) current.remove(m.sessionId)
                }
                if (current.isEmpty()) pendingPinSyncByDevice.remove(deviceId)
            }
        }
    }

    private fun isDeviceRevokedOrUnknownError(t: Throwable): Boolean {
        if (t !is LeverCoreException.Http) return false
        if (t.status == 401 || t.status == 403) return true
        if (t.status == 404) {
            val msg = t.message.orEmpty().lowercase()
            return "unknown device" in msg || "device not found" in msg || "revoked" in msg || "not paired" in msg
        }
        return false
    }

    private suspend fun syncDeviceIndex(
        deviceId: String, spacePath: String, forceFull: Boolean = false,
        discovering: Set<String> = emptySet(),
    ): Boolean {
        val revision = workspaceRevision
        val mutex = deviceIndexSyncMutex.computeIfAbsent(deviceId) { Mutex() }
        return mutex.withLock {
            if (revision != workspaceRevision) return@withLock false
            try {
                val initialRows = indexByDevice[deviceId].orEmpty()
                val preAwaitTouch = realtimeSessionTouchSeq[deviceId] ?: 0L
                val startingAck = lastAckedMutationIdByDevice[deviceId] ?: 0L
                val initialRequests = overviewRequestsByDevice[deviceId].orEmpty()
                var historyRevision = historyRevisions[deviceId]
                val overviewPath = "$spacePath/nodes/$deviceId/overview?progress=1"
                val prevCursor = syncCursorByDevice[deviceId]
                val requested = prevCursor?.takeIf {
                    !forceFull && initialRows.isNotEmpty() && it.epoch.isNotBlank() && it.sequence > 0L
                }
                suspend fun fetchOverview(after: SyncCursor?) = LeverBridge.requestWithSource<PeerIndex>(
                    "GET",
                    if (after != null) {
                        "$overviewPath&epoch=${enc(after.epoch)}&after=${after.sequence}"
                    } else overviewPath,
                )
                var resp = fetchOverview(requested)
                if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@withLock false
                var decision = resp.value.syncDecision(prevCursor, syncCursorByDevice[deviceId], requested != null, resp.fromCache)
                if (decision == OverviewSyncDecision.VERIFY) {
                    // A forced full fetch has no after parameter, so the host cannot signal a rewind.
                    resp = fetchOverview(prevCursor)
                    if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@withLock false
                    decision = resp.value.syncDecision(prevCursor, syncCursorByDevice[deviceId], true, resp.fromCache)
                    if (decision != OverviewSyncDecision.REPLACE) return@withLock false
                }
                if (decision == OverviewSyncDecision.DISCARD) return@withLock false
                val index = resp.value
                val fromCache = resp.fromCache
                // Re-read LATEST in-memory rows AFTER network await to avoid pre-await RMW races.
                val latestPrevRows = indexByDevice[deviceId].orEmpty()
                if (fromCache && (latestPrevRows.isNotEmpty() || prevCursor != null || index.incremental == true)) {
                    return@withLock false
                }
                if ((lastAckedMutationIdByDevice[deviceId] ?: 0L) > maxOf(startingAck, index.lastMutationId ?: 0L)) {
                    return@withLock false
                }
                val state = _state.value
                val reportedId = index.node?.nodeId
                if (!reportedId.isNullOrEmpty() && reportedId != deviceId &&
                    deviceId in state.coreStatus.directPeerIds.orEmpty()) return@withLock false
                if (state.hostDevices.none { it.id == deviceId }) {
                    if (deviceId !in discovering || deviceId !in state.coreStatus.directPeerIds.orEmpty() ||
                        state.spacePath != spacePath) return@withLock false
                    val peer = index.pairedDevice(deviceId, fromCache) ?: return@withLock false
                    _state.update { it.copy(devices = it.devices + peer) }
                }
                val latestByKey = latestPrevRows.associateBy { "${it.kind}:${it.id}" }

                val replaceHistory = decision == OverviewSyncDecision.REPLACE
                if (replaceHistory) {
                    historyRevision = handleDeviceEpochReset(deviceId)
                    if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId] ||
                        _state.value.hostDevices.none { it.id == deviceId }) return@withLock false
                }

                val records: List<ArchiveRecord> = if (fromCache) {
                    // Never regress live in-memory or SQLite index with stale cache fallback.
                    val incoming = index.toRecords()
                    if (latestPrevRows.isEmpty()) {
                        incoming
                    } else {
                        mergeRecordsDiff(
                            existing = latestPrevRows,
                            incoming = incoming,
                            fromCache = true,
                        ).merged
                    }
                } else {
                    val baseRecords: List<ArchiveRecord> = if (!replaceHistory && index.incremental == true && index.reset != true) {
                        if (index.noChanges == true) {
                            latestPrevRows
                        } else {
                            val byKey = LinkedHashMap<String, ArchiveRecord>(latestPrevRows.size + 16)
                            latestPrevRows.forEach { byKey["${it.kind}:${it.id}"] = it }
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
                            index.toRecords().forEach { rec ->
                                val key = "${rec.kind}:${rec.id}"
                                val existing = byKey[key]
                                if (rec.kind == "session" &&
                                    existing != null &&
                                    (existing.syncSeq ?: 0L) > 0L &&
                                    (rec.syncSeq ?: 0L) > 0L &&
                                    (rec.syncSeq ?: 0L) < (existing.syncSeq ?: 0L)
                                ) {
                                    // Monotonic per-entity sequence guard.
                                } else {
                                    byKey[key] = rec
                                }
                            }
                            byKey.values.toList()
                        }
                    } else {
                        index.toRecords()
                    }
                    // Preserve fresher realtime read/cleared/manualUnread updates applied during /overview RTT.
                    val protectedFromRttRace = if (!replaceHistory && (realtimeSessionTouchSeq[deviceId] ?: 0L) > preAwaitTouch) {
                        baseRecords.map { rec ->
                            if (rec.kind != "session") return@map rec
                            val prev = latestByKey["session:${rec.id}"] ?: return@map rec
                            val sKey = "$deviceId:${rec.id}"
                            var out = rec
                            if ((sessionReadTouchSeq[sKey] ?: 0L) > preAwaitTouch) {
                                val prevRead = prev.readSequence ?: 0L
                                if (prevRead > (out.readSequence ?: 0L)) out = out.copy(readSequence = prevRead)
                                val prevReadAt = prev.readAt ?: 0L
                                if (prevReadAt > (out.readAt ?: 0L)) out = out.copy(readAt = prevReadAt)
                            }
                            if ((sessionManualTouchSeq[sKey] ?: 0L) > preAwaitTouch) {
                                out = out.copy(manualUnreadSequence = prev.manualUnreadSequence)
                            }
                            if ((sessionClearTouchSeq[sKey] ?: 0L) > preAwaitTouch) {
                                out = out.copy(clearedSequence = prev.clearedSequence)
                            }
                            out
                        }
                    } else {
                        baseRecords
                    }
                    LeverStoreProjections.reconcileActiveSessionStatuses(protectedFromRttRace, index.activeSessionStatusById())
                }

                if (replaceHistory || records != latestPrevRows) {
                    indexByDevice[deviceId] = records
                    if (latestPrevRows.isEmpty() || replaceHistory) {
                        db.replaceScopeRecords("index:$deviceId", records)
                    } else if (!fromCache) {
                        val nextByKey = records.associateBy { "${it.kind}:${it.id}" }
                        val changed = records.filter { latestByKey["${it.kind}:${it.id}"] != it }
                        val deleted = latestPrevRows
                            .filter { "${it.kind}:${it.id}" !in nextByKey }
                            .map { it.kind to it.id }
                        if (changed.isNotEmpty()) db.upsertRecords("index:$deviceId", changed)
                        if (deleted.isNotEmpty()) db.deleteRecords("index:$deviceId", deleted)
                    } else {
                        val diff = mergeRecordsDiff(latestPrevRows, records, fromCache = true)
                        if (diff.changed.isNotEmpty()) db.upsertRecords("index:$deviceId", diff.changed)
                    }
                }
                if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@withLock false
                if (!fromCache && index.syncCursor != null) {
                    val cur = index.syncCursor
                    if (syncCursorByDevice[deviceId] != cur) {
                        syncCursorByDevice[deviceId] = cur
                        db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
                        if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@withLock false
                    }
                }
                if (!fromCache || deviceId !in liveRunsByDevice) {
                    liveRunsByDevice[deviceId] = index.activeRuns.orEmpty()
                }
                val currentRequests = overviewRequestsByDevice[deviceId].orEmpty()
                val prevPendingReqIds = currentRequests.mapTo(HashSet()) { it.id }
                val nextPendingReqs = index.pendingRequests(
                    start = if (replaceHistory) currentRequests else initialRequests,
                    current = currentRequests,
                )
                if (!fromCache || deviceId !in overviewRequestsByDevice) {
                    overviewRequestsByDevice[deviceId] = nextPendingReqs
                }
                if (!fromCache) {
                    val nextPendingIds = nextPendingReqs.mapTo(HashSet()) { it.id }
                    for (resolvedId in prevPendingReqIds - nextPendingIds) {
                        LiveProgressNotifier.cancelNotificationsForRequest(appContext, deviceId, requestId = resolvedId)
                    }
                    reconcileSyncOutboxAfterOverview(deviceId, records, index.lastMutationId)
                    reconcileReadState(deviceId, records)
                    reconcileClearedState(deviceId, records)
                    reconcilePinOverrides(deviceId, records)

                    // Auto-mark-read if the user is actively viewing a session on this device in foreground.
                    if (isAppForeground) {
                        val st = _state.value
                        val activeTopic = st.activeTopicRoute
                        val activeChat = st.activeChatRoute
                        if (activeTopic != null && activeTopic.deviceId == deviceId) {
                            val sess = records.firstOrNull { it.kind == "session" && it.id == activeTopic.topicId }
                            markSessionReadIfNeeded(deviceId, sess)
                        } else if (activeChat != null && activeChat.deviceId == deviceId &&
                            activeChat.scope == ChatViewScope.SINGLE_CHAT && !activeChat.chatId.isNullOrBlank()
                        ) {
                            val sess = records.firstOrNull { it.kind == "session" && it.chatId == activeChat.chatId && it.type == "main" }
                            markSessionReadIfNeeded(deviceId, sess)
                        }
                    }
                    if (replaceHistory) {
                        val activeDev = _state.value.activeTopicRoute?.deviceId ?: _state.value.activeChatRoute?.deviceId
                        if (activeDev == deviceId) {
                            refreshVisibleConversation()
                        }
                    }
                }
                true
            } catch (ce: CancellationException) {
                throw ce
            } catch (t: Throwable) {
                if (revision == workspaceRevision && isDeviceRevokedOrUnknownError(t)) {
                    cleanupDeviceData(deviceId)
                    val remainingIds = _state.value.hostDevices.map { it.id }.filter { it != deviceId }.toSet()
                    worksStore.pruneRemovedDevices(remainingIds)
                    rebuildProjections()
                }
                false
            }
        }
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

    fun canonicalMainChat(deviceId: String, agentId: String): ArchiveRecord? {
        val records = indexByDevice[deviceId].orEmpty()
        val agentChats = records.filter { it.kind == "chat" && it.agentId == agentId }
        val agentSessions = records.filter { it.kind == "session" && it.agentId == agentId }
        return LeverStoreProjections.findCanonicalMainChat(agentChats, agentSessions)
    }

    fun openChat(route: ChatRoute) {
        val resolvedRoute = if (route.chatId.isNullOrBlank()) {
            val canonical = canonicalMainChat(route.deviceId, route.agentId)
            route.copy(
                chatId = canonical?.id ?: route.chatId?.takeIf { it.isNotBlank() },
                isPrivate = canonical?.isPrivate ?: route.isPrivate,
                scope = ChatViewScope.SINGLE_CHAT,
            )
        } else {
            route.copy(scope = ChatViewScope.SINGLE_CHAT)
        }
        _state.update {
            it.copy(
                selectedTab = MainTab.CHATS,
                activeChatRoute = resolvedRoute,
                activeTopicRoute = null,
            )
        }
        rebuildActiveDrawer()
        rebuildActiveTimeline()
        syncActiveChatWatch()
        resolvedRoute.chatId?.takeIf { it.isNotBlank() }?.let { cid ->
            LiveProgressNotifier.cancelNotificationsForSession(appContext, resolvedRoute.deviceId, sessionId = null, chatId = cid)
        }

        // Composer metadata may require a remote round trip. Disk history and
        // the visible page must not wait behind it.
        scope.launch { fetchComposerMeta(resolvedRoute.deviceId, resolvedRoute.agentId) }
        scope.launch {
            val cid = resolvedRoute.chatId
            if (cid != null) {
                val key = chatKey(resolvedRoute.deviceId, cid, resolvedRoute.isPrivate)
                if (chatRecordsByKey[key].isNullOrEmpty()) {
                    val historyRevision = historyRevisions[resolvedRoute.deviceId]
                    val cached = db.loadChatTailRecords("chat:$key")
                    if (historyRevision == historyRevisions[resolvedRoute.deviceId] && cached.isNotEmpty()) {
                        chatRecordsByKey[key] = cached
                        rebuildActiveTimeline()
                    }
                }
                refreshChat(resolvedRoute.deviceId, cid, resolvedRoute.isPrivate, showLoading = chatRecordsByKey[key].isNullOrEmpty())
            }
            resolvedRoute.initialTopicId?.takeIf { it.isNotEmpty() }?.let { tid ->
                val targetCid = resolvedRoute.chatId ?: _state.value.activeDrawer.activeTopics.firstOrNull { it.id == tid }?.chatId
                if (!targetCid.isNullOrEmpty()) {
                    openTopic(TopicRoute(resolvedRoute.deviceId, resolvedRoute.agentId, targetCid, resolvedRoute.isPrivate, tid))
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
        LiveProgressNotifier.cancelNotificationsForSession(appContext, route.deviceId, sessionId = route.topicId, chatId = route.chatId)
        scope.launch { fetchComposerMeta(route.deviceId, route.agentId) }
        scope.launch {
            val key = chatKey(route.deviceId, route.chatId, route.isPrivate)
            if (chatRecordsByKey[key].isNullOrEmpty()) {
                val historyRevision = historyRevisions[route.deviceId]
                val cached = db.loadChatTailRecords("chat:$key")
                if (historyRevision == historyRevisions[route.deviceId] && cached.isNotEmpty()) {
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

    private fun syncActiveChatWatch(forceRestart: Boolean = false) {
        if (!_state.value.isPaired || !isAppForeground) {
            if (activeWatchedChatTarget != null) {
                activeWatchedChatTarget = null
                LeverBridge.stopWatchChat()
            }
            return
        }
        val topicRoute = _state.value.activeTopicRoute
        val chatRoute = _state.value.activeChatRoute
        val targetDevice = topicRoute?.deviceId ?: chatRoute?.deviceId
        val targetChat = topicRoute?.chatId ?: chatRoute?.chatId
        if (!targetDevice.isNullOrBlank() && !targetChat.isNullOrBlank()) {
            val nextTarget = targetDevice to targetChat
            if (!forceRestart && activeWatchedChatTarget == nextTarget) return
            activeWatchedChatTarget = nextTarget
            LeverBridge.watchChat(targetDevice, targetChat, "latest")
        } else if (activeWatchedChatTarget != null || forceRestart) {
            activeWatchedChatTarget = null
            LeverBridge.stopWatchChat()
        }
    }

    private suspend fun requestHistory(deviceId: String, path: String, revision: Int): RequestResult<PeerHistory>? {
        val historyRevision = historyRevisions[deviceId]
        val response = LeverBridge.requestWithSource<PeerHistory>("GET", path)
        if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return null
        val syncCursor = response.value.syncCursor
        if (response.fromCache || syncCursor == null || syncCursor.epoch.isBlank()) return response
        val prev = syncCursorByDevice[deviceId]
        if (prev != null && prev.epoch.isNotBlank() && prev.epoch != syncCursor.epoch) {
            val resetRevision = handleDeviceEpochReset(deviceId)
            if (revision != workspaceRevision || historyRevisions[deviceId] != resetRevision) return null
            syncCursorByDevice.remove(deviceId)
            db.saveKV("sync_cursor_by_device", HashMap(syncCursorByDevice))
            if (revision != workspaceRevision || historyRevisions[deviceId] != resetRevision) return null
            scheduleTargetedIndexSync(deviceId, 50L)
        }
        return response
    }

    fun refreshChat(deviceId: String, chatId: String, isPrivate: Boolean, showLoading: Boolean = false) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val key = chatKey(deviceId, chatId, isPrivate)
        if (chatRefreshJobs[key]?.isActive == true) {
            chatRefreshPending.add(key)
            return
        }
        lateinit var job: Job
        job = scope.launch {
            try {
                if (showLoading) _state.update { it.copy(loadingChatKeys = it.loadingChatKeys + key) }
                runCatching {
                    val preAwaitRecords = chatRecordsByKey[key].orEmpty()
                    val expectedSessions = indexByDevice[deviceId].orEmpty().filter {
                        it.kind == "session" && it.chatId == chatId && it.type == "main"
                    }
                    val afterSeq = computeDeltaAfterSequence(
                        existing = preAwaitRecords,
                        sessionId = null,
                        expectedSessions = expectedSessions,
                    )
                    val afterParam = if (afterSeq > 0L) "&after=$afterSeq" else ""
                    val path = "$space/nodes/$deviceId/chats/${enc(chatId)}?limit=30&before=0&steps=lazy$afterParam"
                    val resp = requestHistory(deviceId, path, revision) ?: return@runCatching
                    val historyRevision = historyRevisions[deviceId]
                    val incoming = resp.value.toRecords()
                    val queuedRecords = resp.value.toQueuedRecords()
                    val latestExisting = chatRecordsByKey[key].orEmpty()
                    val diff = mergeRecordsDiff(
                        existing = latestExisting,
                        incoming = incoming,
                        fromCache = resp.fromCache,
                        isOlderPage = false,
                    )
                    var nextRecords = diff.merged
                    if (diff.changed.isNotEmpty()) {
                        db.upsertRecords("chat:$key", diff.changed)
                        if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching
                    }
                    val mainSessId = incoming.firstOrNull { it.kind == "session" && it.type == "main" }?.id
                        ?: nextRecords.firstOrNull { it.kind == "session" && it.type == "main" }?.id
                    if (!resp.fromCache) {
                        val pruned = pruneStaleRecordsInWindow(
                            existing = nextRecords,
                            page = resp.value,
                            incomingRecords = incoming,
                            queuedRecords = queuedRecords,
                            chatId = chatId,
                            mainSessionId = mainSessId,
                            topicId = null,
                        )
                        if (pruned.deletedKeys.isNotEmpty()) {
                            nextRecords = pruned.records
                            db.deleteRecords("chat:$key", pruned.deletedKeys)
                            if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching
                        }
                    }
                    chatRecordsByKey[key] = nextRecords
                    resp.value.delegations?.let { incomingDel ->
                        if (chatDelegationsByKey[key] != incomingDel) {
                            chatDelegationsByKey[key] = incomingDel
                            rebuildProjections()
                        }
                    }
                    if (!resp.fromCache || queuedRunsByKey[key].isNullOrEmpty()) {
                        queuedRunsByKey[key] = queuedRecords
                    }
                    if (!resp.fromCache || comparisonsByKey[key].isNullOrEmpty()) {
                        val incomingComps = resp.value.comparisons.orEmpty()
                        if (incomingComps.isNotEmpty() || !resp.fromCache) {
                            val byId = LinkedHashMap<String, ComparisonRecord>()
                            comparisonsByKey[key].orEmpty().forEach { byId[it.id] = it }
                            incomingComps.forEach { byId[it.id] = it }
                            comparisonsByKey[key] = byId.values.toList()
                        }
                    }

                    val wasInitialTail = key !in loadedTailKeys
                    if (!resp.fromCache) loadedTailKeys.add(key)
                    val pagination = computeMainTailPagination(
                        page = resp.value,
                        incomingRecords = incoming,
                        mainSessionId = mainSessId,
                        wasInitialTail = wasInitialTail,
                        afterSeq = afterSeq,
                        currentHasMore = _state.value.hasMoreMainByKey[key],
                        currentNextBefore = nextBeforeMain[key],
                        reachedStart = key in reachedStartMainKeys,
                    )
                    if (pagination.nextBefore != null) nextBeforeMain[key] = pagination.nextBefore
                    else if (!pagination.hasMore) nextBeforeMain.remove(key)
                    if (!pagination.hasMore) reachedStartMainKeys.add(key) else if (pagination.resetReachedStart) reachedStartMainKeys.remove(key)
                    _state.update {
                        it.copy(hasMoreMainByKey = it.hasMoreMainByKey + (key to pagination.hasMore))
                    }

                    reconcilePendingSends(deviceId, chatId, isPrivate)
                    if (applySettledRunsToLiveAndIndex(deviceId, key, incoming)) {
                        rebuildProjections()
                        updateLiveProgressNotification()
                    }
                    if (revision != workspaceRevision) return@runCatching
                    rebuildActiveTimeline()
                    if (isViewingConversation(key)) {
                        markSessionReadIfNeeded(deviceId, nextRecords.firstOrNull { it.kind == "session" && it.type == "main" })
                    }
                }
                _state.update { it.copy(loadingChatKeys = it.loadingChatKeys - key) }
            } finally {
                if (chatRefreshJobs[key] === job) {
                    chatRefreshJobs.remove(key)
                }
                if (chatRefreshPending.remove(key) && revision == workspaceRevision) {
                    refreshChat(deviceId, chatId, isPrivate, showLoading = false)
                }
            }
        }
        chatRefreshJobs[key] = job
    }

    fun loadOlderMain(deviceId: String, chatId: String, isPrivate: Boolean) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val key = chatKey(deviceId, chatId, isPrivate)
        val before = nextBeforeMain[key] ?: _state.value.activeTimeline.oldestMainSequence ?: return
        if (before <= 1L) {
            reachedStartMainKeys.add(key)
            nextBeforeMain.remove(key)
            _state.update { it.copy(hasMoreMainByKey = it.hasMoreMainByKey + (key to false)) }
            return
        }
        if (key in _state.value.loadingOlderKeys) return
        scope.launch {
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys + key) }
            runCatching {
                val path = "$space/nodes/$deviceId/chats/${enc(chatId)}?limit=30&before=$before&steps=lazy"
                val resp = requestHistory(deviceId, path, revision) ?: return@runCatching
                val historyRevision = historyRevisions[deviceId]
                val incoming = resp.value.toRecords()
                val latestExisting = chatRecordsByKey[key].orEmpty()
                val diff = mergeRecordsDiff(
                    existing = latestExisting,
                    incoming = incoming,
                    fromCache = resp.fromCache,
                    isOlderPage = true,
                )
                chatRecordsByKey[key] = diff.merged
                if (diff.changed.isNotEmpty()) {
                    db.upsertRecords("chat:$key", diff.changed)
                    if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching
                }
                val mainSessId = diff.merged.firstOrNull { it.kind == "session" && it.type == "main" }?.id
                val pagination = computeMainOlderPagination(
                    page = resp.value,
                    incomingRecords = incoming,
                    mainSessionId = mainSessId,
                    before = before,
                )
                if (pagination.hasMore && pagination.nextBefore != null) {
                    nextBeforeMain[key] = pagination.nextBefore
                    reachedStartMainKeys.remove(key)
                } else {
                    nextBeforeMain.remove(key)
                    reachedStartMainKeys.add(key)
                }
                _state.update {
                    it.copy(hasMoreMainByKey = it.hasMoreMainByKey + (key to pagination.hasMore))
                }
                rebuildActiveTimeline()
            }
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys - key) }
        }
    }

    fun refreshTopic(deviceId: String, chatId: String, isPrivate: Boolean, topicId: String, showLoading: Boolean = false) {
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val cKey = chatKey(deviceId, chatId, isPrivate)
        val tKey = "$cKey|$topicId"
        if (topicRefreshJobs[tKey]?.isActive == true) {
            topicRefreshPending.add(tKey)
            return
        }
        lateinit var job: Job
        job = scope.launch {
            try {
                fetchTopicOnce(space, deviceId, chatId, isPrivate, cKey, tKey, topicId, showLoading)
            } finally {
                if (topicRefreshJobs[tKey] === job) {
                    topicRefreshJobs.remove(tKey)
                }
                if (topicRefreshPending.remove(tKey) && revision == workspaceRevision) {
                    refreshTopic(deviceId, chatId, isPrivate, topicId, showLoading = false)
                }
            }
        }
        topicRefreshJobs[tKey] = job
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
            val historyRevision = historyRevisions[deviceId]
            val ok = fetchTopicOnce(space, deviceId, chatId, isPrivate, cKey, tKey, topicId, showLoading = true)
            if (rev != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@launch
            if (!ok) {
                val refreshed = runCatching {
                    LeverBridge.request<List<DeviceInfo>>("GET", "$space/devices")
                }.getOrNull()
                if (refreshed != null && rev == workspaceRevision) {
                    db.saveKV("devices", refreshed)
                    _state.update { it.copy(devices = refreshed) }
                    syncActiveChatWatch()
                    fetchTopicOnce(space, deviceId, chatId, isPrivate, cKey, tKey, topicId, showLoading = true)
                }
            } else if (_state.value.hostDevices.firstOrNull { it.id == deviceId }?.online != true) {
                refreshAll(silent = true)
            }
        }
    }

    private suspend fun fetchTopicOnce(
        space: String,
        deviceId: String,
        chatId: String,
        isPrivate: Boolean,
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
            val preAwaitRecords = chatRecordsByKey[cKey].orEmpty()
            val expectedTopicSession = indexByDevice[deviceId].orEmpty().filter {
                it.kind == "session" && it.id == topicId
            }
            val afterSeq = computeDeltaAfterSequence(
                existing = preAwaitRecords,
                sessionId = topicId,
                expectedSessions = expectedTopicSession,
            )
            val afterParam = if (afterSeq > 0L) "&after=$afterSeq" else ""
            val path = "$space/nodes/$deviceId/sessions/${enc(topicId)}/runs?limit=30&before=0&steps=lazy$afterParam"
            val resp = requestHistory(deviceId, path, revision) ?: return@runCatching false
            val historyRevision = historyRevisions[deviceId]
            val incoming = resp.value.toRecords()
            val queuedRecords = resp.value.toQueuedRecords()
            val latestExisting = chatRecordsByKey[cKey].orEmpty()
            val diff = mergeRecordsDiff(
                existing = latestExisting,
                incoming = incoming,
                fromCache = resp.fromCache,
                isOlderPage = false,
            )
            var nextRecords = diff.merged
            if (diff.changed.isNotEmpty()) {
                db.upsertRecords("chat:$cKey", diff.changed)
                if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching false
            }
            if (!resp.fromCache) {
                val pruned = pruneStaleRecordsInWindow(
                    existing = nextRecords,
                    page = resp.value,
                    incomingRecords = incoming,
                    queuedRecords = queuedRecords,
                    chatId = chatId,
                    mainSessionId = null,
                    topicId = topicId,
                )
                if (pruned.deletedKeys.isNotEmpty()) {
                    nextRecords = pruned.records
                    db.deleteRecords("chat:$cKey", pruned.deletedKeys)
                    if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching false
                }
            }
            chatRecordsByKey[cKey] = nextRecords
            if (!resp.fromCache || queuedRunsByTopicKey[tKey].isNullOrEmpty()) {
                queuedRunsByTopicKey[tKey] = queuedRecords
            }
            resp.value.delegations?.let { incomingDel ->
                val prevDel = chatDelegationsByKey[cKey]
                val mergedOutgoing = LinkedHashMap<String, List<DelegationTargetSpec>>().apply {
                    prevDel?.outgoing?.let(::putAll)
                    incomingDel.outgoing?.let(::putAll)
                }
                val mergedDel = ChatDelegationsSpec(outgoing = mergedOutgoing.takeIf { it.isNotEmpty() })
                if (prevDel != mergedDel) {
                    chatDelegationsByKey[cKey] = mergedDel
                    rebuildProjections()
                }
            }

            val wasInitialTail = tKey !in loadedTailKeys
            if (!resp.fromCache) loadedTailKeys.add(tKey)
            val pagination = computeTopicTailPagination(
                page = resp.value,
                incomingRecords = incoming,
                topicId = topicId,
                wasInitialTail = wasInitialTail,
                afterSeq = afterSeq,
                currentHasMore = _state.value.hasMoreTopicByKey[tKey],
                currentNextBefore = nextBeforeTopic[tKey],
            )
            if (pagination.nextBefore != null) nextBeforeTopic[tKey] = pagination.nextBefore
            else if (!pagination.hasMore) nextBeforeTopic.remove(tKey)
            _state.update {
                it.copy(hasMoreTopicByKey = it.hasMoreTopicByKey + (tKey to pagination.hasMore))
            }

            reconcilePendingSends(deviceId, chatId, isPrivate)
            if (applySettledRunsToLiveAndIndex(deviceId, cKey, incoming)) {
                rebuildProjections()
                updateLiveProgressNotification()
            }
            if (revision != workspaceRevision) return@runCatching false
            rebuildActiveTimeline()
            if (isViewingConversation(cKey, topicId)) {
                markSessionReadIfNeeded(deviceId, resp.value.session?.toRecord() ?: nextRecords.firstOrNull { it.kind == "session" && it.id == topicId })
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
        val revision = workspaceRevision
        val space = _state.value.spacePath ?: return
        val cKey = chatKey(deviceId, chatId, isPrivate)
        val tKey = "$cKey|$topicId"
        val before = nextBeforeTopic[tKey]
            ?: _state.value.activeTimeline.topics.firstOrNull { it.id == topicId }?.oldestRunSequence
            ?: return
        if (before <= 1L) {
            nextBeforeTopic.remove(tKey)
            _state.update { it.copy(hasMoreTopicByKey = it.hasMoreTopicByKey + (tKey to false)) }
            return
        }
        if (tKey in _state.value.loadingOlderKeys) return
        scope.launch {
            _state.update { it.copy(loadingOlderKeys = it.loadingOlderKeys + tKey) }
            runCatching {
                val path = "$space/nodes/$deviceId/sessions/${enc(topicId)}/runs?limit=30&before=$before&steps=lazy"
                val resp = requestHistory(deviceId, path, revision) ?: return@runCatching
                val historyRevision = historyRevisions[deviceId]
                val incoming = resp.value.toRecords()
                val latestExisting = chatRecordsByKey[cKey].orEmpty()
                val diff = mergeRecordsDiff(
                    existing = latestExisting,
                    incoming = incoming,
                    fromCache = resp.fromCache,
                    isOlderPage = true,
                )
                chatRecordsByKey[cKey] = diff.merged
                if (diff.changed.isNotEmpty()) {
                    db.upsertRecords("chat:$cKey", diff.changed)
                    if (revision != workspaceRevision || historyRevision != historyRevisions[deviceId]) return@runCatching
                }
                val pagination = computeTopicOlderPagination(
                    page = resp.value,
                    incomingRecords = incoming,
                    topicId = topicId,
                    before = before,
                )
                if (pagination.hasMore && pagination.nextBefore != null) {
                    nextBeforeTopic[tKey] = pagination.nextBefore
                } else {
                    nextBeforeTopic.remove(tKey)
                }
                _state.update { it.copy(hasMoreTopicByKey = it.hasMoreTopicByKey + (tKey to pagination.hasMore)) }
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

    fun loadRunSteps(deviceId: String, runId: String, expectedCount: Int = 0) {
        val space = _state.value.spacePath ?: return
        val key = "$deviceId:$runId"
        if (key in _state.value.loadingRunStepsKeys) return
        val existingSteps = _state.value.runStepsByKey[key]
        if (existingSteps != null && satisfiesExpectedSteps(existingSteps, expectedCount)) return
        scope.launch {
            _state.update { it.copy(loadingRunStepsKeys = it.loadingRunStepsKeys + key) }
            val cached = db.loadSteps(deviceId, runId)
                ?.takeUnless { items -> items.any { it.status == "running" } }
                ?.takeIf { items -> satisfiesExpectedSteps(items, expectedCount) }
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
                if (run.status !in RUN_STEPS_SETTLED_STATUSES) return@runCatching
                val items = run.items.orEmpty()
                if (run.status != "paused" && items.none { it.status == "running" }) {
                    db.saveSteps(deviceId, runId, items)
                }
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
        val exactKey = composerScopeKey(deviceId, agentId, providerId)
        val fallbackKey = composerScopeKey(deviceId, agentId, null)
        val q = if (!providerId.isNullOrBlank()) "?provider=${enc(providerId)}" else ""
        runCatching {
            val meta = LeverBridge.request<ComposerMeta>(
                "GET",
                "$space/nodes/${enc(deviceId)}/agents/${enc(agentId)}/composer$q",
            )
            if (revision != workspaceRevision) return
            _state.update {
                val nextSkills = it.skillsByScopeKey.toMutableMap()
                nextSkills[exactKey] = meta.skills
                if (providerId.isNullOrBlank() || fallbackKey !in nextSkills) {
                    nextSkills[fallbackKey] = meta.skills
                }
                it.copy(
                    providersByDevice = if (meta.providers.isNotEmpty()) {
                        it.providersByDevice + (deviceId to meta.providers)
                    } else {
                        it.providersByDevice
                    },
                    starredModelsByDevice = it.starredModelsByDevice + (deviceId to meta.starredModels),
                    skillsByScopeKey = nextSkills,
                )
            }
        }
    }

    fun composerScopeKey(deviceId: String, agentId: String, providerId: String? = null): String =
        "$deviceId|$agentId|${providerId.orEmpty()}"

    fun composerSkills(
        state: LeverUiState,
        deviceId: String,
        agentId: String,
        providerId: String? = null,
    ): List<MessageReference> {
        val exact = composerScopeKey(deviceId, agentId, providerId)
        state.skillsByScopeKey[exact]?.let { if (it.isNotEmpty()) return it }
        return state.skillsByScopeKey[composerScopeKey(deviceId, agentId, null)].orEmpty()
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
            val exactKey = composerScopeKey(deviceId, agentId, providerId)
            val fallbackKey = composerScopeKey(deviceId, agentId, null)
            _state.update {
                val nextSkills = it.skillsByScopeKey.toMutableMap()
                nextSkills[exactKey] = meta.skills
                if (providerId.isNullOrBlank() || fallbackKey !in nextSkills) {
                    nextSkills[fallbackKey] = meta.skills
                }
                it.copy(
                    providersByDevice = if (meta.providers.isNotEmpty()) {
                        it.providersByDevice + (deviceId to meta.providers)
                    } else {
                        it.providersByDevice
                    },
                    starredModelsByDevice = it.starredModelsByDevice + (deviceId to meta.starredModels),
                    skillsByScopeKey = nextSkills,
                )
            }
            meta
        }
    }

    fun saveDraft(key: String, draft: ComposerDraft) {
        val prev = _state.value.composerDrafts[key]
        val next = _state.value.composerDrafts.toMutableMap()
        if (draft.hasInput) next[key] = draft.copy(updatedAt = System.currentTimeMillis() / 1000.0)
        else next.remove(key)
        _state.update { it.copy(composerDrafts = next) }
        val snapshot = HashMap(next)
        draftSaveJob?.cancel()
        draftSaveJob = scope.launch {
            delay(250L)
            db.saveKV("composer_drafts", snapshot)
        }
        val prevPreview = prev?.takeIf { it.hasInput }?.previewText
        val nextPreview = next[key]?.takeIf { it.hasInput }?.previewText
        if (prevPreview != nextPreview) {
            draftProjectionJob?.cancel()
            draftProjectionJob = scope.launch {
                delay(150L)
                rebuildProjections()
            }
        }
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

    suspend fun fetchSecretProviders(deviceId: String): SecretProvidersResponse? {
        val space = _state.value.spacePath ?: return null
        if (!hasNativeOwner(deviceId)) return null
        return try {
            LeverBridge.request<SecretProvidersResponse>("GET", "$space/nodes/$deviceId/settings/secrets")
        } catch (ce: CancellationException) {
            throw ce
        } catch (_: Throwable) {
            null
        }
    }

    suspend fun createEphemeralSecret(
        deviceId: String,
        chatId: String?,
        sessionId: String?,
        name: String?,
        source: String?,
        value: String,
    ): Result<MessageReference> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("安全凭据需在线直传宿主机", "Secrets require an online host connection")))
        if (!hasNativeOwner(deviceId)) {
            return Result.failure(LeverCoreException.Message(L("安全凭据需在线直传宿主机", "Secrets require an online host connection")))
        }
        val targetOnline = _state.value.devices.firstOrNull { it.id == deviceId }?.online != false
        if (!targetOnline) {
            return Result.failure(LeverCoreException.Message(L("宿主机离线，安全凭据暂不支持离线排队", "Host is offline; new secrets cannot be queued offline")))
        }
        return try {
            val body = CreateEphemeralSecretRequest(
                chatId = chatId?.trim()?.takeIf { it.isNotEmpty() },
                sessionId = sessionId?.trim()?.takeIf { it.isNotEmpty() },
                name = name?.trim()?.takeIf { it.isNotEmpty() },
                source = source,
                value = value,
            )
            Result.success(
                LeverBridge.requestTyped<CreateEphemeralSecretRequest, MessageReference>(
                    "POST",
                    "$space/nodes/$deviceId/secrets/ephemeral",
                    body,
                ),
            )
        } catch (ce: CancellationException) {
            throw ce
        } catch (t: Throwable) {
            Result.failure(t)
        }
    }

    suspend fun revokeStagedSecret(deviceId: String, secretId: String) {
        val space = _state.value.spacePath ?: return
        if (!hasNativeOwner(deviceId) || secretId.isBlank()) return
        try {
            LeverBridge.requestVoid("DELETE", "$space/nodes/$deviceId/secrets/ephemeral/${enc(secretId)}")
        } catch (_: Throwable) {
        }
    }

    suspend fun revokeSessionSecret(deviceId: String, sessionId: String, secretId: String): Result<Unit> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接宿主机", "Host not connected")))
        if (!hasNativeOwner(deviceId) || sessionId.isBlank() || secretId.isBlank()) {
            return Result.failure(LeverCoreException.Message(L("尚未连接宿主机", "Host not connected")))
        }
        return try {
            LeverBridge.requestVoid("DELETE", "$space/nodes/$deviceId/sessions/${enc(sessionId)}/secrets/${enc(secretId)}")
            Result.success(Unit)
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
        pendingUploadId: String? = null,
        onProgress: (Float) -> Unit,
    ): Result<AttachmentRef> {
        val space = _state.value.spacePath ?: return Result.failure(LeverCoreException.Message(L("尚未连接工作区", "Workspace not connected")))
        val cleanChatId = chatId?.trim().orEmpty()
        val cleanAgentId = agentId?.trim().orEmpty()
        if (pendingUploadId == null && !hasNativeOwner(deviceId)) {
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
                    LeverBridge.ephemeralEvents.collect { event ->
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
                        pendingUploadId = pendingUploadId,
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
        handoffFromSessionId: String? = null,
        onSent: ((chatId: String?, topicId: String?) -> Unit)? = null,
        onError: (() -> Unit)? = null,
    ) {
        val space = _state.value.spacePath ?: return
        val fallbackCanonical = if (chatId.isNullOrEmpty()) canonicalMainChat(deviceId, agentId) else null
        val effectiveChatId = chatId?.takeIf { it.isNotEmpty() } ?: fallbackCanonical?.id
        val effectiveIsPrivate = if (chatId.isNullOrEmpty() && fallbackCanonical != null) {
            fallbackCanonical.isPrivate
        } else {
            isPrivate
        }
        val normalizedHandoff = handoffFromSessionId?.trim()?.takeIf { it.isNotEmpty() }
        val fingerprint = "$deviceId|${effectiveChatId.orEmpty()}|$mode|${normalizedHandoff.orEmpty()}|${text.trim()}|${attachments.joinToString(",") { it.id }}"
        val cmdId = failedSendCommandIds[fingerprint] ?: UUID.randomUUID().toString().lowercase()
        val existingChatKey = effectiveChatId?.takeIf { it.isNotEmpty() }?.let { chatKey(deviceId, it, effectiveIsPrivate) }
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
                if (rec.kind == "session" && rec.type == "topic" && (effectiveChatId == null || rec.chatId == effectiveChatId)) {
                    add(rec.id)
                }
            }
        }
        if (replaceRunId == null && normalizedHandoff == null) {
            val pending = PendingSend(
                localId = cmdId,
                deviceId = deviceId,
                agentId = agentId,
                chatId = effectiveChatId,
                isPrivate = effectiveIsPrivate,
                mode = mode,
                text = text.trim(),
                attachments = attachments,
                selection = selection,
                delivery = delivery,
                steerRunId = steerRunId,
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
            SendTargetMode.Main -> null
            SendTargetMode.NewTopic -> null
        }

        val intent = CommandIntent(
            privateFlag = if (effectiveIsPrivate) true else null,
            id = cmdId,
            kind = "send",
            deviceId = deviceId,
            agentId = if (effectiveChatId.isNullOrEmpty()) agentId else null,
            chatId = effectiveChatId,
            sessionId = sessionId,
            operation = operation,
            delivery = delivery,
            steerRunId = steerRunId,
            replaceRunId = replaceRunId,
            handoffFromSessionId = normalizedHandoff,
            text = text,
            selection = selection,
            attachmentIds = attachments.map { it.id }.takeIf { it.isNotEmpty() },
            references = references.takeIf { it.isNotEmpty() },
            quote = quote,
        )

        scope.launch {
            runCatching {
                val item = submitCommand(intent, space)
                if (failedSendCommandIds.remove(fingerprint) != null) {
                    db.saveKV("failed_send_command_ids", failedSendCommandIds.toMap())
                }
                val resolvedChatId = item.receipt.chatId ?: effectiveChatId
                val createdTopicId = item.receipt.sessionId?.takeIf { it.isNotEmpty() }
                val confirmedRunId = item.receipt.runId?.takeIf { it.isNotEmpty() }
                // Keep PendingSend visible with confirmedRunId/confirmedSessionId until the real
                // run/topic arrives in chatRecordsByKey (prevents flicker between HTTP receipt & refresh).
                val pIdx = pendingSends.indexOfFirst { it.localId == cmdId }
                if (pIdx >= 0) {
                    pendingSends[pIdx] = pendingSends[pIdx].copy(
                        confirmedChatId = resolvedChatId,
                        confirmedSessionId = createdTopicId,
                        confirmedRunId = confirmedRunId,
                        confirmedAtMs = System.currentTimeMillis(),
                    )
                }
                if (resolvedChatId != null) {
                    reconcilePendingSends(deviceId, resolvedChatId, effectiveIsPrivate)
                }
                if (resolvedChatId != null &&
                    _state.value.activeChatRoute?.let {
                        it.deviceId == deviceId && it.agentId == agentId && it.chatId == null
                    } == true
                ) {
                    _state.update { st ->
                        st.copy(activeChatRoute = st.activeChatRoute?.copy(chatId = resolvedChatId))
                    }
                    syncActiveChatWatch()
                }
                if (mode == SendTargetMode.NewTopic || onSent != null) {
                    onSent?.invoke(resolvedChatId, createdTopicId)
                }
                if (mode is SendTargetMode.TopicReply && resolvedChatId != null) {
                    refreshTopic(deviceId, resolvedChatId, effectiveIsPrivate, mode.topicId)
                } else if (resolvedChatId != null) {
                    refreshChat(deviceId, resolvedChatId, effectiveIsPrivate)
                }
                scheduleTargetedIndexSync(deviceId, 250L)
            }.onFailure { err ->
                if (isDefinitiveRejection(err)) {
                    if (failedSendCommandIds.remove(fingerprint) != null) {
                        db.saveKV("failed_send_command_ids", failedSendCommandIds.toMap())
                    }
                } else {
                    // Reuse the same commandId on manual retry (even across process death)
                    // so host-side deduplication guarantees zero duplicate messages.
                    failedSendCommandIds[fingerprint] = cmdId
                    db.saveKV("failed_send_command_ids", failedSendCommandIds.toMap())
                }
                pendingSends.removeAll { it.localId == cmdId }
                rebuildActiveTimeline()
                onError?.invoke()
                showBanner(err.message ?: L("发送失败", "Failed to send"))
            }
        }
    }

    private fun reconcilePendingSends(deviceId: String, chatId: String, isPrivate: Boolean) {
        if (pendingSends.isEmpty()) return
        val key = chatKey(deviceId, chatId, isPrivate)
        val records = chatRecordsByKey[key].orEmpty()
        val queued = queuedRunsByKey[key].orEmpty() +
            queuedRunsByTopicKey.entries.filter { it.key.startsWith("$key|") }.flatMap { it.value }
        val indexSessions = indexByDevice[deviceId].orEmpty().filter { it.kind == "session" }
        val nowMs = System.currentTimeMillis()

        val removed = pendingSends.removeAll { ps ->
            if (ps.deviceId != deviceId) return@removeAll false
            if (ps.effectiveChatId != null && ps.effectiveChatId != chatId) return@removeAll false
            if (records.any { r -> r.kind == "run" && r.superseded != true && r.commandId == ps.localId } ||
                queued.any { it.commandId == ps.localId }
            ) {
                return@removeAll true
            }
            val confirmedAt = ps.confirmedAtMs ?: return@removeAll false
            if (nowMs - confirmedAt > 30_000L) return@removeAll true

            val confirmedRun = ps.confirmedRunId
            if (confirmedRun != null) {
                val foundRun = records.any { r ->
                    r.kind == "run" && (r.id == confirmedRun || r.items.orEmpty().any { it.kind == "user" && it.id == confirmedRun })
                } || queued.any { it.id == confirmedRun }
                if (foundRun) return@removeAll true
            }
            if (ps.mode == SendTargetMode.NewTopic) {
                val confirmedSess = ps.confirmedSessionId
                if (confirmedSess != null && (
                        records.any { it.kind == "session" && it.id == confirmedSess } ||
                            indexSessions.any { it.id == confirmedSess }
                        )
                ) {
                    return@removeAll true
                }
            }
            if (ps.delivery == "steer") {
                val psText = ps.text.trim()
                val foundSteer = records.any { r ->
                    r.kind == "run" && r.superseded != true && r.items.orEmpty().any { item ->
                        item.kind == "user" && item.id !in ps.excludedRunIds && item.displayText.trim() == psText
                    }
                }
                if (foundSteer) return@removeAll true
            }
            false
        }
        if (removed) {
            rebuildActiveTimeline()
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
                LiveProgressNotifier.cancelNotificationsForRequest(appContext, deviceId, runId = request.runId)
            } else {
                removeOverviewRequests(deviceId, requestId = request.id)
                LiveProgressNotifier.cancelNotificationsForRequest(appContext, deviceId, requestId = request.id)
            }
            rebuildProjections()
            updateLiveProgressNotification()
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
        val topic = _state.value.activeTopicRoute?.takeIf {
            it.deviceId == deviceId && it.chatId == chatId && it.isPrivate == isPrivate
        }
        scope.launch {
            try {
                submitCommand(intent, space)
            } catch (failure: Throwable) {
                if (failure is CancellationException) throw failure
                if ((kind != "stop" && kind != "finish_waiting") || failure !is LeverCoreException.ConnectionLost) {
                    showBanner(failure.message ?: L("操作失败", "Action failed"))
                    return@launch
                }
                // Receipt lookup failed too. Only refresh, never repeat the stop.
                showBanner(L("暂时无法确认任务是否已停止，正在同步状态", "Stop unconfirmed. Refreshing task status…"))
            }
            if (topic != null) refreshTopic(deviceId, chatId, isPrivate, topic.topicId)
            else refreshChat(deviceId, chatId, isPrivate)
            refreshAll(silent = true)
        }
    }

    suspend fun finishWaitingRun(deviceId: String, chatId: String, isPrivate: Boolean, runId: String): Boolean {
        val space = _state.value.spacePath ?: return false
        val intent = CommandIntent(
            privateFlag = if (isPrivate) true else null,
            id = UUID.randomUUID().toString().lowercase(),
            kind = "finish_waiting",
            deviceId = deviceId,
            chatId = chatId,
            runId = runId,
        )
        val topic = _state.value.activeTopicRoute?.takeIf {
            it.deviceId == deviceId && it.chatId == chatId && it.isPrivate == isPrivate
        }
        return try {
            submitCommand(intent, space)
            if (topic != null) refreshTopic(deviceId, chatId, isPrivate, topic.topicId)
            else refreshChat(deviceId, chatId, isPrivate)
            refreshAll(silent = true)
            true
        } catch (failure: Throwable) {
            if (failure is CancellationException) throw failure
            if (failure is LeverCoreException.ConnectionLost) {
                showBanner(L("暂时无法确认任务是否已停止，正在同步状态", "Stop unconfirmed. Refreshing task status…"))
                if (topic != null) refreshTopic(deviceId, chatId, isPrivate, topic.topicId)
                else refreshChat(deviceId, chatId, isPrivate)
                refreshAll(silent = true)
            } else {
                showBanner(failure.message ?: L("停止后台等待失败", "Failed to stop waiting"))
            }
            false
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
            val historyRevision = historyRevisions[deviceId]
            val resp = LeverBridge.request<PeerHistory>("GET", path)
            if (historyRevision != historyRevisions[deviceId]) return@runCatching emptyList()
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
            "finish_waiting" -> "runs/${enc(intent.runId.orEmpty())}/finish-waiting"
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
        val indexSess = indexByDevice[deviceId]?.firstOrNull { it.kind == "session" && it.id == sid }
        val unreadSeq = maxOf(session.unreadSequence ?: 0L, indexSess?.unreadSequence ?: 0L)
        val serverRead = maxOf(session.readSequence ?: 0L, indexSess?.readSequence ?: 0L)
        val readSeq = LeverStoreProjections.effectiveReadSequence(deviceId, sid, serverRead, localReadCursors)
        val manualUnread = indexSess?.manualUnreadSequence ?: session.manualUnreadSequence ?: 0L
        val isManualUnread = manualUnread > 0L && manualUnread >= unreadSeq
        if (unreadSeq <= readSeq && !isManualUnread) {
            val isTopic = (session.type ?: indexSess?.type) == "topic"
            val chatId = (session.chatId ?: indexSess?.chatId).orEmpty()
            if (isTopic && unreadSeq > 0L && chatId.isNotEmpty()) {
                val mainSess = indexByDevice[deviceId]?.firstOrNull {
                    it.kind == "session" && it.chatId == chatId && it.type == "main"
                }
                val mainUnread = mainSess?.unreadSequence ?: 0L
                val mainRead = if (mainSess != null) {
                    LeverStoreProjections.effectiveReadSequence(deviceId, mainSess.id, mainSess.readSequence ?: 0L, localReadCursors)
                } else {
                    0L
                }
                if (mainUnread > mainRead) {
                    val syncKey = "$deviceId:$sid"
                    if (bidirectionalMainReadSyncedSeq[syncKey] != mainUnread) {
                        bidirectionalMainReadSyncedSeq[syncKey] = mainUnread
                        markSessionsRead(deviceId, listOf(ReadMark(sid, unreadSeq)), forceSync = true)
                    }
                }
            }
            return
        }
        markSessionsRead(deviceId, listOf(ReadMark(sid, maxOf(unreadSeq, 1L))))
    }

    private fun deviceSupportsSyncV2(deviceId: String): Boolean =
        _state.value.devices.firstOrNull { it.id == deviceId }?.node?.supportsSyncV2 == true

    private fun outboxMutation(deviceId: String, entityKey: String): SyncOutboxMutation? =
        syncOutboxByDevice[deviceId]?.lastOrNull { it.entityKey == entityKey }

    private fun enqueueSyncMutation(
        deviceId: String,
        kind: String,
        sessionId: String,
        sequence: Long? = null,
        pinnedAt: Long? = null,
        markRead: Boolean? = null,
    ): SyncOutboxMutation {
        val group = when (kind) {
            "read", "unread" -> "read"
            "clear", "restore" -> "clear"
            "pin" -> "pin"
            else -> kind
        }
        val entityKey = "$group:$sessionId"
        val nextId = maxOf(nextSyncMutationId, (lastAckedMutationIdByDevice[deviceId] ?: 0L) + 1L)
        nextSyncMutationId = nextId + 1L
        val nowSec = System.currentTimeMillis() / 1000.0
        val mut = SyncOutboxMutation(
            id = nextId,
            deviceId = deviceId,
            entityKey = entityKey,
            kind = kind,
            sessionId = sessionId,
            sequence = sequence,
            pinnedAt = pinnedAt,
            markRead = markRead,
            state = "pending",
            attempts = 0,
            lastError = "",
            createdAt = nowSec,
            updatedAt = nowSec,
        )
        val list = syncOutboxByDevice.getOrPut(deviceId) { mutableListOf() }
        list.removeAll { it.entityKey == entityKey }
        list.add(mut)
        list.sortBy { it.id }
        scope.launch { db.upsertSyncMutation(mut) }
        return mut
    }

    private suspend fun migrateLegacyKVToSyncOutboxIfNeeded() {
        var migrated = false
        for ((key, seq) in localReadCursors.toMap()) {
            if (seq <= 0L) continue
            val colon = key.indexOf(':')
            if (colon <= 0) continue
            val devId = key.substring(0, colon)
            val sid = key.substring(colon + 1)
            if (outboxMutation(devId, "read:$sid") == null) {
                enqueueSyncMutation(devId, "read", sid, sequence = seq)
                migrated = true
            }
        }
        for ((key, seq) in localClearedCursors.toMap()) {
            val colon = key.indexOf(':')
            if (colon <= 0) continue
            val devId = key.substring(0, colon)
            val sid = key.substring(colon + 1)
            if (outboxMutation(devId, "clear:$sid") == null) {
                if (seq == 0L) {
                    enqueueSyncMutation(devId, "restore", sid, sequence = 0L)
                } else {
                    enqueueSyncMutation(devId, "clear", sid, sequence = seq, markRead = true)
                }
                migrated = true
            }
        }
        for ((key, ov) in localPinOverrides.toMap()) {
            val colon = key.indexOf(':')
            if (colon <= 0) continue
            val devId = key.substring(0, colon)
            val sid = key.substring(colon + 1)
            if (outboxMutation(devId, "pin:$sid") == null) {
                enqueueSyncMutation(devId, "pin", sid, pinnedAt = ov.pinnedAt)
                migrated = true
            }
        }
        if (migrated || localReadCursors.isNotEmpty() || localClearedCursors.isNotEmpty() || localRestoreBase.isNotEmpty() || localPinOverrides.isNotEmpty()) {
            localReadCursors.clear()
            localClearedCursors.clear()
            localRestoreBase.clear()
            localPinOverrides.clear()
            db.saveKV("local_read_cursors", emptyMap<String, Long>())
            db.saveKV("local_cleared_cursors", emptyMap<String, Long>())
            db.saveKV("local_restore_base", emptyMap<String, Long>())
            db.saveKV("local_pin_overrides", emptyMap<String, LocalPinOverride>())
        }
    }

    private fun rejectionBannerText(reason: String?): String? = when (reason) {
        "new_activity" -> L("有新回复，已保留该会话", "New reply received. The conversation was kept.")
        "protected_attention" -> L("此会话有待处理的决策通知或异常，暂不支持清理", "Cannot clear sessions with unresolved attention items")
        "active_run" -> L("运行中的会话或话题暂不支持清理", "Cannot clear running sessions or topics")
        "pending_request" -> L("有待审批或待回答请求的会话暂不支持清理", "Cannot clear sessions with pending requests")
        "pinned" -> L("已置顶的会话暂不支持清理", "Cannot clear pinned sessions")
        "manual_unread" -> L("已标为未读的会话暂不支持清理", "Cannot clear manually unread sessions")
        else -> null
    }

    private suspend fun flushSyncOutbox(deviceId: String) {
        if (!_state.value.isPaired || deviceId.isBlank() || !hasNativeOwner(deviceId)) return
        if (!inFlightOutboxFlushDevices.add(deviceId)) return
        try {
            val revision = workspaceRevision
            while (_state.value.isPaired && revision == workspaceRevision) {
                val nowSec = System.currentTimeMillis() / 1000.0
                val isOnline = _state.value.devices.firstOrNull { it.id == deviceId }?.online == true
                val batch = syncOutboxByDevice[deviceId].orEmpty().nextSyncBatch(isOnline, nowSec)
                if (batch.isEmpty()) return
                val batchIds = batch.map { it.id }

                if (deviceSupportsSyncV2(deviceId)) {
                    val reqJson = LeverJson.encodeToString(
                        SyncMutationsRequest(mutations = batch.map { it.toPayload() }),
                    )
                    var fallbackLegacy = false
                    try {
                        when (
                            val res = LeverBridge.requestWrite<SyncMutationsResponse>(
                                method = "POST",
                                path = "/api/nodes/${enc(deviceId)}/sync/mutations",
                                bodyJson = reqJson,
                            )
                        ) {
                            is CoreWriteResult.Committed -> {
                                val resp = res.value
                                if (revision != workspaceRevision || resp.lastMutationId < batch.last().id) return
                                val previousAck = lastAckedMutationIdByDevice[deviceId] ?: 0L
                                val ackId = maxOf(previousAck, resp.lastMutationId)
                                if (ackId > previousAck) {
                                    lastAckedMutationIdByDevice[deviceId] = ackId
                                    db.saveKV("last_acked_mutation_by_device", HashMap(lastAckedMutationIdByDevice))
                                }
                                syncOutboxByDevice[deviceId]?.let { list ->
                                    if (list.removeAll { it.id <= ackId }) {
                                        if (list.isEmpty()) syncOutboxByDevice.remove(deviceId)
                                        db.deleteSyncMutationsThrough(deviceId, ackId)
                                    }
                                }
                                applyCommittedSyncMutationsOptimistically(deviceId, batch.filter { it.id > previousAck }, resp.results)
                                resp.results.firstOrNull { it.status == "rejected" }?.let { rej ->
                                    rejectionBannerText(rej.reason)?.let { showBanner(it) }
                                }
                                rebuildProjections()
                                continue
                            }
                            CoreWriteResult.QueuedInDropbox -> {
                                markOutboxMutations(deviceId, batchIds, state = "dropbox", attemptsDelta = 0, lastError = "")
                                return
                            }
                        }
                    } catch (ce: CancellationException) {
                        throw ce
                    } catch (t: Throwable) {
                        if (t is LeverCoreException.Http && (t.status == 404 || t.status == 405)) {
                            fallbackLegacy = true
                        } else {
                            markOutboxMutations(deviceId, batchIds, state = "pending", attemptsDelta = 1, lastError = t.message.orEmpty())
                            return
                        }
                    }
                    if (!fallbackLegacy) continue
                }

                if (!flushLegacySyncOutboxBatch(deviceId, batch)) return
            }
        } finally {
            inFlightOutboxFlushDevices.remove(deviceId)
        }
    }

    private suspend fun markOutboxMutations(
        deviceId: String,
        ids: List<Long>,
        state: String,
        attemptsDelta: Int,
        lastError: String,
    ) {
        val idSet = ids.toHashSet()
        val nowSec = System.currentTimeMillis() / 1000.0
        syncOutboxByDevice[deviceId]?.let { list ->
            for (i in list.indices) {
                if (list[i].id in idSet) {
                    list[i] = list[i].copy(
                        state = state,
                        attempts = list[i].attempts + attemptsDelta,
                        lastError = lastError,
                        updatedAt = nowSec,
                    )
                }
            }
        }
        db.updateSyncMutationsState(deviceId, ids, state, attemptsDelta, lastError)
    }

    private suspend fun applyCommittedSyncMutationsOptimistically(
        deviceId: String,
        batch: List<SyncOutboxMutation>,
        results: List<SyncMutationResult>,
    ) {
        val current = indexByDevice[deviceId] ?: return
        val resultById = results.associateBy { it.id }
        val mutable = current.toMutableList()
        val changed = mutableListOf<ArchiveRecord>()
        val nowMs = System.currentTimeMillis()
        for (mut in batch) {
            if (resultById[mut.id]?.status != "applied") continue
            val idx = mutable.indexOfFirst { it.kind == "session" && it.id == mut.sessionId }
            if (idx < 0) continue
            val prev = mutable[idx]
            val next = when (mut.kind) {
                "read" -> {
                    val target = minOf(mut.sequence ?: 0L, prev.unreadSequence ?: (mut.sequence ?: 0L))
                    prev.copy(
                        readSequence = maxOf(prev.readSequence ?: 0L, target),
                        readAt = maxOf(prev.readAt ?: 0L, nowMs),
                        manualUnreadSequence = null,
                    )
                }
                "unread" -> prev.copy(
                    manualUnreadSequence = maxOf(prev.unreadSequence ?: 0L, 1L),
                    clearedSequence = null,
                )
                "clear" -> {
                    val seq = maxOf(mut.sequence ?: 1L, 1L)
                    if ((prev.unreadSequence ?: 0L) > seq) continue
                    prev.copy(
                        clearedSequence = maxOf(prev.clearedSequence ?: 0L, seq),
                        readSequence = maxOf(prev.readSequence ?: 0L, prev.unreadSequence ?: 0L),
                        readAt = maxOf(prev.readAt ?: 0L, nowMs),
                        manualUnreadSequence = if (mut.markRead == true) null else prev.manualUnreadSequence,
                    )
                }
                "restore" -> prev.copy(clearedSequence = null)
                "pin" -> prev.copy(pinnedAt = mut.pinnedAt?.takeIf { it > 0L })
                else -> prev
            }
            if (next != prev) {
                mutable[idx] = next
                changed.add(next)
            }
        }
        if (changed.isNotEmpty()) {
            indexByDevice[deviceId] = mutable
            db.upsertRecords("index:$deviceId", changed)
        }
    }

    private suspend fun flushLegacySyncOutboxBatch(deviceId: String, batch: List<SyncOutboxMutation>): Boolean {
        val readMarks = mutableListOf<ReadMark>()
        val clearMarks = mutableListOf<ClearMark>()
        val pinMarks = mutableListOf<PinMark>()
        for (mut in batch) {
            when (mut.kind) {
                "read" -> mut.sequence?.takeIf { it > 0L }?.let { readMarks.add(ReadMark(mut.sessionId, it)) }
                "clear" -> {
                    val seq = maxOf(mut.sequence ?: 1L, 1L)
                    if (mut.markRead == true) readMarks.add(ReadMark(mut.sessionId, seq))
                    clearMarks.add(ClearMark(mut.sessionId, seq, mut.markRead))
                }
                "restore" -> clearMarks.add(ClearMark(mut.sessionId, 0L))
                "pin" -> pinMarks.add(PinMark(mut.sessionId, mut.pinnedAt ?: 0L))
            }
        }
        var anyDropbox = false
        try {
            if (readMarks.isNotEmpty()) {
                val payload = LeverJson.encodeToString(buildJsonObject { put("items", LeverJson.encodeToJsonElement(readMarks)) })
                val res = LeverBridge.requestWrite<kotlinx.serialization.json.JsonElement>("POST", "/api/nodes/${enc(deviceId)}/sessions/read", payload)
                if (res is CoreWriteResult.QueuedInDropbox) anyDropbox = true
            }
            if (clearMarks.isNotEmpty()) {
                val payload = LeverJson.encodeToString(buildJsonObject { put("items", LeverJson.encodeToJsonElement(clearMarks)) })
                val res = LeverBridge.requestWrite<kotlinx.serialization.json.JsonElement>("POST", "/api/nodes/${enc(deviceId)}/sessions/cleared", payload)
                if (res is CoreWriteResult.QueuedInDropbox) anyDropbox = true
            }
            if (pinMarks.isNotEmpty()) {
                val payload = LeverJson.encodeToString(buildJsonObject { put("items", LeverJson.encodeToJsonElement(pinMarks)) })
                val res = LeverBridge.requestWrite<kotlinx.serialization.json.JsonElement>("POST", "/api/nodes/${enc(deviceId)}/sessions/pinned", payload)
                if (res is CoreWriteResult.QueuedInDropbox) anyDropbox = true
            }
        } catch (ce: CancellationException) {
            throw ce
        } catch (t: Throwable) {
            markOutboxMutations(deviceId, batch.map { it.id }, state = "pending", attemptsDelta = 1, lastError = t.message.orEmpty())
            return false
        }

        val batchIds = batch.map { it.id }
        if (anyDropbox) {
            markOutboxMutations(deviceId, batchIds, state = "dropbox", attemptsDelta = 0, lastError = "")
            return false
        }
        syncOutboxByDevice[deviceId]?.let { list ->
            val idSet = batchIds.toHashSet()
            list.removeAll { it.id in idSet }
            if (list.isEmpty()) syncOutboxByDevice.remove(deviceId)
        }
        db.deleteSyncMutationsByIds(deviceId, batchIds)
        applyCommittedSyncMutationsOptimistically(
            deviceId,
            batch,
            batch.map { SyncMutationResult(id = it.id, status = "applied", sessionId = it.sessionId) },
        )
        val maxId = batchIds.maxOrNull() ?: 0L
        if (maxId > (lastAckedMutationIdByDevice[deviceId] ?: 0L)) {
            lastAckedMutationIdByDevice[deviceId] = maxId
            db.saveKV("last_acked_mutation_by_device", HashMap(lastAckedMutationIdByDevice))
        }
        return true
    }

    private suspend fun reconcileSyncOutboxAfterOverview(
        deviceId: String,
        records: List<ArchiveRecord>,
        lastMutationId: Long?,
    ) {
        if (lastMutationId != null && lastMutationId > 0L) {
            if (lastMutationId > (lastAckedMutationIdByDevice[deviceId] ?: 0L)) {
                lastAckedMutationIdByDevice[deviceId] = lastMutationId
                db.saveKV("last_acked_mutation_by_device", HashMap(lastAckedMutationIdByDevice))
            }
            syncOutboxByDevice[deviceId]?.let { list ->
                if (list.removeAll { it.id <= lastMutationId }) {
                    if (list.isEmpty()) syncOutboxByDevice.remove(deviceId)
                    db.deleteSyncMutationsThrough(deviceId, lastMutationId)
                }
            }
        }
        val list = syncOutboxByDevice[deviceId]
        if (!list.isNullOrEmpty()) {
            val sessionsById = records.asSequence().filter { it.kind == "session" }.associateBy { it.id }
            val supportsV2 = deviceSupportsSyncV2(deviceId)
            val prunedIds = mutableListOf<Long>()
            list.removeAll { mut ->
                val sess = sessionsById[mut.sessionId]
                if (sess == null) {
                    prunedIds.add(mut.id)
                    return@removeAll true
                }
                if (supportsV2) {
                    if (mut.kind == "clear" && (sess.unreadSequence ?: 0L) > maxOf(mut.sequence ?: 0L, 1L)) {
                        prunedIds.add(mut.id)
                        return@removeAll true
                    }
                    return@removeAll false
                }
                val converged = when (mut.kind) {
                    "read" -> (sess.readSequence ?: 0L) >= minOf(mut.sequence ?: 0L, sess.unreadSequence ?: 0L) && (sess.manualUnreadSequence ?: 0L) == 0L
                    "clear" -> (sess.clearedSequence ?: 0L) >= maxOf(mut.sequence ?: 1L, 1L) || (sess.unreadSequence ?: 0L) > maxOf(mut.sequence ?: 1L, 1L)
                    "restore" -> (sess.clearedSequence ?: 0L) == 0L
                    "pin" -> (sess.pinnedAt ?: 0L) == (mut.pinnedAt ?: 0L)
                    else -> false
                }
                if (converged) prunedIds.add(mut.id)
                converged
            }
            if (prunedIds.isNotEmpty()) {
                if (list.isEmpty()) syncOutboxByDevice.remove(deviceId)
                db.deleteSyncMutationsByIds(deviceId, prunedIds)
            }
        }
        if (!syncOutboxByDevice[deviceId].isNullOrEmpty() && _state.value.isPaired) {
            scope.launch { flushSyncOutbox(deviceId) }
        }
    }

    private data class RebasedSyncOverrides(
        val readCursors: Map<String, Long>,
        val clearedCursors: Map<String, Long>,
        val restoreBase: Map<String, Long>,
        val pinOverrides: Map<String, LocalPinOverride>,
    )

    private fun computeRebasedSyncOverrides(): RebasedSyncOverrides {
        val readMap = HashMap(localReadCursors)
        val clearMap = HashMap(localClearedCursors)
        val restoreMap = HashMap(localRestoreBase)
        val pinMap = HashMap(localPinOverrides)
        for ((deviceId, list) in syncOutboxByDevice) {
            val sessionsById = indexByDevice[deviceId].orEmpty()
                .asSequence()
                .filter { it.kind == "session" }
                .associateBy { it.id }
            for (mut in list) {
                val key = "$deviceId:${mut.sessionId}"
                val sess = sessionsById[mut.sessionId]
                when (mut.kind) {
                    "read" -> {
                        val seq = maxOf(mut.sequence ?: 1L, 1L)
                        readMap[key] = maxOf(readMap[key] ?: 0L, seq)
                    }
                    "clear" -> {
                        val seq = maxOf(mut.sequence ?: 1L, 1L)
                        clearMap[key] = maxOf(clearMap[key] ?: 0L, seq)
                        restoreMap.remove(key)
                        readMap[key] = maxOf(readMap[key] ?: 0L, seq)
                    }
                    "restore" -> {
                        clearMap[key] = 0L
                        restoreMap[key] = Long.MAX_VALUE
                    }
                    "pin" -> {
                        pinMap[key] = LocalPinOverride(
                            pinnedAt = mut.pinnedAt ?: 0L,
                            baseServerPinnedAt = sess?.pinnedAt ?: 0L,
                        )
                    }
                }
            }
        }
        return RebasedSyncOverrides(readMap, clearMap, restoreMap, pinMap)
    }

    fun markSessionsRead(deviceId: String, marks: List<ReadMark>, forceSync: Boolean = false) {
        if (marks.isEmpty() || !_state.value.isPaired) return
        val currentRecords = indexByDevice[deviceId]
        val sessionsById = currentRecords?.asSequence()
            ?.filter { it.kind == "session" }
            ?.associateBy { it.id }
            .orEmpty()
        val rebased = computeRebasedSyncOverrides()
        var anyEnqueued = false
        val clearedManualIds = mutableSetOf<String>()

        val touch = nextRealtimeTouch(deviceId)
        for (m in marks) {
            val key = "$deviceId:${m.sessionId}"
            val sess = sessionsById[m.sessionId]
            val unreadSeq = sess?.unreadSequence ?: 0L
            val serverRead = sess?.readSequence ?: 0L
            val current = maxOf(serverRead, rebased.readCursors[key] ?: 0L)
            val manualUnread = sess?.manualUnreadSequence ?: 0L
            val isManualUnread = manualUnread > 0L && manualUnread >= unreadSeq
            val targetSeq = maxOf(m.sequence, unreadSeq, 1L)
            val needsSync = isManualUnread || (m.sequence > current) || forceSync
            if (!needsSync) continue

            enqueueSyncMutation(deviceId, "read", m.sessionId, sequence = targetSeq)
            anyEnqueued = true
            sessionReadTouchSeq[key] = touch
            sessionManualTouchSeq[key] = touch
            LiveProgressNotifier.cancelNotificationsForSession(
                context = appContext,
                deviceId = deviceId,
                sessionId = m.sessionId,
                chatId = sess?.chatId,
            )
            if (isManualUnread) {
                clearedManualIds.add(m.sessionId)
            }
        }
        if (!anyEnqueued) return

        var updatedRecordsToPersist: List<ArchiveRecord>? = null
        if (clearedManualIds.isNotEmpty() && currentRecords != null) {
            val mutable = currentRecords.toMutableList()
            val changed = mutableListOf<ArchiveRecord>()
            for (i in mutable.indices) {
                val rec = mutable[i]
                if (rec.kind == "session" && rec.id in clearedManualIds && rec.manualUnreadSequence != null) {
                    val cleared = rec.copy(manualUnreadSequence = null)
                    mutable[i] = cleared
                    changed.add(cleared)
                }
            }
            if (changed.isNotEmpty()) {
                indexByDevice[deviceId] = mutable
                updatedRecordsToPersist = changed
            }
        }

        rebuildProjections()
        updateLiveProgressNotification()
        scope.launch {
            updatedRecordsToPersist?.let { db.upsertRecords("index:$deviceId", it) }
            flushSyncOutbox(deviceId)
        }
    }

    fun clearSessions(deviceId: String, marks: List<ClearMark>, readMarks: List<ReadMark> = emptyList()) {
        if (marks.isEmpty() || !_state.value.isPaired) return
        val sessionsById = indexByDevice[deviceId].orEmpty()
            .asSequence()
            .filter { it.kind == "session" }
            .associateBy { it.id }
        val readRequestedIds = readMarks.mapTo(HashSet()) { it.sessionId }
        val touch = nextRealtimeTouch(deviceId)
        var anyEnqueued = false
        for (m in marks) {
            val sess = sessionsById[m.sessionId]
            val key = "$deviceId:${m.sessionId}"
            val seq = maxOf(m.sequence, sess?.unreadSequence ?: 0L, 1L)
            val shouldMarkRead = m.markRead == true || m.sessionId in readRequestedIds || (sess?.unreadSequence ?: 0L) > (sess?.readSequence ?: 0L)
            enqueueSyncMutation(
                deviceId = deviceId,
                kind = "clear",
                sessionId = m.sessionId,
                sequence = seq,
                markRead = if (shouldMarkRead) true else null,
            )
            sessionClearTouchSeq[key] = touch
            sessionReadTouchSeq[key] = touch
            anyEnqueued = true
        }
        if (!anyEnqueued) return
        rebuildProjections()
        scope.launch {
            flushSyncOutbox(deviceId)
        }
    }

    fun restoreClearedSession(deviceId: String, sessionId: String, serverClearedSeq: Long) {
        if (!_state.value.isPaired) return
        val key = "$deviceId:$sessionId"
        val touch = nextRealtimeTouch(deviceId)
        enqueueSyncMutation(deviceId, "restore", sessionId, sequence = 0L)
        sessionClearTouchSeq[key] = touch
        rebuildProjections()
        scope.launch {
            flushSyncOutbox(deviceId)
        }
    }

    fun togglePinTopic(deviceId: String, topicId: String, currentlyPinned: Boolean, serverPinnedAt: Long = 0L) {
        if (!_state.value.isPaired) return
        val nextPinnedAt = if (currentlyPinned) 0L else System.currentTimeMillis()
        enqueueSyncMutation(deviceId, "pin", topicId, pinnedAt = nextPinnedAt)
        rebuildProjections()
        scope.launch {
            flushSyncOutbox(deviceId)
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

    suspend fun reconnectPeer(nodeId: String): Result<DeviceInfo> = runCatching {
        val updated = LeverBridge.request<DeviceInfo>("POST", "/native/peers/${enc(nodeId)}/reconnect")
        _state.update { st ->
            val next = st.devices.map { if (it.id == updated.id) updated else it }
            st.copy(devices = next)
        }
        if (updated.online) {
            runCatching { LeverBridge.setWatch(true) }
            syncActiveChatWatch(forceRestart = true)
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
        cleanupDeviceData(nodeId)
        val keepPeers = (status.directPeerIds.orEmpty() + status.cloudPeerIds.orEmpty()).toSet()
        worksStore.pruneRemovedDevices(keepPeers)
        _state.update { it.copy(coreStatus = status) }
        rebuildProjections()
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

    /**
     * Queries online paired Host nodes via `/peer/v1/search/messages` so global
     * search also reaches older messages and unopened topics not yet cached on phone.
     */
    suspend fun searchRemoteMessages(query: String): List<GlobalSearchHit> {
        val q = query.trim()
        if (q.isEmpty()) return emptyList()
        val spacePath = _state.value.spacePath ?: return emptyList()
        val onlineHosts = _state.value.hostDevices.filter { it.online }
        if (onlineHosts.isEmpty()) return emptyList()

        val encoded = URLEncoder.encode(q, "UTF-8").replace("+", "%20")
        val feedRowByKey = _state.value.feedRows.associateBy { "${it.device.id}:${it.agentId}" }

        data class RankedRemote(val ts: Double, val hit: GlobalSearchHit)
        val merged = coroutineScope {
            onlineHosts.map { dev ->
                async {
                    val items: List<RemoteMessageMatch> = withTimeoutOrNull(2500L) {
                        runCatching {
                            LeverBridge.request<List<RemoteMessageMatch>>(
                                "GET",
                                "$spacePath/nodes/${dev.id}/search/messages?query=$encoded&limit=40",
                            )
                        }.getOrDefault(emptyList())
                    }.orEmpty()
                    val devIndex = indexByDevice[dev.id].orEmpty()
                    val chatsById = devIndex.filter { it.kind == "chat" }.associateBy { it.id }
                    val sessionsById = devIndex.filter { it.kind == "session" }.associateBy { it.id }
                    items.mapNotNull { m ->
                        if (m.runId.isEmpty() || m.chatId.isEmpty()) return@mapNotNull null
                        val chat = chatsById[m.chatId]
                        val topic = m.topicId?.takeIf { it.isNotEmpty() }?.let { sessionsById[it] }
                        val aid = m.agentId.ifEmpty { chat?.agentId ?: topic?.agentId.orEmpty() }
                        if (aid.isEmpty()) return@mapNotNull null
                        val agent = agentRecord(dev.id, aid)
                        val feedRow = feedRowByKey["${dev.id}:$aid"]
                        val agentName = agent?.title ?: feedRow?.name ?: aid
                        val title = topic?.title?.takeIf { it.isNotBlank() }
                            ?: chat?.title?.takeIf { it.isNotBlank() }
                            ?: agentName
                        val ts = LeverDate.timestamp(m.createdAt)
                        RankedRemote(
                            ts = ts,
                            hit = GlobalSearchHit(
                                id = "run:${dev.id}:${m.runId}",
                                kind = GlobalSearchHit.Kind.MESSAGE,
                                deviceId = dev.id,
                                deviceName = dev.name.ifEmpty { m.nodeName },
                                agentId = aid,
                                agentName = agentName,
                                avatar = agent?.avatar ?: feedRow?.avatar,
                                avatarSpec = agent?.avatarSpec ?: feedRow?.avatarSpec,
                                chatId = m.chatId,
                                topicId = m.topicId?.takeIf { it.isNotEmpty() },
                                isPrivate = chat?.isPrivate ?: feedRow?.isPrivate ?: false,
                                title = title,
                                subtitle = stripMarkdownPreview(m.text).take(140),
                                timeText = LeverDate.compact(m.createdAt),
                            ),
                        )
                    }
                }
            }.awaitAll().flatten()
        }
        return merged.sortedByDescending { it.ts }.map { it.hit }
    }

    fun mergeGlobalSearchHits(
        local: List<GlobalSearchHit>,
        remote: List<GlobalSearchHit>,
    ): List<GlobalSearchHit> {
        if (remote.isEmpty()) return local
        if (local.isEmpty()) return remote.take(100)
        val seen = local.mapTo(HashSet(local.size + remote.size)) { it.id }
        val combined = ArrayList<GlobalSearchHit>(local.size + remote.size)
        combined.addAll(local)
        for (hit in remote) {
            if (seen.add(hit.id)) {
                combined.add(hit)
            }
        }
        return combined.take(100)
    }

    // MARK: - Deep Link & Push Navigation

    fun handleIncomingUri(uri: Uri) {
        val raw = uri.toString()
        if (isLegacyHubPairLink(raw)) {
            showBanner(
                L(
                    "当前版本已下线 Lever Hub，请改用 Lever Cloud、自建中继或局域网直连配对",
                    "Lever Hub is no longer supported. Use Lever Cloud, Self-hosted Relay, or LAN direct pairing instead.",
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
                if (!_state.value.bootstrapped) {
                    pendingIncomingUri = uri
                    return
                }
                val dev = uri.getQueryParameter("device").orEmpty()
                val agent = uri.getQueryParameter("agent").orEmpty()
                val chat = uri.getQueryParameter("chat")?.takeIf { it.isNotBlank() }
                val topic = (uri.getQueryParameter("topic") ?: uri.getQueryParameter("session"))?.takeIf { it.isNotBlank() }
                val noticeId = uri.getQueryParameter("notice")?.trim()?.ifBlank { null }
                if (dev.isNotEmpty() && agent.isNotEmpty()) {
                    if (noticeId != null) {
                        _state.update { it.copy(highlightedNoticeId = noticeId) }
                    }
                    openChat(
                        ChatRoute(
                            deviceId = dev,
                            agentId = agent,
                            chatId = chat,
                            isPrivate = false,
                            initialTopicId = topic,
                            scope = ChatViewScope.SINGLE_CHAT,
                        ),
                    )
                }
            }
            "works" -> {
                if (!_state.value.bootstrapped) {
                    pendingIncomingUri = uri
                    return
                }
                val dev = uri.getQueryParameter("device")?.trim()?.takeIf { it.isNotEmpty() }
                val taskId = uri.getQueryParameter("task")?.trim()?.takeIf { it.isNotEmpty() }
                if (dev != null && taskId != null) {
                    worksStore.requestOpenTask(dev, taskId)
                } else if (dev != null) {
                    worksStore.selectWorksDeviceFilter(dev)
                }
                selectTab(MainTab.WORKS)
                worksStore.refreshAll(silent = true)
            }
        }
    }

    fun handlePushPayloadOpen(payload: String) {
        if (payload.isBlank()) return
        if (!_state.value.bootstrapped) {
            pendingPushPayload = payload
            return
        }
        scope.launch {
            val notice = runCatching { LeverBridge.openPush(payload) }.getOrNull() ?: return@launch
            if (!tryOpenPushNotice(notice)) {
                pendingPushNotice = notice
                refreshAll(silent = true)
            }
        }
    }

    private fun consumePendingPushNoticeIfReady() {
        val pending = pendingPushNotice ?: return
        if (tryOpenPushNotice(pending)) {
            pendingPushNotice = null
        }
    }

    private fun tryOpenPushNotice(notice: PushNotice): Boolean {
        val noticeId = notice.noticeId?.trim()?.takeIf { it.isNotEmpty() && notice.subKind == "script_notice" }
        val devRecords = indexByDevice[notice.deviceId].orEmpty()
        val agentId = notice.agentId?.takeIf { it.isNotBlank() }
            ?: devRecords.firstOrNull { it.kind == "chat" && it.id == notice.chatId }?.agentId
            ?: devRecords.firstOrNull { it.kind == "session" && it.id == notice.sessionId }?.agentId
            ?: return false
        val sid = notice.sessionId?.takeIf { it.isNotBlank() }
        val indexedSess = sid?.let { id -> devRecords.firstOrNull { it.kind == "session" && it.id == id } }
        val knownMainForChat = notice.chatId?.let { cid ->
            devRecords.firstOrNull { it.kind == "session" && it.chatId == cid && it.type == "main" }
        }
        val topicId = when {
            sid == null -> null
            indexedSess != null -> if (indexedSess.type == "topic") sid else null
            sid == notice.chatId -> null
            knownMainForChat != null && knownMainForChat.id == sid -> null
            knownMainForChat != null -> sid // New topic not yet in indexByDevice
            !notice.sessionTitle.isNullOrBlank() -> sid // Topic push carrying title before first overview
            else -> null
        }
        val isPrivate = indexedSess?.isPrivate
            ?: devRecords.firstOrNull { it.kind == "chat" && it.id == notice.chatId }?.isPrivate
            ?: false
        if (noticeId != null) {
            _state.update { it.copy(highlightedNoticeId = noticeId) }
        }
        openChat(
            ChatRoute(
                deviceId = notice.deviceId,
                agentId = agentId,
                chatId = notice.chatId,
                isPrivate = isPrivate,
                initialTopicId = topicId,
                scope = ChatViewScope.SINGLE_CHAT,
            ),
        )
        return true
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
        val rebased = computeRebasedSyncOverrides()
        val rows = LeverStoreProjections.buildFeedRows(
            devices = st.devices,
            indexByDevice = indexByDevice,
            localReadCursors = rebased.readCursors,
            localClearedCursors = rebased.clearedCursors,
            localRestoreBase = rebased.restoreBase,
            localPinOverrides = rebased.pinOverrides,
            composerDrafts = st.composerDrafts,
            sortPreference = st.agentSortPreference,
            topicSortPreference = st.topicSortPreference,
            prioritizePendingApprovals = st.prioritizePendingApprovals,
            pinnedAgentKeys = st.pinnedAgentKeys,
            manualOrder = st.manualAgentOrder,
            watchedSessionsByDevice = activeWatchedSessionIdsByDevice,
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
                localReadCursors = rebased.readCursors,
                localClearedCursors = rebased.clearedCursors,
                localRestoreBase = rebased.restoreBase,
                localPinOverrides = rebased.pinOverrides,
            )
        }
        val drawer = computeActiveDrawer(st, rebased)
        val timeline = computeActiveTimeline(st, rebased)
        _state.update {
            it.copy(
                feedRows = rows,
                totalUnread = rows.sumOf { r -> r.unreadSessionCount },
                totalPending = maxOf(rows.sumOf { r -> r.pendingApprovalCount }, attentionRequests.size),
                totalRunning = rows.count { r -> r.isRunning },
                pendingAttentionRequests = attentionRequests,
                masterPadSummary = masterPad,
                activeDrawer = drawer ?: it.activeDrawer,
                activeTimeline = timeline ?: it.activeTimeline,
            )
        }
    }

    private fun computeActiveDrawer(
        st: LeverUiState,
        rebased: RebasedSyncOverrides = computeRebasedSyncOverrides(),
    ): AgentDrawerData? {
        val topicRoute = st.activeTopicRoute
        val chatRoute = st.activeChatRoute
        val deviceId = topicRoute?.deviceId ?: chatRoute?.deviceId ?: return null
        val agentId = topicRoute?.agentId ?: chatRoute?.agentId ?: return null
        return LeverStoreProjections.buildAgentDrawerData(
            deviceId = deviceId,
            agentId = agentId,
            indexRecords = indexByDevice[deviceId].orEmpty(),
            localReadCursors = rebased.readCursors,
            localClearedCursors = rebased.clearedCursors,
            localRestoreBase = rebased.restoreBase,
            localPinOverrides = rebased.pinOverrides,
            composerDrafts = st.composerDrafts,
            topicSortPreference = st.topicSortPreference,
            watchedSessions = activeWatchedSessionIdsByDevice[deviceId].orEmpty(),
        )
    }

    private fun rebuildActiveDrawer() {
        val drawer = computeActiveDrawer(_state.value) ?: return
        _state.update { it.copy(activeDrawer = drawer) }
    }

    private fun computeActiveTimeline(
        st: LeverUiState,
        rebased: RebasedSyncOverrides = computeRebasedSyncOverrides(),
    ): TimelineSnapshot? {
        val topicRoute = st.activeTopicRoute
        if (topicRoute != null) {
            val key = chatKey(topicRoute.deviceId, topicRoute.chatId, topicRoute.isPrivate)
            val tKey = "$key|${topicRoute.topicId}"
            val indexForChat = indexByDevice[topicRoute.deviceId].orEmpty().filter {
                (it.kind == "chat" && it.id == topicRoute.chatId) ||
                    (it.kind == "session" && it.chatId == topicRoute.chatId)
            }
            val detailRecords = chatRecordsByKey[key].orEmpty()
            // Overlay authoritative /overview session state on top of detail records so unpin/restore/idle updates take effect.
            val combinedRecords = if (indexForChat.isEmpty()) detailRecords else mergeChatRecords(detailRecords, indexForChat, preserveLiveStatus = false)
            val combinedQueued = (queuedRunsByKey[key].orEmpty() + queuedRunsByTopicKey[tKey].orEmpty()).distinctBy { it.id }
            return LeverStoreProjections.buildTimelineSnapshot(
                deviceId = topicRoute.deviceId,
                chatId = topicRoute.chatId,
                agentId = topicRoute.agentId,
                records = combinedRecords,
                queuedRuns = combinedQueued,
                comparisons = comparisonsByKey[key].orEmpty(),
                pendingSends = pendingSends,
                localReadCursors = rebased.readCursors,
                localClearedCursors = rebased.clearedCursors,
                localRestoreBase = rebased.restoreBase,
                localPinOverrides = rebased.pinOverrides,
                composerDrafts = st.composerDrafts,
                watchedSessions = activeWatchedSessionIdsByDevice[topicRoute.deviceId].orEmpty(),
            )
        }

        val route = st.activeChatRoute ?: return null
        val key = route.chatId?.let { chatKey(route.deviceId, it, route.isPrivate) }
        val indexSessions = route.chatId?.let { cid ->
            indexByDevice[route.deviceId].orEmpty().filter {
                (it.kind == "chat" && it.id == cid) || (it.kind == "session" && it.chatId == cid)
            }
        }.orEmpty()
        val detailRecords = key?.let { chatRecordsByKey[it] }.orEmpty()
        val combinedRecords = if (indexSessions.isEmpty()) detailRecords else mergeChatRecords(detailRecords, indexSessions, preserveLiveStatus = false)
        return LeverStoreProjections.buildTimelineSnapshot(
            deviceId = route.deviceId,
            chatId = route.chatId,
            agentId = route.agentId,
            records = combinedRecords,
            queuedRuns = key?.let { queuedRunsByKey[it] }.orEmpty(),
            comparisons = key?.let { comparisonsByKey[it] }.orEmpty(),
            pendingSends = pendingSends,
            localReadCursors = rebased.readCursors,
            localClearedCursors = rebased.clearedCursors,
            localRestoreBase = rebased.restoreBase,
            localPinOverrides = rebased.pinOverrides,
            composerDrafts = st.composerDrafts,
            watchedSessions = activeWatchedSessionIdsByDevice[route.deviceId].orEmpty(),
        )
    }

    private fun rebuildActiveTimeline() {
        val snap = computeActiveTimeline(_state.value) ?: return
        _state.update { it.copy(activeTimeline = snap) }
    }

    private fun updateLiveProgressNotification() {
        val st = _state.value
        val activeRow = st.feedRows.firstOrNull { it.pendingApprovalCount > 0 }
            ?: st.feedRows.firstOrNull { it.isRunning }
        val activeTopicTitle = activeRow?.let { row ->
            (row.activeTopics.firstOrNull { it.status == "approval" || it.pendingCount > 0 }
                ?: row.activeTopics.firstOrNull { it.status == "running" })
                ?.title
                ?.trim()
                ?.takeIf { it.isNotEmpty() }
        }
        val deepLink = activeRow?.let {
            "leverdevice://open?device=${enc(it.device.id)}&agent=${enc(it.agentId)}&chat=${enc(it.latestChat?.id.orEmpty())}"
        }
        LiveProgressNotifier.update(
            context = appContext,
            mode = st.liveProgressMode,
            runningCount = st.totalRunning,
            pendingApprovalCount = st.totalPending,
            primaryAgentName = activeRow?.name,
            primaryTitle = activeTopicTitle,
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
        val body = stripMarkdownPreview(notice.body?.trim().orEmpty())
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

    private fun mergeChatRecords(
        existing: List<ArchiveRecord>,
        incoming: List<ArchiveRecord>,
        preserveLiveStatus: Boolean = false,
    ): List<ArchiveRecord> {
        val map = LinkedHashMap<String, ArchiveRecord>(existing.size + incoming.size)
        for (r in existing) map["${r.kind}:${r.id}"] = r
        for (r in incoming) {
            val key = "${r.kind}:${r.id}"
            val prev = map[key]
            map[key] = if (prev != null && r.kind == "session") {
                mergeSessionRecord(prev, r, preserveLiveStatus = preserveLiveStatus)
            } else {
                r
            }
        }
        return map.values.toList()
    }

    internal data class MergeDiffResult(
        val merged: List<ArchiveRecord>,
        val changed: List<ArchiveRecord>,
    )

    internal data class PruneResult(
        val records: List<ArchiveRecord>,
        val deletedKeys: List<Pair<String, String>>,
    )

    internal data class PaginationResult(
        val hasMore: Boolean,
        val nextBefore: Long?,
        val resetReachedStart: Boolean = false,
    )

    companion object {
        const val DEMO_PAIR_LINK = "leverdevice://pair?demo=1"
        const val PAGE_SIZE = 30

        internal val WORKS_NODE_EVENT_TYPES = setOf(
            "issues",
            "external-tasks",
            "projects",
            "worktrees",
            "task-reminder",
            "task-note",
            "note-handover",
            "task-bookmark-note",
            "task-draft-note",
            "works-organization",
            "task-views",
            "task-reminder-settings",
            "task-dispatch-settings",
            "task-sources",
            "task-notes-directory",
            "automations",
            "automation-runs",
            "pr-alert",
            "session-pr",
            "sync",
        )

        internal val RUN_STEPS_SETTLED_STATUSES = setOf(
            "completed",
            "failed",
            "interrupted",
            "paused",
            "cancelled",
        )

        internal fun isTerminalRunStatus(status: String?): Boolean =
            status == "completed" || status == "failed" || status == "interrupted" || status == "cancelled"

        internal fun isUnsettledRunForDelta(run: ArchiveRecord): Boolean {
            val st = run.status
            if (isActiveRunStatus(st) || st == "queued" || st == "unverifiable" || st == "paused" || st == "sending") {
                return true
            }
            if (st != "cancelled" && run.items.isNullOrEmpty() && run.error.isNullOrEmpty() && (run.stepCount ?: 0) == 0) {
                return true
            }
            return false
        }

        internal fun computeDeltaAfterSequence(
            existing: List<ArchiveRecord>,
            sessionId: String?,
            expectedSessions: List<ArchiveRecord> = emptyList(),
        ): Long {
            val runs = if (sessionId != null) {
                existing.filter { it.kind == "run" && it.superseded != true && it.sessionId == sessionId }
            } else {
                val mainSessionId = expectedSessions.firstOrNull { it.type == "main" }?.id
                    ?: existing.firstOrNull { it.kind == "session" && it.type == "main" }?.id
                val topicSessionIds = existing
                    .filter { it.kind == "session" && it.type == "topic" }
                    .mapTo(HashSet()) { it.id }
                when {
                    mainSessionId != null -> existing.filter {
                        it.kind == "run" && it.superseded != true && it.sessionId == mainSessionId
                    }
                    topicSessionIds.isNotEmpty() -> existing.filter {
                        it.kind == "run" && it.superseded != true && (it.sessionId.isNullOrBlank() || it.sessionId !in topicSessionIds)
                    }
                    else -> existing.filter { it.kind == "run" && it.superseded != true }
                }
            }
            if (runs.isEmpty()) return 0L
            val unsettledSeqs = runs.filter(::isUnsettledRunForDelta).mapNotNull { it.sequence }
            if (unsettledSeqs.isNotEmpty()) {
                return maxOf(0L, unsettledSeqs.min() - 1L)
            }
            if (expectedSessions.isNotEmpty()) {
                val runsBySession = runs.groupBy { it.sessionId.orEmpty() }
                for (sess in expectedSessions) {
                    val sessRuns = runsBySession[sess.id].orEmpty()
                    val expectedUnread = sess.unreadSequence ?: 0L
                    val cachedUnread = sessRuns.mapNotNull { it.unreadSequence }.maxOrNull() ?: 0L
                    if (expectedUnread > cachedUnread) return 0L
                    if ((sess.replyCount ?: 0) > 0 && sessRuns.isEmpty()) return 0L
                    val expectedFinishedTs = LeverDate.timestamp(sess.finishedAt)
                    if (expectedFinishedTs > 0.0) {
                        val cachedFinishedTs = sessRuns.maxOfOrNull { LeverDate.timestamp(it.finishedAt) } ?: 0.0
                        if (expectedFinishedTs > cachedFinishedTs + 0.5) return 0L
                    }
                }
            }
            return runs.mapNotNull { it.sequence }.maxOrNull() ?: 0L
        }

        internal fun shouldPreserveExistingRecord(
            existing: ArchiveRecord,
            incoming: ArchiveRecord,
            fromCache: Boolean,
            isOlderPage: Boolean,
        ): Boolean {
            if (!fromCache && !isOlderPage) return false
            return when (existing.kind) {
                "run" -> {
                    if (existing.superseded == true && incoming.superseded != true) return true
                    val existingTerminal = isTerminalRunStatus(existing.status)
                    val incomingTerminal = isTerminalRunStatus(incoming.status)
                    if (existingTerminal && (!incomingTerminal || incoming.status == "unverifiable")) return true
                    if (fromCache && incoming.status == "unverifiable" && existing.status != "unverifiable") return true
                    val existingItems = existing.items?.size ?: 0
                    val incomingItems = incoming.items?.size ?: 0
                    val existingUpd = LeverDate.timestamp(existing.updatedAt ?: existing.finishedAt)
                    val incomingUpd = LeverDate.timestamp(incoming.updatedAt ?: incoming.finishedAt)
                    if (existingItems > incomingItems && incomingUpd <= existingUpd) return true
                    if (existingUpd > incomingUpd + 0.5) return true
                    if ((existing.status == "running" || existing.status == "starting") &&
                        (incoming.status == "running" || incoming.status == "starting") &&
                        incomingItems <= existingItems
                    ) {
                        val eItems = existing.items.orEmpty()
                        val iItems = incoming.items.orEmpty()
                        for (eItem in eItems) {
                            if ((eItem.status == "running" || eItem.status == "starting") &&
                                (eItem.kind == "text" || eItem.kind == "reasoning")
                            ) {
                                val eText = eItem.text.orEmpty()
                                val iItem = iItems.firstOrNull { it.id == eItem.id && it.kind == eItem.kind }
                                val iText = iItem?.text.orEmpty()
                                if (eText.length > iText.length && eText.startsWith(iText)) return true
                            }
                        }
                    }
                    false
                }
                "session" -> {
                    if ((existing.unreadSequence ?: 0L) > (incoming.unreadSequence ?: 0L)) return true
                    if ((existing.readSequence ?: 0L) > (incoming.readSequence ?: 0L) &&
                        (existing.unreadSequence ?: 0L) >= (incoming.unreadSequence ?: 0L)
                    ) return true
                    val existingMsg = LeverDate.timestamp(existing.messageAt)
                    val incomingMsg = LeverDate.timestamp(incoming.messageAt)
                    if (existingMsg > incomingMsg + 0.5) return true
                    if (isOlderPage) {
                        val existingUpd = LeverDate.timestamp(existing.updatedAt)
                        val incomingUpd = LeverDate.timestamp(incoming.updatedAt)
                        if (existingUpd >= incomingUpd) return true
                    }
                    false
                }
                "request" -> existing.status != "pending" && incoming.status == "pending"
                "chat" -> {
                    if (isOlderPage) {
                        LeverDate.timestamp(existing.updatedAt) >= LeverDate.timestamp(incoming.updatedAt)
                    } else {
                        false
                    }
                }
                else -> false
            }
        }

        internal fun mergeRecordsDiff(
            existing: List<ArchiveRecord>,
            incoming: List<ArchiveRecord>,
            fromCache: Boolean = false,
            isOlderPage: Boolean = false,
        ): MergeDiffResult {
            if (incoming.isEmpty()) return MergeDiffResult(existing, emptyList())
            val map = LinkedHashMap<String, ArchiveRecord>(existing.size + incoming.size)
            for (r in existing) map["${r.kind}:${r.id}"] = r
            val changed = mutableListOf<ArchiveRecord>()
            for (r in incoming) {
                val k = "${r.kind}:${r.id}"
                val prev = map[k]
                if (prev != null) {
                    if (prev == r) continue
                    if (shouldPreserveExistingRecord(prev, r, fromCache = fromCache, isOlderPage = isOlderPage)) {
                        if (prev.kind == "session" &&
                            ((prev.opening == null && r.opening != null) || (prev.handoffFrom == null && r.handoffFrom != null))
                        ) {
                            val patched = prev.copy(
                                opening = prev.opening ?: r.opening,
                                handoffFrom = prev.handoffFrom ?: r.handoffFrom,
                            )
                            map[k] = patched
                            changed.add(patched)
                        }
                        continue
                    }
                    val candidate = when (prev.kind) {
                        "run" -> LiveTextProgress.preserveActiveRunProgress(prev, r)
                        "session" -> mergeSessionRecord(prev, r, preserveLiveStatus = true)
                        else -> r
                    }
                    if (candidate == prev) continue
                    map[k] = candidate
                    changed.add(candidate)
                } else {
                    map[k] = r
                    changed.add(r)
                }
            }
            if (changed.isEmpty()) return MergeDiffResult(existing, emptyList())
            return MergeDiffResult(map.values.toList(), changed)
        }

        internal fun pruneStaleRecordsInWindow(
            existing: List<ArchiveRecord>,
            page: PeerHistory,
            incomingRecords: List<ArchiveRecord>,
            queuedRecords: List<ArchiveRecord>,
            chatId: String,
            mainSessionId: String?,
            topicId: String?,
        ): PruneResult {
            val hasAuthoritativeRunWindow = page.windowRunIds != null
            val liveRunIds = HashSet<String>()
            if (hasAuthoritativeRunWindow) {
                page.windowRunIds?.let(liveRunIds::addAll)
                incomingRecords.filter { it.kind == "run" }.forEach { liveRunIds.add(it.id) }
                queuedRecords.forEach { liveRunIds.add(it.id) }
            }
            val livePendingRequestIds = incomingRecords
                .filter { it.kind == "request" && it.status == "pending" }
                .mapTo(HashSet()) { it.id }
            val liveRequestIds = incomingRecords
                .filter { it.kind == "request" }
                .mapTo(HashSet()) { it.id }

            val windowFloor: Long? = if (!topicId.isNullOrEmpty()) {
                if (page.nextBefore == null || page.nextBefore == 0L) 0L else page.windowMinSequence
            } else {
                if (page.hasMore == false) 0L else page.windowMinSequence
            }

            val deleted = mutableListOf<Pair<String, String>>()
            val kept = ArrayList<ArchiveRecord>(existing.size)
            for (r in existing) {
                if (hasAuthoritativeRunWindow && r.kind == "run" && r.id !in liveRunIds) {
                    val inScope = when {
                        !topicId.isNullOrEmpty() -> r.sessionId == topicId
                        !mainSessionId.isNullOrEmpty() -> r.sessionId == mainSessionId
                        else -> false
                    }
                    if (inScope) {
                        val isStaleQueued = r.status == "queued"
                        val seq = r.sequence ?: 0L
                        val inWindow = windowFloor != null && (windowFloor == 0L || (seq > 0L && seq >= windowFloor))
                        if (isStaleQueued || inWindow) {
                            deleted.add(r.kind to r.id)
                            continue
                        }
                    }
                } else if (r.kind == "request" && r.status == "pending" && r.id !in livePendingRequestIds && r.id !in liveRequestIds) {
                    val inScope = if (!topicId.isNullOrEmpty()) {
                        r.sessionId == topicId
                    } else {
                        r.chatId == chatId
                    }
                    if (inScope) {
                        deleted.add(r.kind to r.id)
                        continue
                    }
                }
                kept.add(r)
            }
            if (deleted.isEmpty()) return PruneResult(existing, emptyList())
            return PruneResult(kept, deleted)
        }

        private fun minPositive(a: Long?, b: Long?): Long? {
            val av = a?.takeIf { it > 0L }
            val bv = b?.takeIf { it > 0L }
            return when {
                av != null && bv != null -> minOf(av, bv)
                else -> av ?: bv
            }
        }

        internal fun computeMainTailPagination(
            page: PeerHistory,
            incomingRecords: List<ArchiveRecord>,
            mainSessionId: String?,
            wasInitialTail: Boolean,
            afterSeq: Long,
            currentHasMore: Boolean?,
            currentNextBefore: Long?,
            reachedStart: Boolean,
        ): PaginationResult {
            val oldestMainRunSeq = incomingRecords
                .filter {
                    it.kind == "run" && it.superseded != true &&
                        (mainSessionId == null || it.sessionId == mainSessionId)
                }
                .mapNotNull { it.sequence }
                .filter { it > 0L }
                .minOrNull()
            val pageMinSeq = page.minEntrySequence ?: page.nextBefore?.takeIf { it > 0L } ?: oldestMainRunSeq

            if (reachedStart && !wasInitialTail) {
                return PaginationResult(hasMore = false, nextBefore = null)
            }
            if (afterSeq > 0L && !wasInitialTail) {
                val mergedNext = minPositive(currentNextBefore, pageMinSeq)
                val hasMore = currentHasMore ?: (page.hasMore == true && (mergedNext ?: 0L) > 1L)
                return PaginationResult(hasMore = hasMore, nextBefore = if (hasMore) mergedNext else null)
            }
            val mergedNext = minPositive(currentNextBefore, pageMinSeq)
            val hasMore = page.hasMore == true && (mergedNext ?: 0L) > 1L
            return PaginationResult(
                hasMore = hasMore,
                nextBefore = if (hasMore) mergedNext else null,
                resetReachedStart = wasInitialTail && hasMore,
            )
        }

        internal fun computeMainOlderPagination(
            page: PeerHistory,
            incomingRecords: List<ArchiveRecord>,
            mainSessionId: String?,
            before: Long,
        ): PaginationResult {
            val olderMainRunSeq = incomingRecords
                .filter {
                    it.kind == "run" && it.superseded != true &&
                        (mainSessionId == null || it.sessionId == mainSessionId) &&
                        (it.sequence ?: Long.MAX_VALUE) < before
                }
                .mapNotNull { it.sequence }
                .filter { it > 0L }
                .minOrNull()
            val candidate = page.minEntrySequence?.takeIf { it < before }
                ?: page.nextBefore?.takeIf { it > 0L && it < before }
                ?: olderMainRunSeq
            val hasMore = page.hasMore == true && candidate != null && candidate > 1L && candidate < before
            return PaginationResult(hasMore = hasMore, nextBefore = if (hasMore) candidate else null)
        }

        internal fun computeTopicTailPagination(
            page: PeerHistory,
            incomingRecords: List<ArchiveRecord>,
            topicId: String,
            wasInitialTail: Boolean,
            afterSeq: Long,
            currentHasMore: Boolean?,
            currentNextBefore: Long?,
        ): PaginationResult {
            val topicRuns = incomingRecords.filter {
                it.kind == "run" && it.sessionId == topicId && it.superseded != true
            }
            val minRunSeq = topicRuns.mapNotNull { it.sequence }.filter { it > 0L }.minOrNull()
            val explicitNext = page.nextBefore

            if (currentHasMore == false && !wasInitialTail) {
                return PaginationResult(hasMore = false, nextBefore = null)
            }
            if (afterSeq > 0L && !wasInitialTail) {
                val mergedNext = minPositive(currentNextBefore, explicitNext?.takeIf { it > 0L } ?: minRunSeq)
                val hasMore = currentHasMore ?: ((explicitNext ?: 0L) > 0L)
                return PaginationResult(hasMore = hasMore, nextBefore = if (hasMore) mergedNext else null)
            }
            return when {
                explicitNext != null -> {
                    if (explicitNext > 0L) {
                        val mergedNext = minPositive(currentNextBefore, explicitNext)
                        PaginationResult(hasMore = true, nextBefore = mergedNext)
                    } else {
                        PaginationResult(hasMore = false, nextBefore = null)
                    }
                }
                page.hasMore == true && (minRunSeq ?: 0L) > 1L -> {
                    PaginationResult(hasMore = true, nextBefore = minPositive(currentNextBefore, minRunSeq))
                }
                page.hasMore == null && topicRuns.size >= PAGE_SIZE && (minRunSeq ?: 0L) > 1L -> {
                    PaginationResult(hasMore = true, nextBefore = minPositive(currentNextBefore, minRunSeq))
                }
                else -> PaginationResult(hasMore = false, nextBefore = null)
            }
        }

        internal fun computeTopicOlderPagination(
            page: PeerHistory,
            incomingRecords: List<ArchiveRecord>,
            topicId: String,
            before: Long,
        ): PaginationResult {
            val olderTopicRuns = incomingRecords.filter {
                it.kind == "run" && it.sessionId == topicId && it.superseded != true &&
                    (it.sequence ?: Long.MAX_VALUE) < before
            }
            val minReturned = olderTopicRuns.mapNotNull { it.sequence }.filter { it > 0L }.minOrNull() ?: 0L
            val explicitNext = page.nextBefore
            return when {
                explicitNext != null -> {
                    if (explicitNext > 0L && explicitNext < before) {
                        PaginationResult(hasMore = true, nextBefore = explicitNext)
                    } else {
                        PaginationResult(hasMore = false, nextBefore = null)
                    }
                }
                olderTopicRuns.size >= PAGE_SIZE && minReturned > 1L && minReturned < before -> {
                    PaginationResult(hasMore = true, nextBefore = minReturned)
                }
                else -> PaginationResult(hasMore = false, nextBefore = null)
            }
        }

        internal fun satisfiesExpectedSteps(items: List<RunItem>, expectedCount: Int): Boolean {
            if (items.isEmpty()) return expectedCount <= 0
            if (items.any { it.status == "running" || it.status == "starting" }) return false
            if (expectedCount <= 0) return true
            val rawActivityCount = items.count { it.kind != "text" && it.kind != "user" && it.kind != "subagent" }
            if (rawActivityCount >= expectedCount) return true
            val ordinary = items.filter { it.kind != "user" && it.kind != "subagent" }
            val foldableCount = ordinary.filterIndexed { idx, item ->
                if (idx == ordinary.lastIndex) {
                    false
                } else {
                    item.kind != "text" || !item.isRetainedCompletedText(false)
                }
            }.size
            return maxOf(rawActivityCount, foldableCount) >= expectedCount
        }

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

        internal fun mergeSessionRecord(
            existing: ArchiveRecord,
            incoming: ArchiveRecord,
            preserveLiveStatus: Boolean = false,
        ): ArchiveRecord {
            val inUnread = incoming.unreadSequence ?: 0L
            val exUnread = existing.unreadSequence ?: 0L
            val inMsgTs = LeverDate.timestamp(incoming.messageAt)
            val exMsgTs = LeverDate.timestamp(existing.messageAt)
            val inFinTs = LeverDate.timestamp(incoming.finishedAt)
            val exFinTs = LeverDate.timestamp(existing.finishedAt)
            val inUpdTs = LeverDate.timestamp(incoming.updatedAt)
            val exUpdTs = LeverDate.timestamp(existing.updatedAt)
            val incomingHasActivity = inUnread > 0L || inMsgTs > 0.0 || inFinTs > 0.0 || !incoming.preview.isNullOrBlank()
            val updNotStale = incoming.updatedAt.isNullOrBlank() || inUpdTs >= exUpdTs
            val incomingFresher = inUnread >= exUnread && inMsgTs >= exMsgTs && updNotStale

            val inRead = incoming.readSequence ?: 0L
            val exRead = existing.readSequence ?: 0L
            val nextReadSeq = maxOf(exRead, inRead).takeIf { it > 0L } ?: (existing.readSequence ?: incoming.readSequence)
            val nextReadAt = if (incomingFresher && inRead >= exRead) {
                incoming.readAt
            } else {
                existing.readAt ?: incoming.readAt
            }
            val nextManualUnread = if (incomingFresher) {
                incoming.manualUnreadSequence
            } else {
                existing.manualUnreadSequence
            }
            val nextCleared = if (incomingFresher) {
                incoming.clearedSequence
            } else {
                existing.clearedSequence
            }
            val nextPinnedAt = if (incomingFresher) {
                incoming.pinnedAt
            } else {
                existing.pinnedAt
            }
            val nextActiveStatus = if (!preserveLiveStatus && incomingFresher) {
                incoming.activeStatus
            } else {
                incoming.activeStatus ?: existing.activeStatus
            }
            val nextPendingCount = if (!preserveLiveStatus && incomingFresher) {
                incoming.pendingCount
            } else {
                incoming.pendingCount ?: existing.pendingCount
            }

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
                contextResets = if (incomingFresher && incoming.contextResets != null) incoming.contextResets else (incoming.contextResets ?: existing.contextResets),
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
                activeStatus = nextActiveStatus,
                pendingCount = nextPendingCount,
                replyCount = maxOf(existing.replyCount ?: 0, incoming.replyCount ?: 0).takeIf { it > 0 } ?: (existing.replyCount ?: incoming.replyCount),
                unreadSequence = maxOf(exUnread, inUnread).takeIf { it > 0L } ?: (existing.unreadSequence ?: incoming.unreadSequence),
                readSequence = nextReadSeq,
                readAt = nextReadAt,
                manualUnreadSequence = nextManualUnread,
                clearedSequence = nextCleared,
                pinnedAt = nextPinnedAt,
            )
        }

        fun chatKey(deviceId: String, chatId: String, isPrivate: Boolean): String =
            "$deviceId|$chatId|${if (isPrivate) "1" else "0"}"

        fun enc(s: String): String = URLEncoder.encode(s, "UTF-8").replace("+", "%20")

        /**
         * Determines the targeted `/overview` sync delay for an incoming node_event signal.
         * Returns `null` when no overview sync is needed (e.g. `session-runtime`, or a
         * steady running `"run"` checkpoint for the actively watched chat stream).
         */
        internal fun nodeSignalIndexSyncDelayMs(
            signal: PeerSignalEvent,
            watchedByChatStream: Boolean,
            knownLiveRuns: List<ArchiveRecord>,
            knownChatRecords: List<ArchiveRecord>,
        ): Long? {
            val evType = signal.type.orEmpty()
            if (evType == "session-runtime") return null
            val isSteadyRunningCheckpoint =
                (evType == "run" || evType == "run-updated" || evType == "item") &&
                    isKnownRunningUnchanged(signal, knownLiveRuns, knownChatRecords)
            if (isSteadyRunningCheckpoint) {
                return if (watchedByChatStream) null else 2_500L
            }
            return 350L
        }

        private fun isKnownRunningUnchanged(
            signal: PeerSignalEvent,
            knownLiveRuns: List<ArchiveRecord>,
            knownChatRecords: List<ArchiveRecord>,
        ): Boolean {
            val runId = signal.runId?.takeIf { it.isNotBlank() } ?: return false
            if (signal.runStatus != "running" || signal.runWaiting == true) return false
            fun matches(rec: ArchiveRecord): Boolean {
                val sameStatus = rec.status == "running"
                val sameWaiting = rec.waitingOn.isNullOrEmpty() && (rec.pendingCount ?: 0) == 0
                val sameCanPause = signal.runCanPause == null || (rec.canPause ?: false) == signal.runCanPause
                return sameStatus && sameWaiting && sameCanPause &&
                    rec.modelQueuePosition == signal.runModelQueuePosition
            }
            knownLiveRuns.firstOrNull { it.id == runId }?.let { if (matches(it)) return true }
            knownChatRecords.firstOrNull { it.kind == "run" && it.id == runId }?.let { if (matches(it)) return true }
            return false
        }
    }
}

// Host acknowledgements cover a prefix, including previously queued operations.
internal fun List<SyncOutboxMutation>.nextSyncBatch(online: Boolean, now: Double): List<SyncOutboxMutation> {
    val batch = take(200)
    if (!online && batch.all { it.state == "dropbox" && now - it.updatedAt < 30.0 }) return emptyList()
    return batch
}
