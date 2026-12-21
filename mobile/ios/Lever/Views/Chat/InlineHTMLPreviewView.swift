import os
import SwiftUI
import Textual
import UIKit
import WebKit

// MARK: - Inline HTML Preview Model & Link Extractor

struct InlineHTMLPreviewLink: Equatable, Hashable, Identifiable, Sendable {
    let label: String
    let rawURL: String
    let target: ChatFileLinkTarget

    var id: String { identityKey }

    static func displayTitle(for path: String, fallback: String = "") -> String {
        let normalized = path.replacingOccurrences(of: "\\", with: "/")
        let segments = normalized
            .split(separator: "/", omittingEmptySubsequences: true)
            .map(String.init)
        guard let base = segments.last, !base.isEmpty else { return fallback }
        let lower = base.lowercased()
        if (lower == "index.html" || lower == "index.htm"), segments.count >= 2 {
            let parent = segments[segments.count - 2]
            let isDrive = parent.count == 2 && parent.last == ":" && parent.first?.isLetter == true
            if parent != "." && parent != ".." && !isDrive {
                return "\(parent)/\(base)"
            }
        }
        return base
    }

    var title: String {
        Self.displayTitle(for: target.path, fallback: label)
    }

    var hasFragment: Bool {
        !target.fragment.isEmpty
    }

    /// Stable key for matching taps inside a Markdown block to its inline preview.
    var identityKey: String {
        "\(target.path)\(target.fragment)"
    }

    /// Builds a valid URL that `ChatLinkHandlingModifier` can resolve into Workspace Files.
    var openableURL: URL? {
        let trimmed = rawURL.trimmingCharacters(in: .whitespacesAndNewlines)
        if let direct = URL(string: trimmed),
           case .file = ChatLinkResolver.classify(direct) {
            return direct
        }
        if let encoded = trimmed.addingPercentEncoding(withAllowedCharacters: .urlFragmentAllowed),
           let parsed = URL(string: encoded),
           case .file = ChatLinkResolver.classify(parsed) {
            return parsed
        }
        if target.path.hasPrefix("/") {
            return URL(fileURLWithPath: target.path)
        }
        return nil
    }
}

enum InlineHTMLLinkExtractor {
    private struct ParsedLink {
        let label: String
        let rawURL: String
        let nextIndex: Int
    }

    /// Extracts all local `.html` / `.htm` file links (excluding line references, images,
    /// and inline code spans) in appearance order.
    static func extractLinks(in source: String) -> [InlineHTMLPreviewLink] {
        guard source.range(of: ".htm", options: .caseInsensitive) != nil else {
            return []
        }
        let chars = Array(source)
        let n = chars.count
        var i = 0
        var seen = Set<String>()
        var results: [InlineHTMLPreviewLink] = []

        while i < n {
            // Skip escaped characters
            if chars[i] == "\\", i + 1 < n {
                i += 2
                continue
            }
            // Skip inline code spans (`...`)
            if chars[i] == "`" {
                var runEnd = i
                while runEnd < n && chars[runEnd] == "`" { runEnd += 1 }
                let tickCount = runEnd - i
                if let closeEnd = findClosingBackticks(chars, from: runEnd, count: tickCount) {
                    i = closeEnd
                    continue
                }
                i = runEnd
                continue
            }
            // Skip Markdown images (![alt](url))
            if chars[i] == "!", i + 1 < n, chars[i + 1] == "[" {
                if let parsed = parseMarkdownLink(chars, from: i + 1) {
                    i = parsed.nextIndex
                    continue
                }
                i += 2
                continue
            }
            if chars[i] == "[", let parsed = parseMarkdownLink(chars, from: i) {
                if let link = makeLocalHTMLLink(label: parsed.label, rawURL: parsed.rawURL),
                   seen.insert(link.identityKey).inserted {
                    results.append(link)
                }
                i = parsed.nextIndex
                continue
            }
            i += 1
        }
        return results
    }

    /// Returns the local HTML link if the entire trimmed text consists solely of a single
    /// local HTML link (optionally wrapped in emphasis/strong/strikethrough delimiters).
    static func standaloneLink(in rawText: String) -> InlineHTMLPreviewLink? {
        guard rawText.range(of: ".htm", options: .caseInsensitive) != nil else {
            return nil
        }
        var current = rawText.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !current.isEmpty else { return nil }

        // Repeatedly peel balanced inline formatting wrappers (**...**, __...__, ~~...~~, *...*, _..._).
        var changed = true
        while changed {
            changed = false
            for wrapper in ["**", "__", "~~", "*", "_"] {
                if current.count > wrapper.count * 2,
                   current.hasPrefix(wrapper),
                   current.hasSuffix(wrapper) {
                    let inner = String(current.dropFirst(wrapper.count).dropLast(wrapper.count))
                        .trimmingCharacters(in: .whitespacesAndNewlines)
                    if !inner.isEmpty {
                        current = inner
                        changed = true
                        break
                    }
                }
            }
        }

        let chars = Array(current)
        guard chars.first == "[",
              let parsed = parseMarkdownLink(chars, from: 0),
              parsed.nextIndex == chars.count else {
            return nil
        }
        return makeLocalHTMLLink(label: parsed.label, rawURL: parsed.rawURL)
    }

    /// Parses a Markdown list item prefix (`- `, `* `, `+ `, `1. `, `1) `) with leading spaces.
    static func parseListItemPrefix(_ line: String) -> (indentSpaces: Int, marker: String, content: String)? {
        let chars = Array(line)
        let n = chars.count
        var i = 0
        var spaces = 0
        while i < n && (chars[i] == " " || chars[i] == "\t") {
            spaces += chars[i] == "\t" ? 4 : 1
            i += 1
        }
        guard i < n else { return nil }

        // Unordered list marker: -, *, + followed by space/tab
        if (chars[i] == "-" || chars[i] == "*" || chars[i] == "+"),
           i + 1 < n, (chars[i + 1] == " " || chars[i + 1] == "\t") {
            var contentStart = i + 1
            while contentStart < n && (chars[contentStart] == " " || chars[contentStart] == "\t") {
                contentStart += 1
            }
            let content = String(chars[contentStart..<n])
            return (spaces, "•", content)
        }

        // Ordered list marker: digits + '.' or ')' followed by space/tab
        var digitEnd = i
        while digitEnd < n && chars[digitEnd].isASCII && chars[digitEnd].isNumber {
            digitEnd += 1
        }
        let digitCount = digitEnd - i
        if digitCount > 0, digitCount <= 9, digitEnd + 1 < n,
           (chars[digitEnd] == "." || chars[digitEnd] == ")"),
           (chars[digitEnd + 1] == " " || chars[digitEnd + 1] == "\t") {
            let marker = String(chars[i...digitEnd])
            var contentStart = digitEnd + 1
            while contentStart < n && (chars[contentStart] == " " || chars[contentStart] == "\t") {
                contentStart += 1
            }
            let content = String(chars[contentStart..<n])
            return (spaces, marker, content)
        }

        return nil
    }

    private static func makeLocalHTMLLink(label: String, rawURL: String) -> InlineHTMLPreviewLink? {
        guard case .file(let target) = ChatLinkResolver.classify(raw: rawURL),
              target.isHTML,
              target.line == nil,
              !target.isExplicitDirectory else {
            return nil
        }
        let display = cleanLabel(label)
        let fallback = (target.path as NSString).lastPathComponent
        return InlineHTMLPreviewLink(
            label: display.isEmpty ? fallback : display,
            rawURL: rawURL,
            target: target
        )
    }

    private static func cleanLabel(_ raw: String) -> String {
        var text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.count >= 2, text.hasPrefix("`"), text.hasSuffix("`") {
            text = String(text.dropFirst().dropLast())
        }
        return text.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private static func findClosingBackticks(_ chars: [Character], from start: Int, count: Int) -> Int? {
        let n = chars.count
        var i = start
        while i < n {
            if chars[i] != "`" {
                i += 1
                continue
            }
            var end = i
            while end < n && chars[end] == "`" { end += 1 }
            if end - i == count {
                return end
            }
            i = end
        }
        return nil
    }

    private static func parseMarkdownLink(_ chars: [Character], from start: Int) -> ParsedLink? {
        let n = chars.count
        guard start < n, chars[start] == "[" else { return nil }

        var i = start + 1
        var bracketDepth = 1
        while i < n && bracketDepth > 0 {
            let ch = chars[i]
            if ch == "\\", i + 1 < n {
                i += 2
                continue
            }
            if ch == "`" {
                var runEnd = i
                while runEnd < n && chars[runEnd] == "`" { runEnd += 1 }
                if let closeEnd = findClosingBackticks(chars, from: runEnd, count: runEnd - i) {
                    i = closeEnd
                    continue
                }
                i = runEnd
                continue
            }
            if ch == "[" {
                bracketDepth += 1
            } else if ch == "]" {
                bracketDepth -= 1
                if bracketDepth == 0 { break }
            }
            i += 1
        }
        guard bracketDepth == 0, i + 1 < n, chars[i + 1] == "(" else {
            return nil
        }
        let label = String(chars[(start + 1)..<i])

        // Parse destination inside (...)
        var p = i + 2
        while p < n && (chars[p] == " " || chars[p] == "\t") { p += 1 }
        guard p < n else { return nil }

        let destination: String
        if chars[p] == "<" {
            p += 1
            let destStart = p
            while p < n && chars[p] != ">" && chars[p] != "\n" {
                if chars[p] == "\\", p + 1 < n {
                    p += 2
                    continue
                }
                p += 1
            }
            guard p < n, chars[p] == ">" else { return nil }
            destination = String(chars[destStart..<p])
            p += 1
            guard let closeParen = scanPastOptionalTitleToCloseParen(chars, from: p) else {
                return nil
            }
            return ParsedLink(label: label, rawURL: destination, nextIndex: closeParen + 1)
        } else {
            let destStart = p
            var parenDepth = 0
            while p < n {
                let ch = chars[p]
                if ch == "\\", p + 1 < n {
                    p += 2
                    continue
                }
                if ch == "(" {
                    parenDepth += 1
                    p += 1
                    continue
                }
                if ch == ")" {
                    if parenDepth == 0 { break }
                    parenDepth -= 1
                    p += 1
                    continue
                }
                if ch == " " || ch == "\t" || ch == "\n" {
                    break
                }
                p += 1
            }
            destination = String(chars[destStart..<p])
            guard !destination.isEmpty else { return nil }
            if p < n && chars[p] == ")" {
                return ParsedLink(label: label, rawURL: destination, nextIndex: p + 1)
            }
            guard let closeParen = scanPastOptionalTitleToCloseParen(chars, from: p) else {
                return nil
            }
            return ParsedLink(label: label, rawURL: destination, nextIndex: closeParen + 1)
        }
    }

    private static func scanPastOptionalTitleToCloseParen(_ chars: [Character], from start: Int) -> Int? {
        let n = chars.count
        var p = start
        while p < n && (chars[p] == " " || chars[p] == "\t") { p += 1 }
        guard p < n else { return nil }
        if chars[p] == ")" { return p }
        let quote = chars[p]
        guard quote == "\"" || quote == "'" || quote == "(" else { return nil }
        let closer: Character = quote == "(" ? ")" : quote
        p += 1
        while p < n && chars[p] != closer {
            if chars[p] == "\\", p + 1 < n {
                p += 2
                continue
            }
            p += 1
        }
        guard p < n, chars[p] == closer else { return nil }
        p += 1
        while p < n && (chars[p] == " " || chars[p] == "\t") { p += 1 }
        guard p < n, chars[p] == ")" else { return nil }
        return p
    }
}

// MARK: - Bounded In-Memory HTML Preview Cache

enum HTMLPreviewSourceKind: Equatable, Hashable, Sendable {
    case run
    case workspace(rootId: String)
    case host
}

struct InlineHTMLPreviewDocument: Equatable, Sendable {
    let html: String
    let sourceKind: HTMLPreviewSourceKind
}

final class InlineHTMLPreviewCache: @unchecked Sendable {
    static let shared = InlineHTMLPreviewCache()
    private static let maxPreviewBytes = 2 * 1024 * 1024

    private struct Entry {
        let document: InlineHTMLPreviewDocument
        let cost: Int
        var order: Int
    }

    private struct State {
        var entries: [String: Entry] = [:]
        var totalCost = 0
        var counter = 0
    }

    private let state = OSAllocatedUnfairLock(initialState: State())
    private let countLimit = 24
    private let costLimit = 6 * 1024 * 1024
    private var memoryObserver: NSObjectProtocol?

    private init() {
        memoryObserver = NotificationCenter.default.addObserver(
            forName: UIApplication.didReceiveMemoryWarningNotification,
            object: nil,
            queue: nil
        ) { [weak self] _ in
            self?.clear()
        }
    }

