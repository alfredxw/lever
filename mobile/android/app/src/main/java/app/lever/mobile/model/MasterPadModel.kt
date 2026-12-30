package app.lever.mobile.model

import androidx.compose.runtime.Immutable
import app.lever.mobile.i18n.L

enum class MasterPadItemKind {
    TOPIC,
    DELEGATION,
}

enum class MasterPadItemStatus(val rank: Int) {
    WAITING(0),
    RUNNING(1),
    DONE(2),
}

enum class MasterPadDetailStatus {
    APPROVAL,
    WAITING_REPLY,
    NEEDS_CHECK,
    RUNNING,
    QUEUED,
    PAUSED,
    DONE,
    ;

    val label: String
        get() = when (this) {
            APPROVAL -> L("等待审批", "Approval")
            WAITING_REPLY -> L("等你回复", "Waiting")
            NEEDS_CHECK -> L("需确认", "Needs check")
            RUNNING -> L("运行中", "Running")
            QUEUED -> L("排队中", "Queued")
            PAUSED -> L("已暂停", "Paused")
            DONE -> L("已完成", "Done")
        }
}

enum class MasterPadFilter {
    ALL,
    TOPIC,
    DELEGATION,
}

@Immutable
data class MasterPadItem(
    val id: String,
    val kind: MasterPadItemKind,
    val title: String,
    val summary: String,
    val status: MasterPadItemStatus,
    val detailStatus: MasterPadDetailStatus,
    val sortTimestamp: Double,
    val doneAt: Double,
    val unread: Boolean,
    val unreadSequence: Long,
    val timeText: String,
    val deviceId: String,
    val chatId: String,
    val isPrivate: Boolean,
    val sessionId: String,
    val runId: String?,
    val agentId: String,
    val actorName: String,
    val agentAvatar: String?,
    val agentAvatarSpec: AvatarSpec?,
    val isSubagent: Boolean,
    val subagentModel: String?,
    val remoteDeviceName: String?,
    val delegatedRun: DelegationTargetSpec?,
    val directApprovalRequest: ArchiveRecord?,
    val isRemoteApproval: Boolean,
    val remoteRowId: String?,
) {
    val isWaiting: Boolean get() = status == MasterPadItemStatus.WAITING
    val isLive: Boolean get() = status != MasterPadItemStatus.DONE
    val canDirectApprove: Boolean get() = directApprovalRequest != null
}

@Immutable
data class MasterPadSummary(
    val deviceId: String = "",
    val agentId: String = "",
    val masterChatId: String? = null,
    val masterIsPrivate: Boolean = false,
    val activeItems: List<MasterPadItem> = emptyList(),
    val activeTopics: List<MasterPadItem> = emptyList(),
    val activeDelegations: List<MasterPadItem> = emptyList(),
    val waitingItems: List<MasterPadItem> = emptyList(),
    val unreadDoneItems: List<MasterPadItem> = emptyList(),
    val recentReadDoneItems: List<MasterPadItem> = emptyList(),
    val visibleItems: List<MasterPadItem> = emptyList(),
    val avatarLeads: List<MasterPadItem> = emptyList(),
) {
    val hasLive: Boolean get() = activeItems.isNotEmpty()
    val hasWaiting: Boolean get() = waitingItems.isNotEmpty()
    val hasUnreadDone: Boolean get() = unreadDoneItems.isNotEmpty()
    val hasTelemetry: Boolean get() = visibleItems.isNotEmpty()
    val liveCount: Int get() = activeItems.size
    val visibleCount: Int get() = visibleItems.size
    val topicVisibleCount: Int get() = visibleItems.count { it.kind == MasterPadItemKind.TOPIC }
    val delegationVisibleCount: Int get() = visibleItems.count { it.kind == MasterPadItemKind.DELEGATION }

    fun filteredVisible(filter: MasterPadFilter): List<MasterPadItem> = when (filter) {
        MasterPadFilter.ALL -> visibleItems
        MasterPadFilter.TOPIC -> visibleItems.filter { it.kind == MasterPadItemKind.TOPIC }
        MasterPadFilter.DELEGATION -> visibleItems.filter { it.kind == MasterPadItemKind.DELEGATION }
    }
}

object MasterPadProjector {
    private const val MAX_DONE_ITEMS = 24
    private const val MAX_RECENT_READ_ITEMS = 8

    private fun liveStatusRank(status: String?): Int = when (status) {
        "waiting_user" -> 5
        "running", "starting", "cancelling" -> 4
        "unknown" -> 3
        "paused" -> 2
        "queued" -> 1
        else -> 0
    }

