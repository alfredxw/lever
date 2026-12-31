package app.lever.mobile

import app.lever.mobile.model.*
import app.lever.mobile.store.PendingAttentionRequestItem
import app.lever.mobile.store.PendingScriptDecisionItem
import org.junit.Assert.*
import org.junit.Test

class MasterAttentionProjectorTest {

    private fun hostDevice(
        id: String,
        name: String = "MacBook",
        online: Boolean = true,
        readOnlyFs: Boolean = false,
        accessLevel: String = "admin",
    ) = DeviceInfo(
        id = id,
        name = name,
        role = "workstation",
        online = online,
        node = PeerNodeInfo(
            readOnlyFs = readOnlyFs,
            accessLevel = accessLevel,
        ),
    )

    private fun feedRow(
        device: DeviceInfo,
        agentId: String,
        name: String,
        avatarSpec: AvatarSpec? = null,
    ) = AgentFeedRow(
        id = "${device.id}:$agentId",
        device = device,
        agentId = agentId,
        name = name,
        avatar = null,
        avatarSpec = avatarSpec,
        model = null,
        latestChat = null,
        unreadSessionCount = 0,
        pendingApprovalCount = 0,
        isRunning = false,
        sortTimestamp = 0.0,
        createdTimestamp = 0.0,
        timeText = "",
        preview = "",
        cleanPreview = "",
        isPrivate = false,
    )

    @Test
    fun masterIdentityPrefersOnlinePresetLeverAndFallsBackByName() {
        val onlineDev = hostDevice("dev-1", online = true)
        val offlineDev = hostDevice("dev-2", online = false)

        val offlinePreset = feedRow(offlineDev, "a-off", "Master", AvatarSpec(kind = "preset", value = "lever"))
        val onlineOther = feedRow(onlineDev, "a-code", "lever-code")
        val onlinePreset = feedRow(onlineDev, "a-master", "My Boss", AvatarSpec(kind = "preset", value = "lever"))

        val found = MasterAgentIdentity.findMasterRow(listOf(offlinePreset, onlineOther, onlinePreset))
        assertEquals("a-master", found?.agentId)

        val nameFallback = feedRow(onlineDev, "a-fallback", "Lever")
        assertEquals("a-fallback", MasterAgentIdentity.findMasterRow(listOf(onlineOther, nameFallback))?.agentId)

        val archivedRecord = ArchiveRecord(kind = "agent", id = "a-master", title = "Lever", archived = true, avatarSpec = AvatarSpec("preset", "lever"))
        assertFalse(MasterAgentIdentity.isMasterAgent(listOf(onlinePreset), archivedRecord, "dev-1", "a-master"))
    }

