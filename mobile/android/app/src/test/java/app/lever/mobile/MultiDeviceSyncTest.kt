package app.lever.mobile

import app.lever.mobile.core.NetworkSnapshot
import app.lever.mobile.core.NetworkTransition
import app.lever.mobile.core.NetworkTransitionTracker
import app.lever.mobile.core.push.DeadlineReminderScheduler
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.LeverStoreProjections
import app.lever.mobile.store.LiveTextProgress
import app.lever.mobile.store.nextSyncBatch
import app.lever.mobile.store.WorksStore
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.LocalDate
import java.time.ZoneId

class MultiDeviceSyncTest {
    @Test
    fun cachedTopicRetainsProtectionAndSyncSequence() {
        val topic = ArchiveRecord(kind = "session", id = "a", protectedAttention = true, syncSeq = 8L)
        val encoded = LeverJson.encodeToString(ArchiveRecord.serializer(), topic)
        val restored = LeverJson.decodeFromString(ArchiveRecord.serializer(), encoded)
        assertEquals(true, restored.protectedAttention)
        assertEquals(8L, restored.syncSeq)
    }

    @Test
    fun offlineAckCannotSkipAnEarlierQueuedClear() {
        val queued = SyncOutboxMutation(1L, "host", "clear:a", "clear", "a", sequence = 12L, state = "dropbox", updatedAt = 100.0)
        val pending = SyncOutboxMutation(2L, "host", "pin:b", "pin", "b", pinnedAt = 20L)
        assertTrue(listOf(queued).nextSyncBatch(false, 129.9).isEmpty())
        assertEquals(listOf(queued), listOf(queued).nextSyncBatch(false, 130.0))
        assertEquals(listOf(queued), listOf(queued).nextSyncBatch(true, 101.0))
        val queue = listOf(queued, pending)
        assertEquals(queue, queue.nextSyncBatch(false, 101.0))
        val backlog = (1L..201L).map { queued.copy(id = it) } + pending.copy(id = 202L)
        assertTrue(backlog.nextSyncBatch(false, 101.0).isEmpty())
        assertEquals(backlog.take(200), backlog.nextSyncBatch(true, 101.0))
    }


    // MARK: - 1. Pagination (Topic, Main Chat entries + reachedStart, All-Sessions)

    @Test
    fun topicTailAndOlderPaginationDeriveHasMoreFromNextBefore() {
        val runs = listOf(
            ArchiveRecord(kind = "run", id = "r12", sessionId = "topic-1", status = "completed", sequence = 12L),
            ArchiveRecord(kind = "run", id = "r13", sessionId = "topic-1", status = "completed", sequence = 13L),
        )
        // Host GET /sessions/{id}/runs returns nextBefore (no hasMore field).
        val tailPage = PeerHistory(nextBefore = 12L, hasMore = null)
        val tail = LeverStore.computeTopicTailPagination(
            page = tailPage,
            incomingRecords = runs,
            topicId = "topic-1",
            wasInitialTail = true,
            afterSeq = 0L,
            currentHasMore = null,
            currentNextBefore = null,
        )
        assertTrue(tail.hasMore)
        assertEquals(12L, tail.nextBefore)

        // Older page with nextBefore = 5 continues pagination.
        val older1 = LeverStore.computeTopicOlderPagination(
            page = PeerHistory(nextBefore = 5L),
            incomingRecords = listOf(
                ArchiveRecord(kind = "run", id = "r5", sessionId = "topic-1", status = "completed", sequence = 5L),
            ),
            topicId = "topic-1",
            before = 12L,
        )
        assertTrue(older1.hasMore)
        assertEquals(5L, older1.nextBefore)

        // Older page with nextBefore = 0 terminates pagination.
        val older2 = LeverStore.computeTopicOlderPagination(
            page = PeerHistory(nextBefore = 0L),
            incomingRecords = listOf(
                ArchiveRecord(kind = "run", id = "r1", sessionId = "topic-1", status = "completed", sequence = 1L),
            ),
            topicId = "topic-1",
            before = 5L,
        )
        assertFalse(older2.hasMore)
        assertNull(older2.nextBefore)

        // Subsequent tail delta after reaching start does not re-enable hasMore.
        val tailAfterReachedStart = LeverStore.computeTopicTailPagination(
            page = PeerHistory(nextBefore = 14L),
            incomingRecords = listOf(
                ArchiveRecord(kind = "run", id = "r14", sessionId = "topic-1", status = "completed", sequence = 14L),
            ),
            topicId = "topic-1",
            wasInitialTail = false,
            afterSeq = 13L,
            currentHasMore = false,
            currentNextBefore = null,
        )
        assertFalse(tailAfterReachedStart.hasMore)
        assertNull(tailAfterReachedStart.nextBefore)
    }

