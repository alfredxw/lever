import Foundation

// MARK: - Core Status & Account

struct CoreStatus: Codable, Sendable, Equatable {
    let paired: Bool
    var demo: Bool? = nil
    let direct: Bool?
    let hostName: String?
    let hostPlatform: String?
    let origin: String?
    let hubId: String?
    let spaceId: String?
    let deviceId: String?
    let userId: String?
    let pushEnabled: Bool?
    var directPeerIds: [String]? = nil
    var lanOnlyPeerIds: [String]? = nil
    var cloudPeerIds: [String]? = nil
}

struct DirectPeerEndpoint: Codable, Sendable, Equatable, Identifiable {
    let nodeId: String
    let hostName: String
    let hostPlatform: String
    let lanAddr: String?
    let lanAddrs: [String]?
    var cloudManaged: Bool? = nil
    var accessMode: String? = nil
    var route: String? = nil
    var relayNodeId: String? = nil
    var relayRegion: String? = nil
    var lastRoute: String? = nil
    var disconnectStage: String? = nil
    var disconnectReason: String? = nil

    var id: String { nodeId }

    var relayDisplayLabel: String? {
        if let id = relayNodeId?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            return id
        }
        if let region = relayRegion?.trimmingCharacters(in: .whitespacesAndNewlines), !region.isEmpty {
            return region
        }
        return nil
    }

    var savedAddresses: [String] {
        var out: [String] = []
        if let primary = lanAddr, !primary.isEmpty {
            out.append(primary)
        }
        for addr in lanAddrs ?? [] where !addr.isEmpty && !out.contains(addr) {
            out.append(addr)
        }
        return out
    }
}

struct DirectReconnectResult: Codable, Sendable {
    let nodeId: String
    let lanAddr: String
    let lanAddrs: [String]
    let device: DeviceInfo
}

struct RemoteIdentity: Codable, Sendable, Equatable {
    let id: String
    let publicKey: String?
}

struct SpaceInfo: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let name: String
    let kind: String
}

struct AccountInfo: Codable, Sendable, Equatable {
    let hub: RemoteIdentity
    let userId: String
    let spaces: [SpaceInfo]
    let deviceId: String?
    let origin: String?
}

struct DeviceInfo: Codable, Sendable, Equatable, Identifiable {
    var node: PeerNodeInfo? = nil
    let id: String
    let spaceId: String
    let name: String
    let role: String
    let platform: String
    let online: Bool
    let desktopActive: Bool?
    let draining: Bool
    let revoked: Bool
    let lastSeen: Int64
    let version: Int64
    var route: String? = nil
    var rttMs: Int64? = nil
    var relayNodeId: String? = nil
    var relayRegion: String? = nil
    var accessMode: String? = nil
    var cloudManaged: Bool? = nil
    var lastRoute: String? = nil
    var disconnectStage: String? = nil
    var disconnectReason: String? = nil

    var isDesktopActive: Bool {
        online && desktopActive == true
    }

    var relayDisplayLabel: String? {
        if let id = relayNodeId?.trimmingCharacters(in: .whitespacesAndNewlines), !id.isEmpty {
            return id
        }
        if let region = relayRegion?.trimmingCharacters(in: .whitespacesAndNewlines), !region.isEmpty {
            return region
        }
        return nil
    }

    /// Compares all UI/projection-relevant device fields while ignoring heartbeat timestamps
    /// (`lastSeen`, `version`) and fluctuating latency (`rttMs`) so periodic Hub pings do not
    /// trigger full feed/timeline rebuilds.
    func isProjectionEqual(to other: DeviceInfo) -> Bool {
        id == other.id
            && spaceId == other.spaceId
            && name == other.name
            && role == other.role
            && platform == other.platform
            && online == other.online
            && desktopActive == other.desktopActive
            && draining == other.draining
            && revoked == other.revoked
            && route == other.route
            && relayNodeId == other.relayNodeId
            && relayRegion == other.relayRegion
            && accessMode == other.accessMode
            && cloudManaged == other.cloudManaged
            && disconnectStage == other.disconnectStage
            && disconnectReason == other.disconnectReason
            && node == other.node
    }
}

// MARK: - Archive Wire Contract (mirrors internal/remoteproto/types.go)

struct AvatarSource: Codable, Sendable, Equatable, Hashable {
    let kind: String // "lucide" | "emoji" | "monogram"
    let value: String?
    let color: String?
}

struct AvatarSpec: Codable, Sendable, Equatable, Hashable {
    let kind: String // "preset" | "image" | "lucide" | "emoji" | "monogram"
    let value: String?
    let color: String?
    var source: AvatarSource? = nil

    var recipe: AvatarSource? {
        if kind == "image" { return source }
        if kind == "lucide" || kind == "emoji" || kind == "monogram" {
            return AvatarSource(kind: kind, value: value, color: color)
        }
        return nil
    }
}

struct ModelOption: Codable, Sendable, Equatable, Identifiable, Hashable {
    let id: String
    var requiresVersion: String? = nil
    let name: String?
    let description: String?
    let resolvedModel: String?
    let efforts: [String]?
    let defaultEffort: String?
    let fast: Bool?
    let speeds: [String]?
    var images: Bool? = nil

    var availableSpeeds: [String] {
        let raw = (speeds?.isEmpty == false ? speeds! : (fast == true ? ["fast"] : []))
        var out: [String] = []
        if raw.contains("fast") || raw.contains("priority") { out.append("fast") }
        if raw.contains("ultrafast") { out.append("ultrafast") }
        return out
    }

    var displayName: String {
        if let name, !name.isEmpty { return name }
        return id
    }

    var compactDisplayName: String {
        compactModelDisplayName(displayName)
    }

    var subtitleText: String? {
        if let resolvedModel, !resolvedModel.isEmpty, resolvedModel.lowercased() != displayName.lowercased() {
            return resolvedModel
        }
        if let description, !description.isEmpty {
            return description
        }
        return nil
    }
}

struct ModelSelection: Codable, Sendable, Equatable, Hashable {
    var provider: String?
    var model: String?
    var effort: String?
    var fast: Bool?
    var speed: String?
    var permission: String?
}

struct ProfileSelectionSnapshot: Codable, Sendable, Equatable {
    var provider: String
    var model: String
    var effort: String
    var speed: String

    init(provider: String?, model: String?, effort: String?, speed: String?) {
        self.provider = (provider ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        self.model = (model ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
        self.effort = (effort ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        self.speed = Self.normalizeSpeed(speed)
    }

    static func normalizeSpeed(_ raw: String?) -> String {
        let s = (raw ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if s == "ultrafast" { return "ultrafast" }
        if s == "fast" || s == "priority" { return "fast" }
        return ""
    }
}

struct RememberedModelSelection: Codable, Sendable, Equatable {
    var provider: String
    var model: String
    var effort: String?
    var speed: String
    var baselineProfile: ProfileSelectionSnapshot?
    var permissions: [String: String]? = nil

    var asProfileSnapshot: ProfileSelectionSnapshot {
        ProfileSelectionSnapshot(provider: provider, model: model, effort: effort, speed: speed)
    }
}

struct RememberedSessionSelection: Codable, Sendable, Equatable {
    var provider: String
    var model: String
    var effort: String?
    var speed: String
    var permission: String? = nil
    var baseRunSequence: Int64

    func resolvedPermission(sessionProvider: String?, sessionPermission: String?) -> String? {
        permission ?? (!provider.isEmpty && provider == sessionProvider ? sessionPermission : nil)
    }
}

struct PersistedDraftAttachment: Codable, Sendable, Equatable, Identifiable {
    let id: UUID
    let fileName: String
    let isImage: Bool
    let uploaded: AttachmentRef
}

/// Persistent per-chat / per-topic / per-new-chat composer draft matching Desktop `composerDraft.ts`.
extension String {
    /// O(1) check on non-empty text: returns `true` on the first non-whitespace/newline scalar
    /// without allocating a trimmed copy of the string.
    var hasNonWhitespace: Bool {
        for scalar in unicodeScalars {
            if scalar.value <= 0x20 {
                if scalar.value != 0x20 && scalar.value != 0x0A && scalar.value != 0x0D && scalar.value != 0x09 && scalar.value != 0x0B && scalar.value != 0x0C {
                    return true
                }
            } else if !CharacterSet.whitespacesAndNewlines.contains(scalar) {
                return true
            }
        }
        return false
    }

    /// Trims leading and trailing whitespace/newlines with zero allocation when already trimmed.
    var trimmedFast: String {
        guard let first = unicodeScalars.first, let last = unicodeScalars.last else { return self }
        let needsLead = (first.value <= 0x20 && (first.value == 0x20 || first.value == 0x0A || first.value == 0x0D || first.value == 0x09 || first.value == 0x0B || first.value == 0x0C))
            || (first.value > 0x20 && CharacterSet.whitespacesAndNewlines.contains(first))
        let needsTrail = (last.value <= 0x20 && (last.value == 0x20 || last.value == 0x0A || last.value == 0x0D || last.value == 0x09 || last.value == 0x0B || last.value == 0x0C))
            || (last.value > 0x20 && CharacterSet.whitespacesAndNewlines.contains(last))
        if !needsLead && !needsTrail { return self }
        return trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

extension ArchiveRecord {
    /// For an active (`running` / `starting`) run snapshot arriving from a `:chat:` checkpoint
    /// or HTTP poll, preserves any already-streamed item text that strictly extends the incoming
    /// prefix so older checkpoints never jump live streaming backwards or break UTF-16 delta offsets.
    func preservingLongerStreamingText(from existing: ArchiveRecord) -> ArchiveRecord {
        guard kind == "run", existing.kind == "run",
              id == existing.id,
              superseded != true, existing.superseded != true,
              (status == "running" || status == "starting"),
              (existing.status == "running" || existing.status == "starting"),
              var nextItems = items, !nextItems.isEmpty,
              let prevItems = existing.items, !prevItems.isEmpty else {
            return self
        }
        var mutated = false
        for i in nextItems.indices {
            let item = nextItems[i]
            guard (item.status == "running" || item.status == "starting"),
                  (item.kind == "text" || item.kind == "reasoning") else {
                continue
            }
            guard let prevItem = prevItems.first(where: { $0.id == item.id && $0.kind == item.kind }),
                  let existingText = prevItem.text else {
                continue
            }
            let incomingText = item.text ?? ""
            if existingText.count > incomingText.count && existingText.hasPrefix(incomingText) {
                nextItems[i].text = existingText
                mutated = true
            }
        }
        guard mutated else { return self }
        var copy = self
        copy.items = nextItems
        return copy
    }

    /// Returns updated running `text`/`reasoning` items if `self` differs from `previous`
    /// ONLY in `updatedAt` and non-empty `text` updates on already-visible running items.
    /// Returns `nil` if any structural field or item changed.
    func runningTextOnlyDiff(from previous: ArchiveRecord) -> [(itemId: String, kind: String, text: String)]? {
        guard kind == "run", previous.kind == "run",
              id == previous.id,
              status == "running", previous.status == "running",
              let prevItems = previous.items,
              let nextItems = items,
              prevItems.count == nextItems.count else {
            return nil
        }
        var diffs: [(itemId: String, kind: String, text: String)] = []
        var normalized = self
        normalized.updatedAt = previous.updatedAt
        var normItems = nextItems
        for i in nextItems.indices {
            let p = prevItems[i]
            let n = nextItems[i]
            guard p.id == n.id, p.kind == n.kind, p.status == n.status else { return nil }
            if p.text != n.text {
                guard n.status == "running",
                      (n.kind == "text" || n.kind == "reasoning"),
                      let pt = p.text, pt.hasNonWhitespace,
                      let nt = n.text, nt.hasNonWhitespace else {
                    return nil
                }
                diffs.append((n.id, n.kind, nt))
                normItems[i].text = p.text
            }
        }
        guard !diffs.isEmpty else { return nil }
        normalized.items = normItems
        return normalized == previous ? diffs : nil
    }

    /// Returns true when a running topic run only changed internal non-visible steps
    /// (`tool`, `reasoning`, `plan`, `subagent`, `stepCount`, `updatedAt`) without changing
    /// status, error, selection, notifications, or any visible `text`/`user`/`question` items
    /// displayed by the parent chat timeline's topic card or embedded delegation summary.
    func isTopicInternalStepOnlyUpdate(from previous: ArchiveRecord) -> Bool {
        guard kind == "run", previous.kind == "run",
              id == previous.id,
              status == "running", previous.status == "running",
              superseded != true, previous.superseded != true,
              error == previous.error,
              text == previous.text,
              model == previous.model,
              effort == previous.effort,
              fast == previous.fast,
              speed == previous.speed,
              provider == previous.provider,
              permission == previous.permission,
              sequence == previous.sequence,
              unreadSequence == previous.unreadSequence,
              delegationReceipts == previous.delegationReceipts,
              notifications == previous.notifications,
              createdAgents == previous.createdAgents,
              createdTopics == previous.createdTopics else {
            return false
        }
        let prevVisible = (previous.items ?? []).filter { $0.kind == "text" || $0.kind == "user" || $0.kind == "question" }
        let nextVisible = (items ?? []).filter { $0.kind == "text" || $0.kind == "user" || $0.kind == "question" }
        return prevVisible == nextVisible
    }
}

struct ComposerDraft: Codable, Sendable, Equatable {
    var text: String = ""
    var composeNewTopic: Bool = false
    var side: Bool? = nil
    var workingCopyId: String? = nil
    var references: [MessageReference] = []
    var attachments: [PersistedDraftAttachment] = []
    var afterRunIds: [String]? = nil
    var comparisonSlots: [ComparisonDraftSlot]? = nil
    var comparisonMode: String? = nil
    var comparisonAgents: [String]? = nil
    var comparisonSharedScope: Bool? = nil
    var updatedAt: TimeInterval = 0
    var permission: String? = nil
    var permissionProvider: String? = nil

    var effectiveComparisonSlots: [ComparisonDraftSlot]? {
        if let slots = comparisonSlots { return slots }
        if let agents = comparisonAgents {
            return agents.enumerated().map { idx, aid in
                ComparisonDraftSlot(id: "legacy-\(idx)-\(aid)", agentId: aid)
            }
        }
        return nil
    }

    var hasInput: Bool {
        text.hasNonWhitespace
            || !attachments.isEmpty
            || !references.isEmpty
    }

    func shouldPersist(isChatComposer: Bool) -> Bool {
        if hasInput { return true }
        if side == true || afterRunIds != nil || comparisonSlots != nil || comparisonAgents != nil { return true }
        if isChatComposer && (composeNewTopic || workingCopyId != nil || permission != nil) { return true }
        return false
    }

    func sameContent(as other: ComposerDraft) -> Bool {
        text == other.text
            && composeNewTopic == other.composeNewTopic
            && side == other.side
            && workingCopyId == other.workingCopyId
            && references == other.references
            && attachments == other.attachments
            && afterRunIds == other.afterRunIds
            && comparisonSlots == other.comparisonSlots
            && comparisonMode == other.comparisonMode
            && comparisonAgents == other.comparisonAgents
            && comparisonSharedScope == other.comparisonSharedScope
            && permission == other.permission
            && permissionProvider == other.permissionProvider
    }

    var previewText: String {
        if !text.isEmpty {
            var result = ""
            result.reserveCapacity(min(text.utf8.count, 128))
            var count = 0
            var pendingSpace = false
            var truncated = false
            for ch in text {
                if ch.isWhitespace || ch.isNewline {
                    if count > 0 { pendingSpace = true }
                    continue
                }
                if pendingSpace {
                    if count >= 120 { truncated = true; break }
                    result.append(" ")
                    count += 1
                    pendingSpace = false
                }
                if count >= 120 { truncated = true; break }
                result.append(ch)
                count += 1
            }
            if count > 0 {
                return truncated ? result + "…" : result
            }
        }
        if !attachments.isEmpty {
            if attachments.count == 1 {
                return L("附件：\(attachments[0].fileName)", "Attachment: \(attachments[0].fileName)")
            }
            return L("\(attachments.count) 个附件", "\(attachments.count) attachments")
        }
        if let firstRef = references.first {
            let prefix = firstRef.kind == "skill" ? "$" : "@"
            return "\(prefix)\(firstRef.name)"
        }
        return ""
    }
}

enum AttachmentLimits {
    static let maxFileBytes: Int64 = 200 << 20
    static let maxTotalBytes: Int64 = 400 << 20
    static let maxImageBytes: Int64 = 5 << 20
    static let maxImageTotalBytes: Int64 = 20 << 20
    static let maxOfflineBytes: Int64 = 20 << 20
    static let maxCount = 8

    static let videoExtensions: Set<String> = ["avi", "m4v", "mkv", "mov", "mp4", "ogv", "webm"]
    static let imageExtensions: Set<String> = ["png", "jpg", "jpeg", "webp", "gif", "heic", "heif", "bmp", "avif"]

    static func isVideo(mediaType: String?, fileName: String) -> Bool {
        if let raw = mediaType?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(), !raw.isEmpty {
            let base = raw.split(separator: ";", maxSplits: 1).first.map(String.init)?.trimmingCharacters(in: .whitespaces) ?? raw
            if base == "video/mp2t" || base == "video/vnd.dlna.mpeg-tts" {
                return false
            }
            if base.hasPrefix("video/") {
                return true
            }
            if base != "application/octet-stream" {
                return false
            }
        }
        let ext = (fileName as NSString).pathExtension.lowercased()
        return videoExtensions.contains(ext)
    }
}

struct AttachmentRef: Codable, Sendable, Equatable, Identifiable, Hashable {
    let id: String
    let name: String
    let mediaType: String?
    let size: Int64?

    var isImage: Bool {
        (mediaType ?? "").hasPrefix("image/")
    }

    var isVideo: Bool {
        AttachmentLimits.isVideo(mediaType: mediaType, fileName: name)
    }

    var isHTML: Bool {
        if let media = mediaType?.lowercased(),
           media == "text/html" || media.hasPrefix("text/html;") {
            return true
        }
        let ext = (name as NSString).pathExtension.lowercased()
        return ext == "html" || ext == "htm"
    }
}

struct AttachmentUploadRequest: Codable, Sendable, Equatable {
    let chatId: String?
    let agentId: String?
    let name: String
    let data: String
}

struct NativeAttachmentUploadRequest: Codable, Sendable {
    let transferId: String
    let deviceId: String
    let chatId: String
    let agentId: String
    let name: String
    let path: String
}

struct NativeAttachmentDownloadRequest: Codable, Sendable {
    let transferId: String
    let deviceId: String
    let attachmentId: String
    let destPath: String
}

struct DownloadedFileResult: Codable, Sendable {
    let path: String
    let contentType: String
    let size: Int64
}

struct TransferProgressEvent: Codable, Sendable {
    let transferId: String
    let direction: String
    let done: Int64
    let total: Int64
}

struct TerminalSnippet: Codable, Sendable, Equatable, Hashable {
    var terminalId: String? = nil
    var cwd: String? = nil
    var command: String? = nil
    var exitCode: Int? = nil
    let text: String
    var lines: Int? = nil
    var truncated: Bool? = nil
    var sensitiveHint: Bool? = nil
}

struct MessageReference: Codable, Sendable, Equatable, Hashable, Identifiable {
    let kind: String // "topic" | "chat" | "agent" | "skill" | "terminalOutput"
    let name: String
    let refId: String?
    let path: String?
    let provider: String?
    let description: String?
    let argumentHint: String?
    let start: Int?
    let end: Int?
    var deviceId: String? = nil
    var deviceName: String? = nil
    var terminal: TerminalSnippet? = nil

    enum CodingKeys: String, CodingKey {
        case kind, name, path, provider, description, argumentHint, start, end, deviceId, deviceName, terminal
        case refId = "id"
    }

    var id: String {
        if kind == "terminalOutput" {
            return "\(kind):\(terminal?.terminalId ?? name):\(textHash)"
        }
        if let dev = deviceId, !dev.isEmpty {
            return "\(kind):\(dev):\(refId ?? path ?? name)"
        }
        return "\(kind):\(refId ?? path ?? name)"
    }

    private var textHash: Int {
        var hasher = Hasher()
        hasher.combine(name)
        hasher.combine(terminal?.text ?? "")
        return hasher.finalize()
    }
}

struct MentionCandidate: Identifiable, Equatable, Sendable {
    let reference: MessageReference
    let activityAt: String?

    var id: String { reference.id }
}

struct SlashCommandOption: Codable, Sendable, Equatable, Hashable, Identifiable {
    let name: String
    let description: String?
    let argumentHint: String?

    var id: String { name }
}

struct ProviderCapabilities: Codable, Sendable, Equatable, Hashable {
    var steering: Bool?
    var images: Bool?
    var files: Bool?
    var mcp: Bool?
    var skills: Bool?
    var resume: Bool?
    var fork: Bool?
    var forkTurn: Bool?
}

struct PermissionOption: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String?
    let description: String?
    let mode: String?
    let nextTurnOnly: Bool?

    init(
        id: String,
        name: String? = nil,
        description: String? = nil,
        mode: String? = nil,
        nextTurnOnly: Bool? = nil
    ) {
        self.id = id
        self.name = name
        self.description = description
        self.mode = mode
        self.nextTurnOnly = nextTurnOnly
    }
}

struct PermissionResolution: Codable, Sendable, Equatable, Hashable {
    var permission: String? = nil
    let status: String
}

struct ProviderCatalog: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    let type: String
    let pluginId: String?
    var models: [ModelOption]?
    let commands: [SlashCommandOption]?
    var capabilities: ProviderCapabilities? = nil
    var permissions: [PermissionOption]? = nil
    var legacyPermissions: [PermissionOption]? = nil
    var defaultPermission: String? = nil
    var policyPermissions: [String: String]? = nil
    var policyResolutions: [String: PermissionResolution]? = nil
}

struct ComposerMeta: Codable, Sendable, Equatable {
    let providers: [ProviderCatalog]
    let starredModels: [String: [String]]
    let skills: [MessageReference]
    var providerErrors: [String: String]? = nil
}

struct DirectoryGroup: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let name: String
    let state: String?
}

struct WorkspaceRoot: Codable, Sendable, Equatable, Hashable, Identifiable {
    static let hostID = "__lever_host__"

    let id: String
    let path: String

    var isHost: Bool {
        id == Self.hostID
    }

    static func host(path: String) -> WorkspaceRoot {
        WorkspaceRoot(id: hostID, path: path)
    }

    var displayName: String {
        if path == "/" || path == "~" {
            return path
        }
        let trimmed = path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        if let last = trimmed.split(separator: "/").last, !last.isEmpty {
            return String(last)
        }
        return path.isEmpty ? id : path
    }
}

struct CitationSource: Codable, Sendable, Equatable, Hashable {
    let title: String?
    let url: String
}

struct Citation: Codable, Sendable, Equatable, Hashable {
    let offset: Int
    let sources: [CitationSource]
}

struct RunItemMessage: Codable, Sendable, Equatable {
    let id: String
    let input: String
    let attachments: [AttachmentRef]?
    let references: [MessageReference]?
    let createdAt: String?
}

struct SubagentActivity: Codable, Sendable, Equatable {
    var model: String? = nil
    let prompt: String?
    let progress: String?
    let startedAt: String?
    let finishedAt: String?
}

struct RunItemImageFile: Codable, Sendable, Equatable, Hashable, Identifiable {
    let path: String
    let name: String?

    var id: String { path }

    var displayName: String {
        if let name, !name.isEmpty { return name }
        let last = (path as NSString).lastPathComponent
        return last.isEmpty ? L("截图", "Screenshot") : last
    }
}

struct RunItem: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let kind: String
    let title: String?
    var text: String?
    let truncated: Bool?
    var status: String? = nil
    var message: RunItemMessage? = nil
    var subagent: SubagentActivity? = nil
    var citations: [Citation]? = nil
    var imageFiles: [RunItemImageFile]? = nil
    var detailIds: [String]? = nil
    var phase: String? = nil

    var streamsText: Bool {
        status == "running" && (kind == "text" || kind == "reasoning" || kind == "tool" || kind == "plan")
    }

    var isFinalPhase: Bool {
        phase == "final"
    }

    var displayText: String {
        if let text, text.hasNonWhitespace { return text }
        return message?.input ?? ""
    }

    var displayAttachments: [AttachmentRef] {
        message?.attachments ?? []
    }
}

struct RunDependency: Codable, Sendable, Equatable, Hashable, Identifiable {
    let runId: String
    let sessionId: String
    let chatId: String
    let agentId: String
    let topic: Bool?
    let title: String
    let status: String
    let blocked: Bool?

    var id: String { runId }
}

struct ComparisonOrigin: Codable, Sendable, Equatable, Hashable {
    let id: String
    let chatId: String
    let modelName: String?
    let slotIndex: Int?
    let isolated: Bool?
}

struct ComparisonDecision: Codable, Sendable, Equatable, Hashable {
    let status: String
    let winnerSessionId: String?
    let strategy: String?
    let decidedAt: String?
    let cleanedWorktrees: Int?
}

struct ComparisonRecord: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let chatId: String
    let sequence: Int64
    let sessionIds: [String]
    let message: RunItemMessage
    let mode: String?
    let decision: ComparisonDecision?
}

struct ComparisonSelectionPayload: Codable, Sendable, Equatable {
    var provider: String
    var model: String
    var effort: String
    var fast: Bool
    var speed: String?
    var permission: String?
    var modelName: String?
}

struct ComparisonContenderPayload: Codable, Sendable, Equatable {
    var agentId: String
    var selection: ComparisonSelectionPayload
}

struct ComparisonDraftSlot: Codable, Sendable, Equatable, Identifiable {
    var id: String
    var agentId: String
    var providerId: String?
    var modelId: String?
    var effort: String?
    var speed: String?
    var permission: String?
}

struct ComparisonCreateBody: Encodable, Sendable {
    var commandId: String
    var chatId: String
    var agentId: String?
    var agentIds: [String]?
    var contenders: [ComparisonContenderPayload]?
    var mode: String?
    var sharedScope: Bool?
    var selections: [String: ComparisonSelectionPayload]?
    var text: String
    var attachmentIds: [String]?
    var references: [MessageReference]?
}

struct ComparisonAdoptPreflight: Decodable, Sendable, Equatable {
    let comparisonId: String
    let sessionId: String
    let canApplyToBase: Bool
    let applyBlocker: String?
    let canKeepWorktree: Bool
    let keepBlocker: String?
    let recommendedAction: String
    let hasChanges: Bool
    let filesChanged: Int?
    let fastForward: Bool?
}

struct ComparisonAdoptBody: Encodable, Sendable {
    var sessionId: String
    var strategy: String?
}

struct ComparisonScopeInfo: Decodable, Sendable, Equatable {
    let hasGitRepo: Bool
    let dirty: Bool
    let headShort: String?
    let hasSetup: Bool
}

struct ComparisonResultItem: Equatable, Identifiable {
    let session: ArchiveRecord
    let run: ArchiveRecord
    let requests: [ArchiveRecord]
    let workingCopyState: String?
    let workingCopyError: String?

