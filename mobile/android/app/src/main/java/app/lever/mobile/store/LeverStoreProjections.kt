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
        localReadCursors: Map<String, Long>,
    ): Long {
        val local = localReadCursors["$deviceId:$sessionId"] ?: 0L
        return maxOf(recordRead ?: 0L, local)
    }

    fun effectiveClearedSequence(
        deviceId: String,
        sessionId: String,
        recordCleared: Long?,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
    ): Long {
        val key = "$deviceId:$sessionId"
        val server = recordCleared ?: 0L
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

    fun reconcileActiveSessionStatuses(
        records: List<ArchiveRecord>,
        activeBySession: Map<String, Pair<String, Int>>,
    ): List<ArchiveRecord> {
        var changed = false
        val out = records.map { rec ->
            if (rec.kind != "session") return@map rec
            val active = activeBySession[rec.id]
            val alreadyCleared = (rec.clearedSequence ?: 0L) > 0L && (rec.clearedSequence ?: 0L) >= (rec.unreadSequence ?: 0L)
            val nextStatus: String? = if (active != null && active.first.isNotEmpty() && !(alreadyCleared && active.first == "paused")) {
                active.first
            } else {
                null
            }
            val nextPending: Int? = if (active != null && active.second > 0) active.second else null
            if (rec.activeStatus != nextStatus || rec.pendingCount != nextPending) {
                changed = true
                rec.copy(activeStatus = nextStatus, pendingCount = nextPending)
            } else {
                rec
            }
        }
        return if (changed) out else records
    }

    fun resolvedSubRowStatus(activeStatus: String?, pending: Int, isUnread: Boolean): String = when {
        pending > 0 || activeStatus == "waiting_user" -> "approval"
        activeStatus == "unknown" -> "unknown"
        isExecutingRunStatus(activeStatus) -> "running"
        activeStatus == "queued" -> "queued"
        isUnread -> "unread"
        else -> "idle"
    }

    fun findCanonicalMainChat(
        chats: List<ArchiveRecord>,
        sessions: List<ArchiveRecord>,
    ): ArchiveRecord? {
        val sortedChats = chats.sortedByDescending { LeverDate.timestamp(it.updatedAt ?: it.createdAt) }
        val userChats = sortedChats.filter { it.isNormalUserChat }
        return userChats.firstOrNull { chat ->
            sessions.any { it.chatId == chat.id && it.type == "main" && it.backgroundOnly != true }
        } ?: userChats.firstOrNull()
    }

    private fun sourceBadgeForChat(chat: ArchiveRecord?): String? {
        if (chat == null) return null
        if (!chat.channel.isNullOrBlank()) return chat.channel
        if (!chat.taskId.isNullOrBlank()) return L("任务", "Task")
        return when (chat.source?.trim()) {
            "delegation" -> L("委派", "Delegation")
            "automation" -> L("自动化", "Automation")
            "scheduled", "schedule" -> L("定时", "Scheduled")
            else -> null
        }
    }

    private fun isSessionForeground(
        sess: ArchiveRecord,
        isPinned: Boolean,
        hasDraft: Boolean,
        pending: Int,
        status: String?,
        isWatched: Boolean = false,
    ): Boolean {
        if (isWatched) return true
        if (sess.backgroundOnly != true) return true
        return isPinned ||
            hasDraft ||
            pending > 0 ||
            status == "waiting_user" ||
            status == "unknown"
    }

    fun buildFeedRows(
        devices: List<DeviceInfo>,
        indexByDevice: Map<String, List<ArchiveRecord>>,
        localReadCursors: Map<String, Long>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        sortPreference: AgentSortPreference,
        topicSortPreference: TopicSortPreference,
        prioritizePendingApprovals: Boolean,
        pinnedAgentKeys: Set<String>,
        manualOrder: List<String>,
        watchedSessionsByDevice: Map<String, Set<String>> = emptyMap(),
    ): List<AgentFeedRow> {
        val hostDevices = devices.filter { (it.role == "workstation" || it.role == "executor") && !it.revoked }
        val rows = mutableListOf<AgentFeedRow>()

        for (device in hostDevices) {
            val records = indexByDevice[device.id].orEmpty()
            val watchedIds = watchedSessionsByDevice[device.id].orEmpty()
            val agents = records.filter { it.kind == "agent" && it.archived != true }
            val chatsByAgent = records.filter { it.kind == "chat" }.groupBy { it.agentId.orEmpty() }
            val sessionsByAgent = records.filter { it.kind == "session" }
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

                val sortedAgentChats = agentChats.sortedByDescending { LeverDate.timestamp(it.updatedAt ?: it.createdAt) }
                val canonicalMainChat = findCanonicalMainChat(agentChats, agentSessions)
                val latestChat = canonicalMainChat ?: sortedAgentChats.firstOrNull()

                for (sess in agentSessions) {
                    val unreadSeq = sess.unreadSequence ?: 0L
                    val readSeq = effectiveReadSequence(device.id, sess.id, sess.readSequence, localReadCursors)
                    val clearSeq = effectiveClearedSequence(
                        device.id, sess.id, sess.clearedSequence, localClearedCursors, localRestoreBase,
                    )
                    val pinnedAt = effectivePinnedAt(device.id, sess.id, sess.pinnedAt, localPinOverrides)
                    val isPinned = pinnedAt > 0L
                    val isWatched = sess.id in watchedIds
                    val isMain = sess.type == "main"
                    val isCanonicalMain = isMain && canonicalMainChat != null && sess.chatId == canonicalMainChat.id
                    val draftKey = "${device.id}|topic|${sess.id}"
                    val legacyMainDraftKey = if (isMain && !sess.chatId.isNullOrEmpty()) "${device.id}|chat|${sess.chatId}" else null
                    val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }
                        ?: legacyMainDraftKey?.let { composerDrafts[it]?.takeIf { d -> d.hasInput } }
                    val activeDraftKey = if (composerDrafts[draftKey]?.hasInput == true) draftKey else legacyMainDraftKey
                    val activeSt = sess.activeStatus
                    val sessPending = sess.pendingCount ?: 0
                    if (!isSessionForeground(sess, isPinned, draft != null, sessPending, activeSt, isWatched)) {
                        continue
                    }
                    val isCleared = !isCanonicalMain && !isWatched && clearSeq > 0L && clearSeq >= unreadSeq
                    val manualUnreadSeq = sess.manualUnreadSequence ?: 0L
                    val isManualUnread = manualUnreadSeq > 0L && manualUnreadSeq >= unreadSeq
                    val isUnread = (unreadSeq > readSeq || isManualUnread) && !isCleared
                    val sessExecuting = isExecutingRunStatus(activeSt)
                    val sessBlocking = blocksClearingRunStatus(activeSt)
                    val hasActivity = unreadSeq > 0L || !sess.messageAt.isNullOrBlank()
                    val canClear = !isCanonicalMain && !isCleared && !isWatched && !sessBlocking && sessPending == 0 && !isPinned && hasActivity

                    if (isUnread) {
                        unreadCount++
                        unreadMarks.add(ReadMark(sess.id, maxOf(unreadSeq, 1L)))
                    }
                    if (sessPending > 0) pendingCount += sessPending
                    else if (activeSt == "waiting_user") pendingCount += 1
                    if (sessExecuting) isRunning = true
                    if (canClear) {
                        clearMarks.add(ClearMark(sess.id, maxOf(unreadSeq, 1L)))
                        if (isUnread) clearReadMarks.add(ReadMark(sess.id, maxOf(unreadSeq, 1L)))
                    }

                    val (rawActivity, activityTs) = sess.latestSessionActivity
                    if (!isCleared && activityTs >= bestTs) {
                        bestTs = activityTs
                        bestRawTime = rawActivity
                        val previewCandidate = sess.preview?.takeIf { it.isNotBlank() } ?: sess.title.orEmpty()
                        if (previewCandidate.isNotBlank()) bestPreview = previewCandidate
                    }

                    if (!isCanonicalMain && (sess.type == "topic" || sess.type == "main")) {
                        if (isPinned) pinnedTopics++
                        if (!isCleared || isWatched || sessBlocking || sessPending > 0 || isPinned || draft != null) {
                            val cueStatus = resolvedSubRowStatus(activeSt, sessPending, isUnread)
                            val parentChatTitle = if (isMain) {
                                agentChats.firstOrNull { it.id == sess.chatId }?.title?.takeIf { it.isNotBlank() }
                            } else {
                                null
                            }
                            topicCues.add(
                                ActiveTopicCue(
                                    id = sess.id,
                                    chatId = sess.chatId.orEmpty(),
                                    isPrivate = sess.isPrivate,
                                    title = sess.title?.takeIf { it.isNotBlank() }
                                        ?: parentChatTitle
                                        ?: if (isMain) L("对话", "Chat") else L("未命名话题", "Untitled topic"),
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
                                    draftKey = if (draft != null) activeDraftKey else null,
                                ),
                            )
                        }
                    }
                }

                val agentSessionById = agentSessions.associateBy { it.id }
                val sortedTopics = topicCues.sortedWith { a, b ->
                    val sessA = agentSessionById[a.id]
                    val sessB = agentSessionById[b.id]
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
        localReadCursors: Map<String, Long>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        watchedSessions: Set<String> = emptySet(),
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

        val mainQueued = activeQueuedRuns.filter { mainSessionId == null || it.sessionId == mainSessionId }.toMutableList()

        val entries = mutableListOf<TimelineEntry>()

        val chatTitleById = records
            .filter { it.kind == "chat" }
            .associate { it.id to it.title.orEmpty() }

        fun buildSessionSummary(sess: ArchiveRecord, isMain: Boolean): TopicSummary {
            val tRuns = runs.filter { it.sessionId == sess.id }
                .sortedWith(compareBy<ArchiveRecord> { it.sequence ?: Long.MAX_VALUE }.thenBy { LeverDate.timestamp(it.createdAt) })
            val tReqMap = tRuns.associate { it.id to requestsByRun[it.id].orEmpty() }
            val pendingReq = tRuns.asReversed().firstNotNullOfOrNull { run ->
                tReqMap[run.id].orEmpty().firstOrNull { it.status == "pending" }
            }
            val activeRun = tRuns.lastOrNull { isActiveRunStatus(it.status) }
            val resumableRun = tRuns.lastOrNull { it.status == "paused" || it.status == "interrupted" }
            val lastRun = tRuns.lastOrNull()
            val unreadSeq = sess.unreadSequence ?: 0L
            val readSeq = effectiveReadSequence(deviceId, sess.id, sess.readSequence, localReadCursors)
            val clearSeq = effectiveClearedSequence(
                deviceId, sess.id, sess.clearedSequence, localClearedCursors, localRestoreBase,
            )
            val pinnedAt = effectivePinnedAt(deviceId, sess.id, sess.pinnedAt, localPinOverrides)
            val topicDraftKey = "$deviceId|topic|${sess.id}"
            val legacyMainDraftKey = if (isMain) "$deviceId|chat|${sess.chatId ?: chatId.orEmpty()}" else null
            val draft = composerDrafts[topicDraftKey]?.takeIf { it.hasInput }
                ?: legacyMainDraftKey?.let { composerDrafts[it]?.takeIf { d -> d.hasInput } }
            val activeDraftKey = if (composerDrafts[topicDraftKey]?.hasInput == true) topicDraftKey else legacyMainDraftKey
            val effectivePending = maxOf(sess.pendingCount ?: 0, if (pendingReq != null) 1 else 0)
            val effectiveStatus = activeRun?.status ?: sess.activeStatus
            val isWatched = sess.id in watchedSessions
            val isForeground = isSessionForeground(
                sess = sess,
                isPinned = pinnedAt > 0L,
                hasDraft = draft != null,
                pending = effectivePending,
                status = effectiveStatus,
                isWatched = isWatched,
            )
            val isQuiet = !isForeground
            val isCleared = isForeground && !isWatched && clearSeq > 0L && clearSeq >= unreadSeq && pinnedAt == 0L
            val manualUnreadSeq = sess.manualUnreadSequence ?: 0L
            val isManualUnread = manualUnreadSeq > 0L && manualUnreadSeq >= unreadSeq
            val isUnread = isForeground && (unreadSeq > readSeq || isManualUnread) && !isCleared

            val status = when {
                pendingReq != null || activeRun?.status == "waiting_user" || sess.activeStatus == "waiting_user" || (sess.pendingCount ?: 0) > 0 -> "approval"
                activeRun?.status == "unknown" || sess.activeStatus == "unknown" -> "unknown"
                isExecutingRunStatus(activeRun?.status) || isExecutingRunStatus(sess.activeStatus) -> "running"
                sess.activeStatus == "queued" -> "queued"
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
            val resolvedChatId = sess.chatId ?: chatId.orEmpty()
            val parentChatTitle = if (isMain) chatTitleById[resolvedChatId]?.takeIf { it.isNotBlank() } else null

            return TopicSummary(
                id = sess.id,
                chatId = resolvedChatId,
                title = sess.title?.takeIf { it.isNotBlank() }
                    ?: parentChatTitle
                    ?: tRuns.firstOrNull()?.text?.take(40)
                    ?: if (isMain) L("对话", "Chat") else L("独立话题", "Topic"),
                rootPrompt = tRuns.firstOrNull()?.text.orEmpty(),
                latestReplyText = lastReply?.text ?: stripMarkdownPreview(sess.preview.orEmpty()),
                latestReplyIsUser = lastReply?.isUser ?: false,
                previewLines = previewLines,
                pendingRequest = pendingReq,
                status = status,
                model = lastRun?.model ?: sess.model,
                effort = lastRun?.effort ?: sess.effort,
                fast = lastRun?.fast ?: sess.fast ?: false,
                speed = lastRun?.resolvedSpeed?.ifEmpty { sess.resolvedSpeed } ?: sess.resolvedSpeed,
                provider = lastRun?.provider ?: sess.provider,
                permission = lastRun?.permission ?: sess.permission,
                replyCount = maxOf(sess.replyCount ?: 0, tRuns.size),
                unreadSequence = unreadSeq,
                isUnread = isUnread,
                isCleared = isCleared,
                canClear = isForeground && !isCleared && !isWatched && !blocksClearingRunStatus(sess.activeStatus) && pendingReq == null && pinnedAt == 0L && draft == null,
                isPinned = pinnedAt > 0L,
                pinnedAt = pinnedAt,
                anchorTimestamp = tRuns.firstOrNull()?.createdAt?.let(LeverDate::timestamp)?.takeIf { it > 0.0 }
                    ?: sess.sessionCreatedTimestamp,
                updatedTimestamp = sess.latestSessionActivity.second,
                runs = tRuns,
                requestsByRun = tReqMap,
                oldestRunSequence = tRuns.firstOrNull()?.sequence,
                queuedRuns = activeQueuedRuns.filter { it.sessionId == sess.id },
                queuePaused = sess.queuePaused == true,
                activeRun = activeRun,
                resumableRun = resumableRun,
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) activeDraftKey else null,
                opening = sess.opening,
                handoffFrom = sess.handoffFrom,
                evidences = sortSessionEvidences(sess.evidences),
                isMainSession = isMain,
                isQuiet = isQuiet,
            )
        }

        val topicSummaries = mutableListOf<TopicSummary>()
        for (topic in topicSessions) {
            val summary = buildSessionSummary(topic, isMain = false)
            topicSummaries.add(summary)
        }
        // Only fold a topic into a loaded parent that actually created it.
        val topicsById = topicSummaries.associateBy { it.id }
        val embedded = mutableSetOf<String>()
        for (run in mainRuns) {
            val children = run.createdTopics.orEmpty().mapNotNull { ref ->
                val child = topicsById[ref.sessionId] ?: return@mapNotNull null
                if (child.chatId != run.chatId || child.opening?.autoCreated != true ||
                    child.opening.originRunId != run.id || child.runs.firstOrNull()?.localDelegation != true ||
                    !embedded.add(child.id)
                ) return@mapNotNull null
                child
            }
            entries.add(TimelineEntry.MainRun(run, requestsByRun[run.id].orEmpty(), children))
        }
        topicSummaries.filterNot { it.id in embedded }.forEach { entries.add(TimelineEntry.TopicCard(it)) }
        val mainSessionSummary = mainSession?.let { main ->
            val summary = buildSessionSummary(main, isMain = true)
            val hasContent = summary.runs.isNotEmpty() ||
                summary.queuedRuns.isNotEmpty() ||
                summary.replyCount > 0 ||
                !main.preview.isNullOrBlank() ||
                summary.draftKey != null ||
                summary.isPinned ||
                (main.unreadSequence ?: 0L) > 0L
            if (hasContent) summary else null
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
        fun matchesSteeredUserItem(run: ArchiveRecord, ps: PendingSend): Boolean {
            if (run.kind != "run" || run.superseded == true) return false
            val psText = ps.text.trim()
            val psAttIds = ps.attachments.map { it.id }.toSet()
            return run.items.orEmpty().any { item ->
                if (item.kind != "user") return@any false
                if (item.id.isNotEmpty() && item.id in ps.excludedRunIds) return@any false
                if (ps.confirmedRunId != null && item.id == ps.confirmedRunId) return@any true
                val itemText = item.displayText.trim()
                if (itemText != psText) return@any false
                val itemAttIds = item.displayAttachments.map { it.id }.toSet()
                if (psText.isEmpty()) psAttIds.isNotEmpty() && itemAttIds == psAttIds
                else if (psAttIds.isEmpty()) itemAttIds.isEmpty()
                else itemAttIds.isEmpty() || itemAttIds == psAttIds
            }
        }
        fun matchesConfirmedRun(candidateRuns: List<ArchiveRecord>, candidateQueued: List<ArchiveRecord>, ps: PendingSend): Boolean {
            val confirmed = ps.confirmedRunId ?: return false
            if (candidateRuns.any { it.id == confirmed } || candidateQueued.any { it.id == confirmed }) {
                claimedRunIds.add(confirmed)
                return true
            }
            if (candidateRuns.any { r -> r.items.orEmpty().any { it.kind == "user" && it.id == confirmed } }) {
                claimedRunIds.add(confirmed)
                return true
            }
            return false
        }
        for (ps in relevantPending) {
            if (matchesConfirmedRun(runs, activeQueuedRuns, ps)) {
                continue
            }
            when (ps.mode) {
                SendTargetMode.Main -> {
                    if (ps.delivery == "steer" && mainRuns.any { matchesSteeredUserItem(it, ps) }) {
                        continue
                    }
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
                        status = if (ps.delivery == "queue") "queued" else "sending",
                        text = ps.text,
                        attachments = ps.attachments,
                        createdAt = ps.createdAtISO,
                        provider = ps.selection?.provider,
                        model = ps.selection?.model,
                    )
                    if (ps.delivery == "queue") {
                        mainQueued.add(synthetic)
                    } else {
                        entries.add(TimelineEntry.MainRun(synthetic))
                    }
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
                is SendTargetMode.TopicReply -> {
                    val targetTopicId = ps.mode.topicId
                    val topicIdx = topicSummaries.indexOfFirst { it.id == targetTopicId }
                    if (topicIdx < 0) continue
                    val target = topicSummaries[topicIdx]
                    if (matchesConfirmedRun(target.runs, target.queuedRuns, ps)) continue
                    if (ps.delivery == "steer" && target.runs.any { matchesSteeredUserItem(it, ps) }) continue
                    val matched = (target.runs + target.queuedRuns).firstOrNull { matchesPendingRun(it, ps) }
                    if (matched != null) {
                        claimedRunIds.add(matched.id)
                        continue
                    }
                    val synthetic = ArchiveRecord(
                        kind = "run",
                        id = ps.localId,
                        agentId = ps.agentId,
                        chatId = ps.effectiveChatId ?: target.chatId,
                        sessionId = targetTopicId,
                        status = if (ps.delivery == "queue") "queued" else "sending",
                        text = ps.text,
                        attachments = ps.attachments,
                        createdAt = ps.createdAtISO,
                        provider = ps.selection?.provider,
                        model = ps.selection?.model,
                    )
                    val updatedTopic = if (ps.delivery == "queue") {
                        target.copy(queuedRuns = target.queuedRuns + synthetic)
                    } else {
                        target.copy(
                            runs = target.runs + synthetic,
                            latestReplyText = ps.promptSummary,
                            latestReplyIsUser = true,
                            replyCount = maxOf(target.replyCount, target.runs.size + 1),
                        )
                    }
                    topicSummaries[topicIdx] = updatedTopic
                    val entryIdx = entries.indexOfFirst { it is TimelineEntry.TopicCard && it.topic.id == targetTopicId }
                    if (entryIdx >= 0) {
                        entries[entryIdx] = TimelineEntry.TopicCard(updatedTopic)
                    }
                }
            }
        }

        entries.sortWith(compareBy<TimelineEntry> { it.sortDate }.thenBy { it.sortSequence ?: Long.MAX_VALUE })

        // Interleave active (non-undone) main session context-reset dividers matching Desktop Chat.tsx
        val activeResets = mainSession?.contextResets.orEmpty()
            .filter { !it.isUndone && it.id.isNotBlank() }
            .sortedWith(
                compareBy<ContextReset> { it.afterSequence }
                    .thenBy { it.epoch }
                    .thenBy { LeverDate.timestamp(it.createdAt) },
            )
        val finalEntries: List<TimelineEntry> = if (activeResets.isEmpty()) {
            entries
        } else {
            val out = mutableListOf<TimelineEntry>()
            var resetIdx = 0
            var lastSeenMainSeq = 0L

            for (entry in entries) {
                when (entry) {
                    is TimelineEntry.MainRun -> {
                        val seq = entry.run.sequence
                        if (seq != null) {
                            while (resetIdx < activeResets.size && activeResets[resetIdx].afterSequence < seq) {
                                out.add(TimelineEntry.ContextResetDivider(activeResets[resetIdx], isTrailing = false))
                                resetIdx++
                            }
                            out.add(entry)
                            if (seq > lastSeenMainSeq) lastSeenMainSeq = seq
                            while (resetIdx < activeResets.size && activeResets[resetIdx].afterSequence == seq) {
                                out.add(TimelineEntry.ContextResetDivider(activeResets[resetIdx], isTrailing = false))
                                resetIdx++
                            }
                        } else {
                            // Optimistic sending run always comes after any prior context reset
                            while (resetIdx < activeResets.size) {
                                out.add(TimelineEntry.ContextResetDivider(activeResets[resetIdx], isTrailing = false))
                                resetIdx++
                            }
                            out.add(entry)
                        }
                    }
                    else -> {
                        val entrySeq = entry.sortSequence
                        val entryTs = entry.sortDate
                        while (resetIdx < activeResets.size) {
                            val r = activeResets[resetIdx]
                            val rTs = LeverDate.timestamp(r.createdAt)
                            val beforeBySeq = entrySeq != null && r.afterSequence < entrySeq
                            val beforeByTime = entryTs > 0.0 && rTs > 0.0 && rTs <= entryTs && r.afterSequence <= lastSeenMainSeq
                            if (beforeBySeq || beforeByTime) {
                                out.add(TimelineEntry.ContextResetDivider(r, isTrailing = false))
                                resetIdx++
                            } else {
                                break
                            }
                        }
                        out.add(entry)
                    }
                }
            }
            while (resetIdx < activeResets.size) {
                out.add(TimelineEntry.ContextResetDivider(activeResets[resetIdx], isTrailing = false))
                resetIdx++
            }
            // Mark the last divider as trailing only if no main run appears after it in the timeline
            val lastDividerIdx = out.indexOfLast { it is TimelineEntry.ContextResetDivider }
            if (lastDividerIdx >= 0) {
                val hasLaterMainRun = out.subList(lastDividerIdx + 1, out.size).any { it is TimelineEntry.MainRun }
                if (!hasLaterMainRun) {
                    val lastDiv = out[lastDividerIdx] as TimelineEntry.ContextResetDivider
                    out[lastDividerIdx] = lastDiv.copy(isTrailing = true)
                }
            }
            out
        }

        val mainActive = mainRuns.lastOrNull { isActiveRunStatus(it.status) }
        val mainResumable = mainRuns.lastOrNull { it.status == "paused" || it.status == "interrupted" }
        val latestMain = mainRuns.lastOrNull()

        return TimelineSnapshot(
            entries = finalEntries,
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
            mainSessionSummary = mainSessionSummary,
        )
    }

    /**
     * Cross-chat unified sessions snapshot for an Agent (`ChatViewScope.ALL_SESSIONS`):
     * renders both `main` and `topic` sessions as uniform cards alongside comparisons
     * and optimistic pending sends in chronological ascending order (newest at bottom).
     */
    fun buildAgentSessionsSnapshot(
        deviceId: String,
        agentId: String,
        indexRecords: List<ArchiveRecord>,
        chatRecordsByChatId: Map<String, List<ArchiveRecord>>,
        queuedRunsByChatId: Map<String, List<ArchiveRecord>>,
        comparisonsByChatId: Map<String, List<ComparisonRecord>>,
        pendingSends: List<PendingSend>,
        localReadCursors: Map<String, Long>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        watchedSessions: Set<String> = emptySet(),
    ): TimelineSnapshot {
        val agentChats = indexRecords.filter { it.kind == "chat" && it.agentId == agentId }
        val entries = mutableListOf<TimelineEntry>()
        val allTopics = mutableListOf<TopicSummary>()
        val allComparisons = mutableListOf<ComparisonRecord>()
        val seenSessionIds = mutableSetOf<String>()
        val seenComparisonIds = mutableSetOf<String>()

        for (chat in agentChats) {
            val indexForChat = indexRecords.filter {
                (it.kind == "chat" && it.id == chat.id) || (it.kind == "session" && it.chatId == chat.id)
            }
            val detail = chatRecordsByChatId[chat.id].orEmpty()
            // Start with detail records and overlay authoritative index records on top so
            // cleared/unpinned/read/idle transitions from `/overview` never freeze stale values.
            val combined = buildMap<String, ArchiveRecord> {
                for (r in detail) put("${r.kind}:${r.id}", r)
                for (r in indexForChat) {
                    val k = "${r.kind}:${r.id}"
                    val prev = get(k)
                    put(
                        k,
                        if (prev != null && r.kind == "session") {
                            LeverStore.mergeSessionRecord(prev, r, preserveLiveStatus = false)
                        } else {
                            r
                        },
                    )
                }
            }.values.toList()
            val snap = buildTimelineSnapshot(
                deviceId = deviceId,
                chatId = chat.id,
                agentId = agentId,
                records = combined,
                queuedRuns = queuedRunsByChatId[chat.id].orEmpty(),
                comparisons = comparisonsByChatId[chat.id].orEmpty(),
                pendingSends = emptyList(),
                localReadCursors = localReadCursors,
                localClearedCursors = localClearedCursors,
                localRestoreBase = localRestoreBase,
                localPinOverrides = localPinOverrides,
                composerDrafts = composerDrafts,
                watchedSessions = watchedSessions,
            )
            val cards = buildList {
                snap.mainSessionSummary?.let(::add)
                addAll(snap.topics)
            }
            for (card in cards) {
                if (seenSessionIds.add(card.id)) {
                    allTopics.add(card)
                    entries.add(TimelineEntry.TopicCard(card))
                }
            }
            for (comp in snap.comparisons) {
                if (seenComparisonIds.add(comp.id)) {
                    allComparisons.add(comp)
                    entries.add(TimelineEntry.ComparisonCard(comp))
                }
            }
        }

        val relevantPending = pendingSends.filter { it.deviceId == deviceId && it.agentId == agentId }
        for (ps in relevantPending) {
            if (ps.mode != SendTargetMode.NewTopic && ps.mode != SendTargetMode.Main) continue
            if (ps.confirmedSessionId != null && ps.confirmedSessionId in seenSessionIds) continue
            val alreadyRepresented = allTopics.any { summary ->
                summary.id !in ps.excludedSessionIds &&
                    (summary.runs + summary.queuedRuns).any { r ->
                        r.id !in ps.excludedRunIds && r.text.orEmpty().trim() == ps.text.trim()
                    }
            }
            if (alreadyRepresented) continue
            val optimistic = TopicSummary(
                id = ps.localId,
                chatId = ps.effectiveChatId.orEmpty(),
                title = ps.promptSummary.take(40),
                rootPrompt = ps.text,
                latestReplyText = L("发送中…", "Sending…"),
                latestReplyIsUser = true,
                status = "sending",
                anchorTimestamp = ps.createdAt,
                updatedTimestamp = ps.createdAt,
            )
            allTopics.add(optimistic)
            entries.add(TimelineEntry.TopicCard(optimistic))
        }

        entries.sortWith(compareBy<TimelineEntry> { it.sortDate }.thenBy { it.sortSequence ?: Long.MAX_VALUE }.thenBy { it.id })
        allTopics.sortByDescending { it.updatedTimestamp }

        return TimelineSnapshot(
            entries = entries,
            topics = allTopics,
            comparisons = allComparisons,
        )
    }

    fun buildAgentDrawerData(
        deviceId: String,
        agentId: String,
        indexRecords: List<ArchiveRecord>,
        localReadCursors: Map<String, Long>,
        localClearedCursors: Map<String, Long>,
        localRestoreBase: Map<String, Long>,
        localPinOverrides: Map<String, LocalPinOverride>,
        composerDrafts: Map<String, ComposerDraft>,
        topicSortPreference: TopicSortPreference,
        watchedSessions: Set<String> = emptySet(),
    ): AgentDrawerData {
        val chats = indexRecords.filter { it.kind == "chat" && it.agentId == agentId }
        val chatById = chats.associateBy { it.id }
        val chatTitleMap = chats.associate { it.id to (it.title?.takeIf { t -> t.isNotBlank() } ?: L("主对话", "Main chat")) }
        val sessions = indexRecords.filter { it.kind == "session" && it.agentId == agentId }
        val canonicalChat = findCanonicalMainChat(chats, sessions)

        val activeTopics = mutableListOf<AgentDrawerTopicItem>()
        val clearedTopics = mutableListOf<AgentDrawerTopicItem>()
        val clearableMarks = mutableListOf<ClearMark>()
        val clearableReadMarks = mutableListOf<ReadMark>()

        for (sess in sessions.filter { it.type == "topic" }) {
            val unreadSeq = sess.unreadSequence ?: 0L
            val readSeq = effectiveReadSequence(deviceId, sess.id, sess.readSequence, localReadCursors)
            val clearSeq = effectiveClearedSequence(
                deviceId, sess.id, sess.clearedSequence, localClearedCursors, localRestoreBase,
            )
            val pinnedAt = effectivePinnedAt(deviceId, sess.id, sess.pinnedAt, localPinOverrides)
            val isWatched = sess.id in watchedSessions
            val pending = sess.pendingCount ?: 0
            val draftKey = "$deviceId|topic|${sess.id}"
            val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }
            if (!isSessionForeground(sess, pinnedAt > 0L, draft != null, pending, sess.activeStatus, isWatched)) {
                continue
            }
            val isCleared = !isWatched && clearSeq > 0L && clearSeq >= unreadSeq && pinnedAt == 0L
            val manualUnreadSeq = sess.manualUnreadSequence ?: 0L
            val isManualUnread = manualUnreadSeq > 0L && manualUnreadSeq >= unreadSeq
            val isUnread = (unreadSeq > readSeq || isManualUnread) && !isCleared
            val sessBlocking = blocksClearingRunStatus(sess.activeStatus)
            val hasActivity = unreadSeq > 0L || !sess.messageAt.isNullOrBlank()
            val canClear = !isCleared && !isWatched && !sessBlocking && pending == 0 && pinnedAt == 0L && hasActivity
            val (rawTime, ts) = sess.latestSessionActivity

            val status = resolvedSubRowStatus(sess.activeStatus, pending, isUnread)
            val parentChat = chatById[sess.chatId.orEmpty()]
            val parentTitle = chatTitleMap[sess.chatId.orEmpty()] ?: L("对话", "Chat")
            val badge = sourceBadgeForChat(parentChat)
            val item = AgentDrawerTopicItem(
                id = sess.id,
                chatId = sess.chatId.orEmpty(),
                chatTitle = parentTitle,
                isPrivate = sess.isPrivate,
                title = sess.title?.takeIf { it.isNotBlank() }
                    ?: L("未命名话题", "Untitled topic"),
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
                sourceBadge = badge,
            )
            if (isCleared && !isWatched && !sessBlocking && pending == 0 && pinnedAt == 0L && draft == null) {
                clearedTopics.add(item)
            } else {
                activeTopics.add(item)
                if (canClear) {
                    clearableMarks.add(ClearMark(sess.id, maxOf(unreadSeq, 1L)))
                    if (isUnread) clearableReadMarks.add(ReadMark(sess.id, maxOf(unreadSeq, 1L)))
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

        var canonicalMainItem: AgentDrawerChatItem? = null
        val activeChats = mutableListOf<AgentDrawerChatItem>()
        val historyChats = mutableListOf<AgentDrawerChatItem>()
        val legacyChats = mutableListOf<AgentDrawerChatItem>()
        for (chat in chats) {
            val isCanonical = canonicalChat != null && chat.id == canonicalChat.id
            val chatSessions = sessions.filter { it.chatId == chat.id }
            val main = chatSessions.firstOrNull { it.type == "main" }
            val topics = chatSessions.filter { it.type == "topic" }
            val mainUnreadSeq = main?.unreadSequence ?: 0L
            val mainReadSeq = main?.let { effectiveReadSequence(deviceId, it.id, it.readSequence, localReadCursors) } ?: 0L
            val mainClearSeq = main?.let {
                effectiveClearedSequence(deviceId, it.id, it.clearedSequence, localClearedCursors, localRestoreBase)
            } ?: 0L
            val mainCleared = !isCanonical && mainClearSeq > 0L && mainClearSeq >= mainUnreadSeq
            val mainManualUnread = (main?.manualUnreadSequence ?: 0L).let { it > 0L && it >= mainUnreadSeq }
            val mainUnread = (mainUnreadSeq > mainReadSeq || mainManualUnread) && !mainCleared
            val mainRunning = isExecutingRunStatus(main?.activeStatus)
            val mainBlocking = blocksClearingRunStatus(main?.activeStatus)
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
                title = if (isCanonical) L("主对话", "Main Chat") else (chat.title?.takeIf { it.isNotBlank() } ?: L("历史对话", "Past Chat")),
                preview = stripMarkdownPreview(main?.preview.orEmpty()),
                topicCount = topics.size,
                activeTopicCount = activeTopicsInChat,
                hasMainUnread = mainUnread,
                mainIsRunning = mainRunning,
                mainPendingCount = mainPending,
                isHistory = mainCleared && activeTopicsInChat == 0 && !mainBlocking && mainPending == 0 && draft == null,
                sortTimestamp = sortTs,
                timeText = LeverDate.compact(main?.latestSessionActivity?.first ?: chat.updatedAt ?: chat.createdAt),
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) draftKey else null,
                sourceBadge = if (isCanonical) null else sourceBadgeForChat(chat),
            )
            if (isCanonical) {
                canonicalMainItem = item
            } else {
                legacyChats.add(item)
            }
            if (item.isHistory) historyChats.add(item) else activeChats.add(item)
        }
        if (canonicalMainItem == null) {
            val draftKey = "$deviceId|draft|$agentId"
            val draft = composerDrafts[draftKey]?.takeIf { it.hasInput }
            canonicalMainItem = AgentDrawerChatItem(
                id = "",
                isPrivate = false,
                title = L("主对话", "Main Chat"),
                preview = "",
                topicCount = activeTopics.size + clearedTopics.size,
                activeTopicCount = activeTopics.size,
                hasMainUnread = false,
                mainIsRunning = false,
                mainPendingCount = 0,
                isHistory = false,
                draftPreview = draft?.previewText,
                draftKey = if (draft != null) draftKey else null,
            )
        }
        activeChats.sortByDescending { it.sortTimestamp }
        historyChats.sortByDescending { it.sortTimestamp }
        legacyChats.sortByDescending { it.sortTimestamp }

        return AgentDrawerData(
            canonicalMainChat = canonicalMainItem,
            activeTopics = activeTopics,
            activeChats = activeChats,
            clearedTopics = clearedTopics,
            historyChats = historyChats,
            legacyChats = legacyChats,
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
        if (currentChatId.isNotEmpty()) {
            val currentChat = records.firstOrNull { it.kind == "chat" && it.id == currentChatId }
            if (currentChat == null || currentChat.isNormalUserChat) {
                return currentChatId to currentIsPrivate
            }
        }
        val agentChats = records.filter { it.kind == "chat" && it.agentId == agentId }
        val agentSessions = records.filter { it.kind == "session" && it.agentId == agentId }
        val canonical = findCanonicalMainChat(agentChats, agentSessions)
        if (canonical != null) {
            return canonical.id to canonical.isPrivate
        }
        val sessionsByChat = records.filter { it.kind == "session" }.groupBy { it.chatId.orEmpty() }
        val userChats = agentChats
            .filter { it.isNormalUserChat }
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
