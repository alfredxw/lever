import Darwin
import Network
import Observation
import SwiftUI
import UIKit
import UserNotifications

/// Keeps iPhone locked to portrait everywhere except while a full-screen viewer
/// (such as `FullScreenHTMLPreviewSheet`) explicitly acquires landscape support.
@MainActor
final class AppOrientationLock {
    static let shared = AppOrientationLock()

    private var landscapeTokens = Set<UUID>()

    var supportedMask: UIInterfaceOrientationMask {
        if UIDevice.current.userInterfaceIdiom != .phone {
            return .all
        }
        return landscapeTokens.isEmpty ? .portrait : .allButUpsideDown
    }

    func acquireLandscape() -> UUID {
        let token = UUID()
        landscapeTokens.insert(token)
        notifyOrientationUpdate()
        return token
    }

    func releaseLandscape(_ token: UUID) {
        guard landscapeTokens.remove(token) != nil else { return }
        if landscapeTokens.isEmpty {
            notifyOrientationUpdate()
            requestGeometry(.portrait)
        }
    }

    func setLandscape(_ landscape: Bool) {
        guard UIDevice.current.userInterfaceIdiom == .phone, !landscapeTokens.isEmpty else { return }
        notifyOrientationUpdate()
        requestGeometry(landscape ? .landscapeRight : .portrait)
    }

    private func activeWindowScene() -> UIWindowScene? {
        UIApplication.shared.connectedScenes
            .compactMap { $0 as? UIWindowScene }
            .first { $0.activationState == .foregroundActive }
            ?? UIApplication.shared.connectedScenes.compactMap { $0 as? UIWindowScene }.first
    }

    private func notifyOrientationUpdate() {
        guard let scene = activeWindowScene() else { return }
        for window in scene.windows {
            var vc = window.rootViewController
            while let current = vc {
                current.setNeedsUpdateOfSupportedInterfaceOrientations()
                vc = current.presentedViewController
            }
        }
    }

    private func requestGeometry(_ mask: UIInterfaceOrientationMask) {
        guard let scene = activeWindowScene() else { return }
        let preferences = UIWindowScene.GeometryPreferences.iOS(interfaceOrientations: mask)
        scene.requestGeometryUpdate(preferences) { _ in }
    }
}

