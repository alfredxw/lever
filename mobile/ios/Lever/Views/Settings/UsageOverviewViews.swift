import SwiftUI

// MARK: - Formatting & Pace Calculation (Mirrors web/src/features/usage/format.ts)

struct UsageWindowPace: Equatable {
    enum Status: Equatable {
        case fast
        case ok
        case steady
    }

    let usedPercent: Int
    let remainingPercent: Int
    let elapsedPercent: Int?
    let delta: Int?
    let status: Status

    static func compute(for window: UsageWindow, now: Date) -> UsageWindowPace {
        let clampedUsed = max(0, min(100, Int(window.usedPercent.rounded())))
        let remaining = max(0, 100 - clampedUsed)
        let totalSec = Double(window.minutes ?? 0) * 60.0
        var elapsed: Int? = nil
        if totalSec > 0, let reset = window.resetDate, reset > now {
            let remainingSec = min(totalSec, reset.timeIntervalSince(now))
            let ratio = (totalSec - remainingSec) / totalSec
            elapsed = max(0, min(100, Int((ratio * 100.0).rounded())))
        }
        let delta = elapsed.map { clampedUsed - $0 }
        let status: Status
        if clampedUsed >= 90 || (delta != nil && delta! >= 6) {
            status = .fast
        } else if let delta, delta <= -6 {
            status = .ok
        } else {
            status = .steady
        }
        return UsageWindowPace(
            usedPercent: clampedUsed,
            remainingPercent: remaining,
            elapsedPercent: elapsed,
            delta: delta,
            status: status
        )
    }
}

enum UsageDisplay {
    static func windowLabel(_ window: UsageWindow) -> String {
        if window.id == "individual" {
            return L("月度积分", "Monthly Credits")
        }
        let minutes = window.minutes ?? 0
        if minutes <= 0 {
            if let group = window.group, !group.isEmpty {
                return L("额度", "Quota")
            }
            return window.id == "primary" ? L("主要额度", "Primary") : L("次要额度", "Secondary")
        }
        if minutes % 1440 == 0 {
            return "\(minutes / 1440)d"
        }
        if minutes % 60 == 0 {
            return "\(minutes / 60)h"
        }
        return "\(minutes)m"
    }

    static func compactWindowTag(_ window: UsageWindow) -> String {
        if let group = window.group, !group.isEmpty {
            let minutes = window.minutes ?? 0
            if minutes <= 0 && window.id != "individual" {
                return group
            }
            return "\(group) · \(windowLabel(window))"
        }
        return windowLabel(window)
    }

    static func resetCountdown(until date: Date?, now: Date) -> String? {
        guard let date else { return nil }
        let remainingSec = date.timeIntervalSince(now)
        guard remainingSec > 0 else { return nil }
        let totalMin = Int(remainingSec / 60)
        let days = totalMin / 1440
        let hours = (totalMin / 60) % 24
        if days > 0 {
            return hours > 0 ? "\(days)d \(hours)h" : "\(days)d"
        }
        let mins = totalMin % 60
        if hours > 0 {
            return mins > 0 ? "\(hours)h \(mins)m" : "\(hours)h"
        }
        return mins > 0 ? "\(mins)m" : "<1m"
    }

    static func paceBadgeText(for pace: UsageWindowPace) -> String? {
        if pace.usedPercent >= 90 {
            return L("接近上限", "Near limit")
        }
        guard let delta = pace.delta else { return nil }
        if delta >= 6 {
            return L("略快 +\(delta)%", "Fast +\(delta)%")
        }
        if delta <= -6 {
            return L("充裕", "Ample")
        }
        return L("持平", "On pace")
    }

    static func barFillColor(for pace: UsageWindowPace) -> Color {
        if pace.remainingPercent <= 10 {
            return LeverTheme.unreadRed
        }
        if pace.remainingPercent <= 25 || pace.status == .fast {
            return LeverTheme.approvalAmber
        }
        return LeverTheme.inkPrimary
    }

    static func remainingColor(for pace: UsageWindowPace) -> Color {
        if pace.remainingPercent <= 10 {
            return LeverTheme.unreadRed
        }
        if pace.remainingPercent <= 25 {
            return LeverTheme.approvalAmber
        }
        return LeverTheme.inkPrimary
    }

    static func formatTokens(_ n: Int64) -> String {
        guard n > 0 else { return "0" }
        let v = Double(n)
        if v >= 1e9 { return String(format: "%.2fB", v / 1e9) }
        if v >= 1e6 { return String(format: "%.1fM", v / 1e6) }
        if v >= 1e3 { return String(format: "%.1fK", v / 1e3) }
        return "\(n)"
    }

    private static let usdDecimalFormatter: NumberFormatter = {
        let f = NumberFormatter()
        f.numberStyle = .decimal
        f.maximumFractionDigits = 0
        return f
    }()

    private static let shortTimeTodayFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    private static let shortTimeDateFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "MM/dd HH:mm"
        return f
    }()

    static func formatUsd(_ n: Double) -> String {
        guard n.isFinite && n > 0 else { return "$0.00" }
        if n >= 1000 {
            return "$" + (usdDecimalFormatter.string(from: NSNumber(value: n.rounded())) ?? "\(Int(n.rounded()))")
        }
        if n >= 0.01 { return String(format: "$%.2f", n) }
        return String(format: "$%.3f", n)
    }

    static func formatPct(_ ratio: Double) -> String {
        guard ratio.isFinite && ratio > 0 else { return "0%" }
        let pct = ratio * 100.0
        if pct < 0.1 { return "<0.1%" }
        if pct >= 99.95 { return "100%" }
        let s = String(format: "%.1f", pct)
        return (s.hasSuffix(".0") ? String(s.dropLast(2)) : s) + "%"
    }

    static func formatShortTime(_ date: Date) -> String {
        if Calendar.current.isDateInToday(date) {
            return shortTimeTodayFormatter.string(from: date)
        }
        return shortTimeDateFormatter.string(from: date)
    }

    /// Select the primary window pool for compact subscription summaries.
    /// Antigravity reports separate model groups without an overall ungrouped bucket;
    /// prioritize the Gemini group so compact previews stay anchored to Gemini.
    static func summaryWindows(for sub: PeerProviderUsage, now: Date) -> [UsageWindow] {
        let live = sub.liveWindows(at: now)
        guard !live.isEmpty else { return [] }
        let providerKey = (sub.type.isEmpty ? sub.providerId : sub.type).lowercased()
        if providerKey == "antigravity" {
            let gemini = live.filter {
                $0.group?.localizedCaseInsensitiveContains("gemini") == true
            }
            if !gemini.isEmpty { return gemini }
            let ungrouped = live.filter {
                ($0.group?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "").isEmpty
            }
            if !ungrouped.isEmpty { return ungrouped }
            if let firstGroup = live.first(where: {
                !($0.group?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "").isEmpty
            })?.group {
                return live.filter { $0.group == firstGroup }
            }
        }
        return live
    }

    /// Pick the most urgent / primary live window for single-line compact previews.
    static func leadWindow(for sub: PeerProviderUsage, now: Date) -> UsageWindow? {
        let pool = summaryWindows(for: sub, now: now)
        guard !pool.isEmpty else { return nil }
        // Prefer the first window (e.g. 5h) unless another window is critically tight (>= 85% used).
        if let urgent = pool.max(by: { $0.usedPercent < $1.usedPercent }), urgent.usedPercent >= 85 {
            return urgent
        }
        return pool.first
    }

    static func tightestRemaining(for sub: PeerProviderUsage, now: Date) -> Int? {
        let pool = summaryWindows(for: sub, now: now)
        guard let maxUsed = pool.map(\.usedPercent).max() else { return nil }
        return max(0, min(100, Int((100.0 - maxUsed).rounded())))
    }

    static func accountMeta(for sub: PeerProviderUsage) -> String? {
        let label = sub.accountLabel?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let plan = sub.plan?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let nameLower = sub.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        var parts: [String] = []
        if !label.isEmpty && label.lowercased() != nameLower {
            parts.append(label)
        }
        if !plan.isEmpty && !nameLower.contains(plan.lowercased()) {
            parts.append(plan)
        }
        return parts.isEmpty ? nil : parts.joined(separator: " · ")
    }

    static func providerGroupTitle(_ type: String) -> String {
        switch type.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
        case "codex": return "Codex"
        case "claude": return "Claude Code"
        case "antigravity": return "Antigravity"
        case "pi": return "Pi"
        case "dsh": return "DeepSeek Harness"
        case let other where !other.isEmpty:
            return other.prefix(1).uppercased() + other.dropFirst()
        default:
            return type
        }
    }
}