    private fun classifyState(
        liveStatus: String?,
        pendingReq: ArchiveRecord?,
        protectedAttention: Boolean = false,
    ): Pair<MasterPadItemStatus, MasterPadDetailStatus> {
        if (liveStatus == "waiting_user" || pendingReq != null) {
            val detail = if (pendingReq?.type == "approval") MasterPadDetailStatus.APPROVAL else MasterPadDetailStatus.WAITING_REPLY
            return MasterPadItemStatus.WAITING to detail
        }
        if (liveStatus == "unknown") {
            return MasterPadItemStatus.WAITING to MasterPadDetailStatus.NEEDS_CHECK
        }
        if (liveStatus == "running" || liveStatus == "starting" || liveStatus == "cancelling") {
            return MasterPadItemStatus.RUNNING to MasterPadDetailStatus.RUNNING
        }
        if (liveStatus == "queued") {
            return MasterPadItemStatus.RUNNING to MasterPadDetailStatus.QUEUED
        }
        if (liveStatus == "paused") {
            return MasterPadItemStatus.RUNNING to MasterPadDetailStatus.PAUSED
        }
        if (protectedAttention) return MasterPadItemStatus.WAITING to MasterPadDetailStatus.NEEDS_CHECK
        return MasterPadItemStatus.DONE to MasterPadDetailStatus.DONE
    }

    private fun preferRequest(existing: ArchiveRecord?, next: ArchiveRecord): Boolean {
        if (existing == null) return true
        return existing.type != "approval" && next.type == "approval"
    }

    private fun isSessionUnread(
        deviceId: String,
        session: ArchiveRecord,
        localReadCursors: Map<String, Long>,
    ): Boolean {
        val unreadSeq = session.unreadSequence ?: 0L
        val localRead = localReadCursors["$deviceId:${session.id}"] ?: 0L
        val effectiveRead = maxOf(session.readSequence ?: 0L, localRead)
        if (unreadSeq > effectiveRead) return true
        val manual = session.manualUnreadSequence ?: 0L
        return manual > 0L && manual >= unreadSeq
    }