final class LeverAppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    weak var store: LeverStore?
    private var bufferedPushPayload: String?
    private var bufferedMarkReadPayload: String?
    private var bufferedApproval: (payload: String, allow: Bool)?
    private var bufferedDeadline: (deviceId: String, taskId: String)?
    private var bufferedDeviceEndorseId: String?

    @MainActor
    func attach(store: LeverStore) {
        self.store = store
        if let payload = bufferedPushPayload {
            bufferedPushPayload = nil
            store.handlePushOpened(leverPayload: payload)
        }
        if let markPayload = bufferedMarkReadPayload {
            bufferedMarkReadPayload = nil
            store.handleNotificationMarkRead(leverPayload: markPayload)
        }
        if let approval = bufferedApproval {
            bufferedApproval = nil
            store.handleNotificationApproval(leverPayload: approval.payload, allow: approval.allow)
        }
        if let deadline = bufferedDeadline {
            bufferedDeadline = nil
            store.handleDeadlineNotificationOpened(deviceId: deadline.deviceId, taskId: deadline.taskId)
        }
        if let deviceId = bufferedDeviceEndorseId {
            bufferedDeviceEndorseId = nil
            store.handleDeviceEndorsementNotificationOpened(deviceId: deviceId)
        }
    }

    func application(
        _ application: UIApplication,
        supportedInterfaceOrientationsFor window: UIWindow?
    ) -> UIInterfaceOrientationMask {
        MainActor.assumeIsolated {
            AppOrientationLock.shared.supportedMask
        }
    }

    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        let center = UNUserNotificationCenter.current()
        center.delegate = self
        registerNotificationCategories(center: center)
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleLanguagePreferenceChanged),
            name: AppLocalization.didChangeNotification,
            object: nil
        )
        NotificationCenter.default.addObserver(
            self,
            selector: #selector(handleSystemLocaleChanged),
            name: NSLocale.currentLocaleDidChangeNotification,
            object: nil
        )
        LeverBridge.shared.start()
        MainActor.assumeIsolated {
            LiveActivityCoordinator.shared.startBackgroundObservers()
        }
        return true
    }

    @objc private func handleLanguagePreferenceChanged() {
        registerNotificationCategories(center: UNUserNotificationCenter.current())
    }

    @objc private func handleSystemLocaleChanged() {
        guard AppLocalization.shared.preference == .system else { return }
        AppLocalization.shared.refreshSystemLocaleIfNeeded()
        registerNotificationCategories(center: UNUserNotificationCenter.current())
        Task { @MainActor [weak self] in
            await self?.store?.handleLocaleDidChange()
        }
    }

    private func registerNotificationCategories(center: UNUserNotificationCenter) {
        let approveAction = UNNotificationAction(identifier: "LEVER_APPROVE", title: L("允许", "Allow"), options: [])
        let denyAction = UNNotificationAction(identifier: "LEVER_DENY", title: L("拒绝", "Deny"), options: [.destructive])
        let openHandle = UNNotificationAction(identifier: "LEVER_OPEN", title: L("前往处理", "Review"), options: [.foreground])
        let openView = UNNotificationAction(identifier: "LEVER_OPEN", title: L("打开查看", "Open"), options: [.foreground])
        let markRead = UNNotificationAction(identifier: "LEVER_MARK_READ", title: L("标为已读", "Mark Read"), options: [])
        let openWorks = UNNotificationAction(identifier: "LEVER_OPEN_WORKS", title: L("打开任务", "Open Task"), options: [.foreground])
        let snooze15 = UNNotificationAction(identifier: "LEVER_SNOOZE_15", title: L("推迟 15 分钟", "Snooze 15 min"), options: [])
        let snooze60 = UNNotificationAction(identifier: "LEVER_SNOOZE_60", title: L("推迟 1 小时", "Snooze 1 hour"), options: [])

        let approvalCat = UNNotificationCategory(identifier: "LEVER_APPROVAL", actions: [approveAction, denyAction, openHandle], intentIdentifiers: [])
        let reqCat = UNNotificationCategory(identifier: "LEVER_REQUEST", actions: [openHandle], intentIdentifiers: [])
        let failCat = UNNotificationCategory(identifier: "LEVER_FAILURE", actions: [openView], intentIdentifiers: [])
        let resCat = UNNotificationCategory(identifier: "LEVER_RESULT", actions: [openView, markRead], intentIdentifiers: [])
        let noticeCat = UNNotificationCategory(identifier: "LEVER_NOTICE", actions: [openView, markRead], intentIdentifiers: [])
        let deadlineCat = UNNotificationCategory(identifier: "LEVER_DEADLINE", actions: [openWorks, snooze15, snooze60], intentIdentifiers: [])
        // Device endorsement notifications never offer lock-screen approve actions to prevent accidental trust grants.
        let deviceEndorseCat = UNNotificationCategory(identifier: "LEVER_DEVICE_ENDORSE", actions: [], intentIdentifiers: [])
        center.setNotificationCategories([approvalCat, reqCat, failCat, resCat, noticeCat, deadlineCat, deviceEndorseCat])
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
        Task { @MainActor [weak self] in
            self?.store?.handleAPNsDeviceToken(hex)
        }
    }

    func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
        Task { @MainActor [weak self] in
            self?.store?.handleAPNsRegistrationFailure(error)
        }
    }

    func application(
        _ application: UIApplication,
        didReceiveRemoteNotification userInfo: [AnyHashable: Any]
    ) async -> UIBackgroundFetchResult {
        let isForeground = await MainActor.run { application.applicationState == .active }
        guard !isForeground,
              let payload = userInfo["lever"] as? String else {
            return .noData
        }
        let attachedStore = await MainActor.run { self.store }
        if let attachedStore {
            let updated = await attachedStore.prefetchPushTargetInBackground(leverPayload: payload)
            return updated ? .newData : .noData
        }
        guard let verified = LeverPushAuth.openVerifiedNotice(payload: payload),
              verified.notice.kind != "test",
              let chatId = verified.notice.chatId, !chatId.isEmpty else {
            return .noData
        }
        _ = LeverPushReceiptStore.save(notice: verified.notice)
        let notice = verified.notice
        let topicId = (notice.sessionId?.isEmpty == false) ? notice.sessionId : nil
        if LeverPushPrefetchStore.hasFreshTarget(
            spaceId: notice.spaceId,
            deviceId: notice.deviceId,
            chatId: chatId,
            topicId: topicId,
            expectedKind: notice.kind,
            expectedRunId: notice.runId,
            expectedRequestId: notice.requestId,
            maxAge: 30
        ) {
            return .newData
        }
        if LeverPushPrefetcher.canPrefetch(verified) {
            let ok = await LeverPushPrefetcher.prefetch(verified: verified, timeout: 8.0)
            return ok ? .newData : .failed
        }
        return .noData
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        let userInfo = notification.request.content.userInfo
        if let endorseDeviceId = userInfo["leverDeviceEndorseId"] as? String, !endorseDeviceId.isEmpty {
            let alreadyViewingSheet = await MainActor.run { [weak self] in
                Task { await self?.store?.refreshCloudSummary(cachedFirst: false) }
                return self?.store?.showDeviceEndorsementSheet ?? false
            }
            return alreadyViewingSheet ? [] : [.banner, .sound, .list]
        }
        if let payload = userInfo["lever"] as? String,
           let notice = LeverPushCrypto.decryptNotice(payload: payload),
           notice.kind != "test" {
            if notice.subKind == "script_notice" {
                let shouldPresent = await MainActor.run { [weak self] in
                    guard let nid = notice.noticeId, !nid.isEmpty else { return true }
                    return self?.store?.recordScriptNotificationIfUnseen(nid) ?? true
                }
                if !shouldPresent {
                    return []
                }
            } else {
                let viewingSame = await MainActor.run { [weak self] in
                    self?.store?.isViewingConversation(
                        deviceId: notice.deviceId,
                        chatId: notice.chatId,
                        sessionId: notice.sessionId
                    ) ?? false
                }
                if viewingSame {
                    return []
                }
            }
            Task { @MainActor [weak self] in
                self?.store?.recordPushCompletionHint(from: notice)
                if !notice.deviceId.isEmpty {
                    self?.store?.scheduleTargetedIndexSync(deviceId: notice.deviceId)
                } else {
                    await self?.store?.refreshAll(silent: true)
                }
            }
        } else {
            Task { @MainActor [weak self] in
                await self?.store?.refreshAll(silent: true)
            }
        }
        return [.banner, .sound, .list]
    }

    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        let content = response.notification.request.content
        let userInfo = content.userInfo
        let actionId = response.actionIdentifier

        if actionId == "LEVER_SNOOZE_15" || actionId == "LEVER_SNOOZE_60" {
            let minutes = actionId == "LEVER_SNOOZE_15" ? 15 : 60
            let next = UNMutableNotificationContent()
            next.title = content.title
            next.body = L("已推迟提醒", "Snoozed reminder")
            next.sound = .default
            next.categoryIdentifier = "LEVER_DEADLINE"
            next.threadIdentifier = content.threadIdentifier
            next.userInfo = userInfo
            let trigger = UNTimeIntervalNotificationTrigger(timeInterval: TimeInterval(minutes * 60), repeats: false)
            let req = UNNotificationRequest(identifier: "lever.deadline.snooze.\(UUID().uuidString)", content: next, trigger: trigger)
            try? await center.add(req)
            return
        }

        if let endorseDeviceId = userInfo["leverDeviceEndorseId"] as? String, !endorseDeviceId.isEmpty {
            await MainActor.run { [weak self] in
                guard let self else { return }
                if let store = self.store {
                    store.handleDeviceEndorsementNotificationOpened(deviceId: endorseDeviceId)
                } else {
                    self.bufferedDeviceEndorseId = endorseDeviceId
                }
            }
            return
        }

        if let deviceId = userInfo["leverDeadlineDevice"] as? String,
           let taskId = userInfo["leverDeadlineTask"] as? String {
            await MainActor.run { [weak self] in
                guard let self else { return }
                if let store = self.store {
                    store.handleDeadlineNotificationOpened(deviceId: deviceId, taskId: taskId)
                } else {
                    self.bufferedDeadline = (deviceId, taskId)
                }
            }
            return
        }

        if let payload = userInfo["lever"] as? String {
            if actionId == "LEVER_APPROVE" || actionId == "LEVER_DENY" {
                let allow = actionId == "LEVER_APPROVE"
                await LeverBackgroundApproval.withBackgroundTask(name: "lever.notif.approval") { [weak self] in
                    guard let self else { return }
                    if let store = self.store {
                        _ = await store.performNotificationApproval(leverPayload: payload, allow: allow)
                    } else {
                        let ok = await LeverBackgroundApproval.submitNotificationApproval(
                            leverPayload: payload,
                            allow: allow
                        )
                        if !ok {
                            self.bufferedApproval = (payload, allow)
                        }
                    }
                }
            } else if actionId == "LEVER_MARK_READ" {
                await LeverBackgroundApproval.withBackgroundTask(name: "lever.notif.markread") { [weak self] in
                    guard let self else { return }
                    if let store = self.store {
                        await store.performNotificationMarkRead(leverPayload: payload)
                    } else {
                        self.bufferedMarkReadPayload = payload
                    }
                }
            } else {
                await MainActor.run { [weak self] in
                    guard let self else { return }
                    if let store = self.store {
                        store.handlePushOpened(leverPayload: payload)
                    } else {
                        self.bufferedPushPayload = payload
                    }
                }
            }
        }
    }
}

@main
struct LeverApp: App {
    @UIApplicationDelegateAdaptor(LeverAppDelegate.self) private var delegate
    @Environment(\.scenePhase) private var scenePhase
    @State private var store = LeverStore()
    @State private var pathMonitor: NWPathMonitor?
    @State private var networkTracker = NetworkFingerprintTracker()

    var body: some Scene {
        WindowGroup {
            RootContainerView(store: store)
                .environment(\.locale, AppLocalization.shared.locale)
                .preferredColorScheme(preferredColorScheme)
                .background(WindowInterfaceStyleSync(preference: store.themePreference))
                .task {
                    delegate.attach(store: store)
                    startNetworkMonitor()
                    await store.bootstrap()
                }
                .onOpenURL { url in
                    store.handleIncomingURL(url)
                }
                .onChange(of: scenePhase) { _, phase in
                    let netChanged = (phase == .active) ? networkTracker.consumeForegroundNetworkChange() : false
                    store.handleScenePhase(phase, networkChanged: netChanged)
                }
        }
    }