    @Test
    fun mainChatDecodesEntriesMinSequenceAndPreservesReachedStart() {
        val rawJson = """
            {
              "hasMore": true,
              "entries": [
                {"sequence": 15, "kind": "topic"},
                {"sequence": 20, "kind": "run"},
                {"sequence": 25, "kind": "comparison", "comparisonId": "cmp-1"}
              ]
            }
        """.trimIndent()
        val decoded = LeverJson.decodeFromString(PeerHistory.serializer(), rawJson)
        assertEquals(15L, decoded.minEntrySequence)

        val mainRuns = listOf(
            ArchiveRecord(kind = "run", id = "r20", sessionId = "main-1", status = "completed", sequence = 20L),
        )
        val initialTail = LeverStore.computeMainTailPagination(
            page = decoded,
            incomingRecords = mainRuns,
            mainSessionId = "main-1",
            wasInitialTail = true,
            afterSeq = 0L,
            currentHasMore = null,
            currentNextBefore = null,
            reachedStart = false,
        )
        assertTrue(initialTail.hasMore)
        assertEquals(15L, initialTail.nextBefore)

        // Older page hits the beginning of history (hasMore = false).
        val reachedStartPage = LeverStore.computeMainOlderPagination(
            page = PeerHistory(
                hasMore = false,
                entries = listOf(ChatTimelineEntry(sequence = 1L, kind = "run")),
            ),
            incomingRecords = listOf(
                ArchiveRecord(kind = "run", id = "r1", sessionId = "main-1", status = "completed", sequence = 1L),
            ),
            mainSessionId = "main-1",
            before = 15L,
        )
        assertFalse(reachedStartPage.hasMore)
        assertNull(reachedStartPage.nextBefore)

        // Subsequent tail delta refresh MUST NOT overwrite hasMore back to true once reachedStart == true.
        val tailDeltaAfterStart = LeverStore.computeMainTailPagination(
            page = PeerHistory(
                hasMore = true,
                entries = listOf(ChatTimelineEntry(sequence = 26L, kind = "run")),
            ),
            incomingRecords = listOf(
                ArchiveRecord(kind = "run", id = "r26", sessionId = "main-1", status = "completed", sequence = 26L),
            ),
            mainSessionId = "main-1",
            wasInitialTail = false,
            afterSeq = 25L,
            currentHasMore = false,
            currentNextBefore = null,
            reachedStart = true,
        )
        assertFalse(tailDeltaAfterStart.hasMore)
        assertNull(tailDeltaAfterStart.nextBefore)
    }

    // MARK: - 2. Delta After Sequence Cross-Session Isolation & Unsettled Runs

    @Test
    fun computeDeltaAfterSequenceIsolatesMainChatFromTopicRuns() {
        // User opens a topic before ever opening Main Chat -> chatRecordsByKey only has topic records.
        val topicOnlyRecords = listOf(
            ArchiveRecord(kind = "session", id = "topic-1", chatId = "chat-1", type = "topic"),
            ArchiveRecord(
                kind = "run",
                id = "r50",
                chatId = "chat-1",
                sessionId = "topic-1",
                status = "completed",
                sequence = 50L,
                items = listOf(RunItem(id = "i1", kind = "text", text = "Topic reply")),
            ),
        )
        val expectedMain = listOf(
            ArchiveRecord(kind = "session", id = "main-1", chatId = "chat-1", type = "main", unreadSequence = 10L),
        )
        // Must return 0L (full main tail fetch), NEVER 50L from the topic!
        assertEquals(
            0L,
            LeverStore.computeDeltaAfterSequence(topicOnlyRecords, sessionId = null, expectedSessions = expectedMain),
        )
        // Even without expectedSessions, topic runs must be ignored for main chat.
        assertEquals(
            0L,
            LeverStore.computeDeltaAfterSequence(topicOnlyRecords, sessionId = null, expectedSessions = emptyList()),
        )
        // For the topic itself, sequence 50L is valid.
        assertEquals(
            50L,
            LeverStore.computeDeltaAfterSequence(topicOnlyRecords, sessionId = "topic-1", expectedSessions = emptyList()),
        )
    }

