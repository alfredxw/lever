import AVFoundation
import ImageIO
import Nuke
import NukeUI
import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

// MARK: - Composer Draft Attachment Model

struct DraftAttachmentItem: Identifiable, Equatable {
    let id: UUID
    var fileName: String
    let isImage: Bool
    var thumbnail: UIImage?
    var uploaded: AttachmentRef?
    var isUploading: Bool
    var error: String?
    var isVideo: Bool = false
    var progress: Double? = nil
    var pendingUploadId: String? = nil
    var retryFileURL: URL? = nil
    var localPreviewData: Data? = nil
    var localPreviewURL: URL? = nil
    var fileSize: Int64? = nil

    var persisted: PersistedDraftAttachment? {
        guard let uploaded else { return nil }
        return PersistedDraftAttachment(id: id, fileName: fileName, isImage: isImage, uploaded: uploaded)
    }

    var canRetry: Bool {
        retryFileURL != nil || (isImage && !(localPreviewData?.isEmpty ?? true))
    }

    static func fromPersisted(_ item: PersistedDraftAttachment) -> DraftAttachmentItem {
        DraftAttachmentItem(
            id: item.id,
            fileName: item.fileName,
            isImage: item.isImage,
            thumbnail: nil,
            uploaded: item.uploaded,
            isUploading: false,
            error: nil,
            isVideo: item.uploaded.isVideo,
            fileSize: item.uploaded.size
        )
    }

    static func == (lhs: DraftAttachmentItem, rhs: DraftAttachmentItem) -> Bool {
        lhs.id == rhs.id
            && lhs.fileName == rhs.fileName
            && lhs.isImage == rhs.isImage
            && lhs.isVideo == rhs.isVideo
            && lhs.thumbnail === rhs.thumbnail
            && lhs.uploaded == rhs.uploaded
            && lhs.isUploading == rhs.isUploading
            && lhs.error == rhs.error
            && lhs.progress == rhs.progress
            && lhs.retryFileURL == rhs.retryFileURL
            && lhs.localPreviewURL == rhs.localPreviewURL
            && (lhs.localPreviewData?.count ?? -1) == (rhs.localPreviewData?.count ?? -1)
            && lhs.fileSize == rhs.fileSize
    }
}

// MARK: - Live `/` & `@` Input Trigger Detector

enum ComposerTrigger: Equatable {
    case slash(range: Range<String.Index>, query: String)
    case mention(range: Range<String.Index>, query: String)

    static func detect(in text: String) -> ComposerTrigger? {
        // Avoid a backwards grapheme scan of a long, unbroken CJK paragraph
        // when it cannot contain either trigger.
        guard text.utf8.contains(0x2F) || text.utf8.contains(0x40) else { return nil }
        let lastSep = text.lastIndex(where: { $0.isWhitespace || $0.isNewline })
        let tokenStart = lastSep.map { text.index(after: $0) } ?? text.startIndex
        let range = tokenStart..<text.endIndex
        let token = text[range]
        switch token.first {
        case "/": return .slash(range: range, query: String(token.dropFirst()))
        case "@": return .mention(range: range, query: String(token.dropFirst()))
        default: return nil
        }
    }
}

// MARK: - Effort Harmonization (Aligned with Desktop effortMapping.ts)

enum EffortMapper {
    private static let offKeys: Set<String> = ["off", "none"]
    private static let specialKeys: Set<String> = ["ultra", "persistent"]
    private static let defaultKeys: Set<String> = ["default"]
    private static let standardRank = ["minimal", "low", "medium", "high", "xhigh", "max"]

    static func normalizeKey(_ raw: String) -> String {
        let key = raw
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
            .replacingOccurrences(of: " ", with: "")
            .replacingOccurrences(of: "_", with: "")
            .replacingOccurrences(of: "-", with: "")
        if key == "extrahigh" { return "xhigh" }
        if key == "med" { return "medium" }
        return key
    }

    static func fallback(_ efforts: [String]) -> String? {
        standardScale(efforts).last ?? efforts.last
    }

    static func harmonize(
        previousEffort: String?,
        previousEfforts: [String]? = nil,
        targetEfforts: [String],
        targetDefault: String?
    ) -> String? {
        guard !targetEfforts.isEmpty else { return nil }
        guard let prev = previousEffort?.trimmingCharacters(in: .whitespacesAndNewlines), !prev.isEmpty else {
            if let def = targetDefault, !def.isEmpty { return def }
            return fallback(targetEfforts)
        }

        let prevKey = normalizeKey(prev)
        let targetStandard = standardScale(targetEfforts)
        let targetCeiling = targetStandard.last ?? targetEfforts.last

        if defaultKeys.contains(prevKey) {
            return targetEfforts.first(where: { defaultKeys.contains(normalizeKey($0)) })
                ?? ((targetDefault?.isEmpty == false) ? targetDefault : targetCeiling)
        }

        if offKeys.contains(prevKey) {
            return targetEfforts.first(where: { normalizeKey($0) == prevKey })
                ?? targetEfforts.first(where: { offKeys.contains(normalizeKey($0)) })
                ?? targetStandard.first
                ?? targetEfforts.first
        }

        if specialKeys.contains(prevKey) {
            return targetEfforts.first(where: { normalizeKey($0) == prevKey })
                ?? targetCeiling
        }

        if targetEfforts.count == 1 { return targetEfforts[0] }

        if let prevList = previousEfforts, !prevList.isEmpty {
            let prevStandard = standardScale(prevList)
            if let prevIdx = prevStandard.firstIndex(where: { normalizeKey($0) == prevKey }),
               prevStandard.count >= 2,
               prevIdx == prevStandard.count - 1 {
                return targetCeiling
            }
        }

        if let exact = targetEfforts.first(where: { normalizeKey($0) == prevKey }) {
            return exact
        }

        if let srcRank = standardRank.firstIndex(of: prevKey), !targetStandard.isEmpty {
            var best: String?
            var bestDistance = Int.max
            var bestRank = Int.max
            for candidate in targetStandard {
                guard let rank = standardRank.firstIndex(of: normalizeKey(candidate)) else { continue }
                let dist = abs(rank - srcRank)
                if dist < bestDistance || (dist == bestDistance && rank < bestRank) {
                    best = candidate
                    bestDistance = dist
                    bestRank = rank
                }
            }
            if let best { return best }
        }

        if let def = targetDefault, !def.isEmpty { return def }
        return targetCeiling
    }

    private static func standardScale(_ efforts: [String]) -> [String] {
        let items = efforts.filter { effort in
            let k = normalizeKey(effort)
            return !offKeys.contains(k) && !specialKeys.contains(k) && !defaultKeys.contains(k)
        }
        if items.count > 1 && items.allSatisfy({ standardRank.contains(normalizeKey($0)) }) {
            return items.sorted {
                (standardRank.firstIndex(of: normalizeKey($0)) ?? 0) < (standardRank.firstIndex(of: normalizeKey($1)) ?? 0)
            }
        }
        return items
    }
}

// MARK: - Cross-Provider Permission Policy & Localization (Desktop Permissions.tsx Parity)

enum PermissionHelper {
    struct EffectiveCatalog: Equatable {
        let providerType: String
        let permissions: [PermissionOption]
        let legacyPermissions: [PermissionOption]
        let defaultPermission: String
        let policyPermissions: [String: String]
        let policyResolutions: [String: PermissionResolution]

        init(
            providerType: String,
            permissions: [PermissionOption],
            legacyPermissions: [PermissionOption],
            defaultPermission: String,
            policyPermissions: [String: String],
            policyResolutions: [String: PermissionResolution] = [:]
        ) {
            self.providerType = providerType
            self.permissions = permissions
            self.legacyPermissions = legacyPermissions
            self.defaultPermission = defaultPermission
            self.policyPermissions = policyPermissions
            self.policyResolutions = policyResolutions
        }

        func find(_ id: String?) -> PermissionOption? {
            guard let id, !id.isEmpty else { return nil }
            return permissions.first(where: { $0.id == id })
                ?? legacyPermissions.first(where: { $0.id == id })
        }

        func resolveAgentPolicy(_ policy: String?) -> String {
            let trimmed = (policy ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            if let resolution = policyResolutions[trimmed] {
                if resolution.status != "unsupported" {
                    return resolution.permission ?? ""
                }
                return ""
            }
            if trimmed.isEmpty {
                return defaultPermission
            }
            if let mapped = policyPermissions[trimmed] {
                return mapped
            }
            // Support older records that already stored a native permission ID directly
            if let direct = find(trimmed) {
                return direct.id
            }
            return defaultPermission
        }
    }

    static func normalizeKey(_ text: String) -> String {
        let scalars = Array(text.trimmingCharacters(in: .whitespacesAndNewlines).unicodeScalars)
        guard !scalars.isEmpty else { return "" }
        var out = ""
        out.reserveCapacity(scalars.count + 4)
        var sep = false
        for i in scalars.indices {
            let s = scalars[i]
            if s == " " || s == "\t" || s == "\n" || s == "\r" || s == "-" || s == "_" {
                if !sep && !out.isEmpty {
                    out.append("_")
                    sep = true
                }
                continue
            }
            if CharacterSet.uppercaseLetters.contains(s) && !sep && !out.isEmpty {
                let prev = scalars[i - 1]
                let nextLower = (i + 1 < scalars.count) && CharacterSet.lowercaseLetters.contains(scalars[i + 1])
                if CharacterSet.lowercaseLetters.contains(prev)
                    || CharacterSet.decimalDigits.contains(prev)
                    || (CharacterSet.uppercaseLetters.contains(prev) && nextLower) {
                    out.append("_")
                }
            }
            out.append(String(s).lowercased())
            sep = false
        }
        return out.hasSuffix("_") ? String(out.dropLast()) : out
    }

    static func inferredProviderType(catalog: ProviderCatalog?, fallbackProviderType: String?) -> String {
        let candidates = [catalog?.type, fallbackProviderType, catalog?.id]
            .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
            .filter { !$0.isEmpty }
        for raw in candidates {
            if raw == "codex" || raw.hasPrefix("codex") { return "codex" }
            if raw == "claude" || raw.hasPrefix("claude") { return "claude" }
            if raw == "pi" || raw.hasPrefix("pi-") || raw.hasPrefix("pi_") { return "pi" }
            if raw == "antigravity" || raw.hasPrefix("antigravity") || raw == "agy" { return "antigravity" }
        }
        return candidates.first ?? ""
    }

    static func effectiveCatalog(
        for catalog: ProviderCatalog?,
        fallbackProviderType: String? = nil,
        globalMode: String = "auto"
    ) -> EffectiveCatalog {
        let pType = inferredProviderType(catalog: catalog, fallbackProviderType: fallbackProviderType)
        let isYOLO = globalMode == "yolo"

        if let perms = catalog?.permissions, !perms.isEmpty {
            let legacy = catalog?.legacyPermissions ?? []
            var policyMap = catalog?.policyPermissions ?? [:]
            if policyMap.isEmpty {
                let all = perms + legacy
                if let m = matchOption(all, prefs: ["ask", "request_review", "default"]) { policyMap["ask"] = m.id }
                if let m = matchOption(all, prefs: ["auto", "auto_review", "accept_edits", "auto_edit", "workspace_edit"]) { policyMap["auto"] = m.id }
                if let m = matchOption(all, prefs: ["full_access", "bypass_permissions", "danger_full_access", "yolo", "turbo", "unrestricted", "allow_all"]) { policyMap["full_access"] = m.id }
                if let m = matchOption(all, prefs: ["read_only", "plan", "request_review", "ask"]) { policyMap["read_only"] = m.id }
            }
            var defPerm = catalog?.defaultPermission ?? ""
            if defPerm.isEmpty {
                let prefs = isYOLO
                    ? ["full_access", "bypass_permissions", "danger_full_access", "yolo", "turbo", "unrestricted", "allow_all", "auto", "auto_review", "accept_edits"]
                    : ["auto", "auto_review", "accept_edits", "auto_edit", "workspace_edit"]
                defPerm = matchOption(perms, prefs: prefs)?.id ?? perms.first?.id ?? ""
            }
            return EffectiveCatalog(
                providerType: pType,
                permissions: perms,
                legacyPermissions: legacy,
                defaultPermission: defPerm,
                policyPermissions: policyMap,
                policyResolutions: catalog?.policyResolutions ?? [:]
            )
        }

        // Built-in fallback matching internal/provider/registry.go & antigravity_permissions.go
        // for older desktops or before composerMeta finishes loading.
        switch pType {
        case "codex":
            return EffectiveCatalog(
                providerType: "codex",
                permissions: [
                    PermissionOption(id: "ask", mode: "ask"),
                    PermissionOption(id: "auto_review", mode: "auto"),
                    PermissionOption(id: "full_access", mode: "full_access"),
                ],
                legacyPermissions: [
                    PermissionOption(id: "read_only", mode: "read_only"),
                ],
                defaultPermission: isYOLO ? "full_access" : "auto_review",
                policyPermissions: [
                    "ask": "ask",
                    "auto": "auto_review",
                    "full_access": "full_access",
                    "read_only": "read_only",
                ]
            )
        case "claude":
            return EffectiveCatalog(
                providerType: "claude",
                permissions: [
                    PermissionOption(id: "ask", mode: "ask"),
                    PermissionOption(id: "accept_edits", mode: "accept_edits"),
                    PermissionOption(id: "auto", mode: "auto"),
                    PermissionOption(id: "plan", mode: "plan"),
                    PermissionOption(id: "full_access", mode: "full_access"),
                ],
                legacyPermissions: [
                    PermissionOption(id: "dont_ask", mode: "dont_ask"),
                ],
                defaultPermission: isYOLO ? "full_access" : "auto",
                policyPermissions: [
                    "ask": "ask",
                    "auto": "auto",
                    "full_access": "full_access",
                    "read_only": "plan",
                ]
            )
        case "pi":
            return EffectiveCatalog(
                providerType: "pi",
                permissions: [
                    PermissionOption(id: "ask", mode: "ask", nextTurnOnly: true),
                    PermissionOption(id: "accept_edits", mode: "accept_edits", nextTurnOnly: true),
                    PermissionOption(id: "full_access", mode: "full_access", nextTurnOnly: true),
                ],
                legacyPermissions: [],
                defaultPermission: isYOLO ? "full_access" : "accept_edits",
                policyPermissions: [
                    "ask": "ask",
                    "auto": "accept_edits",
                    "full_access": "full_access",
                    "read_only": "ask",
                ]
            )
        case "antigravity":
            return EffectiveCatalog(
                providerType: "antigravity",
                permissions: [
                    PermissionOption(id: "request-review", mode: "request_review", nextTurnOnly: true),
                    PermissionOption(id: "default", mode: "ask", nextTurnOnly: true),
                    PermissionOption(id: "auto", mode: "auto", nextTurnOnly: true),
                    PermissionOption(id: "turbo", mode: "full_access", nextTurnOnly: true),
                ],
                legacyPermissions: [
                    PermissionOption(id: "accept-edits", mode: "accept_edits"),
                    PermissionOption(id: "auto_edit", mode: "accept_edits"),
                    PermissionOption(id: "plan", mode: "plan"),
                    PermissionOption(id: "yolo", mode: "full_access"),
                ],
                defaultPermission: isYOLO ? "turbo" : "auto",
                policyPermissions: [
                    "ask": "default",
                    "auto": "auto",
                    "full_access": "turbo",
                    "read_only": "request-review",
                ]
            )
        default:
            return EffectiveCatalog(
                providerType: pType,
                permissions: [],
                legacyPermissions: [],
                defaultPermission: "",
                policyPermissions: catalog?.policyPermissions ?? [:],
                policyResolutions: catalog?.policyResolutions ?? [:]
            )
        }
    }

