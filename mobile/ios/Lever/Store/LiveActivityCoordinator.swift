import ActivityKit
import Foundation
import UIKit

struct PushTargets: Codable, Equatable, Sendable {
    var cloud: Bool? = nil
    var directHostIds: [String] = []

    var anyAvailable: Bool { (cloud == true) || !directHostIds.isEmpty }

    func supports(scope: String) -> Bool {
        if scope == "cloud" || scope.hasPrefix("cloud:") {
            return cloud == true
        }
        if scope.hasPrefix("direct:") {
            let hostId = String(scope.dropFirst("direct:".count))
            return directHostIds.contains(hostId)
        }
        return false
    }
}

struct LiveActivityDiagnostics: Equatable {
    var hasStartToken: Bool = false
    var startTokenSynced: Bool = false
    var activeCount: Int = 0
    var activeTokenSyncedCount: Int = 0
    var lastError: String? = nil
}

enum LeverBackgroundApproval {
    @MainActor
    static func withBackgroundTask(name: String, operation: @escaping @MainActor () async -> Void) async {
        let app = UIApplication.shared
        var bgId: UIBackgroundTaskIdentifier = .invalid
        bgId = app.beginBackgroundTask(withName: name) {
            if bgId != .invalid {
                app.endBackgroundTask(bgId)
                bgId = .invalid
            }
        }
        defer {
            if bgId != .invalid {
                app.endBackgroundTask(bgId)
                bgId = .invalid
            }
        }
        await operation()
    }

    static func submitDirectAnswer(
        spaceId: String?,
        deviceId: String,
        chatId: String,
        sessionId: String,
        requestId: String,
        allow: Bool,
        optionId: String?
    ) async -> Bool {
        guard !deviceId.isEmpty, !requestId.isEmpty else { return false }
        LeverBridge.shared.start()
        let status = try? await LeverBridge.shared.status()
        guard status?.paired == true else { return false }
        let intent = CommandIntent(
            privateFlag: nil,
            id: UUID().uuidString.lowercased(),
            kind: "answer",
            deviceId: deviceId,
            agentId: nil,
            workingCopyId: nil,
            chatId: chatId.isEmpty ? nil : chatId,
            sessionId: sessionId.isEmpty ? nil : sessionId,
            runId: nil,
            requestId: requestId,
            operation: nil,
            delivery: nil,
            text: nil,
            selection: nil,
            answer: RequestAnswer(allow: allow, optionId: optionId, answers: nil)
        )
        let base = "/api/nodes/\(deviceId)"
        do {
            let _: CommandReceipt = try await LeverBridge.shared.request(
                "POST",
                path: "\(base)/requests/\(requestId)/answer",
                body: PeerCommandBody(intent: intent)
            )
            return true
        } catch {
            if let _: CommandReceipt = try? await LeverBridge.shared.request(
                "GET",
                path: "\(base)/commands/\(intent.id)"
            ) {
                return true
            }
            return false
        }
    }

    static func submitNotificationApproval(leverPayload: String, allow: Bool) async -> Bool {
        LeverBridge.shared.start()
        guard let notice = try? await LeverBridge.shared.openPush(payload: leverPayload),
              let requestId = notice.requestId, !requestId.isEmpty else {
            return false
        }
        let optionId = allow ? notice.allowOptionId : notice.denyOptionId
        return await submitDirectAnswer(
            spaceId: notice.spaceId,
            deviceId: notice.deviceId,
            chatId: notice.chatId ?? "",
            sessionId: notice.sessionId ?? "",
            requestId: requestId,
            allow: allow,
            optionId: optionId
        )
    }
}

@MainActor
final class LiveActivityCoordinator {
    static let shared = LiveActivityCoordinator()

    typealias Live = Activity<LeverActivityAttributes>

    weak var store: LeverStore?

    private static let activeStaleInterval: TimeInterval = 4 * 3600
    private static let activeRenewThreshold: TimeInterval = 2 * 3600
    private static let finishingStaleInterval: TimeInterval = 5 * 60

    struct Snapshot: Equatable {
        let scope: String
        let attributes: LeverActivityAttributes
        let state: LeverActivityAttributes.ContentState
    }

    private struct Desired: Equatable {
        var enabled: Bool = false
        var snapshotsByScope: [String: Snapshot] = [:]
        var pushTargets: PushTargets = PushTargets()
        var locale: String = AppLocalization.shared.languageTag
    }

