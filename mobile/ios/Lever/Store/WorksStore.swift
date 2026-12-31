import CryptoKit
import Foundation
import Observation
import UserNotifications

/// A local note edit and the saved version it started from.
struct NoteDraft: Codable, Sendable {
    var base: TaskNote
    var title: String
    var project: String? = nil
    var markdown: String
    var assets: [String] = []
    var conflict = false
    var editGeneration: Int = 0
    var clientEditGen: Int = 0
    var clientSessionId: String = ""
    var updatedAt: Int64 = 0
    var queuedInDropbox: Bool = false
    var lastQueuedMutationId: String? = nil
    var queuedMutationIds: [String] = []

    init(
        base: TaskNote,
        title: String,
        project: String? = nil,
        markdown: String,
        assets: [String] = [],
        conflict: Bool = false,
        editGeneration: Int = 0,
        clientEditGen: Int = 0,
        clientSessionId: String = "",
        updatedAt: Int64 = Int64(Date().timeIntervalSince1970 * 1000),
        queuedInDropbox: Bool = false,
        lastQueuedMutationId: String? = nil,
        queuedMutationIds: [String] = []
    ) {
        self.base = base
        self.title = title
        self.project = project
        self.markdown = markdown
        self.assets = assets
        self.conflict = conflict
        self.editGeneration = editGeneration
        self.clientEditGen = clientEditGen
        self.clientSessionId = clientSessionId
        self.updatedAt = updatedAt
        self.queuedInDropbox = queuedInDropbox
        self.lastQueuedMutationId = lastQueuedMutationId
        self.queuedMutationIds = queuedMutationIds
    }

    enum CodingKeys: String, CodingKey {
        case base, title, project, markdown, assets, conflict, editGeneration, clientEditGen, clientSessionId, updatedAt, queuedInDropbox, lastQueuedMutationId, queuedMutationIds
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        base = try c.decode(TaskNote.self, forKey: .base)
        title = try c.decode(String.self, forKey: .title)
        project = try c.decodeIfPresent(String.self, forKey: .project)
        markdown = try c.decode(String.self, forKey: .markdown)
        assets = try c.decodeIfPresent([String].self, forKey: .assets) ?? []
        conflict = try c.decodeIfPresent(Bool.self, forKey: .conflict) ?? false
        editGeneration = try c.decodeIfPresent(Int.self, forKey: .editGeneration) ?? 0
        clientEditGen = try c.decodeIfPresent(Int.self, forKey: .clientEditGen) ?? 0
        clientSessionId = try c.decodeIfPresent(String.self, forKey: .clientSessionId) ?? ""
        updatedAt = try c.decodeIfPresent(Int64.self, forKey: .updatedAt) ?? 0
        queuedInDropbox = try c.decodeIfPresent(Bool.self, forKey: .queuedInDropbox) ?? false
        lastQueuedMutationId = try c.decodeIfPresent(String.self, forKey: .lastQueuedMutationId)
        let decodedIds = try c.decodeIfPresent([String].self, forKey: .queuedMutationIds) ?? []
        if decodedIds.isEmpty, let last = lastQueuedMutationId, !last.isEmpty {
            queuedMutationIds = [last]
        } else {
            queuedMutationIds = decodedIds
        }
    }
}

struct NoteSaveAck: Equatable, Sendable {
    let seq: Int
    let key: String
    let version: String
    let clientEditGen: Int
    let clientSessionId: String
    let merged: Bool
    let sentTitle: String?
    let sentProject: String?
    let sentMarkdown: String?
    let saved: TaskNote
}

private struct CachedDeviceAccess: Codable, Sendable {
    let level: String
    let readOnlyFs: Bool
}

private struct RecentDispatchMemory: Codable, Sendable {
    var recentIds: [String] = []
    var bySource: [String: String] = [:]
}

enum DispatchAgentReason: Equatable, Sendable {
    case manual
    case assigned
    case sourceDefault
    case projectLinked
    case noteDefault
    case recent
    case only

    var label: String? {
        switch self {
        case .assigned: L("已指派", "Assigned")
        case .sourceDefault: L("来源默认", "Source Default")
        case .projectLinked: L("同项目绑定", "Project Agent")
        case .noteDefault: L("笔记默认", "Note Default")
        case .recent: L("上次使用", "Last Used")
        case .manual, .only: nil
        }
    }
}

/// Shared cached formatters and ISO timestamp cache for Works & Automations (main-thread).
@MainActor
enum WorksDateFormatting {
    private static let dueFormatter: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyy-MM-dd HH:mm"
        return f
    }()

    private static let hhmmFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    private static let mdFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "M/d"
        return f
    }()

    private static let ymdFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "yy/M/d"
        return f
    }()

    private static let mdTimeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "M/d HH:mm"
        return f
    }()

    private static let ymdTimeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "yy/M/d HH:mm"
        return f
    }()

    private static let dayFormatter = DateFormatter()
    private static let yearDayFormatter = DateFormatter()
    private static var configuredDayFormatTag: String? = nil

    private static func ensureDayFormattersLocale() {
        let tag = AppLocalization.shared.languageTag
        guard configuredDayFormatTag != tag else { return }
        configuredDayFormatTag = tag
        let loc = AppLocalization.shared.locale
        let isZh = AppLocalization.shared.isChinese
        dayFormatter.locale = loc
        dayFormatter.dateFormat = isZh ? "M 月 d 日" : "MMM d"
        yearDayFormatter.locale = loc
        yearDayFormatter.dateFormat = isZh ? "yyyy 年 M 月 d 日" : "MMM d, yyyy"
    }

    private static let isoFractional: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()

    private static let isoStandard = ISO8601DateFormatter()

    private static var dueCache: [String: Date] = [:]
    private static var isoCache: [String: Date] = [:]
    private static var cleanedPreviewCache: [String: String] = [:]

    static func parseDueDate(_ dueDate: String, allDayTime: String) -> Date? {
        let key = "\(dueDate)|\(allDayTime)"
        if let hit = dueCache[key] { return hit }
        let parts = allDayTime.split(separator: ":").compactMap { Int($0) }
        let hh = parts.count >= 1 ? parts[0] : 9
        let mm = parts.count >= 2 ? parts[1] : 0
        let formatted = String(format: "%@ %02d:%02d", dueDate, hh, mm)
        guard let parsed = dueFormatter.date(from: formatted) else { return nil }
        if dueCache.count > 512 { dueCache.removeAll(keepingCapacity: true) }
        dueCache[key] = parsed
        return parsed
    }

    static func parseISO(_ raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        if let hit = isoCache[raw] { return hit }
        let parsed = isoFractional.date(from: raw) ?? isoStandard.date(from: raw)
        if let parsed {
            if isoCache.count > 1024 { isoCache.removeAll(keepingCapacity: true) }
            isoCache[raw] = parsed
        }
        return parsed
    }

    static func formatTime(_ date: Date) -> String {
        hhmmFormatter.string(from: date)
    }

    static func formatShortDate(_ date: Date, sameYear: Bool) -> String {
        (sameYear ? mdFormatter : ymdFormatter).string(from: date)
    }

    static func formatCompactRunTime(_ iso: String, now: Date = .now) -> String {
        guard let d = parseISO(iso) else {
            return String(iso.prefix(16)).replacingOccurrences(of: "T", with: " ")
        }
        let cal = Calendar.current
        if cal.isDateInToday(d) {
            return hhmmFormatter.string(from: d)
        }
        if cal.component(.year, from: d) == cal.component(.year, from: now) {
            return mdTimeFormatter.string(from: d)
        }
        return ymdTimeFormatter.string(from: d)
    }

    static func formatDayLabel(_ iso: String, now: Date = .now) -> String {
        guard let d = parseISO(iso) else { return L("更早", "Earlier") }
        let cal = Calendar.current
        if cal.isDateInToday(d) { return L("今天", "Today") }
        if cal.isDateInYesterday(d) { return L("昨天", "Yesterday") }
        ensureDayFormattersLocale()
        let sameYear = cal.component(.year, from: d) == cal.component(.year, from: now)
        return (sameYear ? dayFormatter : yearDayFormatter).string(from: d)
    }

    static func formatDuration(start: String?, end: String?) -> String? {
        guard let d1 = parseISO(start), let d2 = parseISO(end) else { return nil }
        let sec = Int(round(d2.timeIntervalSince(d1)))
        guard sec >= 0 else { return nil }
        if sec < 60 { return "\(sec)s" }
        let m = sec / 60
        let r = sec % 60
        return r > 0 ? "\(m)m \(r)s" : "\(m)m"
    }

    static func cleanPreview(_ text: String) -> String {
        if let hit = cleanedPreviewCache[text] { return hit }
        let cleaned = text
            .replacingOccurrences(of: "**", with: "")
            .replacingOccurrences(of: "__", with: "")
            .replacingOccurrences(of: "`", with: "")
            .split(whereSeparator: \.isNewline)
            .map { line -> String in
                var s = line.trimmingCharacters(in: .whitespaces)
                if s.hasPrefix("#") {
                    while s.first == "#" { s.removeFirst() }
                    s = s.trimmingCharacters(in: .whitespaces)
                }
                return s
            }
            .filter { !$0.isEmpty }
            .joined(separator: " ")
        if cleanedPreviewCache.count > 512 { cleanedPreviewCache.removeAll(keepingCapacity: true) }
        cleanedPreviewCache[text] = cleaned
        return cleaned
    }
}

enum DeadlineUrgency: Hashable {
    case overdue
    case today
    case soon
    case normal
}

/// Quick task-level snooze presets aligned with Desktop `taskTriageLogic.ts`.
enum TaskSnoozePreset: String, CaseIterable, Identifiable, Hashable {
    case oneHour
    case threeHours
    case tomorrow
    case threeDays
    case nextMonday

    var id: String { rawValue }

    var label: String {
        switch self {
        case .oneHour: L("1 小时后", "In 1 hour")
        case .threeHours: L("3 小时后", "In 3 hours")
        case .tomorrow: L("明天上午", "Tomorrow morning")
        case .threeDays: L("3 天后", "In 3 days")
        case .nextMonday: L("下周一", "Next Monday")
        }
    }

    func targetDate(from now: Date = .now) -> Date {
        let cal = Calendar.current
        switch self {
        case .oneHour:
            return now.addingTimeInterval(3600)
        case .threeHours:
            return now.addingTimeInterval(3 * 3600)
        case .tomorrow:
            let next = cal.date(byAdding: .day, value: 1, to: now) ?? now.addingTimeInterval(86_400)
            return cal.date(bySettingHour: 9, minute: 0, second: 0, of: next) ?? next
        case .threeDays:
            let next = cal.date(byAdding: .day, value: 3, to: now) ?? now.addingTimeInterval(3 * 86_400)
            return cal.date(bySettingHour: 9, minute: 0, second: 0, of: next) ?? next
        case .nextMonday:
            let weekday = cal.component(.weekday, from: now) // 1=Sun, 2=Mon..7=Sat
            let daysUntilMonday = weekday == 1 ? 1 : (9 - weekday)
            let next = cal.date(byAdding: .day, value: daysUntilMonday, to: now) ?? now.addingTimeInterval(Double(daysUntilMonday) * 86_400)
            return cal.date(bySettingHour: 9, minute: 0, second: 0, of: next) ?? next
        }
    }

    @MainActor
    func hint(from now: Date = .now) -> String {
        let targetMs = Int64(targetDate(from: now).timeIntervalSince1970 * 1000)
        return Self.formatSnoozeLabel(untilMs: targetMs, now: now)
    }

    @MainActor
    static func formatSnoozeLabel(untilMs: Int64, now: Date = .now) -> String {
        let date = Date(timeIntervalSince1970: Double(untilMs) / 1000)
        let cal = Calendar.current
        let timeText = WorksDateFormatting.formatTime(date)
        if cal.isDateInToday(date) { return L("今天 \(timeText)", "Today \(timeText)") }
        if cal.isDateInTomorrow(date) { return L("明天 \(timeText)", "Tomorrow \(timeText)") }
        let sameYear = cal.component(.year, from: date) == cal.component(.year, from: now)
        return "\(WorksDateFormatting.formatShortDate(date, sameYear: sameYear)) \(timeText)"
    }
}

/// Primary reason a task surfaces in the Works Inbox, aligned with Desktop `taskBoardModel.ts`.
enum InboxReason: String, CaseIterable, Identifiable, Hashable {
    case request
    case attention
    case deadline
    case snoozed
    case review
    case unconfirmed

    var id: String { rawValue }

    var rank: Int {
        switch self {
        case .request: 0
        case .attention: 1
        case .deadline: 2
        case .snoozed: 3
        case .review: 4
        case .unconfirmed: 5
        }
    }

    var label: String {
        switch self {
        case .request: L("需审批", "Approval")
        case .attention: L("执行失败", "Failed")
        case .deadline: L("即将截止", "Due Soon")
        case .snoozed: L("暂缓到期", "Snooze Ended")
        case .review: L("待验收", "Review")
        case .unconfirmed: L("待确认", "Triage")
        }
    }

    var icon: String {
        switch self {
        case .request: "hand.raised.fill"
        case .attention: "exclamationmark.triangle.fill"
        case .deadline: "clock.badge.exclamationmark"
        case .snoozed: "alarm.fill"
        case .review: "checkmark.seal.fill"
        case .unconfirmed: "sparkles"
        }
    }
}

/// Per-Agent live activity telemetry, aligned with Desktop `TaskAgentDock`.
struct AgentQueueMetric: Identifiable, Hashable {
    var id: String { "\(deviceId)|\(agentId)" }
    let deviceId: String
    let agentId: String
    let name: String
    let avatar: String?
    let avatarSpec: AvatarSpec?
    var running: Int
    var attention: Int
}

/// A task as the Works board shows it, from any record kind and device.
struct BoardTask: Identifiable, Hashable {
    enum Status: String { case unconfirmed, todo, running, attention, review, done, closed }
    var id: String { "\(deviceId)|\(taskId)" }
    let deviceId: String
    let taskId: String
    let record: String // note | workItem | external | automation
    var title: String
    var status: Status
    var noteId: String? = nil
    var noteTitle: String? = nil
    var agentId: String? = nil
    var project = ""
    var priority = ""
    var sourceId: String? = nil
    var source = ""
    var intakeMode: String? = nil
    var defaultAgentId: String? = nil
    var kind = ""
    var reference = ""
    var remoteState = ""
    var createdByAgentId: String? = nil
    var body = ""
    var localNote = ""
    var url: String? = nil
    var execution: TaskExecution? = nil
    var dueAt: Int64? = nil
    var dueDate: String? = nil
    var localDueOverride = false
    var remindOffsets: [Int]? = nil
    var deadlineSnoozedUntil: Int64? = nil
    var taskSnoozedUntil: Int64? = nil
    var automationId: String? = nil
    var resolution: String? = nil
    var decisionReason: String? = nil
    var duplicateOfIssueId: String? = nil
    var resolvedAt: String? = nil
    var updatedAt: String = ""

    var isCancelled: Bool { resolution == "cancelled" }
    var isDuplicate: Bool { resolution == "duplicate" }
    var isDecisionClosed: Bool { isCancelled || isDuplicate }
    var isActiveWork: Bool { [.running, .attention, .review].contains(status) }

    var canSnooze: Bool {
        status != .done && status != .closed
    }

    func isTaskSnoozed(now: Date = .now) -> Bool {
        guard canSnooze, let until = taskSnoozedUntil, until > 0 else { return false }
        return until > Int64(now.timeIntervalSince1970 * 1000)
    }

    func isTaskSnoozeEnded(now: Date = .now) -> Bool {
        guard canSnooze, let until = taskSnoozedUntil, until > 0 else { return false }
        return until <= Int64(now.timeIntervalSince1970 * 1000)
    }

    func isHiddenFromDefaultBoard(
        now: Date = .now,
        explicitStatuses: [String]? = nil,
        hasPendingRequest: Bool = false
    ) -> Bool {
        if status == .unconfirmed && explicitStatuses?.contains("unconfirmed") != true {
            return true
        }
        if !hasPendingRequest && status != .running && isTaskSnoozed(now: now) {
            return true
        }
        return false
    }

    var canHandOff: Bool {
        guard record != "automation", status == .todo || status == .unconfirmed else { return false }
        guard let st = execution?.status else { return true }
        return !["queued", "starting", "running", "cancelling", "paused"].contains(st)
    }

    @MainActor
    func resolvedDueDate(allDayTime: String = "09:00") -> Date? {
        if let dueAt, dueAt > 0 {
            return Date(timeIntervalSince1970: Double(dueAt) / 1000)
        }
        guard let dueDate, !dueDate.isEmpty else { return nil }
        return WorksDateFormatting.parseDueDate(dueDate, allDayTime: allDayTime)
    }

    @MainActor
    func deadlineUrgency(now: Date = .now, allDayTime: String = "09:00") -> DeadlineUrgency? {
        guard status != .done && status != .closed, let d = resolvedDueDate(allDayTime: allDayTime) else {
            return nil
        }
        if let snoozed = deadlineSnoozedUntil, Double(snoozed) / 1000 > now.timeIntervalSince1970, d <= now {
            return .soon
        }
        if d < now { return .overdue }
        if Calendar.current.isDateInToday(d) { return .today }
        if d.timeIntervalSince(now) <= 48 * 3600 { return .soon }
        return .normal
    }

    @MainActor
    func deadlineLabel(now: Date = .now, allDayTime: String = "09:00") -> String? {
        guard let d = resolvedDueDate(allDayTime: allDayTime) else { return nil }
        let cal = Calendar.current
        let hasExactTime = (dueAt ?? 0) > 0 && (dueDate == nil || dueDate?.isEmpty == true)
        if status != .done && status != .closed && d < now {
            let mins = max(1, Int(now.timeIntervalSince(d) / 60))
            if mins < 60 { return L("逾期 \(mins)分", "Overdue \(mins)m") }
            let hours = mins / 60
            if hours < 24 { return L("逾期 \(hours)h", "Overdue \(hours)h") }
            return L("逾期 \(max(1, hours / 24))天", "Overdue \(max(1, hours / 24))d")
        }
        let timeSuffix = hasExactTime ? " \(WorksDateFormatting.formatTime(d))" : ""
        if cal.isDateInToday(d) { return L("今天\(timeSuffix)", "Today\(timeSuffix)") }
        if cal.isDateInTomorrow(d) { return L("明天\(timeSuffix)", "Tomorrow\(timeSuffix)") }
        let sameYear = cal.component(.year, from: d) == cal.component(.year, from: now)
        return WorksDateFormatting.formatShortDate(d, sameYear: sameYear) + (hasExactTime ? timeSuffix : "")
    }
}

enum AutomationRunControlAction: Sendable {
    case pause
    case resume
    case stop
    case cancelQueued
    case retry
}

/// Works and Automations of every paired device. Changes that can wait are
/// kept on the phone and sent directly or queued via Relay Encrypted Dropbox
/// while their device is offline; actions that start Agent turns need the device online.
@Observable
@MainActor
final class WorksStore {
    @ObservationIgnored let store: LeverStore
    @ObservationIgnored private let db = AppDatabase.shared
    private var bridge: LeverBridge { store.bridge }
    @ObservationIgnored private var flushing = false
    @ObservationIgnored private var inFlightChangeID: String?
    @ObservationIgnored private var inFlightNoteKey: String?
    @ObservationIgnored private var pendingRemoteCheckVersions: [String: String] = [:]
    @ObservationIgnored private var eventTask: Task<Void, Never>?
    @ObservationIgnored private var eventDebounceTask: Task<Void, Never>?
    @ObservationIgnored private var warmNotesTask: Task<Void, Never>?
    @ObservationIgnored private var unknownDeviceRetryTask: Task<Void, Never>?
    @ObservationIgnored private var unknownDeviceRetryCount = 0
    @ObservationIgnored private var pendingRefreshAfterInFlight = false
    @ObservationIgnored private var consecutiveRefreshFailures: [String: Int] = [:]
    @ObservationIgnored private var draftTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored private var draftDirtySince: [String: Date] = [:]
    @ObservationIgnored private var nextEditGeneration: Int = 1
    @ObservationIgnored private var saveAckSeq: Int = 0
    @ObservationIgnored private var knownLocalVersions: [String: [String]] = [:]
    @ObservationIgnored private var localSaveGenerationByKey: [String: Int] = [:]
    @ObservationIgnored private var hostOnlineSinceMs: [String: Int64] = [:]
    @ObservationIgnored private var serverWorks: [String: WorksSnapshot] = [:]
    @ObservationIgnored private var localWorksOrgFallback: [String: WorksOrganizationSettings] = [:]
    @ObservationIgnored private var serverAutomations: [String: AutomationSnapshot] = [:]
    @ObservationIgnored private var hasLiveWorks: Set<String> = []
    @ObservationIgnored private var cachedAccess: [String: CachedDeviceAccess] = [:]
    @ObservationIgnored private var recentDispatch: [String: RecentDispatchMemory] = [:]
    @ObservationIgnored private var indexedNoteMeta: [String: (version: String, plainText: String, updatedAt: Int64)] = [:]
    @ObservationIgnored private var inFlightRunRequestKeys: Set<String> = []
    @ObservationIgnored private var lastAutomationRefreshAt: [String: Date] = [:]
    @ObservationIgnored private var inFlightAutomationRefresh: Set<String> = []

    // Projection caches (invalidated automatically when underlying state mutates)
    @ObservationIgnored private var worksRevision: Int = 0
    @ObservationIgnored private var automationsRevision: Int = 0
    @ObservationIgnored private var notesRevision: Int = 0
    @ObservationIgnored private var runRequestsRevision: Int = 0
    /// Tracked version bumped whenever works/automations/requests/reachability change,
    /// used as an O(1) dependency + cache key by `MasterAttentionProjector`.
    var attentionStateVersion: Int = 0
    @ObservationIgnored private var boardTasksCache: [String: (rev: Int, tasks: [BoardTask])] = [:]
    @ObservationIgnored private var issueByIdCache: [String: (rev: Int, map: [String: Issue])] = [:]
    @ObservationIgnored private var planByIdCache: [String: (rev: Int, map: [String: Automation])] = [:]
    @ObservationIgnored private var sessionWatchesByDeviceCache: [String: (rev: Int, map: [String: [Automation]])] = [:]
    @ObservationIgnored private var sortedRunsCache: (rev: Int, hostCount: Int, runs: [(device: String, run: AutomationRun)])?
    @ObservationIgnored private var pendingRequestCache: (dataVersion: Int, attentionVersion: Int, reqRev: Int, map: [String: ArchiveRecord])?
    @ObservationIgnored private var draftCountCache: (device: String, markdown: String, count: Int)?
    @ObservationIgnored private var noteTextCache: [String: (sig: String, plainText: String, firstLine: String?, secondLine: String?)] = [:]
    @ObservationIgnored private var draftLocalPersistTasks: [String: Task<Void, Never>] = [:]
    @ObservationIgnored private var lastReminderFingerprint: String? = nil

    var works: [String: WorksSnapshot] = [:] {
        didSet {
            worksRevision &+= 1
            attentionStateVersion &+= 1
        }
    }
    var automations: [String: AutomationSnapshot] = [:] {
        didSet {
            automationsRevision &+= 1
            attentionStateVersion &+= 1
        }
    }
    var runRequestsByKey: [String: [ArchiveRecord]] = [:] {
        didSet {
            runRequestsRevision &+= 1
            attentionStateVersion &+= 1
        }
    }
    var planHistory: [String: [AutomationRun]] = [:]
    var notes: [String: TaskNote] = [:] {
        didSet { notesRevision &+= 1 }
    }
    var handovers: [String: NoteHandover] = [:]
    var drafts: [String: NoteDraft] = [:] {
        didSet { notesRevision &+= 1 }
    }
    var lastSaveAck: NoteSaveAck?
    var changes: [WorkChange] = []
    var unreachable: Set<String> = [] {
        didSet {
            if oldValue != unreachable {
                attentionStateVersion &+= 1
            }
        }
    }
    var notice: String?
    @ObservationIgnored var refreshing = false

    init(store: LeverStore) {
        self.store = store
        store.worksStore = self
    }

    nonisolated static func key(_ device: String, _ id: String) -> String { "\(device)|\(id)" }

    // MARK: Devices

    var devices: [DeviceInfo] {
        store.hostDevices.filter { dev in
            if let features = dev.node?.features {
                return features.contains("works_v1")
            }
            return works[dev.id] != nil
        }
    }

    func device(_ id: String) -> DeviceInfo? { store.hostDevices.first { $0.id == id } }

    func level(_ device: String) -> String {
        if let live = self.device(device)?.node?.accessLevel {
            return live
        }
        return cachedAccess[device]?.level ?? "none"
    }
    func canEditWorks(_ device: String) -> Bool { ["workspace", "admin"].contains(level(device)) }
    func canEditNotes(_ device: String) -> Bool {
        guard canEditWorks(device) else { return false }
        if let node = self.device(device)?.node {
            return node.readOnlyFs != true
        }
        return cachedAccess[device]?.readOnlyFs != true
    }
    func canMutateTaskCompletion(_ task: BoardTask) -> Bool {
        guard canEditWorks(task.deviceId) else { return false }
        if task.record == "note" || task.record == "automation" {
            return canEditNotes(task.deviceId)
        }
        return true
    }
    func canMutateAutomationState(_ task: BoardTask) -> Bool {
        guard canEditWorks(task.deviceId) else { return false }
        return task.record != "automation" || canEditNotes(task.deviceId)
    }
    func isAdmin(_ device: String) -> Bool { level(device) == "admin" }
    func isOnline(_ device: String) -> Bool { self.device(device)?.online == true && !unreachable.contains(device) }

    private func recordLocalSavedVersion(_ device: String, _ noteId: String, version: String) {
        guard !version.isEmpty else { return }
        let key = Self.key(device, noteId)
        var list = knownLocalVersions[key] ?? []
        list.removeAll { $0 == version }
        list.append(version)
        if list.count > 16 {
            list.removeFirst(list.count - 16)
        }
        knownLocalVersions[key] = list
    }

    func isLocalSavedVersion(_ device: String, _ noteId: String, version: String) -> Bool {
        guard !version.isEmpty else { return false }
        return knownLocalVersions[Self.key(device, noteId)]?.contains(version) == true
    }

    func hasInFlightNoteSave(_ device: String, _ noteId: String) -> Bool {
        inFlightNoteKey == Self.key(device, noteId)
    }

    private func hasQueuedChange(for device: String, noteId: String) -> Bool {
        changes.contains { $0.deviceId == device && $0.noteId == noteId }
    }

    func agents(on device: String) -> [(id: String, name: String)] {
        store.mergedIndex(for: device).filter { $0.kind == "agent" && $0.archived != true }.map { ($0.id, $0.title ?? "Agent") }
    }
    func agentRecord(_ device: String, _ id: String?) -> ArchiveRecord? {
        guard let id, !id.isEmpty else { return nil }
        return store.agentRecord(deviceId: device, agentId: id)
    }
    func agentName(_ device: String, _ id: String?) -> String? {
        guard let id, !id.isEmpty else { return nil }
        guard let rec = store.agentRecord(deviceId: device, agentId: id), rec.archived != true else { return nil }
        return rec.title ?? "Agent"
    }

    func recentDispatchAgentIds(on device: String) -> [String] {
        let active = Set(agents(on: device).map(\.id))
        return (recentDispatch[device]?.recentIds ?? []).filter { active.contains($0) }
    }

    func sourceDefaultAgentId(on device: String, sourceId: String?, fallback: String? = nil) -> String? {
        if let sourceId, !sourceId.isEmpty,
           let source = works[device]?.sources.first(where: { $0.id == sourceId }) {
            let trimmed = source.defaultAgentId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if !trimmed.isEmpty { return trimmed }
            if let inherited = uniqueProjectAgent(on: device, projectId: source.projectId) {
                return inherited.id
            }
            return nil
        }
        let trimmed = fallback?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? nil : trimmed
    }

    func resolveDispatchAgent(for task: BoardTask) -> (agentId: String, reason: DispatchAgentReason)? {
        let available = agents(on: task.deviceId)
        let active = Set(available.map(\.id))

        // Preserve explicit task owner warning instead of silently picking someone else.
        if let explicit = task.agentId, !explicit.isEmpty {
            return active.contains(explicit) ? (explicit, .assigned) : nil
        }

        if let sourceId = task.sourceId, !sourceId.isEmpty,
           let source = works[task.deviceId]?.sources.first(where: { $0.id == sourceId }) {
            let explicitDef = source.defaultAgentId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            if !explicitDef.isEmpty, active.contains(explicitDef) {
                return (explicitDef, .sourceDefault)
            }
            if let inherited = uniqueProjectAgent(on: task.deviceId, projectId: source.projectId),
               active.contains(inherited.id) {
                return (inherited.id, .projectLinked)
            }
        }

        if !task.project.isEmpty,
           let proj = project(on: task.deviceId, named: task.project),
           let inherited = uniqueProjectAgent(on: task.deviceId, projectId: proj.id),
           active.contains(inherited.id) {
            return (inherited.id, .projectLinked)
        }

        if let fallbackDef = task.defaultAgentId, !fallbackDef.isEmpty, active.contains(fallbackDef) {
            return (fallbackDef, .sourceDefault)
        }

        if let noteId = task.noteId,
           let noteDef = handovers[Self.key(task.deviceId, noteId)]?.agentId,
           !noteDef.isEmpty,
           active.contains(noteDef) {
            return (noteDef, .noteDefault)
        }

        if let mem = recentDispatch[task.deviceId] {
            if let sourceId = task.sourceId, !sourceId.isEmpty,
               let recentSource = mem.bySource[sourceId],
               active.contains(recentSource) {
                return (recentSource, .recent)
            }
            if let recentGlobal = mem.recentIds.first(where: { active.contains($0) }) {
                return (recentGlobal, .recent)
            }
        }

        if available.count == 1 {
            return (available[0].id, .only)
        }
        return nil
    }

