import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

// MARK: - Markdown Formatting Actions & Pure Editing Logic

enum MarkdownEditAction: String, CaseIterable, Identifiable {
    case heading
    case bold
    case italic
    case strikethrough
    case inlineCode
    case codeBlock
    case bulletList
    case numberedList
    case checklist
    case blockquote
    case link

    var id: String { rawValue }

    var label: String {
        switch self {
        case .heading: return L("标题", "Heading")
        case .bold: return L("粗体", "Bold")
        case .italic: return L("斜体", "Italic")
        case .strikethrough: return L("删除线", "Strikethrough")
        case .inlineCode: return L("行内代码", "Inline Code")
        case .codeBlock: return L("代码块", "Code Block")
        case .bulletList: return L("无序列表", "Bullet List")
        case .numberedList: return L("有序列表", "Numbered List")
        case .checklist: return L("待办列表", "Checklist")
        case .blockquote: return L("引用", "Quote")
        case .link: return L("链接", "Link")
        }
    }

    var systemImage: String? {
        switch self {
        case .heading: return nil
        case .bold: return "bold"
        case .italic: return "italic"
        case .strikethrough: return "strikethrough"
        case .inlineCode: return "chevron.left.forwardslash.chevron.right"
        case .codeBlock: return "curlybraces"
        case .bulletList: return "list.bullet"
        case .numberedList: return "list.number"
        case .checklist: return "checklist"
        case .blockquote: return "text.quote"
        case .link: return "link"
        }
    }

    var textGlyph: String? {
        switch self {
        case .heading: return "H"
        default: return nil
        }
    }
}

struct MarkdownTextMutation: Equatable {
    let replaceRange: NSRange
    let replacement: String
    let newSelection: NSRange
}