    func clear() {
        state.withLock { st in
            st.entries.removeAll(keepingCapacity: false)
            st.totalCost = 0
        }
    }

    func cachedDocument(for key: String) -> InlineHTMLPreviewDocument? {
        state.withLock { st in
            guard var entry = st.entries[key] else { return nil }
            st.counter += 1
            entry.order = st.counter
            st.entries[key] = entry
            return entry.document
        }
    }

    func cached(for key: String) -> String? {
        cachedDocument(for: key)?.html
    }

    private func store(_ document: InlineHTMLPreviewDocument, for key: String) {
        let cost = max(64, document.html.utf8.count)
        state.withLock { st in
            if let existing = st.entries[key] {
                st.totalCost -= existing.cost
            }
            st.counter += 1
            st.entries[key] = Entry(document: document, cost: cost, order: st.counter)
            st.totalCost += cost
            while st.entries.count > countLimit || (st.totalCost > costLimit && st.entries.count > 1) {
                guard let victim = st.entries.min(by: { $0.value.order < $1.value.order })?.key,
                      let removed = st.entries.removeValue(forKey: victim) else {
                    break
                }
                st.totalCost -= removed.cost
            }
        }
    }

    func cacheKey(device: String, runId: String?, path: String) -> String {
        "\(device)|\(runId ?? "")|\(path)"
    }

    func fetch(
        media: MarkdownMediaLoader,
        target: ChatFileLinkTarget,
        forceReload: Bool
    ) async throws -> String {
        try await fetchDocument(media: media, target: target, forceReload: forceReload).html
    }

    func fetchDocument(
        media: MarkdownMediaLoader,
        target: ChatFileLinkTarget,
        forceReload: Bool
    ) async throws -> InlineHTMLPreviewDocument {
        guard media.canAccessWorkspace, let device = media.device, !device.isEmpty else {
            throw NSError(
                domain: "LeverHTMLPreview",
                code: 1,
                userInfo: [NSLocalizedDescriptionKey: L("当前设备离线或未开启工作区读取权限", "Device is offline or workspace read permission is not granted")]
            )
        }
        let key = cacheKey(device: device, runId: media.runId, path: target.path)
        if !forceReload, let hit = cachedDocument(for: key) {
            return hit
        }

        var lastError: Error?

        // 1. Prefer run-scoped HTML preview endpoint (resolves relative & workspace paths on Desktop).
        if let runId = media.runId, !runId.isEmpty {
            let previewPath = WorkspaceAPI.runPreviewBinaryPath(
                device: device,
                runId: runId,
                kind: "html",
                path: target.path
            )
            if !previewPath.isEmpty {
                do {
                    let (data, _) = try await LeverBridge.shared.fetchBinaryWithContentType(previewPath)
                    let doc = InlineHTMLPreviewDocument(html: try decodeHTML(data), sourceKind: .run)
                    store(doc, for: key)
                    return doc
                } catch {
                    lastError = error
                }
            }
        }

        // 2. Fallback to direct workspace file fetch (handles cases without runId or stale roots).
        if let agentId = media.agentId, !agentId.isEmpty {
            var resolved = ChatLinkResolver.resolveWorkspaceTarget(
                target,
                roots: media.roots,
                primaryRootId: media.primaryRootId
            )
            if resolved == nil,
               let fetched = try? await WorkspaceAPI.fetchRoots(device: device, agent: agentId) {
                resolved = ChatLinkResolver.resolveWorkspaceTarget(
                    target,
                    roots: fetched.roots,
                    primaryRootId: fetched.primaryRootId
                )
            }
            if let resolved, !resolved.isDirectory {
                let rawPath = WorkspaceAPI.rawFileBinaryPath(
                    device: device,
                    agent: agentId,
                    rootId: resolved.root.id,
                    path: resolved.path
                )
                let (data, _) = try await LeverBridge.shared.fetchBinaryWithContentType(rawPath)
                let doc = InlineHTMLPreviewDocument(
                    html: try decodeHTML(data),
                    sourceKind: .workspace(rootId: resolved.root.id)
                )
                store(doc, for: key)
                return doc
            }
        }

        // 3. Fallback to read-only peer host file fetch for HTML files outside the workspace.
        if let hostPath = ChatLinkResolver.resolveHostTarget(target) {
            let rawPath = WorkspaceAPI.rawHostFileBinaryPath(device: device, path: hostPath)
            if !rawPath.isEmpty {
                do {
                    let (data, _) = try await LeverBridge.shared.fetchBinaryWithContentType(rawPath)
                    let doc = InlineHTMLPreviewDocument(html: try decodeHTML(data), sourceKind: .host)
                    store(doc, for: key)
                    return doc
                } catch {
                    lastError = error
                }
            }
        }

        throw lastError ?? NSError(
            domain: "LeverHTMLPreview",
            code: 404,
            userInfo: [NSLocalizedDescriptionKey: L("HTML 文件不存在，或暂不支持远程读取", "HTML file does not exist or cannot be read remotely")]
        )
    }

    private func decodeHTML(_ data: Data) throws -> String {
        guard data.count <= Self.maxPreviewBytes else {
            throw NSError(
                domain: "LeverHTMLPreview",
                code: 413,
                userInfo: [NSLocalizedDescriptionKey: L("HTML 文件超过 2 MB，请在文件中查看", "HTML file exceeds 2 MB. Open it in Files instead.")]
            )
        }
        return String(data: data, encoding: .utf8) ?? String(decoding: data, as: UTF8.self)
    }
}

// MARK: - Viewport Adaptation, Zoom Controller & Temp Export

enum HTMLPreviewViewportMode: Equatable, Hashable, Sendable {
    case mobile
    case desktop(width: Int)

    static let defaultDesktopWidth = 1280
    static let desktopWidthPresets = [1024, 1280, 1440]
    static let minDesktopWidth = 640
    static let maxAutoDesktopWidth = 1920

    var isDesktop: Bool {
        if case .desktop = self { return true }
        return false
    }

    var desktopWidth: Int {
        if case .desktop(let width) = self { return Self.clampedDesktopWidth(width) }
        return Self.defaultDesktopWidth
    }

    var shortLabel: String {
        switch self {
        case .mobile: return L("手机", "Mobile")
        case .desktop: return L("桌面", "Desktop")
        }
    }

    var detailLabel: String {
        switch self {
        case .mobile: return L("手机视图", "Mobile View")
        case .desktop(let width): return L("桌面 \(Self.clampedDesktopWidth(width)) px", "Desktop \(Self.clampedDesktopWidth(width)) px")
        }
    }

    static func clampedDesktopWidth(_ raw: Int) -> Int {
        min(max(raw, minDesktopWidth), maxAutoDesktopWidth)
    }

    static func snappedDesktopWidth(_ measured: Int) -> Int {
        let clamped = clampedDesktopWidth(measured)
        if clamped <= 1280 { return 1280 }
        if clamped <= 1440 { return 1440 }
        let rounded = ((clamped + 63) / 64) * 64
        return min(rounded, maxAutoDesktopWidth)
    }
}

struct HTMLPreviewViewportState: Equatable, Sendable {
    var userMode: HTMLPreviewViewportMode? = nil
    var userPinnedWidth: Bool = false
    var lastDesktopWidth: Int = HTMLPreviewViewportMode.defaultDesktopWidth
    var runtimeDesktopWidth: Int? = nil

    var isAutoMode: Bool {
        userMode == nil
    }

    var canAutoExpandDesktopWidth: Bool {
        !userPinnedWidth
    }

    func resolvedMode(for html: String) -> HTMLPreviewViewportMode {
        if let userMode {
            switch userMode {
            case .mobile:
                return .mobile
            case .desktop(let width):
                if !userPinnedWidth, let expanded = runtimeDesktopWidth, expanded > width {
                    return .desktop(width: HTMLPreviewViewportMode.clampedDesktopWidth(expanded))
                }
                return .desktop(width: HTMLPreviewViewportMode.clampedDesktopWidth(width))
            }
        }
        if let detected = runtimeDesktopWidth {
            return .desktop(width: HTMLPreviewViewportMode.clampedDesktopWidth(detected))
        }
        return HTMLPreviewViewportAnalyzer.suggestedMode(for: html)
    }

    mutating func toggleMode(for html: String) {
        let current = resolvedMode(for: html)
        userPinnedWidth = false
        if current.isDesktop {
            userMode = .mobile
        } else {
            userMode = .desktop(width: lastDesktopWidth)
        }
    }

    mutating func selectAuto() {
        userMode = nil
        userPinnedWidth = false
        runtimeDesktopWidth = nil
    }

    mutating func selectMobile() {
        userMode = .mobile
        userPinnedWidth = false
    }

    mutating func selectDesktop(width: Int, pinned: Bool = true) {
        let clamped = HTMLPreviewViewportMode.clampedDesktopWidth(width)
        lastDesktopWidth = clamped
        userMode = .desktop(width: clamped)
        userPinnedWidth = pinned
    }

    mutating func recordRuntimeDesktopWidth(_ width: Int) {
        let snapped = HTMLPreviewViewportMode.snappedDesktopWidth(width)
        if let existing = runtimeDesktopWidth, existing >= snapped {
            return
        }
        runtimeDesktopWidth = snapped
    }

    mutating func resetForReload() {
        runtimeDesktopWidth = nil
    }

    mutating func resetForNewDocument() {
        userMode = nil
        userPinnedWidth = false
        runtimeDesktopWidth = nil
    }
}

enum HTMLPreviewViewportAnalyzer {
    private static let maxStaticScanBytes = 256 * 1024
    private static let suggestionCache: NSCache<NSString, NSNumber> = {
        let c = NSCache<NSString, NSNumber>()
        c.countLimit = 64
        return c
    }()

    private static func cacheKey(for raw: String) -> NSString {
        var hash: UInt64 = 14_695_981_039_346_656_037
        let utf8 = raw.utf8
        let limit = min(utf8.count, maxStaticScanBytes)
        var i = 0
        for b in utf8 {
            if i >= limit { break }
            hash ^= UInt64(b)
            hash &*= 1_099_511_628_211
            i += 1
        }
        return "\(utf8.count)|\(hash)" as NSString
    }
    private static let metaTagRegex = try! NSRegularExpression(
        pattern: #"<meta\b[^>]*>"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let viewportNameRegex = try! NSRegularExpression(
        pattern: #"\bname\s*=\s*(?:"viewport"|'viewport'|viewport(?=[\s/>]))"#,
        options: [.caseInsensitive]
    )
    private static let contentAttrRegex = try! NSRegularExpression(
        pattern: #"\bcontent\s*=\s*(?:"([^"]*)"|'([^']*)')"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let numericWidthRegex = try! NSRegularExpression(
        pattern: #"\bwidth\s*=\s*(\d{3,4})\b"#,
        options: [.caseInsensitive]
    )
    private static let styleBlockRegex = try! NSRegularExpression(
        pattern: #"<style\b[^>]*>(.*?)</style>"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let headCloseRegex = try! NSRegularExpression(
        pattern: #"</head\s*>"#,
        options: [.caseInsensitive]
    )
    private static let mediaWidthRegex = try! NSRegularExpression(
        pattern: #"@media[^{]*?(?:(?:max|min)-width\s*:\s*(\d+)px|width\s*[<>]=?\s*(\d+)px)"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let bodyOverflowHiddenRegex = try! NSRegularExpression(
        pattern: #"(?:^|[,}\s])(?:html|body)(?:\s*,\s*(?:html|body))*\s*\{[^}]*overflow(?:-x)?\s*:\s*hidden"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let bodyHeightLockedRegex = try! NSRegularExpression(
        pattern: #"(?:^|[,}\s])(?:html|body)(?:\s*,\s*(?:html|body))*\s*\{[^}]*height\s*:\s*100(?:%|vh|dvh|svh)"#,
        options: [.caseInsensitive, .dotMatchesLineSeparators]
    )
    private static let minWidthPxRegex = try! NSRegularExpression(
        pattern: #"\bmin-width\s*:\s*(\d{3,4})px"#,
        options: [.caseInsensitive]
    )
    private static let fixedWidthPxRegex = try! NSRegularExpression(
        pattern: #"(?<![a-zA-Z-])width\s*:\s*(\d{3,4})px"#,
        options: [.caseInsensitive]
    )
    private static let maxWidthPxRegex = try! NSRegularExpression(
        pattern: #"\bmax-width\s*:\s*(\d{3,4})px"#,
        options: [.caseInsensitive]
    )