    private func recordRecentDispatch(device: String, agentId: String, sourceId: String?) {
        guard !device.isEmpty, !agentId.isEmpty else { return }
        var mem = recentDispatch[device] ?? RecentDispatchMemory()
        mem.recentIds.removeAll { $0 == agentId }
        mem.recentIds.insert(agentId, at: 0)
        if mem.recentIds.count > 6 {
            mem.recentIds = Array(mem.recentIds.prefix(6))
        }
        if let sourceId, !sourceId.isEmpty {
            mem.bySource[sourceId] = agentId
        }
        recentDispatch[device] = mem
        db.saveKV(recentDispatch, forKey: "works-recent-dispatch")
    }
    func workingCopies(_ device: String, _ agentId: String) -> [DirectoryGroup] {
        agentRecord(device, agentId)?.groups ?? []
    }
    func models(_ device: String, _ agentId: String) -> [ModelOption] {
        agentRecord(device, agentId)?.models ?? []
    }

    // MARK: Lifecycle

    func stop() {
        eventTask?.cancel()
        eventTask = nil
        eventDebounceTask?.cancel()
        eventDebounceTask = nil
        warmNotesTask?.cancel()
        warmNotesTask = nil
        unknownDeviceRetryTask?.cancel()
        unknownDeviceRetryTask = nil
        for task in draftTasks.values {
            task.cancel()
        }
        draftTasks.removeAll()
        store.onWorksRefreshRequested = nil
        if store.worksStore === self {
            store.worksStore = nil
        }
        store.clearAllActiveWatchedSessions()
    }

    func pruneRemovedDevices(keeping validIds: Set<String>) {
        func keepComposite(_ key: String) -> Bool {
            guard let pipe = key.firstIndex(of: "|") else { return false }
            return validIds.contains(String(key[..<pipe]))
        }

        let removedIds = Set(works.keys)
            .union(serverWorks.keys)
            .union(automations.keys)
            .union(serverAutomations.keys)
            .union(cachedAccess.keys)
            .union(recentDispatch.keys)
            .union(localWorksOrgFallback.keys)
            .union(unreachable)
            .union(hasLiveWorks)
            .union(hostOnlineSinceMs.keys)
            .subtracting(validIds)

        for removedId in removedIds {
            works.removeValue(forKey: removedId)
            serverWorks.removeValue(forKey: removedId)
            automations.removeValue(forKey: removedId)
            serverAutomations.removeValue(forKey: removedId)
            hasLiveWorks.remove(removedId)
            hostOnlineSinceMs.removeValue(forKey: removedId)
            consecutiveRefreshFailures.removeValue(forKey: removedId)
            unreachable.remove(removedId)
            lastAutomationRefreshAt.removeValue(forKey: removedId)
            inFlightAutomationRefresh.remove(removedId)
            boardTasksCache.removeValue(forKey: removedId)
            issueByIdCache.removeValue(forKey: removedId)
            planByIdCache.removeValue(forKey: removedId)
            sessionWatchesByDeviceCache.removeValue(forKey: removedId)
            db.deleteKV("works:\(removedId)")
            db.deleteKV("automations:\(removedId)")
        }

        let filteredAccess = cachedAccess.filter { validIds.contains($0.key) }
        if filteredAccess.count != cachedAccess.count {
            cachedAccess = filteredAccess
            db.saveKV(cachedAccess, forKey: "works-access")
        }
        let filteredRecent = recentDispatch.filter { validIds.contains($0.key) }
        if filteredRecent.count != recentDispatch.count {
            recentDispatch = filteredRecent
            db.saveKV(recentDispatch, forKey: "works-recent-dispatch")
        }
        let filteredOrg = localWorksOrgFallback.filter { validIds.contains($0.key) }
        if filteredOrg.count != localWorksOrgFallback.count {
            localWorksOrgFallback = filteredOrg
            db.saveKV(localWorksOrgFallback, forKey: "works-org-fallback")
        }

        for (k, task) in draftTasks where !keepComposite(k) {
            task.cancel()
            draftTasks.removeValue(forKey: k)
        }
        draftDirtySince = draftDirtySince.filter { keepComposite($0.key) }
        knownLocalVersions = knownLocalVersions.filter { keepComposite($0.key) }
        localSaveGenerationByKey = localSaveGenerationByKey.filter { keepComposite($0.key) }
        pendingRemoteCheckVersions = pendingRemoteCheckVersions.filter { keepComposite($0.key) }
        indexedNoteMeta = indexedNoteMeta.filter { keepComposite($0.key) }
        draftCountCache = nil
        noteTextCache = noteTextCache.filter { keepComposite($0.key) }
        inFlightRunRequestKeys = inFlightRunRequestKeys.filter { keepComposite($0) }

        let filteredNotes = notes.filter { keepComposite($0.key) }
        if filteredNotes.count != notes.count {
            notes = filteredNotes
        }
        let filteredHandovers = handovers.filter { keepComposite($0.key) }
        if filteredHandovers.count != handovers.count {
            handovers = filteredHandovers
        }
        let filteredDrafts = drafts.filter { keepComposite($0.key) }
        if filteredDrafts.count != drafts.count {
            drafts = filteredDrafts
            db.saveKV(drafts, forKey: "note-drafts")
        }
        let filteredRunReqs = runRequestsByKey.filter { keepComposite($0.key) }
        if filteredRunReqs.count != runRequestsByKey.count {
            runRequestsByKey = filteredRunReqs
        }
        let filteredPlanHistory = planHistory.filter { keepComposite($0.key) }
        if filteredPlanHistory.count != planHistory.count {
            planHistory = filteredPlanHistory
        }
        let filteredChanges = changes.filter { validIds.contains($0.deviceId) }
        if filteredChanges.count != changes.count {
            changes = filteredChanges
            db.saveKV(changes, forKey: "works-outbox")
        }
        sortedRunsCache = nil
        pendingRequestCache = nil
    }

    func handleLocaleDidChange() async {
        if store.isDemoMode {
            notes = [:]
            indexedNoteMeta = [:]
            planHistory = [:]
            serverWorks = [:]
            serverAutomations = [:]
            works = [:]
            automations = [:]
            store.clearAllActiveWatchedSessions()
            await refresh()
        }
        await scheduleReminders()
    }

    func start() async {
        changes = await db.loadKVAsync("works-outbox", as: [WorkChange].self) ?? []
        drafts = await db.loadKVAsync("note-drafts", as: [String: NoteDraft].self) ?? [:]
        cachedAccess = await db.loadKVAsync("works-access", as: [String: CachedDeviceAccess].self) ?? [:]
        recentDispatch = await db.loadKVAsync("works-recent-dispatch", as: [String: RecentDispatchMemory].self) ?? [:]
        localWorksOrgFallback = await db.loadKVAsync("works-org-fallback", as: [String: WorksOrganizationSettings].self) ?? [:]
        let maxDraftGen = drafts.values.map(\.editGeneration).max() ?? 0
        nextEditGeneration = max(nextEditGeneration, maxDraftGen + 1)

        let hostIds = store.hostDevices.map(\.id)
        syncCachedDeviceAccess()
        let indexRows = await db.loadNoteIndexRows(devices: hostIds)
        for row in indexRows {
            let key = Self.key(row.deviceId, row.noteId)
            indexedNoteMeta[key] = (row.version, row.plainText, row.updatedAt)
        }
        if !indexRows.isEmpty {
            notesRevision &+= 1
        }
        for device in store.hostDevices {
            if let cached = await db.loadKVAsync("works:\(device.id)", as: WorksSnapshot.self) {
                commitWorks(cached, for: device.id, persist: false)
            }
            if let cached = await db.loadKVAsync("automations:\(device.id)", as: AutomationSnapshot.self) {
                commitAutomations(cached, for: device.id, persist: false)
            }
        }
        store.worksStore = self
        guard eventTask == nil else { return }
        store.onWorksRefreshRequested = { [weak self] force in
            guard let self else { return }
            if force {
                Task { [weak self] in
                    await self?.refresh(forceReconnect: true)
                }
            } else {
                self.scheduleCoalescedRefresh(delayMs: 120)
            }
        }
        let bridge = self.bridge
        eventTask = Task.detached(priority: .utility) { [weak self] in
            let decoder = JSONDecoder()
            for await event in bridge.events(kinds: ["refresh", "node_event"]) {
                if Task.isCancelled { break }
                if event.kind == "refresh" {
                    await MainActor.run { [weak self] in
                        self?.scheduleCoalescedRefresh()
                    }
                } else if event.kind == "node_event",
                          !event.payloadData.isEmpty,
                          let signal = try? decoder.decode(PeerSignalEvent.self, from: event.payloadData),
                          Self.isWorksRelevantEventType(signal.type) {
                    await MainActor.run { [weak self] in
                        guard let self else { return }
                        if signal.type == "task-note", let noteId = signal.taskNoteId, !noteId.isEmpty {
                            Task { [weak self] in
                                await self?.handleTaskNoteSignal(nodeId: signal.nodeId, noteId: noteId, version: signal.taskNoteVersion)
                            }
                        } else if signal.type == "note-handover", let noteId = signal.taskNoteId, !noteId.isEmpty {
                            if let devId = self.resolveSignalDevice(signal.nodeId) {
                                Task { [weak self] in
                                    _ = await self?.loadNoteHandover(devId, noteId)
                                }
                            }
                        } else {
                            self.scheduleCoalescedRefresh()
                        }
                    }
                }
            }
        }
        await refresh()
    }

    private func syncCachedDeviceAccess() {
        var changed = false
        for dev in store.hostDevices {
            guard let node = dev.node else { continue }
            let next = CachedDeviceAccess(level: node.accessLevel, readOnlyFs: node.readOnlyFs == true)
            if cachedAccess[dev.id]?.level != next.level || cachedAccess[dev.id]?.readOnlyFs != next.readOnlyFs {
                cachedAccess[dev.id] = next
                changed = true
            }
        }
        if changed {
            db.saveKV(cachedAccess, forKey: "works-access")
        }
    }

    private func resolveSignalDevice(_ nodeId: String?) -> String? {
        if let nodeId, !nodeId.isEmpty {
            return nodeId
        }
        let eligible = devices
        return eligible.count == 1 ? eligible[0].id : nil
    }

    private func handleTaskNoteSignal(nodeId: String?, noteId: String, version: String?) async {
        guard let deviceId = resolveSignalDevice(nodeId) else {
            scheduleCoalescedRefresh(delayMs: 500)
            return
        }
        let key = Self.key(deviceId, noteId)
        // Zero-request fast path: if the signal already carries a version we saved ourselves, ignore the echo.
        if let version, !version.isEmpty, isLocalSavedVersion(deviceId, noteId, version: version) {
            return
        }
        // While our own save is on the wire, defer remote fetches so an echo arriving
        // ahead of the HTTP response can never be misclassified as a concurrent Host edit.
        if inFlightNoteKey == key {
            pendingRemoteCheckVersions[key] = version ?? ""
            return
        }
        let beforeVersion = notes[key]?.version
        let beforeSaveGen = localSaveGenerationByKey[key] ?? 0
        guard let fresh: TaskNote = try? await bridge.request("GET", path: "/api/nodes/\(deviceId)/tasks/notes/\(noteId)") else {
            // Note might have been deleted, archived, or conflicted; fall back to coalesced snapshot refresh.
            scheduleCoalescedRefresh(delayMs: 500)
            return
        }
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        if inFlightNoteKey == key {
            pendingRemoteCheckVersions[key] = fresh.version
            return
        }
        // Never regress memory or SQLite with a stale GET if a local save completed while GET was in flight.
        let afterSaveGen = localSaveGenerationByKey[key] ?? 0
        if let current = notes[key], fresh.version != current.version {
            if afterSaveGen != beforeSaveGen {
                return
            }
            if current.version != beforeVersion && isLocalSavedVersion(deviceId, noteId, version: current.version) {
                return
            }
            if isLocalSavedVersion(deviceId, noteId, version: fresh.version) {
                return
            }
        }
        // Skip full snapshot storm when this SSE event is our own save echo.
        if isLocalSavedVersion(deviceId, noteId, version: fresh.version) {
            updateSummaryFromNote(deviceId, fresh, updatedAt: nowMs)
            return
        }
        cacheNote(deviceId, fresh, updatedAt: nowMs)
        updateSummaryFromNote(deviceId, fresh, updatedAt: nowMs)
        // Refresh noteTasks/executions lazily without interrupting active editing.
        scheduleCoalescedRefresh(delayMs: 900)
    }

    private func updateSummaryFromNote(_ device: String, _ note: TaskNote, updatedAt: Int64) {
        guard var raw = serverWorks[device] ?? works[device] else { return }
        if let idx = raw.notes.firstIndex(where: { $0.id == note.id }) {
            raw.notes[idx].title = note.title
            raw.notes[idx].project = note.project
            raw.notes[idx].version = note.version
            raw.notes[idx].state = note.state ?? raw.notes[idx].state
            if updatedAt > (raw.notes[idx].updatedAt ?? 0) {
                raw.notes[idx].updatedAt = updatedAt
            }
        } else {
            raw.notes.insert(
                TaskNoteSummary(
                    id: note.id,
                    title: note.title,
                    project: note.project,
                    version: note.version,
                    updatedAt: updatedAt,
                    state: note.state ?? "active",
                    directory: note.directory
                ),
                at: 0
            )
        }
        commitWorks(raw, for: device, persist: true)
    }

    private func applyOptimisticOverlay(_ raw: WorksSnapshot, for device: String) -> WorksSnapshot {
        var out = raw
        // 1. Keep pending offline note creations visible even before Owner acknowledges them.
        for change in changes where change.deviceId == device && change.method == "POST" && change.path == "/tasks/notes" {
            guard let noteId = change.noteId ?? change.body?["id"]?.string else { continue }
            if !out.notes.contains(where: { $0.id == noteId }) {
                let key = Self.key(device, noteId)
                let title = drafts[key]?.title ?? notes[key]?.title ?? change.body?["title"]?.string ?? L("未命名笔记", "Untitled Note")
                let project = drafts[key]?.project ?? notes[key]?.project ?? change.body?["project"]?.string
                let updatedAt = drafts[key]?.updatedAt ?? indexedNoteMeta[key]?.updatedAt ?? Int64(Date().timeIntervalSince1970 * 1000)
                out.notes.insert(
                    TaskNoteSummary(
                        id: noteId,
                        title: title,
                        project: project?.isEmpty == true ? nil : project,
                        updatedAt: updatedAt,
                        state: "active"
                    ),
                    at: 0
                )
            }
        }
        // 2. Preserve pending offline archive/delete/restore state transitions.
        for change in changes where change.deviceId == device && change.method == "PATCH" && change.path.hasPrefix("/tasks/notes/") {
            let noteId = String(change.path.dropFirst("/tasks/notes/".count))
            guard !noteId.contains("/"), let pendingState = change.body?["state"]?.string else { continue }
            if let idx = out.notes.firstIndex(where: { $0.id == noteId }) {
                out.notes[idx].state = pendingState
            }
        }
        // 3. Preserve pending offline automation-run done transitions on issues.
        let pendingRunDone = pendingAutomationRunDoneOverrides(for: device)
        if !pendingRunDone.isEmpty {
            for idx in out.issues.indices {
                if let done = pendingRunDone[out.issues[idx].id] {
                    out.issues[idx].done = done
                    out.issues[idx].execution?.done = done
                    out.issues[idx].boardStatus = done ? "done" : nil
                }
            }
        }
        // 3b. Preserve pending offline unified Issue mutations (create/patch/delete/batch).
        for change in changes where change.deviceId == device {
            if change.method == "POST", change.path == "/tasks/issues", let body = change.body {
                if let id = body["id"]?.string, !id.isEmpty,
                   !out.issues.contains(where: { $0.id == id }) {
                    let nowISO = LeverDate.isoString()
                    out.issues.insert(
                        Issue(
                            id: id,
                            sourceKind: body["sourceKind"]?.string ?? "manual",
                            source: body["sourceKind"]?.string == "note" ? "written" : "workItem",
                            noteId: body["noteId"]?.string,
                            noteTaskId: body["noteTaskId"]?.string,
                            title: body["title"]?.string ?? "",
                            body: body["body"]?.string,
                            localNote: body["localNote"]?.string,
                            project: body["project"]?.string,
                            status: "todo",
                            boardStatus: "todo",
                            priority: body["priority"]?.string,
                            assigneeAgentId: body["assigneeAgentId"]?.string,
                            done: false,
                            createdAt: nowISO,
                            updatedAt: nowISO
                        ),
                        at: 0
                    )
                }
            } else if change.method == "DELETE", change.path.hasPrefix("/tasks/issues/") {
                let issueId = String(change.path.dropFirst("/tasks/issues/".count))
                if !issueId.isEmpty, !issueId.contains("/") {
                    out.issues.removeAll { $0.id == issueId }
                }
            } else if change.method == "PATCH", change.path.hasPrefix("/tasks/issues/") {
                let issueId = String(change.path.dropFirst("/tasks/issues/".count))
                guard !issueId.isEmpty, !issueId.contains("/"), let body = change.body else { continue }
                Self.applyIssuePatch(to: &out, issueId: issueId, patch: body)
            } else if change.method == "POST", change.path == "/tasks/issues/batch", let body = change.body {
                guard let action = body["action"]?.string,
                      let ids = body["ids"]?.array else { continue }
                let snoozedUntil = body["snoozedUntil"]?.int64
                for entry in ids {
                    guard let issueId = entry.string, !issueId.isEmpty else { continue }
                    Self.applyIssueBatchAction(to: &out, issueId: issueId, action: action, snoozedUntil: snoozedUntil)
                }
            } else if change.method == "PUT", change.path == "/tasks/notes/bookmark", let body = change.body {
                let noteId = body["noteId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                out.bookmarkNoteId = noteId.isEmpty ? nil : noteId
            } else if change.method == "PUT", change.path == "/tasks/notes/draft", let body = change.body {
                let noteId = body["noteId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                out.draftNoteId = noteId.isEmpty ? nil : noteId
            } else if change.method == "PUT", change.path == "/tasks/organization", let body = change.body {
                out.organization = Self.decodeOrganization(from: body)
            }
        }
        if out.organization == nil, let fallback = loadLocalOrganizationFallback(for: device) {
            out.organization = fallback
        }
        // 4. Overlay active local drafts (title, project, recency).
        for idx in out.notes.indices {
            let key = Self.key(device, out.notes[idx].id)
            if let draft = drafts[key] {
                let trimmed = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
                out.notes[idx].title = trimmed.isEmpty ? L("未命名笔记", "Untitled Note") : draft.title
                let proj = draft.project?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                out.notes[idx].project = proj.isEmpty ? nil : proj
                if draft.updatedAt > (out.notes[idx].updatedAt ?? 0) {
                    out.notes[idx].updatedAt = draft.updatedAt
                }
            } else if out.notes[idx].updatedAt == nil, let cachedTs = indexedNoteMeta[key]?.updatedAt, cachedTs > 0 {
                out.notes[idx].updatedAt = cachedTs
            }
        }
        return out
    }

    private func commitWorks(_ raw: WorksSnapshot, for device: String, persist: Bool = true) {
        serverWorks[device] = raw
        let projected = applyOptimisticOverlay(raw, for: device)
        if works[device] != projected {
            works[device] = projected
        }
        if persist {
            db.saveKV(raw, forKey: "works:\(device)")
        }
    }

    private func reprojectWorks(for device: String) {
        guard let raw = serverWorks[device] ?? works[device] else { return }
        let projected = applyOptimisticOverlay(raw, for: device)
        if works[device] != projected {
            works[device] = projected
        }
    }

    private struct PendingAutomationRunOverride {
        var done: Bool?
        var snoozedUntil: Int64?
    }

    private func pendingAutomationRunOverrides(for device: String) -> [String: PendingAutomationRunOverride] {
        var overrides: [String: PendingAutomationRunOverride] = [:]
        for change in changes where change.deviceId == device {
            if change.method == "PATCH", change.path.hasPrefix("/tasks/automation-runs/") {
                let runId = String(change.path.dropFirst("/tasks/automation-runs/".count))
                guard !runId.isEmpty, !runId.contains("/") else { continue }
                var entry = overrides[runId] ?? PendingAutomationRunOverride()
                if let done = change.body?["done"]?.bool {
                    entry.done = done
                    if done { entry.snoozedUntil = 0 }
                }
                if let snoozed = change.body?["snoozedUntil"]?.int64 {
                    entry.snoozedUntil = max(0, snoozed)
                }
                if entry.done != nil || entry.snoozedUntil != nil {
                    overrides[runId] = entry
                }
            } else if change.method == "POST", change.path == "/tasks/automation-runs/batch",
                      let ids = change.body?["ids"]?.array?.compactMap(\.string) {
                let done = change.body?["done"]?.bool
                let snoozed = change.body?["snoozedUntil"]?.int64
                for runId in ids where !runId.isEmpty {
                    var entry = overrides[runId] ?? PendingAutomationRunOverride()
                    if let snoozed {
                        entry.snoozedUntil = max(0, snoozed)
                    } else if let done {
                        entry.done = done
                        if done { entry.snoozedUntil = 0 }
                    }
                    overrides[runId] = entry
                }
            }
        }
        return overrides
    }

    private func pendingAutomationRunDoneOverrides(for device: String) -> [String: Bool] {
        var overrides: [String: Bool] = [:]
        for (runId, entry) in pendingAutomationRunOverrides(for: device) {
            if let done = entry.done {
                overrides[runId] = done
            }
        }
        return overrides
    }

    private func applyAutomationsOptimisticOverlay(_ raw: AutomationSnapshot, for device: String) -> AutomationSnapshot {
        let overrides = pendingAutomationRunOverrides(for: device)
        guard !overrides.isEmpty else { return raw }
        var out = raw
        var execRunDoneByRunID: [String: Bool] = [:]
        for idx in out.runs.indices {
            guard let override = overrides[out.runs[idx].id] else { continue }
            if let done = override.done {
                out.runs[idx].done = done
                if out.runs[idx].execution != nil {
                    out.runs[idx].execution?.done = done
                    if let execRunId = out.runs[idx].execution?.runId, !execRunId.isEmpty {
                        execRunDoneByRunID[execRunId] = done
                    }
                }
            }
            if let snoozed = override.snoozedUntil {
                out.runs[idx].snoozedUntil = snoozed > 0 ? snoozed : nil
            }
        }
        if !execRunDoneByRunID.isEmpty {
            for pIdx in out.automations.indices {
                guard var recent = out.automations[pIdx].recentRuns else { continue }
                var changed = false
                for rIdx in recent.indices {
                    if let rid = recent[rIdx].runId, let done = execRunDoneByRunID[rid], recent[rIdx].done != done {
                        recent[rIdx].done = done
                        changed = true
                    }
                }
                if changed {
                    out.automations[pIdx].recentRuns = recent
                }
            }
        }
        return out
    }

    private func commitAutomations(_ raw: AutomationSnapshot, for device: String, persist: Bool = true) {
        serverAutomations[device] = raw
        // Prune local fallback snoozes for runs the host has already marked done.
        let doneIds = raw.runs.filter { $0.done == true || $0.execution?.done == true }.map(\.id)
        if !doneIds.isEmpty {
            store.unsnoozeMasterAutomations(deviceId: device, runIds: doneIds)
        }
        let projected = applyAutomationsOptimisticOverlay(raw, for: device)
        if automations[device] != projected {
            automations[device] = projected
        }
        syncActiveWatchedSessionsToStore(for: device)
        if persist {
            db.saveKV(raw, forKey: "automations:\(device)")
        }
    }

    private func reprojectAutomations(for device: String) {
        guard let raw = serverAutomations[device] ?? automations[device] else { return }
        let projected = applyAutomationsOptimisticOverlay(raw, for: device)
        if automations[device] != projected {
            automations[device] = projected
        }
        syncActiveWatchedSessionsToStore(for: device)
    }

    private func mutateAutomations(_ device: String, _ body: (inout AutomationSnapshot) -> Void) {
        if var raw = serverAutomations[device] {
            body(&raw)
            commitAutomations(raw, for: device, persist: true)
        } else if var current = automations[device] {
            body(&current)
            automations[device] = current
            syncActiveWatchedSessionsToStore(for: device)
            db.saveKV(current, forKey: "automations:\(device)")
        }
    }

    private func syncActiveWatchedSessionsToStore(for device: String) {
        let activeIds = activeWatchedSessionIds(device: device)
        store.updateActiveWatchedSessions(deviceId: device, sessionIds: activeIds)
    }

    private nonisolated static let worksEventTypes: Set<String> = [
        "reset",
        "sync",
        "projects",
        "worktrees",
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
        "works-organization",
        "task-views",
        "task-reminder-settings",
        "task-dispatch-settings",
        "task-sources",
        "task-notes-directory",
        "automations",
        "automation-runs",
        "automation-memory",
        "pr-alert",
        "session-pr",
        "script-notification",
        "request",
    ]

    private nonisolated static func isWorksRelevantEventType(_ type: String?) -> Bool {
        guard let type, !type.isEmpty else { return true }
        return worksEventTypes.contains(type)
    }

    private func scheduleCoalescedRefresh(delayMs: Int = 280) {
        eventDebounceTask?.cancel()
        eventDebounceTask = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(delayMs))
            guard !Task.isCancelled, let self else { return }
            await self.refresh()
        }
    }

    private func updateHostOnlineTracking(nowMs: Int64) {
        let currentIds = Set(store.hostDevices.map(\.id))
        for dev in store.hostDevices {
            if dev.online && !unreachable.contains(dev.id) {
                if hostOnlineSinceMs[dev.id] == nil {
                    hostOnlineSinceMs[dev.id] = nowMs
                }
            } else {
                hostOnlineSinceMs.removeValue(forKey: dev.id)
            }
        }
        for key in Array(hostOnlineSinceMs.keys) where !currentIds.contains(key) {
            hostOnlineSinceMs.removeValue(forKey: key)
        }
    }

    private struct DeviceWorksFetchResult: Sendable {
        let deviceId: String
        let refreshStartedMs: Int64
        let works: Result<(WorksSnapshot, Bool), Error>
        let automations: Result<(AutomationSnapshot, Bool), Error>
    }