    private var desired = Desired()
    private var hasReconciledOnce = false
    private var lastAppliedAt: Date = .distantPast
    private var lastAppliedLocale: String? = nil
    private var registeredTokenDataById: [String: Data] = [:]
    private var revision = 0
    private var worker: Task<Void, Never>?
    private var startTokenTask: Task<Void, Never>?
    private var activityUpdatesTask: Task<Void, Never>?
    private var tokenTasksById: [String: Task<Void, Never>] = [:]
    private var stateTasksById: [String: Task<Void, Never>] = [:]
    private var registeredTokensById: [String: String] = [:]
    private var registeredStartToken: String?
    private var startRetryAfter = Date.distantPast
    private var retryAfterById: [String: Date] = [:]
    private var observersStarted = false
    private var protectedDataObserver: NSObjectProtocol? = nil
    private var pendingStartToken: Data? = nil

    private(set) var diagnostics = LiveActivityDiagnostics()
    var onDiagnosticsChanged: ((LiveActivityDiagnostics) -> Void)?

    private init() {
        LeverLiveActivityHooks.onDismissActivities = { dismissed in
            await MainActor.run {
                LiveActivityCoordinator.shared.handleDismissedFromIntent(dismissed)
            }
        }
        LeverLiveActivityHooks.onAnswerApproval = { deviceId, chatId, sessionId, requestId, allow, optionId in
            await LiveActivityCoordinator.shared.handleApprovalFromIntent(
                deviceId: deviceId,
                chatId: chatId,
                sessionId: sessionId,
                requestId: requestId,
                allow: allow,
                optionId: optionId
            )
        }
    }

    func handleApprovalFromIntent(
        deviceId: String,
        chatId: String,
        sessionId: String,
        requestId: String,
        allow: Bool,
        optionId: String?
    ) async {
        await withBackgroundTask(name: "lever.la.approve") {
            let ok: Bool
            if let store = self.store {
                ok = await store.performLiveActivityApproval(
                    deviceId: deviceId,
                    chatId: chatId,
                    sessionId: sessionId,
                    requestId: requestId,
                    allow: allow,
                    optionId: optionId
                )
            } else {
                ok = await LeverBackgroundApproval.submitDirectAnswer(
                    spaceId: nil,
                    deviceId: deviceId,
                    chatId: chatId,
                    sessionId: sessionId,
                    requestId: requestId,
                    allow: allow,
                    optionId: optionId
                )
            }
            guard ok else { return }
            for activity in Live.activities where activity.content.state.focusRequestId == requestId {
                var next = activity.content.state
                next.focusRequestId = nil
                next.focusRequestKind = nil
                next.focusAllowOptionId = nil
                next.focusDenyOptionId = nil
                let remainingWait = max(0, next.waitingCount - 1)
                let updated = LeverActivityAttributes.ContentState(
                    phase: remainingWait > 0 ? .waitingUser : .running,
                    runningCount: next.runningCount + (allow ? 1 : 0),
                    waitingCount: remainingWait,
                    completedCount: next.completedCount,
                    failedCount: next.failedCount,
                    startedAt: next.startedAt,
                    focusAgent: next.focusAgent,
                    focusTitle: allow ? L("已允许，继续执行中…", "Allowed, continuing…") : L("已拒绝操作", "Action denied"),
                    focusDevice: next.focusDevice,
                    focusChat: next.focusChat,
                    focusAgentId: next.focusAgentId,
                    focusTopic: next.focusTopic
                )
                let content = ActivityContent(
                    state: updated,
                    staleDate: Date().addingTimeInterval(Self.activeStaleInterval)
                )
                await activity.update(content)
            }
        }
    }

    func activeScopes() -> Set<String> {
        var scopes = Set<String>()
        for activity in Live.activities where activity.activityState == .active || activity.activityState == .stale {
            scopes.insert(Self.canonicalScope(activity.attributes.space))
        }
        return scopes
    }

    func hasActiveActivity(forScope scope: String) -> Bool {
        let canonical = Self.canonicalScope(scope)
        return Live.activities.contains {
            ($0.activityState == .active || $0.activityState == .stale)
                && Self.canonicalScope($0.attributes.space) == canonical
        }
    }

    var hasAnyActiveActivity: Bool {
        Live.activities.contains { $0.activityState == .active || $0.activityState == .stale }
    }

    static func canonicalScope(_ raw: String) -> String {
        if raw.hasPrefix("direct:") || raw == "lan" || raw.hasPrefix("lan:") {
            return raw
        }
        if raw == "cloud" || raw.hasPrefix("cloud:") {
            return "cloud"
        }
        return "cloud"
    }