enum MarkdownEditingLogic {
    private static let fenceRegex = try! NSRegularExpression(pattern: #"^\s*(`{3,}|~{3,})"#)
    private static let headingPrefixRegex = try! NSRegularExpression(pattern: #"^(#{1,6})\s+"#)
    private static let taskLineRegex = try! NSRegularExpression(pattern: #"^(\s*)([-*+])\s+\[[ xX]\]\s+(.*)$"#)
    private static let bulletLineRegex = try! NSRegularExpression(pattern: #"^(\s*)([-*+])\s+(.*)$"#)
    private static let orderedLineRegex = try! NSRegularExpression(pattern: #"^(\s*)(\d+)\.\s+(.*)$"#)
    private static let quoteLineRegex = try! NSRegularExpression(pattern: #"^(\s*>+)\s+(.*)$"#)

    /// Returns true when the UTF-16 `location` sits inside an unclosed fenced code block.
    static func isInsideFencedCodeBlock(in text: NSString, at location: Int) -> Bool {
        let clamped = max(0, min(location, text.length))
        var inFence = false
        var fenceChar: unichar = 0
        var fenceLen = 0
        var pos = 0

        while pos < clamped {
            let lineRange = text.lineRange(for: NSRange(location: pos, length: 0))
            if lineRange.location >= clamped { break }
            let lineEnd = min(NSMaxRange(lineRange), clamped)
            let line = text.substring(with: NSRange(location: lineRange.location, length: lineEnd - lineRange.location))
                .trimmingCharacters(in: .newlines)
            let nsLine = line as NSString
            if let match = fenceRegex.firstMatch(in: line, range: NSRange(location: 0, length: nsLine.length)) {
                let marker = nsLine.substring(with: match.range(at: 1))
                let ch = (marker as NSString).character(at: 0)
                if !inFence {
                    inFence = true
                    fenceChar = ch
                    fenceLen = marker.count
                } else if ch == fenceChar && marker.count >= fenceLen {
                    let tail = nsLine.substring(from: NSMaxRange(match.range(at: 1)))
                    if tail.trimmingCharacters(in: .whitespaces).isEmpty {
                        inFence = false
                        fenceChar = 0
                        fenceLen = 0
                    }
                }
            }
            pos = NSMaxRange(lineRange)
            if lineRange.length == 0 { break }
        }
        return inFence
    }

    /// Computes smart Markdown list/checklist/blockquote continuation when pressing Return.
    /// Returns `nil` when a plain newline should be inserted.
    static func smartReturnEdit(in text: NSString, at location: Int) -> MarkdownTextMutation? {
        let clamped = max(0, min(location, text.length))
        guard !isInsideFencedCodeBlock(in: text, at: clamped) else { return nil }

        let lineRange = text.lineRange(for: NSRange(location: clamped, length: 0))
        let prefixLen = clamped - lineRange.location
        guard prefixLen > 0 else { return nil }

        // Only continue lists based on content before the caret on the current line.
        let beforeCaret = text.substring(with: NSRange(location: lineRange.location, length: prefixLen))
        let nsBefore = beforeCaret as NSString
        let fullBefore = NSRange(location: 0, length: nsBefore.length)

        // Check whether there is any non-newline trailing text after caret on this line.
        let afterEnd = NSMaxRange(lineRange)
        let afterCaretRaw = afterEnd > clamped
            ? text.substring(with: NSRange(location: clamped, length: afterEnd - clamped))
            : ""
        let hasTrailingOnLine = !afterCaretRaw.trimmingCharacters(in: .newlines).isEmpty

        if let m = taskLineRegex.firstMatch(in: beforeCaret, range: fullBefore) {
            let indent = nsBefore.substring(with: m.range(at: 1))
            let bullet = nsBefore.substring(with: m.range(at: 2))
            let content = nsBefore.substring(with: m.range(at: 3))
            if content.trimmingCharacters(in: .whitespaces).isEmpty && !hasTrailingOnLine {
                return MarkdownTextMutation(
                    replaceRange: NSRange(location: lineRange.location, length: prefixLen),
                    replacement: "",
                    newSelection: NSRange(location: lineRange.location, length: 0)
                )
            }
            let insertion = "\n\(indent)\(bullet) [ ] "
            return MarkdownTextMutation(
                replaceRange: NSRange(location: clamped, length: 0),
                replacement: insertion,
                newSelection: NSRange(location: clamped + (insertion as NSString).length, length: 0)
            )
        }

        if let m = bulletLineRegex.firstMatch(in: beforeCaret, range: fullBefore) {
            let indent = nsBefore.substring(with: m.range(at: 1))
            let bullet = nsBefore.substring(with: m.range(at: 2))
            let content = nsBefore.substring(with: m.range(at: 3))
            if content.trimmingCharacters(in: .whitespaces).isEmpty && !hasTrailingOnLine {
                return MarkdownTextMutation(
                    replaceRange: NSRange(location: lineRange.location, length: prefixLen),
                    replacement: "",
                    newSelection: NSRange(location: lineRange.location, length: 0)
                )
            }
            let insertion = "\n\(indent)\(bullet) "
            return MarkdownTextMutation(
                replaceRange: NSRange(location: clamped, length: 0),
                replacement: insertion,
                newSelection: NSRange(location: clamped + (insertion as NSString).length, length: 0)
            )
        }

        if let m = orderedLineRegex.firstMatch(in: beforeCaret, range: fullBefore) {
            let indent = nsBefore.substring(with: m.range(at: 1))
            let number = Int(nsBefore.substring(with: m.range(at: 2))) ?? 1
            let content = nsBefore.substring(with: m.range(at: 3))
            if content.trimmingCharacters(in: .whitespaces).isEmpty && !hasTrailingOnLine {
                return MarkdownTextMutation(
                    replaceRange: NSRange(location: lineRange.location, length: prefixLen),
                    replacement: "",
                    newSelection: NSRange(location: lineRange.location, length: 0)
                )
            }
            let insertion = "\n\(indent)\(number + 1). "
            return MarkdownTextMutation(
                replaceRange: NSRange(location: clamped, length: 0),
                replacement: insertion,
                newSelection: NSRange(location: clamped + (insertion as NSString).length, length: 0)
            )
        }

        if let m = quoteLineRegex.firstMatch(in: beforeCaret, range: fullBefore) {
            let marker = nsBefore.substring(with: m.range(at: 1))
            let content = nsBefore.substring(with: m.range(at: 2))
            if content.trimmingCharacters(in: .whitespaces).isEmpty && !hasTrailingOnLine {
                return MarkdownTextMutation(
                    replaceRange: NSRange(location: lineRange.location, length: prefixLen),
                    replacement: "",
                    newSelection: NSRange(location: lineRange.location, length: 0)
                )
            }
            let insertion = "\n\(marker) "
            return MarkdownTextMutation(
                replaceRange: NSRange(location: clamped, length: 0),
                replacement: insertion,
                newSelection: NSRange(location: clamped + (insertion as NSString).length, length: 0)
            )
        }

        return nil
    }

    /// Computes the text mutation for a Markdown formatting toolbar button.
    static func apply(_ action: MarkdownEditAction, to text: NSString, selectedRange: NSRange) -> MarkdownTextMutation {
        let loc = max(0, min(selectedRange.location, text.length))
        let len = max(0, min(selectedRange.length, text.length - loc))
        let safeRange = NSRange(location: loc, length: len)

        switch action {
        case .bold:
            return wrapSelection(in: text, range: safeRange, marker: "**")
        case .italic:
            return wrapSelection(in: text, range: safeRange, marker: "*")
        case .strikethrough:
            return wrapSelection(in: text, range: safeRange, marker: "~~")
        case .inlineCode:
            return wrapSelection(in: text, range: safeRange, marker: "`")
        case .codeBlock:
            return insertCodeBlock(in: text, range: safeRange)
        case .heading:
            return cycleHeading(in: text, range: safeRange)
        case .bulletList:
            return toggleLinePrefix(in: text, range: safeRange, prefix: "- ")
        case .numberedList:
            return toggleNumberedList(in: text, range: safeRange)
        case .checklist:
            return toggleLinePrefix(in: text, range: safeRange, prefix: "- [ ] ")
        case .blockquote:
            return toggleLinePrefix(in: text, range: safeRange, prefix: "> ")
        case .link:
            return insertLink(in: text, range: safeRange)
        }
    }

    private static func wrapSelection(in text: NSString, range: NSRange, marker: String) -> MarkdownTextMutation {
        let markerLen = (marker as NSString).length
        let selected = text.substring(with: range)

        // Toggle off if the selection itself is already wrapped by the marker.
        if range.length >= markerLen * 2,
           selected.hasPrefix(marker),
           selected.hasSuffix(marker) {
            let inner = String(selected.dropFirst(marker.count).dropLast(marker.count))
            return MarkdownTextMutation(
                replaceRange: range,
                replacement: inner,
                newSelection: NSRange(location: range.location, length: (inner as NSString).length)
            )
        }

        // Toggle off if immediately surrounded by the marker outside the selection.
        if range.location >= markerLen,
           NSMaxRange(range) + markerLen <= text.length {
            let before = text.substring(with: NSRange(location: range.location - markerLen, length: markerLen))
            let after = text.substring(with: NSRange(location: NSMaxRange(range), length: markerLen))
            let sameAsDoubleStar = marker == "*"
                && range.location >= 2
                && NSMaxRange(range) + 2 <= text.length
                && text.substring(with: NSRange(location: range.location - 2, length: 2)) == "**"
                && text.substring(with: NSRange(location: NSMaxRange(range), length: 2)) == "**"
            if before == marker && after == marker && !sameAsDoubleStar {
                return MarkdownTextMutation(
                    replaceRange: NSRange(location: range.location - markerLen, length: range.length + markerLen * 2),
                    replacement: selected,
                    newSelection: NSRange(location: range.location - markerLen, length: range.length)
                )
            }
        }

        let wrapped = "\(marker)\(selected)\(marker)"
        let newCursor = range.length == 0
            ? NSRange(location: range.location + markerLen, length: 0)
            : NSRange(location: range.location + markerLen, length: range.length)
        return MarkdownTextMutation(replaceRange: range, replacement: wrapped, newSelection: newCursor)
    }

    private static func insertCodeBlock(in text: NSString, range: NSRange) -> MarkdownTextMutation {
        let selected = text.substring(with: range)
        let needsLeadingNewline = range.location > 0 && text.character(at: range.location - 1) != 0x0A
        let needsTrailingNewline = NSMaxRange(range) < text.length && text.character(at: NSMaxRange(range)) != 0x0A
        let lead = needsLeadingNewline ? "\n" : ""
        let trail = needsTrailingNewline ? "\n" : ""
        let prefix = "\(lead)```\n"
        let replacement = "\(prefix)\(selected)\n```\(trail)"
        let innerStart = range.location + (prefix as NSString).length
        let newSel = NSRange(location: innerStart, length: (selected as NSString).length)
        return MarkdownTextMutation(replaceRange: range, replacement: replacement, newSelection: newSel)
    }

    private static func insertLink(in text: NSString, range: NSRange) -> MarkdownTextMutation {
        let selected = text.substring(with: range)
        if selected.isEmpty {
            let replacement = "[](url)"
            return MarkdownTextMutation(
                replaceRange: range,
                replacement: replacement,
                newSelection: NSRange(location: range.location + 1, length: 0)
            )
        }
        let replacement = "[\(selected)](url)"
        let urlStart = range.location + 1 + (selected as NSString).length + 2
        return MarkdownTextMutation(
            replaceRange: range,
            replacement: replacement,
            newSelection: NSRange(location: urlStart, length: 3)
        )
    }

    private static func affectedBlockRange(in text: NSString, range: NSRange) -> NSRange {
        let raw = text.lineRange(for: range)
        if raw.length > 0, text.character(at: NSMaxRange(raw) - 1) == 0x0A {
            return NSRange(location: raw.location, length: raw.length - 1)
        }
        return raw
    }

    private static func cycleHeading(in text: NSString, range: NSRange) -> MarkdownTextMutation {
        let blockRange = affectedBlockRange(in: text, range: range)
        let block = text.substring(with: blockRange)
        let lines = block.components(separatedBy: "\n")
        let updated = lines.map { line -> String in
            let ns = line as NSString
            if let m = headingPrefixRegex.firstMatch(in: line, range: NSRange(location: 0, length: ns.length)) {
                let hashes = ns.substring(with: m.range(at: 1))
                let rest = ns.substring(from: NSMaxRange(m.range))
                if hashes.count >= 3 {
                    return rest
                }
                return "\(hashes)# \(rest)"
            }
            return "# \(line)"
        }
        let replacement = updated.joined(separator: "\n")
        let newLoc = blockRange.location + (replacement as NSString).length
        return MarkdownTextMutation(
            replaceRange: blockRange,
            replacement: replacement,
            newSelection: NSRange(location: newLoc, length: 0)
        )
    }

    private static func toggleLinePrefix(in text: NSString, range: NSRange, prefix: String) -> MarkdownTextMutation {
        let blockRange = affectedBlockRange(in: text, range: range)
        let block = text.substring(with: blockRange)
        let lines = block.components(separatedBy: "\n")
        let allHavePrefix = lines.allSatisfy { $0.hasPrefix(prefix) }
        let updated = lines.map { line -> String in
            if allHavePrefix {
                return String(line.dropFirst(prefix.count))
            }
            if line.hasPrefix(prefix) { return line }
            return prefix + line
        }
        let replacement = updated.joined(separator: "\n")
        let newLoc = blockRange.location + (replacement as NSString).length
        return MarkdownTextMutation(
            replaceRange: blockRange,
            replacement: replacement,
            newSelection: NSRange(location: newLoc, length: 0)
        )
    }

    private static let numberedListRegex = try! NSRegularExpression(pattern: #"^\d+\.\s+"#)

    private static func toggleNumberedList(in text: NSString, range: NSRange) -> MarkdownTextMutation {
        let blockRange = affectedBlockRange(in: text, range: range)
        let block = text.substring(with: blockRange)
        let lines = block.components(separatedBy: "\n")
        let numberedRegex = Self.numberedListRegex
        let allNumbered = lines.allSatisfy { line in
            let ns = line as NSString
            return numberedRegex.firstMatch(in: line, range: NSRange(location: 0, length: ns.length)) != nil
        }
        let updated = lines.enumerated().map { idx, line -> String in
            let ns = line as NSString
            if allNumbered, let m = numberedRegex.firstMatch(in: line, range: NSRange(location: 0, length: ns.length)) {
                return ns.substring(from: NSMaxRange(m.range))
            }
            if numberedRegex.firstMatch(in: line, range: NSRange(location: 0, length: ns.length)) != nil {
                return line
            }
            return "\(idx + 1). \(line)"
        }
        let replacement = updated.joined(separator: "\n")
        let newLoc = blockRange.location + (replacement as NSString).length
        return MarkdownTextMutation(
            replaceRange: blockRange,
            replacement: replacement,
            newSelection: NSRange(location: newLoc, length: 0)
        )
    }
}

// MARK: - Live Lossless Markdown Syntax Highlighter

enum MarkdownSyntaxStyler {
    private static let maxHighlightLength = 16_000

    private static let fenceRegex = try! NSRegularExpression(pattern: #"^\s*(`{3,}|~{3,})"#)
    private static let headingRegex = try! NSRegularExpression(pattern: #"^(#{1,6})(\s+)(.*)$"#)
    private static let quoteRegex = try! NSRegularExpression(pattern: #"^(\s*>+)(\s?)(.*)$"#)
    private static let hrRegex = try! NSRegularExpression(pattern: #"^\s{0,3}([-*_])(?:\s*\1){2,}\s*$"#)
    private static let taskRegex = try! NSRegularExpression(pattern: #"^(\s*[-*+]\s+)(\[[ xX]\])(\s+)(.*)$"#)
    private static let bulletRegex = try! NSRegularExpression(pattern: #"^(\s*[-*+]\s+)"#)
    private static let orderedRegex = try! NSRegularExpression(pattern: #"^(\s*\d+\.\s+)"#)

    private static let inlineCodeRegex = try! NSRegularExpression(pattern: #"(`+)([^`\n]+?)\1"#)
    private static let boldItalicRegex = try! NSRegularExpression(pattern: #"(\*\*\*)([^\s*](?:[^*\n]*?[^\s*])?)(\*\*\*)"#)
    private static let boldRegex = try! NSRegularExpression(pattern: #"(\*\*|__)([^\s*_](?:[^*\n]*?[^\s*_])?)\1"#)
    private static let italicStarRegex = try! NSRegularExpression(pattern: #"(?<!\*)(\*)(?!\*)([^\s*](?:[^*\n]*?[^\s*])?)(?<!\*)(\*)(?!\*)"#)
    private static let italicUnderscoreRegex = try! NSRegularExpression(pattern: #"(?<![\w_])(_)(?!_)([^\s_](?:[^_\n]*?[^\s_])?)(?<!_)(_)(?![\w_])"#)
    private static let strikeRegex = try! NSRegularExpression(pattern: #"(~~)([^\s~](?:[^~\n]*?[^\s~])?)(~~)"#)
    private static let linkRegex = try! NSRegularExpression(pattern: #"(\[)([^\]\n]+)(\]\()([^\)\n]+)(\))"#)
    private static let refTokenRegex = try! NSRegularExpression(pattern: #"(?:^|\s)([@$][^\s,，。!?()\[\]{}]+)"#)

    private static let bodyFont = UIFont.systemFont(ofSize: 15, weight: .regular)
    private static let boldFont = UIFont.systemFont(ofSize: 15, weight: .semibold)
    private static let italicFont = UIFont.italicSystemFont(ofSize: 15)
    private static let boldItalicFont: UIFont = {
        if let desc = UIFont.systemFont(ofSize: 15, weight: .semibold).fontDescriptor.withSymbolicTraits([.traitBold, .traitItalic]) {
            return UIFont(descriptor: desc, size: 15)
        }
        return UIFont.systemFont(ofSize: 15, weight: .semibold)
    }()
    private static let codeFont = UIFont.monospacedSystemFont(ofSize: 13.5, weight: .regular)
    private static let fenceMarkerFont = UIFont.monospacedSystemFont(ofSize: 13, weight: .medium)
    private static let listMarkerFont = UIFont.monospacedDigitSystemFont(ofSize: 14.5, weight: .semibold)

    private static let headingFonts: [UIFont] = [
        UIFont.systemFont(ofSize: 19, weight: .bold),
        UIFont.systemFont(ofSize: 17.5, weight: .bold),
        UIFont.systemFont(ofSize: 16, weight: .semibold),
        UIFont.systemFont(ofSize: 15, weight: .semibold),
        UIFont.systemFont(ofSize: 15, weight: .semibold),
        UIFont.systemFont(ofSize: 15, weight: .semibold),
    ]

    private static let inkPrimary = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.957, green: 0.957, blue: 0.965, alpha: 1)
            : UIColor(red: 0.067, green: 0.067, blue: 0.078, alpha: 1)
    }

    private static let inkSecondary = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.631, green: 0.631, blue: 0.667, alpha: 1)
            : UIColor(red: 0.322, green: 0.322, blue: 0.357, alpha: 1)
    }

    private static let markerColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.48, green: 0.48, blue: 0.52, alpha: 1)
            : UIColor(red: 0.56, green: 0.56, blue: 0.60, alpha: 1)
    }

    private static let codeBgColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor.white.withAlphaComponent(0.085)
            : UIColor.black.withAlphaComponent(0.055)
    }

    private static let linkColor = UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0.376, green: 0.647, blue: 0.980, alpha: 1)
            : UIColor(red: 0.145, green: 0.388, blue: 0.922, alpha: 1)
    }

    static func baseAttributes(lineSpacing: CGFloat) -> [NSAttributedString.Key: Any] {
        let para = NSMutableParagraphStyle()
        para.lineSpacing = lineSpacing
        return [
            .font: bodyFont,
            .foregroundColor: inkPrimary,
            .paragraphStyle: para,
        ]
    }

    /// Applies lossless attribute-only Markdown syntax styling to `textView.textStorage`.
    /// Must only be called when `textView.markedTextRange == nil`.
    @MainActor
    static func apply(to textView: LeverMarkdownUITextView, lineSpacing: CGFloat, incremental: Bool = false) {
        guard textView.markedTextRange == nil else { return }
        let storage = textView.textStorage
        let fullLen = storage.length
        let base = baseAttributes(lineSpacing: lineSpacing)

        let ns = storage.string as NSString
        let fullRange = NSRange(location: 0, length: fullLen)
        var range = fullRange
        // Only fences carry state across lines. An edit after the last closed
        // fence can be styled locally unless it introduces a new fence.
        if incremental, fullLen <= maxHighlightLength,
           let localStart = textView.lineLocalStart,
           let edit = textView.pendingCharacterEdit, NSMaxRange(edit) <= fullLen {
            // Include both sides of inserted/deleted line breaks, including CRLF.
            let start = max(0, edit.location - 1)
            let end = min(fullLen, NSMaxRange(edit) + 1)
            let lines = ns.lineRange(for: NSRange(location: start, length: end - start))
            if lines.location >= localStart,
               ns.range(of: "```", options: .literal, range: lines).location == NSNotFound,
               ns.range(of: "~~~", options: .literal, range: lines).location == NSNotFound {
                range = lines
            }
        }
        textView.pendingCharacterEdit = nil
        if range == fullRange {
            textView.lineLocalStart = fullLen <= maxHighlightLength ? 0 : nil
        }
        guard fullLen > 0 else {
            textView.typingAttributes = base
            return
        }

        storage.beginEditing()
        storage.setAttributes(base, range: range)

        if fullLen <= maxHighlightLength {
            var inFence = false
            var fenceChar: unichar = 0
            var fenceLen = 0
            var pos = range.location

            while pos < NSMaxRange(range) {
                let rawLineRange = ns.lineRange(for: NSRange(location: pos, length: 0))
                let trimmedLen: Int = {
                    var l = rawLineRange.length
                    while l > 0 {
                        let ch = ns.character(at: rawLineRange.location + l - 1)
                        if ch == 0x0A || ch == 0x0D { l -= 1 } else { break }
                    }
                    return l
                }()
                let lineRange = NSRange(location: rawLineRange.location, length: trimmedLen)
                let lineText = trimmedLen > 0 ? ns.substring(with: lineRange) : ""
                let localRange = NSRange(location: 0, length: trimmedLen)

                if let fenceMatch = fenceRegex.firstMatch(in: lineText, range: localRange) {
                    let marker = (lineText as NSString).substring(with: fenceMatch.range(at: 1))
                    let ch = (marker as NSString).character(at: 0)
                    if !inFence {
                        inFence = true
                        textView.lineLocalStart = nil
                        fenceChar = ch
                        fenceLen = marker.count
                        storage.addAttributes([
                            .font: fenceMarkerFont,
                            .foregroundColor: markerColor,
                        ], range: lineRange)
                    } else if ch == fenceChar && marker.count >= fenceLen,
                              (lineText as NSString).substring(from: NSMaxRange(fenceMatch.range(at: 1)))
                                .trimmingCharacters(in: .whitespaces).isEmpty {
                        inFence = false
                        textView.lineLocalStart = NSMaxRange(rawLineRange)
                        fenceChar = 0
                        fenceLen = 0
                        storage.addAttributes([
                            .font: fenceMarkerFont,
                            .foregroundColor: markerColor,
                        ], range: lineRange)
                    } else {
                        storage.addAttributes([
                            .font: codeFont,
                            .foregroundColor: inkPrimary,
                            .backgroundColor: codeBgColor,
                        ], range: lineRange)
                    }
                } else if inFence {
                    if trimmedLen > 0 {
                        storage.addAttributes([
                            .font: codeFont,
                            .foregroundColor: inkPrimary,
                            .backgroundColor: codeBgColor,
                        ], range: lineRange)
                    }
                } else if trimmedLen > 0 {
                    styleLine(lineText, at: lineRange.location, in: storage)
                }

                pos = NSMaxRange(rawLineRange)
                if rawLineRange.length == 0 { break }
            }
        }

        storage.endEditing()
        textView.typingAttributes = base
    }

    private static let inlineMarkers = CharacterSet(charactersIn: "`*_[~@$")

    private static func styleLine(_ line: String, at offset: Int, in storage: NSTextStorage) {
        let nsLine = line as NSString
        let full = NSRange(location: 0, length: nsLine.length)

        func shifted(_ r: NSRange) -> NSRange {
            NSRange(location: offset + r.location, length: r.length)
        }

        // Thematic break
        if hrRegex.firstMatch(in: line, range: full) != nil {
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(full))
            return
        }

        // Block-level markers
        if let m = headingRegex.firstMatch(in: line, range: full) {
            let level = max(1, min(m.range(at: 1).length, headingFonts.count))
            let font = headingFonts[level - 1]
            storage.addAttribute(.font, value: font, range: shifted(full))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
        } else if let m = quoteRegex.firstMatch(in: line, range: full) {
            storage.addAttributes([
                .foregroundColor: markerColor,
                .font: listMarkerFont,
            ], range: shifted(m.range(at: 1)))
            if m.range(at: 3).length > 0 {
                storage.addAttribute(.foregroundColor, value: inkSecondary, range: shifted(m.range(at: 3)))
            }
        } else if let m = taskRegex.firstMatch(in: line, range: full) {
            storage.addAttributes([
                .foregroundColor: markerColor,
                .font: listMarkerFont,
            ], range: shifted(m.range(at: 1)))
            storage.addAttributes([
                .foregroundColor: markerColor,
                .font: fenceMarkerFont,
            ], range: shifted(m.range(at: 2)))
            let box = nsLine.substring(with: m.range(at: 2)).lowercased()
            if box == "[x]", m.range(at: 4).length > 0 {
                storage.addAttributes([
                    .strikethroughStyle: NSUnderlineStyle.single.rawValue,
                    .foregroundColor: inkSecondary,
                ], range: shifted(m.range(at: 4)))
            }
        } else if let m = bulletRegex.firstMatch(in: line, range: full) {
            storage.addAttributes([
                .foregroundColor: markerColor,
                .font: listMarkerFont,
            ], range: shifted(m.range(at: 1)))
        } else if let m = orderedRegex.firstMatch(in: line, range: full) {
            storage.addAttributes([
                .foregroundColor: markerColor,
                .font: listMarkerFont,
            ], range: shifted(m.range(at: 1)))
        }

        guard nsLine.rangeOfCharacter(from: inlineMarkers).location != NSNotFound else { return }
        // Inline code spans take precedence so markdown punctuation inside code is untouched.
        var codeRanges: [NSRange] = []
        for m in inlineCodeRegex.matches(in: line, range: full) {
            codeRanges.append(m.range)
            storage.addAttributes([
                .font: codeFont,
                .backgroundColor: codeBgColor,
            ], range: shifted(m.range))
            let ticksLen = m.range(at: 1).length
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(NSRange(location: m.range.location, length: ticksLen)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(NSRange(location: NSMaxRange(m.range) - ticksLen, length: ticksLen)))
        }

        func overlapsCode(_ r: NSRange) -> Bool {
            codeRanges.contains { NSIntersectionRange($0, r).length > 0 }
        }

        for m in boldItalicRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttribute(.font, value: boldItalicFont, range: shifted(m.range(at: 2)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 3)))
        }

        for m in boldRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttribute(.font, value: boldFont, range: shifted(m.range(at: 2)))
            let delimLen = m.range(at: 1).length
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(NSRange(location: m.range.location, length: delimLen)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(NSRange(location: NSMaxRange(m.range) - delimLen, length: delimLen)))
        }

        for m in italicStarRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttribute(.font, value: italicFont, range: shifted(m.range(at: 2)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 3)))
        }

        for m in italicUnderscoreRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttribute(.font, value: italicFont, range: shifted(m.range(at: 2)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 3)))
        }

        for m in strikeRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttributes([
                .strikethroughStyle: NSUnderlineStyle.single.rawValue,
                .foregroundColor: inkSecondary,
            ], range: shifted(m.range(at: 2)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 3)))
        }

        for m in linkRegex.matches(in: line, range: full) where !overlapsCode(m.range) {
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 1)))
            storage.addAttributes([
                .foregroundColor: linkColor,
                .underlineStyle: NSUnderlineStyle.single.rawValue,
            ], range: shifted(m.range(at: 2)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 3)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 4)))
            storage.addAttribute(.foregroundColor, value: markerColor, range: shifted(m.range(at: 5)))
        }

        for m in refTokenRegex.matches(in: line, range: full) where !overlapsCode(m.range(at: 1)) {
            storage.addAttribute(.font, value: boldFont, range: shifted(m.range(at: 1)))
        }
    }
}

