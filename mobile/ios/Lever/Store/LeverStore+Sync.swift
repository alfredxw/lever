import Foundation
import os

extension LeverStore {
    // MARK: - Sync Engine (Change-Gated + Backend Progressive Pagination)

    func refreshAll(silent: Bool = false, forceReconnect: Bool = false) async {
        guard isPaired else { return }
        if inFlightRefresh {
            pendingRefresh = true
            if !silent { pendingRefreshSilent = false }
            if forceReconnect { pendingRefreshForceReconnect = true }
            if !silent, let task = inFlightRefreshTask {
                await task.value
            }
            return
        }
        let revision = workspaceRevision
        inFlightRefresh = true
        let task = Task<Void, Never> { @MainActor [weak self] in
            guard let self else { return }
            await self.runRefreshLoop(
                initialSilent: silent,
                initialForceReconnect: forceReconnect,
                revision: revision
            )
        }
        inFlightRefreshTask = task
        await task.value
    }

    private func runRefreshLoop(initialSilent: Bool, initialForceReconnect: Bool, revision: Int) async {
        guard revision == workspaceRevision else { return }
        inFlightRefresh = true
        var currentSilent = initialSilent
        var currentForceReconnect = initialForceReconnect
        defer {
            if revision == workspaceRevision {
                inFlightRefresh = false
                inFlightRefreshTask = nil
                isSyncing = false
                pendingRefresh = false
                pendingRefreshSilent = true
                pendingRefreshForceReconnect = false
            }
        }
        while isPaired && revision == workspaceRevision {
            if !currentSilent { isSyncing = true }
            if currentForceReconnect {
                await bridge.prepareReconnect(forceRestart: true)
                guard revision == workspaceRevision else { return }
            }
            await performSingleRefresh(
                silent: currentSilent,
                forceFullOverview: !currentSilent && currentForceReconnect,
                revision: revision
            )
            guard revision == workspaceRevision else { return }
            if !currentSilent {
                await refreshScriptDecisions()
            }
            onWorksRefreshRequested?(currentForceReconnect || !currentSilent)
            if pendingRefresh {
                currentSilent = pendingRefreshSilent
                currentForceReconnect = pendingRefreshForceReconnect
                pendingRefresh = false
                pendingRefreshSilent = true
                pendingRefreshForceReconnect = false
                continue
            }
            break
        }
    }

    private func performSingleRefresh(silent: Bool, forceFullOverview: Bool = false, revision: Int) async {
        do {
            let hasPendingWrites = !pendingReadSyncByDevice.isEmpty
                || !pendingClearSyncByDevice.isEmpty
                || !pendingPinSyncByDevice.isEmpty
            let cachedSpacePath = spacePath
            let cachedHosts = hostDevices.filter { !$0.revoked }

            // Warm parallel path: when workspace identity and hosts are already cached and there
            // are no local read/clear/pin writes to flush first, fire `/api/me`, `/devices`,
            // cursors, host overviews, and the currently visible conversation concurrently in 1 RTT
            // instead of waiting through a 5-step serial waterfall.
            if !hasPendingWrites, let sPath = cachedSpacePath, !cachedHosts.isEmpty {
                let cachedHostIDs = Set(cachedHosts.map(\.id))
                let snapshotActiveAgentKey = activeAgentTopicsKey
                let snapshotActiveChatKey = activeChatKey
                let snapshotActiveTopicId = activeTopicId

                async let meResult: Result<AccountInfo, Error> = {
                    do {
                        let me: AccountInfo = try await bridge.request("GET", path: "/api/me")
                        return .success(me)
                    } catch {
                        return .failure(error)
                    }
                }()
                async let devicesResult: Result<[DeviceInfo], Error> = {
                    do {
                        let fetched: [DeviceInfo] = try await bridge.request("GET", path: "\(sPath)/devices")
                        return .success(fetched)
                    } catch {
                        return .failure(error)
                    }
                }()
                async let indexSummary = syncHostIndices(
                    cachedHosts,
                    spacePath: sPath,
                    forceFull: forceFullOverview,
                    revision: revision
                )
                async let activeRefreshDone: Void = refreshActiveConversation(
                    spacePath: sPath,
                    activeAgentKey: snapshotActiveAgentKey,
                    activeChatKey: snapshotActiveChatKey,
                    activeTopicId: snapshotActiveTopicId,
                    schedulePreloads: false
                )

                // Apply /devices as soon as it returns so online status flips in UI immediately
                // without waiting behind slower host overviews or active chat payloads.
                let devicesRes = await devicesResult
                guard revision == workspaceRevision else { return }

                var projectionsDirty = false
                var anyDataChanged = false
                var devicesError: Error? = nil
                switch devicesRes {
                case .success(let fetchedDevices):
                    if applyFetchedDevices(fetchedDevices) {
                        anyDataChanged = true
                        invalidateAllProjections()
                    }
                    syncActiveChatWatch()
                case .failure(let err):
                    devicesError = err
                }

                let (meRes, initialIndex, _) = await (
                    meResult, indexSummary, activeRefreshDone
                )
                guard revision == workspaceRevision else { return }

                if initialIndex.changed {
                    anyDataChanged = true
                    if !initialIndex.alreadyInvalidated {
                        projectionsDirty = true
                    }
                }
                var anyHostSucceeded = initialIndex.anySucceeded
                var effectiveSpacePath = sPath

                switch meRes {
                case .success(let me):
                    if account != me {
                        account = me
                        db.saveKV(me, forKey: "account")
                    }
                    if let updatedPath = spacePath, !updatedPath.isEmpty {
                        effectiveSpacePath = updatedPath
                    }
                case .failure(let err):
                    if !anyHostSucceeded {
                        throw err
                    }
                }

                if let devicesError, !anyHostSucceeded {
                    throw devicesError
                }

                // Sync any newly paired hosts, space changes, or hosts whose initial parallel
                // overview failed (e.g. cold-start direct peer before /devices populated Go's
                // MobileDirectory) and are now reported online.
                let latestHosts = hostDevices.filter { !$0.revoked }
                let hostsToSync: [DeviceInfo] = (effectiveSpacePath != sPath)
                    ? latestHosts
                    : latestHosts.filter { host in
                        !cachedHostIDs.contains(host.id)
                            || (initialIndex.failedHostIds.contains(host.id) && host.online)
                    }
                if !hostsToSync.isEmpty {
                    let extra = await syncHostIndices(
                        hostsToSync,
                        spacePath: effectiveSpacePath,
                        forceFull: forceFullOverview,
                        revision: revision
                    )
                    guard revision == workspaceRevision else { return }
                    if extra.changed {
                        anyDataChanged = true
                        if !extra.alreadyInvalidated { projectionsDirty = true }
                    }
                    if extra.anySucceeded { anyHostSucceeded = true }
                } else if latestHosts.isEmpty {
                    anyHostSucceeded = true
                }

                if projectionsDirty {
                    invalidateAllProjections()
                }
                syncActiveChatWatch()

                let activeDeviceId: String? = {
                    if let agentKey = activeAgentTopicsKey, activeTopicId == nil, let colon = agentKey.firstIndex(of: ":") {
                        return String(agentKey[..<colon])
                    }
                    if let key = activeChatKey, let parsed = parseChatKey(key) {
                        return parsed.deviceId
                    }
                    return nil
                }()
                let activeDeviceRecovered = activeDeviceId.map { devId in
                    (initialIndex.failedHostIds.contains(devId) || hasActiveConversationLoadError)
                        && latestHosts.contains { $0.id == devId && $0.online }
                } ?? false

                // If the user switched conversations while in flight, or the active conversation's
                // device only became routable after /devices finished, refresh it now.
                if activeAgentTopicsKey != snapshotActiveAgentKey
                    || activeChatKey != snapshotActiveChatKey
                    || activeTopicId != snapshotActiveTopicId
                    || activeDeviceRecovered {
                    await refreshActiveConversation(
                        spacePath: effectiveSpacePath,
                        activeAgentKey: activeAgentTopicsKey,
                        activeChatKey: activeChatKey,
                        activeTopicId: activeTopicId,
                        schedulePreloads: true
                    )
                } else {
                    schedulePostRefreshPreloads(
                        spacePath: effectiveSpacePath,
                        activeAgentKey: activeAgentTopicsKey,
                        activeChatKey: activeChatKey,
                        activeTopicId: activeTopicId
                    )
                }
                guard revision == workspaceRevision else { return }

                openPendingActivity()
                consumePendingPushNotice()
                updateLiveActivity()
                if !silent || anyDataChanged || lastSyncAt == nil {
                    lastSyncAt = Date()
                }
                if anyHostSucceeded {
                    if errorMessage != nil {
                        errorMessage = nil
                    }
                } else if !silent && errorMessage == nil {
                    errorMessage = L("暂时无法连接到设备", "Unable to connect to device right now")
                }
                return
            }

            // Cold or pending-write path: resolve space/devices and flush local state writes first,
            // then still run host index sync and active conversation refresh concurrently.
            let me: AccountInfo = try await bridge.request("GET", path: "/api/me")
            guard revision == workspaceRevision else { return }
            if account != me {
                account = me
                db.saveKV(me, forKey: "account")
            }

            guard let sPath = spacePath else { return }

            var projectionsDirty = false
            var anyDataChanged = false

            let fetchedDevices: [DeviceInfo] = try await bridge.request("GET", path: "\(sPath)/devices")
            guard revision == workspaceRevision else { return }
            if applyFetchedDevices(fetchedDevices) {
                projectionsDirty = true
                anyDataChanged = true
            }

            if hasPendingWrites {
                await flushPendingStateSync(spacePath: sPath)
                guard revision == workspaceRevision else { return }
            }

            let targetHosts = hostDevices.filter { !$0.revoked }
            let snapAgentKey = activeAgentTopicsKey
            let snapChatKey = activeChatKey
            let snapTopicId = activeTopicId

            async let indexSummary = syncHostIndices(
                targetHosts,
                spacePath: sPath,
                forceFull: forceFullOverview,
                revision: revision
            )
            async let activeDone: Void = refreshActiveConversation(
                spacePath: sPath,
                activeAgentKey: snapAgentKey,
                activeChatKey: snapChatKey,
                activeTopicId: snapTopicId,
                schedulePreloads: false
            )
            let (idxRes, _) = await (indexSummary, activeDone)
            guard revision == workspaceRevision else { return }
            if idxRes.changed {
                anyDataChanged = true
                if !idxRes.alreadyInvalidated { projectionsDirty = true }
            }
            let anyHostSucceeded = targetHosts.isEmpty || idxRes.anySucceeded

            if projectionsDirty {
                invalidateAllProjections()
            }
            syncActiveChatWatch()
            schedulePostRefreshPreloads(
                spacePath: sPath,
                activeAgentKey: activeAgentTopicsKey,
                activeChatKey: activeChatKey,
                activeTopicId: activeTopicId
            )

            openPendingActivity()
            consumePendingPushNotice()
            updateLiveActivity()
            if !silent || anyDataChanged || lastSyncAt == nil {
                lastSyncAt = Date()
            }
            if anyHostSucceeded {
                if errorMessage != nil {
                    errorMessage = nil
                }
            } else if !silent && errorMessage == nil {
                errorMessage = L("暂时无法连接到设备", "Unable to connect to device right now")
            }
        } catch {
            if !silent && revision == workspaceRevision && !(error is CancellationError) {
                errorMessage = error.localizedDescription
            }
        }
    }

    private func applyFetchedDevices(_ fetchedDevices: [DeviceInfo]) -> Bool {
        // Sync isolated RTT telemetry without touching `@Observable var devices` when
        // projection-relevant fields did not change (prevents 1ms ping jitter from
        // invalidating Root, Feed, Chat, and every visible RunTurnView).
        var rttUpdates: [String: Int64?] = Dictionary(minimumCapacity: fetchedDevices.count)
        var rttChanged = (deviceRttMsById.count != fetchedDevices.count)
        for dev in fetchedDevices {
            rttUpdates[dev.id] = dev.rttMs
            if !rttChanged {
                if let existingEntry = deviceRttMsById[dev.id] {
                    if existingEntry != dev.rttMs {
                        rttChanged = true
                    }
                } else {
                    rttChanged = true
                }
            }
        }
        if rttChanged {
            deviceRttMsById = rttUpdates
        }

        let devicesProjectionChanged = devices.count != fetchedDevices.count
            || zip(devices, fetchedDevices).contains { !$0.isProjectionEqual(to: $1) }
        guard devicesProjectionChanged else {
            return false
        }

        let oldIds = Set(hostDevices.map(\.id))
        devices = fetchedDevices
        db.saveKV(fetchedDevices, forKey: "devices")
        let activeIds = Set(hostDevices.map(\.id))
        let removedIds = oldIds.subtracting(activeIds)
        if !removedIds.isEmpty {
            purgeRemovedDevicesState(removedIds: removedIds, retaining: activeIds, deleteDatabaseScopes: true)
            worksStore?.pruneRemovedDevices(keeping: activeIds)
        }
        return true
    }

    /// Prunes only removed devices from in-memory maps and persisted KV caches while keeping
    /// remaining (including offline) hosts' local state and caches completely intact.
    func pruneRemovedDevicesInMemory(retaining retained: Set<String>) {
        var knownIds = Set(hostDevices.map(\.id))
        knownIds.formUnion(indexByDevice.keys)
        knownIds.formUnion(liveRunsByDevice.keys)
        knownIds.formUnion(overviewRunsByDevice.keys)
        knownIds.formUnion(overviewRequestsByDevice.keys)
        knownIds.formUnion(delegationSettingsByDevice.keys)
        knownIds.formUnion(permissionSettingsByDevice.keys)
        knownIds.formUnion(usageOverviewByDevice.keys)
        knownIds.formUnion(providersByDevice.keys)
        knownIds.formUnion(starredModelsByDevice.keys)
        knownIds.formUnion(syncCursorByDevice.keys)
        knownIds.formUnion(directPeerEndpoints.keys)
        for key in chatRecordsByKey.keys {
            if let devId = parseChatKey(key)?.deviceId {
                knownIds.insert(devId)
            }
        }
        let removedIds = knownIds.subtracting(retained)
        let filteredDevices = devices.filter { $0.role == "controller" || retained.contains($0.id) }
        if filteredDevices != devices {
            devices = filteredDevices
            db.saveKV(devices, forKey: "devices")
        }
        let filteredRtt = deviceRttMsById.filter { retained.contains($0.key) }
        if filteredRtt.count != deviceRttMsById.count {
            deviceRttMsById = filteredRtt
        }
        directPeerEndpoints = directPeerEndpoints.filter { retained.contains($0.key) }
        if !removedIds.isEmpty {
            purgeRemovedDevicesState(removedIds: removedIds, retaining: retained, deleteDatabaseScopes: false)
        }
        // Clear active route pointers only if they belonged to a removed device.
        if let activeKey = activeChatKey, let parsed = parseChatKey(activeKey), !retained.contains(parsed.deviceId) {
            activeChatKey = nil
            activeTopicId = nil
            if activeWatchedChatTarget?.deviceId == parsed.deviceId {
                activeWatchedChatTarget = nil
            }
        }
        if let activeAgent = activeAgentTopicsKey,
           let colon = activeAgent.firstIndex(of: ":"),
           !retained.contains(String(activeAgent[..<colon])) {
            activeAgentTopicsKey = nil
            activeTopicId = nil
        }
        if let pendingRoute = pendingNavigationRoute, !retained.contains(pendingRoute.deviceId) {
            pendingNavigationRoute = nil
        }
        workspaceRevision &+= 1
        bridge.invalidateRequests()
        invalidateAllProjections()
        updateLiveActivity()
    }

    private func purgeRemovedDevicesState(
        removedIds: Set<String>,
        retaining activeIds: Set<String>,
        deleteDatabaseScopes: Bool
    ) {
        var delegationChanged = false
        var permissionChanged = false
        var usageChanged = false
        var syncCursorChanged = false
        var providersChanged = false
        var starredChanged = false
        var agentSelChanged = false
        var sessSelChanged = false

        for removedId in removedIds {
            if liveRunsByDevice.removeValue(forKey: removedId) != nil {
                attentionStateVersion &+= 1
            }
            trackedActiveRunsByKey = trackedActiveRunsByKey.filter { $0.value.deviceId != removedId }
            recentTerminalRuns.removeAll { $0.meta.deviceId == removedId }
            overviewRunsByDevice.removeValue(forKey: removedId)
            overviewRequestsByDevice.removeValue(forKey: removedId)
            scriptDecisionsByDevice.removeValue(forKey: removedId)
            if delegationSettingsByDevice.removeValue(forKey: removedId) != nil { delegationChanged = true }
            if permissionSettingsByDevice.removeValue(forKey: removedId) != nil { permissionChanged = true }
            if usageOverviewByDevice.removeValue(forKey: removedId) != nil { usageChanged = true }
            usageLoadingDevices.remove(removedId)
            usageErrorByDevice.removeValue(forKey: removedId)
            usageUnsupportedDevices.remove(removedId)
            usageLastFetchedAt.removeValue(forKey: removedId)
            agentTopicsUnsupportedDevices.remove(removedId)
            let devColonPrefix = "\(removedId):"
            loadingAgentTopicsKeys = loadingAgentTopicsKeys.filter { !$0.hasPrefix(devColonPrefix) }
            loadingOlderAgentTopicsKeys = loadingOlderAgentTopicsKeys.filter { !$0.hasPrefix(devColonPrefix) }
            agentTopicsLoadErrorByKey = agentTopicsLoadErrorByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            hasMoreAgentTopicsByKey = hasMoreAgentTopicsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            agentTopicsNextBeforeByKey = agentTopicsNextBeforeByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            agentTopicsSignalsByKey = agentTopicsSignalsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            dirtyOccludedAgentTopicsKeys = dirtyOccludedAgentTopicsKeys.filter { !$0.hasPrefix(devColonPrefix) }
            agentUnreadSignalsByKey = agentUnreadSignalsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            unreadTopicIdsByAgent = unreadTopicIdsByAgent.filter { !$0.key.hasPrefix(devColonPrefix) }
            unreadMainChatIdsByAgent = unreadMainChatIdsByAgent.filter { !$0.key.hasPrefix(devColonPrefix) }
            activeWatchedSessionIdsByDevice.removeValue(forKey: removedId)
            deviceDataSignalsById.removeValue(forKey: removedId)
            deviceAgentsSignalsById.removeValue(forKey: removedId)
            canonicalMainChatByAgentKey = canonicalMainChatByAgentKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            agentCanonicalChatSignalsByKey = agentCanonicalChatSignalsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            agentTopicsSnapshotCache = agentTopicsSnapshotCache.filter { !$0.key.hasPrefix(devColonPrefix) }
            remoteTargetsByDevice.removeValue(forKey: removedId)
            comparisonResultsByKey = comparisonResultsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            comparisonErrorByKey = comparisonErrorByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            skillsByScopeKey = skillsByScopeKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            realtimeSessionMutationsByKey = realtimeSessionMutationsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            localIndexOverlayMutationsByKey = localIndexOverlayMutationsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            localLiveRunMutationsByKey = localLiveRunMutationsByKey.filter { !$0.key.hasPrefix(devColonPrefix) }
            pushCompletionHints.removeAll { $0.deviceId == removedId }
            var chatsToForget = Set<String>()
            for old in indexByDevice[removedId] ?? [] where old.kind == "chat" {
                chatsToForget.insert(old.id)
            }
            for key in Array(chatRecordsByKey.keys) {
                if let parsed = parseChatKey(key), parsed.deviceId == removedId {
                    chatsToForget.insert(parsed.chatId)
                }
            }
            for chatId in chatsToForget {
                forgetHistory(device: removedId, chat: chatId)
            }
            let devPipePrefix = "\(removedId)|"
            mainChatNeedsRefreshByKey = mainChatNeedsRefreshByKey.filter { !$0.hasPrefix(devPipePrefix) }
            for (tKey, task) in targetedChatRefreshTaskByKey where tKey.hasPrefix(devPipePrefix) {
                task.cancel()
                targetedChatRefreshTaskByKey.removeValue(forKey: tKey)
            }
            for (dKey, task) in delegationRefreshTaskByKey where dKey.hasPrefix(devPipePrefix) {
                task.cancel()
                delegationRefreshTaskByKey.removeValue(forKey: dKey)
            }
            indexByDevice.removeValue(forKey: removedId)
            targetedIndexSyncTaskByDevice.removeValue(forKey: removedId)?.cancel()
            deviceIndexSyncQueuesByDevice.removeValue(forKey: removedId)?.cancel()
            if syncCursorByDevice.removeValue(forKey: removedId) != nil { syncCursorChanged = true }
            if providersByDevice.removeValue(forKey: removedId) != nil { providersChanged = true }
            if starredModelsByDevice.removeValue(forKey: removedId) != nil { starredChanged = true }
            removeComposerDrafts(forDevice: removedId)
            removeLastExitedChats(forDevice: removedId)
            removeAgentOrderState(forDevice: removedId)
            removeTopicPinState(forDevice: removedId)
            if rememberedSelectionsByAgent.keys.contains(where: { $0.hasPrefix(devColonPrefix) }) {
                rememberedSelectionsByAgent = rememberedSelectionsByAgent.filter { !$0.key.hasPrefix(devColonPrefix) }
                agentSelChanged = true
            }
            if rememberedSelectionsBySession.keys.contains(where: { $0.hasPrefix(devColonPrefix) }) {
                rememberedSelectionsBySession = rememberedSelectionsBySession.filter { !$0.key.hasPrefix(devColonPrefix) }
                sessSelChanged = true
            }
            if deleteDatabaseScopes {
                db.deleteScope("index:\(removedId)")
                db.deleteScope("priv:\(removedId)")
                db.deleteKV("index_cursor:\(removedId)")
            }
        }

        if delegationChanged { db.saveKV(delegationSettingsByDevice, forKey: "delegation_settings_by_device") }
        if permissionChanged { db.saveKV(permissionSettingsByDevice, forKey: "permission_settings_by_device") }
        if usageChanged { db.saveKV(usageOverviewByDevice, forKey: "usage_overview_by_device") }
        if syncCursorChanged { db.saveKV(syncCursorByDevice, forKey: "sync_cursor_by_device") }
        if providersChanged { db.saveKV(providersByDevice, forKey: "providers_by_device") }
        if starredChanged { db.saveKV(starredModelsByDevice, forKey: "starred_models") }
        if agentSelChanged { db.saveKV(rememberedSelectionsByAgent, forKey: "composer_selections") }
        if sessSelChanged { db.saveKV(rememberedSelectionsBySession, forKey: "composer_session_selections") }
        if deleteDatabaseScopes {
            db.retainDeviceScopes(activeIds)
        }
    }

    private func syncHostIndices(
        _ hosts: [DeviceInfo],
        spacePath sPath: String,
        forceFull: Bool = false,
        revision: Int
    ) async -> (changed: Bool, alreadyInvalidated: Bool, anySucceeded: Bool, failedHostIds: Set<String>) {
        guard !hosts.isEmpty else { return (false, false, true, []) }
        var changed = false
        var anySucceeded = false
        var failedHostIds = Set<String>()
        var invalidatedAllChangedHosts = true
        await withTaskGroup(of: (String, IndexSyncResult).self) { group in
            for host in hosts {
                let hostId = host.id
                group.addTask { @MainActor [weak self] in
                    guard let self, revision == self.workspaceRevision else { return (hostId, .failed) }
                    return (hostId, await self.syncDeviceIndex(deviceId: hostId, spacePath: sPath, forceFull: forceFull))
                }
            }
            for await (hostId, result) in group {
                if result.changed {
                    changed = true
                    if revision == workspaceRevision {
                        let affectsTimelines = result.indexChanged || result.overlayChanged || (result.affectedChatIds?.isEmpty == false)
                        invalidateDeviceProjections(
                            deviceId: hostId,
                            invalidateTimelines: affectsTimelines,
                            bumpDeviceSignal: result.indexChanged || result.overlayChanged,
                            affectedChatIds: result.affectedChatIds,
                            agentsChanged: result.agentsChanged,
                            rebuildFeed: result.feedNeedsRebuild
                        )
                    } else {
                        invalidatedAllChangedHosts = false
                    }
                }
                if result.succeeded {
                    anySucceeded = true
                } else {
                    failedHostIds.insert(hostId)
                }
            }
        }
        return (changed, changed && invalidatedAllChangedHosts, anySucceeded, failedHostIds)
    }

    private func refreshActiveConversation(
        spacePath sPath: String,
        activeAgentKey: String?,
        activeChatKey: String?,
        activeTopicId: String?,
        schedulePreloads: Bool
    ) async {
        if let agentKey = activeAgentKey,
           activeTopicId == nil,
           let colon = agentKey.firstIndex(of: ":") {
            let devId = String(agentKey[..<colon])
            let agId = String(agentKey[agentKey.index(after: colon)...])
            await loadAgentTopics(deviceId: devId, agentId: agId, showLoading: false)
        } else if let key = activeChatKey {
            if let tid = activeTopicId,
               let parsed = parseChatKey(key) {
                await refreshTopic(
                    deviceId: parsed.deviceId,
                    chatId: parsed.chatId,
                    isPrivate: parsed.isPrivate,
                    topicId: tid,
                    spacePath: sPath,
                    showLoading: false
                )
            } else {
                await refreshChatByKey(key, spacePath: sPath, showLoading: false)
                if schedulePreloads {
                    scheduleChatTopicPrefetch(forChatKey: key, spacePath: sPath)
                }
            }
        } else if schedulePreloads {
            scheduleFeedPreload(spacePath: sPath)
        }
    }

    private func schedulePostRefreshPreloads(
        spacePath sPath: String,
        activeAgentKey: String?,
        activeChatKey: String?,
        activeTopicId: String?
    ) {
        if activeAgentKey != nil && activeTopicId == nil {
            return
        }
        if let key = activeChatKey {
            if activeTopicId == nil {
                scheduleChatTopicPrefetch(forChatKey: key, spacePath: sPath)
            }
        } else {
            scheduleFeedPreload(spacePath: sPath)
        }
        refreshMasterChatDelegationsIfNeeded()
    }

    func hasNativeOwner(_ deviceId: String) -> Bool {
        guard let node = devices.first(where: { $0.id == deviceId })?.node else { return false }
        return node.supportsChat && ["chat", "workspace", "admin"].contains(node.accessLevel)
    }

    private struct HistoryPage {
        let records: [ArchiveRecord]
        let queuedRuns: [ArchiveRecord]
        let comparisons: [ComparisonRecord]
        let delegations: ChatDelegationsSpec?
        let hasMore: Bool?
        let nextBefore: Int64?
        let minEntrySequence: Int64?
        let fromCache: Bool
        let windowRunIds: Set<String>?
        let windowMinSequence: Int64?
    }

    private func isUnknownDeviceError(_ error: Error) -> Bool {
        if case LeverCoreError.http(404, let msg) = error {
            return msg.localizedCaseInsensitiveContains("unknown device")
        }
        return false
    }

    private func ownerHistory(device: String, space: String, chat: String, topic: String? = nil, before: Int64? = nil, after: Int64 = 0) async throws -> HistoryPage {
        let resource = topic.map { "sessions/\($0)/runs" } ?? "chats/\(chat)"
        var path = "\(space)/nodes/\(device)/\(resource)?limit=\(pageSize)&before=\(before ?? 0)&steps=lazy"
        if after > 0 {
            path += "&after=\(after)"
        }
        do {
            let result: (value: PeerHistory, fromCache: Bool) = try await bridge.requestWithSource("GET", path: path)
            let page = result.value
            if !result.fromCache, let cur = page.syncCursor {
                // Only overview syncs may advance `syncCursorByDevice`; advancing it from a
                // single-chat/topic fetch would skip intervening events on other chats/topics.
                if let prev = syncCursorByDevice[device], !prev.epoch.isEmpty, prev.epoch != cur.epoch {
                    forgetHistory(device: device, chat: chat)
                    syncCursorByDevice.removeValue(forKey: device)
                    db.saveKV(syncCursorByDevice, forKey: "sync_cursor_by_device")
                    scheduleTargetedIndexSync(deviceId: device)
                }
            }
            let minEntry = page.entries?.compactMap(\.sequence).filter { $0 > 0 }.min()
            return HistoryPage(
                records: page.records,
                queuedRuns: page.queuedRecords,
                comparisons: page.comparisons ?? [],
                delegations: page.delegations,
                hasMore: page.hasMore,
                nextBefore: page.nextBefore,
                minEntrySequence: minEntry,
                fromCache: result.fromCache,
                windowRunIds: page.windowRunIds.map(Set.init),
                windowMinSequence: page.windowMinSequence
            )
        } catch {
            if !isUnknownDeviceError(error),
               case LeverCoreError.http(let code, _) = error,
               [401, 403, 404].contains(code) {
                forgetHistory(device: device, chat: chat)
            }
            throw error
        }
    }

    func submit(_ intent: CommandIntent, space: String) async throws -> InboxItem {
        var path: String
        switch intent.kind {
        case "send": path = "messages"
        case "answer": path = "requests/\(intent.requestId ?? "")/answer"
        case "cancel_request_timeout": path = "requests/\(intent.requestId ?? "")/cancel-timeout"
        case "allow_run": path = "runs/\(intent.runId ?? "")/approvals"
        case "set_permission": path = "runs/\(intent.runId ?? "")/permission"
        case "queue_action": path = "runs/\(intent.runId ?? "")/queue"
        case "stop": path = "runs/\(intent.runId ?? "")/stop"
        case "pause": path = "runs/\(intent.runId ?? "")/pause"
        case "retry": path = "runs/\(intent.runId ?? "")/retry"
        case "resume": path = "runs/\(intent.runId ?? "")/resume"
        case "resolve_unknown": path = "runs/\(intent.runId ?? "")/resolve"
        case "resume_queue": path = "sessions/\(intent.sessionId ?? "")/queue/resume"
        default: throw LeverCoreError.message(L("此设备不支持该操作", "This action is not supported on this device"))
        }
        let base = "\(space)/nodes/\(intent.deviceId)"
        do {
            let receipt: CommandReceipt = try await bridge.request("POST", path: "\(base)/\(path)", body: PeerCommandBody(intent: intent))
            return InboxItem(intent: intent, receipt: receipt)
        } catch {
            if shouldReconcileReceipt(error),
               let receipt: CommandReceipt = try? await bridge.request("GET", path: "\(base)/commands/\(intent.id)") {
                return InboxItem(intent: intent, receipt: receipt)
            }
            throw error
        }
    }

    private func shouldReconcileReceipt(_ error: Error) -> Bool {
        if isDefinitiveRejection(error) {
            return false
        }
        if case LeverCoreError.http(let code, _) = error, code == 503 {
            return false
        }
        return true
    }

    private func forgetHistory(device: String, chat: String) {
        for isPrivate in [false, true] {
            let key = chatKey(deviceId: device, chatId: chat, isPrivate: isPrivate)
            let topicPrefix = "\(key)|"
            if let removed = chatRecordsByKey.removeValue(forKey: key), !liveItemTextByKey.isEmpty {
                for r in removed where r.kind == "run" {
                    let prefix = "\(r.id):"
                    for lKey in Array(liveItemTextByKey.keys) where lKey.hasPrefix(prefix) {
                        liveItemTextByKey.removeValue(forKey: lKey)
                    }
                }
            }
            timelineSnapshotTextDirtyKeys.remove(key)
            dirtyOccludedChatKeys.remove(key)
            mainChatNeedsRefreshByKey.remove(key)
            chatSignalsByKey.removeValue(forKey: key)
            sessionSignalsByKey = sessionSignalsByKey.filter { !$0.key.hasPrefix(topicPrefix) }
            queuedRunsByChatKey.removeValue(forKey: key)
            queuedRunsByTopicKey = queuedRunsByTopicKey.filter { !$0.key.hasPrefix(topicPrefix) }
            comparisonsByChatKey.removeValue(forKey: key)
            chatDelegationsByKey.removeValue(forKey: key)
            hasMoreMainByKey.removeValue(forKey: key)
            chatNextBeforeByKey.removeValue(forKey: key)
            loadedTailKeys.remove(key)
            loadedTailKeys = loadedTailKeys.filter { !$0.hasPrefix(topicPrefix) }
            hydratedMainChatKeys.remove(key)
            hydratedTopicKeys = hydratedTopicKeys.filter { !$0.hasPrefix(topicPrefix) }
            prefetchedChatSignatureByKey.removeValue(forKey: key)
            prefetchedTopicSignatureByKey = prefetchedTopicSignatureByKey.filter { !$0.key.hasPrefix(topicPrefix) }
            if let chatEntry = inFlightChatRefreshTasks.removeValue(forKey: key) {
                chatEntry.task.cancel()
            }
            for (tKey, entry) in inFlightTopicRefreshTasks where tKey.hasPrefix(topicPrefix) {
                entry.task.cancel()
                inFlightTopicRefreshTasks.removeValue(forKey: tKey)
            }
            for (tKey, task) in inFlightTopicDiskHydrationTasks where tKey.hasPrefix(topicPrefix) {
                task.cancel()
                inFlightTopicDiskHydrationTasks.removeValue(forKey: tKey)
            }
            if let chatHydration = inFlightChatHydrationTasks.removeValue(forKey: key) {
                chatHydration.cancel()
            }
            if chatTopicPrefetchTargetChatKey == key {
                chatTopicPrefetchTask?.cancel()
                chatTopicPrefetchTask = nil
                chatTopicPrefetchTargetChatKey = nil
            }
            hasMoreTopicByKey = hasMoreTopicByKey.filter { !$0.key.hasPrefix(topicPrefix) }
            topicNextBeforeByKey = topicNextBeforeByKey.filter { !$0.key.hasPrefix(topicPrefix) }
            savedScrollStateByKey.removeValue(forKey: key)
            savedScrollStateByKey = savedScrollStateByKey.filter { !$0.key.hasPrefix(topicPrefix) }
            db.deleteScope("chat:\(key)")
            db.deleteKV("chat_cursor:\(key)")
            invalidateChatCache(forKey: key)
        }
    }

    private struct LiveRunOverlayKey: Equatable, Comparable {
        let sessionId: String
        let status: String
        let pendingCount: Int

        static func < (lhs: Self, rhs: Self) -> Bool {
            if lhs.sessionId != rhs.sessionId { return lhs.sessionId < rhs.sessionId }
            if lhs.status != rhs.status { return lhs.status < rhs.status }
            return lhs.pendingCount < rhs.pendingCount
        }
    }

    private func liveRunOverlaySignature(_ runs: [ArchiveRecord]?) -> [LiveRunOverlayKey] {
        guard let runs, !runs.isEmpty else { return [] }
        return runs.compactMap { run in
            guard run.superseded != true, let sid = run.sessionId, !sid.isEmpty else { return nil }
            let st = run.status ?? ""
            let pending = run.pendingCount ?? 0
            guard blocksClearingRunStatus(st) || pending > 0 else { return nil }
            return LiveRunOverlayKey(sessionId: sid, status: st, pendingCount: pending)
        }.sorted()
    }

    private nonisolated static func reconcileActiveSessionStatuses(
        _ records: [ArchiveRecord],
        activeBySession: [String: (status: String, pending: Int)]
    ) -> [ArchiveRecord] {
        var out = records
        var mutated = false
        for idx in out.indices where out[idx].kind == "session" {
            let rec = out[idx]
            let nextStatus: String?
            let nextPending: Int?
            if let active = activeBySession[rec.id] {
                let alreadyCleared = (rec.clearedSequence ?? 0) > 0 && (rec.clearedSequence ?? 0) >= (rec.unreadSequence ?? 0)
                nextStatus = (!(alreadyCleared && active.status == "paused") && !active.status.isEmpty) ? active.status : nil
                nextPending = active.pending > 0 ? active.pending : nil
            } else {
                nextStatus = nil
                nextPending = nil
            }
            if rec.activeStatus != nextStatus || rec.pendingCount != nextPending {
                var updated = rec
                updated.activeStatus = nextStatus
                updated.pendingCount = nextPending
                out[idx] = updated
                mutated = true
            }
        }
        return mutated ? out : records
    }

    private func syncDeviceIndex(deviceId: String, spacePath: String, forceFull: Bool = false) async -> IndexSyncResult {
        let startRevision = workspaceRevision
        let queue: DeviceIndexSyncQueue
        if let existing = deviceIndexSyncQueuesByDevice[deviceId] {
            queue = existing
        } else {
            let created = DeviceIndexSyncQueue()
            deviceIndexSyncQueuesByDevice[deviceId] = created
            queue = created
        }
        return await queue.enqueue(
            spacePath: spacePath,
            forceFull: forceFull,
            revision: startRevision,
            perform: { [weak self] path, full, revision in
                guard let self, revision == self.workspaceRevision else { return .failed }
                return await self.performDeviceIndexSync(
                    deviceId: deviceId,
                    spacePath: path,
                    forceFull: full,
                    startRevision: revision
                )
            },
            onIdle: { [weak self, weak queue] in
                guard let self, let queue, self.deviceIndexSyncQueuesByDevice[deviceId] === queue, queue.isIdle else { return }
                self.deviceIndexSyncQueuesByDevice.removeValue(forKey: deviceId)
            }
        )
    }

