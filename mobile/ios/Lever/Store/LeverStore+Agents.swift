import Foundation

extension LeverStore {
    // MARK: - Device Admin & Delegation Capability Helpers

    var adminManageableDevices: [DeviceInfo] {
        hostDevices.filter { $0.online && !$0.draining && $0.node?.supportsAgentManage == true }
    }

    func canManageAgents(on deviceId: String) -> Bool {
        guard let dev = hostDevices.first(where: { $0.id == deviceId }) else { return false }
        return dev.online && !dev.draining && dev.node?.supportsAgentManage == true
    }

    func accessLevelDisplayName(_ raw: String?) -> String {
        switch raw {
        case "admin": return L("管理权限", "Admin")
        case "workspace": return L("工作区权限", "Workspace")
        case "chat": return L("仅对话权限", "Chat Only")
        case "none": return L("未授权", "No Access")
        default: return raw ?? L("受限", "Restricted")
        }
    }

    func agentManageReadOnlyReason(for deviceId: String) -> String? {
        guard let dev = hostDevices.first(where: { $0.id == deviceId }) else {
            return L("该设备已不可用", "This device is no longer available")
        }
        if !dev.online {
            return L("设备当前离线，连接桌面端后可修改配置", "Device is offline. Connect to Desktop to edit settings.")
        }
        if dev.draining {
            return L("设备正在排空维护中，暂不可修改配置", "Device is draining for maintenance. Settings are temporarily read-only.")
        }
        guard let node = dev.node else {
            return L("当前设备暂不支持移动端管理配置", "This device does not support mobile management yet")
        }
        if node.accessLevel != "admin" {
            return L(
                "当前为\(accessLevelDisplayName(node.accessLevel))，可在桌面端「设置 → 远程与设备」切换为管理权限",
                "Current access is \(accessLevelDisplayName(node.accessLevel)). Switch to Admin in Desktop Settings → Remote & Devices."
            )
        }
        if !node.supportsAgentManage {
            return L("请升级桌面端 Lever 以支持移动端配置管理", "Update Lever Desktop to manage settings from mobile")
        }
        return nil
    }

    // MARK: - Admin Catalogs, Browse Roots & Avatar Upload