    private static func matchOption(_ options: [PermissionOption], prefs: [String]) -> PermissionOption? {
        for pref in prefs {
            if let match = options.first(where: { opt in
                if let m = opt.mode, !m.isEmpty { return m == pref }
                return normalizeKey(opt.id) == pref || normalizeKey(opt.name ?? "") == pref
            }) {
                return match
            }
        }
        return nil
    }

    static func label(providerType: String, optionId: String, fallbackName: String? = nil) -> String {
        guard !optionId.isEmpty else { return L("运行时默认", "Runtime default") }
        switch (providerType.lowercased(), optionId) {
        case ("codex", "ask"): return L("按需审批", "Ask for approval")
        case ("codex", "auto_review"): return L("代我审批", "Approve for me")
        case ("codex", "read_only"): return L("只读沙箱", "Read-only sandbox")
        case ("codex", "full_access"): return L("完全访问", "Full access")
        case ("claude", "ask"): return L("默认审批", "Default approval")
        case ("claude", "accept_edits"): return L("自动接受编辑", "Auto-accept edits")
        case ("claude", "auto"): return L("自动", "Auto")
        case ("claude", "plan"): return L("计划", "Plan")
        case ("claude", "dont_ask"): return L("不询问", "Don't ask")
        case ("claude", "full_access"): return L("完全访问", "Full access")
        case ("pi", "ask"): return L("更改前询问", "Ask before changes")
        case ("pi", "accept_edits"): return L("自动接受编辑", "Auto-accept edits")
        case ("pi", "full_access"): return L("完全访问", "Full access")
        case ("antigravity", "request-review"): return L("请求审查", "Request Review")
        case ("antigravity", "default"): return L("默认", "Default")
        case ("antigravity", "accept-edits"), ("antigravity", "auto_edit"): return L("接受编辑", "Accept edits")
        case ("antigravity", "auto"): return L("自动", "Auto")
        case ("antigravity", "plan"): return L("计划", "Plan")
        case ("antigravity", "turbo"), ("antigravity", "yolo"): return L("极速", "Turbo")
        case ("acp", "workspace-write"): return L("工作区写入", "Workspace write")
        case ("acp", "danger-full-access"): return L("完全访问", "Full access")
        case ("acp", "read-only"): return L("只读沙箱", "Read-only sandbox")
        default:
            if let fallbackName, !fallbackName.isEmpty { return fallbackName }
            switch normalizeKey(optionId) {
            case "ask": return L("按需审批", "Ask for approval")
            case "auto", "auto_review": return L("自动", "Auto")
            case "accept_edits", "auto_edit", "workspace_edit": return L("自动接受编辑", "Auto-accept edits")
            case "workspace_write": return L("工作区写入", "Workspace write")
            case "full_access", "bypass_permissions", "danger_full_access", "yolo", "turbo": return L("完全访问", "Full access")
            case "read_only": return L("只读", "Read-only")
            case "plan": return L("计划", "Plan")
            case "request_review": return L("请求审查", "Request Review")
            case "dont_ask": return L("不询问", "Don't ask")
            default: return optionId
            }
        }
    }

    static func detail(providerType: String, option: PermissionOption) -> String {
        switch (providerType.lowercased(), option.id) {
        case ("codex", "ask"): return L("可在工作区沙箱内写入，超出范围时由你审批。", "Writes within the workspace sandbox and asks you before using more access.")
        case ("codex", "auto_review"): return L("沙箱外操作先由 Codex 自动审查，有风险再由你审批。", "Keeps the workspace sandbox and sends approval requests to Codex for review.")
        case ("codex", "read_only"): return L("禁止编辑文件，不会请求提升权限。", "Blocks file edits and never requests elevated access.")
        case ("codex", "full_access"): return L("脱离沙箱运行，无需审批。", "Runs outside the sandbox without approval prompts.")
        case ("claude", "ask"): return L("按 Claude Code 的审批规则执行。", "Follows Claude Code's approval rules.")
        case ("claude", "accept_edits"): return L("自动批准当前工作区内的文件修改。", "Approves file edits automatically. Other tools follow the approval rules.")
        case ("claude", "auto"): return L("由 Claude Code 在执行前自动审查操作。", "Lets Claude Code review actions before running them.")
        case ("claude", "plan"): return L("先查看项目，再提交计划供你确认。", "Explores the project and prepares a plan for approval.")
        case ("claude", "dont_ask"): return L("直接拒绝需要审批的操作。", "Denies actions that would require approval.")
        case ("claude", "full_access"): return L("跳过 Claude Code 的工具审批。", "Skips Claude Code's tool approval prompts.")
        case ("pi", "ask"): return L("修改文件或运行命令前由你审批。", "Ask before edits, shell commands, and extension tools.")
        case ("pi", "accept_edits"): return L("工作区内文件编辑自动通过，执行命令前由你审批。", "Auto-approves workspace edits; still asks before running commands.")
        case ("pi", "full_access"): return L("所有工具无需审批直接执行。", "Runs all tools without Lever approval prompts.")
        case ("antigravity", "request-review"): return L("每条命令均需审批。", "Asks for approval before running commands.")
        case ("antigravity", "default"): return L("在沙箱内自动执行，超出范围时询问。", "Runs sandboxed commands and asks before sensitive operations.")
        case ("antigravity", "accept-edits"), ("antigravity", "auto_edit"): return L("自动批准工作区内的文件编辑。", "Approves file edits in the workspace.")
        case ("antigravity", "auto"): return L("由系统自动审查并执行。", "Approves edits and safe commands. Asks before irreversible actions.")
        case ("antigravity", "plan"): return L("先制定计划，再执行任务。", "Plans before executing the task.")
        case ("antigravity", "turbo"), ("antigravity", "yolo"): return L("免审批直接执行所有操作。", "Runs commands without the terminal sandbox or routine approval prompts.")
        case ("acp", "workspace-write"): return L("可在工作区沙箱内写入，超出范围时由你审批。", "Writes within the workspace sandbox and asks before expanding access.")
        case ("acp", "danger-full-access"): return L("脱离沙箱运行，无需审批。", "Runs outside the sandbox without approval prompts.")
        case ("acp", "read-only"): return L("禁止编辑文件，超出范围时由你审批。", "Blocks file edits and asks before expanding access.")
        default:
            return option.description ?? ""
        }
    }

    static func appearance(for option: PermissionOption?, autoApproving: Bool = false) -> (symbol: String, color: Color) {
        if autoApproving {
            return ("exclamationmark.shield.fill", LeverTheme.unreadRed)
        }
        guard let option else {
            return ("shield", LeverTheme.inkSecondary)
        }
        let key = (option.mode?.isEmpty == false) ? normalizeKey(option.mode!) : normalizeKey(option.id)
        switch key {
        case "ask", "supervised", "manual", "approval_required", "ask_for_approval", "confirm":
            return ("shield.lefthalf.filled", LeverTheme.approvalAmber)
        case "request_review":
            return ("eye", LeverTheme.approvalAmber)
        case "auto", "auto_review", "auto_approve":
            return ("checkmark.shield", LeverTheme.runningEmerald)
        case "accept_edits", "auto_edit", "auto_edits", "auto_accept_edits", "workspace_edit", "workspace_write":
            return ("pencil.line", LeverTheme.runningEmerald)
        case "full_access", "bypass_permissions", "danger_full_access", "turbo", "yolo", "unrestricted", "allow_all":
            return ("exclamationmark.shield", LeverTheme.unreadRed)
        case "read_only", "readonly":
            return ("lock.shield", LeverTheme.inkSecondary)
        case "plan", "plan_mode":
            return ("list.clipboard", LeverTheme.inkSecondary)
        default:
            return ("shield", LeverTheme.inkSecondary)
        }
    }

    static func mapPermission(
        _ currentId: String?,
        from fromCatalog: EffectiveCatalog,
        to toCatalog: EffectiveCatalog
    ) -> String? {
        guard let currentId, !currentId.isEmpty else { return nil }
        if fromCatalog.providerType == toCatalog.providerType, toCatalog.find(currentId) != nil {
            return currentId
        }
        let sourceOpt = fromCatalog.find(currentId)
        let mode = (sourceOpt?.mode?.isEmpty == false) ? normalizeKey(sourceOpt!.mode!) : normalizeKey(currentId)
        if let direct = toCatalog.permissions.first(where: { opt in
            guard let m = opt.mode, !m.isEmpty else { return false }
            return normalizeKey(m) == mode
        }) {
            return direct.id
        }
        let policyKey: String? = {
            switch mode {
            case "ask", "request_review", "default", "dont_ask", "supervised", "manual", "approval_required", "ask_for_approval", "confirm":
                return "ask"
            case "auto", "auto_review", "auto_approve", "accept_edits", "auto_edit", "auto_edits", "auto_accept_edits", "workspace_edit", "workspace_write":
                return "auto"
            case "full_access", "bypass_permissions", "danger_full_access", "turbo", "yolo", "unrestricted", "allow_all":
                return "full_access"
            case "read_only", "readonly", "plan", "plan_mode":
                return "read_only"
            default:
                return nil
            }
        }()
        if let policyKey {
            if let res = toCatalog.policyResolutions[policyKey],
               res.status != "unsupported",
               let mapped = res.permission,
               !mapped.isEmpty,
               toCatalog.permissions.contains(where: { $0.id == mapped }) {
                return mapped
            }
            if let mapped = toCatalog.policyPermissions[policyKey],
               !mapped.isEmpty,
               toCatalog.permissions.contains(where: { $0.id == mapped }) {
                return mapped
            }
        }
        return nil
    }

    static func isAskPermission(_ permissionId: String?, catalog: EffectiveCatalog) -> Bool {
        let id = (permissionId?.isEmpty == false) ? permissionId! : catalog.defaultPermission
        guard !id.isEmpty else { return false }
        if let opt = catalog.find(id) {
            if let mode = opt.mode, !mode.isEmpty {
                return mode == "ask" || mode == "request_review"
            }
            let keyId = normalizeKey(opt.id)
            let keyName = normalizeKey(opt.name ?? "")
            return keyId == "ask" || keyId == "request_review" || keyName == "ask" || keyName == "request_review"
        }
        let key = normalizeKey(id)
        return key == "ask" || key == "request_review"
    }

    static func recommendedUnattendedPermission(
        for catalog: EffectiveCatalog,
        globalMode: String = "auto"
    ) -> PermissionOption? {
        let prefs = globalMode == "yolo"
            ? ["full_access", "bypass_permissions", "auto", "accept_edits", "workspace_edit"]
            : ["auto", "accept_edits", "workspace_edit", "full_access", "bypass_permissions"]
        for mode in prefs {
            if let match = catalog.permissions.first(where: { $0.mode == mode }) {
                return match
            }
        }
        return catalog.permissions.first(where: { !isAskPermission($0.id, catalog: catalog) })
    }

    static func policyLabel(_ policy: String?, globalMode: String) -> String {
        switch policy ?? "" {
        case "auto": return L("自动", "Auto")
        case "ask": return L("询问", "Ask")
        case "full_access": return L("完全访问", "Full access")
        case "read_only": return L("只读", "Read-only")
        default:
            return globalMode == "yolo" ? L("跟随全局（YOLO）", "Follow global (YOLO)") : L("跟随全局（Auto）", "Follow global (Auto)")
        }
    }

    static func policyHint(_ policy: String?, globalMode: String) -> String {
        switch policy ?? "" {
        case "auto":
            return L("使用运行时的自动审批或自动编辑模式。", "Let the runtime handle routine approvals or edits automatically.")
        case "ask":
            return L("写入文件或执行命令前需要你确认。", "Uses the runtime's interactive approval mode and asks when authorization is required.")
        case "full_access":
            return L("使用运行时的完全访问模式，无需审批。", "Use the runtime's full access mode without approval prompts.")
        case "read_only":
            return L("已保留旧版只读策略，切换其他选项后生效。", "This Agent uses the legacy read-only policy. Selecting a new policy replaces it.")
        default:
            let modeDesc = globalMode == "yolo" ? L("完全访问 (YOLO)", "Full access (YOLO)") : L("智能自动 (Auto)", "Smart Auto (Auto)")
            return L("跟随全局默认权限模式（当前：\(modeDesc)）。", "Follows the global default permission mode (currently \(modeDesc)).")
        }
    }
}

// MARK: - Resolved Composer Model / Effort / Speed State

struct ResolvedComposerModel {
    let providerId: String?
    let providerCatalog: ProviderCatalog?
    let modelId: String?
    let modelOption: ModelOption?
    let modelName: String
    let availableEfforts: [String]
    let effort: String?
    let availableSpeeds: [String]
    let speed: String

    static func resolve(
        providers: [ProviderCatalog],
        fallbackAgent: ArchiveRecord?,
        selectedProviderId: String?,
        selectedModelId: String?,
        selectedEffort: String?,
        selectedSpeed: String?,
        defaultProviderId: String?,
        defaultModelId: String?,
        defaultEffort: String?,
        defaultSpeed: String
    ) -> ResolvedComposerModel {
        let usingFallbackAgent = selectedProviderId == nil && selectedModelId == nil && defaultProviderId == nil && defaultModelId == nil
        let effectiveDefaultEffort = defaultEffort ?? (usingFallbackAgent ? fallbackAgent?.effort : nil)
        let effectiveDefaultSpeed = !defaultSpeed.isEmpty ? defaultSpeed : (usingFallbackAgent ? (fallbackAgent?.resolvedSpeed ?? "") : "")

        let providerId = selectedProviderId ?? defaultProviderId ?? fallbackAgent?.provider
        let providerCatalog: ProviderCatalog? = {
            if let pid = providerId, !pid.isEmpty {
                return providers.first(where: { $0.id == pid })
            }
            return providers.first
        }()
        let modelId = selectedModelId ?? defaultModelId ?? fallbackAgent?.model
        let modelOption: ModelOption? = {
            guard let mid = modelId, !mid.isEmpty else { return nil }
            if let match = providerCatalog?.models?.first(where: { $0.id == mid }) {
                return match
            }
            if providerId == nil || providerId == fallbackAgent?.provider,
               let match = fallbackAgent?.models?.first(where: { $0.id == mid }) {
                return match
            }
            return nil
        }()
        let modelName = modelOption?.displayName ?? ((modelId?.isEmpty == false) ? modelId! : L("默认模型", "Default Model"))
        let availableEfforts = modelOption?.efforts ?? []
        let availableSpeeds = modelOption?.availableSpeeds ?? []

        let effort: String? = {
            if let e = selectedEffort, !e.isEmpty {
                if availableEfforts.isEmpty { return modelOption == nil ? e : nil }
                if let exact = availableEfforts.first(where: { EffortMapper.normalizeKey($0) == EffortMapper.normalizeKey(e) }) {
                    return exact
                }
                return e
            }
            if selectedModelId == nil && selectedProviderId == nil,
               let def = effectiveDefaultEffort, !def.isEmpty {
                if let modelOption, (modelOption.efforts ?? []).isEmpty {
                    return nil
                }
                if let exact = availableEfforts.first(where: { EffortMapper.normalizeKey($0) == EffortMapper.normalizeKey(def) }) {
                    return exact
                }
                return def
            }
            if !availableEfforts.isEmpty {
                if let def = modelOption?.defaultEffort, !def.isEmpty {
                    return def
                }
                return EffortMapper.fallback(availableEfforts)
            }
            return nil
        }()

        let candidateSpeed = selectedSpeed ?? (selectedModelId == nil && selectedProviderId == nil ? effectiveDefaultSpeed : "")
        let speed: String = {
            guard !candidateSpeed.isEmpty else { return "" }
            if availableSpeeds.isEmpty {
                return modelOption == nil ? candidateSpeed : ""
            }
            return availableSpeeds.contains(candidateSpeed) ? candidateSpeed : ""
        }()

        return ResolvedComposerModel(
            providerId: providerId,
            providerCatalog: providerCatalog,
            modelId: modelId,
            modelOption: modelOption,
            modelName: modelName,
            availableEfforts: availableEfforts,
            effort: effort,
            availableSpeeds: availableSpeeds,
            speed: speed
        )
    }
}

// MARK: - Floating Liquid Glass Navigation & Bottom Composer Helpers

extension View {
    /// Floats the top navigation bar over the scrolling conversation with native iOS 26 Liquid Glass
    /// edge feathering (`safeAreaBar` + `.soft` scroll edge effect) and graceful iOS 18–25 fallback.
    @ViewBuilder
    func floatingTopBar<Bar: View>(@ViewBuilder content: () -> Bar) -> some View {
        if #available(iOS 26.0, *) {
            self
                .scrollEdgeEffectStyle(.soft, for: .top)
                .safeAreaBar(edge: .top, spacing: 0) {
                    content()
                }
        } else {
            self
                .safeAreaInset(edge: .top, spacing: 0) {
                    content()
                        .background(LeverTheme.surface)
                        .overlay(alignment: .bottom) {
                            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                        }
                }
        }
    }

