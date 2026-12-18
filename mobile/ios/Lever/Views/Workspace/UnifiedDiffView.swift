import SwiftUI
import UIKit

/// Mobile-first native monochrome + semantic-accent Unified Diff viewer:
/// - Defaults to comfortable mobile word-wrapping (with instant toggle to uniform-width horizontal scroll)
/// - Compact adaptive single-column line-number gutter + full-height emerald/red accent bar
/// - Intra-line word-level diff highlighting (matching Desktop `@pierre/diffs` `lineDiffType: "word"`)
/// - Structured hunk headers with quick Prev/Next hunk jumping (`ScrollViewReader`)
/// - Font-size presets, show/hide line numbers, ignore-whitespace, full-context, and line/hunk/patch copy
struct UnifiedDiffView: View {
    let patch: String
    var filePath: String? = nil
    var emptyMessage: String = L("没有可显示的差异内容", "No diff content to display")
    var ignoreWhitespace: Binding<Bool>? = nil
    var fullContext: Binding<Bool>? = nil
    var onOpenFile: (() -> Void)? = nil

    @AppStorage("lever.diff.wordWrap") private var wordWrap = true
    @AppStorage("lever.diff.showLineNumbers") private var showLineNumbers = true
    @AppStorage("lever.diff.wordDiff") private var showWordDiff = true
    @AppStorage("lever.diff.fontSize") private var fontSize: Double = 12.0

    @State private var currentHunkIndex = 0
    @State private var copied = false
    @State private var toastMessage: String?
    @State private var resolvedPatchKey: String? = nil
    @State private var resolvedModel: ParsedDiff? = nil

    private static let syncParseByteLimit = 12_000

    init(
        patch: String,
        filePath: String? = nil,
        emptyMessage: String = L("没有可显示的差异内容", "No diff content to display"),
        ignoreWhitespace: Binding<Bool>? = nil,
        fullContext: Binding<Bool>? = nil,
        onOpenFile: (() -> Void)? = nil
    ) {
        self.patch = patch
        self.filePath = filePath
        self.emptyMessage = emptyMessage
        self.ignoreWhitespace = ignoreWhitespace
        self.fullContext = fullContext
        self.onOpenFile = onOpenFile
        if let hit = Self.parseCache.object(forKey: patch as NSString) {
            _resolvedPatchKey = State(initialValue: patch)
            _resolvedModel = State(initialValue: hit.value)
        } else if patch.utf8.count <= Self.syncParseByteLimit {
            let parsed = Self.parsePatch(patch)
            Self.parseCache.setObject(ParsedDiffBox(parsed), forKey: patch as NSString)
            _resolvedPatchKey = State(initialValue: patch)
            _resolvedModel = State(initialValue: parsed)
        }
    }

    // MARK: - Parsed Model

    fileprivate struct DiffToken: Hashable, Sendable {
        let text: String
        let emphasized: Bool
    }

    fileprivate struct DiffLine: Identifiable, Sendable {
        enum Kind: Sendable {
            case notice
            case hunk
            case addition
            case deletion
            case context
        }

        let id: Int
        let hunkIndex: Int
        let kind: Kind
        let oldNumber: Int?
        let newNumber: Int?
        let code: String
        let hunkRangeLabel: String?
        let hunkContextLabel: String?
        let tokens: [DiffToken]?
    }

    fileprivate struct ParsedDiff: Sendable {
        let lines: [DiffLine]
        let hunkIDs: [Int]
        let additions: Int
        let deletions: Int
        let maxLineNumber: Int
        let maxCodeChars: Int
    }

    private final class ParsedDiffBox: NSObject {
        let value: ParsedDiff
        init(_ value: ParsedDiff) { self.value = value }
    }

    private static let parseCache: NSCache<NSString, ParsedDiffBox> = {
        let c = NSCache<NSString, ParsedDiffBox>()
        c.countLimit = 24
        return c
    }()

    private var activeModel: ParsedDiff? {
        if resolvedPatchKey == patch, let resolvedModel {
            return resolvedModel
        }
        if patch.utf8.count <= Self.syncParseByteLimit {
            let key = patch as NSString
            if let hit = Self.parseCache.object(forKey: key) {
                return hit.value
            }
            let value = Self.parsePatch(patch)
            Self.parseCache.setObject(ParsedDiffBox(value), forKey: key)
            return value
        }
        return Self.parseCache.object(forKey: patch as NSString)?.value
    }