    var id: String { session.id }
}

struct WaitableRunCandidate: Equatable, Identifiable {
    let run: ArchiveRecord
    let title: String
    let agent: ArchiveRecord?
    let chatTitle: String?
    let directoryLabel: String
    let sameScope: Bool

    var id: String { run.id }
}

struct FileStat: Codable, Sendable, Equatable, Hashable {
    let name: String
    let additions: Int
    let deletions: Int
}

struct DiffSummary: Codable, Sendable, Equatable, Hashable {
    let files: Int?
    let additions: Int?
    let deletions: Int?
}

// MARK: - Agent Profile & Delegation Contracts

struct CreatedAgentRef: Codable, Sendable, Equatable, Hashable, Identifiable {
    let agentId: String
    let name: String
    let requestKey: String?

    var id: String { "\(agentId):\(requestKey ?? name)" }
}

struct CreatedTopicRef: Codable, Sendable, Equatable, Hashable, Identifiable {
    let sessionId: String
    let chatId: String
    let title: String
    let requestKey: String?

    var id: String { "\(sessionId):\(requestKey ?? title)" }
}

struct TopicOpening: Codable, Sendable, Equatable, Hashable {
    let brief: String
    let originRunId: String?
    let originSessionId: String?
    let originTopic: Bool?

    var trimmedBrief: String {
        brief.trimmingCharacters(in: .whitespacesAndNewlines)
    }
}

struct SessionHandoff: Codable, Sendable, Equatable, Hashable {
    let sessionId: String
    let kind: String
    let upToSequence: Int64
    let upToRunId: String?
    let mode: String?
    let turnCount: Int?
}

struct ContextReset: Codable, Sendable, Equatable, Identifiable {
    let id: String
    var epoch: Int? = nil
    var mode: String? = nil // "summary" | "clear"
    var trigger: String? = nil // "manual" | "idle"
    var afterSequence: Int64 = 0
    var afterRunId: String? = nil
    var summary: String? = nil
    var bullets: [String]? = nil
    var createdAt: String? = nil
}

struct ContextResetInput: Encodable {
    let mode: String
    let expectEpoch: Int
}

struct ContextResetResult: Decodable {
    let session: PeerIndex.Session
    let reset: ContextReset
}

struct UndoContextResetInput: Encodable {
    let resetId: String
}

struct ForkSessionInput: Encodable {
    let upToRunId: String?
    let workingCopyId: String?
}

struct ForkSessionViewResponse: Decodable {
    let session: PeerIndex.Session
}

struct InheritedRunsResponse: Decodable {
    let runs: [PeerHistory.Run]
    let total: Int
    let truncated: Bool?
}

struct DelegationRuleSpec: Codable, Sendable, Equatable, Hashable, Identifiable {
    var deviceId: String? = nil
    var agentId: String
    var confirm: Bool = false

    var id: String { "\(deviceId ?? ""):\(agentId)" }
}

struct PermissionSettingsSpec: Codable, Sendable, Equatable {
    var defaultMode: String = "auto" // "auto" | "yolo"
    var needsSetup: Bool? = nil

    var effectiveDefaultMode: String {
        defaultMode == "yolo" ? "yolo" : "auto"
    }

    var isYOLO: Bool {
        effectiveDefaultMode == "yolo"
    }
}

struct DelegationSettingsSpec: Codable, Sendable, Equatable {
    var defaultPolicy: String = "none" // "none" | "all"
    var maxDepth: Int? = nil
    var maxConcurrent: Int? = nil
    var visibility: String? = nil // "silent" | "running" | "always"
    var chatMode: String? = nil // "single" | "bySender" | "newChat"
    var waitMode: String? = nil // "async" | "auto"

    var effectiveVisibility: String {
        switch visibility {
        case "silent", "running", "always":
            return visibility!
        default:
            return "silent"
        }
    }

    var effectiveChatMode: String {
        switch chatMode {
        case "single", "bySender", "newChat":
            return chatMode!
        default:
            return "single"
        }
    }

    var effectiveWaitMode: String {
        switch waitMode {
        case "async", "auto":
            return waitMode!
        default:
            return "async"
        }
    }

    var effectiveMaxDepth: Int {
        max(1, min(maxDepth ?? 1, 3))
    }

    var effectiveMaxConcurrent: Int {
        if let c = maxConcurrent, (1...20).contains(c) {
            return c
        }
        return 5
    }
}

struct SharedScopeSpec: Codable, Sendable, Equatable, Hashable {
    var hubId: String? = nil
    var spaceId: String? = nil
}

struct DelegationSenderSpec: Codable, Sendable, Equatable, Hashable {
    var deviceId: String? = nil
    var deviceName: String? = nil
    var agentId: String
    var agentName: String? = nil

    var displayLabel: String {
        let aName = (agentName?.isEmpty == false) ? agentName! : L("协作 Agent", "Collaborator")
        if let dName = deviceName, !dName.isEmpty {
            return "\(aName) · \(dName)"
        }
        return aName
    }
}

struct DelegationTargetSpec: Codable, Sendable, Equatable, Hashable {
    var chatId: String
    var sessionId: String
    var runId: String
    var topic: Bool? = nil
    var hubId: String? = nil
    var spaceId: String? = nil
    var deviceId: String? = nil
    var deviceName: String? = nil
    var agentId: String
    var agentName: String? = nil
    var title: String

    var isRemote: Bool {
        if let dev = deviceId, !dev.isEmpty { return true }
        return false
    }

    var displayAgentName: String {
        if let n = agentName, !n.isEmpty { return n }
        return title.isEmpty ? L("协作 Agent", "Collaborator") : title
    }
}

struct DelegationReceiptSpec: Codable, Sendable, Equatable, Hashable, Identifiable {
    var subagentModel: String? = nil
    var delegationId: String
    var hubId: String? = nil
    var spaceId: String? = nil
    var deviceId: String? = nil
    var deviceName: String? = nil
    var agentId: String
    var agentName: String
    var chatId: String
    var sessionId: String
    var topic: Bool? = nil
    var runId: String
    var turn: Int? = nil
    var status: String
    var title: String? = nil
    var summary: String? = nil
    var error: String? = nil

    var id: String { "\(delegationId):\(runId):\(turn ?? 0)" }

    var isRemote: Bool {
        if let dev = deviceId, !dev.isEmpty { return true }
        return false
    }
}

struct AdminBrowseRoot: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    var path: String? = nil
}

struct AdminFileEntry: Codable, Sendable, Equatable, Hashable, Identifiable {
    let name: String
    let path: String
    let directory: Bool
    let size: Int64?

    var id: String { path }
}

struct AdminProviderChoice: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    let type: String
    let available: Bool
    let capabilities: ProviderCapabilities?
}

struct AdminSkillChoice: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    let title: String?
    let description: String
    var path: String? = nil
    var selected: Bool? = nil
    var disabled: Bool? = nil
    var autoLoaded: Bool? = nil
    var source: String? = nil
    var originKind: String? = nil
    var disableModelInvocation: Bool? = nil

    var selectionKey: String {
        if let path, !path.isEmpty { return path }
        return id
    }

    var displayTitle: String {
        if let title, !title.isEmpty { return title }
        return name
    }

    var localizedSourceLabel: String? {
        switch originKind {
        case "managed":
            return L("托管", "Managed")
        case "subscribed":
            return (source?.isEmpty == false) ? source : L("订阅", "Subscribed")
        case "scope":
            return (source?.isEmpty == false) ? source : L("项目", "Project")
        case "user":
            return (source?.isEmpty == false) ? source : L("全局", "Global")
        case "external":
            return (source?.isEmpty == false) ? source : L("外部", "External")
        default:
            return (source?.isEmpty == false) ? source : nil
        }
    }
}

struct AdminProjectChoice: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    let roots: [WorkspaceRoot]?
    let primaryRootId: String?
}

struct RemoteWorkingCopySpec: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let name: String
    let state: String?
    let busy: Bool?
}

struct RemoteAgentTargetSpec: Codable, Sendable, Equatable, Hashable, Identifiable {
    let hubId: String?
    let spaceId: String?
    let deviceId: String
    let deviceName: String
    let online: Bool
    let draining: Bool?
    let agentId: String
    let name: String
    let avatar: String?
    let description: String?
    let provider: String?
    let model: String?
    let permissionMode: String?
    let defaultBusy: Bool?
    let workingCopies: [RemoteWorkingCopySpec]?

    var id: String { "\(deviceId):\(agentId)" }
}

struct PeerRootInput: Encodable, Sendable, Equatable, Hashable, Identifiable {
    var id: String
    var rootId: String? = nil
    var directory: String? = nil
    var path: String? = nil
    var displayLabel: String = ""

    enum CodingKeys: String, CodingKey {
        case id, path
    }
}

struct ModelTargetSpec: Codable, Sendable, Hashable {
    var provider: String
    var model: String
}

struct PeerAgentProfileBody: Encodable, Sendable {
    // PATCH distinguishes omitted (unchanged) from explicit null (reset).
    var backgroundTopicModel: ModelTargetSpec?? = nil
    var subagentModel: ModelTargetSpec?? = nil
    var description: String? = nil
    var instructions: String? = nil
    var provider: String? = nil
    var model: String? = nil
    var effort: String? = nil
    var fast: Bool? = nil
    var speed: String? = nil
    var permission: String? = nil
    var projectId: String? = nil
    var roots: [PeerRootInput]? = nil
    var primaryRootId: String? = nil
    var skills: [String]? = nil
    var disabledSkills: [String]? = nil
    var delegationPolicy: String? = nil
    var delegations: [DelegationRuleSpec]? = nil
    var acceptDelegations: Bool? = nil
    var allowRemoteDelegation: Bool? = nil
    var maxDelegationDepth: Int? = nil
    var delegationWaitMode: String? = nil
    var memoryEnabled: Bool? = nil
    var memoryIsolateExternal: Bool? = nil
    var disableNativeMemory: Bool? = nil
}

struct MemorySuggestionItem: Codable, Equatable, Identifiable, Sendable {
    var id: String
    var action: String
    var text: String
    var oldText: String? = nil
    var reason: String? = nil
    var chatId: String? = nil
    var sessionId: String? = nil
    var sessionTitle: String? = nil
    var runId: String? = nil
    var createdAt: String
}

struct MemoryAutoUpdateItem: Codable, Equatable, Sendable {
    var runId: String? = nil
    var chatId: String? = nil
    var sessionId: String? = nil
    var updatedAt: String
    var previousContent: String
    var addedLines: [String]? = nil
    var removedLines: [String]? = nil
}

struct AgentMemoryPayload: Codable, Equatable, Sendable {
    var content: String
    var bytes: Int
    var maxBytes: Int
    var truncated: Bool? = nil
    var lastReviewedAt: String? = nil
    var pending: [MemorySuggestionItem]? = nil
    var ignored: [String]? = nil
    var lastAutoUpdate: MemoryAutoUpdateItem? = nil
}

struct AgentMemoryUpdateBody: Encodable, Sendable {
    var content: String
}

struct MemorySuggestionActionBody: Encodable, Sendable {
    var action: String
    var text: String? = nil
}

struct MemoryIgnoredRemoveBody: Encodable, Sendable {
    var text: String
}

struct MemoryAutoUpdateActionBody: Encodable, Sendable {
    var action: String
    var line: String? = nil
    var ignore: Bool? = nil
}

struct PeerAgentEditBody: Encodable, Sendable {
    var updatedAt: String? = nil
    var avatar: AvatarSpec? = nil
    var localOnly: Bool? = nil
    var name: String? = nil
    var archived: Bool? = nil
    var profile: PeerAgentProfileBody? = nil
}

struct RequestOption: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let name: String
    let description: String?
    let preview: String?
    let recommended: Bool?
    let allow: Bool?

    init(
        id: String,
        name: String,
        description: String? = nil,
        preview: String? = nil,
        recommended: Bool? = nil,
        allow: Bool? = nil
    ) {
        self.id = id
        self.name = name
        self.description = description
        self.preview = preview
        self.recommended = recommended
        self.allow = allow
    }
}

extension RequestOption {
    private enum WireKey: String, CodingKey { case id, name, label, description, preview, recommended, allow }
    init(from decoder: Decoder) throws {
        let fields = try decoder.container(keyedBy: WireKey.self)
        id = try fields.decode(String.self, forKey: .id)
        name = try fields.decodeIfPresent(String.self, forKey: .name) ?? fields.decode(String.self, forKey: .label)
        description = try fields.decodeIfPresent(String.self, forKey: .description)
        preview = try fields.decodeIfPresent(String.self, forKey: .preview)
        recommended = try fields.decodeIfPresent(Bool.self, forKey: .recommended)
        allow = try fields.decodeIfPresent(Bool.self, forKey: .allow)
    }
}