    private static func isModeEnabledInDefaults() -> Bool {
        if let raw = UserDefaults.standard.string(forKey: "lever.liveActivityMode") {
            return raw != LiveActivityMode.off.rawValue
        }
        if UserDefaults.standard.object(forKey: "lever.lockScreenProgress") != nil {
            return UserDefaults.standard.bool(forKey: "lever.lockScreenProgress")
        }
        return true
    }

    /// Starts long-lived ActivityKit observers immediately at process launch
    /// (including background Push-to-Start cold launches without any SwiftUI Scene).
    func startBackgroundObservers() {
        guard !observersStarted else { return }
        observersStarted = true

        LeverBridge.shared.start()

        if protectedDataObserver == nil {
            protectedDataObserver = NotificationCenter.default.addObserver(
                forName: UIApplication.protectedDataDidBecomeAvailableNotification,
                object: nil,
                queue: .main
            ) { [weak self] _ in
                Task { @MainActor [weak self] in
                    guard let self, let token = self.pendingStartToken else { return }
                    self.pendingStartToken = nil
                    await self.registerStartTokenWithRetry(token)
                }
            }
        }

        activityUpdatesTask = Task { [weak self] in
            for await activity in Live.activityUpdates {
                guard !Task.isCancelled, let self else { return }
                self.attachObservers(for: activity)
            }
        }

        startTokenTask = Task { [weak self] in
            for await token in Live.pushToStartTokenUpdates {
                guard !Task.isCancelled, let self else { return }
                await self.registerStartTokenWithRetry(token)
            }
        }

        for activity in Live.activities {
            attachObservers(for: activity)
        }

        if let rawToken = Live.pushToStartToken {
            Task { [weak self] in
                await self?.registerStartTokenWithRetry(rawToken)
            }
        }
        publishDiagnostics()
    }

    func reconcile(
        enabled: Bool,
        snapshotsByScope: [String: Snapshot],
        pushTargets: PushTargets
    ) {
        startBackgroundObservers()
        let nextDesired = Desired(
            enabled: enabled,
            snapshotsByScope: snapshotsByScope,
            pushTargets: pushTargets,
            locale: AppLocalization.shared.languageTag
        )
        let now = Date()
        let needsPeriodicRenew = !nextDesired.snapshotsByScope.isEmpty && now.timeIntervalSince(lastAppliedAt) >= 600
        if hasReconciledOnce && desired == nextDesired && !needsPeriodicRenew {
            return
        }
        hasReconciledOnce = true
        desired = nextDesired
        revision &+= 1
        guard worker == nil else { return }
        worker = Task { [weak self] in
            guard let self else { return }
            var done: Int
            repeat {
                done = self.revision
                await self.apply()
                self.lastAppliedAt = Date()
            } while done != self.revision
            self.worker = nil
        }
    }

