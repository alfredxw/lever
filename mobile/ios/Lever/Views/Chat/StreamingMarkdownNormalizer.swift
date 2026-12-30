import Foundation

enum StreamingMarkdownNormalizer {
    private enum Delim: Equatable {
        case star1, star2, star3
        case under1, under2, under3
        case tilde2

        var string: String {
            switch self {
            case .star1: return "*"
            case .star2: return "**"
            case .star3: return "***"
            case .under1: return "_"
            case .under2: return "__"
            case .under3: return "___"
            case .tilde2: return "~~"
            }
        }
    }

    /// Complete only the display copy. Ignore delimiters inside literal code.
    static func normalize(_ source: String) -> String {
        // Ordinary prose cannot open any of the constructs completed below.
        guard source.utf8.contains(where: { byte in
            switch byte {
            case 0x60, 0x7E, 0x24, 0x5D, 0x2A, 0x5F: return true // ` ~ $ ] * _
            default: return false
            }
        }) else { return source }
        var fence: (marker: Character, count: Int)?
        var inlineCode = 0
        var math = false
        var emphasis: [Delim] = []
        var linkStart: String.Index?
        var linkDepth = 0
        var lineStart = true
        var i = source.startIndex
        while i < source.endIndex {
            let c = source[i], next = source.index(after: i)
            if c == "\n" || c == "\r\n" { lineStart = true; i = next; continue }
            if lineStart && (c == " " || c == "\t") { i = next; continue }
            let atStart = lineStart
            lineStart = false
            if c == "\u{60}" || c == "~" {
                var end = next
                var count = 1
                while end < source.endIndex, source[end] == c { count += 1; end = source.index(after: end) }
                if atStart && count >= 3 && inlineCode == 0 {
                    if let open = fence {
                        if open.marker == c && count >= open.count { fence = nil }
                    } else { fence = (c, count) }
                } else if fence == nil && c == "\u{60}" {
                    if inlineCode == 0 { inlineCode = count } else if inlineCode == count { inlineCode = 0 }
                } else if fence == nil && inlineCode == 0 && c == "~" && count == 2 {
                    if emphasis.last == .tilde2 { emphasis.removeLast() } else { emphasis.append(.tilde2) }
                }
                i = end
                continue
            }
            guard fence == nil && inlineCode == 0 else { i = next; continue }
            if c == "\\" { i = next < source.endIndex ? source.index(after: next) : next; continue }
            if c == "$" && next < source.endIndex && source[next] == "$" {
                math.toggle(); i = source.index(after: next); continue
            }
            guard !math else { i = next; continue }
            if linkDepth > 0 {
                if c == "(" { linkDepth += 1 }
                if c == ")" { linkDepth -= 1; if linkDepth == 0 { linkStart = nil } }
            } else if c == "]" && next < source.endIndex && source[next] == "(" {
                linkStart = next; linkDepth = 1; i = source.index(after: next); continue
            } else if c == "*" || c == "_" {
                var end = next
                var count = 1
                while end < source.endIndex && source[end] == c { count += 1; end = source.index(after: end) }
                if count <= 3 {
                    let delim: Delim = (c == "*")
                        ? (count == 1 ? .star1 : (count == 2 ? .star2 : .star3))
                        : (count == 1 ? .under1 : (count == 2 ? .under2 : .under3))
                    let previous = i == source.startIndex ? nil : source[source.index(before: i)]
                    if emphasis.last == delim, previous?.isWhitespace == false {
                        emphasis.removeLast()
                    } else if end < source.endIndex, !source[end].isWhitespace,
                              c != "_" || previous?.isLetter != true {
                        emphasis.append(delim)
                    }
                }
                i = end; continue
            }
            i = next
        }
        if linkStart == nil && fence == nil && inlineCode == 0 && !math && emphasis.isEmpty {
            return source
        }
        var result = linkStart.map { String(source[..<$0]) } ?? source
        if let fence { result += "\n" + String(repeating: fence.marker, count: fence.count) }
        if inlineCode > 0 { result += String(repeating: "\u{60}", count: inlineCode) }
        if math { result += "\n$$" }
        for d in emphasis.reversed() {
            result += d.string
        }
        return result
    }