struct RequestQuestion: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let header: String?
    let text: String
    let multiple: Bool?
    var allowAttachments: Bool? = nil
    let allowCustom: Bool?
    let required: Bool?
    let initialAnswer: String?
    let placeholder: String?
    let inputType: String?
    let secret: Bool?
    let options: [RequestOption]?

    var isRequired: Bool { required ?? true }
    var allowsCustom: Bool { allowCustom ?? true }
}

struct RequestAnswer: Codable, Sendable, Equatable {
    let allow: Bool
    let optionId: String?
    let answers: [String: [String]]?
    var attachmentIds: [String: [String]]? = nil
}

struct RequestClarification: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let question: String
    let answer: String?
    let status: String
    let error: String?
    let createdAt: String
    let answeredAt: String?
}

struct MessageQuote: Codable, Sendable, Equatable, Hashable {
    let runId: String
    let role: String
    let author: String
    let text: String
}

struct ChannelTurnSpec: Codable, Sendable, Equatable {
    let status: String?
}

struct ChannelRetryBody: Encodable, Sendable {
    let confirmUnknown: Bool?
}

struct ChannelSummarySpec: Codable, Sendable, Equatable, Identifiable {
    var id: String { pluginId.isEmpty ? channel : pluginId }
    let channel: String
    let pluginId: String
    let name: String
    let mode: String
    let readOnly: Bool?
    let enabled: Bool
    let configured: Bool
    let connection: String
    let builtinIcon: String?
    let hasIcon: Bool?
    let botCount: Int?
    let onlineCount: Int?
    let error: String?
}

struct ScriptDecisionOption: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let label: String
    let description: String?
    let style: String?
}

struct ScriptDecision: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let ref: String?
    let kind: String
    let title: String
    let body: String?
    let source: String?
    let options: [ScriptDecisionOption]?
    let status: String
    let allow: Bool?
    let selected: String?
    let note: String?
    let createdAt: String
    let answeredAt: String?
    let expiresAt: String?
}

struct ScriptDecisionAnswer: Encodable, Sendable {
    let allow: Bool
    let selected: String?
    let note: String?
}

struct SessionEvidence: Codable, Sendable, Equatable, Identifiable {
    let key: String
    var kind: String?
    var label: String
    var status: String?
    var summary: String?
    var url: String?
    var source: String?
    var updatedAt: String?

    var id: String { key }
    var effectiveStatus: String { status?.isEmpty == false ? status! : "info" }
    var effectiveKind: String { kind?.isEmpty == false ? kind! : "link" }

    var httpURL: URL? {
        guard let raw = url?.trimmingCharacters(in: .whitespacesAndNewlines),
              let parsed = URL(string: raw),
              let scheme = parsed.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              parsed.host?.isEmpty == false else {
            return nil
        }
        return parsed
    }

    var isLocalhostURL: Bool {
        guard let host = httpURL?.host?.lowercased() else { return false }
        return host == "localhost" || host == "127.0.0.1" || host == "::1" || host == "[::1]"
    }

    static func sorted(_ items: [SessionEvidence]?) -> [SessionEvidence] {
        guard let items, !items.isEmpty else { return [] }
        func rank(_ status: String) -> Int {
            switch status {
            case "failed": return 0
            case "running": return 1
            case "pending": return 2
            case "passed": return 3
            default: return 4
            }
        }
        return items.sorted { a, b in
            let ra = rank(a.effectiveStatus)
            let rb = rank(b.effectiveStatus)
            if ra != rb { return ra < rb }
            return (a.updatedAt ?? "") > (b.updatedAt ?? "")
        }
    }

    private static let urlLabelPatterns: [(NSRegularExpression, @Sendable (String) -> String)] = [
        (try! NSRegularExpression(pattern: #"(?i)/(?:pull|pulls|merge_requests)/(\d+)(?:/|$)"#), { "PR #\($0)" }),
        (try! NSRegularExpression(pattern: #"(?i)/issues/(\d+)(?:/|$)"#), { "Issue #\($0)" }),
        (try! NSRegularExpression(pattern: #"(?i)/actions/runs/(\d+)(?:/|$)"#), { id in
            "CI #\(id.count > 4 ? String(id.suffix(4)) : id)"
        }),
    ]
    private static let ipv4Regex = try! NSRegularExpression(pattern: #"^(\d{1,3}\.){3}\d{1,3}$"#)

    static func deriveLabel(from raw: String) -> String {
        func truncate(_ s: String, max: Int = 36) -> String {
            guard s.count > max else { return s }
            return String(s.prefix(max - 1)) + "…"
        }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return "" }
        let lower = trimmed.lowercased()
        if lower.hasPrefix("http://") || lower.hasPrefix("https://"),
           let parsed = URL(string: trimmed) {
            let path = parsed.path
            for (regex, format) in Self.urlLabelPatterns {
                if let match = regex.firstMatch(in: path, range: NSRange(path.startIndex..., in: path)),
                   match.numberOfRanges > 1,
                   let range = Range(match.range(at: 1), in: path) {
                    return format(String(path[range]))
                }
            }
            let lowerHost = (parsed.host ?? "").lowercased()
            let rawHost = lowerHost.hasPrefix("www.") ? String(lowerHost.dropFirst(4)) : lowerHost
            let isLocalOrIP = rawHost == "localhost"
                || Self.ipv4Regex.firstMatch(in: rawHost, range: NSRange(rawHost.startIndex..., in: rawHost)) != nil
                || rawHost.contains(":")
            let host = (isLocalOrIP && parsed.port != nil) ? "\(rawHost):\(parsed.port!)" : rawHost
            let lastSeg = path.split(separator: "/").last.map(String.init) ?? ""
            let decodedSeg = lastSeg.removingPercentEncoding.flatMap { seg in
                seg.contains(where: { $0 == "\r" || $0 == "\n" || $0 == "\0" }) ? nil : seg
            } ?? lastSeg
            if !decodedSeg.isEmpty && decodedSeg.count <= 20 {
                let shortHost: String
                if !isLocalOrIP, let dot = host.firstIndex(of: ".") {
                    shortHost = String(host[..<dot])
                } else {
                    shortHost = host
                }
                if !shortHost.isEmpty {
                    return truncate("\(shortHost) / \(decodedSeg)")
                }
            }
            return truncate(host.isEmpty ? trimmed : host)
        }
        let normalized = trimmed
            .replacingOccurrences(of: "\\", with: "/")
            .trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let base = normalized.split(separator: "/").last.map(String.init) ?? normalized
        return truncate(base == "." ? normalized : base)
    }
}

struct SessionEvidenceInput: Encodable, Sendable {
    var key: String?
    var kind: String?
    var label: String
    var status: String?
    var summary: String?
    var url: String?
    var source: String? = nil
}

struct RunBackgroundTask: Codable, Sendable, Equatable, Hashable, Identifiable {
    let id: String
    let kind: String
    let title: String
    let command: String?
    let status: String
    let startedAt: String?
    let silentSince: String?
    let redirectTarget: String?
    let outputPreview: String?
    let canStop: Bool?
    let autoCallback: Bool?
    let detailId: String?

    var isActive: Bool {
        status == "running" || status == "quiet"
    }

    var isQuiet: Bool {
        status == "quiet"
    }
}

struct ArchiveRecord: Codable, Sendable, Equatable, Identifiable {
    let kind: String
    let id: String
    var commandId: String? = nil
    var privateFlag: Bool?
    var agentId: String?
    var chatId: String?
    var sessionId: String?
    var runId: String?
    var taskId: String?
    var dispatchId: String?
    var title: String?
    var status: String?
    var type: String?
    var model: String?
    var effort: String?
    var fast: Bool?
    var speed: String?
    var provider: String?
    var models: [ModelOption]?
    var avatar: String?
    var avatarSpec: AvatarSpec?
    var description: String?
    var permission: String?
    var workspaceRoots: [WorkspaceRoot]?
    var primaryRootId: String?
    var groups: [DirectoryGroup]?
    var attachments: [AttachmentRef]?
    var text: String?
    var items: [RunItem]?
    var stepCount: Int?
    var files: [FileStat]?
    var diff: DiffSummary?
    var error: String?
    var truncated: Bool?
    var superseded: Bool?
    var continued: Bool?
    var canSteer: Bool?
    var steerPending: Bool?
    var modelQueuePosition: Int?
    var canPause: Bool?
    var pauseRequested: Bool?
    var canFinishWaiting: Bool? = nil
    var backgroundTasks: [RunBackgroundTask]? = nil
    var backgroundOutcome: String? = nil
    var allowApprovals: Bool?
    var permissionMutable: Bool?
    var operation: String?
    var delivery: String?
    var steerRunId: String?
    var afterRunIds: [String]?
    var waitingOn: [RunDependency]?
    var scopePaths: [String]?
    var references: [MessageReference]?
    var comparisonId: String?
    var comparison: ComparisonOrigin?
    var automationId: String? = nil
    var quiet: Bool?
    var queuePaused: Bool?
    var workingCopyId: String?
    var workingCopyName: String?
    var answeredByUserId: String?
    var unreadSequence: Int64?
    var readSequence: Int64?
    var readAt: Int64?
    var manualUnreadSequence: Int64?
    var clearedSequence: Int64?
    var pinnedAt: Int64?
    var preview: String?
    var messageAt: String?
    var startedAt: String?
    var finishedAt: String?
    var activeStatus: String?
    var pendingCount: Int?
    var replyCount: Int?
    var sourceRunId: String?
    var sequence: Int64?
    var createdAt: String?
    var updatedAt: String?
    var questions: [RequestQuestion]?
    var options: [RequestOption]?
    var answer: RequestAnswer?
    var allowOnce: RequestAnswer?
    var expiresAt: String?
    var autoAnswered: Bool?
    var instructions: String?
    var projectId: String?
    var skills: [String]?
    var disabledSkills: [String]?
    var delegationPolicy: String?
    var delegations: [DelegationRuleSpec]?
    var acceptDelegations: Bool?
    var allowRemoteDelegation: Bool?
    var maxDelegationDepth: Int?
    var backgroundTopicModel: ModelTargetSpec?
    var subagentModel: ModelTargetSpec?
    var delegationWaitMode: String?
    var memoryEnabled: Bool?
    var memoryIsolateExternal: Bool?
    var disableNativeMemory: Bool?
    var localOnly: Bool?
    var archived: Bool?
    var source: String?
    var channel: String? = nil
    var noteId: String? = nil
    var taskSourceId: String? = nil
    var sharedScope: SharedScopeSpec? = nil
    var delegationSender: DelegationSenderSpec?
    var backgroundOnly: Bool?
    var parentRunId: String?
    var localDelegation: Bool?
    var createdAgents: [CreatedAgentRef]?
    var createdTopics: [CreatedTopicRef]? = nil
    var notifications: [PeerScriptNotification]? = nil
    var opening: TopicOpening? = nil
    var handoffFrom: SessionHandoff? = nil
    var delegationReceipts: [DelegationReceiptSpec]?
    var delegationAgentId: String?
    var subagentId: String?
    var evidences: [SessionEvidence]? = nil
    var contextResets: [ContextReset]? = nil
    var quote: MessageQuote? = nil
    var autoRetryAt: String? = nil
    var autoRetryCount: Int? = nil
    var autoRetryReason: String? = nil
    var clarifications: [RequestClarification]? = nil
    var channelTurn: ChannelTurnSpec? = nil
    var disableWriteTools: Bool? = nil

    enum CodingKeys: String, CodingKey {
        case kind, id, commandId, agentId, chatId, sessionId, runId, taskId, dispatchId
        case title, status, type, model, effort, fast, speed, provider, models, avatar, avatarSpec, description, permission
        case workspaceRoots, primaryRootId
        case groups, attachments, text, items, stepCount, files, diff, error, truncated, superseded, continued, canSteer, steerPending, modelQueuePosition, canPause, pauseRequested, canFinishWaiting, backgroundTasks, backgroundOutcome
        case allowApprovals, permissionMutable, operation, delivery, steerRunId, afterRunIds, waitingOn, scopePaths, references, comparisonId, comparison, automationId, quiet
        case queuePaused, workingCopyId, workingCopyName, answeredByUserId
        case unreadSequence, readSequence, readAt, manualUnreadSequence, clearedSequence, pinnedAt, preview, messageAt, startedAt, finishedAt, activeStatus
        case pendingCount, replyCount, sourceRunId, sequence, createdAt, updatedAt
        case questions, options, answer, allowOnce, expiresAt, autoAnswered
        case instructions, projectId, skills, disabledSkills
        case backgroundTopicModel, subagentModel, delegationPolicy, delegations, acceptDelegations, allowRemoteDelegation, maxDelegationDepth, delegationWaitMode
        case localOnly, archived
        case memoryEnabled, memoryIsolateExternal, disableNativeMemory
        case source, channel, noteId, taskSourceId, sharedScope, delegationSender, backgroundOnly, parentRunId
        case localDelegation, createdAgents, createdTopics, notifications, opening, handoffFrom, delegationReceipts, delegationAgentId, subagentId, evidences, contextResets
        case quote, autoRetryAt, autoRetryCount, autoRetryReason, clarifications, channelTurn, disableWriteTools
        case privateFlag = "private"
    }

    var sendKey: String {
        if let cmd = commandId, !cmd.isEmpty {
            return "cmd:\(cmd)"
        }
        return id
    }

    var activeBackgroundTasks: [RunBackgroundTask] {
        (backgroundTasks ?? []).filter(\.isActive)
    }

    var isBackgroundWaiting: Bool {
        guard kind == "run" else { return false }
        guard status == "running" || status == "starting" || status == "waiting_user" else {
            return false
        }
        return !activeBackgroundTasks.isEmpty
    }

    /// Mirrors desktop `canEditSentMessage(run)` so mobile offers Edit & Resend on the exact same turns.
    var canEditSentMessage: Bool {
        guard kind == "run" else { return false }
        guard channelTurn == nil, superseded != true, (comparisonId ?? "").isEmpty else { return false }
        guard (delegationReceipts ?? []).isEmpty else { return false }
        switch status {
        case "completed", "failed", "interrupted", "paused":
            return true
        default:
            return false
        }
    }

    var isPrivate: Bool { privateFlag == true }

    /// Normal user chats have no channel, task, or non-user system source and can share
    /// a seamless topic stream without showing per-chat boundary tags.
    var isNormalUserChat: Bool {
        guard (channel?.isEmpty ?? true),
              (taskId?.isEmpty ?? true),
              (noteId?.isEmpty ?? true),
              (taskSourceId?.isEmpty ?? true),
              sharedScope == nil,
              localOnly != true else { return false }
        guard let raw = source?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            return true
        }
        return raw == "user"
    }

    /// Lightweight origin badge shown only for chats with real external/system boundaries
    /// (delegations, channels, tasks, automations); returns `nil` for normal user chats.
    var specialChatSourceBadge: TopicChatSourceBadge? {
        guard !isNormalUserChat else { return nil }
        let chatTitle = (title?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
            ? title!.trimmingCharacters(in: .whitespacesAndNewlines)
            : L("对话", "Chat")
        if source == "delegation" {
            let label = delegationSender.map { L("来自 \($0.displayLabel)", "From \($0.displayLabel)") } ?? L("委派", "Delegation")
            return TopicChatSourceBadge(chatId: id, chatTitle: chatTitle, label: label, systemImage: "arrow.turn.down.right", isPrivate: isPrivate)
        }
        if let ch = channel?.trimmingCharacters(in: .whitespacesAndNewlines), !ch.isEmpty {
            let lower = ch.lowercased()
            let label: String
            if lower.contains("feishu") || lower.contains("lark") {
                label = L("飞书", "Feishu")
            } else if lower.contains("telegram") {
                label = "Telegram"
            } else if lower.contains("slack") {
                label = "Slack"
            } else if lower.contains("discord") {
                label = "Discord"
            } else {
                label = L("频道", "Channel")
            }
            return TopicChatSourceBadge(chatId: id, chatTitle: chatTitle, label: label, systemImage: "bubble.left.and.text.bubble.right", isPrivate: isPrivate)
        }
        if (taskId?.isEmpty == false) || source == "task" {
            return TopicChatSourceBadge(chatId: id, chatTitle: chatTitle, label: L("任务", "Task"), systemImage: "checklist", isPrivate: isPrivate)
        }
        if source == "automation" || source == "schedule" || source == "cron" {
            return TopicChatSourceBadge(chatId: id, chatTitle: chatTitle, label: L("自动化", "Automation"), systemImage: "clock.arrow.circlepath", isPrivate: isPrivate)
        }
        if let raw = source?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty, raw != "user" {
            return TopicChatSourceBadge(chatId: id, chatTitle: chatTitle, label: raw, systemImage: "sparkles", isPrivate: isPrivate)
        }
        return nil
    }

    /// Per-Topic origin badge derived from session metadata (channel, automation, task,
    /// delegation, comparison), falling back to the parent Chat for legacy Chats.
    func specialSessionSourceBadge(parentChat: ArchiveRecord?) -> TopicChatSourceBadge? {
        let resolvedChatId = parentChat?.id ?? chatId ?? id
        let resolvedChatTitle = (parentChat?.title?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
            ? parentChat!.title!.trimmingCharacters(in: .whitespacesAndNewlines)
            : L("对话", "Chat")
        let resolvedPrivate = parentChat?.isPrivate ?? isPrivate

        if let ch = channel?.trimmingCharacters(in: .whitespacesAndNewlines), !ch.isEmpty {
            let lower = ch.lowercased()
            let label: String
            if lower.contains("larkx") {
                label = "Larkx"
            } else if lower.contains("feishu") || lower.contains("lark") {
                label = L("飞书", "Feishu")
            } else if lower.contains("telegram") {
                label = "Telegram"
            } else if lower.contains("slack") {
                label = "Slack"
            } else if lower.contains("discord") {
                label = "Discord"
            } else {
                label = L("频道", "Channel")
            }
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: label,
                systemImage: "paperplane",
                isPrivate: resolvedPrivate
            )
        }
        let rawSource = source?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        if rawSource == "delegation" || delegationSender != nil || (parentRunId?.isEmpty == false) {
            let label = delegationSender.map { L("来自 \($0.displayLabel)", "From \($0.displayLabel)") } ?? L("委派", "Delegation")
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: label,
                systemImage: "arrow.turn.down.right",
                isPrivate: resolvedPrivate
            )
        }
        if rawSource == "automation" || rawSource == "schedule" || rawSource == "cron" || (automationId?.isEmpty == false) {
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: L("自动化", "Automation"),
                systemImage: "clock.arrow.circlepath",
                isPrivate: resolvedPrivate
            )
        }
        if (taskId?.isEmpty == false)
            || rawSource == "task"
            || rawSource == "works"
            || rawSource == "workItem"
            || rawSource == "note"
            || rawSource == "taskSource"
            || rawSource == "triage" {
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: L("任务", "Task"),
                systemImage: "checklist",
                isPrivate: resolvedPrivate
            )
        }
        if rawSource == "comparison" || comparison != nil {
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: L("对比", "Comparison"),
                systemImage: "rectangle.split.2x1",
                isPrivate: resolvedPrivate
            )
        }
        if rawSource == "channel" {
            return TopicChatSourceBadge(
                chatId: resolvedChatId,
                chatTitle: resolvedChatTitle,
                label: L("频道", "Channel"),
                systemImage: "paperplane",
                isPrivate: resolvedPrivate
            )
        }
        return parentChat?.specialChatSourceBadge
    }

    var canAcceptDelegations: Bool { acceptDelegations != false }
    var allowsRemoteDelegation: Bool { allowRemoteDelegation != false }
    var effectiveMemoryEnabled: Bool { memoryEnabled != false }
    var effectiveMemoryIsolateExternal: Bool { memoryIsolateExternal != false }

