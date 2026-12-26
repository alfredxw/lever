import Foundation

/// Arbitrary JSON kept intact between the Owner and the note editor.
enum JSONValue: Codable, Sendable, Hashable {
    case null, bool(Bool), int(Int64), number(Double), string(String), array([JSONValue]), object([String: JSONValue])

    init(from decoder: Decoder) throws {
        let c = try decoder.singleValueContainer()
        if c.decodeNil() { self = .null }
        else if let v = try? c.decode(Bool.self) { self = .bool(v) }
        else if let v = try? c.decode(Int64.self) { self = .int(v) }
        else if let v = try? c.decode(Double.self) { self = .number(v) }
        else if let v = try? c.decode(String.self) { self = .string(v) }
        else if let v = try? c.decode([JSONValue].self) { self = .array(v) }
        else { self = .object(try c.decode([String: JSONValue].self)) }
    }

    func encode(to encoder: Encoder) throws {
        var c = encoder.singleValueContainer()
        switch self {
        case .null: try c.encodeNil()
        case .bool(let v): try c.encode(v)
        case .int(let v): try c.encode(v)
        case .number(let v): try c.encode(v)
        case .string(let v): try c.encode(v)
        case .array(let v): try c.encode(v)
        case .object(let v): try c.encode(v)
        }
    }

    subscript(key: String) -> JSONValue? {
        if case .object(let o) = self { return o[key] }
        return nil
    }
    var string: String? { if case .string(let s) = self { return s }; return nil }
    var bool: Bool? { if case .bool(let b) = self { return b }; return nil }
    var int64: Int64? {
        switch self {
        case .int(let v): return v
        case .number(let v): return Int64(v)
        default: return nil
        }
    }
    var array: [JSONValue]? { if case .array(let a) = self { return a }; return nil }

    /// The text of a document, for search and previews.
    var plainText: String {
        if let text = self["text"]?.string { return text }
        guard let children = self["content"]?.array else { return "" }
        let block = ["paragraph", "heading", "codeBlock"].contains(self["type"]?.string ?? "")
        return children.map(\.plainText).joined(separator: block ? "" : "\n")
    }
}

// MARK: - Works

struct NoteTaskStats: Codable, Sendable, Hashable {
    var total: Int = 0
    var done: Int = 0
    var running: Int = 0
    var attention: Int = 0
    var review: Int = 0

    var hasActiveWork: Bool { running > 0 || attention > 0 || review > 0 }
}

private enum MarkdownPlainTextRegex {
    static let taskComment = try! NSRegularExpression(pattern: #"\s*<!--\s*lever:task=[0-9a-fA-F-]+\s*-->"#)
    static let linkedImage = try! NSRegularExpression(pattern: #"\[!\[([^\]]*)\]\([^)]*\)\]\([^)]*\)"#)
    static let image = try! NSRegularExpression(pattern: #"!\[([^\]|]*)(?:\|[^\]]*)?\]\([^)]*\)"#)
    static let link = try! NSRegularExpression(pattern: #"\[([^\]]+)\]\([^)]*\)"#)
    static let linePrefix = try! NSRegularExpression(
        pattern: #"^[ \t]*(?:#{1,6}[ \t]+|>[ \t]*(?:\[![A-Z]+\])?[ \t]*|[-*+][ \t]+\[[ xX]\][ \t]+|[-*+][ \t]+|\d+[.)][ \t]+)"#,
        options: [.anchorsMatchLines]
    )
    static let inlineFormatting = try! NSRegularExpression(pattern: #"`{1,3}|(\*\*|__|~~)"#)

    @inline(__always)
    static func replace(_ regex: NSRegularExpression, in text: NSMutableString, with template: String) {
        regex.replaceMatches(in: text, options: [], range: NSRange(location: 0, length: text.length), withTemplate: template)
    }
}

/// Extracts readable plain text from Markdown for note previews and FTS5 indexing.
func markdownPlainText(_ markdown: String) -> String {
    guard !markdown.isEmpty else { return "" }
    let mutable = NSMutableString(string: markdown)
    if markdown.contains("<!--") {
        MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.taskComment, in: mutable, with: "")
    }
    if markdown.contains("[") {
        if markdown.contains("![") {
            MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.linkedImage, in: mutable, with: "$1")
            MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.image, in: mutable, with: "$1")
        }
        MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.link, in: mutable, with: "$1")
    }
    MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.linePrefix, in: mutable, with: "")
    MarkdownPlainTextRegex.replace(MarkdownPlainTextRegex.inlineFormatting, in: mutable, with: "")
    var out: [String] = []
    (mutable as String).enumerateLines { line, _ in
        let trimmed = line.trimmedFast
        if !trimmed.isEmpty {
            out.append(trimmed)
        }
    }
    return out.joined(separator: "\n")
}

