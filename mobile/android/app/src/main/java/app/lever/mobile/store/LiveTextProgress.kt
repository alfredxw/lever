package app.lever.mobile.store

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.PeerLiveProgressEvent

/** Live frames can update text only. Chat snapshots own item identity and lifecycle. */
internal class LiveTextProgress {
    private data class Key(val chat: String, val run: String, val item: String)
    private val revisions = LinkedHashMap<Key, Long>()

    fun clearDevice(deviceId: String) {
        val prefix = "$deviceId|"
        revisions.keys.removeAll { it.chat.startsWith(prefix) }
    }

    fun clearAll() {
        revisions.clear()
    }

    internal data class ApplyResult(
        val records: List<ArchiveRecord>,
        val runId: String,
        val itemId: String,
        val kind: String,
        val previousText: String,
        val nextText: String,
    )

    fun apply(chatKey: String, records: List<ArchiveRecord>, event: PeerLiveProgressEvent): List<ArchiveRecord>? =
        applyDetailed(chatKey, records, event)?.records

    fun applyDetailed(chatKey: String, records: List<ArchiveRecord>, event: PeerLiveProgressEvent): ApplyResult? {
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
        } else if (!patch.delta.isNullOrEmpty()) {
            // Checkpoint-anchored UTF-16 offset + delta: O(N) wire size.
            // If local text has not reached offset yet, skip without advancing
            // revisions so the next frame applies once the durable run arrives.
            val offset = patch.offset ?: 0
            if (offset < 0 || current.length < offset) return null
            val stitched = current.substring(0, offset) + patch.delta
            if (rev == 0L && stitched.length < current.length) return null
            stitched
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
        val nextRecords = records.toMutableList().also { it[index] = run.copy(items = updated) }
        return ApplyResult(
            records = nextRecords,
            runId = runId,
            itemId = patch.id,
            kind = patch.kind,
            previousText = current,
            nextText = next,
        )
    }

    companion object {
        /**
         * Prevents backwards text regression on active running items when an overlapping
         * 2s checkpoint or HTTP snapshot arrives behind live `run_progress` frames, ensuring
         * UTF-16 offset-anchored deltas never stall.
         */
        fun preserveActiveRunProgress(existing: ArchiveRecord, incoming: ArchiveRecord): ArchiveRecord {
            if (existing.kind != "run" || incoming.kind != "run" || existing.id != incoming.id) return incoming
            if (existing.status != "running" || incoming.status != "running") return incoming
            val prevItems = existing.items.orEmpty()
            val nextItems = incoming.items.orEmpty()
            if (prevItems.isEmpty() || nextItems.isEmpty()) return incoming
            val prevByKey = HashMap<Pair<String, String>, String>(prevItems.size)
            for (item in prevItems) {
                if (item.status == "running" && item.id.isNotBlank() && !item.text.isNullOrEmpty()) {
                    prevByKey[item.id to item.kind] = item.text
                }
            }
            if (prevByKey.isEmpty()) return incoming
            var mutated = false
            val mergedItems = nextItems.map { item ->
                if (item.status != "running" || item.id.isBlank()) return@map item
                val prevText = prevByKey[item.id to item.kind] ?: return@map item
                val nextText = item.text.orEmpty()
                if (prevText.length > nextText.length && prevText.startsWith(nextText)) {
                    mutated = true
                    item.copy(text = prevText)
                } else {
                    item
                }
            }
            return if (mutated) incoming.copy(items = mergedItems) else incoming
        }
    }
}