// MARK: - Live UITextView Controller (Bridges Toolbar Actions Directly to Selected Range)

@MainActor
final class MarkdownEditorController {
    fileprivate weak var textView: LeverMarkdownUITextView?

    var hasMarkedText: Bool {
        textView?.markedTextRange != nil
    }

    var isFocused: Bool {
        textView?.isFirstResponder == true
    }

    @discardableResult
    func requestFocus() -> Bool {
        guard let tv = textView, tv.window != nil else { return false }
        if tv.isFirstResponder { return true }
        return tv.becomeFirstResponder()
    }

    func resignFocus() {
        guard let tv = textView, tv.isFirstResponder else { return }
        tv.resignFirstResponder()
    }

    func perform(_ action: MarkdownEditAction) {
        guard let tv = textView, tv.markedTextRange == nil else { return }
        if !tv.isFirstResponder {
            tv.becomeFirstResponder()
        }
        let ns = (tv.text ?? "") as NSString
        let mutation = MarkdownEditingLogic.apply(action, to: ns, selectedRange: tv.selectedRange)
        tv.applyMutation(mutation)
    }
}

// MARK: - Native UIKit Markdown UITextView (CJK IME Safe + Auto-Grow + Live Highlight)

final class LeverMarkdownUITextView: UITextView, NSTextStorageDelegate {
    fileprivate var pendingCharacterEdit: NSRange?
    fileprivate var lineLocalStart: Int?