struct TaskNoteSummary: Codable, Sendable, Hashable, Identifiable {
    let id: String
    var title: String
    var project: String? = nil
    var version: String? = nil
    var updatedAt: Int64? = nil
    var state: String
    var links: [String]? = nil
    var sessionLinks: [String]? = nil
    var directory: String? = nil
    var conflict: String? = nil
    var taskStats: NoteTaskStats? = nil
}

struct TaskNoteBase: Codable, Sendable, Hashable {
    let title: String
    let project: String?
    let markdown: String
}

struct TaskNote: Codable, Sendable, Hashable {
    let id: String
    var title: String
    var project: String? = nil
    var state: String? = nil
    var version: String
    var path: String
    var directory: String? = nil
    var markdown: String
    var base: TaskNoteBase? = nil
    var mutationId: String? = nil
    var prevMutationId: String? = nil
    var prevMutationIds: [String]? = nil
    var merged: Bool? = nil

    var plainText: String { markdownPlainText(markdown) }
}

struct RunLocation: Codable, Sendable, Hashable {
    let chatId: String
    let sessionId: String
    let runId: String
    var topic: Bool? = nil
}

struct TaskExecution: Codable, Sendable, Hashable {
    var automationId: String? = nil
    var title: String? = nil
    var topic: Bool? = nil
    var record: String? = nil
    let taskId: String
    var noteId: String? = nil
    let chatId: String
    let agentId: String
    let sessionId: String
    let runId: String
    var status: String
    var activityAt: String? = nil
    var replyCount: Int? = nil
    var notificationState: String? = nil
    var resultSequence: Int64? = nil
    var reportState: String? = nil
    var sessionRead: Bool? = nil
    var sessionCleared: Bool? = nil
    var done: Bool
}

/// Bridge payload passed to the embedded note WebView editor for inline task badges.
struct TaskWorkflow: Codable, Sendable, Hashable {
    var disposition: String? = nil
    let taskId: String
    var accepted: Bool
    var closed: Bool
    var snoozedUntil: Int64? = nil
}

/// Unified Works issue returned by `/api/tasks/issues` and `/api/tasks/snapshot`.
struct Issue: Codable, Sendable, Hashable, Identifiable {
    let id: String
    var sourceKind: String // manual | note | external | automation | agent
    var source: String
    var sourceId: String? = nil
    var sourceName: String? = nil
    var pluginId: String? = nil
    var contributionId: String? = nil
    var defaultAgentId: String? = nil
    var externalRef: String? = nil
    var externalKind: String? = nil
    var externalState: String? = nil
    var externalUrl: String? = nil
    var noteId: String? = nil
    var noteTaskId: String? = nil
    var automationId: String? = nil
    var origin: RunLocation? = nil
    var title: String
    var body: String? = nil
    var summary: String? = nil
    var localNote: String? = nil
    var meta: [String]? = nil
    var project: String? = nil
    var status: String
    var boardStatus: String? = nil
    var resolution: String? = nil
    var decisionReason: String? = nil
    var duplicateOfIssueId: String? = nil
    var resolvedAt: String? = nil
    var returnedTodo: Bool? = nil
    var priority: String? = nil
    var assigneeAgentId: String? = nil
    var createdByAgentId: String? = nil
    var dueAt: Int64? = nil
    var dueDate: String? = nil
    var localDueOverride: Bool? = nil
    var remindOffsets: [Int]? = nil
    var snoozedUntil: Int64? = nil
    var archived: Bool? = nil
    var done: Bool
    var execution: TaskExecution? = nil
    var createdAt: String
    var updatedAt: String