    func fetchAdminProviders(deviceId: String) async throws -> [AdminProviderChoice] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/providers")
    }

    func fetchAdminModels(deviceId: String, providerId: String, refresh: Bool = false) async throws -> [ModelOption] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        if refresh, let reason = modelRefreshUnavailableReason(for: deviceId) {
            throw LeverCoreError.message(reason)
        }
        let qs = refresh ? "?refresh=true" : ""
        let models: [ModelOption] = try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/providers/\(urlEncode(providerId))/models\(qs)"
        )
        if refresh, var list = providersByDevice[deviceId],
           let idx = list.firstIndex(where: { $0.id == providerId }) {
            list[idx].models = models
            providersByDevice[deviceId] = list
            db.saveKV(providersByDevice, forKey: "providers_by_device")
        }
        return models
    }

    func fetchAdminProjects(deviceId: String) async throws -> [AdminProjectChoice] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/projects")
    }

    func fetchBrowseRoots(deviceId: String) async throws -> [AdminBrowseRoot] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/fs/browse")
    }

    func browseRemoteDirectory(deviceId: String, rootId: String, path: String = "") async throws -> [AdminFileEntry] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        var query = "?root=\(urlEncode(rootId))"
        if !path.isEmpty {
            query += "&path=\(urlEncode(path))"
        }
        return try await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/fs/browse\(query)")
    }

    func fetchAdminSkills(deviceId: String, agentId: String? = nil) async throws -> [AdminSkillChoice] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        var query = ""
        if let agentId, !agentId.isEmpty {
            query = "?agent=\(urlEncode(agentId))"
        }
        return try await bridge.request("GET", path: "\(sPath)/nodes/\(deviceId)/skills\(query)")
    }

    func uploadAvatarImage(deviceId: String, imageData: Data) async throws -> AvatarSpec {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        struct UploadPayload: Encodable {
            let data: String
        }
        return try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/avatars",
            body: UploadPayload(data: imageData.base64EncodedString())
        )
    }

    // MARK: - Create, Edit, Archive & Restore Agent

    @discardableResult
    func saveAgent(deviceId: String, agentId: String?, body: PeerAgentEditBody) async throws -> ArchiveRecord {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let dto: PeerIndex.Agent
        if let agentId, !agentId.isEmpty {
            dto = try await bridge.request(
                "PATCH",
                path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))",
                body: body
            )
        } else {
            dto = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(deviceId)/agents",
                body: body
            )
        }
        let saved = dto.record
        var existing = indexByDevice[deviceId] ?? []
        existing.removeAll { $0.kind == "agent" && $0.id == saved.id }
        if saved.archived == true || saved.localOnly == true {
            db.deleteRecords(scope: "index:\(deviceId)", keys: [(kind: "agent", id: saved.id)])
        } else {
            existing.append(saved)
            existing.sort {
                if $0.kind != $1.kind { return $0.kind < $1.kind }
                return $0.id < $1.id
            }
            db.upsertRecords(scope: "index:\(deviceId)", records: [saved])
        }
        indexByDevice[deviceId] = existing
        invalidateAllProjections()
        return saved
    }

    func fetchArchivedAgents(deviceId: String) async throws -> [ArchiveRecord] {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let items: [PeerIndex.Agent] = try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/agents/archived"
        )
        return items.map(\.record)
    }

    func fetchAgentMemory(deviceId: String, agentId: String) async throws -> AgentMemoryPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/memory"
        )
    }

    func saveAgentMemory(deviceId: String, agentId: String, content: String) async throws -> AgentMemoryPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "PUT",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/memory",
            body: AgentMemoryUpdateBody(content: content)
        )
    }

    func resolveAgentMemorySuggestion(deviceId: String, agentId: String, suggestionId: String, action: String, text: String? = nil) async throws -> AgentMemoryPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/memory/suggestions/\(urlEncode(suggestionId))",
            body: MemorySuggestionActionBody(action: action, text: text)
        )
    }

    func removeAgentMemoryIgnored(deviceId: String, agentId: String, text: String) async throws -> AgentMemoryPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/memory/ignored/remove",
            body: MemoryIgnoredRemoveBody(text: text)
        )
    }

    func actOnAgentMemoryAutoUpdate(deviceId: String, agentId: String, action: String, line: String? = nil, ignore: Bool? = nil) async throws -> AgentMemoryPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        return try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/agents/\(urlEncode(agentId))/memory/auto-update",
            body: MemoryAutoUpdateActionBody(action: action, line: line, ignore: ignore)
        )
    }

    @discardableResult
    func restoreArchivedAgent(deviceId: String, agent: ArchiveRecord) async throws -> ArchiveRecord {
        var body = PeerAgentEditBody()
        body.updatedAt = agent.updatedAt
        body.archived = false
        return try await saveAgent(deviceId: deviceId, agentId: agent.id, body: body)
    }

    // MARK: - Global Delegation Settings & Remote Targets

    func fetchDelegationSettings(deviceId: String) async throws -> DelegationSettingsSpec {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let settings: DelegationSettingsSpec = try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/settings/delegation"
        )
        if delegationSettingsByDevice[deviceId] != settings {
            delegationSettingsByDevice[deviceId] = settings
            db.saveKV(delegationSettingsByDevice, forKey: "delegation_settings_by_device")
            invalidateAllProjections()
        }
        return settings
    }

    @discardableResult
    func saveDelegationSettings(deviceId: String, settings: DelegationSettingsSpec) async throws -> DelegationSettingsSpec {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let saved: DelegationSettingsSpec = try await bridge.request(
            "PUT",
            path: "\(sPath)/nodes/\(deviceId)/settings/delegation",
            body: settings
        )
        delegationSettingsByDevice[deviceId] = saved
        db.saveKV(delegationSettingsByDevice, forKey: "delegation_settings_by_device")
        invalidateAllProjections()
        return saved
    }

    // MARK: - Global Default Permission Settings

    func effectiveGlobalPermissionMode(for deviceId: String) -> String {
        permissionSettingsByDevice[deviceId]?.effectiveDefaultMode ?? "auto"
    }

    func fetchPermissionSettings(deviceId: String) async throws -> PermissionSettingsSpec {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let settings: PermissionSettingsSpec = try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/settings/permissions"
        )
        if permissionSettingsByDevice[deviceId] != settings {
            permissionSettingsByDevice[deviceId] = settings
            db.saveKV(permissionSettingsByDevice, forKey: "permission_settings_by_device")
            invalidateAllProjections()
        }
        return settings
    }

    @discardableResult
    func savePermissionSettings(deviceId: String, defaultMode: String) async throws -> PermissionSettingsSpec {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        struct Payload: Encodable { let defaultMode: String }
        let saved: PermissionSettingsSpec = try await bridge.request(
            "PUT",
            path: "\(sPath)/nodes/\(deviceId)/settings/permissions",
            body: Payload(defaultMode: defaultMode == "yolo" ? "yolo" : "auto")
        )
        permissionSettingsByDevice[deviceId] = saved
        db.saveKV(permissionSettingsByDevice, forKey: "permission_settings_by_device")
        invalidateAllProjections()
        // Refresh cached provider catalogs so defaultPermission reflects the new global mode.
        if let firstAgent = mergedIndex(for: deviceId).first(where: { $0.kind == "agent" }) {
            Task { [weak self] in
                await self?.loadComposerMeta(deviceId: deviceId, agentId: firstAgent.id)
            }
        }
        return saved
    }

    func refreshRemoteDelegationTargets(
        deviceId: String,
        chatId: String? = nil,
        agentId: String? = nil
    ) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else { return }
        var params: [String] = []
        if let chatId, !chatId.isEmpty {
            params.append("chatId=\(urlEncode(chatId))")
        } else if let agentId, !agentId.isEmpty, canManageAgents(on: deviceId) {
            params.append("agentId=\(urlEncode(agentId))")
        }
        let qs = params.isEmpty ? "" : "?\(params.joined(separator: "&"))"
        if let targets: [RemoteAgentTargetSpec] = try? await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/delegation/remote-targets\(qs)"
        ) {
            if remoteTargetsByDevice[deviceId] != targets {
                remoteTargetsByDevice[deviceId] = targets
            }
        }
    }

    // MARK: - Delegation Live Controls & Peek Hydration

    func scheduleChatDelegationsRefresh(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        delayNs: UInt64 = 120_000_000
    ) {
        guard isPaired, spacePath != nil, hasNativeOwner(deviceId), !chatId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        delegationRefreshTaskByKey[key]?.cancel()
        let revision = workspaceRevision
        delegationRefreshTaskByKey[key] = Task(priority: .utility) { @MainActor [weak self] in
            if delayNs > 0 {
                try? await Task.sleep(nanoseconds: delayNs)
            }
            guard !Task.isCancelled, let self, self.workspaceRevision == revision else { return }
            self.delegationRefreshTaskByKey.removeValue(forKey: key)
            await self.refreshChatDelegations(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        }
    }

    func refreshChatDelegations(deviceId: String, chatId: String, isPrivate: Bool) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !chatId.isEmpty else { return }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        if let d: ChatDelegationsSpec = try? await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/chats/\(urlEncode(chatId))/delegations"
        ) {
            if chatDelegationsByKey[key] != d {
                chatDelegationsByKey[key] = d
                attentionStateVersion &+= 1
                invalidateChatCache(forKey: key)
            }
        }
    }

    func refreshMasterChatDelegationsIfNeeded(excludingChatKey: String? = nil) {
        guard isPaired, spacePath != nil else { return }
        guard let masterRow = MasterAgentIdentity.findMasterRow(in: cachedFeedRows) else { return }
        guard masterRow.device.online, !masterRow.device.draining, masterRow.device.node?.supportsDelegation == true else { return }
        guard let target = MasterPadProjector.resolveCanonicalMasterChat(
            store: self,
            deviceId: masterRow.device.id,
            agentId: masterRow.agentId,
            fallbackChatId: masterRow.latestChat?.id,
            fallbackIsPrivate: masterRow.isPrivate
        ) else { return }
        let targetKey = chatKey(deviceId: masterRow.device.id, chatId: target.chatId, isPrivate: target.isPrivate)
        if excludingChatKey == targetKey { return }
        scheduleChatDelegationsRefresh(
            deviceId: masterRow.device.id,
            chatId: target.chatId,
            isPrivate: target.isPrivate,
            delayNs: 120_000_000
        )
    }

    func stopDelegationRun(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        run: DelegatedRunSpec
    ) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else { return }
        Haptics.medium()
        do {
            if let remoteRowId = run.remoteRowId, !remoteRowId.isEmpty {
                let _: [String: Bool] = try await bridge.request(
                    "POST",
                    path: "\(sPath)/nodes/\(deviceId)/delegations/remote/\(urlEncode(remoteRowId))/stop"
                )
            } else if let delegationId = run.delegationId, !delegationId.isEmpty {
                let _: [String: Bool] = try await bridge.request(
                    "POST",
                    path: "\(sPath)/nodes/\(deviceId)/delegations/\(urlEncode(delegationId))/stop"
                )
            }
            showBanner(L("已停止协作任务", "Stopped collaboration task"))
            let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatDelegations(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatByKey(key, spacePath: sPath, showLoading: false)
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func stopAllSessionDelegations(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String
    ) async {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else { return }
        Haptics.medium()
        do {
            let _: [String: Bool] = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/delegations/stop"
            )
            showBanner(L("已停止全部协作任务", "Stopped all collaboration tasks"))
            let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatDelegations(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatByKey(key, spacePath: sPath, showLoading: false)
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    func applySessionEvidencesInPlace(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        evidences: [SessionEvidence]
    ) {
        let normalized: [SessionEvidence]? = evidences.isEmpty ? nil : evidences
        if var records = indexByDevice[deviceId],
           let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) {
            records[idx].evidences = normalized
            indexByDevice[deviceId] = records
            db.upsertRecords(scope: "index:\(deviceId)", records: [records[idx]])
            invalidateDerivedProjections(deviceId: deviceId)
        }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        if var records = chatRecordsByKey[key],
           let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) {
            records[idx].evidences = normalized
            chatRecordsByKey[key] = records
            db.upsertRecords(scope: "chat:\(key)", records: [records[idx]])
            invalidateChatCache(forKey: key)
        }
    }

    func upsertSessionEvidence(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        input: SessionEvidenceInput
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或不可写", "Device is offline or read-only")])
        }
        let updated: [SessionEvidence] = try await bridge.request(
            "PUT",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/evidences",
            body: input
        )
        applySessionEvidencesInPlace(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, sessionId: sessionId, evidences: updated)
    }

    func removeSessionEvidence(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        key evidenceKey: String
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或不可写", "Device is offline or read-only")])
        }
        let updated: [SessionEvidence] = try await bridge.request(
            "DELETE",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/evidences?key=\(urlEncode(evidenceKey))"
        )
        applySessionEvidencesInPlace(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, sessionId: sessionId, evidences: updated)
    }

    func applySessionContextResetsInPlace(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        resets: [ContextReset]?
    ) {
        let normalized: [ContextReset]? = (resets?.isEmpty == false) ? resets : nil
        if var records = indexByDevice[deviceId],
           let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) {
            records[idx].contextResets = normalized
            indexByDevice[deviceId] = records
            db.upsertRecords(scope: "index:\(deviceId)", records: [records[idx]])
            invalidateDerivedProjections(deviceId: deviceId)
        }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        if var records = chatRecordsByKey[key],
           let idx = records.firstIndex(where: { $0.kind == "session" && $0.id == sessionId }) {
            records[idx].contextResets = normalized
            chatRecordsByKey[key] = records
            db.upsertRecords(scope: "chat:\(key)", records: [records[idx]])
            invalidateChatCache(forKey: key)
        }
    }

    func resetSessionContext(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        mode: String,
        expectEpoch: Int
    ) async throws -> ContextResetResult {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或不可写", "Device is offline or read-only")])
        }
        do {
            let result: ContextResetResult = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/context-reset",
                body: ContextResetInput(mode: mode, expectEpoch: expectEpoch)
            )
            applySessionContextResetsInPlace(
                deviceId: deviceId,
                chatId: chatId,
                isPrivate: isPrivate,
                sessionId: sessionId,
                resets: result.session.contextResets
            )
            return result
        } catch {
            let msg = error.localizedDescription.lowercased()
            if msg.contains("404") || msg.contains("not found") || msg.contains("405") || msg.contains("501") {
                throw NSError(
                    domain: "Lever",
                    code: 404,
                    userInfo: [NSLocalizedDescriptionKey: L("当前电脑端版本暂不支持重置上下文，请升级桌面端或切到「话题」模式开启新线程", "This Desktop version does not support context reset yet. Update Desktop or use Topic mode to start a fresh thread.")]
                )
            }
            throw error
        }
    }

    func undoSessionContextReset(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        resetId: String
    ) async throws -> ArchiveRecord {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或不可写", "Device is offline or read-only")])
        }
        let updated: PeerIndex.Session = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/context-reset/undo",
            body: UndoContextResetInput(resetId: resetId)
        )
        applySessionContextResetsInPlace(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: isPrivate,
            sessionId: sessionId,
            resets: updated.contextResets
        )
        return updated.record
    }

    func forkSession(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        sessionId: String,
        upToRunId: String?
    ) async throws -> ArchiveRecord {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或不可写", "Device is offline or read-only")])
        }
        let view: ForkSessionViewResponse = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/fork",
            body: ForkSessionInput(upToRunId: upToRunId, workingCopyId: nil)
        )
        var rec = view.session.record
        if isPrivate {
            rec.privateFlag = true
        }
        var indexRecords = indexByDevice[deviceId] ?? []
        if let idx = indexRecords.firstIndex(where: { $0.kind == "session" && $0.id == rec.id }) {
            indexRecords[idx] = rec
        } else {
            indexRecords.append(rec)
        }
        indexByDevice[deviceId] = indexRecords
        db.upsertRecords(scope: "index:\(deviceId)", records: [rec])
        recordLocalIndexOverlayMutation(deviceId: deviceId, record: rec)
        invalidateDerivedProjections(deviceId: deviceId)

        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        var chatRecs = chatRecordsByKey[key] ?? []
        if let idx = chatRecs.firstIndex(where: { $0.kind == "session" && $0.id == rec.id }) {
            chatRecs[idx] = rec
        } else {
            chatRecs.append(rec)
        }
        chatRecordsByKey[key] = chatRecs
        db.upsertRecords(scope: "chat:\(key)", records: [rec])
        invalidateChatCache(forKey: key)
        return rec
    }

    func fetchInheritedRuns(
        deviceId: String,
        sessionId: String
    ) async throws -> InheritedRunsResponse {
        guard let sPath = spacePath, !sessionId.isEmpty else {
            throw NSError(domain: "Lever", code: 1, userInfo: [NSLocalizedDescriptionKey: L("当前设备不可用", "Device unavailable")])
        }
        return try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/inherited-runs"
        )
    }

    func answerRemoteDelegationRequest(
        parentDeviceId: String,
        chatId: String,
        isPrivate: Bool,
        remoteRowId: String,
        requestId: String,
        answer: RequestAnswer,
        allowRun: Bool = false
    ) async {
        guard let sPath = spacePath, hasNativeOwner(parentDeviceId), !remoteRowId.isEmpty else { return }
        Haptics.light()
        struct RemoteAnswerBody: Encodable {
            let requestId: String
            let answer: RequestAnswer
            let allowRun: Bool?
        }
        do {
            let _: [String: Bool] = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(parentDeviceId)/delegations/remote/\(urlEncode(remoteRowId))/answer",
                body: RemoteAnswerBody(
                    requestId: requestId,
                    answer: answer,
                    allowRun: allowRun ? true : nil
                )
            )
            let key = chatKey(deviceId: parentDeviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatDelegations(deviceId: parentDeviceId, chatId: chatId, isPrivate: isPrivate)
            await refreshChatByKey(key, spacePath: sPath, showLoading: false)
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    struct DelegationPeekPayload: Equatable {
        let runs: [ArchiveRecord]
        let requestsByRun: [String: [ArchiveRecord]]
        let effectiveDeviceId: String
        let canEnterFullChat: Bool
        let isTopic: Bool
    }

    func fetchDelegationPeekPayload(
        parentDeviceId: String,
        target: DelegationTargetSpec,
        remoteRowId: String? = nil
    ) async throws -> DelegationPeekPayload {
        guard let sPath = spacePath else { throw LeverCoreError.message(L("尚未连接工作区", "Workspace not connected")) }
        let targetDevice = (target.deviceId?.isEmpty == false) ? target.deviceId! : parentDeviceId
        let isPairedTargetHost = hostDevices.contains { $0.id == targetDevice && !$0.revoked }

        if isPairedTargetHost && hasNativeOwner(targetDevice) && !target.chatId.isEmpty {
            let isTopic = target.topic == true || (!target.sessionId.isEmpty && target.sessionId != target.chatId)
            let resourcePath: String
            if target.topic == true && !target.sessionId.isEmpty {
                resourcePath = "\(sPath)/nodes/\(targetDevice)/sessions/\(urlEncode(target.sessionId))/runs?limit=20&steps=lazy"
            } else {
                resourcePath = "\(sPath)/nodes/\(targetDevice)/chats/\(urlEncode(target.chatId))?limit=20&steps=lazy"
            }
            if let history: PeerHistory = try? await bridge.request("GET", path: resourcePath) {
                var runs = (history.runs ?? []).map(\.record).filter { $0.superseded != true }
                if !target.sessionId.isEmpty {
                    let sessionMatches = runs.filter { $0.sessionId == target.sessionId }
                    if !sessionMatches.isEmpty {
                        runs = sessionMatches
                    }
                }
                runs.sort {
                    let ls = $0.sequence ?? 0
                    let rs = $1.sequence ?? 0
                    if ls != rs { return ls < rs }
                    return LeverDate.timestamp($0.createdAt) < LeverDate.timestamp($1.createdAt)
                }
                var reqsByRun: [String: [ArchiveRecord]] = [:]
                for req in (history.requests ?? []).map(\.record) {
                    if let rid = req.runId {
                        reqsByRun[rid, default: []].append(req)
                    }
                }
                let resolvedTopic: Bool = {
                    if let t = target.topic { return t }
                    if let sess = history.session, sess.kind == "topic" { return true }
                    if let sess = history.sessions?.first(where: { $0.id == target.sessionId }), sess.kind == "topic" {
                        return true
                    }
                    return false
                }()
                let chatExistsInIndex = mergedIndex(for: targetDevice).contains { $0.kind == "chat" && $0.id == target.chatId }
                return DelegationPeekPayload(
                    runs: runs,
                    requestsByRun: reqsByRun,
                    effectiveDeviceId: targetDevice,
                    canEnterFullChat: chatExistsInIndex || !runs.isEmpty,
                    isTopic: resolvedTopic && isTopic
                )
            }
        }

        if let rowId = remoteRowId, !rowId.isEmpty, hasNativeOwner(parentDeviceId) {
            let remoteResp: RemoteDelegationRunsResponse = try await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(parentDeviceId)/delegations/remote/\(urlEncode(rowId))/runs"
            )
            let runs = remoteResp.runs.map(\.record).sorted {
                LeverDate.timestamp($0.createdAt) < LeverDate.timestamp($1.createdAt)
            }
            var reqsByRun: [String: [ArchiveRecord]] = [:]
            for req in (remoteResp.requests ?? []).map(\.record) {
                if let rid = req.runId {
                    reqsByRun[rid, default: []].append(req)
                } else if let lastId = runs.last?.id {
                    reqsByRun[lastId, default: []].append(req)
                }
            }
            return DelegationPeekPayload(
                runs: runs,
                requestsByRun: reqsByRun,
                effectiveDeviceId: parentDeviceId,
                canEnterFullChat: false,
                isTopic: target.topic == true
            )
        }

        if !target.runId.isEmpty, isPairedTargetHost, hasNativeOwner(targetDevice) {
            let runDTO: PeerHistory.Run = try await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(targetDevice)/runs/\(urlEncode(target.runId))"
            )
            let run = runDTO.record
            var reqsByRun: [String: [ArchiveRecord]] = [:]
            if runDTO.status == "waiting_user" || runDTO.status == "running" || runDTO.status == "starting" {
                let pending: [PeerHistory.Request] = (try? await bridge.request(
                    "GET",
                    path: "\(sPath)/nodes/\(targetDevice)/runs/\(urlEncode(target.runId))/requests"
                )) ?? []
                for req in pending.map(\.record) {
                    reqsByRun[run.id, default: []].append(req)
                }
            }
            return DelegationPeekPayload(
                runs: [run],
                requestsByRun: reqsByRun,
                effectiveDeviceId: targetDevice,
                canEnterFullChat: !target.chatId.isEmpty,
                isTopic: target.topic == true
            )
        }

        throw LeverCoreError.message(L("暂无法加载该委派对话详情", "Unable to load delegation details"))
    }

    // MARK: - Clarify Request, Cancel Auto-Retry, Rename Conversation, Script Decisions

    private struct ClarifyRequestBody: Encodable {
        let question: String
    }

    private struct RenameConversationBody: Encodable {
        let title: String
        let topicId: String?
    }

    private struct EmptyBody: Encodable {}

    private func upsertRecordInChatCache(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        record: ArchiveRecord
    ) {
        var rec = record
        if isPrivate { rec.privateFlag = true }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        if var records = chatRecordsByKey[key] {
            if let idx = records.firstIndex(where: { $0.kind == rec.kind && $0.id == rec.id }) {
                records[idx] = rec
            } else {
                records.append(rec)
            }
            chatRecordsByKey[key] = records
            db.upsertRecords(scope: "chat:\(key)", records: [rec])
            invalidateChatCache(forKey: key)
        }
        if var indexRecords = indexByDevice[deviceId],
           let idx = indexRecords.firstIndex(where: { $0.kind == rec.kind && $0.id == rec.id }) {
            indexRecords[idx] = rec
            indexByDevice[deviceId] = indexRecords
            db.upsertRecords(scope: "index:\(deviceId)", records: [rec])
            invalidateDerivedProjections(deviceId: deviceId)
        }
    }

    func clarifyRequest(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        requestId: String,
        question: String
    ) async throws -> ArchiveRecord {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !requestId.isEmpty else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let trimmed = question.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else {
            throw LeverCoreError.message(L("请输入追问内容", "Enter a clarification question"))
        }
        let updated: PeerHistory.Request = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/requests/\(urlEncode(requestId))/clarify",
            body: ClarifyRequestBody(question: trimmed)
        )
        let rec = updated.record
        upsertRecordInChatCache(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, record: rec)
        applyOverviewRequestUpdate(deviceId: deviceId, record: rec)
        return rec
    }

    private struct OKResponse: Decodable {
        let ok: Bool?
    }

    func retryChannelReply(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        runId: String,
        confirmUnknown: Bool = false
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !runId.isEmpty else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let _: OKResponse = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/runs/\(urlEncode(runId))/channel-reply/retry",
            body: ChannelRetryBody(confirmUnknown: confirmUnknown ? true : nil)
        )
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        await refreshChatByKey(key, forceFresh: true)
    }

    func fetchChannelSummaries(deviceId: String) async throws -> [ChannelSummarySpec] {
        guard let sPath = spacePath, !deviceId.isEmpty else {
            return []
        }
        return try await bridge.request(
            "GET",
            path: "\(sPath)/nodes/\(deviceId)/channels/summary"
        )
    }

    func cancelAutoRetry(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        runId: String
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !runId.isEmpty else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let updated: PeerHistory.Run = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/runs/\(urlEncode(runId))/cancel-retry",
            body: EmptyBody()
        )
        upsertRecordInChatCache(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, record: updated.record)
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        await refreshChatByKey(key, forceFresh: true)
    }

    @discardableResult
    func actOnRunNotifications(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        runId: String,
        items: [NotificationActItemBody],
        note: String? = nil
    ) async throws -> Bool {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !runId.isEmpty else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        guard !items.isEmpty else { return false }
        let trimmedNote = note?.trimmingCharacters(in: .whitespacesAndNewlines)
        let body = NotificationActBody(
            commandId: "notif-act:\(UUID().uuidString.lowercased())",
            items: items,
            note: (trimmedNote?.isEmpty == false) ? trimmedNote : nil
        )
        let result: NotificationActResponse = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/runs/\(urlEncode(runId))/notifications/act",
            body: body
        )
        let dismissed = result.dismissed == true
        upsertRecordInChatCache(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, record: result.sourceRun.record)
        if !dismissed && !result.run.id.isEmpty && result.run.id != result.sourceRun.id {
            upsertRecordInChatCache(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate, record: result.run.record)
        }
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        await refreshChatByKey(key, forceFresh: true)
        return dismissed
    }

    func renameConversation(
        deviceId: String,
        chatId: String,
        isPrivate: Bool,
        topicId: String?,
        title: String
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId), !chatId.isEmpty else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, trimmed.count <= 120 else {
            throw LeverCoreError.message(L("请输入 1~120 字的单行标题", "Enter a single-line title of 1-120 characters"))
        }
        let rawTopic = (topicId?.isEmpty == false) ? topicId : nil
        let key = chatKey(deviceId: deviceId, chatId: chatId, isPrivate: isPrivate)
        let isMainTarget: Bool = {
            guard let rawTopic else { return true }
            if let sess = (indexByDevice[deviceId] ?? []).first(where: { $0.kind == "session" && $0.id == rawTopic }) {
                return sess.type == "main"
            }
            if let sess = (chatRecordsByKey[key] ?? []).first(where: { $0.kind == "session" && $0.id == rawTopic }) {
                return sess.type == "main"
            }
            return false
        }()
        let wireTopicId = isMainTarget ? nil : rawTopic
        let _: Bool = try await bridge.request(
            "PUT",
            path: "\(sPath)/nodes/\(deviceId)/chats/\(urlEncode(chatId))/title",
            body: RenameConversationBody(title: trimmed, topicId: wireTopicId)
        )

        if var indexRecords = indexByDevice[deviceId] {
            var changed: [ArchiveRecord] = []
            for idx in indexRecords.indices {
                let rec = indexRecords[idx]
                let matches = isMainTarget
                    ? ((rec.kind == "chat" && rec.id == chatId)
                        || (rec.kind == "session" && rec.chatId == chatId && rec.type == "main"))
                    : (rec.kind == "session" && rec.id == wireTopicId)
                if matches {
                    indexRecords[idx].title = trimmed
                    changed.append(indexRecords[idx])
                }
            }
            if !changed.isEmpty {
                indexByDevice[deviceId] = indexRecords
                db.upsertRecords(scope: "index:\(deviceId)", records: changed)
                invalidateDerivedProjections(deviceId: deviceId)
            }
        }
        if var records = chatRecordsByKey[key] {
            var changed: [ArchiveRecord] = []
            for idx in records.indices {
                let rec = records[idx]
                let matches = isMainTarget
                    ? ((rec.kind == "chat" && rec.id == chatId)
                        || (rec.kind == "session" && rec.chatId == chatId && rec.type == "main"))
                    : (rec.kind == "session" && rec.id == wireTopicId)
                if matches {
                    records[idx].title = trimmed
                    changed.append(records[idx])
                }
            }
            if !changed.isEmpty {
                chatRecordsByKey[key] = records
                db.upsertRecords(scope: "chat:\(key)", records: changed)
                invalidateChatCache(forKey: key)
            }
        }
        scheduleTargetedIndexSync(deviceId: deviceId)
    }

    func refreshScriptDecisions() async {
        guard isPaired, let sPath = spacePath else {
            scriptDecisionsByDevice = [:]
            return
        }
        let adminHosts = devices.filter { dev in
            dev.online && dev.node?.accessLevel == "admin" && hasNativeOwner(dev.id)
        }
        if adminHosts.isEmpty {
            if !scriptDecisionsByDevice.isEmpty {
                scriptDecisionsByDevice = [:]
            }
            return
        }
        var updated: [String: [ScriptDecision]] = [:]
        await withTaskGroup(of: (String, [ScriptDecision]?).self) { group in
            for dev in adminHosts {
                let devId = dev.id
                let path = "\(sPath)/nodes/\(devId)/script/decisions?status=pending"
                group.addTask { [bridge] in
                    let list: [ScriptDecision]? = try? await bridge.request("GET", path: path)
                    return (devId, list)
                }
            }
            for await (devId, list) in group {
                if let list {
                    let pending = list.filter { $0.status == "pending" }
                    if !pending.isEmpty {
                        updated[devId] = pending
                    }
                } else if let prev = scriptDecisionsByDevice[devId] {
                    updated[devId] = prev
                }
            }
        }
        if scriptDecisionsByDevice != updated {
            scriptDecisionsByDevice = updated
        }
    }

    func answerScriptDecision(
        deviceId: String,
        decisionId: String,
        allow: Bool,
        selected: String? = nil
    ) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let busyKey = "\(deviceId):\(decisionId)"
        busyScriptDecisionIds.insert(busyKey)
        defer { busyScriptDecisionIds.remove(busyKey) }
        let _: ScriptDecision = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/script/decisions/\(urlEncode(decisionId))/answer",
            body: ScriptDecisionAnswer(allow: allow, selected: selected, note: nil)
        )
        scriptDecisionsByDevice[deviceId]?.removeAll { $0.id == decisionId }
        if scriptDecisionsByDevice[deviceId]?.isEmpty == true {
            scriptDecisionsByDevice.removeValue(forKey: deviceId)
        }
    }

    func withdrawScriptDecision(deviceId: String, decisionId: String) async throws {
        guard let sPath = spacePath, hasNativeOwner(deviceId) else {
            throw LeverCoreError.message(L("当前设备离线或不可写", "Device is offline or read-only"))
        }
        let busyKey = "\(deviceId):\(decisionId)"
        busyScriptDecisionIds.insert(busyKey)
        defer { busyScriptDecisionIds.remove(busyKey) }
        let _: ScriptDecision = try await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/script/decisions/\(urlEncode(decisionId))/withdraw",
            body: EmptyBody()
        )
        scriptDecisionsByDevice[deviceId]?.removeAll { $0.id == decisionId }
        if scriptDecisionsByDevice[deviceId]?.isEmpty == true {
            scriptDecisionsByDevice.removeValue(forKey: deviceId)
        }
    }

    /// Resolves a conversation link from Notes (`openConversation`) into a navigable chat or topic destination.
    func resolveNoteConversationTarget(
        deviceId: String,
        sessionId: String,
        chatId: String?,
        kind: String
    ) -> (chatRoute: ChatRoute?, topicRoute: TopicRoute?) {
        let records = indexByDevice[deviceId] ?? []
        let session = records.first(where: { $0.kind == "session" && $0.id == sessionId })
        let resolvedChatId = (chatId?.isEmpty == false ? chatId : nil) ?? session?.chatId ?? (kind == "chat" ? sessionId : nil)
        let chat = resolvedChatId.flatMap { cid in
            records.first(where: { $0.kind == "chat" && $0.id == cid })
        }
        let resolvedAgentId = session?.agentId ?? chat?.agentId ?? ""
        let isPrivate = session?.isPrivate ?? chat?.isPrivate ?? false
        guard !resolvedAgentId.isEmpty, let cid = resolvedChatId, !cid.isEmpty else {
            return (nil, nil)
        }
        if kind == "topic" || session?.type == "topic" {
            let sid = session?.id ?? sessionId
            return (nil, TopicRoute(deviceId: deviceId, agentId: resolvedAgentId, chatId: cid, isPrivate: isPrivate, topicId: sid))
        }
        return (ChatRoute(deviceId: deviceId, agentId: resolvedAgentId, chatId: cid, isPrivate: isPrivate, initialTopicId: nil), nil)
    }

    // MARK: - Idle Session Return Recap

    func sessionRecap(deviceId: String, sessionId: String) -> SessionRecap? {
        guard !deviceId.isEmpty, !sessionId.isEmpty else { return nil }
        return sessionRecapsByKey["\(deviceId):\(sessionId)"]
    }

    func ensureSessionRecap(deviceId: String, sessionId: String) async {
        guard !deviceId.isEmpty, !sessionId.isEmpty, let sPath = spacePath else { return }
        let key = "\(deviceId):\(sessionId)"
        let encoded = urlEncode(sessionId)
        do {
            let emptyBody: [String: String] = [:]
            let res: SessionRecapEnsureResult = try await bridge.request(
                "POST",
                path: "\(sPath)/nodes/\(deviceId)/sessions/\(encoded)/recap/ensure",
                body: emptyBody
            )
            if let recap = res.recap, (recap.dismissedAt ?? "").isEmpty, !recap.recap.isEmpty {
                sessionRecapsByKey[key] = recap
            } else if res.generating == true {
                try? await Task.sleep(for: .seconds(2))
                if let fetched: SessionRecapResponse = try? await bridge.request(
                    "GET",
                    path: "\(sPath)/nodes/\(deviceId)/sessions/\(encoded)/recap"
                ), let recap = fetched.recap, (recap.dismissedAt ?? "").isEmpty, !recap.recap.isEmpty {
                    sessionRecapsByKey[key] = recap
                }
            }
        } catch {
            // Silently ignore on older or unconfigured hosts.
        }
    }

    func dismissSessionRecap(deviceId: String, sessionId: String) async {
        guard !deviceId.isEmpty, !sessionId.isEmpty else { return }
        sessionRecapsByKey.removeValue(forKey: "\(deviceId):\(sessionId)")
        guard let sPath = spacePath else { return }
        let emptyBody: [String: String] = [:]
        let _: [String: Bool]? = try? await bridge.request(
            "POST",
            path: "\(sPath)/nodes/\(deviceId)/sessions/\(urlEncode(sessionId))/recap/dismiss",
            body: emptyBody
        )
    }
}