    func textStorage(_ textStorage: NSTextStorage, didProcessEditing editedMask: NSTextStorage.EditActions,
                     range editedRange: NSRange, changeInLength delta: Int) {
        guard editedMask.contains(.editedCharacters) else { return }
        // Multiple edits (e.g. IME composition) may use different coordinates.
        if pendingCharacterEdit != nil { lineLocalStart = nil }
        pendingCharacterEdit = editedRange
    }

    let placeholderLabel = UILabel()
    var lineSpacing: CGFloat = 2
    var isExpandedMode: Bool = false
    var onProgrammaticTextChange: ((String) -> Void)?

    override init(frame: CGRect, textContainer: NSTextContainer?) {
        super.init(frame: frame, textContainer: textContainer)
        configure()
    }

    required init?(coder: NSCoder) {
        super.init(coder: coder)
        configure()
    }

    private func configure() {
        backgroundColor = .clear
        font = UIFont.systemFont(ofSize: 15)
        if textStorage.delegate == nil { textStorage.delegate = self }
        textContainer.lineFragmentPadding = 0
        smartQuotesType = .no
        smartDashesType = .no
        smartInsertDeleteType = .no
        showsHorizontalScrollIndicator = false
        keyboardDismissMode = .interactive

        placeholderLabel.font = UIFont.systemFont(ofSize: 15)
        placeholderLabel.textColor = UIColor { tc in
            tc.userInterfaceStyle == .dark
                ? UIColor(red: 0.443, green: 0.443, blue: 0.478, alpha: 1)
                : UIColor(red: 0.541, green: 0.541, blue: 0.576, alpha: 1)
        }
        placeholderLabel.isUserInteractionEnabled = false
        placeholderLabel.backgroundColor = .clear
        addSubview(placeholderLabel)

        registerForTraitChanges([UITraitUserInterfaceStyle.self]) { (self: LeverMarkdownUITextView, _) in
            MainActor.assumeIsolated {
                MarkdownSyntaxStyler.apply(to: self, lineSpacing: self.lineSpacing)
            }
        }
    }