    private var preferredColorScheme: ColorScheme? {
        switch store.themePreference {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
    }

    private func startNetworkMonitor() {
        guard pathMonitor == nil else { return }
        // Seed initial LAN availability synchronously from physical en* IPv4
        // interfaces before the first Hub request runs, avoiding a cold-start
        // cellular race where NWPathMonitor's async callback arrives late.
        let initialLANIPv4 = NetworkFingerprintTracker.activeIPv4Fingerprint(
            physicalNames: nil,
            vpnPathNames: [],
            includeCellularFallback: false,
            includeVPNTunnels: false
        )
        LeverBridge.shared.setLANAvailable(!initialLANIPv4.isEmpty)

        let monitor = NWPathMonitor()
        let tracker = networkTracker
        monitor.pathUpdateHandler = { path in
            // Ignore transient Apple P2P/system interfaces (awdl0, llw0, anpi*, link-local
            // system utun*) and IPv6 RA gateway churn so routine radio activity does not wipe
            // verified LAN routes, while detecting physical Wi-Fi/Cellular switches AND active
            // VPN/proxy tunnel switches (Shadowrocket, Surge, Tailscale, WireGuard, IKEv2).
            let physicalInterfaces = path.availableInterfaces.filter {
                switch $0.type {
                case .wifi, .wiredEthernet, .cellular, .loopback:
                    return true
                default:
                    return false
                }
            }
            let vpnPathNames = Set(
                path.availableInterfaces
                    .filter { $0.type == .other && NetworkFingerprintTracker.isVPNTunnelInterfaceName($0.name) }
                    .map(\.name)
            )
            let ifaces = physicalInterfaces
                .map { "\($0.name):\($0.type)" }
                .sorted()
                .joined(separator: ",")
            let vpnIfaces = vpnPathNames.sorted().joined(separator: ",")
            let lanNames = Set(
                physicalInterfaces
                    .filter { $0.type == .wifi || $0.type == .wiredEthernet }
                    .map(\.name)
            )
            let trackedPhysicalNames = Set(
                physicalInterfaces
                    .filter { $0.type == .wifi || $0.type == .wiredEthernet || $0.type == .cellular }
                    .map(\.name)
            )
            let hasLAN = !lanNames.isEmpty || path.usesInterfaceType(.wifi) || path.usesInterfaceType(.wiredEthernet)
            LeverBridge.shared.setLANAvailable(hasLAN)
            let effectivePhysicalNames: Set<String>? = trackedPhysicalNames.isEmpty ? nil : trackedPhysicalNames
            let ipv4s = NetworkFingerprintTracker.activeIPv4Fingerprint(
                physicalNames: effectivePhysicalNames,
                vpnPathNames: vpnPathNames
            )
            let physicalCore = "\(path.status)|\(ifaces)|\(path.isExpensive)|\(path.isConstrained)"
            let signature = "\(physicalCore)|\(vpnIfaces)|\(ipv4s)"
            let isSatisfied = path.status == .satisfied
            let isConstrained = path.isConstrained
            let isExpensive = path.isExpensive
            let changed = tracker.recordPathUpdate(
                signature: signature,
                physicalCore: physicalCore,
                ipv4s: ipv4s,
                trackedPhysicalNames: effectivePhysicalNames,
                vpnPathNames: vpnPathNames
            )
            if !changed {
                // Propagate initial path status on cold launch (e.g. starting in
                // Airplane Mode) without triggering a redundant cold-start reconnect.
                Task { @MainActor in
                    store.setInitialNetworkSatisfied(isSatisfied)
                    store.updateNetworkQuality(isConstrained: isConstrained, isExpensive: isExpensive)
                }
                return
            }
            Task { @MainActor in
                store.updateNetworkQuality(isConstrained: isConstrained, isExpensive: isExpensive)
                store.handleNetworkChanged(isSatisfied: isSatisfied)
            }
        }
        monitor.start(queue: DispatchQueue(label: "app.lever.mobile.network"))
        pathMonitor = monitor
    }
}

private final class NetworkFingerprintTracker: @unchecked Sendable {
    private static let foregroundDedupeWindow: TimeInterval = 3.0

    private let lock = NSLock()
    private var lastSignature: String?
    private var lastPhysicalCore: String?
    private var lastIPv4s: String?
    private var lastTrackedPhysicalNames: Set<String>?
    private var lastVPNPathNames: Set<String> = []
    private var foregroundReconciledIPv4s: String?
    private var foregroundReconciledAt: Date?

    func recordPathUpdate(
        signature: String,
        physicalCore: String,
        ipv4s: String,
        trackedPhysicalNames: Set<String>?,
        vpnPathNames: Set<String>,
        now: Date = Date()
    ) -> Bool {
        lock.lock()
        defer { lock.unlock() }
        let previous = lastSignature
        let previousPhysicalCore = lastPhysicalCore
        lastSignature = signature
        lastPhysicalCore = physicalCore
        lastIPv4s = ipv4s
        lastTrackedPhysicalNames = trackedPhysicalNames
        lastVPNPathNames = vpnPathNames

        if let reconciledIPv4s = foregroundReconciledIPv4s,
           let reconciledAt = foregroundReconciledAt {
            foregroundReconciledIPv4s = nil
            foregroundReconciledAt = nil
            if now.timeIntervalSince(reconciledAt) < Self.foregroundDedupeWindow,
               reconciledIPv4s == ipv4s,
               previousPhysicalCore == physicalCore {
                return false
            }
        }
        return previous != nil && previous != signature
    }

    func consumeForegroundNetworkChange(now: Date = Date()) -> Bool {
        let (allowedPhysical, knownVPNPathNames) = lock.withLock {
            (lastTrackedPhysicalNames, lastVPNPathNames)
        }
        let current = Self.activeIPv4Fingerprint(
            physicalNames: allowedPhysical,
            vpnPathNames: knownVPNPathNames
        )
        lock.lock()
        defer { lock.unlock() }
        guard let previous = lastIPv4s else {
            lastIPv4s = current
            return false
        }
        if previous != current {
            lastIPv4s = current
            foregroundReconciledIPv4s = current
            foregroundReconciledAt = now
            return true
        }
        return false
    }

    static func isVPNTunnelInterfaceName(_ name: String) -> Bool {
        name.hasPrefix("utun") || name.hasPrefix("ipsec") || name.hasPrefix("ppp") || name.hasPrefix("tun")
    }

    /// Scans active non-link-local IPv4 addresses on physical interfaces plus active
    /// VPN/proxy tunnels. System internal Apple `utun*` interfaces (IDS/Continuity) only
    /// carry IPv6 link-local addresses and are naturally ignored; `ipsec*` is only included
    /// when routed on the active `NWPath` so carrier Wi-Fi Calling `ipsec0` never causes churn.
    static func activeIPv4Fingerprint(
        physicalNames: Set<String>?,
        vpnPathNames: Set<String>,
        includeCellularFallback: Bool = true,
        includeVPNTunnels: Bool = true
    ) -> String {
        var ifaddr: UnsafeMutablePointer<ifaddrs>?
        guard getifaddrs(&ifaddr) == 0, let first = ifaddr else { return "" }
        defer { freeifaddrs(ifaddr) }

        var entries: [String] = []
        var cursor: UnsafeMutablePointer<ifaddrs>? = first
        while let current = cursor {
            defer { cursor = current.pointee.ifa_next }
            let flags = Int32(current.pointee.ifa_flags)
            guard (flags & IFF_UP) != 0,
                  (flags & IFF_RUNNING) != 0,
                  (flags & IFF_LOOPBACK) == 0,
                  let addr = current.pointee.ifa_addr,
                  addr.pointee.sa_family == UInt8(AF_INET),
                  let namePtr = current.pointee.ifa_name else {
                continue
            }
            let name = String(cString: namePtr)
            let isPhysical: Bool
            if let physicalNames {
                isPhysical = physicalNames.contains(name)
            } else {
                isPhysical = name.hasPrefix("en") || (includeCellularFallback && name.hasPrefix("pdp_ip"))
            }
            let isVPN = includeVPNTunnels && (
                name.hasPrefix("utun") ||
                name.hasPrefix("tun") ||
                name.hasPrefix("ppp") ||
                vpnPathNames.contains(name)
            )
            guard isPhysical || isVPN else { continue }
            var sin = addr.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { $0.pointee }
            var buf = [CChar](repeating: 0, count: Int(INET_ADDRSTRLEN))
            if inet_ntop(AF_INET, &sin.sin_addr, &buf, socklen_t(INET_ADDRSTRLEN)) != nil {
                let ip = String(cString: buf)
                if !ip.hasPrefix("169.254.") && !ip.hasPrefix("127.") {
                    entries.append("\(name)=\(ip)")
                }
            }
        }
        return entries.sorted().joined(separator: ",")
    }
}

private enum RootTab: Hashable {
    case chats
    case works
    case automations
    case settings
}

/// Isolates safe-area and bottom composer height telemetry so keyboard transitions and
/// multi-line composer resizing never invalidate `RootContainerView` or its navigation stack.
@Observable
@MainActor
private final class RootToastMetrics {
    var rootBottomSafeArea: CGFloat = 0
    var tabBottomSafeArea: CGFloat = 0
    var chatBottomBarHeight: CGFloat = 0
    var topicBottomBarHeight: CGFloat = 0
}

private struct RootContainerView: View {
    @Bindable var store: LeverStore
    @State private var selectedTab: RootTab = .chats
    @State private var navPath: [NavDestination] = []
    @State private var liveChatRoute: ChatRoute? = nil
    @State private var works: WorksStore?
    @State private var searchPresentation = SearchPresentationState()
    @State private var worksSearchPresentation = SearchPresentationState()
    @State private var automationsSearchPresentation = SearchPresentationState()
    @State private var toastMetrics = RootToastMetrics()
    @State private var showUnifiedPendingSheet = false
    @State private var unifiedPendingInitialFilter: MasterAttentionFilter = .all