    @Test
    fun projectorUnifiesDeduplicatesAndPrioritizesThreeDomains() {
        val onlineDev = hostDevice("dev-1", name = "MacBook Pro", online = true)
        val offlineDev = hostDevice("dev-2", name = "Mac Studio", online = false)
        val rows = listOf(
            feedRow(onlineDev, "ag-1", "lever"),
            feedRow(offlineDev, "ag-2", "go/src"),
        )

        val reqItem = PendingAttentionRequestItem(
            deviceId = "dev-1",
            deviceName = "MacBook Pro",
            readOnly = false,
            canControl = true,
            canClarify = true,
            agentId = "ag-1",
            agentName = "lever",
            agentAvatar = null,
            agentAvatarSpec = null,
            chatId = "chat-1",
            isPrivate = false,
            sessionId = "sess-1",
            isTopicSession = false,
            topicTitle = "Wide table fix",
            request = ArchiveRecord(
                kind = "request",
                id = "req-1",
                runId = "run-shared",
                title = "Approve git push",
                status = "pending",
                createdAt = "2026-12-16T10:00:00Z",
            ),
        )
        val scriptItem = PendingScriptDecisionItem(
            deviceId = "dev-2",
            deviceName = "Mac Studio",
            readOnly = false,
            decision = ScriptDecision(
                id = "scr-1",
                kind = "confirm",
                title = "Confirm deploy script",
                status = "pending",
                createdAt = "2026-12-16T09:50:00Z",
            ),
        )

        // Duplicate run sharing runId "run-shared" should be deduplicated against req-1;
        // Separate failed run "auto-run-2" should surface in AUTOMATION;
        // Snoozed run "auto-run-snoozed" should move to snoozed list.
        val dupAutoRun = AutomationRun(
            id = "auto-dup",
            automationId = "plan-1",
            name = "Dup run",
            status = "waiting_user",
            execution = TaskExecution(taskId = "t0", chatId = "chat-1", agentId = "ag-1", sessionId = "sess-1", runId = "run-shared", status = "waiting_user"),
        )
        val failedAutoRun = AutomationRun(
            id = "auto-2",
            automationId = "plan-1",
            name = "Nightly WebKit check",
            status = "failed",
            error = "Timeout 412ms",
            createdAt = "2026-12-16T09:30:00Z",
        )
        val snoozedAutoRun = AutomationRun(
            id = "auto-3",
            automationId = "plan-1",
            name = "Tech debt scan",
            status = "failed",
            createdAt = "2026-12-16T09:00:00Z",
        )

        val nowMs = 1_765_880_000_000L
        val triageTask = UnifiedTaskItem(
            deviceId = "dev-1",
            deviceName = "MacBook Pro",
            taskId = "w-1",
            sourceKind = "manual",
            title = "Confirm relay reconnect threshold",
            boardStatus = "triage",
            accepted = false,
            createdAt = "2026-12-16T08:00:00Z",
        )
        val snoozedTask = UnifiedTaskItem(
            deviceId = "dev-1",
            deviceName = "MacBook Pro",
            taskId = "w-2",
            sourceKind = "manual",
            title = "Snoozed work item",
            boardStatus = "todo",
            snoozedUntil = nowMs + 3_600_000L,
        )

        val snap = MasterAttentionProjector.project(
            devices = listOf(onlineDev, offlineDev),
            feedRows = rows,
            pendingRequests = listOf(reqItem),
            pendingScripts = listOf(scriptItem),
            automationsByDevice = mapOf(
                "dev-1" to AutomationSnapshot(runs = listOf(dupAutoRun, failedAutoRun, snoozedAutoRun)),
            ),
            unifiedTasks = listOf(triageTask, snoozedTask),
            snoozedAutomationUntilMs = mapOf("dev-1:auto-3" to nowMs + 7_200_000L),
            nowMs = nowMs,
        )

        assertEquals(4, snap.totalCount)
        assertEquals(2, snap.blockerCount)
        assertEquals(1, snap.automationCount)
        assertEquals(1, snap.worksCount)
        assertEquals(2, snap.snoozed.size)

        // Ordering: blockers first, then automation, then works
        assertEquals(
            listOf(
                MasterAttentionDomain.BLOCKER,
                MasterAttentionDomain.BLOCKER,
                MasterAttentionDomain.AUTOMATION,
                MasterAttentionDomain.WORKS,
            ),
            snap.pending.map { it.domain },
        )

        // Offline device script must degrade to read-only (isOnline=false, canControl=false)
        val offlineCard = snap.pending.first { it.id == "script:dev-2:scr-1" }
        assertFalse(offlineCard.isOnline)
        assertFalse(offlineCard.canControl)

        // Optimistic dismissal hides card immediately without mutating backend snapshot
        val afterDismiss = MasterAttentionProjector.project(
            devices = listOf(onlineDev, offlineDev),
            feedRows = rows,
            pendingRequests = listOf(reqItem),
            pendingScripts = listOf(scriptItem),
            automationsByDevice = mapOf("dev-1" to AutomationSnapshot(runs = listOf(failedAutoRun))),
            unifiedTasks = listOf(triageTask),
            dismissedIds = setOf("req:dev-1:req-1"),
            nowMs = nowMs,
        )
        assertEquals(3, afterDismiss.totalCount)
        assertTrue(afterDismiss.pending.none { it.id == "req:dev-1:req-1" })
    }