    private func apply() async {
        let currentDesired = desired
        let liveActivities = Live.activities.filter { $0.activityState == .active || $0.activityState == .stale }

        // Sync Push-to-Start token lifecycle whenever at least one Cloud/Direct target has push.
        if currentDesired.enabled && currentDesired.pushTargets.anyAvailable {
            if let rawToken = Live.pushToStartToken, Date() >= startRetryAfter {
                await registerStartTokenWithRetry(rawToken, maxAttempts: 1)
            }
        } else if registeredStartToken != nil || (!currentDesired.enabled && Live.pushToStartToken != nil) {
            await unregisterStartToken()
        }

        if !currentDesired.enabled {
            for item in Live.activities {
                detachObservers(for: item.id)
                await item.end(nil, dismissalPolicy: .immediate)
                await unregisterActivity(id: item.id, scope: item.attributes.space)
            }
            publishDiagnostics()
            return
        }

        // Group active activities by canonical scope ("cloud" or "direct:<hostId>").
        var byScope: [String: [Live]] = [:]
        for item in liveActivities {
            let scope = Self.canonicalScope(item.attributes.space)
            byScope[scope, default: []].append(item)
        }

        // Deduplicate multiple activities within the same scope (keep the newest).
        var primaryByScope: [String: Live] = [:]
        for (scope, list) in byScope {
            guard let kept = list.last else { continue }
            primaryByScope[scope] = kept
            for extra in list.dropLast() {
                detachObservers(for: extra.id)
                await extra.end(nil, dismissalPolicy: .immediate)
                await unregisterActivity(id: extra.id, scope: extra.attributes.space)
            }
        }

        let allScopes = Set(primaryByScope.keys).union(currentDesired.snapshotsByScope.keys)
        let isForeground = UIApplication.shared.applicationState == .active
        let activitiesAllowed = ActivityAuthorizationInfo().areActivitiesEnabled

        let localeChanged = lastAppliedLocale != nil && lastAppliedLocale != currentDesired.locale
        lastAppliedLocale = currentDesired.locale

        for scope in allScopes {
            let existing = primaryByScope[scope]
            let snapshot = currentDesired.snapshotsByScope[scope]
            let pushSupported = currentDesired.pushTargets.supports(scope: scope)

            // Never leave an unsupported/non-push activity running to inevitably turn stale.
            guard pushSupported else {
                if let existing {
                    detachObservers(for: existing.id)
                    await existing.end(nil, dismissalPolicy: .immediate)
                    await unregisterActivity(id: existing.id, scope: existing.attributes.space)
                }
                continue
            }

            guard let snapshot else {
                if let existing {
                    detachObservers(for: existing.id)
                    await existing.end(nil, dismissalPolicy: .immediate)
                    await unregisterActivity(id: existing.id, scope: existing.attributes.space)
                }
                continue
            }

            if snapshot.state.ended {
                if let existing {
                    // Two-Phase foreground display: update to completed/failed instead of
                    // immediately vanishing from the Dynamic Island.
                    let content = ActivityContent(
                        state: snapshot.state,
                        staleDate: Date().addingTimeInterval(Self.finishingStaleInterval)
                    )
                    if existing.content.state != snapshot.state || existing.activityState == .stale || localeChanged {
                        await existing.update(content)
                    }
                    attachObservers(for: existing)
                }
                continue
            }

            let targetStaleDate = Date().addingTimeInterval(Self.activeStaleInterval)
            let content = ActivityContent(state: snapshot.state, staleDate: targetStaleDate)

            if let existing {
                let remainingStale = existing.content.staleDate?.timeIntervalSinceNow ?? 0
                let needsRenew = remainingStale < Self.activeRenewThreshold
                if existing.content.state != snapshot.state || existing.activityState == .stale || needsRenew || localeChanged {
                    await existing.update(content)
                }
                attachObservers(for: existing)
            } else {
                guard isForeground, activitiesAllowed else { continue }
                if let created = try? Live.request(attributes: snapshot.attributes, content: content, pushType: .token) {
                    attachObservers(for: created)
                }
            }
        }

        publishDiagnostics()
    }

    private func attachObservers(for activity: Live) {
        let activityId = activity.id
        if activity.activityState == .dismissed || activity.activityState == .ended {
            detachObservers(for: activityId)
            Task { [weak self] in
                await self?.unregisterActivity(id: activityId, scope: activity.attributes.space)
            }
            return
        }

        if tokenTasksById[activityId] == nil {
            tokenTasksById[activityId] = Task { [weak self] in
                for await token in activity.pushTokenUpdates {
                    guard !Task.isCancelled, let self else { return }
                    await self.registerActivityTokenWithRetry(token, activity: activity)
                }
            }
        }

        if stateTasksById[activityId] == nil {
            stateTasksById[activityId] = Task { [weak self] in
                for await state in activity.activityStateUpdates {
                    guard !Task.isCancelled, let self else { return }
                    if state == .dismissed || state == .ended {
                        self.detachObservers(for: activityId)
                        await self.unregisterActivity(id: activityId, scope: activity.attributes.space)
                        self.publishDiagnostics()
                        return
                    }
                }
            }
        }

        if let token = activity.pushToken,
           registeredTokenDataById[activityId] != token,
           Date() >= (retryAfterById[activityId] ?? .distantPast) {
            Task { [weak self] in
                await self?.registerActivityTokenWithRetry(token, activity: activity)
                if let self, self.registeredTokensById[activityId] != nil {
                    self.registeredTokenDataById[activityId] = token
                }
            }
        }
    }

    private func detachObservers(for activityId: String) {
        tokenTasksById[activityId]?.cancel()
        tokenTasksById.removeValue(forKey: activityId)
        stateTasksById[activityId]?.cancel()
        stateTasksById.removeValue(forKey: activityId)
        registeredTokensById.removeValue(forKey: activityId)
        registeredTokenDataById.removeValue(forKey: activityId)
        retryAfterById.removeValue(forKey: activityId)
    }