    /// Fast static heuristic predicting whether an HTML document is a desktop-first prototype
    /// so wide mockups open in desktop fit-to-width mode on frame 1 without a double-load flash.
    static func suggestedMode(for raw: String) -> HTMLPreviewViewportMode {
        let key = cacheKey(for: raw)
        if let hit = suggestionCache.object(forKey: key)?.intValue {
            return hit > 0 ? .desktop(width: hit) : .mobile
        }
        let computed = computeSuggestedMode(for: raw)
        switch computed {
        case .mobile:
            suggestionCache.setObject(NSNumber(value: 0), forKey: key)
        case .desktop(let width):
            suggestionCache.setObject(NSNumber(value: width), forKey: key)
        }
        return computed
    }

    private static func computeSuggestedMode(for raw: String) -> HTMLPreviewViewportMode {
        let headSlice = headScanSlice(in: raw)
        let nsHead = headSlice as NSString
        let headRange = NSRange(location: 0, length: nsHead.length)
        for match in metaTagRegex.matches(in: headSlice, range: headRange) {
            let tag = nsHead.substring(with: match.range)
            let tagRange = NSRange(location: 0, length: (tag as NSString).length)
            guard viewportNameRegex.firstMatch(in: tag, range: tagRange) != nil,
                  let contentMatch = contentAttrRegex.firstMatch(in: tag, range: tagRange) else {
                continue
            }
            let contentRange = contentMatch.range(at: 1).location != NSNotFound
                ? contentMatch.range(at: 1)
                : contentMatch.range(at: 2)
            guard contentRange.location != NSNotFound else { continue }
            let content = (tag as NSString).substring(with: contentRange)
            if let widthMatch = numericWidthRegex.firstMatch(
                in: content,
                range: NSRange(location: 0, length: (content as NSString).length)
            ),
               let value = Int((content as NSString).substring(with: widthMatch.range(at: 1))),
               value >= 600 {
                return .desktop(width: min(max(value, 960), HTMLPreviewViewportMode.maxAutoDesktopWidth))
            }
        }

        let scanSource: String
        if raw.utf8.count > maxStaticScanBytes {
            scanSource = String(raw.prefix(maxStaticScanBytes))
        } else {
            scanSource = raw
        }
        let nsSource = scanSource as NSString
        let sourceRange = NSRange(location: 0, length: nsSource.length)
        let styleMatches = styleBlockRegex.matches(in: scanSource, range: sourceRange)
        guard !styleMatches.isEmpty else { return .mobile }

        var styles = ""
        styles.reserveCapacity(8192)
        for m in styleMatches {
            let r = m.range(at: 1)
            if r.location != NSNotFound {
                styles.append(nsSource.substring(with: r))
                styles.append("\n")
            }
        }
        let nsStyles = styles as NSString
        let styleRange = NSRange(location: 0, length: nsStyles.length)

        var hasAnyBreakpoint = false
        var hasMobileBreakpoint = false
        for m in mediaWidthRegex.matches(in: styles, range: styleRange) {
            let r = m.range(at: 1).location != NSNotFound ? m.range(at: 1) : m.range(at: 2)
            if r.location != NSNotFound, let px = Int(nsStyles.substring(with: r)) {
                hasAnyBreakpoint = true
                if px <= 640 {
                    hasMobileBreakpoint = true
                    break
                }
            }
        }
        if hasMobileBreakpoint {
            return .mobile
        }
        let hasDesktopOnlyBreakpoint = hasAnyBreakpoint

        let bodyOverflowHidden = bodyOverflowHiddenRegex.firstMatch(in: styles, range: styleRange) != nil
        let bodyHeightLocked = bodyHeightLockedRegex.firstMatch(in: styles, range: styleRange) != nil

        var maxWideMinWidth = 0
        for m in minWidthPxRegex.matches(in: styles, range: styleRange) {
            if let px = Int(nsStyles.substring(with: m.range(at: 1))), px >= 680, px > maxWideMinWidth {
                maxWideMinWidth = px
            }
        }

        var maxFixedWidth = 0
        var hasFixedSidebar = false
        for m in fixedWidthPxRegex.matches(in: styles, range: styleRange) {
            if let px = Int(nsStyles.substring(with: m.range(at: 1))) {
                if px >= 760, px > maxFixedWidth {
                    maxFixedWidth = px
                }
                if px >= 160 && px <= 420 {
                    hasFixedSidebar = true
                }
            }
        }

        if bodyOverflowHidden && bodyHeightLocked &&
            (hasDesktopOnlyBreakpoint || maxWideMinWidth > 0 || maxFixedWidth > 0 || hasFixedSidebar) {
            let target = max(HTMLPreviewViewportMode.defaultDesktopWidth, max(maxWideMinWidth, maxFixedWidth))
            return .desktop(width: HTMLPreviewViewportMode.snappedDesktopWidth(target))
        }
        if maxWideMinWidth > 0 {
            return .desktop(width: HTMLPreviewViewportMode.snappedDesktopWidth(maxWideMinWidth))
        }
        if maxFixedWidth > 0 {
            return .desktop(width: HTMLPreviewViewportMode.snappedDesktopWidth(maxFixedWidth))
        }
        if hasDesktopOnlyBreakpoint {
            for m in maxWidthPxRegex.matches(in: styles, range: styleRange) {
                if let px = Int(nsStyles.substring(with: m.range(at: 1))), px >= 900 {
                    return .desktop(width: HTMLPreviewViewportMode.defaultDesktopWidth)
                }
            }
        }
        return .mobile
    }

    /// Removes existing `<meta name="viewport">` tags inside `<head>` (or leading document bytes)
    /// without touching `<script>` template strings further down in the body.
    static func strippingViewportMetas(in raw: String) -> String {
        let headEndOffset = headBoundaryUTF16Offset(in: raw)
        let nsRaw = raw as NSString
        let searchRange = NSRange(location: 0, length: headEndOffset)
        let matches = metaTagRegex.matches(in: raw, range: searchRange)
        guard !matches.isEmpty else { return raw }

        var viewportRanges: [NSRange] = []
        for match in matches {
            let tag = nsRaw.substring(with: match.range)
            let tagRange = NSRange(location: 0, length: (tag as NSString).length)
            if viewportNameRegex.firstMatch(in: tag, range: tagRange) != nil {
                viewportRanges.append(match.range)
            }
        }
        guard !viewportRanges.isEmpty else { return raw }

        let mutable = NSMutableString(string: raw)
        for range in viewportRanges.reversed() {
            mutable.deleteCharacters(in: range)
        }
        return mutable as String
    }

    private static func headBoundaryUTF16Offset(in raw: String) -> Int {
        let nsRaw = raw as NSString
        let limit = min(nsRaw.length, 32_768)
        let searchRange = NSRange(location: 0, length: limit)
        if let close = headCloseRegex.firstMatch(in: raw, range: searchRange) {
            return close.range.location
        }
        return min(nsRaw.length, 16_384)
    }

    private static func headScanSlice(in raw: String) -> String {
        let nsRaw = raw as NSString
        let end = headBoundaryUTF16Offset(in: raw)
        return nsRaw.substring(to: end)
    }
}

@MainActor
@Observable
final class HTMLPreviewZoomController {
    private(set) var isZoomedIn = false
    @ObservationIgnored weak var webView: WKWebView?
    @ObservationIgnored private var activeMode: HTMLPreviewViewportMode = .mobile

    func attach(_ webView: WKWebView, mode: HTMLPreviewViewportMode) {
        self.webView = webView
        self.activeMode = mode
        syncState()
    }

    func detach(_ webView: WKWebView) {
        if self.webView === webView {
            self.webView = nil
            if isZoomedIn { isZoomedIn = false }
        }
    }

    func updateMode(_ mode: HTMLPreviewViewportMode) {
        activeMode = mode
        syncState()
    }

    func fitScale(for webView: WKWebView) -> CGFloat {
        let sv = webView.scrollView
        let viewW = webView.bounds.width
        if case .desktop(let targetW) = activeMode, viewW > 0, targetW > 0 {
            let expected = viewW / CGFloat(targetW)
            let minScale = sv.minimumZoomScale
            if minScale > 0 && minScale <= expected * 1.15 {
                return minScale
            }
            return max(0.1, min(1.0, expected))
        }
        return max(sv.minimumZoomScale, 0.1)
    }

    func syncState() {
        guard let webView else {
            if isZoomedIn { isZoomedIn = false }
            return
        }
        let fit = fitScale(for: webView)
        let zoomed = webView.scrollView.zoomScale > fit * 1.12
        if isZoomedIn != zoomed {
            isZoomedIn = zoomed
        }
    }

    func toggleZoom() {
        guard let webView else { return }
        let sv = webView.scrollView
        let fit = fitScale(for: webView)
        let maxScale = max(sv.maximumZoomScale, fit)
        if sv.zoomScale > fit * 1.12 {
            sv.setZoomScale(fit, animated: true)
            isZoomedIn = false
        } else {
            let target: CGFloat = activeMode.isDesktop
                ? min(maxScale, max(1.0, fit * 1.8))
                : min(maxScale, max(1.8, fit * 1.8))
            sv.setZoomScale(target, animated: true)
            isZoomedIn = target > fit * 1.12
        }
    }

    func resetToFit(animated: Bool) {
        guard let webView else { return }
        let sv = webView.scrollView
        let fit = fitScale(for: webView)
        if abs(sv.zoomScale - fit) > 0.01 {
            sv.setZoomScale(fit, animated: animated)
        }
        let minX = -sv.adjustedContentInset.left
        if sv.contentOffset.x > minX + 1 {
            sv.setContentOffset(CGPoint(x: minX, y: sv.contentOffset.y), animated: animated)
        }
        if isZoomedIn { isZoomedIn = false }
    }
}

enum HTMLPreviewTempFile {
    static func write(_ html: String, suggestedName: String) -> URL? {
        let dir = FileManager.default.temporaryDirectory
            .appendingPathComponent("lever-html-\(UUID().uuidString)", isDirectory: true)
        do {
            try FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
            var base = (suggestedName as NSString).lastPathComponent
                .trimmingCharacters(in: .whitespacesAndNewlines)
            if base.isEmpty || [".", "..", "/"].contains(base) {
                base = "preview.html"
            }
            let ext = (base as NSString).pathExtension.lowercased()
            if ext != "html" && ext != "htm" {
                base += ".html"
            }
            let url = dir.appendingPathComponent(base)
            try Data(html.utf8).write(to: url, options: [.atomic, .completeFileProtection])
            return url
        } catch {
            try? FileManager.default.removeItem(at: dir)
            return nil
        }
    }

    static func remove(_ url: URL?) {
        guard let url else { return }
        try? FileManager.default.removeItem(at: url.deletingLastPathComponent())
    }
}

struct HTMLPreviewViewportMenuItems: View {
    let html: String
    @Binding var viewport: HTMLPreviewViewportState
    var zoomController: HTMLPreviewZoomController? = nil

    private var effectiveMode: HTMLPreviewViewportMode {
        viewport.resolvedMode(for: html)
    }

    var body: some View {
        Section(L("视图模式", "Viewport Mode")) {
            Button {
                Haptics.light()
                viewport.selectAuto()
            } label: {
                let label = L("自动识别（\(effectiveMode.detailLabel)）", "Auto (\(effectiveMode.detailLabel))")
                if viewport.isAutoMode {
                    Label(label, systemImage: "checkmark")
                } else {
                    Text(L("自动识别", "Auto"))
                }
            }

            Button {
                Haptics.light()
                viewport.selectMobile()
            } label: {
                if viewport.userMode == .mobile {
                    Label(L("手机视图", "Mobile View"), systemImage: "checkmark")
                } else {
                    Label(L("手机视图", "Mobile View"), systemImage: "iphone")
                }
            }

            ForEach(HTMLPreviewViewportMode.desktopWidthPresets, id: \.self) { width in
                let isSelected = viewport.userPinnedWidth && viewport.userMode == .desktop(width: width)
                Button {
                    Haptics.light()
                    viewport.selectDesktop(width: width, pinned: true)
                } label: {
                    if isSelected {
                        Label(L("桌面 \(width) px", "Desktop \(width) px"), systemImage: "checkmark")
                    } else {
                        Label(L("桌面 \(width) px", "Desktop \(width) px"), systemImage: "desktopcomputer")
                    }
                }
            }
        }

        if let zoomController {
            Button {
                Haptics.light()
                zoomController.toggleZoom()
            } label: {
                Label(
                    zoomController.isZoomedIn ? L("适应屏幕宽度", "Fit to Width") : L("放大阅读 (100%)", "Zoom to 100%"),
                    systemImage: zoomController.isZoomedIn
                        ? "arrow.down.right.and.arrow.up.left"
                        : "plus.magnifyingglass"
                )
            }
        }
    }
}

private final class PreviewWKWebView: WKWebView {
    var onBoundsWidthChanged: ((CGFloat, CGFloat) -> Void)?
    private var lastBoundsWidth: CGFloat = 0