    fun project(
        deviceId: String,
        agentId: String,
        masterChatId: String?,
        masterIsPrivate: Boolean,
        indexRecords: List<ArchiveRecord>,
        overviewRequests: List<ArchiveRecord>,
        delegations: ChatDelegationsSpec?,
        localReadCursors: Map<String, Long>,
        localClearedCursors: Map<String, Long> = emptyMap(),
        localRestoreBase: Map<String, Long> = emptyMap(),
        localPinOverrides: Map<String, LocalPinOverride> = emptyMap(),
    ): MasterPadSummary {
        if (deviceId.isBlank() || agentId.isBlank() || masterChatId.isNullOrBlank()) {
            return MasterPadSummary(deviceId = deviceId, agentId = agentId, masterChatId = masterChatId, masterIsPrivate = masterIsPrivate)
        }

        val agentsById = mutableMapOf<String, ArchiveRecord>()
        val sessionsById = mutableMapOf<String, ArchiveRecord>()
        val topicRecords = mutableListOf<ArchiveRecord>()
        for (rec in indexRecords) {
            when (rec.kind) {
                "agent" -> agentsById[rec.id] = rec
                "session" -> {
                    sessionsById[rec.id] = rec
                    if (rec.chatId == masterChatId && rec.type == "topic") {
                        topicRecords.add(rec)
                    }
                }
            }
        }

        val pendingReqByRun = mutableMapOf<String, ArchiveRecord>()
        val pendingReqBySession = mutableMapOf<String, ArchiveRecord>()
        for (req in overviewRequests) {
            if (req.status != "pending") continue
            val rid = req.runId.orEmpty()
            if (rid.isNotEmpty() && preferRequest(pendingReqByRun[rid], req)) {
                pendingReqByRun[rid] = req
            }
            val sid = req.sessionId.orEmpty()
            if (sid.isNotEmpty() && preferRequest(pendingReqBySession[sid], req)) {
                pendingReqBySession[sid] = req
            }
        }

        val items = mutableListOf<MasterPadItem>()
        val listedTopicSessionIds = mutableSetOf<String>()

        // 1. Master self sub-topics in canonical Master chat (strict execution invariant)
        for (topic in topicRecords) {
            val liveStatus = topic.activeStatus?.takeIf { liveStatusRank(it) > 0 }
            val pendingReq = pendingReqBySession[topic.id]
            if (topic.backgroundOnly == true && liveStatus == null && pendingReq == null) {
                continue
            }
            val key = "$deviceId:${topic.id}"
            val serverCleared = topic.clearedSequence ?: 0L
            val localCleared = localClearedCursors[key]
            val effectiveCleared = if (localCleared == 0L) {
                if (serverCleared > (localRestoreBase[key] ?: 0L)) serverCleared else 0L
            } else {
                maxOf(serverCleared, localCleared ?: 0L)
            }
            val pinOv = localPinOverrides[key]
            val serverPinned = topic.pinnedAt ?: 0L
            val effectivePinned = if (pinOv != null && serverPinned == pinOv.baseServerPinnedAt) pinOv.pinnedAt else serverPinned
            val topicUnread = isSessionUnread(deviceId, topic, localReadCursors)
            val isCleared = liveStatus == null &&
                pendingReq == null &&
                effectivePinned == 0L &&
                topic.protectedAttention != true &&
                !topicUnread &&
                effectiveCleared > 0L &&
                (topic.unreadSequence ?: 0L) <= effectiveCleared
            if (isCleared) {
                continue
            }
            listedTopicSessionIds.add(topic.id)
            val (status, detailStatus) = classifyState(liveStatus, pendingReq, topic.protectedAttention == true)
            val done = status == MasterPadItemStatus.DONE
            val unread = done && isSessionUnread(deviceId, topic, localReadCursors)
            val timeRaw = topic.finishedAt ?: topic.messageAt ?: topic.createdAt
            val sortTs = LeverDate.timestamp(timeRaw)
            val title = topic.title?.trim()?.takeIf { it.isNotEmpty() }
                ?: topic.preview?.takeIf { it.isNotBlank() }?.let(::stripMarkdownPreview)
                ?: L("后台话题", "Topic")
            val summaryText = pendingReq?.title?.trim()?.takeIf { it.isNotEmpty() }
                ?: topic.preview?.takeIf { it.isNotBlank() }?.let(::stripMarkdownPreview)
                ?: detailStatus.label

            items.add(
                MasterPadItem(
                    id = "topic:${topic.id}",
                    kind = MasterPadItemKind.TOPIC,
                    title = title,
                    summary = summaryText,
                    status = status,
                    detailStatus = detailStatus,
                    sortTimestamp = sortTs,
                    doneAt = if (done) sortTs else 0.0,
                    unread = unread,
                    unreadSequence = topic.unreadSequence ?: 0L,
                    timeText = LeverDate.compact(timeRaw),
                    deviceId = deviceId,
                    chatId = masterChatId,
                    isPrivate = masterIsPrivate,
                    sessionId = topic.id,
                    runId = null,
                    agentId = topic.agentId ?: agentId,
                    actorName = L("主助手话题", "Master Topic"),
                    agentAvatar = null,
                    agentAvatarSpec = null,
                    isSubagent = false,
                    subagentModel = null,
                    remoteDeviceName = null,
                    delegatedRun = null,
                    directApprovalRequest = pendingReq?.takeIf { it.type == "approval" },
                    isRemoteApproval = false,
                    remoteRowId = null,
                ),
            )
        }

        // 2. Outgoing delegations & subagents spawned from canonical Master chat
        val outgoing = delegations?.outgoing.orEmpty()
        val dedupByKey = LinkedHashMap<String, Pair<DelegationTargetSpec, Int>>()
        var seq = 0
        for (runs in outgoing.values) {
            for (run in runs) {
                if (run.isBackgroundTopic && run.chatId == masterChatId && run.sessionId in listedTopicSessionIds) {
                    continue
                }
                seq += 1
                val key = run.delegationId?.takeIf { it.isNotEmpty() }
                    ?: run.remoteRowId?.takeIf { it.isNotEmpty() }
                    ?: run.sessionId.takeIf { it.isNotEmpty() }
                    ?: run.runId
                val prev = dedupByKey[key]
                val turn = run.turn ?: 1
                if (prev == null || turn >= (prev.first.turn ?: 0)) {
                    dedupByKey[key] = run to seq
                }
            }
        }

        for ((key, entry) in dedupByKey) {
            val (run, order) = entry
            val isRemote = run.isRemote
            val isSubagent = run.subagent
            val targetAgent = if (!isRemote && !isSubagent) agentsById[run.agentId] else null
            val actorName = when {
                isSubagent -> run.model?.takeIf { it.isNotBlank() }?.let(::compactModelDisplayName)
                    ?: run.agentName?.takeIf { it.isNotBlank() }
                    ?: L("子 Agent", "Subagent")
                !targetAgent?.title.isNullOrBlank() -> targetAgent!!.title!!
                !run.agentName.isNullOrBlank() -> run.agentName
                run.agentId.isNotBlank() -> run.agentId
                else -> L("协作 Agent", "Agent")
            }

            val localSession = if (!isRemote) sessionsById[run.sessionId] else null
            val liveStatus = localSession?.activeStatus?.takeIf { liveStatusRank(it) > 0 } ?: run.status
            val remoteReq = run.remoteRequests?.firstOrNull { it.status == "pending" }?.toRecord()
            val localReq = run.runId.takeIf { it.isNotEmpty() }?.let { pendingReqByRun[it] }
                ?: pendingReqBySession[run.sessionId]
            val req = if (isRemote) remoteReq else localReq

            val (status, detailStatus) = classifyState(liveStatus, req)
            val done = status == MasterPadItemStatus.DONE
            val receiptTs = LeverDate.timestamp(run.receiptCompletedAt)
            val sessionFinishedTs = LeverDate.timestamp(localSession?.finishedAt ?: localSession?.messageAt)
            val doneAt = if (done) maxOf(sessionFinishedTs, receiptTs) else 0.0
            val sortTs = maxOf(sessionFinishedTs, receiptTs, order.toDouble())
            val unread = done && if (localSession != null) {
                isSessionUnread(deviceId, localSession, localReadCursors)
            } else {
                isRemote && receiptTs == 0.0
            }

            val displayTitle = run.title.trim().ifEmpty { actorName }
            val summaryText = req?.title?.trim()?.takeIf { it.isNotEmpty() }
                ?: run.summary?.trim()?.takeIf { it.isNotEmpty() }?.let(::stripMarkdownPreview)
                ?: localSession?.preview?.takeIf { it.isNotBlank() }?.let(::stripMarkdownPreview)
                ?: detailStatus.label
            val timeRaw = localSession?.finishedAt ?: localSession?.messageAt ?: run.receiptCompletedAt

            items.add(
                MasterPadItem(
                    id = "deleg:$key",
                    kind = MasterPadItemKind.DELEGATION,
                    title = displayTitle,
                    summary = summaryText,
                    status = status,
                    detailStatus = detailStatus,
                    sortTimestamp = sortTs,
                    doneAt = doneAt,
                    unread = unread,
                    unreadSequence = localSession?.unreadSequence ?: 0L,
                    timeText = LeverDate.compact(timeRaw),
                    deviceId = deviceId,
                    chatId = run.chatId,
                    isPrivate = masterIsPrivate,
                    sessionId = run.sessionId,
                    runId = run.runId.takeIf { it.isNotEmpty() },
                    agentId = run.agentId,
                    actorName = actorName,
                    agentAvatar = targetAgent?.avatar,
                    agentAvatarSpec = targetAgent?.avatarSpec,
                    isSubagent = isSubagent,
                    subagentModel = if (isSubagent) run.model else null,
                    remoteDeviceName = if (isRemote) (run.deviceName?.takeIf { it.isNotBlank() } ?: run.deviceId) else null,
                    delegatedRun = run,
                    directApprovalRequest = req?.takeIf { it.type == "approval" },
                    isRemoteApproval = isRemote,
                    remoteRowId = run.remoteRowId,
                ),
            )
        }

        val activeItems = items
            .filter { it.status != MasterPadItemStatus.DONE }
            .sortedWith(
                compareBy<MasterPadItem> { it.status.rank }
                    .thenByDescending { it.sortTimestamp }
                    .thenBy { it.id },
            )
        val doneItems = items
            .filter { it.status == MasterPadItemStatus.DONE }
            .sortedWith(
                compareByDescending<MasterPadItem> { if (it.doneAt > 0.0) it.doneAt else it.sortTimestamp }
                    .thenBy { it.id },
            )
            .take(MAX_DONE_ITEMS)

        val activeTopics = activeItems.filter { it.kind == MasterPadItemKind.TOPIC }
        val activeDelegations = activeItems.filter { it.kind == MasterPadItemKind.DELEGATION }
        val waitingItems = activeItems.filter { it.status == MasterPadItemStatus.WAITING }
        val unreadDoneItems = doneItems.filter { it.unread }
        val recentReadDoneItems = doneItems.filter { !it.unread }.take(MAX_RECENT_READ_ITEMS)
        val visibleItems = activeItems + unreadDoneItems

        val avatarLeads = mutableListOf<MasterPadItem>()
        val seenLeads = mutableSetOf<String>()
        for (item in activeDelegations) {
            val leadKey = when {
                item.agentAvatarSpec != null || item.agentAvatar != null || (!item.isSubagent && item.remoteDeviceName == null) -> "agent:${item.agentId}"
                item.remoteDeviceName != null -> "remote:${item.remoteDeviceName}:${item.actorName}"
                item.isSubagent -> "subagent:${item.subagentModel ?: "default"}"
                else -> "other:${item.actorName}:${item.id}"
            }
            if (seenLeads.add(leadKey)) {
                avatarLeads.add(item)
                if (avatarLeads.size >= 2) break
            }
        }

        return MasterPadSummary(
            deviceId = deviceId,
            agentId = agentId,
            masterChatId = masterChatId,
            masterIsPrivate = masterIsPrivate,
            activeItems = activeItems,
            activeTopics = activeTopics,
            activeDelegations = activeDelegations,
            waitingItems = waitingItems,
            unreadDoneItems = unreadDoneItems,
            recentReadDoneItems = recentReadDoneItems,
            visibleItems = visibleItems,
            avatarLeads = avatarLeads,
        )
    }
}
