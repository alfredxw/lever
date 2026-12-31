package app.lever.mobile

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.DeviceInfo
import app.lever.mobile.model.LeverJson
import app.lever.mobile.model.PeerHistory
import app.lever.mobile.model.PeerNodeInfo
import app.lever.mobile.model.RunBackgroundTask
import app.lever.mobile.model.RunItem
import app.lever.mobile.store.LiveTextProgress
import app.lever.mobile.ui.chat.backgroundTaskKindLabel
import app.lever.mobile.ui.chat.backgroundTaskSummaryTitle
import app.lever.mobile.ui.chat.canStopBackgroundWaiting
import app.lever.mobile.ui.chat.earliestBackgroundTaskStart
import app.lever.mobile.ui.chat.formatBackgroundTaskElapsed
import app.lever.mobile.ui.chat.quietDurationLabel
import kotlinx.serialization.decodeFromString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

class BackgroundTasksTest {

    @Test
    fun peerHistoryRunDecodesBackgroundTasksAndOutcomeIntoArchiveRecord() {
        val raw = """
            {
              "id": "run-bg-1",
              "chatId": "chat-1",
              "sessionId": "sess-1",
              "status": "running",
              "input": "run tests in background",
              "canFinishWaiting": true,
              "backgroundOutcome": "",
              "backgroundTasks": [
                {
                  "id": "bg-1",
                  "kind": "command",
                  "title": "go test ./...",
                  "command": "go test -race ./...",
                  "status": "running",
                  "startedAt": "2026-12-30T10:00:00Z",
                  "outputPreview": "ok lever/internal/app",
                  "canStop": true,
                  "autoCallback": true
                },
                {
                  "id": "bg-2",
                  "kind": "subagent",
                  "title": "Audit security",
                  "status": "quiet",
                  "startedAt": "2026-12-30T09:58:00Z",
                  "silentSince": "2026-12-30T10:01:00Z",
                  "redirectTarget": "/tmp/audit.log"
                },
                {
                  "id": "bg-3",
                  "kind": "schedule",
                  "title": "Done task",
                  "status": "completed"
                }
              ]
            }
        """.trimIndent()

        val peerRun = LeverJson.decodeFromString<PeerHistory.Run>(raw)
        val rec = peerRun.toRecord()

        assertEquals(true, rec.canFinishWaiting)
        assertEquals(3, rec.backgroundTasks?.size)
        assertEquals(2, rec.activeBackgroundTasks.size)
        assertTrue(rec.isBackgroundWaiting)
        assertTrue(rec.hasQuietBackgroundTask)
        assertEquals("go test -race ./...", rec.activeBackgroundTasks[0].command)
        assertEquals("/tmp/audit.log", rec.activeBackgroundTasks[1].redirectTarget)
    }

    @Test
    fun legacyArchiveRecordWithoutBackgroundFieldsDecodesSafely() {
        val raw = """{"kind":"run","id":"run-legacy","status":"running"}"""
        val rec = LeverJson.decodeFromString<ArchiveRecord>(raw)

        assertNull(rec.canFinishWaiting)
        assertNull(rec.backgroundTasks)
        assertNull(rec.backgroundOutcome)
        assertTrue(rec.activeBackgroundTasks.isEmpty())
        assertFalse(rec.isBackgroundWaiting)
        assertFalse(rec.hasQuietBackgroundTask)
    }

    @Test
    fun isBackgroundWaitingRequiresActiveRunStatusAndActiveTask() {
        val activeTask = RunBackgroundTask(id = "t1", title = "Build", status = "running")
        val doneTask = RunBackgroundTask(id = "t2", title = "Done", status = "completed")

        assertTrue(
            ArchiveRecord(kind = "run", id = "r1", status = "running", backgroundTasks = listOf(activeTask)).isBackgroundWaiting,
        )
        assertTrue(
            ArchiveRecord(kind = "run", id = "r2", status = "waiting_user", backgroundTasks = listOf(activeTask)).isBackgroundWaiting,
        )
        assertFalse(
            ArchiveRecord(kind = "run", id = "r3", status = "completed", backgroundTasks = listOf(activeTask), backgroundOutcome = "completed").isBackgroundWaiting,
        )
        assertFalse(
            ArchiveRecord(kind = "run", id = "r4", status = "running", backgroundTasks = listOf(doneTask)).isBackgroundWaiting,
        )
        assertFalse(
            ArchiveRecord(kind = "session", id = "s1", status = "running", backgroundTasks = listOf(activeTask)).isBackgroundWaiting,
        )
    }