// MARK: - Cross-Host Subscription Deduplication (Mirrors web Proposal A)

struct DeduplicatedHostSubscription: Identifiable {
    let id: String
    var subscription: PeerProviderUsage
    var hosts: [DeviceInfo]
}

struct UsageHostStatusIssue: Identifiable {
    enum Kind: Equatable {
        case offline
        case unsupported
        case error
        case readFailed
        case loading
    }

    let id: String
    let host: DeviceInfo
    let kind: Kind
    let cachedSubscriptions: [PeerProviderUsage]
    let errorMessage: String?
    let failedProviders: [PeerProviderUsage]
    let lastUpdatedAt: Date?
}

enum UsageDeduplication {
    private static let usedTolerancePct: Double = 2.0
    private static let resetToleranceSec: TimeInterval = 5.0

    private static func canonicalType(_ sub: PeerProviderUsage) -> String {
        let raw = sub.type.trimmingCharacters(in: .whitespacesAndNewlines)
        if !raw.isEmpty { return raw.lowercased() }
        return sub.providerId.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
    }

    private static func isStale(_ sub: PeerProviderUsage) -> Bool {
        sub.stale == true || sub.notice == "last_reading"
    }

    private static func isHighEntropyReset(_ date: Date) -> Bool {
        Int(floor(date.timeIntervalSince1970)) % 60 != 0
    }

