package app.lever.mobile.store

import app.lever.mobile.i18n.L
import app.lever.mobile.model.*

/**
 * Pure deterministic projection builders mirroring iOS LeverStore+Projections.swift.
 * Kept side-effect-free for 120fps Compose stability and JVM unit testing.
 */
object LeverStoreProjections {

    fun effectiveReadSequence(
        deviceId: String,
        sessionId: String,
        recordRead: Long?,
        hubReadCursors: Map<String, Map<String, Long>>,
        localReadCursors: Map<String, Long>,
    ): Long {
        val hub = hubReadCursors[deviceId]?.get(sessionId) ?: 0L
        val local = localReadCursors["$deviceId:$sessionId"] ?: 0L
        return maxOf(recordRead ?: 0L, hub, local)
    }

    fun effectiveClearedSequence(
        deviceId: String,
        sessionId: String,
        recordCleared: Long?,
        hubClearedCursors: Map<String, Map<String, Long>>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
    ): Long {
        val key = "$deviceId:$sessionId"
        val server = maxOf(recordCleared ?: 0L, hubClearedCursors[deviceId]?.get(sessionId) ?: 0L)
        val local = localClearedCursors[key]
        if (local == 0L) {
            val base = localRestoreBase[key] ?: 0L
            return if (server > base) server else 0L
        }
        return maxOf(server, local ?: 0L)
    }

    fun effectivePinnedAt(
        deviceId: String,
        sessionId: String,
        recordPinnedAt: Long?,
        overrides: Map<String, LocalPinOverride>,
    ): Long {
        val key = "$deviceId:$sessionId"
        val ov = overrides[key]
        val server = recordPinnedAt ?: 0L
        return if (ov != null && server == ov.baseServerPinnedAt) ov.pinnedAt else server
    }