    func effectiveDelegationPolicy(defaults: DelegationSettingsSpec?) -> String {
        if let p = delegationPolicy, p == "none" || p == "all" || p == "selected" {
            return p
        }
        if let rules = delegations, !rules.isEmpty {
            return "selected"
        }
        if defaults?.defaultPolicy == "all" {
            return "all"
        }
        return "none"
    }

    func effectiveMaxDelegationDepth(defaults: DelegationSettingsSpec?) -> Int {
        if let d = maxDelegationDepth, (1...3).contains(d) {
            return d
        }
        return defaults?.effectiveMaxDepth ?? 1
    }

    func effectiveDelegationWaitMode(defaults: DelegationSettingsSpec?) -> String {
        if let m = delegationWaitMode, m == "async" || m == "auto" {
            return m
        }
        return defaults?.effectiveWaitMode ?? "async"
    }

    /// Latest activity timestamp for a session record (`max(messageAt, finishedAt)`, falling back to `createdAt`)
    /// so completing a run or work task immediately advances sorting and displayed time.
    var latestSessionActivity: (raw: String?, timestamp: TimeInterval) {
        let msgRaw = (messageAt?.isEmpty == false) ? messageAt : nil
        let finRaw = (finishedAt?.isEmpty == false) ? finishedAt : nil
        let msgTs = LeverDate.timestamp(msgRaw)
        let finTs = LeverDate.timestamp(finRaw)
        if finTs > 0 && finTs >= msgTs {
            return (finRaw, finTs)
        }
        if msgTs > 0 {
            return (msgRaw, msgTs)
        }
        let createdRaw = (createdAt?.isEmpty == false) ? createdAt : nil
        return (createdRaw, LeverDate.timestamp(createdRaw))
    }

    /// Creation timestamp for a session record (`createdAt`, falling back to `latestSessionActivity`
    /// when syncing from older hosts that omit `createdAt` on overview projections).
    var sessionCreatedTimestamp: TimeInterval {
        let createdTs = LeverDate.timestamp(createdAt)
        if createdTs > 0 { return createdTs }
        return latestSessionActivity.timestamp
    }

    var resolvedSpeed: String {
        let raw = (speed ?? "").trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        if raw == "ultrafast" { return "ultrafast" }
        if raw == "fast" { return "fast" }
        if raw == "standard" || raw == "default" { return "" }
        return fast == true ? "fast" : ""
    }

    /// Simplified aggregate file diff (+additions / -deletions), preferring backend `diff`
    /// and seamlessly falling back to aggregating legacy per-file `files`.
    var resolvedDiff: (files: Int, additions: Int, deletions: Int)? {
        if let d = diff {
            let f = d.files ?? 0
            let a = d.additions ?? 0
            let del = d.deletions ?? 0
            if f > 0 || a > 0 || del > 0 {
                return (f, a, del)
            }
        }
        if let list = files, !list.isEmpty {
            var a = 0
            var del = 0
            for item in list {
                a += item.additions
                del += item.deletions
            }
            if a > 0 || del > 0 || !list.isEmpty {
                return (list.count, a, del)
            }
        }
        return nil
    }
}

struct ArchiveChange: Codable, Sendable, Equatable {
    let record: ArchiveRecord
    let deleted: Bool

    enum CodingKeys: String, CodingKey {
        case deleted
    }

    init(record: ArchiveRecord, deleted: Bool = false) {
        self.record = record
        self.deleted = deleted
    }

    init(from decoder: Decoder) throws {
        self.record = try ArchiveRecord(from: decoder)
        let container = try decoder.container(keyedBy: CodingKeys.self)
        self.deleted = try container.decodeIfPresent(Bool.self, forKey: .deleted) ?? false
    }

    func encode(to encoder: Encoder) throws {
        try record.encode(to: encoder)
        if deleted {
            var container = encoder.container(keyedBy: CodingKeys.self)
            try container.encode(true, forKey: .deleted)
        }
    }
}

struct ArchiveCursor: Codable, Sendable, Equatable {
    let epoch: String
    let version: Int64
    let stream: String
}

struct ArchivePage: Codable, Sendable, Equatable {
    let cursor: ArchiveCursor
    let full: Bool
    let changes: [ArchiveChange]
}

struct AvatarImageResponse: Codable, Sendable, Equatable {
    let mediaType: String
    let data: String
}

// MARK: - Commands, Receipts, Read/Clear Sync, Push & Tasks

struct CommandIntent: Codable, Sendable, Equatable {
    var privateFlag: Bool?
    var id: String
    var kind: String
    var deviceId: String
    var agentId: String?
    var workingCopyId: String?
    var chatId: String?
    var sessionId: String?
    var runId: String?
    var requestId: String?
    var operation: String?
    var delivery: String?
    var steerRunId: String? = nil
    var afterRunIds: [String]? = nil
    var editRunId: String? = nil
    var replaceRunId: String? = nil
    var handoffFromSessionId: String? = nil
    var referenceSource: Bool? = nil
    var allowApprovals: Bool? = nil
    var permission: String? = nil
    var text: String?
    var selection: ModelSelection?
    var attachmentIds: [String]?
    var references: [MessageReference]?
    var quote: MessageQuote? = nil
    var answer: RequestAnswer?

    enum CodingKeys: String, CodingKey {
        case id, kind, deviceId, agentId, workingCopyId, chatId, sessionId
        case runId, requestId, operation, delivery, steerRunId, afterRunIds, editRunId, replaceRunId, handoffFromSessionId, referenceSource, allowApprovals, permission
        case text, selection, attachmentIds, references, quote, answer
        case privateFlag = "private"
    }
}

struct CommandReceipt: Codable, Sendable, Equatable {
    let id: String
    let status: String
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let detail: String?
}

struct InboxItem: Codable, Sendable, Equatable {
    let intent: CommandIntent
    let receipt: CommandReceipt
}

struct ReadMark: Codable, Sendable, Equatable {
    let sessionId: String
    let sequence: Int64
}

struct ReadSyncRequest: Codable, Sendable, Equatable {
    let deviceId: String
    let items: [ReadMark]
}

struct ClearMark: Codable, Sendable, Equatable {
    let sessionId: String
    let sequence: Int64
}

struct ClearSyncRequest: Codable, Sendable, Equatable {
    let deviceId: String
    let items: [ClearMark]
}

struct PinMark: Codable, Sendable, Equatable {
    let sessionId: String
    let pinnedAt: Int64
}

struct PinSyncRequest: Codable, Sendable, Equatable {
    let deviceId: String
    let items: [PinMark]
}

struct SessionItemsRequest<Item: Encodable & Sendable>: Encodable, Sendable {
    let items: [Item]
}

struct LocalPinOverride: Codable, Sendable, Equatable {
    let pinnedAt: Int64
    let baseServerPinnedAt: Int64
}

enum LiveActivityMode: String, Codable, CaseIterable, Identifiable, Sendable {
    case always
    case attention
    case off

    var id: String { rawValue }

    var label: String {
        switch self {
        case .always: L("运行时常驻", "Always")
        case .attention: L("仅待处理", "Attention Only")
        case .off: L("关闭", "Off")
        }
    }

    var descriptionText: String {
        switch self {
        case .always: L(
            "有任务运行时在灵动岛持续显示数量，出现待审批立即高亮，结束后短暂停留自动收起",
            "Shows active count in the Dynamic Island while tasks run, highlights pending approvals immediately, and dismisses briefly after completion."
        )
        case .attention: L(
            "平时不占灵动岛，仅在需要审批、回答或执行异常时亮起提醒",
            "Keeps the Dynamic Island clear unless an approval, question, or error needs attention."
        )
        case .off: L(
            "关闭灵动岛与锁屏实时状态卡片",
            "Disables Dynamic Island and Lock Screen Live Activities."
        )
        }
    }
}

struct PushSettings: Codable, Sendable, Equatable {
    let available: Bool
    let enabled: Bool
    let silenceWhenDesktopActive: Bool?
    let notifyRequests: Bool?
    let notifyAlerts: Bool?
    let notifyResults: Bool?
    let notifyFailures: Bool?
    let liveActivityMode: String?
    let liveActivitySilence: Bool?

    init(
        available: Bool,
        enabled: Bool,
        silenceWhenDesktopActive: Bool? = true,
        notifyRequests: Bool? = true,
        notifyAlerts: Bool? = true,
        notifyResults: Bool? = true,
        notifyFailures: Bool? = true,
        liveActivityMode: String? = LiveActivityMode.always.rawValue,
        liveActivitySilence: Bool? = false
    ) {
        self.available = available
        self.enabled = enabled
        self.silenceWhenDesktopActive = silenceWhenDesktopActive
        self.notifyRequests = notifyRequests
        self.notifyAlerts = notifyAlerts
        self.notifyResults = notifyResults
        self.notifyFailures = notifyFailures
        self.liveActivityMode = liveActivityMode
        self.liveActivitySilence = liveActivitySilence
    }
}

struct PushPreferencesRequest: Codable, Sendable, Equatable {
    var silenceWhenDesktopActive: Bool? = nil
    var notifyRequests: Bool? = nil
    var notifyAlerts: Bool? = nil
    var notifyResults: Bool? = nil
    var notifyFailures: Bool? = nil
    var liveActivityMode: String? = nil
    var liveActivitySilence: Bool? = nil
}

struct PushNotice: Codable, Sendable, Equatable {
    let hubId: String
    let spaceId: String
    let deviceId: String
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let requestId: String?
    let kind: String
    let subKind: String?
    let noticeId: String?
    let requestKind: String?
    let allowOptionId: String?
    let denyOptionId: String?
    let deviceName: String?
    let agentId: String?
    let agentName: String?
    let sessionTitle: String?
    let summary: String?
}

struct SharedTask: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let title: String
    let body: String
    let project: String?
    let deviceId: String?
    let version: Int64
    let status: String
    let dispatchId: String?
}

// MARK: - UI Navigation & Derived View Models

enum AppThemePreference: String, CaseIterable, Identifiable {
    case system = "system"
    case light = "light"
    case dark = "dark"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .system: return L("跟随系统", "System")
        case .light: return L("浅色", "Light")
        case .dark: return L("深色", "Dark")
        }
    }
}

enum AgentSortPreference: String, CaseIterable, Identifiable {
    case recent = "recent"
    case name = "name"
    case manual = "manual"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .recent: return L("最近活跃", "Recent")
        case .name: return L("按名称", "Name")
        case .manual: return L("手动排序", "Manual")
        }
    }

    var descriptionText: String {
        switch self {
        case .recent:
            return L(
                "按最新消息、回复及工作任务完成时间自动排序；置顶对话保持在顶部。",
                "Automatically sorted by latest message, reply, or completed task. Pinned chats stay at the top."
            )
        case .name:
            return L(
                "按 Agent 名称顺序排列；置顶对话保持在顶部。",
                "Sorted alphabetically by Agent name. Pinned chats stay at the top."
            )
        case .manual:
            return L(
                "按你设定的顺序固定排列，不会因新消息或工作任务完成而变化。",
                "Fixed in your custom order without shifting on new messages or completed tasks."
            )
        }
    }
}

enum TopicSortPreference: String, CaseIterable, Identifiable {
    case createdAsc = "created-asc"
    case createdDesc = "created-desc"
    case recent = "recent"

    var id: String { rawValue }

    var label: String {
        switch self {
        case .createdAsc: return L("按创建顺序", "Oldest First")
        case .createdDesc: return L("最新创建在前", "Newest First")
        case .recent: return L("最近活跃上移", "Recent Activity")
        }
    }

    var descriptionText: String {
        switch self {
        case .createdAsc:
            return L(
                "默认按创建时间从上往下排列，与对话内话题生长方向一致；置顶话题保持在顶部。",
                "Ordered by creation time top to bottom, matching the timeline flow. Pinned topics stay at the top."
            )
        case .createdDesc:
            return L(
                "按创建时间将最新话题排在顶部；置顶话题保持在顶部。",
                "Shows newest topics at the top by creation time. Pinned topics stay at the top."
            )
        case .recent:
            return L(
                "话题有新消息或动态时自动移至顶部；置顶话题保持在顶部。",
                "Moves topics to the top whenever they receive new messages or activity. Pinned topics stay at the top."
            )
        }
    }
}

enum AgentFeedSorting {
    static func sortFeedRows(
        _ rows: [AgentFeedRow],
        preference: AgentSortPreference,
        prioritizePendingApprovals: Bool,
        pinnedIds: Set<String>,
        manualOrder: [String]
    ) -> [AgentFeedRow] {
        switch preference {
        case .manual:
            var positions: [String: Int] = Dictionary(minimumCapacity: manualOrder.count)
            for (index, id) in manualOrder.enumerated() where positions[id] == nil {
                positions[id] = index
            }
            let fallbackPos = manualOrder.count
            return rows.sorted { lhs, rhs in
                let lp = positions[lhs.id] ?? fallbackPos
                let rp = positions[rhs.id] ?? fallbackPos
                if lp != rp { return lp < rp }
                if lhs.createdTimestamp != rhs.createdTimestamp {
                    return lhs.createdTimestamp < rhs.createdTimestamp
                }
                let nameOrder = lhs.name.localizedStandardCompare(rhs.name)
                if nameOrder != .orderedSame {
                    return nameOrder == .orderedAscending
                }
                return lhs.id < rhs.id
            }

        case .name:
            return rows.sorted { lhs, rhs in
                let lPin = pinnedIds.contains(lhs.id)
                let rPin = pinnedIds.contains(rhs.id)
                if lPin != rPin { return lPin }
                if prioritizePendingApprovals && lhs.pendingApprovalCount != rhs.pendingApprovalCount {
                    return lhs.pendingApprovalCount > rhs.pendingApprovalCount
                }
                let nameOrder = lhs.name.localizedStandardCompare(rhs.name)
                if nameOrder != .orderedSame {
                    return nameOrder == .orderedAscending
                }
                let deviceOrder = lhs.device.name.localizedStandardCompare(rhs.device.name)
                if deviceOrder != .orderedSame {
                    return deviceOrder == .orderedAscending
                }
                return lhs.id < rhs.id
            }

        case .recent:
            return rows.sorted { lhs, rhs in
                let lPin = pinnedIds.contains(lhs.id)
                let rPin = pinnedIds.contains(rhs.id)
                if lPin != rPin { return lPin }
                if prioritizePendingApprovals && lhs.pendingApprovalCount != rhs.pendingApprovalCount {
                    return lhs.pendingApprovalCount > rhs.pendingApprovalCount
                }
                if lhs.sortTimestamp != rhs.sortTimestamp {
                    return lhs.sortTimestamp > rhs.sortTimestamp
                }
                if lhs.unreadSessionCount != rhs.unreadSessionCount {
                    return lhs.unreadSessionCount > rhs.unreadSessionCount
                }
                if lhs.device.online != rhs.device.online {
                    return lhs.device.online
                }
                let nameOrder = lhs.name.localizedStandardCompare(rhs.name)
                if nameOrder != .orderedSame {
                    return nameOrder == .orderedAscending
                }
                return lhs.id < rhs.id
            }
        }
    }

    /// Replaces the slots occupied by `visibleIds` inside `base` with `reorderedVisible`,
    /// preserving the exact positions of any IDs belonging to other devices not currently shown.
    static func applySubsequenceOrder(base: [String], visibleIds: [String], reorderedVisible: [String]) -> [String] {
        var result = base
        let visibleSet = Set(visibleIds)
        var iter = reorderedVisible.makeIterator()
        for idx in result.indices where visibleSet.contains(result[idx]) {
            if let next = iter.next() {
                result[idx] = next
            }
        }
        while let remaining = iter.next() {
            if !result.contains(remaining) {
                result.append(remaining)
            }
        }
        return result
    }

    /// Orders an Agent's topic sub-list consistently across Home feed and Agent drawer:
    /// pinned topics stay at the top in pin order, then unpinned topics follow
    /// chronological creation order (default, growing downward), newest-created first,
    /// or most-recently-active first.
    static func isTopicOrderedBefore(
        lhsPinned: Bool,
        lhsPinnedAt: Int64,
        lhsCreated: TimeInterval,
        lhsActivity: TimeInterval,
        lhsId: String,
        rhsPinned: Bool,
        rhsPinnedAt: Int64,
        rhsCreated: TimeInterval,
        rhsActivity: TimeInterval,
        rhsId: String,
        preference: TopicSortPreference
    ) -> Bool {
        if lhsPinned != rhsPinned { return lhsPinned }
        if lhsPinned && rhsPinned {
            if lhsPinnedAt != rhsPinnedAt { return lhsPinnedAt > rhsPinnedAt }
            return lhsId < rhsId
        }
        switch preference {
        case .createdAsc:
            if lhsCreated != rhsCreated { return lhsCreated < rhsCreated }
            if lhsActivity != rhsActivity { return lhsActivity < rhsActivity }
            return lhsId < rhsId
        case .createdDesc:
            if lhsCreated != rhsCreated { return lhsCreated > rhsCreated }
            if lhsActivity != rhsActivity { return lhsActivity > rhsActivity }
            return lhsId < rhsId
        case .recent:
            if lhsActivity != rhsActivity { return lhsActivity > rhsActivity }
            if lhsCreated != rhsCreated { return lhsCreated > rhsCreated }
            return lhsId < rhsId
        }
    }
}

struct PushCompletionHint: Equatable, Sendable {
    let deviceId: String
    let chatId: String
    let sessionId: String? // non-nil for topic sessions; nil for main chat session
    let runId: String?
    let kind: String // "result" | "failure"
    let subKind: String?
    let receivedAt: Date
    var indexSynced: Bool = false

    var isFailure: Bool { kind == "failure" }
}

enum RunSyncTransition: Equatable, Sendable {
    case completedSyncing
    case failedSyncing
    case refreshingState
}

struct ActiveMainSessionCue: Equatable, Identifiable {
    let id: String // sessionId
    let chatId: String
    let isPrivate: Bool
    let title: String
    let status: String // "approval" | "running" | "syncing" | "unread" | "idle"
    let pendingCount: Int
    let isUnread: Bool
    let unreadSequence: Int64
    let canClear: Bool
    let preview: String
    let updatedText: String
    let sortTimestamp: TimeInterval
    var sourceBadge: String? = nil
    var sourceIconName: String? = nil
    var hasActiveWatch: Bool = false
    var isPinned: Bool = false
    var pinnedAt: Int64 = 0
}

struct ActiveTopicCue: Equatable, Identifiable {
    let id: String
    let chatId: String
    let isPrivate: Bool
    let title: String
    let status: String // "approval" | "running" | "syncing" | "unread" | "idle"
    let pendingCount: Int
    let isUnread: Bool
    let unreadSequence: Int64
    let canClear: Bool
    let replyCount: Int
    let preview: String
    let updatedText: String
    var isPinned: Bool = false
    var pinnedAt: Int64 = 0
    var draftPreview: String? = nil
    var draftKey: String? = nil
    var hasActiveWatch: Bool = false
    var isMainSession: Bool = false
    var isOptimistic: Bool = false

    var hasDraft: Bool { draftKey != nil }
}

struct AgentFeedRow: Identifiable, Equatable {
    let id: String // "\(device.id):\(agentId)"
    let device: DeviceInfo
    let agentId: String
    let name: String
    let avatar: String?
    let avatarSpec: AvatarSpec?
    let model: String?
    let provider: String?
    let models: [ModelOption]
    let latestChat: ArchiveRecord?
    let chatCount: Int
    let unreadSessionCount: Int
    let pendingApprovalCount: Int
    let isRunning: Bool
    var isMainRunning: Bool = false
    var isSyncingResult: Bool = false
    let sortTimestamp: TimeInterval
    var createdTimestamp: TimeInterval = 0
    let timeText: String
    let preview: String
    var cleanPreview: String = ""
    let isPrivate: Bool
    var activeMainSessions: [ActiveMainSessionCue] = []
    let activeTopics: [ActiveTopicCue]
    var activeWatchCount: Int = 0
    let unreadSessionMarks: [ReadMark]
    let clearableMarks: [ClearMark]
    let clearableReadMarks: [ReadMark]
    let clearableCount: Int
    var pinnedTopicCount: Int = 0
    var chatDraftPreview: String? = nil
    var chatDraftKey: String? = nil
    var topicDraftPreview: String? = nil
    var draftCount: Int = 0

