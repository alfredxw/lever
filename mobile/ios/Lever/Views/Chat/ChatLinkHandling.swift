import SafariServices
import SwiftUI
import UIKit

// MARK: - In-App WebView Sheet (SFSafariViewController)

struct PresentedWebURL: Identifiable, Hashable {
    let url: URL
    var id: String { url.absoluteString }

    init?(url: URL) {
        guard let scheme = url.scheme?.lowercased(),
              scheme == "http" || scheme == "https",
              url.host != nil else {
            return nil
        }
        self.url = url
    }

    init?(string: String) {
        let trimmed = string.trimmingCharacters(in: .whitespacesAndNewlines)
        let normalized = trimmed.hasPrefix("//") ? "https:\(trimmed)" : trimmed
        guard let parsed = URL(string: normalized) else { return nil }
        self.init(url: parsed)
    }
}

struct SafariWebViewSheet: UIViewControllerRepresentable {
    let url: URL

    func makeUIViewController(context: Context) -> SFSafariViewController {
        let config = SFSafariViewController.Configuration()
        config.entersReaderIfAvailable = false
        config.barCollapsingEnabled = true
        let vc = SFSafariViewController(url: url, configuration: config)
        vc.dismissButtonStyle = .close
        vc.preferredControlTintColor = .label
        return vc
    }

    func updateUIViewController(_ uiViewController: SFSafariViewController, context: Context) {}
}

extension View {
    func inAppWebSheet(url: Binding<PresentedWebURL?>) -> some View {
        sheet(item: url) { item in
            SafariWebViewSheet(url: item.url)
                .ignoresSafeArea()
        }
    }
}

// MARK: - Inline Image Preview Presenter Environment

struct PresentedChatImage: Identifiable {
    let id = UUID()
    let title: String
    let image: UIImage
}

struct ChatImagePreviewAction: Sendable {
    let handler: @MainActor @Sendable (UIImage, String) -> Void

    @MainActor func callAsFunction(_ image: UIImage, title: String) {
        handler(image, title)
    }
}

extension EnvironmentValues {
    @Entry var leverPreviewImage: ChatImagePreviewAction? = nil
}

// MARK: - Chat File & Web Link Resolution (Aligned with web/src/features/chat/chatFileLinks.ts)

struct ChatFileLinkTarget: Equatable, Hashable, Sendable {
    let path: String
    let line: Int?
    let column: Int?
    let fragment: String
    let isExplicitDirectory: Bool
    let rawDisplayPath: String

    var isHTML: Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return ext == "html" || ext == "htm"
    }

    var isImage: Bool {
        let ext = (path as NSString).pathExtension.lowercased()
        return ["png", "jpg", "jpeg", "gif", "webp", "bmp", "ico", "svg", "heic", "heif"].contains(ext)
    }
}

enum ChatLinkDestination: Equatable, Sendable {
    case web(URL)
    case system(URL)
    case anchor(String)
    case file(ChatFileLinkTarget)
    case unsupported
}

struct ResolvedWorkspaceTarget: Equatable, Hashable, Sendable {
    let root: WorkspaceRoot
    let path: String
    let line: Int?
    let isDirectory: Bool
}

enum ChatLinkResolver {
    private static let lineFragmentRegex = try! NSRegularExpression(
        pattern: #"^#?L(\d+)(?:C(\d+))?(?:-L?\d+(?:C\d+)?)?$"#,
        options: [.caseInsensitive]
    )
    private static let colonLineSuffixRegex = try! NSRegularExpression(
        pattern: #":(\d+)(?::(\d+))?(?:-\d+(?::\d+)?)?$"#
    )
    private static let schemePrefixRegex = try! NSRegularExpression(
        pattern: #"^([a-z][a-z\d+.-]*):"#,
        options: [.caseInsensitive]
    )
    private static let windowsDriveRegex = try! NSRegularExpression(
        pattern: #"^[a-z]:[\\/]"#,
        options: [.caseInsensitive]
    )

