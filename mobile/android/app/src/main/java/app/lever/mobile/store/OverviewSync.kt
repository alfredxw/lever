package app.lever.mobile.store

import app.lever.mobile.model.ArchiveRecord
import app.lever.mobile.model.PeerIndex
import app.lever.mobile.model.SyncCursor
import java.util.concurrent.ConcurrentHashMap

// A page started before a restore may carry a *higher* cursor from the previous database.
internal class HistoryRevisions {
    private val byDevice = ConcurrentHashMap<String, Long>()

    operator fun get(deviceId: String): Long = byDevice[deviceId] ?: 0L

    fun invalidate(deviceId: String): Long = byDevice.merge(deviceId, 1L, Long::plus)!!
}

internal enum class OverviewSyncDecision { APPLY, DISCARD, VERIFY, REPLACE }

internal fun PeerIndex.syncDecision(
    start: SyncCursor?,
    current: SyncCursor?,
    sentCursor: Boolean,
    fromCache: Boolean,
): OverviewSyncDecision {
    // A different sync has already superseded this response.
    if (current != start) return OverviewSyncDecision.DISCARD
    if (start == null) return OverviewSyncDecision.APPLY
    if (fromCache) return OverviewSyncDecision.DISCARD
    val next = syncCursor ?: return OverviewSyncDecision.APPLY
    if (next.epoch.isBlank() || next.sequence < 0 || (cursor != null && cursor != next.sequence)) {
        return OverviewSyncDecision.DISCARD
    }
    if (next.epoch != start.epoch) {
        return if (incremental == true) OverviewSyncDecision.DISCARD else OverviewSyncDecision.REPLACE
    }
    if (next.sequence >= start.sequence) return OverviewSyncDecision.APPLY
    // A full response also occurs when incremental history expired.
    // Only a live reset below the requested cursor proves a rewind.
    if (incremental == true) return OverviewSyncDecision.DISCARD
    if (!sentCursor) return OverviewSyncDecision.VERIFY
    return if (reset == true) OverviewSyncDecision.REPLACE else OverviewSyncDecision.DISCARD
}

internal fun PeerIndex.pendingRequests(
    start: List<ArchiveRecord>,
    current: List<ArchiveRecord>,
): List<ArchiveRecord> {
    val pending = requests.orEmpty().map { it.toRecord() }.filter { it.status == "pending" }
    if (start == current) return pending
    val previousIds = start.mapTo(HashSet()) { it.id }
    val currentIds = current.mapTo(HashSet()) { it.id }
    return pending.filter { (it.id in previousIds) == (it.id in currentIds) } +
        current.filter { it.id !in previousIds }
}