    var totalVisibleSubRowCount: Int {
        activeMainSessions.count + activeTopics.count
    }

    static func == (lhs: AgentFeedRow, rhs: AgentFeedRow) -> Bool {
        lhs.id == rhs.id
            && lhs.device.isProjectionEqual(to: rhs.device)
            && lhs.agentId == rhs.agentId
            && lhs.name == rhs.name
            && lhs.avatar == rhs.avatar
            && lhs.avatarSpec == rhs.avatarSpec
            && lhs.model == rhs.model
            && lhs.provider == rhs.provider
            && lhs.models == rhs.models
            && lhs.latestChat == rhs.latestChat
            && lhs.chatCount == rhs.chatCount
            && lhs.unreadSessionCount == rhs.unreadSessionCount
            && lhs.pendingApprovalCount == rhs.pendingApprovalCount
            && lhs.isRunning == rhs.isRunning
            && lhs.isMainRunning == rhs.isMainRunning
            && lhs.isSyncingResult == rhs.isSyncingResult
            && lhs.sortTimestamp == rhs.sortTimestamp
            && lhs.createdTimestamp == rhs.createdTimestamp
            && lhs.timeText == rhs.timeText
            && lhs.preview == rhs.preview
            && lhs.isPrivate == rhs.isPrivate
            && lhs.activeMainSessions == rhs.activeMainSessions
            && lhs.activeTopics == rhs.activeTopics
            && lhs.activeWatchCount == rhs.activeWatchCount
            && lhs.unreadSessionMarks == rhs.unreadSessionMarks
            && lhs.clearableMarks == rhs.clearableMarks
            && lhs.clearableReadMarks == rhs.clearableReadMarks
            && lhs.clearableCount == rhs.clearableCount
            && lhs.pinnedTopicCount == rhs.pinnedTopicCount
            && lhs.chatDraftPreview == rhs.chatDraftPreview
            && lhs.chatDraftKey == rhs.chatDraftKey
            && lhs.topicDraftPreview == rhs.topicDraftPreview
            && lhs.draftCount == rhs.draftCount
    }
}

struct AgentDrawerTopicItem: Identifiable, Equatable {
    let id: String // sessionId
    let chatId: String
    let chatTitle: String
    let isPrivate: Bool
    let title: String
    let preview: String
    let status: String // "approval" | "running" | "syncing" | "unread" | "idle"
    let isUnread: Bool
    let isCleared: Bool
    let canClear: Bool
    let unreadSequence: Int64
    let replyCount: Int
    var createdTimestamp: TimeInterval = 0
    let sortTimestamp: TimeInterval
    let timeText: String
    var isPinned: Bool = false
    var pinnedAt: Int64 = 0
    var draftPreview: String? = nil
    var draftKey: String? = nil
    var sourceBadge: String? = nil
    var hasActiveWatch: Bool = false
    var isOptimistic: Bool = false

    var hasDraft: Bool { draftKey != nil }
}

struct AgentDrawerChatItem: Identifiable, Equatable {
    let id: String // chatId
    var mainSessionId: String? = nil
    let isPrivate: Bool
    let title: String
    let preview: String
    let topicCount: Int
    let activeTopicCount: Int
    let hasMainUnread: Bool
    let mainIsRunning: Bool
    let mainPendingCount: Int
    var mainHasActiveWatch: Bool = false
    let isHistory: Bool
    let clearMarks: [ClearMark]
    let clearReadMarks: [ReadMark]
    let sortTimestamp: TimeInterval
    let timeText: String
    var draftPreview: String? = nil
    var draftKey: String? = nil
    var sourceBadge: String? = nil
    var sourceIconName: String? = nil
    var isNormalUserChat: Bool = true
    var hasAnyRunning: Bool = false
    var hasAnyPending: Bool = false
    var hasPinnedTopics: Bool = false
    var hasAnyDraft: Bool = false
    var hasAnyActiveWatch: Bool = false

    var hasDraft: Bool { draftKey != nil }

    /// True when clearing `clearMarks` leaves no active, running, pending, pinned, drafted, or watched sessions
    /// so the chat moves cleanly from "活跃对话" to "历史对话".
    var clearsCompletely: Bool {
        !clearMarks.isEmpty && !hasAnyRunning && !hasAnyPending && !hasPinnedTopics && !hasAnyDraft && !hasAnyActiveWatch
    }
}

struct AgentDrawerData: Equatable {
    let activeTopics: [AgentDrawerTopicItem]
    let activeChats: [AgentDrawerChatItem]
    let clearedTopics: [AgentDrawerTopicItem]
    let historyChats: [AgentDrawerChatItem]
    let clearableMarks: [ClearMark]
    let clearableReadMarks: [ReadMark]
    let hasActiveSessions: Bool
    var hasPinnedTopics: Bool = false
    var hasActiveWatches: Bool = false
    var newChatDraftPreview: String? = nil
    var newChatDraftKey: String? = nil
    var quietTopics: [AgentDrawerTopicItem] = []
    var quietChats: [AgentDrawerChatItem] = []
    var canonicalMainChat: AgentDrawerChatItem? = nil
    var legacyChats: [AgentDrawerChatItem] = []

    var clearableCount: Int {
        clearableMarks.count
    }

    var clearedTotalCount: Int {
        clearedTopics.count
    }

    var quietTotalCount: Int {
        quietTopics.count + quietChats.count
    }
}

struct RemoteMessageMatch: Decodable, Sendable {
    let nodeId: String?
    let nodeName: String?
    let agentId: String?
    let chatId: String
    let topicId: String?
    let runId: String
    let createdAt: String?
    let text: String
}

struct GlobalSearchHit: Identifiable, Equatable {
    enum Kind: Equatable, Hashable {
        case agent
        case chat
        case message
        case topic

        var label: String {
            switch self {
            case .agent: return "Agent"
            case .chat: return L("对话", "Chat")
            case .message: return L("消息", "Message")
            case .topic: return L("话题", "Topic")
            }
        }

        var rawValue: String { label }
    }
    let id: String
    let kind: Kind
    let deviceId: String
    var deviceName: String = ""
    let agentId: String
    let agentName: String
    let avatar: String?
    let avatarSpec: AvatarSpec?
    let chatId: String?
    let topicId: String?
    let isPrivate: Bool
    let title: String
    let subtitle: String
    let timeText: String
}

struct RecentConversationItem: Identifiable, Equatable {
    enum Kind: Equatable, Hashable {
        case topic
        case chat

        var label: String {
            switch self {
            case .topic: return L("话题", "Topic")
            case .chat: return L("对话", "Chat")
            }
        }

        var rawValue: String { label }
    }

    let id: String // "\(deviceId):topic:\(topicId)" or "\(deviceId):chat:\(chatId)"
    let kind: Kind
    let deviceId: String
    let deviceName: String
    let agentId: String
    let agentName: String
    let avatar: String?
    let avatarSpec: AvatarSpec?
    let chatId: String
    let chatTitle: String
    let topicId: String?
    let isPrivate: Bool
    let title: String
    let preview: String
    let secondarySummary: String
    let status: String // "approval" | "running" | "unread" | "idle"
    let isUnread: Bool
    let isCleared: Bool
    var isPinned: Bool = false
    var pinnedAt: Int64 = 0
    let hasDraft: Bool
    let draftPreview: String?
    let topicCount: Int
    let sortTimestamp: TimeInterval
    let timeText: String
}

enum ChatViewScope: Hashable, Sendable {
    case allTopics
    case chat
    case newChat
}

struct ChatRoute: Hashable, Identifiable {
    let deviceId: String
    let agentId: String
    let chatId: String?
    let isPrivate: Bool
    let initialTopicId: String?
    let scope: ChatViewScope
    let startWithNewTopic: Bool

    init(
        deviceId: String,
        agentId: String,
        chatId: String?,
        isPrivate: Bool,
        initialTopicId: String?,
        scope: ChatViewScope? = nil,
        startWithNewTopic: Bool = false
    ) {
        self.deviceId = deviceId
        self.agentId = agentId
        self.chatId = chatId
        self.isPrivate = isPrivate
        self.initialTopicId = initialTopicId
        self.startWithNewTopic = startWithNewTopic
        if let scope {
            self.scope = scope
        } else if let chatId, !chatId.isEmpty {
            self.scope = .chat
        } else {
            self.scope = .newChat
        }
    }

    var id: String {
        switch scope {
        case .allTopics:
            return "\(deviceId):\(agentId):all"
        case .chat:
            return "\(deviceId):\(agentId):\(chatId ?? "chat"):\(isPrivate)"
        case .newChat:
            return "\(deviceId):\(agentId):new"
        }
    }
}

enum TopicStatusFilter: String, CaseIterable, Identifiable, Sendable {
    case all
    case watching
    case active
    case running
    case cleared

    var id: String { rawValue }

    var label: String {
        switch self {
        case .all: return L("全部", "All")
        case .watching: return L("盯盘中", "Watching")
        case .active: return L("活跃", "Active")
        case .running: return L("运行中", "Running")
        case .cleared: return L("已清理", "Cleared")
        }
    }
}

struct TopicFilterCounts: Equatable, Sendable {
    let all: Int
    let watching: Int
    let active: Int
    let running: Int
    let cleared: Int

    static let zero = TopicFilterCounts(all: 0, watching: 0, active: 0, running: 0, cleared: 0)

    func count(for filter: TopicStatusFilter) -> Int {
        switch filter {
        case .all: return all
        case .watching: return watching
        case .active: return active
        case .running: return running
        case .cleared: return cleared
        }
    }
}

struct TopicChatSourceBadge: Equatable, Hashable, Sendable {
    let chatId: String
    let chatTitle: String
    let label: String
    let systemImage: String
    let isPrivate: Bool
}

struct TopicRoute: Hashable, Identifiable {
    let deviceId: String
    let agentId: String
    let chatId: String
    let isPrivate: Bool
    let topicId: String

    var id: String { "\(deviceId):\(chatId):\(topicId)" }
}

enum TimelineEntry: Identifiable, Equatable {
    case mainRun(ArchiveRecord, requests: [ArchiveRecord])
    case topicCard(TopicSummary)
    case comparisonCard(ComparisonRecord)
    case contextReset(ContextReset, isTrailing: Bool)

    var id: String {
        switch self {
        case .mainRun(let run, _): return "run:\(run.id)"
        case .topicCard(let topic): return "topic:\(topic.id)"
        case .comparisonCard(let comparison): return "comparison:\(comparison.id)"
        case .contextReset(let reset, _): return "context-reset:\(reset.id)"
        }
    }

    var sortDate: TimeInterval {
        switch self {
        case .mainRun(let run, _): return LeverDate.timestamp(run.createdAt)
        case .topicCard(let topic): return topic.anchorTimestamp
        case .comparisonCard(let comparison): return LeverDate.timestamp(comparison.message.createdAt)
        case .contextReset(let reset, _): return LeverDate.timestamp(reset.createdAt)
        }
    }

    var sortSequence: Int64? {
        switch self {
        case .mainRun(let run, _): return run.sequence
        case .topicCard(let topic): return topic.oldestRunSequence
        case .comparisonCard(let comparison): return comparison.sequence
        case .contextReset(let reset, _): return reset.afterSequence
        }
    }
}

struct TopicPreviewLine: Identifiable, Equatable {
    let id: String
    let isUser: Bool
    let text: String
}

struct TopicSummary: Identifiable, Equatable {
    let id: String
    let chatId: String
    let title: String
    let rootPrompt: String
    let latestReplyText: String
    let latestReplyIsUser: Bool
    let previewLines: [TopicPreviewLine]
    let pendingRequest: ArchiveRecord?
    let status: String // "sending" | "approval" | "running" | "syncing" | "failed" | "done"
    let model: String?
    let effort: String?
    let fast: Bool
    let speed: String
    let provider: String?
    var permission: String? = nil
    let replyCount: Int
    let unreadSequence: Int64
    let isUnread: Bool
    let isCleared: Bool
    let canClear: Bool
    var isPinned: Bool = false
    var pinnedAt: Int64 = 0
    let anchorTimestamp: TimeInterval
    let updatedTimestamp: TimeInterval
    let runs: [ArchiveRecord]
    let requestsByRun: [String: [ArchiveRecord]]
    let oldestRunSequence: Int64?
    var queuedRuns: [ArchiveRecord] = []
    var queuePaused: Bool = false
    var activeRun: ArchiveRecord? = nil
    var resumableRun: ArchiveRecord? = nil
    var comparison: ComparisonOrigin? = nil
    var opening: TopicOpening? = nil
    var handoffFrom: SessionHandoff? = nil
    var evidences: [SessionEvidence] = []
    var delegationSource: DelegationTargetSpec? = nil
    var chatSourceBadge: TopicChatSourceBadge? = nil
    var isPrivateChat: Bool = false
    var draftPreview: String? = nil
    var draftKey: String? = nil
    var hasActiveWatch: Bool = false
    var isMainSession: Bool = false
    var isQuiet: Bool = false

    var hasDraft: Bool { draftKey != nil }

    var isRunningLike: Bool {
        status == "running" || status == "approval" || status == "unknown" || status == "queued" || status == "sending" || !queuedRuns.isEmpty
    }

    func matches(filter: TopicStatusFilter) -> Bool {
        switch filter {
        case .all: return true
        case .watching: return hasActiveWatch
        case .active: return !isCleared && !isQuiet
        case .running: return isRunningLike
        case .cleared: return isCleared
        }
    }
}

struct TimelineSnapshot: Equatable {
    let entries: [TimelineEntry]
    let topics: [TopicSummary]
    let mainSession: ArchiveRecord?
    let mainHasQueuedRuns: Bool
    var mainQueuedRuns: [ArchiveRecord] = []
    var mainActiveRun: ArchiveRecord? = nil
    var mainResumableRun: ArchiveRecord? = nil
    var comparisons: [ComparisonRecord] = []
    var delegations: ChatDelegationsSpec? = nil
    let mainProvider: String?
    let mainModel: String?
    let mainEffort: String?
    let mainFast: Bool
    let mainSpeed: String
    var mainPermission: String? = nil
    let oldestMainSequence: Int64?
    var allRequestsByRun: [String: [ArchiveRecord]] = [:]
    var chatTitleFromDetail: String? = nil
    var mainSessionSummary: TopicSummary? = nil

    static let empty = TimelineSnapshot(
        entries: [],
        topics: [],
        mainSession: nil,
        mainHasQueuedRuns: false,
        mainQueuedRuns: [],
        mainActiveRun: nil,
        mainResumableRun: nil,
        comparisons: [],
        delegations: nil,
        mainProvider: nil,
        mainModel: nil,
        mainEffort: nil,
        mainFast: false,
        mainSpeed: "",
        mainPermission: nil,
        oldestMainSequence: nil
    )
}

/// Cross-chat unified topic projection for a single Agent (`scope == .allTopics`).
struct AgentTopicsSnapshot: Equatable {
    let entries: [TimelineEntry]
    let topics: [TopicSummary]
    let defaultSendChatId: String?
    let defaultSendChatIsPrivate: Bool
    let unreadMainChats: [AgentDrawerChatItem]
    let runningMainChats: [AgentDrawerChatItem]
    var watchedMainChats: [AgentDrawerChatItem] = []
    let counts: TopicFilterCounts

    var hasAnyUnread: Bool {
        topics.contains(where: \.isUnread) || !unreadMainChats.isEmpty
    }

    static let empty = AgentTopicsSnapshot(
        entries: [],
        topics: [],
        defaultSendChatId: nil,
        defaultSendChatIsPrivate: false,
        unreadMainChats: [],
        runningMainChats: [],
        watchedMainChats: [],
        counts: .zero
    )
}

func formatByteSize(_ bytes: Int64?) -> String {
    guard let bytes, bytes > 0 else { return "" }
    if bytes < 1024 { return "\(bytes) B" }
    let kb = Double(bytes) / 1024.0
    if kb < 1024 { return String(format: "%.0f KB", kb) }
    return String(format: "%.1f MB", kb / 1024.0)
}

// MARK: - Formatting Helpers (Cached to Eliminate ISO8601DateFormatter Overhead)

enum LeverDate {
    private static let lock = NSLock()
    private static let tsCache: NSCache<NSString, NSNumber> = {
        let c = NSCache<NSString, NSNumber>()
        c.countLimit = 4096
        return c
    }()
    private static let compactCache: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 2048
        return c
    }()

    private static let isoFrac: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let isoPlain: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()
    private static let timeOnly: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()
    private static let monthDay: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "M/d"
        return f
    }()
    private static let zhSameYearDateTime: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_CN")
        f.dateFormat = "M月d日 HH:mm"
        return f
    }()
    private static let zhOtherYearDateTime: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "zh_CN")
        f.dateFormat = "yyyy年M月d日 HH:mm"
        return f
    }()
    private static let enSameYearDateTime: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US")
        f.dateFormat = "MMM d, HH:mm"
        return f
    }()
    private static let enOtherYearDateTime: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US")
        f.dateFormat = "MMM d, yyyy, HH:mm"
        return f
    }()
    private static let mentionTimeCache: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 2048
        return c
    }()

    static func isoString(from date: Date = Date()) -> String {
        lock.lock()
        defer { lock.unlock() }
        return isoFrac.string(from: date)
    }

    static func parse(_ raw: String?) -> Date? {
        guard let raw, !raw.isEmpty else { return nil }
        let ts = timestamp(raw)
        return ts > 0 ? Date(timeIntervalSince1970: ts) : nil
    }

    static func timestamp(_ raw: String?) -> TimeInterval {
        guard let raw, !raw.isEmpty else { return 0 }
        let key = raw as NSString
        if let hit = tsCache.object(forKey: key) {
            return hit.doubleValue
        }
        lock.lock()
        let parsed = isoFrac.date(from: raw) ?? isoPlain.date(from: raw)
        lock.unlock()
        let value = parsed?.timeIntervalSince1970 ?? 0
        tsCache.setObject(NSNumber(value: value), forKey: key)
        return value
    }

    static func compact(_ raw: String?) -> String {
        guard let raw, !raw.isEmpty else { return "" }
        let resolvedLang = AppLocalization.shared.resolved
        let key = "\(resolvedLang.languageTag)|\(raw)" as NSString
        if let hit = compactCache.object(forKey: key) {
            return hit as String
        }
        guard let date = parse(raw) else { return "" }
        let cal = Calendar.current
        let isToday = cal.isDateInToday(date)
        let isYesterday = !isToday && cal.isDateInYesterday(date)
        let result: String
        if isYesterday {
            result = resolvedLang.isChinese ? "昨天" : "Yesterday"
        } else {
            lock.lock()
            result = isToday ? timeOnly.string(from: date) : monthDay.string(from: date)
            lock.unlock()
        }
        compactCache.setObject(result as NSString, forKey: key)
        return result
    }

    static func mentionTime(_ raw: String?) -> String {
        guard let raw, !raw.isEmpty else { return "" }
        let resolvedLang = AppLocalization.shared.resolved
        let cal = Calendar.current
        let now = Date()
        let dayComps = cal.dateComponents([.year, .month, .day], from: now)
        let dayKey = "\(dayComps.year ?? 0)-\(dayComps.month ?? 0)-\(dayComps.day ?? 0)"
        let key = "\(dayKey)|\(resolvedLang.languageTag)|\(raw)" as NSString
        if let hit = mentionTimeCache.object(forKey: key) {
            return hit as String
        }
        guard let date = parse(raw) else { return "" }
        let isToday = cal.isDateInToday(date)
        let isYesterday = !isToday && cal.isDateInYesterday(date)
        let sameYear = cal.component(.year, from: date) == cal.component(.year, from: now)
        lock.lock()
        let result: String
        if isToday {
            result = timeOnly.string(from: date)
        } else if isYesterday {
            let t = timeOnly.string(from: date)
            result = resolvedLang.isChinese ? "昨天 \(t)" : "Yesterday \(t)"
        } else if sameYear {
            result = resolvedLang.isChinese
                ? zhSameYearDateTime.string(from: date)
                : enSameYearDateTime.string(from: date)
        } else {
            result = resolvedLang.isChinese
                ? zhOtherYearDateTime.string(from: date)
                : enOtherYearDateTime.string(from: date)
        }
        lock.unlock()
        mentionTimeCache.setObject(result as NSString, forKey: key)
        return result
    }
}