    static func parseLineFragment(_ fragment: String) -> (line: Int, column: Int?)? {
        let trimmed = fragment.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return nil }
        let ns = trimmed as NSString
        let range = NSRange(location: 0, length: ns.length)
        guard let m = lineFragmentRegex.firstMatch(in: trimmed, range: range),
              m.range(at: 1).location != NSNotFound,
              let line = Int(ns.substring(with: m.range(at: 1))),
              line > 0 else {
            return nil
        }
        var col: Int? = nil
        if m.range(at: 2).location != NSNotFound {
            col = Int(ns.substring(with: m.range(at: 2)))
        }
        return (line, col)
    }

    static func classify(_ url: URL) -> ChatLinkDestination {
        classify(raw: url.absoluteString)
    }

    static func classify(raw: String) -> ChatLinkDestination {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return .unsupported }

        if trimmed.hasPrefix("#") {
            return .anchor(String(trimmed.dropFirst()))
        }
        if trimmed.hasPrefix("//") {
            if let web = URL(string: "https:\(trimmed)"), web.host != nil {
                return .web(web)
            }
            return .unsupported
        }

        let lower = trimmed.lowercased()
        if lower.hasPrefix("https://") || lower.hasPrefix("http://") {
            if let web = URL(string: trimmed), web.host != nil {
                return .web(web)
            }
            return .unsupported
        }
        if lower.hasPrefix("mailto:") || lower.hasPrefix("tel:") || lower.hasPrefix("sms:") {
            if let sys = URL(string: trimmed) {
                return .system(sys)
            }
            return .unsupported
        }
        if lower.hasPrefix("javascript:") || lower.hasPrefix("data:") || lower.hasPrefix("vbscript:") || lower.hasPrefix("blob:") {
            return .unsupported
        }

        if let target = parseFileTarget(trimmed) {
            return .file(target)
        }
        return .unsupported
    }

    static func parseFileTarget(_ raw: String) -> ChatFileLinkTarget? {
        var value = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !value.isEmpty,
              !value.hasPrefix("?"),
              !value.hasPrefix("#"),
              !value.hasPrefix("//") else {
            return nil
        }

        var fragment = ""
        if let hashIdx = value.firstIndex(of: "#") {
            fragment = String(value[hashIdx...])
            value = String(value[..<hashIdx])
        }
        if let qIdx = value.firstIndex(of: "?") {
            value = String(value[..<qIdx])
        }

        let scheme = extractScheme(value)
        var isURL = false
        if scheme == "file" || scheme == "sandbox" {
            isURL = true
            if scheme == "file" {
                // Handle file:///..., file://localhost/..., and reject remote hosts like file://evil.com/...
                // Avoid URL.path double-decoding so filenames containing %25 decode exactly once below.
                let afterScheme = String(value.dropFirst("file:".count))
                if afterScheme.hasPrefix("///") {
                    value = String(afterScheme.dropFirst(2))
                } else if afterScheme.lowercased().hasPrefix("//localhost/") {
                    value = String(afterScheme.dropFirst("//localhost".count))
                } else if afterScheme.hasPrefix("//") {
                    return nil
                } else if afterScheme.hasPrefix("/") {
                    value = afterScheme
                } else {
                    return nil
                }
            } else {
                // sandbox:/path or sandbox:///path
                var stripped = String(value.dropFirst("sandbox:".count))
                if stripped.hasPrefix("//") {
                    stripped = String(stripped.dropFirst(2))
                }
                guard stripped.hasPrefix("/") else { return nil }
                value = stripped
            }
        } else if scheme == "http" || scheme == "https" {
            return nil
        }

        if let decoded = value.removingPercentEncoding {
            value = decoded
        }

        // Convert /C:/foo to C:/foo when coming from file:///C:/foo
        if isURL, value.hasPrefix("/"), value.count >= 4 {
            let dropped = String(value.dropFirst())
            if isWindowsDrivePath(dropped) {
                value = dropped
            }
        }

        // Extract optional :line[:col] suffix
        var suffixLine: Int? = nil
        var suffixCol: Int? = nil
        let nsVal = value as NSString
        if let m = colonLineSuffixRegex.firstMatch(in: value, range: NSRange(location: 0, length: nsVal.length)) {
            let lineStr = nsVal.substring(with: m.range(at: 1))
            if let line = Int(lineStr), line > 0 {
                suffixLine = line
                if m.range(at: 2).location != NSNotFound {
                    suffixCol = Int(nsVal.substring(with: m.range(at: 2)))
                }
                value = nsVal.substring(to: m.range.location)
            }
        }

        guard !value.isEmpty,
              !value.hasPrefix("//"),
              !value.hasPrefix("\\\\"),
              !value.unicodeScalars.contains(where: { $0.value < 0x20 || $0.value == 0x7F }) else {
            return nil
        }

        let absolute = isAbsoluteHostPath(value)
        // Reject unknown URI schemes (e.g. "slack://...", "vscode://...") after stripping :line suffix
        if !absolute, let remainingScheme = extractScheme(value), !remainingScheme.isEmpty {
            return nil
        }

        let normalizedSlashes = value.replacingOccurrences(of: "\\", with: "/")
        let isExplicitDirectory = normalizedSlashes.hasSuffix("/") && normalizedSlashes.count > 1

        var finalLine = suffixLine
        var finalCol = suffixCol
        var finalFragment = fragment
        if finalLine == nil, let hashLoc = parseLineFragment(fragment) {
            finalLine = hashLoc.line
            finalCol = hashLoc.column
            finalFragment = ""
        }

        return ChatFileLinkTarget(
            path: normalizedSlashes,
            line: finalLine,
            column: finalCol,
            fragment: finalFragment,
            isExplicitDirectory: isExplicitDirectory,
            rawDisplayPath: normalizedSlashes
        )
    }

    static func resolveWorkspaceTarget(
        _ target: ChatFileLinkTarget,
        roots: [WorkspaceRoot],
        primaryRootId: String?
    ) -> ResolvedWorkspaceTarget? {
        guard !roots.isEmpty else { return nil }
        let primaryRoot = roots.first(where: { $0.id == primaryRootId }) ?? roots.first!
        var candidatePath = target.path

        // Expand ~/ against a matching home prefix inferred from the workspace roots (e.g. /Users/<name>)
        if candidatePath.hasPrefix("~/") || candidatePath == "~" {
            if let homePrefix = inferHomePrefix(from: roots) {
                let tail = candidatePath == "~" ? "" : String(candidatePath.dropFirst(2))
                candidatePath = tail.isEmpty ? homePrefix : "\(homePrefix)/\(tail)"
            }
        }

        guard let normalized = normalizeWorkspacePath(candidatePath, cwd: primaryRoot.path) else {
            return nil
        }

        let isWin = isWindowsDrivePath(normalized)
        let comparable = isWin ? normalized.lowercased() : normalized

        // Match longest workspace root first (exact parity with resolveWorkspaceFile in filePaths.ts)
        let sortedRoots: [(root: WorkspaceRoot, normPath: String)] = roots.compactMap { root in
            guard let nr = normalizeWorkspacePath(root.path, cwd: nil) else { return nil }
            let trimmed = nr.count > 1 ? nr.trimmingCharacters(in: CharacterSet(charactersIn: "/")) : nr
            let restored = nr.hasPrefix("/") && !trimmed.hasPrefix("/") ? "/\(trimmed)" : trimmed
            return (root, restored)
        }.sorted { $0.normPath.count > $1.normPath.count }

        for item in sortedRoots {
            let compRoot = isWin ? item.normPath.lowercased() : item.normPath
            if comparable == compRoot {
                return ResolvedWorkspaceTarget(root: item.root, path: ".", line: nil, isDirectory: true)
            }
            let prefix = compRoot.hasSuffix("/") ? compRoot : "\(compRoot)/"
            if comparable.hasPrefix(prefix), normalized.count > prefix.count {
                let rel = String(normalized.dropFirst(prefix.count))
                return ResolvedWorkspaceTarget(
                    root: item.root,
                    path: rel,
                    line: target.isExplicitDirectory ? nil : target.line,
                    isDirectory: target.isExplicitDirectory
                )
            }
        }

        return nil
    }

    static func isHostPath(_ value: String) -> Bool {
        value == "~" || value.hasPrefix("~/") || value.hasPrefix("~\\") || isAbsoluteHostPath(value)
    }

    static func normalizeHostPath(_ raw: String) -> String? {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty,
              !trimmed.hasPrefix("//"),
              !trimmed.hasPrefix("\\\\"),
              !trimmed.unicodeScalars.contains(where: { $0.value < 0x20 || $0.value == 0x7F }) else {
            return nil
        }
        let clean = trimmed.replacingOccurrences(of: "\\", with: "/")
        if clean == "~" {
            return "~"
        }
        if clean.hasPrefix("~/") {
            var parts: [String] = []
            for seg in clean.dropFirst(2).split(separator: "/", omittingEmptySubsequences: true) {
                if seg == "." { continue }
                if seg == ".." {
                    if parts.isEmpty { return nil }
                    parts.removeLast()
                } else {
                    parts.append(String(seg))
                }
            }
            return parts.isEmpty ? "~" : "~/\(parts.joined(separator: "/"))"
        }
        guard isAbsoluteHostPath(clean) else { return nil }
        return normalizeWorkspacePath(clean, cwd: nil)
    }

    static func resolveHostTarget(_ target: ChatFileLinkTarget) -> String? {
        normalizeHostPath(target.path)
    }

    static func hostParentDirectory(of hostPath: String) -> String {
        let clean = hostPath.replacingOccurrences(of: "\\", with: "/")
        if clean == "/" || clean == "~" {
            return clean
        }
        let trimmed = clean.count > 1 ? clean.trimmingCharacters(in: CharacterSet(charactersIn: "/")) : clean
        let restored = clean.hasPrefix("/") ? "/\(trimmed)" : trimmed
        if isWindowsDrivePath(restored) && restored.count <= 3 {
            return String(restored.prefix(2)) + "/"
        }
        guard let slash = restored.lastIndex(of: "/") else {
            return restored
        }
        if slash == restored.startIndex {
            return "/"
        }
        let prefix = String(restored[..<slash])
        if prefix.count == 2 && prefix.hasSuffix(":") {
            return "\(prefix)/"
        }
        return prefix
    }

    static func joinHostPath(_ directory: String, _ child: String) -> String {
        let cleanDir = directory.replacingOccurrences(of: "\\", with: "/")
        let cleanChild = child.replacingOccurrences(of: "\\", with: "/")
        if isHostPath(cleanChild) {
            return normalizeHostPath(cleanChild) ?? cleanChild
        }
        let joined: String
        if cleanDir.hasSuffix("/") {
            joined = "\(cleanDir)\(cleanChild)"
        } else {
            joined = "\(cleanDir)/\(cleanChild)"
        }
        return normalizeHostPath(joined) ?? joined
    }

    private static func extractScheme(_ value: String) -> String? {
        let ns = value as NSString
        guard let m = schemePrefixRegex.firstMatch(in: value, range: NSRange(location: 0, length: ns.length)),
              m.range(at: 1).location != NSNotFound else {
            return nil
        }
        return ns.substring(with: m.range(at: 1)).lowercased()
    }

    private static func isWindowsDrivePath(_ value: String) -> Bool {
        let ns = value as NSString
        return windowsDriveRegex.firstMatch(in: value, range: NSRange(location: 0, length: ns.length)) != nil
    }

    private static func isAbsoluteHostPath(_ value: String) -> Bool {
        value.hasPrefix("/") || value.hasPrefix("\\") || isWindowsDrivePath(value)
    }

    private static func inferHomePrefix(from roots: [WorkspaceRoot]) -> String? {
        for r in roots {
            let norm = r.path.replacingOccurrences(of: "\\", with: "/")
            let parts = norm.split(separator: "/").map(String.init)
            if parts.count >= 2, norm.hasPrefix("/Users/") || norm.hasPrefix("/home/") {
                return "/" + parts.prefix(2).joined(separator: "/")
            }
        }
        return nil
    }

    private static func normalizeWorkspacePath(_ target: String, cwd: String?) -> String? {
        let cleanTarget = target.replacingOccurrences(of: "\\", with: "/")
        let abs = isAbsoluteHostPath(cleanTarget)
        if !abs && (cwd == nil || cwd!.isEmpty) { return nil }
        let combined = abs ? cleanTarget : "\(cwd!.replacingOccurrences(of: "\\", with: "/"))/\(cleanTarget)"

        var drive = ""
        var body = combined
        if isWindowsDrivePath(combined) {
            drive = String(combined.prefix(2))
            body = String(combined.dropFirst(2))
        }

        var parts: [String] = []
        for seg in body.split(separator: "/", omittingEmptySubsequences: true) {
            if seg == "." { continue }
            if seg == ".." {
                if parts.isEmpty { return nil }
                parts.removeLast()
            } else {
                parts.append(String(seg))
            }
        }
        if !drive.isEmpty {
            return "\(drive)/\(parts.joined(separator: "/"))"
        }
        return "\(combined.hasPrefix("/") ? "/" : "")\(parts.joined(separator: "/"))"
    }
}