    private func handleDismissedFromIntent(_ dismissed: [(id: String, scope: String)]) {
        for item in dismissed {
            detachObservers(for: item.id)
        }
        publishDiagnostics()
        Task { [weak self] in
            guard let self else { return }
            await self.withBackgroundTask(name: "lever.la.dismiss") {
                for item in dismissed {
                    await self.unregisterActivity(id: item.id, scope: item.scope)
                }
            }
        }
    }

    private struct LiveActivityBaselinePayload: Encodable {
        let phase: String
        let runningCount: Int
        let waitingCount: Int
        let completedCount: Int
        let failedCount: Int
        let startedAt: Int64
    }

    private struct LiveActivityRegisterPayload: Encodable {
        let activityId: String
        let token: String
        let scope: String
        let environment: String?
        let state: LiveActivityBaselinePayload
    }

    private func registerActivityTokenWithRetry(_ token: Data, activity: Live) async {
        guard Self.isModeEnabledInDefaults() else { return }
        guard activity.activityState == .active || activity.activityState == .stale else { return }
        let hexToken = token.map { String(format: "%02x", $0) }.joined()
        guard registeredTokensById[activity.id] != hexToken else { return }

        await withBackgroundTask(name: "lever.la.token") {
            let status = try? await LeverBridge.shared.status()
            guard status?.paired == true else { return }

            let scope = Self.canonicalScope(activity.attributes.space)
            let st = activity.content.state
            let body = LiveActivityRegisterPayload(
                activityId: activity.id,
                token: hexToken,
                scope: scope,
                environment: LeverAPNsEnvironment.current,
                state: LiveActivityBaselinePayload(
                    phase: st.phase.rawValue,
                    runningCount: st.runningCount,
                    waitingCount: st.waitingCount,
                    completedCount: st.completedCount,
                    failedCount: st.failedCount,
                    startedAt: st.startedAt ?? 0
                )
            )

            let delays: [UInt64] = [0, 2_000_000_000, 5_000_000_000]
            var lastErr: Error?
            for (idx, delay) in delays.enumerated() {
                if delay > 0 {
                    try? await Task.sleep(nanoseconds: delay)
                }
                guard !Task.isCancelled else { return }
                guard activity.activityState == .active || activity.activityState == .stale else { return }
                do {
                    try await LeverBridge.shared.requestVoid("PUT", path: "/native/push/live-activity", body: body)
                    self.registeredTokensById[activity.id] = hexToken
                    self.retryAfterById.removeValue(forKey: activity.id)
                    self.diagnostics.lastError = nil
                    self.publishDiagnostics()
                    return
                } catch {
                    lastErr = error
                    if case LeverCoreError.http(let code, _) = error, code == 503 || code == 403 || code == 400 {
                        break
                    }
                    if idx == delays.count - 1 {
                        break
                    }
                }
            }
            if let lastErr {
                self.retryAfterById[activity.id] = Date().addingTimeInterval(20)
                self.diagnostics.lastError = lastErr.localizedDescription
                self.publishDiagnostics()
            }
        }
    }

    private func unregisterActivity(id: String, scope: String) async {
        registeredTokensById.removeValue(forKey: id)
        await withBackgroundTask(name: "lever.la.unregister") {
            let status = try? await LeverBridge.shared.status()
            guard status?.paired == true else { return }
            let canonical = Self.canonicalScope(scope)
            try? await LeverBridge.shared.requestVoid("DELETE", path: "/native/push/live-activity", body: [
                "activityId": id,
                "scope": canonical,
            ])
        }
    }

