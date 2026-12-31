import Foundation

extension LeverStore {
    // MARK: - Composer Metadata (Multi-Provider Catalog, Starred Favorites, Skills) & Attachments

    func composerScopeKey(deviceId: String, agentId: String, providerId: String?) -> String {
        "\(deviceId)|\(agentId)|\(providerId ?? "")"
    }

    // MARK: - Persistent Composer Drafts (Desktop-Aligned Per-Chat / New-Chat / Per-Topic)

    func chatDraftKey(deviceId: String, chatId: String) -> String {
        "\(deviceId)|chat|\(chatId)"
    }

    func newChatDraftKey(deviceId: String, agentId: String) -> String {
        "\(deviceId)|draft|\(agentId)"
    }

    func topicDraftKey(deviceId: String, topicId: String) -> String {
        "\(deviceId)|topic|\(topicId)"
    }

    func composerDraft(forKey key: String) -> ComposerDraft? {
        composerDrafts[key]
    }

    func hasComposerDraftInput(forKey key: String) -> Bool {
        composerDrafts[key]?.hasInput == true
    }

    func composerDraftPreview(forKey key: String) -> String? {
        guard let draft = composerDrafts[key], draft.hasInput else { return nil }
        let preview = draft.previewText
        return preview.isEmpty ? nil : preview
    }

    func composerDraftUpdatedAt(forKey key: String) -> TimeInterval? {
        guard let draft = composerDrafts[key], draft.hasInput else { return nil }
        return draft.updatedAt > 0 ? draft.updatedAt : nil
    }