    @Test
    fun preserveActiveRunProgressRetainsIncomingBackgroundMetadata() {
        val existing = ArchiveRecord(
            kind = "run",
            id = "run-1",
            status = "running",
            items = listOf(RunItem(id = "i1", kind = "text", status = "running", text = "Hello world streaming")),
            canFinishWaiting = false,
            backgroundTasks = emptyList(),
        )
        val incoming = ArchiveRecord(
            kind = "run",
            id = "run-1",
            status = "running",
            items = listOf(RunItem(id = "i1", kind = "text", status = "running", text = "Hello")),
            canFinishWaiting = true,
            backgroundTasks = listOf(
                RunBackgroundTask(id = "bg-1", title = "gradle build", status = "quiet", silentSince = "2026-12-30T10:00:00Z"),
            ),
        )

        val merged = LiveTextProgress.preserveActiveRunProgress(existing, incoming)
        assertEquals("Hello world streaming", merged.items?.firstOrNull()?.text)
        assertEquals(true, merged.canFinishWaiting)
        assertEquals(1, merged.activeBackgroundTasks.size)
        assertTrue(merged.hasQuietBackgroundTask)
    }

    @Test
    fun canStopBackgroundWaitingEnforcesDeviceAndReadOnlyGuards() {
        val waitingRun = ArchiveRecord(
            kind = "run",
            id = "r1",
            status = "running",
            canFinishWaiting = true,
            backgroundTasks = listOf(RunBackgroundTask(id = "b1", title = "cmd", status = "running")),
        )
        val onlineDevice = DeviceInfo(id = "dev-1", online = true)

        assertTrue(canStopBackgroundWaiting(waitingRun, onlineDevice))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice, readOnly = true))
        assertFalse(canStopBackgroundWaiting(waitingRun.copy(canFinishWaiting = false), onlineDevice))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice.copy(online = false)))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice.copy(revoked = true)))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice.copy(draining = true)))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice.copy(node = PeerNodeInfo(draining = true))))
        assertFalse(canStopBackgroundWaiting(waitingRun, onlineDevice.copy(node = PeerNodeInfo(readOnlyFs = true))))
        assertFalse(canStopBackgroundWaiting(waitingRun, null))
    }

    @Test
    fun formattingHelpersProduceAccurateElapsedSummaryAndQuietLabels() {
        val run = ArchiveRecord(
            kind = "run",
            id = "r1",
            status = "running",
            startedAt = "2026-12-30T10:00:00Z",
        )
        val tasks = listOf(
            RunBackgroundTask(id = "b1", title = "Later", status = "running", startedAt = "2026-12-30T10:02:00Z"),
            RunBackgroundTask(id = "b2", title = "Earlier", status = "quiet", startedAt = "2026-12-30T09:59:30Z", silentSince = "2026-12-30T10:03:00Z"),
        )

        val earliest = earliestBackgroundTaskStart(run, tasks)
        assertEquals(Instant.parse("2026-12-30T09:59:30Z"), earliest)

        assertEquals("45s", formatBackgroundTaskElapsed(Instant.parse("2026-12-30T10:00:00Z"), Instant.parse("2026-12-30T10:00:45Z")))
        assertEquals("2m 15s", formatBackgroundTaskElapsed(Instant.parse("2026-12-30T10:00:00Z"), Instant.parse("2026-12-30T10:02:15Z")))
        assertEquals("1h 5m", formatBackgroundTaskElapsed(Instant.parse("2026-12-30T10:00:00Z"), Instant.parse("2026-12-30T11:05:30Z")))
        assertEquals("", formatBackgroundTaskElapsed(null, Instant.parse("2026-12-30T10:00:00Z")))

        assertEquals("Single Build", backgroundTaskSummaryTitle(listOf(RunBackgroundTask(id = "b1", title = "  Single Build  ", status = "running"))))
        assertTrue(backgroundTaskSummaryTitle(tasks).contains("2"))

        assertNotNull(backgroundTaskKindLabel("command"))
        assertNotNull(backgroundTaskKindLabel("subagent"))
        assertNotNull(backgroundTaskKindLabel("schedule"))
        assertNotNull(backgroundTaskKindLabel("monitor"))

        val quietOneMin = quietDurationLabel("2026-12-30T10:03:40Z", Instant.parse("2026-12-30T10:04:00Z"))
        assertNotNull(quietOneMin)
        assertTrue(quietOneMin!!.contains("1"))

        val quietFiveMin = quietDurationLabel("2026-12-30T10:00:00Z", Instant.parse("2026-12-30T10:05:30Z"))
        assertNotNull(quietFiveMin)
        assertTrue(quietFiveMin!!.contains("5"))

        assertNull(quietDurationLabel(null, Instant.parse("2026-12-30T10:05:30Z")))
    }
}