    private static func windowSignature(_ win: UsageWindow) -> String {
        let grp = (win.group ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let mins = win.minutes ?? 0
        return "\(grp)::\(win.id.lowercased())::\(mins)"
    }

    /// Two live subscriptions belong to the same underlying account pool when:
    /// 1) Both carry a privacy-preserving `accountKey` and the keys match (mismatch -> strictly false).
    /// 2) Otherwise (e.g. one peer runs an older Lever build without `accountKey`), fall back
    ///    conservatively for non-Claude CLIs when every live window matches and at least one active
    ///    window shares an exact-second (non-whole-minute) reset timestamp within 5s.
    static func isSameSubscriptionPool(_ lhs: PeerProviderUsage, _ rhs: PeerProviderUsage, now: Date) -> Bool {
        let lhsType = canonicalType(lhs)
        let rhsType = canonicalType(rhs)
        guard !lhsType.isEmpty, lhsType == rhsType else { return false }

        let lhsKey = lhs.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let rhsKey = rhs.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if !lhsKey.isEmpty && !rhsKey.isEmpty {
            return lhsKey == rhsKey
        }

        // Layer 2 conservative fallback: disabled for Claude (rounded whole-hour resets).
        if lhsType == "claude" {
            return false
        }

        let lhsLive = lhs.liveWindows(at: now)
        let rhsLive = rhs.liveWindows(at: now)
        guard !lhsLive.isEmpty, lhsLive.count == rhsLive.count else { return false }

        var rhsBySig: [String: UsageWindow] = [:]
        rhsBySig.reserveCapacity(rhsLive.count)
        for win in rhsLive {
            let sig = windowSignature(win)
            if rhsBySig[sig] != nil { return false }
            rhsBySig[sig] = win
        }

        var hasHighEntropyAnchor = false
        for winA in lhsLive {
            guard let winB = rhsBySig[windowSignature(winA)] else { return false }
            if abs(winA.usedPercent - winB.usedPercent) > usedTolerancePct {
                return false
            }
            switch (winA.resetDate, winB.resetDate) {
            case let (dateA?, dateB?):
                if abs(dateA.timeIntervalSince(dateB)) > resetToleranceSec {
                    return false
                }
                if winA.usedPercent > 0 && winB.usedPercent > 0
                    && isHighEntropyReset(dateA) && isHighEntropyReset(dateB) {
                    hasHighEntropyAnchor = true
                }
            case (nil, nil):
                continue
            default:
                return false
            }
        }
        return hasHighEntropyAnchor
    }

    private static func pickRepresentative(
        _ current: PeerProviderUsage,
        candidate: PeerProviderUsage
    ) -> PeerProviderUsage {
        let currentStale = isStale(current)
        let candidateStale = isStale(candidate)
        let preferCandidate: Bool
        if currentStale != candidateStale {
            preferCandidate = !candidateStale
        } else {
            let currentTime = current.sampledDate?.timeIntervalSince1970 ?? 0
            let candidateTime = candidate.sampledDate?.timeIntervalSince1970 ?? 0
            preferCandidate = candidateTime > currentTime
        }
        let chosen = preferCandidate ? candidate : current
        let other = preferCandidate ? current : candidate
        let label = (chosen.accountLabel?.isEmpty == false) ? chosen.accountLabel : other.accountLabel
        let plan = (chosen.plan?.isEmpty == false) ? chosen.plan : other.plan
        if label == chosen.accountLabel && plan == chosen.plan {
            return chosen
        }
        return PeerProviderUsage(
            providerId: chosen.providerId,
            providerIds: chosen.providerIds,
            name: chosen.name,
            type: chosen.type,
            pluginId: chosen.pluginId,
            accountKey: chosen.accountKey ?? other.accountKey,
            accountLabel: label,
            plan: plan,
            windows: chosen.windows,
            sampledAt: chosen.sampledAt,
            stale: chosen.stale,
            notice: chosen.notice
        )
    }

    static func deduplicateSingleHost(
        _ subs: [PeerProviderUsage],
        now: Date
    ) -> [PeerProviderUsage] {
        var out: [PeerProviderUsage] = []
        for sub in subs {
            if sub.liveWindows(at: now).isEmpty {
                out.append(sub)
                continue
            }
            if let idx = out.firstIndex(where: {
                !$0.liveWindows(at: now).isEmpty && isSameSubscriptionPool($0, sub, now: now)
            }) {
                out[idx] = pickRepresentative(out[idx], candidate: sub)
            } else {
                out.append(sub)
            }
        }
        return out
    }

    struct ProviderGroup<Item: Identifiable>: Identifiable {
        let type: String
        let items: [Item]
        var grouped: Bool { items.count >= 2 }
        var id: String { "group:\(type)" }
    }

    private static func soonestResetTimestamp(for sub: PeerProviderUsage, now: Date) -> TimeInterval {
        var exhaustedReset = TimeInterval.infinity
        var anyReset = TimeInterval.infinity
        for win in sub.liveWindows(at: now) {
            guard let reset = win.resetDate, reset > now else { continue }
            let ts = reset.timeIntervalSince1970
            if win.usedPercent >= 95 && ts < exhaustedReset { exhaustedReset = ts }
            if ts < anyReset { anyReset = ts }
        }
        return exhaustedReset.isFinite ? exhaustedReset : anyReset
    }

    static func groupByProvider<Item: Identifiable>(
        _ items: [Item],
        subscription: (Item) -> PeerProviderUsage,
        now: Date
    ) -> [ProviderGroup<Item>] {
        var order: [String] = []
        var buckets: [String: [Item]] = [:]
        for item in items {
            let sub = subscription(item)
            let key = (sub.type.isEmpty ? sub.providerId : sub.type).lowercased()
            if buckets[key] == nil {
                order.append(key)
                buckets[key] = [item]
            } else {
                buckets[key]?.append(item)
            }
        }
        return order.map { type in
            let list = buckets[type] ?? []
            guard list.count >= 2 else {
                return ProviderGroup(type: type, items: list)
            }
            let sorted = list.sorted { a, b in
                let subA = subscription(a)
                let subB = subscription(b)
                let remA = UsageDisplay.tightestRemaining(for: subA, now: now)
                let remB = UsageDisplay.tightestRemaining(for: subB, now: now)
                if (remA != nil) != (remB != nil) { return remA != nil }
                guard let remA, let remB else { return false }
                let staleA = isStale(subA)
                let staleB = isStale(subB)
                if staleA != staleB { return !staleA }
                if remA == 0 && remB == 0 {
                    let resetA = soonestResetTimestamp(for: subA, now: now)
                    let resetB = soonestResetTimestamp(for: subB, now: now)
                    if resetA != resetB { return resetA < resetB }
                }
                if remA != remB { return remA > remB }
                return false
            }
            return ProviderGroup(type: type, items: sorted)
        }
    }

    @MainActor
    static func aggregate(
        hosts: [DeviceInfo],
        store: LeverStore,
        now: Date
    ) -> (subscriptions: [DeduplicatedHostSubscription], issues: [UsageHostStatusIssue]) {
        let orderedHosts = hosts.sorted { lhs, rhs in
            if lhs.online != rhs.online { return lhs.online && !rhs.online }
            if lhs.isDesktopActive != rhs.isDesktopActive { return lhs.isDesktopActive && !rhs.isDesktopActive }
            return false
        }

        var deduplicated: [DeduplicatedHostSubscription] = []
        var issues: [UsageHostStatusIssue] = []

        for host in orderedHosts {
            let overview = store.usageOverviewByDevice[host.id]
            let errText = store.usageErrorByDevice[host.id]
            let isLoading = store.usageLoadingDevices.contains(host.id)
            let lastUpdated = overview?.fetchedDate
                ?? overview?.subscriptions.compactMap(\.sampledDate).max()

            if !host.online {
                let cachedLive = (overview?.subscriptions ?? []).filter { !$0.liveWindows(at: now).isEmpty }
                issues.append(UsageHostStatusIssue(
                    id: "\(host.id):offline",
                    host: host,
                    kind: .offline,
                    cachedSubscriptions: cachedLive,
                    errorMessage: nil,
                    failedProviders: [],
                    lastUpdatedAt: lastUpdated
                ))
                continue
            }

            if !store.deviceSupportsUsage(host.id) {
                issues.append(UsageHostStatusIssue(
                    id: "\(host.id):unsupported",
                    host: host,
                    kind: .unsupported,
                    cachedSubscriptions: [],
                    errorMessage: nil,
                    failedProviders: [],
                    lastUpdatedAt: nil
                ))
                continue
            }

            if let errText, !errText.isEmpty, overview == nil {
                issues.append(UsageHostStatusIssue(
                    id: "\(host.id):error",
                    host: host,
                    kind: .error,
                    cachedSubscriptions: [],
                    errorMessage: errText,
                    failedProviders: [],
                    lastUpdatedAt: lastUpdated
                ))
                continue
            }

            guard let overview else {
                if isLoading {
                    issues.append(UsageHostStatusIssue(
                        id: "\(host.id):loading",
                        host: host,
                        kind: .loading,
                        cachedSubscriptions: [],
                        errorMessage: nil,
                        failedProviders: [],
                        lastUpdatedAt: nil
                    ))
                }
                continue
            }

            let liveSubs = overview.subscriptions.filter {
                !$0.liveWindows(at: now).isEmpty && $0.notice != "read_failed"
            }
            let failedSubs = overview.subscriptions.filter { $0.notice == "read_failed" }

            if let errText, !errText.isEmpty {
                // Keep errored host isolated with its cached readings instead of merging stale data.
                issues.append(UsageHostStatusIssue(
                    id: "\(host.id):error",
                    host: host,
                    kind: .error,
                    cachedSubscriptions: liveSubs,
                    errorMessage: errText,
                    failedProviders: [],
                    lastUpdatedAt: lastUpdated
                ))
                continue
            }

            for sub in liveSubs {
                if let matchIdx = deduplicated.firstIndex(where: {
                    isSameSubscriptionPool($0.subscription, sub, now: now)
                }) {
                    deduplicated[matchIdx].subscription = pickRepresentative(
                        deduplicated[matchIdx].subscription,
                        candidate: sub
                    )
                    if !deduplicated[matchIdx].hosts.contains(where: { $0.id == host.id }) {
                        deduplicated[matchIdx].hosts.append(host)
                    }
                } else {
                    let keyPart = sub.accountKey?.trimmingCharacters(in: .whitespacesAndNewlines)
                    let groupId = (keyPart?.isEmpty == false)
                        ? "\(canonicalType(sub))::\(keyPart!)"
                        : "\(canonicalType(sub))::\(host.id)::\(sub.providerId)"
                    deduplicated.append(DeduplicatedHostSubscription(
                        id: groupId,
                        subscription: sub,
                        hosts: [host]
                    ))
                }
            }

            if !failedSubs.isEmpty {
                issues.append(UsageHostStatusIssue(
                    id: "\(host.id):read_failed",
                    host: host,
                    kind: .readFailed,
                    cachedSubscriptions: [],
                    errorMessage: nil,
                    failedProviders: failedSubs,
                    lastUpdatedAt: lastUpdated
                ))
            }
        }

        return (deduplicated, issues)
    }
}

private struct UsageHostPillsFlowLayout: Layout {
    var horizontalSpacing: CGFloat = 5
    var verticalSpacing: CGFloat = 5

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0
        var maxUsedWidth: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > 0 && x + size.width > maxWidth {
                y += rowHeight + verticalSpacing
                x = 0
                rowHeight = 0
            }
            maxUsedWidth = max(maxUsedWidth, x + size.width)
            rowHeight = max(rowHeight, size.height)
            x += size.width + horizontalSpacing
        }
        return CGSize(width: min(maxWidth, maxUsedWidth), height: y + rowHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        var y = bounds.minY
        var rowHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > bounds.minX && x + size.width > bounds.maxX {
                y += rowHeight + verticalSpacing
                x = bounds.minX
                rowHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            rowHeight = max(rowHeight, size.height)
            x += size.width + horizontalSpacing
        }
    }
}