    @Test
    fun quietRoutineReportsStayOutOfAttentionWhileExplicitProposalsRemain() {
        fun completedRun(
            id: String,
            automationId: String = "plan-1",
            state: String? = "quiet",
            reportItems: List<String>? = listOf("Routine inspection bullet"),
            workItemIds: List<String>? = null,
            status: String = "completed",
        ) = AutomationRun(
            id = id,
            automationId = automationId,
            status = status,
            error = if (status == "failed") "check failed" else null,
            reportItems = reportItems,
            workItemIds = workItemIds,
            notificationState = state,
        )

        val runs = listOf(
            completedRun("quiet-report"),
            completedRun("handled", state = "handled"),
            completedRun("receipt", state = "active").copy(latestNotificationState = "handled"),
            completedRun("partial", state = "active", reportItems = null).copy(
                latestNotificationState = "handled", pendingNotificationRunId = "original",
            ),
            completedRun("delivery-error", state = "handled").copy(latestStatus = "failed"),
            completedRun("active-report", state = "active"),
            completedRun("quiet-proposal", workItemIds = listOf("issue-1")),
            completedRun("failed-quiet", status = "failed"),
            completedRun("legacy-actionable", state = null),
        )
        val snapshot = MasterAttentionProjector.project(
            devices = emptyList(),
            feedRows = emptyList(),
            pendingRequests = emptyList(),
            pendingScripts = emptyList(),
            automationsByDevice = mapOf(
                "dev-1" to AutomationSnapshot(
                    automations = listOf(
                        Automation(id = "plan-1", notifyPolicy = "actionable"),
                        Automation(id = "legacy-silent-plan", notifyPolicy = "silent"),
                    ),
                    runs = runs + completedRun(
                        "legacy-silent",
                        automationId = "legacy-silent-plan",
                        state = null,
                    ),
                ),
            ),
            unifiedTasks = emptyList(),
        )

        assertEquals(
            setOf(
                "auto:dev-1:active-report",
                "auto:dev-1:partial",
                "auto:dev-1:delivery-error",
                "auto:dev-1:quiet-proposal",
                "auto:dev-1:failed-quiet",
                "auto:dev-1:legacy-actionable",
            ),
            snapshot.pending.map { it.id }.toSet(),
        )
    }

    @Test
    fun autoConvergesReadReportsDirectFollowUpsAndCompletedLinkedWorkItems() {
        val onlineDev = hostDevice("dev-1", online = true)
        val readPlainReport = AutomationRun(
            id = "auto-read",
            automationId = "plan-1",
            status = "completed",
            reportItems = listOf("Daily summary"),
            notificationState = "active",
            execution = TaskExecution(
                taskId = "auto-read",
                sessionId = "sess-1",
                status = "completed",
                sessionRead = true,
            ),
        )
        val readWithPendingDecision = AutomationRun(
            id = "auto-pending-decision",
            automationId = "plan-1",
            status = "completed",
            notificationState = "active",
            pendingNotificationRunId = "run-decision",
            execution = TaskExecution(
                taskId = "auto-pending-decision",
                sessionId = "sess-2",
                status = "completed",
                sessionRead = true,
            ),
        )
        val directReplyHandled = AutomationRun(
            id = "auto-replied",
            automationId = "plan-1",
            status = "completed",
            replyCount = 1,
            latestRunId = "run-reply",
            latestStatus = "completed",
            latestNotificationState = "handled",
            reportItems = listOf("Earlier report"),
            execution = TaskExecution(taskId = "auto-replied", sessionId = "sess-3", runId = "run-orig", status = "completed"),
        )
        val closedLinkedIssue = UnifiedTaskItem(
            deviceId = "dev-1",
            deviceName = "MacBook",
            taskId = "issue-done",
            sourceKind = "manual",
            title = "Already accepted",
            boardStatus = "done",
            done = true,
            accepted = true,
        )
        val runWithDoneLinkedIssue = AutomationRun(
            id = "auto-done-linked",
            automationId = "plan-1",
            status = "completed",
            notificationState = "handled",
            workItemIds = listOf("issue-done"),
        )
        val workReviewWithReply = UnifiedTaskItem(
            deviceId = "dev-1",
            deviceName = "MacBook",
            taskId = "work-rev-1",
            sourceKind = "manual",
            title = "Replied in sub-agent",
            boardStatus = "review",
            accepted = true,
            execution = TaskExecution(taskId = "work-rev-1", sessionId = "sess-4", status = "completed", replyCount = 1),
        )

        val snap = MasterAttentionProjector.project(
            devices = listOf(onlineDev),
            feedRows = emptyList(),
            pendingRequests = emptyList(),
            pendingScripts = emptyList(),
            automationsByDevice = mapOf(
                "dev-1" to AutomationSnapshot(
                    runs = listOf(readPlainReport, readWithPendingDecision, directReplyHandled, runWithDoneLinkedIssue),
                ),
            ),
            unifiedTasks = listOf(closedLinkedIssue, workReviewWithReply),
        )

        assertEquals(listOf("auto:dev-1:auto-pending-decision"), snap.pending.map { it.id })
    }