    var recordKind: String {
        switch sourceKind {
        case "external": return "external"
        case "note": return "note"
        case "automation": return "automation"
        default: return "workItem"
        }
    }

    var workflowBridge: TaskWorkflow {
        TaskWorkflow(
            disposition: returnedTodo == true ? "todo" : nil,
            taskId: id,
            accepted: status != "triage",
            closed: archived == true,
            snoozedUntil: snoozedUntil
        )
    }
}

struct TaskViewFilters: Codable, Sendable, Hashable {
    var status, project, agent, note, source, kind, remote, due: [String]?
}

struct TaskView: Codable, Sendable, Hashable, Identifiable {
    let id: String
    var name: String
    var projectId: String? = nil
    var display: String? = nil
    var group: String
    var sort: String? = nil
    var filters: TaskViewFilters
    var quickFilter: String? = nil
    var revision: Int64
}

struct TaskSource: Codable, Sendable, Hashable, Identifiable {
    let id: String
    let pluginId: String
    let contributionId: String
    var name: String
    var projectId: String? = nil
    var summary: String? = nil
    var intakeMode: String? = nil
    var defaultAgentId: String? = nil
    var enabled: Bool
    var pluginEnabled: Bool
    var syncPending: Bool
    var lastSyncedAt: Int64? = nil
    var error: String? = nil
}

struct TaskReminderSettings: Codable, Sendable, Hashable {
    var keepReadReports: Bool? = nil
    var defaultRemindOffsets: [Int]
    var allDayReminderTime: String
    var sidebarAutoClearMinutes: Int? = nil
    var sidebarAutoClearNoticeMinutes: Int? = nil
    var cardDoneClearMode: String? = nil
    var recoveryAutoConverge: Bool? = nil
}

struct NoteHandover: Codable, Sendable, Hashable {
    var agentId: String? = nil
    var chatId: String? = nil
    var oneClick: Bool? = nil
}

struct WorksProject: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    var name: String
    var roots: [WorkspaceRoot]? = nil
    var primaryRootId: String? = nil
    var createdAt: String? = nil
    var updatedAt: String? = nil

    var primaryRootPath: String? {
        guard let roots, !roots.isEmpty else { return nil }
        if let primaryRootId, let match = roots.first(where: { $0.id == primaryRootId }) {
            return match.path
        }
        return roots.first?.path
    }

    var compactScopeDisplay: String? {
        guard let raw = primaryRootPath?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return nil
        }
        let parts = raw.split(separator: "/").map(String.init)
        if parts.count <= 2 { return raw }
        return "…/" + parts.suffix(2).joined(separator: "/")
    }
}

struct WorksOrganizationSettings: Codable, Sendable, Equatable {
    var pinnedProjectIds: [String]? = nil
    var projectOrder: [String]? = nil
    var pinnedNoteIds: [String]? = nil
    var noteOrder: [String]? = nil

    var effectivePinnedProjectIds: [String] { pinnedProjectIds ?? [] }
    var effectiveProjectOrder: [String] { projectOrder ?? [] }
    var effectivePinnedNoteIds: [String] { pinnedNoteIds ?? [] }
    var effectiveNoteOrder: [String] { noteOrder ?? [] }

    var isEmpty: Bool {
        effectivePinnedProjectIds.isEmpty
            && effectiveProjectOrder.isEmpty
            && effectivePinnedNoteIds.isEmpty
            && effectiveNoteOrder.isEmpty
    }
}

struct WorksSnapshot: Codable, Sendable, Equatable {
    var projects: [WorksProject]? = nil
    var issues: [Issue]
    var notes: [TaskNoteSummary]
    var views: [TaskView]
    var sources: [TaskSource]
    var reminderSettings: TaskReminderSettings
    var bookmarkNoteId: String? = nil
    var draftNoteId: String? = nil
    var organization: WorksOrganizationSettings? = nil
    var notesError: String? = nil