struct RunTiming: Equatable, Sendable {
    let start: Date
    let end: Date?
    let isTicking: Bool
}

enum LeverDuration {
    /// Formats an elapsed duration in seconds matching Desktop `RunWork.tsx`.
    static func format(_ elapsedSeconds: TimeInterval) -> String? {
        guard elapsedSeconds.isFinite, elapsedSeconds >= 0 else { return nil }
        let total = Int(floor(elapsedSeconds))
        var parts: [String] = []
        if total >= 3600 {
            parts.append(L("\(total / 3600) 小时", "\(total / 3600)h"))
        }
        if total >= 60 {
            parts.append(L("\((total / 60) % 60) 分", "\((total / 60) % 60)m"))
        }
        parts.append(L("\(total % 60) 秒", "\(total % 60)s"))
        return parts.joined(separator: " ")
    }
}

extension ArchiveRecord {
    /// Resolves start/end timing for a run, matching Desktop `RunWork.tsx` semantics:
    /// - Start prefers `startedAt` and falls back to `createdAt`.
    /// - End uses `finishedAt` (or legacy archive `updatedAt` for terminal runs).
    /// - Active working/waiting runs without a finish time tick live every second.
    func resolvedRunTiming(effectiveStatus: String? = nil) -> RunTiming? {
        let st = effectiveStatus ?? status
        guard st != "sending", st != "queued" else { return nil }
        let startRaw = (startedAt?.isEmpty == false) ? startedAt : createdAt
        guard let start = LeverDate.parse(startRaw) else { return nil }

        let endRaw: String? = {
            if let f = finishedAt, !f.isEmpty { return f }
            if let s = st, ["completed", "failed", "interrupted", "cancelled"].contains(s),
               let u = updatedAt, !u.isEmpty {
                return u
            }
            return nil
        }()

        if let end = LeverDate.parse(endRaw) {
            guard end >= start else { return nil }
            return RunTiming(start: start, end: end, isTicking: false)
        }

        let ticking = st == "starting" || st == "running" || st == "cancelling" || st == "waiting_user"
        guard ticking else { return nil }
        return RunTiming(start: start, end: nil, isTicking: true)
    }
}

/// Mirrors Desktop `web/src/features/chat/useRunResponse.tsx` item grouping and
/// completed-run folding so iOS automatically folds intermediate text outputs alongside
/// tool/reasoning steps once a run completes with a final text response.
struct RunResponseBreakdown: Equatable, Sendable {
    let visibleContentItems: [RunItem]
    let collapsedTextItems: [RunItem]
    let embeddedToolItems: [RunItem]
    let effectiveToolItems: [RunItem]
    let expandedWorkItems: [RunItem]
    let subagentItems: [RunItem]
    let hasChronologicalInterleaving: Bool
    let displayedToolStepCount: Int
    let isWorkCollapsed: Bool
    let needsLazyStepsLoad: Bool
    let anchoredQuestionIds: Set<String>

    var hasCollapsibleWork: Bool {
        displayedToolStepCount > 0 || !collapsedTextItems.isEmpty
    }

    var allVisibleAssistantText: String {
        visibleContentItems
            .filter { $0.kind == "text" }
            .map(\.displayText)
            .filter(\.hasNonWhitespace)
            .joined(separator: "\n\n")
    }

    static func isRedundantDelegationTool(_ item: RunItem) -> Bool {
        let k = item.kind.lowercased()
        let t = (item.title ?? "").lowercased()
        return k == "subagent_start" || t.contains("subagent_start")
            || k == "delegate_start" || k == "delegate_wait" || k == "delegate_cancel"
            || t.contains("delegate_start") || t.contains("delegate_wait") || t.contains("delegate_cancel")
    }

    static func hasVisibleContent(_ item: RunItem) -> Bool {
        item.displayText.hasNonWhitespace || !item.displayAttachments.isEmpty
    }

    static func isEmptyReasoning(_ item: RunItem) -> Bool {
        item.kind == "reasoning"
            && !item.displayText.hasNonWhitespace
            && (item.imageFiles ?? []).isEmpty
    }

    static func isActivityItem(_ item: RunItem) -> Bool {
        item.kind != "text" && item.kind != "user" && item.kind != "question" && item.kind != "subagent"
    }

    static let shortNarrationMaxRunes = 160
    private static let inlineVisualizationMarker = "\u{E200}visualize\u{E202}"

    private static func hasMarkdownImageSyntax(_ line: String) -> Bool {
        var rest = line[...]
        while let start = rest.range(of: "![") {
            let afterAlt = rest[start.upperBound...]
            guard let mid = afterAlt.range(of: "](") else { return false }
            if afterAlt[mid.upperBound...].contains(")") {
                return true
            }
            rest = afterAlt
        }
        return false
    }

    private static func isMarkdownHeadingLine(_ line: String) -> Bool {
        var idx = line.startIndex
        var hashes = 0
        while idx < line.endIndex && hashes < 6 && line[idx] == "#" {
            idx = line.index(after: idx)
            hashes += 1
        }
        guard hashes > 0, idx < line.endIndex else { return false }
        let sep = line[idx]
        guard sep == " " || sep == "\t" else { return false }
        return line[line.index(after: idx)...].contains { !$0.isWhitespace }
    }

    private static func isMarkdownCodeFenceLine(_ line: String) -> Bool {
        line.hasPrefix("```") || line.hasPrefix("~~~")
    }

    private static func isMarkdownTableRowLine(_ line: String) -> Bool {
        guard line.count >= 3, line.hasPrefix("|"), line.hasSuffix("|") else { return false }
        var pipes = 0
        for ch in line where ch == "|" {
            pipes += 1
            if pipes >= 3 { return true }
        }
        return false
    }

    private static func isMarkdownBlockquoteLine(_ line: String) -> Bool {
        guard line.hasPrefix(">") else { return false }
        let second = line.index(after: line.startIndex)
        guard second < line.endIndex else { return false }
        let sep = line[second]
        guard sep == " " || sep == "\t" else { return false }
        return line[line.index(after: second)...].contains { !$0.isWhitespace }
    }

    private static func isMarkdownListItemLine(_ line: String) -> Bool {
        guard let first = line.first else { return false }
        let second = line.index(after: line.startIndex)
        if (first == "-" || first == "*" || first == "+"), second < line.endIndex {
            let sep = line[second]
            if sep == " " || sep == "\t" {
                return line[line.index(after: second)...].contains { !$0.isWhitespace }
            }
        }
        var idx = line.startIndex
        var digits = 0
        while idx < line.endIndex, let ascii = line[idx].asciiValue, ascii >= 48 && ascii <= 57 {
            idx = line.index(after: idx)
            digits += 1
        }
        guard digits > 0, idx < line.endIndex else { return false }
        let punct = line[idx]
        guard punct == "." || punct == ")" else { return false }
        let afterPunct = line.index(after: idx)
        guard afterPunct < line.endIndex else { return false }
        let sep = line[afterPunct]
        guard sep == " " || sep == "\t" else { return false }
        return line[line.index(after: afterPunct)...].contains { !$0.isWhitespace }
    }

    static func isCollapsibleCompletedNarration(_ item: RunItem) -> Bool {
        if item.isFinalPhase
            || !(item.citations ?? []).isEmpty
            || !(item.imageFiles ?? []).isEmpty
            || !item.displayAttachments.isEmpty {
            return false
        }
        let trimmed = item.displayText.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty {
            return true
        }
        if trimmed.unicodeScalars.count > shortNarrationMaxRunes {
            return false
        }
        if trimmed.contains(inlineVisualizationMarker) {
            return false
        }

        let normalized = trimmed
            .replacingOccurrences(of: "\r\n", with: "\n")
            .replacingOccurrences(of: "\r", with: "\n")

        var listItems = 0
        var sawNonBlank = false
        var sawBlankAfterNonBlank = false
        for rawLine in normalized.split(separator: "\n", omittingEmptySubsequences: false) {
            let line = rawLine.trimmingCharacters(in: .whitespacesAndNewlines)
            if line.isEmpty {
                if sawNonBlank {
                    sawBlankAfterNonBlank = true
                }
                continue
            }
            if sawBlankAfterNonBlank {
                return false
            }
            sawNonBlank = true

            if hasMarkdownImageSyntax(line)
                || isMarkdownHeadingLine(line)
                || isMarkdownCodeFenceLine(line)
                || isMarkdownTableRowLine(line)
                || isMarkdownBlockquoteLine(line) {
                return false
            }
            if isMarkdownListItemLine(line) {
                listItems += 1
                if listItems >= 2 {
                    return false
                }
            }
        }
        return true
    }

    static func isRetainedCompletedText(_ item: RunItem, isContinued: Bool) -> Bool {
        guard item.kind == "text", hasVisibleContent(item) else { return false }
        if isContinued || item.isFinalPhase {
            return true
        }
        return !isCollapsibleCompletedNarration(item)
    }

    static func hasMultipleTextItems(in run: ArchiveRecord) -> Bool {
        var count = 0
        for item in run.items ?? [] where item.kind == "text" && hasVisibleContent(item) {
            count += 1
            if count > 1 { return true }
        }
        return false
    }

    static func visibleTextItemIDs(in run: ArchiveRecord) -> Set<String> {
        Set((run.items ?? []).compactMap { item in
            item.kind == "text" && hasVisibleContent(item) ? item.id : nil
        })
    }

    static func satisfiesExpectedSteps(
        _ items: [RunItem],
        expectedCount: Int,
        requireFullTimeline: Bool,
        requiredTextIds: Set<String> = []
    ) -> Bool {
        let target = max(1, expectedCount)
        let hasText = items.contains { $0.kind == "text" && hasVisibleContent($0) }
        if requireFullTimeline && !hasText {
            return false
        }
        if hasText {
            if !requiredTextIds.isEmpty {
                let present = Set(items.filter { $0.kind == "text" }.map(\.id))
                if !requiredTextIds.isSubset(of: present) {
                    return false
                }
            }
            let rawTools = items.filter(isActivityItem).count
            if rawTools >= target {
                return true
            }
            var ordinaryIndices: [Int] = []
            for (idx, item) in items.enumerated() {
                if item.kind == "subagent" || item.kind == "user" || item.kind == "question" {
                    continue
                }
                if item.kind == "text" && !hasVisibleContent(item) {
                    continue
                }
                if item.kind == "reasoning" && isEmptyReasoning(item) {
                    continue
                }
                ordinaryIndices.append(idx)
            }
            let lastOrdinaryIdx = ordinaryIndices.last
            let omittedCount = ordinaryIndices.reduce(0) { count, idx in
                if idx == lastOrdinaryIdx { return count }
                let item = items[idx]
                if isRetainedCompletedText(item, isContinued: false) { return count }
                return count + 1
            }
            return omittedCount >= target
        }
        return items.filter(isActivityItem).count >= target
    }

    static func visibleContentItems(
        for run: ArchiveRecord,
        effectiveStatus: String? = nil,
        requestsById: [String: ArchiveRecord] = [:]
    ) -> [RunItem] {
        build(
            run: run,
            effectiveStatus: effectiveStatus ?? run.status,
            requestsById: requestsById,
            hasDelegatedRuns: false,
            lazySteps: nil
        ).visibleContentItems
    }

    static func build(
        run: ArchiveRecord,
        effectiveStatus: String?,
        requestsById: [String: ArchiveRecord],
        hasDelegatedRuns: Bool,
        lazySteps: [RunItem]?
    ) -> RunResponseBreakdown {
        let rawItems = run.items ?? []
        let lazyItems = lazySteps ?? []
        let expectedSteps = run.stepCount ?? 0
        let isCompleted = effectiveStatus == "completed"
        let isContinued = run.continued == true

        func filterActivity(_ items: [RunItem]) -> [RunItem] {
            items.filter { item in
                guard isActivityItem(item) else { return false }
                if isEmptyReasoning(item) { return false }
                if hasDelegatedRuns && isRedundantDelegationTool(item) { return false }
                return true
            }
        }

        let subagentItems: [RunItem] = {
            let rawSubs = rawItems.filter { $0.kind == "subagent" }
            return rawSubs.isEmpty ? lazyItems.filter { $0.kind == "subagent" } : rawSubs
        }()
        let rawEmbeddedActivity = rawItems.filter(isActivityItem)
        let embeddedTools = filterActivity(rawItems)
        let hasEmbeddedTools = !rawEmbeddedActivity.isEmpty

        let lazyRawActivity = lazyItems.filter(isActivityItem)
        let lazyHasText = lazyItems.contains { $0.kind == "text" && hasVisibleContent($0) }
        let lazyMatchesRawTexts: Bool = {
            guard lazyHasText else { return false }
            let lazyById = Dictionary(lazyItems.map { ($0.id, $0) }, uniquingKeysWith: { _, latest in latest })
            for item in rawItems where item.kind == "text" && hasVisibleContent(item) {
                guard lazyById[item.id]?.displayText == item.displayText else { return false }
            }
            return true
        }()

        let canUseFullLazyTimeline = !hasEmbeddedTools
            && isCompleted
            && !lazyItems.isEmpty
            && lazyMatchesRawTexts
        let hasNoRemoteSteps = !hasEmbeddedTools && expectedSteps == 0 && lazyItems.isEmpty

        if hasEmbeddedTools || canUseFullLazyTimeline || hasNoRemoteSteps {
            let source = canUseFullLazyTimeline ? lazyItems : rawItems
            var ordinaryCount = 0
            var lastOrdinaryIndex: Int?
            var contentItems: [RunItem] = []
            var anchoredQuestionIds = Set<String>()
            var hasInteractiveItem = false

            for (idx, item) in source.enumerated() {
                if item.kind == "subagent" {
                    continue
                }
                if item.kind == "question" {
                    if requestsById[item.id] != nil {
                        ordinaryCount += 1
                        lastOrdinaryIndex = idx
                        contentItems.append(item)
                        anchoredQuestionIds.insert(item.id)
                        hasInteractiveItem = true
                    }
                    continue
                }
                if item.kind == "user" {
                    hasInteractiveItem = true
                    if hasVisibleContent(item) {
                        ordinaryCount += 1
                        lastOrdinaryIndex = idx
                        contentItems.append(item)
                    }
                    continue
                }
                if item.kind == "text" {
                    if hasVisibleContent(item) {
                        ordinaryCount += 1
                        lastOrdinaryIndex = idx
                        contentItems.append(item)
                    }
                    continue
                }
                if isEmptyReasoning(item) {
                    continue
                }
                ordinaryCount += 1
                lastOrdinaryIndex = idx
            }

            let lastOrdinary = lastOrdinaryIndex.map { source[$0] }
            let shouldCollapse = isCompleted
                && !hasInteractiveItem
                && (ordinaryCount > 1 || (!canUseFullLazyTimeline && expectedSteps > 0))
                && lastOrdinary?.kind == "text"

            let visibleContent: [RunItem]
            let collapsedTexts: [RunItem]
            var expandedWork: [RunItem] = []

            let effectiveTools = canUseFullLazyTimeline ? filterActivity(source) : embeddedTools
            if shouldCollapse, let finalIdx = lastOrdinaryIndex {
                var keptVisible: [RunItem] = []
                var earlierTexts: [RunItem] = []
                for (idx, item) in source.enumerated() {
                    if idx == finalIdx {
                        keptVisible.append(item)
                        continue
                    }
                    if item.kind == "text" {
                        if hasVisibleContent(item) {
                            if isRetainedCompletedText(item, isContinued: isContinued) {
                                keptVisible.append(item)
                            } else {
                                earlierTexts.append(item)
                                expandedWork.append(item)
                            }
                        }
                    } else if isActivityItem(item) {
                        if isEmptyReasoning(item) { continue }
                        if hasDelegatedRuns && isRedundantDelegationTool(item) { continue }
                        expandedWork.append(item)
                    }
                }
                visibleContent = keptVisible
                collapsedTexts = earlierTexts
            } else {
                visibleContent = contentItems
                collapsedTexts = []
                expandedWork = effectiveTools
            }

            let toolCount = effectiveTools.count
            return RunResponseBreakdown(
                visibleContentItems: visibleContent,
                collapsedTextItems: collapsedTexts,
                embeddedToolItems: embeddedTools,
                effectiveToolItems: effectiveTools,
                expandedWorkItems: expandedWork,
                subagentItems: subagentItems,
                hasChronologicalInterleaving: true,
                displayedToolStepCount: toolCount,
                isWorkCollapsed: shouldCollapse,
                needsLazyStepsLoad: false,
                anchoredQuestionIds: anchoredQuestionIds
            )
        }

        // Lazy / partial run (`steps=lazy` or `steps=collapsed` before full hydration,
        // or tool-only cache / legacy `/steps` payload).
        var contentItems: [RunItem] = []
        var anchoredQuestionIds = Set<String>()
        var hasInteractiveItem = false

        for item in rawItems {
            if item.kind == "question" {
                if requestsById[item.id] != nil {
                    contentItems.append(item)
                    anchoredQuestionIds.insert(item.id)
                    hasInteractiveItem = true
                }
            } else if item.kind == "user" {
                hasInteractiveItem = true
                if hasVisibleContent(item) {
                    contentItems.append(item)
                }
            } else if item.kind == "text" && hasVisibleContent(item) {
                contentItems.append(item)
            }
        }

        let lastContent = contentItems.last
        let shouldCollapse = isCompleted
            && !hasInteractiveItem
            && (contentItems.count > 1 || expectedSteps > 0)
            && lastContent?.kind == "text"

        let visibleContent: [RunItem]
        let collapsedTexts: [RunItem]
        if shouldCollapse, let finalItem = lastContent {
            var keptVisible: [RunItem] = []
            var earlierTexts: [RunItem] = []
            for (idx, item) in contentItems.enumerated() {
                if idx == contentItems.count - 1 {
                    keptVisible.append(finalItem)
                } else if isRetainedCompletedText(item, isContinued: isContinued) {
                    keptVisible.append(item)
                } else {
                    earlierTexts.append(item)
                }
            }
            visibleContent = keptVisible
            collapsedTexts = earlierTexts
        } else {
            visibleContent = contentItems
            collapsedTexts = []
        }

        let effectiveTools = lazyItems.isEmpty ? embeddedTools : filterActivity(lazyItems)
        let displayedTools: Int = {
            if hasDelegatedRuns && lazySteps != nil {
                return effectiveTools.count
            }
            return max(effectiveTools.count, expectedSteps)
        }()
        let needsTextInterleaving = !collapsedTexts.isEmpty && !lazyMatchesRawTexts && expectedSteps > 0
        let needsMoreTools = expectedSteps > 0 && (lazySteps == nil || lazyRawActivity.count < expectedSteps)
        let needsLoad = needsMoreTools || needsTextInterleaving

        return RunResponseBreakdown(
            visibleContentItems: visibleContent,
            collapsedTextItems: collapsedTexts,
            embeddedToolItems: embeddedTools,
            effectiveToolItems: effectiveTools,
            expandedWorkItems: collapsedTexts + effectiveTools,
            subagentItems: subagentItems,
            hasChronologicalInterleaving: collapsedTexts.isEmpty,
            displayedToolStepCount: displayedTools,
            isWorkCollapsed: shouldCollapse,
            needsLazyStepsLoad: needsLoad,
            anchoredQuestionIds: anchoredQuestionIds
        )
    }
}