    /// Escapes isolated single `~` in Markdown prose so Apple's cmark-gfm parser
    /// only renders standard double-tilde (`~~text~~`) as strikethrough, keeping
    /// paths (`iCloud~md~obsidian`) and numeric ranges (`10~20 ... 30~40`) literal.
    static func escapeSingleTildes(_ source: String) -> String {
        guard source.utf8.contains(0x7E) else { return source }
        var out = ""
        out.reserveCapacity(source.count + 8)
        var modified = false

        var fence: (marker: Character, count: Int)?
        var prevBlank = true
        var inIndentedCode = false
        var inList = false
        var atLineStart = true
        var i = source.startIndex

        while i < source.endIndex {
            if atLineStart {
                let lineEnd = findLineEnd(in: source, from: i)
                let nextLineStart = advancePastNewline(in: source, from: lineEnd)
                let line = source[i..<lineEnd]
                let stripped = stripBlockquotePrefix(line)
                let indent = leadingIndentColumns(stripped)
                let trimmed = dropLeadingSpaces(stripped)

                if trimmed.isEmpty {
                    out.append(contentsOf: source[i..<nextLineStart])
                    prevBlank = true
                    inIndentedCode = false
                    i = nextLineStart
                    continue
                }

                if let open = fence {
                    if indent <= 3, isClosingFence(trimmed, marker: open.marker, minLen: open.count) {
                        fence = nil
                    }
                    out.append(contentsOf: source[i..<nextLineStart])
                    i = nextLineStart
                    continue
                }

                if indent <= 3, let opened = openingFence(trimmed) {
                    fence = (opened.marker, opened.length)
                    prevBlank = false
                    inIndentedCode = false
                    out.append(contentsOf: source[i..<nextLineStart])
                    i = nextLineStart
                    continue
                }

                if (inIndentedCode || (prevBlank && !inList)) && indent >= 4 {
                    inIndentedCode = true
                    prevBlank = false
                    out.append(contentsOf: source[i..<nextLineStart])
                    i = nextLineStart
                    continue
                }

                inIndentedCode = false
                if indent <= 3, isReferenceLinkDefinition(trimmed) {
                    prevBlank = false
                    inList = false
                    out.append(contentsOf: source[i..<nextLineStart])
                    i = nextLineStart
                    continue
                }

                prevBlank = false
                if isListItemStart(trimmed) {
                    inList = true
                } else if indent < 2 {
                    inList = false
                }
                atLineStart = false
                continue
            }

            let c = source[i]
            let next = source.index(after: i)

            if c == "\n" || c == "\r\n" || c == "\r" {
                out.append(c)
                atLineStart = true
                i = next
                continue
            }

            if c == "\\" {
                if next < source.endIndex && source[next] != "\n" && source[next] != "\r\n" && source[next] != "\r" {
                    let afterEscape = source.index(after: next)
                    out.append(contentsOf: source[i..<afterEscape])
                    i = afterEscape
                } else {
                    out.append(c)
                    i = next
                }
                continue
            }

            if c == "`" {
                var runEnd = next
                var tickCount = 1
                while runEnd < source.endIndex && source[runEnd] == "`" {
                    tickCount += 1
                    runEnd = source.index(after: runEnd)
                }
                if let closeEnd = findClosingCodeSpan(in: source, from: runEnd, tickCount: tickCount) {
                    out.append(contentsOf: source[i..<closeEnd])
                    i = closeEnd
                } else {
                    out.append(contentsOf: source[i..<runEnd])
                    i = runEnd
                }
                continue
            }

            if c == "<", let end = findHTMLOrAutolinkEnd(in: source, from: i) {
                out.append(contentsOf: source[i..<end])
                i = end
                continue
            }

            if c == "]" && next < source.endIndex && source[next] == "(",
               let closeEnd = findLinkDestinationEnd(in: source, openParen: next) {
                out.append(contentsOf: source[i..<closeEnd])
                i = closeEnd
                continue
            }

            if (c == "h" || c == "H" || c == "w" || c == "W"),
               isBareURLBoundary(in: source, at: i),
               let urlEnd = findBareURLEnd(in: source, from: i) {
                out.append(contentsOf: source[i..<urlEnd])
                i = urlEnd
                continue
            }

            if c == "~" {
                var runEnd = next
                var count = 1
                while runEnd < source.endIndex && source[runEnd] == "~" {
                    count += 1
                    runEnd = source.index(after: runEnd)
                }
                if count == 1 {
                    out.append("\\~")
                    modified = true
                } else {
                    out.append(contentsOf: source[i..<runEnd])
                }
                i = runEnd
                continue
            }

            out.append(c)
            i = next
        }

        return modified ? out : source
    }