    fun buildFeedRows(
        devices: List<DeviceInfo>,
        indexByDevice: Map<String, List<ArchiveRecord>>,
        hubReadCursors: Map<String, Map<String, Long>>,
        localReadCursors: Map<String, Long>,
        hubClearedCursors: Map<String, Map<String, Long>>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        sortPreference: AgentSortPreference,
        topicSortPreference: TopicSortPreference,
        prioritizePendingApprovals: Boolean,
        pinnedAgentKeys: Set<String>,
        manualOrder: List<String>,
    ): List<AgentFeedRow> {
        val hostDevices = devices.filter { (it.role == "workstation" || it.role == "executor") && !it.revoked }
        val rows = mutableListOf<AgentFeedRow>()

        for (device in hostDevices) {
            val records = indexByDevice[device.id].orEmpty()
            val agents = records.filter { it.kind == "agent" && it.archived != true }
            val chatsByAgent = records.filter { it.kind == "chat" }.groupBy { it.agentId.orEmpty() }
            val sessionsByAgent = records.filter { it.kind == "session" && it.backgroundOnly != true }
                .groupBy { it.agentId.orEmpty() }

            for (agent in agents) {
                val agentChats = chatsByAgent[agent.id].orEmpty()
                val agentSessions = sessionsByAgent[agent.id].orEmpty()

                var unreadCount = 0
                var pendingCount = 0
                var isRunning = false
                var bestTs = LeverDate.timestamp(agent.updatedAt ?: agent.createdAt)
                var bestRawTime: String? = agent.updatedAt ?: agent.createdAt
                var bestPreview = agent.description.orEmpty()
                val unreadMarks = mutableListOf<ReadMark>()
                val clearMarks = mutableListOf<ClearMark>()
                val clearReadMarks = mutableListOf<ReadMark>()
                val topicCues = mutableListOf<ActiveTopicCue>()
                var pinnedTopics = 0

                val latestChat = agentChats.maxByOrNull { LeverDate.timestamp(it.updatedAt ?: it.createdAt) }

                for (sess in agentSessions) {
                    val unreadSeq = sess.unreadSequence ?: 0L
                    val readSeq = effectiveReadSequence(device.id, sess.id, sess.readSequence, hubReadCursors, localReadCursors)
                    val clearSeq = effectiveClearedSequence(
                        device.id, sess.id, sess.clearedSequence, hubClearedCursors, localClearedCursors, localRestoreBase,
                    )
                    val pinnedAt = effectivePinnedAt(device.id, sess.id, sess.pinnedAt, localPinOverrides)
                    val isPinned = pinnedAt > 0L
                    val isCleared = clearSeq > 0L && clearSeq >= unreadSeq
                    val isUnread = unreadSeq > readSeq && !isCleared
                    val activeSt = sess.activeStatus
                    val sessPending = sess.pendingCount ?: 0
                    val sessRunning = isActiveRunStatus(activeSt)
                    val hasActivity = unreadSeq > 0L || !sess.messageAt.isNullOrBlank()
                    val canClear = !isCleared && !blocksClearingRunStatus(activeSt) && sessPending == 0 && !isPinned && hasActivity

                    if (isUnread) {
                        unreadCount++
                        unreadMarks.add(ReadMark(sess.id, unreadSeq))
                    }
                    if (sessPending > 0) pendingCount += sessPending
                    if (sessRunning) isRunning = true
                    if (canClear) {
                        clearMarks.add(ClearMark(sess.id, maxOf(unreadSeq, 1L)))
                        if (isUnread) clearReadMarks.add(ReadMark(sess.id, unreadSeq))
                    }

                    val (rawActivity, activityTs) = sess.latestSessionActivity
                    if (!isCleared && activityTs >= bestTs) {
                        bestTs = activityTs
                        bestRawTime = rawActivity
                        val previewCandidate = sess.preview?.takeIf { it.isNotBlank() } ?: sess.title.orEmpty()
                        if (previewCandidate.isNotBlank()) bestPreview = previewCandidate
                    }

                    if (sess.type == "topic") {
                        val draftKey = "${device.id}|topic|${sess.id}"
                        val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }
                        if (isPinned) pinnedTopics++
                        if (!isCleared || sessRunning || sessPending > 0 || isPinned || draft != null) {
                            val cueStatus = when {
                                sessPending > 0 || activeSt == "waiting_user" -> "approval"
                                sessRunning -> "running"
                                isUnread -> "unread"
                                else -> "idle"
                            }
                            topicCues.add(
                                ActiveTopicCue(
                                    id = sess.id,
                                    chatId = sess.chatId.orEmpty(),
                                    isPrivate = sess.isPrivate,
                                    title = sess.title?.takeIf { it.isNotBlank() } ?: L("未命名话题", "Untitled topic"),
                                    status = cueStatus,
                                    pendingCount = sessPending,
                                    isUnread = isUnread,
                                    unreadSequence = unreadSeq,
                                    canClear = canClear,
                                    replyCount = sess.replyCount ?: 0,
                                    preview = stripMarkdownPreview(sess.preview.orEmpty()),
                                    updatedText = LeverDate.compact(rawActivity),
                                    isPinned = isPinned,
                                    pinnedAt = pinnedAt,
                                    draftPreview = draft?.previewText,
                                    draftKey = if (draft != null) draftKey else null,
                                ),
                            )
                        }
                    }
                }

                val sortedTopics = topicCues.sortedWith { a, b ->
                    val sessA = agentSessions.firstOrNull { it.id == a.id }
                    val sessB = agentSessions.firstOrNull { it.id == b.id }
                    AgentFeedSorting.compareTopics(
                        lhsPinned = a.isPinned,
                        lhsPinnedAt = a.pinnedAt,
                        lhsCreated = sessA?.sessionCreatedTimestamp ?: 0.0,
                        lhsActivity = sessA?.latestSessionActivity?.second ?: 0.0,
                        lhsId = a.id,
                        rhsPinned = b.isPinned,
                        rhsPinnedAt = b.pinnedAt,
                        rhsCreated = sessB?.sessionCreatedTimestamp ?: 0.0,
                        rhsActivity = sessB?.latestSessionActivity?.second ?: 0.0,
                        rhsId = b.id,
                        preference = topicSortPreference,
                    )
                }

                val chatDraftKey = latestChat?.let { "${device.id}|chat|${it.id}" }
                val chatDraft = chatDraftKey?.let { composerDrafts[it] }?.takeIf { it.hasInput }
                val newChatKey = "${device.id}|draft|${agent.id}"
                val newChatDraft = composerDrafts[newChatKey]?.takeIf { it.hasInput }
                val activeDraft = chatDraft ?: newChatDraft
                val activeDraftKey = if (chatDraft != null) chatDraftKey else if (newChatDraft != null) newChatKey else null

                val cleanPrev = stripMarkdownPreview(bestPreview)
                rows.add(
                    AgentFeedRow(
                        id = "${device.id}:${agent.id}",
                        device = device,
                        agentId = agent.id,
                        name = agent.title?.takeIf { it.isNotBlank() } ?: agent.id,
                        avatar = agent.avatar,
                        avatarSpec = agent.avatarSpec,
                        model = agent.model,
                        provider = agent.provider,
                        models = agent.models.orEmpty(),
                        latestChat = latestChat,
                        chatCount = agentChats.size,
                        unreadSessionCount = unreadCount,
                        pendingApprovalCount = pendingCount,
                        isRunning = isRunning,
                        sortTimestamp = bestTs,
                        createdTimestamp = LeverDate.timestamp(agent.createdAt),
                        timeText = LeverDate.compact(bestRawTime),
                        preview = bestPreview,
                        cleanPreview = cleanPrev,
                        isPrivate = agent.isPrivate,
                        activeTopics = sortedTopics,
                        unreadSessionMarks = unreadMarks,
                        clearableMarks = clearMarks,
                        clearableReadMarks = clearReadMarks,
                        clearableCount = clearMarks.size,
                        pinnedTopicCount = pinnedTopics,
                        chatDraftPreview = activeDraft?.previewText,
                        chatDraftKey = activeDraftKey,
                        topicDraftPreview = sortedTopics.firstOrNull { it.hasDraft }?.draftPreview,
                        draftCount = (if (activeDraft != null) 1 else 0) + sortedTopics.count { it.hasDraft },
                    ),
                )
            }
        }

