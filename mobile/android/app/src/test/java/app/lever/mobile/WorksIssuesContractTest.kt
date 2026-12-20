package app.lever.mobile

import app.lever.mobile.model.*
import app.lever.mobile.store.WorksIssueApi
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class WorksIssuesContractTest {

    @Test
    fun decodesSlimWorksSnapshotWithIssuesAndNoteTaskStats() {
        val raw = """
            {
              "issues": [
                {
                  "id": "11111111-1111-1111-1111-111111111111",
                  "sourceKind": "external",
                  "source": "github",
                  "sourceName": "GitHub",
                  "externalRef": "#42",
                  "title": "Fix Android board sync",
                  "localNote": "Verify offline outbox too",
                  "project": "lever",
                  "status": "todo",
                  "boardStatus": "todo",
                  "priority": "urgent",
                  "assigneeAgentId": "agent-1",
                  "done": false,
                  "createdAt": "2026-12-10T01:00:00Z",
                  "updatedAt": "2026-12-10T02:00:00Z"
                }
              ],
              "notes": [
                {
                  "id": "22222222-2222-2222-2222-222222222222",
                  "title": "Weekly plan",
                  "state": "active",
                  "taskStats": { "total": 5, "done": 2, "running": 1, "attention": 0, "review": 0 }
                }
              ],
              "views": [],
              "sources": [],
              "reminderSettings": { "defaultRemindOffsets": [30], "allDayReminderTime": "09:00" }
            }
        """.trimIndent()

        val snap = LeverJson.decodeFromString(WorksSnapshot.serializer(), raw)
        assertEquals(1, snap.issues.size)
        assertEquals(1, snap.notes.size)
        assertEquals(5, snap.notes[0].taskStats?.total)
        assertEquals(2, snap.notes[0].taskStats?.done)
        assertTrue(snap.notes[0].taskStats?.hasActiveWork == true)

        val projected = WorksIssueApi.projectUnifiedTasks(
            worksByDevice = mapOf("dev-1" to snap),
            deviceNames = mapOf("dev-1" to "MacBook"),
        )
        assertEquals(1, projected.size)
        val item = projected[0]
        assertEquals("external", item.sourceKind)
        assertEquals("urgent", item.priority)
        assertEquals("agent-1", item.assigneeAgentId)
        assertEquals("Verify offline outbox too", item.localNote)
        assertEquals("#42", item.externalRef)
        assertEquals("todo", item.boardStatus)
        assertFalse(item.isCompletedOrClosed)
    }

    @Test
    fun projectsOnlyPromotedIssuesAndPreservesArchivedAndQueueState() {
        val snap = WorksSnapshot(
            issues = listOf(
                Issue(
                    id = "i-done",
                    sourceKind = "manual",
                    title = "Done item",
                    status = "done",
                    boardStatus = "done",
                    done = true,
                    createdAt = "2026-12-10T01:00:00Z",
                    updatedAt = "2026-12-10T01:00:00Z",
                ),
                Issue(
                    id = "i-archived",
                    sourceKind = "external",
                    title = "Archived external",
                    status = "todo",
                    boardStatus = "archived",
                    archived = true,
                    done = false,
                    createdAt = "2026-12-10T03:00:00Z",
                    updatedAt = "2026-12-10T03:00:00Z",
                ),
                Issue(
                    id = "i-running",
                    sourceKind = "note",
                    noteId = "n-1",
                    title = "Promoted note task",
                    status = "in_progress",
                    boardStatus = "running",
                    priority = "high",
                    assigneeAgentId = "agent-2",
                    execution = TaskExecution(
                        taskId = "i-running",
                        agentId = "agent-2",
                        chatId = "chat-1",
                        sessionId = "sess-1",
                        runId = "run-1",
                        status = "running",
                    ),
                    done = false,
                    createdAt = "2026-12-10T02:00:00Z",
                    updatedAt = "2026-12-10T02:00:00Z",
                ),
            ),
            notes = listOf(
                TaskNoteSummary(
                    id = "n-2",
                    title = "Scratchpad with unpromoted todos",
                    taskStats = NoteTaskStats(total = 20, done = 0),
                ),
            ),
        )

        val projected = WorksIssueApi.projectUnifiedTasks(
            worksByDevice = mapOf("dev-1" to snap),
            deviceNames = mapOf("dev-1" to "Mac"),
        )
        // Unpromoted note tasks in n-2 never flood the board.
        assertEquals(3, projected.size)
        // Active running task sorts first ahead of done/archived items.
        assertEquals("i-running", projected[0].taskId)
        assertTrue(projected[0].isActiveExecution)
        assertEquals("agent-2", projected[0].assigneeAgentId)
        assertEquals("n-1", projected[0].noteId)

        val archived = projected.first { it.taskId == "i-archived" }
        assertTrue(archived.isArchived)
        assertTrue(archived.isCompletedOrClosed)
    }

    @Test
    fun createIssuePriorityAndPayloadsMatchUnifiedBackendContract() {
        assertFalse(WorksIssueApi.priorityChoices.any { it.first == "normal" })
        assertEquals("", WorksIssueApi.normalizePriority("normal"))
        assertEquals("urgent", WorksIssueApi.normalizePriority("URGENT"))
        assertEquals("medium", WorksIssueApi.normalizePriority("medium"))

        val createNormal = WorksIssueApi.buildCreateIssuePayload(
            id = "aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
            title = "  Ship unified issues  ",
            body = "Details",
            localNote = "Local hint",
            project = "lever",
            priority = "normal",
            assigneeAgentId = "agent-1",
        )
        assertEquals("/tasks/issues", WorksIssueApi.issuesPath())
        assertEquals("aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa", createNormal["id"]?.jsonPrimitive?.content)
        assertEquals("Ship unified issues", createNormal["title"]?.jsonPrimitive?.content)
        assertEquals("Local hint", createNormal["localNote"]?.jsonPrimitive?.content)
        assertNull(createNormal["priority"])

        val createHigh = WorksIssueApi.buildCreateIssuePayload(
            id = "bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
            title = "Urgent fix",
            priority = "high",
        )
        assertEquals("high", createHigh["priority"]?.jsonPrimitive?.content)
    }

    @Test
    fun toggleDoneSnoozeDeleteAndDispatchUseUnifiedIssueEndpoints() {
        val issueId = "cccccccc-cccc-cccc-cccc-cccccccccccc"
        assertEquals("/tasks/issues/$issueId", WorksIssueApi.issuePath(issueId))
        assertEquals(
            "/api/nodes/dev-1/tasks/issues/$issueId/dispatch",
            WorksIssueApi.issueDispatchPath("dev-1", issueId),
        )
        assertEquals(
            "/tasks/issues/$issueId/remind-snooze",
            WorksIssueApi.issueRemindSnoozePath(issueId),
        )

        val donePayload = WorksIssueApi.buildToggleDonePayload(true)
        assertTrue(donePayload["done"]?.jsonPrimitive?.boolean == true)
        assertNull(donePayload["closed"])

        val snoozeUntil = 1_800_000_000_000L
        val snoozePayload = WorksIssueApi.buildSnoozePayload(snoozeUntil)
        assertEquals(snoozeUntil, snoozePayload["snoozedUntil"]?.jsonPrimitive?.long)
        assertNull(snoozePayload["dueAt"])

        val deadlinePayload = WorksIssueApi.buildUpdateIssuePayload(deadlineDueAt = snoozeUntil)
        assertEquals(snoozeUntil, deadlinePayload["deadline"]?.jsonObject?.get("dueAt")?.jsonPrimitive?.long)

        val dispatchPayload = WorksIssueApi.buildDispatchPayload(
            commandId = "dddddddd-dddd-dddd-dddd-dddddddddddd",
            agentId = "agent-9",
            mode = "plan",
        )
        assertEquals("dddddddd-dddd-dddd-dddd-dddddddddddd", dispatchPayload["commandId"]?.jsonPrimitive?.content)
        assertEquals("agent-9", dispatchPayload["agentId"]?.jsonPrimitive?.content)
        assertEquals("plan", dispatchPayload["mode"]?.jsonPrimitive?.content)
        assertNull(dispatchPayload["immediate"])
        assertNull(dispatchPayload["taskId"])
    }

    @Test
    fun permanentClientErrorClassificationAvoidsInfinite4xxRetry() {
        assertTrue(WorksIssueApi.isPermanentClientError(400))
        assertTrue(WorksIssueApi.isPermanentClientError(404))
        assertTrue(WorksIssueApi.isPermanentClientError(405))
        assertTrue(WorksIssueApi.isPermanentClientError(409))
        assertTrue(WorksIssueApi.isPermanentClientError(422))
        assertFalse(WorksIssueApi.isPermanentClientError(408))
        assertFalse(WorksIssueApi.isPermanentClientError(429))
        assertFalse(WorksIssueApi.isPermanentClientError(500))
        assertFalse(WorksIssueApi.isPermanentClientError(503))
    }
}