    @ViewBuilder
    private func destinationView(for dest: NavDestination) -> some View {
        switch dest {
        case .chat(let route):
            ChatDetailView(
                store: store,
                route: route,
                onOpenTopic: { topicRoute in
                    store.prepareTopicForOpen(
                        deviceId: topicRoute.deviceId,
                        chatId: topicRoute.chatId,
                        isPrivate: topicRoute.isPrivate,
                        topicId: topicRoute.topicId
                    )
                    navPath.append(.topic(topicRoute))
                },
                works: works,
                onOpenAutomationPlan: { planRoute in
                    navPath.append(.automationPlan(planRoute))
                },
                onOpenAutomationRun: { runRoute in
                    navPath.append(.automationRun(runRoute))
                },
                onOpenChat: { nextChat in
                    if let cid = nextChat.chatId, !cid.isEmpty {
                        store.prepareChatForOpen(
                            deviceId: nextChat.deviceId,
                            chatId: cid,
                            isPrivate: nextChat.isPrivate
                        )
                    }
                    navPath.append(.chat(nextChat))
                },
                onLiveChatRouteChange: { liveRoute in
                    if liveChatRoute != liveRoute {
                        liveChatRoute = liveRoute
                    }
                },
                onBottomBarHeightChange: { height in
                    if abs(toastMetrics.chatBottomBarHeight - height) > 0.5 {
                        toastMetrics.chatBottomBarHeight = height
                    }
                }
            )
            .id(route)
        case .topic(let topicRoute):
            TopicDetailView(
                store: store,
                route: topicRoute,
                onSelectTopic: { nextTopic in
                    handleSelectTopic(from: topicRoute, to: nextTopic)
                },
                onSelectChat: { chatRoute in
                    if let cid = chatRoute.chatId, !cid.isEmpty {
                        store.prepareChatForOpen(
                            deviceId: chatRoute.deviceId,
                            chatId: cid,
                            isPrivate: chatRoute.isPrivate
                        )
                    }
                    if !chatRoute.startWithNewTopic,
                       navPath.count == 2,
                       case .chat = navPath[0],
                       liveChatRoute == chatRoute {
                        navPath.removeLast()
                    } else {
                        navPath = [.chat(chatRoute)]
                    }
                },
                works: works,
                onOpenAutomationPlan: { planRoute in
                    navPath.append(.automationPlan(planRoute))
                },
                onBottomBarHeightChange: { height in
                    if abs(toastMetrics.topicBottomBarHeight - height) > 0.5 {
                        toastMetrics.topicBottomBarHeight = height
                    }
                }
            )
            .id(topicRoute)
        case .note(let noteRoute):
            if let works {
                NoteEditorView(
                    works: works,
                    deviceId: noteRoute.deviceId,
                    noteId: noteRoute.noteId,
                    onOpenNote: { nextRoute in
                        navPath.append(.note(nextRoute))
                    },
                    onOpenConversation: { sessionId, chatId, kind, runId in
                        openNoteConversation(
                            deviceId: noteRoute.deviceId,
                            sessionId: sessionId,
                            chatId: chatId,
                            kind: kind,
                            runId: runId
                        )
                    }
                )
                .id(noteRoute)
            }
        case .project(let projectRoute):
            if let works {
                WorksProjectDetailView(
                    works: works,
                    route: projectRoute,
                    onOpenNote: { nextRoute in
                        navPath.append(.note(nextRoute))
                    },
                    onOpenTopic: { topicRoute in
                        store.prepareTopicForOpen(
                            deviceId: topicRoute.deviceId,
                            chatId: topicRoute.chatId,
                            isPrivate: topicRoute.isPrivate,
                            topicId: topicRoute.topicId
                        )
                        navPath.append(.topic(topicRoute))
                    }
                )
                .id(projectRoute)
            }
        case .automationPlan(let planRoute):
            if let works {
                PlanDetailView(works: works, deviceId: planRoute.deviceId, planId: planRoute.planId) { runRoute in
                    navPath.append(.automationRun(runRoute))
                }
                .id(planRoute)
            }
        case .automationRun(let runRoute):
            if let works {
                RunDetailView(works: works, deviceId: runRoute.deviceId, runId: runRoute.runId)
                    .id(runRoute)
            }
        case .settings(let settingsDest):
            switch settingsDest {
            case .cloudRelay:
                CloudRelaySettingsView(store: store)
            case .usage:
                UsageOverviewView(store: store)
            case .notifications:
                NotificationSettingsView(store: store, works: works)
            case .chatDisplay:
                ChatDisplaySettingsView(store: store)
            case .agentCollaboration:
                AgentCollaborationSettingsView(store: store) {
                    navPath.append(.settings(.archivedAgents))
                }
            case .archivedAgents:
                ArchivedAgentsView(store: store)
            }
        }
    }

    private func handleSelectTopic(from topicRoute: TopicRoute, to nextTopic: TopicRoute) {
        guard nextTopic != topicRoute else { return }
        store.prepareTopicForOpen(
            deviceId: nextTopic.deviceId,
            chatId: nextTopic.chatId,
            isPrivate: nextTopic.isPrivate,
            topicId: nextTopic.topicId
        )
        let parentChatDest = navPath.dropLast().first {
            if case .chat = $0 { return true }
            return false
        }
        if case .chat = parentChatDest {
            let canonical = store.defaultSendChat(deviceId: nextTopic.deviceId, agentId: nextTopic.agentId)
            let parentChat = ChatRoute(
                deviceId: nextTopic.deviceId,
                agentId: nextTopic.agentId,
                chatId: canonical?.chatId ?? nextTopic.chatId,
                isPrivate: canonical?.isPrivate ?? nextTopic.isPrivate,
                initialTopicId: nil
            )
            navPath = [.chat(parentChat), .topic(nextTopic)]
        } else {
            navPath = [.topic(nextTopic)]
        }
    }