// MARK: - Citation Processor (Aligned with web/src/features/chat/chatCitations.ts)

enum ChatCitationProcessor {
    private static let puaStart: Character = "\u{E200}"
    private static let puaEnd: Character = "\u{E201}"
    private static let puaSep: Character = "\u{E202}"

    private static let trimBeforeAfter: Set<Character> = [
        " ", "\t", "\n", "\r", ".", ",", ";", ":", "!", "?", ")", "]", "}",
        "。", "，", "；", "：", "！", "？", "）", "】", "》", "、"
    ]

    private static let processedCache: NSCache<NSString, NSString> = {
        let c = NSCache<NSString, NSString>()
        c.countLimit = 256
        c.totalCostLimit = 2 * 1024 * 1024
        return c
    }()

    private static func fastCacheKey(text: String, citations: [Citation]?) -> NSString {
        var hash: UInt64 = 14_695_981_039_346_656_037
        for b in text.utf8 {
            hash ^= UInt64(b)
            hash &*= 1_099_511_628_211
        }
        if let citations {
            for cite in citations {
                hash ^= UInt64(bitPattern: Int64(cite.offset))
                hash &*= 1_099_511_628_211
                for source in cite.sources {
                    for b in source.url.utf8 {
                        hash ^= UInt64(b)
                        hash &*= 1_099_511_628_211
                    }
                    if let title = source.title {
                        for b in title.utf8 {
                            hash ^= UInt64(b)
                            hash &*= 1_099_511_628_211
                        }
                    }
                }
            }
        }
        return "\(text.utf8.count)|\(citations?.count ?? 0)|\(hash)" as NSString
    }