    private func registerStartTokenWithRetry(_ token: Data, maxAttempts: Int = 3) async {
        guard Self.isModeEnabledInDefaults() else { return }
        let hexToken = token.map { String(format: "%02x", $0) }.joined()
        guard registeredStartToken != hexToken else {
            publishDiagnostics()
            return
        }
        // Defer Keychain reads when launched Before First Unlock (BFU) so we wait
        // for `protectedDataDidBecomeAvailableNotification` instead of probing a locked keychain.
        if !UIApplication.shared.isProtectedDataAvailable {
            pendingStartToken = token
            return
        }
        await withBackgroundTask(name: "lever.la.start-token") {
            let status: CoreStatus
            do {
                status = try await LeverBridge.shared.status()
            } catch {
                self.pendingStartToken = token
                return
            }
            guard status.paired else { return }
            let delays: [UInt64] = [0, 2_000_000_000, 5_000_000_000]
            let limit = max(1, min(maxAttempts, delays.count))
            var lastErr: Error?
            for idx in 0..<limit {
                if delays[idx] > 0 {
                    try? await Task.sleep(nanoseconds: delays[idx])
                }
                guard !Task.isCancelled else { return }
                do {
                    struct StartTokenPayload: Encodable {
                        let token: String
                        let environment: String?
                        let mode: String
                        let silenceDesktop: Bool
                    }
                    let savedMode = UserDefaults.standard.string(forKey: "lever.liveActivityMode") ?? LiveActivityMode.always.rawValue
                    let savedSilence = UserDefaults.standard.bool(forKey: "lever.liveActivitySilence")
                    let body = StartTokenPayload(
                        token: hexToken,
                        environment: LeverAPNsEnvironment.current,
                        mode: savedMode,
                        silenceDesktop: savedSilence
                    )
                    try await LeverBridge.shared.requestVoid("PUT", path: "/native/push/live-activity-start", body: body)
                    self.registeredStartToken = hexToken
                    self.startRetryAfter = .distantPast
                    self.diagnostics.lastError = nil
                    self.publishDiagnostics()
                    return
                } catch {
                    lastErr = error
                    if case LeverCoreError.http(let code, _) = error, code == 503 || code == 403 || code == 400 {
                        break
                    }
                }
            }
            if let lastErr {
                self.startRetryAfter = Date().addingTimeInterval(30)
                self.diagnostics.lastError = lastErr.localizedDescription
                self.publishDiagnostics()
            }
        }
    }

    private func unregisterStartToken() async {
        registeredStartToken = nil
        await withBackgroundTask(name: "lever.la.unreg-start") {
            let status = try? await LeverBridge.shared.status()
            guard status?.paired == true else { return }
            try? await LeverBridge.shared.requestVoid("DELETE", path: "/native/push/live-activity-start")
        }
        publishDiagnostics()
    }

    private func withBackgroundTask(name: String, operation: @escaping () async -> Void) async {
        let app = UIApplication.shared
        var bgId: UIBackgroundTaskIdentifier = .invalid
        bgId = app.beginBackgroundTask(withName: name) {
            if bgId != .invalid {
                app.endBackgroundTask(bgId)
                bgId = .invalid
            }
        }
        defer {
            if bgId != .invalid {
                app.endBackgroundTask(bgId)
                bgId = .invalid
            }
        }
        await operation()
    }

    private func publishDiagnostics() {
        let active = Live.activities.filter { $0.activityState == .active || $0.activityState == .stale }
        let synced = active.filter { registeredTokensById[$0.id] != nil }.count
        let next = LiveActivityDiagnostics(
            hasStartToken: Live.pushToStartToken != nil,
            startTokenSynced: registeredStartToken != nil,
            activeCount: active.count,
            activeTokenSyncedCount: synced,
            lastError: diagnostics.lastError
        )
        if next != diagnostics {
            diagnostics = next
            onDiagnosticsChanged?(next)
        }
    }
}

struct TrackedRunMeta: Equatable {
    let deviceId: String
    let runId: String
    let chatId: String
    let sessionId: String
    let agentId: String
    let agentName: String
    let title: String?
    let isTopic: Bool
    let startedAt: Date
}