    override func layoutSubviews() {
        super.layoutSubviews()
        let width = bounds.width
        if width > 0, abs(width - lastBoundsWidth) > 1 {
            let previous = lastBoundsWidth
            lastBoundsWidth = width
            onBoundsWidthChanged?(previous, width)
        }
    }
}

// MARK: - Interactive HTML WebView (Browser-Compatible Asset Loading)

struct HTMLPreviewAssetContext: Equatable, Sendable {
    let device: String
    var runId: String? = nil
    var agentId: String? = nil
    var roots: [WorkspaceRoot] = []
    var primaryRootId: String? = nil
    var explicitRootId: String? = nil
    var isHost: Bool = false

    init?(media: MarkdownMediaLoader, sourceKind: HTMLPreviewSourceKind? = nil) {
        guard media.canAccessWorkspace, let device = media.device, !device.isEmpty else {
            return nil
        }
        self.device = device
        self.agentId = media.agentId
        self.roots = media.roots
        self.primaryRootId = media.primaryRootId
        switch sourceKind {
        case .host:
            self.runId = nil
            self.explicitRootId = nil
            self.isHost = true
        case .workspace(let rootId):
            self.runId = nil
            self.explicitRootId = rootId
            self.isHost = false
        case .run, nil:
            self.runId = media.runId
            self.explicitRootId = nil
            self.isHost = false
        }
    }

    init(device: String, agentId: String, root: WorkspaceRoot) {
        self.device = device
        self.agentId = agentId
        self.explicitRootId = root.isHost ? nil : root.id
        self.isHost = root.isHost
    }

    private static let broadHomeWebAssetExtensions: Set<String> = [
        "html", "htm",
        "css", "js", "mjs", "cjs",
        "json", "map", "webmanifest", "wasm",
        "glsl", "vert", "frag", "obj", "mtl", "glb", "gltf",
        "png", "jpg", "jpeg", "gif", "webp", "svg", "ico", "avif", "bmp",
        "woff", "woff2", "ttf", "otf", "eot",
        "mp3", "mp4", "webm", "wav", "ogg", "m4a", "oga", "ogv", "m4v", "aac", "flac", "opus",
    ]

    private static let safeEnvTemplateNames: Set<String> = [
        ".env.example", ".env.sample", ".env.template", ".env.dist",
    ]

    private static let sensitiveDirectorySegments: Set<String> = [
        ".git", ".ssh", ".gnupg", ".aws", ".kube", ".azure", ".gcloud",
        ".docker", ".lever", "keychains", "launchagents", "launchdaemons",
    ]

    private static let sensitiveFilenames: Set<String> = [
        "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_ecdsa_sk", "id_ed25519_sk",
        "authorized_keys", ".netrc", ".npmrc", ".pypirc", ".pgpass",
        ".git-credentials", ".vault-token", "credentials", "credentials.json",
        "application_default_credentials.json", "shadow", "sudoers",
        ".htaccess", ".htpasswd",
    ]

    private static func isSensitiveEnvSegment(_ seg: String) -> Bool {
        guard seg == ".env" || seg.hasPrefix(".env.") else { return false }
        return !safeEnvTemplateNames.contains(seg)
    }

    static func isSensitivePath(_ path: String) -> Bool {
        let normalized = path.replacingOccurrences(of: "\\", with: "/")
        let segments = normalized.split(separator: "/", omittingEmptySubsequences: true)
            .map { $0.lowercased() }
        guard let last = segments.last else { return true }
        for seg in segments {
            if seg == "." || seg == ".." || sensitiveDirectorySegments.contains(seg) || isSensitiveEnvSegment(seg) {
                return true
            }
        }
        if sensitiveFilenames.contains(last) {
            return true
        }
        return false
    }

    private static func isSensitiveFilename(_ path: String) -> Bool {
        let normalized = path.replacingOccurrences(of: "\\", with: "/")
        guard let last = normalized.split(separator: "/", omittingEmptySubsequences: true).last?.lowercased() else {
            return true
        }
        if last == "." || last == ".." || isSensitiveEnvSegment(last) {
            return true
        }
        return sensitiveFilenames.contains(last)
    }

    static func isAllowedBroadHomeAssetPath(_ relPath: String) -> Bool {
        let segments = relPath.split(separator: "/", omittingEmptySubsequences: true)
        guard !segments.isEmpty else { return false }
        for seg in segments {
            if seg == "." || seg == ".." || seg.hasPrefix(".") {
                return false
            }
        }
        let ext = (relPath as NSString).pathExtension.lowercased()
        return broadHomeWebAssetExtensions.contains(ext)
    }

    static func isAllowedWebAssetPath(_ path: String) -> Bool {
        guard !path.isEmpty,
              path.count <= 4096,
              !path.hasPrefix("//"),
              !path.hasSuffix("/"),
              !path.contains("\\"),
              !path.contains("\0") else {
            return false
        }
        let segments = path.split(separator: "/", omittingEmptySubsequences: true)
        if segments.isEmpty || segments.contains(".") || segments.contains("..") {
            return false
        }
        return !isSensitiveFilename(path)
    }

    func fetchAsset(path: String) async throws -> (Data, String) {
        guard Self.isAllowedWebAssetPath(path) else {
            throw NSError(domain: "LeverHTMLPreview", code: 403, userInfo: nil)
        }
        if let runId, !runId.isEmpty {
            let apiPath = WorkspaceAPI.runPreviewBinaryPath(
                device: device,
                runId: runId,
                kind: "asset",
                path: path
            )
            guard !apiPath.isEmpty else {
                throw NSError(domain: "LeverHTMLPreview", code: 404, userInfo: nil)
            }
            let (data, ct) = try await LeverBridge.shared.fetchBinaryWithContentType(apiPath)
            return (data, Self.mimeType(for: path, fallback: ct))
        }
        if !isHost, let agentId, !agentId.isEmpty {
            if let rootId = explicitRootId, !rootId.isEmpty {
                let rawPath = WorkspaceAPI.rawFileBinaryPath(
                    device: device,
                    agent: agentId,
                    rootId: rootId,
                    path: path
                )
                guard !rawPath.isEmpty else {
                    throw NSError(domain: "LeverHTMLPreview", code: 404, userInfo: nil)
                }
                let (data, ct) = try await LeverBridge.shared.fetchBinaryWithContentType(rawPath)
                return (data, Self.mimeType(for: path, fallback: ct))
            } else {
                let target = ChatFileLinkTarget(
                    path: path,
                    line: nil,
                    column: nil,
                    fragment: "",
                    isExplicitDirectory: false,
                    rawDisplayPath: path
                )
                if let resolved = ChatLinkResolver.resolveWorkspaceTarget(
                    target,
                    roots: roots,
                    primaryRootId: primaryRootId
                ), !resolved.isDirectory {
                    let rawPath = WorkspaceAPI.rawFileBinaryPath(
                        device: device,
                        agent: agentId,
                        rootId: resolved.root.id,
                        path: resolved.path
                    )
                    guard !rawPath.isEmpty else {
                        throw NSError(domain: "LeverHTMLPreview", code: 404, userInfo: nil)
                    }
                    let (data, ct) = try await LeverBridge.shared.fetchBinaryWithContentType(rawPath)
                    return (data, Self.mimeType(for: path, fallback: ct))
                }
            }
        }
        if isHost {
            let rawPath = WorkspaceAPI.rawHostFileBinaryPath(device: device, path: path)
            if !rawPath.isEmpty {
                let (data, ct) = try await LeverBridge.shared.fetchBinaryWithContentType(rawPath)
                return (data, Self.mimeType(for: path, fallback: ct))
            }
        }
        throw NSError(domain: "LeverHTMLPreview", code: 404, userInfo: nil)
    }

    static func mimeType(for path: String, fallback: String) -> String {
        switch (path as NSString).pathExtension.lowercased() {
        case "html", "htm": return "text/html; charset=utf-8"
        case "css": return "text/css; charset=utf-8"
        case "js", "mjs", "cjs": return "text/javascript; charset=utf-8"
        case "json", "map": return "application/json; charset=utf-8"
        case "webmanifest": return "application/manifest+json; charset=utf-8"
        case "txt": return "text/plain; charset=utf-8"
        case "md": return "text/markdown; charset=utf-8"
        case "csv": return "text/csv; charset=utf-8"
        case "tsv": return "text/tab-separated-values; charset=utf-8"
        case "xml": return "application/xml; charset=utf-8"
        case "yaml", "yml": return "text/yaml; charset=utf-8"
        case "glsl", "vert", "frag", "obj", "mtl": return "text/plain; charset=utf-8"
        case "gltf": return "model/gltf+json; charset=utf-8"
        case "glb": return "model/gltf-binary"
        case "bin": return "application/octet-stream"
        case "svg": return "image/svg+xml"
        case "png": return "image/png"
        case "jpg", "jpeg": return "image/jpeg"
        case "gif": return "image/gif"
        case "webp": return "image/webp"
        case "avif": return "image/avif"
        case "bmp": return "image/bmp"
        case "ico": return "image/x-icon"
        case "woff2": return "font/woff2"
        case "woff": return "font/woff"
        case "ttf": return "font/ttf"
        case "otf": return "font/otf"
        case "eot": return "application/vnd.ms-fontobject"
        case "wasm": return "application/wasm"
        case "mp3": return "audio/mpeg"
        case "wav": return "audio/wav"
        case "ogg", "oga", "opus": return "audio/ogg"
        case "m4a": return "audio/mp4"
        case "aac": return "audio/aac"
        case "flac": return "audio/flac"
        case "mp4", "m4v": return "video/mp4"
        case "webm": return "video/webm"
        case "ogv": return "video/ogg"
        default:
            return fallback.isEmpty ? "application/octet-stream" : fallback
        }
    }
}

struct SandboxedInteractiveHTMLWebView: UIViewRepresentable {
    let html: String
    let isDark: Bool
    var currentPath: String? = nil
    var assetContext: HTMLPreviewAssetContext? = nil
    var reloadToken: Int = 0
    var isFullScreen: Bool = false
    var viewportMode: HTMLPreviewViewportMode = .mobile
    var allowAutoPromoteToDesktop: Bool = false
    var allowAutoExpandDesktopWidth: Bool = false
    var zoomController: HTMLPreviewZoomController? = nil
    var onAutoDetectDesktopWidth: ((Int) -> Void)? = nil
    let onOpenWebURL: ((URL) -> Void)?
    var onNavigateHTML: ((String, String) -> Void)? = nil

    private static let previewScheme = "lever-preview"
    private static let previewHost = "document"
    private static let headOpenRegex = try! NSRegularExpression(
        pattern: #"<head\b[^>]*>"#,
        options: [.caseInsensitive]
    )
    private static let htmlOpenRegex = try! NSRegularExpression(
        pattern: #"<html\b[^>]*>"#,
        options: [.caseInsensitive]
    )

    // WebKit treats custom URL schemes as opaque origins for Web Storage;
    // install a per-document in-memory fallback only if native storage throws.
    private static let storageFallbackScript = """
    (function(){
      function makeMem(){
        var m = Object.create(null);
        return {
          get length(){ return Object.keys(m).length; },
          key: function(i){ return Object.keys(m)[i] || null; },
          getItem: function(k){ return Object.prototype.hasOwnProperty.call(m, String(k)) ? m[String(k)] : null; },
          setItem: function(k, v){ m[String(k)] = String(v); },
          removeItem: function(k){ delete m[String(k)]; },
          clear: function(){ m = Object.create(null); }
        };
      }
      ["localStorage","sessionStorage"].forEach(function(name){
        try { void window[name]; } catch (_) {
          try { Object.defineProperty(window, name, { value: makeMem(), configurable: true }); } catch (_) {}
        }
      });
    })();
    """

    private static func viewportMeta(for mode: HTMLPreviewViewportMode) -> String {
        switch mode {
        case .mobile:
            return "<meta name=\"viewport\" content=\"width=device-width, initial-scale=1, minimum-scale=1, maximum-scale=5, user-scalable=yes, viewport-fit=cover\">"
        case .desktop(let width):
            let clamped = HTMLPreviewViewportMode.clampedDesktopWidth(width)
            return "<meta name=\"viewport\" content=\"width=\(clamped), maximum-scale=5, user-scalable=yes, viewport-fit=cover\">"
        }
    }