    /// Strips any raw OpenAI/Codex PUA citation markers outside code blocks, and appends
    /// clickable markdown citation links when structured `citations` are provided.
    static func process(text: String, citations: [Citation]?, streaming: Bool) -> String {
        let hasCitations = !(citations?.isEmpty ?? true)
        if !hasCitations && !text.contains(puaStart) {
            return text
        }
        if !streaming {
            let key = fastCacheKey(text: text, citations: citations)
            if let hit = processedCache.object(forKey: key) {
                return hit as String
            }
            let cleaned = stripRawMarkers(text, streaming: false)
            let result = hasCitations ? injectCitationLinks(into: cleaned, citations: citations!) : cleaned
            processedCache.setObject(result as NSString, forKey: key, cost: result.utf8.count)
            return result
        }
        let cleaned = stripRawMarkers(text, streaming: streaming)
        guard let citations, !citations.isEmpty else { return cleaned }
        return injectCitationLinks(into: cleaned, citations: citations)
    }

    static func stripRawMarkers(_ raw: String, streaming: Bool) -> String {
        guard raw.contains(puaStart) else { return raw }
        var out = ""
        out.reserveCapacity(raw.count)

        let chars = Array(raw)
        let n = chars.count
        var i = 0
        var atLineStart = true
        var fenceChar: Character? = nil
        var fenceLen = 0
        var inlineCodeLen = 0

        func trimTrailingSpace() {
            if out.count >= 2, out.last == " " {
                let prevIdx = out.index(out.endIndex, offsetBy: -2)
                let prev = out[prevIdx]
                if prev != " " && prev != "\n" && prev != "\t" {
                    out.removeLast()
                }
            }
        }

        while i < n {
            if atLineStart && inlineCodeLen == 0 {
                atLineStart = false
                if let fence = scanFenceLine(chars, from: i, openChar: fenceChar, openLen: fenceLen) {
                    out.append(contentsOf: chars[i..<fence.next])
                    fenceChar = fence.char
                    fenceLen = fence.count
                    i = fence.next
                    atLineStart = i > 0 && chars[i - 1] == "\n"
                    continue
                }
            }

            if fenceLen > 0 {
                var nl = i
                while nl < n && chars[nl] != "\n" { nl += 1 }
                let end = nl < n ? nl + 1 : n
                out.append(contentsOf: chars[i..<end])
                i = end
                atLineStart = true
                continue
            }

            if chars[i] == "`" {
                var end = i
                while end < n && chars[end] == "`" { end += 1 }
                let runLen = end - i
                if inlineCodeLen == 0 {
                    if hasClosingBackticks(chars, from: end, length: runLen) {
                        inlineCodeLen = runLen
                    }
                } else if runLen == inlineCodeLen {
                    inlineCodeLen = 0
                }
                out.append(contentsOf: chars[i..<end])
                i = end
                continue
            }

            if inlineCodeLen == 0 && chars[i] == puaStart {
                let afterStart = i + 1
                var closeIdx: Int? = nil
                var scan = afterStart
                while scan < n {
                    let ch = chars[scan]
                    if ch == "\n" || ch == puaStart { break }
                    if ch == puaEnd {
                        closeIdx = scan
                        break
                    }
                    scan += 1
                }
                if let closeIdx {
                    let body = String(chars[afterStart..<closeIdx])
                    if let sep = body.firstIndex(of: puaSep) {
                        let kind = String(body[..<sep])
                        if kind == "cite" || kind == "filecite" {
                            let afterEnd = closeIdx + 1
                            if afterEnd >= n || chars[afterEnd] == puaStart || trimBeforeAfter.contains(chars[afterEnd]) {
                                trimTrailingSpace()
                            }
                            i = afterEnd
                            continue
                        }
                    }
                } else {
                    let tail = String(chars[afterStart..<n])
                    let hasNL = tail.contains("\n")
                    let isPartial = tail.hasPrefix("cite\(puaSep)")
                        || tail.hasPrefix("filecite\(puaSep)")
                        || "cite\(puaSep)".hasPrefix(tail)
                        || "filecite\(puaSep)".hasPrefix(tail)
                    if streaming && !hasNL && isPartial {
                        trimTrailingSpace()
                        break
                    }
                    if !streaming && (tail.hasPrefix("cite\(puaSep)") || tail.hasPrefix("filecite\(puaSep)")) {
                        var nl = afterStart
                        while nl < n && chars[nl] != "\n" { nl += 1 }
                        if nl >= n || chars[nl] == puaStart || trimBeforeAfter.contains(chars[nl]) {
                            trimTrailingSpace()
                        }
                        i = nl
                        continue
                    }
                }
            }

            let ch = chars[i]
            out.append(ch)
            atLineStart = ch == "\n"
            i += 1
        }

        return out
    }