    private func openNoteConversation(
        deviceId: String,
        sessionId: String,
        chatId: String?,
        kind: String,
        runId: String?
    ) {
        let resolved = store.resolveNoteConversationTarget(
            deviceId: deviceId,
            sessionId: sessionId,
            chatId: chatId,
            kind: kind
        )
        if let topicRoute = resolved.topicRoute {
            if let runId, !runId.isEmpty {
                store.pendingScrollToRunId = runId
            }
            store.prepareTopicForOpen(
                deviceId: topicRoute.deviceId,
                chatId: topicRoute.chatId,
                isPrivate: topicRoute.isPrivate,
                topicId: topicRoute.topicId
            )
            navPath.append(.topic(topicRoute))
        } else if let chatRoute = resolved.chatRoute {
            if let runId, !runId.isEmpty {
                store.pendingScrollToRunId = runId
            }
            if let cid = chatRoute.chatId, !cid.isEmpty {
                store.prepareChatForOpen(
                    deviceId: chatRoute.deviceId,
                    chatId: cid,
                    isPrivate: chatRoute.isPrivate
                )
            }
            navPath.append(.chat(chatRoute))
        } else {
            store.scheduleTargetedIndexSync(deviceId: deviceId)
            store.errorMessage = L("该会话未同步或已不可访问", "Conversation unavailable or not synced yet")
        }
    }

    private func dismissAllSearchesImmediately() {
        searchPresentation.dismissImmediately()
        worksSearchPresentation.dismissImmediately()
        automationsSearchPresentation.dismissImmediately()
    }

    private func openUnifiedPending(filter: MasterAttentionFilter = .all) {
        unifiedPendingInitialFilter = filter
        showUnifiedPendingSheet = true
    }