    override func willMove(toWindow newWindow: UIWindow?) {
        if newWindow == nil && isFirstResponder {
            resignFirstResponder()
        }
        super.willMove(toWindow: newWindow)
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        if !placeholderLabel.isHidden {
            let inset = textContainerInset
            let maxW = max(0, bounds.width - inset.left - inset.right)
            let fitting = placeholderLabel.sizeThatFits(CGSize(width: maxW, height: .greatestFiniteMagnitude))
            placeholderLabel.frame = CGRect(
                x: inset.left,
                y: inset.top,
                width: maxW,
                height: ceil(fitting.height)
            )
        }
        if !isExpandedMode {
            let overflows = contentSize.height > bounds.height + 2
            if showsVerticalScrollIndicator != overflows {
                showsVerticalScrollIndicator = overflows
            }
            if alwaysBounceVertical != overflows {
                alwaysBounceVertical = overflows
            }
        } else {
            if !showsVerticalScrollIndicator { showsVerticalScrollIndicator = true }
            if !alwaysBounceVertical { alwaysBounceVertical = true }
        }
    }

    func updatePlaceholderVisibility() {
        let empty = (text ?? "").isEmpty && markedTextRange == nil
        placeholderLabel.isHidden = !empty
    }

    @MainActor
    func applyMutation(_ mutation: MarkdownTextMutation) {
        guard let start = position(from: beginningOfDocument, offset: mutation.replaceRange.location),
              let end = position(from: start, offset: mutation.replaceRange.length),
              let uiRange = textRange(from: start, to: end) else {
            return
        }
        replace(uiRange, withText: mutation.replacement)
        let maxLen = (text ?? "").utf16.count
        let clampedLoc = max(0, min(mutation.newSelection.location, maxLen))
        let clampedLen = max(0, min(mutation.newSelection.length, maxLen - clampedLoc))
        selectedRange = NSRange(location: clampedLoc, length: clampedLen)
        MarkdownSyntaxStyler.apply(to: self, lineSpacing: lineSpacing)
        updatePlaceholderVisibility()
        invalidateIntrinsicContentSize()
        scrollRangeToVisible(selectedRange)
        onProgrammaticTextChange?(text ?? "")
    }
}

struct MarkdownComposerTextView: UIViewRepresentable {
    @Binding var text: String
    @Binding var isFocused: Bool
    let placeholder: String
    var isExpanded: Bool = false
    var minHeight: CGFloat = 34
    var maxHeight: CGFloat = 120
    var suspendFocusSync: Bool = false
    var controller: MarkdownEditorController? = nil

    func makeCoordinator() -> Coordinator {
        Coordinator(parent: self)
    }

    func makeUIView(context: Context) -> LeverMarkdownUITextView {
        let tv = LeverMarkdownUITextView()
        tv.delegate = context.coordinator
        tv.isExpandedMode = isExpanded
        tv.lineSpacing = isExpanded ? 3.5 : 2.0
        tv.textContainerInset = isExpanded
            ? UIEdgeInsets(top: 12, left: 16, bottom: 20, right: 16)
            : UIEdgeInsets(top: 7, left: 4, bottom: 7, right: 4)
        tv.placeholderLabel.numberOfLines = isExpanded ? 0 : 1
        tv.placeholderLabel.lineBreakMode = isExpanded ? .byWordWrapping : .byTruncatingTail
        tv.placeholderLabel.text = placeholder
        tv.accessibilityIdentifier = isExpanded ? "expanded-markdown-editor" : "inline-markdown-editor"
        tv.accessibilityLabel = isExpanded ? L("Markdown 编辑器", "Markdown editor") : L("消息输入框", "Message input")
        tv.text = text
        tv.onProgrammaticTextChange = { [weak coordinator = context.coordinator] updated in
            coordinator?.syncTextToBinding(updated)
        }
        MarkdownSyntaxStyler.apply(to: tv, lineSpacing: tv.lineSpacing)
        tv.updatePlaceholderVisibility()
        controller?.textView = tv
        return tv
    }

    func updateUIView(_ uiView: LeverMarkdownUITextView, context: Context) {
        context.coordinator.parent = self
        controller?.textView = uiView

        if uiView.placeholderLabel.text != placeholder {
            uiView.placeholderLabel.text = placeholder
            uiView.setNeedsLayout()
        }

        // Never clobber active CJK IME composition.
        if uiView.markedTextRange == nil && uiView.text != text {
            let previousLen = (uiView.text ?? "").utf16.count
            let prevSel = uiView.selectedRange
            let wasAtEnd = prevSel.location >= previousLen

            context.coordinator.isUpdatingFromSwiftUI = true
            uiView.text = text
            MarkdownSyntaxStyler.apply(to: uiView, lineSpacing: uiView.lineSpacing)
            let newLen = (text as NSString).length
            if wasAtEnd || prevSel.location > newLen {
                uiView.selectedRange = NSRange(location: newLen, length: 0)
            } else {
                let clampedLen = min(prevSel.length, max(0, newLen - prevSel.location))
                uiView.selectedRange = NSRange(location: prevSel.location, length: clampedLen)
            }
            uiView.updatePlaceholderVisibility()
            uiView.invalidateIntrinsicContentSize()
            if uiView.isFirstResponder {
                uiView.scrollRangeToVisible(uiView.selectedRange)
            }
            context.coordinator.isUpdatingFromSwiftUI = false
        } else {
            uiView.updatePlaceholderVisibility()
        }

        // Sync focus cleanly without causing re-entrant SwiftUI layout warnings.
        // While a child modal sheet is presenting/dismissing, let UIKit own the
        // first-responder snapshot & lockstep keyboard transition without interference.
        if !suspendFocusSync {
            if isFocused && !uiView.isFirstResponder && uiView.window != nil {
                DispatchQueue.main.async {
                    if !context.coordinator.parent.suspendFocusSync
                        && context.coordinator.parent.isFocused
                        && !uiView.isFirstResponder
                        && uiView.window != nil {
                        uiView.becomeFirstResponder()
                    }
                }
            } else if !isFocused && uiView.isFirstResponder {
                DispatchQueue.main.async {
                    if !context.coordinator.parent.suspendFocusSync
                        && !context.coordinator.parent.isFocused
                        && uiView.isFirstResponder {
                        uiView.resignFirstResponder()
                    }
                }
            }
        }
    }