    private static func findLineEnd(in source: String, from start: String.Index) -> String.Index {
        var idx = start
        while idx < source.endIndex {
            let c = source[idx]
            if c == "\n" || c == "\r\n" || c == "\r" { break }
            idx = source.index(after: idx)
        }
        return idx
    }

    private static func advancePastNewline(in source: String, from idx: String.Index) -> String.Index {
        guard idx < source.endIndex else { return idx }
        return source.index(after: idx)
    }

    private static func stripBlockquotePrefix(_ line: Substring) -> Substring {
        var sub = line
        while true {
            var idx = sub.startIndex
            var spaces = 0
            while idx < sub.endIndex && sub[idx] == " " && spaces < 3 {
                spaces += 1
                idx = sub.index(after: idx)
            }
            guard idx < sub.endIndex && sub[idx] == ">" else { break }
            idx = sub.index(after: idx)
            if idx < sub.endIndex && sub[idx] == " " {
                idx = sub.index(after: idx)
            }
            sub = sub[idx...]
        }
        return sub
    }

    private static func leadingIndentColumns(_ line: Substring) -> Int {
        var cols = 0
        for b in line.utf8 {
            if b == 0x20 { cols += 1 }
            else if b == 0x09 { cols += 4 }
            else { break }
        }
        return cols
    }

    private static func dropLeadingSpaces(_ line: Substring) -> Substring {
        var idx = line.startIndex
        while idx < line.endIndex && (line[idx] == " " || line[idx] == "\t") {
            idx = line.index(after: idx)
        }
        return line[idx...]
    }

    private static func openingFence(_ trimmed: Substring) -> (marker: Character, length: Int)? {
        guard let first = trimmed.first, first == "`" || first == "~" else { return nil }
        var count = 0
        var idx = trimmed.startIndex
        while idx < trimmed.endIndex && trimmed[idx] == first {
            count += 1
            idx = trimmed.index(after: idx)
        }
        guard count >= 3 else { return nil }
        if first == "`" && trimmed[idx...].contains("`") { return nil }
        return (first, count)
    }

    private static func isClosingFence(_ trimmed: Substring, marker: Character, minLen: Int) -> Bool {
        var count = 0
        var idx = trimmed.startIndex
        while idx < trimmed.endIndex && trimmed[idx] == marker {
            count += 1
            idx = trimmed.index(after: idx)
        }
        guard count >= minLen else { return false }
        while idx < trimmed.endIndex {
            if trimmed[idx] != " " && trimmed[idx] != "\t" { return false }
            idx = trimmed.index(after: idx)
        }
        return true
    }

    private static func isReferenceLinkDefinition(_ trimmed: Substring) -> Bool {
        guard trimmed.first == "[", let close = trimmed.range(of: "]:") else { return false }
        let label = trimmed[trimmed.index(after: trimmed.startIndex)..<close.lowerBound]
        guard !label.isEmpty, !label.contains("["), !label.contains("]") else { return false }
        let after = trimmed[close.upperBound...]
        return after.isEmpty || after.first == " " || after.first == "\t"
    }