    func recordLocalIndexOverlayMutation(deviceId: String, record: ArchiveRecord) {
        guard !deviceId.isEmpty, record.kind == "chat" || record.kind == "session" else { return }
        realtimeSessionMutationSeq &+= 1
        localIndexOverlayMutationsByKey["\(deviceId):\(record.kind):\(record.id)"] = LocalIndexOverlayMutation(
            generation: realtimeSessionMutationSeq,
            record: record
        )
    }

    func recordLocalLiveRunMutation(deviceId: String, runId: String, run: ArchiveRecord?) {
        guard !deviceId.isEmpty, !runId.isEmpty else { return }
        realtimeSessionMutationSeq &+= 1
        localLiveRunMutationsByKey["\(deviceId):\(runId)"] = LocalLiveRunMutation(
            generation: realtimeSessionMutationSeq,
            run: run
        )
    }

    private func applyInFlightLocalLiveRunMutations(
        to runs: [ArchiveRecord],
        deviceId: String,
        since mutationSeq: UInt64
    ) -> [ArchiveRecord] {
        guard realtimeSessionMutationSeq > mutationSeq, !localLiveRunMutationsByKey.isEmpty else { return runs }
        let prefix = "\(deviceId):"
        let recent = localLiveRunMutationsByKey.filter { $0.key.hasPrefix(prefix) && $0.value.generation > mutationSeq }
        guard !recent.isEmpty else { return runs }
        var out = runs
        for (key, mut) in recent {
            let runId = String(key.dropFirst(prefix.count))
            if let localRun = mut.run {
                if let idx = out.firstIndex(where: { $0.id == runId }) {
                    let serverRun = out[idx]
                    let serverTs = LeverDate.timestamp(serverRun.updatedAt ?? serverRun.createdAt)
                    let localTs = LeverDate.timestamp(localRun.updatedAt ?? localRun.createdAt)
                    if runStatusPriority(localRun.status) > runStatusPriority(serverRun.status) || localTs > serverTs {
                        out[idx] = localRun
                    }
                } else {
                    out.append(localRun)
                }
            } else {
                out.removeAll { $0.id == runId }
            }
        }
        return out
    }

    private func applyInFlightRealtimeSessionMutations(
        to rows: [ArchiveRecord],
        deviceId: String,
        since mutationSeq: UInt64
    ) -> [ArchiveRecord] {
        guard realtimeSessionMutationSeq > mutationSeq else { return rows }
        let prefix = "\(deviceId):"
        let recent = realtimeSessionMutationsByKey.filter { $0.key.hasPrefix(prefix) && $0.value.generation > mutationSeq }
        let recentOverlay = localIndexOverlayMutationsByKey.filter { $0.key.hasPrefix(prefix) && $0.value.generation > mutationSeq }
        guard !recent.isEmpty || !recentOverlay.isEmpty else { return rows }
        var out = rows
        var needsSort = false

        if !recentOverlay.isEmpty {
            for mut in recentOverlay.values {
                let rec = mut.record
                if let idx = out.firstIndex(where: { $0.kind == rec.kind && $0.id == rec.id }) {
                    var merged = out[idx]
                    if rec.kind == "chat" {
                        if (merged.title?.isEmpty ?? true), let t = rec.title, !t.isEmpty {
                            merged.title = t
                        }
                        if LeverDate.timestamp(rec.updatedAt) > LeverDate.timestamp(merged.updatedAt) {
                            merged.updatedAt = rec.updatedAt
                        }
                    } else if rec.kind == "session" {
                        if (merged.title?.isEmpty ?? true), let t = rec.title, !t.isEmpty {
                            merged.title = t
                        }
                        let localMsgTs = LeverDate.timestamp(rec.messageAt)
                        let serverMsgTs = LeverDate.timestamp(merged.messageAt)
                        if localMsgTs > serverMsgTs {
                            merged.messageAt = rec.messageAt
                            if let p = rec.preview, !p.isEmpty {
                                merged.preview = p
                            }
                            if rec.backgroundOnly == false {
                                merged.backgroundOnly = false
                            }
                        } else if (merged.preview?.isEmpty ?? true), let p = rec.preview, !p.isEmpty {
                            merged.preview = p
                        }
                        if LeverDate.timestamp(rec.finishedAt) > LeverDate.timestamp(merged.finishedAt) {
                            merged.finishedAt = rec.finishedAt
                        }
                        if let uSeq = rec.unreadSequence, uSeq > (merged.unreadSequence ?? 0) {
                            merged.unreadSequence = uSeq
                        }
                        if let rc = rec.replyCount, rc > (merged.replyCount ?? 0) {
                            merged.replyCount = rc
                        }
                        if let st = rec.activeStatus,
                           blocksClearingRunStatus(st),
                           runStatusPriority(st) > runStatusPriority(merged.activeStatus) {
                            merged.activeStatus = st
                        }
                    }
                    if merged != out[idx] {
                        out[idx] = merged
                    }
                } else {
                    out.append(rec)
                    needsSort = true
                }
            }
        }

        if !recent.isEmpty {
            let liveById = Dictionary(
                (indexByDevice[deviceId] ?? []).filter { $0.kind == "session" }.map { ($0.id, $0) },
                uniquingKeysWith: { first, _ in first }
            )
            for i in out.indices where out[i].kind == "session" {
                let sid = out[i].id
                guard let mut = recent["\(deviceId):\(sid)"] else { continue }
                let live = liveById[sid]
                let liveRead = max(mut.readSequence ?? 0, live?.readSequence ?? 0)
                if liveRead > (out[i].readSequence ?? 0) {
                    out[i].readSequence = liveRead
                }
                let liveReadAt = max(mut.readAt ?? 0, live?.readAt ?? 0)
                if liveReadAt > (out[i].readAt ?? 0) {
                    out[i].readAt = liveReadAt
                }
                if mut.hasManualUnreadUpdate {
                    let incomingReadAt = out[i].readAt ?? 0
                    let mutReadAt = mut.readAt ?? 0
                    if incomingReadAt <= mutReadAt {
                        out[i].manualUnreadSequence = mut.manualUnreadSequence
                    }
                }
                if mut.hasClearedUpdate {
                    if let rtCleared = mut.clearedSequence, rtCleared > 0 {
                        out[i].clearedSequence = max(out[i].clearedSequence ?? 0, rtCleared)
                    } else {
                        out[i].clearedSequence = nil
                    }
                }
            }
        }
        return needsSort ? Self.sortRecordsStatic(out) : out
    }

    private func performDeviceIndexSync(
        deviceId: String,
        spacePath: String,
        forceFull: Bool,
        startRevision: Int
    ) async -> IndexSyncResult {
        do {
            let initialRows = indexByDevice[deviceId] ?? []
            let requestStartMutationSeq = realtimeSessionMutationSeq
            var overviewPath = "\(spacePath)/nodes/\(deviceId)/overview?progress=1"
            if !forceFull,
               !initialRows.isEmpty,
               let cur = syncCursorByDevice[deviceId],
               !cur.epoch.isEmpty,
               cur.sequence > 0 {
                overviewPath += "&epoch=\(urlEncode(cur.epoch))&after=\(cur.sequence)"
            }
            let response: (value: PeerIndex, fromCache: Bool) = try await bridge.requestWithSource(
                "GET",
                path: overviewPath
            )
            guard startRevision == workspaceRevision else { return .failed }
            // Re-read current in-memory rows after network await so concurrent in-place
            // mutations (read/clear/rename/fork) are never overwritten by a stale pre-await snapshot.
            let prevRows = indexByDevice[deviceId] ?? []
            let index = response.value
            let fromCache = response.fromCache
            let pendingSyncCursor = !fromCache ? index.syncCursor : nil
            var epochReset = index.reset == true
            var dbEpochChanged = false
            if let cur = pendingSyncCursor {
                if let prev = syncCursorByDevice[deviceId], !prev.epoch.isEmpty, prev.epoch != cur.epoch {
                    epochReset = true
                    dbEpochChanged = true
                    for old in prevRows where old.kind == "chat" {
                        forgetHistory(device: deviceId, chat: old.id)
                    }
                    resetDeviceLocalCursorsForEpochChange(deviceId: deviceId)
                }
            }
            let prevLiveRuns = liveRunsByDevice[deviceId]
            let prevOverlaySig = liveRunOverlaySignature(prevLiveRuns)
            let prevOverviewRuns = overviewRunsByDevice[deviceId] ?? []
            var delegationSettingsChanged = false
            if let ds = index.delegationSettings, delegationSettingsByDevice[deviceId] != ds {
                delegationSettingsByDevice[deviceId] = ds
                db.saveKV(delegationSettingsByDevice, forKey: "delegation_settings_by_device")
                delegationSettingsChanged = true
            }
            var permissionSettingsChanged = false
            if let ps = index.permissionSettings, permissionSettingsByDevice[deviceId] != ps {
                permissionSettingsByDevice[deviceId] = ps
                db.saveKV(permissionSettingsByDevice, forKey: "permission_settings_by_device")
                permissionSettingsChanged = true
            }
            let nextOverviewRuns = (index.runs ?? []).map(\.record)
            let overviewRunsChanged = !fromCache && prevOverviewRuns != nextOverviewRuns
            if !fromCache && overviewRunsChanged {
                overviewRunsByDevice[deviceId] = nextOverviewRuns
            } else if fromCache && prevOverviewRuns.isEmpty && !nextOverviewRuns.isEmpty {
                overviewRunsByDevice[deviceId] = nextOverviewRuns
            }
            let nextOverviewRequests = (index.requests ?? []).map(\.record).filter { $0.status == "pending" }
            // A known empty list also supersedes any cached snapshot.
            let currentRequests = overviewRequestsByDevice[deviceId]
            let overviewRequestsChanged = (!fromCache || currentRequests == nil) && currentRequests != nextOverviewRequests
            if overviewRequestsChanged {
                overviewRequestsByDevice[deviceId] = nextOverviewRequests
            }
            let overviewMetaById = Dictionary(
                nextOverviewRuns.map { ($0.id, ($0.quiet, $0.localDelegation)) },
                uniquingKeysWith: { first, _ in first }
            )
            let activeBySession = index.activeSessionStatusById
            let indexRecordsRaw = index.records
            let isIncremental = index.incremental == true && index.reset != true && !dbEpochChanged
            let noChangesFlag = index.noChanges == true
            let allAgentIds = index.allAgentIds
            let allChatIds = index.allChatIds
            let allConversationIds = index.allConversationIds
            func mergeIndexRows(base: [ArchiveRecord], incomingSorted: [ArchiveRecord]) -> [ArchiveRecord] {
                guard isIncremental else { return incomingSorted }
                let keepAgents = allAgentIds.map(Set.init)
                let keepChats = allChatIds.map(Set.init)
                let keepConvs = allConversationIds.map(Set.init)
                var byKey: [String: ArchiveRecord] = Dictionary(minimumCapacity: base.count + incomingSorted.count)
                for rec in base {
                    if let keepAgents, rec.kind == "agent", !keepAgents.contains(rec.id) { continue }
                    if let keepChats, rec.kind == "chat", !keepChats.contains(rec.id) { continue }
                    if let keepConvs, rec.kind == "session", !keepConvs.contains(rec.id) { continue }
                    byKey["\(rec.kind):\(rec.id)"] = rec
                }
                for rec in incomingSorted {
                    byKey["\(rec.kind):\(rec.id)"] = rec
                }
                let merged = Self.sortRecordsStatic(Array(byKey.values))
                return fromCache ? merged : Self.reconcileActiveSessionStatuses(merged, activeBySession: activeBySession)
            }

            var rows: [ArchiveRecord]
            var cachedIncomingSorted: [ArchiveRecord]? = nil
            if isIncremental && noChangesFlag {
                rows = fromCache ? prevRows : Self.reconcileActiveSessionStatuses(prevRows, activeBySession: activeBySession)
            } else if fromCache {
                let incomingRows = await Task.detached(priority: .utility) {
                    Self.sortRecordsStatic(indexRecordsRaw)
                }.value
                guard startRevision == workspaceRevision else { return .failed }
                cachedIncomingSorted = incomingRows
                let latestBase = indexByDevice[deviceId] ?? []
                rows = mergeRecordsDiff(
                    existing: latestBase,
                    incoming: incomingRows,
                    fromCache: true
                ).merged
            } else {
                let computed: (sortedIncoming: [ArchiveRecord], merged: [ArchiveRecord]) = await Task.detached(priority: .utility) {
                    let incomingRows = Self.sortRecordsStatic(indexRecordsRaw)
                    guard isIncremental else { return (incomingRows, incomingRows) }
                    let keepAgents = allAgentIds.map(Set.init)
                    let keepChats = allChatIds.map(Set.init)
                    let keepConvs = allConversationIds.map(Set.init)
                    var byKey: [String: ArchiveRecord] = Dictionary(minimumCapacity: prevRows.count + incomingRows.count)
                    for rec in prevRows {
                        if let keepAgents, rec.kind == "agent", !keepAgents.contains(rec.id) { continue }
                        if let keepChats, rec.kind == "chat", !keepChats.contains(rec.id) { continue }
                        if let keepConvs, rec.kind == "session", !keepConvs.contains(rec.id) { continue }
                        byKey["\(rec.kind):\(rec.id)"] = rec
                    }
                    for rec in incomingRows {
                        byKey["\(rec.kind):\(rec.id)"] = rec
                    }
                    let merged = Self.reconcileActiveSessionStatuses(
                        Self.sortRecordsStatic(Array(byKey.values)),
                        activeBySession: activeBySession
                    )
                    return (incomingRows, merged)
                }.value
                guard startRevision == workspaceRevision else { return .failed }
                cachedIncomingSorted = computed.sortedIncoming
                let latestBase = indexByDevice[deviceId] ?? []
                if isIncremental && latestBase != prevRows {
                    rows = mergeIndexRows(base: latestBase, incomingSorted: computed.sortedIncoming)
                } else {
                    rows = computed.merged
                }
            }
            if !fromCache {
                var active = index.activeRuns ?? []
                if !active.isEmpty {
                    let activeIDs = Set(active.map(\.id))
                    let visibleChatIDs = Set(rows.lazy.filter { $0.kind == "chat" }.map(\.id))
                    let vanished = trackedActiveRunsByKey.values
                        .filter { $0.deviceId == deviceId && !activeIDs.contains($0.runId) && visibleChatIDs.contains($0.chatId) }
                        .prefix(3)
                    if !vanished.isEmpty {
                        let bridgeRef = self.bridge
                        let fetched = await withTaskGroup(of: ArchiveRecord?.self) { group in
                            for meta in vanished {
                                let reqPath = "\(spacePath)/nodes/\(deviceId)/runs/\(urlEncode(meta.runId))"
                                group.addTask {
                                    let detail: PeerHistory.Run? = try? await bridgeRef.request("GET", path: reqPath)
                                    return detail?.record
                                }
                            }
                            var results: [ArchiveRecord] = []
                            for await rec in group {
                                if let rec { results.append(rec) }
                            }
                            return results
                        }
                        active.append(contentsOf: fetched)
                    }
                    for idx in active.indices {
                        if let meta = overviewMetaById[active[idx].id] {
                            if active[idx].quiet == nil { active[idx].quiet = meta.0 }
                            if active[idx].localDelegation == nil { active[idx].localDelegation = meta.1 }
                        }
                    }
                }
                if !epochReset {
                    active = applyInFlightLocalLiveRunMutations(
                        to: active,
                        deviceId: deviceId,
                        since: requestStartMutationSeq
                    )
                }
                if liveRunsByDevice[deviceId] != active {
                    liveRunsByDevice[deviceId] = active
                }
            }
            let nextOverlaySig = liveRunOverlaySignature(liveRunsByDevice[deviceId])
            let overlayChanged = prevOverlaySig != nextOverlaySig
            if overlayChanged {
                attentionStateVersion &+= 1
            }
            if !epochReset {
                rows = applyInFlightRealtimeSessionMutations(to: rows, deviceId: deviceId, since: requestStartMutationSeq)
            }
            let pinReconciled = !fromCache && reconcileTopicPinOverrides(deviceId: deviceId, records: rows)
            let readReconciled = !fromCache && reconcileReadState(deviceId: deviceId, records: rows)
            let clearReconciled = !fromCache && reconcileClearedState(deviceId: deviceId, records: rows, spacePath: spacePath)
            let hintsMarkedIndexSynced = !fromCache && markPushCompletionHintsIndexSynced(deviceId: deviceId)
            let rowsBeforeDiff = indexByDevice[deviceId] ?? []
            if isIncremental && noChangesFlag && rowsBeforeDiff != prevRows {
                rows = fromCache ? rowsBeforeDiff : Self.reconcileActiveSessionStatuses(rowsBeforeDiff, activeBySession: activeBySession)
            } else if isIncremental, let incomingSorted = cachedIncomingSorted, rowsBeforeDiff != prevRows {
                rows = fromCache
                    ? mergeRecordsDiff(existing: rowsBeforeDiff, incoming: incomingSorted, fromCache: true).merged
                    : mergeIndexRows(base: rowsBeforeDiff, incomingSorted: incomingSorted)
            }
            if !epochReset {
                rows = applyInFlightRealtimeSessionMutations(to: rows, deviceId: deviceId, since: requestStartMutationSeq)
            }
            let finalRowsSnapshot = rows
            let indexDiffResult: (changed: Bool, scopeChanged: [ArchiveRecord], scopeDeleted: [(kind: String, id: String)]) = await Task.detached(priority: .utility) {
                if epochReset || rowsBeforeDiff.isEmpty {
                    let isChanged = epochReset || !finalRowsSnapshot.isEmpty
                    return (isChanged, [], [])
                }
                if rowsBeforeDiff == finalRowsSnapshot {
                    return (false, [], [])
                }
                let diff = Self.diffScopeRecordsStatic(previous: rowsBeforeDiff, next: finalRowsSnapshot)
                return (true, diff.changed, diff.deletedKeys)
            }.value
            guard startRevision == workspaceRevision else { return .failed }
            let latestAfterDiff = indexByDevice[deviceId] ?? []
            var effectiveRows = finalRowsSnapshot
            var scopeChanged = indexDiffResult.scopeChanged
            var scopeDeleted = indexDiffResult.scopeDeleted
            var indexRowsChanged = indexDiffResult.changed
            if latestAfterDiff != rowsBeforeDiff {
                if isIncremental && noChangesFlag {
                    effectiveRows = fromCache ? latestAfterDiff : Self.reconcileActiveSessionStatuses(latestAfterDiff, activeBySession: activeBySession)
                } else if isIncremental, let incomingSorted = cachedIncomingSorted {
                    effectiveRows = fromCache
                        ? mergeRecordsDiff(existing: latestAfterDiff, incoming: incomingSorted, fromCache: true).merged
                        : mergeIndexRows(base: latestAfterDiff, incomingSorted: incomingSorted)
                }
                if !epochReset {
                    effectiveRows = applyInFlightRealtimeSessionMutations(to: effectiveRows, deviceId: deviceId, since: requestStartMutationSeq)
                }
                indexRowsChanged = epochReset || latestAfterDiff != effectiveRows
                if indexRowsChanged && !(epochReset || latestAfterDiff.isEmpty) {
                    let freshDiff = Self.diffScopeRecordsStatic(previous: latestAfterDiff, next: effectiveRows)
                    scopeChanged = freshDiff.changed
                    scopeDeleted = freshDiff.deletedKeys
                }
            }
            if indexRowsChanged {
                if !fromCache {
                    let visible = Set(effectiveRows.lazy.filter { $0.kind == "chat" }.map(\.id))
                    for old in latestAfterDiff where old.kind == "chat" && !visible.contains(old.id) {
                        forgetHistory(device: deviceId, chat: old.id)
                    }
                }
                indexByDevice[deviceId] = effectiveRows
                if epochReset || latestAfterDiff.isEmpty {
                    db.replaceScopeRecords(scope: "index:\(deviceId)", records: effectiveRows)
                } else {
                    db.syncScopeRecords(scope: "index:\(deviceId)", changed: scopeChanged, deletedKeys: scopeDeleted)
                }
            }
            if !fromCache {
                let prefix = "\(deviceId):"
                realtimeSessionMutationsByKey = realtimeSessionMutationsByKey.filter { key, mut in
                    !(key.hasPrefix(prefix) && mut.generation <= requestStartMutationSeq)
                }
                localIndexOverlayMutationsByKey = localIndexOverlayMutationsByKey.filter { key, mut in
                    !(key.hasPrefix(prefix) && mut.generation <= requestStartMutationSeq)
                }
                localLiveRunMutationsByKey = localLiveRunMutationsByKey.filter { key, mut in
                    !(key.hasPrefix(prefix) && mut.generation <= requestStartMutationSeq)
                }
            }
            // Persist `syncCursorByDevice` only after `indexByDevice` has been committed.
            if let cur = pendingSyncCursor, syncCursorByDevice[deviceId] != cur {
                syncCursorByDevice[deviceId] = cur
                db.saveKV(syncCursorByDevice, forKey: "sync_cursor_by_device")
            }
            let fullScopeReset = epochReset || latestAfterDiff.isEmpty
            let agentsChanged = fullScopeReset
                || scopeChanged.contains { $0.kind == "agent" }
                || scopeDeleted.contains { $0.kind == "agent" }

            let affectedChatIds: Set<String>? = {
                if fullScopeReset || pinReconciled || readReconciled || clearReconciled || hintsMarkedIndexSynced {
                    return nil
                }
                var chats = Set<String>()
                var allAffected = false

                for rec in scopeChanged {
                    switch rec.kind {
                    case "chat":
                        chats.insert(rec.id)
                    case "session":
                        if let cid = rec.chatId, !cid.isEmpty {
                            chats.insert(cid)
                        } else {
                            allAffected = true
                        }
                    default:
                        break
                    }
                }
                if !allAffected && !scopeDeleted.isEmpty {
                    var prevSessionChatById: [String: String]? = nil
                    for del in scopeDeleted {
                        if del.kind == "chat" {
                            chats.insert(del.id)
                        } else if del.kind == "session" {
                            if prevSessionChatById == nil {
                                var map: [String: String] = [:]
                                for rec in latestAfterDiff where rec.kind == "session" {
                                    if let cid = rec.chatId, !cid.isEmpty {
                                        map[rec.id] = cid
                                    }
                                }
                                prevSessionChatById = map
                            }
                            if let cid = prevSessionChatById?[del.id] {
                                chats.insert(cid)
                            } else {
                                allAffected = true
                                break
                            }
                        }
                    }
                }
                if !allAffected && overlayChanged {
                    let prevBySession = Dictionary(grouping: prevOverlaySig, by: \.sessionId)
                    let nextBySession = Dictionary(grouping: nextOverlaySig, by: \.sessionId)
                    var changedSessionIds = Set<String>()
                    for sid in Set(prevBySession.keys).union(nextBySession.keys) {
                        if prevBySession[sid] != nextBySession[sid] {
                            changedSessionIds.insert(sid)
                        }
                    }
                    if !changedSessionIds.isEmpty {
                        var chatBySessionId: [String: String] = [:]
                        for r in prevLiveRuns ?? [] {
                            if let sid = r.sessionId, let cid = r.chatId, !sid.isEmpty, !cid.isEmpty {
                                chatBySessionId[sid] = cid
                            }
                        }
                        for r in liveRunsByDevice[deviceId] ?? [] {
                            if let sid = r.sessionId, let cid = r.chatId, !sid.isEmpty, !cid.isEmpty {
                                chatBySessionId[sid] = cid
                            }
                        }
                        for rec in effectiveRows where rec.kind == "session" && changedSessionIds.contains(rec.id) {
                            if let cid = rec.chatId, !cid.isEmpty {
                                chatBySessionId[rec.id] = cid
                            }
                        }
                        for sid in changedSessionIds {
                            if let cid = chatBySessionId[sid] {
                                chats.insert(cid)
                            } else {
                                allAffected = true
                                break
                            }
                        }
                    }
                }
                if !allAffected && overviewRunsChanged {
                    func queuedByChat(_ runs: [ArchiveRecord]) -> [String: [ArchiveRecord]] {
                        var map: [String: [ArchiveRecord]] = [:]
                        for run in runs where run.status == "queued" && run.superseded != true {
                            if let cid = run.chatId, !cid.isEmpty {
                                map[cid, default: []].append(run)
                            }
                        }
                        return map
                    }
                    let prevQueued = queuedByChat(prevOverviewRuns)
                    let nextQueued = queuedByChat(nextOverviewRuns)
                    for cid in Set(prevQueued.keys).union(nextQueued.keys) where prevQueued[cid] != nextQueued[cid] {
                        chats.insert(cid)
                    }
                }
                return allAffected ? nil : chats
            }()

            let feedNeedsRebuild = indexRowsChanged
                || overlayChanged
                || pinReconciled
                || readReconciled
                || clearReconciled
                || hintsMarkedIndexSynced
            let trackedSessionChanged: Bool = {
                guard indexRowsChanged, !trackedActiveRunsByKey.isEmpty else { return false }
                let trackedSessionIds = Set(
                    trackedActiveRunsByKey.values
                        .filter { $0.deviceId == deviceId }
                        .map(\.sessionId)
                )
                guard !trackedSessionIds.isEmpty else { return false }
                return scopeChanged.contains { $0.kind == "session" && trackedSessionIds.contains($0.id) }
            }()
            let liveActivityRelevant = fullScopeReset
                || overlayChanged
                || overviewRequestsChanged
                || agentsChanged
                || trackedSessionChanged
            let changed = indexRowsChanged
                || overlayChanged
                || overviewRunsChanged
                || overviewRequestsChanged
                || delegationSettingsChanged
                || permissionSettingsChanged
                || pinReconciled
                || readReconciled
                || clearReconciled
                || hintsMarkedIndexSynced
            return IndexSyncResult(
                changed: changed,
                indexChanged: indexRowsChanged || pinReconciled || readReconciled || clearReconciled || delegationSettingsChanged || permissionSettingsChanged,
                overlayChanged: overlayChanged,
                agentsChanged: agentsChanged,
                affectedChatIds: affectedChatIds,
                feedNeedsRebuild: feedNeedsRebuild,
                liveActivityRelevant: liveActivityRelevant,
                succeeded: true
            )
        } catch {
            guard startRevision == workspaceRevision else { return .failed }
            if !isUnknownDeviceError(error),
               case LeverCoreError.http(let code, _) = error,
               [401, 403, 404].contains(code) {
                if liveRunsByDevice.removeValue(forKey: deviceId) != nil {
                    attentionStateVersion &+= 1
                }
                overviewRunsByDevice.removeValue(forKey: deviceId)
                overviewRequestsByDevice.removeValue(forKey: deviceId)
                for old in indexByDevice[deviceId] ?? [] where old.kind == "chat" { forgetHistory(device: deviceId, chat: old.id) }
                let hadRows = !(indexByDevice[deviceId] ?? []).isEmpty
                indexByDevice[deviceId] = []
                if syncCursorByDevice.removeValue(forKey: deviceId) != nil {
                    db.saveKV(syncCursorByDevice, forKey: "sync_cursor_by_device")
                }
                db.deleteScope("index:\(deviceId)"); db.deleteScope("priv:\(deviceId)")
                return IndexSyncResult(
                    changed: hadRows,
                    indexChanged: hadRows,
                    overlayChanged: hadRows,
                    agentsChanged: hadRows,
                    affectedChatIds: nil,
                    feedNeedsRebuild: hadRows,
                    liveActivityRelevant: hadRows,
                    succeeded: false
                )
            }
            return .failed
        }
    }

    private nonisolated static func diffScopeRecordsStatic(
        previous: [ArchiveRecord],
        next: [ArchiveRecord]
    ) -> (changed: [ArchiveRecord], deletedKeys: [(kind: String, id: String)]) {
        var prevByKey: [String: ArchiveRecord] = Dictionary(minimumCapacity: previous.count)
        for rec in previous {
            prevByKey["\(rec.kind):\(rec.id)"] = rec
        }
        var changed: [ArchiveRecord] = []
        var nextKeys = Set<String>()
        nextKeys.reserveCapacity(next.count)
        for rec in next {
            let k = "\(rec.kind):\(rec.id)"
            nextKeys.insert(k)
            if prevByKey[k] != rec {
                changed.append(rec)
            }
        }
        var deletedKeys: [(kind: String, id: String)] = []
        for rec in previous where !nextKeys.contains("\(rec.kind):\(rec.id)") {
            deletedKeys.append((rec.kind, rec.id))
        }
        return (changed, deletedKeys)
    }

    private func diffScopeRecords(
        previous: [ArchiveRecord],
        next: [ArchiveRecord]
    ) -> (changed: [ArchiveRecord], deletedKeys: [(kind: String, id: String)]) {
        Self.diffScopeRecordsStatic(previous: previous, next: next)
    }

    // MARK: - Paginated Chat & Topic Loading

    func chatKey(deviceId: String, chatId: String, isPrivate: Bool) -> String {
        "\(deviceId)|\(chatId)|\(isPrivate ? "1" : "0")"
    }

    func topicPageKey(chatKey: String, topicId: String) -> String {
        "\(chatKey)|\(topicId)"
    }

    func topicKey(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> String {
        topicPageKey(chatKey: chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate), topicId: topicId)
    }

    func parseChatKey(_ key: String) -> (deviceId: String, chatId: String, isPrivate: Bool)? {
        let parts = key.split(separator: "|", maxSplits: 2).map(String.init)
        guard parts.count == 3 else { return nil }
        return (parts[0], parts[1], parts[2] == "1")
    }