    // Runs in WKContentWorld.defaultClient so it stays isolated from page scripts and CSP.
    private static let overflowProbeScript = """
    (() => {
      const doc = document.documentElement;
      const body = document.body;
      const vw = Math.max(window.innerWidth || 0, doc ? doc.clientWidth : 0);
      if (vw <= 0) return { vw: 0, docW: 0, clippedW: 0 };
      const docW = Math.max(vw, doc ? doc.scrollWidth : 0, body ? body.scrollWidth : 0);
      let clippedW = docW;
      const root = body || doc;
      if (root) {
        const queue = [root];
        let visited = 0;
        while (queue.length > 0 && visited < 220) {
          const el = queue.shift();
          visited += 1;
          if (!el || el.nodeType !== 1) continue;
          const cs = window.getComputedStyle(el);
          if (cs.display === 'none' || cs.visibility === 'hidden' || cs.opacity === '0') continue;
          if (cs.position === 'fixed') continue;
          const rect = el.getBoundingClientRect();
          if (rect.width <= 0 || rect.height <= 0) continue;
          if (cs.position === 'absolute' && rect.left >= vw) continue;
          if (rect.right > clippedW && rect.height >= 40) {
            clippedW = rect.right;
          }
          const ovx = cs.overflowX;
          if ((ovx === 'hidden' || ovx === 'clip') && rect.width >= vw * 0.55 && rect.height >= 120) {
            const sw = el.scrollWidth;
            if (sw > el.clientWidth + 48) {
              const needed = Math.max(0, rect.left) + sw;
              if (needed > clippedW) clippedW = needed;
            }
          }
          const kids = el.children;
          for (let i = 0; i < kids.length && queue.length < 220; i++) {
            queue.push(kids[i]);
          }
        }
      }
      return { vw: Math.round(vw), docW: Math.round(docW), clippedW: Math.round(clippedW) };
    })()
    """

    static func documentBaseURL(for currentPath: String?) -> URL? {
        var comps = URLComponents()
        comps.scheme = previewScheme
        comps.host = previewHost
        guard let raw = currentPath?.trimmingCharacters(in: .whitespacesAndNewlines), !raw.isEmpty else {
            comps.path = "/preview"
            return comps.url
        }
        let slash = raw.replacingOccurrences(of: "\\", with: "/")
        let prefix: String
        let body: String
        if slash.hasPrefix("~/") {
            prefix = "/__home__/"
            body = String(slash.dropFirst(2))
        } else if slash.hasPrefix("/") {
            prefix = "/__abs__/"
            body = String(slash.dropFirst(1))
        } else {
            prefix = "/__rel__/"
            body = slash
        }
        let segments = body.split(separator: "/", omittingEmptySubsequences: true)
            .filter { $0 != "." }
        guard !segments.isEmpty, !segments.contains("..") else {
            comps.path = "/preview"
            return comps.url
        }
        comps.path = prefix + segments.joined(separator: "/")
        return comps.url
    }

    private static func resolveConfinedPreviewPath(_ url: URL, baseURL: URL?) -> (mapped: String, sensitivityPath: String)? {
        guard url.scheme?.lowercased() == previewScheme,
              url.host?.lowercased() == previewHost,
              let basePath = baseURL?.path else {
            return nil
        }
        let rawAbsolute = url.absoluteString.lowercased()
        if rawAbsolute.contains("%00") || rawAbsolute.contains("\0") || rawAbsolute.contains("%5c") || rawAbsolute.contains("\\") {
            return nil
        }
        let prefix: String
        if basePath.hasPrefix("/__rel__/") {
            prefix = "/__rel__/"
        } else if basePath.hasPrefix("/__abs__/") {
            prefix = "/__abs__/"
        } else if basePath.hasPrefix("/__home__/") {
            prefix = "/__home__/"
        } else {
            return nil
        }
        guard let lastSlash = basePath.lastIndex(of: "/") else {
            return nil
        }
        let baseDir = String(basePath[...lastSlash])
        guard baseDir.hasPrefix(prefix) else {
            return nil
        }

        let confinedRoot: String
        let isBroadHomeRoot: Bool
        if prefix == "/__rel__/" {
            // Workspace files are already confined to the workspace root on the backend;
            // allow multi-directory relative assets/links like `../assets/app.js` or `../other.html`.
            confinedRoot = "/__rel__/"
            isBroadHomeRoot = false
        } else if prefix == "/__home__/" && baseDir.count == prefix.count {
            // HTML directly in $HOME (`~/demo.html`) can still load sibling web assets
            // (`~/style.css`, `~/app.js`, `~/assets/logo.png`) while blocking dotfiles & personal docs.
            confinedRoot = "/__home__/"
            isBroadHomeRoot = true
        } else {
            // Host files stay confined to the HTML file's own directory; filesystem root `/`
            // does not expose arbitrary sibling entries.
            guard baseDir.count > prefix.count else {
                return nil
            }
            confinedRoot = baseDir
            isBroadHomeRoot = false
        }

        let resolvedPath = url.standardized.path
        guard !resolvedPath.hasSuffix("/"),
              resolvedPath.count > confinedRoot.count,
              resolvedPath.hasPrefix(confinedRoot) else {
            return nil
        }
        let allSegments = resolvedPath.split(separator: "/", omittingEmptySubsequences: true)
        if allSegments.contains(".") || allSegments.contains("..") {
            return nil
        }

        // Enforce sensitivity strictly on the relative subpath inside the confined root/baseDir,
        // never on ancestor directories above `baseDir` (so `~/.lever/...` or `.../.docker/...` work).
        let sensitivityPath: String
        if resolvedPath.hasPrefix(baseDir) {
            sensitivityPath = String(resolvedPath.dropFirst(baseDir.count))
        } else {
            sensitivityPath = String(resolvedPath.dropFirst(confinedRoot.count))
        }
        guard !sensitivityPath.isEmpty,
              !HTMLPreviewAssetContext.isSensitivePath(sensitivityPath) else {
            return nil
        }
        if isBroadHomeRoot && !HTMLPreviewAssetContext.isAllowedBroadHomeAssetPath(sensitivityPath) {
            return nil
        }

        let mapped: String
        if prefix == "/__rel__/" {
            mapped = String(resolvedPath.dropFirst("/__rel__/".count))
        } else if prefix == "/__abs__/" {
            mapped = "/" + String(resolvedPath.dropFirst("/__abs__/".count))
        } else {
            mapped = "~/" + String(resolvedPath.dropFirst("/__home__/".count))
        }
        return (mapped, sensitivityPath)
    }

    static func resolvePreviewLink(_ url: URL, baseURL: URL?) -> (path: String, fragment: String)? {
        guard let resolved = resolveConfinedPreviewPath(url, baseURL: baseURL),
              isValidHTMLPreviewPath(resolved.mapped) else {
            return nil
        }
        let comps = URLComponents(url: url, resolvingAgainstBaseURL: false)
        let fragment = comps?.percentEncodedFragment.map { $0.isEmpty ? "" : "#\($0)" } ?? ""
        return (resolved.mapped, fragment)
    }

    private static func isValidHTMLPreviewPath(_ value: String) -> Bool {
        guard !value.isEmpty,
              value.count <= 4096,
              !value.hasPrefix("//"),
              !value.hasSuffix("/"),
              !value.contains("\\"),
              !value.contains("\0") else {
            return false
        }
        if value.split(separator: "/").contains("..") {
            return false
        }
        let ext = (value as NSString).pathExtension.lowercased()
        return ext == "html" || ext == "htm"
    }

    static func resolveAssetPath(_ url: URL, baseURL: URL?) -> String? {
        guard let resolved = resolveConfinedPreviewPath(url, baseURL: baseURL),
              HTMLPreviewAssetContext.isAllowedWebAssetPath(resolved.mapped) else {
            return nil
        }
        return resolved.mapped
    }

    func makeCoordinator() -> Coordinator {
        Coordinator(
            baseURL: Self.documentBaseURL(for: currentPath),
            assetContext: assetContext,
            viewportMode: viewportMode,
            allowAutoPromoteToDesktop: allowAutoPromoteToDesktop,
            allowAutoExpandDesktopWidth: allowAutoExpandDesktopWidth,
            zoomController: zoomController,
            onAutoDetectDesktopWidth: onAutoDetectDesktopWidth,
            onOpenWebURL: onOpenWebURL,
            onNavigateHTML: onNavigateHTML
        )
    }

    func makeUIView(context: Context) -> WKWebView {
        let config = WKWebViewConfiguration()
        config.defaultWebpagePreferences.allowsContentJavaScript = true
        config.websiteDataStore = .nonPersistent()
        config.allowsInlineMediaPlayback = true
        let coordinator = context.coordinator
        config.setURLSchemeHandler(coordinator, forURLScheme: Self.previewScheme)
        config.userContentController.addUserScript(
            WKUserScript(
                source: Self.storageFallbackScript,
                injectionTime: .atDocumentStart,
                forMainFrameOnly: false
            )
        )

        let web = PreviewWKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = coordinator
        web.uiDelegate = coordinator
        web.isOpaque = false
        web.overrideUserInterfaceStyle = isDark ? .dark : .light
        web.backgroundColor = .systemBackground
        web.scrollView.backgroundColor = .systemBackground
        web.scrollView.bounces = isFullScreen
        web.scrollView.bouncesZoom = true
        web.scrollView.showsHorizontalScrollIndicator = true
        web.scrollView.showsVerticalScrollIndicator = true
        web.scrollView.pinchGestureRecognizer?.addTarget(
            coordinator,
            action: #selector(Coordinator.handlePinch(_:))
        )
        web.onBoundsWidthChanged = { [weak web, weak coordinator] previousWidth, newWidth in
            guard let web, let coordinator else { return }
            coordinator.handleBoundsWidthChanged(in: web, from: previousWidth, to: newWidth)
        }

        let baseURL = Self.documentBaseURL(for: currentPath)
        coordinator.baseURL = baseURL
        coordinator.lastHTML = html
        coordinator.lastReloadToken = reloadToken
        coordinator.viewportMode = viewportMode
        coordinator.loadGeneration &+= 1
        zoomController?.attach(web, mode: viewportMode)
        web.loadHTMLString(Self.prepareHTML(html, viewportMode: viewportMode), baseURL: baseURL)
        return web
    }

    func updateUIView(_ uiView: WKWebView, context: Context) {
        let baseURL = Self.documentBaseURL(for: currentPath)
        let coordinator = context.coordinator
        coordinator.assetContext = assetContext
        coordinator.onOpenWebURL = onOpenWebURL
        coordinator.onNavigateHTML = onNavigateHTML
        coordinator.onAutoDetectDesktopWidth = onAutoDetectDesktopWidth
        coordinator.allowAutoPromoteToDesktop = allowAutoPromoteToDesktop
        coordinator.allowAutoExpandDesktopWidth = allowAutoExpandDesktopWidth
        coordinator.zoomController = zoomController
        uiView.overrideUserInterfaceStyle = isDark ? .dark : .light
        uiView.scrollView.bounces = isFullScreen

        let documentChanged = coordinator.lastHTML != html ||
            coordinator.lastReloadToken != reloadToken ||
            coordinator.baseURL != baseURL
        let modeChanged = coordinator.viewportMode != viewportMode

        if documentChanged {
            coordinator.didProbePromote = false
            coordinator.didProbeExpand = false
        }

        if documentChanged || modeChanged {
            coordinator.baseURL = baseURL
            coordinator.lastHTML = html
            coordinator.lastReloadToken = reloadToken
            coordinator.viewportMode = viewportMode
            coordinator.hasFinishedCurrentLoad = false
            coordinator.loadGeneration &+= 1
            zoomController?.attach(uiView, mode: viewportMode)
            uiView.loadHTMLString(Self.prepareHTML(html, viewportMode: viewportMode), baseURL: baseURL)
        } else {
            zoomController?.attach(uiView, mode: viewportMode)
        }
    }

    static func dismantleUIView(_ uiView: WKWebView, coordinator: Coordinator) {
        coordinator.zoomController?.detach(uiView)
        uiView.scrollView.pinchGestureRecognizer?.removeTarget(
            coordinator,
            action: #selector(Coordinator.handlePinch(_:))
        )
        if let previewWeb = uiView as? PreviewWKWebView {
            previewWeb.onBoundsWidthChanged = nil
        }
        uiView.stopLoading()
        uiView.navigationDelegate = nil
        uiView.uiDelegate = nil
    }

    static func prepareHTML(
        _ raw: String,
        viewportMode: HTMLPreviewViewportMode = .mobile
    ) -> String {
        let cleaned = HTMLPreviewViewportAnalyzer.strippingViewportMetas(in: raw)
        let injected = viewportMeta(for: viewportMode)
        let nsCleaned = cleaned as NSString
        let fullRange = NSRange(location: 0, length: nsCleaned.length)

        if let headMatch = headOpenRegex.firstMatch(in: cleaned, range: fullRange) {
            let insertLoc = headMatch.range.location + headMatch.range.length
            let prefix = nsCleaned.substring(to: insertLoc)
            let suffix = nsCleaned.substring(from: insertLoc)
            return "\(prefix)\(injected)\(suffix)"
        }
        if let htmlMatch = htmlOpenRegex.firstMatch(in: cleaned, range: fullRange) {
            let insertLoc = htmlMatch.range.location + htmlMatch.range.length
            let prefix = nsCleaned.substring(to: insertLoc)
            let suffix = nsCleaned.substring(from: insertLoc)
            return "\(prefix)<head><meta charset=\"utf-8\">\(injected)</head>\(suffix)"
        }
        return "<!doctype html><html><head><meta charset=\"utf-8\">\(injected)</head><body>\(cleaned)</body></html>"
    }