    private static func injectCitationLinks(into text: String, citations: [Citation]) -> String {
        let utf16Count = text.utf16.count
        var normalized: [(offset: Int, sources: [CitationSource])] = []
        for cit in citations {
            var seen = Set<String>()
            var valid: [CitationSource] = []
            for src in cit.sources {
                guard let url = URL(string: src.url.trimmingCharacters(in: .whitespacesAndNewlines)),
                      let scheme = url.scheme?.lowercased(),
                      (scheme == "http" || scheme == "https"),
                      url.host != nil,
                      !seen.contains(url.absoluteString) else {
                    continue
                }
                seen.insert(url.absoluteString)
                valid.append(CitationSource(title: src.title?.trimmingCharacters(in: .whitespacesAndNewlines), url: url.absoluteString))
            }
            guard !valid.isEmpty else { continue }
            let clamped = max(0, min(utf16Count, cit.offset))
            normalized.append((clamped, valid))
        }
        guard !normalized.isEmpty else { return text }
        normalized.sort { $0.offset < $1.offset }

        // Merge same-offset citations
        var merged: [(offset: Int, sources: [CitationSource])] = []
        for item in normalized {
            if let last = merged.last, last.offset == item.offset {
                var existing = Set(last.sources.map(\.url))
                var combined = last.sources
                for s in item.sources where !existing.contains(s.url) {
                    existing.insert(s.url)
                    combined.append(s)
                }
                merged[merged.count - 1] = (last.offset, combined)
            } else {
                merged.append(item)
            }
        }

        let codeRanges = findCodeUTF16Ranges(in: text)
        var out = ""
        out.reserveCapacity(text.utf8.count + merged.count * 40)
        var cursorUTF16 = 0
        var cursorU16Idx = text.utf16.startIndex
        var codeRangeIdx = 0

        @inline(__always)
        func advanceUTF16(to target: Int) -> String.Index {
            let clamped = max(cursorUTF16, min(utf16Count, target))
            let delta = clamped - cursorUTF16
            if delta > 0 {
                cursorU16Idx = text.utf16.index(cursorU16Idx, offsetBy: delta)
                cursorUTF16 = clamped
            }
            return String.Index(cursorU16Idx, within: text) ?? text.endIndex
        }

        for item in merged {
            while codeRangeIdx < codeRanges.count && codeRanges[codeRangeIdx].upperBound <= item.offset {
                codeRangeIdx += 1
            }
            if codeRangeIdx < codeRanges.count {
                let r = codeRanges[codeRangeIdx]
                if item.offset > r.lowerBound && item.offset < r.upperBound {
                    continue
                }
            }
            let startIdx = String.Index(cursorU16Idx, within: text) ?? text.endIndex
            let endIdx = advanceUTF16(to: item.offset)
            if endIdx >= startIdx {
                out.append(contentsOf: text[startIdx..<endIdx])
            }
            let links = item.sources.prefix(3).map { src -> String in
                let domain = citationDomain(src.url)
                let label = escapeMarkdownLabel(domain)
                return "[\(label)](\(src.url))"
            }.joined(separator: " ")
            if !links.isEmpty {
                out.append(" \(links)")
            }
        }
        let tailIdx = String.Index(cursorU16Idx, within: text) ?? text.endIndex
        if tailIdx < text.endIndex {
            out.append(contentsOf: text[tailIdx...])
        }
        return out
    }