    private static func isListItemStart(_ trimmed: Substring) -> Bool {
        guard let first = trimmed.first else { return false }
        if first == "-" || first == "*" || first == "+" {
            let next = trimmed.index(after: trimmed.startIndex)
            return next == trimmed.endIndex || trimmed[next] == " " || trimmed[next] == "\t"
        }
        var idx = trimmed.startIndex
        var digits = 0
        while idx < trimmed.endIndex, trimmed[idx].isASCII, trimmed[idx].isNumber, digits < 9 {
            digits += 1
            idx = trimmed.index(after: idx)
        }
        guard digits > 0, idx < trimmed.endIndex, trimmed[idx] == "." || trimmed[idx] == ")" else {
            return false
        }
        let after = trimmed.index(after: idx)
        return after == trimmed.endIndex || trimmed[after] == " " || trimmed[after] == "\t"
    }

    private static func isBlankLineAfter(_ source: String, newlineIndex: String.Index) -> Bool {
        var idx = source.index(after: newlineIndex)
        while idx < source.endIndex {
            let c = source[idx]
            if c == " " || c == "\t" {
                idx = source.index(after: idx)
                continue
            }
            return c == "\n" || c == "\r\n" || c == "\r"
        }
        return false
    }

    private static func findClosingCodeSpan(in source: String, from start: String.Index, tickCount: Int) -> String.Index? {
        var idx = start
        while idx < source.endIndex {
            let c = source[idx]
            if c == "\n" || c == "\r\n" || c == "\r" {
                if isBlankLineAfter(source, newlineIndex: idx) { return nil }
                idx = source.index(after: idx)
                continue
            }
            if c == "`" {
                var end = source.index(after: idx)
                var count = 1
                while end < source.endIndex && source[end] == "`" {
                    count += 1
                    end = source.index(after: end)
                }
                if count == tickCount { return end }
                idx = end
                continue
            }
            idx = source.index(after: idx)
        }
        return nil
    }

    private static let autolinkRegex = #/^<[A-Za-z][A-Za-z0-9+.-]{1,31}:[^\s<>]+>/#
    private static let emailAutolinkRegex = #/^<[A-Za-z0-9.!#$%&'*+\/=?^_`{|}~-]+@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*>/#
    private static let htmlTagRegex = #/^<\/?[A-Za-z][A-Za-z0-9-]*(?:\s+[A-Za-z_:][A-Za-z0-9_.:-]*(?:\s*=\s*(?:[^\s"'=<>`]+|'[^']*'|"[^"]*"))?)*\s*\/?>/#

    private static func findHTMLOrAutolinkEnd(in source: String, from start: String.Index) -> String.Index? {
        let rest = source[start...]
        if rest.hasPrefix("<!--") {
            let searchStart = source.index(start, offsetBy: 4)
            return source[searchStart...].range(of: "-->")?.upperBound
        }
        if let m = rest.prefixMatch(of: autolinkRegex) {
            return m.range.upperBound
        }
        if let m = rest.prefixMatch(of: emailAutolinkRegex) {
            return m.range.upperBound
        }
        if let m = rest.prefixMatch(of: htmlTagRegex) {
            return m.range.upperBound
        }
        return nil
    }

    private static func findLinkDestinationEnd(in source: String, openParen: String.Index) -> String.Index? {
        var idx = source.index(after: openParen)
        var depth = 1
        var inAngle = false
        var quote: Character?
        while idx < source.endIndex {
            let c = source[idx]
            if c == "\n" || c == "\r\n" || c == "\r" {
                if isBlankLineAfter(source, newlineIndex: idx) { return nil }
                idx = source.index(after: idx)
                continue
            }
            if c == "\\" {
                let next = source.index(after: idx)
                idx = next < source.endIndex ? source.index(after: next) : next
                continue
            }
            if let q = quote {
                if c == q { quote = nil }
            } else if inAngle {
                if c == ">" { inAngle = false }
            } else if c == "<" {
                inAngle = true
            } else if c == "\"" || c == "'" {
                quote = c
            } else if c == "(" {
                depth += 1
            } else if c == ")" {
                depth -= 1
                if depth == 0 { return source.index(after: idx) }
            }
            idx = source.index(after: idx)
        }
        return nil
    }

    private static func isBareURLBoundary(in source: String, at index: String.Index) -> Bool {
        guard index > source.startIndex else { return true }
        let prev = source[source.index(before: index)]
        return !(prev.isASCII && (prev.isLetter || prev.isNumber))
    }