func formatEffortLabel(_ raw: String) -> String {
    switch raw.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() {
    case "default": return "Default"
    case "none": return "None"
    case "off": return "Off"
    case "minimal": return "Minimal"
    case "low": return "Low"
    case "medium", "med": return "Medium"
    case "high": return "High"
    case "xhigh", "extra_high", "extra-high", "extra high": return "XHigh"
    case "max": return "Max"
    case "ultra": return "Ultra"
    case "persistent": return "Persistent"
    default: return raw.capitalized
    }
}

private enum ModelDisplayNameCache {
    static let cache: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 256
        return c
    }()
    static let knownVendors: Set<String> = [
        "openai", "anthropic", "google", "deepseek", "xai", "x-ai",
        "meta", "meta-llama", "mistral", "mistralai", "qwen", "zhipu", "moonshot", "moonshotai",
    ]
    static let familyPrefixes = ["chatgpt", "deepseek", "claude", "gemini", "gpt"]
    static let acronyms: Set<String> = ["ai", "api", "oss", "vl", "hd", "xl", "llm"]

    static func isLowerSlugASCII(_ s: String) -> Bool {
        let bytes = s.utf8
        guard let first = bytes.first,
              (first >= 0x61 && first <= 0x7A) || (first >= 0x30 && first <= 0x39) else {
            return false
        }
        for b in bytes {
            let ok = (b >= 0x61 && b <= 0x7A) || (b >= 0x30 && b <= 0x39)
                || b == 0x2E || b == 0x5F || b == 0x5B || b == 0x5D || b == 0x2D
            if !ok { return false }
        }
        return true
    }
}

/// Formats model names compactly by removing redundant vendor/family prefixes
/// (e.g. `gpt-`, `GPT-`, `Claude `, `Gemini `, `DeepSeek `) and humanizing
/// hyphenated slugs (`gpt-6.2-sol` -> `6.2 Sol`, `Gemini 4 Neon` -> `4 Neon`,
/// `Claude Opus 5.5` -> `Opus 5.5`).
func compactModelDisplayName(_ raw: String) -> String {
    let key = raw as NSString
    if let hit = ModelDisplayNameCache.cache.object(forKey: key) {
        return hit as String
    }
    let result = computeCompactModelDisplayName(raw)
    ModelDisplayNameCache.cache.setObject(result as NSString, forKey: key)
    return result
}

private func computeCompactModelDisplayName(_ raw: String) -> String {
    let trimmed = raw.trimmedFast
    guard !trimmed.isEmpty else { return trimmed }

    var working = trimmed

    // 1. Strip optional known vendor namespace (e.g. "openai/gpt-6.2-sol").
    if let slash = working.lastIndex(of: "/") {
        let vendor = working[..<slash].lowercased()
        let tail = String(working[working.index(after: slash)...]).trimmedFast
        if !tail.isEmpty && ModelDisplayNameCache.knownVendors.contains(vendor) {
            working = tail
        }
    }

    // 2. Strip redundant family prefix when followed by separator and non-empty remainder.
    let lower = working.lowercased()
    var strippedPrefix = false
    for prefix in ModelDisplayNameCache.familyPrefixes {
        if lower.hasPrefix(prefix), working.count > prefix.count {
            let afterPrefix = working.index(working.startIndex, offsetBy: prefix.count)
            let sep = working[afterPrefix]
            if sep == "-" || sep == "_" || sep == " " {
                let remainder = working[afterPrefix...]
                    .drop(while: { $0 == "-" || $0 == "_" || $0 == " " })
                if !remainder.isEmpty {
                    working = String(remainder)
                    strippedPrefix = true
                    break
                }
            }
        }
    }

    // 3. Humanize hyphenated slugs (or single-token lowercase remainders after stripping a slug prefix)
    //    into spaced display labels.
    let isSlug = !working.contains(" ") && working.contains("-")
    let isLowerSlug = isSlug && working == working.lowercased()
    let isLowerSingleAfterStrip = strippedPrefix && !working.contains(" ") && working == working.lowercased()
    if (strippedPrefix && isSlug) || isLowerSingleAfterStrip || (isLowerSlug && ModelDisplayNameCache.isLowerSlugASCII(working)) {
        let rawTokens = working.split(separator: "-", omittingEmptySubsequences: true).map(String.init)
        var merged: [String] = []
        var i = 0
        while i < rawTokens.count {
            let cur = rawTokens[i]
            let prevIsNumber = merged.last?.allSatisfy(\.isNumber) == true
            if i + 1 < rawTokens.count,
               !prevIsNumber,
               cur.count == 1, cur.allSatisfy(\.isNumber) {
                let next = rawTokens[i + 1]
                if next.count == 1 && next.allSatisfy(\.isNumber) {
                    merged.append("\(cur).\(next)")
                    i += 2
                    continue
                }
                if let bracket = next.firstIndex(of: "["),
                   next[..<bracket].count == 1,
                   next[..<bracket].allSatisfy(\.isNumber) {
                    merged.append("\(cur).\(next)")
                    i += 2
                    continue
                }
            }
            merged.append(cur)
            i += 1
        }

        let formatted = merged.map { token -> String in
            let lowerToken = token.lowercased()
            if ModelDisplayNameCache.acronyms.contains(lowerToken) { return lowerToken.uppercased() }
            // Preserve OpenAI o-series lowercase (e.g. o1, o3, o4).
            if lowerToken.count >= 2, lowerToken.first == "o", lowerToken.dropFirst().allSatisfy(\.isNumber) {
                return lowerToken
            }
            // Short letter+version markers like v4, v3.5, r1, k2 -> V4, V3.5, R1, K2.
            if token == lowerToken, token.count >= 2, let first = token.first, first.isLetter {
                let rest = token.dropFirst()
                if rest.first?.isNumber == true, rest.allSatisfy({ $0.isNumber || $0 == "." }) {
                    return String(first).uppercased() + rest
                }
            }
            // Preserve tokens starting with a digit (e.g. 6.2, 4, 4o, 5.5[1m]).
            if token.first?.isNumber == true {
                return token
            }
            // Preserve already-capitalized/mixed-case words; Title-Case all-lowercase words.
            if token == lowerToken {
                return token.prefix(1).uppercased() + token.dropFirst()
            }
            return token
        }
        let joined = formatted.joined(separator: " ")
        if !joined.isEmpty { return joined }
    }

    return working
}

private enum MarkdownPreviewCache {
    static let shared: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 512
        return c
    }()
}

func stripMarkdownPreview(_ raw: String, maxLength: Int = 280) -> String {
    guard !raw.isEmpty else { return "" }
    let cacheable = raw.utf8.count <= 1024
    let cacheKey: NSString? = cacheable ? ("\(maxLength)|\(raw)" as NSString) : nil
    if let cacheKey, let hit = MarkdownPreviewCache.shared.object(forKey: cacheKey) {
        return hit as String
    }
    let scanLimit = maxLength * 3
    let scanSource: String = raw.utf8.count > scanLimit * 3 ? String(raw.prefix(scanLimit)) : raw
    var out = ""
    out.reserveCapacity(min(scanSource.utf8.count, maxLength + 32))
    var collected = 0
    scanSource.enumerateLines { line, stop in
        var slice = line[...]
        while let first = slice.first, first == " " || first == "\t" {
            slice.removeFirst()
        }
        while let first = slice.first, first == "#" || first == ">" || first == "-" || first == "*" {
            slice.removeFirst()
            while let ws = slice.first, ws == " " || ws == "\t" {
                slice.removeFirst()
            }
        }
        while let last = slice.last, last == " " || last == "\t" {
            slice.removeLast()
        }
        if !slice.isEmpty && !slice.hasPrefix("```") {
            if !out.isEmpty {
                out.append(" ")
                collected += 1
            }
            let remaining = maxLength - collected
            if remaining <= 0 {
                stop = true
                return
            }
            let prefix = slice.prefix(remaining)
            out.append(contentsOf: prefix)
            collected += prefix.count
            if collected >= maxLength {
                stop = true
            }
        }
    }
    if out.contains("**") {
        out = out.replacingOccurrences(of: "**", with: "")
    }
    if out.contains("`") {
        out = out.replacingOccurrences(of: "`", with: "")
    }
    if let cacheKey {
        MarkdownPreviewCache.shared.setObject(out as NSString, forKey: cacheKey)
    }
    return out
}

func isActiveRunStatus(_ status: String?) -> Bool {
    switch status {
    case "starting", "running", "waiting_user", "cancelling", "unknown":
        return true
    default:
        return false
    }
}

func isExecutingRunStatus(_ status: String?) -> Bool {
    switch status {
    case "starting", "running", "cancelling":
        return true
    default:
        return false
    }
}

func blocksClearingRunStatus(_ status: String?) -> Bool {
    switch status {
    case "starting", "running", "waiting_user", "cancelling", "unknown", "queued":
        return true
    default:
        return false
    }
}

func runStatusPriority(_ status: String?) -> Int {
    switch status {
    case "waiting_user": return 6
    case "running": return 5
    case "starting": return 4
    case "cancelling": return 3
    case "unknown": return 2
    case "queued": return 1
    case "paused": return 0
    default: return -1
    }
}

func runStatusLabel(_ status: String?) -> String {
    switch status {
    case "sending": return L("发送中…", "Sending…")
    case "starting": return L("启动中", "Starting")
    case "running": return L("运行中", "Running")
    case "waiting_user": return L("等你审批", "Needs Approval")
    case "cancelling": return L("停止中", "Stopping")
    case "queued": return L("排队中", "Queued")
    case "paused": return L("已暂停", "Paused")
    case "completed": return L("已完成", "Completed")
    case "failed": return L("执行失败", "Failed")
    case "interrupted", "cancelled": return L("已停止", "Stopped")
    case "unknown": return L("需确认", "Needs Review")
    case "unverifiable": return L("结果待确认", "Unverified")
    case "pending": return L("等待确认", "Pending")
    case "answered": return L("已处理", "Answered")
    default: return status ?? ""
    }
}

// Native Owner responses are decoded directly. Older paired devices keep their
// archive decoder. Both feed the same SwiftUI presentation types.
struct PeerNodeInfo: Codable, Sendable, Equatable {
    let protocolVersion: Int
    let minCompatibleProtocol: Int
    let features: [String]
    let accessLevel: String
    let cacheEpoch: String?
    var draining: Bool? = nil
    var readOnlyFs: Bool? = nil
    var browseRoots: [AdminBrowseRoot]? = nil
    var delegationEnabled: Bool? = nil
    var leverVersion: String? = nil

    var supportsChat: Bool { minCompatibleProtocol <= 1 && protocolVersion >= 1 && features.contains("peer_v1") }
    var supportsAgentManage: Bool { supportsChat && features.contains("agent_manage_v1") && accessLevel == "admin" }
    var supportsDelegation: Bool { supportsChat && features.contains("delegation_v1") }
    var supportsUsage: Bool { supportsChat && features.contains("usage_v1") }
    var supportsModelRefresh: Bool { supportsChat && features.contains("model_refresh_v1") }
    var isDemo: Bool { features.contains("demo_v1") }
}

struct DelegatedRunSpec: Codable, Sendable, Equatable, Identifiable {
    var subagent: Bool? = nil
    var chatId: String
    var sessionId: String
    var runId: String
    var topic: Bool? = nil
    var hubId: String? = nil
    var spaceId: String? = nil
    var deviceId: String? = nil
    var deviceName: String? = nil
    var agentId: String
    var agentName: String? = nil
    var title: String
    var delegationId: String? = nil
    var parentSessionId: String? = nil
    var remoteRowId: String? = nil
    var status: String
    var turn: Int? = nil
    var turns: Int? = nil
    var provider: String? = nil
    var model: String? = nil
    var workspace: String? = nil
    var workingCopyName: String? = nil
    var summary: String? = nil
    var receiptCompletedAt: String? = nil
    var remoteRequests: [PeerHistory.Request]? = nil

    var id: String {
        if let row = remoteRowId, !row.isEmpty { return "remote:\(row)" }
        if let did = delegationId, !did.isEmpty { return "local:\(did)" }
        return "\(deviceId ?? ""):\(sessionId):\(runId)"
    }

    var isRemote: Bool {
        if let dev = deviceId, !dev.isEmpty { return true }
        return remoteRowId?.isEmpty == false
    }

    var isBackgroundTopic: Bool {
        !isRemote && subagent != true && topic == true && !sessionId.isEmpty && delegationId == sessionId
    }

    var displayAgentName: String {
        if subagent == true { return model ?? L("子 Agent", "Subagent") }
        if let n = agentName, !n.isEmpty { return n }
        return title.isEmpty ? L("协作 Agent", "Collaborator") : title
    }

    var asTargetSpec: DelegationTargetSpec {
        DelegationTargetSpec(
            chatId: chatId,
            sessionId: sessionId,
            runId: runId,
            topic: topic,
            hubId: hubId,
            spaceId: spaceId,
            deviceId: deviceId,
            deviceName: deviceName,
            agentId: agentId,
            agentName: agentName,
            title: title
        )
    }

    var remoteRequestRecords: [ArchiveRecord] {
        (remoteRequests ?? []).map(\.record)
    }
}

struct ChatDelegationsSpec: Codable, Sendable, Equatable {
    var outgoing: [String: [DelegatedRunSpec]]? = nil
    var source: DelegationTargetSpec? = nil
    var sources: [String: DelegationTargetSpec]? = nil
}

struct PeerIndex: Decodable {
    struct Agent: Decodable {
        struct Profile: Decodable {
            let projectId, description, instructions, provider, model, effort, speed, permission: String?
            let fast: Bool?
            let roots: [WorkspaceRoot]?
            let primaryRootId: String?
            let skills, disabledSkills: [String]?
            let delegationPolicy: String?
            let delegations: [DelegationRuleSpec]?
            let acceptDelegations, allowRemoteDelegation: Bool?
            let maxDelegationDepth: Int?
            let backgroundTopicModel: ModelTargetSpec?
            let subagentModel: ModelTargetSpec?
            let delegationWaitMode: String?
            let memoryEnabled, memoryIsolateExternal, disableNativeMemory: Bool?
        }
        let id, name: String
        let createdAt, updatedAt: String?
        let localOnly, archived: Bool?
        let avatar: AvatarSpec?
        let profile: Profile
        var record: ArchiveRecord {
            var r = ArchiveRecord(kind: "agent", id: id)
            r.title = name
            r.createdAt = createdAt
            r.updatedAt = updatedAt
            r.localOnly = localOnly
            r.archived = archived
            r.avatarSpec = avatar
            r.projectId = profile.projectId
            r.description = profile.description
            r.instructions = profile.instructions
            r.provider = profile.provider
            r.model = profile.model
            r.effort = profile.effort
            r.fast = profile.fast
            r.speed = profile.speed
            r.permission = profile.permission
            r.workspaceRoots = profile.roots
            r.primaryRootId = profile.primaryRootId
            r.skills = profile.skills
            r.disabledSkills = profile.disabledSkills
            r.delegationPolicy = profile.delegationPolicy
            r.delegations = profile.delegations
            r.acceptDelegations = profile.acceptDelegations
            r.allowRemoteDelegation = profile.allowRemoteDelegation
            r.maxDelegationDepth = profile.maxDelegationDepth
            r.memoryEnabled = profile.memoryEnabled
            r.memoryIsolateExternal = profile.memoryIsolateExternal
            r.disableNativeMemory = profile.disableNativeMemory
            r.backgroundTopicModel = profile.backgroundTopicModel
            r.subagentModel = profile.subagentModel
            r.delegationWaitMode = profile.delegationWaitMode
            return r
        }
    }
    struct Chat: Decodable {
        let id, agentId, title: String
        let source: String?
        let channel: String?
        let taskId: String?
        let noteId: String?
        let taskSourceId: String?
        let localOnly: Bool?
        let sharedScope: SharedScopeSpec?
        let delegationSender: DelegationSenderSpec?
        let createdAt, updatedAt: String?
        var record: ArchiveRecord {
            var r = ArchiveRecord(kind: "chat", id: id, agentId: agentId, title: title, createdAt: createdAt, updatedAt: updatedAt)
            r.source = source
            r.channel = channel
            r.taskId = taskId
            r.noteId = noteId
            r.taskSourceId = taskSourceId
            r.localOnly = localOnly
            r.sharedScope = sharedScope
            r.delegationSender = delegationSender
            return r
        }
    }
    struct ChannelOrigin: Decodable {
        let channel: String?
        let botId: String?
        let botName: String?
    }
    struct Session: Decodable {
        let id, chatId, agentId, kind: String
        let source, taskId, automationId: String?
        let channel: ChannelOrigin?
        let delegationSender: DelegationSenderSpec?
        let title, preview, messageAt, finishedAt, sourceRunId, parentRunId, workingCopyId, workingCopyName: String?
        let unreadSequence, readSequence, readAt, manualUnreadSequence, clearedSequence, pinnedAt: Int64?
        let queuePaused, backgroundOnly: Bool?
        let createdAt: String?
        let selection: ModelSelection?
        let comparison: ComparisonOrigin?
        let opening: TopicOpening?
        let handoffFrom: SessionHandoff?
        let evidences: [SessionEvidence]?
        let contextResets: [ContextReset]?
        var record: ArchiveRecord {
            var r = ArchiveRecord(kind: "session", id: id, agentId: agentId, chatId: chatId, title: title, type: kind)
            r.source = source; r.taskId = taskId; r.automationId = automationId
            r.channel = channel?.channel; r.delegationSender = delegationSender
            r.preview = preview; r.messageAt = messageAt; r.finishedAt = finishedAt; r.sourceRunId = sourceRunId
            r.parentRunId = parentRunId; r.backgroundOnly = backgroundOnly
            r.workingCopyId = workingCopyId; r.workingCopyName = workingCopyName
            r.unreadSequence = unreadSequence; r.readSequence = readSequence; r.readAt = readAt; r.manualUnreadSequence = manualUnreadSequence; r.clearedSequence = clearedSequence; r.pinnedAt = pinnedAt
            r.queuePaused = queuePaused; r.createdAt = createdAt; r.comparison = comparison; r.opening = opening; r.handoffFrom = handoffFrom; r.evidences = evidences; r.contextResets = contextResets
            r.provider = selection?.provider; r.model = selection?.model; r.effort = selection?.effort
            r.fast = selection?.fast; r.speed = selection?.speed; r.permission = selection?.permission
            return r
        }
    }
    let delegationSettings: DelegationSettingsSpec?
    let permissionSettings: PermissionSettingsSpec?
    let agents: [Agent]?
    let agentGroups: [String: [DirectoryGroup]]?
    let chats: [Chat]?
    let conversations: [Session]?
    let activeRuns: [ArchiveRecord]?
    let runs: [PeerHistory.Run]?
    let requests: [PeerHistory.Request]?
    let cursor: Int64?
    let syncCursor: SyncCursor?
    let incremental: Bool?
    let noChanges: Bool?
    let reset: Bool?
    let allAgentIds: [String]?
    let allChatIds: [String]?
    let allConversationIds: [String]?
    var activeSessionStatusById: [String: (status: String, pending: Int)] {
        let visibility = delegationSettings?.effectiveVisibility ?? "silent"
        let showRunningDelegations = visibility == "running" || visibility == "always"
        var runMetaById: [String: (quiet: Bool, localDelegation: Bool)] = [:]
        for item in runs ?? [] {
            runMetaById[item.id] = (item.quiet == true, item.localDelegation == true)
        }
        var activeBySession: [String: (status: String, pending: Int)] = [:]
        for run in activeRuns ?? [] where run.superseded != true {
            guard let sid = run.sessionId, !sid.isEmpty else { continue }
            let st = run.status ?? ""
            let pending = run.pendingCount ?? 0
            let meta = runMetaById[run.id]
            let isQuiet = run.quiet == true || meta?.quiet == true
            let isLocalDelegation = run.localDelegation == true || meta?.localDelegation == true
            if isQuiet
                && st != "waiting_user"
                && st != "unknown"
                && pending == 0
                && !(showRunningDelegations && isLocalDelegation && isActiveRunStatus(st)) {
                continue
            }
            let prev = activeBySession[sid]
            let bestStatus: String
            if let prev, runStatusPriority(prev.status) > runStatusPriority(st) {
                bestStatus = prev.status
            } else {
                bestStatus = st
            }
            activeBySession[sid] = (bestStatus, (prev?.pending ?? 0) + pending)
        }
        // Also ensure any pending request from overview surfaces `waiting_user` even if its run was omitted.
        var pendingReqCountBySession: [String: Int] = [:]
        for req in requests ?? [] where req.status == "pending" && !req.sessionId.isEmpty {
            pendingReqCountBySession[req.sessionId, default: 0] += 1
        }
        for (sid, count) in pendingReqCountBySession where count > 0 {
            let prev = activeBySession[sid]
            let bestStatus: String
            if let prev, runStatusPriority(prev.status) > runStatusPriority("waiting_user") {
                bestStatus = prev.status
            } else {
                bestStatus = "waiting_user"
            }
            activeBySession[sid] = (bestStatus, max(prev?.pending ?? 0, count))
        }
        return activeBySession
    }

