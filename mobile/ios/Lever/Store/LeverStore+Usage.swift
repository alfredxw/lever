import Foundation

extension LeverStore {
    private static let usageCacheTTL: TimeInterval = 30

    func deviceSupportsUsage(_ deviceId: String) -> Bool {
        guard let dev = hostDevices.first(where: { $0.id == deviceId }) else {
            return false
        }
        if usageUnsupportedDevices.contains(deviceId) {
            return false
        }
        if dev.online, let node = dev.node, !node.features.isEmpty {
            return node.supportsUsage
        }
        return true
    }

    func deviceLiveSubscriptions(_ deviceId: String, now: Date = Date()) -> [PeerProviderUsage] {
        guard let overview = usageOverviewByDevice[deviceId] else { return [] }
        return overview.subscriptions.filter { sub in
            !sub.liveWindows(at: now).isEmpty || sub.notice == "read_failed"
        }
    }

    func subscriptionUsage(
        deviceId: String,
        providerId: String,
        providerType: String? = nil,
        now: Date = Date()
    ) -> PeerProviderUsage? {
        guard let overview = usageOverviewByDevice[deviceId] else { return nil }
        // Prefer exact providerId / providerIds match first, then unique type match.
        if let exact = overview.subscriptions.first(where: {
            $0.providerId == providerId || ($0.providerIds?.contains(providerId) == true)
        }) {
            return !exact.liveWindows(at: now).isEmpty || exact.notice == "read_failed" ? exact : nil
        }
        if let providerType, !providerType.isEmpty {
            let matches = overview.subscriptions.filter {
                $0.type.lowercased() == providerType.lowercased()
                    && (!$0.liveWindows(at: now).isEmpty || $0.notice == "read_failed")
            }
            if matches.count == 1 {
                return matches[0]
            }
        }
        return nil
    }

    @MainActor
    func loadUsageOverview(deviceId: String, force: Bool = false) async {
        guard let sPath = spacePath, !deviceId.isEmpty else { return }
        guard let dev = hostDevices.first(where: { $0.id == deviceId }) else { return }
        guard dev.online else { return }
        if let node = dev.node, !node.features.isEmpty {
            if !node.supportsUsage {
                usageUnsupportedDevices.insert(deviceId)
                return
            }
            usageUnsupportedDevices.remove(deviceId)
        }
        if usageLoadingDevices.contains(deviceId) { return }
        if !force,
           let last = usageLastFetchedAt[deviceId],
           Date().timeIntervalSince(last) < Self.usageCacheTTL,
           usageOverviewByDevice[deviceId] != nil {
            return
        }

        let revision = workspaceRevision
        usageLoadingDevices.insert(deviceId)
        defer { usageLoadingDevices.remove(deviceId) }

        var queryItems: [URLQueryItem] = []
        let tz = TimeZone.current.identifier
        if !tz.isEmpty {
            queryItems.append(URLQueryItem(name: "tz", value: tz))
        }
        if force {
            queryItems.append(URLQueryItem(name: "refresh", value: "true"))
        }
        var comps = URLComponents()
        comps.queryItems = queryItems
        let suffix = comps.percentEncodedQuery.map { "?\($0)" } ?? ""

        do {
            let overview: DeviceUsageOverview = try await bridge.request(
                "GET",
                path: "\(sPath)/nodes/\(deviceId)/usage/overview\(suffix)"
            )
            guard revision == workspaceRevision else { return }
            usageUnsupportedDevices.remove(deviceId)
            usageErrorByDevice.removeValue(forKey: deviceId)
            usageLastFetchedAt[deviceId] = Date()
            if usageOverviewByDevice[deviceId] != overview {
                usageOverviewByDevice[deviceId] = overview
                db.saveKV(usageOverviewByDevice, forKey: "usage_overview_by_device")
            }
        } catch let LeverCoreError.http(code, _) where code == 404 || code == 501 {
            guard revision == workspaceRevision else { return }
            usageUnsupportedDevices.insert(deviceId)
            usageErrorByDevice.removeValue(forKey: deviceId)
        } catch {
            guard revision == workspaceRevision else { return }
            usageErrorByDevice[deviceId] = error.localizedDescription
        }
    }

    @MainActor
    func loadAllUsageOverviews(force: Bool = false) async {
        let targets = hostDevices.filter { host in
            guard host.online else { return false }
            if let node = host.node, !node.features.isEmpty, !node.supportsUsage {
                usageUnsupportedDevices.insert(host.id)
                return false
            }
            return true
        }
        guard !targets.isEmpty else { return }
        await withTaskGroup(of: Void.self) { group in
            for host in targets {
                group.addTask { [weak self] in
                    await self?.loadUsageOverview(deviceId: host.id, force: force)
                }
            }
        }
    }
}