    private static func citationDomain(_ rawURL: String) -> String {
        guard let host = URL(string: rawURL)?.host else { return L("来源", "Source") }
        return host.hasPrefix("www.") ? String(host.dropFirst(4)) : host
    }

    private static func escapeMarkdownLabel(_ label: String) -> String {
        label
            .replacingOccurrences(of: "[", with: "\\[")
            .replacingOccurrences(of: "]", with: "\\]")
    }

    private static func scanFenceLine(
        _ chars: [Character],
        from start: Int,
        openChar: Character?,
        openLen: Int
    ) -> (next: Int, char: Character?, count: Int)? {
        let n = chars.count
        var p = start
        var spaces = 0
        while spaces < 3 && p < n && chars[p] == " " { p += 1; spaces += 1 }
        guard p < n, chars[p] == "`" || chars[p] == "~" else { return nil }
        let c = chars[p]
        var runEnd = p
        while runEnd < n && chars[runEnd] == c { runEnd += 1 }
        let count = runEnd - p
        guard count >= 3 else { return nil }
        var nl = runEnd
        while nl < n && chars[nl] != "\n" { nl += 1 }
        let lineEnd = nl < n ? nl + 1 : n
        let rest = chars[runEnd..<nl]
        if openLen == 0 {
            if c == "`" && rest.contains("`") { return nil }
            return (lineEnd, c, count)
        }
        if c == openChar && count >= openLen && rest.allSatisfy({ $0 == " " || $0 == "\t" || $0 == "\r" }) {
            return (lineEnd, nil, 0)
        }
        return nil
    }

    private static func hasClosingBackticks(_ chars: [Character], from start: Int, length: Int) -> Bool {
        let n = chars.count
        var i = start
        while i < n {
            if chars[i] == "\n", i + 1 < n, chars[i + 1] == "\n" { return false }
            if chars[i] != "`" { i += 1; continue }
            var end = i
            while end < n && chars[end] == "`" { end += 1 }
            if end - i == length { return true }
            i = end
        }
        return false
    }

    private static func findCodeUTF16Ranges(in text: String) -> [Range<Int>] {
        let chars = Array(text)
        let n = chars.count
        var charToUTF16: [Int] = []
        charToUTF16.reserveCapacity(n + 1)
        var acc = 0
        for ch in chars {
            charToUTF16.append(acc)
            acc += ch.utf16.count
        }
        charToUTF16.append(acc)

        var ranges: [Range<Int>] = []
        var i = 0
        var atLineStart = true
        var fenceChar: Character? = nil
        var fenceLen = 0
        var fenceStart = -1
        var inlineLen = 0
        var inlineStart = -1

        while i < n {
            if atLineStart && inlineLen == 0 {
                atLineStart = false
                if let fence = scanFenceLine(chars, from: i, openChar: fenceChar, openLen: fenceLen) {
                    if fenceLen == 0 {
                        fenceStart = i
                    } else {
                        ranges.append(charToUTF16[fenceStart]..<charToUTF16[fence.next])
                        fenceStart = -1
                    }
                    fenceChar = fence.char
                    fenceLen = fence.count
                    i = fence.next
                    atLineStart = i > 0 && chars[i - 1] == "\n"
                    continue
                }
            }
            if fenceLen > 0 {
                while i < n && chars[i] != "\n" { i += 1 }
                if i < n { i += 1 }
                atLineStart = true
                continue
            }
            if chars[i] == "`" {
                var end = i
                while end < n && chars[end] == "`" { end += 1 }
                let runLen = end - i
                if inlineLen == 0 {
                    if hasClosingBackticks(chars, from: end, length: runLen) {
                        inlineLen = runLen
                        inlineStart = i
                    }
                } else if runLen == inlineLen {
                    ranges.append(charToUTF16[inlineStart]..<charToUTF16[end])
                    inlineLen = 0
                    inlineStart = -1
                }
                i = end
                continue
            }
            atLineStart = chars[i] == "\n"
            i += 1
        }
        if fenceStart >= 0 {
            ranges.append(charToUTF16[fenceStart]..<charToUTF16[n])
        }
        return ranges
    }
}

