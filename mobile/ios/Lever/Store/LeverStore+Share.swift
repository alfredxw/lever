import Foundation

struct PendingSharedIntake: Identifiable, Equatable, Sendable {
    let id: UUID
    let deviceId: String
    let agentId: String
    let batchId: String
    let items: [SharedInboxItem]
    let sharedText: String?
    let truncatedCount: Int
}

extension LeverStore {
    func handleIncomingShareURL(_ url: URL) {
        guard let batchId = LeverSharedInboxStore.parseBatchId(from: url) else { return }
        if isBootstrapping {
            pendingShareBatchId = batchId
            return
        }
        guard isPaired else {
            pendingShareBatchId = batchId
            showBanner(
                L("请先连接电脑后再分享到 Agent", "Connect a computer first to share to an Agent"),
                actionLabel: nil,
                tone: .info,
                action: nil
            )
            return
        }
        presentShareBatch(id: batchId)
    }

    func consumePendingShareBatchIfNeeded() {
        guard !isBootstrapping, isPaired, let batchId = pendingShareBatchId else { return }
        pendingShareBatchId = nil
        presentShareBatch(id: batchId)
    }

    func presentShareBatch(id: String) {
        guard let batch = LeverSharedInboxStore.loadBatch(id: id) else {
            showBanner(
                L("分享内容已过期或不可读取", "Shared content expired or could not be read"),
                actionLabel: nil,
                tone: .error,
                action: nil
            )
            return
        }
        if let previous = pendingShareBatch, previous.id != batch.id {
            LeverSharedInboxStore.deleteBatch(id: previous.id)
        }
        pendingShareBatch = batch
        Haptics.light()
        let activeIds: Set<String> = [batch.id, pendingSharedIntake?.batchId].compactMap { $0 }.reduce(into: Set<String>()) { $0.insert($1) }
        Task.detached(priority: .utility) {
            LeverSharedInboxStore.pruneExpiredBatches(excluding: activeIds)
        }
    }

    func removeItemFromPendingShareBatch(itemId: String) {
        guard let current = pendingShareBatch else { return }
        Haptics.light()
        if let updated = LeverSharedInboxStore.removeItem(batchId: current.id, itemId: itemId) {
            pendingShareBatch = updated
        } else {
            pendingShareBatch = nil
        }
    }

    func cancelPendingShareBatch() {
        guard let current = pendingShareBatch else { return }
        pendingShareBatch = nil
        LeverSharedInboxStore.deleteBatch(id: current.id)
    }

    func commitShareBatch(to row: AgentFeedRow) {
        guard let batch = pendingShareBatch else { return }
        Haptics.light()
        lastSharedAgentKey = row.id

        if let stale = pendingSharedIntake, stale.batchId != batch.id {
            LeverSharedInboxStore.deleteBatch(id: stale.batchId)
        }

        pendingSharedIntake = PendingSharedIntake(
            id: UUID(),
            deviceId: row.device.id,
            agentId: row.agentId,
            batchId: batch.id,
            items: batch.items,
            sharedText: batch.sharedText,
            truncatedCount: batch.truncatedCount
        )
        pendingShareBatch = nil

        let route: ChatRoute
        if shouldDefaultToAllTopics(deviceId: row.device.id, agentId: row.agentId) {
            route = ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: nil,
                isPrivate: false,
                initialTopicId: nil,
                scope: .allTopics
            )
        } else {
            route = ChatRoute(
                deviceId: row.device.id,
                agentId: row.agentId,
                chatId: row.latestChat?.id,
                isPrivate: row.isPrivate,
                initialTopicId: nil
            )
        }
        pendingNavigationRoute = route
    }

    func clearPendingShareState(deleteStagedFiles: Bool) {
        if deleteStagedFiles {
            if let batch = pendingShareBatch {
                LeverSharedInboxStore.deleteBatch(id: batch.id)
            }
            if let intake = pendingSharedIntake {
                LeverSharedInboxStore.deleteBatch(id: intake.batchId)
            }
            if let buffered = pendingShareBatchId {
                LeverSharedInboxStore.deleteBatch(id: buffered)
            }
        }
        pendingShareBatch = nil
        pendingSharedIntake = nil
        pendingShareBatchId = nil
    }
}