    private static func findBareURLEnd(in source: String, from start: String.Index) -> String.Index? {
        let rest = source[start...]
        let prefixLen: Int
        if rest.prefix(8).lowercased() == "https://" {
            prefixLen = 8
        } else if rest.prefix(7).lowercased() == "http://" {
            prefixLen = 7
        } else if rest.prefix(4).lowercased() == "www." {
            prefixLen = 4
        } else {
            return nil
        }
        guard rest.count > prefixLen else { return nil }
        var idx = source.index(start, offsetBy: prefixLen)
        let bodyStart = idx
        while idx < source.endIndex {
            let c = source[idx]
            if c.isWhitespace || c == "<" || c == ">" || c == "\"" || c == "'" || c == "`" {
                break
            }
            if let scalar = c.unicodeScalars.first, !scalar.isASCII {
                break
            }
            idx = source.index(after: idx)
        }
        guard idx > bodyStart else { return nil }
        if prefixLen == 4 && !source[bodyStart..<idx].contains(".") {
            return nil
        }
        return idx
    }
}

/// Splits a streaming Markdown chunk into immutable completed top-level blocks (`stable`)
/// plus the single actively growing `tail` block so each streaming delta only normalizes,
/// parses, and re-renders the small tail block instead of the entire accumulated document.
///
/// Also isolates GFM tables, math blocks, and inline images to their own block so a single
/// table/image/formula never degrades the rest of the message out of `DirectMarkdownBlocksView`.
enum StreamingMarkdownBlockSplitter {
    struct SplitResult: Equatable {
        let stable: [String]
        let tail: String
    }

    static func split(_ source: String) -> SplitResult {
        guard source.contains("\n\n") || source.contains("\r\n\r\n") else {
            return SplitResult(stable: [], tail: source)
        }

        // Preserve full-document parsing if reference link definitions (`[id]: url`) appear,
        // since blocks may reference labels declared elsewhere in the message.
        let bytes = source.utf8
        if bytes.contains(0x5D) && bytes.contains(0x3A) && source.contains("]:") {
            if hasReferenceLinkDefinition(in: source) {
                return SplitResult(stable: [], tail: source)
            }
        }

        var blocks: [String] = []
        var blockStart = source.startIndex
        var fenceChar: UInt8 = 0
        var fenceLen = 0
        var inDisplayMath = false
        var sawNonBlankInBlock = false
        var sawBlankAfterContent = false
        var lastContentEnd = source.startIndex

        let utf8 = source.utf8
        var lineStart = utf8.startIndex
        while lineStart < utf8.endIndex {
            var lineEnd = lineStart
            while lineEnd < utf8.endIndex && utf8[lineEnd] != 0x0A {
                lineEnd = utf8.index(after: lineEnd)
            }
            var contentEnd = lineEnd
            if contentEnd > lineStart {
                let before = utf8.index(before: contentEnd)
                if utf8[before] == 0x0D {
                    contentEnd = before
                }
            }
            let nextLineStart = lineEnd < utf8.endIndex ? utf8.index(after: lineEnd) : utf8.endIndex
            let line = source[lineStart..<contentEnd]

            let trimmedLead = dropLeadingSpaces(line)
            let isBlank = trimmedLead.isEmpty

            if isBlank {
                if fenceChar == 0 && !inDisplayMath && sawNonBlankInBlock && !sawBlankAfterContent {
                    sawBlankAfterContent = true
                }
                lineStart = nextLineStart
                continue
            }

            // A non-blank line arrived after a blank separator outside fences/math.
            // Check whether it continues an indented nested list/blockquote paragraph.
            if sawBlankAfterContent && fenceChar == 0 && !inDisplayMath {
                let indentCols = leadingIndentColumns(line)
                if indentCols < 2 {
                    let slice = source[blockStart..<lastContentEnd]
                    if !slice.isEmpty {
                        blocks.append(String(slice))
                    }
                    blockStart = lineStart
                    sawNonBlankInBlock = false
                }
                sawBlankAfterContent = false
            }

            if !sawNonBlankInBlock {
                blockStart = lineStart
                sawNonBlankInBlock = true
            }
            lastContentEnd = contentEnd

            // Update fence / display-math state from this line.
            let lineIndent = leadingIndentColumns(line)
            if fenceChar != 0 {
                if lineIndent <= 3, isClosingFence(trimmedLead, marker: fenceChar, minLen: fenceLen) {
                    fenceChar = 0
                    fenceLen = 0
                }
            } else if lineIndent <= 3, let opened = openingFence(trimmedLead) {
                fenceChar = opened.marker
                fenceLen = opened.length
            } else if trimmedLead.hasPrefix("$$") {
                let afterOpen = trimmedLead.dropFirst(2)
                if inDisplayMath {
                    inDisplayMath = false
                } else if !afterOpen.contains("$$") {
                    inDisplayMath = true
                }
            }

            lineStart = nextLineStart
        }

        guard !blocks.isEmpty else {
            return SplitResult(stable: [], tail: source)
        }
        let tailSlice = sawNonBlankInBlock ? source[blockStart..<lastContentEnd] : ""[...]
        if tailSlice.isEmpty, let last = blocks.popLast() {
            return SplitResult(stable: blocks, tail: last)
        }
        return SplitResult(stable: blocks, tail: String(tailSlice))
    }