    enum CodingKeys: String, CodingKey {
        case projects, issues, notes, views, sources, reminderSettings, bookmarkNoteId, draftNoteId, organization, notesError
    }

    init(
        projects: [WorksProject]? = nil,
        issues: [Issue] = [],
        notes: [TaskNoteSummary] = [],
        views: [TaskView] = [],
        sources: [TaskSource] = [],
        reminderSettings: TaskReminderSettings = TaskReminderSettings(defaultRemindOffsets: [30], allDayReminderTime: "09:00"),
        bookmarkNoteId: String? = nil,
        draftNoteId: String? = nil,
        organization: WorksOrganizationSettings? = nil,
        notesError: String? = nil
    ) {
        self.projects = projects
        self.issues = issues
        self.notes = notes
        self.views = views
        self.sources = sources
        self.reminderSettings = reminderSettings
        self.bookmarkNoteId = bookmarkNoteId
        self.draftNoteId = draftNoteId
        self.organization = organization
        self.notesError = notesError
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        projects = try c.decodeIfPresent([WorksProject].self, forKey: .projects)
        issues = try c.decodeIfPresent([Issue].self, forKey: .issues) ?? []
        notes = try c.decodeIfPresent([TaskNoteSummary].self, forKey: .notes) ?? []
        views = try c.decodeIfPresent([TaskView].self, forKey: .views) ?? []
        sources = try c.decodeIfPresent([TaskSource].self, forKey: .sources) ?? []
        reminderSettings = try c.decodeIfPresent(TaskReminderSettings.self, forKey: .reminderSettings)
            ?? TaskReminderSettings(defaultRemindOffsets: [30], allDayReminderTime: "09:00")
        bookmarkNoteId = try c.decodeIfPresent(String.self, forKey: .bookmarkNoteId)
        draftNoteId = try c.decodeIfPresent(String.self, forKey: .draftNoteId)
        organization = try c.decodeIfPresent(WorksOrganizationSettings.self, forKey: .organization)
        notesError = try c.decodeIfPresent(String.self, forKey: .notesError)
    }
}

// MARK: - Automations

struct AutomationSchedule: Codable, Sendable, Hashable {
    var date: String? = nil
    var time: String? = nil
    var timezone: String? = nil
    var weekdays: [Int]? = nil
    var dayOfMonth: Int? = nil
    var intervalMinutes: Int? = nil
    var afterFinish: Bool? = nil
    var expiresAt: Int64? = nil
}

struct AutomationPreRunHook: Codable, Sendable, Hashable {
    var kind: String? = nil
    var command: String? = nil
    var timeoutSeconds: Int? = nil

    var effectiveKind: String {
        if let kind, !kind.isEmpty { return kind }
        if !trimmedCommand.isEmpty { return "command" }
        return ""
    }

    var trimmedCommand: String {
        command?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
    }

    var isActive: Bool {
        switch effectiveKind {
        case "command":
            return !trimmedCommand.isEmpty
        case "browser_text_changed":
            return true
        default:
            return false
        }
    }
}

struct AutomationEventSource: Codable, Sendable, Hashable {
    var pluginId: String
    var contributionId: String
    var config: [String: String]? = nil
}

struct AutomationTrigger: Codable, Sendable, Hashable {
    var kind: String
    var schedule: AutomationSchedule? = nil
    var batchSize: Int? = nil
    var source: AutomationEventSource? = nil
}

struct AutomationDestination: Codable, Sendable, Hashable {
    var mode: String
    var chatId: String? = nil
    var sessionId: String? = nil
    var agentId: String? = nil
    var workingCopyId: String? = nil
}

struct AutomationSelection: Codable, Sendable, Hashable {
    var provider, model, permission, effort, speed: String?
    var fast: Bool?
}

struct AutomationTarget: Codable, Sendable, Hashable, Identifiable {
    var id: String
    var agentId: String
    var chatId: String? = nil
    var workingCopyId: String? = nil
    var selection: AutomationSelection? = nil
    var prompt: String? = nil
    var enabled: Bool? = nil
}