    var body: some View {
        let model = activeModel
        ZStack(alignment: .bottom) {
            if model == nil {
                VStack(spacing: 10) {
                    ProgressView()
                        .tint(LeverTheme.inkSecondary)
                    Text(L("正在解析差异…", "Parsing diff…"))
                        .font(.system(size: 13))
                        .foregroundStyle(LeverTheme.inkSecondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .background(LeverTheme.canvas)
            } else if let model, model.lines.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "checkmark.circle")
                        .font(.system(size: 28, weight: .light))
                        .foregroundStyle(LeverTheme.inkTertiary)
                    Text(emptyMessage)
                        .font(.system(size: 14))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .multilineTextAlignment(.center)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding(32)
                .background(LeverTheme.canvas)
            } else if let model {
                ScrollViewReader { proxy in
                    VStack(spacing: 0) {
                        summaryBar(model: model, proxy: proxy)

                        GeometryReader { geo in
                            let viewportWidth = max(320, geo.size.width)
                            let gutterWidth = computedGutterWidth(maxLineNumber: model.maxLineNumber)
                            if wordWrap {
                                ScrollView(.vertical) {
                                    diffRowsList(model: model, gutterWidth: gutterWidth, wrap: true)
                                        .frame(width: viewportWidth, alignment: .leading)
                                }
                            } else {
                                let approxCharWidth = CGFloat(fontSize) * 0.62
                                let horizontalWidth = max(
                                    viewportWidth,
                                    gutterWidth + CGFloat(model.maxCodeChars) * approxCharWidth + 32
                                )
                                ScrollView([.vertical, .horizontal]) {
                                    diffRowsList(model: model, gutterWidth: gutterWidth, wrap: false)
                                        .frame(width: horizontalWidth, alignment: .leading)
                                }
                            }
                        }
                        .background(LeverTheme.surface)
                    }
                }
            }

            if let toastMessage {
                Text(toastMessage)
                    .font(.system(size: 12.5, weight: .medium))
                    .foregroundStyle(LeverTheme.surface)
                    .padding(.horizontal, 14)
                    .padding(.vertical, 8)
                    .background(LeverTheme.inkPrimary.opacity(0.92), in: Capsule())
                    .padding(.bottom, 18)
                    .transition(.move(edge: .bottom).combined(with: .opacity))
            }
        }
        .onChange(of: patch) { _, _ in
            currentHunkIndex = 0
        }
        .task(id: patch) {
            if resolvedPatchKey == patch, resolvedModel != nil { return }
            let raw = patch
            if let hit = Self.parseCache.object(forKey: raw as NSString) {
                resolvedPatchKey = raw
                resolvedModel = hit.value
                return
            }
            let parsed = await Task.detached(priority: .userInitiated) {
                Self.parsePatch(raw)
            }.value
            guard !Task.isCancelled else { return }
            Self.parseCache.setObject(ParsedDiffBox(parsed), forKey: raw as NSString)
            resolvedPatchKey = raw
            resolvedModel = parsed
        }
        .toolbar {
            ToolbarItemGroup(placement: .primaryAction) {
                Button {
                    Haptics.light()
                    wordWrap.toggle()
                    showToast(wordWrap ? L("已开启自动换行", "Word wrap enabled") : L("已切换横向滚动", "Horizontal scroll enabled"))
                } label: {
                    Image(systemName: wordWrap ? "text.alignleft" : "arrow.left.and.right")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(wordWrap ? LeverTheme.inkPrimary : LeverTheme.inkSecondary)
                }
                .accessibilityLabel(wordWrap ? L("关闭自动换行", "Disable word wrap") : L("开启自动换行", "Enable word wrap"))

                if let onOpenFile {
                    Button {
                        Haptics.light()
                        onOpenFile()
                    } label: {
                        Image(systemName: "doc.text")
                            .font(.system(size: 13.5, weight: .medium))
                    }
                    .accessibilityLabel(L("打开原文件", "Open original file"))
                }

                diffOptionsMenu
            }
        }
    }

    // MARK: - Top Summary & Hunk Jump Strip

