package app.lever.mobile.store

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.PeerLiveProgressEvent

/** Live frames can update text only. Chat snapshots own item identity and lifecycle. */
internal class LiveTextProgress {
    private data class Key(val chat: String, val run: String, val item: String)
    private val revisions = LinkedHashMap<Key, Long>()

    fun apply(chatKey: String, records: List<ArchiveRecord>, event: PeerLiveProgressEvent): List<ArchiveRecord>? {
        val patch = event.progress ?: return null
        val runId = event.runId ?: return null
        if (runId.isBlank() || patch.id.isBlank() || patch.kind.isBlank()) return null
        val index = records.indexOfFirst { it.kind == "run" && it.id == runId && it.status == "running" }
        if (index < 0) return null
        val run = records[index]
        val items = run.items ?: return null
        val itemIndex = items.indexOfFirst { it.id == patch.id && it.kind == patch.kind && it.status == "running" }
        if (itemIndex < 0) return null

        val key = Key(chatKey, runId, patch.id)
        val rev = patch.rev ?: 0
        if (rev < 0 || (rev > 0 && rev <= (revisions[key] ?: 0))) return null
        val item = items[itemIndex]
        val current = item.text.orEmpty()
        val next = if (!patch.text.isNullOrEmpty()) {
            if (rev == 0L && patch.text.length < current.length) return null
            patch.text
        } else {
            val base = patch.base.orEmpty()
            val full = base + patch.append.orEmpty()
            if (!current.startsWith(base) || !full.startsWith(current)) return null
            full
        }
        // A snapshot may already contain the same text. Still fence off older frames.
        if (rev > 0) {
            revisions.remove(key)
            revisions[key] = rev
            if (revisions.size > 512) revisions.remove(revisions.keys.first())
        }
        if (current == next) return null
        val updated = items.toMutableList()
        updated[itemIndex] = item.copy(text = next)
        return records.toMutableList().also { it[index] = run.copy(items = updated) }
    }
}