    /// Floats the composer bar over the scrolling conversation with native iOS 26 Liquid Glass
    /// edge feathering (`safeAreaBar` + `.soft` scroll edge effect) and graceful iOS 18–25 fallback.
    @ViewBuilder
    func floatingBottomBar<Bar: View>(@ViewBuilder content: () -> Bar) -> some View {
        if #available(iOS 26.0, *) {
            self
                .scrollEdgeEffectStyle(.soft, for: .bottom)
                .safeAreaBar(edge: .bottom, spacing: 0) {
                    content()
                }
        } else {
            self
                .safeAreaInset(edge: .bottom, spacing: 0) {
                    content()
                }
        }
    }

    /// Applies Apple's native Liquid Glass surface (`.regular`, automatically respecting system
    /// Clear/Tinted & Reduce Transparency settings) with an ultra-thin material fallback on iOS 18–25.
    @ViewBuilder
    func composerGlassSurface(cornerRadius: CGFloat = 22, tint: Color? = nil) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        if #available(iOS 26.0, *) {
            if let tint {
                self.glassEffect(.regular.tint(tint), in: shape)
            } else {
                self.glassEffect(.regular, in: shape)
            }
        } else {
            self
                .background {
                    shape
                        .fill(.ultraThinMaterial)
                        .shadow(color: Color.black.opacity(0.08), radius: 14, x: 0, y: 4)
                }
                .background(tint ?? .clear, in: shape)
                .overlay(
                    shape.strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                )
        }
    }
}

// MARK: - Unified Composer Model + Effort + Speed Trigger Pill (Opens ModelPickerSheetView)

struct ComposerModelTriggerPill: View {
    let provider: ProviderCatalog?
    let providerId: String?
    let modelName: String
    let effort: String?
    let speed: String
    let action: () -> Void

    private var compactName: String {
        compactModelDisplayName(modelName)
    }

    private var accessibilitySummary: String {
        var parts = [compactName]
        if let effort, !effort.isEmpty {
            parts.append(formatEffortLabel(effort))
        }
        if !speed.isEmpty {
            parts.append(speed == "ultrafast" ? L("极速", "Ultrafast") : L("快速", "Fast"))
        }
        return L("选择模型与推理强度，当前 \(parts.joined(separator: "，"))", "Choose model & effort, current: \(parts.joined(separator: ", "))")
    }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 5) {
                ProviderIconView(
                    providerId: provider?.id ?? providerId,
                    providerType: provider?.type,
                    pluginId: provider?.pluginId,
                    size: 13.5
                )
                .foregroundStyle(LeverTheme.inkSecondary)

                Text(compactName)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                    .truncationMode(.tail)

                if let effort, !effort.isEmpty {
                    Text("·")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                        .fixedSize()

                    Text(formatEffortLabel(effort))
                        .font(.system(size: 11.5, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                        .fixedSize()
                }

                if !speed.isEmpty {
                    SpeedIconView(speed: speed, size: 10)
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .fixedSize()
                }

                Image(systemName: "chevron.down")
                    .font(.system(size: 8.5, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkTertiary)
                    .fixedSize()
            }
            .padding(.horizontal, 10)
            .frame(height: 30)
            .background(LeverTheme.glassControlFill, in: Capsule())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(accessibilitySummary)
    }
}

// MARK: - Neutral Topic / Chat Mode Switcher (Identical visual weight in both modes)

struct ComposerModeToggleButton: View {
    @Binding var composeNewTopic: Bool

    var body: some View {
        Button {
            Haptics.light()
            withAnimation(.easeInOut(duration: 0.16)) {
                composeNewTopic.toggle()
            }
        } label: {
            HStack(spacing: 4) {
                ConversationIconView(kind: composeNewTopic ? .topic : .chat, size: 13.5)
                    .foregroundStyle(LeverTheme.inkSecondary)
                Text(composeNewTopic ? L("话题", "Topic") : L("对话", "Chat"))
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
            }
            .padding(.horizontal, 10)
            .frame(height: 30)
            .background(LeverTheme.glassControlFill, in: Capsule())
            .fixedSize(horizontal: true, vertical: false)
        }
        .buttonStyle(.plain)
        .accessibilityLabel(composeNewTopic ? L("话题模式，点击切换为对话模式", "Topic mode, tap to switch to Chat mode") : L("对话模式，点击切换为话题模式", "Chat mode, tap to switch to Topic mode"))
    }
}

// MARK: - Desktop-Aligned `+` Menu (Photos, Files, @ Mentions, / Skills, New Topic, Modes — NO canned prompts)

struct ComposerPlusMenu: View {
    let workingCopies: [DirectoryGroup]
    @Binding var selectedWorkingCopyId: String?
    let onPickPhotos: () -> Void
    let onPickFiles: () -> Void
    var onAddSecret: (() -> Void)? = nil
    let onInsertMention: () -> Void
    let onInsertSlash: () -> Void
    var isLaunchingNewTopic: Bool = false
    var hasOtherNewTopicDraft: Bool = false
    var isNewTopicToggleDisabled: Bool = false
    var onToggleNewTopic: (() -> Void)? = nil
    var isSideMode: Bool = false
    var onToggleSide: (() -> Void)? = nil
    var onResetContext: (() -> Void)? = nil
    var onStartAfter: (() -> Void)? = nil
    var onStartCompare: (() -> Void)? = nil
    var canSaveDraft: Bool = false
    var draftCount: Int = 0
    var onSaveDraft: (() -> Void)? = nil
    var onOpenDrafts: (() -> Void)? = nil

    var body: some View {
        Menu {
            Button {
                Haptics.light()
                onPickPhotos()
            } label: {
                Label(L("添加图片", "Add Photos"), systemImage: "photo.on.rectangle.angled")
            }

            Button {
                Haptics.light()
                onPickFiles()
            } label: {
                Label(L("添加文件", "Add Files"), systemImage: "doc.badge.plus")
            }

            if let onAddSecret {
                Button {
                    Haptics.light()
                    onAddSecret()
                } label: {
                    Label(L("安全传入密钥（不存历史）", "Pass Secret Privately"), systemImage: "lock")
                }
            }

            if canSaveDraft, let onSaveDraft {
                Button {
                    Haptics.light()
                    onSaveDraft()
                } label: {
                    Label(L("存为草稿 (/draft)", "Save as Draft (/draft)"), systemImage: "note.text.badge.plus")
                }
            } else if draftCount > 0, let onOpenDrafts {
                Button {
                    Haptics.light()
                    onOpenDrafts()
                } label: {
                    Label(L("调出草稿 (\(draftCount))", "Recall Draft (\(draftCount))"), systemImage: "note.text")
                }
            }

            Divider()

            Button {
                Haptics.light()
                onInsertMention()
            } label: {
                Label(L("引用", "Reference"), systemImage: "at")
            }

            Button {
                Haptics.light()
                onInsertSlash()
            } label: {
                Label(L("命令/技能", "Commands & Skills"), systemImage: "sparkles")
            }

            if let onOpenDrafts, (canSaveDraft || draftCount == 0) {
                Button {
                    Haptics.light()
                    onOpenDrafts()
                } label: {
                    Label(
                        draftCount > 0 ? L("调出草稿 (\(draftCount))", "Recall Draft (\(draftCount))") : L("调出草稿", "Recall Draft"),
                        systemImage: "note.text"
                    )
                }
            }

            if onToggleNewTopic != nil || onToggleSide != nil || onResetContext != nil || onStartAfter != nil || onStartCompare != nil {
                Divider()
                if let onToggleNewTopic {
                    Button {
                        onToggleNewTopic()
                    } label: {
                        if isLaunchingNewTopic {
                            Label(
                                hasOtherNewTopicDraft
                                    ? L("切回回复话题（有草稿）", "Back to Reply (Draft)")
                                    : L("切回回复话题", "Back to Reply"),
                                systemImage: "arrow.uturn.backward"
                            )
                        } else {
                            Label(
                                hasOtherNewTopicDraft
                                    ? L("新建话题（有草稿）", "New Topic (Draft)")
                                    : L("新建话题", "New Topic"),
                                image: "IconTopic"
                            )
                        }
                    }
                    .disabled(isNewTopicToggleDisabled)
                }
                if let onToggleSide {
                    Button {
                        Haptics.light()
                        onToggleSide()
                    } label: {
                        Label(
                            isSideMode
                                ? L("取消分支话题 (/side)", "Cancel Side Topic (/side)")
                                : L("分支新话题 (/side)", "Branch Side Topic (/side)"),
                            systemImage: "arrow.triangle.branch"
                        )
                    }
                }
                if let onResetContext {
                    Button {
                        Haptics.light()
                        onResetContext()
                    } label: {
                        Label(L("整理并重置上下文 (/new)", "Reset Context (/new)"), systemImage: "arrow.triangle.2.circlepath")
                    }
                }
                if let onStartAfter {
                    Button {
                        Haptics.light()
                        onStartAfter()
                    } label: {
                        Label(L("等待前置任务 (/after)", "Wait for Runs (/after)"), systemImage: "clock.arrow.circlepath")
                    }
                }
                if let onStartCompare {
                    Button {
                        Haptics.light()
                        onStartCompare()
                    } label: {
                        Label(L("多 Agent 对比 (/compare)", "Compare Agents (/compare)"), systemImage: "square.split.2x1")
                    }
                }
            }

            if !workingCopies.isEmpty || selectedWorkingCopyId != nil {
                Divider()
                Menu {
                    Button {
                        selectedWorkingCopyId = nil
                    } label: {
                        if selectedWorkingCopyId == nil {
                            Label(L("默认工作副本", "Default Working Copy"), systemImage: "checkmark")
                        } else {
                            Text(L("默认工作副本", "Default Working Copy"))
                        }
                    }
                    ForEach(workingCopies) { g in
                        Button {
                            selectedWorkingCopyId = g.id
                        } label: {
                            if selectedWorkingCopyId == g.id {
                                Label(g.name, systemImage: "checkmark")
                            } else {
                                Text(g.name)
                            }
                        }
                    }
                } label: {
                    Label(L("工作副本", "Working Copy"), systemImage: "folder")
                }
            }
        } label: {
            Image(systemName: "plus")
                .font(.system(size: 15, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 30, height: 30)
                .background(LeverTheme.glassControlFill, in: Circle())
        }
    }
}

// MARK: - Editing Queued Message Header Banner

struct ComposerEditingQueuedBanner: View {
    let onCancel: () -> Void

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "pencil")
                .font(.system(size: 11, weight: .semibold))
                .foregroundStyle(LeverTheme.inkSecondary)
            Text(L("正在编辑排队消息", "Editing queued message"))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Spacer()
            Button(L("取消", "Cancel")) {
                Haptics.light()
                onCancel()
            }
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .buttonStyle(.plain)
        }
        .padding(.bottom, 2)
    }
}

// MARK: - In-Place New Topic Mode Header Banner

struct ComposerNewTopicModeBanner: View {
    let agentName: String
    let onCancel: () -> Void

