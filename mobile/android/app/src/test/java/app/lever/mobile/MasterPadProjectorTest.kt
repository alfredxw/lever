package app.lever.mobile

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.AvatarSpec
import app.lever.mobile.model.ChatDelegationsSpec
import app.lever.mobile.model.DelegationTargetSpec
import app.lever.mobile.model.MasterPadDetailStatus
import app.lever.mobile.model.MasterPadFilter
import app.lever.mobile.model.MasterPadItemKind
import app.lever.mobile.model.MasterPadItemStatus
import app.lever.mobile.model.MasterPadProjector
import app.lever.mobile.model.PeerHistory
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MasterPadProjectorTest {

    @Test
    fun projectsTopicsDelegationsApprovalsAndAvatarLeads() {
        val indexRecords = listOf(
            ArchiveRecord(
                kind = "agent",
                id = "agent-fe",
                title = "Frontend Architect",
                avatarSpec = AvatarSpec(kind = "monogram", value = "FE", color = "gradient-coast"),
            ),
            ArchiveRecord(
                kind = "agent",
                id = "agent-be",
                title = "Backend Stability",
                avatarSpec = AvatarSpec(kind = "monogram", value = "BE", color = "gradient-coral"),
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-live",
                chatId = "master-chat",
                agentId = "master-agent",
                type = "topic",
                title = "Debug offline sync",
                activeStatus = "running",
                messageAt = "2026-12-21T08:00:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-unread-done",
                chatId = "master-chat",
                agentId = "master-agent",
                type = "topic",
                title = "Weekly PR risk summary",
                preview = "Found 2 CI timeout risks",
                unreadSequence = 5L,
                readSequence = 2L,
                finishedAt = "2026-12-21T07:55:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-bg-idle",
                chatId = "master-chat",
                agentId = "master-agent",
                type = "topic",
                title = "Quiet background topic",
                backgroundOnly = true,
                finishedAt = "2026-12-21T07:50:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-read-done",
                chatId = "master-chat",
                agentId = "master-agent",
                type = "topic",
                title = "Morning triage",
                unreadSequence = 3L,
                readSequence = 3L,
                finishedAt = "2026-12-21T07:00:00Z",
            ),
        )

        val overviewRequests = listOf(
            ArchiveRecord(
                kind = "request",
                id = "req-be-1",
                chatId = "be-chat",
                sessionId = "be-sess",
                runId = "be-run-2",
                type = "approval",
                status = "pending",
                title = "Run integration tests",
            ),
        )

        val delegations = ChatDelegationsSpec(
            outgoing = mapOf(
                "parent-run-1" to listOf(
                    // Older turn should be superseded by turn 2
                    DelegationTargetSpec(
                        delegationId = "del-be",
                        turn = 1,
                        status = "running",
                        chatId = "be-chat",
                        sessionId = "be-sess",
                        runId = "be-run-1",
                        agentId = "agent-be",
                        title = "PR #418 verification",
                    ),
                    DelegationTargetSpec(
                        delegationId = "del-be",
                        turn = 2,
                        status = "waiting_user",
                        chatId = "be-chat",
                        sessionId = "be-sess",
                        runId = "be-run-2",
                        agentId = "agent-be",
                        title = "PR #418 verification",
                    ),
                    DelegationTargetSpec(
                        delegationId = "del-fe",
                        turn = 1,
                        status = "running",
                        chatId = "fe-chat",
                        sessionId = "fe-sess",
                        runId = "fe-run-1",
                        agentId = "agent-fe",
                        title = "Audit dual-platform UX",
                    ),
                    DelegationTargetSpec(
                        delegationId = "del-sub",
                        subagent = true,
                        turn = 1,
                        status = "running",
                        chatId = "master-chat",
                        sessionId = "sub-sess",
                        runId = "sub-run-1",
                        agentId = "master-agent",
                        model = "claude-sonnet-4",
                        title = "Inspect SwiftUI diff",
                    ),
                    // Background topic already listed in topicRecords must not be duplicated
                    DelegationTargetSpec(
                        delegationId = "topic-live",
                        topic = true,
                        status = "running",
                        chatId = "master-chat",
                        sessionId = "topic-live",
                        runId = "topic-run-1",
                        agentId = "master-agent",
                        title = "Debug offline sync",
                    ),
                ),
            ),
        )

        val summary = MasterPadProjector.project(
            deviceId = "dev-1",
            agentId = "master-agent",
            masterChatId = "master-chat",
            masterIsPrivate = false,
            indexRecords = indexRecords,
            overviewRequests = overviewRequests,
            delegations = delegations,
            localReadCursors = emptyMap(),
        )

        assertTrue(summary.hasLive)
        assertTrue(summary.hasWaiting)
        assertTrue(summary.hasUnreadDone)
        assertTrue(summary.hasTelemetry)

        assertEquals(1, summary.activeTopics.size)
        assertEquals(3, summary.activeDelegations.size)
        assertEquals(1, summary.waitingItems.size)
        assertEquals(1, summary.unreadDoneItems.size)
        assertEquals(1, summary.recentReadDoneItems.size)
        assertEquals(5, summary.visibleCount)

        // Waiting approval sorts first
        val first = summary.activeItems.first()
        assertEquals(MasterPadItemStatus.WAITING, first.status)
        assertEquals(MasterPadDetailStatus.APPROVAL, first.detailStatus)
        assertNotNull(first.directApprovalRequest)
        assertTrue(first.canDirectApprove)

        // Avatar leads capped at 2 distinct active delegation leads
        assertEquals(2, summary.avatarLeads.size)

        // Filter tabs split cleanly
        assertEquals(2, summary.filteredVisible(MasterPadFilter.TOPIC).size)
        assertEquals(3, summary.filteredVisible(MasterPadFilter.DELEGATION).size)
        assertFalse(summary.visibleItems.any { it.sessionId == "topic-bg-idle" })
    }

    @Test
    fun remoteDelegationPendingApprovalIsDirectlyApprovable() {
        val delegations = ChatDelegationsSpec(
            outgoing = mapOf(
                "parent-run-1" to listOf(
                    DelegationTargetSpec(
                        remoteRowId = "rem-row-9",
                        deviceId = "cloud-devbox",
                        deviceName = "Cloud Devbox",
                        status = "waiting_user",
                        chatId = "remote-chat",
                        sessionId = "remote-sess",
                        runId = "remote-run",
                        agentId = "remote-be",
                        agentName = "Backend",
                        title = "Deploy PPE lane",
                        remoteRequests = listOf(
                            PeerHistory.Request(
                                id = "rem-req-1",
                                sessionId = "remote-sess",
                                chatId = "remote-chat",
                                runId = "remote-run",
                                kind = "approval",
                                status = "pending",
                                title = "Allow deploy-ppe",
                            ),
                        ),
                    ),
                ),
            ),
        )

        val summary = MasterPadProjector.project(
            deviceId = "dev-1",
            agentId = "master-agent",
            masterChatId = "master-chat",
            masterIsPrivate = false,
            indexRecords = emptyList(),
            overviewRequests = emptyList(),
            delegations = delegations,
            localReadCursors = emptyMap(),
        )

        assertEquals(1, summary.waitingItems.size)
        val item = summary.waitingItems.single()
        assertEquals(MasterPadItemKind.DELEGATION, item.kind)
        assertTrue(item.isRemoteApproval)
        assertEquals("rem-row-9", item.remoteRowId)
        assertEquals("Cloud Devbox", item.remoteDeviceName)
        assertTrue(item.canDirectApprove)
    }

    @Test
    fun idleMasterProducesZeroTelemetry() {
        val summary = MasterPadProjector.project(
            deviceId = "dev-1",
            agentId = "master-agent",
            masterChatId = "master-chat",
            masterIsPrivate = false,
            indexRecords = emptyList(),
            overviewRequests = emptyList(),
            delegations = null,
            localReadCursors = emptyMap(),
        )
        assertFalse(summary.hasLive)
        assertFalse(summary.hasWaiting)
        assertFalse(summary.hasUnreadDone)
        assertFalse(summary.hasTelemetry)
        assertEquals(0, summary.visibleCount)
    }
}