    func saveComposerDraft(
        _ draft: ComposerDraft,
        forKey key: String,
        isChatComposer: Bool,
        topicChatKey: String? = nil,
        immediate: Bool = false
    ) {
        var normalized = draft
        if !isChatComposer {
            normalized.composeNewTopic = false
            normalized.workingCopyId = nil
        }

        let previous = composerDrafts[key]
        let shouldKeep = normalized.shouldPersist(isChatComposer: isChatComposer)

        if !shouldKeep {
            guard previous != nil else {
                if immediate { flushComposerDrafts() }
                return
            }
            composerDrafts.removeValue(forKey: key)
        } else {
            if let previous, previous.sameContent(as: normalized) {
                if immediate { flushComposerDrafts() }
                return
            }
            normalized.updatedAt = Date().timeIntervalSince1970
            composerDrafts[key] = normalized
        }

        let prevHasInput = previous?.hasInput ?? false
        let nextHasInput = shouldKeep ? normalized.hasInput : false
        let prevPreview = prevHasInput ? (previous?.previewText ?? "") : ""
        let nextPreview = nextHasInput ? normalized.previewText : ""
        let projectionChanged = (prevHasInput != nextHasInput) || (prevPreview != nextPreview)

        draftDiskDirty = true
        if projectionChanged {
            draftProjectionsDirty = true
            if let topicChatKey, !topicChatKey.isEmpty {
                draftTimelineDirtyChatKeys.insert(topicChatKey)
            }
        }

        if immediate {
            flushComposerDrafts()
            return
        }

        draftSaveTask?.cancel()
        let revision = workspaceRevision
        draftSaveTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 250_000_000)
            guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
            self.flushDraftDiskIfNeeded()
        }

        if projectionChanged {
            draftProjectionTask?.cancel()
            draftProjectionTask = Task { [weak self] in
                try? await Task.sleep(nanoseconds: 300_000_000)
                guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
                self.flushDraftProjectionsIfNeeded()
            }
        }
    }

    func appendUploadedAttachmentToDraft(
        _ attachment: PersistedDraftAttachment,
        forKey key: String,
        isChatComposer: Bool,
        topicChatKey: String? = nil
    ) {
        var draft = composerDrafts[key] ?? ComposerDraft()
        guard !draft.attachments.contains(where: { $0.id == attachment.id || $0.uploaded.id == attachment.uploaded.id }) else {
            return
        }
        draft.attachments.append(attachment)
        saveComposerDraft(
            draft,
            forKey: key,
            isChatComposer: isChatComposer,
            topicChatKey: topicChatKey,
            immediate: true
        )
    }

    func clearComposerDraft(
        forKey key: String,
        isChatComposer: Bool,
        preserveMode: Bool = false,
        topicChatKey: String? = nil
    ) {
        let existing = composerDrafts[key]
        let preservedMode = (isChatComposer && preserveMode) ? (existing?.composeNewTopic ?? false) : false
        let preservedWorkingCopy = (isChatComposer && preserveMode) ? existing?.workingCopyId : nil
        let cleared = ComposerDraft(
            text: "",
            composeNewTopic: preservedMode,
            workingCopyId: preservedWorkingCopy,
            references: [],
            attachments: [],
            updatedAt: Date().timeIntervalSince1970
        )
        saveComposerDraft(
            cleared,
            forKey: key,
            isChatComposer: isChatComposer,
            topicChatKey: topicChatKey,
            immediate: true
        )
    }

    func discardComposerDraft(
        forKey key: String,
        topicChatKey: String? = nil,
        banner: String? = L("已放弃草稿", "Draft discarded")
    ) {
        let existed = composerDrafts.removeValue(forKey: key) != nil
        guard existed else { return }

        draftDiskDirty = true
        draftProjectionsDirty = true
        if let topicChatKey, !topicChatKey.isEmpty {
            draftTimelineDirtyChatKeys.insert(topicChatKey)
        } else {
            let parts = key.split(separator: "|", maxSplits: 2).map(String.init)
            if parts.count == 3, parts[1] == "topic" {
                let devicePrefix = "\(parts[0])|"
                let topicId = parts[2]
                for (cKey, snap) in timelineSnapshotCache where cKey.hasPrefix(devicePrefix) {
                    if snap.topics.contains(where: { $0.id == topicId }) {
                        draftTimelineDirtyChatKeys.insert(cKey)
                    }
                }
            }
        }
        draftDiscardToken &+= 1
        flushComposerDrafts()
        Haptics.light()
        if let banner {
            showBanner(banner)
        }
    }

    func flushComposerDrafts() {
        draftSaveTask?.cancel()
        draftSaveTask = nil
        draftProjectionTask?.cancel()
        draftProjectionTask = nil
        flushDraftDiskIfNeeded()
        flushDraftProjectionsIfNeeded()
    }

    private func flushDraftDiskIfNeeded() {
        guard draftDiskDirty else { return }
        draftDiskDirty = false
        db.saveKV(composerDrafts, forKey: "composer_drafts")
    }

    private func flushDraftProjectionsIfNeeded() {
        guard draftProjectionsDirty || !draftTimelineDirtyChatKeys.isEmpty else { return }
        let dirtyChats = draftTimelineDirtyChatKeys
        draftProjectionsDirty = false
        draftTimelineDirtyChatKeys.removeAll()
        invalidateDraftProjections(topicChatKeys: dirtyChats)
    }

    func removeComposerDrafts(forDevice deviceId: String) {
        let prefix = "\(deviceId)|"
        let hadAny = composerDrafts.keys.contains { $0.hasPrefix(prefix) }
        guard hadAny else { return }
        composerDrafts = composerDrafts.filter { !$0.key.hasPrefix(prefix) }
        draftDiskDirty = false
        db.saveKV(composerDrafts, forKey: "composer_drafts")
        draftDiscardToken &+= 1
    }

    func pruneComposerDrafts(retainingDeviceIds retained: Set<String>) {
        let filtered = composerDrafts.filter { key, _ in
            guard let pipe = key.firstIndex(of: "|") else { return false }
            return retained.contains(String(key[..<pipe]))
        }
        guard filtered.count != composerDrafts.count else { return }
        composerDrafts = filtered
        draftDiskDirty = false
        db.saveKV(composerDrafts, forKey: "composer_drafts")
        draftDiscardToken &+= 1
    }

    // MARK: - Remembered Model / Effort / Speed Persistence (Per-Agent & Per-Session)

    func agentSelectionKey(deviceId: String, agentId: String) -> String {
        "\(deviceId):\(agentId)"
    }

    func sessionSelectionKey(deviceId: String, sessionId: String) -> String {
        "\(deviceId):\(sessionId)"
    }

    func profileSelectionSnapshot(for agent: ArchiveRecord?) -> ProfileSelectionSnapshot? {
        guard let agent else { return nil }
        let prov = (agent.provider ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        let mod = (agent.model ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard !prov.isEmpty || !mod.isEmpty else { return nil }
        return ProfileSelectionSnapshot(
            provider: prov,
            model: mod,
            effort: agent.effort,
            speed: agent.resolvedSpeed
        )
    }

    /// Returns the last persisted model/effort/speed chosen for this Agent, unless the host's
    /// Agent profile has subsequently moved on to a newer Desktop choice.
    func rememberedAgentSelection(
        deviceId: String,
        agentId: String,
        agentRecord: ArchiveRecord?
    ) -> RememberedModelSelection? {
        let key = agentSelectionKey(deviceId: deviceId, agentId: agentId)
        guard let saved = rememberedSelectionsByAgent[key],
              !saved.provider.isEmpty || !saved.model.isEmpty else {
            return nil
        }
        if selectionSyncTasksByAgent[key] != nil {
            return saved
        }
        if let baseline = saved.baselineProfile,
           let current = profileSelectionSnapshot(for: agentRecord),
           current != baseline,
           current != saved.asProfileSnapshot {
            return nil
        }
        return saved
    }

    /// Returns an unsent or in-flight draft selection override for a specific session (main chat or topic),
    /// automatically yielding once a newer run lands in that session.
    func rememberedSessionSelection(
        deviceId: String,
        sessionId: String?,
        latestRunSequence: Int64
    ) -> RememberedSessionSelection? {
        guard let sessionId, !sessionId.isEmpty else { return nil }
        let key = sessionSelectionKey(deviceId: deviceId, sessionId: sessionId)
        guard let saved = rememberedSelectionsBySession[key] else { return nil }
        guard latestRunSequence <= saved.baseRunSequence else { return nil }
        return saved
    }

    /// Immediately persists the user's model, effort, and speed choice to SQLite WAL
    /// (survives navigation and full app restarts) and best-effort syncs it to the host Agent profile.
    func saveComposerSelection(
        deviceId: String,
        agentId: String,
        sessionId: String?,
        baseRunSequence: Int64,
        provider: String,
        model: String,
        effort: String?,
        speed: String,
        permission: String? = nil,
        agentRecord: ArchiveRecord?
    ) {
        let cleanProvider = provider.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanModel = model.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanProvider.isEmpty || !cleanModel.isEmpty else { return }

        let cleanEffortRaw = effort?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanEffort = (cleanEffortRaw?.isEmpty == false) ? cleanEffortRaw : nil
        let cleanSpeed = ProfileSelectionSnapshot.normalizeSpeed(speed)
        let cleanPermissionRaw = permission?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanPermission = (cleanPermissionRaw?.isEmpty == false) ? cleanPermissionRaw : nil

        let agentKey = agentSelectionKey(deviceId: deviceId, agentId: agentId)
        let currentProfile = profileSelectionSnapshot(for: agentRecord)
        let existingBaseline: ProfileSelectionSnapshot? = {
            if let existing = rememberedSelectionsByAgent[agentKey],
               let base = existing.baselineProfile,
               currentProfile == nil || currentProfile == base || currentProfile == existing.asProfileSnapshot {
                return base
            }
            return currentProfile
        }()

        var permsMap = rememberedSelectionsByAgent[agentKey]?.permissions ?? [:]
        if let cleanPermission, !cleanProvider.isEmpty {
            permsMap[cleanProvider] = cleanPermission
        }
        let remembered = RememberedModelSelection(
            provider: cleanProvider,
            model: cleanModel,
            effort: cleanEffort,
            speed: cleanSpeed,
            baselineProfile: existingBaseline,
            permissions: permsMap.isEmpty ? nil : permsMap
        )
        if rememberedSelectionsByAgent[agentKey] != remembered {
            rememberedSelectionsByAgent[agentKey] = remembered
            db.saveKV(rememberedSelectionsByAgent, forKey: "composer_selections")
        }

        if let sessionId, !sessionId.isEmpty {
            let sessKey = sessionSelectionKey(deviceId: deviceId, sessionId: sessionId)
            let prevSess = rememberedSelectionsBySession[sessKey]
            let nextPerm = cleanPermission ?? (prevSess?.provider == cleanProvider ? prevSess?.permission : nil)
            let sessionDraft = RememberedSessionSelection(
                provider: cleanProvider,
                model: cleanModel,
                effort: cleanEffort,
                speed: cleanSpeed,
                permission: nextPerm,
                baseRunSequence: baseRunSequence
            )
            if rememberedSelectionsBySession[sessKey] != sessionDraft {
                rememberedSelectionsBySession[sessKey] = sessionDraft
                db.saveKV(rememberedSelectionsBySession, forKey: "composer_session_selections")
            }
        }

        guard hasNativeOwner(deviceId), let sPath = spacePath, !cleanProvider.isEmpty else { return }
        let payload = ModelSelection(
            provider: cleanProvider,
            model: cleanModel,
            effort: cleanEffort,
            fast: cleanSpeed == "fast",
            speed: cleanSpeed.isEmpty ? nil : cleanSpeed,
            permission: nil
        )
        let expected = remembered
        let revision = workspaceRevision
        selectionSyncTasksByAgent[agentKey]?.cancel()
        selectionSyncTasksByAgent[agentKey] = Task { [weak self] in
            defer {
                if let self, self.rememberedSelectionsByAgent[agentKey] == expected {
                    self.selectionSyncTasksByAgent.removeValue(forKey: agentKey)
                }
            }
            try? await Task.sleep(nanoseconds: 250_000_000)
            guard !Task.isCancelled, let self, revision == self.workspaceRevision else { return }
            guard let updated: PeerIndex.Agent = try? await self.bridge.request(
                "PUT",
                path: "\(sPath)/nodes/\(deviceId)/agents/\(self.urlEncode(agentId))/selection",
                body: payload
            ) else { return }
            guard !Task.isCancelled, revision == self.workspaceRevision else { return }
            let syncedBaseline = ProfileSelectionSnapshot(
                provider: updated.profile.provider,
                model: updated.profile.model,
                effort: updated.profile.effort,
                speed: updated.record.resolvedSpeed
            )
            if var current = self.rememberedSelectionsByAgent[agentKey], current.asProfileSnapshot == expected.asProfileSnapshot {
                current.baselineProfile = syncedBaseline
                self.rememberedSelectionsByAgent[agentKey] = current
                self.db.saveKV(self.rememberedSelectionsByAgent, forKey: "composer_selections")
            }
        }
    }

    func saveSessionPermission(
        deviceId: String,
        sessionId: String?,
        baseRunSequence: Int64,
        provider: String,
        model: String,
        effort: String?,
        speed: String,
        permission: String
    ) {
        guard let sessionId, !sessionId.isEmpty else { return }
        let cleanProvider = provider.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanModel = model.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanPerm = permission.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleanPerm.isEmpty else { return }
        let sessKey = sessionSelectionKey(deviceId: deviceId, sessionId: sessionId)
        let cleanEffortRaw = effort?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cleanEffort = (cleanEffortRaw?.isEmpty == false) ? cleanEffortRaw : nil
        let sessionDraft = RememberedSessionSelection(
            provider: cleanProvider,
            model: cleanModel,
            effort: cleanEffort,
            speed: ProfileSelectionSnapshot.normalizeSpeed(speed),
            permission: cleanPerm,
            baseRunSequence: baseRunSequence
        )
        if rememberedSelectionsBySession[sessKey] != sessionDraft {
            rememberedSelectionsBySession[sessKey] = sessionDraft
            db.saveKV(rememberedSelectionsBySession, forKey: "composer_session_selections")
        }
    }

    func providerCatalogs(deviceId: String, fallbackAgent: ArchiveRecord? = nil) -> [ProviderCatalog] {
        if let list = providersByDevice[deviceId], !list.isEmpty {
            return list
        }
        if let agent = fallbackAgent, let prov = agent.provider, !prov.isEmpty {
            return [ProviderCatalog(
                id: prov,
                name: prov,
                type: prov,
                pluginId: nil,
                models: agent.models,
                commands: nil
            )]
        }
        return []
    }

    func skills(deviceId: String, agentId: String, providerId: String?) -> [MessageReference] {
        let exact = composerScopeKey(deviceId: deviceId, agentId: agentId, providerId: providerId)
        if let list = skillsByScopeKey[exact], !list.isEmpty { return list }
        let fallback = composerScopeKey(deviceId: deviceId, agentId: agentId, providerId: nil)
        return skillsByScopeKey[fallback] ?? []
    }

    func starredModels(deviceId: String) -> [String: Set<String>] {
        let map = starredModelsByDevice[deviceId] ?? [:]
        return map.mapValues { Set($0) }
    }

    func toggleStarredModel(deviceId: String, providerId: String, modelId: String) {
        guard !providerId.isEmpty, !modelId.isEmpty else { return }
        Haptics.light()
        var deviceMap = starredModelsByDevice[deviceId] ?? [:]
        var list = deviceMap[providerId] ?? []
        if let idx = list.firstIndex(of: modelId) {
            list.remove(at: idx)
        } else {
            list.append(modelId)
        }
        if list.isEmpty {
            deviceMap.removeValue(forKey: providerId)
        } else {
            deviceMap[providerId] = list
        }
        starredModelsByDevice[deviceId] = deviceMap
        db.saveKV(starredModelsByDevice, forKey: "starred_models")

        guard let sPath = spacePath else { return }
        let payload = deviceMap
        let native = hasNativeOwner(deviceId)
        Task {
            let saved: [String: [String]]?
            if native {
                if let peerSaved: [String: [String]] = try? await bridge.request(
                    "PUT",
                    path: "\(sPath)/nodes/\(deviceId)/settings/starred-models",
                    body: payload
                ) {
                    saved = peerSaved
                } else {
                    saved = try? await bridge.request(
                        "PUT",
                        path: "\(sPath)/starred-models/\(deviceId)",
                        body: payload
                    )
                }
            } else {
                saved = try? await bridge.request(
                    "PUT",
                    path: "\(sPath)/starred-models/\(deviceId)",
                    body: payload
                )
            }
            if let saved, self.starredModelsByDevice[deviceId] != saved {
                self.starredModelsByDevice[deviceId] = saved
                self.db.saveKV(self.starredModelsByDevice, forKey: "starred_models")
            }
        }
    }

    func modelRefreshUnavailableReason(for deviceId: String) -> String? {
        guard let dev = hostDevices.first(where: { $0.id == deviceId }) else {
            return L("该设备已不可用", "This device is no longer available")
        }
        if !dev.online {
            return L("电脑当前离线，无法刷新模型列表", "Computer is offline and cannot refresh models")
        }
        guard hasNativeOwner(deviceId), let node = dev.node else {
            return L("当前设备暂不支持远程刷新模型列表", "This device does not support remote model refresh yet")
        }
        if !node.supportsModelRefresh {
            return L("请升级电脑端 Lever 以支持远程刷新模型列表", "Update Lever Desktop on this computer to refresh models remotely")
        }
        return nil
    }

    private func applyComposerMeta(
        _ meta: ComposerMeta,
        deviceId: String,
        agentId: String,
        providerId: String?
    ) {
        if !meta.providers.isEmpty && providersByDevice[deviceId] != meta.providers {
            providersByDevice[deviceId] = meta.providers
            db.saveKV(providersByDevice, forKey: "providers_by_device")
        }
        // Merge remote starred models with local cache (native owner response is authoritative even when empty).
        if hasNativeOwner(deviceId) || !meta.starredModels.isEmpty || starredModelsByDevice[deviceId] == nil {
            if starredModelsByDevice[deviceId] != meta.starredModels {
                starredModelsByDevice[deviceId] = meta.starredModels
                db.saveKV(starredModelsByDevice, forKey: "starred_models")
            }
        }
        let exactKey = composerScopeKey(deviceId: deviceId, agentId: agentId, providerId: providerId)
        if skillsByScopeKey[exactKey] != meta.skills {
            skillsByScopeKey[exactKey] = meta.skills
        }
        let fallbackKey = composerScopeKey(deviceId: deviceId, agentId: agentId, providerId: nil)
        if providerId == nil || skillsByScopeKey[fallbackKey] == nil {
            if skillsByScopeKey[fallbackKey] != meta.skills {
                skillsByScopeKey[fallbackKey] = meta.skills
            }
        }
    }

    func loadComposerMeta(
        deviceId: String,
        agentId: String,
        chatId: String? = nil,
        sessionId: String? = nil,
        providerId: String? = nil
    ) async {
        guard let sPath = spacePath else { return }
        let fetchedMeta: ComposerMeta?
        if hasNativeOwner(deviceId), !agentId.isEmpty {
            var q = ""
            if let providerId, !providerId.isEmpty {
                q = "?provider=\(urlEncode(providerId))"
            }
            fetchedMeta = try? await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/composer\(q)"
            )
        } else {
            var params: [String] = []
            if !agentId.isEmpty { params.append("agent=\(urlEncode(agentId))") }
            if let chatId, !chatId.isEmpty { params.append("chat=\(urlEncode(chatId))") }
            if let sessionId, !sessionId.isEmpty { params.append("session=\(urlEncode(sessionId))") }
            if let providerId, !providerId.isEmpty { params.append("provider=\(urlEncode(providerId))") }
            let qs = params.isEmpty ? "" : "?\(params.joined(separator: "&"))"
            fetchedMeta = try? await bridge.request("GET", path: "\(sPath)/composer-meta/\(deviceId)\(qs)")
        }
        guard let meta = fetchedMeta else { return }
        applyComposerMeta(meta, deviceId: deviceId, agentId: agentId, providerId: providerId)
        if providerId == nil && hasNativeOwner(deviceId) {
            Task { [weak self] in
                await self?.refreshRemoteDelegationTargets(deviceId: deviceId, chatId: chatId, agentId: agentId)
            }
        }
    }

    @discardableResult
    func refreshComposerModels(
        deviceId: String,
        agentId: String,
        providerId: String? = nil
    ) async throws -> ComposerMeta {
        guard let sPath = spacePath else {
            throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected"))
        }
        if let reason = modelRefreshUnavailableReason(for: deviceId) {
            throw LeverCoreError.message(reason)
        }
        guard !agentId.isEmpty else {
            throw LeverCoreError.message(L("未找到目标 Agent", "Target agent not found"))
        }
        var params = ["refresh=true"]
        if let providerId, !providerId.isEmpty {
            params.append("provider=\(urlEncode(providerId))")
        }
        let qs = "?\(params.joined(separator: "&"))"
        let meta: ComposerMeta = try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/composer\(qs)"
        )
        applyComposerMeta(meta, deviceId: deviceId, agentId: agentId, providerId: providerId)
        return meta
    }

    func uploadAttachment(
        deviceId: String,
        chatId: String?,
        agentId: String,
        fileName: String,
        data: Data
    ) async throws -> AttachmentRef {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let cleanChatId = chatId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let cleanAgentId = agentId.trimmingCharacters(in: .whitespacesAndNewlines)
        let encodedBase64 = await Task.detached(priority: .userInitiated) {
            data.base64EncodedString()
        }.value
        let req = AttachmentUploadRequest(
            chatId: cleanChatId.isEmpty ? nil : cleanChatId,
            agentId: cleanChatId.isEmpty ? cleanAgentId : nil,
            name: fileName,
            data: encodedBase64
        )
        if hasNativeOwner(deviceId) {
            if !cleanChatId.isEmpty {
                return try await bridge.request(
                    "POST",
                    path: "\(sPath)/nodes/\(deviceId)/chats/\(urlEncode(cleanChatId))/attachments",
                    body: req
                )
            }
            if !cleanAgentId.isEmpty {
                return try await bridge.request(
                    "POST",
                    path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(cleanAgentId))/attachments",
                    body: req
                )
            }
        }
        return try await bridge.request("POST", path: "\(sPath)/attachments/\(deviceId)", body: req)
    }

    func uploadAttachmentFile(
        deviceId: String,
        chatId: String?,
        agentId: String,
        fileName: String,
        fileURL: URL,
        fileSize: Int64,
        pendingUploadId: String? = nil,
        onProgress: @escaping @MainActor @Sendable (Double) -> Void
    ) async throws -> AttachmentRef {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let cleanChatId = chatId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let cleanAgentId = agentId.trimmingCharacters(in: .whitespacesAndNewlines)

        if pendingUploadId == nil && !hasNativeOwner(deviceId) {
            if fileSize > AttachmentLimits.maxOfflineBytes {
                throw LeverCoreError.message(L("目标设备当前离线，超过 20 MB 的视频或文件需等设备在线后发送", "Target device is offline. Videos or files over 20 MB require the device to be online."))
            }
            let encodedBase64 = try await Task.detached(priority: .userInitiated) {
                try Data(contentsOf: fileURL).base64EncodedString()
            }.value
            let req = AttachmentUploadRequest(
                chatId: cleanChatId.isEmpty ? nil : cleanChatId,
                agentId: cleanChatId.isEmpty ? cleanAgentId : nil,
                name: fileName,
                data: encodedBase64
            )
            let ref: AttachmentRef = try await bridge.request("POST", path: "\(sPath)/attachments/\(deviceId)", body: req)
            onProgress(1.0)
            return ref
        }

        let transferId = UUID().uuidString.lowercased()
        let progressTask = Task.detached(priority: .utility) { [bridge] in
            let decoder = JSONDecoder()
            for await ev in bridge.events(kinds: ["transfer.progress"]) {
                guard !ev.payloadData.isEmpty,
                      let prog = try? decoder.decode(TransferProgressEvent.self, from: ev.payloadData),
                      prog.transferId == transferId,
                      prog.direction == "upload" else { continue }
                let fraction = prog.total > 0 ? min(1.0, max(0.0, Double(prog.done) / Double(prog.total))) : 0
                await MainActor.run { onProgress(fraction) }
            }
        }
        defer { progressTask.cancel() }

        do {
            let ref = try await bridge.uploadAttachmentFile(
                pendingUploadId: pendingUploadId,
                transferId: transferId,
                deviceId: deviceId,
                chatId: cleanChatId,
                agentId: cleanChatId.isEmpty ? cleanAgentId : "",
                fileName: fileName,
                filePath: fileURL.path
            )
            onProgress(1.0)
            return ref
        } catch let err as LeverCoreError {
            if case .http(503, _) = err, fileSize > AttachmentLimits.maxOfflineBytes {
                throw LeverCoreError.message(L("目标设备当前离线，超过 20 MB 的视频或文件需等设备在线后发送", "Target device is offline. Videos or files over 20 MB require the device to be online."))
            }
            if case .http(426, _) = err {
                throw LeverCoreError.message(L("目标桌面端版本过旧，请升级后再上传超过 20 MB 的文件", "Desktop version is too old. Update Lever Desktop to upload files over 20 MB."))
            }
            throw err
        }
    }

    func deleteAttachment(deviceId: String, attachmentId: String) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !attachmentId.isEmpty else { return }
        _ = try? await bridge.requestVoid(
            "DELETE",
            path: "\(sPath)/nodes/\(deviceId)/attachments/\(urlEncode(attachmentId))"
        )
    }

    func fetchSecretProviders(deviceId: String) async -> SecretProvidersResponse? {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else { return nil }
        return try? await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/settings/secrets")
    }

    func createEphemeralSecret(
        deviceId: String,
        chatId: String?,
        sessionId: String?,
        name: String?,
        source: String?,
        value: String
    ) async throws -> MessageReference {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else {
            throw LeverCoreError.message(L("安全凭据需在线直传宿主机，当前未连接到宿主机", "Secrets require an online connection to the host"))
        }
        if devices.first(where: { $0.id == deviceId })?.online == false {
            throw LeverCoreError.message(L("宿主机离线，安全凭据暂不支持离线排队", "Host is offline; new secrets cannot be queued offline"))
        }
        let body = CreateEphemeralSecretRequest(
            chatId: chatId?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? chatId : nil,
            sessionId: sessionId?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? sessionId : nil,
            name: name?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false ? name : nil,
            source: source,
            value: value
        )
        return try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/secrets/ephemeral",
            body: body
        )
    }

    func revokeStagedSecret(deviceId: String, secretId: String) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !secretId.isEmpty else { return }
        _ = try? await bridge.requestVoid(
            "DELETE",
            path: "\(sPath)/nodes/\(deviceId)/secrets/ephemeral/\(urlEncode(secretId))"
        )
    }

    func revokeSessionSecret(deviceId: String, sessionId: String, secretId: String) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty, !secretId.isEmpty else {
            throw LeverCoreError.message(L("尚未连接宿主机", "Host not connected"))
        }
        try await bridge.requestVoid(
            "DELETE",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/secrets/\(urlEncode(secretId))"
        )
    }

    /// Returns grouped `@` mention candidates (Topics, Chats, Agents) for live Composer suggestions.
    func mentionCandidates(
        deviceId: String,
        currentAgentId: String,
        currentSessionId: String?,
        query rawQuery: String
    ) -> [(label: String, items: [MentionCandidate])] {
        let q = rawQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let compactQ = q.components(separatedBy: .whitespacesAndNewlines).joined()
        let tokens = q.split(whereSeparator: { $0.isWhitespace }).map(String.init)
        func matchesMentionQuery(name: String, description: String) -> Bool {
            guard !q.isEmpty else { return true }
            let lowerName = name.lowercased()
            let lowerDesc = description.lowercased()
            if lowerName.contains(q) || lowerDesc.contains(q) {
                return true
            }
            if !compactQ.isEmpty {
                let compactName = lowerName.components(separatedBy: .whitespacesAndNewlines).joined()
                let compactDesc = lowerDesc.components(separatedBy: .whitespacesAndNewlines).joined()
                if compactName.contains(compactQ) || compactDesc.contains(compactQ) {
                    return true
                }
            }
            return tokens.count > 1 && tokens.allSatisfy { token in
                lowerName.contains(token) || lowerDesc.contains(token)
            }
        }

        let records = mergedIndex(for: deviceId)

        var agentsById: [String: String] = [:]
        var chatsById: [String: ArchiveRecord] = [:]
        for r in records {
            if r.kind == "agent" { agentsById[r.id] = (r.title?.isEmpty == false) ? r.title! : r.id }
            if r.kind == "chat" { chatsById[r.id] = r }
        }

        var topicRefs: [(TimeInterval, MentionCandidate)] = []
        var chatRefs: [(TimeInterval, MentionCandidate)] = []
        for sess in records where sess.kind == "session" && sess.id != currentSessionId {
            guard let cid = sess.chatId, let chat = chatsById[cid] else { continue }
            let agentName = sess.agentId.flatMap { agentsById[$0] } ?? chat.agentId.flatMap { agentsById[$0] } ?? ""
            let chatTitle = (chat.title?.isEmpty == false) ? chat.title! : L("主对话", "Main Chat")
            if sess.type == "topic" {
                let title = (sess.title?.isEmpty == false) ? sess.title! : L("独立话题", "Topic")
                let desc = [agentName, chatTitle].filter { !$0.isEmpty }.joined(separator: " · ")
                if matchesMentionQuery(name: title, description: desc) {
                    let activity = sess.latestSessionActivity
                    topicRefs.append((activity.timestamp, MentionCandidate(
                        reference: MessageReference(
                            kind: "topic", name: title, refId: sess.id, path: nil,
                            provider: nil, description: desc, argumentHint: nil, start: nil, end: nil
                        ),
                        activityAt: activity.raw
                    )))
                }
            } else if sess.type == "main" {
                let desc = [agentName, L("主对话", "Main Chat")].filter { !$0.isEmpty }.joined(separator: " · ")
                if matchesMentionQuery(name: chatTitle, description: desc) {
                    let activity = sess.latestSessionActivity
                    chatRefs.append((activity.timestamp, MentionCandidate(
                        reference: MessageReference(
                            kind: "chat", name: chatTitle, refId: sess.id, path: nil,
                            provider: nil, description: desc, argumentHint: nil, start: nil, end: nil
                        ),
                        activityAt: activity.raw
                    )))
                }
            }
        }

        let currentAgent = records.first { $0.kind == "agent" && $0.id == currentAgentId }
        let defaults = delegationSettingsByDevice[deviceId]
        let policy = currentAgent?.effectiveDelegationPolicy(defaults: defaults) ?? (defaults?.defaultPolicy == "all" ? "all" : "none")
        let allowedRules = currentAgent?.delegations ?? []
        let allowsRemote = currentAgent?.allowsRemoteDelegation ?? true

        var agentRefs: [MentionCandidate] = []
        if policy != "none" {
            for r in records where r.kind == "agent" && r.id != currentAgentId && r.canAcceptDelegations {
                if policy == "selected" {
                    let matched = allowedRules.contains { ($0.deviceId ?? "").isEmpty && $0.agentId == r.id }
                    if !matched { continue }
                }
                let name = (r.title?.isEmpty == false) ? r.title! : r.id
                let desc = r.description ?? r.model ?? ""
                if matchesMentionQuery(name: name, description: desc) {
                    agentRefs.append(MentionCandidate(
                        reference: MessageReference(
                            kind: "agent", name: name, refId: r.id, path: nil,
                            provider: nil, description: desc, argumentHint: nil, start: nil, end: nil
                        ),
                        activityAt: nil
                    ))
                }
            }

            if allowsRemote {
                var seenRemote = Set<String>()
                // 1) Remote targets reported by the host node
                for target in remoteTargetsByDevice[deviceId] ?? [] where target.deviceId != deviceId {
                    if policy == "selected" {
                        let matched = allowedRules.contains { $0.deviceId == target.deviceId && $0.agentId == target.agentId }
                        if !matched { continue }
                    }
                    let remoteKey = "\(target.deviceId):\(target.agentId)"
                    guard seenRemote.insert(remoteKey).inserted else { continue }
                    let descParts = [target.deviceName, target.description ?? target.model ?? ""].filter { !$0.isEmpty }
                    let desc = descParts.joined(separator: " · ")
                    if matchesMentionQuery(name: target.name, description: desc) {
                        agentRefs.append(MentionCandidate(
                            reference: MessageReference(
                                kind: "agent",
                                name: target.name,
                                refId: target.agentId,
                                path: nil,
                                provider: target.provider,
                                description: desc,
                                argumentHint: nil,
                                start: nil,
                                end: nil,
                                deviceId: target.deviceId,
                                deviceName: target.deviceName
                            ),
                            activityAt: nil
                        ))
                    }
                }
                // 2) Fallback: other paired host devices in the same Space
                for otherHost in hostDevices where otherHost.id != deviceId && !otherHost.revoked {
                    let otherRecords = mergedIndex(for: otherHost.id)
                    for r in otherRecords where r.kind == "agent" && r.canAcceptDelegations {
                        if policy == "selected" {
                            let matched = allowedRules.contains { $0.deviceId == otherHost.id && $0.agentId == r.id }
                            if !matched { continue }
                        }
                        let remoteKey = "\(otherHost.id):\(r.id)"
                        guard seenRemote.insert(remoteKey).inserted else { continue }
                        let name = (r.title?.isEmpty == false) ? r.title! : r.id
                        let desc = [otherHost.name, r.description ?? r.model ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
                        if matchesMentionQuery(name: name, description: desc) {
                            agentRefs.append(MentionCandidate(
                                reference: MessageReference(
                                    kind: "agent",
                                    name: name,
                                    refId: r.id,
                                    path: nil,
                                    provider: r.provider,
                                    description: desc,
                                    argumentHint: nil,
                                    start: nil,
                                    end: nil,
                                    deviceId: otherHost.id,
                                    deviceName: otherHost.name
                                ),
                                activityAt: nil
                            ))
                        }
                    }
                }
            }
        }

        var groups: [(String, [MentionCandidate])] = []
        let sortedTopics = topicRefs
            .sorted { $0.0 != $1.0 ? $0.0 > $1.0 : $0.1.id < $1.1.id }
            .prefix(24)
            .map(\.1)
        if !sortedTopics.isEmpty { groups.append((L("话题", "Topics"), Array(sortedTopics))) }
        let sortedChats = chatRefs
            .sorted { $0.0 != $1.0 ? $0.0 > $1.0 : $0.1.id < $1.1.id }
            .prefix(12)
            .map(\.1)
        if !sortedChats.isEmpty { groups.append((L("对话", "Chats"), Array(sortedChats))) }
        if !agentRefs.isEmpty { groups.append((L("协作 Agent", "Collaborators"), agentRefs)) }
        return groups
    }

    // MARK: - Optimistic Outgoing Sends & Stable View Identity

    func stableViewID(for canonicalID: String) -> String {
        stableViewIDByCanonicalID[canonicalID] ?? canonicalID
    }

    func registerStableViewID(_ viewID: String, forCanonicalID canonicalID: String) {
        guard !viewID.isEmpty, !canonicalID.isEmpty, viewID != canonicalID else { return }
        if stableViewIDByCanonicalID[canonicalID] == nil {
            stableViewIDOrder.append(canonicalID)
        }
        stableViewIDByCanonicalID[canonicalID] = viewID
        if stableViewIDOrder.count > 120 {
            let overflow = stableViewIDOrder.count - 120
            for oldKey in stableViewIDOrder.prefix(overflow) {
                stableViewIDByCanonicalID.removeValue(forKey: oldKey)
            }
            stableViewIDOrder.removeFirst(overflow)
        }
    }

    func isDefinitiveRejection(_ error: Error) -> Bool {
        if case LeverCoreError.http(let code, _) = error {
            return (400..<500).contains(code) && code != 408 && code != 429
        }
        return false
    }

    private func sendRetryFingerprint(
        deviceId: String,
        agentId: String,
        chatId: String?,
        mode: SendTargetMode,
        handoffFromSessionId: String? = nil,
        text: String,
        attachmentIds: [String]?
    ) -> String {
        let modeKey: String
        switch mode {
        case .main: modeKey = "main"
        case .newTopic: modeKey = handoffFromSessionId.map { "side:\($0)" } ?? "topic"
        case .topicReply(let tid): modeKey = "reply:\(tid)"
        }
        let attKey = (attachmentIds ?? []).joined(separator: ",")
        let cleanText = text.trimmingCharacters(in: .whitespacesAndNewlines)
        return "send|\(deviceId)|\(agentId)|\(chatId ?? "")|\(modeKey)|\(attKey)|\(cleanText)"
    }

    private func comparisonRetryFingerprint(
        deviceId: String,
        agentId: String,
        chatId: String?,
        agentIds: [String],
        text: String,
        attachmentIds: [String]?
    ) -> String {
        let attKey = (attachmentIds ?? []).joined(separator: ",")
        let cleanText = text.trimmingCharacters(in: .whitespacesAndNewlines)
        return "cmp|\(deviceId)|\(agentId)|\(chatId ?? "")|\(agentIds.joined(separator: ","))|\(attKey)|\(cleanText)"
    }

    private func rememberFailedCommandId(_ commandId: String, forFingerprint key: String) {
        failedSendCommandIds[key] = commandId
        if failedSendCommandIds.count > 40 {
            let excess = failedSendCommandIds.count - 40
            for oldKey in failedSendCommandIds.keys.prefix(excess) where oldKey != key {
                failedSendCommandIds.removeValue(forKey: oldKey)
            }
        }
        db.saveKV(failedSendCommandIds, forKey: "failed_send_command_ids")
    }

    private func clearFailedCommandId(forFingerprint key: String) {
        if failedSendCommandIds.removeValue(forKey: key) != nil {
            db.saveKV(failedSendCommandIds, forKey: "failed_send_command_ids")
        }
    }

    static func isRenderedTimelineRunStatus(_ status: String?) -> Bool {
        status != "queued" && status != "cancelled" && status != "steering" && status != "steered"
    }

    static func matchesPendingRunPayload(
        _ run: ArchiveRecord,
        pending: PendingSend,
        claimedRunIds: Set<String> = []
    ) -> Bool {
        guard run.kind == "run",
              run.superseded != true,
              !pending.excludedRunIds.contains(run.id),
              !claimedRunIds.contains(run.id) else {
            return false
        }
        let ts = LeverDate.timestamp(run.createdAt)
        if ts > 0 && ts < pending.createdAt - 120 {
            return false
        }
        let runText = (run.text ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        guard runText == pending.text else { return false }

        let pendingAttIds = Set(pending.attachments.map(\.id))
        let runAttIds = Set((run.attachments ?? []).map(\.id))
        if pending.text.isEmpty {
            return !pendingAttIds.isEmpty && !runAttIds.isEmpty && runAttIds == pendingAttIds
        }
        if pendingAttIds.isEmpty {
            return runAttIds.isEmpty
        }
        return runAttIds.isEmpty || runAttIds == pendingAttIds
    }

    static func matchedSteerItemID(
        in run: ArchiveRecord,
        pending: PendingSend,
        claimedRunIds: Set<String> = []
    ) -> String? {
        guard run.kind == "run", run.superseded != true, let items = run.items else { return nil }
        let pendingAttIds = Set(pending.attachments.map(\.id))
        for item in items where item.kind == "user" && !item.id.isEmpty {
            guard !pending.excludedRunIds.contains(item.id),
                  !claimedRunIds.contains(item.id) else {
                continue
            }
            let itemText = item.displayText.trimmingCharacters(in: .whitespacesAndNewlines)
            guard itemText == pending.text else { continue }
            let itemAttIds = Set(item.displayAttachments.map(\.id))
            if pending.text.isEmpty {
                if !pendingAttIds.isEmpty && !itemAttIds.isEmpty && itemAttIds == pendingAttIds {
                    return item.id
                }
            } else if pendingAttIds.isEmpty ? itemAttIds.isEmpty : (itemAttIds.isEmpty || itemAttIds == pendingAttIds) {
                return item.id
            }
        }
        return nil
    }

    static func matchesUnloadedPendingTopicSession(
        _ session: ArchiveRecord,
        pending: PendingSend,
        claimedSessionIds: Set<String> = []
    ) -> Bool {
        guard case .newTopic = pending.mode,
              session.kind == "session",
              session.type == "topic",
              !pending.excludedSessionIds.contains(session.id),
              !claimedSessionIds.contains(session.id) else {
            return false
        }
        let ts = LeverDate.timestamp(session.createdAt)
        if ts > 0 && ts < pending.createdAt - 120 {
            return false
        }
        let expectedTitle = String(pending.promptSummary.prefix(48))
        if let title = session.title?.trimmingCharacters(in: .whitespacesAndNewlines),
           !title.isEmpty,
           title == expectedTitle {
            return true
        }
        if !pending.text.isEmpty,
           let preview = session.preview?.trimmingCharacters(in: .whitespacesAndNewlines),
           preview == pending.text {
            return true
        }
        return false
    }

    func hasPendingSends(forDevice deviceId: String, chatId: String, isPrivate: Bool) -> Bool {
        guard !pendingSends.isEmpty else { return false }
        let chatAgentId = agentIdForChat(deviceId: deviceId, chatId: chatId)
        return pendingSends.contains { pending in
            guard pending.deviceId == deviceId, pending.isPrivate == isPrivate else { return false }
            if let pChatId = pending.effectiveChatId {
                return pChatId == chatId
            }
            return chatAgentId != nil && chatAgentId == pending.agentId
        }
    }

    private func snapshotPendingBaselineIDs(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        mode: SendTargetMode
    ) -> (runIds: Set<String>, sessionIds: Set<String>) {
        var runIds = Set<String>()
        var sessionIds = Set<String>()
        let indexRecords = mergedIndex(for: deviceId)

        let targetChatKeys: [String]
        let targetChatIds: Set<String>
        if let chatId, !chatId.isEmpty {
            targetChatKeys = [chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)]
            targetChatIds = [chatId]
        } else {
            let chats = chatsForAgent(deviceId: deviceId, agentId: agentId)
            targetChatKeys = chats.map { chatKey(deviceId: deviceId, chatId: $0.id, isPrivate: $0.isPrivate) }
            targetChatIds = Set(chats.map(\.id))
        }

        for cKey in targetChatKeys {
            for rec in chatRecordsByKey[cKey] ?? [] {
                if rec.kind == "run" {
                    runIds.insert(rec.id)
                    if let items = rec.items {
                        for item in items where item.kind == "user" && !item.id.isEmpty {
                            runIds.insert(item.id)
                        }
                    }
                } else if rec.kind == "session", rec.type == "topic" {
                    sessionIds.insert(rec.id)
                }
            }
            for q in queuedRunsByChatKey[cKey] ?? [] {
                runIds.insert(q.id)
            }
            if case .topicReply(let tid) = mode {
                let tKey = topicPageKey(chatKey: cKey, topicId: tid)
                for q in queuedRunsByTopicKey[tKey] ?? [] {
                    runIds.insert(q.id)
                }
            }
        }
        for rec in indexRecords where rec.kind == "session" && rec.type == "topic" {
            if let cid = rec.chatId, targetChatIds.contains(cid) {
                sessionIds.insert(rec.id)
            }
        }
        for run in overviewRunsByDevice[deviceId] ?? [] {
            if let cid = run.chatId, targetChatIds.contains(cid) {
                runIds.insert(run.id)
            }
        }
        return (runIds, sessionIds)
    }

    @discardableResult
    func beginPendingSend(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        text: String,
        mode: SendTargetMode,
        attachments: [AttachmentRef] = [],
        selection: ModelSelection? = nil
    ) -> PendingSend {
        let now = Date()
        let fingerprint = sendRetryFingerprint(
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            mode: mode,
            text: text,
            attachmentIds: attachments.map(\.id)
        )
        let reusedId = failedSendCommandIds[fingerprint] ?? UUID().uuidString.lowercased()
        let baseline = snapshotPendingBaselineIDs(
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            isPrivate: isPrivate,
            mode: mode
        )
        let pending = PendingSend(
            localId: reusedId,
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            isPrivate: isPrivate,
            mode: mode,
            text: text.trimmingCharacters(in: .whitespacesAndNewlines),
            attachments: attachments,
            selection: selection,
            createdAt: now.timeIntervalSince1970,
            createdAtISO: LeverDate.isoString(from: now),
            excludedRunIds: baseline.runIds,
            excludedSessionIds: baseline.sessionIds
        )
        pendingSends.removeAll { $0.localId == reusedId }
        pendingSends.append(pending)
        pendingSendVersion &+= 1
        if let chatId, !chatId.isEmpty {
            invalidateChatCache(forKey: chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate))
        }
        invalidatePendingSendFeedProjections(deviceId: deviceId)
        return pending
    }

    @discardableResult
    func confirmPendingSend(localId: String, receipt: CommandReceipt, rebuildFeed: Bool = true) -> Bool {
        guard let idx = pendingSends.firstIndex(where: { $0.localId == localId }) else { return false }
        var updated = pendingSends[idx]
        if let cid = receipt.chatId, !cid.isEmpty {
            updated.confirmedChatId = cid
        }
        if let sid = receipt.sessionId, !sid.isEmpty {
            updated.confirmedSessionId = sid
            if case .newTopic = updated.mode {
                registerStableViewID(updated.stableViewID, forCanonicalID: "topic:\(sid)")
            }
        }
        if let rid = receipt.runId, !rid.isEmpty {
            updated.confirmedRunId = rid
            if case .newTopic = updated.mode {
                // Topic cards are keyed by topic session ID rather than root run ID.
            } else {
                registerStableViewID(updated.stableViewID, forCanonicalID: "run:\(rid)")
            }
        }
        updated.acceptedAt = Date().timeIntervalSince1970
        pendingSends[idx] = updated
        pendingSendVersion &+= 1
        if let cid = updated.effectiveChatId {
            reconcilePendingSends(deviceId: updated.deviceId, chatId: cid, isPrivate: updated.isPrivate, rebuildFeed: false)
            invalidateChatCache(forKey: chatKey(deviceId: updated.deviceId, chatId: cid, isPrivate: updated.isPrivate))
        }
        if rebuildFeed {
            invalidatePendingSendFeedProjections(deviceId: updated.deviceId)
        }
        return true
    }

    func failPendingSend(localId: String) {
        guard let idx = pendingSends.firstIndex(where: { $0.localId == localId }) else { return }
        let removed = pendingSends.remove(at: idx)
        pendingSendVersion &+= 1
        if let cid = removed.effectiveChatId {
            invalidateChatCache(forKey: chatKey(deviceId: removed.deviceId, chatId: cid, isPrivate: removed.isPrivate))
        }
        invalidatePendingSendFeedProjections(deviceId: removed.deviceId)
    }

    @discardableResult
    func reconcilePendingSends(deviceId: String, chatId: String, isPrivate: Bool, rebuildFeed: Bool = true) -> Bool {
        guard !pendingSends.isEmpty else { return false }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let detailRecords = chatRecordsByKey[key] ?? []
        let chatQueued = queuedRunsByChatKey[key] ?? []
        let hasAuthoritativeChatQueued = queuedRunsByChatKey[key] != nil
        let indexRecords = mergedIndex(for: deviceId)
        let chatAgentId = agentIdForChat(deviceId: deviceId, chatId: chatId)
        let now = Date().timeIntervalSince1970

        func isQueuedVisible(runId rid: String, sessionId sid: String?) -> Bool {
            if let sid, !sid.isEmpty {
                let tKey = topicPageKey(chatKey: key, topicId: sid)
                if let topicQueued = queuedRunsByTopicKey[tKey] {
                    return topicQueued.contains { $0.id == rid && $0.status == "queued" && $0.superseded != true }
                }
            }
            if hasAuthoritativeChatQueued {
                return chatQueued.contains {
                    $0.id == rid && $0.status == "queued" && $0.superseded != true && (sid == nil || $0.sessionId == sid)
                }
            }
            return detailRecords.contains {
                $0.kind == "run" && $0.id == rid && $0.status == "queued" && $0.superseded != true && (sid == nil || $0.sessionId == sid)
            }
        }

        // Only retire a PendingSend once the real run is actually rendered in the timeline
        // (`detailRecords` visible run / inline steer item, or visible queued runs), never
        // merely in `overviewRuns` or an unrendered transient queued row.
        func containsRunOrSteer(runId rid: String, sessionId sid: String? = nil) -> Bool {
            if detailRecords.contains(where: { r in
                guard r.kind == "run", r.superseded != true else { return false }
                if let sid, r.sessionId != sid { return false }
                if r.id == rid && (Self.isRenderedTimelineRunStatus(r.status) || r.status == "cancelled") {
                    return true
                }
                return (r.items ?? []).contains { $0.kind == "user" && $0.id == rid }
            }) {
                return true
            }
            return isQueuedVisible(runId: rid, sessionId: sid)
        }

        func isTopicSession(_ sid: String) -> Bool {
            detailRecords.contains { $0.kind == "session" && $0.id == sid && $0.type == "topic" }
                || indexRecords.contains { $0.kind == "session" && $0.id == sid && $0.type == "topic" }
        }

        let mainSessId = detailRecords.first(where: { $0.kind == "session" && $0.chatId == chatId && $0.type == "main" })?.id
            ?? indexRecords.first(where: { $0.kind == "session" && $0.chatId == chatId && $0.type == "main" })?.id

        var removedAny = false
        var claimedRunIds = Set<String>()
        var claimedSessionIds = Set<String>()

        pendingSends.removeAll { pending in
            guard pending.deviceId == deviceId, pending.isPrivate == isPrivate else {
                return false
            }
            if let pChatId = pending.effectiveChatId {
                guard pChatId == chatId else { return false }
            } else {
                guard let chatAgentId, chatAgentId == pending.agentId else { return false }
            }

            if let acceptedAt = pending.acceptedAt, now - acceptedAt > 60 {
                removedAny = true
                return true
            }
            if pending.acceptedAt == nil, now - pending.createdAt > 120 {
                removedAny = true
                return true
            }

            if detailRecords.contains(where: { r in
                r.kind == "run" && r.superseded != true && r.commandId == pending.localId
                    && (Self.isRenderedTimelineRunStatus(r.status) || r.status == "cancelled" || r.status == "queued")
            }) {
                removedAny = true
                return true
            }

            switch pending.mode {
            case .newTopic:
                if let sid = pending.confirmedSessionId, !sid.isEmpty {
                    let hasSession = detailRecords.contains { $0.kind == "session" && $0.id == sid }
                        || indexRecords.contains { $0.kind == "session" && $0.id == sid }
                    let hasRootRun = detailRecords.contains {
                        $0.kind == "run" && $0.sessionId == sid && $0.superseded != true && Self.isRenderedTimelineRunStatus($0.status)
                    } || (queuedRunsByTopicKey[topicPageKey(chatKey: key, topicId: sid)] ?? chatQueued).contains {
                        $0.sessionId == sid && $0.status == "queued" && $0.superseded != true
                    }
                    if hasSession && hasRootRun {
                        claimedSessionIds.insert(sid)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "topic:\(sid)")
                        removedAny = true
                        return true
                    }
                } else {
                    // Match even before POST /messages returns so a WS chat_event racing ahead
                    // of the HTTP receipt never renders both the real topic and the optimistic card.
                    let candidates = detailRecords.filter {
                        $0.kind == "run" && $0.chatId == chatId && Self.isRenderedTimelineRunStatus($0.status)
                    } + chatQueued.filter { $0.chatId == chatId && $0.status == "queued" }
                    if let matchedRun = candidates.first(where: { r in
                        guard let sid = r.sessionId, !sid.isEmpty,
                              !pending.excludedSessionIds.contains(sid),
                              !claimedSessionIds.contains(sid),
                              isTopicSession(sid) else {
                            return false
                        }
                        return Self.matchesPendingRunPayload(r, pending: pending, claimedRunIds: claimedRunIds)
                    }), let sid = matchedRun.sessionId {
                        claimedSessionIds.insert(sid)
                        claimedRunIds.insert(matchedRun.id)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "topic:\(sid)")
                        removedAny = true
                        return true
                    }
                }

            case .main:
                if let rid = pending.confirmedRunId, !rid.isEmpty {
                    if containsRunOrSteer(runId: rid) {
                        claimedRunIds.insert(rid)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(rid)")
                        removedAny = true
                        return true
                    }
                } else if let mainSessId {
                    let mainVisible = detailRecords.filter {
                        $0.kind == "run" && $0.sessionId == mainSessId && Self.isRenderedTimelineRunStatus($0.status)
                    }
                    let mainQueued = chatQueued.filter { $0.sessionId == mainSessId && $0.status == "queued" }
                    if let matched = (mainVisible + mainQueued).first(where: {
                        Self.matchesPendingRunPayload($0, pending: pending, claimedRunIds: claimedRunIds)
                    }) {
                        claimedRunIds.insert(matched.id)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(matched.id)")
                        removedAny = true
                        return true
                    }
                    if let steeredId = mainVisible.compactMap({
                        Self.matchedSteerItemID(in: $0, pending: pending, claimedRunIds: claimedRunIds)
                    }).first {
                        claimedRunIds.insert(steeredId)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(steeredId)")
                        removedAny = true
                        return true
                    }
                }

            case .topicReply(let tid):
                if let rid = pending.confirmedRunId, !rid.isEmpty {
                    if containsRunOrSteer(runId: rid, sessionId: tid) {
                        claimedRunIds.insert(rid)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(rid)")
                        removedAny = true
                        return true
                    }
                } else {
                    let tKey = topicPageKey(chatKey: key, topicId: tid)
                    let topicVisible = detailRecords.filter {
                        $0.kind == "run" && $0.sessionId == tid && Self.isRenderedTimelineRunStatus($0.status)
                    }
                    let topicQueued = (queuedRunsByTopicKey[tKey] ?? chatQueued.filter { $0.sessionId == tid })
                        .filter { $0.status == "queued" && $0.superseded != true }
                    if let matched = (topicVisible + topicQueued).first(where: {
                        Self.matchesPendingRunPayload($0, pending: pending, claimedRunIds: claimedRunIds)
                    }) {
                        claimedRunIds.insert(matched.id)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(matched.id)")
                        removedAny = true
                        return true
                    }
                    if let steeredId = topicVisible.compactMap({
                        Self.matchedSteerItemID(in: $0, pending: pending, claimedRunIds: claimedRunIds)
                    }).first {
                        claimedRunIds.insert(steeredId)
                        registerStableViewID(pending.stableViewID, forCanonicalID: "run:\(steeredId)")
                        removedAny = true
                        return true
                    }
                }
            }
            return false
        }

        if removedAny {
            pendingSendVersion &+= 1
            invalidateChatCache(forKey: key)
            if rebuildFeed {
                invalidatePendingSendFeedProjections(deviceId: deviceId)
            }
        }
        return removedAny
    }

    // MARK: - Commands (Send / Topic / Steer / Queue / After / Compare / Approve / Stop / Resume)

    func sendMessage(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        text: String,
        mode: SendTargetMode,
        workingCopyId: String? = nil,
        selection: ModelSelection? = nil,
        attachmentIds: [String]? = nil,
        references: [MessageReference]? = nil,
        quote: MessageQuote? = nil,
        delivery: String? = nil,
        steerRunId: String? = nil,
        afterRunIds: [String]? = nil,
        editRunId: String? = nil,
        replaceRunId: String? = nil,
        handoffFromSessionId: String? = nil,
        referenceSource: Bool? = nil,
        commandId: String? = nil,
        onAccepted: ((CommandReceipt) -> Void)? = nil
    ) async throws -> CommandReceipt {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let hasAttachments = !(attachmentIds ?? []).isEmpty
        guard !trimmed.isEmpty || hasAttachments || quote != nil else { throw LeverCoreError.message(L("请输入消息内容或添加附件", "Enter a message or add an attachment")) }

        var operation = "main"
        var sessionId: String? = nil
        switch mode {
        case .main:
            operation = "main"
        case .newTopic:
            operation = "topic"
        case .topicReply(let tid):
            operation = "reply"
            sessionId = tid
        }

        let cleanHandoff = handoffFromSessionId?.trimmingCharacters(in: .whitespacesAndNewlines)
        let normalizedHandoff = (cleanHandoff?.isEmpty == false) ? cleanHandoff : nil

        let fingerprint = sendRetryFingerprint(
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            mode: mode,
            handoffFromSessionId: normalizedHandoff,
            text: trimmed,
            attachmentIds: attachmentIds
        )
        let intentId = commandId ?? failedSendCommandIds[fingerprint] ?? UUID().uuidString.lowercased()
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: intentId,
            kind: "send",
            deviceId: deviceId,
            agentId: chatId == nil ? agentId : nil,
            workingCopyId: workingCopyId,
            chatId: chatId,
            sessionId: sessionId,
            runId: nil,
            requestId: nil,
            operation: operation,
            delivery: delivery,
            steerRunId: steerRunId,
            afterRunIds: (afterRunIds?.isEmpty == false) ? afterRunIds : nil,
            editRunId: editRunId,
            replaceRunId: replaceRunId,
            handoffFromSessionId: normalizedHandoff,
            referenceSource: referenceSource == true ? true : nil,
            text: trimmed,
            selection: selection,
            attachmentIds: (attachmentIds?.isEmpty == false) ? attachmentIds : nil,
            references: (references?.isEmpty == false) ? references : nil,
            quote: quote,
            answer: nil
        )

        let item: InboxItem
        do {
            item = try await submit(intent, space: sPath)
            clearFailedCommandId(forFingerprint: fingerprint)
        } catch {
            if isDefinitiveRejection(error) {
                clearFailedCommandId(forFingerprint: fingerprint)
            } else {
                // Preserve commandId across transient network/timeout failures so manual retry
                // hits the host's idempotent command deduplication instead of creating duplicate runs.
                rememberFailedCommandId(intentId, forFingerprint: fingerprint)
            }
            failPendingSend(localId: intentId)
            throw error
        }

        let confirmedPending = confirmPendingSend(localId: intentId, receipt: item.receipt, rebuildFeed: false)
        let promotedToIndex = applyConfirmedSendToIndexAndLiveOverlay(
            deviceId: deviceId,
            agentId: agentId,
            chatId: item.receipt.chatId ?? chatId,
            isPrivate: isPrivate,
            sessionId: item.receipt.sessionId ?? sessionId,
            runId: item.receipt.runId,
            mode: mode,
            text: trimmed,
            attachmentIds: attachmentIds,
            selection: selection,
            delivery: delivery,
            afterRunIds: afterRunIds,
            editRunId: editRunId,
            replaceRunId: replaceRunId
        )
        if confirmedPending && !promotedToIndex {
            invalidatePendingSendFeedProjections(deviceId: deviceId)
        }
        onAccepted?(item.receipt)

        if let targetChat = item.receipt.chatId ?? chatId {
            let key = chatKey(deviceId: deviceId, chatId: targetChat, isPrivate: isPrivate)
            if case .topicReply(let tid) = mode {
                await refreshTopic(deviceId: deviceId, chatId: targetChat, isPrivate: isPrivate, topicId: tid, forceFresh: true)
            } else {
                await refreshChatByKey(key, forceFresh: true)
            }
        }
        scheduleTargetedIndexSync(deviceId: deviceId)
        return item.receipt
    }

    func queueAction(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String?,
        runId: String,
        action: String,
        steerRunId: String? = nil
    ) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "queue_action",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            requestId: nil,
            operation: action,
            delivery: nil,
            steerRunId: steerRunId,
            text: nil,
            selection: nil,
            answer: nil
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        Haptics.light()
        await refreshTargetConversationAfterAction(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: sessionId,
            runId: runId,
            forceFresh: true
        )
        scheduleTargetedIndexSync(deviceId: deviceId)
    }

    func cancelRequestTimeout(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        requestId: String
    ) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "cancel_request_timeout",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: nil,
            runId: nil,
            requestId: requestId,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: nil
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        let targetKey = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let requestSessionId = overviewRequestsByDevice[deviceId]?.first(where: { $0.id == requestId })?.sessionId
            ?? chatRecordsByKey[targetKey]?.first(where: { $0.kind == "request" && $0.id == requestId })?.sessionId
        if var list = overviewRequestsByDevice[deviceId],
           let idx = list.firstIndex(where: { $0.id == requestId }) {
            list[idx].expiresAt = nil
            overviewRequestsByDevice[deviceId] = list
        }
        await refreshTargetConversationAfterAction(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: requestSessionId,
            requestId: requestId,
            forceFresh: true
        )
        scheduleTargetedIndexSync(deviceId: deviceId)
    }

    func fetchComparisonScopeInfo(
        deviceId: String,
        agentId: String,
        chatId: String?
    ) async -> ComparisonScopeInfo {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else {
            return ComparisonScopeInfo(hasGitRepo: false, dirty: false, headShort: nil, hasSetup: false)
        }
        let query = (chatId?.isEmpty == false) ? "?chatId=\(urlEncode(chatId!))" : ""
        do {
            return try await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/comparison-info\(query)"
            )
        } catch {
            return ComparisonScopeInfo(hasGitRepo: false, dirty: false, headShort: nil, hasSetup: false)
        }
    }

    func createComparison(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        contenders: [ComparisonContenderPayload],
        mode: String,
        sharedScope: Bool,
        text: String,
        attachmentIds: [String]?,
        references: [MessageReference]?
    ) async throws -> ComparisonRecord {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        guard hasNativeOwner(deviceId) else { throw LeverCoreError.message(L("当前设备暂不支持多模型对比", "Comparison is not supported on this device")) }
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        let hasAttachments = !(attachmentIds ?? []).isEmpty
        guard !trimmed.isEmpty || hasAttachments else { throw LeverCoreError.message(L("请输入消息内容或添加附件", "Enter a message or add an attachment")) }
        guard contenders.count >= 2 else { throw LeverCoreError.message(L("请至少选择 2 个方案进行对比", "Select at least 2 contenders to compare")) }

        let contenderSig = contenders.map { "\($0.agentId):\($0.selection.provider):\($0.selection.model)" }
        let fingerprint = comparisonRetryFingerprint(
            deviceId: deviceId,
            agentId: agentId,
            chatId: chatId,
            agentIds: [mode] + contenderSig,
            text: trimmed,
            attachmentIds: attachmentIds
        )
        let cmdId = failedSendCommandIds[fingerprint] ?? UUID().uuidString.lowercased()
        let body = ComparisonCreateBody(
            commandId: cmdId,
            chatId: chatId ?? "",
            agentId: (chatId == nil || chatId?.isEmpty == true) ? agentId : nil,
            agentIds: nil,
            contenders: contenders,
            mode: mode,
            sharedScope: (mode == "chat" && sharedScope) ? true : nil,
            selections: nil,
            text: trimmed,
            attachmentIds: (attachmentIds?.isEmpty == false) ? attachmentIds : nil,
            references: (references?.isEmpty == false) ? references : nil
        )
        let created: ComparisonRecord
        do {
            created = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(deviceId)/comparisons",
                body: body
            )
            clearFailedCommandId(forFingerprint: fingerprint)
        } catch {
            if isDefinitiveRejection(error) {
                clearFailedCommandId(forFingerprint: fingerprint)
            } else {
                rememberFailedCommandId(cmdId, forFingerprint: fingerprint)
            }
            throw error
        }
        Haptics.success()
        upsertCachedComparison(deviceId: deviceId, isPrivate: isPrivate, comparison: created)
        let key = chatKey(deviceId: deviceId, chatId: created.chatId, isPrivate: isPrivate)
        await refreshChatByKey(key)
        await loadComparisonResults(deviceId: deviceId, comparisonId: created.id)
        scheduleTargetedIndexSync(deviceId: deviceId)
        return created
    }

    func preflightAdoptComparison(
        deviceId: String,
        comparisonId: String,
        sessionId: String
    ) async throws -> ComparisonAdoptPreflight {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/comparisons/\(urlEncode(comparisonId))/adopt-preflight?sessionId=\(urlEncode(sessionId))"
        )
    }

    func adoptComparison(
        deviceId: String,
        comparisonId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        strategy: String? = nil
    ) async throws -> ComparisonRecord {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let updated: ComparisonRecord = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/comparisons/\(urlEncode(comparisonId))/adopt",
            body: ComparisonAdoptBody(sessionId: sessionId, strategy: strategy)
        )
        Haptics.success()
        upsertCachedComparison(deviceId: deviceId, isPrivate: isPrivate, comparison: updated)
        let key = chatKey(deviceId: deviceId, chatId: updated.chatId.isEmpty ? chatId : updated.chatId, isPrivate: isPrivate)
        await loadComparisonResults(deviceId: deviceId, comparisonId: comparisonId, silent: true)
        await refreshChatByKey(key)
        scheduleTargetedIndexSync(deviceId: deviceId)
        return updated
    }

    func discardComparison(
        deviceId: String,
        comparisonId: String,
        chatId: String,
        isPrivate: Bool
    ) async throws -> ComparisonRecord {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        struct EmptyDiscardBody: Encodable {}
        let updated: ComparisonRecord = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/comparisons/\(urlEncode(comparisonId))/discard",
            body: EmptyDiscardBody()
        )
        Haptics.success()
        upsertCachedComparison(deviceId: deviceId, isPrivate: isPrivate, comparison: updated)
        let key = chatKey(deviceId: deviceId, chatId: updated.chatId.isEmpty ? chatId : updated.chatId, isPrivate: isPrivate)
        await loadComparisonResults(deviceId: deviceId, comparisonId: comparisonId, silent: true)
        await refreshChatByKey(key)
        scheduleTargetedIndexSync(deviceId: deviceId)
        return updated
    }

    // MARK: - /after Waitable Runs Helpers (Desktop waitRuns.ts Parity)

    func listWaitableRuns(
        deviceId: String,
        currentRoots: [WorkspaceRoot],
        excludeSessionId: String? = nil,
        excludeRunId: String? = nil
    ) -> [WaitableRunCandidate] {
        let _ = dataVersion
        let runs = overviewRunsByDevice[deviceId] ?? []
        guard !runs.isEmpty else { return [] }
        let index = mergedIndex(for: deviceId)
        // Only index records referenced by live runs. Keep offsets instead of
        // copying complete archive records for every chat and session.
        let agentIDs = Set(runs.compactMap(\.agentId))
        let chatIDs = Set(runs.compactMap(\.chatId))
        let sessionIDs = Set(runs.compactMap(\.sessionId))
        var agentsById: [String: Int] = [:]
        var chatsById: [String: Int] = [:]
        var sessionsById: [String: Int] = [:]
        for i in index.indices {
            let id = index[i].id
            switch index[i].kind {
            case "agent" where agentIDs.contains(id): agentsById[id] = i
            case "chat" where chatIDs.contains(id): chatsById[id] = i
            case "session" where sessionIDs.contains(id): sessionsById[id] = i
            default: break
            }
        }
        let pausedSessions = Set(runs.filter { $0.status == "paused" }.compactMap(\.sessionId))

        var excludedRuns = Set<String>()
        if let excludeRunId, !excludeRunId.isEmpty {
            excludedRuns.insert(excludeRunId)
            var changed = true
            while changed {
                changed = false
                for r in runs where !excludedRuns.contains(r.id) {
                    let deps = r.afterRunIds ?? r.waitingOn?.map(\.runId) ?? []
                    if deps.contains(where: { excludedRuns.contains($0) }) {
                        excludedRuns.insert(r.id)
                        changed = true
                    }
                }
            }
        }

        let currentPaths = currentRoots.map(\.path)
        let waitableStatuses: Set<String> = ["starting", "running", "waiting_user", "cancelling", "queued"]
        var candidates: [WaitableRunCandidate] = []
        for run in runs {
            if run.quiet == true || run.superseded == true || !(run.steerRunId ?? "").isEmpty { continue }
            guard let st = run.status, waitableStatuses.contains(st) else { continue }
            if isRunWaitingBlocked(run) { continue }
            if st == "queued" && !isRunWaiting(run), let sid = run.sessionId, pausedSessions.contains(sid) { continue }
            if excludedRuns.contains(run.id) { continue }
            if let excludeSessionId, !excludeSessionId.isEmpty, run.sessionId == excludeSessionId { continue }

            let agent = run.agentId.flatMap { agentsById[$0] }.map { index[$0] }
            let chat = run.chatId.flatMap { chatsById[$0] }.map { index[$0] }
            let session = run.sessionId.flatMap { sessionsById[$0] }.map { index[$0] }
            let runPaths: [String] = {
                if let sp = run.scopePaths, !sp.isEmpty { return sp }
                return (agent?.workspaceRoots ?? []).map(\.path)
            }()
            let sameScope = sharesDirectory(currentPaths, runPaths)
            let dirLabel = directoryBasename(runPaths.first)
            let title = waitableRunDisplayTitle(run: run, session: session, chat: chat, agent: agent)
            candidates.append(WaitableRunCandidate(
                run: run,
                title: title,
                agent: agent,
                chatTitle: chat?.title,
                directoryLabel: dirLabel,
                sameScope: sameScope
            ))
        }
        candidates.sort { a, b in
            if a.sameScope != b.sameScope { return a.sameScope }
            let aRank = waitableRank(a.run)
            let bRank = waitableRank(b.run)
            if aRank != bRank { return aRank < bRank }
            return (a.run.sequence ?? 0) < (b.run.sequence ?? 0)
        }
        return candidates
    }

    func defaultWaitRunIds(from candidates: [WaitableRunCandidate]) -> [String] {
        let sameScope = candidates.filter(\.sameScope)
        let primary = sameScope.filter { isActiveRunStatus($0.run.status) || isRunWaiting($0.run) }
        return (primary.isEmpty ? sameScope : primary).map(\.id)
    }

    func providerSupportsMCP(deviceId: String, providerId: String?) -> Bool {
        guard let providerId, !providerId.isEmpty else { return true }
        let providers = providersByDevice[deviceId] ?? []
        guard let catalog = providers.first(where: { $0.id == providerId }) else { return true }
        return catalog.capabilities?.mcp ?? true
    }

    private func waitableRank(_ run: ArchiveRecord) -> Int {
        if isActiveRunStatus(run.status) { return 0 }
        if isRunWaiting(run) { return 1 }
        return 2
    }

    private func waitableRunDisplayTitle(
        run: ArchiveRecord,
        session: ArchiveRecord?,
        chat: ArchiveRecord?,
        agent: ArchiveRecord?
    ) -> String {
        let firstLine = (run.text ?? "")
            .components(separatedBy: .newlines)
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .first { !$0.isEmpty }
        let raw: String
        if session?.type == "topic", let t = session?.title, !t.isEmpty {
            raw = t
        } else if let firstLine, !firstLine.isEmpty {
            raw = firstLine
        } else if let t = session?.title, !t.isEmpty {
            raw = t
        } else if let att = run.attachments?.first?.name, !att.isEmpty {
            raw = att
        } else if let ref = run.references?.first?.name, !ref.isEmpty {
            raw = ref
        } else if let ct = chat?.title, !ct.isEmpty {
            raw = ct
        } else if let an = agent?.title, !an.isEmpty {
            raw = an
        } else {
            raw = run.id
        }
        return raw.count > 80 ? String(raw.prefix(80)) + "…" : raw
    }

    private func normalizeScopePath(_ raw: String) -> String {
        var s = raw.replacingOccurrences(of: "\\", with: "/")
        while s.count > 1 && s.hasSuffix("/") { s.removeLast() }
        return s
    }

    private func sharesDirectory(_ aPaths: [String], _ bPaths: [String]) -> Bool {
        let left = aPaths.map(normalizeScopePath).filter { !$0.isEmpty }
        let right = bPaths.map(normalizeScopePath).filter { !$0.isEmpty }
        guard !left.isEmpty, !right.isEmpty else { return false }
        for a in left {
            for b in right {
                if a == b || a.hasPrefix("\(b)/") || b.hasPrefix("\(a)/") {
                    return true
                }
            }
        }
        return false
    }

    private func directoryBasename(_ path: String?) -> String {
        guard let path, !path.isEmpty else { return "" }
        let norm = normalizeScopePath(path)
        return norm.split(separator: "/").last.map(String.init) ?? norm
    }

    func answerRequest(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        request: ArchiveRecord,
        answer: RequestAnswer? = nil,
        allowRun: Bool = false
    ) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: allowRun ? "allow_run" : "answer",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: request.sessionId,
            runId: allowRun ? request.runId : nil,
            requestId: allowRun ? nil : request.id,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: allowRun ? nil : answer
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        Haptics.success()
        let removedReq: Bool
        if allowRun {
            removedReq = removeOverviewRequests(deviceId: deviceId, runId: request.runId)
        } else {
            removedReq = removeOverviewRequests(deviceId: deviceId, requestId: request.id)
        }
        var liveUpdated = false
        if let rid = request.runId, !rid.isEmpty, var live = liveRunsByDevice[deviceId],
           let idx = live.firstIndex(where: { $0.id == rid }) {
            let remainingForRun = (overviewRequestsByDevice[deviceId] ?? []).filter {
                $0.status == "pending" && $0.runId == rid
            }.count
            var copy = live[idx]
            let nextPending: Int? = remainingForRun > 0 ? remainingForRun : nil
            if copy.pendingCount != nextPending {
                copy.pendingCount = nextPending
                liveUpdated = true
            }
            if remainingForRun == 0 && copy.status == "waiting_user" {
                copy.status = "running"
                liveUpdated = true
            }
            if liveUpdated {
                live[idx] = copy
                liveRunsByDevice[deviceId] = live
                attentionStateVersion &+= 1
                recordLocalLiveRunMutation(deviceId: deviceId, runId: rid, run: copy)
            }
        }
        if removedReq || liveUpdated {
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
        // Refresh visible conversation & overview in the background instead of
        // blocking the user behind 2-3 additional round-trips over high-RTT relays.
        Task { [weak self] in
            guard let self else { return }
            await self.refreshTargetConversationAfterAction(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                sessionId: request.sessionId,
                runId: request.runId,
                requestId: request.id,
                forceFresh: false
            )
            self.scheduleTargetedIndexSync(deviceId: deviceId)
        }
    }

    func stopRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "stop", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func pauseRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "pause", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func resumeRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "resume", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func retryRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "retry", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func resolveUnknownRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "resolve_unknown", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func finishWaitingRun(deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        try await sendRunAction(kind: "finish_waiting", deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    func setRunPermission(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String?,
        runId: String,
        permission: String
    ) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "set_permission",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            requestId: nil,
            operation: nil,
            delivery: nil,
            permission: permission,
            text: nil,
            selection: nil,
            answer: nil
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        Haptics.success()
        await refreshTargetConversationAfterAction(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: sessionId,
            runId: runId,
            forceFresh: false
        )
        await refreshAll(silent: true)
    }

    func setRunApprovals(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String?,
        runId: String,
        allow: Bool
    ) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "allow_run",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            requestId: nil,
            operation: nil,
            delivery: nil,
            allowApprovals: allow,
            text: nil,
            selection: nil,
            answer: nil
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        Haptics.success()
        await refreshTargetConversationAfterAction(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: sessionId,
            runId: runId,
            forceFresh: false
        )
        await refreshAll(silent: true)
    }

    private func sendRunAction(kind: String, deviceId: String, chatId: String, isPrivate: Bool, runId: String) async throws {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: kind,
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: nil,
            runId: runId,
            requestId: nil,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: nil
        )
        do {
            _ = try await submit(intent, space: sPath)
            Haptics.medium()
        } catch LeverCoreError.connectionLost where kind == "stop" && !Task.isCancelled {
            // submit already checked the receipt. Refresh without resending the command.
            refreshAfterRunAction(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
            throw LeverCoreError.message(L("暂时无法确认任务是否已停止，正在同步状态", "Stop unconfirmed. Refreshing task status…"))
        }
        refreshAfterRunAction(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, runId: runId)
    }

    private func refreshAfterRunAction(deviceId: String, chatId: String, isPrivate: Bool, runId: String) {
        Task { [weak self] in
            guard let self else { return }
            await self.refreshTargetConversationAfterAction(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                sessionId: nil,
                runId: runId,
                forceFresh: true
            )
            self.scheduleTargetedIndexSync(deviceId: deviceId)
        }
    }

    func resumeQueue(deviceId: String, chatId: String, isPrivate: Bool, sessionId: String) async throws {
        guard let sPath = spacePath else { return }
        let intent = CommandIntent(
            privateFlag: isPrivate ? true : nil,
            id: UUID().uuidString.lowercased(),
            kind: "resume_queue",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId,
            sessionId: sessionId,
            runId: nil,
            requestId: nil,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: nil
        )
        let _: InboxItem = try await submit(intent, space: sPath)
        Haptics.light()
        await refreshTargetConversationAfterAction(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: sessionId,
            forceFresh: true
        )
        Task { [weak self] in
            await self?.refreshAll(silent: true)
        }
    }

    private func refreshTargetConversationAfterAction(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String?,
        runId: String? = nil,
        requestId: String? = nil,
        forceFresh: Bool
    ) async {
        let targetKey = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let resolvedSessionId: String? = {
            if let sid = sessionId, !sid.isEmpty { return sid }
            if let rid = runId, !rid.isEmpty {
                return chatRecordsByKey[targetKey]?.first(where: { $0.kind == "run" && $0.id == rid })?.sessionId
                    ?? liveRunsByDevice[deviceId]?.first(where: { $0.id == rid })?.sessionId
                    ?? overviewRunsByDevice[deviceId]?.first(where: { $0.id == rid })?.sessionId
            }
            if let reqId = requestId, !reqId.isEmpty {
                return overviewRequestsByDevice[deviceId]?.first(where: { $0.id == reqId })?.sessionId
                    ?? chatRecordsByKey[targetKey]?.first(where: { $0.kind == "request" && $0.id == reqId })?.sessionId
            }
            return nil
        }()
        let targetTopicId: String? = {
            if let sid = resolvedSessionId, !sid.isEmpty {
                if (targetKey == activeChatKey && activeTopicId == sid)
                    || sessionRecord(deviceId: deviceId, sessionId: sid)?.type == "topic" {
                    return sid
                }
                return nil
            }
            return (targetKey == activeChatKey) ? activeTopicId : nil
        }()
        if let tid = targetTopicId {
            await refreshTopic(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, topicId: tid, forceFresh: forceFresh)
        } else {
            await refreshChatByKey(targetKey, forceFresh: forceFresh)
        }
    }
}