    var body: some View {
        HStack(spacing: 6) {
            ConversationIconView(kind: .topic, size: 12)
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(L("新建话题", "New Topic"))
                .font(.system(size: 12, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
                .fixedSize()
            if !agentName.isEmpty {
                Text("· \(agentName)")
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            }
            Spacer(minLength: 8)
            Button(L("取消", "Cancel")) {
                onCancel()
            }
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .buttonStyle(.plain)
        }
        .padding(.bottom, 2)
    }
}

enum SideCommandParser {
    struct Match: Equatable {
        let matched: Bool
        let hasDelimiter: Bool
        let text: String
    }

    private static let nonSettledStatuses: Set<String> = [
        "queued",
        "steering",
        "steered",
        "cancelled",
        "starting",
        "running",
        "waiting_user",
        "cancelling",
    ]

    static func isSettledHistoryStatus(_ status: String?) -> Bool {
        guard let status = status?.trimmingCharacters(in: .whitespacesAndNewlines), !status.isEmpty else {
            return false
        }
        return !nonSettledStatuses.contains(status)
    }

    static func extract(from raw: String) -> Match {
        var idx = raw.startIndex
        while idx < raw.endIndex, raw[idx] == " " || raw[idx] == "\t" {
            idx = raw.index(after: idx)
        }
        let rest = raw[idx...]
        guard rest.first == "/", let afterCmd = rest.index(rest.startIndex, offsetBy: 5, limitedBy: rest.endIndex),
              rest[..<afterCmd].lowercased() == "/side" else {
            return Match(matched: false, hasDelimiter: false, text: raw)
        }
        if afterCmd == rest.endIndex {
            return Match(matched: true, hasDelimiter: false, text: "")
        }
        let firstAfter = rest[afterCmd]
        guard firstAfter == " " || firstAfter == "\t" || firstAfter == "\n" || firstAfter == "\r" else {
            return Match(matched: false, hasDelimiter: false, text: raw)
        }
        var bodyStart = afterCmd
        while bodyStart < rest.endIndex {
            let ch = rest[bodyStart]
            if ch == " " || ch == "\t" || ch == "\n" || ch == "\r" {
                bodyStart = rest.index(after: bodyStart)
            } else {
                break
            }
        }
        return Match(matched: true, hasDelimiter: true, text: String(rest[bodyStart...]))
    }
}

struct ComposerSideModeBanner: View {
    let isFromTopic: Bool
    let onCancel: () -> Void

    var body: some View {
        HStack(spacing: 6) {
            Image(systemName: "arrow.triangle.branch")
                .font(.system(size: 11.5, weight: .semibold))
                .foregroundStyle(LeverTheme.inkPrimary)
            Text(
                isFromTopic
                    ? L("基于当前话题分支新话题", "Branching a new Topic from this Topic")
                    : L("基于当前对话分支新话题", "Branching a new Topic from this Chat")
            )
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(LeverTheme.inkPrimary)
            .lineLimit(1)
            Spacer(minLength: 8)
            Button(L("取消", "Cancel")) {
                onCancel()
            }
            .font(.system(size: 12, weight: .medium))
            .foregroundStyle(LeverTheme.inkSecondary)
            .buttonStyle(.plain)
        }
        .padding(.bottom, 2)
    }
}

// MARK: - Shared Composer Trailing Action Controls (Stop/Pause, Continue/Retry, Steer/Queue, Send)

struct ComposerTrailingActionControls: View {
    let isSending: Bool
    let canSend: Bool
    let isEditingQueued: Bool
    let isWaitingAfter: Bool
    let isFollowUp: Bool
    let canSteer: Bool
    let activeRun: ArchiveRecord?
    let resumableRun: ArchiveRecord?
    let onSendDefault: () -> Void
    let onSendSteer: () -> Void
    let onSendQueue: () -> Void
    let onInterruptActive: (ArchiveRecord) -> Void
    let onRecoverResumable: (ArchiveRecord) -> Void
    var onSaveDraft: (() -> Void)? = nil

    var body: some View {
        HStack(spacing: 6) {
            if let active = activeRun,
               active.status != "cancelling",
               active.status != "unknown",
               !(active.isBackgroundWaiting && active.canFinishWaiting == true) {
                Button {
                    Haptics.medium()
                    onInterruptActive(active)
                } label: {
                    Group {
                        if active.pauseRequested == true {
                            ProgressView()
                                .scaleEffect(0.66)
                                .tint(LeverTheme.inkSecondary)
                        } else {
                            Image(systemName: active.canPause == true ? "pause.fill" : "stop.fill")
                                .font(.system(size: 11.5, weight: .bold))
                        }
                    }
                    .frame(width: 32, height: 32)
                    .background(LeverTheme.glassControlFill)
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .clipShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(isSending || active.pauseRequested == true)
                .accessibilityLabel(active.pauseRequested == true ? L("暂停中", "Pausing") : (active.canPause == true ? L("暂停当前回复", "Pause current reply") : L("停止当前回复", "Stop current reply")))
            } else if activeRun == nil, !canSend, !isEditingQueued, let resumable = resumableRun {
                let isPaused = resumable.status == "paused"
                let hasPartial = !(resumable.items ?? []).isEmpty || (resumable.stepCount ?? 0) > 0
                Button {
                    Haptics.medium()
                    onRecoverResumable(resumable)
                } label: {
                    HStack(spacing: 4) {
                        Image(systemName: (isPaused || hasPartial) ? "play.fill" : "arrow.clockwise")
                            .font(.system(size: 10.5, weight: .bold))
                        Text((isPaused || hasPartial) ? L("继续", "Resume") : L("重试", "Retry"))
                            .font(.system(size: 12, weight: .semibold))
                    }
                    .padding(.horizontal, 10)
                    .frame(height: 32)
                    .background(LeverTheme.inkPrimary)
                    .foregroundStyle(LeverTheme.surface)
                    .clipShape(Capsule())
                }
                .buttonStyle(.plain)
                .disabled(isSending)
            }

            if isEditingQueued {
                Button {
                    onSendDefault()
                } label: {
                    Group {
                        if isSending {
                            ProgressView()
                                .scaleEffect(0.72)
                                .tint(LeverTheme.inkSecondary)
                        } else {
                            Image(systemName: "checkmark")
                                .font(.system(size: 13.5, weight: .bold))
                        }
                    }
                    .frame(width: 32, height: 32)
                    .background(canSend ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                    .foregroundStyle(canSend ? LeverTheme.surface : LeverTheme.inkTertiary)
                    .clipShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(!canSend)
                .accessibilityLabel(L("保存修改", "Save changes"))
            } else if isFollowUp && canSend {
                if canSteer {
                    Button {
                        onSendQueue()
                    } label: {
                        Image(systemName: "text.badge.plus")
                            .font(.system(size: 13, weight: .semibold))
                            .frame(width: 32, height: 32)
                            .background(LeverTheme.glassControlFill)
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(isSending)
                    .accessibilityLabel(L("加入排队", "Queue message"))

                    Button {
                        onSendSteer()
                    } label: {
                        Group {
                            if isSending {
                                ProgressView()
                                    .scaleEffect(0.72)
                                    .tint(LeverTheme.inkSecondary)
                            } else {
                                Image(systemName: "arrow.turn.up.right")
                                    .font(.system(size: 13, weight: .bold))
                            }
                        }
                        .frame(width: 32, height: 32)
                        .background(LeverTheme.inkPrimary)
                        .foregroundStyle(LeverTheme.surface)
                        .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(isSending)
                    .accessibilityLabel(L("追加到当前轮次", "Steer into current turn"))
                } else {
                    Button {
                        onSendQueue()
                    } label: {
                        Group {
                            if isSending {
                                ProgressView()
                                    .scaleEffect(0.72)
                                    .tint(LeverTheme.inkSecondary)
                            } else {
                                Image(systemName: isWaitingAfter ? "clock" : "text.badge.plus")
                                    .font(.system(size: 13.5, weight: .semibold))
                            }
                        }
                        .frame(width: 32, height: 32)
                        .background(LeverTheme.inkPrimary)
                        .foregroundStyle(LeverTheme.surface)
                        .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(isSending)
                    .accessibilityLabel(isWaitingAfter ? L("加入等待队列", "Queue after upstream runs") : L("加入排队", "Queue message"))
                }
            } else {
                Button {
                    onSendDefault()
                } label: {
                    Group {
                        if isSending {
                            ProgressView()
                                .scaleEffect(0.72)
                                .tint(LeverTheme.inkSecondary)
                        } else {
                            Image(systemName: isWaitingAfter ? "clock" : "arrow.up")
                                .font(.system(size: 14, weight: .bold))
                        }
                    }
                    .frame(width: 32, height: 32)
                    .background(canSend ? LeverTheme.inkPrimary : LeverTheme.glassControlFill)
                    .foregroundStyle(canSend ? LeverTheme.surface : LeverTheme.inkTertiary)
                    .clipShape(Circle())
                    .animation(.easeInOut(duration: 0.16), value: canSend)
                }
                .buttonStyle(.plain)
                .disabled(!canSend)
                .accessibilityLabel(isWaitingAfter ? L("等待前置完成后发送", "Send after upstream runs") : L("发送消息", "Send message"))
                .contextMenu {
                    if canSend, let onSaveDraft {
                        Button {
                            Haptics.light()
                            onSaveDraft()
                        } label: {
                            Label(L("存为草稿到笔记", "Save Draft to Notes"), systemImage: "note.text.badge.plus")
                        }
                    }
                }
            }
        }
    }
}

// MARK: - Note-Backed Input Drafts Picker Sheet

struct ComposerDraftsSheet: View {
    @Bindable var works: WorksStore
    let deviceId: String
    let sessionId: String?
    let agentId: String
    let onRecall: (WorksStore.NoteInputDraftItem, String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var searchText = ""

    private var activeNoteId: String? {
        works.activeDraftNoteId(for: deviceId)
    }

    private var allItems: [WorksStore.NoteInputDraftItem] {
        works.parsedInputDrafts(for: deviceId, sessionId: sessionId, agentId: agentId)
    }

    private var filteredItems: [WorksStore.NoteInputDraftItem] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return allItems }
        let tokens = q.split(whereSeparator: \.isWhitespace).map(String.init)
        return allItems.filter { item in
            let hay = item.searchText.lowercased()
            return tokens.allSatisfy { hay.contains($0) }
        }
    }

    var body: some View {
        NavigationStack {
            Group {
                if filteredItems.isEmpty {
                    ContentUnavailableView {
                        Label(
                            searchText.isEmpty ? L("暂无已存草稿", "No Saved Drafts") : L("没有匹配的草稿", "No Matching Drafts"),
                            systemImage: "note.text"
                        )
                    } description: {
                        Text(
                            searchText.isEmpty
                                ? L("输入内容后，可通过左下角「+」、输入 /draft 或长按发送按钮将内容暂存到笔记。", "Type in the composer and use +, /draft, or long-press Send to park unfinished ideas in Notes.")
                                : L("换个关键词试试。", "Try a different keyword.")
                        )
                    }
                } else {
                    List {
                        ForEach(filteredItems) { item in
                            Button {
                                Haptics.light()
                                onRecall(item, activeNoteId ?? "")
                                dismiss()
                            } label: {
                                VStack(alignment: .leading, spacing: 4) {
                                    Text(item.preview)
                                        .font(.system(size: 14.5, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(2)

                                    HStack(spacing: 6) {
                                        if let sid = sessionId, !sid.isEmpty, item.sessionId == sid {
                                            Text(L("当前对话", "This Chat"))
                                                .font(.system(size: 11, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 1.5)
                                                .background(LeverTheme.surfaceInset, in: Capsule())
                                        } else if let label = item.sessionLabel ?? item.agentLabel, !label.isEmpty {
                                            Text(label)
                                                .lineLimit(1)
                                        }
                                        if let ts = item.timestampLabel, !ts.isEmpty {
                                            Text(ts)
                                                .monospacedDigit()
                                        }
                                    }
                                    .font(.system(size: 12))
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                }
                                .padding(.vertical, 2)
                            }
                            .swipeActions(edge: .trailing, allowsFullSwipe: true) {
                                if works.canEditNotes(deviceId), let noteId = activeNoteId {
                                    Button(role: .destructive) {
                                        Haptics.light()
                                        Task {
                                            _ = await works.removeInputDraft(deviceId, noteId: noteId, rawSection: item.rawSection)
                                        }
                                    } label: {
                                        Label(L("删除", "Delete"), systemImage: "trash")
                                    }
                                }
                            }
                        }
                    }
                    .listStyle(.insetGrouped)
                }
            }
            .navigationTitle(L("笔记草稿", "Note Drafts"))
            .navigationBarTitleDisplayMode(.inline)
            .searchable(text: $searchText, prompt: L("搜索已存草稿…", "Search saved drafts…"))
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) {
                        dismiss()
                    }
                }
            }
        }
        .task {
            await works.loadDraftNoteIfNeeded(deviceId)
        }
    }
}

// MARK: - Attached Photos, Files & @/$ Reference Chips Bar

struct ComposerAttachmentsAndRefsBar: View {
    private static let imageTileSize: CGFloat = 60
    private static let imageTileCornerRadius: CGFloat = 12

    let attachments: [DraftAttachmentItem]
    let references: [MessageReference]
    var deviceId: String? = nil
    var store: LeverStore? = nil
    var mcpSupported: Bool = true
    var onRetryAttachment: ((UUID) -> Void)? = nil
    var onWillPreviewAttachment: (() -> Void)? = nil
    let onRemoveAttachment: (UUID) -> Void
    let onRemoveReference: (String) -> Void

    @State private var previewAttachment: DraftAttachmentItem? = nil
    @State private var previewTerminalRef: MessageReference? = nil

    private var hasMCPRequiredRef: Bool {
        references.contains { $0.kind == "agent" || $0.kind == "topic" || $0.kind == "chat" }
    }

    var body: some View {
        if !attachments.isEmpty || !references.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(alignment: .center, spacing: 8) {
                        ForEach(attachments) { att in
                            if att.isImage && !att.isVideo && att.error == nil {
                                imageThumbnailTile(att)
                            } else {
                                attachmentChip(att)
                            }
                        }
                        ForEach(references) { ref in
                            referenceChip(ref)
                        }
                    }
                    .padding(.horizontal, 2)
                    .padding(.vertical, 2)
                }

                if !mcpSupported && hasMCPRequiredRef {
                    HStack(spacing: 5) {
                        Circle()
                            .fill(LeverTheme.approvalAmberDot)
                            .frame(width: 5.5, height: 5.5)
                        Text(L("当前运行时不支持 MCP，@ 协作委派与对话引用将无法自动调用", "This runtime doesn't support MCP; @ delegations and chat references won't be invoked automatically"))
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 4)
                    .padding(.bottom, 2)
                }
            }
            .fullScreenCover(item: $previewAttachment) { item in
                DraftImagePreviewSheet(
                    initialItem: item,
                    currentItem: attachments.first(where: { $0.id == item.id }),
                    deviceId: deviceId,
                    store: store
                )
            }
            .sheet(item: $previewTerminalRef) { ref in
                if let snippet = ref.terminal {
                    TerminalSnippetPreviewSheet(title: ref.name, snippet: snippet)
                }
            }
        }
    }

    private func mediaReference(for att: DraftAttachmentItem) -> LeverMedia? {
        guard att.isImage,
              let uploaded = att.uploaded,
              let deviceId,
              let store else { return nil }
        return LeverMedia(space: store.activeSpace?.id, device: deviceId, kind: .attachment, id: uploaded.id)
    }

    private func canPreviewImage(_ att: DraftAttachmentItem) -> Bool {
        guard att.isImage && !att.isVideo else { return false }
        if att.localPreviewData != nil || att.localPreviewURL != nil {
            return true
        }
        return mediaReference(for: att) != nil
    }

    private func openImagePreview(_ att: DraftAttachmentItem) {
        guard canPreviewImage(att) else { return }
        Haptics.light()
        onWillPreviewAttachment?()
        previewAttachment = att
    }

    private func imageThumbnailTile(_ att: DraftAttachmentItem) -> some View {
        let previewable = canPreviewImage(att)
        let tileShape = RoundedRectangle(cornerRadius: Self.imageTileCornerRadius, style: .continuous)

        return ZStack(alignment: .topTrailing) {
            Button {
                openImagePreview(att)
            } label: {
                LeverTheme.surfaceInset
                    .frame(width: Self.imageTileSize, height: Self.imageTileSize)
                    .overlay {
                        if let thumb = att.thumbnail {
                            Image(uiImage: thumb)
                                .resizable()
                                .scaledToFill()
                                .frame(width: Self.imageTileSize, height: Self.imageTileSize)
                        } else if let media = mediaReference(for: att), let store {
                            LazyImage(request: media.request(maxPixels: 360)) { state in
                                if let image = state.image {
                                    image
                                        .resizable()
                                        .scaledToFill()
                                        .frame(width: Self.imageTileSize, height: Self.imageTileSize)
                                } else {
                                    Image(systemName: "photo")
                                        .font(.system(size: 18, weight: .regular))
                                        .foregroundStyle(LeverTheme.inkTertiary)
                                }
                            }
                            .pipeline(store.media.pipeline)
                        } else if !att.isUploading {
                            Image(systemName: "photo")
                                .font(.system(size: 18, weight: .regular))
                                .foregroundStyle(LeverTheme.inkTertiary)
                        }
                    }
                    .overlay {
                        if att.isUploading {
                            let hasVisual = att.thumbnail != nil || mediaReference(for: att) != nil
                            (hasVisual ? Color.black.opacity(0.34) : Color.clear)
                                .overlay {
                                    VStack(spacing: 2) {
                                        ProgressView()
                                            .scaleEffect(0.75)
                                            .tint(hasVisual ? .white : LeverTheme.inkSecondary)
                                        if let progress = att.progress, progress > 0 {
                                            Text("\(Int((progress * 100).rounded()))%")
                                                .font(.system(size: 9.5, weight: .semibold).monospacedDigit())
                                                .foregroundStyle(hasVisual ? .white : LeverTheme.inkSecondary)
                                        }
                                    }
                                }
                        }
                    }
                    .clipShape(tileShape)
                    .overlay(
                        tileShape
                            .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                    )
                    .contentShape(tileShape)
            }
            .buttonStyle(.plain)
            .disabled(!previewable)
            .accessibilityLabel(previewable ? L("预览图片 \(att.fileName)", "Preview image \(att.fileName)") : att.fileName)

            Button {
                Haptics.light()
                onRemoveAttachment(att.id)
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 9, weight: .bold))
                    .foregroundStyle(.white)
                    .frame(width: 20, height: 20)
                    .background(Color.black.opacity(0.66), in: Circle())
                    .overlay(
                        Circle()
                            .strokeBorder(Color.white.opacity(0.28), lineWidth: 0.5)
                    )
                    .padding(4)
                    .frame(width: 28, height: 28, alignment: .topTrailing)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(att.isUploading ? L("取消上传", "Cancel upload") : L("移除图片", "Remove image"))
        }
    }

    @ViewBuilder
    private func chipLeadingVisual(_ att: DraftAttachmentItem) -> some View {
        if let thumb = att.thumbnail {
            ZStack {
                Image(uiImage: thumb)
                    .resizable()
                    .scaledToFill()
                if att.isVideo {
                    Circle()
                        .fill(Color.black.opacity(0.48))
                        .frame(width: 15, height: 15)
                        .overlay {
                            Image(systemName: "play.fill")
                                .font(.system(size: 7, weight: .bold))
                                .foregroundStyle(.white)
                                .offset(x: 0.6)
                        }
                }
            }
            .frame(width: 28, height: 28)
            .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        } else if let media = mediaReference(for: att), let store {
            LazyImage(request: media.request(maxPixels: 120)) { state in
                if let image = state.image {
                    image
                        .resizable()
                        .scaledToFill()
                } else {
                    Image(systemName: "photo")
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(LeverTheme.surfacePill)
                }
            }
            .pipeline(store.media.pipeline)
            .frame(width: 28, height: 28)
            .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        } else {
            Image(systemName: att.isImage ? "photo" : (att.isVideo ? "video.fill" : "doc.fill"))
                .font(.system(size: 13))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 24, height: 24)
                .background(LeverTheme.surfacePill)
                .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
    }

    private func attachmentChip(_ att: DraftAttachmentItem) -> some View {
        HStack(spacing: 6) {
            if canPreviewImage(att) {
                Button {
                    openImagePreview(att)
                } label: {
                    chipLeadingVisual(att)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("预览图片 \(att.fileName)", "Preview image \(att.fileName)"))
            } else {
                chipLeadingVisual(att)
            }

            VStack(alignment: .leading, spacing: 1) {
                Text(att.fileName)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .lineLimit(1)
                    .frame(maxWidth: 112, alignment: .leading)
                if att.isUploading {
                    if let progress = att.progress {
                        Text(L("上传中 \(Int((progress * 100).rounded()))%", "Uploading \(Int((progress * 100).rounded()))%"))
                            .font(.system(size: 10).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkTertiary)
                    } else {
                        Text(L("上传中…", "Uploading…"))
                            .font(.system(size: 10))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                } else if let err = att.error {
                    Text(err)
                        .font(.system(size: 10))
                        .foregroundStyle(LeverTheme.unreadRed)
                        .lineLimit(1)
                } else if let size = att.uploaded?.size ?? att.fileSize {
                    Text(formatByteSize(size))
                        .font(.system(size: 10).monospacedDigit())
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
            }

            if att.isUploading {
                ProgressView()
                    .scaleEffect(0.58)
                    .tint(LeverTheme.inkSecondary)
            } else if att.error != nil, att.canRetry, let onRetryAttachment {
                Button {
                    Haptics.light()
                    onRetryAttachment(att.id)
                } label: {
                    Image(systemName: "arrow.clockwise.circle.fill")
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("重试上传", "Retry upload"))
            }

            Button {
                Haptics.light()
                onRemoveAttachment(att.id)
            } label: {
                Image(systemName: "xmark.circle.fill")
                    .font(.system(size: 14))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .buttonStyle(.plain)
            .accessibilityLabel(att.isUploading ? L("取消上传", "Cancel upload") : L("移除附件", "Remove attachment"))
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 5)
        .background(LeverTheme.glassControlFill)
        .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .strokeBorder(att.error != nil ? LeverTheme.unreadRed.opacity(0.45) : LeverTheme.hairline, lineWidth: 0.5)
        )
    }

    private func referenceChip(_ ref: MessageReference) -> some View {
        let targetDev = (ref.deviceId?.isEmpty == false) ? ref.deviceId : deviceId
        let agentRec = (ref.kind == "agent" && targetDev != nil && ref.refId != nil)
            ? store?.agentRecord(deviceId: targetDev!, agentId: ref.refId!)
            : nil
        return HStack(spacing: 5) {
            if ref.kind == "agent", let targetDev {
                AgentAvatarView(
                    name: ref.name,
                    avatar: agentRec?.avatar,
                    avatarSpec: agentRec?.avatarSpec,
                    deviceId: targetDev,
                    store: store,
                    seed: ref.refId ?? ref.name,
                    size: 18
                )
            } else if ref.kind == "topic" || ref.kind == "chat" {
                ConversationIconView(kind: ref.kind == "topic" ? .topic : .chat, size: 12.5)
                    .foregroundStyle(LeverTheme.inkSecondary)
            } else {
                Image(systemName: referenceIcon(ref.kind))
                    .font(.system(size: 11, weight: .semibold))
                    .foregroundStyle(LeverTheme.inkSecondary)
            }
            Text((ref.kind == "terminalOutput" || ref.kind == "secret") ? ref.name : "\(ref.kind == "skill" ? "$" : "@")\(ref.name)")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(1)
                .frame(maxWidth: 150, alignment: .leading)
            if ref.terminal?.sensitiveHint == true {
                Image(systemName: "exclamationmark.triangle.fill")
                    .font(.system(size: 10.5))
                    .foregroundStyle(LeverTheme.approvalAmberDot)
            }
            if let dName = ref.deviceName, !dName.isEmpty {
                Text(dName)
                    .font(.system(size: 10, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .lineLimit(1)
            }
            Button {
                Haptics.light()
                onRemoveReference(ref.id)
            } label: {
                Image(systemName: "xmark")
                    .font(.system(size: 9.5, weight: .bold))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .buttonStyle(.plain)
        }
        .padding(.horizontal, 9)
        .padding(.vertical, 5.5)
        .background(LeverTheme.glassControlFill)
        .clipShape(Capsule())
        .contentShape(Capsule())
        .onTapGesture {
            if ref.kind == "terminalOutput", ref.terminal != nil {
                Haptics.light()
                previewTerminalRef = ref
            }
        }
    }

    private func referenceIcon(_ kind: String) -> String {
        switch kind {
        case "skill": return "sparkles"
        case "agent": return "cpu"
        case "terminalOutput": return "terminal"
        case "secret": return "lock.fill"
        default: return "at"
        }
    }
}

struct TerminalSnippetPreviewSheet: View {
    let title: String
    let snippet: TerminalSnippet
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 0) {
                if let cwd = snippet.cwd, !cwd.isEmpty {
                    Text(cwd)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(2)
                        .padding(.horizontal, 16)
                        .padding(.top, 10)
                        .padding(.bottom, 6)
                }
                if snippet.sensitiveHint == true {
                    HStack(alignment: .top, spacing: 8) {
                        Image(systemName: "exclamationmark.triangle.fill")
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.approvalAmberDot)
                        Text(L("捕获内容中可能包含令牌或密钥，发送前请确认；关闭后可点击胶囊上的 × 移除。", "Captured output may include a token or secret. Review before sending, or tap × on the chip to remove it."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkSecondary)
                    }
                    .padding(12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(LeverTheme.surfaceInset)
                }
                ScrollView([.vertical, .horizontal]) {
                    Text(snippet.text)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(14)
                }
                .background(LeverTheme.canvas)
            }
            .navigationTitle(snippet.command ?? title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                }
                ToolbarItem(placement: .primaryAction) {
                    Button {
                        UIPasteboard.general.string = snippet.text
                        Haptics.light()
                    } label: {
                        Image(systemName: "doc.on.doc")
                    }
                    .accessibilityLabel(L("复制", "Copy"))
                }
            }
        }
        .presentationDetents([.medium, .large])
    }
}

struct TerminalOutputChipsRow: View {
    let references: [MessageReference]
    @State private var previewRef: MessageReference? = nil

    var body: some View {
        let terminalRefs = references.filter { $0.kind == "terminalOutput" && $0.terminal != nil }
        if !terminalRefs.isEmpty {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(terminalRefs) { ref in
                        Button {
                            Haptics.light()
                            previewRef = ref
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: "terminal")
                                    .font(.system(size: 11, weight: .semibold))
                                Text(ref.name)
                                    .font(.system(size: 12, weight: .medium))
                                    .lineLimit(1)
                            }
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            .sheet(item: $previewRef) { ref in
                if let snippet = ref.terminal {
                    TerminalSnippetPreviewSheet(title: ref.name, snippet: snippet)
                }
            }
        }
    }
}

struct SecretChipsRow: View {
    let references: [MessageReference]
    let deviceId: String?
    let sessionId: String?
    let store: LeverStore?
    @State private var inspectingRef: MessageReference? = nil
    @State private var locallyRevokedIds: Set<String> = []

    var body: some View {
        let secretRefs = references.filter { $0.kind == "secret" && $0.secret != nil }
        if !secretRefs.isEmpty {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 6) {
                    ForEach(secretRefs) { ref in
                        let sec = ref.secret
                        let isRevoked = (sec?.revoked == true) || locallyRevokedIds.contains(sec?.id ?? "")
                        Button {
                            Haptics.light()
                            inspectingRef = ref
                        } label: {
                            HStack(spacing: 5) {
                                Image(systemName: sec?.source == "1password" ? "key.fill" : "lock.fill")
                                    .font(.system(size: 11, weight: .semibold))
                                Text(ref.name)
                                    .font(.system(size: 12, weight: .medium, design: .monospaced))
                                    .strikethrough(isRevoked)
                                    .lineLimit(1)
                            }
                            .foregroundStyle(isRevoked ? LeverTheme.inkTertiary : LeverTheme.inkPrimary)
                            .padding(.horizontal, 10)
                            .padding(.vertical, 5)
                            .background(LeverTheme.surfaceInset, in: Capsule())
                            .overlay(Capsule().strokeBorder(LeverTheme.hairline, lineWidth: 0.5))
                        }
                        .buttonStyle(.plain)
                    }
                }
            }
            .sheet(item: $inspectingRef) { ref in
                if let sec = ref.secret {
                    let canRevoke = store != nil && !(deviceId ?? "").isEmpty && !(sessionId ?? "").isEmpty
                    SecretDetailSheet(
                        name: ref.name,
                        secret: sec,
                        alreadyRevoked: sec.revoked == true || locallyRevokedIds.contains(sec.id),
                        onRevoke: canRevoke ? {
                            guard let store, let deviceId, let sessionId else { return }
                            try await store.revokeSessionSecret(deviceId: deviceId, sessionId: sessionId, secretId: sec.id)
                            locallyRevokedIds.insert(sec.id)
                        } : nil
                    )
                    .presentationDetents([.height(280)])
                    .presentationDragIndicator(.visible)
                }
            }
        }
    }
}

private struct SecretDetailSheet: View {
    let name: String
    let secret: SecretReference
    let alreadyRevoked: Bool
    let onRevoke: (() async throws -> Void)?

    @Environment(\.dismiss) private var dismiss
    @State private var revoking = false
    @State private var errorMessage: String? = nil

    var body: some View {
        NavigationStack {
            VStack(alignment: .leading, spacing: 14) {
                HStack(spacing: 8) {
                    Image(systemName: secret.source == "1password" ? "key.fill" : "lock.fill")
                        .font(.system(size: 15, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkSecondary)
                    Text(name)
                        .font(.system(size: 15, weight: .semibold, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkPrimary)
                    Spacer()
                    Text(
                        alreadyRevoked
                            ? L("已吊销", "Revoked")
                            : (secret.source == "1password" ? "1Password" : L("私有文件 · 24h", "Private · 24h"))
                    )
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 3)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }
                if let hint = secret.hint, !hint.isEmpty {
                    Text(hint)
                        .font(.system(size: 12.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(2)
                }
                Text(L("仅存于宿主机 0600 私有临时文件（最长 24 小时），不会以明文保存在聊天历史或本机缓存中。", "Stored only in an owner-only 0600 file on the host for up to 24 hours; never persisted in chat history or device cache."))
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkTertiary)
                if let errorMessage {
                    Text(errorMessage)
                        .font(.system(size: 12))
                        .foregroundStyle(LeverTheme.unreadRed)
                }
                Spacer(minLength: 4)
                if !alreadyRevoked, let onRevoke {
                    Button(role: .destructive) {
                        guard !revoking else { return }
                        revoking = true
                        errorMessage = nil
                        Task {
                            do {
                                try await onRevoke()
                                Haptics.success()
                                dismiss()
                            } catch {
                                errorMessage = error.localizedDescription
                            }
                            revoking = false
                        }
                    } label: {
                        HStack {
                            Spacer()
                            if revoking {
                                ProgressView().controlSize(.small)
                            } else {
                                Text(L("立即吊销", "Revoke now"))
                                    .font(.system(size: 14, weight: .semibold))
                            }
                            Spacer()
                        }
                        .padding(.vertical, 10)
                    }
                    .buttonStyle(.bordered)
                    .tint(LeverTheme.unreadRed)
                    .disabled(revoking)
                }
            }
            .padding(18)
            .navigationTitle(L("安全凭据", "Secret"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("完成", "Done")) { dismiss() }
                }
            }
        }
    }
}

struct AddSecretSheet: View {
    let store: LeverStore
    let deviceId: String
    let chatId: String?
    let sessionId: String?
    let onAttached: (MessageReference) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var source: String = "inline"
    @State private var name: String = ""
    @State private var value: String = ""
    @State private var showValue = false
    @State private var onePasswordEnabled = false
    @State private var submitting = false
    @State private var errorMessage: String? = nil

    var body: some View {
        NavigationStack {
            Form {
                if onePasswordEnabled {
                    Section {
                        Picker(L("来源", "Source"), selection: $source) {
                            Text(L("输入密文", "Secret value")).tag("inline")
                            Text("1Password").tag("1password")
                        }
                        .pickerStyle(.segmented)
                    }
                }

                Section {
                    HStack(spacing: 8) {
                        if source == "1password" || showValue {
                            TextField(
                                source == "1password" ? "op://Vault/Item/field" : L("粘贴 API Key、Token 或密码", "Paste API key, token, or password"),
                                text: $value
                            )
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .font(.system(size: 14, design: .monospaced))
                        } else {
                            SecureField(L("粘贴 API Key、Token 或密码", "Paste API key, token, or password"), text: $value)
                                .textInputAutocapitalization(.never)
                                .autocorrectionDisabled()
                                .font(.system(size: 14, design: .monospaced))
                        }
                        if source == "inline" {
                            Button {
                                showValue.toggle()
                            } label: {
                                Image(systemName: showValue ? "eye.slash" : "eye")
                                    .foregroundStyle(LeverTheme.inkSecondary)
                            }
                            .buttonStyle(.plain)
                        }
                    }

                    TextField(L("标签名称（可选，如 OPENAI_API_KEY）", "Label (optional, e.g. OPENAI_API_KEY)"), text: $name)
                        .textInputAutocapitalization(.characters)
                        .autocorrectionDisabled()
                        .font(.system(size: 14, design: .monospaced))
                } footer: {
                    Text(L("将直传宿主机并仅写入 0600 临时文件（24 小时自动清理），绝不保存在聊天记录或手机离线缓存中。", "Uploaded directly to the host as an owner-only 0600 file (24h TTL). Never saved in chat history or offline cache."))
                }

                if let errorMessage {
                    Section {
                        Text(errorMessage)
                            .font(.system(size: 12.5))
                            .foregroundStyle(LeverTheme.unreadRed)
                    }
                }
            }
            .navigationTitle(L("添加安全凭据", "Add Secret"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("取消", "Cancel")) { dismiss() }
                        .disabled(submitting)
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button {
                        submit()
                    } label: {
                        if submitting {
                            ProgressView().controlSize(.small)
                        } else {
                            Text(L("添加", "Add")).fontWeight(.semibold)
                        }
                    }
                    .disabled(submitting || value.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                }
            }
            .task {
                if let resp = await store.fetchSecretProviders(deviceId: deviceId),
                   resp.config.onePassword?.enabled == true,
                   resp.onePassword.cliInstalled {
                    onePasswordEnabled = true
                }
            }
        }
    }

    private func submit() {
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !submitting else { return }
        let effectiveSource = (source == "1password" || trimmed.hasPrefix("op://")) ? "1password" : "inline"
        submitting = true
        errorMessage = nil
        Task {
            do {
                let ref = try await store.createEphemeralSecret(
                    deviceId: deviceId,
                    chatId: chatId,
                    sessionId: sessionId,
                    name: name.trimmingCharacters(in: .whitespacesAndNewlines),
                    source: effectiveSource,
                    value: effectiveSource == "1password" ? trimmed : value
                )
                Haptics.success()
                onAttached(ref)
                dismiss()
            } catch {
                errorMessage = error.localizedDescription
            }
            submitting = false
        }
    }
}

// MARK: - Full-Screen Preview for Composer Image Attachments

private struct DraftImagePreviewSheet: View {
    let initialItem: DraftAttachmentItem
    let currentItem: DraftAttachmentItem?
    let deviceId: String?
    let store: LeverStore?

    @Environment(\.dismiss) private var dismiss
    @State private var image: UIImage?
    @State private var tempFileURL: URL?
    @State private var loadingError: String?
    @State private var feedback: String?
    @State private var attempt = 0
    @State private var zoomed = false

    private var activeItem: DraftAttachmentItem {
        currentItem ?? initialItem
    }

    private var displayTitle: String {
        let trimmed = activeItem.fileName.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? L("图片预览", "Image Preview") : trimmed
    }

    private var loadTaskID: String {
        "\(attempt):\(activeItem.uploaded?.id ?? ""):\(activeItem.localPreviewURL?.path ?? ""):\(activeItem.localPreviewData?.count ?? 0)"
    }

    var body: some View {
        NavigationStack {
            Group {
                if let image {
                    ZoomImage(image: image, zoomed: $zoomed)
                        .background(LeverTheme.canvas)
                        .simultaneousGesture(
                            DragGesture().onEnded { value in
                                if !zoomed && value.translation.height > 100 && abs(value.translation.width) < value.translation.height {
                                    dismiss()
                                }
                            }
                        )
                } else if let loadingError {
                    VStack(spacing: 12) {
                        Text(loadingError)
                            .multilineTextAlignment(.center)
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .padding(.horizontal, 24)
                        Button(L("重试", "Retry")) {
                            attempt += 1
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    ProgressView(L("正在打开图片", "Opening image"))
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(LeverTheme.canvas)
                }
            }
            .navigationTitle(displayTitle)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
                if let tempFileURL {
                    ToolbarItemGroup(placement: .primaryAction) {
                        Button {
                            Task {
                                do {
                                    try await PhotoLibrarySaver.save(fileURL: tempFileURL)
                                    Haptics.success()
                                    feedback = L("已保存到相册", "Saved to Photos")
                                } catch {
                                    feedback = error.localizedDescription
                                }
                            }
                        } label: {
                            Label(L("保存到相册", "Save to Photos"), systemImage: "square.and.arrow.down")
                        }
                        ShareLink(item: tempFileURL)
                    }
                }
            }
        }
        .tint(LeverTheme.inkPrimary)
        .task(id: loadTaskID) {
            guard image == nil else { return }
            loadingError = nil
            let item = activeItem
            let name = displayTitle
            do {
                if let data = item.localPreviewData {
                    let result = try await Self.decodeAndStage(data: data, fileName: name)
                    guard !Task.isCancelled else {
                        if let url = result.url { Self.removeTemporaryFile(url) }
                        return
                    }
                    applyLoaded(image: result.image, url: result.url)
                    return
                }
                if let localURL = item.localPreviewURL,
                   let data = try? await Task.detached(priority: .userInitiated, operation: { try Data(contentsOf: localURL) }).value,
                   !data.isEmpty {
                    let result = try await Self.decodeAndStage(data: data, fileName: name)
                    guard !Task.isCancelled else {
                        if let url = result.url { Self.removeTemporaryFile(url) }
                        return
                    }
                    applyLoaded(image: result.image, url: result.url)
                    return
                }
                if let uploaded = item.uploaded,
                   let deviceId,
                   let store,
                   let media = LeverMedia(space: store.activeSpace?.id, device: deviceId, kind: .attachment, id: uploaded.id) {
                    let pipeline = store.media.pipeline
                    async let decoded = pipeline.image(for: media.request(maxPixels: 4096))
                    let (bytes, _) = try await pipeline.data(for: media.originalRequest)
                    let fullImage = try await decoded
                    try Task.checkCancellation()
                    let url = try await Task.detached(priority: .utility) {
                        try Self.temporaryFile(bytes, named: uploaded.name)
                    }.value
                    guard !Task.isCancelled else {
                        Self.removeTemporaryFile(url)
                        return
                    }
                    applyLoaded(image: fullImage, url: url)
                    return
                }
                if let fallback = item.thumbnail {
                    image = fallback
                } else {
                    loadingError = L("无法加载图片预览", "Unable to load image preview")
                }
            } catch {
                if !Task.isCancelled {
                    loadingError = error.localizedDescription
                }
            }
        }
        .onDisappear {
            if let tempFileURL {
                Self.removeTemporaryFile(tempFileURL)
            }
        }
        .alert(L("图片", "Image"), isPresented: Binding(get: { feedback != nil }, set: { if !$0 { feedback = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(feedback ?? "")
        }
    }

    @MainActor
    private func applyLoaded(image loadedImage: UIImage, url: URL?) {
        if let old = tempFileURL {
            Self.removeTemporaryFile(old)
        }
        image = loadedImage
        tempFileURL = url
    }

    private nonisolated static func decodeAndStage(data: Data, fileName: String) async throws -> (image: UIImage, url: URL?) {
        try await Task.detached(priority: .userInitiated) {
            guard let decoded = decodePreviewImage(data: data) else {
                throw LeverCoreError.message(L("无法解码图片", "Unable to decode image"))
            }
            let url = try? temporaryFile(data, named: fileName)
            return (decoded, url)
        }.value
    }

    private nonisolated static func decodePreviewImage(data: Data, maxPixelSize: CGFloat = 4096) -> UIImage? {
        if let src = CGImageSourceCreateWithData(data as CFData, nil) {
            let opts: [CFString: Any] = [
                kCGImageSourceCreateThumbnailFromImageAlways: true,
                kCGImageSourceThumbnailMaxPixelSize: maxPixelSize,
                kCGImageSourceCreateThumbnailWithTransform: true,
            ]
            if let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) {
                return UIImage(cgImage: cg)
            }
        }
        return UIImage(data: data)
    }

    private nonisolated static func temporaryFile(_ data: Data, named: String) throws -> URL {
        let directory = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: false)
        let base = (named as NSString).lastPathComponent
        let safe = ["", ".", "..", "/"].contains(base) ? "image.jpg" : base
        let url = directory.appendingPathComponent(safe.contains(".") ? safe : "\(safe).jpg")
        do {
            try data.write(to: url, options: [.atomic, .completeFileProtection])
            return url
        } catch {
            try? FileManager.default.removeItem(at: directory)
            throw error
        }
    }

    private nonisolated static func removeTemporaryFile(_ url: URL) {
        try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
    }
}

// MARK: - Live Floating Suggestion Tray for `/` (Skills + Slash Commands) and `@` (Topics / Chats / Agents)

struct ComposerSuggestionTray: View {
    let trigger: ComposerTrigger
    let skills: [MessageReference]
    let slashCommands: [SlashCommandOption]
    let mentionGroups: [(label: String, items: [MentionCandidate])]
    let allowModeCommands: Bool
    var allowSideCommand: Bool = false
    var sideActive: Bool = false
    var allowContextReset: Bool = false
    let onSelectSkill: (MessageReference) -> Void
    let onSelectSlashCommand: (String) -> Void
    let onSelectMention: (MessageReference) -> Void
    let onDismiss: () -> Void

    private var filteredSkills: [MessageReference] {
        guard case .slash(_, let q) = trigger else { return [] }
        let trimmed = q.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let onlySkills = skills.filter { $0.kind == "skill" }
        guard !trimmed.isEmpty else { return Array(onlySkills.prefix(12)) }
        return onlySkills.filter {
            $0.name.lowercased().contains(trimmed)
                || ($0.description ?? "").lowercased().contains(trimmed)
        }
    }

    private var filteredCommands: [SlashCommandOption] {
        guard case .slash(_, let q) = trigger else { return [] }
        let trimmed = q.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        var merged: [SlashCommandOption] = []
        var seen = Set<String>()
        var builtIn: [SlashCommandOption] = []
        if allowModeCommands {
            builtIn.append(contentsOf: [
                SlashCommandOption(name: "topic", description: L("切换为发起独立话题", "Start a new Topic"), argumentHint: nil),
                SlashCommandOption(name: "chat", description: L("切换为当前主对话发送", "Continue in Main Chat"), argumentHint: nil),
            ])
        }
        if allowSideCommand || sideActive {
            builtIn.append(
                SlashCommandOption(
                    name: "side",
                    description: sideActive
                        ? L("取消分支话题", "Cancel side Topic")
                        : L("基于当前上下文分支新话题", "Branch a Topic from this context"),
                    argumentHint: nil
                )
            )
        }
        if allowContextReset {
            builtIn.append(contentsOf: [
                SlashCommandOption(
                    name: "new",
                    description: L("整理上一段对话并开启新上下文", "Summarize earlier conversation and start fresh context"),
                    argumentHint: nil
                ),
                SlashCommandOption(
                    name: "clear",
                    description: L("直接清空当前上下文（保留历史记录）", "Clear current context while keeping history"),
                    argumentHint: nil
                ),
            ])
        }
        if allowModeCommands {
            builtIn.append(
                SlashCommandOption(name: "compare", description: L("同时向多个 Agent 发起对比", "Compare replies across Agents"), argumentHint: nil)
            )
        }
        builtIn.append(contentsOf: [
            SlashCommandOption(name: "after", description: L("等待其他运行中的任务完成后发送", "Run after upstream tasks succeed"), argumentHint: nil),
            SlashCommandOption(name: "model", description: L("选择模型与思考强度", "Choose model and reasoning effort"), argumentHint: nil),
        ])
        for c in builtIn {
            seen.insert(c.name.lowercased())
            merged.append(c)
        }
        seen.insert("side")
        let coreNative: Set<String> = ["goal", "loop", "compact", "context"]
        let explicitCommandNames = Set(
            skills.filter { $0.kind != "skill" }
                .map { $0.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
        )
        let skillNames = Set(
            skills.filter { $0.kind == "skill" }
                .map { $0.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() }
        )
        for c in slashCommands {
            let key = c.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            guard !key.isEmpty, !seen.contains(key) else { continue }
            if !coreNative.contains(key) && !explicitCommandNames.contains(key) && skillNames.contains(key) {
                continue
            }
            seen.insert(key)
            merged.append(c)
        }
        // Include non-skill slash items returned by `Suggestions(..., "slash")`
        for ref in skills where ref.kind != "skill" {
            let key = ref.name.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            guard !key.isEmpty, !seen.contains(key) else { continue }
            seen.insert(key)
            merged.append(SlashCommandOption(name: ref.name, description: ref.description, argumentHint: ref.argumentHint))
        }
        guard !trimmed.isEmpty else { return Array(merged.prefix(10)) }
        return merged.filter {
            $0.name.lowercased().contains(trimmed)
                || ($0.description ?? "").lowercased().contains(trimmed)
        }
    }

    private var hasAnyItem: Bool {
        switch trigger {
        case .slash:
            return !filteredSkills.isEmpty || !filteredCommands.isEmpty
        case .mention:
            return mentionGroups.contains { !$0.items.isEmpty }
        }
    }

    var body: some View {
        let isSlash: Bool = {
            if case .slash = trigger { return true }
            return false
        }()
        let skillsList: [MessageReference] = isSlash ? filteredSkills : []
        let commandsList: [SlashCommandOption] = isSlash ? filteredCommands : []
        let hasItems: Bool = {
            switch trigger {
            case .slash: return !skillsList.isEmpty || !commandsList.isEmpty
            case .mention: return mentionGroups.contains { !$0.items.isEmpty }
            }
        }()
        if hasItems {
            VStack(alignment: .leading, spacing: 0) {
                HStack {
                    Text(headerTitle)
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Spacer()
                    Button(action: onDismiss) {
                        Image(systemName: "xmark")
                            .font(.system(size: 10.5, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .frame(width: 22, height: 22)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 7)

                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 0) {
                        switch trigger {
                        case .slash:
                            if !skillsList.isEmpty {
                                sectionTitle("Skills")
                                ForEach(skillsList) { skill in
                                    Button {
                                        Haptics.light()
                                        onSelectSkill(skill)
                                    } label: {
                                        HStack(spacing: 9) {
                                            Image(systemName: "sparkles")
                                                .font(.system(size: 13, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(width: 22)
                                            VStack(alignment: .leading, spacing: 1.5) {
                                                Text(skill.name)
                                                    .font(.system(size: 13.5, weight: .semibold))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                    .lineLimit(1)
                                                if let desc = skill.description, !desc.isEmpty {
                                                    Text(desc)
                                                        .font(.system(size: 11.5))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                        .lineLimit(1)
                                                }
                                            }
                                            Spacer(minLength: 4)
                                            Text("Skill")
                                                .font(.system(size: 10, weight: .medium))
                                                .foregroundStyle(LeverTheme.inkTertiary)
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 2)
                                                .background(LeverTheme.surfaceInset)
                                                .clipShape(Capsule())
                                        }
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 8.5)
                                        .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }

                            if !commandsList.isEmpty {
                                sectionTitle(L("命令", "Commands"))
                                ForEach(commandsList) { cmd in
                                    Button {
                                        Haptics.light()
                                        onSelectSlashCommand(cmd.name)
                                    } label: {
                                        HStack(spacing: 9) {
                                            Group {
                                                switch cmd.name.lowercased() {
                                                case "topic":
                                                    ConversationIconView(kind: .topic, size: 14)
                                                case "chat":
                                                    ConversationIconView(kind: .chat, size: 14)
                                                default:
                                                    Image(systemName: "terminal")
                                                        .font(.system(size: 12.5, weight: .medium))
                                                }
                                            }
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .frame(width: 22)
                                            VStack(alignment: .leading, spacing: 1.5) {
                                                Text("/\(cmd.name)")
                                                    .font(.system(size: 13.5, weight: .semibold, design: .monospaced))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                    .lineLimit(1)
                                                let desc = [cmd.argumentHint, cmd.description]
                                                    .compactMap { $0 }
                                                    .filter { !$0.isEmpty }
                                                    .joined(separator: " · ")
                                                if !desc.isEmpty {
                                                    Text(desc)
                                                        .font(.system(size: 11.5))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                        .lineLimit(1)
                                                }
                                            }
                                            Spacer()
                                        }
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 8.5)
                                        .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }

                        case .mention:
                            ForEach(mentionGroups, id: \.label) { group in
                                sectionTitle(group.label)
                                ForEach(group.items) { item in
                                    let ref = item.reference
                                    let timeText = LeverDate.mentionTime(item.activityAt)
                                    Button {
                                        Haptics.light()
                                        onSelectMention(ref)
                                    } label: {
                                        HStack(spacing: 9) {
                                            Group {
                                                if ref.kind == "topic" || ref.kind == "chat" {
                                                    ConversationIconView(kind: ref.kind == "topic" ? .topic : .chat, size: 14)
                                                } else {
                                                    Image(systemName: mentionIcon(ref.kind))
                                                        .font(.system(size: 13, weight: .medium))
                                                }
                                            }
                                            .foregroundStyle(LeverTheme.inkSecondary)
                                            .frame(width: 22)
                                            VStack(alignment: .leading, spacing: 1.5) {
                                                HStack(spacing: 5) {
                                                    Text(ref.name)
                                                        .font(.system(size: 13.5, weight: .medium))
                                                        .foregroundStyle(LeverTheme.inkPrimary)
                                                        .lineLimit(1)
                                                    if let dName = ref.deviceName, !dName.isEmpty {
                                                        Text(dName)
                                                            .font(.system(size: 10, weight: .medium))
                                                            .foregroundStyle(LeverTheme.inkSecondary)
                                                            .padding(.horizontal, 5)
                                                            .padding(.vertical, 1)
                                                            .background(Capsule().fill(LeverTheme.surfaceInset))
                                                    }
                                                    Spacer(minLength: 6)
                                                    if !timeText.isEmpty {
                                                        Text(timeText)
                                                            .font(.system(size: 11).monospacedDigit())
                                                            .foregroundStyle(LeverTheme.inkTertiary)
                                                            .lineLimit(1)
                                                            .layoutPriority(1)
                                                    }
                                                }
                                                if let desc = ref.description, !desc.isEmpty {
                                                    Text(desc)
                                                        .font(.system(size: 11.5))
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                        .lineLimit(1)
                                                }
                                            }
                                        }
                                        .padding(.horizontal, 12)
                                        .padding(.vertical, 8.5)
                                        .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                        }
                    }
                }
                .frame(maxHeight: 224)
            }
            .composerGlassSurface(cornerRadius: 16)
            .padding(.horizontal, 12)
            .padding(.bottom, 4)
            .transition(.opacity.combined(with: .move(edge: .bottom)))
        }
    }

    private var headerTitle: String {
        switch trigger {
        case .slash: return L("Skills 与斜杠命令", "Skills & Commands")
        case .mention: return L("引用话题、对话或 Agent", "Reference Topics, Chats, or Agents")
        }
    }

    private func sectionTitle(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 11, weight: .semibold))
            .foregroundStyle(LeverTheme.inkTertiary)
            .padding(.horizontal, 12)
            .padding(.top, 7)
            .padding(.bottom, 3)
    }

    private func mentionIcon(_ kind: String) -> String {
        switch kind {
        case "agent": return "cpu"
        default: return "at"
        }
    }
}

// MARK: - Searchable Mention Picker Sheet (Triggered from `+` Menu)

struct MentionPickerSheetView: View {
    let store: LeverStore
    let deviceId: String
    let currentAgentId: String
    let currentSessionId: String?
    let onSelect: (MessageReference) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var query = ""

    private var groups: [(label: String, items: [MentionCandidate])] {
        store.mentionCandidates(
            deviceId: deviceId,
            currentAgentId: currentAgentId,
            currentSessionId: currentSessionId,
            query: query
        )
    }

    var body: some View {
        NavigationStack {
            List {
                if groups.isEmpty {
                    Text(L("未找到可引用的话题、对话或 Agent", "No matching Topics, Chats, or Agents"))
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkTertiary)
                } else {
                    ForEach(groups, id: \.label) { group in
                        Section(group.label) {
                            ForEach(group.items) { item in
                                let ref = item.reference
                                let timeText = LeverDate.mentionTime(item.activityAt)
                                let targetDev = (ref.deviceId?.isEmpty == false) ? ref.deviceId! : deviceId
                                let agentRec = (ref.kind == "agent" && ref.refId != nil)
                                    ? store.agentRecord(deviceId: targetDev, agentId: ref.refId!)
                                    : nil
                                Button {
                                    Haptics.light()
                                    onSelect(ref)
                                    dismiss()
                                } label: {
                                    HStack(spacing: 10) {
                                        if ref.kind == "agent" {
                                            AgentAvatarView(
                                                name: ref.name,
                                                avatar: agentRec?.avatar,
                                                avatarSpec: agentRec?.avatarSpec,
                                                deviceId: targetDev,
                                                store: store,
                                                seed: ref.refId ?? ref.name,
                                                size: 26
                                            )
                                        } else {
                                            ConversationIconView(kind: ref.kind == "topic" ? .topic : .chat, size: 15.5)
                                                .foregroundStyle(LeverTheme.inkSecondary)
                                                .frame(width: 26)
                                        }
                                        VStack(alignment: .leading, spacing: 2) {
                                            HStack(spacing: 6) {
                                                Text(ref.name)
                                                    .font(.system(size: 14.5, weight: .medium))
                                                    .foregroundStyle(LeverTheme.inkPrimary)
                                                    .lineLimit(1)
                                                if let dName = ref.deviceName, !dName.isEmpty {
                                                    Text(dName)
                                                        .font(.system(size: 10.5, weight: .medium))
                                                        .foregroundStyle(LeverTheme.inkSecondary)
                                                        .padding(.horizontal, 5.5)
                                                        .padding(.vertical, 1.5)
                                                        .background(Capsule().fill(LeverTheme.surfaceInset))
                                                }
                                                Spacer(minLength: 6)
                                                if !timeText.isEmpty {
                                                    Text(timeText)
                                                        .font(.system(size: 11.5).monospacedDigit())
                                                        .foregroundStyle(LeverTheme.inkTertiary)
                                                        .lineLimit(1)
                                                        .layoutPriority(1)
                                                }
                                            }
                                            if let desc = ref.description, !desc.isEmpty {
                                                Text(desc)
                                                    .font(.system(size: 12))
                                                    .foregroundStyle(LeverTheme.inkTertiary)
                                                    .lineLimit(1)
                                            }
                                        }
                                    }
                                    .contentShape(Rectangle())
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                }
            }
            .listStyle(.insetGrouped)
            .searchable(text: $query, prompt: L("搜索话题、对话或 Agent", "Search Topics, Chats, or Agents"))
            .navigationTitle(L("引用上下文 (@)", "Reference Context (@)"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
            }
        }
    }
}

// MARK: - Off-Main-Thread Image & File Preparation Helpers

enum ComposerMediaHelper {
    struct PreparedAttachmentFile: Sendable {
        let fileName: String
        let fileURL: URL
        let fileSize: Int64
        let isImage: Bool
        let isVideo: Bool
        let thumbnail: UIImage?
    }

    enum PrepareMediaError: LocalizedError {
        case unreadable
        case empty
        case fileTooLarge(isImage: Bool)

        var errorDescription: String? {
            switch self {
            case .unreadable: return L("无法读取文件", "Unable to read file")
            case .empty: return L("文件为空", "File is empty")
            case .fileTooLarge(true): return L("图片超过 5 MB 限制", "Image exceeds 5 MB limit")
            case .fileTooLarge(false): return L("文件超过 200 MB 限制", "File exceeds 200 MB limit")
            }
        }
    }

    struct PickedMovie: Transferable, Sendable {
        let url: URL
        let fileName: String

        static var transferRepresentation: some TransferRepresentation {
            FileRepresentation(importedContentType: .movie) { received in
                let rawName = received.file.lastPathComponent
                let rawExt = received.file.pathExtension.lowercased()
                let ext = rawExt.isEmpty ? "mov" : rawExt
                let base = (rawName as NSString).deletingPathExtension
                let cleanName: String
                if base.isEmpty || base.contains("=") || base.contains("&") {
                    cleanName = "Video_\(Int(Date().timeIntervalSince1970)).\(ext)"
                } else {
                    cleanName = rawName
                }
                let dir = ComposerMediaHelper.makeTempUploadDirectory()
                try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
                let dest = dir.appendingPathComponent(cleanName)
                try FileManager.default.copyItem(at: received.file, to: dest)
                return PickedMovie(url: dest, fileName: cleanName)
            }
        }
    }

    private static var uploadRootDirectory: URL {
        FileManager.default.temporaryDirectory.appendingPathComponent("lever-uploads", isDirectory: true)
    }

    static func makeTempUploadDirectory() -> URL {
        uploadRootDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
    }

    static func cleanupTempFile(_ url: URL?) {
        guard let url else { return }
        let rootPath = uploadRootDirectory.standardizedFileURL.path
        let parent = url.deletingLastPathComponent().standardizedFileURL
        if parent.path.hasPrefix(rootPath + "/") {
            try? FileManager.default.removeItem(at: parent)
        }
    }

    static func isVideoItem(_ item: PhotosPickerItem) -> Bool {
        let types = item.supportedContentTypes
        if let first = types.first, first.conforms(to: .movie) || first.conforms(to: .video) {
            return true
        }
        let hasVideo = types.contains { $0.conforms(to: .movie) || $0.conforms(to: .video) }
        let hasImage = types.contains { $0.conforms(to: .image) }
        return hasVideo && !hasImage
    }

    static func videoThumbnail(url: URL) async -> UIImage? {
        let asset = AVURLAsset(url: url)
        let generator = AVAssetImageGenerator(asset: asset)
        generator.appliesPreferredTrackTransform = true
        generator.maximumSize = CGSize(width: 192, height: 192)
        if let result = try? await generator.image(at: .zero) {
            return UIImage(cgImage: result.image)
        }
        return nil
    }

    private static func imageThumbnail(url: URL) -> UIImage? {
        guard let src = CGImageSourceCreateWithURL(url as CFURL, nil) else { return nil }
        let opts: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceThumbnailMaxPixelSize: 360,
            kCGImageSourceCreateThumbnailWithTransform: true,
        ]
        guard let cg = CGImageSourceCreateThumbnailAtIndex(src, 0, opts as CFDictionary) else { return nil }
        return UIImage(cgImage: cg)
    }

    /// Exports a picked video to a temporary file off the main thread without loading it into RAM.
    static func prepareVideo(item: PhotosPickerItem, index: Int) async throws -> PreparedAttachmentFile {
        guard let movie = try await item.loadTransferable(type: PickedMovie.self) else {
            throw PrepareMediaError.unreadable
        }
        let attrs = try? FileManager.default.attributesOfItem(atPath: movie.url.path)
        let size = (attrs?[.size] as? NSNumber)?.int64Value ?? 0
        guard size > 0 else {
            cleanupTempFile(movie.url)
            throw PrepareMediaError.empty
        }
        guard size <= AttachmentLimits.maxFileBytes else {
            cleanupTempFile(movie.url)
            throw PrepareMediaError.fileTooLarge(isImage: false)
        }
        let name = movie.fileName.isEmpty ? "Video_\(index).mov" : movie.fileName
        let thumb = await videoThumbnail(url: movie.url)
        return PreparedAttachmentFile(
            fileName: name,
            fileURL: movie.url,
            fileSize: size,
            isImage: false,
            isVideo: true,
            thumbnail: thumb
        )
    }

    /// Converts a PhotosPickerItem to compressed JPEG data (<= 3.5 MiB) + small thumbnail off the main thread.
    static func preparePhoto(item: PhotosPickerItem, index: Int) async -> (fileName: String, data: Data, thumbnail: UIImage?)? {
        guard let rawData = try? await item.loadTransferable(type: Data.self), !rawData.isEmpty else {
            return nil
        }
        return await prepareImageData(rawData, preferredName: nil, index: index)
    }

    /// Reads an image file URL off the main thread and normalizes it to upload-ready image data + thumbnail.
    static func prepareImageFile(url: URL, preferredName: String?, index: Int) async -> (fileName: String, data: Data, thumbnail: UIImage?)? {
        let rawData: Data? = await Task.detached(priority: .userInitiated) {
            try? Data(contentsOf: url)
        }.value
        guard let rawData, !rawData.isEmpty else { return nil }
        let nameHint = (preferredName?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty == false)
            ? preferredName
            : url.lastPathComponent
        return await prepareImageData(rawData, preferredName: nameHint, index: index)
    }

    /// Downscales and compresses raw image bytes (<= 3.5 MiB JPEG, preserving small GIFs) + square thumbnail off the main thread.
    static func prepareImageData(
        _ rawData: Data,
        preferredName: String?,
        index: Int
    ) async -> (fileName: String, data: Data, thumbnail: UIImage?) {
        await Task.detached(priority: .userInitiated) {
            let stamp = Int(Date().timeIntervalSince1970)
            let cleanedPreferred = (preferredName ?? "").trimmingCharacters(in: .whitespacesAndNewlines)
            let preferredExt = (cleanedPreferred as NSString).pathExtension.lowercased()
            let preferredBase = (cleanedPreferred as NSString).deletingPathExtension.trimmingCharacters(in: .whitespacesAndNewlines)

            func resolvedName(ext: String) -> String {
                if !preferredBase.isEmpty {
                    return "\(preferredBase).\(ext)"
                }
                return "IMG_\(stamp)_\(index).\(ext)"
            }

            guard let img = UIImage(data: rawData) else {
                let ext = preferredExt.isEmpty ? "jpg" : preferredExt
                return (resolvedName(ext: ext), rawData, nil)
            }

            let thumbPixels: CGFloat = 180
            func renderSquareThumb(from source: UIImage) -> UIImage {
                let thumbFormat = UIGraphicsImageRendererFormat()
                thumbFormat.scale = 1
                let rw = max(source.size.width, 1)
                let rh = max(source.size.height, 1)
                let fillScale = max(thumbPixels / rw, thumbPixels / rh)
                let drawW = rw * fillScale
                let drawH = rh * fillScale
                let drawOrigin = CGPoint(x: (thumbPixels - drawW) / 2, y: (thumbPixels - drawH) / 2)
                return UIGraphicsImageRenderer(size: CGSize(width: thumbPixels, height: thumbPixels), format: thumbFormat).image { _ in
                    source.draw(in: CGRect(origin: drawOrigin, size: CGSize(width: drawW, height: drawH)))
                }
            }

            if preferredExt == "gif" && Int64(rawData.count) <= AttachmentLimits.maxImageBytes {
                return (resolvedName(ext: "gif"), rawData, renderSquareThumb(from: img))
            }

            let maxEdge: CGFloat = 2048
            let resized: UIImage
            let w = img.size.width, h = img.size.height
            if max(w, h) > maxEdge {
                let scale = maxEdge / max(w, h)
                let targetSize = CGSize(width: w * scale, height: h * scale)
                let format = UIGraphicsImageRendererFormat()
                format.scale = 1
                let renderer = UIGraphicsImageRenderer(size: targetSize, format: format)
                resized = renderer.image { _ in img.draw(in: CGRect(origin: .zero, size: targetSize)) }
            } else {
                resized = img
            }
            let thumb = renderSquareThumb(from: resized)
            var quality: CGFloat = 0.82
            var jpeg = resized.jpegData(compressionQuality: quality) ?? rawData
            while jpeg.count > 3_500_000 && quality > 0.35 {
                quality -= 0.15
                if let smaller = resized.jpegData(compressionQuality: quality) {
                    jpeg = smaller
                } else {
                    break
                }
            }
            return (resolvedName(ext: "jpg"), jpeg, thumb)
        }.value
    }

    static func thumbnailForFile(url: URL, isVideo: Bool) async -> UIImage? {
        if isVideo {
            return await videoThumbnail(url: url)
        }
        return await Task.detached(priority: .userInitiated) {
            imageThumbnail(url: url)
        }.value
    }

    /// Streams a security-scoped file URL into a temporary upload file (max 200 MiB; 5 MiB for images).
    static func prepareFileURL(url: URL) async throws -> PreparedAttachmentFile {
        let copied: (name: String, dest: URL, size: Int64, isImg: Bool, isVid: Bool, thumb: UIImage?) = try await Task.detached(priority: .userInitiated) {
            let scoped = url.startAccessingSecurityScopedResource()
            defer { if scoped { url.stopAccessingSecurityScopedResource() } }

            let name = url.lastPathComponent.isEmpty ? "file.bin" : url.lastPathComponent
            let ext = url.pathExtension.lowercased()
            let isImg = AttachmentLimits.imageExtensions.contains(ext)
            let isVid = AttachmentLimits.videoExtensions.contains(ext)
            let maxBytes = isImg ? AttachmentLimits.maxImageBytes : AttachmentLimits.maxFileBytes

            if let values = try? url.resourceValues(forKeys: [.fileSizeKey]),
               let reported = values.fileSize,
               Int64(reported) > maxBytes {
                throw PrepareMediaError.fileTooLarge(isImage: isImg)
            }

            let dir = makeTempUploadDirectory()
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            let dest = dir.appendingPathComponent(name)
            FileManager.default.createFile(atPath: dest.path, contents: nil)
            do {
                let reader = try FileHandle(forReadingFrom: url)
                defer { try? reader.close() }
                let writer = try FileHandle(forWritingTo: dest)
                defer { try? writer.close() }
                var written: Int64 = 0
                while true {
                    try Task.checkCancellation()
                    let chunk = try reader.read(upToCount: 256 * 1024) ?? Data()
                    if chunk.isEmpty { break }
                    written += Int64(chunk.count)
                    if written > maxBytes {
                        throw PrepareMediaError.fileTooLarge(isImage: isImg)
                    }
                    try writer.write(contentsOf: chunk)
                }
                guard written > 0 else {
                    throw PrepareMediaError.empty
                }
                let thumb = isImg ? imageThumbnail(url: dest) : nil
                return (name, dest, written, isImg, isVid, thumb)
            } catch {
                try? FileManager.default.removeItem(at: dir)
                if error is PrepareMediaError || error is CancellationError {
                    throw error
                }
                throw PrepareMediaError.unreadable
            }
        }.value

        let thumb: UIImage?
        if copied.isVid {
            thumb = await videoThumbnail(url: copied.dest)
        } else {
            thumb = copied.thumb
        }
        return PreparedAttachmentFile(
            fileName: copied.name,
            fileURL: copied.dest,
            fileSize: copied.size,
            isImage: copied.isImg,
            isVideo: copied.isVid,
            thumbnail: thumb
        )
    }

    /// Computes UTF-16 start/end offsets for `@` and `$` references matching Lever Desktop's `prompt.ts`.
    static func resolveReferences(in text: String, references: [MessageReference]) -> [MessageReference] {
        guard !references.isEmpty else { return [] }
        let ns = text as NSString
        var out: [MessageReference] = []
        var searchLocation = 0
        for ref in references {
            let token = "\(ref.kind == "skill" ? "$" : "@")\(ref.name)"
            let remaining = NSRange(location: min(searchLocation, ns.length), length: max(0, ns.length - min(searchLocation, ns.length)))
            var found = ns.range(of: token, options: [], range: remaining)
            if found.location == NSNotFound {
                found = ns.range(of: token)
            }
            if found.location != NSNotFound {
                let start = found.location
                let end = found.location + found.length
                searchLocation = end
                out.append(MessageReference(
                    kind: ref.kind,
                    name: ref.name,
                    refId: ref.refId,
                    path: ref.path,
                    provider: ref.provider,
                    description: ref.description,
                    argumentHint: ref.argumentHint,
                    start: start,
                    end: end,
                    deviceId: ref.deviceId,
                    deviceName: ref.deviceName,
                    terminal: ref.terminal
                ))
            } else {
                out.append(ref)
            }
        }
        return out
    }
}

// MARK: - Background Tasks Whisper Strip & Detail Sheet (Liquid Glass)

struct BackgroundTasksBarView: View, Equatable {
    let run: ArchiveRecord
    let canStop: Bool
    let isStopping: Bool
    let onStop: () -> Void

    static func == (lhs: BackgroundTasksBarView, rhs: BackgroundTasksBarView) -> Bool {
        lhs.run.id == rhs.run.id
            && lhs.run.status == rhs.run.status
            && lhs.run.startedAt == rhs.run.startedAt
            && lhs.run.canFinishWaiting == rhs.run.canFinishWaiting
            && lhs.run.backgroundTasks == rhs.run.backgroundTasks
            && lhs.canStop == rhs.canStop
            && lhs.isStopping == rhs.isStopping
    }

    @State private var showDetailSheet = false

    private var activeTasks: [RunBackgroundTask] {
        run.activeBackgroundTasks
    }

    private var hasQuiet: Bool {
        activeTasks.contains(where: \.isQuiet)
    }

    private var earliestStartDate: Date? {
        var earliest: Date?
        for task in activeTasks {
            if let d = LeverDate.parse(task.startedAt) {
                if earliest == nil || d < earliest! {
                    earliest = d
                }
            }
        }
        if earliest != nil { return earliest }
        return LeverDate.parse(run.startedAt) ?? LeverDate.parse(run.createdAt)
    }

    private var summaryTitle: String {
        if activeTasks.count == 1, let only = activeTasks.first {
            let trimmed = only.title.trimmingCharacters(in: .whitespacesAndNewlines)
            if !trimmed.isEmpty { return trimmed }
        }
        return L("\(activeTasks.count) 个后台任务运行中", "\(activeTasks.count) background tasks running")
    }

    private func formatElapsed(now: Date) -> String {
        guard let start = earliestStartDate else { return "" }
        let totalSeconds = max(0, Int(now.timeIntervalSince(start)))
        let hours = totalSeconds / 3600
        let minutes = (totalSeconds % 3600) / 60
        let seconds = totalSeconds % 60
        if hours > 0 {
            return "\(hours)h \(minutes)m"
        }
        if minutes > 0 {
            return "\(minutes)m \(seconds)s"
        }
        return "\(seconds)s"
    }

    var body: some View {
        if !activeTasks.isEmpty {
            let strip = HStack(spacing: 8) {
                Button {
                    Haptics.light()
                    showDetailSheet = true
                } label: {
                    HStack(spacing: 8) {
                        Circle()
                            .fill(hasQuiet ? LeverTheme.approvalAmberDot : LeverTheme.runningEmerald)
                            .frame(width: 7, height: 7)

                        Text(summaryTitle)
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)

                        if hasQuiet {
                            Text(L("暂无新输出", "Quiet"))
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(LeverTheme.approvalAmber)
                                .lineLimit(1)
                                .fixedSize()
                        }

                        Spacer(minLength: 4)

                        TimelineView(.periodic(from: .now, by: 1.0)) { context in
                            let elapsed = formatElapsed(now: context.date)
                            if !elapsed.isEmpty {
                                Text(elapsed)
                                    .font(.system(size: 12, weight: .medium).monospacedDigit())
                                    .foregroundStyle(LeverTheme.inkTertiary)
                                    .fixedSize()
                            }
                        }

                        Image(systemName: "chevron.up")
                            .font(.system(size: 10, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkTertiary)
                    }
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)

                if canStop {
                    Button {
                        Haptics.medium()
                        onStop()
                    } label: {
                        HStack(spacing: 4) {
                            if isStopping {
                                ProgressView()
                                    .scaleEffect(0.58)
                                    .tint(LeverTheme.inkSecondary)
                            } else {
                                Image(systemName: "stop.fill")
                                    .font(.system(size: 8.5, weight: .bold))
                            }
                            Text(isStopping ? L("停止中", "Stopping") : L("停止", "Stop"))
                                .font(.system(size: 11.5, weight: .semibold))
                        }
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 9)
                        .padding(.vertical, 5)
                        .background(Capsule().fill(LeverTheme.surfaceInset))
                    }
                    .buttonStyle(.plain)
                    .disabled(isStopping)
                }
            }
            .padding(.horizontal, 13)
            .frame(height: 36)

            Group {
                if #available(iOS 26.0, *) {
                    let shape = RoundedRectangle(cornerRadius: 18, style: .continuous)
                    strip
                        .glassEffect(.regular, in: shape)
                        .overlay {
                            if hasQuiet {
                                shape.strokeBorder(LeverTheme.approvalAmber.opacity(0.30), lineWidth: 0.75)
                            }
                        }
                } else {
                    let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
                    strip
                        .background {
                            shape
                                .fill(LeverTheme.surfaceElevated.opacity(0.96))
                                .shadow(color: Color.black.opacity(0.12), radius: 10, x: 0, y: 4)
                        }
                        .overlay(
                            shape.strokeBorder(
                                hasQuiet ? LeverTheme.approvalAmber.opacity(0.32) : LeverTheme.hairlineStrong,
                                lineWidth: 0.5
                            )
                        )
                }
            }
            .padding(.horizontal, 12)
            .padding(.bottom, 6)
            .sheet(isPresented: $showDetailSheet) {
                BackgroundTasksDetailSheet(
                    run: run,
                    tasks: activeTasks,
                    canStop: canStop,
                    isStopping: isStopping,
                    onStop: {
                        showDetailSheet = false
                        onStop()
                    }
                )
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
            }
        }
    }
}

private struct BackgroundTasksDetailSheet: View {
    let run: ArchiveRecord
    let tasks: [RunBackgroundTask]
    let canStop: Bool
    let isStopping: Bool
    let onStop: () -> Void
    @Environment(\.dismiss) private var dismiss

    private func kindLabel(_ kind: String) -> String {
        switch kind {
        case "schedule": return L("定时", "Schedule")
        case "subagent": return L("子任务", "Subagent")
        default: return L("命令", "Command")
        }
    }

    private func quietDurationLabel(_ silentSince: String?, now: Date) -> String? {
        guard let d = LeverDate.parse(silentSince) else { return nil }
        let mins = max(1, Int(now.timeIntervalSince(d) / 60))
        return L("已静默 \(mins) 分钟", "Quiet for \(mins)m")
    }

    private func elapsedLabel(_ startedAt: String?, now: Date) -> String {
        guard let d = LeverDate.parse(startedAt) ?? LeverDate.parse(run.startedAt) else { return "" }
        let sec = max(0, Int(now.timeIntervalSince(d)))
        let h = sec / 3600
        let m = (sec % 3600) / 60
        let s = sec % 60
        if h > 0 { return "\(h)h \(m)m" }
        if m > 0 { return "\(m)m \(s)s" }
        return "\(s)s"
    }

    var body: some View {
        NavigationStack {
            ScrollView {
                TimelineView(.periodic(from: .now, by: 1.0)) { context in
                    VStack(alignment: .leading, spacing: 12) {
                        ForEach(tasks) { task in
                            VStack(alignment: .leading, spacing: 8) {
                                HStack(spacing: 7) {
                                    Circle()
                                        .fill(task.isQuiet ? LeverTheme.approvalAmberDot : LeverTheme.runningEmerald)
                                        .frame(width: 7, height: 7)
                                    Text(task.title)
                                        .font(.system(size: 14, weight: .semibold))
                                        .foregroundStyle(LeverTheme.inkPrimary)
                                        .lineLimit(2)
                                    Spacer(minLength: 4)
                                    Text(kindLabel(task.kind))
                                        .font(.system(size: 11, weight: .medium))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .padding(.horizontal, 7)
                                        .padding(.vertical, 2)
                                        .background(Capsule().fill(LeverTheme.surfaceInset))
                                }

                                HStack(spacing: 8) {
                                    let elapsed = elapsedLabel(task.startedAt, now: context.date)
                                    if !elapsed.isEmpty {
                                        Text(elapsed)
                                            .font(.system(size: 12).monospacedDigit())
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                    if task.isQuiet {
                                        Text(quietDurationLabel(task.silentSince, now: context.date) ?? L("暂无新输出", "No recent output"))
                                            .font(.system(size: 12, weight: .medium))
                                            .foregroundStyle(LeverTheme.approvalAmber)
                                    } else if task.autoCallback != false {
                                        Text(L("完成后自动汇总", "Auto-resumes when done"))
                                            .font(.system(size: 12))
                                            .foregroundStyle(LeverTheme.inkTertiary)
                                    }
                                }

                                if let cmd = task.command?.trimmingCharacters(in: .whitespacesAndNewlines), !cmd.isEmpty {
                                    Text(cmd)
                                        .font(.system(size: 11.5, design: .monospaced))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                        .lineLimit(3)
                                        .frame(maxWidth: .infinity, alignment: .leading)
                                        .padding(.horizontal, 9)
                                        .padding(.vertical, 6)
                                        .background(LeverTheme.surfaceInset)
                                        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                                }

                                if let target = task.redirectTarget?.trimmingCharacters(in: .whitespacesAndNewlines), !target.isEmpty {
                                    HStack(spacing: 5) {
                                        Image(systemName: "doc.text")
                                            .font(.system(size: 11))
                                        Text(L("输出重定向至 \(target)", "Output redirected to \(target)"))
                                            .font(.system(size: 11.5))
                                            .lineLimit(2)
                                    }
                                    .foregroundStyle(LeverTheme.inkSecondary)
                                }

                                if let preview = task.outputPreview?.trimmingCharacters(in: .whitespacesAndNewlines), !preview.isEmpty {
                                    ScrollView(.vertical) {
                                        Text(preview)
                                            .font(.system(size: 11.5, design: .monospaced))
                                            .foregroundStyle(LeverTheme.inkPrimary)
                                            .textSelection(.enabled)
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                    }
                                    .frame(maxHeight: 160)
                                    .padding(10)
                                    .background(LeverTheme.surfaceInset)
                                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                                } else if task.isQuiet {
                                    Text(L("该任务当前暂无新终端输出，仍在后台继续运行中。你也可以随时手动停止等待。", "No new terminal output yet; task is still running in the background. You can stop waiting at any time."))
                                        .font(.system(size: 12))
                                        .foregroundStyle(LeverTheme.inkSecondary)
                                }
                            }
                            .padding(12)
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .background(LeverTheme.surfaceElevated)
                            .clipShape(RoundedRectangle(cornerRadius: 14, style: .continuous))
                            .overlay(
                                RoundedRectangle(cornerRadius: 14, style: .continuous)
                                    .strokeBorder(LeverTheme.hairline, lineWidth: 0.5)
                            )
                        }

                        Text(L("后台任务完成后本轮会自动继续并汇总结果；如果提前停止，本轮会结束等待且不再自动回调。", "This turn will automatically resume and summarize once background tasks finish. Stopping ends waiting and disables automatic callback."))
                            .font(.system(size: 12))
                            .foregroundStyle(LeverTheme.inkTertiary)
                            .padding(.horizontal, 4)
                    }
                    .padding(16)
                }
            }
            .navigationTitle(L("后台任务", "Background Tasks"))
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                if canStop {
                    ToolbarItem(placement: .topBarLeading) {
                        Button(role: .destructive) {
                            onStop()
                        } label: {
                            Text(isStopping ? L("停止中", "Stopping") : L("停止等待", "Stop Waiting"))
                                .font(.system(size: 14, weight: .semibold))
                        }
                        .disabled(isStopping)
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button(L("完成", "Done")) {
                        dismiss()
                    }
                    .font(.system(size: 14, weight: .semibold))
                }
            }
        }
    }
}