private struct UsageHostPillsView: View {
    let hosts: [DeviceInfo]

    var body: some View {
        UsageHostPillsFlowLayout(horizontalSpacing: 5, verticalSpacing: 5) {
            ForEach(hosts) { host in
                HStack(spacing: 4) {
                    Image(systemName: host.platform.lowercased() == "darwin" ? "laptopcomputer" : "desktopcomputer")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)

                    Text(host.name)
                        .font(LeverTheme.Typography.micro(.medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)

                    if host.route?.lowercased() == "ssh" {
                        Text("SSH")
                            .font(.system(size: 10, weight: .semibold))
                            .tracking(0.6)
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                }
                .padding(.horizontal, 7)
                .padding(.vertical, 3)
                .background(LeverTheme.surfaceInset)
                .clipShape(RoundedRectangle(cornerRadius: 5, style: .continuous))
            }
        }
    }
}

// MARK: - Reusable Monochrome Progress Bar with Optional Elapsed-Time Pace Tick

struct UsagePaceBarView: View {
    let pace: UsageWindowPace
    var height: CGFloat = 5

    var body: some View {
        GeometryReader { geo in
            let w = max(1, geo.size.width)
            let fillW = w * CGFloat(pace.usedPercent) / 100.0
            ZStack(alignment: .leading) {
                Capsule()
                    .fill(LeverTheme.surfaceInset)
                    .frame(height: height)

                if pace.usedPercent > 0 {
                    Capsule()
                        .fill(UsageDisplay.barFillColor(for: pace))
                        .frame(width: max(height, fillW), height: height)
                }

                if let elapsed = pace.elapsedPercent, elapsed > 1, elapsed < 99 {
                    let tickX = max(1, min(w - 2, w * CGFloat(elapsed) / 100.0))
                    RoundedRectangle(cornerRadius: 0.75, style: .continuous)
                        .fill(LeverTheme.inkPrimary.opacity(0.62))
                        .frame(width: 1.5, height: height + 4)
                        .offset(x: tickX - 0.75)
                }
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .leading)
        }
        .frame(height: height + 4)
    }
}

// MARK: - Compact Level-1 Settings Preview Row

struct SettingsUsagePreviewRow: View {
    @Bindable var store: LeverStore
    let action: () -> Void

    private struct CompactLimitItem: Identifiable {
        let id: String
        let hostTag: String?
        let sub: PeerProviderUsage
        let window: UsageWindow
        let pace: UsageWindowPace
    }