// MARK: - Unified Chat Link & Inline Image Sheet Modifier

struct ChatLinkContext {
    let device: DeviceInfo?
    let agentId: String
    let agentName: String?
    let agentRoots: [WorkspaceRoot]
    let primaryRootId: String?
}

private struct PresentedWorkspaceLink: Identifiable {
    let id = UUID()
    let device: DeviceInfo
    let agentId: String
    let agentName: String?
    let roots: [WorkspaceRoot]
    let primaryRootId: String?
    let destination: InitialWorkspaceDestination
}

private struct UnopenableLinkNotice: Identifiable {
    let id = UUID()
    let title: String
    let message: String
    let copyablePath: String?
}

private struct ChatLinkHandlingModifier: ViewModifier {
    let context: ChatLinkContext

    @State private var webURL: PresentedWebURL?
    @State private var workspaceLink: PresentedWorkspaceLink?
    @State private var notice: UnopenableLinkNotice?
    @State private var previewImage: PresentedChatImage?
    @State private var imageZoomed = false

    func body(content: Content) -> some View {
        content
            .environment(\.openURL, OpenURLAction { url in
                handleURL(url)
            })
            .environment(\.leverPreviewImage, ChatImagePreviewAction { image, title in
                Haptics.light()
                previewImage = PresentedChatImage(title: title.isEmpty ? L("图片预览", "Image Preview") : title, image: image)
            })
            .inAppWebSheet(url: $webURL)
            .sheet(item: $workspaceLink) { item in
                WorkspaceSheetView(
                    device: item.device,
                    agentId: item.agentId,
                    agentName: item.agentName,
                    initialRoots: item.roots,
                    initialPrimaryRootId: item.primaryRootId,
                    initialTab: .files,
                    initialDestination: item.destination
                )
            }
            .fullScreenCover(item: $previewImage, onDismiss: {
                imageZoomed = false
            }) { item in
                ChatImageZoomSheet(item: item, zoomed: $imageZoomed)
            }
            .alert(
                notice?.title ?? L("无法打开链接", "Unable to Open Link"),
                isPresented: Binding(get: { notice != nil }, set: { if !$0 { notice = nil } })
            ) {
                if let path = notice?.copyablePath, !path.isEmpty {
                    Button(L("复制路径", "Copy Path")) {
                        UIPasteboard.general.string = path
                        Haptics.light()
                        notice = nil
                    }
                }
                Button(L("好", "OK"), role: .cancel) {
                    notice = nil
                }
            } message: {
                Text(notice?.message ?? "")
            }
    }

    private func handleURL(_ url: URL) -> OpenURLAction.Result {
        switch ChatLinkResolver.classify(url) {
        case .web(let validURL):
            if let presented = PresentedWebURL(url: validURL) {
                Haptics.light()
                dismissKeyboard()
                webURL = presented
                return .handled
            }
            return .discarded

        case .system(let sysURL):
            UIApplication.shared.open(sysURL)
            return .handled

        case .anchor:
            return .handled

        case .file(let target):
            Haptics.light()
            dismissKeyboard()
            openFileTarget(target)
            return .handled

        case .unsupported:
            return .discarded
        }
    }