struct AutomationMemory: Codable, Sendable, Hashable {
    var content: String
    var bytes: Int
    var maxBytes: Int
    var truncated: Bool? = nil
}

struct AutomationMemoryUpdate: Codable, Sendable, Hashable {
    var content: String
}

/// The editable part of an automation, sent back unchanged where the app has no control.
struct AutomationInput: Codable, Sendable, Hashable {
    var name: String
    var prompt: String
    var trigger: AutomationTrigger
    var destination: AutomationDestination
    var selection: AutomationSelection? = nil
    var targets: [AutomationTarget]? = nil
    var preRunHook: AutomationPreRunHook? = nil
    var notifyPolicy: String? = nil
    var deliveryMode: String? = nil
    var memoryReview: String? = nil
    var memoryEnabled: Bool? = nil
    var sessionBound: Bool? = nil
    var deliverToChannel: Bool? = nil
    var workItem: Bool? = nil
    var quiet: Bool? = nil
}

struct AutomationRunSummary: Codable, Sendable, Hashable {
    var runId: String? = nil
    var targetId: String? = nil
    var agentId: String? = nil
    var status: String
    var done: Bool? = nil
    var createdAt: String
}

struct Automation: Codable, Sendable, Hashable, Identifiable {
    let id: String
    var name: String
    var prompt: String
    var trigger: AutomationTrigger
    var destination: AutomationDestination
    var selection: AutomationSelection? = nil
    var targets: [AutomationTarget]? = nil
    var preRunHook: AutomationPreRunHook? = nil
    var notifyPolicy: String? = nil
    var deliveryMode: String? = nil
    var memoryReview: String? = nil
    var memoryEnabled: Bool? = nil
    var sessionBound: Bool? = nil
    var deliverToChannel: Bool? = nil
    var workItem: Bool? = nil
    var quiet: Bool? = nil
    var enabled: Bool
    var nextAt: Int64? = nil
    var pendingEvents: Int
    var eventUrl: String? = nil
    var eventToken: String? = nil
    var error: String? = nil
    var sourceReady: Bool? = nil
    var sourceError: String? = nil
    var sourceDisabled: Bool? = nil
    var sourceSecrets: [String]? = nil
    var boundChatId: String? = nil
    var boundChats: [String: String]? = nil
    var recentRuns: [AutomationRunSummary]? = nil

    var isSessionWatch: Bool {
        sessionBound == true && destination.mode == "session" && !(destination.sessionId ?? "").isEmpty
    }

    func isExpired(at now: Date = Date()) -> Bool {
        guard let exp = trigger.schedule?.expiresAt, exp > 0 else { return false }
        return !enabled && TimeInterval(exp) <= now.timeIntervalSince1970
    }

    var supportsMemory: Bool {
        sessionBound != true && (memoryReview ?? "").isEmpty
    }

    var isMemoryEnabled: Bool {
        supportsMemory && memoryEnabled == true
    }

    var input: AutomationInput {
        AutomationInput(name: name, prompt: prompt, trigger: trigger, destination: destination, selection: selection,
                        targets: targets, preRunHook: preRunHook, notifyPolicy: notifyPolicy, deliveryMode: deliveryMode,
                        memoryReview: memoryReview, memoryEnabled: memoryEnabled, sessionBound: sessionBound,
                        deliverToChannel: deliverToChannel, workItem: workItem, quiet: quiet)
    }
    var effectiveTargets: [AutomationTarget] {
        if let targets, !targets.isEmpty { return targets }
        guard let agentId = destination.agentId else { return [] }
        return [AutomationTarget(id: "primary", agentId: agentId, chatId: destination.chatId,
                                 workingCopyId: destination.workingCopyId, selection: selection, enabled: true)]
    }
    var agentIds: [String] {
        effectiveTargets.filter { $0.enabled != false }.map(\.agentId)
    }
}

struct AutomationPullRequest: Codable, Sendable, Hashable {
    let repository: String
    let number: String
    var label: String? = nil
}