    private static func dropLeadingSpaces(_ line: Substring) -> Substring {
        var idx = line.startIndex
        while idx < line.endIndex {
            let ch = line[idx]
            if ch == " " || ch == "\t" {
                idx = line.index(after: idx)
            } else {
                break
            }
        }
        return line[idx...]
    }

    private static func leadingIndentColumns(_ line: Substring) -> Int {
        var cols = 0
        for b in line.utf8 {
            if b == 0x20 { cols += 1 }
            else if b == 0x09 { cols += 4 }
            else { break }
        }
        return cols
    }

    private static func openingFence(_ trimmed: Substring) -> (marker: UInt8, length: Int)? {
        let utf8 = trimmed.utf8
        guard let first = utf8.first, first == 0x60 || first == 0x7E else { return nil }
        var count = 0
        var idx = utf8.startIndex
        while idx < utf8.endIndex && utf8[idx] == first {
            count += 1
            idx = utf8.index(after: idx)
        }
        guard count >= 3 else { return nil }
        if first == 0x60 {
            // Backtick info strings cannot contain backticks (otherwise it's inline code).
            var scan = idx
            while scan < utf8.endIndex {
                if utf8[scan] == 0x60 { return nil }
                scan = utf8.index(after: scan)
            }
        }
        return (first, count)
    }

    private static func isClosingFence(_ trimmed: Substring, marker: UInt8, minLen: Int) -> Bool {
        let utf8 = trimmed.utf8
        var count = 0
        var idx = utf8.startIndex
        while idx < utf8.endIndex && utf8[idx] == marker {
            count += 1
            idx = utf8.index(after: idx)
        }
        guard count >= minLen else { return false }
        while idx < utf8.endIndex {
            let b = utf8[idx]
            if b != 0x20 && b != 0x09 { return false }
            idx = utf8.index(after: idx)
        }
        return true
    }

    private static func hasReferenceLinkDefinition(in source: String) -> Bool {
        var found = false
        var fenceChar: UInt8 = 0
        var fenceLen = 0
        source.enumerateLines { line, stop in
            let sub = line[...]
            let trimmed = dropLeadingSpaces(sub)
            let indent = leadingIndentColumns(sub)
            if fenceChar != 0 {
                if indent <= 3, isClosingFence(trimmed, marker: fenceChar, minLen: fenceLen) {
                    fenceChar = 0
                    fenceLen = 0
                }
                return
            }
            if indent <= 3, let opened = openingFence(trimmed) {
                fenceChar = opened.marker
                fenceLen = opened.length
                return
            }
            if indent <= 3, trimmed.hasPrefix("["), let close = trimmed.range(of: "]:") {
                let after = trimmed[close.upperBound...]
                if after.isEmpty || after.first == " " || after.first == "\t" {
                    found = true
                    stop = true
                }
            }
        }
        return found
    }
}