    func isLoadingChat(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        loadingChatKeys.contains(chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate))
    }

    func isLoadingTopic(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return loadingTopicKeys.contains(topicPageKey(chatKey: key, topicId: topicId))
    }

    func isSyncingChat(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return loadingChatKeys.contains(key) || syncingChatKeys.contains(key)
    }

    func isSyncingTopic(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        return loadingTopicKeys.contains(tKey) || syncingTopicKeys.contains(tKey)
    }

    // MARK: - Foreground Sync Status & Reconnect Coalescing

    static let pushCompletionHintMaxLifetime: TimeInterval = 90

    var isShowingFeedSyncIndicator: Bool {
        isSyncing || showForegroundSyncIndicator
    }

    @discardableResult
    func beginForegroundSync(immediate: Bool) -> Int {
        foregroundSyncGeneration &+= 1
        let gen = foregroundSyncGeneration
        foregroundSyncRevealTask?.cancel()
        foregroundSyncRevealTask = nil
        postResumeSyncedConversationKeys.removeAll()
        isForegroundSyncing = true
        if immediate {
            showForegroundSyncIndicator = true
        } else {
            let revision = workspaceRevision
            foregroundSyncRevealTask = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(200))
                guard !Task.isCancelled,
                      let self,
                      revision == self.workspaceRevision,
                      self.foregroundSyncGeneration == gen,
                      self.isForegroundSyncing else {
                    return
                }
                self.showForegroundSyncIndicator = true
            }
        }
        return gen
    }

    func promoteForegroundSyncIndicatorImmediately(generation: Int) {
        guard foregroundSyncGeneration == generation, isForegroundSyncing else { return }
        foregroundSyncRevealTask?.cancel()
        foregroundSyncRevealTask = nil
        if !showForegroundSyncIndicator {
            showForegroundSyncIndicator = true
        }
    }

    func endForegroundSync(generation: Int) {
        guard foregroundSyncGeneration == generation else { return }
        foregroundSyncRevealTask?.cancel()
        foregroundSyncRevealTask = nil
        if isForegroundSyncing { isForegroundSyncing = false }
        if showForegroundSyncIndicator { showForegroundSyncIndicator = false }
    }

    var hasActiveConversationLoadError: Bool {
        if let agentKey = activeAgentTopicsKey, activeTopicId == nil {
            return agentTopicsLoadErrorByKey[agentKey] != nil
        }
        if let key = activeChatKey {
            if let tid = activeTopicId {
                return chatLoadErrorByKey[topicPageKey(chatKey: key, topicId: tid)] != nil
            }
            return chatLoadErrorByKey[key] != nil
        }
        return false
    }

    /// Resets stale sockets/cooldowns, attempts immediate sync (allowing Go's on-demand
    /// LAN probe / Hub-to-LAN failover to recover in 1 RTT), and refreshes `/devices` once
    /// if the retry still fails (e.g. cold-start unknown device or rotated Hub LAN hints).
    func retryManualSync(
        deviceId: String,
        load: () async -> Void,
        hasError: () -> Bool
    ) async {
        guard isPaired else { return }
        let revision = workspaceRevision
        await bridge.prepareReconnect(forceRestart: true)
        guard revision == workspaceRevision else { return }

        if spacePath == nil {
            await refreshAll(silent: true, forceReconnect: false)
            guard revision == workspaceRevision else { return }
        }

        await load()
        guard revision == workspaceRevision else { return }

        if hasError(), let sPath = spacePath {
            if let fetched: [DeviceInfo] = try? await bridge.request("GET", path: "\(sPath)/devices"),
               revision == workspaceRevision {
                if applyFetchedDevices(fetched) {
                    invalidateAllProjections()
                }
                syncActiveChatWatch(forceRestart: true)
                await load()
            }
        } else if hostDevices.first(where: { $0.id == deviceId })?.online != true {
            Task { @MainActor [weak self] in
                await self?.refreshAll(silent: true)
            }
        }
    }

    func prepareForegroundReconnect(forceRestart: Bool = false) async {
        let now = Date()
        if !forceRestart, let last = lastReconnectPreparedAt, now.timeIntervalSince(last) < 1.2 {
            return
        }
        lastReconnectPreparedAt = now
        await bridge.prepareReconnect(forceRestart: forceRestart)
    }

    private func beginChatSyncIndicator(key: String, immediate: Bool) {
        chatSyncRevealTasks.removeValue(forKey: key)?.cancel()
        if immediate {
            syncingChatKeys.insert(key)
        } else {
            let revision = workspaceRevision
            chatSyncRevealTasks[key] = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(250))
                guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
                self.chatSyncRevealTasks.removeValue(forKey: key)
                self.syncingChatKeys.insert(key)
            }
        }
    }

    private func endChatSyncIndicator(key: String) {
        chatSyncRevealTasks.removeValue(forKey: key)?.cancel()
        if syncingChatKeys.contains(key) {
            syncingChatKeys.remove(key)
        }
    }

    private func beginTopicSyncIndicator(topicKey tKey: String, immediate: Bool) {
        topicSyncRevealTasks.removeValue(forKey: tKey)?.cancel()
        if immediate {
            if !syncingTopicKeys.contains(tKey) {
                syncingTopicKeys.insert(tKey)
            }
        } else {
            let revision = workspaceRevision
            topicSyncRevealTasks[tKey] = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(250))
                guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
                self.topicSyncRevealTasks.removeValue(forKey: tKey)
                if !self.syncingTopicKeys.contains(tKey) {
                    self.syncingTopicKeys.insert(tKey)
                }
            }
        }
    }

    private func endTopicSyncIndicator(topicKey tKey: String) {
        topicSyncRevealTasks.removeValue(forKey: tKey)?.cancel()
        if syncingTopicKeys.contains(tKey) {
            syncingTopicKeys.remove(tKey)
        }
    }

    func isLoadingOlderChat(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        loadingOlderKeys.contains(chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate))
    }

    func isLoadingOlderTopic(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return loadingOlderKeys.contains(topicPageKey(chatKey: key, topicId: topicId))
    }

    func chatLoadError(deviceId: String, chatId: String, isPrivate: Bool) -> String? {
        chatLoadErrorByKey[chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)]
    }

    func topicLoadError(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> String? {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return chatLoadErrorByKey[topicPageKey(chatKey: key, topicId: topicId)]
    }

    func hasMoreMainRuns(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        hasMoreMainByKey[chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)] ?? false
    }

    func hasMoreTopicRuns(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return hasMoreTopicByKey[topicPageKey(chatKey: key, topicId: topicId)] ?? false
    }

    func chatContiguousMinSequence(deviceId: String, chatId: String, isPrivate: Bool) -> Int64? {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        guard hasMoreMainByKey[key] == true, let floor = chatNextBeforeByKey[key], floor > 0 else { return nil }
        return floor
    }

    func topicContiguousMinSequence(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Int64? {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        guard hasMoreTopicByKey[tKey] == true, let floor = topicNextBeforeByKey[tKey], floor > 0 else { return nil }
        return floor
    }

    func hasChatTailInMemory(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return hydratedMainChatKeys.contains(key) || loadedTailKeys.contains(key)
    }

    func hasTopicTailInMemory(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        return hydratedTopicKeys.contains(tKey) || loadedTailKeys.contains(tKey)
    }

    func hasLoadedChatTail(deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        loadedTailKeys.contains(chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate))
    }

    func hasLoadedTopicTail(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) -> Bool {
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        return loadedTailKeys.contains(topicPageKey(chatKey: key, topicId: topicId))
    }

    private func invalidateDrawerCache(forDevice deviceId: String) {
        let prefix = "\(deviceId):"
        for key in Array(drawerDataCache.keys) where key.hasPrefix(prefix) {
            drawerDataCache.removeValue(forKey: key)
        }
    }

    private func awaitTaskBounded(_ task: Task<Void, Never>, timeout: Duration) async {
        guard !Task.isCancelled else { return }
        struct WaitState {
            var resumed = false
            var cont: CheckedContinuation<Void, Never>?
            var timer: Task<Void, Never>?
        }
        let gate = OSAllocatedUnfairLock(initialState: WaitState())
        let resumeOnce: @Sendable () -> Void = {
            let (cont, timer) = gate.withLock { st -> (CheckedContinuation<Void, Never>?, Task<Void, Never>?) in
                guard !st.resumed else { return (nil, nil) }
                st.resumed = true
                let c = st.cont
                let t = st.timer
                st.cont = nil
                st.timer = nil
                return (c, t)
            }
            timer?.cancel()
            cont?.resume()
        }
        await withTaskCancellationHandler {
            await withCheckedContinuation { (continuation: CheckedContinuation<Void, Never>) in
                let alreadyDone = gate.withLock { st -> Bool in
                    if st.resumed { return true }
                    st.cont = continuation
                    st.timer = Task.detached(priority: .userInitiated) {
                        try? await Task.sleep(for: timeout)
                        resumeOnce()
                    }
                    return false
                }
                if alreadyDone {
                    continuation.resume()
                    return
                }
                Task.detached(priority: .userInitiated) {
                    await task.value
                    resumeOnce()
                }
            }
        } onCancel: {
            resumeOnce()
        }
    }

    private func registerInFlightChatTask(
        forKey key: String,
        isBackground: Bool,
        priority: TaskPriority,
        operation: @escaping @MainActor () async -> Bool
    ) -> Task<Bool, Never> {
        let taskId = UUID()
        let task = Task<Bool, Never>(priority: priority) { [weak self] in
            defer {
                if let self, self.inFlightChatRefreshTasks[key]?.id == taskId {
                    self.inFlightChatRefreshTasks.removeValue(forKey: key)
                }
            }
            return await operation()
        }
        inFlightChatRefreshTasks[key] = (id: taskId, task: task, isBackground: isBackground)
        return task
    }

    @discardableResult
    private func hydrateChatTailFromDisk(
        chatKey key: String,
        revision: Int,
        isBackground: Bool,
        bumpAgentTopics: Bool = true
    ) async -> Bool {
        guard !hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key) else { return false }
        if let existingTask = inFlightChatHydrationTasks[key] {
            await existingTask.value
            return false
        }
        var didMutate = false
        let task = Task<Void, Never>(priority: isBackground ? .utility : .userInitiated) { [weak self] in
            defer {
                if let self, self.workspaceRevision == revision {
                    self.inFlightChatHydrationTasks.removeValue(forKey: key)
                }
            }
            guard let self else { return }
            let startGen = self.chatRefreshGeneration[key] ?? 0
            let scope = "chat:\(key)"
            let cachedRecords = await self.db.loadChatTailRecordsAsync(scope: scope, topicId: nil, runLimit: self.pageSize * 2)
            guard !Task.isCancelled, revision == self.workspaceRevision else { return }
            if !cachedRecords.isEmpty {
                let mainSess = cachedRecords.first(where: { $0.kind == "session" && $0.type == "main" })
                let mainSessId = mainSess?.id
                await self.prewarmMarkdownNow(
                    from: cachedRecords,
                    focusSessionId: mainSessId,
                    maxPriorityRuns: 12,
                    maxConcurrent: isBackground ? 2 : 4,
                    priority: isBackground ? .utility : .userInitiated,
                    timeout: isBackground ? .milliseconds(300) : .milliseconds(100)
                )
                guard !Task.isCancelled, revision == self.workspaceRevision else { return }
                guard !self.loadedTailKeys.contains(key), (self.chatRefreshGeneration[key] ?? 0) == startGen else { return }
                let diff = self.mergeRecordsDiff(
                    existing: self.chatRecordsByKey[key] ?? [],
                    incoming: cachedRecords,
                    insertMissingOnly: true
                )
                if !diff.changed.isEmpty {
                    self.chatRecordsByKey[key] = diff.merged
                    self.invalidateChatCache(forKey: key, bumpAgentTopics: bumpAgentTopics)
                    didMutate = true
                }
                let hasMainRuns: Bool = {
                    if let mainSessId {
                        return cachedRecords.contains { $0.kind == "run" && $0.sessionId == mainSessId && $0.superseded != true }
                    }
                    return cachedRecords.contains { $0.kind == "run" && $0.superseded != true }
                }()
                if hasMainRuns || (mainSess != nil && (mainSess?.replyCount ?? 0) == 0) {
                    self.hydratedMainChatKeys.insert(key)
                }
            }
        }
        inFlightChatHydrationTasks[key] = task
        await task.value
        return didMutate
    }

    /// Kicks off high-priority local SQLite hydration, Markdown pre-warming & coalesced network refresh
    /// immediately when the user selects a Chat so it lands ready on Frame 0.
    func prepareChatForOpen(deviceId: String, chatId: String, isPrivate: Bool, overrideSpacePath: String? = nil) {
        guard isPaired, !deviceId.isEmpty, !chatId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        cancelBackgroundTopicPrefetches(exceptChatKey: key)

        if let existing = chatRecordsByKey[key], !existing.isEmpty {
            let mainSessId = existing.first(where: { $0.kind == "session" && $0.type == "main" })?.id
            prewarmMarkdownUrgent(from: existing, focusSessionId: mainSessId, maxRuns: 12)
        }

        if inFlightChatRefreshTasks[key] != nil {
            return
        }
        guard let sPath = overrideSpacePath ?? spacePath else {
            if !hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key) && inFlightChatHydrationTasks[key] == nil {
                let revision = workspaceRevision
                Task(priority: .userInitiated) { [weak self] in
                    await self?.hydrateChatTailFromDisk(chatKey: key, revision: revision, isBackground: false)
                }
            }
            return
        }
        let revision = workspaceRevision
        _ = registerInFlightChatTask(forKey: key, isBackground: false, priority: .userInitiated) { [weak self] in
            guard let self else { return false }
            await self.hydrateChatTailFromDisk(chatKey: key, revision: revision, isBackground: false)
            guard !Task.isCancelled, revision == self.workspaceRevision else { return false }
            return await self.performChatRefresh(
                key,
                spacePath: sPath,
                showLoading: false,
                isBackground: false
            )
        }
    }

    func awaitChatReadyForSwitch(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        timeout: Duration = .milliseconds(55)
    ) async {
        guard isPaired, !deviceId.isEmpty, !chatId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        if !hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key) {
            if let existing = inFlightChatHydrationTasks[key] {
                await awaitTaskBounded(existing, timeout: timeout)
            } else {
                let revision = workspaceRevision
                let task = Task<Void, Never>(priority: .userInitiated) { [weak self] in
                    guard let self else { return }
                    await self.hydrateChatTailFromDisk(chatKey: key, revision: revision, isBackground: false)
                }
                await awaitTaskBounded(task, timeout: timeout)
            }
            return
        }
        if let existing = chatRecordsByKey[key] {
            let mainSessId = existing.first(where: { $0.kind == "session" && $0.type == "main" })?.id
            await prewarmMarkdownNow(from: existing, focusSessionId: mainSessId, maxPriorityRuns: 12, timeout: timeout)
        }
    }

    func loadChat(deviceId: String, chatId: String, isPrivate: Bool) async {
        let revision = workspaceRevision
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        activeChatKey = key
        if chatLoadErrorByKey[key] != nil {
            chatLoadErrorByKey.removeValue(forKey: key)
        }
        cancelBackgroundTopicPrefetches(exceptChatKey: key)

        let pendingRefresh = inFlightChatRefreshTasks[key]
        // Read the indexed tail before requesting the next Owner page, and pre-parse
        // Markdown off-main-thread before publishing so the first rendered frame never flashes raw text.
        if !hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key) {
            await hydrateChatTailFromDisk(chatKey: key, revision: revision, isBackground: false)
            guard !Task.isCancelled, revision == workspaceRevision else { return }
        } else if let existing = chatRecordsByKey[key] {
            let mainSessId = existing.first(where: { $0.kind == "session" && $0.type == "main" })?.id
            prewarmMarkdownBackground(from: existing, focusSessionId: mainSessId)
        }

        if let existing = pendingRefresh {
            let hasTail = hydratedMainChatKeys.contains(key) || loadedTailKeys.contains(key)
            let insertedLoading = !hasTail && loadingChatKeys.insert(key).inserted
            let succeeded = await existing.task.value
            if insertedLoading {
                loadingChatKeys.remove(key)
            }
            guard !Task.isCancelled, revision == workspaceRevision else { return }
            if succeeded {
                if activeChatKey == key, activeTopicId == nil, let sPath = spacePath {
                    scheduleChatTopicPrefetch(forChatKey: key, spacePath: sPath)
                }
                return
            }
        }

        guard let sPath = spacePath else { return }
        let hasTail = hydratedMainChatKeys.contains(key) || loadedTailKeys.contains(key)
        await refreshChatByKey(key, spacePath: sPath, showLoading: !hasTail, recordError: true)
        if revision == workspaceRevision, activeChatKey == key, activeTopicId == nil {
            scheduleChatTopicPrefetch(forChatKey: key, spacePath: sPath)
        }
    }

    // MARK: - Cross-Chat Unified Agent Topics Sync

    func agentTopicsKey(deviceId: String, agentId: String) -> String {
        "\(deviceId):\(agentId)"
    }

    func isLoadingAgentTopics(deviceId: String, agentId: String) -> Bool {
        loadingAgentTopicsKeys.contains(agentTopicsKey(deviceId: deviceId, agentId: agentId))
    }

    func isLoadingOlderAgentTopics(deviceId: String, agentId: String) -> Bool {
        loadingOlderAgentTopicsKeys.contains(agentTopicsKey(deviceId: deviceId, agentId: agentId))
    }

    func hasMoreRemoteAgentTopics(deviceId: String, agentId: String) -> Bool {
        hasMoreAgentTopicsByKey[agentTopicsKey(deviceId: deviceId, agentId: agentId)] == true
    }

    func agentTopicsLoadError(deviceId: String, agentId: String) -> String? {
        agentTopicsLoadErrorByKey[agentTopicsKey(deviceId: deviceId, agentId: agentId)]
    }

    /// Hydrates cached SQLite records for the Agent's most recent chats in one coordinated batch
    /// so opening the unified topic view shows rich previews immediately without 8× cascading rebuilds.
    func prepareAgentTopicsForOpen(deviceId: String, agentId: String) {
        cancelBackgroundTopicPrefetches()
        let revision = workspaceRevision
        let recentChats = Array(chatsForAgent(deviceId: deviceId, agentId: agentId).prefix(8))
        let keysToHydrate = recentChats.compactMap { chat -> String? in
            let key = chatKey(deviceId: deviceId, chatId: chat.id, isPrivate: chat.isPrivate)
            return (!hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key)) ? key : nil
        }
        guard !keysToHydrate.isEmpty else { return }
        Task(priority: .userInitiated) { [weak self] in
            guard let self, self.workspaceRevision == revision else { return }
            var anyChanged = false
            await withTaskGroup(of: Bool.self) { group in
                for key in keysToHydrate {
                    group.addTask { @MainActor [weak self] in
                        guard let self, self.workspaceRevision == revision else { return false }
                        return await self.hydrateChatTailFromDisk(
                            chatKey: key,
                            revision: revision,
                            isBackground: true,
                            bumpAgentTopics: false
                        )
                    }
                }
                for await changed in group where changed {
                    anyChanged = true
                }
            }
            if anyChanged, self.workspaceRevision == revision {
                self.invalidateAgentTopicsCache(deviceId: deviceId, agentId: agentId)
            }
        }
    }

    func scheduleTargetedAgentTopicsRefresh(deviceId: String, agentId: String) {
        let aKey = agentTopicsKey(deviceId: deviceId, agentId: agentId)
        guard targetedAgentTopicsRefreshTaskByKey[aKey] == nil else { return }
        let revision = workspaceRevision
        targetedAgentTopicsRefreshTaskByKey[aKey] = Task { @MainActor [weak self] in
            try? await Task.sleep(for: .milliseconds(260))
            guard let self, !Task.isCancelled, self.workspaceRevision == revision else { return }
            self.targetedAgentTopicsRefreshTaskByKey.removeValue(forKey: aKey)
            guard self.activeAgentTopicsKey == aKey, self.activeTopicId == nil else { return }
            await self.loadAgentTopics(deviceId: deviceId, agentId: agentId, showLoading: false)
        }
    }

    func loadAgentTopics(deviceId: String, agentId: String, showLoading: Bool = true) async {
        let aKey = agentTopicsKey(deviceId: deviceId, agentId: agentId)
        if activeAgentTopicsKey == aKey, activeTopicId == nil, feedPreloadTask != nil {
            cancelBackgroundTopicPrefetches()
        }
        if let existing = inFlightAgentTopicsTasks[aKey] {
            await existing.value
            return
        }
        let revision = workspaceRevision
        prepareAgentTopicsForOpen(deviceId: deviceId, agentId: agentId)
        guard hasNativeOwner(deviceId),
              !agentTopicsUnsupportedDevices.contains(deviceId),
              let sPath = spacePath else {
            return
        }
        let task = Task<Void, Never> { @MainActor [weak self] in
            guard let self else { return }
            defer {
                if self.workspaceRevision == revision {
                    self.inFlightAgentTopicsTasks.removeValue(forKey: aKey)
                    if self.loadingAgentTopicsKeys.contains(aKey) {
                        self.loadingAgentTopicsKeys.remove(aKey)
                    }
                }
            }
            if showLoading && !self.loadingAgentTopicsKeys.contains(aKey) {
                self.loadingAgentTopicsKeys.insert(aKey)
            }
            if self.agentTopicsLoadErrorByKey[aKey] != nil {
                self.agentTopicsLoadErrorByKey.removeValue(forKey: aKey)
            }
            let path = "\(sPath)/nodes/\(deviceId)/agents/\(agentId)/topics?limit=30&before=0&steps=lazy&includeMain=1"
            do {
                let result: (value: PeerAgentTopicsPage, fromCache: Bool) = try await self.bridge.requestWithSource("GET", path: path)
                guard !Task.isCancelled, self.workspaceRevision == revision else { return }
                self.ingestAgentTopicsPage(
                    result.value,
                    deviceId: deviceId,
                    agentId: agentId,
                    fromCache: result.fromCache,
                    isOlderPage: false
                )
            } catch {
                guard !Task.isCancelled, self.workspaceRevision == revision else { return }
                if !self.isUnknownDeviceError(error),
                   case LeverCoreError.http(404, _) = error {
                    // Older host without `/agents/{id}/topics`: fall back silently to local `indexByDevice` aggregation.
                    self.agentTopicsUnsupportedDevices.insert(deviceId)
                    self.hasMoreAgentTopicsByKey[aKey] = false
                    return
                }
                // Keep offline/503 cached topics seamlessly browsable without flashing an error banner
                // when local index already populates the unified view.
                let hasLocalTopics = !self.agentTopicsSnapshot(deviceId: deviceId, agentId: agentId).topics.isEmpty
                if !hasLocalTopics {
                    self.agentTopicsLoadErrorByKey[aKey] = error.localizedDescription
                }
            }
        }
        inFlightAgentTopicsTasks[aKey] = task
        await task.value
    }

    func loadOlderAgentTopics(deviceId: String, agentId: String) async {
        let aKey = agentTopicsKey(deviceId: deviceId, agentId: agentId)
        guard !loadingOlderAgentTopicsKeys.contains(aKey),
              hasMoreAgentTopicsByKey[aKey] == true,
              let before = agentTopicsNextBeforeByKey[aKey], before > 1,
              hasNativeOwner(deviceId),
              !agentTopicsUnsupportedDevices.contains(deviceId),
              let sPath = spacePath else {
            return
        }
        let revision = workspaceRevision
        loadingOlderAgentTopicsKeys.insert(aKey)
        defer {
            if workspaceRevision == revision {
                loadingOlderAgentTopicsKeys.remove(aKey)
            }
        }
        let path = "\(sPath)/nodes/\(deviceId)/agents/\(agentId)/topics?limit=30&before=\(before)&steps=lazy&includeMain=1"
        do {
            let result: (value: PeerAgentTopicsPage, fromCache: Bool) = try await bridge.requestWithSource("GET", path: path)
            guard !Task.isCancelled, revision == workspaceRevision else { return }
            ingestAgentTopicsPage(
                result.value,
                deviceId: deviceId,
                agentId: agentId,
                fromCache: result.fromCache,
                isOlderPage: true
            )
            agentTopicsLoadErrorByKey.removeValue(forKey: aKey)
        } catch {
            guard !Task.isCancelled, revision == workspaceRevision else { return }
            agentTopicsLoadErrorByKey[aKey] = error.localizedDescription
        }
    }

    private func ingestAgentTopicsPage(
        _ page: PeerAgentTopicsPage,
        deviceId: String,
        agentId: String,
        fromCache: Bool,
        isOlderPage: Bool
    ) {
        if !fromCache, let cur = page.syncCursor {
            // Only overview syncs may advance `syncCursorByDevice`; detect epoch resets without
            // skipping intervening events on sibling agents/chats.
            if let prev = syncCursorByDevice[deviceId], !prev.epoch.isEmpty, prev.epoch != cur.epoch {
                syncCursorByDevice.removeValue(forKey: deviceId)
                db.saveKV(syncCursorByDevice, forKey: "sync_cursor_by_device")
                scheduleTargetedIndexSync(deviceId: deviceId)
            }
        }
        let aKey = agentTopicsKey(deviceId: deviceId, agentId: agentId)
        let entrySequences = (page.entries ?? []).compactMap(\.sequence).filter { $0 > 0 }
        if let minSeq = entrySequences.min() {
            if isOlderPage, let existing = agentTopicsNextBeforeByKey[aKey] {
                agentTopicsNextBeforeByKey[aKey] = min(existing, minSeq)
            } else if !isOlderPage {
                if let existing = agentTopicsNextBeforeByKey[aKey] {
                    agentTopicsNextBeforeByKey[aKey] = min(existing, minSeq)
                } else {
                    agentTopicsNextBeforeByKey[aKey] = minSeq
                }
            }
        }
        if isOlderPage || hasMoreAgentTopicsByKey[aKey] == nil {
            hasMoreAgentTopicsByKey[aKey] = page.hasMore == true
        } else if page.hasMore == true {
            hasMoreAgentTopicsByKey[aKey] = true
        }

        var entryRepliesBySession: [String: Int] = [:]
        for entry in page.entries ?? [] {
            if let sid = entry.sessionId, !sid.isEmpty, let count = entry.replyCount {
                entryRepliesBySession[sid] = count
            }
        }

        let privateByChatId = Dictionary(
            chatsForAgent(deviceId: deviceId, agentId: agentId).map { ($0.id, $0.isPrivate) },
            uniquingKeysWith: { first, _ in first }
        )
        var recordsByChatId: [String: [ArchiveRecord]] = [:]
        var sessionChatById: [String: String] = [:]

        var chatTitleById: [String: String] = [:]
        for chat in page.chats ?? [] {
            recordsByChatId[chat.id, default: []].append(chat.record)
            if !chat.title.isEmpty {
                chatTitleById[chat.id] = chat.title
            }
        }
        for sess in page.sessions ?? [] {
            var rec = sess.record
            if rec.type == "main", (rec.title?.isEmpty ?? true), let chatTitle = chatTitleById[sess.chatId] {
                rec.title = chatTitle
            }
            if let followUps = entryRepliesBySession[sess.id] {
                // `AgentTopicsView` reports follow-up count (`COUNT(*) - 1`); iOS `replyCount` counts total runs.
                rec.replyCount = max(rec.replyCount ?? 0, followUps + 1)
            }
            recordsByChatId[sess.chatId, default: []].append(rec)
            sessionChatById[sess.id] = sess.chatId
        }

        var seenRunIds = Set<String>()
        for run in page.runs ?? [] {
            if seenRunIds.insert(run.id).inserted {
                recordsByChatId[run.chatId, default: []].append(run.record)
            }
        }
        for previews in (page.topicPreviews ?? [:]).values {
            for run in previews {
                if seenRunIds.insert(run.id).inserted {
                    recordsByChatId[run.chatId, default: []].append(run.record)
                }
            }
        }
        for req in page.requests ?? [] {
            recordsByChatId[req.chatId, default: []].append(req.record)
        }

        var sourcesByChatId: [String: [String: DelegationTargetSpec]] = [:]
        for (sid, src) in page.delegations?.sources ?? [:] {
            if let cid = sessionChatById[sid], !cid.isEmpty {
                sourcesByChatId[cid, default: [:]][sid] = src
            }
        }

        var anyChanged = false
        var anyIndexOrPendingUpdated = false
        var anyIndexUpdated = false
        for (cid, incoming) in recordsByChatId where !cid.isEmpty {
            let isPrivate = privateByChatId[cid] ?? false
            let cKey = chatKey(deviceId: deviceId, chatId: cid, isPrivate: isPrivate)
            let diff = mergeRecordsDiff(
                existing: chatRecordsByKey[cKey] ?? [],
                incoming: incoming,
                fromCache: fromCache
            )
            var chatChanged = false
            if !diff.changed.isEmpty {
                chatRecordsByKey[cKey] = diff.merged
                db.upsertRecords(scope: "chat:\(cKey)", records: diff.changed)
                chatChanged = true
            }
            if let incomingSources = sourcesByChatId[cid], !incomingSources.isEmpty {
                var merged = chatDelegationsByKey[cKey] ?? ChatDelegationsSpec()
                var nextSources = merged.sources ?? [:]
                var sourcesChanged = false
                for (sid, src) in incomingSources where nextSources[sid] != src {
                    nextSources[sid] = src
                    sourcesChanged = true
                }
                if sourcesChanged {
                    merged.sources = nextSources
                    chatDelegationsByKey[cKey] = merged
                    chatChanged = true
                }
            }
            let idxUpdated = reconcileConversationRecordsToIndexAndLiveOverlay(
                deviceId: deviceId,
                chatId: cid,
                isPrivate: isPrivate,
                from: incoming,
                fromCache: fromCache || isOlderPage,
                chatKey: cKey,
                rebuildProjections: false
            )
            let pendingRetired = reconcilePendingSends(
                deviceId: deviceId,
                chatId: cid,
                isPrivate: isPrivate,
                rebuildFeed: false
            )
            if idxUpdated { anyIndexUpdated = true }
            if idxUpdated || pendingRetired { anyIndexOrPendingUpdated = true }
            if chatChanged {
                anyChanged = true
                invalidateChatCache(forKey: cKey, bumpAgentTopics: false)
            }
        }
        if anyIndexOrPendingUpdated {
            invalidateDeviceProjections(
                deviceId: deviceId,
                invalidateTimelines: false,
                bumpDeviceSignal: true,
                affectedChatIds: nil,
                agentsChanged: false,
                rebuildFeed: true
            )
            if anyIndexUpdated {
                updateLiveActivity()
            }
        }
        if anyChanged {
            invalidateDrawerCache(forDevice: deviceId)
            invalidateAgentTopicsCache(deviceId: deviceId, agentId: agentId)
        }
    }

    private func isUnsettledRunForDelta(_ run: ArchiveRecord) -> Bool {
        let st = run.status
        if isActiveRunStatus(st) || st == "queued" || st == "unverifiable" || st == "paused" || st == "sending" {
            return true
        }
        // Re-fetch any non-cancelled run that has no content, error, or steps yet
        // (e.g. from an offline Hub hot-cache page or mid-transition snapshot) so
        // completed reply text can never be permanently skipped by `&after=`.
        if st != "cancelled" && (run.items ?? []).isEmpty && (run.error ?? "").isEmpty && (run.stepCount ?? 0) == 0 {
            return true
        }
        return false
    }

    private func deltaAfterSequence(
        for runs: [ArchiveRecord],
        expectedSessions: [ArchiveRecord] = []
    ) -> Int64 {
        guard !runs.isEmpty else { return 0 }
        let unsettledSeqs = runs
            .filter(isUnsettledRunForDelta)
            .compactMap(\.sequence)
        if let oldestUnsettled = unsettledSeqs.min() {
            return max(0, oldestUnsettled - 1)
        }
        if !expectedSessions.isEmpty {
            let runsBySession = Dictionary(grouping: runs, by: { $0.sessionId ?? "" })
            for sess in expectedSessions {
                let sessRuns = runsBySession[sess.id] ?? []
                let expectedUnread = sess.unreadSequence ?? 0
                let cachedUnread = sessRuns.compactMap(\.unreadSequence).max() ?? 0
                if expectedUnread > cachedUnread {
                    return 0
                }
                if (sess.replyCount ?? 0) > 0 && sessRuns.isEmpty {
                    return 0
                }
                let expectedFinishedTs = LeverDate.timestamp(sess.finishedAt)
                if expectedFinishedTs > 0 {
                    let cachedFinishedTs = sessRuns.map { LeverDate.timestamp($0.finishedAt) }.max() ?? 0
                    if expectedFinishedTs > cachedFinishedTs + 0.5 {
                        return 0
                    }
                }
            }
        }
        return runs.compactMap(\.sequence).max() ?? 0
    }

    private func hasUnverifiableRuns(inChatKey key: String, topicId: String? = nil) -> Bool {
        guard let records = chatRecordsByKey[key] else { return false }
        return records.contains { rec in
            guard rec.kind == "run", rec.superseded != true else { return false }
            if let topicId, rec.sessionId != topicId { return false }
            return rec.status == "unverifiable"
        }
    }

    func prewarmActiveConversationMarkdown() {
        guard let key = activeChatKey, let records = chatRecordsByKey[key], !records.isEmpty else { return }
        prewarmMarkdownBackground(from: records, focusSessionId: activeTopicId)
    }

    private nonisolated static func orderedRunsForPrewarm(from records: [ArchiveRecord], focusSessionId: String? = nil) -> [ArchiveRecord] {
        let runs = records.filter { $0.kind == "run" && $0.superseded != true }
        return runs.sorted { lhs, rhs in
            if let focusSessionId {
                let lf = lhs.sessionId == focusSessionId
                let rf = rhs.sessionId == focusSessionId
                if lf != rf { return lf }
            }
            let ls = lhs.sequence ?? 0
            let rs = rhs.sequence ?? 0
            if ls != rs { return ls > rs }
            return lhs.id > rhs.id
        }
    }

    private func prewarmMarkdownUrgent(
        from records: [ArchiveRecord],
        focusSessionId: String? = nil,
        maxRuns: Int = 12
    ) {
        guard !records.isEmpty else { return }
        Task.detached(priority: .userInitiated) {
            let ordered = Self.orderedRunsForPrewarm(from: records, focusSessionId: focusSessionId)
            guard !ordered.isEmpty else { return }
            let prioritySlice = Array(ordered.prefix(maxRuns))
            let batches = MarkdownRenderExtractor.prewarmBatches(from: prioritySlice)
            if !batches.final.isEmpty || !batches.streaming.isEmpty {
                await CachedMarkdownParser.shared.prewarmNow(
                    final: batches.final,
                    streaming: batches.streaming,
                    maxConcurrent: 4,
                    priority: .userInitiated,
                    timeout: nil
                )
            }
            if ordered.count > maxRuns {
                let rest = Array(ordered.dropFirst(maxRuns))
                let restBatches = MarkdownRenderExtractor.prewarmBatches(from: rest)
                if !restBatches.final.isEmpty || !restBatches.streaming.isEmpty {
                    CachedMarkdownParser.shared.prewarmBackground(
                        final: restBatches.final,
                        streaming: restBatches.streaming,
                        maxConcurrent: 2
                    )
                }
            }
        }
    }

    private func prewarmMarkdownNow(
        from records: [ArchiveRecord],
        focusSessionId: String? = nil,
        maxPriorityRuns: Int = 12,
        maxConcurrent: Int = 4,
        priority: TaskPriority = .userInitiated,
        timeout: Duration? = .milliseconds(160)
    ) async {
        guard !records.isEmpty else { return }
        let extracted = await Task.detached(priority: priority) { () -> (priority: (final: [String], streaming: [String]), rest: [ArchiveRecord]) in
            let ordered = Self.orderedRunsForPrewarm(from: records, focusSessionId: focusSessionId)
            guard !ordered.isEmpty else { return (([], []), []) }
            let head = Array(ordered.prefix(maxPriorityRuns))
            let tail = ordered.count > maxPriorityRuns ? Array(ordered.dropFirst(maxPriorityRuns)) : []
            return (MarkdownRenderExtractor.prewarmBatches(from: head), tail)
        }.value
        let batches = extracted.priority
        if !batches.final.isEmpty || !batches.streaming.isEmpty {
            await CachedMarkdownParser.shared.prewarmNow(
                final: batches.final,
                streaming: batches.streaming,
                maxConcurrent: maxConcurrent,
                priority: priority,
                timeout: timeout
            )
        }
        if !extracted.rest.isEmpty {
            let rest = extracted.rest
            Task.detached(priority: .utility) {
                let restBatches = MarkdownRenderExtractor.prewarmBatches(from: rest)
                if !restBatches.final.isEmpty || !restBatches.streaming.isEmpty {
                    CachedMarkdownParser.shared.prewarmBackground(
                        final: restBatches.final,
                        streaming: restBatches.streaming,
                        maxConcurrent: 2
                    )
                }
            }
        }
    }

    private func prewarmMarkdownBackground(
        from records: [ArchiveRecord],
        focusSessionId: String? = nil
    ) {
        guard !records.isEmpty else { return }
        Task.detached(priority: .utility) {
            let ordered = Self.orderedRunsForPrewarm(from: records, focusSessionId: focusSessionId)
            guard !ordered.isEmpty else { return }
            let batches = MarkdownRenderExtractor.prewarmBatches(from: ordered)
            guard !batches.final.isEmpty || !batches.streaming.isEmpty else { return }
            CachedMarkdownParser.shared.prewarmBackground(
                final: batches.final,
                streaming: batches.streaming,
                maxConcurrent: 2
            )
        }
    }

    func refreshChatByKey(
        _ key: String,
        spacePath overridePath: String? = nil,
        showLoading: Bool = false,
        recordError: Bool? = nil,
        forceFresh: Bool = false
    ) async {
        guard let sPath = overridePath ?? spacePath else { return }
        let shouldRecordError = recordError ?? showLoading

        if let existing = inFlightChatRefreshTasks[key] {
            let insertedLoading = showLoading && loadingChatKeys.insert(key).inserted
            let succeeded = await existing.task.value
            if insertedLoading {
                loadingChatKeys.remove(key)
            }
            if (!forceFresh && succeeded) || Task.isCancelled { return }
        }

        let task = registerInFlightChatTask(
            forKey: key,
            isBackground: false,
            priority: showLoading ? .userInitiated : .medium
        ) { [weak self] in
            guard let self else { return false }
            return await self.performChatRefresh(
                key,
                spacePath: sPath,
                showLoading: showLoading,
                isBackground: false,
                recordError: shouldRecordError
            )
        }
        _ = await task.value
    }

    private func performChatRefresh(
        _ key: String,
        spacePath sPath: String,
        showLoading: Bool,
        isBackground: Bool,
        recordError: Bool? = nil
    ) async -> Bool {
        guard let parsed = parseChatKey(key) else { return false }
        let revision = workspaceRevision
        let shouldRecordError = recordError ?? !isBackground

        if showLoading {
            loadingChatKeys.insert(key)
        }
        if !isBackground {
            let immediateSync = showLoading || isForegroundSyncing || hasPushCompletionHint(forChatKey: key, topicId: nil)
            beginChatSyncIndicator(key: key, immediate: immediateSync)
        }
        defer {
            if showLoading {
                loadingChatKeys.remove(key)
            }
            if !isBackground {
                endChatSyncIndicator(key: key)
            }
        }

        var afterSeq: Int64 = 0
        if (loadedTailKeys.contains(key) || hydratedMainChatKeys.contains(key)), let existing = chatRecordsByKey[key] {
            let mainSessId = existing.first(where: { $0.kind == "session" && $0.type == "main" })?.id
            var chatPageRuns: [ArchiveRecord] = []
            var minTopicRun: [String: ArchiveRecord] = [:]
            for r in existing where r.kind == "run" && r.superseded != true {
                if let mainSessId, r.sessionId == mainSessId {
                    chatPageRuns.append(r)
                } else if let sid = r.sessionId, !sid.isEmpty {
                    if let cur = minTopicRun[sid] {
                        if (r.sequence ?? Int64.max) < (cur.sequence ?? Int64.max) {
                            minTopicRun[sid] = r
                        }
                    } else {
                        minTopicRun[sid] = r
                    }
                }
            }
            chatPageRuns.append(contentsOf: minTopicRun.values)

            let indexSessions = mergedIndex(for: parsed.deviceId).filter {
                $0.kind == "session" && $0.chatId == parsed.chatId
            }
            var expectedSessions: [ArchiveRecord] = []
            for sess in indexSessions {
                if sess.type == "main" || (mainSessId != nil && sess.id == mainSessId) {
                    expectedSessions.append(sess)
                } else if minTopicRun[sess.id] != nil && (sess.replyCount ?? 0) <= 1 {
                    expectedSessions.append(sess)
                }
            }
            afterSeq = deltaAfterSequence(for: chatPageRuns, expectedSessions: expectedSessions)
        }

        do {
            let page = try await ownerHistory(device: parsed.deviceId, space: sPath, chat: parsed.chatId, after: afterSeq)
            guard !Task.isCancelled, revision == workspaceRevision else { return false }
            let incoming = page.records
            let mainSessId = incoming.first(where: { $0.kind == "session" && $0.type == "main" })?.id
                ?? (chatRecordsByKey[key] ?? []).first(where: { $0.kind == "session" && $0.type == "main" })?.id
            let hasCachedChat = !(chatRecordsByKey[key] ?? []).isEmpty
            if !hasCachedChat {
                await prewarmMarkdownNow(
                    from: incoming,
                    focusSessionId: mainSessId,
                    maxPriorityRuns: 12,
                    maxConcurrent: isBackground ? 2 : 4,
                    priority: isBackground ? .utility : .userInitiated,
                    timeout: isBackground ? .milliseconds(400) : .milliseconds(80)
                )
            } else {
                Task { [weak self] in
                    await self?.prewarmMarkdownNow(
                        from: incoming,
                        focusSessionId: mainSessId,
                        maxPriorityRuns: 12,
                        maxConcurrent: isBackground ? 2 : 4,
                        priority: .utility,
                        timeout: .milliseconds(200)
                    )
                }
            }
            guard !Task.isCancelled, revision == workspaceRevision else { return false }
            chatRefreshGeneration[key, default: 0] &+= 1
            var chatChanged = false
            let diff = mergeRecordsDiff(
                existing: chatRecordsByKey[key] ?? [],
                incoming: incoming,
                fromCache: page.fromCache
            )
            var nextRecords = diff.merged
            if !diff.changed.isEmpty {
                chatChanged = true
                db.upsertRecords(scope: "chat:\(key)", records: diff.changed)
            }
            if !page.fromCache {
                let pruned = pruneStaleRecordsInWindow(
                    existing: nextRecords,
                    page: page,
                    chatId: parsed.chatId,
                    mainSessionId: mainSessId,
                    topicId: nil
                )
                if !pruned.deletedKeys.isEmpty {
                    nextRecords = pruned.records
                    chatChanged = true
                    db.deleteRecords(scope: "chat:\(key)", keys: pruned.deletedKeys)
                }
            }
            if chatChanged {
                chatRecordsByKey[key] = nextRecords
                if !liveItemTextByKey.isEmpty {
                    for rec in diff.changed where rec.kind == "run" {
                        syncLiveItemTextBoxes(for: rec)
                    }
                }
            }
            if hasNativeOwner(parsed.deviceId) {
                let sortedQueued = page.queuedRuns.sorted { ($0.sequence ?? 0) < ($1.sequence ?? 0) }
                if !page.fromCache || (queuedRunsByChatKey[key]?.isEmpty ?? true) {
                    if queuedRunsByChatKey[key] != sortedQueued {
                        queuedRunsByChatKey[key] = sortedQueued
                        chatChanged = true
                    }
                }
                let mergedComps = mergeComparisons(existing: comparisonsByChatKey[key] ?? [], incoming: page.comparisons)
                if comparisonsByChatKey[key] != mergedComps {
                    comparisonsByChatKey[key] = mergedComps
                    chatChanged = true
                }
                if let incomingDel = page.delegations, chatDelegationsByKey[key] != incomingDel {
                    chatDelegationsByKey[key] = incomingDel
                    attentionStateVersion &+= 1
                    chatChanged = true
                }
            }
            let indexUpdated = reconcileConversationRecordsToIndexAndLiveOverlay(
                deviceId: parsed.deviceId,
                chatId: parsed.chatId,
                isPrivate: parsed.isPrivate,
                from: incoming,
                queuedRuns: hasNativeOwner(parsed.deviceId) ? page.queuedRuns : [],
                authoritativeQueuedScope: (!page.fromCache && hasNativeOwner(parsed.deviceId)) ? .chat(chatId: parsed.chatId) : .none,
                fromCache: page.fromCache,
                chatKey: key,
                rebuildProjections: false
            )
            let pendingRetired = reconcilePendingSends(
                deviceId: parsed.deviceId,
                chatId: parsed.chatId,
                isPrivate: parsed.isPrivate,
                rebuildFeed: false
            )
            if !page.fromCache {
                postResumeSyncedConversationKeys.insert(key)
                mainChatNeedsRefreshByKey.remove(key)
                clearPushCompletionHints(deviceId: parsed.deviceId, chatId: parsed.chatId, topicId: nil)
            }
            if indexUpdated || pendingRetired {
                invalidateDeviceProjections(
                    deviceId: parsed.deviceId,
                    invalidateTimelines: false,
                    bumpDeviceSignal: true,
                    affectedChatIds: nil,
                    agentsChanged: false,
                    rebuildFeed: true
                )
                if indexUpdated {
                    updateLiveActivity()
                }
            }
            if chatChanged {
                invalidateChatCache(forKey: key)
                if key == activeChatKey {
                    invalidateDrawerCache(forDevice: parsed.deviceId)
                }
            }
            if key == activeChatKey, let comps = comparisonsByChatKey[key], !comps.isEmpty {
                refreshActiveComparisons(deviceId: parsed.deviceId, comparisons: comps)
            }
            if chatLoadErrorByKey[key] != nil {
                chatLoadErrorByKey.removeValue(forKey: key)
            }
            let hostRoute = hostDevices.first(where: { $0.id == parsed.deviceId })?.route?.trimmingCharacters(in: .whitespacesAndNewlines)
            let nextStream = (hostRoute == "relay" && !parsed.isPrivate) ? "relay" : "lan"
            if chatRouteStreamByKey[key] != nextStream {
                chatRouteStreamByKey[key] = nextStream
            }
            let wasInitialTail = !loadedTailKeys.contains(key)
            if !page.fromCache {
                loadedTailKeys.insert(key)
            }
            hydratedMainChatKeys.insert(key)

            let deltaHasGap = !wasInitialTail
                && afterSeq > 0
                && page.hasMore == true
                && (page.minEntrySequence ?? 0) > afterSeq

            if wasInitialTail || hasMoreMainByKey[key] == nil || deltaHasGap {
                let nextMore: Bool
                let nextCursor: Int64?
                if let explicitMore = page.hasMore {
                    if explicitMore,
                       let cursor = page.minEntrySequence
                        ?? incoming.filter({ $0.kind == "run" && $0.superseded != true }).compactMap(\.sequence).min(),
                       cursor > 1 {
                        nextMore = true
                        nextCursor = cursor
                    } else {
                        nextMore = false
                        nextCursor = nil
                    }
                } else {
                    let mainSessId = incoming.first(where: { $0.kind == "session" && $0.type == "main" })?.id
                        ?? diff.merged.first(where: { $0.kind == "session" && $0.type == "main" })?.id
                    if let mainSessId {
                        let mainRuns = incoming.filter { $0.kind == "run" && $0.sessionId == mainSessId && $0.superseded != true }
                        let minSeq = mainRuns.compactMap(\.sequence).min() ?? 0
                        nextMore = mainRuns.count >= pageSize && minSeq > 1
                        nextCursor = nextMore ? minSeq : nil
                    } else {
                        nextMore = false
                        nextCursor = nil
                    }
                }
                if hasMoreMainByKey[key] != nextMore {
                    hasMoreMainByKey[key] = nextMore
                }
                if chatNextBeforeByKey[key] != nextCursor {
                    if let nextCursor {
                        chatNextBeforeByKey[key] = nextCursor
                    } else {
                        chatNextBeforeByKey.removeValue(forKey: key)
                    }
                }
            }
            return true
        } catch {
            if shouldRecordError && !(error is CancellationError) {
                chatLoadErrorByKey[key] = error.localizedDescription
            }
            return false
        }
    }

    func loadOlderChatRuns(deviceId: String, chatId: String, isPrivate: Bool) async {
        guard let sPath = spacePath else { return }
        let revision = workspaceRevision
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        guard !loadingOlderKeys.contains(key) else { return }

        let snapshot = timelineSnapshot(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        guard let oldestSeq = chatNextBeforeByKey[key] ?? snapshot.oldestMainSequence, oldestSeq > 1 else {
            hasMoreMainByKey[key] = false
            chatNextBeforeByKey.removeValue(forKey: key)
            return
        }

        loadingOlderKeys.insert(key)
        defer { loadingOlderKeys.remove(key) }

        do {
            let page = try await ownerHistory(device: deviceId, space: sPath, chat: chatId, before: oldestSeq)
            guard revision == workspaceRevision else { return }
            let incoming = page.records
            let mainId = snapshot.mainSession?.id
            await prewarmMarkdownNow(from: incoming, focusSessionId: mainId, timeout: .milliseconds(250))
            guard revision == workspaceRevision else { return }
            let olderMainRuns = incoming.filter {
                $0.kind == "run" && $0.sessionId == mainId && $0.superseded != true && ($0.sequence ?? Int64.max) < oldestSeq
            }
            let diff = mergeRecordsDiff(
                existing: chatRecordsByKey[key] ?? [],
                incoming: incoming,
                fromCache: page.fromCache,
                isOlderPage: true
            )
            var changed = false
            if !diff.changed.isEmpty {
                chatRecordsByKey[key] = diff.merged
                changed = true
                db.upsertRecords(scope: "chat:\(key)", records: diff.changed)
            }
            if !page.comparisons.isEmpty {
                let mergedComps = mergeComparisons(existing: comparisonsByChatKey[key] ?? [], incoming: page.comparisons)
                if comparisonsByChatKey[key] != mergedComps {
                    comparisonsByChatKey[key] = mergedComps
                    changed = true
                }
            }
            if changed {
                invalidateChatCache(forKey: key)
                drawerDataCache.removeAll(keepingCapacity: true)
            }
            if let explicitMore = page.hasMore {
                let nextCursor = page.minEntrySequence
                    ?? incoming.filter { $0.kind == "run" && $0.superseded != true && ($0.sequence ?? Int64.max) < oldestSeq }.compactMap(\.sequence).min()
                if explicitMore, let nextCursor, nextCursor > 1, nextCursor < oldestSeq {
                    hasMoreMainByKey[key] = true
                    chatNextBeforeByKey[key] = nextCursor
                } else {
                    hasMoreMainByKey[key] = false
                    chatNextBeforeByKey.removeValue(forKey: key)
                }
            } else {
                let minReturned = olderMainRuns.compactMap(\.sequence).min() ?? 0
                if olderMainRuns.count < pageSize || minReturned <= 1 || minReturned >= oldestSeq {
                    hasMoreMainByKey[key] = false
                    chatNextBeforeByKey.removeValue(forKey: key)
                } else {
                    chatNextBeforeByKey[key] = minReturned
                }
            }
        } catch {
            chatLoadErrorByKey[key] = error.localizedDescription
        }
    }

    private func cancelBackgroundTopicPrefetches(exceptChatKey keepChatKey: String? = nil, exceptTopicKey keepTopicKey: String? = nil) {
        chatTopicPrefetchTask?.cancel()
        chatTopicPrefetchTask = nil
        chatTopicPrefetchTargetChatKey = nil
        feedPreloadDelayTask?.cancel()
        feedPreloadDelayTask = nil
        feedPreloadTask?.cancel()
        feedPreloadTask = nil
        feedDiskHydrationTask?.cancel()
        feedDiskHydrationTask = nil
        drawerPrewarmTask?.cancel()
        drawerPrewarmTask = nil
        for (cKey, entry) in inFlightChatRefreshTasks where entry.isBackground && cKey != keepChatKey {
            entry.task.cancel()
            inFlightChatRefreshTasks.removeValue(forKey: cKey)
        }
        if let keepChatKey, let existing = inFlightChatRefreshTasks[keepChatKey], existing.isBackground {
            inFlightChatRefreshTasks[keepChatKey] = (id: existing.id, task: existing.task, isBackground: false)
        }
        for (tKey, entry) in inFlightTopicRefreshTasks where entry.isBackground && tKey != keepTopicKey {
            entry.task.cancel()
            inFlightTopicRefreshTasks.removeValue(forKey: tKey)
        }
        if let keepTopicKey, let existing = inFlightTopicRefreshTasks[keepTopicKey], existing.isBackground {
            inFlightTopicRefreshTasks[keepTopicKey] = (id: existing.id, task: existing.task, isBackground: false)
        }
    }

    private func registerInFlightTopicTask(
        forKey tKey: String,
        isBackground: Bool,
        priority: TaskPriority,
        operation: @escaping @MainActor () async -> Bool
    ) -> Task<Bool, Never> {
        let taskId = UUID()
        let task = Task<Bool, Never>(priority: priority) { [weak self] in
            defer {
                if let self, self.inFlightTopicRefreshTasks[tKey]?.id == taskId {
                    self.inFlightTopicRefreshTasks.removeValue(forKey: tKey)
                }
            }
            return await operation()
        }
        inFlightTopicRefreshTasks[tKey] = (id: taskId, task: task, isBackground: isBackground)
        return task
    }

    private func hydrateTopicTailFromDisk(
        chatKey key: String,
        topicKey tKey: String,
        topicId: String,
        revision: Int,
        isBackground: Bool
    ) async {
        guard !hydratedTopicKeys.contains(tKey) && !loadedTailKeys.contains(tKey) else { return }
        if let existingTask = inFlightTopicDiskHydrationTasks[tKey] {
            await existingTask.value
            return
        }
        let task = Task<Void, Never>(priority: isBackground ? .utility : .userInitiated) { [weak self] in
            defer {
                if let self, self.workspaceRevision == revision {
                    self.inFlightTopicDiskHydrationTasks.removeValue(forKey: tKey)
                }
            }
            guard let self else { return }
            let startGen = self.chatRefreshGeneration[key] ?? 0
            let scope = "chat:\(key)"
            let cachedRecords = await self.db.loadChatTailRecordsAsync(scope: scope, topicId: topicId, runLimit: self.pageSize * 2)
            guard !Task.isCancelled, revision == self.workspaceRevision, !cachedRecords.isEmpty else { return }
            let focusRuns = cachedRecords.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            if !focusRuns.isEmpty {
                await self.prewarmMarkdownNow(
                    from: focusRuns,
                    focusSessionId: topicId,
                    maxPriorityRuns: 12,
                    maxConcurrent: isBackground ? 2 : 4,
                    priority: isBackground ? .utility : .userInitiated,
                    timeout: isBackground ? .milliseconds(300) : .milliseconds(100)
                )
                guard !Task.isCancelled, revision == self.workspaceRevision else { return }
            }
            guard !self.loadedTailKeys.contains(tKey), (self.chatRefreshGeneration[key] ?? 0) == startGen else { return }
            let diff = self.mergeRecordsDiff(
                existing: self.chatRecordsByKey[key] ?? [],
                incoming: cachedRecords,
                insertMissingOnly: true
            )
            if !diff.changed.isEmpty {
                self.chatRecordsByKey[key] = diff.merged
                self.invalidateChatCache(forKey: key)
            }
            if !focusRuns.isEmpty {
                self.hydratedTopicKeys.insert(tKey)
            }
        }
        inFlightTopicDiskHydrationTasks[tKey] = task
        await task.value
    }

    func awaitTopicReadyForSwitch(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String,
        timeout: Duration = .milliseconds(55)
    ) async {
        guard isPaired, !deviceId.isEmpty, !chatId.isEmpty, !topicId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)

        if !hydratedTopicKeys.contains(tKey) && !loadedTailKeys.contains(tKey) {
            if let diskTask = inFlightTopicDiskHydrationTasks[tKey] {
                await awaitTaskBounded(diskTask, timeout: timeout)
            } else {
                let revision = workspaceRevision
                let task = Task<Void, Never>(priority: .userInitiated) { [weak self] in
                    guard let self else { return }
                    await self.hydrateTopicTailFromDisk(
                        chatKey: key,
                        topicKey: tKey,
                        topicId: topicId,
                        revision: revision,
                        isBackground: false
                    )
                }
                await awaitTaskBounded(task, timeout: timeout)
            }
            return
        }
        let existingTopicRuns = (chatRecordsByKey[key] ?? []).filter {
            $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true
        }
        if !existingTopicRuns.isEmpty {
            await prewarmMarkdownNow(from: existingTopicRuns, focusSessionId: topicId, maxPriorityRuns: 12, timeout: timeout)
        }
    }

    /// Quietly warms local SQLite records and Markdown cache for the top active items visible
    /// in the right drawer (disk-only, zero network requests) so tapping any topic/chat renders instantly.
    func prewarmDrawerSessionsFromDisk(
        deviceId: String,
        topics: [AgentDrawerTopicItem],
        chats: [AgentDrawerChatItem]
    ) {
        guard isPaired, !deviceId.isEmpty else { return }
        drawerPrewarmTask?.cancel()
        let topTopics = Array(topics.prefix(8))
        let topChats = Array(chats.prefix(5))
        guard !topTopics.isEmpty || !topChats.isEmpty else { return }
        let revision = workspaceRevision
        drawerPrewarmTask = Task(priority: .utility) { [weak self] in
            defer {
                if let self, !Task.isCancelled {
                    self.drawerPrewarmTask = nil
                }
            }
            // Let the drawer open spring finish smoothly before touching SQLite or Markdown prewarm.
            try? await Task.sleep(for: .milliseconds(220))
            guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }

            for topic in topTopics {
                guard !Task.isCancelled, revision == self.workspaceRevision else { return }
                let key = self.chatKey(deviceId: deviceId, chatId: topic.chatId, isPrivate: topic.isPrivate)
                let tKey = self.topicPageKey(chatKey: key, topicId: topic.id)
                if !self.hydratedTopicKeys.contains(tKey) && !self.loadedTailKeys.contains(tKey) {
                    await self.hydrateTopicTailFromDisk(
                        chatKey: key,
                        topicKey: tKey,
                        topicId: topic.id,
                        revision: revision,
                        isBackground: true
                    )
                } else {
                    let existingRuns = (self.chatRecordsByKey[key] ?? []).filter {
                        $0.kind == "run" && $0.sessionId == topic.id && $0.superseded != true
                    }
                    if !existingRuns.isEmpty {
                        self.prewarmMarkdownBackground(from: existingRuns, focusSessionId: topic.id)
                    }
                }
                await Task.yield()
            }

            for chat in topChats {
                guard !Task.isCancelled, revision == self.workspaceRevision else { return }
                let key = self.chatKey(deviceId: deviceId, chatId: chat.id, isPrivate: chat.isPrivate)
                if !self.hydratedMainChatKeys.contains(key) && !self.loadedTailKeys.contains(key) {
                    await self.hydrateChatTailFromDisk(chatKey: key, revision: revision, isBackground: true)
                } else if let existing = self.chatRecordsByKey[key] {
                    let mainSessId = existing.first(where: { $0.kind == "session" && $0.type == "main" })?.id
                    self.prewarmMarkdownBackground(from: existing, focusSessionId: mainSessId)
                }
                await Task.yield()
            }
        }
    }

    /// Kicks off high-priority Markdown pre-warming & coalesced topic hydration immediately
    /// when the user taps a topic card or drawer item, before the navigation transition finishes.
    func prepareTopicForOpen(deviceId: String, chatId: String, isPrivate: Bool, topicId: String, overrideSpacePath: String? = nil) {
        guard isPaired, !deviceId.isEmpty, !chatId.isEmpty, !topicId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)

        cancelBackgroundTopicPrefetches(exceptTopicKey: tKey)

        // Immediately warm priority runs already in memory off-main-thread (0ms skip if cached).
        if let existing = chatRecordsByKey[key] {
            let topicRuns = existing.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            if !topicRuns.isEmpty {
                prewarmMarkdownUrgent(from: topicRuns, focusSessionId: topicId, maxRuns: 12)
            }
        }

        // Start a coalesced SQLite + network load immediately if not already in flight,
        // so TopicDetailView.task joins an already-running fetch instead of starting cold.
        if inFlightTopicRefreshTasks[tKey] != nil {
            return
        }
        guard let sPath = overrideSpacePath ?? spacePath else {
            if !hydratedTopicKeys.contains(tKey) && !loadedTailKeys.contains(tKey) && inFlightTopicDiskHydrationTasks[tKey] == nil {
                let revision = workspaceRevision
                Task(priority: .userInitiated) { [weak self] in
                    await self?.hydrateTopicTailFromDisk(
                        chatKey: key,
                        topicKey: tKey,
                        topicId: topicId,
                        revision: revision,
                        isBackground: false
                    )
                }
            }
            return
        }
        let revision = workspaceRevision
        _ = registerInFlightTopicTask(forKey: tKey, isBackground: false, priority: .userInitiated) { [weak self] in
            guard let self else { return false }
            await self.hydrateTopicTailFromDisk(
                chatKey: key,
                topicKey: tKey,
                topicId: topicId,
                revision: revision,
                isBackground: false
            )
            guard !Task.isCancelled, revision == self.workspaceRevision else { return false }
            return await self.performTopicRefresh(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                topicId: topicId,
                spacePath: sPath,
                showLoading: false,
                isBackground: false
            )
        }
    }

    func loadTopic(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) async {
        let revision = workspaceRevision
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        activeChatKey = key
        activeTopicId = topicId
        if chatLoadErrorByKey[tKey] != nil {
            chatLoadErrorByKey.removeValue(forKey: tKey)
        }
        cancelBackgroundTopicPrefetches(exceptTopicKey: tKey)

        let pendingRefresh = inFlightTopicRefreshTasks[tKey]
        // Hydrate focused topic tail from SQLite WAL (with Markdown pre-parsed before publishing)
        if !hydratedTopicKeys.contains(tKey) && !loadedTailKeys.contains(tKey) {
            await hydrateTopicTailFromDisk(
                chatKey: key,
                topicKey: tKey,
                topicId: topicId,
                revision: revision,
                isBackground: false
            )
            guard !Task.isCancelled, revision == workspaceRevision else { return }
        } else if let existing = chatRecordsByKey[key] {
            let topicRuns = existing.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            prewarmMarkdownBackground(from: topicRuns, focusSessionId: topicId)
        }

        // Join an already-running prepare/prefetch task for this exact topic instead of firing a duplicate fetch.
        if let existing = pendingRefresh {
            let hasTail = hydratedTopicKeys.contains(tKey) || loadedTailKeys.contains(tKey)
            let insertedLoading = !hasTail && loadingTopicKeys.insert(tKey).inserted
            let succeeded = await existing.task.value
            if insertedLoading {
                loadingTopicKeys.remove(tKey)
            }
            guard !Task.isCancelled, revision == workspaceRevision else { return }
            if succeeded {
                return
            }
        }

        guard let sPath = spacePath else { return }
        let hasTail = hydratedTopicKeys.contains(tKey) || loadedTailKeys.contains(tKey)
        await refreshTopic(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            topicId: topicId,
            spacePath: sPath,
            showLoading: !hasTail,
            recordError: true
        )
    }

    func refreshTopic(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String,
        spacePath overridePath: String? = nil,
        showLoading: Bool = false,
        recordError: Bool? = nil,
        forceFresh: Bool = false
    ) async {
        guard let sPath = overridePath ?? spacePath else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        let shouldRecordError = recordError ?? showLoading

        if let existing = inFlightTopicRefreshTasks[tKey] {
            if showLoading {
                let insertedLoading = loadingTopicKeys.insert(tKey).inserted
                let succeeded = await existing.task.value
                if insertedLoading {
                    loadingTopicKeys.remove(tKey)
                }
                if (!forceFresh && succeeded) || Task.isCancelled { return }
            } else {
                let succeeded = await existing.task.value
                if (!forceFresh && succeeded) || Task.isCancelled { return }
            }
        }

        let task = registerInFlightTopicTask(
            forKey: tKey,
            isBackground: false,
            priority: showLoading ? .userInitiated : .medium
        ) { [weak self] in
            guard let self else { return false }
            return await self.performTopicRefresh(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                topicId: topicId,
                spacePath: sPath,
                showLoading: showLoading,
                isBackground: false,
                recordError: shouldRecordError
            )
        }
        _ = await task.value
    }

    private func performTopicRefresh(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String,
        spacePath sPath: String,
        showLoading: Bool,
        isBackground: Bool,
        recordError: Bool? = nil
    ) async -> Bool {
        let revision = workspaceRevision
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        let shouldRecordError = recordError ?? !isBackground

        if showLoading {
            loadingTopicKeys.insert(tKey)
        }
        if !isBackground {
            let immediateSync = showLoading || isForegroundSyncing || hasPushCompletionHint(forChatKey: key, topicId: topicId)
            beginTopicSyncIndicator(topicKey: tKey, immediate: immediateSync)
        }
        defer {
            if showLoading {
                loadingTopicKeys.remove(tKey)
            }
            if !isBackground {
                endTopicSyncIndicator(topicKey: tKey)
            }
        }

        var afterSeq: Int64 = 0
        if (loadedTailKeys.contains(tKey) || hydratedTopicKeys.contains(tKey)), let existing = chatRecordsByKey[key] {
            let topicRuns = existing.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            let topicSession = mergedIndex(for: deviceId).first {
                $0.kind == "session" && $0.id == topicId
            }
            afterSeq = deltaAfterSequence(
                for: topicRuns,
                expectedSessions: topicSession.map { [$0] } ?? []
            )
        }

        do {
            let page = try await ownerHistory(device: deviceId, space: sPath, chat: chatId, topic: topicId, after: afterSeq)
            guard !Task.isCancelled, revision == workspaceRevision else { return false }
            let incoming = page.records
            let hasCachedTopic = (chatRecordsByKey[key] ?? []).contains(where: { $0.kind == "run" && $0.sessionId == topicId })
            if !hasCachedTopic {
                await prewarmMarkdownNow(
                    from: incoming,
                    focusSessionId: topicId,
                    maxPriorityRuns: 12,
                    maxConcurrent: isBackground ? 2 : 4,
                    priority: isBackground ? .utility : .userInitiated,
                    timeout: isBackground ? .milliseconds(400) : .milliseconds(80)
                )
            } else {
                Task { [weak self] in
                    await self?.prewarmMarkdownNow(
                        from: incoming,
                        focusSessionId: topicId,
                        maxPriorityRuns: 12,
                        maxConcurrent: isBackground ? 2 : 4,
                        priority: .utility,
                        timeout: .milliseconds(200)
                    )
                }
            }
            guard !Task.isCancelled, revision == workspaceRevision else { return false }
            chatRefreshGeneration[key, default: 0] &+= 1
            var topicChanged = false
            let diff = mergeRecordsDiff(
                existing: chatRecordsByKey[key] ?? [],
                incoming: incoming,
                fromCache: page.fromCache
            )
            var nextRecords = diff.merged
            if !diff.changed.isEmpty {
                topicChanged = true
                db.upsertRecords(scope: "chat:\(key)", records: diff.changed)
            }
            if !page.fromCache {
                let pruned = pruneStaleRecordsInWindow(
                    existing: nextRecords,
                    page: page,
                    chatId: chatId,
                    mainSessionId: nil,
                    topicId: topicId
                )
                if !pruned.deletedKeys.isEmpty {
                    nextRecords = pruned.records
                    topicChanged = true
                    db.deleteRecords(scope: "chat:\(key)", keys: pruned.deletedKeys)
                }
            }
            if topicChanged {
                chatRecordsByKey[key] = nextRecords
                if !liveItemTextByKey.isEmpty {
                    for rec in diff.changed where rec.kind == "run" {
                        syncLiveItemTextBoxes(for: rec)
                    }
                }
            }
            if hasNativeOwner(deviceId) {
                let sortedQueued = page.queuedRuns.sorted { ($0.sequence ?? 0) < ($1.sequence ?? 0) }
                if !page.fromCache || (queuedRunsByTopicKey[tKey]?.isEmpty ?? true) {
                    if queuedRunsByTopicKey[tKey] != sortedQueued {
                        queuedRunsByTopicKey[tKey] = sortedQueued
                        topicChanged = true
                    }
                }
                if let incomingDel = page.delegations, chatDelegationsByKey[key] != incomingDel {
                    chatDelegationsByKey[key] = incomingDel
                    attentionStateVersion &+= 1
                    topicChanged = true
                }
            }
            let indexUpdated = reconcileConversationRecordsToIndexAndLiveOverlay(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                from: incoming,
                queuedRuns: hasNativeOwner(deviceId) ? page.queuedRuns : [],
                authoritativeQueuedScope: (!page.fromCache && hasNativeOwner(deviceId)) ? .topic(chatId: chatId, topicId: topicId) : .none,
                fromCache: page.fromCache,
                chatKey: key,
                rebuildProjections: false
            )
            let pendingRetired = reconcilePendingSends(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                rebuildFeed: false
            )
            if !page.fromCache {
                postResumeSyncedConversationKeys.insert(tKey)
                clearPushCompletionHints(deviceId: deviceId, chatId: chatId, topicId: topicId)
            }
            if indexUpdated || pendingRetired {
                invalidateDeviceProjections(
                    deviceId: deviceId,
                    invalidateTimelines: false,
                    bumpDeviceSignal: true,
                    affectedChatIds: nil,
                    agentsChanged: false,
                    rebuildFeed: true
                )
                if indexUpdated {
                    updateLiveActivity()
                }
            }
            if topicChanged {
                invalidateChatCache(forKey: key)
                if key == activeChatKey {
                    invalidateDrawerCache(forDevice: deviceId)
                }
            }
            if chatLoadErrorByKey[tKey] != nil {
                chatLoadErrorByKey.removeValue(forKey: tKey)
            }
            let wasInitialTail = !loadedTailKeys.contains(tKey)
            if !page.fromCache {
                loadedTailKeys.insert(tKey)
            }
            hydratedTopicKeys.insert(tKey)

            let topicRuns = incoming.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            let deltaHasGap = !wasInitialTail
                && afterSeq > 0
                && topicRuns.count >= pageSize
                && (page.nextBefore ?? 0) > afterSeq

            if wasInitialTail || hasMoreTopicByKey[tKey] == nil || deltaHasGap {
                let minSeq = topicRuns.compactMap(\.sequence).min() ?? 0
                let nextMore: Bool
                let nextCursor: Int64?
                if let explicitNext = page.nextBefore, explicitNext > 0 {
                    nextCursor = explicitNext
                    nextMore = true
                } else if topicRuns.count >= pageSize && minSeq > 1 {
                    nextCursor = minSeq
                    nextMore = true
                } else {
                    nextCursor = nil
                    nextMore = false
                }
                if hasMoreTopicByKey[tKey] != nextMore {
                    hasMoreTopicByKey[tKey] = nextMore
                }
                if topicNextBeforeByKey[tKey] != nextCursor {
                    if let nextCursor {
                        topicNextBeforeByKey[tKey] = nextCursor
                    } else {
                        topicNextBeforeByKey.removeValue(forKey: tKey)
                    }
                }
            }
            return true
        } catch {
            if shouldRecordError && !(error is CancellationError) {
                chatLoadErrorByKey[tKey] = error.localizedDescription
            }
            return false
        }
    }

    // MARK: - Two-Stage Lazy Tool Steps Hydration

    func loadToolOutput(deviceId: String, runId: String, itemId: String) async throws -> String {
        guard let space = spacePath,
              let run = runId.addingPercentEncoding(withAllowedCharacters: .alphanumerics),
              let item = itemId.addingPercentEncoding(withAllowedCharacters: .alphanumerics) else {
            throw URLError(.badURL)
        }
        return try await bridge.request("GET", path: "\(space)/nodes/\(deviceId)/runs/\(run)/details/\(item)")
    }

    func runStepsKey(deviceId: String, runId: String) -> String {
        "\(deviceId):\(runId)"
    }

    func runSteps(deviceId: String, runId: String) -> [RunItem]? {
        runStepsByKey[runStepsKey(deviceId: deviceId, runId: runId)]
    }

    func isLoadingRunSteps(deviceId: String, runId: String) -> Bool {
        loadingRunStepsKeys.contains(runStepsKey(deviceId: deviceId, runId: runId))
    }

    /// Lazily fetches intermediate tool/reasoning/text timeline items for a single run when the user
    /// expands the collapsed work pill, caching the result in memory and SQLite WAL for 0ms re-expansion.
    func loadRunSteps(
        deviceId: String,
        runId: String,
        expectedCount: Int = 0,
        requireFullTimeline: Bool = false,
        requiredTextIds: Set<String> = []
    ) async {
        let revision = workspaceRevision
        let key = runStepsKey(deviceId: deviceId, runId: runId)
        let nativeOwner = hasNativeOwner(deviceId)
        let wantFullTimeline = requireFullTimeline && nativeOwner
        if let existing = runStepsByKey[key],
           RunResponseBreakdown.satisfiesExpectedSteps(
               existing,
               expectedCount: expectedCount,
               requireFullTimeline: wantFullTimeline,
               requiredTextIds: requiredTextIds
           ) {
            return
        }
        if let cached = await db.steps(device: deviceId, run: runId), !cached.isEmpty {
            guard revision == workspaceRevision else { return }
            runStepsByKey[key] = cached
            if RunResponseBreakdown.satisfiesExpectedSteps(
                cached,
                expectedCount: expectedCount,
                requireFullTimeline: wantFullTimeline,
                requiredTextIds: requiredTextIds
            ) {
                return
            }
        }
        guard !loadingRunStepsKeys.contains(key), let sPath = spacePath else { return }
        loadingRunStepsKeys.insert(key)
        defer { loadingRunStepsKeys.remove(key) }

        var fetched: [RunItem]?
        if nativeOwner {
            if let run: PeerHistory.Run = try? await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/runs/\(urlEncode(runId))"
            ) {
                fetched = run.items ?? []
            }
        }
        if fetched == nil {
            fetched = try? await bridge.request(
                "GET",
                path: "\(sPath)/runs/\(deviceId)/\(urlEncode(runId))/steps"
            )
        }
        guard revision == workspaceRevision else { return }
        if let steps = fetched {
            runStepsByKey[key] = steps
            if !steps.isEmpty {
                db.saveSteps(steps, device: deviceId, run: runId)
            }
        }
    }

    private enum FeedDiskHydrationTarget: Sendable {
        case topic(chatKey: String, topicKey: String, topicId: String)
        case chat(chatKey: String)
    }

    // Limit speculative traffic only. Visible history, disk hydration and
    // reconciliation always run regardless of the last probe latency.
    private enum HistoryPrefetch {
        case paused, limited, normal

        init(_ device: DeviceInfo?, rttMs overrideRttMs: Int64? = nil) {
            let effectiveRtt: Int64 = overrideRttMs ?? device?.rttMs ?? 0
            guard let device, device.online, !device.revoked, effectiveRtt < 1500 else {
                self = .paused
                return
            }
            self = device.route == "relay" || effectiveRtt >= 400 ? .limited : .normal
        }
    }

    private enum FeedPreloadTarget: Sendable {
        case topic(deviceId: String, chatId: String, isPrivate: Bool, topicId: String, cKey: String, tKey: String, sig: String)
        case chat(deviceId: String, cKey: String, sig: String)

        var deviceId: String {
            switch self {
            case let .topic(id, _, _, _, _, _, _), let .chat(id, _, _): id
            }
        }
    }

    private func topicPrefetchSignature(id: String, status: String, unreadSequence: Int64, replyCount: Int, pendingCount: Int) -> String {
        // Unified across Feed and Chat views so navigating between them never causes duplicate prefetches.
        if status == "running" || status == "unknown" || status == "queued" {
            return "\(status):\(id)"
        }
        return "settled:\(unreadSequence):\(replyCount):\(pendingCount)"
    }

    private func chatPrefetchSignature(row: AgentFeedRow, chat: ArchiveRecord) -> String {
        if row.isRunning {
            return "running:\(chat.id)"
        }
        return "settled:\(chat.id):\(Int(row.sortTimestamp)):\(row.pendingApprovalCount):\(chat.updatedAt ?? ""):\(row.preview)"
    }

    /// Quietly prefetches and pre-renders Markdown for the top recent/active/unread topics
    /// inside the currently open Chat so tapping any topic card opens with formatted Markdown on Frame 0.
    func scheduleChatTopicPrefetch(forChatKey key: String, spacePath overridePath: String? = nil) {
        guard isPaired,
              activeChatKey == key,
              activeTopicId == nil,
              let sPath = overridePath ?? spacePath,
              let parsed = parseChatKey(key) else { return }

        if let existing = chatRecordsByKey[key], !existing.isEmpty {
            prewarmMarkdownBackground(from: existing)
        }

        let targetDevice = devices.first { $0.id == parsed.deviceId }
        let policy = HistoryPrefetch(targetDevice, rttMs: targetDevice.flatMap { deviceRttMs(for: $0) })
        guard policy != .paused else { return }
        let snap = timelineSnapshot(deviceId: parsed.deviceId, chatId: parsed.chatId, isPrivate: parsed.isPrivate)
        let prioritizedTopics = snap.topics
            .filter { $0.status != "sending" }
            .sorted { lhs, rhs in
                func score(_ t: TopicSummary) -> Int {
                    if t.status == "approval" || t.status == "unknown" { return 4 }
                    if t.isUnread { return 3 }
                    if t.status == "running" || t.status == "queued" { return 2 }
                    if t.isPinned { return 1 }
                    return 0
                }
                let ls = score(lhs), rs = score(rhs)
                if ls != rs { return ls > rs }
                if lhs.isCleared != rhs.isCleared { return !lhs.isCleared }
                if lhs.updatedTimestamp != rhs.updatedTimestamp { return lhs.updatedTimestamp > rhs.updatedTimestamp }
                return lhs.id < rhs.id
            }

        var candidates: [(topicId: String, tKey: String, sig: String)] = []
        for topic in prioritizedTopics.prefix(policy == .limited ? 2 : 12) {
            let tKey = topicPageKey(chatKey: key, topicId: topic.id)
            let sig = topicPrefetchSignature(
                id: topic.id,
                status: topic.status,
                unreadSequence: topic.unreadSequence,
                replyCount: topic.replyCount,
                pendingCount: topic.pendingRequest == nil ? 0 : 1
            )
            if prefetchedTopicSignatureByKey[tKey] == sig { continue }
            candidates.append((topic.id, tKey, sig))
        }
        guard !candidates.isEmpty else { return }

        if chatTopicPrefetchTask != nil && chatTopicPrefetchTargetChatKey == key {
            return
        }
        chatTopicPrefetchTask?.cancel()
        chatTopicPrefetchTargetChatKey = key
        let revision = workspaceRevision
        chatTopicPrefetchTask = Task(priority: .utility) { [weak self] in
            defer {
                if let self, self.chatTopicPrefetchTargetChatKey == key {
                    self.chatTopicPrefetchTask = nil
                    self.chatTopicPrefetchTargetChatKey = nil
                }
            }
            // Let push/pop transition animations complete at 120fps before starting background prefetch.
            try? await Task.sleep(for: .milliseconds(380))
            guard !Task.isCancelled,
                  let self,
                  self.isPaired,
                  revision == self.workspaceRevision,
                  self.activeChatKey == key,
                  self.activeTopicId == nil else { return }
            let maxConcurrency = policy == .limited ? 1 : 2
            await withTaskGroup(of: Void.self) { group in
                var nextIndex = 0
                func enqueueNext() {
                    guard nextIndex < candidates.count else { return }
                    let item = candidates[nextIndex]
                    nextIndex += 1
                    group.addTask { @MainActor [weak self] in
                        guard !Task.isCancelled,
                              let self,
                              self.isPaired,
                              revision == self.workspaceRevision,
                              self.activeChatKey == key,
                              self.activeTopicId == nil else { return }
                        if self.prefetchedTopicSignatureByKey[item.tKey] == item.sig { return }
                        if self.inFlightTopicRefreshTasks[item.tKey] != nil { return }
                        let task = self.registerInFlightTopicTask(
                            forKey: item.tKey,
                            isBackground: true,
                            priority: .utility
                        ) { [weak self] in
                            guard let self else { return false }
                            await self.hydrateTopicTailFromDisk(
                                chatKey: key,
                                topicKey: item.tKey,
                                topicId: item.topicId,
                                revision: revision,
                                isBackground: true
                            )
                            guard !Task.isCancelled, revision == self.workspaceRevision else { return false }
                            return await self.performTopicRefresh(
                                deviceId: parsed.deviceId,
                                chatId: parsed.chatId,
                                isPrivate: parsed.isPrivate,
                                topicId: item.topicId,
                                spacePath: sPath,
                                showLoading: false,
                                isBackground: true
                            )
                        }
                        let ok = await task.value
                        if ok && revision == self.workspaceRevision && !self.hasUnverifiableRuns(inChatKey: key, topicId: item.topicId) {
                            self.prefetchedTopicSignatureByKey[item.tKey] = item.sig
                        }
                    }
                }
                for _ in 0..<min(maxConcurrency, candidates.count) {
                    enqueueNext()
                }
                while await group.next() != nil {
                    guard !Task.isCancelled,
                          self.isPaired,
                          revision == self.workspaceRevision,
                          self.activeChatKey == key,
                          self.activeTopicId == nil else {
                        group.cancelAll()
                        break
                    }
                    enqueueNext()
                }
            }
        }
    }

    /// Hydrates cached SQLite tails & pre-parses Markdown for top visible chats and sub-topics
    /// immediately on the Messages screen (local disk only, zero network) so first-tap open is instant.
    func scheduleFeedDiskHydration() {
        guard isPaired, activeChatKey == nil, !cachedFeedRows.isEmpty else { return }
        var urgentTargets: [FeedDiskHydrationTarget] = []
        var normalTargets: [FeedDiskHydrationTarget] = []
        var seenTopics: Set<String> = []
        var seenChats: Set<String> = []
        var topicCount = 0
        var chatCount = 0
        let maxTopics = 20
        let maxChats = 12

        // Pass 1: high-priority unread / approval / running topics and chats first.
        for row in cachedFeedRows {
            for cue in row.activeTopics where topicCount < maxTopics {
                let isUrgent = cue.status == "approval" || cue.status == "unknown" || cue.isUnread || cue.status == "running" || cue.status == "queued"
                guard isUrgent else { continue }
                let cKey = chatKey(deviceId: row.device.id, chatId: cue.chatId, isPrivate: cue.isPrivate)
                let tKey = topicPageKey(chatKey: cKey, topicId: cue.id)
                guard !hydratedTopicKeys.contains(tKey), !loadedTailKeys.contains(tKey), seenTopics.insert(tKey).inserted else { continue }
                urgentTargets.append(.topic(chatKey: cKey, topicKey: tKey, topicId: cue.id))
                topicCount += 1
            }
            if chatCount < maxChats,
               let chat = row.latestChat,
               (row.pendingApprovalCount > 0 || row.unreadSessionCount > 0 || row.isRunning) {
                let cKey = chatKey(deviceId: row.device.id, chatId: chat.id, isPrivate: chat.isPrivate)
                if !hydratedMainChatKeys.contains(cKey), !loadedTailKeys.contains(cKey), seenChats.insert(cKey).inserted {
                    urgentTargets.append(.chat(chatKey: cKey))
                    chatCount += 1
                }
            }
        }

        // Pass 2: remaining visible active topics & chats in Feed visual order.
        for row in cachedFeedRows {
            if chatCount < maxChats, let chat = row.latestChat {
                let cKey = chatKey(deviceId: row.device.id, chatId: chat.id, isPrivate: chat.isPrivate)
                if !hydratedMainChatKeys.contains(cKey), !loadedTailKeys.contains(cKey), seenChats.insert(cKey).inserted {
                    normalTargets.append(.chat(chatKey: cKey))
                    chatCount += 1
                }
            }
            for cue in row.activeTopics where topicCount < maxTopics {
                let cKey = chatKey(deviceId: row.device.id, chatId: cue.chatId, isPrivate: cue.isPrivate)
                let tKey = topicPageKey(chatKey: cKey, topicId: cue.id)
                guard !hydratedTopicKeys.contains(tKey), !loadedTailKeys.contains(tKey), seenTopics.insert(tKey).inserted else { continue }
                normalTargets.append(.topic(chatKey: cKey, topicKey: tKey, topicId: cue.id))
                topicCount += 1
            }
            if topicCount >= maxTopics && chatCount >= maxChats { break }
        }

        let targets = urgentTargets + normalTargets
        guard !targets.isEmpty else { return }

        feedDiskHydrationTask?.cancel()
        let revision = workspaceRevision
        feedDiskHydrationTask = Task(priority: .utility) { [weak self] in
            defer {
                if let self, self.workspaceRevision == revision {
                    self.feedDiskHydrationTask = nil
                }
            }
            guard let self else { return }
            let maxConcurrency = 2
            await withTaskGroup(of: Void.self) { group in
                var nextIndex = 0
                func enqueueNext() {
                    guard nextIndex < targets.count else { return }
                    let target = targets[nextIndex]
                    nextIndex += 1
                    group.addTask { @MainActor [weak self] in
                        guard !Task.isCancelled,
                              let self,
                              self.isPaired,
                              revision == self.workspaceRevision,
                              self.activeChatKey == nil else { return }
                        switch target {
                        case let .topic(cKey, tKey, topicId):
                            await self.hydrateTopicTailFromDisk(
                                chatKey: cKey,
                                topicKey: tKey,
                                topicId: topicId,
                                revision: revision,
                                isBackground: true
                            )
                        case let .chat(cKey):
                            await self.hydrateChatTailFromDisk(
                                chatKey: cKey,
                                revision: revision,
                                isBackground: true
                            )
                        }
                    }
                }
                for _ in 0..<min(maxConcurrency, targets.count) {
                    enqueueNext()
                }
                while await group.next() != nil {
                    guard !Task.isCancelled,
                          self.isPaired,
                          revision == self.workspaceRevision,
                          self.activeChatKey == nil else {
                        group.cancelAll()
                        break
                    }
                    enqueueNext()
                }
            }
        }
    }

    func scheduleFeedPreloadIfNeeded(deferMs: Int = 420) {
        guard isPaired, activeChatKey == nil else { return }
        feedPreloadDelayTask?.cancel()
        if deferMs <= 0 {
            feedPreloadDelayTask = nil
            scheduleFeedDiskHydration()
            if let sPath = spacePath {
                scheduleFeedPreload(spacePath: sPath)
            }
            return
        }
        let revision = workspaceRevision
        feedPreloadDelayTask = Task(priority: .utility) { @MainActor [weak self] in
            try? await Task.sleep(for: .milliseconds(deferMs))
            guard !Task.isCancelled,
                  let self,
                  self.isPaired,
                  revision == self.workspaceRevision,
                  self.activeChatKey == nil,
                  self.activeAgentTopicsKey == nil else { return }
            self.feedPreloadDelayTask = nil
            self.scheduleFeedDiskHydration()
            if let sPath = self.spacePath {
                self.scheduleFeedPreload(spacePath: sPath)
            }
        }
    }

    /// Quietly prefetches the tail pages and pre-parses Markdown for visible chats & active sub-topics
    /// directly on the Messages page so opening any chat or sub-topic lands directly at the target
    /// scroll position with zero waiting and zero repositioning.
    func scheduleFeedPreload(spacePath: String) {
        guard isPaired, activeChatKey == nil, activeAgentTopicsKey == nil, !cachedFeedRows.isEmpty else { return }
        if feedPreloadTask != nil { return }

        var urgentTargets: [FeedPreloadTarget] = []
        var normalTargets: [FeedPreloadTarget] = []
        var seenTopics: Set<String> = []
        var seenChats: Set<String> = []
        var topicCount = 0
        var chatCount = 0
        let maxTopics = 16
        let maxChats = 10

        // Pass 1: unread / approval / running sub-topics and chats first.
        for row in cachedFeedRows {
            for cue in row.activeTopics where topicCount < maxTopics {
                let isUrgent = cue.status == "approval" || cue.status == "unknown" || cue.isUnread || cue.status == "running" || cue.status == "queued"
                guard isUrgent else { continue }
                let cKey = chatKey(deviceId: row.device.id, chatId: cue.chatId, isPrivate: cue.isPrivate)
                let tKey = topicPageKey(chatKey: cKey, topicId: cue.id)
                let sig = topicPrefetchSignature(
                    id: cue.id,
                    status: cue.status,
                    unreadSequence: cue.unreadSequence,
                    replyCount: cue.replyCount,
                    pendingCount: cue.pendingCount
                )
                guard seenTopics.insert(tKey).inserted else { continue }
                topicCount += 1
                guard prefetchedTopicSignatureByKey[tKey] != sig else { continue }
                urgentTargets.append(.topic(
                    deviceId: row.device.id,
                    chatId: cue.chatId,
                    isPrivate: cue.isPrivate,
                    topicId: cue.id,
                    cKey: cKey,
                    tKey: tKey,
                    sig: sig
                ))
            }
            if chatCount < maxChats,
               let chat = row.latestChat,
               (row.pendingApprovalCount > 0 || row.unreadSessionCount > 0 || row.isRunning) {
                let cKey = chatKey(deviceId: row.device.id, chatId: chat.id, isPrivate: chat.isPrivate)
                let sig = chatPrefetchSignature(row: row, chat: chat)
                if seenChats.insert(cKey).inserted {
                    chatCount += 1
                    if prefetchedChatSignatureByKey[cKey] != sig {
                        urgentTargets.append(.chat(deviceId: row.device.id, cKey: cKey, sig: sig))
                    }
                }
            }
        }

        // Pass 2: remaining visible active topics & chats in Feed visual order.
        for row in cachedFeedRows {
            if chatCount < maxChats, let chat = row.latestChat {
                let cKey = chatKey(deviceId: row.device.id, chatId: chat.id, isPrivate: chat.isPrivate)
                let sig = chatPrefetchSignature(row: row, chat: chat)
                if seenChats.insert(cKey).inserted {
                    chatCount += 1
                    if prefetchedChatSignatureByKey[cKey] != sig {
                        normalTargets.append(.chat(deviceId: row.device.id, cKey: cKey, sig: sig))
                    }
                }
            }
            for cue in row.activeTopics where topicCount < maxTopics {
                let cKey = chatKey(deviceId: row.device.id, chatId: cue.chatId, isPrivate: cue.isPrivate)
                let tKey = topicPageKey(chatKey: cKey, topicId: cue.id)
                let sig = topicPrefetchSignature(
                    id: cue.id,
                    status: cue.status,
                    unreadSequence: cue.unreadSequence,
                    replyCount: cue.replyCount,
                    pendingCount: cue.pendingCount
                )
                guard seenTopics.insert(tKey).inserted else { continue }
                topicCount += 1
                guard prefetchedTopicSignatureByKey[tKey] != sig else { continue }
                normalTargets.append(.topic(
                    deviceId: row.device.id,
                    chatId: cue.chatId,
                    isPrivate: cue.isPrivate,
                    topicId: cue.id,
                    cKey: cKey,
                    tKey: tKey,
                    sig: sig
                ))
            }
            if topicCount >= maxTopics && chatCount >= maxChats { break }
        }

        let policies = Dictionary(
            hostDevices.map { ($0.id, HistoryPrefetch($0, rttMs: deviceRttMs(for: $0))) },
            uniquingKeysWith: { first, _ in first }
        )
        var limitedBudget = 2
        let targets = (urgentTargets + normalTargets).filter { target in
            switch policies[target.deviceId] ?? .paused {
            case .paused: return false
            case .normal: return true
            case .limited:
                guard limitedBudget > 0 else { return false }
                limitedBudget -= 1
                return true
            }
        }
        guard !targets.isEmpty else { return }
        let maxConcurrency = targets.contains { policies[$0.deviceId] == .normal } ? 3 : 1

        let revision = workspaceRevision
        feedPreloadTask = Task(priority: .utility) { [weak self] in
            defer {
                if let self, self.workspaceRevision == revision {
                    self.feedPreloadTask = nil
                }
            }
            guard let self else { return }
            await withTaskGroup(of: Void.self) { group in
                var nextIndex = 0
                func enqueueNext() {
                    guard nextIndex < targets.count else { return }
                    let target = targets[nextIndex]
                    nextIndex += 1
                    group.addTask { @MainActor [weak self] in
                        await self?.runFeedPreloadTarget(target, spacePath: spacePath, revision: revision)
                    }
                }
                for _ in 0..<min(maxConcurrency, targets.count) {
                    enqueueNext()
                }
                while await group.next() != nil {
                    guard !Task.isCancelled,
                          self.isPaired,
                          revision == self.workspaceRevision,
                          self.activeChatKey == nil else {
                        group.cancelAll()
                        break
                    }
                    enqueueNext()
                }
            }
        }
    }

    private func runFeedPreloadTarget(_ target: FeedPreloadTarget, spacePath: String, revision: Int) async {
        guard !Task.isCancelled,
              isPaired,
              revision == workspaceRevision,
              activeChatKey == nil else { return }

        switch target {
        case let .topic(deviceId, chatId, isPrivate, topicId, cKey, tKey, sig):
            if prefetchedTopicSignatureByKey[tKey] == sig { return }
            if inFlightTopicRefreshTasks[tKey] != nil { return }
            let task = registerInFlightTopicTask(
                forKey: tKey,
                isBackground: true,
                priority: .utility
            ) { [weak self] in
                guard let self else { return false }
                await self.hydrateTopicTailFromDisk(
                    chatKey: cKey,
                    topicKey: tKey,
                    topicId: topicId,
                    revision: revision,
                    isBackground: true
                )
                guard !Task.isCancelled, revision == self.workspaceRevision else { return false }
                return await self.performTopicRefresh(
                    deviceId: deviceId,
                    chatId: chatId,
                    isPrivate: isPrivate,
                    topicId: topicId,
                    spacePath: spacePath,
                    showLoading: false,
                    isBackground: true
                )
            }
            let ok = await task.value
            if ok && revision == workspaceRevision && !hasUnverifiableRuns(inChatKey: cKey, topicId: topicId) {
                prefetchedTopicSignatureByKey[tKey] = sig
            }

        case let .chat(_, cKey, sig):
            if prefetchedChatSignatureByKey[cKey] == sig { return }
            if inFlightChatRefreshTasks[cKey] != nil { return }
            let task = registerInFlightChatTask(
                forKey: cKey,
                isBackground: true,
                priority: .utility
            ) { [weak self] in
                guard let self else { return false }
                await self.hydrateChatTailFromDisk(
                    chatKey: cKey,
                    revision: revision,
                    isBackground: true
                )
                guard !Task.isCancelled, revision == self.workspaceRevision else { return false }
                return await self.performChatRefresh(
                    cKey,
                    spacePath: spacePath,
                    showLoading: false,
                    isBackground: true
                )
            }
            let ok = await task.value
            if ok && revision == workspaceRevision && !hasUnverifiableRuns(inChatKey: cKey) {
                prefetchedChatSignatureByKey[cKey] = sig
            }
        }
    }

    func loadOlderTopicRuns(deviceId: String, chatId: String, isPrivate: Bool, topicId: String) async {
        guard let sPath = spacePath else { return }
        let revision = workspaceRevision
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let tKey = topicPageKey(chatKey: key, topicId: topicId)
        guard !loadingOlderKeys.contains(tKey) else { return }

        let snapshot = timelineSnapshot(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        guard let topic = snapshot.topics.first(where: { $0.id == topicId }),
              let oldestSeq = topicNextBeforeByKey[tKey] ?? topic.oldestRunSequence,
              oldestSeq > 1 else {
            hasMoreTopicByKey[tKey] = false
            topicNextBeforeByKey.removeValue(forKey: tKey)
            return
        }

        loadingOlderKeys.insert(tKey)
        defer { loadingOlderKeys.remove(tKey) }

        do {
            let page = try await ownerHistory(device: deviceId, space: sPath, chat: chatId, topic: topicId, before: oldestSeq)
            guard revision == workspaceRevision else { return }
            let incoming = page.records
            await prewarmMarkdownNow(from: incoming, focusSessionId: topicId, timeout: .milliseconds(250))
            guard revision == workspaceRevision else { return }
            let olderTopicRuns = incoming.filter {
                $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true && ($0.sequence ?? Int64.max) < oldestSeq
            }
            let diff = mergeRecordsDiff(
                existing: chatRecordsByKey[key] ?? [],
                incoming: incoming,
                fromCache: page.fromCache,
                isOlderPage: true
            )
            var changed = false
            if !diff.changed.isEmpty {
                chatRecordsByKey[key] = diff.merged
                changed = true
                db.upsertRecords(scope: "chat:\(key)", records: diff.changed)
            }
            if !page.comparisons.isEmpty {
                let mergedComps = mergeComparisons(existing: comparisonsByChatKey[key] ?? [], incoming: page.comparisons)
                if comparisonsByChatKey[key] != mergedComps {
                    comparisonsByChatKey[key] = mergedComps
                    changed = true
                }
            }
            if changed {
                invalidateChatCache(forKey: key)
                drawerDataCache.removeAll(keepingCapacity: true)
            }
            let minReturned = olderTopicRuns.compactMap(\.sequence).min() ?? 0
            if let explicitNext = page.nextBefore, explicitNext > 0, explicitNext < oldestSeq {
                topicNextBeforeByKey[tKey] = explicitNext
                hasMoreTopicByKey[tKey] = true
            } else if page.nextBefore == nil && olderTopicRuns.count >= pageSize && minReturned > 1 && minReturned < oldestSeq {
                topicNextBeforeByKey[tKey] = minReturned
                hasMoreTopicByKey[tKey] = true
            } else {
                topicNextBeforeByKey.removeValue(forKey: tKey)
                hasMoreTopicByKey[tKey] = false
            }
        } catch {
            chatLoadErrorByKey[tKey] = error.localizedDescription
        }
    }

    private nonisolated static func sortRecordsStatic(_ records: [ArchiveRecord]) -> [ArchiveRecord] {
        records.sorted { lhs, rhs in
            if lhs.kind != rhs.kind { return lhs.kind < rhs.kind }
            return lhs.id < rhs.id
        }
    }

    private func sortRecords(_ records: [ArchiveRecord]) -> [ArchiveRecord] {
        Self.sortRecordsStatic(records)
    }

    private func mergeRecords(existing: [ArchiveRecord], incoming: [ArchiveRecord]) -> [ArchiveRecord] {
        mergeRecordsDiff(existing: existing, incoming: incoming).merged
    }

    private nonisolated static func isTerminalRunStatusStatic(_ status: String?) -> Bool {
        switch status {
        case "completed", "failed", "interrupted", "cancelled":
            return true
        default:
            return false
        }
    }

    private func isTerminalRunStatus(_ status: String?) -> Bool {
        Self.isTerminalRunStatusStatic(status)
    }

    private func shouldPreserveExistingRecord(
        existing: ArchiveRecord,
        incoming: ArchiveRecord,
        fromCache: Bool,
        isOlderPage: Bool
    ) -> Bool {
        guard fromCache || isOlderPage else { return false }
        switch existing.kind {
        case "run":
            if existing.superseded == true && incoming.superseded != true {
                return true
            }
            let existingTerminal = isTerminalRunStatus(existing.status)
            let incomingTerminal = isTerminalRunStatus(incoming.status)
            if existingTerminal && (!incomingTerminal || incoming.status == "unverifiable") {
                return true
            }
            if fromCache && incoming.status == "unverifiable" && existing.status != "unverifiable" {
                return true
            }
            let existingItems = existing.items?.count ?? 0
            let incomingItems = incoming.items?.count ?? 0
            let existingUpd = LeverDate.timestamp(existing.updatedAt ?? existing.finishedAt)
            let incomingUpd = LeverDate.timestamp(incoming.updatedAt ?? incoming.finishedAt)
            if existingItems > incomingItems && incomingUpd <= existingUpd {
                return true
            }
            if existingUpd > incomingUpd + 0.5 {
                return true
            }
            if (existing.status == "running" || existing.status == "starting"),
               (incoming.status == "running" || incoming.status == "starting"),
               incomingItems <= existingItems,
               let eItems = existing.items, let iItems = incoming.items {
                for eItem in eItems where (eItem.status == "running" || eItem.status == "starting") && (eItem.kind == "text" || eItem.kind == "reasoning") {
                    if let eText = eItem.text,
                       let iItem = iItems.first(where: { $0.id == eItem.id && $0.kind == eItem.kind }),
                       eText.count > (iItem.text?.count ?? 0),
                       eText.hasPrefix(iItem.text ?? "") {
                        return true
                    }
                }
            }
            return false
        case "session":
            if (existing.unreadSequence ?? 0) > (incoming.unreadSequence ?? 0) {
                return true
            }
            if (existing.readSequence ?? 0) > (incoming.readSequence ?? 0)
                && (existing.unreadSequence ?? 0) >= (incoming.unreadSequence ?? 0) {
                return true
            }
            let existingMsg = LeverDate.timestamp(existing.messageAt)
            let incomingMsg = LeverDate.timestamp(incoming.messageAt)
            if existingMsg > incomingMsg + 0.5 {
                return true
            }
            if isOlderPage {
                let existingUpd = LeverDate.timestamp(existing.updatedAt)
                let incomingUpd = LeverDate.timestamp(incoming.updatedAt)
                if existingUpd >= incomingUpd {
                    return true
                }
            }
            return false
        case "request":
            if existing.status != "pending" && incoming.status == "pending" {
                return true
            }
            return false
        case "chat":
            if isOlderPage {
                let existingUpd = LeverDate.timestamp(existing.updatedAt)
                let incomingUpd = LeverDate.timestamp(incoming.updatedAt)
                if existingUpd >= incomingUpd {
                    return true
                }
            }
            return false
        default:
            return false
        }
    }

    private func mergeRecordsDiff(
        existing: [ArchiveRecord],
        incoming: [ArchiveRecord],
        fromCache: Bool = false,
        isOlderPage: Bool = false,
        insertMissingOnly: Bool = false
    ) -> (merged: [ArchiveRecord], changed: [ArchiveRecord]) {
        guard !incoming.isEmpty else { return (existing, []) }
        // Fast path for small incremental realtime updates (avoids allocating full dictionary + string keys + O(R log R) sort).
        if incoming.count <= 4 {
            var merged = existing
            var changed: [ArchiveRecord] = []
            var needsSort = false
            for r in incoming {
                var candidate = r
                if let idx = merged.firstIndex(where: { $0.kind == r.kind && $0.id == r.id }) {
                    if insertMissingOnly { continue }
                    let prev = merged[idx]
                    if prev == r { continue }
                    if shouldPreserveExistingRecord(existing: prev, incoming: r, fromCache: fromCache, isOlderPage: isOlderPage) {
                        if prev.kind == "session",
                           (prev.opening == nil && r.opening != nil) || (prev.handoffFrom == nil && r.handoffFrom != nil) {
                            var patched = prev
                            if patched.opening == nil { patched.opening = r.opening }
                            if patched.handoffFrom == nil { patched.handoffFrom = r.handoffFrom }
                            merged[idx] = patched
                            changed.append(patched)
                        }
                        continue
                    }
                    if prev.kind == "run" && candidate.kind == "run" {
                        candidate = candidate.preservingLongerStreamingText(from: prev)
                        if prev == candidate { continue }
                    }
                    if prev.kind == "session" {
                        if candidate.opening == nil, let opening = prev.opening {
                            candidate.opening = opening
                        }
                        if candidate.handoffFrom == nil, let hf = prev.handoffFrom {
                            candidate.handoffFrom = hf
                        }
                        if prev == candidate { continue }
                    }
                    merged[idx] = candidate
                    changed.append(candidate)
                } else {
                    merged.append(candidate)
                    changed.append(candidate)
                    needsSort = true
                }
            }
            if changed.isEmpty {
                return (existing, [])
            }
            return (needsSort ? sortRecords(merged) : merged, changed)
        }

        var map: [String: ArchiveRecord] = Dictionary(minimumCapacity: existing.count + incoming.count)
        for r in existing {
            map["\(r.kind):\(r.id)"] = r
        }
        var changed: [ArchiveRecord] = []
        for r in incoming {
            let k = "\(r.kind):\(r.id)"
            var candidate = r
            if let prev = map[k] {
                if insertMissingOnly { continue }
                if prev == r { continue }
                if shouldPreserveExistingRecord(existing: prev, incoming: r, fromCache: fromCache, isOlderPage: isOlderPage) {
                    // Detail responses from /sessions/{id}/runs omit activity timestamps/unreadSequence
                    // while carrying immutable metadata like opening brief or handoffFrom; carry it onto the fresher record.
                    if prev.kind == "session",
                       (prev.opening == nil && r.opening != nil) || (prev.handoffFrom == nil && r.handoffFrom != nil) {
                        var patched = prev
                        if patched.opening == nil { patched.opening = r.opening }
                        if patched.handoffFrom == nil { patched.handoffFrom = r.handoffFrom }
                        map[k] = patched
                        changed.append(patched)
                    }
                    continue
                }
                if prev.kind == "run" && candidate.kind == "run" {
                    candidate = candidate.preservingLongerStreamingText(from: prev)
                    if prev == candidate { continue }
                }
                if prev.kind == "session" {
                    if candidate.opening == nil, let opening = prev.opening {
                        candidate.opening = opening
                    }
                    if candidate.handoffFrom == nil, let hf = prev.handoffFrom {
                        candidate.handoffFrom = hf
                    }
                    if prev == candidate { continue }
                }
            }
            map[k] = candidate
            changed.append(candidate)
        }
        if changed.isEmpty {
            return (existing, [])
        }
        return (sortRecords(Array(map.values)), changed)
    }

    /// Prunes superseded/cancelled ghost runs and resolved/expired pending requests
    /// against an authoritative live tail page (`!page.fromCache`).
    private func pruneStaleRecordsInWindow(
        existing: [ArchiveRecord],
        page: HistoryPage,
        chatId: String,
        mainSessionId: String?,
        topicId: String?
    ) -> (records: [ArchiveRecord], deletedKeys: [(kind: String, id: String)]) {
        var liveRunIDs = page.windowRunIds ?? Set<String>()
        let hasAuthoritativeRunWindow = page.windowRunIds != nil
        if hasAuthoritativeRunWindow {
            for r in page.records where r.kind == "run" {
                liveRunIDs.insert(r.id)
            }
            for r in page.queuedRuns {
                liveRunIDs.insert(r.id)
            }
        }
        let livePendingRequestIDs = Set(page.records.filter { $0.kind == "request" && $0.status == "pending" }.map(\.id))
        let liveRequestIDs = Set(page.records.filter { $0.kind == "request" }.map(\.id))

        let windowFloor: Int64? = {
            if let topicId, !topicId.isEmpty {
                if page.nextBefore == nil || page.nextBefore == 0 { return 0 }
                return page.windowMinSequence
            }
            if page.hasMore == false { return 0 }
            return page.windowMinSequence
        }()

        var deleted: [(kind: String, id: String)] = []
        var kept: [ArchiveRecord] = []
        kept.reserveCapacity(existing.count)

        for r in existing {
            if hasAuthoritativeRunWindow && r.kind == "run" && !liveRunIDs.contains(r.id) {
                let inScope: Bool
                if let topicId, !topicId.isEmpty {
                    inScope = r.sessionId == topicId
                } else if let mainSessionId, !mainSessionId.isEmpty {
                    // Main chat page only lists main-session runs + topic roots, never non-root topic replies.
                    inScope = r.sessionId == mainSessionId
                } else {
                    inScope = false
                }
                if inScope {
                    let isStaleQueued = r.status == "queued"
                    let seq = r.sequence ?? 0
                    let inWindow = windowFloor.map { floor in
                        floor == 0 || (seq > 0 && seq >= floor)
                    } ?? false
                    if isStaleQueued || inWindow {
                        deleted.append((kind: r.kind, id: r.id))
                        continue
                    }
                }
            } else if r.kind == "request" && r.status == "pending" && !livePendingRequestIDs.contains(r.id) && !liveRequestIDs.contains(r.id) {
                let inScope: Bool
                if let topicId, !topicId.isEmpty {
                    inScope = r.sessionId == topicId
                } else {
                    inScope = r.chatId == chatId
                }
                if inScope {
                    deleted.append((kind: r.kind, id: r.id))
                    continue
                }
            }
            kept.append(r)
        }
        if deleted.isEmpty {
            return (existing, [])
        }
        return (kept, deleted)
    }

    func restoreCachedWorkspace() async {
        let snap = await db.loadWorkspaceBootstrapSnapshot()
        localReadCursors = snap.localReadCursors
        localClearedCursors = snap.localClearedCursors
        localClearedRestoreBase = snap.localClearedRestoreBase
        localManualUnreadClears = snap.localManualUnreadClears
        failedSendCommandIds = snap.failedSendCommandIds
        localTopicPinOverrides = snap.localTopicPinOverrides
        starredModelsByDevice = snap.starredModelsByDevice
        providersByDevice = snap.providersByDevice
        delegationSettingsByDevice = snap.delegationSettingsByDevice
        permissionSettingsByDevice = snap.permissionSettingsByDevice
        usageOverviewByDevice = snap.usageOverviewByDevice
        rememberedSelectionsByAgent = snap.rememberedSelectionsByAgent
        rememberedSelectionsBySession = snap.rememberedSelectionsBySession
        lastExitedChatByAgent = snap.lastExitedChatByAgent
        composerDrafts = snap.composerDrafts
        account = snap.account
        devices = snap.devices
        syncCursorByDevice = snap.syncCursorByDevice
        if cloudStatus == nil {
            cloudStatus = snap.cloudStatus
        }
        indexByDevice = snap.indexByDevice
        invalidateAllProjections()
        Task { @MainActor [weak self] in
            await self?.refreshCloudSummary(cachedFirst: true, includeSecurity: false)
        }
    }

    // MARK: - APNs Prefetch Ingestion & Background Wakeup

    struct StagedPushTarget: Sendable {
        let spaceId: String?
        let deviceId: String
        let chatId: String
        let topicId: String?
    }

    private struct DecodedStagedHistory: Sendable {
        let meta: StagedPushMeta
        let records: [ArchiveRecord]
        let hasMore: Bool?
        let nextBefore: Int64?
        let minEntrySequence: Int64?
    }

    func decodeVerifiedPushNotice(payload: String) async -> DecryptedPushNotice? {
        if let verified = LeverPushAuth.openVerifiedNotice(payload: payload) {
            return verified.notice
        }
        // Fallback for unsigned simulator builds where `LeverCore` uses the file-backed keystore.
        guard let raw = try? await bridge.openPush(payload: payload) else {
            return nil
        }
        return DecryptedPushNotice(
            hubId: raw.hubId,
            spaceId: raw.spaceId,
            deviceId: raw.deviceId,
            chatId: raw.chatId,
            sessionId: raw.sessionId,
            runId: raw.runId,
            requestId: raw.requestId,
            requestKind: raw.requestKind,
            allowOptionId: raw.allowOptionId,
            denyOptionId: raw.denyOptionId,
            kind: raw.kind,
            subKind: raw.subKind,
            noticeId: raw.noticeId,
            deviceName: raw.deviceName,
            agentId: raw.agentId,
            agentName: raw.agentName,
            sessionTitle: raw.sessionTitle,
            summary: raw.summary
        )
    }

    /// Consumes snapshots staged by `LeverNotificationServiceExtension` inside the shared App Group,
    /// merges them conservatively (`fromCache: true`) into memory and SQLite, and pre-warms Markdown.
    @discardableResult
    func ingestStagedPushPrefetches(
        target: StagedPushTarget? = nil,
        awaitPersistence: Bool = false
    ) async -> Bool {
        guard isPaired else { return false }
        let revision = workspaceRevision
        let priority: TaskPriority = target != nil ? .userInitiated : .utility
        let entries: [StagedPushEntry] = await Task.detached(priority: priority) {
            if let target {
                return LeverPushPrefetchStore.consumeTarget(
                    spaceId: target.spaceId,
                    deviceId: target.deviceId,
                    chatId: target.chatId,
                    topicId: target.topicId
                )
            }
            return LeverPushPrefetchStore.consumeAll()
        }.value
        guard !entries.isEmpty, isPaired, revision == workspaceRevision else { return false }

        let expectedHub = coreStatus.hubId
        let expectedSpace = coreStatus.spaceId
        let directPeerSet = Set(coreStatus.directPeerIds ?? [])
        let filtered = entries.filter { entry in
            let isDirectEntry = entry.meta.hubId == entry.meta.deviceId && entry.meta.spaceId == entry.meta.deviceId
            let matchesDirect = isDirectEntry && (
                directPeerSet.contains(entry.meta.deviceId) ||
                (expectedHub == entry.meta.hubId && expectedSpace == entry.meta.spaceId)
            )
            let matchesHub = (expectedHub == nil || expectedHub?.isEmpty == true || entry.meta.hubId == expectedHub) &&
                (expectedSpace == nil || expectedSpace?.isEmpty == true || entry.meta.spaceId == expectedSpace)
            if !matchesDirect && !matchesHub {
                return false
            }
            if devices.contains(where: { $0.id == entry.meta.deviceId && $0.revoked }) {
                return false
            }
            return true
        }
        guard !filtered.isEmpty else { return false }

        let decoded: [DecodedStagedHistory] = await Task.detached(priority: priority) {
            let decoder = JSONDecoder()
            return filtered.compactMap { entry in
                guard let page = try? decoder.decode(PeerHistory.self, from: entry.body) else {
                    return nil
                }
                let minEntry = page.entries?.compactMap(\.sequence).filter { $0 > 0 }.min()
                return DecodedStagedHistory(
                    meta: entry.meta,
                    records: page.records,
                    hasMore: page.hasMore,
                    nextBefore: page.nextBefore,
                    minEntrySequence: minEntry
                )
            }
        }.value
        guard !decoded.isEmpty, isPaired, revision == workspaceRevision else { return false }

        var appliedAny = false
        for item in decoded {
            guard isPaired, revision == workspaceRevision else { break }
            let applied = await applyPrefetchedRecords(
                item.records,
                deviceId: item.meta.deviceId,
                chatId: item.meta.chatId,
                topicId: item.meta.topicId,
                hasMore: item.hasMore,
                nextBefore: item.nextBefore,
                minEntrySequence: item.minEntrySequence,
                isTarget: target != nil,
                awaitPersistence: awaitPersistence,
                revision: revision
            )
            if applied {
                appliedAny = true
            }
        }
        return appliedAny
    }

    /// Background silent-push handler (`content-available: 1`) used when NSE did not already stage
    /// a fresh snapshot (e.g. direct-LAN mode or NSE timeout).
    func prefetchPushTargetInBackground(leverPayload: String, timeoutSeconds: Double = 10) async -> Bool {
        guard isPaired else { return false }
        let revision = workspaceRevision
        guard let notice = await decodeVerifiedPushNotice(payload: leverPayload),
              notice.kind != "test",
              let chatId = notice.chatId, !chatId.isEmpty,
              !notice.deviceId.isEmpty else {
            return false
        }
        let topicId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil
        recordPushCompletionHint(from: notice)

        let alreadyFresh = LeverPushPrefetchStore.hasFreshTarget(
            spaceId: notice.spaceId,
            deviceId: notice.deviceId,
            chatId: chatId,
            topicId: topicId,
            expectedKind: notice.kind,
            expectedRunId: notice.runId,
            expectedRequestId: notice.requestId,
            maxAge: 30
        )
        if alreadyFresh {
            return await ingestStagedPushPrefetches(
                target: StagedPushTarget(
                    spaceId: notice.spaceId.isEmpty ? nil : notice.spaceId,
                    deviceId: notice.deviceId,
                    chatId: chatId,
                    topicId: topicId
                ),
                awaitPersistence: true
            )
        }

        // Still drain any older staged file so newer data wins monotonically.
        _ = await ingestStagedPushPrefetches(
            target: StagedPushTarget(
                spaceId: notice.spaceId.isEmpty ? nil : notice.spaceId,
                deviceId: notice.deviceId,
                chatId: chatId,
                topicId: topicId
            ),
            awaitPersistence: false
        )

        guard isPaired, revision == workspaceRevision else { return false }
        await bridge.prepareReconnect(forceRestart: false)
        guard isPaired, revision == workspaceRevision else { return false }

        let fetchTask = Task<HistoryPage?, Never> { @MainActor [weak self] in
            guard let self else { return nil }
            return try? await self.ownerHistory(
                device: notice.deviceId,
                space: "/api",
                chat: chatId,
                topic: topicId
            )
        }
        let timeoutTask = Task<Void, Never> {
            try? await Task.sleep(for: .seconds(timeoutSeconds))
            fetchTask.cancel()
        }
        let page = await fetchTask.value
        timeoutTask.cancel()
        guard let page, !page.records.isEmpty, isPaired, revision == workspaceRevision else {
            return false
        }
        return await applyPrefetchedRecords(
            page.records,
            deviceId: notice.deviceId,
            chatId: chatId,
            topicId: topicId,
            hasMore: page.hasMore,
            nextBefore: page.nextBefore,
            minEntrySequence: page.minEntrySequence,
            isTarget: false,
            awaitPersistence: true,
            revision: revision
        )
    }

    private func applyPrefetchedRecords(
        _ incoming: [ArchiveRecord],
        deviceId: String,
        chatId: String,
        topicId: String?,
        hasMore: Bool?,
        nextBefore: Int64?,
        minEntrySequence: Int64?,
        isTarget: Bool,
        awaitPersistence: Bool,
        revision: Int
    ) async -> Bool {
        guard !incoming.isEmpty else { return false }
        let isPrivate: Bool = {
            if let chatRec = indexByDevice[deviceId]?.first(where: { $0.kind == "chat" && $0.id == chatId }) {
                return chatRec.privateFlag == true
            }
            let privKey = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: true)
            return chatRecordsByKey[privKey] != nil
        }()
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let scope = "chat:\(key)"
        let tKey = topicId.map { topicPageKey(chatKey: key, topicId: $0) }

        let needsDiskBase: Bool = {
            if let tKey {
                return !hydratedTopicKeys.contains(tKey) && !loadedTailKeys.contains(tKey)
            }
            return !hydratedMainChatKeys.contains(key) && !loadedTailKeys.contains(key)
        }()
        var baseRecords = chatRecordsByKey[key] ?? []
        if needsDiskBase {
            let diskRecords = await db.loadChatTailRecordsAsync(scope: scope, topicId: topicId, runLimit: pageSize * 2)
            guard isPaired, revision == workspaceRevision else { return false }
            let latestMem = chatRecordsByKey[key] ?? []
            baseRecords = mergeRecordsDiff(existing: latestMem, incoming: diskRecords, insertMissingOnly: true).merged
        }

        let focusSessionId: String? = topicId
            ?? incoming.first(where: { $0.kind == "session" && $0.type == "main" })?.id
            ?? baseRecords.first(where: { $0.kind == "session" && $0.type == "main" })?.id
        await prewarmMarkdownNow(
            from: incoming,
            focusSessionId: focusSessionId,
            maxPriorityRuns: 12,
            maxConcurrent: isTarget ? 4 : 2,
            priority: isTarget ? .userInitiated : .utility,
            timeout: isTarget ? .milliseconds(120) : .milliseconds(250)
        )
        guard isPaired, revision == workspaceRevision else { return false }

        // Re-read in-memory records in case a live fetch updated while Markdown was pre-warming.
        if let latestMem = chatRecordsByKey[key], latestMem.count >= baseRecords.count {
            baseRecords = mergeRecordsDiff(existing: latestMem, incoming: baseRecords, insertMissingOnly: true).merged
        }

        // Always merge staged/background snapshots with `fromCache: true` so an older snapshot
        // can never overwrite a newer live run, request resolution, or read cursor.
        let diff = mergeRecordsDiff(existing: baseRecords, incoming: incoming, fromCache: true)
        if !diff.changed.isEmpty {
            if awaitPersistence {
                await db.upsertRecordsAwait(scope: scope, records: diff.changed)
            } else {
                db.upsertRecords(scope: scope, records: diff.changed)
            }
        }
        let memoryUpdated = !diff.changed.isEmpty || (chatRecordsByKey[key]?.count ?? 0) < diff.merged.count
        if memoryUpdated {
            chatRecordsByKey[key] = diff.merged
            invalidateChatCache(forKey: key)
            if key == activeChatKey {
                invalidateDrawerCache(forDevice: deviceId)
            }
        }

        if let topicId, let tKey {
            let topicRuns = incoming.filter { $0.kind == "run" && $0.sessionId == topicId && $0.superseded != true }
            if !topicRuns.isEmpty {
                hydratedTopicKeys.insert(tKey)
                if hasMoreTopicByKey[tKey] == nil {
                    let minSeq = topicRuns.compactMap(\.sequence).min() ?? 0
                    let prefetchFloor = min(pageSize, LeverPushPrefetcher.defaultLimit)
                    if let explicitNext = nextBefore, explicitNext > 0 {
                        topicNextBeforeByKey[tKey] = explicitNext
                        hasMoreTopicByKey[tKey] = true
                    } else if topicRuns.count >= prefetchFloor && minSeq > 1 {
                        topicNextBeforeByKey[tKey] = minSeq
                        hasMoreTopicByKey[tKey] = true
                    } else {
                        hasMoreTopicByKey[tKey] = false
                    }
                }
            }
        } else {
            let mainSess = diff.merged.first(where: { $0.kind == "session" && $0.type == "main" })
            let mainSessId = mainSess?.id
            let hasMainRuns: Bool = {
                if let mainSessId {
                    return diff.merged.contains { $0.kind == "run" && $0.sessionId == mainSessId && $0.superseded != true }
                }
                return diff.merged.contains { $0.kind == "run" && $0.superseded != true }
            }()
            if hasMainRuns || (mainSess != nil && (mainSess?.replyCount ?? 0) == 0) {
                hydratedMainChatKeys.insert(key)
                if hasMoreMainByKey[key] == nil {
                    if let explicitMore = hasMore {
                        if explicitMore,
                           let cursor = minEntrySequence
                            ?? incoming.filter({ $0.kind == "run" && $0.superseded != true }).compactMap(\.sequence).min(),
                           cursor > 1 {
                            hasMoreMainByKey[key] = true
                            chatNextBeforeByKey[key] = cursor
                        } else {
                            hasMoreMainByKey[key] = false
                        }
                    }
                }
            }
        }

        let metaUpdated = await mergePrefetchedIndexMetadata(
            from: incoming,
            deviceId: deviceId,
            awaitPersistence: awaitPersistence
        )
        let settledUpdated = await reconcileSettledRuns(
            deviceId: deviceId,
            from: incoming,
            chatKey: key,
            awaitPersistence: awaitPersistence,
            rebuildAll: true
        )
        return !diff.changed.isEmpty || metaUpdated || settledUpdated
    }

    // MARK: - Push Completion Hints & Settled-Run Reconciliation

    /// Consumes lightweight terminal-run push receipts written by NSE into the shared App Group,
    /// registering in-memory transition hints for any runs that have not yet synced locally.
    @discardableResult
    func ingestStagedPushReceipts() async -> Bool {
        guard isPaired else { return false }
        let revision = workspaceRevision
        let receipts: [StagedPushReceipt] = await Task.detached(priority: .userInitiated) {
            LeverPushReceiptStore.consumeAll()
        }.value
        guard !receipts.isEmpty, isPaired, revision == workspaceRevision else { return false }

        let expectedHub = coreStatus.hubId
        let expectedSpace = coreStatus.spaceId
        let directPeerSet = Set(coreStatus.directPeerIds ?? [])
        var addedAny = false
        var touchedDevices = Set<String>()
        let now = Date()

        for receipt in receipts {
            let isDirectReceipt = receipt.hubId == receipt.deviceId && receipt.spaceId == receipt.deviceId
            let matchesDirect = isDirectReceipt && (
                directPeerSet.contains(receipt.deviceId) ||
                (expectedHub == receipt.hubId && expectedSpace == receipt.spaceId)
            )
            let matchesPrimary = (expectedHub == nil || expectedHub?.isEmpty == true || receipt.hubId == expectedHub) &&
                (expectedSpace == nil || expectedSpace?.isEmpty == true || receipt.spaceId == expectedSpace)
            if !matchesDirect && !matchesPrimary {
                continue
            }
            if devices.contains(where: { $0.id == receipt.deviceId && $0.revoked }) {
                continue
            }
            let receivedAt = Date(timeIntervalSince1970: TimeInterval(receipt.receivedAt))
            guard now.timeIntervalSince(receivedAt) <= Self.pushCompletionHintMaxLifetime else {
                continue
            }
            if let rid = receipt.runId, !rid.isEmpty,
               isRunAlreadySettledLocally(deviceId: receipt.deviceId, chatId: receipt.chatId, runId: rid) {
                continue
            }
            let hint = PushCompletionHint(
                deviceId: receipt.deviceId,
                chatId: receipt.chatId,
                sessionId: receipt.sessionId,
                runId: receipt.runId,
                kind: receipt.kind,
                subKind: receipt.subKind,
                receivedAt: receivedAt
            )
            if upsertPushCompletionHint(hint) {
                addedAny = true
                touchedDevices.insert(receipt.deviceId)
            }
        }

        if addedAny {
            schedulePushHintExpiryTimer()
            for devId in touchedDevices {
                invalidateDeviceProjections(deviceId: devId, invalidateTimelines: true)
            }
        }
        return addedAny
    }

    func recordPushCompletionHint(from notice: DecryptedPushNotice, receivedAt: Date = Date()) {
        guard isPaired,
              LeverPushReceiptStore.isTerminalRunNotice(notice),
              let chatId = notice.chatId,
              !devices.contains(where: { $0.id == notice.deviceId && $0.revoked }) else {
            return
        }
        let sessionId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil
        let runId = (notice.runId?.isEmpty == false) ? notice.runId : nil
        if let runId, isRunAlreadySettledLocally(deviceId: notice.deviceId, chatId: chatId, runId: runId) {
            return
        }
        let hint = PushCompletionHint(
            deviceId: notice.deviceId,
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            kind: notice.kind,
            subKind: (notice.subKind?.isEmpty == false) ? notice.subKind : nil,
            receivedAt: receivedAt
        )
        if upsertPushCompletionHint(hint) {
            schedulePushHintExpiryTimer()
            invalidateDeviceProjections(deviceId: notice.deviceId, invalidateTimelines: true)
        }
    }

    private func upsertPushCompletionHint(_ hint: PushCompletionHint) -> Bool {
        if let idx = pushCompletionHints.firstIndex(where: {
            $0.deviceId == hint.deviceId
                && $0.chatId == hint.chatId
                && $0.sessionId == hint.sessionId
                && $0.runId == hint.runId
        }) {
            if pushCompletionHints[idx] == hint {
                return false
            }
            pushCompletionHints[idx] = hint
            return true
        }
        pushCompletionHints.append(hint)
        if pushCompletionHints.count > 64 {
            pushCompletionHints.removeFirst(pushCompletionHints.count - 64)
        }
        return true
    }

    private func isRunAlreadySettledLocally(deviceId: String, chatId: String, runId: String) -> Bool {
        for isPrivate in [false, true] {
            let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            if let rec = chatRecordsByKey[key]?.first(where: { $0.kind == "run" && $0.id == runId }) {
                if isTerminalRunStatus(rec.status) || rec.superseded == true || rec.status == "paused" {
                    return true
                }
            }
        }
        return false
    }

    private func schedulePushHintExpiryTimer() {
        pushHintExpiryTask?.cancel()
        pushHintExpiryTask = nil
        guard !pushCompletionHints.isEmpty else { return }
        let now = Date()
        let earliestExpiry = pushCompletionHints
            .map { $0.receivedAt.addingTimeInterval(Self.pushCompletionHintMaxLifetime) }
            .min() ?? now
        let delay = max(1.0, earliestExpiry.timeIntervalSince(now) + 0.25)
        let revision = workspaceRevision
        pushHintExpiryTask = Task { @MainActor [weak self] in
            try? await Task.sleep(for: .seconds(delay))
            guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
            self.pruneExpiredPushCompletionHints()
        }
    }

    private func pruneExpiredPushCompletionHints() {
        let cutoff = Date().addingTimeInterval(-Self.pushCompletionHintMaxLifetime)
        var removedDevices = Set<String>()
        pushCompletionHints.removeAll { hint in
            if hint.receivedAt < cutoff {
                removedDevices.insert(hint.deviceId)
                return true
            }
            return false
        }
        if !removedDevices.isEmpty {
            for devId in removedDevices {
                invalidateDeviceProjections(deviceId: devId, invalidateTimelines: true)
            }
        }
        schedulePushHintExpiryTimer()
    }

    private func markPushCompletionHintsIndexSynced(deviceId: String) -> Bool {
        guard !pushCompletionHints.isEmpty else { return false }
        let activeRunIds = Set(
            (liveRunsByDevice[deviceId] ?? [])
                .filter { $0.superseded != true && isActiveRunStatus($0.status) }
                .map(\.id)
        )
        var changed = false
        for i in pushCompletionHints.indices {
            guard pushCompletionHints[i].deviceId == deviceId, !pushCompletionHints[i].indexSynced else {
                continue
            }
            if let rid = pushCompletionHints[i].runId, !rid.isEmpty, activeRunIds.contains(rid) {
                continue
            }
            pushCompletionHints[i].indexSynced = true
            changed = true
        }
        return changed
    }

    @discardableResult
    private func clearPushCompletionHints(deviceId: String, runIds: Set<String>) -> Bool {
        guard !runIds.isEmpty, !pushCompletionHints.isEmpty else { return false }
        let before = pushCompletionHints.count
        pushCompletionHints.removeAll { hint in
            hint.deviceId == deviceId && hint.runId.map(runIds.contains) == true
        }
        if pushCompletionHints.count != before {
            schedulePushHintExpiryTimer()
            return true
        }
        return false
    }

    func clearPushCompletionHints(deviceId: String, chatId: String, topicId: String?) {
        guard !pushCompletionHints.isEmpty else { return }
        let before = pushCompletionHints.count
        pushCompletionHints.removeAll { hint in
            guard hint.deviceId == deviceId && hint.chatId == chatId else { return false }
            if let topicId {
                return hint.sessionId == topicId
            }
            return hint.sessionId == nil
        }
        if pushCompletionHints.count != before {
            schedulePushHintExpiryTimer()
            invalidateDeviceProjections(deviceId: deviceId, invalidateTimelines: false)
        }
    }

    func hasPushCompletionHint(forChatKey key: String, topicId: String?) -> Bool {
        guard !pushCompletionHints.isEmpty, let parsed = parseChatKey(key) else { return false }
        return pushCompletionHints.contains { hint in
            guard hint.deviceId == parsed.deviceId && hint.chatId == parsed.chatId else { return false }
            if let topicId {
                return hint.sessionId == topicId
            }
            return hint.sessionId == nil
        }
    }

    func pushCompletionHint(deviceId: String, runId: String) -> PushCompletionHint? {
        guard !pushCompletionHints.isEmpty, !runId.isEmpty else { return nil }
        let cutoff = Date().addingTimeInterval(-Self.pushCompletionHintMaxLifetime)
        return pushCompletionHints.last {
            $0.deviceId == deviceId && $0.runId == runId && $0.receivedAt >= cutoff
        }
    }

    func pushCompletionHint(forSession session: ArchiveRecord, deviceId: String) -> PushCompletionHint? {
        guard !pushCompletionHints.isEmpty, let chatId = session.chatId, !chatId.isEmpty else { return nil }
        let cutoff = Date().addingTimeInterval(-Self.pushCompletionHintMaxLifetime)
        guard let hint = pushCompletionHints.last(where: { h in
            guard h.deviceId == deviceId && h.chatId == chatId && h.receivedAt >= cutoff else { return false }
            if session.type == "topic" {
                return h.sessionId == session.id
            }
            return h.sessionId == nil || h.sessionId == session.id
        }) else {
            return nil
        }
        // Never suppress a genuinely newer active run started after the push arrived.
        if let hintRunId = hint.runId, !hintRunId.isEmpty {
            let hintTs = hint.receivedAt.timeIntervalSince1970 - 2.0
            if let live = liveRunsByDevice[deviceId] {
                for run in live where run.superseded != true && run.sessionId == session.id && isActiveRunStatus(run.status) {
                    if run.id != hintRunId && LeverDate.timestamp(run.createdAt) > hintTs {
                        return nil
                    }
                }
            }
        }
        return hint
    }

    func unseenPushCompletionHint(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String?,
        visibleRunIds: Set<String>
    ) -> PushCompletionHint? {
        guard !pushCompletionHints.isEmpty else { return nil }
        let cutoff = Date().addingTimeInterval(-Self.pushCompletionHintMaxLifetime)
        return pushCompletionHints.last { hint in
            guard hint.deviceId == deviceId,
                  hint.chatId == chatId,
                  hint.receivedAt >= cutoff else {
                return false
            }
            if let topicId {
                guard hint.sessionId == topicId else { return false }
            } else {
                guard hint.sessionId == nil else { return false }
            }
            if let rid = hint.runId, !rid.isEmpty {
                return !visibleRunIds.contains(rid)
                    && !isRunAlreadySettledLocally(deviceId: deviceId, chatId: chatId, runId: rid)
            }
            let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            let syncKey = topicId.map { topicPageKey(chatKey: key, topicId: $0) } ?? key
            return !postResumeSyncedConversationKeys.contains(syncKey)
        }
    }

    func runSyncTransition(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String?,
        run: ArchiveRecord
    ) -> RunSyncTransition? {
        guard isActiveRunStatus(run.status) else { return nil }
        if let hint = pushCompletionHint(deviceId: deviceId, runId: run.id) {
            return hint.isFailure ? .failedSyncing : .completedSyncing
        }
        let cutoff = Date().addingTimeInterval(-Self.pushCompletionHintMaxLifetime)
        if let sessionHint = pushCompletionHints.last(where: { hint in
            guard hint.deviceId == deviceId,
                  hint.chatId == chatId,
                  hint.runId == nil,
                  hint.receivedAt >= cutoff else {
                return false
            }
            if let topicId {
                return hint.sessionId == topicId
            }
            return hint.sessionId == nil
        }) {
            return sessionHint.isFailure ? .failedSyncing : .completedSyncing
        }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let syncKey = topicId.map { topicPageKey(chatKey: key, topicId: $0) } ?? key
        if showForegroundSyncIndicator && !postResumeSyncedConversationKeys.contains(syncKey) {
            return .refreshingState
        }
        return nil
    }

    enum AuthoritativeQueuedScope {
        case none
        case chat(chatId: String)
        case topic(chatId: String, topicId: String)
    }

    private func isLiveRunOverlayEquivalent(_ lhs: ArchiveRecord, _ rhs: ArchiveRecord) -> Bool {
        lhs.id == rhs.id
            && lhs.sessionId == rhs.sessionId
            && lhs.chatId == rhs.chatId
            && lhs.status == rhs.status
            && (lhs.pendingCount ?? 0) == (rhs.pendingCount ?? 0)
            && (lhs.quiet ?? false) == (rhs.quiet ?? false)
            && (lhs.localDelegation ?? false) == (rhs.localDelegation ?? false)
            && (lhs.superseded ?? false) == (rhs.superseded ?? false)
            && (lhs.canPause ?? false) == (rhs.canPause ?? false)
            && (lhs.canFinishWaiting ?? false) == (rhs.canFinishWaiting ?? false)
            && lhs.backgroundTasks == rhs.backgroundTasks
            && lhs.backgroundOutcome == rhs.backgroundOutcome
            && lhs.modelQueuePosition == rhs.modelQueuePosition
            && lhs.waitingOn == rhs.waitingOn
    }

    private func liveOverlayRunRecord(from run: ArchiveRecord, isPrivate: Bool = false) -> ArchiveRecord {
        var copy = ArchiveRecord(
            kind: "run",
            id: run.id,
            privateFlag: (isPrivate || run.isPrivate) ? true : nil,
            agentId: run.agentId,
            chatId: run.chatId,
            sessionId: run.sessionId,
            status: run.status,
            createdAt: run.createdAt,
            updatedAt: run.updatedAt
        )
        copy.startedAt = run.startedAt
        copy.finishedAt = run.finishedAt
        copy.pendingCount = run.pendingCount
        copy.quiet = run.quiet
        copy.localDelegation = run.localDelegation
        copy.superseded = run.superseded
        copy.canPause = run.canPause
        copy.canFinishWaiting = run.canFinishWaiting
        copy.backgroundTasks = run.backgroundTasks
        copy.backgroundOutcome = run.backgroundOutcome
        copy.modelQueuePosition = run.modelQueuePosition
        copy.waitingOn = run.waitingOn
        copy.afterRunIds = run.afterRunIds
        copy.sequence = run.sequence
        copy.unreadSequence = run.unreadSequence
        return copy
    }

    private nonisolated static func activeRunPreviewText(_ run: ArchiveRecord) -> String? {
        let prompt = (run.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        if !prompt.isEmpty {
            return String(prompt.prefix(160))
        }
        if let first = run.attachments?.first, !first.name.isEmpty {
            let count = run.attachments?.count ?? 1
            return count == 1
                ? first.name
                : L("\(first.name) 等 \(count) 个附件", "\(first.name) and \(count - 1) more")
        }
        return nil
    }

    private func mergeIndexSessionRecord(
        existing base: ArchiveRecord,
        incoming: ArchiveRecord,
        promoteForeground: Bool = false
    ) -> ArchiveRecord {
        var merged = base
        if let v = incoming.title, !v.isEmpty { merged.title = v }
        if let v = incoming.type, !v.isEmpty { merged.type = v }
        if let v = incoming.agentId, !v.isEmpty, (merged.agentId?.isEmpty ?? true) { merged.agentId = v }
        if let v = incoming.chatId, !v.isEmpty, (merged.chatId?.isEmpty ?? true) { merged.chatId = v }
        if let v = incoming.provider, !v.isEmpty { merged.provider = v }
        if let v = incoming.model, !v.isEmpty { merged.model = v }
        if let v = incoming.effort, !v.isEmpty { merged.effort = v }
        if let v = incoming.fast { merged.fast = v }
        if let v = incoming.speed, !v.isEmpty { merged.speed = v }
        if let v = incoming.permission, !v.isEmpty { merged.permission = v }
        if let v = incoming.comparison { merged.comparison = v }
        if let v = incoming.opening { merged.opening = v }
        if let v = incoming.handoffFrom { merged.handoffFrom = v }
        if let v = incoming.evidences { merged.evidences = v }
        if let v = incoming.contextResets { merged.contextResets = v }
        if let v = incoming.queuePaused { merged.queuePaused = v }
        if promoteForeground {
            merged.backgroundOnly = false
        } else if let v = incoming.backgroundOnly {
            merged.backgroundOnly = v
        }
        if let v = incoming.source, !v.isEmpty, (merged.source?.isEmpty ?? true) { merged.source = v }
        if let v = incoming.taskId, !v.isEmpty, (merged.taskId?.isEmpty ?? true) { merged.taskId = v }
        if let v = incoming.automationId, !v.isEmpty, (merged.automationId?.isEmpty ?? true) { merged.automationId = v }
        if let v = incoming.channel, !v.isEmpty, (merged.channel?.isEmpty ?? true) { merged.channel = v }
        if let v = incoming.delegationSender, merged.delegationSender == nil { merged.delegationSender = v }
        if let v = incoming.parentRunId, !v.isEmpty, (merged.parentRunId?.isEmpty ?? true) { merged.parentRunId = v }
        if let v = incoming.workingCopyId, !v.isEmpty { merged.workingCopyId = v }
        if let v = incoming.workingCopyName, !v.isEmpty { merged.workingCopyName = v }
        if let v = incoming.sourceRunId, !v.isEmpty, (merged.sourceRunId?.isEmpty ?? true) { merged.sourceRunId = v }
        if let v = incoming.createdAt, !v.isEmpty, (merged.createdAt?.isEmpty ?? true) { merged.createdAt = v }
        if let v = incoming.updatedAt, !v.isEmpty,
           LeverDate.timestamp(v) > LeverDate.timestamp(merged.updatedAt) || (merged.updatedAt?.isEmpty ?? true) {
            merged.updatedAt = v
        }
        let baseMsgTs = LeverDate.timestamp(merged.messageAt)
        let inMsgTs = LeverDate.timestamp(incoming.messageAt)
        if let v = incoming.messageAt, !v.isEmpty, inMsgTs > baseMsgTs {
            merged.messageAt = v
            if let p = incoming.preview, !p.isEmpty {
                merged.preview = p
            }
        } else if (merged.preview?.isEmpty ?? true), let p = incoming.preview, !p.isEmpty {
            merged.preview = p
        }
        if let v = incoming.finishedAt, !v.isEmpty,
           LeverDate.timestamp(v) > LeverDate.timestamp(merged.finishedAt) {
            merged.finishedAt = v
        }
        if let v = incoming.replyCount { merged.replyCount = max(merged.replyCount ?? 0, v) }
        if let v = incoming.unreadSequence { merged.unreadSequence = max(merged.unreadSequence ?? 0, v) }
        if let v = incoming.readSequence { merged.readSequence = max(merged.readSequence ?? 0, v) }
        if let v = incoming.readAt { merged.readAt = max(merged.readAt ?? 0, v) }
        if merged.manualUnreadSequence == nil, let v = incoming.manualUnreadSequence, v > 0 {
            merged.manualUnreadSequence = v
        }
        if let v = incoming.clearedSequence { merged.clearedSequence = max(merged.clearedSequence ?? 0, v) }
        if merged.pinnedAt == nil, let v = incoming.pinnedAt { merged.pinnedAt = v }
        return merged
    }

    /// Immediately projects a server-confirmed `sendMessage` receipt into `indexByDevice`
    /// and `liveRunsByDevice` so parent pages (Feed sub-list, Agent Drawer, Master Pad)
    /// reflect new topics and running/queued turns without waiting for `/overview`.
    @discardableResult
    func applyConfirmedSendToIndexAndLiveOverlay(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        sessionId: String?,
        runId: String?,
        mode: SendTargetMode,
        text: String,
        attachmentIds: [String]?,
        selection: ModelSelection?,
        delivery: String?,
        afterRunIds: [String]?,
        editRunId: String?,
        replaceRunId: String?
    ) -> Bool {
        guard !deviceId.isEmpty else { return false }
        let cleanChatId = (chatId ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanSessionId: String = {
            if let sid = sessionId?.trimmingCharacters(in: .whitespacesAndNewlines), !sid.isEmpty {
                return sid
            }
            if case .topicReply(let tid) = mode {
                return tid.trimmingCharacters(in: .whitespacesAndNewlines)
            }
            if case .main = mode, !cleanChatId.isEmpty {
                return mainSessionIdForChat(deviceId: deviceId, chatId: cleanChatId, isPrivate: isPrivate) ?? ""
            }
            return ""
        }()
        let cleanRunId = (runId ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanChatId.isEmpty || !cleanSessionId.isEmpty || !cleanRunId.isEmpty else { return false }

        let nowISO = LeverDate.isoString(from: Date())
        let trimmedText = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let promptSummary: String = {
            if !trimmedText.isEmpty { return trimmedText }
            let attCount = attachmentIds?.count ?? 0
            if attCount > 0 {
                return attCount == 1 ? L("附件", "Attachment") : L("\(attCount) 个附件", "\(attCount) attachments")
            }
            return mode == .newTopic ? L("新话题", "New Topic") : ""
        }()
        let isSteer = delivery == "steer"
        let isQueued = delivery == "queue" || !(afterRunIds ?? []).isEmpty
        let initialRunStatus = isQueued ? "queued" : "starting"

        var indexRecords = indexByDevice[deviceId] ?? []
        var changedIndexRecords: [ArchiveRecord] = []
        var needsSort = false

        if !cleanChatId.isEmpty {
            if let idx = indexRecords.firstIndex(where: { $0.kind == "chat" && $0.id == cleanChatId }) {
                var copy = indexRecords[idx]
                if LeverDate.timestamp(nowISO) > LeverDate.timestamp(copy.updatedAt) {
                    copy.updatedAt = nowISO
                }
                if copy != indexRecords[idx] {
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                }
            } else {
                var chatRec = ArchiveRecord(
                    kind: "chat",
                    id: cleanChatId,
                    privateFlag: isPrivate ? true : nil,
                    agentId: agentId.isEmpty ? nil : agentId,
                    title: promptSummary.isEmpty ? nil : String(promptSummary.prefix(48)),
                    createdAt: nowISO,
                    updatedAt: nowISO
                )
                chatRec.source = "user"
                indexRecords.append(chatRec)
                changedIndexRecords.append(chatRec)
                recordLocalIndexOverlayMutation(deviceId: deviceId, record: chatRec)
                needsSort = true
            }
        }

        if !cleanSessionId.isEmpty {
            if let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == cleanSessionId }) {
                var copy = indexRecords[idx]
                if !isSteer && runStatusPriority(initialRunStatus) > runStatusPriority(copy.activeStatus) {
                    copy.activeStatus = initialRunStatus
                }
                if copy.backgroundOnly == true {
                    copy.backgroundOnly = false
                }
                if LeverDate.timestamp(nowISO) > LeverDate.timestamp(copy.messageAt) {
                    copy.messageAt = nowISO
                }
                if !promptSummary.isEmpty && !isQueued {
                    copy.preview = String(promptSummary.prefix(160))
                } else if (copy.preview?.isEmpty ?? true), !promptSummary.isEmpty {
                    copy.preview = String(promptSummary.prefix(160))
                }
                if !isSteer && (editRunId?.isEmpty ?? true) && (replaceRunId?.isEmpty ?? true) {
                    copy.replyCount = (copy.replyCount ?? 0) + 1
                }
                if copy != indexRecords[idx] {
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                }
            } else if !cleanChatId.isEmpty {
                let sessionType: String
                switch mode {
                case .main: sessionType = "main"
                case .newTopic, .topicReply: sessionType = "topic"
                }
                var sessRec = ArchiveRecord(
                    kind: "session",
                    id: cleanSessionId,
                    privateFlag: isPrivate ? true : nil,
                    agentId: agentId.isEmpty ? nil : agentId,
                    chatId: cleanChatId,
                    title: sessionType == "topic" && !promptSummary.isEmpty ? String(promptSummary.prefix(48)) : nil,
                    type: sessionType,
                    model: selection?.model,
                    effort: selection?.effort,
                    fast: selection?.fast,
                    speed: selection?.speed,
                    provider: selection?.provider,
                    permission: selection?.permission,
                    createdAt: nowISO,
                    updatedAt: nowISO
                )
                sessRec.preview = promptSummary.isEmpty ? nil : String(promptSummary.prefix(160))
                sessRec.messageAt = nowISO
                sessRec.activeStatus = initialRunStatus
                sessRec.replyCount = 1
                sessRec.backgroundOnly = false
                indexRecords.append(sessRec)
                changedIndexRecords.append(sessRec)
                recordLocalIndexOverlayMutation(deviceId: deviceId, record: sessRec)
                needsSort = true
            }
        }

        if !changedIndexRecords.isEmpty {
            indexByDevice[deviceId] = needsSort ? sortRecords(indexRecords) : indexRecords
            db.upsertRecords(scope: "index:\(deviceId)", records: changedIndexRecords)
        }

        var overlayChanged = false
        if !cleanRunId.isEmpty && !isSteer, var live = liveRunsByDevice[deviceId] {
            var runRec = ArchiveRecord(
                kind: "run",
                id: cleanRunId,
                privateFlag: isPrivate ? true : nil,
                agentId: agentId.isEmpty ? nil : agentId,
                chatId: cleanChatId.isEmpty ? nil : cleanChatId,
                sessionId: cleanSessionId.isEmpty ? nil : cleanSessionId,
                status: initialRunStatus,
                createdAt: nowISO,
                updatedAt: nowISO
            )
            runRec.startedAt = isQueued ? nil : nowISO
            runRec.afterRunIds = (afterRunIds?.isEmpty == false) ? afterRunIds : nil
            if let idx = live.firstIndex(where: { $0.id == cleanRunId }) {
                if !isLiveRunOverlayEquivalent(live[idx], runRec) {
                    live[idx] = runRec
                    overlayChanged = true
                }
            } else {
                live.append(runRec)
                overlayChanged = true
            }
            if overlayChanged {
                liveRunsByDevice[deviceId] = live
                attentionStateVersion &+= 1
                recordLocalLiveRunMutation(deviceId: deviceId, runId: cleanRunId, run: runRec)
            }
        }

        let changed = !changedIndexRecords.isEmpty || overlayChanged
        if changed {
            invalidateDeviceProjections(
                deviceId: deviceId,
                invalidateTimelines: false,
                bumpDeviceSignal: true,
                affectedChatIds: nil,
                agentsChanged: false,
                rebuildFeed: true
            )
            updateLiveActivity()
        }
        return changed
    }

    @discardableResult
    func reconcileConversationRecordsToIndexAndLiveOverlay(
        deviceId: String,
        chatId: String?,
        isPrivate: Bool,
        from incoming: [ArchiveRecord],
        queuedRuns: [ArchiveRecord] = [],
        authoritativeQueuedScope: AuthoritativeQueuedScope = .none,
        fromCache: Bool = false,
        allowInsertingMissingSessions: Bool = false,
        chatKey key: String?,
        rebuildProjections: Bool = true
    ) -> Bool {
        var settledHintRunIds = Set<String>()
        var terminalRunIds = Set<String>()
        var removedLiveRunIds = Set<String>()
        var latestTerminalBySession: [String: ArchiveRecord] = [:]
        var latestRunBySession: [String: ArchiveRecord] = [:]
        var activeRunsById: [String: ArchiveRecord] = [:]
        var activeSessionsInIncoming = Set<String>()
        var pausedSessionsInIncoming = Set<String>()
        var pendingRequestSessions = Set<String>()
        var hasAnyRunBySession = Set<String>()
        var hasNonQuietRunBySession = Set<String>()
        var requestsChanged = false

        func absorbRunForSessionSummary(_ rec: ArchiveRecord) {
            guard rec.superseded != true, rec.status != "cancelled", let sid = rec.sessionId, !sid.isEmpty else { return }
            hasAnyRunBySession.insert(sid)
            if rec.quiet != true {
                hasNonQuietRunBySession.insert(sid)
            }
            if let existing = latestRunBySession[sid] {
                let curSeq = existing.sequence ?? 0
                let nextSeq = rec.sequence ?? 0
                let curTs = LeverDate.timestamp(existing.finishedAt ?? existing.updatedAt ?? existing.createdAt)
                let nextTs = LeverDate.timestamp(rec.finishedAt ?? rec.updatedAt ?? rec.createdAt)
                if nextSeq > curSeq || (nextSeq == curSeq && nextTs >= curTs) {
                    latestRunBySession[sid] = rec
                }
            } else {
                latestRunBySession[sid] = rec
            }
        }

        for rec in incoming {
            if rec.kind == "request" {
                if rec.status == "pending", let sid = rec.sessionId, !sid.isEmpty {
                    pendingRequestSessions.insert(sid)
                }
                if !fromCache && applyOverviewRequestUpdate(deviceId: deviceId, record: rec) {
                    requestsChanged = true
                }
            } else if rec.kind == "run" {
                absorbRunForSessionSummary(rec)
                let isTerminal = isTerminalRunStatus(rec.status) || rec.superseded == true
                if isTerminal || rec.status == "paused" {
                    settledHintRunIds.insert(rec.id)
                }
                if isTerminal {
                    terminalRunIds.insert(rec.id)
                    removedLiveRunIds.insert(rec.id)
                    if rec.superseded != true, let sid = rec.sessionId, !sid.isEmpty {
                        if let existing = latestTerminalBySession[sid] {
                            let curSeq = existing.sequence ?? 0
                            let nextSeq = rec.sequence ?? 0
                            if nextSeq >= curSeq {
                                latestTerminalBySession[sid] = rec
                            }
                        } else {
                            latestTerminalBySession[sid] = rec
                        }
                    }
                } else if rec.superseded != true {
                    if blocksClearingRunStatus(rec.status) {
                        if let sid = rec.sessionId, !sid.isEmpty {
                            activeSessionsInIncoming.insert(sid)
                        }
                        if !fromCache {
                            activeRunsById[rec.id] = rec
                        }
                    } else if rec.status == "paused" {
                        if let sid = rec.sessionId, !sid.isEmpty {
                            pausedSessionsInIncoming.insert(sid)
                        }
                        if !fromCache {
                            activeRunsById[rec.id] = rec
                        }
                    } else {
                        removedLiveRunIds.insert(rec.id)
                    }
                }
            }
        }

        for qRun in queuedRuns where qRun.kind == "run" && qRun.superseded != true && qRun.status == "queued" {
            absorbRunForSessionSummary(qRun)
            if let sid = qRun.sessionId, !sid.isEmpty {
                activeSessionsInIncoming.insert(sid)
            }
            if !fromCache {
                activeRunsById[qRun.id] = qRun
            }
        }

        let hintsCleared = clearPushCompletionHints(deviceId: deviceId, runIds: settledHintRunIds)

        var overlayChanged = false
        var liveMutated = false
        if !fromCache, var live = liveRunsByDevice[deviceId] {
            if !removedLiveRunIds.isEmpty {
                let removed = live.filter { removedLiveRunIds.contains($0.id) }
                if !removed.isEmpty {
                    live.removeAll { removedLiveRunIds.contains($0.id) }
                    for r in removed {
                        recordLocalLiveRunMutation(deviceId: deviceId, runId: r.id, run: nil)
                    }
                    overlayChanged = true
                    liveMutated = true
                }
            }
            switch authoritativeQueuedScope {
            case .none:
                break
            case .chat(let scopedChatId):
                let authoritativeQueuedIds = Set(
                    queuedRuns.filter { $0.status == "queued" && $0.superseded != true }.map(\.id)
                )
                let staleQueued = live.filter {
                    $0.status == "queued"
                        && $0.chatId == scopedChatId
                        && !authoritativeQueuedIds.contains($0.id)
                        && activeRunsById[$0.id] == nil
                }
                if !staleQueued.isEmpty {
                    let staleIds = Set(staleQueued.map(\.id))
                    live.removeAll { staleIds.contains($0.id) }
                    for r in staleQueued {
                        recordLocalLiveRunMutation(deviceId: deviceId, runId: r.id, run: nil)
                    }
                    overlayChanged = true
                    liveMutated = true
                }
            case .topic(let scopedChatId, let scopedTopicId):
                let authoritativeQueuedIds = Set(
                    queuedRuns.filter { $0.status == "queued" && $0.superseded != true }.map(\.id)
                )
                let staleQueued = live.filter {
                    $0.status == "queued"
                        && $0.chatId == scopedChatId
                        && $0.sessionId == scopedTopicId
                        && !authoritativeQueuedIds.contains($0.id)
                        && activeRunsById[$0.id] == nil
                }
                if !staleQueued.isEmpty {
                    let staleIds = Set(staleQueued.map(\.id))
                    live.removeAll { staleIds.contains($0.id) }
                    for r in staleQueued {
                        recordLocalLiveRunMutation(deviceId: deviceId, runId: r.id, run: nil)
                    }
                    overlayChanged = true
                    liveMutated = true
                }
            }
            for activeRun in activeRunsById.values {
                let overlayRun = liveOverlayRunRecord(from: activeRun, isPrivate: isPrivate)
                if let idx = live.firstIndex(where: { $0.id == overlayRun.id }) {
                    let prev = live[idx]
                    if !isLiveRunOverlayEquivalent(prev, overlayRun) {
                        live[idx] = overlayRun
                        recordLocalLiveRunMutation(deviceId: deviceId, runId: overlayRun.id, run: overlayRun)
                        overlayChanged = true
                        liveMutated = true
                    } else if (prev.startedAt?.isEmpty ?? true), let startedAt = overlayRun.startedAt, !startedAt.isEmpty {
                        live[idx].startedAt = startedAt
                        liveMutated = true
                    }
                } else {
                    live.append(overlayRun)
                    recordLocalLiveRunMutation(deviceId: deviceId, runId: overlayRun.id, run: overlayRun)
                    overlayChanged = true
                    liveMutated = true
                }
            }
            if liveMutated {
                liveRunsByDevice[deviceId] = live
                if overlayChanged {
                    attentionStateVersion &+= 1
                }
            }
        }

        var remainingActiveSessions = activeSessionsInIncoming
        for run in liveRunsByDevice[deviceId] ?? [] where run.superseded != true {
            if let sid = run.sessionId, !sid.isEmpty, blocksClearingRunStatus(run.status) || (run.pendingCount ?? 0) > 0 {
                remainingActiveSessions.insert(sid)
            }
        }
        if let key, let cached = chatRecordsByKey[key] {
            for rec in cached where rec.kind == "run" && rec.superseded != true && !removedLiveRunIds.contains(rec.id) {
                if let sid = rec.sessionId, !sid.isEmpty, blocksClearingRunStatus(rec.status) {
                    remainingActiveSessions.insert(sid)
                }
            }
        }

        var changedIndexRecords: [ArchiveRecord] = []
        if !fromCache {
            var indexRecords = indexByDevice[deviceId] ?? []
            var needsSort = false

            // 1. Upsert chats & sessions discovered in detail pages / realtime chat events.
            for rec in incoming where rec.kind == "chat" || rec.kind == "session" {
                if rec.kind == "chat" {
                    guard !rec.id.isEmpty else { continue }
                    if let idx = indexRecords.firstIndex(where: { $0.kind == "chat" && $0.id == rec.id }) {
                        var copy = indexRecords[idx]
                        if let t = rec.title, !t.isEmpty, copy.title != t { copy.title = t }
                        if let u = rec.updatedAt, !u.isEmpty, LeverDate.timestamp(u) > LeverDate.timestamp(copy.updatedAt) {
                            copy.updatedAt = u
                        }
                        if (copy.agentId?.isEmpty ?? true), let aid = rec.agentId, !aid.isEmpty { copy.agentId = aid }
                        if (copy.source?.isEmpty ?? true), let src = rec.source, !src.isEmpty { copy.source = src }
                        if (copy.taskId?.isEmpty ?? true), let tid = rec.taskId, !tid.isEmpty { copy.taskId = tid }
                        if (copy.channel?.isEmpty ?? true), let ch = rec.channel, !ch.isEmpty { copy.channel = ch }
                        if copy.delegationSender == nil, let ds = rec.delegationSender { copy.delegationSender = ds }
                        if copy != indexRecords[idx] {
                            indexRecords[idx] = copy
                            changedIndexRecords.append(copy)
                            recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                        }
                    } else {
                        var copy = rec
                        if isPrivate { copy.privateFlag = true }
                        indexRecords.append(copy)
                        changedIndexRecords.append(copy)
                        recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                        needsSort = true
                    }
                } else if rec.kind == "session" {
                    guard !rec.id.isEmpty else { continue }
                    if let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == rec.id }) {
                        let merged = mergeIndexSessionRecord(
                            existing: indexRecords[idx],
                            incoming: rec,
                            promoteForeground: hasNonQuietRunBySession.contains(rec.id)
                        )
                        if merged != indexRecords[idx] {
                            indexRecords[idx] = merged
                            changedIndexRecords.append(merged)
                            recordLocalIndexOverlayMutation(deviceId: deviceId, record: merged)
                        }
                    } else if allowInsertingMissingSessions
                                || hasAnyRunBySession.contains(rec.id)
                                || rec.opening != nil
                                || !(rec.preview?.isEmpty ?? true)
                                || !(rec.messageAt?.isEmpty ?? true) {
                        var copy = rec
                        if isPrivate { copy.privateFlag = true }
                        if let latestRun = latestRunBySession[rec.id] {
                            if copy.type == "topic", (copy.title?.isEmpty ?? true),
                               let prompt = Self.activeRunPreviewText(latestRun) {
                                copy.title = String(prompt.prefix(48))
                            }
                            if copy.preview?.isEmpty ?? true {
                                copy.preview = Self.terminalRunPreviewText(latestRun) ?? Self.activeRunPreviewText(latestRun)
                            }
                            if copy.messageAt?.isEmpty ?? true {
                                copy.messageAt = latestRun.finishedAt ?? latestRun.createdAt ?? copy.createdAt
                            }
                            if let uSeq = latestRun.unreadSequence, uSeq > (copy.unreadSequence ?? 0) {
                                copy.unreadSequence = uSeq
                            }
                            if copy.replyCount == nil {
                                copy.replyCount = 1
                            }
                            if blocksClearingRunStatus(latestRun.status) {
                                copy.activeStatus = latestRun.status
                            }
                        }
                        if hasAnyRunBySession.contains(rec.id)
                            && !hasNonQuietRunBySession.contains(rec.id)
                            && !pendingRequestSessions.contains(rec.id) {
                            copy.backgroundOnly = true
                        }
                        indexRecords.append(copy)
                        changedIndexRecords.append(copy)
                        recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                        needsSort = true
                    }
                }
            }

            // 2. Reflect newly active/queued foreground runs on indexed sessions without 2s streaming churn.
            for activeRun in activeRunsById.values
            where blocksClearingRunStatus(activeRun.status) && activeRun.quiet != true {
                guard let sid = activeRun.sessionId, !sid.isEmpty,
                      let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == sid }) else {
                    continue
                }
                var copy = indexRecords[idx]
                if runStatusPriority(activeRun.status) > runStatusPriority(copy.activeStatus) {
                    copy.activeStatus = activeRun.status
                }
                if copy.backgroundOnly == true {
                    copy.backgroundOnly = false
                }
                if let startRaw = activeRun.createdAt ?? activeRun.startedAt, !startRaw.isEmpty,
                   LeverDate.timestamp(startRaw) > LeverDate.timestamp(copy.messageAt) {
                    copy.messageAt = startRaw
                    if activeRun.status != "queued", let prompt = Self.activeRunPreviewText(activeRun), !prompt.isEmpty {
                        copy.preview = prompt
                    }
                } else if (copy.preview?.isEmpty ?? true), let prompt = Self.activeRunPreviewText(activeRun), !prompt.isEmpty {
                    copy.preview = prompt
                }
                if copy != indexRecords[idx] {
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                }
            }

            // 3. Reconcile settled / paused sessions whose active runs have finished.
            for (sid, termRun) in latestTerminalBySession where !remainingActiveSessions.contains(sid) {
                guard let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == sid }) else {
                    continue
                }
                var copy = indexRecords[idx]
                let hasPendingReq = pendingRequestSessions.contains(sid)
                if let activeSt = copy.activeStatus, blocksClearingRunStatus(activeSt) || activeSt == "paused" {
                    if !(activeSt == "waiting_user" && hasPendingReq) {
                        copy.activeStatus = nil
                    }
                }
                if !hasPendingReq, (copy.pendingCount ?? 0) > 0 {
                    copy.pendingCount = nil
                }
                if let uSeq = termRun.unreadSequence, uSeq > (copy.unreadSequence ?? 0) {
                    copy.unreadSequence = uSeq
                }
                if let fin = termRun.finishedAt, !fin.isEmpty,
                   LeverDate.timestamp(fin) > LeverDate.timestamp(copy.finishedAt) {
                    copy.finishedAt = fin
                }
                let runActivityRaw = termRun.finishedAt ?? termRun.updatedAt
                if let raw = runActivityRaw, !raw.isEmpty,
                   LeverDate.timestamp(raw) > LeverDate.timestamp(copy.messageAt) {
                    copy.messageAt = raw
                }
                if let textPreview = Self.terminalRunPreviewText(termRun), !textPreview.isEmpty {
                    let termTs = LeverDate.timestamp(termRun.finishedAt ?? termRun.updatedAt)
                    if termTs >= LeverDate.timestamp(copy.messageAt) - 1.0 {
                        copy.preview = textPreview
                    }
                }
                if copy != indexRecords[idx] {
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                }
            }

            for sid in pausedSessionsInIncoming where !remainingActiveSessions.contains(sid) {
                guard let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == sid }) else {
                    continue
                }
                var copy = indexRecords[idx]
                if let activeSt = copy.activeStatus, blocksClearingRunStatus(activeSt) {
                    copy.activeStatus = nil
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    recordLocalIndexOverlayMutation(deviceId: deviceId, record: copy)
                }
            }

            if !changedIndexRecords.isEmpty {
                indexByDevice[deviceId] = needsSort ? sortRecords(indexRecords) : indexRecords
                db.upsertRecords(scope: "index:\(deviceId)", records: changedIndexRecords)
            }
        }

        let anyChanged = !changedIndexRecords.isEmpty || overlayChanged || hintsCleared || requestsChanged
        if anyChanged && rebuildProjections {
            invalidateDeviceProjections(
                deviceId: deviceId,
                invalidateTimelines: false,
                bumpDeviceSignal: !changedIndexRecords.isEmpty || overlayChanged || requestsChanged,
                affectedChatIds: nil,
                agentsChanged: false,
                rebuildFeed: true
            )
            if overlayChanged || requestsChanged || !changedIndexRecords.isEmpty {
                updateLiveActivity()
            }
        }
        return anyChanged
    }

    private func applySettledRunsToIndexAndLiveOverlay(
        deviceId: String,
        from incoming: [ArchiveRecord],
        chatKey key: String?
    ) -> (changedIndexRecords: [ArchiveRecord], hintsCleared: Bool, overlayChanged: Bool) {
        var settledHintRunIds = Set<String>()
        var terminalRunIds = Set<String>()
        var latestTerminalBySession: [String: ArchiveRecord] = [:]
        var activeSessionsInIncoming = Set<String>()
        var pendingRequestSessions = Set<String>()

        for rec in incoming {
            if rec.kind == "request", rec.status == "pending", let sid = rec.sessionId, !sid.isEmpty {
                pendingRequestSessions.insert(sid)
            } else if rec.kind == "run" {
                let isTerminal = isTerminalRunStatus(rec.status) || rec.superseded == true
                if isTerminal || rec.status == "paused" {
                    settledHintRunIds.insert(rec.id)
                }
                if isTerminal {
                    terminalRunIds.insert(rec.id)
                    if rec.superseded != true, let sid = rec.sessionId, !sid.isEmpty {
                        if let existing = latestTerminalBySession[sid] {
                            let curSeq = existing.sequence ?? 0
                            let nextSeq = rec.sequence ?? 0
                            if nextSeq >= curSeq {
                                latestTerminalBySession[sid] = rec
                            }
                        } else {
                            latestTerminalBySession[sid] = rec
                        }
                    }
                } else if rec.superseded != true, blocksClearingRunStatus(rec.status), let sid = rec.sessionId, !sid.isEmpty {
                    activeSessionsInIncoming.insert(sid)
                }
            }
        }

        let hintsCleared = clearPushCompletionHints(deviceId: deviceId, runIds: settledHintRunIds)
        guard !terminalRunIds.isEmpty else {
            return ([], hintsCleared, false)
        }

        var overlayChanged = false
        if var live = liveRunsByDevice[deviceId], !live.isEmpty {
            let before = live.count
            live.removeAll { terminalRunIds.contains($0.id) }
            if live.count != before {
                liveRunsByDevice[deviceId] = live
                attentionStateVersion &+= 1
                overlayChanged = true
            }
        }

        var remainingActiveSessions = activeSessionsInIncoming
        for run in liveRunsByDevice[deviceId] ?? [] where run.superseded != true {
            if let sid = run.sessionId, !sid.isEmpty, blocksClearingRunStatus(run.status) || (run.pendingCount ?? 0) > 0 {
                remainingActiveSessions.insert(sid)
            }
        }
        if let key, let cached = chatRecordsByKey[key] {
            for rec in cached where rec.kind == "run" && rec.superseded != true && !terminalRunIds.contains(rec.id) {
                if let sid = rec.sessionId, !sid.isEmpty, blocksClearingRunStatus(rec.status) {
                    remainingActiveSessions.insert(sid)
                }
            }
        }

        var changedIndexRecords: [ArchiveRecord] = []
        if var indexRecords = indexByDevice[deviceId], !latestTerminalBySession.isEmpty {
            var indexMutated = false
            for (sid, termRun) in latestTerminalBySession where !remainingActiveSessions.contains(sid) {
                guard let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == sid }) else {
                    continue
                }
                var copy = indexRecords[idx]
                let hasPendingReq = pendingRequestSessions.contains(sid)
                if let activeSt = copy.activeStatus, blocksClearingRunStatus(activeSt) || activeSt == "paused" {
                    if !(activeSt == "waiting_user" && hasPendingReq) {
                        copy.activeStatus = nil
                    }
                }
                if !hasPendingReq, (copy.pendingCount ?? 0) > 0 {
                    copy.pendingCount = nil
                }
                if let uSeq = termRun.unreadSequence, uSeq > (copy.unreadSequence ?? 0) {
                    copy.unreadSequence = uSeq
                }
                if let fin = termRun.finishedAt, !fin.isEmpty,
                   LeverDate.timestamp(fin) > LeverDate.timestamp(copy.finishedAt) {
                    copy.finishedAt = fin
                }
                let runActivityRaw = termRun.finishedAt ?? termRun.updatedAt
                if let raw = runActivityRaw, !raw.isEmpty,
                   LeverDate.timestamp(raw) > LeverDate.timestamp(copy.messageAt) {
                    copy.messageAt = raw
                }
                if let textPreview = Self.terminalRunPreviewText(termRun), !textPreview.isEmpty {
                    let termTs = LeverDate.timestamp(termRun.finishedAt ?? termRun.updatedAt)
                    if termTs >= LeverDate.timestamp(copy.messageAt) - 1.0 {
                        copy.preview = textPreview
                    }
                }
                if copy != indexRecords[idx] {
                    indexRecords[idx] = copy
                    changedIndexRecords.append(copy)
                    indexMutated = true
                }
            }
            if indexMutated {
                indexByDevice[deviceId] = indexRecords
            }
        }

        return (changedIndexRecords, hintsCleared, overlayChanged)
    }

    private nonisolated static func terminalRunPreviewText(_ run: ArchiveRecord) -> String? {
        if let items = run.items {
            for item in items.reversed() where item.kind == "text" {
                let trimmed = item.displayText.trimmingCharacters(in: .whitespacesAndNewlines)
                if !trimmed.isEmpty {
                    return String(trimmed.prefix(160))
                }
            }
        }
        if let err = run.error?.trimmingCharacters(in: .whitespacesAndNewlines), !err.isEmpty {
            return String(err.prefix(160))
        }
        return nil
    }

    @discardableResult
    private func reconcileSettledRuns(
        deviceId: String,
        from incoming: [ArchiveRecord],
        chatKey key: String?,
        awaitPersistence: Bool,
        rebuildAll: Bool
    ) async -> Bool {
        let res = applySettledRunsToIndexAndLiveOverlay(deviceId: deviceId, from: incoming, chatKey: key)
        if !res.changedIndexRecords.isEmpty {
            if awaitPersistence {
                await db.upsertRecordsAwait(scope: "index:\(deviceId)", records: res.changedIndexRecords)
            } else {
                db.upsertRecords(scope: "index:\(deviceId)", records: res.changedIndexRecords)
            }
        }
        let changed = !res.changedIndexRecords.isEmpty || res.overlayChanged || res.hintsCleared
        if changed {
            if rebuildAll {
                invalidateAllProjections()
            } else {
                invalidateDeviceProjections(deviceId: deviceId, invalidateTimelines: false)
            }
        }
        return changed
    }

    /// Updates `indexByDevice` with chat/session headers from a prefetched page so the Feed list,
    /// unread badge, and new topic titles reflect incoming notifications immediately on Frame 0.
    private func mergePrefetchedIndexMetadata(
        from incoming: [ArchiveRecord],
        deviceId: String,
        awaitPersistence: Bool
    ) async -> Bool {
        let metaIncoming = incoming.filter { $0.kind == "chat" || $0.kind == "session" }
        guard !metaIncoming.isEmpty else { return false }
        let existingIndex = indexByDevice[deviceId] ?? []
        var existingByKey: [String: ArchiveRecord] = Dictionary(minimumCapacity: existingIndex.count)
        for rec in existingIndex {
            existingByKey["\(rec.kind):\(rec.id)"] = rec
        }
        // Hub hot-cache chat pages do not run `overlayOverviewCursors`, so preserve monotonic
        // `readSequence` / `clearedSequence` and any existing `scopePaths` on session records.
        let normalized: [ArchiveRecord] = metaIncoming.map { rec in
            guard rec.kind == "session", let prev = existingByKey["session:\(rec.id)"] else {
                return rec
            }
            var copy = rec
            if let prevRead = prev.readSequence {
                copy.readSequence = max(prevRead, copy.readSequence ?? 0)
            }
            if let prevCleared = prev.clearedSequence {
                copy.clearedSequence = max(prevCleared, copy.clearedSequence ?? 0)
            }
            if (copy.scopePaths?.isEmpty ?? true), let prevScope = prev.scopePaths, !prevScope.isEmpty {
                copy.scopePaths = prevScope
            }
            return copy
        }
        let idxDiff = mergeRecordsDiff(existing: existingIndex, incoming: normalized, fromCache: true)
        guard !idxDiff.changed.isEmpty else { return false }
        indexByDevice[deviceId] = idxDiff.merged
        if awaitPersistence {
            await db.upsertRecordsAwait(scope: "index:\(deviceId)", records: idxDiff.changed)
        } else {
            db.upsertRecords(scope: "index:\(deviceId)", records: idxDiff.changed)
        }
        invalidateAllProjections()
        return true
    }

    func syncActiveChatWatch(forceRestart: Bool = false) {
        guard isPaired, isSceneActive,
              let key = activeChatKey,
              let parsed = parseChatKey(key),
              hasNativeOwner(parsed.deviceId) else {
            if activeWatchedChatTarget != nil {
                activeWatchedChatTarget = nil
                let gen = bridge.nextChatWatchGeneration()
                Task { [bridge] in
                    await bridge.stopWatchChat(generation: gen)
                }
            }
            return
        }
        if !forceRestart,
           let current = activeWatchedChatTarget,
           current.deviceId == parsed.deviceId,
           current.chatId == parsed.chatId {
            return
        }
        activeWatchedChatTarget = (parsed.deviceId, parsed.chatId)
        let gen = bridge.nextChatWatchGeneration()
        Task { [bridge] in
            await bridge.watchChat(nodeId: parsed.deviceId, chatId: parsed.chatId, after: "latest", generation: gen)
        }
    }

    private nonisolated static let worksOnlyEventTypes: Set<String> = [
        "issues",
        "task-triage",
        "work-items",
        "external-tasks",
        "task-workflow",
        "task-deadlines",
        "task-reminder",
        "task-note",
        "note-handover",
        "task-bookmark-note",
        "task-draft-note",
        "works-organization",
        "task-views",
        "task-reminder-settings",
        "task-dispatch-settings",
        "task-sources",
        "task-notes-directory",
        "automations",
        "automation-runs",
        "automation-memory",
    ]

    private struct BackgroundEventBatch: Sendable {
        var progressByKey: [String: PeerLiveProgressEnvelope] = [:]
        var chatEnvelopes: [PeerChatStreamEnvelope] = []
        var progressScheduled = false
        var chatScheduled = false
    }

    func startEventListener() {
        guard eventTask == nil else { return }
        let bridge = self.bridge
        let batchLock = OSAllocatedUnfairLock(initialState: BackgroundEventBatch())
        weak let weakStore = self
        eventTask = Task.detached(priority: .userInitiated) {
            let decoder = JSONDecoder()

            @Sendable func flushProgress() {
                let items: [PeerLiveProgressEnvelope] = batchLock.withLock { st in
                    st.progressScheduled = false
                    guard !st.progressByKey.isEmpty else { return [] }
                    let values = Array(st.progressByKey.values)
                    st.progressByKey.removeAll(keepingCapacity: true)
                    return values
                }
                guard !items.isEmpty else { return }
                Task { @MainActor in
                    weakStore?.applyLiveProgressBatch(items)
                }
            }

            @Sendable func flushChatEvents() {
                let events: [PeerChatStreamEnvelope] = batchLock.withLock { st in
                    st.chatScheduled = false
                    guard !st.chatEnvelopes.isEmpty else { return [] }
                    let values = st.chatEnvelopes
                    st.chatEnvelopes.removeAll(keepingCapacity: true)
                    return values
                }
                guard !events.isEmpty else { return }
                Task { @MainActor in
                    guard let store = weakStore else { return }
                    for env in events {
                        store.handleChatStreamEnvelope(env)
                    }
                }
            }

            for await ev in bridge.events(bufferingPolicy: .bufferingNewest(256)) {
                if Task.isCancelled { break }
                switch ev.kind {
                case "refresh":
                    Task { @MainActor in
                        weakStore?.scheduleCoalescedRefresh()
                    }
                case "node_event":
                    let decoded: PeerSignalEvent? = ev.payloadData.isEmpty
                        ? nil
                        : (try? decoder.decode(PeerSignalEvent.self, from: ev.payloadData))
                    if let decoded, Self.worksOnlyEventTypes.contains(decoded.type ?? "") {
                        continue
                    }
                    Task { @MainActor in
                        guard let store = weakStore else { return }
                        if let decoded {
                            store.handleNodeSignal(decoded)
                        } else {
                            store.scheduleCoalescedRefresh()
                        }
                    }
                case "run_progress":
                    guard !ev.payloadData.isEmpty,
                          let env = try? decoder.decode(PeerLiveProgressEnvelope.self, from: ev.payloadData),
                          let runId = env.event.runId, !runId.isEmpty,
                          let progress = env.event.progress else {
                        continue
                    }
                    let key = "\(env.nodeId)|\(env.chatId)|\(runId)|\(progress.id)"
                    let shouldSchedule = batchLock.withLock { st -> Bool in
                        let pendingRev = st.progressByKey[key]?.event.progress?.rev ?? 0
                        guard pendingRev <= (progress.rev ?? 0) else { return false }
                        st.progressByKey[key] = env
                        if st.progressScheduled { return false }
                        st.progressScheduled = true
                        return true
                    }
                    if shouldSchedule {
                        Task.detached(priority: .userInitiated) {
                            try? await Task.sleep(nanoseconds: 80_000_000)
                            flushProgress()
                        }
                    }
                case "chat_event":
                    guard !ev.payloadData.isEmpty,
                          let env = try? decoder.decode(PeerChatStreamEnvelope.self, from: ev.payloadData) else {
                        continue
                    }
                    let evType = env.event.type ?? ""
                    let isUrgent = evType == "reset"
                        || evType == "conversation-read"
                        || evType == "conversation-cleared"
                        || evType == "topic-created"
                        || evType == "session-evidences"
                        || evType == "session-context-reset"
                        || evType == "script-notification"
                        || env.event.request != nil
                        || (env.event.run.map { $0.superseded == true || Self.isTerminalRunStatusStatic($0.status) } ?? false)
                    let shouldSchedule = batchLock.withLock { st -> Bool in
                        // Only drop buffered progress deltas for a specific run when its durable `run`
                        // event arrives, or for the chat on `reset`. Non-run events (e.g. `conversation-read`,
                        // `conversation-title`, `session-evidences`, `session-runtime`) must not wipe active deltas.
                        if evType == "reset" {
                            if !st.progressByKey.isEmpty {
                                let chatPrefix = "\(env.nodeId)|\(env.chatId)|"
                                for pKey in Array(st.progressByKey.keys) where pKey.hasPrefix(chatPrefix) {
                                    st.progressByKey.removeValue(forKey: pKey)
                                }
                            }
                        } else if let durableRunId = env.event.run?.id, !durableRunId.isEmpty {
                            let runPrefix = "\(env.nodeId)|\(env.chatId)|\(durableRunId)|"
                            for pKey in Array(st.progressByKey.keys) where pKey.hasPrefix(runPrefix) {
                                st.progressByKey.removeValue(forKey: pKey)
                            }
                        }
                        st.chatEnvelopes.append(env)
                        if isUrgent { return false }
                        if st.chatScheduled { return false }
                        st.chatScheduled = true
                        return true
                    }
                    if isUrgent {
                        flushChatEvents()
                    } else if shouldSchedule {
                        Task.detached(priority: .userInitiated) {
                            try? await Task.sleep(nanoseconds: 45_000_000)
                            flushChatEvents()
                        }
                    }
                case "unpaired":
                    let removed = ev.payload.isEmpty ? nil : ev.payload
                    await weakStore?.reloadAfterUnpair(removed: removed)
                default:
                    break
                }
            }
        }
    }

    private func applyReadEventInPlace(
        deviceId: String,
        sessionId: String,
        readSequence: Int64?,
        readAt: Int64?,
        manualUnreadSequence: Int64?,
        readAheadChanged: Bool
    ) {
        guard !deviceId.isEmpty, !sessionId.isEmpty else { return }
        let key = "\(deviceId):\(sessionId)"
        let nextRead = readSequence ?? 0
        let nextManual = manualUnreadSequence ?? 0
        let normalizedManual: Int64? = nextManual > 0 ? nextManual : nil

        realtimeSessionMutationSeq &+= 1
        var mut = realtimeSessionMutationsByKey[key] ?? RealtimeSessionMutation()
        mut.generation = realtimeSessionMutationSeq
        if nextRead > (mut.readSequence ?? 0) { mut.readSequence = nextRead }
        if let nextReadAt = readAt, nextReadAt > (mut.readAt ?? 0) { mut.readAt = nextReadAt }
        mut.manualUnreadSequence = normalizedManual
        mut.hasManualUnreadUpdate = true
        if nextManual > 0 {
            mut.clearedSequence = nil
            mut.hasClearedUpdate = true
        }
        realtimeSessionMutationsByKey[key] = mut

        var manualClearsChanged = false
        if nextManual == 0 {
            if localManualUnreadClears.removeValue(forKey: key) != nil {
                manualClearsChanged = true
            }
        } else if pendingReadSyncByDevice[deviceId]?[sessionId] == nil {
            if localManualUnreadClears.removeValue(forKey: key) != nil {
                manualClearsChanged = true
            }
        }
        if manualClearsChanged {
            db.saveKV(localManualUnreadClears, forKey: "manual_unread_clears")
        }

        guard var records = indexByDevice[deviceId],
              let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) else {
            scheduleTargetedIndexSync(deviceId: deviceId)
            return
        }
        var updated = records[idx]
        if nextRead > (updated.readSequence ?? 0) {
            updated.readSequence = nextRead
        }
        if let nextReadAt = readAt, nextReadAt > (updated.readAt ?? 0) {
            updated.readAt = nextReadAt
        }
        if updated.manualUnreadSequence != normalizedManual {
            updated.manualUnreadSequence = normalizedManual
        }
        var localClearedChanged = false
        if nextManual > 0 {
            if (updated.clearedSequence ?? 0) != 0 {
                updated.clearedSequence = nil
            }
            if pendingClearSyncByDevice[deviceId]?[sessionId] == nil {
                if localClearedCursors.removeValue(forKey: key) != nil {
                    localClearedChanged = true
                }
                if localClearedRestoreBase.removeValue(forKey: key) != nil {
                    localClearedChanged = true
                }
            }
        }
        let recordChanged = updated != records[idx]
        if recordChanged {
            records[idx] = updated
            indexByDevice[deviceId] = records
            db.upsertRecords(scope: "index:\(deviceId)", records: [updated])
        }
        if localClearedChanged {
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
        }
        if recordChanged || localClearedChanged || manualClearsChanged {
            invalidateDerivedProjections(deviceId: deviceId)
            syncAppIconBadge()
        }
        if readAheadChanged {
            scheduleTargetedIndexSync(deviceId: deviceId)
        }
    }

    private func applyClearedSequenceInPlace(deviceId: String, sessionId: String, clearedSequence: Int64) {
        let key = "\(deviceId):\(sessionId)"
        realtimeSessionMutationSeq &+= 1
        var mut = realtimeSessionMutationsByKey[key] ?? RealtimeSessionMutation()
        mut.generation = realtimeSessionMutationSeq
        mut.clearedSequence = clearedSequence > 0 ? clearedSequence : nil
        mut.hasClearedUpdate = true
        realtimeSessionMutationsByKey[key] = mut

        var changed = false
        var localChanged = false

        if clearedSequence > 0 {
            var recordedCleared: Int64?
            if var records = indexByDevice[deviceId],
               let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) {
                let current = records[idx].clearedSequence ?? 0
                if current < clearedSequence {
                    records[idx].clearedSequence = clearedSequence
                    indexByDevice[deviceId] = records
                    db.upsertRecords(scope: "index:\(deviceId)", records: [records[idx]])
                    changed = true
                    recordedCleared = clearedSequence
                } else {
                    recordedCleared = current
                }
            }
            if let local = localClearedCursors[key],
               let recordedCleared,
               pendingClearSyncByDevice[deviceId]?[sessionId] == nil {
                if local == 0 {
                    let base = localClearedRestoreBase[key] ?? 0
                    if recordedCleared > base {
                        localClearedCursors.removeValue(forKey: key)
                        localClearedRestoreBase.removeValue(forKey: key)
                        localChanged = true
                    }
                } else if recordedCleared >= local {
                    localClearedCursors.removeValue(forKey: key)
                    localClearedRestoreBase.removeValue(forKey: key)
                    localChanged = true
                }
            }
        } else {
            if pendingClearSyncByDevice[deviceId]?[sessionId] == nil {
                if localClearedCursors.removeValue(forKey: key) != nil {
                    localChanged = true
                }
                if localClearedRestoreBase.removeValue(forKey: key) != nil {
                    localChanged = true
                }
            }
            if var records = indexByDevice[deviceId],
               let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }),
               (records[idx].clearedSequence ?? 0) != 0 {
                records[idx].clearedSequence = nil
                indexByDevice[deviceId] = records
                db.upsertRecords(scope: "index:\(deviceId)", records: [records[idx]])
                changed = true
            }
        }

        if localChanged {
            db.saveKV(localClearedCursors, forKey: "cleared_cursors")
            db.saveKV(localClearedRestoreBase, forKey: "cleared_restore_base")
            changed = true
        }
        if changed {
            invalidateDerivedProjections(deviceId: deviceId)
        }
    }

    private func isKnownRunningUnchanged(deviceId: String, chatId: String?, runId: String?, signal: PeerSignalEvent) -> Bool {
        guard let runId, !runId.isEmpty,
              signal.runStatus == "running",
              signal.runWaiting != true else {
            return false
        }
        if let active = liveRunsByDevice[deviceId]?.first(where: { $0.id == runId }) {
            let sameStatus = active.status == "running"
            let sameWaiting = !(active.waitingOn?.isEmpty == false) && (active.pendingCount ?? 0) == 0
            let sameCanPause = signal.runCanPause == nil || (active.canPause ?? false) == signal.runCanPause
            if sameStatus && sameWaiting && sameCanPause && active.modelQueuePosition == signal.runModelQueuePosition {
                return true
            }
        }
        if let chatId, !chatId.isEmpty {
            let cKey = resolvedChatKey(deviceId: deviceId, chatId: chatId)
            if let rec = chatRecordsByKey[cKey]?.first(where: { $0.kind == "run" && $0.id == runId }) {
                let sameStatus = rec.status == "running"
                let sameWaiting = !(rec.waitingOn?.isEmpty == false) && (rec.pendingCount ?? 0) == 0
                let sameCanPause = signal.runCanPause == nil || (rec.canPause ?? false) == signal.runCanPause
                if sameStatus && sameWaiting && sameCanPause && rec.modelQueuePosition == signal.runModelQueuePosition {
                    return true
                }
            }
        }
        return false
    }

    private func handleNodeSignal(_ signal: PeerSignalEvent) {
        let type = signal.type ?? ""
        if Self.worksOnlyEventTypes.contains(type) {
            return
        }
        if type == "conversation-read",
           let nodeId = signal.nodeId, !nodeId.isEmpty {
            if let sessionId = signal.sessionId, !sessionId.isEmpty {
                applyReadEventInPlace(
                    deviceId: nodeId,
                    sessionId: sessionId,
                    readSequence: signal.readSequence,
                    readAt: signal.readAt,
                    manualUnreadSequence: signal.manualUnreadSequence,
                    readAheadChanged: signal.readAheadChanged == true
                )
            } else {
                scheduleTargetedIndexSync(deviceId: nodeId)
            }
            return
        }
        if type == "conversation-cleared",
           let nodeId = signal.nodeId, !nodeId.isEmpty {
            if let sessionId = signal.sessionId, !sessionId.isEmpty {
                applyClearedSequenceInPlace(
                    deviceId: nodeId,
                    sessionId: sessionId,
                    clearedSequence: signal.clearedSequence ?? 0
                )
            }
            scheduleTargetedIndexSync(deviceId: nodeId)
            return
        }
        if type == "session-runtime" {
            // Mobile does not render SessionRuntime (context meter / prompt cache);
            // ignore runtime telemetry so it never preempts streaming overview throttling.
            return
        }
        if type == "reset" || type == "peer-visibility" {
            scheduleCoalescedRefresh()
            return
        }
        if type == "sync" {
            onWorksRefreshRequested?(false)
            if let nodeId = signal.nodeId, !nodeId.isEmpty {
                scheduleTargetedIndexSync(deviceId: nodeId)
            } else {
                scheduleCoalescedRefresh()
            }
            return
        }
        if type == "script-decision" {
            Task { @MainActor [weak self] in
                await self?.refreshScriptDecisions()
            }
            return
        }
        if type == "starred-models" {
            if let nodeId = signal.nodeId, !nodeId.isEmpty {
                let targetAgentId: String = {
                    if let activeKey = activeChatKey,
                       let parsed = parseChatKey(activeKey),
                       parsed.deviceId == nodeId,
                       let aid = agentIdForChat(deviceId: nodeId, chatId: parsed.chatId), !aid.isEmpty {
                        return aid
                    }
                    if let agentKey = activeAgentTopicsKey,
                       let colon = agentKey.firstIndex(of: ":"),
                       String(agentKey[..<colon]) == nodeId {
                        return String(agentKey[agentKey.index(after: colon)...])
                    }
                    return (indexByDevice[nodeId] ?? []).first(where: { $0.kind == "agent" && $0.archived != true })?.id ?? ""
                }()
                Task { @MainActor [weak self] in
                    await self?.loadComposerMeta(deviceId: nodeId, agentId: targetAgentId)
                }
            }
            return
        }
        if type == "delegations" {
            var scheduledActiveKey: String? = nil
            if let nodeId = signal.nodeId, !nodeId.isEmpty,
               let activeKey = activeChatKey,
               let parsed = parseChatKey(activeKey),
               parsed.deviceId == nodeId,
               (signal.chatId?.isEmpty ?? true) || signal.chatId == parsed.chatId {
                scheduledActiveKey = activeKey
                scheduleChatDelegationsRefresh(
                    deviceId: parsed.deviceId,
                    chatId: parsed.chatId,
                    isPrivate: parsed.isPrivate
                )
            }
            refreshMasterChatDelegationsIfNeeded(excludingChatKey: scheduledActiveKey)
            return
        }
        if type == "agents" || type == "projects" {
            if let nodeId = signal.nodeId, !nodeId.isEmpty {
                scheduleTargetedIndexSync(deviceId: nodeId)
                if type == "agents",
                   let activeKey = activeChatKey,
                   let parsed = parseChatKey(activeKey),
                   parsed.deviceId == nodeId,
                   let aid = agentIdForChat(deviceId: nodeId, chatId: parsed.chatId), !aid.isEmpty {
                    Task { @MainActor [weak self] in
                        await self?.loadComposerMeta(deviceId: nodeId, agentId: aid, chatId: parsed.chatId)
                    }
                }
            } else {
                scheduleCoalescedRefresh()
            }
            return
        }
        if type == "provider-usage" {
            if let nodeId = signal.nodeId, !nodeId.isEmpty {
                usageLastFetchedAt.removeValue(forKey: nodeId)
                Task { @MainActor [weak self] in
                    await self?.loadUsageOverview(deviceId: nodeId, force: false)
                }
            }
            return
        }
        if type == "script-notification", let notice = signal.scriptNotification {
            handleScriptNotification(
                deviceId: signal.nodeId,
                chatId: signal.chatId,
                sessionId: signal.sessionId,
                conversation: signal.conversation,
                notice: notice
            )
            return
        }
        guard let nodeId = signal.nodeId, !nodeId.isEmpty else {
            scheduleCoalescedRefresh()
            return
        }

        let watchedByChatStream = activeWatchedChatTarget?.deviceId == nodeId
            && !(signal.chatId?.isEmpty ?? true)
            && activeWatchedChatTarget?.chatId == signal.chatId
        let isSteadyRunningCheckpoint = (type == "run" || type == "run-updated" || type == "item")
            && isKnownRunningUnchanged(deviceId: nodeId, chatId: signal.chatId, runId: signal.runId, signal: signal)

        if isSteadyRunningCheckpoint {
            // Avoid hammering GET /overview?progress=1 + SQLite + full projection rebuilds
            // on every 2s checkpoint and tool call during active streaming:
            // - For the actively watched chat, chat_event + run_progress already carry live truth.
            // - For background chats, throttle overview syncs gently to 2.5s.
            if !watchedByChatStream {
                scheduleTargetedIndexSync(deviceId: nodeId, delayNs: 2_500_000_000)
            }
        } else {
            scheduleTargetedIndexSync(deviceId: nodeId)
        }

        if let agentKey = activeAgentTopicsKey,
           activeTopicId == nil,
           let colon = agentKey.firstIndex(of: ":"),
           String(agentKey[..<colon]) == nodeId {
            let agId = String(agentKey[agentKey.index(after: colon)...])
            let matchesAgent: Bool
            if let sigChatId = signal.chatId, !sigChatId.isEmpty,
               let chatAgentId = agentIdForChat(deviceId: nodeId, chatId: sigChatId) {
                matchesAgent = (chatAgentId == agId)
            } else {
                matchesAgent = true
            }
            if matchesAgent && !(isSteadyRunningCheckpoint && watchedByChatStream) {
                scheduleTargetedAgentTopicsRefresh(deviceId: nodeId, agentId: agId)
            }
        }
        if let activeKey = activeChatKey,
           let parsed = parseChatKey(activeKey),
           parsed.deviceId == nodeId {
            let matchesChat = (signal.chatId?.isEmpty ?? true) || signal.chatId == parsed.chatId
            let watchedActive = activeWatchedChatTarget?.deviceId == nodeId
                && activeWatchedChatTarget?.chatId == parsed.chatId
            if matchesChat && !watchedActive {
                scheduleTargetedChatRefresh(chatKey: activeKey, topicId: activeTopicId)
            }
        }
    }

    private func resolvedChatKey(deviceId: String, chatId: String) -> String {
        if let activeKey = activeChatKey,
           let parsed = parseChatKey(activeKey),
           parsed.deviceId == deviceId,
           parsed.chatId == chatId {
            return activeKey
        }
        let privKey = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: true)
        if chatRecordsByKey[privKey] != nil {
            return privKey
        }
        return chatKey(deviceId: deviceId, chatId: chatId, isPrivate: false)
    }

    private func applyLiveProgressBatch(_ batch: [PeerLiveProgressEnvelope]) {
        guard !batch.isEmpty else { return }
        var structuralDirty: [String: Set<String>] = [:]
        var structuralFullChat = Set<String>()
        var activityNotified = Set<String>()

        // Group envelopes by resolved chat key so each chat's record array is
        // mutated at most once per 80ms batch instead of copying per envelope.
        var groupedOrder: [String] = []
        var groupedByChatKey: [String: [PeerLiveProgressEnvelope]] = [:]
        groupedByChatKey.reserveCapacity(min(batch.count, 4))
        for env in batch {
            guard env.event.runId != nil, env.event.progress != nil else { continue }
            let cKey = resolvedChatKey(deviceId: env.nodeId, chatId: env.chatId)
            if groupedByChatKey[cKey] == nil {
                groupedOrder.append(cKey)
            }
            groupedByChatKey[cKey, default: []].append(env)
        }

        struct AppliedItemDelta {
            let env: PeerLiveProgressEnvelope
            let runId: String
            let itemId: String
            let kind: String
            let becameVisible: Bool
            let sessionId: String?
            let nextText: String
        }

        for cKey in groupedOrder {
            guard let group = groupedByChatKey[cKey], !group.isEmpty else { continue }
            let appliedDeltas: [AppliedItemDelta] = mutateChatRecords(forKey: cKey) { records in
                var deltas: [AppliedItemDelta] = []
                deltas.reserveCapacity(group.count)
                for env in group {
                    guard let runId = env.event.runId, let patch = env.event.progress else { continue }
                    let revKey = "\(cKey)|\(runId)|\(patch.id)"
                    let rev = patch.rev ?? 0
                    let prevRev = latestProgressRevByKey[revKey] ?? 0
                    if rev > 0 && rev < prevRev {
                        continue
                    }
                    guard let rIdx = records.firstIndex(where: { $0.kind == "run" && $0.id == runId && $0.status == "running" }),
                          let iIdx = records[rIdx].items?.firstIndex(where: { $0.id == patch.id && $0.kind == patch.kind && $0.status == "running" }) else {
                        continue
                    }
                    let currentText = records[rIdx].items![iIdx].text ?? ""
                    let nextText: String
                    if let fullText = patch.text, !fullText.isEmpty {
                        if rev == 0 && fullText.utf8.count < currentText.utf8.count {
                            continue
                        }
                        nextText = fullText
                    } else if let delta = patch.delta, !delta.isEmpty {
                        let offset = patch.offset ?? 0
                        guard offset >= 0,
                              let splitIdx = currentText.utf16.index(
                                  currentText.utf16.startIndex,
                                  offsetBy: offset,
                                  limitedBy: currentText.utf16.endIndex
                              ),
                              let prefix = String(currentText.utf16[..<splitIdx]) else {
                            continue
                        }
                        nextText = prefix + delta
                        if rev == 0 && nextText.utf8.count < currentText.utf8.count {
                            continue
                        }
                    } else {
                        let base = patch.base ?? ""
                        let append = patch.append ?? ""
                        nextText = base + append
                        guard currentText.hasPrefix(base),
                              nextText.hasPrefix(currentText) else {
                            continue
                        }
                    }
                    if rev > 0 {
                        if latestProgressRevByKey.count > 256 {
                            latestProgressRevByKey.removeAll(keepingCapacity: true)
                        }
                        latestProgressRevByKey[revKey] = rev
                    }
                    if nextText.utf8.count == currentText.utf8.count && nextText == currentText {
                        continue
                    }
                    let wasVisible = currentText.hasNonWhitespace
                    let isNowVisible = nextText.hasNonWhitespace
                    records[rIdx].items![iIdx].text = nextText
                    deltas.append(AppliedItemDelta(
                        env: env,
                        runId: runId,
                        itemId: patch.id,
                        kind: patch.kind,
                        becameVisible: !wasVisible && isNowVisible,
                        sessionId: records[rIdx].sessionId,
                        nextText: nextText
                    ))
                }
                return deltas
            } ?? []

            for delta in appliedDeltas {
                updateLiveItemTextIfPresent(runId: delta.runId, itemId: delta.itemId, text: delta.nextText)
                if delta.kind == "text", let sid = delta.sessionId, !sid.isEmpty, delta.nextText.hasNonWhitespace {
                    updateLiveTopicPreview(
                        deviceId: delta.env.nodeId,
                        sessionId: sid,
                        itemKey: "a:\(delta.runId):\(delta.itemId)",
                        rawText: delta.nextText,
                        isUser: false
                    )
                }

                if delta.becameVisible {
                    if let sid = delta.sessionId, !sid.isEmpty {
                        structuralDirty[cKey, default: []].insert(sid)
                    } else {
                        structuralFullChat.insert(cKey)
                    }
                } else {
                    timelineSnapshotTextDirtyKeys.insert(cKey)
                    let activityKey = "\(cKey)|\(delta.sessionId ?? "")"
                    if activityNotified.insert(activityKey).inserted {
                        notifyLiveTextActivity(chatKey: cKey, sessionId: delta.sessionId)
                    }
                }
            }
        }

        for cKey in structuralFullChat {
            invalidateChatCache(forKey: cKey)
        }
        for (cKey, sessionIds) in structuralDirty where !structuralFullChat.contains(cKey) {
            for sid in sessionIds {
                invalidateChatCache(forKey: cKey, sessionId: sid)
            }
        }
    }

    private func handleChatStreamEnvelope(_ env: PeerChatStreamEnvelope) {
        let ev = env.event
        let cKey = resolvedChatKey(deviceId: env.nodeId, chatId: env.chatId)
        let isPrivate = parseChatKey(cKey)?.isPrivate ?? false
        let evType = ev.type ?? ""

        // Detect Host DB epoch reset immediately and trigger clean authoritative re-sync.
        if let evEpoch = ev.epoch, !evEpoch.isEmpty,
           let knownEpoch = syncCursorByDevice[env.nodeId]?.epoch, !knownEpoch.isEmpty,
           evEpoch != knownEpoch {
            scheduleTargetedIndexSync(deviceId: env.nodeId)
            let isActiveChat = (cKey == activeChatKey)
            if isActiveChat, let tid = activeTopicId {
                mainChatNeedsRefreshByKey.insert(cKey)
                scheduleTargetedChatRefresh(chatKey: cKey, topicId: tid)
            } else {
                scheduleTargetedChatRefresh(chatKey: cKey, topicId: nil)
            }
            return
        }

        if evType == "session-runtime" {
            return
        }
        if evType == "reset" || evType == "queue" || evType == "queued" || evType == "comparison" || evType == "topic-created" || evType == "session-context-reset" {
            if evType == "topic-created", let conv = ev.conversation {
                let rec = conv.record
                let diff = mergeRecordsDiff(existing: chatRecordsByKey[cKey] ?? [], incoming: [rec])
                if !diff.changed.isEmpty {
                    chatRecordsByKey[cKey] = diff.merged
                    db.upsertRecords(scope: "chat:\(cKey)", records: diff.changed)
                }
                let idxUpdated = reconcileConversationRecordsToIndexAndLiveOverlay(
                    deviceId: env.nodeId,
                    chatId: env.chatId,
                    isPrivate: isPrivate,
                    from: [rec],
                    allowInsertingMissingSessions: true,
                    chatKey: cKey,
                    rebuildProjections: false
                )
                let pendingRetired = reconcilePendingSends(
                    deviceId: env.nodeId,
                    chatId: env.chatId,
                    isPrivate: isPrivate,
                    rebuildFeed: false
                )
                if idxUpdated || pendingRetired {
                    invalidateDeviceProjections(
                        deviceId: env.nodeId,
                        invalidateTimelines: false,
                        bumpDeviceSignal: true,
                        affectedChatIds: nil,
                        agentsChanged: false,
                        rebuildFeed: true
                    )
                    if idxUpdated {
                        updateLiveActivity()
                    }
                }
                if !diff.changed.isEmpty {
                    invalidateChatCache(forKey: cKey)
                }
            }
            if evType == "topic-created" || evType == "session-context-reset" {
                scheduleTargetedIndexSync(deviceId: env.nodeId)
            }
            let isActiveChat = (cKey == activeChatKey)
            let viewingTopic = isActiveChat ? activeTopicId : nil
            if evType == "topic-created" || evType == "comparison" {
                if viewingTopic != nil {
                    mainChatNeedsRefreshByKey.insert(cKey)
                } else {
                    scheduleTargetedChatRefresh(chatKey: cKey, topicId: nil)
                }
            } else if evType == "reset" {
                if let tid = viewingTopic {
                    mainChatNeedsRefreshByKey.insert(cKey)
                    scheduleTargetedChatRefresh(chatKey: cKey, topicId: tid)
                } else {
                    scheduleTargetedChatRefresh(chatKey: cKey, topicId: nil)
                }
            } else if let sid = ev.sessionId, !sid.isEmpty {
                let isTopic = (viewingTopic == sid) || (sessionRecord(deviceId: env.nodeId, sessionId: sid)?.type == "topic")
                if isTopic {
                    scheduleTargetedChatRefresh(chatKey: cKey, topicId: sid)
                } else {
                    if viewingTopic != nil {
                        mainChatNeedsRefreshByKey.insert(cKey)
                    }
                    scheduleTargetedChatRefresh(chatKey: cKey, topicId: nil)
                }
            } else if let tid = viewingTopic {
                mainChatNeedsRefreshByKey.insert(cKey)
                scheduleTargetedChatRefresh(chatKey: cKey, topicId: tid)
            } else {
                scheduleTargetedChatRefresh(chatKey: cKey, topicId: nil)
            }
            return
        }
        if evType == "conversation-read",
           let sid = ev.sessionId, !sid.isEmpty {
            applyReadEventInPlace(
                deviceId: env.nodeId,
                sessionId: sid,
                readSequence: ev.readSequence,
                readAt: ev.readAt,
                manualUnreadSequence: ev.manualUnreadSequence,
                readAheadChanged: ev.readAheadChanged == true
            )
            return
        }
        if evType == "script-notification", let notice = ev.scriptNotification {
            let conv = ev.conversation.map {
                PeerSignalConversation(id: $0.id, chatId: $0.chatId, agentId: $0.agentId, kind: $0.kind, title: $0.title)
            }
            handleScriptNotification(
                deviceId: env.nodeId,
                chatId: ev.chatId ?? env.chatId,
                sessionId: ev.sessionId,
                conversation: conv,
                notice: notice
            )
            return
        }
        if evType == "conversation-cleared" {
            if let sid = ev.sessionId, !sid.isEmpty {
                applyClearedSequenceInPlace(
                    deviceId: env.nodeId,
                    sessionId: sid,
                    clearedSequence: ev.clearedSequence ?? 0
                )
            }
            scheduleTargetedIndexSync(deviceId: env.nodeId)
            return
        }

        var incoming: [ArchiveRecord] = []
        var needsAuthoritativeResync = false
        var handledSessionEvidencesInPlace = false
        if let run = ev.run {
            incoming.append(run.record)
            if run.superseded == true || isTerminalRunStatus(run.status) {
                needsAuthoritativeResync = true
            }
        }
        if let req = ev.request {
            let rec = req.record
            incoming.append(rec)
            applyOverviewRequestUpdate(deviceId: env.nodeId, record: rec)
            scheduleTargetedIndexSync(deviceId: env.nodeId)
        }
        if let conv = ev.conversation {
            if evType == "session-evidences" {
                applySessionEvidencesInPlace(deviceId: env.nodeId, chatId: env.chatId, isPrivate: isPrivate, sessionId: conv.id, evidences: conv.evidences ?? [])
                scheduleTargetedIndexSync(deviceId: env.nodeId)
                handledSessionEvidencesInPlace = true
            } else {
                incoming.append(conv.record)
            }
        }

        if !incoming.isEmpty {
            chatRefreshGeneration[cKey, default: 0] &+= 1

            // Fast path: 2s streaming checkpoint where ONLY `updatedAt` and non-empty running
            // `text`/`reasoning` items grew. Skip full snapshot rebuild & UICollectionView reconfigure
            // unless there is an active optimistic send for this chat awaiting reconciliation.
            if incoming.count == 1,
               ev.request == nil,
               ev.conversation == nil,
               let nextRun = incoming.first,
               nextRun.kind == "run",
               nextRun.status == "running",
               nextRun.superseded != true,
               !hasPendingSends(forDevice: env.nodeId, chatId: env.chatId, isPrivate: isPrivate) {
                let fastResult: (run: ArchiveRecord, diffs: [(itemId: String, kind: String, text: String)])? = mutateChatRecords(forKey: cKey) { records -> (run: ArchiveRecord, diffs: [(itemId: String, kind: String, text: String)])? in
                    guard let rIdx = records.firstIndex(where: { $0.kind == "run" && $0.id == nextRun.id }) else {
                        return nil
                    }
                    let prev = records[rIdx]
                    let effectiveRun = nextRun.preservingLongerStreamingText(from: prev)
                    if prev == effectiveRun {
                        return (effectiveRun, [])
                    }
                    guard !shouldPreserveExistingRecord(existing: prev, incoming: effectiveRun, fromCache: false, isOlderPage: false),
                          let diffs = effectiveRun.runningTextOnlyDiff(from: prev) else {
                        return nil
                    }
                    records[rIdx] = effectiveRun
                    return (effectiveRun, diffs)
                } ?? nil
                if let fastResult {
                    if !fastResult.diffs.isEmpty {
                        for d in fastResult.diffs {
                            updateLiveItemTextIfPresent(runId: nextRun.id, itemId: d.itemId, text: d.text)
                            if d.kind == "text", let sid = nextRun.sessionId, !sid.isEmpty {
                                updateLiveTopicPreview(
                                    deviceId: env.nodeId,
                                    sessionId: sid,
                                    itemKey: "a:\(nextRun.id):\(d.itemId)",
                                    rawText: d.text,
                                    isUser: false
                                )
                            }
                        }
                        timelineSnapshotTextDirtyKeys.insert(cKey)
                        db.upsertStreamingRecords(scope: "chat:\(cKey)", records: [fastResult.run])
                        notifyLiveTextActivity(chatKey: cKey, sessionId: nextRun.sessionId)
                    }
                    return
                }

                // Second fast path: when a background topic / delegated sub-session inside the
                // same chat only updates internal non-visible tool/reasoning/plan steps while
                // keeping status, error, selection, and visible text/user/question items identical,
                // persist the run and notify only that topic's session signal so the parent main
                // session (`ChatDetailView`) never rebuilds its timeline or reconfigures cells.
                if let sid = nextRun.sessionId,
                   !sid.isEmpty,
                   sessionRecord(deviceId: env.nodeId, sessionId: sid)?.type == "topic" {
                    let topicStepOnlyRun: ArchiveRecord? = mutateChatRecords(forKey: cKey) { records -> ArchiveRecord? in
                        guard let rIdx = records.firstIndex(where: { $0.kind == "run" && $0.id == nextRun.id }) else {
                            return nil
                        }
                        let prev = records[rIdx]
                        let effectiveRun = nextRun.preservingLongerStreamingText(from: prev)
                        guard !shouldPreserveExistingRecord(existing: prev, incoming: effectiveRun, fromCache: false, isOlderPage: false),
                              effectiveRun.isTopicInternalStepOnlyUpdate(from: prev) else {
                            return nil
                        }
                        records[rIdx] = effectiveRun
                        return effectiveRun
                    } ?? nil
                    if let updatedRun = topicStepOnlyRun {
                        syncLiveItemTextBoxes(for: updatedRun)
                        timelineSnapshotTextDirtyKeys.insert(cKey)
                        db.upsertStreamingRecords(scope: "chat:\(cKey)", records: [updatedRun])
                        sessionSignalsByKey["\(cKey)|\(sid)"]?.bump()
                        return
                    }
                }
            }

            let diff = mergeRecordsDiff(existing: chatRecordsByKey[cKey] ?? [], incoming: incoming)
            let prunedQueued = pruneStaleQueuedRuns(deviceId: env.nodeId, chatKey: cKey, from: incoming)
            var indexUpdated = false
            if !diff.changed.isEmpty {
                chatRecordsByKey[cKey] = diff.merged
                let allActiveRuns = diff.changed.allSatisfy {
                    $0.kind == "run" && ($0.status == "running" || $0.status == "starting") && $0.superseded != true
                }
                if allActiveRuns {
                    db.upsertStreamingRecords(scope: "chat:\(cKey)", records: diff.changed)
                } else {
                    db.upsertRecords(scope: "chat:\(cKey)", records: diff.changed)
                }
                for rec in diff.changed where rec.kind == "run" {
                    syncLiveItemTextBoxes(for: rec)
                    if isTerminalRunStatus(rec.status) || rec.superseded == true, let sid = rec.sessionId, !sid.isEmpty {
                        clearLiveTopicPreview(deviceId: env.nodeId, sessionId: sid)
                    }
                }
                indexUpdated = reconcileConversationRecordsToIndexAndLiveOverlay(
                    deviceId: env.nodeId,
                    chatId: env.chatId,
                    isPrivate: isPrivate,
                    from: diff.changed,
                    allowInsertingMissingSessions: ev.conversation != nil,
                    chatKey: cKey,
                    rebuildProjections: false
                )
            }
            if !diff.changed.isEmpty || prunedQueued {
                let pendingRetired = reconcilePendingSends(
                    deviceId: env.nodeId,
                    chatId: env.chatId,
                    isPrivate: isPrivate,
                    rebuildFeed: false
                )
                if indexUpdated || pendingRetired || prunedQueued {
                    invalidateDeviceProjections(
                        deviceId: env.nodeId,
                        invalidateTimelines: false,
                        bumpDeviceSignal: true,
                        affectedChatIds: nil,
                        agentsChanged: false,
                        rebuildFeed: true
                    )
                    if indexUpdated {
                        updateLiveActivity()
                    }
                }
                let scopedSessionId: String? = {
                    guard !prunedQueued, ev.request == nil, ev.conversation == nil, diff.changed.count == 1,
                          let only = diff.changed.first, only.kind == "run",
                          let sid = only.sessionId, !sid.isEmpty else {
                        return nil
                    }
                    return sid
                }()
                invalidateChatCache(forKey: cKey, sessionId: scopedSessionId)
            }
        }

        if needsAuthoritativeResync {
            let eventSessionId = ev.run?.sessionId ?? ev.request?.sessionId ?? ev.conversation?.id ?? ev.sessionId
            let targetTopicId: String? = {
                if let sid = eventSessionId, !sid.isEmpty {
                    if (cKey == activeChatKey && activeTopicId == sid)
                        || ev.conversation?.kind == "topic"
                        || sessionRecord(deviceId: env.nodeId, sessionId: sid)?.type == "topic" {
                        return sid
                    }
                    return nil
                }
                return (cKey == activeChatKey) ? activeTopicId : nil
            }()
            if targetTopicId == nil, cKey == activeChatKey, activeTopicId != nil {
                mainChatNeedsRefreshByKey.insert(cKey)
            }
            scheduleTargetedChatRefresh(chatKey: cKey, topicId: targetTopicId)
            scheduleTargetedIndexSync(deviceId: env.nodeId)
        } else if incoming.isEmpty && !handledSessionEvidencesInPlace && !evType.isEmpty {
            let targetTopicId: String? = {
                if let sid = ev.sessionId, !sid.isEmpty {
                    if (cKey == activeChatKey && activeTopicId == sid)
                        || sessionRecord(deviceId: env.nodeId, sessionId: sid)?.type == "topic" {
                        return sid
                    }
                    return nil
                }
                return (cKey == activeChatKey) ? activeTopicId : nil
            }()
            if targetTopicId == nil, cKey == activeChatKey, activeTopicId != nil {
                mainChatNeedsRefreshByKey.insert(cKey)
            }
            scheduleTargetedChatRefresh(chatKey: cKey, topicId: targetTopicId)
        }
    }

    @discardableResult
    private func pruneStaleQueuedRuns(deviceId: String, chatKey cKey: String, from incoming: [ArchiveRecord]) -> Bool {
        var staleRunIds = Set<String>()
        var hintedSessionIds = Set<String>()
        for rec in incoming where rec.kind == "run" {
            if rec.superseded == true || rec.status != "queued" {
                staleRunIds.insert(rec.id)
                if let sid = rec.sessionId, !sid.isEmpty {
                    hintedSessionIds.insert(sid)
                }
            }
            if rec.superseded != true, let items = rec.items {
                for item in items where item.kind == "user" && !item.id.isEmpty {
                    staleRunIds.insert(item.id)
                    if let sid = rec.sessionId, !sid.isEmpty {
                        hintedSessionIds.insert(sid)
                    }
                }
            }
        }
        guard !staleRunIds.isEmpty else { return false }

        var changed = false
        if var chatQueued = queuedRunsByChatKey[cKey] {
            let before = chatQueued.count
            chatQueued.removeAll { staleRunIds.contains($0.id) }
            if chatQueued.count != before {
                queuedRunsByChatKey[cKey] = chatQueued
                changed = true
            }
        }
        let topicPrefix = "\(cKey)|"
        let topicKeysToCheck: [String] = hintedSessionIds.isEmpty
            ? Array(queuedRunsByTopicKey.keys.filter { $0.hasPrefix(topicPrefix) })
            : hintedSessionIds.map { topicPageKey(chatKey: cKey, topicId: $0) }
        for tKey in topicKeysToCheck {
            guard var topicQueued = queuedRunsByTopicKey[tKey] else { continue }
            let before = topicQueued.count
            topicQueued.removeAll { staleRunIds.contains($0.id) }
            if topicQueued.count != before {
                queuedRunsByTopicKey[tKey] = topicQueued
                changed = true
            }
        }
        if var overview = overviewRunsByDevice[deviceId] {
            let before = overview.count
            overview.removeAll { $0.status == "queued" && staleRunIds.contains($0.id) }
            if overview.count != before {
                overviewRunsByDevice[deviceId] = overview
                changed = true
            }
        }
        if var live = liveRunsByDevice[deviceId] {
            let removed = live.filter { $0.status == "queued" && staleRunIds.contains($0.id) }
            if !removed.isEmpty {
                live.removeAll { $0.status == "queued" && staleRunIds.contains($0.id) }
                liveRunsByDevice[deviceId] = live
                for r in removed {
                    recordLocalLiveRunMutation(deviceId: deviceId, runId: r.id, run: nil)
                }
                attentionStateVersion &+= 1
                changed = true
            }
        }
        return changed
    }

    func scheduleTargetedIndexSync(deviceId: String, delayNs: UInt64 = 220_000_000) {
        guard isPaired, !deviceId.isEmpty, let sPath = spacePath else { return }
        // If a throttled streaming sync (>220ms) is requested while a task is already scheduled,
        // let the existing task fire instead of starving it; urgent (<=220ms) calls preempt slow ones.
        if delayNs > 220_000_000, targetedIndexSyncTaskByDevice[deviceId] != nil {
            return
        }
        targetedIndexSyncTaskByDevice[deviceId]?.cancel()
        let revision = workspaceRevision
        targetedIndexSyncTaskByDevice[deviceId] = Task { [weak self] in
            try? await Task.sleep(nanoseconds: delayNs)
            guard !Task.isCancelled, let self, self.isPaired, self.workspaceRevision == revision else { return }
            self.targetedIndexSyncTaskByDevice.removeValue(forKey: deviceId)
            let result = await self.syncDeviceIndex(deviceId: deviceId, spacePath: sPath)
            guard !Task.isCancelled, self.workspaceRevision == revision else { return }
            if result.changed {
                let affectsTimelines = result.indexChanged || result.overlayChanged || (result.affectedChatIds?.isEmpty == false)
                self.invalidateDeviceProjections(
                    deviceId: deviceId,
                    invalidateTimelines: affectsTimelines,
                    bumpDeviceSignal: result.indexChanged || result.overlayChanged,
                    affectedChatIds: result.affectedChatIds,
                    agentsChanged: result.agentsChanged,
                    rebuildFeed: result.feedNeedsRebuild
                )
                if result.liveActivityRelevant {
                    self.updateLiveActivity()
                }
            }
        }
    }

    private func scheduleTargetedChatRefresh(chatKey key: String, topicId: String?) {
        guard isPaired, let sPath = spacePath, let parsed = parseChatKey(key) else { return }
        let taskKey = "\(key)|\(topicId ?? "")"
        targetedChatRefreshTaskByKey[taskKey]?.cancel()
        let revision = workspaceRevision
        targetedChatRefreshTaskByKey[taskKey] = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 120_000_000)
            guard !Task.isCancelled, let self, self.isPaired, self.workspaceRevision == revision else { return }
            self.targetedChatRefreshTaskByKey.removeValue(forKey: taskKey)
            if let tid = topicId, !tid.isEmpty {
                await self.refreshTopic(
                    deviceId: parsed.deviceId,
                    chatId: parsed.chatId,
                    isPrivate: parsed.isPrivate,
                    topicId: tid,
                    spacePath: sPath,
                    showLoading: false,
                    forceFresh: true
                )
            } else {
                await self.refreshChatByKey(key, spacePath: sPath, showLoading: false, forceFresh: true)
            }
        }
    }

    /// Coalesces rapid SSE refresh signals with a 500ms max-wait cap so sustained
    /// bursts never starve full reconciliation.
    private func scheduleCoalescedRefresh() {
        let now = Date()
        if coalescedRefreshFirstAt == nil {
            coalescedRefreshFirstAt = now
        }
        let elapsed = now.timeIntervalSince(coalescedRefreshFirstAt ?? now)
        let delayNs: UInt64 = elapsed >= 0.5 ? 0 : 180_000_000
        refreshDebounceTask?.cancel()
        refreshDebounceTask = Task { [weak self] in
            if delayNs > 0 {
                try? await Task.sleep(nanoseconds: delayNs)
            }
            guard !Task.isCancelled, let self else { return }
            self.coalescedRefreshFirstAt = nil
            await self.refreshAll(silent: true)
        }
    }

    func startPollingLoop() {
        pollTask?.cancel()
        pollTask = Task { [weak self] in
            while !Task.isCancelled {
                guard let self, self.isPaired else { break }
                // Centrifuge provides continuous real-time push + automatic (offset, epoch)
                // recovery; keep polling purely as a low-frequency safety net.
                let intervalNs: UInt64
                if self.hostDevices.isEmpty || self.hostDevices.allSatisfy({ !$0.online }) || self.hasActiveConversationLoadError {
                    intervalNs = 5_000_000_000
                } else if self.hostDevices.contains(where: { !$0.online }) {
                    intervalNs = 15_000_000_000
                } else if self.cachedTotalRunning > 0 || self.cachedTotalPending > 0 {
                    intervalNs = 30_000_000_000
                } else {
                    intervalNs = 60_000_000_000
                }
                try? await Task.sleep(nanoseconds: intervalNs)
                if Task.isCancelled { break }
                // Skip doomed network dials while local device has no network path.
                if !self.isNetworkSatisfied { continue }
                await self.refreshAll(silent: true)
            }
        }
    }

    // MARK: - Comparisons Hydration

    func comparisonKey(deviceId: String, comparisonId: String) -> String {
        "\(deviceId):\(comparisonId)"
    }

    func comparisonResults(deviceId: String, comparisonId: String) -> [ComparisonResultItem] {
        comparisonResultsByKey[comparisonKey(deviceId: deviceId, comparisonId: comparisonId)] ?? []
    }

    func isLoadingComparison(deviceId: String, comparisonId: String) -> Bool {
        loadingComparisonKeys.contains(comparisonKey(deviceId: deviceId, comparisonId: comparisonId))
    }

    func comparisonError(deviceId: String, comparisonId: String) -> String? {
        comparisonErrorByKey[comparisonKey(deviceId: deviceId, comparisonId: comparisonId)]
    }

    private func mergeComparisons(existing: [ComparisonRecord], incoming: [ComparisonRecord]) -> [ComparisonRecord] {
        guard !incoming.isEmpty else { return existing }
        var map = Dictionary(existing.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest })
        for comp in incoming {
            map[comp.id] = comp
        }
        return map.values.sorted {
            if $0.sequence != $1.sequence { return $0.sequence < $1.sequence }
            return $0.id < $1.id
        }
    }

    func loadComparisonResults(deviceId: String, comparisonId: String, silent: Bool = false) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else { return }
        let key = comparisonKey(deviceId: deviceId, comparisonId: comparisonId)
        guard !loadingComparisonKeys.contains(key) else { return }
        if !silent {
            loadingComparisonKeys.insert(key)
        }
        defer {
            if !silent {
                loadingComparisonKeys.remove(key)
            }
        }
        do {
            let resp: PeerComparisonResponse = try await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/comparisons/\(urlEncode(comparisonId))?steps=lazy"
            )
            var reqsByRun: [String: [ArchiveRecord]] = [:]
            for req in (resp.requests ?? []).map(\.record) {
                if let rid = req.runId {
                    reqsByRun[rid, default: []].append(req)
                }
            }
            let items = resp.results.map { entry -> ComparisonResultItem in
                let runRec = entry.run.record
                return ComparisonResultItem(
                    session: entry.session.record,
                    run: runRec,
                    requests: reqsByRun[runRec.id] ?? [],
                    workingCopyState: entry.workingCopyState,
                    workingCopyError: entry.workingCopyError
                )
            }
            await prewarmMarkdownNow(from: items.map(\.run), timeout: .milliseconds(200))
            if comparisonResultsByKey[key] != items {
                comparisonResultsByKey[key] = items
            }
            comparisonErrorByKey.removeValue(forKey: key)
        } catch {
            if !silent {
                comparisonErrorByKey[key] = error.localizedDescription
            }
        }
    }

    private func refreshActiveComparisons(deviceId: String, comparisons: [ComparisonRecord]) {
        for comp in comparisons {
            let key = comparisonKey(deviceId: deviceId, comparisonId: comp.id)
            let cached = comparisonResultsByKey[key]
            let needsRefresh = cached == nil || cached!.contains { item in
                let st = item.run.status
                return item.workingCopyState == "preparing" || isActiveRunStatus(st) || st == "queued" || st == "unverifiable" || st == "paused" || item.requests.contains { $0.status == "pending" }
            }
            guard needsRefresh else { continue }
            Task { [weak self] in
                await self?.loadComparisonResults(deviceId: deviceId, comparisonId: comp.id, silent: cached != nil)
            }
        }
    }

    func upsertCachedComparison(deviceId: String, isPrivate: Bool, comparison: ComparisonRecord) {
        let key = chatKey(deviceId: deviceId, chatId: comparison.chatId, isPrivate: isPrivate)
        let merged = mergeComparisons(existing: comparisonsByChatKey[key] ?? [], incoming: [comparison])
        comparisonsByChatKey[key] = merged
        invalidateChatCache(forKey: key)
    }
}
