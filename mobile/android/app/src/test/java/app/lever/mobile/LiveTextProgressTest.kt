package app.lever.mobile

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.PeerLiveProgressEvent
import app.lever.mobile.model.PeerTextProgress
import app.lever.mobile.model.RunItem
import app.lever.mobile.store.LiveTextProgress
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class LiveTextProgressTest {
    private val live = LiveTextProgress()
    private val item = RunItem(id = "cmd", kind = "tool", title = "ls", status = "running", text = "一")
    private val run = ArchiveRecord(kind = "run", id = "run", status = "running", items = listOf(item))
    private val patch = PeerTextProgress(id = "cmd", kind = "tool", rev = 3, text = "一二")

    private fun apply(record: ArchiveRecord, progress: PeerTextProgress = patch, chat: String = "mac|chat|0") =
        live.apply(chat, listOf(record), PeerLiveProgressEvent(runId = run.id, progress = progress))?.single()

    @Test fun lateOrEarlyFramesCannotCreateItemsOrRewriteFinalOutput() {
        assertNull(apply(run.copy(items = emptyList())))
        assertNull(apply(run.copy(id = "other")))
        assertNull(apply(run.copy(status = "completed")))
        assertNull(apply(run.copy(items = listOf(item.copy(status = "failed")))))
        assertNull(apply(run, patch.copy(kind = "text")))
        assertEquals(item.copy(text = "一二"), apply(run)?.items?.single())
        assertEquals("一", run.items?.single()?.text)
    }

    @Test fun revisionsIncludeUnchangedTextAndAreIsolatedByChatAndItem() {
        val updated = apply(run)!!
        assertNull(apply(updated, patch.copy(rev = 5)))
        assertNull(apply(updated, patch.copy(rev = 4, text = "old")))
        assertNull(apply(updated, patch.copy(rev = 5, text = "duplicate")))
        assertEquals("新", apply(updated, patch.copy(rev = 6, text = "新"))?.items?.single()?.text)
        assertEquals("一二", apply(run, chat = "other|chat|0")?.items?.single()?.text)
        val plan = run.copy(items = listOf(item.copy(id = "p", kind = "plan")))
        assertEquals("一二", apply(plan, patch.copy(id = "p", kind = "plan"))?.items?.single()?.text)
    }

    @Test fun legacyFramesOnlyExtendMatchingPrefixesAndDoNotDuplicate() {
        val legacy = patch.copy(rev = null, text = null, base = "一", append = "二")
        val updated = apply(run, legacy)!!
        assertNull(apply(updated, legacy))
        assertNull(apply(updated, legacy.copy(base = "其他")))
        assertNull(apply(updated, patch.copy(rev = 0, text = "短")))
        val appended = legacy.copy(base = null, append = "一二三")
        assertEquals("一二三", apply(updated, appended)?.items?.single()?.text)
    }
}