    @Test
    fun computeDeltaAfterSequenceRewindsForUnsettledRunsAndExpectedSessionGaps() {
        val settledRun = ArchiveRecord(
            kind = "run",
            id = "r10",
            sessionId = "main-1",
            status = "completed",
            sequence = 10L,
            unreadSequence = 10L,
            finishedAt = "2026-12-22T10:00:00Z",
            items = listOf(RunItem(id = "i1", kind = "text", text = "Done")),
        )
        val unverifiableRun = ArchiveRecord(
            kind = "run",
            id = "r12",
            sessionId = "main-1",
            status = "unverifiable",
            sequence = 12L,
            items = listOf(RunItem(id = "i2", kind = "text", text = "Partial")),
        )
        val emptyCompletedRun = ArchiveRecord(
            kind = "run",
            id = "r11",
            sessionId = "main-1",
            status = "completed",
            sequence = 11L,
            items = emptyList(),
            stepCount = 0,
        )
        val mainSess = ArchiveRecord(
            kind = "session",
            id = "main-1",
            type = "main",
            unreadSequence = 10L,
            finishedAt = "2026-12-22T10:00:00Z",
        )

        // Unverifiable run rewinds to oldest unsettled - 1 = 11.
        assertEquals(
            11L,
            LeverStore.computeDeltaAfterSequence(listOf(mainSess, settledRun, unverifiableRun), sessionId = null),
        )
        // waiting_user / cancelling / unknown runs with populated items must also be treated as unsettled.
        for (activeStatus in listOf("waiting_user", "cancelling", "unknown")) {
            val activeRun = ArchiveRecord(
                kind = "run",
                id = "r-$activeStatus",
                sessionId = "main-1",
                status = activeStatus,
                sequence = 12L,
                stepCount = 1,
                items = listOf(RunItem(id = "i-$activeStatus", kind = "text", text = "In progress")),
            )
            assertTrue("expected $activeStatus to be unsettled", LeverStore.isUnsettledRunForDelta(activeRun))
            assertEquals(
                11L,
                LeverStore.computeDeltaAfterSequence(listOf(mainSess, settledRun, activeRun), sessionId = null),
            )
        }
        // Automatic idle resets and already-undone resets cannot be undone.
        assertTrue(ContextReset(id = "r1", trigger = "manual").canBeUndone)
        assertFalse(ContextReset(id = "r2", trigger = "idle").canBeUndone)
        assertFalse(ContextReset(id = "r3", trigger = "manual", undoneAt = "2026-12-22T10:00:00Z").canBeUndone)
        // Non-cancelled run with empty items/error/stepCount rewinds to 10.
        assertEquals(
            10L,
            LeverStore.computeDeltaAfterSequence(listOf(mainSess, settledRun, emptyCompletedRun), sessionId = null),
        )
        // Expected session unreadSequence gap returns 0L.
        assertEquals(
            0L,
            LeverStore.computeDeltaAfterSequence(
                existing = listOf(mainSess, settledRun),
                sessionId = null,
                expectedSessions = listOf(mainSess.copy(unreadSequence = 15L)),
            ),
        )
        // Expected session finishedAt gap returns 0L.
        assertEquals(
            0L,
            LeverStore.computeDeltaAfterSequence(
                existing = listOf(mainSess, settledRun),
                sessionId = null,
                expectedSessions = listOf(mainSess.copy(finishedAt = "2026-12-22T10:05:00Z")),
            ),
        )
        // Caught up session uses max cached sequence = 10L.
        assertEquals(
            10L,
            LeverStore.computeDeltaAfterSequence(
                existing = listOf(mainSess, settledRun),
                sessionId = null,
                expectedSessions = listOf(mainSess),
            ),
        )
    }

    // MARK: - 3. Go omitempty, mergeSessionRecord & buildAgentSessionsSnapshot

    @Test
    fun mergeSessionRecordAllowsClearingPinnedClearedActivePendingManualUnreadAndReadAt() {
        val existing = ArchiveRecord(
            kind = "session",
            id = "topic-1",
            agentId = "ag-1",
            chatId = "chat-1",
            type = "topic",
            title = "Topic",
            unreadSequence = 20L,
            readSequence = 18L,
            readAt = 1700000000L,
            manualUnreadSequence = 20L,
            clearedSequence = 20L,
            pinnedAt = 1700000100L,
            activeStatus = "running",
            pendingCount = 2,
            messageAt = "2026-12-22T10:00:00Z",
            updatedAt = "2026-12-22T10:00:00Z",
        )
        // Authoritative /overview response where Desktop unpinned, restored, read, and finished the run
        // (Go omitempty omits zeros -> null in Kotlin).
        val authoritativeOverview = existing.copy(
            readSequence = 20L,
            readAt = null,
            manualUnreadSequence = null,
            clearedSequence = null,
            pinnedAt = null,
            activeStatus = null,
            pendingCount = null,
            updatedAt = "2026-12-22T10:01:00Z",
        )
        val mergedOverview = LeverStore.mergeSessionRecord(existing, authoritativeOverview, preserveLiveStatus = false)
        assertNull(mergedOverview.pinnedAt)
        assertNull(mergedOverview.clearedSequence)
        assertNull(mergedOverview.manualUnreadSequence)
        assertNull(mergedOverview.readAt)
        assertNull(mergedOverview.activeStatus)
        assertNull(mergedOverview.pendingCount)
        assertEquals(20L, mergedOverview.readSequence)

        // Wire detail response (preserveLiveStatus = true) preserves activeStatus/pendingCount
        // (since /chats/{id} doesn't include them) while still clearing unpinned/restored/manualUnread.
        val mergedDetail = LeverStore.mergeSessionRecord(existing, authoritativeOverview, preserveLiveStatus = true)
        assertNull(mergedDetail.pinnedAt)
        assertNull(mergedDetail.clearedSequence)
        assertNull(mergedDetail.manualUnreadSequence)
        assertEquals("running", mergedDetail.activeStatus)
        assertEquals(2, mergedDetail.pendingCount)

        // Stale snapshot (lower unreadSequence) must NOT regress fresher fields.
        val stale = existing.copy(
            unreadSequence = 10L,
            pinnedAt = null,
            clearedSequence = null,
            activeStatus = null,
        )
        val mergedStale = LeverStore.mergeSessionRecord(existing, stale, preserveLiveStatus = false)
        assertEquals(1700000100L, mergedStale.pinnedAt)
        assertEquals(20L, mergedStale.clearedSequence)
        assertEquals("running", mergedStale.activeStatus)
    }

    // MARK: - 4. fromCache Monotonic Merge & Window Pruning