    var body: some View {
        let rootContent = Group {
            if store.isBootstrapping {
                ZStack {
                    LeverTheme.canvas.ignoresSafeArea()
                    VStack(spacing: 14) {
                        LeverBrandMark(size: 58)
                        ProgressView()
                            .tint(LeverTheme.inkSecondary)
                    }
                }
            } else if let storageError = store.credentialStorageError {
                CredentialStorageRecoveryView(store: store, errorMessage: storageError)
            } else if !store.isPaired {
                PairingView(store: store)
            } else {
                NavigationStack(path: $navPath) {
                    ZStack {
                        RootTabView(
                            store: store,
                            works: $works,
                            selectedTab: $selectedTab,
                            searchPresentation: searchPresentation,
                            worksSearchPresentation: worksSearchPresentation,
                            automationsSearchPresentation: automationsSearchPresentation,
                            onOpenChat: { chatRoute in
                                if let cid = chatRoute.chatId, !cid.isEmpty {
                                    store.prepareChatForOpen(
                                        deviceId: chatRoute.deviceId,
                                        chatId: cid,
                                        isPrivate: chatRoute.isPrivate
                                    )
                                }
                                navPath = [.chat(chatRoute)]
                            },
                            onOpenTopic: { topicRoute in
                                store.prepareTopicForOpen(
                                    deviceId: topicRoute.deviceId,
                                    chatId: topicRoute.chatId,
                                    isPrivate: topicRoute.isPrivate,
                                    topicId: topicRoute.topicId
                                )
                                navPath = [.topic(topicRoute)]
                            },
                            onOpenNote: { noteRoute in
                                navPath = [.note(noteRoute)]
                            },
                            onOpenProject: { projectRoute in
                                navPath = [.project(projectRoute)]
                            },
                            onOpenPlan: { planRoute in
                                navPath = [.automationPlan(planRoute)]
                            },
                            onOpenRun: { runRoute in
                                navPath = [.automationRun(runRoute)]
                            },
                            onOpenSettings: { settingsDest in
                                navPath = [.settings(settingsDest)]
                            },
                            onOpenPending: { filter in
                                openUnifiedPending(filter: filter)
                            },
                            onTabBottomSafeAreaChange: { inset in
                                if abs(toastMetrics.tabBottomSafeArea - inset) > 0.5 {
                                    toastMetrics.tabBottomSafeArea = inset
                                }
                            }
                        )

                        SearchOverlayHost(
                            store: store,
                            works: works,
                            presentation: searchPresentation,
                            onOpenChat: { chatRoute in
                                if let cid = chatRoute.chatId, !cid.isEmpty {
                                    store.prepareChatForOpen(
                                        deviceId: chatRoute.deviceId,
                                        chatId: cid,
                                        isPrivate: chatRoute.isPrivate
                                    )
                                }
                                navPath = [.chat(chatRoute)]
                            },
                            onOpenTopic: { topicRoute in
                                store.prepareTopicForOpen(
                                    deviceId: topicRoute.deviceId,
                                    chatId: topicRoute.chatId,
                                    isPrivate: topicRoute.isPrivate,
                                    topicId: topicRoute.topicId
                                )
                                navPath = [.topic(topicRoute)]
                            },
                            onOpenNote: { noteRoute in
                                navPath = [.note(noteRoute)]
                            }
                        )

                        WorksSearchOverlayHost(
                            works: works,
                            presentation: worksSearchPresentation,
                            onOpenNote: { noteRoute in
                                navPath = [.note(noteRoute)]
                            }
                        )

                        AutomationsSearchOverlayHost(
                            works: works,
                            presentation: automationsSearchPresentation,
                            onOpenPlan: { planRoute in
                                navPath = [.automationPlan(planRoute)]
                            },
                            onOpenRun: { runRoute in
                                navPath = [.automationRun(runRoute)]
                            }
                        )
                    }
                    .toolbar(.hidden, for: .navigationBar)
                    .navigationDestination(for: NavDestination.self) { dest in
                        destinationView(for: dest)
                    }
                }
            }
        }
        .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { inset in
            if abs(toastMetrics.rootBottomSafeArea - inset) > 0.5 {
                toastMetrics.rootBottomSafeArea = inset
            }
        }
        .environment(\.locale, AppLocalization.shared.locale)

        let withOverlays = rootContent
        .overlay(alignment: .bottom) {
            VStack(spacing: 8) {
                RootScriptDecisionsOverlay(
                    store: store,
                    navPath: navPath,
                    liveChatRoute: liveChatRoute,
                    searchPresentation: searchPresentation,
                    worksSearchPresentation: worksSearchPresentation,
                    automationsSearchPresentation: automationsSearchPresentation,
                    metrics: toastMetrics
                )
                RootToastOverlay(
                    store: store,
                    works: works,
                    searchPresentation: searchPresentation,
                    worksSearchPresentation: worksSearchPresentation,
                    automationsSearchPresentation: automationsSearchPresentation,
                    navPath: navPath,
                    metrics: toastMetrics
                )
            }
            .task(id: store.isPaired) {
                guard store.isPaired else { return }
                while !Task.isCancelled {
                    if store.isSceneActive && store.isNetworkSatisfied {
                        await store.refreshScriptDecisions()
                    }
                    try? await Task.sleep(for: .seconds(30))
                }
            }
        }
        .sheet(isPresented: $showUnifiedPendingSheet) {
            UnifiedPendingSheetView(
                store: store,
                works: works,
                initialFilter: unifiedPendingInitialFilter,
                onOpenChat: { chatRoute in
                    dismissAllSearchesImmediately()
                    selectedTab = .chats
                    if let cid = chatRoute.chatId, !cid.isEmpty {
                        store.prepareChatForOpen(
                            deviceId: chatRoute.deviceId,
                            chatId: cid,
                            isPrivate: chatRoute.isPrivate
                        )
                    }
                    navPath = [.chat(chatRoute)]
                },
                onOpenTopic: { topicRoute in
                    dismissAllSearchesImmediately()
                    selectedTab = .chats
                    store.prepareTopicForOpen(
                        deviceId: topicRoute.deviceId,
                        chatId: topicRoute.chatId,
                        isPrivate: topicRoute.isPrivate,
                        topicId: topicRoute.topicId
                    )
                    navPath = [.topic(topicRoute)]
                },
                onOpenAutomationPlan: { planRoute in
                    dismissAllSearchesImmediately()
                    selectedTab = .automations
                    navPath = [.automationPlan(planRoute)]
                },
                onOpenAutomationRun: { runRoute in
                    dismissAllSearchesImmediately()
                    selectedTab = .automations
                    navPath = [.automationRun(runRoute)]
                },
                onOpenWorkTask: { deviceId, taskId in
                    dismissAllSearchesImmediately()
                    navPath = []
                    selectedTab = .works
                    store.pendingWorksTaskRoute = PendingWorksTaskRoute(deviceId: deviceId, taskId: taskId)
                },
                onAskMaster: { quote in
                    dismissAllSearchesImmediately()
                    if let master = MasterAgentIdentity.findMasterRow(in: store.cachedFeedRows) {
                        selectedTab = .chats
                        store.pendingMasterQuote = quote
                        let canonical = store.defaultSendChat(deviceId: master.device.id, agentId: master.agentId)
                        if let cid = canonical?.chatId, !cid.isEmpty {
                            store.prepareChatForOpen(
                                deviceId: master.device.id,
                                chatId: cid,
                                isPrivate: canonical?.isPrivate ?? false
                            )
                        }
                        navPath = [.chat(ChatRoute(
                            deviceId: master.device.id,
                            agentId: master.agentId,
                            chatId: canonical?.chatId,
                            isPrivate: canonical?.isPrivate ?? false,
                            initialTopicId: nil
                        ))]
                    } else {
                        store.showBanner(L("未找到主 Agent（Lever）", "Master Agent (Lever) not found"))
                    }
                }
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .sheet(isPresented: Binding(get: { store.isPaired && store.pendingPairLink != nil }, set: { if !$0 { store.pendingPairLink = nil } })) {
            PairingView(store: store, manualOnly: true)
        }
        .sheet(isPresented: $store.showDeviceEndorsementSheet) {
            DeviceEndorsementSheetView(store: store)
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
        }
        .sheet(item: Binding(
            get: { store.isPaired ? store.pendingShareBatch : nil },
            set: { next in
                if next == nil, store.pendingShareBatch != nil {
                    store.cancelPendingShareBatch()
                }
            }
        )) { batch in
            ShareToAgentSheetView(
                store: store,
                batch: batch,
                onSelectAgent: { row in
                    dismissAllSearchesImmediately()
                    store.commitShareBatch(to: row)
                },
                onRemoveItem: { itemId in
                    store.removeItemFromPendingShareBatch(itemId: itemId)
                },
                onCancel: {
                    store.cancelPendingShareBatch()
                }
            )
            .presentationDetents([.large])
            .presentationDragIndicator(.visible)
        }
        .onChange(of: store.isPaired) { _, paired in
            if !paired {
                dismissAllSearchesImmediately()
                works?.stop()
                works = nil
                navPath = []
                selectedTab = .chats
            } else {
                store.consumePendingShareBatchIfNeeded()
            }
        }
        .onChange(of: store.isDemoMode) { _, _ in
            dismissAllSearchesImmediately()
            works?.stop()
            works = nil
            navPath = []
            selectedTab = .chats
        }
        .onChange(of: selectedTab) { _, _ in
            dismissAllSearchesImmediately()
        }

        return withOverlays
        .onChange(of: navPath) { _, path in
            dismissKeyboard()
            if !path.contains(where: { if case .chat = $0 { return true }; return false }) {
                liveChatRoute = nil
            }
            switch path.last {
            case nil:
                if store.activeTopicId != nil { store.activeTopicId = nil }
                if store.activeChatKey != nil { store.activeChatKey = nil }
                store.scheduleFeedPreloadIfNeeded()
            case .note, .project, .automationPlan, .automationRun, .settings:
                if store.activeTopicId != nil { store.activeTopicId = nil }
                if store.activeChatKey != nil { store.activeChatKey = nil }
            case .chat:
                if store.activeTopicId != nil { store.activeTopicId = nil }
            case .topic(let topicRoute):
                let key = store.chatKey(
                    deviceId: topicRoute.deviceId,
                    chatId: topicRoute.chatId,
                    isPrivate: topicRoute.isPrivate
                )
                if store.activeChatKey != key { store.activeChatKey = key }
                if store.activeTopicId != topicRoute.topicId { store.activeTopicId = topicRoute.topicId }
            }
        }
        .onChange(of: store.pendingNavigationRoute, initial: true) { _, route in
            guard let route else { return }
            dismissAllSearchesImmediately()
            selectedTab = .chats
            if let cid = route.chatId, let tid = route.initialTopicId, !tid.isEmpty {
                store.prepareTopicForOpen(
                    deviceId: route.deviceId,
                    chatId: cid,
                    isPrivate: route.isPrivate,
                    topicId: tid
                )
                navPath = [.topic(TopicRoute(
                    deviceId: route.deviceId,
                    agentId: route.agentId,
                    chatId: cid,
                    isPrivate: route.isPrivate,
                    topicId: tid
                ))]
            } else {
                if let cid = route.chatId, !cid.isEmpty {
                    store.prepareChatForOpen(
                        deviceId: route.deviceId,
                        chatId: cid,
                        isPrivate: route.isPrivate
                    )
                }
                navPath = [.chat(route)]
            }
            store.pendingNavigationRoute = nil
        }
        .onChange(of: store.pendingTabSelection, initial: true) { _, tab in
            guard let tab else { return }
            if (tab == "works" || tab == "automations"), works == nil {
                let started = WorksStore(store: store)
                works = started
                Task { await started.start() }
            }
            dismissAllSearchesImmediately()
            switch tab {
            case "works":
                navPath = []
                selectedTab = .works
            case "automations":
                navPath = []
                selectedTab = .automations
            case "settings":
                navPath = []
                selectedTab = .settings
            default:
                navPath = []
                selectedTab = .chats
            }
            store.pendingTabSelection = nil
        }
    }
}

private struct RootTabView: View {
    @Bindable var store: LeverStore
    @Binding var works: WorksStore?
    @Binding var selectedTab: RootTab
    var searchPresentation: SearchPresentationState
    var worksSearchPresentation: SearchPresentationState
    var automationsSearchPresentation: SearchPresentationState
    let onOpenChat: (ChatRoute) -> Void
    let onOpenTopic: (TopicRoute) -> Void
    let onOpenNote: (NoteRoute) -> Void
    let onOpenProject: (ProjectRoute) -> Void
    let onOpenPlan: (PlanRoute) -> Void
    let onOpenRun: (RunRoute) -> Void
    let onOpenSettings: (SettingsDestination) -> Void
    let onOpenPending: (MasterAttentionFilter) -> Void
    let onTabBottomSafeAreaChange: (CGFloat) -> Void

    var body: some View {
        RootTabPendingAccessoryHost(
            store: store,
            works: works,
            searchPresentation: searchPresentation,
            worksSearchPresentation: worksSearchPresentation,
            automationsSearchPresentation: automationsSearchPresentation,
            onOpenPending: onOpenPending
        ) {
            TabView(selection: $selectedTab) {
                Tab(L("聊天", "Chats"), systemImage: "message", value: RootTab.chats) {
                    FeedView(
                        store: store,
                        works: works,
                        searchPresentation: searchPresentation,
                        onOpenChat: onOpenChat,
                        onOpenTopic: onOpenTopic,
                        onOpenAutomationPlan: onOpenPlan
                    )
                    .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { inset in
                        if selectedTab == .chats, inset > 0 {
                            onTabBottomSafeAreaChange(inset)
                        }
                    }
                }
                .badge(store.cachedTotalUnread)

                if let works {
                    Tab(L("工作", "Works"), systemImage: "list.bullet.clipboard.fill", value: RootTab.works) {
                        WorksView(
                            works: works,
                            searchPresentation: worksSearchPresentation,
                            onOpenNote: onOpenNote,
                            onOpenProject: onOpenProject,
                            onOpenPending: onOpenPending
                        )
                        .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { inset in
                            if selectedTab == .works, inset > 0 {
                                onTabBottomSafeAreaChange(inset)
                            }
                        }
                    }

                    Tab(L("自动化", "Automations"), systemImage: "infinity", value: RootTab.automations) {
                        AutomationsView(
                            works: works,
                            searchPresentation: automationsSearchPresentation,
                            onOpenPlan: onOpenPlan,
                            onOpenRun: onOpenRun,
                            onOpenPending: onOpenPending
                        )
                        .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { inset in
                            if selectedTab == .automations, inset > 0 {
                                onTabBottomSafeAreaChange(inset)
                            }
                        }
                    }
                }

                Tab(L("我", "Me"), systemImage: "person.crop.circle", value: RootTab.settings) {
                    SettingsView(
                        store: store,
                        works: works,
                        onOpenSettings: onOpenSettings
                    )
                        .onGeometryChange(for: CGFloat.self) { $0.safeAreaInsets.bottom } action: { inset in
                            if selectedTab == .settings, inset > 0 {
                                onTabBottomSafeAreaChange(inset)
                            }
                        }
                }
                .badge(store.pendingCloudEndorsementDevices.count)
            }
            .tint(LeverTheme.inkPrimary)
            .task(id: store.isDemoMode) {
                guard works == nil else { return }
                let started = WorksStore(store: store)
                works = started
                await started.start()
            }
            .onChange(of: store.hostDevices.map(\.id)) { oldIds, newIds in
                guard oldIds != newIds, !newIds.isEmpty, let works else { return }
                Task { await works.refresh() }
            }
            .onChange(of: store.localeSyncVersion) { _, _ in
                guard let works else { return }
                Task { await works.handleLocaleDidChange() }
            }
        }
    }
}

/// Isolates `MasterAttentionProjector` (`dataVersion` / `attentionStateVersion`) and Search
/// expansion observations from `RootTabView` so background sync ticks, tool steps, and Search
/// open/close never re-evaluate the 4 mounted Tab views.
private struct RootTabPendingAccessoryHost<Content: View>: View {
    var store: LeverStore
    var works: WorksStore?
    var searchPresentation: SearchPresentationState
    var worksSearchPresentation: SearchPresentationState
    var automationsSearchPresentation: SearchPresentationState
    let onOpenPending: (MasterAttentionFilter) -> Void
    let content: Content

    init(
        store: LeverStore,
        works: WorksStore?,
        searchPresentation: SearchPresentationState,
        worksSearchPresentation: SearchPresentationState,
        automationsSearchPresentation: SearchPresentationState,
        onOpenPending: @escaping (MasterAttentionFilter) -> Void,
        @ViewBuilder content: () -> Content
    ) {
        self.store = store
        self.works = works
        self.searchPresentation = searchPresentation
        self.worksSearchPresentation = worksSearchPresentation
        self.automationsSearchPresentation = automationsSearchPresentation
        self.onOpenPending = onOpenPending
        self.content = content()
    }

    var body: some View {
        let pendingSnapshot = MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
        let anySearchExpanded = searchPresentation.isExpanded || worksSearchPresentation.isExpanded || automationsSearchPresentation.isExpanded
        let showAccessory = store.isPaired && !anySearchExpanded && pendingSnapshot.totalCount > 0

        if #available(iOS 26.1, *) {
            content
                .tabBarMinimizeBehavior(.never)
                .tabViewBottomAccessory(isEnabled: showAccessory) {
                    UnifiedPendingAccessoryBar(
                        store: store,
                        works: works,
                        snapshot: pendingSnapshot,
                        isNativeAccessory: true,
                        onOpenSheet: onOpenPending
                    )
                }
        } else if #available(iOS 26.0, *) {
            content
                .tabBarMinimizeBehavior(.never)
                .overlay(alignment: .bottom) {
                    ZStack {
                        if showAccessory {
                            UnifiedPendingAccessoryBar(
                                store: store,
                                works: works,
                                snapshot: pendingSnapshot,
                                isNativeAccessory: false,
                                onOpenSheet: onOpenPending
                            )
                            .padding(.bottom, 74)
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                        }
                    }
                    .animation(.spring(response: 0.30, dampingFraction: 0.86), value: showAccessory)
                }
        } else {
            content
                .overlay(alignment: .bottom) {
                    ZStack {
                        if showAccessory {
                            UnifiedPendingAccessoryBar(
                                store: store,
                                works: works,
                                snapshot: pendingSnapshot,
                                isNativeAccessory: false,
                                onOpenSheet: onOpenPending
                            )
                            .padding(.bottom, 58)
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                        }
                    }
                    .animation(.spring(response: 0.30, dampingFraction: 0.86), value: showAccessory)
                }
        }
    }
}

/// Syncs `UIWindow.overrideUserInterfaceStyle` with Lever's theme preference so UIKit Liquid Glass
/// chrome (e.g. `UITabBar`) always inherits the exact unified system appearance and transparency.
private struct WindowInterfaceStyleSync: UIViewRepresentable {
    let preference: AppThemePreference