    final class Coordinator: NSObject, WKNavigationDelegate, WKUIDelegate, WKURLSchemeHandler {
        var baseURL: URL?
        var assetContext: HTMLPreviewAssetContext?
        var viewportMode: HTMLPreviewViewportMode
        var allowAutoPromoteToDesktop: Bool
        var allowAutoExpandDesktopWidth: Bool
        weak var zoomController: HTMLPreviewZoomController?
        var onAutoDetectDesktopWidth: ((Int) -> Void)?
        var onOpenWebURL: ((URL) -> Void)?
        var onNavigateHTML: ((String, String) -> Void)?
        var lastHTML: String = ""
        var lastReloadToken: Int = 0
        var loadGeneration: Int = 0
        var hasFinishedCurrentLoad = false
        var didProbePromote = false
        var didProbeExpand = false
        private var activeTasks: [ObjectIdentifier: Task<Void, Never>] = [:]

        init(
            baseURL: URL?,
            assetContext: HTMLPreviewAssetContext?,
            viewportMode: HTMLPreviewViewportMode,
            allowAutoPromoteToDesktop: Bool,
            allowAutoExpandDesktopWidth: Bool,
            zoomController: HTMLPreviewZoomController?,
            onAutoDetectDesktopWidth: ((Int) -> Void)?,
            onOpenWebURL: ((URL) -> Void)?,
            onNavigateHTML: ((String, String) -> Void)?
        ) {
            self.baseURL = baseURL
            self.assetContext = assetContext
            self.viewportMode = viewportMode
            self.allowAutoPromoteToDesktop = allowAutoPromoteToDesktop
            self.allowAutoExpandDesktopWidth = allowAutoExpandDesktopWidth
            self.zoomController = zoomController
            self.onAutoDetectDesktopWidth = onAutoDetectDesktopWidth
            self.onOpenWebURL = onOpenWebURL
            self.onNavigateHTML = onNavigateHTML
        }

        func webView(_ webView: WKWebView, start urlSchemeTask: WKURLSchemeTask) {
            let taskID = ObjectIdentifier(urlSchemeTask)
            guard let url = urlSchemeTask.request.url,
                  let assetPath = SandboxedInteractiveHTMLWebView.resolveAssetPath(url, baseURL: baseURL),
                  let assetContext else {
                urlSchemeTask.didFailWithError(NSError(domain: NSURLErrorDomain, code: NSURLErrorResourceUnavailable))
                return
            }
            let task = Task { @MainActor [weak self] in
                defer { self?.activeTasks.removeValue(forKey: taskID) }
                do {
                    let (data, mime) = try await assetContext.fetchAsset(path: assetPath)
                    guard !Task.isCancelled, self?.activeTasks[taskID] != nil else { return }
                    let response = HTTPURLResponse(
                        url: url,
                        statusCode: 200,
                        httpVersion: "HTTP/1.1",
                        headerFields: [
                            "Content-Type": mime,
                            "Content-Length": String(data.count),
                            "X-Content-Type-Options": "nosniff",
                        ]
                    ) ?? URLResponse(url: url, mimeType: mime, expectedContentLength: data.count, textEncodingName: nil)
                    urlSchemeTask.didReceive(response)
                    urlSchemeTask.didReceive(data)
                    urlSchemeTask.didFinish()
                } catch {
                    guard !Task.isCancelled, self?.activeTasks[taskID] != nil else { return }
                    urlSchemeTask.didFailWithError(error)
                }
            }
            activeTasks[taskID] = task
        }

        func webView(_ webView: WKWebView, stop urlSchemeTask: WKURLSchemeTask) {
            let taskID = ObjectIdentifier(urlSchemeTask)
            activeTasks.removeValue(forKey: taskID)?.cancel()
        }

        @objc func handlePinch(_ recognizer: UIPinchGestureRecognizer) {
            guard recognizer.state == .changed || recognizer.state == .ended || recognizer.state == .cancelled else {
                return
            }
            Task { @MainActor [weak self] in
                self?.zoomController?.syncState()
            }
        }

        @MainActor
        func handleBoundsWidthChanged(in webView: WKWebView, from previousWidth: CGFloat, to newWidth: CGFloat) {
            guard hasFinishedCurrentLoad, newWidth > 0 else { return }
            if case .desktop(let targetWidth) = viewportMode, targetWidth > 0 {
                let sv = webView.scrollView
                let shouldRefit: Bool
                if previousWidth <= 0 {
                    shouldRefit = true
                } else {
                    let prevFit = previousWidth / CGFloat(targetWidth)
                    shouldRefit = sv.zoomScale <= max(prevFit * 1.18, sv.minimumZoomScale * 1.18)
                }
                if shouldRefit {
                    DispatchQueue.main.async { [weak self, weak webView] in
                        guard let self, let webView else { return }
                        let expectedFit = newWidth / CGFloat(targetWidth)
                        let targetScale = max(webView.scrollView.minimumZoomScale, min(1.0, expectedFit))
                        if webView.scrollView.minimumZoomScale <= expectedFit * 1.15 {
                            webView.scrollView.setZoomScale(webView.scrollView.minimumZoomScale, animated: false)
                        } else if abs(webView.scrollView.zoomScale - targetScale) > 0.01 {
                            webView.scrollView.setZoomScale(targetScale, animated: false)
                        }
                        self.zoomController?.syncState()
                    }
                    return
                }
            }
            zoomController?.syncState()
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            hasFinishedCurrentLoad = true
            let generation = loadGeneration
            let mode = viewportMode
            zoomController?.attach(webView, mode: mode)

            if case .desktop = mode, webView.bounds.width > 0 {
                DispatchQueue.main.async { [weak self, weak webView] in
                    guard let self, let webView, self.loadGeneration == generation else { return }
                    let sv = webView.scrollView
                    let minScale = sv.minimumZoomScale
                    if minScale > 0, sv.zoomScale > minScale * 1.05 {
                        sv.setZoomScale(minScale, animated: false)
                    }
                    self.zoomController?.syncState()
                }
            }

            scheduleOverflowProbeIfNeeded(for: webView, mode: mode, generation: generation)
        }

        @MainActor
        private func scheduleOverflowProbeIfNeeded(
            for webView: WKWebView,
            mode: HTMLPreviewViewportMode,
            generation: Int
        ) {
            let shouldCheckPromote = allowAutoPromoteToDesktop && !mode.isDesktop && !didProbePromote
            let shouldCheckExpand = allowAutoExpandDesktopWidth &&
                mode.isDesktop &&
                mode.desktopWidth < HTMLPreviewViewportMode.maxAutoDesktopWidth &&
                !didProbeExpand
            guard shouldCheckPromote || shouldCheckExpand else { return }

            if shouldCheckPromote { didProbePromote = true }
            if shouldCheckExpand { didProbeExpand = true }

            DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) { [weak self, weak webView] in
                guard let self, let webView, self.loadGeneration == generation else { return }
                let containerW = webView.bounds.width
                guard containerW > 0 else { return }
                if shouldCheckPromote && containerW >= 640 { return }

                webView.evaluateJavaScript(
                    SandboxedInteractiveHTMLWebView.overflowProbeScript,
                    in: nil,
                    in: .defaultClient
                ) { [weak self] result in
                    guard case .success(let value) = result,
                          let dict = value as? [String: Any],
                          let vw = (dict["vw"] as? NSNumber)?.doubleValue,
                          let docW = (dict["docW"] as? NSNumber)?.doubleValue,
                          let clippedW = (dict["clippedW"] as? NSNumber)?.doubleValue,
                          vw > 0 else {
                        return
                    }
                    Task { @MainActor [weak self] in
                        guard let self, self.loadGeneration == generation else { return }
                        if shouldCheckPromote {
                            let threshold = vw + max(48.0, vw * 0.16)
                            if clippedW > threshold {
                                let target = max(
                                    HTMLPreviewViewportMode.defaultDesktopWidth,
                                    Int(ceil(docW))
                                )
                                self.onAutoDetectDesktopWidth?(
                                    HTMLPreviewViewportMode.snappedDesktopWidth(target)
                                )
                            }
                        } else if shouldCheckExpand, case .desktop(let currentW) = mode {
                            // Only expand past desktop width on true document overflow so hidden
                            // off-screen slide-over drawers inside overflow:hidden shells don't inflate width.
                            if docW > Double(currentW) + 32.0 {
                                self.onAutoDetectDesktopWidth?(
                                    HTMLPreviewViewportMode.snappedDesktopWidth(Int(ceil(docW)))
                                )
                            }
                        }
                    }
                }
            }
        }

        func webView(
            _ webView: WKWebView,
            decidePolicyFor navigationAction: WKNavigationAction,
            decisionHandler: @escaping @MainActor (WKNavigationActionPolicy) -> Void
        ) {
            guard let url = navigationAction.request.url else {
                decisionHandler(.cancel)
                return
            }
            let scheme = url.scheme?.lowercased() ?? ""
            if scheme == "about" {
                decisionHandler(.allow)
                return
            }
            if scheme == SandboxedInteractiveHTMLWebView.previewScheme,
               url.host?.lowercased() == SandboxedInteractiveHTMLWebView.previewHost {
                let isSameDocument = url.path == baseURL?.path && url.query == nil
                if navigationAction.navigationType == .other && isSameDocument {
                    decisionHandler(.allow)
                    return
                }
                if navigationAction.navigationType == .linkActivated {
                    if isSameDocument, let fragment = url.fragment, !fragment.isEmpty {
                        decisionHandler(.allow)
                        return
                    }
                    if let resolved = SandboxedInteractiveHTMLWebView.resolvePreviewLink(url, baseURL: baseURL) {
                        onNavigateHTML?(resolved.path, resolved.fragment)
                    }
                    decisionHandler(.cancel)
                    return
                }
                decisionHandler(.cancel)
                return
            }
            if navigationAction.navigationType == .linkActivated {
                if scheme == "https" || scheme == "http" {
                    onOpenWebURL?(url)
                    decisionHandler(.cancel)
                    return
                }
                if scheme == "mailto" || scheme == "tel" {
                    UIApplication.shared.open(url)
                    decisionHandler(.cancel)
                    return
                }
            }
            decisionHandler(.cancel)
        }

        func webView(
            _ webView: WKWebView,
            createWebViewWith configuration: WKWebViewConfiguration,
            for navigationAction: WKNavigationAction,
            windowFeatures: WKWindowFeatures
        ) -> WKWebView? {
            if let url = navigationAction.request.url,
               let scheme = url.scheme?.lowercased(),
               scheme == "https" || scheme == "http" {
                onOpenWebURL?(url)
            }
            return nil
        }
    }
}

// MARK: - Inline HTML Standalone Segment View

struct InlineHTMLStandaloneView: View {
    let link: InlineHTMLPreviewLink
    let listPrefix: String?
    let indentLevel: Int
    let isUserBubble: Bool
    let isStreaming: Bool

    @Environment(\.leverMarkdownMedia) private var media
    @Environment(\.openURL) private var openURL
    @Environment(\.leverUserBubbleInlinePreviewCountChange) private var onUserBubbleInlinePreviewCountChange
    @State private var isExpanded = false
    @State private var showFullScreen = false