    @Test
    fun mergeRecordsDiffFromCacheNeverRegressesTerminalRunOrFresherSession() {
        val completedRun = ArchiveRecord(
            kind = "run",
            id = "run-1",
            status = "completed",
            updatedAt = "2026-12-22T10:05:00Z",
            items = listOf(RunItem(id = "i1", kind = "text", text = "Final answer")),
        )
        val staleCachedRun = ArchiveRecord(
            kind = "run",
            id = "run-1",
            status = "running",
            updatedAt = "2026-12-22T10:04:00Z",
            items = listOf(RunItem(id = "i1", kind = "text", text = "Final")),
        )
        val fresherSession = ArchiveRecord(
            kind = "session",
            id = "sess-1",
            unreadSequence = 25L,
            readSequence = 25L,
            messageAt = "2026-12-22T10:05:00Z",
        )
        val staleSessionWithOpening = ArchiveRecord(
            kind = "session",
            id = "sess-1",
            unreadSequence = 10L,
            readSequence = 5L,
            messageAt = "2026-12-22T09:00:00Z",
            opening = TopicOpening(brief = "Original brief"),
        )
        val answeredRequest = ArchiveRecord(kind = "request", id = "req-1", status = "answered")
        val stalePendingRequest = ArchiveRecord(kind = "request", id = "req-1", status = "pending")

        val diff = LeverStore.mergeRecordsDiff(
            existing = listOf(completedRun, fresherSession, answeredRequest),
            incoming = listOf(staleCachedRun, staleSessionWithOpening, stalePendingRequest),
            fromCache = true,
            isOlderPage = false,
        )
        val byId = diff.merged.associateBy { "${it.kind}:${it.id}" }
        assertEquals("completed", byId["run:run-1"]?.status)
        assertEquals(25L, byId["session:sess-1"]?.unreadSequence)
        assertEquals("Original brief", byId["session:sess-1"]?.opening?.brief)
        assertEquals("answered", byId["request:req-1"]?.status)
    }

    @Test
    fun pruneStaleRecordsInWindowRemovesDeletedRunsAndResolvedPendingRequestsOnlyInScope() {
        val rOlderOutsideWindow = ArchiveRecord(kind = "run", id = "r1", chatId = "c1", sessionId = "main-1", status = "completed", sequence = 1L)
        val rLiveInWindow = ArchiveRecord(kind = "run", id = "r2", chatId = "c1", sessionId = "main-1", status = "completed", sequence = 2L)
        val rSupersededInWindow = ArchiveRecord(kind = "run", id = "r3", chatId = "c1", sessionId = "main-1", status = "completed", sequence = 3L)
        val rStaleQueued = ArchiveRecord(kind = "run", id = "r4", chatId = "c1", sessionId = "main-1", status = "queued", sequence = 0L)
        val rOtherTopic = ArchiveRecord(kind = "run", id = "rt1", chatId = "c1", sessionId = "topic-9", status = "completed", sequence = 4L)
        val reqStalePending = ArchiveRecord(kind = "request", id = "req-old", chatId = "c1", sessionId = "main-1", status = "pending")
        val reqAnswered = ArchiveRecord(kind = "request", id = "req-done", chatId = "c1", sessionId = "main-1", status = "answered")

        val page = PeerHistory(
            hasMore = true,
            windowMinSequence = 2L,
            windowRunIds = listOf("r2"),
        )
        val pruned = LeverStore.pruneStaleRecordsInWindow(
            existing = listOf(
                rOlderOutsideWindow,
                rLiveInWindow,
                rSupersededInWindow,
                rStaleQueued,
                rOtherTopic,
                reqStalePending,
                reqAnswered,
            ),
            page = page,
            incomingRecords = listOf(rLiveInWindow),
            queuedRecords = emptyList(),
            chatId = "c1",
            mainSessionId = "main-1",
            topicId = null,
        )
        val keptIds = pruned.records.map { it.id }.toSet()
        assertTrue("r1" in keptIds) // Below windowMinSequence
        assertTrue("r2" in keptIds) // Present in windowRunIds
        assertFalse("r3" in keptIds) // Deleted/superseded in window
        assertFalse("r4" in keptIds) // Stale queued run
        assertTrue("rt1" in keptIds) // Different topic session
        assertFalse("req-old" in keptIds) // Resolved/expired pending request
        assertTrue("req-done" in keptIds) // Already answered request retained
        assertEquals(setOf("run" to "r3", "run" to "r4", "request" to "req-old"), pruned.deletedKeys.toSet())
    }

    // MARK: - 5. Streaming Regression & PendingSend Projections

    @Test
    fun preserveActiveRunProgressPreventsBackwardsTextRegression() {
        val existing = ArchiveRecord(
            kind = "run",
            id = "r1",
            status = "running",
            items = listOf(
                RunItem(id = "t1", kind = "text", status = "running", text = "Hello world, streaming more text..."),
            ),
        )
        val shorterCheckpoint = ArchiveRecord(
            kind = "run",
            id = "r1",
            status = "running",
            items = listOf(
                RunItem(id = "t1", kind = "text", status = "running", text = "Hello world"),
            ),
        )
        val preserved = LiveTextProgress.preserveActiveRunProgress(existing, shorterCheckpoint)
        assertEquals("Hello world, streaming more text...", preserved.items?.first()?.text)

        // Terminal run replaces cleanly even if formatted differently.
        val terminal = ArchiveRecord(
            kind = "run",
            id = "r1",
            status = "completed",
            items = listOf(
                RunItem(id = "t1", kind = "text", status = "completed", text = "Final trimmed text"),
            ),
        )
        val finalized = LiveTextProgress.preserveActiveRunProgress(existing, terminal)
        assertEquals("Final trimmed text", finalized.items?.first()?.text)
    }