    func makeUIView(context: Context) -> StyleSyncView {
        let view = StyleSyncView()
        view.preference = preference
        return view
    }

    func updateUIView(_ uiView: StyleSyncView, context: Context) {
        uiView.preference = preference
        uiView.apply()
    }

    final class StyleSyncView: UIView {
        var preference: AppThemePreference = .system

        override init(frame: CGRect) {
            super.init(frame: frame)
            isUserInteractionEnabled = false
            backgroundColor = .clear
        }

        required init?(coder: NSCoder) {
            fatalError("init(coder:) has not been implemented")
        }

        override func didMoveToWindow() {
            super.didMoveToWindow()
            apply()
        }

        func apply() {
            guard let window else { return }
            let style: UIUserInterfaceStyle
            switch preference {
            case .system: style = .unspecified
            case .light: style = .light
            case .dark: style = .dark
            }
            if window.overrideUserInterfaceStyle != style {
                window.overrideUserInterfaceStyle = style
            }
        }
    }
}

/// Isolates `ScriptDecisionsBannerView`, `toastMetrics` composer heights, `MasterAgentIdentity`,
/// and Search expanded-state tracking from `RootContainerView` so composer resizing, search
/// transitions, and attention updates never invalidate the root `NavigationStack`.
private struct RootScriptDecisionsOverlay: View {
    let store: LeverStore
    let navPath: [NavDestination]
    let liveChatRoute: ChatRoute?
    let searchPresentation: SearchPresentationState
    let worksSearchPresentation: SearchPresentationState
    let automationsSearchPresentation: SearchPresentationState
    let metrics: RootToastMetrics

    private var isViewingMasterChat: Bool {
        if let active = liveChatRoute {
            return MasterAgentIdentity.isMasterAgent(store: store, deviceId: active.deviceId, agentId: active.agentId)
        }
        if case .chat(let route) = navPath.last {
            return MasterAgentIdentity.isMasterAgent(store: store, deviceId: route.deviceId, agentId: route.agentId)
        }
        return false
    }

    var body: some View {
        let anySearchExpanded = searchPresentation.isExpanded || worksSearchPresentation.isExpanded || automationsSearchPresentation.isExpanded
        if store.isPaired && !navPath.isEmpty && !isViewingMasterChat && !anySearchExpanded {
            ScriptDecisionsBannerView(store: store)
                .padding(.bottom, max(metrics.chatBottomBarHeight, metrics.topicBottomBarHeight, 76) + 10)
        }
    }
}

private struct RootToastOverlay: View {
    let store: LeverStore
    let works: WorksStore?
    let searchPresentation: SearchPresentationState
    let worksSearchPresentation: SearchPresentationState
    let automationsSearchPresentation: SearchPresentationState
    let navPath: [NavDestination]
    let metrics: RootToastMetrics