struct AutomationChangeSummary: Codable, Sendable, Hashable {
    let files, additions, deletions: Int
}

struct AutomationFollowUp: Codable, Sendable, Hashable {
    let revision: String
    let title: String
    let state: String
    let reason: String?
    let checkAt: Int64?
}

struct AutomationRun: Codable, Sendable, Hashable, Identifiable {
    var followUps: [AutomationFollowUp]? = nil
    var canPause: Bool? = nil
    let id: String
    let automationId: String
    var targetId: String? = nil
    var agentId: String? = nil
    var name: String
    var trigger: String
    var createdAt: String
    var finishedAt: String? = nil
    var plannedAt: Int64? = nil
    var eventCount: Int? = nil
    var eventPayload: String? = nil
    var status: String
    var done: Bool? = nil
    var snoozedUntil: Int64? = nil
    var error: String? = nil
    var summary: String? = nil
    var pullRequests: [AutomationPullRequest]? = nil
    var reportItems: [String]? = nil
    var changeSummary: AutomationChangeSummary? = nil
    var scopePath: String? = nil
    var nextFireSequence: Int64? = nil
    var replyCount: Int? = nil
    var latestRunId: String? = nil
    var latestStatus: String? = nil
    var latestError: String? = nil
    var latestSummary: String? = nil
    var latestFinishedAt: String? = nil
    var latestActivityAt: String? = nil
    var notificationState: String? = nil
    var latestNotificationState: String? = nil
    var pendingNotificationRunId: String? = nil
    var workItemIds: [String]? = nil
    var execution: TaskExecution? = nil
}

struct EventSourceField: Codable, Sendable, Hashable {
    let id: String
    let label: String
    let kind: String
    var required: Bool? = nil
    var `default`: String? = nil
    var placeholder: String? = nil
}

struct EventSourceContribution: Codable, Sendable, Hashable {
    let id: String
    let name: String
    let fields: [EventSourceField]
}

struct AutomationEventType: Codable, Sendable, Hashable {
    let pluginId: String
    let enabled: Bool
    let label: String
    let contribution: EventSourceContribution
}

struct AutomationSnapshot: Codable, Sendable, Equatable {
    var automations: [Automation]
    var runs: [AutomationRun]
    var eventTypes: [AutomationEventType]
}

struct SessionWatchSummary: Equatable, Hashable {
    let watches: [Automation]
    let activeCount: Int
    let pausedCount: Int
    let expiredCount: Int
    let hasActive: Bool
    let hasError: Bool
    let isRunning: Bool
    let isOnline: Bool
    let primaryWatch: Automation
    let latestRun: AutomationRun?
    let pulseRuns: [AutomationRunSummary]
}

struct BoundSessionTarget: Equatable, Hashable {
    let deviceId: String
    let agentId: String
    let chatId: String
    let sessionId: String
    let isTopic: Bool
    let isPrivate: Bool
    let title: String
    let chatTitle: String
}

enum SessionWatchFormatting {
    static func formatRemainingIfFuture(targetSec: Int64, now: Date = Date()) -> String? {
        let diffSec = Int(round(TimeInterval(targetSec) - now.timeIntervalSince1970))
        guard diffSec > 0 else { return nil }
        if diffSec < 60 { return "\(diffSec)s" }
        let mins = diffSec / 60
        if mins < 60 { return "\(mins)m" }
        let hours = mins / 60
        let remMins = mins % 60
        return remMins > 0 ? "\(hours)h \(remMins)m" : "\(hours)h"
    }

    static func formatRemaining(targetSec: Int64, now: Date = Date()) -> String {
        formatRemainingIfFuture(targetSec: targetSec, now: now) ?? "0s"
    }