    @Test
    fun buildTimelineSnapshotProjectsTopicReplySteerDeduplicationAndQueue() {
        val mainSess = ArchiveRecord(kind = "session", id = "main-1", agentId = "ag-1", chatId = "c1", type = "main")
        val topicSess = ArchiveRecord(kind = "session", id = "topic-1", agentId = "ag-1", chatId = "c1", type = "topic", title = "My Topic")
        val activeMainRun = ArchiveRecord(
            kind = "run",
            id = "run-active",
            agentId = "ag-1",
            chatId = "c1",
            sessionId = "main-1",
            status = "running",
            sequence = 1L,
            text = "Initial prompt",
            items = listOf(
                RunItem(id = "u1", kind = "user", message = RunItemMessage(id = "m1", input = "Steer now")),
            ),
        )
        val pendingTopicReply = PendingSend(
            localId = "p-topic",
            deviceId = "dev-1",
            agentId = "ag-1",
            chatId = "c1",
            isPrivate = false,
            text = "Reply in topic",
            mode = SendTargetMode.TopicReply("topic-1"),
        )
        val pendingSteerAlreadyEchoed = PendingSend(
            localId = "p-steer",
            deviceId = "dev-1",
            agentId = "ag-1",
            chatId = "c1",
            isPrivate = false,
            text = "Steer now",
            mode = SendTargetMode.Main,
            delivery = "steer",
            steerRunId = "run-active",
        )
        val pendingQueued = PendingSend(
            localId = "p-queue",
            deviceId = "dev-1",
            agentId = "ag-1",
            chatId = "c1",
            isPrivate = false,
            text = "Queued follow-up",
            mode = SendTargetMode.Main,
            delivery = "queue",
        )

        val snap = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "dev-1",
            chatId = "c1",
            agentId = "ag-1",
            records = listOf(mainSess, topicSess, activeMainRun),
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = listOf(pendingTopicReply, pendingSteerAlreadyEchoed, pendingQueued),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )

        // TopicReply projected onto topic-1!
        val topicSummary = snap.topics.first { it.id == "topic-1" }
        assertEquals(1, topicSummary.runs.size)
        assertEquals("Reply in topic", topicSummary.runs.first().text)