        return AgentFeedSorting.sortFeedRows(
            rows = rows,
            preference = sortPreference,
            prioritizePendingApprovals = prioritizePendingApprovals,
            pinnedIds = pinnedAgentKeys,
            manualOrder = manualOrder,
        )
    }

    fun buildTimelineSnapshot(
        deviceId: String,
        chatId: String?,
        agentId: String,
        records: List<ArchiveRecord>,
        queuedRuns: List<ArchiveRecord>,
        comparisons: List<ComparisonRecord>,
        pendingSends: List<PendingSend>,
        hubReadCursors: Map<String, Map<String, Long>>,
        localReadCursors: Map<String, Long>,
        hubClearedCursors: Map<String, Map<String, Long>>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
    ): TimelineSnapshot {
        val sessions = records.filter { it.kind == "session" }
        val mainSession = sessions.firstOrNull { it.type == "main" }
        val topicSessions = sessions.filter { it.type == "topic" }
        val nonQueuedRunIds = buildSet {
            for (rec in records) {
                if (rec.kind != "run") continue
                if (rec.superseded == true || rec.status != "queued") {
                    add(rec.id)
                }
                if (rec.superseded != true) {
                    rec.items.orEmpty().forEach { item ->
                        if (item.kind == "user" && item.id.isNotEmpty()) add(item.id)
                    }
                }
            }
        }
        val runs = records.filter {
            it.kind == "run" && it.superseded != true &&
                it.status != "queued" && it.status != "cancelled" && it.status != "steering" && it.status != "steered"
        }
        val activeQueuedRuns = queuedRuns.filter {
            it.status == "queued" && it.superseded != true && it.id !in nonQueuedRunIds
        }
        val requestsByRun = records.filter { it.kind == "request" }.groupBy { it.runId.orEmpty() }

        val mainSessionId = mainSession?.id
        val mainRuns = runs.filter { mainSessionId != null && it.sessionId == mainSessionId }
            .sortedWith(compareBy<ArchiveRecord> { it.sequence ?: Long.MAX_VALUE }.thenBy { LeverDate.timestamp(it.createdAt) })

        val mainQueued = activeQueuedRuns.filter { mainSessionId == null || it.sessionId == mainSessionId }

        val entries = mutableListOf<TimelineEntry>()
        for (run in mainRuns) {
            entries.add(TimelineEntry.MainRun(run, requestsByRun[run.id].orEmpty()))
        }

        val topicSummaries = mutableListOf<TopicSummary>()
        for (topic in topicSessions) {
            val tRuns = runs.filter { it.sessionId == topic.id }
                .sortedWith(compareBy<ArchiveRecord> { it.sequence ?: Long.MAX_VALUE }.thenBy { LeverDate.timestamp(it.createdAt) })
            val tReqMap = tRuns.associate { it.id to requestsByRun[it.id].orEmpty() }
            val pendingReq = tRuns.asReversed().firstNotNullOfOrNull { run ->
                tReqMap[run.id].orEmpty().firstOrNull { it.status == "pending" }
            }
            val activeRun = tRuns.lastOrNull { isActiveRunStatus(it.status) }
            val resumableRun = tRuns.lastOrNull { it.status == "paused" || it.status == "interrupted" }
            val lastRun = tRuns.lastOrNull()
            val unreadSeq = topic.unreadSequence ?: 0L
            val readSeq = effectiveReadSequence(deviceId, topic.id, topic.readSequence, hubReadCursors, localReadCursors)
            val clearSeq = effectiveClearedSequence(
                deviceId, topic.id, topic.clearedSequence, hubClearedCursors, localClearedCursors, localRestoreBase,
            )
            val pinnedAt = effectivePinnedAt(deviceId, topic.id, topic.pinnedAt, localPinOverrides)
            val isCleared = clearSeq > 0L && clearSeq >= unreadSeq
            val isUnread = unreadSeq > readSeq && !isCleared

            val status = when {
                pendingReq != null || activeRun?.status == "waiting_user" || topic.activeStatus == "waiting_user" -> "approval"
                activeRun != null || isActiveRunStatus(topic.activeStatus) -> "running"
                lastRun?.status == "failed" -> "failed"
                else -> "done"
            }

            val previewLines = buildList {
                tRuns.takeLast(2).forEach { r ->
                    val userText = stripMarkdownPreview(r.text.orEmpty())
                    if (userText.isNotEmpty()) add(TopicPreviewLine("${r.id}:u", true, userText))
                    val replyText = r.items.orEmpty()
                        .lastOrNull { it.kind == "text" && !it.text.isNullOrBlank() }
                        ?.text
                        ?.let(::stripMarkdownPreview)
                        .orEmpty()
                    if (replyText.isNotEmpty()) add(TopicPreviewLine("${r.id}:a", false, replyText))
                }
            }.takeLast(3)

            val lastReply = previewLines.lastOrNull()
            val draftKey = "$deviceId|topic|${topic.id}"
            val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }

            val summary = TopicSummary(
                id = topic.id,
                chatId = topic.chatId ?: chatId.orEmpty(),
                title = topic.title?.takeIf { it.isNotBlank() } ?: tRuns.firstOrNull()?.text?.take(40) ?: L("独立话题", "Topic"),
                rootPrompt = tRuns.firstOrNull()?.text.orEmpty(),
                latestReplyText = lastReply?.text ?: stripMarkdownPreview(topic.preview.orEmpty()),
                latestReplyIsUser = lastReply?.isUser ?: false,
                previewLines = previewLines,
                pendingRequest = pendingReq,
                status = status,
                model = lastRun?.model ?: topic.model,
                effort = lastRun?.effort ?: topic.effort,
                fast = lastRun?.fast ?: topic.fast ?: false,
                speed = lastRun?.resolvedSpeed?.ifEmpty { topic.resolvedSpeed } ?: topic.resolvedSpeed,
                provider = lastRun?.provider ?: topic.provider,
                permission = lastRun?.permission ?: topic.permission,
                replyCount = maxOf(topic.replyCount ?: 0, tRuns.size),
                unreadSequence = unreadSeq,
                isUnread = isUnread,
                isCleared = isCleared,
                canClear = !isCleared && !blocksClearingRunStatus(topic.activeStatus) && pendingReq == null && pinnedAt == 0L,
                isPinned = pinnedAt > 0L,
                pinnedAt = pinnedAt,
                anchorTimestamp = topic.sessionCreatedTimestamp,
                updatedTimestamp = topic.latestSessionActivity.second,
                runs = tRuns,
                requestsByRun = tReqMap,
                oldestRunSequence = tRuns.firstOrNull()?.sequence,
                queuedRuns = activeQueuedRuns.filter { it.sessionId == topic.id },
                queuePaused = topic.queuePaused == true,
                activeRun = activeRun,
                resumableRun = resumableRun,
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) draftKey else null,
                opening = topic.opening,
                handoffFrom = topic.handoffFrom,
                evidences = sortSessionEvidences(topic.evidences),
            )
            topicSummaries.add(summary)
            entries.add(TimelineEntry.TopicCard(summary))
        }

        for (comp in comparisons) {
            entries.add(TimelineEntry.ComparisonCard(comp))
        }

        // Inject optimistic pending sends for instant send animation, suppressing duplicates
        // when realtime updates deliver the real run/topic before the HTTP receipt returns.
        val relevantPending = pendingSends.filter { ps ->
            ps.deviceId == deviceId && ps.agentId == agentId &&
                (chatId == null || ps.effectiveChatId == null || ps.effectiveChatId == chatId)
        }
        val claimedRunIds = mutableSetOf<String>()
        val claimedSessionIds = mutableSetOf<String>()
        fun matchesPendingRun(run: ArchiveRecord, ps: PendingSend): Boolean {
            if (run.kind != "run" || run.superseded == true) return false
            if (run.id in ps.excludedRunIds || run.id in claimedRunIds) return false
            val ts = LeverDate.timestamp(run.createdAt)
            if (ts > 0.0 && ts < ps.createdAt - 120.0) return false
            val psText = ps.text.trim()
            val runText = run.text.orEmpty().trim()
            if (runText != psText) return false
            val psAttIds = ps.attachments.map { it.id }.toSet()
            val runAttIds = run.attachments.orEmpty().map { it.id }.toSet()
            if (psText.isEmpty()) return psAttIds.isNotEmpty() && runAttIds == psAttIds
            if (psAttIds.isEmpty()) return runAttIds.isEmpty()
            return runAttIds.isEmpty() || runAttIds == psAttIds
        }
        for (ps in relevantPending) {
            if (ps.confirmedRunId != null && (runs.any { it.id == ps.confirmedRunId } || activeQueuedRuns.any { it.id == ps.confirmedRunId })) {
                claimedRunIds.add(ps.confirmedRunId)
                continue
            }
            when (ps.mode) {
                SendTargetMode.Main -> {
                    val matched = (mainRuns + mainQueued).firstOrNull { matchesPendingRun(it, ps) }
                    if (matched != null) {
                        claimedRunIds.add(matched.id)
                        continue
                    }
                    val synthetic = ArchiveRecord(
                        kind = "run",
                        id = ps.localId,
                        agentId = ps.agentId,
                        chatId = ps.effectiveChatId,
                        sessionId = mainSessionId,
                        status = "sending",
                        text = ps.text,
                        attachments = ps.attachments,
                        createdAt = ps.createdAtISO,
                        provider = ps.selection?.provider,
                        model = ps.selection?.model,
                    )
                    entries.add(TimelineEntry.MainRun(synthetic))
                }
                SendTargetMode.NewTopic -> {
                    if (ps.confirmedSessionId != null && topicSessions.any { it.id == ps.confirmedSessionId }) {
                        claimedSessionIds.add(ps.confirmedSessionId)
                        continue
                    }
                    val matchedTopic = topicSummaries.firstOrNull { summary ->
                        summary.id !in ps.excludedSessionIds &&
                            summary.id !in claimedSessionIds &&
                            (summary.runs + summary.queuedRuns).any { matchesPendingRun(it, ps) }
                    }
                    if (matchedTopic != null) {
                        claimedSessionIds.add(matchedTopic.id)
                        continue
                    }
                    entries.add(
                        TimelineEntry.TopicCard(
                            TopicSummary(
                                id = ps.localId,
                                chatId = ps.effectiveChatId.orEmpty(),
                                title = ps.promptSummary.take(40),
                                rootPrompt = ps.text,
                                latestReplyText = L("发送中…", "Sending…"),
                                latestReplyIsUser = true,
                                status = "sending",
                                anchorTimestamp = ps.createdAt,
                                updatedTimestamp = ps.createdAt,
                            ),
                        ),
                    )
                }
                is SendTargetMode.TopicReply -> Unit
            }
        }

        entries.sortWith(compareBy<TimelineEntry> { it.sortDate }.thenBy { it.sortSequence ?: Long.MAX_VALUE })

        val mainActive = mainRuns.lastOrNull { isActiveRunStatus(it.status) }
        val mainResumable = mainRuns.lastOrNull { it.status == "paused" || it.status == "interrupted" }
        val latestMain = mainRuns.lastOrNull()

        return TimelineSnapshot(
            entries = entries,
            topics = topicSummaries,
            mainSession = mainSession,
            mainHasQueuedRuns = mainQueued.isNotEmpty(),
            mainQueuedRuns = mainQueued,
            mainActiveRun = mainActive,
            mainResumableRun = mainResumable,
            comparisons = comparisons,
            mainProvider = latestMain?.provider ?: mainSession?.provider,
            mainModel = latestMain?.model ?: mainSession?.model,
            mainEffort = latestMain?.effort ?: mainSession?.effort,
            mainFast = latestMain?.fast ?: mainSession?.fast ?: false,
            mainSpeed = latestMain?.resolvedSpeed?.ifEmpty { mainSession?.resolvedSpeed.orEmpty() } ?: mainSession?.resolvedSpeed.orEmpty(),
            mainPermission = latestMain?.permission ?: mainSession?.permission,
            oldestMainSequence = mainRuns.firstOrNull()?.sequence,
        )
    }

    fun buildAgentDrawerData(
        deviceId: String,
        agentId: String,
        indexRecords: List<ArchiveRecord>,
        hubReadCursors: Map<String, Map<String, Long>>,
        localReadCursors: Map<String, Long>,
        hubClearedCursors: Map<String, Map<String, Long>>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        topicSortPreference: TopicSortPreference,
    ): AgentDrawerData {
        val chats = indexRecords.filter { it.kind == "chat" && it.agentId == agentId }
        val chatTitleMap = chats.associate { it.id to (it.title?.takeIf { t -> t.isNotBlank() } ?: L("主对话", "Main chat")) }
        val sessions = indexRecords.filter { it.kind == "session" && it.agentId == agentId && it.backgroundOnly != true }

        val activeTopics = mutableListOf<AgentDrawerTopicItem>()
        val clearedTopics = mutableListOf<AgentDrawerTopicItem>()
        val clearableMarks = mutableListOf<ClearMark>()
        val clearableReadMarks = mutableListOf<ReadMark>()

        for (sess in sessions.filter { it.type == "topic" }) {
            val unreadSeq = sess.unreadSequence ?: 0L
            val readSeq = effectiveReadSequence(deviceId, sess.id, sess.readSequence, hubReadCursors, localReadCursors)
            val clearSeq = effectiveClearedSequence(
                deviceId, sess.id, sess.clearedSequence, hubClearedCursors, localClearedCursors, localRestoreBase,
            )
            val pinnedAt = effectivePinnedAt(deviceId, sess.id, sess.pinnedAt, localPinOverrides)
            val isCleared = clearSeq > 0L && clearSeq >= unreadSeq
            val isUnread = unreadSeq > readSeq && !isCleared
            val pending = sess.pendingCount ?: 0
            val running = isActiveRunStatus(sess.activeStatus)
            val hasActivity = unreadSeq > 0L || !sess.messageAt.isNullOrBlank()
            val canClear = !isCleared && !blocksClearingRunStatus(sess.activeStatus) && pending == 0 && pinnedAt == 0L && hasActivity
            val (rawTime, ts) = sess.latestSessionActivity
            val draftKey = "$deviceId|topic|${sess.id}"
            val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }

            val status = when {
                pending > 0 || sess.activeStatus == "waiting_user" -> "approval"
                running -> "running"
                isUnread -> "unread"
                else -> "idle"
            }
            val item = AgentDrawerTopicItem(
                id = sess.id,
                chatId = sess.chatId.orEmpty(),
                chatTitle = chatTitleMap[sess.chatId.orEmpty()] ?: L("主对话", "Main chat"),
                isPrivate = sess.isPrivate,
                title = sess.title?.takeIf { it.isNotBlank() } ?: L("未命名话题", "Untitled topic"),
                preview = stripMarkdownPreview(sess.preview.orEmpty()),
                status = status,
                isUnread = isUnread,
                isCleared = isCleared,
                canClear = canClear,
                unreadSequence = unreadSeq,
                replyCount = sess.replyCount ?: 0,
                createdTimestamp = sess.sessionCreatedTimestamp,
                sortTimestamp = ts,
                timeText = LeverDate.compact(rawTime),
                isPinned = pinnedAt > 0L,
                pinnedAt = pinnedAt,
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) draftKey else null,
            )
            if (isCleared && !running && pending == 0 && pinnedAt == 0L && draft == null) {
                clearedTopics.add(item)
            } else {
                activeTopics.add(item)
                if (canClear) {
                    clearableMarks.add(ClearMark(sess.id, maxOf(unreadSeq, 1L)))
                    if (isUnread) clearableReadMarks.add(ReadMark(sess.id, unreadSeq))
                }
            }
        }

        val topicComparator = Comparator<AgentDrawerTopicItem> { a, b ->
            AgentFeedSorting.compareTopics(
                a.isPinned, a.pinnedAt, a.createdTimestamp, a.sortTimestamp, a.id,
                b.isPinned, b.pinnedAt, b.createdTimestamp, b.sortTimestamp, b.id,
                topicSortPreference,
            )
        }
        activeTopics.sortWith(topicComparator)
        clearedTopics.sortByDescending { it.sortTimestamp }

        val activeChats = mutableListOf<AgentDrawerChatItem>()
        val historyChats = mutableListOf<AgentDrawerChatItem>()
        for (chat in chats) {
            val chatSessions = sessions.filter { it.chatId == chat.id }
            val main = chatSessions.firstOrNull { it.type == "main" }
            val topics = chatSessions.filter { it.type == "topic" }
            val mainUnreadSeq = main?.unreadSequence ?: 0L
            val mainReadSeq = main?.let { effectiveReadSequence(deviceId, it.id, it.readSequence, hubReadCursors, localReadCursors) } ?: 0L
            val mainClearSeq = main?.let {
                effectiveClearedSequence(deviceId, it.id, it.clearedSequence, hubClearedCursors, localClearedCursors, localRestoreBase)
            } ?: 0L
            val mainCleared = mainClearSeq > 0L && mainClearSeq >= mainUnreadSeq
            val mainUnread = mainUnreadSeq > mainReadSeq && !mainCleared
            val mainRunning = isActiveRunStatus(main?.activeStatus)
            val mainPending = main?.pendingCount ?: 0
            val activeTopicsInChat = activeTopics.count { it.chatId == chat.id }
            val draftKey = "$deviceId|chat|${chat.id}"
            val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }

            val sortTs = maxOf(
                LeverDate.timestamp(chat.updatedAt ?: chat.createdAt),
                main?.latestSessionActivity?.second ?: 0.0,
            )
            val item = AgentDrawerChatItem(
                id = chat.id,
                isPrivate = chat.isPrivate,
                title = chat.title?.takeIf { it.isNotBlank() } ?: L("主对话", "Main chat"),
                preview = stripMarkdownPreview(main?.preview.orEmpty()),
                topicCount = topics.size,
                activeTopicCount = activeTopicsInChat,
                hasMainUnread = mainUnread,
                mainIsRunning = mainRunning,
                mainPendingCount = mainPending,
                isHistory = mainCleared && activeTopicsInChat == 0 && !mainRunning && mainPending == 0 && draft == null,
                sortTimestamp = sortTs,
                timeText = LeverDate.compact(main?.latestSessionActivity?.first ?: chat.updatedAt ?: chat.createdAt),
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) draftKey else null,
            )
            if (item.isHistory) historyChats.add(item) else activeChats.add(item)
        }
        activeChats.sortByDescending { it.sortTimestamp }
        historyChats.sortByDescending { it.sortTimestamp }

        return AgentDrawerData(
            activeTopics = activeTopics,
            activeChats = activeChats,
            clearedTopics = clearedTopics,
            historyChats = historyChats,
            clearableMarks = clearableMarks,
            clearableReadMarks = clearableReadMarks,
            hasActiveSessions = activeTopics.isNotEmpty() || activeChats.isNotEmpty(),
        )
    }

    fun resolveNewTopicDestination(
        deviceId: String,
        agentId: String,
        currentChatId: String,
        currentIsPrivate: Boolean,
        records: List<ArchiveRecord>,
        composerDrafts: Map<String, ComposerDraft>,
    ): Pair<String?, Boolean> {
        val currentChat = records.firstOrNull { it.kind == "chat" && it.id == currentChatId }
        if (currentChat == null || currentChat.isNormalUserChat) {
            return currentChatId to currentIsPrivate
        }
        val sessionsByChat = records.filter { it.kind == "session" }.groupBy { it.chatId.orEmpty() }
        val userChats = records
            .filter { it.kind == "chat" && it.agentId == agentId && it.isNormalUserChat }
            .sortedWith(
                compareByDescending<ArchiveRecord> { chat ->
                    val sessTime = sessionsByChat[chat.id].orEmpty().maxOfOrNull { it.latestSessionActivity.second } ?: 0.0
                    val draftTime = composerDrafts["$deviceId|chat|${chat.id}"]?.takeIf { it.hasInput }?.updatedAt ?: 0.0
                    maxOf(sessTime, draftTime, LeverDate.timestamp(chat.updatedAt), LeverDate.timestamp(chat.createdAt))
                }.thenBy { it.id },
            )
        val preferred = userChats.firstOrNull { !sessionsByChat[it.id].isNullOrEmpty() } ?: userChats.firstOrNull()
        return if (preferred != null) preferred.id to preferred.isPrivate else null to false
    }
}