    private func openFileTarget(_ target: ChatFileLinkTarget) {
        if let reason = NodeAction.workspace.unavailable(on: context.device) {
            notice = UnopenableLinkNotice(
                title: L("无法打开文件", "Unable to Open File"),
                message: "\(reason)\n\n\(target.rawDisplayPath)",
                copyablePath: target.rawDisplayPath
            )
            return
        }
        guard let device = context.device else { return }

        if let resolved = ChatLinkResolver.resolveWorkspaceTarget(
            target,
            roots: context.agentRoots,
            primaryRootId: context.primaryRootId
        ) {
            presentResolved(resolved, target: target, device: device, roots: context.agentRoots, primaryRootId: context.primaryRootId)
            return
        }

        // Agent roots might not have been loaded yet (or were updated on Desktop) — fetch fresh roots once.
        let agentId = context.agentId
        Task {
            do {
                let fetched = try await WorkspaceAPI.fetchRoots(device: device.id, agent: agentId)
                if let resolved = ChatLinkResolver.resolveWorkspaceTarget(
                    target,
                    roots: fetched.roots,
                    primaryRootId: fetched.primaryRootId
                ) {
                    presentResolved(resolved, target: target, device: device, roots: fetched.roots, primaryRootId: fetched.primaryRootId)
                } else if let hostPath = ChatLinkResolver.resolveHostTarget(target) {
                    if device.supportsHostFiles {
                        let isRootDir = hostPath == "/" || hostPath == "~" || (hostPath.count == 3 && hostPath.hasSuffix(":/"))
                        let dest: InitialWorkspaceDestination = (target.isExplicitDirectory || isRootDir)
                            ? .hostDirectory(path: hostPath)
                            : .hostFile(
                                path: hostPath,
                                highlightLine: target.line,
                                preferHTMLPreview: target.isHTML
                            )
                        workspaceLink = PresentedWorkspaceLink(
                            device: device,
                            agentId: context.agentId,
                            agentName: context.agentName,
                            roots: fetched.roots,
                            primaryRootId: fetched.primaryRootId,
                            destination: dest
                        )
                    } else {
                        notice = UnopenableLinkNotice(
                            title: L("需要升级电脑端", "Update Lever Desktop"),
                            message: L("该文件位于当前 Agent 的允许工作区之外，请先将电脑端 Lever 升级到最新版本后即可只读预览。\n\n\(target.rawDisplayPath)", "This file is outside this Agent's allowed workspace. Update Lever Desktop to the latest version for read-only preview.\n\n\(target.rawDisplayPath)"),
                            copyablePath: target.rawDisplayPath
                        )
                    }
                } else {
                    notice = UnopenableLinkNotice(
                        title: L("路径不在工作区内", "Path Outside Workspace"),
                        message: L("该文件位于当前 Agent 的允许工作区之外，手机端暂不支持直接读取。\n\n\(target.rawDisplayPath)", "This file is outside this Agent's allowed workspace and cannot be read directly on mobile.\n\n\(target.rawDisplayPath)"),
                        copyablePath: target.rawDisplayPath
                    )
                }
            } catch {
                notice = UnopenableLinkNotice(
                    title: L("无法打开文件", "Unable to Open File"),
                    message: "\(error.localizedDescription)\n\n\(target.rawDisplayPath)",
                    copyablePath: target.rawDisplayPath
                )
            }
        }
    }

    private func presentResolved(
        _ resolved: ResolvedWorkspaceTarget,
        target: ChatFileLinkTarget,
        device: DeviceInfo,
        roots: [WorkspaceRoot],
        primaryRootId: String?
    ) {
        let dest: InitialWorkspaceDestination = resolved.isDirectory
            ? .directory(root: resolved.root, path: resolved.path)
            : .file(
                root: resolved.root,
                path: resolved.path,
                highlightLine: resolved.line,
                preferHTMLPreview: target.isHTML
            )
        workspaceLink = PresentedWorkspaceLink(
            device: device,
            agentId: context.agentId,
            agentName: context.agentName,
            roots: roots,
            primaryRootId: primaryRootId,
            destination: dest
        )
    }
}

extension View {
    func chatLinkHandling(_ context: ChatLinkContext) -> some View {
        modifier(ChatLinkHandlingModifier(context: context))
    }
}

// MARK: - Full-Screen Chat Inline Image Zoom Sheet

private struct ChatImageZoomSheet: View {
    let item: PresentedChatImage
    @Binding var zoomed: Bool
    @Environment(\.dismiss) private var dismiss
    @State private var tempURL: URL?
    @State private var feedback: String?

    var body: some View {
        NavigationStack {
            ZoomImage(image: item.image, zoomed: $zoomed)
                .background(LeverTheme.canvas)
                .simultaneousGesture(
                    DragGesture().onEnded { value in
                        if !zoomed && value.translation.height > 100 && abs(value.translation.width) < value.translation.height {
                            dismiss()
                        }
                    }
                )
                .navigationTitle(item.title)
                .navigationBarTitleDisplayMode(.inline)
                .toolbar {
                    ToolbarItem(placement: .cancellationAction) {
                        Button(L("关闭", "Close")) { dismiss() }
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    if let tempURL {
                        ToolbarItemGroup(placement: .primaryAction) {
                            Button {
                                Task {
                                    do {
                                        try await PhotoLibrarySaver.save(fileURL: tempURL)
                                        Haptics.success()
                                        feedback = L("已保存到相册", "Saved to Photos")
                                    } catch {
                                        feedback = error.localizedDescription
                                    }
                                }
                            } label: {
                                Label(L("保存到相册", "Save to Photos"), systemImage: "square.and.arrow.down")
                            }
                            ShareLink(item: tempURL)
                        }
                    }
                }
        }
        .task {
            let img = item.image
            let title = item.title
            tempURL = await Task.detached {
                guard let data = img.pngData() else { return nil }
                let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
                try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: false)
                let base = (title as NSString).lastPathComponent
                let safe = ["", ".", "..", "/"].contains(base) ? "image.png" : base
                let fileName = safe.lowercased().hasSuffix(".png") ? safe : "\(safe).png"
                let url = dir.appendingPathComponent(fileName)
                do {
                    try data.write(to: url, options: [.atomic, .completeFileProtection])
                    return url
                } catch {
                    try? FileManager.default.removeItem(at: dir)
                    return nil
                }
            }.value
        }
        .onDisappear {
            if let tempURL {
                try? FileManager.default.removeItem(at: tempURL.deletingLastPathComponent())
            }
        }
        .alert(L("图片", "Image"), isPresented: Binding(get: { feedback != nil }, set: { if !$0 { feedback = nil } })) {
            Button(L("好", "OK")) {}
        } message: {
            Text(feedback ?? "")
        }
    }
}