    static func compactStatusLabel(for summary: SessionWatchSummary, now: Date = Date()) -> String {
        if summary.hasError {
            return L("异常", "Error")
        }
        if summary.hasActive && summary.isRunning {
            return L("巡检中", "Checking")
        }
        if summary.hasActive {
            if let nextAt = summary.primaryWatch.nextAt, nextAt > 0 {
                if let rem = formatRemainingIfFuture(targetSec: nextAt, now: now) {
                    return L("\(rem) 后", "in \(rem)")
                }
                return summary.isOnline ? L("即将巡检", "Due soon") : L("待上线", "Offline")
            }
            return L("盯盘中", "Watching")
        }
        if summary.pausedCount > 0 {
            return L("已暂停", "Paused")
        }
        return L("已到期", "Expired")
    }

    static func barStatusMeta(for watch: Automation, latestRun: AutomationRun?, now: Date = Date(), isOnline: Bool = true) -> String {
        if watch.enabled {
            if let latestRun, isActiveRunStatus(latestRun.status) {
                return L("正在巡检…", "Checking…")
            }
            let nextPart: String? = {
                guard let nextAt = watch.nextAt, nextAt > 0 else { return nil }
                if let rem = formatRemainingIfFuture(targetSec: nextAt, now: now) {
                    return L("\(rem) 后", "in \(rem)")
                }
                return isOnline ? L("即将巡检", "due soon") : nil
            }()
            let hasError = !(watch.error ?? "").isEmpty || !(watch.sourceError ?? "").isEmpty || latestRun?.status == "failed"
            if hasError {
                if let nextPart {
                    return L("上次异常 · \(nextPart)", "Last failed · \(nextPart)")
                }
                return L("上次异常", "Last failed")
            }
            if latestRun?.status == "skipped" {
                if let nextPart {
                    return L("上次无变化 · \(nextPart)", "No change · \(nextPart)")
                }
                return L("上次无变化", "No change")
            }
            if latestRun?.status == "completed" {
                if let nextPart {
                    return L("上次正常 · \(nextPart)", "Last OK · \(nextPart)")
                }
                return L("上次正常", "Last OK")
            }
            if let nextPart {
                if let interval = watch.trigger.schedule?.intervalMinutes, interval > 0 {
                    return L("每 \(interval)m · \(nextPart)", "Every \(interval)m · \(nextPart)")
                }
                return nextPart
            }
            if !isOnline, let nextAt = watch.nextAt, nextAt > 0 {
                return L("待宿主上线", "Awaiting host")
            }
            if let interval = watch.trigger.schedule?.intervalMinutes, interval > 0 {
                return L("每 \(interval)m", "Every \(interval)m")
            }
            return L("盯盘中", "Watching")
        }
        if watch.isExpired(at: now) {
            return L("已到期", "Expired")
        }
        if let exp = watch.trigger.schedule?.expiresAt, let rem = formatRemainingIfFuture(targetSec: exp, now: now) {
            return L("已暂停 · 剩余 \(rem)", "Paused · ends \(rem)")
        }
        return L("已暂停", "Paused")
    }

    static func scheduleDetailLine(for watch: Automation, notifyPolicy: String, now: Date = Date(), isOnline: Bool = true, isRunning: Bool = false) -> String {
        var parts: [String] = []
        if let interval = watch.trigger.schedule?.intervalMinutes, interval > 0 {
            if watch.trigger.schedule?.afterFinish == true {
                parts.append(L("每 \(interval)m（完成后计时）", "Every \(interval)m (after finish)"))
            } else {
                parts.append(L("每 \(interval)m", "Every \(interval)m"))
            }
        }
        if watch.enabled && isRunning {
            parts.append(L("正在巡检…", "Checking…"))
        } else if watch.enabled, let nextAt = watch.nextAt, nextAt > 0 {
            if let rem = formatRemainingIfFuture(targetSec: nextAt, now: now) {
                parts.append(L("\(rem) 后下次", "next in \(rem)"))
            } else if isOnline {
                parts.append(L("即将巡检", "due soon"))
            } else {
                parts.append(L("待宿主上线后巡检", "runs when online"))
            }
        } else if watch.isExpired(at: now) {
            parts.append(L("已到期", "Expired"))
        } else if !watch.enabled {
            parts.append(L("已暂停", "Paused"))
        }
        if let exp = watch.trigger.schedule?.expiresAt, let rem = formatRemainingIfFuture(targetSec: exp, now: now) {
            parts.append(L("剩余 \(rem)", "ends \(rem)"))
        }
        switch notifyPolicy {
        case "actionable":
            parts.append(L("仅异常提醒", "Actionable only"))
        case "silent":
            parts.append(L("静默巡检", "Silent"))
        default:
            parts.append(L("每次提醒", "Always notify"))
        }
        return parts.joined(separator: " · ")
    }
}