    var body: some View {
        Group {
            if isExpanded {
                HStack(alignment: .top, spacing: 6) {
                    if let listPrefix {
                        Text(listPrefix)
                            .font(.system(size: 15))
                            .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk : LeverTheme.inkSecondary)
                            .padding(.top, 8)
                    }
                    InlineHTMLPreviewCard(
                        link: link,
                        isUserBubble: isUserBubble,
                        onCollapse: {
                            Haptics.light()
                            withAnimation(.easeOut(duration: 0.18)) {
                                isExpanded = false
                            }
                        },
                        onOpenInFiles: openInFiles
                    )
                }
            } else {
                collapsedLinkRow
            }
        }
        .padding(.leading, CGFloat(indentLevel) * 16)
        .onChange(of: isExpanded) { oldValue, newValue in
            guard isUserBubble, oldValue != newValue else { return }
            onUserBubbleInlinePreviewCountChange?(newValue ? 1 : -1)
        }
        .onDisappear {
            if isUserBubble && isExpanded {
                onUserBubbleInlinePreviewCountChange?(-1)
            }
        }
        .fullScreenCover(isPresented: $showFullScreen) {
            FullScreenHTMLPreviewSheet(
                link: link,
                initialHTML: nil,
                onOpenInFiles: openInFiles
            )
        }
    }

    private var collapsedLinkRow: some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            if let listPrefix {
                Text(listPrefix)
                    .font(.system(size: 15))
                    .foregroundStyle(isUserBubble ? LeverTheme.userBubbleInk : LeverTheme.inkSecondary)
            }
            Button {
                Haptics.light()
                if media.canAccessWorkspace {
                    showFullScreen = true
                } else {
                    openInFiles()
                }
            } label: {
                if listPrefix == nil {
                    HStack(spacing: 8) {
                        Image(systemName: "globe")
                            .font(.system(size: 13))
                            .foregroundStyle(LeverTheme.inkSecondary)
                        Text(link.label)
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Image(systemName: "arrow.up.left.and.arrow.down.right")
                            .font(.system(size: 11))
                            .foregroundStyle(LeverTheme.inkSecondary.opacity(0.75))
                    }
                    .padding(.horizontal, 10)
                    .padding(.vertical, 7)
                    .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surface)
                    .clipShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
                    .overlay(
                        RoundedRectangle(cornerRadius: 10, style: .continuous)
                            .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
                    )
                } else {
                    Text(link.label)
                        .font(.system(size: 15))
                        .underline()
                        .foregroundStyle(isUserBubble ? LeverTheme.userBubbleLink : LeverTheme.syncBlue)
                        .multilineTextAlignment(.leading)
                }
            }
            .buttonStyle(.plain)
            .contextMenu {
                if media.canAccessWorkspace {
                    Button {
                        showFullScreen = true
                    } label: {
                        Label(L("快速预览", "Quick Preview"), systemImage: "arrow.up.left.and.arrow.down.right")
                    }
                    Button {
                        withAnimation(.easeOut(duration: 0.18)) {
                            isExpanded = true
                        }
                    } label: {
                        Label(L("在聊天中预览", "Preview Inline"), systemImage: "eye")
                    }
                }
                Button {
                    openInFiles()
                } label: {
                    Label(L("在文件中打开", "Open in Files"), systemImage: "doc.text")
                }
                Button {
                    UIPasteboard.general.string = link.target.rawDisplayPath
                    Haptics.light()
                } label: {
                    Label(L("复制路径", "Copy Path"), systemImage: "doc.on.doc")
                }
            }
        }
    }

    private func openInFiles() {
        if let url = link.openableURL {
            openURL(url)
        }
    }
}

// MARK: - Inline HTML Block Segment View (Prose / List / Heading / Quote / Table + Preview)

struct InlineHTMLBlockView: View {
    let markdown: String
    let links: [InlineHTMLPreviewLink]
    let indentLevel: Int
    let foreground: Color
    let isUserBubble: Bool
    let isStreaming: Bool

    @Environment(\.leverMarkdownMedia) private var media
    @Environment(\.openURL) private var parentOpenURL
    @State private var quickPreviewLink: InlineHTMLPreviewLink?

    var body: some View {
        LeverMarkdown(
            text: markdown,
            streaming: isStreaming,
            isUserBubble: isUserBubble,
            foreground: foreground
        )
        .font(.system(size: 15))
        .foregroundStyle(foreground)
        .textual.structuredTextStyle(LeverStructuredTextStyle(isUserBubble: isUserBubble))
        .environment(\.openURL, OpenURLAction { url in
            handleBlockURL(url)
        })
        .environment(\.leverOpenFileInWorkspace, WorkspaceFileOpenAction { url in
            parentOpenURL(url)
        })
        .padding(.leading, CGFloat(indentLevel) * 16)
            .fullScreenCover(item: $quickPreviewLink) { item in
                FullScreenHTMLPreviewSheet(
                    link: item,
                    initialHTML: nil,
                    onOpenInFiles: {
                        if let url = item.openableURL {
                            parentOpenURL(url)
                        }
                    }
                )
            }
    }

    private func handleBlockURL(_ url: URL) -> OpenURLAction.Result {
        if media.canAccessWorkspace,
           case .file(let target) = ChatLinkResolver.classify(url),
           target.isHTML,
           target.line == nil,
           !target.isExplicitDirectory {
            let key = "\(target.path)\(target.fragment)"
            let matched = links.first(where: { $0.identityKey == key })
                ?? links.first(where: { $0.target.path == target.path })
                ?? InlineHTMLPreviewLink(
                    label: InlineHTMLPreviewLink.displayTitle(for: target.path),
                    rawURL: url.absoluteString,
                    target: target
                )
            Haptics.light()
            quickPreviewLink = matched
            return .handled
        }
        parentOpenURL(url)
        return .handled
    }
}

// MARK: - Inline HTML Preview Card

struct InlineHTMLPreviewCard: View {
    let link: InlineHTMLPreviewLink
    let isUserBubble: Bool
    let onCollapse: () -> Void
    let onOpenInFiles: () -> Void