    func refresh(forceReconnect: Bool = false) async {
        if refreshing {
            pendingRefreshAfterInFlight = true
            return
        }
        refreshing = true
        defer {
            refreshing = false
            if pendingRefreshAfterInFlight {
                pendingRefreshAfterInFlight = false
                scheduleCoalescedRefresh()
            }
        }
        syncCachedDeviceAccess()
        updateHostOnlineTracking(nowMs: Int64(Date().timeIntervalSince1970 * 1000))
        if forceReconnect && (store.hostDevices.contains(where: { !$0.online }) || !unreachable.isEmpty) {
            await store.refreshAll(silent: true, forceReconnect: true)
            syncCachedDeviceAccess()
            updateHostOnlineTracking(nowMs: Int64(Date().timeIntervalSince1970 * 1000))
        }
        await flush()
        let eligibleDevices = devices.filter { canEditWorks($0.id) || level($0.id) == "chat" }
        var sawUnknownDevice = false
        var wasCancelled = false
        let bridgeRef = self.bridge
        await withTaskGroup(of: DeviceWorksFetchResult.self) { group in
            for device in eligibleDevices {
                let devId = device.id
                group.addTask {
                    let refreshStartedMs = Int64(Date().timeIntervalSince1970 * 1000)
                    async let worksRes: Result<(WorksSnapshot, Bool), Error> = {
                        do {
                            let res = try await bridgeRef.requestWithSource(
                                "GET",
                                path: "/api/nodes/\(devId)/tasks/snapshot",
                                as: WorksSnapshot.self
                            )
                            return .success(res)
                        } catch {
                            return .failure(error)
                        }
                    }()
                    async let plansRes: Result<(AutomationSnapshot, Bool), Error> = {
                        do {
                            let res = try await bridgeRef.requestWithSource(
                                "GET",
                                path: "/api/nodes/\(devId)/tasks/automation-snapshot",
                                as: AutomationSnapshot.self
                            )
                            return .success(res)
                        } catch {
                            return .failure(error)
                        }
                    }()
                    let (w, p) = await (worksRes, plansRes)
                    return DeviceWorksFetchResult(
                        deviceId: devId,
                        refreshStartedMs: refreshStartedMs,
                        works: w,
                        automations: p
                    )
                }
            }
            for await outcome in group {
                let devId = outcome.deviceId
                let refreshStartedMs = outcome.refreshStartedMs
                var deviceFailure: Error? = nil

                switch outcome.works {
                case .success(let (snapshot, fromCache)):
                    if !fromCache || !hasLiveWorks.contains(devId) {
                        if !fromCache {
                            hasLiveWorks.insert(devId)
                            if hostOnlineSinceMs[devId] == nil {
                                hostOnlineSinceMs[devId] = refreshStartedMs
                            }
                            reconcileDropboxQueuedChanges(for: devId, snapshot: snapshot, refreshStartedMs: refreshStartedMs)
                        }
                        commitWorks(snapshot, for: devId, persist: true)
                    }
                case .failure(let err):
                    deviceFailure = err
                }

                switch outcome.automations {
                case .success(let (plans, plansFromCache)):
                    if !plansFromCache || automations[devId] == nil {
                        if !plansFromCache {
                            lastAutomationRefreshAt[devId] = Date()
                            if hostOnlineSinceMs[devId] == nil {
                                hostOnlineSinceMs[devId] = refreshStartedMs
                            }
                        }
                        commitAutomations(plans, for: devId, persist: true)
                    }
                case .failure(let err):
                    if deviceFailure == nil {
                        deviceFailure = err
                    }
                }

                if let err = deviceFailure {
                    if err is CancellationError {
                        wasCancelled = true
                        continue
                    }
                    if case LeverCoreError.http(404, let msg) = err,
                       msg.localizedCaseInsensitiveContains("unknown device") {
                        sawUnknownDevice = true
                        continue
                    }
                    if isOffline(err) {
                        let count = (consecutiveRefreshFailures[devId] ?? 0) + 1
                        consecutiveRefreshFailures[devId] = count
                        if self.device(devId)?.online != true || count >= 2 || forceReconnect {
                            if !unreachable.contains(devId) {
                                unreachable.insert(devId)
                            }
                            hostOnlineSinceMs.removeValue(forKey: devId)
                        }
                    }
                } else {
                    Task { [weak self] in
                        await self?.syncWaitingAutomationRequests(for: devId)
                    }
                    consecutiveRefreshFailures[devId] = 0
                    if unreachable.contains(devId) {
                        unreachable.remove(devId)
                        hostOnlineSinceMs[devId] = refreshStartedMs
                    }
                }
            }
        }
        if wasCancelled {
            return
        }
        if sawUnknownDevice && unknownDeviceRetryCount < 3 {
            unknownDeviceRetryCount += 1
            unknownDeviceRetryTask?.cancel()
            unknownDeviceRetryTask = Task { [weak self] in
                try? await Task.sleep(for: .milliseconds(1500))
                guard !Task.isCancelled, let self else { return }
                await self.refresh()
            }
        } else if !sawUnknownDevice {
            unknownDeviceRetryCount = 0
        }
        await scheduleReminders()
        warmNotesTask?.cancel()
        warmNotesTask = Task(priority: .utility) { [weak self] in
            await self?.warmNotes()
        }
    }

    private func warmNotes() async {
        for device in devices where (canEditWorks(device.id) || level(device.id) == "chat") && isOnline(device.id) {
            let candidates = (works[device.id]?.notes ?? [])
                .filter { $0.state == "active" && $0.conflict == nil }
                .sorted { ($0.updatedAt ?? 0) > ($1.updatedAt ?? 0) }
            var batchUpdated = 0
            for summary in candidates {
                guard !Task.isCancelled, isOnline(device.id) else { break }
                let key = Self.key(device.id, summary.id)
                if drafts[key] != nil || inFlightNoteKey == key || hasQueuedChange(for: device.id, noteId: summary.id) { continue }
                let knownVersion = notes[key]?.version ?? indexedNoteMeta[key]?.version
                if let knownVersion, !knownVersion.isEmpty, knownVersion == summary.version { continue }
                let beforeVersion = notes[key]?.version
                let beforeSaveGen = localSaveGenerationByKey[key] ?? 0
                guard let fresh: TaskNote = try? await bridge.request("GET", path: "/api/nodes/\(device.id)/tasks/notes/\(summary.id)") else {
                    if !isOnline(device.id) { break }
                    continue
                }
                guard !Task.isCancelled else { break }
                // Re-verify after network await so a slow warm-fetch never regresses an active edit or newer local save.
                if drafts[key] != nil || inFlightNoteKey == key || hasQueuedChange(for: device.id, noteId: summary.id) { continue }
                if (localSaveGenerationByKey[key] ?? 0) != beforeSaveGen { continue }
                if notes[key]?.version != beforeVersion { continue }
                if isLocalSavedVersion(device.id, summary.id, version: fresh.version),
                   let beforeVersion, !beforeVersion.isEmpty, beforeVersion != fresh.version { continue }
                let rawMarkdown = fresh.markdown
                let plain = await Task.detached(priority: .utility) {
                    markdownPlainText(rawMarkdown)
                }.value
                guard !Task.isCancelled, isOnline(device.id) else { break }
                if drafts[key] != nil || inFlightNoteKey == key || hasQueuedChange(for: device.id, noteId: summary.id) { continue }
                if notes[key]?.version != beforeVersion { continue }
                let ts = summary.updatedAt ?? indexedNoteMeta[key]?.updatedAt ?? Int64(Date().timeIntervalSince1970 * 1000)
                indexedNoteMeta[key] = (fresh.version, plain, ts)
                db.saveNoteDoc(device: device.id, note: fresh, plainText: plain, updatedAt: ts)
                // Only update in-memory full TaskNote if already loaded (e.g. open in editor);
                // otherwise keep memory light and expose previews via indexedNoteMeta + GRDB FTS5.
                if notes[key] != nil {
                    notes[key] = fresh
                }
                batchUpdated += 1
                if batchUpdated >= 8 {
                    batchUpdated = 0
                    notesRevision &+= 1
                    try? await Task.sleep(for: .milliseconds(40))
                }
            }
            if batchUpdated > 0 {
                notesRevision &+= 1
            }
        }
    }

    private static func dueTimestamp(_ dueAt: Int64?, dueDate: String?, allDayTime: String) -> Date? {
        if let dueAt, dueAt > 0 {
            return Date(timeIntervalSince1970: Double(dueAt) / 1000)
        }
        guard let dueDate, !dueDate.isEmpty else { return nil }
        return WorksDateFormatting.parseDueDate(dueDate, allDayTime: allDayTime)
    }

    /// Schedules deadline reminders on the phone so they also fire offline.
    func scheduleReminders() async {
        let center = UNUserNotificationCenter.current()
        guard store.deadlineRemindersEnabled else {
            if lastReminderFingerprint != "disabled" {
                let pending = await center.pendingNotificationRequests().map(\.identifier).filter { $0.hasPrefix("lever.deadline.") }
                if !pending.isEmpty {
                    center.removePendingNotificationRequests(withIdentifiers: pending)
                }
                lastReminderFingerprint = "disabled"
            }
            return
        }
        guard await center.notificationSettings().authorizationStatus == .authorized else { return }
        let now = Date()
        struct PlannedReminder {
            let id: String
            let deviceId: String
            let taskId: String
            let title: String
            let offset: Int
            let fireComponents: DateComponents
            let fingerprint: String
        }
        var planned: [PlannedReminder] = []
        let cal = Calendar.current
        for task in tasks where task.status != .done && task.status != .closed {
            guard planned.count < 50, let snapshot = works[task.deviceId] else { continue }
            if task.isTaskSnoozed(now: now) { continue }
            if task.record == "external" && task.status == .unconfirmed && !task.localDueOverride { continue }
            guard let dueDate = Self.dueTimestamp(task.dueAt, dueDate: task.dueDate, allDayTime: snapshot.reminderSettings.allDayReminderTime) else { continue }
            let rawOffsets = task.remindOffsets ?? snapshot.reminderSettings.defaultRemindOffsets
            let offsets = rawOffsets.isEmpty && task.remindOffsets == nil ? [0] : rawOffsets
            for offset in offsets {
                guard planned.count < 50 else { break }
                let fire = dueDate.addingTimeInterval(-Double(offset) * 60)
                guard fire > now else { continue }
                let comps = cal.dateComponents([.year, .month, .day, .hour, .minute], from: fire)
                let rid = "lever.deadline.\(task.id).\(offset)"
                let fp = "\(rid)|\(task.title)|\(comps.year ?? 0)-\(comps.month ?? 0)-\(comps.day ?? 0)T\(comps.hour ?? 0):\(comps.minute ?? 0)"
                planned.append(PlannedReminder(
                    id: rid,
                    deviceId: task.deviceId,
                    taskId: task.taskId,
                    title: task.title,
                    offset: offset,
                    fireComponents: comps,
                    fingerprint: fp
                ))
            }
        }
        let overallFingerprint = "\(AppLocalization.shared.languageTag)|\(planned.map(\.fingerprint).joined(separator: ";"))"
        guard overallFingerprint != lastReminderFingerprint else { return }
        lastReminderFingerprint = overallFingerprint

        let pending = await center.pendingNotificationRequests().map(\.identifier).filter { $0.hasPrefix("lever.deadline.") }
        if !pending.isEmpty {
            center.removePendingNotificationRequests(withIdentifiers: pending)
        }
        for item in planned {
            let content = UNMutableNotificationContent()
            content.title = item.title
            content.body = item.offset == 0
                ? L("已到截止时间", "Task is due now")
                : L("将在 \(item.offset) 分钟后截止", "Due in \(item.offset) min")
            content.sound = .default
            content.categoryIdentifier = "LEVER_DEADLINE"
            content.threadIdentifier = "lever.deadline.\(item.deviceId)"
            content.userInfo = [
                "leverDeadlineDevice": item.deviceId,
                "leverDeadlineTask": item.taskId,
                "leverDeadlineTitle": item.title,
            ]
            let trigger = UNCalendarNotificationTrigger(dateMatching: item.fireComponents, repeats: false)
            try? await center.add(UNNotificationRequest(identifier: item.id, content: content, trigger: trigger))
        }
    }

    // MARK: Board

    var tasks: [BoardTask] {
        devices.flatMap { device in boardTasks(device.id) }
    }

    private static func boardStatus(for issue: Issue) -> BoardTask.Status {
        switch issue.boardStatus {
        case "triage": return .unconfirmed
        case "todo": return .todo
        case "running": return .running
        case "attention": return .attention
        case "review": return .review
        case "done": return .done
        case "archived": return .closed
        default: break
        }
        if issue.archived == true { return .closed }
        if issue.returnedTodo == true {
            return issue.done ? .done : .todo
        }
        switch issue.execution?.status ?? "" {
        case "queued", "starting", "running", "cancelling": return .running
        case "waiting_user", "unknown": return .attention
        default: break
        }
        if issue.done { return .done }
        if let execution = issue.execution {
            return execution.status == "completed" ? .review : .attention
        }
        return issue.status == "triage" ? .unconfirmed : .todo
    }

    func boardTasks(_ device: String) -> [BoardTask] {
        if let hit = boardTasksCache[device], hit.rev == worksRevision {
            return hit.tasks
        }
        guard let snapshot = works[device] else { return [] }
        let noteTitles = Dictionary(snapshot.notes.map { ($0.id, $0.title) }, uniquingKeysWith: { a, _ in a })
        let sourcesById = Dictionary(snapshot.sources.map { ($0.id, $0) }, uniquingKeysWith: { a, _ in a })
        var out: [BoardTask] = []
        out.reserveCapacity(snapshot.issues.count)
        for issue in snapshot.issues {
            let execution = issue.execution
            let record = issue.recordKind
            let sourceRec = issue.sourceId.flatMap { sourcesById[$0] }
            let task = BoardTask(
                deviceId: device,
                taskId: issue.id,
                record: record,
                title: issue.title,
                status: Self.boardStatus(for: issue),
                noteId: issue.noteId?.isEmpty == false ? issue.noteId : nil,
                noteTitle: issue.noteId.flatMap { noteTitles[$0] },
                agentId: execution?.agentId ?? (issue.assigneeAgentId?.isEmpty == false ? issue.assigneeAgentId : nil),
                project: issue.project ?? "",
                priority: issue.priority ?? "",
                sourceId: issue.sourceId?.isEmpty == false ? issue.sourceId : nil,
                source: issue.source,
                intakeMode: sourceRec?.intakeMode,
                defaultAgentId: (issue.defaultAgentId?.isEmpty == false ? issue.defaultAgentId : nil) ?? sourceRec?.defaultAgentId,
                kind: issue.externalKind?.isEmpty == false ? issue.externalKind! : record,
                reference: issue.externalRef ?? "",
                remoteState: issue.externalState ?? "",
                createdByAgentId: issue.createdByAgentId?.isEmpty == false ? issue.createdByAgentId : nil,
                body: issue.body ?? "",
                localNote: issue.localNote ?? "",
                url: issue.externalUrl?.isEmpty == false ? issue.externalUrl : nil,
                execution: execution,
                dueAt: issue.dueAt,
                dueDate: issue.dueDate?.isEmpty == false ? issue.dueDate : nil,
                localDueOverride: issue.localDueOverride == true,
                remindOffsets: issue.remindOffsets,
                deadlineSnoozedUntil: nil,
                taskSnoozedUntil: issue.snoozedUntil,
                automationId: issue.automationId?.isEmpty == false ? issue.automationId : execution?.automationId,
                resolution: issue.resolution?.isEmpty == false ? issue.resolution : nil,
                decisionReason: issue.decisionReason?.isEmpty == false ? issue.decisionReason : nil,
                duplicateOfIssueId: issue.duplicateOfIssueId?.isEmpty == false ? issue.duplicateOfIssueId : nil,
                resolvedAt: issue.resolvedAt?.isEmpty == false ? issue.resolvedAt : nil,
                updatedAt: issue.updatedAt
            )
            out.append(task)
        }
        boardTasksCache[device] = (worksRevision, out)
        return out
    }

    func noteTaskStats(_ device: String, noteId: String) -> NoteTaskStats {
        works[device]?.notes.first(where: { $0.id == noteId })?.taskStats ?? NoteTaskStats()
    }

    // MARK: Changes

    /// Applies a change that can wait for an offline device.
    func queue(
        _ device: String,
        _ method: String,
        _ path: String,
        body: JSONValue?,
        assets: [String] = [],
        noteId: String? = nil,
        sentGeneration: Int? = nil,
        clientEditGen: Int? = nil,
        clientSessionId: String? = nil,
        changeId: String? = nil,
        versionRetries: Int = 0
    ) {
        if let noteId,
           let index = changes.lastIndex(where: {
               $0.deviceId == device && $0.noteId == noteId && (!$0.attempted || $0.queuedInDropbox) && $0.id != inFlightChangeID
           }) {
            // Coalesce pending or Dropbox-queued edits of the same note; keep original method/path
            // (so offline-created notes stay POST with latest content and replace the previous Dropbox blob).
            let existing = changes[index]
            let wasQueuedInDropbox = existing.queuedInDropbox
            let targetId = wasQueuedInDropbox ? (changeId ?? UUID().uuidString.lowercased()) : existing.id
            let noteKey = Self.key(device, noteId)
            let (prevMutId, prevMutIds) = Self.effectivePrevMutationIds(
                draft: drafts[noteKey],
                extraPrevId: wasQueuedInDropbox ? existing.id : nil,
                excluding: targetId
            )
            let nextBody: JSONValue?
            if existing.method == "POST", let draft = drafts[noteKey] {
                nextBody = encodeCreateBody(
                    id: noteId,
                    title: draft.title,
                    project: draft.project ?? "",
                    markdown: draft.markdown,
                    mutationId: targetId,
                    prevMutationId: prevMutId,
                    prevMutationIds: prevMutIds
                )
            } else {
                nextBody = withMutationId(body, mutationId: targetId, prevMutationId: prevMutId, prevMutationIds: prevMutIds)
            }
            changes[index] = WorkChange(
                id: targetId,
                deviceId: existing.deviceId,
                method: existing.method,
                path: existing.path,
                body: nextBody,
                assets: Array(Set(existing.assets + assets)),
                noteId: existing.noteId,
                sentGeneration: sentGeneration ?? existing.sentGeneration,
                clientEditGen: clientEditGen ?? existing.clientEditGen,
                clientSessionId: clientSessionId ?? existing.clientSessionId,
                attempted: false,
                versionRetries: existing.versionRetries,
                queuedInDropbox: false,
                queuedAtMs: 0
            )
            if var draft = drafts[noteKey] {
                draft.queuedInDropbox = false
                if let prevMutId, !prevMutId.isEmpty {
                    draft.lastQueuedMutationId = prevMutId
                }
                if !prevMutIds.isEmpty {
                    draft.queuedMutationIds = prevMutIds
                }
                drafts[noteKey] = draft
                db.saveKV(drafts, forKey: "note-drafts")
            }
        } else if method == "PATCH", path.hasPrefix("/tasks/automation-runs/"),
                  let index = changes.lastIndex(where: {
                      $0.deviceId == device && $0.method == method && $0.path == path && (!$0.attempted || $0.queuedInDropbox) && $0.id != inFlightChangeID
                  }) {
            // Coalesce rapid mark-handled / undo toggles for the same automation run before dispatch.
            let existing = changes[index]
            let targetId = existing.queuedInDropbox ? (changeId ?? UUID().uuidString.lowercased()) : existing.id
            changes[index] = WorkChange(
                id: targetId,
                deviceId: existing.deviceId,
                method: existing.method,
                path: existing.path,
                body: body,
                attempted: false,
                queuedInDropbox: false,
                queuedAtMs: 0
            )
        } else if method == "PUT", (path == "/tasks/organization" || path == "/tasks/notes/bookmark"),
                  let index = changes.lastIndex(where: {
                      $0.deviceId == device && $0.method == method && $0.path == path && (!$0.attempted || $0.queuedInDropbox) && $0.id != inFlightChangeID
                  }) {
            // Coalesce rapid pin / reorder / bookmark toggles into a single latest state write.
            let existing = changes[index]
            let targetId = existing.queuedInDropbox ? (changeId ?? UUID().uuidString.lowercased()) : existing.id
            changes[index] = WorkChange(
                id: targetId,
                deviceId: existing.deviceId,
                method: existing.method,
                path: existing.path,
                body: body,
                attempted: false,
                queuedInDropbox: false,
                queuedAtMs: 0
            )
        } else {
            let id = changeId ?? UUID().uuidString.lowercased()
            let (prevMutId, prevMutIds): (String?, [String]) = noteId.map {
                Self.effectivePrevMutationIds(draft: drafts[Self.key(device, $0)], excluding: id)
            } ?? (nil, [])
            let stampedBody = noteId != nil
                ? withMutationId(body, mutationId: id, prevMutationId: prevMutId, prevMutationIds: prevMutIds)
                : body
            changes.append(WorkChange(
                id: id,
                deviceId: device,
                method: method,
                path: path,
                body: stampedBody,
                assets: assets,
                noteId: noteId,
                sentGeneration: sentGeneration,
                clientEditGen: clientEditGen,
                clientSessionId: clientSessionId,
                attempted: false,
                versionRetries: versionRetries,
                queuedInDropbox: false,
                queuedAtMs: 0
            ))
        }
        db.saveKV(changes, forKey: "works-outbox")
        Task { await flush() }
    }

    private static let maxQueuedMutationIds = 16