    static func dismantleUIView(_ uiView: LeverMarkdownUITextView, coordinator: Coordinator) {
        if uiView.isFirstResponder {
            uiView.resignFirstResponder()
        }
    }

    func sizeThatFits(_ proposal: ProposedViewSize, uiView: LeverMarkdownUITextView, context: Context) -> CGSize? {
        guard !isExpanded else { return nil }
        let fallbackWidth = uiView.bounds.width > 0 ? uiView.bounds.width : 280
        let width = proposal.width ?? fallbackWidth
        guard width > 0 else { return CGSize(width: fallbackWidth, height: minHeight) }
        let fitting = uiView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude))
        let height = min(max(ceil(fitting.height), minHeight), maxHeight)
        context.coordinator.lastMeasuredHeight = height
        context.coordinator.lastMeasuredWidth = width
        return CGSize(width: width, height: height)
    }

    final class Coordinator: NSObject, UITextViewDelegate {
        var parent: MarkdownComposerTextView
        var isUpdatingFromSwiftUI = false
        var needsStylingAfterComposition = false
        var lastMeasuredHeight: CGFloat = -1
        var lastMeasuredWidth: CGFloat = -1

        init(parent: MarkdownComposerTextView) {
            self.parent = parent
        }

        func syncTextToBinding(_ updated: String) {
            if parent.text != updated {
                parent.text = updated
            }
        }

        func textViewDidBeginEditing(_ textView: UITextView) {
            guard !parent.suspendFocusSync else { return }
            if !parent.isFocused {
                DispatchQueue.main.async {
                    if !self.parent.suspendFocusSync && textView.isFirstResponder {
                        self.parent.isFocused = true
                    }
                }
            }
        }

        func textViewDidEndEditing(_ textView: UITextView) {
            // Ensure any IME marked text committed during resignFirstResponder is synced and styled.
            if let markdownView = textView as? LeverMarkdownUITextView, !isUpdatingFromSwiftUI {
                let latest = textView.text ?? ""
                let textChanged = parent.text != latest
                if textChanged || needsStylingAfterComposition {
                    markdownView.updatePlaceholderVisibility()
                    if textView.markedTextRange == nil {
                        MarkdownSyntaxStyler.apply(to: markdownView, lineSpacing: markdownView.lineSpacing)
                        needsStylingAfterComposition = false
                    }
                    if textChanged {
                        parent.text = latest
                    }
                }
            }
            guard !parent.suspendFocusSync else { return }
            if parent.isFocused {
                DispatchQueue.main.async {
                    if !self.parent.suspendFocusSync && !textView.isFirstResponder {
                        self.parent.isFocused = false
                    }
                }
            }
        }

        func textView(
            _ textView: UITextView,
            shouldChangeTextIn range: NSRange,
            replacementText text: String
        ) -> Bool {
            guard text == "\n",
                  range.length == 0,
                  textView.markedTextRange == nil,
                  let markdownView = textView as? LeverMarkdownUITextView else {
                return true
            }
            let ns = (textView.text ?? "") as NSString
            guard let mutation = MarkdownEditingLogic.smartReturnEdit(in: ns, at: range.location) else {
                return true
            }
            MainActor.assumeIsolated {
                markdownView.applyMutation(mutation)
            }
            return false
        }

        func textViewDidChange(_ textView: UITextView) {
            guard !isUpdatingFromSwiftUI else { return }
            guard let markdownView = textView as? LeverMarkdownUITextView else { return }
            markdownView.updatePlaceholderVisibility()

            let latest = textView.text ?? ""
            if textView.markedTextRange == nil {
                MarkdownSyntaxStyler.apply(to: markdownView, lineSpacing: markdownView.lineSpacing, incremental: !needsStylingAfterComposition)
                needsStylingAfterComposition = false
            } else {
                needsStylingAfterComposition = true
            }
            if !parent.isExpanded {
                let width = markdownView.bounds.width > 1 ? markdownView.bounds.width : lastMeasuredWidth
                if width > 1 {
                    let fitting = markdownView.sizeThatFits(CGSize(width: width, height: .greatestFiniteMagnitude))
                    let nextHeight = min(max(ceil(fitting.height), parent.minHeight), parent.maxHeight)
                    if abs(nextHeight - lastMeasuredHeight) > 0.5 || abs(width - lastMeasuredWidth) > 0.5 {
                        lastMeasuredHeight = nextHeight
                        lastMeasuredWidth = width
                        markdownView.invalidateIntrinsicContentSize()
                    }
                } else {
                    markdownView.invalidateIntrinsicContentSize()
                }
            }

            if parent.text != latest {
                parent.text = latest
            }
        }
    }
}

/// Isolates rapidly-changing composer text into an `@Observable` reference box so typing
/// in the bottom composer never invalidates `ChatDetailView.body` or `TopicDetailView.body`
/// (avoiding full timeline rebuilds and `UICollectionView` diffs on every keystroke).
@Observable
@MainActor
final class ComposerTextState {
    var text: String

    init(text: String = "") {
        self.text = text
    }
}

/// Evaluates `build()` inside a dedicated child `View.body` so `@Observable` reads inside the
/// composer (such as `ComposerTextState.text`, `store.providersByDevice`, `store.skillsByScopeKey`,
/// `works.drafts`, etc.) only re-evaluate the composer subtree instead of the enclosing timeline view.
struct IsolatedComposerRegion<Content: View>: View {
    let build: () -> Content

    init(@ViewBuilder build: @escaping () -> Content) {
        self.build = build
    }

    var body: some View {
        build()
    }
}

// MARK: - Monochrome Markdown Formatting Toolbar

struct MarkdownFormatToolbar: View {
    let isEditorFocused: Bool
    let onAction: (MarkdownEditAction) -> Void
    let onDismissKeyboard: () -> Void

    var body: some View {
        HStack(spacing: 0) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 4) {
                    ForEach(MarkdownEditAction.allCases) { action in
                        Button {
                            Haptics.light()
                            onAction(action)
                        } label: {
                            Group {
                                if let glyph = action.textGlyph {
                                    Text(glyph)
                                        .font(.system(size: 13.5, weight: .bold))
                                } else if let symbol = action.systemImage {
                                    Image(systemName: symbol)
                                        .font(.system(size: 13.5, weight: .medium))
                                }
                            }
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .frame(width: 34, height: 30)
                            .background(LeverTheme.surfaceInset, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(action.label)
                    }
                }
                .padding(.horizontal, 12)
                .padding(.vertical, 7)
            }

            if isEditorFocused {
                Rectangle()
                    .fill(LeverTheme.hairline)
                    .frame(width: 0.5, height: 20)

                Button {
                    Haptics.light()
                    onDismissKeyboard()
                } label: {
                    Image(systemName: "keyboard.chevron.compact.down")
                        .font(.system(size: 15, weight: .medium))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .frame(width: 42, height: 36)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel(L("收起键盘", "Hide keyboard"))
            }
        }
        .background(LeverTheme.surface)
    }
}