extension LeverStore {
    private static func clipActivityText(_ raw: String?, limit: Int) -> String? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        if trimmed.count <= limit { return trimmed }
        return String(trimmed.prefix(limit - 1)) + "…"
    }

    func liveActivityScope(forHost hostId: String) -> String {
        // LAN-only hosts are not routed through Lever Cloud; never merge them into the
        // Cloud-managed "cloud" Live Activity where Cloud APNs would overwrite them.
        let isLANOnly = coreStatus.lanOnlyPeerIds?.contains(hostId) == true
            || hostDevices.first(where: { $0.id == hostId }).map { isLANOnlyPeer($0) } == true
        if isLANOnly {
            return pushTargets.directHostIds.contains(hostId) ? "direct:\(hostId)" : "lan"
        }
        // Lever Cloud aggregates all Cloud hosts under one unified "cloud"
        // Live Activity (matching Cloud Push-to-Start activities).
        if pushTargets.cloud == true {
            return "cloud"
        }
        return "direct:\(hostId)"
    }

    func updateLiveActivity() {
        let mode = liveActivityMode

        guard isPaired, mode != .off else {
            trackedActiveRunsByKey.removeAll()
            recentTerminalRuns.removeAll()
            activities.reconcile(enabled: false, snapshotsByScope: [:], pushTargets: pushTargets)
            return
        }

        let now = Date()
        // Keep foreground recent terminal runs for 25s (background completion dwell
        // is managed authoritatively by Cloud/Host for 90s).
        recentTerminalRuns = recentTerminalRuns.filter { now.timeIntervalSince($0.finishedAt) < 25 }

        struct ActiveCandidate {
            let scope: String
            let meta: TrackedRunMeta
            let isWaiting: Bool
        }

        var activeNowByKey: [String: ActiveCandidate] = [:]

        for host in hostDevices where host.online && !host.revoked {
            let scope = liveActivityScope(forHost: host.id)
            let index = indexByDevice[host.id] ?? []
            var agents: [String: ArchiveRecord] = [:]
            var sessions: [String: ArchiveRecord] = [:]
            for rec in index {
                switch rec.kind {
                case "agent":
                    if agents[rec.id] == nil { agents[rec.id] = rec }
                case "session":
                    if sessions[rec.id] == nil { sessions[rec.id] = rec }
                default:
                    break
                }
            }

            let runs = liveRunsByDevice[host.id] ?? chatRecordsByKey
                .filter { parseChatKey($0.key)?.deviceId == host.id }
                .flatMap { $0.value.filter { $0.kind == "run" } }

            for run in runs where run.superseded != true {
                guard let chat = run.chatId, let session = run.sessionId, let summary = sessions[session],
                      let agentId = summary.agentId, summary.chatId == chat else { continue }
                let runKey = "\(host.id):\(run.id)"
                let agentName = Self.clipActivityText(agents[agentId]?.title, limit: 24) ?? "Agent"
                let isTopic = summary.type == "topic"
                let title: String? = isTopic
                    ? (Self.clipActivityText(summary.title, limit: 34) ?? L("话题", "Topic"))
                    : nil
                let startedRaw = (run.startedAt?.isEmpty == false) ? run.startedAt : run.createdAt
                let started = LeverDate.parse(startedRaw) ?? now
                let meta = TrackedRunMeta(
                    deviceId: host.id,
                    runId: run.id,
                    chatId: chat,
                    sessionId: session,
                    agentId: agentId,
                    agentName: agentName,
                    title: title,
                    isTopic: isTopic,
                    startedAt: started
                )

                switch run.status {
                case "waiting_user", "paused":
                    activeNowByKey[runKey] = ActiveCandidate(scope: scope, meta: meta, isWaiting: true)
                case "starting", "running", "cancelling":
                    let waiting = (run.pendingCount ?? 0) > 0
                    activeNowByKey[runKey] = ActiveCandidate(scope: scope, meta: meta, isWaiting: waiting)
                case "completed":
                    if trackedActiveRunsByKey[runKey] != nil {
                        recordRecentTerminal(meta: meta, failed: false, at: now)
                    }
                case "failed", "interrupted", "cancelled":
                    if trackedActiveRunsByKey[runKey] != nil {
                        recordRecentTerminal(meta: meta, failed: true, at: now)
                    }
                default:
                    break
                }
            }
        }

        trackedActiveRunsByKey = activeNowByKey.mapValues(\.meta)

        // Group active & recent terminal runs by routing scope ("cloud" or "direct:<hostId>").
        var scopes = Set(activeNowByKey.values.map(\.scope))
        for term in recentTerminalRuns {
            scopes.insert(liveActivityScope(forHost: term.meta.deviceId))
        }

        let existingActiveScopes = scopes.isEmpty ? Set<String>() : activities.activeScopes()
        var snapshotsByScope: [String: LiveActivityCoordinator.Snapshot] = [:]
        for scope in scopes where pushTargets.supports(scope: scope) {
            let scopeActive = activeNowByKey.values.filter { $0.scope == scope }
            let scopeTerminals = recentTerminalRuns.filter { liveActivityScope(forHost: $0.meta.deviceId) == scope }

            let waitingList = scopeActive.filter(\.isWaiting).sorted { $0.meta.startedAt > $1.meta.startedAt }
            let runningList = scopeActive.filter { !$0.isWaiting }.sorted { $0.meta.startedAt > $1.meta.startedAt }
            let completedList = scopeTerminals.filter { !$0.failed }
            let failedList = scopeTerminals.filter(\.failed)
            let hasExisting = existingActiveScopes.contains(LiveActivityCoordinator.canonicalScope(scope))

            let phase: LeverActivityAttributes.ContentState.Phase?
            let focusMeta: TrackedRunMeta?
            switch mode {
            case .always:
                if let firstWait = waitingList.first {
                    phase = .waitingUser
                    focusMeta = firstWait.meta
                } else if let firstRun = runningList.first {
                    phase = .running
                    focusMeta = firstRun.meta
                } else if hasExisting, let firstFail = failedList.first {
                    phase = .failed
                    focusMeta = firstFail.meta
                } else if hasExisting, let firstDone = completedList.first {
                    phase = .completed
                    focusMeta = firstDone.meta
                } else {
                    phase = nil
                    focusMeta = nil
                }
            case .attention:
                if let firstWait = waitingList.first {
                    phase = .waitingUser
                    focusMeta = firstWait.meta
                } else if hasExisting, let firstFail = failedList.first {
                    phase = .failed
                    focusMeta = firstFail.meta
                } else if hasExisting, let firstDone = completedList.first {
                    phase = .completed
                    focusMeta = firstDone.meta
                } else {
                    phase = nil
                    focusMeta = nil
                }
            case .off:
                phase = nil
                focusMeta = nil
            }

            if let phase {
                let earliestStart = scopeActive.map(\.meta.startedAt).min() ?? focusMeta?.startedAt
                var focusReqId: String? = nil
                var focusReqKind: String? = nil
                var focusReqSessionId: String? = nil
                var focusAllowOptId: String? = nil
                var focusDenyOptId: String? = nil
                if phase == .waitingUser, let focus = focusMeta {
                    let publicRecs = chatRecordsByKey[chatKey(deviceId: focus.deviceId, chatId: focus.chatId, isPrivate: false)] ?? []
                    let privateRecs = chatRecordsByKey[chatKey(deviceId: focus.deviceId, chatId: focus.chatId, isPrivate: true)] ?? []
                    let chatRecs = privateRecs.isEmpty ? publicRecs : (publicRecs.isEmpty ? privateRecs : publicRecs + privateRecs)
                    let resolvedReqIds = Set(chatRecs.filter { $0.kind == "request" && $0.status != "pending" }.map(\.id))
                    let overviewReqs = (overviewRequestsByDevice[focus.deviceId] ?? []).filter { !resolvedReqIds.contains($0.id) }
                    let candidates = overviewReqs + chatRecs
                    if let pending = candidates.first(where: {
                        $0.kind == "request" && $0.runId == focus.runId && $0.status == "pending"
                    }) {
                        focusReqId = pending.id
                        focusReqKind = pending.type ?? "approval"
                        focusReqSessionId = pending.sessionId ?? focus.sessionId
                        if let allowOnceOpt = pending.allowOnce?.optionId, !allowOnceOpt.isEmpty {
                            focusAllowOptId = allowOnceOpt
                        } else if let firstAllow = pending.options?.first(where: { $0.allow == true }) {
                            focusAllowOptId = firstAllow.id
                        }
                        if let firstDeny = pending.options?.first(where: { $0.allow == false }) {
                            focusDenyOptId = firstDeny.id
                        }
                    }
                }
                let state = LeverActivityAttributes.ContentState(
                    phase: phase,
                    runningCount: runningList.count,
                    waitingCount: waitingList.count,
                    completedCount: completedList.count,
                    failedCount: failedList.count,
                    startedAt: earliestStart.map { Int64($0.timeIntervalSince1970) },
                    focusAgent: focusMeta?.agentName,
                    focusTitle: focusMeta?.title,
                    focusDevice: focusMeta?.deviceId,
                    focusChat: focusMeta?.chatId,
                    focusAgentId: focusMeta?.agentId,
                    focusTopic: focusMeta?.isTopic == true ? focusMeta?.sessionId : nil,
                    focusRequestId: focusReqId,
                    focusRequestKind: focusReqKind,
                    focusSessionId: focusReqSessionId,
                    focusAllowOptionId: focusAllowOptId,
                    focusDenyOptionId: focusDenyOptId
                )
                snapshotsByScope[scope] = LiveActivityCoordinator.Snapshot(
                    scope: scope,
                    attributes: LeverActivityAttributes(space: scope),
                    state: state
                )
            }
        }

        activities.reconcile(
            enabled: true,
            snapshotsByScope: snapshotsByScope,
            pushTargets: pushTargets
        )
    }

    private func recordRecentTerminal(meta: TrackedRunMeta, failed: Bool, at date: Date) {
        recentTerminalRuns.removeAll { $0.meta.deviceId == meta.deviceId && $0.meta.runId == meta.runId }
        recentTerminalRuns.insert(RecentTerminalRun(meta: meta, failed: failed, finishedAt: date), at: 0)
        if recentTerminalRuns.count > 20 {
            recentTerminalRuns = Array(recentTerminalRuns.prefix(20))
        }
    }
}
