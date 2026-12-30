package app.lever.mobile

import androidx.compose.ui.graphics.Color
import app.lever.mobile.core.db.AppDatabase
import app.lever.mobile.model.*
import app.lever.mobile.store.LeverStoreProjections
import app.lever.mobile.ui.chat.MarkdownBlock
import app.lever.mobile.ui.chat.MarkdownBlockParser
import app.lever.mobile.ui.chat.buildInlineAnnotatedString
import app.lever.mobile.ui.terminal.RemoteTerminalClient
import app.lever.mobile.ui.terminal.RemoteTerminalMode
import app.lever.mobile.ui.terminal.RemoteTerminalSummary
import app.lever.mobile.ui.terminal.TerminalSurfaceCommand
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LeverCoreLogicTest {
    @Test
    fun backgroundTopicStaysInDrawerAndOnlyFoldsWithLoadedParent() {
        val main = ArchiveRecord("session", "main", chatId = "chat", type = "main")
        val topic = ArchiveRecord("session", "task", chatId = "chat", type = "topic", title = "Review",
            opening = TopicOpening(originRunId = "parent", autoCreated = true))
        val child = ArchiveRecord("run", "child", chatId = "chat", sessionId = "task", localDelegation = true)
        val parent = ArchiveRecord("run", "parent", chatId = "chat", sessionId = "main",
            createdTopics = listOf(CreatedTopicRef("task", "chat", "Review")))
        fun snapshot(vararg records: ArchiveRecord) = LeverStoreProjections.buildTimelineSnapshot(
            "mac", "chat", "agent", listOf(main, topic, *records),
            emptyList(), emptyList(), emptyList(), emptyMap(), emptyMap(), emptyMap(), emptyMap(), emptyMap(),
        )
        val complete = snapshot(parent, child)
        assertEquals("task", complete.topics.single().id)
        assertEquals("task", (complete.entries.single() as TimelineEntry.MainRun).backgroundTopics.single().id)
        assertTrue(snapshot(child).entries.single() is TimelineEntry.TopicCard)
        assertEquals(2, snapshot(parent, child.copy(localDelegation = false)).entries.size)
    }

    @Test
    fun compactsModelNamesMatchingIOS() {
        assertEquals("6.2 Sol", compactModelDisplayName("openai/gpt-6.2-sol"))
        assertEquals("4 Neon", compactModelDisplayName("Gemini 4 Neon"))
        assertEquals("Opus 5.5", compactModelDisplayName("Claude Opus 5.5"))
        assertEquals("o3", compactModelDisplayName("openai/o3"))
    }

    @Test
    fun parsesMarkdownBlocksCleanly() {
        val md = """
            # Heading

            Paragraph text

            ```kotlin
            val a = 1
            ```

            | Col A | Col B |
            | --- | --- |
            | 1 | 2 |

            ![ext](https://example.com/pixel.png)
        """.trimIndent()
        val blocks = MarkdownBlockParser.parse(md)
        assertTrue(blocks.any { it is MarkdownBlock.Heading && it.level == 1 && it.text == "Heading" })
        assertTrue(blocks.any { it is MarkdownBlock.CodeBlock && it.language == "kotlin" })
        assertTrue(blocks.any { it is MarkdownBlock.Table && it.headers == listOf("Col A", "Col B") && it.rows.size == 1 })
        assertTrue(blocks.any { it is MarkdownBlock.Image && it.url == "https://example.com/pixel.png" })
    }

    @Test
    fun inlineMarkdownParsesCjkBoldInlineCodeAndBareUrls() {
        val raw =
            "**主 Release（Latest）**：https://github.com/alfredxw/denova/releases/tag/v0.10.0（2 个桌面安装包 + `checksums.txt`）"
        val annotated = buildInlineAnnotatedString(raw, Color.LightGray, Color.Blue)
        val urls = annotated.getStringAnnotations("URL", 0, annotated.length)
        assertEquals(1, urls.size)
        assertEquals("https://github.com/alfredxw/denova/releases/tag/v0.10.0", urls.first().item)
        assertFalse(annotated.text.contains("**"))
        assertFalse(annotated.text.contains("`"))
        assertTrue(annotated.text.contains("主 Release（Latest）"))
        assertTrue(annotated.text.contains("checksums.txt"))
    }

    @Test
    fun parsesUnifiedDiffWithLineNumbers() {
        val patch = """
            diff --git a/a.kt b/a.kt
            --- a/a.kt
            +++ b/a.kt
            @@ -10,3 +10,3 @@
             keep
            -old
            +new
        """.trimIndent()
        val lines = UnifiedDiffParser.parse(patch)
        val del = lines.first { it.kind == DiffLineKind.DELETE }
        val add = lines.first { it.kind == DiffLineKind.ADD }
        assertEquals(11, del.oldLine)
        assertEquals("old", del.text)
        assertEquals(11, add.newLine)
        assertEquals("new", add.text)
    }

    @Test
    fun terminalClientDecodesSummaryAndQueuesSurfaceCommands() {
        val raw = """
            {"id":"11111111-2222-3333-4444-555555555555","agentId":"ag-1","sessionId":"s-1","cwd":"/tmp","cols":120,"rows":36,"status":"running","viewerCount":2,"createdAt":"2026-12-10T00:00:00Z","updatedAt":"2026-12-10T00:00:05Z"}
        """.trimIndent()
        val summary = LeverJson.decodeFromString(RemoteTerminalSummary.serializer(), raw)
        assertEquals("11111111-2222-3333-4444-555555555555", summary.id)
        assertEquals(120, summary.cols)
        assertEquals(36, summary.rows)
        assertEquals(2, summary.viewerCount)

        val client = RemoteTerminalClient()
        try {
            client.setMode(RemoteTerminalMode.OBSERVE)
            assertEquals(RemoteTerminalMode.OBSERVE, client.uiState.value.mode)

            val received = mutableListOf<TerminalSurfaceCommand>()
            client.attachSurface(90, 28) { received.add(it) }
            assertTrue(received.any { it is TerminalSurfaceCommand.ReadOnly && it.readOnly })

            client.setMode(RemoteTerminalMode.CONTROL)
            assertEquals(RemoteTerminalMode.CONTROL, client.uiState.value.mode)
            assertTrue(received.last() == TerminalSurfaceCommand.ReadOnly(false))
        } finally {
            client.dispose()
        }
    }

    @Test
    fun cjkFtsQuerySeparatesIdeographs() {
        val terms = AppDatabase.searchTerms("重构安卓app")
        assertTrue(terms.contains("重 构") && terms.contains("安 卓") && terms.contains("app"))
        val q = AppDatabase.buildFtsQuery("安卓 体验")
        assertEquals("\"安 卓\" \"体 验\"", q)
    }

    @Test
    fun sortsFeedRowsWithPinsAndPendingApprovalsFirst() {
        val dev = DeviceInfo(id = "d1", name = "Mac", role = "workstation", online = true)
        val a = AgentFeedRow(id = "d1:a", device = dev, agentId = "a", name = "Alpha", sortTimestamp = 100.0)
        val b = AgentFeedRow(id = "d1:b", device = dev, agentId = "b", name = "Beta", pendingApprovalCount = 1, sortTimestamp = 50.0)
        val c = AgentFeedRow(id = "d1:c", device = dev, agentId = "c", name = "Gamma", sortTimestamp = 10.0)

        val sorted = AgentFeedSorting.sortFeedRows(
            rows = listOf(a, b, c),
            preference = AgentSortPreference.RECENT,
            prioritizePendingApprovals = true,
            pinnedIds = setOf("d1:c"),
            manualOrder = emptyList(),
        )
        assertEquals(listOf("d1:c", "d1:b", "d1:a"), sorted.map { it.id })
    }

    @Test
    fun serializesCommandIntentWirePayloadsAccurately() {
        val send = CommandIntent(
            privateFlag = true,
            id = "cmd-1",
            kind = "send",
            deviceId = "d1",
            agentId = "a1",
            workingCopyId = "wc-1",
            chatId = "c1",
            sessionId = "s1",
            runId = "run-extra",
            requestId = "req-extra",
            operation = "reply",
            delivery = "queue",
            steerRunId = "run-steer",
            afterRunIds = listOf("run-prev"),
            editRunId = "run-edit",
            handoffFromSessionId = "sess-src",
            referenceSource = true,
            allowApprovals = true,
            permission = "auto",
            text = "hello",
            selection = ModelSelection(provider = "codex", model = "gpt-5.4", effort = "high", fast = false, speed = "fast", permission = "auto"),
            attachmentIds = listOf("att-1"),
            references = listOf(MessageReference(kind = "topic", name = "T1", refId = "s2", deviceId = "d2", deviceName = "Mac")),
            answer = RequestAnswer(allow = true, optionId = "opt"),
        )
        val sendJson = send.toPeerCommandJson()
        val expectedKeys = setOf(
            "commandId", "agentId", "workingCopyId", "chatId", "sessionId",
            "operation", "delivery", "steerRunId", "afterRunIds", "editRunId",
            "handoffFromSessionId", "referenceSource", "text", "selection",
            "attachmentIds", "references",
        )
        assertEquals(expectedKeys, sendJson.keys)
        assertEquals("cmd-1", sendJson["commandId"]?.jsonPrimitive?.content)
        assertEquals("sess-src", sendJson["handoffFromSessionId"]?.jsonPrimitive?.content)
        assertEquals("hello", sendJson["text"]?.jsonPrimitive?.content)
        assertEquals(null, sendJson["kind"])
        assertEquals(null, sendJson["id"])
        assertEquals(null, sendJson["deviceId"])
        assertEquals(null, sendJson["private"])

        val answer = CommandIntent(
            id = "cmd-2",
            kind = "answer",
            deviceId = "d1",
            requestId = "req-1",
            answer = RequestAnswer(allow = true, optionId = "approve"),
        )
        val answerJson = answer.toPeerCommandJson()
        assertEquals(setOf("commandId", "allow", "optionId"), answerJson.keys)
        assertEquals("cmd-2", answerJson["commandId"]?.jsonPrimitive?.content)
        assertEquals("true", answerJson["allow"]?.jsonPrimitive?.content)
        assertEquals("approve", answerJson["optionId"]?.jsonPrimitive?.content)
    }

    @Test
    fun parsesSideCommandAndSettledHistoryStatuses() {
        val inline = SideCommandParser.extract("  /side  explain WAL tuning")
        assertTrue(inline.matched)
        assertTrue(inline.hasDelimiter)
        assertEquals("explain WAL tuning", inline.text)

        val bare = SideCommandParser.extract("/SIDE")
        assertTrue(bare.matched)
        assertFalse(bare.hasDelimiter)
        assertEquals("", bare.text)

        val trailing = SideCommandParser.extract("/side ")
        assertTrue(trailing.matched)
        assertTrue(trailing.hasDelimiter)
        assertEquals("", trailing.text)

        assertFalse(SideCommandParser.extract("/sidebar hello").matched)
        assertFalse(SideCommandParser.extract("line1\n/side line2").matched)

        assertTrue(SideCommandParser.isSettledHistoryStatus("completed"))
        assertTrue(SideCommandParser.isSettledHistoryStatus("interrupted"))
        assertTrue(SideCommandParser.isSettledHistoryStatus("failed"))
        assertTrue(SideCommandParser.isSettledHistoryStatus("paused"))
        assertFalse(SideCommandParser.isSettledHistoryStatus("running"))
        assertFalse(SideCommandParser.isSettledHistoryStatus("starting"))
        assertFalse(SideCommandParser.isSettledHistoryStatus("queued"))
        assertFalse(SideCommandParser.isSettledHistoryStatus("waiting_user"))
        assertFalse(SideCommandParser.isSettledHistoryStatus(null))
        assertFalse(SideCommandParser.isSettledHistoryStatus(""))
    }

    @Test
    fun classifiesWorkspaceFileKinds() {
        assertEquals(WorkspaceFileKind.MARKDOWN, WorkspaceFileKind.classify("README.md"))
        assertEquals(WorkspaceFileKind.IMAGE, WorkspaceFileKind.classify("assets/logo.PNG"))
        assertEquals(WorkspaceFileKind.HTML, WorkspaceFileKind.classify("report/index.html"))
        assertEquals(WorkspaceFileKind.EXTERNAL, WorkspaceFileKind.classify("doc/spec.pdf"))
        assertEquals(WorkspaceFileKind.TEXT, WorkspaceFileKind.classify("src/Main.kt"))
    }

    @Test
    fun buildsFeedRowsWithUnreadAndActiveTopics() {
        val dev = DeviceInfo(id = "mac-1", name = "Studio", role = "workstation", online = true)
        val records = listOf(
            ArchiveRecord(kind = "agent", id = "ag-1", title = "Coder", updatedAt = "2026-12-04T00:00:00Z"),
            ArchiveRecord(kind = "chat", id = "chat-1", agentId = "ag-1", updatedAt = "2026-12-04T00:01:00Z"),
            ArchiveRecord(
                kind = "session",
                id = "sess-main",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "main",
                unreadSequence = 5L,
                readSequence = 5L,
                updatedAt = "2026-12-04T00:01:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-topic-1",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "Android Refactor",
                unreadSequence = 3L,
                readSequence = 1L,
                updatedAt = "2026-12-04T00:02:00Z",
            ),
        )
        val rows = LeverStoreProjections.buildFeedRows(
            devices = listOf(dev),
            indexByDevice = mapOf("mac-1" to records),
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
        assertEquals("Coder", rows[0].name)
        assertEquals(1, rows[0].unreadSessionCount)
        assertEquals(1, rows[0].activeTopics.size)
        assertEquals(setOf("sess-topic-1"), rows[0].activeTopics.map { it.id }.toSet())
        assertEquals("Android Refactor", rows[0].activeTopics.first { it.id == "sess-topic-1" }.title)
    }

    @Test
    fun unifiesMainAndTopicSessionsInAgentFeedAndDrawerClearProtection() {
        val indexRecords = listOf(
            ArchiveRecord(
                kind = "chat",
                id = "chat-1",
                agentId = "ag-1",
                title = "Release Prep",
                updatedAt = "2026-12-04T00:01:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-main",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "main",
                preview = "Main follow-up",
                unreadSequence = 4L,
                readSequence = 4L,
                pinnedAt = 1700000000L,
                messageAt = "2026-12-04T00:01:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-topic",
                agentId = "ag-1",
                chatId = "chat-1",
                type = "topic",
                title = "CI Fix",
                preview = "Tests green",
                unreadSequence = 2L,
                readSequence = 2L,
                messageAt = "2026-12-04T00:02:00Z",
            ),
        )
        val snapshot = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = indexRecords,
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = emptyList(),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        assertEquals(1, snapshot.topics.size)
        val mainCard = snapshot.mainSessionSummary!!
        assertTrue(mainCard.isMainSession)
        assertEquals("Release Prep", mainCard.title)
        assertTrue(mainCard.isPinned)
        assertFalse(mainCard.canClear)

        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = "mac-1",
            agentId = "ag-1",
            indexRecords = indexRecords,
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            topicSortPreference = TopicSortPreference.RECENT,
        )
        // Canonical main chat lives in canonicalMainChat (never in activeTopics or clearableMarks).
        assertEquals("chat-1", drawer.canonicalMainChat?.id)
        assertTrue(drawer.legacyChats.isEmpty())
        assertEquals(listOf("sess-topic"), drawer.activeTopics.map { it.id })
        assertEquals(listOf("sess-topic"), drawer.clearableMarks.map { it.sessionId })
    }

    @Test
    fun treatsBackgroundOnlySessionsAsQuietUnlessPromotedByPinOrPending() {
        val indexRecords = listOf(
            ArchiveRecord(
                kind = "chat",
                id = "chat-auto",
                agentId = "ag-1",
                title = "Nightly Check",
                updatedAt = "2026-12-04T00:01:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-quiet",
                agentId = "ag-1",
                chatId = "chat-auto",
                type = "topic",
                title = "Quiet Run",
                preview = "No action needed",
                backgroundOnly = true,
                unreadSequence = 2L,
                clearedSequence = 2L,
                replyCount = 1,
                messageAt = "2026-12-04T00:01:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-quiet-pinned",
                agentId = "ag-1",
                chatId = "chat-auto",
                type = "main",
                title = "Pinned Background",
                preview = "Keep visible",
                backgroundOnly = true,
                pinnedAt = 1700000001L,
                replyCount = 1,
                messageAt = "2026-12-04T00:02:00Z",
            ),
        )
        val snapshot = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-auto",
            agentId = "ag-1",
            records = indexRecords,
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = emptyList(),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        val quietCard = snapshot.topics.first { it.id == "sess-quiet" }
        assertTrue(quietCard.isQuiet)
        assertFalse(quietCard.isUnread)
        assertFalse(quietCard.isCleared)
        assertFalse(quietCard.canClear)

        val pinnedCard = snapshot.mainSessionSummary!!
        assertFalse(pinnedCard.isQuiet)
        assertTrue(pinnedCard.isPinned)
        assertFalse(pinnedCard.canClear)

        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = "mac-1",
            agentId = "ag-1",
            indexRecords = indexRecords,
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            topicSortPreference = TopicSortPreference.RECENT,
        )
        // Quiet topic stays out of drawer active list; canonical main session anchors canonicalMainChat.
        assertTrue(drawer.activeTopics.isEmpty())
        assertTrue(drawer.clearedTopics.isEmpty())
        assertEquals("chat-auto", drawer.canonicalMainChat?.id)
    }

    @Test
    fun decodesAndPreservesOpeningBriefAndClearableZeroUnreadTopic() {
        val rawHistory = """
            {
              "session": {
                "id": "topic-open-1",
                "chatId": "chat-1",
                "agentId": "ag-1",
                "kind": "topic",
                "title": "Split Proposal",
                "opening": {
                  "brief": "Explore **Option A** first.",
                  "originRunId": "run-origin",
                  "originSessionId": "sess-main",
                  "originTopic": false
                }
              },
              "runs": [
                {
                  "id": "run-origin",
                  "sessionId": "sess-main",
                  "chatId": "chat-1",
                  "input": "split ideas",
                  "status": "completed",
                  "createdTopics": [
                    {
                      "sessionId": "topic-open-1",
                      "chatId": "chat-1",
                      "title": "Split Proposal",
                      "requestKey": "idea-1"
                    }
                  ]
                }
              ]
            }
        """.trimIndent()

        val history = LeverJson.decodeFromString(PeerHistory.serializer(), rawHistory)
        val detailSession = history.session!!.toRecord()
        assertEquals("Explore **Option A** first.", detailSession.opening?.trimmedBrief)
        assertEquals(1, history.runs!!.first().toRecord().createdTopics?.size)
        assertEquals("topic-open-1", history.runs!!.first().toRecord().createdTopics?.first()?.sessionId)

        val indexSession = ArchiveRecord(
            kind = "session",
            id = "topic-open-1",
            agentId = "ag-1",
            chatId = "chat-1",
            type = "topic",
            title = "Split Proposal",
            preview = "Explore Option A first.",
            messageAt = "2026-12-06T09:00:00Z",
            unreadSequence = 0L,
        )
        // Sparse detail response adds opening without wiping overview preview/messageAt.
        val mergedWithDetail = app.lever.mobile.store.LeverStore.mergeSessionRecord(indexSession, detailSession)
        assertEquals("Explore **Option A** first.", mergedWithDetail.opening?.trimmedBrief)
        assertEquals("Explore Option A first.", mergedWithDetail.preview)
        assertEquals("2026-12-06T09:00:00Z", mergedWithDetail.messageAt)

        // Subsequent realtime conversation update omitting opening keeps existing opening.
        val realtimeUpdate = indexSession.copy(unreadSequence = 42L, messageAt = "2026-12-06T09:05:00Z", preview = "Looks good")
        val mergedAfterRealtime = app.lever.mobile.store.LeverStore.mergeSessionRecord(mergedWithDetail, realtimeUpdate)
        assertEquals("Explore **Option A** first.", mergedAfterRealtime.opening?.trimmedBrief)
        assertEquals(42L, mergedAfterRealtime.unreadSequence)
        assertEquals("Looks good", mergedAfterRealtime.preview)

        // UnreadSequence=0 standalone topic stays visible without unread dot and clears with floor 1.
        val dev = DeviceInfo(id = "mac-1", name = "Studio", role = "workstation", online = true)
        val feed = LeverStoreProjections.buildFeedRows(
            devices = listOf(dev),
            indexByDevice = mapOf(
                "mac-1" to listOf(
                    ArchiveRecord(kind = "agent", id = "ag-1", title = "Coder"),
                    ArchiveRecord(kind = "chat", id = "chat-1", agentId = "ag-1"),
                    indexSession,
                ),
            ),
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
        assertEquals(0, feed[0].unreadSessionCount)
        assertEquals(1, feed[0].activeTopics.size)
        assertEquals(false, feed[0].activeTopics[0].isUnread)
        assertEquals(listOf(ClearMark("topic-open-1", 1L)), feed[0].clearableMarks)

        val snap = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = listOf(mergedWithDetail),
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = emptyList(),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        assertEquals("Explore **Option A** first.", snap.topics.first().opening?.trimmedBrief)
    }

    @Test
    fun suppressesUnconfirmedPendingDuplicateWithoutHidingRepeatedIdenticalSend() {
        val mainSess = ArchiveRecord(kind = "session", id = "sess-main", agentId = "ag-1", chatId = "chat-1", type = "main")
        val existingRun = ArchiveRecord(
            kind = "run",
            id = "run-old",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-main",
            status = "completed",
            text = "继续",
            sequence = 1L,
            createdAt = "2026-12-08T00:00:00Z",
        )
        val pendingSecond = PendingSend(
            localId = "local-2",
            deviceId = "mac-1",
            agentId = "ag-1",
            chatId = "chat-1",
            isPrivate = false,
            mode = SendTargetMode.Main,
            text = "继续",
            createdAt = LeverDate.timestamp("2026-12-08T00:00:05Z"),
            createdAtISO = "2026-12-08T00:00:05Z",
            excludedRunIds = setOf("run-old"),
        )

        // Before the new run arrives, sending the exact same text as `run-old` still renders optimistic send.
        val beforeRealtime = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = listOf(mainSess, existingRun),
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = listOf(pendingSecond),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        assertEquals(2, beforeRealtime.entries.size)

        // Once realtime delivers `run-new` BEFORE POST /messages receipt confirms `pendingSecond`,
        // the optimistic duplicate is suppressed so only `run-old` + `run-new` remain.
        val realNewRun = ArchiveRecord(
            kind = "run",
            id = "run-new",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-main",
            status = "running",
            text = "继续",
            sequence = 2L,
            createdAt = "2026-12-08T00:00:06Z",
        )
        val afterRealtime = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = listOf(mainSess, existingRun, realNewRun),
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = listOf(pendingSecond),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        assertEquals(2, afterRealtime.entries.size)
        assertEquals(
            listOf("run-old", "run-new"),
            afterRealtime.entries.map { (it as TimelineEntry.MainRun).run.id },
        )
    }

    @Test
    fun filtersStaleQueuedRunsAlreadyStartedOrSteered() {
        val topicSess = ArchiveRecord(kind = "session", id = "sess-t1", agentId = "ag-1", chatId = "chat-1", type = "topic")
        val runningParent = ArchiveRecord(
            kind = "run",
            id = "run-1",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-t1",
            status = "running",
            text = "first",
            sequence = 1L,
            items = listOf(RunItem(id = "run-steer", kind = "user", text = "追加一句")),
        )
        val startedRun = ArchiveRecord(
            kind = "run",
            id = "run-2",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-t1",
            status = "starting",
            text = "second",
            sequence = 2L,
        )
        val stillQueued = ArchiveRecord(
            kind = "run",
            id = "run-3",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-t1",
            status = "queued",
            text = "third",
            sequence = 3L,
        )
        val staleQueuedCache = listOf(
            ArchiveRecord(kind = "run", id = "run-steer", chatId = "chat-1", sessionId = "sess-t1", status = "queued", text = "追加一句"),
            ArchiveRecord(kind = "run", id = "run-2", chatId = "chat-1", sessionId = "sess-t1", status = "queued", text = "second"),
            stillQueued,
        )

        val snap = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = listOf(topicSess, runningParent, startedRun),
            queuedRuns = staleQueuedCache,
            comparisons = emptyList(),
            pendingSends = emptyList(),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        val topic = snap.topics.first()
        assertEquals(listOf("run-3"), topic.queuedRuns.map { it.id })
    }

    @Test
    fun runItemRecognizesFinalPhaseAndContinuedRunField() {
        val commentary = RunItem(id = "c1", kind = "text", phase = "commentary", text = "Checking...")
        val finalReply = RunItem(id = "f1", kind = "text", phase = "final", text = "Checklist")
        val legacy = RunItem(id = "l1", kind = "text", text = "Done")
        assertFalse(commentary.isFinalPhase)
        assertTrue(finalReply.isFinalPhase)
        assertFalse(legacy.isFinalPhase)

        val peerRun = PeerHistory.Run(
            id = "run-1",
            status = "completed",
            continued = true,
            items = listOf(commentary, finalReply),
        )
        val record = peerRun.toRecord()
        assertEquals(true, record.continued)
        assertEquals("final", record.items?.last()?.phase)

        // Short unstructured pre-tool narration collapses; substantive prose stays retained.
        val shortProgress = RunItem(id = "n1", kind = "text", text = "已完成数据抓取，接下来生成日报。")
        val structuredReport = RunItem(id = "r1", kind = "text", text = "### 投资趋势日报\n\n1. 结论一\n2. 结论二")
        val longPlain = RunItem(id = "r2", kind = "text", text = "步".repeat(RunItem.SHORT_NARRATION_MAX_RUNES + 1))
        val imageNote = RunItem(
            id = "r3",
            kind = "text",
            text = "附图如下。",
            imageFiles = listOf(RunItemImageFile(path = "/tmp/a.png", name = "a.png")),
        )
        assertFalse(shortProgress.isRetainedCompletedText(continued = false))
        assertTrue(shortProgress.isRetainedCompletedText(continued = true))
        assertTrue(structuredReport.isRetainedCompletedText(continued = false))
        assertTrue(longPlain.isRetainedCompletedText(continued = false))
        assertTrue(imageNote.isRetainedCompletedText(continued = false))
    }

    @Test
    fun resolvesNewTopicDestinationWithoutLeakingIntoExternalChats() {
        val normalOld = ArchiveRecord(
            kind = "chat",
            id = "chat-normal-old",
            agentId = "ag-1",
            source = "user",
            updatedAt = "2026-12-10T10:00:00Z",
        )
        val normalNew = ArchiveRecord(
            kind = "chat",
            id = "chat-normal-new",
            agentId = "ag-1",
            updatedAt = "2026-12-11T10:00:00Z",
        )
        val normalNewSess = ArchiveRecord(
            kind = "session",
            id = "sess-1",
            chatId = "chat-normal-new",
            type = "topic",
            messageAt = "2026-12-11T12:00:00Z",
        )
        val feishuChat = ArchiveRecord(
            kind = "chat",
            id = "chat-feishu",
            agentId = "ag-1",
            channel = "feishu",
            updatedAt = "2026-12-12T10:00:00Z",
        )
        val delegationChat = ArchiveRecord(
            kind = "chat",
            id = "chat-del",
            agentId = "ag-1",
            source = "delegation",
            updatedAt = "2026-12-12T11:00:00Z",
        )
        val localOnlyChat = ArchiveRecord(
            kind = "chat",
            id = "chat-local",
            agentId = "ag-1",
            localOnly = true,
            updatedAt = "2026-12-12T12:00:00Z",
        )
        val sharedScopeChat = ArchiveRecord(
            kind = "chat",
            id = "chat-shared",
            agentId = "ag-1",
            sharedScope = SharedScopeSpec(hubId = "hub-1", spaceId = "space-1"),
            updatedAt = "2026-12-12T13:00:00Z",
        )
        val records = listOf(normalOld, normalNew, normalNewSess, feishuChat, delegationChat, localOnlyChat, sharedScopeChat)

        assertTrue(normalOld.isNormalUserChat)
        assertTrue(normalNew.isNormalUserChat)
        assertFalse(feishuChat.isNormalUserChat)
        assertFalse(delegationChat.isNormalUserChat)
        assertFalse(localOnlyChat.isNormalUserChat)
        assertFalse(sharedScopeChat.isNormalUserChat)

        // Even inside a legacy normal user chat: new Topics always converge onto the canonical main chat
        assertEquals(
            "chat-normal-new" to false,
            LeverStoreProjections.resolveNewTopicDestination("dev-1", "ag-1", "chat-normal-old", true, records, emptyMap()),
        )
        // Inside a Feishu/delegation chat: falls back to the agent's canonical main chat
        assertEquals(
            "chat-normal-new" to false,
            LeverStoreProjections.resolveNewTopicDestination("dev-1", "ag-1", "chat-feishu", false, records, emptyMap()),
        )
        assertEquals(
            "chat-normal-new" to false,
            LeverStoreProjections.resolveNewTopicDestination("dev-1", "ag-1", "chat-del", false, records, emptyMap()),
        )
        // When no normal user chat exists yet: falls back to null (creates fresh canonical user chat)
        assertEquals(
            null to false,
            LeverStoreProjections.resolveNewTopicDestination("dev-1", "ag-1", "chat-feishu", false, listOf(feishuChat, localOnlyChat, sharedScopeChat), emptyMap()),
        )

        // PeerIndex.Chat preserves channel/taskId/noteId/taskSourceId/localOnly/sharedScope from /overview
        val decodedPeerChat = LeverJson.decodeFromString(
            PeerIndex.Chat.serializer(),
            """{"id":"c-peer","agentId":"ag-1","title":"Feishu","source":"user","channel":"feishu","taskId":"t-1","noteId":"n-1","taskSourceId":"ts-1","localOnly":true,"sharedScope":{"hubId":"h","spaceId":"s"}}""",
        ).toRecord()
        assertEquals("feishu", decodedPeerChat.channel)
        assertEquals("t-1", decodedPeerChat.taskId)
        assertEquals("n-1", decodedPeerChat.noteId)
        assertEquals("ts-1", decodedPeerChat.taskSourceId)
        assertEquals(true, decodedPeerChat.localOnly)
        assertEquals("s", decodedPeerChat.sharedScope?.spaceId)
        assertFalse(decodedPeerChat.isNormalUserChat)
    }

    @Test
    fun decodesClarificationsAutoRetryQuoteAndEncodesReplaceRunIntent() {
        val rawHistory = """
            {
              "runs": [
                {
                  "id": "run-1",
                  "sessionId": "sess-1",
                  "chatId": "chat-1",
                  "input": "deploy release",
                  "status": "failed",
                  "autoRetryAt": "2026-12-12T10:30:00Z",
                  "autoRetryCount": 2,
                  "autoRetryReason": "usage_limit",
                  "quote": {
                    "runId": "run-0",
                    "role": "assistant",
                    "author": "Ops",
                    "text": "Staging looks green"
                  }
                }
              ],
              "requests": [
                {
                  "id": "req-1",
                  "sessionId": "sess-1",
                  "chatId": "chat-1",
                  "runId": "run-1",
                  "kind": "approval",
                  "status": "pending",
                  "title": "Run command",
                  "detail": "rm -rf build/",
                  "clarifications": [
                    {
                      "id": "c-1",
                      "question": "Only local build dir?",
                      "answer": "Yes, only ./build inside the repo.",
                      "status": "answered",
                      "createdAt": "2026-12-12T10:28:00Z"
                    }
                  ]
                }
              ]
            }
        """.trimIndent()

        val history = LeverJson.decodeFromString(PeerHistory.serializer(), rawHistory)
        val runRec = history.runs!!.first().toRecord()
        assertEquals("2026-12-12T10:30:00Z", runRec.autoRetryAt)
        assertEquals(2, runRec.autoRetryCount)
        assertEquals("usage_limit", runRec.autoRetryReason)
        assertEquals("Ops", runRec.quote?.author)
        assertTrue(runRec.canEditSentMessage)
        assertFalse(runRec.copy(superseded = true).canEditSentMessage)
        assertFalse(runRec.copy(channelTurn = ChannelTurnSpec("sent")).canEditSentMessage)

        val reqRec = history.requests!!.first().toRecord()
        assertEquals(1, reqRec.clarifications?.size)
        assertEquals("Yes, only ./build inside the repo.", reqRec.clarifications?.first()?.answer)

        val intent = CommandIntent(
            id = "cmd-1",
            kind = "send",
            deviceId = "dev-1",
            chatId = "chat-1",
            operation = "main",
            replaceRunId = "run-1",
            text = "revised prompt",
            quote = MessageQuote(runId = "run-0", role = "assistant", author = "Ops", text = "Staging looks green"),
        )
        val wire = intent.toPeerCommandJson().toString()
        assertTrue(wire.contains("\"replaceRunId\":\"run-1\""))
        assertTrue(wire.contains("\"quote\":"))
        assertTrue(wire.contains("\"author\":\"Ops\""))
    }

    @Test
    fun batch2A2BPayloadCodecsAndAutomationTriggersPreserveDesktopSchema() {
        // 1. Workspace file CRUD payloads (move/delete/create)
        assertEquals("docs/readme.md", app.lever.mobile.ui.workspace.WorkspaceFileOpsApi.joinRelPath("docs/", "/readme.md"))
        assertEquals("docs/guide.md", app.lever.mobile.ui.workspace.WorkspaceFileOpsApi.siblingRelPath("docs/readme.md", "guide.md"))
        val createJson = app.lever.mobile.ui.workspace.WorkspaceFileOpsApi.buildCreatePayload("/repo", true).toString()
        assertTrue(createJson.contains("\"rootPath\":\"/repo\""))
        assertTrue(createJson.contains("\"directory\":true"))
        val moveJson = app.lever.mobile.ui.workspace.WorkspaceFileOpsApi.buildRenamePayload("/repo", "docs/guide.md").toString()
        assertTrue(moveJson.contains("\"operation\":\"move\""))
        assertTrue(moveJson.contains("\"destination\":\"docs/guide.md\""))
        val deleteJson = app.lever.mobile.ui.workspace.WorkspaceFileOpsApi.buildDeletePayload("/repo").toString()
        assertTrue(deleteJson.contains("\"operation\":\"delete\""))

        // 2. Works batch / source / note state payloads
        val batchJson = app.lever.mobile.store.WorksIssueApi.buildBatchIssuesPayload(listOf("t1", "t2"), "archive").toString()
        assertTrue(batchJson.contains("\"ids\":[\"t1\",\"t2\"]"))
        assertTrue(batchJson.contains("\"action\":\"archive\""))

        val srcJson = app.lever.mobile.store.WorksIssueApi.buildTaskSourceUpdatePayload(enabled = false, intakeMode = "auto_assign", defaultAgentId = "ag-1", projectId = "proj-1").toString()
        assertTrue(srcJson.contains("\"enabled\":false"))
        assertTrue(srcJson.contains("\"intakeMode\":\"auto_assign\""))
        assertTrue(srcJson.contains("\"defaultAgentId\":\"ag-1\""))
        assertTrue(srcJson.contains("\"projectId\":\"proj-1\""))

        val trashNoteJson = app.lever.mobile.store.WorksIssueApi.buildNoteStatePayload("deleted").toString()
        assertEquals("{\"state\":\"deleted\"}", trashNoteJson)

        // 3. Saved view filtering & priority sorting
        val tasks = listOf(
            UnifiedTaskItem(deviceId = "d1", deviceName = "Mac", taskId = "i1", sourceKind = "manual", title = "Low", priority = "low", boardStatus = "todo"),
            UnifiedTaskItem(deviceId = "d1", deviceName = "Mac", taskId = "i2", sourceKind = "manual", title = "Urgent", priority = "urgent", boardStatus = "todo"),
            UnifiedTaskItem(deviceId = "d1", deviceName = "Mac", taskId = "i3", sourceKind = "manual", title = "Done", priority = "urgent", boardStatus = "done", done = true),
        )
        val view = TaskView(
            id = "v1",
            name = "Todo Priority",
            group = "status",
            sort = "priority",
            filters = TaskViewFilters(status = listOf("todo")),
        )
        val filtered = app.lever.mobile.ui.works.applyTaskViewFilter(tasks, "d1", view)
        assertEquals(listOf("i2", "i1"), filtered.map { it.taskId })

        // 4. Automation triggers round-trip & plugin source preservation
        val srcTrigger = AutomationTrigger(
            kind = "event",
            batchSize = 5,
            source = AutomationEventSource(pluginId = "github", contributionId = "pr-events", config = mapOf("repo" to "lever")),
        )
        assertEquals("source", app.lever.mobile.ui.automations.AutomationScheduleCodec.detectMode(srcTrigger))
        val rebuiltSource = app.lever.mobile.ui.automations.AutomationScheduleCodec.buildTrigger(
            mode = "source",
            intervalMinutes = 60,
            afterFinish = false,
            time = "09:00",
            date = "",
            weekdays = emptyList(),
            dayOfMonth = 1,
            timezone = "Asia/Shanghai",
            batchSize = 10,
            existingTrigger = srcTrigger,
        )
        assertEquals("event", rebuiltSource.kind)
        assertEquals(10, rebuiltSource.batchSize)
        assertEquals("github", rebuiltSource.source?.pluginId)

        val weekdaysTrigger = app.lever.mobile.ui.automations.AutomationScheduleCodec.buildTrigger(
            mode = "weekdays",
            intervalMinutes = 60,
            afterFinish = false,
            time = "08:30",
            date = "",
            weekdays = emptyList(),
            dayOfMonth = 1,
            timezone = "Asia/Shanghai",
            batchSize = 1,
        )
        assertEquals("weekdays", app.lever.mobile.ui.automations.AutomationScheduleCodec.detectMode(weekdaysTrigger))
        assertEquals(listOf(1, 2, 3, 4, 5), weekdaysTrigger.schedule?.weekdays)

        val monthlyTrigger = app.lever.mobile.ui.automations.AutomationScheduleCodec.buildTrigger(
            mode = "monthly",
            intervalMinutes = 60,
            afterFinish = false,
            time = "10:00",
            date = "",
            weekdays = emptyList(),
            dayOfMonth = 15,
            timezone = "UTC",
            batchSize = 1,
        )
        assertEquals("monthly", app.lever.mobile.ui.automations.AutomationScheduleCodec.detectMode(monthlyTrigger))
        assertEquals(15, monthlyTrigger.schedule?.dayOfMonth)

        val onceTrigger = app.lever.mobile.ui.automations.AutomationScheduleCodec.buildTrigger(
            mode = "once",
            intervalMinutes = 60,
            afterFinish = false,
            time = "14:00",
            date = "2026-12-20",
            weekdays = emptyList(),
            dayOfMonth = 1,
            timezone = "UTC",
            batchSize = 1,
        )
        assertEquals("once", app.lever.mobile.ui.automations.AutomationScheduleCodec.detectMode(onceTrigger))
        assertEquals("2026-12-20", onceTrigger.schedule?.date)

        // 5. Agent edit body with delegation & archive
        val editBody = PeerAgentEditBody(
            archived = true,
            avatar = AvatarSpec(kind = "emoji", value = "🚀", color = "blue"),
            profile = PeerAgentProfilePatch(
                delegationPolicy = "selected",
                delegations = listOf(DelegationRuleSpec(agentId = "ag-2")),
                maxDelegationDepth = 2,
                delegationWaitMode = "auto",
            ),
        )
        val editJson = LeverJson.encodeToString(PeerAgentEditBody.serializer(), editBody)
        assertTrue(editJson.contains("\"archived\":true"))
        assertTrue(editJson.contains("\"delegationPolicy\":\"selected\""))
        assertTrue(editJson.contains("\"maxDelegationDepth\":2"))
        assertTrue(editJson.contains("\"delegationWaitMode\":\"auto\""))
    }

    @Test
    fun decodesRunNotificationsAndPushNotifyAlerts() {
        val runJson = """
            {
              "id": "run-notify-1",
              "agentId": "ag-1",
              "chatId": "chat-1",
              "sessionId": "sess-1",
              "status": "completed",
              "notifications": [
                {
                  "id": "n-1",
                  "title": "Oncall 群草稿",
                  "body": "(AI代回) 建议先排查主库同步延迟",
                  "severity": "info",
                  "createdAt": "2026-12-14T12:27:00Z"
                }
              ]
            }
        """.trimIndent()
        val peerRun = LeverJson.decodeFromString(PeerHistory.Run.serializer(), runJson)
        val record = peerRun.toRecord()
        assertEquals(1, record.notifications?.size)
        assertEquals("n-1", record.notifications?.first()?.id)
        assertEquals("Oncall 群草稿", record.notifications?.first()?.title)
        assertEquals("(AI代回) 建议先排查主库同步延迟", record.notifications?.first()?.body)

        val legacyPush = LeverJson.decodeFromString(
            PushSettings.serializer(),
            """{"available":true,"enabled":true,"notifyRequests":true,"notifyResults":false,"notifyFailures":true}""",
        )
        assertEquals(true, legacyPush.notifyAlerts)
        assertEquals(false, legacyPush.notifyResults)

        val explicitPush = LeverJson.decodeFromString(
            PushSettings.serializer(),
            """{"available":true,"enabled":true,"notifyAlerts":false,"notifyResults":false}""",
        )
        assertEquals(false, explicitPush.notifyAlerts)

        val patchJson = LeverJson.encodeToString(
            PushPreferencesRequest.serializer(),
            PushPreferencesRequest(notifyAlerts = false),
        )
        assertTrue(patchJson.contains("\"notifyAlerts\":false"))
    }

    @Test
    fun rejectsLegacyHubPairLinksAndDecodesCloudDirectPushTargets() {
        assertTrue(app.lever.mobile.store.LeverStore.isLegacyHubPairLink("leverdevice://pair?hub=https://hub.example.com&code=123456"))
        assertFalse(app.lever.mobile.store.LeverStore.isLegacyHubPairLink("leverdevice://pair?addr=192.0.2.10:4779&code=123456"))
        assertFalse(app.lever.mobile.store.LeverStore.isLegacyHubPairLink("leverdevice://pair?lan=192.0.2.10:4779&code=123456"))
        assertFalse(app.lever.mobile.store.LeverStore.isLegacyHubPairLink("leverdevice://pair?demo=1"))
        assertFalse(app.lever.mobile.store.LeverStore.isLegacyHubPairLink("leverdevice://pair?hub=https://hub.example.com&addr=192.0.2.10:4779&code=123456"))

        val cloudTargets = LeverJson.decodeFromString(
            PushTargets.serializer(),
            """{"cloud":true,"directHostIds":["host-1","host-2"]}""",
        )
        assertTrue(cloudTargets.cloud)
        assertEquals(listOf("host-1", "host-2"), cloudTargets.directHostIds)
        assertTrue(cloudTargets.anyAvailable)

        val directOnly = LeverJson.decodeFromString(
            PushTargets.serializer(),
            """{"cloud":false,"directHostIds":["host-2"]}""",
        )
        assertFalse(directOnly.cloud)
        assertTrue(directOnly.anyAvailable)

        val empty = LeverJson.decodeFromString(PushTargets.serializer(), """{"hub":true,"cloud":false}""")
        assertFalse(empty.anyAvailable)
    }

    @Test
    fun boundTopicWorkRibbonOnlyShowsForActionableExecutionStages() {
        val execTask = UnifiedTaskItem(
            deviceId = "mac-1",
            deviceName = "Studio",
            taskId = "task-1",
            sourceKind = "manual",
            title = "PR Watch",
            project = "lever",
            boardStatus = "review",
            execution = TaskExecution(
                record = "workItem",
                taskId = "task-1",
                sessionId = "topic-exec",
                status = "completed",
            ),
        )
        val unrelatedTask = UnifiedTaskItem(
            deviceId = "mac-1",
            deviceName = "Studio",
            taskId = "task-2",
            sourceKind = "manual",
            title = "Unrelated Todo",
            project = "lever",
            boardStatus = "todo",
        )

        assertNull(
            app.lever.mobile.ui.chat.findBoundExecutionTask(
                tasks = listOf(execTask, unrelatedTask),
                deviceId = "mac-1",
                topicId = "topic-discussion",
            ),
        )
        assertEquals(
            "task-1",
            app.lever.mobile.ui.chat.findBoundExecutionTask(
                tasks = listOf(execTask, unrelatedTask),
                deviceId = "mac-1",
                topicId = "topic-exec",
            )?.taskId,
        )
        assertEquals(
            "task-2",
            app.lever.mobile.ui.chat.findBoundExecutionTask(
                tasks = listOf(execTask, unrelatedTask),
                deviceId = "mac-1",
                topicId = "topic-exec",
                sessionTaskId = "task-2",
            )?.taskId,
        )

        val completedRun = ArchiveRecord(kind = "run", id = "r1", status = "completed", disableWriteTools = false)
        val completedPlanRun = ArchiveRecord(kind = "run", id = "r2", status = "completed", disableWriteTools = true)

        assertNull(app.lever.mobile.ui.chat.resolveActionableWorkStage(execTask, isTopicRunning = true, latestRun = completedRun))
        assertNull(app.lever.mobile.ui.chat.resolveActionableWorkStage(execTask, isTopicRunning = true, latestRun = completedPlanRun))
        assertEquals(
            app.lever.mobile.ui.chat.BoundWorkActionStage.PLAN_READY,
            app.lever.mobile.ui.chat.resolveActionableWorkStage(
                execTask.copy(boardStatus = "running"),
                isTopicRunning = false,
                latestRun = completedPlanRun,
            ),
        )
        assertEquals(
            app.lever.mobile.ui.chat.BoundWorkActionStage.REVIEW,
            app.lever.mobile.ui.chat.resolveActionableWorkStage(
                execTask,
                isTopicRunning = false,
                latestRun = completedRun,
            ),
        )
        assertNull(app.lever.mobile.ui.chat.resolveActionableWorkStage(unrelatedTask, isTopicRunning = false, latestRun = completedRun))
        assertNull(
            app.lever.mobile.ui.chat.resolveActionableWorkStage(
                execTask.copy(done = true, boardStatus = "done"),
                isTopicRunning = false,
                latestRun = completedPlanRun,
            ),
        )
        assertNull(
            app.lever.mobile.ui.chat.resolveActionableWorkStage(
                execTask.copy(resolution = "cancelled"),
                isTopicRunning = false,
                latestRun = completedRun,
            ),
        )
    }

    @Test
    fun `reconcileActiveSessionStatuses clears stale active status and absorbs pending requests`() {
        val staleRunning = ArchiveRecord(
            kind = "session",
            id = "sess-1",
            chatId = "chat-1",
            agentId = "agent-1",
            type = "topic",
            activeStatus = "running",
            pendingCount = 2,
        )
        val waitingByRequest = ArchiveRecord(
            kind = "session",
            id = "sess-2",
            chatId = "chat-1",
            agentId = "agent-1",
            type = "topic",
            activeStatus = null,
            pendingCount = null,
        )
        val index = PeerIndex(
            activeRuns = emptyList(),
            requests = listOf(
                PeerHistory.Request(
                    id = "req-1",
                    sessionId = "sess-2",
                    chatId = "chat-1",
                    runId = "run-2",
                    status = "pending",
                ),
            ),
        )

        val reconciled = LeverStoreProjections.reconcileActiveSessionStatuses(
            records = listOf(staleRunning, waitingByRequest),
            activeBySession = index.activeSessionStatusById(),
        )

        val s1 = reconciled.first { it.id == "sess-1" }
        assertNull(s1.activeStatus)
        assertNull(s1.pendingCount)

        val s2 = reconciled.first { it.id == "sess-2" }
        assertEquals("waiting_user", s2.activeStatus)
        assertEquals(1, s2.pendingCount)
    }

    @Test
    fun `feed projection distinguishes unknown queued statuses and normalizes manual unread marks`() {
        val device = DeviceInfo(id = "mac-1", name = "Mac", role = "workstation", online = true)
        val records = listOf(
            ArchiveRecord(kind = "agent", id = "agent-1", title = "Codex"),
            ArchiveRecord(kind = "chat", id = "chat-1", agentId = "agent-1", title = "Main"),
            ArchiveRecord(kind = "session", id = "sess-main", agentId = "agent-1", chatId = "chat-1", type = "main"),
            ArchiveRecord(
                kind = "session",
                id = "topic-unknown",
                agentId = "agent-1",
                chatId = "chat-1",
                type = "topic",
                title = "Needs check topic",
                activeStatus = "unknown",
                unreadSequence = 5L,
                readSequence = 5L,
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-queued",
                agentId = "agent-1",
                chatId = "chat-1",
                type = "topic",
                title = "Queued topic",
                activeStatus = "queued",
                unreadSequence = 6L,
                readSequence = 6L,
            ),
            ArchiveRecord(
                kind = "session",
                id = "topic-manual-empty",
                agentId = "agent-1",
                chatId = "chat-1",
                type = "topic",
                title = "Manual unread topic",
                unreadSequence = 0L,
                readSequence = 0L,
                manualUnreadSequence = 1L,
                messageAt = "2026-12-22T10:00:00Z",
            ),
        )

        val rows = LeverStoreProjections.buildFeedRows(
            devices = listOf(device),
            indexByDevice = mapOf("mac-1" to records),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            sortPreference = AgentSortPreference.RECENT,
            topicSortPreference = TopicSortPreference.CREATED_ASC,
            prioritizePendingApprovals = true,
            pinnedAgentKeys = emptySet(),
            manualOrder = emptyList(),
        )

        val row = rows.single()
        assertFalse(row.isRunning)
        assertEquals(1, row.unreadSessionCount)
        assertEquals(listOf(ReadMark("topic-manual-empty", 1L)), row.unreadSessionMarks)
        assertEquals("unknown", row.activeTopics.first { it.id == "topic-unknown" }.status)
        assertEquals("queued", row.activeTopics.first { it.id == "topic-queued" }.status)
        assertEquals("unread", row.activeTopics.first { it.id == "topic-manual-empty" }.status)
    }

    @Test
    fun `peer realtime events decode manual unread and read ahead fields`() {
        val raw = """{"type":"conversation-read","nodeId":"mac-1","sessionId":"sess-1","readSequence":0,"readAt":1734900000,"manualUnreadSequence":12,"readAheadChanged":true}"""
        val sig = LeverJson.decodeFromString(PeerSignalEvent.serializer(), raw)
        assertEquals("conversation-read", sig.type)
        assertEquals(0L, sig.readSequence)
        assertEquals(1734900000L, sig.readAt)
        assertEquals(12L, sig.manualUnreadSequence)
        assertEquals(true, sig.readAheadChanged)

        val streamEv = LeverJson.decodeFromString(PeerChatStreamEvent.serializer(), raw)
        assertEquals(12L, streamEv.manualUnreadSequence)
        assertEquals(true, streamEv.readAheadChanged)
    }

    @Test
    fun separatesCanonicalMainChatTopicsAndLegacyChatsInDrawer() {
        val records = listOf(
            ArchiveRecord(
                kind = "chat",
                id = "chat-main",
                agentId = "ag-1",
                title = "Main Thread",
                source = "user",
                updatedAt = "2026-12-22T10:00:00Z",
            ),
            ArchiveRecord(
                kind = "chat",
                id = "chat-legacy-user",
                agentId = "ag-1",
                title = "Old Parallel Chat",
                source = "user",
                updatedAt = "2026-12-20T10:00:00Z",
            ),
            ArchiveRecord(
                kind = "chat",
                id = "chat-feishu",
                agentId = "ag-1",
                title = "Feishu Thread",
                channel = "feishu",
                updatedAt = "2026-12-22T11:00:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-main",
                agentId = "ag-1",
                chatId = "chat-main",
                type = "main",
                preview = "Latest main reply",
                unreadSequence = 5L,
                readSequence = 3L,
                clearedSequence = 5L, // Canonical main must never be treated as cleared
                messageAt = "2026-12-22T10:05:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-topic-1",
                agentId = "ag-1",
                chatId = "chat-main",
                type = "topic",
                title = "Topic A",
                unreadSequence = 2L,
                readSequence = 2L,
                messageAt = "2026-12-22T10:06:00Z",
            ),
            ArchiveRecord(
                kind = "session",
                id = "sess-topic-feishu",
                agentId = "ag-1",
                chatId = "chat-feishu",
                type = "topic",
                title = "Feishu Followup",
                unreadSequence = 1L,
                readSequence = 0L,
                messageAt = "2026-12-22T11:05:00Z",
            ),
        )

        val drawer = LeverStoreProjections.buildAgentDrawerData(
            deviceId = "mac-1",
            agentId = "ag-1",
            indexRecords = records,
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
            topicSortPreference = TopicSortPreference.RECENT,
        )

        assertEquals("chat-main", drawer.canonicalMainChat?.id)
        assertTrue(drawer.canonicalMainChat?.hasMainUnread == true)
        assertEquals(listOf("sess-topic-feishu", "sess-topic-1"), drawer.activeTopics.map { it.id })
        assertEquals("feishu", drawer.activeTopics.first { it.id == "sess-topic-feishu" }.sourceBadge)
        assertNull(drawer.activeTopics.first { it.id == "sess-topic-1" }.sourceBadge)
        assertEquals(listOf("chat-feishu", "chat-legacy-user"), drawer.legacyChats.map { it.id })
        assertEquals("feishu", drawer.legacyChats.first { it.id == "chat-feishu" }.sourceBadge)
        assertFalse(drawer.clearableMarks.any { it.sessionId == "sess-main" })
    }

    @Test
    fun interleavesContextResetDividersAndPreservesInSessionMerge() {
        val reset1 = ContextReset(
            id = "rst-1",
            epoch = 1,
            mode = "summary",
            trigger = "manual",
            afterSequence = 1L,
            bullets = listOf("Point A", "Point B"),
            createdAt = "2026-12-22T10:01:00Z",
        )
        val undoneReset = ContextReset(
            id = "rst-undone",
            epoch = 2,
            mode = "clear",
            trigger = "manual",
            afterSequence = 1L,
            createdAt = "2026-12-22T10:01:30Z",
            undoneAt = "2026-12-22T10:01:45Z",
        )
        val reset2 = ContextReset(
            id = "rst-2",
            epoch = 3,
            mode = "clear",
            trigger = "manual",
            afterSequence = 2L,
            createdAt = "2026-12-22T10:03:00Z",
        )
        val mainSess = ArchiveRecord(
            kind = "session",
            id = "sess-main",
            agentId = "ag-1",
            chatId = "chat-1",
            type = "main",
            contextResets = listOf(reset1, undoneReset, reset2),
        )
        val run1 = ArchiveRecord(
            kind = "run",
            id = "run-1",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-main",
            status = "completed",
            text = "First",
            sequence = 1L,
            createdAt = "2026-12-22T10:00:00Z",
        )
        val run2 = ArchiveRecord(
            kind = "run",
            id = "run-2",
            agentId = "ag-1",
            chatId = "chat-1",
            sessionId = "sess-main",
            status = "completed",
            text = "Second",
            sequence = 2L,
            createdAt = "2026-12-22T10:02:00Z",
        )

        val snap = LeverStoreProjections.buildTimelineSnapshot(
            deviceId = "mac-1",
            chatId = "chat-1",
            agentId = "ag-1",
            records = listOf(mainSess, run1, run2),
            queuedRuns = emptyList(),
            comparisons = emptyList(),
            pendingSends = emptyList(),
            localReadCursors = emptyMap(),
            localClearedCursors = emptyMap(),
            localRestoreBase = emptyMap(),
            localPinOverrides = emptyMap(),
            composerDrafts = emptyMap(),
        )
        assertEquals(
            listOf("run:run-1", "context-reset:rst-1", "run:run-2", "context-reset:rst-2"),
            snap.entries.map { it.id },
        )
        val firstDiv = snap.entries[1] as TimelineEntry.ContextResetDivider
        val trailingDiv = snap.entries[3] as TimelineEntry.ContextResetDivider
        assertFalse(firstDiv.isTrailing)
        assertTrue(trailingDiv.isTrailing)

        // Subsequent overview session without contextResets must not wipe existing contextResets
        val sparseIncoming = ArchiveRecord(
            kind = "session",
            id = "sess-main",
            agentId = "ag-1",
            chatId = "chat-1",
            type = "main",
            preview = "Updated preview",
            unreadSequence = 10L,
        )
        val merged = app.lever.mobile.store.LeverStore.mergeSessionRecord(mainSess, sparseIncoming)
        assertEquals(3, merged.contextResets?.size)
        assertEquals("Updated preview", merged.preview)
    }
}