    private var legacyAccessoryClearance: CGFloat {
        if #available(iOS 26.1, *) { return 0 }
        guard store.isPaired, navPath.isEmpty else { return 0 }
        if searchPresentation.isExpanded || worksSearchPresentation.isExpanded || automationsSearchPresentation.isExpanded {
            return 0
        }
        let snap = MasterAttentionProjector.project(
            store: store,
            works: works,
            includedDeviceIds: nil,
            dismissedIds: store.masterOptimisticDismissedIds,
            snoozedAutomationUntil: store.masterSnoozedAutomations
        )
        return snap.totalCount > 0 ? 56 : 0
    }

    private var bottomPadding: CGFloat {
        if !store.isPaired || store.isBootstrapping {
            return 16
        }
        if navPath.isEmpty {
            if searchPresentation.isExpanded || worksSearchPresentation.isExpanded || automationsSearchPresentation.isExpanded {
                return 16
            }
            let fallbackTabBar: CGFloat = {
                if #available(iOS 26.0, *) { return 64 }
                return 49
            }()
            let measuredTabBar = metrics.tabBottomSafeArea > 0
                ? max(0, metrics.tabBottomSafeArea - metrics.rootBottomSafeArea)
                : fallbackTabBar
            return measuredTabBar + 12 + legacyAccessoryClearance
        }
        switch navPath.last {
        case .chat:
            return max(metrics.chatBottomBarHeight, 0) + 12
        case .topic:
            return max(metrics.topicBottomBarHeight, 0) + 12
        case .automationPlan, .automationRun:
            return 72
        default:
            return 16
        }
    }

    var body: some View {
        Group {
            if let banner = store.lastSyncBanner {
                let hasAction = store.lastSyncBannerActionLabel != nil
                LeverFloatingToast(
                    message: banner,
                    tone: store.lastSyncBannerTone,
                    actionLabel: store.lastSyncBannerActionLabel,
                    onAction: hasAction ? { store.triggerBannerAction() } : nil
                )
                .padding(.bottom, bottomPadding)
                .allowsHitTesting(hasAction)
                .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .animation(.spring(response: 0.3, dampingFraction: 0.86), value: store.lastSyncBanner != nil)
    }
}

struct LeverFloatingToast: View {
    let message: String
    var tone: LeverStore.BannerTone = .standard
    var actionLabel: String? = nil
    var onAction: (() -> Void)? = nil

    private var iconName: String {
        switch tone {
        case .error: return "exclamationmark.triangle.fill"
        case .info: return "bell.fill"
        case .standard: return isWarningOrInfo ? "info.circle.fill" : "checkmark.circle.fill"
        }
    }

    private var iconColor: Color {
        switch tone {
        case .error: return LeverTheme.unreadRed
        case .info: return LeverTheme.inkPrimary
        case .standard: return isWarningOrInfo ? LeverTheme.inkSecondary : LeverTheme.runningEmerald
        }
    }

    private var isWarningOrInfo: Bool {
        let lower = message.lowercased()
        return message.contains("暂不支持")
            || message.contains("暂无")
            || message.contains("失败")
            || message.contains("无法")
            || message.contains("只读")
            || message.contains("不会被清理")
            || lower.contains("failed")
            || lower.contains("cannot")
            || lower.contains("can't")
            || lower.contains("not supported")
            || lower.contains("unsupported")
            || lower.contains("no completed")
            || lower.contains("read-only")
            || lower.contains("unable")
            || lower.contains("won't be cleared")
    }

    var body: some View {
        HStack(spacing: 8) {
            Image(systemName: iconName)
                .font(.system(size: 13.5, weight: .semibold))
                .foregroundStyle(iconColor)
            Text(message)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)

            if let actionLabel, let onAction {
                Button {
                    Haptics.light()
                    onAction()
                } label: {
                    Text(actionLabel)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 4)
                        .background(LeverTheme.surfaceInset, in: Capsule())
                        .overlay(
                            Capsule()
                                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                        )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.leading, 14)
        .padding(.trailing, actionLabel != nil ? 8 : 14)
        .padding(.vertical, actionLabel != nil ? 7 : 9)
        .modifier(ToastCapsuleSurfaceModifier())
        .padding(.horizontal, 20)
    }
}

private struct ToastCapsuleSurfaceModifier: ViewModifier {
    func body(content: Content) -> some View {
        content
            .background(LeverTheme.surfaceElevated.opacity(0.97), in: Capsule())
            .overlay(
                Capsule()
                    .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.75)
            )
            .shadow(color: Color.black.opacity(0.18), radius: 14, x: 0, y: 6)
    }
}

struct LeverBrandMark: View {
    var size: CGFloat = 56

    var body: some View {
        Image("LeverPresetLogo")
            .resizable()
            .scaledToFill()
            .frame(width: size, height: size)
            .clipShape(RoundedRectangle(cornerRadius: size * 0.27, style: .continuous))
            .overlay(
                RoundedRectangle(cornerRadius: size * 0.27, style: .continuous)
                    .strokeBorder(Color.black.opacity(0.08), lineWidth: 0.5)
            )
    }
}

private struct CredentialStorageRecoveryView: View {
    @Bindable var store: LeverStore
    let errorMessage: String
    @State private var showResetConfirm = false

    var body: some View {
        ZStack {
            LeverTheme.canvas.ignoresSafeArea()
            VStack(spacing: 20) {
                LeverBrandMark(size: 58)

                VStack(spacing: 8) {
                    Text(L("无法读取系统钥匙串凭证", "Unable to Access Keychain Credentials"))
                        .font(.system(size: 19, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .multilineTextAlignment(.center)
                    Text(errorMessage)
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .multilineTextAlignment(.center)
                    Text(
                        L(
                            "为保护已配对的电脑与设备身份，Lever 不会在钥匙串暂不可用时覆盖原有配对信息。请先解锁设备后重试。",
                            "To protect your paired computers and device identity, Lever will not overwrite existing credentials while secure storage is unavailable. Unlock your device and retry."
                        )
                    )
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .multilineTextAlignment(.center)
                }
                .padding(.horizontal, 28)

                LiquidGlassGroup(spacing: 12) {
                    VStack(spacing: 10) {
                        LiquidGlassProminentButton(
                            title: L("重试读取", "Retry"),
                            systemImage: "arrow.clockwise",
                            size: .md,
                            isLoading: store.isRetryingCredentialStorage,
                            fullWidth: true
                        ) {
                            Task { await store.retryCredentialStorageBootstrap() }
                        }

                        LiquidGlassCapsuleButton(
                            title: L("重置本地凭证并重新配对", "Reset Local Credentials"),
                            systemImage: "trash",
                            size: .md,
                            role: .destructive,
                            fullWidth: true
                        ) {
                            showResetConfirm = true
                        }
                        .disabled(store.isRetryingCredentialStorage)
                    }
                    .padding(.horizontal, 28)
                }
            }
            .frame(maxWidth: 420)
        }
        .alert(
            L("重置本地凭证？", "Reset Local Credentials?"),
            isPresented: $showResetConfirm
        ) {
            Button(L("取消", "Cancel"), role: .cancel) {}
            Button(L("确认重置", "Reset"), role: .destructive) {
                Task { await store.resetCorruptedLocalCredentials() }
            }
        } message: {
            Text(
                L(
                    "仅当重试仍无法恢复时使用。将清除本机保存的配对记录与本地缓存，之后需要重新配对电脑或重新登录 Lever Cloud。",
                    "Use only if retrying cannot recover access. This clears local pairings and caches on this device, and you will need to pair or sign in again."
                )
            )
        }
    }
}