    @ViewBuilder
    private func summaryBar(model: ParsedDiff, proxy: ScrollViewProxy) -> some View {
        let hasPath = (filePath?.isEmpty == false)
        let hasStats = model.additions > 0 || model.deletions > 0
        let hasMultiHunk = model.hunkIDs.count > 1

        if hasPath || hasStats || hasMultiHunk {
            HStack(spacing: 8) {
                if let path = filePath, !path.isEmpty {
                    Text(path)
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(LeverTheme.inkSecondary)
                        .lineLimit(1)
                        .truncationMode(.head)
                }

                Spacer(minLength: 4)

                if hasStats {
                    HStack(spacing: 5) {
                        if model.additions > 0 {
                            Text("+\(model.additions)")
                                .foregroundStyle(LeverTheme.runningEmerald)
                        }
                        if model.deletions > 0 {
                            Text("−\(model.deletions)")
                                .foregroundStyle(LeverTheme.unreadRed)
                        }
                    }
                    .font(.system(size: 11.5, weight: .semibold, design: .monospaced).monospacedDigit())
                }

                if hasMultiHunk {
                    HStack(spacing: 2) {
                        Button {
                            jumpHunk(delta: -1, hunkIDs: model.hunkIDs, proxy: proxy)
                        } label: {
                            Image(systemName: "chevron.up")
                                .font(.system(size: 10.5, weight: .semibold))
                                .frame(width: 24, height: 22)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("上一处变更", "Previous change"))

                        Text("\(min(currentHunkIndex + 1, model.hunkIDs.count))/\(model.hunkIDs.count)")
                            .font(.system(size: 10.5, weight: .medium, design: .monospaced).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkSecondary)

                        Button {
                            jumpHunk(delta: 1, hunkIDs: model.hunkIDs, proxy: proxy)
                        } label: {
                            Image(systemName: "chevron.down")
                                .font(.system(size: 10.5, weight: .semibold))
                                .frame(width: 24, height: 22)
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(L("下一处变更", "Next change"))
                    }
                    .foregroundStyle(LeverTheme.inkPrimary)
                    .padding(.horizontal, 4)
                    .background(LeverTheme.surfaceInset, in: Capsule())
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 7)
            .background(LeverTheme.surfaceElevated)
            .overlay(alignment: .bottom) {
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }
        }
    }

    private func jumpHunk(delta: Int, hunkIDs: [Int], proxy: ScrollViewProxy) {
        guard !hunkIDs.isEmpty else { return }
        Haptics.light()
        let next = (currentHunkIndex + delta + hunkIDs.count) % hunkIDs.count
        currentHunkIndex = next
        withAnimation(.easeOut(duration: 0.2)) {
            proxy.scrollTo(hunkIDs[next], anchor: .top)
        }
    }

    // MARK: - Options Menu

    private var diffOptionsMenu: some View {
        Menu {
            Toggle(isOn: $wordWrap) {
                Label(L("自动换行", "Word Wrap"), systemImage: "text.alignleft")
            }

            Toggle(isOn: $showLineNumbers) {
                Label(L("显示行号", "Show Line Numbers"), systemImage: "list.number")
            }

            Toggle(isOn: $showWordDiff) {
                Label(L("词级差异高亮", "Word Diff Highlight"), systemImage: "highlighter")
            }

            if let ignoreWhitespace {
                Toggle(isOn: ignoreWhitespace) {
                    Label(L("忽略空白差异", "Ignore Whitespace"), systemImage: "space")
                }
            }

            if let fullContext {
                Toggle(isOn: fullContext) {
                    Label(L("显示完整上下文", "Show Full Context"), systemImage: "arrow.up.and.down.text.horizontal")
                }
            }

            Divider()

            Menu {
                fontPresetButton(L("紧凑 (11pt)", "Compact (11pt)"), value: 11.0)
                fontPresetButton(L("标准 (12pt)", "Standard (12pt)"), value: 12.0)
                fontPresetButton(L("舒适 (13.5pt)", "Comfortable (13.5pt)"), value: 13.5)
            } label: {
                Label(L("字体大小", "Font Size"), systemImage: "textformat.size")
            }

            Divider()

            Button {
                UIPasteboard.general.string = patch
                Haptics.light()
                copied = true
                showToast(L("已复制补丁", "Patch copied"))
                DispatchQueue.main.asyncAfter(deadline: .now() + 1.5) {
                    copied = false
                }
            } label: {
                Label(copied ? L("已复制补丁", "Patch Copied") : L("复制完整补丁", "Copy Full Patch"), systemImage: copied ? "checkmark" : "doc.on.doc")
            }
        } label: {
            Image(systemName: "ellipsis.circle")
                .font(.system(size: 15, weight: .medium))
        }
        .foregroundStyle(LeverTheme.inkPrimary)
    }

    private func fontPresetButton(_ title: String, value: Double) -> some View {
        Button {
            Haptics.light()
            fontSize = value
        } label: {
            if abs(fontSize - value) < 0.1 {
                Label(title, systemImage: "checkmark")
            } else {
                Text(title)
            }
        }
    }

    // MARK: - Rows Rendering

    private func computedGutterWidth(maxLineNumber: Int) -> CGFloat {
        let digits = max(2, String(max(1, maxLineNumber)).count)
        let numberCol: CGFloat = showLineNumbers ? (CGFloat(digits) * 7.0 + 10) : 0
        // 2.5pt accent bar + optional line number + 0.5pt hairline + 16pt sign column
        return 2.5 + numberCol + (showLineNumbers ? 0.5 : 0) + 16
    }

    private func diffRowsList(model: ParsedDiff, gutterWidth: CGFloat, wrap: Bool) -> some View {
        let digits = max(2, String(max(1, model.maxLineNumber)).count)
        let numberColWidth: CGFloat = CGFloat(digits) * 7.0 + 10

        return LazyVStack(alignment: .leading, spacing: 0) {
            ForEach(model.lines) { line in
                diffRow(line, allLines: model.lines, numberColWidth: numberColWidth, wrap: wrap)
                    .id(line.id)
            }
        }
        .padding(.bottom, 28)
    }

    @ViewBuilder
    private func diffRow(_ line: DiffLine, allLines: [DiffLine], numberColWidth: CGFloat, wrap: Bool) -> some View {
        switch line.kind {
        case .hunk:
            VStack(spacing: 0) {
                if line.id > 0 {
                    Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
                }
                HStack(alignment: .firstTextBaseline, spacing: 8) {
                    if let rangeLabel = line.hunkRangeLabel, !rangeLabel.isEmpty {
                        Text(rangeLabel)
                            .font(.system(size: 10.5, weight: .semibold, design: .monospaced).monospacedDigit())
                            .foregroundStyle(LeverTheme.inkPrimary)
                            .padding(.horizontal, 6)
                            .padding(.vertical, 2)
                            .background(LeverTheme.surfacePill, in: RoundedRectangle(cornerRadius: 5, style: .continuous))
                    }
                    if let ctx = line.hunkContextLabel, !ctx.isEmpty {
                        Text(ctx)
                            .font(.system(size: 11, design: .monospaced))
                            .foregroundStyle(LeverTheme.inkSecondary)
                            .lineLimit(wrap ? 2 : 1)
                            .truncationMode(.tail)
                    }
                    Spacer(minLength: 4)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceInset)
                Rectangle().fill(LeverTheme.hairline).frame(height: 0.5)
            }

        case .notice:
            let noticeText = line.code.hasPrefix("\\ No newline")
                ? L("文件末尾无换行符", "No newline at end of file")
                : line.code
            Text(verbatim: noticeText)
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(LeverTheme.inkTertiary)
                .fixedSize(horizontal: !wrap, vertical: true)
                .padding(.horizontal, 12)
                .padding(.vertical, 4)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(LeverTheme.surfaceElevated.opacity(0.6))

        case .addition, .deletion, .context:
            HStack(alignment: .top, spacing: 0) {
                // Compact single-column mobile line number
                if showLineNumbers {
                    let displayNumber = line.kind == .deletion ? line.oldNumber : (line.newNumber ?? line.oldNumber)
                    Text(displayNumber.map(String.init) ?? "")
                        .font(.system(size: max(9.5, fontSize - 2), design: .monospaced).monospacedDigit())
                        .foregroundStyle(lineNumberColor(line.kind))
                        .frame(width: numberColWidth, alignment: .trailing)
                        .padding(.trailing, 5)
                        .padding(.vertical, 3)
                }

                // Sign column (+ / − / space) separated from code so wrapped lines align cleanly
                Text(signSymbol(line.kind))
                    .font(.system(size: fontSize, weight: .semibold, design: .monospaced))
                    .foregroundStyle(signColor(line.kind))
                    .frame(width: 15, alignment: .center)
                    .padding(.vertical, 3)

                // Code content with optional intra-line word diff highlighting
                codeTextView(for: line, wrap: wrap)
                    .padding(.trailing, 10)
                    .padding(.vertical, 3)
            }
            .padding(.leading, 2.5)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(lineBackground(line.kind))
            .overlay(alignment: .leading) {
                // Full-height semantic left accent bar + gutter hairline (always matches wrapped row height)
                HStack(spacing: 0) {
                    Rectangle()
                        .fill(accentBarColor(line.kind))
                        .frame(width: 2.5)
                    if showLineNumbers {
                        Color.clear
                            .frame(width: numberColWidth + 5)
                        Rectangle()
                            .fill(LeverTheme.hairline)
                            .frame(width: 0.5)
                    }
                }
            }
            .contextMenu {
                Button {
                    UIPasteboard.general.string = line.code
                    Haptics.light()
                    showToast(L("已复制该行代码", "Line copied"))
                } label: {
                    Label(L("复制此行代码", "Copy Line"), systemImage: "doc.on.doc")
                }

                if line.hunkIndex >= 0 {
                    Button {
                        let hunkText = allLines
                            .filter { $0.hunkIndex == line.hunkIndex && ($0.kind == .addition || $0.kind == .deletion || $0.kind == .context) }
                            .map { row in
                                let prefix: String
                                switch row.kind {
                                case .addition: prefix = "+"
                                case .deletion: prefix = "-"
                                default: prefix = " "
                                }
                                return prefix + row.code
                            }
                            .joined(separator: "\n")
                        UIPasteboard.general.string = hunkText
                        Haptics.light()
                        showToast(L("已复制差异块", "Hunk copied"))
                    } label: {
                        Label(L("复制当前差异块", "Copy Hunk"), systemImage: "doc.on.clipboard")
                    }
                }
            }
        }
    }

    @ViewBuilder
    private func codeTextView(for line: DiffLine, wrap: Bool) -> some View {
        let baseFont = Font.system(size: fontSize, design: .monospaced)
        if showWordDiff, let tokens = line.tokens, !tokens.isEmpty {
            Text(buildHighlightedText(tokens: tokens, kind: line.kind))
                .font(baseFont)
                .lineSpacing(3)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: !wrap, vertical: true)
                .frame(maxWidth: wrap ? .infinity : nil, alignment: .leading)
        } else {
            Text(verbatim: line.code.isEmpty ? " " : line.code)
                .font(baseFont)
                .foregroundStyle(lineForeground(line.kind))
                .lineSpacing(3)
                .multilineTextAlignment(.leading)
                .fixedSize(horizontal: !wrap, vertical: true)
                .frame(maxWidth: wrap ? .infinity : nil, alignment: .leading)
        }
    }

    private func buildHighlightedText(tokens: [DiffToken], kind: DiffLine.Kind) -> AttributedString {
        var result = AttributedString()
        let baseFg = lineForeground(kind)
        let emphasisBg: Color = kind == .addition
            ? LeverTheme.runningEmerald.opacity(0.28)
            : LeverTheme.unreadRed.opacity(0.24)

        for token in tokens {
            var segment = AttributedString(token.text)
            segment.foregroundColor = baseFg
            if token.emphasized {
                segment.backgroundColor = emphasisBg
            }
            result.append(segment)
        }
        if result.characters.isEmpty {
            return AttributedString(" ")
        }
        return result
    }

    // MARK: - Colors

    private func accentBarColor(_ kind: DiffLine.Kind) -> Color {
        switch kind {
        case .addition: return LeverTheme.runningEmerald
        case .deletion: return LeverTheme.unreadRed
        default: return .clear
        }
    }

    private func signSymbol(_ kind: DiffLine.Kind) -> String {
        switch kind {
        case .addition: return "+"
        case .deletion: return "−"
        default: return " "
        }
    }

    private func signColor(_ kind: DiffLine.Kind) -> Color {
        switch kind {
        case .addition: return LeverTheme.runningEmerald
        case .deletion: return LeverTheme.unreadRed
        default: return .clear
        }
    }

    private func lineNumberColor(_ kind: DiffLine.Kind) -> Color {
        switch kind {
        case .addition: return LeverTheme.runningEmerald.opacity(0.85)
        case .deletion: return LeverTheme.unreadRed.opacity(0.85)
        default: return LeverTheme.inkTertiary
        }
    }

    private func lineBackground(_ kind: DiffLine.Kind) -> Color {
        switch kind {
        case .addition: return LeverTheme.runningEmeraldSoft
        case .deletion: return LeverTheme.unreadRed.opacity(0.10)
        case .hunk: return LeverTheme.surfaceInset
        case .notice, .context: return .clear
        }
    }

    private func lineForeground(_ kind: DiffLine.Kind) -> Color {
        switch kind {
        case .addition, .deletion: return LeverTheme.inkPrimary
        case .context: return LeverTheme.inkSecondary
        case .hunk: return LeverTheme.inkSecondary
        case .notice: return LeverTheme.inkTertiary
        }
    }

    private func showToast(_ text: String) {
        withAnimation(.easeOut(duration: 0.18)) {
            toastMessage = text
        }
        Task {
            try? await Task.sleep(for: .seconds(1.6))
            withAnimation(.easeOut(duration: 0.18)) {
                if toastMessage == text { toastMessage = nil }
            }
        }
    }

    // MARK: - Diff Parser + Intra-Line Word Diff (LCS)

    private nonisolated static func parsePatch(_ patch: String) -> ParsedDiff {
        let rawLines = patch
            .replacingOccurrences(of: "\r\n", with: "\n")
            .components(separatedBy: "\n")

        struct RawRow {
            let id: Int
            let hunkIndex: Int
            let kind: DiffLine.Kind
            let oldNumber: Int?
            let newNumber: Int?
            let code: String
            let hunkRangeLabel: String?
            let hunkContextLabel: String?
        }

        var rawRows: [RawRow] = []
        rawRows.reserveCapacity(rawLines.count)

        var oldLine = 0
        var newLine = 0
        var inHunk = false
        var currentHunkIdx = -1
        var hunkIDs: [Int] = []
        var additions = 0
        var deletions = 0
        var maxLineNumber = 1
        var maxCodeChars = 0

        let hasAnyHunk = rawLines.contains { $0.hasPrefix("@@") }

        for (idx, line) in rawLines.enumerated() {
            if idx == rawLines.count - 1 && line.isEmpty { continue }

            if line.hasPrefix("@@") {
                inHunk = true
                currentHunkIdx += 1
                let info = parseHunkHeader(line)
                if let info {
                    oldLine = info.oldStart
                    newLine = info.newStart
                }
                let rangeLabel = info.map { "L\($0.newStart)" } ?? "@@"
                let ctxLabel = info?.context
                hunkIDs.append(idx)
                rawRows.append(RawRow(
                    id: idx,
                    hunkIndex: currentHunkIdx,
                    kind: .hunk,
                    oldNumber: nil,
                    newNumber: nil,
                    code: line,
                    hunkRangeLabel: rangeLabel,
                    hunkContextLabel: ctxLabel
                ))
            } else if !inHunk || line.hasPrefix("diff --git ") || line.hasPrefix("index ") || line.hasPrefix("--- ") || line.hasPrefix("+++ ") || line.hasPrefix("\\ No newline") {
                // Skip noisy boilerplate git headers when hunks exist; keep meaningful metadata (renames, file mode, no newline).
                let isBoilerplate = hasAnyHunk && (
                    line.hasPrefix("diff --git ")
                    || line.hasPrefix("index ")
                    || line.hasPrefix("--- ")
                    || line.hasPrefix("+++ ")
                )
                if !isBoilerplate && !line.trimmingCharacters(in: .whitespaces).isEmpty {
                    rawRows.append(RawRow(
                        id: idx,
                        hunkIndex: currentHunkIdx,
                        kind: .notice,
                        oldNumber: nil,
                        newNumber: nil,
                        code: line,
                        hunkRangeLabel: nil,
                        hunkContextLabel: nil
                    ))
                }
            } else if line.hasPrefix("+") {
                let code = String(line.dropFirst())
                additions += 1
                maxLineNumber = max(maxLineNumber, newLine)
                maxCodeChars = max(maxCodeChars, code.count)
                rawRows.append(RawRow(
                    id: idx,
                    hunkIndex: currentHunkIdx,
                    kind: .addition,
                    oldNumber: nil,
                    newNumber: newLine,
                    code: code,
                    hunkRangeLabel: nil,
                    hunkContextLabel: nil
                ))
                newLine += 1
            } else if line.hasPrefix("-") {
                let code = String(line.dropFirst())
                deletions += 1
                maxLineNumber = max(maxLineNumber, oldLine)
                maxCodeChars = max(maxCodeChars, code.count)
                rawRows.append(RawRow(
                    id: idx,
                    hunkIndex: currentHunkIdx,
                    kind: .deletion,
                    oldNumber: oldLine,
                    newNumber: nil,
                    code: code,
                    hunkRangeLabel: nil,
                    hunkContextLabel: nil
                ))
                oldLine += 1
            } else {
                let code = line.hasPrefix(" ") ? String(line.dropFirst()) : line
                maxLineNumber = max(maxLineNumber, max(oldLine, newLine))
                maxCodeChars = max(maxCodeChars, code.count)
                rawRows.append(RawRow(
                    id: idx,
                    hunkIndex: currentHunkIdx,
                    kind: .context,
                    oldNumber: oldLine,
                    newNumber: newLine,
                    code: code,
                    hunkRangeLabel: nil,
                    hunkContextLabel: nil
                ))
                oldLine += 1
                newLine += 1
            }
        }

        // Compute intra-line word diff tokens for adjacent deletion/addition runs.
        var tokenMap: [Int: [DiffToken]] = [:]
        var i = 0
        while i < rawRows.count {
            if rawRows[i].kind == .deletion {
                let delStart = i
                while i < rawRows.count && rawRows[i].kind == .deletion { i += 1 }
                let delEnd = i
                let addStart = i
                while i < rawRows.count && rawRows[i].kind == .addition { i += 1 }
                let addEnd = i

                let delCount = delEnd - delStart
                let addCount = addEnd - addStart
                let pairCount = min(delCount, addCount)
                if pairCount > 0 && pairCount <= 24 {
                    for offset in 0..<pairCount {
                        let delRow = rawRows[delStart + offset]
                        let addRow = rawRows[addStart + offset]
                        if let (delTokens, addTokens) = computeWordDiff(old: delRow.code, new: addRow.code) {
                            tokenMap[delRow.id] = delTokens
                            tokenMap[addRow.id] = addTokens
                        }
                    }
                }
            } else {
                i += 1
            }
        }

        let finalLines = rawRows.map { row in
            DiffLine(
                id: row.id,
                hunkIndex: row.hunkIndex,
                kind: row.kind,
                oldNumber: row.oldNumber,
                newNumber: row.newNumber,
                code: row.code,
                hunkRangeLabel: row.hunkRangeLabel,
                hunkContextLabel: row.hunkContextLabel,
                tokens: tokenMap[row.id]
            )
        }

        return ParsedDiff(
            lines: finalLines,
            hunkIDs: hunkIDs,
            additions: additions,
            deletions: deletions,
            maxLineNumber: maxLineNumber,
            maxCodeChars: maxCodeChars
        )
    }

    private nonisolated static func parseHunkHeader(_ line: String) -> (oldStart: Int, newStart: Int, context: String?)? {
        // Format: @@ -oldStart[,oldCount] +newStart[,newCount] @@ [optional context]
        guard let minus = line.range(of: "-"),
              let plus = line.range(of: "+", range: minus.upperBound..<line.endIndex) else {
            return nil
        }
        let oldPart = line[minus.upperBound..<plus.lowerBound].trimmingCharacters(in: .whitespaces)
        let newPart = line[plus.upperBound...].prefix { $0.isNumber || $0 == "," }
        let oldStart = Int(oldPart.split(separator: ",").first ?? "") ?? 1
        let newStart = Int(newPart.split(separator: ",").first ?? "") ?? 1

        var context: String? = nil
        if let close = line.range(of: "@@", range: plus.upperBound..<line.endIndex) {
            let tail = line[close.upperBound...].trimmingCharacters(in: .whitespaces)
            if !tail.isEmpty { context = tail }
        }
        return (oldStart, newStart, context)
    }

    /// Lightweight token-level LCS diff for modified line pairs.
    private nonisolated static func computeWordDiff(old: String, new: String) -> ([DiffToken], [DiffToken])? {
        guard old != new, old.count <= 600, new.count <= 600 else { return nil }
        let a = tokenize(old)
        let b = tokenize(new)
        guard !a.isEmpty, !b.isEmpty, a.count * b.count <= 16_000 else { return nil }

        // Trim common prefix & suffix to make DP tiny for typical single-word edits.
        var prefix = 0
        while prefix < a.count && prefix < b.count && a[prefix] == b[prefix] {
            prefix += 1
        }
        var suffix = 0
        while suffix < (a.count - prefix) && suffix < (b.count - prefix)
                && a[a.count - 1 - suffix] == b[b.count - 1 - suffix] {
            suffix += 1
        }

        let aMid = Array(a[prefix..<(a.count - suffix)])
        let bMid = Array(b[prefix..<(b.count - suffix)])
        let m = aMid.count
        let n = bMid.count

        var aChanged = Array(repeating: false, count: a.count)
        var bChanged = Array(repeating: false, count: b.count)

        if m == 0 {
            for j in prefix..<(b.count - suffix) { bChanged[j] = true }
        } else if n == 0 {
            for i in prefix..<(a.count - suffix) { aChanged[i] = true }
        } else {
            var dp = Array(repeating: Array(repeating: 0, count: n + 1), count: m + 1)
            for i in stride(from: m - 1, through: 0, by: -1) {
                for j in stride(from: n - 1, through: 0, by: -1) {
                    if aMid[i] == bMid[j] {
                        dp[i][j] = dp[i + 1][j + 1] + 1
                    } else {
                        dp[i][j] = max(dp[i + 1][j], dp[i][j + 1])
                    }
                }
            }
            var i = 0
            var j = 0
            while i < m && j < n {
                if aMid[i] == bMid[j] {
                    i += 1; j += 1
                } else if dp[i + 1][j] >= dp[i][j + 1] {
                    aChanged[prefix + i] = true
                    i += 1
                } else {
                    bChanged[prefix + j] = true
                    j += 1
                }
            }
            while i < m { aChanged[prefix + i] = true; i += 1 }
            while j < n { bChanged[prefix + j] = true; j += 1 }
        }

        // Measure similarity on non-whitespace characters only so unrelated lines
        // that merely share indentation/spaces don't get noisy checkerboard highlights.
        let nonWSLen: (String) -> Int = { $0.reduce(0) { $0 + ($1.isWhitespace ? 0 : 1) } }
        let oldNonWS = a.reduce(0) { $0 + nonWSLen($1) }
        let newNonWS = b.reduce(0) { $0 + nonWSLen($1) }
        let sharedNonWS = a.enumerated().reduce(0) { acc, pair in
            acc + (aChanged[pair.offset] ? 0 : nonWSLen(pair.element))
        }
        let maxNonWS = max(oldNonWS, newNonWS)
        if maxNonWS == 0 || sharedNonWS < 4 || Double(sharedNonWS) / Double(maxNonWS) < 0.40 {
            return nil
        }

        return (mergeTokens(a, changed: aChanged), mergeTokens(b, changed: bChanged))
    }

    private nonisolated static func tokenize(_ s: String) -> [String] {
        var result: [String] = []
        var current = ""
        enum Class { case word, space, other }
        var curClass: Class? = nil

        func charClass(_ ch: Character) -> Class {
            if ch.isLetter || ch.isNumber || ch == "_" { return .word }
            if ch.isWhitespace { return .space }
            return .other
        }

        for ch in s {
            let cls = charClass(ch)
            if cls == .other {
                if !current.isEmpty { result.append(current); current = "" }
                result.append(String(ch))
                curClass = nil
            } else if curClass == cls {
                current.append(ch)
            } else {
                if !current.isEmpty { result.append(current) }
                current = String(ch)
                curClass = cls
            }
        }
        if !current.isEmpty { result.append(current) }
        return result
    }

    private nonisolated static func mergeTokens(_ parts: [String], changed: [Bool]) -> [DiffToken] {
        var adjusted = changed
        // Bridge single whitespace gaps between two emphasized tokens so edited phrases highlight smoothly.
        if parts.count >= 3 {
            for idx in 1..<(parts.count - 1) {
                if !adjusted[idx], adjusted[idx - 1], adjusted[idx + 1],
                   parts[idx].allSatisfy({ $0.isWhitespace }) {
                    adjusted[idx] = true
                }
            }
        }
        var out: [DiffToken] = []
        for (idx, part) in parts.enumerated() {
            let emph = adjusted[idx]
            if let last = out.last, last.emphasized == emph {
                out[out.count - 1] = DiffToken(text: last.text + part, emphasized: emph)
            } else {
                out.append(DiffToken(text: part, emphasized: emph))
            }
        }
        return out
    }
}