    @Test
    fun serverSnoozedAutomationMovesToSnoozedAndCoversLinkedProposals() {
        val nowMs = 1_750_000_000_000L
        val onlineDev = hostDevice("dev-1", online = true)
        val snoozedRun = AutomationRun(
            id = "auto-snoozed-1",
            automationId = "plan-1",
            name = "Morning Digest",
            status = "completed",
            snoozedUntil = nowMs + 7_200_000L,
            reportItems = listOf("Summary item"),
            workItemIds = listOf("linked-triage-1"),
            notificationState = "active",
        )
        val linkedTriage = UnifiedTaskItem(
            deviceId = "dev-1",
            deviceName = "MacBook",
            taskId = "linked-triage-1",
            sourceKind = "manual",
            title = "Follow up on digest",
            boardStatus = "triage",
            accepted = false,
        )

        val snap = MasterAttentionProjector.project(
            devices = listOf(onlineDev),
            feedRows = emptyList(),
            pendingRequests = emptyList(),
            pendingScripts = emptyList(),
            automationsByDevice = mapOf("dev-1" to AutomationSnapshot(runs = listOf(snoozedRun))),
            unifiedTasks = listOf(linkedTriage),
            nowMs = nowMs,
        )

        assertTrue(snap.pending.isEmpty())
        assertEquals(listOf("auto:dev-1:auto-snoozed-1"), snap.snoozed.map { it.id })
    }

    @Test
    fun perResultReadWinsOverSessionAndPreservesRemainingDecisions() {
        fun report(id: String, state: String, sessionRead: Boolean) = AutomationRun(
            id = id,
            automationId = "reports",
            status = "completed",
            reportItems = listOf("Result"),
            execution = TaskExecution(sessionId = "same", reportState = state, sessionRead = sessionRead),
        )
        val older = report("older", "read", false)
        val snapshot = MasterAttentionProjector.project(
            devices = listOf(hostDevice("dev")),
            feedRows = emptyList(),
            pendingRequests = emptyList(),
            pendingScripts = emptyList(),
            automationsByDevice = mapOf("dev" to AutomationSnapshot(runs = listOf(
                older, report("kept", "kept", true), report("new", "unread", true),
                older.copy(id = "decision", pendingNotificationRunId = "ask"),
                older.copy(id = "error", status = "failed"),
            ))),
            unifiedTasks = emptyList(),
        )
        assertEquals(setOf("auto:dev:kept", "auto:dev:new", "auto:dev:decision", "auto:dev:error"),
            snapshot.pending.map { it.id }.toSet())

        val decisionItem = snapshot.pending.first { it.id == "auto:dev:decision" }
        assertFalse(decisionItem.isBatchCleanable)
        assertTrue(decisionItem.canQuickActRow)
        assertTrue(decisionItem.isPendingDecisionAutomation)
        assertEquals(app.lever.mobile.model.MasterAttentionBadgeTone.ATTENTION, decisionItem.badgeTone)

        val errorItem = snapshot.pending.first { it.id == "auto:dev:error" }
        assertFalse(errorItem.isBatchCleanable)
        assertTrue(errorItem.canQuickActRow)
        assertTrue(errorItem.isFailedAutomation)

        val plainItem = snapshot.pending.first { it.id == "auto:dev:new" }
        assertTrue(plainItem.isBatchCleanable)
        assertTrue(plainItem.canQuickActRow)
        assertFalse(plainItem.isPendingDecisionAutomation)
    }
}