    @Environment(\.leverMarkdownMedia) private var media
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openURL) private var openURL
    @State private var navigatedLink: InlineHTMLPreviewLink?
    @State private var html: String?
    @State private var sourceKind: HTMLPreviewSourceKind?
    @State private var errorMessage: String?
    @State private var reloadToken = 0
    @State private var forceReloadNext = false
    @State private var showFullScreen = false
    @State private var copiedPath = false
    @State private var presentedWebURL: PresentedWebURL?
    @State private var viewport = HTMLPreviewViewportState()
    @State private var zoomController = HTMLPreviewZoomController()

    private var activeLink: InlineHTMLPreviewLink {
        navigatedLink ?? link
    }

    private var activeViewportMode: HTMLPreviewViewportMode? {
        html.map { viewport.resolvedMode(for: $0) }
    }

    private var cardPreviewHeight: CGFloat {
        activeViewportMode?.isDesktop == true ? 260 : 340
    }

    private var loadTaskID: String {
        "\(media.device ?? "")|\(media.runId ?? "")|\(activeLink.target.path)|\(reloadToken)"
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            headerBar

            Rectangle()
                .fill(LeverTheme.hairline)
                .frame(height: 0.5)

            previewBody
                .frame(maxWidth: .infinity)
                .frame(height: cardPreviewHeight)
        }
        .background(isUserBubble ? LeverTheme.surfaceElevated : LeverTheme.surface)
        .clipShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 11, style: .continuous)
                .strokeBorder(LeverTheme.hairlineStrong, lineWidth: 0.5)
        )
        .onChange(of: link) { _, _ in
            navigatedLink = nil
            sourceKind = nil
            viewport.resetForNewDocument()
        }
        .task(id: loadTaskID) {
            await loadHTML()
        }
        .fullScreenCover(isPresented: $showFullScreen) {
            FullScreenHTMLPreviewSheet(
                link: activeLink,
                initialHTML: html,
                initialSourceKind: sourceKind,
                initialViewport: viewport,
                onOpenInFiles: openActiveInFiles
            )
        }
        .inAppWebSheet(url: $presentedWebURL)
    }

    private var headerBar: some View {
        HStack(spacing: 2) {
            Text(activeLink.title)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(LeverTheme.inkPrimary)
                .lineLimit(1)
                .truncationMode(.middle)
                .frame(maxWidth: .infinity, alignment: .leading)

            if let html, let mode = activeViewportMode {
                Button {
                    Haptics.light()
                    withAnimation(.easeOut(duration: 0.18)) {
                        viewport.toggleMode(for: html)
                    }
                } label: {
                    Text(mode.shortLabel)
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .padding(.horizontal, 7)
                        .frame(height: 22)
                        .background(LeverTheme.surfacePill, in: Capsule())
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .padding(.trailing, 2)
                .accessibilityLabel(
                    mode.isDesktop
                        ? L("当前桌面视图，点按切换为手机视图", "Desktop view, tap to switch to mobile view")
                        : L("当前手机视图，点按切换为桌面视图", "Mobile view, tap to switch to desktop view")
                )
            }

            toolbarIconButton(systemName: "arrow.clockwise", label: L("刷新", "Reload")) {
                Haptics.light()
                viewport.resetForReload()
                forceReloadNext = true
                reloadToken += 1
            }

            toolbarIconButton(systemName: "arrow.up.left.and.arrow.down.right", label: L("快速预览", "Quick Preview")) {
                Haptics.light()
                showFullScreen = true
            }

            Menu {
                if let html {
                    HTMLPreviewViewportMenuItems(
                        html: html,
                        viewport: $viewport,
                        zoomController: zoomController
                    )
                    Divider()
                }
                Button {
                    Haptics.light()
                    openActiveInFiles()
                } label: {
                    Label(L("在文件中打开", "Open in Files"), systemImage: "doc.text")
                }
                Button {
                    UIPasteboard.general.string = activeLink.target.rawDisplayPath
                    Haptics.light()
                    copiedPath = true
                    DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                        copiedPath = false
                    }
                } label: {
                    Label(copiedPath ? L("已复制路径", "Path Copied") : L("复制路径", "Copy Path"), systemImage: copiedPath ? "checkmark" : "doc.on.doc")
                }
            } label: {
                Image(systemName: "ellipsis")
                    .font(.system(size: 13, weight: .medium))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .frame(width: 28, height: 28)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel(L("HTML 预览选项", "HTML preview options"))

            toolbarIconButton(systemName: "chevron.up", label: L("收起预览", "Collapse preview"), action: onCollapse)
        }
        .padding(.leading, 12)
        .padding(.trailing, 6)
        .padding(.vertical, 5)
        .background(isUserBubble ? LeverTheme.surface : LeverTheme.surfaceElevated.opacity(0.65))
    }

    @ViewBuilder
    private var previewBody: some View {
        if let html {
            let mode = viewport.resolvedMode(for: html)
            SandboxedInteractiveHTMLWebView(
                html: html,
                isDark: colorScheme == .dark,
                currentPath: activeLink.target.path,
                assetContext: HTMLPreviewAssetContext(media: media, sourceKind: sourceKind),
                reloadToken: reloadToken,
                isFullScreen: false,
                viewportMode: mode,
                allowAutoPromoteToDesktop: viewport.isAutoMode,
                allowAutoExpandDesktopWidth: viewport.canAutoExpandDesktopWidth,
                zoomController: zoomController,
                onAutoDetectDesktopWidth: { detectedWidth in
                    viewport.recordRuntimeDesktopWidth(detectedWidth)
                },
                onOpenWebURL: { url in
                    if let web = PresentedWebURL(url: url) {
                        Haptics.light()
                        presentedWebURL = web
                    }
                },
                onNavigateHTML: { nextPath, fragment in
                    Haptics.light()
                    if nextPath == activeLink.target.path {
                        viewport.resetForReload()
                        forceReloadNext = true
                        reloadToken += 1
                    } else {
                        self.html = nil
                        self.sourceKind = nil
                        errorMessage = nil
                        viewport.resetForNewDocument()
                        navigatedLink = makeInlineHTMLPreviewLink(path: nextPath, fragment: fragment)
                    }
                }
            )
        } else if let errorMessage {
            VStack(spacing: 10) {
                Image(systemName: "doc.text.magnifyingglass")
                    .font(.system(size: 22))
                    .foregroundStyle(LeverTheme.inkTertiary)
                Text(errorMessage)
                    .font(.system(size: 12.5))
                    .foregroundStyle(LeverTheme.inkSecondary)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 16)
                Button {
                    Haptics.light()
                    forceReloadNext = true
                    reloadToken += 1
                } label: {
                    Text(L("重试", "Retry"))
                        .font(.system(size: 13, weight: .medium))
                        .foregroundStyle(LeverTheme.inkPrimary)
                        .padding(.horizontal, 14)
                        .padding(.vertical, 6)
                        .background(LeverTheme.surfacePill, in: Capsule())
                }
                .buttonStyle(.plain)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(LeverTheme.surfaceInset)
        } else {
            VStack(spacing: 8) {
                ProgressView()
                    .scaleEffect(0.85)
                    .tint(LeverTheme.inkSecondary)
                Text(L("正在加载预览…", "Loading preview…"))
                    .font(.system(size: 12))
                    .foregroundStyle(LeverTheme.inkTertiary)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(LeverTheme.surfaceInset)
        }
    }

    private func toolbarIconButton(
        systemName: String,
        label: String,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            Image(systemName: systemName)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(LeverTheme.inkSecondary)
                .frame(width: 28, height: 28)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    private func openActiveInFiles() {
        if navigatedLink == nil {
            onOpenInFiles()
        } else if let url = activeLink.openableURL {
            openURL(url)
        } else {
            onOpenInFiles()
        }
    }

    private func loadHTML() async {
        let currentTarget = activeLink.target
        let shouldForce = forceReloadNext
        forceReloadNext = false
        if !shouldForce,
           let device = media.device,
           let cached = InlineHTMLPreviewCache.shared.cachedDocument(
               for: InlineHTMLPreviewCache.shared.cacheKey(device: device, runId: media.runId, path: currentTarget.path)
           ) {
            html = cached.html
            sourceKind = cached.sourceKind
            errorMessage = nil
            return
        }
        errorMessage = nil
        do {
            let fetched = try await InlineHTMLPreviewCache.shared.fetchDocument(
                media: media,
                target: currentTarget,
                forceReload: shouldForce
            )
            guard !Task.isCancelled else { return }
            html = fetched.html
            sourceKind = fetched.sourceKind
            errorMessage = nil
        } catch {
            guard !Task.isCancelled else { return }
            if html == nil {
                errorMessage = error.localizedDescription
            }
        }
    }
}

private func makeInlineHTMLPreviewLink(path: String, fragment: String) -> InlineHTMLPreviewLink {
    let target = ChatFileLinkTarget(
        path: path,
        line: nil,
        column: nil,
        fragment: fragment,
        isExplicitDirectory: false,
        rawDisplayPath: path
    )
    let name = (path as NSString).lastPathComponent
    return InlineHTMLPreviewLink(
        label: name.isEmpty ? path : name,
        rawURL: "\(path)\(fragment)",
        target: target
    )
}

// MARK: - Full-Screen Interactive HTML Preview Sheet

struct FullScreenHTMLPreviewSheet: View {
    private let link: InlineHTMLPreviewLink?
    private let staticTitle: String
    private let staticDisplayPath: String?
    private let staticCurrentPath: String?
    private let staticAssetContext: HTMLPreviewAssetContext?
    private let initialHTML: String?
    private let initialSourceKind: HTMLPreviewSourceKind?
    private let onOpenInFiles: (() -> Void)?
    private let onReloadStatic: (() async throws -> String)?
    private let onNavigateStaticHTML: ((String, String) -> Void)?

    @Environment(\.dismiss) private var dismiss
    @Environment(\.leverMarkdownMedia) private var media
    @Environment(\.colorScheme) private var colorScheme
    @Environment(\.openURL) private var openURL
    @State private var navigatedLink: InlineHTMLPreviewLink?
    @State private var html: String?
    @State private var sourceKind: HTMLPreviewSourceKind?
    @State private var errorMessage: String?
    @State private var reloadToken = 0
    @State private var forceReloadNext = false
    @State private var presentedWebURL: PresentedWebURL?
    @State private var viewport: HTMLPreviewViewportState
    @State private var zoomController = HTMLPreviewZoomController()
    @State private var landscapeToken: UUID?
    @State private var isLandscape = false
    @State private var exportURL: URL?

    init(
        link: InlineHTMLPreviewLink,
        initialHTML: String?,
        initialSourceKind: HTMLPreviewSourceKind? = nil,
        initialViewport: HTMLPreviewViewportState = HTMLPreviewViewportState(),
        onOpenInFiles: (() -> Void)? = nil
    ) {
        self.link = link
        self.staticTitle = link.title
        self.staticDisplayPath = link.target.rawDisplayPath
        self.staticCurrentPath = link.target.path
        self.staticAssetContext = nil
        self.initialHTML = initialHTML
        self.initialSourceKind = initialSourceKind
        self.onOpenInFiles = onOpenInFiles
        self.onReloadStatic = nil
        self.onNavigateStaticHTML = nil
        _viewport = State(initialValue: initialViewport)
    }

    init(
        title: String,
        displayPath: String? = nil,
        currentPath: String? = nil,
        assetContext: HTMLPreviewAssetContext? = nil,
        html: String,
        initialViewport: HTMLPreviewViewportState = HTMLPreviewViewportState(),
        onReload: (() async throws -> String)? = nil,
        onNavigateHTML: ((String, String) -> Void)? = nil
    ) {
        self.link = nil
        self.staticTitle = title
        self.staticDisplayPath = displayPath
        self.staticCurrentPath = currentPath
        self.staticAssetContext = assetContext
        self.initialHTML = html
        self.initialSourceKind = nil
        self.onOpenInFiles = nil
        self.onReloadStatic = onReload
        self.onNavigateStaticHTML = onNavigateHTML
        _viewport = State(initialValue: initialViewport)
        _html = State(initialValue: html)
    }

    private var activeLink: InlineHTMLPreviewLink? {
        navigatedLink ?? link
    }

    private var activeTitle: String {
        activeLink?.title ?? staticTitle
    }

    private var activeCurrentPath: String? {
        activeLink?.target.path ?? staticCurrentPath
    }

    private var activeDisplayPath: String? {
        activeLink?.target.rawDisplayPath ?? staticDisplayPath
    }

    private var loadTaskID: String {
        "\(activeCurrentPath ?? staticTitle)|\(reloadToken)"
    }

    private var exportTaskID: String {
        "\(activeTitle)|\(html?.hashValue ?? 0)"
    }

    private var canRotateOnPhone: Bool {
        UIDevice.current.userInterfaceIdiom == .phone
    }

    var body: some View {
        NavigationStack {
            Group {
                if let html {
                    let mode = viewport.resolvedMode(for: html)
                    SandboxedInteractiveHTMLWebView(
                        html: html,
                        isDark: colorScheme == .dark,
                        currentPath: activeCurrentPath,
                        assetContext: staticAssetContext ?? HTMLPreviewAssetContext(media: media, sourceKind: sourceKind),
                        reloadToken: reloadToken,
                        isFullScreen: true,
                        viewportMode: mode,
                        allowAutoPromoteToDesktop: viewport.isAutoMode,
                        allowAutoExpandDesktopWidth: viewport.canAutoExpandDesktopWidth,
                        zoomController: zoomController,
                        onAutoDetectDesktopWidth: { detectedWidth in
                            viewport.recordRuntimeDesktopWidth(detectedWidth)
                        },
                        onOpenWebURL: { url in
                            if let web = PresentedWebURL(url: url) {
                                Haptics.light()
                                presentedWebURL = web
                            }
                        },
                        onNavigateHTML: { nextPath, fragment in
                            Haptics.light()
                            if let activeLink {
                                if nextPath == activeLink.target.path {
                                    viewport.resetForReload()
                                    forceReloadNext = true
                                    reloadToken += 1
                                } else {
                                    self.html = nil
                                    self.sourceKind = nil
                                    errorMessage = nil
                                    viewport.resetForNewDocument()
                                    navigatedLink = makeInlineHTMLPreviewLink(path: nextPath, fragment: fragment)
                                }
                            } else if let onNavigateStaticHTML {
                                if nextPath == staticCurrentPath {
                                    viewport.resetForReload()
                                    forceReloadNext = true
                                    reloadToken += 1
                                } else {
                                    dismiss()
                                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.28) {
                                        onNavigateStaticHTML(nextPath, fragment)
                                    }
                                }
                            }
                        }
                    )
                    .ignoresSafeArea(.container, edges: .bottom)
                } else if let errorMessage {
                    VStack(spacing: 12) {
                        Text(errorMessage)
                            .font(.system(size: 13.5))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .multilineTextAlignment(.center)
                            .padding(.horizontal, 24)
                        Button(L("重试", "Retry")) {
                            viewport.resetForReload()
                            forceReloadNext = true
                            reloadToken += 1
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.canvas)
                } else {
                    ProgressView(L("正在加载预览…", "Loading preview…"))
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background(LeverTheme.canvas)
                }
            }
            .navigationTitle(activeTitle)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button(L("关闭", "Close")) { dismiss() }
                        .foregroundStyle(LeverTheme.inkPrimary)
                }
                ToolbarItemGroup(placement: .primaryAction) {
                    if let html {
                        let mode = viewport.resolvedMode(for: html)
                        Button {
                            Haptics.light()
                            viewport.toggleMode(for: html)
                        } label: {
                            Text(mode.shortLabel)
                                .font(.system(size: 13, weight: .medium))
                        }
                        .accessibilityLabel(
                            mode.isDesktop
                                ? L("当前桌面视图，点按切换为手机视图", "Desktop view, tap to switch to mobile view")
                                : L("当前手机视图，点按切换为桌面视图", "Mobile view, tap to switch to desktop view")
                        )

                        Button {
                            Haptics.light()
                            zoomController.toggleZoom()
                        } label: {
                            Image(
                                systemName: zoomController.isZoomedIn
                                    ? "arrow.down.right.and.arrow.up.left"
                                    : "plus.magnifyingglass"
                            )
                        }
                        .accessibilityLabel(zoomController.isZoomedIn ? L("适应屏幕宽度", "Fit to width") : L("放大阅读", "Zoom in"))
                    }

                    if canRotateOnPhone {
                        Button {
                            Haptics.light()
                            AppOrientationLock.shared.setLandscape(!isLandscape)
                        } label: {
                            Image(
                                systemName: isLandscape
                                    ? "rectangle.portrait.rotate"
                                    : "rectangle.landscape.rotate"
                            )
                        }
                        .accessibilityLabel(isLandscape ? L("切换为竖屏", "Switch to portrait") : L("切换为横屏", "Switch to landscape"))
                    }

                    Menu {
                        if let html {
                            HTMLPreviewViewportMenuItems(
                                html: html,
                                viewport: $viewport,
                                zoomController: zoomController
                            )
                            Divider()
                        }

                        if activeLink != nil || onReloadStatic != nil {
                            Button {
                                Haptics.light()
                                viewport.resetForReload()
                                forceReloadNext = true
                                reloadToken += 1
                            } label: {
                                Label(L("刷新", "Reload"), systemImage: "arrow.clockwise")
                            }
                        }

                        if let exportURL {
                            ShareLink(item: exportURL) {
                                Label(L("分享 HTML 文件", "Share HTML File"), systemImage: "square.and.arrow.up")
                            }
                        }

                        if let activeLink, onOpenInFiles != nil || activeLink.openableURL != nil {
                            Button {
                                let targetURL = navigatedLink != nil ? activeLink.openableURL : nil
                                dismiss()
                                DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) {
                                    if let targetURL {
                                        openURL(targetURL)
                                    } else {
                                        onOpenInFiles?()
                                    }
                                }
                            } label: {
                                Label(L("在文件中打开", "Open in Files"), systemImage: "doc.text")
                            }
                        }

                        if let path = activeDisplayPath, !path.isEmpty {
                            Button {
                                UIPasteboard.general.string = path
                                Haptics.light()
                            } label: {
                                Label(L("复制路径", "Copy Path"), systemImage: "doc.on.doc")
                            }
                        }
                    } label: {
                        Image(systemName: "ellipsis.circle")
                    }
                    .accessibilityLabel(L("更多操作", "More actions"))
                }
            }
        }
        .tint(LeverTheme.inkPrimary)
        .inAppWebSheet(url: $presentedWebURL)
        .onGeometryChange(for: Bool.self) { $0.size.width > $0.size.height } action: { landscape in
            if isLandscape != landscape {
                isLandscape = landscape
            }
        }
        .onAppear {
            if landscapeToken == nil {
                landscapeToken = AppOrientationLock.shared.acquireLandscape()
            }
            if html == nil, navigatedLink == nil, let initialHTML {
                html = initialHTML
                sourceKind = initialSourceKind
            }
        }
        .onDisappear {
            if let token = landscapeToken {
                landscapeToken = nil
                AppOrientationLock.shared.releaseLandscape(token)
            }
            HTMLPreviewTempFile.remove(exportURL)
            exportURL = nil
        }
        .task(id: exportTaskID) {
            HTMLPreviewTempFile.remove(exportURL)
            exportURL = nil
            guard let currentHTML = html else { return }
            let suggestedName = activeTitle
            let written = await Task.detached(priority: .utility) {
                HTMLPreviewTempFile.write(currentHTML, suggestedName: suggestedName)
            }.value
            guard !Task.isCancelled else {
                HTMLPreviewTempFile.remove(written)
                return
            }
            exportURL = written
        }
        .task(id: loadTaskID) {
            if html != nil && !forceReloadNext { return }
            let shouldForce = forceReloadNext
            forceReloadNext = false
            errorMessage = nil
            do {
                if let activeLink {
                    let fetched = try await InlineHTMLPreviewCache.shared.fetchDocument(
                        media: media,
                        target: activeLink.target,
                        forceReload: shouldForce
                    )
                    guard !Task.isCancelled else { return }
                    html = fetched.html
                    sourceKind = fetched.sourceKind
                } else if let onReloadStatic {
                    let fetched = try await onReloadStatic()
                    guard !Task.isCancelled else { return }
                    html = fetched
                }
            } catch {
                guard !Task.isCancelled else { return }
                if html == nil {
                    errorMessage = error.localizedDescription
                }
            }
        }
    }
}