// MARK: - Free Dependency & Steer Helpers

func isDependencyBlocked(status: String, blocked: Bool?) -> Bool {
    if blocked == true { return true }
    switch status {
    case "failed", "interrupted", "cancelled", "unknown", "paused":
        return true
    default:
        return false
    }
}

func dependencyProgress(_ deps: [RunDependency]?) -> (total: Int, completed: Int, blocked: Int, pending: Int) {
    guard let deps, !deps.isEmpty else { return (0, 0, 0, 0) }
    var completed = 0
    var blocked = 0
    for dep in deps {
        if dep.status == "completed" {
            completed += 1
        } else if isDependencyBlocked(status: dep.status, blocked: dep.blocked) {
            blocked += 1
        }
    }
    return (deps.count, completed, blocked, deps.count - completed - blocked)
}

func isRunWaiting(_ run: ArchiveRecord) -> Bool {
    run.status == "queued" && (!(run.waitingOn ?? []).isEmpty || !(run.afterRunIds ?? []).isEmpty)
}

func isRunWaitingBlocked(_ run: ArchiveRecord) -> Bool {
    isRunWaiting(run) && dependencyProgress(run.waitingOn).blocked > 0
}

func isLeverMCPReference(_ ref: MessageReference) -> Bool {
    switch ref.kind {
    case "chat", "topic", "agent", "note", "workItem", "noteTask", "externalTask", "automationTask":
        return true
    default:
        return false
    }
}

func steerModelDifferenceHint(
    activeProvider: String?,
    activeModel: String?,
    activeEffort: String?,
    activeSpeed: String,
    nextModel: String?,
    nextEffort: String?,
    nextSpeed: String
) -> String? {
    let curM = activeModel ?? ""
    let nxtM = nextModel ?? ""
    let curE = (activeEffort ?? "").lowercased()
    let nxtE = (nextEffort ?? "").lowercased()
    guard curM != nxtM || curE != nxtE || activeSpeed != nextSpeed else { return nil }
    let curLabel = curM.isEmpty ? L("默认模型", "default model") : compactModelDisplayName(curM)
    if curM == nxtM {
        return L("追加消息将沿用当前轮次（\(curLabel)）配置", "Steered message will keep the current turn (\(curLabel)) settings")
    }
    let nxtLabel = nxtM.isEmpty ? L("默认模型", "default model") : compactModelDisplayName(nxtM)
    return L("追加消息沿用 \(curLabel)，下一轮生效 \(nxtLabel)", "Steer uses \(curLabel); \(nxtLabel) applies on the next turn")
}