// MARK: - Full-Height Expandable Markdown Composer Sheet (Shared by Chat & Topic)

struct ExpandedComposerSheetView: View {
    @Bindable var store: LeverStore
    let deviceId: String
    let agentId: String
    let currentSessionId: String?
    let placeholder: String
    let allowModeCommands: Bool
    var allowSideCommand: Bool = false
    var isSideMode: Bool = false
    var isSideFromTopic: Bool = false
    var onToggleSide: (() -> Void)? = nil
    var allowContextReset: Bool = false
    var onResetContext: (() -> Void)? = nil

    @Binding var text: String
    var composeNewTopic: Binding<Bool>? = nil
    var isLaunchingNewTopic: Bool = false
    var hasOtherNewTopicDraft: Bool = false
    var newTopicAgentName: String? = nil
    var onToggleNewTopic: (() -> Void)? = nil
    let workingCopies: [DirectoryGroup]
    @Binding var selectedWorkingCopyId: String?

    let attachments: [DraftAttachmentItem]
    let references: [MessageReference]
    var onRetryAttachment: ((UUID) -> Void)? = nil
    let onRemoveAttachment: (UUID) -> Void
    let onRemoveReference: (String) -> Void
    let onPickedPhotos: ([PhotosPickerItem]) -> Void
    let onPickedFiles: ([URL]) -> Void
    let onSelectMention: (MessageReference, Range<String.Index>?) -> Void
    let onSelectSkill: (MessageReference, Range<String.Index>) -> Void
    let onSelectSlashCommand: (String, Range<String.Index>) -> Void

    let modelState: ResolvedComposerModel
    let defaultProviderId: String?
    let defaultModelId: String?
    let defaultEffort: String?
    let defaultSpeed: String
    var defaultPermission: String? = nil
    let defaultBadgeText: String
    let fallbackAgent: ArchiveRecord?
    @Binding var selectedProviderId: String?
    @Binding var selectedModelId: String?
    @Binding var selectedEffort: String?
    @Binding var selectedSpeed: String?
    var selectedPermission: Binding<String?> = .constant(nil)
    var activeRun: ArchiveRecord? = nil
    var isUpdatingPermission: Bool = false
    let onModelSelectionChanged: (String, String, String?, String) -> Void
    var onSelectPermission: ((String, ArchiveRecord?) -> Void)? = nil
    var onToggleAllowApprovals: ((ArchiveRecord, Bool) -> Void)? = nil

    let isSending: Bool
    let canSend: Bool
    let onSend: () -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var editorMode: EditorMode = .edit
    @State private var editorFocused = false
    @State private var suggestionDismissed = false
    @State private var showPhotoPicker = false
    @State private var pickedPhotos: [PhotosPickerItem] = []
    @State private var showFileImporter = false
    @State private var showMentionSheet = false
    @State private var showModelPicker = false
    @State private var restoreFocusAfterModelPicker = false
    @State private var isModelPickerTransitioning = false
    @State private var editorController = MarkdownEditorController()

    private enum EditorMode: String, CaseIterable {
        case edit
        case preview

        var label: String {
            switch self {
            case .edit: return L("编辑", "Edit")
            case .preview: return L("预览", "Preview")
            }
        }
    }

    private var activeTrigger: ComposerTrigger? {
        guard editorMode == .edit, !suggestionDismissed else { return nil }
        return ComposerTrigger.detect(in: text)
    }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                if isSideMode, let onToggleSide {
                    ComposerSideModeBanner(
                        isFromTopic: isSideFromTopic,
                        onCancel: onToggleSide
                    )
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                    .padding(.bottom, 6)
                    .background(LeverTheme.surface)

                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                } else if isLaunchingNewTopic, let onToggleNewTopic {
                    ComposerNewTopicModeBanner(
                        agentName: newTopicAgentName ?? "",
                        onCancel: onToggleNewTopic
                    )
                    .padding(.horizontal, 16)
                    .padding(.top, 8)
                    .padding(.bottom, 6)
                    .background(LeverTheme.surface)

                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if !attachments.isEmpty || !references.isEmpty {
                    ComposerAttachmentsAndRefsBar(
                        attachments: attachments,
                        references: references,
                        deviceId: deviceId,
                        store: store,
                        onRetryAttachment: onRetryAttachment,
                        onWillPreviewAttachment: {
                            editorFocused = false
                        },
                        onRemoveAttachment: onRemoveAttachment,
                        onRemoveReference: onRemoveReference
                    )
                    .padding(.horizontal, 14)
                    .padding(.top, 8)
                    .padding(.bottom, 4)
                    .background(LeverTheme.surface)

                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }

                if editorMode == .edit {
                    MarkdownComposerTextView(
                        text: $text,
                        isFocused: $editorFocused,
                        placeholder: placeholder,
                        isExpanded: true,
                        suspendFocusSync: isModelPickerTransitioning,
                        controller: editorController
                    )
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .background(LeverTheme.surface)
                } else {
                    previewContent
                }
            }
            .background(LeverTheme.surface)
            .safeAreaInset(edge: .bottom, spacing: 0) {
                bottomDock
            }
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button {
                        Haptics.light()
                        editorFocused = false
                        dismiss()
                    } label: {
                        Image(systemName: "arrow.down.right.and.arrow.up.left")
                            .font(.system(size: 14, weight: .semibold))
                            .foregroundStyle(LeverTheme.inkPrimary)
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel(L("收起", "Collapse"))
                }

                ToolbarItem(placement: .principal) {
                    modeSegmentedControl
                }

