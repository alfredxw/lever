package app.lever.mobile

import app.lever.mobile.model.PeerHistory
import app.lever.mobile.model.PeerIndex
import app.lever.mobile.model.SyncCursor
import app.lever.mobile.store.HistoryRevisions
import app.lever.mobile.store.LeverStore
import app.lever.mobile.store.OverviewSyncDecision.*
import app.lever.mobile.store.pendingRequests
import app.lever.mobile.store.syncDecision
import org.junit.Assert.assertEquals
import org.junit.Test

class OverviewSyncTest {
    private val saved = SyncCursor("E", 1000)
    private val old = PeerHistory.Request("old", status = "pending")
    private val fresh = PeerHistory.Request("fresh", status = "pending")
    private val restored = PeerIndex(syncCursor = SyncCursor("E", 400), reset = true, requests = listOf(old))

    @Test
    fun onlyConfirmedLiveRewindsReplaceTheIndex() {
        val full = restored.copy(reset = false)
        assertEquals(REPLACE, restored.syncDecision(saved, saved, sentCursor = true, fromCache = false))
        assertEquals(VERIFY, full.syncDecision(saved, saved, sentCursor = false, fromCache = false))
        assertEquals(DISCARD, full.syncDecision(saved, saved, sentCursor = true, fromCache = false))
        assertEquals(DISCARD, restored.syncDecision(saved, saved, sentCursor = true, fromCache = true))
        assertEquals(DISCARD, restored.copy(incremental = true).syncDecision(saved, saved, true, false))
        assertEquals(DISCARD, restored.copy(cursor = 999).syncDecision(saved, saved, true, false))
        assertEquals(DISCARD, restored.syncDecision(saved, null, true, false))
        assertEquals(listOf(old.toRecord()), restored.pendingRequests(emptyList(), emptyList()))
        val recovered = PeerIndex(syncCursor = SyncCursor("E", 401), incremental = true)
        assertEquals(APPLY, recovered.syncDecision(restored.syncCursor, restored.syncCursor, true, false))
    }

    @Test
    fun staleFullResponsesCannotUndoAnAdvanceOrEpochChange() {
        val start = SyncCursor("E", 40)
        val advanced = SyncCursor("E", 42)
        val delayed = restored.copy(syncCursor = SyncCursor("E", 41))
        val other = restored.copy(syncCursor = SyncCursor("F", 1))
        val next = PeerIndex(syncCursor = SyncCursor("E", 1001), incremental = true)
        assertEquals(APPLY, next.syncDecision(saved, saved, true, false))
        assertEquals(APPLY, next.copy(incremental = false).syncDecision(saved, saved, false, false))
        assertEquals(REPLACE, other.syncDecision(saved, saved, true, false))
        assertEquals(DISCARD, next.syncDecision(saved, other.syncCursor, true, false))
        assertEquals(DISCARD, next.syncDecision(saved, restored.syncCursor, true, false))
        assertEquals(DISCARD, delayed.syncDecision(start, advanced, true, false))
        assertEquals(APPLY, delayed.syncDecision(start, start, true, false))
        val pending = delayed.pendingRequests(listOf(old.toRecord()), listOf(fresh.toRecord()))
        assertEquals(listOf(fresh.toRecord()), pending)
    }

    @Test
    fun preRestorePagesCannotResolvePendingApprovalsOnTheRestoredHost() {
        val revisions = HistoryRevisions()
        val before = revisions["primary"]
        val other = revisions["other"]
        val pending = old.toRecord()
        val resolved = pending.copy(status = "answered")
        fun applyPage(revision: Long) =
            if (revisions["primary"] != revision) pending
            else LeverStore.mergeRecordsDiff(listOf(pending), listOf(resolved), isOlderPage = true).merged.single()
        assertEquals(resolved, applyPage(before))
        revisions.invalidate("primary")
        assertEquals(pending, applyPage(before))
        assertEquals(resolved, applyPage(revisions["primary"]))
        assertEquals(other, revisions["other"])
    }
}