    private static func appendQueuedMutationId(_ id: String, to existing: [String]) -> [String] {
        let trimmed = id.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return existing }
        var out = existing.filter { !$0.isEmpty && $0 != trimmed }
        out.append(trimmed)
        if out.count > maxQueuedMutationIds {
            out.removeFirst(out.count - maxQueuedMutationIds)
        }
        return out
    }

    private static func effectivePrevMutationIds(
        draft: NoteDraft?,
        extraPrevId: String? = nil,
        excluding mutationId: String
    ) -> (prev: String?, prevIds: [String]) {
        var ids: [String] = []
        if let draft {
            for raw in draft.queuedMutationIds {
                ids = appendQueuedMutationId(raw, to: ids)
            }
            if let last = draft.lastQueuedMutationId {
                ids = appendQueuedMutationId(last, to: ids)
            }
        }
        if let extraPrevId {
            ids = appendQueuedMutationId(extraPrevId, to: ids)
        }
        let excluded = mutationId.trimmingCharacters(in: .whitespacesAndNewlines)
        if !excluded.isEmpty {
            ids.removeAll { $0 == excluded }
        }
        if ids.count > maxQueuedMutationIds {
            ids.removeFirst(ids.count - maxQueuedMutationIds)
        }
        return (ids.last, ids)
    }

    private func snapshotHasNote(_ device: String, noteId: String) -> Bool {
        serverWorks[device]?.notes.contains(where: { $0.id == noteId }) == true
    }

    private func withMutationId(
        _ body: JSONValue?,
        mutationId: String,
        prevMutationId: String? = nil,
        prevMutationIds: [String] = []
    ) -> JSONValue? {
        guard case .object(var obj)? = body else { return body }
        obj["mutationId"] = .string(mutationId)
        let filteredPrevIds = prevMutationIds
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty && $0 != mutationId }
        let resolvedPrev = prevMutationId?.trimmingCharacters(in: .whitespacesAndNewlines)
        let effectivePrev = (resolvedPrev?.isEmpty == false && resolvedPrev != mutationId)
            ? resolvedPrev
            : filteredPrevIds.last
        if let effectivePrev {
            obj["prevMutationId"] = .string(effectivePrev)
        }
        if !filteredPrevIds.isEmpty {
            obj["prevMutationIds"] = .array(filteredPrevIds.map { .string($0) })
        }
        return .object(obj)
    }

    private func encodeCreateBody(
        id: String,
        title: String,
        project: String,
        markdown: String,
        mutationId: String,
        prevMutationId: String? = nil,
        prevMutationIds: [String] = []
    ) -> JSONValue {
        let trimmedTitle = title.trimmingCharacters(in: .whitespacesAndNewlines)
        let safeTitle = trimmedTitle.isEmpty ? L("未命名笔记", "Untitled Note") : String(trimmedTitle.prefix(100))
        let safeProject = project.trimmingCharacters(in: .whitespacesAndNewlines)
        var payload: [String: JSONValue] = [
            "id": .string(id),
            "title": .string(safeTitle),
            "markdown": .string(markdown),
            "mutationId": .string(mutationId),
        ]
        let filteredPrevIds = prevMutationIds
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty && $0 != mutationId }
        let resolvedPrev = prevMutationId?.trimmingCharacters(in: .whitespacesAndNewlines)
        let effectivePrev = (resolvedPrev?.isEmpty == false && resolvedPrev != mutationId)
            ? resolvedPrev
            : filteredPrevIds.last
        if let effectivePrev {
            payload["prevMutationId"] = .string(effectivePrev)
        }
        if !filteredPrevIds.isEmpty {
            payload["prevMutationIds"] = .array(filteredPrevIds.map { .string($0) })
        }
        if !safeProject.isEmpty { payload["project"] = .string(safeProject) }
        return .object(payload)
    }

    /// Sends an action that needs its device online, such as starting an Agent.
    func perform<T: Decodable>(_ device: String, _ method: String, _ path: String, body: Encodable? = nil, as type: T.Type) async throws -> T {
        let result: T = try await bridge.request(method, path: "/api/nodes/\(device)\(path)", body: body)
        Task { await refresh() }
        return result
    }

    func perform(_ device: String, _ method: String, _ path: String, body: Encodable? = nil) async throws {
        try await bridge.requestVoid(method, path: "/api/nodes/\(device)\(path)", body: body)
        Task { await refresh() }
    }

    /// Gateway errors and failed connections mean the change should wait.
    private func isOffline(_ error: Error) -> Bool {
        if error is CancellationError || error is DecodingError { return false }
        if case LeverCoreError.invalidResponse = error { return false }
        if case LeverCoreError.http(let status, _) = error { return [502, 503, 504].contains(status) }
        return true
    }

    private func preparedNoteChange(_ change: WorkChange) -> WorkChange {
        // Once a change has been transmitted on the wire, keep its exact `(id, body)` immutable
        // so retries after dropped responses are idempotent via Host `mutationId` deduplication.
        guard !change.attempted, let noteId = change.noteId else { return change }
        let key = Self.key(change.deviceId, noteId)
        guard let draft = drafts[key], !draft.conflict else { return change }
        var updated = change
        if change.method == "PUT" {
            guard let body = encodeDraftBody(draft, mutationId: change.id) else { return change }
            updated.body = body
        } else if change.method == "POST" {
            let (prevMutId, prevMutIds) = Self.effectivePrevMutationIds(draft: draft, excluding: change.id)
            updated.body = encodeCreateBody(
                id: noteId,
                title: draft.title,
                project: draft.project ?? "",
                markdown: draft.markdown,
                mutationId: change.id,
                prevMutationId: prevMutId,
                prevMutationIds: prevMutIds
            )
        } else {
            return change
        }
        updated.assets = Array(Set(change.assets + draft.assets))
        updated.sentGeneration = draft.editGeneration
        updated.clientEditGen = draft.clientEditGen
        updated.clientSessionId = draft.clientSessionId
        return updated
    }

    private enum NoteConflictResolution {
        case retryLater
        case resolved
        case conflict
    }

    private func extractServerErrorMessage(_ raw: String) -> String {
        if let data = raw.data(using: .utf8),
           let obj = try? JSONDecoder().decode([String: String].self, from: data),
           let msg = obj["error"], !msg.isEmpty {
            return msg
        }
        return raw
    }

    private func noteMatchesDraft(_ note: TaskNote, _ draft: NoteDraft) -> Bool {
        let trimmedTitle = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        let normalizedTitle = trimmedTitle.isEmpty ? L("未命名笔记", "Untitled Note") : String(trimmedTitle.prefix(100))
        let normalizedProject = draft.project?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return note.title == normalizedTitle
            && (note.project ?? "") == normalizedProject
            && note.markdown == draft.markdown
    }

    private func resolveNoteConflict409(_ change: WorkChange, rawMessage: String) async -> NoteConflictResolution {
        guard let noteId = change.noteId else { return .conflict }
        if rawMessage.localizedCaseInsensitiveContains("draining") {
            return .retryLater
        }
        let isVersionConflict = rawMessage.contains("task_note_version")
            || rawMessage.localizedCaseInsensitiveContains("newer version")
        let isDuplicateCreate = change.method == "POST"
            && rawMessage.localizedCaseInsensitiveContains("already in use")
        guard isVersionConflict || isDuplicateCreate else {
            let msg = extractServerErrorMessage(rawMessage)
            notice = msg
            remove(change)
            store.showBanner(L("笔记保存失败：\(msg)", "Failed to save note: \(msg)"))
            return .resolved
        }

        let key = Self.key(change.deviceId, noteId)
        guard let latest: TaskNote = try? await bridge.request("GET", path: "/api/nodes/\(change.deviceId)/tasks/notes/\(noteId)") else {
            return .conflict
        }
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)

        if isDuplicateCreate {
            // Original POST succeeded before response was dropped; reconcile onto the existing note.
            recordLocalSavedVersion(change.deviceId, noteId, version: latest.version)
            cacheNote(change.deviceId, latest, updatedAt: nowMs)
            updateSummaryFromNote(change.deviceId, latest, updatedAt: nowMs)
            remove(change)
            if var draft = drafts[key] {
                if noteMatchesDraft(latest, draft) {
                    drafts[key] = nil
                    draftDirtySince.removeValue(forKey: key)
                    db.saveKV(drafts, forKey: "note-drafts")
                    reprojectWorks(for: change.deviceId)
                } else {
                    draft.base = latest
                    draft.conflict = false
                    drafts[key] = draft
                    db.saveKV(drafts, forKey: "note-drafts")
                    reprojectWorks(for: change.deviceId)
                    saveDraft(change.deviceId, noteId)
                }
            }
            return .resolved
        }

        if let draft = drafts[key], noteMatchesDraft(latest, draft) {
            // Lost ACK already persisted our exact draft on the Host.
            remove(change)
            noteSaved(
                change.deviceId,
                noteId,
                latest,
                sent: change.body,
                sentGen: draft.editGeneration,
                clientEditGen: draft.clientEditGen,
                clientSessionId: draft.clientSessionId,
                forcedMerged: false
            )
            return .resolved
        }

        if isLocalSavedVersion(change.deviceId, noteId, version: latest.version),
           change.versionRetries < 2,
           var draft = drafts[key] {
            // Host is on one of our own previously saved versions; rebase stale draft base and retry cleanly.
            draft.base = latest
            draft.conflict = false
            drafts[key] = draft
            db.saveKV(drafts, forKey: "note-drafts")
            remove(change)
            if let body = encodeDraftBody(draft, mutationId: "") {
                queue(
                    change.deviceId,
                    "PUT",
                    "/tasks/notes/\(noteId)",
                    body: body,
                    assets: draft.assets,
                    noteId: noteId,
                    sentGeneration: draft.editGeneration,
                    clientEditGen: draft.clientEditGen,
                    clientSessionId: draft.clientSessionId,
                    versionRetries: change.versionRetries + 1
                )
            }
            return .resolved
        }

        // Genuine concurrent remote edit that could not auto-merge: cache latest Host note for user resolution.
        cacheNote(change.deviceId, latest, updatedAt: nowMs)
        updateSummaryFromNote(change.deviceId, latest, updatedAt: nowMs)
        return .conflict
    }

    private func triggerDeferredRemoteCheckIfNeeded(for change: WorkChange) {
        guard let noteId = change.noteId else { return }
        let noteKey = Self.key(change.deviceId, noteId)
        guard let deferredVersion = pendingRemoteCheckVersions.removeValue(forKey: noteKey) else { return }
        if !deferredVersion.isEmpty && isLocalSavedVersion(change.deviceId, noteId, version: deferredVersion) {
            return
        }
        let devId = change.deviceId
        Task { [weak self] in
            await self?.handleTaskNoteSignal(nodeId: devId, noteId: noteId, version: deferredVersion.isEmpty ? nil : deferredVersion)
        }
    }

    func flush() async {
        guard !flushing else { return }
        flushing = true
        var blocked = Set<String>()
        var blockedNotes = Set<String>()
        defer {
            inFlightChangeID = nil
            inFlightNoteKey = nil
            flushing = false
            // If new changes arrived while flushing for unblocked devices/notes, drain them immediately.
            let hasMore = changes.contains { change in
                guard !change.queuedInDropbox else { return false }
                guard !blocked.contains(change.deviceId) else { return false }
                if let noteId = change.noteId {
                    let noteKey = Self.key(change.deviceId, noteId)
                    if blockedNotes.contains(noteKey) { return false }
                    if change.method == "PUT" && drafts[noteKey]?.conflict == true { return false }
                }
                return true
            }
            if hasMore {
                Task { await self.flush() }
            }
        }
        let snapshot = changes
        for rawChange in snapshot where !rawChange.queuedInDropbox && !blocked.contains(rawChange.deviceId) {
            // Re-read latest queued copy in case it was coalesced before we started sending it.
            guard let liveIdx = changes.firstIndex(where: { $0.id == rawChange.id }) else { continue }
            let live = changes[liveIdx]
            guard !live.queuedInDropbox else { continue }
            let noteKey = live.noteId.map { Self.key(live.deviceId, $0) }
            if let noteKey {
                if blockedNotes.contains(noteKey) { continue }
                if live.method == "PUT" && drafts[noteKey]?.conflict == true { continue }
            }
            var change = preparedNoteChange(live)
            if !change.attempted {
                change.attempted = true
                if let idx = changes.firstIndex(where: { $0.id == change.id }) {
                    changes[idx] = change
                    db.saveKV(changes, forKey: "works-outbox")
                }
            }
            inFlightChangeID = change.id
            inFlightNoteKey = noteKey
            do {
                try await uploadAssets(change)
                let writeResult: CoreWriteResult<JSONValue> = try await bridge.requestWrite(
                    change.method,
                    path: "/api/nodes/\(change.deviceId)\(change.path)",
                    body: change.body,
                    allowDropbox: change.assets.isEmpty,
                    dropboxId: change.id,
                    as: JSONValue.self
                )
                inFlightChangeID = nil
                inFlightNoteKey = nil
                switch writeResult {
                case .committed(let result):
                    consecutiveRefreshFailures[change.deviceId] = 0
                    if unreachable.contains(change.deviceId) {
                        unreachable.remove(change.deviceId)
                        hostOnlineSinceMs[change.deviceId] = Int64(Date().timeIntervalSince1970 * 1000)
                    } else if hostOnlineSinceMs[change.deviceId] == nil {
                        hostOnlineSinceMs[change.deviceId] = Int64(Date().timeIntervalSince1970 * 1000)
                    }
                    finish(change, result: result)
                    triggerDeferredRemoteCheckIfNeeded(for: change)
                case .queuedInDropbox:
                    markQueuedInDropbox(change)
                }
            } catch {
                inFlightChangeID = nil
                inFlightNoteKey = nil
                if isOffline(error) {
                    blocked.insert(change.deviceId)
                    if let noteKey { blockedNotes.insert(noteKey) }
                    let count = (consecutiveRefreshFailures[change.deviceId] ?? 0) + 1
                    consecutiveRefreshFailures[change.deviceId] = count
                    if self.device(change.deviceId)?.online != true || count >= 2 {
                        if !unreachable.contains(change.deviceId) {
                            unreachable.insert(change.deviceId)
                        }
                        hostOnlineSinceMs.removeValue(forKey: change.deviceId)
                    }
                } else if case LeverCoreError.http(409, let rawMessage) = error, let noteId = change.noteId {
                    let resolution = await resolveNoteConflict409(change, rawMessage: rawMessage)
                    switch resolution {
                    case .retryLater:
                        blocked.insert(change.deviceId)
                    case .resolved:
                        break
                    case .conflict:
                        markConflict(change.deviceId, noteId)
                        remove(change)
                    }
                } else if handleLegacyAutomationRunError(change, error: error) {
                    // Transparently downgraded for older Desktop hosts lacking `/batch`,
                    // `dismissLinkedIssues`, or server-side `snoozedUntil`.
                } else if change.method == "PUT", change.path == "/tasks/organization",
                          case LeverCoreError.http(let status, _) = error,
                          status == 404 || status == 405 || status == 501 {
                    // Older host without `/tasks/organization`: keep local fallback silently.
                    remove(change)
                    reprojectWorks(for: change.deviceId)
                } else {
                    let message = error.localizedDescription
                    notice = message
                    remove(change)
                    if change.path.hasPrefix("/tasks/automation-runs/") {
                        reprojectAutomations(for: change.deviceId)
                        reprojectWorks(for: change.deviceId)
                        store.showBanner(L("操作失败：\(message)", "Action failed: \(message)"))
                    }
                }
                triggerDeferredRemoteCheckIfNeeded(for: change)
            }
        }
    }

    private func handleLegacyAutomationRunError(_ change: WorkChange, error: Error) -> Bool {
        guard change.path.hasPrefix("/tasks/automation-runs/") else { return false }
        guard case LeverCoreError.http(let status, let rawMessage) = error else { return false }
        let isCompatError = status == 405
            || status == 404
            || status == 501
            || (status == 400 && (
                rawMessage.localizedCaseInsensitiveContains("unknown field")
                || rawMessage.localizedCaseInsensitiveContains("Provide done")
            ))
        guard isCompatError else { return false }

        if change.method == "POST", change.path == "/tasks/automation-runs/batch",
           let ids = change.body?["ids"]?.array?.compactMap(\.string).filter({ !$0.isEmpty }),
           !ids.isEmpty {
            remove(change)
            if let snoozed = change.body?["snoozedUntil"]?.int64 {
                if snoozed > 0 {
                    store.snoozeMasterAutomations(
                        deviceId: change.deviceId,
                        runIds: ids,
                        until: Date(timeIntervalSince1970: TimeInterval(snoozed) / 1000.0)
                    )
                } else {
                    store.unsnoozeMasterAutomations(deviceId: change.deviceId, runIds: ids)
                }
                reprojectAutomations(for: change.deviceId)
                reprojectWorks(for: change.deviceId)
                return true
            }
            if let done = change.body?["done"]?.bool {
                let acceptLinked = change.body?["acceptLinkedIssues"]?.bool == true
                let dismissLinked = change.body?["dismissLinkedIssues"]?.bool == true
                for runId in ids {
                    queue(change.deviceId, "PATCH", "/tasks/automation-runs/\(runId)", body: .object(["done": .bool(done)]))
                }
                if done && (acceptLinked || dismissLinked) {
                    let linkedIds: [String] = {
                        let runs = (serverAutomations[change.deviceId] ?? automations[change.deviceId])?.runs ?? []
                        let idSet = Set(ids)
                        return runs.filter { idSet.contains($0.id) }.flatMap { $0.workItemIds ?? [] }
                    }()
                    let linkedTasks = tasks.filter {
                        $0.deviceId == change.deviceId && $0.status == .unconfirmed && linkedIds.contains($0.taskId)
                    }
                    if !linkedTasks.isEmpty {
                        _ = batchWorkflow(linkedTasks, action: acceptLinked ? "accept" : "close")
                    }
                }
                reprojectAutomations(for: change.deviceId)
                reprojectWorks(for: change.deviceId)
                return true
            }
            return false
        }

        if change.method == "PATCH",
           let snoozed = change.body?["snoozedUntil"]?.int64 {
            let runId = String(change.path.dropFirst("/tasks/automation-runs/".count))
            guard !runId.isEmpty, !runId.contains("/") else { return false }
            remove(change)
            if snoozed > 0 {
                store.snoozeMasterAutomation(
                    deviceId: change.deviceId,
                    runId: runId,
                    until: Date(timeIntervalSince1970: TimeInterval(snoozed) / 1000.0)
                )
            } else {
                store.unsnoozeMasterAutomation(deviceId: change.deviceId, runId: runId)
            }
            reprojectAutomations(for: change.deviceId)
            reprojectWorks(for: change.deviceId)
            return true
        }

        return false
    }

    private func remove(_ change: WorkChange) {
        changes.removeAll { $0.id == change.id }
        db.saveKV(changes, forKey: "works-outbox")
    }

    /// Marks a change as accepted into Relay Encrypted Dropbox while keeping it in
    /// `changes` (skipped by `flush`) so optimistic overlays for new notes, issues,
    /// pins/order, and drafts remain intact until the Host comes online and serves
    /// a live snapshot.
    private func markQueuedInDropbox(_ change: WorkChange) {
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        if let idx = changes.firstIndex(where: { $0.id == change.id }) {
            changes[idx].queuedInDropbox = true
            changes[idx].queuedAtMs = nowMs
            db.saveKV(changes, forKey: "works-outbox")
        }
        if change.method == "PUT", change.path == "/tasks/organization", let body = change.body {
            saveLocalOrganizationFallback(Self.decodeOrganization(from: body), for: change.deviceId)
        }
        if let noteId = change.noteId {
            let key = Self.key(change.deviceId, noteId)
            if var draft = drafts[key] {
                draft.queuedInDropbox = true
                draft.lastQueuedMutationId = change.id
                draft.queuedMutationIds = Self.appendQueuedMutationId(change.id, to: draft.queuedMutationIds)
                drafts[key] = draft
                db.saveKV(drafts, forKey: "note-drafts")
            }
            if change.method == "POST", let body = change.body {
                let title = body["title"]?.string ?? notes[key]?.title ?? L("未命名笔记", "Untitled Note")
                let project = body["project"]?.string
                let markdown = body["markdown"]?.string ?? notes[key]?.markdown ?? ""
                let optimistic = TaskNote(
                    id: noteId,
                    title: title,
                    project: project?.isEmpty == true ? nil : project,
                    state: "active",
                    version: notes[key]?.version ?? "",
                    path: notes[key]?.path ?? "",
                    markdown: markdown
                )
                cacheNote(change.deviceId, optimistic, updatedAt: nowMs)
            }
        }
        reprojectWorks(for: change.deviceId)
    }

    private static let dropboxPruneGraceMs: Int64 = 30_000

    private func shouldPruneDropboxQueuedChange(
        _ change: WorkChange,
        snapshot: WorksSnapshot,
        refreshStartedMs: Int64
    ) -> Bool {
        guard change.queuedInDropbox else { return false }
        // Offline-created notes MUST stay protected until the live Host snapshot actually contains the note,
        // preventing optimistic vanish or premature conversion of POST into 404 PUT while drainDropbox runs.
        if change.method == "POST", change.path == "/tasks/notes" {
            if let noteId = change.noteId ?? change.body?["id"]?.string, !noteId.isEmpty {
                return snapshot.notes.contains(where: { $0.id == noteId })
            }
        }
        if snapshotReflectsDropboxChange(change, snapshot: snapshot) {
            return true
        }
        guard let onlineSince = hostOnlineSinceMs[change.deviceId] else {
            return false
        }
        let hostOnlineLongEnough = refreshStartedMs - onlineSince >= Self.dropboxPruneGraceMs
        let changeOldEnough = change.queuedAtMs <= refreshStartedMs - Self.dropboxPruneGraceMs
        return hostOnlineLongEnough && changeOldEnough
    }

    private func snapshotReflectsDropboxChange(_ change: WorkChange, snapshot: WorksSnapshot) -> Bool {
        if change.method == "POST", change.path == "/tasks/issues",
           let id = change.body?["id"]?.string, !id.isEmpty {
            return snapshot.issues.contains(where: { $0.id == id })
        }
        if change.method == "DELETE", change.path.hasPrefix("/tasks/issues/") {
            let issueId = String(change.path.dropFirst("/tasks/issues/".count))
            if !issueId.isEmpty, !issueId.contains("/") {
                return !snapshot.issues.contains(where: { $0.id == issueId })
            }
        }
        if change.method == "PATCH", change.path.hasPrefix("/tasks/notes/"),
           let state = change.body?["state"]?.string {
            let noteId = String(change.path.dropFirst("/tasks/notes/".count))
            if !noteId.isEmpty, !noteId.contains("/") {
                return snapshot.notes.first(where: { $0.id == noteId })?.state == state
            }
        }
        if change.method == "PUT", change.path.hasPrefix("/tasks/notes/"),
           let noteId = change.noteId, !noteId.isEmpty {
            let key = Self.key(change.deviceId, noteId)
            guard let draft = drafts[key] else { return true }
            if let summaryVer = snapshot.notes.first(where: { $0.id == noteId })?.version,
               !summaryVer.isEmpty, summaryVer != draft.base.version {
                return true
            }
            return false
        }
        if change.method == "PUT", change.path == "/tasks/notes/bookmark" {
            let target = change.body?["noteId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return (snapshot.bookmarkNoteId ?? "") == target
        }
        if change.method == "PUT", change.path == "/tasks/notes/draft" {
            let target = change.body?["noteId"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return (snapshot.draftNoteId ?? "") == target
        }
        if change.method == "PUT", change.path == "/tasks/organization", let body = change.body {
            return snapshot.organization == Self.decodeOrganization(from: body)
        }
        if change.method == "PUT", change.path.hasPrefix("/tasks/views/") {
            let viewId = String(change.path.dropFirst("/tasks/views/".count))
            if !viewId.isEmpty, !viewId.contains("/") {
                if let submittedRev = change.body?["revision"]?.int64,
                   let liveView = snapshot.views.first(where: { $0.id == viewId }) {
                    return liveView.revision > submittedRev
                }
            }
        }
        return false
    }

    private func reconcileDropboxQueuedChanges(for device: String, snapshot: WorksSnapshot, refreshStartedMs: Int64) {
        let beforeCount = changes.count
        changes.removeAll { change in
            guard change.deviceId == device, change.queuedInDropbox else { return false }
            return shouldPruneDropboxQueuedChange(change, snapshot: snapshot, refreshStartedMs: refreshStartedMs)
        }
        if changes.count != beforeCount {
            db.saveKV(changes, forKey: "works-outbox")
        }
        let queuedDraftIds: [String] = drafts.compactMap { key, draft in
            guard key.hasPrefix("\(device)|"), draft.queuedInDropbox, !draft.conflict else { return nil }
            let noteId = String(key.dropFirst(device.count + 1))
            guard !hasPendingUnqueuedChange(for: device, noteId: noteId) else { return nil }
            if let summary = snapshot.notes.first(where: { $0.id == noteId }),
               let summaryVer = summary.version, !summaryVer.isEmpty,
               summaryVer != draft.base.version {
                return noteId
            }
            return nil
        }
        for noteId in queuedDraftIds {
            Task { [weak self] in
                await self?.reconcileQueuedDraftFromLiveHost(device: device, noteId: noteId)
            }
        }
    }

    private func hasPendingUnqueuedChange(for device: String, noteId: String) -> Bool {
        changes.contains { $0.deviceId == device && $0.noteId == noteId && !$0.queuedInDropbox }
    }

    private func reconcileQueuedDraftFromLiveHost(device: String, noteId: String) async {
        let key = Self.key(device, noteId)
        guard let beforeDraft = drafts[key], beforeDraft.queuedInDropbox, !beforeDraft.conflict else { return }
        guard !hasPendingUnqueuedChange(for: device, noteId: noteId) else { return }
        guard let fresh: TaskNote = try? await bridge.request("GET", path: "/api/nodes/\(device)/tasks/notes/\(noteId)") else { return }
        guard let latestDraft = drafts[key], latestDraft.queuedInDropbox, !latestDraft.conflict else { return }
        if latestDraft.editGeneration == beforeDraft.editGeneration && noteMatchesDraft(fresh, latestDraft) {
            noteSaved(
                device,
                noteId,
                fresh,
                sent: nil,
                sentGen: latestDraft.editGeneration,
                clientEditGen: latestDraft.clientEditGen,
                clientSessionId: latestDraft.clientSessionId,
                forcedMerged: false
            )
        } else if fresh.version != latestDraft.base.version {
            // Host moved to a newer version that does not match our queued draft:
            // cache latest Host note and clear `queuedInDropbox` + mark conflict so the user
            // can resolve (Save Copy / Use Mobile / Discard) instead of stranding the draft.
            let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
            cacheNote(device, fresh, updatedAt: nowMs)
            updateSummaryFromNote(device, fresh, updatedAt: nowMs)
            if !noteMatchesDraft(fresh, latestDraft) {
                var conflicted = latestDraft
                conflicted.queuedInDropbox = false
                conflicted.conflict = true
                drafts[key] = conflicted
                db.saveKV(drafts, forKey: "note-drafts")
                reprojectWorks(for: device)
            }
        }
    }

    private func finish(_ change: WorkChange, result: JSONValue?) {
        remove(change)
        if let noteId = change.noteId, let result, let saved = try? JSONDecoder().decode(TaskNote.self, from: JSONEncoder().encode(result)) {
            noteSaved(
                change.deviceId,
                noteId,
                saved,
                sent: change.body,
                sentGen: change.sentGeneration,
                clientEditGen: change.clientEditGen,
                clientSessionId: change.clientSessionId
            )
            return
        }
        if change.method == "PATCH", change.path.hasPrefix("/tasks/automation-runs/") {
            let runId = String(change.path.dropFirst("/tasks/automation-runs/".count))
            if !runId.isEmpty, !runId.contains("/") {
                if let done = change.body?["done"]?.bool {
                    applyAutomationRunDoneOnServerSnapshot(device: change.deviceId, runId: runId, done: done)
                }
                if let snoozed = change.body?["snoozedUntil"]?.int64 {
                    applyAutomationRunSnoozeOnServerSnapshot(device: change.deviceId, runId: runId, untilMs: max(0, snoozed))
                }
            }
            return
        }
        if change.method == "POST", change.path == "/tasks/automation-runs/batch",
           let ids = change.body?["ids"]?.array?.compactMap(\.string) {
            if let snoozed = change.body?["snoozedUntil"]?.int64 {
                for runId in ids where !runId.isEmpty {
                    applyAutomationRunSnoozeOnServerSnapshot(device: change.deviceId, runId: runId, untilMs: max(0, snoozed))
                }
            } else if let done = change.body?["done"]?.bool {
                for runId in ids where !runId.isEmpty {
                    applyAutomationRunDoneOnServerSnapshot(device: change.deviceId, runId: runId, done: done)
                }
            }
            return
        }
        if change.method == "PUT", change.path == "/tasks/notes/bookmark" {
            let noteId = (result?["noteId"]?.string ?? change.body?["noteId"]?.string ?? "")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            if var raw = serverWorks[change.deviceId] ?? works[change.deviceId] {
                raw.bookmarkNoteId = noteId.isEmpty ? nil : noteId
                commitWorks(raw, for: change.deviceId, persist: true)
            }
            return
        }
        if change.method == "PUT", change.path == "/tasks/notes/draft" {
            let noteId = (result?["noteId"]?.string ?? change.body?["noteId"]?.string ?? "")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            if var raw = serverWorks[change.deviceId] ?? works[change.deviceId] {
                raw.draftNoteId = noteId.isEmpty ? nil : noteId
                commitWorks(raw, for: change.deviceId, persist: true)
            }
            return
        }
        if change.method == "PUT", change.path == "/tasks/organization" {
            let decodedResult = result.flatMap { val -> WorksOrganizationSettings? in
                guard case .object(let dict) = val, dict["queued"] == nil else { return nil }
                return Self.decodeOrganization(from: val)
            }
            let saved = (decodedResult ?? change.body.map(Self.decodeOrganization(from:)))
                ?? WorksOrganizationSettings()
            saveLocalOrganizationFallback(saved, for: change.deviceId)
            if var raw = serverWorks[change.deviceId] ?? works[change.deviceId] {
                raw.organization = saved
                commitWorks(raw, for: change.deviceId, persist: true)
            }
            return
        }
        if change.method == "PATCH", change.path.hasPrefix("/tasks/notes/") {
            let noteId = String(change.path.dropFirst("/tasks/notes/".count))
            if !noteId.contains("/"), let state = change.body?["state"]?.string, var raw = serverWorks[change.deviceId] ?? works[change.deviceId] {
                if let idx = raw.notes.firstIndex(where: { $0.id == noteId }) {
                    raw.notes[idx].state = state
                    commitWorks(raw, for: change.deviceId, persist: true)
                }
            }
        }
    }

    // MARK: Note assets

    static let assetDirectory: URL = {
        let dir = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0].appendingPathComponent("NoteAssets", isDirectory: true)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        return dir
    }()

    /// Stores an attachment under its content hash, as the Owner names it.
    static func storeAsset(_ data: Data) throws -> String {
        let hash = SHA256.hash(data: data).map { String(format: "%02x", $0) }.joined()
        let url = assetDirectory.appendingPathComponent(hash)
        if !FileManager.default.fileExists(atPath: url.path) { try data.write(to: url, options: .atomic) }
        return hash
    }

    private struct AssetUpload: Encodable { let name: String; let data: String }

    private func uploadAssets(_ change: WorkChange) async throws {
        for hash in change.assets {
            guard let data = try? Data(contentsOf: Self.assetDirectory.appendingPathComponent(hash)) else { continue }
            let upload = AssetUpload(name: hash, data: data.base64EncodedString())
            try await bridge.requestVoid("POST", path: "/api/nodes/\(change.deviceId)/tasks/note-assets", body: upload)
        }
    }

    // MARK: Notes

    func note(_ device: String, _ id: String) async -> TaskNote? {
        let key = Self.key(device, id)
        if let cached = notes[key] { return cached }
        if let stored = await db.loadNoteDoc(device: device, noteId: id) {
            notes[key] = stored
            return stored
        }
        if let legacy = await db.loadKVAsync("note:\(key)", as: TaskNote.self) {
            cacheNote(device, legacy)
            db.deleteKV("note:\(key)")
            return legacy
        }
        return nil
    }

    @discardableResult
    func reloadNote(_ device: String, _ id: String) async -> TaskNote? {
        let key = Self.key(device, id)
        let beforeVersion = notes[key]?.version
        let beforeSaveGen = localSaveGenerationByKey[key] ?? 0
        guard let fresh: TaskNote = try? await bridge.request("GET", path: "/api/nodes/\(device)/tasks/notes/\(id)") else { return nil }
        // Never regress memory or SQLite with a stale GET if a local save ran or is running concurrently.
        if inFlightNoteKey == key {
            return notes[key] ?? fresh
        }
        let afterSaveGen = localSaveGenerationByKey[key] ?? 0
        if let current = notes[key], fresh.version != current.version {
            if afterSaveGen != beforeSaveGen {
                return current
            }
            if current.version != beforeVersion && isLocalSavedVersion(device, id, version: current.version) {
                return current
            }
            if current.version != beforeVersion && isLocalSavedVersion(device, id, version: fresh.version) {
                return current
            }
        }
        cacheNote(device, fresh)
        if let draft = drafts[key], draft.queuedInDropbox, !draft.conflict,
           !hasPendingUnqueuedChange(for: device, noteId: id),
           noteMatchesDraft(fresh, draft) {
            noteSaved(
                device,
                id,
                fresh,
                sent: nil,
                sentGen: draft.editGeneration,
                clientEditGen: draft.clientEditGen,
                clientSessionId: draft.clientSessionId,
                forcedMerged: false
            )
        }
        return fresh
    }

    private func cacheNote(_ device: String, _ note: TaskNote, updatedAt: Int64 = 0) {
        let key = Self.key(device, note.id)
        let plain = note.plainText
        let existingTs = works[device]?.notes.first(where: { $0.id == note.id })?.updatedAt ?? indexedNoteMeta[key]?.updatedAt ?? 0
        let ts = updatedAt > 0 ? updatedAt : existingTs
        indexedNoteMeta[key] = (note.version, plain, ts)
        if notes[key] != note {
            notes[key] = note
        }
        db.saveNoteDoc(device: device, note: note, plainText: plain, updatedAt: ts)
    }

    private func encodeDraftBody(_ draft: NoteDraft, mutationId: String = "") -> JSONValue? {
        var note = draft.base
        let trimmedTitle = draft.title.trimmingCharacters(in: .whitespacesAndNewlines)
        note.title = trimmedTitle.isEmpty ? L("未命名笔记", "Untitled Note") : String(trimmedTitle.prefix(100))
        note.project = draft.project?.trimmingCharacters(in: .whitespacesAndNewlines)
        note.markdown = draft.markdown
        note.base = TaskNoteBase(title: draft.base.title, project: draft.base.project, markdown: draft.base.markdown)
        note.mutationId = mutationId.isEmpty ? nil : mutationId
        let (prevMutId, prevMutIds) = Self.effectivePrevMutationIds(draft: draft, excluding: mutationId)
        note.prevMutationId = prevMutId
        note.prevMutationIds = prevMutIds.isEmpty ? nil : prevMutIds
        note.merged = nil
        return try? JSONDecoder().decode(JSONValue.self, from: JSONEncoder().encode(note))
    }

    private func scheduleDraftSave(_ device: String, _ id: String, now: Date = Date()) {
        let key = Self.key(device, id)
        guard let draft = drafts[key], !draft.conflict else { return }
        let dirtySince = draftDirtySince[key] ?? now
        draftDirtySince[key] = dirtySince
        // Calm remote sync cadence: local GRDB draft is already persisted immediately;
        // sync to Host after 1.8s idle or at most 8s during continuous typing (immediate on blur/exit/checkbox).
        let maxRemaining = max(0.05, 8.0 - now.timeIntervalSince(dirtySince))
        let delayMs = Int(min(1.8, maxRemaining) * 1000)
        draftTasks[key]?.cancel()
        draftTasks[key] = Task { [weak self] in
            try? await Task.sleep(for: .milliseconds(delayMs))
            guard !Task.isCancelled else { return }
            self?.saveDraft(device, id)
        }
    }

    /// Persists an edit to the local draft immediately and schedules calm remote sync (1.8s idle / 8s max wait).
    func editNote(
        _ device: String,
        base: TaskNote,
        title: String,
        project: String? = nil,
        markdown: String,
        assets: [String] = [],
        clientEditGen: Int? = nil,
        clientSessionId: String? = nil,
        immediate: Bool = false
    ) {
        let key = Self.key(device, base.id)
        let resolvedProject = project ?? drafts[key]?.project ?? base.project ?? ""
        if drafts[key] == nil && title == base.title && resolvedProject == (base.project ?? "") && markdown == base.markdown && assets.isEmpty { return }
        let gen = nextEditGeneration
        nextEditGeneration = gen + 1
        let now = Date()
        let nowMs = Int64(now.timeIntervalSince1970 * 1000)
        var draft = drafts[key] ?? NoteDraft(
            base: base,
            title: title,
            project: resolvedProject,
            markdown: markdown,
            editGeneration: gen,
            clientEditGen: clientEditGen ?? 0,
            clientSessionId: clientSessionId ?? "",
            updatedAt: nowMs
        )
        let prevDraft = drafts[key]
        let metaChanged = prevDraft == nil
            || prevDraft?.title != title
            || prevDraft?.project != resolvedProject
        draft.title = title
        draft.project = resolvedProject
        draft.markdown = markdown
        draft.assets = Array(Set(draft.assets + assets))
        draft.editGeneration = gen
        if let clientEditGen { draft.clientEditGen = clientEditGen }
        if let clientSessionId, !clientSessionId.isEmpty { draft.clientSessionId = clientSessionId }
        draft.updatedAt = nowMs
        draft.queuedInDropbox = false
        drafts[key] = draft
        if immediate || metaChanged {
            draftLocalPersistTasks.removeValue(forKey: key)?.cancel()
            db.saveKV(drafts, forKey: "note-drafts")
            reprojectWorks(for: device)
        } else {
            draftLocalPersistTasks[key]?.cancel()
            draftLocalPersistTasks[key] = Task { @MainActor [weak self] in
                try? await Task.sleep(for: .milliseconds(350))
                guard !Task.isCancelled, let self else { return }
                self.draftLocalPersistTasks.removeValue(forKey: key)
                self.db.saveKV(self.drafts, forKey: "note-drafts")
                self.reprojectWorks(for: device)
            }
        }
        guard !draft.conflict else { return }
        if immediate {
            saveDraft(device, base.id)
        } else {
            scheduleDraftSave(device, base.id, now: now)
        }
    }

    /// Accepts a client-side rebased document on top of a newer remote version.
    func rebaseNoteDraft(
        _ device: String,
        _ id: String,
        newBase: TaskNote,
        title: String,
        project: String,
        markdown: String,
        clientEditGen: Int,
        clientSessionId: String
    ) {
        let key = Self.key(device, id)
        let gen = nextEditGeneration
        nextEditGeneration = gen + 1
        let now = Date()
        let nowMs = Int64(now.timeIntervalSince1970 * 1000)
        let existingAssets = drafts[key]?.assets ?? []
        let draft = NoteDraft(
            base: newBase,
            title: title,
            project: project,
            markdown: markdown,
            assets: existingAssets,
            conflict: false,
            editGeneration: gen,
            clientEditGen: clientEditGen,
            clientSessionId: clientSessionId,
            updatedAt: nowMs
        )
        drafts[key] = draft
        db.saveKV(drafts, forKey: "note-drafts")
        reprojectWorks(for: device)
        // Schedule via normal debounced sync instead of firing an immediate write loop.
        scheduleDraftSave(device, id, now: now)
    }

    func flushNoteDraftImmediately(_ device: String, _ id: String) {
        let key = Self.key(device, id)
        if let localTask = draftLocalPersistTasks.removeValue(forKey: key) {
            localTask.cancel()
            db.saveKV(drafts, forKey: "note-drafts")
            reprojectWorks(for: device)
        }
        if let pendingTask = draftTasks.removeValue(forKey: key) {
            pendingTask.cancel()
            if drafts[key]?.conflict != true {
                saveDraft(device, id)
            }
        }
    }

    func flushAndSyncNote(_ device: String, _ id: String) async {
        flushNoteDraftImmediately(device, id)
        await flush()
    }

    private func saveDraft(_ device: String, _ id: String) {
        let key = Self.key(device, id)
        draftTasks.removeValue(forKey: key)
        draftDirtySince.removeValue(forKey: key)
        guard let draft = drafts[key], !draft.conflict else { return }
        let changeId = UUID().uuidString.lowercased()
        let isOfflineCreated = draft.base.version.isEmpty && !snapshotHasNote(device, noteId: id)
        if isOfflineCreated {
            let (prevMutId, prevMutIds) = Self.effectivePrevMutationIds(draft: draft, excluding: changeId)
            let body = encodeCreateBody(
                id: id,
                title: draft.title,
                project: draft.project ?? "",
                markdown: draft.markdown,
                mutationId: changeId,
                prevMutationId: prevMutId,
                prevMutationIds: prevMutIds
            )
            queue(
                device,
                "POST",
                "/tasks/notes",
                body: body,
                assets: draft.assets,
                noteId: id,
                sentGeneration: draft.editGeneration,
                clientEditGen: draft.clientEditGen,
                clientSessionId: draft.clientSessionId,
                changeId: changeId
            )
            return
        }
        guard let body = encodeDraftBody(draft, mutationId: changeId) else { return }
        queue(
            device,
            "PUT",
            "/tasks/notes/\(id)",
            body: body,
            assets: draft.assets,
            noteId: id,
            sentGeneration: draft.editGeneration,
            clientEditGen: draft.clientEditGen,
            clientSessionId: draft.clientSessionId,
            changeId: changeId
        )
    }

    private func noteSaved(
        _ device: String,
        _ id: String,
        _ saved: TaskNote,
        sent: JSONValue?,
        sentGen: Int?,
        clientEditGen: Int? = nil,
        clientSessionId: String? = nil,
        forcedMerged: Bool? = nil
    ) {
        let key = Self.key(device, id)
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        // Record our own saved version BEFORE mutating `notes[key]` / `drafts[key]` so
        // NoteEditorView and SSE handlers recognize this as a self-save ACK, not a remote change.
        localSaveGenerationByKey[key, default: 0] &+= 1
        recordLocalSavedVersion(device, id, version: saved.version)
        cacheNote(device, saved, updatedAt: nowMs)
        updateSummaryFromNote(device, saved, updatedAt: nowMs)

        let sentTitle = sent?["title"]?.string
        let sentProject = sent?["project"]?.string
        let sentMarkdown = sent?["markdown"]?.string
        let didMerge: Bool
        if let forcedMerged {
            didMerge = forcedMerged
        } else if let serverMerged = saved.merged {
            didMerge = serverMerged
        } else if let sent {
            // Backwards-compatible fallback for older Host versions that do not emit `merged`.
            didMerge = sent["title"]?.string != saved.title
                || (sent["project"]?.string ?? "") != (saved.project ?? "")
                || (sent["markdown"]?.string ?? "") != saved.markdown
        } else {
            didMerge = false
        }

        if var draft = drafts[key] {
            let genMatched: Bool
            if let sentGen {
                genMatched = draft.editGeneration <= sentGen
            } else {
                genMatched = noteMatchesDraft(saved, draft)
            }
            if genMatched {
                drafts[key] = nil
                draftDirtySince.removeValue(forKey: key)
            } else {
                // Edits made while saving continue cleanly from the newly saved version.
                draft.base = saved
                draft.queuedInDropbox = false
                draft.lastQueuedMutationId = nil
                draft.queuedMutationIds = []
                drafts[key] = draft
            }
            db.saveKV(drafts, forKey: "note-drafts")
            reprojectWorks(for: device)
        }
        saveAckSeq &+= 1
        lastSaveAck = NoteSaveAck(
            seq: saveAckSeq,
            key: key,
            version: saved.version,
            clientEditGen: clientEditGen ?? 0,
            clientSessionId: clientSessionId ?? "",
            merged: didMerge,
            sentTitle: sentTitle,
            sentProject: sentProject,
            sentMarkdown: sentMarkdown,
            saved: saved
        )
    }

    func markNoteConflict(_ device: String, _ id: String) {
        markConflict(device, id)
    }

    private func markConflict(_ device: String, _ id: String) {
        let key = Self.key(device, id)
        if drafts[key] != nil {
            drafts[key]?.conflict = true
            db.saveKV(drafts, forKey: "note-drafts")
        }
    }

    func discardDraft(_ device: String, _ id: String) {
        let key = Self.key(device, id)
        draftTasks.removeValue(forKey: key)?.cancel()
        draftDirtySince.removeValue(forKey: key)
        drafts[key] = nil
        db.saveKV(drafts, forKey: "note-drafts")
        let beforeCount = changes.count
        changes.removeAll { $0.deviceId == device && $0.noteId == id && $0.method == "PUT" && $0.id != inFlightChangeID }
        if changes.count != beforeCount {
            db.saveKV(changes, forKey: "works-outbox")
        }
        reprojectWorks(for: device)
        Task { await reloadNote(device, id) }
    }

    /// Resolves a conflict by replacing the saved note with the local edit.
    func overwriteNote(_ device: String, _ id: String) async {
        let key = Self.key(device, id)
        guard let latest = await reloadNote(device, id), var draft = drafts[key] else { return }
        draft.base = latest
        draft.conflict = false
        drafts[key] = draft
        db.saveKV(drafts, forKey: "note-drafts")
        saveDraft(device, id)
    }

    /// Resolves a conflict by keeping the local edit as a separate note.
    func keepNoteCopy(_ device: String, _ id: String) async {
        let key = Self.key(device, id)
        guard let draft = drafts[key] else { return }
        let copyId = UUID().uuidString.lowercased()
        let changeId = UUID().uuidString.lowercased()
        let copy = encodeCreateBody(
            id: copyId,
            title: draft.title + L("（副本）", " (Copy)"),
            project: draft.base.project ?? "",
            markdown: Self.renewTasks(draft.markdown),
            mutationId: changeId
        )
        queue(device, "POST", "/tasks/notes", body: copy, assets: draft.assets, changeId: changeId)
        discardDraft(device, id)
    }

    /// Gives copied task lines new IDs and unchecked boxes so the board keeps them apart.
    static func renewTasks(_ markdown: String) -> String {
        let pattern = #"<!--\s*lever:task=[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\s*-->"#
        let checkPattern = #"^(\s*(?:[-*+]|\d+[.)])\s+)\[[xX]\]"#
        guard let regex = try? NSRegularExpression(pattern: pattern) else { return markdown }
        return markdown
            .split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .map { rawLine -> String in
                let line = String(rawLine)
                let range = NSRange(line.startIndex..., in: line)
                guard regex.firstMatch(in: line, range: range) != nil else { return line }
                let fresh = UUID().uuidString.lowercased()
                var updated = regex.stringByReplacingMatches(
                    in: line,
                    range: range,
                    withTemplate: "<!-- lever:task=\(fresh) -->"
                )
                updated = updated.replacingOccurrences(
                    of: checkPattern,
                    with: "$1[ ]",
                    options: .regularExpression
                )
                return updated
            }
            .joined(separator: "\n")
    }

    func createNote(_ device: String, title: String, project: String = "") -> TaskNote {
        let id = UUID().uuidString.lowercased()
        let safeTitle = title.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? L("未命名笔记", "Untitled Note") : String(title.trimmingCharacters(in: .whitespacesAndNewlines).prefix(100))
        let safeProject = project.trimmingCharacters(in: .whitespacesAndNewlines)
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        let note = TaskNote(id: id, title: safeTitle, project: safeProject.isEmpty ? nil : safeProject, state: "active", version: "", path: "", markdown: "")
        let changeId = UUID().uuidString.lowercased()
        let payload = encodeCreateBody(id: id, title: safeTitle, project: safeProject, markdown: "", mutationId: changeId)
        queue(device, "POST", "/tasks/notes", body: payload, noteId: id, changeId: changeId)
        cacheNote(device, note, updatedAt: nowMs)
        reprojectWorks(for: device)
        return note
    }

    func setNoteState(_ device: String, _ id: String, state: String) {
        queue(device, "PATCH", "/tasks/notes/\(id)", body: .object(["state": .string(state)]))
        let key = Self.key(device, id)
        if var cached = notes[key] {
            cached.state = state
            cacheNote(device, cached)
        }
        reprojectWorks(for: device)
    }

    private static func extractFirstTwoPreviewLines(from plainText: String) -> (String?, String?) {
        guard !plainText.isEmpty else { return (nil, nil) }
        var first: String?
        var second: String?
        for rawLine in plainText.split(whereSeparator: \.isNewline) {
            let clean = rawLine.trimmingCharacters(in: .whitespaces)
            guard !clean.isEmpty else { continue }
            if first == nil {
                first = clean
            } else {
                second = clean
                break
            }
        }
        return (first, second)
    }

    private func noteTextEntry(_ device: String, _ id: String) -> (plainText: String, firstLine: String?, secondLine: String?)? {
        let key = Self.key(device, id)
        if let draft = drafts[key] {
            let sig = "d:\(draft.updatedAt):\(draft.editGeneration):\(draft.markdown.count)"
            if let hit = noteTextCache[key], hit.sig == sig {
                return (hit.plainText, hit.firstLine, hit.secondLine)
            }
            let text = markdownPlainText(draft.markdown)
            let (first, second) = Self.extractFirstTwoPreviewLines(from: text)
            noteTextCache[key] = (sig, text, first, second)
            return (text, first, second)
        }
        if let note = notes[key] {
            let sig = "n:\(note.version):\(note.markdown.count)"
            if let hit = noteTextCache[key], hit.sig == sig {
                return (hit.plainText, hit.firstLine, hit.secondLine)
            }
            let text = note.plainText
            let (first, second) = Self.extractFirstTwoPreviewLines(from: text)
            noteTextCache[key] = (sig, text, first, second)
            return (text, first, second)
        }
        if let meta = indexedNoteMeta[key], !meta.plainText.isEmpty {
            let sig = "m:\(meta.updatedAt):\(meta.plainText.count)"
            if let hit = noteTextCache[key], hit.sig == sig {
                return (hit.plainText, hit.firstLine, hit.secondLine)
            }
            let (first, second) = Self.extractFirstTwoPreviewLines(from: meta.plainText)
            noteTextCache[key] = (sig, meta.plainText, first, second)
            return (meta.plainText, first, second)
        }
        return nil
    }

    func cachedNotePlainText(_ device: String, _ id: String) -> String {
        noteTextEntry(device, id)?.plainText ?? ""
    }

    func noteUpdatedAt(_ device: String, _ summary: TaskNoteSummary) -> Int64 {
        let key = Self.key(device, summary.id)
        return max(
            drafts[key]?.updatedAt ?? 0,
            summary.updatedAt ?? 0,
            indexedNoteMeta[key]?.updatedAt ?? 0
        )
    }

    func searchNoteKeys(term: String, devices: [String]) async -> Set<String> {
        let trimmed = term.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return [] }
        let rows = await db.searchNotes(trimmed, devices: devices)
        return Set(rows.map { Self.key($0.deviceId, $0.noteId) })
    }

    func noteFirstPreviewLine(_ device: String, _ id: String, excludingTitle shownTitle: String) -> String? {
        guard let entry = noteTextEntry(device, id) else { return nil }
        let candidate: String?
        if let first = entry.firstLine, first != shownTitle {
            candidate = first
        } else if let second = entry.secondLine, second != shownTitle {
            candidate = second
        } else {
            candidate = nil
        }
        guard let clean = candidate else { return nil }
        return clean.count <= 96 ? clean : String(clean.prefix(96)) + "…"
    }

    func matchesNoteSearch(_ device: String, _ summary: TaskNoteSummary, term: String) -> Bool {
        guard !term.isEmpty else { return true }
        let key = Self.key(device, summary.id)
        let draft = drafts[key]
        if (draft?.title ?? summary.title).lowercased().contains(term) { return true }
        if (draft?.project ?? summary.project ?? "").lowercased().contains(term) { return true }
        let body = cachedNotePlainText(device, summary.id)
        if !body.isEmpty && body.lowercased().contains(term) { return true }
        return false
    }

    func noteBodySnippet(_ device: String, _ id: String, matching term: String) -> String? {
        guard !term.isEmpty else { return nil }
        let text = cachedNotePlainText(device, id)
        guard !text.isEmpty else { return nil }
        for line in text.split(whereSeparator: \.isNewline) {
            let clean = line.trimmingCharacters(in: .whitespaces)
            if clean.lowercased().contains(term) {
                return clean.count <= 90 ? clean : String(clean.prefix(90)) + "…"
            }
        }
        return nil
    }

    func loadNoteHandover(_ device: String, _ id: String) async -> NoteHandover {
        let key = Self.key(device, id)
        if let fresh: NoteHandover = try? await bridge.request("GET", path: "/api/nodes/\(device)/tasks/notes/\(id)/handover") {
            handovers[key] = fresh
            db.saveKV(fresh, forKey: "handover:\(key)")
            return fresh
        }
        if let cached = handovers[key] { return cached }
        let stored = await db.loadKVAsync("handover:\(key)", as: NoteHandover.self) ?? NoteHandover()
        handovers[key] = stored
        return stored
    }

    func saveNoteHandover(_ device: String, _ id: String, _ handover: NoteHandover) {
        let key = Self.key(device, id)
        handovers[key] = handover
        db.saveKV(handover, forKey: "handover:\(key)")
        guard let body = try? JSONDecoder().decode(JSONValue.self, from: JSONEncoder().encode(handover)) else { return }
        queue(device, "PUT", "/tasks/notes/\(id)/handover", body: body)
    }

    // MARK: Saved views, queues & sources

    func saveView(_ device: String, _ view: TaskView) {
        guard let body = try? JSONDecoder().decode(JSONValue.self, from: JSONEncoder().encode(view)) else { return }
        queue(device, "PUT", "/tasks/views/\(view.id)", body: body)
        var saved = view
        saved.revision += 1
        if let idx = works[device]?.views.firstIndex(where: { $0.id == view.id }) {
            works[device]?.views[idx] = saved
        } else {
            works[device]?.views.append(saved)
        }
    }

    func deleteView(_ device: String, _ view: TaskView) {
        queue(device, "DELETE", "/tasks/views/\(view.id)", body: .object(["revision": .int(view.revision)]))
        works[device]?.views.removeAll { $0.id == view.id }
    }

    func setSourceEnabled(_ device: String, _ source: TaskSource, _ enabled: Bool) async throws {
        try await perform(device, "PUT", "/tasks/sources/\(source.id)", body: JSONValue.object(["enabled": .bool(enabled)]))
        if let idx = works[device]?.sources.firstIndex(where: { $0.id == source.id }) {
            works[device]?.sources[idx].enabled = enabled
        }
    }

    func setSourceIntakeMode(_ device: String, _ source: TaskSource, _ intakeMode: String) async throws {
        try await perform(device, "PUT", "/tasks/sources/\(source.id)", body: JSONValue.object(["intakeMode": .string(intakeMode)]))
        if let idx = works[device]?.sources.firstIndex(where: { $0.id == source.id }) {
            works[device]?.sources[idx].intakeMode = intakeMode
        }
        if var snap = serverWorks[device], let idx = snap.sources.firstIndex(where: { $0.id == source.id }) {
            snap.sources[idx].intakeMode = intakeMode
            commitWorks(snap, for: device, persist: true)
        }
        scheduleCoalescedRefresh(delayMs: 150)
    }

    func setSourceProject(_ device: String, sourceId: String, projectId: String?) async throws {
        let clean = projectId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let stored: String? = clean.isEmpty ? nil : clean
        let nextProjectName = stored.flatMap { pid in
            projects(on: device).first(where: { $0.id == pid })?.name
        }
        try await perform(device, "PUT", "/tasks/sources/\(sourceId)", body: JSONValue.object(["projectId": .string(clean)]))
        if let idx = works[device]?.sources.firstIndex(where: { $0.id == sourceId }) {
            works[device]?.sources[idx].projectId = stored
        }
        if let count = works[device]?.issues.count {
            for i in 0..<count where works[device]?.issues[i].sourceId == sourceId {
                works[device]?.issues[i].project = nextProjectName ?? ""
            }
        }
        if var snap = serverWorks[device] {
            if let idx = snap.sources.firstIndex(where: { $0.id == sourceId }) {
                snap.sources[idx].projectId = stored
            }
            for i in snap.issues.indices where snap.issues[i].sourceId == sourceId {
                snap.issues[i].project = nextProjectName ?? ""
            }
            commitWorks(snap, for: device, persist: true)
        }
        scheduleCoalescedRefresh(delayMs: 150)
    }

    func setSourceDefaultAgent(_ device: String, sourceId: String, agentId: String?) async throws {
        let clean = agentId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let stored: String? = clean.isEmpty ? nil : clean
        try await perform(device, "PUT", "/tasks/sources/\(sourceId)", body: JSONValue.object(["defaultAgentId": .string(clean)]))
        if let idx = works[device]?.sources.firstIndex(where: { $0.id == sourceId }) {
            works[device]?.sources[idx].defaultAgentId = stored
        }
        if let count = works[device]?.issues.count {
            for i in 0..<count where works[device]?.issues[i].sourceId == sourceId {
                works[device]?.issues[i].defaultAgentId = stored
            }
        }
        if var snap = serverWorks[device] {
            if let idx = snap.sources.firstIndex(where: { $0.id == sourceId }) {
                snap.sources[idx].defaultAgentId = stored
            }
            for i in snap.issues.indices where snap.issues[i].sourceId == sourceId {
                snap.issues[i].defaultAgentId = stored
            }
            commitWorks(snap, for: device, persist: true)
        }
        scheduleCoalescedRefresh(delayMs: 150)
    }

    func syncSource(_ device: String, _ source: TaskSource) async throws {
        try await perform(device, "POST", "/tasks/sources/\(source.id)/sync")
        if let idx = works[device]?.sources.firstIndex(where: { $0.id == source.id }) {
            works[device]?.sources[idx].syncPending = true
        }
    }

    func deleteSource(_ device: String, _ source: TaskSource) async throws {
        try await perform(device, "DELETE", "/tasks/sources/\(source.id)")
        works[device]?.sources.removeAll { $0.id == source.id }
    }

    // MARK: Board actions

    func setDone(_ task: BoardTask, _ done: Bool) {
        var fields: [String: JSONValue] = ["done": .bool(done)]
        if let seq = task.execution?.resultSequence { fields["resultSequence"] = .int(seq) }
        let body = JSONValue.object(fields)
        if task.record == "automation" {
            queue(task.deviceId, "PATCH", "/tasks/automation-runs/\(task.taskId)", body: body)
            reprojectAutomations(for: task.deviceId)
            reprojectWorks(for: task.deviceId)
            applyAutomationRunDoneToPlanHistory(device: task.deviceId, runId: task.taskId, automationId: task.automationId, done: done)
        } else {
            queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: body)
            if var snap = works[task.deviceId] {
                Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: body)
                works[task.deviceId] = snap
            }
        }
        if done {
            Task { await scheduleReminders() }
        }
    }

    private static func applyIssuePatch(
        to snapshot: inout WorksSnapshot,
        issueId: String,
        patch: JSONValue
    ) {
        guard let idx = snapshot.issues.firstIndex(where: { $0.id == issueId }) else { return }
        if let title = patch["title"]?.string { snapshot.issues[idx].title = title }
        if let body = patch["body"]?.string { snapshot.issues[idx].body = body }
        if let localNote = patch["localNote"]?.string { snapshot.issues[idx].localNote = localNote }
        if let project = patch["project"]?.string { snapshot.issues[idx].project = project }
        if let priority = patch["priority"]?.string { snapshot.issues[idx].priority = priority }
        if let assignee = patch["assigneeAgentId"]?.string {
            snapshot.issues[idx].assigneeAgentId = assignee.isEmpty ? nil : assignee
        }
        if let done = patch["done"]?.bool {
            snapshot.issues[idx].done = done
            snapshot.issues[idx].status = done ? "done" : "todo"
            if done { snapshot.issues[idx].snoozedUntil = 0 }
            snapshot.issues[idx].boardStatus = nil
        }
        if let archived = patch["archived"]?.bool {
            snapshot.issues[idx].archived = archived
            snapshot.issues[idx].snoozedUntil = 0
            snapshot.issues[idx].boardStatus = nil
        }
        if let snoozed = patch["snoozedUntil"]?.int64 {
            snapshot.issues[idx].snoozedUntil = snoozed > 0 ? snoozed : 0
        }
        if patch["clearDeadline"]?.bool == true {
            if snapshot.issues[idx].sourceKind != "external" || snapshot.issues[idx].localDueOverride == true {
                snapshot.issues[idx].dueAt = nil
                snapshot.issues[idx].dueDate = nil
            }
            snapshot.issues[idx].localDueOverride = false
            snapshot.issues[idx].remindOffsets = nil
        } else if let dl = patch["deadline"] {
            if let dueAt = dl["dueAt"]?.int64 {
                snapshot.issues[idx].dueAt = dueAt
                snapshot.issues[idx].localDueOverride = true
            }
            if let dueDate = dl["dueDate"]?.string {
                snapshot.issues[idx].dueDate = dueDate.isEmpty ? nil : dueDate
            }
        }
        if let resolution = patch["resolution"]?.string {
            snapshot.issues[idx].resolution = resolution.isEmpty ? nil : resolution
        }
        if let reason = patch["decisionReason"]?.string {
            snapshot.issues[idx].decisionReason = reason.isEmpty ? nil : reason
        }
        if let dupId = patch["duplicateOfIssueId"]?.string {
            snapshot.issues[idx].duplicateOfIssueId = dupId.isEmpty ? nil : dupId
        }
        if let action = patch["action"]?.string {
            switch action {
            case "accept":
                if snapshot.issues[idx].status == "triage" { snapshot.issues[idx].status = "todo" }
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = nil
            case "unaccept":
                snapshot.issues[idx].status = "triage"
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = nil
            case "return_to_todo":
                snapshot.issues[idx].status = "todo"
                snapshot.issues[idx].archived = false
                snapshot.issues[idx].returnedTodo = true
                snapshot.issues[idx].execution = nil
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = nil
            case "cancel":
                snapshot.issues[idx].archived = true
                snapshot.issues[idx].done = false
                snapshot.issues[idx].resolution = "cancelled"
                snapshot.issues[idx].duplicateOfIssueId = nil
                snapshot.issues[idx].resolvedAt = LeverDate.isoString()
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = "closed"
            case "duplicate":
                snapshot.issues[idx].archived = true
                snapshot.issues[idx].done = false
                snapshot.issues[idx].resolution = "duplicate"
                snapshot.issues[idx].resolvedAt = LeverDate.isoString()
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = "closed"
            case "reopen":
                snapshot.issues[idx].archived = false
                snapshot.issues[idx].done = false
                snapshot.issues[idx].status = "todo"
                snapshot.issues[idx].resolution = nil
                snapshot.issues[idx].decisionReason = nil
                snapshot.issues[idx].duplicateOfIssueId = nil
                snapshot.issues[idx].resolvedAt = nil
                snapshot.issues[idx].snoozedUntil = 0
                snapshot.issues[idx].boardStatus = "todo"
            default:
                break
            }
        }
    }

    private static func applyIssueBatchAction(
        to snapshot: inout WorksSnapshot,
        issueId: String,
        action: String,
        snoozedUntil: Int64?
    ) {
        switch action {
        case "delete":
            snapshot.issues.removeAll { $0.id == issueId }
        case "archive", "close":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["archived": .bool(true)]))
        case "unarchive", "reopen":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["archived": .bool(false)]))
        case "snooze":
            if let snoozedUntil {
                applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["snoozedUntil": .int(snoozedUntil)]))
            }
        case "unsnooze":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["snoozedUntil": .int(0)]))
        case "todo", "return_to_todo":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["action": .string("return_to_todo")]))
        case "accept", "unaccept":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["action": .string(action)]))
        case "done":
            applyIssuePatch(to: &snapshot, issueId: issueId, patch: .object(["done": .bool(true)]))
        default:
            break
        }
    }

    private static func mapBatchIssueAction(_ action: String) -> String {
        switch action {
        case "close": return "archive"
        case "reopen": return "unarchive"
        case "todo": return "return_to_todo"
        default: return action
        }
    }

    func workflow(_ task: BoardTask, _ action: String, snoozedUntil: Int64? = nil) {
        guard canEditWorks(task.deviceId) else { return }
        if action == "delete" {
            queue(task.deviceId, "DELETE", "/tasks/issues/\(task.taskId)", body: nil)
            works[task.deviceId]?.issues.removeAll { $0.id == task.taskId }
        } else {
            var body: [String: JSONValue] = [:]
            switch action {
            case "close":
                body["archived"] = .bool(true)
            case "reopen":
                body["archived"] = .bool(false)
            case "snooze":
                body["snoozedUntil"] = .int(snoozedUntil ?? 0)
            case "unsnooze":
                body["snoozedUntil"] = .int(0)
            case "todo":
                body["action"] = .string("return_to_todo")
            case "accept", "unaccept":
                body["action"] = .string(action)
            default:
                return
            }
            if ["accept", "close"].contains(action), let seq = task.execution?.resultSequence {
                body["resultSequence"] = .int(seq)
            }
            let payload = JSONValue.object(body)
            queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
            if var snapshot = works[task.deviceId] {
                Self.applyIssuePatch(to: &snapshot, issueId: task.taskId, patch: payload)
                works[task.deviceId] = snapshot
            }
        }
        if ["accept", "unaccept", "snooze", "unsnooze", "close", "reopen", "delete"].contains(action) {
            Task { await scheduleReminders() }
        }
    }

    @discardableResult
    func batchWorkflow(_ list: [BoardTask], action: String, snoozedUntil: Int64? = nil) -> (updated: Int, skippedReadOnly: Int) {
        var seen = Set<String>()
        var editableByDevice: [String: [BoardTask]] = [:]
        var editableCount = 0
        var skippedReadOnly = 0
        for task in list {
            guard seen.insert(task.id).inserted else { continue }
            guard canEditWorks(task.deviceId) else {
                skippedReadOnly += 1
                continue
            }
            editableByDevice[task.deviceId, default: []].append(task)
            editableCount += 1
        }
        guard editableCount > 0 else { return (0, skippedReadOnly) }
        let mappedAction = Self.mapBatchIssueAction(action)
        for (deviceId, deviceTasks) in editableByDevice {
            var offset = 0
            while offset < deviceTasks.count {
                let end = min(offset + 200, deviceTasks.count)
                let slice = deviceTasks[offset..<end]
                offset = end
                var payload: [String: JSONValue] = [
                    "action": .string(mappedAction),
                    "ids": .array(slice.map { .string($0.taskId) }),
                ]
                if ["accept", "archive", "done"].contains(mappedAction) {
                    var sequences: [String: JSONValue] = [:]
                    for task in slice {
                        if let seq = task.execution?.resultSequence { sequences[task.taskId] = .int(seq) }
                    }
                    if !sequences.isEmpty { payload["resultSequences"] = .object(sequences) }
                }
                if mappedAction == "snooze", let snoozedUntil {
                    payload["snoozedUntil"] = .int(snoozedUntil)
                }
                queue(deviceId, "POST", "/tasks/issues/batch", body: .object(payload))
            }
            if var snapshot = works[deviceId] {
                for task in deviceTasks {
                    Self.applyIssueBatchAction(to: &snapshot, issueId: task.taskId, action: mappedAction, snoozedUntil: snoozedUntil)
                }
                works[deviceId] = snapshot
            }
        }
        if ["accept", "unaccept", "snooze", "unsnooze", "close", "reopen", "delete"].contains(action) {
            Task { await scheduleReminders() }
        }
        return (editableCount, skippedReadOnly)
    }

    func applyWorkflowWithUndo(_ task: BoardTask, action: String, snoozedUntil: Int64? = nil) {
        guard canEditWorks(task.deviceId) else {
            store.showBanner(L("当前设备为只读权限，无法修改工作项", "This device is read-only; work items cannot be edited"))
            return
        }
        let previousSnoozed = task.taskSnoozedUntil
        workflow(task, action, snoozedUntil: snoozedUntil)
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        switch action {
        case "accept":
            store.showBanner(L("已收入待办", "Moved to To-Do"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.workflow(task, "unaccept")
            }
        case "close":
            store.showBanner(L("已归档工作项", "Work item archived"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.workflow(task, "reopen")
            }
        case "reopen":
            store.showBanner(L("已恢复工作项", "Work item restored"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.workflow(task, "close")
            }
        case "snooze":
            if let until = snoozedUntil {
                let label = TaskSnoozePreset.formatSnoozeLabel(untilMs: until)
                store.showBanner(L("已暂缓至 \(label)", "Snoozed until \(label)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                    if let prev = previousSnoozed, prev > Int64(Date().timeIntervalSince1970 * 1000) {
                        self?.workflow(task, "snooze", snoozedUntil: prev)
                    } else {
                        self?.workflow(task, "unsnooze")
                    }
                }
            }
        case "unsnooze":
            if let prev = previousSnoozed, prev > nowMs {
                store.showBanner(L("已唤回该工作项", "Unsnoozed work item"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                    self?.workflow(task, "snooze", snoozedUntil: prev)
                }
            } else {
                store.showBanner(L("已回到待办", "Moved back to To-Do"))
            }
        default:
            break
        }
    }

    @discardableResult
    func applyBatchWorkflowWithUndo(_ list: [BoardTask], action: String, snoozedUntil: Int64? = nil) -> Int {
        let editableTargets = list.filter { canEditWorks($0.deviceId) }
        let previousSnoozeById = Dictionary(
            editableTargets.compactMap { task -> (String, Int64)? in
                guard let ts = task.taskSnoozedUntil, ts > 0 else { return nil }
                return (task.id, ts)
            },
            uniquingKeysWith: { a, _ in a }
        )
        let res = batchWorkflow(list, action: action, snoozedUntil: snoozedUntil)
        guard res.updated > 0 else {
            if res.skippedReadOnly > 0 {
                store.showBanner(L("所选任务所在设备均为只读权限", "Selected tasks are on read-only devices"))
            }
            return 0
        }
        let skipSuffix = res.skippedReadOnly > 0 ? L("（跳过 \(res.skippedReadOnly) 项只读）", " (\(res.skippedReadOnly) read-only skipped)") : ""
        let nowMs = Int64(Date().timeIntervalSince1970 * 1000)
        switch action {
        case "accept":
            store.showBanner(L("已收入 \(res.updated) 项到待办\(skipSuffix)", "Moved \(res.updated) to To-Do\(skipSuffix)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.batchWorkflow(editableTargets, action: "unaccept")
            }
        case "close":
            store.showBanner(L("已归档 \(res.updated) 项\(skipSuffix)", "Archived \(res.updated)\(skipSuffix)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.batchWorkflow(editableTargets, action: "reopen")
            }
        case "reopen":
            store.showBanner(L("已恢复 \(res.updated) 项\(skipSuffix)", "Restored \(res.updated)\(skipSuffix)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                self?.batchWorkflow(editableTargets, action: "close")
            }
        case "snooze":
            if let until = snoozedUntil {
                let label = TaskSnoozePreset.formatSnoozeLabel(untilMs: until)
                store.showBanner(L("已将 \(res.updated) 项暂缓至 \(label)\(skipSuffix)", "Snoozed \(res.updated) until \(label)\(skipSuffix)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                    guard let self else { return }
                    let currentNow = Int64(Date().timeIntervalSince1970 * 1000)
                    let toClear = editableTargets.filter { (previousSnoozeById[$0.id] ?? 0) <= currentNow }
                    let toRestore = editableTargets.filter { (previousSnoozeById[$0.id] ?? 0) > currentNow }
                    if !toClear.isEmpty {
                        self.batchWorkflow(toClear, action: "unsnooze")
                    }
                    for task in toRestore {
                        if let prev = previousSnoozeById[task.id] {
                            self.workflow(task, "snooze", snoozedUntil: prev)
                        }
                    }
                }
            }
        case "unsnooze":
            let hadFuture = editableTargets.filter { (previousSnoozeById[$0.id] ?? 0) > nowMs }
            if !hadFuture.isEmpty {
                store.showBanner(L("已唤回 \(res.updated) 项\(skipSuffix)", "Unsnoozed \(res.updated)\(skipSuffix)"), actionLabel: L("撤销", "Undo"), duration: 10) { [weak self] in
                    guard let self else { return }
                    let currentNow = Int64(Date().timeIntervalSince1970 * 1000)
                    for task in hadFuture {
                        if let prev = previousSnoozeById[task.id], prev > currentNow {
                            self.workflow(task, "snooze", snoozedUntil: prev)
                        }
                    }
                }
            } else {
                store.showBanner(L("已唤回 \(res.updated) 项\(skipSuffix)", "Unsnoozed \(res.updated)\(skipSuffix)"))
            }
        default:
            break
        }
        return res.updated
    }

    func setDeadline(_ task: BoardTask, _ date: Date?) {
        guard let date else {
            let payload: JSONValue = .object(["clearDeadline": .bool(true)])
            queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
            if var snap = works[task.deviceId] {
                Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: payload)
                works[task.deviceId] = snap
            }
            Task { await scheduleReminders() }
            return
        }
        let dueAt = Int64(date.timeIntervalSince1970 * 1000)
        let payload: JSONValue = .object(["deadline": .object(["dueAt": .int(dueAt)])])
        queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
        if var snap = works[task.deviceId] {
            Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: payload)
            works[task.deviceId] = snap
        }
        Task {
            if store.deadlineRemindersEnabled {
                let status = await UNUserNotificationCenter.current().notificationSettings().authorizationStatus
                if status == .notDetermined {
                    _ = await store.requestLocalNotificationAuthorization()
                }
            }
            await scheduleReminders()
        }
    }

    func saveWorkItem(_ device: String, id: String?, title: String, body: String, project: String, priority: String, assignee: String?) {
        var fields: [String: JSONValue] = ["title": .string(title), "body": .string(body), "project": .string(project), "priority": .string(priority)]
        if let id {
            fields["assigneeAgentId"] = .string(assignee ?? "")
            let payload = JSONValue.object(fields)
            queue(device, "PATCH", "/tasks/issues/\(id)", body: payload)
            if var snap = works[device] {
                Self.applyIssuePatch(to: &snap, issueId: id, patch: payload)
                works[device] = snap
            }
        } else {
            _ = createWorkItem(device, title: title, body: body, project: project, priority: priority, assignee: assignee)
        }
    }

    /// Starts an Agent on a task immediately. The device must be online.
    func dispatch(
        _ task: BoardTask,
        agentId: String,
        note: String,
        workingCopyId: String? = nil,
        selection: AutomationSelection? = nil,
        promptOverride: String? = nil,
        images: [JSONValue]? = nil,
        mode: String? = nil
    ) async throws {
        _ = images // Server resolves note attachments directly from the saved note.
        let command = UUID().uuidString.lowercased()
        let trimmedNote = note.trimmingCharacters(in: .whitespacesAndNewlines)
        let selectionJSON: JSONValue? = selection.flatMap { try? JSONDecoder().decode(JSONValue.self, from: JSONEncoder().encode($0)) }
        let basePrompt = (promptOverride?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
            ? promptOverride!
            : task.title
        var body: [String: JSONValue] = [
            "commandId": .string(command),
            "agentId": .string(agentId),
        ]
        if let mode, !mode.isEmpty { body["mode"] = .string(mode) }
        if !trimmedNote.isEmpty { body["note"] = .string(trimmedNote) }
        if let wc = workingCopyId, !wc.isEmpty { body["workingCopyId"] = .string(wc) }
        if let selectionJSON { body["selection"] = selectionJSON }
        if !canEditNotes(task.deviceId) { body["readOnly"] = .bool(true) }
        if task.record == "note", let noteId = task.noteId {
            await flushAndSyncNote(task.deviceId, noteId)
            let saved = await reloadNote(task.deviceId, noteId)
            body["noteId"] = .string(noteId)
            body["version"] = .string(saved?.version ?? "")
            body["title"] = .string(String(task.title.prefix(80)))
            body["text"] = .string(basePrompt)
        }
        try await perform(task.deviceId, "POST", "/tasks/issues/\(task.taskId)/dispatch", body: JSONValue.object(body))
        recordRecentDispatch(device: task.deviceId, agentId: agentId, sourceId: task.sourceId)
    }

    // MARK: Automations

    var plans: [(device: String, plan: Automation)] {
        devices.flatMap { device in (automations[device.id]?.automations ?? []).map { (device.id, $0) } }
    }

    var runs: [(device: String, run: AutomationRun)] {
        let hostCount = devices.count
        if let hit = sortedRunsCache, hit.rev == automationsRevision, hit.hostCount == hostCount {
            return hit.runs
        }
        let sorted: [(device: String, run: AutomationRun)] = devices
            .flatMap { device in (automations[device.id]?.runs ?? []).map { (device: device.id, run: $0) } }
            .sorted { $0.run.createdAt > $1.run.createdAt }
        sortedRunsCache = (automationsRevision, hostCount, sorted)
        return sorted
    }

    func setPlanEnabled(_ device: String, _ plan: Automation, _ enabled: Bool) async throws {
        try await perform(device, "PATCH", "/tasks/automations/\(plan.id)", body: JSONValue.object(["enabled": .bool(enabled)]))
        mutateAutomations(device) { snap in
            if let index = snap.automations.firstIndex(where: { $0.id == plan.id }) {
                snap.automations[index].enabled = enabled
            }
        }
    }

    func setPlanMemoryEnabled(_ device: String, _ plan: Automation, _ enabled: Bool) async throws {
        try await perform(device, "PATCH", "/tasks/automations/\(plan.id)", body: JSONValue.object(["memoryEnabled": .bool(enabled)]))
        mutateAutomations(device) { snap in
            if let index = snap.automations.firstIndex(where: { $0.id == plan.id }) {
                snap.automations[index].memoryEnabled = enabled
            }
        }
    }

    func fetchAutomationMemory(_ device: String, _ planId: String) async throws -> AutomationMemory {
        try await perform(device, "GET", "/tasks/automations/\(planId)/memory", as: AutomationMemory.self)
    }

    func saveAutomationMemory(_ device: String, _ planId: String, content: String) async throws -> AutomationMemory {
        try await perform(
            device,
            "PUT",
            "/tasks/automations/\(planId)/memory",
            body: AutomationMemoryUpdate(content: content),
            as: AutomationMemory.self
        )
    }

    func runNow(_ device: String, _ plan: Automation, target: String? = nil) async throws {
        var body: [String: JSONValue] = ["commandId": .string(UUID().uuidString.lowercased())]
        if let target { body["targetId"] = .string(target) }
        try await perform(device, "POST", "/tasks/automations/\(plan.id)/run", body: JSONValue.object(body))
    }

    @discardableResult
    func savePlan(_ device: String, id: String?, _ input: AutomationInput) async throws -> Automation {
        let saved: Automation = try await perform(device, id == nil ? "POST" : "PUT", "/tasks/automations" + (id.map { "/\($0)" } ?? ""), body: input, as: Automation.self)
        mutateAutomations(device) { snap in
            if let index = snap.automations.firstIndex(where: { $0.id == saved.id }) {
                snap.automations[index] = saved
            } else {
                snap.automations.insert(saved, at: 0)
            }
        }
        return saved
    }

    func archivePlan(_ device: String, _ plan: Automation) async throws {
        try await perform(device, "DELETE", "/tasks/automations/\(plan.id)")
        mutateAutomations(device) { snap in
            snap.automations.removeAll { $0.id == plan.id }
        }
    }

    func restoreReminder(_ device: String, _ run: AutomationRun, revision: String) async throws {
        try await perform(device, "PATCH", "/tasks/automation-runs/\(run.id)", body: ["restoreRevision": revision])
        _ = await refreshAutomations(device)
        await loadPlanHistory(device, run.automationId)
    }

    func markRunDone(_ device: String, _ run: AutomationRun) {
        setAutomationRunDone(device, run, done: true)
    }

    private func donePayload(_ run: AutomationRun, done: Bool) -> JSONValue {
        var body: [String: JSONValue] = ["done": .bool(done)]
        if let sequence = run.execution?.resultSequence {
            body["resultSequence"] = .int(sequence)
        }
        return .object(body)
    }

    func setAutomationRunDone(_ device: String, _ run: AutomationRun, done: Bool) {
        queue(device, "PATCH", "/tasks/automation-runs/\(run.id)", body: donePayload(run, done: done))
        reprojectAutomations(for: device)
        reprojectWorks(for: device)
        applyAutomationRunDoneToPlanHistory(device: device, runId: run.id, automationId: run.automationId, done: done)
    }

    func setAutomationRunSnoozedUntil(_ device: String, _ run: AutomationRun, untilMs: Int64) {
        let clamped = max(0, untilMs)
        queue(device, "PATCH", "/tasks/automation-runs/\(run.id)", body: .object(["snoozedUntil": .int(clamped)]))
        reprojectAutomations(for: device)
        reprojectWorks(for: device)
    }

    func batchSetAutomationRunsSnoozedUntil(_ entries: [(device: String, run: AutomationRun)], untilMs: Int64) {
        guard !entries.isEmpty else { return }
        let clamped = max(0, untilMs)
        let byDevice = Dictionary(grouping: entries, by: \.device)
        for (device, list) in byDevice {
            let ids = Array(Set(list.map(\.run.id)))
            if ids.count == 1, let onlyId = ids.first {
                queue(device, "PATCH", "/tasks/automation-runs/\(onlyId)", body: .object([
                    "snoozedUntil": .int(clamped),
                ]))
            } else {
                queue(device, "POST", "/tasks/automation-runs/batch", body: .object([
                    "ids": .array(ids.map { .string($0) }),
                    "snoozedUntil": .int(clamped),
                ]))
            }
            reprojectAutomations(for: device)
            reprojectWorks(for: device)
        }
    }

    func setAutomationRunsDone(
        _ entries: [(device: String, run: AutomationRun)],
        done: Bool,
        acceptLinkedIssues: Bool = false,
        dismissLinkedIssues: Bool = false
    ) {
        guard !entries.isEmpty else { return }
        let byDevice = Dictionary(grouping: entries, by: \.device)
        for (device, list) in byDevice {
            var seenIds: Set<String> = []
            let deduped = list.filter { seenIds.insert($0.run.id).inserted }
            let ids = deduped.map(\.run.id)
            let hasPendingLinked = done && deduped.contains { hasPendingRunWorkItems(device, $0.run) }
            let effectiveAccept = acceptLinkedIssues && hasPendingLinked
            let effectiveDismiss = dismissLinkedIssues && hasPendingLinked
            if effectiveAccept || effectiveDismiss || ids.count > 1 {
                var payload: [String: JSONValue] = [
                    "ids": .array(ids.map { .string($0) }),
                    "done": .bool(done),
                ]
                var sequences: [String: JSONValue] = [:]
                for entry in deduped {
                    if let seq = entry.run.execution?.resultSequence { sequences[entry.run.id] = .int(seq) }
                }
                if !sequences.isEmpty { payload["resultSequences"] = .object(sequences) }
                if effectiveAccept { payload["acceptLinkedIssues"] = .bool(true) }
                if effectiveDismiss { payload["dismissLinkedIssues"] = .bool(true) }
                queue(device, "POST", "/tasks/automation-runs/batch", body: .object(payload))
            } else if let first = deduped.first {
                queue(device, "PATCH", "/tasks/automation-runs/\(first.run.id)", body: donePayload(first.run, done: done))
            }
            for entry in deduped {
                applyAutomationRunDoneToPlanHistory(device: entry.device, runId: entry.run.id, automationId: entry.run.automationId, done: done)
            }
            if done && (effectiveAccept || effectiveDismiss) {
                let linkedIds = deduped.flatMap { $0.run.workItemIds ?? [] }
                if !linkedIds.isEmpty, var rawWorks = serverWorks[device] ?? works[device] {
                    var changed = false
                    for linkedId in linkedIds {
                        if let idx = rawWorks.issues.firstIndex(where: { $0.id == linkedId && $0.status == "triage" && $0.archived != true && !$0.done }) {
                            if effectiveAccept {
                                rawWorks.issues[idx].status = "todo"
                                rawWorks.issues[idx].boardStatus = "todo"
                                rawWorks.issues[idx].snoozedUntil = 0
                            } else if effectiveDismiss {
                                rawWorks.issues[idx].archived = true
                                rawWorks.issues[idx].snoozedUntil = 0
                            }
                            changed = true
                        }
                    }
                    if changed {
                        commitWorks(rawWorks, for: device, persist: true)
                    }
                }
            }
            reprojectAutomations(for: device)
            reprojectWorks(for: device)
        }
    }

    private func applyAutomationRunSnoozeOnServerSnapshot(device: String, runId: String, untilMs: Int64) {
        if var rawAuto = serverAutomations[device] ?? automations[device],
           let idx = rawAuto.runs.firstIndex(where: { $0.id == runId }) {
            rawAuto.runs[idx].snoozedUntil = untilMs > 0 ? untilMs : nil
            commitAutomations(rawAuto, for: device, persist: true)
        } else {
            reprojectAutomations(for: device)
        }
        if var rawWorks = serverWorks[device] ?? works[device],
           let idx = rawWorks.issues.firstIndex(where: { $0.id == runId && $0.sourceKind == "automation" }) {
            rawWorks.issues[idx].snoozedUntil = untilMs > 0 ? untilMs : 0
            commitWorks(rawWorks, for: device, persist: true)
        } else {
            reprojectWorks(for: device)
        }
    }

    private func applyAutomationRunDoneToPlanHistory(device: String, runId: String, automationId: String?, done: Bool) {
        if let automationId, !automationId.isEmpty {
            let hKey = Self.key(device, automationId)
            if let idx = planHistory[hKey]?.firstIndex(where: { $0.id == runId }) {
                planHistory[hKey]?[idx].done = done
                if planHistory[hKey]?[idx].execution != nil {
                    planHistory[hKey]?[idx].execution?.done = done
                }
            }
            return
        }
        let prefix = "\(device)|"
        for key in planHistory.keys where key.hasPrefix(prefix) {
            if let idx = planHistory[key]?.firstIndex(where: { $0.id == runId }) {
                planHistory[key]?[idx].done = done
                if planHistory[key]?[idx].execution != nil {
                    planHistory[key]?[idx].execution?.done = done
                }
            }
        }
    }

    private func applyAutomationRunDoneOnServerSnapshot(device: String, runId: String, done: Bool) {
        var matchedExecRunId: String?
        if var rawAuto = serverAutomations[device] ?? automations[device] {
            var changed = false
            if let idx = rawAuto.runs.firstIndex(where: { $0.id == runId }) {
                rawAuto.runs[idx].done = done
                if rawAuto.runs[idx].execution != nil {
                    rawAuto.runs[idx].execution?.done = done
                    matchedExecRunId = rawAuto.runs[idx].execution?.runId
                }
                changed = true
            }
            if let execRunId = matchedExecRunId, !execRunId.isEmpty {
                for pIdx in rawAuto.automations.indices {
                    guard var recent = rawAuto.automations[pIdx].recentRuns else { continue }
                    var recentChanged = false
                    for rIdx in recent.indices where recent[rIdx].runId == execRunId {
                        recent[rIdx].done = done
                        recentChanged = true
                    }
                    if recentChanged {
                        rawAuto.automations[pIdx].recentRuns = recent
                        changed = true
                    }
                }
            }
            if changed {
                commitAutomations(rawAuto, for: device, persist: true)
            } else {
                reprojectAutomations(for: device)
            }
        }
        if var rawWorks = serverWorks[device] ?? works[device],
           let idx = rawWorks.issues.firstIndex(where: { $0.id == runId }) {
            rawWorks.issues[idx].done = done
            rawWorks.issues[idx].execution?.done = done
            rawWorks.issues[idx].boardStatus = done ? "done" : nil
            commitWorks(rawWorks, for: device, persist: true)
        } else {
            reprojectWorks(for: device)
        }
        let effectivePlanHistoryDone = pendingAutomationRunDoneOverrides(for: device)[runId] ?? done
        applyAutomationRunDoneToPlanHistory(device: device, runId: runId, automationId: nil, done: effectivePlanHistoryDone)
    }

    func loadRunRequests(deviceId: String, runId: String, force: Bool = false) async {
        guard !runId.isEmpty, isOnline(deviceId) else { return }
        let key = Self.key(deviceId, runId)
        if !force, runRequestsByKey[key] != nil { return }
        guard !inFlightRunRequestKeys.contains(key) else { return }
        inFlightRunRequestKeys.insert(key)
        defer { inFlightRunRequestKeys.remove(key) }
        let path = "/api/nodes/\(deviceId)/runs/\(store.urlEncode(runId))/requests"
        guard let requests: [PeerHistory.Request] = try? await bridge.request("GET", path: path) else {
            return
        }
        let pending = requests.map(\.record).filter { $0.status == "pending" }
        if pending.isEmpty {
            if runRequestsByKey[key] != nil {
                runRequestsByKey.removeValue(forKey: key)
            }
        } else if runRequestsByKey[key] != pending {
            runRequestsByKey[key] = pending
        }
    }

    func syncWaitingAutomationRequests(for deviceId: String) async {
        guard isOnline(deviceId), let runs = automations[deviceId]?.runs else { return }
        let waitingRunIds = Set(
            runs.compactMap { run -> String? in
                guard run.status == "waiting_user", let rid = run.execution?.runId, !rid.isEmpty else { return nil }
                return rid
            }
        )
        let activeRunIds = Set(
            runs.compactMap { run -> String? in
                guard ["waiting_user", "running", "starting", "queued", "paused"].contains(run.status),
                      let rid = run.execution?.runId, !rid.isEmpty else { return nil }
                return rid
            }
        )
        let prefix = "\(deviceId)|"
        for key in Array(runRequestsByKey.keys) where key.hasPrefix(prefix) {
            let rid = String(key.dropFirst(prefix.count))
            if !activeRunIds.contains(rid) {
                runRequestsByKey.removeValue(forKey: key)
            }
        }
        for rid in waitingRunIds {
            await loadRunRequests(deviceId: deviceId, runId: rid, force: true)
        }
    }

    func answerAutomationRequest(
        deviceId: String,
        run: AutomationRun,
        request: ArchiveRecord,
        answer: RequestAnswer?,
        allowRun: Bool
    ) async throws {
        guard let chatId = request.chatId ?? run.execution?.chatId, !chatId.isEmpty else {
            throw LeverCoreError.message(L("无法定位该审批所属会话", "Unable to locate the session for this approval"))
        }
        try await store.answerRequest(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: false,
            request: request,
            answer: answer,
            allowRun: allowRun
        )
        if let rid = request.runId ?? run.execution?.runId, !rid.isEmpty {
            let key = Self.key(deviceId, rid)
            if allowRun {
                runRequestsByKey.removeValue(forKey: key)
            } else if var list = runRequestsByKey[key] {
                list.removeAll { $0.id == request.id }
                if list.isEmpty {
                    runRequestsByKey.removeValue(forKey: key)
                } else {
                    runRequestsByKey[key] = list
                }
            }
        }
        scheduleCoalescedRefresh(delayMs: 250)
    }

    func cancelAutomationRequestTimeout(deviceId: String, run: AutomationRun, requestId: String) async {
        guard let chatId = run.execution?.chatId, !chatId.isEmpty else { return }
        try? await store.cancelRequestTimeout(
            deviceId: deviceId,
            chatId: chatId,
            isPrivate: false,
            requestId: requestId
        )
    }

    func controlAutomationRun(deviceId: String, run: AutomationRun, action: AutomationRunControlAction) async throws {
        guard let ex = run.execution else {
            throw LeverCoreError.message(L("该运行尚未创建执行会话", "No execution session has been created for this run yet"))
        }
        switch action {
        case .pause:
            try await store.pauseRun(deviceId: deviceId, chatId: ex.chatId, isPrivate: false, runId: ex.runId)
        case .resume:
            try await store.resumeRun(deviceId: deviceId, chatId: ex.chatId, isPrivate: false, runId: ex.runId)
        case .stop:
            try await store.stopRun(deviceId: deviceId, chatId: ex.chatId, isPrivate: false, runId: ex.runId)
        case .cancelQueued:
            try await store.queueAction(
                deviceId: deviceId,
                chatId: ex.chatId,
                isPrivate: false,
                sessionId: ex.sessionId,
                runId: ex.runId,
                action: "remove"
            )
        case .retry:
            try await store.retryRun(deviceId: deviceId, chatId: ex.chatId, isPrivate: false, runId: ex.runId)
        }
        scheduleCoalescedRefresh(delayMs: 300)
    }

    // MARK: - Desktop-Aligned Inbox, Queue Telemetry & Automation Intelligence

    func allDayTime(for device: String) -> String {
        works[device]?.reminderSettings.allDayReminderTime ?? "09:00"
    }

    func pendingRequest(deviceId: String, runId: String?) -> ArchiveRecord? {
        guard let runId, !runId.isEmpty else { return nil }
        let version = store.dataVersion
        let attentionVer = store.attentionStateVersion
        let reqRev = runRequestsRevision
        let map: [String: ArchiveRecord]
        if let hit = pendingRequestCache,
           hit.dataVersion == version,
           hit.attentionVersion == attentionVer,
           hit.reqRev == reqRev {
            map = hit.map
        } else {
            var resolvedIDs = Set<String>()
            var chatPendingRequests: [(devId: String, runId: String, rec: ArchiveRecord)] = []
            for (chatKey, records) in store.chatRecordsByKey {
                guard let pipeIdx = chatKey.firstIndex(of: "|") else { continue }
                let devId = String(chatKey[..<pipeIdx])
                for rec in records where rec.kind == "request" {
                    if rec.status == "pending" {
                        if let rid = rec.runId, !rid.isEmpty {
                            chatPendingRequests.append((devId, rid, rec))
                        }
                    } else {
                        resolvedIDs.insert("\(devId)|\(rec.id)")
                    }
                }
            }
            var built: [String: ArchiveRecord] = [:]
            for (key, records) in runRequestsByKey {
                guard let pipeIdx = key.firstIndex(of: "|") else { continue }
                let devId = String(key[..<pipeIdx])
                if let pending = records.first(where: { $0.status == "pending" && !resolvedIDs.contains("\(devId)|\($0.id)") }) {
                    built[key] = pending
                }
            }
            for device in store.hostDevices {
                for rec in store.overviewRequestsByDevice[device.id] ?? [] where rec.kind == "request" && rec.status == "pending" {
                    if let rid = rec.runId, !rid.isEmpty, !resolvedIDs.contains("\(device.id)|\(rec.id)") {
                        built["\(device.id)|\(rid)"] = rec
                    }
                }
            }
            for item in chatPendingRequests {
                built["\(item.devId)|\(item.runId)"] = item.rec
            }
            pendingRequestCache = (version, attentionVer, reqRev, built)
            map = built
        }
        return map["\(deviceId)|\(runId)"]
    }

    func hasPendingRequest(deviceId: String, execution: TaskExecution?) -> Bool {
        if pendingRequest(deviceId: deviceId, runId: execution?.runId) != nil {
            return true
        }
        return execution?.status == "waiting_user"
    }

    private func liveSessionProgress(
        deviceId: String,
        sessionId: String?,
        execution: TaskExecution?,
        overlay precomputedOverlay: [String: (status: String, pending: Int)]? = nil
    ) -> (isActive: Bool, isCleared: Bool, isRead: Bool, isExplicitlyRead: Bool) {
        let serverRead = execution?.sessionRead == true
        let serverCleared = execution?.sessionCleared == true
        guard let sessionId, !sessionId.isEmpty else {
            return (false, serverCleared, serverRead, serverRead)
        }
        let overlay = precomputedOverlay ?? store.activeSessionOverlay(for: deviceId)
        let activeStatus = overlay[sessionId]?.status
        let isActive = Self.isActiveRunStatus(activeStatus) || activeStatus == "waiting_user"
        guard let sess = store.sessionRecord(deviceId: deviceId, sessionId: sessionId) else {
            return (isActive, serverCleared, serverRead, serverRead)
        }
        let isPinned = store.isTopicPinned(deviceId: deviceId, session: sess)
        let unreadSeq = sess.unreadSequence ?? 0
        let effectiveCleared = store.effectiveClearedCursor(deviceId: deviceId, session: sess)
        let hasLocalCleared = store.hasPendingClearOverride(deviceId: deviceId, sessionId: sessionId)
        let isCleared = !isPinned && ((effectiveCleared > 0 && unreadSeq <= effectiveCleared) || (!hasLocalCleared && serverCleared))
        let effectiveRead = store.effectiveReadCursor(deviceId: deviceId, session: sess)
        let isExplicitlyRead = (effectiveRead > 0 && effectiveRead >= unreadSeq) || (unreadSeq == 0 && serverRead)
        let isRead = unreadSeq == 0 || effectiveRead >= unreadSeq || serverRead
        return (isActive, isCleared, isRead, isExplicitlyRead)
    }

    func inboxReason(
        for task: BoardTask,
        now: Date = .now,
        activeOverlay: [String: (status: String, pending: Int)]? = nil
    ) -> InboxReason? {
        guard task.status != .closed && task.status != .done else { return nil }
        if let runId = task.execution?.runId, pendingRequest(deviceId: task.deviceId, runId: runId) != nil {
            return .request
        }
        if task.execution?.status == "waiting_user" {
            return .request
        }
        if task.isTaskSnoozed(now: now) {
            return nil
        }
        if task.status == .attention {
            if (task.execution?.replyCount ?? 0) > 0 && task.execution?.status == "completed" {
                return nil
            }
            return .attention
        }
        let nowMs = Int64(now.timeIntervalSince1970 * 1000)
        if let dueAt = task.dueAt, dueAt > 0, dueAt <= nowMs + 24 * 60 * 60 * 1000 {
            return .deadline
        }
        if task.isTaskSnoozeEnded(now: now) {
            return .snoozed
        }
        if task.status == .review {
            if (task.execution?.replyCount ?? 0) > 0 && task.execution?.status == "completed" {
                return nil
            }
            if task.record == "automation",
               task.execution?.status == "completed" {
                if task.execution?.reportState == "read" { return nil }
                let state = task.execution?.notificationState
                let legacySilent = state == nil
                    ? task.automationId.flatMap { plan(task.deviceId, $0) }.map { notifyPolicy(of: $0) == "silent" } ?? false
                    : false
                if state == "quiet" || state == "handled" || legacySilent {
                    return nil
                }
            }
            return .review
        }
        if task.status == .unconfirmed {
            return .unconfirmed
        }
        return nil
    }

    func sortedSnoozedTasks(_ list: [BoardTask], now: Date = .now) -> [BoardTask] {
        list.filter { $0.isTaskSnoozed(now: now) }
            .sorted { ($0.taskSnoozedUntil ?? 0) < ($1.taskSnoozedUntil ?? 0) }
    }

    func sortedInboxTasks(_ list: [BoardTask], now: Date = .now) -> [(task: BoardTask, reason: InboxReason)] {
        let pairs: [(task: BoardTask, reason: InboxReason)] = list.compactMap { task in
            guard let reason = inboxReason(for: task, now: now) else { return nil }
            return (task, reason)
        }
        return pairs.sorted { lhs, rhs in
            if lhs.reason.rank != rhs.reason.rank { return lhs.reason.rank < rhs.reason.rank }
            let dueA = lhs.task.dueAt ?? 0
            let dueB = rhs.task.dueAt ?? 0
            if dueA > 0 && dueB > 0 && dueA != dueB { return dueA < dueB }
            if dueA > 0 && dueB == 0 { return true }
            if dueB > 0 && dueA == 0 { return false }
            let pA = Self.priorityRank(lhs.task.priority)
            let pB = Self.priorityRank(rhs.task.priority)
            if pA != pB { return pA < pB }
            return (lhs.task.execution?.activityAt ?? "") > (rhs.task.execution?.activityAt ?? "")
        }
    }

    static func priorityRank(_ p: String) -> Int {
        switch p {
        case "urgent": 0
        case "high": 1
        case "medium": 2
        case "low": 3
        default: 4
        }
    }

    // MARK: Structured Projects (Unified with Agents Scope), Organization (Pin / Custom Sort), & Decision Audit Actions

    private static func decodeOrganization(from body: JSONValue) -> WorksOrganizationSettings {
        let cleanList: (String) -> [String]? = { key in
            guard let arr = body[key]?.array else { return nil }
            var seen = Set<String>()
            var out: [String] = []
            for entry in arr {
                guard let raw = entry.string else { continue }
                let id = raw.trimmingCharacters(in: .whitespacesAndNewlines)
                if !id.isEmpty, seen.insert(id).inserted {
                    out.append(id)
                }
            }
            return out.isEmpty ? nil : out
        }
        return WorksOrganizationSettings(
            pinnedProjectIds: cleanList("pinnedProjectIds"),
            projectOrder: cleanList("projectOrder"),
            pinnedNoteIds: cleanList("pinnedNoteIds"),
            noteOrder: cleanList("noteOrder")
        )
    }

    private static func encodeOrganization(_ org: WorksOrganizationSettings) -> JSONValue {
        var obj: [String: JSONValue] = [:]
        if let v = org.pinnedProjectIds, !v.isEmpty { obj["pinnedProjectIds"] = .array(v.map { .string($0) }) }
        if let v = org.projectOrder, !v.isEmpty { obj["projectOrder"] = .array(v.map { .string($0) }) }
        if let v = org.pinnedNoteIds, !v.isEmpty { obj["pinnedNoteIds"] = .array(v.map { .string($0) }) }
        if let v = org.noteOrder, !v.isEmpty { obj["noteOrder"] = .array(v.map { .string($0) }) }
        return .object(obj)
    }

    private func loadLocalOrganizationFallback(for device: String) -> WorksOrganizationSettings? {
        if let cached = localWorksOrgFallback[device] {
            return cached.isEmpty ? nil : cached
        }
        return nil
    }

    private func saveLocalOrganizationFallback(_ org: WorksOrganizationSettings, for device: String) {
        if org.isEmpty {
            localWorksOrgFallback.removeValue(forKey: device)
        } else {
            localWorksOrgFallback[device] = org
        }
        db.saveKV(localWorksOrgFallback, forKey: "works-org-fallback")
    }

    func organization(for device: String) -> WorksOrganizationSettings {
        if let snapOrg = works[device]?.organization {
            return snapOrg
        }
        return loadLocalOrganizationFallback(for: device) ?? WorksOrganizationSettings()
    }

    func isProjectPinned(_ device: String, projectId: String) -> Bool {
        organization(for: device).effectivePinnedProjectIds.contains(projectId)
    }

    func projectPinRank(_ device: String, projectId: String) -> Int? {
        organization(for: device).effectivePinnedProjectIds.firstIndex(of: projectId)
    }

    func projectOrderRank(_ device: String, projectId: String) -> Int? {
        organization(for: device).effectiveProjectOrder.firstIndex(of: projectId)
    }

    func hasCustomProjectOrder(for devices: [String]) -> Bool {
        devices.contains { !organization(for: $0).effectiveProjectOrder.isEmpty }
    }

    func isNotePinned(_ device: String, noteId: String) -> Bool {
        organization(for: device).effectivePinnedNoteIds.contains(noteId)
    }

    func notePinRank(_ device: String, noteId: String) -> Int? {
        organization(for: device).effectivePinnedNoteIds.firstIndex(of: noteId)
    }

    func noteOrderRank(_ device: String, noteId: String) -> Int? {
        organization(for: device).effectiveNoteOrder.firstIndex(of: noteId)
    }

    func hasCustomNoteOrder(for devices: [String]) -> Bool {
        devices.contains { !organization(for: $0).effectiveNoteOrder.isEmpty }
    }

    func isBookmarkNote(_ device: String, noteId: String) -> Bool {
        works[device]?.bookmarkNoteId == noteId
    }

    func isDraftNote(_ device: String, noteId: String) -> Bool {
        works[device]?.draftNoteId == noteId
    }

    private func persistOrganization(_ next: WorksOrganizationSettings, for device: String) {
        saveLocalOrganizationFallback(next, for: device)
        if var snap = works[device] {
            snap.organization = next
            works[device] = snap
        }
        if canEditWorks(device) {
            queue(device, "PUT", "/tasks/organization", body: Self.encodeOrganization(next))
        }
    }

    private static func mergeSubsequenceOrder(
        base: [String],
        visibleIds: [String],
        reorderedVisible: [String]
    ) -> [String] {
        let visibleSet = Set(visibleIds)
        var full: [String] = []
        var seen = Set<String>()
        for id in visibleIds where seen.insert(id).inserted {
            full.append(id)
        }
        for id in base where seen.insert(id).inserted {
            full.append(id)
        }
        var cursor = 0
        return full.map { id in
            if visibleSet.contains(id), cursor < reorderedVisible.count {
                defer { cursor += 1 }
                return reorderedVisible[cursor]
            }
            return id
        }
    }

    func togglePinProject(_ device: String, projectId: String) {
        let clean = projectId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        Haptics.light()
        var org = organization(for: device)
        var pinned = org.effectivePinnedProjectIds
        let wasPinned = pinned.contains(clean)
        if wasPinned {
            pinned.removeAll { $0 == clean }
        } else {
            pinned.insert(clean, at: 0)
        }
        org.pinnedProjectIds = pinned.isEmpty ? nil : pinned
        persistOrganization(org, for: device)
        store.showBanner(wasPinned ? L("已取消项目置顶", "Project unpinned") : L("已置顶项目", "Project pinned"))
    }

    func moveProjectToTop(_ device: String, projectId: String, currentUnpinnedIds: [String]) {
        let clean = projectId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        Haptics.light()
        var org = organization(for: device)
        if org.effectivePinnedProjectIds.contains(clean) {
            var pinned = org.effectivePinnedProjectIds
            pinned.removeAll { $0 == clean }
            pinned.insert(clean, at: 0)
            org.pinnedProjectIds = pinned
        } else {
            var base = currentUnpinnedIds
            for existing in org.effectiveProjectOrder where !base.contains(existing) {
                base.append(existing)
            }
            base.removeAll { $0 == clean }
            base.insert(clean, at: 0)
            org.projectOrder = base.isEmpty ? nil : base
        }
        persistOrganization(org, for: device)
        store.showBanner(L("已移至顶部", "Moved to top"))
    }

    func reorderPinnedProjects(_ device: String, visibleIds: [String], fromOffsets: IndexSet, toOffset: Int) {
        guard !visibleIds.isEmpty else { return }
        var reordered = visibleIds
        reordered.move(fromOffsets: fromOffsets, toOffset: toOffset)
        guard reordered != visibleIds else { return }
        var org = organization(for: device)
        let merged = Self.mergeSubsequenceOrder(
            base: org.effectivePinnedProjectIds,
            visibleIds: visibleIds,
            reorderedVisible: reordered
        )
        org.pinnedProjectIds = merged.isEmpty ? nil : merged
        persistOrganization(org, for: device)
    }

    func reorderUnpinnedProjects(_ device: String, visibleIds: [String], fromOffsets: IndexSet, toOffset: Int) {
        guard !visibleIds.isEmpty else { return }
        var reordered = visibleIds
        reordered.move(fromOffsets: fromOffsets, toOffset: toOffset)
        guard reordered != visibleIds else { return }
        var org = organization(for: device)
        let merged = Self.mergeSubsequenceOrder(
            base: org.effectiveProjectOrder,
            visibleIds: visibleIds,
            reorderedVisible: reordered
        )
        org.projectOrder = merged.isEmpty ? nil : merged
        persistOrganization(org, for: device)
    }

    func resetProjectOrder(for devices: [String]) {
        Haptics.light()
        for dev in devices {
            var org = organization(for: dev)
            guard !org.effectiveProjectOrder.isEmpty else { continue }
            org.projectOrder = nil
            persistOrganization(org, for: dev)
        }
        store.showBanner(L("已恢复默认项目排序", "Project order reset"))
    }

    func togglePinNote(_ device: String, noteId: String) {
        let clean = noteId.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !clean.isEmpty else { return }
        Haptics.light()
        var org = organization(for: device)
        var pinned = org.effectivePinnedNoteIds
        let wasPinned = pinned.contains(clean)
        if wasPinned {
            pinned.removeAll { $0 == clean }
        } else {
            pinned.insert(clean, at: 0)
        }
        org.pinnedNoteIds = pinned.isEmpty ? nil : pinned
        persistOrganization(org, for: device)
        store.showBanner(wasPinned ? L("已取消置顶", "Note unpinned") : L("已置顶笔记", "Note pinned"))
    }

    func reorderPinnedNotes(_ device: String, visibleIds: [String], fromOffsets: IndexSet, toOffset: Int) {
        guard !visibleIds.isEmpty else { return }
        var reordered = visibleIds
        reordered.move(fromOffsets: fromOffsets, toOffset: toOffset)
        guard reordered != visibleIds else { return }
        var org = organization(for: device)
        let merged = Self.mergeSubsequenceOrder(
            base: org.effectivePinnedNoteIds,
            visibleIds: visibleIds,
            reorderedVisible: reordered
        )
        org.pinnedNoteIds = merged.isEmpty ? nil : merged
        persistOrganization(org, for: device)
    }

    func reorderUnpinnedNotes(_ device: String, visibleIds: [String], fromOffsets: IndexSet, toOffset: Int) {
        guard !visibleIds.isEmpty else { return }
        var reordered = visibleIds
        reordered.move(fromOffsets: fromOffsets, toOffset: toOffset)
        guard reordered != visibleIds else { return }
        var org = organization(for: device)
        let merged = Self.mergeSubsequenceOrder(
            base: org.effectiveNoteOrder,
            visibleIds: visibleIds,
            reorderedVisible: reordered
        )
        org.noteOrder = merged.isEmpty ? nil : merged
        persistOrganization(org, for: device)
    }

    func resetNoteOrder(for devices: [String]) {
        Haptics.light()
        for dev in devices {
            var org = organization(for: dev)
            guard !org.effectiveNoteOrder.isEmpty else { continue }
            org.noteOrder = nil
            persistOrganization(org, for: dev)
        }
        store.showBanner(L("已恢复默认笔记排序", "Note order reset"))
    }

    func setBookmarkNote(_ device: String, noteId: String) {
        guard canEditNotes(device) else {
            store.showBanner(L("当前设备为只读权限，无法修改默认收藏笔记", "This device is read-only; cannot update default bookmark note"))
            return
        }
        Haptics.light()
        let clean = noteId.trimmingCharacters(in: .whitespacesAndNewlines)
        if var snap = works[device] {
            snap.bookmarkNoteId = clean.isEmpty ? nil : clean
            works[device] = snap
        }
        let body: JSONValue = clean.isEmpty ? .object([:]) : .object(["noteId": .string(clean)])
        queue(device, "PUT", "/tasks/notes/bookmark", body: body)
        store.showBanner(
            clean.isEmpty
                ? L("已取消默认收藏笔记", "Cleared default bookmark note")
                : L("已设为默认收藏笔记", "Set as default bookmark note")
        )
    }

    func setDraftNote(_ device: String, noteId: String, showBanner: Bool = true) {
        guard canEditNotes(device) else {
            if showBanner {
                store.showBanner(L("当前设备为只读权限，无法修改默认草稿笔记", "This device is read-only; cannot update default draft note"))
            }
            return
        }
        Haptics.light()
        let clean = noteId.trimmingCharacters(in: .whitespacesAndNewlines)
        if var snap = works[device] {
            snap.draftNoteId = clean.isEmpty ? nil : clean
            works[device] = snap
        }
        let body: JSONValue = clean.isEmpty ? .object([:]) : .object(["noteId": .string(clean)])
        queue(device, "PUT", "/tasks/notes/draft", body: body)
        if showBanner {
            store.showBanner(
                clean.isEmpty
                    ? L("已取消默认草稿笔记", "Cleared default draft note")
                    : L("已设为默认草稿笔记", "Set as default draft note")
            )
        }
    }

    // MARK: - Composer Input Drafts (Backed by Default Draft Note)

    struct NoteInputDraftItem: Identifiable, Equatable {
        let id: String
        let index: Int
        let rawSection: String
        let bodyMarkdown: String
        let preview: String
        let searchText: String
        let sessionId: String?
        let sessionLabel: String?
        let agentId: String?
        let agentLabel: String?
        let timestampLabel: String?
    }

    func activeDraftNoteId(for device: String) -> String? {
        guard let id = works[device]?.draftNoteId?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty else {
            return nil
        }
        if let summary = works[device]?.notes.first(where: { $0.id == id }) {
            guard summary.state == "active", summary.conflict == nil else { return nil }
        }
        return id
    }

    func draftNoteMarkdown(for device: String) -> String? {
        guard let noteId = activeDraftNoteId(for: device) else { return nil }
        let key = Self.key(device, noteId)
        if let draft = drafts[key] { return draft.markdown }
        return notes[key]?.markdown
    }

    func loadDraftNoteIfNeeded(_ device: String) async {
        guard let noteId = activeDraftNoteId(for: device) else { return }
        let key = Self.key(device, noteId)
        if drafts[key] != nil || notes[key] != nil { return }
        _ = await note(device, noteId)
    }

    // The badge does not depend on session ranking. Read the live note first
    // so edits and changes of the default note still invalidate the view.
    func inputDraftCount(for device: String) -> Int {
        guard let markdown = draftNoteMarkdown(for: device), !markdown.isEmpty else { return 0 }
        if let hit = draftCountCache, hit.device == device, hit.markdown == markdown {
            return hit.count
        }
        let count = Self.parseInputDraftMarkdown(markdown).count
        draftCountCache = (device, markdown, count)
        return count
    }

    func parsedInputDrafts(
        for device: String,
        sessionId: String? = nil,
        agentId: String? = nil
    ) -> [NoteInputDraftItem] {
        guard let md = draftNoteMarkdown(for: device), !md.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else {
            return []
        }
        let items = Self.parseInputDraftMarkdown(md)
        guard !items.isEmpty else { return [] }
        let sessionAgentMap: [String: String] = Dictionary(
            uniqueKeysWithValues: store.mergedIndex(for: device)
                .filter { $0.kind == "session" && !($0.agentId ?? "").isEmpty }
                .map { ($0.id, $0.agentId ?? "") }
        )
        func rank(_ item: NoteInputDraftItem) -> Int {
            if let sessionId, !sessionId.isEmpty, item.sessionId == sessionId { return 0 }
            let itemAgent = item.agentId ?? item.sessionId.flatMap { sessionAgentMap[$0] }
            if let agentId, !agentId.isEmpty, itemAgent == agentId { return 1 }
            return 2
        }
        return items.sorted { lhs, rhs in
            let rl = rank(lhs), rr = rank(rhs)
            return rl != rr ? rl < rr : lhs.index < rhs.index
        }
    }

    @discardableResult
    func saveInputDraft(
        _ device: String,
        text: String,
        sessionId: String? = nil,
        sessionLabel: String? = nil,
        agentId: String? = nil,
        agentName: String? = nil
    ) async -> (noteId: String, title: String, rawSection: String)? {
        guard canEditNotes(device) else {
            store.showBanner(L("当前设备为只读权限，无法保存草稿到笔记", "This device is read-only; cannot save draft to Notes"))
            return nil
        }
        let cleaned = text.replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .trimmingCharacters(in: .whitespacesAndNewlines)
        guard !cleaned.isEmpty else { return nil }

        let escapedBody = cleaned
            .split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .map { line -> String in
                let trimmed = line.trimmingCharacters(in: .whitespaces)
                return trimmed == "---" ? "\\---" : String(line)
            }
            .joined(separator: "\n")

        let formatter = DateFormatter()
        formatter.dateFormat = "yyyy-MM-dd HH:mm"
        let ts = formatter.string(from: Date())
        let footer: String
        if let sid = sessionId?.trimmingCharacters(in: .whitespacesAndNewlines), !sid.isEmpty {
            let label = (sessionLabel?.trimmingCharacters(in: .whitespacesAndNewlines)).flatMap { $0.isEmpty ? nil : $0 } ?? L("对话", "Chat")
            let safeLabel = label.replacingOccurrences(of: "[", with: "(").replacingOccurrences(of: "]", with: ")")
            footer = "[@\(safeLabel)](lever-session:\(sid)) · \(ts)"
        } else if let aid = agentId?.trimmingCharacters(in: .whitespacesAndNewlines), !aid.isEmpty,
                  let aname = agentName?.trimmingCharacters(in: .whitespacesAndNewlines), !aname.isEmpty {
            let safeName = aname.replacingOccurrences(of: "[", with: "(").replacingOccurrences(of: "]", with: ")")
            footer = "[@\(safeName)](lever-agent:\(aid)) · \(ts)"
        } else {
            footer = ts
        }
        let section = "\(escapedBody)\n\n\(footer)"

        if let existingId = activeDraftNoteId(for: device) {
            let loaded = await note(device, existingId)
            let key = Self.key(device, existingId)
            let base = loaded ?? notes[key] ?? TaskNote(
                id: existingId,
                title: works[device]?.notes.first(where: { $0.id == existingId })?.title ?? L("输入草稿", "Drafts"),
                project: nil,
                state: "active",
                version: "",
                path: "",
                markdown: ""
            )
            let currentMd = (drafts[key]?.markdown ?? base.markdown).trimmingCharacters(in: .whitespacesAndNewlines)
            let nextMd = currentMd.isEmpty ? section : "\(section)\n\n---\n\n\(currentMd)"
            editNote(device, base: base, title: drafts[key]?.title ?? base.title, markdown: nextMd, immediate: true)
            return (existingId, drafts[key]?.title ?? base.title, section)
        }

        let defaultTitle = L("输入草稿", "Drafts")
        let created = createNote(device, title: defaultTitle)
        editNote(device, base: created, title: created.title, markdown: section, immediate: true)
        setDraftNote(device, noteId: created.id, showBanner: false)
        return (created.id, created.title, section)
    }

    @discardableResult
    func removeInputDraft(_ device: String, noteId: String, rawSection: String) async -> Bool {
        guard canEditNotes(device), !noteId.isEmpty else { return false }
        let loaded = await note(device, noteId)
        let key = Self.key(device, noteId)
        guard let base = loaded ?? notes[key] else { return false }
        let currentMd = drafts[key]?.markdown ?? base.markdown
        let sections = Self.splitTopLevelMarkdownSections(currentMd)
        let targetNorm = Self.normalizeDraftSection(rawSection)
        guard let idx = sections.firstIndex(where: { Self.normalizeDraftSection($0) == targetNorm }) else {
            return false
        }
        var nextSections = sections
        nextSections.remove(at: idx)
        let nextMd = nextSections.joined(separator: "\n\n---\n\n")
        editNote(device, base: base, title: drafts[key]?.title ?? base.title, markdown: nextMd, immediate: true)
        return true
    }

    private static func normalizeDraftSection(_ raw: String) -> String {
        raw.replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private static func splitTopLevelMarkdownSections(_ markdown: String) -> [String] {
        let lines = markdown
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")
            .split(omittingEmptySubsequences: false, whereSeparator: \.isNewline)
            .map(String.init)
        var sections: [String] = []
        var current: [String] = []
        var inFence = false
        var fenceMarker: Character = "`"
        var fenceLen = 0
        for line in lines {
            let trimmed = line.trimmingCharacters(in: .whitespaces)
            if !inFence {
                if trimmed.hasPrefix("```") || trimmed.hasPrefix("~~~") {
                    let ch = trimmed.first!
                    let count = trimmed.prefix { $0 == ch }.count
                    if count >= 3 {
                        inFence = true
                        fenceMarker = ch
                        fenceLen = count
                    }
                } else if trimmed == "---" || trimmed == "***" || trimmed == "___" {
                    let joined = current.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
                    if !joined.isEmpty { sections.append(joined) }
                    current = []
                    continue
                }
            } else {
                if trimmed.count >= fenceLen && trimmed.allSatisfy({ $0 == fenceMarker }) {
                    inFence = false
                }
            }
            current.append(line)
        }
        let trailing = current.joined(separator: "\n").trimmingCharacters(in: .whitespacesAndNewlines)
        if !trailing.isEmpty { sections.append(trailing) }
        return sections
    }

    private static func parseInputDraftMarkdown(_ markdown: String) -> [NoteInputDraftItem] {
        let sessionRegex = try? NSRegularExpression(pattern: #"^\[@?([^\]]*)\]\(lever-session:([^)\s?]+)[^)]*\)\s*·\s*(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)$"#)
        let agentRegex = try? NSRegularExpression(pattern: #"^\[@?([^\]]*)\]\(lever-agent:([^)\s]+)\)\s*·\s*(\d{4}-\d{2}-\d{2}(?:\s+\d{2}:\d{2})?)$"#)
        let timeOnlyRegex = try? NSRegularExpression(pattern: #"^(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2})$"#)

        let sections = splitTopLevelMarkdownSections(markdown)
        var out: [NoteInputDraftItem] = []
        for (idx, section) in sections.enumerated() {
            var lines = section.split(omittingEmptySubsequences: false, whereSeparator: \.isNewline).map(String.init)
            while let last = lines.last, last.trimmingCharacters(in: .whitespaces).isEmpty { lines.removeLast() }
            guard !lines.isEmpty else { continue }

            var sessionId: String? = nil
            var sessionLabel: String? = nil
            var agentId: String? = nil
            var agentLabel: String? = nil
            var timestampLabel: String? = nil

            if lines.count > 1, let lastLine = lines.last?.trimmingCharacters(in: .whitespaces) {
                let ns = lastLine as NSString
                let range = NSRange(location: 0, length: ns.length)
                if let m = sessionRegex?.firstMatch(in: lastLine, range: range), m.numberOfRanges >= 4 {
                    sessionLabel = ns.substring(with: m.range(at: 1)).trimmingCharacters(in: .whitespaces)
                    sessionId = ns.substring(with: m.range(at: 2)).trimmingCharacters(in: .whitespaces)
                    timestampLabel = ns.substring(with: m.range(at: 3))
                    lines.removeLast()
                } else if let m = agentRegex?.firstMatch(in: lastLine, range: range), m.numberOfRanges >= 4 {
                    agentLabel = ns.substring(with: m.range(at: 1)).trimmingCharacters(in: .whitespaces)
                    agentId = ns.substring(with: m.range(at: 2)).trimmingCharacters(in: .whitespaces)
                    timestampLabel = ns.substring(with: m.range(at: 3))
                    lines.removeLast()
                } else if let m = timeOnlyRegex?.firstMatch(in: lastLine, range: range), m.numberOfRanges >= 2 {
                    timestampLabel = ns.substring(with: m.range(at: 1))
                    lines.removeLast()
                }
            }
            while let last = lines.last, last.trimmingCharacters(in: .whitespaces).isEmpty { lines.removeLast() }
            let body = lines
                .map { $0.trimmingCharacters(in: .whitespaces) == "\\---" ? "---" : $0 }
                .joined(separator: "\n")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            guard !body.isEmpty else { continue }

            let firstLine = body
                .split(whereSeparator: \.isNewline)
                .map { $0.trimmingCharacters(in: .whitespaces) }
                .first { !$0.isEmpty } ?? body
            let preview = firstLine.count <= 120 ? firstLine : String(firstLine.prefix(119)) + "…"
            let searchText = [body, sessionLabel, agentLabel, timestampLabel].compactMap { $0 }.joined(separator: "\n")
            out.append(NoteInputDraftItem(
                id: "draft:\(idx):\(section.hashValue)",
                index: idx,
                rawSection: section,
                bodyMarkdown: body,
                preview: preview,
                searchText: searchText,
                sessionId: sessionId,
                sessionLabel: sessionLabel,
                agentId: agentId,
                agentLabel: agentLabel,
                timestampLabel: timestampLabel
            ))
        }
        return out
    }

    func projects(on device: String) -> [WorksProject] {
        let org = organization(for: device)
        let pinned = org.effectivePinnedProjectIds
        let order = org.effectiveProjectOrder
        return (works[device]?.projects ?? []).sorted { lhs, rhs in
            let lPin = pinned.firstIndex(of: lhs.id)
            let rPin = pinned.firstIndex(of: rhs.id)
            if lPin != nil || rPin != nil {
                if let lp = lPin, let rp = rPin { return lp < rp }
                return lPin != nil
            }
            let lOrd = order.firstIndex(of: lhs.id)
            let rOrd = order.firstIndex(of: rhs.id)
            if lOrd != nil || rOrd != nil {
                if let lo = lOrd, let ro = rOrd { return lo < ro }
                return lOrd != nil
            }
            return lhs.name.localizedStandardCompare(rhs.name) == .orderedAscending
        }
    }

    func allProjects(for scopedDevices: [String]) -> [(device: String, project: WorksProject)] {
        scopedDevices.flatMap { dev in
            projects(on: dev).map { (dev, $0) }
        }
    }

    /// Returns active Agents bound to the same `projectId` (shared workspace Scope).
    func linkedAgents(deviceId: String, projectId: String) -> [ArchiveRecord] {
        store.mergedIndex(for: deviceId).filter {
            $0.kind == "agent" && $0.archived != true && $0.projectId == projectId
        }
    }

    /// Returns the sole active Agent bound to `projectId`, or `nil` when 0 or 2+ Agents share it.
    func uniqueProjectAgent(on deviceId: String, projectId: String?) -> ArchiveRecord? {
        guard let pid = projectId?.trimmingCharacters(in: .whitespacesAndNewlines), !pid.isEmpty else {
            return nil
        }
        let linked = linkedAgents(deviceId: deviceId, projectId: pid)
        return linked.count == 1 ? linked[0] : nil
    }

    func project(on device: String, named name: String) -> WorksProject? {
        let trimmed = name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        return projects(on: device).first {
            $0.name.compare(trimmed, options: [.caseInsensitive, .diacriticInsensitive]) == .orderedSame
        }
    }

    func preferredAgentId(for task: BoardTask) -> String? {
        if let assigned = task.agentId, !assigned.isEmpty { return assigned }
        if let srcDef = sourceDefaultAgentId(on: task.deviceId, sourceId: task.sourceId, fallback: task.defaultAgentId),
           !srcDef.isEmpty {
            return srcDef
        }
        if !task.project.isEmpty,
           let proj = project(on: task.deviceId, named: task.project),
           let sole = uniqueProjectAgent(on: task.deviceId, projectId: proj.id) {
            return sole.id
        }
        return agents(on: task.deviceId).first?.id
    }

    @discardableResult
    func createProject(deviceId: String, name: String, rootPaths: [String]) async throws -> WorksProject {
        struct CreateProjectPayload: Encodable {
            struct RootInput: Encodable {
                let id: String
                let path: String
            }
            let name: String
            let roots: [RootInput]
            let primaryRootId: String
        }
        let cleanedRoots = rootPaths
            .map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
            .filter { !$0.isEmpty }
        let inputs = cleanedRoots.enumerated().map { idx, path in
            CreateProjectPayload.RootInput(id: idx == 0 ? "root" : UUID().uuidString.lowercased(), path: path)
        }
        let payload = CreateProjectPayload(
            name: name.trimmingCharacters(in: .whitespacesAndNewlines),
            roots: inputs,
            primaryRootId: inputs.first?.id ?? "root"
        )
        let created: WorksProject = try await perform(
            deviceId,
            "POST",
            "/projects",
            body: payload,
            as: WorksProject.self
        )
        if var snap = works[deviceId] {
            var list = snap.projects ?? []
            list.removeAll { $0.id == created.id }
            list.append(created)
            snap.projects = list
            works[deviceId] = snap
        }
        if var raw = serverWorks[deviceId] {
            var list = raw.projects ?? []
            list.removeAll { $0.id == created.id }
            list.append(created)
            raw.projects = list
            commitWorks(raw, for: deviceId, persist: true)
        }
        return created
    }

    func cancelTask(_ task: BoardTask, reason: String?) {
        guard canEditWorks(task.deviceId) else {
            store.showBanner(L("当前设备为只读权限，无法取消工作项", "This device is read-only; cannot cancel work item"))
            return
        }
        let trimmed = reason?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        var fields: [String: JSONValue] = ["action": .string("cancel")]
        if !trimmed.isEmpty { fields["decisionReason"] = .string(trimmed) }
        if let seq = task.execution?.resultSequence { fields["resultSequence"] = .int(seq) }
        let payload = JSONValue.object(fields)
        queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
        if var snap = works[task.deviceId] {
            Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: payload)
            works[task.deviceId] = snap
        }
        Task { await scheduleReminders() }
        store.showBanner(L("已取消并写入全局回顾留痕", "Cancelled and logged in Review"), actionLabel: L("撤销", "Undo"), duration: 8) { [weak self] in
            self?.reopenTask(task, showUndo: false)
        }
    }

    func markTaskDuplicate(_ task: BoardTask, of targetIssueId: String, reason: String? = nil) {
        guard canEditWorks(task.deviceId) else {
            store.showBanner(L("当前设备为只读权限，无法标记重复", "This device is read-only; cannot mark duplicate"))
            return
        }
        let trimmed = reason?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        var fields: [String: JSONValue] = [
            "action": .string("duplicate"),
            "duplicateOfIssueId": .string(targetIssueId),
        ]
        if !trimmed.isEmpty { fields["decisionReason"] = .string(trimmed) }
        if let seq = task.execution?.resultSequence { fields["resultSequence"] = .int(seq) }
        let payload = JSONValue.object(fields)
        queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
        if var snap = works[task.deviceId] {
            Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: payload)
            works[task.deviceId] = snap
        }
        Task { await scheduleReminders() }
        store.showBanner(L("已标为重复并留痕", "Marked duplicate and logged"), actionLabel: L("撤销", "Undo"), duration: 8) { [weak self] in
            self?.reopenTask(task, showUndo: false)
        }
    }

    func reopenTask(_ task: BoardTask, showUndo: Bool = true) {
        guard canEditWorks(task.deviceId) else {
            store.showBanner(L("当前设备为只读权限，无法重开工作项", "This device is read-only; cannot reopen work item"))
            return
        }
        let payload: JSONValue = .object(["action": .string("reopen")])
        queue(task.deviceId, "PATCH", "/tasks/issues/\(task.taskId)", body: payload)
        if var snap = works[task.deviceId] {
            Self.applyIssuePatch(to: &snap, issueId: task.taskId, patch: payload)
            works[task.deviceId] = snap
        }
        Task { await scheduleReminders() }
        if showUndo {
            store.showBanner(L("已重新打开该需求", "Work item reopened"))
        }
    }

    /// Moves a note between Free Notes (`nil` / empty) and a Project (conflict-safe draft save).
    func setNoteProject(_ device: String, noteId: String, project: String?, showBanner: Bool = true) async {
        guard canEditNotes(device) else {
            store.showBanner(L("当前设备为只读权限，无法修改笔记归属", "This device is read-only; cannot move note"))
            return
        }
        let key = Self.key(device, noteId)
        let target = project?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let prevProject = drafts[key]?.project
            ?? notes[key]?.project
            ?? works[device]?.notes.first(where: { $0.id == noteId })?.project
            ?? ""
        let baseNote: TaskNote?
        if let existing = notes[key] {
            baseNote = existing
        } else {
            baseNote = await reloadNote(device, noteId)
        }
        guard let base = baseNote else {
            store.showBanner(L("请待宿主机在线同步笔记后再移动", "Sync this note while host is online to move it"))
            return
        }
        let curTitle = drafts[key]?.title ?? base.title
        let curMarkdown = drafts[key]?.markdown ?? base.markdown
        editNote(
            device,
            base: base,
            title: curTitle,
            project: target,
            markdown: curMarkdown,
            immediate: true
        )
        if showBanner {
            let msg = target.isEmpty
                ? L("已移至自由笔记", "Moved to Free Notes")
                : L("已归入项目「\(target)」", "Moved to \"\(target)\"")
            store.showBanner(msg, actionLabel: L("撤销", "Undo"), duration: 8) { [weak self] in
                Task { @MainActor in
                    await self?.setNoteProject(device, noteId: noteId, project: prevProject, showBanner: false)
                }
            }
        }
    }

    func existingProjects(on device: String) -> [String] {
        var ordered: [String] = []
        var seen = Set<String>()
        for proj in projects(on: device) {
            let name = proj.name.trimmingCharacters(in: .whitespacesAndNewlines)
            if !name.isEmpty && seen.insert(name).inserted {
                ordered.append(name)
            }
        }
        return ordered
    }

    func agentQueueMetrics(for scopedDevices: [String]) -> [AgentQueueMetric] {
        var result: [AgentQueueMetric] = []
        for dev in scopedDevices {
            let devTasks = boardTasks(dev)
            let records = store.mergedIndex(for: dev).filter { $0.kind == "agent" && $0.archived != true }
            for rec in records {
                var running = 0
                var attention = 0
                for t in devTasks where t.agentId == rec.id {
                    if let st = t.execution?.status, ["queued", "starting", "running", "cancelling"].contains(st) {
                        running += 1
                    }
                    if t.status == .attention || t.execution?.status == "waiting_user" {
                        attention += 1
                    }
                }
                result.append(AgentQueueMetric(
                    deviceId: dev,
                    agentId: rec.id,
                    name: rec.title ?? "Agent",
                    avatar: rec.avatar,
                    avatarSpec: rec.avatarSpec,
                    running: running,
                    attention: attention
                ))
            }
        }
        return result
    }

    func patchWorkItem(
        _ device: String,
        id: String,
        title: String? = nil,
        body: String? = nil,
        localNote: String? = nil,
        project: String? = nil,
        priority: String? = nil,
        assignee: String?? = nil
    ) {
        var fields: [String: JSONValue] = [:]
        if let title { fields["title"] = .string(title) }
        if let body { fields["body"] = .string(body) }
        if let localNote { fields["localNote"] = .string(localNote) }
        if let project { fields["project"] = .string(project) }
        if let priority { fields["priority"] = .string(priority) }
        if let assignee { fields["assigneeAgentId"] = .string(assignee ?? "") }
        guard !fields.isEmpty else { return }
        let payload = JSONValue.object(fields)
        queue(device, "PATCH", "/tasks/issues/\(id)", body: payload)
        if var snap = works[device] {
            Self.applyIssuePatch(to: &snap, issueId: id, patch: payload)
            works[device] = snap
        }
    }

    @discardableResult
    func createWorkItem(
        _ device: String,
        title: String,
        body: String,
        project: String,
        priority: String,
        assignee: String?,
        originRunId: String? = nil
    ) -> Issue {
        let id = UUID().uuidString.lowercased()
        let nowISO = LeverDate.isoString()
        var fields: [String: JSONValue] = [
            "id": .string(id),
            "title": .string(title),
            "body": .string(body),
            "project": .string(project),
            "priority": .string(priority),
        ]
        if let assignee, !assignee.isEmpty { fields["assigneeAgentId"] = .string(assignee) }
        if let originRunId, !originRunId.isEmpty { fields["originRunId"] = .string(originRunId) }
        queue(device, "POST", "/tasks/issues", body: .object(fields))
        let item = Issue(
            id: id,
            sourceKind: "manual",
            source: "workItem",
            title: title,
            body: body,
            project: project,
            status: "todo",
            boardStatus: "todo",
            priority: priority,
            assigneeAgentId: assignee,
            done: false,
            createdAt: nowISO,
            updatedAt: nowISO
        )
        works[device]?.issues.insert(item, at: 0)
        return item
    }

    func sendFollowUp(deviceId: String, execution: TaskExecution, text: String) async throws {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let mode: SendTargetMode = execution.topic == true ? .topicReply(execution.sessionId) : .main
        let isBusy = ["queued", "starting", "running", "cancelling"].contains(execution.status)
        _ = try await store.sendMessage(
            deviceId: deviceId,
            agentId: execution.agentId,
            chatId: execution.chatId,
            isPrivate: false,
            text: trimmed,
            mode: mode,
            delivery: isBusy ? "queue" : nil
        )
        Task { await refresh() }
    }

    private func issueMap(for device: String) -> [String: Issue] {
        guard let issues = works[device]?.issues else { return [:] }
        if let hit = issueByIdCache[device], hit.rev == worksRevision {
            return hit.map
        }
        var map = Dictionary<String, Issue>(minimumCapacity: issues.count)
        for issue in issues {
            map[issue.id] = issue
        }
        issueByIdCache[device] = (worksRevision, map)
        return map
    }

    private func planMap(for device: String) -> [String: Automation] {
        guard let list = automations[device]?.automations else { return [:] }
        if let hit = planByIdCache[device], hit.rev == automationsRevision {
            return hit.map
        }
        var map = Dictionary<String, Automation>(minimumCapacity: list.count)
        for plan in list {
            map[plan.id] = plan
        }
        planByIdCache[device] = (automationsRevision, map)
        return map
    }

    private func sessionWatchesBySession(for device: String) -> [String: [Automation]] {
        guard let list = automations[device]?.automations else { return [:] }
        if let hit = sessionWatchesByDeviceCache[device], hit.rev == automationsRevision {
            return hit.map
        }
        var map: [String: [Automation]] = [:]
        for plan in list where plan.isSessionWatch {
            if let sid = plan.destination.sessionId, !sid.isEmpty {
                map[sid, default: []].append(plan)
            }
        }
        sessionWatchesByDeviceCache[device] = (automationsRevision, map)
        return map
    }

    func workItem(_ device: String, _ id: String) -> Issue? {
        issueMap(for: device)[id]
    }

    func workflow(_ device: String, _ taskId: String) -> TaskWorkflow? {
        issueMap(for: device)[taskId]?.workflowBridge
    }

    func execution(_ device: String, _ taskId: String) -> TaskExecution? {
        issueMap(for: device)[taskId]?.execution
    }

    func notifyPolicy(of plan: Automation) -> String {
        if let p = plan.notifyPolicy, ["always", "actionable", "silent"].contains(p) { return p }
        return plan.quiet == true ? "silent" : "always"
    }

    func deliveryMode(of plan: Automation) -> String {
        if let m = plan.deliveryMode, ["deliver", "audit", "propose", "curate"].contains(m) { return m }
        return plan.workItem == true ? "propose" : "deliver"
    }

    func plan(_ device: String, _ planId: String) -> Automation? {
        planMap(for: device)[planId]
    }

    func isSilentOutcome(_ run: AutomationRun, plan: Automation?) -> Bool {
        if run.status == "failed" || run.status == "waiting_user" { return false }
        if let ids = run.workItemIds, !ids.isEmpty { return false }
        if run.status == "skipped" { return true }
        if run.status != "completed" { return false }
        if run.notificationState == "quiet" { return true }
        if run.notificationState == "active" { return false }
        if let plan, notifyPolicy(of: plan) == "silent" { return true }
        return false
    }

    func hasPendingRunWorkItems(_ device: String, _ run: AutomationRun) -> Bool {
        guard let ids = run.workItemIds, !ids.isEmpty else { return false }
        let issues = issueMap(for: device)
        for id in ids {
            guard let item = issues[id] else { return true }
            if item.done { continue }
            let wf = item.workflowBridge
            let ex = item.execution
            if wf.accepted != true && wf.closed != true && ex == nil {
                return true
            }
        }
        return false
    }

    func isAutomationRunDone(_ device: String, _ run: AutomationRun) -> Bool {
        run.done == true
            || run.execution?.done == true
            || issueMap(for: device)[run.id]?.workflowBridge.closed == true
    }

    func isAutomationRunDismissible(_ device: String, _ run: AutomationRun) -> Bool {
        run.status == "failed" && !isAutomationRunDone(device, run)
    }

    func canReopenAutomationRun(_ device: String, _ run: AutomationRun) -> Bool {
        run.status == "failed"
            && (run.done == true || run.execution?.done == true)
            && issueMap(for: device)[run.id]?.workflowBridge.closed != true
    }

    private static func isActiveRunStatus(_ status: String?) -> Bool {
        status == "queued" || status == "starting" || status == "running" || status == "cancelling"
    }

    func runNeedsAttention(
        _ device: String,
        _ run: AutomationRun,
        now: Date = .now,
        activeOverlay: [String: (status: String, pending: Int)]? = nil
    ) -> Bool {
        if isAutomationRunDone(device, run) { return false }
        let nowMs = Int64(now.timeIntervalSince1970 * 1000)
        if let snoozed = run.snoozedUntil, snoozed > nowMs { return false }
        let hasFollowUp = (run.replyCount ?? 0) > 0
            || (run.latestRunId != nil && !(run.latestRunId ?? "").isEmpty && run.latestRunId != run.execution?.runId)
        let effectiveStatus = (hasFollowUp ? run.latestStatus : nil) ?? run.status
        let effectiveError = (hasFollowUp ? run.latestError : run.error)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let pendingRunId = run.pendingNotificationRunId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let liveProg = liveSessionProgress(
            deviceId: device,
            sessionId: run.execution?.sessionId,
            execution: run.execution,
            overlay: activeOverlay
        )

        if effectiveStatus == "skipped" { return false }
        if (Self.isActiveRunStatus(effectiveStatus) || liveProg.isActive) && (pendingRunId.isEmpty || Self.isActiveRunStatus(run.status)) {
            return false
        }
        if effectiveStatus == "waiting_user" { return true }
        if let runId = run.execution?.runId, pendingRequest(deviceId: device, runId: runId) != nil {
            return true
        }
        let hasLinkedUnaccepted = hasPendingRunWorkItems(device, run)
        let reportState = run.execution?.reportState
        let explicitlyDeferred = (run.snoozedUntil ?? 0) > 0 || reportState == "kept"
        if liveProg.isCleared && !hasLinkedUnaccepted && pendingRunId.isEmpty
            && effectiveStatus != "failed" && effectiveError.isEmpty && !explicitlyDeferred {
            return false
        }
        let resultRead = reportState.map { $0 == "read" }
            ?? (hasFollowUp ? liveProg.isRead : liveProg.isExplicitlyRead)
        if effectiveStatus == "completed" && pendingRunId.isEmpty && effectiveError.isEmpty
            && !hasLinkedUnaccepted && resultRead && !explicitlyDeferred {
            return false
        }
        if !pendingRunId.isEmpty || effectiveStatus == "failed" || !effectiveError.isEmpty || hasLinkedUnaccepted {
            return true
        }
        let notificationState = hasFollowUp ? run.latestNotificationState : run.notificationState
        let plan = self.plan(device, run.automationId)
        let skipsRoutine: Bool = {
            guard effectiveStatus == "completed" else { return false }
            if notificationState == "quiet" || notificationState == "handled" { return true }
            return notificationState == nil && (plan.map { notifyPolicy(of: $0) == "silent" } ?? false)
        }()
        if !skipsRoutine && effectiveStatus == "completed" {
            let hasRich = !(run.reportItems ?? []).isEmpty
                || !(run.pullRequests ?? []).isEmpty
                || (run.changeSummary?.files ?? 0) > 0
            if hasRich || hasFollowUp {
                return true
            }
        }
        return false
    }

    func planHasAttentionAlert(_ device: String, _ plan: Automation) -> Bool {
        plan.error != nil
            || plan.sourceError != nil
            || plan.sourceDisabled == true
            || (plan.enabled && planHasAskPermission(device, plan))
    }

    private func permissionCatalog(device: String, agentId: String, providerOverride: String?) -> PermissionHelper.EffectiveCatalog {
        let agent = agentRecord(device, agentId)
        let pid = (providerOverride?.isEmpty == false) ? providerOverride : agent?.provider
        let provCatalog = store.providerCatalogs(deviceId: device, fallbackAgent: agent)
            .first(where: { $0.id == pid })
        return PermissionHelper.effectiveCatalog(
            for: provCatalog,
            fallbackProviderType: pid,
            globalMode: store.effectiveGlobalPermissionMode(for: device)
        )
    }

    func planHasAskPermission(_ device: String, _ plan: Automation) -> Bool {
        for target in plan.effectiveTargets where target.enabled != false {
            let sel = target.selection ?? plan.selection
            let cat = permissionCatalog(device: device, agentId: target.agentId, providerOverride: sel?.provider)
            let explicit = sel?.permission?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let effectivePerm = explicit.isEmpty
                ? cat.resolveAgentPolicy(agentRecord(device, target.agentId)?.permission)
                : explicit
            if PermissionHelper.isAskPermission(effectivePerm, catalog: cat) {
                return true
            }
        }
        return false
    }

    @discardableResult
    func switchPlanToAutoPermission(_ device: String, _ plan: Automation) async throws -> Automation {
        let globalMode = store.effectiveGlobalPermissionMode(for: device)
        var next = plan.input
        if var targets = next.targets, !targets.isEmpty {
            for idx in targets.indices where targets[idx].enabled != false {
                let effectiveSel = targets[idx].selection ?? plan.selection
                let cat = permissionCatalog(device: device, agentId: targets[idx].agentId, providerOverride: effectiveSel?.provider)
                let explicit = effectiveSel?.permission?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
                let effective = explicit.isEmpty
                    ? cat.resolveAgentPolicy(agentRecord(device, targets[idx].agentId)?.permission)
                    : explicit
                if PermissionHelper.isAskPermission(effective, catalog: cat),
                   let rec = PermissionHelper.recommendedUnattendedPermission(for: cat, globalMode: globalMode) {
                    var sel = targets[idx].selection ?? AutomationSelection()
                    sel.permission = rec.id
                    targets[idx].selection = sel
                }
            }
            next.targets = targets
        } else {
            let primaryAgentId = plan.effectiveTargets.first?.agentId ?? plan.destination.agentId ?? ""
            let cat = permissionCatalog(device: device, agentId: primaryAgentId, providerOverride: next.selection?.provider)
            if let rec = PermissionHelper.recommendedUnattendedPermission(for: cat, globalMode: globalMode) {
                var sel = next.selection ?? AutomationSelection()
                sel.permission = rec.id
                next.selection = sel
            }
        }
        return try await savePlan(device, id: plan.id, next)
    }

    @discardableResult
    func refreshAutomations(_ device: String, minInterval: TimeInterval = 0) async -> Bool {
        guard isOnline(device), canEditWorks(device) || level(device) == "chat" else { return false }
        if inFlightAutomationRefresh.contains(device) { return false }
        if minInterval > 0,
           let last = lastAutomationRefreshAt[device],
           Date().timeIntervalSince(last) < minInterval {
            return false
        }
        inFlightAutomationRefresh.insert(device)
        lastAutomationRefreshAt[device] = Date()
        defer { inFlightAutomationRefresh.remove(device) }
        do {
            let (plans, plansFromCache) = try await bridge.requestWithSource(
                "GET",
                path: "/api/nodes/\(device)/tasks/automation-snapshot",
                as: AutomationSnapshot.self
            )
            if !plansFromCache || automations[device] == nil {
                commitAutomations(plans, for: device, persist: true)
            }
            return !plansFromCache
        } catch {
            // Keep existing snapshot; full refresh or realtime stream will recover.
            return false
        }
    }

    func resolvedPulseRuns(for plan: Automation, device: String, limit: Int = 7) -> [AutomationRunSummary] {
        let cap = max(1, limit)
        let recent = plan.recentRuns ?? []
        let merged = runsForPlan(device, plan.id)
        let recentNewest = recent.first?.createdAt ?? ""
        let mergedNewest = merged.first?.createdAt ?? ""
        if !merged.isEmpty, (recent.isEmpty || mergedNewest > recentNewest) {
            return Array(merged.prefix(cap)).map { run in
                AutomationRunSummary(
                    runId: run.execution?.runId ?? run.id,
                    targetId: run.targetId,
                    agentId: run.agentId,
                    status: run.status,
                    done: run.done,
                    createdAt: run.createdAt
                )
            }
        }
        return Array(recent.prefix(cap))
    }

    func loadPlanHistory(_ device: String, _ planId: String) async {
        guard var fetched: [AutomationRun] = try? await bridge.request("GET", path: "/api/nodes/\(device)/tasks/automations/\(planId)/history") else {
            return
        }
        let overrides = pendingAutomationRunDoneOverrides(for: device)
        if !overrides.isEmpty {
            for idx in fetched.indices {
                if let done = overrides[fetched[idx].id] {
                    fetched[idx].done = done
                    if fetched[idx].execution != nil {
                        fetched[idx].execution?.done = done
                    }
                }
            }
        }
        planHistory[Self.key(device, planId)] = fetched
    }

    func runsForPlan(_ device: String, _ planId: String) -> [AutomationRun] {
        let hKey = Self.key(device, planId)
        let snapRuns = (automations[device]?.runs ?? []).filter { $0.automationId == planId }
        guard let hist = planHistory[hKey], !hist.isEmpty else { return snapRuns }
        var map = Dictionary(hist.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest })
        for r in snapRuns {
            map[r.id] = r
        }
        return map.values.sorted { $0.createdAt > $1.createdAt }
    }

    func resolveRunAgentRecord(_ device: String, run: AutomationRun, plan: Automation?) -> ArchiveRecord? {
        if let aid = run.agentId ?? run.execution?.agentId, let rec = agentRecord(device, aid) {
            return rec
        }
        if let plan {
            if let tid = run.targetId, let target = plan.effectiveTargets.first(where: { $0.id == tid }),
               let rec = agentRecord(device, target.agentId) {
                return rec
            }
            if let firstAid = plan.effectiveTargets.first?.agentId, let rec = agentRecord(device, firstAid) {
                return rec
            }
        }
        return nil
    }

    func activeWatchedSessionIds(device: String) -> Set<String> {
        var ids = Set<String>()
        for plan in automations[device]?.automations ?? [] {
            if plan.isSessionWatch && plan.enabled, let sid = plan.destination.sessionId, !sid.isEmpty {
                ids.insert(sid)
            }
        }
        return ids
    }

    func sessionWatches(device: String, sessionId: String) -> [Automation] {
        guard !sessionId.isEmpty else { return [] }
        guard let list = sessionWatchesBySession(for: device)[sessionId], !list.isEmpty else {
            return []
        }
        if list.count == 1 { return list }
        let now = Date()
        return list.sorted { lhs, rhs in
            if lhs.enabled != rhs.enabled { return lhs.enabled }
            let lExp = lhs.isExpired(at: now)
            let rExp = rhs.isExpired(at: now)
            if lExp != rExp { return !lExp }
            return lhs.id < rhs.id
        }
    }

    func sessionWatchSummary(device: String, sessionId: String, now: Date = Date()) -> SessionWatchSummary? {
        let watches = sessionWatches(device: device, sessionId: sessionId)
        guard !watches.isEmpty else { return nil }
        var activeCount = 0
        var pausedCount = 0
        var expiredCount = 0
        var firstActive: Automation?
        for watch in watches {
            if watch.enabled {
                activeCount += 1
                if firstActive == nil { firstActive = watch }
            } else if watch.isExpired(at: now) {
                expiredCount += 1
            } else {
                pausedCount += 1
            }
        }
        let primary = firstActive ?? watches[0]
        let watchIds = Set(watches.map(\.id))
        let allSnapRuns = (automations[device]?.runs ?? []).filter { watchIds.contains($0.automationId) }
        let primaryHistory = runsForPlan(device, primary.id)
        let latestRun = primaryHistory.first ?? allSnapRuns.sorted { $0.createdAt > $1.createdAt }.first
        let hasError = watches.contains(where: { !($0.error ?? "").isEmpty || !($0.sourceError ?? "").isEmpty })
            || latestRun?.status == "failed"
        let isRunning = allSnapRuns.contains(where: { Self.isActiveRunStatus($0.status) })
            || (primary.recentRuns ?? []).contains(where: { Self.isActiveRunStatus($0.status) })
        let pulseRuns = resolvedPulseRuns(for: primary, device: device, limit: 7)
        return SessionWatchSummary(
            watches: watches,
            activeCount: activeCount,
            pausedCount: pausedCount,
            expiredCount: expiredCount,
            hasActive: activeCount > 0,
            hasError: hasError,
            isRunning: isRunning,
            isOnline: isOnline(device),
            primaryWatch: primary,
            latestRun: latestRun,
            pulseRuns: pulseRuns
        )
    }

    func boundSessionTarget(device: String, plan: Automation) -> BoundSessionTarget? {
        guard plan.isSessionWatch, let sessionId = plan.destination.sessionId, !sessionId.isEmpty else { return nil }
        let session = store.sessionRecord(deviceId: device, sessionId: sessionId)
        let chatId = session?.chatId ?? plan.destination.chatId ?? plan.boundChatId ?? ""
        let chat = !chatId.isEmpty
            ? store.mergedIndex(for: device).first(where: { $0.kind == "chat" && $0.id == chatId })
            : nil
        let agentId = session?.agentId
            ?? chat?.agentId
            ?? plan.destination.agentId
            ?? plan.effectiveTargets.first?.agentId
            ?? ""
        guard !chatId.isEmpty || !agentId.isEmpty else { return nil }
        let isTopic = session?.type == "topic"
        let chatTitle = (chat?.title?.isEmpty == false) ? chat!.title! : L("未命名对话", "Untitled Chat")
        let title: String
        if isTopic {
            title = (session?.title?.isEmpty == false) ? session!.title! : L("独立话题", "Topic")
        } else {
            title = chatTitle
        }
        return BoundSessionTarget(
            deviceId: device,
            agentId: agentId.isEmpty ? "__chat:\(chatId)" : agentId,
            chatId: chatId,
            sessionId: sessionId,
            isTopic: isTopic,
            isPrivate: chat?.isPrivate ?? false,
            title: title,
            chatTitle: chatTitle
        )
    }

    func openBoundSession(device: String, plan: Automation) {
        guard let target = boundSessionTarget(device: device, plan: plan), !target.chatId.isEmpty else { return }
        store.pendingNavigationRoute = ChatRoute(
            deviceId: target.deviceId,
            agentId: target.agentId,
            chatId: target.chatId,
            isPrivate: target.isPrivate,
            initialTopicId: target.isTopic ? target.sessionId : nil
        )
    }

    func planName(device: String, automationId: String?) -> String? {
        guard let automationId, !automationId.isEmpty else { return nil }
        return plan(device, automationId)?.name
    }
}