                ToolbarItem(placement: .topBarTrailing) {
                    Button {
                        editorFocused = false
                        onSend()
                        dismiss()
                    } label: {
                        Group {
                            if isSending {
                                ProgressView()
                                    .scaleEffect(0.7)
                                    .tint(LeverTheme.surface)
                            } else {
                                Image(systemName: "arrow.up")
                                    .font(.system(size: 13.5, weight: .bold))
                            }
                        }
                        .frame(width: 30, height: 30)
                        .background(canSend ? LeverTheme.inkPrimary : LeverTheme.surfaceInset)
                        .foregroundStyle(canSend ? LeverTheme.surface : LeverTheme.inkTertiary)
                        .clipShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!canSend)
                    .accessibilityLabel(L("发送", "Send"))
                }
            }
            .onAppear {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.12) {
                    if editorMode == .edit {
                        editorFocused = true
                    }
                }
            }
            .onDisappear {
                restoreFocusAfterModelPicker = false
                isModelPickerTransitioning = false
            }
            .onChange(of: text) { _, _ in
                suggestionDismissed = false
            }
            .onChange(of: editorMode) { _, mode in
                if mode == .preview {
                    editorFocused = false
                } else {
                    DispatchQueue.main.asyncAfter(deadline: .now() + 0.08) {
                        editorFocused = true
                    }
                }
            }
            .onChange(of: pickedPhotos) { _, items in
                guard !items.isEmpty else { return }
                let batch = items
                pickedPhotos = []
                onPickedPhotos(batch)
            }
            .photosPicker(
                isPresented: $showPhotoPicker,
                selection: $pickedPhotos,
                maxSelectionCount: max(1, AttachmentLimits.maxCount - attachments.count),
                matching: .any(of: [.images, .videos]),
                preferredItemEncoding: .current
            )
            .fileImporter(
                isPresented: $showFileImporter,
                allowedContentTypes: [.item],
                allowsMultipleSelection: true
            ) { result in
                if case .success(let urls) = result {
                    onPickedFiles(urls)
                }
            }
            .sheet(isPresented: $showMentionSheet) {
                MentionPickerSheetView(
                    store: store,
                    deviceId: deviceId,
                    currentAgentId: agentId,
                    currentSessionId: currentSessionId,
                    onSelect: { ref in
                        onSelectMention(ref, nil)
                        suggestionDismissed = true
                    }
                )
                .presentationDetents([.medium, .large])
                .presentationDragIndicator(.visible)
                .presentationContentInteraction(.scrolls)
            }
            .sheet(isPresented: $showModelPicker, onDismiss: restoreEditorFocusAfterModelPicker) {
                ModelPickerSheetView(
                    store: store,
                    deviceId: deviceId,
                    agentId: agentId,
                    defaultProviderId: defaultProviderId,
                    defaultModelId: defaultModelId,
                    defaultEffort: defaultEffort,
                    defaultSpeed: defaultSpeed,
                    defaultBadgeText: defaultBadgeText,
                    fallbackAgent: fallbackAgent,
                    selectedProviderId: $selectedProviderId,
                    selectedModelId: $selectedModelId,
                    selectedEffort: $selectedEffort,
                    selectedSpeed: $selectedSpeed,
                    showPermissionControl: true,
                    defaultPermission: defaultPermission,
                    agentPermissionPolicy: fallbackAgent?.permission,
                    selectedPermission: selectedPermission,
                    activeRun: activeRun,
                    isUpdatingPermission: isUpdatingPermission,
                    onSelectionChanged: onModelSelectionChanged,
                    onSelectPermission: onSelectPermission,
                    onToggleAllowApprovals: onToggleAllowApprovals
                )
                .presentationDetents([.fraction(0.72), .large])
                .presentationDragIndicator(.visible)
                .presentationContentInteraction(.scrolls)
            }
        }
    }

    private var modeSegmentedControl: some View {
        HStack(spacing: 2) {
            ForEach(EditorMode.allCases, id: \.self) { mode in
                let selected = editorMode == mode
                Button {
                    guard editorMode != mode else { return }
                    Haptics.light()
                    withAnimation(.easeInOut(duration: 0.16)) {
                        editorMode = mode
                    }
                } label: {
                    Text(mode.label)
                        .font(.system(size: 12.5, weight: selected ? .semibold : .medium))
                        .foregroundStyle(selected ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                        .padding(.horizontal, 12)
                        .frame(height: 26)
                        .background(
                            Capsule()
                                .fill(selected ? LeverTheme.segmentedThumb : Color.clear)
                        )
                }
                .buttonStyle(.plain)
            }
        }
        .padding(2.5)
        .background(LeverTheme.surfaceInset, in: Capsule())
    }

    private var previewContent: some View {
        ScrollView {
            let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "doc.richtext")
                        .font(.system(size: 26, weight: .light))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(L("输入 Markdown 内容后可在此预览排版效果", "Type Markdown to preview formatting here"))
                        .font(.system(size: 13.5))
                        .foregroundStyle(LeverTheme.inkTertiary)
                }
                .frame(maxWidth: .infinity)
                .padding(.top, 72)
            } else {
                MarkdownContentView(
                    text: trimmed,
                    foreground: LeverTheme.inkPrimary,
                    isUserBubble: false,
                    isStreaming: false
                )
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.horizontal, 16)
                .padding(.vertical, 14)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(LeverTheme.surface)
    }

    private var bottomDock: some View {
        VStack(spacing: 0) {
            if let trigger = activeTrigger {
                let mentionGroups: [(label: String, items: [MentionCandidate])] = {
                    if case .mention(_, let q) = trigger {
                        return store.mentionCandidates(
                            deviceId: deviceId,
                            currentAgentId: agentId,
                            currentSessionId: currentSessionId,
                            query: q
                        )
                    }
                    return []
                }()
                ComposerSuggestionTray(
                    trigger: trigger,
                    skills: store.skills(deviceId: deviceId, agentId: agentId, providerId: modelState.providerId),
                    slashCommands: modelState.providerCatalog?.commands ?? [],
                    mentionGroups: mentionGroups,
                    allowModeCommands: allowModeCommands,
                    allowSideCommand: allowSideCommand,
                    sideActive: isSideMode,
                    allowContextReset: allowContextReset,
                    onSelectSkill: { skill in
                        if case .slash(let range, _) = trigger {
                            onSelectSkill(skill, range)
                            suggestionDismissed = true
                            editorFocused = true
                        }
                    },
                    onSelectSlashCommand: { cmd in
                        if case .slash(let range, _) = trigger {
                            if cmd == "model" {
                                text.replaceSubrange(range, with: "")
                                suggestionDismissed = true
                                openModelPicker()
                            } else {
                                onSelectSlashCommand(cmd, range)
                                suggestionDismissed = true
                                editorFocused = true
                            }
                        }
                    },
                    onSelectMention: { ref in
                        if case .mention(let range, _) = trigger {
                            onSelectMention(ref, range)
                            suggestionDismissed = true
                            editorFocused = true
                        }
                    },
                    onDismiss: {
                        suggestionDismissed = true
                    }
                )
            }

            Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)

            if editorMode == .edit {
                MarkdownFormatToolbar(
                    isEditorFocused: editorFocused,
                    onAction: { action in
                        editorController.perform(action)
                    },
                    onDismissKeyboard: {
                        editorFocused = false
                    }
                )
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }

            HStack(spacing: 7) {
                ComposerPlusMenu(
                    workingCopies: workingCopies,
                    selectedWorkingCopyId: $selectedWorkingCopyId,
                    onPickPhotos: {
                        editorFocused = false
                        showPhotoPicker = true
                    },
                    onPickFiles: {
                        editorFocused = false
                        showFileImporter = true
                    },
                    onInsertMention: {
                        editorFocused = false
                        showMentionSheet = true
                    },
                    onInsertSlash: {
                        editorMode = .edit
                        suggestionDismissed = false
                        if text.isEmpty {
                            text = "/"
                        } else if text.last?.isWhitespace == true || text.last?.isNewline == true {
                            text.append("/")
                        } else {
                            text.append(" /")
                        }
                        editorFocused = true
                    },
                    isLaunchingNewTopic: isLaunchingNewTopic,
                    hasOtherNewTopicDraft: hasOtherNewTopicDraft,
                    isNewTopicToggleDisabled: isSending,
                    onToggleNewTopic: isSideMode ? nil : onToggleNewTopic.map { toggle in
                        {
                            let enteringNewTopic = !isLaunchingNewTopic
                            toggle()
                            if enteringNewTopic {
                                editorMode = .edit
                                editorFocused = true
                            }
                        }
                    },
                    isSideMode: isSideMode,
                    onToggleSide: (allowSideCommand || isSideMode) ? onToggleSide : nil,
                    onResetContext: allowContextReset ? onResetContext : nil
                )

                if let modeBinding = composeNewTopic, !isSideMode {
                    ComposerModeToggleButton(composeNewTopic: modeBinding)
                }

                Spacer(minLength: 4)

                ComposerModelTriggerPill(
                    provider: modelState.providerCatalog,
                    providerId: modelState.providerId,
                    modelName: modelState.modelName,
                    effort: modelState.effort,
                    speed: modelState.speed,
                    action: {
                        Haptics.light()
                        openModelPicker()
                    }
                )
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 9)
            .background(LeverTheme.surface)
        }
    }

    private func openModelPicker() {
        let shouldRestore = editorMode == .edit && (editorFocused || editorController.isFocused)
        restoreFocusAfterModelPicker = shouldRestore
        if shouldRestore {
            isModelPickerTransitioning = true
        }
        showModelPicker = true
    }

    private func restoreEditorFocusAfterModelPicker() {
        let shouldRestore = restoreFocusAfterModelPicker
        restoreFocusAfterModelPicker = false
        guard shouldRestore else {
            if isModelPickerTransitioning {
                isModelPickerTransitioning = false
            }
            return
        }
        guard editorMode == .edit, !showModelPicker else {
            isModelPickerTransitioning = false
            editorFocused = editorController.isFocused
            return
        }
        if !editorController.isFocused {
            _ = editorController.requestFocus()
        }
        if !editorFocused {
            editorFocused = true
        }
        isModelPickerTransitioning = false
    }
}