    var body: some View {
        TimelineView(.periodic(from: .now, by: 60)) { context in
            let now = context.date
            let items = collectPreviewItems(now: now)
            let shown = selectPreviewItems(items, maxCount: 3)
            let overflow = max(0, items.count - shown.count)
            let showDeviceTag = store.hostDevices.count > 1
            let warningColor = tightestWarningColor(items: items)
            let summary = trailingSummaryText(itemsCount: items.count)

            Button {
                Haptics.light()
                action()
            } label: {
                VStack(alignment: .leading, spacing: shown.isEmpty ? 0 : 9) {
                    HStack(spacing: 11) {
                        Image(systemName: "gauge.with.dots.needle.33percent")
                            .font(.system(size: 13.5, weight: .medium))
                            .foregroundStyle(store.hostDevices.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .frame(width: 28, height: 28)
                            .background(
                                RoundedRectangle(cornerRadius: 7, style: .continuous)
                                    .fill(LeverTheme.surfaceInset)
                            )

                        Text(L("用量与额度", "Usage & Limits"))
                            .font(.system(size: 15, weight: .medium))
                            .foregroundStyle(store.hostDevices.isEmpty ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)

                        Spacer(minLength: 8)

                        if let warningColor {
                            Circle()
                                .fill(warningColor)
                                .frame(width: 7, height: 7)
                        }

                        if !summary.isEmpty {
                            Text(summary)
                                .font(.system(size: 13).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                                .lineLimit(1)
                        } else if !store.usageLoadingDevices.isEmpty {
                            ProgressView()
                                .scaleEffect(0.72)
                        }

                        Image(systemName: "chevron.right")
                            .font(.system(size: 12, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }

                    if !shown.isEmpty {
                        VStack(spacing: 6) {
                            ForEach(shown) { item in
                                HStack(spacing: 7) {
                                    ProviderIconView(
                                        providerId: item.sub.providerId,
                                        providerType: item.sub.type,
                                        pluginId: item.sub.pluginId,
                                        size: 13
                                    )
                                    .foregroundStyle(LeverTheme.inkPrimary)

                                    HStack(spacing: 4) {
                                        Text(item.sub.name)
                                            .font(.system(size: 12.5, weight: .medium))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .lineLimit(1)
                                        Text(UsageDisplay.compactWindowTag(item.window))
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                            .lineLimit(1)
                                        if showDeviceTag, let hostTag = item.hostTag, !hostTag.isEmpty {
                                            Text("· \(hostTag)")
                                                .font(.system(size: 11))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .lineLimit(1)
                                        }
                                    }

                                    Spacer(minLength: 6)

                                    UsagePaceBarView(pace: item.pace, height: 4)
                                        .frame(width: 54)

                                    Text("\(item.pace.remainingPercent)%")
                                        .font(.system(size: 12, weight: .semibold).monospacedDigit())
                                        .foregroundStyle(UsageDisplay.remainingColor(for: item.pace))
                                        .frame(minWidth: 34, alignment: .trailing)
                                }
                            }

                            if overflow > 0 {
                                HStack {
                                    Spacer()
                                    Text(L("还有 \(overflow) 项订阅额度", "+\(overflow) more limits"))
                                        .font(.system(size: 11))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                        }
                        .padding(.leading, 39)
                    }
                }
                .padding(.vertical, 2)
                .contentShape(Rectangle())
            }
            .disabled(store.hostDevices.isEmpty)
        }
    }

    private func collectPreviewItems(now: Date) -> [CompactLimitItem] {
        let aggregated = UsageDeduplication.aggregate(
            hosts: store.hostDevices,
            store: store,
            now: now
        )
        var out: [CompactLimitItem] = []

        for item in aggregated.subscriptions {
            guard let lead = UsageDisplay.leadWindow(for: item.subscription, now: now) else { continue }
            let pace = UsageWindowPace.compute(for: lead, now: now)
            let hostTag: String?
            if item.hosts.count > 1 {
                hostTag = L("\(item.hosts.count) 台主机", "\(item.hosts.count) hosts")
            } else {
                hostTag = item.hosts.first?.name
            }
            out.append(CompactLimitItem(
                id: "\(item.id):\(lead.id)",
                hostTag: hostTag,
                sub: item.subscription,
                window: lead,
                pace: pace
            ))
        }

        // If no online hosts report live subscriptions, surface cached offline/error readings (strictly per host).
        if out.isEmpty {
            for issue in aggregated.issues {
                for sub in issue.cachedSubscriptions {
                    guard let lead = UsageDisplay.leadWindow(for: sub, now: now) else { continue }
                    let pace = UsageWindowPace.compute(for: lead, now: now)
                    out.append(CompactLimitItem(
                        id: "\(issue.host.id):\(sub.providerId):\(lead.id)",
                        hostTag: issue.host.name,
                        sub: sub,
                        window: lead,
                        pace: pace
                    ))
                }
            }
        }
        return out
    }

    /// Prioritizes the most urgent (lowest remaining) items while keeping distinct
    /// provider families visible when more than `maxCount` accounts are configured.
    private func selectPreviewItems(_ items: [CompactLimitItem], maxCount: Int) -> [CompactLimitItem] {
        guard items.count > maxCount else { return items }
        let indexed = Array(items.enumerated())
        let byUrgency: ((offset: Int, element: CompactLimitItem), (offset: Int, element: CompactLimitItem)) -> Bool = { lhs, rhs in
            if lhs.element.pace.usedPercent != rhs.element.pace.usedPercent {
                return lhs.element.pace.usedPercent > rhs.element.pace.usedPercent
            }
            return lhs.offset < rhs.offset
        }
        var bestByType: [String: (offset: Int, element: CompactLimitItem)] = [:]
        for entry in indexed {
            let typeKey = (entry.element.sub.type.isEmpty ? entry.element.sub.providerId : entry.element.sub.type).lowercased()
            if let existing = bestByType[typeKey] {
                if byUrgency(entry, existing) { bestByType[typeKey] = entry }
            } else {
                bestByType[typeKey] = entry
            }
        }
        var chosen = Array(bestByType.values.sorted(by: byUrgency).prefix(maxCount))
        var chosenOffsets = Set(chosen.map(\.offset))
        if chosen.count < maxCount {
            for entry in indexed.sorted(by: byUrgency) where !chosenOffsets.contains(entry.offset) {
                chosen.append(entry)
                chosenOffsets.insert(entry.offset)
                if chosen.count >= maxCount { break }
            }
        }
        return chosen.sorted(by: byUrgency).map(\.element)
    }

    private func tightestWarningColor(items: [CompactLimitItem]) -> Color? {
        guard let minRemaining = items.map(\.pace.remainingPercent).min() else { return nil }
        if minRemaining <= 10 { return LeverTheme.unreadRed }
        if minRemaining <= 25 { return LeverTheme.approvalAmber }
        return nil
    }

    private func trailingSummaryText(itemsCount: Int) -> String {
        if store.hostDevices.isEmpty { return L("未连接", "Offline") }
        var todayTokens: Int64 = 0
        var todayCost: Double = 0
        var weekTokens: Int64 = 0
        var weekCost: Double = 0
        for host in store.hostDevices {
            guard let local = store.usageOverviewByDevice[host.id]?.local else { continue }
            todayTokens += local.today.tokens
            todayCost += local.today.costUsd
            weekTokens += local.last7d.tokens
            weekCost += local.last7d.costUsd
        }
        if todayTokens > 0 || todayCost > 0 {
            if todayCost > 0 && todayTokens > 0 {
                return L(
                    "今日 \(UsageDisplay.formatUsd(todayCost)) · \(UsageDisplay.formatTokens(todayTokens))",
                    "Today \(UsageDisplay.formatUsd(todayCost)) · \(UsageDisplay.formatTokens(todayTokens))"
                )
            }
            return todayCost > 0
                ? L("今日 \(UsageDisplay.formatUsd(todayCost))", "Today \(UsageDisplay.formatUsd(todayCost))")
                : L("今日 \(UsageDisplay.formatTokens(todayTokens))", "Today \(UsageDisplay.formatTokens(todayTokens))")
        }
        if weekTokens > 0 || weekCost > 0 {
            return weekCost > 0
                ? L("7天 \(UsageDisplay.formatUsd(weekCost))", "7d \(UsageDisplay.formatUsd(weekCost))")
                : L("7天 \(UsageDisplay.formatTokens(weekTokens))", "7d \(UsageDisplay.formatTokens(weekTokens))")
        }
        let allUnsupported = !store.hostDevices.isEmpty && store.hostDevices.allSatisfy { !store.deviceSupportsUsage($0.id) }
        if allUnsupported { return L("需升级桌面端", "Update Desktop") }
        return itemsCount > 0 ? "" : L("概览", "Overview")
    }
}

// MARK: - Usage Overview Subpage (Settings → 用量与额度)

struct UsageOverviewView: View {
    @Environment(\.dismiss) private var dismiss
    @Bindable var store: LeverStore

    private enum SummaryRange: String, CaseIterable, Identifiable {
        case today
        case last7d
        var id: String { rawValue }
        var label: String {
            switch self {
            case .today: return L("今日", "Today")
            case .last7d: return L("近 7 天", "Last 7 Days")
            }
        }
    }

    @State private var selectedDeviceId: String? = nil // nil = all devices
    @State private var summaryRange: SummaryRange = .today
    @State private var isRefreshing = false

    private var activeSelectedDeviceId: String? {
        guard let id = selectedDeviceId,
              store.hostDevices.contains(where: { $0.id == id }) else {
            return nil
        }
        return id
    }

    private var scopedDevices: [DeviceInfo] {
        if let id = activeSelectedDeviceId,
           let host = store.hostDevices.first(where: { $0.id == id }) {
            return [host]
        }
        return store.hostDevices
    }

    private var isAnyLoading: Bool {
        isRefreshing || scopedDevices.contains { store.usageLoadingDevices.contains($0.id) }
    }

    var body: some View {
        TimelineView(.periodic(from: .now, by: 60)) { context in
            let now = context.date
            List {
                subscriptionLimitsSections(now: now)
                localOverviewSection
            }
            .listStyle(.insetGrouped)
            .scrollContentBackground(.hidden)
            .refreshable {
                await refreshScoped(force: true)
            }
        }
        .background(LeverTheme.canvas.ignoresSafeArea())
        .floatingTopBar {
            LiquidGlassNavHeader(
                title: L("用量与额度", "Usage & Limits"),
                subtitle: activeSelectedDeviceId.flatMap { id in store.hostDevices.first(where: { $0.id == id })?.name }
                    ?? (store.hostDevices.count == 1 ? store.hostDevices.first?.name : nil),
                onBack: { dismiss() }
            ) {
                HStack(spacing: 8) {
                    if store.hostDevices.count > 1 {
                        LiquidGlassDeviceFilterMenu(
                            hosts: store.hostDevices,
                            selectedDeviceId: $selectedDeviceId,
                            size: 38
                        )
                    }

                    LiquidGlassIconButton(
                        systemImage: "arrow.clockwise",
                        accessibilityLabel: L("刷新用量与额度", "Refresh Usage & Limits"),
                        size: 38,
                        iconSize: 15,
                        isLoading: isAnyLoading
                    ) {
                        Task { await refreshScoped(force: true) }
                    }
                    .disabled(isAnyLoading)
                }
            }
        }
        .background(InteractivePopEnabler())
        .toolbar(.hidden, for: .navigationBar)
        .task {
            await refreshScoped(force: false)
        }
        .onChange(of: selectedDeviceId) { _, _ in
            Task { await refreshScoped(force: false) }
        }
    }

    @MainActor
    private func refreshScoped(force: Bool) async {
        isRefreshing = true
        defer { isRefreshing = false }
        if let id = activeSelectedDeviceId {
            await store.loadUsageOverview(deviceId: id, force: force)
        } else {
            await store.loadAllUsageOverviews(force: force)
        }
    }

    // MARK: - Section 1: Subscription Limits

    @ViewBuilder
    private func subscriptionLimitsSections(now: Date) -> some View {
        let showDeviceHeaders = scopedDevices.count > 1
        let anyPaceTick = scopedDevices.contains { dev in
            (store.usageOverviewByDevice[dev.id]?.subscriptions ?? []).contains { sub in
                sub.liveWindows(at: now).contains { UsageWindowPace.compute(for: $0, now: now).elapsedPercent != nil }
            }
        }

        if scopedDevices.isEmpty {
            Section(L("订阅额度", "Subscription Limits")) {
                Text(L("暂无已配对设备", "No paired devices"))
                    .font(.system(size: 14))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
        } else if !showDeviceHeaders, let host = scopedDevices.first {
            Section {
                deviceSubscriptionRows(for: host, now: now)
            } header: {
                HStack {
                    Text(L("订阅额度", "Subscription Limits"))
                    Spacer()
                    if anyPaceTick {
                        Text(L("竖线 = 时间进度", "Tick = time elapsed"))
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .textCase(nil)
                    }
                }
            }
        } else {
            let aggregated = UsageDeduplication.aggregate(
                hosts: scopedDevices,
                store: store,
                now: now
            )
            let visibleIssues = aggregated.subscriptions.isEmpty
                ? aggregated.issues
                : aggregated.issues.filter { $0.kind != .offline }

            if !aggregated.subscriptions.isEmpty || visibleIssues.isEmpty {
                Section {
                    if aggregated.subscriptions.isEmpty {
                        Text(L("当前未检测到支持订阅额度查询的 Provider", "No quota-reporting providers detected"))
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.vertical, 2)
                    } else {
                        let groups = UsageDeduplication.groupByProvider(
                            aggregated.subscriptions,
                            subscription: \.subscription,
                            now: now
                        )
                        ForEach(groups) { group in
                            if group.grouped {
                                providerGroupHeaderRow(
                                    sample: group.items[0].subscription,
                                    type: group.type,
                                    count: group.items.count
                                )
                            }
                            ForEach(group.items) { item in
                                providerLimitBlock(
                                    sub: item.subscription,
                                    sharedHosts: item.hosts,
                                    hostOnline: true,
                                    now: now
                                )
                            }
                        }
                    }
                } header: {
                    HStack {
                        Text(L("订阅额度", "Subscription Limits"))
                        Spacer()
                        if anyPaceTick {
                            Text(L("竖线 = 时间进度", "Tick = time elapsed"))
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .textCase(nil)
                        }
                    }
                }
            }

            if !visibleIssues.isEmpty {
                Section {
                    ForEach(visibleIssues) { issue in
                        hostStatusIssueBlock(issue: issue, now: now)
                    }
                } header: {
                    HStack {
                        Text(L("主机状态", "Host Status"))
                        Spacer()
                        if aggregated.subscriptions.isEmpty && anyPaceTick {
                            Text(L("竖线 = 时间进度", "Tick = time elapsed"))
                                .font(.system(size: 11))
                                .foregroundStyle(LeverTheme.inkTertiary)
                                .textCase(nil)
                        }
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func hostStatusIssueBlock(issue: UsageHostStatusIssue, now: Date) -> some View {
        let host = issue.host
        let isSsh = host.route?.lowercased() == "ssh"
        let dotColor: Color = {
            switch issue.kind {
            case .offline: return LeverTheme.inkTertiary.opacity(0.6)
            case .unsupported: return LeverTheme.approvalAmber
            case .error, .readFailed: return LeverTheme.unreadRed
            case .loading: return LeverTheme.runningEmerald
            }
        }()
        let badgeText: String? = {
            switch issue.kind {
            case .offline: return L("离线", "Offline")
            case .unsupported: return L("需升级", "Update")
            case .error: return L("异常", "Error")
            case .readFailed: return nil
            case .loading: return L("读取中", "Loading")
            }
        }()
        let isHostLoading = store.usageLoadingDevices.contains(host.id)

        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                Circle()
                    .fill(dotColor)
                    .frame(width: 6, height: 6)

                Image(systemName: host.platform.lowercased() == "darwin" ? "laptopcomputer" : "desktopcomputer")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)

                Text(host.name)
                    .font(.system(size: 14, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)

                if isSsh {
                    Text("SSH")
                        .font(.system(size: 10, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1.5)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                }

                if let badgeText {
                    Text("· \(badgeText)")
                        .font(.system(size: 11.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }

                Spacer(minLength: 6)

                if (issue.kind == .error || issue.kind == .readFailed) && host.online {
                    Button {
                        Haptics.light()
                        Task { await store.loadUsageOverview(deviceId: host.id, force: true) }
                    } label: {
                        HStack(spacing: 4) {
                            if isHostLoading {
                                ProgressView()
                                    .scaleEffect(0.65)
                            } else {
                                Image(systemName: "arrow.clockwise")
                                    .font(.system(size: 10.5, weight: .semibold))
                            }
                            Text(L("重试", "Retry"))
                                .font(.system(size: 11.5, weight: .medium))
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(LeverTheme.surfaceInset)
                        .clipShape(Capsule())
                    }
                    .buttonStyle(.plain)
                    .disabled(isHostLoading)
                }
            }

            switch issue.kind {
            case .offline:
                if !issue.cachedSubscriptions.isEmpty {
                    let timeDesc = issue.lastUpdatedAt.map {
                        L("已离线 · 上次更新于 \(UsageDisplay.formatShortTime($0))（暂不可用）",
                          "Offline · Last updated \(UsageDisplay.formatShortTime($0))")
                    } ?? L("已离线 · 显示上次缓存快照（暂不可用）", "Offline · Showing cached snapshot")
                    Text(timeDesc)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.approvalAmber)
                } else {
                    Text(L("设备当前离线，暂无可用额度缓存", "Device is offline. No cached limits available."))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            case .unsupported:
                Text(L("请升级「\(host.name)」上的桌面端 Lever 以查看订阅额度", "Update Lever Desktop on \(host.name) to view subscription limits"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
            case .loading:
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(L("正在读取订阅额度…", "Reading subscription limits…"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            case .readFailed:
                if issue.failedProviders.isEmpty {
                    Text(L("暂时无法读取实时额度，请稍后重试", "Unable to read live quota. Try again later."))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                } else {
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(issue.failedProviders) { sub in
                            VStack(alignment: .leading, spacing: 2) {
                                HStack(spacing: 6) {
                                    ProviderIconView(
                                        providerId: sub.providerId,
                                        providerType: sub.type,
                                        pluginId: sub.pluginId,
                                        size: 12
                                    )
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                    Text(sub.name)
                                        .font(.system(size: 12.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(1)
                                }
                                Text(L("暂时无法读取实时额度，请稍后重试", "Unable to read live quota. Try again later."))
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                        }
                    }
                }
            case .error:
                if !issue.cachedSubscriptions.isEmpty {
                    let timeDesc = issue.lastUpdatedAt.map {
                        L("查询失败 · 展示上次缓存（\(UsageDisplay.formatShortTime($0))）",
                          "Query failed · Cached snapshot (\(UsageDisplay.formatShortTime($0)))")
                    } ?? L("查询失败 · 展示上次缓存快照", "Query failed · Showing cached snapshot")
                    Text(timeDesc)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.approvalAmber)
                } else {
                    Text(L("读取失败：\(issue.errorMessage ?? L("暂不可用", "Unavailable"))", "Failed to read: \(issue.errorMessage ?? "Unavailable")"))
                        .font(.system(size: 12.5))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
            }

            if !issue.cachedSubscriptions.isEmpty {
                VStack(alignment: .leading, spacing: 10) {
                    ForEach(issue.cachedSubscriptions) { sub in
                        providerLimitBlock(
                            sub: sub,
                            sharedHosts: nil,
                            hostOnline: false,
                            showNotice: false,
                            now: now
                        )
                    }
                }
                .opacity(0.65)
            }
        }
        .padding(.vertical, 4)
    }

    @ViewBuilder
    private func deviceSubscriptionRows(for host: DeviceInfo, now: Date) -> some View {
        let supports = store.deviceSupportsUsage(host.id)
        let overview = store.usageOverviewByDevice[host.id]
        let subs = store.deviceLiveSubscriptions(host.id, now: now)
        let isLoading = store.usageLoadingDevices.contains(host.id)
        let errText = store.usageErrorByDevice[host.id]

        if !supports {
            HStack(spacing: 8) {
                Image(systemName: "arrow.up.circle")
                    .font(.system(size: 14))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(L("请升级「\(host.name)」上的桌面端 Lever 以查看订阅额度与用量", "Update Lever Desktop on \(host.name) to view subscription limits and usage"))
                    .font(.system(size: 13))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
            .padding(.vertical, 2)
        } else if !subs.isEmpty {
            let deduped = UsageDeduplication.deduplicateSingleHost(subs, now: now)
            let groups = UsageDeduplication.groupByProvider(
                deduped,
                subscription: { $0 },
                now: now
            )
            ForEach(groups) { group in
                if group.grouped {
                    providerGroupHeaderRow(
                        sample: group.items[0],
                        type: group.type,
                        count: group.items.count
                    )
                }
                ForEach(group.items) { sub in
                    providerLimitBlock(sub: sub, hostOnline: host.online, now: now)
                }
            }
        } else if isLoading && overview == nil {
            HStack(spacing: 10) {
                ProgressView()
                    .controlSize(.small)
                Text(L("正在读取订阅额度…", "Reading subscription limits…"))
                    .font(.system(size: 13.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
            .padding(.vertical, 4)
        } else if !host.online && overview == nil {
            Text(L("设备当前离线，恢复连接后可获取订阅额度", "Device is offline. Subscription limits will update once reconnected."))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.vertical, 2)
        } else if let errText, !errText.isEmpty, overview == nil {
            Text(L("读取失败：\(errText)", "Failed to read: \(errText)"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .padding(.vertical, 2)
        } else {
            Text(L("当前未检测到支持订阅额度查询的 Provider", "No quota-reporting providers detected"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.vertical, 2)
        }
    }

    private func providerGroupHeaderRow(
        sample: PeerProviderUsage,
        type: String,
        count: Int
    ) -> some View {
        HStack(spacing: 7) {
            ProviderIconView(
                providerId: sample.providerId,
                providerType: sample.type,
                pluginId: sample.pluginId,
                size: 13
            )
            .foregroundStyle(LeverTheme.inkSecondary)

            Text(UsageDisplay.providerGroupTitle(type))
                .font(.system(size: 12.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)

            Text("\(count)")
                .font(.system(size: 11, weight: .medium).monospacedDigit())
                .foregroundStyle(LeverTheme.inkTertiary)
                .padding(.horizontal, 6)
                .padding(.vertical, 1.5)
                .background(LeverTheme.surfaceInset)
                .clipShape(Capsule())

            Spacer()
        }
        .padding(.vertical, 1)
    }

    private func providerLimitBlock(
        sub: PeerProviderUsage,
        sharedHosts: [DeviceInfo]? = nil,
        hostOnline: Bool,
        showNotice: Bool = true,
        now: Date
    ) -> some View {
        let windows = sub.liveWindows(at: now)
        let leadPace = UsageDisplay.summaryWindows(for: sub, now: now).first.map {
            UsageWindowPace.compute(for: $0, now: now)
        }
        let badge = leadPace.flatMap(UsageDisplay.paceBadgeText(for:))
        let accountMeta = UsageDisplay.accountMeta(for: sub)

        return VStack(alignment: .leading, spacing: 9) {
            HStack(spacing: 8) {
                ProviderIconView(
                    providerId: sub.providerId,
                    providerType: sub.type,
                    pluginId: sub.pluginId,
                    size: 16
                )
                .foregroundStyle(LeverTheme.inkPrimary)

                VStack(alignment: .leading, spacing: 1.5) {
                    Text(sub.name)
                        .font(.system(size: 14.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .lineLimit(1)
                    if let accountMeta {
                        Text(accountMeta)
                            .font(.system(size: 11.5))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 6)

                if let badge, let leadPace {
                    Text(badge)
                        .font(.system(size: 11, weight: .medium).monospacedDigit())
                        .foregroundStyle(paceBadgeForeground(leadPace))
                        .padding(.horizontal, 7)
                        .padding(.vertical, 2.5)
                        .background(paceBadgeBackground(leadPace))
                        .clipShape(Capsule())
                }
            }

            if let sharedHosts, !sharedHosts.isEmpty {
                UsageHostPillsView(hosts: sharedHosts)
            }

            if showNotice, let notice = providerNoticeText(sub: sub, hostOnline: hostOnline) {
                Text(notice)
                    .font(.system(size: 11.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }

            ForEach(Array(windows.enumerated()), id: \.element.id) { idx, win in
                let pace = UsageWindowPace.compute(for: win, now: now)
                let showGroup = (win.group?.isEmpty == false) && win.group != (idx > 0 ? windows[idx - 1].group : nil)
                let countdown = UsageDisplay.resetCountdown(until: win.resetDate, now: now)

                VStack(alignment: .leading, spacing: 4) {
                    if showGroup, let group = win.group {
                        Text(group)
                            .font(.system(size: 11.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.top, idx > 0 ? 2 : 0)
                    }

                    HStack(alignment: .firstTextBaseline, spacing: 6) {
                        Text(UsageDisplay.windowLabel(win))
                            .font(.system(size: 12.5, weight: .medium))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        if let countdown {
                            Text(L("\(countdown) 后重置", "Resets in \(countdown)"))
                                .font(.system(size: 11.5).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                        Spacer(minLength: 6)
                        Text(L("剩余 \(pace.remainingPercent)%", "\(pace.remainingPercent)% left"))
                            .font(.system(size: 12.5, weight: .semibold).monospacedDigit())
                            .foregroundStyle(UsageDisplay.remainingColor(for: pace))
                    }

                    UsagePaceBarView(pace: pace, height: 5)
                }
            }
        }
        .padding(.vertical, 4)
    }

    private func paceBadgeForeground(_ pace: UsageWindowPace) -> Color {
        if pace.remainingPercent <= 10 { return LeverTheme.unreadRed }
        if pace.status == .fast { return LeverTheme.approvalAmber }
        if pace.status == .ok { return LeverTheme.runningEmerald }
        return LeverTheme.inkSecondary
    }

    private func paceBadgeBackground(_ pace: UsageWindowPace) -> Color {
        if pace.remainingPercent <= 10 { return LeverTheme.unreadRed.opacity(0.12) }
        if pace.status == .fast { return LeverTheme.approvalAmberSoft }
        if pace.status == .ok { return LeverTheme.runningEmeraldSoft }
        return LeverTheme.surfaceInset
    }

    private func providerNoticeText(sub: PeerProviderUsage, hostOnline: Bool) -> String? {
        if sub.notice == "read_failed" {
            return L("暂时无法读取实时额度，下拉可重新探测", "Unable to read live quota. Pull to refresh.")
        }
        if !hostOnline {
            if let sampled = sub.sampledDate {
                return L("设备离线 · 展示上次读取（\(UsageDisplay.formatShortTime(sampled))）", "Offline · Last reading (\(UsageDisplay.formatShortTime(sampled)))")
            }
            return L("设备离线 · 展示上次缓存快照", "Offline · Showing cached snapshot")
        }
        if sub.stale == true || sub.notice == "last_reading" {
            if let sampled = sub.sampledDate {
                return L("上次成功读取于 \(UsageDisplay.formatShortTime(sampled))", "Last successful reading at \(UsageDisplay.formatShortTime(sampled))")
            }
            return L("上次成功读取的额度", "Last successful reading")
        }
        return nil
    }

    // MARK: - Section 2: Quick Local Usage Overview (Today / 7d)

    private var aggregatedLocalPeriod: (period: LocalUsageQuickPeriod, hasData: Bool, latestRead: Date?, hasOfflineCache: Bool) {
        var tokens: Int64 = 0
        var cost: Double = 0
        var weightedHitNumerator: Double = 0
        var weightedHitDenom: Double = 0
        var sessions = 0
        var runs = 0
        var hasData = false
        var latestRead: Date? = nil
        var hasOfflineCache = false

        for host in scopedDevices {
            guard let overview = store.usageOverviewByDevice[host.id],
                  let local = overview.local else { continue }
            hasData = true
            if !host.online { hasOfflineCache = true }
            let bucket = (summaryRange == .today) ? local.today : local.last7d
            tokens += bucket.tokens
            cost += bucket.costUsd
            sessions += bucket.sessions
            runs += bucket.runs
            if bucket.tokens > 0 {
                weightedHitNumerator += bucket.cacheHitRate * Double(bucket.tokens)
                weightedHitDenom += Double(bucket.tokens)
            }
            if let d = overview.fetchedDate ?? local.readAt.flatMap(UsageDateParser.parse) {
                if latestRead == nil || d > latestRead! {
                    latestRead = d
                }
            }
        }
        let hitRate = weightedHitDenom > 0 ? (weightedHitNumerator / weightedHitDenom) : 0
        return (
            LocalUsageQuickPeriod(
                tokens: tokens,
                costUsd: cost,
                cacheHitRate: hitRate,
                sessions: sessions,
                runs: runs
            ),
            hasData,
            latestRead,
            hasOfflineCache
        )
    }

    private var localOverviewSection: some View {
        let agg = aggregatedLocalPeriod
        return Section {
            VStack(alignment: .leading, spacing: 12) {
                Picker(L("统计范围", "Time Range"), selection: $summaryRange) {
                    ForEach(SummaryRange.allCases) { range in
                        Text(range.label).tag(range)
                    }
                }
                .pickerStyle(.segmented)
                .labelsHidden()
                .onChange(of: summaryRange) { _, _ in
                    Haptics.light()
                }

                if !agg.hasData && isAnyLoading {
                    HStack(spacing: 10) {
                        ProgressView().controlSize(.small)
                        Text(L("正在汇总消耗概览…", "Loading usage overview…"))
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .padding(.vertical, 6)
                } else {
                    HStack(alignment: .top, spacing: 0) {
                        VStack(alignment: .leading, spacing: 3) {
                            Text(L("处理 Tokens", "Tokens"))
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(UsageDisplay.formatTokens(agg.period.tokens))
                                .font(.system(size: 21, weight: .bold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("缓存命中 \(UsageDisplay.formatPct(agg.period.cacheHitRate))", "Cache hit \(UsageDisplay.formatPct(agg.period.cacheHitRate))"))
                                .font(.system(size: 12).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)

                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(width: 0.5, height: 54)
                            .padding(.horizontal, 12)

                        VStack(alignment: .leading, spacing: 3) {
                            Text(L("估算费用", "Est. Cost"))
                                .font(.system(size: 12, weight: .medium))
                                .foregroundStyle(LeverTheme.inkTertiary)
                            Text(UsageDisplay.formatUsd(agg.period.costUsd))
                                .font(.system(size: 21, weight: .bold).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkPrimary)
                            Text(L("\(agg.period.sessions) 会话 · \(agg.period.runs) 轮", "\(agg.period.sessions) sessions · \(agg.period.runs) runs"))
                                .font(.system(size: 12).monospacedDigit())
                                .foregroundStyle(LeverTheme.inkSecondary)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)
                    }
                    .padding(.top, 2)
                }
            }
            .padding(.vertical, 4)
        } header: {
            Text(L("消耗概览", "Usage Overview"))
        } footer: {
            Text(localOverviewFooter(latestRead: agg.latestRead, hasOfflineCache: agg.hasOfflineCache))
        }
    }

    private func localOverviewFooter(latestRead: Date?, hasOfflineCache: Bool) -> String {
        var parts: [String] = [L("聚合电脑端 Lever 与 CLI 会话的等效估算", "Estimated API-equivalent usage across Lever and CLI sessions")]
        if let latestRead {
            parts.append(L("更新于 \(UsageDisplay.formatShortTime(latestRead))", "Updated \(UsageDisplay.formatShortTime(latestRead))"))
        }
        if hasOfflineCache {
            parts.append(L("含离线设备缓存", "Includes offline cached devices"))
        }
        return parts.joined(separator: " · ")
    }
}