    var records: [ArchiveRecord] {
        let activeBySession = activeSessionStatusById
        let sessions = (conversations ?? []).map { sess -> ArchiveRecord in
            var r = sess.record
            if let active = activeBySession[sess.id] {
                let alreadyCleared = (sess.clearedSequence ?? 0) > 0 && (sess.clearedSequence ?? 0) >= (sess.unreadSequence ?? 0)
                if !(alreadyCleared && active.status == "paused") && !active.status.isEmpty {
                    r.activeStatus = active.status
                }
                if active.pending > 0 {
                    r.pendingCount = active.pending
                }
            }
            return r
        }
        let agentRecords = (agents ?? []).map { agent -> ArchiveRecord in
            var r = agent.record
            r.groups = agentGroups?[agent.id]
            return r
        }
        return agentRecords + (chats ?? []).map(\.record) + sessions
    }
}

struct PeerHistory: Decodable {
    struct Run: Decodable {
        let id, sessionId, chatId, input, status: String
        let agentId: String?
        let error, createdAt, startedAt, updatedAt, finishedAt: String?
        let superseded: Bool?
        let continued: Bool?
        let canSteer: Bool?
        let steerPending: Bool?
        let modelQueuePosition: Int?
        let canPause: Bool?
        let pauseRequested: Bool?
        let canFinishWaiting: Bool?
        let backgroundTasks: [RunBackgroundTask]?
        let backgroundOutcome: String?
        let allowApprovals: Bool?
        let permissionMutable: Bool?
        let automationId: String?
        let quiet: Bool?
        let localDelegation: Bool?
        let operation, delivery, steerRunId, comparisonId: String?
        let afterRunIds: [String]?
        let waitingOn: [RunDependency]?
        let scopePaths: [String]?
        let sequence, unreadSequence: Int64?
        let attachments: [AttachmentRef]?
        let references: [MessageReference]?
        let items: [RunItem]?
        let stepCount: Int?
        let files: [FileStat]?
        let diff: DiffSummary?
        let selection: ModelSelection?
        let createdAgents: [CreatedAgentRef]?
        let createdTopics: [CreatedTopicRef]?
        let notifications: [PeerScriptNotification]?
        let delegationReceipts: [DelegationReceiptSpec]?
        let quote: MessageQuote?
        let autoRetryAt: String?
        let autoRetryCount: Int?
        let autoRetryReason: String?
        let channel: ChannelTurnSpec?
        var record: ArchiveRecord {
            var r = ArchiveRecord(kind: "run", id: id, agentId: agentId, chatId: chatId, sessionId: sessionId, status: status)
            r.superseded = superseded
            r.continued = continued
            r.canSteer = canSteer
            r.steerPending = steerPending
            r.modelQueuePosition = modelQueuePosition
            r.canPause = canPause
            r.pauseRequested = pauseRequested
            r.canFinishWaiting = canFinishWaiting
            r.backgroundTasks = backgroundTasks
            r.backgroundOutcome = backgroundOutcome
            r.allowApprovals = allowApprovals
            r.permissionMutable = permissionMutable
            r.automationId = automationId
            r.quiet = quiet
            r.localDelegation = localDelegation
            r.operation = operation
            r.delivery = delivery
            r.steerRunId = steerRunId
            r.comparisonId = comparisonId
            r.afterRunIds = afterRunIds
            r.waitingOn = waitingOn
            r.scopePaths = scopePaths
            r.text = input
            r.items = items
            r.stepCount = stepCount
            r.files = files
            r.diff = diff
            r.sequence = sequence
            r.unreadSequence = unreadSequence
            r.attachments = attachments
            r.references = references
            r.createdAgents = createdAgents
            r.createdTopics = createdTopics
            r.notifications = notifications
            r.delegationReceipts = delegationReceipts
            r.quote = quote
            r.autoRetryAt = autoRetryAt
            r.autoRetryCount = autoRetryCount
            r.autoRetryReason = autoRetryReason
            r.channelTurn = channel
            r.error = error
            r.createdAt = createdAt
            r.startedAt = startedAt
            r.updatedAt = updatedAt
            r.finishedAt = finishedAt
            r.provider = selection?.provider
            r.model = selection?.model
            r.effort = selection?.effort
            r.fast = selection?.fast
            r.speed = selection?.speed
            r.permission = selection?.permission
            return r
        }
    }
    struct Request: Codable, Sendable, Equatable {
        let id, sessionId, chatId, runId, kind, status, title: String
        let detail: String?
        let delegationAgentId: String?
        let subagentId: String?
        let answeredByUserId: String?
        let options: [RequestOption]?
        let questions: [RequestQuestion]?
        let answer, allowOnce: RequestAnswer?
        let expiresAt: String?
        let autoAnswered: Bool?
        let clarifications: [RequestClarification]?
        let createdAt, updatedAt: String?
        var record: ArchiveRecord {
            var r = ArchiveRecord(kind: "request", id: id, chatId: chatId, sessionId: sessionId, runId: runId, title: title,
                                  status: status, type: kind, text: detail, questions: questions, options: options, answer: answer, allowOnce: allowOnce)
            r.delegationAgentId = delegationAgentId
            r.subagentId = subagentId
            r.answeredByUserId = answeredByUserId
            r.expiresAt = expiresAt
            r.autoAnswered = autoAnswered
            r.clarifications = clarifications
            r.createdAt = createdAt
            r.updatedAt = updatedAt
            return r
        }
    }
    struct Entry: Decodable {
        let sequence: Int64?
        let kind: String?
        let comparisonId: String?
    }
    let chat: PeerIndex.Chat?
    let session: PeerIndex.Session?
    let sessions: [PeerIndex.Session]?
    let entries: [Entry]?
    let runs: [Run]?
    let queuedRuns: [Run]?
    let requests: [Request]?
    let comparisons: [ComparisonRecord]?
    let delegations: ChatDelegationsSpec?
    let hasMore: Bool?
    let nextBefore: Int64?
    let cursor: Int64?
    let syncCursor: SyncCursor?
    let windowRunIds: [String]?
    let windowMinSequence: Int64?
    var records: [ArchiveRecord] {
        let turns = (runs ?? []).map(\.record)
        let prompts = (requests ?? []).map(\.record)
        let singleSession = [session?.record].compactMap { $0 }
        return [chat?.record].compactMap { $0 } + singleSession + (sessions ?? []).map(\.record) + turns + prompts
    }
    var queuedRecords: [ArchiveRecord] {
        (queuedRuns ?? []).map(\.record)
    }
}

/// Paginated cross-chat Topic stream returned by `GET /peer/v1/agents/{id}/topics`.
struct PeerAgentTopicsPage: Decodable {
    struct Entry: Decodable {
        let sessionId: String?
        let runId: String?
        let kind: String?
        let sequence: Int64?
        let replyCount: Int?
    }
    let agentId: String
    let chats: [PeerIndex.Chat]?
    let sessions: [PeerIndex.Session]?
    let entries: [Entry]?
    let runs: [PeerHistory.Run]?
    let topicPreviews: [String: [PeerHistory.Run]]?
    let requests: [PeerHistory.Request]?
    let delegations: ChatDelegationsSpec?
    let cursor: Int64?
    let syncCursor: SyncCursor?
    let hasMore: Bool?
    let nextAfter: Int64?
}

struct RemoteDelegationRunsResponse: Decodable {
    let runs: [PeerHistory.Run]
    let requests: [PeerHistory.Request]?
}

struct PeerComparisonResponse: Decodable {
    struct Item: Decodable {
        let session: PeerIndex.Session
        let run: PeerHistory.Run
        let workingCopyState: String?
        let workingCopyError: String?
    }
    let results: [Item]
    let requests: [PeerHistory.Request]?
}

struct SyncCursor: Codable, Sendable, Equatable {
    let epoch: String
    let sequence: Int64
}

struct PeerNotificationAction: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let label: String
    let reply: String?
    let style: String?
}

struct PeerNotificationPayload: Codable, Sendable, Equatable {
    let label: String?
    let text: String
    let editable: Bool?

    var isEditable: Bool { editable != false }
}

struct PeerNotificationActionReceipt: Codable, Sendable, Equatable {
    let actionId: String
    let label: String
    let editedText: String?
    let note: String?
    let runId: String
    let commandId: String?
    let actedAt: String
    let muted: Bool?
}

struct PeerScriptNotification: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let title: String
    let body: String?
    let severity: String?
    let createdAt: String?
    var inline: Bool? = nil
    var badge: String? = nil
    var meta: [String]? = nil
    var payload: PeerNotificationPayload? = nil
    var actions: [PeerNotificationAction]? = nil
    var acted: PeerNotificationActionReceipt? = nil

    var inlineReportText: String? {
        guard inline == true else { return nil }
        let context = ([badge ?? ""] + (meta ?? [])).filter { !$0.isEmpty }.joined(separator: " · ")
        let submitted = acted?.editedText?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        let draft = submitted.isEmpty ? payload?.text : submitted
        return [context, title, body, payload?.label, draft, acted?.label]
            .compactMap { $0 }.filter { !$0.isEmpty }.joined(separator: "\n\n")
    }
}

struct NotificationActItemBody: Encodable, Sendable {
    let noticeId: String
    let actionId: String?
    let editedText: String?
    let note: String?
}

struct NotificationActBody: Encodable, Sendable {
    let commandId: String
    let items: [NotificationActItemBody]
    let note: String?
}

struct NotificationActResponse: Decodable {
    let run: PeerHistory.Run
    let sourceRun: PeerHistory.Run
    let dismissed: Bool?
}

struct PeerSignalConversation: Decodable, Sendable {
    let id: String
    let chatId: String?
    let agentId: String?
    let kind: String?
    let title: String?
}

struct PeerSignalEvent: Decodable, Sendable {
    let type: String?
    let epoch: String?
    let nodeId: String?
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let requestId: String?
    let taskNoteId: String?
    let taskNoteVersion: String?
    let readSequence: Int64?
    let readAt: Int64?
    let manualUnreadSequence: Int64?
    let readAheadChanged: Bool?
    let clearedSequence: Int64?
    let sequence: Int64?
    let runStatus: String?
    let runWaiting: Bool?
    let runModelQueuePosition: Int?
    let runCanPause: Bool?
    let conversation: PeerSignalConversation?
    let scriptNotification: PeerScriptNotification?
}

struct PeerTextProgress: Decodable, Sendable {
    let id: String
    let kind: String
    let rev: Int64?
    let text: String?
    let offset: Int?
    let delta: String?
    let base: String?
    let append: String?
}

struct PeerLiveProgressEvent: Decodable, Sendable {
    let type: String?
    let epoch: String?
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let progress: PeerTextProgress?
}

struct PeerLiveProgressEnvelope: Decodable, Sendable {
    let nodeId: String
    let chatId: String
    let event: PeerLiveProgressEvent
}

struct PeerChatStreamEvent: Decodable, @unchecked Sendable {
    let type: String?
    let epoch: String?
    let chatId: String?
    let sessionId: String?
    let runId: String?
    let requestId: String?
    let readSequence: Int64?
    let readAt: Int64?
    let manualUnreadSequence: Int64?
    let readAheadChanged: Bool?
    let clearedSequence: Int64?
    let sequence: Int64?
    let run: PeerHistory.Run?
    let request: PeerHistory.Request?
    let conversation: PeerIndex.Session?
    let scriptNotification: PeerScriptNotification?
}

struct PeerChatStreamEnvelope: Decodable, @unchecked Sendable {
    let nodeId: String
    let chatId: String
    let event: PeerChatStreamEvent
}

struct PeerCommandBody: Encodable {
    var intent: CommandIntent
    enum Keys: String, CodingKey {
        case commandId, action, steerRunId, allow, permission
        case agentId, workingCopyId, chatId, sessionId, operation, delivery
        case afterRunIds, editRunId, replaceRunId, handoffFromSessionId, referenceSource, text, selection, attachmentIds, references, quote
    }
    func encode(to encoder: Encoder) throws {
        switch intent.kind {
        case "send":
            var c = encoder.container(keyedBy: Keys.self)
            try c.encodeIfPresent(intent.agentId, forKey: .agentId)
            try c.encodeIfPresent(intent.workingCopyId, forKey: .workingCopyId)
            try c.encodeIfPresent(intent.chatId, forKey: .chatId)
            try c.encodeIfPresent(intent.sessionId, forKey: .sessionId)
            try c.encodeIfPresent(intent.operation, forKey: .operation)
            try c.encodeIfPresent(intent.delivery, forKey: .delivery)
            try c.encodeIfPresent(intent.steerRunId, forKey: .steerRunId)
            try c.encodeIfPresent(intent.afterRunIds, forKey: .afterRunIds)
            try c.encodeIfPresent(intent.editRunId, forKey: .editRunId)
            try c.encodeIfPresent(intent.replaceRunId, forKey: .replaceRunId)
            try c.encodeIfPresent(intent.handoffFromSessionId, forKey: .handoffFromSessionId)
            try c.encodeIfPresent(intent.referenceSource, forKey: .referenceSource)
            try c.encodeIfPresent(intent.text, forKey: .text)
            try c.encodeIfPresent(intent.selection, forKey: .selection)
            try c.encodeIfPresent(intent.attachmentIds, forKey: .attachmentIds)
            try c.encodeIfPresent(intent.references, forKey: .references)
            try c.encodeIfPresent(intent.quote, forKey: .quote)
        case "answer":
            try intent.answer?.encode(to: encoder)
        case "queue_action":
            var c = encoder.container(keyedBy: Keys.self)
            try c.encodeIfPresent(intent.operation, forKey: .action)
            try c.encodeIfPresent(intent.steerRunId, forKey: .steerRunId)
        case "allow_run":
            var c = encoder.container(keyedBy: Keys.self)
            try c.encodeIfPresent(intent.allowApprovals, forKey: .allow)
        case "set_permission":
            var c = encoder.container(keyedBy: Keys.self)
            try c.encodeIfPresent(intent.permission, forKey: .permission)
        default:
            break
        }
        var container = encoder.container(keyedBy: Keys.self)
        try container.encode(intent.id, forKey: .commandId)
    }
}

// MARK: - Device Subscription Limits & Quick Usage Overview

struct UsageWindow: Codable, Sendable, Equatable, Identifiable {
    let id: String
    let group: String?
    let minutes: Int?
    let usedPercent: Double
    let resetsAt: String?

    var resetDate: Date? {
        guard let resetsAt, !resetsAt.isEmpty else { return nil }
        return UsageDateParser.parse(resetsAt)
    }

    func isLive(at now: Date = Date()) -> Bool {
        guard let reset = resetDate else { return true }
        return reset > now
    }
}

struct PeerProviderUsage: Codable, Sendable, Equatable, Identifiable {
    let providerId: String
    let providerIds: [String]?
    let name: String
    let type: String
    let pluginId: String?
    let accountKey: String?
    let accountLabel: String?
    let plan: String?
    let windows: [UsageWindow]
    let sampledAt: String?
    let stale: Bool?
    let notice: String? // "last_reading" | "read_failed"

    init(
        providerId: String,
        providerIds: [String]? = nil,
        name: String,
        type: String,
        pluginId: String? = nil,
        accountKey: String? = nil,
        accountLabel: String? = nil,
        plan: String? = nil,
        windows: [UsageWindow],
        sampledAt: String? = nil,
        stale: Bool? = nil,
        notice: String? = nil
    ) {
        self.providerId = providerId
        self.providerIds = providerIds
        self.name = name
        self.type = type
        self.pluginId = pluginId
        self.accountKey = accountKey
        self.accountLabel = accountLabel
        self.plan = plan
        self.windows = windows
        self.sampledAt = sampledAt
        self.stale = stale
        self.notice = notice
    }

    var id: String { providerId }

    var sampledDate: Date? {
        guard let sampledAt, !sampledAt.isEmpty else { return nil }
        return UsageDateParser.parse(sampledAt)
    }

    func matches(providerId targetId: String, providerType targetType: String? = nil) -> Bool {
        if providerId == targetId { return true }
        if let ids = providerIds, ids.contains(targetId) { return true }
        if let targetType, !targetType.isEmpty, type.lowercased() == targetType.lowercased() {
            return true
        }
        return false
    }

    func liveWindows(at now: Date = Date()) -> [UsageWindow] {
        windows.filter { $0.isLive(at: now) }
    }
}

struct LocalUsageQuickPeriod: Codable, Sendable, Equatable {
    let tokens: Int64
    let costUsd: Double
    let cacheHitRate: Double
    let sessions: Int
    let runs: Int
}

struct LocalUsageQuickSummary: Codable, Sendable, Equatable {
    let today: LocalUsageQuickPeriod
    let last7d: LocalUsageQuickPeriod
    let readAt: String?
}

struct DeviceUsageOverview: Codable, Sendable, Equatable {
    let subscriptions: [PeerProviderUsage]
    let local: LocalUsageQuickSummary?
    let fetchedAt: String?

    var fetchedDate: Date? {
        guard let fetchedAt, !fetchedAt.isEmpty else { return nil }
        return UsageDateParser.parse(fetchedAt)
    }
}

enum UsageDateParser {
    private static let lock = NSLock()
    private static let cache: NSCache<NSString, NSNumber> = {
        let c = NSCache<NSString, NSNumber>()
        c.countLimit = 1024
        return c
    }()
    private static let fractionalFormatter: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return f
    }()
    private static let basicFormatter: ISO8601DateFormatter = {
        let f = ISO8601DateFormatter()
        f.formatOptions = [.withInternetDateTime]
        return f
    }()

    static func parse(_ raw: String) -> Date? {
        let trimmed = raw.trimmedFast
        guard !trimmed.isEmpty else { return nil }
        let key = trimmed as NSString
        if let hit = cache.object(forKey: key) {
            let val = hit.doubleValue
            return val.isNaN ? nil : Date(timeIntervalSince1970: val)
        }
        lock.lock()
        let parsed = fractionalFormatter.date(from: trimmed) ?? basicFormatter.date(from: trimmed)
        lock.unlock()
        cache.setObject(NSNumber(value: parsed?.timeIntervalSince1970 ?? Double.nan), forKey: key)
        return parsed
    }
}