        // Steer already echoed in activeMainRun is deduplicated; Queue does NOT create a fake MainRun entry!
        val mainRunEntries = snap.entries.filterIsInstance<TimelineEntry.MainRun>()
        assertEquals(listOf("run-active"), mainRunEntries.map { it.run.id })
        assertEquals(listOf("Queued follow-up"), snap.mainQueuedRuns.map { it.text })
    }

    // MARK: - 6. Watched Session Protection

    @Test
    fun watchedSessionStaysVisibleAndUnclearable() {
        val dev = DeviceInfo(id = "dev-1", name = "Mac", role = "workstation", online = true)
        val clearedTopic = ArchiveRecord(
            kind = "session",
            id = "topic-watched",
            agentId = "ag-1",
            chatId = "c1",
            type = "topic",
            title = "Release Watch",
            unreadSequence = 10L,
            clearedSequence = 10L,
            messageAt = "2026-12-22T10:00:00Z",
        )
        val records = listOf(
            ArchiveRecord(kind = "agent", id = "ag-1", title = "Ops"),
            ArchiveRecord(kind = "chat", id = "c1", agentId = "ag-1"),
            clearedTopic,
        )
        val rows = LeverStoreProjections.buildFeedRows(
            devices = listOf(dev),
            indexByDevice = mapOf("dev-1" to records),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            sortPreference = AgentSortPreference.RECENT,
            topicSortPreference = TopicSortPreference.RECENT,
            prioritizePendingApprovals = true,
            pinnedAgentKeys = emptySet(),
            manualOrder = emptyList(),
            watchedSessionsByDevice = mapOf("dev-1" to setOf("topic-watched")),
        )
        assertEquals(1, rows.first().activeTopics.size)
        assertEquals("topic-watched", rows.first().activeTopics.first().id)
        assertTrue(rows.first().clearableMarks.isEmpty())

        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = "dev-1",
            agentId = "ag-1",
            indexRecords = records,
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            topicSortPreference = TopicSortPreference.RECENT,
            watchedSessions = setOf("topic-watched"),
        )
        assertEquals(1, drawer.activeTopics.size)
        assertTrue(drawer.clearedTopics.isEmpty())
    }

    // MARK: - 7. WorksStore Offline Overlays & Dropbox Online Grace Window

    @Test
    fun applyOptimisticWorksAndAutomationsOverlayCoverAllPendingMutations() {
        val baseSnapshot = WorksSnapshot(
            issues = listOf(
                Issue(id = "iss-1", title = "Old Title", status = "todo"),
                Issue(id = "iss-del", title = "To Delete", status = "todo"),
            ),
            notes = listOf(
                TaskNoteSummary(id = "note-1", title = "Original Note", state = "active", version = "v1"),
            ),
            views = listOf(
                TaskView(id = "view-1", name = "Old View"),
            ),
            bookmarkNoteId = "note-1",
            organization = WorksOrganizationSettings(pinnedProjectIds = listOf("p1")),
        )
        val outbox = listOf(
            WorkChange(
                id = "c1",
                deviceId = "dev-1",
                method = "POST",
                path = "/tasks/issues",
                body = buildJsonObject {
                    put("id", "iss-new")
                    put("title", "Offline Issue")
                    put("project", "Alpha")
                    put("priority", "high")
                },
            ),
            WorkChange(
                id = "c2",
                deviceId = "dev-1",
                method = "PATCH",
                path = "/tasks/issues/iss-1",
                body = buildJsonObject {
                    put("title", "Updated Title")
                    put("done", true)
                },
            ),
            WorkChange(
                id = "c3",
                deviceId = "dev-1",
                method = "DELETE",
                path = "/tasks/issues/iss-del",
            ),
            WorkChange(
                id = "c4",
                deviceId = "dev-1",
                method = "PATCH",
                path = "/tasks/notes/note-1",
                body = buildJsonObject { put("state", "archived") },
            ),
            WorkChange(
                id = "c5",
                deviceId = "dev-1",
                method = "PUT",
                path = "/tasks/notes/bookmark",
                body = buildJsonObject { put("noteId", "note-2") },
            ),
            WorkChange(
                id = "c6",
                deviceId = "dev-1",
                method = "PUT",
                path = "/tasks/views/view-1",
                body = buildJsonObject {
                    put("id", "view-1")
                    put("name", "Renamed View")
                },
            ),
            WorkChange(
                id = "c7",
                deviceId = "dev-1",
                method = "PUT",
                path = "/tasks/organization",
                body = buildJsonObject {
                    put("pinnedProjectIds", buildJsonArray { add(kotlinx.serialization.json.JsonPrimitive("p2")) })
                },
            ),
        )
        val draft = NoteDraft(
            base = TaskNote(id = "note-1", title = "Original Note", markdown = "old", version = "v1"),
            title = "Draft Title",
            project = "Beta",
            markdown = "new markdown",
            updatedAt = 2_000L,
        )

        val overlaid = WorksStore.applyOptimisticWorksOverlay(
            raw = baseSnapshot,
            deviceId = "dev-1",
            outboxChanges = outbox,
            noteDrafts = mapOf("dev-1|note-1" to draft),
        )

        assertTrue(overlaid.issues.any { it.id == "iss-new" && it.title == "Offline Issue" })
        assertTrue(overlaid.issues.none { it.id == "iss-del" })
        val patchedIssue = overlaid.issues.first { it.id == "iss-1" }
        assertEquals("Updated Title", patchedIssue.title)
        assertTrue(patchedIssue.done)
        assertEquals("done", patchedIssue.status)

        val overlaidNote = overlaid.notes.first { it.id == "note-1" }
        assertEquals("archived", overlaidNote.state)
        assertEquals("Draft Title", overlaidNote.title)
        assertEquals("Beta", overlaidNote.project)

        assertEquals("note-2", overlaid.bookmarkNoteId)
        assertEquals("Renamed View", overlaid.views.first { it.id == "view-1" }.name)
        assertEquals(listOf("p2"), overlaid.organization.pinnedProjectIds)

        val autoSnap = AutomationSnapshot(
            runs = listOf(AutomationRun(id = "ar-1", status = "completed", done = false)),
        )
        val autoOutbox = listOf(
            WorkChange(
                id = "c8",
                deviceId = "dev-1",
                method = "PATCH",
                path = "/tasks/automation-runs/ar-1",
                body = buildJsonObject { put("done", true) },
            ),
        )
        val overlaidAuto = WorksStore.applyOptimisticAutomationsOverlay(autoSnap, "dev-1", autoOutbox)
        assertEquals(true, overlaidAuto.runs.first().done)
    }

    @Test
    fun shouldPruneDropboxQueuedChangeWaitsForHostOnlineGraceWindow() {
        val change = WorkChange(
            id = "dbx-1",
            deviceId = "dev-1",
            method = "PATCH",
            path = "/tasks/issues/iss-1",
            body = buildJsonObject { put("title", "New") },
            queuedInDropbox = true,
            queuedAtMs = 1_000L, // Queued long ago while host slept
        )
        val staleSnap = WorksSnapshot(
            issues = listOf(Issue(id = "iss-1", title = "Old")),
        )
        // Host just came online 5 seconds ago -> must NOT prune despite queuedAtMs being 10 min ago!
        assertFalse(
            WorksStore.shouldPruneDropboxQueuedChange(
                change = change,
                snapshot = staleSnap,
                refreshStartedMs = 605_000L,
                hostOnlineSinceMs = 600_000L,
            ),
        )
        // Host has been online for 35 seconds (> 30s grace) -> prune safely.
        assertTrue(
            WorksStore.shouldPruneDropboxQueuedChange(
                change = change,
                snapshot = staleSnap,
                refreshStartedMs = 635_000L,
                hostOnlineSinceMs = 600_000L,
            ),
        )
    }

    // MARK: - 8. DeadlineReminderScheduler All-Day DueDate & Default Offsets

    @Test
    fun planRemindersSupportsAllDayDueDateAndDefaultOffsetsAndSkipsClosedOrSnoozed() {
        val zone = ZoneId.of("UTC")
        val nowMs = LocalDate.of(2026, 12, 24).atTime(12, 0).atZone(zone).toInstant().toEpochMilli()
        val settings = mapOf(
            "dev-1" to TaskReminderSettings(
                defaultRemindOffsets = listOf(0, 30),
                allDayReminderTime = "09:00",
            ),
        )
        val tasks = listOf(
            UnifiedTaskItem(
                deviceId = "dev-1",
                deviceName = "Mac",
                taskId = "t-allday",
                sourceKind = "manual",
                title = "All day task",
                dueDate = "2026-12-25",
            ),
            UnifiedTaskItem(
                deviceId = "dev-1",
                deviceName = "Mac",
                taskId = "t-custom",
                sourceKind = "manual",
                title = "Custom offset",
                dueDate = "2026-12-25",
                remindOffsets = listOf(15),
            ),
            UnifiedTaskItem(
                deviceId = "dev-1",
                deviceName = "Mac",
                taskId = "t-done",
                sourceKind = "manual",
                title = "Done task",
                dueDate = "2026-12-25",
                done = true,
            ),
            UnifiedTaskItem(
                deviceId = "dev-1",
                deviceName = "Mac",
                taskId = "t-snoozed",
                sourceKind = "manual",
                title = "Snoozed task",
                dueDate = "2026-12-25",
                snoozedUntil = nowMs + 86_400_000L,
            ),
        )
        val planned = DeadlineReminderScheduler.planReminders(
            tasks = tasks,
            settingsByDevice = settings,
            nowMs = nowMs,
            zoneId = zone,
        )
        assertEquals(3, planned.size)
        val allDayOffsets = planned.filter { it.taskId == "t-allday" }.map { it.offsetMinutes }.toSet()
        assertEquals(setOf(0, 30), allDayOffsets)
        val customOffsets = planned.filter { it.taskId == "t-custom" }.map { it.offsetMinutes }
        assertEquals(listOf(15), customOffsets)
    }

    // MARK: - 9. NetworkMonitor Cold-Start & satisfiesExpectedSteps

    @Test
    fun networkTransitionTrackerSuppressesColdStartAndFiresOnRealChange() {
        val tracker = NetworkTransitionTracker(initialSettleWindowMs = 1_200L)
        val initialSnap = NetworkSnapshot(connected = true, hasLan = true, hasVpn = false, ipv4Addresses = emptyList())
        assertEquals(
            NetworkTransition.INITIAL,
            tracker.record(initialSnap, activeNetworkKey = "net-1", nowMs = 1_000L),
        )

        // Capabilities / link-properties arrive 200ms after start on the SAME network -> suppressed!
        val ipv4Populated = initialSnap.copy(ipv4Addresses = listOf("198.51.100.50"))
        assertEquals(
            NetworkTransition.SETTLED_INITIAL,
            tracker.record(ipv4Populated, activeNetworkKey = "net-1", nowMs = 1_200L),
        )

        // Switching to cellular (different network key) -> fires immediately even inside window!
        val cellularSnap = NetworkSnapshot(connected = true, hasLan = false, hasVpn = false, ipv4Addresses = listOf("203.0.113.2"))
        assertEquals(
            NetworkTransition.CHANGED,
            tracker.record(cellularSnap, activeNetworkKey = "net-2", nowMs = 1_400L),
        )

        // Identical snapshot does not re-fire.
        assertEquals(
            NetworkTransition.UNCHANGED,
            tracker.record(cellularSnap, activeNetworkKey = "net-2", nowMs = 5_000L),
        )
    }

    @Test
    fun satisfiesExpectedStepsInvalidatesOnContinuationGrowthOrRunningItem() {
        val twoSteps = listOf(
            RunItem(id = "s1", kind = "tool", status = "completed", title = "Read"),
            RunItem(id = "s2", kind = "reasoning", status = "completed", text = "Think"),
            RunItem(id = "t1", kind = "text", status = "completed", text = "Answer"),
        )
        assertTrue(LeverStore.satisfiesExpectedSteps(twoSteps, expectedCount = 2))
        // Continuation bumped stepCount to 4 -> cached 2 steps is stale and must re-fetch!
        assertFalse(LeverStore.satisfiesExpectedSteps(twoSteps, expectedCount = 4))

        val withRunning = listOf(
            RunItem(id = "s1", kind = "tool", status = "running", title = "Read"),
        )
        assertFalse(LeverStore.satisfiesExpectedSteps(withRunning, expectedCount = 1))
    }

    @Test
    fun peerIndexDistinguishesExplicitEmptyKeepSetsFromOmittedFields() {
        val emptyKeepSetsJson = """
            {
              "incremental": true,
              "agents": [],
              "chats": [],
              "conversations": [],
              "runs": [],
              "requests": [],
              "agentGroups": {},
              "allAgentIds": [],
              "allChatIds": [],
              "allConversationIds": [],
              "cursor": 20
            }
        """.trimIndent()
        val decodedEmpty = LeverJson.decodeFromString(PeerIndex.serializer(), emptyKeepSetsJson)
        assertEquals(emptyList<String>(), decodedEmpty.allAgentIds)
        assertEquals(emptyList<String>(), decodedEmpty.allChatIds)
        assertEquals(emptyList<String>(), decodedEmpty.allConversationIds)
        assertEquals(emptyList<PeerHistory.Run>(), decodedEmpty.runs)
        assertEquals(emptyList<PeerHistory.Request>(), decodedEmpty.requests)
        assertEquals(emptyMap<String, List<DirectoryGroup>>(), decodedEmpty.agentGroups)

        val omittedAgentsJson = """
            {
              "incremental": true,
              "agents": [],
              "chats": [],
              "conversations": [],
              "allChatIds": [],
              "allConversationIds": [],
              "cursor": 21
            }
        """.trimIndent()
        val decodedOmitted = LeverJson.decodeFromString(PeerIndex.serializer(), omittedAgentsJson)
        assertNull(decodedOmitted.allAgentIds)
        assertNull(decodedOmitted.agentGroups)
        assertEquals(emptyList<String>(), decodedOmitted.allChatIds)
        assertEquals(emptyList<String>(), decodedOmitted.allConversationIds)
    }

    @Test
    fun syncV2ProtectsAttentionHidesClearedMasterPadTopicsAndEmptyGhostTopics() {
        val dev = DeviceInfo(
            id = "dev-1",
            name = "Mac",
            role = "workstation",
            online = true,
            node = PeerNodeInfo(
                protocolVersion = 1,
                minCompatibleProtocol = 1,
                features = listOf("peer_v1", "sync_v2"),
                accessLevel = "admin",
            ),
        )
        assertTrue(dev.node!!.supportsSyncV2)

        val records = listOf(
            ArchiveRecord(kind = "agent", id = "ag-1", title = "Assistant"),
            ArchiveRecord(kind = "chat", id = "chat-1", agentId = "ag-1", title = "Main"),
            ArchiveRecord(kind = "session", id = "main-1", agentId = "ag-1", chatId = "chat-1", type = "main", unreadSequence = 1L, readSequence = 1L, messageAt = "2026-04-01T10:00:00Z"),
            ArchiveRecord(
                kind = "session",
                id = "topic-cleared",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "Old Done",
                unreadSequence = 5L,
                readSequence = 5L,
                clearedSequence = 5L,
                messageAt = "2026-04-01T09:00:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-cleared-protected",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "Cleared Despite Attention",
                unreadSequence = 6L,
                readSequence = 6L,
                clearedSequence = 6L,
                protectedAttention = true,
                messageAt = "2026-04-01T09:30:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-protected",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "Decision Pending",
                unreadSequence = 7L,
                readSequence = 7L,
                clearedSequence = 0L,
                protectedAttention = true,
                messageAt = "2026-04-01T09:40:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-ghost-empty",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "Empty Ghost",
                unreadSequence = 0L,
                messageAt = "",
            ),
        )

        val rows = LeverStoreProjections.buildFeedRows(
            devices = listOf(dev),
            indexByDevice = mapOf("dev-1" to records),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            sortPreference = AgentSortPreference.RECENT,
            topicSortPreference = TopicSortPreference.RECENT,
            prioritizePendingApprovals = true,
            pinnedAgentKeys = emptySet(),
            manualOrder = emptyList(),
        )
        assertEquals(1, rows.size)
        val activeIds = rows[0].activeTopics.map { it.id }
        assertFalse("cleared topic must stay hidden", "topic-cleared" in activeIds)
        assertFalse("cleared topic with protectedAttention must stay hidden", "topic-cleared-protected" in activeIds)
        assertFalse("empty ghost topic must stay hidden", "topic-ghost-empty" in activeIds)
        assertTrue("uncleared protectedAttention topic remains visible", "topic-protected" in activeIds)
        assertTrue("protectedAttention topic must remain manually clearable", rows[0].activeTopics.first { it.id == "topic-protected" }.canClear)

        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = "dev-1", agentId = "ag-1", indexRecords = records,
            localReadCursors = emptyMap(), localClearedCursors = emptyMap(), localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(), composerDrafts = emptyMap(), topicSortPreference = TopicSortPreference.RECENT,
        )
        assertTrue(drawer.activeTopics.single { it.id == "topic-protected" }.canClear)
        assertTrue(drawer.clearableMarks.any { it.sessionId == "topic-protected" })
        assertTrue(drawer.clearedTopics.any { it.id == "topic-cleared" })
        assertTrue(drawer.clearedTopics.any { it.id == "topic-cleared-protected" })
        val timeline = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "dev-1", chatId = "chat-1", agentId = "ag-1", records = records,
            queuedRuns = emptyList(), comparisons = emptyList(), pendingSends = emptyList(),
            localReadCursors = emptyMap(), localClearedCursors = emptyMap(), localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(), composerDrafts = emptyMap(),
        )
        assertTrue(timeline.topics.single { it.id == "topic-protected" }.canClear)
        assertTrue(timeline.topics.single { it.id == "topic-cleared-protected" }.isCleared)

        val masterSummary = MasterPadProjector.project(
            deviceId = "dev-1",
            agentId = "ag-1",
            masterChatId = "chat-1",
            masterIsPrivate = false,
            indexRecords = records,
            overviewRequests = emptyList(),
            delegations = null,
            localReadCursors = emptyMap(),
        )
        val padSessionIds = masterSummary.visibleItems.map { it.sessionId }
        assertFalse("MasterPad must skip cleared topics", "topic-cleared" in padSessionIds)
        assertFalse("MasterPad must skip cleared topics even with protectedAttention", "topic-cleared-protected" in padSessionIds)
        assertTrue("MasterPad keeps uncleared protectedAttention topic", "topic-protected" in padSessionIds)
        assertEquals(MasterPadDetailStatus.NEEDS_CHECK, masterSummary.waitingItems.single().detailStatus)
        assertTrue(masterSummary.unreadDoneItems.isEmpty())
        assertFalse(masterSummary.recentReadDoneItems.any { it.sessionId == "topic-cleared" })
    }
}