// MARK: - Offline changes

/// A Works change for one device, queued locally and sent directly or via Relay Encrypted Dropbox.
struct WorkChange: Codable, Sendable, Identifiable {
    let id: String
    let deviceId: String
    var method: String
    var path: String
    var body: JSONValue?
    var assets: [String] = []
    /// The note whose local draft this change saves.
    var noteId: String? = nil
    /// Local draft edit generation (WorksStore monotonic counter) when this change was queued.
    var sentGeneration: Int? = nil
    /// Exact WebView editor editGen counter that produced this change.
    var clientEditGen: Int? = nil
    /// WebView editor session token paired with `clientEditGen`.
    var clientSessionId: String? = nil
    /// Set once the change has been transmitted on the wire; its `(id, body)` then stays immutable for idempotent retry.
    var attempted = false
    /// Bounded retry count for stale-base 409 self-recovery.
    var versionRetries = 0
    /// True once accepted by Relay Encrypted Dropbox while the target Host was offline.
    /// Kept in outbox so optimistic projections remain intact without re-uploading until
    /// the Host returns online and a live snapshot reconciles it.
    var queuedInDropbox = false
    /// Epoch milliseconds when this change was accepted into Relay Dropbox.
    var queuedAtMs: Int64 = 0

    init(
        id: String,
        deviceId: String,
        method: String,
        path: String,
        body: JSONValue?,
        assets: [String] = [],
        noteId: String? = nil,
        sentGeneration: Int? = nil,
        clientEditGen: Int? = nil,
        clientSessionId: String? = nil,
        attempted: Bool = false,
        versionRetries: Int = 0,
        queuedInDropbox: Bool = false,
        queuedAtMs: Int64 = 0
    ) {
        self.id = id
        self.deviceId = deviceId
        self.method = method
        self.path = path
        self.body = body
        self.assets = assets
        self.noteId = noteId
        self.sentGeneration = sentGeneration
        self.clientEditGen = clientEditGen
        self.clientSessionId = clientSessionId
        self.attempted = attempted
        self.versionRetries = versionRetries
        self.queuedInDropbox = queuedInDropbox
        self.queuedAtMs = queuedAtMs
    }

    enum CodingKeys: String, CodingKey {
        case id, deviceId, method, path, body, assets, noteId, sentGeneration, clientEditGen, clientSessionId, attempted, versionRetries, queuedInDropbox, queuedAtMs
    }

    init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        id = try c.decode(String.self, forKey: .id)
        deviceId = try c.decode(String.self, forKey: .deviceId)
        method = try c.decode(String.self, forKey: .method)
        path = try c.decode(String.self, forKey: .path)
        body = try c.decodeIfPresent(JSONValue.self, forKey: .body)
        assets = try c.decodeIfPresent([String].self, forKey: .assets) ?? []
        noteId = try c.decodeIfPresent(String.self, forKey: .noteId)
        sentGeneration = try c.decodeIfPresent(Int.self, forKey: .sentGeneration)
        clientEditGen = try c.decodeIfPresent(Int.self, forKey: .clientEditGen)
        clientSessionId = try c.decodeIfPresent(String.self, forKey: .clientSessionId)
        attempted = try c.decodeIfPresent(Bool.self, forKey: .attempted) ?? false
        versionRetries = try c.decodeIfPresent(Int.self, forKey: .versionRetries) ?? 0
        queuedInDropbox = try c.decodeIfPresent(Bool.self, forKey: .queuedInDropbox) ?? false
        queuedAtMs = try c.decodeIfPresent(Int64.self, forKey: .queuedAtMs) ?? 0
    }
}
